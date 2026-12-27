//go:build linux

package buildworker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"

	"golang.org/x/sys/unix"
)

const (
	runIDEnvKey     = "KURA_BUILD_RUN_ID"
	maxReapPasses   = 64
	procEnvironCap  = 1 << 20
	procStatPathFmt = "/proc/%d/stat"
	procEnvPathFmt  = "/proc/%d/environ"
)

type procInfo struct {
	state byte
	ppid  int
}

func setChildSubreaper() error {
	return unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
}

func readProcStat(pid int) (byte, int, error) {
	raw, err := os.ReadFile(fmt.Sprintf(procStatPathFmt, pid))
	if err != nil {
		return 0, 0, err
	}
	return parseProcStatPPid(raw)
}

func readProcEnvRunID(pid int) string {
	raw, err := os.ReadFile(fmt.Sprintf(procEnvPathFmt, pid))
	if err != nil || len(raw) > procEnvironCap {
		return ""
	}
	prefix := []byte(runIDEnvKey + "=")
	for _, entry := range bytes.Split(raw, []byte{0}) {
		if after, ok := bytes.CutPrefix(entry, prefix); ok {
			return string(after)
		}
	}
	return ""
}

func listProcs() map[int]procInfo {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	procs := make(map[int]procInfo, len(entries))
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		state, ppid, err := readProcStat(pid)
		if err != nil {
			continue
		}
		procs[pid] = procInfo{state: state, ppid: ppid}
	}
	return procs
}

func buildChildrenMap(procs map[int]procInfo) map[int][]int {
	children := make(map[int][]int, len(procs))
	for pid, info := range procs {
		children[info.ppid] = append(children[info.ppid], pid)
	}
	return children
}

func collectSubtree(children map[int][]int, roots []int, out map[int]bool) {
	stack := make([]int, 0, len(roots))
	for _, r := range roots {
		if r > 0 && !out[r] {
			out[r] = true
			stack = append(stack, r)
		}
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, ch := range children[cur] {
			if !out[ch] {
				out[ch] = true
				stack = append(stack, ch)
			}
		}
	}
}

// snapshotChildrenLocked returns every direct child PID started by the worker
// (build/app shells, browser leaders, and helper commands such as git). When
// withTokens is true, it also returns the KURA_BUILD_RUN_ID tokens of live runs.
// Callers must hold w.execMu so cmd.Start cannot race with the snapshot before
// its PID is registered; each PID stays recorded until after cmd.Wait returns.
func (w *Worker) snapshotChildrenLocked(withTokens bool) (owned map[int]bool, liveTokens map[string]bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if withTokens {
		liveTokens = make(map[string]bool, len(w.active)+len(w.apps)+len(w.browsers))
	}
	owned = make(map[int]bool, len(w.active)+len(w.apps)+len(w.browsers)+len(w.helperPIDs))
	recordRun := func(ar *activeRun) {
		if withTokens && !ar.done && ar.runToken != "" {
			liveTokens[ar.runToken] = true
		}
		ar.mu.Lock()
		if ar.pgid > 0 {
			owned[ar.pgid] = true
		}
		ar.mu.Unlock()
	}
	for _, ar := range w.active {
		recordRun(ar)
	}
	for _, ar := range w.apps {
		recordRun(ar)
	}
	for _, br := range w.browsers {
		if withTokens && !br.done && br.runToken != "" {
			liveTokens[br.runToken] = true
		}
		br.mu.Lock()
		if br.pgid > 0 {
			owned[br.pgid] = true
		}
		br.mu.Unlock()
	}
	for pid := range w.helperPIDs {
		owned[pid] = true
	}
	return owned, liveTokens
}

// startZombieReaper registers SIGCHLD before returning and reaps exited
// reparented children while builds run. Stopping follows ctx cancellation.
func (w *Worker) startZombieReaper(ctx context.Context) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, unix.SIGCHLD)
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		defer signal.Stop(ch)
		w.reapZombies()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
				w.reapZombies()
			}
		}
	}()
}

// reapZombies reaps exited child processes reparented to the worker while runs
// are still active, without signaling any living process. It distinguishes
// worker-started children from reparented orphans via snapshotChildrenLocked
// (every cmd.Start registers its PID under w.execMu.RLock and keeps it listed
// until after cmd.Wait returns). Holding reapMu serializes Wait4 against
// reapOrphans, and holding execMu.Lock prevents a concurrent cmd.Start from
// spawning an unregistered direct child during the /proc scan.
func (w *Worker) reapZombies() {
	self := os.Getpid()
	w.reapMu.Lock()
	defer w.reapMu.Unlock()

	w.execMu.Lock()
	owned, _ := w.snapshotChildrenLocked(false)
	var zombies []int
	entries, err := os.ReadDir("/proc")
	if err == nil {
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil || pid <= 0 || owned[pid] {
				continue
			}
			state, ppid, err := readProcStat(pid)
			if err != nil || state != 'Z' || ppid != self {
				continue
			}
			zombies = append(zombies, pid)
		}
	}
	w.mu.Lock()
	hook := w.onZombieReaped
	w.mu.Unlock()
	w.execMu.Unlock()

	for _, pid := range zombies {
		if reapExactPID(pid, unix.WNOHANG) && hook != nil {
			hook(pid)
		}
	}
}

// reapOrphans kills and reaps every descendant of the worker that belongs to no
// live run and no tracked helper command (git). Holding execMu only for the
// snapshot and kill decision prevents racing with cmd.Start and cmd.Wait.
func (w *Worker) reapOrphans() {
	self := os.Getpid()
	w.reapMu.Lock()
	defer w.reapMu.Unlock()

	for pass := range maxReapPasses {
		w.execMu.Lock()
		owned, liveTokens := w.snapshotChildrenLocked(true)
		protectedRoots := make([]int, 0, len(owned))
		for pid := range owned {
			protectedRoots = append(protectedRoots, pid)
		}

		procs := listProcs()
		children := buildChildrenMap(procs)
		desc := map[int]bool{}
		for _, ch := range children[self] {
			collectSubtree(children, []int{ch}, desc)
		}
		if len(desc) == 0 {
			w.execMu.Unlock()
			return
		}

		// Protect tracked run leaders, git helpers, and orphaned daemons tagged
		// with a still-running build's token, along with all of their descendants.
		protected := map[int]bool{}
		collectSubtree(children, protectedRoots, protected)
		if len(liveTokens) > 0 {
			var liveOrphans []int
			for pid := range desc {
				if protected[pid] {
					continue
				}
				if tok := readProcEnvRunID(pid); tok != "" && liveTokens[tok] {
					liveOrphans = append(liveOrphans, pid)
				}
			}
			collectSubtree(children, liveOrphans, protected)
		}

		var reapDirect []int
		var reapZombies []int
		foundUnprotected := 0
		for pid := range desc {
			if protected[pid] {
				continue
			}
			foundUnprotected++
			info := procs[pid]
			if info.state == 'Z' {
				if info.ppid == self {
					reapZombies = append(reapZombies, pid)
				}
				continue
			}
			_ = unix.Kill(pid, unix.SIGKILL)
			if info.ppid == self {
				reapDirect = append(reapDirect, pid)
			}
		}
		w.execMu.Unlock()

		if foundUnprotected == 0 {
			return
		}
		for _, pid := range reapZombies {
			reapExactPID(pid, unix.WNOHANG)
		}
		for _, pid := range reapDirect {
			reapExactPID(pid, 0)
		}
		if pass == maxReapPasses-1 {
			w.log.Warn("build worker left unprotected descendants after reap limit", "count", foundUnprotected)
		}
	}
}

func reapExactPID(pid, flags int) bool {
	if pid <= 0 {
		return false
	}
	var ws unix.WaitStatus
	for {
		wpid, err := unix.Wait4(pid, &ws, flags, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err == nil && wpid == pid
	}
}

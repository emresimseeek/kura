//go:build linux

package buildworker

import (
	"bytes"
	"errors"
	"fmt"
	"os"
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

// reapOrphans kills and reaps every descendant of the worker that belongs to no
// live run and no tracked helper command (git). Holding execMu only for the
// snapshot and kill decision prevents racing with cmd.Start and cmd.Wait.
func (w *Worker) reapOrphans() {
	self := os.Getpid()
	w.reapMu.Lock()
	defer w.reapMu.Unlock()

	for pass := range maxReapPasses {
		w.execMu.Lock()
		w.mu.Lock()
		liveTokens := make(map[string]bool, len(w.active)+len(w.apps)+len(w.browsers))
		var protectedRoots []int
		for _, ar := range w.active {
			if !ar.done && ar.runToken != "" {
				liveTokens[ar.runToken] = true
			}
			ar.mu.Lock()
			if ar.pgid > 0 {
				protectedRoots = append(protectedRoots, ar.pgid)
			}
			ar.mu.Unlock()
		}
		for _, ar := range w.apps {
			if !ar.done && ar.runToken != "" {
				liveTokens[ar.runToken] = true
			}
			ar.mu.Lock()
			if ar.pgid > 0 {
				protectedRoots = append(protectedRoots, ar.pgid)
			}
			ar.mu.Unlock()
		}
		for _, br := range w.browsers {
			if !br.done && br.runToken != "" {
				liveTokens[br.runToken] = true
			}
			br.mu.Lock()
			if br.pgid > 0 {
				protectedRoots = append(protectedRoots, br.pgid)
			}
			br.mu.Unlock()
		}
		for pid := range w.helperPIDs {
			protectedRoots = append(protectedRoots, pid)
		}
		w.mu.Unlock()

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

func reapExactPID(pid, flags int) {
	if pid <= 0 {
		return
	}
	var ws unix.WaitStatus
	for {
		_, err := unix.Wait4(pid, &ws, flags, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return
	}
}

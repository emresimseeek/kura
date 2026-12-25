//go:build darwin

package program

import (
	"bytes"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

type procEntry struct {
	pid    int
	ppid   int
	lstart string
}

// waitLeaderExit blocks via kqueue NOTE_EXIT until pid has exited without reaping it,
// so the kernel cannot reuse pid/pgid before the caller kills the rest of the process group.
// (kqueue is used instead of waitid on Darwin because Darwin waitid may return on SIGSTOP.)
func waitLeaderExit(pid int) {
	if pid <= 0 {
		return
	}
	kq, err := syscall.Kqueue()
	if err != nil {
		return
	}
	defer syscall.Close(kq)

	change := syscall.Kevent_t{
		Ident:  uint64(pid),
		Filter: syscall.EVFILT_PROC,
		Flags:  syscall.EV_ADD | syscall.EV_ONESHOT,
		Fflags: syscall.NOTE_EXIT,
	}
	var events [1]syscall.Kevent_t
	for {
		n, err := syscall.Kevent(kq, []syscall.Kevent_t{change}, events[:], nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil || n > 0 {
			return
		}
	}
}

func signalWallChildren(_, _ int) bool { return false }

func listAllProcs() []procEntry {
	cmd := exec.Command("/bin/ps", "-axo", "pid=,ppid=,lstart=")
	cmd.Env = []string{"LC_ALL=C", "PATH=/bin:/usr/bin"}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var procs []procEntry
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		fields := strings.Fields(string(line))
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		procs = append(procs, procEntry{
			pid:    pid,
			ppid:   ppid,
			lstart: strings.Join(fields[2:], " "),
		})
	}
	return procs
}

func descendantsFrom(all []procEntry, rootPID int) []procEntry {
	if rootPID <= 0 || len(all) == 0 {
		return nil
	}
	byParent := make(map[int][]procEntry, len(all))
	for _, e := range all {
		byParent[e.ppid] = append(byParent[e.ppid], e)
	}
	seen := map[int]bool{rootPID: true}
	queue := []int{rootPID}
	var out []procEntry
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range byParent[cur] {
			if seen[ch.pid] {
				continue
			}
			seen[ch.pid] = true
			out = append(out, ch)
			queue = append(queue, ch.pid)
		}
	}
	return out
}

// captureDescendants snapshots the descendant tree of rootPID by PPID before Stop
// signals the leader, so children that called setsid can still be killed after exit.
func captureDescendants(rootPID int) []procEntry {
	return descendantsFrom(listAllProcs(), rootPID)
}

// killTree kills the process group and every descendant still matching its captured
// start time, preventing kills against unrelated reused PIDs.
func killTree(pid int, preDesc []procEntry) {
	all := listAllProcs()
	liveByPID := make(map[int]string, len(all))
	for _, e := range all {
		liveByPID[e.pid] = e.lstart
	}
	targets := make(map[int]bool)
	for _, e := range descendantsFrom(all, pid) {
		targets[e.pid] = true
	}
	for _, e := range preDesc {
		if cur, ok := liveByPID[e.pid]; ok && cur == e.lstart {
			targets[e.pid] = true
		}
	}
	_ = signalGroup(pid, true)
	for tpid := range targets {
		if tpid > 0 && tpid != pid {
			_ = syscall.Kill(tpid, syscall.SIGKILL)
		}
	}
}

//go:build linux

package program

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	pPID    = 1
	wExited = 0x4
	wNowait = 0x1000000
)

type procEntry struct{}

// waitLeaderExit blocks until pid has exited without reaping it, so the kernel
// cannot reuse pid/pgid before the caller kills the rest of the process group.
func waitLeaderExit(pid int) {
	if pid <= 0 {
		return
	}
	var si [16]uint64
	for {
		_, _, errno := syscall.Syscall6(
			syscall.SYS_WAITID,
			pPID,
			uintptr(pid),
			uintptr(unsafe.Pointer(&si[0])),
			wExited|wNowait,
			0,
			0,
		)
		if errors.Is(errno, syscall.EINTR) {
			continue
		}
		return
	}
}

func captureDescendants(_ int) []procEntry { return nil }

// killTree kills the outer process group; inside a bwrap PID namespace this tears
// down the entire namespace including setsid children.
func killTree(pid int, _ []procEntry) {
	_ = signalGroup(pid, true)
}

// signalWallChildren sends SIGTERM to the direct child(ren) of bwrap's namespace init
// process so the agent program receives its grace period before bwrap is killed.
// Returns true if at least one verified child was signaled.
func signalWallChildren(bwrapPID, initPID int) bool {
	if bwrapPID <= 0 || initPID <= 0 {
		return false
	}
	if procParentPID(initPID) != bwrapPID {
		return false
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(initPID) + "/task/" + strconv.Itoa(initPID) + "/children")
	if err != nil {
		return false
	}
	signaled := false
	for _, tok := range strings.Fields(string(raw)) {
		cpid, err := strconv.Atoi(tok)
		if err != nil || cpid <= 0 {
			continue
		}
		if procParentPID(cpid) != initPID {
			continue
		}
		if err := syscall.Kill(cpid, syscall.SIGTERM); err == nil || errors.Is(err, syscall.ESRCH) {
			if err == nil {
				signaled = true
			}
		}
	}
	return signaled
}

// procParentPID parses the PPID field from /proc/<pid>/stat, handling spaces and
// parentheses in comm by searching from the last ')'.
func procParentPID(pid int) int {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return -1
	}
	s := string(raw)
	closeIdx := strings.LastIndexByte(s, ')')
	if closeIdx < 0 || closeIdx+2 >= len(s) {
		return -1
	}
	fields := strings.Fields(s[closeIdx+2:])
	// After ") ", field 0 is state, field 1 is ppid.
	if len(fields) < 2 {
		return -1
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return -1
	}
	return ppid
}

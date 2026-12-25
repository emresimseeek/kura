//go:build linux

package program

import (
	"errors"
	"syscall"
	"unsafe"
)

const (
	pPID    = 1
	wExited = 0x4
	wNowait = 0x1000000
)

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

//go:build linux

package browser

import (
	"errors"
	"syscall"
	"unsafe"
)

const (
	pPID    = 1
	wExited = 4
	wNowait = 0x01000000
)

// defaultWaitLeader blocks until pid exits without reaping it so the kernel
// cannot reuse the pid/pgid before we signal the rest of its process group.
func defaultWaitLeader(pid int) {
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

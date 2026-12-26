//go:build darwin

package browser

import (
	"errors"
	"syscall"
)

// defaultWaitLeader blocks until pid exits without reaping it so the kernel
// cannot reuse the pid/pgid before we signal the rest of its process group.
func defaultWaitLeader(pid int) {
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

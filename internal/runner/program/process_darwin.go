//go:build darwin

package program

import (
	"errors"
	"syscall"
)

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
			// Registration may already have succeeded before EINTR; avoid re-registering blindly
			// only if we already exited, otherwise retry is safe with EV_ONESHOT.
			continue
		}
		if err != nil || n > 0 {
			return
		}
	}
}

//go:build !windows

package browser

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

func defaultConfigureProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func defaultKillProc(pgid int, hard bool) {
	if pgid <= 0 {
		return
	}
	sig := syscall.SIGTERM
	if hard {
		sig = syscall.SIGKILL
	}
	_ = syscall.Kill(-pgid, sig)
}

// waitProcGroup waits (bounded) for all processes in pgid to exit after SIGKILL
// so none keep files open in the profile directory when Close removes it.
func waitProcGroup(pgid int) {
	if pgid <= 0 {
		return
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		err := syscall.Kill(-pgid, 0)
		if errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM) {
			return
		}
		select {
		case <-deadline.C:
			return
		case <-ticker.C:
		}
	}
}

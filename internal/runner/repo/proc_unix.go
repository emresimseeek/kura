//go:build !windows

package repo

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const (
	nullDevice   = "/dev/null"
	openNoFollow = syscall.O_NOFOLLOW
)

func configureProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 5 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		pgid := -cmd.Process.Pid
		err := syscall.Kill(pgid, syscall.SIGTERM)
		// Escalate to SIGKILL if a child ignores SIGTERM.
		go func() {
			t := time.NewTimer(2 * time.Second)
			defer t.Stop()
			<-t.C
			_ = syscall.Kill(pgid, syscall.SIGKILL)
		}()
		return err
	}
}

func isSharingError(_ error) bool { return false }

func isMissingPathError(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

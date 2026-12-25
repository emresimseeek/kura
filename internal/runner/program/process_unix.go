//go:build unix

package program

import (
	"errors"
	"os/exec"
	"syscall"
)

const platformSupported = true

// configureCmd places the child in its own process group so signals can reach the whole tree.
func configureCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// signalGroup sends SIGTERM (force=false) or SIGKILL (force=true) to the process group -pid.
func signalGroup(pid int, force bool) error {
	if pid <= 0 {
		return nil
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	err := syscall.Kill(-pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

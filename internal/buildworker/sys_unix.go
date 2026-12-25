//go:build !windows

package buildworker

import (
	"os"
	"os/exec"
	"syscall"
)

const platformSupported = true

func setSocketUmask() func() {
	old := syscall.Umask(0o077)
	return func() { syscall.Umask(old) }
}

func configureProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcGroup(pgid int, hard bool) {
	if pgid <= 0 {
		return
	}
	sig := syscall.SIGTERM
	if hard {
		sig = syscall.SIGKILL
	}
	_ = syscall.Kill(-pgid, sig)
}

func openFileNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

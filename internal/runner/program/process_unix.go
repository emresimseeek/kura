//go:build unix

package program

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const platformSupported = true

var platformBaseEnv []string

type osProcHandle interface {
	waitLeader(pid int)
	signalGraceful(pid int, walled bool, initPID int)
	killTree(pid int, preDesc []procEntry)
	wait() (int, error)
}

type unixProc struct {
	cmd *exec.Cmd
}

func startOSProcess(execName string, execArgs []string, execDir string, execEnv []string, stdinR, stdoutW, stderrW, infoW *os.File) (osProcHandle, int, error) {
	cmd := exec.Command(execName, execArgs...)
	cmd.Dir = execDir
	cmd.Env = execEnv
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if infoW != nil {
		cmd.ExtraFiles = []*os.File{infoW}
	}
	configureCmd(cmd)
	if err := cmd.Start(); err != nil {
		return nil, 0, err
	}
	return &unixProc{cmd: cmd}, cmd.Process.Pid, nil
}

func (u *unixProc) waitLeader(pid int) {
	waitLeaderExit(pid)
}

func (u *unixProc) signalGraceful(pid int, walled bool, initPID int) {
	if walled {
		if !signalWallChildren(pid, initPID) {
			_ = signalGroup(pid, false)
		}
		return
	}
	_ = signalGroup(pid, false)
}

func (u *unixProc) killTree(pid int, preDesc []procEntry) {
	killTree(pid, preDesc)
}

func (u *unixProc) wait() (int, error) {
	err := u.cmd.Wait()
	code := 0
	if u.cmd.ProcessState != nil {
		code = u.cmd.ProcessState.ExitCode()
	}
	return code, err
}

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

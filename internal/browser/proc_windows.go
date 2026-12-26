//go:build windows

package browser

import (
	"os/exec"
	"strconv"
	"syscall"
)

func defaultConfigureProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}

func defaultKillProc(pid int, hard bool) {
	if pid <= 0 {
		return
	}
	args := []string{"/T"}
	if hard {
		args = append(args, "/F")
	}
	args = append(args, "/PID", strconv.Itoa(pid))
	_ = exec.Command("taskkill", args...).Run()
}

func defaultWaitLeader(_ int) {}

func waitProcGroup(_ int) {}

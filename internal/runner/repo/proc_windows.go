//go:build windows

package repo

import (
	"os/exec"
	"time"
)

const nullDevice = "NUL"

func configureProc(cmd *exec.Cmd) {
	cmd.WaitDelay = 5 * time.Second
}

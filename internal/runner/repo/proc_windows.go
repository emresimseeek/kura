//go:build windows

package repo

import (
	"os/exec"
	"time"
)

const (
	nullDevice   = "NUL"
	openNoFollow = 0
)

func configureProc(cmd *exec.Cmd) {
	cmd.WaitDelay = 5 * time.Second
}

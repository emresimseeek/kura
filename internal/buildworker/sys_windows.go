//go:build windows

package buildworker

import (
	"os"
	"os/exec"
)

const platformSupported = false

func setSocketUmask() func() { return func() {} }

func configureProcGroup(_ *exec.Cmd) {}

func killProcGroup(_ int, _ bool) {}

func openFileNoFollow(path string) (*os.File, error) {
	return os.Open(path)
}

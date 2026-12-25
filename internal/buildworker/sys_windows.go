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

func openFileRootNoFollow(root *os.Root, rel string) (*os.File, error) {
	return root.Open(rel)
}

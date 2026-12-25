//go:build windows

package program

import "os/exec"

const platformSupported = false

func configureCmd(_ *exec.Cmd) {}

func signalGroup(_ int, _ bool) error {
	return ErrUnsupported
}

func waitLeaderExit(_ int) {}

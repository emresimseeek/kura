//go:build windows

package program

import "os/exec"

const platformSupported = false

type procEntry struct{}

func configureCmd(_ *exec.Cmd) {}

func signalGroup(_ int, _ bool) error {
	return ErrUnsupported
}

func waitLeaderExit(_ int) {}

func captureDescendants(_ int) []procEntry { return nil }

func killTree(_ int, _ []procEntry) {}

func signalWallChildren(_, _ int) bool { return false }

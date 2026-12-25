//go:build unix && !linux && !darwin

package program

type procEntry struct{}

func waitLeaderExit(_ int) {}

func captureDescendants(_ int) []procEntry { return nil }

func killTree(pid int, _ []procEntry) { _ = signalGroup(pid, true) }

func signalWallChildren(_, _ int) bool { return false }

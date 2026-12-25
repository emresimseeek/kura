//go:build unix && !linux && !darwin

package program

func waitLeaderExit(_ int) {}

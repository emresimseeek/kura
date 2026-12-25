//go:build !linux && !darwin && !windows

package buildworker

func waitLeaderExit(_ int) {}

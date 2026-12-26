//go:build !windows && !darwin && !linux

package browser

func defaultWaitLeader(_ int) {}

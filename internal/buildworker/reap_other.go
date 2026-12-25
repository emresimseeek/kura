//go:build !linux

package buildworker

const runIDEnvKey = "KURA_BUILD_RUN_ID"

func setChildSubreaper() error { return nil }

func (w *Worker) reapOrphans() {}

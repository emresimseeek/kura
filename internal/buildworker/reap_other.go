//go:build !linux

package buildworker

import "context"

const runIDEnvKey = "KURA_BUILD_RUN_ID"

func setChildSubreaper() error { return nil }

func (w *Worker) startZombieReaper(context.Context) {}

func (w *Worker) reapOrphans() {}

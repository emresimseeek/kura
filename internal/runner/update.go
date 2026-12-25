package runner

import (
	"context"
	"os"
	"strings"
)

// defaultWillRestart reports whether the service supervisor is configured to
// restart kura runner after a clean exit. Neither systemd nor launchd exposes
// its restart policy in the child environment, so automatic exit requires the
// operator to set KURA_RUNNER_RESTART=1 (or on/true) alongside Restart=always
// or KeepAlive.
func defaultWillRestart() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("KURA_RUNNER_RESTART"))) {
	case "1", "on", "true", "yes":
		return true
	default:
		return false
	}
}

func (r *Runner) isIdle() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.active) == 0 && len(r.pendingStart) == 0 && len(r.pendingEnds) == 0
}

// maybeUpdateAndRestart triggers the periodic detached update check and decides
// whether the runner should exit to let its supervisor start a newly installed
// binary. Returns true when Run should shut down cleanly to restart.
func (r *Runner) maybeUpdateAndRestart(ctx context.Context) bool {
	now := r.now()
	if r.opts.CheckUpdate != nil && (r.updateCheckedAt.IsZero() || now.Sub(r.updateCheckedAt) >= r.opts.UpdateCheckInterval) {
		r.updateCheckedAt = now
		r.opts.CheckUpdate(r.cfg.ServerURL, r.opts.Version)
	}
	setRestart := func(due bool, ver string) {
		r.mu.Lock()
		r.restartDue = due
		r.restartVersion = ver
		r.mu.Unlock()
	}
	if r.opts.CheckRestart == nil {
		setRestart(false, "")
		return false
	}
	next, due := r.opts.CheckRestart(r.opts.Version)
	if !due || next == "" || next == r.restartBad {
		setRestart(false, "")
		return false
	}
	if r.opts.VerifyBinary != nil && !r.opts.VerifyBinary(ctx, next) {
		r.restartBad = next
		setRestart(false, "")
		r.log.Warn("installed update binary did not match expected version; skipping restart", "expected", next)
		return false
	}
	setRestart(true, next)
	if r.isIdle() && r.opts.WillRestart() {
		r.log.Info("restarting runner to load updated kura", "from", r.opts.Version, "to", next)
		return true
	}
	if r.restartLogged != next {
		r.restartLogged = next
		r.log.Info("kura update installed; restart runner to use it", "from", r.opts.Version, "to", next)
	}
	return false
}

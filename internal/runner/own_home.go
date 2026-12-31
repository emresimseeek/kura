package runner

import (
	"context"
	"os"
	"path/filepath"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

// homeID names the folder under state/sessions that holds the home and the session folders of a
// job. The server asks for a home of its own for jobs that work on text from outside.
func homeID(job Job) string {
	if job.OwnHome {
		return buildproto.OwnHomeID(job.Issue.ID)
	}
	return program.SessionProjectID(job.Project.ID, job.Project.Key)
}

// buildHomeID is the project that the builder is told, which names the build home.
func buildHomeID(job Job) string {
	if job.OwnHome {
		return buildproto.OwnHomeID(job.Issue.ID)
	}
	return job.Project.ID
}

// prepareOwnHome makes the folder of an own home. reconcileCopies keeps the build home on the
// builder for as long as this folder is there.
func (r *Runner) prepareOwnHome(job Job) error {
	if !job.OwnHome {
		return nil
	}
	return os.MkdirAll(filepath.Join(r.stateDir, "sessions", homeID(job), "home"), 0o700)
}

// homeInUse tells whether a job that runs here has the home.
func (r *Runner) homeInUse(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rj := range r.active {
		if homeID(rj.job) == id {
			return true
		}
	}
	return false
}

// dropOwnHome throws the own home of an issue away, here and on the builder, once the last
// worktree of the issue is gone. The builder is asked also when the folder here went before, by
// age or for the disk limit. The caller holds the clean lock of the issue.
func (r *Runner) dropOwnHome(ctx context.Context, issueID string) {
	if issueID == "" {
		return
	}
	id := buildproto.OwnHomeID(issueID)
	records, err := r.readWorktrees()
	if err != nil {
		r.log.Warn("could not read worktree index, keeping own home", "home", id, "err", err)
		return
	}
	for _, rec := range records {
		if rec.IssueID == issueID {
			return
		}
	}
	r.withIdleHome(id, func() {
		if err := repo.RemoveTree(filepath.Join(r.stateDir, "sessions", id)); err != nil {
			r.log.Warn("could not remove own home", "home", id, "err", err)
			return
		}
		r.builds.removeHome(ctx, id)
	})
}

// withIdleHome runs fn while no job has the home, here or in another process of this runner.
func (r *Runner) withIdleHome(id string, fn func()) {
	if r.homeInUse(id) {
		return
	}
	_, err := repo.WithCleanOwnerLock(ownerTableLockPath(r.stateDir), projLockPath(r.stateDir, id), func() error {
		fn()
		return nil
	})
	if err != nil {
		r.log.Warn("could not lock own home", "home", id, "err", err)
	}
}

// removeHome asks the builder to remove an own home. When it cannot now, the home stays until
// sweepHomes asks again or the disk limit of the builder clears it.
func (m *buildManager) removeHome(ctx context.Context, id string) {
	if m == nil || m.client == nil || !m.isReady() {
		return
	}
	// A builder from before own homes does not know the request and answers so.
	if err := m.client.RemoveHome(ctx, id); err != nil && err.Error() != "unknown message type" {
		m.log.Warn("could not remove own build home", "home", id, "err", err)
	}
}

// sweepHomes removes the own homes on the builder that no longer have a folder here.
func (m *buildManager) sweepHomes(ctx context.Context) {
	if m.client == nil || !m.isReady() {
		return
	}
	_, homes, err := m.client.List(ctx)
	if err != nil {
		m.log.Warn("could not list own build homes", "err", err)
		return
	}
	m.reconcileHomes(ctx, homes)
}

func (m *buildManager) reconcileHomes(ctx context.Context, homes []string) {
	for _, id := range homes {
		if !buildproto.IsOwnHomeID(id) {
			continue
		}
		m.r.withIdleHome(id, func() {
			if _, err := os.Lstat(filepath.Join(m.r.stateDir, "sessions", id)); os.IsNotExist(err) {
				m.removeHome(ctx, id)
			}
		})
	}
}

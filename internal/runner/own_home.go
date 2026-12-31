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
// worktree of the issue is gone. The caller holds the clean lock of the issue.
func (r *Runner) dropOwnHome(ctx context.Context, issueID string) {
	if issueID == "" {
		return
	}
	id := buildproto.OwnHomeID(issueID)
	dir := filepath.Join(r.stateDir, "sessions", id)
	if _, err := os.Lstat(dir); err != nil {
		return
	}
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
	if r.homeInUse(id) {
		return
	}
	_, err = repo.WithCleanOwnerLock(ownerTableLockPath(r.stateDir), projLockPath(r.stateDir, id), func() error {
		return repo.RemoveTree(dir)
	})
	if err != nil {
		r.log.Warn("could not remove own home", "home", id, "err", err)
		return
	}
	r.builds.removeHome(ctx, id)
}

// removeHome asks the builder to remove an own home. A builder that cannot do it keeps the home
// until its disk limit clears it, and reconcileCopies asks again.
func (m *buildManager) removeHome(ctx context.Context, id string) {
	if m == nil || m.client == nil || !m.isReady() {
		return
	}
	if err := m.client.RemoveHome(ctx, id); err != nil {
		m.log.Warn("could not remove own build home", "home", id, "err", err)
	}
}

// reconcileHomes removes the own homes on the builder that no longer have a folder here.
func (m *buildManager) reconcileHomes(ctx context.Context, homes []string) {
	for _, id := range homes {
		if !buildproto.IsOwnHomeID(id) || m.r.homeInUse(id) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(m.r.stateDir, "sessions", id)); !os.IsNotExist(err) {
			continue
		}
		m.removeHome(ctx, id)
	}
}

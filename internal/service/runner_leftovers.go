package service

import (
	"context"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// A removal that failed is not ordered again before this time has passed.
const leftoverRetry = 24 * time.Hour

// leftoverSince finds the copies whose work has ended: the issue is done, the pull request of the branch is
// merged, none is open, and no job of the issue is waiting or running. What such a copy still holds came too
// late for the pull request, and the agents of the issue were told of it then. The answer names for each
// branch the last moment at which something happened. A branch that fits two issues is left out.
func leftoverSince(ctx context.Context, q *store.Q, runnerID string, list []UnpushedWorktree) (map[string]int64, error) {
	var branches []string
	for _, u := range list {
		if u.Branch != "" && oneOf(u.Reason, "uncommitted changes", "unpushed commits") {
			branches = append(branches, u.Branch)
		}
	}
	if len(branches) == 0 {
		return nil, nil
	}
	var rows []struct {
		Branch     string `db:"branch"`
		ResolvedAt int64  `db:"resolved_at"`
		MergedAt   int64  `db:"merged_at"`
		EndedAt    int64  `db:"ended_at"`
	}
	if err := q.SelectIn(ctx, &rows, `SELECT ap.branch, i.resolved_at, MAX(COALESCE(gc.merged_at, 0)) AS merged_at,
			COALESCE((SELECT MAX(j.ended_at) FROM agent_jobs j WHERE j.issue_id = i.id), 0) AS ended_at
		FROM agent_pulls ap
		JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
		JOIN issues i ON i.id = ap.issue_id
		WHERE ap.branch IN (?) AND gc.state = 'merged' AND i.resolved_at IS NOT NULL
			AND EXISTS (SELECT 1 FROM agent_jobs j WHERE j.issue_id = i.id AND j.runner_id = ?)
			AND NOT EXISTS (SELECT 1 FROM agent_jobs j WHERE j.issue_id = i.id AND j.state IN ('queued', 'running', 'waiting'))
			AND NOT EXISTS (SELECT 1 FROM agent_pulls op
				JOIN git_changes oc ON oc.repo_id = op.repo_id AND oc.number = op.pr_number
				WHERE op.issue_id = i.id AND op.branch = ap.branch AND oc.state IN ('open', 'draft'))
		GROUP BY ap.branch, i.id, i.resolved_at`, branches, runnerID); err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	twice := map[string]bool{}
	for _, r := range rows {
		if _, ok := out[r.Branch]; ok {
			twice[r.Branch] = true
		}
		out[r.Branch] = max(r.ResolvedAt, r.MergedAt, r.EndedAt)
	}
	for b := range twice {
		delete(out, b)
	}
	return out, nil
}

// fillRemovesAt says when Kura removes the copies of ended work, after the same days as the clean ones.
func (r *Runner) fillRemovesAt(ctx context.Context, q *store.Q) error {
	since, err := leftoverSince(ctx, q, r.ID, r.UnpushedWorktrees)
	if err != nil {
		return err
	}
	days := int64(defaultWorktreeDays)
	if r.WorktreeDays != nil {
		days = *r.WorktreeDays
	}
	for i, u := range r.UnpushedWorktrees {
		if at, ok := since[u.Branch]; ok {
			at += days * (24 * time.Hour).Milliseconds()
			r.UnpushedWorktrees[i].RemovesAt = &at
		}
	}
	return nil
}

// orderLeftoverRemovals queues the removal of the copies whose day has come.
func orderLeftoverRemovals(ctx context.Context, q *store.Q, r Runner, now int64) error {
	if err := r.fillRemovesAt(ctx, q); err != nil {
		return err
	}
	for _, u := range r.UnpushedWorktrees {
		if u.RemovesAt == nil || *u.RemovesAt > now {
			continue
		}
		var tried bool
		if err := q.Get(ctx, &tried, `SELECT EXISTS (SELECT 1 FROM runner_worktree_actions
			WHERE runner_id = ? AND issue_key = ? AND branch = ? AND (state IN ('queued', 'sent') OR created_at > ?))`,
			r.ID, u.IssueKey, u.Branch, now-leftoverRetry.Milliseconds()); err != nil {
			return err
		}
		if tried {
			continue
		}
		if err := q.Insert(ctx, "runner_worktree_actions", "id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at",
			store.NewID(), r.ID, u.IssueKey, u.Branch, u.Commits, "discard", "queued", "", nil, now, now); err != nil {
			return err
		}
	}
	return nil
}

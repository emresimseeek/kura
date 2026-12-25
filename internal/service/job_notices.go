package service

import (
	"context"
	"slices"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	inputKindIssueChanged = "issue_changed"
	inputKindIssueBacklog = "issue_backlog"
	inputKindIssueBlocked = "issue_blocked"

	issueEditCollectWindow = 2 * time.Minute
)

// notifyRunningJobsOfIssue attaches a deduplicated notice input to currently
// running (or handed-out) jobs on issueID. delay > 0 coalesces repeated events
// until available_at (measured by the injected clock); queued jobs are skipped
// because they read fresh issue state at handoff and already wait on backlog/blockers.
func (s *Service) notifyRunningJobsOfIssue(ctx context.Context, q *store.Q, a Actor, issueID, kind string, delay time.Duration) error {
	if a.Kind != "human" {
		return nil
	}
	var rows []struct {
		ID       string  `db:"id"`
		RunnerID *string `db:"runner_id"`
		Project  string  `db:"project_id"`
	}
	if err := q.Select(ctx, &rows, `SELECT id, runner_id, project_id FROM agent_jobs
		WHERE issue_id = ? AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL))
		ORDER BY id`, issueID); err != nil || len(rows) == 0 {
		return err
	}
	var runnerIDs []string
	for _, r := range rows {
		if r.RunnerID != nil && *r.RunnerID != "" {
			runnerIDs = append(runnerIDs, *r.RunnerID)
		}
	}
	slices.Sort(runnerIDs)
	runnerIDs = slices.Compact(runnerIDs)
	for _, rid := range runnerIDs {
		if err := q.Share(ctx, "runners", rid); err != nil {
			return err
		}
	}
	now := s.clock().UnixMilli()
	var availableAt *int64
	if delay > 0 {
		availableAt = new(now + delay.Milliseconds())
	}
	for _, r := range rows {
		if err := q.Lock(ctx, "agent_jobs", r.ID); err != nil {
			return err
		}
		var state string
		var handed *int64
		if err := q.Get(ctx, &state, `SELECT state FROM agent_jobs WHERE id = ?`, r.ID); store.NotFound(err) {
			continue
		} else if err != nil {
			return err
		}
		if state == jobQueued {
			if err := q.Get(ctx, &handed, `SELECT handed_at FROM agent_jobs WHERE id = ?`, r.ID); err != nil {
				return err
			}
		}
		if state != jobRunning && handed == nil {
			continue
		}
		var exists bool
		if err := q.Get(ctx, &exists, `SELECT EXISTS (SELECT 1 FROM agent_job_inputs
			WHERE job_id = ? AND kind = ? AND group_key = ? AND delivered_at IS NULL)`,
			r.ID, kind, kind); err != nil || exists {
			if err != nil {
				return err
			}
			continue
		}
		if err := q.Insert(ctx, "agent_job_inputs", "id, job_id, kind, author_id, group_key, available_at, created_at",
			store.NewID(), r.ID, kind, optional(a.UserID), kind, availableAt, now); err != nil {
			return err
		}
		if err := s.publishJob(ctx, q, r.ID, issueID, r.Project, "job.changed", nil); err != nil {
			return err
		}
		if delay == 0 {
			s.wakeRunners(q, deref(r.RunnerID))
		}
	}
	return nil
}

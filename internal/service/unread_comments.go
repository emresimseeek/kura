package service

import (
	"context"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
)

// eventCommentUnread tells the author of a comment that the issue was finished before an agent read it.
// It reaches the inbox only and starts nothing.
const eventCommentUnread = "agent.comment_unread"

// commentInputKinds are the inputs that stand for a comment: a mention in one comes as "mentioned".
var commentInputKinds = []string{"comment", "mentioned"}

// tellUnreadComments tells the authors of unread comments on ended jobs of a resolved issue. Whoever
// finished the issue is read from its history.
func (s *Service) tellUnreadComments(ctx context.Context, q *store.Q, is Issue, jobIDs []string) error {
	if is.ResolvedAt == nil {
		return nil
	}
	var closer *string
	if err := q.Get(ctx, &closer, `SELECT actor_id FROM events WHERE issue_id = ? AND kind = 'issue.resolved' ORDER BY id DESC LIMIT 1`, is.ID); err != nil && !store.NotFound(err) {
		return err
	}
	return s.tellUnreadCommentsOf(ctx, q, is, deref(closer), jobIDs)
}

// tellUnreadCommentsOf tells each author once for each time the issue is finished, and never closer.
// A comment counts as read when a runner acknowledged it, or when another job of the issue that was
// made after it has started, as that one reads the issue with its comments.
func (s *Service) tellUnreadCommentsOf(ctx context.Context, q *store.Q, is Issue, closer string, jobIDs []string) error {
	if is.ResolvedAt == nil || is.DeletedAt != nil || len(jobIDs) == 0 {
		return nil
	}
	type unread struct {
		AuthorID string `db:"author_id"`
		InputID  string `db:"input_id"`
	}
	// A "mentioned" input also comes from a description: only one that followed a comment counts.
	var inputs filter
	inputs.in("i.job_id", jobIDs)
	inputs.in("i.kind", commentInputKinds)
	var found []unread
	args := append(slices.Clone(inputs.args), is.ID, is.ID)
	if err := q.Select(ctx, &found, `SELECT e.actor_id AS author_id, i.id AS input_id
		FROM agent_job_inputs i JOIN events e ON e.id = i.event_id
		WHERE `+inputs.String()+` AND i.delivered_at IS NULL AND e.actor_id IS NOT NULL
			AND (e.kind = 'comment.created' OR (SELECT p.kind FROM events p
				WHERE p.issue_id = e.issue_id AND p.id < e.id AND p.kind <> 'mentioned' ORDER BY p.id DESC LIMIT 1) = 'comment.created')
			AND NOT EXISTS (SELECT 1 FROM agent_job_inputs r JOIN agent_jobs rj ON rj.id = r.job_id
				WHERE rj.issue_id = ? AND r.event_id = i.event_id AND r.delivered_at IS NOT NULL)
			AND NOT EXISTS (SELECT 1 FROM agent_jobs l
				WHERE l.issue_id = ? AND l.id <> i.job_id AND l.id > e.id AND l.first_started_at IS NOT NULL)
		ORDER BY i.id`, args...); err != nil {
		return err
	}
	// A comment that waited for a job of its own has no input: the job says who wrote it.
	var jobs filter
	jobs.in("j.id", jobIDs)
	jobs.in("j.reason", commentInputKinds)
	var waiting []unread
	if err := q.Select(ctx, &waiting, `SELECT j.started_by AS author_id, '' AS input_id
		FROM agent_jobs j
		WHERE `+jobs.String()+` AND j.started_by IS NOT NULL AND j.attempt = 0 AND j.first_started_at IS NULL
			AND (SELECT e.kind FROM events e
				WHERE e.issue_id = j.issue_id AND e.actor_id = j.started_by AND e.id < j.id AND e.kind <> 'mentioned'
				ORDER BY e.id DESC LIMIT 1) = 'comment.created'
			AND NOT EXISTS (SELECT 1 FROM agent_jobs l
				WHERE l.issue_id = j.issue_id AND l.id > j.id AND l.first_started_at IS NOT NULL)
		ORDER BY j.id`, jobs.args...); err != nil {
		return err
	}
	found = append(found, waiting...)
	if len(found) == 0 {
		return nil
	}
	var p Project
	if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	now := s.clock().UnixMilli()
	for _, c := range found {
		if closer != "" {
			own, err := sameAgent(ctx, q, c.AuthorID, closer)
			if err != nil {
				return err
			}
			if own {
				continue
			}
		}
		if c.InputID != "" {
			if err := q.Exec(ctx, `UPDATE agent_job_inputs SET delivered_at = ? WHERE id = ? AND delivered_at IS NULL`, now, c.InputID); err != nil {
				return err
			}
		}
		var told bool
		if err := q.Get(ctx, &told, `SELECT EXISTS (SELECT 1 FROM events
			WHERE issue_id = ? AND kind = ? AND new_value = ?
				AND id > COALESCE((SELECT MAX(id) FROM events WHERE issue_id = ? AND kind = 'issue.reopened'), ''))`,
			is.ID, eventCommentUnread, c.AuthorID, is.ID); err != nil {
			return err
		}
		if told {
			continue
		}
		e := issueEvent(p, is.ID, eventCommentUnread).changed("", nil, &c.AuthorID)
		e.Tell = []string{c.AuthorID}
		if err := s.record(ctx, q, systemActor, e); err != nil {
			return err
		}
	}
	return nil
}

package service

import (
	"context"
	"maps"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
)

// eventCommentUnread tells the author of a comment that the issue was finished before an agent read it.
// It reaches the inbox only and starts nothing.
const eventCommentUnread = "agent.comment_unread"

// commentItem is one place where a comment waited for an agent: an input of a job, or a job made for
// the comment that never started.
type commentItem struct {
	JobID      string  `db:"job_id"`
	State      string  `db:"state"`
	EndedAt    *int64  `db:"ended_at"`
	RunnerGone bool    `db:"runner_gone"`
	Handed     bool    `db:"handed"`
	Read       bool    `db:"read"`
	InputID    string  `db:"input_id"`
	EventID    string  `db:"event_id"`
	EventKind  string  `db:"event_kind"`
	AuthorID   *string `db:"author_id"`
}

// waits reports whether the runner of the job may still say that the comment was read. reported is the
// job whose end is in hand, and a runner that was not heard of since before is not waited for.
func (c commentItem) waits(reported string, before int64) bool {
	switch {
	case c.JobID == reported || oneOf(c.State, jobDone, jobFailed):
		return false
	case !oneOf(c.State, jobCanceled, jobStopped):
		return true
	}
	return c.Handed && !c.RunnerGone && (c.EndedAt == nil || *c.EndedAt > before)
}

// tellUnreadComments tells the authors of unread comments on a finished issue. Whoever finished it is
// read from its history.
func (s *Service) tellUnreadComments(ctx context.Context, q *store.Q, is Issue, reported string) error {
	if is.ResolvedAt == nil {
		return nil
	}
	var closer *string
	if err := q.Get(ctx, &closer, `SELECT actor_id FROM events WHERE issue_id = ? AND kind = 'issue.resolved' ORDER BY id DESC LIMIT 1`, is.ID); err != nil && !store.NotFound(err) {
		return err
	}
	return s.tellUnreadCommentsOf(ctx, q, is, deref(closer), reported)
}

// tellUnreadCommentsOf looks at every comment of the issue that waited for an agent, whatever ended the
// job it waited on. A comment counts as read when a runner acknowledged it anywhere, or when a job made
// after it has started, as that one reads the issue with its comments. An author hears once of what
// they wrote up to then, and closer hears nothing. What was looked at is marked, and not again.
func (s *Service) tellUnreadCommentsOf(ctx context.Context, q *store.Q, is Issue, closer, reported string) error {
	if is.ResolvedAt == nil || is.DeletedAt != nil {
		return nil
	}
	var items []commentItem
	if err := q.Select(ctx, &items, `SELECT j.id AS job_id, j.state, j.ended_at, r.id IS NULL AS runner_gone,
			i.sent_at IS NOT NULL AS handed, i.delivered_at IS NOT NULL AS read, i.id AS input_id,
			e.id AS event_id, e.kind AS event_kind, e.actor_id AS author_id
		FROM agent_jobs j
		JOIN agent_job_inputs i ON i.job_id = j.id
		JOIN events e ON e.id = i.event_id
		LEFT JOIN runners r ON r.id = j.runner_id
		WHERE j.issue_id = ? AND i.kind IN ('comment', 'mentioned')
		ORDER BY i.id`, is.ID); err != nil {
		return err
	}
	// A comment that waited for a job of its own has no input: the job says who wrote it. A job that a
	// person started again in place lost when it first ran; if it was ever handed out, it counts as read.
	var jobs []commentItem
	if err := q.Select(ctx, &jobs, `SELECT j.id AS job_id, j.state, j.ended_at, r.id IS NULL AS runner_gone,
			j.attempt > 0 AS handed, (j.restarted_at IS NOT NULL AND j.attempt > 0) OR j.work_ms > 0 AS read,
			'' AS input_id, '' AS event_id, '' AS event_kind, j.started_by AS author_id
		FROM agent_jobs j
		LEFT JOIN runners r ON r.id = j.runner_id
		WHERE j.issue_id = ? AND j.reason IN ('comment', 'mentioned') AND j.started_by IS NOT NULL
			AND j.first_started_at IS NULL AND j.comment_settled_at IS NULL
		ORDER BY j.id`, is.ID); err != nil {
		return err
	}
	items = append(items, jobs...)
	if len(items) == 0 {
		return nil
	}

	comments := map[string][]commentItem{}
	for _, c := range items {
		comment := c.EventID
		if c.EventKind != "comment.created" {
			before := firstNonEmpty(c.EventID, c.JobID)
			var err error
			if comment, err = commentBefore(ctx, q, is.ID, deref(c.AuthorID), before); err != nil {
				return err
			}
		}
		comments[comment] = append(comments[comment], c)
	}
	var started []string
	if err := q.Select(ctx, &started, `SELECT id FROM agent_jobs WHERE issue_id = ? AND (first_started_at IS NOT NULL OR work_ms > 0)`, is.ID); err != nil {
		return err
	}

	var p Project
	if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	now := s.clock()
	before := now.Add(-resolvedReportGrace).UnixMilli()
	for _, comment := range slices.Sorted(maps.Keys(comments)) {
		at := comments[comment]
		read, waiting, holds := false, false, map[string]bool{}
		for _, c := range at {
			if c.Read {
				read = true
				continue
			}
			holds[c.JobID] = true
			waiting = waiting || c.waits(reported, before)
		}
		if waiting {
			continue
		}
		read = read || slices.ContainsFunc(started, func(job string) bool { return job > comment && !holds[job] })
		// An input or a job without a comment behind it, such as a mention in a description, tells nobody.
		if author := deref(at[0].AuthorID); comment != "" && !read && author != "" {
			if err := s.tellUnreadComment(ctx, q, p, is, comment, author, closer); err != nil {
				return err
			}
		}
		for _, c := range at {
			var err error
			switch {
			case c.InputID == "":
				err = q.Exec(ctx, `UPDATE agent_jobs SET comment_settled_at = ? WHERE id = ?`, now.UnixMilli(), c.JobID)
			case !c.Read:
				// What came from outside stays as it is: a delivered input of that kind marks its job as one
				// that worked with text from outside.
				err = q.Exec(ctx, `UPDATE agent_job_inputs SET delivered_at = ? WHERE id = ? AND delivered_at IS NULL AND NOT outside_job`, now.UnixMilli(), c.InputID)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// commentBefore is the event of the comment that a mention or a job of actor followed, or empty when
// what came before was the description of the issue.
func commentBefore(ctx context.Context, q *store.Q, issueID, actorID, before string) (string, error) {
	var e struct {
		ID   string `db:"id"`
		Kind string `db:"kind"`
	}
	err := q.Get(ctx, &e, `SELECT id, kind FROM events
		WHERE issue_id = ? AND actor_id = ? AND id < ?
			AND (kind IN ('comment.created', 'comment.updated', 'issue.created') OR field = 'description')
		ORDER BY id DESC LIMIT 1`, issueID, actorID, before)
	if store.NotFound(err) || err == nil && !oneOf(e.Kind, "comment.created", "comment.updated") {
		return "", nil
	}
	return e.ID, err
}

// tellUnreadComment puts the note in the inbox of author, unless they finished the issue themselves or
// have heard since they wrote the comment.
func (s *Service) tellUnreadComment(ctx context.Context, q *store.Q, p Project, is Issue, comment, author, closer string) error {
	if closer != "" {
		own, err := sameAgent(ctx, q, author, closer)
		if err != nil || own {
			return err
		}
	}
	var told bool
	if err := q.Get(ctx, &told, `SELECT EXISTS (SELECT 1 FROM events WHERE issue_id = ? AND kind = ? AND new_value = ? AND id > ?)`,
		is.ID, eventCommentUnread, author, comment); err != nil || told {
		return err
	}
	e := issueEvent(p, is.ID, eventCommentUnread).changed("", nil, &author)
	e.Tell = []string{author}
	return s.record(ctx, q, systemActor, e)
}

package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/webhook"
)

const (
	// maxAttempts is the first try and the retries of webhook.RetryDelay, which
	// mails use too. A job that reached it counts as failed.
	maxAttempts = 7
	// A try is given up long before its lease ends. After a crash the work is
	// taken up again when the lease is over.
	lease = 2 * time.Minute

	agentPatience = 10 * time.Minute
	trashLifetime = 30 * 24 * time.Hour
	keepFinished  = 30 * 24 * time.Hour
	unusedFiles   = 24 * time.Hour
	// Someone whose reminder could not be made in time still gets it this long.
	overdueWindow = 48 * time.Hour
)

func ago(d time.Duration) int64 { return store.Now() - d.Milliseconds() }

// DeliverDue sends the mails and webhooks that are due. Both can wait for slow
// servers, so neither holds the other back.
func (s *Service) DeliverDue(ctx context.Context) error {
	var mails error
	var running sync.WaitGroup
	running.Go(func() { mails = s.runJobs(ctx) })
	hooks := s.sendDeliveries(ctx)
	running.Wait()
	return errors.Join(mails, hooks)
}

type job struct {
	ID       string `db:"id"`
	Kind     string `db:"kind"`
	Payload  string `db:"payload"`
	Attempts int    `db:"attempts"`
}

func (s *Service) runJobs(ctx context.Context) error {
	q := s.DB.Q()
	// What was done is written down even when the server is stopping.
	saving := context.WithoutCancel(ctx)
	for ctx.Err() == nil {
		var j job
		now := store.Now()
		err := q.Get(ctx, &j, `SELECT id, kind, payload, attempts FROM jobs WHERE attempts < ? AND run_at <= ? AND (locked_until IS NULL OR locked_until <= ?)
			ORDER BY run_at, id LIMIT 1`, maxAttempts, now, now)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `UPDATE jobs SET attempts = attempts + 1, locked_until = ? WHERE id = ? AND attempts = ?`, now+lease.Milliseconds(), j.ID, j.Attempts)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		j.Attempts++
		failure := s.runJob(ctx, j)
		if failure == nil {
			if err := q.Exec(saving, `DELETE FROM jobs WHERE id = ?`, j.ID); err != nil {
				return err
			}
			continue
		}
		if ctx.Err() != nil {
			return q.Exec(saving, `UPDATE jobs SET attempts = attempts - 1, locked_until = NULL WHERE id = ?`, j.ID)
		}
		delay, again := webhook.RetryDelay(j.Attempts)
		s.Log.Warn("a job failed", "kind", j.Kind, "id", j.ID, "attempt", j.Attempts, "again", again, "err", failure)
		// The next one probably meets the same broken server, so it waits for the next round.
		return q.Exec(saving, `UPDATE jobs SET locked_until = NULL, run_at = ?, last_error = ? WHERE id = ?`,
			store.Now()+delay.Milliseconds(), shorten(failure.Error()), j.ID)
	}
	return nil
}

func (s *Service) runJob(ctx context.Context, j job) error {
	raw, err := s.unseal("job:"+j.Kind, j.Payload)
	if err != nil {
		return err
	}
	switch j.Kind {
	case "mail":
		return s.sendMail(ctx, fromJSON[Mail](raw))
	case "reset":
		return s.mailReset(ctx, fromJSON[string](raw))
	case "notifications":
		return s.mailWaiting(ctx, fromJSON[plannedMail](raw))
	}
	return fmt.Errorf("unknown kind of job %q", j.Kind)
}

func shorten(message string) string {
	r := []rune(message)
	return string(r[:min(len(r), 500)])
}

// MarkIdleAgents shows issues whose agent has not started in time.
func (s *Service) MarkIdleAgents(ctx context.Context) error {
	var ids []string
	before := ago(agentPatience)
	if err := s.DB.Q().Select(ctx, &ids, `SELECT id FROM issues WHERE agent_state = 'queued' AND agent_state_at <= ?
		AND NOT EXISTS (SELECT 1 FROM agent_jobs j WHERE j.issue_id = issues.id AND j.state IN ('queued', 'waiting', 'running'))`, before); err != nil {
		return err
	}
	for _, id := range ids {
		err := s.DB.Tx(ctx, func(q *store.Q) error {
			n, err := q.ExecN(ctx, `UPDATE issues SET agent_state = 'not_started', agent_state_at = ? WHERE id = ? AND agent_state = 'queued' AND agent_state_at <= ?
				AND NOT EXISTS (SELECT 1 FROM agent_jobs j WHERE j.issue_id = issues.id AND j.state IN ('queued', 'waiting', 'running'))`,
				store.Now(), id, before)
			if err != nil || n == 0 {
				return err
			}
			p, err := projectWith(ctx, q, id)
			if err != nil {
				return err
			}
			return s.announce(ctx, q, systemActor, issueEvent(p, id, "issue.updated"))
		})
		if err != nil {
			return err
		}
	}
	return nil
}

type reminder struct {
	IssueID     string  `db:"issue_id"`
	ProjectID   string  `db:"project_id"`
	WorkspaceID string  `db:"workspace_id"`
	DueDate     string  `db:"due_date"`
	UserID      string  `db:"user_id"`
	TimeZone    string  `db:"time_zone"`
	Minutes     int64   `db:"minutes"`
	Kinds       *string `db:"kinds"`
	RuleEnabled *bool   `db:"rule_enabled"`
	RuleProject *string `db:"rule_projects"`
	// Changed is when the issue last got a due date or an assignee.
	Changed int64 `db:"changed"`
}

const remindDueSQL = `SELECT i.id AS issue_id, i.project_id, p.workspace_id, i.due_date, u.id AS user_id, u.time_zone,
			COALESCE(n.due_reminder_minutes, ?) AS minutes, n.kinds, r.enabled AS rule_enabled, r.project_ids AS rule_projects,
			COALESCE((SELECT MAX(c.created_at) FROM events c WHERE c.issue_id = i.id AND c.via <> 'import'
				AND (c.kind = 'issue.created' OR c.field IN ('due_date', 'assignee_id'))), 0) AS changed
		FROM issues i JOIN projects p ON p.id = i.project_id
		JOIN workspace_members wm ON wm.workspace_id = p.workspace_id
		JOIN users u ON u.id = wm.user_id
		LEFT JOIN notification_settings n ON n.user_id = u.id
		LEFT JOIN notification_rules r ON r.user_id = u.id AND r.workspace_id = p.workspace_id
		WHERE i.due_date >= ? AND i.due_date <= ? AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL AND p.archived_at IS NULL
			AND u.kind = 'human' AND u.disabled_at IS NULL
			AND (i.assignee_id = u.id OR EXISTS (SELECT 1 FROM watchers w WHERE w.user_id = u.id AND w.issue_id = i.id))
		ORDER BY i.id, u.id`

func remindDueArgs(first, last string) []any {
	return []any{defaultDueReminder, first, last}
}

// RemindDue tells the assignee and the watchers of open issues that the due
// date comes near, each at the time they chose, and once more when it is over.
// The history has one event for everybody; its notifications show who was told.
// People can delete those, so only what became due since the last run counts.
func (s *Service) RemindDue(ctx context.Context) error {
	q := s.DB.Q()
	var lead int64
	if err := q.Get(ctx, &lead, `SELECT COALESCE(MAX(due_reminder_minutes), 0) FROM notification_settings`); err != nil {
		return err
	}
	now := time.Now()
	raw, err := setting(ctx, q, "reminded_until", "0")
	if err != nil {
		return err
	}
	since, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return err
	}
	first := now.Add(-overdueWindow - 48*time.Hour).UTC().Format(time.DateOnly)
	last := now.Add(time.Duration(max(lead, defaultDueReminder))*time.Minute + 24*time.Hour).UTC().Format(time.DateOnly)
	var rows []reminder
	if err := q.Select(ctx, &rows, remindDueSQL, remindDueArgs(first, last)...); err != nil {
		return err
	}
	audiences := map[string]map[string]bool{}
	for _, r := range rows {
		kind := r.due(now, since)
		if kind == "" || !wants("due", r.ProjectID, r.Kinds, r.RuleEnabled, r.RuleProject) {
			continue
		}
		if audiences[r.ProjectID] == nil {
			audience, err := s.audience(ctx, q, r.WorkspaceID, r.ProjectID)
			if err != nil {
				return err
			}
			audiences[r.ProjectID] = audience
		}
		if !audiences[r.ProjectID][r.UserID] {
			continue
		}
		if err := s.remind(ctx, r, kind); err != nil {
			return err
		}
	}
	if err := s.queueDue(ctx, now, since); err != nil {
		return err
	}
	return saveSetting(ctx, q, "reminded_until", strconv.FormatInt(now.UnixMilli(), 10))
}

// due returns the kind of event that r should hear about now, if any. since is
// the time of the last run.
func (r reminder) due(now time.Time, since int64) string {
	zone, err := time.LoadLocation(r.TimeZone)
	if err != nil {
		zone = time.UTC
	}
	end, err := endOf(r.DueDate, zone)
	if err != nil {
		return ""
	}
	begin := end.Add(-time.Duration(r.Minutes) * time.Minute)
	isNew := func(from time.Time) bool { return max(from.UnixMilli(), r.Changed) > since }
	switch {
	case !now.Before(end):
		if isNew(end) && now.Before(end.Add(overdueWindow)) {
			return "issue.overdue"
		}
	case !now.Before(begin) && isNew(begin):
		return "issue.due"
	}
	return ""
}

func (s *Service) remind(ctx context.Context, r reminder, kind string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		e, open, err := r.event(ctx, q, kind)
		if err != nil || !open {
			return err
		}
		var told bool
		if err := q.Get(ctx, &told, `SELECT EXISTS (SELECT 1 FROM notifications WHERE event_id = ? AND user_id = ?)`, e.ID, r.UserID); err != nil || told {
			return err
		}
		return s.addNotifications(ctx, q, e, "due", []string{r.UserID})
	})
}

// event finds or writes the entry of the history about a due date. open is
// false when the issue was finished or moved in the meantime. While one server
// takes over from another both may be here, so the issue is locked.
func (r reminder) event(ctx context.Context, q *store.Q, kind string) (e Event, open bool, err error) {
	if err := q.Share(ctx, "workspaces", r.WorkspaceID); err != nil {
		return e, false, err
	}
	if err := q.Lock(ctx, "issues", r.IssueID); err != nil {
		return e, false, err
	}
	if err := q.Get(ctx, &open, `SELECT EXISTS (SELECT 1 FROM issues WHERE id = ? AND due_date = ? AND resolved_at IS NULL AND deleted_at IS NULL)`,
		r.IssueID, r.DueDate); err != nil || !open {
		return e, false, err
	}
	var found []Event
	if err := q.Select(ctx, &found, `SELECT * FROM events WHERE issue_id = ? AND kind = ? AND new_value = ? ORDER BY id LIMIT 1`, r.IssueID, kind, r.DueDate); err != nil {
		return e, false, err
	}
	if len(found) > 0 {
		found[0].CreatedAt = store.Now()
		return found[0], true, nil
	}
	e, err = insertEvent(ctx, q, systemActor, Event{WorkspaceID: r.WorkspaceID, ProjectID: &r.ProjectID, IssueID: &r.IssueID, Kind: kind, NewValue: &r.DueDate})
	return e, true, err
}

// wants says whether someone hears about a kind of event in a project. The
// arguments are columns of notification_settings and notification_rules, null
// without a row. A list of projects does not silence the shared wiki.
func wants(kind, projectID string, kinds *string, ruleEnabled *bool, ruleProjects *string) bool {
	if kinds != nil && !slices.Contains(fromJSON[[]string](*kinds), kind) {
		return false
	}
	if ruleEnabled == nil {
		return true
	}
	return *ruleEnabled && (ruleProjects == nil || projectID == "" || slices.Contains(fromJSON[[]string](*ruleProjects), projectID))
}

// CleanUp removes what has served its time.
func (s *Service) CleanUp(ctx context.Context) error {
	now := store.Now()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		for _, x := range []struct {
			query  string
			before int64
		}{
			{`DELETE FROM issues WHERE deleted_at < ?`, ago(trashLifetime)},
			{`DELETE FROM pages WHERE deleted_at < ?`, ago(trashLifetime)},
			{`DELETE FROM sessions WHERE expires_at < ?`, now},
			{`DELETE FROM oauth_codes WHERE expires_at < ?`, now},
			{`DELETE FROM oauth_tokens WHERE expires_at < ?`, now},
			{`DELETE FROM password_resets WHERE expires_at < ?`, now},
			{`DELETE FROM email_verifications WHERE expires_at < ?`, now},
			{`DELETE FROM file_tickets WHERE expires_at <= ?`, s.clock().UnixMilli()},
			// Expired ones stay in the list for a while, to be renewed.
			{`DELETE FROM invitations WHERE expires_at < ?`, ago(keepFinished)},
			{`DELETE FROM api_keys WHERE revoked_at < ?`, ago(keepFinished)},
			{`DELETE FROM jobs WHERE attempts >= ` + strconv.Itoa(maxAttempts) + ` AND run_at < ?`, ago(keepFinished)},
			{`DELETE FROM notification_mails WHERE mail_at < ?`, ago(mailPause)},
			{`DELETE FROM webhook_deliveries WHERE state <> 'pending' AND created_at < ?`, ago(keepFinished)},
			{`DELETE FROM automation_runs WHERE state <> 'queued' AND created_at < ?`, ago(keepRuns)},
			{`DELETE FROM automation_runs WHERE state = 'skipped' AND created_at < ?`, ago(keepSkippedRuns)},
			{`DELETE FROM lead_stuck_events WHERE resolved_at IS NOT NULL AND resolved_at < ?`, ago(keepFinished)},
			{`DELETE FROM lead_no_next_events WHERE resolved_at IS NOT NULL AND resolved_at < ?`, ago(keepFinished)},
			{`DELETE FROM release_ready_wakes WHERE woken_at < ?
				AND NOT EXISTS (SELECT 1 FROM releases r WHERE r.id = release_ready_wakes.release_id AND r.state = 'planned')
				AND NOT EXISTS (SELECT 1 FROM release_stalls rs WHERE rs.release_id = release_ready_wakes.release_id AND rs.resolved_at IS NULL)`, ago(keepFinished)},
			{`DELETE FROM release_stalls WHERE resolved_at IS NOT NULL AND resolved_at < ?`, ago(keepFinished)},
			{`DELETE FROM undelivered_agent_message_notices WHERE delivered_at IS NOT NULL AND delivered_at < ?`, ago(keepFinished)},
			{`DELETE FROM release_news_told WHERE scope_kind = 'key' AND told_at < ? AND NOT EXISTS (SELECT 1 FROM api_keys k WHERE k.id = release_news_told.scope_id)`, ago(keepFinished)},
			{`DELETE FROM mailbox_items WHERE item LIKE 'wake_lost:%' AND woken_at < ? AND NOT EXISTS (SELECT 1 FROM api_keys k WHERE k.id = SUBSTR(mailbox_items.item, 11))`, ago(keepFinished)},
			// Uploads that no text took over, and avatars that were replaced.
			{`DELETE FROM files WHERE workspace_id IS NOT NULL AND issue_id IS NULL AND page_id IS NULL AND template_id IS NULL AND standard_id IS NULL AND created_at < ?`, ago(unusedFiles)},
			{`DELETE FROM files WHERE workspace_id IS NULL AND created_at < ?
				AND NOT EXISTS (SELECT 1 FROM users u WHERE u.avatar_file_id = files.id)`, ago(unusedFiles)},
		} {
			if err := q.Exec(ctx, x.query, x.before); err != nil {
				return err
			}
		}
		if err := s.cleanRunnerCodes(ctx, q); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.trimJobSteps(ctx); err != nil {
		return err
	}
	if err := s.waitGoneRunnerJobs(ctx); err != nil {
		return err
	}
	if err := s.trimCalls(ctx); err != nil {
		return err
	}
	return s.sweepFiles(ctx)
}

func (s *Service) sweepFiles(ctx context.Context) error {
	q := s.DB.Q()
	var known []string
	if err := q.Select(ctx, &known, `SELECT DISTINCT sha256 FROM files`); err != nil {
		return err
	}
	used := make(map[string]bool, len(known))
	for _, sha := range known {
		used[sha] = true
	}
	removed, err := s.Files.Sweep(ctx, time.Now().Add(-unusedFiles), func(sha string) (bool, error) {
		if used[sha] {
			return true, nil
		}
		var n int
		err := q.Get(ctx, &n, `SELECT COUNT(*) FROM files WHERE sha256 = ?`, sha)
		return n > 0, err
	})
	if removed > 0 {
		s.Log.Info("removed unused files", "count", removed)
	}
	return err
}

package service

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/mailer"
	"github.com/emresimseeek/kura/internal/store"
)

// Event is one entry of the history. For changes, Field names what changed and
// the values are IDs or plain text as stored. For field "links", an added link
// stores the other issue ID in NewValue while a removed link stores
// "<kind>:<issueID>" in OldValue from that issue's side (older entries hold a
// plain issue ID); HistoryPage resolves readable, non-trashed keys in OldKey
// and NewKey. comment.created carries the comment ID in NewValue.
//
// Kinds: {workspace,member,project,status,type,field,sprint,release,issue,page,
// comment}.{created,updated,deleted}, issue.restored, page.restored,
// issue.resolved, issue.reopened, issue.due, issue.overdue, mentioned,
// agent.assigned, agent.approval_needed, agent.quiet, agent.asked, agent.answered,
// agent.withdrew, agent.stopped and agent.removed. For a plan the three about questions have
// "plan", "approved" or "sent_back" in OldValue. agent.stopped has the agent in NewValue.
// issue.children_done says that the last child of an issue is finished, with an error code in
// NewValue when the issue itself could not be, and issue.planned how many issues one call made,
// this one among them. release.taken_over, issue.taken_over and
// repository.moved have a number in NewValue. issue.reopened has in OldValue when the issue had
// been finished, where one issue was changed. Reports should count issue.resolved and issue.reopened,
// which stay right when statuses are changed or deleted later.
type Event struct {
	ID          string  `db:"id" json:"id"`
	WorkspaceID string  `db:"workspace_id" json:"workspace_id"`
	ProjectID   *string `db:"project_id" json:"project_id"`
	IssueID     *string `db:"issue_id" json:"issue_id"`
	PageID      *string `db:"page_id" json:"page_id"`
	ActorID     *string `db:"actor_id" json:"actor_id"`
	Via         string  `db:"via" json:"via" enum:"web,api,mcp,import,system"`
	Kind        string  `db:"kind" json:"kind"`
	Field       string  `db:"field" json:"field"`
	OldValue    *string `db:"old_value" json:"old_value"`
	NewValue    *string `db:"new_value" json:"new_value"`
	CreatedAt   int64   `db:"created_at" json:"created_at"`
	// APIKeyID is the key that made the change. Only the database tells it.
	APIKeyID *string `db:"api_key_id" json:"-"`
	// JobID is the active runner job that made the change, if any.
	JobID *string `db:"job_id" json:"-"`
	// ActionID is the same for all that one request of a person changed, see Undo.
	ActionID *string `db:"action_id" json:"-"`

	// Automation is the name of the rule that made the change, in answers that show the history.
	Automation string `db:"-" json:"automation,omitempty" doc:"The automation that made the change. actor_id is whose rights it used"`
	// OldKey and NewKey carry the current key of the linked issue in OldValue or
	// NewValue on issue history entries for field "links", when readable and not trashed.
	OldKey string `db:"-" json:"old_key,omitempty" doc:"Current key of the linked issue in old_value, when readable and not trashed"`
	NewKey string `db:"-" json:"new_key,omitempty" doc:"Current key of the linked issue in new_value, when readable and not trashed"`
	// Mentions are the users newly named in the text this event is about.
	Mentions []string `db:"-" json:"-"`
	// Quiet events notify nobody. They belong to a change of many issues, and
	// open browsers hear of all of them in one message about the project.
	Quiet bool `db:"-" json:"-"`
	// BySystem events are what Kura did because of a change. The history does
	// not name the person who made that.
	BySystem bool `db:"-" json:"-"`
	// Tell are the users to notify, for kinds that do not find them on their own.
	Tell []string `db:"-" json:"-"`
	// Skip are users who must not be notified for this event (already told by a companion event).
	Skip []string `db:"-" json:"-"`
	// CanUndo events are changes that their author can take back.
	CanUndo bool `db:"-" json:"-"`
	// Rejoins are the releases that an issue is in again which Undo finishes again. It
	// joins no other one by itself. nil for every other event.
	Rejoins []string `db:"-" json:"-"`
	// Ref is the comment, sprint or release behind the event, and Texts are the
	// texts it changed when Field does not say so. Only webhooks tell them.
	Ref   string   `db:"-" json:"-"`
	Texts []string `db:"-" json:"-"`
	// Issues are those that repository.moved counts. Whoever follows one hears of it.
	Issues []string `db:"-" json:"-"`
}

// systemActor is for scheduled work.
var systemActor = Actor{Name: "Kura", Via: "system"}

func projectEvent(p Project, kind string) Event {
	return Event{WorkspaceID: p.WorkspaceID, ProjectID: &p.ID, Kind: kind}
}

func issueEvent(p Project, issueID, kind string) Event {
	return Event{WorkspaceID: p.WorkspaceID, ProjectID: &p.ID, IssueID: &issueID, Kind: kind}
}

func (c container) event(kind string) Event {
	return Event{WorkspaceID: c.WorkspaceID, ProjectID: optional(c.ProjectID), IssueID: c.IssueID, PageID: c.PageID, Kind: kind}
}

func (e Event) changed(field string, before, after *string) Event {
	e.Field, e.OldValue, e.NewValue = field, before, after
	return e
}

// changes collects one event for each field that differs.
type changes []Event

// add compares two values as they are stored. Empty ones become null.
func (c *changes) add(e Event, field, before, after string) {
	if before != after {
		*c = append(*c, e.changed(field, optional(before), optional(after)))
	}
}

// addText names a long text that changed, without its content.
func (c *changes) addText(e Event, field, before, after string) {
	if before != after {
		*c = append(*c, e.changed(field, nil, nil))
	}
}

// record writes events to the history, notifies people, queues webhooks and,
// after the commit, tells open browsers. Everyone hears only what they can read.
func (s *Service) record(ctx context.Context, q *store.Q, a Actor, events ...Event) error {
	joined, err := followReleases(ctx, q, a, events)
	if err != nil {
		return err
	}
	events = slices.Concat(events, joined)
	type subject struct{ workspace, project, page, kind string }
	known := map[subject]map[string]bool{}
	sent := map[live.Message]bool{}
	for _, e := range events {
		e.Quiet = e.Quiet || a.Quiet
		privateQ := isStandaloneQuestionEvent(e)
		about := subject{e.WorkspaceID, deref(e.ProjectID), deref(e.PageID), ""}
		if about.project == "" && about.page == "" {
			about.kind = e.Kind
		}
		var audience map[string]bool
		var ok bool
		if !privateQ {
			audience, ok = known[about]
		}
		if !ok {
			if audience, err = s.readers(ctx, q, e); err != nil {
				return err
			}
			if !privateQ {
				known[about] = audience
			}
		}
		by := a
		if e.BySystem {
			by = systemActor
			by.rule = a.rule
		}
		if e, err = insertEvent(ctx, q, by, e); err != nil {
			return err
		}
		if !privateQ {
			if err := s.collect(ctx, q, a, e); err != nil {
				return err
			}
		}
		if err := s.notify(ctx, q, a, e, audience); err != nil {
			return err
		}
		if err := s.onIssueReleaseEvent(ctx, q, e); err != nil {
			return err
		}
		// A review may be owed until a question of the issue is closed.
		if e.IssueID != nil && oneOf(e.Kind, "agent.answered", "agent.withdrew", "question.answered", "question.plan_decided", "question.closed") {
			issueID := *e.IssueID
			if err := q.BeforeCommit(func() error { return s.tryOwedReview(ctx, q, issueID, "") }); err != nil {
				return err
			}
		}
		if a.Via != "import" {
			switch {
			case e.Kind == "issue.reopened" && e.IssueID != nil:
				if _, err := s.notifyReportReopened(ctx, q, *e.IssueID); err != nil {
					return err
				}
			case e.Kind == "issue.resolved" && e.IssueID != nil:
				if err := s.notifyReportIssueReleased(ctx, q, *e.IssueID, nil); err != nil {
					return err
				}
			case e.Kind == "issue.updated" && e.Field == "release_ids" && e.IssueID != nil && e.NewValue != nil:
				if added := addedReleaseIDs(deref(e.OldValue), *e.NewValue); len(added) > 0 {
					if err := s.notifyReportIssueReleased(ctx, q, *e.IssueID, added); err != nil {
						return err
					}
				}
			case e.Kind == "release.updated" && e.Field == "state" && deref(e.NewValue) == "released" && e.Ref != "" && !e.Quiet:
				var relName string
				if err := q.Get(ctx, &relName, `SELECT name FROM releases WHERE id = ?`, e.Ref); err != nil && !store.NotFound(err) {
					return err
				} else if err == nil {
					if err := s.notifyReportsReleased(ctx, q, e.Ref, relName); err != nil {
						return err
					}
				}
			}
		}
		m := e.message()
		// The browser of whoever caused it knows already.
		if m.ActorID = a.UserID; !sent[m] {
			sent[m] = true
			s.publish(q, m, audience)
		}
	}
	return nil
}

// announce tells open browsers about a change that has no place in the history.
func (s *Service) announce(ctx context.Context, q *store.Q, a Actor, e Event) error {
	audience, err := s.readers(ctx, q, e)
	if err != nil {
		return err
	}
	e.ActorID = optional(a.UserID)
	s.publish(q, e.message(), audience)
	return nil
}

func (e Event) message() live.Message {
	m := live.Message{Kind: e.Kind, WorkspaceID: e.WorkspaceID, ProjectID: deref(e.ProjectID), IssueID: deref(e.IssueID),
		PageID: deref(e.PageID), ActorID: deref(e.ActorID)}
	if e.Quiet {
		m.IssueID = ""
	}
	return m
}

func (s *Service) publish(q *store.Q, m live.Message, audience map[string]bool) {
	q.AfterCommit(func() { s.Live.Publish(m, func(userID string) bool { return audience[userID] }) })
}

func insertEvent(ctx context.Context, q *store.Q, a Actor, e Event) (Event, error) {
	e.ID, e.ActorID, e.APIKeyID, e.JobID, e.Via, e.CreatedAt = store.NewID(), optional(a.UserID), optional(a.KeyID), optional(a.JobID), a.Via, store.Now()
	e.ActionID = actionOf(ctx, q, e)
	if about := subjectOf(ctx); about != nil {
		about.note(true, e.WorkspaceID, deref(e.ProjectID), deref(e.IssueID), deref(e.PageID))
	}
	if err := q.Insert(ctx, "events", "id, workspace_id, project_id, issue_id, page_id, actor_id, api_key_id, job_id, via, kind, field, old_value, new_value, action_id, created_at",
		e.ID, e.WorkspaceID, e.ProjectID, e.IssueID, e.PageID, e.ActorID, e.APIKeyID, e.JobID, e.Via, e.Kind, e.Field, e.OldValue, e.NewValue, e.ActionID, e.CreatedAt); err != nil {
		return e, err
	}
	if strings.HasPrefix(e.Kind, "automation.") && e.Ref != "" {
		name := deref(e.NewValue)
		if e.Kind == "automation.stopped" || e.Kind == "automation.notice" {
			name = deref(e.OldValue)
		}
		return e, q.Insert(ctx, "automation_events", "event_id, rule_id, rule_name", e.ID, e.Ref, name)
	}
	if a = a.withRule(ctx); a.rule == nil || a.rule.RuleID == "" {
		return e, nil
	}
	return e, q.Insert(ctx, "automation_events", "event_id, rule_id, rule_name", e.ID, a.rule.RuleID, a.rule.Name)
}

// Notifications

// notify adds e to inboxes. audience limits it to people who can see the subject.
func (s *Service) notify(ctx context.Context, q *store.Q, a Actor, e Event, audience map[string]bool) error {
	if e.Quiet {
		return nil
	}
	reachable := func(users []string) []string {
		return slices.DeleteFunc(slices.Clone(users), func(id string) bool { return id == a.UserID || !audience[id] || slices.Contains(e.Skip, id) })
	}
	mentioned := reachable(e.Mentions)
	for _, id := range mentioned {
		m, err := insertEvent(ctx, q, a, Event{WorkspaceID: e.WorkspaceID, ProjectID: e.ProjectID, IssueID: e.IssueID, PageID: e.PageID,
			Kind: "mentioned", NewValue: &id, Ref: e.Ref})
		if err != nil {
			return err
		}
		if err := s.collect(ctx, q, a, m); err != nil {
			return err
		}
		if err := s.addNotifications(ctx, q, m, "mentioned", []string{id}); err != nil {
			return err
		}
		if err := s.watch(ctx, q, id, e.IssueID, e.PageID); err != nil {
			return err
		}
	}

	kind := e.notificationKind()
	var users []string
	var err error
	switch {
	case kind == "" || kind == "mentioned":
		return nil
	case isMailboxOnlyKind(e.Kind):
		if e.Kind == "agent.messaged" {
			err = q.Select(ctx, &users, `SELECT id FROM users WHERE id = ? AND agent_type = 'program' AND disabled_at IS NULL`, e.NewValue)
		} else if len(e.Tell) > 0 {
			users = e.Tell
		} else if oneOf(e.Kind, "question.asked_back", "question.noted") && e.IssueID != nil && deref(e.OldValue) == "target" {
			users, err = responsibleFor(ctx, q, *e.IssueID, audience)
		}
		if err == nil && len(users) > 0 {
			err = s.mailArrivedForUsers(ctx, q, users...)
		}
	case e.Kind == "agent.approval_needed":
		err = q.Select(ctx, &users, `SELECT owner_id FROM users WHERE id = ? AND owner_id IS NOT NULL`, e.NewValue)
	case e.Kind == "agent.brain_pending":
		err = q.Select(ctx, &users, `SELECT owner_id FROM users WHERE id = ? AND owner_id IS NOT NULL`, e.OldValue)
	case e.Kind == "agent.proposal_created":
		err = q.Select(ctx, &users, `SELECT owner_id FROM users WHERE id = ? AND owner_id IS NOT NULL`, e.OldValue)
	case e.Kind == "agent.asked":
		var to []string
		to, err = queryQuestionReceiverIDs(ctx, q, deref(e.NewValue))
		if err != nil {
			return err
		}
		if len(to) > 0 {
			users = to
		} else if e.IssueID != nil {
			var hasRows bool
			if err = q.Get(ctx, &hasRows, `SELECT `+questionHasReceiversSQL("x")+` FROM questions x WHERE x.id = ?`, e.NewValue); err != nil {
				return err
			}
			if !hasRows {
				users, err = responsibleFor(ctx, q, *e.IssueID, audience)
			}
		}
		if err == nil && len(users) > 0 {
			s.mailArrived(q, users...)
		}
	case e.Kind == "agent.passed_question", e.Kind == "agent.passed_plan":
		users, err = queryQuestionReceiverIDs(ctx, q, deref(e.NewValue))
		if err == nil && len(users) > 0 {
			s.mailArrived(q, users...)
		}
	case e.Kind == "agent.quiet", e.Kind == "agent.job_failed", e.Kind == "agent.ci_exhausted":
		users, err = responsibleFor(ctx, q, *e.IssueID, audience)
	case e.Kind == "agent.unpushed_after_merge", e.Kind == "agent.message_undelivered", e.Kind == eventCommentUnread:
		users = e.Tell
	case strings.HasPrefix(e.Kind, "automation."):
		users = e.Tell
	case oneOf(e.Kind, "issue.children_done", "issue.planned", "issue.review_needed", "issue.merge_refused", "release.tag_announced", "release.tag_stopped", "release.tag_cancelled", "release.tag_workflow_blocked", "release.tag_run_failed", "release.tag_refused"):
		users = e.Tell
	case kind == "assigned":
		users = []string{*e.NewValue}
	case e.Kind == "repository.moved":
		err = q.SelectIn(ctx, &users, `SELECT user_id FROM watchers WHERE issue_id IN (?)
			UNION SELECT assignee_id FROM issues WHERE id IN (?) AND assignee_id IS NOT NULL`, e.Issues, e.Issues)
	default:
		err = q.Select(ctx, &users, `SELECT user_id FROM watchers WHERE issue_id = ? OR page_id = ?
			UNION SELECT assignee_id FROM issues WHERE id = ? AND assignee_id IS NOT NULL`, e.IssueID, e.PageID, e.IssueID)
	}
	if err != nil {
		return err
	}
	users = slices.DeleteFunc(reachable(users), func(id string) bool { return slices.Contains(mentioned, id) })
	return s.addNotifications(ctx, q, e, kind, users)
}

// notificationKind is the kind of notification that e gives, as people choose it
// in their settings, or empty.
func (e Event) notificationKind() string {
	switch {
	case e.Kind == "agent.quiet" && e.IssueID != nil:
		return ""
	case isMailboxOnlyKind(e.Kind):
		return e.Kind
	case e.Kind == "mentioned":
		return "mentioned"
	case strings.HasPrefix(e.Kind, "automation."), e.Field == "assignee_id" && e.NewValue != nil, oneOf(e.Kind, "agent.approval_needed", "agent.quiet", "agent.asked", "agent.passed_question", "agent.passed_plan", "agent.job_failed", "agent.ci_exhausted", "agent.unpushed_after_merge", "agent.message_undelivered", eventCommentUnread, "agent.proposal_created", "agent.brain_pending", "issue.planned", "issue.review_needed", "issue.merge_refused", "release.tag_announced", "release.tag_stopped", "release.tag_cancelled", "release.tag_workflow_blocked", "release.tag_run_failed", "release.tag_refused"):
		return "assigned"
	case e.Kind == "comment.created":
		return "commented"
	case e.Field == "status_id", oneOf(e.Kind, "issue.children_done", "repository.moved"):
		return "status"
	case e.Kind == "issue.due", e.Kind == "issue.overdue":
		return "due"
	}
	return ""
}

// topic is the same for changes that make an earlier notification of them out of
// date: one person who changes the status, the assignee or the mentions in one
// text again. Comments, approvals, merge refusals and reminders are news of their own.
func (e Event) topic() *string {
	kind := e.notificationKind()
	if isMailboxOnlyKind(e.Kind) || e.Kind == "issue.merge_refused" || e.Kind == "agent.message_undelivered" || e.Kind == eventCommentUnread || (kind != "mentioned" && e.Field == "") || kind == "due" {
		return nil
	}
	return optional(kind + ":" + e.subject() + ":" + e.Ref + ":" + deref(e.ActorID))
}

// subject is the ID of the issue or page that e is about, or else of the project.
func (e Event) subject() string {
	return cmp.Or(deref(e.IssueID), deref(e.PageID), deref(e.ProjectID))
}

// recipient is someone with the settings that decide what reaches them.
type recipient struct {
	ID          string  `db:"id"`
	Address     *string `db:"email"`
	Locale      string  `db:"locale"`
	ByEmail     bool    `db:"by_email"`
	Kinds       *string `db:"kinds"`
	RuleEnabled *bool   `db:"rule_enabled"`
	RuleProject *string `db:"rule_projects"`
}

func (r recipient) wants(kind, projectID string) bool {
	return wants(kind, projectID, r.Kinds, r.RuleEnabled, r.RuleProject)
}

func recipients(ctx context.Context, q *store.Q, workspaceID string, users []string) ([]recipient, error) {
	var people []recipient
	// A rule for the workspace goes before the personal settings. Mail goes only
	// to addresses that are known to belong to the person.
	return people, q.SelectIn(ctx, &people, `SELECT u.id, u.email, u.locale, n.kinds, r.enabled AS rule_enabled, r.project_ids AS rule_projects,
			COALESCE(r.email, n.email, FALSE) AND u.email_verified_at IS NOT NULL AS by_email
		FROM users u LEFT JOIN notification_settings n ON n.user_id = u.id
		LEFT JOIN notification_rules r ON r.user_id = u.id AND r.workspace_id = ?
		WHERE u.disabled_at IS NULL AND u.id IN (?) ORDER BY u.id`, workspaceID, users)
}

func (s *Service) addNotifications(ctx context.Context, q *store.Q, e Event, kind string, users []string) error {
	if len(users) == 0 {
		return nil
	}
	people, err := recipients(ctx, q, e.WorkspaceID, users)
	if err != nil {
		return err
	}
	notified := map[string]bool{}
	mailboxOnly := isMailboxOnlyKind(e.Kind)
	for _, p := range people {
		if !mailboxOnly && e.Kind != "agent.message_undelivered" && e.Kind != eventCommentUnread && !p.wants(kind, deref(e.ProjectID)) {
			continue
		}
		mail := !mailboxOnly && !noMailEvent(e) && p.ByEmail && p.Address != nil && s.Cfg.SMTPURL != ""
		if mail {
			// Before the entry, in the order of mailWaiting, or the two could wait for each other.
			if err := s.planMail(ctx, q, p.ID, e.subject()); err != nil {
				return err
			}
		}
		if err := addNotification(ctx, q, e, p.ID, mail); err != nil {
			return err
		}
		notified[p.ID] = true
	}
	if !mailboxOnly && len(notified) > 0 {
		ids := make([]string, 0, len(notified))
		for id := range notified {
			ids = append(ids, id)
		}
		if err := s.mailArrivedForUsers(ctx, q, ids...); err != nil {
			return err
		}
	}
	m := e.message()
	m.Kind = "notification"
	s.publish(q, m, notified)
	return nil
}

// skipLocked ends a selection of notifications to change. One that its receiver
// is just reading or deleting is left alone, so nobody waits for them.
func skipLocked(q *store.Q) string {
	if q.Dialect == store.Postgres {
		return " FOR UPDATE SKIP LOCKED"
	}
	return ""
}

// commentID returns the ID of the comment behind a comment, mention-in-comment,
// or agent message event, or nil when there is none.
func (e Event) commentID() *string {
	switch e.Kind {
	case "comment.created":
		if e.Ref != "" {
			return optional(e.Ref)
		}
		return optional(deref(e.NewValue))
	case "mentioned", "agent.messaged":
		return optional(e.Ref)
	default:
		return nil
	}
}

// addNotification puts e into an inbox. It takes the place of an unread entry
// on the same topic, with a new ID, because the inbox is in the order of IDs.
func addNotification(ctx context.Context, q *store.Q, e Event, userID string, mail bool) error {
	topic := e.topic()
	commentID := e.commentID()
	if topic != nil {
		n, err := q.ExecN(ctx, `UPDATE notifications SET id = ?, event_id = ?, mail_waits = ?, created_at = ?, comment_id = ?
			WHERE id = (SELECT id FROM notifications WHERE user_id = ? AND topic = ? AND read_at IS NULL ORDER BY id DESC LIMIT 1`+skipLocked(q)+`)`,
			store.NewID(), e.ID, mail, e.CreatedAt, commentID, userID, topic)
		if err != nil || n > 0 {
			return err
		}
	}
	return q.Insert(ctx, "notifications", "id, user_id, event_id, topic, mail_waits, created_at, comment_id", store.NewID(), userID, e.ID, topic, mail, e.CreatedAt, commentID)
}

// mailPause lies between two mails to one person about one issue or page.
const mailPause = time.Hour

// plannedMail is the payload of a job of kind "notifications": a mail to one
// person about what waits for them on one issue or page, or on a project as a whole.
type plannedMail struct {
	UserID    string `json:"user_id"`
	SubjectID string `json:"subject_id"`
}

// planMail sees to it that a mail follows: right after the commit, or when the
// pause after the last one is over. While one is planned there is nothing to do.
func (s *Service) planMail(ctx context.Context, q *store.Q, userID, subjectID string) error {
	now, pause := store.Now(), mailPause.Milliseconds()
	var at int64
	err := q.Get(ctx, &at, `INSERT INTO notification_mails (user_id, subject_id, mail_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id, subject_id) DO UPDATE
		SET mail_at = CASE WHEN notification_mails.mail_at <= ? THEN excluded.mail_at ELSE notification_mails.mail_at + ? END
		WHERE notification_mails.mail_at <= ? RETURNING mail_at`, userID, subjectID, now, now-pause, pause, now)
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.enqueueAt(ctx, q, "notifications", plannedMail{userID, subjectID}, at)
}

// mailWaiting writes one mail about everything that still waits. What was read or
// can no longer be seen in the meantime is left out.
func (s *Service) mailWaiting(ctx context.Context, n plannedMail) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		// The row also makes changes wait that would plan the next mail.
		if err := q.Exec(ctx, `UPDATE notification_mails SET mail_at = ? WHERE user_id = ? AND subject_id = ? AND mail_at < ?`,
			store.Now(), n.UserID, n.SubjectID, store.Now()); err != nil {
			return err
		}
		var waiting []struct {
			Event
			NotificationID string `db:"notification_id"`
			Title          string `db:"title"`
			Key            string `db:"subject_key"`
			Slug           string `db:"slug"`
		}
		if err := q.Select(ctx, &waiting, `SELECT e.*, n.id AS notification_id, `+notificationSubject+`,
				(SELECT slug FROM workspaces WHERE id = e.workspace_id) AS slug `+notificationJoins+`
			WHERE n.user_id = ? AND n.mail_waits AND n.read_at IS NULL AND (e.issue_id = ? OR e.page_id = ? OR (e.kind = 'repository.moved' AND e.project_id = ?) OR (e.kind = 'agent.quiet' AND e.issue_id IS NULL AND e.project_id = ?))
			AND (`+notificationVisible+`) ORDER BY n.id`, n.UserID, n.SubjectID, n.SubjectID, n.SubjectID, n.SubjectID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE notifications SET mail_waits = FALSE WHERE id IN (SELECT id FROM notifications WHERE user_id = ? AND mail_waits
			AND event_id IN (SELECT id FROM events WHERE issue_id = ? OR page_id = ? OR (kind = 'repository.moved' AND project_id = ?) OR (kind = 'agent.quiet' AND issue_id IS NULL AND project_id = ?))`+skipLocked(q)+`)`,
			n.UserID, n.SubjectID, n.SubjectID, n.SubjectID, n.SubjectID); err != nil {
			return err
		}
		var to recipient
		var reasons []string
		if len(waiting) > 0 {
			// The settings can have changed since.
			people, err := recipients(ctx, q, waiting[0].WorkspaceID, []string{n.UserID})
			if err != nil {
				return err
			}
			if len(people) > 0 && people[0].ByEmail && people[0].Address != nil && s.Cfg.SMTPURL != "" {
				to = people[0]
			}
		}
		for _, w := range waiting {
			if to.ID == "" || !to.wants(w.notificationKind(), deref(w.ProjectID)) {
				continue
			}
			if reason := w.mailReason(to.Locale); !slices.Contains(reasons, reason) {
				reasons = append(reasons, reason)
			}
		}
		if len(reasons) == 0 {
			// Nothing is sent, so the next news need not wait.
			return q.Exec(ctx, `DELETE FROM notification_mails WHERE user_id = ? AND subject_id = ? AND mail_at <= ?`, n.UserID, n.SubjectID, store.Now())
		}
		set, err := s.settings(ctx, q)
		if err != nil {
			return err
		}
		first := waiting[0]
		title, path, kind := strings.TrimSpace(first.Key+" "+first.Title), "/p/"+n.SubjectID, "page"
		switch {
		case first.IssueID != nil:
			path, kind = "/i/"+n.SubjectID, "issue"
		case first.PageID == nil:
			path, kind = "/w/"+first.Slug+"/p/"+first.Key, "project"
		}
		return s.enqueue(ctx, q, "mail", notificationMail(set.title(), *to.Address, to.Locale, kind, title, reasons, s.Cfg.BaseURL+path))
	})
}

var mailReasons = map[string]map[string]string{
	"en": {"assigned": "This was assigned to you.", "mentioned": "You were mentioned.", "commented": "There is a new comment.",
		"status": "The status changed.", "due": "This is due soon.", "overdue": "This is overdue.", "quiet": "The agent on this has gone quiet.",
		"quiet_project": "An agent has gone quiet in this project.",
		"asked":         "The agent on this has a question and waits for the answer.",
		"plan":          "The agent on this has a plan and waits for your approval.",
		"job_failed":    "An agent job failed or reached its time limit.",
		"ci_exhausted":  "Automatic pull request attempts were used up and the issue waits for a person.",
		"proposal":      "An agent proposed a new team member that waits for a decision.",
		"brain_change":  "A brain change from an agent waits for approval.",
		"planned":       "This was assigned to you together with other new issues.", "children": "The last open issue below this is finished.",
		"moved": "Pull requests moved many issues of this project.", "reminder": "You wanted to be reminded of this."},
	"tr": {"assigned": "Bu iş sana atandı.", "mentioned": "Senden bahsedildi.", "commented": "Yeni bir yorum var.",
		"status": "Durum değişti.", "due": "Son tarih yaklaşıyor.", "overdue": "Son tarih geçti.", "quiet": "Bunun üzerindeki agent'tan ses çıkmıyor.",
		"quiet_project": "Bu projede bir agent'tan ses çıkmıyor.",
		"asked":         "Bunun üzerindeki agent'ın bir sorusu var, cevabını bekliyor.",
		"plan":          "Bunun üzerindeki agent'ın bir planı var, onayını bekliyor.",
		"job_failed":    "Bir agent job'ı fail oldu veya süre limitine ulaştı.",
		"ci_exhausted":  "Otomatik pull request denemeleri bitti; issue karar bekliyor.",
		"proposal":      "Bir agent yeni bir takım üyesi önerdi ve onay bekliyor.",
		"brain_change":  "Bir agent'ın brain değişikliği onay bekliyor.",
		"planned":       "Bu, başka yeni işlerle birlikte sana atandı.", "children": "Bunun altındaki son açık iş de bitti.",
		"moved": "Pull request'ler bu projede çok sayıda issue'nun durumunu değiştirdi.", "reminder": "Bunun sana hatırlatılmasını istemiştin."},
}

// mailReason says in one sentence why someone is mailed about e.
func (e Event) mailReason(locale string) string {
	kind := e.notificationKind()
	switch e.Kind {
	case "issue.overdue":
		kind = "overdue"
	case "agent.quiet":
		kind = "quiet"
		if e.IssueID == nil {
			kind = "quiet_project"
		}
	case "agent.asked":
		kind = "asked"
		if deref(e.OldValue) == kindPlan {
			kind = "plan"
		}
	case "agent.passed_question":
		kind = "asked"
	case "agent.passed_plan":
		kind = "plan"
	case "agent.job_failed":
		kind = "job_failed"
	case "agent.ci_exhausted":
		kind = "ci_exhausted"
	case "agent.proposal_created":
		kind = "proposal"
	case "agent.brain_pending":
		kind = "brain_change"
	case "issue.planned":
		kind = "planned"
	case "issue.review_needed":
		kind = "asked"
	case "issue.children_done":
		kind = "children"
	case "repository.moved":
		kind = "moved"
	}
	return mailReason(kind, locale)
}

func mailReason(kind, locale string) string {
	reasons := mailReasons[locale]
	if reasons == nil {
		reasons = mailReasons["en"]
	}
	return reasons[kind]
}

// watch subscribes a user to an issue or page. Repeating it does nothing.
func (s *Service) watch(ctx context.Context, q *store.Q, userID string, issueID, pageID *string) error {
	return q.Exec(ctx, `INSERT INTO watchers (id, user_id, issue_id, page_id, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		store.NewID(), userID, issueID, pageID, store.Now())
}

// Jobs and audit

func notificationMail(installation, to, locale, subjectKind, title string, reasons []string, link string) Mail {
	lang := "en"
	if locale == "tr" {
		lang = "tr"
	}
	heading, button, closing := "Page update", "Open page", "You can change email notifications in your settings."
	switch subjectKind {
	case "issue":
		heading, button = "Issue update", "Open issue"
	case "project":
		heading, button = "Project update", "Open page"
	}
	if lang == "tr" {
		heading, button, closing = "Sayfa güncellemesi", "Sayfayı aç", "E-posta bildirimlerini ayarlarından değiştirebilirsin."
		switch subjectKind {
		case "issue":
			heading, button = "Issue güncellemesi", "Issue'yu aç"
		case "project":
			heading, button = "Proje güncellemesi", "Sayfayı aç"
		}
	}
	return Mail{
		To:      to,
		Subject: title,
		Text:    strings.Join(reasons, "\n") + "\n\n" + title + "\n" + link + "\n",
		HTML: &mailer.Content{
			Lang:         lang,
			Installation: installation,
			Heading:      heading,
			Paragraphs:   []string{strings.Join(reasons, " ")},
			Quote:        unlinked(title),
			ButtonLabel:  button,
			ButtonURL:    link,
			Closing:      closing,
		},
	}
}

// Mail is the payload of a job of kind "mail".
type Mail struct {
	To      string          `json:"to"`
	Subject string          `json:"subject"`
	Text    string          `json:"text"`
	HTML    *mailer.Content `json:"html,omitempty"`
}

// enqueue adds background work that runs as soon as the transaction commits.
func (s *Service) enqueue(ctx context.Context, q *store.Q, kind string, payload any) error {
	return s.enqueueAt(ctx, q, kind, payload, store.Now())
}

func (s *Service) enqueueAt(ctx context.Context, q *store.Q, kind string, payload any, runAt int64) error {
	// Mails hold sign-in links, which must not be readable in the database.
	sealed := s.seal("job:"+kind, toJSON(payload))
	if err := q.Insert(ctx, "jobs", "id, kind, payload, run_at, created_at", store.NewID(), kind, sealed, runAt, store.Now()); err != nil {
		return err
	}
	q.AfterCommit(s.wakeJobs)
	return nil
}

func (s *Service) wakeJobs() {
	select {
	case s.Wake <- struct{}{}:
	default:
	}
}

// audit records security-relevant actions for administrators. Never pass
// secrets. The names of the actor and the target are stored with it, so call it
// before a target is deleted, or give details a "name".
func (s *Service) audit(ctx context.Context, q *store.Q, a Actor, action, targetType, targetID string, details any) error {
	if details == nil {
		details = struct{}{}
	}
	actorName := a.Name
	if actorName == "" && a.UserID != "" {
		var err error
		if actorName, err = targetName(ctx, q, "user", a.UserID); err != nil {
			return err
		}
	}
	name, err := targetName(ctx, q, targetType, targetID)
	if err != nil {
		return err
	}
	if m, ok := details.(map[string]any); ok && name == "" {
		name, _ = m["name"].(string)
	}
	return q.Insert(ctx, "audit_log", "id, actor_id, actor_name, action, target_type, target_id, target_name, details, ip, created_at",
		store.NewID(), optional(a.UserID), actorName, action, targetType, targetID, name, toJSON(details), a.IP, store.Now())
}

var targetNames = map[string]string{
	"user":       `SELECT name FROM users WHERE id = ?`,
	"workspace":  `SELECT name FROM workspaces WHERE id = ?`,
	"project":    `SELECT name FROM projects WHERE id = ?`,
	"api_key":    `SELECT name FROM api_keys WHERE id = ?`,
	"webhook":    `SELECT name FROM webhooks WHERE id = ?`,
	"invitation": `SELECT email FROM invitations WHERE id = ?`,
}

// targetName is empty when the target is gone or has no name.
func targetName(ctx context.Context, q *store.Q, kind, id string) (string, error) {
	query, ok := targetNames[kind]
	if !ok || id == "" {
		return "", nil
	}
	var name string
	err := q.Get(ctx, &name, query, id)
	if store.NotFound(err) {
		return "", nil
	}
	return name, err
}

// Activity

type Activity struct {
	Event Event  `json:"event"`
	Title string `json:"title"`
	Key   string `json:"key,omitempty"`
	// The names behind the values, for a change of the status, type or sprint.
	OldName string `json:"old_name,omitempty" doc:"What old_value of a status, type or sprint is called. Absent when it is gone"`
	NewName string `json:"new_name,omitempty"`
}

type ActivityQuery struct {
	ProjectID string `query:"project_id"`
	PersonID  string `query:"person_id" doc:"Only what this person or agent did"`
	Since     int64  `query:"since" doc:"Only what happened from this time on"`
	Before    string `query:"before" doc:"The ID of the last item received"`
	Limit     int    `query:"limit" minimum:"0" maximum:"200" doc:"50 when not given"`
}

// Activity lists what happened to the issues and pages the caller can read,
// newest first.
func (s *Service) Activity(ctx context.Context, a Actor, workspaceID string, in ActivityQuery) ([]Activity, error) {
	items, _, err := s.ActivityPage(ctx, a, workspaceID, in)
	return items, err
}

// ActivityPage is Activity and reports whether older entries follow.
func (s *Service) ActivityPage(ctx context.Context, a Actor, workspaceID string, in ActivityQuery) ([]Activity, bool, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, false, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return nil, false, err
	}
	readable := visible
	if in.ProjectID != "" {
		if !slices.Contains(visible, in.ProjectID) {
			return nil, false, errNotFound
		}
		visible = []string{in.ProjectID}
	}
	// The place is that of the issue or page itself, which may have moved since.
	f := filter{args: []any{a.UserID}}
	f.add("e.workspace_id = ?", workspaceID)
	var issues, pages filter
	issues.in("i.project_id", visible)
	if err := s.outsideIssueFilter(ctx, q, a, &issues, "i.id"); err != nil {
		return nil, false, err
	}
	pages.in("sp.project_id", visible)
	if err := s.outsidePageFilter(ctx, q, a, &pages, "pg.id"); err != nil {
		return nil, false, err
	}
	where := pages.String()
	if in.ProjectID == "" && !a.limited() {
		where += " OR sp.project_id IS NULL"
	}
	var rels filter
	rels.in("e.project_id", visible)
	if a.outsideConfined() {
		rels.add("FALSE")
	}
	f.add("(i.id IS NOT NULL AND "+issues.String()+") OR (pg.id IS NOT NULL AND ("+where+") AND "+pageVisible+") OR (e.issue_id IS NULL AND e.page_id IS NULL AND (e.kind = 'release.tagged' OR e.kind LIKE 'release.tag_%') AND "+rels.String()+")", slices.Concat(issues.args, pages.args, rels.args)...)
	if in.PersonID != "" {
		f.add("e.actor_id = ?", in.PersonID)
	}
	if in.Since > 0 {
		f.add("e.created_at >= ?", in.Since)
	}
	if in.Before != "" {
		f.add("e.id < ?", in.Before)
	}
	if in.Limit <= 0 {
		in.Limit = 50
	}
	limit := min(in.Limit, 200)
	var rows []struct {
		Event
		Title string `db:"title"`
		Key   string `db:"issue_key"`
	}
	if err := q.Select(ctx, &rows, `SELECT e.*, COALESCE(i.title, pg.title, rp.name) AS title, COALESCE(ip.key || '-' || i.number, rp.key, '') AS issue_key
		FROM events e
		JOIN workspace_members wm ON wm.workspace_id = e.workspace_id AND wm.user_id = ?
		LEFT JOIN issues i ON i.id = e.issue_id
		LEFT JOIN projects ip ON ip.id = i.project_id
		LEFT JOIN pages pg ON pg.id = e.page_id
		LEFT JOIN spaces sp ON sp.id = pg.space_id
		LEFT JOIN projects p ON p.id = sp.project_id
		LEFT JOIN projects rp ON rp.id = e.project_id
		WHERE `+f.String()+` ORDER BY e.id DESC LIMIT ?`, append(f.args, limit+1)...); err != nil {
		return nil, false, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	out := make([]Activity, len(rows))
	for i, r := range rows {
		out[i] = Activity{Event: r.Event, Title: r.Title, Key: r.Key}
	}
	shown := make([]*Event, len(out))
	for i := range out {
		shown[i] = &out[i].Event
	}
	if err := nameRules(ctx, q, shown); err != nil {
		return nil, false, err
	}
	return out, more, nameValues(ctx, q, readable, out)
}

// nameRules adds the names of the automations that made some of the entries.
func nameRules(ctx context.Context, q *store.Q, events []*Event) error {
	if len(events) == 0 {
		return nil
	}
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID
	}
	var rows []struct {
		ID   string `db:"event_id"`
		Name string `db:"rule_name"`
	}
	if err := q.SelectIn(ctx, &rows, `SELECT event_id, rule_name FROM automation_events WHERE event_id IN (?)`, ids); err != nil {
		return err
	}
	for _, r := range rows {
		events[slices.Index(ids, r.ID)].Automation = r.Name
	}
	return nil
}

// namedFields are the fields whose values are IDs of a project, and where their names are.
var namedFields = map[string]string{"status_id": "statuses", "type_id": "issue_types", "sprint_id": "sprints"}

// nameValues adds the names behind the values of a status, type or sprint. An issue can
// come from a project that the caller cannot read. Its names stay there.
func nameValues(ctx context.Context, q *store.Q, readable []string, all []Activity) error {
	ids := map[string][]string{}
	for _, it := range all {
		for _, id := range []*string{it.Event.OldValue, it.Event.NewValue} {
			if namedFields[it.Event.Field] != "" && id != nil {
				ids[it.Event.Field] = append(ids[it.Event.Field], *id)
			}
		}
	}
	names := map[string]string{}
	for field, values := range ids {
		var rows []struct {
			ID   string `db:"id"`
			Name string `db:"name"`
		}
		var f filter
		f.in("id", values)
		f.in("project_id", readable)
		if err := q.Select(ctx, &rows, `SELECT id, name FROM `+namedFields[field]+` WHERE `+f.String(), f.args...); err != nil {
			return err
		}
		for _, r := range rows {
			names[r.ID] = r.Name
		}
	}
	for i := range all {
		if e := all[i].Event; namedFields[e.Field] != "" {
			all[i].OldName, all[i].NewName = names[deref(e.OldValue)], names[deref(e.NewValue)]
		}
	}
	return nil
}

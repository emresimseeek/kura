package service

import (
	"context"
	"slices"

	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/store"
)

// Event is one entry of the history. For changes, Field names what changed and
// the values are IDs or plain text as stored. comment.created carries the
// comment ID in NewValue.
//
// Kinds: {workspace,member,project,status,type,field,sprint,release,issue,page,
// comment}.{created,updated,deleted}, issue.restored, page.restored,
// issue.resolved, issue.reopened, issue.due, issue.overdue, mentioned,
// agent.assigned and agent.approval_needed. Reports should count issue.resolved and
// issue.reopened, which stay right when statuses are changed or deleted later.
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

	// Mentions are the users newly named in the text this event is about.
	Mentions []string `db:"-" json:"-"`
	// Quiet events notify nobody.
	Quiet bool `db:"-" json:"-"`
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
	type subject struct{ workspace, project, page, kind string }
	known := map[subject]map[string]bool{}
	sent := map[live.Message]bool{}
	for _, e := range events {
		about := subject{e.WorkspaceID, deref(e.ProjectID), deref(e.PageID), ""}
		if about.project == "" && about.page == "" {
			about.kind = e.Kind
		}
		audience, ok := known[about]
		var err error
		if !ok {
			if audience, err = s.readers(ctx, q, e); err != nil {
				return err
			}
			known[about] = audience
		}
		if e, err = insertEvent(ctx, q, a, e); err != nil {
			return err
		}
		if err := s.notify(ctx, q, a, e, audience); err != nil {
			return err
		}
		if err := s.queueWebhooks(ctx, q, e); err != nil {
			return err
		}
		if m := e.message(); !sent[m] {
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
	return live.Message{Kind: e.Kind, WorkspaceID: e.WorkspaceID, ProjectID: deref(e.ProjectID), IssueID: deref(e.IssueID),
		PageID: deref(e.PageID), ActorID: deref(e.ActorID)}
}

func (s *Service) publish(q *store.Q, m live.Message, audience map[string]bool) {
	q.AfterCommit(func() { s.Live.Publish(m, func(userID string) bool { return audience[userID] }) })
}

func insertEvent(ctx context.Context, q *store.Q, a Actor, e Event) (Event, error) {
	e.ID, e.ActorID, e.Via, e.CreatedAt = store.NewID(), optional(a.UserID), a.Via, store.Now()
	return e, q.Insert(ctx, "events", "id, workspace_id, project_id, issue_id, page_id, actor_id, via, kind, field, old_value, new_value, created_at",
		e.ID, e.WorkspaceID, e.ProjectID, e.IssueID, e.PageID, e.ActorID, e.Via, e.Kind, e.Field, e.OldValue, e.NewValue, e.CreatedAt)
}

// Notifications

// notify adds e to inboxes. audience limits it to people who can see the subject.
func (s *Service) notify(ctx context.Context, q *store.Q, a Actor, e Event, audience map[string]bool) error {
	if e.Quiet {
		return nil
	}
	reachable := func(users []string) []string {
		return slices.DeleteFunc(slices.Clone(users), func(id string) bool { return id == a.UserID || !audience[id] })
	}
	mentioned := reachable(e.Mentions)
	for _, id := range mentioned {
		m, err := insertEvent(ctx, q, a, Event{WorkspaceID: e.WorkspaceID, ProjectID: e.ProjectID, IssueID: e.IssueID, PageID: e.PageID,
			Kind: "mentioned", NewValue: &id})
		if err != nil {
			return err
		}
		if err := s.addNotifications(ctx, q, m, "mentioned", []string{id}); err != nil {
			return err
		}
		if err := s.watch(ctx, q, id, e.IssueID, e.PageID); err != nil {
			return err
		}
	}

	var kind string
	var users []string
	var err error
	switch {
	case e.Field == "assignee_id" && e.NewValue != nil:
		kind, users = "assigned", []string{*e.NewValue}
	case e.Kind == "agent.approval_needed":
		kind = "assigned"
		err = q.Select(ctx, &users, `SELECT owner_id FROM users WHERE id = ? AND owner_id IS NOT NULL`, e.NewValue)
	case e.Kind == "comment.created":
		kind = "commented"
	case e.Field == "status_id":
		kind = "status"
	case e.Kind == "issue.due", e.Kind == "issue.overdue":
		kind = "due"
	default:
		return nil
	}
	if err == nil && kind != "assigned" {
		err = q.Select(ctx, &users, `SELECT user_id FROM watchers WHERE issue_id = ? OR page_id = ?
			UNION SELECT assignee_id FROM issues WHERE id = ? AND assignee_id IS NOT NULL`, e.IssueID, e.PageID, e.IssueID)
	}
	if err != nil {
		return err
	}
	users = slices.DeleteFunc(reachable(users), func(id string) bool { return slices.Contains(mentioned, id) })
	return s.addNotifications(ctx, q, e, kind, users)
}

func (s *Service) addNotifications(ctx context.Context, q *store.Q, e Event, kind string, users []string) error {
	if len(users) == 0 {
		return nil
	}
	var people []struct {
		ID          string  `db:"id"`
		Address     *string `db:"email"`
		Locale      string  `db:"locale"`
		ByEmail     bool    `db:"by_email"`
		Kinds       *string `db:"kinds"`
		RuleEnabled *bool   `db:"rule_enabled"`
		RuleProject *string `db:"rule_projects"`
	}
	// A rule for the workspace goes before the personal settings. Mail goes only
	// to addresses that are known to belong to the person.
	err := q.SelectIn(ctx, &people, `SELECT u.id, u.email, u.locale, n.kinds, r.enabled AS rule_enabled, r.project_ids AS rule_projects,
			COALESCE(r.email, n.email, FALSE) AND u.email_verified_at IS NOT NULL AS by_email
		FROM users u LEFT JOIN notification_settings n ON n.user_id = u.id
		LEFT JOIN notification_rules r ON r.user_id = u.id AND r.workspace_id = ?
		WHERE u.disabled_at IS NULL AND u.id IN (?)`, e.WorkspaceID, users)
	if err != nil {
		return err
	}
	notified := map[string]bool{}
	for _, p := range people {
		if !wants(kind, deref(e.ProjectID), p.Kinds, p.RuleEnabled, p.RuleProject) {
			continue
		}
		if err := q.Insert(ctx, "notifications", "id, user_id, event_id, created_at", store.NewID(), p.ID, e.ID, e.CreatedAt); err != nil {
			return err
		}
		notified[p.ID] = true
		if p.ByEmail && p.Address != nil && s.Cfg.SMTPURL != "" {
			if err := s.mailNotification(ctx, q, e, kind, *p.Address, p.Locale); err != nil {
				return err
			}
		}
	}
	m := e.message()
	m.Kind = "notification"
	s.publish(q, m, notified)
	return nil
}

var mailReasons = map[string]map[string]string{
	"en": {"assigned": "This was assigned to you.", "mentioned": "You were mentioned.", "commented": "There is a new comment.",
		"status": "The status changed.", "due": "This is due soon.", "overdue": "This is overdue."},
	"tr": {"assigned": "Bu iş sana atandı.", "mentioned": "Senden bahsedildi.", "commented": "Yeni bir yorum var.",
		"status": "Durum değişti.", "due": "Son tarih yaklaşıyor.", "overdue": "Son tarih geçti."},
}

func (s *Service) mailNotification(ctx context.Context, q *store.Q, e Event, kind, to, locale string) error {
	var title, path string
	if e.IssueID != nil {
		is, err := loadIssue(ctx, q, *e.IssueID)
		if err != nil {
			return err
		}
		title, path = is.Key+" "+is.Title, "/i/"+is.ID
	} else {
		if err := q.Get(ctx, &title, `SELECT title FROM pages WHERE id = ?`, e.PageID); err != nil {
			return err
		}
		path = "/p/" + *e.PageID
	}
	if e.Kind == "issue.overdue" {
		kind = "overdue"
	}
	reasons := mailReasons[locale]
	if reasons == nil {
		reasons = mailReasons["en"]
	}
	return s.enqueue(ctx, q, "mail", Mail{To: to, Subject: title, Text: reasons[kind] + "\n\n" + title + "\n" + s.Cfg.BaseURL + path + "\n"})
}

// watch subscribes a user to an issue or page. Repeating it does nothing.
func (s *Service) watch(ctx context.Context, q *store.Q, userID string, issueID, pageID *string) error {
	return q.Exec(ctx, `INSERT INTO watchers (id, user_id, issue_id, page_id, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		store.NewID(), userID, issueID, pageID, store.Now())
}

// Webhooks

type webhookPayload struct {
	EventID    string  `json:"event_id"`
	Kind       string  `json:"kind"`
	ProjectKey string  `json:"project_key"`
	IssueKey   string  `json:"issue_key"`
	Assignee   *string `json:"assignee"`
	Actor      *string `json:"actor"`
	SentAt     int64   `json:"sent_at"`
}

type hook struct {
	ID      string  `db:"id"`
	AgentID *string `db:"agent_id"`
	Kinds   string  `db:"event_kinds"`
}

// webhooksFor returns the enabled webhooks that want this kind of event about
// an issue with the given assignee.
func webhooksFor(ctx context.Context, q *store.Q, p Project, kind string, assignee *string) ([]hook, error) {
	var hooks []hook
	err := q.Select(ctx, &hooks, `SELECT id, agent_id, event_kinds FROM webhooks
		WHERE workspace_id = ? AND enabled AND (project_id IS NULL OR project_id = ?) ORDER BY id`, p.WorkspaceID, p.ID)
	return slices.DeleteFunc(hooks, func(h hook) bool {
		return !slices.Contains(fromJSON[[]string](h.Kinds), kind) || (h.AgentID != nil && *h.AgentID != deref(assignee))
	}), err
}

// queueWebhooks creates deliveries for the one kind of event that webhooks can
// ask for. The payload names the issue but never holds its text.
func (s *Service) queueWebhooks(ctx context.Context, q *store.Q, e Event) error {
	if e.Kind != "agent.assigned" || e.IssueID == nil || e.ProjectID == nil {
		return nil
	}
	var row struct {
		Project
		Number   int64   `db:"number"`
		Assignee *string `db:"assignee_id"`
	}
	if err := q.Get(ctx, &row, `SELECT p.id, p.workspace_id, p.key, i.number, i.assignee_id FROM issues i JOIN projects p ON p.id = i.project_id
		WHERE i.id = ?`, e.IssueID); err != nil {
		return err
	}
	hooks, err := webhooksFor(ctx, q, row.Project, e.Kind, row.Assignee)
	if err != nil || len(hooks) == 0 {
		return err
	}
	payload := toJSON(webhookPayload{e.ID, e.Kind, row.Key, issueKey(row.Key, row.Number), row.Assignee, e.ActorID, e.CreatedAt})
	for _, h := range hooks {
		if err := q.Insert(ctx, "webhook_deliveries", "id, webhook_id, event_id, payload, next_attempt_at, created_at",
			store.NewID(), h.ID, e.ID, payload, e.CreatedAt, e.CreatedAt); err != nil {
			return err
		}
	}
	q.AfterCommit(s.wakeJobs)
	return nil
}

// Jobs and audit

// Mail is the payload of a job of kind "mail".
type Mail struct {
	To      string `json:"to"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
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
}

type ActivityQuery struct {
	ProjectID string `query:"project_id"`
	Before    string `query:"before" doc:"The ID of the last item received"`
	Limit     int    `query:"limit" minimum:"0" maximum:"200" doc:"50 when not given"`
}

// Activity lists what happened to the issues and pages the caller can read,
// newest first.
func (s *Service) Activity(ctx context.Context, a Actor, workspaceID string, in ActivityQuery) ([]Activity, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	if in.ProjectID != "" {
		if !slices.Contains(visible, in.ProjectID) {
			return nil, errNotFound
		}
		visible = []string{in.ProjectID}
	}
	// The place is that of the issue or page itself, which may have moved since.
	f := filter{args: []any{a.UserID}}
	f.add("e.workspace_id = ?", workspaceID)
	var issues, pages filter
	issues.in("i.project_id", visible)
	pages.in("sp.project_id", visible)
	where := pages.String()
	if in.ProjectID == "" && !a.limited() {
		where += " OR sp.project_id IS NULL"
	}
	f.add("(i.id IS NOT NULL AND "+issues.String()+") OR (pg.id IS NOT NULL AND ("+where+") AND "+pageVisible+")", append(issues.args, pages.args...)...)
	if in.Before != "" {
		f.add("e.id < ?", in.Before)
	}
	if in.Limit <= 0 {
		in.Limit = 50
	}
	var rows []struct {
		Event
		Title string `db:"title"`
		Key   string `db:"issue_key"`
	}
	if err := q.Select(ctx, &rows, `SELECT e.*, COALESCE(i.title, pg.title) AS title, COALESCE(ip.key || '-' || i.number, '') AS issue_key
		FROM events e
		JOIN workspace_members wm ON wm.workspace_id = e.workspace_id AND wm.user_id = ?
		LEFT JOIN issues i ON i.id = e.issue_id
		LEFT JOIN projects ip ON ip.id = i.project_id
		LEFT JOIN pages pg ON pg.id = e.page_id
		LEFT JOIN spaces sp ON sp.id = pg.space_id
		LEFT JOIN projects p ON p.id = sp.project_id
		WHERE `+f.String()+` ORDER BY e.id DESC LIMIT ?`, append(f.args, min(in.Limit, 200))...); err != nil {
		return nil, err
	}
	out := make([]Activity, len(rows))
	for i, r := range rows {
		out[i] = Activity{Event: r.Event, Title: r.Title, Key: r.Key}
	}
	return out, nil
}

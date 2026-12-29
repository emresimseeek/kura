package service

import (
	"context"
	"slices"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// What webhooks are told. docs/api.md, "Webhooks", has the rules.

// hookKinds are the kinds a webhook can ask for.
var hookKinds = []string{
	"agent.assigned", "agent.approval_needed", "agent.stopped",
	"issue.created", "issue.assigned", "issue.status", "issue.updated", "issue.deleted", "issue.due", "issue.overdue",
	"comment.created", "mentioned",
	"page.published", "page.updated", "page.deleted",
	"sprint.started", "sprint.closed", "release.released",
}

// wakeKinds are those that can wake an agent. Of one request only the first
// that applies is sent.
var wakeKinds = []string{"agent.assigned", "mentioned", "comment.created"}

// runnerWakeKinds adds internal wakes that start runner jobs without sending external webhooks.
// agent.asked_back precedes mentioned and comment.created so partial wait_for='all' answers
// wake the holding runner job with reason "answered" rather than "comment".
var runnerWakeKinds = []string{"agent.assigned", "agent.asked_back", "mentioned", "comment.created"}

const (
	// Agents wake each other on one issue or page this many times before a
	// person has to do something there. So does a person's key, which an agent
	// may be using.
	wakesInARow = 10
	// wakesPerHour counts those of one agent by others anywhere in a workspace,
	// for agents that keep making new issues for each other.
	wakesPerHour = 60
)

// webhookPayload is the body of a request. It never holds text that people
// wrote; receivers read that with their own key.
type webhookPayload struct {
	EventID    string  `json:"event_id"`
	Kind       string  `json:"kind"`
	ProjectKey string  `json:"project_key"`
	IssueKey   string  `json:"issue_key"`
	Assignee   *string `json:"assignee"`
	Actor      *string `json:"actor"`
	SentAt     int64   `json:"sent_at"`

	WorkspaceID    string   `json:"workspace_id"`
	ProjectID      *string  `json:"project_id"`
	IssueID        *string  `json:"issue_id"`
	PageID         *string  `json:"page_id"`
	CommentID      *string  `json:"comment_id"`
	SprintID       *string  `json:"sprint_id"`
	ReleaseID      *string  `json:"release_id"`
	Mentioned      *string  `json:"mentioned"`
	StatusID       *string  `json:"status_id"`
	StatusCategory *string  `json:"status_category"`
	Fields         []string `json:"fields"`
}

type hook struct {
	ID        string  `db:"id"`
	ProjectID *string `db:"project_id"`
	AgentID   *string `db:"agent_id"`
	Kinds     string  `db:"event_kinds"`
}

func (h hook) wants(kind string) bool { return slices.Contains(fromJSON[[]string](h.Kinds), kind) }

// webhooksOf returns the enabled webhooks for events of a project, or of the
// shared wiki when projectID is nil.
func webhooksOf(ctx context.Context, q *store.Q, workspaceID string, projectID *string) ([]hook, error) {
	var hooks []hook
	err := q.Select(ctx, &hooks, `SELECT id, project_id, agent_id, event_kinds FROM webhooks WHERE workspace_id = ? AND enabled ORDER BY id`, workspaceID)
	return slices.DeleteFunc(hooks, func(h hook) bool { return h.ProjectID != nil && *h.ProjectID != deref(projectID) }), err
}

// webhookWants reports whether a webhook that is not for an agent asks for kind.
func webhookWants(ctx context.Context, q *store.Q, workspaceID string, projectID *string, kind string) (bool, error) {
	hooks, err := webhooksOf(ctx, q, workspaceID, projectID)
	return slices.ContainsFunc(hooks, func(h hook) bool { return h.AgentID == nil && h.wants(kind) }), err
}

// notice is one thing to tell. It stands for all events of a request that mean
// the same, and has the ID of the first.
type notice struct {
	Event
	kind   string
	fields []string
	by     Actor
}

// subject is what the notice is about. Deliveries about one arrive in order.
func (n *notice) subject() string {
	return firstNonEmpty(deref(n.IssueID), deref(n.PageID), n.Ref)
}

// collect keeps an event for the webhooks until the request is done, so that
// all of its changes are told together.
func (s *Service) collect(ctx context.Context, q *store.Q, a Actor, e Event) error {
	if g, ok := e.ruleSignal(a.withRule(ctx)); ok {
		if err := q.Collect(g, s.settle(ctx, q)); err != nil {
			return err
		}
	}
	n := &notice{Event: e, by: a}
	n.kind, n.fields = e.hookKind()
	if n.kind == "" && e.IssueID != nil && e.NewValue != nil &&
		((e.Kind == "question.asked_back" && e.Field == "ask_back" && deref(e.OldValue) == "asker") ||
			(oneOf(e.Kind, "question.answered", "question.corrected") && e.Field == "partial")) {
		var holds bool
		if err := q.Get(ctx, &holds, `SELECT holds FROM questions WHERE id = ?`, *e.NewValue); err != nil {
			return err
		}
		if holds {
			n.kind = "agent.asked_back"
		}
	}
	if n.kind == "" || e.Via == "import" {
		return nil
	}
	return q.Collect(n, s.settle(ctx, q))
}

// hookKind translates an entry of the history into a kind for webhooks, and for
// changes the names of the fields. Most entries have none.
func (e Event) hookKind() (kind string, fields []string) {
	switch e.Kind {
	case "agent.assigned", "agent.approval_needed", "comment.created", "mentioned":
		return e.Kind, nil
	case "agent.stopped":
		if e.Via == systemActor.Via {
			// The agent had all its work stopped before it got the issue, so there is
			// nothing to end.
			return "", nil
		}
		return e.Kind, nil
	case "agent.answered":
		if e.IssueID == nil || e.Field != "" {
			return "", nil
		}
		// The agent is to go on, as if it was assigned again.
		return "agent.assigned", nil
	case "sprint.updated":
		if e.Field == "state" {
			return map[string]string{"active": "sprint.started", "closed": "sprint.closed"}[deref(e.NewValue)], nil
		}
	case "release.created":
		return "release.released", nil
	case "release.updated":
		if e.Field == "state" && deref(e.NewValue) == "released" {
			return "release.released", nil
		}
	}
	switch {
	case e.IssueID != nil:
		switch e.Kind {
		case "issue.created", "issue.deleted":
			return e.Kind, nil
		case "issue.restored":
			return "issue.updated", []string{"deleted_at"}
		case "issue.updated":
			switch e.Field {
			case "status_id":
				return "issue.status", nil
			case "assignee_id":
				return "issue.assigned", nil
			case recurrenceDay:
				// It goes with another field, and nobody else can read it.
				return "", nil
			}
			return e.Kind, []string{e.Field}
		}
	case e.PageID != nil:
		switch e.Kind {
		case "page.created", "page.restored":
			return "page.published", nil
		case "page.deleted":
			return e.Kind, nil
		case "page.updated":
			switch e.Field {
			case "state":
				return "page.published", nil
			case "title", "body":
				return e.Kind, []string{e.Field}
			case "revision":
				return e.Kind, e.Texts
			}
		}
	}
	return "", nil
}

// merge joins what one request did to one thing: all changed fields in one
// notice, and only the new thing when it was just made.
func merge(all []*notice) []*notice {
	type key struct{ kind, subject, person string }
	seen := map[key]*notice{}
	var out []*notice
	for _, n := range all {
		k := key{kind: n.kind, subject: n.subject()}
		if n.kind == "mentioned" {
			k.person = deref(n.NewValue)
		}
		same := seen[k]
		if same == nil {
			seen[k] = n
			out = append(out, n)
			continue
		}
		for _, f := range n.fields {
			if !slices.Contains(same.fields, f) {
				same.fields = append(same.fields, f)
			}
		}
	}
	return slices.DeleteFunc(out, func(n *notice) bool {
		return (n.kind == "issue.updated" && seen[key{kind: "issue.created", subject: n.subject()}] != nil) ||
			(n.kind == "page.updated" && seen[key{kind: "page.published", subject: n.subject()}] != nil)
	})
}

// place is what a payload says about where something happened.
type place struct {
	WorkspaceID string  `db:"workspace_id"`
	ProjectID   *string `db:"project_id"`
	Key         string  `db:"key"`
	Number      int64   `db:"number"`
	AssigneeID  *string `db:"assignee_id"`
	AgentState  *string `db:"agent_state"`
	StatusID    *string `db:"status_id"`
	Category    *string `db:"category"`
	// State is that of a page or release.
	State string `db:"state"`
}

func (n *notice) place(ctx context.Context, q *store.Q) (p place, err error) {
	switch {
	case n.IssueID != nil:
		err = q.Get(ctx, &p, `SELECT p.workspace_id, p.id AS project_id, p.key, i.number, i.assignee_id, i.agent_state, i.status_id, st.category
			FROM issues i JOIN projects p ON p.id = i.project_id JOIN statuses st ON st.id = i.status_id WHERE i.id = ?`, *n.IssueID)
	case n.PageID != nil:
		err = q.Get(ctx, &p, `SELECT sp.workspace_id, sp.project_id, COALESCE(p.key, '') AS key, pg.state
			FROM pages pg JOIN spaces sp ON sp.id = pg.space_id LEFT JOIN projects p ON p.id = sp.project_id WHERE pg.id = ?`, *n.PageID)
	default:
		err = q.Get(ctx, &p, `SELECT p.workspace_id, p.id AS project_id, p.key, COALESCE((SELECT state FROM releases WHERE id = ?), '') AS state
			FROM projects p WHERE p.id = ?`, n.Ref, n.ProjectID)
	}
	return p, err
}

func (n *notice) payload(p place) string {
	out := webhookPayload{EventID: n.ID, Kind: n.kind, ProjectKey: p.Key, Assignee: p.AssigneeID, Actor: n.ActorID, SentAt: n.CreatedAt,
		WorkspaceID: p.WorkspaceID, ProjectID: p.ProjectID, IssueID: n.IssueID, PageID: n.PageID, StatusID: p.StatusID, StatusCategory: p.Category,
		Fields: orEmpty(n.fields)}
	if n.IssueID != nil {
		out.IssueKey = issueKey(p.Key, p.Number)
	}
	switch n.kind {
	case "comment.created", "agent.assigned":
		out.CommentID = optional(n.Ref)
	case "mentioned":
		out.CommentID, out.Mentioned = optional(n.Ref), n.NewValue
	case "sprint.started", "sprint.closed":
		out.SprintID = optional(n.Ref)
	case "release.released":
		out.ReleaseID = optional(n.Ref)
	}
	return toJSON(out)
}

// queueWebhooks creates the deliveries for what a request did.
func (s *Service) queueWebhooks(ctx context.Context, q *store.Q, notices []*notice) error {
	var hasHooks bool
	if err := q.Get(ctx, &hasHooks, `SELECT EXISTS (SELECT 1 FROM webhooks WHERE enabled)`); err != nil {
		return err
	}
	places := map[*notice]place{}
	if !hasHooks {
		return s.queueRunnerJobs(ctx, q, notices, places)
	}
	known := map[string][]hook{}
	hooksAt := func(p place) ([]hook, error) {
		where := p.WorkspaceID + "/" + deref(p.ProjectID)
		if hooks, ok := known[where]; ok {
			return hooks, nil
		}
		hooks, err := webhooksOf(ctx, q, p.WorkspaceID, p.ProjectID)
		known[where] = hooks
		return hooks, err
	}
	send := func(h hook, n *notice) error {
		q.AfterCommit(s.wakeJobs)
		return deliver(ctx, q, h.ID, n, places[n])
	}
	for _, n := range notices {
		p, err := n.place(ctx, q)
		if store.NotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		// Nobody hears of drafts, and most releases are not released when made.
		if (n.PageID != nil && p.State == "draft") || (n.kind == "release.released" && p.State != "released") {
			continue
		}
		places[n] = p
		hooks, err := hooksAt(p)
		if err != nil {
			return err
		}
		for _, h := range hooks {
			if h.AgentID != nil || !h.wants(n.kind) {
				continue
			}
			if n.kind == "agent.assigned" {
				if ok, err := s.wakes(ctx, q, n.target(p), n, p); err != nil {
					return err
				} else if !ok {
					continue
				}
			}
			if err := send(h, n); err != nil {
				return err
			}
		}
	}
	// The hooks of agents come afterwards. The one of an agent hears for all of its names,
	// and the one of a name for that alone.
	agents := map[string]string{}
	hears := func(h hook, target string) (bool, error) {
		if h.AgentID == nil || target == "" || *h.AgentID == target {
			return h.AgentID != nil && target != "", nil
		}
		if agents[target] == "" {
			var err error
			if agents[target], err = mainAgent(ctx, q, target); err != nil {
				return false, err
			}
		}
		return *h.AgentID == agents[target], nil
	}
	// A stop is no reason to start.
	for _, n := range notices {
		p, ok := places[n]
		if !ok || n.kind != "agent.stopped" {
			continue
		}
		hooks, err := hooksAt(p)
		if err != nil {
			return err
		}
		for _, h := range hooks {
			if ok, err := hears(h, deref(n.NewValue)); err != nil {
				return err
			} else if !ok || !h.wants(n.kind) {
				continue
			}
			if err := send(h, n); err != nil {
				return err
			}
		}
	}
	// Of the reasons to start each hears only once about a thing, for the strongest.
	woken := map[[3]string]bool{}
	for _, kind := range wakeKinds {
		for _, n := range notices {
			p, ok := places[n]
			if !ok || n.kind != kind {
				continue
			}
			hooks, err := hooksAt(p)
			if err != nil {
				return err
			}
			target := n.target(p)
			for _, h := range hooks {
				once := [3]string{h.ID, n.subject(), target}
				if ok, err := hears(h, target); err != nil {
					return err
				} else if !ok || !h.wants(kind) || woken[once] {
					continue
				}
				if ok, err := s.wakes(ctx, q, target, n, p); err != nil {
					return err
				} else if !ok {
					continue
				}
				woken[once] = true
				if err := send(h, n); err != nil {
					return err
				}
			}
		}
	}
	return s.queueRunnerJobs(ctx, q, notices, places)
}

func deliver(ctx context.Context, q *store.Q, webhookID string, n *notice, p place) error {
	now := store.Now()
	return q.Insert(ctx, "webhook_deliveries", "id, webhook_id, event_id, payload, next_attempt_at, created_at",
		store.NewID(), webhookID, n.ID, n.payload(p), now, now)
}

// target is the account that a notice can wake, or empty.
func (n *notice) target(p place) string {
	switch n.kind {
	case "agent.assigned", "mentioned":
		return deref(n.NewValue)
	case "comment.created", "agent.asked_back":
		return deref(p.AssigneeID)
	}
	return ""
}

// wakes reports whether a notice is a reason for an agent, its target, to start.
func (s *Service) wakes(ctx context.Context, q *store.Q, agentID string, n *notice, p place) (bool, error) {
	// A rule starts an agent with start_agent only, where the starts are counted. What it
	// writes or whom it mentions wakes nobody.
	if n.by.rule != nil && n.kind != "agent.assigned" {
		return false, nil
	}
	// Two agents would answer each other without end.
	if agentID == "" || n.kind == "comment.created" && n.by.Kind != "human" {
		return false, nil
	}
	if oneOf(deref(p.AgentState), agentNeedsApproval, agentStopped) {
		// Nor is it woken there under another name.
		if mine, err := sameAgent(ctx, q, deref(p.AssigneeID), agentID); err != nil || mine {
			return false, err
		}
	}
	answer, err := s.mayWake(ctx, q, n.by, agentID, n.Event)
	return answer == wake, err
}

type wakeAnswer int

const (
	noWake wakeAnswer = iota
	wake
	// wakeTooOften means that programs already woke it many times.
	wakeTooOften
)

// mayWake decides whether something a did can wake an agent. e is the event,
// which may not be written yet.
func (s *Service) mayWake(ctx context.Context, q *store.Q, a Actor, agentID string, e Event) (wakeAnswer, error) {
	if a.UserID == "" || a.UserID == agentID && a.rule == nil || a.Via == "import" {
		return noWake, nil
	}
	var owner string
	err := q.Get(ctx, &owner, `SELECT o.id FROM users u JOIN users m ON m.id = COALESCE(u.program_of, u.id) JOIN users o ON o.id = u.owner_id
		WHERE u.id = ? AND u.kind = 'agent' AND m.agent_paused_at IS NULL AND m.disabled_at IS NULL AND o.disabled_at IS NULL`, agentID)
	if store.NotFound(err) {
		return noWake, nil
	}
	if err != nil {
		return noWake, err
	}
	audience, err := s.readers(ctx, q, e)
	if err != nil || !audience[agentID] {
		return noWake, err
	}
	if !oneOf(e.Kind, "agent.assigned", "agent.answered", "question.asked_back", "question.answered", "question.corrected") && (e.Kind != "mentioned" || a.UserID != owner) {
		if ok, err := approved(ctx, q, agentID, owner, e); err != nil || !ok {
			return noWake, err
		}
	}
	if a.Kind != "agent" && a.Via == "web" {
		return wake, nil
	}
	column, id := "issue_id", deref(e.IssueID)
	if e.IssueID == nil {
		column, id = "page_id", deref(e.PageID)
	}
	// Only people use the web app.
	var person string
	if err := q.Get(ctx, &person, `SELECT COALESCE(MAX(id), '') FROM events WHERE `+column+` = ? AND via = 'web'`, id); err != nil {
		return noWake, err
	}
	// An event that is not written yet comes after all others. IDs have no g, and
	// it sorts behind them in every collation.
	before := firstNonEmpty(e.ID, "g")
	recent := max(person, store.IDAt(ago(24*time.Hour)))
	tooOften := func() (wakeAnswer, error) {
		s.Log.Warn("an agent is not woken because programs did so too often", "agent", agentID, "by", a.UserID, column, id)
		return wakeTooOften, nil
	}
	if a.Kind != "agent" {
		// A comment that names the agent is two events, and must not count twice.
		reason := `e.kind = 'mentioned' AND e.new_value IN ` + oneAgent
		if e.Kind != "mentioned" {
			reason = `(e.kind = 'comment.created' OR (e.kind = 'agent.assigned' AND e.new_value IN ` + oneAgent + `))`
		}
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM events e JOIN users u ON u.id = e.actor_id
			WHERE e.`+column+` = ? AND e.id > ? AND e.id < ? AND `+reason+` AND e.via IN ('api', 'mcp') AND u.kind = 'human'`,
			id, recent, before, agentID); err != nil {
			return noWake, err
		}
		if n >= wakesInARow {
			return tooOften()
		}
		return wake, nil
	}
	// All names of an agent count together, or two of them would wake each other without end.
	for _, limit := range []struct {
		column, value, since string
		most                 int
	}{
		{column, id, recent, wakesInARow},
		{"workspace_id", e.WorkspaceID, store.IDAt(ago(time.Hour)), wakesPerHour},
	} {
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM events e JOIN users u ON u.id = e.actor_id
			WHERE e.`+limit.column+` = ? AND e.id > ? AND e.id < ? AND e.kind IN ('agent.assigned', 'mentioned') AND e.new_value IN `+oneAgent+`
				AND u.kind = 'agent' AND u.id <> e.new_value`, limit.value, limit.since, before, agentID); err != nil {
			return noWake, err
		}
		if n >= limit.most {
			return tooOften()
		}
	}
	return wake, nil
}

// approved reports whether comments and mentions may wake an agent: always,
// unless the project asks for approval. Then its owner must have let it start
// on the issue since it was assigned there, under whatever name.
func approved(ctx context.Context, q *store.Q, agentID, owner string, e Event) (ok bool, err error) {
	if e.ProjectID == nil {
		return true, nil
	}
	err = q.Get(ctx, &ok, `SELECT NOT p.agent_approval OR EXISTS (SELECT 1 FROM events e
			WHERE e.issue_id = ? AND e.kind = 'agent.assigned' AND e.new_value IN `+oneAgent+` AND e.actor_id = ?
				AND e.id > COALESCE((SELECT MAX(c.id) FROM events c WHERE c.issue_id = e.issue_id AND c.field = 'assignee_id'
					AND NOT (COALESCE(c.old_value, '') IN `+oneAgent+` AND COALESCE(c.new_value, '') IN `+oneAgent+`)), ''))
		FROM projects p WHERE p.id = ?`, e.IssueID, agentID, owner, agentID, agentID, *e.ProjectID)
	return ok, err
}

// queueDue tells webhooks which issues are due within a day or overdue, by the
// clock of the server. since is the time of the last run.
func (s *Service) queueDue(ctx context.Context, now time.Time, since int64) error {
	q := s.DB.Q()
	const day = 24 * time.Hour
	var rows []reminder
	if err := q.Select(ctx, &rows, `SELECT i.id AS issue_id, i.project_id, p.workspace_id, i.due_date,
			COALESCE((SELECT MAX(c.created_at) FROM events c WHERE c.issue_id = i.id AND c.via <> 'import'
				AND (c.kind = 'issue.created' OR c.field = 'due_date')), 0) AS changed
		FROM issues i JOIN projects p ON p.id = i.project_id
		WHERE i.due_date >= ? AND i.due_date <= ? AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL AND p.archived_at IS NULL
			AND EXISTS (SELECT 1 FROM webhooks w WHERE w.workspace_id = p.workspace_id AND (w.project_id IS NULL OR w.project_id = p.id) AND w.enabled
				AND (w.event_kinds LIKE '%"issue.due"%' OR w.event_kinds LIKE '%"issue.overdue"%'))
		ORDER BY i.due_date, i.id`, now.Add(-overdueWindow-day).Format(time.DateOnly), now.Add(2*day).Format(time.DateOnly)); err != nil {
		return err
	}
	for _, r := range rows {
		r.TimeZone, r.Minutes = "Local", int64(day/time.Minute)
		kind := r.due(now, since)
		if kind == "" {
			continue
		}
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			e, open, err := r.event(ctx, q, kind)
			if err != nil || !open {
				return err
			}
			n := &notice{Event: e, kind: kind}
			p, err := n.place(ctx, q)
			if err != nil {
				return err
			}
			hooks, err := webhooksOf(ctx, q, p.WorkspaceID, p.ProjectID)
			if err != nil {
				return err
			}
			var told []string
			if err := q.Select(ctx, &told, `SELECT webhook_id FROM webhook_deliveries WHERE event_id = ?`, e.ID); err != nil {
				return err
			}
			for _, h := range hooks {
				if h.AgentID != nil || !h.wants(kind) || slices.Contains(told, h.ID) {
					continue
				}
				if err := deliver(ctx, q, h.ID, n, p); err != nil {
					return err
				}
				q.AfterCommit(s.wakeJobs)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

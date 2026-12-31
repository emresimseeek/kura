package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/recurrence"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	maxRules        = 50
	maxRuleActions  = 10
	maxRuleValues   = 50
	ruleRunsPerHour = 60
	maxRunsPerHour  = 500
	// ruleAgentsPerDay is how often one rule starts an agent. Each start costs money.
	ruleAgentsPerDay = 10
	// maxRuleDepth ends a chain of rules and of the agents that they start.
	maxRuleDepth = 3
	// ruleFailures in a row switch a rule off.
	ruleFailures = 5
	maxRuleText  = 4000
)

// What starts a rule.
const (
	onIssueCreated    = "issue.created"
	onIssueChanged    = "issue.changed"
	onIssueResolved   = "issue.resolved"
	onIssueReopened   = "issue.reopened"
	onCommentCreated  = "comment.created"
	onIssueOverdue    = "issue.overdue"
	onPullMerged      = "pull.merged"
	onPullFailed      = "pull.failed"
	onPullOpened      = "pull.opened"
	onReleaseReleased = "release.released"
	onSchedule        = "schedule"
)

var ruleTriggers = []string{onIssueCreated, onIssueChanged, onIssueResolved, onIssueReopened, onCommentCreated, onIssueOverdue,
	onPullMerged, onPullFailed, onPullOpened, onReleaseReleased, onSchedule}

var pullAuthorRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,99}$`)

func validPullAuthor(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 100 {
		return false
	}
	if strings.HasSuffix(strings.ToLower(s), "[bot]") {
		s = s[:len(s)-len("[bot]")]
	}
	return pullAuthorRe.MatchString(s)
}

// ruleFields are the fields of issue.changed. Custom fields are named field:ID or field:NAME.
var ruleFields = []string{"title", "description", "type_id", "status_id", "priority", "assignee_id", "parent_id", "sprint_id", "estimate",
	"start_date", "due_date", "label_ids", "release_ids", "links"}

// What a rule does.
const (
	doSet         = "set"
	doComment     = "comment"
	doCreateIssue = "create_issue"
	doLink        = "link"
	doNotify      = "notify"
	doStartAgent  = "start_agent"
)

var ruleActions = []string{doSet, doComment, doCreateIssue, doLink, doNotify, doStartAgent}

// AutomationTrigger says when a rule is looked at.
type AutomationTrigger struct {
	On     string   `json:"on" enum:"issue.created,issue.changed,issue.resolved,issue.reopened,comment.created,issue.overdue,pull.merged,pull.failed,pull.opened,release.released,schedule"`
	Field  string   `json:"field,omitempty" doc:"For issue.changed: title, description, type_id, status_id, priority, assignee_id, parent_id, sprint_id, estimate, start_date, due_date, label_ids, release_ids, links, field:ID or field:NAME. Any field when absent"`
	From   []string `json:"from,omitempty" doc:"For issue.changed: one of these was the value before, or was taken away from labels and releases. none means empty"`
	To     []string `json:"to,omitempty" doc:"For issue.changed: one of these is the value now, or was added to labels and releases. none means empty"`
	By     string   `json:"by,omitempty" enum:"people,agents" doc:"Only changes by people, or only those by agents"`
	Author string   `json:"author,omitempty" doc:"For pull.opened: GitHub account login. Use name[bot] for a bot account (such as dependabot[bot]), or name for a user account"`
	Every  string   `json:"every,omitempty" doc:"For schedule: 1d, 2w, 1m, or 1w:mon,thu"`
	Time   string   `json:"time,omitempty" doc:"For schedule: HH:MM in the time zone of whoever the rule acts for. 09:00 when absent"`
	Date   string   `json:"date,omitempty" doc:"For schedule: the first day"`
}

// AutomationAction is one step of a rule.
type AutomationAction struct {
	Do string `json:"do" enum:"set,comment,create_issue,link,notify,start_agent"`

	StatusID     string   `json:"status_id,omitempty" doc:"For set and create_issue, like the next ones"`
	TypeID       string   `json:"type_id,omitempty"`
	Priority     string   `json:"priority,omitempty" enum:"none,low,medium,high,urgent"`
	AssigneeID   string   `json:"assignee_id,omitempty" doc:"A person or none. For create_issue also an agent, which starts"`
	SprintID     string   `json:"sprint_id,omitempty" doc:"A sprint or none"`
	AddLabels    []string `json:"add_label_ids,omitempty"`
	RemoveLabels []string `json:"remove_label_ids,omitempty" doc:"For set only"`
	DueInDays    *int     `json:"due_in_days,omitempty" doc:"The due date, counted from the day of the run"`

	Title       string `json:"title,omitempty" doc:"For create_issue. {{key}} and {{title}} are those of the issue, {{date}} is today"`
	Description string `json:"description,omitempty" doc:"For create_issue. {{key}} and {{date}} work here too"`
	Child       bool   `json:"child,omitempty" doc:"For create_issue: below the issue of the run"`

	Text string `json:"text,omitempty" doc:"For comment, notify and start_agent. {{key}} and {{date}} work here too"`

	Kind    string `json:"kind,omitempty" enum:"blocks,blocked_by,relates,duplicates,duplicated_by" doc:"For link"`
	IssueID string `json:"issue_id,omitempty" doc:"For link: the ID or key of another issue of the project"`

	To []string `json:"to,omitempty" doc:"For notify: user IDs, assignee, reporter or managers"`

	AgentID string `json:"agent_id,omitempty" doc:"For start_agent: an agent, or assignee for the agent that has the issue"`
}

// Automation is a rule of a project.
type Automation struct {
	ID        string            `json:"id"`
	ProjectID string            `json:"project_id"`
	Name      string            `json:"name"`
	Enabled   bool              `json:"enabled"`
	Trigger   AutomationTrigger `json:"trigger"`
	// Condition is a query of the issue list. The issue has to match it when the rule runs.
	Condition      map[string]string  `json:"condition" doc:"Names and values of the issue list query. The issue has to match when the rule runs"`
	Actions        []AutomationAction `json:"actions"`
	AfterRules     bool               `json:"after_rules" doc:"Whether changes by other rules start it too"`
	MaxPerHour     int                `json:"max_per_hour" doc:"More runs within an hour switch the rule off"`
	RunsAs         *string            `json:"runs_as" doc:"Whose rights it uses: the last one who changed what it does"`
	RunsAsTimeZone *string            `json:"runs_as_time_zone" doc:"IANA time zone it runs in (for an agent, its owner's), or null without runs_as"`
	CreatedBy      *string            `json:"created_by"`
	OffReason      *string            `json:"off_reason" doc:"Why Kura switched it off"`
	Failures       int                `json:"failures" doc:"Failed runs in a row. 5 switch it off"`
	NextRunAt      *int64             `json:"next_run_at"`
	LastRunAt      *int64             `json:"last_run_at"`
	Revision       int64              `json:"revision"`
	CreatedAt      int64              `json:"created_at"`
	UpdatedAt      int64              `json:"updated_at"`
}

// AutomationInput makes or changes a rule. Absent fields stay as they are.
type AutomationInput struct {
	Name       *string             `json:"name,omitempty"`
	Enabled    *bool               `json:"enabled,omitempty" doc:"A new rule is off when absent"`
	Trigger    *AutomationTrigger  `json:"trigger,omitempty"`
	Condition  *map[string]string  `json:"condition,omitempty"`
	Actions    *[]AutomationAction `json:"actions,omitempty"`
	AfterRules *bool               `json:"after_rules,omitempty"`
	MaxPerHour *int                `json:"max_per_hour,omitempty" doc:"1 to 500, 60 when absent"`
	Revision   *int64              `json:"revision,omitempty" doc:"Refused with 409 when this is not current"`
}

type automationRow struct {
	ID            string  `db:"id"`
	ProjectID     string  `db:"project_id"`
	Name          string  `db:"name"`
	Enabled       bool    `db:"enabled"`
	TriggerOn     string  `db:"trigger_on"`
	TriggerRaw    string  `db:"trigger_spec"`
	ConditionRaw  string  `db:"condition_spec"`
	ActionsRaw    string  `db:"actions_spec"`
	AfterRules    bool    `db:"after_rules"`
	MaxPerHour    int     `db:"max_per_hour"`
	RunsAs        *string `db:"runs_as"`
	KeyID         *string `db:"key_id"`
	CreatedBy     *string `db:"created_by"`
	OffReason     *string `db:"off_reason"`
	Failures      int     `db:"failures"`
	NextRunAt     *int64  `db:"next_run_at"`
	NextRunDate   *string `db:"next_run_date"`
	RecurrenceDay int     `db:"recurrence_day"`
	ScanFrom      *string `db:"scan_from"`
	LastRunAt     *int64  `db:"last_run_at"`
	Revision      int64   `db:"revision"`
	CreatedAt     int64   `db:"created_at"`
	UpdatedAt     int64   `db:"updated_at"`
}

func (r automationRow) trigger() AutomationTrigger { return fromJSON[AutomationTrigger](r.TriggerRaw) }
func (r automationRow) condition() map[string]string {
	return fromJSON[map[string]string](r.ConditionRaw)
}
func (r automationRow) actions() []AutomationAction {
	return fromJSON[[]AutomationAction](r.ActionsRaw)
}

func (r automationRow) view() Automation {
	condition := r.condition()
	if condition == nil {
		condition = map[string]string{}
	}
	return Automation{ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, Enabled: r.Enabled, Trigger: r.trigger(), Condition: condition,
		Actions: orEmpty(r.actions()), AfterRules: r.AfterRules, MaxPerHour: r.MaxPerHour, RunsAs: r.RunsAs, CreatedBy: r.CreatedBy,
		OffReason: r.OffReason, Failures: r.Failures, NextRunAt: r.NextRunAt, LastRunAt: r.LastRunAt, Revision: r.Revision, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

var errRulesOutside = fail(http.StatusForbidden, "outside_scope",
	"This job works on text from outside, so it cannot see or change automations. Leave the wish in a comment for a person or an agent of the project")

// ruleProject loads the project of a rule for the caller.
func (s *Service) ruleProject(ctx context.Context, q *store.Q, a Actor, projectID string, need level) (projectAccess, error) {
	acc, err := s.project(ctx, q, a, projectID, need)
	if err == nil && a.outsideConfined() {
		err = errRulesOutside
	}
	return acc, err
}

func loadRule(ctx context.Context, q *store.Q, projectID, id string) (automationRow, error) {
	var r automationRow
	err := q.Get(ctx, &r, `SELECT * FROM automation_rules WHERE id = ? AND project_id = ?`, id, projectID)
	return r, orNotFound(err)
}

func automationView(ctx context.Context, q *store.Q, r automationRow) (Automation, error) {
	out := r.view()
	if r.RunsAs == nil {
		return out, nil
	}
	zone, err := zoneOf(ctx, q, Actor{UserID: *r.RunsAs})
	if err != nil {
		return Automation{}, err
	}
	out.RunsAsTimeZone = optional(zone)
	return out, nil
}

func (s *Service) Automations(ctx context.Context, a Actor, projectID string) ([]Automation, error) {
	q := s.DB.Q()
	if _, err := s.ruleProject(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	var rows []struct {
		automationRow
		RunsAsTimeZone *string `db:"runs_as_time_zone"`
	}
	if err := q.Select(ctx, &rows, `SELECT r.*, NULLIF(COALESCE(ro.time_zone, ru.time_zone), '') AS runs_as_time_zone
		FROM automation_rules r
		LEFT JOIN users ru ON ru.id = r.runs_as
		LEFT JOIN users ro ON ro.id = ru.owner_id
		WHERE r.project_id = ? ORDER BY r.id`, projectID); err != nil {
		return nil, err
	}
	out := make([]Automation, len(rows))
	for i, r := range rows {
		out[i] = r.view()
		out[i].RunsAsTimeZone = r.RunsAsTimeZone
	}
	return out, nil
}

func (s *Service) Automation(ctx context.Context, a Actor, projectID, id string) (Automation, error) {
	q := s.DB.Q()
	if _, err := s.ruleProject(ctx, q, a, projectID, canRead); err != nil {
		return Automation{}, err
	}
	r, err := loadRule(ctx, q, projectID, id)
	if err != nil {
		return Automation{}, err
	}
	return automationView(ctx, q, r)
}

// apply writes in to r.
func (in AutomationInput) apply(r *automationRow) (err error) {
	if in.Name != nil {
		if r.Name, err = line("Name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Trigger != nil {
		tr := *in.Trigger
		tr.Author = strings.TrimSpace(tr.Author)
		r.TriggerRaw, r.TriggerOn = toJSON(tr), tr.On
	}
	if in.Condition != nil {
		condition := map[string]string{}
		for name, value := range *in.Condition {
			if value != "" {
				condition[name] = value
			}
		}
		if r.ConditionRaw = toJSON(condition); len(r.ConditionRaw) > maxFilterQuery {
			return invalid("The condition is too long")
		}
	}
	if in.Actions != nil {
		if len(*in.Actions) > maxRuleActions {
			return invalid(fmt.Sprintf("An automation has 1 to %d actions", maxRuleActions))
		}
		r.ActionsRaw = toJSON(*in.Actions)
	}
	if in.AfterRules != nil {
		r.AfterRules = *in.AfterRules
	}
	if in.MaxPerHour != nil {
		if r.MaxPerHour = *in.MaxPerHour; r.MaxPerHour < 1 || r.MaxPerHour > maxRunsPerHour {
			return invalid(fmt.Sprintf("max_per_hour is 1 to %d", maxRunsPerHour))
		}
	}
	return nil
}

// actsLike reports whether two versions of a rule do the same.
func (r automationRow) actsLike(o automationRow) bool {
	return r.TriggerRaw == o.TriggerRaw && r.ConditionRaw == o.ConditionRaw && r.ActionsRaw == o.ActionsRaw && r.AfterRules == o.AfterRules && r.MaxPerHour == o.MaxPerHour
}

// readRule applies in to r with the names in it turned into IDs.
func (s *Service) readRule(ctx context.Context, q *store.Q, a Actor, p Project, r *automationRow, in AutomationInput) (ruleScopes, error) {
	if err := in.apply(r); err != nil {
		return nil, err
	}
	scopes, err := s.ruleScopes(ctx, q, p)
	if err != nil || in.Trigger == nil && in.Condition == nil && in.Actions == nil {
		return scopes, err
	}
	if in.Condition != nil {
		// The same names and short forms as in a saved filter.
		condition, err := s.normalizeFilterQuery(ctx, q, a, p.WorkspaceID, &p.ID, r.condition())
		if err != nil {
			return scopes, err
		}
		r.ConditionRaw = toJSON(condition)
	}
	return scopes, r.named(scopes)
}

// takeOver makes the rule use the rights of a, who changed what it does or switched it on.
// Otherwise somebody with few rights could have a rule of somebody with more do things.
func (r *automationRow) takeOver(a Actor) {
	r.RunsAs, r.KeyID = &a.UserID, optional(a.KeyID)
	if a.Kind == "agent" {
		r.RunsAs = optional(firstNonEmpty(a.AgentID, a.UserID))
	}
	if a.JobID != "" {
		// The key ends with the job, so the agent itself is asked for at each run.
		r.KeyID = nil
	}
}

func (s *Service) CreateAutomation(ctx context.Context, a Actor, projectID string, in AutomationInput) (Automation, error) {
	var out Automation
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.ruleProject(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if in.Name == nil || in.Trigger == nil || in.Actions == nil {
			return invalid("An automation needs name, trigger and actions")
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		var count int
		if err := q.Get(ctx, &count, `SELECT COUNT(*) FROM automation_rules WHERE project_id = ?`, projectID); err != nil {
			return err
		}
		if count >= maxRules {
			return fail(http.StatusConflict, "limit_reached", fmt.Sprintf("A project can have at most %d automations. Change or delete one that is off", maxRules))
		}
		now := s.clock().UnixMilli()
		r := automationRow{ID: store.NewID(), ProjectID: projectID, ConditionRaw: "{}", MaxPerHour: ruleRunsPerHour, CreatedBy: &a.UserID, Revision: 1, CreatedAt: now, UpdatedAt: now}
		scopes, err := s.readRule(ctx, q, a, acc.Project, &r, in)
		if err != nil {
			return err
		}
		r.Enabled = in.Enabled != nil && *in.Enabled
		r.takeOver(a)
		if err := s.checkRule(ctx, q, a, acc, &r, scopes); err != nil {
			return err
		}
		if err := s.planRule(ctx, q, &r); err != nil {
			return err
		}
		if err := q.Insert(ctx, "automation_rules", `id, project_id, name, enabled, trigger_on, trigger_spec, condition_spec, actions_spec, after_rules, max_per_hour,
			runs_as, key_id, created_by, failures, next_run_at, next_run_date, recurrence_day, scan_from, revision, created_at, updated_at`,
			r.ID, r.ProjectID, r.Name, r.Enabled, r.TriggerOn, r.TriggerRaw, r.ConditionRaw, r.ActionsRaw, r.AfterRules, r.MaxPerHour,
			r.RunsAs, r.KeyID, r.CreatedBy, 0, r.NextRunAt, r.NextRunDate, r.RecurrenceDay, r.ScanFrom, r.Revision, now, now); err != nil {
			return err
		}
		out, err = automationView(ctx, q, r)
		if err != nil {
			return err
		}
		managers, err := projectManagers(ctx, q, acc.Project.WorkspaceID, projectID)
		if err != nil {
			return err
		}
		e := projectEvent(acc.Project, "automation.created").changed("", nil, &r.Name)
		e.Ref, e.Tell = r.ID, managers
		if err := s.record(ctx, q, a, e); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "automation.created", "project", projectID, map[string]any{"automation_id": r.ID, "automation": r.Name, "enabled": r.Enabled})
	})
	return out, err
}

func (s *Service) UpdateAutomation(ctx context.Context, a Actor, projectID, id string, in AutomationInput) (Automation, error) {
	var out Automation
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.ruleProject(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := q.Lock(ctx, "automation_rules", id); err != nil {
			return orNotFound(err)
		}
		r, err := loadRule(ctx, q, projectID, id)
		if err != nil {
			return err
		}
		if in.Revision != nil && *in.Revision != r.Revision {
			return errStale
		}
		before := r
		scopes, err := s.readRule(ctx, q, a, acc.Project, &r, in)
		if err != nil {
			return err
		}
		acts := !r.actsLike(before)
		if in.Enabled != nil {
			r.Enabled = *in.Enabled
		}
		on := r.Enabled && !before.Enabled
		if acts || on {
			r.takeOver(a)
			if err := s.checkRule(ctx, q, a, acc, &r, scopes); err != nil {
				return err
			}
		}
		if on || !r.Enabled && before.Enabled {
			r.OffReason, r.Failures = nil, 0
		}
		if acts || r.Enabled != before.Enabled {
			if err := s.planRule(ctx, q, &r); err != nil {
				return err
			}
			if r.ScanFrom != nil && before.ScanFrom != nil {
				// It goes on waiting for the same, so the days not looked at yet stay.
				r.ScanFrom = before.ScanFrom
			}
		}
		if reflect.DeepEqual(before, r) {
			out, err = automationView(ctx, q, r)
			return err
		}
		r.Revision, r.UpdatedAt = r.Revision+1, s.clock().UnixMilli()
		if err := q.Exec(ctx, `UPDATE automation_rules SET name = ?, enabled = ?, trigger_on = ?, trigger_spec = ?, condition_spec = ?, actions_spec = ?, after_rules = ?, max_per_hour = ?,
			runs_as = ?, key_id = ?, off_reason = ?, failures = ?, next_run_at = ?, next_run_date = ?, recurrence_day = ?, scan_from = ?, revision = ?, updated_at = ? WHERE id = ?`,
			r.Name, r.Enabled, r.TriggerOn, r.TriggerRaw, r.ConditionRaw, r.ActionsRaw, r.AfterRules, r.MaxPerHour,
			r.RunsAs, r.KeyID, r.OffReason, r.Failures, r.NextRunAt, r.NextRunDate, r.RecurrenceDay, r.ScanFrom, r.Revision, r.UpdatedAt, id); err != nil {
			return err
		}
		// What waits was started by the rule as it was.
		drop := ""
		if !r.Enabled {
			drop = ruleOffEarly
		} else if r.TriggerRaw != before.TriggerRaw {
			drop = "The trigger of the automation was changed before it began"
		}
		if drop != "" {
			if err := s.dropRuns(ctx, q, id, drop); err != nil {
				return err
			}
		}
		out, err = automationView(ctx, q, r)
		if err != nil {
			return err
		}
		// Whoever the rule acted for hears that somebody else changed or stopped it.
		e := projectEvent(acc.Project, "automation.changed").changed("", nil, &r.Name)
		if r.Enabled != before.Enabled {
			e = projectEvent(acc.Project, map[bool]string{true: "automation.on", false: "automation.off"}[r.Enabled]).changed("", nil, &r.Name)
		}
		e.Ref = r.ID
		if before.RunsAs != nil {
			if e.Tell, err = withOwner(ctx, q, *before.RunsAs); err != nil {
				return err
			}
		}
		if err := s.record(ctx, q, a, e); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "automation.updated", "project", projectID, map[string]any{"automation_id": r.ID, "automation": r.Name, "enabled": r.Enabled})
	})
	return out, err
}

// DeleteAutomation deletes a rule with its runs. Without projectID it is looked up.
func (s *Service) DeleteAutomation(ctx context.Context, a Actor, projectID, id string) error {
	if err := a.mayDelete(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if projectID == "" {
			if err := q.Get(ctx, &projectID, `SELECT project_id FROM automation_rules WHERE id = ?`, id); err != nil {
				return orNotFound(err)
			}
		}
		acc, err := s.ruleProject(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		r, err := loadRule(ctx, q, projectID, id)
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM automation_rules WHERE id = ?`, id); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "automation.deleted", "project", projectID, map[string]any{"automation_id": r.ID, "automation": r.Name})
	})
}

// withOwner is a person, or an agent and its owner.
func withOwner(ctx context.Context, q *store.Q, userID string) ([]string, error) {
	var ids []string
	err := q.Select(ctx, &ids, `SELECT id FROM users WHERE id = ? UNION SELECT owner_id FROM users WHERE id = ? AND owner_id IS NOT NULL`, userID, userID)
	return ids, err
}

// Checking

// ruleScope holds what a rule of a project may name, by ID and by name.
type ruleScope struct {
	what   string
	ids    map[string]bool
	names  map[string][]string
	labels []string
}

func (c ruleScope) check(values ...string) error {
	for _, v := range values {
		if v != "" && !c.ids[v] {
			return invalid(QuoteName(v) + " is no " + c.what + " of this project")
		}
	}
	return nil
}

// id turns a name into the ID. Words that stand for something else stay as they are.
func (c ruleScope) id(v string, words ...string) (string, error) {
	if v == "" || c.ids[v] || slices.Contains(words, v) {
		return v, nil
	}
	found := c.names[strings.ToLower(strings.TrimSpace(v))]
	if len(found) != 1 {
		if full := c.names[NormalizePersonRef(v)]; len(full) > 0 {
			found = full
		}
	}
	switch len(found) {
	case 0:
		known := c.labels
		more := ""
		if len(known) > 20 {
			known, more = known[:20], " and more"
		}
		return "", invalid(QuoteName(v) + " is no " + c.what + " of this project. There are: " + strings.Join(known, ", ") + more)
	case 1:
		return found[0], nil
	}
	return "", invalid("Several have the name " + QuoteName(v) + ". Give the ID of the " + c.what)
}

func (c ruleScope) all(values []string, words ...string) ([]string, error) {
	out := make([]string, len(values))
	for i, v := range values {
		var err error
		if out[i], err = c.id(v, words...); err != nil {
			return nil, err
		}
	}
	return out, nil
}

type ruleScopes map[string]ruleScope

func (s *Service) ruleScopes(ctx context.Context, q *store.Q, p Project) (ruleScopes, error) {
	people, err := s.audience(ctx, q, p.WorkspaceID, p.ID)
	if err != nil {
		return nil, err
	}
	out := ruleScopes{}
	for name, look := range map[string][3]string{
		"status":  {"status", `SELECT id, name FROM statuses WHERE project_id = ?`, p.ID},
		"type":    {"type", `SELECT id, name FROM issue_types WHERE project_id = ?`, p.ID},
		"sprint":  {"sprint", `SELECT id, name FROM sprints WHERE project_id = ?`, p.ID},
		"release": {"release", `SELECT id, name FROM releases WHERE project_id = ?`, p.ID},
		"label":   {"label", `SELECT id, name FROM labels WHERE workspace_id = ?`, p.WorkspaceID},
		"field":   {"custom field", `SELECT id, name FROM custom_fields WHERE project_id = ?`, p.ID},
		"person":  {"person or agent", `SELECT u.id, u.name, COALESCE(o.name, '') AS owner FROM users u JOIN workspace_members wm ON wm.user_id = u.id LEFT JOIN users o ON o.id = u.owner_id WHERE wm.workspace_id = ? AND u.disabled_at IS NULL`, p.WorkspaceID},
	} {
		var rows []struct {
			ID    string `db:"id"`
			Name  string `db:"name"`
			Owner string `db:"owner"`
		}
		if err := q.Select(ctx, &rows, look[1], look[2]); err != nil {
			return nil, err
		}
		c := ruleScope{look[0], map[string]bool{}, map[string][]string{}, nil}
		seen := map[string]bool{}
		for _, r := range rows {
			if name == "person" && !people[r.ID] {
				continue
			}
			label := strings.TrimSpace(r.Name)
			key := strings.ToLower(label)
			c.ids[r.ID], c.names[key] = true, append(c.names[key], r.ID)
			if r.Owner != "" {
				// "Helper · Ada" tells two agents with one name apart.
				display := label + " · " + strings.TrimSpace(r.Owner)
				full := NormalizePersonRef(display)
				c.names[full] = append(c.names[full], r.ID)
				label = display
			}
			if label != "" && !seen[label] {
				seen[label] = true
				c.labels = append(c.labels, label)
			}
		}
		slices.SortFunc(c.labels, func(a, b string) int {
			return cmp.Or(cmp.Compare(strings.ToLower(a), strings.ToLower(b)), cmp.Compare(a, b))
		})
		out[name] = c
	}
	return out, nil
}

// fieldScopes says for which fields of a change the values are IDs.
var fieldScopes = map[string]string{"status_id": "status", "type_id": "type", "sprint_id": "sprint", "label_ids": "label", "release_ids": "release", "assignee_id": "person"}

// named writes the ID wherever somebody gave a name, so that a rule goes on when a
// status or a person is renamed.
func (r *automationRow) named(scopes ruleScopes) (err error) {
	t := r.trigger()
	if name, custom := strings.CutPrefix(t.Field, "field:"); custom {
		id, err := scopes["field"].id(name)
		if err != nil {
			return err
		}
		t.Field = "field:" + id
	}
	if scope, ok := fieldScopes[t.Field]; ok {
		if t.From, err = scopes[scope].all(t.From, "none"); err != nil {
			return err
		}
		if t.To, err = scopes[scope].all(t.To, "none"); err != nil {
			return err
		}
	}
	r.TriggerRaw = toJSON(t)

	actions := r.actions()
	for i := range actions {
		act := &actions[i]
		for _, f := range []struct {
			value *string
			scope string
			words []string
		}{
			{&act.StatusID, "status", nil}, {&act.TypeID, "type", nil}, {&act.SprintID, "sprint", []string{"none"}},
			{&act.AssigneeID, "person", []string{"none"}}, {&act.AgentID, "person", []string{"assignee"}},
		} {
			if *f.value, err = scopes[f.scope].id(*f.value, f.words...); err != nil {
				return inAction(i, err)
			}
		}
		if act.AddLabels, err = scopes["label"].all(act.AddLabels); err != nil {
			return inAction(i, err)
		}
		if act.RemoveLabels, err = scopes["label"].all(act.RemoveLabels); err != nil {
			return inAction(i, err)
		}
		if act.To, err = scopes["person"].all(act.To, "assignee", "reporter", "managers"); err != nil {
			return inAction(i, err)
		}
	}
	r.ActionsRaw = toJSON(actions)

	if condition := r.condition(); len(condition) > 0 {
		resolved := make(map[string]string, len(condition))
		seen := make(map[string]string, len(condition))
		for _, k := range slices.Sorted(maps.Keys(condition)) {
			key := k
			if prefix, name, custom := strings.Cut(k, "."); custom && oneOf(prefix, "field", "field_from", "field_to", "field_empty") {
				id, err := scopes["field"].id(name)
				if err != nil {
					return err
				}
				key = prefix + "." + id
			}
			if prev, dup := seen[key]; dup {
				return invalid("Use either " + QuoteName(prev) + " or " + QuoteName(k) + ", not both")
			}
			seen[key] = k
			resolved[key] = condition[k]
		}
		r.ConditionRaw = toJSON(resolved)
	}
	return nil
}

// checkRule refuses a rule that could not do its work: names that do not exist, and
// actions that a may not take.
func (s *Service) checkRule(ctx context.Context, q *store.Q, a Actor, acc projectAccess, r *automationRow, scopes ruleScopes) error {
	p := acc.Project
	t := r.trigger()
	if err := t.check(scopes); err != nil {
		return err
	}
	condition := r.condition()
	if err := s.checkRuleCondition(ctx, q, a, p, condition, scopes); err != nil {
		return err
	}
	actions := r.actions()
	if len(actions) == 0 || len(actions) > maxRuleActions {
		return invalid(fmt.Sprintf("An automation has 1 to %d actions", maxRuleActions))
	}
	if t.On == onReleaseReleased && len(condition) > 0 {
		return invalid("A release has no issue to which a condition could apply")
	}
	if t.On == onPullOpened && len(condition) > 0 {
		return invalid("A pull request has no issue to which a condition could apply")
	}
	hasIssue := !oneOf(t.On, onReleaseReleased, onPullOpened) && (t.On != onSchedule || len(condition) > 0)
	starts := 0
	for i := range actions {
		start, err := s.checkRuleAction(ctx, q, a, acc, &actions[i], hasIssue, scopes)
		if err != nil {
			return inAction(i, err)
		}
		if start {
			starts++
		}
	}
	if starts > 1 {
		return invalid("An automation starts at most one agent")
	}
	r.ActionsRaw = toJSON(actions)
	return nil
}

// inAction says in which action, counted from 1, something is wrong.
func inAction(i int, err error) error {
	if e, ok := err.(*Error); ok {
		return &Error{Status: e.Status, Code: e.Code, Message: fmt.Sprintf("Action %d: %s", i+1, e.Message), Missing: e.Missing, cause: e.cause}
	}
	return err
}

func (t AutomationTrigger) check(scopes ruleScopes) error {
	if !slices.Contains(ruleTriggers, t.On) {
		return invalid("Unknown trigger " + QuoteName(t.On) + ". Use one of " + strings.Join(ruleTriggers, ", "))
	}
	if t.By != "" && !oneOf(t.By, "people", "agents") {
		return invalid("by is people or agents")
	}
	if t.By != "" && !oneOf(t.On, onIssueCreated, onIssueChanged, onIssueResolved, onIssueReopened, onCommentCreated) {
		return invalid("by is for changes of issues and comments only")
	}
	if t.Author != "" && t.On != onPullOpened {
		return invalid("author is for pull.opened only")
	}
	if t.Author != "" && !validPullAuthor(t.Author) {
		return invalid("author must be a GitHub login or name[bot]")
	}
	if t.On != onIssueChanged && (t.Field != "" || len(t.From)+len(t.To) > 0) {
		return invalid("field, from and to are for issue.changed only")
	}
	if t.On != onSchedule && t.Every+t.Time+t.Date != "" {
		return invalid("every, time and date are for schedule only")
	}
	switch t.On {
	case onIssueChanged:
		field, custom := strings.CutPrefix(t.Field, "field:")
		switch {
		case custom:
			if err := scopes["field"].check(field); err != nil {
				return err
			}
		case t.Field != "" && !slices.Contains(ruleFields, t.Field):
			return invalid("Unknown field " + QuoteName(t.Field) + ". Use field:ID or field:NAME, or one of " + strings.Join(ruleFields, ", "))
		}
		if t.Field == "" && len(t.From)+len(t.To) > 0 {
			return invalid("from and to need a field")
		}
		if len(t.From) > maxRuleValues || len(t.To) > maxRuleValues {
			return invalid(fmt.Sprintf("from and to have at most %d values", maxRuleValues))
		}
		if oneOf(t.Field, "description", "title", "links") && len(t.From)+len(t.To) > 0 {
			return invalid("The history does not compare values of " + t.Field)
		}
		scope := fieldScopes[t.Field]
		for _, v := range slices.Concat(t.From, t.To) {
			if v == "none" {
				continue
			}
			if t.Field == "priority" && !oneOf(v, "low", "medium", "high", "urgent") {
				return invalid("Unknown priority " + QuoteName(v))
			}
			if scope != "" {
				if err := scopes[scope].check(v); err != nil {
					return err
				}
			}
		}
	case onSchedule:
		if !recurrence.Valid(t.Every) {
			return invalid("every is a number and d, w, m or y, such as 1d, 2w or 1w:mon,thu")
		}
		if t.Date != "" {
			if err := date("date", t.Date); err != nil {
				return err
			}
		}
		if t.Time != "" {
			if _, err := time.Parse("15:04", t.Time); err != nil {
				return invalid("time must be like 09:00")
			}
		}
	}
	return nil
}

// conditionNames are the names that a condition can use, which is all of the issue list
// but what chooses the project and shapes the list.
var conditionNames = func() map[string]bool {
	out := map[string]bool{}
	t := reflect.TypeFor[IssueFilter]()
	for i := range t.NumField() {
		if name := t.Field(i).Tag.Get("query"); name != "" && !oneOf(name, "project_id", "key", "archived", "deleted", "sort", "order", "limit", "offset", "updated_since", "activity_since") {
			out[name] = true
		}
	}
	return out
}()

func (s *Service) checkRuleCondition(ctx context.Context, q *store.Q, a Actor, p Project, condition map[string]string, scopes ruleScopes) error {
	for name := range condition {
		prefix, field, custom := strings.Cut(name, ".")
		if custom && oneOf(prefix, "field", "field_from", "field_to", "field_empty") {
			if err := scopes["field"].check(field); err != nil {
				return err
			}
			continue
		}
		if !conditionNames[name] {
			return invalid("The condition does not know " + QuoteName(name) + ". It takes the names of the issue list, such as status_id, category, type_id, priority, label_id, assignee_id or q")
		}
	}
	// Whatever else is wrong shows when it is asked.
	_, err := s.ruleMatches(ctx, q, a, p.ID, condition, []string{""})
	return err
}

// ruleMatches returns which of the issues match a condition now.
func (s *Service) ruleMatches(ctx context.Context, q *store.Q, a Actor, projectID string, condition map[string]string, ids []string) ([]string, error) {
	f, err := ParseIssueFilter(condition).where(ctx, q, a, []string{projectID})
	if err != nil {
		return nil, err
	}
	f.in("i.id", ids)
	var out []string
	return out, q.Select(ctx, &out, `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id WHERE `+f.String(), f.args...)
}

func (s *Service) checkRuleAction(ctx context.Context, q *store.Q, a Actor, acc projectAccess, act *AutomationAction, hasIssue bool, scopes ruleScopes) (starts bool, err error) {
	if !slices.Contains(ruleActions, act.Do) {
		return false, invalid("Unknown action " + QuoteName(act.Do) + ". Use one of " + strings.Join(ruleActions, ", "))
	}
	if !hasIssue && (oneOf(act.Do, doSet, doComment, doLink, doStartAgent) || act.Child) {
		return false, invalid("There is no issue to act on: a schedule needs a condition that finds some, and a release has none. Use create_issue or notify")
	}
	for _, c := range []struct {
		scope  string
		values []string
	}{{"status", []string{act.StatusID}}, {"type", []string{act.TypeID}}, {"label", slices.Concat(act.AddLabels, act.RemoveLabels)}} {
		if err := scopes[c.scope].check(c.values...); err != nil {
			return false, err
		}
	}
	if act.SprintID != "none" {
		if err := scopes["sprint"].check(act.SprintID); err != nil {
			return false, err
		}
	}
	if act.AssigneeID != "none" {
		if err := scopes["person"].check(act.AssigneeID); err != nil {
			return false, err
		}
	}
	if act.Priority != "" && !oneOf(act.Priority, "none", "low", "medium", "high", "urgent") {
		return false, invalid("Unknown priority " + QuoteName(act.Priority))
	}
	if act.DueInDays != nil && (*act.DueInDays < 0 || *act.DueInDays > 3650) {
		return false, invalid("due_in_days is 0 to 3650")
	}
	for name, value := range map[string]string{"The title": act.Title, "The description": act.Description, "The text": act.Text} {
		if len(value) > maxRuleText {
			return false, invalid(name + " is too long")
		}
		if !hasIssue && (strings.Contains(value, "{{key}}") || strings.Contains(value, "{{title}}")) {
			return false, invalid("There is no issue whose {{key}} or {{title}} could be filled in")
		}
	}
	if strings.Contains(act.Description+act.Text, "{{title}}") {
		return false, invalid("{{title}} works in the title only. {{key}} shows the issue in a text")
	}
	agent := act.AgentID
	switch act.Do {
	case doSet:
		if act.StatusID+act.TypeID+act.Priority+act.AssigneeID+act.SprintID == "" && len(act.AddLabels)+len(act.RemoveLabels) == 0 && act.DueInDays == nil {
			return false, invalid("set needs something to set")
		}
		if ok, err := isAgent(ctx, q, optional(act.AssigneeID)); err != nil {
			return false, err
		} else if ok {
			return false, invalid("Use start_agent to give the issue to an agent")
		}
	case doComment:
		if strings.TrimSpace(act.Text) == "" {
			return false, invalid("comment needs text")
		}
	case doCreateIssue:
		if strings.TrimSpace(act.Title) == "" {
			return false, invalid("create_issue needs a title")
		}
		if ok, err := isAgent(ctx, q, optional(act.AssigneeID)); err != nil {
			return false, err
		} else if ok {
			agent = act.AssigneeID
		}
	case doLink:
		if !oneOf(act.Kind, "blocks", "blocked_by", "relates", "duplicates", "duplicated_by") {
			return false, invalid("kind is blocks, blocked_by, relates, duplicates or duplicated_by")
		}
		if strings.TrimSpace(act.IssueID) == "" {
			return false, invalid("link needs issue_id")
		}
		other, _, err := s.issue(ctx, q, a, act.IssueID, canRead)
		if err != nil {
			return false, err
		}
		if other.ProjectID != acc.Project.ID {
			return false, invalid("An automation links issues of its own project only")
		}
		// The key is what people and agents can read, and an old one still finds the issue.
		act.IssueID = other.Key
	case doNotify:
		if strings.TrimSpace(act.Text) == "" || len(act.To) == 0 {
			return false, invalid("notify needs text and to")
		}
		if len(act.To) > maxRuleValues {
			return false, invalid(fmt.Sprintf("notify reaches at most %d", maxRuleValues))
		}
		for _, id := range act.To {
			if oneOf(id, "managers") || hasIssue && oneOf(id, "assignee", "reporter") {
				continue
			}
			if err := scopes["person"].check(id); err != nil {
				return false, err
			}
		}
	case doStartAgent:
		if agent == "" {
			return false, invalid("start_agent needs agent_id: an agent of the project, or assignee")
		}
		if agent == "assignee" {
			return true, nil
		}
		if ok, err := isAgent(ctx, q, &agent); err != nil {
			return false, err
		} else if !ok {
			return false, invalid(QuoteName(agent) + " is no agent")
		}
	}
	if agent == "" {
		return false, nil
	}
	if err := scopes["person"].check(agent); err != nil {
		return false, err
	}
	main, err := mainAgent(ctx, q, agent)
	if err != nil {
		return false, err
	}
	asRule := a
	asRule.rule = &ruleRun{}
	return true, checkPlannedAgent(ctx, q, asRule, acc.Project.ID, main, acc.Level)
}

// Clock

// ruleOverdueTime is when due dates that passed are looked at, shortly after midnight.
const ruleOverdueTime = "00:05"

// planRule sets when a rule that follows the clock runs next, and clears it for others.
func (s *Service) planRule(ctx context.Context, q *store.Q, r *automationRow) error {
	r.NextRunAt, r.NextRunDate, r.RecurrenceDay, r.ScanFrom = nil, nil, 0, nil
	if !r.Enabled || !oneOf(r.TriggerOn, onSchedule, onIssueOverdue) {
		return nil
	}
	zone, err := zoneOf(ctx, q, Actor{UserID: deref(r.RunsAs)})
	if err != nil {
		return err
	}
	now, t := s.clock(), r.trigger()
	today := dayIn(now, zone)
	if r.TriggerOn == onIssueOverdue {
		// What is overdue already stays as it is. The rule begins with the dates that pass from now on.
		r.ScanFrom = &today
		return r.nextTime(AutomationTrigger{Every: "1d", Time: ruleOverdueTime}, today, zone, now)
	}
	first := firstNonEmpty(t.Date, today)
	if t.Date == "" && strings.Contains(t.Every, ":") {
		// Weeks that name days begin with the first of them, which can be today.
		yesterday := now.In(location(zone)).AddDate(0, 0, -1).Format(time.DateOnly)
		if first, _, err = recurrence.Next(t.Every, yesterday, 0, yesterday); err != nil {
			return invalid("every has no next day")
		}
	}
	return r.nextTime(t, first, zone, now)
}

// nextTime sets the next run to the first day of the series from day on whose time is
// still to come. Runs that were missed while the server was off are not made up for.
func (r *automationRow) nextTime(t AutomationTrigger, day, zone string, now time.Time) error {
	clock := firstNonEmpty(t.Time, "09:00")
	at, err := clockIn(day, clock, location(zone))
	if err != nil {
		return err
	}
	if !at.After(now) {
		past := dayIn(now, zone)
		if later, err := clockIn(past, clock, location(zone)); err != nil {
			return err
		} else if later.After(now) {
			past = now.In(location(zone)).AddDate(0, 0, -1).Format(time.DateOnly)
		}
		var short int
		if day, short, err = recurrence.Next(t.Every, day, r.RecurrenceDay, past); err != nil {
			return invalid("every has no next day")
		}
		r.RecurrenceDay = short
		if at, err = clockIn(day, clock, location(zone)); err != nil {
			return err
		}
	}
	r.NextRunAt, r.NextRunDate = new(at.UnixMilli()), &day
	return nil
}

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// rulePull carries pull request context for a pull.opened run.
// Title, Branch, Base, and Text are scrubbed untrusted data from GitHub.
type rulePull struct {
	Repo           string   `json:"repo"`
	Number         int64    `json:"number"`
	Title          string   `json:"title"`
	URL            string   `json:"url"`
	Author         string   `json:"author"`
	Bot            bool     `json:"bot,omitempty"`
	Branch         string   `json:"branch"`
	Base           string   `json:"base"`
	Text           string   `json:"text,omitempty"`
	TextMissing    bool     `json:"text_missing,omitempty"`
	WorkflowFiles  []string `json:"workflow_files,omitempty"`
	WorkflowMore   int      `json:"workflow_more,omitempty"`
	FilesTruncated bool     `json:"files_truncated,omitempty"`
	Fork           bool     `json:"-"`
	Outside        bool     `json:"-"`
}

// ruleSignal is something that can start rules of a project.
type ruleSignal struct {
	On        string
	ProjectID string
	IssueID   string
	Field     string
	Old, New  string
	EventID   string
	At        int64
	by        Actor
	// made is a release that was just made. Most are not released then.
	made string
	// pull is set for pull.opened.
	pull *rulePull
	// confined is set when a job on text from outside made the change somewhere else than
	// on its own issue.
	confined bool
}

// ruleCause is what a run remembers of its signal.
type ruleCause struct {
	On      string `json:"on"`
	Field   string `json:"field,omitempty"`
	Old     string `json:"old,omitempty"`
	New     string `json:"new,omitempty"`
	EventID string `json:"event_id,omitempty"`
	ActorID string `json:"actor_id,omitempty"`
	// More counts the issues that a schedule found beyond those it handles at once.
	More int       `json:"more,omitempty"`
	Pull *rulePull `json:"pull,omitempty"`
	// Confined keeps that the run, and the agents it starts, reach no further than the job
	// that caused it.
	Confined bool `json:"confined,omitempty"`
}

func (g ruleSignal) cause() ruleCause {
	return ruleCause{On: g.On, Field: g.Field, Old: cutRunes(g.Old, 300), New: cutRunes(g.New, 300), EventID: g.EventID, ActorID: g.by.UserID, Pull: g.pull, Confined: g.confined}
}

// ruleSignal translates an entry of the history. Most give none.
func (e Event) ruleSignal(by Actor) (g ruleSignal, ok bool) {
	if e.ProjectID == nil || e.Via == "import" {
		return g, false
	}
	g = ruleSignal{ProjectID: *e.ProjectID, IssueID: deref(e.IssueID), Field: e.Field, Old: deref(e.OldValue), New: deref(e.NewValue), EventID: e.ID, At: e.CreatedAt, by: by}
	// A rule that follows a confined rule stays confined, also on the same issue.
	g.confined = by.ledOutside || by.outsideConfined() && (by.rule != nil || by.JobIssueID != g.IssueID)
	if e.BySystem {
		// What led to it stays known, or a rule could start itself through what Kura adds.
		g.by = systemActor
		g.by.rule, g.by.led = by.rule, by.leader()
	}
	switch {
	case e.Kind == "release.updated" && e.Field == "state" && deref(e.NewValue) == "released":
		g.On = onReleaseReleased
	case e.Kind == "release.created":
		g.On, g.made = onReleaseReleased, e.Ref
	case e.IssueID == nil:
	case oneOf(e.Kind, onIssueCreated, onIssueResolved, onIssueReopened, onCommentCreated):
		g.On = e.Kind
	case e.Kind == "issue.updated" && e.Field != recurrenceDay && e.Field != "":
		g.On = onIssueChanged
	case e.Kind == "issue.pull_merged":
		g.On = onPullMerged
	}
	return g, g.On != ""
}

// matchesPull reports whether a repository pull request matches a pull.opened trigger.
// Forks and outside pull requests never match. An author ending in [bot] matches only a
// GitHub Bot account with that login; any other author matches only a non-Bot account.
func (t AutomationTrigger) matchesPull(c Change) bool {
	if c.Number == nil || c.Fork || c.Outside {
		return false
	}
	want := strings.TrimSpace(t.Author)
	if want == "" {
		return true
	}
	low := strings.ToLower(want)
	if name, isBot := strings.CutSuffix(low, "[bot]"); isBot {
		return c.Bot && strings.EqualFold(c.Author, name)
	}
	return !c.Bot && strings.EqualFold(c.Author, low)
}

// starts reports whether a signal is what the trigger waits for.
func (t AutomationTrigger) starts(g ruleSignal) bool {
	if t.On != g.On {
		return false
	}
	if t.By != "" && (g.by.UserID == "" || t.By == "agents" != (g.by.Kind == "agent")) {
		return false
	}
	if t.On == onPullOpened {
		return g.pull != nil && t.matchesPull(Change{
			Number:  &g.pull.Number,
			Author:  g.pull.Author,
			Bot:     g.pull.Bot,
			Fork:    g.pull.Fork,
			Outside: g.pull.Outside,
		})
	}
	if t.On != onIssueChanged {
		return true
	}
	if t.Field != "" && t.Field != g.Field {
		return false
	}
	gone, came := valuesOf(g)
	return hasOne(t.From, gone) && hasOne(t.To, came)
}

// valuesOf returns what a change took away and what it brought. Labels, releases and
// multi-select custom fields are sets, so those that stay count for neither.
func valuesOf(g ruleSignal) (gone, came []string) {
	if strings.HasPrefix(g.Field, "field:") {
		if oldList, okOld := customList(g.Old); okOld {
			if newList, okNew := customList(g.New); okNew {
				return diffSet(oldList, newList)
			}
		}
		return customValue(g.Old), customValue(g.New)
	}
	if !oneOf(g.Field, "label_ids", "release_ids") {
		value := func(v string) []string {
			if v == "" || v == "null" || g.Field == "priority" && v == "none" {
				return []string{"none"}
			}
			return []string{v, strings.Trim(v, `"`)}
		}
		return value(g.Old), value(g.New)
	}
	set := func(v string) []string {
		return slices.DeleteFunc(strings.Split(v, ","), func(id string) bool { return id == "" })
	}
	return diffSet(set(g.Old), set(g.New))
}

func customList(v string) ([]string, bool) {
	if v == "" || v == "null" {
		return nil, true
	}
	if !strings.HasPrefix(v, "[") {
		return nil, false
	}
	var list []string
	if err := json.Unmarshal([]byte(v), &list); err != nil {
		return nil, false
	}
	return list, true
}

func customValue(v string) []string {
	if v == "" || v == "null" {
		return []string{"none"}
	}
	var s string
	if json.Unmarshal([]byte(v), &s) == nil {
		if s == "" {
			return []string{"none"}
		}
		return []string{s}
	}
	return []string{v}
}

func diffSet(old, now []string) (gone, came []string) {
	without := func(all, other []string) []string {
		return slices.DeleteFunc(slices.Clone(all), func(id string) bool { return slices.Contains(other, id) })
	}
	gone, came = without(old, now), without(now, old)
	if len(old) == 0 {
		gone = append(gone, "none")
	}
	if len(now) == 0 {
		came = append(came, "none")
	}
	return gone, came
}

func hasOne(wanted, have []string) bool {
	return len(wanted) == 0 || slices.ContainsFunc(wanted, func(v string) bool { return slices.Contains(have, v) })
}

// settle does at the end of a transaction what follows from all of it: webhooks and jobs
// of agents, and runs of rules.
func (s *Service) settle(ctx context.Context, q *store.Q) func(all []any) error {
	return func(all []any) error {
		var notices []*notice
		var signals []ruleSignal
		for _, one := range all {
			switch v := one.(type) {
			case *notice:
				notices = append(notices, v)
			case ruleSignal:
				signals = append(signals, v)
			}
		}
		if len(notices) > 0 {
			if err := s.queueWebhooks(ctx, q, merge(notices)); err != nil {
				return err
			}
		}
		return s.matchRules(ctx, q, signals)
	}
}

// matchRules queues a run for each rule that waits for one of the signals. Only the
// trigger is compared here, because a write should not wait for more. The condition is
// asked when the run begins.
func (s *Service) matchRules(ctx context.Context, q *store.Q, signals []ruleSignal) error {
	rules := map[string][]automationRow{}
	depths := map[string]int{}
	queued := map[[2]string]bool{}
	for _, g := range signals {
		here, ok := rules[g.ProjectID]
		if !ok {
			if err := q.Select(ctx, &here, `SELECT * FROM automation_rules WHERE project_id = ? AND enabled ORDER BY id`, g.ProjectID); err != nil {
				return err
			}
			rules[g.ProjectID] = here
		}
		for _, r := range here {
			if queued[[2]string{r.ID, g.IssueID}] || g.by.rule != nil && !r.AfterRules || !r.trigger().starts(g) {
				continue
			}
			if g.made != "" {
				var released bool
				if err := q.Get(ctx, &released, `SELECT EXISTS (SELECT 1 FROM releases WHERE id = ? AND state = 'released')`, g.made); err != nil {
					return err
				} else if !released {
					continue
				}
			}
			queued[[2]string{r.ID, g.IssueID}] = true
			jobID := g.by.leader()
			depth, ok := depths[jobID]
			if g.by.rule != nil {
				depth = g.by.rule.Depth
			} else if !ok {
				var err error
				if depth, err = jobDepth(ctx, q, jobID, s.clock()); err != nil {
					return err
				}
				depths[jobID] = depth
			}
			if err := s.queueRun(ctx, q, r, g.IssueID, g.cause(), depth+1, s.clock()); err != nil {
				return err
			}
		}
	}
	return nil
}

// jobDepth is how many rules led to the job of an agent, 0 when none did. It holds for a
// day: an agent that goes on with an issue later does so for another reason.
func jobDepth(ctx context.Context, q *store.Q, jobID string, now time.Time) (depth int, err error) {
	if jobID == "" {
		return 0, nil
	}
	err = q.Get(ctx, &depth, `SELECT COALESCE(MAX(b.depth), 0) FROM automation_starts b JOIN agent_jobs j ON j.issue_id = b.issue_id
		WHERE j.id = ? AND b.started_at >= ?`, jobID, now.Add(-24*time.Hour).UnixMilli())
	return depth, err
}

// queueRun adds a run that begins at the given time, unless one for the same issue waits already: that one will see the
// newest state too.
func (s *Service) queueRun(ctx context.Context, q *store.Q, r automationRow, issueID string, cause ruleCause, depth int, at time.Time) error {
	if q.Dialect == store.Postgres {
		// Somebody can delete the rule after it was read. Their change goes on then, and the one
		// that would have started the rule must not fail because of it.
		var there int
		if err := q.Get(ctx, &there, `SELECT 1 FROM automation_rules WHERE id = ? FOR KEY SHARE`, r.ID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
	}
	now := s.clock().UnixMilli()
	state, reason, finished := "queued", "", (*int64)(nil)
	if depth > maxRuleDepth {
		state, reason, finished = "skipped", fmt.Sprintf("Automations and the agents they start followed each other %d times. The chain ends here", maxRuleDepth), &now
	} else if issueID != "" {
		var waits bool
		if err := q.Get(ctx, &waits, `SELECT EXISTS (SELECT 1 FROM automation_runs WHERE rule_id = ? AND issue_id = ? AND state = 'queued')`, r.ID, issueID); err != nil || waits {
			return err
		}
	}
	q.AfterCommit(s.wakeRules)
	return q.Insert(ctx, "automation_runs", "id, rule_id, project_id, issue_id, cause, depth, state, run_at, reason, created_at, finished_at",
		store.NewID(), r.ID, r.ProjectID, optional(issueID), toJSON(cause), depth, state, at.UnixMilli(), reason, now, finished)
}

func (s *Service) wakeRules() {
	select {
	case s.WakeRules <- struct{}{}:
	default:
	}
}

// signalPull starts rules when a known pull request was merged or its checks became red.
// The first look at a repository tells how things are, which is no news.
func (s *Service) signalPull(ctx context.Context, q *store.Q, was, now Change) error {
	failed := func(c Change) bool { return deref(c.BuildState) == "failed" }
	var on []string
	if now.State == "merged" && was.State != "merged" {
		on = append(on, onPullMerged)
	}
	if failed(now) && (!failed(was) || deref(was.Head) != deref(now.Head)) && !oneOf(now.State, "merged", "closed") {
		on = append(on, onPullFailed)
	}
	if len(on) == 0 {
		return nil
	}
	var issues []struct {
		ID        string `db:"id"`
		ProjectID string `db:"project_id"`
	}
	if err := q.Select(ctx, &issues, `SELECT DISTINCT i.id, i.project_id FROM issue_urls u JOIN issues i ON i.id = u.issue_id
		WHERE u.change_id = ? AND i.deleted_at IS NULL ORDER BY i.id`, now.ID); err != nil {
		return err
	}
	for _, is := range issues {
		for _, kind := range on {
			g := ruleSignal{On: kind, ProjectID: is.ProjectID, IssueID: is.ID, New: now.URL, At: s.clock().UnixMilli(), by: systemActor}
			if err := q.Collect(g, s.settle(ctx, q)); err != nil {
				return err
			}
		}
	}
	return nil
}

// matchingPullOpenedProjects returns the connected projects whose enabled pull.opened rules
// match c (and for which c was opened after the repository was connected). Pull requests
// tracked in agent_pulls (opened for Kura agent jobs) are skipped.
func (s *Service) matchingPullOpenedProjects(ctx context.Context, v *gitVisit, c Change) ([]string, error) {
	if c.Number == nil || c.Fork || c.Outside {
		return nil, nil
	}
	var fromAgent bool
	if err := s.DB.Q().Get(ctx, &fromAgent, `SELECT EXISTS (SELECT 1 FROM agent_pulls WHERE repo_id = ? AND pr_number = ?)`, v.repo.ID, *c.Number); err != nil || fromAgent {
		return nil, err
	}
	var candidateIDs []string
	for _, pr := range v.projects {
		if c.CreatedAt >= pr.EnabledAt {
			candidateIDs = append(candidateIDs, pr.ProjectID)
		}
	}
	if len(candidateIDs) == 0 {
		return nil, nil
	}
	var rules []automationRow
	if err := s.DB.Q().SelectIn(ctx, &rules, `SELECT * FROM automation_rules WHERE project_id IN (?) AND enabled AND trigger_on = ? ORDER BY id`, candidateIDs, onPullOpened); err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range rules {
		if !seen[r.ProjectID] && r.trigger().matchesPull(c) {
			seen[r.ProjectID] = true
			out = append(out, r.ProjectID)
		}
	}
	return out, nil
}

// signalPullOpened queues pull.opened rules when a same-repository pull request is seen with
// its changed files for the first time. Forks, outside pull requests, and Kura agent pull
// requests are skipped.
func (s *Service) signalPullOpened(ctx context.Context, q *store.Q, v *gitVisit, c Change, p *rulePull) error {
	if p == nil || c.Number == nil || c.Fork || c.Outside || p.Fork || p.Outside {
		return nil
	}
	var fromAgent bool
	if err := q.Get(ctx, &fromAgent, `SELECT EXISTS (SELECT 1 FROM agent_pulls WHERE repo_id = ? AND pr_number = ?)`, v.repo.ID, *c.Number); err != nil || fromAgent {
		return err
	}
	now := s.clock().UnixMilli()
	for _, pr := range v.projects {
		if c.CreatedAt < pr.EnabledAt {
			continue
		}
		g := ruleSignal{On: onPullOpened, ProjectID: pr.ProjectID, New: p.URL, At: now, by: systemActor, pull: p}
		if err := q.Collect(g, s.settle(ctx, q)); err != nil {
			return err
		}
	}
	return nil
}

// QueueDueRules queues the runs of rules that follow the clock.
func (s *Service) QueueDueRules(ctx context.Context) error {
	var due []string
	if err := s.DB.Q().Select(ctx, &due, `SELECT id FROM automation_rules WHERE enabled AND next_run_at IS NOT NULL AND next_run_at <= ? ORDER BY next_run_at, id LIMIT 200`,
		s.clock().UnixMilli()); err != nil {
		return err
	}
	var failed []error // One that fails holds back no other.
	for _, id := range due {
		if err := s.DB.Tx(ctx, func(q *store.Q) error { return s.queueDueRule(ctx, q, id) }); err != nil {
			failed = append(failed, fmt.Errorf("automation %s: %w", id, err))
		}
	}
	return errors.Join(failed...)
}

// lockRule locks the project of a rule and then the rule, in the order of everybody who
// changes or deletes one, and reads it. Without it ok is false.
func lockRule(ctx context.Context, q *store.Q, id string) (r automationRow, ok bool, err error) {
	var at struct {
		ProjectID   string `db:"project_id"`
		WorkspaceID string `db:"workspace_id"`
	}
	err = q.Get(ctx, &at, `SELECT p.id AS project_id, p.workspace_id FROM automation_rules r JOIN projects p ON p.id = r.project_id WHERE r.id = ?`, id)
	if store.NotFound(err) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if err := lockWork(ctx, q, at.WorkspaceID, at.ProjectID); err != nil {
		return r, false, err
	}
	if err := q.Lock(ctx, "automation_rules", id); err != nil {
		return r, false, err
	}
	err = q.Get(ctx, &r, `SELECT * FROM automation_rules WHERE id = ?`, id)
	if store.NotFound(err) {
		return r, false, nil
	}
	return r, err == nil, err
}

func (s *Service) queueDueRule(ctx context.Context, q *store.Q, id string) error {
	r, ok, err := lockRule(ctx, q, id)
	if err != nil || !ok {
		return err
	}
	now := s.clock()
	if !r.Enabled || r.NextRunAt == nil || *r.NextRunAt > now.UnixMilli() {
		return nil
	}
	a, acc, stop, err := s.ruleActor(ctx, q, r, &ruleRun{RuleID: r.ID, Name: r.Name})
	if err != nil {
		return err
	}
	if stop.off {
		return s.stopRule(ctx, q, r, stop.reason)
	}
	zone, err := zoneOf(ctx, q, a)
	if err != nil {
		return err
	}
	t, today := r.trigger(), dayIn(now, zone)
	if r.TriggerOn == onIssueOverdue {
		t.Every, t.Time = "1d", ruleOverdueTime
	}
	if err := r.nextTime(t, deref(r.NextRunDate), zone, now); err != nil {
		return s.stopRule(ctx, q, r, "Its schedule has no next day")
	}
	scanFrom := r.ScanFrom
	if scanFrom != nil && stop.reason == "" {
		scanFrom = &today // Otherwise the days of a pause are looked at after it.
	}
	if err := q.Exec(ctx, `UPDATE automation_rules SET next_run_at = ?, next_run_date = ?, recurrence_day = ?, scan_from = ? WHERE id = ?`,
		r.NextRunAt, r.NextRunDate, r.RecurrenceDay, scanFrom, r.ID); err != nil {
		return err
	}
	if stop.reason != "" {
		return nil // An archived project or a paused agent: the next time may be better.
	}
	cause := ruleCause{On: r.TriggerOn}
	condition := r.condition()
	if r.TriggerOn == onSchedule && len(condition) == 0 {
		return s.queueRun(ctx, q, r, "", cause, 1, now)
	}
	f, err := ParseIssueFilter(condition).where(ctx, q, a, []string{acc.Project.ID})
	if err != nil {
		return s.stopRule(ctx, q, r, "Its condition does not work any more: "+err.Error())
	}
	if r.TriggerOn == onIssueOverdue {
		f.add("i.resolved_at IS NULL AND i.due_date >= ? AND i.due_date < ?", deref(r.ScanFrom), today)
	}
	var total int
	from := ` FROM issues i JOIN projects p ON p.id = i.project_id WHERE ` + f.String()
	if err := q.Get(ctx, &total, `SELECT COUNT(*)`+from, f.args...); err != nil {
		return err
	}
	// A schedule finds what is left the next time. An issue becomes overdue once, so all of
	// them are taken, and those beyond the limit wait for a later hour.
	most := r.MaxPerHour
	if r.TriggerOn == onIssueOverdue {
		most = total
	}
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT i.id`+from+` ORDER BY i.rank, i.id LIMIT ?`, append(slices.Clone(f.args), most)...); err != nil {
		return err
	}
	cause.More = total - len(ids)
	for i, issueID := range ids {
		if err := s.queueRun(ctx, q, r, issueID, cause, 1, now.Add(time.Duration(i/r.MaxPerHour)*time.Hour)); err != nil {
			return err
		}
	}
	return nil
}

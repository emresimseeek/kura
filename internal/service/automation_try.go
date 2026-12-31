package service

import (
	"context"
	"slices"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	ruleTrialDays   = 7
	ruleTrialEvents = 5000
	ruleTrialShown  = 20
)

// AutomationTrial tells what a rule would have done in the last days.
type AutomationTrial struct {
	Days int `json:"days"`
	// Matched counts what the trigger waits for, and Runs those whose issue matches the condition too.
	Matched int                   `json:"matched" doc:"How often the trigger came up"`
	Runs    int                   `json:"runs" doc:"How often the rule would have run. The condition is judged by how the issues are today"`
	Issues  []AutomationTrialItem `json:"issues" doc:"The newest 20 of those"`
	Partly  bool                  `json:"partly" doc:"There was more history than a trial reads"`
	Note    string                `json:"note,omitempty"`
}

type AutomationTrialItem struct {
	IssueID string `json:"issue_id"`
	Key     string `json:"key"`
	Title   string `json:"title"`
	At      int64  `json:"at"`
}

// TryAutomation checks a rule as if it were saved and compares it with the history of the
// last days. ruleID is empty for a new one. Nothing is changed and nobody hears of it.
func (s *Service) TryAutomation(ctx context.Context, a Actor, projectID, ruleID string, in AutomationInput) (AutomationTrial, error) {
	out := AutomationTrial{Days: ruleTrialDays, Issues: []AutomationTrialItem{}}
	q := s.DB.Q()
	acc, err := s.ruleProject(ctx, q, a, projectID, canWrite)
	if err != nil {
		return out, err
	}
	r := automationRow{ProjectID: projectID, ConditionRaw: "{}", MaxPerHour: ruleRunsPerHour}
	var stored automationRow
	if ruleID != "" {
		if stored, err = loadRule(ctx, q, projectID, ruleID); err != nil {
			return out, err
		}
		r = stored
	} else if in.Trigger == nil || in.Actions == nil {
		return out, invalid("A trial needs the ID of an automation, or trigger and actions")
	}
	scopes, err := s.readRule(ctx, q, a, acc.Project, &r, in)
	if err != nil {
		return out, err
	}
	if err := s.checkRule(ctx, q, a, acc, &r, scopes); err != nil {
		return out, err
	}
	if ruleID != "" && r.actsLike(stored) {
		// As it stands it acts for somebody else, who is "me" in its condition.
		if owner, _, stop, err := s.ruleActor(ctx, q, r, &ruleRun{}); err != nil {
			return out, err
		} else if stop.reason == "" {
			a = owner
		}
	}
	hits, err := s.pastSignals(ctx, q, a, r, &out)
	if err != nil {
		return out, err
	}
	out.Matched = len(hits)
	var ids []string
	for _, h := range hits {
		if h.IssueID == "" {
			out.Runs++
		} else if !slices.Contains(ids, h.IssueID) {
			ids = append(ids, h.IssueID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	match := map[string]bool{}
	for part := range slices.Chunk(ids, 500) {
		found, err := s.ruleMatches(ctx, q, a, projectID, r.condition(), part)
		if err != nil {
			return out, err
		}
		for _, id := range found {
			match[id] = true
		}
	}
	for _, h := range hits {
		if !match[h.IssueID] {
			continue
		}
		if out.Runs++; len(out.Issues) >= ruleTrialShown {
			continue
		}
		is, err := loadIssue(ctx, q, h.IssueID)
		if err != nil {
			return out, err
		}
		out.Issues = append(out.Issues, AutomationTrialItem{is.ID, is.Key, is.Title, h.At})
	}
	return out, nil
}

// pastSignals finds what the trigger of a rule would have waited for, newest first.
func (s *Service) pastSignals(ctx context.Context, q *store.Q, a Actor, r automationRow, out *AutomationTrial) ([]ruleSignal, error) {
	now := s.clock()
	since := now.Add(-ruleTrialDays * 24 * time.Hour).UnixMilli()
	t := r.trigger()
	kind := t.On
	switch t.On {
	case onSchedule:
		out.Note = "This is what the schedule would find now"
		if len(r.condition()) == 0 {
			return []ruleSignal{{On: t.On, At: now.UnixMilli()}}, nil
		}
		return s.foundNow(ctx, q, a, r, now.UnixMilli(), "", nil)
	case onIssueOverdue:
		zone, err := zoneOf(ctx, q, a)
		if err != nil {
			return nil, err
		}
		out.Note = "These became overdue in the last days and are open now"
		return s.foundNow(ctx, q, a, r, now.UnixMilli(), "i.resolved_at IS NULL AND i.due_date >= ? AND i.due_date < ?",
			[]any{now.In(location(zone)).AddDate(0, 0, -ruleTrialDays).Format(time.DateOnly), dayIn(now, zone)})
	case onPullFailed:
		out.Note = "The history does not keep when checks of a pull request became red, so this cannot be counted. The automation itself is fine"
		return nil, nil
	case onPullMerged:
		var rows []struct {
			ID string `db:"id"`
			At int64  `db:"merged_at"`
		}
		err := q.Select(ctx, &rows, `SELECT DISTINCT i.id, c.merged_at FROM git_changes c JOIN issue_urls u ON u.change_id = c.id JOIN issues i ON i.id = u.issue_id
			WHERE i.project_id = ? AND i.deleted_at IS NULL AND c.number IS NOT NULL AND c.state = 'merged' AND c.merged_at >= ? ORDER BY c.merged_at DESC, i.id LIMIT ?`, r.ProjectID, since, ruleTrialEvents)
		hits := make([]ruleSignal, len(rows))
		for i, row := range rows {
			hits[i] = ruleSignal{On: t.On, IssueID: row.ID, At: row.At}
		}
		return hits, err
	case onPullOpened:
		out.Note = "Pull requests opened in connected repositories in the last days. Descriptions and workflow files are checked when a pull request arrives"
		var rows []Change
		err := q.Select(ctx, &rows, `SELECT c.* FROM git_changes c JOIN project_repos pr ON pr.repo_id = c.repo_id AND pr.enabled
			WHERE pr.project_id = ? AND c.number IS NOT NULL AND c.created_at >= ? AND c.created_at >= pr.enabled_at
				AND NOT EXISTS (SELECT 1 FROM agent_pulls ap WHERE ap.repo_id = c.repo_id AND ap.pr_number = c.number)
			ORDER BY c.created_at DESC, c.id LIMIT ?`, r.ProjectID, since, ruleTrialEvents+1)
		if err != nil {
			return nil, err
		}
		if len(rows) > ruleTrialEvents {
			rows, out.Partly = rows[:ruleTrialEvents], true
		}
		var hits []ruleSignal
		for _, c := range rows {
			if t.matchesPull(c) {
				hits = append(hits, ruleSignal{On: t.On, At: c.CreatedAt, pull: &rulePull{Number: *c.Number, Author: c.Author, Bot: c.Bot, Fork: c.Fork, Outside: c.Outside}})
			}
		}
		return hits, nil
	case onIssueChanged:
		kind = "issue.updated"
	case onReleaseReleased:
		// Not from the history, which does not say that one was made as released.
		var rows []int64
		err := q.Select(ctx, &rows, `SELECT released_at FROM releases WHERE project_id = ? AND state = 'released' AND released_at >= ? ORDER BY released_at DESC LIMIT ?`,
			r.ProjectID, since, ruleTrialEvents)
		hits := make([]ruleSignal, len(rows))
		for i, at := range rows {
			hits[i] = ruleSignal{On: t.On, At: at}
		}
		return hits, err
	}
	var f filter
	f.add("e.project_id = ? AND e.created_at >= ? AND e.kind = ?", r.ProjectID, since, kind)
	if t.Field != "" {
		f.add("e.field = ?", t.Field)
	}
	if !r.AfterRules {
		f.add("NOT EXISTS (SELECT 1 FROM automation_events ae WHERE ae.event_id = e.id)")
	}
	var rows []struct {
		Event
		ActorKind string `db:"actor_kind"`
	}
	if err := q.Select(ctx, &rows, `SELECT e.*, COALESCE(u.kind, '') AS actor_kind FROM events e LEFT JOIN users u ON u.id = e.actor_id
		WHERE `+f.String()+` ORDER BY e.id DESC LIMIT ?`, append(f.args, ruleTrialEvents+1)...); err != nil {
		return nil, err
	}
	if len(rows) > ruleTrialEvents {
		rows, out.Partly = rows[:ruleTrialEvents], true
	}
	var hits []ruleSignal
	for _, row := range rows {
		g, ok := row.Event.ruleSignal(Actor{UserID: deref(row.ActorID), Kind: row.ActorKind})
		if ok && t.starts(g) {
			hits = append(hits, g)
		}
	}
	return hits, nil
}

func (s *Service) foundNow(ctx context.Context, q *store.Q, a Actor, r automationRow, at int64, more string, args []any) ([]ruleSignal, error) {
	f, err := ParseIssueFilter(r.condition()).where(ctx, q, a, []string{r.ProjectID})
	if err != nil {
		return nil, err
	}
	if more != "" {
		f.add(more, args...)
	}
	var ids []string
	err = q.Select(ctx, &ids, `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id WHERE `+f.String()+` ORDER BY i.rank, i.id LIMIT ?`, append(f.args, ruleTrialEvents)...)
	hits := make([]ruleSignal, len(ids))
	for i, id := range ids {
		hits[i] = ruleSignal{On: r.TriggerOn, IssueID: id, At: at}
	}
	return hits, err
}

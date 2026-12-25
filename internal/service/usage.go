package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// What the runs of agents used, as their programs counted it. No model is asked for
// these numbers, and nothing in Kura is decided by them. A run without numbers is one of
// which nothing is known, never one that used nothing.
// docs/api.md, "Tokens of runs", has the rules.

const (
	usageDays        = 30
	maxUsageRuns     = 50
	maxUsageModels   = 20
	maxUsageSessions = 200
	maxModelName     = 80
	maxTokens        = 10_000_000_000
)

// Tokens are the four numbers that every program can be brought to.
type Tokens struct {
	Input      int64 `db:"input" json:"input" doc:"New input, without what came from the cache or went into it"`
	CacheWrite int64 `db:"cache_write" json:"cache_write"`
	CacheRead  int64 `db:"cache_read" json:"cache_read"`
	Output     int64 `db:"output" json:"output" doc:"With what the model thought"`
}

func (t *Tokens) add(o Tokens) {
	t.Input += o.Input
	t.CacheWrite += o.CacheWrite
	t.CacheRead += o.CacheRead
	t.Output += o.Output
}

// total is the number that stands for all four. What was read from the cache is often ten
// times as much as the rest and would hide it.
func (t Tokens) total() int64 { return t.Input + t.CacheWrite + t.Output }

// sumTokens adds up rows u of run_usage. PostgreSQL would make a number of any size of it.
const sumTokens = `CAST(SUM(u.input) AS BIGINT) AS input, CAST(SUM(u.cache_write) AS BIGINT) AS cache_write,
	CAST(SUM(u.cache_read) AS BIGINT) AS cache_read, CAST(SUM(u.output) AS BIGINT) AS output`

type UsageLine struct {
	Model  string `db:"model" json:"model"`
	Helper bool   `db:"helper" json:"helper" doc:"Used by helpers that the agent started"`
	Tokens
}

// RunUsage is what one run used, all of its sessions together.
type RunUsage struct {
	Total int64 `json:"tokens" doc:"All but what was read from the cache"`
	Tokens
	Lines  []UsageLine `json:"lines"`
	Shared int         `json:"shared" doc:"On how many issues its sessions worked. With more than one, the tokens are split by which one that was at the time"`
}

// UsageInput is the report of a program about one of its sessions. Every line has the
// sum so far, so a report that comes twice or late changes nothing.
type UsageInput struct {
	Session string     `json:"session" doc:"SHA-256 of the program and its session, in hex"`
	Runs    []RunLines `json:"runs"`
}

type RunLines struct {
	ID    string      `json:"id"`
	Lines []UsageLine `json:"lines"`
}

type UsageSaved struct {
	Saved   int      `json:"saved" doc:"How many runs were saved"`
	Refused []string `json:"refused" doc:"Runs that are not of this key, not known, or ended more than 30 days ago"`
}

// UsageReport adds up the runs that began in the present week and the 11 before it.
type UsageReport struct {
	Runs     int         `json:"runs"`
	Reported int         `json:"reported" doc:"How many of them have numbers"`
	Weeks    []UsageWeek `json:"weeks"`
	// Each of these is a way to split the same sum, the most tokens first. A run whose model
	// nobody told is not in Models.
	Models   []UsageShare `json:"models"`
	Agents   []UsageShare `json:"agents"`
	Epics    []UsageShare `json:"epics,omitempty" doc:"Only for a project"`
	Projects []UsageShare `json:"projects,omitempty" doc:"Only for a workspace"`
}

type UsageWeek struct {
	Start string `json:"start" doc:"Its first day, YYYY-MM-DD"`
	Runs  int    `json:"runs"`
	// Reported is there because without it nothing known would look like nothing used.
	Reported int `json:"reported"`
	Tokens
}

type UsageShare struct {
	ID   *string `json:"id" doc:"Null for a model, for issues without an epic, and for agents that are gone"`
	Name string  `json:"name"`
	Runs int     `json:"runs"`
	// Reported is the number of runs that the tokens are from.
	Reported int `json:"reported"`
	Tokens
}

// Reports of programs

var sessionHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// clean checks a report and brings its lines into an order. Those without tokens are left
// out, because they say nothing.
func (in UsageInput) clean() ([]RunLines, error) {
	if !sessionHash.MatchString(in.Session) {
		return nil, invalid("The session must be a SHA-256 in hex")
	}
	if len(in.Runs) > maxUsageRuns {
		return nil, invalid(fmt.Sprintf("Report at most %d runs at once", maxUsageRuns))
	}
	seen := map[string]bool{}
	out := make([]RunLines, 0, len(in.Runs))
	for _, run := range in.Runs {
		if seen[run.ID] {
			return nil, invalid("Report each run once")
		}
		seen[run.ID] = true
		models, lines := map[string]bool{}, []UsageLine{}
		for _, l := range run.Lines {
			model, err := line("The name of the model", l.Model, 1, maxModelName)
			if err != nil {
				return nil, err
			}
			for _, n := range []int64{l.Input, l.CacheWrite, l.CacheRead, l.Output} {
				if n < 0 || n > maxTokens {
					return nil, invalid("A number of tokens must be between 0 and 10,000,000,000")
				}
			}
			l.Model, models[model] = model, true
			if l.Tokens != (Tokens{}) {
				lines = append(lines, l)
			}
		}
		if len(models) > maxUsageModels {
			return nil, invalid(fmt.Sprintf("A run can have at most %d models", maxUsageModels))
		}
		slices.SortFunc(lines, byModel)
		out = append(out, RunLines{run.ID, lines})
	}
	// Two reports at the same time write their rows in the same order, so neither waits for the other in a circle.
	slices.SortFunc(out, func(x, y RunLines) int { return strings.Compare(x.ID, y.ID) })
	return out, nil
}

// byModel has the lines of helpers behind the others.
func byModel(x, y UsageLine) int {
	helper := func(l UsageLine) int {
		if l.Helper {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(helper(x), helper(y)), strings.Compare(x.Model, y.Model))
}

// ownRun is a run that the key at hand may report on.
type ownRun struct {
	ID          string `db:"id"`
	IssueID     string `db:"issue_id"`
	ProjectID   string `db:"project_id"`
	WorkspaceID string `db:"workspace_id"`
	Deleted     bool   `db:"deleted"`
}

// SaveUsage keeps what a program counted for the runs of its key. That is no change of an
// issue, so a stopped agent may do it too: it says what was used, and works no further.
func (s *Service) SaveUsage(ctx context.Context, a Actor, in UsageInput) (UsageSaved, error) {
	out := UsageSaved{Refused: []string{}}
	switch {
	case a.UserID == "":
		return out, errSignIn
	case a.KeyID == "" || a.Kind != "agent":
		return out, fail(http.StatusForbidden, "forbidden", "Only the key of an agent can say what its runs used")
	case !a.allows(ScopeWrite):
		return out, errForbidden
	}
	runs, err := in.clean()
	if err != nil || len(runs) == 0 {
		return out, err
	}
	saved := map[string]bool{}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		ids := make([]string, len(runs))
		for i, run := range runs {
			ids[i] = run.ID
		}
		own, err := s.ownRuns(ctx, q, a, ids)
		if err != nil {
			return err
		}
		changed := map[string]ownRun{}
		for _, run := range runs {
			to, ok := own[run.ID]
			if !ok {
				continue
			}
			if ok, err = hasRoom(ctx, q, in.Session, run); err != nil {
				return err
			} else if !ok {
				continue
			}
			saved[run.ID] = true
			for _, l := range run.Lines {
				n, err := saveLine(ctx, q, run.ID, in.Session, l)
				if err != nil {
					return err
				}
				if n > 0 && !to.Deleted {
					changed[to.IssueID] = to
				}
			}
		}
		for _, id := range slices.Sorted(maps.Keys(changed)) {
			to := changed[id]
			if err := s.announce(ctx, q, a, issueEvent(Project{ID: to.ProjectID, WorkspaceID: to.WorkspaceID}, id, "issue.usage")); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return UsageSaved{Refused: []string{}}, err
	}
	for _, run := range in.Runs {
		if !saved[run.ID] {
			out.Refused = append(out.Refused, run.ID)
		}
	}
	out.Saved = len(saved)
	return out, nil
}

// ownRuns finds those of the runs that began with this key, in projects that it still
// reaches, and did not end too long ago.
func (s *Service) ownRuns(ctx context.Context, q *store.Q, a Actor, ids []string) (map[string]ownRun, error) {
	f := filter{args: []any{a.UserID}}
	f.in("r.id", ids)
	f.add("r.api_key_id = ?", a.KeyID)
	f.add("r.ended_at IS NULL OR r.ended_at >= ?", s.clock().AddDate(0, 0, -usageDays).UnixMilli())
	f.add(levelSQL + " > 0")
	var rows []ownRun
	if err := q.Select(ctx, &rows, `SELECT r.id, r.issue_id, p.id AS project_id, p.workspace_id, i.deleted_at IS NOT NULL AS deleted
		FROM agent_runs r JOIN issues i ON i.id = r.issue_id JOIN projects p ON p.id = i.project_id `+projectJoins+` WHERE `+f.String(), f.args...); err != nil {
		return nil, err
	}
	out := make(map[string]ownRun, len(rows))
	for _, r := range rows {
		if a.reaches(r.ProjectID) {
			out[r.ID] = r
		}
	}
	return out, nil
}

// hasRoom reports whether a run can take the lines of a session without more models or
// sessions than one can have.
func hasRoom(ctx context.Context, q *store.Q, session string, run RunLines) (bool, error) {
	var rows []struct {
		Session string `db:"session"`
		Model   string `db:"model"`
	}
	if err := q.Select(ctx, &rows, `SELECT DISTINCT session, model FROM run_usage WHERE run_id = ?`, run.ID); err != nil {
		return false, err
	}
	sessions, models := map[string]bool{session: true}, map[string]bool{}
	for _, r := range rows {
		sessions[r.Session], models[r.Model] = true, true
	}
	for _, l := range run.Lines {
		models[l.Model] = true
	}
	return len(sessions) <= maxUsageSessions && len(models) <= maxUsageModels, nil
}

// saveLine keeps the larger one of what is there and what comes, for each number, and says
// whether that changed anything. So it does not matter which report arrives first.
func saveLine(ctx context.Context, q *store.Q, runID, session string, l UsageLine) (int64, error) {
	larger := func(column string) string {
		return fmt.Sprintf("%[1]s = CASE WHEN excluded.%[1]s > run_usage.%[1]s THEN excluded.%[1]s ELSE run_usage.%[1]s END", column)
	}
	return q.ExecN(ctx, `INSERT INTO run_usage (run_id, session, model, helper, input, cache_write, cache_read, output, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id, session, model, helper) DO UPDATE SET `+larger("input")+`, `+larger("cache_write")+`, `+larger("cache_read")+`, `+larger("output")+`,
			updated_at = excluded.updated_at
		WHERE excluded.input > run_usage.input OR excluded.cache_write > run_usage.cache_write OR excluded.cache_read > run_usage.cache_read
			OR excluded.output > run_usage.output`,
		runID, session, l.Model, l.Helper, l.Input, l.CacheWrite, l.CacheRead, l.Output, store.Now())
}

// OwnRun is what an answer tells the program that works on an issue: under which run its
// tokens count from now on, or that the run has ended.
type OwnRun struct {
	ID    string `db:"id" json:"id"`
	Ended bool   `db:"ended" json:"ended"`
}

// OwnRuns finds the newest run of each issue, by the ID of the issue, where that is one of the caller, under its
// name and with its key. It does not check access.
func (s *Service) OwnRuns(ctx context.Context, a Actor, issueIDs []string) (map[string]OwnRun, error) {
	if a.KeyID == "" || a.Kind != "agent" || len(issueIDs) == 0 {
		return nil, nil
	}
	var f filter
	f.in("r.issue_id", issueIDs)
	f.add("r.api_key_id = ?", a.KeyID)
	f.add("r.agent_id = ?", a.UserID)
	f.add("NOT EXISTS (SELECT 1 FROM agent_runs later WHERE later.issue_id = r.issue_id AND later.id > r.id)")
	var rows []struct {
		IssueID string `db:"issue_id"`
		OwnRun
	}
	err := s.DB.Q().Select(ctx, &rows, `SELECT r.issue_id, r.id, r.ended_at IS NOT NULL AS ended FROM agent_runs r WHERE `+f.String(), f.args...)
	out := make(map[string]OwnRun, len(rows))
	for _, r := range rows {
		out[r.IssueID] = r.OwnRun
	}
	return out, err
}

// What is shown

// withUsage puts to each run what it used, where that is known.
func withUsage(ctx context.Context, q *store.Q, runs []AgentRun) error {
	if len(runs) == 0 {
		return nil
	}
	ids := make([]string, len(runs))
	for i, r := range runs {
		ids[i] = r.ID
	}
	var lines []struct {
		RunID string `db:"run_id"`
		UsageLine
	}
	if err := q.SelectIn(ctx, &lines, `SELECT u.run_id, u.model, u.helper, `+sumTokens+` FROM run_usage u WHERE u.run_id IN (?) GROUP BY u.run_id, u.model, u.helper`, ids); err != nil {
		return err
	}
	if len(lines) == 0 {
		return nil
	}
	var shared []struct {
		RunID  string `db:"run_id"`
		Issues int    `db:"issues"`
	}
	if err := q.SelectIn(ctx, &shared, `SELECT u.run_id, COUNT(DISTINCT r.issue_id) AS issues FROM run_usage u
		JOIN run_usage o ON o.session = u.session JOIN agent_runs r ON r.id = o.run_id WHERE u.run_id IN (?) GROUP BY u.run_id`, ids); err != nil {
		return err
	}
	known := map[string]*RunUsage{}
	for _, l := range lines {
		u := known[l.RunID]
		if u == nil {
			u = &RunUsage{Lines: []UsageLine{}, Shared: 1}
			known[l.RunID] = u
		}
		u.add(l.Tokens)
		u.Lines = append(u.Lines, l.UsageLine)
	}
	for _, x := range shared {
		if u := known[x.RunID]; u != nil {
			u.Shared = x.Issues
		}
	}
	for i, r := range runs {
		if u := known[r.ID]; u != nil {
			u.Total = u.total()
			// The agent before its helpers, and what used most first.
			slices.SortFunc(u.Lines, func(x, y UsageLine) int {
				if x.Helper != y.Helper {
					return byModel(x, y)
				}
				return cmp.Or(cmp.Compare(y.total(), x.total()), byModel(x, y))
			})
			runs[i].Usage = u
		}
	}
	return nil
}

// ProjectUsage reports what the runs in a project used. Agents are named, because the
// question is which of them is worth its tokens.
func (s *Service) ProjectUsage(ctx context.Context, a Actor, projectID string) (UsageReport, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return UsageReport{}, err
	}
	r, err := s.usage(ctx, q, a, []string{projectID})
	r.Projects = nil
	return r, err
}

// WorkspaceUsage reports on all projects of a workspace that the caller can read.
func (s *Service) WorkspaceUsage(ctx context.Context, a Actor, workspaceID string) (UsageReport, error) {
	q := s.DB.Q()
	if _, err := s.membership(ctx, q, a, workspaceID); err != nil {
		return UsageReport{}, err
	}
	projects, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return UsageReport{}, err
	}
	r, err := s.usage(ctx, q, a, projects)
	r.Epics = nil
	return r, err
}

func (s *Service) usage(ctx context.Context, q *store.Q, a Actor, projects []string) (UsageReport, error) {
	zone, first, err := calendarOf(ctx, q, a)
	if err != nil {
		return UsageReport{}, err
	}
	r := usageCount{flowReport: flowReport{zone: zone, weeks: lastWeeks(s.clock().In(zone), first)}}
	since, err := startOf(r.weeks[0], zone)
	if err != nil {
		return UsageReport{}, err
	}
	var f filter
	f.in("i.project_id", projects)
	f.add("r.started_at >= ?", since.UnixMilli())
	f.add("i.deleted_at IS NULL")
	// An epic is at most two levels above. One in the trash holds nothing.
	if err := q.Select(ctx, &r.runs, `SELECT r.id, r.started_at, r.agent_id, COALESCE(a.kind, '') AS agent_kind, COALESCE(a.name, '') AS agent,
			CASE WHEN a.kind = 'agent' THEN ow.name END AS owner_name, p.id AS project_id, p.name AS project,
			COALESCE(e0.id, e1.id, e2.id) AS epic_id, COALESCE(e0.title, e1.title, e2.title, '') AS epic
		FROM agent_runs r JOIN issues i ON i.id = r.issue_id JOIN projects p ON p.id = i.project_id LEFT JOIN users a ON a.id = r.agent_id
		LEFT JOIN users m ON m.id = a.program_of
		LEFT JOIN users ow ON a.kind = 'agent' AND ow.id = COALESCE(a.owner_id, m.owner_id)
		LEFT JOIN issues above ON above.id = i.parent_id
		LEFT JOIN issues e0 ON e0.id = i.id AND `+isEpic("e0")+`
		LEFT JOIN issues e1 ON e1.id = i.parent_id AND `+isEpic("e1")+`
		LEFT JOIN issues e2 ON e2.id = above.parent_id AND `+isEpic("e2")+`
		WHERE `+f.String()+` ORDER BY r.id`, f.args...); err != nil {
		return UsageReport{}, err
	}
	for i := range r.runs {
		r.runs[i].Agent = PersonName(r.runs[i].AgentKind, r.runs[i].Agent, r.runs[i].OwnerName)
	}
	if err := q.Select(ctx, &r.lines, `SELECT u.run_id, u.model, `+sumTokens+` FROM run_usage u
		WHERE u.run_id IN (SELECT r.id FROM agent_runs r JOIN issues i ON i.id = r.issue_id WHERE `+f.String()+`) GROUP BY u.run_id, u.model`, f.args...); err != nil {
		return UsageReport{}, err
	}
	return r.report(), nil
}

func isEpic(issue string) string {
	return issue + `.deleted_at IS NULL AND EXISTS (SELECT 1 FROM issue_types ty WHERE ty.id = ` + issue + `.type_id AND ty.level = 'epic')`
}

// lastWeeks are the first days of the weeks of a report, oldest first.
func lastWeeks(now time.Time, first time.Weekday) (weeks []string) {
	week := weekOf(now, first)
	for n := flowWeeks - 1; n >= 0; n-- {
		weeks = append(weeks, week.AddDate(0, 0, -7*n).Format(time.DateOnly))
	}
	return weeks
}

// usageCount is what a report is made of. It asks no database.
type usageCount struct {
	flowReport
	runs  []countedRun
	lines []countedLine
}

type countedRun struct {
	ID        string  `db:"id"`
	StartedAt int64   `db:"started_at"`
	AgentID   *string `db:"agent_id"`
	AgentKind string  `db:"agent_kind"`
	Agent     string  `db:"agent"`
	OwnerName *string `db:"owner_name"`
	ProjectID *string `db:"project_id"`
	Project   string  `db:"project"`
	EpicID    *string `db:"epic_id"`
	Epic      string  `db:"epic"`
}

// countedLine is what a run used of one model, helpers included.
type countedLine struct {
	RunID string `db:"run_id"`
	Model string `db:"model"`
	Tokens
}

func (r *usageCount) report() UsageReport {
	out := UsageReport{Runs: len(r.runs), Weeks: make([]UsageWeek, len(r.weeks))}
	for i, day := range r.weeks {
		out.Weeks[i].Start = day
	}
	lines := map[string][]countedLine{}
	for _, l := range r.lines {
		lines[l.RunID] = append(lines[l.RunID], l)
	}
	models, agents, epics, projects := shares{}, shares{}, shares{}, shares{}
	for _, run := range r.runs {
		var used *Tokens
		if own := lines[run.ID]; len(own) > 0 {
			used = &Tokens{}
			out.Reported++
			for _, l := range own {
				used.add(l.Tokens)
				models.count(nil, l.Model, &l.Tokens)
			}
		}
		agents.count(run.AgentID, run.Agent, used)
		epics.count(run.EpicID, run.Epic, used)
		projects.count(run.ProjectID, run.Project, used)
		if i := r.week(run.StartedAt); i >= 0 {
			week := &out.Weeks[i]
			if week.Runs++; used != nil {
				week.Reported++
				week.add(*used)
			}
		}
	}
	out.Models, out.Agents, out.Epics, out.Projects = models.sorted(), agents.sorted(), epics.sorted(), projects.sorted()
	return out
}

// shares are the parts of a sum, by their ID or else their name.
type shares map[string]*UsageShare

func (all shares) count(id *string, name string, used *Tokens) {
	key := "id " + deref(id)
	if id == nil {
		key = "name " + name
	}
	one := all[key]
	if one == nil {
		one = &UsageShare{ID: id, Name: name}
		all[key] = one
	}
	if one.Runs++; used != nil {
		one.Reported++
		one.add(*used)
	}
}

// sorted has the most tokens first, and those of which nothing is known at the end.
func (all shares) sorted() []UsageShare {
	out := make([]UsageShare, 0, len(all))
	for _, x := range all {
		out = append(out, *x)
	}
	slices.SortFunc(out, func(x, y UsageShare) int {
		return cmp.Or(cmp.Compare(min(y.Reported, 1), min(x.Reported, 1)), cmp.Compare(y.total(), x.total()), cmp.Compare(y.Runs, x.Runs),
			strings.Compare(x.Name, y.Name), strings.Compare(deref(x.ID), deref(y.ID)))
	})
	return out
}

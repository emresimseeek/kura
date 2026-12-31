package service

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// What the jobs of runners used, as the server recorded it in agent_job_usage.
// Runs of programs connected over MCP have no token counts here.
// docs/api.md, "Tokens of runs", has the rules.

const (
	maxUsageRuns   = 50
	maxUsageModels = 20
	maxModelName   = 80
	maxTokens      = 10_000_000_000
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

// sumTokens adds up rows u of agent_job_usage. PostgreSQL would make a number of any size of it.
const sumTokens = `CAST(SUM(u.input) AS BIGINT) AS input, CAST(SUM(u.cache_write) AS BIGINT) AS cache_write,
	CAST(SUM(u.cache_read) AS BIGINT) AS cache_read, CAST(SUM(u.output) AS BIGINT) AS output`

type UsageLine struct {
	Model  string `db:"model" json:"model"`
	Helper bool   `db:"helper" json:"helper" doc:"Used by helpers that the agent started"`
	Tokens
}

// RunUsage is what a runner job associated with a run used, across its attempts and helpers.
type RunUsage struct {
	Total int64 `json:"tokens" doc:"All but what was read from the cache"`
	Tokens
	Lines []UsageLine `json:"lines"`
}

// UsageInput is the deprecated body accepted by PUT /usage until 3.0.
type UsageInput struct {
	Session string     `json:"session" doc:"SHA-256 of the program and its session, in hex"`
	Runs    []RunLines `json:"runs"`
}

type RunLines struct {
	ID    string      `json:"id"`
	Lines []UsageLine `json:"lines"`
}

type UsageSaved struct {
	Saved   int      `json:"saved" doc:"Always 0; PUT /usage is deprecated and removed in 3.0"`
	Refused []string `json:"refused" doc:"Always empty; PUT /usage is deprecated and removed in 3.0"`
}

// UsageReport adds up runner jobs with usage recorded in the present week and the 11 before it.
type UsageReport struct {
	Runs  int         `json:"runs"`
	Weeks []UsageWeek `json:"weeks"`
	// Each of these is a way to split the same sum, the most tokens first.
	// Talks count to the project, agent, model and week, not to Epics.
	Models   []UsageShare `json:"models"`
	Agents   []UsageShare `json:"agents"`
	Epics    []UsageShare `json:"epics,omitempty" doc:"Only for a project"`
	Projects []UsageShare `json:"projects,omitempty" doc:"Only for a workspace"`
}

type UsageWeek struct {
	Start string `json:"start" doc:"Its first day, YYYY-MM-DD"`
	Runs  int    `json:"runs"`
	Tokens
}

type UsageShare struct {
	ID   *string `json:"id" doc:"Null for a model, for issues without an epic, and for agents that are gone"`
	Name string  `json:"name"`
	Runs int     `json:"runs"`
	Tokens
}

// Deprecated PUT /usage validation

var sessionHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// clean validates the legacy PUT /usage body without storing anything.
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

// SaveUsage is deprecated and will be removed in 3.0. It validates the agent key and
// legacy request body, stores nothing, and returns {saved: 0, refused: []}.
func (s *Service) SaveUsage(_ context.Context, a Actor, in UsageInput) (UsageSaved, error) {
	out := UsageSaved{Refused: []string{}}
	switch {
	case a.UserID == "":
		return out, errSignIn
	case a.KeyID == "" || a.Kind != "agent":
		return out, fail(http.StatusForbidden, "forbidden", "Only the key of an agent can say what its runs used")
	case !a.allows(ScopeWrite):
		return out, errForbidden
	case a.outsideConfined():
		return out, errOutsideScope
	}
	if _, err := in.clean(); err != nil {
		return out, err
	}
	return out, nil
}

// What is shown

// withUsage attaches runner job token counts to runs started by runner jobs.
// Runs of programs connected over MCP stay with Usage == nil.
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
	if err := q.SelectIn(ctx, &lines, `SELECT r.id AS run_id, u.model, u.helper, `+sumTokens+`
		FROM agent_runs r
		JOIN agent_jobs j ON j.issue_id = r.issue_id AND j.key_id = r.api_key_id
		JOIN agent_job_usage u ON u.job_id = j.id
		WHERE r.id IN (?)
		GROUP BY r.id, u.model, u.helper`, ids); err != nil {
		return err
	}
	if len(lines) == 0 {
		return nil
	}
	known := map[string]*RunUsage{}
	for _, l := range lines {
		u := known[l.RunID]
		if u == nil {
			u = &RunUsage{Lines: []UsageLine{}}
			known[l.RunID] = u
		}
		u.add(l.Tokens)
		u.Lines = append(u.Lines, l.UsageLine)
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

// ProjectUsage reports what runner jobs in a project used.
func (s *Service) ProjectUsage(ctx context.Context, a Actor, projectID string) (UsageReport, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return UsageReport{}, err
	}
	if a.outsideConfined() {
		return UsageReport{}, errOutsideScope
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
	if a.outsideConfined() {
		return UsageReport{}, errOutsideScope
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
	f.in("j.project_id", projects)
	f.add("COALESCE(j.started_at, j.created_at) >= ?", since.UnixMilli())
	f.add("j.issue_id IS NULL OR i.deleted_at IS NULL")
	f.add("EXISTS (SELECT 1 FROM agent_job_usage u WHERE u.job_id = j.id)")
	// A talk belongs to the owner of the agent alone, and so does what it used.
	f.add("j.issue_id IS NOT NULL OR EXISTS (SELECT 1 FROM users t WHERE t.id = j.agent_id AND t.owner_id = ?)", a.UserID)
	// An epic is at most two levels above. One in the trash holds nothing.
	if err := q.Select(ctx, &r.runs, `SELECT j.id, COALESCE(j.started_at, j.created_at) AS started_at,
			j.issue_id IS NULL AS is_talk,
			j.agent_id, COALESCE(a.kind, '') AS agent_kind, COALESCE(a.name, '') AS agent,
			CASE WHEN a.kind = 'agent' THEN ow.name END AS owner_name, p.id AS project_id, p.name AS project,
			COALESCE(e0.id, e1.id, e2.id) AS epic_id, COALESCE(e0.title, e1.title, e2.title, '') AS epic
		FROM agent_jobs j JOIN projects p ON p.id = j.project_id
		LEFT JOIN issues i ON i.id = j.issue_id
		LEFT JOIN users a ON a.id = j.agent_id
		LEFT JOIN users m ON m.id = a.program_of
		LEFT JOIN users ow ON a.kind = 'agent' AND ow.id = COALESCE(a.owner_id, m.owner_id)
		LEFT JOIN issues above ON above.id = i.parent_id
		LEFT JOIN issues e0 ON e0.id = i.id AND `+isEpic("e0")+`
		LEFT JOIN issues e1 ON e1.id = i.parent_id AND `+isEpic("e1")+`
		LEFT JOIN issues e2 ON e2.id = above.parent_id AND `+isEpic("e2")+`
		WHERE `+f.String()+` ORDER BY j.id`, f.args...); err != nil {
		return UsageReport{}, err
	}
	for i := range r.runs {
		r.runs[i].Agent = PersonName(r.runs[i].AgentKind, r.runs[i].Agent, r.runs[i].OwnerName)
	}
	if err := q.Select(ctx, &r.lines, `SELECT u.job_id AS run_id, u.model, `+sumTokens+` FROM agent_job_usage u
		WHERE u.job_id IN (SELECT j.id FROM agent_jobs j LEFT JOIN issues i ON i.id = j.issue_id WHERE `+f.String()+`) GROUP BY u.job_id, u.model`, f.args...); err != nil {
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
	IsTalk    bool    `db:"is_talk"`
	AgentID   *string `db:"agent_id"`
	AgentKind string  `db:"agent_kind"`
	Agent     string  `db:"agent"`
	OwnerName *string `db:"owner_name"`
	ProjectID *string `db:"project_id"`
	Project   string  `db:"project"`
	EpicID    *string `db:"epic_id"`
	Epic      string  `db:"epic"`
}

// countedLine is what a job used of one model across all attempts and helpers.
type countedLine struct {
	RunID string `db:"run_id"`
	Model string `db:"model"`
	Tokens
}

func (r *usageCount) report() UsageReport {
	out := UsageReport{Weeks: make([]UsageWeek, len(r.weeks))}
	for i, day := range r.weeks {
		out.Weeks[i].Start = day
	}
	lines := map[string][]countedLine{}
	for _, l := range r.lines {
		lines[l.RunID] = append(lines[l.RunID], l)
	}
	models, agents, epics, projects := shares{}, shares{}, shares{}, shares{}
	for _, run := range r.runs {
		own := lines[run.ID]
		if len(own) == 0 {
			continue
		}
		var used Tokens
		for _, l := range own {
			used.add(l.Tokens)
			models.count(nil, l.Model, l.Tokens)
		}
		out.Runs++
		agents.count(run.AgentID, run.Agent, used)
		if !run.IsTalk {
			epics.count(run.EpicID, run.Epic, used)
		}
		projects.count(run.ProjectID, run.Project, used)
		if i := r.week(run.StartedAt); i >= 0 {
			week := &out.Weeks[i]
			week.Runs++
			week.add(used)
		}
	}
	out.Models, out.Agents, out.Epics, out.Projects = models.sorted(), agents.sorted(), epics.sorted(), projects.sorted()
	return out
}

// shares are the parts of a sum, by their ID or else their name.
type shares map[string]*UsageShare

func (all shares) count(id *string, name string, used Tokens) {
	key := "id " + deref(id)
	if id == nil {
		key = "name " + name
	}
	one := all[key]
	if one == nil {
		one = &UsageShare{ID: id, Name: name}
		all[key] = one
	}
	one.Runs++
	one.add(used)
}

// sorted has the most tokens first.
func (all shares) sorted() []UsageShare {
	out := make([]UsageShare, 0, len(all))
	for _, x := range all {
		out = append(out, *x)
	}
	slices.SortFunc(out, func(x, y UsageShare) int {
		return cmp.Or(cmp.Compare(y.total(), x.total()), cmp.Compare(y.Runs, x.Runs),
			strings.Compare(x.Name, y.Name), strings.Compare(deref(x.ID), deref(y.ID)))
	})
	return out
}

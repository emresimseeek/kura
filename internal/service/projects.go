package service

import (
	"cmp"
	"context"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/buildproxy"
	"github.com/emresimseeek/kura/internal/store"
)

type Project struct {
	ID              string `db:"id" json:"id"`
	WorkspaceID     string `db:"workspace_id" json:"workspace_id"`
	Key             string `db:"key" json:"key"`
	Name            string `db:"name" json:"name"`
	Description     string `db:"description" json:"description"`
	Icon            string `db:"icon" json:"icon"`
	Visibility      string `db:"visibility" json:"visibility" enum:"workspace,private,public"`
	NextIssueNumber int64  `db:"next_issue_number" json:"-"`
	SprintsEnabled  bool   `db:"sprints_enabled" json:"sprints_enabled"`
	AgentApproval   bool   `db:"agent_approval" json:"agent_approval"`
	// ReleaseAuto lets finished issues join the next planned release.
	ReleaseAuto bool `db:"release_auto" json:"release_auto"`
	// PublicReleaseNotes lets visitors read released versions' notes without sign-in.
	PublicReleaseNotes bool `db:"-" json:"public_release_notes" doc:"Whether released versions' notes can be read without sign-in. Off by default; only a signed-in person who manages the project changes it"`
	// AgentQuietMinutes is how long an agent may work without a sign of life, 0 for ever.
	AgentQuietMinutes int64 `db:"agent_quiet_minutes" json:"agent_quiet_minutes"`
	// AgentTakeBack frees an issue after twice that time.
	AgentTakeBack bool `db:"agent_take_back" json:"agent_take_back"`
	// AgentsRun lets paired runners take jobs for issues in this project.
	AgentsRun            bool    `db:"agents_run" json:"agents_run"`
	AgentsRights         string  `db:"agents_rights" json:"agents_rights" enum:"local,pull_request,full"`
	AgentsBuild          bool    `db:"agents_build" json:"agents_build"`
	AgentsBrowser        bool    `db:"agents_browser" json:"agents_browser"`
	AgentsCoauthor       bool    `db:"agents_coauthor" json:"agents_coauthor"`
	BuildMinutes         int64   `db:"build_minutes" json:"build_minutes"`
	BuildSetup           string  `db:"build_setup" json:"build_setup"`
	BuildOrderRaw        string  `db:"build_order" json:"-"`
	BuildNetList         bool    `db:"build_net_list" json:"build_net_list"`
	BuildNetHostsRaw     string  `db:"build_net_hosts" json:"-"`
	AgentsInternet       string  `db:"agents_internet" json:"agents_internet" enum:"off,docs,read,open"`
	AgentsFound          string  `db:"agents_found" json:"agents_found" enum:"backlog,todo"`
	AgentsNewIssues      int64   `db:"agents_new_issues" json:"agents_new_issues"`
	AgentsMerge          string  `db:"agents_merge" json:"agents_merge" enum:"person,auto,top_agent"`
	AgentsMergeReviewed  bool    `db:"agents_merge_reviewed" json:"-"`
	AgentsFollow         string  `db:"agents_follow" json:"agents_follow" enum:"never,needed,always"`
	AgentsStack          bool    `db:"agents_stack" json:"agents_stack"`
	AgentsCIAttempts     int64   `db:"agents_ci_attempts" json:"agents_ci_attempts"`
	AgentsAtOnce         int64   `db:"agents_at_once" json:"agents_at_once" doc:"Max issues running concurrently per person's team in this project (1 to 50, default 5)"`
	AgentsAnswer         string  `db:"agents_answer" json:"agents_answer" enum:"people,above" doc:"Who may answer questions: people or above"`
	AgentsSide           bool    `db:"agents_side" json:"agents_side" doc:"Whether sibling agents with the same parent may message each other"`
	AgentsPlans          string  `db:"agents_plans" json:"agents_plans" enum:"people,above" doc:"Who may approve plans: people or above"`
	AgentsLeadWatch      bool    `db:"-" json:"agents_lead_watch" doc:"Whether the team agent above looks after waiting and stuck work before a person"`
	AgentsRelease        string  `db:"-" json:"agents_release" enum:"person,top_agent" doc:"Who brings out releases: person (default) or top_agent"`
	AgentsReleaseMinutes int64   `db:"-" json:"agents_release_minutes" doc:"Minutes to wait after announcing a release tag before creating it (0 to 1440, default 30)"`
	AgentsMonthTokens    int64   `db:"agents_month_tokens" json:"agents_month_tokens" doc:"Monthly token budget across all agents in the project (fresh input, cache writes, output). 0 is unlimited"`
	AgentsReviewerID     *string `db:"agents_reviewer_id" json:"agents_reviewer_id" doc:"User or agent that reviews work moved to review by an agent"`
	AgentsReviewerSetBy  *string `db:"agents_reviewer_set_by" json:"-"`
	AgentsReviewRounds   int64   `db:"agents_review_rounds" json:"agents_review_rounds" doc:"Max automated review rounds before waiting for a person (1 to 10, default 3)"`
	// ParentDone is what Kura does when the last open child of an issue is finished.
	ParentDone string `db:"parent_done" json:"parent_done" enum:"off,tell,finish" doc:"When the last open child of an issue is finished: tell somebody, or finish the parent too"`
	// ArchiveAfterDays is how long finished issues stay before Kura archives them, 0 for ever.
	ArchiveAfterDays int64 `db:"archive_after_days" json:"archive_after_days"`
	// SprintsAuto lets the next sprint begin on its first day, where SprintsAutoBy lives,
	// who turned it on.
	SprintsAuto   bool    `db:"sprints_auto" json:"sprints_auto"`
	SprintsAutoBy *string `db:"sprints_auto_by" json:"sprints_auto_by" doc:"Who turned it on. The days are those of their time zone"`
	// AgentText is what people tell the agents of the project, only in ProjectDetail.
	AgentText string `db:"agent_text" json:"-"`
	Standards string `db:"standards" json:"standards" enum:"inherit,on,off"`
	// StandardsEnabled is what holds in the end, see standardsOnSQL.
	StandardsEnabled bool `db:"standards_enabled" json:"standards_enabled"`
	// StandardsFrom is when they began to hold the last time.
	StandardsFrom *int64 `db:"standards_from" json:"-"`
	Dates         string `db:"dates" json:"dates" enum:"inherit,on,off" doc:"on asks for dates in this project, off leaves it out where the workspace asks for them"`
	// DatesSince is since when it has been so.
	DatesSince *int64 `db:"dates_since" json:"-"`
	// DatesFrom is what holds in the end, see datesFromSQL.
	DatesFrom  *int64 `db:"dates_from" json:"dates_from" doc:"Issues created from this time on need a start and a due date because the project or its workspace asks for them. Null when neither does"`
	Rank       string `db:"rank" json:"rank"`
	ArchivedAt *int64 `db:"archived_at" json:"archived_at"`
	CreatedAt  int64  `db:"created_at" json:"created_at"`
	UpdatedAt  int64  `db:"updated_at" json:"updated_at"`
	Access     string `db:"-" json:"access" enum:"read,write,manage"`
	IssueCount int    `db:"issue_count" json:"issue_count"`
	DoneCount  int    `db:"done_count" json:"done_count"`
	// FinishedRecently leaves out epics, as Flow does.
	FinishedRecently int `db:"finished_recently" json:"finished_recently" doc:"Issues finished in the last 28 days"`
	// NextDueDate is the earliest due date among open issues.
	NextDueDate *string     `db:"next_due_date" json:"next_due_date"`
	Statuses    []Status    `db:"-" json:"statuses"`
	Types       []IssueType `db:"-" json:"types"`
}

type ProjectDetail struct {
	Project
	AgentText   string          `json:"agent_text"`
	Transitions []Transition    `json:"transitions"`
	Fields      []CustomField   `json:"fields"`
	Members     []ProjectMember `json:"members"`
	SpaceID     string          `json:"space_id"`
	// RequiredFields saves clients the whole standards.
	RequiredFields map[string][]string `json:"required_fields" doc:"What a new issue of a type needs, by the ID of the type and named as in standards. Without types that need nothing"`
	// AgentsMonthTokensUsed counts fresh input, cache writes and output for this month in the project's time zone.
	AgentsMonthTokensUsed int64   `json:"agents_month_tokens_used" doc:"Counted tokens used by runner jobs in this project during the current month"`
	AgentsMergeNote       *string `json:"agents_merge_note,omitempty" doc:"Set when agents_merge is not person while agents_rights is not full"`
	// BuildNoWorker is true when agents_build is enabled but no runner linked to this project has a connected build worker.
	BuildNoWorker bool `json:"build_no_worker" doc:"True when builds are enabled but no linked runner has a connected build worker"`
	// BuildNetHosts lists custom host names allowed in addition to the built-in package server list.
	BuildNetHosts []string `json:"build_net_hosts" doc:"Custom host names added to the build network allowlist (at most 100)"`
}

type Status struct {
	ID        string `db:"id" json:"id"`
	ProjectID string `db:"project_id" json:"project_id"`
	Name      string `db:"name" json:"name"`
	Slug      string `db:"slug" json:"slug"`
	Category  string `db:"category" json:"category" enum:"backlog,todo,in_progress,done"`
	Color     string `db:"color" json:"color"`
	Icon      string `db:"icon" json:"icon"`
	// WaitsForPerson marks a status whose issues need somebody to go on.
	WaitsForPerson bool   `db:"waits_for_person" json:"waits_for_person"`
	Rank           string `db:"rank" json:"rank"`
}

type IssueType struct {
	ID        string `db:"id" json:"id"`
	ProjectID string `db:"project_id" json:"project_id"`
	Name      string `db:"name" json:"name"`
	Icon      string `db:"icon" json:"icon"`
	Level     string `db:"level" json:"level" enum:"epic,standard,subtask"`
	// PlanFirstAt is since when agents need an approved plan for issues of the type.
	PlanFirstAt *int64 `db:"plan_first_at" json:"plan_first_at" doc:"Since when agents need an approved plan for issues of this type. null when they need none"`
	Rank        string `db:"rank" json:"rank"`
}

type Transition struct {
	ID           string  `db:"id" json:"id"`
	ProjectID    string  `db:"project_id" json:"-"`
	FromStatusID *string `db:"from_status_id" json:"from_status_id"`
	ToStatusID   string  `db:"to_status_id" json:"to_status_id"`
	MinRole      string  `db:"min_role" json:"min_role" enum:"member,admin"`
}

type CustomField struct {
	ID           string   `db:"id" json:"id"`
	ProjectID    string   `db:"project_id" json:"project_id"`
	Name         string   `db:"name" json:"name"`
	Type         string   `db:"type" json:"type" enum:"text,number,date,checkbox,select,multi_select,user,url"`
	OptionsRaw   string   `db:"options" json:"-"`
	Options      []string `db:"-" json:"options"`
	HiddenRaw    string   `db:"hidden_options" json:"-"`
	Hidden       []string `db:"-" json:"hidden_options"`
	DefaultRaw   *string  `db:"default_value" json:"-"`
	DefaultValue any      `db:"-" json:"default_value"`
	Required     bool     `db:"required" json:"required"`
	Rank         string   `db:"rank" json:"rank"`
}

type ProjectMember struct {
	UserID string `db:"user_id" json:"user_id"`
	Role   string `db:"role" json:"role" enum:"lead,member,viewer"`
}

// Projects

// projectCountsSQL has one row per matching project with issues.
func projectCountsSQL(scope string) string {
	return `(SELECT project_id, COUNT(*) AS total, COUNT(resolved_at) AS done,
		MIN(CASE WHEN resolved_at IS NULL THEN due_date END) AS next_due
		FROM issues WHERE deleted_at IS NULL AND archived_at IS NULL AND ` + scope + ` GROUP BY project_id)`
}

// loadProjects lists projects p of the caller that match f, whose first
// argument is the caller. When withCounts is false, issue counts and
// finished_recently are skipped. singleID restricts counts to that project.
func (s *Service) loadProjects(ctx context.Context, q *store.Q, a Actor, f filter, withCounts bool, singleID string) ([]Project, error) {
	f.add(levelSQL + " > 0")
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	var rows []struct {
		Project
		AccessLevel int `db:"access_level"`
	}
	var err error
	if withCounts {
		var counts filter
		if singleID != "" {
			counts.add("project_id = ?", singleID)
		} else {
			counts.add("project_id IN (SELECT p.id FROM projects p "+projectJoins+" WHERE "+f.String()+")", f.args...)
		}
		args := slices.Concat(f.args[:1], counts.args, f.args[1:])
		err = q.Select(ctx, &rows, `SELECT p.*, `+levelSQL+` AS access_level, `+standardsOnSQL+` AS standards_enabled, `+datesFromSQL+` AS dates_from, COALESCE(c.total, 0) AS issue_count, COALESCE(c.done, 0) AS done_count,
			c.next_due AS next_due_date FROM projects p `+projectJoins+` LEFT JOIN `+projectCountsSQL(counts.String())+` c ON c.project_id = p.id
			WHERE `+f.String()+` ORDER BY p.rank, p.id`, args...)
	} else {
		err = q.Select(ctx, &rows, `SELECT p.*, `+levelSQL+` AS access_level, `+standardsOnSQL+` AS standards_enabled, `+datesFromSQL+` AS dates_from
			FROM projects p `+projectJoins+` WHERE `+f.String()+` ORDER BY p.rank, p.id`, f.args...)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Project, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	at := make(map[string]*Project, len(rows))
	ids := make([]string, len(rows))
	for i, r := range rows {
		r.Access = a.usable(level(r.AccessLevel)).String()
		r.AgentsLeadWatch = true
		r.AgentsRelease = releaseWhoPerson
		r.AgentsReleaseMinutes = defaultReleaseWaitMinutes
		r.Statuses, r.Types = []Status{}, []IssueType{}
		out[i], ids[i] = r.Project, r.ID
		at[r.ID] = &out[i]
	}
	if err := fillProjectLeadWatch(ctx, q, at, ids); err != nil {
		return nil, err
	}
	if err := fillProjectReleaseSettings(ctx, q, at, ids); err != nil {
		return nil, err
	}
	if err := fillProjectPublicReleaseNotes(ctx, q, at, ids); err != nil {
		return nil, err
	}
	if withCounts {
		finished, err := s.finishedRecently(ctx, q, ids)
		if err != nil {
			return nil, err
		}
		for id, n := range finished {
			at[id].FinishedRecently = n
		}
	}
	var in filter
	in.in("project_id", ids)
	var statuses []Status
	if err := q.Select(ctx, &statuses, `SELECT * FROM statuses WHERE `+in.String()+` ORDER BY rank, id`, in.args...); err != nil {
		return nil, err
	}
	for _, st := range statuses {
		at[st.ProjectID].Statuses = append(at[st.ProjectID].Statuses, st)
	}
	var types []IssueType
	if err := q.Select(ctx, &types, `SELECT * FROM issue_types WHERE `+in.String()+` ORDER BY rank, id`, in.args...); err != nil {
		return nil, err
	}
	for _, t := range types {
		at[t.ProjectID].Types = append(at[t.ProjectID].Types, t)
	}
	return out, nil
}

func (s *Service) Projects(ctx context.Context, a Actor, workspaceID string, archived bool) ([]Project, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	f := filter{args: []any{a.UserID}}
	f.add("p.workspace_id = ?", workspaceID)
	if !archived {
		f.add("p.archived_at IS NULL")
	}
	return s.loadProjects(ctx, q, a, f, true, "")
}

// ProjectsSummary lists projects with their statuses and types, without issue counts.
func (s *Service) ProjectsSummary(ctx context.Context, a Actor, workspaceID string, archived bool) ([]Project, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	f := filter{args: []any{a.UserID}}
	f.add("p.workspace_id = ?", workspaceID)
	if !archived {
		f.add("p.archived_at IS NULL")
	}
	return s.loadProjects(ctx, q, a, f, false, "")
}

// ProjectSummary loads one project with its statuses and types, without issue counts.
func (s *Service) ProjectSummary(ctx context.Context, a Actor, id string) (Project, error) {
	if a.UserID == "" {
		return Project{}, errSignIn
	}
	if !a.allows(ScopeRead) {
		return Project{}, errForbidden
	}
	q := s.DB.Q()
	f := filter{args: []any{a.UserID}}
	f.add("p.id = ?", id)
	found, err := s.loadProjects(ctx, q, a, f, false, id)
	if err != nil {
		return Project{}, err
	}
	if len(found) == 0 {
		return Project{}, errNotFound
	}
	looksAt(ctx, found[0].WorkspaceID, found[0].ID, "", "")
	return found[0], nil
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// FindProject finds one readable project in workspaceIDs by ID, key or name in
// a single query without issue counts, statuses or types. On miss or ambiguity,
// it produces the same refusal message as picking from the full list.
func (s *Service) FindProject(ctx context.Context, a Actor, workspaceIDs []string, ref string) (Project, error) {
	if a.UserID == "" {
		return Project{}, errSignIn
	}
	if !a.allows(ScopeRead) {
		return Project{}, errForbidden
	}
	if ref == "" {
		return Project{}, invalid("Say which project")
	}
	if len(workspaceIDs) == 0 {
		return Project{}, invalid("There is no project " + QuoteName(ref) + ". Available: none")
	}
	trimmed := strings.TrimSpace(ref)
	order := make(map[string]int, len(workspaceIDs))
	for i, id := range workspaceIDs {
		order[id] = i
	}
	type projectRow struct {
		Project
		AccessLevel int `db:"access_level"`
	}
	sortRows := func(rows []projectRow) {
		slices.SortStableFunc(rows, func(x, y projectRow) int {
			return cmp.Compare(order[x.WorkspaceID], order[y.WorkspaceID])
		})
	}
	finish := func(r projectRow) Project {
		r.Access = a.usable(level(r.AccessLevel)).String()
		r.Statuses, r.Types = []Status{}, []IssueType{}
		looksAt(ctx, r.WorkspaceID, r.ID, "", "")
		return r.Project
	}

	q := s.DB.Q()
	base := filter{args: []any{a.UserID}}
	base.in("p.workspace_id", workspaceIDs)
	base.add(levelSQL + " > 0")
	if a.limited() {
		base.in("p.id", a.Projects)
	}
	if isASCII(ref) {
		match := filter{parts: slices.Clone(base.parts), args: slices.Clone(base.args)}
		match.add("(p.id = ? OR LOWER(p.key) = LOWER(?) OR LOWER(p.name) = LOWER(?))", ref, trimmed, trimmed)
		var rows []projectRow
		if err := q.Select(ctx, &rows, `SELECT p.*, `+levelSQL+` AS access_level, `+standardsOnSQL+` AS standards_enabled, `+datesFromSQL+` AS dates_from
			FROM projects p `+projectJoins+` WHERE `+match.String()+` ORDER BY p.rank, p.id`, match.args...); err != nil {
			return Project{}, err
		}
		sortRows(rows)
		for _, r := range rows {
			if r.ID == ref {
				return finish(r), nil
			}
		}
		if len(rows) == 1 {
			return finish(rows[0]), nil
		}
		if len(rows) > 1 {
			ids := make([]string, len(rows))
			for i, r := range rows {
				ids[i] = r.ID
			}
			return Project{}, invalid("Several match the project " + QuoteName(ref) + ". Use an ID: " + strings.Join(ids, ", "))
		}
	}

	var known []projectRow
	if err := q.Select(ctx, &known, `SELECT p.*, `+levelSQL+` AS access_level, `+standardsOnSQL+` AS standards_enabled, `+datesFromSQL+` AS dates_from
		FROM projects p `+projectJoins+` WHERE `+base.String()+` ORDER BY p.rank, p.id`, base.args...); err != nil {
		return Project{}, err
	}
	sortRows(known)
	var matched []projectRow
	var keys []string
	for _, r := range known {
		if r.ID == ref {
			return finish(r), nil
		}
		if r.Key != "" && !slices.Contains(keys, r.Key) {
			keys = append(keys, r.Key)
		}
		if (r.Key != "" && strings.EqualFold(r.Key, trimmed)) || (r.Name != "" && strings.EqualFold(r.Name, trimmed)) {
			matched = append(matched, r)
		}
	}
	if len(matched) == 1 {
		return finish(matched[0]), nil
	}
	if len(matched) > 1 {
		ids := make([]string, len(matched))
		for i, r := range matched {
			ids[i] = r.ID
		}
		return Project{}, invalid("Several match the project " + QuoteName(ref) + ". Use an ID: " + strings.Join(ids, ", "))
	}
	available := "none"
	if len(keys) > 0 {
		shown := keys[:min(len(keys), 50)]
		quoted := make([]string, len(shown))
		for i, k := range shown {
			quoted[i] = QuoteName(k)
		}
		available = strings.Join(quoted, ", ")
	}
	return Project{}, invalid("There is no project " + QuoteName(ref) + ". Available: " + available)
}

func (s *Service) Project(ctx context.Context, a Actor, id string) (ProjectDetail, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, id, canRead); err != nil {
		return ProjectDetail{}, err
	}
	f := filter{args: []any{a.UserID}}
	f.add("p.id = ?", id)
	found, err := s.loadProjects(ctx, q, a, f, true, id)
	if err != nil {
		return ProjectDetail{}, err
	}
	if len(found) == 0 {
		return ProjectDetail{}, errNotFound
	}
	d := ProjectDetail{Project: found[0], AgentText: found[0].AgentText, Transitions: []Transition{}, Members: []ProjectMember{}, RequiredFields: map[string][]string{}}
	if d.StandardsEnabled || d.DatesFrom != nil {
		standards, err := projectStandards(ctx, q, d.Project)
		if err != nil {
			return d, err
		}
		for _, st := range standards {
			if fields := st.Holding(d.StandardsEnabled).Fields; len(fields) > 0 {
				d.RequiredFields[st.TypeID] = fields
			}
		}
	}
	if d.Fields, err = projectFields(ctx, q, id); err != nil {
		return d, err
	}
	if err := q.Select(ctx, &d.Transitions, `SELECT * FROM status_transitions WHERE project_id = ? ORDER BY id`, id); err != nil {
		return d, err
	}
	if err := q.Select(ctx, &d.Members, `SELECT user_id, role FROM project_members WHERE project_id = ? ORDER BY user_id`, id); err != nil {
		return d, err
	}
	if pZone, zErr := projectZone(ctx, q, id); zErr == nil {
		d.AgentsMonthTokensUsed, _ = projectMonthTokens(ctx, q, id, pZone, s.clock())
	}
	d.AgentsMergeNote = agentsMergeNote(d.Project)
	d.BuildNoWorker = projectBuildNoWorker(ctx, q, d.Project)
	d.BuildNetHosts = orEmpty(fromJSON[[]string](d.BuildNetHostsRaw))
	return d, q.Get(ctx, &d.SpaceID, `SELECT id FROM spaces WHERE project_id = ?`, id)
}

// ProjectInput creates or changes a project.
type ProjectInput struct {
	Name                 *string            `json:"name,omitempty"`
	Key                  *string            `json:"key,omitempty"`
	Description          *string            `json:"description,omitempty"`
	Icon                 *string            `json:"icon,omitempty"`
	Visibility           *string            `json:"visibility,omitempty" enum:"workspace,private,public"`
	SprintsEnabled       *bool              `json:"sprints_enabled,omitempty"`
	AgentApproval        *bool              `json:"agent_approval,omitempty"`
	ReleaseAuto          *bool              `json:"release_auto,omitempty" doc:"Finished issues that are in no release join the next planned one"`
	PublicReleaseNotes   *bool              `json:"public_release_notes,omitempty" doc:"Makes the notes of released versions readable without sign-in. Only a signed-in person who manages the project changes it"`
	QuietMinutes         *int64             `json:"agent_quiet_minutes,omitempty" enum:"0,30,60,120,240" doc:"How long an agent may work without a sign of life. 0 is off"`
	TakeBack             *bool              `json:"agent_take_back,omitempty" doc:"Takes an issue back from its agent after twice that time"`
	AgentsRun            *bool              `json:"agents_run,omitempty" doc:"Lets paired runners execute jobs for this project"`
	AgentsRights         *string            `json:"agents_rights,omitempty" enum:"local,pull_request,full" doc:"What a runner may do with git for this project"`
	AgentsBuild          *bool              `json:"agents_build,omitempty" doc:"Allows runners to build and test in this project"`
	AgentsBrowser        *bool              `json:"agents_browser,omitempty" doc:"Allows agents to inspect rendered screens in the builder headless browser"`
	AgentsCoauthor       *bool              `json:"agents_coauthor,omitempty" doc:"Adds a Co-authored-by trailer with the job program to agent commits"`
	BuildMinutes         *int64             `json:"build_minutes,omitempty" doc:"Time limit per build run in minutes (1 to 60, default 10)"`
	BuildSetup           *string            `json:"build_setup,omitempty" doc:"Setup command run before the first build and when lock files change (up to 16 KB)"`
	BuildNetList         *bool              `json:"build_net_list,omitempty" doc:"Restrict builds to the built-in package server list plus build_net_hosts"`
	BuildNetHosts        *[]string          `json:"build_net_hosts,omitempty" doc:"Custom host names added to the build network allowlist (at most 100, no scheme, optional :443 or :80)"`
	AgentsInternet       *string            `json:"agents_internet,omitempty" enum:"off,docs,read,open" doc:"How far agents may reach the internet: off, docs (search and MCP docs, no page fetch), read (also page fetch), or open (also shell)"`
	AgentsFound          *string            `json:"agents_found,omitempty" enum:"backlog,todo" doc:"Where bugs and unrelated issues created by an agent job land: backlog or todo"`
	AgentsNewIssues      *int64             `json:"agents_new_issues,omitempty" doc:"Max new issues an agent job may create (0 to 50, default 10; 0 disables creating issues)"`
	AgentsMerge          *string            `json:"agents_merge,omitempty" enum:"person,auto,top_agent" doc:"Who merges agent pull requests: person (default), auto, or top_agent. Only works when agents_rights is full"`
	AgentsFollow         *string            `json:"agents_follow,omitempty" enum:"never,needed,always" doc:"When open agent pull requests follow the default branch: never, needed (red checks or before merge), or always"`
	AgentsStack          *bool              `json:"agents_stack,omitempty" doc:"Allows blocked issues to start on top of a green open blocker pull request (up to 3 steps)"`
	AgentsCIAttempts     *int64             `json:"agents_ci_attempts,omitempty" doc:"Max automatic CI and conflict wake attempts per issue (0 to 20, default 3)"`
	AgentsAtOnce         *int64             `json:"agents_at_once,omitempty" doc:"Max issues running concurrently per person's team in this project (1 to 50, default 5)"`
	AgentsAnswer         *string            `json:"agents_answer,omitempty" enum:"people,above" doc:"Who may answer questions: people or above"`
	AgentsSide           *bool              `json:"agents_side,omitempty" doc:"Whether sibling agents with the same parent may message each other"`
	AgentsPlans          *string            `json:"agents_plans,omitempty" enum:"people,above" doc:"Who may approve plans: people or above"`
	AgentsLeadWatch      *bool              `json:"agents_lead_watch,omitempty" doc:"Whether the team agent above looks after waiting and stuck work before a person"`
	TeamIdleHold         *TeamIdleHoldInput `json:"team_idle_hold,omitempty" doc:"Silence idle-team alerts with reason and until (RFC 3339, max 14 days). Empty clears"`
	AgentsRelease        *string            `json:"agents_release,omitempty" enum:"person,top_agent" doc:"Who brings out releases: person (default) or top_agent. Never with an API key"`
	AgentsReleaseMinutes *int64             `json:"agents_release_minutes,omitempty" doc:"Minutes before creating an announced release tag (0 to 1440, default 30). Never with an API key"`
	AgentsMonthTokens    *int64             `json:"agents_month_tokens,omitempty" doc:"Monthly token budget across all agents in the project (0 is unlimited, default 100,000,000)"`
	AgentsReviewerID     *string            `json:"agents_reviewer_id,omitempty" doc:"User or agent that reviews finished agent work (empty clears it)"`
	AgentsReviewRounds   *int64             `json:"agents_review_rounds,omitempty" doc:"Max automated review rounds before waiting for a person (1 to 10, default 3)"`
	ParentDone           *string            `json:"parent_done,omitempty" enum:"off,tell,finish" doc:"What happens when the last open child of an issue is finished"`
	ArchiveAfter         *int64             `json:"archive_after_days,omitempty" enum:"0,7,14,30,90" doc:"Archives issues this long after they were finished. 0 is off"`
	SprintsAuto          *bool              `json:"sprints_auto,omitempty" doc:"The next sprint begins by itself on its first day, and the one before it is closed"`
	Standards            *string            `json:"standards,omitempty" enum:"inherit,on,off"`
	Archived             *bool              `json:"archived,omitempty"`
	AgentText            *string            `json:"agent_text,omitempty" doc:"What agents have to know about the project. Never with an API key"`
	AfterID              *string            `json:"after_id,omitempty"`
}

// onlyDetails reports whether in changes nothing but what describes a project,
// the lead-watch switch, or team_idle_hold, which a key with manage rights may do as well.
func (in ProjectInput) onlyDetails() bool {
	in.Name, in.Description, in.Icon, in.AgentsLeadWatch, in.TeamIdleHold = nil, nil, nil, nil, nil
	return in == ProjectInput{}
}

// onlyIdleHold reports whether in changes only team_idle_hold, which a team's
// top agent may set from a job as well as project managers.
func (in ProjectInput) onlyIdleHold() bool {
	in.TeamIdleHold = nil
	return in == ProjectInput{}
}

var keyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)

func projectKey(value string) (string, error) {
	key := strings.ToUpper(strings.TrimSpace(value))
	if !keyRe.MatchString(key) {
		return "", invalid("The key must be 2 to 10 letters and digits and start with a letter")
	}
	return key, nil
}

func (in ProjectInput) apply(p *Project) (err error) {
	if in.Name != nil {
		if p.Name, err = line("Project name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Key != nil {
		if p.Key, err = projectKey(*in.Key); err != nil {
			return err
		}
	}
	if in.Description != nil {
		if p.Description, err = body(*in.Description); err != nil {
			return err
		}
	}
	if in.Icon != nil {
		if p.Icon, err = iconName(*in.Icon); err != nil {
			return err
		}
	}
	if in.Visibility != nil {
		if !oneOf(*in.Visibility, "workspace", "private", "public") {
			return invalid("Unknown visibility")
		}
		p.Visibility = *in.Visibility
	}
	if in.SprintsEnabled != nil {
		p.SprintsEnabled = *in.SprintsEnabled
	}
	if in.AgentApproval != nil {
		p.AgentApproval = *in.AgentApproval
	}
	if in.ReleaseAuto != nil {
		p.ReleaseAuto = *in.ReleaseAuto
	}
	if in.PublicReleaseNotes != nil {
		p.PublicReleaseNotes = *in.PublicReleaseNotes
	}
	if in.QuietMinutes != nil {
		if !slices.Contains(agentQuietTimes, *in.QuietMinutes) {
			return invalid("An agent can be quiet for 30, 60, 120 or 240 minutes, or 0 for ever")
		}
		p.AgentQuietMinutes = *in.QuietMinutes
	}
	if in.TakeBack != nil {
		p.AgentTakeBack = *in.TakeBack
	}
	if in.AgentsRun != nil {
		p.AgentsRun = *in.AgentsRun
	}
	if in.AgentsRights != nil {
		if !oneOf(*in.AgentsRights, rightsLocal, rightsPullRequest, rightsFull) {
			return invalid("Unknown agent rights")
		}
		p.AgentsRights = *in.AgentsRights
	}
	if in.AgentsBuild != nil {
		p.AgentsBuild = *in.AgentsBuild
	}
	if in.AgentsBrowser != nil {
		p.AgentsBrowser = *in.AgentsBrowser
	}
	if in.AgentsCoauthor != nil {
		p.AgentsCoauthor = *in.AgentsCoauthor
	}
	if in.AgentsFollow != nil {
		if !oneOf(*in.AgentsFollow, followNever, followNeeded, followAlways) {
			return invalid("Unknown agents_follow value")
		}
		p.AgentsFollow = *in.AgentsFollow
	}
	if in.AgentsStack != nil {
		p.AgentsStack = *in.AgentsStack
	}
	if in.BuildMinutes != nil {
		if *in.BuildMinutes < 1 || *in.BuildMinutes > maxBuildMinutes {
			return invalid("Build time limit must be between 1 and 60 minutes")
		}
		p.BuildMinutes = *in.BuildMinutes
	}
	if in.BuildSetup != nil {
		v := strings.ReplaceAll(*in.BuildSetup, "\r\n", "\n")
		if len(v) > maxBuildSetupBytes {
			return invalid("Build setup command must be at most 16 KB")
		}
		p.BuildSetup = strings.TrimSpace(v)
	}
	if in.BuildNetList != nil {
		p.BuildNetList = *in.BuildNetList
	}
	if in.BuildNetHosts != nil {
		hosts, err := buildproxy.ValidateHosts(*in.BuildNetHosts)
		if err != nil {
			return invalid(err.Error())
		}
		p.BuildNetHostsRaw = toJSON(hosts)
	}
	if in.AgentsInternet != nil {
		if !oneOf(*in.AgentsInternet, internetOff, internetDocs, internetRead, internetOpen) {
			return invalid("Unknown internet setting")
		}
		p.AgentsInternet = *in.AgentsInternet
	}
	if in.AgentsFound != nil {
		if !oneOf(*in.AgentsFound, foundBacklog, foundTodo) {
			return invalid("Unknown found-issue setting")
		}
		p.AgentsFound = *in.AgentsFound
	}
	if in.AgentsNewIssues != nil {
		if *in.AgentsNewIssues < 0 || *in.AgentsNewIssues > maxAgentsNewIssues {
			return invalid("New issue limit per job must be between 0 and 50")
		}
		p.AgentsNewIssues = *in.AgentsNewIssues
	}
	if in.AgentsMerge != nil {
		if !oneOf(*in.AgentsMerge, mergePerson, mergeAuto, mergeTopAgent) {
			return invalid("Unknown merge setting")
		}
		p.AgentsMerge = *in.AgentsMerge
	}
	if in.AgentsCIAttempts != nil {
		if *in.AgentsCIAttempts < 0 || *in.AgentsCIAttempts > maxCIAttemptsLimit {
			return invalid("CI attempt limit must be between 0 and 20")
		}
		p.AgentsCIAttempts = *in.AgentsCIAttempts
	}
	if in.AgentsAtOnce != nil {
		if *in.AgentsAtOnce < 1 || *in.AgentsAtOnce > maxProjectAgentsAtOnce {
			return invalid("Concurrent issue limit must be between 1 and 50")
		}
		p.AgentsAtOnce = *in.AgentsAtOnce
	}
	if in.AgentsAnswer != nil {
		if !oneOf(*in.AgentsAnswer, answerPeople, answerAbove) {
			return invalid("Unknown answer setting")
		}
		p.AgentsAnswer = *in.AgentsAnswer
	}
	if in.AgentsSide != nil {
		p.AgentsSide = *in.AgentsSide
	}
	if in.AgentsPlans != nil {
		if !oneOf(*in.AgentsPlans, answerPeople, answerAbove) {
			return invalid("Unknown plan approval setting")
		}
		p.AgentsPlans = *in.AgentsPlans
	}
	if in.AgentsLeadWatch != nil {
		p.AgentsLeadWatch = *in.AgentsLeadWatch
	}
	if in.AgentsRelease != nil {
		if !oneOf(*in.AgentsRelease, releaseWhoPerson, releaseWhoTopAgent) {
			return invalid("Unknown release setting")
		}
		p.AgentsRelease = *in.AgentsRelease
	}
	if in.AgentsReleaseMinutes != nil {
		if *in.AgentsReleaseMinutes < 0 || *in.AgentsReleaseMinutes > maxReleaseWaitMinutes {
			return invalid("Release wait time must be between 0 and 1440 minutes")
		}
		p.AgentsReleaseMinutes = *in.AgentsReleaseMinutes
	}
	if in.AgentsMonthTokens != nil {
		if *in.AgentsMonthTokens < 0 || *in.AgentsMonthTokens > maxProjectTokenLimit {
			return invalid("Monthly token limit must be between 0 and 10,000,000,000")
		}
		p.AgentsMonthTokens = *in.AgentsMonthTokens
	}
	if in.AgentsReviewRounds != nil {
		if *in.AgentsReviewRounds < 1 || *in.AgentsReviewRounds > maxReviewRounds {
			return invalid("Review rounds must be between 1 and 10")
		}
		p.AgentsReviewRounds = *in.AgentsReviewRounds
	}
	if in.ParentDone != nil {
		if !oneOf(*in.ParentDone, parentOff, parentTell, parentFinish) {
			return invalid("Unknown choice for finished children")
		}
		p.ParentDone = *in.ParentDone
	}
	if in.ArchiveAfter != nil {
		if !slices.Contains(archiveTimes, *in.ArchiveAfter) {
			return invalid("Finished issues can be archived after 7, 14, 30 or 90 days, or 0 for never")
		}
		p.ArchiveAfterDays = *in.ArchiveAfter
	}
	if in.SprintsAuto != nil {
		p.SprintsAuto = *in.SprintsAuto
	}
	if in.Standards != nil {
		if !oneOf(*in.Standards, "inherit", "on", "off") {
			return invalid("Unknown choice for standards")
		}
		p.Standards = *in.Standards
	}
	if in.AgentText != nil {
		if p.AgentText, err = text("Text for agents", *in.AgentText, 0, maxAgentText); err != nil {
			return err
		}
	}
	if in.Archived != nil && *in.Archived != (p.ArchivedAt != nil) {
		p.ArchivedAt = nil
		if *in.Archived {
			now := store.Now()
			p.ArchivedAt = &now
		}
	}
	return nil
}

// suggestKey makes a key from initials, or from the start of a single word.
func suggestKey(name string) string {
	words := strings.FieldsFunc(strings.ToUpper(store.Normalize(name)), func(r rune) bool { return (r < 'A' || r > 'Z') && (r < '0' || r > '9') })
	var key string
	if len(words) == 1 {
		key = words[0][:min(3, len(words[0]))]
	} else {
		for _, w := range words[:min(4, len(words))] {
			key += w[:1]
		}
	}
	if !keyRe.MatchString(key) {
		return "PRJ"
	}
	return key
}

const keyTaken = "Another project uses or used this key"

// claimKey fails when another project in the workspace has, or had, the key.
func claimKey(ctx context.Context, q *store.Q, p Project) error {
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM project_keys WHERE workspace_id = ? AND key = ? AND project_id <> ?`, p.WorkspaceID, p.Key, p.ID); err != nil {
		return err
	}
	if n > 0 {
		return fail(409, "exists", keyTaken)
	}
	return nil
}

var defaultStatuses = []Status{
	{Name: "Backlog", Slug: "backlog", Category: "backlog", Color: "gray", Icon: "circle-dashed"},
	{Name: "Todo", Slug: "todo", Category: "todo", Color: "blue", Icon: "circle"},
	{Name: "In Progress", Slug: "in-progress", Category: "in_progress", Color: "amber", Icon: "circle-dot"},
	{Name: "In Review", Slug: "in-review", Category: "in_progress", Color: "teal", Icon: "circle-ellipsis"},
	{Name: "Done", Slug: "done", Category: "done", Color: "green", Icon: "circle-check"},
}

// The first standard type is the default for new issues.
var defaultTypes = []IssueType{
	{Name: "Epic", Icon: "zap", Level: "epic"},
	{Name: "Task", Icon: "square-check", Level: "standard"},
	{Name: "Story", Icon: "bookmark", Level: "standard"},
	{Name: "Bug", Icon: "bug", Level: "standard"},
	{Name: "Subtask", Icon: "list-tree", Level: "subtask"},
}

// addLeads gives a new project its first members. An agent has at most the access
// of its owner, so both lead it.
func addLeads(ctx context.Context, q *store.Q, projectID string, a Actor) error {
	return q.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role)
		SELECT CAST(? AS TEXT), o.id, 'lead' FROM users u JOIN users o ON o.id IN (COALESCE(u.program_of, u.id), u.owner_id) WHERE u.id = ?`, projectID, a.UserID)
}

func (s *Service) CreateProject(ctx context.Context, a Actor, workspaceID string, in ProjectInput) (ProjectDetail, error) {
	return s.createProject(ctx, a, workspaceID, in, "")
}

// createProject makes a project with the settings of the one called from, or without it with
// those that every new one has.
func (s *Service) createProject(ctx context.Context, a Actor, workspaceID string, in ProjectInput, from string) (ProjectDetail, error) {
	if a.outsideConfined() {
		return ProjectDetail{}, errOutsideScope
	}
	now := store.Now()
	p := Project{ID: store.NewID(), WorkspaceID: workspaceID, Visibility: "workspace", Standards: "inherit", Dates: "inherit", ParentDone: parentOff, AgentQuietMinutes: defaultQuietMinutes, AgentsRights: rightsPullRequest, BuildMinutes: defaultBuildMinutes, BuildNetList: true, BuildNetHostsRaw: "[]", AgentsInternet: internetDocs, AgentsFound: foundBacklog, AgentsNewIssues: defaultAgentsNewIssues, AgentsMerge: mergePerson, AgentsMergeReviewed: true, AgentsFollow: followNeeded, AgentsCIAttempts: defaultCIAttempts, AgentsAtOnce: defaultProjectAgentsAtOnce, AgentsAnswer: answerAbove, AgentsPlans: answerPeople, AgentsLeadWatch: true, AgentsRelease: releaseWhoPerson, AgentsReleaseMinutes: defaultReleaseWaitMinutes, AgentsMonthTokens: defaultProjectMonthTokens, AgentsReviewRounds: defaultReviewRounds, CreatedAt: now, UpdatedAt: now}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite); err != nil {
			return err
		}
		if from != "" {
			if err := s.settingsOf(ctx, q, a, from, &p); err != nil {
				return err
			}
		}
		if in.Name == nil {
			return invalid("Project name is required")
		}
		if in.Key != nil && *in.Key == "" {
			in.Key = nil
		}
		if err := in.apply(&p); err != nil {
			return err
		}
		if from == "" && in.AgentsBrowser == nil {
			p.AgentsBrowser = p.AgentsBuild
		}
		if p.Standards != "inherit" {
			// Standards need manage, which keys never have.
			if err := a.Person(); err != nil {
				return err
			}
		}
		if p.Visibility == "public" {
			// So does showing a project to everybody.
			if err := a.Person(); err != nil {
				return err
			}
		}
		if in.PublicReleaseNotes != nil {
			if err := a.Person(); err != nil {
				return err
			}
			if a.Kind != "human" {
				return errForbidden
			}
		}
		if in.AgentText != nil {
			// Agents follow this text, so none of them may write it.
			if err := a.Person(); err != nil {
				return err
			}
		}
		if in.AgentsReviewerID != nil || in.AgentsReviewRounds != nil || in.AgentsInternet != nil || in.AgentsFound != nil || in.AgentsNewIssues != nil || in.AgentsMerge != nil || in.AgentsFollow != nil || in.AgentsStack != nil || in.AgentsCoauthor != nil || in.AgentsAnswer != nil || in.AgentsSide != nil || in.AgentsPlans != nil || in.AgentsRelease != nil || in.AgentsReleaseMinutes != nil || in.AgentsBrowser != nil || in.BuildMinutes != nil || in.BuildSetup != nil || in.BuildNetList != nil || in.BuildNetHosts != nil {
			if err := a.Person(); err != nil {
				return err
			}
		}
		p.followSprints(a, false)
		if in.Key == nil {
			var taken []string
			if err := q.Select(ctx, &taken, `SELECT key FROM projects WHERE workspace_id = ? UNION SELECT key FROM project_keys WHERE workspace_id = ?`, workspaceID, workspaceID); err != nil {
				return err
			}
			p.Key = unique(suggestKey(p.Name), taken)
		}
		if err := claimKey(ctx, q, p); err != nil {
			return err
		}
		var err error
		if p.Rank, err = nextRank(ctx, q, "projects", "workspace_id = ?", workspaceID); err != nil {
			return err
		}
		if err := q.Insert(ctx, "projects", "id, workspace_id, key, name, description, icon, visibility, sprints_enabled, agent_approval, release_auto, agent_quiet_minutes, agent_take_back, agents_run, agents_rights, agents_build, agents_browser, agents_coauthor, build_minutes, build_setup, build_net_list, build_net_hosts, agents_internet, agents_found, agents_new_issues, agents_merge, agents_merge_reviewed, agents_follow, agents_stack, agents_ci_attempts, agents_at_once, agents_answer, agents_side, agents_plans, agents_month_tokens, agents_reviewer_id, agents_reviewer_set_by, agents_review_rounds, parent_done, archive_after_days, sprints_auto, sprints_auto_by, agent_text, standards, dates, dates_since, rank, archived_at, created_at, updated_at",
			p.ID, p.WorkspaceID, p.Key, p.Name, p.Description, p.Icon, p.Visibility, p.SprintsEnabled, p.AgentApproval, p.ReleaseAuto, p.AgentQuietMinutes, p.AgentTakeBack, p.AgentsRun, p.AgentsRights, p.AgentsBuild, p.AgentsBrowser, p.AgentsCoauthor, p.BuildMinutes, p.BuildSetup, p.BuildNetList, p.BuildNetHostsRaw, p.AgentsInternet, p.AgentsFound, p.AgentsNewIssues, p.AgentsMerge, p.AgentsMergeReviewed, p.AgentsFollow, p.AgentsStack, p.AgentsCIAttempts, p.AgentsAtOnce, p.AgentsAnswer, p.AgentsSide, p.AgentsPlans, p.AgentsMonthTokens, p.AgentsReviewerID, p.AgentsReviewerSetBy, p.AgentsReviewRounds, p.ParentDone, p.ArchiveAfterDays, p.SprintsAuto, p.SprintsAutoBy, p.AgentText, p.Standards, p.Dates, p.DatesSince, p.Rank, p.ArchivedAt, now, now); err != nil {
			return orConflict(err, keyTaken)
		}
		if !p.AgentsLeadWatch {
			if err := setProjectLeadWatch(ctx, q, p.ID, false, now); err != nil {
				return err
			}
		}
		if p.AgentsRelease != releaseWhoPerson || p.AgentsReleaseMinutes != defaultReleaseWaitMinutes {
			if err := setProjectReleaseSettings(ctx, q, p.ID, p.AgentsRelease, p.AgentsReleaseMinutes, now); err != nil {
				return err
			}
		}
		if p.PublicReleaseNotes {
			if err := setProjectPublicReleaseNotes(ctx, q, p.ID, true, now); err != nil {
				return err
			}
			if err := s.audit(ctx, q, a, "project.public_release_notes", "project", p.ID, map[string]any{"from": false, "to": true}); err != nil {
				return err
			}
		}
		if err := q.Insert(ctx, "spaces", "id, workspace_id, project_id, name, created_at, updated_at", store.NewID(), workspaceID, p.ID, p.Name, now, now); err != nil {
			return err
		}
		if err := addLeads(ctx, q, p.ID, a); err != nil {
			return err
		}
		if in.AgentsReviewerID != nil {
			revID, setBy, err := s.validateReviewer(ctx, q, a, p.ID, strings.TrimSpace(*in.AgentsReviewerID), canManage)
			if err != nil {
				return err
			}
			p.AgentsReviewerID, p.AgentsReviewerSetBy = revID, setBy
			if err := q.Exec(ctx, `UPDATE projects SET agents_reviewer_id = ?, agents_reviewer_set_by = ? WHERE id = ?`, p.AgentsReviewerID, p.AgentsReviewerSetBy, p.ID); err != nil {
				return err
			}
		}
		if from == "" {
			err = addDefaultWorkflow(ctx, q, p.ID)
		} else {
			err = s.copyParts(ctx, q, a, from, p)
		}
		if err != nil {
			return err
		}
		if p.Visibility == "public" {
			if err := s.audit(ctx, q, a, "project.visibility", "project", p.ID, map[string]any{"from": "", "to": p.Visibility}); err != nil {
				return err
			}
		}
		return s.record(ctx, q, a, projectEvent(p, "project.created"))
	})
	if err != nil {
		return ProjectDetail{}, err
	}
	return s.Project(ctx, a, p.ID)
}

// addDefaultWorkflow gives a new project its statuses and types.
func addDefaultWorkflow(ctx context.Context, q *store.Q, projectID string) error {
	rank := ""
	var err error
	for _, st := range defaultStatuses {
		if rank, err = store.RankBetween(rank, ""); err != nil {
			return err
		}
		if err := q.Insert(ctx, "statuses", statusColumns, store.NewID(), projectID, st.Name, st.Slug, st.Category, st.Color, st.Icon, st.WaitsForPerson, rank); err != nil {
			return err
		}
	}
	rank = ""
	for _, t := range defaultTypes {
		if rank, err = store.RankBetween(rank, ""); err != nil {
			return err
		}
		if err := q.Insert(ctx, "issue_types", typeColumns, store.NewID(), projectID, t.Name, t.Icon, t.Level, nil, rank); err != nil {
			return err
		}
	}
	return nil
}

// lockProject makes changes to a project and to the standards of its workspace
// wait for each other. Workspaces come first and in the same order everywhere,
// so that nobody waits in a circle. It does not check access.
func lockProject(ctx context.Context, q *store.Q, id string, others ...string) error {
	var before, now string
	if err := q.Get(ctx, &before, `SELECT workspace_id FROM projects WHERE id = ?`, id); err != nil {
		if store.NotFound(err) {
			return nil
		}
		return err
	}
	for _, w := range slices.Compact(slices.Sorted(slices.Values(append(others, before)))) {
		if err := q.Lock(ctx, "workspaces", w); err != nil {
			return err
		}
	}
	if err := q.Lock(ctx, "projects", id); err != nil {
		return err
	}
	if err := q.Get(ctx, &now, `SELECT workspace_id FROM projects WHERE id = ?`, id); err != nil {
		return orNotFound(err)
	}
	if now != before {
		return errStale
	}
	return nil
}

// lockWork makes changes to the issues, releases and sprints of projects in one
// workspace go one after another in each project, and keeps the workspace as it is
// until the transaction ends. Call it before anything in the projects is locked:
// ARCHITECTURE.md has the order. It does not check access.
func lockWork(ctx context.Context, q *store.Q, workspaceID string, projectIDs ...string) error {
	if err := q.Share(ctx, "workspaces", workspaceID); err != nil {
		return err
	}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(projectIDs))) {
		if err := q.Lock(ctx, "projects", id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) UpdateProject(ctx context.Context, a Actor, id string, in ProjectInput) (ProjectDetail, error) {
	if a.outsideConfined() {
		return ProjectDetail{}, errOutsideScope
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		// Locked before it is read, because the update writes every column.
		if err := lockProject(ctx, q, id); err != nil {
			return err
		}
		need := canManage
		if in.onlyIdleHold() || (a.KeyID != "" && in.onlyDetails()) {
			need = canWrite
		}
		acc, err := s.anyProject(ctx, q, a, id, need)
		if err != nil {
			return err
		}
		var holdAgentOwner string
		var holdIsAgent bool
		if in.onlyIdleHold() {
			if holdAgentOwner, holdIsAgent, err = checkTeamIdleHoldAccess(ctx, q, a, id, acc.Level); err != nil {
				return err
			}
		} else if acc.Level < canManage {
			return errForbidden
		} else if in.TeamIdleHold != nil {
			if holdAgentOwner, holdIsAgent, err = checkTeamIdleHoldAccess(ctx, q, a, id, acc.Level); err != nil {
				return err
			}
		}
		p := acc.Project
		if p.ArchivedAt != nil && (in.Archived == nil || *in.Archived) {
			return fail(409, "archived", "The project is archived")
		}
		if err := in.apply(&p); err != nil {
			return err
		}
		if in.PublicReleaseNotes != nil {
			if err := a.Person(); err != nil {
				return err
			}
			if a.Kind != "human" {
				return errForbidden
			}
		}
		if in.AgentsReviewerID != nil || in.AgentsReviewRounds != nil || in.AgentsInternet != nil || in.AgentsNewIssues != nil || in.AgentsMerge != nil || in.AgentsCoauthor != nil || in.AgentsAnswer != nil || in.AgentsSide != nil || in.AgentsPlans != nil || in.AgentsRelease != nil || in.AgentsReleaseMinutes != nil || in.AgentsBrowser != nil || in.BuildMinutes != nil || in.BuildSetup != nil || in.BuildNetList != nil || in.BuildNetHosts != nil {
			if err := a.Person(); err != nil {
				return err
			}
		}
		if in.AgentsReviewerID != nil {
			revID, setBy, err := s.validateReviewer(ctx, q, a, p.ID, strings.TrimSpace(*in.AgentsReviewerID), acc.Level)
			if err != nil {
				return err
			}
			p.AgentsReviewerID, p.AgentsReviewerSetBy = revID, setBy
		}
		if in.AfterID != nil {
			if p.Rank, err = rankAfter(ctx, q, "projects", id, *in.AfterID, "workspace_id = ?", p.WorkspaceID); err != nil {
				return err
			}
		}
		before := acc.Project
		p.followSprints(a, before.SprintsAuto)
		checked, err := standardsHold(ctx, q, id)
		if err != nil {
			return err
		}
		e := projectEvent(p, "project.updated")
		var events changes
		events.add(e, "key", before.Key, p.Key)
		events.add(e, "name", before.Name, p.Name)
		events.addText(e, "description", before.Description, p.Description)
		events.add(e, "icon", before.Icon, p.Icon)
		events.add(e, "visibility", before.Visibility, p.Visibility)
		events.add(e, "sprints_enabled", strconv.FormatBool(before.SprintsEnabled), strconv.FormatBool(p.SprintsEnabled))
		events.add(e, "agent_approval", strconv.FormatBool(before.AgentApproval), strconv.FormatBool(p.AgentApproval))
		events.add(e, "release_auto", strconv.FormatBool(before.ReleaseAuto), strconv.FormatBool(p.ReleaseAuto))
		events.add(e, "public_release_notes", strconv.FormatBool(before.PublicReleaseNotes), strconv.FormatBool(p.PublicReleaseNotes))
		events.addText(e, "agent_text", before.AgentText, p.AgentText)
		events.add(e, "agent_quiet_minutes", strconv.FormatInt(before.AgentQuietMinutes, 10), strconv.FormatInt(p.AgentQuietMinutes, 10))
		events.add(e, "agent_take_back", strconv.FormatBool(before.AgentTakeBack), strconv.FormatBool(p.AgentTakeBack))
		events.add(e, "agents_run", strconv.FormatBool(before.AgentsRun), strconv.FormatBool(p.AgentsRun))
		events.add(e, "agents_rights", before.AgentsRights, p.AgentsRights)
		if !before.AgentsBuild && p.AgentsBuild && in.AgentsBrowser == nil {
			p.AgentsBrowser = true
		}
		events.add(e, "agents_build", strconv.FormatBool(before.AgentsBuild), strconv.FormatBool(p.AgentsBuild))
		events.add(e, "agents_browser", strconv.FormatBool(before.AgentsBrowser), strconv.FormatBool(p.AgentsBrowser))
		events.add(e, "agents_coauthor", strconv.FormatBool(before.AgentsCoauthor), strconv.FormatBool(p.AgentsCoauthor))
		events.add(e, "build_minutes", strconv.FormatInt(before.BuildMinutes, 10), strconv.FormatInt(p.BuildMinutes, 10))
		events.addText(e, "build_setup", before.BuildSetup, p.BuildSetup)
		events.add(e, "build_net_list", strconv.FormatBool(before.BuildNetList), strconv.FormatBool(p.BuildNetList))
		events.addText(e, "build_net_hosts", before.BuildNetHostsRaw, p.BuildNetHostsRaw)
		events.add(e, "agents_internet", before.AgentsInternet, p.AgentsInternet)
		events.add(e, "agents_found", before.AgentsFound, p.AgentsFound)
		events.add(e, "agents_new_issues", strconv.FormatInt(before.AgentsNewIssues, 10), strconv.FormatInt(p.AgentsNewIssues, 10))
		events.add(e, "agents_merge", before.AgentsMerge, p.AgentsMerge)
		events.add(e, "agents_follow", before.AgentsFollow, p.AgentsFollow)
		events.add(e, "agents_stack", strconv.FormatBool(before.AgentsStack), strconv.FormatBool(p.AgentsStack))
		events.add(e, "agents_ci_attempts", strconv.FormatInt(before.AgentsCIAttempts, 10), strconv.FormatInt(p.AgentsCIAttempts, 10))
		events.add(e, "agents_at_once", strconv.FormatInt(before.AgentsAtOnce, 10), strconv.FormatInt(p.AgentsAtOnce, 10))
		events.add(e, "agents_answer", before.AgentsAnswer, p.AgentsAnswer)
		events.add(e, "agents_side", strconv.FormatBool(before.AgentsSide), strconv.FormatBool(p.AgentsSide))
		events.add(e, "agents_plans", before.AgentsPlans, p.AgentsPlans)
		events.add(e, "agents_lead_watch", strconv.FormatBool(before.AgentsLeadWatch), strconv.FormatBool(p.AgentsLeadWatch))
		events.add(e, "agents_release", before.AgentsRelease, p.AgentsRelease)
		events.add(e, "agents_release_minutes", strconv.FormatInt(before.AgentsReleaseMinutes, 10), strconv.FormatInt(p.AgentsReleaseMinutes, 10))
		events.add(e, "agents_month_tokens", strconv.FormatInt(before.AgentsMonthTokens, 10), strconv.FormatInt(p.AgentsMonthTokens, 10))
		events.add(e, "agents_reviewer_id", deref(before.AgentsReviewerID), deref(p.AgentsReviewerID))
		events.add(e, "agents_review_rounds", strconv.FormatInt(before.AgentsReviewRounds, 10), strconv.FormatInt(p.AgentsReviewRounds, 10))
		events.add(e, "parent_done", before.ParentDone, p.ParentDone)
		events.add(e, "archive_after_days", strconv.FormatInt(before.ArchiveAfterDays, 10), strconv.FormatInt(p.ArchiveAfterDays, 10))
		events.add(e, "sprints_auto", strconv.FormatBool(before.SprintsAuto), strconv.FormatBool(p.SprintsAuto))
		events.add(e, "standards", before.Standards, p.Standards)
		events.add(e, "archived_at", timeText(before.ArchivedAt), timeText(p.ArchivedAt))
		if p.Rank != before.Rank {
			events = append(events, e.changed("after_id", nil, optional(*in.AfterID)))
		}
		var holdOld, holdNew string
		var holdChanged bool
		if in.TeamIdleHold != nil {
			holdOld, holdNew, holdChanged, err = s.applyTeamIdleHold(ctx, q, a, id, *in.TeamIdleHold, holdAgentOwner, holdIsAgent)
			if err != nil {
				return err
			}
			if holdChanged {
				events = append(events, e.changed("team_idle_hold", optional(holdOld), optional(holdNew)))
			}
		}
		if len(events) == 0 {
			return nil
		}
		if in.onlyIdleHold() {
			return s.record(ctx, q, a, events...)
		}
		saw, err := s.audience(ctx, q, p.WorkspaceID, id)
		if err != nil {
			return err
		}
		if p.Key != before.Key {
			if err := claimKey(ctx, q, p); err != nil {
				return err
			}
			if err := q.Exec(ctx, `DELETE FROM project_keys WHERE workspace_id = ? AND key = ?`, p.WorkspaceID, p.Key); err != nil {
				return err
			}
			if err := q.Insert(ctx, "project_keys", "workspace_id, key, project_id", p.WorkspaceID, before.Key, id); err != nil {
				return err
			}
		}
		now := store.Now()
		if err := q.Exec(ctx, `UPDATE projects SET key = ?, name = ?, description = ?, icon = ?, visibility = ?, sprints_enabled = ?, agent_approval = ?,
			release_auto = ?, agent_quiet_minutes = ?, agent_take_back = ?, agents_run = ?, agents_rights = ?, agents_build = ?, agents_browser = ?, agents_coauthor = ?, build_minutes = ?, build_setup = ?, build_net_list = ?, build_net_hosts = ?, agents_internet = ?, agents_found = ?, agents_new_issues = ?, agents_merge = ?, agents_follow = ?, agents_stack = ?, agents_ci_attempts = ?, agents_at_once = ?, agents_answer = ?, agents_side = ?, agents_plans = ?, agents_month_tokens = ?, agents_reviewer_id = ?, agents_reviewer_set_by = ?, agents_review_rounds = ?, parent_done = ?, archive_after_days = ?, sprints_auto = ?, sprints_auto_by = ?,
			agent_text = ?, standards = ?, rank = ?, archived_at = ?, updated_at = ? WHERE id = ?`,
			p.Key, p.Name, p.Description, p.Icon, p.Visibility, p.SprintsEnabled, p.AgentApproval, p.ReleaseAuto, p.AgentQuietMinutes, p.AgentTakeBack, p.AgentsRun, p.AgentsRights, p.AgentsBuild, p.AgentsBrowser, p.AgentsCoauthor, p.BuildMinutes, p.BuildSetup, p.BuildNetList, p.BuildNetHostsRaw, p.AgentsInternet, p.AgentsFound, p.AgentsNewIssues, p.AgentsMerge, p.AgentsFollow, p.AgentsStack, p.AgentsCIAttempts, p.AgentsAtOnce, p.AgentsAnswer, p.AgentsSide, p.AgentsPlans, p.AgentsMonthTokens, p.AgentsReviewerID, p.AgentsReviewerSetBy, p.AgentsReviewRounds, p.ParentDone, p.ArchiveAfterDays, p.SprintsAuto, p.SprintsAutoBy,
			p.AgentText, p.Standards, p.Rank, p.ArchivedAt, now, id); err != nil {
			return orConflict(err, keyTaken)
		}
		if p.AgentsLeadWatch != before.AgentsLeadWatch {
			if err := setProjectLeadWatch(ctx, q, id, p.AgentsLeadWatch, now); err != nil {
				return err
			}
		}
		if p.AgentsRelease != before.AgentsRelease || p.AgentsReleaseMinutes != before.AgentsReleaseMinutes {
			if err := setProjectReleaseSettings(ctx, q, id, p.AgentsRelease, p.AgentsReleaseMinutes, now); err != nil {
				return err
			}
			if before.AgentsRelease == releaseWhoTopAgent && p.AgentsRelease != releaseWhoTopAgent {
				if err := s.cancelProjectReleaseTags(ctx, q, p, "setting_off", "Release tagging by the top agent was switched off", s.clock().UnixMilli()); err != nil {
					return err
				}
			}
		}
		if p.PublicReleaseNotes != before.PublicReleaseNotes {
			if err := setProjectPublicReleaseNotes(ctx, q, id, p.PublicReleaseNotes, now); err != nil {
				return err
			}
			if err := s.audit(ctx, q, a, "project.public_release_notes", "project", id, map[string]any{"from": before.PublicReleaseNotes, "to": p.PublicReleaseNotes}); err != nil {
				return err
			}
		}
		if p.AgentsMonthTokens != before.AgentsMonthTokens && (p.AgentsMonthTokens == 0 || (before.AgentsMonthTokens > 0 && p.AgentsMonthTokens > before.AgentsMonthTokens)) {
			if err := s.wakeProjectLimitJobs(ctx, q, id); err != nil {
				return err
			}
		}
		if p.AgentsAtOnce > before.AgentsAtOnce {
			if err := s.wakeProjectAtOnceJobs(ctx, q, id); err != nil {
				return err
			}
		}
		if deref(p.AgentsReviewerID) != deref(before.AgentsReviewerID) {
			keep := ""
			if p.AgentsReviewerID != nil && *p.AgentsReviewerID != "" {
				var err error
				if keep, err = mainAgent(ctx, q, *p.AgentsReviewerID); err != nil {
					return err
				}
			}
			if err := clearProjectReviewWakes(ctx, q, id, keep); err != nil {
				return err
			}
		}
		if p.AgentsReviewRounds > before.AgentsReviewRounds {
			if err := s.wakeProjectReviewLimitIssues(ctx, q, p); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `UPDATE spaces SET name = ?, updated_at = ? WHERE project_id = ? AND name <> ?`, p.Name, now, id, p.Name); err != nil {
			return err
		}
		if p.Standards != before.Standards {
			if !checked {
				if err := beginStandards(ctx, q, "id = ?", id); err != nil {
					return err
				}
			}
			if err := markProject(ctx, q, id); err != nil {
				return err
			}
		}
		if before.ArchivedAt == nil && p.ArchivedAt != nil {
			if err := clearProjectReviewWakes(ctx, q, id, ""); err != nil {
				return err
			}
			if err := s.stopIssueTimers(ctx, q, a, "issue_id IN (SELECT id FROM issues WHERE project_id = ?)", id); err != nil {
				return err
			}
			if err := s.stopJobsOfProject(ctx, q, a, id, jobCanceled, "The project was archived"); err != nil {
				return err
			}
		} else if before.AgentsRun && !p.AgentsRun {
			if err := clearProjectReviewWakes(ctx, q, id, ""); err != nil {
				return err
			}
			if err := s.stopJobsOfProject(ctx, q, a, id, jobCanceled, "Automatic agent runs were turned off"); err != nil {
				return err
			}
		}
		if p.Visibility != before.Visibility {
			if err := s.audit(ctx, q, a, "project.visibility", "project", id, map[string]any{"from": before.Visibility, "to": p.Visibility}); err != nil {
				return err
			}
			if err := s.cancelInaccessibleJobs(ctx, q, a, "j.project_id = ?", id); err != nil {
				return err
			}
			if err := removeInaccessibleTeamNodes(ctx, q, "n.project_id = ?", id); err != nil {
				return err
			}
			if err := s.disconnectLost(ctx, q, p, saw); err != nil {
				return err
			}
		}
		return s.record(ctx, q, a, events...)
	})
	if err != nil {
		return ProjectDetail{}, err
	}
	return s.Project(ctx, a, id)
}

func timeText(t *int64) string {
	if t == nil {
		return ""
	}
	return strconv.FormatInt(*t, 10)
}

// disconnectLost closes the live connections of those in saw who cannot see the
// project any more. Their browsers connect again and load what is left.
func (s *Service) disconnectLost(ctx context.Context, q *store.Q, p Project, saw map[string]bool) error {
	see, err := s.audience(ctx, q, p.WorkspaceID, p.ID)
	if err != nil {
		return err
	}
	for id := range saw {
		if !see[id] {
			q.AfterCommit(func() { s.Live.Disconnect(id) })
		}
	}
	return nil
}

func (s *Service) DeleteProject(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, id); err != nil {
			return err
		}
		acc, err := s.anyProject(ctx, q, a, id, canManage)
		if err != nil {
			return err
		}
		// Announced before the delete, while the audience is still known.
		if err := s.announce(ctx, q, a, projectEvent(acc.Project, "project.deleted")); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "project.deleted", "project", id, map[string]any{"key": acc.Project.Key, "name": acc.Project.Name}); err != nil {
			return err
		}
		if err := s.stopJobsOfProject(ctx, q, a, id, jobCanceled, "The project was deleted"); err != nil {
			return err
		}
		// Pages that moved to another wiki lose their template with the project.
		if err := q.Exec(ctx, `UPDATE pages SET standard_missing = NULL WHERE template_id IN (SELECT id FROM page_templates WHERE project_id = ?)`, id); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM projects WHERE id = ?`, id)
	})
}

type MoveProjectInput struct {
	WorkspaceID string  `json:"workspace_id"`
	Key         *string `json:"key,omitempty" doc:"Needed when the key is taken there"`
}

type MovedProject struct {
	Project ProjectDetail `json:"project"`
	// Unassigned counts the issues that lost their assignee.
	Unassigned int `json:"unassigned"`
	// Dropped lists settings, links, or people that could not move to the target workspace.
	Dropped []string `json:"dropped,omitempty"`
}

// MoveProject takes a project with its wiki, files, history, filters, templates
// and own standards to another workspace. People and webhooks that do not fit there are
// left behind.
func (s *Service) MoveProject(ctx context.Context, a Actor, id string, in MoveProjectInput) (MovedProject, error) {
	var out MovedProject
	if a.outsideConfined() {
		return out, errOutsideScope
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		// Locked before it is read, because its old key and workspace are used below.
		if err := lockProject(ctx, q, id, in.WorkspaceID); err != nil {
			return err
		}
		acc, err := s.project(ctx, q, a, id, canManage)
		if err != nil {
			return err
		}
		role, err := s.workspaceRole(ctx, q, a, in.WorkspaceID, canWrite)
		if err != nil {
			return err
		}
		from, p := acc.Project, acc.Project
		checked, err := standardsHold(ctx, q, id)
		if err != nil {
			return err
		}
		// Issues that were not new for the old workspace are not for the next one.
		since := store.Now()
		var asked *int64
		if err := q.Get(ctx, &asked, `SELECT `+datesFromSQL+` FROM projects p WHERE p.id = ?`, id); err != nil {
			return err
		}
		if asked != nil {
			since = *asked
		}
		if from.WorkspaceID == in.WorkspaceID {
			return invalid("The project is already in this workspace")
		}
		if workspaceLevel(role) < canManage {
			// Importing it there would credit nobody else either.
			var vouched bool
			if err := q.Get(ctx, &vouched, `SELECT vouched FROM spaces WHERE project_id = ?`, id); err != nil {
				return err
			}
			if vouched {
				return fail(403, "imported_work", "An import credited other people with work in this project, so moving it needs someone who manages both workspaces")
			}
		}
		p.WorkspaceID = in.WorkspaceID
		if deref(in.Key) != "" {
			if p.Key, err = projectKey(*in.Key); err != nil {
				return err
			}
		}
		if err := claimKey(ctx, q, p); err != nil {
			return err
		}
		if p.Rank, err = nextRank(ctx, q, "projects", "workspace_id = ?", p.WorkspaceID); err != nil {
			return err
		}
		saw, err := s.audience(ctx, q, from.WorkspaceID, id)
		if err != nil {
			return err
		}
		if err := moveLabels(ctx, q, id, from.WorkspaceID, p.WorkspaceID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE projects SET workspace_id = ?, key = ?, rank = ?, dates_since = ?, updated_at = ? WHERE id = ?`,
			p.WorkspaceID, p.Key, p.Rank, since, store.Now(), id); err != nil {
			return orConflict(err, keyTaken)
		}
		var droppedRepos, droppedWebhooks, droppedMembers int
		if err := q.Get(ctx, &droppedRepos, `SELECT COUNT(*) FROM project_repos WHERE project_id = ? AND enabled`, id); err != nil {
			return err
		}
		if err := q.Get(ctx, &droppedWebhooks, `SELECT COUNT(*) FROM webhooks WHERE project_id = ? AND agent_id IS NOT NULL AND agent_id NOT IN (SELECT user_id FROM workspace_members WHERE workspace_id = ?)`, id, p.WorkspaceID); err != nil {
			return err
		}
		if err := q.Get(ctx, &droppedMembers, `SELECT COUNT(*) FROM project_members WHERE project_id = ? AND user_id NOT IN (SELECT user_id FROM workspace_members WHERE workspace_id = ?)`, id, p.WorkspaceID); err != nil {
			return err
		}
		for _, step := range []struct {
			query string
			args  []any
		}{
			{`UPDATE spaces SET workspace_id = ? WHERE project_id = ?`, []any{p.WorkspaceID, id}},
			{`UPDATE files SET workspace_id = ? WHERE issue_id IN (SELECT id FROM issues WHERE project_id = ?)`, []any{p.WorkspaceID, id}},
			{`UPDATE files SET workspace_id = ? WHERE page_id IN (SELECT pg.id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ?)`, []any{p.WorkspaceID, id}},
			{`UPDATE files SET workspace_id = ? WHERE template_id IN (SELECT id FROM page_templates WHERE project_id = ?)`, []any{p.WorkspaceID, id}},
			{`UPDATE files SET workspace_id = ? WHERE standard_id IN (SELECT st.id FROM issue_standards st JOIN issue_types t ON t.id = st.type_id WHERE t.project_id = ?)`,
				[]any{p.WorkspaceID, id}},
			// Pages of other wikis lose the templates that leave.
			{`UPDATE pages SET template_id = NULL, standard_missing = NULL WHERE template_id IN (SELECT id FROM page_templates WHERE project_id = ?)
				AND space_id NOT IN (SELECT id FROM spaces WHERE project_id = ?)`, []any{id, id}},
			// Templates that stay are replaced by those with the same name.
			{`UPDATE pages SET template_id = (SELECT n.id FROM page_templates o JOIN page_templates n ON LOWER(n.name) = LOWER(o.name)
					WHERE o.id = pages.template_id AND n.workspace_id = ? AND n.project_id IS NULL ORDER BY n.rank, n.id LIMIT 1)
				WHERE template_id IS NOT NULL AND space_id IN (SELECT id FROM spaces WHERE project_id = ?)
				AND template_id NOT IN (SELECT id FROM page_templates WHERE project_id = ?)`, []any{p.WorkspaceID, id, id}},
			// A page and the one that replaces it belong to one workspace.
			{`UPDATE pages SET replaced_by = NULL WHERE replaced_by IS NOT NULL
				AND (space_id IN (SELECT id FROM spaces WHERE project_id = ?)) <> (replaced_by IN (SELECT pg.id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ?))`,
				[]any{id, id}},
			{`UPDATE events SET workspace_id = ? WHERE project_id = ?`, []any{p.WorkspaceID, id}},
			// The account that reads the repository belongs to the old workspace.
			{`UPDATE project_repos SET ` + endConnection + ` WHERE project_id = ? AND enabled`, []any{id}},
			{`UPDATE search_documents SET workspace_id = ? WHERE project_id = ?`, []any{p.WorkspaceID, id}},
			{`UPDATE page_templates SET workspace_id = ? WHERE project_id = ?`, []any{p.WorkspaceID, id}},
			{`UPDATE saved_filters SET workspace_id = ? WHERE project_id = ?`, []any{p.WorkspaceID, id}},
			{`DELETE FROM webhooks WHERE project_id = ? AND agent_id IS NOT NULL AND agent_id NOT IN (SELECT user_id FROM workspace_members WHERE workspace_id = ?)`, []any{id, p.WorkspaceID}},
			{`UPDATE webhooks SET workspace_id = ? WHERE project_id = ?`, []any{p.WorkspaceID, id}},
			// Former keys come along, unless another project has them there.
			{`DELETE FROM project_keys WHERE project_id = ? AND (key = ? OR key IN (SELECT key FROM projects WHERE workspace_id = ?)
				OR key IN (SELECT k.key FROM project_keys k WHERE k.workspace_id = ?))`, []any{id, p.Key, p.WorkspaceID, p.WorkspaceID}},
			{`UPDATE project_keys SET workspace_id = ? WHERE project_id = ?`, []any{p.WorkspaceID, id}},
			{`DELETE FROM project_members WHERE project_id = ? AND user_id NOT IN (SELECT user_id FROM workspace_members WHERE workspace_id = ?)`, []any{id, p.WorkspaceID}},
			// Whoever moves a project keeps managing it.
			{`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'lead') ON CONFLICT (project_id, user_id) DO UPDATE SET role = 'lead'`, []any{id, a.UserID}},
		} {
			if err := q.Exec(ctx, step.query, step.args...); err != nil {
				return err
			}
		}
		if p.Key != from.Key {
			if err := q.Exec(ctx, `INSERT INTO project_keys (workspace_id, key, project_id) SELECT CAST(? AS TEXT), CAST(? AS TEXT), id FROM projects
				WHERE id = ? AND NOT EXISTS (SELECT 1 FROM projects o WHERE o.workspace_id = ? AND o.key = ?) ON CONFLICT DO NOTHING`,
				p.WorkspaceID, from.Key, id, p.WorkspaceID, from.Key); err != nil {
				return err
			}
		}
		see, err := s.audience(ctx, q, p.WorkspaceID, id)
		if err != nil {
			return err
		}
		if out.Unassigned, err = s.unassignOthers(ctx, q, a, p, see); err != nil {
			return err
		}
		var jobsBefore, nodesBefore int
		if err := q.Get(ctx, &jobsBefore, `SELECT COUNT(*) FROM agent_jobs WHERE project_id = ? AND state IN ('queued', 'running', 'waiting')`, id); err != nil {
			return err
		}
		if err := q.Get(ctx, &nodesBefore, `SELECT COUNT(*) FROM team_nodes WHERE project_id = ?`, id); err != nil {
			return err
		}
		if err := s.cancelInaccessibleJobs(ctx, q, a, "j.project_id = ?", id); err != nil {
			return err
		}
		if err := removeInaccessibleTeamNodes(ctx, q, "n.project_id = ?", id); err != nil {
			return err
		}
		var jobsAfter, nodesAfter int
		if err := q.Get(ctx, &jobsAfter, `SELECT COUNT(*) FROM agent_jobs WHERE project_id = ? AND state IN ('queued', 'running', 'waiting')`, id); err != nil {
			return err
		}
		if err := q.Get(ctx, &nodesAfter, `SELECT COUNT(*) FROM team_nodes WHERE project_id = ?`, id); err != nil {
			return err
		}
		if p.AgentsReviewerID != nil && !see[*p.AgentsReviewerID] {
			if err := q.Exec(ctx, `UPDATE projects SET agents_reviewer_id = NULL, agents_reviewer_set_by = NULL WHERE id = ?`, id); err != nil {
				return err
			}
			out.Dropped = append(out.Dropped, "reviewer")
		}
		if droppedMembers > 0 {
			out.Dropped = append(out.Dropped, "members")
		}
		if droppedRepos > 0 {
			out.Dropped = append(out.Dropped, "repos")
		}
		if droppedWebhooks > 0 {
			out.Dropped = append(out.Dropped, "webhooks")
		}
		if jobsBefore > jobsAfter {
			out.Dropped = append(out.Dropped, "jobs")
		}
		if nodesBefore > nodesAfter {
			out.Dropped = append(out.Dropped, "team_nodes")
		}
		if !checked {
			if err := beginStandards(ctx, q, "id = ?", id); err != nil {
				return err
			}
		}
		if err := markProject(ctx, q, id); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "project.moved", "project", id, map[string]any{"from": from.WorkspaceID, "to": p.WorkspaceID}); err != nil {
			return err
		}
		// People of the old workspace learn that the project left.
		gone := projectEvent(from, "project.updated")
		gone.ActorID = &a.UserID
		s.publish(q, gone.message(), saw)
		e := projectEvent(p, "project.updated")
		events := changes{e.changed("workspace_id", &from.WorkspaceID, &p.WorkspaceID)}
		events.add(e, "key", from.Key, p.Key)
		return s.record(ctx, q, a, events...)
	})
	if err != nil {
		return out, err
	}
	out.Project, err = s.Project(ctx, a, id)
	return out, err
}

// moveLabels replaces the labels of a project's issues, pages and templates by those with
// the same name in another workspace, which are made when they are missing.
func moveLabels(ctx context.Context, q *store.Q, projectID, from, to string) error {
	const issues = `SELECT id FROM issues WHERE project_id = ?`
	const pages = `SELECT pg.id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ?`
	var queries []string
	if err := q.Select(ctx, &queries, `SELECT query FROM saved_filters WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	var templates []string
	if err := q.Select(ctx, &templates, `SELECT fields || children FROM issue_templates WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	named := strings.Join(append(queries, templates...), " ")
	var labels, there []Label
	if err := q.Select(ctx, &labels, `SELECT * FROM labels WHERE workspace_id = ?`, from); err != nil {
		return err
	}
	if err := q.Select(ctx, &there, `SELECT * FROM labels WHERE workspace_id = ?`, to); err != nil {
		return err
	}
	var used []string
	if err := q.Select(ctx, &used, `SELECT label_id FROM issue_labels WHERE issue_id IN (`+issues+`)
		UNION SELECT label_id FROM page_labels WHERE page_id IN (`+pages+`)`, projectID, projectID); err != nil {
		return err
	}
	for _, l := range labels {
		if !slices.Contains(used, l.ID) && !strings.Contains(named, l.ID) {
			continue
		}
		next := Label{ID: store.NewID()}
		if i := slices.IndexFunc(there, func(o Label) bool { return o.Name == l.Name }); i >= 0 {
			next = there[i]
		} else if err := q.Insert(ctx, "labels", "id, workspace_id, name, color", next.ID, to, l.Name, l.Color); err != nil {
			return err
		}
		for _, step := range []struct {
			query string
			args  []any
		}{
			{`UPDATE issue_labels SET label_id = ? WHERE label_id = ? AND issue_id IN (` + issues + `)`, []any{next.ID, l.ID, projectID}},
			{`UPDATE page_labels SET label_id = ? WHERE label_id = ? AND page_id IN (` + pages + `)`, []any{next.ID, l.ID, projectID}},
			// The history and saved filters name labels by ID.
			{`UPDATE events SET old_value = REPLACE(old_value, ?, ?), new_value = REPLACE(new_value, ?, ?) WHERE project_id = ? AND field = 'label_ids'`,
				[]any{l.ID, next.ID, l.ID, next.ID, projectID}},
			{`UPDATE saved_filters SET query = REPLACE(query, ?, ?) WHERE project_id = ?`, []any{l.ID, next.ID, projectID}},
			{`UPDATE issue_templates SET fields = REPLACE(fields, ?, ?), children = REPLACE(children, ?, ?) WHERE project_id = ?`,
				[]any{l.ID, next.ID, l.ID, next.ID, projectID}},
		} {
			if err := q.Exec(ctx, step.query, step.args...); err != nil {
				return err
			}
		}
	}
	return nil
}

// unassignOthers takes issues from people without access to their project, and
// ends their watching. Agents give back what they have not finished. The workspace
// must be locked. It returns how many issues lost their assignee.
func (s *Service) unassignOthers(ctx context.Context, q *store.Q, a Actor, p Project, see map[string]bool) (int, error) {
	type held struct {
		ID         string `db:"id"`
		AssigneeID string `db:"assignee_id"`
	}
	lost := func() (out []held, err error) {
		err = q.Select(ctx, &out, `SELECT id, assignee_id FROM issues WHERE project_id = ? AND assignee_id IS NOT NULL ORDER BY id`, p.ID)
		return slices.DeleteFunc(out, func(is held) bool { return see[is.AssigneeID] }), err
	}
	issues, err := lost()
	if err != nil {
		return 0, err
	}
	n, left := len(issues), map[string]bool{}
	for _, is := range issues {
		if left[is.AssigneeID] {
			continue
		}
		left[is.AssigneeID] = true
		if err := s.giveBack(ctx, q, a, "i.project_id = ? AND i.assignee_id = ?", p.ID, is.AssigneeID); err != nil {
			return n, err
		}
	}
	// The rest belongs to people, or is finished.
	if issues, err = lost(); err != nil {
		return n, err
	}
	for _, is := range issues {
		if err := q.Exec(ctx, `UPDATE issues SET assignee_id = NULL, agent_state = NULL, agent_state_at = NULL, agent_seen_at = NULL, claimed_at = NULL, claimed_key_id = NULL,
			updated_at = ? WHERE id = ?`, store.Now(), is.ID); err != nil {
			return n, err
		}
		if err := q.Exec(ctx, `DELETE FROM wake_issue_holders WHERE issue_id = ?`, is.ID); err != nil {
			return n, err
		}
		if err := s.closeQuestionsAndPublish(ctx, q, closedAgentRemoved, "id = ?", is.ID); err != nil {
			return n, err
		}
		if err := followRuns(ctx, q, a, "id = ?", is.ID); err != nil {
			return n, err
		}
		e, err := insertEvent(ctx, q, a, issueEvent(p, is.ID, "issue.updated").changed("assignee_id", &is.AssigneeID, nil))
		if err == nil {
			err = s.collect(ctx, q, a, e)
		}
		if err != nil {
			return n, err
		}
	}
	const subjects = `(issue_id IN (SELECT id FROM issues WHERE project_id = ?)
		OR page_id IN (SELECT pg.id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ?))`
	var watching []string
	if err := q.Select(ctx, &watching, `SELECT DISTINCT user_id FROM watchers WHERE `+subjects, p.ID, p.ID); err != nil {
		return n, err
	}
	for _, id := range watching {
		if !see[id] {
			if err := q.Exec(ctx, `DELETE FROM watchers WHERE user_id = ? AND `+subjects, id, p.ID, p.ID); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

// changeProject runs fn for a project the caller manages and records the events
// fn returns.
func (s *Service) changeProject(ctx context.Context, a Actor, id string, fn func(q *store.Q, p Project) (changes, error)) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, id); err != nil {
			return err
		}
		acc, err := s.project(ctx, q, a, id, canManage)
		if err != nil {
			return err
		}
		events, err := fn(q, acc.Project)
		if err != nil {
			return err
		}
		return s.record(ctx, q, a, events...)
	})
}

func (s *Service) SetProjectMember(ctx context.Context, a Actor, id, userID, role string) (ProjectMember, error) {
	err := s.changeProject(ctx, a, id, func(q *store.Q, p Project) (events changes, err error) {
		if !oneOf(role, "lead", "member", "viewer") {
			return nil, invalid("Unknown role")
		}
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM workspace_members WHERE workspace_id = ? AND user_id = ?`, p.WorkspaceID, userID); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, errNotFound
		}
		if err := notAName(ctx, q, userID, itsRole); err != nil {
			return nil, err
		}
		events = changes{projectEvent(p, "project.updated").changed("members", nil, &userID)}
		if err := q.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, ?)
			ON CONFLICT (project_id, user_id) DO UPDATE SET role = excluded.role`, id, userID, role); err != nil {
			return nil, err
		}
		if err := s.cancelInaccessibleJobs(ctx, q, a, "j.project_id = ?", id); err != nil {
			return nil, err
		}
		if err := removeInaccessibleTeamNodes(ctx, q, "n.project_id = ?", id); err != nil {
			return nil, err
		}
		return events, nil
	})
	return ProjectMember{UserID: userID, Role: role}, err
}

func (s *Service) RemoveProjectMember(ctx context.Context, a Actor, id, userID string) error {
	return s.changeProject(ctx, a, id, func(q *store.Q, p Project) (events changes, err error) {
		saw, err := s.audience(ctx, q, p.WorkspaceID, id)
		if err != nil {
			return nil, err
		}
		n, err := q.ExecN(ctx, `DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, id, userID)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, errNotFound
		}
		if err := s.cancelInaccessibleJobs(ctx, q, a, "j.project_id = ?", id); err != nil {
			return nil, err
		}
		if err := removeInaccessibleTeamNodes(ctx, q, "n.project_id = ?", id); err != nil {
			return nil, err
		}
		events = changes{projectEvent(p, "project.updated").changed("members", &userID, nil)}
		return events, s.disconnectLost(ctx, q, p, saw)
	})
}

// projectOf finds the project of a status, type or other part of a project.
// The caller must still check access to it.
func projectOf(ctx context.Context, q *store.Q, table, id string) (string, error) {
	var projectID string
	err := q.Get(ctx, &projectID, "SELECT project_id FROM "+table+" WHERE id = ?", id)
	return projectID, orNotFound(err)
}

// Statuses

const statusColumns = "id, project_id, name, slug, category, color, icon, waits_for_person, rank"

type StatusInput struct {
	Name     *string `json:"name,omitempty"`
	Category *string `json:"category,omitempty" enum:"backlog,todo,in_progress,done"`
	Color    *string `json:"color,omitempty"`
	Icon     *string `json:"icon,omitempty"`
	AfterID  *string `json:"after_id,omitempty"`

	WaitsForPerson *bool `json:"waits_for_person,omitempty" doc:"Issues with this status need somebody to go on. Not for the category done"`
}

func (in StatusInput) apply(st *Status) (err error) {
	if in.Name != nil {
		if st.Name, err = line("Status name", *in.Name, 1, 40); err != nil {
			return err
		}
	}
	if in.Category != nil {
		if !oneOf(*in.Category, "backlog", "todo", "in_progress", "done") {
			return invalid("Unknown category")
		}
		st.Category = *in.Category
	}
	if in.Color != nil {
		if st.Color, err = color(*in.Color); err != nil {
			return err
		}
	}
	if in.Icon != nil {
		if st.Icon, err = iconName(*in.Icon); err != nil {
			return err
		}
	}
	if in.WaitsForPerson != nil {
		if *in.WaitsForPerson && st.Category == "done" {
			return invalid("An issue that is done waits for nobody")
		}
		st.WaitsForPerson = *in.WaitsForPerson
	}
	st.WaitsForPerson = st.WaitsForPerson && st.Category != "done"
	return nil
}

func statusSlug(ctx context.Context, q *store.Q, st Status) (string, error) {
	var taken []string
	err := q.Select(ctx, &taken, `SELECT slug FROM statuses WHERE project_id = ? AND id <> ?`, st.ProjectID, st.ID)
	return unique(firstNonEmpty(slugify(st.Name), "status"), taken), err
}

func (s *Service) CreateStatus(ctx context.Context, a Actor, projectID string, in StatusInput) (Status, error) {
	st := Status{ID: store.NewID(), ProjectID: projectID, Category: "todo", Color: "gray"}
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		if in.Name == nil {
			return e, invalid("Status name is required")
		}
		if err := in.apply(&st); err != nil {
			return e, err
		}
		if st.Slug, err = statusSlug(ctx, q, st); err != nil {
			return e, err
		}
		if in.AfterID == nil {
			// Next to its own kind, so Done stays the last column.
			var after []string
			if err := q.Select(ctx, &after, `SELECT id FROM statuses WHERE project_id = ? AND category = ? ORDER BY rank DESC LIMIT 1`, projectID, st.Category); err != nil {
				return e, err
			}
			if len(after) > 0 {
				in.AfterID = &after[0]
			}
		}
		if in.AfterID == nil {
			st.Rank, err = nextRank(ctx, q, "statuses", "project_id = ?", projectID)
		} else {
			st.Rank, err = rankAfter(ctx, q, "statuses", st.ID, *in.AfterID, "project_id = ?", projectID)
		}
		if err != nil {
			return e, err
		}
		return changes{projectEvent(p, "status.created").changed("", nil, &st.Name)},
			q.Insert(ctx, "statuses", statusColumns, st.ID, st.ProjectID, st.Name, st.Slug, st.Category, st.Color, st.Icon, st.WaitsForPerson, st.Rank)
	})
	return st, err
}

func (s *Service) UpdateStatus(ctx context.Context, a Actor, id string, in StatusInput) (Status, error) {
	var st Status
	projectID, err := projectOf(ctx, s.DB.Q(), "statuses", id)
	if err != nil {
		return st, err
	}
	err = s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		if err := q.Get(ctx, &st, `SELECT * FROM statuses WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		before := st
		if err := in.apply(&st); err != nil {
			return e, err
		}
		if st.Name != before.Name {
			if st.Slug, err = statusSlug(ctx, q, st); err != nil {
				return e, err
			}
		}
		if in.AfterID != nil {
			if st.Rank, err = rankAfter(ctx, q, "statuses", id, *in.AfterID, "project_id = ?", projectID); err != nil {
				return e, err
			}
		}
		if err := q.Exec(ctx, `UPDATE statuses SET name = ?, slug = ?, category = ?, color = ?, icon = ?, waits_for_person = ?, rank = ? WHERE id = ?`,
			st.Name, st.Slug, st.Category, st.Color, st.Icon, st.WaitsForPerson, st.Rank, id); err != nil {
			return e, err
		}
		if st.Category != before.Category {
			if err := openAndDone(ctx, q, projectID); err != nil {
				return e, err
			}
			if err := s.refileIssues(ctx, q, a, p, before, st); err != nil {
				return e, err
			}
		} else if st.WaitsForPerson && !before.WaitsForPerson {
			if err := followRuns(ctx, q, a, "project_id = ? AND status_id = ?", projectID, id); err != nil {
				return e, err
			}
		}
		event := projectEvent(p, "status.updated")
		e.add(event, "name", before.Name, st.Name)
		e.add(event, "category", before.Category, st.Category)
		e.add(event, "color", before.Color, st.Color)
		e.add(event, "icon", before.Icon, st.Icon)
		e.add(event, "waits_for_person", strconv.FormatBool(before.WaitsForPerson), strconv.FormatBool(st.WaitsForPerson))
		if st.Rank != before.Rank {
			e = append(e, event.changed("after_id", nil, optional(*in.AfterID)))
		}
		return e, nil
	})
	return st, err
}

// openAndDone keeps a project usable: issues need somewhere to start and to end.
func openAndDone(ctx context.Context, q *store.Q, projectID string) error {
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(DISTINCT CASE WHEN category = 'done' THEN 1 ELSE 0 END) FROM statuses WHERE project_id = ?`, projectID)
	if err == nil && n < 2 {
		return fail(409, "needed", "A project needs at least one open status and one done status")
	}
	return err
}

// refileIssues puts every issue with status from into status to and brings
// their dates in line with the category, as Issue.enter does for one of them.
func (s *Service) refileIssues(ctx context.Context, q *store.Q, a Actor, p Project, from, to Status) error {
	var issues []struct {
		ID         string  `db:"id"`
		ResolvedAt *int64  `db:"resolved_at"`
		StartDate  *string `db:"start_date"`
	}
	if err := q.Select(ctx, &issues, `SELECT id, resolved_at, start_date FROM issues WHERE project_id = ? AND status_id = ? ORDER BY id`, p.ID, from.ID); err != nil {
		return err
	}
	if to.Category == "done" && from.Category != "done" {
		if err := refileDone(ctx, q, a, p, from.ID); err != nil {
			return err
		}
	}
	var today *string
	if to.Category == inProgress && from.Category != inProgress {
		zone, err := zoneOf(ctx, q, a)
		if err != nil {
			return err
		}
		today = optional(dayIn(s.clock(), zone))
	}
	now := store.Now()
	var resolved any = now
	holder := `agent_state = NULL, agent_state_at = NULL, agent_seen_at = NULL, claimed_at = NULL, claimed_key_id = NULL,`
	if to.Category != "done" {
		resolved, holder = nil, ""
	} else {
		if err := s.closeQuestionsAndPublish(ctx, q, closedIssueFinished, "project_id = ? AND status_id = ?", p.ID, from.ID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM wake_issue_holders WHERE issue_id IN (SELECT id FROM issues WHERE project_id = ? AND status_id = ?)`, p.ID, from.ID); err != nil {
			return err
		}
	}
	if err := q.Exec(ctx, `UPDATE issues SET status_id = ?, resolved_at = CASE WHEN resolved_at IS NOT NULL AND ? = 'done' THEN resolved_at ELSE ? END,
		`+holder+` start_date = COALESCE(start_date, ?), updated_at = ? WHERE project_id = ? AND status_id = ?`,
		to.ID, to.Category, resolved, today, now, p.ID, from.ID); err != nil {
		return err
	}
	if to.Category == "done" {
		for _, is := range issues {
			if is.ResolvedAt == nil {
				if err := s.stopJobsOfIssue(ctx, q, a, is.ID, "", jobCanceled, jobCanceledResolvedDetail); err != nil {
					return err
				}
			}
		}
	}
	if err := followRuns(ctx, q, a, "project_id = ? AND status_id = ?", p.ID, to.ID); err != nil {
		return err
	}
	if from.Category == "backlog" || to.Category == "backlog" || from.Category == "done" || to.Category == "done" {
		for _, is := range issues {
			if err := s.refreshJobWait(ctx, q, is.ID); err != nil {
				return err
			}
			if (is.ResolvedAt == nil) != (to.Category != "done") {
				if err := s.refreshBlockedJobs(ctx, q, is.ID); err != nil {
					return err
				}
			}
		}
	}
	var events []Event
	for _, is := range issues {
		if from.ID != to.ID {
			e := issueEvent(p, is.ID, "issue.updated").changed("status_id", &from.ID, &to.ID)
			e.Quiet = true
			events = append(events, e)
		}
		if kind := resolution(is.ResolvedAt != nil, to.Category == "done"); kind != "" {
			e := issueEvent(p, is.ID, kind)
			e.Quiet = true
			events = append(events, e)
		}
		if today != nil && is.StartDate == nil {
			e := startedEvent(p, is.ID, nil, today)
			e.Quiet = true
			events = append(events, e)
		}
	}
	if today != nil {
		// Some of them lacked nothing but the start.
		if err := markIssues(ctx, q, "i.project_id = ? AND i.status_id = ? AND i.standard_missing IS NOT NULL", p.ID, to.ID); err != nil {
			return err
		}
	}
	return s.record(ctx, q, a, events...)
}

// resolution names the event for a change between open and done.
func resolution(before, after bool) string {
	switch {
	case !before && after:
		return "issue.resolved"
	case before && !after:
		return "issue.reopened"
	}
	return ""
}

func needReplacement(what string) error {
	return fail(409, "in_use", "Issues still use this "+what+". Choose a replacement")
}

// DeleteStatus removes a status. Its issues go to moveTo, which is required
// when there are any.
func (s *Service) DeleteStatus(ctx context.Context, a Actor, id, moveTo string) error {
	projectID, err := projectOf(ctx, s.DB.Q(), "statuses", id)
	if err != nil {
		return err
	}
	return s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		var st, to Status
		if err := q.Get(ctx, &st, `SELECT * FROM statuses WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		if moveTo != "" {
			err := q.Get(ctx, &to, `SELECT * FROM statuses WHERE id = ? AND project_id = ? AND id <> ?`, moveTo, projectID, id)
			if store.NotFound(err) {
				return e, invalid("The replacement must be another status of this project")
			}
			if err != nil {
				return e, err
			}
			if err := s.refileIssues(ctx, q, a, p, st, to); err != nil {
				return e, err
			}
		}
		var used int
		if err := q.Get(ctx, &used, `SELECT COUNT(*) FROM issues WHERE status_id = ?`, id); err != nil {
			return e, err
		}
		if used > 0 {
			return e, needReplacement("status")
		}
		if err := q.Exec(ctx, `DELETE FROM statuses WHERE id = ?`, id); err != nil {
			return e, err
		}
		return changes{projectEvent(p, "status.deleted").changed("", &st.Name, nil)}, openAndDone(ctx, q, projectID)
	})
}

// Issue types

const typeColumns = "id, project_id, name, icon, level, plan_first_at, rank"

type TypeInput struct {
	Name    *string `json:"name,omitempty"`
	Icon    *string `json:"icon,omitempty"`
	Level   *string `json:"level,omitempty" enum:"epic,standard,subtask"`
	AfterID *string `json:"after_id,omitempty"`

	PlanFirst *bool `json:"plan_first,omitempty" doc:"Agents need an approved plan before they hand in or finish an issue of this type. Not for subtasks"`
}

func (in TypeInput) apply(t *IssueType) (err error) {
	if in.Name != nil {
		if t.Name, err = line("Type name", *in.Name, 1, 40); err != nil {
			return err
		}
	}
	if in.Level != nil {
		if !oneOf(*in.Level, "epic", "standard", "subtask") {
			return invalid("Unknown level")
		}
		t.Level = *in.Level
	}
	if in.PlanFirst != nil && *in.PlanFirst != (t.PlanFirstAt != nil) {
		if *in.PlanFirst && t.Level == "subtask" {
			return invalid("The plan of a subtask is that of its parent")
		}
		t.PlanFirstAt = nil
		if *in.PlanFirst {
			now := store.Now()
			t.PlanFirstAt = &now
		}
	}
	if t.Level == "subtask" {
		t.PlanFirstAt = nil
	}
	if in.Icon != nil {
		t.Icon, err = iconName(*in.Icon)
	}
	return err
}

const typeTaken = "This project already has a type with this name"

func (s *Service) CreateType(ctx context.Context, a Actor, projectID string, in TypeInput) (IssueType, error) {
	t := IssueType{ID: store.NewID(), ProjectID: projectID, Level: "standard"}
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		if in.Name == nil {
			return e, invalid("Type name is required")
		}
		if err := in.apply(&t); err != nil {
			return e, err
		}
		if in.AfterID == nil {
			t.Rank, err = nextRank(ctx, q, "issue_types", "project_id = ?", projectID)
		} else {
			t.Rank, err = rankAfter(ctx, q, "issue_types", t.ID, *in.AfterID, "project_id = ?", projectID)
		}
		if err != nil {
			return e, err
		}
		return changes{projectEvent(p, "type.created").changed("", nil, &t.Name)},
			orConflict(q.Insert(ctx, "issue_types", typeColumns, t.ID, projectID, t.Name, t.Icon, t.Level, t.PlanFirstAt, t.Rank), typeTaken)
	})
	return t, err
}

func (s *Service) UpdateType(ctx context.Context, a Actor, id string, in TypeInput) (IssueType, error) {
	var t IssueType
	projectID, err := projectOf(ctx, s.DB.Q(), "issue_types", id)
	if err != nil {
		return t, err
	}
	err = s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		if err := q.Get(ctx, &t, `SELECT * FROM issue_types WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		before := t
		if err := in.apply(&t); err != nil {
			return e, err
		}
		if in.AfterID != nil {
			if t.Rank, err = rankAfter(ctx, q, "issue_types", id, *in.AfterID, "project_id = ?", projectID); err != nil {
				return e, err
			}
		}
		if t.Level != before.Level {
			// Existing issues could break the parent rules of the new level.
			var used int
			if err := q.Get(ctx, &used, `SELECT COUNT(*) FROM issues WHERE type_id = ?`, id); err != nil {
				return e, err
			}
			if used > 0 {
				return e, fail(409, "in_use", "The level cannot change while issues use this type")
			}
		}
		if err := q.Exec(ctx, `UPDATE issue_types SET name = ?, icon = ?, level = ?, plan_first_at = ?, rank = ? WHERE id = ?`, t.Name, t.Icon, t.Level, t.PlanFirstAt, t.Rank, id); err != nil {
			return e, orConflict(err, typeTaken)
		}
		if typeKey(t.Name) != typeKey(before.Name) {
			if err := markIssues(ctx, q, "i.type_id = ?", id); err != nil {
				return e, err
			}
		}
		event := projectEvent(p, "type.updated")
		e.add(event, "name", before.Name, t.Name)
		e.add(event, "icon", before.Icon, t.Icon)
		e.add(event, "level", before.Level, t.Level)
		e.add(event, "plan_first", strconv.FormatBool(before.PlanFirstAt != nil), strconv.FormatBool(t.PlanFirstAt != nil))
		if t.Rank != before.Rank {
			e = append(e, event.changed("after_id", nil, optional(*in.AfterID)))
		}
		return e, hasStandardType(ctx, q, projectID)
	})
	return t, err
}

func hasStandardType(ctx context.Context, q *store.Q, projectID string) error {
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(*) FROM issue_types WHERE project_id = ? AND level = 'standard'`, projectID)
	if err == nil && n == 0 {
		return fail(409, "needed", "A project needs at least one standard type")
	}
	return err
}

// DeleteType removes a type. Its issues get moveTo, a type of the same level,
// which is required when there are any.
func (s *Service) DeleteType(ctx context.Context, a Actor, id, moveTo string) error {
	projectID, err := projectOf(ctx, s.DB.Q(), "issue_types", id)
	if err != nil {
		return err
	}
	return s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		var t IssueType
		if err := q.Get(ctx, &t, `SELECT * FROM issue_types WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		if moveTo != "" {
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM issue_types WHERE id = ? AND project_id = ? AND level = ? AND id <> ?`, moveTo, projectID, t.Level, id); err != nil {
				return e, err
			}
			if n == 0 {
				return e, invalid("The replacement must be another type of the same level in this project")
			}
			var issues []string
			if err := q.Select(ctx, &issues, `SELECT id FROM issues WHERE type_id = ?`, id); err != nil {
				return e, err
			}
			if err := q.Exec(ctx, `UPDATE issues SET type_id = ?, updated_at = ? WHERE type_id = ?`, moveTo, store.Now(), id); err != nil {
				return e, err
			}
			if err := markIssueIDs(ctx, q, issues); err != nil {
				return e, err
			}
			events := make([]Event, len(issues))
			for i, issueID := range issues {
				events[i] = issueEvent(p, issueID, "issue.updated").changed("type_id", &id, &moveTo)
			}
			if err := s.record(ctx, q, a, events...); err != nil {
				return e, err
			}
		}
		var used int
		if err := q.Get(ctx, &used, `SELECT COUNT(*) FROM issues WHERE type_id = ?`, id); err != nil {
			return e, err
		}
		if used > 0 {
			return e, needReplacement("type")
		}
		if err := q.Exec(ctx, `DELETE FROM issue_types WHERE id = ?`, id); err != nil {
			return e, err
		}
		return changes{projectEvent(p, "type.deleted").changed("", &t.Name, nil)}, hasStandardType(ctx, q, projectID)
	})
}

// Transitions

type TransitionInput struct {
	FromStatusID string `json:"from_status_id,omitempty" doc:"Null or empty means any status"`
	ToStatusID   string `json:"to_status_id"`
	MinRole      string `json:"min_role,omitempty" enum:"member,admin"`
}

// SetTransitions replaces the transition rules. An empty list allows every move.
func (s *Service) SetTransitions(ctx context.Context, a Actor, projectID string, in []TransitionInput) ([]Transition, error) {
	out := []Transition{}
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		var statuses []string
		if err := q.Select(ctx, &statuses, `SELECT id FROM statuses WHERE project_id = ?`, projectID); err != nil {
			return e, err
		}
		if err := q.Exec(ctx, `DELETE FROM status_transitions WHERE project_id = ?`, projectID); err != nil {
			return e, err
		}
		seen := map[[2]string]bool{}
		for _, t := range in {
			if t.MinRole == "" {
				t.MinRole = "member"
			}
			if !slices.Contains(statuses, t.ToStatusID) || (t.FromStatusID != "" && !slices.Contains(statuses, t.FromStatusID)) {
				return e, invalid("A transition uses a status that is not in this project")
			}
			if !oneOf(t.MinRole, "member", "admin") {
				return e, invalid("Unknown role")
			}
			move := [2]string{t.FromStatusID, t.ToStatusID}
			if seen[move] {
				return e, invalid("The same transition is listed twice")
			}
			seen[move] = true
			row := Transition{ID: store.NewID(), ProjectID: projectID, FromStatusID: optional(t.FromStatusID), ToStatusID: t.ToStatusID, MinRole: t.MinRole}
			if err := q.Insert(ctx, "status_transitions", "id, project_id, from_status_id, to_status_id, min_role",
				row.ID, projectID, row.FromStatusID, row.ToStatusID, row.MinRole); err != nil {
				return e, err
			}
			out = append(out, row)
		}
		return changes{projectEvent(p, "project.updated").changed("transitions", nil, nil)}, nil
	})
	return out, err
}

// checkTransition fails when the project's rules do not allow the move.
func checkTransition(ctx context.Context, q *store.Q, acc projectAccess, from, to string) error {
	var rules []Transition
	if err := q.Select(ctx, &rules, `SELECT * FROM status_transitions WHERE project_id = ?`, acc.Project.ID); err != nil {
		return err
	}
	for _, r := range rules {
		if r.ToStatusID == to && (r.FromStatusID == nil || *r.FromStatusID == from) && (r.MinRole == "member" || acc.Level >= canManage) {
			return nil
		}
	}
	if len(rules) == 0 {
		return nil
	}
	return fail(409, "transition", "The project's rules do not allow this status change")
}

// Custom fields

// maxOptions keeps the comparisons between options short.
const maxOptions = 500

type FieldInput struct {
	Name         *string   `json:"name,omitempty"`
	Type         *string   `json:"type,omitempty" enum:"text,number,date,checkbox,select,multi_select,user,url"`
	Options      *[]string `json:"options,omitempty"`
	Hidden       *[]string `json:"hidden_options,omitempty" doc:"Options that are not offered any more"`
	DefaultValue any       `json:"default_value,omitempty" doc:"An empty text clears the default"`
	Required     *bool     `json:"required,omitempty"`
	AfterID      *string   `json:"after_id,omitempty"`
}

func projectFields(ctx context.Context, q *store.Q, projectID string) ([]CustomField, error) {
	var out []CustomField
	err := q.Select(ctx, &out, `SELECT * FROM custom_fields WHERE project_id = ? ORDER BY rank, id`, projectID)
	for i := range out {
		out[i].decode()
	}
	return orEmpty(out), err
}

func (f *CustomField) decode() {
	f.Options = orEmpty(fromJSON[[]string](f.OptionsRaw))
	f.Hidden = orEmpty(fromJSON[[]string](f.HiddenRaw))
	f.DefaultValue = nil
	if f.DefaultRaw != nil {
		f.DefaultValue = fromJSON[any](*f.DefaultRaw)
	}
}

func (in FieldInput) apply(f *CustomField) (err error) {
	if in.Name != nil {
		if f.Name, err = line("Field name", *in.Name, 1, 60); err != nil {
			return err
		}
	}
	if in.Options != nil {
		if len(*in.Options) > maxOptions {
			return invalid("A field can have " + strconv.Itoa(maxOptions) + " options")
		}
		f.Options = []string{}
		for _, o := range *in.Options {
			if o, err = text("Option", o, 1, 100); err != nil {
				return err
			}
			if slices.Contains(f.Options, o) {
				return invalid("The option " + QuoteName(o) + " is listed twice")
			}
			f.Options = append(f.Options, o)
		}
	}
	if choice := f.Type == "select" || f.Type == "multi_select"; choice != (len(f.Options) > 0) {
		if choice {
			return invalid("Add at least one option")
		}
		return invalid("Only select fields have options")
	}
	f.OptionsRaw = toJSON(orEmpty(f.Options))
	offered := func(o string) bool { return slices.Contains(f.Options, o) }
	if in.Hidden != nil {
		if len(*in.Hidden) <= maxOptions && !slices.ContainsFunc(*in.Hidden, func(o string) bool { return !offered(o) }) {
			f.Hidden = slices.Compact(slices.Sorted(slices.Values(*in.Hidden)))
		} else {
			return invalid("Only options of the field can be hidden")
		}
	}
	f.Hidden = slices.DeleteFunc(slices.Clone(f.Hidden), func(o string) bool { return !offered(o) })
	f.HiddenRaw = toJSON(orEmpty(f.Hidden))
	if in.DefaultValue != nil {
		f.DefaultRaw = nil
		if !isEmptyValue(in.DefaultValue) {
			f.DefaultRaw = optional(toJSON(in.DefaultValue))
		}
	}
	if in.Required != nil {
		f.Required = *in.Required
	}
	f.decode()
	if f.DefaultRaw == nil {
		return nil
	}
	if o := f.newlyHidden(nil, f.DefaultValue); o != "" {
		return invalid("The default value uses the hidden option " + QuoteName(o))
	}
	return f.check(f.DefaultValue)
}

// newlyHidden returns a hidden option that after uses and before does not.
func (f *CustomField) newlyHidden(before, after any) string {
	options := func(v any) []any {
		if list, ok := v.([]any); ok {
			return list
		}
		return []any{v}
	}
	for _, v := range options(after) {
		if o, ok := v.(string); ok && slices.Contains(f.Hidden, o) && !slices.Contains(options(before), v) {
			return o
		}
	}
	return ""
}

func isEmptyValue(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	}
	return false
}

// check validates a decoded JSON value against the field's type. Whether a user
// exists is checked where values are stored.
func (f *CustomField) check(v any) error {
	ok := false
	str, isText := v.(string)
	switch f.Type {
	case "text":
		ok = isText && len(str) <= 5000
	case "number":
		_, ok = v.(float64)
	case "checkbox":
		_, ok = v.(bool)
	case "date":
		ok = isText && date(f.Name, str) == nil
	case "select":
		ok = isText && slices.Contains(f.Options, str)
	case "multi_select":
		var list []any
		list, ok = v.([]any)
		for _, item := range list {
			o, isText := item.(string)
			ok = ok && isText && slices.Contains(f.Options, o)
		}
	case "user":
		ok = isText
	case "url":
		u, err := url.Parse(str)
		ok = isText && err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(str) <= 2000
	}
	if !ok {
		return invalid(QuoteName(f.Name) + " has a value that does not fit its type")
	}
	return nil
}

const fieldColumns = "id, project_id, name, type, options, hidden_options, default_value, required, rank"

const fieldTaken = "This project already has a field with this name"

func (s *Service) CreateField(ctx context.Context, a Actor, projectID string, in FieldInput) (CustomField, error) {
	f := CustomField{ID: store.NewID(), ProjectID: projectID, Type: deref(in.Type)}
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		if in.Name == nil {
			return e, invalid("Field name is required")
		}
		if !oneOf(f.Type, "text", "number", "date", "checkbox", "select", "multi_select", "user", "url") {
			return e, invalid("Unknown field type")
		}
		if err := in.apply(&f); err != nil {
			return e, err
		}
		if in.AfterID == nil {
			f.Rank, err = nextRank(ctx, q, "custom_fields", "project_id = ?", projectID)
		} else {
			f.Rank, err = rankAfter(ctx, q, "custom_fields", f.ID, *in.AfterID, "project_id = ?", projectID)
		}
		if err != nil {
			return e, err
		}
		if err := s.checkDefaultUser(ctx, q, p, f); err != nil {
			return e, err
		}
		if err := q.Insert(ctx, "custom_fields", fieldColumns,
			f.ID, projectID, f.Name, f.Type, f.OptionsRaw, f.HiddenRaw, f.DefaultRaw, f.Required, f.Rank); err != nil {
			return e, orConflict(err, fieldTaken)
		}
		// The workspace can already ask for a field with this name.
		return changes{projectEvent(p, "field.created").changed("", nil, &f.Name)}, markIssues(ctx, q, "i.project_id = ?", projectID)
	})
	return f, err
}

func (s *Service) UpdateField(ctx context.Context, a Actor, id string, in FieldInput) (CustomField, error) {
	var f CustomField
	projectID, err := projectOf(ctx, s.DB.Q(), "custom_fields", id)
	if err != nil {
		return f, err
	}
	err = s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		if err := q.Get(ctx, &f, `SELECT * FROM custom_fields WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		f.decode()
		before := f
		if in.Type != nil && *in.Type != f.Type {
			return e, invalid("The type of a field cannot change. Create a new field")
		}
		if err := in.apply(&f); err != nil {
			return e, err
		}
		if err := optionsInUse(ctx, q, before, f); err != nil {
			return e, err
		}
		if in.AfterID != nil {
			if f.Rank, err = rankAfter(ctx, q, "custom_fields", id, *in.AfterID, "project_id = ?", projectID); err != nil {
				return e, err
			}
		}
		if deref(f.DefaultRaw) != deref(before.DefaultRaw) {
			if err := s.checkDefaultUser(ctx, q, p, f); err != nil {
				return e, err
			}
		}
		event := projectEvent(p, "field.updated")
		e.add(event, "name", before.Name, f.Name)
		e.add(event, "options", before.OptionsRaw, f.OptionsRaw)
		e.add(event, "hidden_options", before.HiddenRaw, f.HiddenRaw)
		e.add(event, "default_value", deref(before.DefaultRaw), deref(f.DefaultRaw))
		e.add(event, "required", strconv.FormatBool(before.Required), strconv.FormatBool(f.Required))
		if f.Rank != before.Rank {
			e = append(e, event.changed("after_id", nil, optional(*in.AfterID)))
		}
		if err := q.Exec(ctx, `UPDATE custom_fields SET name = ?, options = ?, hidden_options = ?, default_value = ?, required = ?, rank = ? WHERE id = ?`,
			f.Name, f.OptionsRaw, f.HiddenRaw, f.DefaultRaw, f.Required, f.Rank, id); err != nil {
			return e, orConflict(err, fieldTaken)
		}
		if typeKey(f.Name) != typeKey(before.Name) {
			return e, markIssues(ctx, q, "i.project_id = ?", projectID)
		}
		return e, nil
	})
	return f, err
}

// checkDefaultUser makes sure that new issues can get the default of a user field.
func (s *Service) checkDefaultUser(ctx context.Context, q *store.Q, p Project, f CustomField) error {
	id, ok := f.DefaultValue.(string)
	if f.Type != "user" || !ok {
		return nil
	}
	people, err := s.audience(ctx, q, p.WorkspaceID, p.ID)
	if err == nil && !people[id] {
		return invalid(QuoteName(f.Name) + " must be someone with access to this project")
	}
	return err
}

// optionsInUse fails when an option was removed that issues still have.
func optionsInUse(ctx context.Context, q *store.Q, before, after CustomField) error {
	removed := slices.DeleteFunc(slices.Clone(before.Options), func(o string) bool { return slices.Contains(after.Options, o) })
	if len(removed) == 0 {
		return nil
	}
	var values []string
	if err := q.Select(ctx, &values, `SELECT DISTINCT value FROM custom_field_values WHERE field_id = ?`, after.ID); err != nil {
		return err
	}
	for _, raw := range values {
		chosen := []any{fromJSON[any](raw)}
		if list, ok := chosen[0].([]any); ok {
			chosen = list
		}
		for _, o := range removed {
			if slices.Contains(chosen, any(o)) {
				return fail(409, "in_use", "Issues still use the option "+QuoteName(o))
			}
		}
	}
	return nil
}

func (s *Service) DeleteField(ctx context.Context, a Actor, id string) error {
	projectID, err := projectOf(ctx, s.DB.Q(), "custom_fields", id)
	if err != nil {
		return err
	}
	return s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e changes, err error) {
		var name string
		if err := q.Get(ctx, &name, `SELECT name FROM custom_fields WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		if err := q.Exec(ctx, `DELETE FROM custom_fields WHERE id = ?`, id); err != nil {
			return e, err
		}
		return changes{projectEvent(p, "field.deleted").changed("", &name, nil)}, markIssues(ctx, q, "i.project_id = ?", projectID)
	})
}

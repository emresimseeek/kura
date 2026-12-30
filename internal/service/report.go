package service

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// What happened while somebody was away. docs/api.md, "Workspaces", has the rules.

type ReportQuery struct {
	Since     int64  `query:"since" doc:"A time at most 31 days ago: an earlier one counts as that. When not given, since the last visit, and with an API key the last 24 hours"`
	ProjectID string `query:"project_id"`
	PersonID  string `query:"person_id" doc:"Who has an issue, or who finished it"`
}

// Report is what happened in a workspace from one time to another.
type Report struct {
	Since    int64           `json:"since"`
	Until    int64           `json:"until"`
	Projects []ReportProject `json:"projects" doc:"Without those in which nothing happened"`
	Agents   []AgentNeed     `json:"agents" doc:"Runner, program, proposal, and brain items waiting for the caller. Empty for API keys"`
}

type ReportProject struct {
	ProjectID string          `json:"project_id"`
	Released  []ReportRelease `json:"released"`
	Groups    ReportGroups    `json:"groups"`
	// Counts are whole, also when the groups hold only the first of theirs.
	Counts ReportCounts `json:"counts"`
}

type ReportRelease struct {
	ID         string `db:"id" json:"id"`
	Name       string `db:"name" json:"name"`
	ReleasedAt int64  `db:"released_at" json:"released_at"`
}

const (
	maxReportAge = 31 * 24 * time.Hour
	// How many issues a group of a project holds, and all of them together.
	maxReportGroup = 50
	maxReportItems = 300
	// How much of a comment is told, in characters.
	reportWords = 200
)

// ReportGroups has every issue once, in the first group that fits.
type ReportGroups struct {
	Review   []ReportItem `json:"review" doc:"Came into a status that waits for a person"`
	Stuck    []ReportItem `json:"stuck" doc:"Their agent cannot go on, since whenever"`
	Finished []ReportItem `json:"finished"`
	New      []ReportItem `json:"new"`
}

type ReportCounts struct {
	Review   int `json:"review"`
	Stuck    int `json:"stuck"`
	Finished int `json:"finished"`
	New      int `json:"new"`
}

type ReportItem struct {
	ID         string  `json:"id"`
	Key        string  `json:"key"`
	Title      string  `json:"title"`
	StatusID   string  `json:"status_id"`
	AssigneeID *string `json:"assignee_id"`
	// Reason is why an issue is stuck, and empty in the other groups.
	Reason   string `json:"reason" enum:",question,plan,not_started,quiet,stopped,approval,waiting,failed"`
	Detail   string `json:"detail,omitempty"`
	NextStep string `json:"next_step,omitempty"`
	// By is who brought it into its group. Null when Kura or nobody did.
	By      *string        `json:"by"`
	At      int64          `json:"at"`
	Comment *ReportComment `json:"comment" doc:"The last one"`
	// GitHub tells that the title is from there, also in a copy of what a stranger wrote.
	GitHub bool `json:"github" doc:"Whether the title is from GitHub, so that it can be by a stranger"`
}

type ReportComment struct {
	AuthorID  *string `json:"author_id"`
	Imported  *string `json:"imported_name" doc:"The author in an imported file, when author_id is null"`
	Text      string  `json:"text" doc:"Its beginning, in one line"`
	CreatedAt int64   `json:"created_at"`
	// GitHub tells that the text is from there.
	GitHub bool `json:"github"`
	// Automation is the name of the rule that wrote it.
	Automation string `json:"automation,omitempty"`
}

// reportRow is what decides where an issue stands in a report.
type reportRow struct {
	ID         string  `db:"id"`
	ProjectID  string  `db:"project_id"`
	Key        string  `db:"issue_key"`
	Title      string  `db:"title"`
	StatusID   string  `db:"status_id"`
	Waits      bool    `db:"waits_for_person"`
	AssigneeID *string `db:"assignee_id"`
	State      *string `db:"agent_state"`
	StateAt    *int64  `db:"agent_state_at"`
	CreatedAt  int64   `db:"created_at"`
	ResolvedAt *int64  `db:"resolved_at"`
	ArchivedAt *int64  `db:"archived_at"`
	GitHub     bool    `db:"github"`
	// The open question or plan.
	Asked   *string `db:"asked"`
	AskedBy *string `db:"asked_by"`
	AskedAt *int64  `db:"asked_at"`
	// The last change of the status. MovedAt is null when there was none.
	MovedBy     *string `db:"moved_by"`
	MovedAt     *int64  `db:"moved_at"`
	FinishedBy  *string `db:"finished_by"`
	StoppedBy   *string `db:"stopped_by"`
	CreatedBy   *string `db:"created_by"`
	Imported    bool    `db:"imported"`
	JobReason   string  `db:"-"`
	JobDetail   string  `db:"-"`
	JobNextStep string  `db:"-"`
	JobAt       int64   `db:"-"`
}

const (
	groupReview = iota
	groupStuck
	groupFinished
	groupNew
	reportGroups
)

// group is the first group of a report from since on in which the issue fits, or -1, and
// who brought it there, when and why.
func (r reportRow) group(since int64) (group int, reason string, by *string, at int64) {
	if r.ResolvedAt != nil {
		// Also when it is archived, or what tidies up would empty the report.
		if *r.ResolvedAt >= since {
			return groupFinished, "", r.FinishedBy, *r.ResolvedAt
		}
		return -1, "", nil, 0
	}
	if r.ArchivedAt != nil {
		return -1, "", nil, 0
	}
	// A file says how things were already.
	if arrived := cmp.Or(r.MovedAt, &r.CreatedAt); r.Waits && *arrived >= since && (r.MovedAt != nil || !r.Imported) {
		if r.MovedAt == nil {
			return groupReview, "", r.CreatedBy, *arrived
		}
		return groupReview, "", r.MovedBy, *arrived
	}
	stateAt := *cmp.Or(r.StateAt, &r.CreatedAt)
	switch state := deref(r.State); {
	case r.Asked != nil:
		return groupStuck, *r.Asked, r.AskedBy, *r.AskedAt
	case state == agentNeedsApproval:
		return groupStuck, "approval", nil, stateAt
	case state == agentStopped:
		return groupStuck, state, r.StoppedBy, stateAt
	case r.JobReason == "waiting":
		return groupStuck, "waiting", nil, r.JobAt
	case r.JobReason == "failed":
		return groupStuck, "failed", nil, r.JobAt
	case !r.Waits && oneOf(state, agentNotStarted, agentQuiet):
		// Where a person has to look, the agent did its part.
		return groupStuck, state, nil, stateAt
	case r.CreatedAt >= since && !r.Imported:
		return groupNew, "", r.CreatedBy, r.CreatedAt
	}
	return -1, "", nil, 0
}

// Report says what happened in the projects that the caller can read. Those that are
// archived are left out.
func (s *Service) Report(ctx context.Context, a Actor, workspaceID string, in ReportQuery) (Report, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return Report{}, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return Report{}, err
	}
	if in.ProjectID != "" {
		if !slices.Contains(visible, in.ProjectID) {
			return Report{}, errNotFound
		}
		visible = []string{in.ProjectID}
	}
	now := s.clock()
	since := in.Since
	if since == 0 {
		if since, err = lastVisit(ctx, q, a, workspaceID, now); err != nil {
			return Report{}, err
		}
	}
	var allowedIDs []string
	if a.outsideConfined() {
		if _, allowedIDs, err = s.outsideAllowedIssues(ctx, q, a); err != nil {
			return Report{}, err
		}
	}
	out := Report{Since: min(max(since, now.Add(-maxReportAge).UnixMilli()), now.UnixMilli()), Until: now.UnixMilli(), Agents: []AgentNeed{}}
	if out.Projects, err = reportProjects(ctx, q, workspaceID, visible, out.Since, in.PersonID, allowedIDs); err != nil {
		return Report{}, err
	}
	if a.Person() == nil && !a.outsideConfined() {
		if out.Agents, err = agentNeeds(ctx, q, a, visible, in.ProjectID, now.UnixMilli()); err != nil {
			return Report{}, err
		}
	}
	return out, addLastComments(ctx, q, out.Projects)
}

func reportProjects(ctx context.Context, q *store.Q, workspaceID string, visible []string, since int64, personID string, allowedIDs []string) ([]ReportProject, error) {
	var ids []string
	var here filter
	here.in("id", visible)
	if err := q.Select(ctx, &ids, `SELECT id FROM projects WHERE archived_at IS NULL AND `+here.String()+` ORDER BY rank, id`, here.args...); err != nil {
		return nil, err
	}
	all := make([]ReportProject, len(ids))
	at := make(map[string]int, len(ids))
	for i, id := range ids {
		at[id] = i
		all[i] = ReportProject{ProjectID: id, Released: []ReportRelease{},
			Groups: ReportGroups{Review: []ReportItem{}, Stuck: []ReportItem{}, Finished: []ReportItem{}, New: []ReportItem{}}}
	}
	// A release is the work of many.
	if personID == "" && allowedIDs == nil {
		var released []struct {
			ReportRelease
			ProjectID string `db:"project_id"`
		}
		var f filter
		f.in("project_id", ids)
		f.add("state <> 'planned' AND released_at >= ?", since)
		if err := q.Select(ctx, &released, `SELECT id, project_id, name, released_at FROM releases WHERE `+f.String()+` ORDER BY released_at DESC, id`, f.args...); err != nil {
			return nil, err
		}
		for _, r := range released {
			p := &all[at[r.ProjectID]]
			p.Released = append(p.Released, r.ReportRelease)
		}
	}

	rows, err := reportRows(ctx, q, ids, since, allowedIDs)
	if err != nil {
		return nil, err
	}
	var waitIDs, finishedNeedBy, openIDs []string
	needImported := false
	for i := range rows {
		r := &rows[i]
		if r.ResolvedAt != nil {
			if personID != "" && *r.ResolvedAt >= since && deref(r.AssigneeID) != personID {
				finishedNeedBy = append(finishedNeedBy, r.ID)
			}
			continue
		}
		if r.ArchivedAt != nil {
			continue
		}
		openIDs = append(openIDs, r.ID)
		if r.Waits {
			waitIDs = append(waitIDs, r.ID)
			needImported = true
		} else if r.CreatedAt >= since {
			needImported = true
		}
	}
	if len(openIDs) > 0 {
		jobDetails, err := issueJobNeedDetails(ctx, q, openIDs)
		if err != nil {
			return nil, err
		}
		var noNextIDs []string
		for i := range rows {
			if jd, ok := jobDetails[rows[i].ID]; ok {
				rows[i].JobReason = jd.Reason
				rows[i].JobDetail = jd.Detail
				rows[i].JobNextStep = jd.NextStep
				rows[i].JobAt = jd.Since
			}
			if rows[i].ResolvedAt == nil && rows[i].ArchivedAt == nil && rows[i].JobReason != "waiting" {
				noNextIDs = append(noNextIDs, rows[i].ID)
			}
		}
		if len(noNextIDs) > 0 {
			nnDetails, err := escalatedNoNextNeedDetails(ctx, q, noNextIDs)
			if err != nil {
				return nil, err
			}
			for i := range rows {
				if rows[i].JobReason == "waiting" {
					continue
				}
				if nn, ok := nnDetails[rows[i].ID]; ok {
					rows[i].JobReason = "waiting"
					rows[i].JobDetail = nn.Detail
					rows[i].JobNextStep = "Review the issue and decide how to continue"
					rows[i].JobAt = nn.Since
				}
			}
		}
	}
	if len(waitIDs) > 0 {
		moved, err := lastIssueEvents(ctx, q, waitIDs, `field = 'status_id'`)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if ev, ok := moved[rows[i].ID]; ok {
				rows[i].MovedBy = ev.ActorID
				at := ev.CreatedAt
				rows[i].MovedAt = &at
			}
		}
	}
	if needImported {
		var importedIDs []string
		if err := q.Select(ctx, &importedIDs, `SELECT DISTINCT issue_id FROM events WHERE workspace_id = ? AND kind = 'issue.created' AND via = 'import' AND issue_id IS NOT NULL`, workspaceID); err != nil {
			return nil, err
		}
		if len(importedIDs) > 0 {
			imported := make(map[string]bool, len(importedIDs))
			for _, iid := range importedIDs {
				imported[iid] = true
			}
			for i := range rows {
				rows[i].Imported = imported[rows[i].ID]
			}
		}
	}
	if len(finishedNeedBy) > 0 {
		finished, err := lastIssueEvents(ctx, q, finishedNeedBy, `kind = 'issue.resolved'`)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if ev, ok := finished[rows[i].ID]; ok {
				rows[i].FinishedBy = ev.ActorID
			}
		}
	}
	found := make([][reportGroups][]ReportItem, len(ids))
	movedKnown := make(map[string]bool, len(waitIDs))
	for _, r := range rows {
		if r.MovedAt != nil {
			movedKnown[r.ID] = true
		}
		group, reason, by, when := r.group(since)
		if group < 0 || personID != "" && deref(r.AssigneeID) != personID && (group != groupFinished || deref(by) != personID) {
			continue
		}
		detail, nextStep := "", ""
		if group == groupStuck && oneOf(reason, "waiting", "failed") {
			detail, nextStep = r.JobDetail, r.JobNextStep
		}
		list := &found[at[r.ProjectID]][group]
		*list = append(*list, ReportItem{ID: r.ID, Key: r.Key, Title: r.Title, StatusID: r.StatusID, AssigneeID: r.AssigneeID,
			Reason: reason, Detail: detail, NextStep: nextStep, By: by, At: when, GitHub: r.GitHub})
	}
	// What asks for something gets its place before the rest, in all projects.
	left := maxReportItems
	for group := range reportGroups {
		for i := range all {
			items := found[i][group]
			slices.SortFunc(items, func(x, y ReportItem) int {
				// What waits longest is first, and of the rest the newest.
				if group == groupReview || group == groupStuck {
					x, y = y, x
				}
				return cmp.Or(cmp.Compare(y.At, x.At), cmp.Compare(y.ID, x.ID))
			})
			count, list := all[i].place(group)
			*count = len(items)
			shown := items[:min(len(items), maxReportGroup, left)]
			left -= len(shown)
			*list = append(*list, shown...)
		}
	}
	if err := addReportActors(ctx, q, all, movedKnown); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(p ReportProject) bool { return p.Counts == ReportCounts{} && len(p.Released) == 0 }), nil
}

func (p *ReportProject) place(group int) (*int, *[]ReportItem) {
	switch group {
	case groupReview:
		return &p.Counts.Review, &p.Groups.Review
	case groupStuck:
		return &p.Counts.Stuck, &p.Groups.Stuck
	case groupFinished:
		return &p.Counts.Finished, &p.Groups.Finished
	}
	return &p.Counts.New, &p.Groups.New
}

// reportRows loads all issues that can stand in a report. Event actors are
// loaded afterwards only for the items that need them.
func reportRows(ctx context.Context, q *store.Q, projects []string, since int64, allowedIDs []string) ([]reportRow, error) {
	var f filter
	f.in("i.project_id", projects)
	if allowedIDs != nil {
		f.in("i.id", allowedIDs)
	}
	f.add("i.deleted_at IS NULL")
	f.add(`i.resolved_at >= ? OR (i.resolved_at IS NULL AND i.archived_at IS NULL AND (st.waits_for_person OR i.agent_state IS NOT NULL OR x.id IS NOT NULL OR i.created_at >= ? OR `+jobWaitingSQL+` OR `+jobFailedSQL+` OR `+leadNoNextEscalatedSQL+`))`, since, since)
	var rows []reportRow
	return rows, q.Select(ctx, &rows, `SELECT i.id, i.project_id, p.key || '-' || i.number AS issue_key, i.title, i.status_id, st.waits_for_person, i.assignee_id,
			i.agent_state, i.agent_state_at, i.created_at, i.resolved_at, i.archived_at,
			x.kind AS asked, x.asked_by, x.created_at AS asked_at,
			i.outside OR EXISTS (SELECT 1 FROM git_issues gi WHERE gi.issue_id = i.id AND gi.title_from = 'github') AS github
		FROM issues i JOIN projects p ON p.id = i.project_id JOIN statuses st ON st.id = i.status_id
		LEFT JOIN questions x ON x.issue_id = i.id AND x.state = 'open' AND x.holds
		WHERE `+f.String(), f.args...)
}

type eventActor struct {
	IssueID   string  `db:"issue_id"`
	ActorID   *string `db:"actor_id"`
	CreatedAt int64   `db:"created_at"`
}

func lastIssueEvents(ctx context.Context, q *store.Q, ids []string, cond string) (map[string]eventActor, error) {
	out := make(map[string]eventActor, len(ids))
	for chunk := range slices.Chunk(ids, 500) {
		var rows []eventActor
		if err := q.SelectIn(ctx, &rows, `SELECT issue_id, actor_id, created_at FROM events
			WHERE id IN (SELECT MAX(id) FROM events WHERE issue_id IN (?) AND `+cond+` GROUP BY issue_id)`, chunk); err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.IssueID] = r
		}
	}
	return out, nil
}

func addReportActors(ctx context.Context, q *store.Q, projects []ReportProject, movedKnown map[string]bool) error {
	var finished, stopped, created []*ReportItem
	var finishedIDs, stoppedIDs, createdIDs []string
	for i := range projects {
		for n := range projects[i].Groups.Review {
			it := &projects[i].Groups.Review[n]
			if !movedKnown[it.ID] {
				created, createdIDs = append(created, it), append(createdIDs, it.ID)
			}
		}
		for n := range projects[i].Groups.Stuck {
			it := &projects[i].Groups.Stuck[n]
			if it.Reason == agentStopped {
				stopped, stoppedIDs = append(stopped, it), append(stoppedIDs, it.ID)
			}
		}
		for n := range projects[i].Groups.Finished {
			it := &projects[i].Groups.Finished[n]
			if it.By == nil {
				finished, finishedIDs = append(finished, it), append(finishedIDs, it.ID)
			}
		}
		for n := range projects[i].Groups.New {
			it := &projects[i].Groups.New[n]
			created, createdIDs = append(created, it), append(createdIDs, it.ID)
		}
	}
	for _, batch := range []struct {
		items []*ReportItem
		ids   []string
		cond  string
	}{
		{finished, finishedIDs, `kind = 'issue.resolved'`},
		{stopped, stoppedIDs, `kind = 'agent.stopped'`},
		{created, createdIDs, `kind = 'issue.created'`},
	} {
		if len(batch.ids) == 0 {
			continue
		}
		events, err := lastIssueEvents(ctx, q, batch.ids, batch.cond)
		if err != nil {
			return err
		}
		for _, it := range batch.items {
			if ev, ok := events[it.ID]; ok {
				it.By = ev.ActorID
			}
		}
	}
	return nil
}

// addLastComments adds the beginning of the last comment to each issue.
func addLastComments(ctx context.Context, q *store.Q, projects []ReportProject) error {
	items := map[string]*ReportItem{}
	for i := range projects {
		for group := range reportGroups {
			_, list := projects[i].place(group)
			for n := range *list {
				items[(*list)[n].ID] = &(*list)[n]
			}
		}
	}
	if len(items) == 0 {
		return nil
	}
	var f filter
	ids := make([]string, 0, len(items))
	for id := range items {
		ids = append(ids, id)
	}
	f.in("c.issue_id", ids)
	var rows []struct {
		ID        string  `db:"id"`
		IssueID   string  `db:"issue_id"`
		AuthorID  *string `db:"author_id"`
		Imported  *string `db:"imported_name"`
		Body      string  `db:"body"`
		CreatedAt int64   `db:"created_at"`
		GitHub    bool    `db:"github"`
	}
	// One that came late from GitHub is not the last one because of that.
	if err := q.Select(ctx, &rows, `SELECT c.id, c.issue_id, c.author_id, c.imported_name, SUBSTR(c.body, 1, 2000) AS body, c.created_at,
			EXISTS (SELECT 1 FROM git_comments gc WHERE gc.comment_id = c.id) AS github
		FROM comments c WHERE `+f.String()+` AND NOT EXISTS (SELECT 1 FROM comments l WHERE l.issue_id = c.issue_id
			AND (l.created_at > c.created_at OR (l.created_at = c.created_at AND l.id > c.id)))`, f.args...); err != nil {
		return err
	}
	names := map[string]string{}
	if len(rows) > 0 {
		for chunk := range slices.Chunk(ids, 500) {
			var autoRows []struct {
				CommentID *string `db:"new_value"`
				Name      string  `db:"rule_name"`
			}
			if err := q.SelectIn(ctx, &autoRows, `SELECT e.new_value, ae.rule_name FROM events e JOIN automation_events ae ON ae.event_id = e.id
				WHERE e.issue_id IN (?) AND e.kind = 'comment.created'`, chunk); err != nil {
				return err
			}
			for _, ar := range autoRows {
				if ar.CommentID != nil {
					names[*ar.CommentID] = ar.Name
				}
			}
		}
	}
	for _, r := range rows {
		items[r.IssueID].Comment = &ReportComment{AuthorID: r.AuthorID, Imported: r.Imported, Text: beginning(r.Body, reportWords), CreatedAt: r.CreatedAt, GitHub: r.GitHub, Automation: names[r.ID]}
	}
	return nil
}

// beginning is the start of a text in Markdown as it reads, in one line and with at most
// size characters.
func beginning(text string, size int) string {
	var words []string
	code := false
	for line := range strings.Lines(text) {
		if run, _ := fenceOf(line); run != "" {
			code = !code
		} else if line = plain(line, code); line != "" {
			words = append(words, line)
		}
	}
	all := []rune(strings.Join(words, " "))
	if len(all) <= size {
		return string(all)
	}
	return strings.TrimSpace(string(all[:size-1])) + "…"
}

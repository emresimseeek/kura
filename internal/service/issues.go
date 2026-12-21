package service

import (
	"context"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/recurrence"
	"github.com/emresimseeek/kura/internal/store"
)

type Issue struct {
	ID          string   `db:"id" json:"id"`
	ProjectID   string   `db:"project_id" json:"project_id"`
	Number      int64    `db:"number" json:"number"`
	Key         string   `db:"key" json:"key"`
	TypeID      string   `db:"type_id" json:"type_id"`
	ParentID    *string  `db:"parent_id" json:"parent_id"`
	StatusID    string   `db:"status_id" json:"status_id"`
	SprintID    *string  `db:"sprint_id" json:"sprint_id"`
	Title       string   `db:"title" json:"title"`
	Description string   `db:"description" json:"-"`
	Priority    string   `db:"priority" json:"priority" enum:"none,low,medium,high,urgent"`
	AssigneeID  *string  `db:"assignee_id" json:"assignee_id"`
	ReporterID  *string  `db:"reporter_id" json:"reporter_id"`
	Estimate    *float64 `db:"estimate" json:"estimate"`
	StartDate   *string  `db:"start_date" json:"start_date"`
	DueDate     *string  `db:"due_date" json:"due_date"`
	Recurrence  *string  `db:"recurrence" json:"recurrence"`
	AgentState  *string  `db:"agent_state" json:"agent_state" enum:"needs_approval,queued,working,not_started"`
	Rank        string   `db:"rank" json:"rank"`
	Revision    int64    `db:"revision" json:"revision"`
	ResolvedAt  *int64   `db:"resolved_at" json:"resolved_at"`
	ArchivedAt  *int64   `db:"archived_at" json:"archived_at"`
	DeletedAt   *int64   `db:"deleted_at" json:"deleted_at"`
	CreatedAt   int64    `db:"created_at" json:"created_at"`
	UpdatedAt   int64    `db:"updated_at" json:"updated_at"`

	LabelsRaw      string   `db:"labels_raw" json:"-"`
	LabelIDs       []string `db:"-" json:"label_ids"`
	CommentCount   int      `db:"comment_count" json:"comment_count"`
	Blocked        bool     `db:"blocked" json:"blocked"`
	ChildCount     int      `db:"child_count" json:"child_count"`
	ChildDoneCount int      `db:"child_done_count" json:"child_done_count"`
}

type IssueDetail struct {
	Issue
	Description  string         `json:"description"`
	Fields       map[string]any `json:"fields"`
	ReleaseIDs   []string       `json:"release_ids"`
	Links        []IssueLink    `json:"links"`
	Children     []Issue        `json:"children"`
	Parent       *Issue         `json:"parent"`
	Pages        []PageRef      `json:"pages"`
	Files        []File         `json:"files"`
	Watching     bool           `json:"watching"`
	SecondsSpent int64          `json:"seconds_spent"`
}

type IssueLink struct {
	ID    string `json:"id"`
	Kind  string `json:"kind" enum:"blocks,blocked_by,relates,duplicates,duplicated_by"`
	Issue Issue  `json:"issue"`
}

func issueKey(projectKey string, number int64) string {
	return projectKey + "-" + strconv.FormatInt(number, 10)
}

// Loading

const issueColumns = `i.id, i.project_id, i.number, p.key || '-' || i.number AS key, i.type_id, i.parent_id, i.status_id, i.sprint_id, i.title,
	i.priority, i.assignee_id, i.reporter_id, i.estimate, i.start_date, i.due_date, i.recurrence, i.agent_state, i.rank, i.revision,
	i.resolved_at, i.archived_at, i.deleted_at, i.created_at, i.updated_at,
	(SELECT COALESCE(string_agg(il.label_id, ','), '') FROM issue_labels il WHERE il.issue_id = i.id) AS labels_raw,
	(SELECT COUNT(*) FROM comments c WHERE c.issue_id = i.id AND c.body <> '') AS comment_count,
	(SELECT COUNT(*) FROM issues c WHERE c.parent_id = i.id AND c.deleted_at IS NULL) AS child_count,
	(SELECT COUNT(c.resolved_at) FROM issues c WHERE c.parent_id = i.id AND c.deleted_at IS NULL) AS child_done_count,
	EXISTS (SELECT 1 FROM issue_links l JOIN issues b ON b.id = l.source_id
		WHERE l.target_id = i.id AND l.kind = 'blocks' AND b.resolved_at IS NULL AND b.deleted_at IS NULL) AS blocked`

// selectIssues runs rest after "FROM issues i JOIN projects p". It does not
// check access.
func selectIssues(ctx context.Context, q *store.Q, rest string, args ...any) ([]Issue, error) {
	out := []Issue{}
	err := q.Select(ctx, &out, `SELECT `+issueColumns+` FROM issues i JOIN projects p ON p.id = i.project_id `+rest, args...)
	for i := range out {
		out[i].decode()
	}
	return out, err
}

func (is *Issue) decode() {
	is.LabelIDs = []string{}
	if is.LabelsRaw != "" {
		is.LabelIDs = strings.Split(is.LabelsRaw, ",")
		slices.Sort(is.LabelIDs)
	}
}

// loadIssue loads one issue with its description, without checking access.
func loadIssue(ctx context.Context, q *store.Q, id string) (Issue, error) {
	var is Issue
	err := q.Get(ctx, &is, `SELECT `+issueColumns+`, i.description FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.id = ?`, id)
	is.decode()
	return is, orNotFound(err)
}

// visibleIssues loads the given issues that the caller can read. Issues in the
// trash are left out.
func (s *Service) visibleIssues(ctx context.Context, q *store.Q, a Actor, ids []string) ([]Issue, error) {
	if len(ids) == 0 {
		return []Issue{}, nil
	}
	f := filter{args: []any{a.UserID}}
	f.in("i.id", ids)
	f.add("i.deleted_at IS NULL")
	f.add(levelSQL + " > 0")
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	return selectIssues(ctx, q, projectJoins+` WHERE `+f.String()+` ORDER BY i.rank, i.id`, f.args...)
}

// splitKey reads NOVA-12. ok is false for anything else, such as an ID.
func splitKey(ref string) (project string, number int64, ok bool) {
	project, digits, found := strings.Cut(strings.ToUpper(strings.TrimSpace(ref)), "-")
	if !found || !keyRe.MatchString(project) {
		return "", 0, false
	}
	number, err := strconv.ParseInt(digits, 10, 64)
	return project, number, err == nil && number > 0
}

// issueID turns an ID or key into an ID. Keys are looked up in one workspace,
// or without workspaceID in the one the caller named, or else in all of theirs.
// Former keys of moved issues and renamed projects work too.
func (s *Service) issueID(ctx context.Context, q *store.Q, a Actor, workspaceID, ref string) (string, error) {
	if a.UserID == "" {
		return "", errSignIn
	}
	key, number, ok := splitKey(ref)
	if !ok {
		return ref, nil
	}
	f := filter{args: []any{a.UserID}}
	f.add(levelSQL + " > 0")
	f.add("p.key = ? OR p.id IN (SELECT k.project_id FROM project_keys k WHERE k.workspace_id = p.workspace_id AND k.key = ?)", key, key)
	if workspaceID = firstNonEmpty(workspaceID, a.WorkspaceID); workspaceID != "" {
		f.add("p.workspace_id = ?", workspaceID)
	}
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	var projects []string
	if err := q.Select(ctx, &projects, `SELECT p.id FROM projects p `+projectJoins+` WHERE `+f.String(), f.args...); err != nil {
		return "", err
	}
	var found []string
	for _, p := range projects {
		if err := q.Select(ctx, &found, `SELECT id FROM issues WHERE project_id = ? AND number = ?
			UNION SELECT issue_id FROM issue_keys WHERE project_id = ? AND number = ?`, p, number, p, number); err != nil {
			return "", err
		}
	}
	if len(found) > 1 {
		// An issue may have moved on to a project the caller cannot see.
		seen, err := s.readableIssues(ctx, q, a, found)
		if err != nil {
			return "", err
		}
		found = seen
	}
	switch len(found) {
	case 0:
		return "", errNotFound
	case 1:
		return found[0], nil
	}
	return "", fail(409, "ambiguous", "Several of your workspaces have an issue "+strings.ToUpper(strings.TrimSpace(ref))+". Add workspace_id or use its ID")
}

// readableIssues returns those of the IDs that the caller can read.
func (s *Service) readableIssues(ctx context.Context, q *store.Q, a Actor, ids []string) ([]string, error) {
	f := filter{args: []any{a.UserID}}
	f.in("i.id", ids)
	f.add(levelSQL + " > 0")
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	var out []string
	err := q.Select(ctx, &out, `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id `+projectJoins+` WHERE `+f.String()+` ORDER BY i.id`, f.args...)
	return out, err
}

// anyIssue loads an issue by ID or key, also from the trash.
func (s *Service) anyIssue(ctx context.Context, q *store.Q, a Actor, ref string, need level) (Issue, projectAccess, error) {
	id, err := s.issueID(ctx, q, a, "", ref)
	if err != nil {
		return Issue{}, projectAccess{}, err
	}
	projectID, err := projectOf(ctx, q, "issues", id)
	if err != nil {
		return Issue{}, projectAccess{}, err
	}
	acc, err := s.project(ctx, q, a, projectID, need)
	if err != nil {
		return Issue{}, projectAccess{}, err
	}
	if need > canRead {
		if err := q.Lock(ctx, "issues", id); err != nil {
			return Issue{}, projectAccess{}, err
		}
	}
	is, err := loadIssue(ctx, q, id)
	return is, acc, err
}

// issue loads an issue by ID or key and checks access. With canWrite the row is
// locked until the transaction ends, and issues in the trash are refused.
func (s *Service) issue(ctx context.Context, q *store.Q, a Actor, ref string, need level) (Issue, projectAccess, error) {
	is, acc, err := s.anyIssue(ctx, q, a, ref, need)
	if err == nil && need > canRead && is.DeletedAt != nil {
		err = fail(409, "deleted", "The issue is in the trash. Restore it first")
	}
	return is, acc, err
}

func (s *Service) Issue(ctx context.Context, a Actor, ref string) (IssueDetail, error) {
	q := s.DB.Q()
	is, _, err := s.issue(ctx, q, a, ref, canRead)
	if err != nil {
		return IssueDetail{}, err
	}
	d := IssueDetail{Issue: is, Description: is.Description, Fields: map[string]any{}, ReleaseIDs: []string{}, Links: []IssueLink{}}
	var values []struct {
		FieldID string `db:"field_id"`
		Value   string `db:"value"`
	}
	if err := q.Select(ctx, &values, `SELECT field_id, value FROM custom_field_values WHERE issue_id = ?`, is.ID); err != nil {
		return d, err
	}
	for _, v := range values {
		d.Fields[v.FieldID] = fromJSON[any](v.Value)
	}
	if err := q.Select(ctx, &d.ReleaseIDs, `SELECT release_id FROM issue_releases WHERE issue_id = ? AND kind = 'fixes' ORDER BY release_id`, is.ID); err != nil {
		return d, err
	}
	if d.Links, err = s.issueLinks(ctx, q, a, is.ID); err != nil {
		return d, err
	}
	if d.Children, err = selectIssues(ctx, q, `WHERE i.parent_id = ? AND i.deleted_at IS NULL ORDER BY i.rank, i.id`, is.ID); err != nil {
		return d, err
	}
	if is.ParentID != nil {
		parents, err := selectIssues(ctx, q, `WHERE i.id = ? AND i.deleted_at IS NULL`, *is.ParentID)
		if err != nil {
			return d, err
		}
		if len(parents) > 0 {
			d.Parent = &parents[0]
		}
	}
	if d.Pages, err = s.issuePages(ctx, q, a, is.ID); err != nil {
		return d, err
	}
	if d.Files, err = filesOf(ctx, q, "issue_id", is.ID); err != nil {
		return d, err
	}
	var row struct {
		Watching bool  `db:"watching"`
		Seconds  int64 `db:"seconds"`
	}
	err = q.Get(ctx, &row, `SELECT EXISTS (SELECT 1 FROM watchers WHERE issue_id = ? AND user_id = ?) AS watching,
		(SELECT COALESCE(SUM(seconds), 0) FROM time_entries WHERE issue_id = ?) AS seconds`, is.ID, a.UserID, is.ID)
	d.Watching, d.SecondsSpent = row.Watching, row.Seconds
	return d, err
}

// issueLinks lists links in both directions. Links to issues the caller cannot
// see are left out.
func (s *Service) issueLinks(ctx context.Context, q *store.Q, a Actor, issueID string) ([]IssueLink, error) {
	var rows []struct {
		ID     string `db:"id"`
		Source string `db:"source_id"`
		Target string `db:"target_id"`
		Kind   string `db:"kind"`
	}
	if err := q.Select(ctx, &rows, `SELECT id, source_id, target_id, kind FROM issue_links WHERE source_id = ? OR target_id = ? ORDER BY id`, issueID, issueID); err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range rows {
		if r.Source == issueID {
			ids = append(ids, r.Target)
		} else {
			ids = append(ids, r.Source)
		}
	}
	issues, err := s.visibleIssues(ctx, q, a, ids)
	if err != nil {
		return nil, err
	}
	out := []IssueLink{}
	for n, r := range rows {
		i := slices.IndexFunc(issues, func(is Issue) bool { return is.ID == ids[n] })
		if i < 0 {
			continue
		}
		kind := r.Kind
		if r.Source != issueID {
			switch kind {
			case "blocks":
				kind = "blocked_by"
			case "duplicates":
				kind = "duplicated_by"
			}
		}
		out = append(out, IssueLink{ID: r.ID, Kind: kind, Issue: issues[i]})
	}
	return out, nil
}

// List

// IssueFilter selects issues. Values within one field are alternatives, and
// all fields must match. It is also the shape of saved filters.
type IssueFilter struct {
	ProjectID    []string `query:"project_id" json:"project_id,omitempty"`
	Q            string   `query:"q" json:"q,omitempty" doc:"Words from the title or description, or a key"`
	StatusID     []string `query:"status_id" json:"status_id,omitempty"`
	Category     []string `query:"category" json:"category,omitempty" enum:"backlog,todo,in_progress,done"`
	TypeID       []string `query:"type_id" json:"type_id,omitempty"`
	Priority     []string `query:"priority" json:"priority,omitempty" enum:"none,low,medium,high,urgent"`
	AssigneeID   []string `query:"assignee_id" json:"assignee_id,omitempty" doc:"User IDs, none or me"`
	LabelID      []string `query:"label_id" json:"label_id,omitempty"`
	SprintID     []string `query:"sprint_id" json:"sprint_id,omitempty" doc:"Sprint IDs, none or active"`
	ParentID     []string `query:"parent_id" json:"parent_id,omitempty" doc:"Issue IDs or none"`
	ReleaseID    []string `query:"release_id" json:"release_id,omitempty"`
	DueFrom      string   `query:"due_from" json:"due_from,omitempty"`
	DueTo        string   `query:"due_to" json:"due_to,omitempty"`
	UpdatedSince int64    `query:"updated_since" json:"updated_since,omitempty"`
	Archived     bool     `query:"archived" json:"archived,omitempty" doc:"Only archived issues"`
	Deleted      bool     `query:"deleted" json:"deleted,omitempty" doc:"Only issues in the trash"`
	Sort         string   `query:"sort" json:"sort,omitempty" enum:"rank,created,updated,due,priority"`
	Limit        int      `query:"limit" json:"limit,omitempty" minimum:"0" maximum:"5000" doc:"200 when not given"`
	Offset       int      `query:"offset" json:"offset,omitempty" minimum:"0"`
}

type IssueList struct {
	Items []Issue `json:"items"`
	Total int     `json:"total"`
}

var issueOrder = map[string]string{
	"rank":    "p.rank, p.id, i.rank, i.id",
	"created": "i.id DESC",
	"updated": "i.updated_at DESC, i.id DESC",
	"due":     "CASE WHEN i.due_date IS NULL THEN 1 ELSE 0 END, i.due_date, i.rank, i.id",
	"priority": `CASE i.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END,
		p.rank, i.rank, i.id`,
}

// anyOf adds a filter on column where "none" means no value.
func (f *filter) anyOf(column string, values []string) {
	if len(values) == 0 {
		return
	}
	var alt filter
	if rest := slices.DeleteFunc(slices.Clone(values), func(v string) bool { return v == "none" }); len(rest) > 0 {
		alt.in(column, rest)
	}
	if slices.Contains(values, "none") {
		alt.add(column + " IS NULL")
	}
	f.add(strings.Join(alt.parts, " OR "), alt.args...)
}

func (s *Service) Issues(ctx context.Context, a Actor, workspaceID string, in IssueFilter) (IssueList, error) {
	out := IssueList{Items: []Issue{}}
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return out, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return out, err
	}
	var f filter
	if len(in.ProjectID) > 0 {
		for _, id := range in.ProjectID {
			if !slices.Contains(visible, id) {
				return out, errNotFound
			}
		}
		f.in("i.project_id", in.ProjectID)
	} else {
		f.in("i.project_id", visible)
		f.add("p.archived_at IS NULL")
	}
	if in.Deleted {
		f.add("i.deleted_at IS NOT NULL")
	} else {
		f.add("i.deleted_at IS NULL")
		if in.Archived {
			f.add("i.archived_at IS NOT NULL")
		} else {
			f.add("i.archived_at IS NULL")
		}
	}
	if in.Q != "" {
		f.search(q, in.Q)
	}
	if len(in.StatusID) > 0 {
		f.in("i.status_id", in.StatusID)
	}
	if len(in.Category) > 0 {
		var c filter
		c.in("st.category", in.Category)
		f.add("EXISTS (SELECT 1 FROM statuses st WHERE st.id = i.status_id AND "+c.String()+")", c.args...)
	}
	if len(in.TypeID) > 0 {
		f.in("i.type_id", in.TypeID)
	}
	if len(in.Priority) > 0 {
		f.in("i.priority", in.Priority)
	}
	assignees := slices.Clone(in.AssigneeID)
	for i, id := range assignees {
		if id == "me" {
			assignees[i] = a.UserID
		}
	}
	f.anyOf("i.assignee_id", assignees)
	f.anyOf("i.parent_id", in.ParentID)
	sprints := in.SprintID
	if slices.Contains(sprints, "active") {
		sprints = slices.DeleteFunc(slices.Clone(sprints), func(v string) bool { return v == "active" })
		var active []string
		if err := q.Select(ctx, &active, `SELECT sp.id FROM sprints sp JOIN projects p ON p.id = sp.project_id WHERE p.workspace_id = ? AND sp.state = 'active'`, workspaceID); err != nil {
			return out, err
		}
		if sprints = append(sprints, active...); len(sprints) == 0 {
			return out, nil
		}
	}
	f.anyOf("i.sprint_id", sprints)
	for column, ids := range map[string][]string{"issue_labels WHERE label_id": in.LabelID, "issue_releases WHERE release_id": in.ReleaseID} {
		if len(ids) > 0 {
			table, column, _ := strings.Cut(column, " WHERE ")
			var c filter
			c.in(column, ids)
			f.add("i.id IN (SELECT issue_id FROM "+table+" WHERE "+c.String()+")", c.args...)
		}
	}
	for _, d := range []struct{ name, op, value string }{{"due_from", ">=", in.DueFrom}, {"due_to", "<=", in.DueTo}} {
		if d.value != "" {
			if err := date(d.name, d.value); err != nil {
				return out, err
			}
			f.add("i.due_date "+d.op+" ?", d.value)
		}
	}
	if in.UpdatedSince > 0 {
		f.add("i.updated_at >= ?", in.UpdatedSince)
	}

	order, ok := issueOrder[firstNonEmpty(in.Sort, "rank")]
	if !ok {
		return out, invalid("Unknown sort order")
	}
	if in.Limit <= 0 {
		in.Limit = 200
	}
	in.Limit, in.Offset = min(in.Limit, 5000), max(in.Offset, 0)
	where := "WHERE " + f.String()
	if out.Items, err = selectIssues(ctx, q, where+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(slices.Clone(f.args), in.Limit, in.Offset)...); err != nil {
		return out, err
	}
	out.Total = in.Offset + len(out.Items)
	if len(out.Items) == in.Limit || (len(out.Items) == 0 && in.Offset > 0) {
		err = q.Get(ctx, &out.Total, `SELECT COUNT(*) FROM issues i JOIN projects p ON p.id = i.project_id `+where, f.args...)
	}
	return out, err
}

// search matches issues by the words of their text or by key.
func (f *filter) search(q *store.Q, input string) {
	var alt filter
	if join, where, _, arg, ok := q.SearchClause(input); ok {
		alt.add("i.id IN (SELECT d.id FROM search_documents d "+join+" WHERE d.kind = 'issue' AND "+where+")", arg)
	}
	if key, number, ok := splitKey(input); ok {
		alt.add("p.key = ? AND i.number = ?", key, number)
	}
	if len(alt.parts) == 0 {
		alt.add("1 = 0")
	}
	f.add(strings.Join(alt.parts, " OR "), alt.args...)
}

// Writing

// IssueInput creates or changes an issue. Absent fields stay as they are, and
// "" clears an optional one.
type IssueInput struct {
	Title       *string        `json:"title,omitempty"`
	Description *string        `json:"description,omitempty"`
	TypeID      *string        `json:"type_id,omitempty"`
	StatusID    *string        `json:"status_id,omitempty"`
	Priority    *string        `json:"priority,omitempty" enum:"none,low,medium,high,urgent"`
	AssigneeID  *string        `json:"assignee_id,omitempty"`
	ParentID    *string        `json:"parent_id,omitempty"`
	SprintID    *string        `json:"sprint_id,omitempty"`
	Estimate    *float64       `json:"estimate,omitempty" doc:"0 clears the estimate"`
	StartDate   *string        `json:"start_date,omitempty"`
	DueDate     *string        `json:"due_date,omitempty"`
	Recurrence  *string        `json:"recurrence,omitempty" doc:"A number and a unit: 1d, 2w, 1m, 1y"`
	LabelIDs    *[]string      `json:"label_ids,omitempty"`
	Fields      map[string]any `json:"fields,omitempty" doc:"Values by custom field ID"`
	ReleaseIDs  *[]string      `json:"release_ids,omitempty"`
	Archived    *bool          `json:"archived,omitempty"`
	Revision    *int64         `json:"revision,omitempty" doc:"Rejects the change with 409 when it is not current"`
	PageID      *string        `json:"page_id,omitempty" doc:"On create, the page this issue was made from"`
}

// editIssue applies the plain fields of in to is and checks the rules. isNew
// skips transition rules. Nothing is saved.
func (s *Service) editIssue(ctx context.Context, q *store.Q, a Actor, acc projectAccess, is *Issue, in IssueInput, isNew bool) (err error) {
	before := *is
	if in.Title != nil {
		if is.Title, err = text("Title", strings.Join(strings.Fields(*in.Title), " "), 1, 300); err != nil {
			return err
		}
	}
	if in.Description != nil {
		if is.Description, err = body(*in.Description); err != nil {
			return err
		}
	}
	if in.Priority != nil {
		if !oneOf(*in.Priority, "none", "low", "medium", "high", "urgent") {
			return invalid("Unknown priority")
		}
		is.Priority = *in.Priority
	}
	if in.Estimate != nil {
		if *in.Estimate < 0 || *in.Estimate > 1e6 || math.IsNaN(*in.Estimate) {
			return invalid("The estimate must be a positive number")
		}
		is.Estimate = in.Estimate
		if *in.Estimate == 0 {
			is.Estimate = nil
		}
	}
	for _, d := range []struct {
		name  string
		value *string
		dest  **string
	}{{"Start date", in.StartDate, &is.StartDate}, {"Due date", in.DueDate, &is.DueDate}} {
		if d.value == nil {
			continue
		}
		if *d.value != "" {
			if err := date(d.name, *d.value); err != nil {
				return err
			}
		}
		*d.dest = optional(*d.value)
	}
	if (in.StartDate != nil || in.DueDate != nil) && is.StartDate != nil && is.DueDate != nil && *is.StartDate > *is.DueDate {
		return invalid("The start date must not be after the due date")
	}
	if in.Recurrence != nil {
		if *in.Recurrence != "" && !recurrence.Valid(*in.Recurrence) {
			return invalid("Repeat must be a number and a unit, like 1d, 2w, 1m or 1y")
		}
		is.Recurrence = optional(*in.Recurrence)
	}
	if in.Archived != nil && *in.Archived != (is.ArchivedAt != nil) {
		is.ArchivedAt = nil
		if *in.Archived {
			now := store.Now()
			is.ArchivedAt = &now
		}
	}
	if in.AssigneeID != nil && *in.AssigneeID != deref(is.AssigneeID) {
		if *in.AssigneeID != "" {
			people, err := s.audience(ctx, q, acc.Project.WorkspaceID, acc.Project.ID)
			if err != nil {
				return err
			}
			if !people[*in.AssigneeID] {
				return invalid("The assignee does not have access to this project")
			}
		}
		is.AssigneeID = optional(*in.AssigneeID)
	}
	if in.SprintID != nil && *in.SprintID != deref(is.SprintID) {
		if *in.SprintID != "" {
			var state string
			err := q.Get(ctx, &state, `SELECT state FROM sprints WHERE id = ? AND project_id = ?`, *in.SprintID, is.ProjectID)
			if store.NotFound(err) {
				return invalid("The sprint is not in this project")
			}
			if err != nil {
				return err
			}
			if state == "closed" {
				return invalid("The sprint is closed")
			}
		}
		is.SprintID = optional(*in.SprintID)
	}
	if in.TypeID != nil {
		is.TypeID = *in.TypeID
	}
	if in.ParentID != nil {
		is.ParentID = nil
		if *in.ParentID != "" {
			id, err := s.issueID(ctx, q, a, acc.Project.WorkspaceID, *in.ParentID)
			if err != nil {
				return invalid("The parent is not in this project")
			}
			is.ParentID = &id
		}
	}
	if isNew || is.TypeID != before.TypeID || deref(is.ParentID) != deref(before.ParentID) {
		if err := checkParent(ctx, q, is); err != nil {
			return err
		}
	}
	if in.StatusID != nil {
		is.StatusID = *in.StatusID
	}
	if isNew || is.StatusID != before.StatusID {
		var category string
		err := q.Get(ctx, &category, `SELECT category FROM statuses WHERE id = ? AND project_id = ?`, is.StatusID, is.ProjectID)
		if store.NotFound(err) {
			return invalid("The status is not in this project")
		}
		if err != nil {
			return err
		}
		if !isNew {
			if err := checkTransition(ctx, q, acc, before.StatusID, is.StatusID); err != nil {
				return err
			}
		}
		if category != "done" {
			is.ResolvedAt = nil
		} else if is.ResolvedAt == nil {
			now := store.Now()
			is.ResolvedAt = &now
		}
	}
	return nil
}

// checkParent applies the rules between levels: an epic has no parent, a
// subtask needs one, and nothing is its own ancestor.
func checkParent(ctx context.Context, q *store.Q, is *Issue) error {
	var level string
	err := q.Get(ctx, &level, `SELECT level FROM issue_types WHERE id = ? AND project_id = ?`, is.TypeID, is.ProjectID)
	if store.NotFound(err) {
		return invalid("The issue type is not in this project")
	}
	if err != nil {
		return err
	}
	switch level {
	case "epic":
		if is.ParentID != nil {
			return invalid("An epic cannot have a parent")
		}
	case "subtask":
		if is.ParentID == nil {
			return invalid("A subtask needs a parent")
		}
		var children int
		if err := q.Get(ctx, &children, `SELECT COUNT(*) FROM issues WHERE parent_id = ? AND deleted_at IS NULL`, is.ID); err != nil {
			return err
		}
		if children > 0 {
			return invalid("An issue with children cannot become a subtask")
		}
	}
	if is.ParentID == nil {
		return nil
	}
	// Two moves at once could otherwise form a cycle that neither sees.
	if err := q.Lock(ctx, "projects", is.ProjectID); err != nil {
		return err
	}
	err = q.Get(ctx, &level, `SELECT t.level FROM issues i JOIN issue_types t ON t.id = i.type_id WHERE i.id = ? AND i.project_id = ? AND i.deleted_at IS NULL`, *is.ParentID, is.ProjectID)
	if store.NotFound(err) {
		return invalid("The parent is not in this project")
	}
	if err != nil {
		return err
	}
	if level == "subtask" {
		return invalid("A subtask cannot be a parent")
	}
	for next := is.ParentID; next != nil; {
		if *next == is.ID {
			return invalid("An issue cannot be below itself")
		}
		if err := q.Get(ctx, &next, `SELECT parent_id FROM issues WHERE id = ?`, *next); err != nil {
			return err
		}
	}
	return nil
}

// setIssueParts saves labels, releases and custom fields, and returns the
// changes. For a new issue it also fills in defaults and checks required fields.
func (s *Service) setIssueParts(ctx context.Context, q *store.Q, p Project, is Issue, in IssueInput, isNew bool) ([]Event, error) {
	var events []Event
	changed := func(field, before, after string) {
		if before != after {
			events = append(events, issueEvent(p, is.ID, "issue.updated").changed(field, optional(before), optional(after)))
		}
	}
	for _, set := range []struct {
		ids                                 *[]string
		field, current, clear, owner, table string
		columns, message                    string
		scope                               string
		tail                                []any
	}{
		{ids: in.LabelIDs, field: "label_ids", current: `SELECT label_id FROM issue_labels WHERE issue_id = ? ORDER BY label_id`,
			clear: `DELETE FROM issue_labels WHERE issue_id = ?`, owner: `SELECT id FROM labels WHERE workspace_id = ?`, scope: p.WorkspaceID,
			table: "issue_labels", columns: "issue_id, label_id", message: "A label is not in this workspace"},
		{ids: in.ReleaseIDs, field: "release_ids", current: `SELECT release_id FROM issue_releases WHERE issue_id = ? AND kind = 'fixes' ORDER BY release_id`,
			clear: `DELETE FROM issue_releases WHERE issue_id = ? AND kind = 'fixes'`, owner: `SELECT id FROM releases WHERE project_id = ?`, scope: p.ID,
			table: "issue_releases", columns: "issue_id, release_id, kind", tail: []any{"fixes"}, message: "A release is not in this project"},
	} {
		if set.ids == nil {
			continue
		}
		var before, allowed []string
		if err := q.Select(ctx, &before, set.current, is.ID); err != nil {
			return nil, err
		}
		if err := q.Select(ctx, &allowed, set.owner, set.scope); err != nil {
			return nil, err
		}
		after := slices.Compact(slices.Sorted(slices.Values(*set.ids)))
		if slices.Equal(before, after) {
			continue
		}
		if err := q.Exec(ctx, set.clear, is.ID); err != nil {
			return nil, err
		}
		for _, id := range after {
			if !slices.Contains(allowed, id) {
				return nil, invalid(set.message)
			}
			if err := q.Insert(ctx, set.table, set.columns, append([]any{is.ID, id}, set.tail...)...); err != nil {
				return nil, err
			}
		}
		changed(set.field, strings.Join(before, ","), strings.Join(after, ","))
	}
	if len(in.Fields) == 0 && !isNew {
		return events, nil
	}
	fields, err := projectFields(ctx, q, p.ID)
	if err != nil {
		return nil, err
	}
	left := maps.Clone(in.Fields)
	for _, f := range fields {
		value, given := in.Fields[f.ID]
		delete(left, f.ID)
		if isNew && !given && f.DefaultRaw != nil {
			value, given = f.DefaultValue, true
		}
		if f.Required && (given || isNew) && isEmptyValue(value) {
			return nil, invalid(f.Name + " is required")
		}
		if !given {
			continue
		}
		var before []string
		if err := q.Select(ctx, &before, `SELECT value FROM custom_field_values WHERE issue_id = ? AND field_id = ?`, is.ID, f.ID); err != nil {
			return nil, err
		}
		after := ""
		if isEmptyValue(value) {
			err = q.Exec(ctx, `DELETE FROM custom_field_values WHERE issue_id = ? AND field_id = ?`, is.ID, f.ID)
		} else {
			if err := f.check(value); err != nil {
				return nil, err
			}
			if f.Type == "user" {
				if people, err := s.audience(ctx, q, p.WorkspaceID, p.ID); err != nil {
					return nil, err
				} else if !people[value.(string)] {
					return nil, invalid(f.Name + " must be someone with access to this project")
				}
			}
			after = toJSON(value)
			err = q.Exec(ctx, `INSERT INTO custom_field_values (issue_id, field_id, value) VALUES (?, ?, ?)
				ON CONFLICT (issue_id, field_id) DO UPDATE SET value = excluded.value`, is.ID, f.ID, after)
		}
		if err != nil {
			return nil, err
		}
		changed("field:"+f.ID, strings.Join(before, ""), after)
	}
	if len(left) > 0 {
		return nil, invalid("A custom field is not in this project")
	}
	return events, nil
}

// issueChanges lists what differs between two versions of an issue. Texts are
// named but not copied into the history.
func issueChanges(p Project, before, after Issue) []Event {
	var events []Event
	add := func(field string, old, new *string) {
		if deref(old) != deref(new) {
			events = append(events, issueEvent(p, after.ID, "issue.updated").changed(field, old, new))
		}
	}
	number := func(f *float64) *string {
		if f == nil {
			return nil
		}
		return optional(strconv.FormatFloat(*f, 'f', -1, 64))
	}
	since := func(t *int64) *string {
		if t == nil {
			return nil
		}
		return optional(strconv.FormatInt(*t, 10))
	}
	add("title", &before.Title, &after.Title)
	if before.Description != after.Description {
		events = append(events, issueEvent(p, after.ID, "issue.updated").changed("description", nil, nil))
	}
	add("type_id", &before.TypeID, &after.TypeID)
	add("status_id", &before.StatusID, &after.StatusID)
	add("priority", &before.Priority, &after.Priority)
	add("assignee_id", before.AssigneeID, after.AssigneeID)
	add("parent_id", before.ParentID, after.ParentID)
	add("sprint_id", before.SprintID, after.SprintID)
	add("estimate", number(before.Estimate), number(after.Estimate))
	add("start_date", before.StartDate, after.StartDate)
	add("due_date", before.DueDate, after.DueDate)
	add("recurrence", before.Recurrence, after.Recurrence)
	add("archived_at", since(before.ArchivedAt), since(after.ArchivedAt))
	if kind := resolution(before.ResolvedAt != nil, after.ResolvedAt != nil); kind != "" {
		events = append(events, issueEvent(p, after.ID, kind))
	}
	return events
}

// insertIssue numbers, ranks and stores a new issue.
func insertIssue(ctx context.Context, q *store.Q, p Project, is *Issue) error {
	now := store.Now()
	is.ID, is.ProjectID, is.Revision, is.CreatedAt, is.UpdatedAt = firstNonEmpty(is.ID, store.NewID()), p.ID, 1, now, now
	err := q.Get(ctx, &is.Number, `UPDATE projects SET next_issue_number = next_issue_number + 1 WHERE id = ? RETURNING next_issue_number - 1`, p.ID)
	if err != nil {
		return err
	}
	is.Key = issueKey(p.Key, is.Number)
	if is.Rank, err = nextRank(ctx, q, "issues", "project_id = ?", p.ID); err != nil {
		return err
	}
	return q.Insert(ctx, "issues", `id, project_id, number, type_id, parent_id, status_id, sprint_id, title, description, priority, assignee_id, reporter_id,
		estimate, start_date, due_date, recurrence, rank, revision, resolved_at, archived_at, created_at, updated_at`,
		is.ID, is.ProjectID, is.Number, is.TypeID, is.ParentID, is.StatusID, is.SprintID, is.Title, is.Description, is.Priority, is.AssigneeID, is.ReporterID,
		is.Estimate, is.StartDate, is.DueDate, is.Recurrence, is.Rank, is.Revision, is.ResolvedAt, is.ArchivedAt, now, now)
}

func indexIssue(ctx context.Context, q *store.Q, p Project, is Issue) error {
	return q.IndexDoc(ctx, store.SearchDoc{Kind: "issue", ID: is.ID, WorkspaceID: p.WorkspaceID, ProjectID: &p.ID, IssueID: &is.ID, Title: is.Title, Body: is.Description})
}

// openStatus is where new issues start: the first Todo status, or else the
// first one that is not done.
func openStatus(ctx context.Context, q *store.Q, projectID string) (string, error) {
	var id string
	err := q.Get(ctx, &id, `SELECT id FROM statuses WHERE project_id = ? AND category <> 'done'
		ORDER BY CASE WHEN category = 'todo' THEN 0 ELSE 1 END, rank LIMIT 1`, projectID)
	return id, err
}

func (s *Service) CreateIssue(ctx context.Context, a Actor, projectID string, in IssueInput) (IssueDetail, error) {
	var id string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if in.Title == nil {
			return invalid("Title is required")
		}
		is := Issue{ID: store.NewID(), ProjectID: projectID, Priority: "none", ReporterID: &a.UserID}
		if in.StatusID == nil || *in.StatusID == "" {
			in.StatusID = nil
			if is.StatusID, err = openStatus(ctx, q, projectID); err != nil {
				return err
			}
		}
		if in.TypeID == nil || *in.TypeID == "" {
			in.TypeID = nil
			if err := q.Get(ctx, &is.TypeID, `SELECT id FROM issue_types WHERE project_id = ? AND level = 'standard' ORDER BY rank LIMIT 1`, projectID); err != nil {
				return err
			}
		}
		if err := s.editIssue(ctx, q, a, acc, &is, in, true); err != nil {
			return err
		}
		id = is.ID
		return s.addIssue(ctx, q, a, acc.Project, &is, in)
	})
	if err != nil {
		return IssueDetail{}, err
	}
	return s.Issue(ctx, a, id)
}

// addIssue stores a checked new issue with everything that follows from it.
func (s *Service) addIssue(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, in IssueInput) error {
	if err := insertIssue(ctx, q, p, is); err != nil {
		return err
	}
	if _, err := s.setIssueParts(ctx, q, p, *is, in, true); err != nil {
		return err
	}
	if in.PageID != nil && *in.PageID != "" {
		pg, sp, err := s.page(ctx, q, a, *in.PageID, canRead)
		if err != nil {
			return err
		}
		if sp.WorkspaceID != p.WorkspaceID {
			return errNotFound
		}
		if err := q.Insert(ctx, "page_issues", "page_id, issue_id, origin, created_at", pg.ID, is.ID, "created_from", store.Now()); err != nil {
			return err
		}
	}
	if err := indexIssue(ctx, q, p, *is); err != nil {
		return err
	}
	if err := s.linkPages(ctx, q, a, p.WorkspaceID, is.ID, "", is.Description); err != nil {
		return err
	}
	created := issueEvent(p, is.ID, "issue.created")
	created.Mentions = newMentions("", is.Description)
	events := []Event{created}
	if is.AssigneeID != nil {
		events = append(events, issueEvent(p, is.ID, "issue.updated").changed("assignee_id", nil, is.AssigneeID))
	}
	if is.ResolvedAt != nil {
		events = append(events, issueEvent(p, is.ID, "issue.resolved"))
	}
	for _, userID := range []*string{is.ReporterID, is.AssigneeID} {
		if userID != nil {
			if err := s.watch(ctx, q, *userID, &is.ID, nil); err != nil {
				return err
			}
		}
	}
	if err := s.record(ctx, q, a, events...); err != nil {
		return err
	}
	return s.assignAgent(ctx, q, a, p, is)
}

func (s *Service) UpdateIssue(ctx context.Context, a Actor, ref string, in IssueInput) (IssueDetail, error) {
	var id string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		id = is.ID
		return s.changeIssue(ctx, q, a, acc, &is, in)
	})
	if err != nil {
		return IssueDetail{}, err
	}
	return s.Issue(ctx, a, id)
}

// changeIssue applies in to an issue loaded with canWrite. A change that
// changes nothing leaves no trace.
func (s *Service) changeIssue(ctx context.Context, q *store.Q, a Actor, acc projectAccess, is *Issue, in IssueInput) error {
	if in.Revision != nil && *in.Revision != is.Revision {
		return errStale
	}
	p, before := acc.Project, *is
	if err := s.editIssue(ctx, q, a, acc, is, in, false); err != nil {
		return err
	}
	events := issueChanges(p, before, *is)
	parts, err := s.setIssueParts(ctx, q, p, *is, in, false)
	if err != nil {
		return err
	}
	if events = append(events, parts...); len(events) == 0 {
		return s.agentWorked(ctx, q, a, is)
	}
	resolved := before.ResolvedAt == nil && is.ResolvedAt != nil
	rule := is.Recurrence
	if resolved {
		// The rule moves on to the next copy, so reopening does not make another.
		is.Recurrence = nil
	}
	is.Revision++
	is.UpdatedAt = store.Now()
	if err := q.Exec(ctx, `UPDATE issues SET type_id = ?, parent_id = ?, status_id = ?, sprint_id = ?, title = ?, description = ?, priority = ?, assignee_id = ?,
		estimate = ?, start_date = ?, due_date = ?, recurrence = ?, revision = ?, resolved_at = ?, archived_at = ?, updated_at = ? WHERE id = ?`,
		is.TypeID, is.ParentID, is.StatusID, is.SprintID, is.Title, is.Description, is.Priority, is.AssigneeID,
		is.Estimate, is.StartDate, is.DueDate, is.Recurrence, is.Revision, is.ResolvedAt, is.ArchivedAt, is.UpdatedAt, is.ID); err != nil {
		return err
	}
	if is.Title != before.Title || is.Description != before.Description {
		if err := indexIssue(ctx, q, p, *is); err != nil {
			return err
		}
	}
	if is.Description != before.Description {
		if err := s.linkPages(ctx, q, a, p.WorkspaceID, is.ID, before.Description, is.Description); err != nil {
			return err
		}
		events[0].Mentions = newMentions(before.Description, is.Description)
	}
	if err := s.record(ctx, q, a, events...); err != nil {
		return err
	}
	if deref(is.AssigneeID) != deref(before.AssigneeID) {
		if is.AssigneeID != nil {
			if err := s.watch(ctx, q, *is.AssigneeID, &is.ID, nil); err != nil {
				return err
			}
		}
		if err := s.assignAgent(ctx, q, a, p, is); err != nil {
			return err
		}
	} else if err := s.agentWorked(ctx, q, a, is); err != nil {
		return err
	}
	if resolved && rule != nil {
		return s.repeatIssue(ctx, q, a, p, *is, *rule)
	}
	return nil
}

// repeatIssue creates the next copy of a recurring issue that was just done.
func (s *Service) repeatIssue(ctx context.Context, q *store.Q, a Actor, p Project, done Issue, rule string) error {
	today := time.Now().Format(time.DateOnly)
	from := firstNonEmpty(deref(done.DueDate), deref(done.StartDate), today)
	next, err := recurrence.Next(rule, from, today)
	if err != nil {
		return err
	}
	is := Issue{ID: store.NewID(), Title: done.Title, Description: done.Description, Priority: done.Priority, TypeID: done.TypeID, ParentID: done.ParentID,
		AssigneeID: done.AssigneeID, ReporterID: done.ReporterID, Estimate: done.Estimate, Recurrence: &rule, DueDate: &next}
	if done.StartDate != nil {
		// Keep the distance between the start and the due date.
		start, _ := time.Parse(time.DateOnly, *done.StartDate)
		old, _ := time.Parse(time.DateOnly, from)
		due, _ := time.Parse(time.DateOnly, next)
		is.StartDate = optional(start.Add(due.Sub(old)).Format(time.DateOnly))
		if done.DueDate == nil {
			is.DueDate = nil
		}
	}
	if is.StatusID, err = openStatus(ctx, q, p.ID); err != nil {
		return err
	}
	if err := insertIssue(ctx, q, p, &is); err != nil {
		return err
	}
	for _, query := range []string{
		`INSERT INTO issue_labels (issue_id, label_id) SELECT CAST(? AS TEXT), label_id FROM issue_labels WHERE issue_id = ?`,
		`INSERT INTO custom_field_values (issue_id, field_id, value) SELECT CAST(? AS TEXT), field_id, value FROM custom_field_values WHERE issue_id = ?`,
	} {
		if err := q.Exec(ctx, query, is.ID, done.ID); err != nil {
			return err
		}
	}
	for _, userID := range []*string{is.ReporterID, is.AssigneeID} {
		if userID != nil {
			if err := s.watch(ctx, q, *userID, &is.ID, nil); err != nil {
				return err
			}
		}
	}
	if err := indexIssue(ctx, q, p, is); err != nil {
		return err
	}
	if err := s.linkPages(ctx, q, a, p.WorkspaceID, is.ID, "", is.Description); err != nil {
		return err
	}
	// An agent is not started for the copy: finishing it would create the next
	// one at once, without end.
	return s.record(ctx, q, a, issueEvent(p, is.ID, "issue.created"))
}

type MoveInput struct {
	StatusID *string `json:"status_id,omitempty"`
	AfterID  *string `json:"after_id,omitempty" doc:"The issue to follow, or an empty text for the front. Absent keeps the place"`
	SprintID *string `json:"sprint_id,omitempty"`
}

// MoveIssue changes status, sprint and place in one step. The order is one list
// per project, so an issue directly follows its neighbour in every view.
func (s *Service) MoveIssue(ctx context.Context, a Actor, ref string, in MoveInput) (Issue, error) {
	var is Issue
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var acc projectAccess
		var err error
		if is, acc, err = s.issue(ctx, q, a, ref, canWrite); err != nil {
			return err
		}
		if in.AfterID != nil {
			after := *in.AfterID
			if after != "" {
				if after, err = s.issueID(ctx, q, a, acc.Project.WorkspaceID, after); err != nil {
					return err
				}
			}
			rank, err := rankAfter(ctx, q, "issues", is.ID, after, "project_id = ?", is.ProjectID)
			if err != nil {
				return err
			}
			if err := q.Exec(ctx, `UPDATE issues SET rank = ? WHERE id = ?`, rank, is.ID); err != nil {
				return err
			}
			if err := s.announce(ctx, q, a, issueEvent(acc.Project, is.ID, "issue.moved")); err != nil {
				return err
			}
		}
		if err := s.changeIssue(ctx, q, a, acc, &is, IssueInput{StatusID: in.StatusID, SprintID: in.SprintID}); err != nil {
			return err
		}
		is, err = loadIssue(ctx, q, is.ID)
		return err
	})
	return is, err
}

// DeleteIssue moves an issue and its subtasks to the trash. With permanent it
// removes an issue that is already there, which needs project management rights.
func (s *Service) DeleteIssue(ctx context.Context, a Actor, ref string, permanent bool) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		need := canWrite
		if permanent {
			need = canManage
		}
		is, acc, err := s.anyIssue(ctx, q, a, ref, need)
		if err != nil {
			return err
		}
		if !a.allows(ScopeDelete) {
			return errForbidden
		}
		if permanent {
			if is.DeletedAt == nil {
				return fail(409, "not_deleted", "Move the issue to the trash first")
			}
			if err := q.Exec(ctx, `DELETE FROM issues WHERE id = ? OR (parent_id = ? AND deleted_at = ?)`, is.ID, is.ID, *is.DeletedAt); err != nil {
				return err
			}
			// The history of the issue is gone with it, so this belongs to the project.
			return s.record(ctx, q, a, projectEvent(acc.Project, "issue.deleted").changed("", &is.Key, nil))
		}
		if is.DeletedAt != nil {
			return nil
		}
		return s.setDeleted(ctx, q, a, acc.Project, is, nil, "issue.deleted")
	})
}

// setDeleted moves an issue and its subtasks into the trash, or out of it when
// deletedAt is the time they went in together.
func (s *Service) setDeleted(ctx context.Context, q *store.Q, a Actor, p Project, is Issue, deletedAt *int64, kind string) error {
	f, now := filter{}, store.Now()
	var value *int64
	if deletedAt == nil {
		f.add("deleted_at IS NULL")
		value = &now
	} else {
		f.add("deleted_at = ?", *deletedAt)
	}
	f.add("id = ? OR (parent_id = ? AND type_id IN (SELECT id FROM issue_types WHERE project_id = ? AND level = 'subtask'))", is.ID, is.ID, p.ID)
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT id FROM issues WHERE `+f.String(), f.args...); err != nil {
		return err
	}
	if err := q.Exec(ctx, `UPDATE issues SET deleted_at = ?, updated_at = ? WHERE `+f.String(), append([]any{value, now}, f.args...)...); err != nil {
		return err
	}
	events := make([]Event, len(ids))
	for i, id := range ids {
		events[i] = issueEvent(p, id, kind)
	}
	return s.record(ctx, q, a, events...)
}

func (s *Service) RestoreIssue(ctx context.Context, a Actor, ref string) (Issue, error) {
	var is Issue
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var acc projectAccess
		var err error
		if is, acc, err = s.anyIssue(ctx, q, a, ref, canWrite); err != nil || is.DeletedAt == nil {
			return err
		}
		var orphan bool
		if err := q.Get(ctx, &orphan, `SELECT EXISTS (SELECT 1 FROM issues i JOIN issue_types t ON t.id = i.type_id LEFT JOIN issues parent ON parent.id = i.parent_id
			WHERE i.id = ? AND t.level = 'subtask' AND (parent.id IS NULL OR parent.deleted_at IS NOT NULL))`, is.ID); err != nil {
			return err
		}
		if orphan {
			return fail(409, "parent_deleted", "Restore the parent of this subtask first")
		}
		if err := s.setDeleted(ctx, q, a, acc.Project, is, is.DeletedAt, "issue.restored"); err != nil {
			return err
		}
		is, err = loadIssue(ctx, q, is.ID)
		return err
	})
	return is, err
}

// Agents

func setAgentState(ctx context.Context, q *store.Q, is *Issue, state string) error {
	if deref(is.AgentState) == state {
		return nil
	}
	is.AgentState = optional(state)
	return q.Exec(ctx, `UPDATE issues SET agent_state = ?, agent_state_at = ? WHERE id = ?`, is.AgentState, store.Now(), is.ID)
}

// assignAgent follows a change of assignee. An agent that takes an issue itself
// is already working; otherwise its owner may have to approve first.
func (s *Service) assignAgent(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue) error {
	if is.AssigneeID == nil || is.ResolvedAt != nil {
		return setAgentState(ctx, q, is, "")
	}
	var u User
	if err := q.Get(ctx, &u, `SELECT * FROM users WHERE id = ?`, *is.AssigneeID); err != nil {
		return err
	}
	switch {
	case u.Kind != "agent":
		return setAgentState(ctx, q, is, "")
	case a.UserID == u.ID:
		return setAgentState(ctx, q, is, "working")
	case p.AgentApproval && a.UserID != deref(u.OwnerID):
		if err := setAgentState(ctx, q, is, "needs_approval"); err != nil {
			return err
		}
		return s.record(ctx, q, a, issueEvent(p, is.ID, "agent.approval_needed").changed("", nil, &u.ID))
	}
	return s.queueAgent(ctx, q, a, p, is)
}

// queueAgent asks the assigned agent to start, through a webhook. Without a
// matching webhook nothing can start, so there is no state to show. Approving
// and resending call it too.
func (s *Service) queueAgent(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue) error {
	const kind = "agent.assigned"
	hooks, err := webhooksFor(ctx, q, p, kind, is.AssigneeID)
	if err != nil {
		return err
	}
	if len(hooks) == 0 {
		return setAgentState(ctx, q, is, "")
	}
	// Always written, so resending restarts the clock for "not started".
	is.AgentState = optional("queued")
	if err := q.Exec(ctx, `UPDATE issues SET agent_state = 'queued', agent_state_at = ? WHERE id = ?`, store.Now(), is.ID); err != nil {
		return err
	}
	return s.record(ctx, q, a, issueEvent(p, is.ID, kind).changed("", nil, is.AssigneeID))
}

// agentWorked updates the agent state after any write to an issue, such as a
// comment: the assigned agent shows as working, and done clears the state.
func (s *Service) agentWorked(ctx context.Context, q *store.Q, a Actor, is *Issue) error {
	if is.ResolvedAt != nil {
		return setAgentState(ctx, q, is, "")
	}
	if a.Kind == "agent" && a.UserID == deref(is.AssigneeID) {
		return setAgentState(ctx, q, is, "working")
	}
	return nil
}

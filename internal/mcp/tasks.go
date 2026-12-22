package mcp

import (
	"context"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

type task struct {
	ID         string   `json:"id"`
	Key        string   `json:"key"`
	Title      string   `json:"title"`
	ProjectID  string   `json:"project_id"`
	Type       string   `json:"type"`
	Status     string   `json:"status"`
	Category   string   `json:"category"`
	Priority   string   `json:"priority"`
	Assignee   string   `json:"assignee,omitempty"`
	AssigneeID string   `json:"assignee_id,omitempty"`
	Labels     []string `json:"labels,omitempty"`
	ParentID   string   `json:"parent_id,omitempty"`
	Sprint     string   `json:"sprint,omitempty"`
	Estimate   *float64 `json:"estimate,omitempty"`
	StartDate  string   `json:"start_date,omitempty"`
	DueDate    string   `json:"due_date,omitempty"`
	Recurrence string   `json:"recurrence,omitempty"`
	Blocked    bool     `json:"blocked,omitempty"`
	AgentState string   `json:"agent_state,omitempty"`
	Revision   int64    `json:"revision"`
	UpdatedAt  string   `json:"updated_at"`
	ResolvedAt string   `json:"resolved_at,omitempty"`
	ArchivedAt string   `json:"archived_at,omitempty"`
	Missing    []gap    `json:"missing,omitempty"`
}

type taskRef struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
}

type taskDetail struct {
	task
	Description  string         `json:"description"`
	Reporter     string         `json:"reporter,omitempty"`
	CreatedAt    string         `json:"created_at"`
	Fields       map[string]any `json:"custom_fields,omitempty"`
	CommentCount int            `json:"comment_count"`
	SecondsSpent int64          `json:"seconds_spent"`
	Parent       *taskRef       `json:"parent,omitempty"`
	Children     []task         `json:"children,omitempty"`
	Relations    []relation     `json:"relations,omitempty"`
	Pages        []pageRef      `json:"pages,omitempty"`
	URLs         []taskLink     `json:"urls,omitempty"`
	Files        []link         `json:"files,omitempty"`
}

type relation struct {
	ID       string `json:"id"`
	Relation string `json:"relation"`
	Task     task   `json:"task"`
}

type pageRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// link is a file.
type link struct {
	Title string `json:"title,omitempty"`
	URL   string `json:"url"`
}

// taskLink is an address outside of Kura, such as a pull request.
type taskLink struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
	URL   string `json:"url"`
	State string `json:"state,omitempty"`
}

func linkView(u service.IssueURL) taskLink {
	return taskLink{u.ID, u.Kind, u.Title, u.URL, deref(u.State)}
}

// view writes issues with names instead of IDs.
func (c *call) view(ctx context.Context, issues []service.Issue) ([]task, error) {
	out := []task{}
	for _, is := range issues {
		p, err := c.projectByID(ctx, is.ProjectID)
		if err != nil {
			return nil, err
		}
		people, err := c.people(ctx, p.WorkspaceID)
		if err != nil {
			return nil, err
		}
		v := task{ID: is.ID, Key: is.Key, Title: is.Title, ProjectID: is.ProjectID, Priority: is.Priority,
			AssigneeID: deref(is.AssigneeID), Assignee: people[deref(is.AssigneeID)], ParentID: deref(is.ParentID), Estimate: is.Estimate,
			StartDate: deref(is.StartDate), DueDate: deref(is.DueDate), Recurrence: deref(is.Recurrence), Blocked: is.Blocked, AgentState: deref(is.AgentState),
			Revision: is.Revision, UpdatedAt: at(is.UpdatedAt), ResolvedAt: atPtr(is.ResolvedAt), ArchivedAt: atPtr(is.ArchivedAt)}
		if i := slices.IndexFunc(p.Statuses, func(s service.Status) bool { return s.ID == is.StatusID }); i >= 0 {
			v.Status, v.Category = p.Statuses[i].Name, p.Statuses[i].Category
		}
		if i := slices.IndexFunc(p.Types, func(t service.IssueType) bool { return t.ID == is.TypeID }); i >= 0 {
			v.Type = p.Types[i].Name
		}
		if len(is.LabelIDs) > 0 {
			labels, err := c.labels(ctx, p.WorkspaceID)
			if err != nil {
				return nil, err
			}
			for _, l := range labels {
				if slices.Contains(is.LabelIDs, l.ID) {
					v.Labels = append(v.Labels, l.Name)
				}
			}
		}
		if is.SprintID != nil {
			sprints, err := c.sprints(ctx, is.ProjectID)
			if err != nil {
				return nil, err
			}
			if i := slices.IndexFunc(sprints, func(s service.Sprint) bool { return s.ID == *is.SprintID }); i >= 0 {
				v.Sprint = sprints[i].Name
			}
		}
		if v.Missing, err = c.gaps(ctx, is.ProjectID, is.StandardMissing); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (c *call) one(ctx context.Context, is service.Issue) (task, error) {
	out, err := c.view(ctx, []service.Issue{is})
	if err != nil {
		return task{}, err
	}
	return out[0], nil
}

func (c *call) relations(ctx context.Context, links []service.IssueLink) ([]relation, error) {
	out := []relation{}
	for _, l := range links {
		t, err := c.one(ctx, l.Issue)
		if err != nil {
			return nil, err
		}
		out = append(out, relation{l.ID, l.Kind, t})
	}
	return out, nil
}

func (c *call) detail(ctx context.Context, d service.IssueDetail) (any, error) {
	v, err := c.one(ctx, d.Issue)
	if err != nil {
		return nil, err
	}
	p, err := c.projectByID(ctx, d.ProjectID)
	if err != nil {
		return nil, err
	}
	people, err := c.people(ctx, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	out := taskDetail{task: v, Description: d.Description, Reporter: credited(people, d.ReporterID, d.ImportedName), CreatedAt: at(d.CreatedAt),
		CommentCount: d.CommentCount, SecondsSpent: d.SecondsSpent}
	if d.Parent != nil {
		out.Parent = &taskRef{d.Parent.ID, d.Parent.Key, d.Parent.Title}
	}
	if out.Children, err = c.view(ctx, d.Children); err != nil {
		return nil, err
	}
	if out.Relations, err = c.relations(ctx, d.Links); err != nil {
		return nil, err
	}
	for _, pg := range d.Pages {
		out.Pages = append(out.Pages, pageRef{pg.ID, pg.Title})
	}
	for _, u := range d.URLs {
		out.URLs = append(out.URLs, linkView(u))
	}
	for _, f := range d.Files {
		out.Files = append(out.Files, link{Title: f.Name, URL: f.URL})
	}
	if len(d.Fields) > 0 {
		full, err := c.fullProject(ctx, d.ProjectID)
		if err != nil {
			return nil, err
		}
		out.Fields = map[string]any{}
		for _, f := range full.Fields {
			value, ok := d.Fields[f.ID]
			if !ok {
				continue
			}
			if id, isText := value.(string); isText && f.Type == "user" && people[id] != "" {
				value = people[id]
			}
			out.Fields[f.Name] = value
		}
	}
	return out, nil
}

// TaskRef names a task in the input of a tool.
type TaskRef struct {
	TaskID    string `json:"task_id" jsonschema:"ID or key such as NOVA-12"`
	Workspace string `json:"workspace,omitempty" jsonschema:"only needed when several workspaces have the same key"`
}

// task loads the task that ref names and settles which workspace keys mean.
func (c *call) task(ctx context.Context, ref TaskRef) (service.IssueDetail, service.Project, error) {
	if ref.Workspace != "" {
		w, err := c.workspace(ctx, ref.Workspace)
		if err != nil {
			return service.IssueDetail{}, service.Project{}, err
		}
		c.a.WorkspaceID = w.ID
	}
	d, err := c.s.Issue(ctx, c.a, ref.TaskID)
	if err != nil {
		return d, service.Project{}, err
	}
	p, err := c.projectByID(ctx, d.ProjectID)
	return d, p, err
}

// taskFields are what create_task and update_task share. Absent values stay.
type taskFields struct {
	Description *string   `json:"description,omitempty" jsonschema:"Markdown"`
	Status      *string   `json:"status,omitempty" jsonschema:"status name or ID"`
	Priority    *string   `json:"priority,omitempty" jsonschema:"none, low, medium, high or urgent"`
	Type        *string   `json:"type,omitempty" jsonschema:"issue type name or ID"`
	Assignee    *string   `json:"assignee,omitempty" jsonschema:"name, email, user ID, me or none"`
	Labels      *[]string `json:"labels,omitempty" jsonschema:"label names or IDs; replaces the whole set"`
	Parent      *string   `json:"parent,omitempty" jsonschema:"ID or key of the parent task or epic; empty clears"`
	Sprint      *string   `json:"sprint,omitempty" jsonschema:"sprint name or ID, active or none"`
	Estimate    *float64  `json:"estimate,omitempty" jsonschema:"story points; 0 clears"`
	StartDate   *string   `json:"start_date,omitempty" jsonschema:"date as YYYY-MM-DD; empty clears"`
	DueDate     *string   `json:"due_date,omitempty" jsonschema:"date as YYYY-MM-DD; empty clears"`
	Recurrence  *string   `json:"recurrence,omitempty" jsonschema:"repeat after it is done: a number and a unit such as 1d, 2w, 1m, 1y or 1w:mon,thu; empty clears"`
	// Projects can require custom fields, so tasks cannot be created without them.
	Fields map[string]any `json:"custom_fields,omitempty" jsonschema:"values by custom field name or ID; null clears"`
}

// input resolves the names against the project the task is in.
func (c *call) input(ctx context.Context, p service.Project, f taskFields) (service.IssueInput, error) {
	in := service.IssueInput{Description: f.Description, Priority: f.Priority, ParentID: f.Parent,
		Estimate: f.Estimate, StartDate: f.StartDate, DueDate: f.DueDate, Recurrence: f.Recurrence}
	if f.Status != nil {
		id, err := statusID(p, *f.Status)
		if err != nil {
			return in, err
		}
		in.StatusID = &id
	}
	if f.Type != nil {
		id, err := typeID(p, *f.Type)
		if err != nil {
			return in, err
		}
		in.TypeID = &id
	}
	if f.Assignee != nil {
		id, err := c.person(ctx, p.WorkspaceID, *f.Assignee)
		if err != nil {
			return in, err
		}
		in.AssigneeID = &id
	}
	if f.Labels != nil {
		ids, err := c.labelIDs(ctx, p.WorkspaceID, *f.Labels)
		if err != nil {
			return in, err
		}
		in.LabelIDs = &ids
	}
	if f.Sprint != nil {
		id, err := c.sprintID(ctx, p.ID, *f.Sprint)
		if err != nil {
			return in, err
		}
		in.SprintID = &id
	}
	if len(f.Fields) > 0 {
		var err error
		in.Fields, err = c.fields(ctx, p, f.Fields)
		return in, err
	}
	return in, nil
}

// fields turns custom field names into IDs, and for user fields names of people.
func (c *call) fields(ctx context.Context, p service.Project, values map[string]any) (map[string]any, error) {
	full, err := c.fullProject(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for ref, value := range values {
		f, err := pick("custom field", ref, full.Fields, func(f service.CustomField) (string, []string) { return f.ID, []string{f.Name} })
		if err != nil {
			return nil, err
		}
		if name, ok := value.(string); ok && f.Type == "user" && name != "" {
			if value, err = c.person(ctx, p.WorkspaceID, name); err != nil {
				return nil, err
			}
		}
		out[f.ID] = value
	}
	return out, nil
}

// update changes the task that ref names.
func (c *call) update(ctx context.Context, ref TaskRef, build func(d service.IssueDetail, p service.Project) (service.IssueInput, error)) (any, error) {
	d, p, err := c.task(ctx, ref)
	if err != nil {
		return nil, err
	}
	in, err := build(d, p)
	if err != nil {
		return nil, err
	}
	d, err = c.s.UpdateIssue(ctx, c.a, d.ID, in)
	if err != nil {
		return nil, err
	}
	return c.one(ctx, d.Issue)
}

func (c *call) set(ctx context.Context, ref TaskRef, f taskFields) (any, error) {
	return c.update(ctx, ref, func(_ service.IssueDetail, p service.Project) (service.IssueInput, error) {
		return c.input(ctx, p, f)
	})
}

type listTasks struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace name or ID; needed without a project when there are several"`
	Project   string `json:"project,omitempty" jsonschema:"project key, name or ID"`
	Query     string `json:"query,omitempty" jsonschema:"words from the title or description, or a key"`
	Status    string `json:"status,omitempty" jsonschema:"status name or ID"`
	Category  string `json:"category,omitempty" jsonschema:"backlog, todo, in_progress or done"`
	Type      string `json:"type,omitempty" jsonschema:"issue type name or ID"`
	Priority  string `json:"priority,omitempty" jsonschema:"none, low, medium, high or urgent"`
	Assignee  string `json:"assignee,omitempty" jsonschema:"name, email, user ID, me or none"`
	Label     string `json:"label,omitempty" jsonschema:"label name or ID"`
	Sprint    string `json:"sprint,omitempty" jsonschema:"active, none, or with a project a sprint name or ID"`
	Parent    string `json:"parent,omitempty" jsonschema:"ID or key of the parent task, or none"`
	DueFrom   string `json:"due_from,omitempty" jsonschema:"date as YYYY-MM-DD"`
	DueTo     string `json:"due_to,omitempty" jsonschema:"date as YYYY-MM-DD"`
	NoDue     bool   `json:"no_due_date,omitempty" jsonschema:"only tasks without a due date"`
	StartFrom string `json:"start_from,omitempty" jsonschema:"date as YYYY-MM-DD"`
	StartTo   string `json:"start_to,omitempty" jsonschema:"date as YYYY-MM-DD"`
	NoStart   bool   `json:"no_start_date,omitempty" jsonschema:"only tasks without a start date"`
	Missing   bool   `json:"incomplete,omitempty" jsonschema:"only tasks that lack something their standard asks for"`
	Archived  bool   `json:"archived,omitempty" jsonschema:"list only archived tasks"`
	Sort      string `json:"sort,omitempty" jsonschema:"rank, created, updated, due, priority, title or number"`
	Order     string `json:"order,omitempty" jsonschema:"asc or desc"`
	Limit     int    `json:"limit,omitempty" jsonschema:"50 when not given, at most 200"`
	Offset    int    `json:"offset,omitempty"`
}

func one(value string) []string {
	if value == "" {
		return nil
	}
	return []string{value}
}

// matching returns the IDs of the items with this name in any of the projects.
func matching[T any](what, ref string, projects []service.Project, items func(service.Project) []T, keys func(T) (string, []string)) ([]string, error) {
	var out []string
	var all []T
	for _, p := range projects {
		for _, item := range items(p) {
			all = append(all, item)
			id, names := keys(item)
			if id == ref || slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, ref) }) {
				out = append(out, id)
			}
		}
	}
	if len(out) == 0 {
		_, err := pick(what, ref, all, keys)
		return nil, err
	}
	return out, nil
}

func (c *call) listTasks(ctx context.Context, in listTasks) (any, error) {
	f := service.IssueFilter{Q: in.Query, Category: one(in.Category), Priority: one(in.Priority), ParentID: one(in.Parent),
		DueFrom: in.DueFrom, DueTo: in.DueTo, StartFrom: in.StartFrom, StartTo: in.StartTo, Archived: in.Archived, Sort: in.Sort, Order: in.Order,
		Limit: in.Limit, Offset: in.Offset}
	if f.Limit <= 0 {
		f.Limit = 50
	}
	f.Limit = min(f.Limit, 200)
	if in.NoDue {
		f.DueDate = "none"
	}
	if in.NoStart {
		f.StartDate = "none"
	}
	if in.Missing {
		f.Standard = "incomplete"
	}

	var workspaceID string
	var projects []service.Project
	if in.Project != "" {
		p, err := c.project(ctx, in.Project, in.Workspace)
		if err != nil {
			return nil, err
		}
		workspaceID, projects, f.ProjectID = p.WorkspaceID, []service.Project{p}, []string{p.ID}
	} else {
		w, err := c.workspace(ctx, in.Workspace)
		if err != nil {
			return nil, err
		}
		workspaceID = w.ID
		if projects, err = c.projects(ctx, w.ID); err != nil {
			return nil, err
		}
	}
	var err error
	if in.Status != "" {
		if f.StatusID, err = matching("status", in.Status, projects, func(p service.Project) []service.Status { return p.Statuses }, statusKeys); err != nil {
			return nil, err
		}
	}
	if in.Type != "" {
		if f.TypeID, err = matching("type", in.Type, projects, func(p service.Project) []service.IssueType { return p.Types }, typeKeys); err != nil {
			return nil, err
		}
	}
	if in.Assignee != "" {
		id, err := c.person(ctx, workspaceID, in.Assignee)
		if err != nil {
			return nil, err
		}
		if id == "" {
			id = "none"
		}
		f.AssigneeID = []string{id}
	}
	if in.Label != "" {
		if f.LabelID, err = c.labelIDs(ctx, workspaceID, []string{in.Label}); err != nil {
			return nil, err
		}
	}
	if in.Sprint != "" {
		f.SprintID = []string{in.Sprint}
		if in.Sprint != "active" && in.Sprint != "none" {
			if in.Project == "" {
				return nil, refuse("Say which project the sprint is in")
			}
			id, err := c.sprintID(ctx, projects[0].ID, in.Sprint)
			if err != nil {
				return nil, err
			}
			f.SprintID = []string{id}
		}
	}
	if in.Parent != "" && in.Parent != "none" {
		c.a.WorkspaceID = workspaceID
		d, err := c.s.Issue(ctx, c.a, in.Parent)
		if err != nil {
			return nil, err
		}
		f.ParentID = []string{d.ID}
	}
	list, err := c.s.Issues(ctx, c.a, workspaceID, f)
	if err != nil {
		return nil, err
	}
	tasks, err := c.view(ctx, list.Items)
	if err != nil {
		return nil, err
	}
	return map[string]any{"tasks": tasks, "total": list.Total}, nil
}

func (t *toolset) tasks() {
	add(t, "list_tasks", reads, "List tasks (issues) of a project or workspace, filtered by status, assignee, label and more. Use search for full text across tasks, pages and comments.",
		func(ctx context.Context, c *call, in listTasks) (any, error) { return c.listTasks(ctx, in) })

	get := func(ctx context.Context, c *call, ref TaskRef) (any, error) {
		d, _, err := c.task(ctx, ref)
		if err != nil {
			return nil, err
		}
		return c.detail(ctx, d)
	}
	add(t, "get_task", reads, "Read one task with its description, relations, subtasks and linked pages. Takes an ID or key.", get)
	type byKey struct {
		TicketID  string `json:"ticket_id" jsonschema:"key such as NOVA-12"`
		Workspace string `json:"workspace,omitempty" jsonschema:"only needed when several workspaces have the same key"`
	}
	add(t, "get_task_by_ticket_id", reads, "Read one task by its key, such as NOVA-12.",
		func(ctx context.Context, c *call, in byKey) (any, error) {
			return get(ctx, c, TaskRef{in.TicketID, in.Workspace})
		})

	type create struct {
		Project   string `json:"project" jsonschema:"project key, name or ID"`
		Workspace string `json:"workspace,omitempty"`
		Title     string `json:"title"`
		PageID    string `json:"page_id,omitempty" jsonschema:"wiki page this task was made from"`
		taskFields
	}
	add(t, "create_task", adds, "Create a task in a project. Status and type default to the project's. Where standards are on, a task without status that lacks something starts in the backlog, and missing in the answer says what to add before it can move on; see get_project_standards.",
		func(ctx context.Context, c *call, in create) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			c.a.WorkspaceID = p.WorkspaceID
			input, err := c.input(ctx, p, in.taskFields)
			if err != nil {
				return nil, err
			}
			input.Title, input.PageID = &in.Title, &in.PageID
			d, err := c.s.CreateIssue(ctx, c.a, p.ID, input)
			if err != nil {
				return nil, err
			}
			return c.one(ctx, d.Issue)
		})

	type update struct {
		TaskRef
		Title    *string `json:"title,omitempty"`
		Archived *bool   `json:"archived,omitempty"`
		Revision *int64  `json:"revision,omitempty" jsonschema:"revision you read; a title or description change is refused if it is out of date"`
		taskFields
	}
	add(t, "update_task", changes, "Change fields of a task. Only the given fields change. Send revision when rewriting the title or description.",
		func(ctx context.Context, c *call, in update) (any, error) {
			return c.update(ctx, in.TaskRef, func(_ service.IssueDetail, p service.Project) (service.IssueInput, error) {
				input, err := c.input(ctx, p, in.taskFields)
				input.Title, input.Archived, input.Revision = in.Title, in.Archived, in.Revision
				return input, err
			})
		})

	type duplicate struct {
		TaskRef
		Title string `json:"title,omitempty" jsonschema:"the title of the copy; that of the task when not given"`
	}
	add(t, "duplicate_task", adds, "Make a copy of a task in the same project, without its comments, time, relations and subtasks.",
		func(ctx context.Context, c *call, in duplicate) (any, error) {
			d, _, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			if d, err = c.s.DuplicateIssue(ctx, c.a, d.ID, &in.Title); err != nil {
				return nil, err
			}
			return c.one(ctx, d.Issue)
		})

	type addLink struct {
		TaskRef
		URL   string  `json:"url" jsonschema:"starts with http or https"`
		Title string  `json:"title,omitempty"`
		Kind  string  `json:"kind,omitempty" jsonschema:"link or pull_request; link when not given"`
		State *string `json:"state,omitempty" jsonschema:"only for a pull request: open, draft, merged or closed; open when not given"`
	}
	add(t, "add_task_link", adds, "Put a web address on a task, such as the pull request with your work. For relations between tasks use create_task_relation.",
		func(ctx context.Context, c *call, in addLink) (any, error) {
			d, _, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			u, err := c.s.AddIssueURL(ctx, c.a, d.ID, service.IssueURLInput{URL: in.URL, Title: in.Title, Kind: in.Kind, State: in.State})
			if err != nil {
				return nil, err
			}
			return linkView(u), nil
		})
	type editLink struct {
		LinkID string  `json:"link_id" jsonschema:"id from urls of get_task"`
		Title  *string `json:"title,omitempty"`
		State  *string `json:"state,omitempty" jsonschema:"only for a pull request: open, draft, merged or closed"`
	}
	add(t, "update_task_link", changes, "Change the title of a web address on a task, or the state of a pull request, for example when it is merged.",
		func(ctx context.Context, c *call, in editLink) (any, error) {
			u, err := c.s.UpdateIssueURL(ctx, c.a, in.LinkID, service.IssueURLChange{Title: in.Title, State: in.State})
			if err != nil {
				return nil, err
			}
			return linkView(u), nil
		})
	type dropLink struct {
		LinkID string `json:"link_id" jsonschema:"id from urls of get_task"`
	}
	add(t, "delete_task_link", deletes, "Remove a web address from a task.",
		func(ctx context.Context, c *call, in dropLink) (any, error) {
			return done, c.s.DeleteIssueURL(ctx, c.a, in.LinkID)
		})

	type setStatus struct {
		TaskRef
		Status string `json:"status" jsonschema:"status name or ID"`
	}
	add(t, "update_task_status", changes, "Move a task to another status, for example when you start or finish work on it.",
		func(ctx context.Context, c *call, in setStatus) (any, error) {
			return c.set(ctx, in.TaskRef, taskFields{Status: &in.Status})
		})
	type setAssignee struct {
		TaskRef
		Assignee string `json:"assignee" jsonschema:"name, email, user ID, me or none"`
	}
	add(t, "update_task_assignee", changes, "Assign a task to a person or agent, or to nobody.",
		func(ctx context.Context, c *call, in setAssignee) (any, error) {
			return c.set(ctx, in.TaskRef, taskFields{Assignee: &in.Assignee})
		})
	type setDue struct {
		TaskRef
		DueDate string `json:"due_date" jsonschema:"date as YYYY-MM-DD; empty clears"`
	}
	add(t, "update_task_due_date", changes, "Set or clear the due date of a task.",
		func(ctx context.Context, c *call, in setDue) (any, error) {
			return c.set(ctx, in.TaskRef, taskFields{DueDate: &in.DueDate})
		})

	type move struct {
		TaskRef
		Project string  `json:"project,omitempty" jsonschema:"destination project; absent keeps the project"`
		Status  string  `json:"status,omitempty" jsonschema:"status name or ID in the destination"`
		Type    string  `json:"type,omitempty" jsonschema:"issue type in another project"`
		Sprint  *string `json:"sprint,omitempty" jsonschema:"sprint name or ID, active or none; within the same project"`
		After   *string `json:"after_task_id,omitempty" jsonschema:"task to place it after; empty puts it first; within the same project"`
	}
	add(t, "move_task", changes, "Move a task to another project, or to another place, status or sprint on its board. Moving to another project changes its key.",
		func(ctx context.Context, c *call, in move) (any, error) {
			d, from, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			to := from
			if in.Project != "" {
				if to, err = c.project(ctx, in.Project, from.WorkspaceID); err != nil {
					return nil, err
				}
			}
			var status, issueType *string
			if in.Status != "" {
				id, err := statusID(to, in.Status)
				if err != nil {
					return nil, err
				}
				status = &id
			}
			var is service.Issue
			if to.ID != from.ID {
				if in.Sprint != nil || in.After != nil {
					return nil, refuse("Move to the other project first, then set sprint or place")
				}
				if in.Type != "" {
					id, err := typeID(to, in.Type)
					if err != nil {
						return nil, err
					}
					issueType = &id
				}
				is, err = c.s.TransferIssue(ctx, c.a, d.ID, service.TransferInput{ProjectID: to.ID, StatusID: status, TypeID: issueType})
			} else {
				if in.Type != "" {
					return nil, refuse("Use update_task to change the type")
				}
				input := service.MoveInput{StatusID: status, AfterID: in.After}
				if in.Sprint != nil {
					id, err := c.sprintID(ctx, from.ID, *in.Sprint)
					if err != nil {
						return nil, err
					}
					input.SprintID = &id
				}
				is, err = c.s.MoveIssue(ctx, c.a, d.ID, input)
			}
			if err != nil {
				return nil, err
			}
			return c.one(ctx, is)
		})

	add(t, "delete_task", deletes, "Move a task and its subtasks to the trash. Use only when asked to delete; to finish work, change the status.",
		func(ctx context.Context, c *call, ref TaskRef) (any, error) {
			d, _, err := c.task(ctx, ref)
			if err != nil {
				return nil, err
			}
			return done, c.s.DeleteIssue(ctx, c.a, d.ID, false)
		})

	type labelled struct {
		TaskRef
		Label string `json:"label" jsonschema:"label name or ID"`
	}
	change := func(detach bool) func(context.Context, *call, labelled) (any, error) {
		return func(ctx context.Context, c *call, in labelled) (any, error) {
			return c.update(ctx, in.TaskRef, func(_ service.IssueDetail, p service.Project) (service.IssueInput, error) {
				ids, err := c.labelIDs(ctx, p.WorkspaceID, []string{in.Label})
				if detach {
					return service.IssueInput{DropLabels: &ids}, err
				}
				return service.IssueInput{AddLabels: &ids}, err
			})
		}
	}
	add(t, "attach_label_to_task", adds, "Put an existing label on a task. Use create_label first if it does not exist.", change(false))
	add(t, "detach_label_from_task", changes, "Take a label off a task.", change(true))

	type relate struct {
		TaskRef
		Relation string `json:"relation" jsonschema:"blocks, blocked_by, relates, duplicates, duplicated_by or subtask (the target becomes a child of task_id)"`
		Target   string `json:"target_task_id" jsonschema:"ID or key of the other task"`
	}
	add(t, "create_task_relation", changes, "Relate two tasks, for example to record that one blocks another. Reads as: task_id <relation> target_task_id.",
		func(ctx context.Context, c *call, in relate) (any, error) {
			d, p, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			c.a.WorkspaceID = p.WorkspaceID
			switch in.Relation {
			case "subtask":
				child, err := c.s.UpdateIssue(ctx, c.a, in.Target, service.IssueInput{ParentID: &d.ID})
				if err != nil {
					return nil, err
				}
				return c.one(ctx, child.Issue)
			case "related":
				in.Relation = "relates"
			}
			l, err := c.s.LinkIssue(ctx, c.a, d.ID, in.Relation, in.Target)
			if err != nil {
				return nil, err
			}
			out, err := c.relations(ctx, []service.IssueLink{l})
			if err != nil {
				return nil, err
			}
			return out[0], nil
		})
	add(t, "get_task_relations", reads, "List the parent, subtasks and linked tasks of a task.",
		func(ctx context.Context, c *call, ref TaskRef) (any, error) {
			d, _, err := c.task(ctx, ref)
			if err != nil {
				return nil, err
			}
			children, err := c.view(ctx, d.Children)
			if err != nil {
				return nil, err
			}
			links, err := c.relations(ctx, d.Links)
			if err != nil {
				return nil, err
			}
			var parent *taskRef
			if d.Parent != nil {
				parent = &taskRef{d.Parent.ID, d.Parent.Key, d.Parent.Title}
			}
			return map[string]any{"parent": parent, "subtasks": children, "relations": links}, nil
		})
	type unrelate struct {
		RelationID string `json:"relation_id" jsonschema:"id from get_task_relations"`
	}
	add(t, "delete_task_relation", deletes, "Remove a relation between two tasks. To remove a subtask from its parent, use update_task with an empty parent.",
		func(ctx context.Context, c *call, in unrelate) (any, error) {
			return done, c.s.UnlinkIssues(ctx, c.a, in.RelationID)
		})
}

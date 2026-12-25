package mcp

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"reflect"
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
	// Releases are only known where one task was asked for or changed.
	Releases   []string `json:"releases,omitempty"`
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
	// Run comes first, see ownRun.
	Run *service.OwnRun `json:"run,omitempty"`
	task
	Description  string         `json:"description"`
	Reporter     string         `json:"reporter,omitempty"`
	CreatedAt    string         `json:"created_at"`
	Fields       map[string]any `json:"custom_fields,omitempty"`
	CommentCount int            `json:"comment_count"`
	SecondsSpent int64          `json:"seconds_spent"`
	SecondsTaken *int64         `json:"seconds_taken,omitempty"`
	Parent       *taskRef       `json:"parent,omitempty"`
	Children     []task         `json:"children,omitempty"`
	Relations    []relation     `json:"relations,omitempty"`
	Pages        []pageRef      `json:"pages,omitempty"`
	URLs         []taskLink     `json:"urls,omitempty"`
	GitHub       *taskAtGitHub  `json:"github,omitempty"`
	Files        []file         `json:"files,omitempty"`
	// HandoverAt says that there is a note where it was not asked for.
	HandoverAt    string     `json:"handover_at,omitempty"`
	HandoverCount int        `json:"handover_count,omitempty"`
	Handover      *handover  `json:"handover,omitempty"`
	Handovers     []handover `json:"handovers,omitempty"`
	Question      *question  `json:"question,omitempty"`
	Plan          *plan      `json:"plan,omitempty"`
	Stopped       *stopped   `json:"stopped,omitempty"`
	Blockers      []blocker  `json:"blockers,omitempty"`
	Comments      []comment  `json:"comments,omitempty"`
	Code          []change   `json:"code,omitempty"`
	// Cut names what include left out, and how to read it.
	Cut []string `json:"cut,omitempty"`
}

// stopped says who ended the work of the agent on a task.
type stopped struct {
	By   string `json:"by,omitempty"`
	At   string `json:"at"`
	Note string `json:"note"`
}

// taskAtGitHub says where a task is from, and that its words can be those of strangers.
type taskAtGitHub struct {
	From   string `json:"from"`
	Repo   string `json:"repo,omitempty"`
	Number int64  `json:"number,omitempty"`
	URL    string `json:"url,omitempty"`
	State  string `json:"state,omitempty"`
	Note   string `json:"note,omitempty"`
}

func originView(g *service.IssueGitHub, done, outside bool) *taskAtGitHub {
	if g == nil && outside {
		return &taskAtGitHub{From: fromGitHub, Note: "It is a copy of a task that somebody without write rights at GitHub wrote"}
	}
	if g == nil {
		return nil
	}
	out := &taskAtGitHub{From: fromGitHub, Repo: g.Repo, Number: g.Number, URL: g.URL, State: g.State}
	switch {
	case g.Gone != nil && *g.Gone == "hidden":
		out.Note = "It can no longer be seen at GitHub"
	case g.Gone != nil:
		out.Note = "It was " + *g.Gone + " at GitHub"
	case g.State == "closed" && !done && g.Refused != nil:
		// The reason is that of the moment in which it was closed.
		out.Note = "It was closed at GitHub, but could not be finished here at that time: " + strings.TrimRight(*g.Refused, ".") +
			". What is still missing is said when you finish it"
	case g.State == "closed" && !done:
		out.Note = "It was closed at GitHub, so ask whether there is still something to do"
	}
	return out
}

type relation struct {
	ID       string `json:"id"`
	Relation string `json:"relation"`
	Task     task   `json:"task"`
}

type pageRef struct {
	ID         string       `json:"id"`
	Title      string       `json:"title"`
	ReplacedBy *replacement `json:"replaced_by,omitempty"`
	Body       string       `json:"body,omitempty"`
}

// file is an attachment. Its URL is also what get_file takes.
type file struct {
	Title string `json:"title,omitempty"`
	URL   string `json:"url"`
	Type  string `json:"type"`
	Size  int64  `json:"size"`
}

func fileView(f service.File) file { return file{f.Name, f.URL, f.MimeType, f.Size} }

// taskLink is an address outside of Kura, such as a pull request.
type taskLink struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
	URL   string `json:"url"`
	State string `json:"state,omitempty"`
	// From is there when title and state can be those of GitHub.
	From string `json:"from,omitempty"`
}

func linkView(u service.IssueURL) taskLink {
	v := taskLink{ID: u.ID, Kind: u.Kind, Title: u.Title, URL: u.URL, State: deref(u.State)}
	if u.ChangeID != nil {
		v.Title, v.From = shortTitle(u.Title), fromGitHub
	}
	return v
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

// saved is the answer to a write. Next tells what to do about what is missing.
type saved struct {
	// Run comes first, see ownRun.
	Run *service.OwnRun `json:"run,omitempty"`
	task
	// TakenFrom is who had the task until this change.
	TakenFrom string `json:"taken_from,omitempty"`
	// Similar are open tasks that may say the same as a new one.
	Similar []similarTask `json:"similar,omitempty"`
	// Subtasks came from a template, and LeftOut is what it had and is gone.
	Subtasks []madeTask        `json:"subtasks,omitempty"`
	LeftOut  []service.LeftOut `json:"left_out,omitempty"`
	Next     string            `json:"next,omitempty"`
}

type similarTask struct {
	taskRef
	Status string `json:"status"`
}

// similar names open tasks of the project that may say the same as a new one. That one
// exists by now, so a failure here is no answer to it. The subtasks that came with it from a
// template are no others.
func (c *call) similar(ctx context.Context, p service.Project, made service.NewIssue) []similarTask {
	except := []string{made.ID, deref(made.ParentID)}
	for _, sub := range made.SubIssues {
		except = append(except, sub.ID)
	}
	found, err := c.s.SimilarIssues(ctx, c.a, p.ID, made.Title, except...)
	if err != nil {
		return nil
	}
	var out []similarTask
	for _, f := range found {
		v := similarTask{taskRef: taskRef{f.ID, f.Key, f.Title}}
		if i := slices.IndexFunc(p.Statuses, func(s service.Status) bool { return s.ID == f.StatusID }); i >= 0 {
			v.Status = p.Statuses[i].Name
		}
		out = append(out, v)
	}
	return out
}

// ownRun is the run of the caller on a task. Programs keep a record of what their tools
// answered, and the reader of that record finds in it to which run the tokens belong. It
// looks for the field run of the answer itself and nowhere deeper, so its place and form
// must stay. docs/api.md, "Tokens of runs", describes them.
func (c *call) ownRun(ctx context.Context, issueID string) (*service.OwnRun, error) {
	all, err := c.s.OwnRuns(ctx, c.a, []string{issueID})
	if run, ok := all[issueID]; ok && err == nil {
		return &run, nil
	}
	return nil, err
}

func (c *call) saved(ctx context.Context, is service.Issue, releaseIDs []string) (saved, error) {
	v, err := c.one(ctx, is)
	if err != nil {
		return saved{}, err
	}
	if v.Releases, err = c.releaseNames(ctx, is.ProjectID, releaseIDs); err != nil {
		return saved{}, err
	}
	run, err := c.ownRun(ctx, is.ID)
	return saved{Run: run, task: v, Next: nextStep(v)}, err
}

func (c *call) releaseNames(ctx context.Context, projectID string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	all, err := c.releases(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range all {
		if slices.Contains(ids, r.ID) {
			out = append(out, r.Name)
		}
	}
	return out, nil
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

func (c *call) detail(ctx context.Context, d service.IssueDetail, include []string) (out taskDetail, err error) {
	v, err := c.one(ctx, d.Issue)
	if err != nil {
		return out, err
	}
	p, err := c.projectByID(ctx, d.ProjectID)
	if err != nil {
		return out, err
	}
	people, err := c.people(ctx, p.WorkspaceID)
	if err != nil {
		return out, err
	}
	if v.Releases, err = c.releaseNames(ctx, d.ProjectID, d.ReleaseIDs); err != nil {
		return out, err
	}
	out = taskDetail{task: v, Description: d.Description, Reporter: credited(people, d.ReporterID, d.ImportedName), CreatedAt: at(d.CreatedAt),
		CommentCount: d.CommentCount, SecondsSpent: d.SecondsSpent, SecondsTaken: d.SecondsTaken, GitHub: originView(d.GitHub, d.ResolvedAt != nil, d.Outside)}
	if out.Run, err = c.ownRun(ctx, d.ID); err != nil {
		return out, err
	}
	if d.Handover != nil {
		out.HandoverAt = at(d.Handover.CreatedAt)
	}
	if d.HandoverCount > 0 {
		out.HandoverCount = d.HandoverCount
	}
	asked := d.Question
	if asked != nil && asked.Kind == kindPlan {
		// What was answered before the plan is still of use.
		if asked, err = c.s.LastQuestion(ctx, d.Issue); err != nil {
			return out, err
		}
	}
	if asked != nil {
		out.Question = questionView(people, *asked)
	}
	if out.Plan, err = c.planOf(ctx, people, d); err != nil {
		return out, err
	}
	if d.Stop != nil {
		out.Stopped = &stopped{people[deref(d.Stop.By)], at(d.Stop.At), "The work on this task was stopped. Do not go on. Leave a handover with update_task and nothing else, then end."}
	}
	if d.Parent != nil {
		out.Parent = &taskRef{d.Parent.ID, d.Parent.Key, d.Parent.Title}
	}
	if out.Children, err = c.view(ctx, d.Children); err != nil {
		return out, err
	}
	if out.Relations, err = c.relations(ctx, d.Links); err != nil {
		return out, err
	}
	for _, pg := range d.Pages {
		out.Pages = append(out.Pages, pageRef{ID: pg.ID, Title: pg.Title, ReplacedBy: replacementView(pg.ReplacedBy)})
	}
	for _, u := range d.URLs {
		out.URLs = append(out.URLs, linkView(u))
	}
	for _, f := range d.Files {
		out.Files = append(out.Files, fileView(f))
	}
	if len(d.Fields) > 0 {
		full, err := c.fullProject(ctx, d.ProjectID)
		if err != nil {
			return out, err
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
	if len(include) > 0 {
		err = c.include(ctx, d, p.WorkspaceID, &out, include)
	}
	return out, err
}

// TaskRef names a task in the input of a tool.
type TaskRef struct {
	TaskID string `json:"task_id" jsonschema:"key or ID"`
	// Workspace is for a key that several have. The refusal of such a key asks for it.
	Workspace string `json:"workspace,omitempty"`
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
	Description *string   `json:"description,omitempty" jsonschema:"Markdown as in create_page"`
	Status      *string   `json:"status,omitempty" jsonschema:"name or ID"`
	Priority    *string   `json:"priority,omitempty" jsonschema:"none, low, medium, high or urgent"`
	Type        *string   `json:"type,omitempty" jsonschema:"name or ID"`
	Assignee    *string   `json:"assignee,omitempty" jsonschema:"name, email, ID, me or none"`
	Labels      *[]string `json:"labels,omitempty" jsonschema:"names or IDs; replaces the whole set"`
	Parent      *string   `json:"parent,omitempty" jsonschema:"key or ID of the epic or task above; empty clears"`
	Sprint      *string   `json:"sprint,omitempty" jsonschema:"name, ID, active or none"`
	Releases    *[]string `json:"releases,omitempty" jsonschema:"names or IDs, where it ships; replaces the whole set"`
	Estimate    *float64  `json:"estimate,omitempty" jsonschema:"story points; 0 clears"`
	StartDate   *string   `json:"start_date,omitempty" jsonschema:"YYYY-MM-DD, the day work can begin; empty clears"`
	DueDate     *string   `json:"due_date,omitempty" jsonschema:"YYYY-MM-DD, the last day of an honest estimate; empty clears"`
	Recurrence  *string   `json:"recurrence,omitempty" jsonschema:"repeats after it is done: 1d, 2w, 1m, 1y or 1w:mon,thu; empty clears"`
	// Projects can require custom fields, so tasks cannot be created without them.
	Fields map[string]any `json:"custom_fields,omitempty" jsonschema:"values by name or ID; null clears"`
}

// input resolves the names against the project the task is in. A refusal has all of them
// that mean nothing there.
func (c *call) input(ctx context.Context, p service.Project, f taskFields) (service.IssueInput, error) {
	in := service.IssueInput{Description: f.Description, Priority: f.Priority, ParentID: f.Parent,
		Estimate: f.Estimate, StartDate: f.StartDate, DueDate: f.DueDate, Recurrence: f.Recurrence}
	var refused []error
	one := func(ref *string, into **string, find func(ref string) (string, error)) error {
		if ref == nil {
			return nil
		}
		id, err := find(*ref)
		if *into = &id; err != nil {
			refused = append(refused, err)
		}
		return failure(err)
	}
	many := func(refs *[]string, into **[]string, find func(refs []string) ([]string, error)) error {
		if refs == nil {
			return nil
		}
		ids, err := find(*refs)
		if *into = &ids; err != nil {
			refused = append(refused, err)
		}
		return failure(err)
	}
	if err := cmp.Or(
		one(f.Status, &in.StatusID, func(ref string) (string, error) { return statusID(p, ref) }),
		one(f.Type, &in.TypeID, func(ref string) (string, error) { return typeID(p, ref) }),
		one(f.Assignee, &in.AssigneeID, func(ref string) (string, error) { return c.person(ctx, p.WorkspaceID, ref) }),
		many(f.Labels, &in.LabelIDs, func(refs []string) ([]string, error) { return c.labelIDs(ctx, p.WorkspaceID, refs) }),
		one(f.Sprint, &in.SprintID, func(ref string) (string, error) { return c.sprintID(ctx, p.ID, ref) }),
		many(f.Releases, &in.ReleaseIDs, func(refs []string) ([]string, error) { return c.releaseIDs(ctx, p.ID, refs) }),
	); err != nil {
		return in, err
	}
	if len(f.Fields) > 0 {
		var err error
		if in.Fields, err = c.fields(ctx, p, f.Fields); err != nil {
			refused = append(refused, err)
		}
		if err := failure(err); err != nil {
			return in, err
		}
	}
	return in, together(refused)
}

// together is one refusal for several, or nil.
func together(refused []error) error {
	if len(refused) < 2 {
		return errors.Join(refused...)
	}
	all := make([]string, len(refused))
	for i, err := range refused {
		all[i] = strings.TrimRight(err.Error(), ".")
	}
	return refuse(strings.Join(all, ". "))
}

// failure is err unless it is a refusal, which says what the caller did wrong.
func failure(err error) error {
	if status, _, _ := service.StatusOf(err); status >= http.StatusInternalServerError {
		return err
	}
	return nil
}

// fields turns custom field names into IDs, and for user fields names of people. A refusal
// has all that mean nothing, and the others come along.
func (c *call) fields(ctx context.Context, p service.Project, values map[string]any) (map[string]any, error) {
	full, err := c.fullProject(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out, refused := map[string]any{}, []error{}
	for _, ref := range slices.Sorted(maps.Keys(values)) {
		value := values[ref]
		f, err := pick("custom field", ref, full.Fields, func(f service.CustomField) (string, []string) { return f.ID, []string{f.Name} })
		if err == nil {
			if name, ok := value.(string); ok && f.Type == "user" && name != "" {
				var id string
				if id, err = c.person(ctx, p.WorkspaceID, name); err == nil {
					value = id
				}
			}
			out[f.ID] = value
		}
		if err := failure(err); err != nil {
			return nil, err
		}
		if err != nil {
			refused = append(refused, err)
		}
	}
	return out, together(refused)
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
	out, err := c.saved(ctx, d.Issue, d.ReleaseIDs)
	if err != nil || d.TakenFrom == "" {
		return out, err
	}
	if out.TakenFrom, err = c.nameOf(ctx, p.WorkspaceID, d.TakenFrom); err != nil {
		return nil, err
	}
	out.Next = strings.TrimSpace(out.TakenFrom + " had this task. Unless you were asked to take it away, give it back. " + out.Next)
	return out, nil
}

// doing says what the agent does right now on a task that it has.
func (c *call) doing(ctx context.Context, ref TaskRef, line string) (any, error) {
	d, _, err := c.task(ctx, ref)
	if err != nil {
		return nil, err
	}
	run, err := c.s.UpdateRun(ctx, c.a, d.ID, service.RunInput{Line: &line})
	if err != nil {
		return nil, err
	}
	return struct {
		Run   service.OwnRun `json:"run"`
		Key   string         `json:"key"`
		Doing string         `json:"doing"`
	}{service.OwnRun{ID: run.ID}, d.Key, run.Line}, nil
}

func (c *call) set(ctx context.Context, ref TaskRef, f taskFields) (any, error) {
	return c.update(ctx, ref, func(_ service.IssueDetail, p service.Project) (service.IssueInput, error) {
		return c.input(ctx, p, f)
	})
}

type listTasks struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"if there are several and no project"`
	Project   string `json:"project,omitempty" jsonschema:"key, name or ID"`
	Filter    string `json:"filter,omitempty" jsonschema:"saved filter to start from, name or ID; what you give here replaces its values"`
	Query     string `json:"query,omitempty" jsonschema:"words from the title or description, or a key"`
	Status    string `json:"status,omitempty" jsonschema:"name or ID"`
	Category  string `json:"category,omitempty" jsonschema:"backlog, todo, in_progress or done"`
	Type      string `json:"type,omitempty" jsonschema:"name or ID"`
	Priority  string `json:"priority,omitempty" jsonschema:"none, low, medium, high or urgent"`
	Assignee  string `json:"assignee,omitempty" jsonschema:"name, email, ID, me or none"`
	Reporter  string `json:"reporter,omitempty" jsonschema:"as assignee"`
	Label     string `json:"label,omitempty" jsonschema:"name or ID"`
	Sprint    string `json:"sprint,omitempty" jsonschema:"active, none, or with a project a name or ID"`
	Release   string `json:"release,omitempty" jsonschema:"none, or with a project a name or ID"`
	Parent    string `json:"parent,omitempty" jsonschema:"key or ID of the epic or task above, or none"`
	DueFrom   string `json:"due_from,omitempty" jsonschema:"YYYY-MM-DD"`
	DueTo     string `json:"due_to,omitempty"`
	NoDue     bool   `json:"no_due_date,omitempty"`
	StartFrom string `json:"start_from,omitempty"`
	StartTo   string `json:"start_to,omitempty"`
	NoStart   bool   `json:"no_start_date,omitempty"`
	Created   string `json:"created_from,omitempty" jsonschema:"YYYY-MM-DD"`
	DoneFrom  string `json:"finished_from,omitempty"`
	DoneTo    string `json:"finished_to,omitempty"`
	Updated   string `json:"updated_since,omitempty" jsonschema:"time such as 2026-01-31T14:00:00Z"`
	Missing   bool   `json:"incomplete,omitempty" jsonschema:"only tasks that lack what their project asks for"`
	Ready     bool   `json:"ready,omitempty" jsonschema:"only what claim_task can take: planned, complete, not blocked, nobody on it"`
	Blocked   bool   `json:"blocked,omitempty" jsonschema:"only what an open task blocks"`
	Archived  bool   `json:"archived,omitempty" jsonschema:"only archived tasks"`
	Sort      string `json:"sort,omitempty" jsonschema:"rank, created, updated, due, priority, title or number"`
	Order     string `json:"order,omitempty" jsonschema:"asc or desc"`
	Limit     int    `json:"limit,omitempty" jsonschema:"default 50, at most 200"`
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
	var workspaceID, projectID string
	if in.Project != "" {
		p, err := c.project(ctx, in.Project, in.Workspace)
		if err != nil {
			return nil, err
		}
		workspaceID, projectID = p.WorkspaceID, p.ID
	} else {
		w, err := c.workspace(ctx, in.Workspace)
		if err != nil {
			return nil, err
		}
		workspaceID = w.ID
	}
	projects, err := c.projects(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	var f service.IssueFilter
	if in.Filter != "" {
		if f, err = c.savedFilter(ctx, workspaceID, projectID, in.Filter); err != nil {
			return nil, err
		}
	}
	if projectID != "" {
		f.ProjectID = []string{projectID}
	}
	if len(f.ProjectID) > 0 {
		// Names count only where they are looked for.
		projects = slices.DeleteFunc(slices.Clone(projects), func(p service.Project) bool { return !slices.Contains(f.ProjectID, p.ID) })
	}
	for _, v := range []struct {
		value string
		into  *[]string
	}{{in.Category, &f.Category}, {in.Priority, &f.Priority}, {in.Parent, &f.ParentID}} {
		if v.value != "" {
			*v.into = []string{v.value}
		}
	}
	for _, v := range []struct {
		value string
		into  *string
	}{{in.Query, &f.Q}, {in.DueFrom, &f.DueFrom}, {in.DueTo, &f.DueTo}, {in.StartFrom, &f.StartFrom}, {in.StartTo, &f.StartTo},
		{in.Created, &f.CreatedFrom}, {in.DoneFrom, &f.FinishedFrom}, {in.DoneTo, &f.FinishedTo}, {in.Sort, &f.Sort}, {in.Order, &f.Order}} {
		if v.value != "" {
			*v.into = v.value
		}
	}
	f.Limit, f.Offset = min(max(in.Limit, 0), 200), in.Offset
	if f.Limit == 0 {
		f.Limit = 50
	}
	if in.NoDue {
		f.DueDate = "none"
	}
	if in.NoStart {
		f.StartDate = "none"
	}
	if in.Missing {
		f.Standard = "incomplete"
	}
	if in.Ready {
		f.Ready = true
	}
	if in.Blocked {
		f.Blocked = "true"
	}
	if in.Archived {
		f.Archived = true
	}
	if in.Updated != "" {
		if f.UpdatedSince, err = when("updated_since", in.Updated); err != nil {
			return nil, err
		}
	}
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
	for _, v := range []struct {
		value string
		into  *[]string
	}{{in.Assignee, &f.AssigneeID}, {in.Reporter, &f.ReporterID}} {
		if v.value == "" {
			continue
		}
		id, err := c.person(ctx, workspaceID, v.value)
		if err != nil {
			return nil, err
		}
		*v.into = []string{cmp.Or(id, "none")}
	}
	if in.Label != "" {
		if f.LabelID, err = c.labelIDs(ctx, workspaceID, []string{in.Label}); err != nil {
			return nil, err
		}
	}
	if in.Sprint != "" {
		f.SprintID = []string{in.Sprint}
		if in.Sprint != "active" && in.Sprint != "none" {
			if projectID == "" {
				return nil, refuse("Say which project the sprint is in")
			}
			id, err := c.sprintID(ctx, projectID, in.Sprint)
			if err != nil {
				return nil, err
			}
			f.SprintID = []string{id}
		}
	}
	if in.Release != "" {
		f.ReleaseID = []string{in.Release}
		if in.Release != "none" {
			if projectID == "" {
				return nil, refuse("Say which project the release is in")
			}
			if f.ReleaseID, err = c.releaseIDs(ctx, projectID, []string{in.Release}); err != nil {
				return nil, err
			}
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
	out := map[string]any{"tasks": tasks, "total": list.Total}
	if slices.Equal(f.AssigneeID, []string{c.a.UserID}) {
		note, err := c.undated(ctx, list.Items)
		if err != nil {
			return nil, err
		}
		if note != "" {
			out["note"] = note
		}
	}
	return out, nil
}

const maxUpdates = 100

// updateMany makes a change to several tasks. build says what it is in one
// project, because names mean something else in each.
func (c *call) updateMany(ctx context.Context, workspace string, refs []string, build func(p service.Project) (service.IssueInput, error)) (any, error) {
	if len(refs) == 0 || len(refs) > maxUpdates {
		return nil, refuse("Give 1 to 100 task_ids")
	}
	type failure struct {
		Task    string `json:"task"`
		Code    string `json:"code"`
		Detail  string `json:"detail"`
		Missing []gap  `json:"missing,omitempty"`
		// Next says what to do about a task that cannot be finished yet.
		Next string `json:"next,omitempty"`
	}
	// ran is a task that the caller works on, see ownRun.
	type ran struct {
		Run service.OwnRun `json:"run"`
		Key string         `json:"key"`
	}
	out := struct {
		Tasks   []ran     `json:"tasks,omitempty"`
		Changed int       `json:"changed"`
		Failed  []failure `json:"failed,omitempty"`
		// TakenFrom has who had a task until this change, by its key.
		TakenFrom map[string]string `json:"taken_from,omitempty"`
	}{}
	var projects []service.Project
	ids, names := map[string][]string{}, map[string]string{}
	// changed are the IDs in the order of refs.
	var changed []string
	for _, ref := range refs {
		d, p, err := c.task(ctx, TaskRef{ref, workspace})
		if err != nil {
			status, code, detail := service.StatusOf(err)
			if status >= http.StatusInternalServerError {
				return nil, err
			}
			out.Failed = append(out.Failed, failure{Task: ref, Code: code, Detail: detail})
			continue
		}
		if ids[p.ID] == nil {
			projects = append(projects, p)
		}
		ids[p.ID] = append(ids[p.ID], d.ID)
		if names[d.ID] == "" {
			changed = append(changed, d.ID)
		}
		names[d.ID] = d.Key
	}
	// Names that are wrong in one project are found before anything changes.
	inputs := make([]service.IssueInput, len(projects))
	for i, p := range projects {
		var err error
		if inputs[i], err = build(p); err != nil {
			return nil, err
		}
	}
	for i, p := range projects {
		res, err := c.s.BulkIssues(ctx, c.a, service.BulkInput{IDs: ids[p.ID], Change: &inputs[i]})
		if err != nil {
			return nil, err
		}
		out.Changed += res.Changed
		for id, userID := range res.TakenFrom {
			if out.TakenFrom == nil {
				out.TakenFrom = map[string]string{}
			}
			if out.TakenFrom[names[id]], err = c.nameOf(ctx, p.WorkspaceID, userID); err != nil {
				return nil, err
			}
		}
		for _, f := range res.Failed {
			missing, err := c.gaps(ctx, p.ID, f.Missing)
			if err != nil {
				return nil, err
			}
			one := failure{Task: names[f.ID], Code: f.Code, Detail: f.Detail, Missing: missing}
			if f.Code == "done_unmet" {
				one.Next = nextBeforeDone("update_tasks", f.Missing)
			}
			out.Failed = append(out.Failed, one)
			changed = slices.DeleteFunc(changed, func(id string) bool { return id == f.ID })
		}
	}
	runs, err := c.s.OwnRuns(ctx, c.a, changed)
	if err != nil {
		return nil, err
	}
	for _, id := range changed {
		if run, ok := runs[id]; ok {
			out.Tasks = append(out.Tasks, ran{run, names[id]})
		}
	}
	return out, nil
}

func (t *toolset) tasks() {
	add(t, "list_tasks", reads, "Find tasks by status, assignee, sprint, release, dates and more: your own with assignee me, what to plan with category backlog.",
		func(ctx context.Context, c *call, in listTasks) (any, error) { return c.listTasks(ctx, in) })

	type getTask struct {
		TaskRef
		Include []string `json:"include,omitempty" jsonschema:"handover (newest note), handovers (all, newest first), comments, blockers, pages, code (pull requests, commits, builds)"`
	}
	get := func(ctx context.Context, c *call, in getTask) (any, error) {
		d, _, err := c.task(ctx, in.TaskRef)
		if err != nil {
			return nil, err
		}
		return c.detail(ctx, d, in.Include)
	}
	add(t, "get_task", reads, "Read one task with description, releases, subtasks, relations, linked pages, pull requests and files. With include the answer stays within 12 KB, and cut says what is shortened and how to read it.", get)
	t.claiming()
	t.asking()

	type create struct {
		Project   string `json:"project" jsonschema:"key, name or ID"`
		Workspace string `json:"workspace,omitempty"`
		Title     string `json:"title"`
		PageID    string `json:"page_id,omitempty" jsonschema:"wiki page it comes from"`
		Template  string `json:"template,omitempty" jsonschema:"task template, name or ID from get_project_standards; fills what you leave out and makes its subtasks"`
		taskFields
		Plan []map[string]any `json:"plan,omitempty" jsonschema:"up to 50 more tasks below this one, made all or none. Each has the inputs here but project, and ref (your name for it), parent (ref of one above, key or none; default this task), blocked_by (refs or keys)"`
	}
	add(t, "create_task", adds, "Create one task, after search shows there is none for it. Give start_date and due_date, and what else get_project requires for the type. Without status a complete task counts as planned; an incomplete one waits in the backlog, and next says what to add now. similar names open tasks that may say the same.",
		func(ctx context.Context, c *call, in create) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			c.a.WorkspaceID = p.WorkspaceID
			input, err := c.input(ctx, p, in.taskFields)
			input.Title, input.PageID = &in.Title, &in.PageID
			var templateID string
			if in.Template != "" {
				if len(in.Plan) > 0 {
					return nil, refuse("Give template or plan, not both. A template makes its own subtasks")
				}
				if failure(err) != nil {
					return nil, err
				}
				var wrong error
				if templateID, wrong = c.taskTemplate(ctx, p, in.Template); failure(wrong) != nil {
					return nil, wrong
				}
				err = together(slices.DeleteFunc([]error{err, wrong}, func(err error) bool { return err == nil }))
			}
			if len(in.Plan) > 0 {
				return c.createPlan(ctx, p, input, err, in.Plan)
			}
			if err != nil {
				return nil, err
			}
			d, err := c.s.CreateIssueFrom(ctx, c.a, p.ID, service.NewIssueInput{IssueInput: input, Template: templateID})
			if err != nil {
				return nil, err
			}
			out, err := c.saved(ctx, d.Issue, d.ReleaseIDs)
			if err != nil {
				return nil, err
			}
			if err := c.fromTemplate(ctx, p, &out, d); err != nil {
				return nil, err
			}
			if out.Similar = c.similar(ctx, p, d); len(out.Similar) > 0 {
				keys := make([]string, len(out.Similar))
				for i, s := range out.Similar {
					keys[i] = s.Key
				}
				out.Next = strings.TrimSpace(out.Next + " Compare with " + strings.Join(keys, ", ") +
					". If one says the same, create_task_relation duplicates finishes yours. Otherwise go on.")
			}
			return out, nil
		})

	type update struct {
		TaskRef
		Title    *string `json:"title,omitempty"`
		Archived *bool   `json:"archived,omitempty"`
		Revision *int64  `json:"revision,omitempty" jsonschema:"the one you read; protects changes of others to title and description"`
		Handover *struct {
			Done     string `json:"done,omitempty"`
			NotDone  string `json:"not_done,omitempty"`
			Where    string `json:"where,omitempty" jsonschema:"branch, pull request, files"`
			WatchOut string `json:"watch_out,omitempty"`
		} `json:"handover,omitempty" jsonschema:"new note for whoever goes on; earlier ones stay"`
		Doing *string `json:"doing,omitempty" jsonschema:"what you do right now, one line for people to see; empty clears"`
		textParts
		taskFields
	}
	add(t, "update_task", changes, "Change one task: only the fields given change. Leave a handover when you stop before it is done, with assignee none if you give it back. Send revision when you rewrite title or description; edits or section change a part of the description.",
		func(ctx context.Context, c *call, in update) (any, error) {
			// It is no change of the task, but goes to the run of the agent.
			doing := in.Doing
			if in.Doing = nil; doing != nil && reflect.DeepEqual(in, update{TaskRef: in.TaskRef}) {
				return c.doing(ctx, in.TaskRef, *doing)
			}
			out, err := c.update(ctx, in.TaskRef, func(_ service.IssueDetail, p service.Project) (service.IssueInput, error) {
				input, err := c.input(ctx, p, in.taskFields)
				input.Title, input.Archived, input.Revision, input.Parts = in.Title, in.Archived, in.Revision, in.change()
				if h := in.Handover; h != nil {
					input.Handover = &service.HandoverInput{Done: h.Done, NotDone: h.NotDone, Location: h.Where, WatchOut: h.WatchOut}
				}
				return input, err
			})
			if err != nil || doing == nil {
				return out, err
			}
			if _, err = c.doing(ctx, in.TaskRef, *doing); err == nil {
				return out, nil
			}
			// The change is there by now, so this is no answer to it.
			why, err := problemOf(err)
			if v, ok := out.(saved); ok && err == nil {
				v.Next = strings.TrimSpace(v.Next + " doing was not kept: " + why + ".")
				return v, nil
			}
			return out, err
		})

	type duplicate struct {
		TaskRef
		Title string `json:"title,omitempty" jsonschema:"that of the task when not given"`
	}
	add(t, "duplicate_task", adds, "Copy a task within its project, without comments, time, relations and subtasks.",
		func(ctx context.Context, c *call, in duplicate) (any, error) {
			d, _, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			if d, err = c.s.DuplicateIssue(ctx, c.a, d.ID, &in.Title); err != nil {
				return nil, err
			}
			return c.saved(ctx, d.Issue, d.ReleaseIDs)
		})

	type updateMany struct {
		TaskIDs   []string `json:"task_ids" jsonschema:"keys or IDs, at most 100"`
		Workspace string   `json:"workspace,omitempty" jsonschema:"for ambiguous keys"`
		Status    *string  `json:"status,omitempty"`
		Priority  *string  `json:"priority,omitempty"`
		Assignee  *string  `json:"assignee,omitempty"`
		Sprint    *string  `json:"sprint,omitempty"`
		Parent    *string  `json:"parent,omitempty"`
		StartDate *string  `json:"start_date,omitempty"`
		DueDate   *string  `json:"due_date,omitempty"`
		AddLabels []string `json:"add_labels,omitempty"`
		Remove    []string `json:"remove_labels,omitempty"`
		Archived  *bool    `json:"archived,omitempty"`
	}
	add(t, "update_tasks", changes, "Make the same change to several tasks, with values as in update_task. Refused ones are in failed. To put tasks into a release use save_release.",
		func(ctx context.Context, c *call, in updateMany) (any, error) {
			if in.Status == nil && in.Priority == nil && in.Assignee == nil && in.Sprint == nil && in.Parent == nil && in.StartDate == nil &&
				in.DueDate == nil && in.Archived == nil && len(in.AddLabels)+len(in.Remove) == 0 {
				return nil, refuse("Say what to change")
			}
			return c.updateMany(ctx, in.Workspace, in.TaskIDs, func(p service.Project) (service.IssueInput, error) {
				input, err := c.input(ctx, p, taskFields{Status: in.Status, Priority: in.Priority, Assignee: in.Assignee, Sprint: in.Sprint,
					Parent: in.Parent, StartDate: in.StartDate, DueDate: in.DueDate})
				if err != nil {
					return input, err
				}
				input.Archived = in.Archived
				for _, l := range []struct {
					names []string
					into  **[]string
				}{{in.AddLabels, &input.AddLabels}, {in.Remove, &input.DropLabels}} {
					if len(l.names) > 0 {
						ids, err := c.labelIDs(ctx, p.WorkspaceID, l.names)
						if err != nil {
							return input, err
						}
						*l.into = &ids
					}
				}
				return input, nil
			})
		})

	type addLink struct {
		TaskRef
		URL   string  `json:"url" jsonschema:"starts with http or https"`
		Title string  `json:"title,omitempty"`
		Kind  string  `json:"kind,omitempty" jsonschema:"link or pull_request; link when not given"`
		State *string `json:"state,omitempty" jsonschema:"of a pull request: open, draft, merged or closed"`
	}
	add(t, "add_task_link", adds, "Put a web address on a task, with kind pull_request as soon as you open one. Those of a connected repository are recognized, commits too.",
		func(ctx context.Context, c *call, in addLink) (any, error) {
			d, _, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			u, err := c.s.AddIssueURL(ctx, c.a, d.ID, service.IssueURLInput{URL: in.URL, Title: in.Title, Kind: in.Kind, State: in.State})
			if err != nil {
				return nil, err
			}
			return c.added(ctx, u)
		})
	type editLink struct {
		LinkID string  `json:"link_id" jsonschema:"id from urls of get_task"`
		Title  *string `json:"title,omitempty"`
		State  *string `json:"state,omitempty" jsonschema:"of a pull request: open, draft, merged or closed"`
	}
	add(t, "update_task_link", changes, "Change the title of a web address on a task, or the state of a pull request when it is merged or closed.",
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
		Status    string  `json:"status" jsonschema:"name or ID"`
		StartDate *string `json:"start_date,omitempty"`
		DueDate   *string `json:"due_date,omitempty" jsonschema:"YYYY-MM-DD, if it has none"`
	}
	add(t, "update_task_status", changes, "Set the status, as get_project names them: for review when it can be checked, for done when nothing is left.",
		func(ctx context.Context, c *call, in setStatus) (any, error) {
			return c.set(ctx, in.TaskRef, taskFields{Status: &in.Status, StartDate: in.StartDate, DueDate: in.DueDate})
		})
	type setAssignee struct {
		TaskRef
		Assignee string `json:"assignee" jsonschema:"name, email, ID, me or none"`
	}
	add(t, "update_task_assignee", changes, "Set only the assignee. Assigning another agent can make it start work.",
		func(ctx context.Context, c *call, in setAssignee) (any, error) {
			return c.set(ctx, in.TaskRef, taskFields{Assignee: &in.Assignee})
		})
	type move struct {
		TaskRef
		Project string  `json:"project,omitempty" jsonschema:"absent keeps the project"`
		Status  string  `json:"status,omitempty" jsonschema:"in the destination"`
		Type    string  `json:"type,omitempty" jsonschema:"in another project"`
		Sprint  *string `json:"sprint,omitempty" jsonschema:"name, ID, active or none; within the same project"`
		After   *string `json:"after_task_id,omitempty" jsonschema:"task to place it after; empty puts it first; within the same project"`
	}
	add(t, "move_task", changes, "Move a task to another project, which changes its key, or to another place in its own.",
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
			return c.saved(ctx, is, nil)
		})

	add(t, "delete_task", deletes, "Move a task and its subtasks to the trash, only when asked to. To finish work, change the status; restore_item brings it back.",
		func(ctx context.Context, c *call, ref TaskRef) (any, error) {
			d, _, err := c.task(ctx, ref)
			if err != nil {
				return nil, err
			}
			return done, c.s.DeleteIssue(ctx, c.a, d.ID, false)
		})

	type labelled struct {
		TaskRef
		Label string `json:"label" jsonschema:"name or ID"`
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
	add(t, "attach_label_to_task", adds, "Put an existing label on a task and keep the others.", change(false))
	add(t, "detach_label_from_task", changes, "Take one label off a task.", change(true))

	type relate struct {
		TaskRef
		Relation string `json:"relation" jsonschema:"blocks, blocked_by, relates, duplicates, duplicated_by or subtask (the target becomes a child of task_id)"`
		Target   string `json:"target_task_id" jsonschema:"key or ID"`
	}
	add(t, "create_task_relation", changes, "Relate two tasks, above all blocked_by when you cannot go on before another is done. Reads: task_id <relation> target_task_id. duplicates also finishes task_id, duplicated_by the target.",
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
			link := c.s.LinkIssue
			if in.Relation == "duplicates" || in.Relation == "duplicated_by" {
				link = c.s.CloseDuplicate
			}
			l, err := link(ctx, c.a, d.ID, in.Relation, in.Target)
			if err != nil {
				return nil, err
			}
			out, err := c.relations(ctx, []service.IssueLink{l})
			if err != nil {
				return nil, err
			}
			return out[0], nil
		})
	add(t, "get_task_relations", reads, "Only the parent, subtasks and related tasks of a task, with the relation_id to remove one.",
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

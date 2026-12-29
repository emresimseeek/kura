package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

type task struct {
	ID         string   `json:"id,omitempty"`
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
	Parent     string   `json:"parent,omitempty"`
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

type taskOutline struct {
	Key        string `json:"key"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Assignee   string `json:"assignee,omitempty"`
	AssigneeID string `json:"assignee_id,omitempty"`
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
	AssignedBy   string         `json:"assigned_by,omitempty"`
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
	OpenQuestions []question `json:"open_questions,omitempty"`
	Plan          *plan      `json:"plan,omitempty"`
	Stopped       *stopped   `json:"stopped,omitempty"`
	Blockers      []blocker  `json:"blockers,omitempty"`
	Comments      []comment  `json:"comments,omitempty"`
	Code          []change   `json:"code,omitempty"`
	Next          string     `json:"next,omitempty"`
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

// view writes issues with names and keys instead of repeated IDs.
func (c *call) view(ctx context.Context, issues []service.Issue) ([]task, error) {
	// Formatting rows from a list or relation must not change which project the call is about.
	ctx = service.WithoutSubject(ctx)
	projects := make([]service.Project, len(issues))
	byWS := map[string][]string{}
	var parentIDs []string
	for i, is := range issues {
		p, err := c.projectByID(ctx, is.ProjectID)
		if err != nil {
			return nil, err
		}
		projects[i] = p
		if id := deref(is.AssigneeID); id != "" {
			byWS[p.WorkspaceID] = append(byWS[p.WorkspaceID], id)
		}
		if id := deref(is.ParentID); id != "" {
			parentIDs = append(parentIDs, id)
		}
	}
	membersByWS := map[string][]service.Member{}
	for wsID, ids := range byWS {
		if _, err := c.peopleFor(ctx, wsID, ids...); err != nil {
			return nil, err
		}
		members, err := c.s.Members(ctx, c.a, wsID)
		if err != nil {
			return nil, err
		}
		membersByWS[wsID] = members
	}
	parentKeys, err := c.s.IssueKeys(ctx, c.a, parentIDs)
	if err != nil {
		return nil, err
	}
	out := []task{}
	for i, is := range issues {
		p := projects[i]
		people := c.names[p.WorkspaceID]
		assigneeID := deref(is.AssigneeID)
		assignee := people[assigneeID]
		if assigneeID != "" && uniquePersonName(membersByWS[p.WorkspaceID], assigneeID, assignee) {
			assigneeID = ""
		}
		v := task{Key: is.Key, Title: is.Title, ProjectID: is.ProjectID, Priority: is.Priority,
			AssigneeID: assigneeID, Assignee: assignee, Parent: parentKeys[deref(is.ParentID)], Estimate: is.Estimate,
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
		var err error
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
	out[0].ID = is.ID
	out[0].AssigneeID = deref(is.AssigneeID)
	return out[0], nil
}

// saved is the answer to a write. Next tells what to do about what is missing.
type saved struct {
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

func (c *call) saved(ctx context.Context, is service.Issue, releaseIDs []string) (saved, error) {
	v, err := c.one(ctx, is)
	if err != nil {
		return saved{}, err
	}
	if v.Releases, err = c.releaseNames(ctx, is.ProjectID, releaseIDs); err != nil {
		return saved{}, err
	}
	return saved{task: v, Next: nextStep(v)}, nil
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
	if len(links) == 0 {
		return []relation{}, nil
	}
	issues := make([]service.Issue, len(links))
	for i, l := range links {
		issues[i] = l.Issue
	}
	tasks, err := c.view(ctx, issues)
	if err != nil {
		return nil, err
	}
	out := make([]relation, len(links))
	for i, l := range links {
		out[i] = relation{l.ID, l.Kind, tasks[i]}
	}
	return out, nil
}

func (c *call) detail(ctx context.Context, d service.IssueDetail, include []string) (out taskDetail, err error) {
	p, err := c.projectByID(ctx, d.ProjectID)
	if err != nil {
		return out, err
	}
	var openQs []service.Question
	if d.Question != nil || d.Plan != nil {
		if openQs, err = c.s.OpenQuestions(ctx, c.a, d.ID); err != nil {
			return out, err
		}
		ri := requestOf(ctx)
		prog := programOf(ctx)
		for i := range openQs {
			c.s.TryMarkQuestionSeen(ctx, c.a, &openQs[i])
			c.s.HoldQuestionWake(ctx, c.a, ri.session, prog, openQs[i])
		}
	}
	asked := d.Question
	if asked != nil && asked.Kind == kindPlan {
		// What was answered before the plan is still of use.
		if asked, err = c.s.LastQuestion(ctx, d.Issue); err != nil {
			return out, err
		}
	}
	ri := requestOf(ctx)
	prog := programOf(ctx)
	if asked != nil {
		c.s.TryMarkQuestionSeen(ctx, c.a, asked)
		c.s.HoldQuestionWake(ctx, c.a, ri.session, prog, *asked)
	}
	if d.Plan != nil {
		c.s.TryMarkQuestionSeen(ctx, c.a, d.Plan)
		c.s.HoldQuestionWake(ctx, c.a, ri.session, prog, *d.Plan)
	}
	c.s.MarkConversationOpened(ctx, c.a, "", d.ID)
	var full service.ProjectDetail
	personIDs := []string{deref(d.AssigneeID), deref(d.ReporterID)}
	for _, ch := range d.Children {
		personIDs = append(personIDs, deref(ch.AssigneeID))
	}
	for _, l := range d.Links {
		if l.Issue.ProjectID == d.ProjectID {
			personIDs = append(personIDs, deref(l.Issue.AssigneeID))
		}
	}
	if asked != nil {
		personIDs = append(personIDs, questionPersonIDs(*asked)...)
	}
	if len(openQs) > 1 {
		personIDs = append(personIDs, questionPersonIDs(openQs...)...)
	}
	if d.Plan != nil {
		personIDs = append(personIDs, questionPersonIDs(*d.Plan)...)
	}
	if d.Stop != nil {
		personIDs = append(personIDs, deref(d.Stop.By))
	}
	if len(d.Fields) > 0 {
		full, err = c.fullProject(ctx, d.ProjectID)
		if err != nil {
			return out, err
		}
		for _, f := range full.Fields {
			if id, isText := d.Fields[f.ID].(string); isText && f.Type == "user" && id != "" {
				personIDs = append(personIDs, id)
			}
		}
	}
	people, err := c.peopleFor(ctx, p.WorkspaceID, personIDs...)
	if err != nil {
		return out, err
	}
	v, err := c.one(ctx, d.Issue)
	if err != nil {
		return out, err
	}
	if v.Releases, err = c.releaseNames(ctx, d.ProjectID, d.ReleaseIDs); err != nil {
		return out, err
	}
	out = taskDetail{task: v, Description: d.Description, Reporter: credited(people, d.ReporterID, d.ImportedName), AssignedBy: d.AssignedBy, CreatedAt: at(d.CreatedAt),
		CommentCount: d.CommentCount, SecondsSpent: d.SecondsSpent, SecondsTaken: d.SecondsTaken, GitHub: originView(d.GitHub, d.ResolvedAt != nil, d.Outside)}
	if d.Handover != nil {
		out.HandoverAt = at(d.Handover.CreatedAt)
	}
	if d.HandoverCount > 0 {
		out.HandoverCount = d.HandoverCount
	}
	if asked != nil {
		out.Question = questionView(people, *asked)
		if asked.State == "open" && asked.WaitFor == "all" && len(asked.Receivers) > 0 {
			out.Next = waitForAllNext
		}
	}
	if len(openQs) > 1 {
		out.OpenQuestions = make([]question, len(openQs))
		for i, oq := range openQs {
			out.OpenQuestions[i] = *questionView(people, oq)
			if oq.State == "open" && oq.WaitFor == "all" && len(oq.Receivers) > 0 {
				out.Next = waitForAllNext
			}
		}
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
	TaskID string `json:"task_id" jsonschema:"key/ID"`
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
	FileID      *string   `json:"file_id,omitempty" jsonschema:".md/.markdown/.txt ID"`
	Status      *string   `json:"status,omitempty" jsonschema:"name/ID"`
	Priority    *string   `json:"priority,omitempty" jsonschema:"none/low/medium/high/urgent"`
	Type        *string   `json:"type,omitempty" jsonschema:"name/ID"`
	Assignee    *string   `json:"assignee,omitempty" jsonschema:"user/email/ID/me/none"`
	Labels      *[]string `json:"labels,omitempty" jsonschema:"names/IDs; replaces all"`
	Parent      *string   `json:"parent,omitempty" jsonschema:"key/ID; empty clears"`
	Sprint      *string   `json:"sprint,omitempty" jsonschema:"name/ID/active/none"`
	Releases    *[]string `json:"releases,omitempty" jsonschema:"names/IDs; replaces all"`
	Estimate    *float64  `json:"estimate,omitempty" jsonschema:"points; 0 clears"`
	StartDate   *string   `json:"start_date,omitempty" jsonschema:"YYYY-MM-DD; empty clears"`
	DueDate     *string   `json:"due_date,omitempty" jsonschema:"YYYY-MM-DD; empty clears"`
	Recurrence  *string   `json:"recurrence,omitempty" jsonschema:"1d/2w/1m/1y/1w:mon,thu; empty clears"`
	// Projects can require custom fields, so tasks cannot be created without them.
	Fields map[string]any `json:"custom_fields,omitempty" jsonschema:"name/ID: value; null clears"`
}

// input resolves the names against the project the task is in. A refusal has all of them
// that mean nothing there.
func (c *call) input(ctx context.Context, p service.Project, f taskFields) (service.IssueInput, error) {
	in := service.IssueInput{Description: f.Description, FileID: f.FileID, Priority: f.Priority, ParentID: f.Parent,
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
	if err != nil {
		return out, err
	}
	if in.AssigneeID != nil && *in.AssigneeID != "" {
		if note, nErr := c.s.AgentLimitNote(ctx, c.a, p.ID, *in.AssigneeID); nErr == nil && note != "" {
			out.Next = strings.TrimSpace(note + " " + out.Next)
		}
	}
	if in.StatusID != nil {
		if note, nErr := c.s.ReviewNote(ctx, d.ID); nErr == nil && note != "" {
			out.Next = strings.TrimSpace(note + " " + out.Next)
		}
	}
	if d.TakenFrom == "" {
		return out, nil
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
		Key   string `json:"key"`
		Doing string `json:"doing"`
	}{d.Key, run.Line}, nil
}

func (c *call) set(ctx context.Context, ref TaskRef, f taskFields) (any, error) {
	return c.update(ctx, ref, func(_ service.IssueDetail, p service.Project) (service.IssueInput, error) {
		return c.input(ctx, p, f)
	})
}

// terms accepts a single string or a list of strings, matching IssueFilter's multi-value fields.
type terms []string

func (t *terms) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*t = nil
		return nil
	}
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		if one == "" {
			*t = nil
		} else {
			*t = terms{one}
		}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return errors.New("expected a string or an array of strings")
	}
	*t = many
	return nil
}

type listTasks struct {
	Workspace  string         `json:"workspace,omitempty" jsonschema:"if multiple, no project"`
	Project    string         `json:"project,omitempty" jsonschema:"key/name/ID"`
	Filter     string         `json:"filter,omitempty" jsonschema:"saved name/ID; args override"`
	Query      string         `json:"query,omitempty" jsonschema:"words or key"`
	Status     terms          `json:"status,omitempty" jsonschema:"name/ID"`
	Category   terms          `json:"category,omitempty" jsonschema:"backlog/todo/in_progress/done"`
	Type       terms          `json:"type,omitempty" jsonschema:"name/ID"`
	Priority   terms          `json:"priority,omitempty" jsonschema:"none/low/medium/high/urgent"`
	Assignee   terms          `json:"assignee,omitempty" jsonschema:"user/email/ID/me/none"`
	Reporter   terms          `json:"reporter,omitempty" jsonschema:"as assignee"`
	Label      terms          `json:"label,omitempty" jsonschema:"name/ID"`
	Sprint     terms          `json:"sprint,omitempty" jsonschema:"active/none/name/ID (needs project)"`
	Release    terms          `json:"release,omitempty" jsonschema:"none/name/ID (needs project)"`
	Parent     terms          `json:"parent,omitempty" jsonschema:"key/ID/none"`
	AgentState terms          `json:"agent_state,omitempty" jsonschema:"agent state or none"`
	Fields     map[string]any `json:"custom_fields,omitempty" jsonschema:"name/ID: value (needs project)"`
	DueFrom    string         `json:"due_from,omitempty" jsonschema:"YYYY-MM-DD"`
	DueTo      string         `json:"due_to,omitempty"`
	NoDue      bool           `json:"no_due_date,omitempty"`
	StartFrom  string         `json:"start_from,omitempty"`
	StartTo    string         `json:"start_to,omitempty"`
	NoStart    bool           `json:"no_start_date,omitempty"`
	Created    string         `json:"created_from,omitempty" jsonschema:"YYYY-MM-DD"`
	DoneFrom   string         `json:"finished_from,omitempty"`
	DoneTo     string         `json:"finished_to,omitempty"`
	Updated    string         `json:"updated_since,omitempty" jsonschema:"fields changed, e.g. 2026-01-31T14:00:00Z"`
	Active     string         `json:"activity_since,omitempty" jsonschema:"any news: edits, comments, messages, questions, handovers, reviews, links, files"`
	Missing    bool           `json:"incomplete,omitempty" jsonschema:"missing required fields"`
	Ready      bool           `json:"ready,omitempty" jsonschema:"claimable"`
	Blocked    bool           `json:"blocked,omitempty" jsonschema:"open blocker"`
	Archived   bool           `json:"archived,omitempty" jsonschema:"only archived"`
	Sort       string         `json:"sort,omitempty" jsonschema:"rank, created, updated, due, priority, title, number"`
	Order      string         `json:"order,omitempty" jsonschema:"asc/desc"`
	Outline    bool           `json:"outline,omitempty" jsonschema:"short form"`
	Limit      int            `json:"limit,omitempty" jsonschema:"default 50, max 200"`
	Offset     int            `json:"offset,omitempty"`
}

func listTasksSchema() map[string]any {
	return structToolSchema(reflect.TypeFor[listTasks]())
}

func structToolSchema(rt reflect.Type) map[string]any {
	props := map[string]any{}
	for i := range rt.NumField() {
		f := rt.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		desc := f.Tag.Get("jsonschema")
		p := map[string]any{}
		switch f.Type {
		case reflect.TypeFor[terms]():
			// No sibling description beside anyOf so schemas stay valid for all model APIs.
			str := map[string]any{"type": "string"}
			if desc != "" {
				str["description"] = desc
			}
			arr := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
			if max := f.Tag.Get("maxItems"); max != "" {
				if n, err := strconv.Atoi(max); err == nil {
					arr["maxItems"] = n
				}
			}
			p["anyOf"] = []map[string]any{str, arr}
			desc = ""
		case reflect.TypeFor[[]string]():
			p["type"] = "array"
			p["items"] = map[string]any{"type": "string"}
		case reflect.TypeFor[bool]():
			p["type"] = "boolean"
		case reflect.TypeFor[int]():
			p["type"] = "integer"
		case reflect.TypeFor[map[string]any]():
			p["type"] = "object"
			p["additionalProperties"] = true
		default:
			p["type"] = "string"
		}
		if desc != "" {
			p["description"] = desc
		}
		props[name] = p
	}
	return map[string]any{"type": "object", "properties": props, "additionalProperties": false}
}

func one(value string) []string {
	if value == "" {
		return nil
	}
	return []string{value}
}

// splitNeg separates a leading "!" on the first value (which negates the whole list,
// matching IssueFilter) from the references to look up.
func splitNeg(field string, t terms) (not bool, refs []string, err error) {
	if len(t) == 0 {
		return false, nil, nil
	}
	refs = make([]string, len(t))
	for i, v := range t {
		if i == 0 {
			v, not = strings.CutPrefix(v, "!")
		} else if strings.HasPrefix(v, "!") {
			return false, nil, refuse("Put ! only on the first value of " + field + " to exclude all listed values")
		}
		if strings.TrimSpace(v) == "" {
			return false, nil, refuse(field + " has an empty value")
		}
		refs[i] = v
	}
	return not, refs, nil
}

func negate(ids []string, not bool) []string {
	if not && len(ids) > 0 {
		ids = slices.Clone(ids)
		ids[0] = "!" + ids[0]
	}
	return ids
}

func pickAllowed(what string, refs, allowed []string) ([]string, error) {
	out := make([]string, len(refs))
	for i, ref := range refs {
		v, err := pick(what, ref, allowed, func(s string) (string, []string) { return s, []string{s} })
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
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
	if len(out) > 0 {
		return out, nil
	}
	for _, item := range all {
		if id, names := keys(item); slices.ContainsFunc(names, func(n string) bool { return near(what, n, ref) }) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		_, err := pick(what, ref, all, keys)
		return nil, err
	}
	return out, nil
}

func matchingMany[T any](what string, refs []string, projects []service.Project, items func(service.Project) []T, keys func(T) (string, []string)) ([]string, error) {
	var out []string
	for _, ref := range refs {
		ids, err := matching(what, ref, projects, items, keys)
		if err != nil {
			return nil, err
		}
		out = append(out, ids...)
	}
	return out, nil
}

func setMap(m *map[string]string, k, v string) {
	if *m == nil {
		*m = map[string]string{}
	}
	(*m)[k] = v
}

func scalarText(field string, v any, allowBool bool) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case bool:
		if allowBool {
			return strconv.FormatBool(x), nil
		}
	}
	if allowBool {
		return "", refuse(field + " value must be a string, number or boolean")
	}
	return "", refuse(field + " must be a string or number")
}

// applyFieldFilters maps custom_fields entries onto IssueFilter's Fields/FieldFrom/FieldTo/FieldEmpty.
func (c *call) applyFieldFilters(ctx context.Context, p service.Project, f *service.IssueFilter, values map[string]any) error {
	full, err := c.fullProject(ctx, p.ID)
	if err != nil {
		return err
	}
	for _, ref := range slices.Sorted(maps.Keys(values)) {
		cf, err := pick("custom field", ref, full.Fields, func(cf service.CustomField) (string, []string) { return cf.ID, []string{cf.Name} })
		if err != nil {
			return err
		}
		delete(f.Fields, cf.ID)
		delete(f.FieldFrom, cf.ID)
		delete(f.FieldTo, cf.ID)
		delete(f.FieldEmpty, cf.ID)
		raw := values[ref]
		if raw == nil {
			setMap(&f.FieldEmpty, cf.ID, "true")
			continue
		}
		if obj, ok := raw.(map[string]any); ok {
			if len(obj) == 0 {
				return refuse("custom field " + service.QuoteName(cf.Name) + " object needs from, to or empty")
			}
			for _, k := range slices.Sorted(maps.Keys(obj)) {
				switch k {
				case "empty":
					b, ok := obj[k].(bool)
					if !ok {
						return refuse("custom field " + service.QuoteName(cf.Name) + " empty must be true or false")
					}
					setMap(&f.FieldEmpty, cf.ID, strconv.FormatBool(b))
				case "from", "to":
					s, err := scalarText(service.QuoteName(cf.Name)+" "+service.QuoteName(k), obj[k], false)
					if err != nil {
						return err
					}
					if strings.TrimSpace(s) == "" {
						return refuse("custom field " + service.QuoteName(cf.Name) + " " + service.QuoteName(k) + " is empty")
					}
					if k == "from" {
						setMap(&f.FieldFrom, cf.ID, s)
					} else {
						setMap(&f.FieldTo, cf.ID, s)
					}
				default:
					return refuse("custom field " + service.QuoteName(cf.Name) + " supports from, to or empty, not " + service.QuoteName(k))
				}
			}
			continue
		}
		var items terms
		if arr, ok := raw.([]any); ok {
			if len(arr) == 0 {
				return refuse("custom field " + service.QuoteName(cf.Name) + " has an empty list")
			}
			for _, el := range arr {
				s, err := scalarText(service.QuoteName(cf.Name), el, true)
				if err != nil {
					return err
				}
				items = append(items, s)
			}
		} else {
			s, err := scalarText(service.QuoteName(cf.Name), raw, true)
			if err != nil {
				return err
			}
			items = terms{s}
		}
		not, refs, err := splitNeg("custom field "+service.QuoteName(cf.Name), items)
		if err != nil {
			return err
		}
		if cf.Type == "user" {
			if len(refs) == 1 && strings.EqualFold(refs[0], "none") {
				setMap(&f.FieldEmpty, cf.ID, strconv.FormatBool(!not))
				continue
			}
			for i, r := range refs {
				if strings.EqualFold(r, "none") {
					return refuse("For an empty " + service.QuoteName(cf.Name) + ", pass null or {\"empty\": true}")
				}
				id, err := c.person(ctx, p.WorkspaceID, r)
				if err != nil {
					return err
				}
				refs[i] = id
			}
		}
		for i, r := range refs {
			refs[i] = strings.ReplaceAll(r, ",", `\,`)
		}
		setMap(&f.Fields, cf.ID, strings.Join(negate(refs, not), ","))
	}
	return nil
}

func (c *call) listTasks(ctx context.Context, in listTasks) (any, error) {
	var workspaceID, projectID string
	var projects []service.Project
	if in.Project != "" {
		p, err := c.projectMeta(ctx, in.Project, in.Workspace)
		if err != nil {
			return nil, err
		}
		workspaceID, projectID, projects = p.WorkspaceID, p.ID, []service.Project{p}
	} else {
		w, err := c.workspace(ctx, in.Workspace)
		if err != nil {
			return nil, err
		}
		workspaceID = w.ID
		if projects, err = c.projectsLite(ctx, workspaceID); err != nil {
			return nil, err
		}
	}
	var err error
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
	singleProject := projectID
	if singleProject == "" && len(f.ProjectID) == 1 {
		singleProject = f.ProjectID[0]
	}
	for _, v := range []struct {
		field   string
		value   terms
		allowed []string
		into    *[]string
	}{
		{"category", in.Category, []string{"backlog", "todo", "in_progress", "done"}, &f.Category},
		{"priority", in.Priority, []string{"none", "low", "medium", "high", "urgent"}, &f.Priority},
		{"agent_state", in.AgentState, []string{"needs_approval", "queued", "working", "not_started", "quiet", "waiting", "stopped", "none"}, &f.AgentState},
	} {
		not, refs, err := splitNeg(v.field, v.value)
		if err != nil {
			return nil, err
		}
		if len(refs) == 0 {
			continue
		}
		ids, err := pickAllowed(v.field, refs, v.allowed)
		if err != nil {
			return nil, err
		}
		*v.into = negate(ids, not)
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
	f.Limit, f.Offset = min(max(in.Limit, 0), 200), max(in.Offset, 0)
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
	if in.Active != "" {
		if f.ActivitySince, err = when("activity_since", in.Active); err != nil {
			return nil, err
		}
	}
	if not, refs, err := splitNeg("status", in.Status); err != nil {
		return nil, err
	} else if len(refs) > 0 {
		ids, err := matchingMany("status", refs, projects, func(p service.Project) []service.Status { return p.Statuses }, statusKeys)
		if err != nil {
			return nil, err
		}
		f.StatusID = negate(ids, not)
	}
	if not, refs, err := splitNeg("type", in.Type); err != nil {
		return nil, err
	} else if len(refs) > 0 {
		ids, err := matchingMany("type", refs, projects, func(p service.Project) []service.IssueType { return p.Types }, typeKeys)
		if err != nil {
			return nil, err
		}
		f.TypeID = negate(ids, not)
	}
	for _, v := range []struct {
		field string
		value terms
		into  *[]string
	}{{"assignee", in.Assignee, &f.AssigneeID}, {"reporter", in.Reporter, &f.ReporterID}} {
		not, refs, err := splitNeg(v.field, v.value)
		if err != nil {
			return nil, err
		}
		if len(refs) == 0 {
			continue
		}
		ids := make([]string, len(refs))
		for i, r := range refs {
			id, err := c.person(ctx, workspaceID, r)
			if err != nil {
				return nil, err
			}
			ids[i] = cmp.Or(id, "none")
		}
		*v.into = negate(ids, not)
	}
	if not, refs, err := splitNeg("label", in.Label); err != nil {
		return nil, err
	} else if len(refs) > 0 {
		ids, err := c.labelIDs(ctx, workspaceID, refs)
		if err != nil {
			return nil, err
		}
		f.LabelID = negate(ids, not)
	}
	if not, refs, err := splitNeg("sprint", in.Sprint); err != nil {
		return nil, err
	} else if len(refs) > 0 {
		ids := make([]string, len(refs))
		for i, r := range refs {
			if strings.EqualFold(r, "active") || strings.EqualFold(r, "none") {
				ids[i] = strings.ToLower(r)
				continue
			}
			if singleProject == "" {
				return nil, refuse("Say which project the sprint is in")
			}
			id, err := c.sprintID(ctx, singleProject, r)
			if err != nil {
				return nil, err
			}
			ids[i] = id
		}
		f.SprintID = negate(ids, not)
	}
	if not, refs, err := splitNeg("release", in.Release); err != nil {
		return nil, err
	} else if len(refs) > 0 {
		ids := make([]string, len(refs))
		for i, r := range refs {
			if strings.EqualFold(r, "none") {
				ids[i] = "none"
				continue
			}
			if singleProject == "" {
				return nil, refuse("Say which project the release is in")
			}
			found, err := c.releaseIDs(ctx, singleProject, []string{r})
			if err != nil {
				return nil, err
			}
			ids[i] = found[0]
		}
		f.ReleaseID = negate(ids, not)
	}
	if not, refs, err := splitNeg("parent", in.Parent); err != nil {
		return nil, err
	} else if len(refs) > 0 {
		c.a.WorkspaceID = workspaceID
		ids := make([]string, len(refs))
		for i, r := range refs {
			if strings.EqualFold(r, "none") {
				ids[i] = "none"
				continue
			}
			d, err := c.s.Issue(ctx, c.a, r)
			if err != nil {
				return nil, err
			}
			ids[i] = d.ID
		}
		f.ParentID = negate(ids, not)
	}
	if len(in.Fields) > 0 {
		if singleProject == "" {
			return nil, refuse("Say which project the custom fields are in")
		}
		p, err := c.projectByID(ctx, singleProject)
		if err != nil {
			return nil, err
		}
		if err := c.applyFieldFilters(ctx, p, &f, in.Fields); err != nil {
			return nil, err
		}
	}
	list, err := c.s.Issues(ctx, c.a, workspaceID, f)
	if err != nil {
		return nil, err
	}
	tasks, err := c.view(ctx, list.Items)
	if err != nil {
		return nil, err
	}
	var shown any = tasks
	if in.Outline {
		short := make([]taskOutline, len(tasks))
		for i, t := range tasks {
			short[i] = taskOutline{Key: t.Key, Title: t.Title, Status: t.Status, Assignee: t.Assignee, AssigneeID: t.AssigneeID}
		}
		shown = short
	}
	out := map[string]any{"tasks": shown, "total": list.Total}
	if cut := offsetCut("tasks", f.Offset, len(tasks), list.Total); cut != "" {
		out["cut"] = cut
	}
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
	out := struct {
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
	return out, nil
}

func (t *toolset) tasks() {
	addSchema(t, "list_tasks", reads, "Find tasks; list fields: string/array (! excludes). outline: key, title, status, assignee only.", listTasksSchema(),
		func(ctx context.Context, c *call, in listTasks) (any, error) { return c.listTasks(ctx, in) })

	type getTask struct {
		TaskID     string   `json:"task_id,omitempty" jsonschema:"key/ID"`
		QuestionID string   `json:"question_id,omitempty" jsonschema:"standalone question ID"`
		Workspace  string   `json:"workspace,omitempty"`
		Include    []string `json:"include,omitempty" jsonschema:"handover (newest note), handovers (all), comments, blockers, pages, code (pull requests, commits, builds)"`
		Download   bool     `json:"download,omitempty" jsonschema:"description URL"`
	}
	get := func(ctx context.Context, c *call, in getTask) (any, error) {
		if in.QuestionID != "" && in.TaskID == "" {
			if in.Download {
				return nil, refuse("download is only for tasks")
			}
			x, err := c.s.Question(ctx, c.a, in.QuestionID)
			if err != nil {
				return nil, err
			}
			c.s.TryMarkQuestionSeen(ctx, c.a, &x)
			c.s.HoldQuestionWake(ctx, c.a, requestOf(ctx).session, programOf(ctx), x)
			c.s.MarkConversationOpened(ctx, c.a, x.ID, "")
			p, err := c.questionProject(ctx, x)
			if err != nil {
				return nil, err
			}
			people, err := c.peopleFor(ctx, p.WorkspaceID, questionPersonIDs(x)...)
			if err != nil {
				return nil, err
			}
			if x.Kind == kindPlan {
				return asked{Plan: planView(people, x)}, nil
			}
			res := asked{Question: questionView(people, x)}
			if x.State == "open" && x.WaitFor == "all" && len(x.Receivers) > 0 {
				res.Next = waitForAllNext
			}
			return res, nil
		}
		if in.TaskID == "" {
			return nil, refuse("Give task_id or question_id")
		}
		if in.Download && len(in.Include) > 0 {
			return nil, refuse("download cannot be combined with include")
		}
		d, _, err := c.task(ctx, TaskRef{TaskID: in.TaskID, Workspace: in.Workspace})
		if err != nil {
			return nil, err
		}
		if in.Download {
			ticket, err := c.s.PrepareIssueDownload(ctx, c.a, d.ID)
			if err != nil {
				return nil, err
			}
			v, err := c.one(ctx, d.Issue)
			if err != nil {
				return nil, err
			}
			return struct {
				task
				Size        int    `json:"size"`
				DownloadURL string `json:"download_url"`
				ExpiresAt   string `json:"expires_at"`
				Method      string `json:"method"`
				Next        string `json:"next"`
			}{v, len(d.Description), ticket.DownloadURL, at(ticket.ExpiresAt), ticket.Method, ticket.Next}, nil
		}
		return c.detail(ctx, d, in.Include)
	}
	add(t, "get_task", reads, "Read one task (or question_id). With include, stays within 12 KB; cut says what was shortened.", get)
	t.claiming()
	t.asking()

	type create struct {
		Project   string `json:"project" jsonschema:"key/name/ID"`
		Workspace string `json:"workspace,omitempty"`
		Title     string `json:"title"`
		PageID    string `json:"page_id,omitempty" jsonschema:"source wiki page"`
		Template  string `json:"template,omitempty" jsonschema:"template name/ID"`
		taskFields
		Plan []map[string]any `json:"plan,omitempty" jsonschema:"up to 50 subtasks below this, all or none; fields except project plus ref, parent (ref/key/none; default this), blocked_by (refs/keys)"`
	}
	add(t, "create_task", adds, "Create task (search first). Set dates/required fields. Without status: complete=planned, incomplete=backlog.",
		func(ctx context.Context, c *call, in create) (any, error) {
			p, err := c.projectMeta(ctx, in.Project, in.Workspace)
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
			if input.AssigneeID != nil && *input.AssigneeID != "" {
				if note, nErr := c.s.AgentLimitNote(ctx, c.a, p.ID, *input.AssigneeID); nErr == nil && note != "" {
					out.Next = strings.TrimSpace(note + " " + out.Next)
				}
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
		Revision *int64  `json:"revision,omitempty" jsonschema:"read revision; guards title/description"`
		Handover *struct {
			Done     string `json:"done,omitempty"`
			NotDone  string `json:"not_done,omitempty"`
			Where    string `json:"where,omitempty" jsonschema:"branch, PR, files"`
			WatchOut string `json:"watch_out,omitempty"`
		} `json:"handover,omitempty" jsonschema:"new note; earlier ones stay"`
		Doing *string `json:"doing,omitempty" jsonschema:"one-line status; empty clears"`
		textParts
		taskFields
	}
	add(t, "update_task", changes, "Update given fields. Add handover when stopping early; send revision for title/description.",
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
		Title string `json:"title,omitempty" jsonschema:"default: source title"`
	}
	add(t, "duplicate_task", adds, "Copy task in its project (no comments, time, relations, subtasks).",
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
		TaskIDs   []string `json:"task_ids" jsonschema:"keys/IDs, max 100"`
		Workspace string   `json:"workspace,omitempty" jsonschema:"if ambiguous"`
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
	add(t, "update_tasks", changes, "Bulk update tasks (values as update_task); refusals in failed. Use save_release for releases.",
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
		URL   string  `json:"url" jsonschema:"http/https"`
		Title string  `json:"title,omitempty"`
		Kind  string  `json:"kind,omitempty" jsonschema:"link (default) or pull_request"`
		State *string `json:"state,omitempty" jsonschema:"PR: open, draft, merged, closed"`
	}
	add(t, "add_task_link", adds, "Attach URL to task (use kind pull_request for PRs). Connected repos match PRs/commits automatically.",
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
		LinkID string  `json:"link_id" jsonschema:"from get_task urls"`
		Title  *string `json:"title,omitempty"`
		State  *string `json:"state,omitempty" jsonschema:"PR: open, draft, merged, closed"`
	}
	add(t, "update_task_link", changes, "Update link title or PR state.",
		func(ctx context.Context, c *call, in editLink) (any, error) {
			u, err := c.s.UpdateIssueURL(ctx, c.a, in.LinkID, service.IssueURLChange{Title: in.Title, State: in.State})
			if err != nil {
				return nil, err
			}
			return linkView(u), nil
		})
	type dropLink struct {
		LinkID string `json:"link_id" jsonschema:"from get_task urls"`
	}
	add(t, "delete_task_link", deletes, "Remove link from task.",
		func(ctx context.Context, c *call, in dropLink) (any, error) {
			return done, c.s.DeleteIssueURL(ctx, c.a, in.LinkID)
		})

	type setStatus struct {
		TaskRef
		Status    string  `json:"status" jsonschema:"name/ID"`
		StartDate *string `json:"start_date,omitempty"`
		DueDate   *string `json:"due_date,omitempty" jsonschema:"YYYY-MM-DD, if unset"`
	}
	add(t, "update_task_status", changes, "Set status (review when checkable, done when finished).",
		func(ctx context.Context, c *call, in setStatus) (any, error) {
			return c.set(ctx, in.TaskRef, taskFields{Status: &in.Status, StartDate: in.StartDate, DueDate: in.DueDate})
		})
	type setAssignee struct {
		TaskRef
		Assignee string `json:"assignee" jsonschema:"name (Name · Owner)/email/ID/me/none"`
	}
	add(t, "update_task_assignee", changes, "Set assignee; assigning an agent may start it.",
		func(ctx context.Context, c *call, in setAssignee) (any, error) {
			return c.set(ctx, in.TaskRef, taskFields{Assignee: &in.Assignee})
		})
	type move struct {
		TaskRef
		Project string  `json:"project,omitempty" jsonschema:"default: same"`
		Status  string  `json:"status,omitempty" jsonschema:"in destination"`
		Type    string  `json:"type,omitempty" jsonschema:"in other project"`
		Sprint  *string `json:"sprint,omitempty" jsonschema:"name/ID/active/none; same project"`
		After   *string `json:"after_task_id,omitempty" jsonschema:"empty: first; same project"`
	}
	add(t, "move_task", changes, "Move task within project or to another project (changes key).",
		func(ctx context.Context, c *call, in move) (any, error) {
			d, from, err := c.task(ctx, in.TaskRef)
			if err != nil {
				return nil, err
			}
			to := from
			if in.Project != "" {
				if to, err = c.projectMeta(ctx, in.Project, from.WorkspaceID); err != nil {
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

	add(t, "delete_task", deletes, "Trash task and subtasks (only when asked; restore_item undoes).",
		func(ctx context.Context, c *call, ref TaskRef) (any, error) {
			d, _, err := c.task(ctx, ref)
			if err != nil {
				return nil, err
			}
			return done, c.s.DeleteIssue(ctx, c.a, d.ID, false)
		})

	type labelled struct {
		TaskRef
		Label string `json:"label" jsonschema:"name/ID"`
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
	add(t, "attach_label_to_task", adds, "Add label, keeping others.", change(false))
	add(t, "detach_label_from_task", changes, "Remove one label.", change(true))

	type relate struct {
		TaskRef
		Relation string `json:"relation" jsonschema:"blocks, blocked_by, relates, duplicates, duplicated_by, subtask (target becomes child)"`
		Target   string `json:"target_task_id" jsonschema:"key/ID"`
	}
	add(t, "create_task_relation", changes, "Relate task_id <relation> target_task_id. duplicates finishes task_id; duplicated_by finishes target.",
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
	add(t, "get_task_relations", reads, "Parent, subtasks and relations (with relation_id).",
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
		RelationID string `json:"relation_id" jsonschema:"from get_task_relations"`
	}
	add(t, "delete_task_relation", deletes, "Remove relation (for subtasks, clear parent via update_task).",
		func(ctx context.Context, c *call, in unrelate) (any, error) {
			return done, c.s.UnlinkIssues(ctx, c.a, in.RelationID)
		})
}

package mcp

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

// gap is something a task or page lacks. Fields have the names of the inputs.
type gap struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Count is how many boxes are open, and Change the code whose build failed.
	Count  int    `json:"count,omitempty"`
	Change string `json:"change,omitempty"`
}

// inputs maps the fields of a standard to the inputs of the tools.
var inputs = map[string]string{
	"assignee_id": "assignee", "priority": "priority", "due_date": "due_date", "start_date": "start_date", "estimate": "estimate", "label_ids": "labels",
}

const customField = "field:"

// gaps names what a task lacks. Custom fields go by their name.
func (c *call) gaps(ctx context.Context, projectID string, missing []service.StandardMissing) ([]gap, error) {
	var out []gap
	for _, m := range missing {
		id, custom := strings.CutPrefix(m.Name, customField)
		switch {
		case m.Kind == "section":
			out = append(out, gap{Kind: m.Kind, Name: m.Name})
		case custom:
			name, err := c.fieldName(ctx, projectID, id)
			if err != nil {
				return nil, err
			}
			out = append(out, gap{Kind: "custom_field", Name: name})
		default:
			out = append(out, gap{m.Kind, firstOf(inputs[m.Name], m.Name), m.Count, m.Change})
		}
	}
	return out, nil
}

// inputNames turns the fields of a standard into names of inputs, and custom
// fields into their own names.
func (c *call) inputNames(ctx context.Context, projectID string, fields []string) ([]string, error) {
	out := []string{}
	for _, name := range fields {
		if id, custom := strings.CutPrefix(name, customField); custom {
			var err error
			if name, err = c.fieldName(ctx, projectID, id); err != nil {
				return nil, err
			}
		}
		out = append(out, firstOf(inputs[name], name))
	}
	return out, nil
}

// aboutDates says how to choose dates, where one of them is missing.
const aboutDates = " Choose dates you believe in: start_date is the day work can begin, due_date that day plus a real estimate."

// nextStep tells how to add what a task lacks, or is empty.
func nextStep(t task) string {
	var fields, custom, sections []string
	dates := false
	for _, m := range t.Missing {
		switch m.Kind {
		case "section":
			sections = append(sections, `"`+m.Name+`"`)
		case "custom_field":
			custom = append(custom, `"`+m.Name+`"`)
		default:
			fields = append(fields, m.Name)
			dates = dates || strings.HasSuffix(m.Name, "_date")
		}
	}
	var todo []string
	if len(fields) > 0 {
		todo = append(todo, "set "+strings.Join(fields, ", "))
	}
	if len(custom) > 0 {
		todo = append(todo, "set custom_fields "+strings.Join(custom, ", "))
	}
	if len(sections) > 0 {
		todo = append(todo, "write "+strings.Join(sections, ", ")+" in description, each as a Markdown heading with your own text below it")
	}
	if len(todo) == 0 {
		return ""
	}
	out := "This task is not complete. Use update_task on " + t.Key + " now: " + strings.Join(todo, "; ") + "."
	if dates {
		out += aboutDates
	}
	if t.Category == "backlog" {
		out += " Until then it has to stay in the backlog. If it is planned, set the status in the same call."
	}
	return out
}

// undated says how many of these open tasks lack dates that their project asks
// for, or is empty. A subtask happens within the dates of its parent.
func (c *call) undated(ctx context.Context, issues []service.Issue) (string, error) {
	n := 0
	for _, is := range issues {
		if is.ResolvedAt != nil || (is.StartDate != nil && is.DueDate != nil) {
			continue
		}
		p, err := c.fullProject(ctx, is.ProjectID)
		if err != nil {
			return "", err
		}
		asked := p.RequiredFields[is.TypeID]
		lacks := (is.StartDate == nil && slices.Contains(asked, "start_date")) || (is.DueDate == nil && slices.Contains(asked, "due_date"))
		if lacks && !slices.ContainsFunc(p.Types, func(t service.IssueType) bool { return t.ID == is.TypeID && t.Level == "subtask" }) {
			n++
		}
	}
	if n == 0 {
		return "", nil
	}
	return strconv.Itoa(n) + " of these lack start_date or due_date. Their project asks for both: set them with update_task.", nil
}

// fieldName is the ID itself when the field is gone.
func (c *call) fieldName(ctx context.Context, projectID, id string) (string, error) {
	p, err := c.fullProject(ctx, projectID)
	if err != nil {
		return "", err
	}
	for _, f := range p.Fields {
		if f.ID == id {
			return f.Name, nil
		}
	}
	return id, nil
}

// checked tells whether something is asked of the tasks of a project, by
// standards or by the workspace, which can ask for dates alone.
func checked(p service.Project) bool { return p.StandardsEnabled || p.DatesFrom != nil }

// datesFrom is empty unless the dates have a time of their own, because the
// switch for dates and the standard ask for different things.
func datesFrom(st service.ProjectStandard) string {
	if st.DatesFrom == nil || st.AsksFrom != nil && *st.AsksFrom == *st.DatesFrom {
		return ""
	}
	return at(*st.DatesFrom)
}

// sectionGaps is gaps for pages, which have no fields.
func sectionGaps(missing []service.StandardMissing) []gap {
	var out []gap
	for _, m := range missing {
		out = append(out, gap{Kind: m.Kind, Name: m.Name})
	}
	return out
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// maxGuidance keeps a refusal short. The whole text is in the standard.
const maxGuidance = 200

var listMark = regexp.MustCompile(`^\s*([-*+]|\d+[.)])\s+(\[[ xX]\]\s*)?`)

// oneLine joins the lines of a guidance, without list marks.
func oneLine(text string) string {
	var b strings.Builder
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(listMark.ReplaceAllString(line, ""))
		if line == "" {
			continue
		}
		if b.Len() > 0 {
			if !strings.ContainsAny(b.String()[b.Len()-1:], ".,:;?!") {
				b.WriteString(".")
			}
			b.WriteString(" ")
		}
		b.WriteString(line)
	}
	r := []rune(b.String())
	if len(r) > maxGuidance {
		return strings.TrimSpace(string(r[:maxGuidance])) + "..."
	}
	return string(r)
}

// unmet turns a refusal by a standard into instructions that an agent can
// follow. message is that of the service, which starts with the key of the
// issue when it is not the one that was asked for.
func unmet(tool, message string, missing []service.StandardMissing) error {
	about := "The task"
	if key, _, ok := strings.Cut(message, ": Missing "); ok {
		about = key
	}
	// move_task has no input for the dates.
	if _, advice, ok := strings.Cut(message, ". Give "); ok && tool != "move_task" {
		var lacks []string
		for _, m := range missing {
			if m.Name == "start_date" || m.Name == "due_date" {
				lacks = append(lacks, "no "+m.Label)
			}
		}
		if len(lacks) == len(missing) {
			return errors.New("standard_unmet: " + about + " has " + strings.Join(lacks, " and ") + ". Give " + advice + ".")
		}
	}
	var sections, fields, custom []string
	for _, m := range missing {
		name := firstOf(m.Label, m.Name)
		switch {
		case m.Kind == "section":
			s := service.QuoteName(name)
			if g := oneLine(m.Guidance); g != "" {
				s += " (" + g + ")"
			}
			sections = append(sections, s)
		case strings.HasPrefix(m.Name, customField):
			custom = append(custom, service.QuoteName(name))
		default:
			fields = append(fields, firstOf(inputs[m.Name], name))
		}
	}
	page := strings.HasSuffix(tool, "_page")
	if page {
		about = "The page"
	}
	var b strings.Builder
	b.WriteString("standard_unmet: " + about + " is not complete.")
	for _, list := range []struct {
		title string
		names []string
	}{{"Missing sections", sections}, {"Missing fields", fields}, {"Missing custom_fields", custom}} {
		if len(list.names) > 0 {
			b.WriteString(" " + list.title + ": " + strings.Join(list.names, ", ") + ".")
		}
	}
	if len(sections) > 0 {
		text := "description"
		if page {
			text = "body"
		}
		b.WriteString(" Write each section in " + text + " as a Markdown heading with your own text below it")
		if len(fields)+len(custom) > 0 {
			b.WriteString(", set the fields")
		}
	} else {
		b.WriteString(" Set the fields")
	}
	switch {
	case page:
		b.WriteString(", and send the whole text together with this change, or keep the page as a draft.")
	case tool == "create_task":
		b.WriteString(", and send them together with this change. Or create it in a backlog status without an agent as assignee, and complete it later.")
	case tool == "update_task":
		b.WriteString(", and send them together with this change.")
	case tool == "move_task":
		b.WriteString(" with update_task, then move it again. Or move it to a backlog status without an agent as assignee, and complete it there.")
	default:
		b.WriteString(" with update_task, which can also make this change in the same call.")
	}
	if slices.Contains(fields, "start_date") || slices.Contains(fields, "due_date") {
		b.WriteString(aboutDates)
	}
	b.WriteString(" get_project_standards has the full standard.")
	return errors.New(b.String())
}

// beforeDone says what each rule before done asks of an agent, and what to do when it is
// not met.
var beforeDone = map[string]struct{ asks, next string }{
	service.DoneChecked: {`description has a section "How it was checked" with what you ran and what you saw`,
		`write a section "How it was checked" in description with what you really ran and saw, which can go in the same call as the status`},
	service.DoneBoxes: {"every box in description is ticked",
		"finish what the open boxes say and tick them with update_task. Tick nothing that is not true"},
	service.DoneCode: {"its code is merged and the build of that did not fail, where the project has a repository. The pull request names the key in its title or branch: a link that you add is no proof",
		"have the code of this task merged, with its key in the title or branch of the pull request. Kura sees that within 5 minutes. When its build failed, repair it first"},
	service.DoneOther: {"a person or another agent finishes it than the one that worked on it; an agent cannot finish one that nobody ever took",
		"leave a handover note that says what to look at, and let a person or another agent finish it"},
}

// doneRules turns the rules of a standard into sentences.
func doneRules(names []string) (out []string) {
	for _, name := range names {
		out = append(out, beforeDone[name].asks)
	}
	return out
}

// notDone tells what to do about a task that cannot be finished yet, for the tool that was
// called. message is that of the service, which has the facts.
func notDone(tool, message string, missing []service.StandardMissing) error {
	return errors.New("done_unmet: " + strings.TrimRight(message, ".") + ". " + nextBeforeDone(tool, missing))
}

func nextBeforeDone(tool string, missing []service.StandardMissing) string {
	const person = " Only a person can finish it without this, in the web app and with a reason."
	var steps []string
	for _, m := range missing {
		steps = append(steps, beforeDone[m.Name].next)
	}
	todo := strings.Join(steps, "; ")
	switch tool {
	case "create_task":
		return "No task was made. Next: create it with a status that is not done, and finish it with update_task when nothing of this is missing." + person
	case "move_task":
		return "The task was not moved. Next: move it with a status that is not done. Before it can be done there: " + todo + "." + person
	}
	return "Next: " + todo + ". Until then the task keeps its status." + person
}

// template finds a page template that can be used in a wiki.
func (c *call) template(ctx context.Context, sp service.Space, ref string) (service.Template, error) {
	all, err := c.templates(ctx, sp.WorkspaceID, deref(sp.ProjectID))
	if err != nil {
		return service.Template{}, err
	}
	return pick("template", ref, all, func(t service.Template) (string, []string) { return t.ID, []string{t.Name} })
}

// templates lists those of a project and those of the whole workspace. Without
// a project it lists only the latter.
func (c *call) templates(ctx context.Context, workspaceID, projectID string) ([]service.Template, error) {
	all, err := c.s.Templates(ctx, c.a, workspaceID)
	if err != nil {
		return nil, err
	}
	var out []service.Template
	for _, t := range all {
		if t.ProjectID == nil || *t.ProjectID == projectID {
			out = append(out, t)
		}
	}
	return out, nil
}

type sectionView struct {
	Heading  string `json:"heading"`
	Required bool   `json:"required"`
	Guidance string `json:"guidance,omitempty"`
}

func sectionViews(sections []service.StandardSection) []sectionView {
	out := []sectionView{}
	for _, s := range sections {
		out = append(out, sectionView{s.Heading, s.Required, s.Guidance})
	}
	return out
}

type pageTemplate struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// ProjectID is empty for a template of the whole workspace.
	ProjectID string        `json:"project_id,omitempty"`
	Body      string        `json:"body"`
	Sections  []sectionView `json:"sections"`
}

// taskTemplate is what create_task can start from. Subtasks are the titles of the tasks that
// it makes below the first one, and MoreSubtasks is the number of those without a title here.
type taskTemplate struct {
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Title        string   `json:"title"`
	Subtasks     []string `json:"subtasks,omitempty"`
	MoreSubtasks int      `json:"more_subtasks,omitempty"`
}

// mostSubtasks is how many titles of subtasks all templates of an answer have together. They
// share it equally, and one alone has room for all that a template can have.
const mostSubtasks = 100

// fewerSubtasks keeps many templates from filling an answer. create_task names every subtask
// that it makes.
func fewerSubtasks(all []taskTemplate) {
	with := 0
	for _, t := range all {
		if len(t.Subtasks) > 0 {
			with++
		}
	}
	for i := range all {
		t := &all[i]
		if len(t.Subtasks) == 0 {
			continue
		}
		most := min(len(t.Subtasks), max(1, mostSubtasks/with))
		t.MoreSubtasks = len(t.Subtasks) - most
		t.Subtasks = slices.Clone(t.Subtasks[:most])
		for j, title := range t.Subtasks {
			t.Subtasks[j] = shortTitle(title)
		}
	}
}

func (c *call) taskTemplates(ctx context.Context, p service.Project, typeID string) ([]taskTemplate, error) {
	all, err := c.s.IssueTemplates(ctx, c.a, p.ID)
	if err != nil {
		return nil, err
	}
	out := []taskTemplate{}
	for _, t := range all {
		i := slices.IndexFunc(p.Types, func(o service.IssueType) bool { return o.ID == t.TypeID })
		if i >= 0 && (typeID == "" || typeID == t.TypeID) {
			out = append(out, taskTemplate{Name: t.Name, Type: p.Types[i].Name, Title: t.Title, Subtasks: t.SubIssues})
		}
	}
	fewerSubtasks(out)
	return out, nil
}

func (t *toolset) standards() {
	type ask struct {
		inProject
		Type string `json:"type,omitempty" jsonschema:"name or ID; all types when not given"`
	}
	add(t, "get_project_standards", reads, "What a complete task or page of a project has: the starting text, sections with guidance, required fields, what is asked before_done, task and page templates. Read it before you write one. With enabled false it is only a suggestion. Tasks older than for_tasks_created_from are not checked; do not fill them in unasked.",
		func(ctx context.Context, c *call, in ask) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			only := ""
			if in.Type != "" {
				if only, err = typeID(p, in.Type); err != nil {
					return nil, err
				}
			}
			all, err := c.s.ProjectStandards(ctx, c.a, p.ID)
			if err != nil {
				return nil, err
			}
			type standard struct {
				Type     string        `json:"type"`
				Body     string        `json:"body"`
				Sections []sectionView `json:"sections"`
				Fields   []string      `json:"required_fields"`
				Done     []string      `json:"before_done,omitempty"`
				From     string        `json:"for_tasks_created_from,omitempty"`
				Dates    string        `json:"dates_for_tasks_created_from,omitempty"`
			}
			standards := []standard{}
			for _, one := range all {
				i := slices.IndexFunc(p.Types, func(t service.IssueType) bool { return t.ID == one.TypeID })
				if i < 0 || (only != "" && only != one.TypeID) {
					continue
				}
				if checked(p) {
					one = one.Holding(p.StandardsEnabled)
				}
				fields, err := c.inputNames(ctx, p.ID, one.Fields)
				if err != nil {
					return nil, err
				}
				v := standard{p.Types[i].Name, one.Body, sectionViews(one.Sections), fields, nil, atPtr(one.AsksFrom), ""}
				if checked(p) {
					v.Dates, v.Done = datesFrom(one), doneRules(one.Done)
				}
				standards = append(standards, v)
			}
			templates, err := c.templates(ctx, p.WorkspaceID, p.ID)
			if err != nil {
				return nil, err
			}
			pages := []pageTemplate{}
			for _, t := range templates {
				v := pageTemplate{t.ID, t.Name, deref(t.ProjectID), t.Body, sectionViews(t.Sections)}
				if checked(p) && !p.StandardsEnabled {
					// Only dates are asked for, and pages have none.
					for i := range v.Sections {
						v.Sections[i].Required = false
					}
				}
				pages = append(pages, v)
			}
			tasks, err := c.taskTemplates(ctx, p, only)
			if err != nil {
				return nil, err
			}
			return map[string]any{"enabled": checked(p), "standards": standards, "task_templates": tasks, "page_templates": pages}, nil
		})

	type save struct {
		inWiki
		Template *string `json:"template,omitempty" jsonschema:"name or ID of one to change; absent makes a new one"`
		Name     *string `json:"name,omitempty"`
		Body     *string `json:"body,omitempty" jsonschema:"Markdown with headings; the text below a heading says what to write there"`
	}
	add(t, "save_page_template", changes, "Make or change a page template, when pages of one kind keep getting the same headings. Only people can make headings required.",
		func(ctx context.Context, c *call, in save) (any, error) {
			sp, err := c.wiki(ctx, in.inWiki)
			if err != nil {
				return nil, err
			}
			input := service.TemplateInput{Name: in.Name, Body: in.Body}
			var out service.Template
			if deref(in.Template) == "" {
				if in.Name == nil {
					return nil, refuse("Give name for a new template, or template to change one")
				}
				input.ProjectID = sp.ProjectID
				out, err = c.s.CreateTemplate(ctx, c.a, sp.WorkspaceID, input)
			} else {
				if out, err = c.template(ctx, sp, *in.Template); err == nil {
					out, err = c.s.UpdateTemplate(ctx, c.a, out.ID, input, nil)
				}
			}
			if err != nil {
				return nil, err
			}
			return pageTemplate{out.ID, out.Name, deref(out.ProjectID), out.Body, sectionViews(out.Sections)}, nil
		})
}

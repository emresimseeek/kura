package service

import (
	"cmp"
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

// Templates for issues. An issue is saved as one, together with what stands below it, and
// new issues are made from it. Nothing connects the two after that.
// docs/api.md, "Issue templates", has the rules.

// maxTemplates is how many issue templates a project can have, and maxTemplateText how many
// bytes their texts have together, because every form for a new issue loads all of them.
const (
	maxTemplates    = 50
	maxTemplateText = 1_000_000
)

var errTemplateText = invalid("The texts of all issue templates of a project can have " + strconv.Itoa(maxTemplateText) + " bytes together. Shorten one or delete a template")

// IssueTemplate is a template as a form needs it. What it had and cannot be used any more
// is named in LeftOut.
type IssueTemplate struct {
	ID          string         `json:"id"`
	ProjectID   string         `json:"project_id"`
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	TypeID      string         `json:"type_id"`
	Priority    string         `json:"priority" enum:"none,low,medium,high,urgent"`
	AssigneeID  *string        `json:"assignee_id"`
	Estimate    *float64       `json:"estimate"`
	LabelIDs    []string       `json:"label_ids"`
	Fields      map[string]any `json:"fields" doc:"Values by custom field ID"`
	SubIssues   []string       `json:"sub_issues" doc:"The titles of all issues below it, in their order"`
	LeftOut     []LeftOut      `json:"left_out"`
	IsDefault   bool           `json:"is_default" doc:"The form of the web app starts with it"`
	CreatedBy   *string        `json:"created_by"`
	CreatedAt   int64          `json:"created_at"`
	UpdatedAt   int64          `json:"updated_at"`
}

// LeftOut is something of a template that is gone or no longer allowed.
type LeftOut struct {
	Field string `json:"field" enum:"type,assignee,label,field"`
	Name  string `json:"name" doc:"What it was called when the template was saved. Empty for an assignee whose account was deleted"`
}

type IssueTemplateInput struct {
	Name      *string `json:"name,omitempty" doc:"Up to 80 characters, unique in the project"`
	IsDefault *bool   `json:"is_default,omitempty" doc:"Not for a template with sub-issues. The one before is no longer the default"`
}

// NewIssueInput makes an issue, and with a template also those below it.
type NewIssueInput struct {
	IssueInput
	Template string `json:"template,omitempty" doc:"The ID or name of an issue template of the project. What is given beside it wins, also when it is empty"`
}

// NewIssue is the issue that was made.
type NewIssue struct {
	IssueDetail
	SubIssues []SubIssue `json:"sub_issues" doc:"Those that came from the template, in its order"`
	LeftOut   []LeftOut  `json:"left_out"`
}

type SubIssue struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	Title    string `json:"title"`
	StatusID string `json:"status_id"`
}

// templateRow is a row of issue_templates.
type templateRow struct {
	ID          string  `db:"id"`
	ProjectID   string  `db:"project_id"`
	Name        string  `db:"name"`
	NameKey     string  `db:"name_key"`
	Title       string  `db:"title"`
	Description string  `db:"description"`
	FieldsRaw   string  `db:"fields"`
	ChildrenRaw string  `db:"children"`
	IsDefault   bool    `db:"is_default"`
	Rank        string  `db:"rank"`
	CreatedBy   *string `db:"created_by"`
	CreatedAt   int64   `db:"created_at"`
	UpdatedAt   int64   `db:"updated_at"`
}

// templateIssue is an issue in the JSON of a template: in fields the topmost one, whose
// title and description have columns, and in children one below it. What it points at is
// named too, because it can be gone when somebody uses the template. The name of an assignee
// is only there from a file, because it must not outlive the account.
type templateIssue struct {
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Type        templateType    `json:"type"`
	Priority    string          `json:"priority"`
	Assignee    *templateRef    `json:"assignee,omitempty"`
	Labels      []templateRef   `json:"labels,omitempty"`
	Estimate    *float64        `json:"estimate,omitempty"`
	Fields      []templateField `json:"fields,omitempty"`
	// Outside says that a stranger wrote the text, as in issues.
	Outside bool `json:"outside,omitempty"`
	// Above is the place in children of the one above it, from 1. 0 is the topmost issue.
	Above int `json:"above,omitempty"`
}

type templateRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type templateType struct {
	templateRef
	Level string `json:"level"`
}

type templateField struct {
	templateRef
	Value any `json:"value"`
}

func (r templateRow) top() templateIssue {
	t := fromJSON[templateIssue](r.FieldsRaw)
	t.Title, t.Description = r.Title, r.Description
	return t
}

func (r templateRow) children() []templateIssue { return fromJSON[[]templateIssue](r.ChildrenRaw) }

// textSize is how many bytes of text the issues of a template have. Names and IDs do not
// count, because they change on the way into another project.
func textSize(issues ...templateIssue) (bytes int) {
	for _, t := range issues {
		bytes += len(t.Title) + len(t.Description)
		for _, f := range t.Fields {
			if text, ok := f.Value.(string); ok {
				bytes += len(text)
			}
		}
	}
	return bytes
}

// templateParts is what the templates of a project can point at.
type templateParts struct {
	types  []IssueType
	labels []Label
	people map[string]bool
	// names are those of the assignees who are not among people. A deleted account has none.
	names  map[string]string
	fields []CustomField
}

func (s *Service) templateParts(ctx context.Context, q *store.Q, p Project, rows ...templateRow) (parts templateParts, err error) {
	if err := q.Select(ctx, &parts.types, `SELECT `+typeColumns+` FROM issue_types WHERE project_id = ? ORDER BY rank, id`, p.ID); err != nil {
		return parts, err
	}
	if err := q.Select(ctx, &parts.labels, `SELECT id, workspace_id, name, color FROM labels WHERE workspace_id = ?`, p.WorkspaceID); err != nil {
		return parts, err
	}
	if parts.people, err = s.audience(ctx, q, p.WorkspaceID, p.ID); err != nil {
		return parts, err
	}
	parts.names = map[string]string{}
	var gone []string
	for _, r := range rows {
		for _, t := range append(r.children(), r.top()) {
			if t.Assignee != nil && !parts.people[t.Assignee.ID] {
				gone = append(gone, t.Assignee.ID)
			}
		}
	}
	if len(gone) > 0 {
		var named []templateRef
		if err := q.SelectIn(ctx, &named, `SELECT id, name FROM users WHERE id IN (?)`, gone); err != nil {
			return parts, err
		}
		for _, u := range named {
			parts.names[u.ID] = u.Name
		}
	}
	parts.fields, err = projectFields(ctx, q, p.ID)
	return parts, err
}

// kind finds the type of an issue of a template, or one that can take its place there.
// below says that it stands below another issue, and above that others stand below it.
func (parts templateParts) kind(t templateType, below, above bool) (id string, found bool) {
	fits := func(level string) bool { return !(below && level == "epic") && !(above && level == "subtask") }
	first := func(level string) string {
		if i := slices.IndexFunc(parts.types, func(o IssueType) bool { return o.Level == level && fits(level) }); i >= 0 {
			return parts.types[i].ID
		}
		return ""
	}
	if i := slices.IndexFunc(parts.types, func(o IssueType) bool { return o.ID == t.ID }); i >= 0 && fits(parts.types[i].Level) {
		return t.ID, true
	}
	return cmp.Or(first(t.Level), first("standard")), false
}

// input is what a template says about an issue, without what is gone or no longer allowed.
// An empty type is one that the caller has chosen already.
func (parts templateParts) input(t templateIssue, below, above bool) (IssueInput, []LeftOut) {
	var left []LeftOut
	in := IssueInput{Title: &t.Title, Description: &t.Description, Priority: &t.Priority, Estimate: t.Estimate, LabelIDs: &[]string{}, Fields: map[string]any{}}
	if t.Type.ID != "" {
		id, found := parts.kind(t.Type, below, above)
		if in.TypeID = &id; !found {
			left = append(left, LeftOut{"type", t.Type.Name})
		}
	}
	if t.Assignee != nil {
		if parts.people[t.Assignee.ID] {
			in.AssigneeID = &t.Assignee.ID
		} else {
			left = append(left, LeftOut{"assignee", cmp.Or(parts.names[t.Assignee.ID], t.Assignee.Name)})
		}
	}
	for _, l := range t.Labels {
		if slices.ContainsFunc(parts.labels, func(o Label) bool { return o.ID == l.ID }) {
			*in.LabelIDs = append(*in.LabelIDs, l.ID)
		} else {
			left = append(left, LeftOut{"label", l.Name})
		}
	}
	for _, v := range t.Fields {
		i := slices.IndexFunc(parts.fields, func(f CustomField) bool { return f.ID == v.ID })
		if i >= 0 && parts.takes(&parts.fields[i], v.Value) {
			in.Fields[v.ID] = v.Value
		} else {
			left = append(left, LeftOut{"field", v.Name})
		}
	}
	return in, left
}

// takes reports whether a new issue can have the value in the field.
func (parts templateParts) takes(f *CustomField, value any) bool {
	if f.check(value) != nil || f.newlyHidden(nil, value) != "" {
		return false
	}
	who, _ := value.(string)
	return f.Type != "user" || parts.people[who]
}

// inputs are those of all children, in their order.
func (parts templateParts) inputs(children []templateIssue) (out []PlannedIssue, left []LeftOut) {
	parents := map[int]bool{}
	for _, c := range children {
		parents[c.Above] = true
	}
	for i, c := range children {
		in, gone := parts.input(c, true, parents[i+1])
		in.FromTemplate = true
		e := PlannedIssue{IssueInput: in, Ref: strconv.Itoa(i + 1)}
		if c.Above > 0 {
			e.Parent = new(strconv.Itoa(c.Above))
		}
		out, left = append(out, e), append(left, gone...)
	}
	return out, left
}

// onlyOnce names everything once.
func onlyOnce(left []LeftOut) []LeftOut {
	out := []LeftOut{}
	for _, l := range left {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

func (parts templateParts) template(r templateRow) IssueTemplate {
	children := r.children()
	in, left := parts.input(r.top(), false, len(children) > 0)
	_, below := parts.inputs(children)
	t := IssueTemplate{ID: r.ID, ProjectID: r.ProjectID, Name: r.Name, Title: r.Title, Description: r.Description, TypeID: deref(in.TypeID), Priority: *in.Priority,
		AssigneeID: in.AssigneeID, Estimate: in.Estimate, LabelIDs: *in.LabelIDs, Fields: in.Fields, SubIssues: []string{}, LeftOut: onlyOnce(append(left, below...)),
		IsDefault: r.IsDefault, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	for _, c := range children {
		t.SubIssues = append(t.SubIssues, c.Title)
	}
	return t
}

// IssueTemplates lists those of a project by rank.
func (s *Service) IssueTemplates(ctx context.Context, a Actor, projectID string) ([]IssueTemplate, error) {
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, projectID, canRead)
	if err != nil {
		return nil, err
	}
	var rows []templateRow
	if err := q.Select(ctx, &rows, `SELECT * FROM issue_templates WHERE project_id = ? ORDER BY rank, id`, projectID); err != nil {
		return nil, err
	}
	parts, err := s.templateParts(ctx, q, acc.Project, rows...)
	if err != nil {
		return nil, err
	}
	out := make([]IssueTemplate, len(rows))
	for i, r := range rows {
		t := parts.template(r)
		if a.outsideConfined() {
			t.Title = ""
			t.Description = ""
			t.AssigneeID = nil
			t.Estimate = nil
			t.LabelIDs = []string{}
			t.Fields = map[string]any{}
			t.SubIssues = []string{}
			t.LeftOut = []LeftOut{}
		}
		out[i] = t
	}
	return out, nil
}

func (s *Service) announceIssueTemplates(ctx context.Context, q *store.Q, a Actor, p Project) error {
	return s.announce(ctx, q, a, projectEvent(p, "issue_template.updated"))
}

const templateTaken = "This project already has a template with this name"

func (r *templateRow) rename(name string) (err error) {
	r.Name, err = line("Template name", strings.Join(strings.Fields(name), " "), 1, 80)
	r.NameKey = typeKey(r.Name)
	return err
}

// SaveIssueTemplate makes a template from an issue and what stands below it. One with the
// same name is replaced, and keeps its ID and its place.
func (s *Service) SaveIssueTemplate(ctx context.Context, a Actor, ref, name string) (IssueTemplate, error) {
	if a.outsideConfined() {
		return IssueTemplate{}, errOutsideScope
	}
	var out IssueTemplate
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		id, err := s.lockOrder(ctx, q, a, ref)
		if err != nil {
			return err
		}
		// The issue is only read, so an agent that was stopped on it can still save it.
		is, acc, err := s.issue(ctx, q, a, id, canRead)
		if err != nil {
			return err
		}
		if _, err := s.project(ctx, q, a, is.ProjectID, canWrite); err != nil {
			return err
		}
		if is.DeletedAt != nil {
			return fail(http.StatusConflict, "deleted", "The issue is in the trash. Restore it first")
		}
		now := s.clock().UnixMilli()
		r := templateRow{ID: store.NewID(), ProjectID: is.ProjectID, CreatedBy: optional(a.UserID), CreatedAt: now}
		if err := r.rename(name); err != nil {
			return err
		}
		var rows []templateRow
		if err := q.Select(ctx, &rows, `SELECT * FROM issue_templates WHERE project_id = ?`, is.ProjectID); err != nil {
			return err
		}
		at := slices.IndexFunc(rows, func(o templateRow) bool { return o.NameKey == r.NameKey })
		if at >= 0 {
			name := r.Name
			r = rows[at]
			r.Name = name
		} else if len(rows) >= maxTemplates {
			return invalid("A project can have " + strconv.Itoa(maxTemplates) + " issue templates")
		}
		parts, err := s.templateParts(ctx, q, acc.Project)
		if err != nil {
			return err
		}
		top, children, err := wholeIssue(ctx, q, is, parts)
		if err != nil {
			return err
		}
		if r.IsDefault && len(children) > 0 {
			return invalid("The default template cannot have sub-issues. Choose another name")
		}
		size := textSize(top) + textSize(children...)
		for i, o := range rows {
			if i != at {
				size += textSize(o.top()) + textSize(o.children()...)
			}
		}
		if size > maxTemplateText {
			return errTemplateText
		}
		r.Title, r.Description = top.Title, top.Description
		top.Title, top.Description = "", ""
		r.FieldsRaw, r.ChildrenRaw, r.UpdatedAt = toJSON(top), toJSON(orEmpty(children)), now
		if at >= 0 {
			err = q.Exec(ctx, `UPDATE issue_templates SET name = ?, title = ?, description = ?, fields = ?, children = ?, updated_at = ? WHERE id = ?`,
				r.Name, r.Title, r.Description, r.FieldsRaw, r.ChildrenRaw, r.UpdatedAt, r.ID)
		} else if r.Rank, err = nextRank(ctx, q, "issue_templates", "project_id = ?", r.ProjectID); err == nil {
			err = insertIssueTemplate(ctx, q, r)
		}
		if err != nil {
			return err
		}
		out = parts.template(r)
		return s.announceIssueTemplates(ctx, q, a, acc.Project)
	})
	return out, err
}

func insertIssueTemplate(ctx context.Context, q *store.Q, r templateRow) error {
	return q.Insert(ctx, "issue_templates", "id, project_id, name, name_key, title, description, fields, children, is_default, rank, created_by, created_at, updated_at",
		r.ID, r.ProjectID, r.Name, r.NameKey, r.Title, r.Description, r.FieldsRaw, r.ChildrenRaw, r.IsDefault, r.Rank, r.CreatedBy, r.CreatedAt, r.UpdatedAt)
}

// wholeIssue reads what a template keeps of an issue and of all that stand below it, each
// after the one above it.
func wholeIssue(ctx context.Context, q *store.Q, is Issue, parts templateParts) (top templateIssue, children []templateIssue, err error) {
	below := map[string][]Issue{}
	all := []Issue{is}
	for level := []string{is.ID}; len(level) > 0; {
		var f filter
		f.in("i.parent_id", level)
		f.add("i.deleted_at IS NULL")
		found, err := selectIssues(ctx, q, `WHERE `+f.String()+` ORDER BY i.rank, i.id`, f.args...)
		if err != nil {
			return top, nil, err
		}
		level = nil
		for _, c := range found {
			below[*c.ParentID], level = append(below[*c.ParentID], c), append(level, c.ID)
		}
		if all = append(all, found...); len(all) > maxPlanIssues+1 {
			return top, nil, invalid("A template can have " + strconv.Itoa(maxPlanIssues) + " sub-issues")
		}
	}
	// The lists of issues come without their texts.
	texts, err := descriptions(ctx, q, all)
	if err != nil {
		return top, nil, err
	}
	keep := func(is Issue, above int) (templateIssue, error) {
		t := templateIssue{Title: is.Title, Description: withoutFiles(texts[is.ID]), Priority: is.Priority, Estimate: is.Estimate, Above: above}
		if i := slices.IndexFunc(parts.types, func(o IssueType) bool { return o.ID == is.TypeID }); i >= 0 {
			t.Type = templateType{templateRef{is.TypeID, parts.types[i].Name}, parts.types[i].Level}
		}
		if is.AssigneeID != nil {
			t.Assignee = &templateRef{ID: *is.AssigneeID}
		}
		for _, l := range parts.labels {
			if slices.Contains(is.LabelIDs, l.ID) {
				t.Labels = append(t.Labels, templateRef{l.ID, l.Name})
			}
		}
		for _, f := range parts.fields {
			if v, ok := is.Fields[f.ID]; ok && !isEmptyValue(v) {
				t.Fields = append(t.Fields, templateField{templateRef{f.ID, f.Name}, v})
			}
		}
		var err error
		t.Outside, err = fromOutside(ctx, q, is.ID)
		return t, err
	}
	if top, err = keep(is, 0); err != nil {
		return top, nil, err
	}
	var add func(id string, above int) error
	add = func(id string, above int) error {
		for _, c := range below[id] {
			t, err := keep(c, above)
			if err != nil {
				return err
			}
			children = append(children, t)
			if err := add(c.ID, len(children)); err != nil {
				return err
			}
		}
		return nil
	}
	return top, children, add(is.ID, 0)
}

func descriptions(ctx context.Context, q *store.Q, issues []Issue) (map[string]string, error) {
	ids := make([]string, len(issues))
	for i, is := range issues {
		ids[i] = is.ID
	}
	var rows []struct {
		ID          string `db:"id"`
		Description string `db:"description"`
	}
	err := q.SelectIn(ctx, &rows, `SELECT id, description FROM issues WHERE id IN (?)`, ids)
	texts := map[string]string{}
	for _, r := range rows {
		texts[r.ID] = r.Description
	}
	return texts, err
}

// linkedRe finds pictures and links, and what is escaped, so that it is none. An address can
// have a title, and the words can have brackets, also those of a picture in a link.
var linkedRe = regexp.MustCompile(`(?s)\\.|(!?)\[((?:[^\[\]\\]|\\.|\[(?:[^\[\]\\]|\\.|\[[^\[\]]*\])*\])*)\]` +
	`\(\s*(<[^<>\n]*>|(?:[^\s()\\]|\\.|\([^\s()]*\))*)(?:\s+(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|\((?:[^()\\]|\\.)*\)))?\s*\)`)

// withoutFiles leaves the description of each picture and the name of each file, because a
// template has no files of its own. Code stays as it is.
func withoutFiles(md string) string {
	var plain func(text string) string
	plain = func(text string) string {
		return linkedRe.ReplaceAllStringFunc(text, func(link string) string {
			m := linkedRe.FindStringSubmatch(link)
			// The words of a link can be a picture.
			inner := plain(m[2])
			if m[1] == "!" || fileRe.MatchString(m[3]) {
				return inner
			}
			if inner != m[2] {
				return "[" + inner + link[1+len(m[2]):]
			}
			return link
		})
	}
	return refs.OutsideCode(md, plain)
}

// ownIssueTemplate loads a template whose project is locked.
func (s *Service) ownIssueTemplate(ctx context.Context, q *store.Q, a Actor, id string, need level) (r templateRow, acc projectAccess, err error) {
	projectID, err := projectOf(ctx, q, "issue_templates", id)
	if err != nil {
		return r, acc, err
	}
	if acc, err = s.project(ctx, q, a, projectID, need); err != nil {
		return r, acc, err
	}
	if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
		return r, acc, err
	}
	return r, acc, orNotFound(q.Get(ctx, &r, `SELECT * FROM issue_templates WHERE id = ?`, id))
}

// UpdateIssueTemplate renames a template or makes it the default, which needs manage.
func (s *Service) UpdateIssueTemplate(ctx context.Context, a Actor, id string, in IssueTemplateInput) (IssueTemplate, error) {
	if a.outsideConfined() {
		return IssueTemplate{}, errOutsideScope
	}
	var out IssueTemplate
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		need := canWrite
		if in.IsDefault != nil {
			// It changes the form of everybody.
			need = canManage
		}
		r, acc, err := s.ownIssueTemplate(ctx, q, a, id, need)
		if err != nil {
			return err
		}
		if in.Name != nil {
			if err := r.rename(*in.Name); err != nil {
				return err
			}
		}
		if in.IsDefault != nil {
			if r.IsDefault = *in.IsDefault; r.IsDefault && r.ChildrenRaw != "[]" {
				return invalid("The default template cannot have sub-issues")
			}
			if err := q.Exec(ctx, `UPDATE issue_templates SET is_default = FALSE WHERE project_id = ? AND is_default`, r.ProjectID); err != nil {
				return err
			}
		}
		r.UpdatedAt = s.clock().UnixMilli()
		if err := q.Exec(ctx, `UPDATE issue_templates SET name = ?, name_key = ?, is_default = ?, updated_at = ? WHERE id = ?`,
			r.Name, r.NameKey, r.IsDefault, r.UpdatedAt, id); err != nil {
			return orConflict(err, templateTaken)
		}
		parts, err := s.templateParts(ctx, q, acc.Project, r)
		if err != nil {
			return err
		}
		out = parts.template(r)
		return s.announceIssueTemplates(ctx, q, a, acc.Project)
	})
	return out, err
}

func (s *Service) DeleteIssueTemplate(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		_, acc, err := s.ownIssueTemplate(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		if err := a.mayDelete(); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM issue_templates WHERE id = ?`, id); err != nil {
			return err
		}
		return s.announceIssueTemplates(ctx, q, a, acc.Project)
	})
}

// CreateIssueFrom makes an issue as CreateIssue does, and with a template also what stands
// below it: all of them or none. createPlan makes them, with an empty hash.
func (s *Service) CreateIssueFrom(ctx context.Context, a Actor, projectID string, in NewIssueInput) (NewIssue, error) {
	out := NewIssue{SubIssues: []SubIssue{}, LeftOut: []LeftOut{}}
	if strings.TrimSpace(in.Template) == "" {
		var err error
		out.IssueDetail, err = s.CreateIssue(ctx, a, projectID, in.IssueInput)
		return out, err
	}
	loaded, err := s.loadNewIssueFile(ctx, a, projectID, &in.IssueInput)
	if err != nil {
		return NewIssue{}, err
	}
	var id string
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		if loaded != nil {
			if _, err := consumeTextFile(ctx, q, a, acc.Project.WorkspaceID, "", "", *loaded, true); err != nil {
				return err
			}
		}
		ref := strings.TrimSpace(in.Template)
		var rows []templateRow
		if err := q.Select(ctx, &rows, `SELECT * FROM issue_templates WHERE project_id = ? AND (id = ? OR name_key = ?)
			ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END LIMIT 1`, projectID, ref, typeKey(ref), ref); err != nil {
			return err
		}
		if len(rows) == 0 {
			return invalid("The project has no issue template " + QuoteName(brief(ref, 80)))
		}
		top, children := rows[0].top(), rows[0].children()
		parts, err := s.templateParts(ctx, q, acc.Project, rows...)
		if err != nil {
			return err
		}
		if len(children) > 0 && slices.ContainsFunc(parts.types, func(o IssueType) bool { return o.ID == deref(in.TypeID) && o.Level == "subtask" }) {
			return invalid("The template has sub-issues, which a subtask cannot have. Choose another type")
		}
		main, left := parts.fill(in.IssueInput, top, len(children) > 0)
		plan, below := parts.inputs(children)
		out.LeftOut = onlyOnce(append(left, below...))
		if len(plan) == 0 {
			if err := reserveJobIssues(ctx, q, a, 1); err != nil {
				return err
			}
			is, err := s.newIssue(ctx, q, a, acc, main)
			if err != nil {
				return err
			}
			id = is.ID
			return markOutside(ctx, q, id, top)
		}
		if err := reserveJobIssues(ctx, q, a, 1+len(plan)); err != nil {
			return err
		}
		aboutMany(ctx)
		made, err := s.createPlan(ctx, q, a, acc, "", IssuePlanInput{Issue: main, Plan: plan})
		if err != nil {
			return err
		}
		id = made.Issues[0].ID
		for i, t := range append([]templateIssue{top}, children...) {
			is := made.Issues[i]
			if err := markOutside(ctx, q, is.ID, t); err != nil {
				return err
			}
			if i > 0 {
				out.SubIssues = append(out.SubIssues, SubIssue{ID: is.ID, Key: is.Key, Title: is.Title, StatusID: is.StatusID})
			}
		}
		return nil
	})
	if err != nil {
		return NewIssue{}, err
	}
	out.IssueDetail, err = s.Issue(ctx, a, id)
	return out, err
}

// markOutside keeps that a stranger wrote the text, as copies of an issue do.
func markOutside(ctx context.Context, q *store.Q, id string, t templateIssue) error {
	if !t.Outside {
		return nil
	}
	return q.Exec(ctx, `UPDATE issues SET outside = TRUE WHERE id = ?`, id)
}

// fill adds what the template says to what the caller gave, which wins.
func (parts templateParts) fill(in IssueInput, t templateIssue, above bool) (IssueInput, []LeftOut) {
	if in.TypeID != nil {
		t.Type = templateType{}
	}
	if in.AssigneeID != nil {
		t.Assignee = nil
	}
	if in.LabelIDs != nil {
		t.Labels = nil
	}
	t.Fields = slices.DeleteFunc(t.Fields, func(f templateField) bool {
		_, given := in.Fields[f.ID]
		return given
	})
	from, left := parts.input(t, deref(in.ParentID) != "", above)
	in.Title, in.Description = cmp.Or(in.Title, from.Title), cmp.Or(in.Description, from.Description)
	in.TypeID, in.Priority = cmp.Or(in.TypeID, from.TypeID), cmp.Or(in.Priority, from.Priority)
	in.AssigneeID, in.Estimate = cmp.Or(in.AssigneeID, from.AssigneeID), cmp.Or(in.Estimate, from.Estimate)
	if in.LabelIDs == nil {
		labels := *from.LabelIDs
		if in.AddLabels != nil {
			labels = append(labels, *in.AddLabels...)
		}
		if in.DropLabels != nil {
			labels = slices.DeleteFunc(labels, func(id string) bool { return slices.Contains(*in.DropLabels, id) })
		}
		in.LabelIDs, in.AddLabels, in.DropLabels = &labels, nil, nil
	}
	for id, value := range in.Fields {
		from.Fields[id] = value
	}
	in.Fields = from.Fields
	return in, left
}

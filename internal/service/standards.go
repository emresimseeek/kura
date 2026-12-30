package service

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

// StandardMissing is one thing that a standard asks for and a text or issue
// lacks. Name is the heading of a section, or a field as requests name it:
// assignee_id, or field:ID for a custom field.
type StandardMissing struct {
	Kind string `json:"kind" enum:"section,field,done" doc:"done comes only with done_unmet, and its name is one of done in the standard"`
	Name string `json:"name"`
	// Count and Change come only with the kind done.
	Count  int    `json:"count,omitempty" doc:"How many boxes are open"`
	Change string `json:"change,omitempty" doc:"The pull request or commit whose build failed, such as #12"`
	// Label is the name in words, and Guidance the text of the standard below the
	// heading. Both are for messages and only known where something is refused.
	Label    string `json:"-"`
	Guidance string `json:"-"`
}

// StandardGaps is stored as a JSON list, or as null when nothing is missing, so
// that incomplete rows can be found by the column alone.
type StandardGaps []StandardMissing

func (g *StandardGaps) Scan(value any) error {
	*g = nil
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		return json.Unmarshal([]byte(v), g)
	case []byte:
		return json.Unmarshal(v, g)
	}
	return fmt.Errorf("a list of gaps cannot be read from %T", value)
}

func (g StandardGaps) Value() (driver.Value, error) {
	if len(g) == 0 {
		return nil, nil
	}
	return toJSON([]StandardMissing(g)), nil
}

// MarshalJSON writes an empty list instead of null.
func (g StandardGaps) MarshalJSON() ([]byte, error) {
	return json.Marshal(orEmpty([]StandardMissing(g)))
}

// standardsOnSQL says whether standards are checked in project p.
const standardsOnSQL = `(p.standards = 'on' OR (p.standards = 'inherit' AND EXISTS (SELECT 1 FROM workspaces sw WHERE sw.id = p.workspace_id AND sw.standards_enabled)))`

// datesFromSQL is since when new issues of project p are asked for a start and
// a due date, by the project itself or by its workspace, or null when they are
// not. It has nothing to do with the switches of standards.
const datesFromSQL = `(CASE p.dates WHEN 'on' THEN p.dates_since WHEN 'inherit' THEN
	(SELECT CASE WHEN p.dates_since > dw.dates_from THEN p.dates_since ELSE dw.dates_from END FROM workspaces dw WHERE dw.id = p.workspace_id) END)`

// typeDatesSQL is datesFromSQL for issues of type t. Subtasks are left out,
// because they happen within the dates of their parent.
const typeDatesSQL = `CASE WHEN t.level <> 'subtask' THEN ` + datesFromSQL + ` END`

// typeKey is how a workspace standard and the issue types of projects are
// matched, and headings too. Names without a letter or digit are compared as
// they are.
func typeKey(name string) string { return firstNonEmpty(store.Normalize(name), name) }

const (
	maxSections = 50
	fieldPrefix = "field:"
)

// StandardSection is one heading of a standard or page template.
type StandardSection struct {
	Heading  string `json:"heading"`
	Required bool   `json:"required"`
	Guidance string `json:"guidance" doc:"The text below the heading"`
}

type Standard struct {
	Body     string            `json:"body" doc:"Markdown that a new issue starts with"`
	Sections []StandardSection `json:"sections" doc:"All headings of the body, in their order"`
	Fields   []string          `json:"fields" doc:"assignee_id, priority, due_date, start_date, estimate, label_ids, or field:ID in a project and field:NAME in a workspace"`
	Done     []string          `json:"done" enum:"checked,boxes,code,other" doc:"What is asked for before an issue is finished: its description says how it was checked, every box is ticked, it has merged code whose build did not fail, somebody other than the agent that did the work finishes it"`
	// AsksFrom leaves out issues that were created before it.
	AsksFrom *int64 `json:"asks_from" doc:"Only issues created from this time on are checked. Null for all"`
}

// notBefore moves the start of a standard for new issues to the time when
// standards began to hold in the project.
func (st *Standard) notBefore(from *int64) {
	if st.AsksFrom != nil && from != nil && *from > *st.AsksFrom {
		st.AsksFrom = from
	}
}

// WorkspaceStandard holds for every type with its name.
type WorkspaceStandard struct {
	Standard
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	TypeName    string `json:"type_name"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// ProjectStandard is what holds for one type of a project.
type ProjectStandard struct {
	Standard
	TypeID string  `json:"type_id"`
	Source *string `json:"source" enum:"project,workspace" doc:"Null when nothing is asked for"`
	// DatesFrom is apart from Standard, which people edit.
	DatesFrom *int64 `json:"dates_from" doc:"Issues created from this time on need start_date and due_date because the project or workspace asks for dates, also while standards are off. Null when neither does"`
}

// Holding returns what is checked. on tells whether standards are: without them
// only the dates of the switch are left. The text and its
// headings stay as a suggestion.
func (st ProjectStandard) Holding(on bool) ProjectStandard {
	if !on {
		sections := slices.Clone(st.Sections)
		for i := range sections {
			sections[i].Required = false
		}
		st.Sections, st.Fields, st.Done, st.AsksFrom = sections, []string{}, []string{}, nil
	}
	if st.DatesFrom == nil {
		return st
	}
	switch asks := func(name string) bool { return slices.Contains(st.Fields, name) }; {
	case len(st.Fields) == 0 && len(st.Done) == 0 && !slices.ContainsFunc(st.Sections, func(s StandardSection) bool { return s.Required }):
		st.AsksFrom = st.DatesFrom
	case asks("start_date") && asks("due_date") && (st.AsksFrom == nil || *st.AsksFrom <= *st.DatesFrom):
		// The standard asked for them before.
		st.DatesFrom = nil
		return st
	}
	st.Fields = slices.Clone(st.Fields)
	for _, name := range dateFields {
		if !slices.Contains(st.Fields, name) {
			st.Fields = append(st.Fields, name)
		}
	}
	return st
}

type SectionInput struct {
	Heading  string `json:"heading"`
	Required bool   `json:"required"`
}

type StandardInput struct {
	Body     *string         `json:"body,omitempty"`
	Sections *[]SectionInput `json:"sections,omitempty" doc:"Headings of the body. Those left out are not required"`
	Fields   *[]string       `json:"fields,omitempty"`
	Done     *[]string       `json:"done,omitempty" enum:"checked,boxes,code,other"`
	NewOnly  *bool           `json:"new_only,omitempty" doc:"Check only issues created from now on. Left out, it stays as it was"`
}

type WorkspaceStandardInput struct {
	TypeName *string `json:"type_name,omitempty"`
	StandardInput
}

// standardRow is a row of issue_standards. It belongs to a workspace and the
// name of a type, or to a type.
type standardRow struct {
	ID          string  `db:"id"`
	WorkspaceID *string `db:"workspace_id"`
	TypeName    *string `db:"type_name"`
	TypeKey     *string `db:"type_key"`
	TypeID      *string `db:"type_id"`
	Body        string  `db:"body"`
	SectionsRaw string  `db:"required_sections"`
	FieldsRaw   string  `db:"required_fields"`
	DoneRaw     string  `db:"done_rules"`
	AsksFrom    *int64  `db:"asks_from"`
	CreatedAt   int64   `db:"created_at"`
	UpdatedAt   int64   `db:"updated_at"`
}

func (r standardRow) standard() Standard {
	return Standard{Body: r.Body, Sections: sectionsOf(r.Body, fromJSON[[]string](r.SectionsRaw)), Fields: orEmpty(fromJSON[[]string](r.FieldsRaw)),
		Done: orEmpty(fromJSON[[]string](r.DoneRaw)), AsksFrom: r.AsksFrom}
}

func (r standardRow) forWorkspace() WorkspaceStandard {
	return WorkspaceStandard{r.standard(), r.ID, deref(r.WorkspaceID), deref(r.TypeName), r.CreatedAt, r.UpdatedAt}
}

// apply changes the text, sections and fields. knownField returns a field as it
// is stored, or an error.
func (in StandardInput) apply(r *standardRow, knownField func(string) (string, error)) (err error) {
	if in.Body != nil {
		if r.Body, err = body(*in.Body); err != nil {
			return err
		}
	}
	required, err := requiredSections(r.Body, fromJSON[[]string](r.SectionsRaw), in.Sections)
	if err != nil {
		return err
	}
	r.SectionsRaw = toJSON(required)
	if in.Done != nil {
		done, err := doneRules(*in.Done)
		if err != nil {
			return err
		}
		r.DoneRaw = toJSON(done)
	}
	if in.Fields == nil {
		return nil
	}
	if len(*in.Fields) > maxSections {
		return invalid("A standard can have at most 50 fields")
	}
	fields := []string{}
	for _, f := range *in.Fields {
		if f, err = knownField(f); err != nil {
			return err
		}
		if !slices.Contains(fields, f) {
			fields = append(fields, f)
		}
	}
	r.FieldsRaw = toJSON(fields)
	return nil
}

// begin sets the time from which the changed standard r asks. One for new
// issues keeps the time it has, unless it now asks for more than old did:
// issues from before the change were made without knowing that.
func (in StandardInput) begin(r *standardRow, old standardRow) {
	only := old.AsksFrom != nil
	if in.NewOnly != nil {
		only = *in.NewOnly
	}
	switch {
	case !only:
		r.AsksFrom = nil
	case old.AsksFrom != nil && !r.asksMore(old):
		r.AsksFrom = old.AsksFrom
	default:
		now := store.Now()
		r.AsksFrom = &now
	}
}

// asksMore reports whether r requires a section or field that old does not.
func (r standardRow) asksMore(old standardRow) bool {
	more := func(now, before string) bool {
		had := map[string]bool{}
		for _, name := range fromJSON[[]string](before) {
			had[typeKey(name)] = true
		}
		return slices.ContainsFunc(fromJSON[[]string](now), func(name string) bool { return !had[typeKey(name)] })
	}
	return more(r.SectionsRaw, old.SectionsRaw) || more(r.FieldsRaw, old.FieldsRaw) || more(r.DoneRaw, old.DoneRaw)
}

// sectionsOf lists the headings of a standard or template.
func sectionsOf(text string, required []string) []StandardSection {
	need := map[string]bool{}
	for _, name := range required {
		need[typeKey(name)] = true
	}
	o := refs.NewOutline(text)
	out := make([]StandardSection, len(o.Headings))
	for i, h := range o.Headings {
		end := len(o.Lines)
		if i+1 < len(o.Headings) {
			end = o.Headings[i+1].First
		}
		out[i] = StandardSection{h.Text, need[typeKey(h.Text)], strings.TrimSpace(strings.Join(o.Lines[h.End:end], "\n"))}
	}
	return out
}

// requiredSections checks which headings of a text a request wants to require.
// Without in, those in had stay required as long as the text has them.
func requiredSections(text string, had []string, in *[]SectionInput) ([]string, error) {
	sections := sectionsOf(text, had)
	if len(sections) > maxSections {
		return nil, invalid("The text can have at most 50 headings")
	}
	if in != nil {
		if len(*in) > maxSections {
			return nil, invalid("At most 50 sections can be sent")
		}
		need, known := map[string]bool{}, map[string]bool{}
		for _, sec := range sections {
			known[typeKey(sec.Heading)] = true
		}
		for _, sec := range *in {
			key := typeKey(sec.Heading)
			if !known[key] {
				return nil, invalid("The text has no heading " + QuoteName(sec.Heading))
			}
			need[key] = need[key] || sec.Required
		}
		for i := range sections {
			sections[i].Required = need[typeKey(sections[i].Heading)]
		}
	}
	out, seen := []string{}, map[string]bool{}
	for _, sec := range sections {
		if !sec.Required {
			continue
		}
		key := store.Normalize(sec.Heading)
		if key == "" {
			return nil, invalid("A required heading needs a letter or digit")
		}
		if seen[key] {
			return nil, invalid("The text has the required heading " + QuoteName(sec.Heading) + " twice")
		}
		seen[key] = true
		out = append(out, sec.Heading)
	}
	return out, nil
}

// standardFields are the built-in fields, with their names in messages.
var standardFields = map[string]string{"assignee_id": "assignee", "priority": "priority", "due_date": "due date", "start_date": "start date",
	"estimate": "estimate", "label_ids": "labels"}

// workspaceField checks a field of a workspace standard. Projects can get a
// custom field with this name later, so it does not have to exist.
func workspaceField(name string) (string, error) {
	if custom, ok := strings.CutPrefix(name, fieldPrefix); ok {
		custom, err := line("Field name", custom, 1, 60)
		return fieldPrefix + custom, err
	}
	if standardFields[name] == "" {
		return "", invalid("Unknown field " + QuoteName(name))
	}
	return name, nil
}

// projectField checks a field of a project's own standard.
func projectField(fields []CustomField) func(string) (string, error) {
	return func(name string) (string, error) {
		id, custom := strings.CutPrefix(name, fieldPrefix)
		switch {
		case custom && !slices.ContainsFunc(fields, func(f CustomField) bool { return f.ID == id }):
			return "", invalid("A custom field is not in this project")
		case !custom && standardFields[name] == "":
			return "", invalid("Unknown field " + QuoteName(name))
		}
		return name, nil
	}
}

// standardFor picks what holds for a type: the standard of its project, or else
// that of the workspace for its name. Fields that the project lacks are left out.
func standardFor(t IssueType, own, shared []standardRow, fields []CustomField) ProjectStandard {
	out := ProjectStandard{Standard: Standard{Sections: []StandardSection{}, Fields: []string{}, Done: []string{}}, TypeID: t.ID}
	pick := func(rows []standardRow, source string, fits func(standardRow) bool) bool {
		i := slices.IndexFunc(rows, fits)
		if i >= 0 {
			out.Standard, out.Source = rows[i].standard(), &source
		}
		return i >= 0
	}
	if !pick(own, "project", func(r standardRow) bool { return deref(r.TypeID) == t.ID }) {
		key := typeKey(t.Name)
		pick(shared, "workspace", func(r standardRow) bool { return deref(r.TypeKey) == key })
	}
	asked := []string{}
	for _, name := range out.Fields {
		if custom, ok := strings.CutPrefix(name, fieldPrefix); ok {
			i := slices.IndexFunc(fields, func(f CustomField) bool {
				if deref(out.Source) == "project" {
					return f.ID == custom
				}
				return typeKey(f.Name) == typeKey(custom)
			})
			if i < 0 {
				continue
			}
			name = fieldPrefix + fields[i].ID
		}
		if !slices.Contains(asked, name) {
			asked = append(asked, name)
		}
	}
	out.Fields = asked
	return out
}

// Checking

// rule is a standard or page template prepared for checking. A nil rule asks
// for nothing.
type rule struct {
	required []StandardSection
	// headings are the keys of all sections, required or not.
	headings map[string]bool
	// guidance has every line of the standard, so that a text which only
	// arranges them differently is not complete.
	guidance map[string]bool
	// from is when the first issue was created that the sections are for.
	from   int64
	fields []askedField
	// done is what is asked for before an issue is finished.
	done []string
	// names are those of the custom fields, by ID.
	names map[string]string
}

// askedField is a field that issues need which were created at from or later.
type askedField struct {
	name string
	from int64
}

func (r *rule) ask(name string, from int64) {
	if i := slices.IndexFunc(r.fields, func(f askedField) bool { return f.name == name }); i >= 0 {
		r.fields[i].from = min(r.fields[i].from, from)
	} else {
		r.fields = append(r.fields, askedField{name, from})
	}
}

// asks tells whether new issues need a field, whoever asks for it: a standard,
// or the switch for dates of the project or workspace.
func (r *rule) asks(name string) bool {
	return r != nil && slices.ContainsFunc(r.fields, func(f askedField) bool { return f.name == name })
}

func newRule(st ProjectStandard, fields []CustomField) *rule {
	r := &rule{headings: map[string]bool{}, guidance: map[string]bool{}, names: map[string]string{}, done: st.Done}
	if st.AsksFrom != nil {
		r.from = *st.AsksFrom
	}
	for _, name := range st.Fields {
		r.ask(name, r.from)
	}
	if st.DatesFrom != nil {
		for _, name := range dateFields {
			r.ask(name, *st.DatesFrom)
		}
	}
	for _, sec := range st.Sections {
		r.headings[typeKey(sec.Heading)] = true
		if sec.Required {
			r.required = append(r.required, sec)
		}
	}
	if len(r.required) == 0 && len(r.fields) == 0 && len(r.done) == 0 {
		return nil
	}
	if slices.Contains(r.done, DoneChecked) {
		for _, name := range doneHeadings {
			r.headings[typeKey(name)] = true
		}
	}
	o := refs.NewOutline(st.Body)
	for line := range o.Statements(0, len(o.Lines)) {
		r.guidance[line] = true
	}
	for _, f := range fields {
		r.names[f.ID] = f.Name
	}
	return r
}

// sections returns the required sections that a text lacks.
func (r *rule) sections(text string) (gaps StandardGaps) {
	if r == nil || len(r.required) == 0 {
		return nil
	}
	filled := r.filled(text)
	for _, sec := range r.required {
		if !filled[typeKey(sec.Heading)] {
			gaps = append(gaps, StandardMissing{Kind: "section", Name: sec.Heading, Label: sec.Heading, Guidance: sec.Guidance})
		}
	}
	return gaps
}

// filled returns the keys of the sections of the standard in which a text says something
// of its own.
func (r *rule) filled(text string) map[string]bool {
	o := refs.NewOutline(text)
	done := map[string]bool{}
	for i, h := range o.Headings {
		key := typeKey(h.Text)
		if done[key] || !r.headings[key] {
			continue
		}
		end := len(o.Lines)
		if h.Fold > 0 {
			end = h.Fold
		}
		for _, next := range o.Headings[i+1:] {
			if other := typeKey(next.Text); next.Level <= h.Level || (other != key && r.headings[other]) {
				end = min(end, next.First)
				break
			}
		}
		for line := range o.Statements(h.End, end) {
			if !r.guidance[line] {
				done[key] = true
				break
			}
		}
	}
	return done
}

// issue returns what an issue lacks. Its labels and custom fields must be loaded.
func (r *rule) issue(is *Issue) StandardGaps {
	if r == nil {
		return nil
	}
	var gaps StandardGaps
	if is.CreatedAt >= r.from {
		gaps = r.sections(is.Description)
	}
	for _, f := range r.fields {
		if is.CreatedAt < f.from {
			continue
		}
		name, filled, label := f.name, false, standardFields[f.name]
		switch name {
		case "assignee_id":
			filled = is.AssigneeID != nil
		case "priority":
			filled = is.Priority != "none"
		case "due_date":
			filled = is.DueDate != nil
		case "start_date":
			filled = is.StartDate != nil
		case "estimate":
			filled = is.Estimate != nil
		case "label_ids":
			filled = len(is.LabelIDs) > 0
		default:
			id := strings.TrimPrefix(name, fieldPrefix)
			label = r.names[id]
			v := is.Fields[id]
			if s, ok := v.(string); ok {
				v = strings.TrimSpace(s)
			}
			filled = !isEmptyValue(v) && v != false
		}
		if !filled {
			gaps = append(gaps, StandardMissing{Kind: "field", Name: name, Label: label})
		}
	}
	return gaps
}

// covers reports whether every gap in more is also in g.
func (g StandardGaps) covers(more StandardGaps) bool {
	return !slices.ContainsFunc(more, func(m StandardMissing) bool {
		return !slices.ContainsFunc(g, func(o StandardMissing) bool { return o.Kind == m.Kind && typeKey(o.Name) == typeKey(m.Name) })
	})
}

// unmet refuses a change. about names the issue where it is not the one asked for.
func unmet(gaps StandardGaps, about string) error {
	var sections, fields, parts []string
	for _, g := range gaps {
		if g.Kind == "section" {
			sections = append(sections, g.Label)
		} else {
			fields = append(fields, g.Label)
		}
	}
	if len(sections) > 0 {
		parts = append(parts, "Missing sections: "+strings.Join(sections, ", "))
	}
	if len(fields) > 0 {
		parts = append(parts, "Missing fields: "+strings.Join(fields, ", "))
	}
	detail := strings.Join(parts, ". ")
	if about != "" {
		detail = about + ": " + detail
	}
	return &Error{Status: 422, Code: "standard_unmet", Message: detail, Missing: gaps}
}

// unmetForAutomation refuses a change made by an automation in words for a person, not a caller.
func unmetForAutomation(gaps StandardGaps) error {
	e := unmet(gaps, "").(*Error)
	e.Message += ". Fill in what is missing on the issue"
	return e
}

// ruleBook finds the rules of issue types and page templates and reads each
// only once.
type ruleBook struct {
	q *store.Q
	// always is for counting: rules hold although standards are off.
	always    bool
	types     map[string]*rule
	spaces    map[string]bool
	templates map[string]*rule
}

func newRuleBook(q *store.Q, always bool) *ruleBook {
	return &ruleBook{q: q, always: always, types: map[string]*rule{}, spaces: map[string]bool{}, templates: map[string]*rule{}}
}

// issues returns the rule for issues of a type.
func (b *ruleBook) issues(ctx context.Context, typeID string) (*rule, error) {
	if r, ok := b.types[typeID]; ok {
		return r, nil
	}
	st, fields, err := typeStandard(ctx, b.q, typeID, b.always)
	if err != nil {
		return nil, err
	}
	b.types[typeID] = newRule(st, fields)
	return b.types[typeID], nil
}

// typeStandard returns what holds for issues of a type and the custom fields of
// its project. While standards are off it has only the dates of the switch,
// unless always is set. Then it says what would hold for the issues
// there are, so a standard that asks only for new issues stays out.
func typeStandard(ctx context.Context, q *store.Q, typeID string, always bool) (st ProjectStandard, fields []CustomField, err error) {
	var at struct {
		IssueType
		WorkspaceID string `db:"workspace_id"`
		From        *int64 `db:"standards_from"`
		Dates       *int64 `db:"dates_from"`
		On          bool   `db:"standards_on"`
	}
	if err := q.Get(ctx, &at, `SELECT t.*, p.workspace_id, p.standards_from, `+typeDatesSQL+` AS dates_from, `+standardsOnSQL+` AS standards_on FROM issue_types t JOIN projects p ON p.id = t.project_id
		WHERE t.id = ?`, typeID); err != nil {
		return st, nil, orNotFound(err)
	}
	st = ProjectStandard{TypeID: typeID, DatesFrom: at.Dates}
	if !at.On && !always {
		return st, nil, nil
	}
	var rows []standardRow
	if err := q.Select(ctx, &rows, `SELECT * FROM issue_standards WHERE type_id = ? OR (workspace_id = ? AND type_key = ?)`,
		typeID, at.WorkspaceID, typeKey(at.Name)); err != nil || len(rows) == 0 {
		return st, nil, err
	}
	if fields, err = projectFields(ctx, q, at.ProjectID); err != nil {
		return st, nil, err
	}
	found := standardFor(at.IssueType, rows, rows, fields)
	if !at.On && found.AsksFrom != nil {
		return st, nil, nil
	}
	found.DatesFrom = at.Dates
	found.notBefore(at.From)
	return found, fields, nil
}

// standardsHold tells whether standards are checked in a project now.
func standardsHold(ctx context.Context, q *store.Q, projectID string) (bool, error) {
	var on bool
	err := q.Get(ctx, &on, `SELECT `+standardsOnSQL+` FROM projects p WHERE p.id = ?`, projectID)
	return on, err
}

// beginStandards is for projects where standards were off until now. It comes
// before their marks are brought up to date.
func beginStandards(ctx context.Context, q *store.Q, scope string, args ...any) error {
	return q.Exec(ctx, `UPDATE projects SET standards_from = ? WHERE `+scope, append([]any{store.Now()}, args...)...)
}

// fillDates gives a new issue that comes by itself, and has one date, the other
// one too where its standard asks for it. Nobody is there to be asked.
func fillDates(ctx context.Context, q *store.Q, is *Issue) error {
	r, err := newRuleBook(q, false).issues(ctx, is.TypeID)
	if err != nil {
		return err
	}
	if is.StartDate == nil && r.asks("start_date") {
		is.StartDate = is.DueDate
	}
	if is.DueDate == nil && r.asks("due_date") {
		is.DueDate = is.StartDate
	}
	return nil
}

// isStartingText reports whether a description is only the text that new issues
// of the type are offered. It counts as no text.
func isStartingText(ctx context.Context, q *store.Q, typeID, description string) (bool, error) {
	st, _, err := typeStandard(ctx, q, typeID, false)
	start := strings.TrimSpace(st.Body)
	return err == nil && start != "" && start == strings.TrimSpace(description), err
}

// pages returns the rule for pages of a space that were made with a template.
func (b *ruleBook) pages(ctx context.Context, spaceID string, templateID *string) (*rule, error) {
	if templateID == nil {
		return nil, nil
	}
	on, ok := b.spaces[spaceID]
	if !ok {
		if err := b.q.Get(ctx, &on, `SELECT COALESCE((p.id IS NULL AND w.standards_enabled) OR `+standardsOnSQL+`, FALSE)
			FROM spaces sp JOIN workspaces w ON w.id = sp.workspace_id LEFT JOIN projects p ON p.id = sp.project_id WHERE sp.id = ?`, spaceID); err != nil {
			return nil, orNotFound(err)
		}
		b.spaces[spaceID] = on
	}
	if !on && !b.always {
		return nil, nil
	}
	if r, ok := b.templates[*templateID]; ok {
		return r, nil
	}
	var t Template
	if err := b.q.Get(ctx, &t, `SELECT `+templateColumns+` FROM page_templates WHERE id = ?`, *templateID); err != nil {
		return nil, orNotFound(err)
	}
	t.decode()
	b.templates[*templateID] = newRule(ProjectStandard{Standard: Standard{Body: t.Body, Sections: t.Sections}}, nil)
	return b.templates[*templateID], nil
}

// loadParts reads the labels and custom fields of an issue as they are stored
// now.
func (is *Issue) loadParts(ctx context.Context, q *store.Q) error {
	var now struct {
		Labels string `db:"labels_raw"`
		Fields string `db:"fields_raw"`
	}
	err := q.Get(ctx, &now, `SELECT `+partColumns+` FROM issues i WHERE i.id = ?`, is.ID)
	is.LabelsRaw, is.FieldsRaw = now.Labels, now.Fields
	is.decode()
	return err
}

func isAgent(ctx context.Context, q *store.Q, userID *string) (bool, error) {
	if userID == nil {
		return false, nil
	}
	var agent bool
	err := q.Get(ctx, &agent, `SELECT EXISTS (SELECT 1 FROM users WHERE id = ? AND kind = 'agent')`, *userID)
	return agent, err
}

func statusCategory(ctx context.Context, q *store.Q, id string) (string, error) {
	var category string
	err := q.Get(ctx, &category, `SELECT category FROM statuses WHERE id = ?`, id)
	return category, err
}

// firstBacklog is where incomplete issues can always be, or empty.
func firstBacklog(ctx context.Context, q *store.Q, projectID string) (string, error) {
	var ids []string
	err := q.Select(ctx, &ids, `SELECT id FROM statuses WHERE project_id = ? AND category = 'backlog' ORDER BY rank, id LIMIT 1`, projectID)
	return strings.Join(ids, ""), err
}

// meetStandard checks the result of a change, whose labels and custom fields
// are stored already, and brings StandardMissing up to date. Leaving the
// backlog and assigning an agent need a complete issue. Other changes outside
// the backlog, or of an issue of an agent, may not add to what is missing.
// A key may not begin or end work without dates, nor take the due date from work
// that needs one, see needsDates.
func meetStandard(ctx context.Context, q *store.Q, a Actor, before Issue, is *Issue) error {
	if err := is.loadParts(ctx, q); err != nil {
		return err
	}
	book := newRuleBook(q, false)
	now, err := book.issues(ctx, is.TypeID)
	if err != nil {
		return err
	}
	is.StandardMissing = now.issue(is)
	if len(is.StandardMissing) == 0 && (!a.byProgram() || (is.StartDate != nil && is.DueDate != nil)) {
		return nil
	}
	category, err := statusCategory(ctx, q, is.StatusID)
	if err != nil {
		return err
	}
	if dates, err := now.needsDates(ctx, q, a, is, category, before.ResolvedAt != nil); err != nil {
		return err
	} else if len(dates) > 0 {
		// Work that went on without one before can still be changed.
		var was StandardGaps
		if is.StatusID == before.StatusID {
			old, err := book.issues(ctx, before.TypeID)
			if err != nil {
				return err
			}
			if was, err = old.needsDates(ctx, q, a, &before, category, before.ResolvedAt != nil); err != nil {
				return err
			}
		}
		if !was.covers(dates) {
			if a.rule != nil {
				return unmetForAutomation(is.StandardMissing.with(dates))
			}
			return giveDates(is.StandardMissing, dates, category)
		}
	}
	if len(is.StandardMissing) == 0 {
		return nil
	}
	agent, err := isAgent(ctx, q, is.AssigneeID)
	if err != nil {
		return err
	}
	waits := category == "backlog"
	if waits && !agent {
		return nil
	}
	moved := is.StatusID != before.StatusID && !waits
	assigned := agent && deref(is.AssigneeID) != deref(before.AssigneeID)
	if !moved && !assigned {
		old, err := book.issues(ctx, before.TypeID)
		if err != nil {
			return err
		}
		if old.issue(&before).covers(is.StandardMissing) {
			return nil
		}
	}
	if a.rule != nil {
		return unmetForAutomation(is.StandardMissing)
	}
	return unmet(is.StandardMissing, "")
}

// startIssue checks a new issue that is stored already, with its labels and
// custom fields. An incomplete one for which no status was chosen starts in the
// backlog.
func startIssue(ctx context.Context, q *store.Q, is *Issue, chosen bool) error {
	gaps, err := issueGaps(ctx, q, is)
	if err != nil || len(gaps) == 0 {
		return err
	}
	if agent, err := isAgent(ctx, q, is.AssigneeID); err != nil {
		return err
	} else if agent {
		return unmet(gaps, "")
	}
	category, err := statusCategory(ctx, q, is.StatusID)
	if err != nil {
		return err
	}
	if category != "backlog" {
		if chosen {
			return unmet(gaps, "")
		}
		if is.StatusID, err = firstBacklog(ctx, q, is.ProjectID); err != nil {
			return err
		}
		if is.StatusID == "" {
			return unmet(gaps, "")
		}
	}
	if gaps, err = sendBack(ctx, q, is, is.StatusID); err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE issues SET status_id = ?, start_date = ?, resolved_at = NULL, standard_missing = ? WHERE id = ?`, is.StatusID, is.StartDate, gaps, is.ID)
}

// issueGaps returns what a stored issue lacks and keeps it in is.
func issueGaps(ctx context.Context, q *store.Q, is *Issue) (StandardGaps, error) {
	if err := is.loadParts(ctx, q); err != nil {
		return nil, err
	}
	r, err := newRuleBook(q, false).issues(ctx, is.TypeID)
	is.StandardMissing = r.issue(is)
	return is.StandardMissing, err
}

// meetTemplate checks a page that is about to be saved against its template and
// brings StandardMissing up to date. Without before, or when it was a draft, a
// published page needs all required sections. Otherwise it may not lack more
// than before.
func meetTemplate(ctx context.Context, q *store.Q, before *Page, p *Page) error {
	if p.Kind == pageKindHTML {
		p.StandardMissing = nil
		return nil
	}
	r, err := newRuleBook(q, false).pages(ctx, p.SpaceID, p.TemplateID)
	if err != nil {
		return err
	}
	p.StandardMissing = r.sections(p.Body)
	if len(p.StandardMissing) == 0 || p.State == "draft" {
		return nil
	}
	if before != nil && before.State != "draft" && r.sections(before.Body).covers(p.StandardMissing) {
		return nil
	}
	return unmet(p.StandardMissing, "")
}

// settleCopy puts an incomplete copy into the backlog, if there is one, and
// takes it from an agent. Without a backlog, work that a key may not begin goes
// to where new issues start. A copy is never refused.
func settleCopy(ctx context.Context, q *store.Q, a Actor, is *Issue) error {
	gaps, err := issueGaps(ctx, q, is)
	if err != nil || len(gaps) == 0 {
		return err
	}
	backlog, err := firstBacklog(ctx, q, is.ProjectID)
	if err != nil {
		return err
	}
	if backlog == "" {
		if dates, err := beginsUndated(ctx, q, a, is); err != nil {
			return err
		} else if len(dates) > 0 {
			if backlog, err = openStatus(ctx, q, is.ProjectID); err != nil {
				return err
			}
		}
	}
	if backlog != "" {
		if gaps, err = sendBack(ctx, q, is, backlog); err != nil {
			return err
		}
	}
	if agent, err := isAgent(ctx, q, is.AssigneeID); err != nil {
		return err
	} else if agent {
		is.AssigneeID = nil
		if gaps, err = issueGaps(ctx, q, is); err != nil {
			return err
		}
	}
	return q.Exec(ctx, `UPDATE issues SET status_id = ?, start_date = ?, resolved_at = ?, assignee_id = ?, standard_missing = ? WHERE id = ?`,
		is.StatusID, is.StartDate, is.ResolvedAt, is.AssigneeID, gaps, is.ID)
}

// Marks

const markBatch = 100

// eachIssue compares the mark of every issue i that matches scope with what it
// lacks now. Texts can be long, so the issues are read in batches.
func eachIssue(ctx context.Context, b *ruleBook, scope filter, fn func(is *Issue, gaps StandardGaps) error) error {
	var types []string
	if err := b.q.Select(ctx, &types, `SELECT DISTINCT i.type_id FROM issues i WHERE `+scope.String(), scope.args...); err != nil {
		return err
	}
	for _, typeID := range types {
		r, err := b.issues(ctx, typeID)
		if err != nil {
			return err
		}
		f := filter{slices.Clone(scope.parts), slices.Clone(scope.args)}
		f.add("i.type_id = ?", typeID)
		columns := `i.id, i.type_id, i.standard_missing, i.description, i.priority, i.assignee_id, i.estimate, i.start_date, i.due_date, i.created_at, ` + partColumns
		if r == nil {
			columns = `i.id, i.type_id, i.standard_missing`
			f.add("i.standard_missing IS NOT NULL")
		}
		for last := ""; ; {
			var batch []Issue
			if err := b.q.Select(ctx, &batch, `SELECT `+columns+` FROM issues i WHERE `+f.String()+` AND i.id > ? ORDER BY i.id LIMIT ?`,
				append(slices.Clone(f.args), last, markBatch)...); err != nil {
				return err
			}
			for i := range batch {
				batch[i].decode()
				if err := fn(&batch[i], r.issue(&batch[i])); err != nil {
					return err
				}
			}
			if len(batch) < markBatch {
				break
			}
			last = batch[len(batch)-1].ID
		}
	}
	return nil
}

// eachPage is eachIssue for pages pg.
func eachPage(ctx context.Context, b *ruleBook, scope filter, fn func(p *Page, gaps StandardGaps) error) error {
	var kinds []struct {
		SpaceID    string  `db:"space_id"`
		TemplateID *string `db:"template_id"`
	}
	if err := b.q.Select(ctx, &kinds, `SELECT DISTINCT pg.space_id, pg.template_id FROM pages pg WHERE `+scope.String()+`
		AND (pg.template_id IS NOT NULL OR pg.standard_missing IS NOT NULL)`, scope.args...); err != nil {
		return err
	}
	for _, k := range kinds {
		r, err := b.pages(ctx, k.SpaceID, k.TemplateID)
		if err != nil {
			return err
		}
		f := filter{slices.Clone(scope.parts), slices.Clone(scope.args)}
		f.add("pg.space_id = ? AND COALESCE(pg.template_id, '') = ?", k.SpaceID, deref(k.TemplateID))
		if r == nil {
			f.add("pg.standard_missing IS NOT NULL")
		}
		for last := ""; ; {
			var batch []Page
			if err := b.q.Select(ctx, &batch, `SELECT pg.id, `+pageKindSQL+`, pg.standard_missing, pg.body FROM pages pg WHERE `+f.String()+` AND pg.id > ? ORDER BY pg.id LIMIT ?`,
				append(slices.Clone(f.args), last, markBatch)...); err != nil {
				return err
			}
			for i := range batch {
				var gaps StandardGaps
				if batch[i].Kind != pageKindHTML {
					gaps = r.sections(batch[i].Body)
				}
				if err := fn(&batch[i], gaps); err != nil {
					return err
				}
			}
			if len(batch) < markBatch {
				break
			}
			last = batch[len(batch)-1].ID
		}
	}
	return nil
}

// markIssues brings the marks of the issues i that match scope up to date. It
// changes nothing else about them, not even updated_at.
func markIssues(ctx context.Context, q *store.Q, scope string, args ...any) error {
	var f filter
	f.add(scope, args...)
	return eachIssue(ctx, newRuleBook(q, false), f, func(is *Issue, gaps StandardGaps) error {
		if sameGaps(is.StandardMissing, gaps) {
			return nil
		}
		return q.Exec(ctx, `UPDATE issues SET standard_missing = ? WHERE id = ?`, gaps, is.ID)
	})
}

// markPages is markIssues for pages pg.
func markPages(ctx context.Context, q *store.Q, scope string, args ...any) error {
	var f filter
	f.add(scope, args...)
	return eachPage(ctx, newRuleBook(q, false), f, func(p *Page, gaps StandardGaps) error {
		if sameGaps(p.StandardMissing, gaps) {
			return nil
		}
		return q.Exec(ctx, `UPDATE pages SET standard_missing = ? WHERE id = ?`, gaps, p.ID)
	})
}

func sameGaps(a, b StandardGaps) bool {
	return slices.EqualFunc(a, b, func(x, y StandardMissing) bool { return x.Kind == y.Kind && x.Name == y.Name })
}

// markIssueIDs is markIssues for a list of any length.
func markIssueIDs(ctx context.Context, q *store.Q, ids []string) error {
	for part := range slices.Chunk(ids, 500) {
		var f filter
		f.in("i.id", part)
		if err := markIssues(ctx, q, f.String(), f.args...); err != nil {
			return err
		}
	}
	return nil
}

// markProject brings all marks of a project up to date.
func markProject(ctx context.Context, q *store.Q, projectID string) error {
	if err := markIssues(ctx, q, "i.project_id = ?", projectID); err != nil {
		return err
	}
	return markPages(ctx, q, "pg.space_id IN (SELECT id FROM spaces WHERE project_id = ?)", projectID)
}

// markWorkspace follows the switch of a workspace, in projects that go by it
// and in the shared wiki.
func markWorkspace(ctx context.Context, q *store.Q, workspaceID string) error {
	if err := markIssues(ctx, q, "i.project_id IN (SELECT id FROM projects WHERE workspace_id = ? AND standards = 'inherit')", workspaceID); err != nil {
		return err
	}
	return markPages(ctx, q, `pg.space_id IN (SELECT sp.id FROM spaces sp LEFT JOIN projects p ON p.id = sp.project_id
		WHERE sp.workspace_id = ? AND (p.id IS NULL OR p.standards = 'inherit'))`, workspaceID)
}

// markTypes follows a workspace standard to the issues of all types with one of
// the names.
func markTypes(ctx context.Context, q *store.Q, workspaceID string, names ...string) error {
	var types []IssueType
	if err := q.Select(ctx, &types, `SELECT t.* FROM issue_types t JOIN projects p ON p.id = t.project_id WHERE p.workspace_id = ?`, workspaceID); err != nil {
		return err
	}
	keys := map[string]bool{}
	for _, name := range names {
		keys[typeKey(name)] = true
	}
	for _, t := range types {
		if keys[typeKey(t.Name)] {
			if err := markIssues(ctx, q, "i.type_id = ?", t.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// Counting

type IncompleteCount struct {
	Issues int `json:"issues"`
	Pages  int `json:"pages"`
}

type ProjectIncomplete struct {
	ProjectID string `json:"project_id"`
	IncompleteCount
}

type WorkspaceIncomplete struct {
	IncompleteCount
	Projects []ProjectIncomplete `json:"projects" doc:"Only projects that follow the workspace"`
}

// countPages counts the pages of a space that lack something, whatever the
// switches say.
func (n *IncompleteCount) countPages(ctx context.Context, b *ruleBook, spaces string, id string) error {
	var f filter
	f.add("pg.space_id IN ("+spaces+")", id)
	f.add("pg.archived_at IS NULL AND pg.deleted_at IS NULL")
	return eachPage(ctx, b, f, func(_ *Page, gaps StandardGaps) error {
		if len(gaps) > 0 {
			n.Pages++
		}
		return nil
	})
}

func countProject(ctx context.Context, q *store.Q, projectID string) (n IncompleteCount, err error) {
	b := newRuleBook(q, true)
	var f filter
	f.add("i.project_id = ? AND i.archived_at IS NULL AND i.deleted_at IS NULL", projectID)
	if err := eachIssue(ctx, b, f, func(_ *Issue, gaps StandardGaps) error {
		if len(gaps) > 0 {
			n.Issues++
		}
		return nil
	}); err != nil {
		return n, err
	}
	err = n.countPages(ctx, b, `SELECT id FROM spaces WHERE project_id = ?`, projectID)
	return n, err
}

// ProjectIncomplete counts what would be marked with standards on.
func (s *Service) ProjectIncomplete(ctx context.Context, a Actor, projectID string) (IncompleteCount, error) {
	q := s.DB.Q()
	if _, err := s.anyProject(ctx, q, a, projectID, canManage); err != nil {
		return IncompleteCount{}, err
	}
	return countProject(ctx, q, projectID)
}

// WorkspaceIncomplete counts what would be marked with the switch of the
// workspace on. Archived projects cannot be changed, so they do not count.
func (s *Service) WorkspaceIncomplete(ctx context.Context, a Actor, workspaceID string) (WorkspaceIncomplete, error) {
	out := WorkspaceIncomplete{Projects: []ProjectIncomplete{}}
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canManage); err != nil {
		return out, err
	}
	var projects []string
	if err := q.Select(ctx, &projects, `SELECT id FROM projects WHERE workspace_id = ? AND standards = 'inherit' AND archived_at IS NULL ORDER BY rank, id`, workspaceID); err != nil {
		return out, err
	}
	for _, id := range projects {
		n, err := countProject(ctx, q, id)
		if err != nil {
			return out, err
		}
		out.Projects = append(out.Projects, ProjectIncomplete{id, n})
		out.Issues += n.Issues
		out.Pages += n.Pages
	}
	err := out.countPages(ctx, newRuleBook(q, true), `SELECT id FROM spaces WHERE workspace_id = ? AND project_id IS NULL`, workspaceID)
	return out, err
}

// Standards of a workspace

func (s *Service) WorkspaceStandards(ctx context.Context, a Actor, workspaceID string) ([]WorkspaceStandard, error) {
	q := s.DB.Q()
	if _, err := s.shared(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	var rows []standardRow
	if err := q.Select(ctx, &rows, `SELECT * FROM issue_standards WHERE workspace_id = ? ORDER BY LOWER(type_name), id`, workspaceID); err != nil {
		return nil, err
	}
	out := make([]WorkspaceStandard, len(rows))
	for i, r := range rows {
		out[i] = r.forWorkspace()
	}
	return out, nil
}

const standardTaken = "This workspace already has a standard for a type with this name"

// apply also changes the name of the type.
func (in WorkspaceStandardInput) apply(r *standardRow) error {
	if in.TypeName != nil {
		name, err := line("Type name", *in.TypeName, 1, 40)
		if err != nil {
			return err
		}
		key := typeKey(name)
		r.TypeName, r.TypeKey = &name, &key
	}
	return in.StandardInput.apply(r, workspaceField)
}

func insertStandard(ctx context.Context, q *store.Q, r standardRow) error {
	return q.Insert(ctx, "issue_standards", "id, workspace_id, type_name, type_key, type_id, body, required_sections, required_fields, done_rules, asks_from, created_at, updated_at",
		r.ID, r.WorkspaceID, r.TypeName, r.TypeKey, r.TypeID, r.Body, r.SectionsRaw, r.FieldsRaw, r.DoneRaw, r.AsksFrom, r.CreatedAt, r.UpdatedAt)
}

func saveStandard(ctx context.Context, q *store.Q, r standardRow) error {
	return q.Exec(ctx, `UPDATE issue_standards SET type_name = ?, type_key = ?, body = ?, required_sections = ?, required_fields = ?, done_rules = ?, asks_from = ?, updated_at = ? WHERE id = ?`,
		r.TypeName, r.TypeKey, r.Body, r.SectionsRaw, r.FieldsRaw, r.DoneRaw, r.AsksFrom, r.UpdatedAt, r.ID)
}

func (s *Service) CreateStandard(ctx context.Context, a Actor, workspaceID string, in WorkspaceStandardInput) (WorkspaceStandard, error) {
	if a.outsideConfined() {
		return WorkspaceStandard{}, errOutsideScope
	}
	now := store.Now()
	r := standardRow{ID: store.NewID(), WorkspaceID: &workspaceID, SectionsRaw: "[]", FieldsRaw: "[]", DoneRaw: "[]", CreatedAt: now, UpdatedAt: now}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canManage); err != nil {
			return err
		}
		if err := q.Lock(ctx, "workspaces", workspaceID); err != nil {
			return err
		}
		if in.TypeName == nil {
			return invalid("Type name is required")
		}
		var err error
		if err = in.apply(&r); err != nil {
			return err
		}
		in.begin(&r, standardRow{})
		if r.Body, err = s.ownCopies(ctx, q, a, workspaceID, "standard_id", r.ID, r.Body); err != nil {
			return err
		}
		if err := insertStandard(ctx, q, r); err != nil {
			return orConflict(err, standardTaken)
		}
		if err := s.claimFor(ctx, q, a, workspaceID, "standard_id", r.ID, r.Body); err != nil {
			return err
		}
		if err := markTypes(ctx, q, workspaceID, *r.TypeName); err != nil {
			return err
		}
		return s.record(ctx, q, a, Event{WorkspaceID: workspaceID, Kind: "workspace.updated"}.changed("standard", nil, r.TypeName))
	})
	return r.forWorkspace(), err
}

// changeStandard runs fn for a standard of a workspace that the caller manages.
func (s *Service) changeStandard(ctx context.Context, a Actor, id string, fn func(q *store.Q, r standardRow) error) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var r standardRow
		if err := q.Get(ctx, &r, `SELECT * FROM issue_standards WHERE id = ? AND workspace_id IS NOT NULL`, id); err != nil {
			return orNotFound(err)
		}
		if _, err := s.workspaceRole(ctx, q, a, *r.WorkspaceID, canManage); err != nil {
			return err
		}
		if err := q.Lock(ctx, "workspaces", *r.WorkspaceID); err != nil {
			return err
		}
		// Again, because the first read was made before the workspace was locked.
		if err := q.Get(ctx, &r, `SELECT * FROM issue_standards WHERE id = ?`, id); err != nil {
			return orNotFound(err)
		}
		return fn(q, r)
	})
}

func (s *Service) UpdateStandard(ctx context.Context, a Actor, id string, in WorkspaceStandardInput) (WorkspaceStandard, error) {
	if a.outsideConfined() {
		return WorkspaceStandard{}, errOutsideScope
	}
	var out WorkspaceStandard
	err := s.changeStandard(ctx, a, id, func(q *store.Q, r standardRow) (err error) {
		before := r
		if err := in.apply(&r); err != nil {
			return err
		}
		in.begin(&r, before)
		if r.Body, err = s.ownCopies(ctx, q, a, *r.WorkspaceID, "standard_id", r.ID, r.Body); err != nil {
			return err
		}
		if out = r.forWorkspace(); r.same(before) {
			return nil
		}
		r.UpdatedAt = store.Now()
		out = r.forWorkspace()
		if err := saveStandard(ctx, q, r); err != nil {
			return orConflict(err, standardTaken)
		}
		if err := s.claimFor(ctx, q, a, *r.WorkspaceID, "standard_id", r.ID, r.Body); err != nil {
			return err
		}
		if err := markTypes(ctx, q, *r.WorkspaceID, *before.TypeName, *r.TypeName); err != nil {
			return err
		}
		return s.record(ctx, q, a, Event{WorkspaceID: *r.WorkspaceID, Kind: "workspace.updated"}.changed("standard", before.TypeName, r.TypeName))
	})
	return out, err
}

func (r standardRow) same(o standardRow) bool {
	return deref(r.TypeName) == deref(o.TypeName) && r.Body == o.Body && r.SectionsRaw == o.SectionsRaw && r.FieldsRaw == o.FieldsRaw && r.DoneRaw == o.DoneRaw &&
		(r.AsksFrom == nil) == (o.AsksFrom == nil) && (r.AsksFrom == nil || *r.AsksFrom == *o.AsksFrom)
}

func (s *Service) DeleteStandard(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.changeStandard(ctx, a, id, func(q *store.Q, r standardRow) error {
		if err := q.Exec(ctx, `DELETE FROM issue_standards WHERE id = ?`, id); err != nil {
			return err
		}
		if err := markTypes(ctx, q, *r.WorkspaceID, *r.TypeName); err != nil {
			return err
		}
		return s.record(ctx, q, a, Event{WorkspaceID: *r.WorkspaceID, Kind: "workspace.updated"}.changed("standard", r.TypeName, r.TypeName))
	})
}

// Standards of a project

// projectStandards lists what holds for each type of a project, whether
// standards are on or not. It does not check access.
func projectStandards(ctx context.Context, q *store.Q, p Project) ([]ProjectStandard, error) {
	var types []struct {
		IssueType
		Dates *int64 `db:"dates_from"`
	}
	if err := q.Select(ctx, &types, `SELECT t.*, `+typeDatesSQL+` AS dates_from FROM issue_types t JOIN projects p ON p.id = t.project_id
		WHERE t.project_id = ? ORDER BY t.rank, t.id`, p.ID); err != nil {
		return nil, err
	}
	var rows []standardRow
	if err := q.Select(ctx, &rows, `SELECT * FROM issue_standards WHERE workspace_id = ? OR type_id IN (SELECT id FROM issue_types WHERE project_id = ?)`,
		p.WorkspaceID, p.ID); err != nil {
		return nil, err
	}
	fields, err := projectFields(ctx, q, p.ID)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectStandard, len(types))
	for i, t := range types {
		out[i] = standardFor(t.IssueType, rows, rows, fields)
		out[i].notBefore(p.StandardsFrom)
		out[i].DatesFrom = t.Dates
	}
	return out, nil
}

func (s *Service) ProjectStandards(ctx context.Context, a Actor, projectID string) ([]ProjectStandard, error) {
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, projectID, canRead)
	if err != nil {
		return nil, err
	}
	return projectStandards(ctx, q, acc.Project)
}

// ownStandard finds the standard that a project has for one of its types.
func ownStandard(ctx context.Context, q *store.Q, projectID, typeID string) (r standardRow, found bool, err error) {
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM issue_types WHERE id = ? AND project_id = ?`, typeID, projectID); err != nil {
		return r, false, err
	}
	if n == 0 {
		return r, false, errNotFound
	}
	err = q.Get(ctx, &r, `SELECT * FROM issue_standards WHERE type_id = ?`, typeID)
	if store.NotFound(err) {
		// Not r, in which the search has set pointers.
		return standardRow{}, false, nil
	}
	return r, err == nil, err
}

// SetProjectStandard gives a type of a project its own standard. An empty one
// frees it from that of the workspace.
func (s *Service) SetProjectStandard(ctx context.Context, a Actor, projectID, typeID string, in StandardInput) (ProjectStandard, error) {
	var out ProjectStandard
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (events changes, err error) {
		var changed bool
		if out, changed, err = s.setOwnStandard(ctx, q, a, p, typeID, in); err != nil || !changed {
			return nil, err
		}
		return changes{projectEvent(p, "project.updated").changed("standard", nil, &typeID)}, markIssues(ctx, q, "i.type_id = ?", typeID)
	})
	return out, err
}

// setOwnStandard stores the standard of a project for one of its types. The
// caller marks the issues and reports the change, if there is one.
func (s *Service) setOwnStandard(ctx context.Context, q *store.Q, a Actor, p Project, typeID string, in StandardInput) (out ProjectStandard, changed bool, err error) {
	old, found, err := ownStandard(ctx, q, p.ID, typeID)
	if err != nil {
		return out, false, err
	}
	now := store.Now()
	r := standardRow{ID: store.NewID(), TypeID: &typeID, SectionsRaw: "[]", FieldsRaw: "[]", DoneRaw: "[]", CreatedAt: now, UpdatedAt: now}
	if found {
		// The files of the old text stay with it.
		r.ID, r.CreatedAt = old.ID, old.CreatedAt
	}
	fields, err := projectFields(ctx, q, p.ID)
	if err != nil {
		return out, false, err
	}
	if err := in.apply(&r, projectField(fields)); err != nil {
		return out, false, err
	}
	in.begin(&r, old)
	if r.Body, err = s.ownCopies(ctx, q, a, p.WorkspaceID, "standard_id", r.ID, r.Body); err != nil {
		return out, false, err
	}
	source := "project"
	out = ProjectStandard{Standard: r.standard(), TypeID: typeID, Source: &source}
	out.notBefore(p.StandardsFrom)
	if err := q.Get(ctx, &out.DatesFrom, `SELECT `+typeDatesSQL+` FROM issue_types t JOIN projects p ON p.id = t.project_id WHERE t.id = ?`, typeID); err != nil {
		return out, false, err
	}
	if found && r.same(old) {
		return out, false, nil
	}
	if found {
		err = saveStandard(ctx, q, r)
	} else {
		err = insertStandard(ctx, q, r)
	}
	if err != nil {
		return out, false, err
	}
	return out, true, s.claimFor(ctx, q, a, p.WorkspaceID, "standard_id", r.ID, r.Body)
}

// RequireDates makes a start and a due date required for new issues of a
// project, or stops that. It asks for nothing else: standards stay on or off as
// they are, and their text and sections stay what they were. Subtasks are left
// out, because they happen within the dates of their parent.
//
// Where the workspace asks for dates, the project goes along or is left out. To
// stop also takes them out of the standards that hold in the project.
func (s *Service) RequireDates(ctx context.Context, a Actor, projectID string, required bool) ([]ProjectStandard, error) {
	var out []ProjectStandard
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (events changes, err error) {
		if out, err = projectStandards(ctx, q, p); err != nil {
			return nil, err
		}
		on, err := standardsHold(ctx, q, projectID)
		if err != nil {
			return nil, err
		}
		var shared bool
		if err := q.Get(ctx, &shared, `SELECT dates_from IS NOT NULL FROM workspaces WHERE id = ?`, p.WorkspaceID); err != nil {
			return nil, err
		}
		dates := p.Dates
		switch {
		case required && shared && dates == "off":
			dates = "inherit"
		case required && !shared:
			dates = "on"
		case !required && shared:
			dates = "off"
		case !required && dates == "on":
			dates = "inherit"
		}
		e := projectEvent(p, "project.updated")
		if dates != p.Dates {
			now := store.Now()
			if err := q.Exec(ctx, `UPDATE projects SET dates = ?, dates_since = ?, updated_at = ? WHERE id = ?`, dates, now, now, projectID); err != nil {
				return nil, err
			}
			events.add(e, "dates", p.Dates, dates)
		}
		if on && !required {
			for _, st := range out {
				in, change := st.withoutDates()
				if !change {
					continue
				}
				_, changed, err := s.setOwnStandard(ctx, q, a, p, st.TypeID, in)
				if err != nil {
					return nil, err
				}
				if changed {
					events = append(events, e.changed("standard", nil, &st.TypeID))
				}
			}
		}
		if len(events) == 0 {
			return nil, nil
		}
		if err := markIssues(ctx, q, "i.project_id = ?", projectID); err != nil {
			return nil, err
		}
		out, err = projectStandards(ctx, q, p)
		return events, err
	})
	return out, err
}

var dateFields = []string{"start_date", "due_date"}

// withoutDates returns a request that stores what holds now, but does not ask
// for dates, and whether that is a change.
func (st ProjectStandard) withoutDates() (StandardInput, bool) {
	sections := make([]SectionInput, len(st.Sections))
	for i, sec := range st.Sections {
		sections[i] = SectionInput{sec.Heading, sec.Required}
	}
	fields := slices.DeleteFunc(slices.Clone(st.Fields), func(name string) bool { return slices.Contains(dateFields, name) })
	newOnly := st.AsksFrom != nil
	return StandardInput{Body: &st.Body, Sections: &sections, Fields: &fields, Done: &st.Done, NewOnly: &newOnly}, len(fields) < len(st.Fields)
}

// DeleteProjectStandard lets the standard of the workspace hold again.
func (s *Service) DeleteProjectStandard(ctx context.Context, a Actor, projectID, typeID string) error {
	return s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (changes, error) {
		old, found, err := ownStandard(ctx, q, projectID, typeID)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errNotFound
		}
		if err := q.Exec(ctx, `DELETE FROM issue_standards WHERE id = ?`, old.ID); err != nil {
			return nil, err
		}
		return changes{projectEvent(p, "project.updated").changed("standard", &typeID, &typeID)}, markIssues(ctx, q, "i.type_id = ?", typeID)
	})
}

// Files

// ownCopies gives a text that is about to be saved its own copies of the files
// that belong to a template or another standard, and returns it with their
// addresses. column and id name what the text belongs to. The copies wait like
// uploads of the caller until the text takes them over.
func (s *Service) ownCopies(ctx context.Context, q *store.Q, a Actor, workspaceID, column, id, markdown string) (string, error) {
	ids := fileIDs(markdown)
	if len(ids) == 0 {
		return markdown, nil
	}
	var f filter
	f.in("id", ids)
	f.add("template_id IS NOT NULL OR standard_id IS NOT NULL")
	var found []File
	if err := q.Select(ctx, &found, `SELECT * FROM files WHERE `+f.String()+` ORDER BY id`, f.args...); err != nil {
		return "", err
	}
	for _, f := range found {
		if (column == "template_id" && deref(f.TemplateID) == id) || (column == "standard_id" && deref(f.StandardID) == id) {
			continue
		}
		var known *Error
		if _, _, err := s.file(ctx, q, a, f.ID, canRead); errors.As(err, &known) {
			continue
		} else if err != nil {
			return "", err
		}
		// An editor that still has the old address saves it again.
		var have []string
		if err := q.Select(ctx, &have, `SELECT id FROM files WHERE `+column+` = ? AND sha256 = ? AND name = ? ORDER BY id LIMIT 1`, id, f.SHA256, f.Name); err != nil {
			return "", err
		}
		if len(have) == 0 {
			next := File{ID: store.NewID(), WorkspaceID: &workspaceID, UploadedBy: &a.UserID, Name: f.Name, MimeType: f.MimeType, Size: f.Size, SHA256: f.SHA256,
				CreatedAt: store.Now()}
			if err := insertFile(ctx, q, next); err != nil {
				return "", err
			}
			have = []string{next.ID}
		}
		markdown = strings.ReplaceAll(markdown, filesPath+f.ID, filesPath+have[0])
	}
	return markdown, nil
}

// fileAccess checks access to a file of a template or standard. It stays as
// long as they do, so nobody can delete it alone.
func (s *Service) fileAccess(ctx context.Context, q *store.Q, a Actor, f File, need level) error {
	if f.TemplateID != nil {
		if _, err := s.template(ctx, q, a, *f.TemplateID, canRead); err != nil {
			return err
		}
	} else {
		var at struct {
			WorkspaceID *string `db:"workspace_id"`
			ProjectID   *string `db:"project_id"`
		}
		if err := q.Get(ctx, &at, `SELECT st.workspace_id, t.project_id FROM issue_standards st LEFT JOIN issue_types t ON t.id = st.type_id WHERE st.id = ?`,
			*f.StandardID); err != nil {
			return orNotFound(err)
		}
		if at.ProjectID != nil {
			if _, err := s.project(ctx, q, a, *at.ProjectID, canRead); err != nil {
				return err
			}
		} else {
			// Members limited to projects see the standards of the workspace there.
			limited, err := s.limitedIn(ctx, q, a, *at.WorkspaceID)
			if err != nil {
				return err
			}
			visible, err := s.visibleProjects(ctx, q, a, *at.WorkspaceID)
			if err != nil {
				return err
			}
			if limited && len(visible) == 0 {
				return errNotFound
			}
		}
	}
	if need > canRead {
		return fail(409, "in_use", "This file belongs to a template or standard")
	}
	return nil
}

// addDefaultStandards gives a new workspace its standards. Nothing is checked
// until someone turns them on.
func addDefaultStandards(ctx context.Context, q *store.Q, workspaceID string) error {
	now := store.Now()
	for _, d := range defaultStandards {
		if err := q.Insert(ctx, "issue_standards", "id, workspace_id, type_name, type_key, body, required_sections, required_fields, created_at, updated_at",
			store.NewID(), workspaceID, d.typeName, typeKey(d.typeName), d.body, toJSON(orEmpty(d.sections)), toJSON(orEmpty(d.fields)), now, now); err != nil {
			return err
		}
	}
	return nil
}

var defaultStandards = []struct {
	typeName, body   string
	sections, fields []string
}{
	{typeName: "Epic", sections: []string{"Goal", "Scope", "Done when"}, body: `## Goal

What will be possible when this is finished, and for whom?

## Scope

- What is part of it?

## Not included

- What is left out on purpose?

## Done when

- [ ] A result that anyone can check
`},
	{typeName: "Story", sections: []string{"Need", "Acceptance criteria"}, body: `## Need

Who needs what, and why?

## How it should work

Describe it step by step, as the person using it sees it.

## Acceptance criteria

- [ ] One thing that must be true when this is done
`},
	{typeName: "Task", sections: []string{"What to do", "Done when"}, body: `## What to do

The result that is needed, and why.

## Notes

Links, limits and decisions that help.

## Done when

- [ ] A result that anyone can check
`},
	{typeName: "Bug", sections: []string{"What happens", "What should happen", "Steps to reproduce"}, fields: []string{"priority"}, body: `## What happens

Describe the problem and paste the error message.

## What should happen

What did you expect instead?

## Steps to reproduce

1. Start where anyone can start
2. Name every click and input

## Environment

Version, browser or device.
`},
}

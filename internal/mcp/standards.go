package mcp

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

// gap is something a task or page lacks. Fields have the names of the inputs.
type gap struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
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
			out = append(out, gap{m.Kind, m.Name})
		case custom:
			name, err := c.fieldName(ctx, projectID, id)
			if err != nil {
				return nil, err
			}
			out = append(out, gap{"custom_field", name})
		default:
			out = append(out, gap{m.Kind, firstOf(inputs[m.Name], m.Name)})
		}
	}
	return out, nil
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

// sectionGaps is gaps for pages, which have no fields.
func sectionGaps(missing []service.StandardMissing) []gap {
	var out []gap
	for _, m := range missing {
		out = append(out, gap{m.Kind, m.Name})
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
	var sections, fields, custom []string
	for _, m := range missing {
		name := firstOf(m.Label, m.Name)
		switch {
		case m.Kind == "section":
			s := `"` + name + `"`
			if g := oneLine(m.Guidance); g != "" {
				s += " (" + g + ")"
			}
			sections = append(sections, s)
		case strings.HasPrefix(m.Name, customField):
			custom = append(custom, name)
		default:
			fields = append(fields, firstOf(inputs[m.Name], name))
		}
	}
	page := strings.HasSuffix(tool, "_page")
	about := "The task"
	if page {
		about = "The page"
	} else if key, _, ok := strings.Cut(message, ": Missing "); ok {
		about = key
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
		b.WriteString(" with update_task, then move it again.")
	default:
		b.WriteString(" with update_task, which can also make this change in the same call.")
	}
	b.WriteString(" get_project_standards has the full standard.")
	return errors.New(b.String())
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

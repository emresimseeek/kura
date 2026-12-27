package mcp

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

// uses returns a call that fails the test unless the answer is as good as it should be and
// has all the parts. It gives the answer back.
func uses(t *testing.T, c client) func(name string, args map[string]any, good bool, want ...string) string {
	return func(name string, args map[string]any, good bool, want ...string) string {
		t.Helper()
		text, ok := c.call(name, args)
		text = strings.ReplaceAll(text, `\"`, `"`)
		for _, part := range want {
			if !strings.Contains(text, part) {
				t.Errorf("%s says %s, want %s", name, text, part)
			}
		}
		if ok != good {
			t.Errorf("%s says %s, good is %t", name, text, ok)
		}
		return text
	}
}

func TestTaskTemplateThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		use := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}}))
		label := must(w.CreateLabel(ctx, w.owner, w.ws, service.LabelInput{Name: ptr("ops")}))(t)
		top := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Ship it"), Description: ptr("Steps as always"), LabelIDs: &[]string{label.ID}}))(t)
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Tag it"), ParentID: &top.ID}))(t)
		must(w.SaveIssueTemplate(ctx, w.owner, top.ID, "Release"))(t)
		must(0, w.DeleteLabel(ctx, w.owner, label.ID))(t)

		use("get_project_standards", map[string]any{"project": "NOVA"}, true, `"task_templates":[{"name":"Release","type":"Task","title":"Ship it","subtasks":["Tag it"]}]`)
		use("get_project_standards", map[string]any{"project": "NOVA", "type": "Bug"}, true, `"task_templates":[]`)
		use("create_task", map[string]any{"project": "NOVA", "title": "Ship 1.4", "template": "release", "priority": "high"}, true, `"title":"Ship 1.4"`, `"priority":"high"`,
			`"subtasks":[{"key":"NOVA-6","title":"Tag it","status":"Todo"}],"left_out":[{"field":"label","name":"ops"}],"next":"What left_out names`)
		use("get_task", map[string]any{"task_id": "NOVA-5"}, true, `"description":"Steps as always"`)
		use("create_task", map[string]any{"project": "NOVA", "title": "X", "template": "Relase", "status": "Tood"}, false, `There is no status "Tood"`, `There is no task template "Relase". Available: "Release"`)
		use("create_task", map[string]any{"project": "NOVA", "title": "X", "template": "Release", "plan": []any{map[string]any{"title": "Y"}}}, false, "not both")
		use("list_tasks", map[string]any{"project": "NOVA"}, true, `"total":6`)

		// What the project asks for holds for the subtasks too.
		must(w.UpdateWorkspace(ctx, w.owner, w.ws, service.WorkspaceInput{DatesRequired: ptr(true)}))(t)
		use("create_task", map[string]any{"project": "NOVA", "title": "Ship 1.5", "template": "Release", "start_date": "2031-05-01", "due_date": "2031-05-02"}, true,
			`"title":"Tag it","status":"Backlog","missing":[{"kind":"field","name":"start_date"}`, "Add what missing names")
	})
}

// Agents write names and inputs in their own spelling. What can only mean one thing is taken, everything else is refused.
func TestNearSpellingsThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		use := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}}))
		use("save_release", map[string]any{"project": "NOVA", "name": "v1.4.0"}, true)
		use("create_task", map[string]any{"project_id": "NOVA", "title": "Near", "status": "to do", "releases": []string{"1.4.0"}}, true, `"status":"Todo"`, `"releases":["v1.4.0"]`)
		use("get_release", map[string]any{"project": "NOVA", "release": "1.4"}, true, `"name":"v1.4.0"`)
		use("list_tasks", map[string]any{"project": "NOVA", "status": "To-Do", "release": "1.4.0"}, true, `"title":"Near"`)

		use("get_release", map[string]any{"project": "NOVA", "release": "1.40"}, false, `There is no release "1.40"`)
		use("get_project", map[string]any{"project": "NOVA", "project_id": "OTHER"}, false, "project_id")
		use("save_release", map[string]any{"project": "NOVA", "name": "1.4.0"}, true)
		use("get_release", map[string]any{"project": "NOVA", "release": "v1.4.0"}, true, `"name":"v1.4.0"`)
		use("get_release", map[string]any{"project": "NOVA", "release": "1.4"}, false, "Several match")
	})
}

// A new task is no duplicate of the subtasks that it came with, only of what was there before.
func TestTaskTemplateIsNoDuplicateOfItself(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		use := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}}))
		top := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Onboard a new cafe")}))(t)
		below := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Onboard cafe: create the account"), ParentID: &top.ID}))(t)
		must(w.SaveIssueTemplate(ctx, w.owner, top.ID, "Cafe"))(t)
		must(0, w.DeleteIssue(ctx, w.owner, below.ID, false))(t)
		must(0, w.DeleteIssue(ctx, w.owner, top.ID, false))(t)
		args := map[string]any{"project": "NOVA", "title": "Create the account of the cafe", "template": "Cafe"}
		if text := use("create_task", args, true, `"subtasks":[{"key":"NOVA-6"`); strings.Contains(text, "similar") || strings.Contains(text, "Compare") {
			t.Errorf("nothing else says the same, but the answer is %s", text)
		}
		if text := use("create_task", args, true, `"subtasks":[{"key":"NOVA-8"`, `"similar":[`, "Compare with NOVA-"); strings.Count(text, "NOVA-8") != 1 {
			t.Errorf("the new subtask is taken for a duplicate: %s", text)
		}
	})
}

// Many templates with many subtasks do not fill the answer, and what is left out is counted.
func TestFewerSubtasks(t *testing.T) {
	titles := func(n int) []string {
		return slices.Repeat([]string{"Write down what was found and who has to know about it"}, n)
	}
	one := []taskTemplate{{Subtasks: titles(50)}, {}}
	if fewerSubtasks(one); len(one[0].Subtasks) != 50 || one[0].MoreSubtasks != 0 || one[1].Subtasks != nil {
		t.Errorf("one template has %+v", one)
	}
	var all []taskTemplate
	for range 49 {
		all = append(all, taskTemplate{Subtasks: titles(50)})
	}
	all = append(all, taskTemplate{Subtasks: []string{strings.Repeat("x", 300)}})
	fewerSubtasks(all)
	for _, one := range all[:49] {
		if len(one.Subtasks) != 2 || one.MoreSubtasks != 48 {
			t.Fatalf("one of 50 has %+v", one)
		}
	}
	if last := all[49]; last.MoreSubtasks != 0 || len([]rune(last.Subtasks[0])) != 200 {
		t.Errorf("the short one has %+v", last)
	}
	if size := jsonSize(all); size > 12_000 {
		t.Errorf("%d bytes of templates", size)
	}
}

func TestPageStatesThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		use := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}}))
		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Other"), Key: ptr("OTHER")}))(t)
		limited := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}, ProjectIDs: []string{w.p.ID}}))
		page := func(space, title string) string {
			return must(w.CreatePage(ctx, w.owner, space, service.NewPageInput{Title: title, Body: ptr("About " + title)}))(t).ID
		}
		from, next, away := page(w.p.SpaceID, "Shipping"), page(w.p.SpaceID, "Shipping anew"), page(other.SpaceID, "Shipping elsewhere")
		must(w.ConfirmPage(ctx, w.owner, from, 1))(t)
		must(0, w.LinkPageIssue(ctx, w.owner, from, "NOVA-1"))(t)

		confirmed := `"confirmed":{"by":"Olga","at":"`
		if text := use("get_page", map[string]any{"page_id": from}, true, confirmed, `"changed":false}`); strings.Contains(text, "replaced") {
			t.Errorf("a page that holds: %s", text)
		}
		replaced := `"replaced_by":{"id":"` + next + `","title":"Shipping anew"}`
		use("update_page", map[string]any{"page_id": from, "body": "Old", "replaced_by": next}, true, confirmed, `"changed":true}`, replaced)
		first := `{"note":"This page was replaced. Read ` + next + ` instead.","id":"` + from + `"`
		use("get_page", map[string]any{"page_id": from}, true, first, replaced)
		use("get_page", map[string]any{"page_id": from, "outline": true}, true, first, replaced)
		use("list_pages", map[string]any{"project": "NOVA"}, true, confirmed, replaced)
		use("search", map[string]any{"query": "Shipping", "project": "NOVA", "kind": "page"}, true, confirmed, replaced)
		use("get_task", map[string]any{"task_id": "NOVA-1", "include": []string{"pages"}}, true, `"title":"Shipping",`+replaced+`,"body":"Old"`)

		// What the caller cannot read is not named.
		use("update_page", map[string]any{"page_id": from, "replaced_by": away}, true)
		for name, args := range map[string]map[string]any{"get_page": {"page_id": from}, "list_pages": {"project": "NOVA"}, "search": {"query": "Shipping"}, "get_task": {"task_id": "NOVA-1"}} {
			if text := limited(name, args, true, `"replaced_by":{}`); strings.Contains(text, away) || strings.Contains(text, "elsewhere") {
				t.Errorf("%s names a page of another project: %s", name, text)
			}
		}
		limited("get_page", map[string]any{"page_id": from}, true, `{"note":"This page was replaced by one that you cannot read.`)
		if text := use("update_page", map[string]any{"page_id": from, "replaced_by": ""}, true); strings.Contains(text, "replaced_by") {
			t.Errorf("a page that holds again: %s", text)
		}

		guide := must(w.CreatePage(ctx, w.owner, w.p.SpaceID, service.NewPageInput{Title: "Guide", Body: ptr("## Setup\n\nOne\n\n## Use\n\nTwo\n")}))(t).ID
		use("get_page", map[string]any{"page_id": guide, "outline": true}, true, `"outline":["## Setup","## Use"]`)
		use("update_page", map[string]any{"page_id": guide, "edits": []map[string]any{{"old": "One", "new": "1"}}}, true)
		use("update_page", map[string]any{"page_id": guide, "section": map[string]any{"heading": "Use", "text": "2"}}, true)
		use("get_page", map[string]any{"page_id": guide, "section": "Use"}, true, `"section":{"heading":"## Use","text":"2"}`)
		use("get_page", map[string]any{"page_id": guide}, true, `"body":"## Setup\\n\\n1\\n\\n## Use\\n\\n2\\n"`)
	})
}

func TestTaskFiltersThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		use := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}}))
		q := w.DB.Q()
		day := func(s string) int64 { return must(time.Parse(time.DateOnly, s))(t).Add(12 * time.Hour).UnixMilli() }
		must(0, q.Exec(t.Context(), `UPDATE issues SET created_at = ?, resolved_at = ? WHERE number = 1`, day("2026-03-02"), day("2026-03-09")))(t)
		must(0, q.Exec(t.Context(), `UPDATE issues SET created_at = ?, reporter_id = NULL WHERE number = 2`, day("2026-03-20")))(t)
		for _, tt := range []struct {
			args map[string]any
			want string
		}{
			{map[string]any{"reporter": "me"}, "NOVA-1"},
			{map[string]any{"reporter": "none"}, "NOVA-2"},
			{map[string]any{"created_from": "2026-03-10"}, "NOVA-2"},
			{map[string]any{"finished_from": "2026-03-05", "finished_to": "2026-03-12"}, "NOVA-1"},
		} {
			tt.args["project"] = "NOVA"
			want := []string{`"total":0`}
			if tt.want != "" {
				want = []string{`"total":1`, tt.want}
			}
			use("list_tasks", tt.args, true, want...)
		}
	})
}

func TestUsualTimeThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		use := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}}))
		status := func(name string) *string {
			for _, s := range w.p.Statuses {
				if s.Name == name {
					return &s.ID
				}
			}
			t.Fatalf("no status %s", name)
			return nil
		}
		began := time.Now().AddDate(0, 0, -7).UnixMilli()
		finish := func(i int) {
			is := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr(fmt.Sprintf("Task %d", i))}))(t)
			for _, name := range []string{"In Progress", "Done"} {
				must(w.UpdateIssue(ctx, w.owner, is.ID, service.IssueInput{StatusID: status(name)}))(t)
			}
			must(0, w.DB.Q().Exec(ctx, `UPDATE events SET created_at = ? WHERE issue_id = ?`, began, is.ID))(t)
			must(0, w.DB.Q().Exec(ctx, `UPDATE issues SET resolved_at = ? WHERE id = ?`, began+5_400_000, is.ID))(t)
		}
		for i := range 5 {
			finish(i)
		}
		use("get_project", map[string]any{"project": "NOVA"}, true, `"usual_time":[{"type":"Task","hours":1.5,"tasks":5}]`)
	})
}

package mcp

import (
	"fmt"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestReadEntry(t *testing.T) {
	e, problems := readEntry(map[string]any{"ref": "api", "title": "The API", "parent": "none", "blocked_by": []any{"page", "NOVA-1"}, "labels": []any{"Urgent"},
		"estimate": 2.5, "due_date": nil, "custom_fields": map[string]any{"Size": "S"}})
	if len(problems) > 0 || e.Ref != "api" || *e.Title != "The API" || *e.Parent != "none" || e.taskFields.Parent != nil || len(e.BlockedBy) != 2 ||
		(*e.Labels)[0] != "Urgent" || *e.Estimate != 2.5 || e.DueDate != nil || e.Fields["Size"] != "S" {
		t.Errorf("read %+v, %v", e, problems)
	}
	_, problems = readEntry(map[string]any{"title": 5, "blocked_by": "api", "labels": []any{1}, "estimate": "big", "custom_fields": "S", "project": "NOVA", "ref": "a"})
	want := "[blocked_by must be a list of texts custom_fields must be an object estimate must be a number labels must be a list of texts There is no input \"project\" title must be a text]"
	if fmt.Sprint(problems) != want {
		t.Errorf("got %v", problems)
	}
}

func TestPlanThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		use := func(args map[string]any, good bool, want ...string) {
			t.Helper()
			args["project"] = "NOVA"
			text, ok := c.call("create_task", args)
			text = strings.ReplaceAll(text, `\"`, `"`)
			good = ok == good
			for _, part := range want {
				good = good && strings.Contains(text, part)
			}
			if !good {
				t.Errorf("create_task says %s, want %v", text, want)
			}
		}
		plan := func() map[string]any {
			return map[string]any{"title": "Import", "type": "Epic", "assignee": "me", "plan": []any{
				map[string]any{"ref": "api", "title": "The API", "assignee": "me", "labels": []string{"Urgent"}},
				map[string]any{"title": "Its tests", "type": "Subtask", "parent": "api", "blocked_by": []string{"page"}},
				map[string]any{"ref": "page", "title": "The page", "status": "In Progress", "blocked_by": []string{"NOVA-1"}},
			}}
		}
		made := `"tasks":[{"key":"NOVA-3","title":"Import","status":"Todo"},{"ref":"api","key":"NOVA-4","title":"The API","status":"Todo"},` +
			`{"key":"NOVA-5","title":"Its tests","status":"Todo"},{"ref":"page","key":"NOVA-6","title":"The page","status":"In Progress"}]`
		use(plan(), true, "{"+made+"}")
		use(plan(), true, `{"already_created":true,`+made+`,"next":"The same call made these before`)
		if text, _ := c.call("get_task", map[string]any{"task_id": "NOVA-5", "include": []string{"blockers"}}); !strings.Contains(text, `NOVA-6`) || !strings.Contains(text, `"parent\":{\"id`) {
			t.Errorf("a task of the plan: %s", text)
		}
		wrong := plan()
		wrong["status"] = "Tood"
		wrong["plan"] = []any{
			map[string]any{"title": "One", "type": "Bugg", "assignee": "Nobody", "until": "today", "priority": "huge", "due_date": "tomorrow"},
			map[string]any{"title": "Two", "parent": "none", "type": "Subtask"},
		}
		use(wrong, false, `Main issue: There is no status "Tood". Available: `, `Entry 1 ("One"): There is no input "until". There is no type "Bugg". Available: `,
			`. There is no person "Nobody". Available: `, `. Unknown priority. Due date must be`, `Entry 2 ("Two"): A subtask needs a parent`)
		if list, _ := c.call("list_tasks", map[string]any{"project": "NOVA"}); !strings.Contains(list, `total\":6`) {
			t.Errorf("a refused plan left something: %s", list)
		}
	})
}

// Whoever has an old name in its instructions gets the same answer, and the record of the
// key has the new one.
func TestOldNames(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		for _, tool := range c.tools() {
			if _, old := renamed[tool.Name]; old {
				t.Errorf("%s is still in the list", tool.Name)
			}
		}
		for name, args := range map[string]map[string]any{
			"get_task_by_ticket_id": {"ticket_id": "nova-1", "workspace": "Nova"},
			"update_task_due_date":  {"task_id": "NOVA-1", "due_date": "2031-05-01"},
		} {
			if text, ok := c.call(name, args); !ok || !strings.Contains(text, `key\":\"NOVA-1`) {
				t.Errorf("%s says %s", name, text)
			}
		}
		if d := must(w.Issue(t.Context(), w.owner, "NOVA-1"))(t); d.DueDate == nil || *d.DueDate != "2031-05-01" {
			t.Error("the old name did not set the due date")
		}
		if text, ok := c.call("get_task_by_ticket_id", map[string]any{"ticket_id": "NOVA-1", "extra": 1}); ok {
			t.Errorf("an unknown input: %s", text)
		}
	})
}

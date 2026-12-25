package mcp

import (
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestListTasksFilters(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		use := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}}))
		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		field := func(projectID, name, kind string, options ...string) service.CustomField {
			return must(w.CreateField(ctx, w.owner, projectID, service.FieldInput{Name: &name, Type: &kind, Options: &options}))(t)
		}
		text := field(w.p.ID, "Notes", "text")
		link := field(w.p.ID, "Docs", "url")
		num := field(w.p.ID, "Score", "number")
		day := field(w.p.ID, "Target", "date")
		check := field(w.p.ID, "Approved", "checkbox")
		single := field(w.p.ID, "Tier", "select", "gold", "silver")
		multi := field(w.p.ID, "Tags", "multi_select", "a,b", "c")
		user := field(w.p.ID, "Owner", "user")
		otherField := field(other.ID, "External", "text")

		label := must(w.CreateLabel(ctx, w.owner, w.ws, service.LabelInput{Name: ptr("Bug")}))(t)
		must(w.UpdateIssue(ctx, w.owner, "NOVA-1", service.IssueInput{
			Priority: ptr("high"), StatusID: ptr(w.p.Statuses[2].ID), AssigneeID: &w.owner.UserID, LabelIDs: &[]string{label.ID},
			Fields: map[string]any{
				text.ID: "alpha beta", link.ID: "https://example.com", num.ID: 5.0, day.ID: "2026-07-01",
				check.ID: true, single.ID: "gold", multi.ID: []any{"a,b", "c"}, user.ID: w.owner.UserID,
			},
		}))(t)
		must(w.UpdateIssue(ctx, w.owner, "NOVA-2", service.IssueInput{
			Priority: ptr("low"), StatusID: ptr(w.p.Statuses[0].ID),
			Fields: map[string]any{
				text.ID: "gamma", link.ID: "https://other.test", num.ID: 20.0, day.ID: "2026-07-15",
				check.ID: false, single.ID: "silver", multi.ID: []any{"c"},
			},
		}))(t)
		three := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Three"), Priority: ptr("urgent"), StatusID: ptr(w.p.Statuses[3].ID)}))(t)
		_ = three
		must(0, w.DB.Q().Exec(ctx, `UPDATE issues SET agent_state = 'quiet' WHERE number = 2`))(t)

		checkKeys := func(name string, args map[string]any, want ...string) {
			t.Helper()
			args["project"] = "NOVA"
			out := use(name, args, true)
			for _, k := range []string{"NOVA-1", "NOVA-2", "NOVA-3"} {
				has := strings.Contains(out, k)
				expected := slices.Contains(want, k)
				if has != expected {
					t.Errorf("args %v: key %s present=%v, want=%v (got %s)", args, k, has, expected, out)
				}
			}
		}

		// Single string stays supported alongside arrays and leading !.
		checkKeys("list_tasks", map[string]any{"priority": "high"}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"priority": []string{"high", "urgent"}}, "NOVA-1", "NOVA-3")
		checkKeys("list_tasks", map[string]any{"priority": []string{"!low", "urgent"}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"category": []string{"backlog", "done"}}, "NOVA-2", "NOVA-3")
		checkKeys("list_tasks", map[string]any{"category": "!done"}, "NOVA-1", "NOVA-2")
		checkKeys("list_tasks", map[string]any{"label": []string{"!Bug"}}, "NOVA-2", "NOVA-3")
		checkKeys("list_tasks", map[string]any{"assignee": "!me"}, "NOVA-2", "NOVA-3")
		checkKeys("list_tasks", map[string]any{"assignee": []string{"me", "none"}}, "NOVA-1", "NOVA-2", "NOVA-3")
		checkKeys("list_tasks", map[string]any{"agent_state": "quiet"}, "NOVA-2")
		checkKeys("list_tasks", map[string]any{"agent_state": []string{"!quiet"}}, "NOVA-1", "NOVA-3")

		// Custom fields by name and ID, every kind, empty, and ranges.
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Notes": "alpha"}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{text.ID: "!alpha"}}, "NOVA-2", "NOVA-3")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Docs": "EXAMPLE"}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Score": 5}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Score": []any{5, 20}}}, "NOVA-1", "NOVA-2")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Score": map[string]any{"from": 10, "to": 30}}}, "NOVA-2")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Target": map[string]any{"from": "2026-07-01", "to": "2026-07-10"}}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Approved": true}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Approved": false}}, "NOVA-2", "NOVA-3")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Tier": "gold"}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Tier": []string{"!gold"}}}, "NOVA-2", "NOVA-3")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Tags": "a,b"}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Tags": "!c"}}, "NOVA-3")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Owner": "me"}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Owner": "none"}}, "NOVA-2", "NOVA-3")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Owner": "!none"}}, "NOVA-1")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Notes": nil}}, "NOVA-3")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Notes": map[string]any{"empty": true}}}, "NOVA-3")
		checkKeys("list_tasks", map[string]any{"custom_fields": map[string]any{"Notes": map[string]any{"empty": false}}}, "NOVA-1", "NOVA-2")

		// Unknown names name what exists; fields of another project and missing project fail clearly.
		use("list_tasks", map[string]any{"project": "NOVA", "priority": "critical"}, false, "Available:", "urgent")
		use("list_tasks", map[string]any{"project": "NOVA", "category": "later"}, false, "Available:", "backlog")
		use("list_tasks", map[string]any{"project": "NOVA", "agent_state": "idle"}, false, "Available:", "quiet")
		use("list_tasks", map[string]any{"project": "NOVA", "status": "Missing"}, false, "Available:", w.p.Statuses[0].Name)
		use("list_tasks", map[string]any{"project": "NOVA", "custom_fields": map[string]any{"Unknown": "x"}}, false, "Available:", "Notes")
		use("list_tasks", map[string]any{"project": "NOVA", "custom_fields": map[string]any{otherField.ID: "x"}}, false, "Available:", "Notes")
		use("list_tasks", map[string]any{"custom_fields": map[string]any{"Notes": "x"}}, false, "project")
		use("list_tasks", map[string]any{"project": "NOVA", "priority": []string{"!low", "!high"}}, false, "first value")
		use("list_tasks", map[string]any{"project": "NOVA", "priority": "!"}, false, "empty")
	})
}

package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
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
		var doneStatus string
		for _, st := range w.p.Statuses {
			if st.Category == "done" {
				doneStatus = st.ID
				break
			}
		}
		three := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Three"), Priority: ptr("urgent"), StatusID: ptr(doneStatus)}))(t)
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

func TestListsSayWhenCut(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		use := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}}))
		var spaceID string
		for _, sp := range must(w.Spaces(ctx, w.owner, w.ws))(t) {
			if sp.ProjectID != nil {
				spaceID = sp.ID
			}
		}
		page := must(w.CreatePage(ctx, w.owner, spaceID, service.NewPageInput{Title: "Notes"}))(t)
		rel := must(w.CreateRelease(ctx, w.owner, w.p.ID, service.ReleaseInput{Name: ptr("3.0")}))(t)

		// Comments: without paging args, 50 shows no cut/total; 51 shows both and how to continue.
		// NOVA-1 starts with 1 comment ("A comment").
		for i := range 49 {
			must(w.AddComment(ctx, w.owner, "NOVA-1", "", fmt.Sprintf("tc-%d", i), ""))(t)
		}
		for i := range 50 {
			must(w.AddComment(ctx, w.owner, "", page.ID, fmt.Sprintf("pc-%d", i), ""))(t)
		}
		if out := use("list_task_comments", map[string]any{"task_id": "NOVA-1"}, true); strings.Contains(out, `"cut"`) || strings.Contains(out, `"total"`) {
			t.Errorf("50 task comments unexpectedly reported cut/total: %s", out)
		}
		if out := use("list_page_comments", map[string]any{"page_id": page.ID}, true); strings.Contains(out, `"cut"`) || strings.Contains(out, `"total"`) {
			t.Errorf("50 page comments unexpectedly reported cut/total: %s", out)
		}
		must(w.AddComment(ctx, w.owner, "NOVA-1", "", "tc-49", ""))(t)
		must(w.AddComment(ctx, w.owner, "", page.ID, "pc-50", ""))(t)
		use("list_task_comments", map[string]any{"task_id": "NOVA-1"}, true, `"total":51`, "offset 50")
		use("list_page_comments", map[string]any{"page_id": page.ID}, true, `"total":51`, "offset 50")
		if out := use("list_task_comments", map[string]any{"task_id": "NOVA-1", "limit": 10, "offset": 50}, true, `"total":51`, "tc-49"); strings.Contains(out, `"cut"`) {
			t.Errorf("last page of comments should not be cut: %s", out)
		}

		// Search: default 10 exact vs 11 cut with total; explicit limit 50 exact vs 51 cut.
		for i := range 10 {
			must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr(fmt.Sprintf("quasarword %d", i)), ReleaseIDs: &[]string{rel.ID}}))(t)
		}
		if out := use("search", map[string]any{"query": "quasarword", "project": "NOVA"}, true, `"total":10`); strings.Contains(out, `"cut"`) {
			t.Errorf("10 search hits unexpectedly cut: %s", out)
		}
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("quasarword 10"), ReleaseIDs: &[]string{rel.ID}}))(t)
		use("search", map[string]any{"query": "quasarword", "project": "NOVA"}, true, `"total":11`, "offset 10")
		if out := use("search", map[string]any{"query": "quasarword", "project": "NOVA", "offset": 10}, true, `"total":11`, "quasarword 0"); strings.Contains(out, `"cut"`) {
			t.Errorf("search tail unexpectedly cut: %s", out)
		}
		for i := 11; i < 50; i++ {
			must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr(fmt.Sprintf("quasarword %d", i)), ReleaseIDs: &[]string{rel.ID}}))(t)
		}
		if out := use("search", map[string]any{"query": "quasarword", "project": "NOVA", "limit": 50}, true, `"total":50`); strings.Contains(out, `"cut"`) {
			t.Errorf("50 search hits unexpectedly cut: %s", out)
		}
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("quasarword 50"), ReleaseIDs: &[]string{rel.ID}}))(t)
		use("search", map[string]any{"query": "quasarword", "project": "NOVA", "limit": 50}, true, `"total":51`, "offset 50")
		if out := use("search", map[string]any{"query": "quasarword", "project": "NOVA", "limit": 50, "offset": 50}, true, `"total":51`, "quasarword 0"); strings.Contains(out, `"cut"`) {
			t.Errorf("search tail unexpectedly cut: %s", out)
		}

		// list_tasks, list_task_activity, list_activity report cut at limit and not on tail.
		use("list_tasks", map[string]any{"project": "NOVA", "limit": 50}, true, "offset 50")
		use("list_task_activity", map[string]any{"task_id": "NOVA-1", "limit": 1}, true, "before ")
		use("list_activity", map[string]any{"project": "NOVA", "limit": 1}, true, "before ")

		// get_release: 200 exact vs 201 cut (active overflow).
		for i := 51; i < 200; i++ {
			must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr(fmt.Sprintf("rel %d", i)), ReleaseIDs: &[]string{rel.ID}}))(t)
		}
		if out := use("get_release", map[string]any{"project": "NOVA", "release": "3.0"}, true, `"total":200`); strings.Contains(out, `"cut"`) {
			t.Errorf("200 release tasks unexpectedly cut: %s", out)
		}
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("rel 200"), ReleaseIDs: &[]string{rel.ID}}))(t)
		use("get_release", map[string]any{"project": "NOVA", "release": "3.0"}, true, `"total":201`, "list_tasks", "offset 200")
	})
}

func TestMarkNotificationsReadThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		bot := must(w.CreateAgent(ctx, w.owner, w.ws, "Helper"))(t).User
		readBot := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: bot.ID, Scopes: []string{"read"}})
		writeBot := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: bot.ID, Scopes: []string{"read", "write"}})
		personKey := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})

		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("One"), AssigneeID: &bot.ID}))(t)
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Two"), AssigneeID: &bot.ID}))(t)

		uses(t, readBot)("mark_notifications_read", map[string]any{"all": true}, false, "forbidden")
		uses(t, personKey)("mark_notifications_read", map[string]any{"all": true}, false, "session_required")
		uses(t, writeBot)("mark_notifications_read", map[string]any{}, false, "invalid")
		uses(t, writeBot)("mark_notifications_read", map[string]any{"all": true, "ids": []string{"x"}}, false, "invalid")

		items := must(w.Notifications(ctx, service.Actor{UserID: bot.ID, Kind: "agent", Via: "web"}, service.NotificationQuery{Unread: true}))(t).Items
		if len(items) != 2 {
			t.Fatalf("expected 2 unread notifications, got %d", len(items))
		}
		uses(t, writeBot)("mark_notifications_read", map[string]any{"ids": []string{items[0].ID}}, true, `"ok":true`)
		uses(t, writeBot)("list_notifications", map[string]any{"unread": true}, true, `"unread":1`)
		uses(t, writeBot)("mark_notifications_read", map[string]any{"all": true}, true, `"ok":true`)
		uses(t, writeBot)("list_notifications", map[string]any{"unread": true}, true, `"unread":0`)

		// Separate program names under one key do not touch each other's notifications.
		url := w.serve()
		token := w.agentKey("SharedBot")
		dial := func(name string) client {
			tr := &sdk.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: bearerToken(token)}}
			s := must(sdk.NewClient(&sdk.Implementation{Name: name, Version: "1.0"}, nil).Connect(ctx, tr, nil))(t)
			t.Cleanup(func() { _ = s.Close() })
			return client{t, s}
		}
		claude := dial("claude-code")
		codex := dial("codex-mcp-client")
		uses(t, claude)("mark_notifications_read", map[string]any{"all": true}, true)
		uses(t, codex)("mark_notifications_read", map[string]any{"all": true}, true)
		cName := claude.whoami().Name
		xName := codex.whoami().Name
		var cID, xID string
		for _, m := range must(w.Members(ctx, w.owner, w.ws))(t) {
			if m.User.Name == cName {
				cID = m.User.ID
			}
			if m.User.Name == xName {
				xID = m.User.ID
			}
		}
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("ForC"), AssigneeID: &cID}))(t)
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("ForX"), AssigneeID: &xID}))(t)
		xItems := must(w.Notifications(ctx, service.Actor{UserID: xID, Kind: "agent", Via: "web"}, service.NotificationQuery{Unread: true}))(t).Items
		if len(xItems) != 1 {
			t.Fatalf("expected 1 codex notification, got %d", len(xItems))
		}
		uses(t, claude)("mark_notifications_read", map[string]any{"ids": []string{xItems[0].ID}}, true)
		uses(t, claude)("mark_notifications_read", map[string]any{"all": true}, true)
		uses(t, codex)("list_notifications", map[string]any{"unread": true}, true, `"unread":1`)
	})
}

func TestSearchAndListByNumber(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		secret := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Secret"), Key: ptr("SEC")}))(t)

		setNum := func(id string, num int64, createdAt int64) {
			t.Helper()
			if err := w.DB.Q().Exec(ctx, `UPDATE issues SET number = ?, created_at = ? WHERE id = ?`, num, createdAt, id); err != nil {
				t.Fatal(err)
			}
		}
		i21 := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Target twenty one"), Description: ptr("mentions 21")}))(t)
		i210 := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Two ten")}))(t)
		i213 := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Two thirteen"), Description: ptr("mentions 213")}))(t)
		iText := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Talks about 21")}))(t)
		o21 := must(w.CreateIssue(ctx, w.owner, other.ID, service.IssueInput{Title: ptr("Other twenty one")}))(t)
		s21 := must(w.CreateIssue(ctx, w.owner, secret.ID, service.IssueInput{Title: ptr("Secret twenty one")}))(t)
		setNum(i21.ID, 21, 100)
		setNum(i210.ID, 210, 200)
		setNum(i213.ID, 213, 300)
		setNum(iText.ID, 900, 400)
		setNum(o21.ID, 21, 500)
		setNum(s21.ID, 21, 600)

		limited := connect(t, w.Service, w.owner, service.APIKeyInput{
			Scopes:     []string{"read"},
			ProjectIDs: []string{w.p.ID, other.ID},
		})
		use := uses(t, limited)

		// 213, #213, NOVA-213 return NOVA-213 first and once.
		for _, q := range []string{"213", "#213", "NOVA-213"} {
			out := use("search", map[string]any{"query": q}, true, `"key":"NOVA-213"`, `"total":1`)
			if strings.Count(out, `"key":"NOVA-213"`) != 1 {
				t.Fatalf("search %q repeated or missed NOVA-213: %s", q, out)
			}
		}

		// Bare prefix 21 finds exact readable 21 issues (newer first), then prefix issues (newer first), then text, never secret.
		out := use("search", map[string]any{"query": "21", "limit": 2, "offset": 0}, true, `"total":5`, `"cut":`)
		if strings.Contains(out, "SEC-21") {
			t.Fatalf("search leaked unreadable SEC-21: %s", out)
		}
		if strings.Index(out, "OTH-21") < 0 || strings.Index(out, "NOVA-21") < 0 || strings.Index(out, "OTH-21") > strings.Index(out, "NOVA-21") {
			t.Fatalf("expected OTH-21 before NOVA-21, got %s", out)
		}
		page2 := use("search", map[string]any{"query": "21", "limit": 2, "offset": 2}, true, `"total":5`, `"cut":`)
		if strings.Index(page2, "NOVA-213") < 0 || strings.Index(page2, "NOVA-210") < 0 || strings.Index(page2, "NOVA-213") > strings.Index(page2, "NOVA-210") {
			t.Fatalf("expected NOVA-213 before NOVA-210 on page 2, got %s", page2)
		}
		page3 := use("search", map[string]any{"query": "21", "limit": 2, "offset": 4}, true, `"total":5`, "NOVA-900")
		if strings.Contains(page3, `"cut":`) || strings.Contains(page3, "SEC-21") {
			t.Fatalf("unexpected page 3: %s", page3)
		}

		// Prefix key NOVA-21 stays inside NOVA.
		novaPrefix := use("search", map[string]any{"query": "NOVA-21"}, true, `"key":"NOVA-21"`, `"key":"NOVA-213"`, `"key":"NOVA-210"`)
		if strings.Contains(novaPrefix, "OTH-21") || strings.Contains(novaPrefix, "SEC-21") {
			t.Fatalf("NOVA-21 leaked other projects: %s", novaPrefix)
		}

		// list_tasks matches exact number only, not prefix.
		for _, q := range []string{"213", "#213"} {
			use("list_tasks", map[string]any{"project": "NOVA", "query": q}, true, `"key":"NOVA-213"`, `"total":1`)
		}
		// NOVA-213 matches here only because its description contains "213"; NOVA-210 has no text match and must stay out.
		exactList := use("list_tasks", map[string]any{"project": "NOVA", "query": "21"}, true, `"key":"NOVA-21"`, `"key":"NOVA-213"`, `"key":"NOVA-900"`, `"total":3`)
		if strings.Contains(exactList, "NOVA-210") {
			t.Fatalf("list_tasks query=21 matched prefix number NOVA-210: %s", exactList)
		}
	})
}

func TestSearchOmitsRepeatedIDs(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		task := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Lanternmark task"), Description: ptr("about lanternmark")}))(t)
		page := must(w.CreatePage(ctx, w.owner, w.p.SpaceID, service.NewPageInput{Title: "Lanternmark page", Body: ptr("about lanternmark")}))(t)
		otherTask := must(w.CreateIssue(ctx, w.owner, other.ID, service.IssueInput{Title: ptr("Lanternmark other")}))(t)
		taskComment := must(w.AddComment(ctx, w.owner, task.ID, "", "lanternmark note on task", ""))(t)
		pageComment := must(w.AddComment(ctx, w.owner, "", page.ID, "lanternmark note on page", ""))(t)
		must(w.AddComment(ctx, w.owner, task.ID, "", "foldmark unique word", ""))(t)

		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}})
		hits := func(args map[string]any) []map[string]any {
			t.Helper()
			res, _ := callJSON(t, c, "search", args)
			raw := res["results"].([]any)
			out := make([]map[string]any, len(raw))
			for i, item := range raw {
				out[i] = item.(map[string]any)
			}
			return out
		}
		assertKeys := func(label string, got map[string]any, wantPresent map[string]any, wantAbsent ...string) {
			t.Helper()
			for k, want := range wantPresent {
				if v, ok := got[k]; !ok || v != want {
					t.Errorf("%s: %s = %v (present=%v), want %v (hit=%v)", label, k, v, ok, want, got)
				}
			}
			for _, k := range wantAbsent {
				if v, ok := got[k]; ok {
					t.Errorf("%s: unexpected %s = %v (hit=%v)", label, k, v, got)
				}
			}
		}

		// Search in one project: task has key only (no UUID), page has page_id only (one UUID), no project_id.
		scoped := hits(map[string]any{"query": "lanternmark", "project": "NOVA"})
		if len(scoped) != 2 {
			t.Fatalf("scoped search got %d hits, want 2: %v", len(scoped), scoped)
		}
		var taskHit, pageHit map[string]any
		for _, h := range scoped {
			switch h["kind"] {
			case "task":
				taskHit = h
			case "page":
				pageHit = h
			}
		}
		if taskHit == nil || pageHit == nil {
			t.Fatalf("scoped search missing task or page hit: %v", scoped)
		}
		assertKeys("scoped task", taskHit, map[string]any{"key": task.Key}, "id", "task_id", "page_id", "project_id")
		assertKeys("scoped page", pageHit, map[string]any{"page_id": page.ID}, "id", "task_id", "key", "project_id")

		// Results can be passed straight to get_task and get_page.
		gotTask, _ := callJSON(t, c, "get_task", map[string]any{"task_id": taskHit["key"]})
		if gotTask["key"] != task.Key {
			t.Fatalf("get_task(hit.key) = %v, want %s", gotTask["key"], task.Key)
		}
		gotPage, _ := callJSON(t, c, "get_page", map[string]any{"page_id": pageHit["page_id"]})
		if gotPage["id"] != page.ID {
			t.Fatalf("get_page(hit.page_id) = %v, want %s", gotPage["id"], page.ID)
		}

		// Folded comment hit in one project keeps task shape without UUIDs.
		folded := hits(map[string]any{"query": "foldmark", "project": "NOVA"})
		if len(folded) != 1 {
			t.Fatalf("folded search got %d hits, want 1: %v", len(folded), folded)
		}
		assertKeys("scoped folded task", folded[0], map[string]any{"kind": "task", "key": task.Key}, "id", "task_id", "page_id", "project_id")

		// Comment hits in one project carry their own id plus key or page_id, no task_id or project_id.
		scopedComments := hits(map[string]any{"query": "lanternmark", "project": "NOVA", "kind": "comment"})
		if len(scopedComments) != 2 {
			t.Fatalf("scoped comment search got %d hits, want 2: %v", len(scopedComments), scopedComments)
		}
		var taskCommentHit, pageCommentHit map[string]any
		for _, h := range scopedComments {
			switch h["id"] {
			case taskComment.ID:
				taskCommentHit = h
			case pageComment.ID:
				pageCommentHit = h
			}
		}
		if taskCommentHit == nil || pageCommentHit == nil {
			t.Fatalf("scoped comment search missing expected comments: %v", scopedComments)
		}
		assertKeys("scoped task comment", taskCommentHit, map[string]any{"kind": "comment", "id": taskComment.ID, "key": task.Key}, "task_id", "page_id", "project_id")
		assertKeys("scoped page comment", pageCommentHit, map[string]any{"kind": "comment", "id": pageComment.ID, "page_id": page.ID}, "task_id", "key", "project_id")

		// Search across workspace keeps project_id on all three kinds, still omitting repeated IDs.
		wide := hits(map[string]any{"query": "lanternmark"})
		if len(wide) != 3 {
			t.Fatalf("workspace search got %d hits, want 3: %v", len(wide), wide)
		}
		byKindKey := map[string]map[string]any{}
		for _, h := range wide {
			if h["kind"] == "page" {
				byKindKey["page"] = h
			} else {
				byKindKey[h["key"].(string)] = h
			}
		}
		assertKeys("wide task", byKindKey[task.Key], map[string]any{"kind": "task", "key": task.Key, "project_id": w.p.ID}, "id", "task_id", "page_id")
		assertKeys("wide other task", byKindKey[otherTask.Key], map[string]any{"kind": "task", "key": otherTask.Key, "project_id": other.ID}, "id", "task_id", "page_id")
		assertKeys("wide page", byKindKey["page"], map[string]any{"kind": "page", "page_id": page.ID, "project_id": w.p.ID}, "id", "task_id", "key")

		wideComments := hits(map[string]any{"query": "lanternmark", "kind": "comment"})
		if len(wideComments) != 2 {
			t.Fatalf("workspace comment search got %d hits, want 2: %v", len(wideComments), wideComments)
		}
		for _, h := range wideComments {
			if h["id"] == taskComment.ID {
				assertKeys("wide task comment", h, map[string]any{"kind": "comment", "id": taskComment.ID, "key": task.Key, "project_id": w.p.ID}, "task_id", "page_id")
			} else {
				assertKeys("wide page comment", h, map[string]any{"kind": "comment", "id": pageComment.ID, "page_id": page.ID, "project_id": w.p.ID}, "task_id", "key")
			}
		}
	})
}

func TestSearchTotalCapAndCut(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		var taskType, todo string
		for _, ty := range w.p.Types {
			if ty.Level == "standard" {
				taskType = ty.ID
				break
			}
		}
		for _, st := range w.p.Statuses {
			if st.Category == "todo" {
				todo = st.ID
				break
			}
		}
		// Insert 5005 issues matching "capwalk" so search enters the bounded walk (total "1000+", 200 candidates).
		const totalRows = 5005
		const batch = 400
		if err := w.DB.Tx(ctx, func(q *store.Q) error {
			for from := 0; from < totalRows; from += batch {
				to := min(from+batch, totalRows)
				var ib, sb strings.Builder
				ib.WriteString(`INSERT INTO issues (id, project_id, number, type_id, status_id, title, description, priority, rank, revision, created_at, updated_at) VALUES `)
				sb.WriteString(`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at) VALUES `)
				iArgs := make([]any, 0, (to-from)*12)
				sArgs := make([]any, 0, (to-from)*9)
				for i := from; i < to; i++ {
					if i > from {
						ib.WriteByte(',')
						sb.WriteByte(',')
					}
					id := fmt.Sprintf("cw-%05d", i)
					ib.WriteString(`(?,?,?,?,?,?,?,?,?,?,?,?)`)
					iArgs = append(iArgs, id, w.p.ID, 100+i, taskType, todo, "Routine", "capwalk", "none", fmt.Sprintf("z%05d", i), 1, 100+i, 100+i)
					sb.WriteString(`(?,?,?,?,?,?,?,?,?)`)
					sArgs = append(sArgs, "issue", id, w.ws, w.p.ID, id, nil, "routine", "capwalk", 100+i)
				}
				if err := q.Exec(ctx, ib.String(), iArgs...); err != nil {
					return err
				}
				if err := q.Exec(ctx, sb.String(), sArgs...); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		use := uses(t, connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}}))
		use("search", map[string]any{"query": "capwalk", "limit": 100, "offset": 0}, true, `"total":"1000+"`, `"cut":`, "offset 100")
		// At offset 100 with limit 100, the remaining 100 candidates end the walk -> no cut even though total is "1000+".
		tail := use("search", map[string]any{"query": "capwalk", "limit": 100, "offset": 100}, true, `"total":"1000+"`)
		if strings.Contains(tail, `"cut":`) {
			t.Fatalf("search tail at end of candidates unexpectedly offered cut: %s", tail)
		}
	})
}

type bearerToken string

func (b bearerToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func callJSON(t *testing.T, c client, tool string, args map[string]any) (map[string]any, int) {
	t.Helper()
	res := must(c.CallTool(t.Context(), &sdk.CallToolParams{Name: tool, Arguments: args}))(t)
	if res.IsError {
		t.Fatalf("%s(%v) failed: %+v", tool, args, res.Content)
	}
	raw := res.Content[0].(*sdk.TextContent).Text
	var out map[string]any
	must(0, json.Unmarshal([]byte(raw), &out))(t)
	return out, len(raw)
}

func TestCommentsOrderSinceAndByteLimit(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		use := uses(t, c)
		var spaceID string
		for _, sp := range must(w.Spaces(ctx, w.owner, w.ws))(t) {
			if sp.ProjectID != nil {
				spaceID = sp.ID
			}
		}
		page := must(w.CreatePage(ctx, w.owner, spaceID, service.NewPageInput{Title: "Long"}))(t)
		longIssue := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Long discussion")}))(t)

		// Wrong order and wrong since are refused with clear guidance.
		use("list_task_comments", map[string]any{"task_id": longIssue.Key, "order": "bad"}, false, "asc", "desc")
		use("list_task_comments", map[string]any{"task_id": longIssue.Key, "since": "yesterday"}, false, "2026-01-31T14:00:00Z")
		use("list_page_comments", map[string]any{"page_id": page.ID, "order": "bad"}, false, "asc", "desc")
		use("list_page_comments", map[string]any{"page_id": page.ID, "since": "yesterday"}, false, "2026-01-31T14:00:00Z")

		// Build 30 comments (~1,400 bytes each -> > 40 KB total) plus one giant comment over maxBrief.
		base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).UnixMilli()
		var allIDs []string
		for i := range 30 {
			body := fmt.Sprintf("Comment %02d ", i) + strings.Repeat("details about the change ", 52)
			if i == 10 {
				body = "GIANT " + strings.Repeat("x", maxBrief+2000)
			}
			cm := must(w.AddComment(ctx, w.owner, longIssue.ID, "", body, ""))(t)
			allIDs = append(allIDs, cm.ID)
			ts := base + int64(i/2)*60_000 // pairs share the same timestamp
			if err := w.DB.Q().Exec(ctx, `UPDATE comments SET created_at = ? WHERE id = ?`, ts, cm.ID); err != nil {
				t.Fatal(err)
			}
		}
		// Walk both asc and desc following cut; verify each comment arrives whole exactly once.
		offsetRe := regexp.MustCompile(`offset (\d+)`)
		for _, order := range []string{"asc", "desc"} {
			var gotIDs []string
			var firstSize int
			offset := 0
			for {
				args := map[string]any{"task_id": longIssue.Key, "order": order, "offset": offset}
				res, size := callJSON(t, c, "list_task_comments", args)
				if offset == 0 {
					firstSize = size
				}
				items := res["comments"].([]any)
				if len(items) == 0 {
					t.Fatalf("%s offset=%d returned empty comments", order, offset)
				}
				if len(items) > 1 && size > maxBrief {
					t.Fatalf("%s offset=%d returned %d items at %d bytes > %d", order, offset, len(items), size, maxBrief)
				}
				for _, raw := range items {
					m := raw.(map[string]any)
					id := m["id"].(string)
					gotIDs = append(gotIDs, id)
					if id == allIDs[10] && len(m["body"].(string)) < maxBrief+2000 {
						t.Fatalf("%s giant comment was truncated: %d bytes", order, len(m["body"].(string)))
					}
				}
				cut, hasCut := res["cut"].(string)
				if !hasCut {
					break
				}
				if int(res["total"].(float64)) != 30 {
					t.Fatalf("%s cut without matching total: %v", order, res["total"])
				}
				if order == "desc" && !strings.Contains(cut, `order "desc"`) {
					t.Fatalf("desc cut forgot to mention keeping order: %s", cut)
				}
				match := offsetRe.FindStringSubmatch(cut)
				if match == nil {
					t.Fatalf("%s cut missing next offset: %s", order, cut)
				}
				next, _ := strconv.Atoi(match[1])
				if next <= offset {
					t.Fatalf("%s offset did not advance: %d -> %d", order, offset, next)
				}
				offset = next
			}
			if len(gotIDs) != 30 {
				t.Fatalf("%s saw %d comments, want 30", order, len(gotIDs))
			}
			for i, id := range gotIDs {
				if slices.Index(gotIDs, id) != i {
					t.Fatalf("%s duplicate comment %s", order, id)
				}
			}
			if order == "asc" && gotIDs[0] != allIDs[0] && gotIDs[0] != allIDs[1] {
				t.Fatalf("asc did not start with oldest pair: %s", gotIDs[0])
			}
			if order == "desc" && gotIDs[0] != allIDs[28] && gotIDs[0] != allIDs[29] {
				t.Fatalf("desc did not start with newest pair: %s", gotIDs[0])
			}
			t.Logf("long discussion (%s): first page %d bytes", order, firstSize)
		}

		// since filters inclusively; when the matching page fits under maxBrief without paging, total and cut are omitted.
		sinceShort := time.UnixMilli(base + 12*60_000).UTC().Format(time.RFC3339)
		shortSinceRes, shortSinceSize := callJSON(t, c, "list_task_comments", map[string]any{"task_id": longIssue.Key, "order": "desc", "since": sinceShort})
		if shortSinceSize > maxBrief || len(shortSinceRes["comments"].([]any)) != 6 || shortSinceRes["total"] != nil || shortSinceRes["cut"] != nil {
			t.Fatalf("short since page: size=%d len=%d total=%v cut=%v", shortSinceSize, len(shortSinceRes["comments"].([]any)), shortSinceRes["total"], shortSinceRes["cut"])
		}
		// When the matching set exceeds maxBrief, total is present and cut reminds to keep since (and order).
		sinceTime := time.UnixMilli(base + 9*60_000).UTC().Format(time.RFC3339)
		res, size := callJSON(t, c, "list_task_comments", map[string]any{"task_id": longIssue.Key, "order": "desc", "since": sinceTime})
		if size > maxBrief || int(res["total"].(float64)) != 12 {
			t.Fatalf("since filtered page: size=%d total=%v", size, res["total"])
		}
		if cut, ok := res["cut"].(string); !ok || !strings.Contains(cut, `order "desc"`) || !strings.Contains(cut, `since "`+sinceTime+`"`) {
			t.Fatalf("since+desc cut = %q", cut)
		}
		// Log total raw size of all 30 comments (unbounded) vs first bounded page.
		rawAll := must(w.Comments(ctx, w.owner, longIssue.ID, ""))(t)
		rawBytes := 0
		for _, cm := range rawAll {
			rawBytes += jsonSize(commentView(map[string]string{w.owner.UserID: w.owner.Name}, map[string]string{}, cm))
		}
		t.Logf("long discussion (30 comments): unbounded~%d bytes", rawBytes)

		// Giant comment at offset 0 comes whole and cut advances to offset 1.
		singleRes, singleSize := callJSON(t, c, "list_task_comments", map[string]any{"task_id": longIssue.Key, "offset": 10})
		_ = singleSize
		items := singleRes["comments"].([]any)
		if len(items) != 1 || !strings.HasPrefix(items[0].(map[string]any)["body"].(string), "GIANT ") {
			t.Fatalf("giant comment at offset 10: len=%d", len(items))
		}
		if !strings.Contains(singleRes["cut"].(string), "offset 11") {
			t.Fatalf("giant comment cut = %q", singleRes["cut"])
		}

		// list_page_comments shares order, since, and byte limit.
		for i := range 12 {
			body := fmt.Sprintf("Page comment %02d ", i) + strings.Repeat("word ", 250)
			cm := must(w.AddComment(ctx, w.owner, "", page.ID, body, ""))(t)
			if err := w.DB.Q().Exec(ctx, `UPDATE comments SET created_at = ? WHERE id = ?`, base+int64(i)*60_000, cm.ID); err != nil {
				t.Fatal(err)
			}
		}
		pRes, pSize := callJSON(t, c, "list_page_comments", map[string]any{"page_id": page.ID, "order": "desc"})
		if pSize > maxBrief || !strings.Contains(pRes["cut"].(string), `order "desc"`) {
			t.Fatalf("page comments desc: size=%d cut=%v", pSize, pRes["cut"])
		}
		firstPageComment := pRes["comments"].([]any)[0].(map[string]any)["body"].(string)
		if !strings.HasPrefix(firstPageComment, "Page comment 11 ") {
			t.Fatalf("page comments desc first = %.30s", firstPageComment)
		}
	})
}

func TestListTasksOutline(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		// Create two members with identical names to verify assignee_id stays only on collision.
		sam1 := must(w.AddUser(ctx, "Sam", "sam1@example.com", "correct horse battery", false))(t)
		sam2 := must(w.AddUser(ctx, "Sam", "sam2@example.com", "correct horse battery", false))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1), (?, ?, 'member', 1)`, w.ws, sam1.ID, w.ws, sam2.ID))(t)

		label := must(w.CreateLabel(ctx, w.owner, w.ws, service.LabelInput{Name: ptr("Batch")}))(t)
		must(w.UpdateIssue(ctx, w.owner, "NOVA-1", service.IssueInput{AssigneeID: &w.owner.UserID, LabelIDs: &[]string{label.ID}}))(t)
		must(w.UpdateIssue(ctx, w.owner, "NOVA-2", service.IssueInput{AssigneeID: &sam1.ID, LabelIDs: &[]string{label.ID}}))(t)
		for i := range 85 {
			must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{
				Title:      ptr(fmt.Sprintf("Task item %02d with descriptive title", i)),
				Priority:   ptr("medium"),
				AssigneeID: &w.owner.UserID,
				LabelIDs:   &[]string{label.ID},
			}))(t)
		}

		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}})
		fullRes, fullSize := callJSON(t, c, "list_tasks", map[string]any{"project": "NOVA", "label": "Batch", "limit": 100, "sort": "number", "order": "asc"})
		shortRes, shortSize := callJSON(t, c, "list_tasks", map[string]any{"project": "NOVA", "label": "Batch", "limit": 100, "sort": "number", "order": "asc", "outline": true})
		t.Logf("87 tasks: full=%d bytes, outline=%d bytes", fullSize, shortSize)

		if int(fullRes["total"].(float64)) != 87 || int(shortRes["total"].(float64)) != 87 {
			t.Fatalf("totals: full=%v short=%v", fullRes["total"], shortRes["total"])
		}
		if shortSize >= fullSize/2 {
			t.Fatalf("outline not much smaller: full=%d short=%d", fullSize, shortSize)
		}
		tasks := shortRes["tasks"].([]any)
		first := tasks[0].(map[string]any)
		for _, k := range []string{"key", "title", "status", "assignee"} {
			if first[k] == nil {
				t.Fatalf("outline task missing %s: %v", k, first)
			}
		}
		if len(first) != 4 {
			t.Fatalf("unique assignee outline task should have only 4 keys, got %v", first)
		}
		second := tasks[1].(map[string]any)
		if second["assignee_id"] != sam1.ID {
			t.Fatalf("colliding assignee outline task missing assignee_id: %v", second)
		}

		// note (missing dates) and cut stay with outline: true.
		on := true
		must(w.UpdateWorkspace(ctx, w.owner, w.ws, service.WorkspaceInput{DatesRequired: &on}))(t)
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Undated"), AssigneeID: &w.owner.UserID, LabelIDs: &[]string{label.ID}}))(t)
		cutRes, _ := callJSON(t, c, "list_tasks", map[string]any{"project": "NOVA", "assignee": "me", "label": "Batch", "limit": 5, "outline": true})
		if cutRes["cut"] == nil || cutRes["note"] == nil {
			t.Fatalf("outline lost cut or note: cut=%v note=%v", cutRes["cut"], cutRes["note"])
		}
	})
}

func TestListNotificationsCompactAndUnreadFirst(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		bot := must(w.CreateAgent(ctx, w.owner, w.ws, "Watcher"))(t).User
		c := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: bot.ID, Scopes: []string{"read", "write"}})

		// 1 old unread notification on NOVA-1, then 25 newer read notifications (several on the same issue).
		oldIssue := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Old unread issue"), AssigneeID: &bot.ID}))(t)
		for i := range 5 {
			is := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr(fmt.Sprintf("Busy issue %d", i)), AssigneeID: &bot.ID}))(t)
			for j := range 4 {
				must(w.AddComment(ctx, w.owner, is.ID, "", fmt.Sprintf("note %d-%d", i, j), ""))(t)
			}
		}
		// Add a second unread notification on oldIssue so unread grouping is exercised too.
		must(w.AddComment(ctx, w.owner, oldIssue.ID, "", "unread comment", ""))(t)
		// Mark all notifications for the 5 busy issues as read, leaving oldIssue's 2 notifications unread.
		all := must(w.Notifications(ctx, service.Actor{UserID: bot.ID, Kind: "agent", Via: "web"}, service.NotificationQuery{Limit: 100}))(t)
		var readIDs []string
		for _, n := range all.Items {
			if n.Key != oldIssue.Key {
				readIDs = append(readIDs, n.ID)
			}
		}
		must(0, w.MarkNotifications(ctx, service.Actor{UserID: bot.ID, Kind: "agent", Via: "web"}, readIDs, false, true))(t)

		res, size := callJSON(t, c, "list_notifications", map[string]any{})
		t.Logf("list_notifications default (2 unread + 25 read): %d bytes, %d rows", size, len(res["notifications"].([]any)))
		if int(res["unread"].(float64)) != 2 {
			t.Fatalf("unread = %v, want 2", res["unread"])
		}
		rows := res["notifications"].([]any)
		// First row is the grouped unread item for oldIssue with both IDs.
		first := rows[0].(map[string]any)
		if first["key"] != oldIssue.Key || int(first["count"].(float64)) != 2 || len(first["ids"].([]any)) != 2 {
			t.Fatalf("expected grouped unread first row for %s, got %v", oldIssue.Key, first)
		}
		if first["task_id"] != nil {
			t.Fatalf("expected task_id omitted when key is set: %v", first)
		}
		if first["project_id"] != w.p.ID {
			t.Fatalf("expected project_id kept: %v", first)
		}
		// Remaining rows are read and folded per issue, with cut pointing to older read entries.
		if len(rows) >= 20 {
			t.Fatalf("expected grouping to shrink rows below 20, got %d", len(rows))
		}
		if res["cut"] == nil || !strings.Contains(res["cut"].(string), "before ") {
			t.Fatalf("expected cut cursor, got %v", res["cut"])
		}
		// Follow the mixed page's before cursor and verify no read entry is skipped or miscounted.
		beforeRe := regexp.MustCompile(`before "([^"]+)"`)
		wantReadByKey := map[string]int{}
		var readNewest []string
		for _, n := range all.Items {
			if n.Key != oldIssue.Key {
				wantReadByKey[n.Key]++
				readNewest = append(readNewest, n.ID)
			}
		}
		match := beforeRe.FindStringSubmatch(res["cut"].(string))
		if match == nil {
			t.Fatalf("mixed cut missing before cursor: %q", res["cut"])
		}
		if len(readNewest) <= 18 || match[1] != readNewest[17] {
			t.Fatalf("mixed cut before cursor = %q, want 18th newest read ID %q (total read=%d)", match[1], readNewest[17], len(readNewest))
		}
		seenReadByKey := map[string]int{}
		countReadRows := func(pageRows []any) {
			for _, raw := range pageRows {
				m := raw.(map[string]any)
				if m["read_at"] == nil {
					continue
				}
				n := 1
				if cnt, ok := m["count"].(float64); ok {
					n = int(cnt)
				}
				seenReadByKey[m["key"].(string)] += n
			}
		}
		countReadRows(rows)
		cursor := match[1]
		for {
			nextRes, _ := callJSON(t, c, "list_notifications", map[string]any{"before": cursor})
			countReadRows(nextRes["notifications"].([]any))
			nextCut, hasCut := nextRes["cut"].(string)
			if !hasCut {
				break
			}
			m := beforeRe.FindStringSubmatch(nextCut)
			if m == nil {
				t.Fatalf("follow-up cut missing before cursor: %q", nextCut)
			}
			cursor = m[1]
		}
		if len(seenReadByKey) != len(wantReadByKey) {
			t.Fatalf("read keys seen=%v, want=%v", seenReadByKey, wantReadByKey)
		}
		for k, want := range wantReadByKey {
			if seenReadByKey[k] != want {
				t.Fatalf("read count for %s = %d, want %d (seen=%v want=%v)", k, seenReadByKey[k], want, seenReadByKey, wantReadByKey)
			}
		}
		// Marking the grouped unread IDs marks both notifications read.
		uses(t, c)("mark_notifications_read", map[string]any{"ids": first["ids"]}, true)
		after := must(w.Notifications(ctx, service.Actor{UserID: bot.ID, Kind: "agent", Via: "web"}, service.NotificationQuery{Unread: true}))(t)
		if after.Unread != 0 {
			t.Fatalf("after marking grouped ids, unread=%d", after.Unread)
		}
	})
}

func TestListNotificationsUnreadReleaseAndPaging(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		beforeRe := regexp.MustCompile(`before "([^"]+)"`)
		addReleaseTag := func(userID, kind, val string) string {
			t.Helper()
			evID, notifID := store.NewID(), store.NewID()
			now := time.Now().UnixMilli()
			must(0, w.DB.Q().Exec(ctx, `INSERT INTO events (id, workspace_id, project_id, actor_id, via, kind, field, new_value, created_at) VALUES (?, ?, ?, ?, 'system', ?, 'tag', ?, ?)`,
				evID, w.ws, w.p.ID, w.owner.UserID, kind, val, now))(t)
			must(0, w.DB.Q().Exec(ctx, `INSERT INTO notifications (id, user_id, event_id, created_at) VALUES (?, ?, ?, ?)`,
				notifID, userID, evID, now))(t)
			return notifID
		}
		addBusyRead := func(userID string, excludeKey string) {
			t.Helper()
			for i := range 5 {
				is := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr(fmt.Sprintf("Read %d", i)), AssigneeID: &userID}))(t)
				for j := range 4 {
					must(w.AddComment(ctx, w.owner, is.ID, "", fmt.Sprintf("r-%d-%d", i, j), ""))(t)
				}
			}
			all := must(w.Notifications(ctx, service.Actor{UserID: userID, Kind: "agent", Via: "web"}, service.NotificationQuery{Limit: 100}))(t)
			var readIDs []string
			for _, n := range all.Items {
				if n.ReadAt == nil && !strings.HasPrefix(n.Event.Kind, "release.tag_") && (excludeKey == "" || n.Key != excludeKey) {
					readIDs = append(readIDs, n.ID)
				}
			}
			if len(readIDs) <= 20 {
				t.Fatalf("expected >20 read notifications, got %d", len(readIDs))
			}
			must(0, w.MarkNotifications(ctx, service.Actor{UserID: userID, Kind: "agent", Via: "web"}, readIDs, false, true))(t)
		}

		// 1. Unread release.tag_announced on page 1 + older unread assignment behind >20 read items.
		bot1 := must(w.CreateAgent(ctx, w.owner, w.ws, "RelBot1"))(t).User
		c1 := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: bot1.ID, Scopes: []string{"read", "write"}})
		oldIssue := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Old assignment"), AssigneeID: &bot1.ID}))(t)
		addBusyRead(bot1.ID, oldIssue.Key)
		tagAnnouncedID := addReleaseTag(bot1.ID, "release.tag_announced", "v1.0.0@abc1234")
		check1 := must(w.Notifications(ctx, service.Actor{UserID: bot1.ID, Kind: "agent", Via: "web"}, service.NotificationQuery{Limit: 1}))(t)
		if len(check1.Items) != 1 || check1.Items[0].ID != tagAnnouncedID {
			t.Fatalf("expected release.tag_announced newest on page 1, got %+v", check1.Items)
		}
		res1, _ := callJSON(t, c1, "list_notifications", map[string]any{})
		rows1 := res1["notifications"].([]any)
		if len(rows1) < 3 {
			t.Fatalf("expected at least 3 rows, got %d", len(rows1))
		}
		r0, r1, r2 := rows1[0].(map[string]any), rows1[1].(map[string]any), rows1[2].(map[string]any)
		if r0["id"] != tagAnnouncedID || r0["read_at"] != nil {
			t.Fatalf("expected unread release.tag_announced first, got %v", r0)
		}
		if r1["key"] != oldIssue.Key || r1["read_at"] != nil {
			t.Fatalf("expected older unread assignment second, got %v", r1)
		}
		if r2["read_at"] == nil {
			t.Fatalf("expected third row read, got %v", r2)
		}

		// 2. Only an unread release.tag_refused older than >20 read items.
		bot2 := must(w.CreateAgent(ctx, w.owner, w.ws, "RelBot2"))(t).User
		c2 := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: bot2.ID, Scopes: []string{"read", "write"}})
		tagRefusedID := addReleaseTag(bot2.ID, "release.tag_refused", "v1.0.1@def5678")
		addBusyRead(bot2.ID, "")
		check2 := must(w.Notifications(ctx, service.Actor{UserID: bot2.ID, Kind: "agent", Via: "web"}, service.NotificationQuery{Limit: 100}))(t)
		if check2.Unread != 1 || check2.Items[len(check2.Items)-1].ID != tagRefusedID {
			t.Fatalf("expected unread=1 and release.tag_refused oldest, got unread=%d last=%s", check2.Unread, check2.Items[len(check2.Items)-1].ID)
		}
		res2, _ := callJSON(t, c2, "list_notifications", map[string]any{})
		rows2 := res2["notifications"].([]any)
		if len(rows2) < 2 {
			t.Fatalf("expected at least 2 rows, got %d", len(rows2))
		}
		if rows2[0].(map[string]any)["id"] != tagRefusedID || rows2[0].(map[string]any)["read_at"] != nil {
			t.Fatalf("expected unread release.tag_refused first ahead of older read items, got %v", rows2[0])
		}
		if rows2[1].(map[string]any)["read_at"] == nil {
			t.Fatalf("expected second row read, got %v", rows2[1])
		}

		// 3. More unread entries than limit: follow cut (unread: true and before) until every unread entry is seen.
		bot3 := must(w.CreateAgent(ctx, w.owner, w.ws, "PageBot"))(t).User
		c3 := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: bot3.ID, Scopes: []string{"read", "write"}})
		oldReadIssue := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Old read"), AssigneeID: &bot3.ID}))(t)
		oldReadList := must(w.Notifications(ctx, service.Actor{UserID: bot3.ID, Kind: "agent", Via: "web"}, service.NotificationQuery{}))(t)
		must(0, w.MarkNotifications(ctx, service.Actor{UserID: bot3.ID, Kind: "agent", Via: "web"}, []string{oldReadList.Items[0].ID}, false, true))(t)
		for i := range 5 {
			must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr(fmt.Sprintf("Unread %d", i)), AssigneeID: &bot3.ID}))(t)
		}
		wantUnread := map[string]bool{}
		for _, n := range must(w.Notifications(ctx, service.Actor{UserID: bot3.ID, Kind: "agent", Via: "web"}, service.NotificationQuery{Unread: true}))(t).Items {
			wantUnread[n.ID] = true
		}
		if len(wantUnread) != 5 {
			t.Fatalf("expected 5 unread items, got %d", len(wantUnread))
		}
		gotUnread := map[string]int{}
		collectIDs := func(pageRows []any) {
			for _, raw := range pageRows {
				m := raw.(map[string]any)
				if m["key"] == oldReadIssue.Key {
					t.Fatalf("read item leaked into unread paging: %v", m)
				}
				if ids, ok := m["ids"].([]any); ok {
					for _, id := range ids {
						gotUnread[id.(string)]++
					}
				} else {
					gotUnread[m["id"].(string)]++
				}
			}
		}
		page, _ := callJSON(t, c3, "list_notifications", map[string]any{"limit": 2})
		firstCut, ok := page["cut"].(string)
		if !ok || !strings.Contains(firstCut, "unread: true") {
			t.Fatalf("expected cut telling caller to pass unread: true, got %v", page["cut"])
		}
		collectIDs(page["notifications"].([]any))
		cursor := beforeRe.FindStringSubmatch(firstCut)[1]
		for {
			nextPage, _ := callJSON(t, c3, "list_notifications", map[string]any{"unread": true, "before": cursor, "limit": 2})
			collectIDs(nextPage["notifications"].([]any))
			nextCut, hasCut := nextPage["cut"].(string)
			if !hasCut {
				break
			}
			m := beforeRe.FindStringSubmatch(nextCut)
			if m == nil {
				t.Fatalf("unread follow-up cut missing before cursor: %q", nextCut)
			}
			cursor = m[1]
		}
		if len(gotUnread) != len(wantUnread) {
			t.Fatalf("saw %d unread IDs, want %d (got=%v want=%v)", len(gotUnread), len(wantUnread), gotUnread, wantUnread)
		}
		for id := range wantUnread {
			if gotUnread[id] != 1 {
				t.Fatalf("unread ID %s seen %d times, want 1", id, gotUnread[id])
			}
		}

		// 4. Question notices on an issue with other changes stay entries of their own with question_id and text.
		bot4 := must(w.CreateAgent(ctx, w.owner, w.ws, "QBot"))(t).User
		c4 := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: bot4.ID, Scopes: []string{"read", "write"}})
		qIssue := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Question issue"), AssigneeID: &bot4.ID}))(t)
		must(w.AddComment(ctx, w.owner, qIssue.ID, "", "Before question", ""))(t)
		q := must(w.AskQuestion(ctx, service.Actor{UserID: bot4.ID, Kind: "agent", Via: "mcp"}, qIssue.ID, service.QuestionInput{
			Body: "Which color?", Options: []string{"Red", "Blue"},
		}))(t)
		must(w.AnswerQuestion(ctx, w.owner, q.ID, "Red"))(t)
		res4, _ := callJSON(t, c4, "list_notifications", map[string]any{})
		rows4 := res4["notifications"].([]any)
		var qRow, groupRow map[string]any
		for _, raw := range rows4 {
			m := raw.(map[string]any)
			if m["key"] != qIssue.Key {
				continue
			}
			if m["question_id"] != nil {
				if qRow != nil {
					t.Fatalf("unexpected second question row: %v", m)
				}
				qRow = m
			} else {
				if groupRow != nil {
					t.Fatalf("unexpected second folded row for %s: %v", qIssue.Key, m)
				}
				groupRow = m
			}
		}
		if qRow == nil || qRow["question_id"] != q.ID || qRow["question_state"] != "answered" || qRow["text"] != "Which color?" || qRow["count"] != nil {
			t.Fatalf("expected standalone question row with id=%s and text, got %v (all=%v)", q.ID, qRow, rows4)
		}
		// AnswerQuestion also adds a comment notification on the issue, so there are 3 non-question changes (assignment + 2 comments).
		if groupRow == nil || int(groupRow["count"].(float64)) != 3 || len(groupRow["ids"].([]any)) != 3 || groupRow["question_id"] != nil {
			t.Fatalf("expected non-question changes folded into one row of count 3, got %v (all=%v)", groupRow, rows4)
		}
		kinds, _ := groupRow["kinds"].([]any)
		if !slices.Contains(kinds, any("comment.created")) || !slices.Contains(kinds, any("assignee_id")) {
			t.Fatalf("expected folded kinds to include comment.created and assignee_id, got %v", kinds)
		}
	})
}

func TestListWorkspaceMembersPaging(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}})
		// Olga is member 1; add 49 more to hit the exact default limit of 50.
		for i := range 49 {
			must(w.CreateAgent(ctx, w.owner, w.ws, fmt.Sprintf("Bot %02d", i)))(t)
		}
		res50, _ := callJSON(t, c, "list_workspace_members", map[string]any{})
		if len(res50["members"].([]any)) != 50 || int(res50["total"].(float64)) != 50 || res50["cut"] != nil {
			t.Fatalf("50 members: len=%d total=%v cut=%v", len(res50["members"].([]any)), res50["total"], res50["cut"])
		}
		// 51st member triggers cut with offset 50.
		must(w.CreateAgent(ctx, w.owner, w.ws, "Bot 50"))(t)
		resCut, _ := callJSON(t, c, "list_workspace_members", map[string]any{})
		cut, _ := resCut["cut"].(string)
		if len(resCut["members"].([]any)) != 50 || int(resCut["total"].(float64)) != 51 || !strings.Contains(cut, "50 of 51 members") || !strings.Contains(cut, "offset 50") {
			t.Fatalf("51 members: len=%d total=%v cut=%q", len(resCut["members"].([]any)), resCut["total"], cut)
		}
		// Tail page has no cut.
		resTail, _ := callJSON(t, c, "list_workspace_members", map[string]any{"offset": 50})
		if len(resTail["members"].([]any)) != 1 || int(resTail["total"].(float64)) != 51 || resTail["cut"] != nil {
			t.Fatalf("members tail: len=%d total=%v cut=%v", len(resTail["members"].([]any)), resTail["total"], resTail["cut"])
		}
		// Explicit limit/offset in the middle reports from/next offset.
		resMid, _ := callJSON(t, c, "list_workspace_members", map[string]any{"limit": 2, "offset": 1})
		midCut, _ := resMid["cut"].(string)
		if len(resMid["members"].([]any)) != 2 || int(resMid["total"].(float64)) != 51 || !strings.Contains(midCut, "2 of 51 members (from 1)") || !strings.Contains(midCut, "offset 3") {
			t.Fatalf("members mid: len=%d total=%v cut=%q", len(resMid["members"].([]any)), resMid["total"], midCut)
		}
		// Clamped/out-of-range paging bounds.
		resNeg, _ := callJSON(t, c, "list_workspace_members", map[string]any{"limit": -5, "offset": -2})
		if len(resNeg["members"].([]any)) != 50 || int(resNeg["total"].(float64)) != 51 {
			t.Fatalf("members negative bounds: len=%d total=%v", len(resNeg["members"].([]any)), resNeg["total"])
		}
		resClamp, _ := callJSON(t, c, "list_workspace_members", map[string]any{"limit": 500})
		if len(resClamp["members"].([]any)) != 51 || resClamp["cut"] != nil {
			t.Fatalf("members limit 500: len=%d cut=%v", len(resClamp["members"].([]any)), resClamp["cut"])
		}
		resPast, _ := callJSON(t, c, "list_workspace_members", map[string]any{"offset": 100})
		if len(resPast["members"].([]any)) != 0 || int(resPast["total"].(float64)) != 51 || resPast["cut"] != nil {
			t.Fatalf("members past end: len=%d total=%v cut=%v", len(resPast["members"].([]any)), resPast["total"], resPast["cut"])
		}
		// A limited workspace member only sees and counts colleagues of its own projects.
		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		must(0, w.DB.Q().Exec(ctx, `UPDATE workspace_members SET limited = TRUE WHERE workspace_id = ? AND user_id IN (SELECT id FROM users WHERE kind = 'agent')`, w.ws))(t)
		linUser := must(w.AddUser(ctx, "Lin Limited", "lin@example.com", "correct horse battery", false))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, limited, joined_at) VALUES (?, ?, 'member', TRUE, 1)`, w.ws, linUser.ID))(t)
		must(w.SetProjectMember(ctx, w.owner, other.ID, linUser.ID, "member"))(t)
		linActor := service.Actor{UserID: linUser.ID, Name: linUser.Name, Kind: "human", Via: "web", SessionID: "lin-sess"}
		limited := connect(t, w.Service, linActor, service.APIKeyInput{Scopes: []string{"read"}})
		resLim, _ := callJSON(t, limited, "list_workspace_members", map[string]any{})
		if got := int(resLim["total"].(float64)); got != len(resLim["members"].([]any)) || got != 2 {
			t.Fatalf("limited members leaked hidden count: total=%d len=%d", got, len(resLim["members"].([]any)))
		}
	})
}

func TestListPagesPagingAndTree(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		use := uses(t, c)
		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		limited := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}, ProjectIDs: []string{other.ID}})
		var sharedSpace string
		for _, sp := range must(w.Spaces(ctx, w.owner, w.ws))(t) {
			if sp.ProjectID == nil {
				sharedSpace = sp.ID
			}
		}
		mkPage := func(spaceID, parentID, title string) string {
			var p *string
			if parentID != "" {
				p = &parentID
			}
			return must(w.CreatePage(ctx, w.owner, spaceID, service.NewPageInput{Title: title, ParentID: p}))(t).ID
		}
		pageIDs := func(res map[string]any) []string {
			var out []string
			for _, rawWiki := range res["wikis"].([]any) {
				for _, rawPage := range rawWiki.(map[string]any)["pages"].([]any) {
					out = append(out, rawPage.(map[string]any)["id"].(string))
				}
			}
			return out
		}
		moreOf := func(res map[string]any, id string) int {
			for _, rawWiki := range res["wikis"].([]any) {
				for _, rawPage := range rawWiki.(map[string]any)["pages"].([]any) {
					m := rawPage.(map[string]any)
					if m["id"] == id {
						if v, ok := m["more_children"].(float64); ok {
							return int(v)
						}
						return 0
					}
				}
			}
			t.Fatalf("page %s not found in %v", id, res)
			return 0
		}

		// Tree in NOVA (after the seed "Page"): seedPage, root1 -> (c1 -> (g1, g2), c2), root2.
		seedPage := w.args["page_id"].(string)
		root1 := mkPage(w.p.SpaceID, "", "Root 1")
		c1 := mkPage(w.p.SpaceID, root1, "Child 1")
		g1 := mkPage(w.p.SpaceID, c1, "Grand 1")
		g2 := mkPage(w.p.SpaceID, c1, "Grand 2")
		c2 := mkPage(w.p.SpaceID, root1, "Child 2")
		root2 := mkPage(w.p.SpaceID, "", "Root 2")

		// Full tree is depth-first without cut or more_children.
		full, _ := callJSON(t, c, "list_pages", map[string]any{"project": "NOVA"})
		wantFull := []string{seedPage, root1, c1, g1, g2, c2, root2}
		if !slices.Equal(pageIDs(full), wantFull) || int(full["total"].(float64)) != 7 || full["cut"] != nil {
			t.Fatalf("full tree: ids=%v total=%v cut=%v", pageIDs(full), full["total"], full["cut"])
		}
		if moreOf(full, root1) != 0 || moreOf(full, c1) != 0 {
			t.Fatalf("full tree unexpectedly set more_children: %v", full)
		}

		// depth: 1 returns roots, reports more_children and deeper count in cut.
		d1, _ := callJSON(t, c, "list_pages", map[string]any{"project": "NOVA", "depth": 1})
		if !slices.Equal(pageIDs(d1), []string{seedPage, root1, root2}) || int(d1["total"].(float64)) != 3 || moreOf(d1, seedPage) != 0 || moreOf(d1, root1) != 2 || moreOf(d1, root2) != 0 {
			t.Fatalf("depth 1: %v", d1)
		}
		if cut, _ := d1["cut"].(string); !strings.Contains(cut, "4 deeper pages left out by depth 1") || !strings.Contains(cut, "parent_page_id") {
			t.Fatalf("depth 1 cut = %q", cut)
		}

		// depth: 2 keeps root1 complete and marks c1 with its 2 omitted grandchildren.
		d2, _ := callJSON(t, c, "list_pages", map[string]any{"project": "NOVA", "depth": 2})
		if !slices.Equal(pageIDs(d2), []string{seedPage, root1, c1, c2, root2}) || moreOf(d2, root1) != 0 || moreOf(d2, c1) != 2 {
			t.Fatalf("depth 2: %v", d2)
		}
		if cut, _ := d2["cut"].(string); !strings.Contains(cut, "2 deeper pages left out by depth 2") {
			t.Fatalf("depth 2 cut = %q", cut)
		}

		// depth + limit combines both paging and depth omissions in cut, keeping wiki scope.
		d1l2, _ := callJSON(t, c, "list_pages", map[string]any{"project": "NOVA", "depth": 1, "limit": 2})
		if !slices.Equal(pageIDs(d1l2), []string{seedPage, root1}) || moreOf(d1l2, root1) != 2 {
			t.Fatalf("depth 1 limit 2: %v", d1l2)
		}
		if cut, _ := d1l2["cut"].(string); !strings.Contains(cut, "offset 2") || !strings.Contains(cut, `project "NOVA"`) || !strings.Contains(cut, "depth 1") || !strings.Contains(cut, "4 deeper pages") {
			t.Fatalf("depth 1 limit 2 cut = %q", cut)
		}

		// space_id and workspace scopes are kept in cut as well.
		spCutRes, _ := callJSON(t, c, "list_pages", map[string]any{"space_id": w.p.SpaceID, "limit": 1})
		if cut, _ := spCutRes["cut"].(string); !strings.Contains(cut, fmt.Sprintf(`space_id %q`, w.p.SpaceID)) || !strings.Contains(cut, "offset 1") {
			t.Fatalf("space_id limit 1 cut = %q", cut)
		}
		wsCutRes, _ := callJSON(t, c, "list_pages", map[string]any{"workspace": "Nova", "limit": 1})
		if cut, _ := wsCutRes["cut"].(string); !strings.Contains(cut, `workspace "Nova"`) || !strings.Contains(cut, "offset 1") {
			t.Fatalf("workspace limit 1 cut = %q", cut)
		}

		// limit cut mid-branch sets exact omitted direct-child counts.
		l4, _ := callJSON(t, c, "list_pages", map[string]any{"project": "NOVA", "limit": 4})
		if !slices.Equal(pageIDs(l4), []string{seedPage, root1, c1, g1}) || moreOf(l4, root1) != 1 || moreOf(l4, c1) != 1 {
			t.Fatalf("limit 4: %v", l4)
		}
		if cut, _ := l4["cut"].(string); !strings.Contains(cut, "4 of 7 pages") || !strings.Contains(cut, "offset 4") || !strings.Contains(cut, `project "NOVA"`) {
			t.Fatalf("limit 4 cut = %q", cut)
		}

		// Branch with parent_page_id (with and without depth/limit) and leaf branch.
		branch, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": root1})
		if !slices.Equal(pageIDs(branch), []string{c1, g1, g2, c2}) || int(branch["total"].(float64)) != 4 || branch["cut"] != nil {
			t.Fatalf("branch: %v", branch)
		}
		branchD1, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": root1, "depth": 1})
		if !slices.Equal(pageIDs(branchD1), []string{c1, c2}) || moreOf(branchD1, c1) != 2 {
			t.Fatalf("branch depth 1: %v", branchD1)
		}
		if cut, _ := branchD1["cut"].(string); !strings.Contains(cut, "2 deeper pages left out by depth 1") || !strings.Contains(cut, root1) {
			t.Fatalf("branch depth 1 cut = %q", cut)
		}
		branchL2, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": root1, "limit": 2})
		if cut, _ := branchL2["cut"].(string); !strings.Contains(cut, "offset 2") || !strings.Contains(cut, root1) {
			t.Fatalf("branch limit 2 cut = %q", cut)
		}
		leaf, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": root2})
		if len(leaf["wikis"].([]any)) != 0 || int(leaf["total"].(float64)) != 0 || leaf["cut"] != nil {
			t.Fatalf("leaf branch: %v", leaf)
		}

		// Archived parent: active child becomes a root when archived pages are omitted,
		// and parent_page_id still lists its active child.
		archParent := mkPage(other.SpaceID, "", "Arch Parent")
		archChild := mkPage(other.SpaceID, archParent, "Active Child")
		must(0, w.DB.Q().Exec(ctx, `UPDATE pages SET archived_at = 1 WHERE id = ?`, archParent))(t)
		othRes, _ := callJSON(t, c, "list_pages", map[string]any{"project": "OTH"})
		if !slices.Equal(pageIDs(othRes), []string{archChild}) {
			t.Fatalf("active child of archived parent: %v", othRes)
		}
		othBranch, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": archParent})
		if !slices.Equal(pageIDs(othBranch), []string{archChild}) {
			t.Fatalf("branch of archived parent: %v", othBranch)
		}
		othArch, _ := callJSON(t, c, "list_pages", map[string]any{"project": "OTH", "include_archived": true, "limit": 1})
		if cut, _ := othArch["cut"].(string); !strings.Contains(cut, `project "OTH"`) || !strings.Contains(cut, "include_archived true") {
			t.Fatalf("include_archived cut = %q", cut)
		}
		// Depth-only cut keeps both wiki scope and include_archived.
		othArchD1, _ := callJSON(t, c, "list_pages", map[string]any{"project": "OTH", "depth": 1, "include_archived": true})
		if cut, _ := othArchD1["cut"].(string); !strings.Contains(cut, "1 deeper page left out by depth 1") || !strings.Contains(cut, `project "OTH"`) || !strings.Contains(cut, "include_archived true") {
			t.Fatalf("depth-only include_archived cut = %q", cut)
		}

		// Archived page in the middle of a branch: active descendants are still reached
		// without listing the archived page, with depth, total, and more_children counted over them.
		// Tree: midRoot -> midArch (archived) -> midLeaf -> midGrand; midRoot -> midAct -> midActArch (archived) -> midActLeaf.
		midRoot := mkPage(other.SpaceID, "", "Mid Root")
		midArch := mkPage(other.SpaceID, midRoot, "Mid Arch")
		midLeaf := mkPage(other.SpaceID, midArch, "Mid Leaf")
		midGrand := mkPage(other.SpaceID, midLeaf, "Mid Grand")
		midAct := mkPage(other.SpaceID, midRoot, "Mid Active")
		midActArch := mkPage(other.SpaceID, midAct, "Mid Active Arch")
		midActLeaf := mkPage(other.SpaceID, midActArch, "Mid Active Leaf")
		must(0, w.DB.Q().Exec(ctx, `UPDATE pages SET archived_at = 1 WHERE id IN (?, ?)`, midArch, midActArch))(t)
		midFull, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": midRoot})
		if !slices.Equal(pageIDs(midFull), []string{midLeaf, midGrand, midAct, midActLeaf}) || int(midFull["total"].(float64)) != 4 || midFull["cut"] != nil {
			t.Fatalf("mid archived branch: ids=%v total=%v cut=%v", pageIDs(midFull), midFull["total"], midFull["cut"])
		}
		if moreOf(midFull, midLeaf) != 0 || moreOf(midFull, midAct) != 0 {
			t.Fatalf("mid archived branch unexpected more_children: %v", midFull)
		}
		midD1, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": midRoot, "depth": 1})
		if !slices.Equal(pageIDs(midD1), []string{midLeaf, midAct}) || int(midD1["total"].(float64)) != 2 || moreOf(midD1, midLeaf) != 1 || moreOf(midD1, midAct) != 1 {
			t.Fatalf("mid archived branch depth 1: ids=%v total=%v res=%v", pageIDs(midD1), midD1["total"], midD1)
		}
		if cut, _ := midD1["cut"].(string); !strings.Contains(cut, "2 deeper pages left out by depth 1") || !strings.Contains(cut, midRoot) {
			t.Fatalf("mid archived branch depth 1 cut = %q", cut)
		}
		midL3, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": midRoot, "limit": 3})
		if !slices.Equal(pageIDs(midL3), []string{midLeaf, midGrand, midAct}) || moreOf(midL3, midLeaf) != 0 || moreOf(midL3, midAct) != 1 {
			t.Fatalf("mid archived branch limit 3: ids=%v res=%v", pageIDs(midL3), midL3)
		}
		// With include_archived true, the archived pages count as normal levels and children.
		midWithArch, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": midRoot, "include_archived": true, "depth": 1})
		if !slices.Equal(pageIDs(midWithArch), []string{midArch, midAct}) || int(midWithArch["total"].(float64)) != 2 || moreOf(midWithArch, midArch) != 1 || moreOf(midWithArch, midAct) != 1 {
			t.Fatalf("mid archived branch include_archived depth 1: ids=%v total=%v res=%v", pageIDs(midWithArch), midWithArch["total"], midWithArch)
		}
		if cut, _ := midWithArch["cut"].(string); !strings.Contains(cut, "4 deeper pages left out by depth 1") || !strings.Contains(cut, "include_archived true") {
			t.Fatalf("mid archived branch include_archived depth 1 cut = %q", cut)
		}

		// Refusals: negative depth, mismatched wiki, and unreadable parent.
		use("list_pages", map[string]any{"project": "NOVA", "depth": -1}, false, "depth")
		use("list_pages", map[string]any{"project": "OTH", "parent_page_id": root1}, false, "not in this wiki")
		uses(t, limited)("list_pages", map[string]any{"parent_page_id": root1}, false, "not_found")

		// Default 50 across multiple wikis: 50 exact has no cut, 51st triggers cut; empty wikis omitted.
		// Already have 7 (NOVA) + 1 active (OTH archChild) + 5 active (OTH mid*) = 13 active pages; add 37 to shared wiki -> 50.
		for i := range 37 {
			mkPage(sharedSpace, "", fmt.Sprintf("Shared %02d", i))
		}
		emptyProj := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Empty"), Key: ptr("EMP")}))(t)
		all50, _ := callJSON(t, c, "list_pages", map[string]any{})
		if len(pageIDs(all50)) != 50 || int(all50["total"].(float64)) != 50 || all50["cut"] != nil {
			t.Fatalf("50 pages across wikis: len=%d total=%v cut=%v", len(pageIDs(all50)), all50["total"], all50["cut"])
		}
		for _, rw := range all50["wikis"].([]any) {
			if rw.(map[string]any)["space_id"] == emptyProj.SpaceID {
				t.Fatalf("empty wiki included alongside non-empty wikis: %v", all50["wikis"])
			}
		}
		mkPage(sharedSpace, "", "Shared 37")
		all51, _ := callJSON(t, c, "list_pages", map[string]any{})
		if cut, _ := all51["cut"].(string); len(pageIDs(all51)) != 50 || int(all51["total"].(float64)) != 51 || !strings.Contains(cut, "50 of 51 pages") || !strings.Contains(cut, "offset 50") {
			t.Fatalf("51 pages: len=%d total=%v cut=%q", len(pageIDs(all51)), all51["total"], cut)
		}
		allTail, _ := callJSON(t, c, "list_pages", map[string]any{"offset": 50})
		if len(pageIDs(allTail)) != 1 || int(allTail["total"].(float64)) != 51 || allTail["cut"] != nil {
			t.Fatalf("51 pages tail: len=%d total=%v cut=%v", len(pageIDs(allTail)), allTail["total"], allTail["cut"])
		}

		// A published page below a draft is not reached under an ancestor above the draft
		// for a reader without write access, and the draft is not revealed.
		draftProj := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Drafts"), Key: ptr("DRF")}))(t)
		dRoot := mkPage(draftProj.SpaceID, "", "Pub Root")
		dMid := must(w.CreatePage(ctx, w.owner, draftProj.SpaceID, service.NewPageInput{Title: "Hidden Draft", ParentID: &dRoot, State: ptr("draft")}))(t).ID
		dLeaf := mkPage(draftProj.SpaceID, dMid, "Pub Leaf")
		viewerUser := must(w.AddUser(ctx, "Val Viewer", "val@example.com", "correct horse battery", false))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, limited, joined_at) VALUES (?, ?, 'member', TRUE, 1)`, w.ws, viewerUser.ID))(t)
		must(w.SetProjectMember(ctx, w.owner, draftProj.ID, viewerUser.ID, "viewer"))(t)
		viewer := connect(t, w.Service, service.Actor{UserID: viewerUser.ID, Name: viewerUser.Name, Kind: "human", Via: "web", SessionID: "val-sess"}, service.APIKeyInput{Scopes: []string{"read"}})
		vBranch, _ := callJSON(t, viewer, "list_pages", map[string]any{"parent_page_id": dRoot})
		if len(vBranch["wikis"].([]any)) != 0 || int(vBranch["total"].(float64)) != 0 || vBranch["cut"] != nil {
			t.Fatalf("viewer branch above draft: %v", vBranch)
		}
		vFull, _ := callJSON(t, viewer, "list_pages", map[string]any{"project": "DRF"})
		vFullIDs := pageIDs(vFull)
		if len(vFullIDs) != 2 || !slices.Contains(vFullIDs, dRoot) || !slices.Contains(vFullIDs, dLeaf) || slices.Contains(vFullIDs, dMid) {
			t.Fatalf("viewer full wiki with draft middle: %v", vFull)
		}
		oBranch, _ := callJSON(t, c, "list_pages", map[string]any{"parent_page_id": dRoot})
		if !slices.Equal(pageIDs(oBranch), []string{dMid, dLeaf}) {
			t.Fatalf("owner branch above draft: %v", oBranch)
		}
	})
}

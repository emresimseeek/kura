package mcp

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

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

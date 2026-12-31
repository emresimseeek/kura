package service

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/jira/jiratest"
	"github.com/emresimseeek/kura/internal/store"
)

func runImportToEnd(t *testing.T, e *env) {
	t.Helper()
	ctx := t.Context()
	for i := range 20 {
		ran, err := e.RunNextImport(ctx)
		if err != nil {
			t.Fatalf("RunNextImport step %d failed: %v", i, err)
		}
		if !ran {
			return
		}
	}
	t.Fatal("import did not finish within 20 turns")
}

func jiraRunFixture(kind jira.Kind, key, name string) *jiratest.Fake {
	var fake *jiratest.Fake
	if kind == jira.KindCloud {
		fake = newCloudFake()
	} else {
		fake = newServerFake()
	}
	fake.AddProject(jira.Project{ID: "p-" + key, Key: key, Name: name, Description: name + " desc"})
	fake.AddField(jira.Field{ID: "cf_sprint", Name: "Sprint", Custom: true, Schema: jira.FieldSchema{Custom: jira.CustomSchemaSprint}})
	fake.AddField(jira.Field{ID: "cf_epic", Name: "Epic Link", Custom: true, Schema: jira.FieldSchema{Custom: jira.CustomSchemaEpicLink}})
	fake.AddField(jira.Field{ID: "cf_rank", Name: "Rank", Custom: true, Schema: jira.FieldSchema{Custom: jira.CustomSchemaRank}})
	fake.AddField(jira.Field{ID: "cf_pts", Name: "Story Points", Custom: true, Schema: jira.FieldSchema{Type: "number", Custom: jira.CustomSchemaFloat}})
	fake.AddField(jira.Field{ID: "cf_start", Name: "Start date", Custom: true, Schema: jira.FieldSchema{Type: "date", Custom: jira.CustomSchemaDatePicker}})
	fake.AddField(jira.Field{ID: "cf_note", Name: "Notes", Custom: true, Schema: jira.FieldSchema{Type: "string", Custom: jira.CustomSchemaText}})
	fake.AddField(jira.Field{ID: "cf_area", Name: "Extra", Custom: true, Schema: jira.FieldSchema{Type: "string", Custom: jira.CustomSchemaTextArea}})
	fake.AddField(jira.Field{ID: "cf_env", Name: "Env", Custom: true, Schema: jira.FieldSchema{Type: "option", Custom: jira.CustomSchemaSelect}})
	fake.AddField(jira.Field{ID: "cf_plat", Name: "Platforms", Custom: true, Schema: jira.FieldSchema{Type: "array", Items: "option", Custom: jira.CustomSchemaMultiSelect}})
	return fake
}

func jiraTextBody(kind jira.Kind, text string) any {
	if kind == jira.KindCloud {
		return adfDoc(adfPara(text))
	}
	return text
}

func TestJiraImportCompleteBothKindsAndDatabases(t *testing.T) {
	for _, kind := range []jira.Kind{jira.KindCloud, jira.KindServer} {
		t.Run(string(kind), func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				var logBuf bytes.Buffer
				e.Log = slog.New(slog.NewTextHandler(&logBuf, nil))

				// Verified active member (matched and added), verified member (matched, NOT added),
				// and unverified member (never proposed/credited automatically).
				alice := e.join("Alice", "member")
				e.sql(`UPDATE users SET email = 'alice@example.com', email_verified_at = 100 WHERE id = ?`, alice.UserID)
				bob := e.join("Bob", "member")
				e.sql(`UPDATE users SET email = 'bob@example.com', email_verified_at = 100 WHERE id = ?`, bob.UserID)
				carol := e.join("Carol", "member")
				e.sql(`UPDATE users SET email = 'carol@example.com', email_verified_at = NULL WHERE id = ?`, carol.UserID)

				// Pre-existing workspace label to verify reuse.
				existingLabel := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("backend"), Color: ptr("blue")}))(t)

				// Add a webhook on the workspace to prove import sends zero webhooks/notifications/jobs.
				_, _, hookErr := e.CreateWebhook(ctx, e.admin(), e.ws.ID, WebhookInput{
					Name: ptr("Hook"), URL: ptr("http://127.0.0.1:9/"), EventKinds: &[]string{"issue.created"},
				})
				e.ok(hookErr)
				notifBefore := e.count(`SELECT COUNT(*) FROM notifications`)
				hookBefore := e.count(`SELECT COUNT(*) FROM webhook_deliveries`)
				jobBefore := e.count(`SELECT COUNT(*) FROM agent_jobs`)

				srcKey := "OPS_CORE"
				if kind == jira.KindServer {
					srcKey = "OPSC"
				}
				fake := jiraRunFixture(kind, srcKey, "Core Ops")
				e.jiraHTTP = fake.Client()

				epicType := jira.IssueType{ID: "1", Name: "Epic", HierarchyLevel: 1}
				if kind == jira.KindServer {
					epicType.HierarchyLevel = 0 // Server detects epics via epic link targets.
				}
				taskType := jira.IssueType{ID: "2", Name: "Task", HierarchyLevel: 0}
				subType := jira.IssueType{ID: "3", Name: "Sub-task", Subtask: true, HierarchyLevel: -1}
				fake.SetIssueTypes(srcKey, []jira.IssueType{epicType, taskType, subType})

				stBacklog := jira.Status{ID: "s1", Name: "Backlog", StatusCategory: jira.StatusCategory{Key: "new"}}
				stTodo := jira.Status{ID: "s2", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
				stProg := jira.Status{ID: "s3", Name: "Working", StatusCategory: jira.StatusCategory{Key: "indeterminate"}}
				stDone := jira.Status{ID: "s4", Name: "Closed", StatusCategory: jira.StatusCategory{Key: "done"}}
				fake.SetStatuses(srcKey, []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stBacklog, stTodo, stProg, stDone}}})
				fake.SetPriorities([]jira.Priority{
					{ID: "p1", Name: "Highest"}, {ID: "p2", Name: "Blocker"}, {ID: "p3", Name: "Major"}, {ID: "p4", Name: "Low"},
				})
				fake.SetComponents(srcKey, []jira.Component{{ID: "c1", Name: "API"}})
				fake.SetVersions(srcKey, []jira.Version{
					{ID: "v1", Name: "1.0", Description: "GA", ReleaseDate: "2026-06-01"},
					{ID: "v2", Name: "0.9", Released: true},
				})

				sClosed := jira.Sprint{ID: 10, Name: "S1", State: "closed", StartDate: "2026-01-01T00:00:00Z", EndDate: "2026-01-14T00:00:00Z"}
				sActOld := jira.Sprint{ID: 11, Name: "S2", State: "active", ActivatedDate: "2026-02-01T09:00:00Z"}
				sActNew := jira.Sprint{ID: 12, Name: "S3", State: "active", ActivatedDate: "2026-02-15T09:00:00Z"}

				uAlice := &jira.User{AccountID: "u-alice", DisplayName: "Alice Jira", EmailAddress: strPtr("alice@example.com")}
				uBob := &jira.User{AccountID: "u-bob", DisplayName: "Bob Jira", EmailAddress: strPtr("bob@example.com")}
				uCarol := &jira.User{AccountID: "u-carol", DisplayName: "Carol Jira", EmailAddress: strPtr("carol@example.com")}
				internalFalse := false
				overflowText := strings.Repeat("Z", 5100)

				// #1: Root epic (done, resolution date kept, rank later than #5 to test ordering).
				fake.AddIssue(srcKey, jiratest.FakeIssue{
					ID: "1001", Key: srcKey + "-1",
					Fields: map[string]any{
						"summary":        "Root epic",
						"issuetype":      epicType,
						"status":         stDone,
						"priority":       jira.Priority{ID: "p1", Name: "Highest"},
						"description":    jiraTextBody(kind, "See "+srcKey+"-5 and "+fake.BaseURL()+"/browse/"+srcKey+"-10."),
						"resolution":     jira.Resolution{ID: "r1", Name: "Fixed"},
						"resolutiondate": "2026-03-01T10:00:00.000+0000",
						"created":        "2026-01-10T08:00:00.000+0000",
						"updated":        "2026-03-01T10:00:00.000+0000",
						"reporter":       uAlice,
						"assignee":       uAlice,
						"components":     []jira.Component{{ID: "c1", Name: "API"}},
						"fixVersions":    []jira.Version{{ID: "v2", Name: "0.9", Released: true}},
						"versions":       []jira.Version{{ID: "v1", Name: "1.0"}},
						"labels":         []string{"Backend", "new-tag"},
						"timetracking":   map[string]any{"originalEstimateSeconds": 7200},
						"cf_pts":         3.5,
						"cf_start":       "2026-01-11",
						"cf_note":        "short note",
						"cf_area":        jiraTextBody(kind, overflowText),
						"cf_env":         map[string]any{"value": "prod"},
						"cf_plat":        []map[string]any{{"value": "linux"}, {"value": "mac"}},
						"cf_rank":        "0|i00009:",
						"cf_sprint":      []jira.Sprint{sClosed, sActOld, sActNew},
						"duedate":        "2026-02-01",
						"watches":        map[string]any{"watchCount": 2},
						"votes":          map[string]any{"votes": 4},
					},
					Comments: []jira.Comment{
						{ID: "c1", Author: uAlice, Body: mustJSONRaw(jiraTextBody(kind, "Visible ref "+srcKey+"-5")), Created: "2026-01-11T09:00:00.000+0000"},
						{ID: "c2", Author: uBob, Body: mustJSONRaw(jiraTextBody(kind, "Internal note")), Created: "2026-01-12T09:00:00.000+0000", JSDPublic: &internalFalse},
						{ID: "c3", Author: uAlice, Body: mustJSONRaw(jiraTextBody(kind, "SECRET_COMMENT_TEXT")), Visibility: &jira.Visibility{Type: "role", Value: "Admins"}},
					},
					Worklogs: []jira.Worklog{
						{ID: "w1", Author: uAlice, TimeSpentSeconds: 3600, Started: "2026-01-15T10:00:00.000+0000", Created: "2026-01-15T11:00:00.000+0000", Comment: mustJSONRaw(jiraTextBody(kind, "Investigated"))},
						{ID: "w2", Author: uAlice, TimeSpentSeconds: 600, Visibility: &jira.Visibility{Type: "role", Value: "Admins"}},
						{ID: "w3", Author: uAlice, TimeSpentSeconds: 0},
					},
					RemoteLinks: []jira.RemoteLink{
						{ID: 1, Object: jira.RemoteObject{URL: "https://docs.example.com/spec", Title: "Spec"}},
						{ID: 2, Object: jira.RemoteObject{URL: "javascript:alert(1)", Title: "Bad"}},
					},
				})

				// #5 (gap from 1->5): Child epic (epic above epic -> relates link), unassigned-in-project Bob goes to text field, resolutiondate dropped (not done).
				fake.AddIssue(srcKey, jiratest.FakeIssue{
					ID: "1005", Key: srcKey + "-5",
					Fields: map[string]any{
						"summary":        "Child epic",
						"issuetype":      epicType,
						"status":         stProg,
						"priority":       jira.Priority{ID: "p2", Name: "Blocker"},
						"parent":         map[string]any{"key": srcKey + "-1"},
						"resolutiondate": "2026-03-02T10:00:00.000+0000",
						"created":        "2026-01-12T08:00:00.000+0000",
						"updated":        "2026-01-12T08:00:00.000+0000",
						"reporter":       uCarol,
						"assignee":       uBob,
						"cf_rank":        "0|i00001:",
						"issuelinks": []jira.IssueLink{
							{ID: "lk1", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, OutwardIssue: &jira.LinkedIssue{Key: srcKey + "-10"}},
							{ID: "lk2", Type: jira.IssueLinkType{Name: "Cloners", Outward: "clones", Inward: "is cloned by"}, OutwardIssue: &jira.LinkedIssue{Key: srcKey + "-10"}},
							{ID: "lk-cross", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, OutwardIssue: &jira.LinkedIssue{Key: "WEB-7"}},
						},
					},
				})

				// #7: Restricted issue — number stays free, title never stored anywhere!
				fake.AddIssue(srcKey, jiratest.FakeIssue{
					ID: "1007", Key: srcKey + "-7",
					Fields: map[string]any{
						"summary":   "SECRET_RESTRICTED_TITLE",
						"issuetype": taskType,
						"status":    stTodo,
						"security":  map[string]any{"id": "10000", "name": "Confidential"},
					},
				})

				// #10: Task linked to #1 via epic link (Server detects epic type via this link!), blocks #5.
				fake.AddIssue(srcKey, jiratest.FakeIssue{
					ID: "1010", Key: srcKey + "-10",
					Fields: map[string]any{
						"summary":   "Story under epic",
						"issuetype": taskType,
						"status":    stBacklog,
						"priority":  jira.Priority{ID: "p3", Name: "Major"},
						"cf_epic":   srcKey + "-1",
						"created":   "2026-01-13T08:00:00.000+0000",
						"updated":   "2026-01-13T08:00:00.000+0000",
						"cf_rank":   "0|i00005:",
						"issuelinks": []jira.IssueLink{
							{ID: "lk1", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, InwardIssue: &jira.LinkedIssue{Key: srcKey + "-5"}},
						},
					},
				})

				// #12: Subtask whose parent is restricted #7 -> promoted to first standard type without parent.
				fake.AddIssue(srcKey, jiratest.FakeIssue{
					ID: "1012", Key: srcKey + "-12",
					Fields: map[string]any{
						"summary":   "Orphan subtask",
						"issuetype": subType,
						"status":    stTodo,
						"priority":  jira.Priority{ID: "p4", Name: "Low"},
						"parent":    map[string]any{"key": srcKey + "-7"},
						"created":   "2026-01-14T08:00:00.000+0000",
						"updated":   "2026-01-14T08:00:00.000+0000",
						"cf_rank":   "0|i00003:",
					},
				})

				// Connect, run dry run.
				var connIn ImportConnectionInput
				if kind == jira.KindCloud {
					connIn = ImportConnectionInput{Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token()}
				} else {
					connIn = ImportConnectionInput{Kind: ImportSourceJiraServer, Address: fake.BaseURL(), Token: fake.Token()}
				}
				conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, connIn))(t)
				dry := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: srcKey}))(t)
				runImportToEnd(t, e)
				dry = must(e.ImportRunView(ctx, e.owner, dry.ID))(t)
				if dry.State != ImportStateDone || dry.DryRun == nil {
					t.Fatalf("dry run failed: state=%s stop=%s", dry.State, dry.StopReason)
				}

				// Match Alice with add_to_project=true; keep Bob matched with add_to_project=false.
				targetKey := "NEWOPS"
				dry = must(e.UpdateImportMapping(ctx, e.owner, dry.ID, JiraMappingInput{
					TargetKey: &targetKey,
					People: map[string]JiraPersonChoice{
						"u-alice": {UserID: alice.UserID, AddToProject: true},
						"u-bob":   {UserID: bob.UserID, AddToProject: false},
					},
				}))(t)

				// Start real import and run to completion.
				imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
				runImportToEnd(t, e)
				imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
				if imp.State != ImportStateDone || imp.ProjectID == nil {
					t.Fatalf("import did not finish cleanly: state=%s stop=%s", imp.State, imp.StopReason)
				}
				projID := *imp.ProjectID

				// Project is private, next_issue_number >= 13, sprints enabled, space vouched.
				var proj Project
				e.ok(e.DB.Q().Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, projID))
				if proj.Key != "NEWOPS" || proj.Visibility != "private" || !proj.SprintsEnabled || proj.NextIssueNumber < 13 {
					t.Fatalf("unexpected project state: %+v", proj)
				}
				var vouched bool
				e.ok(e.DB.Q().Get(ctx, &vouched, `SELECT vouched FROM spaces WHERE project_id = ?`, projID))
				if !vouched {
					t.Fatal("expected spaces.vouched=true when manager credited Alice")
				}

				// Verify Alice is a project member and Bob is NOT.
				if e.count(`SELECT COUNT(*) FROM project_members WHERE project_id = ? AND user_id = ?`, projID, alice.UserID) != 1 {
					t.Fatal("expected Alice added to project_members")
				}
				if e.count(`SELECT COUNT(*) FROM project_members WHERE project_id = ? AND user_id = ?`, projID, bob.UserID) != 0 {
					t.Fatal("expected Bob NOT added to project_members")
				}

				// Verify issues, gaps, numbers, outside=true, dates, authors, key rewriting, backlog rank order.
				type testIssueRow struct {
					ID          string   `db:"id"`
					Number      int64    `db:"number"`
					TypeID      string   `db:"type_id"`
					ParentID    *string  `db:"parent_id"`
					StatusID    string   `db:"status_id"`
					SprintID    *string  `db:"sprint_id"`
					Title       string   `db:"title"`
					Description string   `db:"description"`
					Priority    string   `db:"priority"`
					AssigneeID  *string  `db:"assignee_id"`
					ReporterID  *string  `db:"reporter_id"`
					Imported    *string  `db:"imported_name"`
					Estimate    *float64 `db:"estimate"`
					StartDate   *string  `db:"start_date"`
					DueDate     *string  `db:"due_date"`
					Rank        string   `db:"rank"`
					ResolvedAt  *int64   `db:"resolved_at"`
					Outside     bool     `db:"outside"`
				}
				var issues []testIssueRow
				e.ok(e.DB.Q().Select(ctx, &issues, `SELECT id, number, type_id, parent_id, status_id, sprint_id, title, description, priority, assignee_id, reporter_id, imported_name, estimate, start_date, due_date, rank, resolved_at, outside FROM issues WHERE project_id = ? ORDER BY rank, id`, projID))
				if len(issues) != 4 {
					t.Fatalf("got %d issues, want 4 (#1, #5, #10, #12; #7 restricted)", len(issues))
				}
				// Expected Jira rank order: #5 (i00001), #12 (i00003), #10 (i00005), #1 (i00009).
				gotOrder := []int64{issues[0].Number, issues[1].Number, issues[2].Number, issues[3].Number}
				wantOrder := []int64{5, 12, 10, 1}
				if !slices.Equal(gotOrder, wantOrder) {
					t.Fatalf("backlog rank order got %v, want %v", gotOrder, wantOrder)
				}
				byNum := map[int64]testIssueRow{}
				for _, is := range issues {
					byNum[is.Number] = is
					if !is.Outside {
						t.Fatalf("issue #%d expected outside=true", is.Number)
					}
				}
				is1 := byNum[1]
				if deref(is1.ReporterID) != alice.UserID || deref(is1.AssigneeID) != alice.UserID || is1.ResolvedAt == nil || is1.Priority != "urgent" {
					t.Fatalf("unexpected issue #1: %+v", is1)
				}
				if is1.Estimate == nil || *is1.Estimate != 3.5 || deref(is1.StartDate) != "2026-01-11" || deref(is1.DueDate) != "2026-02-01" {
					t.Fatalf("unexpected #1 estimate/dates: est=%v start=%v due=%v", is1.Estimate, is1.StartDate, is1.DueDate)
				}
				if !strings.Contains(is1.Description, "NEWOPS-5") || !strings.Contains(is1.Description, "NEWOPS-10") || strings.Contains(is1.Description, "/browse/"+srcKey+"-10") {
					t.Fatalf("expected key and /browse/ rewriting in #1 description, got %q", is1.Description)
				}
				if !strings.Contains(is1.Description, "## Extra") || !strings.Contains(is1.Description, overflowText) {
					t.Fatalf("expected overflow field appended to #1 description")
				}
				// Reused label backend + new-tag.
				if e.count(`SELECT COUNT(*) FROM issue_labels WHERE issue_id = ? AND label_id = ?`, is1.ID, existingLabel.ID) != 1 {
					t.Fatal("expected existing backend label reused on #1")
				}
				// Fix version v2 -> fixes, affected version v1 -> affects.
				if e.count(`SELECT COUNT(*) FROM issue_releases WHERE issue_id = ? AND kind = 'fixes'`, is1.ID) != 1 ||
					e.count(`SELECT COUNT(*) FROM issue_releases WHERE issue_id = ? AND kind = 'affects'`, is1.ID) != 1 {
					t.Fatal("expected fixes and affects releases on #1")
				}
				// Only 1 active sprint (sActNew=S3).
				if e.count(`SELECT COUNT(*) FROM sprints WHERE project_id = ? AND state = 'active'`, projID) != 1 {
					t.Fatal("expected exactly one active sprint")
				}
				var activeSprintName string
				e.ok(e.DB.Q().Get(ctx, &activeSprintName, `SELECT name FROM sprints WHERE project_id = ? AND state = 'active'`, projID))
				if activeSprintName != "S3" {
					t.Fatalf("expected S3 active, got %q", activeSprintName)
				}

				// #5: not done -> resolved_at nil; Carol unverified -> reporter_id nil, imported_name Carol Jira;
				// Bob has no project access -> assignee_id nil and "Assignee in Jira" holds "Bob Jira".
				is5 := byNum[5]
				if is5.ResolvedAt != nil || is5.ReporterID != nil || deref(is5.Imported) != "Carol Jira" || is5.AssigneeID != nil {
					t.Fatalf("unexpected issue #5: %+v", is5)
				}
				var assigneeFieldVal string
				e.ok(e.DB.Q().Get(ctx, &assigneeFieldVal, `SELECT v.value FROM custom_field_values v JOIN custom_fields f ON f.id = v.field_id WHERE v.issue_id = ? AND f.name = ?`, is5.ID, jira.ReservedAssigneeFld))
				if assigneeFieldVal != `"Bob Jira"` {
					t.Fatalf("expected Assignee in Jira = Bob Jira, got %s", assigneeFieldVal)
				}

				// #10: parent is #1 (epic link).
				is10 := byNum[10]
				if deref(is10.ParentID) != is1.ID {
					t.Fatalf("expected #10 parent=#1, got %v", is10.ParentID)
				}

				// #12: subtask promoted to standard, parent nil.
				is12 := byNum[12]
				var level12 string
				e.ok(e.DB.Q().Get(ctx, &level12, `SELECT level FROM issue_types WHERE id = ?`, is12.TypeID))
				if is12.ParentID != nil || level12 != "standard" {
					t.Fatalf("expected #12 promoted to standard without parent, got parent=%v level=%s", is12.ParentID, level12)
				}

				// Comments: visible c1 (rewritten key), internal c2 prefixed, restricted c3 omitted.
				var cms []Comment
				e.ok(e.DB.Q().Select(ctx, &cms, `SELECT id, issue_id, page_id, parent_id, author_id, imported_name, body, resolved_at, edited_at, created_at FROM comments WHERE issue_id = ? ORDER BY created_at`, is1.ID))
				if len(cms) != 2 {
					t.Fatalf("got %d comments on #1, want 2", len(cms))
				}
				if !strings.Contains(cms[0].Body, "NEWOPS-5") || deref(cms[0].AuthorID) != alice.UserID {
					t.Fatalf("unexpected comment 0: %+v", cms[0])
				}
				if !strings.HasPrefix(cms[1].Body, "Internal comment in Jira") || deref(cms[1].AuthorID) != bob.UserID {
					t.Fatalf("unexpected internal comment 1: %+v", cms[1])
				}

				// Worklogs: only w1 (3600s); restricted w2 and 0s w3 omitted.
				if e.count(`SELECT COUNT(*) FROM time_entries WHERE issue_id = ?`, is1.ID) != 1 {
					t.Fatal("expected 1 worklog on #1")
				}

				// Remote links: only https spec kept; javascript dropped.
				if e.count(`SELECT COUNT(*) FROM issue_urls WHERE issue_id = ? AND url = 'https://docs.example.com/spec'`, is1.ID) != 1 ||
					e.count(`SELECT COUNT(*) FROM issue_urls WHERE issue_id = ? AND url LIKE 'javascript:%'`, is1.ID) != 0 {
					t.Fatal("unexpected remote links on #1")
				}

				// Issue links: #5 blocks #10 (deduped!), #5 relates #10 (Cloners), #1 relates #5 (epic-above-epic), placeholder URL for WEB-7.
				if e.count(`SELECT COUNT(*) FROM issue_links WHERE kind = 'blocks' AND source_id = ? AND target_id = ?`, is5.ID, is10.ID) != 1 {
					t.Fatal("expected deduped blocks link #5 -> #10")
				}
				if e.count(`SELECT COUNT(*) FROM issue_links WHERE kind = 'relates' AND ((source_id = ? AND target_id = ?) OR (source_id = ? AND target_id = ?))`, is5.ID, is10.ID, is10.ID, is5.ID) != 1 {
					t.Fatal("expected Cloners converted to relates link between #5 and #10")
				}
				if e.count(`SELECT COUNT(*) FROM issue_links WHERE kind = 'relates' AND ((source_id = ? AND target_id = ?) OR (source_id = ? AND target_id = ?))`, is1.ID, is5.ID, is5.ID, is1.ID) != 1 {
					t.Fatal("expected epic-above-epic converted to relates link between #1 and #5")
				}
				if e.count(`SELECT COUNT(*) FROM issue_urls WHERE issue_id = ? AND url = ?`, is5.ID, fake.BaseURL()+"/browse/WEB-7") != 1 {
					t.Fatal("expected placeholder Jira URL for unresolved cross-project link WEB-7")
				}

				// Zero notifications, webhooks, automations, or agent jobs fired.
				if e.count(`SELECT COUNT(*) FROM notifications`) != notifBefore ||
					e.count(`SELECT COUNT(*) FROM webhook_deliveries`) != hookBefore ||
					e.count(`SELECT COUNT(*) FROM agent_jobs`) != jobBefore ||
					e.count(`SELECT COUNT(*) FROM automation_runs`) != 0 {
					t.Fatal("import unexpectedly triggered notifications, webhooks, automations, or agent jobs")
				}

				// Connection token and dry-run emails were wiped on finish.
				connAfter := must(e.ImportConnection(ctx, e.owner, conn.ID))(t)
				if connAfter.HasToken {
					t.Fatal("expected connection token deleted after real import completed")
				}
				dryAfter := must(e.ImportRunView(ctx, e.owner, dry.ID))(t)
				for _, p := range dryAfter.DryRun.People {
					if p.Email != "" {
						t.Fatalf("expected dry-run email cleared after token deletion, got %q", p.Email)
					}
				}

				// Secret token and restricted title never appear anywhere in DB or logs.
				if strings.Contains(logBuf.String(), fake.Token()) {
					t.Fatal("log leaked token")
				}
				for _, q := range []struct {
					name string
					sql  string
				}{
					{"issues", `SELECT title || ' ' || description || ' ' || COALESCE(imported_name, '') FROM issues`},
					{"comments", `SELECT body || ' ' || COALESCE(imported_name, '') FROM comments`},
					{"time_entries", `SELECT note || ' ' || COALESCE(imported_name, '') FROM time_entries`},
					{"import_notes", `SELECT reason || ' ' || external_id || ' ' || detail || ' ' || data FROM import_notes`},
					{"import_records", `SELECT external_id || ' ' || data FROM import_records`},
					{"imports", `SELECT source_name || ' ' || mapping || ' ' || place || ' ' || counts || ' ' || note_counts || ' ' || stop_reason FROM imports`},
					{"events", `SELECT kind || ' ' || COALESCE(old_value, '') || ' ' || COALESCE(new_value, '') FROM events`},
					{"audit_log", `SELECT action || ' ' || details FROM audit_log`},
				} {
					var texts []string
					e.ok(e.DB.Q().Select(ctx, &texts, q.sql))
					joined := strings.Join(texts, "\n")
					if strings.Contains(joined, fake.Token()) {
						t.Fatalf("table %s leaked token", q.name)
					}
					if strings.Contains(joined, "SECRET_RESTRICTED_TITLE") || strings.Contains(joined, "SECRET_COMMENT_TEXT") {
						t.Fatalf("table %s leaked restricted content", q.name)
					}
				}

				// Report compares both sides and lists differences & restricted key (never title).
				rep := must(e.ImportReportView(ctx, e.owner, imp.ID))(t)
				if rep.State != ImportStateDone || !rep.Vouched || rep.Withheld {
					t.Fatalf("unexpected report header: %+v", rep)
				}
				if !slices.Equal(rep.RestrictedIssueKeys, []string{srcKey + "-7"}) {
					t.Fatalf("unexpected restricted keys in report: %v", rep.RestrictedIssueKeys)
				}
				rowByKind := map[string]JiraReportRow{}
				for _, r := range rep.Rows {
					rowByKind[r.Kind] = r
				}
				if rowByKind["issues"].JiraCount != 5 || rowByKind["issues"].ImportedCount != 4 || rowByKind["issues"].SkippedCount != 1 || rowByKind["issues"].Difference != 1 {
					t.Fatalf("unexpected report issues row: %+v", rowByKind["issues"])
				}
				if rowByKind["comments"].JiraCount != 3 || rowByKind["comments"].ImportedCount != 2 || rowByKind["comments"].SkippedCount != 1 {
					t.Fatalf("unexpected report comments row: %+v", rowByKind["comments"])
				}
				if rowByKind["worklogs"].JiraCount != 3 || rowByKind["worklogs"].ImportedCount != 1 || rowByKind["worklogs"].SkippedCount != 2 {
					t.Fatalf("unexpected report worklogs row: %+v", rowByKind["worklogs"])
				}

				// Now import project WEB from the same Jira site and verify the waiting cross-project link resolves!
				fake.AddProject(jira.Project{ID: "p-WEB", Key: "WEB", Name: "Web App"})
				fake.SetIssueTypes("WEB", []jira.IssueType{taskType})
				fake.SetStatuses("WEB", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
				fake.AddIssue("WEB", jiratest.FakeIssue{
					ID: "2007", Key: "WEB-7",
					Fields: map[string]any{
						"summary":   "Web target",
						"issuetype": taskType,
						"status":    stTodo,
						"created":   "2026-01-20T08:00:00.000+0000",
						"updated":   "2026-01-20T08:00:00.000+0000",
						"issuelinks": []jira.IssueLink{
							{ID: "lk-cross", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, InwardIssue: &jira.LinkedIssue{Key: srcKey + "-5"}},
						},
					},
				})
				must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, fake.Token()))(t)
				dryWeb := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "WEB"}))(t)
				runImportToEnd(t, e)
				impWeb := must(e.StartImport(ctx, e.owner, dryWeb.ID, JiraStartInput{}))(t)
				runImportToEnd(t, e)
				impWeb = must(e.ImportRunView(ctx, e.owner, impWeb.ID))(t)
				if impWeb.State != ImportStateDone || impWeb.ProjectID == nil {
					t.Fatalf("WEB import failed: state=%s stop=%s", impWeb.State, impWeb.StopReason)
				}
				var web7ID string
				e.ok(e.DB.Q().Get(ctx, &web7ID, `SELECT id FROM issues WHERE project_id = ? AND number = 7`, *impWeb.ProjectID))
				if e.count(`SELECT COUNT(*) FROM issue_links WHERE kind = 'blocks' AND source_id = ? AND target_id = ?`, is5.ID, web7ID) != 1 {
					t.Fatal("expected cross-project link #5 -> WEB-7 created after WEB imported")
				}
				if e.count(`SELECT COUNT(*) FROM issue_urls WHERE issue_id = ? AND url = ?`, is5.ID, fake.BaseURL()+"/browse/WEB-7") != 0 {
					t.Fatal("expected placeholder URL removed after cross-project link resolved")
				}
			})
		})
	}
}

func TestJiraImportStopAfterEveryPhaseAndResume(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := jiraRunFixture(jira.KindCloud, "STOP", "Stop Test")
		e.jiraHTTP = fake.Client()
		taskType := jira.IssueType{ID: "2", Name: "Task"}
		stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("STOP", []jira.IssueType{taskType})
		fake.SetStatuses("STOP", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		fake.AddIssue("STOP", jiratest.FakeIssue{
			ID: "1", Key: "STOP-1",
			Fields:   map[string]any{"summary": "One", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
			Comments: []jira.Comment{{ID: "cm1", Body: mustJSONRaw(adfDoc(adfPara("Hi"))), Created: "2026-01-01T01:00:00Z"}},
		})
		fake.AddIssue("STOP", jiratest.FakeIssue{
			ID: "2", Key: "STOP-2",
			Fields: map[string]any{
				"summary": "Two", "issuetype": taskType, "status": stDone, "created": "2026-01-02T00:00:00Z", "updated": "2026-01-02T00:00:00Z",
				"issuelinks": []jira.IssueLink{{ID: "l1", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, OutwardIssue: &jira.LinkedIssue{Key: "STOP-1"}}},
			},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		dry := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "STOP"}))(t)
		runImportToEnd(t, e)

		imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
		stoppedPhases := map[string]bool{}
		var stopOrder []string
		e.onImportStep = func(step, id string) {
			if id != imp.ID || !strings.HasPrefix(step, "jira:") {
				return
			}
			phase := strings.TrimPrefix(step, "jira:")
			if phase == jiraRunPhaseReport || stoppedPhases[phase] {
				return
			}
			stoppedPhases[phase] = true
			stopOrder = append(stopOrder, phase)
			_, _ = e.StopImport(ctx, e.owner, imp.ID)
		}
		defer func() { e.onImportStep = nil }()

		for range 12 {
			cur := must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
			if cur.State == ImportStateDone {
				break
			}
			if cur.State == ImportStateStopped {
				cur = must(e.ResumeImportRun(ctx, e.owner, imp.ID))(t)
			}
			ran, err := e.RunNextImport(ctx)
			if err != nil {
				t.Fatalf("RunNextImport error: %v", err)
			}
			if !ran {
				t.Fatal("expected import turn to run")
			}
		}

		wantPhases := []string{jiraRunPhaseProject, jiraRunPhaseSchema, jiraRunPhaseIssues, jiraRunPhaseLinks, jiraRunPhaseOrder}
		if !slices.Equal(stopOrder, wantPhases) {
			t.Fatalf("stopped phases got %v, want %v", stopOrder, wantPhases)
		}
		final := must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
		if final.State != ImportStateDone || final.ProjectID == nil {
			t.Fatalf("expected done after resuming all phases, got state=%s stop=%s", final.State, final.StopReason)
		}
		if e.count(`SELECT COUNT(*) FROM issues WHERE project_id = ?`, *final.ProjectID) != 2 {
			t.Fatal("expected exactly 2 issues after stop/resume at every phase")
		}
		if e.count(`SELECT COUNT(*) FROM comments c JOIN issues i ON i.id = c.issue_id WHERE i.project_id = ?`, *final.ProjectID) != 1 {
			t.Fatal("expected exactly 1 comment after stop/resume")
		}
		if e.count(`SELECT COUNT(*) FROM issue_links l JOIN issues i ON i.id = l.source_id WHERE i.project_id = ?`, *final.ProjectID) != 1 {
			t.Fatal("expected exactly 1 link after stop/resume")
		}
	})
}

func TestJiraImportSecondRunDeletedAndNumberCollision(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := jiraRunFixture(jira.KindServer, "RUN2", "Second Run")
		e.jiraHTTP = fake.Client()
		fake.SetPageSize(2)
		taskType := jira.IssueType{ID: "2", Name: "Task"}
		stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("RUN2", []jira.IssueType{taskType})
		fake.SetStatuses("RUN2", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})

		fake.AddIssue("RUN2", jiratest.FakeIssue{
			ID: "1", Key: "RUN2-1",
			Fields: map[string]any{"summary": "Original 1", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
		})
		fake.AddIssue("RUN2", jiratest.FakeIssue{
			ID: "2", Key: "RUN2-2",
			Fields: map[string]any{"summary": "Will be trashed", "issuetype": taskType, "status": stTodo, "created": "2026-01-02T00:00:00Z", "updated": "2026-01-02T00:00:00Z"},
		})
		fake.AddIssue("RUN2", jiratest.FakeIssue{
			ID: "3", Key: "RUN2-3",
			Fields: map[string]any{"summary": "Will be purged", "issuetype": taskType, "status": stTodo, "created": "2026-01-03T00:00:00Z", "updated": "2026-01-03T00:00:00Z"},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraServer, Address: fake.BaseURL(), Token: fake.Token(),
		}))(t)
		dry := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "RUN2"}))(t)
		runImportToEnd(t, e)
		imp1 := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
		runImportToEnd(t, e)
		imp1 = must(e.ImportRunView(ctx, e.owner, imp1.ID))(t)
		projID := *imp1.ProjectID

		// Edit #1 in Kura, trash #2, permanently delete #3.
		var id1, id2, id3 string
		e.ok(e.DB.Q().Get(ctx, &id1, `SELECT id FROM issues WHERE project_id = ? AND number = 1`, projID))
		e.ok(e.DB.Q().Get(ctx, &id2, `SELECT id FROM issues WHERE project_id = ? AND number = 2`, projID))
		e.ok(e.DB.Q().Get(ctx, &id3, `SELECT id FROM issues WHERE project_id = ? AND number = 3`, projID))
		must(e.UpdateIssue(ctx, e.owner, id1, IssueInput{Title: ptr("Local edit kept")}))(t)
		must(0, e.DeleteIssue(ctx, e.owner, id2, false))(t)
		must(0, e.DeleteIssue(ctx, e.owner, id3, false))(t)
		must(0, e.DeleteIssue(ctx, e.owner, id3, true))(t)

		// Create a native Kura issue — it gets #4, colliding with a new Jira issue RUN2-4!
		native := must(e.CreateIssue(ctx, e.owner, projID, IssueInput{Title: ptr("Native Kura 4")}))(t)
		if native.Number != 4 {
			t.Fatalf("expected native issue to take #4, got #%d", native.Number)
		}

		// Update RUN2-1 in Jira, and add RUN2-4 (collides!) and RUN2-6 (new gap number, references RUN2-4).
		fake2 := jiraRunFixture(jira.KindServer, "RUN2", "Second Run")
		fake2.SetPageSize(2)
		fake2.SetIssueTypes("RUN2", []jira.IssueType{taskType})
		fake2.SetStatuses("RUN2", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		fake2.AddIssue("RUN2", jiratest.FakeIssue{
			ID: "1", Key: "RUN2-1",
			Fields: map[string]any{"summary": "Changed in Jira", "issuetype": taskType, "status": stDone, "created": "2026-01-01T00:00:00Z", "updated": "2026-02-01T00:00:00Z"},
		})
		fake2.AddIssue("RUN2", jiratest.FakeIssue{
			ID: "2", Key: "RUN2-2",
			Fields: map[string]any{"summary": "Will be trashed", "issuetype": taskType, "status": stTodo, "created": "2026-01-02T00:00:00Z", "updated": "2026-01-02T00:00:00Z"},
		})
		fake2.AddIssue("RUN2", jiratest.FakeIssue{
			ID: "3", Key: "RUN2-3",
			Fields: map[string]any{"summary": "Will be purged", "issuetype": taskType, "status": stTodo, "created": "2026-01-03T00:00:00Z", "updated": "2026-01-03T00:00:00Z"},
		})
		fake2.AddIssue("RUN2", jiratest.FakeIssue{
			ID: "4", Key: "RUN2-4",
			Fields: map[string]any{"summary": "Jira 4 collides", "issuetype": taskType, "status": stTodo, "created": "2026-01-04T00:00:00Z", "updated": "2026-01-04T00:00:00Z"},
		})
		fake2.AddIssue("RUN2", jiratest.FakeIssue{
			ID: "6", Key: "RUN2-6",
			Fields: map[string]any{"summary": "Jira 6", "description": "Refers to RUN2-4 and RUN2-1", "issuetype": taskType, "status": stTodo, "created": "2026-01-06T00:00:00Z", "updated": "2026-01-06T00:00:00Z"},
		})
		e.jiraHTTP = fake2.Client()

		// Token was deleted after run 1, so re-starting without a token returns 409 import_token_missing.
		e.refused(skip(e.StartImport(ctx, e.owner, imp1.ID, JiraStartInput{})), "import_token_missing")

		must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, fake.Token()))(t)
		imp2 := must(e.StartImport(ctx, e.owner, imp1.ID, JiraStartInput{}))(t)
		runImportToEnd(t, e)
		imp2 = must(e.ImportRunView(ctx, e.owner, imp2.ID))(t)
		if imp2.State != ImportStateDone {
			t.Fatalf("second run failed: state=%s stop=%s", imp2.State, imp2.StopReason)
		}

		// Local edit on #1 stayed unchanged; #2 stays trashed; #3 stays gone (no copies!).
		var title1 string
		e.ok(e.DB.Q().Get(ctx, &title1, `SELECT title FROM issues WHERE id = ?`, id1))
		if title1 != "Local edit kept" {
			t.Fatalf("expected #1 untouched, got %q", title1)
		}
		if e.count(`SELECT COUNT(*) FROM issues WHERE project_id = ? AND number IN (2, 3) AND deleted_at IS NULL`, projID) != 0 {
			t.Fatal("deleted issues #2 and #3 must not come back on second run")
		}

		// Native #4 kept its title; Jira RUN2-4 got a free number (#5 or #7).
		var nativeTitle string
		e.ok(e.DB.Q().Get(ctx, &nativeTitle, `SELECT title FROM issues WHERE id = ?`, native.ID))
		if nativeTitle != "Native Kura 4" {
			t.Fatalf("expected native #4 untouched, got %q", nativeTitle)
		}
		var newNum4 int64
		e.ok(e.DB.Q().Get(ctx, &newNum4, `SELECT i.number FROM import_records r JOIN issues i ON i.id = r.local_id WHERE r.project_id = ? AND r.kind = 'issue' AND r.external_id = '4'`, projID))
		if newNum4 == 4 {
			t.Fatal("expected colliding RUN2-4 to get a different free number")
		}
		var desc6 string
		e.ok(e.DB.Q().Get(ctx, &desc6, `SELECT description FROM issues WHERE project_id = ? AND number = 6`, projID))
		if !strings.Contains(desc6, issueKey("RUN2", newNum4)) {
			t.Fatalf("expected RUN2-6 description rewritten to new key for RUN2-4 (%s), got %q", issueKey("RUN2", newNum4), desc6)
		}

		rep := must(e.ImportReportView(ctx, e.owner, imp2.ID))(t)
		if !rep.SecondRun || rep.NoteCounts["issue_renumbered"] != 1 || rep.NoteCounts["issue_deleted_here"] != 2 || rep.NoteCounts["issue_changed_since"] != 1 {
			t.Fatalf("unexpected second-run report/notes: second=%v notes=%+v", rep.SecondRun, rep.NoteCounts)
		}
	})
}

func TestJiraImportPermissionsAndCreditingRules(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		e.sql(`UPDATE users SET email = 'alice@example.com', email_verified_at = 100 WHERE id = ?`, alice.UserID)
		mem := e.join("Mia", "member")
		e.sql(`UPDATE users SET email = 'mia@example.com', email_verified_at = 100 WHERE id = ?`, mem.UserID)
		viewer := e.join("Victor", "viewer")
		outsideJob := Actor{UserID: e.owner.UserID, KeyID: "k-job", Scopes: []string{ScopeRead, ScopeWrite}, JobID: "j1", JobOutside: true}

		fake := jiraRunFixture(jira.KindCloud, "CRED", "Credit Test")
		fake.SetBaseURL("https://credit.example.com")
		e.jiraHTTP = fake.Client()
		taskType := jira.IssueType{ID: "2", Name: "Task"}
		stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("CRED", []jira.IssueType{taskType})
		fake.SetStatuses("CRED", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		uAlice := &jira.User{AccountID: "u-alice", DisplayName: "Alice Jira", EmailAddress: strPtr("alice@example.com")}
		uMia := &jira.User{AccountID: "u-mia", DisplayName: "Mia Jira", EmailAddress: strPtr("mia@example.com")}
		fake.AddIssue("CRED", jiratest.FakeIssue{
			ID: "1", Key: "CRED-1",
			Fields: map[string]any{
				"summary": "Owned by Alice", "issuetype": taskType, "status": stTodo,
				"reporter": uAlice, "assignee": uAlice, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z",
			},
			Comments: []jira.Comment{{ID: "c1", Author: uAlice, Body: mustJSONRaw(adfDoc(adfPara("Alice comment"))), Created: "2026-01-01T01:00:00Z"}},
			Worklogs: []jira.Worklog{{ID: "w1", Author: uMia, TimeSpentSeconds: 1800, Started: "2026-01-01T02:00:00Z", Created: "2026-01-01T02:00:00Z"}},
		})

		// 1. Browser owner creates dry run matching Alice, then starts it with owner's API key:
		// nobody besides owner can be credited or added to project, and outside=false is refused.
		connOwner := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		dryOwner := must(e.StartImportCheck(ctx, e.owner, connOwner.ID, ImportCheckInput{SourceKey: "CRED"}))(t)
		runImportToEnd(t, e)

		ownerKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		e.refused(skip(e.StartImport(ctx, ownerKey, dryOwner.ID, JiraStartInput{Outside: boolPtr(false)})), "session_required")
		e.refused(skip(e.StartImport(ctx, mem, dryOwner.ID, JiraStartInput{})), "not_found")
		e.refused(skip(e.StartImport(ctx, viewer, dryOwner.ID, JiraStartInput{})), "forbidden")
		e.refused(skip(e.StartImport(ctx, outsideJob, dryOwner.ID, JiraStartInput{})), "outside_scope")

		impKey := must(e.StartImport(ctx, ownerKey, dryOwner.ID, JiraStartInput{JiraMappingInput: JiraMappingInput{TargetKey: ptr("CREDKEY")}}))(t)
		runImportToEnd(t, e)
		impKey = must(e.ImportRunView(ctx, e.owner, impKey.ID))(t)
		if impKey.State != ImportStateDone || impKey.ProjectID == nil {
			t.Fatalf("API key import failed: state=%s stop=%s", impKey.State, impKey.StopReason)
		}
		var repID *string
		var impName *string
		e.ok(e.DB.Q().Get(ctx, &repID, `SELECT reporter_id FROM issues WHERE project_id = ? AND number = 1`, *impKey.ProjectID))
		e.ok(e.DB.Q().Get(ctx, &impName, `SELECT imported_name FROM issues WHERE project_id = ? AND number = 1`, *impKey.ProjectID))
		if repID != nil || deref(impName) != "Alice Jira" {
			t.Fatalf("API key must not credit Alice: reporter_id=%v imported_name=%v", repID, impName)
		}
		var vouched bool
		e.ok(e.DB.Q().Get(ctx, &vouched, `SELECT vouched FROM spaces WHERE project_id = ?`, *impKey.ProjectID))
		if vouched {
			t.Fatal("API key import must not mark space vouched")
		}
		repKey := must(e.ImportReportView(ctx, e.owner, impKey.ID))(t)
		if !repKey.Withheld {
			t.Fatal("expected withheld=true in API key import report")
		}

		// 2. Non-manager workspace member (Mia) in browser credits ONLY herself, never Alice.
		connMia := must(e.ConnectImport(ctx, mem, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		dryMia := must(e.StartImportCheck(ctx, mem, connMia.ID, ImportCheckInput{SourceKey: "CRED"}))(t)
		runImportToEnd(t, e)
		e.refused(skip(e.StartImport(ctx, mem, dryMia.ID, JiraStartInput{Outside: boolPtr(false)})), "forbidden")

		impMia := must(e.StartImport(ctx, mem, dryMia.ID, JiraStartInput{JiraMappingInput: JiraMappingInput{TargetKey: ptr("CREDMIA")}}))(t)
		runImportToEnd(t, e)
		impMia = must(e.ImportRunView(ctx, mem, impMia.ID))(t)
		if impMia.State != ImportStateDone || impMia.ProjectID == nil {
			t.Fatalf("Mia import failed: state=%s stop=%s", impMia.State, impMia.StopReason)
		}
		// Alice's issue & comment stay uncredited; Mia's own worklog IS credited to Mia!
		e.ok(e.DB.Q().Get(ctx, &repID, `SELECT reporter_id FROM issues WHERE project_id = ? AND number = 1`, *impMia.ProjectID))
		if repID != nil {
			t.Fatalf("non-manager Mia must not credit Alice, got %v", *repID)
		}
		var wlUser *string
		e.ok(e.DB.Q().Get(ctx, &wlUser, `SELECT t.user_id FROM time_entries t JOIN issues i ON i.id = t.issue_id WHERE i.project_id = ?`, *impMia.ProjectID))
		if deref(wlUser) != mem.UserID {
			t.Fatalf("expected Mia credited for her own worklog, got %v", wlUser)
		}
		if e.count(`SELECT COUNT(*) FROM project_members WHERE project_id = ? AND user_id = ?`, *impMia.ProjectID, alice.UserID) != 0 {
			t.Fatal("non-manager must not add Alice to project")
		}

		// DeleteImport removes run and notes while keeping import_records.
		e.ok(e.DeleteImport(ctx, mem, impMia.ID))
		if e.count(`SELECT COUNT(*) FROM import_records WHERE project_id = ?`, *impMia.ProjectID) == 0 {
			t.Fatal("expected import_records kept after DeleteImport")
		}
		e.refused(skip(e.ImportRunView(ctx, mem, impMia.ID)), "not_found")
		_ = store.NewID
	})
}

func TestJiraImportServiceProjectAndOutsideFalse(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := newCloudFake()
		fake.AddProject(jira.Project{ID: "p-SVC", Key: "SVC", Name: "Service Desk", ProjectTypeKey: "service_desk"})
		e.jiraHTTP = fake.Client()
		taskType := jira.IssueType{ID: "2", Name: "Task"}
		stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("SVC", []jira.IssueType{taskType})
		fake.SetStatuses("SVC", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		fake.AddIssue("SVC", jiratest.FakeIssue{
			ID: "1", Key: "SVC-1",
			Fields: map[string]any{"summary": "Customer ticket", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		dry := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "SVC"}))(t)
		runImportToEnd(t, e)
		// Browser manager sets outside=false, but service_desk projects must still import issues as outside=true.
		imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{Outside: boolPtr(false)}))(t)
		runImportToEnd(t, e)
		imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
		var outside bool
		e.ok(e.DB.Q().Get(ctx, &outside, `SELECT outside FROM issues WHERE project_id = ? AND number = 1`, *imp.ProjectID))
		if !outside {
			t.Fatal("service_desk project issues must stay outside=true even when manager passes outside=false")
		}
	})
}

func TestJiraImportKeyRewriteUnit(t *testing.T) {
	keys := map[int64]string{12: "NEW-12", 42: "NEW-99"}
	resolve := func(n int64) (string, bool) {
		k, ok := keys[n]
		return k, ok
	}
	in := "Plain OPS_CORE-12 and OPS\\_CORE-12 and OPS_CORE-42, link [OPS\\_CORE-12](https://acme.example.com/browse/OPS_CORE-12), " +
		"auto [https://acme.example.com/browse/OPS\\_CORE-12](https://acme.example.com/browse/OPS_CORE-12), " +
		"custom [Spec](https://acme.example.com/browse/OPS_CORE-42), bare https://acme.example.com/browse/OPS_CORE-12., " +
		"other https://other.example.com/browse/OPS_CORE-12, word FOOOPS_CORE-12, tag OPS_CORE-12-rc, missing OPS_CORE-7."
	got := rewriteJiraBrowseAndKeys(in, "https://acme.example.com", "OPS_CORE", resolve)
	want := "Plain NEW-12 and NEW-12 and NEW-99, link NEW-12, " +
		"auto NEW-12, " +
		"custom Spec (NEW-99), bare NEW-12., " +
		"other https://other.example.com/browse/OPS_CORE-12, word FOOOPS_CORE-12, tag OPS_CORE-12-rc, missing OPS_CORE-7."
	if got != want {
		t.Fatalf("rewriteJiraBrowseAndKeys:\n got: %s\nwant: %s", got, want)
	}
}

func TestJiraImportNoRankFallbackAndSiteIsolation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		taskType := jira.IssueType{ID: "2", Name: "Task"}
		stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}

		// Site A imports ALPHA (with #10 before #2 and a cross-project link to BETA-1).
		fakeA := newCloudFake()
		fakeA.SetBaseURL("https://site-a.example.com")
		fakeA.AddProject(jira.Project{ID: "pa", Key: "ALPHA", Name: "Alpha"})
		fakeA.SetIssueTypes("ALPHA", []jira.IssueType{taskType})
		fakeA.SetStatuses("ALPHA", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		fakeA.AddIssue("ALPHA", jiratest.FakeIssue{
			ID: "a10", Key: "ALPHA-10",
			Fields: map[string]any{"summary": "Ten", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
		})
		fakeA.AddIssue("ALPHA", jiratest.FakeIssue{
			ID: "a2", Key: "ALPHA-2",
			Fields: map[string]any{
				"summary": "Two", "issuetype": taskType, "status": stTodo, "created": "2026-01-02T00:00:00Z", "updated": "2026-01-02T00:00:00Z",
				"issuelinks": []jira.IssueLink{{ID: "cx1", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, OutwardIssue: &jira.LinkedIssue{Key: "BETA-1"}}},
			},
		})
		e.jiraHTTP = fakeA.Client()
		connA := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fakeA.BaseURL(), Account: fakeA.Email(), Token: fakeA.Token(),
		}))(t)
		dryA := must(e.StartImportCheck(ctx, e.owner, connA.ID, ImportCheckInput{SourceKey: "ALPHA"}))(t)
		runImportToEnd(t, e)
		impA := must(e.StartImport(ctx, e.owner, dryA.ID, JiraStartInput{}))(t)
		runImportToEnd(t, e)
		impA = must(e.ImportRunView(ctx, e.owner, impA.ID))(t)

		// Without Jira rank values, backlog order follows issue number: #2 before #10.
		var nums []int64
		e.ok(e.DB.Q().Select(ctx, &nums, `SELECT number FROM issues WHERE project_id = ? ORDER BY rank, id`, *impA.ProjectID))
		if !slices.Equal(nums, []int64{2, 10}) {
			t.Fatalf("expected issue-number order [2 10] without rank, got %v", nums)
		}

		// Site B (different host) imports BETA-1: must NOT resolve site A's waiting cross-project link!
		fakeB := newCloudFake()
		fakeB.SetBaseURL("https://site-b.example.com")
		fakeB.AddProject(jira.Project{ID: "pb", Key: "BETA", Name: "Beta"})
		fakeB.SetIssueTypes("BETA", []jira.IssueType{taskType})
		fakeB.SetStatuses("BETA", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		fakeB.AddIssue("BETA", jiratest.FakeIssue{
			ID: "b1", Key: "BETA-1",
			Fields: map[string]any{"summary": "Beta one", "issuetype": taskType, "status": stTodo, "created": "2026-01-03T00:00:00Z", "updated": "2026-01-03T00:00:00Z"},
		})
		e.jiraHTTP = fakeB.Client()
		connB := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fakeB.BaseURL(), Account: fakeB.Email(), Token: fakeB.Token(),
		}))(t)
		dryB := must(e.StartImportCheck(ctx, e.owner, connB.ID, ImportCheckInput{SourceKey: "BETA"}))(t)
		runImportToEnd(t, e)
		impB := must(e.StartImport(ctx, e.owner, dryB.ID, JiraStartInput{}))(t)
		runImportToEnd(t, e)
		impB = must(e.ImportRunView(ctx, e.owner, impB.ID))(t)

		if e.count(`SELECT COUNT(*) FROM issue_links l JOIN issues a ON a.id = l.source_id JOIN issues b ON b.id = l.target_id WHERE a.project_id = ? AND b.project_id = ?`, *impA.ProjectID, *impB.ProjectID) != 0 {
			t.Fatal("different Jira sites must not resolve cross-project links into each other")
		}
		if e.count(`SELECT COUNT(*) FROM import_records WHERE project_id = ? AND kind = 'link' AND state = 'waiting'`, *impA.ProjectID) != 1 {
			t.Fatal("expected site A cross-project link to remain waiting")
		}
	})
}

func mustJSONRaw(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

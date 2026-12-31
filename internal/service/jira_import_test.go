package service

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/jira/jiratest"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func adfDoc(nodes ...map[string]any) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"type": "doc", "version": 1, "content": nodes})
	return raw
}

func adfPara(text string) map[string]any {
	return map[string]any{
		"type":    "paragraph",
		"content": []map[string]any{{"type": "text", "text": text}},
	}
}

func adfMedia(id, name string) map[string]any {
	return map[string]any{
		"type": "mediaSingle",
		"content": []map[string]any{{
			"type": "media",
			"attrs": map[string]any{
				"id":   id,
				"alt":  name,
				"type": "file",
			},
		}},
	}
}

// nonImportTables lists every table that a Jira dry run must leave untouched.
var nonImportTables = []string{
	"projects", "project_keys", "project_members", "spaces", "pages", "page_revisions",
	"statuses", "issue_types", "status_transitions", "custom_fields", "custom_field_values",
	"sprints", "releases", "issue_releases", "labels", "issue_labels",
	"issues", "issue_keys", "issue_links", "issue_urls", "comments", "time_entries",
	"files", "events", "notifications", "watchers", "import_records",
	"users", "workspace_members", "jobs", "webhook_deliveries", "audit_log",
}

func (e *env) tableCounts() map[string]int64 {
	e.t.Helper()
	out := make(map[string]int64, len(nonImportTables))
	for _, tbl := range nonImportTables {
		out[tbl] = int64(e.count("SELECT COUNT(*) FROM " + tbl))
	}
	return out
}

func (e *env) assertTableCountsEqual(before, after map[string]int64) {
	e.t.Helper()
	for _, tbl := range nonImportTables {
		if before[tbl] != after[tbl] {
			e.t.Errorf("table %s row count changed during dry run: before=%d after=%d", tbl, before[tbl], after[tbl])
		}
	}
}

func newCloudFake() *jiratest.Fake {
	f := jiratest.New(jira.KindCloud)
	f.SetBaseURL("https://acme.example.com")
	f.SetAuth("bot@example.com", "cloud-secret-tok-123")
	return f
}

func newServerFake() *jiratest.Fake {
	f := jiratest.New(jira.KindServer)
	f.SetBaseURL("https://jira.example.com")
	f.SetAuth("", "server-secret-pat-456")
	return f
}

func TestJiraConnectAndListProjects(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		var logBuf bytes.Buffer
		e.Log = slog.New(slog.NewTextHandler(&logBuf, nil))

		fake := newCloudFake()
		fake.AddProject(jira.Project{ID: "1", Key: "ENG", Name: "Engineering"})
		fake.AddProject(jira.Project{ID: "2", Key: "OPS_TEAM", Name: "Ops Team"})
		fake.AddProject(jira.Project{ID: "3", Key: "NOVA", Name: "Existing"})
		fake.AddProject(jira.Project{ID: "4", Key: "OLD", Name: "Historical"})
		e.jiraHTTP = fake.Client()

		// Claim historical key OLD by creating and renaming a project.
		oldProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Old"), Key: ptr("OLD")}))(t)
		must(e.UpdateProject(ctx, e.owner, oldProj.ID, ProjectInput{Key: ptr("REN")}))(t)

		// Blocked private host is refused naming KURA_IMPORT_PRIVATE_HOSTS.
		_, err := e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: "http://10.0.0.5:8080", Account: "bot@example.com", Token: "tok",
		})
		e.refused(err, "invalid")
		if !strings.Contains(err.Error(), "KURA_IMPORT_PRIVATE_HOSTS") {
			t.Fatalf("expected KURA_IMPORT_PRIVATE_HOSTS in refusal, got %v", err)
		}

		// Bad credentials return 422 invalid (never 401) and never leak the token.
		badTok := "wrong-secret-tok-999"
		_, err = e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: "bot@example.com", Token: badTok,
		})
		status, code, msg := StatusOf(err)
		if status != http.StatusUnprocessableEntity || code != "invalid" {
			t.Fatalf("bad creds got (%d, %q, %q), want (422, invalid)", status, code, msg)
		}
		if strings.Contains(msg, badTok) {
			t.Fatalf("bad creds error leaked token: %q", msg)
		}

		// Redirect is refused.
		fake.QueueFault(jiratest.Fault{Status: http.StatusFound, Location: "https://other.example.com"})
		_, err = e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: "bot@example.com", Token: fake.Token(),
		})
		e.refused(err, "invalid")

		// Invalid kind/account rules.
		e.refused(skip(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: "jira_cloud", Address: fake.BaseURL(), Token: fake.Token(),
		})), "invalid")
		e.refused(skip(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: "jira_server", Address: fake.BaseURL(), Account: "bot@example.com", Token: fake.Token(),
		})), "invalid")

		// Viewer, limited member, outsider, read-only key, and outside job are refused.
		viewer := e.join("Victor", "viewer")
		limited := e.join("Lina", "member", e.p.ID)
		outsider := e.person("Otto")
		readKey := e.key(e.owner, "", []string{ScopeRead})
		outsideJob := Actor{UserID: e.owner.UserID, KeyID: "k-job", Scopes: []string{ScopeRead, ScopeWrite}, JobID: "j1", JobOutside: true}
		connIn := ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}
		e.refused(skip(e.ConnectImport(ctx, viewer, e.ws.ID, connIn)), "forbidden")
		e.refused(skip(e.ConnectImport(ctx, limited, e.ws.ID, connIn)), "forbidden")
		e.refused(skip(e.ConnectImport(ctx, outsider, e.ws.ID, connIn)), "not_found")
		e.refused(skip(e.ConnectImport(ctx, readKey, e.ws.ID, connIn)), "forbidden")
		e.refused(skip(e.ConnectImport(ctx, outsideJob, e.ws.ID, connIn)), "outside_scope")

		// Valid connect succeeds and never exposes the token.
		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, connIn))(t)
		rawConn, _ := json.Marshal(conn)
		if strings.Contains(string(rawConn), fake.Token()) {
			t.Fatalf("connection JSON leaked token")
		}
		if !conn.HasToken || conn.Kind != ImportSourceJiraCloud {
			t.Fatalf("unexpected connection: %+v", conn)
		}

		// Another member cannot access owner's connection.
		mem := e.join("Mia", "member")
		e.refused(skip(e.ImportSourceProjects(ctx, mem, conn.ID)), "not_found")

		// Project list reports key validity and proposals (including historical key OLD).
		projects := must(e.ImportSourceProjects(ctx, e.owner, conn.ID))(t)
		if len(projects) != 4 {
			t.Fatalf("got %d projects, want 4", len(projects))
		}
		byKey := map[string]ImportSourceProject{}
		for _, p := range projects {
			byKey[p.Key] = p
		}
		if !byKey["ENG"].KeyValid || byKey["ENG"].SuggestedKey != "ENG" {
			t.Fatalf("ENG should be valid: %+v", byKey["ENG"])
		}
		if byKey["OPS_TEAM"].KeyValid || byKey["OPS_TEAM"].KeyIssue != jira.KeyIssueInvalid || byKey["OPS_TEAM"].SuggestedKey != "OPSTEAM" {
			t.Fatalf("OPS_TEAM proposal wrong: %+v", byKey["OPS_TEAM"])
		}
		if byKey["NOVA"].KeyValid || byKey["NOVA"].KeyIssue != jira.KeyIssueTaken || byKey["NOVA"].SuggestedKey != "NOVA2" {
			t.Fatalf("NOVA proposal wrong: %+v", byKey["NOVA"])
		}
		if byKey["OLD"].KeyValid || byKey["OLD"].KeyIssue != jira.KeyIssueTaken || byKey["OLD"].SuggestedKey != "OLD2" {
			t.Fatalf("OLD (historical key) proposal wrong: %+v", byKey["OLD"])
		}

		// Ensure token never appeared in logs or audit_log.
		if strings.Contains(logBuf.String(), fake.Token()) {
			t.Fatalf("log output leaked token: %s", logBuf.String())
		}
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE details LIKE ?`, "%"+fake.Token()+"%"); n != 0 {
			t.Fatalf("audit_log leaked token in %d row(s)", n)
		}
	})
}

func TestJiraDryRunCloudMappingRestrictedAndZeroSideEffects(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.MaxUploadBytes = 1000
		var free uint64 = 500 // Smaller than total kept attachment bytes -> triggers no_space.
		e.diskSpace = func() (uint64, uint64, bool, error) { return free, 10_000, true, nil }

		// Prepare workspace users (verified, unverified, disabled, member) and an existing label.
		verified := e.join("Verified User", "member")
		e.sql(`UPDATE users SET email = 'ver@example.com', email_verified_at = 100 WHERE id = ?`, verified.UserID)
		unverified := e.join("Unverified User", "member")
		e.sql(`UPDATE users SET email = 'unv@example.com', email_verified_at = NULL WHERE id = ?`, unverified.UserID)
		disabled := e.join("Disabled User", "member")
		e.sql(`UPDATE users SET email = 'dis@example.com', email_verified_at = 100, disabled_at = 200 WHERE id = ?`, disabled.UserID)
		must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("backend"), Color: ptr("blue")}))(t)

		fake := newCloudFake()
		e.jiraHTTP = fake.Client()
		fake.AddProject(jira.Project{
			ID: "100", Key: "APP", Name: "Application", Description: "Main app",
			Lead: &jira.User{AccountID: "lead-1", DisplayName: "Proj Lead", EmailAddress: strPtr("lead@example.com")},
		})
		fake.AddField(jira.Field{ID: "cf_sprint", Name: "Sprint", Custom: true, Schema: jira.FieldSchema{Custom: jira.CustomSchemaSprint}})
		fake.AddField(jira.Field{ID: "cf_rank", Name: "Rank", Custom: true, Schema: jira.FieldSchema{Custom: jira.CustomSchemaRank}})
		fake.AddField(jira.Field{ID: "cf_pts", Name: "Story Points", Custom: true, Schema: jira.FieldSchema{Type: "number", Custom: jira.CustomSchemaFloat}})
		fake.AddField(jira.Field{ID: "cf_start", Name: "Start date", Custom: true, Schema: jira.FieldSchema{Type: "date", Custom: jira.CustomSchemaDatePicker}})
		fake.AddField(jira.Field{ID: "cf_text", Name: "Summary Note", Custom: true, Schema: jira.FieldSchema{Type: "string", Custom: jira.CustomSchemaText}})
		fake.AddField(jira.Field{ID: "cf_area", Name: "Long Detail", Custom: true, Schema: jira.FieldSchema{Type: "string", Custom: jira.CustomSchemaTextArea}})
		fake.AddField(jira.Field{ID: "cf_url", Name: "Spec URL", Custom: true, Schema: jira.FieldSchema{Type: "string", Custom: jira.CustomSchemaURL}})
		fake.AddField(jira.Field{ID: "cf_sel", Name: "Env", Custom: true, Schema: jira.FieldSchema{Type: "option", Custom: jira.CustomSchemaSelect}})
		fake.AddField(jira.Field{ID: "cf_multi", Name: "Platforms", Custom: true, Schema: jira.FieldSchema{Type: "array", Items: "option", Custom: jira.CustomSchemaMultiSelect}})
		fake.AddField(jira.Field{ID: "cf_user", Name: "Reviewer", Custom: true, Schema: jira.FieldSchema{Type: "user", Custom: jira.CustomSchemaUserPicker}})
		fake.AddField(jira.Field{ID: "cf_dt", Name: "Deploy At", Custom: true, Schema: jira.FieldSchema{Type: "datetime", Custom: jira.CustomSchemaDateTime}})
		fake.AddField(jira.Field{ID: "cf_casc", Name: "Region", Custom: true, Schema: jira.FieldSchema{Type: "option-with-child", Custom: jira.CustomSchemaCascadingSelect}})
		fake.AddField(jira.Field{ID: "cf_grp", Name: "Owning Group", Custom: true, Schema: jira.FieldSchema{Type: "group", Custom: "com.atlassian.jira.plugin.system.customfieldtypes:grouppicker"}})
		fake.AddField(jira.Field{ID: "cf_unused", Name: "Unused Field", Custom: true, Schema: jira.FieldSchema{Type: "string", Custom: jira.CustomSchemaText}})

		epicType := jira.IssueType{ID: "1", Name: "Epic", HierarchyLevel: 1}
		taskType := jira.IssueType{ID: "2", Name: "Task", HierarchyLevel: 0}
		subType := jira.IssueType{ID: "3", Name: "Sub-task", Subtask: true, HierarchyLevel: -1}
		fake.SetIssueTypes("APP", []jira.IssueType{epicType, taskType, subType})

		stBacklog := jira.Status{ID: "s1", Name: "Backlog", StatusCategory: jira.StatusCategory{Key: "new"}}
		stTodo := jira.Status{ID: "s2", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
		stProg := jira.Status{ID: "s3", Name: "Working", StatusCategory: jira.StatusCategory{Key: "indeterminate"}}
		stDone := jira.Status{ID: "s4", Name: "Closed", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetStatuses("APP", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stBacklog, stTodo, stProg, stDone}}})

		fake.SetPriorities([]jira.Priority{
			{ID: "p1", Name: "Highest"}, {ID: "p2", Name: "Blocker"}, {ID: "p3", Name: "High"},
			{ID: "p4", Name: "Major"}, {ID: "p5", Name: "Medium"}, {ID: "p6", Name: "Low"},
			{ID: "p7", Name: "Trivial"}, {ID: "p8", Name: "Oddball"},
		})
		fake.SetComponents("APP", []jira.Component{{ID: "c1", Name: "API", Description: "REST API", Lead: &jira.User{AccountID: "l1", DisplayName: "Comp Lead"}}})
		fake.SetVersions("APP", []jira.Version{
			{ID: "v1", Name: "1.0", Description: "GA", ReleaseDate: "2026-06-01"},
			{ID: "v2", Name: "0.9", Released: true},
			{ID: "v3", Name: "0.1", Archived: true},
		})

		sClosed := jira.Sprint{ID: 10, Name: "S1", State: "closed", StartDate: "2026-01-01T00:00:00Z", EndDate: "2026-01-14T00:00:00Z"}
		sActiveOld := jira.Sprint{ID: 11, Name: "S2", State: "active", ActivatedDate: "2026-02-01T09:00:00Z"}
		sActiveNew := jira.Sprint{ID: 12, Name: "S3", State: "active", ActivatedDate: "2026-02-15T09:00:00Z"}
		sFuture := jira.Sprint{ID: 13, Name: "S4", State: "future"}

		// APP-1: Epic
		fake.AddIssue("APP", jiratest.FakeIssue{
			ID: "1001", Key: "APP-1",
			Fields: map[string]any{
				"summary":     "Root epic",
				"issuetype":   epicType,
				"status":      stDone,
				"priority":    jira.Priority{ID: "p1", Name: "Highest"},
				"description": adfDoc(adfPara("Epic text"), map[string]any{"type": "mysteryWidget", "content": []map[string]any{adfPara("kept")}}),
				"resolution":  jira.Resolution{ID: "r1", Name: "Fixed"}, "resolutiondate": "2026-03-01T10:00:00.000+0000",
				"components": []jira.Component{{ID: "c1", Name: "API"}},
				"labels":     []string{"backend", "new-label"},
				"watches":    map[string]any{"watchCount": 3},
				"votes":      map[string]any{"votes": 5},
				"cf_rank":    "0|i00001:",
				"cf_sprint":  []jira.Sprint{sClosed, sActiveOld, sActiveNew, sFuture},
			},
		})
		// APP-2: Child epic (epic above epic -> relates link) + custom fields + comments + files + worklogs + links.
		internalFalse := false
		fake.AddIssue("APP", jiratest.FakeIssue{
			ID: "1002", Key: "APP-2",
			Fields: map[string]any{
				"summary":        strings.Repeat("T", 320),
				"issuetype":      epicType,
				"status":         stProg,
				"priority":       jira.Priority{ID: "p2", Name: "Blocker"},
				"parent":         map[string]any{"key": "APP-1"},
				"description":    adfDoc(adfPara("See shared file"), adfMedia("att-shared", "shared.png")),
				"resolution":     jira.Resolution{ID: "r2", Name: "Pending"},
				"resolutiondate": "2026-03-02T10:00:00.000+0000", // Not done -> dropped!
				"timetracking":   map[string]any{"originalEstimateSeconds": 7200, "remainingEstimateSeconds": 3600},
				"reporter":       jira.User{AccountID: "u-ver", DisplayName: "Ver", EmailAddress: strPtr("ver@example.com")},
				"assignee":       jira.User{AccountID: "u-unv", DisplayName: "Unv", EmailAddress: strPtr("unv@example.com")},
				"cf_pts":         5,
				"cf_start":       "2026-02-01",
				"cf_text":        "short",
				"cf_area":        adfDoc(adfPara(strings.Repeat("L", jira.MaxFieldTextBytes+10))),
				"cf_url":         "https://example.com/spec",
				"cf_sel":         map[string]any{"value": "prod"},
				"cf_multi":       []map[string]any{{"value": "linux"}, {"value": "mac"}},
				"cf_user":        jira.User{AccountID: "u-dis", DisplayName: "Dis", EmailAddress: strPtr("dis@example.com")},
				"cf_dt":          "2026-03-01T12:00:00Z",
				"cf_casc":        map[string]any{"value": "EU", "child": map[string]any{"value": "West"}},
				"cf_grp":         map[string]any{"name": "platform"},
				"issuelinks": []jira.IssueLink{
					{ID: "lnk-1", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, OutwardIssue: &jira.LinkedIssue{Key: "APP-3"}},
					{ID: "lnk-2", Type: jira.IssueLinkType{Name: "Cloners", Outward: "clones", Inward: "is cloned by"}, OutwardIssue: &jira.LinkedIssue{Key: "OTHER-9"}},
				},
			},
			Comments: []jira.Comment{
				{ID: "cm-1", Author: &jira.User{AccountID: "u-ver", DisplayName: "Ver", EmailAddress: strPtr("ver@example.com")}, Body: adfDoc(adfPara("public"))},
				{ID: "cm-2", JSDPublic: &internalFalse, Author: &jira.User{AccountID: "u-null", DisplayName: "NoMail"}, Body: adfDoc(adfPara("internal"))},
				{ID: "cm-3", Visibility: &jira.Visibility{Type: "role", Value: "Admins"}, Author: &jira.User{AccountID: "u-secret", DisplayName: "Secret Author"}, Body: adfDoc(adfMedia("att-secret-only", "secret-only-file.pdf"))},
			},
			Worklogs: []jira.Worklog{
				{ID: "wl-1", Author: &jira.User{AccountID: "u-out", DisplayName: "Outsider", EmailAddress: strPtr("out@example.com")}, TimeSpentSeconds: 3600},
				{ID: "wl-2", TimeSpentSeconds: jira.MaxWorklogSeconds + 10},
				{ID: "wl-3", Visibility: &jira.Visibility{Type: "group", Value: "hr"}, TimeSpentSeconds: 1800},
			},
			RemoteLinks: []jira.RemoteLink{
				{ID: 1, Object: jira.RemoteObject{URL: "https://example.com/ok", Title: "Docs"}},
				{ID: 2, Object: jira.RemoteObject{URL: "javascript:alert(1)", Title: "Bad"}},
			},
			Attachments: []jiratest.FakeAttachment{
				{Meta: jira.Attachment{ID: "att-shared", Filename: "shared.png", Size: 400}, Data: []byte("img")},
				{Meta: jira.Attachment{ID: "att-big", Filename: "huge.bin", Size: 2048}, Data: []byte("big")},
				{Meta: jira.Attachment{ID: "att-secret-only", Filename: "secret-only-file.pdf", Size: 300}, Data: []byte("sec")},
			},
		})
		// APP-3: Restricted issue (title/comments/files MUST never appear anywhere!).
		const secretTitle = "TOP_SECRET_CANARY_TITLE_DO_NOT_LEAK"
		fake.AddIssue("APP", jiratest.FakeIssue{
			ID: "1003", Key: "APP-3",
			Fields: map[string]any{
				"summary":     secretTitle,
				"security":    map[string]any{"id": "sec-1", "name": "Board Only"},
				"issuetype":   taskType,
				"status":      stTodo,
				"description": adfDoc(adfPara("TOP_SECRET_DESC")),
				"issuelinks": []jira.IssueLink{
					// Mirror of lnk-1 to verify deduplication.
					{ID: "lnk-1", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, InwardIssue: &jira.LinkedIssue{Key: "APP-2"}},
				},
			},
			Comments: []jira.Comment{{ID: "cm-sec", Body: adfDoc(adfPara("TOP_SECRET_COMMENT"))}},
		})
		// APP-4: Subtask whose parent is restricted APP-3 -> promoted to standard!
		fake.AddIssue("APP", jiratest.FakeIssue{
			ID: "1004", Key: "APP-4",
			Fields: map[string]any{
				"summary":   "Orphan subtask",
				"issuetype": subType,
				"status":    stBacklog,
				"parent":    map[string]any{"key": "APP-3"},
			},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		run := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "APP"}))(t)

		// Snapshot ALL non-import tables right before running the dry run.
		before := e.tableCounts()
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected dry run turn to execute")
		}
		after := e.tableCounts()
		e.assertTableCountsEqual(before, after)

		got := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if got.State != ImportStateDone || got.DryRun == nil {
			t.Fatalf("expected finished dry run, got state=%s stop=%s dry_run=%v", got.State, got.StopReason, got.DryRun)
		}
		dr := got.DryRun

		// Verify counts.
		if dr.Counts.Issues != 4 || dr.Counts.RestrictedIssues != 1 || dr.Counts.MaxIssueNumber != 4 {
			t.Fatalf("unexpected issue counts: %+v", dr.Counts)
		}
		if dr.Counts.Comments != 2 || dr.Counts.InternalComments != 1 || dr.Counts.RestrictedComments != 1 {
			t.Fatalf("unexpected comment counts: %+v", dr.Counts)
		}
		if dr.Counts.Worklogs != 2 || dr.Counts.RestrictedWorklogs != 1 {
			t.Fatalf("unexpected worklog counts: %+v", dr.Counts)
		}
		if dr.Counts.Links != 2 || dr.Counts.CrossProjectLinks != 1 || dr.RelatesLinks["Cloners"] != 1 {
			t.Fatalf("unexpected link counts: %+v relates=%+v", dr.Counts, dr.RelatesLinks)
		}
		if dr.Counts.RemoteLinks != 1 || dr.Counts.DroppedRemoteLinks != 1 {
			t.Fatalf("unexpected remote link counts: %+v", dr.Counts)
		}
		// Only shared.png (400) and huge.bin (2048) kept; secret-only-file.pdf (300) dropped!
		if dr.Counts.Files != 2 || dr.Counts.RestrictedFiles != 1 || dr.Counts.OversizedFiles != 1 || dr.Counts.FileBytes != 2448 {
			t.Fatalf("unexpected file counts: %+v", dr.Counts)
		}
		if dr.Counts.EpicAsRelates != 1 || dr.Counts.SubtasksPromoted != 1 {
			t.Fatalf("expected epic_as_relates=1 subtasks_promoted=1, got %+v", dr.Counts)
		}
		if dr.Counts.Sprints != 4 || dr.Counts.DemotedSprints != 1 || dr.Counts.EarlierSprints != 3 {
			t.Fatalf("unexpected sprint counts: %+v", dr.Counts)
		}
		if dr.Counts.Watchers != 3 || dr.Counts.Votes != 5 || !dr.HasRank || !dr.HasResolution || !dr.HasComponents || !dr.HasOrigEst {
			t.Fatalf("unexpected flags/counts: %+v", dr)
		}
		if dr.Counts.CustomFields != 8 || dr.Counts.UnsupportedFields != 1 || dr.Counts.FieldOverflows != 1 {
			t.Fatalf("unexpected custom field counts: %+v fields=%+v", dr.Counts, dr.CustomFields)
		}
		// Unused field must NOT appear.
		for _, cf := range dr.CustomFields {
			if cf.ID == "cf_unused" {
				t.Fatalf("unused custom field should be excluded: %+v", cf)
			}
		}
		// Labels: backend reused, new-label not reused.
		if len(dr.Labels) != 2 || dr.Labels[0].Name != "backend" || !dr.Labels[0].Reused || dr.Labels[1].Name != "new-label" || dr.Labels[1].Reused {
			t.Fatalf("unexpected labels: %+v", dr.Labels)
		}
		// Priority merges: Highest + Blocker -> urgent, Major + Medium -> medium, Low + Trivial -> low.
		if len(dr.PriorityMerges) != 3 {
			t.Fatalf("expected 3 priority merges, got %+v", dr.PriorityMerges)
		}
		// Disk space refusal marks ReadyToStart=false.
		if dr.ReadyToStart {
			t.Fatal("expected ready_to_start=false when file_bytes > disk_free_bytes")
		}
		// People matching rules.
		pByKey := map[string]JiraDryRunPerson{}
		for _, p := range dr.People {
			pByKey[p.JiraKey] = p
		}
		if pByKey["u-ver"].ProposedUserID != verified.UserID || pByKey["u-ver"].MatchReason != "email_match" || pByKey["u-ver"].AddToProject {
			t.Fatalf("verified user should be proposed without add_to_project: %+v", pByKey["u-ver"])
		}
		if pByKey["u-unv"].ProposedUserID != "" || pByKey["u-unv"].MatchReason != "email_unverified" {
			t.Fatalf("unverified user must not be proposed: %+v", pByKey["u-unv"])
		}
		if pByKey["u-dis"].ProposedUserID != "" || pByKey["u-dis"].MatchReason != "disabled" {
			t.Fatalf("disabled user must not be proposed: %+v", pByKey["u-dis"])
		}
		if pByKey["u-out"].ProposedUserID != "" || pByKey["u-out"].MatchReason != "not_member" {
			t.Fatalf("non-member must not be proposed: %+v", pByKey["u-out"])
		}
		if pByKey["u-null"].ProposedUserID != "" || pByKey["u-null"].EmailState != jira.EmailStateMissing {
			t.Fatalf("null email must not be proposed: %+v", pByKey["u-null"])
		}
		if _, leaked := pByKey["u-secret"]; leaked {
			t.Fatalf("restricted comment author leaked into people list: %+v", pByKey["u-secret"])
		}

		// Restricted issue title and restricted-only file name MUST never appear anywhere.
		notes := must(e.ImportNotes(ctx, e.owner, run.ID, "", 100, ""))(t)
		rawRun, _ := json.Marshal(got)
		rawNotes, _ := json.Marshal(notes)
		combined := string(rawRun) + string(rawNotes)
		for _, canary := range []string{secretTitle, "TOP_SECRET_DESC", "TOP_SECRET_COMMENT", "secret-only-file.pdf", "Secret Author"} {
			if strings.Contains(combined, canary) {
				t.Fatalf("restricted content leaked into dry run/notes: %q", canary)
			}
		}
		// Restricted key APP-3 should appear ONLY in import_notes with reason restricted_issue.
		foundResNote := false
		for _, n := range notes {
			if n.Reason == "restricted_issue" && n.ExternalID == "APP-3" {
				foundResNote = true
			}
		}
		if !foundResNote {
			t.Fatalf("expected restricted_issue note for APP-3, got %+v", notes)
		}

		// Verify emails hidden when seesEmails is false, and wiped when token is deleted.
		hidden := importRunView(must(e.ImportRun(ctx, e.owner, run.ID))(t), false)
		for _, p := range hidden.DryRun.People {
			if p.Email != "" {
				t.Fatalf("expected email stripped when seesEmails=false, got %+v", p)
			}
		}
		e.ok(e.DeleteImportConnection(ctx, e.owner, conn.ID))
		afterDel := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		for _, p := range afterDel.DryRun.People {
			if p.Email != "" {
				t.Fatalf("expected email wiped after connection deletion, got %+v", p)
			}
		}
	})
}

func TestJiraDryRunServerAndPeoplePermissions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := e.join("Other Verified", "member")
		e.sql(`UPDATE users SET email = 'other@example.com', email_verified_at = 100 WHERE id = ?`, other.UserID)
		mem := e.join("Starter", "member")
		e.sql(`UPDATE users SET email = 'starter@example.com', email_verified_at = 100 WHERE id = ?`, mem.UserID)

		fake := newServerFake()
		e.jiraHTTP = fake.Client()
		fake.AddProject(jira.Project{ID: "200", Key: "SRV", Name: "Service Desk", ProjectTypeKey: "service_desk"})
		fake.AddField(jira.Field{ID: "cf_epic", Name: "Epic Link", Custom: true, Schema: jira.FieldSchema{Custom: jira.CustomSchemaEpicLink}})
		fake.AddField(jira.Field{ID: "cf_sprint", Name: "Sprint", Custom: true, Schema: jira.FieldSchema{Custom: jira.CustomSchemaSprint}})

		featureType := jira.IssueType{ID: "10", Name: "Feature"}
		unlinkedEpic := jira.IssueType{ID: "11", Name: "Epic"}
		taskType := jira.IssueType{ID: "12", Name: "Task"}
		fake.SetIssueTypes("", []jira.IssueType{featureType, unlinkedEpic, taskType})
		// Only open status -> dry run should auto-add "Done".
		stOpen := jira.Status{ID: "st1", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
		fake.SetStatuses("SRV", []jira.IssueTypeWithStatuses{{ID: "12", Name: "Task", Statuses: []jira.Status{stOpen}}})
		fake.AddSprint(jira.Sprint{ID: 77, Name: "Sprint 77", State: "future", StartDate: "2026-04-01T00:00:00Z", EndDate: "2026-04-14T00:00:00Z"})

		fake.AddIssue("SRV", jiratest.FakeIssue{
			ID: "2001", Key: "SRV-1",
			Fields: map[string]any{
				"summary":     "Feature parent",
				"issuetype":   featureType,
				"status":      stOpen,
				"description": "Hello {custommacro}world{custommacro}",
				"reporter":    jira.User{Key: "k-other", Name: "other", DisplayName: "Other", EmailAddress: strPtr("other@example.com")},
				"assignee":    jira.User{Key: "k-masked1", Name: "m1", DisplayName: "Masked Word", EmailAddress: strPtr("dana at example dot com")},
			},
			Comments: []jira.Comment{{
				ID: "c1", Author: &jira.User{Key: "k-masked2", Name: "m2", DisplayName: "Masked Star", EmailAddress: strPtr("s***@example.com")}, Body: json.RawMessage(`"hi"`),
			}},
		})
		fake.AddIssue("SRV", jiratest.FakeIssue{
			ID: "2002", Key: "SRV-2",
			Fields: map[string]any{
				"summary":   "Linked child",
				"issuetype": unlinkedEpic,
				"status":    stOpen,
				"cf_epic":   "SRV-1",
				"cf_sprint": []string{"com.atlassian.greenhopper.service.sprint.Sprint@1[id=77,rapidViewId=1,state=FUTURE,name=Sprint 77]"},
				"reporter":  jira.User{Key: "k-mem", Name: "mem", DisplayName: "Starter", EmailAddress: strPtr("starter@example.com")},
			},
		})

		// Started by a non-manager member: other@example.com must NOT be proposed; masked emails never guessed back.
		conn := must(e.ConnectImport(ctx, mem, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraServer, Address: fake.BaseURL(), Token: fake.Token(),
		}))(t)
		run := must(e.StartImportCheck(ctx, mem, conn.ID, ImportCheckInput{SourceKey: "SRV"}))(t)
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected server dry run turn")
		}
		got := must(e.ImportRunView(ctx, mem, run.ID))(t)
		if got.State != ImportStateDone || got.DryRun == nil {
			t.Fatalf("unexpected server dry run: state=%s stop=%s", got.State, got.StopReason)
		}
		dr := got.DryRun

		// Self-hosted epic detection: Feature (targeted by epic link) is epic; unlinked Epic is standard!
		typeLvl := map[string]string{}
		for _, ty := range dr.Types {
			typeLvl[ty.ID] = ty.Level
		}
		if typeLvl["10"] != jira.TypeLevelEpic || typeLvl["11"] != jira.TypeLevelStandard {
			t.Fatalf("unexpected server issue type levels: %+v", typeLvl)
		}
		// Auto-added Done status.
		if !slices.Equal(dr.AddedStatuses, []string{"Done"}) {
			t.Fatalf("expected Done added, got %v", dr.AddedStatuses)
		}
		// Sprint 77 fetched from Agile API.
		if len(dr.Sprints) != 1 || dr.Sprints[0].ID != 77 || dr.Sprints[0].State != jira.SprintStatePlanned {
			t.Fatalf("expected sprint 77 planned, got %+v", dr.Sprints)
		}
		// Service desk warning and no-rank warning present.
		hasWarn := func(kind string) bool {
			return slices.ContainsFunc(dr.Warnings, func(w JiraDryRunItem) bool { return w.Kind == kind })
		}
		if !hasWarn("server_no_internal_comment_mark") || !hasWarn("no_rank_field") {
			t.Fatalf("missing expected server warnings: %+v", dr.Warnings)
		}
		// People checks.
		pByKey := map[string]JiraDryRunPerson{}
		for _, p := range dr.People {
			pByKey[p.JiraKey] = p
		}
		if pByKey["k-other"].ProposedUserID != "" || pByKey["k-other"].MatchReason != "requires_browser_manager" {
			t.Fatalf("non-manager must not propose other account: %+v", pByKey["k-other"])
		}
		if pByKey["k-mem"].ProposedUserID != mem.UserID || pByKey["k-mem"].MatchReason != "own_account" {
			t.Fatalf("caller's own verified account should match: %+v", pByKey["k-mem"])
		}
		if pByKey["k-masked1"].EmailState != jira.EmailStateMasked || pByKey["k-masked1"].Email != "" || pByKey["k-masked1"].ProposedUserID != "" {
			t.Fatalf("masked email leaked or guessed: %+v", pByKey["k-masked1"])
		}
		if pByKey["k-masked2"].EmailState != jira.EmailStateMasked || pByKey["k-masked2"].Email != "" || pByKey["k-masked2"].ProposedUserID != "" {
			t.Fatalf("star-masked email leaked or guessed: %+v", pByKey["k-masked2"])
		}

		// Manager using an API key also must NOT propose other accounts.
		ownerKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		connKey := must(e.ConnectImport(ctx, ownerKey, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraServer, Address: fake.BaseURL(), Token: fake.Token(),
		}))(t)
		runKey := must(e.StartImportCheck(ctx, ownerKey, connKey.ID, ImportCheckInput{SourceKey: "SRV"}))(t)
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected api-key dry run turn")
		}
		gotKey := must(e.ImportRunView(ctx, ownerKey, runKey.ID))(t)
		for _, p := range gotKey.DryRun.People {
			if p.JiraKey == "k-other" && (p.ProposedUserID != "" || p.MatchReason != "requires_browser_manager") {
				t.Fatalf("API key manager must not propose other account: %+v", p)
			}
		}
		// API key cannot set outside=false.
		e.refused(skip(e.StartImportCheck(ctx, ownerKey, connKey.ID, ImportCheckInput{SourceKey: "SRV", Outside: boolPtr(false)})), "session_required")
		e.refused(skip(e.StartImportCheck(ctx, mem, conn.ID, ImportCheckInput{SourceKey: "SRV", Outside: boolPtr(false)})), "forbidden")
	})
}

func TestJiraDryRunMappingEditsAndValidation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		vw := e.join("Vera", "viewer")
		mem := e.join("Mark", "member")
		outsider := e.person("Outsider")
		disabled := e.join("Gone", "member")
		e.sql(`UPDATE users SET disabled_at = 100 WHERE id = ?`, disabled.UserID)

		fake := newCloudFake()
		e.jiraHTTP = fake.Client()
		fake.AddProject(jira.Project{ID: "300", Key: "NOVA", Name: "Taken Key"})
		fake.AddField(jira.Field{ID: "cf_num", Name: "Estimate Pts", Custom: true, Schema: jira.FieldSchema{Type: "number", Custom: jira.CustomSchemaFloat}})
		fake.AddField(jira.Field{ID: "cf_date", Name: "Begin", Custom: true, Schema: jira.FieldSchema{Type: "date", Custom: jira.CustomSchemaDatePicker}})
		fake.AddField(jira.Field{ID: "cf_txt", Name: "Notes", Custom: true, Schema: jira.FieldSchema{Type: "string", Custom: jira.CustomSchemaText}})
		tTask := jira.IssueType{ID: "t1", Name: "Task"}
		stOpen := jira.Status{ID: "s1", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("NOVA", []jira.IssueType{tTask})
		fake.SetStatuses("NOVA", []jira.IssueTypeWithStatuses{{ID: "t1", Name: "Task", Statuses: []jira.Status{stOpen, stDone}}})
		fake.SetPriorities([]jira.Priority{{ID: "p1", Name: "High"}, {ID: "p2", Name: "Low"}})
		fake.AddIssue("NOVA", jiratest.FakeIssue{
			ID: "3001", Key: "NOVA-1",
			Fields: map[string]any{
				"summary": "One", "issuetype": tTask, "status": stOpen,
				"reporter": jira.User{AccountID: "u-a", DisplayName: "Alice Jira"},
			},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		// Explicit taken target_key refused immediately.
		e.refused(skip(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "NOVA", TargetKey: "NOVA"})), "exists")

		run := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "NOVA"}))(t)
		for range 3 {
			if !must(e.RunNextImport(ctx))(t) {
				break
			}
		}
		initial := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if initial.DryRun.ReadyToStart || initial.DryRun.KeyIssue != jira.KeyIssueTaken {
			t.Fatalf("expected NOVA flagged taken and not ready: %+v", initial.DryRun)
		}

		// Invalid choices refused with clear reason and next step.
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{TargetKey: strPtr("bad_key")})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{TargetKey: strPtr("NOVA")})), "exists")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{Types: map[string]string{"unknown": "epic"}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{Types: map[string]string{"t1": "bogus"}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{Statuses: map[string]string{"unknown": "done"}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{Statuses: map[string]string{"s1": "bogus"}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{Priorities: map[string]string{"Unknown": "high"}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{Priorities: map[string]string{"High": "extreme"}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{PointsField: strPtr("cf_txt")})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{StartDateField: strPtr("cf_num")})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{People: map[string]JiraPersonChoice{"missing": {UserID: alice.UserID}}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{People: map[string]JiraPersonChoice{"u-a": {AddToProject: true}}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{People: map[string]JiraPersonChoice{"u-a": {UserID: outsider.UserID}}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{People: map[string]JiraPersonChoice{"u-a": {UserID: disabled.UserID}}})), "invalid")
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{People: map[string]JiraPersonChoice{"u-a": {UserID: vw.UserID, AddToProject: true}}})), "invalid")
		// Member cannot edit owner's dry run, and API-key manager cannot match another user.
		e.refused(skip(e.UpdateImportMapping(ctx, mem, run.ID, JiraMappingInput{TargetKey: strPtr("NOV2")})), "not_found")
		ownerKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		e.refused(skip(e.UpdateImportMapping(ctx, ownerKey, run.ID, JiraMappingInput{People: map[string]JiraPersonChoice{"u-a": {UserID: alice.UserID}}})), "forbidden")

		// Valid edit recomputes added statuses, priority merges, key validity, and ready_to_start.
		before := e.tableCounts()
		updated := must(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{
			TargetKey:      strPtr("nov2"),
			Types:          map[string]string{"t1": jira.TypeLevelEpic},
			Statuses:       map[string]string{"s1": jira.StatusCategoryDone},
			Priorities:     map[string]string{"High": jira.PriorityUrgent, "Low": jira.PriorityUrgent},
			PointsField:    strPtr("cf_num"),
			StartDateField: strPtr("cf_date"),
			People:         map[string]JiraPersonChoice{"u-a": {UserID: alice.UserID, AddToProject: true}},
			IncludeHistory: boolPtr(false),
		}))(t)
		e.assertTableCountsEqual(before, e.tableCounts())

		if updated.TargetKey != "NOV2" || !updated.DryRun.ReadyToStart || !updated.DryRun.KeyValid {
			t.Fatalf("expected ready NOV2 after edit, got target=%s dr=%+v", updated.TargetKey, updated.DryRun)
		}
		if !slices.Equal(updated.DryRun.AddedStatuses, []string{"Todo"}) {
			t.Fatalf("expected Todo auto-added when all statuses set to done, got %v", updated.DryRun.AddedStatuses)
		}
		if len(updated.DryRun.PriorityMerges) != 1 || updated.DryRun.PriorityMerges[0].Priority != jira.PriorityUrgent {
			t.Fatalf("expected urgent merge after edit, got %+v", updated.DryRun.PriorityMerges)
		}
		if updated.DryRun.SpecialFields.PointsFieldID != "cf_num" || updated.DryRun.SpecialFields.StartDateFieldID != "cf_date" {
			t.Fatalf("special fields not updated: %+v", updated.DryRun.SpecialFields)
		}
		if updated.Mapping.IncludeHistory || updated.DryRun.People[0].UserID != alice.UserID || !updated.DryRun.People[0].AddToProject || updated.DryRun.People[0].MatchReason != "manual" {
			t.Fatalf("unexpected person/history update: mapping=%+v people=%+v", updated.Mapping, updated.DryRun.People)
		}
	})
}

func TestJiraDryRunWaitAuthAndTokenExpiry(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		clock, advance := newImportClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
		e.clock = clock

		fake := newCloudFake()
		e.jiraHTTP = fake.Client()
		fake.AddProject(jira.Project{ID: "400", Key: "WAIT", Name: "Wait Project"})
		tTask := jira.IssueType{ID: "t1", Name: "Task"}
		stOpen := jira.Status{ID: "s1", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
		fake.SetIssueTypes("WAIT", []jira.IssueType{tTask})
		fake.SetStatuses("WAIT", []jira.IssueTypeWithStatuses{{ID: "t1", Name: "Task", Statuses: []jira.Status{stOpen}}})
		fake.AddIssue("WAIT", jiratest.FakeIssue{
			ID: "4001", Key: "WAIT-1",
			Fields: map[string]any{
				"summary":  "One",
				"reporter": jira.User{AccountID: "u1", DisplayName: "Alice", EmailAddress: strPtr("alice@example.com")},
			},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		run := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "WAIT"}))(t)

		// 429 with long Retry-After enters waiting state.
		fake.QueueFault(jiratest.Fault{MatchPath: "/rest/api/3/project/WAIT", Status: http.StatusTooManyRequests, RetryAfter: "600"})
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected turn 1")
		}
		waiting := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if waiting.State != ImportStateWaiting || waiting.WaitUntil == nil {
			t.Fatalf("expected waiting state, got %+v", waiting)
		}

		// Advance past wait_until and run with a 401 auth failure -> stops with auth_failed.
		advance(11 * time.Minute)
		fake.QueueFault(jiratest.Fault{MatchPath: "/rest/api/3/project/WAIT", Status: http.StatusUnauthorized})
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected turn 2")
		}
		stopped := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if stopped.State != ImportStateStopped || stopped.StopReason != ImportStopAuthFailed {
			t.Fatalf("expected stopped/auth_failed, got %s/%s", stopped.State, stopped.StopReason)
		}

		// Resume and finish dry run; verify stored email is wiped after 7-day token expiry.
		must(e.ResumeImport(ctx, e.owner, run.ID))(t)
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected turn 3")
		}
		done := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if done.State != ImportStateDone || done.DryRun.People[0].Email != "alice@example.com" {
			t.Fatalf("expected done with email before expiry, got state=%s people=%+v", done.State, done.DryRun.People)
		}
		advance(importTokenIdleTTL + time.Minute)
		e.ok(e.SweepImports(ctx))
		afterExp := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if afterExp.DryRun.People[0].Email != "" {
			t.Fatalf("expected email cleared after token expiry, got %+v", afterExp.DryRun.People)
		}
	})
}

type expireOnceRT struct {
	base http.RoundTripper
	done atomic.Bool
}

func (rt *expireOnceRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/rest/api/3/search/jql") && req.Body != nil {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		_ = req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(raw))
		if strings.Contains(string(raw), `"nextPageToken"`) && rt.done.CompareAndSwap(false, true) {
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"errorMessages":["expired"]}`)),
				Request:    req,
			}, nil
		}
	}
	return rt.base.RoundTrip(req)
}

func TestJiraDryRunExpiredPageTokenRestartsCleanly(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := newCloudFake()
		fake.SetPageSize(1)
		rt := &expireOnceRT{base: fake.Client().Transport}
		e.jiraHTTP = &http.Client{Transport: rt}
		fake.AddProject(jira.Project{ID: "500", Key: "PAG", Name: "Paged"})
		tTask := jira.IssueType{ID: "t1", Name: "Task"}
		stOpen := jira.Status{ID: "s1", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
		fake.SetIssueTypes("PAG", []jira.IssueType{tTask})
		fake.SetStatuses("PAG", []jira.IssueTypeWithStatuses{{ID: "t1", Name: "Task", Statuses: []jira.Status{stOpen}}})
		fake.AddIssue("PAG", jiratest.FakeIssue{ID: "5001", Key: "PAG-1", Fields: map[string]any{"summary": "One"}})
		fake.AddIssue("PAG", jiratest.FakeIssue{ID: "5002", Key: "PAG-2", Fields: map[string]any{"summary": "Two"}})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		run := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "PAG"}))(t)
		for range 3 {
			if !must(e.RunNextImport(ctx))(t) {
				break
			}
		}
		if !rt.done.Load() {
			t.Fatal("expected expired page token fault to trigger")
		}
		got := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if got.State != ImportStateDone || got.DryRun.Counts.Issues != 2 {
			t.Fatalf("expected 2 issues without duplicates after token restart, got state=%s dr=%+v", got.State, got.DryRun)
		}
	})
}

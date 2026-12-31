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

// Each try is a request to an address that the caller names, so there is a limit
// for a person, which their agents share.
func TestImportTriesAreLimitedPerPerson(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		defer e.SetClock(func() time.Time { return now })()
		fake := newCloudFake()
		e.jiraHTTP = fake.Client()
		other := e.join("Mia", "member")
		bot := e.agent(e.owner, "Bot")
		in := ImportConnectionInput{Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: "wrong"}

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		for range maxImportTries - 1 {
			e.refused(skip(e.ConnectImport(ctx, e.owner, e.ws.ID, in)), "invalid")
		}
		e.refused(skip(e.ConnectImport(ctx, e.owner, e.ws.ID, in)), "rate_limited")
		e.refused(skip(e.UpdateImportConnectionToken(ctx, e.owner, conn.ID, fake.Token())), "rate_limited")
		e.refused(skip(e.ConnectImport(ctx, bot, e.ws.ID, in)), "rate_limited")
		e.refused(skip(e.ConnectImport(ctx, other, e.ws.ID, in)), "invalid")

		now = now.Add(15 * time.Minute)
		must(e.UpdateImportConnectionToken(ctx, e.owner, conn.ID, fake.Token()))(t)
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
		if dr.Counts.Links != 1 || dr.Counts.CrossProjectLinks != 1 || dr.RelatesLinks["Cloners"] != 1 {
			t.Fatalf("unexpected link counts: %+v relates=%+v", dr.Counts, dr.RelatesLinks)
		}
		if !slices.ContainsFunc(dr.LeftOut, func(it JiraDryRunItem) bool { return it.Kind == "links_to_left_out_issues" && it.Count == 1 }) {
			t.Fatalf("expected links_to_left_out_issues=1 in left_out: %+v", dr.LeftOut)
		}
		if dr.Counts.RemoteLinks != 1 || dr.Counts.DroppedRemoteLinks != 1 {
			t.Fatalf("unexpected remote link counts: %+v", dr.Counts)
		}
		// Only shared.png (400) counts in FileBytes; huge.bin (2048) is oversized and secret-only-file.pdf (300) is dropped!
		if dr.Counts.Files != 2 || dr.Counts.RestrictedFiles != 1 || dr.Counts.OversizedFiles != 1 || dr.Counts.FileBytes != 400 {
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
		// 400 kept bytes fits inside 500 free bytes (huge.bin is oversized and excluded from no_space).
		if !dr.ReadyToStart {
			t.Fatalf("expected ready_to_start=true when kept file_bytes (400) <= disk_free_bytes (500), refused=%+v", dr.Refused)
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
		tStory := jira.IssueType{ID: "t2", Name: "Story"}
		stOpen := jira.Status{ID: "s1", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("NOVA", []jira.IssueType{tTask, tStory})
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
		e.refused(skip(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{Types: map[string]string{"t1": jira.TypeLevelEpic, "t2": jira.TypeLevelSubtask}})), "needed")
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
		e.Cfg.MaxUploadBytes = 100
		fake := newCloudFake()
		fake.SetPageSize(1)
		rt := &expireOnceRT{base: fake.Client().Transport}
		e.jiraHTTP = &http.Client{Transport: rt}
		fake.AddProject(jira.Project{ID: "500", Key: "PAG", Name: "Paged"})
		tTask := jira.IssueType{ID: "t1", Name: "Task"}
		stOpen := jira.Status{ID: "s1", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
		fake.SetIssueTypes("PAG", []jira.IssueType{tTask})
		fake.SetStatuses("PAG", []jira.IssueTypeWithStatuses{{ID: "t1", Name: "Task", Statuses: []jira.Status{stOpen}}})
		fake.AddIssue("PAG", jiratest.FakeIssue{
			ID: "5001", Key: "PAG-1",
			Fields: map[string]any{"summary": "Restricted", "security": map[string]any{"id": "1", "name": "Private"}},
		})
		fake.AddIssue("PAG", jiratest.FakeIssue{
			ID: "5002", Key: "PAG-2",
			Fields: map[string]any{"summary": "Two"},
			Attachments: []jiratest.FakeAttachment{
				{Meta: jira.Attachment{ID: "a1", Filename: "big.bin", Size: 500}, Data: []byte("x")},
			},
		})
		fake.AddIssue("PAG", jiratest.FakeIssue{ID: "5003", Key: "PAG-3", Fields: map[string]any{"summary": "Three"}})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		run := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "PAG"}))(t)
		for range 5 {
			if !must(e.RunNextImport(ctx))(t) {
				break
			}
		}
		if !rt.done.Load() {
			t.Fatal("expected expired page token fault to trigger")
		}
		got := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if got.State != ImportStateDone || got.DryRun.Counts.Issues != 3 {
			t.Fatalf("expected 3 issues without duplicates after token restart, got state=%s dr=%+v", got.State, got.DryRun)
		}
		if got.NoteCounts["restricted_issue"] != 1 || got.NoteCounts["file_too_large"] != 1 {
			t.Fatalf("expected note_counts without duplicates, got %+v", got.NoteCounts)
		}
		notes := must(e.ImportNotes(ctx, e.owner, run.ID, "", 100, ""))(t)
		if len(notes) != 2 {
			t.Fatalf("expected 2 import_notes rows without duplicates, got %+v", notes)
		}
		bigRefusals := 0
		for _, r := range got.DryRun.Refused {
			if r.Code == "file_too_large" {
				bigRefusals++
			}
		}
		if bigRefusals != 1 {
			t.Fatalf("expected 1 file_too_large refusal, got %d in %+v", bigRefusals, got.DryRun.Refused)
		}
	})
}

type issueFaultRT struct {
	base    http.RoundTripper
	handler func(req *http.Request) *http.Response
}

func (rt *issueFaultRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if resp := rt.handler(req); resp != nil {
		return resp, nil
	}
	return rt.base.RoundTrip(req)
}

func fakeJSONResp(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func TestJiraDryRunMappingRecomputeAndPeopleRestore(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		e.sql(`UPDATE users SET email = 'alice@example.com', email_verified_at = 100 WHERE id = ?`, alice.UserID)
		bob := e.join("Bob", "member")
		e.sql(`UPDATE users SET email = 'bob@example.com', email_verified_at = 100 WHERE id = ?`, bob.UserID)

		fake := newCloudFake()
		e.jiraHTTP = fake.Client()
		fake.AddProject(jira.Project{ID: "600", Key: "MAP", Name: "Mapping Recompute"})
		fake.AddField(jira.Field{ID: "cf_pts1", Name: "Story Points", Custom: true, Schema: jira.FieldSchema{Type: "number", Custom: jira.CustomSchemaFloat}})
		fake.AddField(jira.Field{ID: "cf_pts2", Name: "Alt Points", Custom: true, Schema: jira.FieldSchema{Type: "number", Custom: jira.CustomSchemaFloat}})
		fake.AddField(jira.Field{ID: "cf_sd1", Name: "Start date", Custom: true, Schema: jira.FieldSchema{Type: "date", Custom: jira.CustomSchemaDatePicker}})
		fake.AddField(jira.Field{ID: "cf_sd2", Name: "Alt Start", Custom: true, Schema: jira.FieldSchema{Type: "date", Custom: jira.CustomSchemaDatePicker}})

		tEpic := jira.IssueType{ID: "t_epic", Name: "Epic", HierarchyLevel: 1}
		tTask := jira.IssueType{ID: "t_task", Name: "Task", HierarchyLevel: 0}
		stDone := jira.Status{ID: "s_done", Name: "Shipped", StatusCategory: jira.StatusCategory{Key: "done"}}
		stOpen := jira.Status{ID: "s_open", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
		fake.SetIssueTypes("MAP", []jira.IssueType{tEpic, tTask})
		fake.SetStatuses("MAP", []jira.IssueTypeWithStatuses{{ID: "t_task", Name: "Task", Statuses: []jira.Status{stOpen, stDone}}})

		fake.AddIssue("MAP", jiratest.FakeIssue{
			ID: "6001", Key: "MAP-1",
			Fields: map[string]any{
				"summary":        "Root epic",
				"issuetype":      tEpic,
				"status":         stDone,
				"resolutiondate": "2026-03-01T10:00:00Z",
				"duedate":        "2026-05-01",
				"cf_pts1":        -3,
				"cf_pts2":        1_500_000,
				"cf_sd1":         "2026-05-10",
				"cf_sd2":         "2026-04-01",
				"reporter":       jira.User{AccountID: "u-alice", DisplayName: "Alice J", EmailAddress: strPtr("alice@example.com")},
				"assignee":       jira.User{AccountID: "u-masked", DisplayName: "Masked J", EmailAddress: strPtr("m***@example.com")},
			},
		})
		fake.AddIssue("MAP", jiratest.FakeIssue{
			ID: "6002", Key: "MAP-2",
			Fields: map[string]any{
				"summary":   "Child epic",
				"issuetype": tEpic,
				"status":    stOpen,
				"parent":    map[string]any{"key": "MAP-1"},
			},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		// Initial status override s_done -> in_progress must affect resolution_date_not_done right away (#3).
		run := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{
			SourceKey: "MAP",
			Mapping: &JiraMappingInput{
				Statuses: map[string]string{"s_done": jira.StatusCategoryInProgress},
			},
		}))(t)
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected dry run turn")
		}
		got := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		dr := got.DryRun
		hasCF := func(d *JiraDryRun, id string) bool {
			return slices.ContainsFunc(d.CustomFields, func(cf jira.MappedCustomField) bool { return cf.ID == id })
		}
		leftOutCount := func(d *JiraDryRun, kind string) int64 {
			for _, it := range d.LeftOut {
				if it.Kind == kind {
					return it.Count
				}
			}
			return 0
		}
		hasWarn := func(d *JiraDryRun, kind string) bool {
			return slices.ContainsFunc(d.Warnings, func(it JiraDryRunItem) bool { return it.Kind == kind })
		}
		hasRefusal := func(d *JiraDryRun, code string) bool {
			return slices.ContainsFunc(d.Refused, func(r JiraDryRunRefusal) bool { return r.Code == code })
		}
		person := func(d *JiraDryRun, jk string) JiraDryRunPerson {
			for _, p := range d.People {
				if p.JiraKey == jk {
					return p
				}
			}
			t.Fatalf("missing person %s", jk)
			return JiraDryRunPerson{}
		}

		// Initial state: cf_pts1 & cf_sd1 selected (excluded from custom_fields), cf_pts2 & cf_sd2 present.
		if hasCF(dr, "cf_pts1") || !hasCF(dr, "cf_pts2") || hasCF(dr, "cf_sd1") || !hasCF(dr, "cf_sd2") || dr.Counts.CustomFields != 2 {
			t.Fatalf("unexpected initial custom fields: count=%d fields=%+v", dr.Counts.CustomFields, dr.CustomFields)
		}
		if dr.Counts.InvalidEstimates != 1 || dr.Counts.StartAfterDue != 1 || !hasRefusal(dr, "estimate_out_of_range") || !hasRefusal(dr, "start_after_due") {
			t.Fatalf("expected invalid estimate & start_after_due initially: counts=%+v refused=%+v", dr.Counts, dr.Refused)
		}
		if leftOutCount(dr, "resolution_date_not_done") != 1 || dr.Counts.EpicAsRelates != 1 || !hasWarn(dr, "epic_above_epic") {
			t.Fatalf("expected initial resolution_date_not_done=1 and epic_as_relates=1: counts=%+v left_out=%+v warnings=%+v", dr.Counts, dr.LeftOut, dr.Warnings)
		}

		// Switch points to cf_pts2, start to cf_sd2; flip s_done -> done and t_epic -> standard; map Alice->Bob & Masked->Bob.
		u1 := must(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{
			PointsField:    strPtr("cf_pts2"),
			StartDateField: strPtr("cf_sd2"),
			Statuses:       map[string]string{"s_done": jira.StatusCategoryDone},
			Types:          map[string]string{"t_epic": jira.TypeLevelStandard},
			People: map[string]JiraPersonChoice{
				"u-alice":  {UserID: bob.UserID},
				"u-masked": {UserID: bob.UserID},
			},
		}))(t)
		d1 := u1.DryRun
		if !hasCF(d1, "cf_pts1") || hasCF(d1, "cf_pts2") || !hasCF(d1, "cf_sd1") || hasCF(d1, "cf_sd2") || d1.Counts.CustomFields != 2 {
			t.Fatalf("custom_fields did not swap cleanly: count=%d fields=%+v", d1.Counts.CustomFields, d1.CustomFields)
		}
		if d1.Counts.InvalidEstimates != 1 || d1.Counts.StartAfterDue != 0 || !hasRefusal(d1, "estimate_out_of_range") || hasRefusal(d1, "start_after_due") {
			t.Fatalf("expected estimate violation on cf_pts2 and no start violation on cf_sd2: counts=%+v refused=%+v", d1.Counts, d1.Refused)
		}
		if leftOutCount(d1, "resolution_date_not_done") != 0 || d1.Counts.EpicAsRelates != 0 || hasWarn(d1, "epic_above_epic") {
			t.Fatalf("expected resolution_date_not_done=0 and epic_as_relates=0: counts=%+v left_out=%+v warnings=%+v", d1.Counts, d1.LeftOut, d1.Warnings)
		}
		pa := person(d1, "u-alice")
		if pa.ProposedUserID != alice.UserID || pa.ProposedUserName != "Alice" || pa.UserID != bob.UserID || pa.MatchReason != "manual" {
			t.Fatalf("manual person edit corrupted proposal: %+v", pa)
		}

		// Clear both fields to empty, restore epic, clear Alice->"" and Masked->"".
		u2 := must(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{
			PointsField:    strPtr(""),
			StartDateField: strPtr(""),
			Types:          map[string]string{"t_epic": jira.TypeLevelEpic},
			People: map[string]JiraPersonChoice{
				"u-alice":  {UserID: ""},
				"u-masked": {UserID: ""},
			},
		}))(t)
		d2 := u2.DryRun
		if !hasCF(d2, "cf_pts1") || !hasCF(d2, "cf_pts2") || !hasCF(d2, "cf_sd1") || !hasCF(d2, "cf_sd2") || d2.Counts.CustomFields != 4 {
			t.Fatalf("clearing fields should restore all 4 as custom fields: count=%d fields=%+v", d2.Counts.CustomFields, d2.CustomFields)
		}
		if d2.Counts.InvalidEstimates != 0 || d2.Counts.StartAfterDue != 0 || hasRefusal(d2, "estimate_out_of_range") || hasRefusal(d2, "start_after_due") {
			t.Fatalf("clearing fields should clear value violations: counts=%+v refused=%+v", d2.Counts, d2.Refused)
		}
		if d2.Counts.EpicAsRelates != 1 || !hasWarn(d2, "epic_above_epic") {
			t.Fatalf("restoring epic should restore epic_as_relates=1: counts=%+v warnings=%+v", d2.Counts, d2.Warnings)
		}
		if pa2 := person(d2, "u-alice"); pa2.MatchReason != "unmatched" || pa2.ProposedUserID != alice.UserID || pa2.ProposedUserName != "Alice" {
			t.Fatalf("clearing proposed person should show unmatched: %+v", pa2)
		}
		if pm2 := person(d2, "u-masked"); pm2.MatchReason != "email_masked" || pm2.ProposedUserID != "" {
			t.Fatalf("clearing masked person should restore email_masked: %+v", pm2)
		}

		// Restore Alice back to proposed account A and restore cf_pts1.
		u3 := must(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{
			PointsField: strPtr("cf_pts1"),
			People: map[string]JiraPersonChoice{
				"u-alice": {UserID: alice.UserID},
			},
		}))(t)
		if pa3 := person(u3.DryRun, "u-alice"); pa3.MatchReason != "email_match" || pa3.ProposedUserName != "Alice" {
			t.Fatalf("restoring proposed person should restore email_match: %+v", pa3)
		}
		if hasCF(u3.DryRun, "cf_pts1") || u3.DryRun.Counts.CustomFields != 3 {
			t.Fatalf("restoring cf_pts1 should hide it again: count=%d fields=%+v", u3.DryRun.Counts.CustomFields, u3.DryRun.CustomFields)
		}
	})
}

func TestJiraDryRunInitialMappingAndNoStandardType(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := newCloudFake()
		e.jiraHTTP = fake.Client()
		fake.AddProject(jira.Project{ID: "700", Key: "INI", Name: "Initial Check"})
		fake.AddField(jira.Field{ID: "cf_sd", Name: "Start date", Custom: true, Schema: jira.FieldSchema{Type: "date", Custom: jira.CustomSchemaDatePicker}})
		fake.AddField(jira.Field{ID: "cf_txt", Name: "Note", Custom: true, Schema: jira.FieldSchema{Type: "string", Custom: jira.CustomSchemaText}})
		tEpic := jira.IssueType{ID: "t_epic", Name: "Epic", HierarchyLevel: 1}
		tSub := jira.IssueType{ID: "t_sub", Name: "Sub-task", Subtask: true, HierarchyLevel: -1}
		stOpen := jira.Status{ID: "s1", Name: "Open", StatusCategory: jira.StatusCategory{Key: "new"}}
		fake.SetIssueTypes("INI", []jira.IssueType{tEpic, tSub})
		fake.SetStatuses("INI", []jira.IssueTypeWithStatuses{{ID: "t_epic", Name: "Epic", Statuses: []jira.Status{stOpen}}})
		fake.SetPriorities([]jira.Priority{{ID: "p1", Name: "High"}})
		fake.AddIssue("INI", jiratest.FakeIssue{
			ID: "7001", Key: "INI-1",
			Fields: map[string]any{"summary": "Only epic", "issuetype": tEpic, "status": stOpen, "cf_sd": "2026-04-01"},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		run := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{
			SourceKey: "INI",
			Mapping: &JiraMappingInput{
				Types:          map[string]string{"bad-type": jira.TypeLevelEpic},
				Statuses:       map[string]string{"bad-status": jira.StatusCategoryDone},
				Priorities:     map[string]string{"BadPri": jira.PriorityHigh},
				PointsField:    strPtr("cf_txt"),
				StartDateField: strPtr(""), // explicit empty must NOT be replaced by cf_sd proposal
				People:         map[string]JiraPersonChoice{"bad-user": {UserID: ""}},
			},
		}))(t)
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected dry run turn")
		}
		got := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		dr := got.DryRun
		if dr.ReadyToStart {
			t.Fatalf("expected ready_to_start=false for mapping_invalid and no_standard_type: %+v", dr.Refused)
		}
		if got.Mapping.StartDateField != "" || dr.SpecialFields.StartDateFieldID != "" {
			t.Fatalf("explicit empty start_date_field was overwritten: mapping=%q special=%q", got.Mapping.StartDateField, dr.SpecialFields.StartDateFieldID)
		}
		if _, leaked := got.Mapping.Types["bad-type"]; leaked {
			t.Fatalf("unknown type key stayed in mapping: %+v", got.Mapping.Types)
		}
		if _, leaked := got.Mapping.Statuses["bad-status"]; leaked {
			t.Fatalf("unknown status key stayed in mapping: %+v", got.Mapping.Statuses)
		}
		if _, leaked := got.Mapping.Priorities["BadPri"]; leaked {
			t.Fatalf("unknown priority key stayed in mapping: %+v", got.Mapping.Priorities)
		}
		if _, leaked := got.Mapping.People["bad-user"]; leaked {
			t.Fatalf("unknown person key stayed in mapping: %+v", got.Mapping.People)
		}
		targets := map[string]bool{}
		hasNoStandard := false
		for _, r := range dr.Refused {
			if r.Code == "mapping_invalid" {
				targets[r.Target] = true
			}
			if r.Code == "no_standard_type" {
				hasNoStandard = true
			}
		}
		for _, want := range []string{"types.bad-type", "statuses.bad-status", "priorities.BadPri", "points_field", "people.bad-user"} {
			if !targets[want] {
				t.Fatalf("missing mapping_invalid refusal for %q in %+v", want, dr.Refused)
			}
		}
		if targets["start_date_field"] {
			t.Fatalf("explicit empty start_date_field should not be refused: %+v", dr.Refused)
		}
		if !hasNoStandard {
			t.Fatalf("expected no_standard_type refusal when proposal has only epic/subtask: %+v", dr.Refused)
		}

		// Clearing every flagged section and making t_epic standard makes the run ready.
		fixed := must(e.UpdateImportMapping(ctx, e.owner, run.ID, JiraMappingInput{
			Types:       map[string]string{"t_epic": jira.TypeLevelStandard},
			Statuses:    map[string]string{},
			Priorities:  map[string]string{},
			PointsField: strPtr(""),
			People:      map[string]JiraPersonChoice{},
		}))(t)
		if !fixed.DryRun.ReadyToStart || len(fixed.DryRun.Refused) != 0 {
			t.Fatalf("expected ready with no refusals after fixing choices, got ready=%v refused=%+v", fixed.DryRun.ReadyToStart, fixed.DryRun.Refused)
		}
	})
}

func TestJiraDryRunLimitsLinksParentsAndEmails(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		clock, advance := newImportClock(time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC))
		e.clock = clock
		e.Cfg.MaxUploadBytes = 1000
		var free uint64 = 300
		e.diskSpace = func() (uint64, uint64, bool, error) { return free, 10_000, true, nil }

		alice := e.join("Alice", "member")
		e.sql(`UPDATE users SET email = 'alice@example.com', email_verified_at = 100 WHERE id = ?`, alice.UserID)

		fake := newCloudFake()
		fake.SetPageSize(1)
		rt := &issueFaultRT{
			base: fake.Client().Transport,
			handler: func(req *http.Request) *http.Response {
				switch req.URL.Path {
				case "/rest/api/3/issue/LIM-1/comment":
					return fakeJSONResp(req, http.StatusNotFound, `{"errorMessages":["gone"]}`)
				case "/rest/api/3/issue/LIM-2/comment":
					return fakeJSONResp(req, http.StatusOK, `{"startAt":0,"maxResults":50,"total":50000,"comments":[{"id":"c1"}]}`+strings.Repeat(" ", 0))
				case "/rest/api/3/issue/LIM-3/worklog":
					return fakeJSONResp(req, http.StatusNotFound, `{"errorMessages":["gone"]}`)
				case "/rest/api/3/issue/LIM-4/worklog":
					return fakeJSONResp(req, http.StatusOK, `{"startAt":0,"maxResults":50,"total":100000,"worklogs":[{"id":"w1"}]}`)
				}
				return nil
			},
		}
		e.jiraHTTP = &http.Client{Transport: rt}

		fake.AddProject(jira.Project{
			ID: "800", Key: "LIM", Name: "Limits Project",
			Lead: &jira.User{AccountID: "lead", DisplayName: "Lead", EmailAddress: strPtr("projlead@example.com")},
		})
		fake.SetComponents("LIM", []jira.Component{{
			ID: "c1", Name: "Core",
			Lead: &jira.User{AccountID: "cl", DisplayName: "Comp Lead", EmailAddress: strPtr("complead@example.com")},
		}})
		fake.AddField(jira.Field{ID: "cf_sel", Name: "Long Opts", Custom: true, Schema: jira.FieldSchema{Type: "option", Custom: jira.CustomSchemaSelect}})

		prefix40 := strings.Repeat("T", jira.MaxTypeNameRunes)
		t1 := jira.IssueType{ID: "t1", Name: prefix40 + " Alpha"}
		t2 := jira.IssueType{ID: "t2", Name: prefix40 + " Beta"}
		st1 := jira.Status{ID: "s1", Name: prefix40 + " One", StatusCategory: jira.StatusCategory{Key: "new"}}
		st2 := jira.Status{ID: "s2", Name: prefix40 + " Two", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("LIM", []jira.IssueType{t1, t2})
		fake.SetStatuses("LIM", []jira.IssueTypeWithStatuses{{ID: "t1", Name: "T", Statuses: []jira.Status{st1, st2}}})
		prefix80 := strings.Repeat("R", jira.MaxReleaseNameRunes)
		fake.SetVersions("LIM", []jira.Version{{ID: "v1", Name: prefix80 + " A"}, {ID: "v2", Name: prefix80 + " B"}})

		// Trigger RemainingComments / RemainingWorklogs for LIM-1..LIM-4 by setting Total > len(embedded).
		fake.AddIssue("LIM", jiratest.FakeIssue{
			ID: "8001", Key: "LIM-1",
			Fields: map[string]any{"summary": "Missing comments", "comment": jira.CommentPage{Total: 2}},
		})
		fake.AddIssue("LIM", jiratest.FakeIssue{
			ID: "8002", Key: "LIM-2",
			Fields: map[string]any{"summary": "Huge comments", "comment": jira.CommentPage{Total: 2}},
		})
		fake.AddIssue("LIM", jiratest.FakeIssue{
			ID: "8003", Key: "LIM-3",
			Fields: map[string]any{"summary": "Missing worklogs", "worklog": jira.WorklogPage{Total: 2}},
		})
		fake.AddIssue("LIM", jiratest.FakeIssue{
			ID: "8004", Key: "LIM-4",
			Fields: map[string]any{"summary": "Huge worklogs", "worklog": jira.WorklogPage{Total: 2}},
		})
		// LIM-5: normal issue referencing LIM-1 (missing), LIM-2 (too large), external parent, colliding labels, long option,
		// unmatched restricted media UUID, and kept+oversized files triggering no_space (400 > 300).
		fake.AddIssue("LIM", jiratest.FakeIssue{
			ID: "8005", Key: "LIM-5",
			Fields: map[string]any{
				"summary":     "Survivor",
				"issuetype":   t1,
				"status":      st1,
				"parent":      map[string]any{"key": "EXT-1"},
				"labels":      []string{"Ops", "ops", strings.Repeat("L", 85)},
				"cf_sel":      map[string]any{"value": strings.Repeat("O", 105)},
				"reporter":    jira.User{AccountID: "u-only1", DisplayName: "Only1", EmailAddress: strPtr("only1@example.com")},
				"assignee":    jira.User{AccountID: "u-alice", DisplayName: "Alice", EmailAddress: strPtr("alice@example.com")},
				"description": adfDoc(adfMedia("uuid-vis", "vis.png")),
				"issuelinks": []jira.IssueLink{
					{ID: "l1", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, OutwardIssue: &jira.LinkedIssue{Key: "LIM-1"}},
					{ID: "l2", Type: jira.IssueLinkType{Name: "Blocks", Outward: "blocks", Inward: "is blocked by"}, OutwardIssue: &jira.LinkedIssue{Key: "LIM-2"}},
				},
			},
			Comments: []jira.Comment{{
				ID:         "cm-res",
				Visibility: &jira.Visibility{Type: "role", Value: "Admins"},
				Body:       adfDoc(map[string]any{"type": "mediaSingle", "content": []map[string]any{{"type": "media", "attrs": map[string]any{"id": "de020006-11ee-4c15-bb4e-b3ca56f1019a", "type": "file"}}}}),
			}},
			Attachments: []jiratest.FakeAttachment{
				{Meta: jira.Attachment{ID: "a1", Filename: "vis.png", Size: 400}, Data: []byte("v")},
				{Meta: jira.Attachment{ID: "a3", Filename: "secret-unmatched.pdf", Size: 100}, Data: []byte("s")},
			},
		})
		// LIM-6: appears on a later page with Alice (so resume restores Alice's email) and an oversized file.
		fake.AddIssue("LIM", jiratest.FakeIssue{
			ID: "8006", Key: "LIM-6",
			Fields: map[string]any{
				"summary":  "After resume",
				"reporter": jira.User{AccountID: "u-alice", DisplayName: "Alice", EmailAddress: strPtr("alice@example.com")},
			},
			Attachments: []jiratest.FakeAttachment{
				{Meta: jira.Attachment{ID: "a2", Filename: "huge.bin", Size: 2048}, Data: []byte("h")},
			},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		run := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "LIM"}))(t)

		// Use a tiny streaming body generator for LIM-2 comments and LIM-4 worklogs exceeding 32 MiB without allocating 32 MiB.
		bigBody := func(prefix, suffix string, pad int) io.ReadCloser {
			return &repeatingReader{prefix: prefix, pad: pad, suffix: suffix}
		}
		rt.handler = func(req *http.Request) *http.Response {
			switch req.URL.Path {
			case "/rest/api/3/issue/LIM-1/comment", "/rest/api/3/issue/LIM-3/worklog":
				return fakeJSONResp(req, http.StatusNotFound, `{"errorMessages":["gone"]}`)
			case "/rest/api/3/issue/LIM-2/comment":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       bigBody(`{"comments":[{"id":"c1","body":"`, `"}]}`, jira.MaxJSONBytes+1024),
					Request:    req,
				}
			case "/rest/api/3/issue/LIM-4/worklog":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       bigBody(`{"worklogs":[{"id":"w1","comment":"`, `"}]}`, jira.MaxJSONBytes+1024),
					Request:    req,
				}
			}
			return nil
		}

		// Run Turn 1 using a custom hook to stop right after LIM-5 is processed (before LIM-6 is read).
		stopOnLim6 := false
		var placeAfterStop string
		origRT := rt.handler
		rt.handler = func(req *http.Request) *http.Response {
			if stopOnLim6 && req.URL.Path == "/rest/api/3/search/jql" {
				stopOnLim6 = false
				return fakeJSONResp(req, http.StatusUnauthorized, `{}`)
			}
			if req.URL.Path == "/rest/api/3/issue/LIM-5/remotelink" {
				stopOnLim6 = true
			}
			return origRT(req)
		}
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected dry run turn 1")
		}
		stopped := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if stopped.State != ImportStateStopped || stopped.StopReason != ImportStopAuthFailed {
			t.Fatalf("expected stopped/auth_failed after LIM-5, got %s/%s", stopped.State, stopped.StopReason)
		}
		if err := e.DB.Q().Get(ctx, &placeAfterStop, `SELECT place FROM imports WHERE id = ?`, run.ID); err != nil {
			t.Fatal(err)
		}
		// Finding #12: neither project lead nor component lead email may appear in raw place column.
		for _, leaked := range []string{"projlead@example.com", "complead@example.com"} {
			if strings.Contains(placeAfterStop, leaked) {
				t.Fatalf("lead email %q leaked into raw place column", leaked)
			}
		}

		// Expire token and verify person email is wiped AND email_state reset to missing (#13).
		advance(importTokenIdleTTL + time.Minute)
		e.ok(e.SweepImports(ctx))
		var placeAfterExp string
		if err := e.DB.Q().Get(ctx, &placeAfterExp, `SELECT place FROM imports WHERE id = ?`, run.ID); err != nil {
			t.Fatal(err)
		}
		for _, leaked := range []string{"alice@example.com", "only1@example.com", `"email_state":"present"`} {
			if strings.Contains(placeAfterExp, leaked) {
				t.Fatalf("raw place kept %q after token expiry: %s", leaked, placeAfterExp)
			}
		}

		// Set new token, resume, and finish reading LIM-6 (which restores Alice's email & proposal).
		rt.handler = origRT
		must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, fake.Token()))(t)
		must(e.ResumeImport(ctx, e.owner, run.ID))(t)
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected dry run turn 2")
		}
		got := must(e.ImportRunView(ctx, e.owner, run.ID))(t)
		if got.State != ImportStateDone || got.DryRun == nil {
			t.Fatalf("expected done dry run, got state=%s stop=%s", got.State, got.StopReason)
		}
		dr := got.DryRun

		// Finding #13 verification.
		pByKey := map[string]JiraDryRunPerson{}
		for _, p := range dr.People {
			pByKey[p.JiraKey] = p
		}
		if pByKey["u-alice"].Email != "alice@example.com" || pByKey["u-alice"].ProposedUserID != alice.UserID || pByKey["u-alice"].MatchReason != "email_match" {
			t.Fatalf("expected Alice email/proposal restored after resume: %+v", pByKey["u-alice"])
		}
		if pByKey["u-only1"].EmailState != jira.EmailStateMissing || pByKey["u-only1"].MatchReason != "email_missing" {
			t.Fatalf("expected page-1-only user to report email_missing (not not_member): %+v", pByKey["u-only1"])
		}

		// Finding #15 & #11 verification.
		if dr.Counts.TooLargeIssues != 2 || dr.Counts.Links != 0 {
			t.Fatalf("expected too_large=2 and links=0 (dropped links to missing/too-large), got %+v", dr.Counts)
		}
		leftOut := map[string]int64{}
		for _, it := range dr.LeftOut {
			leftOut[it.Kind] = it.Count
		}
		if leftOut["missing_issues"] != 2 || leftOut["links_to_left_out_issues"] != 2 || leftOut["parent_left_out"] != 1 || leftOut["unmatched_restricted_files"] != 1 {
			t.Fatalf("unexpected left_out counts: %+v", leftOut)
		}

		// Finding #7 verification: unmatched restricted media ref drops secret-unmatched.pdf without naming it.
		rawRun, _ := json.Marshal(got)
		notes := must(e.ImportNotes(ctx, e.owner, run.ID, "", 100, ""))(t)
		rawNotes, _ := json.Marshal(notes)
		if strings.Contains(string(rawRun)+string(rawNotes), "secret-unmatched.pdf") {
			t.Fatal("unmatched restricted file name leaked into run or notes")
		}
		if got.NoteCounts["issue_missing"] != 2 || got.NoteCounts["issue_too_large"] != 2 || got.NoteCounts["restricted_file_unmatched"] != 1 {
			t.Fatalf("unexpected note_counts: %+v", got.NoteCounts)
		}

		// Finding #16 verification: 400 kept bytes > 300 free bytes triggers no_space.
		if dr.Counts.FileBytes != 400 || dr.ReadyToStart {
			t.Fatalf("expected file_bytes=400 and ready_to_start=false (400 > 300), got bytes=%d ready=%v", dr.Counts.FileBytes, dr.ReadyToStart)
		}
		hasRef := func(code string) bool {
			return slices.ContainsFunc(dr.Refused, func(r JiraDryRunRefusal) bool { return r.Code == code })
		}
		if !hasRef("no_space") || !hasRef("label_too_long") || !hasRef("option_too_long") {
			t.Fatalf("expected no_space, label_too_long, option_too_long refusals, got %+v", dr.Refused)
		}

		// Finding #17 verification: case-deduped labels + unique truncated names.
		if dr.Counts.Labels != 2 {
			t.Fatalf("expected 2 labels after case dedup (ops + long), got %d: %+v", dr.Counts.Labels, dr.Labels)
		}
		if !slices.ContainsFunc(dr.Warnings, func(w JiraDryRunItem) bool { return w.Kind == "label_case_merged" && w.Count == 1 }) {
			t.Fatalf("expected label_case_merged=1 warning, got %+v", dr.Warnings)
		}
		if dr.Types[0].KuraName == dr.Types[1].KuraName {
			t.Fatalf("expected unique type names after clamping: %+v", dr.Types)
		}
		nonAdded := []jira.MappedStatus{}
		for _, s := range dr.Statuses {
			if !s.Added {
				nonAdded = append(nonAdded, s)
			}
		}
		if len(nonAdded) != 2 || nonAdded[0].KuraName == nonAdded[1].KuraName {
			t.Fatalf("expected unique status names after clamping: %+v", nonAdded)
		}
		if dr.Releases[0].Name == dr.Releases[1].Name {
			t.Fatalf("expected unique release names after clamping: %+v", dr.Releases)
		}
	})
}

type repeatingReader struct {
	prefix string
	pad    int
	suffix string
	pos    int
}

func (r *repeatingReader) Read(p []byte) (int, error) {
	total := len(r.prefix) + r.pad + len(r.suffix)
	if r.pos >= total {
		return 0, io.EOF
	}
	n := 0
	for n < len(p) && r.pos < total {
		switch {
		case r.pos < len(r.prefix):
			p[n] = r.prefix[r.pos]
		case r.pos < len(r.prefix)+r.pad:
			p[n] = 'a'
		default:
			p[n] = r.suffix[r.pos-len(r.prefix)-r.pad]
		}
		r.pos++
		n++
	}
	return n, nil
}

func (r *repeatingReader) Close() error { return nil }

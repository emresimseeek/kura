package api

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/jira/jiratest"
	"github.com/emresimseeek/kura/internal/service"
)

// Both tokens have characters that change in an address, so that a token that was escaped on its
// way somewhere is found too.
const (
	moveToken      = "jira+move/token=first-0001"
	moveNextToken  = "jira+move/token=second-0002"
	moveJiraSprint = "Sprint of the move"
)

// What Jira keeps to some of its people. None of it may arrive anywhere.
var moveSecrets = []string{
	"RESTRICTED_TITLE", "RESTRICTED_BODY", "RESTRICTED_REMARK", "RESTRICTED_WORKNOTE", "RESTRICTED_HISTORY",
	"RESTRICTED_FILE_BYTES", "restricted-plan.txt", "secret-comment.txt", "secret-worklog.txt",
}

// The history file also names what a change touched. It names neither the issue that was left
// out, by key or ID, nor a left-out file by its ID.
var moveHistorySecrets = []string{"OPS-3", "770003", "att-secret-comment-771", "att-secret-worklog-772", "att-restricted-773"}

type lockedBuffer struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// jiraMove is one Jira and the Kura that moves from it.
type jiraMove struct {
	w    *world
	kind jira.Kind
	fake *jiratest.Fake
	host string
	// answers is every answer of the API, logs everything that was logged.
	answers, logs lockedBuffer
	// meanwhile runs inside a request to Jira, before it is answered, until it says that it is
	// done. So something happens in the middle of an import without waiting for any time.
	mu        sync.Mutex
	meanwhile func(*http.Request) bool
}

type moveRun struct {
	ID         string  `json:"id"`
	State      string  `json:"state"`
	StopReason string  `json:"stop_reason"`
	ProjectID  *string `json:"project_id"`
	DryRun     *struct {
		Ready   bool  `json:"ready_to_start"`
		KeyOK   bool  `json:"key_valid"`
		Refused []any `json:"refused"`
		Counts  struct {
			Issues     int64 `json:"issues"`
			Restricted int64 `json:"restricted_issues"`
		} `json:"counts"`
	} `json:"dry_run"`
}

// TestJiraMove plays the move of docs/import-jira.md through for both kinds of Jira: connect,
// check, start, a stop and a refused token on the way, the report, a trial and the final move.
// What Jira restricts appears nowhere, and the token is nowhere but sealed, and at the end gone.
func TestJiraMove(t *testing.T) {
	for _, kind := range []jira.Kind{jira.KindCloud, jira.KindServer} {
		t.Run(string(kind), func(t *testing.T) {
			each(t, func(w *world) { moveFromJira(newJiraMove(w, kind)) })
		})
	}
}

func newJiraMove(w *world, kind jira.Kind) *jiraMove {
	t := w.t
	m := &jiraMove{w: w, kind: kind, fake: jiratest.New(kind)}
	w.s.Log = slog.New(slog.NewTextHandler(&m.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		if m.meanwhile != nil && m.meanwhile(r) {
			m.meanwhile = nil
		}
		m.mu.Unlock()
		m.fake.ServeHTTP(rw, r)
	}))
	t.Cleanup(server.Close)
	m.fake.SetBaseURL(server.URL)
	m.host = strings.TrimPrefix(server.URL, "http://")
	email := m.fake.Email()
	m.fake.SetAuth(email, moveToken)
	m.fill()
	return m
}

func (m *jiraMove) then(fn func(*http.Request) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.meanwhile = fn
}

func moveUser(id, name, email string) *jira.User {
	return &jira.User{AccountID: id, Key: id, Name: id, DisplayName: name, EmailAddress: &email, Active: true}
}

// text is a paragraph as this kind of Jira writes it, with a reference to a file when one is named.
func (m *jiraMove) text(words, fileID, fileName string) any {
	if m.kind == jira.KindServer {
		if fileName != "" {
			return words + " [^" + fileName + "]"
		}
		return words
	}
	content := []any{map[string]any{"type": "text", "text": words}}
	if fileName != "" {
		content = append(content, map[string]any{"type": "mediaInline", "attrs": map[string]any{"type": "file", "id": fileID, "alt": fileName}})
	}
	return map[string]any{"type": "doc", "version": 1, "content": []any{map[string]any{"type": "paragraph", "content": content}}}
}

func (m *jiraMove) raw(words, fileID, fileName string) json.RawMessage {
	raw, err := json.Marshal(m.text(words, fileID, fileName))
	must(raw, err)(m.w.t)
	return raw
}

var (
	moveTask    = jira.IssueType{ID: "2", Name: "Task"}
	moveSubtask = jira.IssueType{ID: "3", Name: "Sub-task", Subtask: true, HierarchyLevel: -1}
	moveTodo    = jira.Status{ID: "s1", Name: "To Do", StatusCategory: jira.StatusCategory{Key: "new"}}
	moveDone    = jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
	moveSprint  = jira.Sprint{ID: 1, Name: moveJiraSprint, State: "active", StartDate: "2026-03-01T00:00:00Z", EndDate: "2026-03-14T00:00:00Z"}
)

func (m *jiraMove) issue(id, key, title string, kind jira.IssueType, more map[string]any) jiratest.FakeIssue {
	fields := map[string]any{
		"summary": title, "issuetype": kind, "status": moveTodo, "priority": jira.Priority{ID: "p1", Name: "Major"},
		"created": "2026-01-10T08:00:00.000+0000", "updated": "2026-01-11T08:00:00.000+0000",
	}
	for name, value := range more {
		fields[name] = value
	}
	return jiratest.FakeIssue{ID: id, Key: key, Fields: fields}
}

// fill makes a project of five issues, one of them restricted. Jira names the restricted one
// wherever another issue touches it: as a parent, in a link and in the history.
func (m *jiraMove) fill() {
	f := m.fake
	mia := moveUser("u-mia", "Mia Jira", "mia@example.com")
	carol := moveUser("u-carol", "Carol Jira", "carol.hidden@example.com")
	hidden := &jira.Visibility{Type: "role", Value: "Administrators"}
	restricted := map[string]any{"id": "770003", "key": "OPS-3", "fields": map[string]any{"summary": "RESTRICTED_TITLE"}}

	f.AddProject(jira.Project{ID: "p-ops", Key: "OPS", Name: "Operations", ProjectTypeKey: "software"})
	f.AddField(jira.Field{ID: "cf_sprint", Name: "Sprint", Custom: true, Schema: jira.FieldSchema{Custom: jira.CustomSchemaSprint}})
	f.SetIssueTypes("OPS", []jira.IssueType{moveTask, moveSubtask})
	f.SetStatuses("OPS", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{moveTodo, moveDone}}})
	f.SetPriorities([]jira.Priority{{ID: "p1", Name: "Major"}})
	f.SetVersions("OPS", []jira.Version{{ID: "v1", Name: "1.0"}})
	f.AddSprint(moveSprint)
	// Small pages, so that reading takes several requests of each kind.
	f.SetPageSize(2)
	f.SetEmbeddedLimit(1)

	one := m.issue("770001", "OPS-1", "Set up alerts", moveTask, map[string]any{
		"description": m.text("Page whoever is on call", "att-shot-1", "shot.txt"),
		"reporter":    mia, "assignee": mia, "labels": []string{"ops"},
		"fixVersions": []jira.Version{{ID: "v1", Name: "1.0"}},
		"cf_sprint":   []jira.Sprint{moveSprint},
		"watches":     map[string]any{"watchCount": 2},
		"issuelinks": []map[string]any{
			{"id": "l1", "type": map[string]any{"name": "Blocks"}, "outwardIssue": map[string]any{"key": "OPS-2"}},
			{"id": "l2", "type": map[string]any{"name": "Relates"}, "outwardIssue": restricted},
		},
	})
	one.Comments = []jira.Comment{
		{ID: "c1", Author: mia, Body: m.raw("Rules are drafted", "", ""), Created: "2026-01-11T09:00:00.000+0000"},
		{ID: "c2", Author: carol, Body: m.raw("RESTRICTED_REMARK", "att-secret-comment-771", "secret-comment.txt"), Visibility: hidden, Created: "2026-01-11T10:00:00.000+0000"},
		{ID: "c3", Author: carol, Body: m.raw("Thresholds agreed", "", ""), Created: "2026-01-11T11:00:00.000+0000"},
	}
	one.Worklogs = []jira.Worklog{
		{ID: "w1", Author: mia, TimeSpentSeconds: 1800, Started: "2026-01-11T12:00:00.000+0000", Created: "2026-01-11T12:30:00.000+0000"},
		{ID: "w2", Author: carol, TimeSpentSeconds: 600, Comment: m.raw("RESTRICTED_WORKNOTE", "att-secret-worklog-772", "secret-worklog.txt"), Visibility: hidden, Started: "2026-01-11T13:00:00.000+0000", Created: "2026-01-11T13:30:00.000+0000"},
	}
	one.RemoteLinks = []jira.RemoteLink{{ID: 1, Object: jira.RemoteObject{URL: "https://docs.example.com/run-book", Title: "Run book"}}}
	one.Attachments = []jiratest.FakeAttachment{
		{Meta: jira.Attachment{ID: "att-shot-1", Filename: "shot.txt", Author: mia}, Data: []byte("what the alert looked like")},
		{Meta: jira.Attachment{ID: "att-secret-comment-771", Filename: "secret-comment.txt", Author: carol}, Data: []byte("RESTRICTED_FILE_BYTES 1")},
		{Meta: jira.Attachment{ID: "att-secret-worklog-772", Filename: "secret-worklog.txt", Author: carol}, Data: []byte("RESTRICTED_FILE_BYTES 2")},
	}
	one.Changelogs = []jira.Changelog{
		{ID: "h1", Author: mia, Created: "2026-01-11T08:00:00.000+0000", Items: []jira.ChangeItem{{Field: "status", FromString: "Backlog", ToString: "To Do"}}},
		{ID: "h2", Author: mia, Created: "2026-01-11T14:00:00.000+0000", Items: []jira.ChangeItem{
			{Field: "Link", To: "OPS-3", ToString: "This issue relates to OPS-3"},
			{Field: "Epic Link", To: "770003", ToString: "OPS-3"},
			{Field: "Attachment", To: "att-secret-comment-771", ToString: "secret-comment.txt"},
			{Field: "Attachment", From: "att-secret-worklog-772", FromString: "secret-worklog.txt"},
			// What Jira keeps of an edited comment or work log does not say who may read it.
			{Field: "Comment", FromString: "RESTRICTED_REMARK", ToString: "RESTRICTED_REMARK"},
			{Field: "WorklogId", From: "w2", FromString: "w2"},
			{Field: "summary", FromString: "Alerts", ToString: "Set up alerts"},
		}},
	}
	f.AddIssue("OPS", one)

	two := m.issue("770002", "OPS-2", "Rotate certificates", moveTask, map[string]any{"status": moveDone, "resolutiondate": "2026-01-11T08:00:00.000+0000"})
	two.Comments = []jira.Comment{{ID: "c4", Author: carol, Body: m.raw("Done by hand this time", "", ""), Created: "2026-01-11T09:00:00.000+0000"}}
	two.Attachments = []jiratest.FakeAttachment{{Meta: jira.Attachment{ID: "att-spec-2", Filename: "spec.txt", Author: carol}, Data: []byte("how to rotate")}}
	f.AddIssue("OPS", two)

	three := m.issue("770003", "OPS-3", "RESTRICTED_TITLE", moveTask, map[string]any{
		"description": m.text("RESTRICTED_BODY", "", ""),
		"security":    map[string]any{"id": "sec-1", "name": "Private"},
	})
	three.Comments = []jira.Comment{{ID: "c5", Author: carol, Body: m.raw("RESTRICTED_REMARK", "", ""), Created: "2026-01-11T09:00:00.000+0000"}}
	three.Attachments = []jiratest.FakeAttachment{{Meta: jira.Attachment{ID: "att-restricted-773", Filename: "restricted-plan.txt", Author: carol}, Data: []byte("RESTRICTED_FILE_BYTES 3")}}
	three.Changelogs = []jira.Changelog{{ID: "h3", Author: carol, Created: "2026-01-11T08:00:00.000+0000", Items: []jira.ChangeItem{{Field: "summary", FromString: "RESTRICTED_HISTORY", ToString: "RESTRICTED_TITLE"}}}}
	f.AddIssue("OPS", three)

	four := m.issue("770004", "OPS-4", "Below what is left out", moveSubtask, map[string]any{"parent": restricted})
	four.Changelogs = []jira.Changelog{{ID: "h4", Author: mia, Created: "2026-01-11T08:00:00.000+0000", Items: []jira.ChangeItem{
		{Field: "Parent", FieldID: "parent", To: "770003", ToString: "OPS-3"},
		{Field: "priority", FromString: "Low", ToString: "Major"},
	}}}
	f.AddIssue("OPS", four)

	f.AddIssue("OPS", m.issue("770005", "OPS-5", "Below the alerts", moveSubtask, map[string]any{"parent": map[string]any{"id": "770001", "key": "OPS-1"}}))
}

// send does a request and keeps its answer.
func (m *jiraMove) send(headers map[string]string, method, path string, body any) (int, []byte) {
	ep := endpoint{method: method, url: prefix + path}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			m.w.t.Error(err)
		}
		ep.body, ep.kind = raw, "application/json"
	}
	code, out := m.w.call(ep, headers)
	// A file is what was stored, not an answer: it is read where it is looked through.
	if !strings.HasPrefix(path, "/files/") {
		_, _ = m.answers.Write([]byte(method + " " + path + " " + out + "\n"))
	}
	return code, []byte(out)
}

// do is a request of the owner in the browser that has to work.
func (m *jiraMove) do(method, path string, body, into any) []byte {
	return m.as(m.w.session("Olga"), method, path, body, into)
}

func (m *jiraMove) as(headers map[string]string, method, path string, body, into any) []byte {
	m.w.t.Helper()
	code, raw := m.send(headers, method, path, body)
	if code/100 != 2 {
		m.w.t.Fatalf("%s %s: %d %s", method, path, code, raw)
	}
	if into != nil {
		must(0, json.Unmarshal(raw, into))(m.w.t)
	}
	return raw
}

func (m *jiraMove) refused(headers map[string]string, method, path string, body any, status int, code string) string {
	m.w.t.Helper()
	got, raw := m.send(headers, method, path, body)
	if got != status || !strings.Contains(string(raw), `"`+code+`"`) {
		m.w.t.Errorf("%s %s: got %d %s, want %d %s", method, path, got, raw, status, code)
	}
	return string(raw)
}

// turns does the work of the background, one turn after the other, until none is left to do.
func (m *jiraMove) turns() {
	m.w.t.Helper()
	for range 100 {
		ran, err := m.w.s.RunNextImport(m.w.t.Context())
		if err != nil {
			m.w.t.Fatal(err)
		}
		if !ran {
			return
		}
	}
	m.w.t.Fatal("the import did not end within 100 turns")
}

func (m *jiraMove) run(id, state, reason string) moveRun {
	m.w.t.Helper()
	var run moveRun
	m.do("GET", "/imports/"+id, nil, &run)
	if run.State != state || run.StopReason != reason {
		m.w.t.Fatalf("the import is %s %q, want %s %q\n%s", run.State, run.StopReason, state, reason, m.logs.String())
	}
	return run
}

func (m *jiraMove) count(query string, args ...any) int {
	var n int
	if err := m.w.s.DB.Q().Get(m.w.t.Context(), &n, query, args...); err != nil {
		m.w.t.Error(err)
	}
	return n
}

// What Jira has of a kind is what came, what was there already, and what the differences name.
var moveDifferences = map[string][]string{
	"issues":       {"restricted_issues", "too_large_issues", "missing_issues", "issues_limit", "items_limit"},
	"comments":     {"restricted_comments"},
	"worklogs":     {"restricted_worklogs", "worklog_duration"},
	"links":        {"links_left_out", "cross_project_links_waiting"},
	"remote_links": {"remote_links_dropped"},
	"files":        {"restricted_files", "file_too_large", "file_missing", "file_refused", "file_failed"},
	"history":      {"history_line_too_large"},
}

// report checks that both sides of every row agree or that a difference says why not, and
// returns for each kind what Jira has and what was imported.
func (m *jiraMove) report(importID string) (rows map[string][2]int64, differences map[string]int64, out service.JiraImportReport) {
	m.w.t.Helper()
	m.do("GET", "/imports/"+importID+"/report", nil, &out)
	rows, differences = map[string][2]int64{}, map[string]int64{}
	for _, d := range out.Differences {
		differences[d.Kind] += d.Count
	}
	for _, row := range out.Rows {
		rows[row.Kind] = [2]int64{row.JiraCount, row.ImportedCount}
		var named int64
		for _, kind := range moveDifferences[row.Kind] {
			named += differences[kind]
		}
		if gap := row.JiraCount - row.ImportedCount - row.ExistingCount; gap != named {
			m.w.t.Errorf("%s: %d in Jira, %d imported, %d there already, but the differences name %d: %v",
				row.Kind, row.JiraCount, row.ImportedCount, row.ExistingCount, named, out.Differences)
		}
	}
	return rows, differences, out
}

func (m *jiraMove) wantRows(rows map[string][2]int64, want map[string][2]int64) {
	m.w.t.Helper()
	for kind, counts := range want {
		if rows[kind] != counts {
			m.w.t.Errorf("%s: %d in Jira and %d imported, want %d and %d", kind, rows[kind][0], rows[kind][1], counts[0], counts[1])
		}
	}
}

// unpacked is raw as a person would read it: what is inside a ZIP or a gzip file.
func (m *jiraMove) unpacked(raw []byte) string {
	t := m.w.t
	if len(raw) > 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		r, err := gzip.NewReader(bytes.NewReader(raw))
		must(r, err)(t)
		inside, err := io.ReadAll(r)
		return m.unpacked(must(inside, err)(t))
	}
	if len(raw) > 4 && string(raw[:2]) == "PK" {
		r, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		must(r, err)(t)
		var out strings.Builder
		for _, file := range r.File {
			part, err := file.Open()
			must(part, err)(t)
			inside, err := io.ReadAll(part)
			out.WriteString(file.Name + "\n" + m.unpacked(must(inside, err)(t)) + "\n")
			_ = part.Close()
		}
		return out.String()
	}
	return string(raw)
}

// file downloads a file as a person would, and returns its text.
func (m *jiraMove) file(id string) string {
	m.w.t.Helper()
	return m.unpacked(m.do("GET", "/files/"+id, nil, nil))
}

type moveFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// shown is everything of the new project that a member can get at, and history the text of the
// history files alone.
func (m *jiraMove) shown(projectID string, keys []string) (shown, history string) {
	t := m.w.t
	var all, parts strings.Builder
	get := func(path string, into any) { all.Write(m.do("GET", path, nil, into)) }

	get("/workspaces/"+m.w.ws+"/issues?project_id="+projectID, nil)
	get("/projects/"+projectID, nil)
	for _, key := range keys {
		var issue struct {
			ID    string     `json:"id"`
			Files []moveFile `json:"files"`
		}
		get("/issues/"+key, &issue)
		for _, part := range []string{"/comments", "/urls", "/time", "/history"} {
			get("/issues/"+issue.ID+part, nil)
		}
		for _, f := range issue.Files {
			all.WriteString(f.Name + "\n" + m.file(f.ID))
		}
	}
	for _, words := range []string{"RESTRICTED", "restricted-plan", "secret-comment", "OPS-3"} {
		get("/workspaces/"+m.w.ws+"/search?q="+url.QueryEscape(words), nil)
	}
	get("/workspaces/"+m.w.ws+"/activity", nil)

	var spaces []struct {
		ID        string  `json:"id"`
		ProjectID *string `json:"project_id"`
	}
	get("/workspaces/"+m.w.ws+"/spaces", &spaces)
	moved := false
	for _, space := range spaces {
		if space.ProjectID == nil || *space.ProjectID != projectID {
			continue
		}
		var pages []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}
		get("/spaces/"+space.ID+"/pages", &pages)
		for _, p := range pages {
			var page struct {
				Files []moveFile `json:"files"`
			}
			get("/pages/"+p.ID, &page)
			moved = moved || p.Title == "Moved from Jira"
			for _, f := range page.Files {
				text := m.file(f.ID)
				all.WriteString(f.Name + "\n" + text)
				if strings.HasSuffix(f.Name, ".jsonl.gz") {
					parts.WriteString(text)
				}
			}
		}
	}
	if !moved {
		t.Error("the project has no page Moved from Jira")
	}
	for _, format := range []string{"json", "markdown"} {
		all.WriteString(m.unpacked(m.do("GET", "/projects/"+projectID+"/export?format="+format, nil, nil)))
	}
	return all.String(), parts.String()
}

// noSecrets looks for what was restricted: in what the project shows, in its history file, in
// every answer of the API, in the log and in the whole database.
func (m *jiraMove) noSecrets(projectID string, keys []string) {
	t := m.w.t
	t.Helper()
	shown, history := m.shown(projectID, keys)
	if !strings.Contains(history, "Set up alerts") || !strings.Contains(history, `"priority"`) {
		t.Errorf("the history file lacks the changes of the imported issues:\n%s", history)
	}
	for place, text := range map[string]string{
		"the project": shown, "the history file": history, "an answer": m.answers.String(), "the log": m.logs.String(), "the database": m.w.data(),
	} {
		for _, secret := range moveSecrets {
			if strings.Contains(text, secret) {
				t.Errorf("%s is in %s", secret, place)
			}
		}
	}
	for _, secret := range moveHistorySecrets {
		if strings.Contains(history, secret) {
			t.Errorf("%s is in the history file:\n%s", secret, history)
		}
	}
	// The report and the notes name the keys of what was left out, the project does not.
	if strings.Contains(shown, "OPS-3") {
		t.Error("the key of the restricted issue is in the project")
	}
}

// noToken looks for the tokens of Jira, also encoded, in everything that was written or answered.
func (m *jiraMove) noToken(more ...string) {
	t := m.w.t
	t.Helper()
	places := map[string]string{"the database": m.w.data(), "the log": m.logs.String(), "an answer": m.answers.String()}
	for i, text := range more {
		places["what the project shows "+string(rune('a'+i))] = text
	}
	for _, token := range []string{moveToken, moveNextToken} {
		basic := []byte(m.fake.Email() + ":" + token)
		for _, form := range []string{
			token, url.QueryEscape(token), url.PathEscape(token),
			base64.StdEncoding.EncodeToString([]byte(token)), base64.URLEncoding.EncodeToString([]byte(token)),
			base64.StdEncoding.EncodeToString(basic), base64.URLEncoding.EncodeToString(basic),
		} {
			for place, text := range places {
				if strings.Contains(text, form) {
					t.Errorf("the token is in %s as %q", place, form)
				}
			}
		}
	}
}

func (m *jiraMove) requests(part string) (n int) {
	for _, call := range m.fake.Calls() {
		if strings.Contains(call.Path, part) {
			n++
		}
	}
	return n
}

func moveFromJira(m *jiraMove) {
	w, t := m.w, m.w.t
	owner := w.session("Olga")
	var mia string
	must(0, w.s.DB.Q().Get(t.Context(), &mia, `SELECT id FROM users WHERE email = 'mia@example.com'`))(t)
	w.sql(`UPDATE users SET email_verified_at = 100 WHERE id = ?`, mia)
	quiet := func() []int {
		return []int{m.count(`SELECT COUNT(*) FROM notifications`), m.count(`SELECT COUNT(*) FROM webhook_deliveries`), m.count(`SELECT COUNT(*) FROM agent_jobs`)}
	}
	before := quiet()

	// The guide: an address on plain http or in a private network has to be listed by whoever
	// runs Kura.
	connect := map[string]any{"kind": "jira_cloud", "address": m.fake.BaseURL(), "account": m.fake.Email(), "token": moveToken}
	if m.kind == jira.KindServer {
		connect = map[string]any{"kind": "jira_server", "address": m.fake.BaseURL(), "token": moveToken}
	}
	connections := "/workspaces/" + w.ws + "/import-connections"
	if why := m.refused(owner, "POST", connections, connect, 422, "invalid"); !strings.Contains(why, "KURA_IMPORT_PRIVATE_HOSTS") {
		t.Errorf("the refusal names no setting: %s", why)
	}
	w.s.Cfg.ImportPrivateHosts = []string{m.host}

	// Connect, choose the project, run the check.
	var conn struct {
		ID       string `json:"id"`
		HasToken bool   `json:"has_token"`
	}
	m.do("POST", connections, connect, &conn)
	var projects []service.ImportSourceProject
	m.do("GET", "/import-connections/"+conn.ID+"/projects", nil, &projects)
	if len(projects) != 1 || projects[0].Key != "OPS" {
		t.Fatalf("the projects are %+v", projects)
	}
	var sealed string
	must(0, w.s.DB.Q().Get(t.Context(), &sealed, `SELECT token FROM import_connections WHERE id = ?`, conn.ID))(t)
	if sealed == "" || strings.Contains(sealed, moveToken) {
		t.Error("the token is not sealed")
	}
	m.noToken()

	var dry moveRun
	m.do("POST", "/import-connections/"+conn.ID+"/check", map[string]any{"source_key": "OPS"}, &dry)
	m.turns()
	checked := m.run(dry.ID, "done", "")
	if d := checked.DryRun; d == nil || !d.Ready || d.Counts.Issues != 5 || d.Counts.Restricted != 1 {
		t.Fatalf("the check found %+v", checked.DryRun)
	}
	if n := m.count(`SELECT COUNT(*) FROM projects WHERE key = 'OPS'`); n != 0 {
		t.Fatal("the check made a project")
	}

	// Read what it found, change what is wanted, save the mapping. People are matched by hand.
	m.do("PATCH", "/imports/"+dry.ID+"/mapping", map[string]any{
		"priorities": map[string]string{"Major": "high"}, "credit_others": true,
		"people": map[string]any{"u-mia": map[string]any{"user_id": mia, "add_to_project": true}},
	}, nil)

	// Start, and stop in the middle: when the second page of issues is asked for, the first one
	// is written.
	var run moveRun
	m.do("POST", "/imports/"+dry.ID+"/start", map[string]any{}, &run)
	m.then(func(r *http.Request) bool {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/search/jql") && !strings.HasSuffix(r.URL.Path, "/api/2/search") ||
			m.count(`SELECT COUNT(*) FROM issues i JOIN projects p ON p.id = i.project_id WHERE p.key = 'OPS'`) == 0 {
			return false
		}
		if code, raw := m.send(owner, "POST", "/imports/"+run.ID+"/stop", map[string]any{}); code/100 != 2 {
			t.Errorf("stop: %d %s", code, raw)
		}
		return true
	})
	m.turns()
	m.run(run.ID, "stopped", "user")
	if n := m.count(`SELECT COUNT(*) FROM issues i JOIN projects p ON p.id = i.project_id WHERE p.key = 'OPS'`); n == 0 || n >= 4 {
		t.Fatalf("stopped in the middle, %d issues are here", n)
	}
	// Who left the screen finds the import again.
	var listed []moveRun
	m.do("GET", "/workspaces/"+w.ws+"/imports", nil, &listed)
	if !slices.ContainsFunc(listed, func(x moveRun) bool { return x.ID == run.ID && x.State == "stopped" }) {
		t.Errorf("the list lacks the stopped import: %+v", listed)
	}

	// Resume. Jira refuses the token at the first file: send a new one, then resume.
	m.then(func(r *http.Request) bool {
		if !strings.Contains(r.URL.Path, "/attachment/") {
			return false
		}
		m.fake.SetAuth(m.fake.Email(), moveNextToken)
		return true
	})
	m.do("POST", "/imports/"+run.ID+"/resume", map[string]any{}, nil)
	m.turns()
	m.run(run.ID, "stopped", "auth_failed")
	m.noToken()
	m.do("PUT", "/import-connections/"+conn.ID+"/token", map[string]any{"token": moveNextToken}, nil)
	m.do("POST", "/imports/"+run.ID+"/resume", map[string]any{}, nil)
	m.turns()
	done := m.run(run.ID, "done", "")
	trial := *done.ProjectID

	// The report compares both sides and names every difference.
	rows, differences, report := m.report(run.ID)
	m.wantRows(rows, map[string][2]int64{
		"issues": {5, 4}, "comments": {4, 3}, "worklogs": {2, 1}, "links": {2, 1}, "remote_links": {1, 1}, "files": {4, 2},
		"history": {3, 3},
	})
	// Six items of the history of the first issue and one of the fourth could name what was left out.
	if report.SecondRun || !slices.Equal(report.RestrictedIssueKeys, []string{"OPS-3"}) || differences["subtasks_promoted"] != 1 || differences["parent_left_out"] != 0 ||
		differences["history_items_left_out"] != 7 {
		t.Errorf("the report is %+v", report)
	}
	// No copies after the two stops.
	m.wantInProject(trial, map[string]int{"issues": 4, "comments": 3, "time": 1, "files": 2, "links": 1, "urls": 1})
	// A file that is here was fetched once, the one that Jira refused twice, a restricted one never.
	if n := m.requests("/attachment/"); n != 3 {
		t.Errorf("%d requests for files, want 3", n)
	}
	for _, id := range []string{"att-secret-comment-771", "att-secret-worklog-772", "att-restricted-773"} {
		if m.requests("/"+id) != 0 {
			t.Errorf("the restricted file %s was fetched", id)
		}
	}
	// The choices of the mapping and of the people hold. Issues count as written outside.
	if m.count(`SELECT COUNT(*) FROM issues WHERE project_id = ? AND priority = 'high' AND outside`, trial) != 4 ||
		m.count(`SELECT COUNT(*) FROM project_members WHERE project_id = ? AND user_id = ?`, trial, mia) != 1 ||
		m.count(`SELECT COUNT(*) FROM comments c JOIN issues i ON i.id = c.issue_id WHERE i.project_id = ? AND c.author_id = ?`, trial, mia) != 1 {
		t.Error("the choices of the mapping did not hold")
	}
	if after := quiet(); !slices.Equal(after, before) {
		t.Errorf("notifications, webhooks and jobs were %v and are %v", before, after)
	}
	keys := []string{"OPS-1", "OPS-2", "OPS-4", "OPS-5"}
	m.refused(owner, "GET", "/issues/OPS-3", nil, 404, "not_found")
	m.noSecrets(trial, keys)

	// The token is deleted once every check and import of the connection is done.
	if m.count(`SELECT COUNT(*) FROM import_connections WHERE token IS NOT NULL`) != 0 {
		t.Error("the token stayed")
	}
	shown, history := m.shown(trial, keys)
	m.noToken(shown, history)

	// Try it, then move for good. Work went on: in Jira and in Kura.
	var rotate struct {
		ID string `json:"id"`
	}
	m.do("GET", "/issues/OPS-2", nil, &rotate)
	m.do("DELETE", "/issues/"+rotate.ID, nil, nil)
	m.fake.UpdateIssue("OPS-1", func(issue *jiratest.FakeIssue) {
		issue.Fields["summary"] = "Set up alerts again"
		issue.Fields["updated"] = "2026-02-01T08:00:00.000+0000"
		issue.Comments = append(issue.Comments, jira.Comment{ID: "c6", Body: m.raw("Said after the trial", "", ""), Created: "2026-02-01T08:00:00.000+0000"})
	})
	m.fake.AddIssue("OPS", m.issue("770006", "OPS-6", "Found after the trial", moveTask, nil))

	// Run again needs a new token, and adds only what is new.
	m.refused(owner, "POST", "/imports/"+run.ID+"/start", map[string]any{}, 409, "import_token_missing")
	m.do("PUT", "/import-connections/"+conn.ID+"/token", map[string]any{"token": moveNextToken}, nil)
	var again moveRun
	m.do("POST", "/imports/"+run.ID+"/start", map[string]any{}, &again)
	m.turns()
	if second := m.run(again.ID, "done", ""); second.ProjectID == nil || *second.ProjectID != trial {
		t.Fatalf("run again went to %v", second.ProjectID)
	}
	rows, differences, report = m.report(again.ID)
	m.wantRows(rows, map[string][2]int64{"issues": {6, 1}})
	if !report.SecondRun || differences["issue_changed_since"] != 1 || differences["deleted_here"] != 1 {
		t.Errorf("the second report is %+v", report)
	}
	if m.count(`SELECT COUNT(*) FROM issues WHERE project_id = ? AND title = 'Set up alerts'`, trial) != 1 ||
		m.count(`SELECT COUNT(*) FROM issues WHERE project_id = ? AND deleted_at IS NOT NULL`, trial) != 1 {
		t.Error("the second run changed an issue or brought back a deleted one")
	}
	// OPS-6 came, the deleted OPS-2 is not counted, nor is its comment.
	m.wantInProject(trial, map[string]int{"issues": 4, "comments": 2, "time": 1, "links": 1, "urls": 1})

	// For the final move delete the trial for good, which frees its key, and check and import
	// again. Somebody who manages the workspace says that only our own people wrote.
	m.do("DELETE", "/projects/"+trial, nil, nil)
	m.do("PUT", "/import-connections/"+conn.ID+"/token", map[string]any{"token": moveNextToken}, nil)
	var finalCheck, final moveRun
	m.do("POST", "/import-connections/"+conn.ID+"/check", map[string]any{"source_key": "OPS"}, &finalCheck)
	m.turns()
	if d := m.run(finalCheck.ID, "done", "").DryRun; d == nil || !d.Ready || !d.KeyOK || len(d.Refused) != 0 {
		t.Fatalf("the key of the deleted trial is not free: %+v", d)
	}
	m.do("PATCH", "/imports/"+finalCheck.ID+"/mapping", map[string]any{"outside": false}, nil)
	m.do("POST", "/imports/"+finalCheck.ID+"/start", map[string]any{}, &final)
	m.turns()
	project := *m.run(final.ID, "done", "").ProjectID
	rows, _, _ = m.report(final.ID)
	m.wantRows(rows, map[string][2]int64{"issues": {6, 5}, "comments": {5, 4}, "files": {4, 2}})
	m.wantInProject(project, map[string]int{"issues": 5, "comments": 4, "time": 1, "files": 2, "links": 1, "urls": 1})
	if m.count(`SELECT COUNT(*) FROM issues WHERE project_id = ? AND title = 'Set up alerts again'`, project) != 1 ||
		m.count(`SELECT COUNT(*) FROM issues WHERE project_id = ? AND outside`, project) != 0 {
		t.Error("the final move lacks the change, or marks issues as from outside")
	}

	// After the move: add the others, and remove the connection.
	m.do("PUT", "/projects/"+project+"/members/"+mia, map[string]any{"role": "member"}, nil)
	m.noSecrets(project, []string{"OPS-1", "OPS-2", "OPS-4", "OPS-5", "OPS-6"})
	if m.count(`SELECT COUNT(*) FROM import_connections WHERE token IS NOT NULL`) != 0 {
		t.Error("the token stayed")
	}
	agents := m.withAgentKey(connect)
	for _, id := range []string{conn.ID, agents} {
		m.do("DELETE", "/import-connections/"+id, nil, nil)
	}
	// The one connection left is the one that every test world begins with.
	if m.count(`SELECT COUNT(*) FROM import_connections WHERE id <> ?`, w.ids["import-connections"]) != 0 {
		t.Error("a connection, and with it a token, stayed")
	}
	shown, history = m.shown(project, []string{"OPS-1", "OPS-2", "OPS-4", "OPS-5", "OPS-6"})
	m.noToken(shown, history)
}

// wantInProject counts what is in a project and not deleted.
func (m *jiraMove) wantInProject(project string, want map[string]int) {
	m.w.t.Helper()
	queries := map[string]string{
		"issues":   `SELECT COUNT(*) FROM issues i WHERE i.project_id = ? AND i.deleted_at IS NULL`,
		"comments": `SELECT COUNT(*) FROM comments c JOIN issues i ON i.id = c.issue_id WHERE i.project_id = ? AND i.deleted_at IS NULL`,
		"time":     `SELECT COUNT(*) FROM time_entries x JOIN issues i ON i.id = x.issue_id WHERE i.project_id = ? AND i.deleted_at IS NULL`,
		"files":    `SELECT COUNT(*) FROM files f JOIN issues i ON i.id = f.issue_id WHERE i.project_id = ? AND i.deleted_at IS NULL`,
		"links":    `SELECT COUNT(*) FROM issue_links x JOIN issues i ON i.id = x.source_id WHERE i.project_id = ? AND i.deleted_at IS NULL`,
		"urls":     `SELECT COUNT(*) FROM issue_urls x JOIN issues i ON i.id = x.issue_id WHERE i.project_id = ? AND i.deleted_at IS NULL`,
	}
	for kind, n := range want {
		if got := m.count(queries[kind], project); got != n {
			m.w.t.Errorf("%d %s in the project, want %d", got, kind, n)
		}
	}
}

// The guide, with an agent: a connection of its own, made with its key and the token from a
// file, and nothing that only a person in the browser may choose. It returns the connection.
func (m *jiraMove) withAgentKey(connect map[string]any) string {
	w, t := m.w, m.w.t
	ctx := t.Context()
	bot := must(w.s.CreateAgent(ctx, w.owner, w.ws, "Mover"))(t)
	_, token, err := w.s.CreateAPIKey(ctx, w.owner, service.APIKeyInput{UserID: bot.User.ID, Name: "Key of Mover", Scopes: []string{"read", "write"}})
	key := map[string]string{"Authorization": "Bearer " + must(token, err)(t)}
	connect["token"] = moveNextToken
	var conn, check struct {
		ID string `json:"id"`
	}
	m.as(key, "POST", "/workspaces/"+w.ws+"/import-connections", connect, &conn)
	var mine []struct {
		ID string `json:"id"`
	}
	m.as(key, "GET", "/workspaces/"+w.ws+"/import-connections", nil, &mine)
	if len(mine) != 1 || mine[0].ID != conn.ID {
		t.Errorf("the agent sees the connections %+v", mine)
	}
	m.as(key, "POST", "/import-connections/"+conn.ID+"/check", map[string]any{"source_key": "OPS"}, &check)
	m.turns()
	m.run(check.ID, "done", "")
	m.refused(key, "PATCH", "/imports/"+check.ID+"/mapping", map[string]any{"outside": false}, 403, "session_required")
	m.refused(key, "PATCH", "/imports/"+check.ID+"/mapping", map[string]any{"credit_others": true}, 403, "session_required")
	return conn.ID
}

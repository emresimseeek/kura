package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/gzip"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/jira/jiratest"
)

// tinyPNG is a valid 1x1 PNG so content sniffing classifies it as image/png.
var tinyPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

func jiraMediaBody(kind jira.Kind, textBefore, filename, attID, textAfter string) any {
	if kind == jira.KindCloud {
		return map[string]any{
			"type":    "doc",
			"version": 1,
			"content": []any{
				map[string]any{
					"type": "paragraph",
					"content": []any{
						map[string]any{"type": "text", "text": textBefore},
						map[string]any{
							"type": "mediaInline",
							"attrs": map[string]any{
								"type": "file",
								"id":   attID,
								"alt":  filename,
							},
						},
						map[string]any{"type": "text", "text": textAfter},
					},
				},
			},
		}
	}
	return textBefore + "[^" + filename + "]" + textAfter
}

func jiraCodeAndPlaceholderBody(kind jira.Kind, filename, attID string) any {
	if kind == jira.KindCloud {
		return map[string]any{
			"type":    "doc",
			"version": 1,
			"content": []any{
				map[string]any{
					"type": "paragraph",
					"content": []any{
						map[string]any{"type": "text", "text": "Inline: "},
						map[string]any{
							"type":  "mediaInline",
							"attrs": map[string]any{"type": "file", "id": attID, "alt": filename},
						},
						map[string]any{"type": "text", "text": " code: "},
						map[string]any{
							"type":  "text",
							"text":  jira.EscapeFilePlaceholder(filename),
							"marks": []any{map[string]any{"type": "code"}},
						},
					},
				},
				map[string]any{
					"type":    "codeBlock",
					"content": []any{map[string]any{"type": "text", "text": jira.EscapeFilePlaceholder(filename)}},
				},
			},
		}
	}
	return "Inline: !" + filename + "! code: {{" + jira.EscapeFilePlaceholder(filename) + "}}\n\n{code}\n" + jira.EscapeFilePlaceholder(filename) + "\n{code}"
}

func readGzipLines(t *testing.T, e *env, f File) ([]string, string) {
	t.Helper()
	rc, err := e.Files.Open(t.Context(), f.SHA256)
	if err != nil {
		t.Fatalf("open blob %s (%s): %v", f.Name, f.SHA256, err)
	}
	defer rc.Close()
	gz, err := gzip.NewReader(rc)
	if err != nil {
		t.Fatalf("gzip reader %s: %v", f.Name, err)
	}
	defer gz.Close()
	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("read gzip %s: %v", f.Name, err)
	}
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan gzip lines %s: %v", f.Name, err)
	}
	return lines, string(raw)
}

func countAttachmentDownloads(calls []jiratest.Call) int {
	n := 0
	for _, c := range calls {
		if strings.Contains(c.Path, "/attachment/content/") || strings.Contains(c.Path, "/secure/attachment/") {
			n++
		}
	}
	return n
}

func TestJiraImportFilesAndHistoryBothKindsAndDatabases(t *testing.T) {
	for _, kind := range []jira.Kind{jira.KindCloud, jira.KindServer} {
		t.Run(string(kind), func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				e.Cfg.MaxUploadBytes = 4096

				alice := e.join("Alice", "member")
				e.sql(`UPDATE users SET email = 'alice@example.com', email_verified_at = 100 WHERE id = ?`, alice.UserID)

				_, _, hookErr := e.CreateWebhook(ctx, e.admin(), e.ws.ID, WebhookInput{
					Name: ptr("Hook"), URL: ptr("http://127.0.0.1:9/"), EventKinds: &[]string{"issue.created", "page.published", "page.updated"},
				})
				e.ok(hookErr)
				notifBefore := e.count(`SELECT COUNT(*) FROM notifications`)
				hookBefore := e.count(`SELECT COUNT(*) FROM webhook_deliveries`)
				jobBefore := e.count(`SELECT COUNT(*) FROM agent_jobs`)

				srcKey := "FILES"
				fake := jiraRunFixture(kind, srcKey, "Files Project")
				e.jiraHTTP = fake.Client()

				taskType := jira.IssueType{ID: "2", Name: "Task"}
				stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
				stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
				fake.SetIssueTypes(srcKey, []jira.IssueType{taskType})
				fake.SetStatuses(srcKey, []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})

				uAlice := &jira.User{AccountID: "u-alice", DisplayName: "Alice Jira", EmailAddress: strPtr("alice@example.com")}
				uCarol := &jira.User{AccountID: "u-carol", DisplayName: "Carol Ext", EmailAddress: strPtr("carol.hidden@example.com")}

				specName := "my_note [1].txt"
				wantSpecMDLabel := `my\_note \[1\].txt`
				if kind == jira.KindServer {
					specName = "my_note (1).txt"
					wantSpecMDLabel = `my\_note (1).txt`
				}
				atts1 := []jiratest.FakeAttachment{
					{Meta: jira.Attachment{ID: "a-img", Filename: "shot.png", Author: uAlice, Created: "2026-01-11T09:30:00.000+0000"}, Data: tinyPNG},
					{Meta: jira.Attachment{ID: "a-spec", Filename: specName, Author: uCarol, Created: "2026-01-12T10:00:00.000+0000"}, Data: []byte("spec content")},
					{Meta: jira.Attachment{ID: "a-dup1", Filename: "dup.txt", Author: uAlice, Created: "2026-01-12T11:00:00.000+0000"}, Data: []byte("dup one")},
					{Meta: jira.Attachment{ID: "a-dup2", Filename: "dup.txt", Author: uAlice, Created: "2026-01-12T11:05:00.000+0000"}, Data: []byte("dup two")},
					// Restricted-only file: only referenced in a comment with visibility.
					{Meta: jira.Attachment{ID: "a-secret", Filename: "secret.txt", Author: uCarol, Created: "2026-01-12T12:00:00.000+0000"}, Data: []byte("SECRET_ATTACHMENT_BYTES")},
					// Too large (> 4096 bytes).
					{Meta: jira.Attachment{ID: "a-big", Filename: "huge.bin", Size: 9000, Author: uAlice, Created: "2026-01-12T12:10:00.000+0000"}, Data: bytes.Repeat([]byte("X"), 9000)},
					// Missing (404 on download): registered without body via custom transport below.
					{Meta: jira.Attachment{ID: "a-gone", Filename: "gone.txt", Size: 120, Author: uAlice, Created: "2026-01-12T12:20:00.000+0000"}, Data: []byte("gone")},
				}
				if kind == jira.KindServer {
					// Content URL on a different host must be refused before sending auth.
					atts1 = append(atts1,
						jiratest.FakeAttachment{Meta: jira.Attachment{ID: "a-evil", Filename: "evil.txt", Size: 42, Content: "https://evil.example.com/secure/attachment/a-evil/evil.txt"}, Data: []byte("evil")},
						jiratest.FakeAttachment{Meta: jira.Attachment{ID: "a-pref", Filename: "prefix.txt", Size: 43, Content: fake.BaseURL() + "-other/secure/attachment/a-pref/prefix.txt"}, Data: []byte("prefix")},
					)
				}

				// On Cloud, make restricted comment match a-secret by filename only (no unmatched UUID)
				// so visible/unreferenced attachments stay kept while a-secret is dropped.
				var resCommentBody json.RawMessage
				var visCommentBody json.RawMessage
				if kind == jira.KindCloud {
					resCommentBody = mustJSONRaw(map[string]any{
						"type": "doc", "version": 1,
						"content": []any{map[string]any{"type": "paragraph", "content": []any{
							map[string]any{"type": "mediaInline", "attrs": map[string]any{"type": "file", "id": "a-secret", "alt": "secret.txt"}},
						}}},
					})
					visCommentBody = mustJSONRaw(jiraMediaBody(kind, "See ", specName, "a-spec", " and dup.txt"))
				} else {
					resCommentBody = mustJSONRaw("Secret file: [^secret.txt]")
					visCommentBody = mustJSONRaw(jiraMediaBody(kind, "See ", specName, "a-spec", " and [^dup.txt]"))
				}

				visDesc := jiraCodeAndPlaceholderBody(kind, "shot.png", "a-img")

				fake.AddIssue(srcKey, jiratest.FakeIssue{
					ID: "1001", Key: srcKey + "-1",
					Fields: map[string]any{
						"summary":     "Issue with files",
						"description": visDesc,
						"issuetype":   taskType,
						"status":      stTodo,
						"reporter":    uAlice,
						"created":     "2026-01-10T08:00:00.000+0000",
						"updated":     "2026-01-12T13:00:00.000+0000",
					},
					Attachments: atts1,
					Comments: []jira.Comment{
						{ID: "c-vis", Author: uAlice, Body: visCommentBody, Created: "2026-01-12T12:30:00.000+0000"},
						{ID: "c-res", Author: uCarol, Body: resCommentBody, Visibility: &jira.Visibility{Type: "role", Value: "Admin"}, Created: "2026-01-12T12:35:00.000+0000"},
					},
					Changelogs: []jira.Changelog{
						{
							ID:      "cl-1",
							Author:  &jira.User{AccountID: "u-alice", DisplayName: "Alice alice@example.com", Name: "alice@example.com", EmailAddress: strPtr("alice@example.com"), Active: true},
							Created: "2026-01-11T08:00:00.000+0000",
							Items: []jira.ChangeItem{
								{Field: "status", FromString: "Open", ToString: "In Progress"},
								{Field: "assignee", FromString: "carol.hidden@example.com", ToString: "alice@example.com"},
							},
						},
					},
				})

				// Restricted issue: neither its attachment nor its history may appear anywhere.
				fake.AddIssue(srcKey, jiratest.FakeIssue{
					ID: "1002", Key: srcKey + "-2",
					Fields: map[string]any{
						"summary":   "SECRET_ISSUE_TITLE",
						"issuetype": taskType,
						"status":    stDone,
						"security":  map[string]any{"id": "sec-1", "name": "Private"},
						"created":   "2026-01-10T09:00:00.000+0000",
						"updated":   "2026-01-10T09:00:00.000+0000",
					},
					Attachments: []jiratest.FakeAttachment{
						{Meta: jira.Attachment{ID: "a-res-iss", Filename: "restricted-issue.txt"}, Data: []byte("TOP_SECRET")},
					},
					Changelogs: []jira.Changelog{
						{
							ID:      "cl-secret",
							Author:  uCarol,
							Created: "2026-01-10T10:00:00.000+0000",
							Items:   []jira.ChangeItem{{Field: "summary", FromString: "SECRET_HISTORY_MARKER", ToString: "SECRET_ISSUE_TITLE"}},
						},
					},
				})

				// Wrap fake client to answer 404 for a-gone.
				baseClient := fake.Client()
				e.jiraHTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if strings.Contains(r.URL.Path, "a-gone") {
						return &http.Response{
							StatusCode: http.StatusNotFound,
							Header:     http.Header{"Content-Type": {"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"errorMessages":["gone"]}`)),
						}, nil
					}
					return baseClient.Transport.RoundTrip(r)
				})}

				var connIn ImportConnectionInput
				if kind == jira.KindCloud {
					connIn = ImportConnectionInput{Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token()}
				} else {
					connIn = ImportConnectionInput{Kind: ImportSourceJiraServer, Address: fake.BaseURL(), Token: fake.Token()}
				}
				conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, connIn))(t)
				dry := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: srcKey}))(t)
				runImportToEnd(t, e)
				imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
				runImportToEnd(t, e)

				imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
				if imp.State != ImportStateDone || imp.ProjectID == nil {
					t.Fatalf("import failed: state=%s stop=%s", imp.State, imp.StopReason)
				}
				pid := *imp.ProjectID

				// Verify kept attachments (shot.png, my_note [1].txt, 2x dup.txt) saved with date & author.
				var is1ID, desc1 string
				e.ok(e.DB.Q().Get(ctx, &is1ID, `SELECT id FROM issues WHERE project_id = ? AND number = 1`, pid))
				e.ok(e.DB.Q().Get(ctx, &desc1, `SELECT description FROM issues WHERE id = ?`, is1ID))
				var issFiles []File
				e.ok(e.DB.Q().Select(ctx, &issFiles, `SELECT * FROM files WHERE issue_id = ? ORDER BY name, id`, is1ID))
				if len(issFiles) != 4 {
					t.Fatalf("got %d issue files, want 4: %+v", len(issFiles), issFiles)
				}
				fileByName := map[string]File{}
				for _, f := range issFiles {
					fileByName[f.Name] = f
				}
				shot := fileByName["shot.png"]
				wantShotAt, _ := jira.ParseJiraTime("2026-01-11T09:30:00.000+0000")
				if shot.MimeType != "image/png" || deref(shot.UploadedBy) != alice.UserID || shot.CreatedAt != wantShotAt {
					t.Fatalf("unexpected shot.png metadata: %+v (want uploaded_by=%s created_at=%d)", shot, alice.UserID, wantShotAt)
				}
				spec := fileByName[specName]
				if spec.UploadedBy != nil {
					t.Fatalf("uncredited attachment author should be nil, got %v", *spec.UploadedBy)
				}
				// Secret-only and restricted-issue files were never stored.
				for _, f := range issFiles {
					if f.Name == "secret.txt" || f.Name == "restricted-issue.txt" || f.Name == "huge.bin" || f.Name == "gone.txt" || f.Name == "evil.txt" || f.Name == "prefix.txt" {
						t.Fatalf("unexpected file stored: %s", f.Name)
					}
				}

				// Description: inline shot.png rewritten to image Markdown, code/fenced placeholders preserved!
				wantShotMD := "![shot.png](/api/v1/files/" + shot.ID + ")"
				if !strings.Contains(desc1, wantShotMD) {
					t.Fatalf("expected %q in description, got:\n%s", wantShotMD, desc1)
				}
				if strings.Count(desc1, jira.EscapeFilePlaceholder("shot.png")) != 2 {
					t.Fatalf("expected both code placeholders preserved (count=2), got description:\n%s", desc1)
				}

				// Visible comment: my_note [1].txt rewritten to link Markdown; dup.txt left as placeholder!
				var visBody string
				e.ok(e.DB.Q().Get(ctx, &visBody, `SELECT body FROM comments WHERE issue_id = ?`, is1ID))
				wantSpecMD := "[" + wantSpecMDLabel + "](/api/v1/files/" + spec.ID + ")"
				if !strings.Contains(visBody, wantSpecMD) {
					t.Fatalf("expected %q in comment body, got: %q", wantSpecMD, visBody)
				}
				if strings.Contains(visBody, "](/api/v1/files/"+fileByName["dup.txt"].ID+")") {
					t.Fatalf("ambiguous dup.txt placeholder must not be rewritten, got: %q", visBody)
				}

				// Report rows and notes contain name and size for skipped files.
				rep := must(e.ImportReportView(ctx, e.owner, imp.ID))(t)
				rowByKind := map[string]JiraReportRow{}
				for _, r := range rep.Rows {
					rowByKind[r.Kind] = r
				}
				wantRefused := int64(0)
				if kind == jira.KindServer {
					wantRefused = 2
				}
				wantSkipped := int64(1) + 1 + 1 + wantRefused // secret + big + gone + refused
				if rowByKind["files"].ImportedCount != 4 || rowByKind["files"].SkippedCount != wantSkipped {
					t.Fatalf("unexpected files report row: %+v", rowByKind["files"])
				}
				if rep.NoteCounts["file_too_large"] != 1 || rep.NoteCounts["file_missing"] != 1 || rep.NoteCounts["file_refused"] != wantRefused {
					t.Fatalf("unexpected file note counts: %+v", rep.NoteCounts)
				}
				bigNotes := must(e.ImportNotes(ctx, e.owner, imp.ID, "file_too_large", 10, ""))(t)
				if len(bigNotes) != 1 || !strings.Contains(bigNotes[0].Detail, "huge.bin") || !strings.Contains(bigNotes[0].Detail, "9000") {
					t.Fatalf("expected file_too_large note with name and size, got %+v", bigNotes)
				}
				goneNotes := must(e.ImportNotes(ctx, e.owner, imp.ID, "file_missing", 10, ""))(t)
				if len(goneNotes) != 1 || !strings.Contains(goneNotes[0].Detail, "gone.txt") || !strings.Contains(goneNotes[0].Detail, "120") {
					t.Fatalf("expected file_missing note with name and size, got %+v", goneNotes)
				}
				if kind == jira.KindServer {
					refNotes := must(e.ImportNotes(ctx, e.owner, imp.ID, "file_refused", 10, ""))(t)
					if len(refNotes) != 2 {
						t.Fatalf("expected 2 file_refused notes, got %+v", refNotes)
					}
					for _, rn := range refNotes {
						if strings.Contains(rn.Detail, "evil.example.com") || strings.Contains(rn.Detail, "-other") {
							t.Fatalf("file_refused note must not leak target URL: %+v", rn)
						}
					}
				}

				// "Moved from Jira" wiki page: counts only (no restricted key/title/email/token) + history file link.
				var page struct {
					ID   string `db:"id"`
					Body string `db:"body"`
				}
				e.ok(e.DB.Q().Get(ctx, &page, `SELECT p.id, p.body FROM pages p JOIN spaces s ON s.id = p.space_id WHERE s.project_id = ? AND p.title = ?`, pid, jiraMovedFromJiraTitle))
				for _, forbidden := range []string{srcKey + "-2", "SECRET_ISSUE_TITLE", "SECRET_HISTORY_MARKER", "alice@example.com", "carol.hidden@example.com", fake.Token()} {
					if strings.Contains(page.Body, forbidden) {
						t.Fatalf("Moved from Jira page leaked %q:\n%s", forbidden, page.Body)
					}
				}
				var histFiles []File
				e.ok(e.DB.Q().Select(ctx, &histFiles, `SELECT * FROM files WHERE page_id = ? ORDER BY name`, page.ID))
				if len(histFiles) != 1 {
					t.Fatalf("expected 1 history file on wiki page, got %d", len(histFiles))
				}
				lines, rawHist := readGzipLines(t, e, histFiles[0])
				if len(lines) != 1 {
					t.Fatalf("expected 1 changelog line, got %d: %q", len(lines), rawHist)
				}
				if !strings.Contains(page.Body, filesPath+histFiles[0].ID) {
					t.Fatalf("expected wiki page to link history file %s:\n%s", filesPath+histFiles[0].ID, page.Body)
				}
				for _, forbidden := range []string{"SECRET_HISTORY_MARKER", "SECRET_ISSUE_TITLE", srcKey + "-2", "alice@example.com", "carol.hidden@example.com", fake.Token()} {
					if strings.Contains(rawHist, forbidden) {
						t.Fatalf("history file leaked %q: %s", forbidden, rawHist)
					}
				}
				var parsedLine jiraHistoryLine
				if err := json.Unmarshal([]byte(lines[0]), &parsedLine); err != nil {
					t.Fatalf("invalid history JSON line: %v", err)
				}
				if parsedLine.IssueKey != srcKey+"-1" || parsedLine.ChangelogID != "cl-1" {
					t.Fatalf("unexpected history line: %+v", parsedLine)
				}

				// Zero notifications, webhooks, automations, or agent jobs fired.
				if e.count(`SELECT COUNT(*) FROM notifications`) != notifBefore ||
					e.count(`SELECT COUNT(*) FROM webhook_deliveries`) != hookBefore ||
					e.count(`SELECT COUNT(*) FROM agent_jobs`) != jobBefore ||
					e.count(`SELECT COUNT(*) FROM automation_runs`) != 0 {
					t.Fatal("file/history import unexpectedly triggered notifications, webhooks, automations, or agent jobs")
				}

				assertNoTempFiles(t, e.Cfg.FilesDir())

				// Second run with no changes fetches ZERO files again and creates no duplicates.
				fake.ResetCalls()
				must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, fake.Token()))(t)
				imp2 := must(e.StartImport(ctx, e.owner, imp.ID, JiraStartInput{}))(t)
				runImportToEnd(t, e)
				imp2 = must(e.ImportRunView(ctx, e.owner, imp2.ID))(t)
				if imp2.State != ImportStateDone {
					t.Fatalf("second run failed: %s", imp2.StopReason)
				}
				if dlCount := countAttachmentDownloads(fake.Calls()); dlCount != 0 {
					t.Fatalf("second run fetched %d attachment(s), want 0", dlCount)
				}
				if e.count(`SELECT COUNT(*) FROM files WHERE issue_id = ?`, is1ID) != 4 {
					t.Fatal("second run duplicated issue files")
				}
				if e.count(`SELECT COUNT(*) FROM pages p JOIN spaces s ON s.id = p.space_id WHERE s.project_id = ? AND p.title = ?`, pid, jiraMovedFromJiraTitle) != 1 {
					t.Fatal("second run duplicated Moved from Jira page")
				}
				if e.count(`SELECT COUNT(*) FROM files WHERE page_id = ?`, page.ID) != 1 {
					t.Fatal("second run duplicated history file")
				}

				// Third run adds a new issue with a new file and history: fetches ONLY the new file and appends part 2.
				fake.AddIssue(srcKey, jiratest.FakeIssue{
					ID: "1003", Key: srcKey + "-3",
					Fields: map[string]any{
						"summary":   "New issue",
						"issuetype": taskType,
						"status":    stTodo,
						"created":   "2026-01-20T08:00:00.000+0000",
						"updated":   "2026-01-20T08:00:00.000+0000",
					},
					Attachments: []jiratest.FakeAttachment{
						{Meta: jira.Attachment{ID: "a-new", Filename: "new.txt"}, Data: []byte("new bytes")},
					},
					Changelogs: []jira.Changelog{
						{ID: "cl-3", Created: "2026-01-20T09:00:00.000+0000", Items: []jira.ChangeItem{{Field: "summary", FromString: "Old", ToString: "New issue"}}},
					},
				})
				fake.ResetCalls()
				must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, fake.Token()))(t)
				imp3 := must(e.StartImport(ctx, e.owner, imp2.ID, JiraStartInput{}))(t)
				runImportToEnd(t, e)
				imp3 = must(e.ImportRunView(ctx, e.owner, imp3.ID))(t)
				if imp3.State != ImportStateDone {
					t.Fatalf("third run failed: %s", imp3.StopReason)
				}
				if dlCount := countAttachmentDownloads(fake.Calls()); dlCount != 1 {
					t.Fatalf("third run fetched %d attachment(s), want 1 (only the new file)", dlCount)
				}
				if e.count(`SELECT COUNT(*) FROM files WHERE page_id = ?`, page.ID) != 2 {
					t.Fatalf("expected 2 history parts after third run, got %d", e.count(`SELECT COUNT(*) FROM files WHERE page_id = ?`, page.ID))
				}
			})
		})
	}
}

func TestJiraImportBrokenDownloadRetriedWithoutTempLeft(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.importRetrySleep = func(context.Context, time.Duration) error { return nil }
		fake := jiraRunFixture(jira.KindCloud, "RETRY", "Retry Project")
		taskType := jira.IssueType{ID: "2", Name: "Task"}
		stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("RETRY", []jira.IssueType{taskType})
		fake.SetStatuses("RETRY", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		fake.AddIssue("RETRY", jiratest.FakeIssue{
			ID: "1", Key: "RETRY-1",
			Fields: map[string]any{"summary": "Retry files", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
			Attachments: []jiratest.FakeAttachment{
				{Meta: jira.Attachment{ID: "att-flaky", Filename: "flaky.txt", Size: 11}, Data: []byte("hello world")},
				{Meta: jira.Attachment{ID: "att-dead", Filename: "dead.txt", Size: 10}, Data: []byte("never here")},
			},
		})
		// Queue one broken (truncated) download for att-flaky (succeeds on attempt 2) and always fail att-dead.
		fake.QueueFault(jiratest.Fault{MatchPath: "/rest/api/3/attachment/content/att-flaky", TruncateBody: true})
		var flakyCalls, deadCalls atomic.Int32
		base := fake.Client()
		e.jiraHTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "att-flaky") {
				flakyCalls.Add(1)
			}
			if strings.Contains(r.URL.Path, "att-dead") {
				deadCalls.Add(1)
				return nil, io.ErrUnexpectedEOF
			}
			return base.Transport.RoundTrip(r)
		})}

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token()}))(t)
		dry := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "RETRY"}))(t)
		runImportToEnd(t, e)
		imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
		runImportToEnd(t, e)

		imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
		if imp.State != ImportStateDone || imp.ProjectID == nil {
			t.Fatalf("import failed: state=%s stop=%s", imp.State, imp.StopReason)
		}
		if flakyCalls.Load() != 2 {
			t.Fatalf("expected att-flaky called twice (1 broken + 1 retry), got %d", flakyCalls.Load())
		}
		if deadCalls.Load() != jiraMaxFileAttempts {
			t.Fatalf("expected att-dead called %d times, got %d", jiraMaxFileAttempts, deadCalls.Load())
		}
		var saved File
		e.ok(e.DB.Q().Get(ctx, &saved, `SELECT f.* FROM files f JOIN issues i ON i.id = f.issue_id WHERE i.project_id = ?`, *imp.ProjectID))
		if saved.Name != "flaky.txt" || saved.Size != 11 {
			t.Fatalf("unexpected saved file: %+v", saved)
		}
		rep := must(e.ImportReportView(ctx, e.owner, imp.ID))(t)
		if rep.NoteCounts["file_failed"] != 1 {
			t.Fatalf("expected file_failed=1 in report notes, got %+v", rep.NoteCounts)
		}
		failedNotes := must(e.ImportNotes(ctx, e.owner, imp.ID, "file_failed", 10, ""))(t)
		if len(failedNotes) != 1 || !strings.Contains(failedNotes[0].Detail, "dead.txt") || !strings.Contains(failedNotes[0].Detail, "10") {
			t.Fatalf("expected file_failed note with name and size, got %+v", failedNotes)
		}
		assertNoTempFiles(t, e.Cfg.FilesDir())
	})
}

func TestJiraImportDiskFullStopsAndResumes(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := jiraRunFixture(jira.KindCloud, "DISK", "Disk Test")
		e.jiraHTTP = fake.Client()
		taskType := jira.IssueType{ID: "2", Name: "Task"}
		stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("DISK", []jira.IssueType{taskType})
		fake.SetStatuses("DISK", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		fake.AddIssue("DISK", jiratest.FakeIssue{
			ID: "1", Key: "DISK-1",
			Fields: map[string]any{"summary": "Has file", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
			Attachments: []jiratest.FakeAttachment{
				{Meta: jira.Attachment{ID: "a-1", Filename: "big-ish.txt", Size: 500}, Data: bytes.Repeat([]byte("A"), 500)},
			},
			Changelogs: []jira.Changelog{
				{ID: "cl-1", Created: "2026-01-01T01:00:00Z", Items: []jira.ChangeItem{{Field: "status", FromString: "Todo", ToString: "Done"}}},
			},
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token()}))(t)
		dry := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "DISK"}))(t)
		runImportToEnd(t, e)

		// Simulate low free disk space when the real import tries to store files.
		e.diskSpace = func() (uint64, uint64, bool, error) { return 10, 10000, true, nil }
		imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
		ran, err := e.RunNextImport(ctx)
		if err != nil || !ran {
			t.Fatalf("RunNextImport: ran=%v err=%v", ran, err)
		}
		cur := must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
		if cur.State != ImportStateStopped || cur.StopReason != ImportStopNoSpace {
			t.Fatalf("expected stopped with no_space, got state=%s reason=%s", cur.State, cur.StopReason)
		}
		if cur.NoteCounts["no_space"] == 0 {
			t.Fatalf("expected no_space note recorded, got %+v", cur.NoteCounts)
		}
		assertNoTempFiles(t, e.Cfg.FilesDir())

		// Restore free space and resume: completes cleanly with file and history!
		e.diskSpace = func() (uint64, uint64, bool, error) { return 100 << 30, 200 << 30, true, nil }
		must(e.ResumeImportRun(ctx, e.owner, imp.ID))(t)
		runImportToEnd(t, e)

		final := must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
		if final.State != ImportStateDone || final.ProjectID == nil {
			t.Fatalf("expected done after freeing space, got state=%s reason=%s", final.State, final.StopReason)
		}
		if e.count(`SELECT COUNT(*) FROM files f JOIN issues i ON i.id = f.issue_id WHERE i.project_id = ?`, *final.ProjectID) != 1 {
			t.Fatal("expected file imported after resume")
		}
		assertNoTempFiles(t, e.Cfg.FilesDir())

		// Also test mid-save disk-full when Jira omits att.Size (reported as 0) and actual bytes exceed free-floor.
		fake2 := jiraRunFixture(jira.KindCloud, "DISK2", "Disk Mid")
		fake2.SetIssueTypes("DISK2", []jira.IssueType{taskType})
		fake2.SetStatuses("DISK2", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		fake2.AddIssue("DISK2", jiratest.FakeIssue{
			ID: "2", Key: "DISK2-1",
			Fields: map[string]any{"summary": "Lies about size", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
			Attachments: []jiratest.FakeAttachment{
				{Meta: jira.Attachment{ID: "a-lie", Filename: "lie.txt"}, Data: bytes.Repeat([]byte("B"), 200)},
			},
		})
		// Rewrite attachment size to 0 in search responses so pre-check passes and saveFileChecked catches the real size.
		base2 := fake2.Client()
		e.jiraHTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			resp, err := base2.Transport.RoundTrip(r)
			if err != nil || !strings.HasSuffix(r.URL.Path, "/search/jql") {
				return resp, err
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			body = bytes.ReplaceAll(body, []byte(`"size":200`), []byte(`"size":0`))
			resp.Body = io.NopCloser(bytes.NewReader(body))
			resp.ContentLength = int64(len(body))
			return resp, nil
		})}
		conn2 := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{Kind: ImportSourceJiraCloud, Address: fake2.BaseURL(), Account: fake2.Email(), Token: fake2.Token()}))(t)
		dry2 := must(e.StartImportCheck(ctx, e.owner, conn2.ID, ImportCheckInput{SourceKey: "DISK2"}))(t)
		runImportToEnd(t, e)
		// floor = 10000/20 = 500; free = 550 allows 50 bytes, rejects 200 bytes inside saveFileChecked.
		e.diskSpace = func() (uint64, uint64, bool, error) { return 550, 10000, true, nil }
		imp2 := must(e.StartImport(ctx, e.owner, dry2.ID, JiraStartInput{}))(t)
		ran, err = e.RunNextImport(ctx)
		if err != nil || !ran {
			t.Fatalf("RunNextImport mid-save: ran=%v err=%v", ran, err)
		}
		cur2 := must(e.ImportRunView(ctx, e.owner, imp2.ID))(t)
		if cur2.State != ImportStateStopped || cur2.StopReason != ImportStopNoSpace {
			t.Fatalf("expected stopped with no_space on mid-save check, got state=%s reason=%s", cur2.State, cur2.StopReason)
		}
		assertNoTempFiles(t, e.Cfg.FilesDir())

		// Also test disk full during history archive writing (issue has no attachments).
		fake3 := jiraRunFixture(jira.KindCloud, "DISK3", "Disk Hist")
		e.jiraHTTP = fake3.Client()
		fake3.SetIssueTypes("DISK3", []jira.IssueType{taskType})
		fake3.SetStatuses("DISK3", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})
		fake3.AddIssue("DISK3", jiratest.FakeIssue{
			ID: "3", Key: "DISK3-1",
			Fields:     map[string]any{"summary": "History only", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
			Changelogs: []jira.Changelog{{ID: "cl-h", Created: "2026-01-01T01:00:00Z", Items: []jira.ChangeItem{{Field: "status", FromString: "Todo", ToString: "Done"}}}},
		})
		conn3 := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{Kind: ImportSourceJiraCloud, Address: fake3.BaseURL(), Account: fake3.Email(), Token: fake3.Token()}))(t)
		dry3 := must(e.StartImportCheck(ctx, e.owner, conn3.ID, ImportCheckInput{SourceKey: "DISK3"}))(t)
		runImportToEnd(t, e)
		e.diskSpace = func() (uint64, uint64, bool, error) { return 10, 10000, true, nil }
		imp3 := must(e.StartImport(ctx, e.owner, dry3.ID, JiraStartInput{}))(t)
		ran, err = e.RunNextImport(ctx)
		if err != nil || !ran {
			t.Fatalf("RunNextImport history disk-full: ran=%v err=%v", ran, err)
		}
		cur3 := must(e.ImportRunView(ctx, e.owner, imp3.ID))(t)
		if cur3.State != ImportStateStopped || cur3.StopReason != ImportStopNoSpace {
			t.Fatalf("expected stopped with no_space during history write, got state=%s reason=%s", cur3.State, cur3.StopReason)
		}
		assertNoTempFiles(t, e.Cfg.FilesDir())
	})
}

func TestJiraImportHistorySplitPartsAndSwitchOff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.MaxUploadBytes = 512

		fake := jiraRunFixture(jira.KindCloud, "HIST", "History Test")
		e.jiraHTTP = fake.Client()
		taskType := jira.IssueType{ID: "2", Name: "Task"}
		stTodo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
		stDone := jira.Status{ID: "s2", Name: "Done", StatusCategory: jira.StatusCategory{Key: "done"}}
		fake.SetIssueTypes("HIST", []jira.IssueType{taskType})
		fake.SetStatuses("HIST", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{stTodo, stDone}}})

		const totalChanges = 18
		var cls []jira.Changelog
		for i := range totalChanges {
			// High-entropy strings so gzip cannot collapse everything into a single 512-byte part.
			h1 := sha256.Sum256([]byte(fmt.Sprintf("old-%d", i)))
			h2 := sha256.Sum256([]byte(fmt.Sprintf("new-%d", i)))
			h3 := sha256.Sum256([]byte(fmt.Sprintf("extra-%d", i)))
			cls = append(cls, jira.Changelog{
				ID:      fmt.Sprintf("cl-%02d", i+1),
				Author:  &jira.User{AccountID: "u-1", DisplayName: "User One", EmailAddress: strPtr("secret@example.com"), Active: true},
				Created: fmt.Sprintf("2026-01-01T%02d:00:00Z", i%24),
				Items: []jira.ChangeItem{{
					Field:      "description",
					FromString: hex.EncodeToString(h1[:]) + hex.EncodeToString(h3[:]),
					ToString:   hex.EncodeToString(h2[:]) + hex.EncodeToString(h3[:]),
				}},
			})
		}
		var huge strings.Builder
		for i := range 60 {
			h := sha256.Sum256(fmt.Appendf(nil, "huge-%d", i))
			huge.WriteString(hex.EncodeToString(h[:]))
		}
		cls = append(cls, jira.Changelog{ID: "cl-huge", Created: "2026-01-01T23:00:00Z",
			Items: []jira.ChangeItem{{Field: "description", ToString: huge.String()}}})
		fake.AddIssue("HIST", jiratest.FakeIssue{
			ID: "1", Key: "HIST-1",
			Fields:     map[string]any{"summary": "Many changes", "issuetype": taskType, "status": stTodo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-02T00:00:00Z"},
			Changelogs: cls,
		})

		conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{Kind: ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token()}))(t)
		dry := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: "HIST"}))(t)
		runImportToEnd(t, e)

		imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
		runImportToEnd(t, e)
		imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
		if imp.State != ImportStateDone || imp.ProjectID == nil {
			t.Fatalf("import failed: %s %s", imp.State, imp.StopReason)
		}
		var page struct {
			ID   string `db:"id"`
			Body string `db:"body"`
		}
		e.ok(e.DB.Q().Get(ctx, &page, `SELECT p.id, p.body FROM pages p JOIN spaces s ON s.id = p.space_id WHERE s.project_id = ? AND p.title = ?`, *imp.ProjectID, jiraMovedFromJiraTitle))
		var parts []File
		e.ok(e.DB.Q().Select(ctx, &parts, `SELECT * FROM files WHERE page_id = ? ORDER BY name`, page.ID))
		if len(parts) < 2 {
			t.Fatalf("expected history split into at least 2 parts below 512 bytes, got %d", len(parts))
		}
		var seenIDs []string
		for _, part := range parts {
			if part.Size >= e.Cfg.MaxUploadBytes {
				t.Fatalf("history part %s has size %d >= limit %d", part.Name, part.Size, e.Cfg.MaxUploadBytes)
			}
			lines, raw := readGzipLines(t, e, part)
			if strings.Contains(raw, "secret@example.com") {
				t.Fatalf("history part %s leaked email address", part.Name)
			}
			if !strings.Contains(page.Body, filesPath+part.ID) {
				t.Fatalf("wiki page did not link part %s (%s)", part.Name, filesPath+part.ID)
			}
			for _, ln := range lines {
				var hl jiraHistoryLine
				if err := json.Unmarshal([]byte(ln), &hl); err != nil {
					t.Fatalf("invalid JSON line in %s: %v", part.Name, err)
				}
				seenIDs = append(seenIDs, hl.ChangelogID)
			}
		}
		if len(seenIDs) != totalChanges {
			t.Fatalf("got %d history lines across %d parts, want %d", len(seenIDs), len(parts), totalChanges)
		}
		rep := must(e.ImportReportView(ctx, e.owner, imp.ID))(t)
		for _, row := range rep.Rows {
			if row.Kind == "history" && (row.JiraCount != totalChanges+1 || row.ImportedCount != totalChanges || row.SkippedCount != 1 || row.Difference != 1) {
				t.Fatalf("history row with one change too large: %+v", row)
			}
		}
		assertNoTempFiles(t, e.Cfg.FilesDir())

		// IncludeHistory=false skips changelog requests and creates no history files.
		fake.ResetCalls()
		must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, fake.Token()))(t)
		dryOff := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{
			SourceKey: "HIST",
			TargetKey: "HISTOFF",
			Mapping:   &JiraMappingInput{IncludeHistory: boolPtr(false)},
		}))(t)
		runImportToEnd(t, e)
		fake.ResetCalls()
		impOff := must(e.StartImport(ctx, e.owner, dryOff.ID, JiraStartInput{}))(t)
		runImportToEnd(t, e)
		impOff = must(e.ImportRunView(ctx, e.owner, impOff.ID))(t)
		if impOff.State != ImportStateDone || impOff.ProjectID == nil {
			t.Fatalf("history-off import failed: %s %s", impOff.State, impOff.StopReason)
		}
		for _, c := range fake.Calls() {
			if strings.Contains(c.Path, "changelog") {
				t.Fatalf("include_history=false unexpectedly called %s", c.Path)
			}
		}
		var pageOff struct {
			ID   string `db:"id"`
			Body string `db:"body"`
		}
		e.ok(e.DB.Q().Get(ctx, &pageOff, `SELECT p.id, p.body FROM pages p JOIN spaces s ON s.id = p.space_id WHERE s.project_id = ? AND p.title = ?`, *impOff.ProjectID, jiraMovedFromJiraTitle))
		if e.count(`SELECT COUNT(*) FROM files WHERE page_id = ?`, pageOff.ID) != 0 {
			t.Fatal("expected 0 history files when include_history=false")
		}
		if !strings.Contains(pageOff.Body, "switched off") {
			t.Fatalf("expected switched off note on wiki page, got:\n%s", pageOff.Body)
		}
	})
}

func TestJiraImportFileHelpers(t *testing.T) {
	if got := clampJiraFileName("../dir\\sub/file\x00.png", "1"); got != "file.png" {
		t.Fatalf("clampJiraFileName = %q", got)
	}
	long := strings.Repeat("a", 300) + ".pdf"
	if got := clampJiraFileName(long, "1"); len([]rune(got)) != jiraMaxFileNameRunes || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("clampJiraFileName long len=%d suffix=%q", len([]rune(got)), got[len(got)-4:])
	}
	if got := clampJiraFileName("", "42"); got != "file-42" {
		t.Fatalf("clampJiraFileName empty = %q", got)
	}

	ph := jira.EscapeFilePlaceholder("a|b.png")
	in := strings.Join([]string{
		"outside " + ph,
		"inline `" + ph + "` and " + ph,
		"| " + ph + " | cell |",
		"```",
		ph,
		"```",
		"after " + ph,
	}, "\n")
	want := strings.Join([]string{
		"outside ![a|b.png](/api/v1/files/f1)",
		"inline `" + ph + "` and ![a|b.png](/api/v1/files/f1)",
		"| ![a\\|b.png](/api/v1/files/f1) | cell |",
		"```",
		ph,
		"```",
		"after ![a|b.png](/api/v1/files/f1)",
	}, "\n")
	if got := rewriteJiraFilePlaceholders(in, ph, "![a|b.png](/api/v1/files/f1)"); got != want {
		t.Fatalf("rewriteJiraFilePlaceholders:\ngot:\n%s\nwant:\n%s", got, want)
	}

	if got := scrubJiraHistoryEmails("Alice alice@example.com changed to bob.smith+1@sub.example.org"); strings.Contains(got, "example.") {
		t.Fatalf("scrubJiraHistoryEmails left email: %q", got)
	}
	if got := scrubJiraHistoryEmails("@alice plain status"); got != "@alice plain status" {
		t.Fatalf("scrubJiraHistoryEmails altered non-email: %q", got)
	}
}

// importedIssues is one Jira project with the given issues, checked and ready to import.
func importedIssues(t *testing.T, e *env, kind jira.Kind, key string, issues ...jiratest.FakeIssue) (*jiratest.Fake, ImportConnection, ImportRun) {
	t.Helper()
	ctx := t.Context()
	fake := jiraRunFixture(kind, key, key+" Project")
	e.jiraHTTP = fake.Client()
	taskType := jira.IssueType{ID: "2", Name: "Task"}
	todo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
	fake.SetIssueTypes(key, []jira.IssueType{taskType})
	fake.SetStatuses(key, []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{todo}}})
	for _, iss := range issues {
		for name, v := range map[string]any{"summary": iss.Key, "issuetype": taskType, "status": todo,
			"created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"} {
			if _, ok := iss.Fields[name]; !ok {
				iss.Fields[name] = v
			}
		}
		fake.AddIssue(key, iss)
	}
	in := ImportConnectionInput{Kind: ImportSourceJiraServer, Address: fake.BaseURL(), Token: fake.Token()}
	if kind == jira.KindCloud {
		in.Kind, in.Account = ImportSourceJiraCloud, fake.Email()
	}
	conn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, in))(t)
	dry := must(e.StartImportCheck(ctx, e.owner, conn.ID, ImportCheckInput{SourceKey: key}))(t)
	runImportToEnd(t, e)
	return fake, conn, dry
}

func historyText(t *testing.T, e *env, projectID string) string {
	t.Helper()
	var parts []File
	e.ok(e.DB.Q().Select(t.Context(), &parts, `SELECT f.* FROM files f JOIN pages p ON p.id = f.page_id
		JOIN spaces s ON s.id = p.space_id WHERE s.project_id = ? ORDER BY f.name`, projectID))
	var all strings.Builder
	for _, part := range parts {
		_, raw := readGzipLines(t, e, part)
		all.WriteString(raw)
	}
	return all.String()
}

func reportDiff(rep JiraImportReport, kind string) int64 {
	for _, d := range rep.Differences {
		if d.Kind == kind {
			return d.Count
		}
	}
	return 0
}

func TestJiraImportHistoryNamesNothingLeftOut(t *testing.T) {
	for _, kind := range []jira.Kind{jira.KindCloud, jira.KindServer} {
		t.Run(string(kind), func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				restricted := &jira.Visibility{Type: "role", Value: "Admin"}
				var resBody any = "[^secret.txt] [^same.txt]"
				if kind == jira.KindCloud {
					media := func(id, name string) any {
						return map[string]any{"type": "mediaInline", "attrs": map[string]any{"type": "file", "id": id, "alt": name}}
					}
					resBody = map[string]any{"type": "doc", "version": 1, "content": []any{map[string]any{
						"type": "paragraph", "content": []any{media("20002", "secret.txt"), media("20004", "same.txt")}}}}
				}
				file := func(id, name string) jiratest.FakeAttachment {
					return jiratest.FakeAttachment{Meta: jira.Attachment{ID: jira.FlexID(id), Filename: name}, Data: []byte(name)}
				}
				item := func(field, from, fromString, to, toString string) jira.ChangeItem {
					return jira.ChangeItem{Field: field, From: from, FromString: fromString, To: to, ToString: toString}
				}
				change := func(id string, items ...jira.ChangeItem) jira.Changelog {
					return jira.Changelog{ID: id, Created: "2026-01-02T00:00:00Z", Items: items}
				}
				leftOut := []jira.ChangeItem{
					item("Link", "", "", "HIDE-2", "This issue blocks HIDE-2"),
					item("Link", "HIDE-2", "This issue is blocked by HIDE-2", "", ""),
					item("IssueParentAssociation", "10002", "HIDE-2", "", ""),
					item("Parent", "", "", "10002", ""),
					item("Epic Link", "", "", "10002", "HIDE-2"),
					item("Link", "", "", "HR-7", "This issue relates to HR-7"),
					item("Attachment", "", "", "20002", "secret.txt"),
					item("Attachment", "20004", "same.txt", "", ""),
					item("Attachment", "29999", "gone-before.txt", "", ""),
					item("description", "", "see [^secret.txt]", "", "see the notes"),
					item("summary", "", "ask about gone-before.txt", "", "ask"),
					item("description", "", "as in hide-2", "", ""),
					item("description", "", "", "", "https://jira.example.com/browse/HIDE-3?focusedCommentId=30001"),
					item("Comment", "30001", "SECRET_OLD_COMMENT", "", ""),
					item("WorklogId", "40001", "40001", "", ""),
				}
				_, _, dry := importedIssues(t, e, kind, "HIDE",
					jiratest.FakeIssue{
						ID: "10001", Key: "HIDE-1", Fields: map[string]any{},
						Attachments: []jiratest.FakeAttachment{file("20001", "kept.txt"), file("20002", "secret.txt"), file("20003", "same.txt"), file("20004", "same.txt")},
						Comments:    []jira.Comment{{ID: "30001", Body: mustJSONRaw(resBody), Visibility: restricted, Created: "2026-01-01T00:00:00Z"}},
						Worklogs:    []jira.Worklog{{ID: "40001", TimeSpentSeconds: 60, Visibility: restricted, Started: "2026-01-01T00:00:00Z"}},
						Changelogs: []jira.Changelog{
							change("cl-ok",
								item("status", "1", "Todo", "3", "Done"),
								item("Link", "", "", "HIDE-3", "This issue blocks HIDE-3"),
								item("Parent", "", "", "10003", "HIDE-3"),
								item("Attachment", "", "", "20001", "kept.txt")),
							change("cl-mixed", append([]jira.ChangeItem{item("priority", "3", "Medium", "2", "High")}, leftOut...)...),
							change("cl-none", item("Link", "", "", "HIDE-2", "This issue blocks HIDE-2")),
						},
					},
					jiratest.FakeIssue{ID: "10002", Key: "HIDE-2", Fields: map[string]any{"security": map[string]any{"id": "1"}}},
					jiratest.FakeIssue{ID: "10003", Key: "HIDE-3", Fields: map[string]any{}},
				)
				imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
				runImportToEnd(t, e)
				imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
				if imp.State != ImportStateDone || imp.ProjectID == nil {
					t.Fatalf("import: %s %s", imp.State, imp.StopReason)
				}

				raw := historyText(t, e, *imp.ProjectID)
				for _, forbidden := range []string{"HIDE-2", "hide-2", "10002", "HR-7", "secret.txt", "20002", "same.txt", "20004",
					"gone-before", "29999", "30001", "40001", "SECRET_OLD_COMMENT", "cl-none"} {
					if strings.Contains(raw, forbidden) {
						t.Errorf("history names %q:\n%s", forbidden, raw)
					}
				}
				for _, wanted := range []string{"Done", "blocks HIDE-3", `"to":"10003"`, "kept.txt", `"toString":"High"`} {
					if !strings.Contains(raw, wanted) {
						t.Errorf("history lacks %q:\n%s", wanted, raw)
					}
				}
				rep := must(e.ImportReportView(ctx, e.owner, imp.ID))(t)
				if n := reportDiff(rep, "history_items_left_out"); n != int64(len(leftOut))+1 {
					t.Errorf("items left out = %d, want %d", n, len(leftOut)+1)
				}
				for _, row := range rep.Rows {
					if row.Kind == "history" && (row.JiraCount != 3 || row.ImportedCount != 2 || row.SkippedCount != 1) {
						t.Errorf("history row: %+v", row)
					}
				}
			})
		})
	}
}

// A download may take longer than a turn; a stop and a shutdown still end it.
func TestJiraImportLongDownload(t *testing.T) {
	const turn = 2 * time.Second
	slowIssue := func() jiratest.FakeIssue {
		return jiratest.FakeIssue{ID: "1", Key: "SLOW-1", Fields: map[string]any{}, Attachments: []jiratest.FakeAttachment{
			{Meta: jira.Attachment{ID: "1", Filename: "slow.txt"}, Data: []byte("slow bytes")},
		}}
	}

	t.Run("outlasts the turn", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			e.importTurnTime = turn
			fake, _, dry := importedIssues(t, e, jira.KindCloud, "SLOW", slowIssue())
			var downloads atomic.Int32
			var lockedFor atomic.Int64
			base := fake.Client()
			e.jiraHTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if !strings.Contains(r.URL.Path, "/attachment/content/") {
					return base.Transport.RoundTrip(r)
				}
				downloads.Add(1)
				var until int64
				if err := e.DB.Q().Get(ctx, &until, `SELECT locked_until FROM imports WHERE locked_until IS NOT NULL`); err != nil {
					return nil, err
				}
				lockedFor.Store(until - e.clock().UnixMilli())
				select { // The download is slow: it ends after the turn that began it.
				case <-r.Context().Done():
					return nil, r.Context().Err()
				case <-time.After(turn + 200*time.Millisecond):
					return base.Transport.RoundTrip(r)
				}
			})}
			imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
			runImportToEnd(t, e)
			imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
			if imp.State != ImportStateDone || downloads.Load() != 1 {
				t.Fatalf("import: %s %s after %d downloads", imp.State, imp.StopReason, downloads.Load())
			}
			if e.count(`SELECT COUNT(*) FROM files WHERE name = 'slow.txt'`) != 1 {
				t.Fatal("the slow file was not stored")
			}
			if got := time.Duration(lockedFor.Load()) * time.Millisecond; got < jira.FileTimeout {
				t.Fatalf("the lease covers %s of a download of %s", got, jira.FileTimeout)
			}
		})
	})

	for _, end := range []string{"stop", "shutdown"} {
		t.Run(end+" ends the download", func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				fake, _, dry := importedIssues(t, e, jira.KindCloud, "SLOW", slowIssue())
				started := make(chan struct{}, 1)
				base := fake.Client()
				e.jiraHTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if !strings.Contains(r.URL.Path, "/attachment/content/") {
						return base.Transport.RoundTrip(r)
					}
					started <- struct{}{}
					<-r.Context().Done() // Never answers: only the end of the work returns.
					return nil, r.Context().Err()
				})}
				imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
				server, shutdown := context.WithCancel(ctx)
				defer shutdown()
				ended := make(chan error, 1)
				go func() {
					for {
						ran, err := e.RunNextImport(server)
						if err != nil || !ran {
							ended <- err
							return
						}
					}
				}()
				select {
				case <-started:
				case err := <-ended:
					t.Fatalf("the import ended without a download: %v", err)
				}
				want := ImportStateRunning
				if end == "stop" {
					want = ImportStateStopped
					must(e.StopImportRun(ctx, e.owner, imp.ID))(t)
				} else {
					shutdown()
				}
				e.ok(<-ended)
				imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
				if imp.State != want {
					t.Fatalf("state = %s, want %s", imp.State, want)
				}
				if e.count(`SELECT COUNT(*) FROM imports WHERE locked_until IS NOT NULL`) != 0 {
					t.Fatal("the import is still locked")
				}
				if e.count(`SELECT COUNT(*) FROM files`) != 0 {
					t.Fatal("a file was stored")
				}
				assertNoTempFiles(t, e.Cfg.FilesDir())
			})
		})
	}
}

func TestJiraImportForbiddenFile(t *testing.T) {
	forbidden := func() *http.Response {
		return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}
	}
	for _, tokenDead := range []bool{false, true} {
		t.Run(fmt.Sprintf("token refused for all: %v", tokenDead), func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				fake, _, dry := importedIssues(t, e, jira.KindCloud, "LOCK", jiratest.FakeIssue{
					ID: "1", Key: "LOCK-1", Fields: map[string]any{},
					Attachments: []jiratest.FakeAttachment{
						{Meta: jira.Attachment{ID: "1", Filename: "locked.txt", Size: 7}, Data: []byte("locked!")},
						{Meta: jira.Attachment{ID: "2", Filename: "open.txt"}, Data: []byte("open")},
					},
				})
				var refused atomic.Bool
				base := fake.Client()
				e.jiraHTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if strings.HasSuffix(r.URL.Path, "/attachment/content/1") {
						refused.Store(true)
						return forbidden(), nil
					}
					if tokenDead && refused.Load() {
						return forbidden(), nil
					}
					return base.Transport.RoundTrip(r)
				})}
				imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
				runImportToEnd(t, e)
				imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
				if tokenDead {
					if imp.State != ImportStateStopped || imp.StopReason != ImportStopAuthFailed {
						t.Fatalf("import: %s %s, want stopped %s", imp.State, imp.StopReason, ImportStopAuthFailed)
					}
					return
				}
				if imp.State != ImportStateDone {
					t.Fatalf("import: %s %s", imp.State, imp.StopReason)
				}
				if e.count(`SELECT COUNT(*) FROM files WHERE name = 'open.txt'`) != 1 {
					t.Fatal("the file after the refused one is missing")
				}
				notes := must(e.ImportNotes(ctx, e.owner, imp.ID, "file_refused", 10, ""))(t)
				if len(notes) != 1 || !strings.Contains(notes[0].Detail, "locked.txt") || !strings.Contains(notes[0].Detail, "7 bytes") {
					t.Fatalf("notes: %+v", notes)
				}
			})
		})
	}
}

// Self-hosted links and pictures with a text of their own keep it and lead to their file.
func TestJiraImportLabelledFileLinks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.MaxUploadBytes = 4096
		file := func(id, name string, data []byte) jiratest.FakeAttachment {
			return jiratest.FakeAttachment{Meta: jira.Attachment{ID: jira.FlexID(id), Filename: name, Size: int64(len(data))}, Data: data}
		}
		_, _, dry := importedIssues(t, e, jira.KindServer, "LBL", jiratest.FakeIssue{
			ID: "1", Key: "LBL-1",
			Fields: map[string]any{"description": "[Contract|^contract.pdf] !shot.png|alt=Login! [other.txt|^contract.pdf] [Big|^huge.bin] [Two|^dup.txt]"},
			Attachments: []jiratest.FakeAttachment{
				file("11", "contract.pdf", []byte("pdf")), file("12", "shot.png", tinyPNG), file("13", "other.txt", []byte("other")),
				file("14", "huge.bin", bytes.Repeat([]byte("X"), 9000)), file("15", "dup.txt", []byte("one")), file("16", "dup.txt", []byte("two")),
			},
			Comments: []jira.Comment{{ID: "1", Body: mustJSONRaw("[Again|^contract.pdf]"), Created: "2026-01-01T00:00:00Z"}},
			Worklogs: []jira.Worklog{{ID: "1", Comment: mustJSONRaw("[Hours|^contract.pdf]"), TimeSpentSeconds: 60, Started: "2026-01-01T00:00:00Z"}},
		})
		imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
		runImportToEnd(t, e)
		imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
		if imp.State != ImportStateDone {
			t.Fatalf("import: %s %s", imp.State, imp.StopReason)
		}
		url := func(name string) string {
			var id string
			e.ok(e.DB.Q().Get(ctx, &id, `SELECT id FROM files WHERE name = ?`, name))
			return filesPath + id
		}
		var desc, comment, worklog string
		e.ok(e.DB.Q().Get(ctx, &desc, `SELECT description FROM issues WHERE project_id = ?`, *imp.ProjectID))
		e.ok(e.DB.Q().Get(ctx, &comment, `SELECT body FROM comments`))
		e.ok(e.DB.Q().Get(ctx, &worklog, `SELECT note FROM time_entries`))
		contract := url("contract.pdf")
		want := "[Contract](" + contract + ") ![Login](" + url("shot.png") + ") [other.txt](" + contract + `) \[Big\] \[Two\]`
		if desc != want {
			t.Errorf("description = %q, want %q", desc, want)
		}
		if comment != "[Again]("+contract+")" {
			t.Errorf("comment = %q", comment)
		}
		if worklog != `\[Hours\]` {
			t.Errorf("work log note = %q", worklog)
		}
	})
}

// An issue whose history Jira no longer returns is named; the others keep theirs.
func TestJiraImportHistoryGone(t *testing.T) {
	for _, kind := range []jira.Kind{jira.KindCloud, jira.KindServer} {
		t.Run(string(kind), func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				issue := func(n string) jiratest.FakeIssue {
					return jiratest.FakeIssue{ID: "1000" + n, Key: "GONE-" + n, Fields: map[string]any{}, Changelogs: []jira.Changelog{
						{ID: "cl-" + n, Created: "2026-01-02T00:00:00Z", Items: []jira.ChangeItem{{Field: "status", FromString: "Todo", ToString: "Done"}}},
					}}
				}
				fake, _, dry := importedIssues(t, e, kind, "GONE", issue("1"), issue("2"), issue("3"))
				base := fake.Client()
				e.jiraHTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					gone := strings.HasSuffix(r.URL.Path, "/issue/GONE-2") && strings.Contains(r.URL.RawQuery, "changelog")
					if strings.HasSuffix(r.URL.Path, "/changelog/bulkfetch") {
						body, err := io.ReadAll(r.Body)
						if err != nil {
							return nil, err
						}
						r.Body = io.NopCloser(bytes.NewReader(body))
						gone = bytes.Contains(body, []byte(`"10002"`))
					}
					if gone {
						return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
					}
					return base.Transport.RoundTrip(r)
				})}
				imp := must(e.StartImport(ctx, e.owner, dry.ID, JiraStartInput{}))(t)
				runImportToEnd(t, e)
				imp = must(e.ImportRunView(ctx, e.owner, imp.ID))(t)
				if imp.State != ImportStateDone || imp.ProjectID == nil {
					t.Fatalf("import: %s %s", imp.State, imp.StopReason)
				}
				raw := historyText(t, e, *imp.ProjectID)
				if !strings.Contains(raw, `"cl-1"`) || !strings.Contains(raw, `"cl-3"`) || strings.Count(raw, "\n") != 2 {
					t.Errorf("history of the other issues:\n%s", raw)
				}
				notes := must(e.ImportNotes(ctx, e.owner, imp.ID, "history_missing", 10, ""))(t)
				if len(notes) != 1 || notes[0].ExternalID != "GONE-2" {
					t.Errorf("notes: %+v", notes)
				}
				if n := reportDiff(must(e.ImportReportView(ctx, e.owner, imp.ID))(t), "history_missing"); n != 1 {
					t.Errorf("report: %d issues without history, want 1", n)
				}
			})
		})
	}
}

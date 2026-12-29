package contract

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestTextFileTransfer covers file_id for Markdown pages and task descriptions,
// one-use download links from get_page and get_task, and HTML page outlines.
func TestTextFileTransfer(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	key := w.admin.key(t, "text-files", obj{"scopes": allScopes})
	m := key.tools(t, "http")
	projKey := str(w.proj, "key")

	upload := func(workspace, name, content string) string {
		t.Helper()
		prepared := m.use(t, "prepare_upload", obj{"workspace": workspace, "name": name, "size": len(content)})
		uploadURL := str(prepared, "upload_url")
		req, err := http.NewRequest("POST", uploadURL, strings.NewReader(content))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		recordFlowCall(t, "POST", "/uploads/x", false, resp.StatusCode)
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		file := (&response{status: resp.StatusCode, header: resp.Header, body: raw, sent: "POST upload", srv: w.srv}).want(t, 200).decode(t, "File & {markdown: string}").(obj)
		return str(file, "id")
	}

	download := func(url string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		recordFlowCall(t, "GET", "/downloads/x", false, resp.StatusCode)
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return resp, string(raw)
	}

	// 1. Success: 200 KB LF Markdown round-trip for a page and a task.
	big := "# Long Document\n\n" + strings.Repeat("Paragraph line with **markdown** and `code`.\n", 4500)
	if len(big) < 200_000 {
		t.Fatalf("fixture too small: %d", len(big))
	}
	pageFileID := upload(w.ws, "guide.md", big)
	page := m.use(t, "create_page", obj{"project": projKey, "title": "Long Guide", "file_id": pageFileID})
	if _, hasBody := page["body"]; hasBody {
		t.Fatalf("create_page leaked body: %v", page)
	}
	pageID := str(page, "id")
	same(t, "page files consumed", len(objects(w.admin.getPage(t, pageID)["files"])), 0)
	pageDL := m.use(t, "get_page", obj{"page_id": pageID, "download": true})
	if _, hasBody := pageDL["body"]; hasBody {
		t.Fatalf("get_page download leaked body: %v", pageDL)
	}
	pgResp, pgBytes := download(str(pageDL, "download_url"))
	same(t, "page download status", pgResp.StatusCode, 200)
	same(t, "page download bytes", pgBytes, big)
	same(t, "page download type", pgResp.Header.Get("Content-Type"), "application/octet-stream")
	same(t, "page download disposition", pgResp.Header.Get("Content-Disposition"), `attachment; filename="Long Guide.md"`)
	w.admin.send(t, "GET", str(pageDL, "download_url")[len(w.srv.url+"/api/v1"):], nil).refused(t, 410, "expired")

	taskFileID := upload(w.ws, "task.txt", big)
	task := m.use(t, "create_task", obj{"project": projKey, "title": "Long Task", "file_id": taskFileID})
	if _, hasDesc := task["description"]; hasDesc {
		t.Fatalf("create_task leaked description: %v", task)
	}
	taskKey := str(task, "key")
	taskDL := m.use(t, "get_task", obj{"task_id": taskKey, "download": true})
	if _, hasDesc := taskDL["description"]; hasDesc {
		t.Fatalf("get_task download leaked description: %v", taskDL)
	}
	tkResp, tkBytes := download(str(taskDL, "download_url"))
	same(t, "task download status", tkResp.StatusCode, 200)
	same(t, "task download bytes", tkBytes, big)
	same(t, "task download disposition", tkResp.Header.Get("Content-Disposition"), "attachment; filename="+taskKey+".md")

	// 2. Wrong kind of file.
	pdfFileID := upload(w.ws, "spec.pdf", "%PDF-1.4\nhello")
	m.refused(t, "invalid", "create_page", obj{"project": projKey, "title": "Bad", "file_id": pdfFileID})
	m.refused(t, "invalid", "create_task", obj{"project": projKey, "title": "Bad", "file_id": pdfFileID})

	// 3. File of another workspace.
	otherWS := str(w.admin.object(t, "POST", "/workspaces", obj{"name": "Other " + letters(5)}, "Workspace"), "id")
	t.Cleanup(func() { w.admin.send(t, "DELETE", "/workspaces/"+otherWS, nil) })
	foreignFileID := upload(otherWS, "other.md", "foreign")
	m.refused(t, "not_found", "create_page", obj{"project": projKey, "title": "Steal", "file_id": foreignFileID})
	m.refused(t, "not_found", "create_task", obj{"project": projKey, "title": "Steal", "file_id": foreignFileID})

	// 4. Stale revision refuses without consuming the file, so retry succeeds (also over REST PATCH).
	updateFileID := upload(w.ws, "update.markdown", "Updated body\n")
	m.refused(t, "stale", "update_page", obj{"page_id": pageID, "file_id": updateFileID, "revision": 99})
	key.object(t, "PATCH", "/pages/"+pageID, obj{"file_id": updateFileID, "revision": page["revision"]}, "Page")
	same(t, "updated page body", str(w.admin.getPage(t, pageID), "body"), "Updated body\n")

	taskUpdateID := upload(w.ws, "task-update.md", "Updated task\n")
	m.refused(t, "stale", "update_task", obj{"task_id": taskKey, "file_id": taskUpdateID, "revision": 99})
	key.object(t, "PATCH", "/issues/"+taskKey, obj{"file_id": taskUpdateID, "revision": task["revision"]}, "IssueDetail")
	same(t, "updated task description", str(w.admin.getIssue(t, taskKey), "description"), "Updated task\n")

	// HTML page outline and section reading work (duplicates refuse with addresses), section writes are refused, and download returns raw source as attachment.
	const htmlDoc = `<!doctype html><html><body><h1>Overview</h1><script>const x = "<h2>Fake</h2>";</script><p>Top summary.</p><h2>Details</h2><p>First detail.</p><h2>Details</h2><p>Second detail.</p></body></html>`
	htmlFileID := upload(w.ws, "dash.html", htmlDoc)
	htmlPage := m.use(t, "create_page", obj{"project": projKey, "title": "Dash", "kind": "html", "file_id": htmlFileID})
	htmlID := str(htmlPage, "id")
	outline := m.use(t, "get_page", obj{"page_id": htmlID, "outline": true})
	same(t, "html outline", outline["outline"], []any{"# Overview", "## Details", "## Details"})
	overview := m.use(t, "get_page", obj{"page_id": htmlID, "section": "# Overview"})
	same(t, "html overview section", overview["section"], obj{"heading": "# Overview", "text": "Top summary.\nDetails\nFirst detail.\nDetails\nSecond detail."})
	dupErr := m.refused(t, "invalid", "get_page", obj{"page_id": htmlID, "section": "## Details"})
	for _, want := range []string{"2 sections", "at offset", "#details", "#details-1"} {
		if !strings.Contains(dupErr, want) {
			t.Errorf("duplicate HTML section error = %q, missing %q", dupErr, want)
		}
	}
	second := m.use(t, "get_page", obj{"page_id": htmlID, "section": "#details-1"})
	same(t, "html duplicate section by address", second["section"], obj{"heading": "#details-1", "text": "Second detail."})
	m.refused(t, "invalid", "get_page", obj{"page_id": htmlID, "section": "Missing"})
	m.refused(t, "invalid", "update_page", obj{"page_id": htmlID, "section": obj{"heading": "Overview", "text": "Nope"}})
	htmlDL := m.use(t, "get_page", obj{"page_id": htmlID, "download": true})
	hpResp, hpBytes := download(str(htmlDL, "download_url"))
	same(t, "html download status", hpResp.StatusCode, 200)
	same(t, "html download bytes", hpBytes, htmlDoc)
	same(t, "html download type", hpResp.Header.Get("Content-Type"), "application/octet-stream")
	same(t, "html download disposition", hpResp.Header.Get("Content-Disposition"), "attachment; filename=Dash.html")
}

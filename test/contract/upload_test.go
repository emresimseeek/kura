package contract

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestUpload covers the one-use link from prepare_upload and its raw-body endpoint.
func TestUpload(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	key := w.admin.key(t, "uploader", obj{"scopes": allScopes})
	m := key.tools(t, "http")
	issue := w.admin.issue(t, w.proj, nil)
	const content = "hello"
	prepared := m.use(t, "prepare_upload", obj{"task_id": str(issue, "key"), "name": "note.txt", "size": len(content)})
	url := str(prepared, "upload_url")
	if !strings.HasPrefix(url, w.srv.url+"/api/v1/uploads/") || str(prepared, "method") != "POST" || !strings.Contains(str(prepared, "next"), "curl -sS --fail-with-body --data-binary \"@FILE\" '"+url+"'") {
		t.Fatalf("prepare_upload answered %v", prepared)
	}
	token := url[strings.LastIndex(url, "/")+1:]
	req, err := http.NewRequest("POST", w.srv.url+"/api/v1/uploads/"+token, strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	recordFlowCall(t, "POST", "/uploads/"+token, false, resp.StatusCode)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	r := &response{status: resp.StatusCode, header: resp.Header, body: raw, sent: "POST upload", srv: w.srv}
	file := r.want(t, 200).decode(t, "File & {markdown: string}").(obj)
	same(t, "markdown", file["markdown"], "[note.txt](/api/v1/files/"+str(file, "id")+")")
	same(t, "content", string(w.admin.send(t, "GET", "/files/"+str(file, "id"), nil).want(t, 200).body), content)
	w.admin.send(t, "POST", "/uploads/"+token, obj{"again": true}).refused(t, 410, "expired")
}

// TestUploadWorkspaceFileIntoPage uploads a workspace file via prepare_upload, embeds the
// returned markdown in create_page, and verifies the file belongs to that page and another
// member can read it.
func TestUploadWorkspaceFileIntoPage(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	key := w.admin.key(t, "page-uploader", obj{"scopes": allScopes})
	m := key.tools(t, "http")
	const content = "diagram-bytes"
	prepared := m.use(t, "prepare_upload", obj{"workspace": w.ws, "name": "diagram.txt", "size": len(content)})
	uploadURL := str(prepared, "upload_url")
	if !strings.HasPrefix(uploadURL, w.srv.url+"/api/v1/uploads/") {
		t.Fatalf("prepare_upload answered %v", prepared)
	}
	req, err := http.NewRequest("POST", uploadURL, strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	recordFlowCall(t, "POST", "/uploads/x", false, resp.StatusCode)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	r := &response{status: resp.StatusCode, header: resp.Header, body: raw, sent: "POST upload", srv: w.srv}
	file := r.want(t, 200).decode(t, "File & {markdown: string}").(obj)
	fileID := str(file, "id")
	md := str(file, "markdown")
	page := m.use(t, "create_page", obj{"project": str(w.proj, "key"), "title": "With upload", "body": "See " + md})
	gotPage := w.admin.getPage(t, str(page, "id"))
	same(t, "page files", pluck(objects(gotPage["files"]), "id"), []string{fileID})
	same(t, "member read", string(w.callers[member].send(t, "GET", "/files/"+fileID, nil).want(t, 200).body), content)
}

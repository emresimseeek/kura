package contract

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestDownload covers the one-use link from get_file and its plain GET endpoint.
func TestDownload(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	key := w.admin.key(t, "downloader", obj{"scopes": allScopes})
	m := key.tools(t, "http")
	issue := w.admin.issue(t, w.proj, nil)
	const content = "%PDF-1.4\nhello"
	prepared := m.use(t, "prepare_upload", obj{"task_id": str(issue, "key"), "name": "spec.pdf", "size": len(content)})
	uploadURL := str(prepared, "upload_url")
	upReq, err := http.NewRequest("POST", uploadURL, strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	upResp, err := httpClient.Do(upReq)
	if err != nil {
		t.Fatal(err)
	}
	recordFlowCall(t, "POST", "/uploads/x", false, upResp.StatusCode)
	upRaw, err := io.ReadAll(upResp.Body)
	upResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	file := (&response{status: upResp.StatusCode, header: upResp.Header, body: upRaw, sent: "POST upload", srv: w.srv}).want(t, 200).decode(t, "File & {markdown: string}").(obj)

	got := m.use(t, "get_file", obj{"file": str(file, "url")})
	downloadURL := str(got, "download_url")
	if !strings.HasPrefix(downloadURL, w.srv.url+"/api/v1/downloads/") || str(got, "method") != "GET" ||
		!strings.Contains(str(got, "next"), "curl -sS --fail-with-body -o 'FILE' '"+downloadURL+"'") {
		t.Fatalf("get_file answered %v", got)
	}
	token := downloadURL[strings.LastIndex(downloadURL, "/")+1:]
	req, err := http.NewRequest("GET", w.srv.url+"/api/v1/downloads/"+token, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	recordFlowCall(t, "GET", "/downloads/"+token, false, resp.StatusCode)
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	same(t, "status", resp.StatusCode, 200)
	same(t, "content", string(raw), content)
	same(t, "disposition", resp.Header.Get("Content-Disposition"), "attachment; filename=spec.pdf")
	w.admin.send(t, "GET", "/downloads/"+token, nil).refused(t, 410, "expired")
}

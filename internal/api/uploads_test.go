package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func (w *world) uploadKey(scopes ...string) service.Actor {
	w.t.Helper()
	_, token, err := w.s.CreateAPIKey(w.t.Context(), w.owner, service.APIKeyInput{Name: "Upload", Scopes: scopes})
	must(token, err)(w.t)
	return must(w.s.KeyActor(w.t.Context(), token, "mcp", ""))(w.t)
}

func postUpload(w *world, token string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(w.t.Context(), "POST", "http://kura.test"+prefix+"/uploads/"+token, bytes.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	out := httptest.NewRecorder()
	w.ServeHTTP(out, req)
	return out
}

func uploadToken(t *testing.T, w *world, ticket service.UploadTicket) string {
	t.Helper()
	return ticket.UploadURL[strings.LastIndex(ticket.UploadURL, "/")+1:]
}

func TestUploadEndpoint(t *testing.T) {
	each(t, func(w *world) {
		var log bytes.Buffer
		w.s.Log = slog.New(slog.NewTextHandler(&log, nil))
		key := w.uploadKey(service.ScopeRead, service.ScopeWrite)
		content := append([]byte("\x89PNG\r\n\x1a\n"), "picture"...)
		ticket := must(w.s.PrepareUpload(w.t.Context(), key, w.ids["issues"], "", "", "shot.png", int64(len(content))))(w.t)
		token := uploadToken(w.t, w, ticket)

		bad := postUpload(w, token, []byte("longer than announced"), nil)
		if bad.Code != 422 || !strings.Contains(bad.Body.String(), `"code":"invalid"`) {
			t.Fatalf("a body of another size answers %d %s", bad.Code, bad.Body)
		}

		// Cookies and origins of browsers mean nothing here.
		out := postUpload(w, token, content, map[string]string{
			"Cookie": sessionCookie + "=" + w.tokens["Vera"], "Origin": "http://evil.test", "Sec-Fetch-Site": "cross-site",
			"User-Agent": "curl/8.7.1",
		})
		if out.Code != 200 || out.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("an upload answers %d %s, content type %q", out.Code, out.Body, out.Header().Get("Content-Type"))
		}
		if out.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Error("the upload endpoint opened CORS")
		}
		var answer struct {
			service.File
			Markdown string `json:"markdown"`
		}
		must(0, json.Unmarshal(out.Body.Bytes(), &answer))(w.t)
		if answer.Markdown != "![shot.png]("+answer.URL+")" || answer.Size != int64(len(content)) || answer.Name != "shot.png" {
			t.Errorf("the answer is %+v", answer)
		}

		again := postUpload(w, token, content, nil)
		unknown := postUpload(w, "not-a-real-token", content, nil)
		if again.Code != 410 || unknown.Code != 410 || again.Body.String() != unknown.Body.String() {
			t.Errorf("used: %d %s; unknown: %d %s", again.Code, again.Body, unknown.Code, unknown.Body)
		}
		if strings.Contains(log.String(), token) {
			t.Errorf("the token appears in the log: %s", log.String())
		}
		if !strings.Contains(log.String(), "status=200") || !strings.Contains(log.String(), "user="+key.UserID) {
			t.Errorf("the upload log lacks the user: %s", log.String())
		}
		must(0, w.s.FlushCalls(w.t.Context()))(w.t)
		calls := must(w.s.APIKeyCalls(w.t.Context(), w.owner, key.KeyID, service.APIKeyCallQuery{}))(w.t)
		if len(calls) != 1 || calls[0].Action != "POST /uploads/{token}" || !calls[0].Writes || calls[0].Status != "ok" ||
			calls[0].Client != "curl 8.7.1" || calls[0].IssueID == nil || *calls[0].IssueID != w.ids["issues"] || strings.Contains(calls[0].Action, token) {
			t.Errorf("recorded calls = %+v", calls)
		}
		var storedClient string
		must(0, w.s.DB.Q().Get(w.t.Context(), &storedClient, `SELECT last_used_client FROM api_keys WHERE id = ?`, key.KeyID))(w.t)
		if storedClient != "" {
			t.Errorf("upload set last_used_client = %q, want empty", storedClient)
		}
	})
}

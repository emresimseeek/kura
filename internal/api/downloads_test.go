package api

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func getDownload(w *world, method, token string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(w.t.Context(), method, "http://kura.test"+prefix+"/downloads/"+token, nil)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	out := httptest.NewRecorder()
	w.ServeHTTP(out, req)
	return out
}

func TestDownloadEndpoint(t *testing.T) {
	each(t, func(w *world) {
		var log bytes.Buffer
		w.s.Log = slog.New(slog.NewTextHandler(&log, nil))
		key := w.uploadKey(service.ScopeRead)
		const pdf = "%PDF-1.4\nsecret"
		file := must(w.s.AddFile(w.t.Context(), w.owner, w.ids["issues"], "", "report.pdf", strings.NewReader(pdf)))(w.t)
		ticket := must(w.s.PrepareDownload(w.t.Context(), key, file.ID))(w.t)
		token := ticket.DownloadURL[strings.LastIndex(ticket.DownloadURL, "/")+1:]

		// HEAD does not consume the link and returns safe attachment headers.
		head := getDownload(w, "HEAD", token, nil)
		if head.Code != 200 || head.Body.Len() != 0 ||
			head.Header().Get("Content-Type") != "application/octet-stream" ||
			head.Header().Get("Content-Disposition") != `attachment; filename=report.pdf` ||
			head.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
			head.Header().Get("X-Content-Type-Options") != "nosniff" ||
			head.Header().Get("Cache-Control") != "no-store" ||
			head.Header().Get("ETag") == "" {
			t.Fatalf("HEAD answered %d headers=%v body=%q", head.Code, head.Header(), head.Body)
		}

		// Cookies and origins of browsers mean nothing here, and range/conditional headers do not shorten or skip the body.
		out := getDownload(w, "GET", token, map[string]string{
			"Cookie": sessionCookie + "=" + w.tokens["Vera"], "Origin": "http://evil.test", "Sec-Fetch-Site": "cross-site",
			"Range": "bytes=0-1", "If-None-Match": head.Header().Get("ETag"), "User-Agent": "curl/8.7.1",
		})
		if out.Code != 200 || out.Body.String() != pdf ||
			out.Header().Get("Content-Type") != "application/octet-stream" ||
			out.Header().Get("Content-Disposition") != `attachment; filename=report.pdf` ||
			out.Header().Get("Cache-Control") != "no-store" ||
			out.Header().Get("Accept-Ranges") != "none" {
			t.Fatalf("GET answered %d headers=%v body=%q", out.Code, out.Header(), out.Body)
		}
		if out.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Error("the download endpoint opened CORS")
		}

		again := getDownload(w, "GET", token, nil)
		unknown := getDownload(w, "GET", "not-a-real-token", nil)
		if again.Code != 410 || unknown.Code != 410 || again.Body.String() != unknown.Body.String() {
			t.Errorf("used: %d %s; unknown: %d %s", again.Code, again.Body, unknown.Code, unknown.Body)
		}

		// Inline image types are still forced to download as attachment.
		pngBytes := append([]byte("\x89PNG\r\n\x1a\n"), "picture"...)
		img := must(w.s.AddFile(w.t.Context(), w.owner, w.ids["issues"], "", "big.png", bytes.NewReader(pngBytes)))(w.t)
		imgTicket := must(w.s.PrepareDownload(w.t.Context(), key, img.ID))(w.t)
		imgToken := imgTicket.DownloadURL[strings.LastIndex(imgTicket.DownloadURL, "/")+1:]
		imgResp := getDownload(w, "GET", imgToken+"?download=0", map[string]string{"User-Agent": "curl/8.7.1"})
		if imgResp.Code != 200 || imgResp.Header().Get("Content-Type") != "image/png" ||
			imgResp.Header().Get("Content-Disposition") != `attachment; filename=big.png` ||
			!bytes.Equal(imgResp.Body.Bytes(), pngBytes) {
			t.Fatalf("image GET answered %d headers=%v", imgResp.Code, imgResp.Header())
		}
		if strings.Contains(log.String(), token) || strings.Contains(log.String(), imgToken) {
			t.Errorf("a token appears in the log: %s", log.String())
		}
		if !strings.Contains(log.String(), "status=200") || !strings.Contains(log.String(), "user="+key.UserID) {
			t.Errorf("the download log lacks the user: %s", log.String())
		}
		must(0, w.s.FlushCalls(w.t.Context()))(w.t)
		calls := must(w.s.APIKeyCalls(w.t.Context(), w.owner, key.KeyID, service.APIKeyCallQuery{}))(w.t)
		if len(calls) != 2 || calls[0].Action != "GET /downloads/{token}" || calls[0].Writes || calls[0].Status != "ok" ||
			calls[0].Client != "curl 8.7.1" || calls[1].Client != "curl 8.7.1" || calls[0].IssueID == nil || *calls[0].IssueID != w.ids["issues"] ||
			strings.Contains(calls[0].Action, token) || strings.Contains(calls[0].Action, imgToken) {
			t.Errorf("recorded calls = %+v", calls)
		}
		var storedClient string
		must(0, w.s.DB.Q().Get(w.t.Context(), &storedClient, `SELECT last_used_client FROM api_keys WHERE id = ?`, key.KeyID))(w.t)
		if storedClient != "" {
			t.Errorf("download set last_used_client = %q, want empty", storedClient)
		}

		// HTML page download is served as an attachment (never text/html inline on our origin).
		const htmlDoc = `<!doctype html><html><body><h1>Dash</h1><script>alert(1)</script></body></html>`
		hp := must(w.s.CreatePage(w.t.Context(), w.owner, w.ids["spaces"], service.NewPageInput{Title: "Dash", Kind: ptr("html"), Body: ptr(htmlDoc)}))(w.t)
		hpTicket := must(w.s.PreparePageDownload(w.t.Context(), key, hp.ID))(w.t)
		hpToken := hpTicket.DownloadURL[strings.LastIndex(hpTicket.DownloadURL, "/")+1:]
		hpHead := getDownload(w, "HEAD", hpToken, nil)
		if hpHead.Code != 200 || hpHead.Body.Len() != 0 ||
			hpHead.Header().Get("Content-Type") != "application/octet-stream" ||
			hpHead.Header().Get("Content-Disposition") != `attachment; filename=Dash.html` ||
			hpHead.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
			hpHead.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("HTML page HEAD answered %d headers=%v", hpHead.Code, hpHead.Header())
		}
		hpGet := getDownload(w, "GET", hpToken, nil)
		if hpGet.Code != 200 || hpGet.Body.String() != htmlDoc ||
			hpGet.Header().Get("Content-Type") != "application/octet-stream" ||
			hpGet.Header().Get("Content-Disposition") != `attachment; filename=Dash.html` ||
			hpGet.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("HTML page GET answered %d headers=%v body=%q", hpGet.Code, hpGet.Header(), hpGet.Body)
		}
		if again := getDownload(w, "GET", hpToken, nil); again.Code != 410 {
			t.Errorf("second GET on HTML page link = %d, want 410", again.Code)
		}
	})
}

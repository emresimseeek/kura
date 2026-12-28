package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestHTMLPageHeadersAndRights(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		const doc = `<!doctype html><html><body><h1>Chart</h1><script>document.title="ok"</script></body></html>`
		p := must(w.s.CreatePage(ctx, w.owner, w.ids["spaces"], service.NewPageInput{Title: "Chart", Kind: ptr("html"), Body: ptr(doc)}))(w.t)
		draft := must(w.s.CreatePage(ctx, w.owner, w.ids["spaces"], service.NewPageInput{Title: "Secret", Kind: ptr("html"), Body: ptr(doc), State: ptr("draft")}))(w.t)
		md := must(w.s.CreatePage(ctx, w.owner, w.ids["spaces"], service.NewPageInput{Title: "Note", Body: ptr("hi")}))(w.t)

		get := func(path, cookie, dest string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+path, nil)
			if cookie != "" {
				req.Header.Set("Cookie", sessionCookie+"="+cookie)
			}
			if dest != "" {
				req.Header.Set("Sec-Fetch-Dest", dest)
			}
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			return rec
		}

		// App CSP allows framing only /api/v1/html-pages/.
		appRec := get("/", "", "")
		appCSP := appRec.Header().Get("Content-Security-Policy")
		if !strings.Contains(appCSP, "frame-src http://kura.test/api/v1/html-pages/") {
			t.Errorf("app CSP = %q", appCSP)
		}

		// Direct browser navigation redirects into the app instead of serving a bare tab.
		docRec := get(prefix+"/html-pages/"+p.ID, w.tokens["Vera"], "document")
		if docRec.Code != http.StatusFound || docRec.Header().Get("Location") != "/p/"+p.ID {
			t.Errorf("Sec-Fetch-Dest: document = %d Location=%q", docRec.Code, docRec.Header().Get("Location"))
		}

		const wantCSP = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
			"img-src data: blob:; font-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"

		for _, dest := range []string{"iframe", ""} {
			rec := get(prefix+"/html-pages/"+p.ID, w.tokens["Vera"], dest)
			if rec.Code != 200 || rec.Body.String() != doc+htmlLinks {
				t.Fatalf("GET html-page (dest=%q) = %d %q", dest, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != wantCSP {
				t.Errorf("CSP = %q, want %q", got, wantCSP)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q", got)
			}
			if got := rec.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
				t.Errorf("X-Frame-Options = %q", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
				t.Errorf("Cache-Control = %q", got)
			}
			if got := rec.Header().Get("Set-Cookie"); got != "" {
				t.Errorf("Set-Cookie = %q, want empty", got)
			}
		}

		// Auth and rights mirror GET /pages/{id}; Markdown pages answer 404.
		if r := get(prefix+"/html-pages/"+p.ID, "", "document"); r.Code != 401 {
			t.Errorf("unauthenticated = %d", r.Code)
		}
		if r := get(prefix+"/html-pages/"+p.ID, w.tokens["Oscar"], "iframe"); r.Code != 404 {
			t.Errorf("outsider = %d", r.Code)
		}
		if r := get(prefix+"/html-pages/"+draft.ID, w.tokens["Vera"], "iframe"); r.Code != 404 {
			t.Errorf("viewer on draft = %d", r.Code)
		}
		if r := get(prefix+"/html-pages/"+md.ID, w.tokens["Olga"], "iframe"); r.Code != 404 {
			t.Errorf("markdown page = %d", r.Code)
		}

		// JSON body limit allows escaped 2 MB HTML on page create/update without raising global maxJSON.
		bigHTML := "<p>" + strings.Repeat("\"", 1_900_000) + "</p>"
		payload, _ := json.Marshal(map[string]any{"title": "Big", "kind": "html", "body": bigHTML})
		if len(payload) <= maxJSON {
			t.Fatalf("expected payload > maxJSON, got %d", len(payload))
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://kura.test"+prefix+"/spaces/"+w.ids["spaces"]+"/pages", strings.NewReader(string(payload)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		req.Header.Set("Origin", "http://kura.test")
		createRec := httptest.NewRecorder()
		w.ServeHTTP(createRec, req)
		if createRec.Code != 200 {
			t.Fatalf("create 2MB escaped HTML = %d %.200s", createRec.Code, createRec.Body.String())
		}
	})
}

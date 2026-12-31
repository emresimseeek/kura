package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/emresimseeek/kura/internal/service"
)

func TestPublicReleaseNotesHTTPHeadersAndCard(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		proj := must(w.s.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{
			Name: ptr("SecretProjName"),
			Key:  ptr("SPN"),
		}))(t)
		rel := must(w.s.CreateRelease(ctx, w.owner, proj.ID, service.ReleaseInput{
			Name:        ptr("SecretRelName"),
			State:       ptr("released"),
			ReleaseDate: ptr("2026-12-30"),
			Notes:       ptr("Notes without private leaks."),
		}))(t)

		srv := New(w.s, fstest.MapFS{
			"index.html": {Data: []byte(`<!doctype html><head><title>Kura</title></head><body>app</body>`)},
		})
		get := func(path string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+path, nil)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			return rec
		}

		// Link card and SPA response leak nothing and carry noindex + no-store whether off or on.
		for _, on := range []bool{false, true} {
			must(w.s.UpdateProject(ctx, w.owner, proj.ID, service.ProjectInput{PublicReleaseNotes: ptr(on)}))(t)
			for _, pagePath := range []string{"/public/" + proj.ID + "/releases", "/public/" + proj.ID + "/releases/" + rel.ID} {
				rec := get(pagePath)
				if rec.Code != 200 {
					t.Fatalf("on=%v %s: status=%d", on, pagePath, rec.Code)
				}
				if got := rec.Header().Get("X-Robots-Tag"); got != "noindex" {
					t.Errorf("on=%v %s: X-Robots-Tag=%q, want noindex", on, pagePath, got)
				}
				if got := rec.Header().Get("Cache-Control"); got != "no-store" {
					t.Errorf("on=%v %s: Cache-Control=%q, want no-store", on, pagePath, got)
				}
				body := rec.Body.String()
				if !strings.Contains(body, `<meta name="robots" content="noindex" />`) {
					t.Errorf("on=%v %s: missing robots noindex meta tag", on, pagePath)
				}
				for _, hidden := range []string{"SecretProjName", "SecretRelName", "Notes without private leaks."} {
					if strings.Contains(body, hidden) {
						t.Errorf("on=%v %s: link card leaked %q", on, pagePath, hidden)
					}
				}
			}
		}

		// API JSON & Markdown headers when enabled.
		listRec := get(prefix + "/public/projects/" + proj.ID + "/releases")
		if listRec.Code != 200 || listRec.Header().Get("X-Robots-Tag") != "noindex" || listRec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("list: %d robots=%q cache=%q body=%s", listRec.Code, listRec.Header().Get("X-Robots-Tag"), listRec.Header().Get("Cache-Control"), listRec.Body.String())
		}
		mdRec := get(prefix + "/public/projects/" + proj.ID + "/releases/" + rel.ID + "/markdown")
		if mdRec.Code != 200 || mdRec.Header().Get("X-Robots-Tag") != "noindex" || mdRec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("markdown: %d robots=%q cache=%q", mdRec.Code, mdRec.Header().Get("X-Robots-Tag"), mdRec.Header().Get("Cache-Control"))
		}
		if ct := mdRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
			t.Errorf("markdown Content-Type=%q", ct)
		}

		// Switch off immediately returns identical 404 with noindex and no-store.
		must(w.s.UpdateProject(ctx, w.owner, proj.ID, service.ProjectInput{PublicReleaseNotes: ptr(false)}))(t)
		offRec := get(prefix + "/public/projects/" + proj.ID + "/releases")
		missRec := get(prefix + "/public/projects/does-not-exist/releases")
		if offRec.Code != 404 || missRec.Code != 404 || offRec.Body.String() != missRec.Body.String() {
			t.Fatalf("off=%d %q vs miss=%d %q", offRec.Code, offRec.Body.String(), missRec.Code, missRec.Body.String())
		}
		if offRec.Header().Get("X-Robots-Tag") != "noindex" || offRec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("404 headers: robots=%q cache=%q", offRec.Header().Get("X-Robots-Tag"), offRec.Header().Get("Cache-Control"))
		}

		// HTTP 429 shared across all three routes for the same client IP.
		must(w.s.UpdateProject(ctx, w.owner, proj.ID, service.ProjectInput{PublicReleaseNotes: ptr(true)}))(t)
		getFrom := func(path, ip string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+path, nil)
			req.RemoteAddr = ip + ":12345"
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			return rec
		}
		routes := []string{
			prefix + "/public/projects/" + proj.ID + "/releases",
			prefix + "/public/projects/" + proj.ID + "/releases/" + rel.ID,
			prefix + "/public/projects/" + proj.ID + "/releases/" + rel.ID + "/markdown",
		}
		for i := range 120 {
			rec := getFrom(routes[i%3], "198.51.100.77")
			if rec.Code != 200 {
				t.Fatalf("req %d (%s): status=%d body=%s", i, routes[i%3], rec.Code, rec.Body.String())
			}
		}
		for _, route := range routes {
			rec := getFrom(route, "198.51.100.77")
			if rec.Code != 429 {
				t.Errorf("%s: expected 429, got %d body=%s", route, rec.Code, rec.Body.String())
			}
			if rec.Header().Get("X-Robots-Tag") != "noindex" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s 429 headers: robots=%q cache=%q", route, rec.Header().Get("X-Robots-Tag"), rec.Header().Get("Cache-Control"))
			}
		}
		if rec := getFrom(routes[0], "198.51.100.78"); rec.Code != 200 {
			t.Errorf("different IP expected 200, got %d", rec.Code)
		}
	})
}

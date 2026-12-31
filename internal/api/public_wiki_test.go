package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/emresimseeek/kura/internal/service"
)

func TestPublicWikiHTTPHeadersIsolationAndLimits(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		proj := must(w.s.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{
			Name: ptr("SecretWikiName"),
			Key:  ptr("SWN"),
		}))(t)
		spaceID := proj.SpaceID
		mdPage := must(w.s.CreatePage(ctx, w.owner, spaceID, service.NewPageInput{
			Title: "SecretPageName",
			Body:  ptr("Guide text."),
		}))(t)
		f := must(w.s.AddFile(ctx, w.owner, "", mdPage.ID, "secret-pic.png", strings.NewReader("\x89PNG\r\n\x1a\nfake")))(t)
		must(w.s.UpdatePage(ctx, w.owner, mdPage.ID, service.PageInput{
			Body: ptr("Guide with ![pic](" + f.URL + ")"),
		}))(t)
		htmlPage := must(w.s.CreatePage(ctx, w.owner, spaceID, service.NewPageInput{
			Title: "Chart",
			Kind:  ptr("html"),
			Body:  ptr("<h1>Chart</h1>"),
		}))(t)

		srv := New(w.s, fstest.MapFS{
			"index.html": {Data: []byte(`<!doctype html><head><title>Kura</title></head><body>app</body>`)},
		})
		get := func(method, path string, headers map[string]string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(ctx, method, "http://kura.test"+path, nil)
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			return rec
		}

		// Link card and SPA response leak nothing and carry noindex + no-store whether off or on.
		for _, on := range []bool{false, true} {
			must(w.s.UpdateSpace(ctx, w.owner, spaceID, service.SpaceInput{PublicWiki: ptr(on)}))(t)
			for _, pagePath := range []string{"/public/spaces/" + spaceID, "/public/spaces/" + spaceID + "/pages/" + mdPage.ID} {
				rec := get(http.MethodGet, pagePath, nil)
				if rec.Code != 200 {
					t.Fatalf("on=%v %s: status=%d", on, pagePath, rec.Code)
				}
				if rec.Header().Get("X-Robots-Tag") != "noindex" || rec.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("on=%v %s: robots=%q cache=%q", on, pagePath, rec.Header().Get("X-Robots-Tag"), rec.Header().Get("Cache-Control"))
				}
				body := rec.Body.String()
				if !strings.Contains(body, `<meta name="robots" content="noindex" />`) {
					t.Errorf("on=%v %s: missing robots noindex meta tag", on, pagePath)
				}
				for _, hidden := range []string{"SecretWikiName", "SecretPageName", "Guide with"} {
					if strings.Contains(body, hidden) {
						t.Errorf("on=%v %s: link card leaked %q", on, pagePath, hidden)
					}
				}
			}
		}

		// App CSP allows framing /api/v1/public/html-pages/ alongside /api/v1/html-pages/.
		appCSP := get(http.MethodGet, "/public/spaces/"+spaceID, nil).Header().Get("Content-Security-Policy")
		if !strings.Contains(appCSP, "frame-src http://kura.test/api/v1/html-pages/ http://kura.test/api/v1/public/html-pages/") {
			t.Fatalf("app CSP missing public html-pages frame-src: %q", appCSP)
		}

		// Tree, page JSON, Markdown, file, and HTML headers when enabled.
		treeRec := get(http.MethodGet, prefix+"/public/spaces/"+spaceID+"/pages", nil)
		pageRec := get(http.MethodGet, prefix+"/public/spaces/"+spaceID+"/pages/"+mdPage.ID, nil)
		mdRec := get(http.MethodGet, prefix+"/public/spaces/"+spaceID+"/pages/"+mdPage.ID+"/markdown", nil)
		for name, rec := range map[string]*httptest.ResponseRecorder{"tree": treeRec, "page": pageRec, "markdown": mdRec} {
			if rec.Code != 200 || rec.Header().Get("X-Robots-Tag") != "noindex" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s: status=%d robots=%q cache=%q body=%s", name, rec.Code, rec.Header().Get("X-Robots-Tag"), rec.Header().Get("Cache-Control"), rec.Body.String())
			}
		}
		if ct := mdRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
			t.Errorf("markdown Content-Type=%q", ct)
		}

		filePath := prefix + "/public/spaces/" + spaceID + "/files/" + f.ID
		fileRec := get(http.MethodGet, filePath, nil)
		if fileRec.Code != 200 || fileRec.Header().Get("Cache-Control") != "no-store" || fileRec.Header().Get("X-Robots-Tag") != "noindex" {
			t.Fatalf("file: status=%d cache=%q robots=%q", fileRec.Code, fileRec.Header().Get("Cache-Control"), fileRec.Header().Get("X-Robots-Tag"))
		}
		if fileRec.Header().Get("ETag") != "" || fileRec.Header().Get("Last-Modified") != "" || fileRec.Header().Get("Accept-Ranges") != "none" {
			t.Errorf("file must omit validators and byte ranges: etag=%q lm=%q ranges=%q", fileRec.Header().Get("ETag"), fileRec.Header().Get("Last-Modified"), fileRec.Header().Get("Accept-Ranges"))
		}
		if fileRec.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" || fileRec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("file security headers: csp=%q nosniff=%q", fileRec.Header().Get("Content-Security-Policy"), fileRec.Header().Get("X-Content-Type-Options"))
		}
		if dlRec := get(http.MethodGet, filePath+"?download=1", nil); !strings.HasPrefix(dlRec.Header().Get("Content-Disposition"), "attachment") {
			t.Errorf("file download=1 disposition=%q", dlRec.Header().Get("Content-Disposition"))
		}
		if headRec := get(http.MethodHead, filePath, nil); headRec.Code != 200 || headRec.Body.Len() != 0 {
			t.Errorf("file HEAD: status=%d len=%d", headRec.Code, headRec.Body.Len())
		}

		// Public HTML page keeps the exact sandbox isolation headers plus noindex and no-store.
		htmlPath := prefix + "/public/html-pages/" + spaceID + "/" + htmlPage.ID
		docRec := get(http.MethodGet, htmlPath, map[string]string{"Sec-Fetch-Dest": "document"})
		if docRec.Code != http.StatusFound || docRec.Header().Get("Location") != "/public/spaces/"+spaceID+"/pages/"+htmlPage.ID {
			t.Fatalf("HTML document redirect: status=%d loc=%q", docRec.Code, docRec.Header().Get("Location"))
		}
		if docRec.Header().Get("X-Robots-Tag") != "noindex" || docRec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("HTML redirect headers: robots=%q cache=%q", docRec.Header().Get("X-Robots-Tag"), docRec.Header().Get("Cache-Control"))
		}
		htmlRec := get(http.MethodGet, htmlPath, map[string]string{"Sec-Fetch-Dest": "iframe"})
		if htmlRec.Code != 200 {
			t.Fatalf("HTML iframe: status=%d body=%s", htmlRec.Code, htmlRec.Body.String())
		}
		for header, want := range map[string]string{
			"Content-Security-Policy":      htmlPagePolicy,
			"X-Content-Type-Options":       "nosniff",
			"X-Frame-Options":              "SAMEORIGIN",
			"Referrer-Policy":              "no-referrer",
			"Cross-Origin-Opener-Policy":   "same-origin",
			"Cross-Origin-Resource-Policy": "same-origin",
			"Permissions-Policy":           "camera=(), microphone=(), geolocation=()",
			"Cache-Control":                "no-store",
			"X-Robots-Tag":                 "noindex",
		} {
			if got := htmlRec.Header().Get(header); got != want {
				t.Errorf("HTML %s=%q, want %q", header, got, want)
			}
		}
		if !strings.Contains(htmlRec.Body.String(), "<h1>Chart</h1>") || !strings.Contains(htmlRec.Body.String(), "kura:open-link") {
			t.Errorf("HTML body missing content or link relay script: %s", htmlRec.Body.String())
		}
		if headRec := get(http.MethodHead, htmlPath, map[string]string{"Sec-Fetch-Dest": "iframe"}); headRec.Code != 200 || headRec.Body.Len() != 0 {
			t.Errorf("HTML HEAD: status=%d len=%d", headRec.Code, headRec.Body.Len())
		}

		// Switch off immediately returns identical 404 across all 5 routes, even with owner cookie.
		must(w.s.UpdateSpace(ctx, w.owner, spaceID, service.SpaceInput{PublicWiki: ptr(false)}))(t)
		ownerHeaders := w.session("Olga")
		for _, pair := range [][2]string{
			{prefix + "/public/spaces/" + spaceID + "/pages", prefix + "/public/spaces/missing/pages"},
			{prefix + "/public/spaces/" + spaceID + "/pages/" + mdPage.ID, prefix + "/public/spaces/missing/pages/" + mdPage.ID},
			{prefix + "/public/spaces/" + spaceID + "/pages/" + mdPage.ID + "/markdown", prefix + "/public/spaces/missing/pages/" + mdPage.ID + "/markdown"},
			{filePath, prefix + "/public/spaces/missing/files/" + f.ID},
			{htmlPath, prefix + "/public/html-pages/missing/" + htmlPage.ID},
		} {
			offRec := get(http.MethodGet, pair[0], ownerHeaders)
			missRec := get(http.MethodGet, pair[1], nil)
			if offRec.Code != 404 || missRec.Code != 404 || offRec.Body.String() != missRec.Body.String() {
				t.Fatalf("%s off=%d %q vs miss=%d %q", pair[0], offRec.Code, offRec.Body.String(), missRec.Code, missRec.Body.String())
			}
			if offRec.Header().Get("X-Robots-Tag") != "noindex" || offRec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s 404 headers: robots=%q cache=%q", pair[0], offRec.Header().Get("X-Robots-Tag"), offRec.Header().Get("Cache-Control"))
			}
		}

		// Shared HTTP 429 rate limit across all 5 routes for the same client IP.
		must(w.s.UpdateSpace(ctx, w.owner, spaceID, service.SpaceInput{PublicWiki: ptr(true)}))(t)
		getFrom := func(path, ip string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+path, nil)
			req.RemoteAddr = ip + ":12345"
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			return rec
		}
		routes := []string{
			prefix + "/public/spaces/" + spaceID + "/pages",
			prefix + "/public/spaces/" + spaceID + "/pages/" + mdPage.ID,
			prefix + "/public/spaces/" + spaceID + "/pages/" + mdPage.ID + "/markdown",
			filePath,
			htmlPath,
		}
		for i := range 120 {
			rec := getFrom(routes[i%len(routes)], "198.51.100.88")
			if rec.Code != 200 {
				t.Fatalf("req %d (%s): status=%d body=%s", i, routes[i%len(routes)], rec.Code, rec.Body.String())
			}
		}
		for _, r := range routes {
			rec := getFrom(r, "198.51.100.88")
			if rec.Code != 429 {
				t.Errorf("%s: expected 429, got %d body=%s", r, rec.Code, rec.Body.String())
			}
			if rec.Header().Get("X-Robots-Tag") != "noindex" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s 429 headers: robots=%q cache=%q", r, rec.Header().Get("X-Robots-Tag"), rec.Header().Get("Cache-Control"))
			}
		}
		if rec := getFrom(routes[0], "198.51.100.89"); rec.Code != 200 {
			t.Errorf("different IP expected 200, got %d", rec.Code)
		}
	})
}

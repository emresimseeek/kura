package api

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func mustGzip(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWebAppPrecompressed(t *testing.T) {
	js := []byte("console.log('hello world');")
	jsGz := mustGzip(t, js)
	html := []byte(`<!doctype html><head><title>Kura</title><meta name="app-build" content="deadbeef01234567"></head>` + strings.Repeat(" ", 2048))
	htmlGz := mustGzip(t, html)

	app := fstest.MapFS{
		"assets/app-123.js.gz": {Data: jsGz},
		"index.html.gz":        {Data: htmlGz},
	}
	if got := buildOf(app); got != "deadbeef01234567" {
		t.Fatalf("buildOf = %q, want deadbeef01234567", got)
	}

	h := compressed(webApp(app, "https://kura.example.com"))

	t.Run("asset gzip", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/app-123.js", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
			t.Fatalf("Content-Type = %q", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("Cache-Control = %q", got)
		}
		if got := rec.Header().Get("Vary"); got != "Accept-Encoding" {
			t.Fatalf("Vary = %q", got)
		}
		if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(len(jsGz)) {
			t.Fatalf("Content-Length = %q, want %d", got, len(jsGz))
		}
		if !bytes.Equal(rec.Body.Bytes(), jsGz) {
			t.Fatal("gzip body does not match precompressed bytes")
		}
	})

	t.Run("asset plain when no gzip or q=0", func(t *testing.T) {
		for _, enc := range []string{"", "gzip;q=0"} {
			req := httptest.NewRequest(http.MethodGet, "/assets/app-123.js", nil)
			if enc != "" {
				req.Header.Set("Accept-Encoding", enc)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("enc=%q status = %d, want 200", enc, rec.Code)
			}
			if got := rec.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("enc=%q Content-Encoding = %q, want empty", enc, got)
			}
			if got := rec.Header().Get("Vary"); got != "Accept-Encoding" {
				t.Fatalf("enc=%q Vary = %q", enc, got)
			}
			if got := rec.Header().Get("Accept-Ranges"); got != "bytes" {
				t.Fatalf("enc=%q Accept-Ranges = %q", enc, got)
			}
			if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(len(js)) {
				t.Fatalf("enc=%q Content-Length = %q, want %d", enc, got, len(js))
			}
			if !bytes.Equal(rec.Body.Bytes(), js) {
				t.Fatalf("enc=%q body mismatch", enc)
			}
		}
	})

	t.Run("asset head", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodHead, "/assets/app-123.js", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
			t.Fatalf("status=%d body=%d", rec.Code, rec.Body.Len())
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(len(jsGz)) {
			t.Fatalf("Content-Length = %q, want %d", got, len(jsGz))
		}
	})

	t.Run("asset range", func(t *testing.T) {
		for _, enc := range []string{"", "gzip"} {
			req := httptest.NewRequest(http.MethodGet, "/assets/app-123.js", nil)
			req.Header.Set("Range", "bytes=0-6")
			if enc != "" {
				req.Header.Set("Accept-Encoding", enc)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusPartialContent {
				t.Fatalf("enc=%q status = %d, want 206", enc, rec.Code)
			}
			if got := rec.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("enc=%q Content-Encoding = %q, want empty", enc, got)
			}
			if got := rec.Header().Get("Content-Range"); got != "bytes 0-6/"+strconv.Itoa(len(js)) {
				t.Fatalf("enc=%q Content-Range = %q", enc, got)
			}
			if !bytes.Equal(rec.Body.Bytes(), js[:7]) {
				t.Fatalf("enc=%q body = %q, want %q", enc, rec.Body.Bytes(), js[:7])
			}
		}
	})

	t.Run("direct .gz request returns 404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/app-123.js.gz", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("index with a card for shared links", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/w/ops/issue/OPS-12", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" ||
			rec.Header().Get("Content-Type") != "text/html; charset=utf-8" || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("unexpected index response: code=%d headers=%v", rec.Code, rec.Header())
		}
		page, err := gunzipBytes(rec.Body.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			`<meta name="app-build" content="deadbeef01234567">`,
			`<meta property="og:title" content="OPS-12 · Kura" />`,
			`<meta property="og:url" content="https://kura.example.com/w/ops/issue/OPS-12" />`,
			`<meta property="og:image" content="https://kura.example.com/social.png" />`,
		} {
			if !strings.Contains(string(page), want) {
				t.Errorf("the page lacks %s", want)
			}
		}

		// Text that somebody puts into a link never gets into the page.
		req2 := httptest.NewRequest(http.MethodGet, "/w/ops/issue/%22%3E%3Cb%3Eevil", nil)
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusOK || rec2.Header().Get("Content-Encoding") != "" || strings.Contains(rec2.Body.String(), "evil") {
			t.Fatalf("unexpected plain index response: code=%d headers=%v", rec2.Code, rec2.Header())
		}
	})

	t.Run("missing web app behaves as dev mode", func(t *testing.T) {
		empty := webApp(fstest.MapFS{".gitkeep": {}}, "")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		empty.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestAcceptsGzip(t *testing.T) {
	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{"gzip", true},
		{"deflate, gzip, br", true},
		{"GZIP;q=0.5", true},
		{"gzip;q=0", false},
		{"gzip;q=0, *;q=1", false},
		{"br, *;q=0.5", true},
		{"*;q=0", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if tc.header != "" {
			req.Header.Set("Accept-Encoding", tc.header)
		}
		if got := acceptsGzip(req); got != tc.want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

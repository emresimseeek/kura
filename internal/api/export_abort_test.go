package api

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestExportTempFileAndFailures(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		projID := w.p
		filesDir := filepath.Join(w.s.Cfg.DataDir, "files")

		// Leftover temp files are cleared at startup.
		if err := os.MkdirAll(filesDir, 0o700); err != nil {
			w.t.Fatal(err)
		}
		stale, err := os.CreateTemp(filesDir, "tmp-*")
		if err != nil {
			w.t.Fatal(err)
		}
		_ = stale.Close()
		w.s.Files.RemoveTemp(0)
		assertNoExportTempFiles(w.t, filesDir)

		// Plain and gzip exports set Content-Length, release DB connections, and remove temp files.
		for _, enc := range []string{"", "gzip"} {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+prefix+"/projects/"+projID+"/export?format=json", nil)
			req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
			if enc != "" {
				req.Header.Set("Accept-Encoding", enc)
			}
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				w.t.Fatalf("enc=%q status=%d body=%s", enc, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(rec.Body.Len()) {
				w.t.Fatalf("enc=%q Content-Length=%q, body len=%d", enc, got, rec.Body.Len())
			}
			if enc == "gzip" {
				if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
					w.t.Fatalf("Content-Encoding=%q, want gzip", got)
				}
				gr, err := gzip.NewReader(rec.Body)
				if err != nil {
					w.t.Fatalf("invalid gzip body: %v", err)
				}
				if _, err := io.ReadAll(gr); err != nil {
					w.t.Fatalf("gzip read error: %v", err)
				}
				_ = gr.Close()
			}
			if got := w.s.DB.Stats().InUse; got != 0 {
				w.t.Fatalf("enc=%q DB InUse=%d after export, want 0", enc, got)
			}
			assertNoExportTempFiles(w.t, filesDir)
		}

		// A cancelled request fails cleanly before headers commit, with no partial body, open tx, or temp file.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		req := httptest.NewRequestWithContext(cctx, http.MethodGet, "http://kura.test"+prefix+"/projects/"+projID+"/export?format=json", nil)
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			w.t.Fatalf("cancelled request returned 200: %s", rec.Body.String())
		}
		if got := rec.Header().Get("Content-Disposition"); got != "" {
			w.t.Fatalf("failed export set Content-Disposition=%q", got)
		}
		if strings.Contains(rec.Body.String(), `"format":"kura"`) {
			w.t.Fatalf("failed export returned partial document: %s", rec.Body.String())
		}
		if got := w.s.DB.Stats().InUse; got != 0 {
			w.t.Fatalf("DB InUse=%d after cancelled export, want 0", got)
		}
		assertNoExportTempFiles(w.t, filesDir)
	})
}

func assertNoExportTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "tmp-") {
			t.Fatalf("leftover temp file in %s: %s", dir, e.Name())
		}
	}
}

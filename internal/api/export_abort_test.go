package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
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

type failingResponseWriter struct {
	header http.Header
	status int
	err    error
	onErr  func()
}

func (w *failingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *failingResponseWriter) WriteHeader(code int) { w.status = code }

func (w *failingResponseWriter) Write([]byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.onErr != nil {
		w.onErr()
	}
	return 0, w.err
}

func TestDownloadClientDisconnectAndReadFailure(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()
		var log bytes.Buffer
		w.s.Log = slog.New(w.s.SelfErrorHandler(slog.NewTextHandler(&log, nil)))

		// Aborted writes on both export paths (io.Copy for json/csv, r.send for wiki zip) do not log "download failed".
		paths := []string{
			"/projects/" + w.p + "/export?format=json",
			"/spaces/" + w.ids["spaces"] + "/export",
		}
		for _, p := range paths {
			for _, tc := range []struct {
				name   string
				err    error
				cancel bool
			}{
				{"epipe", &net.OpError{Op: "write", Net: "tcp", Err: syscall.EPIPE}, false},
				{"connreset", syscall.ECONNRESET, false},
				{"canceled-write", errors.New("stream closed"), true},
			} {
				log.Reset()
				reqCtx, cancel := context.WithCancel(ctx)
				req := httptest.NewRequestWithContext(reqCtx, http.MethodGet, "http://kura.test"+prefix+p, nil)
				req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
				fw := &failingResponseWriter{err: tc.err}
				if tc.cancel {
					fw.onErr = cancel
				}
				w.ServeHTTP(fw, req)
				cancel()
				if strings.Contains(log.String(), "download failed") {
					t.Errorf("%s %s: unexpected download failed log: %s", p, tc.name, log.String())
				}
			}
		}

		// A real storage-side read failure during a wiki export still logs "download failed".
		log.Reset()
		f := must(w.s.AddFile(ctx, w.owner, "", w.ids["pages"], "note.txt", strings.NewReader("hello")))(w.t)
		blobPath := filepath.Join(w.s.Cfg.DataDir, "files", f.SHA256[:2], f.SHA256)
		if err := os.Remove(blobPath); err != nil {
			w.t.Fatal(err)
		}
		if err := os.Mkdir(blobPath, 0o700); err != nil {
			w.t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+prefix+"/spaces/"+w.ids["spaces"]+"/export", nil)
		req.Header.Set("Cookie", sessionCookie+"="+w.tokens["Olga"])
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if !strings.Contains(log.String(), "download failed") {
			t.Fatalf("expected download failed log on unreadable blob, got: %s", log.String())
		}

		// ECONNRESET from reading inside Download.Write (without a client write error) still logs "download failed".
		log.Reset()
		rr := &router{Server: w.Server}
		dReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://kura.test"+prefix+"/spaces/"+w.ids["spaces"]+"/export", nil)
		rr.send(httptest.NewRecorder(), dReq, service.Download{
			Name:  "wiki.zip",
			Type:  "application/zip",
			Write: func(io.Writer) error { return syscall.ECONNRESET },
		}, "attachment")
		if !strings.Contains(log.String(), "download failed") {
			t.Fatalf("expected download failed log on read-side ECONNRESET, got: %s", log.String())
		}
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

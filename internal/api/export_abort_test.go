package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestExportAbortOnMidStreamError(t *testing.T) {
	srv := &Server{s: &service.Service{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	r := &router{srv}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+prefix+"/projects/1/export", func(w http.ResponseWriter, req *http.Request) {
		mode := req.URL.Query().Get("mode")
		d := service.Download{
			Name: "OPS.json",
			Type: "application/json",
			Write: func(dst io.Writer) error {
				if mode == "before" {
					return errors.New("boom before bytes")
				}
				if _, err := dst.Write([]byte(`{"issues":[` + strings.Repeat(`{"a":1},`, 300))); err != nil {
					return err
				}
				return errors.New("boom mid-stream")
			},
		}
		r.send(w, req, d, "attachment")
	})

	ts := httptest.NewServer(srv.logged(compressed(mux)))
	defer ts.Close()

	t.Run("error before first byte returns 500", func(t *testing.T) {
		resp, err := ts.Client().Get(ts.URL + prefix + "/projects/1/export?mode=before")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", resp.StatusCode)
		}
	})

	for _, enc := range []string{"", "gzip"} {
		name := "error mid-stream plain"
		if enc != "" {
			name = "error mid-stream gzip"
		}
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, ts.URL+prefix+"/projects/1/export?mode=mid", nil)
			if err != nil {
				t.Fatal(err)
			}
			if enc != "" {
				req.Header.Set("Accept-Encoding", enc)
			}
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if _, err := io.ReadAll(resp.Body); err == nil {
				t.Fatalf("expected truncated transfer error, got clean EOF (headers=%v)", resp.Header)
			}
		})
	}
}

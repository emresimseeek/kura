package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

type captureErrHandler struct {
	slog.Handler
	errs []error
}

func (h *captureErrHandler) Handle(ctx context.Context, r slog.Record) error {
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "err" {
			if err, ok := a.Value.Any().(error); ok {
				h.errs = append(h.errs, err)
			}
		}
		return true
	})
	return h.Handler.Handle(ctx, r)
}

func dnsConnectError(t *testing.T) error {
	t.Helper()
	cfg, err := pgconn.ParseConfig("postgres://tester:wrong@db.test:5432/app?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.LookupFunc = func(context.Context, string) ([]string, error) {
		return nil, &net.DNSError{Err: "no such host", Name: "db.test", Server: "127.0.0.11:53", IsNotFound: true}
	}
	_, err = pgconn.ConnectConfig(t.Context(), cfg)
	if err == nil {
		t.Fatal("expected DNS connect error")
	}
	return err
}

func TestDatabaseUnavailableResponse(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		var log bytes.Buffer
		capHandler := &captureErrHandler{Handler: slog.NewTextHandler(&log, nil)}
		cfg := config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20, SecretKey: bytes.Repeat([]byte{7}, 32)}
		s, err := service.New(db, cfg, slog.New(capHandler), "test")
		if err != nil {
			t.Fatal(err)
		}
		s.Log = slog.New(s.SelfErrorHandler(capHandler))
		s.HTTP = servicetest.LocalHTTP(t)
		srv := New(s, fstest.MapFS{"index.html": {Data: []byte("app")}})
		t.Cleanup(srv.Shutdown)

		dbErr := dnsConnectError(t)
		r := &router{srv}
		route(r, "GET", "/test-unreachable", "Test unreachable", func(context.Context, service.Actor, *struct{}) (map[string]bool, error) {
			return nil, dbErr
		})
		raw(r, "GET", "/test-unreachable-raw", "Test unreachable raw", func(http.ResponseWriter, *http.Request, service.Actor) error {
			return dbErr
		})

		for _, path := range []string{prefix + "/test-unreachable", prefix + "/test-unreachable-raw"} {
			log.Reset()
			capHandler.errs = nil
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://kura.test"+path, nil)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)

			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s: status = %d (%s), want 503", path, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Retry-After"); got != retryAfterDatabase {
				t.Fatalf("%s: Retry-After = %q, want %q", path, got, retryAfterDatabase)
			}
			var problem Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
				t.Fatalf("%s: invalid problem JSON %q: %v", path, rec.Body.String(), err)
			}
			if problem.Code != "database_unavailable" || problem.Status != http.StatusServiceUnavailable {
				t.Fatalf("%s: problem = %+v, want 503 database_unavailable", path, problem)
			}
			if !strings.Contains(log.String(), "database unreachable") {
				t.Fatalf("%s: missing log line in %q", path, log.String())
			}
			if len(capHandler.errs) != 1 || !store.Unreachable(capHandler.errs[0]) {
				t.Fatalf("%s: logged errs = %v, want unreachable error", path, capHandler.errs)
			}
		}
	})
}

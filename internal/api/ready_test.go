package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestReadyEndpoint(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		var log bytes.Buffer
		cfg := config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20, SecretKey: bytes.Repeat([]byte{7}, 32)}
		s, err := service.New(db, cfg, slog.New(slog.NewTextHandler(&log, nil)), "test")
		if err != nil {
			t.Fatal(err)
		}
		s.HTTP = servicetest.LocalHTTP(t)
		srv := New(s, fstest.MapFS{"index.html": {Data: []byte("app")}})
		t.Cleanup(srv.Shutdown)

		call := func(method, path string, headers map[string]string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(t.Context(), method, "http://kura.test"+path, nil)
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			return rec
		}

		// Before startup marks the server ready, /ready returns 503 and is logged while /instance stays 200.
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			log.Reset()
			rec := call(method, prefix+"/ready", nil)
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("before ready %s /ready: status = %d (%s), want 503", method, rec.Code, rec.Body.String())
			}
			if method == http.MethodGet && !strings.Contains(rec.Body.String(), `"code":"not_ready"`) {
				t.Errorf("before ready GET /ready body = %s, want code not_ready", rec.Body.String())
			}
			if !strings.Contains(log.String(), "msg=request") {
				t.Errorf("503 %s /ready was not logged", method)
			}
		}
		if rec := call(http.MethodGet, prefix+"/instance", nil); rec.Code != http.StatusOK {
			t.Fatalf("before ready GET /instance: status = %d (%s), want 200", rec.Code, rec.Body.String())
		}

		// Once ready, anonymous GET/HEAD return 200 quietly; requests with auth/cookie are logged.
		s.SetReady()
		for _, tc := range []struct {
			name    string
			method  string
			headers map[string]string
			wantLog bool
		}{
			{name: "anonymous GET 200", method: http.MethodGet, wantLog: false},
			{name: "anonymous HEAD 200", method: http.MethodHead, wantLog: false},
			{name: "with authorization", method: http.MethodGet, headers: map[string]string{"Authorization": "Bearer bad"}, wantLog: true},
			{name: "with cookie", method: http.MethodGet, headers: map[string]string{"Cookie": "other=1"}, wantLog: true},
		} {
			log.Reset()
			rec := call(tc.method, prefix+"/ready", tc.headers)
			wantStatus := http.StatusOK
			if tc.headers["Authorization"] != "" {
				wantStatus = http.StatusUnauthorized
			}
			if rec.Code != wantStatus {
				t.Errorf("%s: status = %d (%s), want %d", tc.name, rec.Code, rec.Body.String(), wantStatus)
			}
			if tc.name == "anonymous GET 200" {
				var body service.Readiness
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !body.Ready {
					t.Errorf("GET /ready body = %s (err=%v), want ready=true", rec.Body.String(), err)
				}
			}
			if gotLog := strings.Contains(log.String(), "msg=request"); gotLog != tc.wantLog {
				t.Errorf("%s: logged = %v, want %v (log=%q)", tc.name, gotLog, tc.wantLog, log.String())
			}
		}

		// As soon as stopping begins through Service.Shutdown (shared with Server.Shutdown), /ready returns 503.
		s.Shutdown()
		log.Reset()
		rec := call(http.MethodGet, prefix+"/ready", nil)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"code":"not_ready"`) {
			t.Fatalf("while stopping GET /ready: status = %d (%s), want 503 not_ready", rec.Code, rec.Body.String())
		}
		if !strings.Contains(log.String(), "msg=request") {
			t.Error("503 while stopping was not logged")
		}
		if rec := call(http.MethodGet, prefix+"/instance", nil); rec.Code != http.StatusOK {
			t.Fatalf("while stopping GET /instance: status = %d (%s), want 200", rec.Code, rec.Body.String())
		}
	})
}

func TestReadyUsesServerShutdown(t *testing.T) {
	each(t, func(w *world) {
		w.s.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://kura.test"+prefix+"/ready", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /ready = %d (%s), want 200", rec.Code, rec.Body.String())
		}
		w.Shutdown()
		rec = httptest.NewRecorder()
		w.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://kura.test"+prefix+"/ready", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /ready after Server.Shutdown = %d (%s), want 503", rec.Code, rec.Body.String())
		}
	})
}

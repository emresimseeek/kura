package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthCheckLogging(t *testing.T) {
	each(t, func(w *world) {
		var log bytes.Buffer
		w.s.Log = slog.New(slog.NewTextHandler(&log, nil))

		cases := []struct {
			name    string
			method  string
			path    string
			headers map[string]string
			wantLog bool
		}{
			{name: "anonymous GET 200", method: http.MethodGet, path: prefix + "/instance", wantLog: false},
			{name: "anonymous HEAD 200", method: http.MethodHead, path: prefix + "/instance", wantLog: false},
			{name: "with authorization", method: http.MethodGet, path: prefix + "/instance", headers: map[string]string{"Authorization": "Bearer bad"}, wantLog: true},
			{name: "with session cookie", method: http.MethodGet, path: prefix + "/instance", headers: map[string]string{"Cookie": sessionCookie + "=abc"}, wantLog: true},
			{name: "with other cookie", method: http.MethodGet, path: prefix + "/instance", headers: map[string]string{"Cookie": "other=1"}, wantLog: true},
			{name: "other endpoint", method: http.MethodGet, path: prefix + "/me", wantLog: true},
		}
		for _, tc := range cases {
			log.Reset()
			req := httptest.NewRequestWithContext(w.t.Context(), tc.method, "http://kura.test"+tc.path, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			gotLog := strings.Contains(log.String(), "msg=request")
			if gotLog != tc.wantLog {
				t.Errorf("%s: status=%d logged=%v, want %v (log=%q)", tc.name, rec.Code, gotLog, tc.wantLog, log.String())
			}
		}

		req := httptest.NewRequest(http.MethodGet, "http://kura.test"+prefix+"/instance", nil)
		if isQuietHealthCheck(req, http.StatusInternalServerError) {
			t.Error("non-200 health check must be logged")
		}
		if isQuietHealthCheck(req, http.StatusServiceUnavailable) {
			t.Error("503 health check must be logged")
		}
	})
}

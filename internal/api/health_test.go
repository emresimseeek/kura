package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAutoupdateHealthEndpointAndWindow(t *testing.T) {
	each(t, func(w *world) {
		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		w.health.now = func() time.Time { return now }

		// Non-loopback and proxied requests are refused.
		for _, tc := range []struct {
			name   string
			remote string
			header map[string]string
		}{
			{name: "remote ip", remote: "172.18.0.5:4321"},
			{name: "forwarded for", remote: "127.0.0.1:4321", header: map[string]string{"X-Forwarded-For": "203.0.113.9"}},
			{name: "forwarded header", remote: "127.0.0.1:4321", header: map[string]string{"Forwarded": "for=203.0.113.9"}},
			{name: "real ip header", remote: "127.0.0.1:4321", header: map[string]string{"X-Real-IP": "203.0.113.9"}},
		} {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+internalHealthPath, nil)
			req.RemoteAddr = tc.remote
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s: status = %d, want 403", tc.name, rec.Code)
			}
		}

		// Record 1 error and 2 total requests; /ready and /instance must not count.
		w.health.record(http.StatusInternalServerError)
		w.health.record(http.StatusOK)
		readyReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+prefix+"/ready", nil)
		readyRec := httptest.NewRecorder()
		w.ServeHTTP(readyRec, readyReq)

		readHealth := func() HealthStatus {
			t.Helper()
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+internalHealthPath, nil)
			req.RemoteAddr = "127.0.0.1:54321"
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("loopback health status = %d (%s), want 200", rec.Code, rec.Body.String())
			}
			var st HealthStatus
			if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
				t.Fatalf("decode health: %v (%s)", err, rec.Body.String())
			}
			return st
		}

		st := readHealth()
		if !st.Ready || st.WindowSeconds != HealthWindowSeconds || st.Errors != 1 || st.Total != 2 {
			t.Fatalf("health = %+v, want ready=true window=600 errors=1 total=2", st)
		}

		// After 10 minutes the old bucket expires.
		now = now.Add(10*time.Minute + 5*time.Second)
		st = readHealth()
		if st.Errors != 0 || st.Total != 0 {
			t.Fatalf("expired health = %+v, want errors=0 total=0", st)
		}

		// After shutdown, ready turns false.
		w.Shutdown()
		st = readHealth()
		if st.Ready {
			t.Fatal("expected ready=false after shutdown")
		}
	})
}

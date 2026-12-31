package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/emresimseeek/kura/internal/service"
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

// The update script goes back to the old version when many requests fail. What
// another server answers, and what a client sends, says nothing about the version.
func TestHealthCountsOnlyFaultsOfTheServer(t *testing.T) {
	each(t, func(w *world) {
		notJira := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			_, _ = rw.Write([]byte("hello"))
		}))
		defer notJira.Close()
		w.s.Cfg.ImportPrivateHosts = []string{strings.TrimPrefix(notJira.URL, "http://")}
		body, err := json.Marshal(map[string]string{"kind": "jira_server", "address": notJira.URL, "token": "made-up"})
		if err != nil {
			w.t.Fatal(err)
		}
		connect := endpoint{method: "POST", url: prefix + "/workspaces/" + w.ws + "/import-connections", body: body, kind: "application/json"}
		if status, answer := w.call(connect, w.session("Mia")); status != http.StatusBadGateway {
			w.t.Fatalf("a source that is not Jira: %d %s", status, answer)
		}
		// Bytes that no database takes are no fault either.
		issue := endpoint{method: "POST", url: prefix + "/projects/" + w.p + "/issues", body: []byte("{\"title\":\"a\\u0000b\xff\"}"), kind: "application/json"}
		if status, answer := w.call(issue, w.session("Mia")); status != http.StatusOK {
			w.t.Fatalf("a title with a NUL and a broken byte: %d %s", status, answer)
		}
		search := endpoint{method: "GET", url: prefix + "/workspaces/" + w.ws + "/search?q=%00%ff"}
		if status, answer := w.call(search, w.session("Mia")); status >= http.StatusInternalServerError {
			w.t.Fatalf("a search for such bytes: %d %s", status, answer)
		}
		errs, total := w.health.snapshot()
		if errs != 0 || total != 3 {
			w.t.Fatalf("errors %d of %d, want none of 3", errs, total)
		}

		// Somebody who leaves in the middle of a request.
		srv := httptest.NewServer(w.Server)
		defer srv.Close()
		mia := w.session("Mia")
		for _, path := range []string{prefix + "/auth/login", prefix + "/issues/" + w.ids["issues"] + "/files?name=a.txt", "/oauth/token"} {
			conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
			if err != nil {
				w.t.Fatal(err)
			}
			fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: kura.test\r\nCookie: %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"email\":", path, mia["Cookie"])
			if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
				w.t.Fatal(err)
			}
			answer, _ := io.ReadAll(conn)
			_ = conn.Close()
			if len(answer) == 0 || strings.Contains(string(answer), " 500 ") {
				w.t.Errorf("%s with half a body: %.120q", path, answer)
			}
		}
		gone, leave := context.WithCancel(w.t.Context())
		leave()
		r := httptest.NewRequestWithContext(gone, http.MethodPost, "http://kura.test/oauth/revoke", strings.NewReader("token="+service.OAuthAccessPrefix+"x"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w.ServeHTTP(httptest.NewRecorder(), r)
		if errs, _ := w.health.snapshot(); errs != 0 {
			w.t.Fatalf("after clients that left: %d errors", errs)
		}

		// A panic is a fault of the server. A database that cannot be reached
		// is no error of a request, but the server is not ready then.
		_, unreachable := pgx.Connect(w.t.Context(), "postgres://kura@127.0.0.1:1/kura?sslmode=disable")
		for _, h := range []http.HandlerFunc{
			func(rw http.ResponseWriter, _ *http.Request) { w.writeFailure(rw, unreachable) },
			func(http.ResponseWriter, *http.Request) { panic("made up") },
		} {
			w.logged(h).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(w.t.Context(), http.MethodGet, "http://kura.test"+prefix+"/me", nil))
		}
		if errs, _ := w.health.snapshot(); errs != 1 {
			w.t.Fatalf("after a database that is not there and a panic: %d errors", errs)
		}
		ready := func() (out HealthStatus) {
			r := httptest.NewRequestWithContext(w.t.Context(), http.MethodGet, "http://127.0.0.1:8080"+internalHealthPath, nil)
			r.RemoteAddr = "127.0.0.1:54321"
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, r)
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				w.t.Fatal(err)
			}
			return out
		}
		if !ready().Ready {
			w.t.Error("not ready with its database")
		}
		if err := w.s.DB.Close(); err != nil {
			w.t.Fatal(err)
		}
		if ready().Ready {
			w.t.Error("ready without its database")
		}
	})
}

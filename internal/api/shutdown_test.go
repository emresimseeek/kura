package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/emresimseeek/kura/internal/service"
)

func TestShutdownEndsWaitsWithoutWork(t *testing.T) {
	each(t, func(w *world) {
		ctx := w.t.Context()

		code := must(w.s.CreateRunnerCode(ctx, w.owner))(w.t)
		paired := must(w.s.PairRunner(ctx, service.PairRunnerInput{
			Code: code.Code, Name: "ShutdownBox", Platform: "linux/amd64", Version: "2.3.0",
		}, "192.0.2.1"))(w.t)

		_, keyTok, err := w.s.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			Name:   "WakeParent",
			Scopes: []string{service.ScopeRead},
		})
		must(keyTok, err)(w.t)
		parent, err := w.s.KeyActor(ctx, keyTok, "api", "192.0.2.1")
		must(parent, err)(w.t)
		wk := must(w.s.CreateWakeKey(ctx, w.owner, parent.KeyID))(w.t)

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			w.t.Fatal(err)
		}
		httpSrv := &http.Server{Handler: w.Server}
		defer httpSrv.Close()
		serveErr := make(chan error, 1)
		go func() { serveErr <- httpSrv.Serve(ln) }()
		baseURL := "http://" + ln.Addr().String()

		// 1. Open browser live connection.
		wsHeader := http.Header{"Origin": {baseURL}, "Cookie": {sessionCookie + "=" + w.tokens["Olga"]}}
		wsConn, _, err := websocket.Dial(ctx, baseURL+prefix+"/live", &websocket.DialOptions{HTTPHeader: wsHeader})
		if err != nil {
			w.t.Fatal(err)
		}
		defer wsConn.CloseNow()
		liveClosed := make(chan error, 1)
		go func() {
			_, _, err := wsConn.Read(ctx)
			liveClosed <- err
		}()

		type httpRes struct {
			status int
			body   []byte
			err    error
		}
		postJSON := func(path, token, body string) <-chan httpRes {
			ch := make(chan httpRes, 1)
			go func() {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, strings.NewReader(body))
				if err != nil {
					ch <- httpRes{err: err}
					return
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+token)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					ch <- httpRes{err: err}
					return
				}
				defer resp.Body.Close()
				raw, err := io.ReadAll(resp.Body)
				ch <- httpRes{status: resp.StatusCode, body: raw, err: err}
			}()
			return ch
		}

		// 2. Open runner long-poll and wake long-poll.
		runnerCh := postJSON(prefix+"/runner/poll", paired.Token, `{"instance":"shut-1","version":"2.3.0","platform":"linux/amd64","programs":{"codex":{"version":"1.0","signed_in":true,"detail":""}},"free":1,"build_ready":false}`)
		wakeCh := postJSON(prefix+"/wake/poll", wk.Token, `{"session_id":"shut-s1","wait_seconds":25}`)

		// Wait until both polls have registered their state (fail at once if either returns early).
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				w.t.Fatalf("polls did not register: %v", ctx.Err())
			case r := <-runnerCh:
				w.t.Fatalf("runner poll returned early: status=%d err=%v body=%s", r.status, r.err, r.body)
			case r := <-wakeCh:
				w.t.Fatalf("wake poll returned early: status=%d err=%v body=%s", r.status, r.err, r.body)
			case <-tick.C:
			}
			var pollSeq int64
			var wakeSessions int
			err1 := w.s.DB.Q().Get(ctx, &pollSeq, `SELECT poll_seq FROM runners WHERE id = ?`, paired.Runner.ID)
			err2 := w.s.DB.Q().Get(ctx, &wakeSessions, `SELECT COUNT(*) FROM wake_sessions WHERE connection_id = ? AND session_id = 'shut-s1'`, parent.KeyID)
			if err1 == nil && pollSeq > 0 && err2 == nil && wakeSessions > 0 {
				break
			}
		}

		// Follow the exact shutdown order from cmd/kura/main.go.
		w.Shutdown()
		if err := httpSrv.Shutdown(ctx); err != nil {
			w.t.Fatalf("httpSrv.Shutdown: %v", err)
		}
		w.Goodbye()
		if err := <-serveErr; err != http.ErrServerClosed {
			w.t.Fatalf("Serve returned %v, want http.ErrServerClosed", err)
		}

		if err := <-liveClosed; websocket.CloseStatus(err) != websocket.StatusGoingAway {
			w.t.Errorf("live connection ended with %v, want StatusGoingAway", err)
		}

		rRes := <-runnerCh
		if rRes.err != nil || rRes.status != http.StatusOK {
			w.t.Fatalf("runner poll failed: status=%d err=%v body=%s", rRes.status, rRes.err, rRes.body)
		}
		var runnerOut service.RunnerPollOutput
		if err := json.Unmarshal(rRes.body, &runnerOut); err != nil {
			w.t.Fatalf("decode runner poll: %v (%s)", err, rRes.body)
		}
		if len(runnerOut.Jobs) != 0 || len(runnerOut.Inputs) != 0 || len(runnerOut.Stop) != 0 || runnerOut.Disk != nil {
			w.t.Fatalf("runner poll returned work during shutdown: %+v", runnerOut)
		}

		wRes := <-wakeCh
		if wRes.err != nil || wRes.status != http.StatusOK {
			w.t.Fatalf("wake poll failed: status=%d err=%v body=%s", wRes.status, wRes.err, wRes.body)
		}
		var wakeOut service.WakePollOutput
		if err := json.Unmarshal(wRes.body, &wakeOut); err != nil {
			w.t.Fatalf("decode wake poll: %v (%s)", err, wRes.body)
		}
		if wakeOut.Count != 0 || len(wakeOut.Items) != 0 || wakeOut.Replaced {
			w.t.Fatalf("wake poll returned work during shutdown: %+v", wakeOut)
		}

		// After shutdown, valid requests answer empty, invalid input returns 422, and bad auth returns 401.
		for _, tc := range []struct {
			name   string
			path   string
			token  string
			body   string
			status int
		}{
			{"runner valid after stop", prefix + "/runner/poll", paired.Token, `{"instance":"shut-2","free":1,"build_ready":false}`, http.StatusOK},
			{"runner invalid after stop", prefix + "/runner/poll", paired.Token, `{"instance":"","build_ready":false}`, http.StatusUnprocessableEntity},
			{"runner unauth after stop", prefix + "/runner/poll", "bad", `{"instance":"shut-2","free":1,"build_ready":false}`, http.StatusUnauthorized},
			{"wake valid after stop", prefix + "/wake/poll", wk.Token, `{"session_id":"shut-s2","wait_seconds":25}`, http.StatusOK},
			{"wake invalid after stop", prefix + "/wake/poll", wk.Token, `{"session_id":""}`, http.StatusUnprocessableEntity},
			{"wake unauth after stop", prefix + "/wake/poll", "bad", `{"session_id":"shut-s2","wait_seconds":0}`, http.StatusUnauthorized},
		} {
			req := httptest.NewRequest(http.MethodPost, "http://kura.test"+tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				w.t.Errorf("%s: status = %d (%s), want %d", tc.name, rec.Code, rec.Body.String(), tc.status)
			}
		}
	})
}

func TestShutdownFinishesGitWebhooks(t *testing.T) {
	t.Run("queued", func(t *testing.T) {
		each(t, func(w *world) {
			ctx := w.t.Context()
			var pipes [gitMessages]*io.PipeWriter
			done := make(chan struct{}, gitMessages)
			for i := range gitMessages {
				pr, pw := io.Pipe()
				pipes[i] = pw
				defer pw.Close()
				go func() {
					defer func() { done <- struct{}{} }()
					req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://kura.test"+prefix+"/git/github/missing/events", pr)
					req.ContentLength = -1
					req.RemoteAddr = "192.0.2.10:1234"
					w.ServeHTTP(httptest.NewRecorder(), req)
				}()
				// Synchronous unbuffered pipe write unblocks only once the handler acquired a turn and called Read.
				if _, err := pw.Write([]byte("{}")); err != nil {
					w.t.Fatalf("pipe %d write failed: %v", i, err)
				}
			}

			// The 5th webhook waits for one of the 4 occupied turns.
			started := make(chan struct{})
			fifth := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://kura.test"+prefix+"/git/github/missing/events", strings.NewReader("{}"))
				req.RemoteAddr = "192.0.2.10:1234"
				rec := httptest.NewRecorder()
				close(started)
				w.ServeHTTP(rec, req)
				fifth <- rec
			}()
			<-started

			w.Shutdown()
			// Release one occupied turn so the queued webhook can finish.
			_ = pipes[0].Close()

			rec := <-fifth
			// Unknown account with no signature reaches ReceiveGitMessage and returns 401 unauthenticated.
			if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "unauthenticated") {
				w.t.Errorf("queued webhook during shutdown returned %d (%s), want 401 unauthenticated", rec.Code, rec.Body.String())
			}

			for _, pw := range pipes[1:] {
				_ = pw.Close()
			}
			for range gitMessages {
				<-done
			}
		})
	})

	t.Run("free_turn", func(t *testing.T) {
		each(t, func(w *world) {
			w.Shutdown()
			req := httptest.NewRequestWithContext(w.t.Context(), http.MethodPost, "http://kura.test"+prefix+"/git/github/missing/events", strings.NewReader("{}"))
			req.RemoteAddr = "192.0.2.11:1234"
			rec := httptest.NewRecorder()
			w.ServeHTTP(rec, req)
			// Unknown account with no signature reaches ReceiveGitMessage and returns 401 unauthenticated.
			if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "unauthenticated") {
				w.t.Errorf("webhook after shutdown with free turn returned %d (%s), want 401 unauthenticated", rec.Code, rec.Body.String())
			}
		})
	})
}

func TestWakeHookBackoffOnTransientError(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "web", "public", "hooks", "wake.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	wakeDir := t.TempDir()
	binDir := t.TempDir()
	sleepLog := filepath.Join(t.TempDir(), "sleeps.txt")
	stubSleep := filepath.Join(binDir, "sleep")
	if err := os.WriteFile(stubSleep, []byte("#!/bin/sh\nprintf '%s\\n' \"$1\" >> \"$SLEEP_LOG\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wakeDir, "wake-key"), []byte("kura_wk_retry_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wakeDir, "wake-url"), []byte(srv.URL+"/api/v1/wake/poll\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("sh", script, "wait")
	cmd.Env = append(os.Environ(),
		"KURA_WAKE_DIR="+wakeDir,
		"SLEEP_LOG="+sleepLog,
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	cmd.Stdin = bytes.NewReader([]byte(`{"session_id":"retry-s1","hook_event_name":"SessionStart"}`))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("wake.sh failed: %v\n%s", err, out)
	}
	if got := attempts.Load(); got != 4 {
		t.Fatalf("attempts = %d, want 4", got)
	}
	raw, err := os.ReadFile(sleepLog)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(raw)); strings.Join(got, ",") != "2,15,30" {
		t.Fatalf("retry delays = %v, want [2 15 30]", got)
	}
}

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

type logRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

type captureLogHandler struct {
	mu      sync.Mutex
	records []logRecord
	onError chan logRecord
}

func newCaptureLogHandler() *captureLogHandler {
	return &captureLogHandler{onError: make(chan logRecord, 16)}
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	rec := logRecord{level: r.Level, msg: r.Message, attrs: map[string]string{}}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.String()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, rec)
	h.mu.Unlock()
	if r.Level >= slog.LevelError {
		select {
		case h.onError <- rec:
		default:
		}
	}
	return nil
}

func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureLogHandler) snapshot() []logRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]logRecord, len(h.records))
	copy(out, h.records)
	return out
}

type fakeClock struct {
	mu     sync.Mutex
	cur    time.Time
	sleeps []time.Duration
	after  func(n int, cur time.Time) error
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{cur: start}
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *fakeClock) sleep(ctx context.Context, d time.Duration) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.mu.Lock()
	c.cur = c.cur.Add(d)
	c.sleeps = append(c.sleeps, d)
	n := len(c.sleeps)
	elapsed := c.cur
	fn := c.after
	c.mu.Unlock()
	if fn != nil {
		return fn(n, elapsed)
	}
	return nil
}

func (c *fakeClock) snapshotSleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]time.Duration, len(c.sleeps))
	copy(out, c.sleeps)
	return out
}

func writeProxyForbidden(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(status)
	_, _ = w.Write([]byte("<html><body><h1>Access denied</h1></body></html>"))
}

func intPtrVal(v int) *int { return &v }

func TestProxyAuthRetriesWithGrowingPausesAndGivesUp(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_proxy_giveup")
	var reqCount atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, _ *http.Request, _ PollRequest) bool {
		reqCount.Add(1)
		writeProxyForbidden(w, http.StatusForbidden)
		return true
	}

	start := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(start)
	logs := newCaptureLogHandler()
	dir := t.TempDir()

	r, err := New(Options{
		Dir:            dir,
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_proxy_giveup", Name: "box"},
		Log:            slog.New(logs),
		Now:            clk.now,
		Sleep:          clk.sleep,
		Jitter:         func(d time.Duration) time.Duration { return d },
		InitialBackoff: time.Second,
		MaxBackoff:     30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	errRec := <-logs.onError

	// Process must stay alive after giving up.
	select {
	case runErr := <-done:
		t.Fatalf("runner exited after giving up: %v", runErr)
	default:
	}

	// Verify backoff sequence grows up to 5 minutes (not capped at MaxBackoff=30s).
	sleeps := clk.snapshotSleeps()
	wantHead := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		32 * time.Second,
		64 * time.Second,
		128 * time.Second,
		256 * time.Second,
		5 * time.Minute,
		5 * time.Minute,
		5 * time.Minute,
	}
	if len(sleeps) < len(wantHead) {
		t.Fatalf("expected at least %d sleeps, got %d", len(wantHead), len(sleeps))
	}
	for i, w := range wantHead {
		if sleeps[i] != w {
			t.Fatalf("sleep[%d] = %v, want %v", i, sleeps[i], w)
		}
	}
	for i, d := range sleeps {
		if d > 5*time.Minute {
			t.Fatalf("sleep[%d] = %v exceeds 5m cap", i, d)
		}
	}
	if got := clk.now().Sub(start); got != 24*time.Hour {
		t.Fatalf("gave up after %v, want 24h", got)
	}

	// Warning logs must say that something in front of Kura answered.
	warnSawProxy := false
	errCount := 0
	for _, rec := range logs.snapshot() {
		if rec.level == slog.LevelWarn && strings.Contains(rec.attrs["err"], "something in front of Kura") {
			warnSawProxy = true
		}
		if rec.level == slog.LevelError {
			errCount++
		}
	}
	if !warnSawProxy {
		t.Fatal("expected warning log stating something in front of Kura answered")
	}
	if errCount != 1 {
		t.Fatalf("expected 1 error log on give-up, got %d", errCount)
	}
	if !strings.Contains(errRec.msg, "something in front of Kura") || !strings.Contains(errRec.msg, "restart") || !strings.Contains(errRec.msg, "proxy_retry_hours") {
		t.Fatalf("unexpected give-up message: %q", errRec.msg)
	}

	// State is persisted with mode 0600, ignored by listJobStates, and shown by Inspect.
	statePath := proxyBlockStatePath(r.stateDir)
	if runtime.GOOS != "windows" {
		st, statErr := os.Stat(statePath)
		if statErr != nil {
			t.Fatal(statErr)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("proxy_block.json mode = %o, want 0600", st.Mode().Perm())
		}
	}
	if states, listErr := listJobStates(r.stateDir); listErr != nil || len(states) != 0 {
		t.Fatalf("listJobStates must ignore proxy_block.json, got %d (err=%v)", len(states), listErr)
	}
	rep := Inspect(context.Background(), dir, nil)
	if rep.ProxyBlocked != errRec.msg {
		t.Fatalf("Inspect.ProxyBlocked = %q, want %q", rep.ProxyBlocked, errRec.msg)
	}

	// After giving up, no sender may issue HTTP requests (including final poll on shutdown).
	countAfterGiveUp := reqCount.Load()
	r.builds.mu.Lock()
	r.builds.reportBuf = append(r.builds.reportBuf, BuildReport{ID: "b1", JobID: "j1", State: "done"})
	r.builds.mu.Unlock()
	r.builds.flushReports(context.Background())

	endReq := EndRequest{Attempt: 1, Outcome: OutcomeDone}
	sp, _, err := newStepSpool(filepath.Join(r.stateDir, "job-g.spool"), defaultSpoolBytes, defaultSpoolSteps)
	if err != nil {
		t.Fatal(err)
	}
	pe := &pendingEnd{jobID: "job-g", attempt: 1, state: jobState{JobID: "job-g", Attempt: 1, PendingEnd: &endReq}, spool: sp}
	r.mu.Lock()
	r.pendingEnds["job-g"] = pe
	r.mu.Unlock()
	r.flushPendingEnds(context.Background())

	r.wakePoll()
	if !errors.Is(r.client.SendSteps(context.Background(), "job-g", StepsRequest{Attempt: 1}), errProxyBlocked) {
		t.Fatal("SendSteps must be refused after giving up")
	}
	if _, qErr := r.client.HasOpenQuestion(context.Background(), "job-g", 1); !errors.Is(qErr, errProxyBlocked) {
		t.Fatal("HasOpenQuestion must be refused after giving up")
	}
	if _, uErr := r.client.UploadScreenshot(context.Background(), "job-g", 1, "a.png", "", []byte("x")); !errors.Is(uErr, errProxyBlocked) {
		t.Fatal("UploadScreenshot must be refused after giving up")
	}

	r.builds.mu.Lock()
	keptReports := len(r.builds.reportBuf)
	r.builds.mu.Unlock()
	if keptReports != 1 {
		t.Fatalf("expected build report kept after give-up, got %d", keptReports)
	}
	if !r.hasPendingEnds() {
		t.Fatal("expected pendingEnd kept after give-up")
	}

	// Canceling exits cleanly without a final poll.
	cancel()
	if runErr := <-done; runErr != nil {
		t.Fatalf("Run after cancel returned %v, want nil", runErr)
	}
	if got := reqCount.Load(); got != countAfterGiveUp {
		t.Fatalf("requests sent after giving up: before=%d after=%d", countAfterGiveUp, got)
	}
	fs.mu.Lock()
	nonPoll := len(fs.steps) + len(fs.ends) + len(fs.sessions) + len(fs.acks)
	fs.mu.Unlock()
	if nonPoll != 0 {
		t.Fatalf("expected 0 non-poll requests, got %d", nonPoll)
	}

	// Manual restart clears the persisted given-up state and polls again.
	r2, err := New(Options{
		Dir:            dir,
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_proxy_giveup", Name: "box"},
		Now:            clk.now,
		Sleep:          func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		Jitter:         func(d time.Duration) time.Duration { return d },
		InitialBackoff: time.Second,
		MaxBackoff:     30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	cleared := make(chan struct{})
	var once sync.Once
	fs.mu.Lock()
	fs.pollHook = func(w http.ResponseWriter, _ *http.Request, _ PollRequest) bool {
		_ = json.NewEncoder(w).Encode(PollResponse{})
		once.Do(func() { close(cleared) })
		return true
	}
	fs.mu.Unlock()
	done2 := make(chan error, 1)
	go func() { done2 <- r2.Run(ctx2) }()
	<-cleared
	if rep2 := Inspect(context.Background(), dir, nil); rep2.ProxyBlocked != "" {
		t.Fatalf("expected ProxyBlocked cleared after restart, got %q", rep2.ProxyBlocked)
	}
	cancel2()
	if err := <-done2; err != nil {
		t.Fatalf("restarted Run returned %v", err)
	}
}

func TestProxyAuthGoodAnswerResetsAndLostConnectionIsSeparate(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_proxy_reset")
	start := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(start)
	logs := newCaptureLogHandler()

	// Sequence:
	// 1-2: proxy 403 (starts timer at t=0, pauses 1s, 2s -> t=3s)
	// 3-8: Kura 503 (lost connection style: pauses 1s,2s,4s,8s,16s,30s -> capped at 30s; does not reset or trigger give-up)
	// 9:   proxy 403 at t=64s (pause continues from 4s -> t=68s)
	// 10:  200 OK (resets timer and proxy backoff)
	// 11+: proxy 401 starting at t=68s (pause restarts at 1s; gives up at t=68s + 24h)
	var polls atomic.Int32
	var okAt time.Time
	var mu sync.Mutex
	fs.pollHook = func(w http.ResponseWriter, _ *http.Request, _ PollRequest) bool {
		n := polls.Add(1)
		switch {
		case n <= 2:
			writeProxyForbidden(w, http.StatusForbidden)
		case n <= 8:
			fs.writeProblem(w, http.StatusServiceUnavailable, "unavailable", "down")
		case n == 9:
			writeProxyForbidden(w, http.StatusForbidden)
		case n == 10:
			mu.Lock()
			okAt = clk.now()
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(PollResponse{})
		default:
			writeProxyForbidden(w, http.StatusUnauthorized)
		}
		return true
	}

	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_proxy_reset", Name: "box"},
		Log:            slog.New(logs),
		Now:            clk.now,
		Sleep:          clk.sleep,
		Jitter:         func(d time.Duration) time.Duration { return d },
		InitialBackoff: time.Second,
		MaxBackoff:     30 * time.Second,
		IdlePollPause:  time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	<-logs.onError
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}

	sleeps := clk.snapshotSleeps()
	// Sleeps 0..1: proxy 403 -> 1s, 2s
	// Sleeps 2..7: 503 -> 1s, 2s, 4s, 8s, 16s, 30s (capped at MaxBackoff=30s)
	// Sleep 8:     proxy 403 -> 4s (continued from 2s)
	// Sleep 9:     IdlePollPause after 200 OK -> 1s
	// Sleep 10..:  proxy 401 after reset -> 1s, 2s, 4s, ...
	want := []time.Duration{
		1 * time.Second, 2 * time.Second,
		1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second,
		4 * time.Second,
		1 * time.Second,
		1 * time.Second, 2 * time.Second, 4 * time.Second,
	}
	if len(sleeps) < len(want) {
		t.Fatalf("got %d sleeps, want >= %d", len(sleeps), len(want))
	}
	for i, w := range want {
		if sleeps[i] != w {
			t.Fatalf("sleep[%d] = %v, want %v (all=%v)", i, sleeps[i], w, sleeps[:len(want)])
		}
	}
	mu.Lock()
	resetBase := okAt.Add(time.Second)
	mu.Unlock()
	if got := clk.now().Sub(resetBase); got != 24*time.Hour {
		t.Fatalf("gave up %v after post-reset 401 started, want 24h (now=%v resetBase=%v)", got, clk.now(), resetBase)
	}
}

func TestPlainLostConnectionNeverGivesUp(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_503_forever")
	start := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(start)
	stopAfter := start.Add(26 * time.Hour)
	clk.after = func(_ int, cur time.Time) error {
		if !cur.Before(stopAfter) {
			return context.Canceled
		}
		return nil
	}
	fs.pollHook = func(w http.ResponseWriter, _ *http.Request, _ PollRequest) bool {
		fs.writeProblem(w, http.StatusServiceUnavailable, "unavailable", "down")
		return true
	}

	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_503_forever", Name: "box"},
		Log:            slog.New(newCaptureLogHandler()),
		Now:            clk.now,
		Sleep:          clk.sleep,
		Jitter:         func(d time.Duration) time.Duration { return d },
		InitialBackoff: time.Second,
		MaxBackoff:     30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if r.isProxyBlocked() {
		t.Fatal("plain 503 must never trigger proxy give-up")
	}
	for i, d := range clk.snapshotSleeps() {
		if d > 30*time.Second {
			t.Fatalf("503 sleep[%d] = %v exceeds MaxBackoff 30s", i, d)
		}
	}
}

func TestProxyAuthZeroNeverGivesUp(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_proxy_zero")
	start := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(start)
	stopAfter := start.Add(48 * time.Hour)
	clk.after = func(_ int, cur time.Time) error {
		if !cur.Before(stopAfter) {
			return context.Canceled
		}
		return nil
	}
	fs.pollHook = func(w http.ResponseWriter, _ *http.Request, _ PollRequest) bool {
		writeProxyForbidden(w, http.StatusForbidden)
		return true
	}

	dir := t.TempDir()
	cfg := Config{
		ServerURL:       fs.srv.URL,
		Token:           "kura_runner_proxy_zero",
		Name:            "box",
		ProxyRetryHours: intPtrVal(0),
	}
	if err := SaveConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Options{
		Dir:            dir,
		Config:         loaded,
		Log:            slog.New(newCaptureLogHandler()),
		Now:            clk.now,
		Sleep:          clk.sleep,
		Jitter:         func(d time.Duration) time.Duration { return d },
		InitialBackoff: time.Second,
		MaxBackoff:     30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if r.isProxyBlocked() {
		t.Fatal("proxy_retry_hours=0 must never give up")
	}
	if rep := Inspect(context.Background(), dir, nil); rep.ProxyBlocked != "" {
		t.Fatalf("unexpected ProxyBlocked: %q", rep.ProxyBlocked)
	}
	if clk.now().Sub(start) < 48*time.Hour {
		t.Fatalf("expected >=48h elapsed, got %v", clk.now().Sub(start))
	}
	for i, d := range clk.snapshotSleeps() {
		if d > 5*time.Minute {
			t.Fatalf("sleep[%d] = %v exceeds 5m cap", i, d)
		}
	}
}

func TestKura401And403EndRunnerWithErrorText(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
		detail string
	}{
		{"401", http.StatusUnauthorized, "unauthorized", "token revoked by owner"},
		{"403", http.StatusForbidden, "forbidden", "runner disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFakeServer(t, "kura_runner_auth_fail")
			fs.pollHook = func(w http.ResponseWriter, _ *http.Request, _ PollRequest) bool {
				fs.writeProblem(w, tc.status, tc.code, tc.detail)
				return true
			}
			logs := newCaptureLogHandler()
			r, err := New(Options{
				Dir:    t.TempDir(),
				Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_auth_fail", Name: "box"},
				Log:    slog.New(logs),
			})
			if err != nil {
				t.Fatal(err)
			}
			err = r.Run(context.Background())
			if !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("got %v, want ErrUnauthorized", err)
			}
			if r.isProxyBlocked() {
				t.Fatal("Kura 401/403 must end runner, not enter proxy-blocked state")
			}
			found := false
			for _, rec := range logs.snapshot() {
				if rec.level == slog.LevelError && rec.msg == "runner token rejected" && strings.Contains(rec.attrs["err"], tc.detail) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected error log keeping detail %q, got %+v", tc.detail, logs.snapshot())
			}
		})
	}
}

func TestProxyAuthDoesNotStopRunningJobAndKeepsSteps(t *testing.T) {
	const token = "kura_runner_job_proxy"
	var blockSteps atomic.Bool
	blockSteps.Store(true)
	stepBlocked := make(chan struct{}, 1)
	keptStepSeen := make(chan struct{}, 1)
	endCh := make(chan EndRequest, 4)
	proxyPollSeen := make(chan struct{}, 1)
	finishSess := make(chan struct{})
	started := make(chan struct{})
	var ending atomic.Bool
	var polls atomic.Int32

	var srvURL string
	stopPoll := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/runner/poll":
			var req PollRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if ending.Load() {
				_ = json.NewEncoder(w).Encode(PollResponse{})
				return
			}
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-p1", Attempt: 1, Key: "k", MCPURL: srvURL + "/mcp",
						Issue:   JobIssue{ID: "i-p1", Key: "KUR-150", Title: "Proxy"},
						Project: JobProject{Key: "KUR", Rights: RightsLocal},
						Program: program.Codex,
					}},
				})
			case 2:
				writeProxyForbidden(w, http.StatusForbidden)
				select {
				case proxyPollSeen <- struct{}{}:
				default:
				}
			default:
				select {
				case <-stopPoll:
				case <-r.Context().Done():
				}
			}
		case strings.HasSuffix(r.URL.Path, "/steps"):
			if blockSteps.Load() {
				writeProxyForbidden(w, http.StatusForbidden)
				select {
				case stepBlocked <- struct{}{}:
				default:
				}
				return
			}
			var req StepsRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			for _, item := range req.Steps {
				if item.Body == "kept-step" {
					select {
					case keptStepSeen <- struct{}{}:
					default:
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case strings.HasSuffix(r.URL.Path, "/end"):
			var req EndRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			endCh <- req
			_ = json.NewEncoder(w).Encode(map[string]any{})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stopPoll) })
	srvURL = srv.URL

	sess := newFakeSession("sess-proxy")
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(context.Context, program.Spec) (*fakeSession, error) {
			close(started)
			go func() {
				sess.events <- program.Event{Kind: program.Text, Title: "note", Body: "kept-step", At: time.UnixMilli(1000)}
				<-finishSess
				sess.res = program.Result{Outcome: program.Done, Detail: "ok"}
				close(sess.events)
			}()
			return sess, nil
		},
	}

	start := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(start)
	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: srv.URL, Token: token, Name: "box"},
		Programs:       map[string]program.Program{program.Codex: prog},
		Now:            clk.now,
		Sleep:          func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		Jitter:         func(d time.Duration) time.Duration { return d },
		StepFlushDelay: time.Millisecond,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     5 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	<-started
	<-proxyPollSeen
	<-stepBlocked

	sess.mu.Lock()
	stopped := sess.stopped
	sess.mu.Unlock()
	if stopped {
		t.Fatal("running job must not be stopped by proxy 403")
	}

	// Lift the proxy block; kept step must arrive intact.
	blockSteps.Store(false)
	<-keptStepSeen
	close(finishSess)
	end := <-endCh
	if end.Outcome != OutcomeDone {
		t.Fatalf("expected OutcomeDone, got %+v", end)
	}
	ending.Store(true)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestConfigProxyRetryHours(t *testing.T) {
	dir := t.TempDir()
	// Omitted field defaults to 24 and stays nil.
	raw := `{"server_url":"https://kura.example","token":"tok","name":"r1"}`
	if err := os.WriteFile(ConfigPath(dir), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProxyRetryHours != nil || cfg.proxyRetryHours() != DefaultProxyRetryHours {
		t.Fatalf("got ProxyRetryHours=%v effective=%d, want nil/%d", cfg.ProxyRetryHours, cfg.proxyRetryHours(), DefaultProxyRetryHours)
	}

	// Explicit 0 round-trips through JSON as non-nil 0.
	cfg.ProxyRetryHours = intPtrVal(0)
	if err := SaveConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(ConfigPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(disk), `"proxy_retry_hours": 0`) {
		t.Fatalf("expected explicit 0 written to runner.json, got %s", string(disk))
	}
	loaded, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ProxyRetryHours == nil || *loaded.ProxyRetryHours != 0 || loaded.proxyRetryHours() != 0 {
		t.Fatalf("expected loaded 0, got %v", loaded.ProxyRetryHours)
	}

	// Positive value round-trips.
	cfg.ProxyRetryHours = intPtrVal(12)
	if err := SaveConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadConfig(dir)
	if err != nil || loaded.proxyRetryHours() != 12 {
		t.Fatalf("expected 12, got %d (err=%v)", loaded.proxyRetryHours(), err)
	}

	// Out-of-range values rejected by both SaveConfig and LoadConfig.
	for _, bad := range []int{-1, MaxProxyRetryHours + 1} {
		cfg.ProxyRetryHours = intPtrVal(bad)
		if err := SaveConfig(dir, cfg); err == nil {
			t.Fatalf("SaveConfig accepted invalid proxy_retry_hours=%d", bad)
		}
		badJSON := `{"server_url":"https://kura.example","token":"tok","name":"r1","proxy_retry_hours":` + jsonInt(bad) + `}`
		if err := os.WriteFile(ConfigPath(dir), []byte(badJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(dir); err == nil {
			t.Fatalf("LoadConfig accepted invalid proxy_retry_hours=%d", bad)
		}
	}
}

func jsonInt(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

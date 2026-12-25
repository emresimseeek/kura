package runner

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

type watchableFakeProgram struct {
	name          string
	mu            sync.Mutex
	status        program.Status
	stamp         string
	keychain      bool
	quickSignedIn bool
	checkCalls    int
	quickCalls    int
	stampCalls    int
	onCheck       func()
	onQuick       func()
	onStamp       func()
}

func (p *watchableFakeProgram) Name() string { return p.name }

func (p *watchableFakeProgram) Check(context.Context) (program.Status, error) {
	p.mu.Lock()
	p.checkCalls++
	st := p.status
	fn := p.onCheck
	p.mu.Unlock()
	if fn != nil {
		fn()
	}
	return st, nil
}

func (p *watchableFakeProgram) Start(context.Context, program.Spec) (program.Session, error) {
	s := newFakeSession("sess-1")
	close(s.events)
	return s, nil
}

func (p *watchableFakeProgram) AuthStamp() string {
	p.mu.Lock()
	p.stampCalls++
	fn := p.onStamp
	s := p.stamp
	p.mu.Unlock()
	if fn != nil {
		fn()
	}
	return s
}

func (p *watchableFakeProgram) MayUseKeychain() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keychain
}

func (p *watchableFakeProgram) CheckSignedIn(context.Context) (bool, error) {
	p.mu.Lock()
	p.quickCalls++
	ok := p.quickSignedIn
	fn := p.onQuick
	p.mu.Unlock()
	if fn != nil {
		fn()
	}
	return ok, nil
}

func (p *watchableFakeProgram) counts() (checks, quicks, stamps int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checkCalls, p.quickCalls, p.stampCalls
}

func TestSignedOutProgramBecomesSignedInWithoutRestart(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_watch")
	prog := &watchableFakeProgram{
		name:   program.Antigravity,
		status: program.Status{Version: "1.6.4", SignedIn: false, Detail: "run agy login"},
		stamp:  "v0",
	}
	quickSawFalse := make(chan struct{}, 1)
	signedInDone := make(chan struct{}, 1) // the loop took the result over and plans the next round in 6 hours
	prog.onQuick = func() {
		prog.mu.Lock()
		ok := prog.quickSignedIn
		prog.mu.Unlock()
		if !ok {
			select {
			case quickSawFalse <- struct{}{}:
			default:
			}
		}
	}

	now := time.Unix(1_700_000_000, 0)
	var nowMu sync.Mutex
	r, err := New(Options{
		Dir:      t.TempDir(),
		Config:   Config{ServerURL: fs.srv.URL, Token: "kura_runner_watch", Name: "r"},
		Programs: map[string]program.Program{program.Antigravity: prog},
		Now:      func() time.Time { nowMu.Lock(); defer nowMu.Unlock(); return now },
		Jitter: func(d time.Duration) time.Duration {
			if d == 6*time.Hour {
				select {
				case signedInDone <- struct{}{}:
				default:
				}
			}
			return d
		},
		MissingProgramInterval:  10 * time.Minute,
		SignedInProgramInterval: 6 * time.Hour,
		SignedOutWatchInterval:  10 * time.Millisecond,
		SignedOutProbeInterval:  10 * time.Second,
		CheckSandbox: func(context.Context) program.SandboxProbe {
			return program.SandboxProbe{OK: true, HasSocat: true, Checked: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.checkPrograms(ctx)

	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		r.programRefreshLoop(ctx)
	}()

	// Non-auth file change triggers only the light CheckSignedIn command, never a full Check.
	prog.mu.Lock()
	prog.stamp = "v1"
	prog.mu.Unlock()
	<-quickSawFalse
	if checks, quicks, _ := prog.counts(); checks != 1 || quicks != 1 {
		t.Fatalf("expected 1 full check and 1 light check after non-auth change, got checks=%d quicks=%d", checks, quicks)
	}

	// Real sign-in changes stamp and light status returns true -> full Check updates status.
	prog.mu.Lock()
	prog.stamp = "v2"
	prog.quickSignedIn = true
	prog.status = program.Status{
		Version:  "1.6.4",
		SignedIn: true,
		Models:   []program.Model{{ID: "m1", Default: true}},
	}
	prog.mu.Unlock()
	// The light check may still be running; then only the later look finds the sign-in.
	nowMu.Lock()
	now = now.Add(10 * time.Second)
	nowMu.Unlock()
	<-signedInDone
	cancel()
	<-loopDone

	st := r.programStatusesSnapshot()[program.Antigravity]
	if !st.SignedIn || len(st.Models) != 1 || st.Models[0].ID != "m1" {
		t.Fatalf("expected signed-in status with models, got %+v", st)
	}
}

// A status command that writes its own watched files must not start itself again and again.
func TestLightCheckThatTouchesItsFilesDoesNotRepeat(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_touch")
	prog := &watchableFakeProgram{
		name:   program.OpenCode,
		status: program.Status{Version: "2.6.7", SignedIn: false},
		stamp:  "v0",
	}
	writes := 0
	prog.onQuick = func() {
		prog.mu.Lock()
		defer prog.mu.Unlock()
		writes++
		prog.stamp = "own-write-" + strconv.Itoa(writes)
	}
	now := time.Unix(1_700_000_000, 0)
	r, err := New(Options{
		Dir:                    t.TempDir(),
		Config:                 Config{ServerURL: fs.srv.URL, Token: "kura_runner_touch", Name: "r"},
		Programs:               map[string]program.Program{program.OpenCode: prog},
		Now:                    func() time.Time { return now },
		SignedOutWatchInterval: 3 * time.Second,
		SignedOutProbeInterval: 15 * time.Second,
		CheckSandbox: func(context.Context) program.SandboxProbe {
			return program.SandboxProbe{OK: true, HasSocat: true, Checked: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r.checkPrograms(ctx)
	lastProbe := map[string]time.Time{}
	r.seedSignedOutProbeTimes(lastProbe, now)
	ticks := func(n int) (found bool) {
		for range n {
			now = now.Add(3 * time.Second)
			found = r.watchSignedOutPrograms(ctx, lastProbe) || found
		}
		return found
	}

	prog.mu.Lock()
	prog.stamp = "v1"
	prog.mu.Unlock()
	if ticks(100) {
		t.Fatal("found a sign-in that never happened")
	}
	if _, quicks, _ := prog.counts(); quicks != 2 {
		t.Fatalf("one change started %d light checks, want the check and one later look", quicks)
	}

	// A sign-in that ends while the command runs is found by the later look.
	prog.mu.Lock()
	prog.stamp = "v2"
	own := prog.onQuick
	prog.onQuick = func() {
		own()
		prog.mu.Lock()
		defer prog.mu.Unlock()
		prog.quickSignedIn = true
	}
	prog.mu.Unlock()
	if ticks(1) {
		t.Fatal("the running command cannot know the sign-in yet")
	}
	if !ticks(5) {
		t.Fatal("the later look did not find the sign-in")
	}
}

func TestKeychainSignedOutProgramUsesLightProbe(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_kc")
	prog := &watchableFakeProgram{
		name:     program.Antigravity,
		status:   program.Status{Version: "1.6.4", SignedIn: false, Detail: "run agy login"},
		stamp:    "unchanged",
		keychain: true,
	}
	signedInDone := make(chan struct{}, 1) // the loop took the result over and plans the next round in 6 hours

	now := time.Unix(1_700_000_000, 0)
	var nowMu sync.Mutex
	r, err := New(Options{
		Dir:      t.TempDir(),
		Config:   Config{ServerURL: fs.srv.URL, Token: "kura_runner_kc", Name: "r"},
		Programs: map[string]program.Program{program.Antigravity: prog},
		Now:      func() time.Time { nowMu.Lock(); defer nowMu.Unlock(); return now },
		Jitter: func(d time.Duration) time.Duration {
			if d == 6*time.Hour {
				select {
				case signedInDone <- struct{}{}:
				default:
				}
			}
			return d
		},
		MissingProgramInterval:  10 * time.Minute,
		SignedInProgramInterval: 6 * time.Hour,
		SignedOutWatchInterval:  10 * time.Millisecond,
		SignedOutProbeInterval:  25 * time.Millisecond,
		CheckSandbox: func(context.Context) program.SandboxProbe {
			return program.SandboxProbe{OK: true, HasSocat: true, Checked: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.checkPrograms(ctx)

	firstWatchTick := make(chan struct{}, 1)
	prog.mu.Lock()
	prog.onStamp = func() {
		select {
		case firstWatchTick <- struct{}{}:
		default:
		}
	}
	prog.mu.Unlock()

	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		r.programRefreshLoop(ctx)
	}()

	// Wait until the loop has seeded lastProbe and entered watchSignedOutPrograms.
	<-firstWatchTick

	// Sign in via keychain (stamp never changes); advance controlled clock past probe interval.
	prog.mu.Lock()
	prog.quickSignedIn = true
	prog.status = program.Status{Version: "1.6.4", SignedIn: true}
	prog.mu.Unlock()
	nowMu.Lock()
	now = now.Add(30 * time.Millisecond)
	nowMu.Unlock()

	<-signedInDone
	cancel()
	<-loopDone
	if !r.programStatusesSnapshot()[program.Antigravity].SignedIn {
		t.Fatal("expected signed-in status after keychain probe")
	}
}

func TestMissingProgramDoesNotWatchFrequently(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_missing")
	prog := &watchableFakeProgram{
		name:     program.Codex,
		status:   program.Status{Version: "", SignedIn: false, Detail: "codex is not installed"},
		keychain: true,
	}
	r, err := New(Options{
		Dir:                     t.TempDir(),
		Config:                  Config{ServerURL: fs.srv.URL, Token: "kura_runner_missing", Name: "r"},
		Programs:                map[string]program.Program{program.Codex: prog},
		Jitter:                  func(d time.Duration) time.Duration { return d },
		MissingProgramInterval:  10 * time.Minute,
		SignedInProgramInterval: 6 * time.Hour,
		SignedOutWatchInterval:  10 * time.Millisecond,
		SignedOutProbeInterval:  10 * time.Millisecond,
		CheckSandbox: func(context.Context) program.SandboxProbe {
			return program.SandboxProbe{OK: true, HasSocat: true, Checked: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.checkPrograms(ctx)
	if r.hasSignedOutInstalledProgram() {
		t.Fatal("missing program must not enable fast watch")
	}
	if got := r.programRefreshInterval(); got != 10*time.Minute {
		t.Fatalf("missing program interval = %v, want 10m", got)
	}

	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		r.programRefreshLoop(ctx)
	}()
	// Wait longer than several SignedOutWatchIntervals, then cancel.
	watchWait := time.NewTimer(60 * time.Millisecond)
	<-watchWait.C
	cancel()
	<-loopDone

	if checks, quicks, _ := prog.counts(); checks != 1 || quicks != 0 {
		t.Fatalf("missing program triggered extra checks: checks=%d quicks=%d", checks, quicks)
	}
}

func TestCheckProgramsRequestDuringRunningCheckIsNotLost(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_pending")
	firstStarted := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})
	var calls atomic.Int32
	prog := &watchableFakeProgram{
		name:   program.Codex,
		status: program.Status{Version: "1.0", SignedIn: false},
	}
	prog.onCheck = func() {
		if calls.Add(1) == 1 {
			firstStarted <- struct{}{}
			<-releaseFirst
		}
	}

	r, err := New(Options{
		Dir:      t.TempDir(),
		Config:   Config{ServerURL: fs.srv.URL, Token: "kura_runner_pending", Name: "r"},
		Programs: map[string]program.Program{program.Codex: prog},
		CheckSandbox: func(context.Context) program.SandboxProbe {
			return program.SandboxProbe{OK: true, HasSocat: true, Checked: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.checkPrograms(context.Background())
	}()
	<-firstStarted

	// Second request arrives while first check is still running; it must return immediately
	// and cause a second pass after the first completes.
	prog.mu.Lock()
	prog.status = program.Status{Version: "1.0", SignedIn: true}
	prog.mu.Unlock()
	r.checkPrograms(context.Background())
	close(releaseFirst)
	<-done

	if got := calls.Load(); got != 2 {
		t.Fatalf("expected 2 checks (second request not lost), got %d", got)
	}
	if !r.programStatusesSnapshot()[program.Codex].SignedIn {
		t.Fatal("expected second check result to be applied")
	}
}

func TestUnchangedCheckMovesProgramsCheckedAtAndDeduplicatesCheckRequest(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_unchanged")
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	prog := &watchableFakeProgram{
		name:   program.ClaudeCode,
		status: program.Status{Version: "2.1.0", SignedIn: false, Detail: "run claude auth login"},
	}
	cfg := Config{ServerURL: fs.srv.URL, Token: "kura_runner_unchanged", Name: "r"}
	r, err := New(Options{
		Dir:      dir,
		Config:   cfg,
		Programs: map[string]program.Program{program.ClaudeCode: prog},
		Now:      func() time.Time { return now },
		CheckSandbox: func(context.Context) program.SandboxProbe {
			return program.SandboxProbe{OK: true, HasSocat: true, Checked: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.programsCheckedAtSnapshot() != nil {
		t.Fatal("expected nil programs_checked_at before first check")
	}

	r.checkPrograms(context.Background())
	t1 := r.programsCheckedAtSnapshot()
	if t1 == nil || *t1 != now.UnixMilli() {
		t.Fatalf("unexpected first checked_at: %v", t1)
	}

	now = now.Add(42 * time.Second)
	r.applyPollResponse(context.Background(), PollResponse{
		CheckPrograms:  true,
		CheckRequestID: "chk-1",
	})
	t2 := r.programsCheckedAtSnapshot()
	if t2 == nil || *t2 != now.UnixMilli() || *t2 <= *t1 {
		t.Fatalf("expected unchanged check to advance programs_checked_at from %d to %d, got %v", *t1, now.UnixMilli(), t2)
	}
	if checks, _, _ := prog.counts(); checks != 2 {
		t.Fatalf("expected 2 checks, got %d", checks)
	}

	// Duplicate request ID does not trigger another check.
	r.applyPollResponse(context.Background(), PollResponse{
		CheckPrograms:  true,
		CheckRequestID: "chk-1",
	})
	if checks, _, _ := prog.counts(); checks != 2 {
		t.Fatalf("duplicate check_request_id ran again: %d", checks)
	}

	// Seen check ID persists across reload.
	r2, err := New(Options{
		Dir:      dir,
		Config:   cfg,
		Programs: map[string]program.Program{program.ClaudeCode: prog},
		Now:      func() time.Time { return now },
		CheckSandbox: func(context.Context) program.SandboxProbe {
			return program.SandboxProbe{OK: true, HasSocat: true, Checked: true}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r2.applyPollResponse(context.Background(), PollResponse{
		CheckPrograms:  true,
		CheckRequestID: "chk-1",
	})
	if checks, _, _ := prog.counts(); checks != 2 {
		t.Fatalf("seen check_request_id did not persist across reload: %d", checks)
	}
}

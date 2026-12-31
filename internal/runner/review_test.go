package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func TestFinishCalledAfterTurnAndLateInputUnacked(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_fin")
	sess := newFakeSession("s-fin")
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(context.Context, program.Spec) (*fakeSession, error) {
			go func() {
				sess.events <- program.Event{Kind: program.Text, Body: "done", At: time.UnixMilli(1)}
				sess.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
				<-sess.finishCh
				sess.res = program.Result{Outcome: program.Done}
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		switch polls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-fin", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue: JobIssue{ID: "i1", Key: "KUR-20", Title: "Finish"}, Program: program.Codex,
				}},
			})
			return true
		case 2:
			<-sess.finishCh
			// Late input arriving after Finish began must stay unacknowledged.
			_ = json.NewEncoder(w).Encode(PollResponse{
				Inputs: []JobInputs{{Job: "job-fin", Items: []InputItem{{ID: "late-1", Kind: "message", Text: "too late"}}}},
			})
			return true
		default:
			<-r.Context().Done()
			return true
		}
	}

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_fin", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := <-fs.endCh
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if end.Outcome != OutcomeDone {
		t.Fatalf("expected done, got %+v", end)
	}
	fs.mu.Lock()
	acks := len(fs.acks)
	fs.mu.Unlock()
	if acks != 0 {
		t.Fatalf("late input after Finish must stay unacked, got %d acks", acks)
	}
}

func TestFailedTurnFinishes(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_failturn")
	sess := newFakeSession("s-ft")
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(context.Context, program.Spec) (*fakeSession, error) {
			go func() {
				sess.events <- program.Event{Kind: program.Turn, Failed: true, Title: "boom", At: time.UnixMilli(1)}
				<-sess.finishCh
				sess.res = program.Result{Outcome: program.Failed, Detail: "turn failed"}
				close(sess.events)
			}()
			return sess, nil
		},
	}
	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-ft", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue: JobIssue{ID: "i1", Key: "KUR-21", Title: "Fail"}, Program: program.Codex,
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}
	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_failturn", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := <-fs.endCh
	cancel()
	_ = <-done
	if end.Outcome != OutcomeFailed {
		t.Fatalf("expected failed outcome, got %+v", end)
	}
}

func TestFlushOnePendingEndSerialized(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_ser")
	var stepCalls atomic.Int32
	blockStep := make(chan struct{})
	releaseStep := make(chan struct{})
	oldHook := fs.srv.Config.Handler
	fs.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/steps") {
			if stepCalls.Add(1) == 1 {
				close(blockStep)
				<-releaseStep
			}
		}
		oldHook.ServeHTTP(w, r)
	})

	dir := t.TempDir()
	r, err := New(Options{
		Dir: dir, Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_ser", Name: "r"},
		Sleep:  func(context.Context, time.Duration) error { return nil },
		Jitter: func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	spoolPath, _ := jobSpoolPath(r.stateDir, "job-ser")
	sp, _, err := newStepSpool(spoolPath, defaultSpoolBytes, defaultSpoolSteps)
	if err != nil {
		t.Fatal(err)
	}
	_ = sp.Append(Step{Seq: 1, Kind: StepText, Body: "one", At: 1})
	endReq := EndRequest{Attempt: 1, Outcome: OutcomeDone}
	st := jobState{JobID: "job-ser", Attempt: 1, IssueKey: "KUR-22", NextSeq: 2, PendingEnd: &endReq}
	r.pendingEnds["job-ser"] = &pendingEnd{jobID: "job-ser", attempt: 1, state: st, spool: sp}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); r.flushOnePendingEnd(context.Background(), "job-ser") }()
	<-blockStep
	go func() { defer wg.Done(); r.flushOnePendingEnd(context.Background(), "job-ser") }()
	close(releaseStep)
	wg.Wait()

	if stepCalls.Load() != 1 {
		t.Fatalf("expected serialized single /steps call, got %d", stepCalls.Load())
	}
	fs.mu.Lock()
	ends := len(fs.ends)
	fs.mu.Unlock()
	if ends != 1 {
		t.Fatalf("expected 1 /end call, got %d", ends)
	}
}

func TestSyncLoopPermanentRefusalAndCanceledCtx(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_perm")
	var mu sync.Mutex
	var batchSizes []int
	oldHook := fs.srv.Config.Handler
	fs.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/steps") {
			var req StepsRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			batchSizes = append(batchSizes, len(req.Steps))
			mu.Unlock()
			if len(req.Steps) > 1 {
				fs.writeProblem(w, 413, "too_large", "split")
				return
			}
			if req.Steps[0].Seq == 2 {
				fs.writeProblem(w, 422, "invalid", "bad step")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{})
			return
		}
		oldHook.ServeHTTP(w, r)
	})

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_perm", Name: "r"},
		Sleep:  func(context.Context, time.Duration) error { return nil },
		Jitter: func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	spoolPath, _ := jobSpoolPath(r.stateDir, "job-perm")
	sp, _, _ := newStepSpool(spoolPath, defaultSpoolBytes, defaultSpoolSteps)
	for seq := int64(1); seq <= 4; seq++ {
		_ = sp.Append(Step{Seq: seq, Kind: StepText, Body: "ok", At: seq})
	}
	if err := r.flushSpoolSteps(context.Background(), "job-perm", 1, sp); err != nil {
		t.Fatalf("flushSpoolSteps: %v", err)
	}
	if sp.Len() != 0 {
		t.Fatalf("expected spool drained after halving/dropping bad step, left %d", sp.Len())
	}
	mu.Lock()
	sawHalve := slices.Contains(batchSizes, 4) && slices.Contains(batchSizes, 2) && slices.Contains(batchSizes, 1)
	mu.Unlock()
	if !sawHalve {
		t.Fatalf("expected batch halving (4->2->1), got %v", batchSizes)
	}

	// Canceled j.ctx must make syncLoop return immediately without spinning.
	rj, err := newRunningJob(r, Job{ID: "job-ctx", Attempt: 1, Issue: JobIssue{Key: "KUR-23"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rj.cancel()
	go rj.syncLoop()
	<-rj.syncDone
}

func TestPendingEndPermanentRefusalMinimalThenDrops(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_endperm")
	var attempts []EndRequest
	oldHook := fs.srv.Config.Handler
	fs.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/end") {
			var req EndRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			attempts = append(attempts, req)
			fs.writeProblem(w, 422, "invalid", "bad end")
			return
		}
		oldHook.ServeHTTP(w, r)
	})
	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_endperm", Name: "r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	spoolPath, _ := jobSpoolPath(r.stateDir, "job-ep")
	sp, _, _ := newStepSpool(spoolPath, defaultSpoolBytes, defaultSpoolSteps)
	endReq := EndRequest{Attempt: 1, Outcome: OutcomeDone, Detail: strings.Repeat("d", 200), Usage: []program.Usage{{Model: "m", Input: 10}}}
	st := jobState{JobID: "job-ep", Attempt: 1, IssueKey: "KUR-24", NextSeq: 1, PendingEnd: &endReq}
	r.pendingEnds["job-ep"] = &pendingEnd{jobID: "job-ep", attempt: 1, state: st, spool: sp}

	r.flushOnePendingEnd(context.Background(), "job-ep")
	if len(attempts) != 2 {
		t.Fatalf("expected original + 1 minimal retry, got %d", len(attempts))
	}
	if len(attempts[1].Usage) != 0 || len(attempts[1].Detail) > 120 {
		t.Fatalf("second attempt was not minimal: %+v", attempts[1])
	}
	if r.hasPendingEnds() {
		t.Fatal("expected permanently refused pending end to be dropped")
	}
}

func TestTextPartJoiningSecretTailSplittingAndBlankLine(t *testing.T) {
	red := newRedactor("SECRET_KEY_SPLIT_12345")
	tj := newTextJoiner(red, time.Hour, func() time.Time { return time.UnixMilli(100) })

	// Secret split across two Part=true pieces must be redacted after joining.
	if out := tj.Add("msg", strings.Repeat("x", 3995)+"SECRET_KEY_", time.UnixMilli(100), true); len(out) == 0 {
		t.Fatal("expected early safe prefix flushed at 4000 bytes")
	} else {
		for _, c := range out {
			if strings.Contains(c.body, "SECRET_KEY_") {
				t.Fatalf("partial secret leaked in early flush: %q", c.body[max(0, len(c.body)-20):])
			}
		}
	}
	endChunks := tj.Add("msg", "SPLIT_12345 tail "+strings.Repeat("y", 4200), time.UnixMilli(101), false)
	if len(endChunks) < 2 {
		t.Fatalf("expected text > 4096 bytes split into multiple steps, got %d", len(endChunks))
	}
	for _, c := range endChunks {
		if strings.Contains(c.body, "SECRET_KEY_SPLIT_12345") {
			t.Fatalf("secret leaked across chunk boundary")
		}
		if len(c.body) > maxStepBodyBytes {
			t.Fatalf("chunk exceeded %d bytes: %d", maxStepBodyBytes, len(c.body))
		}
	}

	// Whole messages are separated by a blank line so Commit: stays at start of line.
	_ = tj.Add("msg", "Commit: KUR-25 final fix", time.UnixMilli(200), false)
	turnText := tj.TakeTurnText()
	if got := repo.FormatCommitMessage(turnText, "KUR-25", "Fallback"); got != "KUR-25 final fix" {
		t.Fatalf("expected Commit: parsed after blank line, got %q", got)
	}
}

func TestSameTurnInputReadFinishesAndAcks(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_inread")
	sess := newFakeSession("s-in1")
	sess.sendNow = false
	turn1Ready := make(chan struct{})
	in1SentCh := make(chan struct{})
	in1Ready := make(chan struct{})
	prog := &fakeProgram{
		name: program.ClaudeCode,
		onStart: func(context.Context, program.Spec) (*fakeSession, error) {
			go func() {
				sess.events <- program.Event{Kind: program.Text, Body: "working", At: time.UnixMilli(5)}
				close(turn1Ready)
				<-in1Ready
				// Both messages are read during the same turn, as Claude Code reports them: in one text.
				sess.events <- program.Event{Kind: program.InputRead, Body: "read-me\nme-too", At: time.UnixMilli(10)}
				sess.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(20)}
				<-sess.finishCh
				sess.res = program.Result{Outcome: program.Done}
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		switch polls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-in1", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue: JobIssue{ID: "i1", Key: "KUR-26", Title: "Inputs"}, Program: program.ClaudeCode,
				}},
			})
			return true
		case 2:
			<-turn1Ready
			_ = json.NewEncoder(w).Encode(PollResponse{
				Inputs: []JobInputs{{Job: "job-in1", Items: []InputItem{
					{ID: "in-1", Kind: "message", Text: "read-me"},
					{ID: "in-2", Kind: "message", Text: "me-too"},
				}}},
			})
			return true
		default:
			<-r.Context().Done()
			return true
		}
	}

	var sends atomic.Int32
	wrapProg := &sendHookProgram{
		inner: prog,
		onSend: func() {
			if sends.Add(1) == 2 {
				close(in1SentCh)
			}
		},
	}
	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_inread", Name: "r"},
		Programs:       map[string]program.Program{program.ClaudeCode: wrapProg},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	<-in1SentCh
	for {
		batch := <-fs.stepCh
		found := false
		for _, s := range batch.Steps {
			if s.Kind == StepMessage && s.Body == "me-too" {
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	close(in1Ready)
	for acked := map[string]bool{}; !acked["in-1"] || !acked["in-2"]; {
		ack := <-fs.ackCh
		for _, id := range ack.Delivered {
			acked[id] = true
		}
	}
	end := <-fs.endCh
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if end.Outcome != OutcomeDone {
		t.Fatalf("expected job done via Finish at single Turn, got %+v", end)
	}
}

func TestUnreadInputStaysUnackedAndHeld(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_unread")
	sess := newFakeSession("s-unread")
	sess.sendNow = false
	turn1Ready := make(chan struct{})
	in1SentCh := make(chan struct{})
	in1Ready := make(chan struct{})
	turnChecked := make(chan struct{})
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(context.Context, program.Spec) (*fakeSession, error) {
			go func() {
				sess.events <- program.Event{Kind: program.Text, Body: "working", At: time.UnixMilli(5)}
				close(turn1Ready)
				<-in1Ready
				sess.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(10)}
				// Sentinel step proves eventLoop already processed Turn before we inspect finished.
				sess.events <- program.Event{Kind: program.Notice, Title: "after-turn", At: time.UnixMilli(11)}
				<-turnChecked
				sess.res = program.Result{Outcome: program.Done}
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var polls atomic.Int32
	sawHolds := make(chan []string, 1)
	poll3Ch := make(chan struct{})
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, req PollRequest) bool {
		switch polls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-un", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue: JobIssue{ID: "i1", Key: "KUR-27", Title: "Unread"}, Program: program.Codex,
				}},
			})
			return true
		case 2:
			<-turn1Ready
			_ = json.NewEncoder(w).Encode(PollResponse{
				Inputs: []JobInputs{{Job: "job-un", Items: []InputItem{
					{ID: "in-u1", Kind: "message", Text: "never-read"},
				}}},
			})
			return true
		case 3:
			for _, rj := range req.Running {
				if rj.Job == "job-un" && slices.Contains(rj.Holds, "in-u1") {
					select {
					case sawHolds <- rj.Holds:
					default:
					}
				}
			}
			close(poll3Ch)
			<-r.Context().Done()
			return true
		default:
			<-r.Context().Done()
			return true
		}
	}

	wrapProg := &sendHookProgram{
		inner:  prog,
		onSend: func() { close(in1SentCh) },
	}
	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unread", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: wrapProg},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	<-poll3Ch
	<-in1SentCh
	holds := <-sawHolds
	if !slices.Contains(holds, "in-u1") {
		t.Fatalf("expected holds to contain in-u1, got %v", holds)
	}
	for {
		batch := <-fs.stepCh
		found := false
		for _, s := range batch.Steps {
			if s.Kind == StepMessage && s.Body == "never-read" {
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	close(in1Ready)
	for {
		batch := <-fs.stepCh
		found := false
		for _, s := range batch.Steps {
			if s.Kind == StepStatus && s.Title == "after-turn" {
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	sess.mu.Lock()
	finished := sess.finished
	sess.mu.Unlock()
	if finished {
		t.Fatal("Finish must not be called while unread input in-u1 is still queued")
	}
	close(turnChecked)
	<-fs.endCh
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	acks := len(fs.acks)
	fs.mu.Unlock()
	if acks != 0 {
		t.Fatalf("unread input in-u1 must stay unacknowledged, got %d ack calls", acks)
	}
}

type sendHookProgram struct {
	inner  *fakeProgram
	onSend func()
}

func (p *sendHookProgram) Name() string { return p.inner.Name() }
func (p *sendHookProgram) Check(ctx context.Context) (program.Status, error) {
	return p.inner.Check(ctx)
}
func (p *sendHookProgram) Start(ctx context.Context, spec program.Spec) (program.Session, error) {
	s, err := p.inner.Start(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &sendHookSession{Session: s, onSend: p.onSend}, nil
}

type sendHookSession struct {
	program.Session
	onSend func()
}

func (s *sendHookSession) Send(ctx context.Context, text string) (bool, error) {
	now, err := s.Session.Send(ctx, text)
	if err == nil && s.onSend != nil {
		s.onSend()
	}
	return now, err
}

func TestWakePollOnEndAndIdlePollPause(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_wake")
	var pauses atomic.Int32
	pausedCh := make(chan time.Duration, 4)

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) == 1 {
			// Empty answer that brought nothing new must trigger IdlePollPause.
			_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir:           t.TempDir(),
		Config:        Config{ServerURL: fs.srv.URL, Token: "kura_runner_wake", Name: "r"},
		IdlePollPause: time.Second,
		Sleep: func(ctx context.Context, d time.Duration) error {
			if pauses.Add(1) == 1 {
				pausedCh <- d
			}
			<-ctx.Done()
			return ctx.Err()
		},
		Jitter: func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	if d := <-pausedCh; d != time.Second {
		t.Fatalf("expected 1s idle poll pause, got %v", d)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// Verify wakePoll cancels a waiting poll immediately when PollWakeMinInterval elapsed.
	fs2 := newFakeServer(t, "kura_runner_wake2")
	pollStarted := make(chan struct{})
	pollCanceled := make(chan struct{}, 2)
	var p2 atomic.Int32
	fs2.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if p2.Add(1) == 1 {
			close(pollStarted)
			<-r.Context().Done()
			pollCanceled <- struct{}{}
			return true
		}
		<-r.Context().Done()
		return true
	}
	r2, err := New(Options{
		Dir:                 t.TempDir(),
		Config:              Config{ServerURL: fs2.srv.URL, Token: "kura_runner_wake2", Name: "r2"},
		PollWakeMinInterval: time.Millisecond,
		IdlePollPause:       time.Millisecond,
		Sleep:               func(context.Context, time.Duration) error { return nil },
		Jitter:              func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan error, 1)
	go func() { done2 <- r2.Run(ctx2) }()
	<-pollStarted
	r2.wakePoll()
	<-pollCanceled
	cancel2()
	if err := <-done2; err != nil {
		t.Fatal(err)
	}
}

func TestOneJobPerIssueBackstopAndCleanupInUse(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_one")
	r, err := New(Options{
		Dir:    t.TempDir(),
		Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_one", Name: "r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !r.reserveIssue(context.Background(), "KUR-30", "job-a") {
		t.Fatal("first reservation should succeed")
	}
	if r.reserveIssue(context.Background(), "KUR-30", "job-b") {
		t.Fatal("second concurrent job for same issue must be refused")
	}
	if _, ok := r.tryBeginClean("KUR-30"); ok {
		t.Fatal("cleanup must not begin while issue is in use")
	}
	r.releaseIssue("KUR-30", "job-a")
	done, ok := r.tryBeginClean("KUR-30")
	if !ok {
		t.Fatal("cleanup should proceed once issue is released")
	}
	r.endClean("KUR-30", done)
}

func TestStopCommitsLocallyWithoutPush(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_stopcom")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/stopcom")
	sess := newFakeSession("s-sc")
	wrote := make(chan struct{})
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			go func() {
				_ = os.WriteFile(filepath.Join(spec.Dir, "wip.txt"), []byte("saved\n"), 0o600)
				close(wrote)
				<-sess.stopCh
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		switch polls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-sc", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i1", Key: "KUR-31", Title: "WIP"},
					Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Repo: &JobRepo{
						Name: "acme/stopcom", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-31",
					},
				}},
			})
			return true
		case 2:
			<-wrote
			_ = json.NewEncoder(w).Encode(PollResponse{Stop: []StopItem{{Job: "job-sc", Reason: "stop"}}})
			return true
		default:
			<-r.Context().Done()
			return true
		}
	}

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_stopcom", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := <-fs.endCh
	cancel()
	_ = <-done
	if end.Outcome != OutcomeStopped {
		t.Fatalf("expected stopped, got %+v", end)
	}
	fs.mu.Lock()
	for _, g := range fs.gitReqs {
		if g.For == "push" {
			t.Fatal("stop must commit locally without pushing")
		}
	}
	fs.mu.Unlock()
	r.wtMu.Lock()
	baseOID := r.worktrees["KUR-31-i1"].BaseOID
	r.wtMu.Unlock()
	unpushed, reason, err := r.repo.CheckUnpushedAt(context.Background(), "acme/stopcom", "KUR-31", "KUR-31-i1", "kura/kur-31", "main", baseOID, "", nil)
	if err != nil {
		t.Fatalf("CheckUnpushed: %v", err)
	}
	if !unpushed || reason != "unpushed commits" {
		t.Fatalf("expected local commit reported as unpushed commits, got unpushed=%v reason=%q", unpushed, reason)
	}
}

func TestConflictPromptPersistsAcrossJobsAndSkipsIntegration(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_conf")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/conf")
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Conflicts belong to the issue's worktreeRecord, so a different job ID on the
	// same issue picks them up and skips integrating remote/default until resolved.
	if err := saveWorktrees(stateDir, map[string]worktreeRecord{
		"KUR-32-i1": {
			IssueID:           "i1",
			IssueKey:          "KUR-32",
			WorktreeKey:       "KUR-32-i1",
			RepoName:          "acme/conf",
			Branch:            "kura/kur-32",
			DefaultBranch:     "main",
			MergeSecondParent: strings.Repeat("a", 40),
			ConflictFiles:     []string{"README.md"},
			LastJobID:         "job-c1",
		},
	}); err != nil {
		t.Fatal(err)
	}

	gotPrompt := make(chan string, 1)
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			gotPrompt <- spec.Prompt
			s := newFakeSession("s-c")
			// Leave conflict markers untouched -> Turn must fail commit and end failed naming README.md.
			_ = os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("<<<<<<< ours\na\n=======\nb\n>>>>>>> theirs\n"), 0o600)
			go func() {
				// Emit turns until the runner finishes (it sends up to maxConflictTurns repair turns).
				for range maxConflictTurns + 1 {
					select {
					case s.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}:
					case <-s.finishCh:
						s.res = program.Result{Outcome: program.Done}
						close(s.events)
						return
					}
				}
				<-s.finishCh
				s.res = program.Result{Outcome: program.Done}
				close(s.events)
			}()
			return s, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-c2", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i1", Key: "KUR-32", Title: "Conf"},
					Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Prompt:  "original prompt",
					Repo: &JobRepo{
						Name: "acme/conf", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-32", MergeDefault: true,
					},
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir: dir, Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_conf", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	prompt := <-gotPrompt
	prefix, rest, ok := strings.Cut(prompt, "\n\n")
	if !ok || rest != "original prompt" {
		t.Fatalf("expected conflict prefix separated by blank line before prompt, got %q", prompt)
	}
	lines := strings.Split(prefix, "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4-line conflict prefix, got %d lines: %q", len(lines), prefix)
	}
	for _, want := range []string{"left HEAD where it was", "no MERGE_HEAD", "do not run git merge", "the default branch (main)", "Files with conflicts:", "README.md", "without markers", "still needs a decision", "must stay", "the runner makes the commit"} {
		if !strings.Contains(prefix, want) {
			t.Fatalf("expected %q in conflict prefix, got %q", want, prefix)
		}
	}
	if strings.Contains(prefix, "Files with conflict markers") || strings.Contains(prefix, "Resolve the conflict markers") {
		t.Fatalf("prefix must not assume all conflicts have markers: %q", prefix)
	}
	end := <-fs.endCh
	cancel()
	_ = <-done
	if end.Outcome != OutcomeFailed || !strings.Contains(end.Detail, "README.md") {
		t.Fatalf("expected failed end naming README.md, got %+v", end)
	}
	fs.mu.Lock()
	for _, g := range fs.gitReqs {
		if g.For == "push" {
			t.Fatal("unresolved conflict must not push")
		}
	}
	fs.mu.Unlock()
}

func TestConflictPromptFormat(t *testing.T) {
	many := make([]string, maxConflictPromptFiles+5)
	for i := range many {
		many[i] = fmt.Sprintf("f%02d.go", i+1)
	}
	many[0] = "dir/bad\nname.go"

	prefix := conflictPromptPrefix(many, "main\nextra", "main")
	body, ok := strings.CutSuffix(prefix, "\n\n")
	if !ok {
		t.Fatalf("expected trailing blank line separator, got %q", prefix)
	}
	lines := strings.Split(body, "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 lines in conflictPromptPrefix, got %d: %q", len(lines), body)
	}
	for _, want := range []string{"no MERGE_HEAD", "do not run git merge", "Files with conflicts:", "dir/bad name.go", "f20.go", "and 5 more", "the rest can include conflicts without markers", "without markers", "deleted on one side", "binary", "still needs a decision", "must stay", "the runner makes the commit"} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in prefix, got %q", want, body)
		}
	}
	if strings.Contains(body, "Files with conflict markers") || strings.Contains(body, "Resolve the conflict markers") {
		t.Fatalf("prefix must not assume all conflicts have markers: %q", body)
	}
	if strings.Contains(body, "f21.go") {
		t.Fatalf("expected files past limit to be omitted, got %q", body)
	}

	turn := conflictTurnPrompt("KUR-9", "kura/kur-9", "main", many)
	turnLines := strings.Split(turn, "\n")
	if len(turnLines) != 4 {
		t.Fatalf("expected 4 lines in conflictTurnPrompt, got %d: %q", len(turnLines), turn)
	}
	for _, want := range []string{"kura/kur-9", "KUR-9", "no MERGE_HEAD", "Files with conflicts:", "and 5 more", "the rest can include conflicts without markers", "without markers", "deleted on one side", "binary", "still needs a decision", "must stay", "Commit:", "the runner makes the commit"} {
		if !strings.Contains(turn, want) {
			t.Fatalf("expected %q in turn prompt, got %q", want, turn)
		}
	}
	if strings.Contains(turn, "Files with conflict markers") || strings.Contains(turn, "Resolve the conflict markers") {
		t.Fatalf("turn prompt must not assume all conflicts have markers: %q", turn)
	}
	if strings.Contains(turn, "f21.go") || strings.Contains(turn, "the default branch") {
		t.Fatalf("unexpected text in non-default turn prompt: %q", turn)
	}

	empty := conflictPromptPrefix(nil, "", "")
	for _, want := range []string{"the default branch", "one or more files"} {
		if !strings.Contains(empty, want) {
			t.Fatalf("expected %q in empty fallback prefix, got %q", want, empty)
		}
	}

	r, err := New(Options{Dir: t.TempDir(), Config: Config{ServerURL: "http://127.0.0.1:1", Token: "kura_runner_x"}})
	if err != nil {
		t.Fatal(err)
	}
	job := Job{
		ID:    "j1",
		Issue: JobIssue{ID: "i1", Key: "KUR-1"},
		Repo:  &JobRepo{Name: "acme/r", Branch: "kura/kur-1", DefaultBranch: "main"},
	}
	r.setWorktreeConflicts("KUR-1-i1", job, strings.Repeat("b", 40), "kura/kur-1", []string{"a.go"}, nil, nil)
	if got := r.worktreeConflictBranch("KUR-1-i1"); got != "kura/kur-1" {
		t.Fatalf("expected stored conflict branch kura/kur-1, got %q", got)
	}
	r.saveWorktreeRecord(worktreeRecord{
		IssueID: "i1", IssueKey: "KUR-1", WorktreeKey: "KUR-1-i1",
		RepoName: "acme/r", Branch: "kura/kur-1", DefaultBranch: "main", LastJobID: "j2",
	})
	if got := r.worktreeConflictBranch("KUR-1-i1"); got != "kura/kur-1" {
		t.Fatalf("expected conflict branch preserved across saveWorktreeRecord, got %q", got)
	}
	r.clearWorktreeConflicts("KUR-1-i1")
	if got := r.worktreeConflictBranch("KUR-1-i1"); got != "" {
		t.Fatalf("expected conflict branch cleared, got %q", got)
	}
}

func startLocalGitRemoteBare(t *testing.T, token, repoName string) (string, string) {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, filepath.FromSlash(repoName)+".git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o700); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "", "init", "--bare", "--initial-branch=main", bare)
	seed := t.TempDir()
	mustGit(t, "", "init", "--initial-branch=main", seed)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("init\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "README.md")
	mustGit(t, seed, "commit", "-m", "init")
	mustGit(t, seed, "push", bare, "HEAD:refs/heads/main")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "x-access-token" || p != token {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "unauth", 401)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case strings.HasSuffix(rel, ".git/info/refs"):
			service := r.URL.Query().Get("service")
			sub := strings.TrimPrefix(service, "git-")
			out, err := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", "--advertise-refs", bare).Output()
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
			hdr := "# service=" + service + "\n"
			fmt.Fprintf(w, "%04x%s0000", len(hdr)+4, hdr)
			_, _ = w.Write(out)
		case strings.HasSuffix(rel, ".git/git-upload-pack"), strings.HasSuffix(rel, ".git/git-receive-pack"):
			sub := "upload-pack"
			service := "git-upload-pack"
			if strings.HasSuffix(rel, ".git/git-receive-pack") {
				sub = "receive-pack"
				service = "git-receive-pack"
			}
			cmd := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", bare)
			cmd.Stdin = r.Body
			out, err := cmd.Output()
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			w.Header().Set("Content-Type", "application/x-"+service+"-result")
			_, _ = w.Write(out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/" + repoName + ".git", bare
}

func pushRemoteFiles(t *testing.T, bare, branch string, baseBranch string, files map[string]string, msg string) {
	t.Helper()
	wt := t.TempDir()
	mustGit(t, "", "clone", "--branch", baseBranch, bare, wt)
	if branch != baseBranch {
		mustGit(t, wt, "checkout", "-b", branch)
	}
	for rel, content := range files {
		full := filepath.Join(wt, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(t, wt, "add", rel)
	}
	mustGit(t, wt, "commit", "-m", msg)
	mustGit(t, wt, "push", bare, "HEAD:refs/heads/"+branch)
}

type captureSendSession struct {
	*fakeSession
	sentCh chan string
}

func (s *captureSendSession) Send(ctx context.Context, text string) (bool, error) {
	now, err := s.fakeSession.Send(ctx, text)
	if err == nil {
		select {
		case s.sentCh <- text:
		default:
		}
	}
	return now, err
}

func TestConflictPromptRePrependedOnSessionRotation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prog       string
		blocked    bool
		wantNotice bool
	}{
		{name: "without shell notice", prog: program.Codex, blocked: false, wantNotice: false},
		{name: "below shell notice", prog: program.Antigravity, blocked: true, wantNotice: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFakeServer(t, "kura_runner_rotconf")
			cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/rotconf")
			dir := t.TempDir()
			stateDir := filepath.Join(dir, "state")
			if err := os.MkdirAll(stateDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := saveWorktrees(stateDir, map[string]worktreeRecord{
				"KUR-34-i1": {
					IssueID:           "i1",
					IssueKey:          "KUR-34",
					WorktreeKey:       "KUR-34-i1",
					RepoName:          "acme/rotconf",
					Branch:            "kura/kur-34",
					DefaultBranch:     "main",
					MergeSecondParent: strings.Repeat("c", 40),
					ConflictBranch:    "kura/kur-34",
					ConflictFiles:     []string{"README.md"},
					LastJobID:         "job-rot1",
				},
			}); err != nil {
				t.Fatal(err)
			}

			var sent atomic.Bool
			fs.mu.Lock()
			fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
				if sent.CompareAndSwap(false, true) {
					_ = json.NewEncoder(w).Encode(PollResponse{
						MaxJobs: 1,
						Jobs: []Job{{
							ID:      "job-rot2",
							Attempt: 1,
							Reason:  "assigned",
							Key:     "k",
							MCPURL:  fs.srv.URL + "/mcp",
							Issue:   JobIssue{ID: "i1", Key: "KUR-34", Title: "Rotate conflict"},
							Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
							Program: tc.prog,
							Prompt:  "original prompt",
							Minutes: 5,
							Repo: &JobRepo{
								Name: "acme/rotconf", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-34", MergeDefault: true,
							},
						}},
					})
					return true
				}
				<-r.Context().Done()
				return true
			}
			fs.mu.Unlock()

			prog := &capturePromptProgram{name: tc.prog, rotate: true}
			r, err := New(Options{
				Dir:            dir,
				Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_rotconf", Name: "r"},
				Programs:       map[string]program.Program{tc.prog: prog},
				StepFlushDelay: time.Millisecond,
				IdlePollPause:  time.Millisecond,
				Sleep:          func(context.Context, time.Duration) error { return nil },
				Jitter:         func(d time.Duration) time.Duration { return d },
				CheckSandbox: func(context.Context) program.SandboxProbe {
					return program.SandboxProbe{
						OK:              true,
						HasSocat:        true,
						Checked:         true,
						HostnameBlocked: tc.blocked,
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			steadyPolls(r)

			ctx, cancel := context.WithCancel(context.Background())
			cancel = fs.atEnd(cancel)
			done := make(chan error, 1)
			go func() { done <- r.Run(ctx) }()

			<-fs.endCh
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			prog.mu.Lock()
			prompts := append([]string(nil), prog.prompts...)
			prog.mu.Unlock()
			if len(prompts) != 2 {
				t.Fatalf("expected 2 Start calls, got %d", len(prompts))
			}

			for i, p := range prompts {
				rest := p
				if tc.wantNotice {
					noticeIdx := strings.Index(p, "Note: run_command cannot start")
					if noticeIdx != 0 {
						t.Fatalf("call %d expected shell notice first, got %q", i+1, p)
					}
					_, afterNotice, ok := strings.Cut(p, "\n\n")
					if !ok {
						t.Fatalf("call %d missing separator after shell notice: %q", i+1, p)
					}
					rest = afterNotice
				} else if strings.Contains(p, "Note: run_command cannot start") {
					t.Fatalf("call %d unexpected shell notice: %q", i+1, p)
				}

				prefix, afterPrefix, ok := strings.Cut(rest, "\n\n")
				if !ok {
					t.Fatalf("call %d missing separator after conflict prefix: %q", i+1, rest)
				}
				lines := strings.Split(prefix, "\n")
				if len(lines) != 4 {
					t.Fatalf("call %d expected 4-line conflict prefix, got %d lines: %q", i+1, len(lines), prefix)
				}
				for _, want := range []string{"The runner prepared the merge of kura/kur-34", "Files with conflicts: README.md.", "without markers", "the runner makes the commit"} {
					if !strings.Contains(prefix, want) {
						t.Fatalf("call %d missing %q in conflict prefix: %q", i+1, want, prefix)
					}
				}
				if i == 1 && !strings.HasPrefix(afterPrefix, "The previous session filled its context window") {
					t.Fatalf("rotated prompt must place conflict prefix directly before rotation notice, got %q", afterPrefix)
				}
				if !strings.Contains(afterPrefix, "original prompt") {
					t.Fatalf("call %d missing original prompt: %q", i+1, afterPrefix)
				}
			}
		})
	}
}

func TestRealMergeConflictMessages(t *testing.T) {
	t.Run("default branch conflict on start", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_realdef")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/realdef")
		pushRemoteFiles(t, bare, "kura/kur-40", "main", map[string]string{"README.md": "job branch\n"}, "job change")
		pushRemoteFiles(t, bare, "main", "main", map[string]string{"README.md": "default branch\n", "from-main.txt": "keep\n"}, "main change")

		gotPrompt := make(chan string, 1)
		gotMarkers := make(chan bool, 1)
		gotKept := make(chan bool, 1)
		gotConflictBranch := make(chan string, 1)
		var r *Runner
		prog := &fakeProgram{
			name: program.Codex,
			onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
				gotPrompt <- spec.Prompt
				gotConflictBranch <- r.worktreeConflictBranch("KUR-40-i1")
				data, _ := os.ReadFile(filepath.Join(spec.Dir, "README.md"))
				gotMarkers <- strings.Contains(string(data), "<<<<<<< ")
				_, err := os.Stat(filepath.Join(spec.Dir, "from-main.txt"))
				gotKept <- err == nil
				s := newFakeSession("s-rd")
				go func() {
					_ = os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("resolved\n"), 0o600)
					s.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					<-s.finishCh
					s.res = program.Result{Outcome: program.Done}
					close(s.events)
				}()
				return s, nil
			},
		}

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-rd", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-40", Title: "Real default conflict"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex,
						Prompt:  "original prompt",
						Minutes: 5,
						Repo: &JobRepo{
							Name: "acme/realdef", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-40", MergeDefault: true,
						},
					}},
				})
				return true
			}
			<-r.Context().Done()
			return true
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_realdef", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		prompt := <-gotPrompt
		if br := <-gotConflictBranch; br != "main" {
			t.Fatalf("expected stored conflict branch main, got %q", br)
		}
		if !<-gotMarkers {
			t.Fatal("expected real conflict markers in README.md")
		}
		if !<-gotKept {
			t.Fatal("expected non-conflicting file from-main.txt from main in working tree")
		}
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected resolved conflict job done, got %+v", end)
		}

		prefix, rest, ok := strings.Cut(prompt, "\n\n")
		if !ok || rest != "original prompt" {
			t.Fatalf("unexpected prompt layout: %q", prompt)
		}
		if lines := strings.Split(prefix, "\n"); len(lines) != 4 {
			t.Fatalf("expected 4-line prefix, got %d: %q", len(lines), prefix)
		}
		for _, want := range []string{"the default branch (main)", "no MERGE_HEAD", "Files with conflicts: README.md.", "without markers", "must stay", "the runner makes the commit"} {
			if !strings.Contains(prefix, want) {
				t.Fatalf("expected %q in prefix, got %q", want, prefix)
			}
		}
	})

	t.Run("job branch pushed during job", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_realjb")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/realjb")

		gotTurn := make(chan string, 1)
		gotMarkers := make(chan bool, 1)
		gotConflictBranch := make(chan string, 1)
		var r *Runner
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-rj"), sentCh: make(chan string, 4)}
				go func() {
					_ = os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("agent edit\n"), 0o600)
					pushRemoteFiles(t, bare, "kura/kur-41", "main", map[string]string{"README.md": "remote push\n"}, "remote push")
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						gotTurn <- msg
						gotConflictBranch <- r.worktreeConflictBranch("KUR-41-i1")
						data, _ := os.ReadFile(filepath.Join(spec.Dir, "README.md"))
						gotMarkers <- strings.Contains(string(data), "<<<<<<< ")
						_ = os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("combined\n"), 0o600)
						cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					select {
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					cs.res = program.Result{Outcome: program.Done}
					close(cs.events)
				}()
				return cs, nil
			},
		}

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-rj", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-41", Title: "Real job branch conflict"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex,
						Prompt:  "do work",
						Minutes: 5,
						Repo: &JobRepo{
							Name: "acme/realjb", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-41",
						},
					}},
				})
				return true
			}
			<-r.Context().Done()
			return true
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_realjb", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected resolved job-branch conflict done, got %+v", end)
		}
		select {
		case msg := <-gotTurn:
			if br := <-gotConflictBranch; br != "kura/kur-41" {
				t.Fatalf("expected stored conflict branch kura/kur-41, got %q", br)
			}
			if !<-gotMarkers {
				t.Fatal("expected real conflict markers in README.md")
			}
			if lines := strings.Split(msg, "\n"); len(lines) != 4 {
				t.Fatalf("expected 4-line turn prompt, got %d: %q", len(lines), msg)
			}
			for _, want := range []string{"kura/kur-41", "KUR-41", "no MERGE_HEAD", "Files with conflicts: README.md.", "without markers", "must stay", "Commit:", "the runner makes the commit"} {
				if !strings.Contains(msg, want) {
					t.Fatalf("expected %q in conflict turn prompt, got %q", want, msg)
				}
			}
			if strings.Contains(msg, "the default branch") {
				t.Fatalf("job-branch conflict turn prompt must name kura/kur-41, not the default branch: %q", msg)
			}
		default:
			t.Fatal("expected conflict turn prompt to be sent")
		}
	})

	t.Run("default branch conflict between turns", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_realsync")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/realsync")

		pushedReady := make(chan struct{})
		gotTurn := make(chan string, 1)
		gotMarkers := make(chan bool, 1)
		gotConflictBranch := make(chan string, 1)
		var r *Runner
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-rs"), sentCh: make(chan string, 4)}
				cs.sendNow = false
				go func() {
					_ = os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("agent edit\n"), 0o600)
					pushRemoteFiles(t, bare, "main", "main", map[string]string{"README.md": "main moved\n"}, "main moved")
					close(pushedReady)
					// Wait until deliverPendingInputs queued default_moved before ending turn 1.
				waitInput:
					for {
						select {
						case batch := <-fs.stepCh:
							for _, st := range batch.Steps {
								if st.Kind == StepMessage && st.Title == "default_moved" {
									break waitInput
								}
							}
						case <-cs.finishCh:
							break waitInput
						case <-cs.stopCh:
							break waitInput
						}
					}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						gotTurn <- msg
						gotConflictBranch <- r.worktreeConflictBranch("KUR-42-i1")
						data, _ := os.ReadFile(filepath.Join(spec.Dir, "README.md"))
						gotMarkers <- strings.Contains(string(data), "<<<<<<< ")
						_ = os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("combined\n"), 0o600)
						// The program reads the one text once, however many inputs asked for the merge.
						cs.events <- program.Event{Kind: program.InputRead, Body: msg, At: time.UnixMilli(2)}
						cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					select {
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					cs.res = program.Result{Outcome: program.Done}
					close(cs.events)
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-rs", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-42", Title: "Real sync conflict"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex,
						Prompt:  "do work",
						Minutes: 5,
						Repo: &JobRepo{
							Name: "acme/realsync", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-42",
						},
					}},
				})
				return true
			case 2:
				select {
				case <-pushedReady:
				case <-r.Context().Done():
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job: "job-rs",
						Items: []InputItem{
							{ID: "in-def", Kind: "default_moved", Text: "default moved"},
							{ID: "in-con", Kind: "conflict", Text: "conflict with main"},
						},
					}},
				})
				return true
			default:
				<-r.Context().Done()
				return true
			}
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_realsync", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected resolved sync conflict done, got %+v", end)
		}
		select {
		case msg := <-gotTurn:
			if br := <-gotConflictBranch; br != "main" {
				t.Fatalf("expected stored conflict branch main, got %q", br)
			}
			if !<-gotMarkers {
				t.Fatal("expected real conflict markers in README.md")
			}
			if lines := strings.Split(msg, "\n"); len(lines) != 4 {
				t.Fatalf("expected 4-line turn prompt, got %d: %q", len(lines), msg)
			}
			for _, want := range []string{"the default branch (main)", "KUR-42", "no MERGE_HEAD", "Files with conflicts: README.md.", "without markers", "must stay", "Commit:", "the runner makes the commit"} {
				if !strings.Contains(msg, want) {
					t.Fatalf("expected %q in sync conflict turn prompt, got %q", want, msg)
				}
			}
		default:
			t.Fatal("expected sync conflict turn prompt to be sent")
		}
	})
}

type wrapSessionProgram struct {
	name  string
	start func(context.Context, program.Spec) (*captureSendSession, error)
}

func (p *wrapSessionProgram) Name() string { return p.name }
func (p *wrapSessionProgram) Check(context.Context) (program.Status, error) {
	return program.Status{}, nil
}
func (p *wrapSessionProgram) Start(ctx context.Context, spec program.Spec) (program.Session, error) {
	return p.start(ctx, spec)
}

func TestSyncLoopDoesNotResetFlushDelay(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_delay")
	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_delay", Name: "r"},
		StepFlushDelay: 50 * time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	rj, err := newRunningJob(r, Job{ID: "job-delay", Attempt: 1, Issue: JobIssue{Key: "KUR-33"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	go rj.syncLoop()

	rj.recordStep(StepText, "t", "s1", time.UnixMilli(1), 0)
	stopFeed := make(chan struct{})
	feedDone := make(chan struct{})
	go func() {
		defer close(feedDone)
		tk := time.NewTicker(10 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-tk.C:
				rj.recordStep(StepText, "t", "more", time.UnixMilli(2), 0)
			case <-stopFeed:
				return
			}
		}
	}()

	batch := <-fs.stepCh
	close(stopFeed)
	<-feedDone
	close(rj.syncStop)
	<-rj.syncDone
	rj.deadlineTimer.Stop()
	rj.cancel()
	if len(batch.Steps) == 0 || len(batch.Steps) >= maxBatchSteps {
		t.Fatalf("expected partial batch flushed on first-step delay, got %d steps", len(batch.Steps))
	}
}

func TestUnmarkedConflictAsksOnceAndReportsKeptFiles(t *testing.T) {
	// Verify mixed prompt wording directly as well.
	mixed := conflictTurnPromptFor("KUR-35", "main", "main", []string{"a.txt", "bin.dat"}, []string{"a.txt"}, []string{"bin.dat"})
	for _, want := range []string{"the default branch (main)", "Files with conflict markers to resolve: a.txt", "Conflict files without markers that are unchanged since preparation: bin.dat", "keep it as it is, change it, or delete it"} {
		if !strings.Contains(mixed, want) {
			t.Fatalf("expected %q in mixed conflict prompt, got %q", want, mixed)
		}
	}

	fs := newFakeServer(t, "kura_runner_unmarked")
	cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unmarked")

	// Seed delmod.txt and binary bin.dat on main.
	seed := t.TempDir()
	mustGit(t, "", "clone", bare, seed)
	mustGit(t, seed, "config", "user.name", "Seed")
	mustGit(t, seed, "config", "user.email", "seed@example.test")
	if err := os.WriteFile(filepath.Join(seed, "delmod.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "bin.dat"), []byte{0x00, 0x01, 0x02, 'b'}, 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "delmod.txt", "bin.dat")
	mustGit(t, seed, "commit", "-m", "seed unmarked")
	mustGit(t, seed, "push", bare, "HEAD:refs/heads/main")

	// Create job branch kura/kur-35 modifying both files.
	branchWT := t.TempDir()
	mustGit(t, "", "clone", "--branch", "main", bare, branchWT)
	mustGit(t, branchWT, "config", "user.name", "Branch")
	mustGit(t, branchWT, "config", "user.email", "branch@example.test")
	mustGit(t, branchWT, "checkout", "-b", "kura/kur-35")
	if err := os.WriteFile(filepath.Join(branchWT, "delmod.txt"), []byte("branch edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(branchWT, "bin.dat"), []byte{0x00, 0x01, 0x02, 'o'}, 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, branchWT, "add", "delmod.txt", "bin.dat")
	mustGit(t, branchWT, "commit", "-m", "branch edits")
	mustGit(t, branchWT, "push", bare, "HEAD:refs/heads/kura/kur-35")

	// Advance main: delete delmod.txt and modify bin.dat.
	mustGit(t, seed, "rm", "delmod.txt")
	if err := os.WriteFile(filepath.Join(seed, "bin.dat"), []byte{0x00, 0x01, 0x02, 't'}, 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "-A")
	mustGit(t, seed, "commit", "-m", "main delete and binary")
	mustGit(t, seed, "push", bare, "HEAD:refs/heads/main")

	gotPrompt := make(chan string, 1)
	gotFollowUp := make(chan string, 1)
	extraPrompt := make(chan string, 1)
	prog := &wrapSessionProgram{
		name: program.Codex,
		start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
			gotPrompt <- spec.Prompt
			cs := &captureSendSession{
				fakeSession: newFakeSession("s-unm"),
				sentCh:      make(chan string, 4),
			}
			go func() {
				// Turn 1 leaves both unmarked conflict files untouched.
				cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
				select {
				case msg := <-cs.sentCh:
					gotFollowUp <- msg
					// Turn 2 deletes delmod.txt and deliberately keeps bin.dat as prepared.
					_ = os.Remove(filepath.Join(spec.Dir, "delmod.txt"))
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
				case <-cs.finishCh:
				case <-cs.stopCh:
				}
				select {
				case msg := <-cs.sentCh:
					extraPrompt <- msg
				case <-cs.finishCh:
				case <-cs.stopCh:
				}
				cs.res = program.Result{Outcome: program.Done}
				close(cs.events)
			}()
			return cs, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-unm", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i1", Key: "KUR-35", Title: "Unmarked conflict"},
					Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Prompt:  "original prompt",
					Minutes: 5,
					Repo: &JobRepo{
						Name: "acme/unmarked", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-35", MergeDefault: true,
					},
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unmarked", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	initial := <-gotPrompt
	for _, want := range []string{"bin.dat", "delmod.txt", "without markers"} {
		if !strings.Contains(initial, want) {
			t.Fatalf("expected %q in initial conflict prompt, got %q", want, initial)
		}
	}
	followUp := <-gotFollowUp
	for _, want := range []string{"bin.dat", "delmod.txt", "no conflict markers", "unchanged since preparation", "keep it as it is, change it, or delete it"} {
		if !strings.Contains(followUp, want) {
			t.Fatalf("expected %q in follow-up prompt, got %q", want, followUp)
		}
	}
	end := <-fs.endCh
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-extraPrompt:
		t.Fatalf("expected only one follow-up question, got extra prompt: %q", msg)
	default:
	}
	if end.Outcome != OutcomeDone {
		t.Fatalf("expected job done after keeping bin.dat and deleting delmod.txt, got %+v", end)
	}
	if end.Detail != "Kept unchanged conflict files: bin.dat" {
		t.Fatalf("end.Detail = %q, want %q", end.Detail, "Kept unchanged conflict files: bin.dat")
	}

	var sawAsked, sawKept bool
	fs.mu.Lock()
	for _, batch := range fs.steps {
		for _, st := range batch.Steps {
			if st.Title == "Conflict decision requested" && strings.Contains(st.Body, "bin.dat") && strings.Contains(st.Body, "delmod.txt") {
				sawAsked = true
			}
			if st.Title == "Kept unchanged conflict files" && st.Body == "bin.dat" {
				sawKept = true
			}
		}
	}
	fs.mu.Unlock()
	if !sawAsked || !sawKept {
		t.Fatalf("expected decision and kept steps, sawAsked=%v sawKept=%v", sawAsked, sawKept)
	}

	parentsOut, err := exec.Command("git", "-C", bare, "show", "-s", "--format=%P", "refs/heads/kura/kur-35").Output()
	if err != nil {
		t.Fatalf("git show parents: %v", err)
	}
	parents := strings.Fields(strings.TrimSpace(string(parentsOut)))
	if len(parents) != 2 {
		t.Fatalf("expected 2-parent merge commit pushed, got %v", parents)
	}
	bodyOut, err := exec.Command("git", "-C", bare, "show", "-s", "--format=%B", "refs/heads/kura/kur-35").Output()
	if err != nil {
		t.Fatalf("git show body: %v", err)
	}
	body := strings.TrimSpace(string(bodyOut))
	if !strings.Contains(body, "Kept unchanged conflict files: bin.dat") || strings.Contains(body, "delmod.txt") {
		t.Fatalf("unexpected pushed merge commit body: %q", body)
	}
}

func seedBinaryConflictRepo(t *testing.T, bare, branch string, files map[string]byte) (branchOID, mainOID string) {
	t.Helper()
	seed := t.TempDir()
	mustGit(t, "", "clone", bare, seed)
	mustGit(t, seed, "config", "user.name", "Seed")
	mustGit(t, seed, "config", "user.email", "seed@example.test")
	for rel, b := range files {
		if err := os.WriteFile(filepath.Join(seed, rel), []byte{0x00, 0x01, b}, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustGit(t, seed, "add", "-A")
	mustGit(t, seed, "commit", "-m", "seed binary")
	mustGit(t, seed, "push", bare, "HEAD:refs/heads/main")

	wt := t.TempDir()
	mustGit(t, "", "clone", "--branch", "main", bare, wt)
	mustGit(t, wt, "config", "user.name", "Branch")
	mustGit(t, wt, "config", "user.email", "branch@example.test")
	mustGit(t, wt, "checkout", "-b", branch)
	for rel := range files {
		if err := os.WriteFile(filepath.Join(wt, rel), []byte{0x00, 0x02, 'o'}, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustGit(t, wt, "add", "-A")
	mustGit(t, wt, "commit", "-m", "branch binary")
	mustGit(t, wt, "push", bare, "HEAD:refs/heads/"+branch)
	out, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/"+branch).Output()
	if err != nil {
		t.Fatal(err)
	}
	branchOID = strings.TrimSpace(string(out))

	for rel := range files {
		if err := os.WriteFile(filepath.Join(seed, rel), []byte{0x00, 0x03, 't'}, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustGit(t, seed, "add", "-A")
	mustGit(t, seed, "commit", "-m", "main binary")
	mustGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	out, err = exec.Command("git", "-C", bare, "rev-parse", "refs/heads/main").Output()
	if err != nil {
		t.Fatal(err)
	}
	mainOID = strings.TrimSpace(string(out))
	return branchOID, mainOID
}

type queueFirstSession struct {
	*fakeSession
	sentCh     chan string
	queueFirst atomic.Bool
}

func (s *queueFirstSession) Send(ctx context.Context, text string) (bool, error) {
	if s.queueFirst.CompareAndSwap(true, false) {
		return false, nil
	}
	now, err := s.fakeSession.Send(ctx, text)
	if err == nil {
		select {
		case s.sentCh <- text:
		default:
		}
	}
	return now, err
}

type queueFirstProgram struct {
	name  string
	start func(context.Context, program.Spec) (*queueFirstSession, error)
}

func (p *queueFirstProgram) Name() string { return p.name }
func (p *queueFirstProgram) Check(context.Context) (program.Status, error) {
	return program.Status{}, nil
}
func (p *queueFirstProgram) Start(ctx context.Context, spec program.Spec) (program.Session, error) {
	return p.start(ctx, spec)
}

func TestUnmarkedConflictNonFinalTurn(t *testing.T) {
	waitStep := func(t *testing.T, stepCh <-chan StepsRequest, doneCh <-chan struct{}, match func(Step) bool) {
		t.Helper()
		for {
			select {
			case batch := <-stepCh:
				for _, st := range batch.Steps {
					if match(st) {
						return
					}
				}
			case <-doneCh:
				t.Fatal("session finished before expected step")
			}
		}
	}

	t.Run("ev.More", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_unm_more")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unmmore")
		seedBinaryConflictRepo(t, bare, "kura/kur-36", map[string]byte{"bin.dat": 'b'})

		gotFollowUp := make(chan string, 1)
		askedEarly := make(chan string, 1)
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-more"), sentCh: make(chan string, 4)}
				go func() {
					cs.events <- program.Event{Kind: program.Turn, More: true, At: time.UnixMilli(1)}
					cs.events <- program.Event{Kind: program.Notice, Title: "turn1-done", At: time.UnixMilli(2)}
					waitStep(t, fs.stepCh, cs.finishCh, func(st Step) bool { return st.Title == "turn1-done" })
					select {
					case msg := <-cs.sentCh:
						askedEarly <- msg
					default:
					}
					cs.events <- program.Event{Kind: program.Turn, More: false, At: time.UnixMilli(3)}
					select {
					case msg := <-cs.sentCh:
						gotFollowUp <- msg
						cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(4)}
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
					close(cs.events)
				}()
				return cs, nil
			},
		}

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-unm-more", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-36", Title: "Unmarked more"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/unmmore", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-36", MergeDefault: true},
					}},
				})
				return true
			}
			<-r.Context().Done()
			return true
		}

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unm_more", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		followUp := <-gotFollowUp
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		select {
		case msg := <-askedEarly:
			t.Fatalf("must not ask during ev.More turn, got %q", msg)
		default:
		}
		if !strings.Contains(followUp, "bin.dat") {
			t.Fatalf("expected follow-up naming bin.dat, got %q", followUp)
		}
		if end.Outcome != OutcomeDone || end.Detail != "Kept unchanged conflict files: bin.dat" {
			t.Fatalf("unexpected end: %+v", end)
		}
	})

	t.Run("waiting inbox message", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_unm_inbox")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unminbox")
		seedBinaryConflictRepo(t, bare, "kura/kur-36", map[string]byte{"bin.dat": 'b'})

		started := make(chan struct{})
		gotFollowUp := make(chan string, 1)
		askedEarly := make(chan string, 1)
		prog := &queueFirstProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*queueFirstSession, error) {
				qs := &queueFirstSession{fakeSession: newFakeSession("s-inbox"), sentCh: make(chan string, 4)}
				qs.queueFirst.Store(true)
				close(started)
				go func() {
					waitStep(t, fs.stepCh, qs.finishCh, func(st Step) bool { return st.Kind == StepMessage && st.Title == "comment" })
					qs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					qs.events <- program.Event{Kind: program.Notice, Title: "turn1-done", At: time.UnixMilli(2)}
					waitStep(t, fs.stepCh, qs.finishCh, func(st Step) bool { return st.Title == "turn1-done" })
					select {
					case msg := <-qs.sentCh:
						askedEarly <- msg
					default:
					}
					qs.events <- program.Event{Kind: program.InputRead, Body: "please also check", At: time.UnixMilli(3)}
					qs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(4)}
					select {
					case msg := <-qs.sentCh:
						gotFollowUp <- msg
						qs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(5)}
					case <-qs.finishCh:
					case <-qs.stopCh:
					}
					<-qs.finishCh
					qs.res = program.Result{Outcome: program.Done}
					close(qs.events)
				}()
				return qs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-unm-inbox", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-36", Title: "Unmarked inbox"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/unminbox", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-36", MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-r.Context().Done():
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-unm-inbox",
						Items: []InputItem{{ID: "in-1", Kind: "comment", Text: "please also check"}},
					}},
				})
				return true
			default:
				<-r.Context().Done()
				return true
			}
		}

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unm_inbox", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		followUp := <-gotFollowUp
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		select {
		case msg := <-askedEarly:
			t.Fatalf("must not ask while comment input is waiting, got %q", msg)
		default:
		}
		if !strings.Contains(followUp, "bin.dat") {
			t.Fatalf("expected follow-up naming bin.dat, got %q", followUp)
		}
		if end.Outcome != OutcomeDone || end.Detail != "Kept unchanged conflict files: bin.dat" {
			t.Fatalf("unexpected end: %+v", end)
		}
	})

	t.Run("pending target sync", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_unm_sync")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unmsync")
		_, mainOID := seedBinaryConflictRepo(t, bare, "kura/kur-36", map[string]byte{"bin.dat": 'b'})

		// Prepare a newer commit on main before the runner starts; poll 2 advances
		// refs/heads/main to newerMainOID right before delivering default_moved.
		nextWT := t.TempDir()
		mustGit(t, "", "clone", "--branch", "main", bare, nextWT)
		mustGit(t, nextWT, "config", "user.name", "Seed")
		mustGit(t, nextWT, "config", "user.email", "seed@example.test")
		if err := os.WriteFile(filepath.Join(nextWT, "later-main.txt"), []byte("from newer main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(t, nextWT, "add", "later-main.txt")
		mustGit(t, nextWT, "commit", "-m", "newer main commit")
		mustGit(t, nextWT, "push", bare, "HEAD:refs/heads/next-main")
		newerOut, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/next-main").Output()
		if err != nil {
			t.Fatal(err)
		}
		newerMainOID := strings.TrimSpace(string(newerOut))
		if newerMainOID == mainOID {
			t.Fatal("expected newerMainOID to differ from mainOID")
		}

		started := make(chan struct{})
		gotFollowUp := make(chan string, 1)
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-sync"), sentCh: make(chan string, 4)}
				close(started)
				go func() {
					waitStep(t, fs.stepCh, cs.finishCh, func(st Step) bool { return st.Kind == StepMessage && st.Title == "default_moved" })
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						gotFollowUp <- msg
						cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
					close(cs.events)
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-unm-sync", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-36", Title: "Unmarked sync"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/unmsync", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-36", MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-r.Context().Done():
					return true
				}
				if out, uErr := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); uErr != nil {
					http.Error(w, fmt.Sprintf("update-ref: %v: %s", uErr, out), 500)
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-unm-sync",
						Items: []InputItem{{ID: "in-def", Kind: "default_moved", Text: "default moved"}},
					}},
				})
				return true
			default:
				<-r.Context().Done()
				return true
			}
		}

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unm_sync", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		followUp := <-gotFollowUp
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(followUp, "bin.dat") {
			t.Fatalf("expected follow-up naming bin.dat after pending sync, got %q", followUp)
		}
		if end.Outcome != OutcomeDone || end.Detail != "Kept unchanged conflict files: bin.dat" {
			t.Fatalf("unexpected end: %+v", end)
		}
		if out, mErr := exec.Command("git", "-C", bare, "merge-base", "--is-ancestor", newerMainOID, "refs/heads/kura/kur-36").CombinedOutput(); mErr != nil {
			t.Fatalf("expected final branch to contain newer main %s: %v: %s", newerMainOID, mErr, out)
		}
		laterOut, err := exec.Command("git", "-C", bare, "show", "refs/heads/kura/kur-36:later-main.txt").Output()
		if err != nil {
			t.Fatalf("expected later-main.txt on final branch: %v", err)
		}
		if string(laterOut) != "from newer main\n" {
			t.Fatalf("later-main.txt = %q, want %q", string(laterOut), "from newer main\n")
		}
	})

	runSyncLeakCase := func(t *testing.T, name, token, repoName, issueKey, branch string, repair bool) {
		t.Helper()
		fs := newFakeServer(t, token)
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, repoName)
		branchOID, mainOID := seedBinaryConflictRepo(t, bare, branch, map[string]byte{"bin.dat": 'b'})

		// Prepare a newer commit on main before the runner starts; poll 2 advances
		// refs/heads/main to newerMainOID right before delivering default_moved.
		nextWT := t.TempDir()
		mustGit(t, "", "clone", "--branch", "main", bare, nextWT)
		mustGit(t, nextWT, "config", "user.name", "Seed")
		mustGit(t, nextWT, "config", "user.email", "seed@example.test")
		if err := os.WriteFile(filepath.Join(nextWT, "later-main.txt"), []byte("from newer main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(t, nextWT, "add", "later-main.txt")
		mustGit(t, nextWT, "commit", "-m", "newer main commit")
		mustGit(t, nextWT, "push", bare, "HEAD:refs/heads/next-main")
		newerOut, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/next-main").Output()
		if err != nil {
			t.Fatal(err)
		}
		newerMainOID := strings.TrimSpace(string(newerOut))
		if newerMainOID == mainOID {
			t.Fatal("expected newerMainOID to differ from mainOID")
		}

		type snapshot struct {
			msg    string
			local  string
			remote string
			parent string
			files  []string
			state  map[string]string
		}
		started := make(chan struct{})
		snapCh := make(chan snapshot, 1)
		wtKey := issueKey + "-i1"
		var r *Runner
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-sync-leak"), sentCh: make(chan string, 4)}
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, func(st Step) bool { return st.Kind == StepMessage && st.Title == "default_moved" })
					// Resolve the conflict, but leave a sensitive file (.env) in the tree.
					_ = os.WriteFile(filepath.Join(spec.Dir, "bin.dat"), []byte{0x00, 0x09, 'r'}, 0o600)
					_ = os.WriteFile(filepath.Join(spec.Dir, ".env"), []byte("APP_MODE=test\n"), 0o600)
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						localOID, _ := r.repo.BranchHeadFor(context.Background(), repoName, "i1", issueKey, branch, "main", nil)
						remoteOut, _ := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/"+branch).Output()
						parent, files := r.worktreeConflicts(wtKey)
						snapCh <- snapshot{
							msg:    msg,
							local:  localOID,
							remote: strings.TrimSpace(string(remoteOut)),
							parent: parent,
							files:  files,
							state:  r.worktreeConflictState(wtKey),
						}
						if repair {
							_ = os.Remove(filepath.Join(spec.Dir, ".env"))
						}
						cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-" + name, Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: issueKey, Title: "Sync with secret"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: repoName, CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				if out, uErr := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); uErr != nil {
					http.Error(w, fmt.Sprintf("update-ref: %v: %s", uErr, out), 500)
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-" + name,
						Items: []InputItem{{ID: "in-def", Kind: "default_moved", Text: "default moved"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: token, Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		var snap snapshot
		select {
		case snap = <-snapCh:
		default:
			t.Fatal("expected secret repair turn to be sent while conflict is open and target sync waits")
		}
		for _, want := range []string{".env", "Nothing was committed or pushed"} {
			if !strings.Contains(snap.msg, want) {
				t.Fatalf("expected %q in repair prompt, got %q", want, snap.msg)
			}
		}
		if snap.local != branchOID || snap.remote != branchOID {
			t.Fatalf("expected nothing committed or pushed before repair: local=%s remote=%s want=%s", snap.local, snap.remote, branchOID)
		}
		if snap.parent != mainOID || !slices.Equal(snap.files, []string{"bin.dat"}) {
			t.Fatalf("expected conflict record preserved before repair, got parent=%s files=%v (want %s [bin.dat])", snap.parent, snap.files, mainOID)
		}
		if !strings.HasPrefix(snap.state["bin.dat"], "file:0:") {
			t.Fatalf("expected ConflictState preserved before repair, got %v", snap.state)
		}

		if repair {
			if end.Outcome != OutcomeDone {
				t.Fatalf("expected done after secret repair, got %+v", end)
			}
			if out, mErr := exec.Command("git", "-C", bare, "merge-base", "--is-ancestor", newerMainOID, "refs/heads/"+branch).CombinedOutput(); mErr != nil {
				t.Fatalf("expected final branch to contain newer main %s: %v: %s", newerMainOID, mErr, out)
			}
			laterOut, err := exec.Command("git", "-C", bare, "show", "refs/heads/"+branch+":later-main.txt").Output()
			if err != nil {
				t.Fatalf("expected later-main.txt on final branch: %v", err)
			}
			if string(laterOut) != "from newer main\n" {
				t.Fatalf("later-main.txt = %q, want %q", string(laterOut), "from newer main\n")
			}
			if err := exec.Command("git", "-C", bare, "cat-file", "-e", "refs/heads/"+branch+":.env").Run(); err == nil {
				t.Fatal("expected .env absent from final branch")
			}
			if parent, files := r.worktreeConflicts(wtKey); parent != "" || len(files) != 0 {
				t.Fatalf("expected conflict record cleared after commit, got parent=%s files=%v", parent, files)
			}
			return
		}

		if end.Outcome != OutcomeWaiting || end.WaitCause != "leak" || !strings.Contains(end.Detail, ".env") {
			t.Fatalf("expected waiting (leak) after unrepaired secret, got %+v", end)
		}
		localOID, err := r.repo.BranchHeadFor(context.Background(), repoName, "i1", issueKey, branch, "main", nil)
		if err != nil {
			t.Fatalf("BranchHeadFor: %v", err)
		}
		remoteOut, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/"+branch).Output()
		if err != nil {
			t.Fatalf("rev-parse remote branch: %v", err)
		}
		if localOID != branchOID || strings.TrimSpace(string(remoteOut)) != branchOID {
			t.Fatalf("expected nothing committed or pushed with unrepaired secret: local=%s remote=%s want=%s", localOID, strings.TrimSpace(string(remoteOut)), branchOID)
		}
		if parent, files := r.worktreeConflicts(wtKey); parent != mainOID || !slices.Equal(files, []string{"bin.dat"}) {
			t.Fatalf("expected conflict record preserved with unrepaired secret, got parent=%s files=%v (want %s [bin.dat])", parent, files, mainOID)
		}
		if st := r.worktreeConflictState(wtKey); !strings.HasPrefix(st["bin.dat"], "file:0:") {
			t.Fatalf("expected ConflictState preserved with unrepaired secret, got %v", st)
		}
	}

	t.Run("pending target sync with secret repaired", func(t *testing.T) {
		runSyncLeakCase(t, "unm-sync-leak", "kura_runner_unm_sync_leak", "acme/unmsyncleak", "KUR-43", "kura/kur-43", true)
	})

	t.Run("pending target sync with unrepaired secret", func(t *testing.T) {
		runSyncLeakCase(t, "unm-sync-leak-wait", "kura_runner_unm_sync_leak_wait", "acme/unmsyncleakwait", "KUR-44", "kura/kur-44", false)
	})

	t.Run("pending target sync with commit error", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_unm_sync_err")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unmsyncerr")
		branchOID, mainOID := seedBinaryConflictRepo(t, bare, "kura/kur-45", map[string]byte{"bin.dat": 'b'})

		started := make(chan struct{})
		wtKey := "KUR-45-i1"
		var r *Runner
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-sync-err"), sentCh: make(chan string, 4)}
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, func(st Step) bool { return st.Kind == StepMessage && st.Title == "default_moved" })
					// Resolve the conflict, then remove the runner's bare branch ref so CommitTurn
					// fails with a non-ErrConflicts, non-LeakError error while the conflict record stays open.
					_ = os.WriteFile(filepath.Join(spec.Dir, "bin.dat"), []byte{0x00, 0x09, 'r'}, 0o600)
					bareRepo := filepath.Join(r.repo.ReposDir, "acme", "unmsyncerr.git")
					_ = exec.Command("git", "-C", bareRepo, "update-ref", "-d", "refs/heads/kura/kur-45").Run()
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-unm-sync-err", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-45", Title: "Sync with commit error"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/unmsyncerr", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-45", MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-unm-sync-err",
						Items: []InputItem{{ID: "in-def", Kind: "default_moved", Text: "default moved"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unm_sync_err", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeFailed || !strings.Contains(end.Detail, "has no commit") {
			t.Fatalf("expected failed outcome from commit error while sync waited, got %+v", end)
		}
		remoteOut, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/kura/kur-45").Output()
		if err != nil {
			t.Fatalf("rev-parse remote branch: %v", err)
		}
		if got := strings.TrimSpace(string(remoteOut)); got != branchOID {
			t.Fatalf("expected nothing pushed on commit error: remote=%s want=%s", got, branchOID)
		}
		if parent, files := r.worktreeConflicts(wtKey); parent != mainOID || !slices.Equal(files, []string{"bin.dat"}) {
			t.Fatalf("expected conflict record preserved on commit error, got parent=%s files=%v (want %s [bin.dat])", parent, files, mainOID)
		}
		if st := r.worktreeConflictState(wtKey); !strings.HasPrefix(st["bin.dat"], "file:0:") {
			t.Fatalf("expected ConflictState preserved on commit error, got %v", st)
		}
	})
}

func TestSecondUnmarkedConflictInSameJob(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_unm2")
	cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unm2")

	// Seed m1.md, bin1.dat, and bin2.dat on main.
	seed := t.TempDir()
	mustGit(t, "", "clone", bare, seed)
	mustGit(t, seed, "config", "user.name", "Seed")
	mustGit(t, seed, "config", "user.email", "seed@example.test")
	if err := os.WriteFile(filepath.Join(seed, "m1.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "bin1.dat"), []byte{0x00, 0x01, 'b'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "bin2.dat"), []byte{0x00, 0x01, 'b'}, 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "-A")
	mustGit(t, seed, "commit", "-m", "seed")
	mustGit(t, seed, "push", bare, "HEAD:refs/heads/main")

	wt := t.TempDir()
	mustGit(t, "", "clone", "--branch", "main", bare, wt)
	mustGit(t, wt, "config", "user.name", "Branch")
	mustGit(t, wt, "config", "user.email", "branch@example.test")
	mustGit(t, wt, "checkout", "-b", "kura/kur-37")
	if err := os.WriteFile(filepath.Join(wt, "m1.md"), []byte("branch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "bin1.dat"), []byte{0x00, 0x02, 'o'}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "bin2.dat"), []byte{0x00, 0x02, 'o'}, 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "add", "-A")
	mustGit(t, wt, "commit", "-m", "branch edits")
	mustGit(t, wt, "push", bare, "HEAD:refs/heads/kura/kur-37")

	// Conflict 1 on main: marker conflict m1.md + unmarked bin1.dat.
	// Resolving m1.md + asking bin1.dat uses conflictTurns=1, then syncTargetBetweenTurns
	// starting Conflict 2 uses conflictTurns=2 (maxConflictTurns), so Conflict 2's
	// unmarked follow-up must still fire without depending on conflictTurns.
	if err := os.WriteFile(filepath.Join(seed, "m1.md"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "bin1.dat"), []byte{0x00, 0x03, 't'}, 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "-A")
	mustGit(t, seed, "commit", "-m", "main conflict 1")
	mustGit(t, seed, "push", bare, "HEAD:refs/heads/main")

	firstPrompt := make(chan struct{})
	var firstPromptOnce sync.Once
	prompts := make(chan string, 4)

	prog := &wrapSessionProgram{
		name: program.Codex,
		start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
			cs := &captureSendSession{fakeSession: newFakeSession("s-unm2"), sentCh: make(chan string, 4)}
			go func() {
				defer close(cs.events)
				// Turn 1: leave m1.md and bin1.dat untouched -> mixed prompt (conflictTurns=1).
				cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
				msg1 := <-cs.sentCh
				prompts <- msg1
				firstPromptOnce.Do(func() { close(firstPrompt) })

				// Queue default_moved before Turn 2 ends so Turn 2 commits and pushes merge 1
				// and immediately runs syncTargetBetweenTurns for Conflict 2 (conflictTurns=2).
			waitMoved:
				for {
					select {
					case batch := <-fs.stepCh:
						for _, st := range batch.Steps {
							if st.Kind == StepMessage && st.Title == "default_moved" {
								break waitMoved
							}
						}
					case <-cs.finishCh:
						return
					case <-cs.stopCh:
						return
					}
				}
				// Turn 2: resolve m1.md, keep bin1.dat -> merge 1 commits, then sync prepares Conflict 2.
				_ = os.WriteFile(filepath.Join(spec.Dir, "m1.md"), []byte("merged\n"), 0o600)
				cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
				select {
				case msg2 := <-cs.sentCh:
					prompts <- msg2
				case <-cs.finishCh:
					return
				case <-cs.stopCh:
					return
				}

				// Turn 3: leave bin2.dat untouched -> must still ask about bin2.dat even at conflictTurns=2.
				cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(3)}
				select {
				case msg3 := <-cs.sentCh:
					prompts <- msg3
					// Turn 4: keep bin2.dat -> commits and pushes merge 2.
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(4)}
				case <-cs.finishCh:
				case <-cs.stopCh:
				}
				<-cs.finishCh
				cs.res = program.Result{Outcome: program.Done}
			}()
			return cs, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		switch polls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-unm2", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i1", Key: "KUR-37", Title: "Two unmarked conflicts"},
					Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex, Prompt: "work", Minutes: 5,
					Repo: &JobRepo{Name: "acme/unm2", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-37", MergeDefault: true},
				}},
			})
			return true
		case 2:
			select {
			case <-firstPrompt:
			case <-r.Context().Done():
				return true
			}
			// Advance main with Conflict 2 on bin2.dat.
			if err := os.WriteFile(filepath.Join(seed, "bin2.dat"), []byte{0x00, 0x04, 'z'}, 0o600); err != nil {
				http.Error(w, err.Error(), 500)
				return true
			}
			mustGit(t, seed, "add", "bin2.dat")
			mustGit(t, seed, "commit", "-m", "main conflict 2")
			mustGit(t, seed, "push", bare, "HEAD:refs/heads/main")
			_ = json.NewEncoder(w).Encode(PollResponse{
				Inputs: []JobInputs{{
					Job:   "job-unm2",
					Items: []InputItem{{ID: "in-def2", Kind: "default_moved", Text: "default moved"}},
				}},
			})
			return true
		default:
			<-r.Context().Done()
			return true
		}
	}

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unm2", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := <-fs.endCh
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	close(prompts)
	var got []string
	for p := range prompts {
		got = append(got, p)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 conflict prompts (mixed #1, initial #2, follow-up #2), got %d: %q", len(got), got)
	}
	if !strings.Contains(got[0], "m1.md") || !strings.Contains(got[0], "bin1.dat") {
		t.Fatalf("unexpected prompt 1: %q", got[0])
	}
	if !strings.Contains(got[1], "bin2.dat") {
		t.Fatalf("unexpected prompt 2: %q", got[1])
	}
	if !strings.Contains(got[2], "bin2.dat") || !strings.Contains(got[2], "unchanged since preparation") {
		t.Fatalf("expected follow-up prompt for bin2.dat, got %q", got[2])
	}
	if end.Outcome != OutcomeDone {
		t.Fatalf("expected job done after second unmarked conflict, got %+v", end)
	}
	if end.Detail != "Kept unchanged conflict files: bin1.dat, bin2.dat" {
		t.Fatalf("end.Detail = %q, want %q", end.Detail, "Kept unchanged conflict files: bin1.dat, bin2.dat")
	}
}

func TestCommitLocalOnStopKeepsUnansweredUnmarkedConflict(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_unmstop")
	cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unmstop")
	branchOID, mainOID := seedBinaryConflictRepo(t, bare, "kura/kur-38", map[string]byte{"bin.dat": 'b'})

	wrote := make(chan struct{})
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			s := newFakeSession("s-unmstop")
			_ = os.WriteFile(filepath.Join(spec.Dir, "note.txt"), []byte("unfinished\n"), 0o600)
			close(wrote)
			go func() {
				<-s.stopCh
				s.res = program.Result{Outcome: program.Stopped}
				close(s.events)
			}()
			return s, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		switch polls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-unm-stop", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i1", Key: "KUR-38", Title: "Unmarked stop"},
					Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex, Prompt: "work", Minutes: 5,
					Repo: &JobRepo{Name: "acme/unmstop", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-38", MergeDefault: true},
				}},
			})
			return true
		case 2:
			<-wrote
			_ = json.NewEncoder(w).Encode(PollResponse{Stop: []StopItem{{Job: "job-unm-stop", Reason: "stop"}}})
			return true
		default:
			<-r.Context().Done()
			return true
		}
	}

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unmstop", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := <-fs.endCh
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if end.Outcome != OutcomeStopped {
		t.Fatalf("expected stopped, got %+v", end)
	}
	headOID, err := r.repo.BranchHeadFor(context.Background(), "acme/unmstop", "i1", "KUR-38", "kura/kur-38", "main", nil)
	if err != nil {
		t.Fatalf("BranchHeadFor: %v", err)
	}
	if headOID != branchOID {
		t.Fatalf("unanswered unmarked conflict must stay uncommitted on stop: head=%s want=%s", headOID, branchOID)
	}
	gotParent, gotFiles := r.worktreeConflicts("KUR-38-i1")
	if gotParent != mainOID || !slices.Equal(gotFiles, []string{"bin.dat"}) {
		t.Fatalf("expected conflict record preserved, got parent=%s files=%v (want %s [bin.dat])", gotParent, gotFiles, mainOID)
	}
	gotState := r.worktreeConflictState("KUR-38-i1")
	if !strings.HasPrefix(gotState["bin.dat"], "file:0:") {
		t.Fatalf("expected ConflictState preserved for bin.dat, got %v", gotState)
	}
}

func TestUnmarkedConflictUnansweredQuestionStaysOpen(t *testing.T) {
	assertUnresolved := func(t *testing.T, r *Runner, bare, repoName, issueKey, branch, branchOID, mainOID string) {
		t.Helper()
		headOID, err := r.repo.BranchHeadFor(context.Background(), repoName, "i1", issueKey, branch, "main", nil)
		if err != nil {
			t.Fatalf("BranchHeadFor: %v", err)
		}
		if headOID != branchOID {
			t.Fatalf("unanswered unmarked conflict must stay uncommitted: head=%s want=%s", headOID, branchOID)
		}
		remoteOut, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/"+branch).Output()
		if err != nil {
			t.Fatalf("rev-parse remote branch: %v", err)
		}
		if got := strings.TrimSpace(string(remoteOut)); got != branchOID {
			t.Fatalf("unanswered unmarked conflict must not push: remote=%s want=%s", got, branchOID)
		}
		wtKey := issueKey + "-i1"
		gotParent, gotFiles := r.worktreeConflicts(wtKey)
		if gotParent != mainOID || !slices.Equal(gotFiles, []string{"bin.dat"}) {
			t.Fatalf("expected conflict record preserved, got parent=%s files=%v (want %s [bin.dat])", gotParent, gotFiles, mainOID)
		}
		gotState := r.worktreeConflictState(wtKey)
		if !strings.HasPrefix(gotState["bin.dat"], "file:0:") {
			t.Fatalf("expected ConflictState preserved for bin.dat, got %v", gotState)
		}
	}

	t.Run("failed question turn", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_unmfail")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unmfail")
		branchOID, mainOID := seedBinaryConflictRepo(t, bare, "kura/kur-39", map[string]byte{"bin.dat": 'b'})

		gotFollowUp := make(chan string, 1)
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-unmfail"), sentCh: make(chan string, 4)}
				go func() {
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						gotFollowUp <- msg
						cs.events <- program.Event{Kind: program.Turn, Failed: true, At: time.UnixMilli(2)}
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Limit, Detail: "usage limit reached"}
					close(cs.events)
				}()
				return cs, nil
			},
		}

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-unm-fail", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-39", Title: "Unmarked fail"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/unmfail", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-39", MergeDefault: true},
					}},
				})
				return true
			}
			<-r.Context().Done()
			return true
		}

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unmfail", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		followUp := <-gotFollowUp
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(followUp, "bin.dat") {
			t.Fatalf("expected follow-up naming bin.dat, got %q", followUp)
		}
		if end.Outcome != OutcomeLimit {
			t.Fatalf("expected limit outcome, got %+v", end)
		}
		assertUnresolved(t, r, bare, "acme/unmfail", "KUR-39", "kura/kur-39", branchOID, mainOID)
	})

	t.Run("session ends without turn", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_unmeof")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unmeof")
		branchOID, mainOID := seedBinaryConflictRepo(t, bare, "kura/kur-40", map[string]byte{"bin.dat": 'b'})

		gotFollowUp := make(chan string, 1)
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-unmeof"), sentCh: make(chan string, 4)}
				go func() {
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						gotFollowUp <- msg
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					cs.res = program.Result{Outcome: program.Done}
					close(cs.events)
				}()
				return cs, nil
			},
		}

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-unm-eof", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-40", Title: "Unmarked eof"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/unmeof", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-40", MergeDefault: true},
					}},
				})
				return true
			}
			<-r.Context().Done()
			return true
		}

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unmeof", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		followUp := <-gotFollowUp
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(followUp, "bin.dat") {
			t.Fatalf("expected follow-up naming bin.dat, got %q", followUp)
		}
		if end.Outcome != OutcomeFailed {
			t.Fatalf("expected failed outcome when session ends without answering conflict question, got %+v", end)
		}
		assertUnresolved(t, r, bare, "acme/unmeof", "KUR-40", "kura/kur-40", branchOID, mainOID)
	})

	t.Run("move before answer", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_unmmove")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/unmmove")
		branchOID, mainOID := seedBinaryConflictRepo(t, bare, "kura/kur-41", map[string]byte{"bin.dat": 'b'})

		gotFollowUp := make(chan string, 1)
		asked := make(chan struct{})
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-unmmove"), sentCh: make(chan string, 4)}
				go func() {
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						gotFollowUp <- msg
						close(asked)
					case <-cs.finishCh:
						return
					case <-cs.stopCh:
						return
					}
					// Wait for either the handover-move prompt or direct stop.
					select {
					case <-cs.sentCh:
						cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
					case <-cs.stopCh:
					case <-cs.finishCh:
					}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Stopped}
					close(cs.events)
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-unm-move", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-41", Title: "Unmarked move"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/unmmove", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-41", MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-asked:
				case <-r.Context().Done():
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{Stop: []StopItem{{Job: "job-unm-move", Reason: "move"}}})
				return true
			default:
				<-r.Context().Done()
				return true
			}
		}

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_unmmove", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		followUp := <-gotFollowUp
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(followUp, "bin.dat") {
			t.Fatalf("expected follow-up naming bin.dat, got %q", followUp)
		}
		if end.Outcome != OutcomeStopped || end.Detail != "Moved to another runner" {
			t.Fatalf("expected moved outcome, got %+v", end)
		}
		assertUnresolved(t, r, bare, "acme/unmmove", "KUR-41", "kura/kur-41", branchOID, mainOID)
	})
}

func TestBranchMergedSkipsPushAndReportsUnpushedDiff(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_merged")
	fs.gitPushMerged = true
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/merged")
	const issueID, branch = "01a2b006-36ac-711d-8c5b-5f2babf1f254", "kura/5f2babf1f254"

	sess := newFakeSession("s-merged")
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			go func() {
				if err := os.WriteFile(filepath.Join(spec.Dir, "late.go"), []byte("package p\n"), 0o600); err != nil {
					t.Errorf("write late.go: %v", err)
				}
				sess.events <- program.Event{Kind: program.Turn}
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-merged", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: issueID, Key: "KUR-291", Title: "Post merge"},
					Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Repo: &JobRepo{
						Name: "acme/merged", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch,
					},
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_merged", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := <-fs.endCh
	fs.atEnd(cancel)()
	<-done

	if end.Outcome != OutcomeFailed {
		t.Fatalf("expected OutcomeFailed when push blocked by branch_merged, got %+v", end)
	}
	if !end.UnpushedAfterMerge || end.UnpushedCommits == nil || *end.UnpushedCommits != 1 {
		t.Fatalf("expected unpushed_after_merge=true and unpushed_commits=1, got %+v", end)
	}
	if !slices.Equal(end.UnpushedFiles, []string{"late.go"}) || end.UnpushedFilesMore != 0 {
		t.Fatalf("expected unpushed_files=[late.go] more=0, got %v more=%d", end.UnpushedFiles, end.UnpushedFilesMore)
	}
	fs.mu.Lock()
	prs := len(fs.prs)
	var readReqs, pushReqs int
	for _, g := range fs.gitReqs {
		if g.For == "read" {
			readReqs++
		} else if g.For == "push" {
			pushReqs++
		}
	}
	fs.mu.Unlock()
	if prs != 0 || pushReqs != 1 || readReqs < 2 {
		t.Fatalf("expected no PR call, 1 refused push token req, and read fetch after merge; got prs=%d push=%d read=%d", prs, pushReqs, readReqs)
	}
}

func TestCanceledJobRefreshesDefaultBeforeReportingUnpushed(t *testing.T) {
	cases := []struct {
		name      string
		onMain    map[string]string
		localFile string
		localBody string
		wantFiles []string
	}{
		{
			name:      "same correction already on main",
			onMain:    map[string]string{"fix.go": "package p\nvar fix = 1\n"},
			localFile: "fix.go",
			localBody: "package p\nvar fix = 1\n",
			wantFiles: nil,
		},
		{
			name:      "different correction not on main",
			onMain:    map[string]string{"other.go": "package p\nvar other = 1\n"},
			localFile: "extra.go",
			localBody: "package p\nvar extra = 1\n",
			wantFiles: []string{"extra.go"},
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFakeServer(t, fmt.Sprintf("kura_runner_cancel_%d", i))
			cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/canceled")
			issueID := fmt.Sprintf("01a2b006-36ac-711d-8c5b-5f2babf1f26%d", i)
			branch := fmt.Sprintf("kura/5f2babf1f26%d", i)
			jobID := fmt.Sprintf("job-cancel-%d", i)

			sess := newFakeSession(fmt.Sprintf("s-cancel-%d", i))
			wrote := make(chan struct{})
			prog := &fakeProgram{
				name: program.Codex,
				onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
					go func() {
						// Land the commit on main AFTER the runner prepared the worktree.
						pushRemoteFiles(t, bare, "main", "main", tc.onMain, "merge commit on main")
						if err := os.WriteFile(filepath.Join(spec.Dir, tc.localFile), []byte(tc.localBody), 0o600); err != nil {
							t.Errorf("write %s: %v", tc.localFile, err)
						}
						close(wrote)
						<-sess.stopCh
						close(sess.events)
					}()
					return sess, nil
				},
			}

			var polls atomic.Int32
			fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
				switch polls.Add(1) {
				case 1:
					_ = json.NewEncoder(w).Encode(PollResponse{
						Jobs: []Job{{
							ID: jobID, Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
							Issue:   JobIssue{ID: issueID, Key: "KUR-291", Title: "Canceled by merge"},
							Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
							Program: program.Codex,
							Repo: &JobRepo{
								Name: "acme/canceled", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch,
							},
						}},
					})
					return true
				case 2:
					select {
					case <-wrote:
					case <-r.Context().Done():
						return true
					}
					_ = json.NewEncoder(w).Encode(PollResponse{
						Stop: []StopItem{{Job: jobID, Reason: "The issue was resolved"}},
					})
					return true
				default:
					<-r.Context().Done()
					return true
				}
			}

			r, err := New(Options{
				Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: fs.token, Name: "r"},
				Programs:       map[string]program.Program{program.Codex: prog},
				StepFlushDelay: time.Millisecond,
				IdlePollPause:  time.Millisecond,
				Sleep:          func(context.Context, time.Duration) error { return nil },
				Jitter:         func(d time.Duration) time.Duration { return d },
			})
			if err != nil {
				t.Fatal(err)
			}
			steadyPolls(r)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- r.Run(ctx) }()

			end := <-fs.endCh
			fs.atEnd(cancel)()
			<-done

			if end.Outcome != OutcomeStopped {
				t.Fatalf("expected OutcomeStopped, got %+v", end)
			}
			if end.UnpushedCommits == nil || *end.UnpushedCommits != 1 {
				t.Fatalf("expected unpushed_commits=1, got %+v", end)
			}
			if !slices.Equal(end.UnpushedFiles, tc.wantFiles) || end.UnpushedFilesMore != 0 {
				t.Fatalf("expected unpushed_files=%v more=0, got %v more=%d", tc.wantFiles, end.UnpushedFiles, end.UnpushedFilesMore)
			}
			fs.mu.Lock()
			var readReqs, pushReqs int
			for _, g := range fs.gitReqs {
				if g.For == "read" {
					readReqs++
				} else if g.For == "push" {
					pushReqs++
				}
			}
			fs.mu.Unlock()
			if pushReqs != 0 || readReqs < 2 {
				t.Fatalf("expected 0 push reqs and >=2 read reqs (initial + refresh after cancel), got push=%d read=%d", pushReqs, readReqs)
			}
		})
	}
}

func TestRunnerReviewForeignBranchAndUnavailableCommit(t *testing.T) {
	t.Run("foreign_branch_checks_out_exact_commit", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_revext")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/revext")
		pushRemoteFiles(t, bare, "automations", "main", map[string]string{"feature.txt": "hello\n"}, "feat")
		h1Out, err := exec.Command("git", "--git-dir", bare, "rev-parse", "refs/heads/automations").Output()
		if err != nil {
			t.Fatal(err)
		}
		h1 := strings.TrimSpace(string(h1Out))
		// Advance automations past h1 so only exact commit checkout passes.
		pushRemoteFiles(t, bare, "automations", "automations", map[string]string{"later.txt": "v2\n"}, "later")

		var (
			gotHead     string
			gotDetached bool
			gotDiff     string
		)
		prog := &fakeProgram{
			name: program.Codex,
			onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
				out, err := exec.Command("git", "-C", spec.Dir, "rev-parse", "HEAD").Output()
				if err != nil {
					return nil, err
				}
				gotHead = strings.TrimSpace(string(out))
				gotDetached = exec.Command("git", "-C", spec.Dir, "symbolic-ref", "-q", "HEAD").Run() != nil
				diffOut, err := exec.Command("git", "-C", spec.Dir, "diff", "--name-only", "main...HEAD").Output()
				if err != nil {
					return nil, err
				}
				gotDiff = strings.TrimSpace(string(diffOut))

				sess := newFakeSession("s-revext")
				go func() {
					sess.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					<-sess.finishCh
					sess.res = program.Result{Outcome: program.Done}
					close(sess.events)
				}()
				return sess, nil
			},
		}

		var polls atomic.Int32
		fs.mu.Lock()
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			if polls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-revext", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Reason:  "review",
						Issue:   JobIssue{ID: "i-415", Key: "KUR-415", Title: "Review external branch"},
						Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsLocal, ReadOnly: true},
						Program: program.Codex,
						Repo: &JobRepo{
							Name: "acme/revext", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-415",
							ReviewBranch: "automations", ReviewPRNumber: 7, ReviewHeadSHA: h1,
						},
					}},
				})
				return true
			}
			<-r.Context().Done()
			return true
		}
		fs.mu.Unlock()

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_revext", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		fs.atEnd(cancel)()
		<-done

		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end)
		}
		if gotHead != h1 || !gotDetached || gotDiff != "feature.txt" {
			t.Fatalf("unexpected review checkout: head=%s (want %s) detached=%v diff=%q", gotHead, h1, gotDetached, gotDiff)
		}
		fs.mu.Lock()
		var pushReqs int
		for _, g := range fs.gitReqs {
			if g.For == "push" {
				pushReqs++
			}
		}
		fs.mu.Unlock()
		if pushReqs != 0 {
			t.Fatalf("review job must make 0 push token requests, got %d", pushReqs)
		}
	})

	t.Run("unavailable_commit_fails_without_starting", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_revmiss")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/revmiss")

		// Create a commit locally that is never pushed to the remote.
		wt := t.TempDir()
		mustGit(t, "", "clone", "--branch", "main", bare, wt)
		if err := os.WriteFile(filepath.Join(wt, "missing.txt"), []byte("nope\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(t, wt, "add", "missing.txt")
		mustGit(t, wt, "commit", "-m", "missing")
		missOut, err := exec.Command("git", "-C", wt, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		hMissing := strings.TrimSpace(string(missOut))

		var starts atomic.Int32
		prog := &fakeProgram{
			name: program.Codex,
			onStart: func(context.Context, program.Spec) (*fakeSession, error) {
				starts.Add(1)
				return newFakeSession("unexpected"), nil
			},
		}

		var polls atomic.Int32
		fs.mu.Lock()
		fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
			if polls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-revmiss", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Reason:  "review",
						Issue:   JobIssue{ID: "i-416", Key: "KUR-416", Title: "Review missing commit"},
						Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsLocal, ReadOnly: true},
						Program: program.Codex,
						Repo: &JobRepo{
							Name: "acme/revmiss", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-416",
							ReviewBranch: "missing-branch", ReviewPRNumber: 8, ReviewHeadSHA: hMissing,
						},
					}},
				})
				return true
			}
			<-r.Context().Done()
			return true
		}
		fs.mu.Unlock()

		dir := t.TempDir()
		r, err := New(Options{
			Dir: dir, Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_revmiss", Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		// Pre-create a stale review worktree to confirm no ReopenExisting fallback runs.
		if _, err := r.repo.Prepare(context.Background(), repo.PrepareRequest{
			RepoName: "acme/revmiss", CloneURL: cloneURL, DefaultBranch: "main",
			Branch: "kura/kur-416", IssueID: "i-416", IssueKey: "KUR-416",
			WorktreeKey: "KUR-416-i416-review", ReadOnly: true, ReadToken: fs.gitToken,
		}); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		fs.atEnd(cancel)()
		<-done

		if starts.Load() != 0 {
			t.Fatalf("expected review program not to start when commit cannot be fetched, started %d times", starts.Load())
		}
		if end.Outcome != OutcomeFailed {
			t.Fatalf("expected OutcomeFailed when review commit cannot be fetched, got %+v", end)
		}
		if !strings.Contains(end.Detail, "could not fetch review commit") || !strings.Contains(end.Detail, hMissing[:7]) {
			t.Fatalf("expected detail to name unavailable commit %s, got %q", hMissing[:7], end.Detail)
		}
		fs.mu.Lock()
		var pushReqs int
		for _, g := range fs.gitReqs {
			if g.For == "push" {
				pushReqs++
			}
		}
		fs.mu.Unlock()
		if pushReqs != 0 {
			t.Fatalf("failed review job must make 0 push token requests, got %d", pushReqs)
		}
	})
}

func TestReviewJobBuildCopyIsolatedAndRemoved(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_revbuild")
	cloneURL, _ := startLocalGitRemoteBare(t, fs.gitToken, "acme/revbuild")
	workerSock := shortRunnerSock(t)
	ln, err := net.Listen("unix", workerSock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		wkMu     sync.Mutex
		runKeys  []string
		isoFlags []bool
		remKeys  []string
	)
	doneWorker := make(chan struct{})
	go func() {
		defer close(doneWorker)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var first buildproto.WorkerMsg
				if err := buildproto.ReadFrame(conn, &first); err != nil {
					return
				}
				switch first.Type {
				case buildproto.MsgHealth:
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgHealth, Protocol: buildproto.ProtocolVersion, OK: true})
				case buildproto.MsgList:
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				case buildproto.MsgClean:
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				case buildproto.MsgRun:
					wkMu.Lock()
					runKeys = append(runKeys, first.WorkKey)
					isoFlags = append(isoFlags, first.IsolateCopy)
					wkMu.Unlock()
					for {
						var m buildproto.WorkerMsg
						if err := buildproto.ReadFrame(conn, &m); err != nil {
							return
						}
						if m.Type == buildproto.MsgRunStart {
							break
						}
					}
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgOutput, ID: first.ID, Data: []byte("ok\n")})
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, ID: first.ID, ExitCode: 0})
				case buildproto.MsgRemove:
					wkMu.Lock()
					remKeys = append(remKeys, first.WorkKey)
					wkMu.Unlock()
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				}
			}(c)
		}
	}()

	var rpcErr atomic.Value
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			sess := newFakeSession("s-revbuild")
			go func() {
				if spec.BuildMCP == nil {
					rpcErr.Store("expected spec.BuildMCP on review job when builder is ready")
				} else {
					env := spec.BuildMCP.Env
					if env["KURA_BUILD_DISABLE"] == "1" || env["KURA_BUILD_ARTIFACTS"] == "1" || env["KURA_BUILD_BROWSER"] == "1" {
						rpcErr.Store(fmt.Sprintf("unexpected review build env: %+v", env))
					} else {
						conn, err := net.Dial("unix", env["KURA_BUILD_JOB_SOCKET"])
						if err != nil {
							rpcErr.Store(err.Error())
						} else {
							_ = buildproto.WriteFrame(conn, buildproto.JobRPCRequest{
								Token:   env["KURA_BUILD_JOB_TOKEN"],
								Method:  "run_build",
								Command: "echo review-test",
							})
							var resp buildproto.JobRPCResponse
							if err := buildproto.ReadFrame(conn, &resp); err != nil {
								rpcErr.Store(err.Error())
							} else if !resp.OK || !strings.Contains(resp.OutputTail, "ok") {
								rpcErr.Store(fmt.Sprintf("unexpected run_build resp: %+v", resp))
							}
							_ = conn.Close()
						}
					}
				}
				sess.events <- program.Event{Kind: program.Text, Body: "reviewed", At: time.UnixMilli(1)}
				sess.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
				<-sess.finishCh
				sess.res = program.Result{Outcome: program.Done}
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-revbuild", Attempt: 1, Reason: "review", Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i-445", Key: "KUR-445", Title: "Rev build"},
					Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsLocal, ReadOnly: true, Build: true, Browser: true},
					Repo:    &JobRepo{Name: "acme/revbuild", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-445"},
					Program: program.Codex,
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	runnerDir, err := os.MkdirTemp("/tmp", "kr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runnerDir) })
	r, err := New(Options{
		Dir:            runnerDir,
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_revbuild", Name: "r", BuildSocket: workerSock},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	if !r.builds.checkHealth(context.Background()) {
		t.Fatal("expected fake build worker healthy before starting runner")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := <-fs.endCh
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	<-doneWorker
	if msg := rpcErr.Load(); msg != nil {
		t.Fatal(msg)
	}
	if end.Outcome != OutcomeDone {
		t.Fatalf("expected OutcomeDone, got %+v", end)
	}
	wkMu.Lock()
	defer wkMu.Unlock()
	if len(runKeys) != 1 || !strings.HasSuffix(runKeys[0], "-review") || !isoFlags[0] {
		t.Fatalf("expected one isolated -review build run, got keys=%v iso=%v", runKeys, isoFlags)
	}
	if !slices.Contains(remKeys, runKeys[0]) {
		t.Fatalf("expected review build copy %q removed at end, got removed=%v", runKeys[0], remKeys)
	}
	fs.mu.Lock()
	var pushReqs int
	for _, g := range fs.gitReqs {
		if g.For == "push" {
			pushReqs++
		}
	}
	fs.mu.Unlock()
	if pushReqs != 0 {
		t.Fatalf("review job must make 0 push token requests, got %d", pushReqs)
	}
}

package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

type brainUsageFakeSession struct {
	*fakeSession
	uMu    sync.Mutex
	usage  []program.Usage
	sendCh chan string
}

func (s *brainUsageFakeSession) Send(ctx context.Context, text string) (bool, error) {
	now, err := s.fakeSession.Send(ctx, text)
	if err == nil && s.sendCh != nil {
		select {
		case s.sendCh <- text:
		default:
		}
	}
	return now, err
}

func (s *brainUsageFakeSession) setUsage(u ...program.Usage) {
	s.uMu.Lock()
	s.usage = u
	s.uMu.Unlock()
}

func (s *brainUsageFakeSession) UsageSnapshot() []program.Usage {
	s.uMu.Lock()
	defer s.uMu.Unlock()
	out := make([]program.Usage, len(s.usage))
	copy(out, s.usage)
	return out
}

func (s *brainUsageFakeSession) Wait() program.Result {
	s.uMu.Lock()
	u := make([]program.Usage, len(s.usage))
	copy(u, s.usage)
	s.uMu.Unlock()
	res := s.fakeSession.Wait()
	res.Usage = u
	return res
}

func TestClosingTurnRunsOnceTracksUsageAndIgnoresFailure(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_bt")
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	var sent []string
	var sentMu sync.Mutex
	customProg := &funcProgram{
		name: program.Codex,
		start: func(_ context.Context, _ program.Spec) (program.Session, error) {
			fsess := newFakeSession("s-bt")
			fsess.events = make(chan program.Event)
			us := &brainUsageFakeSession{fakeSession: fsess, sendCh: make(chan string, 4)}
			go func() {
				// Wait until the runner has recorded startedAt and entered the event loop.
				fsess.events <- program.Event{Kind: "status", Title: "started", At: clock()}
				// Simulate a job that lasted longer than BrainTurnMinDuration.
				advance(4 * time.Minute)
				us.setUsage(program.Usage{Model: "m", Input: 1000, Output: 200})
				fsess.events <- program.Event{Kind: program.Turn, At: clock()}
				// Wait deterministically for the closing turn prompt via sendCh.
				select {
				case msg := <-us.sendCh:
					sentMu.Lock()
					sent = append(sent, msg)
					sentMu.Unlock()
				case <-fsess.finishCh:
					close(fsess.events)
					return
				}
				// Closing turn adds tokens and fails, yet job must still end done.
				us.setUsage(program.Usage{Model: "m", Input: 1150, CacheRead: 80, Output: 260})
				fsess.events <- program.Event{Kind: program.Turn, Failed: true, At: clock()}
				<-fsess.finishCh
				fsess.mu.Lock()
				fsess.res = program.Result{Outcome: program.Failed, Detail: "closing turn boom"}
				fsess.mu.Unlock()
				close(fsess.events)
			}()
			return us, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-bt", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i1", Key: "KUR-40", Title: "Brain turn"},
					Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Prompt:  "do work",
					Minutes: 30,
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_bt", Name: "r"},
		Programs:              map[string]program.Program{program.Codex: customProg},
		Now:                   clock,
		BrainTurnMinDuration:  3 * time.Minute,
		BrainTurnTimeout:      time.Minute,
		BrainTurnMinRemaining: time.Minute,
		IdlePollPause:         time.Millisecond,
		InitialBackoff:        time.Millisecond,
		MaxBackoff:            10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := waitBrainEnd(t, fs)
	cancel()
	<-done

	sentMu.Lock()
	gotSent := append([]string(nil), sent...)
	sentMu.Unlock()
	if len(gotSent) != 1 || !strings.Contains(gotSent[0], "What would have saved you time?") || !strings.Contains(gotSent[0], "KUR-40") {
		t.Fatalf("expected one closing turn prompt, got %+v", gotSent)
	}
	if end.Outcome != OutcomeDone {
		t.Fatalf("expected job to remain done despite closing turn failure, got %s (%s)", end.Outcome, end.Detail)
	}
	if end.BrainTurn == nil || !end.BrainTurn.Ran || end.BrainTurn.Input != 150 || end.BrainTurn.CacheRead != 80 || end.BrainTurn.Output != 60 {
		t.Fatalf("unexpected closing turn usage delta: %+v", end.BrainTurn)
	}
}

func TestClosingTurnSkippedWhenJobTooShort(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_short")
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	var sentCount atomic.Int32
	customProg := &funcProgram{
		name: program.Codex,
		start: func(_ context.Context, _ program.Spec) (program.Session, error) {
			fsess := newFakeSession("s-short")
			go func() {
				fsess.events <- program.Event{Kind: program.Turn, At: now}
				<-fsess.finishCh
				fsess.mu.Lock()
				sentCount.Store(int32(len(fsess.sent)))
				fsess.res = program.Result{Outcome: program.Done}
				fsess.mu.Unlock()
				close(fsess.events)
			}()
			return fsess, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-short", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i1", Key: "KUR-41", Title: "Short"},
					Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Prompt:  "quick",
					Minutes: 30,
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_short", Name: "r"},
		Programs:             map[string]program.Program{program.Codex: customProg},
		Now:                  func() time.Time { return now },
		BrainTurnMinDuration: 3 * time.Minute,
		IdlePollPause:        time.Millisecond,
		InitialBackoff:       time.Millisecond,
		MaxBackoff:           10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := waitBrainEnd(t, fs)
	cancel()
	<-done

	if sentCount.Load() != 0 || end.BrainTurn != nil {
		t.Fatalf("expected no closing turn for short job, got sent=%d brain_turn=%+v", sentCount.Load(), end.BrainTurn)
	}
}

func TestClosingTurnSkippedWhenStopped(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_stopped_bt")
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	var sentCount atomic.Int32
	readyToStop := make(chan struct{})
	customProg := &funcProgram{
		name: program.Codex,
		start: func(_ context.Context, _ program.Spec) (program.Session, error) {
			fsess := newFakeSession("s-stop-bt")
			go func() {
				nowMu.Lock()
				now = now.Add(4 * time.Minute)
				nowMu.Unlock()
				close(readyToStop)
				<-fsess.stopCh
				fsess.mu.Lock()
				sentCount.Store(int32(len(fsess.sent)))
				fsess.res = program.Result{Outcome: program.Stopped, Detail: "stopped"}
				fsess.mu.Unlock()
				close(fsess.events)
			}()
			return fsess, nil
		},
	}

	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		switch polls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-stop-bt", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i1", Key: "KUR-42", Title: "Stopped"},
					Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Prompt:  "work",
					Minutes: 30,
				}},
			})
			return true
		case 2:
			select {
			case <-readyToStop:
			case <-r.Context().Done():
				return true
			}
			_ = json.NewEncoder(w).Encode(PollResponse{
				Stop: []StopItem{{Job: "job-stop-bt", Reason: "stopped"}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_stopped_bt", Name: "r"},
		Programs:             map[string]program.Program{program.Codex: customProg},
		Now:                  clock,
		BrainTurnMinDuration: 3 * time.Minute,
		IdlePollPause:        time.Millisecond,
		InitialBackoff:       time.Millisecond,
		MaxBackoff:           10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	end := waitBrainEnd(t, fs)
	cancel()
	<-done

	if end.Outcome != OutcomeStopped || sentCount.Load() != 0 || end.BrainTurn != nil {
		t.Fatalf("expected stopped job with no closing turn, got outcome=%s sent=%d brain_turn=%+v", end.Outcome, sentCount.Load(), end.BrainTurn)
	}
}

func waitBrainEnd(t *testing.T, fs *fakeServer) EndRequest {
	t.Helper()
	select {
	case end := <-fs.endCh:
		return end
	case <-t.Context().Done():
		t.Fatal("job did not end before test context was canceled")
		return EndRequest{}
	}
}

type funcProgram struct {
	name  string
	start func(ctx context.Context, spec program.Spec) (program.Session, error)
}

func (p *funcProgram) Name() string { return p.name }
func (p *funcProgram) Check(context.Context) (program.Status, error) {
	return program.Status{Version: "1.0", SignedIn: true}, nil
}
func (p *funcProgram) Start(ctx context.Context, spec program.Spec) (program.Session, error) {
	return p.start(ctx, spec)
}

package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

type usageFakeSession struct {
	*fakeSession
	usage []program.Usage
}

func (s *usageFakeSession) UsageSnapshot() []program.Usage {
	return s.usage
}

type usageFakeProgram struct {
	name string
	sess *usageFakeSession
}

func (p *usageFakeProgram) Name() string { return p.name }

func (p *usageFakeProgram) Check(context.Context) (program.Status, error) {
	return program.Status{Version: "1.0", SignedIn: true}, nil
}

func (p *usageFakeProgram) Start(context.Context, program.Spec) (program.Session, error) {
	go func() {
		<-p.sess.finishCh
		close(p.sess.events)
	}()
	return p.sess, nil
}

func TestRunnerReportsUsageAndMetrics(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_tok")
	defer fs.srv.Close()

	sess := &usageFakeSession{
		fakeSession: &fakeSession{
			id:       "sess-u",
			events:   make(chan program.Event, 4),
			finishCh: make(chan struct{}),
			stopCh:   make(chan struct{}),
			res: program.Result{
				Outcome: program.Done,
				Usage:   []program.Usage{{Model: "m1", Input: 50, CacheWrite: 10, CacheRead: 999, Output: 20}},
			},
		},
		usage: []program.Usage{{Model: "m1", Input: 50, CacheWrite: 10, CacheRead: 999, Output: 20}},
	}
	prog := &usageFakeProgram{name: program.Codex, sess: sess}

	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	defer cancel()

	var gotPoll PollRequest
	handed := false
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, req PollRequest) bool {
		if !handed {
			handed = true
			gotPoll = req
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(PollResponse{
				MaxJobs: 2,
				Jobs: []Job{{
					ID: "job-usage", Attempt: 1, Reason: "assigned", Key: "kura_j",
					MCPURL: fs.srv.URL + "/mcp", Program: program.Codex, Minutes: 10,
					Issue:   JobIssue{ID: "i1", Key: "NOVA-1", Title: "T", URL: fs.srv.URL + "/i/i1"},
					Project: JobProject{Key: "NOVA", Rights: RightsLocal},
				}},
			})
			return true
		}
		return false
	}

	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_tok", Name: "Box"},
		Version:        "2.1.0",
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: 5 * time.Millisecond,
		IdlePollPause:  5 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)

	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	sess.events <- program.Event{Kind: program.Turn, More: true, At: time.Now()}
	select {
	case req := <-fs.stepCh:
		if len(req.Usage) != 1 || req.Usage[0].Input != 50 || req.Usage[0].CacheRead != 999 {
			t.Fatalf("unexpected usage in steps request: %+v", req.Usage)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for steps with usage")
	}
	sess.events <- program.Event{Kind: program.Turn, At: time.Now()}
	<-fs.endCh
	cancel()
	<-done

	if gotPoll.MemoryBytes <= 0 {
		t.Fatalf("expected positive memory_bytes in poll, got %d", gotPoll.MemoryBytes)
	}
}

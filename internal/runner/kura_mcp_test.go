package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

type errKuraStartProgram struct {
	err error
}

func (p *errKuraStartProgram) Name() string { return program.Codex }
func (p *errKuraStartProgram) Check(context.Context) (program.Status, error) {
	return program.Status{Version: "1.0", SignedIn: true}, nil
}
func (p *errKuraStartProgram) Start(context.Context, program.Spec) (program.Session, error) {
	return nil, p.err
}

func TestJobFailsWithoutPushWhenKuraMCPUnreachable(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_tok")
	var sent atomic.Bool
	fs.mu.Lock()
	fs.pollHook = func(w http.ResponseWriter, _ *http.Request, _ PollRequest) bool {
		if sent.CompareAndSwap(false, true) {
			_ = json.NewEncoder(w).Encode(PollResponse{
				MaxJobs: 1,
				Jobs: []Job{{
					ID:      "job-kura-mcp",
					Attempt: 1,
					Reason:  "assigned",
					Key:     "kura_key_1",
					MCPURL:  fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i1", Key: "KUR-1", Title: "Title only"},
					Project: JobProject{ID: "p1", Key: "KUR", Rights: "pull_request", Internet: InternetOff},
					Agent:   JobAgent{ID: "a1", Name: "Bot"},
					Program: program.Codex,
					Prompt:  "do work",
					Minutes: 5,
				}},
			})
			return true
		}
		return false
	}
	fs.mu.Unlock()

	r, err := New(Options{
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_tok"},
		Dir:            t.TempDir(),
		Programs:       map[string]program.Program{program.Codex: &errKuraStartProgram{err: program.ErrKuraMCPUnreachable}},
		InitialBackoff: 5 * time.Millisecond,
		MaxBackoff:     10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	steadyPolls(r)

	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.Run(ctx)
	}()

	end := <-fs.endCh
	cancel()
	<-done

	if end.Outcome != OutcomeFailed || end.Detail != program.KuraMCPUnreachableDetail {
		t.Fatalf("unexpected end: outcome=%q detail=%q", end.Outcome, end.Detail)
	}
	select {
	case pr := <-fs.prCh:
		t.Fatalf("must not open pull request when Kura MCP is unreachable: %+v", pr)
	default:
	}
}

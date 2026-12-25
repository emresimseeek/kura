package runner

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

func newTestRunningJob(t *testing.T, secret string) (*runningJob, *fakeServer) {
	t.Helper()
	fs := newFakeServer(t, "kura_runner_pr_tok")
	dir := t.TempDir()
	client, err := NewClient(fs.srv.URL, "kura_runner_pr_tok", "dev")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	now := func() time.Time { return time.UnixMilli(1000) }
	r := &Runner{
		cfg:      Config{ServerURL: fs.srv.URL, Token: "kura_runner_pr_tok"},
		opts:     Options{Dir: dir, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, TextFlushDelay: time.Hour, Now: now},
		client:   client,
		stateDir: filepath.Join(dir, "state"),
		jobsDir:  filepath.Join(dir, "jobs"),
		log:      slog.Default(),
	}
	spool, _, err := newStepSpool(filepath.Join(dir, "job.spool"), defaultSpoolBytes, defaultSpoolSteps)
	if err != nil {
		t.Fatalf("newStepSpool: %v", err)
	}
	red := newRedactor(secret)
	rj := &runningJob{
		runner: r,
		job: Job{
			ID:      "job-pr-1",
			Attempt: 1,
			Issue:   JobIssue{ID: "iss-1", Key: "KUR-152", Title: "Fix run view — Generated with Tool"},
			Repo:    &JobRepo{Name: "acme/app", Branch: "kura/KUR-152"},
		},
		spool:    spool,
		redactor: red,
		textBuf:  newTextJoiner(red, time.Hour, now),
		ctx:      context.Background(),
		syncWake: make(chan struct{}, 1),
	}
	return rj, fs
}

func TestOpenPRUsesMessageAfterLastToolAndCleans(t *testing.T) {
	secret := "kura_secret_pr_value_999"
	rj, fs := newTestRunningJob(t, secret)

	// Commentary before and between tool calls must not appear in the PR body.
	rj.handleEvent(program.Event{Kind: program.Text, Body: "Let me inspect the files first.", At: time.UnixMilli(1)})
	rj.handleEvent(program.Event{Kind: program.Tool, Title: "mcp__kura__get_task", Body: `{"task_id":"KUR-152","token":"` + secret + `"}`, At: time.UnixMilli(2)})
	rj.handleEvent(program.Event{Kind: program.ToolResult, Title: "mcp__kura__get_task", Body: "ok", At: time.UnixMilli(3), Took: 50 * time.Millisecond})
	rj.handleEvent(program.Event{Kind: program.Text, Body: "Found the issue, updating now.", At: time.UnixMilli(4)})
	rj.handleEvent(program.Event{Kind: program.Tool, Title: "Edit: a.go", Body: `{"path":"a.go"}`, At: time.UnixMilli(5)})
	rj.handleEvent(program.Event{Kind: program.ToolResult, Title: "Edit: a.go", Body: "boom", At: time.UnixMilli(6), Took: 20 * time.Millisecond, Failed: true})
	rj.handleEvent(program.Event{Kind: program.Text, Body: "Fixed the run view.\n\n## Details\n- Paired tool results\n\nCommit: KUR-152 fix run view\nCo-authored-by: Bot <b@e>", At: time.UnixMilli(7)})
	// Closing turn text must not replace the work-turn PR body.
	rj.setClosingTurn(true)
	rj.handleEvent(program.Event{Kind: program.Text, Body: "Handover note written.", At: time.UnixMilli(8)})

	if err := rj.openPR("deadbeef"); err != nil {
		t.Fatalf("openPR: %v", err)
	}
	fs.mu.Lock()
	prs := append([]PullRequestRequest(nil), fs.prs...)
	fs.mu.Unlock()
	if len(prs) != 1 {
		t.Fatalf("expected 1 PR request, got %d", len(prs))
	}
	wantBody := "Fixed the run view.\n\n## Details\n- Paired tool results"
	if prs[0].Body != wantBody {
		t.Fatalf("PR body mismatch:\ngot:\n%q\nwant:\n%q", prs[0].Body, wantBody)
	}
	if prs[0].Title != "KUR-152 Fix run view" {
		t.Fatalf("PR title mismatch: %q", prs[0].Title)
	}

	batch, _, err := rj.spool.NextBatch(1)
	if err != nil {
		t.Fatalf("NextBatch: %v", err)
	}
	var sawRedactedTool, sawFailedTool bool
	for _, st := range batch.Steps {
		if strings.Contains(st.Body, secret) {
			t.Fatalf("secret leaked into step %+v", st)
		}
		if st.Kind == StepTool && st.Title == "mcp__kura__get_task" && strings.Contains(st.Body, "[redacted]") {
			sawRedactedTool = true
		}
		if st.Kind == StepError && st.Title == "Edit: a.go" && st.Ms == 20 {
			sawFailedTool = true
		}
	}
	if !sawRedactedTool {
		t.Fatalf("expected redacted MCP tool step in spool: %+v", batch.Steps)
	}
	if !sawFailedTool {
		t.Fatalf("expected failed ToolResult recorded as StepError in spool: %+v", batch.Steps)
	}
}

func TestOpenPRFallsBackToMessageBeforeLastTool(t *testing.T) {
	t.Run("no text after last tool", func(t *testing.T) {
		rj, fs := newTestRunningJob(t, "")
		rj.handleEvent(program.Event{Kind: program.Text, Body: "Updated handler.\n\nCommit: KUR-152 update", At: time.UnixMilli(1)})
		rj.handleEvent(program.Event{Kind: program.Tool, Title: "mcp__kura__create_task_comment", Body: `{"task_id":"KUR-152"}`, At: time.UnixMilli(2)})
		if err := rj.openPR("abc1234"); err != nil {
			t.Fatalf("openPR: %v", err)
		}
		fs.mu.Lock()
		got := fs.prs[0].Body
		fs.mu.Unlock()
		if got != "Updated handler." {
			t.Fatalf("got %q, want %q", got, "Updated handler.")
		}
	})

	t.Run("only commit line after last tool", func(t *testing.T) {
		rj, fs := newTestRunningJob(t, "")
		rj.handleEvent(program.Event{Kind: program.Text, Body: "Summary before tool.", At: time.UnixMilli(1)})
		rj.handleEvent(program.Event{Kind: program.Tool, Title: "Edit: b.go", Body: `{"path":"b.go"}`, At: time.UnixMilli(2)})
		rj.handleEvent(program.Event{Kind: program.Text, Body: "Commit: KUR-152 done\nCo-authored-by: Bot <b@e>", At: time.UnixMilli(3)})
		if err := rj.openPR("abc1234"); err != nil {
			t.Fatalf("openPR: %v", err)
		}
		fs.mu.Lock()
		got := fs.prs[0].Body
		fs.mu.Unlock()
		if got != "Summary before tool." {
			t.Fatalf("got %q, want %q", got, "Summary before tool.")
		}
	})
}

// TestInputIsHeldWhileHandedOver covers the moment in which an input has left the inbox and the
// program has not taken it yet.
func TestInputIsHeldWhileHandedOver(t *testing.T) {
	rj, _ := newTestRunningJob(t, "kura_secret_held_value")
	item := InputItem{ID: "in-1", Kind: "message", Text: "hello"}
	sess := newFakeSession("s-held")
	sends := 0
	hooked := &beforeSendSession{Session: sess, before: func() {
		sends++
		if held := rj.heldInputs(); !slices.Equal(held, []string{"in-1"}) {
			t.Errorf("held while it is sent: %v", held)
		}
		if rj.enqueueInputs([]InputItem{item}) {
			t.Error("the same input was taken a second time")
		}
	}}

	sess.sendErr = errors.New("broken pipe")
	rj.enqueueInputs([]InputItem{item})
	rj.deliverPendingInputs(hooked)
	if held := rj.heldInputs(); len(held) != 0 {
		t.Errorf("held after it could not be sent: %v", held)
	}

	// The server gives it again.
	sess.sendErr, sess.sendNow = nil, false
	if !rj.enqueueInputs([]InputItem{item}) {
		t.Fatal("the input was not taken again")
	}
	rj.deliverPendingInputs(hooked)
	if held := rj.heldInputs(); sends != 2 || !slices.Equal(held, []string{"in-1"}) {
		t.Errorf("after %d sends held: %v", sends, held)
	}
}

type beforeSendSession struct {
	program.Session
	before func()
}

func (s *beforeSendSession) Send(ctx context.Context, text string) (bool, error) {
	s.before()
	return s.Session.Send(ctx, text)
}

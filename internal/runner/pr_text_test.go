package runner

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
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
			Issue:   JobIssue{ID: "iss-1", Key: "KUR-152", Title: "Fix run view — Generated with Tool", Description: "Pairs tool calls with results in the run timeline."},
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

func TestOpenPRUsesExplicitBlockAndRewritesPaths(t *testing.T) {
	secret := "kura_secret_pr_value_999"
	rj, fs := newTestRunningJob(t, secret)
	rj.workDir = "/data/runner/work/KUR-152-abcdef123456"

	// Commentary, team notes, build numbers, and closing turns must not enter the PR body.
	rj.handleEvent(program.Event{Kind: program.Text, Body: "Let me inspect the files first.", At: time.UnixMilli(1)})
	rj.handleEvent(program.Event{Kind: program.Tool, Title: "mcp__kura__get_task", Body: `{"task_id":"KUR-152","token":"` + secret + `"}`, At: time.UnixMilli(2)})
	rj.handleEvent(program.Event{Kind: program.ToolResult, Title: "mcp__kura__get_task", Body: "ok", At: time.UnixMilli(3), Took: 50 * time.Millisecond})
	rj.handleEvent(program.Event{Kind: program.Text, Body: "Found the issue, updating now.", At: time.UnixMilli(4)})
	rj.handleEvent(program.Event{Kind: program.Tool, Title: "Edit: a.go", Body: `{"path":"a.go"}`, At: time.UnixMilli(5)})
	rj.handleEvent(program.Event{Kind: program.ToolResult, Title: "Edit: a.go", Body: "boom", At: time.UnixMilli(6), Took: 20 * time.Millisecond, Failed: true})
	rj.handleEvent(program.Event{Kind: program.Text, Body: "PR-Title: fix(runner): pair tool results in run view\nPR-Body:\nFixed the run view in [a.go](file:///data/runner/work/KUR-152-abcdef123456/internal/a.go#L10).\n\n## Details\n- Paired tool results\nEnd-PR\n\nTeam note: build b-42 passed, left uncommitted on branch.\n\nCommit: fix(runner): pair tool results\nCo-authored-by: Bot <b@e>", At: time.UnixMilli(7)})
	// Closing turn text must not replace the explicit PR body.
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
	wantBody := "Fixed the run view in internal/a.go:10.\n\n## Details\n- Paired tool results"
	if prs[0].Body != wantBody {
		t.Fatalf("PR body mismatch:\ngot:\n%q\nwant:\n%q", prs[0].Body, wantBody)
	}
	if prs[0].Title != "fix(runner): pair tool results in run view" {
		t.Fatalf("PR title mismatch: %q", prs[0].Title)
	}
	if prs[0].Explicit == nil || !*prs[0].Explicit {
		t.Fatalf("expected Explicit=true, got %v", prs[0].Explicit)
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

func TestOpenPRFallsBackToIssueNeverLastMessage(t *testing.T) {
	t.Run("prose without PR-Body uses issue title and description", func(t *testing.T) {
		rj, fs := newTestRunningJob(t, "")
		rj.handleEvent(program.Event{Kind: program.Text, Body: "Waiting for Bob; build b-12 passed.\n\nCommit: fix: update handler", At: time.UnixMilli(1)})
		rj.handleEvent(program.Event{Kind: program.Tool, Title: "mcp__kura__create_task_comment", Body: `{"task_id":"KUR-152"}`, At: time.UnixMilli(2)})
		rj.handleEvent(program.Event{Kind: program.Text, Body: "Posted update on KUR-152.", At: time.UnixMilli(3)})
		if err := rj.openPR("abc1234"); err != nil {
			t.Fatalf("openPR: %v", err)
		}
		fs.mu.Lock()
		pr := fs.prs[0]
		fs.mu.Unlock()
		want := "Fix run view\n\nPairs tool calls with results in the run timeline."
		if pr.Body != want {
			t.Fatalf("got %q, want %q", pr.Body, want)
		}
		if pr.Title != "Fix run view" {
			t.Fatalf("expected title without forced key prefix, got %q", pr.Title)
		}
		if pr.Explicit == nil || *pr.Explicit {
			t.Fatalf("expected Explicit=false on fallback, got %v", pr.Explicit)
		}
	})

	t.Run("explicit block before tool call survives trailing message", func(t *testing.T) {
		rj, fs := newTestRunningJob(t, "")
		rj.handleEvent(program.Event{Kind: program.Text, Body: "PR-Title: fix(run): keep PR body\nPR-Body:\nSummary written before comment tool.\nEnd-PR\nCommit: fix(run): keep PR body", At: time.UnixMilli(1)})
		rj.handleEvent(program.Event{Kind: program.Tool, Title: "mcp__kura__create_task_comment", Body: `{"task_id":"KUR-152"}`, At: time.UnixMilli(2)})
		rj.handleEvent(program.Event{Kind: program.Text, Body: "Team update posted.", At: time.UnixMilli(3)})
		if err := rj.openPR("abc1234"); err != nil {
			t.Fatalf("openPR: %v", err)
		}
		fs.mu.Lock()
		pr := fs.prs[0]
		fs.mu.Unlock()
		if pr.Body != "Summary written before comment tool." {
			t.Fatalf("got %q", pr.Body)
		}
		if pr.Title != "fix(run): keep PR body" {
			t.Fatalf("got title %q", pr.Title)
		}
	})

	t.Run("LastAgentText never becomes PR body", func(t *testing.T) {
		rj, fs := newTestRunningJob(t, "")
		rj.state.LastAgentText = "Secret team question to another agent."
		rj.handleEvent(program.Event{Kind: program.Text, Body: "Commit: fix(run): done\nCo-authored-by: Bot <b@e>", At: time.UnixMilli(1)})
		if err := rj.openPR("abc1234"); err != nil {
			t.Fatalf("openPR: %v", err)
		}
		fs.mu.Lock()
		got := fs.prs[0].Body
		fs.mu.Unlock()
		if strings.Contains(got, "Secret team question") {
			t.Fatalf("LastAgentText leaked into PR body: %q", got)
		}
		if strings.Contains(got, "KUR-152") {
			t.Fatalf("the key of the issue is in the text: %q", got)
		}
	})
}

func TestOpenPRDefersWhenQuestionOpen(t *testing.T) {
	rj, fs := newTestRunningJob(t, "")
	var openQ atomic.Bool
	openQ.Store(true)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/open-question") {
			_ = json.NewEncoder(w).Encode(map[string]bool{"open": openQ.Load()})
			return
		}
		fs.srv.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	client, err := NewClient(proxy.URL, "kura_runner_pr_tok", "dev")
	if err != nil {
		t.Fatal(err)
	}
	rj.runner.client = client

	rj.handleEvent(program.Event{Kind: program.Text, Body: "PR-Body:\nHalf-finished work.\nEnd-PR\n", At: time.UnixMilli(1)})
	if err := rj.openPR("abc1234"); err != nil {
		t.Fatalf("openPR while waiting: %v", err)
	}
	fs.mu.Lock()
	n1 := len(fs.prs)
	fs.mu.Unlock()
	if n1 != 0 {
		t.Fatalf("expected PR deferred while question open, got %d requests", n1)
	}

	openQ.Store(false)
	if err := rj.openPR("abc1234"); err != nil {
		t.Fatalf("openPR after answer: %v", err)
	}
	fs.mu.Lock()
	n2 := len(fs.prs)
	body := fs.prs[0].Body
	fs.mu.Unlock()
	if n2 != 1 || body != "Half-finished work." {
		t.Fatalf("expected PR opened after answer, got count=%d body=%q", n2, body)
	}
}

type notifyProgram struct {
	name    string
	status  program.Status
	onStart func(context.Context, program.Spec) (program.Session, error)
}

func (p *notifyProgram) Name() string                                  { return p.name }
func (p *notifyProgram) Check(context.Context) (program.Status, error) { return p.status, nil }
func (p *notifyProgram) Start(ctx context.Context, spec program.Spec) (program.Session, error) {
	return p.onStart(ctx, spec)
}

type notifySendSession struct {
	*fakeSession
	sentCh chan string
}

func (s *notifySendSession) Send(ctx context.Context, text string) (bool, error) {
	now, err := s.fakeSession.Send(ctx, text)
	if err == nil {
		select {
		case s.sentCh <- text:
		default:
		}
	}
	return now, err
}

func TestLongCommitSubjectAsksOnceWithoutCutting(t *testing.T) {
	runCase := func(t *testing.T, retryBody, wantSubject string) {
		t.Helper()
		const runnerTok = "kura_runner_long_tok"
		const gitTok = "git_tok_long_1"
		fs := newFakeServer(t, runnerTok)
		fs.gitToken = gitTok
		remoteURL := startLocalGitRemote(t, gitTok, "acme/app")

		dir := t.TempDir()
		r, err := New(Options{
			Dir:                  dir,
			Config:               Config{ServerURL: fs.srv.URL, Token: runnerTok, Name: "r-long"},
			Version:              "dev",
			InitialBackoff:       time.Millisecond,
			MaxBackoff:           time.Millisecond,
			TextFlushDelay:       time.Hour,
			BrainTurnMinDuration: time.Hour,
			Now:                  func() time.Time { return time.UnixMilli(1000) },
			Sleep:                func(context.Context, time.Duration) error { return nil },
			Jitter:               func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}

		longSubj := "fix(runner): keep a paired runner alive when a proxy answers 401 or 403 for hours and hours"
		var sentPrompts []string
		prog := &notifyProgram{
			name:   program.Codex,
			status: program.Status{Version: "1.0", SignedIn: true},
			onStart: func(_ context.Context, spec program.Spec) (program.Session, error) {
				sentCh := make(chan string, 4)
				s := &notifySendSession{fakeSession: newFakeSession("sess-long"), sentCh: sentCh}
				go func() {
					if err := os.WriteFile(filepath.Join(spec.Dir, "fix.go"), []byte("package fix\n"), 0o600); err != nil {
						close(s.events)
						return
					}
					s.events <- program.Event{Kind: program.Text, Body: "PR-Title: fix(runner): keep runner alive\nPR-Body:\nRetries on proxy 401/403.\nEnd-PR\nCommit: " + longSubj, At: time.UnixMilli(100)}
					s.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(101)}
					select {
					case prompt := <-sentCh:
						sentPrompts = append(sentPrompts, prompt)
					case <-time.After(5 * time.Second):
						close(s.events)
						return
					}
					s.events <- program.Event{Kind: program.Text, Body: "Commit: " + retryBody, At: time.UnixMilli(200)}
					s.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(201)}
					s.res = program.Result{Outcome: program.Done}
					close(s.events)
				}()
				return s, nil
			},
		}

		job := Job{
			ID:      "job-long-1",
			Attempt: 1,
			Key:     "kura_job_long",
			MCPURL:  fs.srv.URL + "/mcp",
			Issue:   JobIssue{ID: "iss-long", Key: "KUR-192", Title: "Long subject"},
			Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsPullRequest, Internet: InternetOff},
			Agent:   JobAgent{ID: "ag-1", Name: "Bot", GitName: "Bot", GitEmail: "bot@example.test"},
			Program: program.Codex,
			Prompt:  "Fix it",
			Minutes: 10,
			Repo:    &JobRepo{Name: "acme/app", CloneURL: remoteURL, DefaultBranch: "main", Branch: "kura/kur-192"},
		}
		rj, err := newRunningJob(r, job, prog)
		if err != nil {
			t.Fatal(err)
		}
		endReq, _ := rj.execute(filepath.Join(dir, "jobs", job.ID))
		if endReq.Outcome != OutcomeDone {
			t.Fatalf("expected done, got %+v", endReq)
		}
		if len(sentPrompts) != 1 || !strings.Contains(sentPrompts[0], "limit 72") {
			t.Fatalf("expected exactly one shorter-subject prompt, got %+v", sentPrompts)
		}
		barePath := filepath.Join(dir, "repos", "acme", "app.git")
		out, err := exec.Command("git", "-C", barePath, "log", "-1", "--format=%s", "refs/heads/kura/kur-192").Output()
		if err != nil {
			t.Fatalf("git log: %v", err)
		}
		gotMsg := strings.TrimSpace(string(out))
		if gotMsg != wantSubject {
			t.Fatalf("commit subject mismatch:\ngot:  %q\nwant: %q", gotMsg, wantSubject)
		}
		fs.mu.Lock()
		prs := append([]PullRequestRequest(nil), fs.prs...)
		fs.mu.Unlock()
		if len(prs) != 1 || prs[0].Title != "fix(runner): keep runner alive" || prs[0].Body != "Retries on proxy 401/403." {
			t.Fatalf("expected saved explicit PR preserved across retry, got %+v", prs)
		}
	}

	t.Run("retry returns shorter subject", func(t *testing.T) {
		runCase(t, "fix(runner): retry proxy 401/403 responses", "fix(runner): retry proxy 401/403 responses")
	})
	t.Run("retry still too long is not cut mid-sentence", func(t *testing.T) {
		stillLong := "fix(runner): keep a paired runner alive when a proxy answers 401 or 403 without losing steps"
		runCase(t, stillLong, stillLong)
	})
}

func TestOpenPRUpdatesWhenExplicitTextChanges(t *testing.T) {
	rj, fs := newTestRunningJob(t, "")
	rj.handleEvent(program.Event{Kind: program.Text, Body: "PR-Title: feat: first\nPR-Body:\nFirst body.\nEnd-PR", At: time.UnixMilli(1)})
	if err := rj.openPR("abc1234"); err != nil {
		t.Fatalf("first openPR: %v", err)
	}
	if rj.hasUnsentExplicitPR() {
		t.Fatal("expected no unsent explicit PR immediately after openPR")
	}
	rj.handleEvent(program.Event{Kind: program.Text, Body: "PR-Title: feat: second\nPR-Body:\nSecond body.\nEnd-PR", At: time.UnixMilli(2)})
	if !rj.hasUnsentExplicitPR() {
		t.Fatal("expected unsent explicit PR after PR-Body changed")
	}
	if err := rj.openPR("abc1234"); err != nil {
		t.Fatalf("second openPR: %v", err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if len(fs.prs) != 2 || fs.prs[1].Title != "feat: second" || fs.prs[1].Body != "Second body." {
		t.Fatalf("unexpected PR requests: %+v", fs.prs)
	}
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

func TestWorkflowPushMessage(t *testing.T) {
	msg := workflowPushMessage(&repo.PushRejectedError{
		Reason:        "remote: refused",
		WorkflowFiles: []string{".github/workflows/ci.yml"},
	})
	for _, want := range []string{".github/workflows/ci.yml", `"Workflows"`, "person decides", "kept on the runner"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in %q", want, msg)
		}
	}
	if len([]rune(msg)) > 300 {
		t.Fatalf("message exceeded 300 runes: %d (%q)", len([]rune(msg)), msg)
	}
}

func TestOpenPRSkipsZeroResponseAndFastForwardUpdatesBase(t *testing.T) {
	t.Run("zero PR response leaves state untouched", func(t *testing.T) {
		rj, fs := newTestRunningJob(t, "kura_secret_zero_pr")
		base := fs.srv.Config.Handler
		fs.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/pull-request") {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(PullRequestResponse{})
				return
			}
			base.ServeHTTP(w, r)
		})
		rj.handleEvent(program.Event{
			Kind: program.Text,
			Body: "PR-Title: feat: empty\nPR-Body:\nNo commits here.\nEnd-PR",
			At:   time.UnixMilli(1),
		})
		rj.state.CreatedCommits = []string{"deadbeef"}
		if err := rj.openPR("deadbeef"); err != nil {
			t.Fatalf("openPR: %v", err)
		}
		if rj.state.PRNumber != 0 || rj.state.PRURL != "" || rj.state.LastSentPRTitle != "" || rj.state.LastSentPRBody != "" {
			t.Fatalf("unexpected PR state after zero response: %+v", rj.state)
		}
		if !slices.Equal(rj.state.CreatedCommits, []string{"deadbeef"}) {
			t.Fatalf("expected CreatedCommits preserved, got %v", rj.state.CreatedCommits)
		}
	})

	t.Run("fast-forward without own commits advances BaseOID", func(t *testing.T) {
		dir := t.TempDir()
		fs := newFakeServer(t, "kura_runner_ff_base")
		cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/ffbase")
		gitCmd := func(work string, args ...string) string {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = work
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
			return strings.TrimSpace(string(out))
		}
		authURL := strings.Replace(cloneURL, "http://", "http://x-access-token:"+fs.gitToken+"@", 1)
		seed := t.TempDir()
		gitCmd("", "clone", "--branch", "main", authURL, seed)
		gitCmd(seed, "config", "user.name", "Author")
		gitCmd(seed, "config", "user.email", "author@example.test")
		if err := os.WriteFile(filepath.Join(seed, "base.txt"), []byte("v1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitCmd(seed, "add", "base.txt")
		gitCmd(seed, "commit", "-m", "v1")
		gitCmd(seed, "push", "origin", "HEAD:refs/heads/kura/kur-1")
		lower1 := gitCmd(seed, "rev-parse", "HEAD")

		r, err := New(Options{
			Dir:            dir,
			Config:         Config{ServerURL: fs.srv.URL, Token: fs.token, Name: "r"},
			Programs:       map[string]program.Program{program.Codex: &fakeProgram{name: program.Codex}},
			InitialBackoff: time.Millisecond,
			MaxBackoff:     time.Millisecond,
			TextFlushDelay: time.Hour,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		job := Job{
			ID:      "job-ff-base",
			Attempt: 1,
			Key:     "k",
			Issue:   JobIssue{ID: "i2", Key: "KUR-2", Title: "Blocked"},
			Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
			Program: program.Codex,
			Repo: &JobRepo{
				Name: "acme/ffbase", CloneURL: cloneURL, DefaultBranch: "main",
				BaseBranch: "kura/kur-1", Branch: "kura/kur-2",
			},
		}
		rj, err := newRunningJob(r, job, &fakeProgram{name: program.Codex})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			rj.deadlineTimer.Stop()
			rj.cancel()
		})
		if _, err := rj.prepareRepo(); err != nil {
			t.Fatalf("first prepareRepo: %v", err)
		}
		if rj.state.BaseOID != lower1 {
			t.Fatalf("expected initial BaseOID %s, got %s", lower1, rj.state.BaseOID)
		}

		// Advance the blocker branch while reusing the same job/worktree with no own commits.
		if err := os.WriteFile(filepath.Join(seed, "base.txt"), []byte("v2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitCmd(seed, "add", "base.txt")
		gitCmd(seed, "commit", "-m", "v2")
		gitCmd(seed, "push", "origin", "HEAD:refs/heads/kura/kur-1")
		lower2 := gitCmd(seed, "rev-parse", "HEAD")

		if _, err := rj.prepareRepo(); err != nil {
			t.Fatalf("second prepareRepo: %v", err)
		}
		if rj.state.BaseOID != lower2 {
			t.Fatalf("expected BaseOID to advance to %s on fast-forward, got %s", lower2, rj.state.BaseOID)
		}
		if err := rj.pushAndPR(true); err != nil {
			t.Fatalf("pushAndPR: %v", err)
		}
		fs.mu.Lock()
		prCount := len(fs.prs)
		fs.mu.Unlock()
		if prCount != 0 {
			t.Fatalf("expected no PR request after fast-forward with no own commits, got %d", prCount)
		}
		if ls := gitCmd(seed, "ls-remote", "--heads", "origin", "kura/kur-2"); ls != "" {
			t.Fatalf("expected kura/kur-2 not pushed, got %q", ls)
		}
		if !rj.doneWithoutCodeChanges() {
			t.Fatal("expected doneWithoutCodeChanges() == true")
		}
	})

	t.Run("stacked job without changes after blocker squash merge skips push and PR", func(t *testing.T) {
		dir := t.TempDir()
		fs := newFakeServer(t, "kura_runner_squash_base")
		cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/squashbase")
		gitCmd := func(work string, args ...string) string {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = work
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
			return strings.TrimSpace(string(out))
		}
		authURL := strings.Replace(cloneURL, "http://", "http://x-access-token:"+fs.gitToken+"@", 1)
		seed := t.TempDir()
		gitCmd("", "clone", "--branch", "main", authURL, seed)
		gitCmd(seed, "config", "user.name", "Author")
		gitCmd(seed, "config", "user.email", "author@example.test")
		gitCmd(seed, "checkout", "-b", "kura/kur-1")
		if err := os.WriteFile(filepath.Join(seed, "lower.txt"), []byte("v1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitCmd(seed, "add", "lower.txt")
		gitCmd(seed, "commit", "-m", "lower v1")
		gitCmd(seed, "push", "origin", "HEAD:refs/heads/kura/kur-1")

		r, err := New(Options{
			Dir:            dir,
			Config:         Config{ServerURL: fs.srv.URL, Token: fs.token, Name: "r"},
			Programs:       map[string]program.Program{program.Codex: &fakeProgram{name: program.Codex}},
			InitialBackoff: time.Millisecond,
			MaxBackoff:     time.Millisecond,
			TextFlushDelay: time.Hour,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		newJob := func(id, baseBranch string) *runningJob {
			t.Helper()
			rj, err := newRunningJob(r, Job{
				ID:      id,
				Attempt: 1,
				Key:     "k",
				Issue:   JobIssue{ID: "i2", Key: "KUR-2", Title: "Blocked"},
				Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
				Program: program.Codex,
				Repo: &JobRepo{
					Name: "acme/squashbase", CloneURL: cloneURL, DefaultBranch: "main",
					BaseBranch: baseBranch, Branch: "kura/kur-2",
				},
			}, &fakeProgram{name: program.Codex})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				rj.deadlineTimer.Stop()
				rj.cancel()
			})
			return rj
		}

		// First job starts on blocker v1, then advances to blocker v2 with no own commits.
		rj1 := newJob("job-sq-1", "kura/kur-1")
		if _, err := rj1.prepareRepo(); err != nil {
			t.Fatalf("job1 prepareRepo: %v", err)
		}
		if err := os.WriteFile(filepath.Join(seed, "lower.txt"), []byte("v2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitCmd(seed, "add", "lower.txt")
		gitCmd(seed, "commit", "-m", "lower v2")
		gitCmd(seed, "push", "origin", "HEAD:refs/heads/kura/kur-1")
		lower2 := gitCmd(seed, "rev-parse", "HEAD")

		if _, err := rj1.prepareRepo(); err != nil {
			t.Fatalf("job1 fast-forward prepareRepo: %v", err)
		}
		if rj1.state.BaseOID != lower2 {
			t.Fatalf("job1 BaseOID = %s, want %s", rj1.state.BaseOID, lower2)
		}
		if err := rj1.pushAndPR(true); err != nil {
			t.Fatalf("job1 pushAndPR: %v", err)
		}

		// Squash-merge the blocker into main (so lower2 is NOT an ancestor of mainSquash) and delete it.
		gitCmd(seed, "checkout", "main")
		gitCmd(seed, "merge", "--squash", lower2)
		gitCmd(seed, "commit", "-m", "lower (#1)")
		gitCmd(seed, "push", "origin", "HEAD:refs/heads/main")
		gitCmd(seed, "push", "origin", "--delete", "kura/kur-1")
		mainSquash := gitCmd(seed, "rev-parse", "HEAD")

		// A dirty copy still at its recorded base keeps local edits instead of resetting.
		wtPath := ""
		if wtPath, err = r.repo.WorktreePath(rj1.worktreeKey()); err != nil {
			t.Fatal(err)
		}
		dirtyFile := filepath.Join(wtPath, "draft.txt")
		if err := os.WriteFile(dirtyFile, []byte("keep me\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rjDirty := newJob("job-sq-dirty", "")
		if _, err := rjDirty.prepareRepo(); err != nil {
			t.Fatalf("dirty prepareRepo: %v", err)
		}
		if data, err := os.ReadFile(dirtyFile); err != nil || string(data) != "keep me\n" {
			t.Fatalf("dirty file lost: data=%q err=%v", data, err)
		}
		if err := os.Remove(dirtyFile); err != nil {
			t.Fatal(err)
		}

		// Second clean job starts with main as base: copy moves to mainSquash, no push and no PR.
		rj2 := newJob("job-sq-2", "")
		wtDir, err := rj2.prepareRepo()
		if err != nil {
			t.Fatalf("job2 prepareRepo: %v", err)
		}
		if rj2.state.BaseOID != mainSquash {
			t.Fatalf("job2 BaseOID = %s, want %s", rj2.state.BaseOID, mainSquash)
		}
		if head := gitCmd(wtDir, "rev-parse", "HEAD"); head != mainSquash {
			t.Fatalf("job2 HEAD = %s, want %s", head, mainSquash)
		}
		if status := gitCmd(wtDir, "status", "--porcelain"); status != "" {
			t.Fatalf("expected clean worktree after base reset, got %q", status)
		}
		if err := rj2.pushAndPR(true); err != nil {
			t.Fatalf("job2 pushAndPR: %v", err)
		}
		fs.mu.Lock()
		prCount := len(fs.prs)
		fs.mu.Unlock()
		if prCount != 0 {
			t.Fatalf("expected no PR request after blocker squash merge, got %d", prCount)
		}
		if ls := gitCmd(seed, "ls-remote", "--heads", "origin", "kura/kur-2"); ls != "" {
			t.Fatalf("expected kura/kur-2 not pushed, got %q", ls)
		}
		if !rj2.doneWithoutCodeChanges() {
			t.Fatal("expected job2 doneWithoutCodeChanges() == true")
		}
	})
}

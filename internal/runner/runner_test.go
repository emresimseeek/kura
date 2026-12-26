package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

type fakeProgram struct {
	name    string
	status  program.Status
	mu      sync.Mutex
	starts  int
	specs   []program.Spec
	onStart func(ctx context.Context, spec program.Spec) (*fakeSession, error)
}

func (p *fakeProgram) Name() string { return p.name }

func (p *fakeProgram) Check(context.Context) (program.Status, error) {
	return p.status, nil
}

func (p *fakeProgram) Start(ctx context.Context, spec program.Spec) (program.Session, error) {
	p.mu.Lock()
	p.starts++
	p.specs = append(p.specs, spec)
	fn := p.onStart
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, spec)
	}
	s := newFakeSession("sess-1")
	close(s.events)
	return s, nil
}

type fakeSession struct {
	mu       sync.Mutex
	id       string
	events   chan program.Event
	sent     []string
	sendNow  bool
	sendErr  error
	finished bool
	finishCh chan struct{}
	finOnce  sync.Once
	stopped  bool
	res      program.Result
	stopCh   chan struct{}
	stopOnce sync.Once
}

func newFakeSession(id string) *fakeSession {
	return &fakeSession{
		id:       id,
		events:   make(chan program.Event, 32),
		sendNow:  true,
		finishCh: make(chan struct{}),
		stopCh:   make(chan struct{}),
	}
}

func (s *fakeSession) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

func (s *fakeSession) Events() <-chan program.Event { return s.events }

func (s *fakeSession) Send(_ context.Context, text string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sendErr != nil {
		return false, s.sendErr
	}
	s.sent = append(s.sent, text)
	return s.sendNow, nil
}

func (s *fakeSession) Finish(context.Context) error {
	s.finOnce.Do(func() {
		s.mu.Lock()
		s.finished = true
		s.mu.Unlock()
		close(s.finishCh)
	})
	return nil
}

func (s *fakeSession) Stop(time.Duration) {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.stopped = true
		s.mu.Unlock()
		close(s.stopCh)
	})
}

func (s *fakeSession) Wait() program.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.res
}

type fakeServer struct {
	srv         *httptest.Server
	token       string
	mu          sync.Mutex
	polls       []PollRequest
	ending      atomic.Bool
	pollHook    func(w http.ResponseWriter, r *http.Request, req PollRequest) bool
	steps       []StepsRequest
	sessions    []SessionRequest
	acks        []InputsAckRequest
	ends        []EndRequest
	gitReqs     []GitTokenRequest
	prs         []PullRequestRequest
	stepsStatus int
	stepsCode   string
	endStatus   int
	failOutage  atomic.Bool
	gitToken    string
	endCh       chan EndRequest
	stepCh      chan StepsRequest
	step409Ch   chan struct{}
	prCh        chan PullRequestRequest
	ackCh       chan InputsAckRequest
	pollCh      chan PollRequest
}

// atEnd answers the last poll of a runner at once, for which it waits up to three seconds.
func (fs *fakeServer) atEnd(cancel context.CancelFunc) context.CancelFunc {
	return func() {
		fs.ending.Store(true)
		cancel()
	}
}

// steadyPolls keeps a runner from cutting a poll that waits. The server gives again what was in a
// lost answer, but a hook that counts polls does not, and the test would wait for ever.
func steadyPolls(r *Runner) {
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	r.opts.PollWakeMinInterval = math.MaxInt64
	r.pollWakeTime = r.now()
}

func newFakeServer(t *testing.T, token string) *fakeServer {
	t.Helper()
	fs := &fakeServer{
		token:     token,
		gitToken:  "fake_git_token_123456",
		endCh:     make(chan EndRequest, 16),
		stepCh:    make(chan StepsRequest, 64),
		step409Ch: make(chan struct{}, 16),
		prCh:      make(chan PullRequestRequest, 16),
		ackCh:     make(chan InputsAckRequest, 16),
		pollCh:    make(chan PollRequest, 64),
	}
	fs.srv = httptest.NewServer(http.HandlerFunc(fs.serve))
	t.Cleanup(fs.srv.Close)
	return fs
}

func (fs *fakeServer) writeProblem(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "code": code, "detail": detail})
}

func (fs *fakeServer) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v1/runner/pair" {
		var req PairRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			fs.writeProblem(w, 400, "invalid", err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(PairResponse{
			Token:  fs.token,
			Runner: PairedRunner{ID: "run-1", Name: req.Name, MaxJobs: 2},
		})
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+fs.token {
		fs.writeProblem(w, 401, "unauthorized", "bad token")
		return
	}
	if r.URL.Path == "/api/v1/runner/poll" {
		var req PollRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		fs.mu.Lock()
		fs.polls = append(fs.polls, req)
		hook := fs.pollHook
		fs.mu.Unlock()
		select {
		case fs.pollCh <- req:
		default:
		}
		if fs.ending.Load() {
			_ = json.NewEncoder(w).Encode(PollResponse{})
			return
		}
		if hook != nil && hook(w, r, req) {
			return
		}
		<-r.Context().Done()
		return
	}
	if fs.failOutage.Load() {
		fs.writeProblem(w, 503, "unavailable", "server down")
		return
	}

	switch {
	case strings.HasSuffix(r.URL.Path, "/inputs"):
		var req InputsAckRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		fs.mu.Lock()
		fs.acks = append(fs.acks, req)
		fs.mu.Unlock()
		select {
		case fs.ackCh <- req:
		default:
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})
	case strings.HasSuffix(r.URL.Path, "/session"):
		var req SessionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		fs.mu.Lock()
		fs.sessions = append(fs.sessions, req)
		fs.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{})
	case strings.HasSuffix(r.URL.Path, "/steps"):
		fs.mu.Lock()
		st, code := fs.stepsStatus, fs.stepsCode
		fs.mu.Unlock()
		if st >= 400 {
			fs.writeProblem(w, st, code, "rejected")
			if st == 409 {
				select {
				case fs.step409Ch <- struct{}{}:
				default:
				}
			}
			return
		}
		var req StepsRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		fs.mu.Lock()
		fs.steps = append(fs.steps, req)
		fs.mu.Unlock()
		select {
		case fs.stepCh <- req:
		default:
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})
	case strings.HasSuffix(r.URL.Path, "/end"):
		fs.mu.Lock()
		st := fs.endStatus
		fs.mu.Unlock()
		if st >= 400 {
			fs.writeProblem(w, st, "unavailable", "down")
			return
		}
		var req EndRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		fs.mu.Lock()
		fs.ends = append(fs.ends, req)
		fs.mu.Unlock()
		select {
		case fs.endCh <- req:
		default:
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})
	case strings.HasSuffix(r.URL.Path, "/git"):
		var req GitTokenRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		fs.mu.Lock()
		fs.gitReqs = append(fs.gitReqs, req)
		tok := fs.gitToken
		fs.mu.Unlock()
		_ = json.NewEncoder(w).Encode(GitTokenResponse{Token: tok, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
	case strings.HasSuffix(r.URL.Path, "/pull-request"):
		var req PullRequestRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		fs.mu.Lock()
		fs.prs = append(fs.prs, req)
		fs.mu.Unlock()
		select {
		case fs.prCh <- req:
		default:
		}
		_ = json.NewEncoder(w).Encode(PullRequestResponse{Number: 42, URL: "https://github.com/acme/app/pull/42"})
	default:
		fs.writeProblem(w, 404, "not_found", r.URL.Path)
	}
}

func startLocalGitRemote(t *testing.T, token, repoName string) string {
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
	return srv.URL + "/" + repoName + ".git"
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=A",
		"GIT_AUTHOR_EMAIL=a@e",
		"GIT_COMMITTER_NAME=A",
		"GIT_COMMITTER_EMAIL=a@e",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, string(out))
	}
}

func TestPairAndConfigPermissions(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_tok_secret")
	dir := t.TempDir()
	if _, err := Pair(context.Background(), dir, "http://example.com", "code", "box", "dev"); err == nil {
		t.Fatal("expected non-localhost http rejected")
	}
	cfg, err := Pair(context.Background(), dir, fs.srv.URL, "pair-code", "box", "dev")
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if cfg.Token != "kura_runner_tok_secret" {
		t.Fatalf("unexpected token")
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(ConfigPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("expected runner.json mode 0600, got %o", st.Mode().Perm())
		}
	}
}

func TestFullJobChainRedactsSecretsAndOpensPR(t *testing.T) {
	const runnerTok = "kura_runner_secret_tok_99"
	const jobKey = "kura_job_secret_key_88"
	fs := newFakeServer(t, runnerTok)
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/app")

	job := Job{
		ID:      "job-1",
		Attempt: 1,
		Reason:  "assigned",
		Key:     jobKey,
		MCPURL:  fs.srv.URL + "/mcp",
		Issue:   JobIssue{ID: "i1", Key: "KUR-1", Title: "Add login"},
		Project: JobProject{Key: "KUR", Rights: RightsPullRequest, Internet: InternetOff},
		Agent:   JobAgent{ID: "a1", Name: "Bot", GitName: "Bot", GitEmail: "bot@example.test"},
		Program: program.Codex,
		Prompt:  "do it",
		Minutes: 10,
		Repo: &JobRepo{
			Name:          "acme/app",
			CloneURL:      cloneURL,
			DefaultBranch: "main",
			Branch:        "kura/kur-1",
		},
	}

	inputDelivered := make(chan struct{}, 1)
	commitErrCh := make(chan error, 1)
	prog := &fakeProgram{
		name: program.Codex,
		status: program.Status{
			Version:  "1.0",
			SignedIn: true,
		},
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			for _, kv := range spec.Env {
				if strings.Contains(kv, runnerTok) || strings.Contains(kv, fs.gitToken) {
					return nil, errors.New("secret leaked into program env")
				}
			}
			if spec.Internet != program.InternetOff {
				return nil, errors.New("expected Internet=off")
			}
			s := newFakeSession("sess-abc")
			go func() {
				// Emit text containing secrets and a Commit: line (no git commit by the agent).
				s.events <- program.Event{Kind: program.Text, Title: "note", Body: "done with " + jobKey + " and " + runnerTok + "\nCommit: KUR-1 add login\nCo-authored-by: Bot <b@e>\n", At: time.UnixMilli(1000)}
				// Wait for the human input to be delivered before editing and finishing the turn.
				<-inputDelivered
				if err := os.WriteFile(filepath.Join(spec.Dir, "login.txt"), []byte("ok\n"), 0o600); err != nil {
					commitErrCh <- err
					close(s.events)
					return
				}
				commitErrCh <- nil
				s.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1001)}
				s.res = program.Result{
					Outcome: program.Done,
					Detail:  "finished " + fs.gitToken,
					Usage:   []program.Usage{{Model: "m1", Input: 10, Output: 5}},
				}
				close(s.events)
			}()
			return s, nil
		},
	}

	var pollCount atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		switch pollCount.Add(1) {
		case 1:
			// Hand out the job twice (duplicate on poll 2 simulates lost answer).
			_ = json.NewEncoder(w).Encode(PollResponse{Jobs: []Job{job}, MaxJobs: 2})
			return true
		case 2:
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs:   []Job{job},
				Inputs: []JobInputs{{Job: job.ID, Items: []InputItem{{ID: "in-1", Kind: "message", Text: "check edge case"}}}},
			})
			return true
		default:
			<-r.Context().Done()
			return true
		}
	}

	dir := t.TempDir()
	r, err := New(Options{
		Dir:            dir,
		Config:         Config{ServerURL: fs.srv.URL, Token: runnerTok, Name: "r1"},
		Version:        "dev",
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		InitialBackoff: time.Millisecond,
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

	// Release program once input ack arrives.
	ack := <-fs.ackCh
	if len(ack.Delivered) != 1 || ack.Delivered[0] != "in-1" {
		t.Fatalf("unexpected ack: %+v", ack)
	}
	inputDelivered <- struct{}{}
	if err := <-commitErrCh; err != nil {
		t.Fatalf("write in fake session: %v", err)
	}

	pr := <-fs.prCh
	// Without private:true the runner treats the repo as public and strips the issue key.
	if pr.Title != "add login" || pr.Branch != "kura/kur-1" || pr.Body != "Add login" {
		t.Fatalf("unexpected PR: %+v", pr)
	}
	if strings.Contains(pr.Body, jobKey) || strings.Contains(pr.Body, runnerTok) {
		t.Fatalf("secret leaked in PR body: %q", pr.Body)
	}

	end := <-fs.endCh
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if end.Outcome != OutcomeDone || len(end.Usage) != 1 || end.Usage[0].Input != 10 {
		t.Fatalf("unexpected end: %+v", end)
	}
	if strings.Contains(end.Detail, fs.gitToken) {
		t.Fatalf("git token leaked in end detail: %q", end.Detail)
	}
	prog.mu.Lock()
	starts := prog.starts
	prog.mu.Unlock()
	if starts != 1 {
		t.Fatalf("duplicate job started %d times, want 1", starts)
	}
}

func TestReplacedRunnerStopsAndDoesNotPollAgain(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_rep")
	started := make(chan struct{})
	sess := newFakeSession("sess-rep")
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(context.Context, program.Spec) (*fakeSession, error) {
			close(started)
			go func() {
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
					ID: "job-r", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i", Key: "KUR-9", Title: "T"},
					Program: program.Codex,
				}},
			})
			return true
		case 2:
			select {
			case <-started:
			case <-r.Context().Done():
				return true
			}
			fs.writeProblem(w, 409, "replaced", "another process connected")
			return true
		default:
			t.Errorf("replaced runner should not send final poll")
			return true
		}
	}

	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_rep", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	err = r.Run(context.Background())
	if !errors.Is(err, ErrReplaced) {
		t.Fatalf("expected ErrReplaced, got %v", err)
	}
	sess.mu.Lock()
	stopped := sess.stopped
	sess.mu.Unlock()
	if !stopped {
		t.Fatal("expected running program to be stopped on 409 replaced")
	}
	fs.mu.Lock()
	ends := len(fs.ends)
	fs.mu.Unlock()
	if ends != 0 {
		t.Fatalf("replaced runner must not call /end, got %d", ends)
	}
}

func TestShutdownSendsFinalPollWithoutEnd(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_shut")
	started := make(chan struct{})
	sess := newFakeSession("sess-shut")
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(context.Context, program.Spec) (*fakeSession, error) {
			close(started)
			go func() {
				<-sess.stopCh
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var polls atomic.Int32
	finalPoll := make(chan PollRequest, 1)
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, req PollRequest) bool {
		n := polls.Add(1)
		if n == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "job-s", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i", Key: "KUR-8", Title: "T"},
					Program: program.Codex,
				}},
			})
			return true
		}
		if req.Free == 0 && len(req.Running) == 0 {
			select {
			case finalPoll <- req:
			default:
			}
			_ = json.NewEncoder(w).Encode(PollResponse{})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir:                  t.TempDir(),
		Config:               Config{ServerURL: fs.srv.URL, Token: "kura_runner_shut", Name: "r"},
		Programs:             map[string]program.Program{program.Codex: prog},
		StepFlushDelay:       time.Millisecond,
		ShutdownFlushTimeout: 2 * time.Second,
		Sleep:                func(context.Context, time.Duration) error { return nil },
		Jitter:               func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	<-started
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	<-finalPoll
	fs.mu.Lock()
	ends := len(fs.ends)
	fs.mu.Unlock()
	if ends != 0 {
		t.Fatalf("shutdown interruption should leave resume to server (0 /end calls), got %d", ends)
	}
}

func TestPendingEndSurvivesRestart(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_restart")
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	endReq := EndRequest{Attempt: 2, Outcome: OutcomeDone, Detail: "ok"}
	st := jobState{
		JobID:      "job-p",
		Attempt:    2,
		IssueKey:   "KUR-5",
		NextSeq:    2,
		PendingEnd: &endReq,
	}
	if err := saveJobState(stateDir, st); err != nil {
		t.Fatal(err)
	}
	spoolPath, _ := jobSpoolPath(stateDir, "job-p")
	sp, _, err := newStepSpool(spoolPath, defaultSpoolBytes, defaultSpoolSteps)
	if err != nil {
		t.Fatal(err)
	}
	if err := sp.Append(Step{Seq: 1, Kind: StepText, Title: "t", Body: "final", At: 1}); err != nil {
		t.Fatal(err)
	}

	r, err := New(Options{
		Dir:            dir,
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_restart", Name: "r"},
		StepFlushDelay: time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel = fs.atEnd(cancel)
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	step := <-fs.stepCh
	if len(step.Steps) != 1 || step.Steps[0].Body != "final" {
		t.Fatalf("unexpected replayed steps: %+v", step)
	}
	end := <-fs.endCh
	if end.Attempt != 2 || end.Outcome != OutcomeDone {
		t.Fatalf("unexpected replayed end: %+v", end)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestOldAttemptStoppedBy409AndLocalRightsNoPush(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_409")
	fs.stepsStatus = 409
	fs.stepsCode = "stopped"
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/local")

	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			s := newFakeSession("s-old")
			go func() {
				s.events <- program.Event{Kind: program.Text, Title: "x", Body: "hi\nCommit: KUR-7 local only", At: time.UnixMilli(1)}
				_ = os.WriteFile(filepath.Join(spec.Dir, "local.txt"), []byte("local\n"), 0o600)
				s.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
				<-s.stopCh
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
					ID: "job-old", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i", Key: "KUR-7", Title: "Local"},
					Project: JobProject{Key: "KUR", Rights: RightsLocal},
					Program: program.Codex,
					Repo: &JobRepo{
						Name: "acme/local", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-7",
					},
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_409", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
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

	// Wait until the server rejects /steps with 409 stopped.
	<-fs.step409Ch
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	fs.mu.Lock()
	for _, g := range fs.gitReqs {
		if g.For == "push" {
			t.Fatalf("local rights must not request push token")
		}
	}
	prs := len(fs.prs)
	fs.mu.Unlock()
	if prs != 0 {
		t.Fatalf("local rights must not open PR, got %d", prs)
	}
}

func TestCleanupSkipsUnpushedWorktree(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_clean")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/clean")
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)

	r, err := New(Options{
		Dir:    dir,
		Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_clean", Name: "r", WorktreeDays: 3},
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	prep, err := r.repo.Prepare(context.Background(), repo.PrepareRequest{
		RepoName:      "acme/clean",
		CloneURL:      cloneURL,
		DefaultBranch: "main",
		Branch:        "kura/kur-10",
		IssueKey:      "KUR-10",
		ReadToken:     fs.gitToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "dirty.txt"), []byte("unsaved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.saveWorktreeRecord(worktreeRecord{
		IssueKey:      "KUR-10",
		RepoName:      "acme/clean",
		Branch:        "kura/kur-10",
		DefaultBranch: "main",
		BaseOID:       prep.BaseOID,
		FinishedAt:    now.Add(-4 * 24 * time.Hour).UnixMilli(),
	})
	r.cleanupWorktrees(context.Background(), false)
	if _, err := os.Stat(prep.WorktreeDir); err != nil {
		t.Fatalf("expected dirty worktree kept, got %v", err)
	}
	r.wtMu.Lock()
	reason := r.worktrees["KUR-10"].UnpushedReason
	r.wtMu.Unlock()
	if reason == "" {
		t.Fatal("expected unpushed reason recorded")
	}
}

func TestRunnerMCPServerValidationAndRedaction(t *testing.T) {
	if err := validateExternalMCPServer(MCPServer{Name: "context7", URL: "https://mcp.context7.com/mcp"}); err != nil {
		t.Fatalf("expected valid context7 server: %v", err)
	}
	for _, bad := range []MCPServer{
		{Name: "kura", URL: "https://docs.example.com/mcp"},
		{Name: "BadName", URL: "https://docs.example.com/mcp"},
		{Name: "docs", URL: "http://docs.example.com/mcp"},
		{Name: "docs", URL: "https://127.0.0.1/mcp"},
		{Name: "docs", URL: "https://user:pass@docs.example.com/mcp"},
	} {
		if err := validateExternalMCPServer(bad); err == nil {
			t.Fatalf("expected %+v rejected", bad)
		}
	}
	if got := normalizeJobInternet(""); got != InternetOff {
		t.Fatalf("empty internet must fail closed to off, got %q", got)
	}
	red := newRedactor("runner_tok_12345", "kura_job_12345")
	red.Add("ctx7_key_12345")
	if out := red.Scrub("failed with ctx7_key_12345"); strings.Contains(out, "ctx7_key_12345") {
		t.Fatalf("expected external MCP key redacted, got %q", out)
	}
}

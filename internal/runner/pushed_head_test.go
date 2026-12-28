package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

func setupPushHeadRemote(t *testing.T, token, repoName, branch string) (cloneURL, bareDir, initialOID string) {
	t.Helper()
	root := t.TempDir()
	bareDir = filepath.Join(root, filepath.FromSlash(repoName)+".git")
	if err := os.MkdirAll(filepath.Dir(bareDir), 0o700); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "", "init", "--bare", "--initial-branch=main", bareDir)
	seed := t.TempDir()
	mustGit(t, "", "init", "--initial-branch=main", seed)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("init\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "README.md")
	mustGit(t, seed, "commit", "-m", "init")
	mustGit(t, seed, "push", bareDir, "HEAD:refs/heads/main")
	mustGit(t, seed, "checkout", "-b", branch)
	if err := os.WriteFile(filepath.Join(seed, "base.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "base.txt")
	mustGit(t, seed, "commit", "-m", "initial branch commit")
	mustGit(t, seed, "push", bareDir, "HEAD:refs/heads/"+branch)
	initialOID = gitHeadOID(t, seed)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "x-access-token" || p != token {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "unauth", http.StatusUnauthorized)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case strings.HasSuffix(rel, ".git/info/refs"):
			service := r.URL.Query().Get("service")
			sub := strings.TrimPrefix(service, "git-")
			out, err := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", "--advertise-refs", bareDir).Output()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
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
			cmd := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", bareDir)
			cmd.Stdin = r.Body
			out, err := cmd.Output()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-"+service+"-result")
			_, _ = w.Write(out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/" + repoName + ".git", bareDir, initialOID
}

func pushForeignCommit(t *testing.T, bareDir, branch, file, content string) string {
	t.Helper()
	clone := t.TempDir()
	mustGit(t, "", "clone", "--branch", branch, bareDir, clone)
	if err := os.WriteFile(filepath.Join(clone, file), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, clone, "add", file)
	mustGit(t, clone, "commit", "-m", "foreign commit")
	mustGit(t, clone, "push", bareDir, "HEAD:refs/heads/"+branch)
	return gitHeadOID(t, clone)
}

func gitHeadOID(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("rev-parse HEAD in %s: %v", dir, err)
	}
	return strings.TrimSpace(string(out))
}

func runOnePushHeadJob(t *testing.T, fs *fakeServer, runnerDir string, job Job, onTurn func(workDir string), stopOnPR bool) (EndRequest, []StepsRequest) {
	t.Helper()
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			sess := newFakeSession("sess-" + job.ID)
			sess.res = program.Result{Outcome: program.Done}
			go func() {
				if onTurn != nil {
					onTurn(spec.Dir)
				}
				sess.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(10)}
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var polls atomic.Int32
	var stopSent atomic.Bool
	fs.mu.Lock()
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{Jobs: []Job{job}, MaxJobs: 1})
			return true
		}
		if stopOnPR && !stopSent.Load() {
			select {
			case <-fs.prCh:
				stopSent.Store(true)
				_ = json.NewEncoder(w).Encode(PollResponse{Stop: []StopItem{{Job: job.ID, Reason: "stopped"}}})
			case <-r.Context().Done():
			}
			return true
		}
		<-r.Context().Done()
		return true
	}
	fs.mu.Unlock()

	r, err := New(Options{
		Dir:            runnerDir,
		Config:         Config{ServerURL: fs.srv.URL, Token: fs.token, Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		InitialBackoff: time.Millisecond,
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
		t.Fatalf("Run: %v", err)
	}
	fs.mu.Lock()
	steps := append([]StepsRequest(nil), fs.steps...)
	fs.steps = nil
	fs.mu.Unlock()
	return end, steps
}

func TestPushedHeadSHA(t *testing.T) {
	const (
		tok      = "kura_runner_pushhead"
		repoName = "acme/pushhead"
		branch   = "kura/kur-10"
		issueID  = "01a2b58a-aa4e-772f-bb16-a1b6816702aa"
		issueKey = "KUR-10"
	)
	newJob := func(id, cloneURL string) Job {
		return Job{
			ID: id, Attempt: 1, Key: "k-" + id, MCPURL: "http://127.0.0.1/mcp",
			Reason:  "comment",
			Issue:   JobIssue{ID: issueID, Key: issueKey, Title: "Handle pushed head"},
			Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
			Program: program.Codex,
			Repo: &JobRepo{
				Name: repoName, CloneURL: cloneURL,
				DefaultBranch: "main", Branch: branch, ExpectNewBranch: false,
			},
		}
	}

	t.Run("new_worktree_fetch_only", func(t *testing.T) {
		fs := newFakeServer(t, tok)
		cloneURL, bareDir, _ := setupPushHeadRemote(t, fs.gitToken, repoName, branch)
		_ = pushForeignCommit(t, bareDir, branch, "foreign.txt", "foreign\n")
		job := newJob("job-fetch-only", cloneURL)
		job.MCPURL = fs.srv.URL + "/mcp"

		end, _ := runOnePushHeadJob(t, fs, t.TempDir(), job, nil, false)
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end)
		}
		if end.HeadSHA != "" {
			t.Fatalf("expected empty HeadSHA when only fetching remote head, got %q", end.HeadSHA)
		}
		if end.PushedHeadSHA != "" {
			t.Fatalf("expected empty PushedHeadSHA when only fetching remote head, got %q", end.PushedHeadSHA)
		}
		if end.UnpushedCommits != nil && *end.UnpushedCommits != 0 {
			t.Fatalf("expected no unpushed commits when only fetching remote head, got %d", *end.UnpushedCommits)
		}
		if len(fs.prCh) != 0 {
			t.Fatalf("expected no PR opened when only fetching remote head, got %d", len(fs.prCh))
		}
	})

	t.Run("reused_worktree_fast_forward_only", func(t *testing.T) {
		fs1 := newFakeServer(t, tok)
		cloneURL, bareDir, _ := setupPushHeadRemote(t, fs1.gitToken, repoName, branch)
		runnerDir := t.TempDir()

		job1 := newJob("job-ff-1", cloneURL)
		job1.MCPURL = fs1.srv.URL + "/mcp"
		end1, _ := runOnePushHeadJob(t, fs1, runnerDir, job1, nil, false)
		if end1.Outcome != OutcomeDone || end1.HeadSHA != "" || end1.PushedHeadSHA != "" {
			t.Fatalf("unexpected job1 end: %+v (want empty HeadSHA and PushedHeadSHA)", end1)
		}
		if end1.UnpushedCommits != nil && *end1.UnpushedCommits != 0 {
			t.Fatalf("expected no unpushed commits on job1, got %d", *end1.UnpushedCommits)
		}
		if len(fs1.prCh) != 0 {
			t.Fatalf("expected no PR opened on job1, got %d", len(fs1.prCh))
		}

		_ = pushForeignCommit(t, bareDir, branch, "foreign.txt", "from person\n")
		fs2 := newFakeServer(t, tok)
		job2 := newJob("job-ff-2", cloneURL)
		job2.MCPURL = fs2.srv.URL + "/mcp"
		end2, steps2 := runOnePushHeadJob(t, fs2, runnerDir, job2, nil, false)
		if end2.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end2)
		}
		if end2.HeadSHA != "" {
			t.Fatalf("expected empty HeadSHA when only fast-forwarding to remote head, got %q", end2.HeadSHA)
		}
		if end2.PushedHeadSHA != "" {
			t.Fatalf("expected empty PushedHeadSHA when only fast-forwarding to remote head, got %q", end2.PushedHeadSHA)
		}
		if end2.UnpushedCommits != nil && *end2.UnpushedCommits != 0 {
			t.Fatalf("expected no unpushed commits when only fast-forwarding to remote head, got %d", *end2.UnpushedCommits)
		}
		if len(fs2.prCh) != 0 {
			t.Fatalf("expected no PR opened when only fast-forwarding to remote head, got %d", len(fs2.prCh))
		}
		sawFF := false
		for _, batch := range steps2 {
			for _, st := range batch.Steps {
				if st.Title == "Updated to "+branch {
					sawFF = true
				}
			}
		}
		if !sawFF {
			t.Fatalf("expected fast-forward step 'Updated to %s', got %+v", branch, steps2)
		}
	})

	t.Run("push_succeeded_pr_report_failed", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			prStatus    int
			prCode      string
			stopOnPR    bool
			wantOutcome string
		}{
			{name: "bad_request", prStatus: http.StatusBadRequest, prCode: "invalid", wantOutcome: OutcomeFailed},
			{name: "stopped_during_open_pr", prStatus: http.StatusInternalServerError, prCode: "unavailable", stopOnPR: true, wantOutcome: OutcomeStopped},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fs := newFakeServer(t, tok)
				fs.prStatus = tc.prStatus
				fs.prCode = tc.prCode
				cloneURL, bareDir, initialOID := setupPushHeadRemote(t, fs.gitToken, repoName, branch)
				runnerDir := t.TempDir()
				job := newJob("job-push-pr-fail-"+tc.name, cloneURL)
				job.MCPURL = fs.srv.URL + "/mcp"

				end, _ := runOnePushHeadJob(t, fs, runnerDir, job, func(workDir string) {
					if err := os.WriteFile(filepath.Join(workDir, "agent.txt"), []byte("agent change\n"), 0o600); err != nil {
						t.Errorf("write agent file: %v", err)
					}
				}, tc.stopOnPR)
				out, err := exec.Command("git", "--git-dir", bareDir, "rev-parse", "refs/heads/"+branch).Output()
				if err != nil {
					t.Fatalf("read remote branch head: %v", err)
				}
				pushedOID := strings.TrimSpace(string(out))
				if pushedOID == "" || pushedOID == initialOID {
					t.Fatalf("expected remote branch to advance from %s, got %q", initialOID, pushedOID)
				}
				if end.Outcome != tc.wantOutcome {
					t.Fatalf("expected Outcome=%s, got %+v", tc.wantOutcome, end)
				}
				if end.PushedHeadSHA != pushedOID {
					t.Fatalf("expected PushedHeadSHA=%s after push succeeded and PR report failed, got %+v", pushedOID, end)
				}
				if tc.wantOutcome == OutcomeFailed && end.HeadSHA != pushedOID {
					t.Fatalf("expected HeadSHA=%s, got %q", pushedOID, end.HeadSHA)
				}
			})
		}
	})

	t.Run("already_on_remote_requires_created_commit_and_persists", func(t *testing.T) {
		fs := newFakeServer(t, tok)
		cloneURL, bareDir, initialOID := setupPushHeadRemote(t, fs.gitToken, repoName, branch)
		foreignOID := pushForeignCommit(t, bareDir, branch, "foreign.txt", "already there\n")
		runnerDir := t.TempDir()
		r, err := New(Options{
			Dir:            runnerDir,
			Config:         Config{ServerURL: fs.srv.URL, Token: tok, Name: "r"},
			Programs:       map[string]program.Program{program.Codex: &fakeProgram{name: program.Codex}},
			InitialBackoff: time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		job := newJob("job-already-remote", cloneURL)
		job.MCPURL = fs.srv.URL + "/mcp"
		rj, err := newRunningJob(r, job, &fakeProgram{name: program.Codex})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			rj.deadlineTimer.Stop()
			rj.cancel()
		})
		if _, err := rj.prepareRepo(); err != nil {
			t.Fatalf("prepareRepo: %v", err)
		}
		// Simulate stale RemoteOID after fast-forwarding a foreign commit not created by this job.
		rj.stateMu.Lock()
		rj.state.RemoteOID = initialOID
		rj.state.LastPushedOID = initialOID
		rj.state.PushedHeadSHA = ""
		rj.state.CreatedCommits = nil
		rj.stateMu.Unlock()

		if err := rj.pushAndPR(true); err != nil {
			t.Fatalf("pushAndPR (foreign AlreadyOnRemote): %v", err)
		}
		rj.stateMu.Lock()
		gotLast, gotPushed := rj.state.LastPushedOID, rj.state.PushedHeadSHA
		rj.stateMu.Unlock()
		if gotLast != initialOID {
			t.Fatalf("expected LastPushedOID to stay %s when AlreadyOnRemote head was not created by this job, got %q", initialOID, gotLast)
		}
		if gotPushed != "" {
			t.Fatalf("expected empty PushedHeadSHA when AlreadyOnRemote head was not created by this job, got %q", gotPushed)
		}

		// When the commit IS in CreatedCommits, AlreadyOnRemote records and persists both heads.
		rj.stateMu.Lock()
		rj.state.RemoteOID = initialOID
		rj.state.LastPushedOID = initialOID
		rj.state.CreatedCommits = []string{foreignOID}
		rj.state.PRURL = "https://github.com/acme/pushhead/pull/1"
		rj.state.PRNumber = 1
		rj.stateMu.Unlock()
		if err := rj.pushAndPR(true); err != nil {
			t.Fatalf("pushAndPR (own AlreadyOnRemote): %v", err)
		}
		st, ok, err := loadJobState(r.stateDir, job.ID)
		if err != nil || !ok {
			t.Fatalf("loadJobState: ok=%v err=%v", ok, err)
		}
		if st.LastPushedOID != foreignOID || st.PushedHeadSHA != foreignOID {
			t.Fatalf("expected persisted LastPushedOID and PushedHeadSHA=%s, got last=%q pushed=%q", foreignOID, st.LastPushedOID, st.PushedHeadSHA)
		}

		// Reloading on the same branch preserves both heads; switching branch clears both.
		reloaded, err := newRunningJob(r, job, &fakeProgram{name: program.Codex})
		if err != nil {
			t.Fatal(err)
		}
		reloaded.deadlineTimer.Stop()
		reloaded.cancel()
		if reloaded.state.LastPushedOID != foreignOID || reloaded.state.PushedHeadSHA != foreignOID {
			t.Fatalf("expected reload on same branch to keep LastPushedOID and PushedHeadSHA=%s, got last=%q pushed=%q", foreignOID, reloaded.state.LastPushedOID, reloaded.state.PushedHeadSHA)
		}

		jobNewBranch := job
		repoCopy := *job.Repo
		repoCopy.Branch = "kura/kur-10-2"
		jobNewBranch.Repo = &repoCopy
		restarted, err := newRunningJob(r, jobNewBranch, &fakeProgram{name: program.Codex})
		if err != nil {
			t.Fatal(err)
		}
		restarted.deadlineTimer.Stop()
		restarted.cancel()
		if restarted.state.LastPushedOID != "" || restarted.state.PushedHeadSHA != "" {
			t.Fatalf("expected branch change to clear LastPushedOID and PushedHeadSHA, got last=%q pushed=%q", restarted.state.LastPushedOID, restarted.state.PushedHeadSHA)
		}
	})
}

package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func commitFileOnMain(t *testing.T, bare, rel, body, msg string) string {
	t.Helper()
	wt := t.TempDir()
	mustGit(t, "", "clone", "--branch", "main", bare, wt)
	mustGit(t, wt, "config", "user.name", "Seed")
	mustGit(t, wt, "config", "user.email", "seed@example.test")
	p := filepath.Join(wt, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "add", rel)
	mustGit(t, wt, "commit", "-m", msg)
	mustGit(t, bare, "fetch", wt, "HEAD:refs/heads/main")
	out, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/main").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestPushRejectedMessage(t *testing.T) {
	t.Parallel()
	longReason := "remote: hook denied " + strings.Repeat("a", 300)
	cases := []struct {
		name          string
		err           *repo.PushRejectedError
		mergedDefault string
		wants         []string
	}{
		{
			name:  "workflow_files_on_branch",
			err:   &repo.PushRejectedError{Reason: "remote: refused", WorkflowFiles: []string{".github/workflows/ci.yml"}},
			wants: []string{"Push rejected for workflow files (.github/workflows/ci.yml)", `"Workflows"`, "person decides", "kept on the runner"},
		},
		{
			name:          "workflow_after_merge",
			err:           &repo.PushRejectedError{Reason: "remote: refusing to allow a GitHub App to create or update workflow release.yml"},
			mergedDefault: "main",
			wants:         []string{"Push rejected after merging main:", "release.yml", "A person checks or pushes it; commit kept on runner."},
		},
		{
			name:  "workflow_without_merge",
			err:   &repo.PushRejectedError{Reason: "remote: refusing to allow a GitHub App to create or update workflow release.yml"},
			wants: []string{"Push rejected:", "release.yml", "A person checks or pushes it; commit kept on runner."},
		},
		{
			name:  "generic_long_reason",
			err:   &repo.PushRejectedError{Reason: longReason},
			wants: []string{"Push rejected:", "...", "Fix the cause or ask a person; commit kept on runner."},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := pushRejectedMessage(tc.err, tc.mergedDefault)
			if utf8.RuneCountInString(msg) > 300 {
				t.Fatalf("message exceeded 300 runes (%d): %q", utf8.RuneCountInString(msg), msg)
			}
			for _, w := range tc.wants {
				if !strings.Contains(msg, w) {
					t.Fatalf("missing %q in %q", w, msg)
				}
			}
		})
	}
}

func TestSecondJobAfterRefusedPush(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("shell hook test uses unix shell")
	}

	cases := []struct {
		name        string
		advanceMain bool
		sameJobID   bool
	}{
		{name: "new_job_same_main"},
		{name: "new_job_main_advanced_workflow", advanceMain: true},
		{name: "retry_same_job_id", sameJobID: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFakeServer(t, "kura_runner_repro4")
			cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/repro4")
			const branch = "kura/kur-373"
			hookPath := filepath.Join(bare, "hooks", "pre-receive")
			rejectHook := "#!/bin/sh\necho \"blocked by hook policy\" >&2\nexit 1\n"
			if err := os.WriteFile(hookPath, []byte(rejectHook), 0o700); err != nil {
				t.Fatal(err)
			}

			var runNum atomic.Int32
			prog := &wrapSessionProgram{
				name: program.Codex,
				start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
					n := runNum.Add(1)
					cs := &captureSendSession{fakeSession: newFakeSession("s-repro4"), sentCh: make(chan string, 4)}
					go func() {
						defer close(cs.events)
						if n == 1 {
							if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("from job 1\n"), 0o600); err != nil {
								t.Errorf("write work.txt: %v", err)
								return
							}
						}
						cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(int64(n))}
						<-cs.finishCh
						cs.res = program.Result{Outcome: program.Done}
					}()
					return cs, nil
				},
			}

			allowJob2 := make(chan struct{})
			var pollSeq atomic.Int32
			fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
				switch pollSeq.Add(1) {
				case 1:
					_ = json.NewEncoder(w).Encode(PollResponse{
						Jobs: []Job{{
							ID: "job-1", Attempt: 1, Key: "k1", MCPURL: fs.srv.URL + "/mcp",
							Issue:   JobIssue{ID: "i1", Key: "KUR-373", Title: "Repro 4"},
							Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
							Program: program.Codex, Prompt: "work 1", Minutes: 5,
							Repo: &JobRepo{Name: "acme/repro4", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
						}},
					})
					return true
				case 2:
					select {
					case <-allowJob2:
					case <-req.Context().Done():
						return true
					}
					id, attempt := "job-2", 1
					if tc.sameJobID {
						id, attempt = "job-1", 2
					}
					_ = json.NewEncoder(w).Encode(PollResponse{
						Jobs: []Job{{
							ID: id, Attempt: attempt, Key: "k2", MCPURL: fs.srv.URL + "/mcp",
							Issue:   JobIssue{ID: "i1", Key: "KUR-373", Title: "Repro 4"},
							Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
							Program: program.Codex, Prompt: "work 2", Minutes: 5,
							Repo: &JobRepo{Name: "acme/repro4", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
						}},
					})
					return true
				default:
					<-req.Context().Done()
					return true
				}
			}

			r, err := New(Options{
				Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_repro4", Name: "r"},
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
			done := make(chan error, 1)
			go func() { done <- r.Run(ctx) }()

			end1 := <-fs.endCh
			if end1.Outcome != OutcomeFailed || !strings.Contains(end1.Detail, "blocked by hook policy") || !strings.Contains(end1.Detail, "Fix the cause or ask a person") {
				cancel()
				<-done
				t.Fatalf("unexpected job1 end: %+v", end1)
			}
			if tc.advanceMain {
				commitFileOnMain(t, bare, ".github/workflows/release.yml", "name: release\n", "touch workflow on main")
			}
			if err := os.Remove(hookPath); err != nil {
				cancel()
				<-done
				t.Fatal(err)
			}
			close(allowJob2)

			end2 := <-fs.endCh
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if end2.Outcome != OutcomeDone || end2.HeadSHA == "" {
				t.Fatalf("unexpected job2 end: %+v", end2)
			}
			out, err := exec.Command("git", "-C", bare, "show", "refs/heads/"+branch+":work.txt").Output()
			if err != nil {
				t.Fatalf("expected work.txt pushed by job2, err=%v end2=%+v", err, end2)
			}
			if strings.TrimSpace(string(out)) != "from job 1" {
				t.Fatalf("got %q, want %q", string(out), "from job 1")
			}
		})
	}
}

func TestWorkflowRejectionMergesDefaultAndRetriesOnce(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("shell hook test uses unix shell")
	}

	readPushCount := func(t *testing.T, countPath string) int {
		t.Helper()
		b, err := os.ReadFile(countPath)
		if err != nil {
			t.Fatalf("read push count: %v", err)
		}
		return len(strings.Fields(string(b)))
	}

	runJob := func(t *testing.T, repoName, branch string, setupHook func(bare, countPath string), sessionFn func(bare string, spec program.Spec, cs *captureSendSession)) (EndRequest, string, int) {
		t.Helper()
		fs := newFakeServer(t, "kura_runner_wfretry")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, repoName)
		countPath := filepath.Join(t.TempDir(), "push-count")
		setupHook(bare, countPath)

		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-wfretry"), sentCh: make(chan string, 4)}
				go func() {
					defer close(cs.events)
					sessionFn(bare, spec, cs)
				}()
				return cs, nil
			},
		}

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-wf", Attempt: 1, Key: "kwf", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-376", Title: "Workflow retry"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: repoName, CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_wfretry", Name: "r"},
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
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		return end, bare, readPushCount(t, countPath)
	}

	writeHook := func(t *testing.T, bare, script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("merges_default_and_succeeds", func(t *testing.T) {
		end, bare, pushes := runJob(t, "acme/wf-retry-ok", "kura/kur-376", func(bare, countPath string) {
			script := fmt.Sprintf(`#!/bin/sh
echo x >> %q
while read old new ref; do
  if git diff --name-only refs/heads/main "$new" | grep -q '^\.github/workflows/release\.yml$'; then
    echo "refusing to allow a GitHub App to create or update workflow release.yml" >&2
    exit 1
  fi
done
`, countPath)
			writeHook(t, bare, script)
		}, func(bare string, spec program.Spec, cs *captureSendSession) {
			if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("ok\n"), 0o600); err != nil {
				t.Errorf("write work.txt: %v", err)
				return
			}
			commitFileOnMain(t, bare, ".github/workflows/release.yml", "name: release\n", "update release workflow")
			cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
			<-cs.finishCh
			cs.res = program.Result{Outcome: program.Done}
		})
		if end.Outcome != OutcomeDone || end.HeadSHA == "" {
			t.Fatalf("expected OutcomeDone with pushed head, got %+v", end)
		}
		if pushes != 2 {
			t.Fatalf("expected 2 push attempts (reject + retry after merge), got %d", pushes)
		}
		for _, want := range []string{"work.txt", ".github/workflows/release.yml"} {
			if out, err := exec.Command("git", "-C", bare, "show", "refs/heads/kura/kur-376:"+want).Output(); err != nil || len(out) == 0 {
				t.Fatalf("expected %s on remote branch, err=%v out=%q", want, err, out)
			}
		}
	})

	t.Run("retries_once_when_still_rejected", func(t *testing.T) {
		end, _, pushes := runJob(t, "acme/wf-retry-twice", "kura/kur-376", func(bare, countPath string) {
			script := fmt.Sprintf(`#!/bin/sh
echo x >> %q
echo "refusing to allow a GitHub App to create or update workflow release.yml" >&2
exit 1
`, countPath)
			writeHook(t, bare, script)
		}, func(bare string, spec program.Spec, cs *captureSendSession) {
			if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("ok\n"), 0o600); err != nil {
				t.Errorf("write work.txt: %v", err)
				return
			}
			commitFileOnMain(t, bare, ".github/workflows/release.yml", "name: release\n", "update release workflow")
			cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
			<-cs.finishCh
			cs.res = program.Result{Outcome: program.Done}
		})
		if pushes != 2 {
			t.Fatalf("expected exactly 2 push attempts (once only), got %d", pushes)
		}
		if end.Outcome != OutcomeFailed {
			t.Fatalf("expected OutcomeFailed, got %+v", end)
		}
		for _, want := range []string{"Push rejected after merging main:", "release.yml", "A person checks or pushes it; commit kept on runner."} {
			if !strings.Contains(end.Detail, want) {
				t.Fatalf("missing %q in end.Detail %q", want, end.Detail)
			}
		}
	})

	t.Run("branch_changed_workflow_does_not_merge", func(t *testing.T) {
		end, _, pushes := runJob(t, "acme/wf-branch-own", "kura/kur-376", func(bare, countPath string) {
			script := fmt.Sprintf(`#!/bin/sh
echo x >> %q
echo "refusing to allow a GitHub App to create or update workflow ci.yml" >&2
exit 1
`, countPath)
			writeHook(t, bare, script)
		}, func(bare string, spec program.Spec, cs *captureSendSession) {
			wf := filepath.Join(spec.Dir, ".github", "workflows", "ci.yml")
			if err := os.MkdirAll(filepath.Dir(wf), 0o700); err != nil {
				t.Errorf("mkdir workflow: %v", err)
				return
			}
			if err := os.WriteFile(wf, []byte("name: ci\n"), 0o600); err != nil {
				t.Errorf("write ci.yml: %v", err)
				return
			}
			commitFileOnMain(t, bare, ".github/workflows/release.yml", "name: release\n", "update release workflow")
			cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
			<-cs.finishCh
			cs.res = program.Result{Outcome: program.Done}
		})
		if pushes != 1 {
			t.Fatalf("expected 1 push attempt when branch changed workflow file, got %d", pushes)
		}
		if end.Outcome != OutcomeFailed {
			t.Fatalf("expected OutcomeFailed, got %+v", end)
		}
		for _, want := range []string{".github/workflows/ci.yml", `"Workflows"`, "person decides", "kept on the runner"} {
			if !strings.Contains(end.Detail, want) {
				t.Fatalf("missing %q in end.Detail %q", want, end.Detail)
			}
		}
		if strings.Contains(end.Detail, "release.yml") {
			t.Fatalf("main-only workflow file must not appear in %q", end.Detail)
		}
	})

	t.Run("merge_conflict_goes_to_conflict_turn", func(t *testing.T) {
		gotConflict := make(chan string, 1)
		end, bare, pushes := runJob(t, "acme/wf-retry-conflict", "kura/kur-376", func(bare, countPath string) {
			script := fmt.Sprintf(`#!/bin/sh
echo x >> %q
while read old new ref; do
  if git diff --name-only refs/heads/main "$new" | grep -q '^\.github/workflows/release\.yml$'; then
    echo "refusing to allow a GitHub App to create or update workflow release.yml" >&2
    exit 1
  fi
done
`, countPath)
			writeHook(t, bare, script)
		}, func(bare string, spec program.Spec, cs *captureSendSession) {
			if err := os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("branch\n"), 0o600); err != nil {
				t.Errorf("write branch README: %v", err)
				return
			}
			wt := t.TempDir()
			mustGit(t, "", "clone", "--branch", "main", bare, wt)
			mustGit(t, wt, "config", "user.name", "Seed")
			mustGit(t, wt, "config", "user.email", "seed@example.test")
			wf := filepath.Join(wt, ".github", "workflows", "release.yml")
			if err := os.MkdirAll(filepath.Dir(wf), 0o700); err != nil {
				t.Errorf("mkdir workflow: %v", err)
				return
			}
			if err := os.WriteFile(wf, []byte("name: release\n"), 0o600); err != nil {
				t.Errorf("write workflow: %v", err)
				return
			}
			if err := os.WriteFile(filepath.Join(wt, "README.md"), []byte("main\n"), 0o600); err != nil {
				t.Errorf("write main README: %v", err)
				return
			}
			mustGit(t, wt, "add", ".github/workflows/release.yml", "README.md")
			mustGit(t, wt, "commit", "-m", "conflict and workflow on main")
			mustGit(t, bare, "fetch", wt, "HEAD:refs/heads/main")

			cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
			select {
			case msg := <-cs.sentCh:
				gotConflict <- msg
				if err := os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("resolved\n"), 0o600); err != nil {
					t.Errorf("resolve README: %v", err)
					return
				}
				cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
			case <-cs.finishCh:
			case <-cs.stopCh:
			}
			<-cs.finishCh
			cs.res = program.Result{Outcome: program.Done}
		})
		select {
		case msg := <-gotConflict:
			if !strings.Contains(msg, "README.md") {
				t.Fatalf("expected README.md in conflict prompt, got %q", msg)
			}
		default:
			t.Fatalf("expected conflict prompt after merging main; end=%+v", end)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone after conflict resolution, got %+v", end)
		}
		if pushes != 2 {
			t.Fatalf("expected 2 push attempts (reject + resolved merge push), got %d", pushes)
		}
		out, err := exec.Command("git", "-C", bare, "show", "refs/heads/kura/kur-376:README.md").Output()
		if err != nil || string(out) != "resolved\n" {
			t.Fatalf("expected resolved README on remote, err=%v out=%q", err, out)
		}
	})
}

func commitFileOnRef(t *testing.T, bare, baseRef, targetRef, rel, body, msg string) string {
	t.Helper()
	wt := t.TempDir()
	mustGit(t, "", "clone", "--branch", baseRef, bare, wt)
	mustGit(t, wt, "config", "user.name", "Seed")
	mustGit(t, wt, "config", "user.email", "seed@example.test")
	p := filepath.Join(wt, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "add", rel)
	mustGit(t, wt, "commit", "-m", msg)
	mustGit(t, bare, "fetch", wt, "HEAD:"+targetRef)
	out, err := exec.Command("git", "-C", bare, "rev-parse", targetRef).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestSyncPushRejectionHandling(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("shell hook test uses unix shell")
	}

	readPushCount := func(t *testing.T, countPath string) int {
		t.Helper()
		b, err := os.ReadFile(countPath)
		if err != nil {
			t.Fatalf("read push count: %v", err)
		}
		return len(strings.Fields(string(b)))
	}

	collectSteps := func(fs *fakeServer) []Step {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		var out []Step
		for _, batch := range fs.steps {
			out = append(out, batch.Steps...)
		}
		return out
	}

	hasStep := func(steps []Step, title, substr string) bool {
		for _, st := range steps {
			if st.Title == title && (substr == "" || strings.Contains(st.Body, substr)) {
				return true
			}
		}
		return false
	}

	waitStep := func(t *testing.T, stepCh <-chan StepsRequest, doneCh, stopCh <-chan struct{}, match func(Step) bool) bool {
		t.Helper()
		for {
			select {
			case batch := <-stepCh:
				for _, st := range batch.Steps {
					if match(st) {
						return true
					}
				}
			case <-doneCh:
				t.Errorf("session finished before expected step")
				return false
			case <-stopCh:
				t.Errorf("session stopped before expected step")
				return false
			}
		}
	}

	t.Run("pending_sync_fetch_fails_once", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_syncfail")
		realCloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/wf-sync-fetch")
		parsedURL, err := url.Parse(realCloneURL)
		if err != nil {
			t.Fatal(err)
		}
		rp := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: parsedURL.Scheme, Host: parsedURL.Host})
		var failNextFetch atomic.Bool
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Query().Get("service") == "git-upload-pack" && failNextFetch.CompareAndSwap(true, false) {
				http.Error(w, "temporary fetch failure", http.StatusInternalServerError)
				return
			}
			rp.ServeHTTP(w, req)
		}))
		t.Cleanup(proxy.Close)
		cloneURL := proxy.URL + parsedURL.Path

		countPath := filepath.Join(t.TempDir(), "push-count")
		script := fmt.Sprintf(`#!/bin/sh
echo x >> %q
while read old new ref; do
  if git diff --name-only refs/heads/main "$new" | grep -q '^\.github/workflows/release\.yml$'; then
    echo "refusing to allow a GitHub App to create or update workflow release.yml" >&2
    exit 1
  fi
done
`, countPath)
		if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		nextMainOID := commitFileOnRef(t, bare, "main", "refs/heads/next-main", ".github/workflows/release.yml", "name: release\n", "update release workflow")

		var inSession atomic.Bool
		fs.gitHook = func(req GitTokenRequest) {
			if req.For == "read" && inSession.CompareAndSwap(true, false) {
				failNextFetch.Store(true)
			}
		}

		var r *Runner
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-syncfail"), sentCh: make(chan string, 4)}
				go func() {
					defer close(cs.events)
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("ok\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", nextMainOID).CombinedOutput(); err != nil {
						t.Errorf("update-ref main: %v: %s", err, out)
						return
					}
					inSession.Store(true)
					if rj := r.findActiveJobForIssue("i1", "KUR-376"); rj != nil {
						rj.requestTargetSync("main", nextMainOID)
					} else {
						t.Errorf("active job not found")
						return
					}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-syncfail", Attempt: 1, Key: "ksf", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-376", Title: "Sync fetch fail"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/wf-sync-fetch", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-376"},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_syncfail", Name: "r"},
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
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone || end.HeadSHA == "" {
			t.Fatalf("expected OutcomeDone after merge retry, got %+v", end)
		}
		if pushes := readPushCount(t, countPath); pushes != 3 {
			t.Fatalf("expected 3 pushes (deferred reject, sync-skipped reject, merged retry), got %d", pushes)
		}
		steps := collectSteps(fs)
		if !hasStep(steps, "Sync skipped", "500") {
			t.Fatalf("expected Sync skipped step from fetch 500, got %+v", steps)
		}
		if !hasStep(steps, "Push deferred", "will merge main at job end") {
			t.Fatalf("expected Push deferred step, got %+v", steps)
		}
		if !hasStep(steps, "Push rejected (workflows); merging main", "") {
			t.Fatalf("expected merge retry step, got %+v", steps)
		}
		for _, want := range []string{"work.txt", ".github/workflows/release.yml"} {
			if out, err := exec.Command("git", "-C", bare, "show", "refs/heads/kura/kur-376:"+want).Output(); err != nil || len(out) == 0 {
				t.Fatalf("expected %s on remote branch, err=%v out=%q", want, err, out)
			}
		}
	})

	t.Run("pending_sync_fetch_fails_once_conflict", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_syncfailconf")
		realCloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/wf-sync-fetch-conf")
		parsedURL, err := url.Parse(realCloneURL)
		if err != nil {
			t.Fatal(err)
		}
		rp := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: parsedURL.Scheme, Host: parsedURL.Host})
		var failNextFetch atomic.Bool
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Query().Get("service") == "git-upload-pack" && failNextFetch.CompareAndSwap(true, false) {
				http.Error(w, "temporary fetch failure", http.StatusInternalServerError)
				return
			}
			rp.ServeHTTP(w, req)
		}))
		t.Cleanup(proxy.Close)
		cloneURL := proxy.URL + parsedURL.Path

		countPath := filepath.Join(t.TempDir(), "push-count")
		script := fmt.Sprintf(`#!/bin/sh
echo x >> %q
while read old new ref; do
  if git diff --name-only refs/heads/main "$new" | grep -q '^\.github/workflows/release\.yml$'; then
    echo "refusing to allow a GitHub App to create or update workflow release.yml" >&2
    exit 1
  fi
done
`, countPath)
		if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		wt := t.TempDir()
		mustGit(t, "", "clone", "--branch", "main", bare, wt)
		mustGit(t, wt, "config", "user.name", "Seed")
		mustGit(t, wt, "config", "user.email", "seed@example.test")
		wf := filepath.Join(wt, ".github", "workflows", "release.yml")
		if err := os.MkdirAll(filepath.Dir(wf), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wf, []byte("name: release\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wt, "README.md"), []byte("main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(t, wt, "add", ".github/workflows/release.yml", "README.md")
		mustGit(t, wt, "commit", "-m", "conflict and workflow on main")
		mustGit(t, bare, "fetch", wt, "HEAD:refs/heads/next-main")
		oidOut, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/next-main").Output()
		if err != nil {
			t.Fatal(err)
		}
		nextMainOID := strings.TrimSpace(string(oidOut))

		var inSession atomic.Bool
		fs.gitHook = func(req GitTokenRequest) {
			if req.For == "read" && inSession.CompareAndSwap(true, false) {
				failNextFetch.Store(true)
			}
		}

		gotConflict := make(chan string, 1)
		var r *Runner
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-syncfailconf"), sentCh: make(chan string, 4)}
				go func() {
					defer close(cs.events)
					if err := os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("branch\n"), 0o600); err != nil {
						t.Errorf("write branch README: %v", err)
						return
					}
					if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", nextMainOID).CombinedOutput(); err != nil {
						t.Errorf("update-ref main: %v: %s", err, out)
						return
					}
					inSession.Store(true)
					if rj := r.findActiveJobForIssue("i1", "KUR-376"); rj != nil {
						rj.requestTargetSync("main", nextMainOID)
					} else {
						t.Errorf("active job not found")
						return
					}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						gotConflict <- msg
						if err := os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("resolved\n"), 0o600); err != nil {
							t.Errorf("resolve README: %v", err)
							return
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

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-syncfailconf", Attempt: 1, Key: "ksfc", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-376", Title: "Sync fetch fail conflict"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/wf-sync-fetch-conf", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-376"},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_syncfailconf", Name: "r"},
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
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		select {
		case msg := <-gotConflict:
			if !strings.Contains(msg, "README.md") {
				t.Fatalf("expected README.md in conflict prompt, got %q", msg)
			}
		default:
			t.Fatalf("expected conflict prompt after fetch-failed sync retry merged main; end=%+v", end)
		}
		if end.Outcome != OutcomeDone || end.HeadSHA == "" {
			t.Fatalf("expected OutcomeDone after conflict resolution, got %+v", end)
		}
		if pushes := readPushCount(t, countPath); pushes != 3 {
			t.Fatalf("expected 3 pushes (deferred reject, sync-skipped reject, resolved merge push), got %d", pushes)
		}
		steps := collectSteps(fs)
		if !hasStep(steps, "Sync skipped", "500") {
			t.Fatalf("expected Sync skipped step from fetch 500, got %+v", steps)
		}
		if !hasStep(steps, "Push deferred", "will merge main at job end") {
			t.Fatalf("expected Push deferred step, got %+v", steps)
		}
		if !hasStep(steps, "Push rejected (workflows); merging main", "") {
			t.Fatalf("expected merge retry step, got %+v", steps)
		}
		if !hasStep(steps, "Conflict turn started", "README.md") {
			t.Fatalf("expected Conflict turn started step, got %+v", steps)
		}
		out, err := exec.Command("git", "-C", bare, "show", "refs/heads/kura/kur-376:README.md").Output()
		if err != nil || string(out) != "resolved\n" {
			t.Fatalf("expected resolved README on remote, err=%v out=%q", err, out)
		}
		if out, err := exec.Command("git", "-C", bare, "show", "refs/heads/kura/kur-376:.github/workflows/release.yml").Output(); err != nil || len(out) == 0 {
			t.Fatalf("expected .github/workflows/release.yml on remote branch, err=%v out=%q", err, out)
		}
	})

	t.Run("non_final_sync_defers_workflow_rejection", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_syncdefer")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/wf-sync-defer")
		countPath := filepath.Join(t.TempDir(), "push-count")
		script := fmt.Sprintf(`#!/bin/sh
echo x >> %q
while read old new ref; do
  if git diff --name-only refs/heads/main "$new" | grep -q '^\.github/workflows/release\.yml$'; then
    echo "refusing to allow a GitHub App to create or update workflow release.yml" >&2
    exit 1
  fi
done
`, countPath)
		if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		otherOID := commitFileOnRef(t, bare, "main", "refs/heads/other", "other.txt", "from other\n", "other branch commit")
		nextMainOID := commitFileOnRef(t, bare, "main", "refs/heads/next-main", ".github/workflows/release.yml", "name: release\n", "update release workflow")

		var pushReqs atomic.Int32
		fs.gitHook = func(req GitTokenRequest) {
			if req.For == "push" && pushReqs.Add(1) == 2 {
				if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", nextMainOID).CombinedOutput(); err != nil {
					t.Errorf("update-ref main: %v: %s", err, out)
				}
			}
		}

		var r *Runner
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-syncdefer"), sentCh: make(chan string, 4)}
				go func() {
					defer close(cs.events)
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("before\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					if rj := r.findActiveJobForIssue("i1", "KUR-376"); rj != nil {
						rj.requestTargetSync("other", otherOID)
					} else {
						t.Errorf("active job not found")
						return
					}
					cs.events <- program.Event{Kind: program.Turn, More: true, At: time.UnixMilli(1)}
					if !waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Title == "Push deferred" && strings.Contains(st.Body, "will merge main at job end")
					}) {
						return
					}
					if err := os.WriteFile(filepath.Join(spec.Dir, "after-defer.txt"), []byte("after\n"), 0o600); err != nil {
						t.Errorf("write after-defer.txt: %v", err)
						return
					}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(2)}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-syncdefer", Attempt: 1, Key: "ksd", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-376", Title: "Sync defer"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/wf-sync-defer", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-376"},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_syncdefer", Name: "r"},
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
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone || end.HeadSHA == "" {
			t.Fatalf("expected OutcomeDone after deferred workflow push merged main, got %+v", end)
		}
		if pushes := readPushCount(t, countPath); pushes != 4 {
			t.Fatalf("expected 4 pushes (initial, deferred reject, final reject, merged retry), got %d", pushes)
		}
		steps := collectSteps(fs)
		if !hasStep(steps, "Push deferred", "will merge main at job end") {
			t.Fatalf("expected Push deferred step, got %+v", steps)
		}
		if !hasStep(steps, "Push rejected (workflows); merging main", "") {
			t.Fatalf("expected merge retry step, got %+v", steps)
		}
		for _, want := range []string{"work.txt", "other.txt", "after-defer.txt", ".github/workflows/release.yml"} {
			if out, err := exec.Command("git", "-C", bare, "show", "refs/heads/kura/kur-376:"+want).Output(); err != nil || len(out) == 0 {
				t.Fatalf("expected %s on remote branch, err=%v out=%q", want, err, out)
			}
		}
	})

	t.Run("non_final_sync_rejected_commits_late_file", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_synclate")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/sync-late-file")
		countPath := filepath.Join(t.TempDir(), "push-count")
		rejectFlag := filepath.Join(t.TempDir(), "reject-now")
		script := fmt.Sprintf(`#!/bin/sh
echo x >> %q
if [ -f %q ]; then
  echo "blocked by hook policy" >&2
  exit 1
fi
`, countPath, rejectFlag)
		if err := os.WriteFile(filepath.Join(bare, "hooks", "pre-receive"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		otherOID := commitFileOnRef(t, bare, "main", "refs/heads/other", "other.txt", "from other\n", "other branch commit")

		var pushReqs atomic.Int32
		fs.gitHook = func(req GitTokenRequest) {
			if req.For == "push" && pushReqs.Add(1) == 2 {
				if err := os.WriteFile(rejectFlag, []byte("1"), 0o600); err != nil {
					t.Errorf("write reject flag: %v", err)
				}
			}
		}

		var r *Runner
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-synclate"), sentCh: make(chan string, 4)}
				go func() {
					defer close(cs.events)
					if err := os.WriteFile(filepath.Join(spec.Dir, "before.txt"), []byte("before\n"), 0o600); err != nil {
						t.Errorf("write before.txt: %v", err)
						return
					}
					if rj := r.findActiveJobForIssue("i1", "KUR-376"); rj != nil {
						rj.requestTargetSync("other", otherOID)
					} else {
						t.Errorf("active job not found")
						return
					}
					cs.events <- program.Event{Kind: program.Turn, More: true, At: time.UnixMilli(1)}
					<-cs.finishCh
					if err := os.WriteFile(filepath.Join(spec.Dir, "after.txt"), []byte("written after refusal\n"), 0o600); err != nil {
						t.Errorf("write after.txt: %v", err)
						return
					}
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var sent atomic.Bool
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-synclate", Attempt: 1, Key: "ksl", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-376", Title: "Sync late file"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/sync-late-file", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-376"},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_synclate", Name: "r"},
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
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeFailed || !strings.Contains(end.Detail, "blocked by hook policy") {
			t.Fatalf("expected OutcomeFailed with hook policy reason, got %+v", end)
		}
		if pushes := readPushCount(t, countPath); pushes != 2 {
			t.Fatalf("expected 2 pushes (no duplicate push after refusal), got %d", pushes)
		}
		paths, err := r.repo.ChangedPathsFor(context.Background(), "acme/sync-late-file", "i1", "KUR-376", "kura/kur-376", "main", "", nil)
		if err != nil {
			t.Fatalf("ChangedPathsFor: %v", err)
		}
		for _, want := range []string{"before.txt", "other.txt", "after.txt"} {
			if !slices.Contains(paths, want) {
				t.Fatalf("expected %s committed on runner branch, got %v", want, paths)
			}
		}
		if err := exec.Command("git", "-C", bare, "cat-file", "-e", "refs/heads/kura/kur-376:after.txt").Run(); err == nil {
			t.Fatal("expected after.txt to stay unpushed on the runner")
		}
	})
}

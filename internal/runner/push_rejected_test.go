package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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

package runner

import (
	"bytes"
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

func setupDisappearingBranchRemote(t *testing.T, branch, token string) (string, *httptest.Server, *atomic.Int32) {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "acme", "merged-start.git")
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
	mustGit(t, seed, "checkout", "-b", branch)
	if err := os.WriteFile(filepath.Join(seed, "fix.go"), []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "fix.go")
	mustGit(t, seed, "commit", "-m", "fix")
	mustGit(t, seed, "push", bare, "HEAD:refs/heads/"+branch)

	var infoRefs atomic.Int32
	gitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "x-access-token" || p != token {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "unauth", http.StatusUnauthorized)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case strings.HasSuffix(rel, ".git/info/refs"):
			if infoRefs.Add(1) == 2 {
				mustGit(t, bare, "update-ref", "-d", "refs/heads/"+branch)
			}
			service := r.URL.Query().Get("service")
			sub := strings.TrimPrefix(service, "git-")
			out, err := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", "--advertise-refs", bare).Output()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
			hdr := "# service=" + service + "\n"
			fmt.Fprintf(w, "%04x%s0000", len(hdr)+4, hdr)
			_, _ = w.Write(out)
		case strings.HasSuffix(rel, ".git/git-upload-pack"):
			cmd := exec.CommandContext(r.Context(), "git", "upload-pack", "--stateless-rpc", bare)
			cmd.Stdin = r.Body
			var out, errBuf bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &errBuf
			if err := cmd.Run(); err != nil {
				http.Error(w, errBuf.String(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
			_, _ = w.Write(out.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gitSrv.Close)
	return gitSrv.URL + "/acme/merged-start.git", gitSrv, &infoRefs
}

func runDisappearingBranchJob(t *testing.T, reason string, pushMerged bool) (EndRequest, int32, int32, int, int, []StepsRequest, string) {
	t.Helper()
	fs := newFakeServer(t, "kura_runner_delmerged")
	fs.gitPushMerged = pushMerged
	const issueID, branch = "01a2b58a-aa4e-772f-bb16-a1b6816702fe", "kura/a1b6816702fe"
	cloneURL, _, infoRefs := setupDisappearingBranchRemote(t, branch, fs.gitToken)

	var progStarts atomic.Int32
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, _ program.Spec) (*fakeSession, error) {
			progStarts.Add(1)
			sess := newFakeSession("started")
			sess.res = program.Result{Outcome: program.Done}
			sess.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(10)}
			go func() {
				select {
				case <-sess.finishCh:
				case <-sess.stopCh:
				}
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
					ID: "job-del-" + reason, Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Reason:  reason,
					Issue:   JobIssue{ID: issueID, Key: "KUR-292", Title: "Deleted between list and fetch"},
					Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Repo: &JobRepo{
						Name: "acme/merged-start", CloneURL: cloneURL,
						DefaultBranch: "main", Branch: branch, ExpectNewBranch: false,
					},
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	runnerDir := t.TempDir()
	r, err := New(Options{
		Dir: runnerDir, Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_delmerged", Name: "r"},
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

	fs.mu.Lock()
	var readReqs, pushReqs int
	for _, g := range fs.gitReqs {
		if g.For == "read" {
			readReqs++
		} else if g.For == "push" {
			pushReqs++
		}
	}
	stepBatches := append([]StepsRequest(nil), fs.steps...)
	fs.mu.Unlock()
	return end, progStarts.Load(), infoRefs.Load(), readReqs, pushReqs, stepBatches, runnerDir
}

func TestPrepareRepoSkipsStartWhenDeletedBranchIsMerged(t *testing.T) {
	t.Run("merged_write_job_skips_start", func(t *testing.T) {
		end, starts, infoRefs, readReqs, pushReqs, stepBatches, _ := runDisappearingBranchJob(t, "assigned", true)
		if starts != 0 {
			t.Fatalf("expected agent program not to start for merged branch, started %d times", starts)
		}
		if end.Outcome != OutcomeStopped {
			t.Fatalf("expected OutcomeStopped when branch was merged, got %+v", end)
		}
		if !strings.Contains(end.Detail, "already merged") {
			t.Fatalf("expected detail to mention already merged, got %q", end.Detail)
		}
		if infoRefs != 4 {
			t.Fatalf("expected 4 info/refs calls (list, failed fetch, relist, fetch default), got %d", infoRefs)
		}
		if readReqs != 1 || pushReqs != 1 {
			t.Fatalf("expected 1 read and 1 push token request, got read=%d push=%d", readReqs, pushReqs)
		}
		for _, b := range stepBatches {
			for _, st := range b.Steps {
				if st.Title == "Repository setup failed" {
					t.Fatalf("unexpected Repository setup failed step: %+v", st)
				}
			}
		}
	})

	t.Run("unmerged_write_job_still_starts", func(t *testing.T) {
		end, starts, infoRefs, readReqs, pushReqs, stepBatches, _ := runDisappearingBranchJob(t, "assigned", false)
		if starts != 1 {
			t.Fatalf("expected agent program to start when branch disappeared without merge, started %d times (end=%+v)", starts, end)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone when push token granted, got %+v", end)
		}
		if infoRefs != 4 {
			t.Fatalf("expected 4 info/refs calls (list, failed fetch, relist, fetch default), got %d", infoRefs)
		}
		if readReqs != 1 || pushReqs != 1 {
			t.Fatalf("expected 1 read and 1 push token request, got read=%d push=%d", readReqs, pushReqs)
		}
		for _, b := range stepBatches {
			for _, st := range b.Steps {
				if st.Title == "Repository setup failed" {
					t.Fatalf("unexpected Repository setup failed step: %+v", st)
				}
			}
		}
	})

	t.Run("review_job_stops_without_starting_or_creating_branch", func(t *testing.T) {
		end, starts, infoRefs, readReqs, pushReqs, stepBatches, runnerDir := runDisappearingBranchJob(t, "review", true)
		if starts != 0 {
			t.Fatalf("expected review program not to start when branch disappeared, started %d times", starts)
		}
		if end.Outcome != OutcomeStopped {
			t.Fatalf("expected OutcomeStopped for review job with disappeared branch, got %+v", end)
		}
		if !strings.Contains(end.Detail, "disappeared before fetch") {
			t.Fatalf("expected detail to mention disappeared before fetch, got %q", end.Detail)
		}
		if infoRefs != 4 {
			t.Fatalf("expected 4 info/refs calls (list, failed fetch, relist, fetch default), got %d", infoRefs)
		}
		if readReqs != 1 || pushReqs != 0 {
			t.Fatalf("expected 1 read and 0 push token requests for review job, got read=%d push=%d", readReqs, pushReqs)
		}
		bareDir := filepath.Join(runnerDir, "repos", "acme", "merged-start.git")
		if err := exec.Command("git", "--git-dir", bareDir, "show-ref", "--verify", "--quiet", "refs/remotes/origin/main").Run(); err != nil {
			t.Fatalf("expected bare repo %s with origin/main to exist: %v", bareDir, err)
		}
		if err := exec.Command("git", "--git-dir", bareDir, "show-ref", "--verify", "--quiet", "refs/heads/kura/a1b6816702fe").Run(); err == nil {
			t.Fatalf("expected review job not to create local branch ref in %s", bareDir)
		}
		for _, b := range stepBatches {
			for _, st := range b.Steps {
				if st.Title == "Repository setup failed" {
					t.Fatalf("unexpected Repository setup failed step: %+v", st)
				}
			}
		}
	})
}

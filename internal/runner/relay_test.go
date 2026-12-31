package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

// passOn makes the server hand out an address of its own for pushes, as it does for the
// repository repoName, and pass them on to cloneURL. The first away requests of git there
// are answered as by a server that restarts.
func passOn(t *testing.T, fs *fakeServer, cloneURL, repoName string, away int32) *atomic.Int32 {
	t.Helper()
	target, err := url.Parse(cloneURL)
	if err != nil {
		t.Fatal(err)
	}
	repository := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: target.Scheme, Host: target.Host})
	left := new(atomic.Int32)
	left.Store(away)
	base := fs.srv.Config.Handler
	fs.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, relayed := strings.CutPrefix(r.URL.Path, "/api/v1/runner/relay")
		switch {
		case relayed:
			if _, password, ok := r.BasicAuth(); !ok || password != fs.token {
				w.Header().Set("WWW-Authenticate", `Basic realm="Kura"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if left.Add(-1) >= 0 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			r.URL.Path, r.URL.RawPath = target.Path+rest, ""
			r.SetBasicAuth("x-access-token", fs.gitToken)
			repository.ServeHTTP(w, r)
		case strings.HasSuffix(r.URL.Path, "/git"):
			var req GitTokenRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			answer := GitTokenResponse{Token: fs.gitToken, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
			if req.For != "read" {
				answer.PushPath, answer.Repo = "/relay", repoName
			}
			_ = json.NewEncoder(w).Encode(answer)
		default:
			base.ServeHTTP(w, r)
		}
	})
	return left
}

func TestPushThroughServer(t *testing.T) {
	const (
		tok      = "kura_runner_relay"
		repoName = "acme/relayed"
		branch   = "kura/kur-20"
		issueKey = "KUR-20"
	)
	newJob := func(fs *fakeServer, id, cloneURL string) Job {
		return Job{
			ID: id, Attempt: 1, Key: "k-" + id, MCPURL: fs.srv.URL + "/mcp", Reason: "comment",
			Issue:   JobIssue{ID: "i-relay", Key: issueKey, Title: "Push through the server"},
			Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
			Program: program.Codex,
			Repo:    &JobRepo{Name: repoName, CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
		}
	}
	write := func(t *testing.T) func(string) {
		return func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, "agent.txt"), []byte("work\n"), 0o600); err != nil {
				t.Errorf("write: %v", err)
			}
		}
	}
	head := func(t *testing.T, bare string) string {
		return strings.TrimSpace(gitOut(t, bare, "rev-parse", "refs/heads/"+branch))
	}

	t.Run("a job repeats a push while the server is away", func(t *testing.T) {
		fs := newFakeServer(t, tok)
		cloneURL, bare, before := setupPushHeadRemote(t, fs.gitToken, repoName, branch)
		away := passOn(t, fs, cloneURL, repoName, 2)
		end, _ := runOnePushHeadJob(t, fs, t.TempDir(), newJob(fs, "job-away", cloneURL), write(t), false)
		if now := head(t, bare); end.Outcome != OutcomeDone || now == before || end.PushedHeadSHA != now || away.Load() >= 0 {
			t.Fatalf("end %+v, the repository has %s, %d refusals left", end, now, away.Load())
		}
	})

	t.Run("a worktree goes to its own repository only", func(t *testing.T) {
		runnerDir := t.TempDir()
		fs := newFakeServer(t, tok)
		cloneURL, bare, before := setupPushHeadRemote(t, fs.gitToken, repoName, branch)
		base := fs.srv.Config.Handler
		fs.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req GitTokenRequest
			if strings.HasSuffix(r.URL.Path, "/git") {
				_ = json.NewDecoder(r.Body).Decode(&req)
				if req.For == "push" {
					fs.writeProblem(w, http.StatusBadRequest, "invalid", "no push for this job")
					return
				}
				_ = json.NewEncoder(w).Encode(GitTokenResponse{Token: fs.gitToken, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
				return
			}
			base.ServeHTTP(w, r)
		})
		runOnePushHeadJob(t, fs, runnerDir, newJob(fs, "job-left", cloneURL), write(t), false)

		// action runs a push of the worktree at a server that names the repository repo.
		action := func(repo string) WorktreeActionResult {
			t.Helper()
			fs := newFakeServer(t, tok)
			passOn(t, fs, cloneURL, repo, 1)
			results := make(chan WorktreeActionResult, 1)
			base := fs.srv.Config.Handler
			fs.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/runner/worktrees/wa-1/result" {
					var res WorktreeActionResult
					_ = json.NewDecoder(r.Body).Decode(&res)
					results <- res
					_, _ = w.Write([]byte("{}"))
					return
				}
				base.ServeHTTP(w, r)
			})
			var polls atomic.Int32
			fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
				if polls.Add(1) == 1 {
					_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 1, WorktreeActions: []WorktreeAction{
						{ID: "wa-1", IssueKey: issueKey, Branch: branch, Commits: 1, Action: "push"},
					}})
					return true
				}
				<-r.Context().Done()
				return true
			}
			runner, err := New(Options{
				Dir: runnerDir, Config: Config{ServerURL: fs.srv.URL, Token: fs.token, Name: "r"},
				Programs:       map[string]program.Program{program.Codex: &fakeProgram{name: program.Codex}},
				StepFlushDelay: time.Millisecond, InitialBackoff: time.Millisecond, IdlePollPause: time.Millisecond,
				Sleep:  func(context.Context, time.Duration) error { return nil },
				Jitter: func(d time.Duration) time.Duration { return d },
			})
			if err != nil {
				t.Fatal(err)
			}
			runner.worktreeCloneURL = func(string) string { return cloneURL }
			steadyPolls(runner)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- runner.Run(ctx) }()
			res := <-results
			fs.atEnd(cancel)()
			if err := <-done; err != nil {
				t.Fatalf("Run: %v", err)
			}
			return res
		}

		if res := action("acme/another"); res.OK || res.Detail != otherRepoDetail || head(t, bare) != before {
			t.Fatalf("a push for another repository: %+v, the repository has %s", res, head(t, bare))
		}
		if res := action(repoName); !res.OK || head(t, bare) != res.HeadSHA || res.HeadSHA == before {
			t.Fatalf("a push for the own repository: %+v, the repository has %s", res, head(t, bare))
		}
	})
}

package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

func TestJobReportsPermissionRefusalOnCleanEmptyEnd(t *testing.T) {
	runCaseWith := func(t *testing.T, withRepo bool, reason string, mergeDefault bool, emit func(sess *captureSendSession, spec program.Spec)) EndRequest {
		t.Helper()
		fs := newFakeServer(t, "kura_runner_perm")
		var repoSpec *JobRepo
		if withRepo {
			cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/perm")
			// Seed an existing remote job branch so RemoteOID is non-empty when the job begins.
			wt := t.TempDir()
			mustGit(t, "", "clone", "--branch", "main", bare, wt)
			mustGit(t, wt, "config", "user.name", "Seed")
			mustGit(t, wt, "config", "user.email", "seed@example.test")
			if err := os.WriteFile(filepath.Join(wt, "existing.txt"), []byte("seed\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			mustGit(t, wt, "add", "existing.txt")
			mustGit(t, wt, "commit", "-m", "seed branch")
			mustGit(t, wt, "push", bare, "HEAD:refs/heads/kura/kur-527")
			if mergeDefault {
				mustGit(t, wt, "checkout", "main")
				if err := os.WriteFile(filepath.Join(wt, "main-ahead.txt"), []byte("main\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				mustGit(t, wt, "add", "main-ahead.txt")
				mustGit(t, wt, "commit", "-m", "advance main")
				mustGit(t, wt, "push", bare, "HEAD:refs/heads/main")
			}
			priv := true
			repoSpec = &JobRepo{
				Name:          "acme/perm",
				CloneURL:      cloneURL,
				DefaultBranch: "main",
				Branch:        "kura/kur-527",
				Private:       &priv,
				MergeDefault:  mergeDefault,
			}
		}
		var sent atomic.Bool
		fs.mu.Lock()
		fs.pollHook = func(w http.ResponseWriter, _ *http.Request, _ PollRequest) bool {
			if sent.CompareAndSwap(false, true) {
				_ = json.NewEncoder(w).Encode(PollResponse{
					MaxJobs: 1,
					Jobs: []Job{{
						ID:      "job-perm",
						Attempt: 1,
						Reason:  reason,
						Key:     "kura_key_perm",
						MCPURL:  fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "NOVA-27", Title: "Permission stop"},
						Project: JobProject{ID: "p1", Key: "KUR", Rights: "pull_request", Internet: InternetOff},
						Agent:   JobAgent{ID: "a1", Name: "Bot"},
						Program: program.Antigravity,
						Prompt:  "do work",
						Minutes: 5,
						Repo:    repoSpec,
					}},
				})
				return true
			}
			return false
		}
		fs.mu.Unlock()

		prog := &wrapSessionProgram{
			name: program.Antigravity,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-perm"), sentCh: make(chan string, 2)}
				cs.res = program.Result{Outcome: program.Done}
				go func() {
					defer close(cs.events)
					emit(cs, spec)
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(10)}
				}()
				return cs, nil
			},
		}

		r, err := New(Options{
			Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_perm"},
			Dir:            t.TempDir(),
			Programs:       map[string]program.Program{program.Antigravity: prog},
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
		return end
	}
	runCase := func(t *testing.T, withRepo bool, emit func(sess *captureSendSession, spec program.Spec)) EndRequest {
		t.Helper()
		return runCaseWith(t, withRepo, "agent_message", false, emit)
	}

	t.Run("program refusal then clean end on existing branch", func(t *testing.T) {
		end := runCase(t, true, func(cs *captureSendSession, _ program.Spec) {
			cs.events <- program.Event{
				Kind:   program.ToolResult,
				Title:  "read_file",
				Body:   "permission check failed: user denied permission",
				Failed: true,
				At:     time.UnixMilli(1),
			}
			cs.events <- program.Event{
				Kind: program.Text,
				Body: "Stopped.",
				At:   time.UnixMilli(2),
			}
		})
		if end.Outcome != OutcomeDone || !strings.HasPrefix(end.Detail, permissionRefusedPrefix) || !strings.Contains(end.Detail, "read_file") {
			t.Fatalf("expected OutcomeDone with Permission refused detail, got %+v", end)
		}
	})

	t.Run("runner notice refusal preserved over generic tool denial", func(t *testing.T) {
		end := runCase(t, false, func(cs *captureSendSession, _ program.Spec) {
			cs.events <- program.Event{
				Kind:   program.Notice,
				Title:  program.PermissionRefusedTitle,
				Body:   "read_file: /etc/passwd",
				Failed: true,
				At:     time.UnixMilli(1),
			}
			cs.events <- program.Event{
				Kind:   program.ToolResult,
				Title:  "read_file",
				Body:   "permission check failed: user denied permission",
				Failed: true,
				At:     time.UnixMilli(2),
			}
		})
		if end.Outcome != OutcomeDone || end.Detail != "Permission refused: read_file: /etc/passwd" {
			t.Fatalf("expected notice summary preserved, got %+v", end)
		}
	})

	t.Run("later succeeding tool result clears refusal", func(t *testing.T) {
		end := runCase(t, false, func(cs *captureSendSession, _ program.Spec) {
			cs.events <- program.Event{
				Kind:   program.ToolResult,
				Title:  "read_file",
				Body:   "permission check failed: user denied permission",
				Failed: true,
				At:     time.UnixMilli(1),
			}
			cs.events <- program.Event{
				Kind:  program.ToolResult,
				Title: "read_file",
				Body:  "ok",
				At:    time.UnixMilli(2),
			}
		})
		if end.Outcome != OutcomeDone || strings.HasPrefix(end.Detail, permissionRefusedPrefix) {
			t.Fatalf("expected refusal cleared after succeeding tool, got %+v", end)
		}
	})

	t.Run("code change clears refusal detail", func(t *testing.T) {
		end := runCase(t, true, func(cs *captureSendSession, spec program.Spec) {
			cs.events <- program.Event{
				Kind:   program.ToolResult,
				Title:  "read_file",
				Body:   "permission check failed: user denied permission",
				Failed: true,
				At:     time.UnixMilli(1),
			}
			if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("change\n"), 0o600); err != nil {
				t.Errorf("write: %v", err)
			}
			cs.events <- program.Event{Kind: program.Text, Body: "Commit: feat: add work file\n", At: time.UnixMilli(2)}
		})
		if end.Outcome != OutcomeDone || strings.HasPrefix(end.Detail, permissionRefusedPrefix) {
			t.Fatalf("expected OutcomeDone without permission refusal detail when code changed, got %+v", end)
		}
	})

	t.Run("parallel earlier tool success keeps refusal", func(t *testing.T) {
		end := runCase(t, false, func(cs *captureSendSession, _ program.Spec) {
			cs.events <- program.Event{Kind: program.Tool, Ref: "b", Title: "run_command", At: time.UnixMilli(1)}
			cs.events <- program.Event{Kind: program.Tool, Ref: "a", Title: "read_file", At: time.UnixMilli(2)}
			cs.events <- program.Event{Kind: program.Notice, Title: program.PermissionRefusedTitle, Body: "read_file: /etc/passwd", Failed: true, At: time.UnixMilli(3)}
			cs.events <- program.Event{Kind: program.ToolResult, Ref: "a", Title: "read_file", Body: "permission check failed: user denied permission", Failed: true, At: time.UnixMilli(4)}
			cs.events <- program.Event{Kind: program.ToolResult, Ref: "b", Title: "run_command", Body: "ok", At: time.UnixMilli(5)}
		})
		if end.Outcome != OutcomeDone || end.Detail != "Permission refused: read_file: /etc/passwd" {
			t.Fatalf("expected refusal kept after earlier parallel tool succeeded, got %+v", end)
		}
	})

	t.Run("parallel earlier tool non-refusal error keeps refusal", func(t *testing.T) {
		end := runCase(t, false, func(cs *captureSendSession, _ program.Spec) {
			cs.events <- program.Event{Kind: program.Tool, Ref: "b", Title: "run_command", At: time.UnixMilli(1)}
			cs.events <- program.Event{Kind: program.Tool, Ref: "a", Title: "read_file", At: time.UnixMilli(2)}
			cs.events <- program.Event{Kind: program.ToolResult, Ref: "a", Title: "read_file", Body: "permission check failed: user denied permission", Failed: true, At: time.UnixMilli(3)}
			cs.events <- program.Event{Kind: program.ToolResult, Ref: "b", Title: "run_command", Body: "exit status 1", Failed: true, At: time.UnixMilli(4)}
		})
		if end.Outcome != OutcomeDone || !strings.HasPrefix(end.Detail, permissionRefusedPrefix) {
			t.Fatalf("expected refusal kept after earlier parallel tool failed, got %+v", end)
		}
	})

	t.Run("later started tool success clears refusal", func(t *testing.T) {
		end := runCase(t, false, func(cs *captureSendSession, _ program.Spec) {
			cs.events <- program.Event{Kind: program.Tool, Ref: "a", Title: "read_file", At: time.UnixMilli(1)}
			cs.events <- program.Event{Kind: program.ToolResult, Ref: "a", Title: "read_file", Body: "permission check failed: user denied permission", Failed: true, At: time.UnixMilli(2)}
			cs.events <- program.Event{Kind: program.Tool, Ref: "c", Title: "run_command", At: time.UnixMilli(3)}
			cs.events <- program.Event{Kind: program.ToolResult, Ref: "c", Title: "run_command", Body: "ok", At: time.UnixMilli(4)}
		})
		if end.Outcome != OutcomeDone || strings.HasPrefix(end.Detail, permissionRefusedPrefix) {
			t.Fatalf("expected refusal cleared after later started tool succeeded, got %+v", end)
		}
	})

	t.Run("later started tool non-refusal error clears refusal", func(t *testing.T) {
		end := runCase(t, false, func(cs *captureSendSession, _ program.Spec) {
			cs.events <- program.Event{Kind: program.Tool, Ref: "a", Title: "read_file", At: time.UnixMilli(1)}
			cs.events <- program.Event{Kind: program.ToolResult, Ref: "a", Title: "read_file", Body: "permission check failed: user denied permission", Failed: true, At: time.UnixMilli(2)}
			cs.events <- program.Event{Kind: program.Tool, Ref: "c", Title: "run_command", At: time.UnixMilli(3)}
			cs.events <- program.Event{Kind: program.ToolResult, Ref: "c", Title: "run_command", Body: "exit status 1", Failed: true, At: time.UnixMilli(4)}
		})
		if end.Outcome != OutcomeDone || strings.HasPrefix(end.Detail, permissionRefusedPrefix) {
			t.Fatalf("expected refusal cleared after later started tool failed without refusal, got %+v", end)
		}
	})

	t.Run("merge default commit does not hide refusal", func(t *testing.T) {
		end := runCaseWith(t, true, "agent_message", true, func(cs *captureSendSession, _ program.Spec) {
			cs.events <- program.Event{
				Kind:   program.ToolResult,
				Ref:    "r1",
				Title:  "read_file",
				Body:   "permission check failed: user denied permission",
				Failed: true,
				At:     time.UnixMilli(1),
			}
		})
		if end.Outcome != OutcomeDone || !strings.HasPrefix(end.Detail, permissionRefusedPrefix) {
			t.Fatalf("expected permission refusal detail despite runner merge commit, got %+v", end)
		}
		if end.CommitsCount != nil && *end.CommitsCount != 0 {
			t.Fatalf("expected runner merge commit excluded from commits_count, got %d", *end.CommitsCount)
		}
	})

	t.Run("conflict job clean merge stays done after refusal", func(t *testing.T) {
		end := runCaseWith(t, true, "conflict", true, func(cs *captureSendSession, _ program.Spec) {
			cs.events <- program.Event{
				Kind:   program.ToolResult,
				Ref:    "r1",
				Title:  "read_file",
				Body:   "permission check failed: user denied permission",
				Failed: true,
				At:     time.UnixMilli(1),
			}
		})
		if end.Outcome != OutcomeDone || strings.HasPrefix(end.Detail, permissionRefusedPrefix) {
			t.Fatalf("expected conflict job whose merge succeeded to stay done, got %+v", end)
		}
	})
}

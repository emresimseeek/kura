package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

func TestTurnEndTargetSyncRaces(t *testing.T) {
	waitStep := func(t *testing.T, stepCh <-chan StepsRequest, doneCh, stopCh <-chan struct{}, match func(Step) bool) {
		t.Helper()
		for {
			select {
			case batch := <-stepCh:
				for _, st := range batch.Steps {
					if match(st) {
						return
					}
				}
			case <-doneCh:
				t.Fatal("session finished before expected step")
			case <-stopCh:
				t.Fatal("session stopped before expected step")
			}
		}
	}

	commitOnMainBranch := func(t *testing.T, bare, targetRef, file, body, msg string) string {
		t.Helper()
		wt := t.TempDir()
		mustGit(t, "", "clone", "--branch", "main", bare, wt)
		mustGit(t, wt, "config", "user.name", "Seed")
		mustGit(t, wt, "config", "user.email", "seed@example.test")
		if err := os.WriteFile(filepath.Join(wt, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(t, wt, "add", file)
		mustGit(t, wt, "commit", "-m", msg)
		mustGit(t, wt, "push", bare, "HEAD:"+targetRef)
		out, err := exec.Command("git", "-C", bare, "rev-parse", targetRef).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}

	assertRemoteFile := func(t *testing.T, bare, branch, path, want string) {
		t.Helper()
		out, err := exec.Command("git", "-C", bare, "show", "refs/heads/"+branch+":"+path).Output()
		if err != nil {
			t.Fatalf("expected %s on %s: %v", path, branch, err)
		}
		if string(out) != want {
			t.Fatalf("%s on %s = %q, want %q", path, branch, string(out), want)
		}
	}

	// Race 1a: default_moved is in j.inbox when program.Turn wins select against j.inboxCh
	// (no conflict open).
	t.Run("default_moved in inbox on turn end", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race1a")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race1a")
		const branch = "kura/kur-90"
		newerMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main", "later-main.txt", "from newer main\n", "newer main commit")

		var r *Runner
		var pushedOnce atomic.Bool
		fs.gitHook = func(req GitTokenRequest) {
			if req.For == "push" && pushedOnce.CompareAndSwap(false, true) {
				if rj := r.findActiveJobForIssue("i1", "KUR-90"); rj != nil {
					select {
					case rj.inboxCh <- struct{}{}:
					default:
					}
				}
			}
		}

		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-race1a"), sentCh: make(chan string, 4)}
				go func() {
					defer close(cs.events)
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
						t.Errorf("update-ref: %v: %s", err, out)
						return
					}
					rj := r.findActiveJobForIssue("i1", "KUR-90")
					if rj == nil {
						t.Error("active job not found")
						return
					}
					// Place the input in inbox without signaling inboxCh yet so Turn is
					// guaranteed to win select while hasInbox() is true and hasPendingTargetSync() is false.
					rj.inboxMu.Lock()
					rj.inbox = append(rj.inbox, InputItem{ID: "in-def", Kind: "default_moved", Text: "default moved"})
					rj.inboxMu.Unlock()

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
						ID: "job-race1a", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-90", Title: "Race 1a"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race1a", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race1a", Name: "r"},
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
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end)
		}
		assertRemoteFile(t, bare, branch, "work.txt", "turn 1\n")
		assertRemoteFile(t, bare, branch, "later-main.txt", "from newer main\n")
	})

	// Race 1b: conflict input is in j.inbox when program.Turn wins select while an
	// unmarked-only conflict is open.
	t.Run("conflict in inbox on turn end with unmarked conflict", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race1b")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race1b")
		const branch = "kura/kur-91"
		seedBinaryConflictRepo(t, bare, branch, map[string]byte{"bin.dat": 'b'})
		newerMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main", "later-main.txt", "from newer main\n", "newer main commit")

		var r *Runner
		gotFollowUp := make(chan string, 1)
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-race1b"), sentCh: make(chan string, 4)}
				go func() {
					defer close(cs.events)
					if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
						t.Errorf("update-ref: %v: %s", err, out)
						return
					}
					rj := r.findActiveJobForIssue("i1", "KUR-91")
					if rj == nil {
						t.Error("active job not found")
						return
					}
					rj.inboxMu.Lock()
					rj.inbox = append(rj.inbox, InputItem{ID: "in-con", Kind: "conflict", Text: "conflict with main"})
					rj.inboxMu.Unlock()

					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepError && st.Title == "Commit failed"
					})
					select {
					case rj.inboxCh <- struct{}{}:
					default:
					}

					select {
					case msg := <-cs.sentCh:
						gotFollowUp <- msg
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
						ID: "job-race1b", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-91", Title: "Race 1b"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race1b", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race1b", Name: "r"},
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
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		followUp := <-gotFollowUp
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(followUp, "bin.dat") {
			t.Fatalf("expected follow-up naming bin.dat, got %q", followUp)
		}
		if end.Outcome != OutcomeDone || end.Detail != "Kept unchanged conflict files: bin.dat" {
			t.Fatalf("unexpected end: %+v", end)
		}
		assertRemoteFile(t, bare, branch, "later-main.txt", "from newer main\n")
	})

	// Race 1c: default_moved is in j.inbox when program.Turn wins select while an
	// unmarked conflict is open and the secret guard blocks the commit.
	t.Run("default_moved in inbox on turn end with conflict and secret", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race1c")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race1c")
		const branch = "kura/kur-92"
		seedBinaryConflictRepo(t, bare, branch, map[string]byte{"bin.dat": 'b'})
		newerMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main", "later-main.txt", "from newer main\n", "newer main commit")

		var r *Runner
		gotRepair := make(chan string, 1)
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-race1c"), sentCh: make(chan string, 4)}
				go func() {
					defer close(cs.events)
					_ = os.WriteFile(filepath.Join(spec.Dir, "bin.dat"), []byte{0x00, 0x09, 'r'}, 0o600)
					_ = os.WriteFile(filepath.Join(spec.Dir, ".env"), []byte("APP_MODE=test\n"), 0o600)
					if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
						t.Errorf("update-ref: %v: %s", err, out)
						return
					}
					rj := r.findActiveJobForIssue("i1", "KUR-92")
					if rj == nil {
						t.Error("active job not found")
						return
					}
					rj.inboxMu.Lock()
					rj.inbox = append(rj.inbox, InputItem{ID: "in-def", Kind: "default_moved", Text: "default moved"})
					rj.inboxMu.Unlock()

					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepError && st.Title == "Secret guard blocked commit"
					})
					select {
					case rj.inboxCh <- struct{}{}:
					default:
					}

					select {
					case msg := <-cs.sentCh:
						gotRepair <- msg
						_ = os.Remove(filepath.Join(spec.Dir, ".env"))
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
						ID: "job-race1c", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-92", Title: "Race 1c"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race1c", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race1c", Name: "r"},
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
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		repairMsg := <-gotRepair
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(repairMsg, ".env") {
			t.Fatalf("expected secret repair prompt naming .env, got %q", repairMsg)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone after repair, got %+v", end)
		}
		assertRemoteFile(t, bare, branch, "later-main.txt", "from newer main\n")
		if err := exec.Command("git", "-C", bare, "cat-file", "-e", "refs/heads/"+branch+":.env").Run(); err == nil {
			t.Fatal("expected .env absent from final branch")
		}
	})

	// Race 2: requestTargetSync runs while syncTargetBetweenTurns is executing.
	t.Run("second target sync arrives during sync", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race2")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race2")
		const branch = "kura/kur-93"

		firstMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main-1", "first-main.txt", "first\n", "first main commit")
		wt2 := t.TempDir()
		mustGit(t, "", "clone", "--branch", "next-main-1", bare, wt2)
		mustGit(t, wt2, "config", "user.name", "Seed")
		mustGit(t, wt2, "config", "user.email", "seed@example.test")
		if err := os.WriteFile(filepath.Join(wt2, "second-main.txt"), []byte("second\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(t, wt2, "add", "second-main.txt")
		mustGit(t, wt2, "commit", "-m", "second main commit")
		mustGit(t, wt2, "push", bare, "HEAD:refs/heads/next-main-2")
		secondOut, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/next-main-2").Output()
		if err != nil {
			t.Fatal(err)
		}
		secondMainOID := strings.TrimSpace(string(secondOut))

		var r *Runner
		var pushCount atomic.Int32
		fs.gitHook = func(req GitTokenRequest) {
			if req.For == "push" && pushCount.Add(1) == 2 {
				// Push #2 runs inside syncTargetBetweenTurns #1 after takePendingSync cleared sync #1.
				if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", secondMainOID).CombinedOutput(); err != nil {
					t.Errorf("update-ref second main: %v: %s", err, out)
					return
				}
				if rj := r.findActiveJobForIssue("i1", "KUR-93"); rj != nil {
					rj.requestTargetSync("main", secondMainOID)
				}
			}
		}

		started := make(chan struct{})
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-race2"), sentCh: make(chan string, 4)}
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "default_moved"
					})
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-race2", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-93", Title: "Race 2"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race2", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", firstMainOID).CombinedOutput(); err != nil {
					http.Error(w, fmt.Sprintf("update-ref: %v: %s", err, out), 500)
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-race2",
						Items: []InputItem{{ID: "in-def1", Kind: "default_moved", Text: "default moved"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race2", Name: "r"},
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
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end)
		}
		assertRemoteFile(t, bare, branch, "work.txt", "turn 1\n")
		assertRemoteFile(t, bare, branch, "first-main.txt", "first\n")
		assertRemoteFile(t, bare, branch, "second-main.txt", "second\n")
	})

	// Case 3: a sent input stays in j.queuedInputs and is never reported as read after the turn ends.
	t.Run("unread queued input times out and pushes", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race3")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race3")
		const branch = "kura/kur-94"

		started := make(chan struct{})
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-race3"), sentCh: make(chan string, 4)}
				cs.sendNow = false
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "comment"
					})
					// Move the remote job branch so the intermediate turn commit hits ErrRemoteMoved
					// and defers pushing; only a final commit and push publishes work.txt.
					pushRemoteFiles(t, bare, branch, "main", map[string]string{"remote-branch.txt": "remote update\n"}, "remote update")
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-race3", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-94", Title: "Race 3"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race3", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-race3",
						Items: []InputItem{{ID: "in-q", Kind: "comment", Text: "follow up"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race3", Name: "r"},
			Programs:           map[string]program.Program{program.Codex: prog},
			QueuedInputTimeout: 20 * time.Millisecond,
			StepFlushDelay:     time.Millisecond,
			IdlePollPause:      time.Millisecond,
			Sleep:              func(context.Context, time.Duration) error { return nil },
			Jitter:             func(d time.Duration) time.Duration { return d },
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
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end)
		}
		assertRemoteFile(t, bare, branch, "work.txt", "turn 1\n")
		assertRemoteFile(t, bare, branch, "remote-branch.txt", "remote update\n")
		fs.mu.Lock()
		defer fs.mu.Unlock()
		var sawPushDeferred, sawQueuedTimeout bool
		for _, batch := range fs.steps {
			for _, st := range batch.Steps {
				if st.Title == "Push deferred" {
					sawPushDeferred = true
				}
				if st.Title == "Queued input not read; finishing" {
					sawQueuedTimeout = true
				}
			}
		}
		if !sawPushDeferred {
			t.Fatal("expected intermediate turn push to be deferred before queued input timeout")
		}
		if !sawQueuedTimeout {
			t.Fatal("expected queued input timeout step")
		}
		for _, ack := range fs.acks {
			if slices.Contains(ack.Delivered, "in-q") {
				t.Fatalf("unread queued input in-q must not be acknowledged as delivered: %+v", fs.acks)
			}
		}
	})

	// Case 3a: comment is in j.inbox as the turn ends and Send returns now=false; it is never read.
	t.Run("unread comment sent between turns times out and pushes", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race3a")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race3a")
		const branch = "kura/kur-95"

		var r *Runner
		sentComment := make(chan string, 1)
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-race3a"), sentCh: make(chan string, 4)}
				cs.sendNow = false
				go func() {
					defer close(cs.events)
					pushRemoteFiles(t, bare, branch, "main", map[string]string{"remote-branch.txt": "remote update\n"}, "remote update")
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					rj := r.findActiveJobForIssue("i1", "KUR-95")
					if rj == nil {
						t.Error("active job not found")
						return
					}
					// Place the comment in inbox without signaling inboxCh so Turn wins select.
					rj.inboxMu.Lock()
					rj.inbox = append(rj.inbox, InputItem{ID: "in-q2", Kind: "comment", Text: "follow up between turns"})
					rj.inboxMu.Unlock()

					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						sentComment <- msg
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
						ID: "job-race3a", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-95", Title: "Race 3a"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race3a", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race3a", Name: "r"},
			Programs:           map[string]program.Program{program.Codex: prog},
			QueuedInputTimeout: 20 * time.Millisecond,
			StepFlushDelay:     time.Millisecond,
			IdlePollPause:      time.Millisecond,
			Sleep:              func(context.Context, time.Duration) error { return nil },
			Jitter:             func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		select {
		case msg := <-sentComment:
			if msg != "follow up between turns" {
				t.Fatalf("unexpected sent comment: %q", msg)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("comment was not sent between turns")
		}
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end)
		}
		assertRemoteFile(t, bare, branch, "work.txt", "turn 1\n")
		assertRemoteFile(t, bare, branch, "remote-branch.txt", "remote update\n")
		fs.mu.Lock()
		defer fs.mu.Unlock()
		var sawPushDeferred, sawQueuedTimeout bool
		for _, batch := range fs.steps {
			for _, st := range batch.Steps {
				if st.Title == "Push deferred" {
					sawPushDeferred = true
				}
				if st.Title == "Queued input not read; finishing" {
					sawQueuedTimeout = true
				}
			}
		}
		if !sawPushDeferred {
			t.Fatal("expected intermediate turn push to be deferred before queued input timeout")
		}
		if !sawQueuedTimeout {
			t.Fatal("expected queued input timeout step")
		}
		for _, ack := range fs.acks {
			if slices.Contains(ack.Delivered, "in-q2") {
				t.Fatalf("unread queued input in-q2 must not be acknowledged as delivered: %+v", fs.acks)
			}
		}
	})

	// Case 3b: a second comment arrives through inboxCh while the queued-input timer is running.
	t.Run("second comment in inbox keeps queued input timer running", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race3b")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race3b")
		const branch = "kura/kur-96"

		var r *Runner
		started := make(chan struct{})
		sentSecond := make(chan string, 1)
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-race3b"), sentCh: make(chan string, 4)}
				cs.sendNow = false
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "comment"
					})
					<-cs.sentCh
					pushRemoteFiles(t, bare, branch, "main", map[string]string{"remote-branch.txt": "remote update\n"}, "remote update")
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Title == "Push deferred"
					})
					rj := r.findActiveJobForIssue("i1", "KUR-96")
					if rj == nil {
						t.Error("active job not found")
						return
					}
					rj.enqueueInputs([]InputItem{{ID: "in-q2", Kind: "comment", Text: "second follow up"}})
					select {
					case msg := <-cs.sentCh:
						sentSecond <- msg
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-race3b", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-96", Title: "Race 3b"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race3b", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-race3b",
						Items: []InputItem{{ID: "in-q1", Kind: "comment", Text: "first follow up"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race3b", Name: "r"},
			Programs:           map[string]program.Program{program.Codex: prog},
			QueuedInputTimeout: 100 * time.Millisecond,
			StepFlushDelay:     time.Millisecond,
			IdlePollPause:      time.Millisecond,
			Sleep:              func(context.Context, time.Duration) error { return nil },
			Jitter:             func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		select {
		case msg := <-sentSecond:
			if msg != "second follow up" {
				t.Fatalf("unexpected second comment: %q", msg)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("second comment was not sent while queued timer ran")
		}
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end)
		}
		assertRemoteFile(t, bare, branch, "work.txt", "turn 1\n")
		assertRemoteFile(t, bare, branch, "remote-branch.txt", "remote update\n")
		fs.mu.Lock()
		defer fs.mu.Unlock()
		var sawQueuedTimeout bool
		for _, batch := range fs.steps {
			for _, st := range batch.Steps {
				if st.Title == "Queued input not read; finishing" {
					sawQueuedTimeout = true
				}
			}
		}
		if !sawQueuedTimeout {
			t.Fatal("expected queued input timeout step")
		}
		for _, ack := range fs.acks {
			if slices.Contains(ack.Delivered, "in-q1") || slices.Contains(ack.Delivered, "in-q2") {
				t.Fatalf("unread queued inputs must not be acknowledged as delivered: %+v", fs.acks)
			}
		}
	})

	// Case 3c: a Tool event after Turn (without InputRead) ends between-turns so a long silent
	// tool neither expires QueuedInputTimeout nor triggers a target sync mid-work.
	t.Run("tool event after turn stops queued input timeout and target sync", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race3c")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race3c")
		const branch = "kura/kur-97"
		newerMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main", "later-main.txt", "from newer main\n", "newer main commit")

		var r *Runner
		started := make(chan struct{})
		toolErr := make(chan error, 1)
		const queuedTimeout = 100 * time.Millisecond
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-race3c"), sentCh: make(chan string, 4)}
				cs.sendNow = false
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "comment"
					})
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepStatus && strings.HasPrefix(st.Title, "Committed ")
					})
					cs.events <- program.Event{Kind: program.Tool, Ref: "t1", Title: "Run build", At: time.UnixMilli(2)}
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepTool && st.Title == "Run build"
					})
					if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
						toolErr <- fmt.Errorf("update-ref: %v: %s", err, out)
						return
					}
					rj := r.findActiveJobForIssue("i1", "KUR-97")
					if rj == nil {
						toolErr <- errors.New("active job not found")
						return
					}
					rj.enqueueInputs([]InputItem{{ID: "in-def", Kind: "default_moved", Text: "default moved"}})
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "default_moved"
					})

					waitTimer := time.NewTimer(250 * time.Millisecond)
					select {
					case <-cs.finishCh:
						waitTimer.Stop()
						toolErr <- errors.New("session finished while tool was running")
						<-cs.finishCh
						cs.res = program.Result{Outcome: program.Done}
						return
					case <-waitTimer.C:
					}
					if _, err := os.Stat(filepath.Join(spec.Dir, "later-main.txt")); err == nil {
						toolErr <- errors.New("target sync ran in worktree while tool was running")
					} else {
						toolErr <- nil
					}
					if err := os.WriteFile(filepath.Join(spec.Dir, "after-tool.txt"), []byte("turn 2\n"), 0o600); err != nil {
						t.Errorf("write after-tool.txt: %v", err)
						return
					}
					cs.events <- program.Event{Kind: program.ToolResult, Ref: "t1", Title: "Run build", At: time.UnixMilli(3)}
					cs.events <- program.Event{Kind: program.InputRead, Body: "follow up", At: time.UnixMilli(4)}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(5)}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-race3c", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-97", Title: "Race 3c"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race3c", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-race3c",
						Items: []InputItem{{ID: "in-q", Kind: "comment", Text: "follow up"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race3c", Name: "r"},
			Programs:           map[string]program.Program{program.Codex: prog},
			QueuedInputTimeout: queuedTimeout,
			StepFlushDelay:     time.Millisecond,
			IdlePollPause:      time.Millisecond,
			Sleep:              func(context.Context, time.Duration) error { return nil },
			Jitter:             func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		if err := <-toolErr; err != nil {
			cancel()
			<-done
			t.Fatal(err)
		}
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end)
		}
		assertRemoteFile(t, bare, branch, "work.txt", "turn 1\n")
		assertRemoteFile(t, bare, branch, "after-tool.txt", "turn 2\n")
		assertRemoteFile(t, bare, branch, "later-main.txt", "from newer main\n")
		fs.mu.Lock()
		defer fs.mu.Unlock()
		for _, batch := range fs.steps {
			for _, st := range batch.Steps {
				if st.Title == "Queued input not read; finishing" {
					t.Fatal("queued input timeout must not fire while program is running a tool")
				}
			}
		}
		var acked bool
		for _, ack := range fs.acks {
			if slices.Contains(ack.Delivered, "in-q") {
				acked = true
			}
		}
		if !acked {
			t.Fatalf("expected in-q acknowledged after Turn 2 InputRead, got %+v", fs.acks)
		}
	})

	// Case 3d: a non-final turn commit defers push (remote moved), then Send fails for the inbox
	// item; state 10 must still integrate and push before starting the closing turn.
	t.Run("remote branch moved and send fails still integrates and pushes", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race3d")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race3d")
		const branch = "kura/kur-98"

		var r *Runner
		closingStarted := make(chan struct{}, 1)
		closingProceed := make(chan struct{})
		prog := &fnSendProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*fnSendSession, error) {
				cs := &fnSendSession{
					captureSendSession: &captureSendSession{fakeSession: newFakeSession("s-race3d"), sentCh: make(chan string, 4)},
					sendFn: func(text string) (bool, error) {
						if text == "too big" {
							return false, errors.New("message exceeds stdin limit")
						}
						return true, nil
					},
				}
				go func() {
					defer close(cs.events)
					pushRemoteFiles(t, bare, branch, "main", map[string]string{"remote-branch.txt": "remote update\n"}, "remote update")
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					rj := r.findActiveJobForIssue("i1", "KUR-98")
					if rj == nil {
						t.Error("active job not found")
						return
					}
					rj.inboxMu.Lock()
					rj.inbox = append(rj.inbox, InputItem{ID: "in-fail", Kind: "comment", Text: "too big"})
					rj.inboxMu.Unlock()

					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case <-cs.sentCh:
						closingStarted <- struct{}{}
						<-closingProceed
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
						ID: "job-race3d", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-98", Title: "Race 3d"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race3d", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
					}},
				})
				return true
			}
			<-req.Context().Done()
			return true
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race3d", Name: "r"},
			Programs:             map[string]program.Program{program.Codex: prog},
			BrainTurnMinDuration: time.Nanosecond,
			BrainTurnTimeout:     5 * time.Second,
			StepFlushDelay:       time.Millisecond,
			IdlePollPause:        time.Millisecond,
			Sleep:                func(context.Context, time.Duration) error { return nil },
			Jitter:               func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		select {
		case <-closingStarted:
			// Verify the branch is already integrated and pushed before the closing turn finishes.
			assertRemoteFile(t, bare, branch, "work.txt", "turn 1\n")
			assertRemoteFile(t, bare, branch, "remote-branch.txt", "remote update\n")
			close(closingProceed)
		case <-time.After(10 * time.Second):
			t.Fatal("closing turn did not start")
		}
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone, got %+v", end)
		}
		fs.mu.Lock()
		defer fs.mu.Unlock()
		var sawPushDeferred, sawClosingTurn bool
		for _, batch := range fs.steps {
			for _, st := range batch.Steps {
				if st.Title == "Push deferred" {
					sawPushDeferred = true
				}
				if st.Title == "Handover and brain turn" {
					sawClosingTurn = true
				}
			}
		}
		if !sawPushDeferred {
			t.Fatal("expected initial non-final turn push to be deferred")
		}
		if !sawClosingTurn {
			t.Fatal("expected closing turn step")
		}
		for _, ack := range fs.acks {
			if slices.Contains(ack.Delivered, "in-fail") {
				t.Fatalf("failed input in-fail must not be acknowledged as delivered: %+v", fs.acks)
			}
		}
	})

	// Case 3e: target sync sends a conflict prompt with now=false and queues the sync input;
	// if it is never read, the job ends with ErrConflicts after QueuedInputTimeout.
	t.Run("unread conflict prompt from target sync times out and fails", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_race3e")
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, "acme/race3e")
		const branch = "kura/kur-99"
		newerMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main", "README.md", "main conflict\n", "main conflict")

		started := make(chan struct{})
		conflictPrompt := make(chan string, 1)
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-race3e"), sentCh: make(chan string, 4)}
				cs.sendNow = false
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "default_moved"
					})
					if err := os.WriteFile(filepath.Join(spec.Dir, "README.md"), []byte("branch conflict\n"), 0o600); err != nil {
						t.Errorf("write README.md: %v", err)
						return
					}
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					select {
					case msg := <-cs.sentCh:
						conflictPrompt <- msg
					case <-cs.finishCh:
					case <-cs.stopCh:
					}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-race3e", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: "KUR-99", Title: "Race 3e"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: "acme/race3e", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
					http.Error(w, fmt.Sprintf("update-ref: %v: %s", err, out), 500)
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-race3e",
						Items: []InputItem{{ID: "in-def-q", Kind: "default_moved", Text: "default moved"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		r, err := New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_race3e", Name: "r"},
			Programs:           map[string]program.Program{program.Codex: prog},
			QueuedInputTimeout: 20 * time.Millisecond,
			StepFlushDelay:     time.Millisecond,
			IdlePollPause:      time.Millisecond,
			Sleep:              func(context.Context, time.Duration) error { return nil },
			Jitter:             func(d time.Duration) time.Duration { return d },
		})
		if err != nil {
			t.Fatal(err)
		}
		steadyPolls(r)
		ctx, cancel := context.WithCancel(context.Background())
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		select {
		case msg := <-conflictPrompt:
			if !strings.Contains(msg, "README.md") {
				t.Fatalf("expected conflict prompt naming README.md, got %q", msg)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("conflict prompt was not sent")
		}
		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if end.Outcome != OutcomeFailed || !strings.Contains(end.Detail, "README.md") {
			t.Fatalf("expected OutcomeFailed mentioning README.md, got %+v", end)
		}
		fs.mu.Lock()
		defer fs.mu.Unlock()
		var sawQueuedTimeout bool
		for _, batch := range fs.steps {
			for _, st := range batch.Steps {
				if st.Title == "Queued input not read; finishing" {
					sawQueuedTimeout = true
				}
			}
		}
		if !sawQueuedTimeout {
			t.Fatal("expected queued input timeout step")
		}
		for _, ack := range fs.acks {
			if slices.Contains(ack.Delivered, "in-def-q") {
				t.Fatalf("unread conflict sync input in-def-q must not be acknowledged as delivered: %+v", fs.acks)
			}
		}
	})
}

type fnSendProgram struct {
	name  string
	start func(context.Context, program.Spec) (*fnSendSession, error)
}

func (p *fnSendProgram) Name() string { return p.name }

func (p *fnSendProgram) Check(context.Context) (program.Status, error) {
	return program.Status{Version: "1.0", SignedIn: true}, nil
}

func (p *fnSendProgram) Start(ctx context.Context, spec program.Spec) (program.Session, error) {
	return p.start(ctx, spec)
}

type fnSendSession struct {
	*captureSendSession
	sendFn func(text string) (bool, error)
}

func (s *fnSendSession) Send(_ context.Context, text string) (bool, error) {
	now, err := s.sendFn(text)
	if err == nil {
		s.mu.Lock()
		s.sent = append(s.sent, text)
		s.mu.Unlock()
		select {
		case s.sentCh <- text:
		default:
		}
	}
	return now, err
}

func TestReadOnlyJobEndsWithoutClosingTurn(t *testing.T) {
	cases := []struct {
		name         string
		token        string
		jobID        string
		issueKey     string
		reason       string
		readOnly     bool
		openQuestion bool
	}{
		{
			name:     "review",
			token:    "kura_runner_ro_review",
			jobID:    "job-ro-review",
			issueKey: "KUR-100",
			reason:   "review",
		},
		{
			name:         "read-only project with open question",
			token:        "kura_runner_ro_project",
			jobID:        "job-ro-project",
			issueKey:     "KUR-101",
			reason:       "assigned",
			readOnly:     true,
			openQuestion: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFakeServer(t, tc.token)
			serverURL := fs.srv.URL
			var openQCalls atomic.Int32
			if tc.openQuestion {
				proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if strings.Contains(req.URL.Path, "/open-question") {
						openQCalls.Add(1)
						_ = json.NewEncoder(w).Encode(map[string]bool{"open": true})
						return
					}
					fs.srv.Config.Handler.ServeHTTP(w, req)
				}))
				t.Cleanup(proxy.Close)
				serverURL = proxy.URL
			}

			now := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
			var nowMu sync.Mutex
			clock := func() time.Time {
				nowMu.Lock()
				defer nowMu.Unlock()
				return now
			}
			advance := func(d time.Duration) {
				nowMu.Lock()
				now = now.Add(d)
				nowMu.Unlock()
			}

			var sentMu sync.Mutex
			var gotSent []string
			prog := &wrapSessionProgram{
				name: program.Codex,
				start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
					fsess := newFakeSession("s-" + tc.jobID)
					fsess.events = make(chan program.Event)
					cs := &captureSendSession{fakeSession: fsess, sentCh: make(chan string, 4)}
					go func() {
						defer close(cs.events)
						// Unbuffered send guarantees runOneSession has recorded startedAt.
						cs.events <- program.Event{Kind: "status", Title: "started", At: clock()}
						advance(time.Second)
						cs.events <- program.Event{Kind: program.Turn, At: clock()}
						select {
						case msg := <-cs.sentCh:
							sentMu.Lock()
							gotSent = append(gotSent, msg)
							sentMu.Unlock()
							cs.events <- program.Event{Kind: program.Turn, At: clock()}
							<-cs.finishCh
						case <-cs.finishCh:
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
							ID: tc.jobID, Attempt: 1, Reason: tc.reason, Key: "k", MCPURL: serverURL + "/mcp",
							Issue:   JobIssue{ID: "i1", Key: tc.issueKey, Title: tc.name},
							Project: JobProject{Key: "KUR", Rights: RightsLocal, ReadOnly: tc.readOnly},
							Program: program.Codex, Prompt: "inspect", Minutes: 30,
						}},
					})
					return true
				}
				<-req.Context().Done()
				return true
			}

			r, err := New(Options{
				Dir: t.TempDir(), Config: Config{ServerURL: serverURL, Token: tc.token, Name: "r"},
				Programs:              map[string]program.Program{program.Codex: prog},
				Now:                   clock,
				BrainTurnMinDuration:  time.Nanosecond,
				BrainTurnTimeout:      5 * time.Second,
				BrainTurnMinRemaining: time.Minute,
				StepFlushDelay:        time.Millisecond,
				IdlePollPause:         time.Millisecond,
				Sleep:                 func(context.Context, time.Duration) error { return nil },
				Jitter:                func(d time.Duration) time.Duration { return d },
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
				t.Fatal(err)
			}

			sentMu.Lock()
			msgs := append([]string(nil), gotSent...)
			sentMu.Unlock()
			if len(msgs) != 0 {
				t.Fatalf("expected nothing sent to read-only session, got %+v", msgs)
			}
			if end.Outcome != OutcomeDone || end.BrainTurn != nil {
				t.Fatalf("expected OutcomeDone without BrainTurn, got %+v", end)
			}
			if tc.openQuestion && openQCalls.Load() != 0 {
				t.Fatalf("expected no open-question check for read-only project, got %d", openQCalls.Load())
			}
			fs.mu.Lock()
			defer fs.mu.Unlock()
			for _, batch := range fs.steps {
				for _, st := range batch.Steps {
					if st.Title == "Handover and brain turn" || st.Title == "Handover turn" {
						t.Fatalf("unexpected closing turn step %q for read-only job", st.Title)
					}
				}
			}
		})
	}
}

func TestPendingTargetSyncDeferredCommitError(t *testing.T) {
	waitStep := func(t *testing.T, stepCh <-chan StepsRequest, doneCh, stopCh <-chan struct{}, match func(Step) bool) {
		t.Helper()
		for {
			select {
			case batch := <-stepCh:
				for _, st := range batch.Steps {
					if match(st) {
						return
					}
				}
			case <-doneCh:
				t.Fatal("session finished before expected step")
			case <-stopCh:
				t.Fatal("session stopped before expected step")
			}
		}
	}

	commitOnMainBranch := func(t *testing.T, bare, targetRef, file, body, msg string) string {
		t.Helper()
		wt := t.TempDir()
		mustGit(t, "", "clone", "--branch", "main", bare, wt)
		mustGit(t, wt, "config", "user.name", "Seed")
		mustGit(t, wt, "config", "user.email", "seed@example.test")
		if err := os.WriteFile(filepath.Join(wt, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(t, wt, "add", file)
		mustGit(t, wt, "commit", "-m", msg)
		mustGit(t, wt, "push", bare, "HEAD:"+targetRef)
		out, err := exec.Command("git", "-C", bare, "rev-parse", targetRef).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}

	gitRev := func(t *testing.T, bare, ref string) string {
		t.Helper()
		out, err := exec.Command("git", "-C", bare, "rev-parse", ref).Output()
		if err != nil {
			t.Fatalf("rev-parse %s: %v", ref, err)
		}
		return strings.TrimSpace(string(out))
	}

	assertRemoteFile := func(t *testing.T, bare, branch, path, want string) {
		t.Helper()
		out, err := exec.Command("git", "-C", bare, "show", "refs/heads/"+branch+":"+path).Output()
		if err != nil {
			t.Fatalf("expected %s on %s: %v", path, branch, err)
		}
		if string(out) != want {
			t.Fatalf("%s on %s = %q, want %q", path, branch, string(out), want)
		}
	}

	runSecretCase := func(t *testing.T, name, token, repoName, issueKey, branch string, repair bool) {
		t.Helper()
		fs := newFakeServer(t, token)
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, repoName)
		pushRemoteFiles(t, bare, branch, "main", map[string]string{"seed.txt": "seed\n"}, "seed branch")
		branchOID := gitRev(t, bare, "refs/heads/"+branch)
		newerMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main", "later-main.txt", "from newer main\n", "newer main commit")

		var readTokens atomic.Int32
		fs.gitHook = func(req GitTokenRequest) {
			if req.For == "read" {
				readTokens.Add(1)
			}
		}

		type snapshot struct {
			msg         string
			localOID    string
			remoteOID   string
			laterExists bool
			readTokens  int32
			ackedInDef  bool
		}
		snapCh := make(chan snapshot, 1)
		readBeforeCh := make(chan int32, 1)
		started := make(chan struct{})
		var r *Runner
		var sess *captureSendSession

		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-" + name), sentCh: make(chan string, 4)}
				sess = cs
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "default_moved"
					})
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					if err := os.WriteFile(filepath.Join(spec.Dir, ".env"), []byte("APP_MODE=test\n"), 0o600); err != nil {
						t.Errorf("write .env: %v", err)
						return
					}
					readBeforeCh <- readTokens.Load()
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}

					select {
					case msg := <-cs.sentCh:
						localOID, _ := r.repo.BranchHeadFor(context.Background(), repoName, "i1", issueKey, branch, "main", nil)
						remoteOut, _ := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/"+branch).Output()
						_, laterErr := os.Stat(filepath.Join(spec.Dir, "later-main.txt"))
						fs.mu.Lock()
						acked := false
						for _, ack := range fs.acks {
							if slices.Contains(ack.Delivered, "in-def") {
								acked = true
								break
							}
						}
						fs.mu.Unlock()
						snapCh <- snapshot{
							msg:         msg,
							localOID:    localOID,
							remoteOID:   strings.TrimSpace(string(remoteOut)),
							laterExists: laterErr == nil,
							readTokens:  readTokens.Load(),
							ackedInDef:  acked,
						}
						if repair {
							if err := os.Remove(filepath.Join(spec.Dir, ".env")); err != nil {
								t.Errorf("remove .env: %v", err)
								return
							}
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

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-" + name, Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: issueKey, Title: name},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: repoName, CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
					http.Error(w, fmt.Sprintf("update-ref: %v: %s", err, out), 500)
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-" + name,
						Items: []InputItem{{ID: "in-def", Kind: "default_moved", Text: "default moved"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: token, Name: "r"},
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
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		readBefore := <-readBeforeCh
		var snap snapshot
		select {
		case snap = <-snapCh:
		default:
			t.Fatal("expected secret repair turn to be sent with no open conflict and waiting sync")
		}
		for _, want := range []string{".env", "Nothing was committed or pushed"} {
			if !strings.Contains(snap.msg, want) {
				t.Fatalf("expected %q in repair prompt, got %q", want, snap.msg)
			}
		}
		if snap.localOID != branchOID || snap.remoteOID != branchOID {
			t.Fatalf("expected nothing committed or pushed before repair: local=%s remote=%s want=%s", snap.localOID, snap.remoteOID, branchOID)
		}
		if snap.laterExists || snap.readTokens != readBefore || snap.ackedInDef {
			t.Fatalf("expected pending sync untouched before repair: laterExists=%v readTokens=%d (want %d) acked=%v", snap.laterExists, snap.readTokens, readBefore, snap.ackedInDef)
		}
		sess.mu.Lock()
		sentCount := len(sess.sent)
		sess.mu.Unlock()
		if sentCount != 1 {
			t.Fatalf("expected exactly 1 repair turn, got %d", sentCount)
		}

		if repair {
			if end.Outcome != OutcomeDone {
				t.Fatalf("expected OutcomeDone after repair, got %+v", end)
			}
			if out, mErr := exec.Command("git", "-C", bare, "merge-base", "--is-ancestor", newerMainOID, "refs/heads/"+branch).CombinedOutput(); mErr != nil {
				t.Fatalf("expected final branch to contain newer main %s: %v: %s", newerMainOID, mErr, out)
			}
			assertRemoteFile(t, bare, branch, "work.txt", "turn 1\n")
			assertRemoteFile(t, bare, branch, "later-main.txt", "from newer main\n")
			if err := exec.Command("git", "-C", bare, "cat-file", "-e", "refs/heads/"+branch+":.env").Run(); err == nil {
				t.Fatal("expected .env absent from final branch")
			}
			if got := readTokens.Load(); got != readBefore+1 {
				t.Fatalf("expected one sync fetch after repair, got %d (before=%d)", got, readBefore)
			}
			return
		}

		if end.Outcome != OutcomeWaiting || end.WaitCause != "leak" || !strings.Contains(end.Detail, ".env") {
			t.Fatalf("expected waiting (leak) after unrepaired secret, got %+v", end)
		}
		localOID, err := r.repo.BranchHeadFor(context.Background(), repoName, "i1", issueKey, branch, "main", nil)
		if err != nil {
			t.Fatalf("BranchHeadFor: %v", err)
		}
		if remoteOID := gitRev(t, bare, "refs/heads/"+branch); localOID != branchOID || remoteOID != branchOID {
			t.Fatalf("expected nothing committed or pushed with unrepaired secret: local=%s remote=%s want=%s", localOID, remoteOID, branchOID)
		}
		if got := readTokens.Load(); got != readBefore {
			t.Fatalf("expected sync not to run when secret remained unrepaired, readTokens=%d want=%d", got, readBefore)
		}
		fs.mu.Lock()
		defer fs.mu.Unlock()
		for _, ack := range fs.acks {
			if slices.Contains(ack.Delivered, "in-def") {
				t.Fatalf("pending sync input in-def must not be acknowledged when sync did not run: %+v", fs.acks)
			}
		}
	}

	t.Run("secret repaired without open conflict", func(t *testing.T) {
		runSecretCase(t, "sync-leak-ok", "kura_runner_sync_leak_ok", "acme/syncleakok", "KUR-110", "kura/kur-110", true)
	})

	t.Run("secret unrepaired without open conflict", func(t *testing.T) {
		runSecretCase(t, "sync-leak-wait", "kura_runner_sync_leak_wait", "acme/syncleakwait", "KUR-111", "kura/kur-111", false)
	})

	t.Run("non-leak commit error without open conflict", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_sync_err")
		const repoName = "acme/syncerr"
		const issueKey = "KUR-112"
		const branch = "kura/kur-112"
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, repoName)
		pushRemoteFiles(t, bare, branch, "main", map[string]string{"seed.txt": "seed\n"}, "seed branch")
		branchOID := gitRev(t, bare, "refs/heads/"+branch)
		newerMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main", "later-main.txt", "from newer main\n", "newer main commit")

		var readTokens atomic.Int32
		fs.gitHook = func(req GitTokenRequest) {
			if req.For == "read" {
				readTokens.Add(1)
			}
		}

		readBeforeCh := make(chan int32, 1)
		started := make(chan struct{})
		var r *Runner
		var sess *captureSendSession

		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-sync-err"), sentCh: make(chan string, 4)}
				sess = cs
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "default_moved"
					})
					bareRepo := filepath.Join(r.repo.ReposDir, filepath.FromSlash(repoName)+".git")
					if out, err := exec.Command("git", "-C", bareRepo, "update-ref", "-d", "refs/heads/"+branch).CombinedOutput(); err != nil {
						t.Errorf("delete bare ref: %v: %s", err, out)
						return
					}
					readBeforeCh <- readTokens.Load()
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-sync-err", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: issueKey, Title: "Sync error"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: repoName, CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
					http.Error(w, fmt.Sprintf("update-ref: %v: %s", err, out), 500)
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-sync-err",
						Items: []InputItem{{ID: "in-def", Kind: "default_moved", Text: "default moved"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_sync_err", Name: "r"},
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
		cancel = fs.atEnd(cancel)
		done := make(chan error, 1)
		go func() { done <- r.Run(ctx) }()

		end := <-fs.endCh
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}

		readBefore := <-readBeforeCh
		if end.Outcome != OutcomeFailed || !strings.Contains(end.Detail, "has no commit") {
			t.Fatalf("expected OutcomeFailed with commit error, got %+v", end)
		}
		sess.mu.Lock()
		sentCount := len(sess.sent)
		sess.mu.Unlock()
		if sentCount != 0 {
			t.Fatalf("expected no prompt sent on non-leak commit error, got %d", sentCount)
		}
		if remoteOID := gitRev(t, bare, "refs/heads/"+branch); remoteOID != branchOID {
			t.Fatalf("expected remote branch unchanged at %s, got %s", branchOID, remoteOID)
		}
		if got := readTokens.Load(); got != readBefore {
			t.Fatalf("expected sync not to run on commit error, readTokens=%d want=%d", got, readBefore)
		}
		fs.mu.Lock()
		defer fs.mu.Unlock()
		for _, ack := range fs.acks {
			if slices.Contains(ack.Delivered, "in-def") {
				t.Fatalf("pending sync input in-def must not be acknowledged when sync did not run: %+v", fs.acks)
			}
		}
	})

	t.Run("secret with unread queued input and waiting sync", func(t *testing.T) {
		fs := newFakeServer(t, "kura_runner_sync_leak_q")
		const repoName = "acme/syncleakq"
		const issueKey = "KUR-113"
		const branch = "kura/kur-113"
		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, repoName)
		pushRemoteFiles(t, bare, branch, "main", map[string]string{"seed.txt": "seed\n"}, "seed branch")
		branchOID := gitRev(t, bare, "refs/heads/"+branch)
		newerMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main", "later-main.txt", "from newer main\n", "newer main commit")

		var readTokens atomic.Int32
		fs.gitHook = func(req GitTokenRequest) {
			if req.For == "read" {
				readTokens.Add(1)
			}
		}

		readBeforeCh := make(chan int32, 1)
		started := make(chan struct{})
		var r *Runner

		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-sync-leak-q"), sentCh: make(chan string, 4)}
				cs.sendNow = false
				close(started)
				go func() {
					defer close(cs.events)
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "comment"
					})
					<-cs.sentCh
					if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
						t.Errorf("update-ref: %v: %s", err, out)
						return
					}
					rj := r.findActiveJobForIssue("i1", issueKey)
					if rj == nil {
						t.Error("active job not found")
						return
					}
					rj.enqueueInputs([]InputItem{{ID: "in-def", Kind: "default_moved", Text: "default moved"}})
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "default_moved"
					})
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					if err := os.WriteFile(filepath.Join(spec.Dir, ".env"), []byte("APP_MODE=test\n"), 0o600); err != nil {
						t.Errorf("write .env: %v", err)
						return
					}
					readBeforeCh <- readTokens.Load()
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-sync-leak-q", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: issueKey, Title: "Sync leak queued"},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: repoName, CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-sync-leak-q",
						Items: []InputItem{{ID: "in-q", Kind: "comment", Text: "follow up"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		var err error
		r, err = New(Options{
			Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_sync_leak_q", Name: "r"},
			Programs:           map[string]program.Program{program.Codex: prog},
			QueuedInputTimeout: 50 * time.Millisecond,
			StepFlushDelay:     time.Millisecond,
			IdlePollPause:      time.Millisecond,
			Sleep:              func(context.Context, time.Duration) error { return nil },
			Jitter:             func(d time.Duration) time.Duration { return d },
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
			t.Fatal(err)
		}

		readBefore := <-readBeforeCh
		if end.Outcome != OutcomeWaiting || end.WaitCause != "leak" || !strings.Contains(end.Detail, ".env") {
			t.Fatalf("expected waiting (leak) after queued input timeout, got %+v", end)
		}
		localOID, err := r.repo.BranchHeadFor(context.Background(), repoName, "i1", issueKey, branch, "main", nil)
		if err != nil {
			t.Fatalf("BranchHeadFor: %v", err)
		}
		if remoteOID := gitRev(t, bare, "refs/heads/"+branch); localOID != branchOID || remoteOID != branchOID {
			t.Fatalf("expected nothing committed or pushed: local=%s remote=%s want=%s", localOID, remoteOID, branchOID)
		}
		if got := readTokens.Load(); got != readBefore {
			t.Fatalf("expected sync not to run while commit error was deferred, readTokens=%d want=%d", got, readBefore)
		}
		fs.mu.Lock()
		defer fs.mu.Unlock()
		for _, ack := range fs.acks {
			if slices.Contains(ack.Delivered, "in-def") || slices.Contains(ack.Delivered, "in-q") {
				t.Fatalf("unread comment and pending sync input must not be acknowledged: %+v", fs.acks)
			}
		}
	})

	runPushRetryCase := func(t *testing.T, name, token, repoName, issueKey, branch string, withQueued bool) {
		t.Helper()
		fs := newFakeServer(t, token)
		var readTokens, pushTokens atomic.Int32
		var failPushOnce atomic.Bool
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/git") {
				body, err := io.ReadAll(req.Body)
				if err == nil {
					var greq GitTokenRequest
					if json.Unmarshal(body, &greq) == nil {
						switch greq.For {
						case "read":
							readTokens.Add(1)
						case "push":
							pushTokens.Add(1)
							if failPushOnce.CompareAndSwap(false, true) {
								w.Header().Set("Content-Type", "application/json")
								w.WriteHeader(http.StatusBadRequest)
								_ = json.NewEncoder(w).Encode(map[string]string{"error": "temporary token failure"})
								return
							}
						}
					}
					req.Body = io.NopCloser(bytes.NewReader(body))
				}
			}
			fs.srv.Config.Handler.ServeHTTP(w, req)
		}))
		t.Cleanup(proxy.Close)

		cloneURL, bare := startLocalGitRemoteBare(t, fs.gitToken, repoName)
		pushRemoteFiles(t, bare, branch, "main", map[string]string{"seed.txt": "seed\n"}, "seed branch")
		newerMainOID := commitOnMainBranch(t, bare, "refs/heads/next-main", "later-main.txt", "from newer main\n", "newer main commit")

		readBeforeCh := make(chan int32, 1)
		started := make(chan struct{})
		var r *Runner

		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, spec program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-" + name), sentCh: make(chan string, 4)}
				cs.sendNow = !withQueued
				close(started)
				go func() {
					defer close(cs.events)
					if withQueued {
						waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
							return st.Kind == StepMessage && st.Title == "comment"
						})
						<-cs.sentCh
						if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
							t.Errorf("update-ref: %v: %s", err, out)
							return
						}
						rj := r.findActiveJobForIssue("i1", issueKey)
						if rj == nil {
							t.Error("active job not found")
							return
						}
						rj.enqueueInputs([]InputItem{{ID: "in-def", Kind: "default_moved", Text: "default moved"}})
					}
					waitStep(t, fs.stepCh, cs.finishCh, cs.stopCh, func(st Step) bool {
						return st.Kind == StepMessage && st.Title == "default_moved"
					})
					if err := os.WriteFile(filepath.Join(spec.Dir, "work.txt"), []byte("turn 1\n"), 0o600); err != nil {
						t.Errorf("write work.txt: %v", err)
						return
					}
					readBeforeCh <- readTokens.Load()
					cs.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
					<-cs.finishCh
					cs.res = program.Result{Outcome: program.Done}
				}()
				return cs, nil
			},
		}

		var polls atomic.Int32
		fs.pollHook = func(w http.ResponseWriter, req *http.Request, _ PollRequest) bool {
			switch polls.Add(1) {
			case 1:
				_ = json.NewEncoder(w).Encode(PollResponse{
					Jobs: []Job{{
						ID: "job-" + name, Attempt: 1, Key: "k", MCPURL: proxy.URL + "/mcp",
						Issue:   JobIssue{ID: "i1", Key: issueKey, Title: name},
						Project: JobProject{Key: "KUR", Rights: RightsPullRequest},
						Program: program.Codex, Prompt: "work", Minutes: 5,
						Repo: &JobRepo{Name: repoName, CloneURL: cloneURL, DefaultBranch: "main", Branch: branch, MergeDefault: true},
					}},
				})
				return true
			case 2:
				select {
				case <-started:
				case <-req.Context().Done():
					return true
				}
				if withQueued {
					_ = json.NewEncoder(w).Encode(PollResponse{
						Inputs: []JobInputs{{
							Job:   "job-" + name,
							Items: []InputItem{{ID: "in-q", Kind: "comment", Text: "follow up"}},
						}},
					})
					return true
				}
				if out, err := exec.Command("git", "-C", bare, "update-ref", "refs/heads/main", newerMainOID).CombinedOutput(); err != nil {
					http.Error(w, fmt.Sprintf("update-ref: %v: %s", err, out), 500)
					return true
				}
				_ = json.NewEncoder(w).Encode(PollResponse{
					Inputs: []JobInputs{{
						Job:   "job-" + name,
						Items: []InputItem{{ID: "in-def", Kind: "default_moved", Text: "default moved"}},
					}},
				})
				return true
			default:
				<-req.Context().Done()
				return true
			}
		}

		var err error
		opts := Options{
			Dir: t.TempDir(), Config: Config{ServerURL: proxy.URL, Token: token, Name: "r"},
			Programs:       map[string]program.Program{program.Codex: prog},
			StepFlushDelay: time.Millisecond,
			IdlePollPause:  time.Millisecond,
			Sleep:          func(context.Context, time.Duration) error { return nil },
			Jitter:         func(d time.Duration) time.Duration { return d },
		}
		if withQueued {
			opts.QueuedInputTimeout = 50 * time.Millisecond
		}
		r, err = New(opts)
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
			t.Fatal(err)
		}

		readBefore := <-readBeforeCh
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected OutcomeDone after retried push, got %+v", end)
		}
		if got := pushTokens.Load(); got != 2 {
			t.Fatalf("expected push token requested twice (fail once then succeed), got %d", got)
		}
		if got := readTokens.Load(); got != readBefore+1 {
			t.Fatalf("expected one sync fetch after failed push, got %d (before=%d)", got, readBefore)
		}
		if out, mErr := exec.Command("git", "-C", bare, "merge-base", "--is-ancestor", newerMainOID, "refs/heads/"+branch).CombinedOutput(); mErr != nil {
			t.Fatalf("expected final branch to contain newer main %s: %v: %s", newerMainOID, mErr, out)
		}
		assertRemoteFile(t, bare, branch, "work.txt", "turn 1\n")
		assertRemoteFile(t, bare, branch, "later-main.txt", "from newer main\n")
		if withQueued {
			fs.mu.Lock()
			defer fs.mu.Unlock()
			for _, ack := range fs.acks {
				if slices.Contains(ack.Delivered, "in-q") {
					t.Fatalf("unread comment in-q must not be acknowledged: %+v", fs.acks)
				}
			}
		}
	}

	t.Run("push token fails once with waiting sync and no open conflict", func(t *testing.T) {
		runPushRetryCase(t, "sync-push-retry", "kura_runner_sync_push_retry", "acme/syncpushretry", "KUR-114", "kura/kur-114", false)
	})

	t.Run("push token fails once with unread queued input and waiting sync", func(t *testing.T) {
		runPushRetryCase(t, "sync-push-retry-q", "kura_runner_sync_push_retry_q", "acme/syncpushretryq", "KUR-115", "kura/kur-115", true)
	})
}

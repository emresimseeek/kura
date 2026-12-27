package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
}

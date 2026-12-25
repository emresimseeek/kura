package runner

import (
	"context"
	"encoding/json"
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
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func TestRemoveTranscriptsCleansSessionFile(t *testing.T) {
	dir := t.TempDir()
	mgr, err := repo.NewManager(filepath.Join(dir, "work"), filepath.Join(dir, "bare"), filepath.Join(dir, "empty"))
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{opts: Options{Dir: dir}, repo: mgr}

	rec := worktreeRecord{
		IssueKey:  "KUR-99",
		ProjectID: "proj-1",
		Transcripts: []transcriptRef{
			{Program: program.ClaudeCode, SessionID: "sess-abc-123"},
		},
	}
	wtPath, err := mgr.WorktreePath(rec.storageKey())
	if err != nil {
		t.Fatal(err)
	}
	claudeDir := filepath.Join(dir, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	enc := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(wtPath)
	transcriptDir := filepath.Join(claudeDir, "projects", enc)
	if err := os.MkdirAll(transcriptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	transcriptFile := filepath.Join(transcriptDir, "sess-abc-123.jsonl")
	if err := os.WriteFile(transcriptFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r.removeTranscripts(rec)

	if _, err := os.Stat(transcriptFile); !os.IsNotExist(err) {
		t.Fatalf("expected transcript %s to be removed, stat err=%v", transcriptFile, err)
	}
}

func TestRemoveTranscriptsCleansReviewWorktreeAndReplacedRecords(t *testing.T) {
	dir := t.TempDir()
	mgr, err := repo.NewManager(filepath.Join(dir, "work"), filepath.Join(dir, "bare"), filepath.Join(dir, "empty"))
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{
		opts:      Options{Dir: dir},
		repo:      mgr,
		stateDir:  filepath.Join(dir, "state"),
		worktrees: map[string]worktreeRecord{},
	}
	if err := os.MkdirAll(r.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}

	const wtKey = "ROC-25-3546be5d2907-review"
	rec := worktreeRecord{
		IssueKey:    "ROC-25",
		WorktreeKey: wtKey,
		ProjectID:   "proj-1",
		Review:      true,
		Transcripts: []transcriptRef{
			{Program: program.ClaudeCode, SessionID: "sess-old-1"},
			{Program: program.ClaudeCode, SessionID: "sess-keep-2"},
		},
	}
	wtPath, err := mgr.WorktreePath(rec.storageKey())
	if err != nil {
		t.Fatal(err)
	}
	claudeDir := filepath.Join(dir, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	credFile := filepath.Join(claudeDir, ".credentials.json")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credFile, []byte(`{"token":"keep"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	enc := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(wtPath)
	transcriptDir := filepath.Join(claudeDir, "projects", enc)
	if err := os.MkdirAll(transcriptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(transcriptDir, "sess-old-1.jsonl")
	keepFile := filepath.Join(transcriptDir, "sess-keep-2.jsonl")
	for _, p := range []string{oldFile, keepFile} {
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Replacing a review worktree removes prior session transcripts while preserving keepSession and sign-in files.
	r.worktrees[wtKey] = rec
	r.dropWorktreeRecordExcept(wtKey, "sess-keep-2")
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expected replaced review transcript %s removed, err=%v", oldFile, err)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("expected active review transcript %s preserved, err=%v", keepFile, err)
	}
	if _, err := os.Stat(credFile); err != nil {
		t.Fatalf("expected sign-in file %s untouched, err=%v", credFile, err)
	}

	// Final clean removes the remaining review transcript too.
	rec.Transcripts = []transcriptRef{{Program: program.ClaudeCode, SessionID: "sess-keep-2"}}
	r.removeTranscripts(rec)
	if _, err := os.Stat(keepFile); !os.IsNotExist(err) {
		t.Fatalf("expected final review transcript %s removed, err=%v", keepFile, err)
	}
	if _, err := os.Stat(credFile); err != nil {
		t.Fatalf("expected sign-in file %s untouched after final clean, err=%v", credFile, err)
	}
}

func TestTalkWithoutRepoResumesTranscript(t *testing.T) {
	dir := t.TempDir()
	fs := newFakeServer(t, "kura_runner_talk")

	gotResume := make(chan string, 2)
	var starts atomic.Int32
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			n := starts.Add(1)
			gotResume <- spec.Resume
			sid := "talk-sess-1"
			if n > 1 {
				sid = spec.Resume
			}
			s := newFakeSession(sid)
			go func() {
				s.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
				s.res = program.Result{Outcome: program.Done}
				close(s.events)
			}()
			return s, nil
		},
	}

	firstDone := make(chan struct{})
	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, req PollRequest) bool {
		if polls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "talk-1", Attempt: 1, Key: "k1", MCPURL: fs.srv.URL + "/mcp",
					Reason:  "talk",
					Issue:   JobIssue{ID: "i-talk", Key: "KUR-50", Title: "Talk"},
					Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Prompt:  "first message",
				}},
			})
			return true
		}
		select {
		case <-firstDone:
		case <-r.Context().Done():
			return true
		}
		// The end of a job cuts the open poll, and an answer to that one is lost. Like the server,
		// offer the job until the runner has it.
		has := func(j RunningJob) bool { return j.Job == "talk-2" }
		if starts.Load() < 2 && !slices.ContainsFunc(req.Running, has) {
			_ = json.NewEncoder(w).Encode(PollResponse{
				Jobs: []Job{{
					ID: "talk-2", Attempt: 1, Key: "k2", MCPURL: fs.srv.URL + "/mcp",
					Reason:  "talk",
					Session: "talk-sess-1",
					Issue:   JobIssue{ID: "i-talk", Key: "KUR-50", Title: "Talk"},
					Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Prompt:  "second message",
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir: dir, Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_talk", Name: "r"},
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

	firstResume := <-gotResume
	if firstResume != "" {
		t.Fatalf("first talk job expected empty resume, got %q", firstResume)
	}
	<-fs.endCh
	close(firstDone)

	secondResume := <-gotResume
	if secondResume != "talk-sess-1" {
		t.Fatalf("second talk job expected resume talk-sess-1, got %q", secondResume)
	}
	<-fs.endCh
	cancel()
	<-done
}

func TestStackedJobMergesBaseBranchNotDefault(t *testing.T) {
	dir := t.TempDir()
	fs := newFakeServer(t, "kura_runner_stack")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/stack")
	gitCmd := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_HTTP_LOW_SPEED_LIMIT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	authURL := strings.Replace(cloneURL, "http://", "http://x-access-token:"+fs.gitToken+"@", 1)
	seed := t.TempDir()
	gitCmd("", "clone", "--branch", "main", authURL, seed)
	gitCmd(seed, "config", "user.name", "Author")
	gitCmd(seed, "config", "user.email", "author@example.test")

	// Initial commit on main -> base branch -> upper branch.
	if err := os.WriteFile(filepath.Join(seed, "common.txt"), []byte("common\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(seed, "add", "common.txt")
	gitCmd(seed, "commit", "-m", "common")
	gitCmd(seed, "push", "origin", "HEAD:refs/heads/main")

	gitCmd(seed, "checkout", "-b", "kura/kur-1")
	if err := os.WriteFile(filepath.Join(seed, "base-only.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(seed, "add", "base-only.txt")
	gitCmd(seed, "commit", "-m", "base move")
	gitCmd(seed, "push", "origin", "HEAD:refs/heads/kura/kur-1")

	gitCmd(seed, "checkout", "-b", "kura/kur-2", "main")
	if err := os.WriteFile(filepath.Join(seed, "upper.txt"), []byte("upper\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(seed, "add", "upper.txt")
	gitCmd(seed, "commit", "-m", "upper")
	gitCmd(seed, "push", "origin", "HEAD:refs/heads/kura/kur-2")

	// Move main forward with a commit that must NOT be merged into the stacked job.
	gitCmd(seed, "checkout", "main")
	if err := os.WriteFile(filepath.Join(seed, "main-only.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(seed, "add", "main-only.txt")
	gitCmd(seed, "commit", "-m", "main move")
	gitCmd(seed, "push", "origin", "HEAD:refs/heads/main")

	gotDir := make(chan string, 1)
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			gotDir <- spec.Dir
			s := newFakeSession("s-stack")
			go func() {
				s.events <- program.Event{Kind: program.Turn, At: time.UnixMilli(1)}
				s.res = program.Result{Outcome: program.Done}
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
					ID: "job-stack", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "i2", Key: "KUR-2", Title: "Stacked"},
					Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
					Program: program.Codex,
					Prompt:  "do stacked work",
					Repo: &JobRepo{
						Name: "acme/stack", CloneURL: cloneURL, DefaultBranch: "main",
						BaseBranch: "kura/kur-1", Branch: "kura/kur-2", MergeDefault: true,
					},
				}},
			})
			return true
		}
		<-r.Context().Done()
		return true
	}

	r, err := New(Options{
		Dir: dir, Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_stack", Name: "r"},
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

	wtDir := <-gotDir
	if _, err := os.Stat(filepath.Join(wtDir, "base-only.txt")); err != nil {
		t.Fatalf("expected base-only.txt in stacked worktree, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(wtDir, "main-only.txt")); !os.IsNotExist(err) {
		t.Fatalf("main-only.txt must not be merged into stacked worktree, err=%v", err)
	}
	<-fs.endCh
	cancel()
	<-done
}

package runner

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func intPtr(v int) *int { return &v }

func TestDiskConfigValidationAndRemoteOverride(t *testing.T) {
	dir := t.TempDir()
	base := Config{
		ServerURL:        "https://kura.example",
		Token:            "tok",
		Name:             "r",
		DiskLimitGB:      20,
		WorktreeDays:     3,
		BuildDiskLimitGB: 15,
		BuildCopyHours:   24,
		MinFreeGB:        5,
	}
	if err := SaveConfig(dir, base); err != nil {
		t.Fatalf("valid SaveConfig failed: %v", err)
	}
	for _, bad := range []Config{
		{ServerURL: base.ServerURL, Token: "t", BuildDiskLimitGB: -1},
		{ServerURL: base.ServerURL, Token: "t", BuildDiskLimitGB: MaxBuildDiskLimitGB + 1},
		{ServerURL: base.ServerURL, Token: "t", BuildCopyHours: -5},
		{ServerURL: base.ServerURL, Token: "t", BuildCopyHours: MaxBuildCopyHours + 1},
		{ServerURL: base.ServerURL, Token: "t", MinFreeGB: -1},
		{ServerURL: base.ServerURL, Token: "t", MinFreeGB: MaxMinFreeGB + 1},
		{ServerURL: base.ServerURL, Token: "t", DiskLimitGB: -1},
		{ServerURL: base.ServerURL, Token: "t", WorktreeDays: MaxWorktreeDays + 1},
	} {
		if err := SaveConfig(dir, bad); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}

	r, err := New(Options{Dir: dir, Config: base})
	if err != nil {
		t.Fatal(err)
	}
	var cleanCalls atomic.Int32
	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var req buildproto.WorkerMsg
			if buildproto.ReadFrame(c, &req) == nil {
				switch req.Type {
				case buildproto.MsgClean:
					cleanCalls.Add(1)
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				case buildproto.MsgHealth:
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgHealth, Protocol: buildproto.ProtocolVersion, OK: true})
				}
			}
			c.Close()
		}
	}()
	r.builds.client = &BuildWorkerClient{Socket: sock}
	r.builds.ready = true
	r.builds.knownProjects["KUR-1-2"] = "proj-1"
	r.builds.knownProjects["KUR-1-review"] = "proj-1"
	r.builds.knownProjects["KUR-2"] = "proj-2"

	// Apply remote override with one invalid field and clean_now.
	r.applyPollResponse(context.Background(), PollResponse{
		Disk: &DiskSettings{
			BuildDiskLimitGB: intPtr(30),
			MinFreeGB:        intPtr(99999), // invalid -> ignored, keeps runner.json (5)
			CleanNow:         true,
			CleanRequestID:   "req-1",
		},
	})
	eff := r.effectiveCfg()
	if eff.BuildDiskLimitGB != 30 || eff.MinFreeGB != 5 || eff.DiskLimitGB != 20 {
		t.Fatalf("unexpected effective config: %+v", eff)
	}
	if cleanCalls.Load() != 1 {
		t.Fatalf("expected 1 clean call, got %d", cleanCalls.Load())
	}

	// Same clean_request_id must not run twice.
	r.applyPollResponse(context.Background(), PollResponse{
		Disk: &DiskSettings{
			BuildDiskLimitGB: intPtr(30),
			CleanNow:         true,
			CleanRequestID:   "req-1",
		},
	})
	if cleanCalls.Load() != 1 {
		t.Fatalf("duplicate clean_request_id ran again: %d", cleanCalls.Load())
	}

	// Missing disk object keeps last received values (offline tolerance).
	r.applyPollResponse(context.Background(), PollResponse{})
	if r.effectiveCfg().BuildDiskLimitGB != 30 {
		t.Fatalf("expected persisted override kept when disk omitted, got %d", r.effectiveCfg().BuildDiskLimitGB)
	}

	// Reload runner from disk: override and seen clean ID persist across restart.
	r2, err := New(Options{Dir: dir, Config: base})
	if err != nil {
		t.Fatal(err)
	}
	if r2.effectiveCfg().BuildDiskLimitGB != 30 {
		t.Fatalf("expected persisted BuildDiskLimitGB=30 after reload, got %d", r2.effectiveCfg().BuildDiskLimitGB)
	}
	r2.builds.client = &BuildWorkerClient{Socket: sock}
	r2.builds.ready = true
	r2.applyPollResponse(context.Background(), PollResponse{
		Disk: &DiskSettings{CleanNow: true, CleanRequestID: "req-1"},
	})
	if cleanCalls.Load() != 1 {
		t.Fatalf("seen clean_request_id did not persist across reload: %d", cleanCalls.Load())
	}
}

func TestDiskLowResumeWithoutFlappingAndSmallDiskDefault(t *testing.T) {
	// Small disk: 20 GiB total -> 10% = 2 GiB < 5 GiB default.
	if got := effectiveMinFreeBytes(20<<30, 0); got != 2<<30 {
		t.Fatalf("small disk default = %d, want %d", got, 2<<30)
	}
	// Large disk: 72 GiB total -> 10% = 7.2 GiB > 5 GiB default -> 5 GiB.
	if got := effectiveMinFreeBytes(72<<30, 0); got != 5<<30 {
		t.Fatalf("large disk default = %d, want %d", got, 5<<30)
	}
	// Explicit setting wins even on small disks.
	if got := effectiveMinFreeBytes(20<<30, 5); got != 5<<30 {
		t.Fatalf("explicit min_free_gb ignored: got %d", got)
	}

	var free uint64 = 4 << 30
	var total uint64 = 72 << 30
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	r, err := New(Options{
		Dir:       dir,
		Config:    Config{ServerURL: "https://kura.example", Token: "t", Name: "r", MinFreeGB: 5},
		Now:       func() time.Time { return now },
		DiskSpace: func(string) (uint64, uint64, error) { return free, total, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !r.checkDiskLow(context.Background()) {
		t.Fatal("expected disk low at 4 GB < 5 GB")
	}
	// Between 5 GB and 6 GB: must remain paused (no flapping).
	free = 5<<30 + (512 << 20)
	if !r.checkDiskLow(context.Background()) {
		t.Fatal("expected disk to stay low at 5.5 GB (< 6 GB resume threshold)")
	}
	// At 6 GB: resumes automatically.
	free = 6 << 30
	if r.checkDiskLow(context.Background()) {
		t.Fatal("expected disk low cleared at 6 GB")
	}
}

func TestCleanupRemovesFreshStartCopySkipsReviewAndKeepsUnpushedWorktree(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_wt")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/fresh")
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)

	var removedCopies []string
	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var req buildproto.WorkerMsg
			if buildproto.ReadFrame(c, &req) == nil && req.Type == buildproto.MsgRemove {
				removedCopies = append(removedCopies, req.ProjectID+"/"+req.WorkKey)
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
			}
			c.Close()
		}
	}()

	r, err := New(Options{
		Dir:    dir,
		Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_wt", Name: "r", WorktreeDays: 3, BuildCopyHours: 24},
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	r.builds.client = &BuildWorkerClient{Socket: sock}
	r.builds.ready = true
	r.builds.knownProjects["KUR-1-2"] = "proj-1"
	r.builds.knownProjects["KUR-1-review"] = "proj-1"
	r.builds.knownProjects["KUR-2"] = "proj-2"

	// Fresh-start clean worktree KUR-1-2: worktree AND build copy removed.
	prepFresh, err := r.repo.Prepare(context.Background(), repo.PrepareRequest{
		RepoName: "acme/fresh", CloneURL: cloneURL, DefaultBranch: "main",
		Branch: "kura/kur-1-2", IssueKey: "KUR-1", WorktreeKey: "KUR-1-2", ReadToken: fs.gitToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Review worktree KUR-1-review: worktree removed, build copy NOT touched.
	prepRev, err := r.repo.Prepare(context.Background(), repo.PrepareRequest{
		RepoName: "acme/fresh", CloneURL: cloneURL, DefaultBranch: "main",
		Branch: "kura/kur-1", IssueKey: "KUR-1", WorktreeKey: "KUR-1-review", ReadToken: fs.gitToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Unpushed worktree KUR-2: worktree KEPT, build copy REMOVED.
	prepDirty, err := r.repo.Prepare(context.Background(), repo.PrepareRequest{
		RepoName: "acme/fresh", CloneURL: cloneURL, DefaultBranch: "main",
		Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: fs.gitToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prepDirty.WorktreeDir, "unsaved.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	oldTime := now.Add(-4 * 24 * time.Hour).UnixMilli()
	r.saveWorktreeRecord(worktreeRecord{
		IssueKey: "KUR-1", WorktreeKey: "KUR-1-2", RepoName: "acme/fresh",
		Branch: "kura/kur-1-2", DefaultBranch: "main", BaseOID: prepFresh.BaseOID, FinishedAt: oldTime,
	})
	r.saveWorktreeRecord(worktreeRecord{
		IssueKey: "KUR-1", WorktreeKey: "KUR-1-review", RepoName: "acme/fresh",
		Branch: "kura/kur-1", DefaultBranch: "main", BaseOID: prepRev.BaseOID, FinishedAt: oldTime,
	})
	r.saveWorktreeRecord(worktreeRecord{
		IssueKey: "KUR-2", RepoName: "acme/fresh",
		Branch: "kura/kur-2", DefaultBranch: "main", BaseOID: prepDirty.BaseOID, FinishedAt: oldTime,
	})

	r.cleanupWorktrees(context.Background(), false)

	if _, err := os.Stat(prepFresh.WorktreeDir); !os.IsNotExist(err) {
		t.Fatalf("expected fresh-start worktree removed")
	}
	if _, err := os.Stat(prepRev.WorktreeDir); !os.IsNotExist(err) {
		t.Fatalf("expected review worktree removed")
	}
	if _, err := os.Stat(prepDirty.WorktreeDir); err != nil {
		t.Fatalf("unpushed worktree must be kept: %v", err)
	}
	r.wtMu.Lock()
	reason := r.worktrees["KUR-2"].UnpushedReason
	r.wtMu.Unlock()
	if reason == "" {
		t.Fatal("expected unpushed reason recorded")
	}
	got := strings.Join(removedCopies, ",")
	if !strings.Contains(got, "proj-1/KUR-1-2") || !strings.Contains(got, "proj-2/KUR-2") || strings.Contains(got, "KUR-1-review") {
		t.Fatalf("unexpected removed build copies: %v", removedCopies)
	}
}

// The branch of an issue is named after its ID. Finished work on it was shown as not pushed, for every issue.
func TestFinishedWorkOnABranchNamedAfterTheIDIsNotShownAsUnsaved(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_id")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/fresh")
	r, err := New(Options{Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_id", Name: "r"}})
	if err != nil {
		t.Fatal(err)
	}
	const id, branch = "01a2b006-36ac-711d-8c5b-5f2babf1f253", "kura/5f2babf1f253"
	prep, err := r.repo.Prepare(context.Background(), repo.PrepareRequest{
		RepoName: "acme/fresh", CloneURL: cloneURL, DefaultBranch: "main",
		Branch: branch, IssueID: id, IssueKey: "KUR-1", ReadToken: fs.gitToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	j := &runningJob{runner: r, job: Job{
		ID: "j1", Issue: JobIssue{ID: id, Key: "KUR-1"}, Project: JobProject{ID: "p1", Key: "KUR"},
		Repo: &JobRepo{Name: "acme/fresh", DefaultBranch: "main", Branch: branch},
	}}
	j.state.BaseOID = prep.BaseOID
	j.updateWorktreeRecord(true)
	if got := r.unpushedWorktreesSnapshot(); len(got) != 0 {
		t.Fatalf("finished work without changes is shown as unsaved: %+v", got)
	}

	// What a runner before this version wrote is looked at again.
	key := j.worktreeKey()
	rec := r.worktrees[key]
	rec.UnpushedReason = repo.InvalidBranchReason
	r.saveWorktreeRecord(rec)
	r.cleanupWorktrees(context.Background(), false)
	if got := r.unpushedWorktreesSnapshot(); len(got) != 0 {
		t.Fatalf("the old mark stays: %+v", got)
	}

	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "unsaved.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	j.updateWorktreeRecord(true)
	if got := r.unpushedWorktreesSnapshot(); len(got) != 1 || got[0].Reason != "uncommitted changes" {
		t.Fatalf("real unsaved work has to be shown: %+v", got)
	}

	// A record without the number of its commits gets it, or nobody can confirm the removal.
	if _, err := r.repo.CommitTurn(context.Background(), repo.CommitRequest{
		RepoName: "acme/fresh", DefaultBranch: "main", Branch: branch, IssueID: id, IssueKey: "KUR-1",
		WorktreeKey: key, Message: "feat: keep", AuthorName: "Agent", AuthorEmail: "agent@example.com",
	}); err != nil {
		t.Fatal(err)
	}
	rec = r.worktrees[key]
	rec.UnpushedReason, rec.UnpushedCommits = repo.UnpushedCommitsReason, 0
	r.saveWorktreeRecord(rec)
	r.cleanupWorktrees(context.Background(), false)
	if got := r.unpushedWorktreesSnapshot(); len(got) != 1 || got[0].Commits != 1 {
		t.Fatalf("the number of commits is missing: %+v", got)
	}
}

func TestNeedFullTriggersExactlyOneFullSyncAndDoubleNeedFullFails(t *testing.T) {
	base := t.TempDir()
	rm, err := repo.NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
	if err != nil {
		t.Fatal(err)
	}
	repoPath := filepath.Join(rm.ReposDir, "org", "app.git")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v: %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(rm.WorkDir, "KUR-NF"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := rm.WriteBuildFile("KUR-NF", buildproto.FileEntry{Path: "a.go", Mode: "100644"}, []byte("package a\n")); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var calls int
	var fullFlags []bool
	var alwaysNeedFull bool
	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var req buildproto.WorkerMsg
			if buildproto.ReadFrame(c, &req) != nil {
				c.Close()
				continue
			}
			mu.Lock()
			calls++
			fullFlags = append(fullFlags, req.FullSync)
			keepNF := alwaysNeedFull
			mu.Unlock()
			for {
				var m buildproto.WorkerMsg
				if buildproto.ReadFrame(c, &m) != nil || m.Type == buildproto.MsgRunStart {
					break
				}
			}
			if keepNF || !req.FullSync {
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgNeedFull, ID: req.ID, NeedFull: true})
			} else {
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, ID: req.ID, ExitCode: 0})
			}
			c.Close()
		}
	}()

	bm := newTestBuildManager(t, 1)
	bm.r.repo = rm
	bm.client = &BuildWorkerClient{Socket: sock}
	bm.setCopyState("KUR-NF", buildCopyState{
		ProjectID: "proj-kur",
		Entries:   map[string]repo.TreeEntry{"a.go": {Mode: "100644", OID: "deadbeef"}},
		RepoName:  "org/app",
	})
	regCtx, regCancel := context.WithCancel(context.Background())
	defer regCancel()
	reg := &buildJobReg{
		workKey: "KUR-NF",
		job:     Job{ID: "j1", Issue: JobIssue{ID: "i1", Key: "KUR-NF"}, Project: JobProject{ID: "proj-kur", Key: "KUR"}, Repo: &JobRepo{Name: "org/app"}},
		ctx:     regCtx,
		cancel:  regCancel,
	}
	it := &buildQueueItem{id: "b1", reg: reg, command: "ok", timeoutSec: 30, state: "running", ready: make(chan struct{}), done: make(chan struct{}), outputPath: filepath.Join(base, "b1.log")}
	resp := bm.execOnWorker(it)
	mu.Lock()
	gotCalls := calls
	gotFlags := append([]bool(nil), fullFlags...)
	mu.Unlock()
	if !resp.OK || gotCalls != 2 || gotFlags[0] || !gotFlags[1] {
		t.Fatalf("expected delta -> one full sync retry, got ok=%v calls=%d fullFlags=%v err=%q", resp.OK, gotCalls, gotFlags, resp.Error)
	}

	// If worker keeps returning NeedFull, fail cleanly instead of returning exit 0.
	mu.Lock()
	calls = 0
	fullFlags = nil
	alwaysNeedFull = true
	mu.Unlock()
	bm.setCopyState("KUR-NF", buildCopyState{ProjectID: "proj-kur", Entries: map[string]repo.TreeEntry{}, RepoName: "org/app"})
	it2 := &buildQueueItem{id: "b2", reg: reg, command: "ok", timeoutSec: 30, state: "running", ready: make(chan struct{}), done: make(chan struct{}), outputPath: filepath.Join(base, "b2.log")}
	resp2 := bm.execOnWorker(it2)
	mu.Lock()
	gotCalls = calls
	mu.Unlock()
	if resp2.OK || resp2.State != "failed" || gotCalls != 2 {
		t.Fatalf("expected failed after double NeedFull, got ok=%v state=%s calls=%d err=%q", resp2.OK, resp2.State, gotCalls, resp2.Error)
	}
}

func TestPruneOldCodexVersionsKeepsCurrentAndRunning(t *testing.T) {
	base := t.TempDir()
	shareDir := filepath.Join(base, "share")
	binDir := filepath.Join(base, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, ver := range []string{"0.1.0", "0.2.0", "0.3.0"} {
		bin := filepath.Join(shareDir, "codex", ver, "bin", "codex")
		if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Current symlink points to 0.3.0; running job uses 0.2.0; 0.1.0 must be pruned.
	if err := os.Symlink(filepath.Join(shareDir, "codex", "0.3.0", "bin", "codex"), filepath.Join(binDir, "codex")); err != nil {
		t.Fatal(err)
	}
	keep := map[string]bool{filepath.Join(shareDir, "codex", "0.2.0"): true}
	pruneOldCodexVersions(shareDir, binDir, keep)

	if _, err := os.Stat(filepath.Join(shareDir, "codex", "0.1.0")); !os.IsNotExist(err) {
		t.Fatal("expected old 0.1.0 pruned")
	}
	if _, err := os.Stat(filepath.Join(shareDir, "codex", "0.2.0")); err != nil {
		t.Fatal("expected running 0.2.0 kept")
	}
	if _, err := os.Stat(filepath.Join(shareDir, "codex", "0.3.0")); err != nil {
		t.Fatal("expected current 0.3.0 kept")
	}
}

func TestGCIdleReposRespectsIntervalAndAlternatesGuard(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	r, err := New(Options{
		Dir:    dir,
		Config: Config{ServerURL: "https://kura.example", Token: "t", Name: "r"},
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	repoPath := filepath.Join(r.reposDir, "acme", "app.git")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v: %s", err, out)
	}

	// Worktree with alternates must block GC.
	altFile := filepath.Join(r.workDir, "KUR-1", ".git", "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(altFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(altFile, []byte(filepath.Join(repoPath, "objects")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ran, err := r.repo.GCBareRepo(context.Background(), "acme/app"); err == nil || ran {
		t.Fatalf("expected GC refused when worktree has alternates, got ran=%v err=%v", ran, err)
	}
	_ = os.RemoveAll(filepath.Join(r.workDir, "KUR-1"))

	// Without alternates, gcIdleRepos runs once and skips subsequent call within 24h.
	r.gcIdleRepos(context.Background())
	r.repoGCMu.Lock()
	first := r.repoGC["acme/app"]
	r.repoGCMu.Unlock()
	if first != now.UnixMilli() {
		t.Fatalf("expected repoGC timestamp recorded, got %d", first)
	}

	now = now.Add(12 * time.Hour)
	r.gcIdleRepos(context.Background())
	r.repoGCMu.Lock()
	second := r.repoGC["acme/app"]
	r.repoGCMu.Unlock()
	if second != first {
		t.Fatalf("expected GC skipped within 24h, got %d -> %d", first, second)
	}
}

func TestCleanupEnforcesLimitWithLogsAndPartialDirSize(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_lim")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/lim")
	dir := t.TempDir()
	now := time.Date(2026, 12, 29, 10, 40, 0, 0, time.UTC)
	var logBuf bytes.Buffer
	r, err := New(Options{
		Dir:    dir,
		Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_lim", Name: "r", WorktreeDays: 3, DiskLimitGB: 1},
		Now:    func() time.Time { return now },
		Log:    slog.New(slog.NewTextHandler(&logBuf, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	makeWT := func(key, branch string, age time.Duration) repo.PrepareResult {
		prep, err := r.repo.Prepare(context.Background(), repo.PrepareRequest{
			RepoName: "acme/lim", CloneURL: cloneURL, DefaultBranch: "main",
			Branch: branch, IssueKey: key, ReadToken: fs.gitToken,
		})
		if err != nil {
			t.Fatal(err)
		}
		r.saveWorktreeRecord(worktreeRecord{
			IssueKey: key, RepoName: "acme/lim", Branch: branch,
			DefaultBranch: "main", BaseOID: prep.BaseOID, FinishedAt: now.Add(-age).UnixMilli(),
		})
		return prep
	}
	cleanOld := makeWT("KUR-1", "kura/kur-1", 48*time.Hour)
	cleanNew := makeWT("KUR-2", "kura/kur-2", 24*time.Hour)
	dirty := makeWT("KUR-3", "kura/kur-3", 72*time.Hour)
	if err := os.WriteFile(filepath.Join(dirty.WorktreeDir, "unsaved.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	checkPerm := os.Geteuid() != 0
	if checkPerm {
		blocked := filepath.Join(dir, "unreadable")
		if err := os.Mkdir(blocked, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(blocked, 0o700) })
		if err := os.Chmod(blocked, 0o000); err != nil {
			t.Fatal(err)
		}
	}

	r.cleanupWorktreesTo(context.Background(), false, 1)

	if _, err := os.Stat(cleanOld.WorktreeDir); !os.IsNotExist(err) {
		t.Fatalf("expected clean worktree KUR-1 removed under disk limit")
	}
	if _, err := os.Stat(cleanNew.WorktreeDir); !os.IsNotExist(err) {
		t.Fatalf("expected clean worktree KUR-2 removed under disk limit")
	}
	if _, err := os.Stat(dirty.WorktreeDir); err != nil {
		t.Fatalf("unpushed worktree KUR-3 must stay: %v", err)
	}
	if r.diskUsedBytes.Load() <= 0 {
		t.Fatalf("expected positive diskUsedBytes, got %d", r.diskUsedBytes.Load())
	}
	logs := logBuf.String()
	if checkPerm && !strings.Contains(logs, "could not measure runner disk usage") {
		t.Fatalf("expected warning for partial DirSize error, got logs:\n%s", logs)
	}
	if !strings.Contains(logs, "removed worktrees for disk limit") || !strings.Contains(logs, "count=2") {
		t.Fatalf("expected pass 2 removal log with count=2, got logs:\n%s", logs)
	}
	if !strings.Contains(logs, "runner disk usage is over limit") || !strings.Contains(logs, "kept_count=1") {
		t.Fatalf("expected over-limit warning with kept_count=1, got logs:\n%s", logs)
	}
}

func TestGCIdleReposRunsWhileRepoHasActiveJobAndSkipsBusyLocks(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1_700_000_000, 0)
	var logBuf bytes.Buffer
	r, err := New(Options{
		Dir:    dir,
		Config: Config{ServerURL: "https://kura.example", Token: "t", Name: "r"},
		Now:    func() time.Time { return now },
		Log:    slog.New(slog.NewTextHandler(&logBuf, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	repoPath := filepath.Join(r.reposDir, "acme", "busy.git")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v: %s", err, out)
	}

	// Simulate an active job holding the shared repo-use lock and present in r.active.
	tbl := ownerTableLockPath(r.stateDir)
	useLock, ok, err := repo.AcquireOwnerLock(tbl, repoUseLockPath(r.stateDir, "acme/busy"), true)
	if err != nil || !ok {
		t.Fatalf("acquire shared repo-use lock: ok=%v err=%v", ok, err)
	}
	defer repo.ReleaseOwnerLock(tbl, useLock)
	r.mu.Lock()
	r.active["j-busy"] = &runningJob{job: Job{ID: "j-busy", Repo: &JobRepo{Name: "acme/busy"}}}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.active, "j-busy")
		r.mu.Unlock()
	}()

	// When another gc holds repo-gc-<hash>.lock, skip without recording a timestamp.
	gcLock, ok, err := repo.AcquireOwnerLock(tbl, repoGCLockPath(r.stateDir, "acme/busy"), false)
	if err != nil || !ok {
		t.Fatalf("acquire repo-gc lock: ok=%v err=%v", ok, err)
	}
	r.gcIdleRepos(context.Background())
	repo.ReleaseOwnerLock(tbl, gcLock)
	if got := readRepoGCStateLocked(r.stateDir)["acme/busy"]; got != 0 {
		t.Fatalf("expected GC skipped while repo-gc lock held, got %d", got)
	}

	// With only the active job holding repo-use shared, gc gets its turn.
	r.gcIdleRepos(context.Background())
	if got := readRepoGCStateLocked(r.stateDir)["acme/busy"]; got != now.UnixMilli() {
		t.Fatalf("expected GC to run while job stays active on repo, got %d want %d", got, now.UnixMilli())
	}
	logs := logBuf.String()
	if !strings.Contains(logs, "packed bare repository") || !strings.Contains(logs, "duration_ms=") {
		t.Fatalf("expected packed bare repository log with duration_ms, got:\n%s", logs)
	}
}

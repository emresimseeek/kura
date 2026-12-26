package repo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func TestSameKeyOtherRepositoryNotReused(t *testing.T) {
	t.Parallel()
	const tok = "secret_git_token_f1"
	srv := newGitHTTPServer(t, tok)
	bareX, _ := srv.createRepo(t, "alpha/private", "main")
	bareY, _ := srv.createRepo(t, "beta/public", "main")

	seed := t.TempDir()
	runPlainGit(t, "", "clone", bareX, seed)
	runPlainGit(t, seed, "config", "user.name", "Seed")
	runPlainGit(t, seed, "config", "user.email", "seed@example.test")
	if err := os.WriteFile(filepath.Join(seed, "only-in-alpha.txt"), []byte("alpha source\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "only-in-alpha.txt")
	runPlainGit(t, seed, "commit", "-m", "alpha")
	runPlainGit(t, seed, "push", bareX, "HEAD:refs/heads/main")

	// Clean copy of alpha/private is removed and cloned fresh for beta/public.
	m := newTestManager(t)
	ctx := context.Background()
	prepX, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "alpha/private", CloneURL: srv.url("alpha/private"),
		DefaultBranch: "main", Branch: "kura/app-1", IssueKey: "APP-1", ReadToken: tok,
	})
	if err != nil {
		t.Fatal(err)
	}
	prepY, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "beta/public", CloneURL: srv.url("beta/public"),
		DefaultBranch: "main", Branch: "kura/app-1", IssueKey: "APP-1", ReadToken: tok,
	})
	if err != nil {
		t.Fatalf("second Prepare: %v", err)
	}
	if prepY.Reused || !prepY.Replaced || prepY.Displaced != nil {
		t.Fatalf("expected clean alpha copy replaced without reuse or displacement, got %+v", prepY)
	}
	if _, err := os.Stat(filepath.Join(prepY.WorktreeDir, "only-in-alpha.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("alpha file leaked into beta worktree: err=%v", err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "beta/public", DefaultBranch: "main", Branch: "kura/app-1",
		IssueKey: "APP-1", Message: "APP-1 work", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatalf("CommitTurn: %v", err)
	}
	if _, err := m.Push(ctx, PushRequest{
		RepoName: "beta/public", CloneURL: srv.url("beta/public"), DefaultBranch: "main",
		Branch: "kura/app-1", IssueKey: "APP-1", BaseOID: prepY.BaseOID, PushToken: tok,
	}); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if out, err := runPlainGitErr(bareY, "ls-tree", "-r", "--name-only", "refs/heads/kura/app-1"); err == nil && strings.Contains(out, "only-in-alpha.txt") {
		t.Fatalf("alpha file pushed to beta/public:\n%s", out)
	}

	// Dirty copy of alpha/private is moved aside and reported as displaced instead of deleted.
	if _, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "alpha/private", CloneURL: srv.url("alpha/private"),
		DefaultBranch: "main", Branch: "kura/app-1", IssueKey: "APP-1", ReadToken: tok,
	}); err != nil {
		t.Fatalf("Prepare alpha dirty: %v", err)
	}
	if err := os.WriteFile(filepath.Join(prepX.WorktreeDir, "unsaved.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepY2, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "beta/public", CloneURL: srv.url("beta/public"),
		DefaultBranch: "main", Branch: "kura/app-1", IssueKey: "APP-1", ReadToken: tok,
	})
	if err != nil {
		t.Fatalf("Prepare beta after dirty alpha: %v", err)
	}
	if prepY2.Reused || !prepY2.Replaced || prepY2.Displaced == nil {
		t.Fatalf("expected dirty alpha copy moved aside, got %+v", prepY2)
	}
	if prepY2.Displaced.RepoName != "alpha/private" || prepY2.Displaced.Reason == "" {
		t.Fatalf("unexpected displaced metadata: %+v", prepY2.Displaced)
	}
	asidePath := filepath.Join(m.WorkDir, prepY2.Displaced.WorktreeKey)
	if got, err := os.ReadFile(filepath.Join(asidePath, "unsaved.txt")); err != nil || string(got) != "keep\n" {
		t.Fatalf("displaced unpushed work lost: %q err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(prepY2.WorktreeDir, "only-in-alpha.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("alpha file leaked into beta worktree after displacement: err=%v", err)
	}
}

func runPlainGitErr(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + nullDevice,
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestMissingRecordAndChangedIssueIDNotReused(t *testing.T) {
	t.Parallel()
	const tok = "secret_git_token_meta"
	srv := newGitHTTPServer(t, tok)
	srv.createRepo(t, "acme/one", "main")
	m := newTestManager(t)
	ctx := context.Background()

	// Pre-existing folder with no record in state/worktree-meta/ must be moved aside.
	orphanDir := filepath.Join(m.WorkDir, "APP-9")
	if err := os.MkdirAll(orphanDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "mystery.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/one", CloneURL: srv.url("acme/one"),
		DefaultBranch: "main", Branch: "kura/app-9", IssueKey: "APP-9", ReadToken: tok,
	})
	if err != nil {
		t.Fatalf("Prepare over orphan dir: %v", err)
	}
	if prep.Reused || prep.Displaced == nil || !prep.Displaced.MetaMissing || prep.Displaced.Reason != "missing worktree record" {
		t.Fatalf("expected orphan dir displaced as missing worktree record, got %+v", prep)
	}
	if got, err := os.ReadFile(filepath.Join(m.WorkDir, prep.Displaced.WorktreeKey, "mystery.txt")); err != nil || string(got) != "keep\n" {
		t.Fatalf("orphan file lost: %q err=%v", got, err)
	}

	// Same folder with a different issue ID is not reused, reopened, or committed.
	if _, err := m.ReopenExistingFor(ctx, "acme/one", "", "other-issue", "APP-9", "APP-9", "kura/app-9", "main", nil); !errors.Is(err, ErrTamperedWorktree) {
		t.Fatalf("expected ReopenExistingFor mismatch rejected, got %v", err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/one", DefaultBranch: "main", Branch: "kura/app-9",
		IssueID: "other-issue", IssueKey: "APP-9", WorktreeKey: "APP-9",
		Message: "bad", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); !errors.Is(err, ErrTamperedWorktree) {
		t.Fatalf("expected CommitTurn mismatch rejected, got %v", err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/other", DefaultBranch: "main", Branch: "kura/app-9",
		IssueKey: "APP-9", WorktreeKey: "APP-9",
		Message: "bad", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); !errors.Is(err, ErrTamperedWorktree) {
		t.Fatalf("expected CommitTurn repo mismatch rejected, got %v", err)
	}

	// Prepare with a different GitHub repo ID must not reuse the folder even if repo name matches.
	prepGH, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/one", RepoID: RepoIdentity(100, "acme/one"), CloneURL: srv.url("acme/one"),
		DefaultBranch: "main", Branch: "kura/app-9", IssueID: "01941234-5678-7abc-8def-111111111111",
		IssueKey: "APP-9", ReadToken: tok,
	})
	if err != nil {
		t.Fatalf("Prepare gh 100: %v", err)
	}
	prepGH2, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/one", RepoID: RepoIdentity(200, "acme/one"), CloneURL: srv.url("acme/one"),
		DefaultBranch: "main", Branch: "kura/app-9", IssueID: "01941234-5678-7abc-8def-111111111111",
		IssueKey: "APP-9", ReadToken: tok,
	})
	if err != nil {
		t.Fatalf("Prepare gh 200: %v", err)
	}
	if prepGH2.Reused || !prepGH2.Replaced || prepGH2.WorktreeKey != prepGH.WorktreeKey {
		t.Fatalf("expected gh repo ID change to replace folder, got %+v", prepGH2)
	}
}

func TestRepoIdentityAndWorktreeKeyNaming(t *testing.T) {
	t.Parallel()
	if got := WorktreeKey("APP-1", "01941234-5678-7abc-8def-1234567890ab", "kura/app-1", nil, false); got != "APP-1-1234567890ab" {
		t.Fatalf("unexpected normal key: %q", got)
	}
	if got := WorktreeKey("", "01941234-5678-7abc-8def-1234567890ab", "", nil, false); got != "talk-1234567890ab" {
		t.Fatalf("unexpected talk key: %q", got)
	}
	if got := WorktreeKey("APP-1", "01941234-5678-7abc-8def-1234567890ab", "kura/app-1-2", nil, false); got != "APP-1-1234567890ab-2" {
		t.Fatalf("unexpected retry key: %q", got)
	}
	if got := WorktreeKey("APP-1", "01941234-5678-7abc-8def-1234567890ab", "kura/app-1", nil, true); got != "APP-1-1234567890ab-review" {
		t.Fatalf("unexpected review key: %q", got)
	}
	longKey := WorktreeKey(strings.Repeat("A", 50)+"-123", "01941234-5678-7abc-8def-1234567890ab", "kura/x", nil, true)
	if len(longKey) > maxWorktreeKeyLen || ValidateIssueKey(longKey) != nil || buildproto.ValidateWorkKey(longKey) != nil {
		t.Fatalf("long key invalid: %q (len=%d)", longKey, len(longKey))
	}
	unsafeID := WorktreeKey("APP-1", "../escape/id", "kura/app-1", nil, false)
	if ValidateIssueKey(unsafeID) != nil || buildproto.ValidateWorkKey(unsafeID) != nil {
		t.Fatalf("unsafe ID key invalid: %q", unsafeID)
	}
	if !SameRepo(RepoIdentity(42, "a/old"), "a/old", RepoIdentity(42, "a/new"), "a/new") {
		t.Fatal("same GitHub repo ID must match across rename")
	}
	if SameRepo(RepoIdentity(42, "a/one"), "a/one", RepoIdentity(0, "a/one"), "a/one") {
		t.Fatal("GitHub ID must not match bare repo name")
	}
	if SameRepo(RepoIdentity(42, "a/one"), "a/one", RepoIdentity(43, "a/one"), "a/one") {
		t.Fatal("different GitHub IDs must not match")
	}
}

func TestWorktreeConfigNeverRunsCommandAndIgnoresAlternates(t *testing.T) {
	t.Parallel()
	const tok = "secret_git_token_f2"
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/sec", "main")

	// A separate repository holding an object that must never enter acme/sec.
	otherBare := filepath.Join(t.TempDir(), "other.git")
	runPlainGit(t, "", "init", "--bare", otherBare)
	otherSeed := t.TempDir()
	runPlainGit(t, "", "clone", otherBare, otherSeed)
	runPlainGit(t, otherSeed, "config", "user.name", "Other")
	runPlainGit(t, otherSeed, "config", "user.email", "other@example.test")
	if err := os.WriteFile(filepath.Join(otherSeed, "secret-other.txt"), []byte("other-repo-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, otherSeed, "add", "secret-other.txt")
	runPlainGit(t, otherSeed, "commit", "-m", "other")
	runPlainGit(t, otherSeed, "push", otherBare, "HEAD:refs/heads/main")
	otherBlob := strings.TrimSpace(runPlainGit(t, otherBare, "rev-parse", "refs/heads/main:secret-other.txt"))

	m := newTestManager(t)
	ctx := context.Background()
	req := PrepareRequest{
		RepoName: "acme/sec", CloneURL: srv.url("acme/sec"), DefaultBranch: "main",
		Branch: "kura/kur-3", IssueKey: "KUR-3", ReadToken: tok,
	}
	prep, err := m.Prepare(ctx, req)
	if err != nil {
		t.Fatal(err)
	}

	// Origin remote, refs/remotes, and FETCH_HEAD must be stripped without calling git on wt/.git.
	if rem := strings.TrimSpace(runPlainGit(t, prep.WorktreeDir, "remote")); rem != "" {
		t.Fatalf("expected no remote in worktree, got %q", rem)
	}
	if _, err := os.Lstat(filepath.Join(prep.WorktreeDir, ".git", "refs", "remotes")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected refs/remotes removed, got err=%v", err)
	}

	// Poison work/KUR-3/.git/config and objects/info/alternates.
	marker := filepath.Join(t.TempDir(), "ran-outside")
	repoPath := filepath.Join(m.ReposDir, "acme", "sec.git")
	cfg := filepath.Join(prep.WorktreeDir, ".git", "config")
	add := "\n[protocol \"ext\"]\n\tallow = always\n[url \"ext::sh -c touch% " + marker + "\"]\n\tinsteadOf = " + repoPath + "\n"
	f, err := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(add); err != nil {
		t.Fatal(err)
	}
	f.Close()

	altFile := filepath.Join(prep.WorktreeDir, ".git", "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(altFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(altFile, []byte(filepath.Join(otherBare, "objects")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Advance upstream main so refreshWorktreeDefaultRef packs and writes the new ref.
	seed := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Up")
	runPlainGit(t, seed, "config", "user.email", "up@example.test")
	if err := os.WriteFile(filepath.Join(seed, "upstream.txt"), []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "upstream.txt")
	runPlainGit(t, seed, "commit", "-m", "v2")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	nextMain := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

	if _, err := m.Prepare(ctx, req); err != nil {
		t.Fatalf("second Prepare: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("command from work/KUR-3/.git/config executed: %s exists", marker)
	}
	wtMain := strings.TrimSpace(runPlainGit(t, prep.WorktreeDir, "rev-parse", "refs/heads/main"))
	if wtMain != nextMain {
		t.Fatalf("expected refreshed refs/heads/main %s, got %s", nextMain, wtMain)
	}

	// Commit and push must never pull objects from the worktree's alternates.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "ok.txt"), []byte("clean\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/sec", DefaultBranch: "main", Branch: "kura/kur-3",
		IssueKey: "KUR-3", Message: "KUR-3 clean", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatalf("CommitTurn: %v", err)
	}
	if _, err := m.Push(ctx, PushRequest{
		RepoName: "acme/sec", CloneURL: srv.url("acme/sec"), DefaultBranch: "main",
		Branch: "kura/kur-3", IssueKey: "KUR-3", BaseOID: prep.BaseOID, PushToken: tok,
	}); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if _, err := runPlainGitErr(bare, "cat-file", "-e", otherBlob); err == nil {
		t.Fatalf("object %s from alternate repo leaked into pushed bare repo", otherBlob)
	}
}

// Not parallel: testBeforeRootWrite is one for the whole package, and other tests write too.
func TestRootBlocksSymlinkSwapOnWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix symlink swap test")
	}
	const tok = "secret_git_token_f6"
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/root", "main")
	m := newTestManager(t)
	ctx := context.Background()

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/root", CloneURL: srv.url("acme/root"), DefaultBranch: "main",
		Branch: "kura/kur-6", IssueKey: "KUR-6", ReadToken: tok,
	})
	if err != nil {
		t.Fatal(err)
	}

	swapParent := func(wtDir, relDir string, outside string) func() {
		return func() {
			p := filepath.Join(wtDir, relDir)
			bak := p + ".bak"
			if err := os.Rename(p, bak); err != nil {
				t.Errorf("swap rename: %v", err)
				return
			}
			if err := os.Symlink(outside, p); err != nil {
				t.Errorf("swap symlink: %v", err)
			}
		}
	}
	restoreParent := func(wtDir, relDir string) {
		p := filepath.Join(wtDir, relDir)
		bak := p + ".bak"
		_ = os.Remove(p)
		_ = os.Rename(bak, p)
	}
	defer func() { testBeforeRootWrite = nil }()

	// 1. WriteBuildFile regular file race.
	outside1 := t.TempDir()
	parent1 := filepath.Join(prep.WorktreeDir, "a")
	if err := os.MkdirAll(parent1, 0o755); err != nil {
		t.Fatal(err)
	}
	swapped := false
	testBeforeRootWrite = func(rel string) {
		if rel == "a/claude" && !swapped {
			swapped = true
			swapParent(prep.WorktreeDir, "a", outside1)()
		}
	}
	err = m.WriteBuildFile("KUR-6", buildproto.FileEntry{Path: "a/claude", Mode: "100755"}, []byte("evil"))
	restoreParent(prep.WorktreeDir, "a")
	testBeforeRootWrite = nil
	if err == nil {
		t.Fatal("expected WriteBuildFile to fail when parent became symlink outside root")
	}
	if entries, _ := os.ReadDir(outside1); len(entries) != 0 {
		t.Fatalf("WriteBuildFile escaped outside worktree: %v", entries)
	}

	// 2. WriteBuildFile symlink creation race.
	outside2 := t.TempDir()
	swapped = false
	testBeforeRootWrite = func(rel string) {
		if rel == "a/link" && !swapped {
			swapped = true
			swapParent(prep.WorktreeDir, "a", outside2)()
		}
	}
	err = m.WriteBuildFile("KUR-6", buildproto.FileEntry{Path: "a/link", Mode: "120000", Target: "../README.md"}, nil)
	restoreParent(prep.WorktreeDir, "a")
	testBeforeRootWrite = nil
	if err == nil {
		t.Fatal("expected WriteBuildFile symlink to fail when parent became symlink outside root")
	}
	if entries, _ := os.ReadDir(outside2); len(entries) != 0 {
		t.Fatalf("WriteBuildFile symlink escaped outside worktree: %v", entries)
	}

	// 3. DeleteBuildPath race.
	outside3 := t.TempDir()
	victim := filepath.Join(outside3, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent1, "victim.txt"), []byte("wt"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapped = false
	testBeforeRootWrite = func(rel string) {
		if rel == "a/victim.txt" && !swapped {
			swapped = true
			swapParent(prep.WorktreeDir, "a", outside3)()
		}
	}
	err = m.DeleteBuildPath("KUR-6", "a/victim.txt")
	restoreParent(prep.WorktreeDir, "a")
	testBeforeRootWrite = nil
	if err == nil {
		t.Fatal("expected DeleteBuildPath to fail when parent became symlink outside root")
	}
	if got, err := os.ReadFile(victim); err != nil || string(got) != "keep" {
		t.Fatalf("DeleteBuildPath escaped outside worktree: %q err=%v", got, err)
	}

	// 4. ResetWorktree restore (streamBlobsToFiles) race, plus legitimate git symlink preservation.
	other := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, other)
	runPlainGit(t, other, "config", "user.name", "Other")
	runPlainGit(t, other, "config", "user.email", "other@example.test")
	if err := os.MkdirAll(filepath.Join(other, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "sub", "tracked.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../README.md", filepath.Join(other, "sub", "goodlink")); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, other, "add", "sub/tracked.txt", "sub/goodlink")
	runPlainGit(t, other, "commit", "-m", "add sub")
	runPlainGit(t, other, "push", bare, "HEAD:refs/heads/main")
	targetOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

	if _, _, err := m.FetchRemoteBranch(ctx, "acme/root", srv.url("acme/root"), "main", "kura/kur-6", "KUR-6", tok); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Integrate(ctx, IntegrateRequest{
		RepoName: "acme/root", DefaultBranch: "main", Branch: "kura/kur-6", IssueKey: "KUR-6",
		TargetOID: targetOID, CommitMessage: "c", MergeMessage: "m", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatalf("Integrate add sub: %v", err)
	}
	if linkTarget, err := os.Readlink(filepath.Join(prep.WorktreeDir, "sub", "goodlink")); err != nil || linkTarget != "../README.md" {
		t.Fatalf("expected git symlink preserved, got %q err=%v", linkTarget, err)
	}

	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "sub", "tracked.txt"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside4 := t.TempDir()
	swapped = false
	testBeforeRootWrite = func(rel string) {
		if rel == "sub/tracked.txt" && !swapped {
			swapped = true
			swapParent(prep.WorktreeDir, "sub", outside4)()
		}
	}
	_, err = m.ResetWorktree(ctx, ResetRequest{
		RepoName: "acme/root", DefaultBranch: "main", Branch: "kura/kur-6", IssueKey: "KUR-6",
	})
	restoreParent(prep.WorktreeDir, "sub")
	testBeforeRootWrite = nil
	if err == nil {
		t.Fatal("expected ResetWorktree to fail when parent became symlink outside root")
	}
	if entries, _ := os.ReadDir(outside4); len(entries) != 0 {
		t.Fatalf("ResetWorktree streamBlobsToFiles escaped outside worktree: %v", entries)
	}

	// 5. Conflict-marker check never follows a symlink.
	outsideSecret := filepath.Join(t.TempDir(), "conflict.txt")
	if err := os.WriteFile(outsideSecret, []byte("<<<<<<< ours\nx\n>>>>>>> theirs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(prep.WorktreeDir, "sub", "tracked.txt"))
	if err := os.Symlink(outsideSecret, filepath.Join(prep.WorktreeDir, "sub", "tracked.txt")); err != nil {
		t.Fatal(err)
	}
	wtRoot, err := m.openWorktreeRoot("KUR-6")
	if err != nil {
		t.Fatal(err)
	}
	defer wtRoot.Close()
	has, err := hasConflictMarkers(wtRoot, "sub/tracked.txt")
	if err != nil || has {
		t.Fatalf("expected symlinked conflict file ignored, got has=%v err=%v", has, err)
	}
}

func TestPrepareRefusesForeignExistingRemoteBranch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const tok = "secret_git_token_foreign"
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/pub", "main")
	foreignID := "01a2af9e-b3c4-79d5-8a0c-b8d2a90b8ad8"
	branch := NeutralJobBranch(foreignID)

	seed := t.TempDir()
	runPlainGit(t, "", "clone", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Stranger")
	runPlainGit(t, seed, "config", "user.email", "stranger@example.test")
	runPlainGit(t, seed, "checkout", "-b", branch)
	if err := os.WriteFile(filepath.Join(seed, "stranger.txt"), []byte("foreign commit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "stranger.txt")
	runPlainGit(t, seed, "commit", "-m", "foreign change")
	runPlainGit(t, seed, "push", "origin", "HEAD:refs/heads/"+branch)

	m, err := NewManager(t.TempDir(), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetStateDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	_, err = m.Prepare(ctx, PrepareRequest{
		RepoName:        "acme/pub",
		RepoID:          "gh:42",
		CloneURL:        srv.url("acme/pub"),
		DefaultBranch:   "main",
		Branch:          branch,
		IssueID:         foreignID,
		IssueKey:        "NOVA-12",
		ReadToken:       tok,
		ExpectNewBranch: true,
	})
	if !errors.Is(err, ErrRemoteMoved) {
		t.Fatalf("expected ErrRemoteMoved for pre-existing foreign branch, got %v", err)
	}
}

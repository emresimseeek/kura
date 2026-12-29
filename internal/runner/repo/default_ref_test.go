package repo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeDefaultBranchRefAndFreshBase(t *testing.T) {
	t.Parallel()
	const tok = "ghs_default_ref_tok"
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/ref", "main")
	m := newTestManager(t)
	ctx := t.Context()

	first, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/ref",
		CloneURL:      srv.url("acme/ref"),
		DefaultBranch: "main",
		Branch:        "kura/kur-15",
		IssueKey:      "KUR-15",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("first Prepare: %v", err)
	}
	wtGit := filepath.Join(first.WorktreeDir, ".git")
	out, _, err := m.gitRun(ctx, gitOpts{gitDir: wtGit, emptyHome: m.emptyHome}, "rev-parse", "refs/heads/main")
	if err != nil || strings.TrimSpace(out) != first.DefaultOID {
		t.Fatalf("expected local main ref %s in worktree, got %q err=%v", first.DefaultOID, strings.TrimSpace(out), err)
	}

	// Advance default branch on remote; reusing a worktree with no own commits refreshes main and requests fast-forward.
	seed := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Upstream")
	runPlainGit(t, seed, "config", "user.email", "upstream@example.test")
	if err := os.WriteFile(filepath.Join(seed, "upstream.txt"), []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "upstream.txt")
	runPlainGit(t, seed, "commit", "-m", "Upstream change")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	nextMain := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

	second, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/ref",
		CloneURL:      srv.url("acme/ref"),
		DefaultBranch: "main",
		Branch:        "kura/kur-15",
		IssueKey:      "KUR-15",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("second Prepare: %v", err)
	}
	if !second.FastForwardDefault || second.DefaultOID != nextMain {
		t.Fatalf("expected FastForwardDefault to %s, got %+v", nextMain, second)
	}
	out, _, err = m.gitRun(ctx, gitOpts{gitDir: wtGit, emptyHome: m.emptyHome}, "rev-parse", "refs/heads/main")
	if err != nil || strings.TrimSpace(out) != nextMain {
		t.Fatalf("expected refreshed local main ref %s, got %q err=%v", nextMain, strings.TrimSpace(out), err)
	}
}

func TestWorktreeCloneNoLocalAndStackedBaseRef(t *testing.T) {
	t.Parallel()
	const tok = "ghs_nolocal_tok"
	srv := newGitHTTPServer(t, tok)
	bare, mainOID := srv.createRepo(t, "acme/nolocal", "main")
	m := newTestManager(t)
	ctx := t.Context()

	seed := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Dev")
	runPlainGit(t, seed, "config", "user.email", "dev@example.test")

	// Unrelated branch whose objects must not appear in KUR-2's standalone clone.
	runPlainGit(t, seed, "checkout", "-b", "kura/other")
	if err := os.WriteFile(filepath.Join(seed, "other.txt"), []byte("unrelated secret data\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "other.txt")
	runPlainGit(t, seed, "commit", "-m", "other branch")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/other")
	otherOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/other"))

	// Populate the runner's bare repo with kura/other so a --no-hardlinks clone would copy it.
	if _, _, err := m.FetchRemoteBranch(ctx, "acme/nolocal", srv.url("acme/nolocal"), "main", "kura/other", "OTHER", tok); err != nil {
		t.Fatalf("fetch other branch: %v", err)
	}

	// Stacked lower branch kura/kur-1.
	runPlainGit(t, seed, "checkout", "main")
	runPlainGit(t, seed, "checkout", "-b", "kura/kur-1")
	if err := os.WriteFile(filepath.Join(seed, "lower.txt"), []byte("lower-v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "lower.txt")
	runPlainGit(t, seed, "commit", "-m", "lower v1")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-1")
	lower1 := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-1"))

	// Prepare stacked branch kura/kur-2 on top of kura/kur-1.
	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/nolocal",
		CloneURL:      srv.url("acme/nolocal"),
		DefaultBranch: "main",
		BaseBranch:    "kura/kur-1",
		Branch:        "kura/kur-2",
		IssueKey:      "KUR-2",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("Prepare stacked: %v", err)
	}
	wtGit := filepath.Join(prep.WorktreeDir, ".git")
	if _, err := os.Lstat(filepath.Join(wtGit, "objects", "info", "alternates")); !os.IsNotExist(err) {
		t.Fatalf("expected no alternates in clone, err=%v", err)
	}
	if rem := strings.TrimSpace(runPlainGit(t, prep.WorktreeDir, "remote")); rem != "" {
		t.Fatalf("expected no remote in clone, got %q", rem)
	}
	if _, err := runPlainGitErr(prep.WorktreeDir, "cat-file", "-e", otherOID); err == nil {
		t.Fatalf("clone copied unrelated branch commit %s", otherOID)
	}
	if got := strings.TrimSpace(runPlainGit(t, prep.WorktreeDir, "rev-parse", "refs/heads/main")); got != mainOID {
		t.Fatalf("refs/heads/main = %s, want %s", got, mainOID)
	}
	if got := strings.TrimSpace(runPlainGit(t, prep.WorktreeDir, "rev-parse", "refs/heads/kura/kur-1")); got != lower1 {
		t.Fatalf("refs/heads/kura/kur-1 = %s, want %s", got, lower1)
	}

	// Advance kura/kur-1 and reuse kura/kur-2: new base ref objects must be packed into the worktree.
	if err := os.WriteFile(filepath.Join(seed, "lower2.txt"), []byte("lower-v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "lower2.txt")
	runPlainGit(t, seed, "commit", "-m", "lower v2")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-1")
	lower2 := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-1"))

	if _, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/nolocal",
		CloneURL:      srv.url("acme/nolocal"),
		DefaultBranch: "main",
		BaseBranch:    "kura/kur-1",
		Branch:        "kura/kur-2",
		IssueKey:      "KUR-2",
		ReadToken:     tok,
	}); err != nil {
		t.Fatalf("reuse Prepare stacked: %v", err)
	}
	if got := strings.TrimSpace(runPlainGit(t, prep.WorktreeDir, "rev-parse", "refs/heads/kura/kur-1")); got != lower2 {
		t.Fatalf("refreshed refs/heads/kura/kur-1 = %s, want %s", got, lower2)
	}
	if got := strings.TrimSpace(runPlainGit(t, prep.WorktreeDir, "show", lower2+":lower2.txt")); got != "lower-v2" {
		t.Fatalf("expected lower2.txt readable in worktree, got %q", got)
	}
	if _, err := runPlainGitErr(prep.WorktreeDir, "cat-file", "-e", otherOID); err == nil {
		t.Fatalf("reuse leaked unrelated branch commit %s", otherOID)
	}

	// Read-only review copy also stays isolated from kura/other.
	rev, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/nolocal",
		CloneURL:      srv.url("acme/nolocal"),
		DefaultBranch: "main",
		BaseBranch:    "kura/kur-1",
		Branch:        "kura/kur-2",
		IssueKey:      "KUR-2",
		WorktreeKey:   "KUR-2-review",
		ReadOnly:      true,
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("review Prepare: %v", err)
	}
	if _, err := runPlainGitErr(rev.WorktreeDir, "cat-file", "-e", otherOID); err == nil {
		t.Fatalf("review clone copied unrelated branch commit %s", otherOID)
	}

	// Conflict integration with main still produces conflict markers and keeps main readable.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "README.md"), []byte("branch edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "checkout", "main")
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("main edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "README.md")
	runPlainGit(t, seed, "commit", "-m", "main edit")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	reprep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/nolocal",
		CloneURL:      srv.url("acme/nolocal"),
		DefaultBranch: "main",
		BaseBranch:    "kura/kur-1",
		Branch:        "kura/kur-2",
		IssueKey:      "KUR-2",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("Prepare before conflict: %v", err)
	}
	intRes, err := m.Integrate(ctx, IntegrateRequest{
		RepoName:      "acme/nolocal",
		DefaultBranch: "main",
		Branch:        "kura/kur-2",
		IssueKey:      "KUR-2",
		TargetOID:     reprep.DefaultOID,
		CommitMessage: "wip",
		MergeMessage:  "merge main",
		AuthorName:    "Bot",
		AuthorEmail:   "bot@example.test",
	})
	if err != nil || !intRes.Conflicts {
		t.Fatalf("expected conflict on README.md, got %+v err=%v", intRes, err)
	}
	if got := strings.TrimSpace(runPlainGit(t, prep.WorktreeDir, "show", "refs/heads/main:README.md")); got != "main edit" {
		t.Fatalf("expected main README readable in worktree after conflict, got %q", got)
	}
}

package repo

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewWorktreeSeparateAndReset(t *testing.T) {
	t.Parallel()
	const tok = "ghs_review_token_123"
	srv := newGitHTTPServer(t, tok)
	srv.createRepo(t, "acme/review", "main")
	m := newTestManager(t)
	ctx := t.Context()

	author, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/review",
		CloneURL:      srv.url("acme/review"),
		DefaultBranch: "main",
		Branch:        "kura/kur-9",
		IssueKey:      "KUR-9",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("author Prepare: %v", err)
	}
	if err := os.WriteFile(filepath.Join(author.WorktreeDir, "author.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	review, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/review",
		CloneURL:      srv.url("acme/review"),
		DefaultBranch: "main",
		Branch:        "kura/kur-9",
		IssueKey:      "KUR-9",
		WorktreeKey:   "KUR-9-review",
		ReadOnly:      true,
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("review Prepare: %v", err)
	}
	if review.WorktreeDir == author.WorktreeDir {
		t.Fatalf("review worktree must be separate from author worktree: %s", review.WorktreeDir)
	}
	if err := os.WriteFile(filepath.Join(review.WorktreeDir, "README.md"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(review.WorktreeDir, "junk.txt"), []byte("drop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := m.ResetWorktree(ctx, ResetRequest{
		RepoName:      "acme/review",
		DefaultBranch: "main",
		Branch:        "kura/kur-9",
		IssueKey:      "KUR-9",
		WorktreeKey:   "KUR-9-review",
	})
	if err != nil {
		t.Fatalf("ResetWorktree: %v", err)
	}
	if !res.Changed {
		t.Fatal("expected review edits to be discarded")
	}
	if _, err := os.Stat(filepath.Join(author.WorktreeDir, "author.txt")); err != nil {
		t.Fatalf("author worktree must remain untouched: %v", err)
	}
}

func TestReviewPrepareExactCommitFromForeignBranch(t *testing.T) {
	t.Parallel()
	const tok = "ghs_review_ext_token_123"
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/ext", "main")
	m := newTestManager(t)
	ctx := t.Context()

	wt := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, wt)
	runPlainGit(t, wt, "config", "user.name", "Seed")
	runPlainGit(t, wt, "config", "user.email", "seed@example.test")
	runPlainGit(t, wt, "checkout", "-b", "automations")
	if err := os.WriteFile(filepath.Join(wt, "feat.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, wt, "add", "feat.txt")
	runPlainGit(t, wt, "commit", "-m", "add feat")
	h1 := strings.TrimSpace(runPlainGit(t, wt, "rev-parse", "HEAD"))
	runPlainGit(t, wt, "push", bare, "HEAD:refs/heads/automations")

	// Advance automations past h1 and advance main so Prepare must check out exact h1 and diff against new main.
	if err := os.WriteFile(filepath.Join(wt, "newer.txt"), []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, wt, "add", "newer.txt")
	runPlainGit(t, wt, "commit", "-m", "add newer")
	runPlainGit(t, wt, "push", bare, "HEAD:refs/heads/automations")

	runPlainGit(t, wt, "checkout", "main")
	if err := os.WriteFile(filepath.Join(wt, "main.txt"), []byte("main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, wt, "add", "main.txt")
	runPlainGit(t, wt, "commit", "-m", "advance main")
	runPlainGit(t, wt, "push", bare, "HEAD:refs/heads/main")

	// Add an unrelated branch to the runner's bare repo so a --no-hardlinks clone would copy it.
	runPlainGit(t, wt, "checkout", "-b", "kura/other")
	if err := os.WriteFile(filepath.Join(wt, "other.txt"), []byte("unrelated branch data\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, wt, "add", "other.txt")
	runPlainGit(t, wt, "commit", "-m", "other branch")
	runPlainGit(t, wt, "push", bare, "HEAD:refs/heads/kura/other")
	otherOID := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/other"))
	if _, _, err := m.FetchRemoteBranch(ctx, "acme/ext", srv.url("acme/ext"), "main", "kura/other", "OTHER", tok); err != nil {
		t.Fatalf("fetch other branch: %v", err)
	}

	// Review commit is refused for writable prepares and branch requires commit.
	if _, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/ext", CloneURL: srv.url("acme/ext"), DefaultBranch: "main",
		Branch: "kura/kur-10", ReviewBranch: "automations", ReviewPRNumber: 42, ReviewHeadSHA: h1,
		IssueKey: "KUR-10", ReadOnly: false, ReadToken: tok,
	}); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("expected ErrInvalidName for non-read-only review commit, got %v", err)
	}
	if _, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/ext", CloneURL: srv.url("acme/ext"), DefaultBranch: "main",
		Branch: "kura/kur-10", ReviewBranch: "automations",
		IssueKey: "KUR-10", ReadOnly: true, ReadToken: tok,
	}); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("expected ErrInvalidName for review branch without commit, got %v", err)
	}

	review, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/ext", CloneURL: srv.url("acme/ext"), DefaultBranch: "main",
		Branch: "kura/kur-10", ReviewBranch: "automations", ReviewPRNumber: 42, ReviewHeadSHA: h1,
		IssueKey: "KUR-10", WorktreeKey: "KUR-10-review", ReadOnly: true, ReadToken: tok,
	})
	if err != nil {
		t.Fatalf("Prepare review commit: %v", err)
	}
	if got := strings.TrimSpace(runPlainGit(t, review.WorktreeDir, "rev-parse", "HEAD")); got != h1 {
		t.Fatalf("review HEAD = %s, want %s", got, h1)
	}
	if cmd := exec.Command("git", "-C", review.WorktreeDir, "symbolic-ref", "-q", "HEAD"); cmd.Run() == nil {
		t.Fatal("expected detached HEAD in review worktree")
	}
	if _, err := os.Stat(filepath.Join(review.WorktreeDir, "feat.txt")); err != nil {
		t.Fatalf("expected feat.txt at h1: %v", err)
	}
	if _, err := os.Stat(filepath.Join(review.WorktreeDir, "newer.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("did not expect newer.txt from moved branch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(review.WorktreeDir, "main.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("did not expect main.txt in h1 checkout: %v", err)
	}
	if diff := strings.TrimSpace(runPlainGit(t, review.WorktreeDir, "diff", "--name-only", "main...HEAD")); diff != "feat.txt" {
		t.Fatalf("git diff --name-only main...HEAD = %q, want %q", diff, "feat.txt")
	}
	if branches := strings.TrimSpace(runPlainGit(t, review.WorktreeDir, "branch", "--list")); !strings.Contains(branches, "main") || strings.Contains(branches, "kura-review-tmp-") {
		t.Fatalf("unexpected branches in review worktree: %q", branches)
	}
	if _, err := os.Lstat(filepath.Join(review.WorktreeDir, ".git", "objects", "info", "alternates")); !os.IsNotExist(err) {
		t.Fatalf("expected no alternates in review clone, err=%v", err)
	}
	if _, err := runPlainGitErr(review.WorktreeDir, "cat-file", "-e", otherOID); err == nil {
		t.Fatalf("review clone copied unrelated branch commit %s", otherOID)
	}
	runnerBare := filepath.Join(m.ReposDir, "acme", "ext.git")
	for _, forbiddenRef := range []string{"refs/heads/kura/kur-10", "refs/heads/automations"} {
		if err := exec.Command("git", "--git-dir", runnerBare, "show-ref", "--verify", "--quiet", forbiddenRef).Run(); err == nil {
			t.Fatalf("runner bare repo must not create %s", forbiddenRef)
		}
	}
	if tmpRefs := strings.TrimSpace(runPlainGit(t, runnerBare, "for-each-ref", "refs/heads/kura-review-tmp-*")); tmpRefs != "" {
		t.Fatalf("temporary clone ref leaked in bare repo: %q", tmpRefs)
	}

	// ResetWorktree works using meta.HeadOID even without refs/heads/kura/kur-10.
	if err := os.WriteFile(filepath.Join(review.WorktreeDir, "feat.txt"), []byte("edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(review.WorktreeDir, "scratch.txt"), []byte("drop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resetRes, err := m.ResetWorktree(ctx, ResetRequest{
		RepoName: "acme/ext", DefaultBranch: "main", Branch: "kura/kur-10",
		IssueKey: "KUR-10", WorktreeKey: "KUR-10-review",
	})
	if err != nil || !resetRes.Changed {
		t.Fatalf("ResetWorktree = %+v, %v", resetRes, err)
	}
	data, err := os.ReadFile(filepath.Join(review.WorktreeDir, "feat.txt"))
	if err != nil || string(data) != "v1\n" {
		t.Fatalf("feat.txt after reset = %q, %v", string(data), err)
	}

	// Cleanup removes refs/kura-review/<wtKey> without touching remote automations.
	if ok, _, reason, err := m.RemoveReadOnlyWorktree(ctx, "KUR-10-review"); err != nil || !ok {
		t.Fatalf("RemoveReadOnlyWorktree ok=%v reason=%q err=%v", ok, reason, err)
	}
	if err := exec.Command("git", "--git-dir", runnerBare, "show-ref", "--verify", "--quiet", "refs/kura-review/KUR-10-review").Run(); err == nil {
		t.Fatal("expected refs/kura-review/KUR-10-review to be deleted on cleanup")
	}
	if err := exec.Command("git", "--git-dir", bare, "show-ref", "--verify", "--quiet", "refs/heads/automations").Run(); err != nil {
		t.Fatalf("remote automations branch must remain untouched: %v", err)
	}

	// Fallback to refs/pull/<n>/head when the branch ref is absent.
	runPlainGit(t, wt, "checkout", "-b", "deleted-branch")
	if err := os.WriteFile(filepath.Join(wt, "pull.txt"), []byte("from-pull\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, wt, "add", "pull.txt")
	runPlainGit(t, wt, "commit", "-m", "pull commit")
	hPull := strings.TrimSpace(runPlainGit(t, wt, "rev-parse", "HEAD"))
	runPlainGit(t, wt, "push", bare, "HEAD:refs/pull/43/head")

	pullReview, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/ext", CloneURL: srv.url("acme/ext"), DefaultBranch: "main",
		Branch: "kura/kur-10", ReviewBranch: "deleted-branch", ReviewPRNumber: 43, ReviewHeadSHA: hPull,
		IssueKey: "KUR-10", WorktreeKey: "KUR-10-review", ReadOnly: true, ReadToken: tok,
	})
	if err != nil {
		t.Fatalf("Prepare via refs/pull/43/head: %v", err)
	}
	if got := strings.TrimSpace(runPlainGit(t, pullReview.WorktreeDir, "rev-parse", "HEAD")); got != hPull {
		t.Fatalf("pull review HEAD = %s, want %s", got, hPull)
	}

	// Missing commit fails with ErrReviewHeadUnavailable even when the object sits only in the runner's bare repo.
	runPlainGit(t, wt, "checkout", "-b", "unpushed-only")
	if err := os.WriteFile(filepath.Join(wt, "gone.txt"), []byte("gone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, wt, "add", "gone.txt")
	runPlainGit(t, wt, "commit", "-m", "unpushed")
	hGone := strings.TrimSpace(runPlainGit(t, wt, "rev-parse", "HEAD"))
	runPlainGit(t, runnerBare, "fetch", wt, hGone+":refs/kura-review/stale-only")

	if _, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/ext", CloneURL: srv.url("acme/ext"), DefaultBranch: "main",
		Branch: "kura/kur-10", ReviewBranch: "unpushed-only", ReviewPRNumber: 44, ReviewHeadSHA: hGone,
		IssueKey: "KUR-10", WorktreeKey: "KUR-10-review", ReadOnly: true, ReadToken: tok,
	}); !errors.Is(err, ErrReviewHeadUnavailable) {
		t.Fatalf("expected ErrReviewHeadUnavailable for commit missing from remote, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.WorkDir, "KUR-10-review")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no stale review worktree left after failed Prepare: %v", err)
	}
}

package repo

import (
	"os"
	"path/filepath"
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

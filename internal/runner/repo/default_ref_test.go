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

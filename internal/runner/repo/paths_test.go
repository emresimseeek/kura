package repo

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChangedPathsRenamesAndIgnores(t *testing.T) {
	t.Parallel()
	const tok = "ghs_paths_tok"
	ctx := context.Background()
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/paths", "main")
	m := newTestManager(t)

	// Seed repo with .gitattributes marking gen/ as linguist-generated.
	seed := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Author")
	runPlainGit(t, seed, "config", "user.email", "author@example.test")
	if err := os.WriteFile(filepath.Join(seed, ".gitattributes"), []byte("gen/** linguist-generated=true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "old.go"), []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", ".gitattributes", "old.go")
	runPlainGit(t, seed, "commit", "-m", "seed")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

	// Branch renames old.go -> new.go, touches go.sum and gen/out.go, and edits app.go.
	runPlainGit(t, seed, "checkout", "-b", "kura/kur-20")
	if err := os.Rename(filepath.Join(seed, "old.go"), filepath.Join(seed, "new.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(seed, "gen"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "gen", "out.go"), []byte("// generated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "go.sum"), []byte("sum\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "types.pb.go"), []byte("pb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seed, "app.go"), []byte("package p\nvar x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "-A")
	runPlainGit(t, seed, "commit", "-m", "changes")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-20")

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/paths",
		CloneURL:      srv.url("acme/paths"),
		DefaultBranch: "main",
		Branch:        "kura/kur-20",
		IssueKey:      "KUR-20",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	paths, err := m.ChangedPaths(ctx, "acme/paths", "KUR-20", "kura/kur-20", "main", prep.BaseOID, nil)
	if err != nil {
		t.Fatalf("ChangedPaths failed: %v", err)
	}
	want := []string{"app.go", "new.go", "old.go"}
	if !slices.Equal(paths, want) {
		t.Fatalf("expected %v, got %v", want, paths)
	}
	if got := cleanChangedPath("a\x00b\n\u202ec.go"); got != "abc.go" {
		t.Fatalf("expected hostile control chars stripped, got %q", got)
	}
	stats, err := m.DiffStats(ctx, "acme/paths", "KUR-20", "kura/kur-20", "main", "", nil)
	if err != nil {
		t.Fatalf("DiffStats failed: %v", err)
	}
	if stats.FilesChanged != 5 || stats.LinesAdded != 5 || stats.LinesRemoved != 0 {
		t.Fatalf("unexpected DiffStats: %+v", stats)
	}
}

func TestParseNumstatZ(t *testing.T) {
	t.Parallel()
	raw := []byte("12\t3\tapp.go\x00-\t-\tlogo.png\x004\t1\t\x00old.go\x00new.go\x00")
	st := parseNumstatZ(raw)
	if st.FilesChanged != 3 || st.LinesAdded != 16 || st.LinesRemoved != 4 {
		t.Fatalf("unexpected DiffStats: %+v", st)
	}
}

func TestDiffStatsCases(t *testing.T) {
	t.Parallel()
	const tok = "ghs_diffstats_tok"
	ctx := context.Background()
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/stats", "main")
	m := newTestManager(t)

	seed := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Author")
	runPlainGit(t, seed, "config", "user.email", "author@example.test")
	if err := os.WriteFile(filepath.Join(seed, "a.go"), []byte("package p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "a.go")
	runPlainGit(t, seed, "commit", "-m", "seed")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

	// Branch starts with first job commit.
	runPlainGit(t, seed, "checkout", "-b", "kura/kur-21")
	if err := os.WriteFile(filepath.Join(seed, "first.go"), []byte("package p\nvar first = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "first.go")
	runPlainGit(t, seed, "commit", "-m", "first")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-21")
	firstOID := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))

	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/stats",
		CloneURL:      srv.url("acme/stats"),
		DefaultBranch: "main",
		Branch:        "kura/kur-21",
		IssueKey:      "KUR-21",
		ReadToken:     tok,
	})
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}

	// 1. Job without a commit: zero stats against its own baseOID.
	zero, err := m.DiffStats(ctx, "acme/stats", "KUR-21", "kura/kur-21", "main", prep.BaseOID, nil)
	if err != nil {
		t.Fatalf("DiffStats zero failed: %v", err)
	}
	if zero.FilesChanged != 0 || zero.LinesAdded != 0 || zero.LinesRemoved != 0 {
		t.Fatalf("expected zero stats, got %+v", zero)
	}

	// 2. Second job on the same branch: counts only since firstOID.
	if err := os.WriteFile(filepath.Join(seed, "second.go"), []byte("package p\nvar second = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "second.go")
	runPlainGit(t, seed, "commit", "-m", "second")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-21")
	m2 := newTestManager(t)
	if _, err := m2.Prepare(ctx, PrepareRequest{
		RepoName:      "acme/stats",
		CloneURL:      srv.url("acme/stats"),
		DefaultBranch: "main",
		Branch:        "kura/kur-21",
		IssueKey:      "KUR-21",
		ReadToken:     tok,
	}); err != nil {
		t.Fatalf("second Prepare failed: %v", err)
	}

	second, err := m2.DiffStats(ctx, "acme/stats", "KUR-21", "kura/kur-21", "main", firstOID, nil)
	if err != nil {
		t.Fatalf("DiffStats second failed: %v", err)
	}
	if second.FilesChanged != 1 || second.LinesAdded != 2 || second.LinesRemoved != 0 {
		t.Fatalf("expected only second.go (1 file, +2, -0), got %+v", second)
	}

	// 3. Default branch merged in meanwhile: DiffStats with empty baseOID reports whole branch (first.go + second.go).
	whole, err := m2.DiffStats(ctx, "acme/stats", "KUR-21", "kura/kur-21", "main", "", nil)
	if err != nil {
		t.Fatalf("DiffStats whole failed: %v", err)
	}
	if whole.FilesChanged != 2 || whole.LinesAdded != 4 || whole.LinesRemoved != 0 {
		t.Fatalf("expected whole branch (2 files, +4, -0), got %+v", whole)
	}
}

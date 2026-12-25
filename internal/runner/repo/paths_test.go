package repo

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestChangedPathsRenamesAndIgnores(t *testing.T) {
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
	stats, err := m.DiffStats(ctx, "acme/paths", "KUR-20", "kura/kur-20", "main", prep.BaseOID, nil)
	if err != nil {
		t.Fatalf("DiffStats failed: %v", err)
	}
	if stats.FilesChanged != 4 || stats.LinesAdded != 3 || stats.LinesRemoved != 0 {
		t.Fatalf("unexpected DiffStats: %+v", stats)
	}
}

func TestParseNumstatZ(t *testing.T) {
	raw := []byte("12\t3\tapp.go\x00-\t-\tlogo.png\x004\t1\t\x00old.go\x00new.go\x00")
	st := parseNumstatZ(raw)
	if st.FilesChanged != 3 || st.LinesAdded != 16 || st.LinesRemoved != 4 {
		t.Fatalf("unexpected DiffStats: %+v", st)
	}
}

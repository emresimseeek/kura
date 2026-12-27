package repo

import (
	"context"
	"fmt"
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

func TestDiffAgainstDefaultFor(t *testing.T) {
	t.Parallel()
	const tok = "ghs_postmerge_tok"
	const issueID = "01a2b006-36ac-711d-8c5b-5f2babf1f253"
	const branch = "kura/5f2babf1f253"
	ctx := context.Background()
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/postmerge", "main")
	m := newTestManager(t)

	seed := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Author")
	runPlainGit(t, seed, "config", "user.email", "author@example.test")
	writeFile := func(name, content string) {
		t.Helper()
		full := filepath.Join(seed, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("first.go", "package p\nvar first = 0\n")
	writeFile("other.go", "package p\nvar other = 0\n")
	runPlainGit(t, seed, "add", "-A")
	runPlainGit(t, seed, "commit", "-m", "seed")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	mainBase := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))

	// Create branch commit C1 adding secret.go and a line in first.go, then push it.
	runPlainGit(t, seed, "checkout", "-b", branch)
	writeFile("first.go", "package p\nvar first = 1\nvar addedByPR = 1\n")
	writeFile("secret.go", "package p\nvar secret = true\n")
	runPlainGit(t, seed, "add", "first.go", "secret.go")
	runPlainGit(t, seed, "commit", "-m", "first change")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/"+branch)
	c1 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))

	// Prepare runner worktree on C1.
	prep, err := m.Prepare(ctx, PrepareRequest{
		RepoName: "acme/postmerge", CloneURL: srv.url("acme/postmerge"), DefaultBranch: "main",
		Branch: branch, IssueID: issueID, IssueKey: "KUR-291", ReadToken: tok,
	})
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}

	// Squash-merge C1 into main as a new commit ID, then advance main on other.go.
	runPlainGit(t, seed, "checkout", "main")
	writeFile("first.go", "package p\nvar first = 1\nvar addedByPR = 1\n")
	writeFile("secret.go", "package p\nvar secret = true\n")
	runPlainGit(t, seed, "add", "first.go", "secret.go")
	runPlainGit(t, seed, "commit", "-m", "squash first change")
	writeFile("other.go", "package p\nvar other = 9\n")
	runPlainGit(t, seed, "add", "other.go")
	runPlainGit(t, seed, "commit", "-m", "unrelated main move")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	if _, _, err := m.FetchRemoteBranchFor(ctx, "acme/postmerge", srv.url("acme/postmerge"), "main", branch, issueID, "KUR-291", nil, tok); err != nil {
		t.Fatalf("FetchRemoteBranchFor failed: %v", err)
	}

	// 1. C1 squash-merged with unrelated main move -> no diff.
	if files, more, err := m.DiffAgainstDefaultFor(ctx, "acme/postmerge", issueID, "KUR-291", branch, "main", prep.BaseOID, c1, nil); err != nil || len(files) != 0 || more != 0 {
		t.Fatalf("expected no diff after squash merge, got files=%v more=%d err=%v", files, more, err)
	}

	// Commit helper inside the runner worktree.
	commitLocal := func(rel, content, msg string) {
		t.Helper()
		full := filepath.Join(prep.WorktreeDir, rel)
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.CommitTurn(ctx, CommitRequest{
			RepoName: "acme/postmerge", DefaultBranch: "main", Branch: branch,
			IssueID: issueID, IssueKey: "KUR-291", WorktreeKey: prep.WorktreeKey,
			Message: msg, AuthorName: "Bot", AuthorEmail: "bot@example.test",
		}); err != nil {
			t.Fatalf("CommitTurn failed: %v", err)
		}
	}

	// 2. Local commit C2 makes the exact same fix that already landed on main -> no diff.
	writeFile("same.go", "package p\nvar same = 1\n")
	runPlainGit(t, seed, "add", "same.go")
	runPlainGit(t, seed, "commit", "-m", "land same fix")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	// Also advance first.go on main differently from C1 to verify unpushedSet excludes C1's file.
	writeFile("first.go", "package p\nvar first = 2\n")
	runPlainGit(t, seed, "add", "first.go")
	runPlainGit(t, seed, "commit", "-m", "follow-up on first.go")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	if _, _, err := m.FetchRemoteBranchFor(ctx, "acme/postmerge", srv.url("acme/postmerge"), "main", branch, issueID, "KUR-291", nil, tok); err != nil {
		t.Fatalf("FetchRemoteBranchFor failed: %v", err)
	}
	commitLocal("same.go", "package p\nvar same = 1\n", "same fix locally")
	unpushed := func() (bool, string) {
		t.Helper()
		yes, reason, err := m.CheckUnpushedFor(ctx, "acme/postmerge", issueID, "KUR-291", prep.WorktreeKey, branch, "main", mainBase, c1, nil)
		if err != nil {
			t.Fatal(err)
		}
		return yes, reason
	}
	if yes, reason := unpushed(); yes {
		t.Fatalf("the work is on main under another commit, but counts as unpushed: %s", reason)
	}
	if files, more, err := m.DiffAgainstDefaultFor(ctx, "acme/postmerge", issueID, "KUR-291", branch, "main", mainBase, c1, nil); err != nil || len(files) != 0 || more != 0 {
		t.Fatalf("expected no diff when identical fix is on main, got files=%v more=%d err=%v", files, more, err)
	}

	// 3. Reverted back to remoteOID -> no diff.
	if err := os.Remove(filepath.Join(prep.WorktreeDir, "same.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/postmerge", DefaultBranch: "main", Branch: branch,
		IssueID: issueID, IssueKey: "KUR-291", WorktreeKey: prep.WorktreeKey,
		Message: "revert local same.go", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatalf("CommitTurn revert failed: %v", err)
	}
	if files, more, err := m.DiffAgainstDefaultFor(ctx, "acme/postmerge", issueID, "KUR-291", branch, "main", mainBase, c1, nil); err != nil || len(files) != 0 || more != 0 {
		t.Fatalf("expected no diff when reverted to remoteOID, got files=%v more=%d err=%v", files, more, err)
	}

	// 4. Local commit changes extra.go while main diverged on first.go and other.go -> only extra.go.
	commitLocal("extra.go", "package p\nvar extra = 1\n", "add extra")
	files, more, err := m.DiffAgainstDefaultFor(ctx, "acme/postmerge", issueID, "KUR-291", branch, "main", mainBase, c1, nil)
	if err != nil || more != 0 || !slices.Equal(files, []string{"extra.go"}) {
		t.Fatalf("expected [extra.go] more=0, got files=%v more=%d err=%v", files, more, err)
	}
	if yes, reason := unpushed(); !yes || reason != UnpushedCommitsReason {
		t.Fatalf("a commit of its own on top must stay, got unpushed=%v reason=%q", yes, reason)
	}

	// 5. More than 10 changed files -> capped at 10 with omitted count.
	for i := 1; i <= 11; i++ {
		name := filepath.Join(prep.WorktreeDir, fmt.Sprintf("f%02d.go", i))
		if err := os.WriteFile(name, []byte("package p\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/postmerge", DefaultBranch: "main", Branch: branch,
		IssueID: issueID, IssueKey: "KUR-291", WorktreeKey: prep.WorktreeKey,
		Message: "many files", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatalf("CommitTurn many files failed: %v", err)
	}
	files, more, err = m.DiffAgainstDefaultFor(ctx, "acme/postmerge", issueID, "KUR-291", branch, "main", mainBase, c1, nil)
	if err != nil || len(files) != MaxUnpushedFiles || more != 2 {
		t.Fatalf("expected 10 files and more=2, got len=%d more=%d files=%v err=%v", len(files), more, files, err)
	}

	// 6. After a squash merge, deleting a file or removing a line that C1 added must be reported.
	// Reset local worktree back to C1 first (commit a clean undo of extra.go + f01..f11).
	for i := 1; i <= 11; i++ {
		if err := os.Remove(filepath.Join(prep.WorktreeDir, fmt.Sprintf("f%02d.go", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(prep.WorktreeDir, "extra.go")); err != nil {
		t.Fatal(err)
	}
	// Delete secret.go (added by C1 and squash-merged into main) and remove addedByPR line from first.go.
	if err := os.Remove(filepath.Join(prep.WorktreeDir, "secret.go")); err != nil {
		t.Fatal(err)
	}
	commitLocal("first.go", "package p\nvar first = 1\n", "remove secret.go and line added in C1")
	files, more, err = m.DiffAgainstDefaultFor(ctx, "acme/postmerge", issueID, "KUR-291", branch, "main", mainBase, c1, nil)
	if err != nil || more != 0 || !slices.Equal(files, []string{"first.go", "secret.go"}) {
		t.Fatalf("expected [first.go secret.go] after squash-merge removals, got files=%v more=%d err=%v", files, more, err)
	}
	if yes, _ := unpushed(); !yes {
		t.Fatal("removals that are not on main must stay")
	}

	// 7. Git 2.38/2.39 fallback (without merge-tree --merge-base) detects the same removals and excludes untouched main changes.
	if !isUnknownMergeBaseErr("error: unknown option `merge-base=" + c1 + "'") {
		t.Fatal("expected unknown --merge-base error to be recognized")
	}
	if isUnknownMergeBaseErr("fatal: not a valid object name") {
		t.Fatal("unexpected fallback match for unrelated git error")
	}
	repoPath, err := m.repoPath("acme/postmerge")
	if err != nil {
		t.Fatal(err)
	}
	defOID, _, err := m.revParseCommit(ctx, repoPath, "refs/remotes/origin/main")
	if err != nil {
		t.Fatal(err)
	}
	headOID, _, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch)
	if err != nil {
		t.Fatal(err)
	}
	unpushedRemovals := map[string]bool{"first.go": true, "secret.go": true}
	files, more, err = m.diffUnpushedAgainstDefaultFallback(ctx, repoPath, defOID, headOID, unpushedRemovals)
	if err != nil || more != 0 || !slices.Equal(files, []string{"first.go", "secret.go"}) {
		t.Fatalf("expected fallback [first.go secret.go], got files=%v more=%d err=%v", files, more, err)
	}
	// Identical file content on main is excluded by the fallback.
	if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "same.go"), []byte("package p\nvar same = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/postmerge", DefaultBranch: "main", Branch: branch,
		IssueID: issueID, IssueKey: "KUR-291", WorktreeKey: prep.WorktreeKey,
		Message: "re-add same.go matching main", AuthorName: "Bot", AuthorEmail: "bot@example.test",
	}); err != nil {
		t.Fatalf("CommitTurn same.go failed: %v", err)
	}
	headSame, _, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch)
	if err != nil {
		t.Fatal(err)
	}
	files, more, err = m.diffUnpushedAgainstDefaultFallback(ctx, repoPath, defOID, headSame, map[string]bool{"same.go": true})
	if err != nil || len(files) != 0 || more != 0 {
		t.Fatalf("expected fallback empty diff for same.go matching main, got files=%v more=%d err=%v", files, more, err)
	}
}

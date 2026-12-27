package repo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanAddedDiffLines(t *testing.T) {
	t.Parallel()
	tok := "kura_runner_abcdefghijklmnopqrstuvwxyz12"
	diff := []byte("diff --git a/app.go b/app.go\n" +
		"index 1111111..2222222 100644\n" +
		"--- a/app.go\n" +
		"+++ b/app.go\n" +
		"@@ -4,1 +4,0 @@\n" +
		"-old := \"" + tok + "\"\n" +
		"@@ -10,0 +11,2 @@\n" +
		"+safe := \"ok\"\n" +
		"+next := \"" + tok + "\"\n")

	hits := scanAddedDiffLines("app.go", diff, 10)
	if len(hits) != 1 {
		t.Fatalf("got %d hits, want 1: %+v", len(hits), hits)
	}
	if hits[0].Path != "app.go" || hits[0].Line != 12 || hits[0].Kind != "kura token" {
		t.Fatalf("unexpected hit: %+v", hits[0])
	}
}

func TestParseDiffTreeRaw(t *testing.T) {
	t.Parallel()
	raw := append([]byte(":000000 100644 0000000 aaaaaaa A\x00new.env\x00"),
		[]byte(":100644 000000 bbbbbbb 0000000 D\x00gone.key\x00")...)
	raw = append(raw, []byte(":100644 100644 ccccccc ddddddd M\x00dir/file.go\x00")...)

	entries := parseDiffTreeRaw(raw)
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(entries), entries)
	}
	if entries[0].path != "new.env" || entries[1].path != "dir/file.go" {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}

func TestSplitDiffFiles(t *testing.T) {
	t.Parallel()
	raw := "diff --git a/a b/a\n@@ -0,0 +1 @@\n+diff --git a/x b/x\n" +
		"diff --git a/mode b/mode\nold mode 100644\nnew mode 100755\n" +
		"diff --git a/z b/z\n@@ -0,0 +1 @@\n+z\n\\ No newline at end of file\n"
	got := splitDiffFiles([]byte(raw))
	if len(got) != 3 {
		t.Fatalf("got %d files, want 3", len(got))
	}
	if string(got[0]) != "diff --git a/a b/a\n@@ -0,0 +1 @@\n+diff --git a/x b/x\n" {
		t.Fatalf("the first file was cut at a line of its content: %q", got[0])
	}
}

func TestCheckTreeLeaksFileReplacesDir(t *testing.T) {
	t.Parallel()
	const tok = "kura_runner_" + "abcdefghijklmnopqrstuvwxyz12"
	ctx := context.Background()
	m := newTestManager(t)

	bare := filepath.Join(t.TempDir(), "repo.git")
	runPlainGit(t, "", "init", "--bare", "--initial-branch=main", bare)
	work := t.TempDir()
	runPlainGit(t, "", "clone", bare, work)
	runPlainGit(t, work, "config", "user.name", "Test")
	runPlainGit(t, work, "config", "user.email", "test@example.test")

	commit := func(msg string) (string, string) {
		t.Helper()
		runPlainGit(t, work, "add", "-A")
		runPlainGit(t, work, "commit", "-m", msg)
		runPlainGit(t, work, "push", "origin", "HEAD:refs/heads/main")
		commitOID := strings.TrimSpace(runPlainGit(t, work, "rev-parse", "HEAD"))
		treeOID := strings.TrimSpace(runPlainGit(t, work, "rev-parse", "HEAD^{tree}"))
		return commitOID, treeOID
	}

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Base tree: directory d/ with a nested file, a sibling sorting between "d" and "d/",
	// and a symlink for checking type changes alongside the replacement.
	writeFile("d/sub/f.txt", "old := \""+tok+"\"\n")
	writeFile("d-after.txt", "line 1\n")
	if err := os.Symlink("d-after.txt", filepath.Join(work, "link")); err != nil {
		t.Fatal(err)
	}
	parentOID, parentTree := commit("base")

	makeTree := func(name string, dContent, branchContent, afterLine2, linkContent string) string {
		t.Helper()
		runPlainGit(t, work, "checkout", "--force", parentOID)
		if err := os.RemoveAll(filepath.Join(work, "d")); err != nil {
			t.Fatal(err)
		}
		writeFile("d", dContent)
		writeFile("branch-f.txt", branchContent)
		writeFile("d-after.txt", "line 1\n"+afterLine2)
		if linkContent != "" {
			if err := os.Remove(filepath.Join(work, "link")); err != nil {
				t.Fatal(err)
			}
			writeFile("link", linkContent)
		}
		runPlainGit(t, work, "add", "-A")
		runPlainGit(t, work, "commit", "-m", name)
		runPlainGit(t, work, "push", "--force", "origin", "HEAD:refs/heads/case")
		return strings.TrimSpace(runPlainGit(t, work, "rev-parse", "HEAD^{tree}"))
	}

	cleanTree := makeTree("clean", "now a file\n", "moved content\n", "line 2\n", "regular file\n")
	if err := m.checkTreeLeaks(ctx, bare, parentTree, cleanTree, "", nil); err != nil {
		t.Fatalf("clean replacement blocked: %v", err)
	}

	for _, tc := range []struct {
		name      string
		d, br, af string
		link      string
		wantPath  string
		wantLine  int
	}{
		{name: "secret in replacement file", d: tok + "\n", br: "ok\n", af: "ok\n", wantPath: "d", wantLine: 1},
		{name: "secret in other added file", d: "ok\n", br: tok + "\n", af: "ok\n", wantPath: "branch-f.txt", wantLine: 1},
		{name: "secret in sibling after file", d: "ok\n", br: "ok\n", af: tok + "\n", wantPath: "d-after.txt", wantLine: 2},
		{name: "secret in type-changed file", d: "ok\n", br: "ok\n", af: "ok\n", link: tok + "\n", wantPath: "link", wantLine: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := makeTree(tc.name, tc.d, tc.br, tc.af, tc.link)
			err := m.checkTreeLeaks(ctx, bare, parentTree, tree, "", nil)
			var leakErr *LeakError
			if !errors.As(err, &leakErr) {
				t.Fatalf("got err=%v, want *LeakError", err)
			}
			if len(leakErr.Hits) != 1 || leakErr.Hits[0].Path != tc.wantPath || leakErr.Hits[0].Line != tc.wantLine || leakErr.Hits[0].Kind != "kura token" {
				t.Fatalf("unexpected hits: %+v", leakErr.Hits)
			}
		})
	}

	// A diff whose section count does not match its file list must still be refused.
	_, err := m.scanAddedLines(ctx, bare, parentTree, cleanTree, []changedEntry{
		{path: "branch-f.txt", rawPath: "branch-f.txt"},
		{path: "does-not-exist.txt", rawPath: "does-not-exist.txt"},
	}, maxLeakFindings)
	if err == nil || !strings.Contains(err.Error(), "1 files instead of 2") {
		t.Fatalf("expected section mismatch error, got %v", err)
	}
	_, err = m.scanAddedLines(ctx, bare, parentTree, cleanTree, []changedEntry{
		{path: "link", rawPath: "link"},
	}, maxLeakFindings)
	if err == nil || !strings.Contains(err.Error(), "0 files instead of 1") {
		t.Fatalf("expected single-file section mismatch error, got %v", err)
	}
}

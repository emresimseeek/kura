package repo

import (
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

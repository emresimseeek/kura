//go:build !windows

package buildworker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirSizeAllocatedCountsHardLinksOnceAndSkipsSymlinks(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "big.bin")
	payload := make([]byte, 32<<10)
	if err := os.WriteFile(target, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(base, "work")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(root, "a.bin")
	f2 := filepath.Join(root, "b.bin")
	if err := os.WriteFile(f1, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(f1, f2); err != nil {
		t.Fatal(err)
	}
	// Symlink escaping root must not be counted.
	if err := os.Symlink(target, filepath.Join(root, "escape-link")); err != nil {
		t.Fatal(err)
	}

	singleDir := filepath.Join(base, "single")
	if err := os.MkdirAll(singleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(singleDir, "a.bin"), payload, 0o600); err != nil {
		t.Fatal(err)
	}

	gotBoth := dirSizeCtx(t.Context(), root)
	gotSingle := dirSizeCtx(t.Context(), singleDir)
	if gotBoth != gotSingle {
		t.Fatalf("hard-linked files counted more than once: got=%d single=%d", gotBoth, gotSingle)
	}
	if gotBoth <= 0 {
		t.Fatalf("expected positive allocated size, got %d", gotBoth)
	}
}

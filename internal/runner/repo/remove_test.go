package repo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveTreeReadOnlyAndSymlink(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	sentinel := filepath.Join(outside, "keep.txt")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(base, "tree")
	roDir := filepath.Join(target, "mod", "pkg@v1.0.0")
	roFile := filepath.Join(roDir, "go.mod")
	if err := os.MkdirAll(roDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(roFile, []byte("module example.com/x\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(target, "escape-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(target, "mod"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(filepath.Join(target, "mod"), 0o700)
		_ = os.Chmod(roDir, 0o700)
	})

	if err := RemoveTree(target); err != nil {
		t.Fatalf("RemoveTree: %v", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("expected target removed, err=%v", err)
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "keep" {
		t.Fatalf("outside sentinel changed: %q err=%v", string(got), err)
	}
	if err := RemoveTree(filepath.Join(base, "missing")); err != nil {
		t.Fatalf("RemoveTree missing: %v", err)
	}
}

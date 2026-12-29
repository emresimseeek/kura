//go:build !windows

package repo

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestDirSizeCountsAllocatedBlocksHardLinksAndContinuesOnError(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const fileCount = 20
	payload := make([]byte, 100)
	var firstPath string
	for i := range fileCount {
		p := filepath.Join(root, "obj-"+string(rune('a'+i)))
		if err := os.WriteFile(p, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			firstPath = p
		}
	}
	st, err := os.Stat(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || sys.Blocks <= 0 {
		t.Skip("filesystem does not report positive st_blocks")
	}
	wantAllocated := int64(fileCount) * sys.Blocks * 512
	logical := int64(fileCount * len(payload))
	if wantAllocated <= logical {
		t.Skipf("allocated bytes (%d) not larger than logical bytes (%d) on this filesystem", wantAllocated, logical)
	}

	got, err := DirSize(root)
	if err != nil {
		t.Fatalf("DirSize: %v", err)
	}
	if got != wantAllocated {
		t.Fatalf("DirSize = %d, want allocated %d (logical %d)", got, wantAllocated, logical)
	}

	// Hard links inside root count once.
	if err := os.Link(firstPath, filepath.Join(root, "hardlink")); err != nil {
		t.Fatal(err)
	}
	gotLink, err := DirSize(root)
	if err != nil {
		t.Fatalf("DirSize with hard link: %v", err)
	}
	if gotLink != wantAllocated {
		t.Fatalf("DirSize double-counted hard link: got %d, want %d", gotLink, wantAllocated)
	}

	// Symlinks are skipped.
	outside := filepath.Join(t.TempDir(), "outside.bin")
	if err := os.WriteFile(outside, make([]byte, 16384), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "sym")); err != nil {
		t.Fatal(err)
	}
	gotSym, err := DirSize(root)
	if err != nil {
		t.Fatalf("DirSize with symlink: %v", err)
	}
	if gotSym != wantAllocated {
		t.Fatalf("DirSize followed symlink: got %d, want %d", gotSym, wantAllocated)
	}

	// Per-entry walk errors return the readable total alongside the error.
	if os.Geteuid() == 0 {
		return
	}
	unreadable := filepath.Join(root, "unreadable")
	if err := os.Mkdir(unreadable, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o700) })
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	gotPartial, err := DirSize(root)
	if err == nil {
		t.Fatal("expected error for unreadable directory")
	}
	if gotPartial != wantAllocated {
		t.Fatalf("DirSize partial = %d, want %d", gotPartial, wantAllocated)
	}
}

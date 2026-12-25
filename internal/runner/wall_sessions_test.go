package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanupSessionsRemovesExpiredAndKeepsActiveAndFresh(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	r, err := New(Options{
		Dir:    dir,
		Config: Config{ServerURL: "http://127.0.0.1:1", Token: "kura_runner_test", Name: "r", WorktreeDays: 3, DiskLimitGB: 20},
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	oldDir := filepath.Join(r.stateDir, "sessions", "proj-old", "claude")
	oldRODir := filepath.Join(r.stateDir, "sessions", "proj-old", "home", "go", "pkg", "mod", "cache")
	freshDir := filepath.Join(r.stateDir, "sessions", "proj-fresh", "claude")
	activeDir := filepath.Join(r.stateDir, "sessions", "proj-active", "codex")
	activeHome := filepath.Join(r.stateDir, "sessions", "proj-active", "home")
	activeOtherProg := filepath.Join(r.stateDir, "sessions", "proj-active", "claude")
	for _, d := range []string{oldDir, oldRODir, freshDir, activeDir, activeHome, activeOtherProg} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(d, "s.jsonl")
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Make a read-only cache file and directory (0444/0555) like Go module cache.
	oldTime := now.Add(-5 * 24 * time.Hour)
	freshTime := now.Add(-1 * time.Hour)
	roFile := filepath.Join(oldRODir, "s.jsonl")
	if err := os.Chtimes(roFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(roFile, 0o444); err != nil {
		t.Fatal(err)
	}
	for cur := oldRODir; cur != filepath.Join(r.stateDir, "sessions", "proj-old"); cur = filepath.Dir(cur) {
		if err := os.Chtimes(cur, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(oldRODir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(oldRODir, 0o700)
	})
	for _, d := range []string{oldDir, activeDir, activeHome, activeOtherProg} {
		_ = os.Chtimes(filepath.Join(d, "s.jsonl"), oldTime, oldTime)
		_ = os.Chtimes(d, oldTime, oldTime)
	}
	_ = os.Chtimes(filepath.Join(freshDir, "s.jsonl"), freshTime, freshTime)
	_ = os.Chtimes(freshDir, freshTime, freshTime)

	// Active job runs Codex; proj-active/home and proj-active/claude must still stay untouched.
	r.mu.Lock()
	r.active["j-active"] = &runningJob{job: Job{ID: "j-active", Program: "codex", Project: JobProject{ID: "proj-active", Key: "ACT"}}}
	r.mu.Unlock()

	r.cleanupWorktrees(context.Background(), false)

	if _, err := os.Stat(filepath.Join(r.stateDir, "sessions", "proj-old")); !os.IsNotExist(err) {
		t.Fatalf("expected expired proj-old session (including 0555 cache) removed, err=%v", err)
	}
	if _, err := os.Stat(freshDir); err != nil {
		t.Fatalf("expected fresh proj-fresh session kept, err=%v", err)
	}
	for _, keep := range []string{activeDir, activeHome, activeOtherProg} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected active project dir %s kept even when old, err=%v", keep, err)
		}
	}
}

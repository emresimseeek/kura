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
	freshDir := filepath.Join(r.stateDir, "sessions", "proj-fresh", "claude")
	activeDir := filepath.Join(r.stateDir, "sessions", "proj-active", "codex")
	for _, d := range []string{oldDir, freshDir, activeDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(d, "s.jsonl")
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := now.Add(-5 * 24 * time.Hour)
	freshTime := now.Add(-1 * time.Hour)
	_ = os.Chtimes(filepath.Join(oldDir, "s.jsonl"), oldTime, oldTime)
	_ = os.Chtimes(oldDir, oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(freshDir, "s.jsonl"), freshTime, freshTime)
	_ = os.Chtimes(freshDir, freshTime, freshTime)
	_ = os.Chtimes(filepath.Join(activeDir, "s.jsonl"), oldTime, oldTime)
	_ = os.Chtimes(activeDir, oldTime, oldTime)

	r.mu.Lock()
	r.active["j-active"] = &runningJob{job: Job{ID: "j-active", Project: JobProject{ID: "proj-active", Key: "ACT"}}}
	r.mu.Unlock()

	r.cleanupWorktrees(context.Background(), false)

	if _, err := os.Stat(filepath.Join(r.stateDir, "sessions", "proj-old")); !os.IsNotExist(err) {
		t.Fatalf("expected expired proj-old session removed, err=%v", err)
	}
	if _, err := os.Stat(freshDir); err != nil {
		t.Fatalf("expected fresh proj-fresh session kept, err=%v", err)
	}
	if _, err := os.Stat(activeDir); err != nil {
		t.Fatalf("expected active proj-active session kept even when old, err=%v", err)
	}
}

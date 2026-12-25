package repo

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func TestBuildSyncSnapshotAndHostileApply(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	mgr, err := NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	repoName := "org/app"
	repoPath, err := mgr.repoPath(repoName)
	if err != nil {
		t.Fatalf("repoPath: %v", err)
	}
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := mgr.gitRun(ctx, gitOpts{emptyHome: mgr.emptyHome}, "init", "--bare", repoPath); err != nil {
		t.Fatalf("git init bare: %v", err)
	}
	wtPath, err := mgr.WorktreePath("KUR-140")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wtPath, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, ".gitignore"), []byte("node_modules/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, "node_modules", "dep.js"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}

	treeOID, entries, err := mgr.SnapshotWorktree(ctx, repoName, "KUR-140")
	if err != nil {
		t.Fatalf("SnapshotWorktree: %v", err)
	}
	if treeOID == "" || entries["main.go"].OID == "" {
		t.Fatalf("missing main.go in snapshot: %+v", entries)
	}
	if _, ignoredIn := entries["node_modules/dep.js"]; ignoredIn {
		t.Fatalf("ignored file included in snapshot: %+v", entries)
	}

	ignored, err := mgr.CheckIgnored(ctx, repoName, "KUR-140", []string{"main.go", "node_modules/x.js"})
	if err != nil {
		t.Fatalf("CheckIgnored: %v", err)
	}
	if ignored["main.go"] || !ignored["node_modules/x.js"] {
		t.Fatalf("unexpected ignore result: %+v", ignored)
	}

	if err := mgr.WriteBuildFile("KUR-140", buildproto.FileEntry{Path: "gen.go", Mode: "100644"}, []byte("package gen\n")); err != nil {
		t.Fatalf("WriteBuildFile gen.go: %v", err)
	}
	if err := mgr.WriteBuildFile("KUR-140", buildproto.FileEntry{Path: ".git/config", Mode: "100644"}, []byte("bad")); err == nil {
		t.Fatal("expected .git/config rejected")
	}
	if err := mgr.WriteBuildFile("KUR-140", buildproto.FileEntry{Path: "badlink", Mode: "120000", Target: "/etc/passwd"}, nil); err == nil {
		t.Fatal("expected escaping symlink rejected")
	}
	if err := mgr.WriteBuildFile("KUR-140", buildproto.FileEntry{Path: "rel", Mode: "120000", Target: "main.go"}, nil); err != nil {
		t.Fatalf("expected safe relative symlink allowed: %v", err)
	}

	h1 := ComputeSetupHash("npm ci", map[string]TreeEntry{"package-lock.json": {OID: "aaa"}})
	h2 := ComputeSetupHash("npm ci", map[string]TreeEntry{"package-lock.json": {OID: "bbb"}})
	if h1 == h2 {
		t.Fatal("expected setup hash to change on lockfile OID change")
	}
}

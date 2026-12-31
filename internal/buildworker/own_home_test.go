package buildworker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func ownHomeWorker(t *testing.T) (w *Worker, dir string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "work")
	w, err := New(Options{
		Dir:              dir,
		Socket:           shortSockPath(t),
		BuildDiskLimitGB: 1,
		Now:              func() time.Time { return time.Unix(1_700_000_000, 0) },
		Statfs:           func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	// Each file named unit.bin counts as 400 MiB.
	w.sizeFn = func(_ context.Context, root string) int64 {
		var n int64
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, "unit.bin") {
				n += 400 << 20
			}
			return nil
		})
		return n
	}
	return w, dir
}

func TestOwnHomeGoesBeforeSharedCaches(t *testing.T) {
	w, dir := ownHomeWorker(t)
	own := buildproto.OwnHomeID("issue-1")
	shared := filepath.Join(dir, "projects", "proj-a", ".cache", "go-build", "unit.bin")
	ownHome := filepath.Join(dir, "projects", own)
	makeFile(t, shared, 1)
	makeFile(t, filepath.Join(ownHome, ".cache", "go-build", "unit.bin"), 1)
	makeFile(t, filepath.Join(ownHome, ".local", "share", "mise", "installs", "go", "1", "unit.bin"), 1)
	// The shared home was used longer ago and would lose its cache first.
	w.diskMeta.ProjectUsed["proj-a"] = 1
	w.diskMeta.ProjectUsed[own] = 2

	w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanLimit)

	if pathExists(ownHome) {
		t.Fatal("the idle own home is still there")
	}
	if !pathExists(shared) {
		t.Fatal("the cache of the project went although the own home made room")
	}
}

func TestOwnHomeRemovalAndListing(t *testing.T) {
	w, dir := ownHomeWorker(t)
	own := buildproto.OwnHomeID("issue-1")
	makeFile(t, filepath.Join(dir, "projects", own, "builds", "KUR-1", "f"), 1)
	makeFile(t, filepath.Join(dir, "projects", "proj-a", "builds", "KUR-2", "f"), 1)

	ctx := context.Background()
	w.mu.Lock()
	w.active["run"] = &activeRun{projectID: own, workKey: "KUR-1", cancel: func() {}}
	w.mu.Unlock()
	if err := w.removeOwnHome(ctx, own); err == nil {
		t.Fatal("removed a home in which a build runs")
	}
	w.mu.Lock()
	delete(w.active, "run")
	w.mu.Unlock()

	if err := w.removeOwnHome(ctx, "proj-a"); err == nil || !pathExists(filepath.Join(dir, "projects", "proj-a")) {
		t.Fatalf("removed the home of a project: %v", err)
	}
	if err := w.removeOwnHome(ctx, own); err != nil {
		t.Fatal(err)
	}
	if pathExists(filepath.Join(dir, "projects", own)) {
		t.Fatal("own home not removed")
	}
	// The runner asks after every last worktree, also when there is no such home.
	if err := w.removeOwnHome(ctx, buildproto.OwnHomeID("issue-2")); err != nil {
		t.Fatalf("removing a home that is not there: %v", err)
	}
}

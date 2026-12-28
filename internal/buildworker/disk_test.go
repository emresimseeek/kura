package buildworker

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func shortSockPath(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "bw-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return filepath.Join(d, "b.sock")
}

func dialWorker(t *testing.T, sock string) net.Conn {
	t.Helper()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial worker %s: %v", sock, err)
	}
	return conn
}

func makeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

func pathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func TestCleanOrderRunningProtectedCachesAndMise(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	now := time.Unix(1_700_000_000, 0)
	w, err := New(Options{
		Dir:              dir,
		Socket:           sock,
		BuildDiskLimitGB: 1,
		BuildCopyHours:   24,
		Now:              func() time.Time { return now },
		Statfs:           func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	// Use logical sizes scaled up via sizeFn so the 1 GiB limit triggers on small temp files.
	const scale = int64(200 << 20) // each "unit" file counts as 200 MiB
	w.sizeFn = func(_ context.Context, root string) int64 {
		var n int64
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.Type()&os.ModeSymlink != 0 || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(p, "unit.bin") {
				n += scale
			}
			return nil
		})
		return n
	}

	// Populate: tmp leftover (200), finished old (200), finished new (200), idle (200),
	// running (200), tier A go-build (200), tier B go/pkg/mod read-only (200),
	// mise old 31d (200), mise fresh 5d (200). Total = 9 * 200 MiB = 1800 MiB > 1024 MiB.
	// Target 80% = ~819 MiB -> must drop tmp + finished old + finished new + idle + go-build
	// while keeping running copy and both mise tools.
	pDir := filepath.Join(dir, "projects", "proj-a")
	makeFile(t, filepath.Join(pDir, "tmp", "stale", "unit.bin"), 1)
	makeFile(t, filepath.Join(pDir, "builds", "FIN-OLD", "unit.bin"), 1)
	makeFile(t, filepath.Join(pDir, "builds", "FIN-NEW", "unit.bin"), 1)
	makeFile(t, filepath.Join(pDir, "builds", "IDLE-1", "unit.bin"), 1)
	makeFile(t, filepath.Join(pDir, "builds", "RUN-1", "unit.bin"), 1)
	makeFile(t, filepath.Join(pDir, ".cache", "go-build", "unit.bin"), 1)
	makeFile(t, filepath.Join(pDir, ".cache", "go", "pkg", "mod", "ro", "unit.bin"), 1)
	makeFile(t, filepath.Join(pDir, ".local", "share", "mise", "installs", "node", "22.0.0", "unit.bin"), 1)
	makeFile(t, filepath.Join(pDir, ".local", "share", "mise", "installs", "ruby", "3.3.0", "unit.bin"), 1)

	// Mark go/pkg/mod/ro read-only to confirm chmod-before-remove.
	roDir := filepath.Join(pDir, ".cache", "go", "pkg", "mod", "ro")
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })

	w.diskMeta.ProjectUsed["proj-a"] = now.Add(-1 * time.Hour).UnixMilli()
	w.diskMeta.CopyUsed[copyKey("proj-a", "FIN-OLD")] = now.Add(-5 * time.Hour).UnixMilli()
	w.diskMeta.CopyUsed[copyKey("proj-a", "FIN-NEW")] = now.Add(-1 * time.Hour).UnixMilli()
	w.diskMeta.CopyUsed[copyKey("proj-a", "IDLE-1")] = now.Add(-4 * time.Hour).UnixMilli()
	w.diskMeta.CopyUsed[copyKey("proj-a", "RUN-1")] = now.Add(-10 * time.Hour).UnixMilli()
	w.diskMeta.MiseUsed[miseToolKey("proj-a", "node", "22.0.0")] = now.Add(-31 * 24 * time.Hour).UnixMilli()
	w.diskMeta.MiseUsed[miseToolKey("proj-a", "ruby", "3.3.0")] = now.Add(-5 * 24 * time.Hour).UnixMilli()
	w.applyLimits(1, 24, 5, true, []buildproto.BuildCopyRef{
		{ProjectID: "proj-a", WorkKey: "IDLE-1"},
		{ProjectID: "proj-a", WorkKey: "RUN-1"},
	})

	// While RUN-1 is active in proj-a, proj-a caches must NOT be removed; drainForClean must be set.
	w.mu.Lock()
	w.active["run-1"] = &activeRun{projectID: "proj-a", workKey: "RUN-1", cancel: func() {}}
	w.mu.Unlock()

	removed := w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanLimit)
	if len(removed) != 3 || removed[0].WorkKey != "FIN-OLD" || removed[1].WorkKey != "FIN-NEW" || removed[2].WorkKey != "IDLE-1" {
		t.Fatalf("unexpected removal order: %+v", removed)
	}
	if pathExists(filepath.Join(pDir, "tmp", "stale")) {
		t.Fatal("expected tmp leftover removed")
	}
	if !pathExists(filepath.Join(pDir, "builds", "RUN-1")) {
		t.Fatal("running copy must never be removed")
	}
	if !pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
		t.Fatal("cache must not be removed while a build of the same project runs")
	}
	w.mu.Lock()
	draining := w.drainForClean
	w.mu.Unlock()
	if !draining {
		t.Fatal("expected drainForClean set while running build blocks cache cleanup")
	}

	// End the running build: drain clean runs caches, removes go-build, leaves read-only go/pkg/mod if <= 80%.
	w.mu.Lock()
	delete(w.active, "run-1")
	w.mu.Unlock()
	w.maybeDrainClean(context.Background())

	if pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
		t.Fatal("expected go-build cleared after active build ended")
	}
	if !pathExists(filepath.Join(pDir, ".local", "share", "mise", "installs", "node", "22.0.0", "unit.bin")) {
		t.Fatal("mise tool should stay when target already met")
	}

	// Force-clean caches directly to verify read-only go/pkg/mod removal works.
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := clearDirNoFollow(context.Background(), root, "projects/proj-a/.cache/go/pkg/mod", true); err != nil {
		t.Fatalf("clearDirNoFollow read-only modcache failed: %v", err)
	}
	if pathExists(filepath.Join(pDir, ".cache", "go", "pkg", "mod", "ro")) {
		t.Fatal("expected read-only go module dir removed")
	}
}

func TestMiseToolsRemovedLastAndOnlyAfter30Days(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	now := time.Unix(1_700_000_000, 0)
	w, err := New(Options{
		Dir:              dir,
		Socket:           sock,
		BuildDiskLimitGB: 1,
		BuildCopyHours:   24,
		Now:              func() time.Time { return now },
		Statfs:           func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	const scale = int64(600 << 20)
	w.sizeFn = func(_ context.Context, root string) int64 {
		var n int64
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.Type()&os.ModeSymlink != 0 || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(p, "unit.bin") {
				n += scale
			}
			return nil
		})
		return n
	}

	pDir := filepath.Join(dir, "projects", "proj-a")
	oldTool := filepath.Join(pDir, ".local", "share", "mise", "installs", "node", "20.0.0", "unit.bin")
	newTool := filepath.Join(pDir, ".local", "share", "mise", "installs", "go", "1.27.5", "unit.bin")
	makeFile(t, oldTool, 1)
	makeFile(t, newTool, 1)
	w.diskMeta.ProjectUsed["proj-a"] = now.Add(-1 * time.Hour).UnixMilli()
	w.diskMeta.MiseUsed[miseToolKey("proj-a", "node", "20.0.0")] = now.Add(-31 * 24 * time.Hour).UnixMilli()
	w.diskMeta.MiseUsed[miseToolKey("proj-a", "go", "1.27.5")] = now.Add(-10 * 24 * time.Hour).UnixMilli()

	w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanLimit)
	if pathExists(filepath.Join(pDir, ".local", "share", "mise", "installs", "node", "20.0.0")) {
		t.Fatal("expected 31-day unused mise tool removed")
	}
	if !pathExists(newTool) {
		t.Fatal("expected 10-day mise tool kept")
	}
}

func TestBuildCopyAgeUsesPersistedMetadataNotMtime(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	now := time.Unix(1_700_000_000, 0)
	w, err := New(Options{
		Dir:              dir,
		Socket:           sock,
		BuildDiskLimitGB: 15,
		BuildCopyHours:   24,
		Now:              func() time.Time { return now },
		Statfs:           func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	pDir := filepath.Join(dir, "projects", "proj-a")
	makeFile(t, filepath.Join(pDir, "builds", "OLD-COPY", "a.txt"), 1)
	makeFile(t, filepath.Join(pDir, "builds", "FRESH-COPY", "a.txt"), 1)

	// Set OLD-COPY's last use to 25h ago, and FRESH-COPY's mtime to 100h ago while last use is recent.
	w.diskMeta.CopyUsed[copyKey("proj-a", "OLD-COPY")] = now.Add(-25 * time.Hour).UnixMilli()
	w.diskMeta.CopyUsed[copyKey("proj-a", "FRESH-COPY")] = now.Add(-1 * time.Hour).UnixMilli()
	w.mu.Lock()
	w.saveDiskStateLocked()
	w.mu.Unlock()
	veryOld := now.Add(-100 * time.Hour)
	_ = os.Chtimes(filepath.Join(pDir, "builds", "FRESH-COPY"), veryOld, veryOld)

	// Reload worker to verify metadata survives restart.
	w2, err := New(Options{
		Dir:              dir,
		Socket:           sock,
		BuildDiskLimitGB: 15,
		BuildCopyHours:   24,
		Now:              func() time.Time { return now },
		Statfs:           func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	w2.sizeFn = func(context.Context, string) int64 { return 1024 }
	removed := w2.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanLimit)
	if len(removed) != 1 || removed[0].ProjectID != "proj-a" || removed[0].WorkKey != "OLD-COPY" {
		t.Fatalf("expected only proj-a/OLD-COPY removed, got %+v", removed)
	}
	if !pathExists(filepath.Join(pDir, "builds", "FRESH-COPY")) {
		t.Fatal("FRESH-COPY must not be removed based on tree mtime")
	}
}

func TestRemoveTreeDoesNotFollowSymlinkOutsideWork(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	outside := t.TempDir()
	keepFile := filepath.Join(outside, "keep.txt")
	makeFile(t, keepFile, 16)

	if err := os.MkdirAll(filepath.Join(dir, "builds", "SYM-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "builds", "SYM-1", "out-link")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := removeTreeNoFollow(context.Background(), root, "builds/SYM-1", true); err != nil {
		t.Fatalf("removeTreeNoFollow: %v", err)
	}
	if pathExists(filepath.Join(dir, "builds", "SYM-1")) {
		t.Fatal("expected build copy removed")
	}
	if !pathExists(keepFile) {
		t.Fatal("symlink target outside /work must never be deleted")
	}
}

func TestLowFreeSpaceStopsRunAndRemovesCopy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	var freeGB atomic.Int64
	freeGB.Store(20 << 30)
	var watchMarker atomic.Pointer[string]

	ready := make(chan struct{})
	w, err := New(Options{
		Dir:               dir,
		Socket:            sock,
		BuildDiskLimitGB:  15,
		MinFreeGB:         5,
		FreeCheckInterval: 5 * time.Millisecond,
		DiskInterval:      time.Hour,
		Unconfined:        runtime.GOOS != "linux",
		Ready:             ready,
		Statfs: func(string) (uint64, uint64, error) {
			if mp := watchMarker.Load(); mp != nil && pathExists(*mp) {
				return 1 << 30, 50 << 30, nil
			}
			return uint64(freeGB.Load()), 50 << 30, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	<-ready

	// Pre-run low space fails before running command with clear error.
	freeGB.Store(2 << 30)
	conn := dialWorker(t, sock)
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "low-pre",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-PRE",
		Command:    "echo should-not-run",
		TimeoutSec: 30,
		FullSync:   true,
	})
	var preResp buildproto.WorkerMsg
	for {
		if err := buildproto.ReadFrame(conn, &preResp); err != nil {
			t.Fatalf("read preResp: %v", err)
		}
		if preResp.Type == buildproto.MsgStatus {
			continue
		}
		break
	}
	conn.Close()
	if preResp.Type != buildproto.MsgError || !strings.Contains(preResp.Error, "not enough disk space on the builder:") {
		t.Fatalf("expected clear low-space error, got %+v", preResp)
	}

	// While running: start with 20 GB free, drop to 1 GB once marker exists, verify stop + copy removed.
	freeGB.Store(20 << 30)
	marker := filepath.Join(dir, "projects", "proj-a", "builds", "KUR-LOW", "started.flag")
	watchMarker.Store(&marker)
	conn = dialWorker(t, sock)
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "low-run",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-LOW",
		Command:    "touch started.flag && while true; do :; done",
		TimeoutSec: 60,
		FullSync:   true,
	})
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "low-run"})
	var runResp buildproto.WorkerMsg
	for {
		if err := buildproto.ReadFrame(conn, &runResp); err != nil {
			t.Fatalf("read runResp: %v", err)
		}
		if runResp.Type == buildproto.MsgError || runResp.Type == buildproto.MsgDone {
			break
		}
	}
	conn.Close()
	if runResp.Type != buildproto.MsgError || !strings.Contains(runResp.Error, "not enough disk space on the builder:") {
		t.Fatalf("expected low-space error during run, got %+v", runResp)
	}
	if pathExists(filepath.Join(dir, "projects", "proj-a", "builds", "KUR-LOW")) {
		t.Fatal("expected build copy removed after low-space stop")
	}

	cancel()
	<-done
}

func TestDoubleLimitStopsRunningBuild(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	var wRef atomic.Pointer[Worker]
	marker := filepath.Join(dir, "projects", "proj-a", "builds", "KUR-BIG", "started.flag")
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:               dir,
		Socket:            sock,
		BuildDiskLimitGB:  1,
		FreeCheckInterval: 5 * time.Millisecond,
		DiskInterval:      time.Hour,
		Unconfined:        runtime.GOOS != "linux",
		Ready:             ready,
		Statfs: func(string) (uint64, uint64, error) {
			if wp := wRef.Load(); wp != nil && pathExists(marker) {
				wp.diskUsed.Store((2 << 30) + 1)
			}
			return 20 << 30, 50 << 30, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	wRef.Store(w)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	<-ready

	conn := dialWorker(t, sock)
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "big-run",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-BIG",
		Command:    "touch started.flag && while true; do :; done",
		TimeoutSec: 60,
		FullSync:   true,
	})
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "big-run"})
	var runResp buildproto.WorkerMsg
	for {
		if err := buildproto.ReadFrame(conn, &runResp); err != nil {
			t.Fatalf("read big-run: %v", err)
		}
		if runResp.Type == buildproto.MsgError || runResp.Type == buildproto.MsgDone {
			break
		}
	}
	conn.Close()
	if runResp.Type != buildproto.MsgError || !strings.Contains(runResp.Error, "exceeded twice the limit") {
		t.Fatalf("expected double-limit error, got %+v", runResp)
	}
	if pathExists(filepath.Join(dir, "projects", "proj-a", "builds", "KUR-BIG")) {
		t.Fatal("expected build copy removed after double-limit stop")
	}
	cancel()
	<-done
}

func TestMissingCopyReturnsNeedFull(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:          dir,
		Socket:       sock,
		DiskInterval: time.Hour,
		Unconfined:   runtime.GOOS != "linux",
		Ready:        ready,
		Statfs:       func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	<-ready

	conn := dialWorker(t, sock)
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "nf-1",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-MISS",
		Command:    "echo hi",
		TimeoutSec: 30,
		FullSync:   false,
	})
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "nf-1"})
	var resp buildproto.WorkerMsg
	if err := buildproto.ReadFrame(conn, &resp); err != nil {
		t.Fatalf("read need_full: %v", err)
	}
	conn.Close()
	if resp.Type != buildproto.MsgNeedFull || !resp.NeedFull {
		t.Fatalf("expected MsgNeedFull, got %+v", resp)
	}
	cancel()
	<-done
}

func TestCleanAllBelowLimitRemovesIdleAndCachesKeepsRunning(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	now := time.Unix(1_700_000_000, 0)
	w, err := New(Options{
		Dir:              dir,
		Socket:           sock,
		BuildDiskLimitGB: 15,
		BuildCopyHours:   24,
		Now:              func() time.Time { return now },
		Statfs:           func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	w.sizeFn = func(context.Context, string) int64 { return 1024 }

	pDir := filepath.Join(dir, "projects", "proj-a")
	makeFile(t, filepath.Join(pDir, "builds", "IDLE-1", "a.txt"), 1)
	makeFile(t, filepath.Join(pDir, "builds", "RUN-1", "a.txt"), 1)
	makeFile(t, filepath.Join(pDir, ".cache", "go-build", "a.bin"), 1)
	makeFile(t, filepath.Join(pDir, ".cache", "pnpm", "store", "v10", "pkg"), 1)
	makeFile(t, filepath.Join(pDir, ".cache", "unknown-tool", "data"), 1)
	makeFile(t, filepath.Join(pDir, ".cache", "cargo", "bin", "rustc"), 1)
	makeFile(t, filepath.Join(pDir, ".cache", "go", "bin", "go"), 1)

	w.diskMeta.ProjectUsed["proj-a"] = now.Add(-1 * time.Hour).UnixMilli()
	w.diskMeta.CopyUsed[copyKey("proj-a", "IDLE-1")] = now.Add(-1 * time.Hour).UnixMilli()
	w.diskMeta.CopyUsed[copyKey("proj-a", "RUN-1")] = now.Add(-1 * time.Hour).UnixMilli()
	w.applyLimits(15, 24, 5, true, []buildproto.BuildCopyRef{
		{ProjectID: "proj-a", WorkKey: "IDLE-1"},
		{ProjectID: "proj-a", WorkKey: "RUN-1"},
	})

	// With RUN-1 active, cleanAll removes idle copy and defers cache cleanup.
	w.mu.Lock()
	w.active["run-1"] = &activeRun{projectID: "proj-a", workKey: "RUN-1", cancel: func() {}}
	w.mu.Unlock()

	removed := w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanAll)
	if len(removed) != 1 || removed[0].WorkKey != "IDLE-1" {
		t.Fatalf("expected IDLE-1 removed, got %+v", removed)
	}
	if !pathExists(filepath.Join(pDir, "builds", "RUN-1")) {
		t.Fatal("running copy must not be removed by cleanAll")
	}
	if !pathExists(filepath.Join(pDir, ".cache", "go-build", "a.bin")) {
		t.Fatal("cache must wait for active build of the same project to end")
	}

	// Once active build ends, cleanAll clears caches including pnpm store and unknown .cache dir,
	// while keeping .cache/cargo/bin and .cache/go/bin.
	w.mu.Lock()
	delete(w.active, "run-1")
	w.mu.Unlock()
	w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanAll)

	for _, gone := range []string{
		filepath.Join(pDir, ".cache", "go-build", "a.bin"),
		filepath.Join(pDir, ".cache", "pnpm", "store", "v10", "pkg"),
		filepath.Join(pDir, ".cache", "unknown-tool"),
	} {
		if pathExists(gone) {
			t.Fatalf("expected %s removed by cleanAll", gone)
		}
	}
	for _, kept := range []string{
		filepath.Join(pDir, ".cache", "cargo", "bin", "rustc"),
		filepath.Join(pDir, ".cache", "go", "bin", "go"),
	} {
		if !pathExists(kept) {
			t.Fatalf("expected %s kept by cleanAll", kept)
		}
	}
}

func TestCleanFreeBelowLimitWithEnoughFreeSpaceRemovesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	now := time.Unix(1_700_000_000, 0)
	w, err := New(Options{
		Dir:              dir,
		Socket:           sock,
		BuildDiskLimitGB: 15,
		BuildCopyHours:   24,
		MinFreeGB:        5,
		Now:              func() time.Time { return now },
		Statfs:           func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	w.sizeFn = func(context.Context, string) int64 { return 1024 }

	pDir := filepath.Join(dir, "projects", "proj-a")
	makeFile(t, filepath.Join(pDir, "builds", "IDLE-1", "a.txt"), 1)
	makeFile(t, filepath.Join(pDir, ".cache", "go-build", "a.bin"), 1)
	w.diskMeta.CopyUsed[copyKey("proj-a", "IDLE-1")] = now.Add(-1 * time.Hour).UnixMilli()
	w.applyLimits(15, 24, 5, true, []buildproto.BuildCopyRef{{ProjectID: "proj-a", WorkKey: "IDLE-1"}})

	removed := w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanFree)
	if len(removed) != 0 {
		t.Fatalf("expected nothing removed, got %+v", removed)
	}
	if !pathExists(filepath.Join(pDir, "builds", "IDLE-1")) {
		t.Fatal("idle copy must stay when below limit and free space is enough")
	}
	if !pathExists(filepath.Join(pDir, ".cache", "go-build", "a.bin")) {
		t.Fatal("cache must stay when below limit and free space is enough")
	}
}

func TestRefusedLowSpaceRunSendsErrorWhileSyncFramesArrive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:              dir,
		Socket:           sock,
		BuildDiskLimitGB: 15,
		MinFreeGB:        5,
		DiskInterval:     time.Hour,
		Unconfined:       runtime.GOOS != "linux",
		Ready:            ready,
		Statfs:           func(string) (uint64, uint64, error) { return 1 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	<-ready

	conn := dialWorker(t, sock)
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "low-sync",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-SYNC",
		Command:    "echo should-not-run",
		TimeoutSec: 30,
		FullSync:   true,
	})
	// Simulate files still being sent before MsgRunStart.
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type: buildproto.MsgFileData,
		ID:   "low-sync",
		Data: []byte("hello"),
	})
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "low-sync"})

	var resp buildproto.WorkerMsg
	sawCleaning := false
	for {
		if err := buildproto.ReadFrame(conn, &resp); err != nil {
			t.Fatalf("read resp: %v", err)
		}
		if resp.Type == buildproto.MsgStatus {
			if resp.WaitReason == buildproto.WaitCleaningDisk {
				sawCleaning = true
			}
			continue
		}
		break
	}
	conn.Close()
	if !sawCleaning {
		t.Fatal("expected cleaning_disk status before low-space refusal")
	}
	if resp.Type != buildproto.MsgError || !strings.Contains(resp.Error, "not enough disk space on the builder:") {
		t.Fatalf("expected clear low-space error while files are sent, got %+v", resp)
	}
	cancel()
	<-done
}

func TestKeptAppAndBrowserDoNotHoldBackBuilds(t *testing.T) {
	setupWorker := func(t *testing.T, startLoop bool, setup func(*Worker)) (*Worker, string, string, *atomic.Int64) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "work")
		sock := shortSockPath(t)
		now := time.Unix(1_700_000_000, 0)
		ready := make(chan struct{})
		w, err := New(Options{
			Dir:              dir,
			Socket:           sock,
			BuildDiskLimitGB: 1,
			BuildCopyHours:   24,
			DiskInterval:     time.Hour,
			Unconfined:       runtime.GOOS != "linux",
			Now:              func() time.Time { return now },
			Ready:            ready,
			Statfs:           func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		var unitSize atomic.Int64
		unitSize.Store(600 << 20) // 2 units = 1200 MiB > 1024 MiB limit (target ~819 MiB)
		var firstWalkOnce sync.Once
		firstWalk := make(chan struct{})
		w.sizeFn = func(_ context.Context, root string) int64 {
			firstWalkOnce.Do(func() { close(firstWalk) })
			scale := unitSize.Load()
			var n int64
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil || d.Type()&os.ModeSymlink != 0 || d.IsDir() {
					return nil
				}
				if strings.HasSuffix(p, "unit.bin") {
					n += scale
				}
				return nil
			})
			return n
		}
		pDir := filepath.Join(dir, "projects", "proj-a")
		makeFile(t, filepath.Join(pDir, "builds", "APP-1", "unit.bin"), 1)
		makeFile(t, filepath.Join(pDir, ".cache", "go-build", "unit.bin"), 1)
		w.diskMeta.ProjectUsed["proj-a"] = now.Add(-1 * time.Hour).UnixMilli()
		w.diskMeta.CopyUsed[copyKey("proj-a", "APP-1")] = now.Add(-1 * time.Hour).UnixMilli()
		w.applyLimits(1, 24, 5, true, []buildproto.BuildCopyRef{{ProjectID: "proj-a", WorkKey: "APP-1"}})
		if setup != nil {
			w.mu.Lock()
			setup(w)
			w.mu.Unlock()
		}

		if startLoop {
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- w.Run(ctx) }()
			<-ready
			<-firstWalk
			w.cleanMu.Lock()
			w.cleanMu.Unlock()
			t.Cleanup(func() {
				cancel()
				<-done
			})
		}
		return w, sock, pDir, &unitSize
	}

	runBuild := func(t *testing.T, sock, id, projectID, workKey string) (buildproto.WorkerMsg, []string) {
		t.Helper()
		conn := dialWorker(t, sock)
		defer conn.Close()
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         id,
			ProjectID:  projectID,
			WorkKey:    workKey,
			Command:    "echo ok",
			TimeoutSec: 30,
			FullSync:   true,
		})
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: id})
		var reasons []string
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(conn, &m); err != nil {
				t.Fatalf("read frame for %s: %v", id, err)
			}
			if m.Type == buildproto.MsgStatus {
				reasons = append(reasons, m.WaitReason)
				continue
			}
			if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
				return m, reasons
			}
		}
	}

	for _, tc := range []struct {
		name  string
		add   func(w *Worker)
		clear func(w *Worker)
	}{
		{
			name: "kept_app",
			add: func(w *Worker) {
				w.apps["app-1"] = &activeRun{projectID: "proj-a", workKey: "APP-1", cancel: func() {}}
			},
			clear: func(w *Worker) { delete(w.apps, "app-1") },
		},
		{
			name: "open_browser",
			add: func(w *Worker) {
				w.browsers["br-1"] = &activeBrowser{id: "br-1", projectID: "proj-a", workKey: "APP-1", cancel: func() {}}
			},
			clear: func(w *Worker) { delete(w.browsers, "br-1") },
		},
		{
			name: "starting_app",
			add: func(w *Worker) {
				w.starting["app-start"] = buildproto.BuildCopyRef{ProjectID: "proj-a", WorkKey: "APP-1"}
				w.startingApps["app-start"] = true
			},
			clear: func(w *Worker) {
				delete(w.starting, "app-start")
				delete(w.startingApps, "app-start")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, sock, pDir, _ := setupWorker(t, true, tc.add)

			w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanLimit)
			if !pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
				t.Fatalf("%s: cache must stay protected while %s is active", tc.name, tc.name)
			}
			if !pathExists(filepath.Join(pDir, "builds", "APP-1", "unit.bin")) {
				t.Fatalf("%s: copy must stay protected while %s is active", tc.name, tc.name)
			}
			w.mu.Lock()
			draining, pending := w.drainForClean, w.cleanPending
			w.mu.Unlock()
			if draining {
				t.Fatalf("%s: drainForClean must stay false", tc.name)
			}
			if !pending {
				t.Fatalf("%s: cleanPending must be recorded", tc.name)
			}

			// A new build in the same project begins and finishes without waiting for the app/browser.
			resp, reasons := runBuild(t, sock, "b-"+tc.name, "proj-a", "KUR-NEXT")
			if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
				t.Fatalf("%s: expected build to succeed, got %+v", tc.name, resp)
			}
			if len(reasons) != 2 || reasons[0] != buildproto.WaitCleaningDisk || reasons[1] != "" {
				t.Fatalf("%s: expected only pre-run cleaning_disk transition, got %v", tc.name, reasons)
			}
			if !pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
				t.Fatalf("%s: cache must still stay protected after build finishes", tc.name)
			}

			// Ending the app/browser cleans the deferred cache.
			w.mu.Lock()
			tc.clear(w)
			w.mu.Unlock()
			w.maybeCleanDeferred(context.Background())

			if pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
				t.Fatalf("%s: expected deferred cache cleaned once %s ended", tc.name, tc.name)
			}
			w.mu.Lock()
			stillPending := w.cleanPending
			w.mu.Unlock()
			if stillPending {
				t.Fatalf("%s: expected cleanPending cleared after cleanup", tc.name)
			}
		})
	}

	t.Run("running_build_holds_back_and_reports_wait_reason", func(t *testing.T) {
		w, sock, pDir, _ := setupWorker(t, true, func(w *Worker) {
			w.active["run-1"] = &activeRun{projectID: "proj-a", workKey: "APP-1", cancel: func() {}}
		})

		w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanLimit)
		w.mu.Lock()
		draining := w.drainForClean
		w.mu.Unlock()
		if !draining {
			t.Fatal("expected drainForClean true while build is running")
		}

		conn := dialWorker(t, sock)
		defer conn.Close()
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         "wait-1",
			ProjectID:  "proj-b",
			WorkKey:    "KUR-WAIT",
			Command:    "echo after-clean",
			TimeoutSec: 30,
			FullSync:   true,
		})
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "wait-1"})

		var first buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &first); err != nil {
			t.Fatalf("read first frame: %v", err)
		}
		if first.Type != buildproto.MsgStatus || first.WaitReason != buildproto.WaitCleaningDisk {
			t.Fatalf("expected MsgStatus cleaning_disk, got %+v", first)
		}

		// End the blocking build and drain caches: waiting build receives clear status and completes.
		w.mu.Lock()
		delete(w.active, "run-1")
		w.mu.Unlock()
		w.maybeDrainClean(context.Background())

		if pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
			t.Fatal("expected cache cleaned after blocking build ended")
		}
		sawCleared := false
		var final buildproto.WorkerMsg
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(conn, &m); err != nil {
				t.Fatalf("read frame: %v", err)
			}
			if m.Type == buildproto.MsgStatus && m.WaitReason == "" {
				sawCleared = true
				continue
			}
			if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
				final = m
				break
			}
		}
		if !sawCleared {
			t.Fatal("expected MsgStatus clearing wait_reason once cleanup finished")
		}
		if final.Type != buildproto.MsgDone || final.ExitCode != 0 {
			t.Fatalf("expected waiting build to succeed, got %+v", final)
		}
	})

	t.Run("clean_all_deferred_by_app_survives_limit_clean", func(t *testing.T) {
		w, _, pDir, unitSize := setupWorker(t, false, func(w *Worker) {
			w.apps["app-1"] = &activeRun{projectID: "proj-a", workKey: "APP-1", cancel: func() {}}
		})

		w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanAll)
		w.mu.Lock()
		pending, mode := w.cleanPending, w.cleanPendingMode
		w.mu.Unlock()
		if !pending || mode != cleanAll {
			t.Fatalf("expected cleanPending=true mode=cleanAll, got pending=%v mode=%v", pending, mode)
		}

		// Shrink apparent size below target so a cleanLimit pass finishes without needing more.
		unitSize.Store(50 << 20)
		w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanLimit)
		w.mu.Lock()
		pending, mode = w.cleanPending, w.cleanPendingMode
		w.mu.Unlock()
		if !pending || mode != cleanAll {
			t.Fatalf("expected cleanAll pending to survive cleanLimit, got pending=%v mode=%v", pending, mode)
		}

		unitSize.Store(600 << 20)
		w.mu.Lock()
		delete(w.apps, "app-1")
		w.mu.Unlock()
		w.maybeCleanDeferred(context.Background())

		if pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
			t.Fatal("expected deferred cleanAll to remove cache once app ended")
		}
		w.mu.Lock()
		pending = w.cleanPending
		w.mu.Unlock()
		if pending {
			t.Fatal("expected cleanPending cleared after deferred cleanAll")
		}
	})

	freePort := func(t *testing.T) int {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		return port
	}

	t.Run("real_app_exit_cleans_deferred", func(t *testing.T) {
		w, _, pDir, _ := setupWorker(t, false, nil)
		port := freePort(t)
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		appDone := make(chan struct{})
		go func() {
			defer close(appDone)
			defer sConn.Close()
			w.handleAppStart(context.Background(), sConn, buildproto.WorkerMsg{
				Type:       buildproto.MsgAppStart,
				Protocol:   buildproto.ProtocolVersion,
				ID:         "real-app",
				ProjectID:  "proj-a",
				WorkKey:    "APP-1",
				Command:    "echo ready && exec sleep 60",
				Port:       port,
				TimeoutSec: 15,
				FullSync:   false,
			})
		}()
		writeDone := make(chan struct{})
		go func() {
			defer close(writeDone)
			_ = buildproto.WriteFrame(cConn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "real-app"})
		}()

		var out strings.Builder
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(cConn, &m); err != nil {
				t.Fatalf("read app start frame: %v", err)
			}
			if m.Type == buildproto.MsgOutput {
				out.Write(m.Data)
				if strings.Contains(out.String(), "ready") {
					break
				}
				continue
			}
			if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
				t.Fatalf("app exited before ready: %+v out=%q", m, out.String())
			}
		}
		<-writeDone

		w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanLimit)
		if !pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
			t.Fatal("cache must stay protected while real app runs")
		}
		w.mu.Lock()
		draining, pending := w.drainForClean, w.cleanPending
		w.mu.Unlock()
		if draining || !pending {
			t.Fatalf("expected drainForClean=false cleanPending=true, got draining=%v pending=%v", draining, pending)
		}

		stopSent := make(chan struct{})
		go func() {
			defer close(stopSent)
			_ = buildproto.WriteFrame(cConn, buildproto.WorkerMsg{Type: buildproto.MsgAppStop, ID: "real-app"})
		}()
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(cConn, &m); err != nil {
				t.Fatalf("read app stop frame: %v", err)
			}
			if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
				break
			}
		}
		<-stopSent
		<-appDone

		if pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
			t.Fatal("expected deferred cache cleaned when real app ended")
		}
		w.mu.Lock()
		pending = w.cleanPending
		w.mu.Unlock()
		if pending {
			t.Fatal("expected cleanPending cleared after real app ended")
		}
	})

	t.Run("starting_app_need_full_cleans_deferred_clean_all", func(t *testing.T) {
		w, _, pDir, _ := setupWorker(t, false, nil)
		port := freePort(t)
		cConn, sConn := net.Pipe()
		appDone := make(chan struct{})
		go func() {
			defer close(appDone)
			defer sConn.Close()
			w.handleAppStart(context.Background(), sConn, buildproto.WorkerMsg{
				Type:       buildproto.MsgAppStart,
				Protocol:   buildproto.ProtocolVersion,
				ID:         "app-miss",
				ProjectID:  "proj-a",
				WorkKey:    "APP-MISS",
				Command:    "echo never",
				Port:       port,
				TimeoutSec: 15,
				FullSync:   false,
			})
		}()

		var resp buildproto.WorkerMsg
		if err := buildproto.ReadFrame(cConn, &resp); err != nil {
			t.Fatalf("read need_full: %v", err)
		}
		if resp.Type != buildproto.MsgNeedFull {
			t.Fatalf("expected MsgNeedFull, got %+v", resp)
		}

		// handleAppStart is now past waitIfDrainingOrRemoving and blocked in drainSyncFrames.
		w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanAll)
		if !pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
			t.Fatal("cache must stay protected while starting app is registered")
		}
		w.mu.Lock()
		draining, pending, mode := w.drainForClean, w.cleanPending, w.cleanPendingMode
		w.mu.Unlock()
		if draining || !pending || mode != cleanAll {
			t.Fatalf("expected draining=false pending=true mode=cleanAll, got draining=%v pending=%v mode=%v", draining, pending, mode)
		}

		_ = cConn.Close()
		<-appDone

		if pathExists(filepath.Join(pDir, ".cache", "go-build", "unit.bin")) {
			t.Fatal("expected deferred cleanAll to remove cache when starting app exited on need_full")
		}
		w.mu.Lock()
		pending, mode = w.cleanPending, w.cleanPendingMode
		w.mu.Unlock()
		if pending || mode != cleanLimit {
			t.Fatalf("expected cleanPending cleared and mode reset, got pending=%v mode=%v", pending, mode)
		}
	})
}

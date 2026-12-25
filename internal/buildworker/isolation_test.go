package buildworker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 2 && os.Args[1] == "build-exec" {
		if err := ExecCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) >= 2 && testMainExtra(os.Args[1:]) {
		return
	}
	os.Exit(m.Run())
}

func TestParseProcStatPPid(t *testing.T) {
	state, ppid, err := parseProcStatPPid([]byte("42 (weird (proc) name) S 17 42 42 0 -1"))
	if err != nil {
		t.Fatalf("parseProcStatPPid: %v", err)
	}
	if state != 'S' || ppid != 17 {
		t.Fatalf("got state=%q ppid=%d, want 'S', 17", state, ppid)
	}
	if _, _, err := parseProcStatPPid([]byte("broken")); err == nil {
		t.Fatal("expected error for malformed stat")
	}
}

func TestPeerAllowed(t *testing.T) {
	const self = 100
	parents := map[int]int{
		101: 100, // direct child of worker
		102: 101, // grandchild of worker
		103: 100, // orphaned descendant reparented to subreaper
		200: 50,  // sibling branch
		50:  1,   // init
	}
	readPPid := func(pid int) (int, error) {
		p, ok := parents[pid]
		if !ok {
			return 0, errors.New("not found")
		}
		return p, nil
	}
	cases := []struct {
		name string
		pid  int
		want bool
	}{
		{"other pid namespace", 0, true},
		{"worker itself", self, true},
		{"negative pid", -1, false},
		{"direct child", 101, false},
		{"grandchild", 102, false},
		{"reparented orphan", 103, false},
		{"sibling process", 200, true},
		{"exited unreadable peer", 999, false},
	}
	for _, tc := range cases {
		if got := peerAllowed(tc.pid, self, readPPid); got != tc.want {
			t.Errorf("%s (pid=%d): got %v, want %v", tc.name, tc.pid, got, tc.want)
		}
	}
}

func TestCrossProjectCleaningOrderAndBusyProtection(t *testing.T) {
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
	// Same work key KUR-1 in three projects: proj-busy (active), proj-old (oldest idle), proj-mid (newer idle).
	// Total = 4 * 270 MiB = 1080 MiB > 1024 MiB, target = ~819 MiB:
	// clearing proj-old cache drops to 810 MiB <= 819 MiB, so proj-mid cache and proj-busy copy/cache stay.
	makeFile(t, filepath.Join(dir, "projects", "proj-busy", "builds", "KUR-1", "unit.bin"), 1)
	makeFile(t, filepath.Join(dir, "projects", "proj-busy", ".cache", "go-build", "unit.bin"), 1)
	makeFile(t, filepath.Join(dir, "projects", "proj-old", ".cache", "go-build", "unit.bin"), 1)
	makeFile(t, filepath.Join(dir, "projects", "proj-mid", ".cache", "go-build", "unit.bin"), 1)
	makeFile(t, filepath.Join(dir, "projects", "proj-old", "tmp", "stale", "x.tmp"), 1)
	makeFile(t, filepath.Join(dir, "projects", "proj-busy", "tmp", "run-live", "x.tmp"), 1)

	w.sizeFn = func(_ context.Context, root string) int64 {
		var n int64
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.Type()&os.ModeSymlink != 0 || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(p, "unit.bin") {
				n += 270 << 20
			}
			return nil
		})
		return n
	}

	w.diskMeta.ProjectUsed["proj-busy"] = now.Add(-10 * time.Hour).UnixMilli()
	w.diskMeta.ProjectUsed["proj-old"] = now.Add(-5 * time.Hour).UnixMilli()
	w.diskMeta.ProjectUsed["proj-mid"] = now.Add(-2 * time.Hour).UnixMilli()
	w.diskMeta.CopyUsed[copyKey("proj-busy", "KUR-1")] = now.Add(-1 * time.Hour).UnixMilli()
	w.registerActiveTmp(projectTmpKey("proj-busy", "run-live"))

	w.mu.Lock()
	w.active["run-busy"] = &activeRun{projectID: "proj-busy", workKey: "KUR-1", cancel: func() {}}
	w.mu.Unlock()

	w.cleanVolume(context.Background(), buildproto.BuildCopyRef{}, cleanLimit)

	if pathExists(filepath.Join(dir, "projects", "proj-old", "tmp", "stale")) {
		t.Fatal("expected proj-old leftover tmp removed")
	}
	if !pathExists(filepath.Join(dir, "projects", "proj-busy", "tmp", "run-live")) {
		t.Fatal("active project tmp must stay")
	}
	if pathExists(filepath.Join(dir, "projects", "proj-old", ".cache", "go-build", "unit.bin")) {
		t.Fatal("expected oldest idle project cache cleared first")
	}
	if !pathExists(filepath.Join(dir, "projects", "proj-mid", ".cache", "go-build", "unit.bin")) {
		t.Fatal("newer idle project cache must stay once limit target is met")
	}
	if !pathExists(filepath.Join(dir, "projects", "proj-busy", "builds", "KUR-1", "unit.bin")) {
		t.Fatal("busy project build copy must stay")
	}
	if !pathExists(filepath.Join(dir, "projects", "proj-busy", ".cache", "go-build", "unit.bin")) {
		t.Fatal("busy project cache must stay")
	}
	if w.diskUsed.Load() != 810<<20 {
		t.Fatalf("expected combined diskUsed 810 MiB, got %d", w.diskUsed.Load())
	}
	w.mu.Lock()
	draining := w.drainForClean
	w.mu.Unlock()
	if draining {
		t.Fatal("drainForClean must stay false once idle project cleanup met the target")
	}
}

func TestSymlinkInProjectDirRejected(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	outside := t.TempDir()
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

	projA := filepath.Join(dir, "projects", "proj-a")
	if err := os.MkdirAll(projA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(projA, "builds")); err != nil {
		t.Fatal(err)
	}

	conn := dialWorker(t, sock)
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "sym-run",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-1",
		Command:    "echo should-not-run",
		TimeoutSec: 30,
		FullSync:   true,
	})
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "sym-run"})
	var resp buildproto.WorkerMsg
	if err := buildproto.ReadFrame(conn, &resp); err != nil {
		t.Fatalf("read resp: %v", err)
	}
	conn.Close()
	if resp.Type != buildproto.MsgError || !strings.Contains(resp.Error, "real directory") {
		t.Fatalf("expected symlink builds dir rejected, got %+v", resp)
	}
	cancel()
	<-done
}

func TestLandlockRefusedWhenUnavailable(t *testing.T) {
	if runtime.GOOS == "linux" {
		if _, err := probeLandlock(); err == nil {
			t.Skip("landlock is enabled in this kernel")
		}
	}
	dir := filepath.Join(t.TempDir(), "work")
	sock := shortSockPath(t)
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:          dir,
		Socket:       sock,
		DiskInterval: time.Hour,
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
		ID:         "no-ll",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-1",
		Command:    "echo nope",
		TimeoutSec: 30,
		FullSync:   true,
	})
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "no-ll"})
	var resp buildproto.WorkerMsg
	if err := buildproto.ReadFrame(conn, &resp); err != nil {
		t.Fatalf("read resp: %v", err)
	}
	conn.Close()
	if resp.Type != buildproto.MsgError || !strings.Contains(resp.Error, "KURA_BUILD_UNCONFINED=true") {
		t.Fatalf("expected clear refusal naming KURA_BUILD_UNCONFINED=true, got %+v", resp)
	}
	cancel()
	<-done
}

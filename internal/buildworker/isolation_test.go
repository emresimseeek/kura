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

func TestSymlinkSwapsNeverEscapeProject(t *testing.T) {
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

	projA := filepath.Join(dir, "projects", "proj-a")
	projB := filepath.Join(dir, "projects", "proj-b")
	secretPath := filepath.Join(projB, "builds", "OTH-1", "secret.txt")
	makeFile(t, secretPath, 0)
	if err := os.WriteFile(secretPath, []byte("secret-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmpBKeep := filepath.Join(projB, "tmp", "keep.txt")
	makeFile(t, tmpBKeep, 4)

	sendRunWithFile := func(id, projectID, workKey, rel, body, cmd string, fullSync bool, del []string) (buildproto.WorkerMsg, map[string]string, map[string]string) {
		conn := dialWorker(t, sock)
		defer conn.Close()
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         id,
			ProjectID:  projectID,
			WorkKey:    workKey,
			Command:    cmd,
			TimeoutSec: 30,
			FullSync:   fullSync,
		})
		if len(del) > 0 {
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgSyncDelete, ID: id, Deleted: del})
		}
		if rel != "" {
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
				Type: buildproto.MsgFileStart, ID: id,
				File: &buildproto.FileEntry{Path: rel, Mode: "100644", Size: int64(len(body))},
			})
			if len(body) > 0 {
				_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileData, ID: id, Data: []byte(body)})
			}
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileEnd, ID: id})
		}
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: id})
		synced := map[string]string{}
		links := map[string]string{}
		var curPath string
		var curData []byte
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(conn, &m); err != nil {
				t.Fatalf("read frame for %s: %v", id, err)
			}
			switch m.Type {
			case buildproto.MsgFileStart:
				if m.File.Mode == "120000" {
					links[m.File.Path] = m.File.Target
					continue
				}
				curPath = m.File.Path
				curData = nil
			case buildproto.MsgFileData:
				curData = append(curData, m.Data...)
			case buildproto.MsgFileEnd:
				synced[curPath] = string(curData)
			case buildproto.MsgDone, buildproto.MsgError, buildproto.MsgNeedFull:
				return m, synced, links
			}
		}
	}

	// Case 1: proj-a/builds is a symlink to proj-b/builds.
	if err := os.MkdirAll(projA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(projB, "builds"), filepath.Join(projA, "builds")); err != nil {
		t.Fatal(err)
	}
	resp, _, _ := sendRunWithFile("sym-builds", "proj-a", "OTH-1", "injected.txt", "bad", "echo nope", true, []string{"secret.txt"})
	if resp.Type != buildproto.MsgError || !strings.Contains(resp.Error, "real directory") {
		t.Fatalf("expected builds symlink rejected, got %+v", resp)
	}
	conn := dialWorker(t, sock)
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRemove, ProjectID: "proj-a", WorkKey: "OTH-1"})
	var rmResp buildproto.WorkerMsg
	_ = buildproto.ReadFrame(conn, &rmResp)
	conn.Close()
	if rmResp.Type != buildproto.MsgError {
		t.Fatalf("expected MsgRemove refused on builds symlink, got %+v", rmResp)
	}
	if pathExists(filepath.Join(projB, "builds", "OTH-1", "injected.txt")) || !pathExists(secretPath) {
		t.Fatal("builds symlink escaped into project B")
	}

	// Case 2: proj-a/tmp is a symlink to proj-b/tmp.
	_ = os.Remove(filepath.Join(projA, "builds"))
	if err := os.MkdirAll(filepath.Join(projA, "builds"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(projB, "tmp"), filepath.Join(projA, "tmp")); err != nil {
		t.Fatal(err)
	}
	resp, _, _ = sendRunWithFile("sym-tmp", "proj-a", "KUR-TMP", "a.txt", "ok", "echo nope", true, nil)
	if resp.Type != buildproto.MsgError || !strings.Contains(resp.Error, "real directory") {
		t.Fatalf("expected tmp symlink rejected, got %+v", resp)
	}
	if !pathExists(tmpBKeep) {
		t.Fatal("tmp symlink touched project B tmp")
	}
	_ = os.Remove(filepath.Join(projA, "tmp"))

	// Case 3: proj-a/builds/KUR-1 is a symlink to proj-b/builds/OTH-1.
	if err := os.Symlink(filepath.Join(projB, "builds", "OTH-1"), filepath.Join(projA, "builds", "KUR-1")); err != nil {
		t.Fatal(err)
	}
	resp, _, _ = sendRunWithFile("sym-copy", "proj-a", "KUR-1", "injected.txt", "bad", "echo nope", true, []string{"secret.txt"})
	if resp.Type != buildproto.MsgError || !strings.Contains(resp.Error, "real directory") {
		t.Fatalf("expected copy symlink rejected, got %+v", resp)
	}
	if pathExists(filepath.Join(projB, "builds", "OTH-1", "injected.txt")) || !pathExists(secretPath) {
		t.Fatal("copy symlink escaped into project B")
	}
	conn = dialWorker(t, sock)
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRemove, ProjectID: "proj-a", WorkKey: "KUR-1"})
	_ = buildproto.ReadFrame(conn, &rmResp)
	conn.Close()
	if !pathExists(secretPath) || pathExists(filepath.Join(projA, "builds", "KUR-1")) {
		t.Fatal("MsgRemove must unlink symlink without deleting project B copy")
	}

	// Case 4: parent folder inside copy is a symlink to project B before sync and before sync-back.
	copyA := filepath.Join(projA, "builds", "KUR-SUB")
	if err := os.MkdirAll(copyA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(projB, "builds", "OTH-1"), filepath.Join(copyA, "sub")); err != nil {
		t.Fatal(err)
	}
	resp, _, _ = sendRunWithFile("sym-parent-in", "proj-a", "KUR-SUB", "sub/injected.txt", "bad", "echo nope", false, []string{"sub/secret.txt"})
	if resp.Type != buildproto.MsgError {
		t.Fatalf("expected parent symlink rejected during sync-in, got %+v", resp)
	}
	if pathExists(filepath.Join(projB, "builds", "OTH-1", "injected.txt")) || !pathExists(secretPath) {
		t.Fatal("parent symlink escaped into project B during sync-in")
	}
	_ = os.Remove(filepath.Join(copyA, "sub"))

	// Sync-back: command swaps sub/ for a symlink to project B before post-run snapshot.
	resp, synced, links := sendRunWithFile("sym-parent-out", "proj-a", "KUR-SUB", "seed.txt", "ok",
		fmt.Sprintf("ln -s %q sub && echo own > own.txt", filepath.Join(projB, "builds", "OTH-1")), false, nil)
	if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
		t.Fatalf("sym-parent-out failed: %+v", resp)
	}
	if synced["own.txt"] != "own\n" {
		t.Fatalf("expected own.txt synced back, got %v", synced)
	}
	for k := range synced {
		if strings.HasPrefix(k, "sub/") || k == "sub" {
			t.Fatalf("project B content leaked through parent symlink: %v", synced)
		}
	}
	for k := range links {
		if strings.HasPrefix(k, "sub/") || k == "sub" {
			t.Fatalf("escaping symlink leaked in sync-back: %v", links)
		}
	}

	// Honest case: nested directory writes and valid in-tree symlink still work.
	resp, synced, links = sendRunWithFile("honest", "proj-a", "KUR-OK", "dir/in.txt", "hello",
		"echo out > dir/out.txt && ln -s in.txt dir/link.txt", true, nil)
	if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
		t.Fatalf("honest run failed: %+v", resp)
	}
	if synced["dir/out.txt"] != "out\n" || links["dir/link.txt"] != "in.txt" {
		t.Fatalf("expected dir/out.txt and dir/link.txt synced back, got files=%v links=%v", synced, links)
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

func TestTempDirRegisteredBeforeCreation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		projectID string
		prefix    string
	}{
		{"project_run", "proj-a", "run-"},
		{"worker_git", "", "kura-git-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			w, err := New(Options{Dir: dir, Socket: filepath.Join(dir, "build.sock"), Unconfined: true})
			if err != nil {
				t.Fatal(err)
			}
			tmpDir := w.tmpDir
			if tc.projectID != "" {
				tmpDir = filepath.Join(dir, "projects", tc.projectID, "tmp")
			}
			if err := os.MkdirAll(tmpDir, 0o700); err != nil {
				t.Fatal(err)
			}
			staleDir := filepath.Join(tmpDir, tc.prefix+"stale")
			if err := os.MkdirAll(staleDir, 0o700); err != nil {
				t.Fatal(err)
			}

			dirRoot, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer dirRoot.Close()
			tmpRoot, err := os.OpenRoot(tmpDir)
			if err != nil {
				t.Fatal(err)
			}
			defer tmpRoot.Close()

			hookRan := false
			w.afterRegisterTmp = func(key string) {
				hookRan = true
				w.mu.Lock()
				registered := w.activeTmp[key]
				w.mu.Unlock()
				if !registered {
					t.Errorf("temp key %q was not registered before creation", key)
				}
				name := key
				if tc.projectID != "" {
					_, name, _ = strings.Cut(key, "/")
				}
				if _, err := os.Stat(filepath.Join(tmpDir, name)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("expected temp dir %q not yet created when registered, err=%v", name, err)
				}
				w.cleanTmpLeftovers(context.Background(), dirRoot, func(context.Context, string) int64 { return 0 })
				if pathExists(staleDir) {
					t.Errorf("expected stale temp dir removed during hook cleanup")
				}
			}

			name, key, err := w.mkdirRegisteredTemp(tmpRoot, tc.projectID, tc.prefix)
			if err != nil {
				t.Fatalf("mkdirRegisteredTemp: %v", err)
			}
			if !hookRan {
				t.Fatal("expected afterRegisterTmp hook to run")
			}
			created := filepath.Join(tmpDir, name)
			if !pathExists(created) {
				t.Fatalf("expected created temp dir %s to exist", created)
			}
			// A subsequent cleanup pass while still active must preserve the folder.
			w.cleanTmpLeftovers(context.Background(), dirRoot, func(context.Context, string) int64 { return 0 })
			if !pathExists(created) {
				t.Fatalf("expected registered active temp dir %s kept during cleanup", created)
			}
			w.unregisterActiveTmp(key)
		})
	}
}

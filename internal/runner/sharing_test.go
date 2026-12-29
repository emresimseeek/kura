package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func TestSecondRunnerLeavesLiveJobAlone(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_share")
	fs.mu.Lock()
	fs.stepsStatus = 503
	fs.mu.Unlock()
	fsB := newFakeServer(t, "kura_runner_share")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/share")
	dir := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	codexShare := filepath.Join(dir, "codex-share")
	codexBin := filepath.Join(dir, "codex-bin")
	if err := os.MkdirAll(codexBin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, ver := range []string{"0.1.0", "0.2.0", "0.3.0"} {
		bin := filepath.Join(codexShare, "codex", ver, "bin", "codex")
		if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Current symlink points to 0.3.0; Runner A starts with 0.2.0 active.
	if err := os.Symlink(filepath.Join(codexShare, "codex", "0.2.0", "bin", "codex"), filepath.Join(codexBin, "codex")); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	releaseJob := make(chan struct{})
	progA := &fakeProgram{
		name:   program.Codex,
		status: program.Status{Version: "0.2.0", SignedIn: true},
		onStart: func(ctx context.Context, spec program.Spec) (*fakeSession, error) {
			// Move symlink to 0.3.0 after Runner A resolved 0.2.0 so B would prune 0.2.0 if unlocked.
			_ = os.Remove(filepath.Join(codexBin, "codex"))
			if err := os.Symlink(filepath.Join(codexShare, "codex", "0.3.0", "bin", "codex"), filepath.Join(codexBin, "codex")); err != nil {
				return nil, err
			}
			// Create an aged session folder and home folder older than WorktreeDays.
			old := now.Add(-10 * 24 * time.Hour)
			for _, sub := range []string{"codex", "home"} {
				p := filepath.Join(dir, "state", "sessions", "proj-1", sub)
				if err := os.MkdirAll(p, 0o700); err != nil {
					return nil, err
				}
				f := filepath.Join(p, "data.txt")
				if err := os.WriteFile(f, []byte("keep"), 0o600); err != nil {
					return nil, err
				}
				_ = os.Chtimes(f, old, old)
				_ = os.Chtimes(p, old, old)
			}
			s := newFakeSession("sess-live-a")
			close(started)
			go func() {
				<-releaseJob
				s.res = program.Result{Outcome: program.Done}
				s.events <- program.Event{Kind: program.Turn, Title: "done"}
				close(s.events)
			}()
			return s, nil
		},
	}

	cfg := Config{ServerURL: fs.srv.URL, Token: "kura_runner_share", Name: "r", WorktreeDays: 3, DiskLimitGB: 1}
	rA, err := New(Options{
		Dir:      dir,
		Config:   cfg,
		Programs: map[string]program.Program{program.Codex: progA},
		Now:      func() time.Time { return now },
		Log:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	rA.codexShareDir = codexShare
	rA.codexBinDir = codexBin
	procA, ok, err := repo.AcquireOwnerLock(ownerTableLockPath(rA.stateDir), procLockPath(rA.stateDir, rA.instance), false)
	if err != nil || !ok {
		t.Fatalf("acquire proc lock A: ok=%v err=%v", ok, err)
	}
	rA.procLock = procA
	defer rA.releaseProcessLock()

	job := Job{
		ID:      "job-live-1",
		Attempt: 1,
		Key:     "kura_job_tok",
		MCPURL:  fs.srv.URL + "/mcp",
		Program: program.Codex,
		Prompt:  "do work",
		Issue:   JobIssue{ID: "iss-1", Key: "KUR-10", Title: "live"},
		Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsLocal, Build: true},
		Repo:    &JobRepo{Name: "acme/share", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-10"},
	}
	if !rA.startJob(job) {
		t.Fatal("rA failed to start job")
	}
	<-started

	// Create per-process sync temp data for A and register a live build copy for A.
	syncTmpDir := filepath.Join(rA.syncDir, "run-"+rA.instance, "fetch-live")
	if err := os.MkdirAll(syncTmpDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wtKey := rA.resolveWorktreeKey(job, false)
	rA.builds.ready = true
	// Use a short directory for build.sock because Linux limits unix socket paths to 108 bytes.
	shortJobDir := filepath.Dir(shortRunnerSock(t))
	regA, err := rA.builds.registerJob(t.Context(), job, wtKey, shortJobDir, nil)
	if err != nil {
		t.Fatalf("registerJob on rA: %v", err)
	}
	defer rA.builds.unregisterJob(regA)

	// Record an old finished timestamp on the worktree to force cleanupWorktrees to try removing it.
	rA.saveWorktreeRecord(worktreeRecord{
		IssueID: "iss-1", IssueKey: "KUR-10", WorktreeKey: wtKey, ProjectID: "proj-1",
		RepoName: "acme/share", Branch: "kura/kur-10", DefaultBranch: "main",
		FinishedAt: now.Add(-10 * 24 * time.Hour).UnixMilli(),
	})
	// Wait until rA's own step is present in the spool file so we prove rB leaves it alone.
	spPath, _ := jobSpoolPath(rA.stateDir, job.ID)
	if _, err := os.Stat(spPath); err != nil {
		t.Fatalf("expected rA spool file on disk while steps return 503: %v", err)
	}

	// Start Runner B sharing the exact same directory.
	var removedOnWorker []string
	var workerMu sync.Mutex
	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var req buildproto.WorkerMsg
			if buildproto.ReadFrame(c, &req) == nil {
				switch req.Type {
				case buildproto.MsgList:
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgList, Copies: []buildproto.BuildCopyRef{
						{ProjectID: "proj-1", WorkKey: wtKey},
						{ProjectID: "proj-1", WorkKey: "OLD-DEAD"},
					}})
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				case buildproto.MsgRemove:
					workerMu.Lock()
					removedOnWorker = append(removedOnWorker, req.ProjectID+"/"+req.WorkKey)
					workerMu.Unlock()
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				}
			}
			c.Close()
		}
	}()

	cfgB := Config{ServerURL: fsB.srv.URL, Token: "kura_runner_share", Name: "r", WorktreeDays: 3, DiskLimitGB: 1}
	rB, err := New(Options{
		Dir:      dir,
		Config:   cfgB,
		Programs: map[string]program.Program{program.Codex: &fakeProgram{name: program.Codex}},
		Now:      func() time.Time { return now },
		Log:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	rB.codexShareDir = codexShare
	rB.codexBinDir = codexBin
	rB.builds.client = &BuildWorkerClient{Socket: sock}
	rB.builds.ready = true

	// Record a dead job folder and stale sync temp folder to verify B still cleans those.
	deadJobDir := filepath.Join(rB.jobsDir, "job-dead")
	deadSyncDir := filepath.Join(rB.syncDir, "run-deadproc", "fetch-old")
	if err := os.MkdirAll(deadJobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(deadSyncDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Run every startup/background operation on Runner B while A's job is still running.
	rB.cleanTempDirs()
	rB.recoverState(context.Background())
	rB.cleanupWorktrees(context.Background(), true)
	rB.pruneCodexPackages()
	rB.gcIdleRepos(context.Background())
	rB.builds.reconcileCopies(context.Background())

	// Dead folders cleaned; live job folders, state, spool, session, codex dir, repo GC, and copy untouched.
	if _, err := os.Stat(deadJobDir); !os.IsNotExist(err) {
		t.Fatalf("expected dead job dir removed")
	}
	if _, err := os.Stat(filepath.Join(rB.syncDir, "run-deadproc")); !os.IsNotExist(err) {
		t.Fatalf("expected dead sync dir removed")
	}
	for _, keep := range []string{
		filepath.Join(rA.jobsDir, job.ID),
		syncTmpDir,
		filepath.Join(rA.stateDir, job.ID+".json"),
		spPath,
		filepath.Join(dir, "state", "sessions", "proj-1", "codex"),
		filepath.Join(dir, "state", "sessions", "proj-1", "home"),
		filepath.Join(codexShare, "codex", "0.2.0"),
		filepath.Join(codexShare, "codex", "0.3.0"),
	} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected live path %s preserved by rB, err=%v", keep, err)
		}
	}
	if _, err := os.Stat(filepath.Join(codexShare, "codex", "0.1.0")); !os.IsNotExist(err) {
		t.Fatalf("expected unused codex 0.1.0 pruned")
	}
	if gc := readRepoGCStateLocked(rB.stateDir); gc["acme/share"] != now.UnixMilli() {
		t.Fatalf("expected rB to pack repo even while rA has an active job on it, got %v", gc)
	}
	busy := rB.builds.busyCopies()
	foundLiveCopy := false
	for _, ref := range busy {
		if ref.ProjectID == "proj-1" && ref.WorkKey == wtKey {
			foundLiveCopy = true
		}
	}
	if !foundLiveCopy {
		t.Fatalf("expected rB busyCopies to include rA's copy %s, got %+v", wtKey, busy)
	}
	workerMu.Lock()
	gotRemoved := append([]string(nil), removedOnWorker...)
	workerMu.Unlock()
	if len(gotRemoved) != 1 || gotRemoved[0] != "proj-1/OLD-DEAD" {
		t.Fatalf("expected only proj-1/OLD-DEAD removed on worker, got %v", gotRemoved)
	}
	if rB.startJob(job) {
		t.Fatal("rB must refuse starting the same live job")
	}
	if rB.tryReserveIssueOnly(jobIssueLockKey(job), "git-action:ga-1") {
		t.Fatal("rB must refuse reserving an issue held by rA")
	}
	if done, ok := rB.tryBeginCleanFor("issue:"+job.Issue.ID, wtKey); ok {
		rB.endClean(wtKey, done)
		t.Fatal("rB must refuse cleaning a worktree held by rA")
	}

	fsB.mu.Lock()
	bSentSteps := len(fsB.steps)
	bSentEnds := len(fsB.ends)
	fsB.mu.Unlock()
	if bSentSteps != 0 || bSentEnds != 0 {
		t.Fatalf("rB must not flush live job state; got steps=%d ends=%d", bSentSteps, bSentEnds)
	}

	// Let Runner A's job flush its steps and complete normally.
	fs.mu.Lock()
	fs.stepsStatus = 0
	fs.mu.Unlock()
	close(releaseJob)
	rA.jobsWG.Wait()

	select {
	case end := <-fs.endCh:
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected live job to finish done, got %+v", end)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for rA job end")
	}
}

func TestSharedStateFilesKeepBothProcessesUpdates(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	cfg := Config{ServerURL: "https://kura.example", Token: "tok", Name: "r"}
	rA, err := New(Options{Dir: dir, Config: cfg, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	rB, err := New(Options{Dir: dir, Config: cfg, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}

	const n = 25
	var wg sync.WaitGroup
	wg.Add(2)
	runUpdates := func(r *Runner, prefix string) {
		defer wg.Done()
		for i := range n {
			key := fmt.Sprintf("%s-%02d", prefix, i)
			r.saveWorktreeRecord(worktreeRecord{
				IssueID: "id-" + key, IssueKey: key, WorktreeKey: key,
				RepoName: "acme/app", Branch: "kura/" + strings.ToLower(key), DefaultBranch: "main",
			})
			r.builds.setCopyState(key, buildCopyState{
				ProjectID: "proj-1",
				Entries:   map[string]repo.TreeEntry{"a.go": {Mode: "100644", OID: key}},
				RepoName:  "acme/app",
			})
			r.applyRemoteDiskSettings(context.Background(), &DiskSettings{
				CleanNow:       true,
				CleanRequestID: "clean-" + key,
			})
			r.applyRemoteCheckRequest(context.Background(), true, "check-"+key)
			_, _ = updateRepoGCState(r.stateDir, func(st map[string]int64) bool {
				st["acme/"+key] = int64(i + 1)
				return true
			})
		}
	}
	go runUpdates(rA, "A")
	go runUpdates(rB, "B")
	wg.Wait()

	wts, err := readWorktreesState(rA.stateDir)
	if err != nil || len(wts) != 2*n {
		t.Fatalf("worktrees.json lost updates: len=%d want=%d err=%v", len(wts), 2*n, err)
	}
	copies, err := readBuildCopiesState(rA.stateDir)
	if err != nil || len(copies) != 2*n {
		t.Fatalf("build_copies.json lost updates: len=%d want=%d err=%v", len(copies), 2*n, err)
	}
	ds := readDiskSettingsStateLocked(rA.stateDir)
	if len(ds.SeenCleanIDs) != 2*n || len(ds.SeenCheckIDs) != 2*n {
		t.Fatalf("disk_settings.json lost updates: clean=%d check=%d want=%d", len(ds.SeenCleanIDs), len(ds.SeenCheckIDs), 2*n)
	}
	gc := readRepoGCStateLocked(rA.stateDir)
	if len(gc) != 2*n {
		t.Fatalf("repo_gc.json lost updates: len=%d want=%d", len(gc), 2*n)
	}
	// Duplicate clean_request_id observed by the other process must not trigger again.
	if rB.applyRemoteDiskSettings(context.Background(), &DiskSettings{CleanNow: true, CleanRequestID: "clean-A-00"}) {
		t.Fatal("rB should have ignored clean request already recorded by rA")
	}
}

func TestBuildPlacesSharedAcrossTwoManagers(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	rm, err := repo.NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
	if err != nil {
		t.Fatal(err)
	}
	if err := rm.SetStateDir(stateDir); err != nil {
		t.Fatal(err)
	}
	repoPath := filepath.Join(rm.ReposDir, "org", "app.git")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v: %s", err, out)
	}
	for _, wk := range []string{"KUR-A", "KUR-B", "KUR-C"} {
		if err := os.MkdirAll(filepath.Join(rm.WorkDir, wk), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := rm.WriteBuildFile(wk, buildproto.FileEntry{Path: "a.txt", Mode: "100644"}, []byte(wk)); err != nil {
			t.Fatal(err)
		}
	}

	var cur, maxSeen atomic.Int32
	entered := make(chan string, 10)
	release := make(map[string]chan struct{})
	var relMu sync.Mutex
	getRel := func(id string) chan struct{} {
		relMu.Lock()
		defer relMu.Unlock()
		ch, ok := release[id]
		if !ok {
			ch = make(chan struct{})
			release[id] = ch
		}
		return ch
	}

	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var req buildproto.WorkerMsg
				if buildproto.ReadFrame(conn, &req) != nil || req.Type != buildproto.MsgRun {
					return
				}
				for {
					var m buildproto.WorkerMsg
					if buildproto.ReadFrame(conn, &m) != nil || m.Type == buildproto.MsgRunStart {
						break
					}
				}
				n := cur.Add(1)
				for {
					prev := maxSeen.Load()
					if n <= prev || maxSeen.CompareAndSwap(prev, n) {
						break
					}
				}
				entered <- req.Command
				<-getRel(req.Command)
				cur.Add(-1)
				_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, ID: req.ID, ExitCode: 0})
			}(c)
		}
	}()

	makeBM := func(places int) *buildManager {
		r := &Runner{
			log:      slog.New(slog.DiscardHandler),
			stateDir: stateDir,
			repo:     rm,
			opts:     Options{Now: time.Now},
		}
		bm := &buildManager{
			r:                 r,
			client:            &BuildWorkerClient{Socket: sock},
			log:               r.log,
			ready:             true,
			places:            places,
			buildSlots:        newSlotPool(stateDir, "build", buildproto.MaxBuildPlaces),
			browserSlots:      newSlotPool(stateDir, "browser", buildproto.MaxBrowsersLimit),
			slotRetryInterval: 20 * time.Millisecond,
			projectOrd:        map[string][]string{},
			running:           map[string]*buildQueueItem{},
			jobs:              map[string]*buildJobReg{},
			copyState:         map[string]buildCopyState{},
			knownProjects:     map[string]string{},
			reportWake:        make(chan struct{}, 1),
		}
		return bm
	}
	makeReg := func(id, wk string) *buildJobReg {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		return &buildJobReg{
			workKey:   wk,
			outputDir: t.TempDir(),
			job:       Job{ID: id, Issue: JobIssue{ID: id, Key: wk}, Project: JobProject{ID: "proj-1", Key: "KUR", Build: true}, Repo: &JobRepo{Name: "org/app"}},
			ctx:       ctx,
			cancel:    cancel,
			builds:    map[string]string{},
			items:     map[string]*buildQueueItem{},
		}
	}

	// places = 1: bmB's build waits until bmA's build releases slot-0.
	bmA := makeBM(1)
	bmB := makeBM(1)
	regA := makeReg("jA", "KUR-A")
	regB := makeReg("jB", "KUR-B")
	resA := make(chan buildproto.JobRPCResponse, 1)
	resB := make(chan buildproto.JobRPCResponse, 1)
	go func() { resA <- bmA.runBuildForJob(regA, "cmd-a", 1, 30) }()
	first := <-entered
	if first != "cmd-a" {
		t.Fatalf("expected cmd-a first, got %s", first)
	}
	go func() { resB <- bmB.runBuildForJob(regB, "cmd-b", 1, 30) }()
	// Wait until bmB has queued cmd-b into bmB.waiting.
	for {
		bmB.mu.Lock()
		n := len(bmB.waiting)
		bmB.mu.Unlock()
		if n == 1 {
			break
		}
		runtime.Gosched()
	}
	if cur.Load() != 1 || maxSeen.Load() != 1 {
		t.Fatalf("expected only 1 concurrent build with places=1, cur=%d max=%d", cur.Load(), maxSeen.Load())
	}
	close(getRel("cmd-a"))
	if r := <-resA; !r.OK {
		t.Fatalf("cmd-a failed: %+v", r)
	}
	second := <-entered
	if second != "cmd-b" {
		t.Fatalf("expected cmd-b second, got %s", second)
	}
	close(getRel("cmd-b"))
	if r := <-resB; !r.OK {
		t.Fatalf("cmd-b failed: %+v", r)
	}
	if maxSeen.Load() != 1 {
		t.Fatalf("places=1 violated across two managers: max=%d", maxSeen.Load())
	}

	// Lowering places from 2 -> 1 while slot-0 (bmA) and slot-1 (bmB) are both busy
	// must keep bmA from starting a third build until BOTH release.
	maxSeen.Store(0)
	bmA.applyPollConfig(2, nil)
	bmB.applyPollConfig(2, nil)
	regC := makeReg("jC", "KUR-C")
	go func() { resA <- bmA.runBuildForJob(regA, "p2-a", 1, 30) }()
	<-entered
	go func() { resB <- bmB.runBuildForJob(regB, "p2-b", 1, 30) }()
	<-entered
	bmA.applyPollConfig(1, nil)
	bmB.applyPollConfig(1, nil)
	resC := make(chan buildproto.JobRPCResponse, 1)
	go func() { resC <- bmA.runBuildForJob(regC, "p2-c", 1, 30) }()
	for {
		bmA.mu.Lock()
		n := len(bmA.waiting)
		bmA.mu.Unlock()
		if n == 1 {
			break
		}
		runtime.Gosched()
	}
	// Release only p2-a (slot-0); p2-b still holds slot-1 so busy=1 >= limit=1.
	close(getRel("p2-a"))
	if r := <-resA; !r.OK {
		t.Fatalf("p2-a failed: %+v", r)
	}
	select {
	case cmd := <-entered:
		t.Fatalf("expected p2-c to wait while slot-1 is still busy after limit dropped to 1, got %s", cmd)
	case <-time.After(80 * time.Millisecond):
	}
	close(getRel("p2-b"))
	if r := <-resB; !r.OK {
		t.Fatalf("p2-b failed: %+v", r)
	}
	if cmd := <-entered; cmd != "p2-c" {
		t.Fatalf("expected p2-c after both released, got %s", cmd)
	}
	close(getRel("p2-c"))
	if r := <-resC; !r.OK {
		t.Fatalf("p2-c failed: %+v", r)
	}
}

func TestBrowserSlotsSharedAcrossTwoManagers(t *testing.T) {
	stateDir := t.TempDir()
	makeBM := func() *buildManager {
		return &buildManager{
			r:                 &Runner{stateDir: stateDir, log: slog.New(slog.DiscardHandler), opts: Options{Now: time.Now}},
			log:               slog.New(slog.DiscardHandler),
			maxBrowsers:       1,
			browserSlots:      newSlotPool(stateDir, "browser", buildproto.MaxBrowsersLimit),
			slotRetryInterval: 20 * time.Millisecond,
		}
	}
	bmA := makeBM()
	bmB := makeBM()
	if err := bmA.acquireBrowserSlot(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := bmB.acquireBrowserSlot(waitCtx); err == nil {
		t.Fatal("expected bmB browser slot acquisition to wait while bmA holds the only slot")
	}
	got := make(chan error, 1)
	go func() {
		got <- bmB.acquireBrowserSlot(t.Context())
	}()
	for {
		bmB.mu.Lock()
		n := len(bmB.browserWait)
		bmB.mu.Unlock()
		if n == 1 {
			break
		}
		runtime.Gosched()
	}
	bmA.releaseBrowserSlot()
	if err := <-got; err != nil {
		t.Fatalf("expected bmB to acquire browser slot after bmA released: %v", err)
	}
	bmB.releaseBrowserSlot()
}

// helperLocks keeps the locks of the helper process. In a local variable the garbage collector
// would close their files while the process waits, and with that release them.
var helperLocks []*repo.FileLock

func TestLockOwnerHelperProcess(t *testing.T) {
	if os.Getenv("KURA_TEST_LOCK_HELPER") != "1" {
		return
	}
	dir := os.Getenv("KURA_TEST_LOCK_DIR")
	inst := os.Getenv("KURA_TEST_LOCK_INST")
	jobID := os.Getenv("KURA_TEST_LOCK_JOB")
	stateDir := filepath.Join(dir, "state")
	tbl := ownerTableLockPath(stateDir)
	mustAcquire := func(path string, shared bool) {
		fl, ok, err := repo.AcquireOwnerLock(tbl, path, shared)
		if err != nil || !ok {
			fmt.Fprintf(os.Stderr, "lock failed %s: ok=%v err=%v\n", path, ok, err)
			os.Exit(2)
		}
		helperLocks = append(helperLocks, fl)
	}
	mustAcquire(procLockPath(stateDir, inst), false)
	mustAcquire(jobLockPath(stateDir, jobID), false)
	mustAcquire(copyLockPath(stateDir, "proj-c", "KUR-CRASH"), false)
	if _, err := writeCopyOwner(stateDir, "proj-c", "KUR-CRASH"); err != nil {
		fmt.Fprintf(os.Stderr, "writeCopyOwner: %v\n", err)
		os.Exit(2)
	}
	pool := newSlotPool(stateDir, "build", buildproto.MaxBuildPlaces)
	sl, _, ok := pool.tryAcquire(1)
	if !ok {
		fmt.Fprintln(os.Stderr, "slot lock failed")
		os.Exit(2)
	}
	helperLocks = append(helperLocks, sl)

	fmt.Fprintln(os.Stdout, "READY")
	// Wait until killed with SIGKILL, or until the test is gone. With select {} the runtime can take
	// the process for deadlocked and end it, because nothing else runs here.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestCrashRecoveryAfterSIGKILL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX SIGKILL")
	}
	fs := newFakeServer(t, "kura_runner_kill")
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	jobsDir := filepath.Join(dir, "jobs")
	syncDir := filepath.Join(dir, "sync")
	const inst = "crashproc123456"
	const jobID = "job-crash-1"
	for _, d := range []string{
		filepath.Join(jobsDir, jobID),
		filepath.Join(syncDir, "run-"+inst, "fetch-1"),
		stateDir,
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	end := &EndRequest{Attempt: 1, Outcome: OutcomeDone, Detail: "recovered after kill"}
	if err := saveJobState(stateDir, jobState{
		JobID:      jobID,
		Attempt:    1,
		IssueKey:   "KUR-CRASH",
		NextSeq:    2,
		PendingEnd: end,
	}); err != nil {
		t.Fatal(err)
	}
	spPath, _ := jobSpoolPath(stateDir, jobID)
	if err := os.WriteFile(spPath, []byte(`{"seq":1,"kind":"status","title":"before","body":"crash","at":1}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestLockOwnerHelperProcess$")
	cmd.Env = append(os.Environ(),
		"KURA_TEST_LOCK_HELPER=1",
		"KURA_TEST_LOCK_DIR="+dir,
		"KURA_TEST_LOCK_INST="+inst,
		"KURA_TEST_LOCK_JOB="+jobID,
	)
	// Stays open while the test runs, see TestLockOwnerHelperProcess.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	n, err := stdout.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "READY") {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper failed to report READY: n=%d out=%q err=%v", n, buf[:n], err)
	}

	r, err := New(Options{
		Dir:    dir,
		Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_kill", Name: "r"},
		Log:    slog.New(slog.DiscardHandler),
	})
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal(err)
	}

	// While helper is alive, nothing may be cleaned, recovered, or acquired.
	r.cleanTempDirs()
	r.recoverState(context.Background())
	if _, err := os.Stat(filepath.Join(jobsDir, jobID)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("job dir removed while owner alive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(syncDir, "run-"+inst)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("sync dir removed while owner alive: %v", err)
	}
	if _, _, ok := r.builds.getBuildSlots().tryAcquire(1); ok {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("build slot acquired while helper held it")
	}
	if busy := r.builds.busyCopies(); len(busy) != 1 || busy[0].WorkKey != "KUR-CRASH" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("expected KUR-CRASH live in busyCopies, got %+v", busy)
	}

	// Kill helper abruptly with SIGKILL; kernel must release every lock immediately.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_, _ = cmd.Process.Wait()

	r.cleanTempDirs()
	r.recoverState(context.Background())

	if _, err := os.Stat(filepath.Join(jobsDir, jobID)); !os.IsNotExist(err) {
		t.Fatalf("expected crashed job dir removed after SIGKILL")
	}
	if _, err := os.Stat(filepath.Join(syncDir, "run-"+inst)); !os.IsNotExist(err) {
		t.Fatalf("expected crashed sync dir removed after SIGKILL")
	}
	if _, err := os.Stat(filepath.Join(stateDir, jobID+".json")); !os.IsNotExist(err) {
		t.Fatalf("expected crashed job state flushed and removed after SIGKILL")
	}
	if _, err := os.Stat(spPath); !os.IsNotExist(err) {
		t.Fatalf("expected crashed job spool flushed and removed after SIGKILL")
	}
	if busy := r.builds.busyCopies(); len(busy) != 0 {
		t.Fatalf("expected stale copy-owner cleared after SIGKILL, got %+v", busy)
	}
	sl, _, ok := r.builds.getBuildSlots().tryAcquire(1)
	if !ok {
		t.Fatal("expected build slot free immediately after SIGKILL")
	}
	sl.Unlock()

	fs.mu.Lock()
	defer fs.mu.Unlock()
	if len(fs.steps) != 1 || len(fs.ends) != 1 || fs.ends[0].Detail != "recovered after kill" {
		t.Fatalf("expected recovered step and end delivered, got steps=%d ends=%+v", len(fs.steps), fs.ends)
	}
	raw, _ := json.Marshal(fs.steps[0])
	if !strings.Contains(string(raw), "before") {
		t.Fatalf("unexpected recovered step payload: %s", raw)
	}
}

func TestJobStartsDuringGCAndSessionCleanup(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_wait")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/gcwait")
	dir := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	gcStarted := make(chan struct{}, 2)
	prog := &fakeProgram{
		name:   program.Codex,
		status: program.Status{Version: "0.2.0", SignedIn: true},
		onStart: func(ctx context.Context, spec program.Spec) (*fakeSession, error) {
			s := newFakeSession("sess-wait")
			gcStarted <- struct{}{}
			go func() {
				s.res = program.Result{Outcome: program.Done}
				s.events <- program.Event{Kind: program.Turn, Title: "done"}
				close(s.events)
			}()
			return s, nil
		},
	}

	r, err := New(Options{
		Dir:      dir,
		Config:   Config{ServerURL: fs.srv.URL, Token: "kura_runner_wait", Name: "r"},
		Programs: map[string]program.Program{program.Codex: prog},
		Now:      func() time.Time { return now },
		Log:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	tbl := ownerTableLockPath(r.stateDir)

	// 1. Job arriving while git gc holds repo-use-<hash>.lock starts once gc finishes.
	repoLock, ok, err := repo.AcquireOwnerLock(tbl, repoUseLockPath(r.stateDir, "acme/gcwait"), false)
	if err != nil || !ok {
		t.Fatalf("acquire repo-use lock: ok=%v err=%v", ok, err)
	}
	repoJob := Job{
		ID:      "job-gc-wait",
		Attempt: 1,
		Key:     "kura_job_tok",
		MCPURL:  fs.srv.URL + "/mcp",
		Program: program.Codex,
		Prompt:  "do work",
		Issue:   JobIssue{ID: "iss-gc", Key: "KUR-GC", Title: "gc wait"},
		Project: JobProject{ID: "proj-gc", Key: "KUR", Rights: RightsLocal},
		Repo:    &JobRepo{Name: "acme/gcwait", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-gc"},
	}
	if !r.startJob(repoJob) {
		repo.ReleaseOwnerLock(tbl, repoLock)
		t.Fatal("startJob refused job arriving during gc")
	}
	select {
	case <-gcStarted:
		repo.ReleaseOwnerLock(tbl, repoLock)
		t.Fatal("job started before gc released repo-use lock")
	default:
	}
	repo.ReleaseOwnerLock(tbl, repoLock)
	select {
	case <-gcStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for job to start after gc released lock")
	}
	select {
	case end := <-fs.endCh:
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected job after gc to finish done, got %+v", end)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for job after gc to end")
	}

	// 2. Job arriving while cleanupSessions holds proj-<hash>.lock starts once cleanup finishes.
	projLock, ok, err := repo.AcquireOwnerLock(tbl, projLockPath(r.stateDir, "proj-sess"), false)
	if err != nil || !ok {
		t.Fatalf("acquire proj lock: ok=%v err=%v", ok, err)
	}
	sessJob := Job{
		ID:      "job-sess-wait",
		Attempt: 1,
		Key:     "kura_job_tok",
		MCPURL:  fs.srv.URL + "/mcp",
		Program: program.Codex,
		Prompt:  "talk",
		Project: JobProject{ID: "proj-sess", Key: "SES", Rights: RightsLocal},
	}
	if !r.startJob(sessJob) {
		repo.ReleaseOwnerLock(tbl, projLock)
		t.Fatal("startJob refused job arriving during session cleanup")
	}
	select {
	case <-gcStarted:
		repo.ReleaseOwnerLock(tbl, projLock)
		t.Fatal("job started before session cleanup released proj lock")
	default:
	}
	repo.ReleaseOwnerLock(tbl, projLock)
	select {
	case <-gcStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for job to start after session cleanup released lock")
	}
	select {
	case end := <-fs.endCh:
		if end.Outcome != OutcomeDone {
			t.Fatalf("expected job after session cleanup to finish done, got %+v", end)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for job after session cleanup to end")
	}
	r.jobsWG.Wait()
}

func TestHandleIncomingJobReturnsFalseWhenRefused(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_refuse")
	dir := t.TempDir()
	r, err := New(Options{
		Dir:      dir,
		Config:   Config{ServerURL: fs.srv.URL, Token: "kura_runner_refuse", Name: "r"},
		Programs: map[string]program.Program{program.Codex: &fakeProgram{name: program.Codex}},
		Log:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	tbl := ownerTableLockPath(r.stateDir)
	fl, ok, err := repo.AcquireOwnerLock(tbl, jobLockPath(r.stateDir, "job-owned-elsewhere"), false)
	if err != nil || !ok {
		t.Fatalf("acquire owner lock: ok=%v err=%v", ok, err)
	}
	defer repo.ReleaseOwnerLock(tbl, fl)

	job := Job{
		ID:      "job-owned-elsewhere",
		Attempt: 1,
		Key:     "kura_job_tok",
		MCPURL:  fs.srv.URL + "/mcp",
		Program: program.Codex,
		Prompt:  "do work",
		Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsLocal},
	}
	if r.handleIncomingJob(context.Background(), job) {
		t.Fatal("expected handleIncomingJob to return false when job is refused")
	}
	if r.applyPollResponse(context.Background(), PollResponse{Jobs: []Job{job}}) {
		t.Fatal("expected applyPollResponse to return false when only job is refused")
	}
}

func TestUpdateWorktreesStateHealsInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte("{broken json")
	if err := os.WriteFile(worktreesPath(stateDir), corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := New(Options{
		Dir:    dir,
		Config: Config{ServerURL: "https://kura.example", Token: "tok", Name: "r"},
		Log:    slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := worktreeRecord{
		IssueID: "iss-heal", IssueKey: "KUR-HEAL", WorktreeKey: "KUR-HEAL",
		RepoName: "acme/app", Branch: "kura/kur-heal", DefaultBranch: "main",
	}
	r.saveWorktreeRecord(rec)

	backupRaw, err := os.ReadFile(worktreesPath(stateDir) + ".corrupt")
	if err != nil || string(backupRaw) != string(corrupt) {
		t.Fatalf("expected corrupt worktrees.json moved aside, got %q err=%v", backupRaw, err)
	}
	wts, err := readWorktreesState(stateDir)
	if err != nil || wts["KUR-HEAL"].IssueID != "iss-heal" {
		t.Fatalf("expected healed worktrees.json with KUR-HEAL, got %+v err=%v", wts, err)
	}
}

func TestDiskSettingsMemoryFallbackWhenSaveOrLockFails(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{ServerURL: "https://kura.example", Token: "tok", Name: "r", BuildDiskLimitGB: 15}
	r, err := New(Options{
		Dir:    dir,
		Config: cfg,
		Log:    slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	r.codexShareDir = filepath.Join(dir, "codex-share")
	r.codexBinDir = filepath.Join(dir, "codex-bin")
	ctx := context.Background()

	// 1. Force disk_settings.json save failure with a directory in its place (fails even as root).
	dsPath := diskSettingsStatePath(r.stateDir)
	if err := os.Mkdir(dsPath, 0o700); err != nil {
		t.Fatal(err)
	}
	ds := &DiskSettings{
		BuildDiskLimitGB: intPtr(30),
		CleanNow:         true,
		CleanRequestID:   "clean-mem-1",
	}
	if !r.applyRemoteDiskSettings(ctx, ds) {
		t.Fatal("expected first applyRemoteDiskSettings to report changed even when save fails")
	}
	if got := r.effectiveCfg().BuildDiskLimitGB; got != 30 {
		t.Fatalf("expected effectiveCfg to keep in-memory BuildDiskLimitGB=30 after failed save, got %d", got)
	}
	if r.applyRemoteDiskSettings(ctx, ds) {
		t.Fatal("expected repeated CleanRequestID deduped in memory after failed save")
	}
	if !r.applyRemoteCheckRequest(ctx, true, "check-mem-1") {
		t.Fatal("expected first check request accepted when save fails")
	}
	if r.applyRemoteCheckRequest(ctx, true, "check-mem-1") {
		t.Fatal("expected repeated CheckRequestID deduped in memory after failed save")
	}

	// Remove the blocker: the next call flushes the dirty memory state to disk.
	if err := os.Remove(dsPath); err != nil {
		t.Fatal(err)
	}
	if r.applyRemoteDiskSettings(ctx, ds) {
		t.Fatal("expected already-applied settings and clean ID not to re-trigger on flush")
	}
	reloaded, err := New(Options{Dir: dir, Config: cfg, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.effectiveCfg().BuildDiskLimitGB; got != 30 {
		t.Fatalf("expected flushed BuildDiskLimitGB=30 after reload, got %d", got)
	}
	if reloaded.applyRemoteDiskSettings(ctx, ds) {
		t.Fatal("expected flushed CleanRequestID persisted across reload")
	}
	if reloaded.applyRemoteCheckRequest(ctx, true, "check-mem-1") {
		t.Fatal("expected flushed CheckRequestID persisted across reload")
	}

	// 2. Force file lock failure with a directory at the lock path (fails even as root).
	lockPath := stateFileLockPath(r.stateDir, "disk-settings")
	_ = os.Remove(lockPath)
	if err := os.MkdirAll(lockPath, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(lockPath)
	dsLock := &DiskSettings{
		BuildDiskLimitGB: intPtr(45),
		CleanNow:         true,
		CleanRequestID:   "clean-lock-1",
	}
	if !r.applyRemoteDiskSettings(ctx, dsLock) {
		t.Fatal("expected applyRemoteDiskSettings to apply in memory when lock fails")
	}
	if got := r.effectiveCfg().BuildDiskLimitGB; got != 45 {
		t.Fatalf("expected effectiveCfg to keep BuildDiskLimitGB=45 when lock fails, got %d", got)
	}
	if r.applyRemoteDiskSettings(ctx, dsLock) {
		t.Fatal("expected repeated CleanRequestID deduped in memory when lock fails")
	}
}

func TestStartJobFailureKeepsOrphanFlushLock(t *testing.T) {
	fsA := newFakeServer(t, "kura_runner_orphan")
	fsB := newFakeServer(t, "kura_runner_orphan")
	dir := t.TempDir()
	rA, err := New(Options{
		Dir:      dir,
		Config:   Config{ServerURL: fsA.srv.URL, Token: "kura_runner_orphan", Name: "rA"},
		Programs: map[string]program.Program{program.Codex: &fakeProgram{name: program.Codex}},
		Log:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	rB, err := New(Options{
		Dir:      dir,
		Config:   Config{ServerURL: fsB.srv.URL, Token: "kura_runner_orphan", Name: "rB"},
		Programs: map[string]program.Program{program.Codex: &fakeProgram{name: program.Codex}},
		Log:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	const jobID = "job-orphan-keep"
	if err := saveJobState(rA.stateDir, jobState{JobID: jobID, Attempt: 1, IssueKey: "KUR-ORP", NextSeq: 2}); err != nil {
		t.Fatal(err)
	}
	spPath, _ := jobSpoolPath(rA.stateDir, jobID)
	if err := os.WriteFile(spPath, []byte(`{"seq":1,"kind":"status","title":"orphan","body":"keep","at":1}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spool, _, err := newStepSpool(spPath, 1<<20, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rA.acquireOwnedJobLock(jobID, false); !ok {
		t.Fatal("failed to acquire orphan job lock on rA")
	}
	t.Cleanup(func() { rA.releaseAllOwnedJobs() })
	rA.mu.Lock()
	rA.orphanFlush[jobID] = &pendingEnd{jobID: jobID, attempt: 1, state: jobState{JobID: jobID, Attempt: 1}, spool: spool}
	rA.mu.Unlock()

	job := Job{
		ID:      jobID,
		Attempt: 2,
		Key:     "kura_job_tok",
		MCPURL:  fsA.srv.URL + "/mcp",
		Program: program.Codex,
		Prompt:  "resume",
		Issue:   JobIssue{ID: "iss-orp", Key: "KUR-ORP", Title: "orphan"},
		Project: JobProject{ID: "proj-orp", Key: "KUR", Rights: RightsLocal},
	}
	assertStillLocked := func(stage string) {
		t.Helper()
		rB.recoverState(context.Background())
		if _, err := os.Stat(filepath.Join(rA.stateDir, jobID+".json")); err != nil {
			t.Fatalf("%s: rB removed orphan state file: %v", stage, err)
		}
		if _, err := os.Stat(spPath); err != nil {
			t.Fatalf("%s: rB removed orphan spool file: %v", stage, err)
		}
		if fl, ok, err := repo.AcquireOwnerLock(ownerTableLockPath(rA.stateDir), jobLockPath(rA.stateDir, jobID), false); err != nil || ok {
			repo.ReleaseOwnerLock(ownerTableLockPath(rA.stateDir), fl)
			t.Fatalf("%s: orphan job lock was released (ok=%v err=%v)", stage, ok, err)
		}
	}

	// 1. reserveJob fails.
	rA.wtMu.Lock()
	rA.inUseIssues[jobIssueLockKey(job)] = "other-job"
	rA.wtMu.Unlock()
	if rA.startJob(job) {
		t.Fatal("expected startJob to fail when issue is in use")
	}
	assertStillLocked("reserveJob failure")
	rA.wtMu.Lock()
	delete(rA.inUseIssues, jobIssueLockKey(job))
	rA.wtMu.Unlock()

	// 2. newRunningJob fails (invalid attempt <= 0).
	badAttempt := job
	badAttempt.Attempt = 0
	if rA.startJob(badAttempt) {
		t.Fatal("expected startJob to fail when newRunningJob rejects attempt 0")
	}
	assertStillLocked("newRunningJob failure")

	// 3. shuttingDown fails after newRunningJob succeeds.
	rA.mu.Lock()
	rA.shuttingDown = true
	rA.mu.Unlock()
	if rA.startJob(job) {
		t.Fatal("expected startJob to fail while shutting down")
	}
	assertStillLocked("shuttingDown failure")
	rA.mu.Lock()
	rA.shuttingDown = false
	rA.mu.Unlock()

	fsB.mu.Lock()
	bSteps, bEnds := len(fsB.steps), len(fsB.ends)
	fsB.mu.Unlock()
	if bSteps != 0 || bEnds != 0 {
		t.Fatalf("rB must not flush orphan owned by rA: steps=%d ends=%d", bSteps, bEnds)
	}
}

// The build of a job ends a moment after the job. The next job of the issue must not lose its
// build tool because of that.
func TestNextJobWaitsForBuildCopy(t *testing.T) {
	dirs := []string{filepath.Dir(shortRunnerSock(t)), filepath.Dir(shortRunnerSock(t))}
	synctest.Test(t, func(t *testing.T) {
		m := &buildManager{
			r:       &Runner{log: slog.New(slog.DiscardHandler), stateDir: t.TempDir(), opts: Options{Now: time.Now}},
			ready:   true,
			running: map[string]*buildQueueItem{},
			jobs:    map[string]*buildJobReg{},
		}
		register := func(id, dir string) (*buildJobReg, error) {
			return m.registerJob(t.Context(), Job{ID: id, Project: JobProject{ID: "proj-1", Build: true}, Repo: &JobRepo{Name: "org/app"}}, "KUR-10", dir, nil)
		}
		first, err := register("first", dirs[0])
		if err != nil {
			t.Fatal(err)
		}
		m.retainJobReg(first) // as a running build does
		m.unregisterJob(first)

		type result struct {
			reg *buildJobReg
			err error
		}
		got := make(chan result, 1)
		go func() {
			reg, err := register("second", dirs[1])
			got <- result{reg, err}
		}()
		time.Sleep(time.Second)
		select {
		case res := <-got:
			t.Fatalf("the copy is in use, and the next job got (%v, %v)", res.reg, res.err)
		default:
		}
		m.releaseJobReg(first)
		res := <-got
		if res.err != nil {
			t.Fatal(res.err)
		}
		m.unregisterJob(res.reg)
	})
}

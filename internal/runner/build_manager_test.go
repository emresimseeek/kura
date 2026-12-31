package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func newTestBuildManager(t *testing.T, places int) *buildManager {
	t.Helper()
	now := time.UnixMilli(1_000_000)
	r := &Runner{
		log:      slog.New(slog.DiscardHandler),
		stateDir: t.TempDir(),
		opts:     Options{Now: func() time.Time { return now }},
	}
	return &buildManager{
		r:             r,
		log:           r.log,
		places:        places,
		projectOrd:    map[string][]string{},
		running:       map[string]*buildQueueItem{},
		jobs:          map[string]*buildJobReg{},
		copyState:     map[string]buildCopyState{},
		knownProjects: map[string]string{},
		reportWake:    make(chan struct{}, 1),
	}
}

func TestBuildManagerQueueOrdering(t *testing.T) {
	bm := newTestBuildManager(t, 1)
	bm.projectOrd = map[string][]string{"KURA": {"i-2", "i-1"}}
	regA := &buildJobReg{workKey: "KURA-1", job: Job{ID: "j1", Issue: JobIssue{ID: "i-1", Key: "KURA-1"}, Project: JobProject{Key: "KURA"}}}
	regB := &buildJobReg{workKey: "KURA-2", job: Job{ID: "j2", Issue: JobIssue{ID: "i-2", Key: "KURA-2"}, Project: JobProject{Key: "KURA"}}}
	regC := &buildJobReg{workKey: "OTHER-1", job: Job{ID: "j3", Issue: JobIssue{ID: "i-3", Key: "OTHER-1"}, Project: JobProject{Key: "OTHER"}}}

	bm.waiting = []*buildQueueItem{
		{id: "b1", reg: regA, queuedAt: 100, ready: make(chan struct{}), done: make(chan struct{})},
		{id: "b2", reg: regB, queuedAt: 200, ready: make(chan struct{}), done: make(chan struct{})},
		{id: "b3", reg: regC, queuedAt: 50, ready: make(chan struct{}), done: make(chan struct{})},
	}
	bm.sortWaitingLocked()
	// Within KURA, i-2 precedes i-1; across projects, age keeps OTHER (50) first.
	if bm.waiting[0].id != "b3" || bm.waiting[1].id != "b2" || bm.waiting[2].id != "b1" {
		t.Fatalf("unexpected order: %s, %s, %s", bm.waiting[0].id, bm.waiting[1].id, bm.waiting[2].id)
	}
	// Clear order -> pure age order.
	bm.projectOrd = map[string][]string{}
	bm.sortWaitingLocked()
	if bm.waiting[0].id != "b3" || bm.waiting[1].id != "b1" || bm.waiting[2].id != "b2" {
		t.Fatalf("unexpected age order: %s, %s, %s", bm.waiting[0].id, bm.waiting[1].id, bm.waiting[2].id)
	}
}

func TestBuildManagerSerializesSameWorkKey(t *testing.T) {
	bm := newTestBuildManager(t, 2)
	reg1 := &buildJobReg{workKey: "KURA-1", job: Job{ID: "j1", Issue: JobIssue{ID: "i-1", Key: "KURA-1"}, Project: JobProject{Key: "KURA"}}}
	reg2 := &buildJobReg{workKey: "KURA-2", job: Job{ID: "j2", Issue: JobIssue{ID: "i-2", Key: "KURA-2"}, Project: JobProject{Key: "KURA"}}}
	it1 := &buildQueueItem{id: "b1", reg: reg1, queuedAt: 10, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}
	it2 := &buildQueueItem{id: "b2", reg: reg1, queuedAt: 20, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}
	it3 := &buildQueueItem{id: "b3", reg: reg2, queuedAt: 30, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}

	bm.mu.Lock()
	bm.waiting = []*buildQueueItem{it1, it2, it3}
	bm.dispatchLocked()
	if len(bm.running) != 2 || bm.running["b1"] == nil || bm.running["b3"] == nil {
		bm.mu.Unlock()
		t.Fatalf("expected b1 and b3 running, got running=%v waiting=%v", bm.running, bm.waiting)
	}
	if len(bm.waiting) != 1 || bm.waiting[0].id != "b2" {
		bm.mu.Unlock()
		t.Fatalf("expected b2 waiting behind b1, got %v", bm.waiting)
	}
	delete(bm.running, "b1")
	it1.slotLock.Unlock()
	it1.slotLock = nil
	bm.dispatchLocked()
	if bm.running["b2"] == nil || len(bm.waiting) != 0 {
		bm.mu.Unlock()
		t.Fatalf("expected b2 dispatched after b1 finished, running=%v waiting=%v", bm.running, bm.waiting)
	}
	it2.slotLock.Unlock()
	it2.slotLock = nil
	it3.slotLock.Unlock()
	it3.slotLock = nil
	bm.mu.Unlock()
}

func TestBuildManagerWaitCancelBothOrdersNoLeak(t *testing.T) {
	reg := &buildJobReg{workKey: "KURA-1", job: Job{ID: "j1", Issue: JobIssue{ID: "i-1", Key: "KURA-1"}, Project: JobProject{Key: "KURA"}}}

	// Order 1: canceled while still in m.waiting.
	bm := newTestBuildManager(t, 1)
	it1 := &buildQueueItem{id: "b1", reg: reg, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}
	bm.waiting = []*buildQueueItem{it1}
	closed := make(chan struct{})
	close(closed)
	if ok := bm.waitForPlace(it1, closed); ok {
		t.Fatal("expected waitForPlace false when canceled while waiting")
	}
	if len(bm.waiting) != 0 || len(bm.running) != 0 {
		t.Fatalf("expected empty queue, waiting=%d running=%d", len(bm.waiting), len(bm.running))
	}

	// Order 2: dispatched into m.running right as ctx.Done is selected.
	bm2 := newTestBuildManager(t, 1)
	it2 := &buildQueueItem{id: "b2", reg: reg, queuedAt: 1, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}
	it3 := &buildQueueItem{id: "b3", reg: reg, queuedAt: 2, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}
	bm2.mu.Lock()
	bm2.waiting = []*buildQueueItem{it2, it3}
	bm2.dispatchLocked()
	bm2.mu.Unlock()
	if bm2.running["b2"] == nil {
		t.Fatal("expected b2 in running")
	}
	bm2.mu.Lock()
	bm2.releaseCanceledItemLocked(it2, "canceled racing with ready")
	bm2.mu.Unlock()
	it2.closeDone()
	if bm2.running["b2"] != nil {
		t.Fatal("leaked b2 in m.running")
	}
	if bm2.running["b3"] == nil {
		t.Fatal("expected b3 dispatched into released place")
	}
	it3.slotLock.Unlock()
	it3.slotLock = nil
}

func TestBuildManagerReportChunksRetryAndRuneCut(t *testing.T) {
	bm := newTestBuildManager(t, 1)
	reg := &buildJobReg{workKey: "KURA-1", job: Job{ID: "j1", Issue: JobIssue{ID: "i-1", Key: "KURA-1"}, Project: JobProject{Key: "KURA"}}}
	utf8Cmd := strings.Repeat("é", 600)
	rep := bm.snapshotReportLocked(&buildQueueItem{id: "b-utf8", reg: reg, command: utf8Cmd, state: "waiting"}, 0)
	if !utf8.ValidString(rep.Command) || len([]rune(rep.Command)) != 500 {
		t.Fatalf("expected valid 500-rune command, got len=%d valid=%v", len([]rune(rep.Command)), utf8.ValidString(rep.Command))
	}

	var batch []BuildReport
	for i := range 150 {
		batch = append(batch, BuildReport{ID: fmt.Sprintf("b-%d", i), JobID: "j1", IssueID: "i-1", Command: "ok", State: "done"})
	}
	bm.reportBuf = batch
	var sentSizes []int
	calls := 0
	bm.flushReportsWith(context.Background(), func(_ context.Context, chunk []BuildReport) error {
		calls++
		sentSizes = append(sentSizes, len(chunk))
		if calls == 2 {
			return errors.New("temporary outage")
		}
		return nil
	})
	if len(sentSizes) != 2 || sentSizes[0] != 100 || sentSizes[1] != 50 {
		t.Fatalf("unexpected chunk sizes: %v", sentSizes)
	}
	if len(bm.reportBuf) != 50 || bm.reportBuf[0].ID != "b-100" {
		t.Fatalf("expected 50 failed reports kept starting at b-100, got len=%d", len(bm.reportBuf))
	}
	bm.flushReportsWith(context.Background(), func(_ context.Context, chunk []BuildReport) error {
		if len(chunk) != 50 || chunk[0].ID != "b-100" {
			t.Fatalf("unexpected retry chunk: len=%d first=%s", len(chunk), chunk[0].ID)
		}
		return nil
	})
	if len(bm.reportBuf) != 0 {
		t.Fatalf("expected empty reportBuf after retry, got %d", len(bm.reportBuf))
	}
}

func TestBuildManagerReadOutputFrameCap(t *testing.T) {
	bm := newTestBuildManager(t, 1)
	dir := t.TempDir()
	logPath := filepath.Join(dir, "b1.log")
	var b strings.Builder
	for i := range 300 {
		fmt.Fprintf(&b, "line-%03d %s\n", i+1, strings.Repeat("\x1b", 200))
	}
	if err := os.WriteFile(logPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := &buildJobReg{
		job:    Job{ID: "j1"},
		builds: map[string]string{"b1": logPath},
		items:  map[string]*buildQueueItem{"b1": {id: "b1", state: "done"}},
	}
	resp := bm.readOutput(reg, "b1", 1, 300)
	if !resp.OK || !resp.Truncated || resp.NextFrom <= 1 || resp.Message == "" {
		t.Fatalf("expected truncated output with next_from and message, got ok=%v trunc=%v next=%d msg=%q", resp.OK, resp.Truncated, resp.NextFrom, resp.Message)
	}
	raw, err := json.Marshal(resp)
	if err != nil || len(raw) > buildproto.MaxFrameBytes {
		t.Fatalf("output frame exceeds cap: len=%d err=%v", len(raw), err)
	}
}

func shortRunnerSock(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "kr-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return filepath.Join(d, "w.sock")
}

func TestBuildManagerReconcileCopies(t *testing.T) {
	base := t.TempDir()
	rm, err := repo.NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rm.WorkDir, "KUR-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var removed []buildproto.BuildCopyRef
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var req buildproto.WorkerMsg
			if err := buildproto.ReadFrame(c, &req); err != nil {
				c.Close()
				continue
			}
			switch req.Type {
			case buildproto.MsgList:
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgList, Copies: []buildproto.BuildCopyRef{
					{ProjectID: "proj-1", WorkKey: "KUR-1"},
					{ProjectID: "proj-2", WorkKey: "KUR-1"},
					{ProjectID: "proj-1", WorkKey: "KUR-OLD"},
				}})
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
			case buildproto.MsgRemove:
				removed = append(removed, buildproto.BuildCopyRef{ProjectID: req.ProjectID, WorkKey: req.WorkKey})
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
			}
			c.Close()
		}
	}()

	bm := newTestBuildManager(t, 1)
	bm.r.repo = rm
	bm.client = &BuildWorkerClient{Socket: sock}
	bm.setCopyState("KUR-OLD", buildCopyState{ProjectID: "proj-1", Entries: map[string]repo.TreeEntry{"a.go": {Mode: "100644", OID: "1234"}}})
	bm.setCopyState("KUR-1", buildCopyState{ProjectID: "proj-1", Entries: map[string]repo.TreeEntry{"b.go": {Mode: "100644", OID: "5678"}}})

	bm.reconcileCopies(context.Background())
	if len(removed) != 2 || removed[0].ProjectID != "proj-2" || removed[0].WorkKey != "KUR-1" || removed[1].ProjectID != "proj-1" || removed[1].WorkKey != "KUR-OLD" {
		t.Fatalf("expected proj-2/KUR-1 and proj-1/KUR-OLD removed, got %+v", removed)
	}
	if _, gone := bm.copyState["KUR-OLD"]; gone {
		t.Fatal("expected KUR-OLD pruned from copyState")
	}
	if _, kept := bm.copyState["KUR-1"]; !kept {
		t.Fatal("expected KUR-1 kept in copyState")
	}
}

func TestBuildManagerSyncConflictAndCopyState(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	rm, err := repo.NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
	if err != nil {
		t.Fatal(err)
	}
	repoName := "org/app"
	repoPath := filepath.Join(rm.ReposDir, "org", "app.git")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v: %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(rm.WorkDir, "KUR-2"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct{ name, body string }{
		{"keep.txt", "v1"},
		{"del.txt", "d1"},
		{"unchanged.txt", "u1"},
	} {
		if err := rm.WriteBuildFile("KUR-2", buildproto.FileEntry{Path: f.name, Mode: "100644"}, []byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	_, pre, err := rm.SnapshotWorktree(ctx, repoName, "KUR-2")
	if err != nil {
		t.Fatal(err)
	}

	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	failNext := false
	var gotProjectID string
	var gotFullSync bool
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var req buildproto.WorkerMsg
			if err := buildproto.ReadFrame(c, &req); err != nil {
				c.Close()
				continue
			}
			gotProjectID = req.ProjectID
			gotFullSync = req.FullSync
			for {
				var m buildproto.WorkerMsg
				if err := buildproto.ReadFrame(c, &m); err != nil {
					break
				}
				if m.Type == buildproto.MsgRunStart {
					break
				}
			}
			if failNext {
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, Error: "boom"})
				c.Close()
				continue
			}
			// Simulate the agent changing keep.txt and del.txt while the build runs.
			_ = rm.WriteBuildFile("KUR-2", buildproto.FileEntry{Path: "keep.txt", Mode: "100644"}, []byte("agent-edit"))
			_ = rm.WriteBuildFile("KUR-2", buildproto.FileEntry{Path: "del.txt", Mode: "100644"}, []byte("agent-del-edit"))

			// Worker tries to overwrite keep.txt, delete del.txt, and return gen.txt.
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgSyncStart, ID: req.ID})
			for _, f := range []struct{ name, body string }{
				{"keep.txt", "worker-edit"},
				{"gen.txt", "generated"},
			} {
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{
					Type: buildproto.MsgFileStart, ID: req.ID,
					File: &buildproto.FileEntry{Path: f.name, Mode: "100644", Size: int64(len(f.body))},
				})
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgFileData, ID: req.ID, Data: []byte(f.body)})
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgFileEnd, ID: req.ID})
			}
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgSyncDelete, ID: req.ID, Deleted: []string{"del.txt"}})
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, ID: req.ID, ExitCode: 0})
			c.Close()
		}
	}()

	bm := newTestBuildManager(t, 1)
	bm.r.repo = rm
	bm.client = &BuildWorkerClient{Socket: sock}
	waitSeen := make(chan struct{})
	var seenOnce bool
	bm.onWaitChange = func(id, reason string) {
		if id == "b-wait" && reason == buildproto.WaitCleaningDisk && !seenOnce {
			seenOnce = true
			close(waitSeen)
		}
	}
	regCtx, regCancel := context.WithCancel(ctx)
	defer regCancel()
	reg := &buildJobReg{
		workKey: "KUR-2",
		job: Job{
			ID:      "j2",
			Issue:   JobIssue{ID: "i-2", Key: "KUR-2"},
			Project: JobProject{ID: "proj-kur", Key: "KUR"},
			Repo:    &JobRepo{Name: repoName},
		},
		ctx:    regCtx,
		cancel: regCancel,
	}
	it := &buildQueueItem{
		id: "b-sync", reg: reg, command: "ok", timeoutSec: 30, state: "running",
		ready: make(chan struct{}), done: make(chan struct{}),
		outputPath: filepath.Join(base, "b-sync.log"),
	}
	resp := bm.execOnWorker(it)
	if !resp.OK || gotProjectID != "proj-kur" || !gotFullSync || len(resp.KeptFiles) != 2 || resp.KeptFiles[0] != "del.txt" || resp.KeptFiles[1] != "keep.txt" {
		t.Fatalf("expected proj-kur full sync keeping del.txt and keep.txt, got ok=%v pid=%q full=%v kept=%v err=%q", resp.OK, gotProjectID, gotFullSync, resp.KeptFiles, resp.Error)
	}
	wtPath, _ := rm.WorktreePath("KUR-2")
	gotKeep, _ := os.ReadFile(filepath.Join(wtPath, "keep.txt"))
	gotDel, _ := os.ReadFile(filepath.Join(wtPath, "del.txt"))
	gotGen, _ := os.ReadFile(filepath.Join(wtPath, "gen.txt"))
	if string(gotKeep) != "agent-edit" || string(gotDel) != "agent-del-edit" || string(gotGen) != "generated" {
		t.Fatalf("unexpected worktree files: keep=%q del=%q gen=%q", gotKeep, gotDel, gotGen)
	}
	st, ok := bm.copyState["KUR-2"]
	if !ok {
		t.Fatal("expected copyState recorded after successful build")
	}
	if _, exists := st.Entries["keep.txt"]; exists {
		t.Fatalf("conflicted keep.txt must be dropped from copyState: %+v", st.Entries)
	}
	if _, exists := st.Entries["del.txt"]; exists {
		t.Fatalf("conflicted del.txt must be dropped from copyState: %+v", st.Entries)
	}
	if st.Entries["unchanged.txt"].OID != pre["unchanged.txt"].OID || st.Entries["gen.txt"].OID == "" {
		t.Fatalf("unexpected copyState entries: %+v", st.Entries)
	}

	// On worker error, copyState is dropped so the next build performs a full sync.
	failNext = true
	it2 := &buildQueueItem{
		id: "b-err", reg: reg, command: "fail", timeoutSec: 30, state: "running",
		ready: make(chan struct{}), done: make(chan struct{}),
		outputPath: filepath.Join(base, "b-err.log"),
	}
	resp2 := bm.execOnWorker(it2)
	if resp2.OK {
		t.Fatal("expected worker error response")
	}
	if _, exists := bm.copyState["KUR-2"]; exists {
		t.Fatal("expected copyState dropped after worker error")
	}

	// Changing ProjectID for the same workKey forces a full sync.
	failNext = false
	bm.setCopyState("KUR-2", buildCopyState{ProjectID: "proj-other", Entries: pre, RepoName: repoName})
	it3 := &buildQueueItem{
		id: "b-pid", reg: reg, command: "ok", timeoutSec: 30, state: "running",
		ready: make(chan struct{}), done: make(chan struct{}),
		outputPath: filepath.Join(base, "b-pid.log"),
	}
	if resp3 := bm.execOnWorker(it3); !resp3.OK || !gotFullSync || gotProjectID != "proj-kur" {
		t.Fatalf("expected full sync when project ID changes, got ok=%v full=%v pid=%q err=%q", resp3.OK, gotFullSync, gotProjectID, resp3.Error)
	}
}

func TestBuildManagerRegisterJobRequiresValidProjectID(t *testing.T) {
	bm := newTestBuildManager(t, 1)
	bm.ready = true
	if _, err := bm.registerJob(t.Context(), Job{
		ID:      "j-bad",
		Issue:   JobIssue{ID: "i-1", Key: "KUR-1"},
		Project: JobProject{ID: "../x", Key: "KUR", Build: true},
		Repo:    &JobRepo{Name: "org/app"},
	}, "KUR-1", t.TempDir(), nil); err == nil {
		t.Fatal("expected registerJob error for invalid project id")
	}
}

func TestBuildManagerWaitReasonInWaitQueueAndOutput(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	rm, err := repo.NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
	if err != nil {
		t.Fatal(err)
	}
	repoName := "org/app"
	repoPath := filepath.Join(rm.ReposDir, "org", "app.git")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v: %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(rm.WorkDir, "KUR-W1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := rm.WriteBuildFile("KUR-W1", buildproto.FileEntry{Path: "a.txt", Mode: "100644"}, []byte("ok")); err != nil {
		t.Fatal(err)
	}

	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sentWait := make(chan struct{})
	release := make(chan struct{})
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var req buildproto.WorkerMsg
		if err := buildproto.ReadFrame(c, &req); err != nil {
			return
		}
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(c, &m); err != nil {
				return
			}
			if m.Type == buildproto.MsgRunStart {
				break
			}
		}
		_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgStatus, ID: req.ID, WaitReason: buildproto.WaitCleaningDisk})
		close(sentWait)
		<-release
		_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgStatus, ID: req.ID, WaitReason: ""})
		_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgOutput, ID: req.ID, Data: []byte("done-line\n")})
		_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, ID: req.ID, ExitCode: 0})
	}()

	bm := newTestBuildManager(t, 1)
	bm.r.repo = rm
	bm.client = &BuildWorkerClient{Socket: sock}
	waitSeen := make(chan struct{})
	var seenOnce bool
	bm.onWaitChange = func(id, reason string) {
		if id == "b-wait" && reason == buildproto.WaitCleaningDisk && !seenOnce {
			seenOnce = true
			close(waitSeen)
		}
	}
	regCtx, regCancel := context.WithCancel(ctx)
	defer regCancel()
	outPath := filepath.Join(base, "b-wait.log")
	reg := &buildJobReg{
		workKey: "KUR-W1",
		job: Job{
			ID:      "j-w",
			Issue:   JobIssue{ID: "i-w", Key: "KUR-W1"},
			Project: JobProject{ID: "proj-w", Key: "KUR"},
			Repo:    &JobRepo{Name: repoName},
		},
		ctx:    regCtx,
		cancel: regCancel,
		builds: map[string]string{"b-wait": outPath},
		items:  map[string]*buildQueueItem{},
	}
	it := &buildQueueItem{
		id: "b-wait", reg: reg, command: "go test ./...", timeoutSec: 30, state: "running",
		ready: make(chan struct{}), done: make(chan struct{}), outputPath: outPath,
	}
	reg.items["b-wait"] = it
	bm.running["b-wait"] = it

	// Before the log file exists, build_output reports wait_reason once received.
	execDone := make(chan buildproto.JobRPCResponse, 1)
	go func() {
		resp := bm.execOnWorker(it)
		bm.mu.Lock()
		it.result = resp
		bm.mu.Unlock()
		it.closeDone()
		execDone <- resp
	}()
	<-sentWait
	<-waitSeen

	q := bm.queueSnapshot()
	if len(q.Queue) != 1 || q.Queue[0].WaitReason != buildproto.WaitCleaningDisk || !strings.Contains(q.Queue[0].Message, "cleaned its disk") {
		t.Fatalf("expected build_queue to report cleaning_disk, got %+v", q.Queue)
	}
	outResp := bm.readOutput(reg, "b-wait", 1, 50)
	if !outResp.OK || outResp.WaitReason != buildproto.WaitCleaningDisk || !strings.Contains(outResp.Message, "cleaned its disk") {
		t.Fatalf("expected build_output to report cleaning_disk, got %+v", outResp)
	}
	waitResp := bm.waitForResult(reg, it, 1)
	if !waitResp.OK || !waitResp.StillRunning || waitResp.WaitReason != buildproto.WaitCleaningDisk || !strings.Contains(waitResp.Message, "cleaned its disk") {
		t.Fatalf("expected build_wait to report cleaning_disk, got %+v", waitResp)
	}

	close(release)
	final := <-execDone
	if !final.OK || final.State != "done" || final.WaitReason != "" {
		t.Fatalf("expected build to finish cleanly, got %+v", final)
	}
	if qAfter := bm.queueSnapshot(); len(qAfter.Queue) != 0 {
		t.Fatalf("expected empty queue after build done, got %+v", qAfter.Queue)
	}

	// Missing output file while still waiting also reports the wait reason.
	itMiss := &buildQueueItem{id: "b-miss", reg: reg, state: "running", waitReason: buildproto.WaitCleaningDisk}
	reg.builds["b-miss"] = filepath.Join(base, "missing.log")
	reg.items["b-miss"] = itMiss
	missResp := bm.readOutput(reg, "b-miss", 1, 50)
	if !missResp.OK || missResp.WaitReason != buildproto.WaitCleaningDisk || !strings.Contains(missResp.Message, "cleaned its disk") {
		t.Fatalf("expected missing-file build_output to report cleaning_disk, got %+v", missResp)
	}
}

func TestEarlyReplySkipsStatusFrame(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	go func() {
		defer sConn.Close()
		_ = buildproto.WriteFrame(sConn, buildproto.WorkerMsg{Type: buildproto.MsgStatus, ID: "r1", WaitReason: buildproto.WaitCleaningDisk})
		_ = buildproto.WriteFrame(sConn, buildproto.WorkerMsg{Type: buildproto.MsgError, ID: "r1", Error: "not enough disk space"})
	}()
	var res workerRunResult
	err := errors.New("broken pipe")
	if earlyReply(cConn, &res, &err) {
		t.Fatal("expected earlyReply false for MsgError")
	}
	if err.Error() != "not enough disk space" {
		t.Fatalf("expected worker error preserved after MsgStatus, got %v", err)
	}
}

func TestBuildManagerWaitReasonDuringLargeSync(t *testing.T) {
	ctx := context.Background()
	large := bytes.Repeat([]byte("sync-payload-line-0123456789ab\n"), 400_000) // ~12.4 MB

	setup := func(t *testing.T) (*buildManager, *buildJobReg, *buildQueueItem, string) {
		t.Helper()
		base := t.TempDir()
		rm, err := repo.NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
		if err != nil {
			t.Fatal(err)
		}
		repoName := "org/app"
		repoPath := filepath.Join(rm.ReposDir, "org", "app.git")
		if err := os.MkdirAll(repoPath, 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
			t.Fatalf("git init --bare: %v: %s", err, out)
		}
		if err := os.MkdirAll(filepath.Join(rm.WorkDir, "KUR-BIG"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := rm.WriteBuildFile("KUR-BIG", buildproto.FileEntry{Path: "big.bin", Mode: "100644"}, large); err != nil {
			t.Fatal(err)
		}
		sock := shortRunnerSock(t)
		bm := newTestBuildManager(t, 1)
		bm.r.repo = rm
		bm.client = &BuildWorkerClient{Socket: sock}
		regCtx, regCancel := context.WithCancel(ctx)
		t.Cleanup(regCancel)
		outPath := filepath.Join(base, "b-big.log")
		reg := &buildJobReg{
			workKey: "KUR-BIG",
			job: Job{
				ID:      "j-big",
				Issue:   JobIssue{ID: "i-big", Key: "KUR-BIG"},
				Project: JobProject{ID: "proj-big", Key: "KUR"},
				Repo:    &JobRepo{Name: repoName},
			},
			ctx:    regCtx,
			cancel: regCancel,
			builds: map[string]string{"b-big": outPath},
			items:  map[string]*buildQueueItem{},
		}
		it := &buildQueueItem{
			id: "b-big", reg: reg, command: "go test ./...", timeoutSec: 30, state: "running",
			ready: make(chan struct{}), done: make(chan struct{}), outputPath: outPath,
		}
		reg.items["b-big"] = it
		bm.running["b-big"] = it
		return bm, reg, it, sock
	}

	t.Run("waits_then_finishes", func(t *testing.T) {
		bm, reg, it, sock := setup(t)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		sentWait := make(chan struct{})
		release := make(chan struct{})
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			var req buildproto.WorkerMsg
			if err := buildproto.ReadFrame(c, &req); err != nil {
				return
			}
			// Send MsgStatus right after MsgRun and read nothing more until released.
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgStatus, ID: req.ID, WaitReason: buildproto.WaitCleaningDisk})
			close(sentWait)
			<-release
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgStatus, ID: req.ID, WaitReason: ""})
			for {
				var m buildproto.WorkerMsg
				if err := buildproto.ReadFrame(c, &m); err != nil {
					return
				}
				if m.Type == buildproto.MsgRunStart {
					break
				}
			}
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgOutput, ID: req.ID, Data: []byte("done-line\n")})
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, ID: req.ID, ExitCode: 0})
		}()

		waitSeen := make(chan struct{})
		var seenOnce bool
		bm.onWaitChange = func(id, reason string) {
			if id == "b-big" && reason == buildproto.WaitCleaningDisk && !seenOnce {
				seenOnce = true
				close(waitSeen)
			}
		}
		execDone := make(chan buildproto.JobRPCResponse, 1)
		go func() {
			resp := bm.execOnWorker(it)
			bm.mu.Lock()
			it.result = resp
			bm.mu.Unlock()
			it.closeDone()
			execDone <- resp
		}()
		<-sentWait
		<-waitSeen

		q := bm.queueSnapshot()
		if len(q.Queue) != 1 || q.Queue[0].WaitReason != buildproto.WaitCleaningDisk || !strings.Contains(q.Queue[0].Message, "cleaned its disk") {
			t.Fatalf("expected build_queue to report cleaning_disk during large sync, got %+v", q.Queue)
		}
		outResp := bm.readOutput(reg, "b-big", 1, 50)
		if !outResp.OK || outResp.WaitReason != buildproto.WaitCleaningDisk || !strings.Contains(outResp.Message, "cleaned its disk") {
			t.Fatalf("expected build_output to report cleaning_disk during large sync, got %+v", outResp)
		}
		waitResp := bm.waitForResult(reg, it, 1)
		if !waitResp.OK || !waitResp.StillRunning || waitResp.WaitReason != buildproto.WaitCleaningDisk || !strings.Contains(waitResp.Message, "cleaned its disk") {
			t.Fatalf("expected build_wait to report cleaning_disk during large sync, got %+v", waitResp)
		}

		close(release)
		final := <-execDone
		if !final.OK || final.State != "done" || final.WaitReason != "" {
			t.Fatalf("expected build to finish cleanly after large sync, got %+v", final)
		}
		if qAfter := bm.queueSnapshot(); len(qAfter.Queue) != 0 {
			t.Fatalf("expected empty queue after build done, got %+v", qAfter.Queue)
		}
	})

	t.Run("early_error_unblocks_sync", func(t *testing.T) {
		bm, _, it, sock := setup(t)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		waitSeen := make(chan struct{})
		var seenOnce bool
		bm.onWaitChange = func(id, reason string) {
			if id == "b-big" && reason == buildproto.WaitCleaningDisk && !seenOnce {
				seenOnce = true
				close(waitSeen)
			}
		}
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			var req buildproto.WorkerMsg
			if err := buildproto.ReadFrame(c, &req); err != nil {
				return
			}
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgStatus, ID: req.ID, WaitReason: buildproto.WaitCleaningDisk})
			<-waitSeen
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, Error: "not enough disk space"})
		}()

		resp := bm.execOnWorker(it)
		if resp.OK || !strings.Contains(resp.Error, "not enough disk space") {
			t.Fatalf("expected worker error preserved during blocked large sync, got %+v", resp)
		}
	})
}

func TestBuildManagerReviewPriorityQueueAndSkipSyncBack(t *testing.T) {
	bm := newTestBuildManager(t, 1)
	bm.ready = true
	repoJob := &JobRepo{Name: "acme/app"}
	if !bm.buildsEnabled(Job{ID: "jr", Reason: "review", Repo: repoJob, Project: JobProject{Build: true, ReadOnly: true}}) {
		t.Fatal("expected buildsEnabled true for review job when worker is ready")
	}
	if bm.buildsEnabled(Job{ID: "jm", Reason: "merge", Repo: repoJob, Project: JobProject{Build: true, ReadOnly: true}}) {
		t.Fatal("expected buildsEnabled false for merge job")
	}
	if bm.buildsEnabled(Job{ID: "jd", Reason: "assigned", Repo: repoJob, Project: JobProject{Build: true, ReadOnly: true}}) {
		t.Fatal("expected buildsEnabled false for divides read-only job")
	}

	bm.projectOrd = map[string][]string{"KURA": {"i-2", "i-1"}}
	revOld := &buildJobReg{workKey: "KURA-1-review", job: Job{ID: "jr1", Reason: "review", Issue: JobIssue{ID: "i-1", Key: "KURA-1"}, Project: JobProject{Key: "KURA"}}}
	revOlder := &buildJobReg{workKey: "OTHER-1-review", job: Job{ID: "jr2", Reason: "review", Issue: JobIssue{ID: "i-3", Key: "OTHER-1"}, Project: JobProject{Key: "OTHER"}}}
	coder1 := &buildJobReg{workKey: "KURA-1", job: Job{ID: "jc1", Reason: "assigned", Issue: JobIssue{ID: "i-1", Key: "KURA-1"}, Project: JobProject{Key: "KURA"}}}
	coder2 := &buildJobReg{workKey: "KURA-2", job: Job{ID: "jc2", Reason: "assigned", Issue: JobIssue{ID: "i-2", Key: "KURA-2"}, Project: JobProject{Key: "KURA"}}}

	itRev1 := &buildQueueItem{id: "b-rev1", reg: revOld, queuedAt: 10, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}
	itRev2 := &buildQueueItem{id: "b-rev2", reg: revOlder, queuedAt: 5, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}
	itCoder1 := &buildQueueItem{id: "b-c1", reg: coder1, queuedAt: 100, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}
	itCoder2 := &buildQueueItem{id: "b-c2", reg: coder2, queuedAt: 200, state: "waiting", ready: make(chan struct{}), done: make(chan struct{})}

	bm.mu.Lock()
	bm.waiting = []*buildQueueItem{itRev1, itCoder1, itRev2, itCoder2}
	bm.sortWaitingLocked()
	gotOrder := []string{bm.waiting[0].id, bm.waiting[1].id, bm.waiting[2].id, bm.waiting[3].id}
	if strings.Join(gotOrder, ",") != "b-c2,b-c1,b-rev2,b-rev1" {
		bm.mu.Unlock()
		t.Fatalf("unexpected priority order: %v", gotOrder)
	}
	bm.dispatchLocked()
	if bm.running["b-c2"] == nil {
		bm.mu.Unlock()
		t.Fatalf("expected coder b-c2 dispatched ahead of older reviews, running=%v", bm.running)
	}
	if bm.running["b-c2"].slotLock != nil {
		bm.running["b-c2"].slotLock.Unlock()
		bm.running["b-c2"].slotLock = nil
	}
	delete(bm.running, "b-c2")
	bm.mu.Unlock()

	// Waiting reviews are capped at half the queue so coders keep room.
	bm2 := newTestBuildManager(t, 1)
	bm2.ready = true
	for i := range buildproto.MaxQueueWaiting / 2 {
		bm2.waiting = append(bm2.waiting, &buildQueueItem{id: fmt.Sprintf("r-%d", i), reg: revOld, state: "waiting"})
	}
	revReg := &buildJobReg{
		workKey: "KURA-9-review",
		job:     Job{ID: "jr9", Reason: "review", Issue: JobIssue{ID: "i-9", Key: "KURA-9"}, Project: JobProject{ID: "p1", Key: "KURA", Build: true, ReadOnly: true}, Repo: repoJob},
		builds:  map[string]string{},
		items:   map[string]*buildQueueItem{},
	}
	if busyResp := bm2.runBuildForJob(revReg, "go test ./...", 1, 1); busyResp.OK || !strings.Contains(busyResp.Error, "review by reading") {
		t.Fatalf("expected review queue cap message, got %+v", busyResp)
	}
	bm2.ready = false
	if awayResp := bm2.runBuildForJob(revReg, "go test ./...", 1, 1); awayResp.OK || !strings.Contains(awayResp.Error, "review by reading") {
		t.Fatalf("expected review builder-away message, got %+v", awayResp)
	}

	// SkipSyncBack ignores worker sync-back frames so review outputs never reach runner worktree.
	base := t.TempDir()
	rm, err := repo.NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
	if err != nil {
		t.Fatal(err)
	}
	repoPath := filepath.Join(rm.ReposDir, "acme", "app.git")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v: %s", err, out)
	}
	wtDir := filepath.Join(rm.WorkDir, "KURA-1-review")
	if err := os.MkdirAll(wtDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sawIsolate := make(chan bool, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var req buildproto.WorkerMsg
		if err := buildproto.ReadFrame(c, &req); err != nil {
			return
		}
		sawIsolate <- req.IsolateCopy
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(c, &m); err != nil {
				return
			}
			if m.Type == buildproto.MsgRunStart {
				break
			}
		}
		data := []byte("should-not-land")
		_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgSyncStart, ID: req.ID})
		_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgFileStart, ID: req.ID, File: &buildproto.FileEntry{Path: "leak.txt", Mode: "100644", Size: int64(len(data))}})
		_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgFileData, ID: req.ID, Data: data})
		_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgFileEnd, ID: req.ID})
		_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, ID: req.ID, ExitCode: 0})
	}()
	cli := &BuildWorkerClient{Socket: sock}
	res, err := cli.RunBuild(context.Background(), rm, workerRunParams{
		ID:           "rev-b1",
		ProjectID:    "proj-1",
		WorkKey:      "KURA-1-review",
		RepoName:     "acme/app",
		Command:      "go test ./...",
		TimeoutSec:   30,
		FullSync:     true,
		IsolateCopy:  true,
		SkipSyncBack: true,
	})
	if err != nil || res.SyncedBack != 0 {
		t.Fatalf("unexpected RunBuild result: res=%+v err=%v", res, err)
	}
	if !<-sawIsolate {
		t.Fatal("expected IsolateCopy=true sent to build worker")
	}
	if _, statErr := os.Stat(filepath.Join(wtDir, "leak.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected SkipSyncBack to keep leak.txt out of runner worktree, statErr=%v", statErr)
	}
}

func TestBuildManagerReviewFullSyncKeepsSetupHash(t *testing.T) {
	base := t.TempDir()
	rm, err := repo.NewManager(filepath.Join(base, "repos"), filepath.Join(base, "work"), filepath.Join(base, "sync"))
	if err != nil {
		t.Fatal(err)
	}
	repoPath := filepath.Join(rm.ReposDir, "acme", "app.git")
	if err := os.MkdirAll(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v: %s", err, out)
	}
	wtDir := filepath.Join(rm.WorkDir, "KURA-1-review")
	if err := os.MkdirAll(wtDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"a.go": "package p\n", "b.go": "package p\nvar B = 1\n"} {
		if err := os.WriteFile(filepath.Join(wtDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	type seenRun struct {
		fullSync    bool
		runSetup    bool
		isolateCopy bool
		files       []string
	}
	var (
		mu       sync.Mutex
		runs     []seenRun
		outcomes = []struct {
			exitCode int
			timedOut bool
			setupRan bool
			setupOK  bool
		}{
			{exitCode: 1, setupRan: true, setupOK: true},
			{timedOut: true, setupRan: false, setupOK: true},
			{exitCode: 0, setupRan: true, setupOK: false},
			{exitCode: 0, setupRan: true, setupOK: true},
		}
	)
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
			if err := buildproto.ReadFrame(c, &req); err != nil {
				_ = c.Close()
				continue
			}
			var files []string
			for {
				var m buildproto.WorkerMsg
				if err := buildproto.ReadFrame(c, &m); err != nil {
					_ = c.Close()
					return
				}
				if m.Type == buildproto.MsgFileStart && m.File != nil {
					files = append(files, m.File.Path)
				}
				if m.Type == buildproto.MsgRunStart {
					break
				}
			}
			mu.Lock()
			idx := len(runs)
			runs = append(runs, seenRun{
				fullSync:    req.FullSync,
				runSetup:    req.RunSetup,
				isolateCopy: req.IsolateCopy,
				files:       files,
			})
			mu.Unlock()
			out := outcomes[idx]
			_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{
				Type:     buildproto.MsgDone,
				ID:       req.ID,
				ExitCode: out.exitCode,
				TimedOut: out.timedOut,
				SetupRan: out.setupRan,
				SetupOK:  out.setupOK,
			})
			_ = c.Close()
		}
	}()

	bm := newTestBuildManager(t, 1)
	bm.r.repo = rm
	bm.client = &BuildWorkerClient{Socket: sock}
	bm.ready = true

	reg := &buildJobReg{
		ctx:     context.Background(),
		workKey: "KURA-1-review",
		job: Job{
			ID:      "jr-sync",
			Reason:  "review",
			Issue:   JobIssue{ID: "i-1", Key: "KURA-1"},
			Project: JobProject{ID: "proj-1", Key: "KURA", Build: true, ReadOnly: true, BuildSetup: "echo setup"},
			Repo:    &JobRepo{Name: "acme/app"},
		},
		builds: map[string]string{},
		items:  map[string]*buildQueueItem{},
	}
	for i := range outcomes {
		it := &buildQueueItem{
			id:         fmt.Sprintf("b-rev-%d", i+1),
			reg:        reg,
			command:    "go test ./...",
			timeoutSec: 30,
			state:      "running",
			outputPath: filepath.Join(base, fmt.Sprintf("out-%d.log", i+1)),
			ready:      make(chan struct{}),
			done:       make(chan struct{}),
		}
		res := bm.execOnWorker(it)
		if !res.OK {
			t.Fatalf("run %d failed unexpectedly: %+v", i+1, res)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(runs) != len(outcomes) {
		t.Fatalf("expected %d runs, got %d", len(outcomes), len(runs))
	}
	wantSetup := []bool{true, false, false, true}
	for i, r := range runs {
		if !r.fullSync || !r.isolateCopy {
			t.Fatalf("run %d: expected fullSync=true isolateCopy=true, got %+v", i+1, r)
		}
		if r.runSetup != wantSetup[i] {
			t.Fatalf("run %d: expected runSetup=%v, got %v", i+1, wantSetup[i], r.runSetup)
		}
		if strings.Join(r.files, ",") != "a.go,b.go" {
			t.Fatalf("run %d: expected all files [a.go b.go], got %v", i+1, r.files)
		}
	}
}

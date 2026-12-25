package runner

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

// BuildReport describes one build lifecycle snapshot sent to Kura (never includes output).
type BuildReport struct {
	ID        string `json:"id"`
	JobID     string `json:"job_id"`
	IssueID   string `json:"issue_id"`
	Command   string `json:"command"`
	State     string `json:"state"`
	SortOrder int    `json:"sort_order"`
	QueuedAt  int64  `json:"queued_at"`
	StartedAt *int64 `json:"started_at,omitempty"`
	EndedAt   *int64 `json:"ended_at,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty"`
}

type buildCopyState struct {
	TreeOID   string                    `json:"tree_oid"`
	Entries   map[string]repo.TreeEntry `json:"entries"`
	SetupHash string                    `json:"setup_hash"`
}

type buildJobReg struct {
	job       Job
	jobDir    string
	sockPath  string
	token     string
	listener  net.Listener
	ctx       context.Context
	cancel    context.CancelFunc
	pauseCB   func(delta time.Duration)
	outputDir string
	builds    map[string]string // buildID -> output file path (scoped to this job)
	mu        sync.Mutex
}

type buildQueueItem struct {
	id         string
	reg        *buildJobReg
	command    string
	timeoutSec int
	state      string // waiting, running, done, failed, time, stopped
	queuedAt   int64
	startedAt  *int64
	endedAt    *int64
	exitCode   *int
	ready      chan struct{}
	canceled   bool
	cancelFn   context.CancelFunc
	outputPath string
}

// buildManager owns build worker health, queue places, ordering, sync state, and reporting.
type buildManager struct {
	r      *Runner
	client *BuildWorkerClient
	log    *slog.Logger

	mu         sync.Mutex
	ready      bool
	diskUsed   int64
	places     int
	projectOrd map[string][]string // projectKey -> ordered issue IDs
	waiting    []*buildQueueItem
	running    map[string]*buildQueueItem
	jobs       map[string]*buildJobReg
	copyState  map[string]buildCopyState
	reportBuf  []BuildReport
	reportWake chan struct{}
	seqCounter int64
}

func newBuildManager(r *Runner) *buildManager {
	sock := strings.TrimSpace(r.cfg.BuildSocket)
	if sock == "" {
		sock = strings.TrimSpace(os.Getenv("KURA_BUILD_SOCKET"))
	}
	if sock == "" {
		sock = buildproto.DefaultWorkerSocket
	}
	bm := &buildManager{
		r:          r,
		client:     &BuildWorkerClient{Socket: sock},
		log:        r.log,
		places:     1,
		projectOrd: map[string][]string{},
		running:    map[string]*buildQueueItem{},
		jobs:       map[string]*buildJobReg{},
		copyState:  map[string]buildCopyState{},
		reportWake: make(chan struct{}, 1),
	}
	bm.loadCopyStates()
	return bm
}

func (m *buildManager) copyStatePath() string {
	return filepath.Join(m.r.stateDir, "build_copies.json")
}

func (m *buildManager) loadCopyStates() {
	raw, err := readFileNoSymlink(m.copyStatePath(), 8<<20)
	if err != nil {
		return
	}
	var st map[string]buildCopyState
	if json.Unmarshal(raw, &st) == nil && st != nil {
		m.copyState = st
	}
}

func (m *buildManager) saveCopyStatesLocked() {
	raw, err := json.Marshal(m.copyState)
	if err != nil {
		return
	}
	_ = writeFileAtomic(m.copyStatePath(), raw, 0o600)
}

func (m *buildManager) checkHealth(ctx context.Context) bool {
	if m == nil || m.client == nil {
		return false
	}
	resp, err := m.client.Health(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.ready = false
		m.diskUsed = 0
		return false
	}
	m.ready = true
	m.diskUsed = resp.DiskUsed
	return true
}

func (m *buildManager) isReady() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ready
}

func (m *buildManager) diskUsedBytes() int64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.diskUsed
}

func (m *buildManager) applyPollConfig(places int, order map[string][]string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if places >= 1 && places <= buildproto.MaxBuildPlaces {
		m.places = places
	}
	if order != nil {
		m.projectOrd = make(map[string][]string, len(order))
		for k, v := range order {
			cp := make([]string, len(v))
			copy(cp, v)
			m.projectOrd[k] = cp
		}
	}
	m.dispatchLocked()
	m.mu.Unlock()
}

func (m *buildManager) removeWorkCopy(ctx context.Context, workKey string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	delete(m.copyState, workKey)
	m.saveCopyStatesLocked()
	ready := m.ready
	m.mu.Unlock()
	if ready {
		if err := m.client.Remove(ctx, workKey); err != nil {
			m.log.Warn("could not remove build copy", "work_key", workKey, "err", err)
		}
	}
}

func (m *buildManager) runLoops(ctx context.Context) {
	if m == nil {
		return
	}
	m.checkHealth(ctx)
	healthTick := time.NewTicker(30 * time.Second)
	defer healthTick.Stop()
	for {
		select {
		case <-ctx.Done():
			m.cancelAll()
			m.flushReports(context.Background())
			return
		case <-healthTick.C:
			prev := m.isReady()
			now := m.checkHealth(ctx)
			if prev != now {
				m.r.wakePoll()
			}
		case <-m.reportWake:
			m.flushReports(ctx)
		}
	}
}

func (m *buildManager) cancelAll() {
	m.mu.Lock()
	for _, it := range m.waiting {
		it.canceled = true
		it.state = "stopped"
		select {
		case <-it.ready:
		default:
			close(it.ready)
		}
	}
	m.waiting = nil
	active := make([]*buildQueueItem, 0, len(m.running))
	for _, it := range m.running {
		it.canceled = true
		active = append(active, it)
	}
	m.mu.Unlock()
	for _, it := range active {
		if it.cancelFn != nil {
			it.cancelFn()
		}
		_ = m.client.Cancel(context.Background(), it.id)
	}
}

// registerJob opens a private per-job unix socket carrying an unguessable token.
func (m *buildManager) registerJob(job Job, jobDir string, pauseCB func(delta time.Duration)) (*buildJobReg, error) {
	if m == nil || !m.isReady() || !job.Project.Build || job.Repo == nil || job.Reason == "review" {
		return nil, nil
	}
	tokBytes := make([]byte, 32)
	if _, err := rand.Read(tokBytes); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(tokBytes)
	outDir := filepath.Join(jobDir, "builds")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return nil, err
	}
	sockPath := filepath.Join(jobDir, "build.sock")
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(sockPath, 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	reg := &buildJobReg{
		job:       job,
		jobDir:    jobDir,
		sockPath:  sockPath,
		token:     token,
		listener:  ln,
		ctx:       ctx,
		cancel:    cancel,
		pauseCB:   pauseCB,
		outputDir: outDir,
		builds:    map[string]string{},
	}
	m.mu.Lock()
	m.jobs[job.ID] = reg
	m.mu.Unlock()
	go m.serveJob(reg)
	return reg, nil
}

func (m *buildManager) unregisterJob(reg *buildJobReg) {
	if m == nil || reg == nil {
		return
	}
	reg.cancel()
	_ = reg.listener.Close()
	_ = os.Remove(reg.sockPath)
	_ = os.RemoveAll(reg.outputDir)

	m.mu.Lock()
	delete(m.jobs, reg.job.ID)
	kept := m.waiting[:0]
	var stoppedReports []BuildReport
	nowMS := m.r.now().UnixMilli()
	for _, it := range m.waiting {
		if it.reg == reg {
			it.canceled = true
			it.state = "stopped"
			it.endedAt = &nowMS
			stoppedReports = append(stoppedReports, m.snapshotReportLocked(it, 0))
			close(it.ready)
			continue
		}
		kept = append(kept, it)
	}
	m.waiting = kept
	var cancelRun []*buildQueueItem
	for _, it := range m.running {
		if it.reg == reg {
			it.canceled = true
			cancelRun = append(cancelRun, it)
		}
	}
	m.queueReportsLocked(stoppedReports...)
	m.mu.Unlock()

	for _, it := range cancelRun {
		if it.cancelFn != nil {
			it.cancelFn()
		}
		_ = m.client.Cancel(context.Background(), it.id)
	}
}

func (m *buildManager) serveJob(reg *buildJobReg) {
	for {
		conn, err := reg.listener.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			var req buildproto.JobRPCRequest
			if err := buildproto.ReadFrame(c, &req); err != nil {
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{OK: false, Error: "invalid request"})
				return
			}
			if subtle.ConstantTimeCompare([]byte(req.Token), []byte(reg.token)) != 1 {
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{OK: false, Error: "unauthorized"})
				return
			}
			resp := m.handleJobRPC(reg, req)
			_ = buildproto.WriteFrame(c, resp)
		}(conn)
	}
}

func (m *buildManager) handleJobRPC(reg *buildJobReg, req buildproto.JobRPCRequest) buildproto.JobRPCResponse {
	switch req.Method {
	case "build_queue":
		return m.queueSnapshot()
	case "build_output":
		return m.readOutput(reg, req.BuildID, req.From, req.Lines)
	case "run_build":
		return m.runBuildForJob(reg, req.Command, req.TimeoutMinutes)
	default:
		return buildproto.JobRPCResponse{OK: false, Error: "unknown method"}
	}
}

func (m *buildManager) queueSnapshot() buildproto.JobRPCResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sortWaitingLocked()
	entries := make([]buildproto.QueueEntry, 0, len(m.running)+len(m.waiting))
	pos := 0
	runIDs := make([]string, 0, len(m.running))
	for id := range m.running {
		runIDs = append(runIDs, id)
	}
	sort.Strings(runIDs)
	for _, id := range runIDs {
		it := m.running[id]
		entries = append(entries, buildproto.QueueEntry{
			ID:         it.id,
			IssueKey:   it.reg.job.Issue.Key,
			ProjectKey: it.reg.job.Project.Key,
			Command:    it.command,
			State:      it.state,
			Position:   0,
			QueuedAt:   it.queuedAt,
			StartedAt:  it.startedAt,
		})
	}
	for _, it := range m.waiting {
		pos++
		entries = append(entries, buildproto.QueueEntry{
			ID:         it.id,
			IssueKey:   it.reg.job.Issue.Key,
			ProjectKey: it.reg.job.Project.Key,
			Command:    it.command,
			State:      it.state,
			Position:   pos,
			QueuedAt:   it.queuedAt,
		})
	}
	return buildproto.JobRPCResponse{OK: true, BuildPlaces: m.places, Queue: entries}
}

func (m *buildManager) readOutput(reg *buildJobReg, buildID string, from, lines int) buildproto.JobRPCResponse {
	reg.mu.Lock()
	p, ok := reg.builds[buildID]
	reg.mu.Unlock()
	if !ok {
		return buildproto.JobRPCResponse{OK: false, Error: "build not found for this job"}
	}
	if from < 1 {
		from = 1
	}
	if lines <= 0 {
		lines = 200
	}
	if lines > 500 {
		lines = 500
	}
	f, err := os.Open(p)
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: "output file unavailable"}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	total := 0
	var out []string
	for sc.Scan() {
		total++
		if total >= from && len(out) < lines {
			out = append(out, sc.Text())
		}
	}
	if out == nil {
		out = []string{}
	}
	return buildproto.JobRPCResponse{
		OK:         true,
		BuildID:    buildID,
		From:       from,
		TotalLines: total,
		Lines:      out,
	}
}

func (m *buildManager) runBuildForJob(reg *buildJobReg, command string, timeoutMinutes int) buildproto.JobRPCResponse {
	command = strings.TrimSpace(command)
	if command == "" || len(command) > buildproto.MaxCommandBytes {
		return buildproto.JobRPCResponse{OK: false, Error: "command must be 1 to 16384 bytes"}
	}
	if !m.isReady() {
		return buildproto.JobRPCResponse{OK: false, Error: "this runner has no build place; push and let CI check"}
	}
	projMin := reg.job.Project.BuildMinutes
	if projMin <= 0 {
		projMin = 10
	}
	if projMin > buildproto.MaxBuildMinutes {
		projMin = buildproto.MaxBuildMinutes
	}
	if timeoutMinutes <= 0 || timeoutMinutes > projMin {
		timeoutMinutes = projMin
	}
	now := m.r.now()
	m.mu.Lock()
	if len(m.waiting) >= buildproto.MaxQueueWaiting {
		m.mu.Unlock()
		return buildproto.JobRPCResponse{OK: false, Error: "build queue is full (max 20 waiting)"}
	}
	m.seqCounter++
	id := fmt.Sprintf("b-%d-%d", now.UnixMilli(), m.seqCounter)
	outPath := filepath.Join(reg.outputDir, id+".log")
	it := &buildQueueItem{
		id:         id,
		reg:        reg,
		command:    command,
		timeoutSec: timeoutMinutes * 60,
		state:      "waiting",
		queuedAt:   now.UnixMilli(),
		ready:      make(chan struct{}),
		outputPath: outPath,
	}
	reg.mu.Lock()
	reg.builds[id] = outPath
	reg.mu.Unlock()

	m.waiting = append(m.waiting, it)
	m.sortWaitingLocked()
	pos := m.positionLocked(it.id)
	m.queueReportsLocked(m.snapshotReportLocked(it, pos))
	m.dispatchLocked()
	m.mu.Unlock()

	// Wait for a build place or cancellation.
	waitStart := m.r.now()
	select {
	case <-it.ready:
	case <-reg.ctx.Done():
		m.removeWaiting(it)
		return buildproto.JobRPCResponse{OK: false, Error: "job stopped while waiting for a build place"}
	}
	waitDur := max(m.r.now().Sub(waitStart), 0)
	if it.canceled {
		return buildproto.JobRPCResponse{OK: false, Error: "build canceled while waiting for a place"}
	}
	if reg.pauseCB != nil {
		// Pause deadline during queue wait, capped at one project build limit per build.
		reg.pauseCB(min(waitDur, time.Duration(projMin)*time.Minute))
	}

	// Execute on the isolated build worker.
	runStart := m.r.now()
	resp := m.execOnWorker(it, projMin)
	runDur := max(m.r.now().Sub(runStart), 0)
	if reg.pauseCB != nil {
		reg.pauseCB(min(runDur, time.Duration(timeoutMinutes)*time.Minute))
	}
	return resp
}

func (m *buildManager) removeWaiting(it *buildQueueItem) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, w := range m.waiting {
		if w == it {
			m.waiting = append(m.waiting[:i], m.waiting[i+1:]...)
			break
		}
	}
}

// sortWaitingLocked orders within each project by order_builds task IDs (then age)
// while preserving cross-project slots strictly by age (transitive merge).
func (m *buildManager) sortWaitingLocked() {
	if len(m.waiting) <= 1 {
		return
	}
	byAge := make([]*buildQueueItem, len(m.waiting))
	copy(byAge, m.waiting)
	sort.Slice(byAge, func(i, j int) bool {
		if byAge[i].queuedAt != byAge[j].queuedAt {
			return byAge[i].queuedAt < byAge[j].queuedAt
		}
		return byAge[i].id < byAge[j].id
	})
	rankOf := func(it *buildQueueItem) (int, bool) {
		ord := m.projectOrd[it.reg.job.Project.Key]
		for i, tid := range ord {
			if tid == it.reg.job.Issue.ID || tid == it.reg.job.Issue.Key {
				return i, true
			}
		}
		return 0, false
	}
	byProj := map[string][]*buildQueueItem{}
	for _, it := range byAge {
		pk := it.reg.job.Project.Key
		byProj[pk] = append(byProj[pk], it)
	}
	for pk, list := range byProj {
		if len(list) <= 1 || len(m.projectOrd[pk]) == 0 {
			continue
		}
		sort.SliceStable(list, func(i, j int) bool {
			ra, oka := rankOf(list[i])
			rb, okb := rankOf(list[j])
			if oka && okb && ra != rb {
				return ra < rb
			}
			if oka != okb {
				return oka
			}
			if list[i].queuedAt != list[j].queuedAt {
				return list[i].queuedAt < list[j].queuedAt
			}
			return list[i].id < list[j].id
		})
	}
	cursors := map[string]int{}
	for i, slot := range byAge {
		pk := slot.reg.job.Project.Key
		idx := cursors[pk]
		m.waiting[i] = byProj[pk][idx]
		cursors[pk] = idx + 1
	}
}

func (m *buildManager) positionLocked(id string) int {
	for i, w := range m.waiting {
		if w.id == id {
			return i + 1
		}
	}
	return 0
}

func (m *buildManager) dispatchLocked() {
	m.sortWaitingLocked()
	for len(m.running) < m.places && len(m.waiting) > 0 {
		it := m.waiting[0]
		m.waiting = m.waiting[1:]
		nowMS := m.r.now().UnixMilli()
		it.state = "running"
		it.startedAt = &nowMS
		m.running[it.id] = it
		m.queueReportsLocked(m.snapshotReportLocked(it, 0))
		close(it.ready)
	}
}

func (m *buildManager) execOnWorker(it *buildQueueItem, projMin int) buildproto.JobRPCResponse {
	workKey := it.reg.job.Issue.Key
	repoName := it.reg.job.Repo.Name

	runCtx, cancel := context.WithTimeout(it.reg.ctx, time.Duration(it.timeoutSec+30)*time.Second)
	m.mu.Lock()
	it.cancelFn = cancel
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.running, it.id)
		m.dispatchLocked()
		m.mu.Unlock()
	}()

	// Snapshot runner worktree with bare repo + temp index.
	treeOID, entries, err := m.r.repo.SnapshotWorktree(runCtx, repoName, workKey)
	if err != nil {
		return m.finishItem(it, "failed", nil, 0, false, "snapshot failed: "+err.Error(), nil)
	}

	m.mu.Lock()
	prev, hasPrev := m.copyState[workKey]
	m.mu.Unlock()

	setupCmd := it.reg.job.Project.BuildSetup
	setupHash := repo.ComputeSetupHash(setupCmd, entries)
	runSetup := setupCmd != "" && (!hasPrev || prev.SetupHash != setupHash)

	toSend, deleted, full := diffSnapshots(entries, prev.Entries, !hasPrev)
	outFile, err := os.OpenFile(it.outputPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return m.finishItem(it, "failed", nil, 0, false, "cannot open build log: "+err.Error(), nil)
	}
	defer outFile.Close()

	var (
		outBytes  int
		truncated bool
		allTail   tailCollector
	)
	onOut := func(chunk []byte) {
		if outBytes >= buildproto.MaxOutputBytes {
			truncated = true
			return
		}
		remain := buildproto.MaxOutputBytes - outBytes
		if len(chunk) > remain {
			chunk = chunk[:remain]
			truncated = true
		}
		_, _ = outFile.Write(chunk)
		outBytes += len(chunk)
		allTail.write(chunk)
	}

	wRes, err := m.client.RunBuild(runCtx, m.r.repo, workerRunParams{
		ID:         it.id,
		WorkKey:    workKey,
		RepoName:   repoName,
		Command:    it.command,
		Env:        it.reg.job.Project.BuildEnv,
		TimeoutSec: it.timeoutSec,
		SetupCmd:   setupCmd,
		RunSetup:   runSetup,
		FullSync:   full,
		ToSend:     toSend,
		Deleted:    deleted,
		OnOutput:   onOut,
	})
	if err == nil && wRes.NeedFull {
		toSend, deleted, full = diffSnapshots(entries, nil, true)
		runSetup = setupCmd != ""
		wRes, err = m.client.RunBuild(runCtx, m.r.repo, workerRunParams{
			ID:         it.id,
			WorkKey:    workKey,
			RepoName:   repoName,
			Command:    it.command,
			Env:        it.reg.job.Project.BuildEnv,
			TimeoutSec: it.timeoutSec,
			SetupCmd:   setupCmd,
			RunSetup:   runSetup,
			FullSync:   full,
			ToSend:     toSend,
			Deleted:    deleted,
			OnOutput:   onOut,
		})
	}
	if err != nil {
		state := "failed"
		if it.canceled || errors.Is(it.reg.ctx.Err(), context.Canceled) {
			state = "stopped"
		}
		return m.finishItem(it, state, nil, 0, false, err.Error(), &allTail)
	}

	// Update sync/setup state on success (refresh snapshot after any files synced back).
	if !wRes.Canceled {
		newTree, newEntries := treeOID, entries
		if wRes.SyncedBack > 0 {
			if t, e, sErr := m.r.repo.SnapshotWorktree(context.Background(), repoName, workKey); sErr == nil {
				newTree, newEntries = t, e
			}
		}
		savedHash := prev.SetupHash
		if wRes.SetupRan && wRes.SetupOK {
			savedHash = setupHash
		} else if setupCmd == "" {
			savedHash = setupHash
		}
		m.mu.Lock()
		m.copyState[workKey] = buildCopyState{TreeOID: newTree, Entries: newEntries, SetupHash: savedHash}
		m.saveCopyStatesLocked()
		m.mu.Unlock()
	}

	if wRes.SyncErr != "" {
		onOut([]byte("\n[sync warning] " + wRes.SyncErr + "\n"))
	}
	state := "done"
	switch {
	case wRes.Canceled:
		state = "stopped"
	case wRes.TimedOut:
		state = "time"
	case wRes.ExitCode != 0:
		state = "failed"
	}
	exitCode := wRes.ExitCode
	_ = projMin
	tailText, totalLines := allTail.finish()
	return buildproto.JobRPCResponse{
		OK:         true,
		BuildID:    it.id,
		State:      m.recordDone(it, state, &exitCode),
		ExitCode:   &exitCode,
		DurationMS: wRes.DurationMS,
		TimedOut:   wRes.TimedOut,
		OutputTail: tailText,
		TotalLines: totalLines,
		Truncated:  truncated,
	}
}

func (m *buildManager) finishItem(it *buildQueueItem, state string, exitCode *int, dur int64, timedOut bool, errMsg string, tail *tailCollector) buildproto.JobRPCResponse {
	m.recordDone(it, state, exitCode)
	tailText := ""
	total := 0
	if tail != nil {
		tailText, total = tail.finish()
	}
	return buildproto.JobRPCResponse{
		OK:         false,
		BuildID:    it.id,
		State:      state,
		Error:      errMsg,
		ExitCode:   exitCode,
		DurationMS: dur,
		TimedOut:   timedOut,
		OutputTail: tailText,
		TotalLines: total,
	}
}

func (m *buildManager) recordDone(it *buildQueueItem, state string, exitCode *int) string {
	nowMS := m.r.now().UnixMilli()
	m.mu.Lock()
	it.state = state
	it.endedAt = &nowMS
	it.exitCode = exitCode
	m.queueReportsLocked(m.snapshotReportLocked(it, 0))
	m.mu.Unlock()
	return state
}

func (m *buildManager) snapshotReportLocked(it *buildQueueItem, pos int) BuildReport {
	cmd := it.command
	if len(cmd) > 500 {
		cmd = cmd[:500]
	}
	return BuildReport{
		ID:        it.id,
		JobID:     it.reg.job.ID,
		IssueID:   it.reg.job.Issue.ID,
		Command:   cmd,
		State:     it.state,
		SortOrder: pos,
		QueuedAt:  it.queuedAt,
		StartedAt: it.startedAt,
		EndedAt:   it.endedAt,
		ExitCode:  it.exitCode,
	}
}

func (m *buildManager) queueReportsLocked(reps ...BuildReport) {
	if len(reps) == 0 {
		return
	}
	if len(m.reportBuf) > 200 {
		m.reportBuf = m.reportBuf[len(m.reportBuf)-200:]
	}
	m.reportBuf = append(m.reportBuf, reps...)
	select {
	case m.reportWake <- struct{}{}:
	default:
	}
}

func (m *buildManager) flushReports(ctx context.Context) {
	m.mu.Lock()
	if len(m.reportBuf) == 0 {
		m.mu.Unlock()
		return
	}
	batch := make([]BuildReport, len(m.reportBuf))
	copy(batch, m.reportBuf)
	m.reportBuf = m.reportBuf[:0]
	m.mu.Unlock()
	if err := m.r.client.ReportBuilds(ctx, batch); err != nil {
		m.log.Warn("could not report builds to server", "count", len(batch), "err", err)
	}
}

func diffSnapshots(cur, prev map[string]repo.TreeEntry, forceFull bool) (toSend []syncFileRef, deleted []string, full bool) {
	full = forceFull || prev == nil
	for rel, ent := range cur {
		if !full {
			if p, ok := prev[rel]; ok && p == ent {
				continue
			}
		}
		toSend = append(toSend, syncFileRef{Path: rel, Entry: ent})
	}
	sort.Slice(toSend, func(i, j int) bool { return toSend[i].Path < toSend[j].Path })
	if !full {
		for rel := range prev {
			if _, ok := cur[rel]; !ok {
				deleted = append(deleted, rel)
			}
		}
		sort.Strings(deleted)
	}
	return toSend, deleted, full
}

type tailCollector struct {
	data  []byte
	lines int
}

func (t *tailCollector) write(p []byte) {
	for _, b := range p {
		if b == '\n' {
			t.lines++
		}
	}
	t.data = append(t.data, p...)
	if len(t.data) > buildproto.MaxTailBytes {
		t.data = t.data[len(t.data)-buildproto.MaxTailBytes:]
	}
}

func (t *tailCollector) finish() (string, int) {
	s := string(t.data)
	all := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(all) == 1 && all[0] == "" {
		return "", t.lines
	}
	if len(all) > buildproto.MaxTailLines {
		all = all[len(all)-buildproto.MaxTailLines:]
	}
	return strings.Join(all, "\n"), max(t.lines, len(all))
}

package runner

import (
	"bufio"
	"bytes"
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
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/buildproxy"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

const (
	maxBuildReportBatch = 100
	maxBuildReportBuf   = 200
	maxOutputSliceBytes = 128 << 10
	maxOutputFrameBytes = buildproto.MaxFrameBytes - 1024
	defaultBuildWaitSec = 1200
	maxBuildWaitSec     = 7200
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
	ProjectID string                    `json:"project_id,omitempty"`
	Entries   map[string]repo.TreeEntry `json:"entries"`
	SetupHash string                    `json:"setup_hash"`
	RepoName  string                    `json:"repo_name,omitempty"`
}

type buildJobReg struct {
	job           Job
	jobDir        string
	sockPath      string
	token         string
	listener      net.Listener
	ctx           context.Context
	cancel        context.CancelFunc
	pauseCB       func(delta time.Duration)
	outputDir     string
	workKey       string                     // worktree and build copy of this job
	builds        map[string]string          // buildID -> output file path (scoped to this job)
	items         map[string]*buildQueueItem // buildID -> queue item (scoped to this job)
	app           *jobAppState
	browser       *jobBrowserState
	shotsDir      string
	shots         map[string]shotRecord
	shotOrder     []string
	shotSeq       int
	copyLock      *repo.FileLock
	copyOwnerPath string
	refs          int
	startMu       sync.Mutex // held while an app starts
	openMu        sync.Mutex // held while a page opens
	mu            sync.Mutex
}

type buildQueueItem struct {
	id         string
	reg        *buildJobReg
	command    string
	timeoutSec int
	state      string // waiting, running, done, failed, time, stopped (guarded by m.mu)
	waitReason string // optional Wait* code while held back on the builder (guarded by m.mu)
	queuedAt   int64
	startedAt  *int64
	endedAt    *int64
	exitCode   *int
	ready      chan struct{}
	done       chan struct{}
	doneOnce   sync.Once
	canceled   bool                      // guarded by m.mu
	cancelFn   context.CancelFunc        // guarded by m.mu
	slotLock   *repo.FileLock            // guarded by m.mu
	result     buildproto.JobRPCResponse // guarded by m.mu
	outputPath string
}

func (it *buildQueueItem) closeDone() {
	it.doneOnce.Do(func() { close(it.done) })
}

// buildManager owns build worker health, queue places, ordering, sync state, and reporting.
type buildManager struct {
	r           *Runner
	client      *BuildWorkerClient
	proxyClient *buildproxy.Client
	proxyAddr   string
	log         *slog.Logger

	mu                sync.Mutex
	ready             bool
	browserReady      bool
	maxBrowsers       int
	activeBrowsers    int
	browserWait       []*browserWaiter
	browserSlotLocks  []*repo.FileLock
	buildSlots        *slotPool
	browserSlots      *slotPool
	slotRetryInterval time.Duration
	homeInterval      time.Duration // how often own homes without a folder here are looked for
	diskUsed          int64
	places            int
	projectOrd        map[string][]string // projectKey -> ordered issue IDs
	waiting           []*buildQueueItem
	running           map[string]*buildQueueItem
	jobs              map[string]*buildJobReg
	copyState         map[string]buildCopyState
	knownProjects     map[string]string // workKey -> projectID, kept across dropCopyState
	reportBuf         []BuildReport
	reportWake        chan struct{}
	seqCounter        int64
	wg                sync.WaitGroup
	onWaitChange      func(id, reason string) // test hook
}

const (
	defaultSlotRetryInterval = 200 * time.Millisecond
	defaultHomeInterval      = 10 * time.Minute
	// The last build of a job can end a moment after the job itself. The next job
	// of the same issue waits this long for its copy.
	buildCopyWait = 30 * time.Second
)

func newBuildManager(r *Runner) *buildManager {
	sock := strings.TrimSpace(r.cfg.BuildSocket)
	if sock == "" {
		sock = strings.TrimSpace(os.Getenv("KURA_BUILD_SOCKET"))
	}
	if sock == "" {
		sock = buildproto.DefaultWorkerSocket
	}
	proxySock := strings.TrimSpace(r.cfg.BuildProxySocket)
	if proxySock == "" {
		proxySock = strings.TrimSpace(os.Getenv("KURA_BUILD_PROXY_SOCKET"))
	}
	proxyAddr := strings.TrimSpace(r.cfg.BuildProxyAddr)
	if proxyAddr == "" {
		proxyAddr = strings.TrimSpace(os.Getenv("KURA_BUILD_PROXY_ADDR"))
	}
	var proxyClient *buildproxy.Client
	if proxySock != "" {
		proxyClient = &buildproxy.Client{Socket: proxySock}
	}
	bm := &buildManager{
		r:                 r,
		client:            &BuildWorkerClient{Socket: sock},
		proxyClient:       proxyClient,
		proxyAddr:         proxyAddr,
		log:               r.log,
		places:            1,
		maxBrowsers:       r.cfg.maxBrowsers(),
		buildSlots:        newSlotPool(r.stateDir, "build", buildproto.MaxBuildPlaces),
		browserSlots:      newSlotPool(r.stateDir, "browser", buildproto.MaxBrowsersLimit),
		slotRetryInterval: defaultSlotRetryInterval,
		homeInterval:      defaultHomeInterval,
		projectOrd:        map[string][]string{},
		running:           map[string]*buildQueueItem{},
		jobs:              map[string]*buildJobReg{},
		copyState:         map[string]buildCopyState{},
		knownProjects:     map[string]string{},
		reportWake:        make(chan struct{}, 1),
	}
	cs := bm.readCopyStates()
	for k, st := range cs {
		if st.ProjectID != "" {
			bm.knownProjects[k] = st.ProjectID
		}
	}
	return bm
}

func (m *buildManager) getBuildSlots() *slotPool {
	if m.buildSlots != nil {
		return m.buildSlots
	}
	if m.r == nil || m.r.stateDir == "" {
		return nil
	}
	return newSlotPool(m.r.stateDir, "build", buildproto.MaxBuildPlaces)
}

func (m *buildManager) getBrowserSlots() *slotPool {
	if m.browserSlots != nil {
		return m.browserSlots
	}
	if m.r == nil || m.r.stateDir == "" {
		return nil
	}
	return newSlotPool(m.r.stateDir, "browser", buildproto.MaxBrowsersLimit)
}

func (m *buildManager) retryInterval() time.Duration {
	if m.slotRetryInterval > 0 {
		return m.slotRetryInterval
	}
	return defaultSlotRetryInterval
}

func (m *buildManager) readCopyStates() map[string]buildCopyState {
	if m == nil || m.r == nil || m.r.stateDir == "" {
		return map[string]buildCopyState{}
	}
	cs, err := readBuildCopiesState(m.r.stateDir)
	if err != nil {
		m.mu.Lock()
		cp := make(map[string]buildCopyState, len(m.copyState))
		for k, v := range m.copyState {
			cp[k] = v
		}
		m.mu.Unlock()
		return cp
	}
	m.mu.Lock()
	m.copyState = cs
	cp := make(map[string]buildCopyState, len(cs))
	for k, v := range cs {
		cp[k] = v
	}
	m.mu.Unlock()
	return cp
}

func (m *buildManager) getCopyState(workKey string) (buildCopyState, bool) {
	cs := m.readCopyStates()
	st, ok := cs[workKey]
	return st, ok
}

func (m *buildManager) updateCopyStates(fn func(map[string]buildCopyState) bool) {
	if m == nil || m.r == nil || m.r.stateDir == "" {
		return
	}
	cs, err := updateBuildCopiesState(m.r.stateDir, fn)
	if err != nil || cs == nil {
		return
	}
	m.mu.Lock()
	m.copyState = cs
	m.mu.Unlock()
}

func (m *buildManager) setCopyState(workKey string, st buildCopyState) {
	m.updateCopyStates(func(cs map[string]buildCopyState) bool {
		cs[workKey] = st
		return true
	})
}

func (m *buildManager) workerLimits() WorkerLimits {
	if m == nil || m.r == nil {
		return WorkerLimits{}
	}
	eff := m.r.effectiveCfg()
	return WorkerLimits{
		BuildDiskLimitGB: eff.buildDiskLimitGB(),
		BuildCopyHours:   eff.buildCopyHours(),
		MinFreeGB:        eff.MinFreeGB,
		HasBusyKeys:      true,
		BusyCopies:       m.busyCopies(),
	}
}

func (m *buildManager) busyCopies() []buildproto.BuildCopyRef {
	if m == nil {
		return nil
	}
	seen := map[buildproto.BuildCopyRef]bool{}
	add := func(reg *buildJobReg) {
		pid, wk := buildHomeID(reg.job), reg.workKey
		if buildproto.ValidateProjectID(pid) == nil && buildproto.ValidateWorkKey(wk) == nil {
			seen[buildproto.BuildCopyRef{ProjectID: pid, WorkKey: wk}] = true
		}
	}
	m.mu.Lock()
	for _, it := range m.running {
		add(it.reg)
	}
	for _, it := range m.waiting {
		add(it.reg)
	}
	for _, reg := range m.jobs {
		add(reg)
	}
	m.mu.Unlock()
	if m.r != nil && m.r.stateDir != "" {
		for _, ref := range listLiveCopyOwners(m.r.stateDir) {
			if buildproto.ValidateProjectID(ref.ProjectID) == nil && buildproto.ValidateWorkKey(ref.WorkKey) == nil {
				seen[ref] = true
			}
		}
	}
	out := make([]buildproto.BuildCopyRef, 0, len(seen))
	for ref := range seen {
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProjectID != out[j].ProjectID {
			return out[i].ProjectID < out[j].ProjectID
		}
		return out[i].WorkKey < out[j].WorkKey
	})
	return out
}

func (m *buildManager) hasJobOrBuild(workKey string) bool {
	if m == nil || workKey == "" {
		return false
	}
	m.mu.Lock()
	for _, it := range m.running {
		if it.reg.workKey == workKey {
			m.mu.Unlock()
			return true
		}
	}
	for _, it := range m.waiting {
		if it.reg.workKey == workKey {
			m.mu.Unlock()
			return true
		}
	}
	for _, reg := range m.jobs {
		if reg.workKey == workKey {
			m.mu.Unlock()
			return true
		}
	}
	m.mu.Unlock()
	if m.r != nil && m.r.stateDir != "" {
		for _, ref := range listLiveCopyOwners(m.r.stateDir) {
			if ref.WorkKey == workKey {
				return true
			}
		}
	}
	return false
}

func (m *buildManager) checkHealth(ctx context.Context) bool {
	if m == nil || m.client == nil {
		return false
	}
	resp, err := m.client.Health(ctx, m.workerLimits())
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.ready = false
		m.browserReady = false
		m.diskUsed = 0
		return false
	}
	m.ready = true
	m.browserReady = resp.BrowserReady
	m.diskUsed = resp.DiskUsed
	return true
}

func (m *buildManager) pushLimits(ctx context.Context) {
	if !m.isReady() {
		return
	}
	_ = m.checkHealth(ctx)
}

// cleanNow asks the builder to clean. With all it removes everything that can be
// built again and is not in use, also below the limits.
func (m *buildManager) cleanNow(ctx context.Context, all bool) {
	if m == nil || m.client == nil || !m.isReady() {
		return
	}
	res, err := m.client.Clean(ctx, m.workerLimits(), all)
	if err != nil {
		m.log.Warn("could not clean builder volume", "err", err)
		return
	}
	m.mu.Lock()
	if res.DiskUsed >= 0 {
		m.diskUsed = res.DiskUsed
	}
	m.mu.Unlock()
	if len(res.RemovedCopies) > 0 {
		m.markCopiesRemoved(res.RemovedCopies)
	}
}

func (m *buildManager) markCopiesRemoved(refs []buildproto.BuildCopyRef) {
	if m == nil || len(refs) == 0 {
		return
	}
	type idxDrop struct{ repoName, workKey string }
	var drops []idxDrop
	m.updateCopyStates(func(cs map[string]buildCopyState) bool {
		changed := false
		for _, ref := range refs {
			if st, ok := cs[ref.WorkKey]; ok && (st.ProjectID == "" || st.ProjectID == ref.ProjectID) {
				if st.RepoName != "" {
					drops = append(drops, idxDrop{repoName: st.RepoName, workKey: ref.WorkKey})
				}
				delete(cs, ref.WorkKey)
				changed = true
			}
		}
		return changed
	})
	m.mu.Lock()
	for _, ref := range refs {
		if pid, ok := m.knownProjects[ref.WorkKey]; ok && (pid == "" || pid == ref.ProjectID) {
			delete(m.knownProjects, ref.WorkKey)
		}
	}
	m.mu.Unlock()
	if m.r != nil && m.r.repo != nil {
		for _, d := range drops {
			m.r.repo.RemoveSnapshotIndex(d.repoName, d.workKey)
		}
	}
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
	used, _ := m.diskUsage()
	return used
}

func (m *buildManager) diskUsage() (int64, bool) {
	if m == nil {
		return 0, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.diskUsed, m.ready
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

func (m *buildManager) lockCopy(ctx context.Context, projectID, workKey string) (*repo.FileLock, error) {
	ctx, cancel := context.WithTimeout(ctx, buildCopyWait)
	defer cancel()
	fl, err := waitOwnerLock(ctx, ownerTableLockPath(m.r.stateDir), copyLockPath(m.r.stateDir, projectID, workKey), false)
	if err != nil {
		return nil, fmt.Errorf("the build copy is still in use: %w", err)
	}
	return fl, nil
}

func (m *buildManager) removeWorkCopy(ctx context.Context, workKey string) {
	if m == nil {
		return
	}
	st, _ := m.getCopyState(workKey)
	projectID := st.ProjectID
	m.mu.Lock()
	if projectID == "" {
		projectID = m.knownProjects[workKey]
	}
	ready := m.ready
	if projectID == "" {
		delete(m.knownProjects, workKey)
	}
	m.mu.Unlock()
	if projectID == "" {
		m.dropCopyState(workKey)
		return
	}
	if !ready {
		m.markCopiesRemoved([]buildproto.BuildCopyRef{{ProjectID: projectID, WorkKey: workKey}})
		return
	}
	if m.r != nil && m.r.stateDir != "" {
		fl, err := m.lockCopy(ctx, projectID, workKey)
		if err != nil {
			m.log.Warn("could not remove build copy", "project_id", projectID, "work_key", workKey, "err", err)
			return
		}
		defer repo.ReleaseOwnerLock(ownerTableLockPath(m.r.stateDir), fl)
	}
	m.markCopiesRemoved([]buildproto.BuildCopyRef{{ProjectID: projectID, WorkKey: workKey}})
	if err := m.client.Remove(ctx, projectID, workKey); err != nil {
		m.log.Warn("could not remove build copy", "project_id", projectID, "work_key", workKey, "err", err)
	}
}

// reconcileCopies compares the worker's build copy list against existing worktrees
// and removes orphaned copies left behind while the worker was unavailable.
func (m *buildManager) reconcileCopies(ctx context.Context) {
	if m == nil || m.client == nil || m.r == nil || m.r.repo == nil {
		return
	}
	copies, homes, err := m.client.List(ctx)
	if err != nil {
		m.log.Warn("could not list build copies for reconcile", "err", err)
		return
	}
	defer m.reconcileHomes(ctx, homes)
	existing := map[string]bool{}
	if entries, readErr := os.ReadDir(m.r.repo.WorkDir); readErr == nil {
		for _, e := range entries {
			existing[e.Name()] = true
		}
	}
	if wtMap, wtErr := m.r.readWorktrees(); wtErr == nil {
		for k := range wtMap {
			existing[k] = true
		}
	} else {
		m.r.wtMu.Lock()
		for k := range m.r.worktrees {
			existing[k] = true
		}
		m.r.wtMu.Unlock()
	}

	onWorker := make(map[buildproto.BuildCopyRef]bool, len(copies))
	for _, ref := range copies {
		onWorker[ref] = true
	}

	activeRefs := map[buildproto.BuildCopyRef]bool{}
	for _, ref := range m.busyCopies() {
		activeRefs[ref] = true
	}
	cs := m.readCopyStates()

	var toRemove []buildproto.BuildCopyRef
	var dropped []buildproto.BuildCopyRef
	m.mu.Lock()
	for _, ref := range copies {
		knownPID := cs[ref.WorkKey].ProjectID
		if knownPID == "" {
			knownPID = m.knownProjects[ref.WorkKey]
		}
		if activeRefs[ref] || (existing[ref.WorkKey] && (knownPID == "" || knownPID == ref.ProjectID)) {
			continue
		}
		toRemove = append(toRemove, ref)
	}
	m.mu.Unlock()

	tbl := ""
	if m.r.stateDir != "" {
		tbl = ownerTableLockPath(m.r.stateDir)
	}
	for _, ref := range toRemove {
		rm := func() error {
			if st, ok := cs[ref.WorkKey]; ok && (st.ProjectID == "" || st.ProjectID == ref.ProjectID) {
				m.markCopiesRemoved([]buildproto.BuildCopyRef{ref})
			}
			if err := m.client.Remove(ctx, ref.ProjectID, ref.WorkKey); err != nil {
				m.log.Warn("could not remove orphaned build copy", "project_id", ref.ProjectID, "work_key", ref.WorkKey, "err", err)
			}
			return nil
		}
		if tbl != "" {
			_, _ = repo.WithCleanOwnerLock(tbl, copyLockPath(m.r.stateDir, ref.ProjectID, ref.WorkKey), rm)
		} else {
			_ = rm()
		}
	}

	for k, st := range cs {
		ref := buildproto.BuildCopyRef{ProjectID: st.ProjectID, WorkKey: k}
		if activeRefs[ref] || (onWorker[ref] && existing[k]) {
			continue
		}
		if tbl != "" && st.ProjectID != "" {
			busy, lockErr := repo.WithCleanOwnerLock(tbl, copyLockPath(m.r.stateDir, st.ProjectID, k), func() error {
				dropped = append(dropped, ref)
				return nil
			})
			if busy || lockErr != nil {
				continue
			}
		} else {
			dropped = append(dropped, ref)
		}
	}
	if len(dropped) > 0 {
		m.markCopiesRemoved(dropped)
	}
}

func (m *buildManager) runLoops(ctx context.Context) {
	if m == nil {
		return
	}
	if m.checkHealth(ctx) {
		m.reconcileCopies(ctx)
	}
	healthTick := time.NewTicker(30 * time.Second)
	defer healthTick.Stop()
	// A home whose removal failed, or whose folder went by age, is asked for again.
	homeTick := time.NewTicker(m.homeInterval)
	defer homeTick.Stop()
	for {
		select {
		case <-ctx.Done():
			m.cancelAll()
			m.wg.Wait()
			m.flushReports(context.Background())
			return
		case <-healthTick.C:
			prev := m.isReady()
			now := m.checkHealth(ctx)
			if !prev && now {
				m.reconcileCopies(ctx)
			}
			if prev != now {
				m.r.wakePoll()
			}
			// Retry any unsent buffered reports on each tick.
			m.flushReports(ctx)
		case <-m.reportWake:
			m.flushReports(ctx)
		case <-homeTick.C:
			m.sweepHomes(ctx)
		}
	}
}

func (m *buildManager) cancelAll() {
	nowMS := m.r.now().UnixMilli()
	m.mu.Lock()
	var stoppedReports []BuildReport
	for _, it := range m.waiting {
		it.canceled = true
		it.state = "stopped"
		it.endedAt = &nowMS
		it.result = buildproto.JobRPCResponse{OK: false, BuildID: it.id, State: "stopped", Error: "runner is stopping"}
		stoppedReports = append(stoppedReports, m.snapshotReportLocked(it, 0))
		select {
		case <-it.ready:
		default:
			close(it.ready)
		}
		it.closeDone()
	}
	m.waiting = nil
	active := make([]*buildQueueItem, 0, len(m.running))
	cancels := make([]context.CancelFunc, 0, len(m.running))
	for _, it := range m.running {
		it.canceled = true
		active = append(active, it)
		if it.cancelFn != nil {
			cancels = append(cancels, it.cancelFn)
		}
	}
	m.queueReportsLocked(stoppedReports...)
	m.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
	for _, it := range active {
		_ = m.client.Cancel(context.Background(), it.id)
	}
	m.stopAllBrowsers()
}

// registerJob opens a private per-job unix socket carrying an unguessable token.
func (m *buildManager) registerJob(ctx context.Context, job Job, workKey, jobDir string, pauseCB func(delta time.Duration)) (*buildJobReg, error) {
	buildsOn := m.buildsEnabled(job)
	artifactsOn := m.artifactsEnabled(job)
	ciOn := m.ciRunsEnabled(job)
	if !buildsOn && !artifactsOn && !ciOn {
		return nil, nil
	}
	if buildsOn {
		if err := buildproto.ValidateProjectID(buildHomeID(job)); err != nil {
			return nil, err
		}
	}
	var (
		copyLock      *repo.FileLock
		copyOwnerFile string
	)
	if buildsOn && m.r != nil && m.r.stateDir != "" && buildproto.ValidateWorkKey(workKey) == nil {
		fl, err := m.lockCopy(ctx, buildHomeID(job), workKey)
		if err != nil {
			return nil, err
		}
		copyLock = fl
		if p, err := writeCopyOwner(m.r.stateDir, buildHomeID(job), workKey); err != nil {
			repo.ReleaseOwnerLock(ownerTableLockPath(m.r.stateDir), copyLock)
			return nil, err
		} else {
			copyOwnerFile = p
		}
	}
	releaseCopy := func() {
		if copyOwnerFile != "" {
			removeCopyOwner(copyOwnerFile)
			copyOwnerFile = ""
		}
		if copyLock != nil && m.r != nil && m.r.stateDir != "" {
			repo.ReleaseOwnerLock(ownerTableLockPath(m.r.stateDir), copyLock)
			copyLock = nil
		}
	}
	tokBytes := make([]byte, 32)
	if _, err := rand.Read(tokBytes); err != nil {
		releaseCopy()
		return nil, err
	}
	token := hex.EncodeToString(tokBytes)
	outDir := filepath.Join(jobDir, "builds")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		releaseCopy()
		return nil, err
	}
	sockPath := filepath.Join(jobDir, "build.sock")
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		releaseCopy()
		return nil, err
	}
	_ = os.Chmod(sockPath, 0o600)
	regCtx, cancel := context.WithCancel(context.Background())
	reg := &buildJobReg{
		job:           job,
		jobDir:        jobDir,
		sockPath:      sockPath,
		token:         token,
		listener:      ln,
		ctx:           regCtx,
		cancel:        cancel,
		pauseCB:       pauseCB,
		outputDir:     outDir,
		workKey:       workKey,
		builds:        map[string]string{},
		items:         map[string]*buildQueueItem{},
		copyLock:      copyLock,
		copyOwnerPath: copyOwnerFile,
		refs:          1,
	}
	m.mu.Lock()
	m.jobs[job.ID] = reg
	m.mu.Unlock()
	go m.serveJob(reg)
	return reg, nil
}

func (m *buildManager) retainJobReg(reg *buildJobReg) {
	if reg == nil {
		return
	}
	reg.mu.Lock()
	reg.refs++
	reg.mu.Unlock()
}

func (m *buildManager) releaseJobReg(reg *buildJobReg) {
	if reg == nil {
		return
	}
	reg.mu.Lock()
	reg.refs--
	if reg.refs != 0 {
		reg.mu.Unlock()
		return
	}
	fl := reg.copyLock
	ownerPath := reg.copyOwnerPath
	reg.copyLock = nil
	reg.copyOwnerPath = ""
	reg.mu.Unlock()
	removeCopyOwner(ownerPath)
	if fl != nil && m != nil && m.r != nil && m.r.stateDir != "" {
		repo.ReleaseOwnerLock(ownerTableLockPath(m.r.stateDir), fl)
	}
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
			it.result = buildproto.JobRPCResponse{OK: false, BuildID: it.id, State: "stopped", Error: "job stopped while waiting for a build place"}
			stoppedReports = append(stoppedReports, m.snapshotReportLocked(it, 0))
			select {
			case <-it.ready:
			default:
				close(it.ready)
			}
			it.closeDone()
			continue
		}
		kept = append(kept, it)
	}
	m.waiting = kept
	var cancelRun []*buildQueueItem
	var cancels []context.CancelFunc
	for _, it := range m.running {
		if it.reg == reg {
			it.canceled = true
			cancelRun = append(cancelRun, it)
			if it.cancelFn != nil {
				cancels = append(cancels, it.cancelFn)
			}
		}
	}
	m.queueReportsLocked(stoppedReports...)
	m.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
	for _, it := range cancelRun {
		_ = m.client.Cancel(context.Background(), it.id)
	}
	m.cleanupBrowserForJob(reg)
	m.releaseJobReg(reg)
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
			maxResp := buildproto.MaxFrameBytes
			if req.Method == "browser_look" {
				maxResp = buildproto.MaxBrowserRPCBytes
			}
			if err := buildproto.WriteFrameLimit(c, resp, maxResp); errors.Is(err, buildproto.ErrFrameTooLarge) {
				_ = buildproto.WriteFrameLimit(c, buildproto.JobRPCResponse{OK: false, Error: "response exceeds protocol frame limit"}, maxResp)
			}
		}(conn)
	}
}

func (m *buildManager) handleJobRPC(reg *buildJobReg, req buildproto.JobRPCRequest) buildproto.JobRPCResponse {
	switch req.Method {
	case "build_queue":
		return m.queueSnapshot()
	case "build_output":
		return m.readOutput(reg, req.BuildID, req.From, req.Lines)
	case "build_wait":
		return m.waitForBuild(reg, req.BuildID, req.WaitSeconds)
	case "run_build":
		return m.runBuildForJob(reg, req.Command, req.TimeoutMinutes, req.WaitSeconds)
	case "start_app":
		return m.startAppForJob(reg, req.Command, req.Port, req.TimeoutSeconds)
	case "stop_app":
		return m.stopAppForJob(reg)
	case "browser_open":
		return m.browserOpenForJob(reg, req.URL, req.Width, req.Height, req.Theme)
	case "browser_act":
		return m.browserActForJob(reg, req.Steps)
	case "browser_look":
		return m.browserLookForJob(reg, req.FullPage, req.Selector, req.Format)
	case "browser_read":
		return m.browserReadForJob(reg, req.ReadMode)
	case "browser_show":
		return m.browserShowForJob(reg, req.Shots, req.Text)
	case "ci_artifact":
		return m.artifactForJob(reg, req)
	default:
		return buildproto.JobRPCResponse{OK: false, Error: "unknown method"}
	}
}

func formatBuildWaitReason(reason string) string {
	switch reason {
	case buildproto.WaitCleaningDisk:
		return "waits until the builder has cleaned its disk"
	case buildproto.WaitRemovingCopy:
		return "waits until the builder has removed the old build copy"
	default:
		return ""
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
			WaitReason: it.waitReason,
			Message:    formatBuildWaitReason(it.waitReason),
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
	it := reg.items[buildID]
	isApp := reg.app != nil && reg.app.id == buildID
	reg.mu.Unlock()
	if !ok {
		return buildproto.JobRPCResponse{OK: false, Error: "build not found for this job"}
	}
	if isApp {
		m.touchAppIdle(reg)
	}
	var (
		state      string
		waitReason string
		exitCode   *int
		durationMS int64
		timedOut   bool
		stillRun   bool
	)
	if it != nil {
		m.mu.Lock()
		state = it.state
		stillRun = state == "waiting" || state == "running"
		if stillRun {
			waitReason = it.waitReason
		}
		if it.exitCode != nil {
			ec := *it.exitCode
			exitCode = &ec
		}
		durationMS = it.result.DurationMS
		timedOut = it.result.TimedOut
		m.mu.Unlock()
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
	waitText := ""
	if stillRun {
		waitText = formatBuildWaitReason(waitReason)
	}
	if waitText == "" {
		waitReason = ""
	}
	f, err := os.Open(p)
	if err != nil {
		if stillRun {
			msg := "build has not written output yet; call build_wait or build_output again"
			if waitText != "" {
				msg = waitText + "; call build_wait or build_output again"
			}
			return buildproto.JobRPCResponse{
				OK:           true,
				BuildID:      buildID,
				State:        state,
				StillRunning: true,
				WaitReason:   waitReason,
				From:         from,
				Lines:        []string{},
				Message:      msg,
			}
		}
		return buildproto.JobRPCResponse{OK: false, Error: "output file unavailable"}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	total := 0
	rawBytes := 0
	truncated := false
	var out []string
	for sc.Scan() {
		total++
		if total < from || len(out) >= lines || truncated {
			continue
		}
		line := sc.Text()
		if rawBytes+len(line)+1 > maxOutputSliceBytes {
			if len(out) == 0 {
				line = cutBytesUTF8(line, maxOutputSliceBytes)
				out = append(out, line)
				rawBytes += len(line)
			}
			truncated = true
			continue
		}
		out = append(out, line)
		rawBytes += len(line) + 1
	}
	if out == nil {
		out = []string{}
	}
	resp := buildproto.JobRPCResponse{
		OK:           true,
		BuildID:      buildID,
		State:        state,
		StillRunning: stillRun,
		WaitReason:   waitReason,
		ExitCode:     exitCode,
		DurationMS:   durationMS,
		TimedOut:     timedOut,
		From:         from,
		TotalLines:   total,
		Lines:        out,
		Truncated:    truncated,
	}
	// Guarantee the serialized JSON frame never exceeds buildproto.MaxFrameBytes,
	// even with heavy JSON escaping (e.g. ANSI control codes or quotes).
	for {
		if truncated && from+len(resp.Lines) <= total {
			resp.NextFrom = from + len(resp.Lines)
			resp.Message = fmt.Sprintf("output capped to fit protocol frame; call build_output with id=%s and from=%d to read on", buildID, resp.NextFrom)
		} else if !truncated && from+len(resp.Lines) <= total {
			resp.NextFrom = from + len(resp.Lines)
			resp.Message = ""
		} else if truncated {
			resp.Message = "line was truncated to fit protocol frame"
		} else {
			resp.Message = ""
		}
		if waitText != "" {
			if resp.Message != "" {
				resp.Message = waitText + "; " + resp.Message
			} else {
				resp.Message = waitText + "; call build_wait or build_output again"
			}
		}
		b, mErr := json.Marshal(resp)
		if mErr == nil && len(b) <= maxOutputFrameBytes {
			break
		}
		truncated = true
		resp.Truncated = true
		if len(resp.Lines) > 1 {
			resp.Lines = resp.Lines[:len(resp.Lines)-1]
			continue
		}
		if len(resp.Lines) == 1 && len(resp.Lines[0]) > 256 {
			resp.Lines[0] = cutBytesUTF8(resp.Lines[0], len(resp.Lines[0])/2)
			continue
		}
		resp.Lines = []string{}
		resp.NextFrom = from
		resp.Message = "output line exceeded protocol frame limit"
		break
	}
	return resp
}

func clampWaitSec(waitSec int) int {
	if waitSec <= 0 {
		return defaultBuildWaitSec
	}
	if waitSec > maxBuildWaitSec {
		return maxBuildWaitSec
	}
	return waitSec
}

func (m *buildManager) runBuildForJob(reg *buildJobReg, command string, timeoutMinutes, waitSeconds int) buildproto.JobRPCResponse {
	command = strings.TrimSpace(command)
	if command == "" || len(command) > buildproto.MaxCommandBytes {
		return buildproto.JobRPCResponse{OK: false, Error: "command must be 1 to 16384 bytes"}
	}
	if !m.buildsEnabled(reg.job) {
		if reg.job.Reason == "review" {
			return buildproto.JobRPCResponse{OK: false, Error: "no builder is available right now; continue the review by reading"}
		}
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
	if reg.job.Reason == "review" {
		const maxWaitingReviews = buildproto.MaxQueueWaiting / 2
		reviewWaiting := 0
		for _, w := range m.waiting {
			if w.reg.job.Reason == "review" {
				reviewWaiting++
			}
		}
		if reviewWaiting >= maxWaitingReviews || len(m.waiting) >= buildproto.MaxQueueWaiting-1 {
			m.mu.Unlock()
			return buildproto.JobRPCResponse{OK: false, Error: "build queue is busy with code builds; continue the review by reading"}
		}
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
		done:       make(chan struct{}),
		outputPath: outPath,
	}
	reg.mu.Lock()
	reg.builds[id] = outPath
	reg.items[id] = it
	reg.mu.Unlock()

	m.waiting = append(m.waiting, it)
	m.sortWaitingLocked()
	pos := m.positionLocked(it.id)
	m.queueReportsLocked(m.snapshotReportLocked(it, pos))
	m.dispatchLocked()
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.runItem(it, projMin, timeoutMinutes)
	}()

	return m.waitForResult(reg, it, waitSeconds)
}

func (m *buildManager) waitForBuild(reg *buildJobReg, buildID string, waitSeconds int) buildproto.JobRPCResponse {
	reg.mu.Lock()
	it := reg.items[buildID]
	reg.mu.Unlock()
	if it == nil {
		return buildproto.JobRPCResponse{OK: false, Error: "build not found for this job"}
	}
	return m.waitForResult(reg, it, waitSeconds)
}

func (m *buildManager) waitForResult(reg *buildJobReg, it *buildQueueItem, waitSeconds int) buildproto.JobRPCResponse {
	waitSec := clampWaitSec(waitSeconds)
	timer := time.NewTimer(time.Duration(waitSec) * time.Second)
	defer timer.Stop()
	select {
	case <-it.done:
		m.mu.Lock()
		res := it.result
		m.mu.Unlock()
		return res
	case <-reg.ctx.Done():
		return buildproto.JobRPCResponse{OK: false, BuildID: it.id, State: "stopped", Error: "job stopped while build was active"}
	case <-timer.C:
		m.mu.Lock()
		select {
		case <-it.done:
			res := it.result
			m.mu.Unlock()
			return res
		default:
		}
		state := it.state
		waitReason := it.waitReason
		pos := m.positionLocked(it.id)
		m.mu.Unlock()
		waitText := formatBuildWaitReason(waitReason)
		if waitText == "" {
			waitReason = ""
		}
		msg := fmt.Sprintf("build is still %s after %ds; do NOT call run_build again for this command—call build_wait with id=%s or build_output to inspect progress", state, waitSec, it.id)
		if waitText != "" {
			msg = fmt.Sprintf("build %s after %ds; do NOT call run_build again for this command—call build_wait with id=%s or build_output to inspect progress", waitText, waitSec, it.id)
		}
		return buildproto.JobRPCResponse{
			OK:           true,
			BuildID:      it.id,
			State:        state,
			Position:     pos,
			StillRunning: true,
			WaitReason:   waitReason,
			Message:      msg,
		}
	}
}

func (m *buildManager) runItem(it *buildQueueItem, projMin, timeoutMinutes int) {
	m.retainJobReg(it.reg)
	defer m.releaseJobReg(it.reg)

	waitStart := m.r.now()
	if !m.waitForPlace(it, it.reg.ctx.Done()) {
		return
	}
	waitDur := max(m.r.now().Sub(waitStart), 0)
	if it.reg.pauseCB != nil {
		// Pause deadline during queue wait, capped at one project build limit per build.
		it.reg.pauseCB(min(waitDur, time.Duration(projMin)*time.Minute))
	}

	// Execute on the isolated build worker.
	runStart := m.r.now()
	resp := m.execOnWorker(it)
	runDur := max(m.r.now().Sub(runStart), 0)
	if it.reg.pauseCB != nil {
		it.reg.pauseCB(min(runDur, time.Duration(timeoutMinutes)*time.Minute))
	}

	m.mu.Lock()
	it.result = resp
	m.mu.Unlock()
	it.closeDone()
}

// waitForPlace waits until it is dispatched into m.running or canceled.
// If canceled races with dispatchLocked placing it into m.running, it releases
// the running slot and dispatches the next eligible waiter so no place leaks.
// While waiting and local capacity is below m.places, it retries acquiring a
// shared build slot released by another runner process.
func (m *buildManager) waitForPlace(it *buildQueueItem, ctxDone <-chan struct{}) bool {
	ticker := time.NewTicker(m.retryInterval())
	defer ticker.Stop()
	for {
		select {
		case <-it.ready:
			m.mu.Lock()
			canceled := it.canceled
			if canceled {
				m.releaseCanceledItemLocked(it, "build canceled while waiting for a place")
				m.mu.Unlock()
				it.closeDone()
				return false
			}
			m.mu.Unlock()
			return true
		case <-ctxDone:
			m.mu.Lock()
			m.releaseCanceledItemLocked(it, "job stopped while waiting for a build place")
			m.mu.Unlock()
			it.closeDone()
			return false
		case <-ticker.C:
			m.mu.Lock()
			if !it.canceled && len(m.running) < m.places && len(m.waiting) > 0 {
				m.dispatchLocked()
			}
			m.mu.Unlock()
		}
	}
}

func (m *buildManager) releaseCanceledItemLocked(it *buildQueueItem, reason string) {
	changed := false
	for i, w := range m.waiting {
		if w == it {
			m.waiting = append(m.waiting[:i], m.waiting[i+1:]...)
			changed = true
			break
		}
	}
	if _, inRun := m.running[it.id]; inRun {
		delete(m.running, it.id)
		changed = true
	}
	if it.slotLock != nil {
		it.slotLock.Unlock()
		it.slotLock = nil
		changed = true
	}
	it.canceled = true
	if it.endedAt == nil {
		nowMS := m.r.now().UnixMilli()
		it.state = "stopped"
		it.endedAt = &nowMS
		it.result = buildproto.JobRPCResponse{OK: false, BuildID: it.id, State: "stopped", Error: reason}
		m.queueReportsLocked(m.snapshotReportLocked(it, 0))
	}
	if changed {
		m.dispatchLocked()
	}
}

// sortWaitingLocked puts non-review builds ahead of review builds, ordering within
// each project by order_builds task IDs (then age) while preserving cross-project
// slots strictly by age (transitive merge).
func (m *buildManager) sortWaitingLocked() {
	if len(m.waiting) <= 1 {
		return
	}
	var coders, reviews []*buildQueueItem
	for _, it := range m.waiting {
		if it.reg.job.Reason == "review" {
			reviews = append(reviews, it)
		} else {
			coders = append(coders, it)
		}
	}
	m.sortWaitingGroupLocked(coders)
	m.sortWaitingGroupLocked(reviews)
	m.waiting = append(append(m.waiting[:0], coders...), reviews...)
}

func (m *buildManager) sortWaitingGroupLocked(group []*buildQueueItem) {
	if len(group) <= 1 {
		return
	}
	byAge := make([]*buildQueueItem, len(group))
	copy(byAge, group)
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
		group[i] = byProj[pk][idx]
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

func (m *buildManager) workKeyRunningLocked(workKey string) bool {
	for _, r := range m.running {
		if r.reg.workKey == workKey {
			return true
		}
	}
	return false
}

// dispatchLocked starts eligible waiting builds up to m.places across all
// runner processes sharing this folder, keeping at most one running build per
// work key so parallel calls never share the same build copy.
func (m *buildManager) dispatchLocked() {
	m.sortWaitingLocked()
	if len(m.running) >= m.places || len(m.waiting) == 0 {
		return
	}
	pool := m.getBuildSlots()
	remaining := m.waiting[:0]
	slotsFull := false
	for _, it := range m.waiting {
		workKey := it.reg.workKey
		if slotsFull || len(m.running) >= m.places || m.workKeyRunningLocked(workKey) {
			remaining = append(remaining, it)
			continue
		}
		var sl *repo.FileLock
		if pool != nil {
			var ok bool
			sl, _, ok = pool.tryAcquire(m.places)
			if !ok {
				slotsFull = true
				remaining = append(remaining, it)
				continue
			}
		}
		nowMS := m.r.now().UnixMilli()
		it.state = "running"
		it.startedAt = &nowMS
		it.slotLock = sl
		m.running[it.id] = it
		m.queueReportsLocked(m.snapshotReportLocked(it, 0))
		close(it.ready)
	}
	m.waiting = remaining
}

func (m *buildManager) dropCopyState(workKey string) {
	m.updateCopyStates(func(cs map[string]buildCopyState) bool {
		if _, ok := cs[workKey]; !ok {
			return false
		}
		delete(cs, workKey)
		return true
	})
}

func (m *buildManager) execOnWorker(it *buildQueueItem) buildproto.JobRPCResponse {
	projectID := buildHomeID(it.reg.job)
	if err := buildproto.ValidateProjectID(projectID); err != nil {
		return m.finishItem(it, "failed", nil, 0, false, err.Error(), nil, nil)
	}
	workKey := it.reg.workKey
	repoName := it.reg.job.Repo.Name

	runCtx, cancel := context.WithTimeout(it.reg.ctx, buildproto.StartWait(it.timeoutSec)+time.Duration(it.timeoutSec+30)*time.Second)
	m.mu.Lock()
	it.cancelFn = cancel
	alreadyCanceled := it.canceled
	m.knownProjects[workKey] = projectID
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		it.cancelFn = nil
		sl := it.slotLock
		it.slotLock = nil
		delete(m.running, it.id)
		sl.Unlock()
		m.dispatchLocked()
		m.mu.Unlock()
	}()

	if alreadyCanceled {
		return m.finishItem(it, "stopped", nil, 0, false, "build canceled", nil, nil)
	}

	// Snapshot runner worktree with bare repo + persistent per-worktree index.
	_, entries, err := m.r.repo.SnapshotWorktree(runCtx, repoName, workKey)
	if err != nil {
		return m.finishItem(it, "failed", nil, 0, false, "snapshot failed: "+err.Error(), nil, nil)
	}

	isReview := it.reg.job.Reason == "review"
	prev, hasPrev := m.getCopyState(workKey)
	// A copy cached under a different project ID cannot be reused for deltas.
	if hasPrev && prev.ProjectID != projectID {
		prev = buildCopyState{}
		hasPrev = false
	}

	setupCmd := it.reg.job.Project.BuildSetup
	setupHash := repo.ComputeSetupHash(setupCmd, entries)
	runSetup := setupCmd != "" && (!hasPrev || prev.SetupHash != setupHash)

	// Review runs skip sync-back, so always full-sync to discard edits from
	// earlier runs while keeping SetupHash so build_setup does not re-run.
	toSend, deleted, full := diffSnapshots(entries, prev.Entries, !hasPrev || isReview)
	outFile, err := os.OpenFile(it.outputPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return m.finishItem(it, "failed", nil, 0, false, "cannot open build log: "+err.Error(), nil, nil)
	}
	defer outFile.Close()

	var (
		outBytes   int
		truncated  bool
		allTail    tailCollector
		proxyURL   string
		proxyPass  string
		proxyBound bool
	)
	onOut := func(chunk []byte) {
		if proxyPass != "" {
			chunk = bytes.ReplaceAll(chunk, []byte(proxyPass), []byte("[redacted]"))
		}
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

	proj := it.reg.job.Project
	if proj.BuildNetList && (m.proxyClient == nil || m.proxyAddr == "") {
		return m.finishItem(it, "failed", nil, 0, false, "build proxy is not configured; cannot enforce project build address list", nil, nil)
	}
	if m.proxyClient != nil && m.proxyAddr != "" {
		user, pass, credErr := buildproxy.NewCredentials()
		if credErr != nil {
			return m.finishItem(it, "failed", nil, 0, false, "build proxy credentials: "+credErr.Error(), nil, nil)
		}
		regErr := m.proxyClient.Register(runCtx, buildproxy.RegisterRequest{
			ID:       it.id,
			User:     user,
			Pass:     pass,
			AllowAll: !proj.BuildNetList,
			Hosts:    proj.BuildNetHosts,
			TTLSec:   it.timeoutSec + 120,
		})
		if regErr != nil {
			if proj.BuildNetList {
				return m.finishItem(it, "failed", nil, 0, false, "build proxy unavailable: "+regErr.Error(), nil, nil)
			}
			// When proxyAddr is explicitly configured (compose.yaml internal network),
			// fail clearly instead of letting the build hang with no route out.
			return m.finishItem(it, "failed", nil, 0, false, "build proxy unavailable: "+regErr.Error(), nil, nil)
		}
		proxyURL = buildproxy.ProxyURL(m.proxyAddr, user, pass)
		proxyPass = pass
		proxyBound = true
	}
	releaseProxy := func() []string {
		if !proxyBound {
			return nil
		}
		proxyBound = false
		uCtx, uCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer uCancel()
		blocked, _ := m.proxyClient.Unregister(uCtx, it.id)
		return blocked
	}
	defer func() {
		releaseProxy()
	}()

	setWait := func(reason string) {
		m.mu.Lock()
		it.waitReason = reason
		hook := m.onWaitChange
		m.mu.Unlock()
		if hook != nil {
			hook(it.id, reason)
		}
	}
	defer setWait("")

	limits := m.workerLimits()
	wRes, err := m.client.RunBuild(runCtx, m.r.repo, workerRunParams{
		ID:           it.id,
		ProjectID:    projectID,
		WorkKey:      workKey,
		RepoName:     repoName,
		Command:      it.command,
		Env:          proj.BuildEnv,
		TimeoutSec:   it.timeoutSec,
		SetupCmd:     setupCmd,
		RunSetup:     runSetup,
		FullSync:     full,
		IsolateCopy:  isReview,
		SkipSyncBack: isReview,
		ProxyURL:     proxyURL,
		Limits:       limits,
		ToSend:       toSend,
		Deleted:      deleted,
		PreEntries:   entries,
		OnOutput:     onOut,
		OnWait:       setWait,
	})
	if err == nil && wRes.NeedFull {
		m.dropCopyState(workKey)
		if m.r != nil && m.r.repo != nil {
			m.r.repo.RemoveSnapshotIndex(repoName, workKey)
		}
		prev = buildCopyState{}
		hasPrev = false
		toSend, deleted, full = diffSnapshots(entries, nil, true)
		runSetup = setupCmd != ""
		wRes, err = m.client.RunBuild(runCtx, m.r.repo, workerRunParams{
			ID:           it.id,
			ProjectID:    projectID,
			WorkKey:      workKey,
			RepoName:     repoName,
			Command:      it.command,
			Env:          proj.BuildEnv,
			TimeoutSec:   it.timeoutSec,
			SetupCmd:     setupCmd,
			RunSetup:     runSetup,
			FullSync:     full,
			IsolateCopy:  isReview,
			SkipSyncBack: isReview,
			ProxyURL:     proxyURL,
			Limits:       limits,
			ToSend:       toSend,
			Deleted:      deleted,
			PreEntries:   entries,
			OnOutput:     onOut,
			OnWait:       setWait,
		})
		if err == nil && wRes.NeedFull {
			for _, h := range releaseProxy() {
				onOut([]byte("\n" + buildproxy.FormatRefused(h) + "\n"))
			}
			m.dropCopyState(workKey)
			return m.finishItem(it, "failed", nil, 0, false, "build copy missing on builder after full sync", &allTail, nil)
		}
	}
	for _, h := range releaseProxy() {
		onOut([]byte("\n" + buildproxy.FormatRefused(h) + "\n"))
	}
	m.mu.Lock()
	itCanceled := it.canceled
	m.mu.Unlock()
	if err != nil {
		m.dropCopyState(workKey)
		state := "failed"
		if itCanceled || errors.Is(it.reg.ctx.Err(), context.Canceled) {
			state = "stopped"
		}
		return m.finishItem(it, state, nil, 0, false, err.Error(), &allTail, nil)
	}

	if wRes.Canceled || itCanceled || wRes.SyncErr != "" {
		// Worker state is unknown after error, cancel, or failed sync-back; force full sync next time.
		m.dropCopyState(workKey)
	} else {
		// Build the next copy state strictly from what was actually sent and received.
		nextEntries := map[string]repo.TreeEntry{}
		if !full && prev.Entries != nil {
			for k, v := range prev.Entries {
				nextEntries[k] = v
			}
		}
		for _, rel := range wRes.SentDeletes {
			delete(nextEntries, rel)
		}
		for _, ref := range wRes.SentFiles {
			nextEntries[ref.Path] = ref.Entry
		}
		for rel, ent := range wRes.AppliedFiles {
			nextEntries[rel] = ent
		}
		for _, rel := range wRes.AppliedDeletes {
			delete(nextEntries, rel)
		}
		for _, rel := range wRes.DroppedBack {
			delete(nextEntries, rel)
		}
		savedHash := prev.SetupHash
		if full && !isReview {
			savedHash = ""
		}
		if wRes.SetupRan && !wRes.SetupOK {
			savedHash = ""
		} else if (wRes.SetupRan && wRes.SetupOK) || setupCmd == "" {
			savedHash = setupHash
		}
		m.setCopyState(workKey, buildCopyState{ProjectID: projectID, Entries: nextEntries, SetupHash: savedHash, RepoName: repoName})
	}

	var kept []string
	if len(wRes.Conflicts) > 0 {
		sort.Strings(wRes.Conflicts)
		kept = wRes.Conflicts
		if len(kept) > 100 {
			kept = kept[:100]
		}
		onOut([]byte("\n[sync kept local edits] " + strings.Join(kept, ", ") + "\n"))
	}
	if wRes.SyncErr != "" {
		onOut([]byte("\n[sync warning] " + wRes.SyncErr + "\n"))
	}
	state := "done"
	switch {
	case wRes.Canceled || itCanceled:
		state = "stopped"
	case wRes.TimedOut:
		state = "time"
	case wRes.ExitCode != 0:
		state = "failed"
	}
	exitCode := wRes.ExitCode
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
		KeptFiles:  kept,
	}
}

func (m *buildManager) finishItem(it *buildQueueItem, state string, exitCode *int, dur int64, timedOut bool, errMsg string, tail *tailCollector, kept []string) buildproto.JobRPCResponse {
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
		KeptFiles:  kept,
	}
}

func (m *buildManager) recordDone(it *buildQueueItem, state string, exitCode *int) string {
	nowMS := m.r.now().UnixMilli()
	m.mu.Lock()
	it.state = state
	it.waitReason = ""
	it.endedAt = &nowMS
	it.exitCode = exitCode
	m.queueReportsLocked(m.snapshotReportLocked(it, 0))
	m.mu.Unlock()
	return state
}

func (m *buildManager) snapshotReportLocked(it *buildQueueItem, pos int) BuildReport {
	return BuildReport{
		ID:        it.id,
		JobID:     it.reg.job.ID,
		IssueID:   it.reg.job.Issue.ID,
		Command:   cutRunesUTF8(it.command, 500),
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
	m.reportBuf = append(m.reportBuf, reps...)
	if len(m.reportBuf) > maxBuildReportBuf {
		m.reportBuf = m.reportBuf[len(m.reportBuf)-maxBuildReportBuf:]
	}
	select {
	case m.reportWake <- struct{}{}:
	default:
	}
}

func (m *buildManager) flushReports(ctx context.Context) {
	if m.r != nil && m.r.isProxyBlocked() {
		return
	}
	m.flushReportsWith(ctx, m.r.client.ReportBuilds)
}

func (m *buildManager) flushReportsWith(ctx context.Context, send func(context.Context, []BuildReport) error) {
	m.mu.Lock()
	if len(m.reportBuf) == 0 {
		m.mu.Unlock()
		return
	}
	batch := make([]BuildReport, len(m.reportBuf))
	copy(batch, m.reportBuf)
	m.reportBuf = m.reportBuf[:0]
	m.mu.Unlock()

	for i := 0; i < len(batch); i += maxBuildReportBatch {
		end := min(i+maxBuildReportBatch, len(batch))
		chunk := batch[i:end]
		if err := send(ctx, chunk); err != nil {
			m.log.Warn("could not report builds to server", "count", len(chunk), "err", err)
			if isPermanentClientError(err) {
				// Permanent 4xx refusal: never retry the rejected chunk unchanged.
				continue
			}
			// Keep the failed chunk and remaining unsent chunks ahead of newly queued reports.
			unsent := batch[i:]
			m.mu.Lock()
			combined := make([]BuildReport, 0, len(unsent)+len(m.reportBuf))
			combined = append(combined, unsent...)
			combined = append(combined, m.reportBuf...)
			if len(combined) > maxBuildReportBuf {
				combined = combined[len(combined)-maxBuildReportBuf:]
			}
			m.reportBuf = combined
			m.mu.Unlock()
			return
		}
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

func cutRunesUTF8(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i]
		}
		n++
	}
	return s
}

func cutBytesUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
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

package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	randv2 "math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
	"github.com/emresimseeek/kura/internal/update"
)

// Options configures a Runner. Zero fields use safe defaults.
type Options struct {
	Dir                     string
	Config                  Config
	Version                 string
	Programs                map[string]program.Program
	Log                     *slog.Logger
	Client                  *Client
	Now                     func() time.Time
	Sleep                   func(ctx context.Context, d time.Duration) error
	Jitter                  func(d time.Duration) time.Duration
	InitialBackoff          time.Duration
	MaxBackoff              time.Duration
	StepFlushDelay          time.Duration
	TextFlushDelay          time.Duration
	StopGrace               time.Duration
	ShutdownFlushTimeout    time.Duration
	PollWakeMinInterval     time.Duration
	IdlePollPause           time.Duration
	MissingProgramInterval  time.Duration
	SignedInProgramInterval time.Duration
	SignedOutWatchInterval  time.Duration
	SignedOutProbeInterval  time.Duration
	SpoolBytes              int
	SpoolSteps              int
	MinDiskFreeBytes        uint64
	DiskSpace               func(path string) (freeBytes, totalBytes uint64, err error)
	BrainTurnMinDuration    time.Duration
	BrainTurnTimeout        time.Duration
	BrainTurnMinRemaining   time.Duration
	QueuedInputTimeout      time.Duration
	CheckUpdate             func(serverURL, version string)
	CheckRestart            func(version string) (string, bool)
	VerifyBinary            func(ctx context.Context, wantVersion string) bool
	WillRestart             func() bool
	InContainer             func() bool
	CheckSandbox            func(ctx context.Context) program.SandboxProbe
	UpdateCheckInterval     time.Duration
	RecoverInterval         time.Duration
	SleepCheckInterval      time.Duration
	SleepGapThreshold       time.Duration
}

type pendingEnd struct {
	mu      sync.Mutex
	jobID   string
	attempt int
	state   jobState
	spool   *stepSpool
}

type cleanLockPair struct {
	issue *repo.FileLock
	wt    *repo.FileLock
}

// Runner connects outward to Kura, supervises jobs, and manages repositories and disk space.
type Runner struct {
	opts   Options
	cfg    Config
	client *Client
	repo   *repo.Manager
	builds *buildManager
	log    *slog.Logger
	// worktreeActions holds the IDs of the discard and push actions at work.
	worktreeActions  sync.Map
	worktreeCloneURL func(repoName string) string
	// gitActions holds the IDs of program-free follow actions currently running.
	gitActions sync.Map
	instance   string

	reposDir string
	workDir  string
	jobsDir  string
	syncDir  string
	stateDir string

	programs          map[string]program.Program
	progMu            sync.RWMutex
	programStatuses   map[string]program.Status
	authStamps        map[string]string
	authRecheck       map[string]bool // used only by programRefreshLoop
	programsCheckedAt atomic.Int64
	progChecking      atomic.Bool
	progCheckPending  atomic.Bool
	hostnameBlocked   atomic.Bool
	progWake          chan struct{}
	diskUsedBytes     atomic.Int64
	diskCheckedAt     atomic.Int64
	diskFreeBytes     atomic.Int64
	diskTotalBytes    atomic.Int64
	diskSpaceOK       atomic.Bool
	diskLow           atomic.Bool
	diskLowCleanAt    atomic.Int64
	gcRunning         atomic.Bool
	cleanNowRunning   atomic.Bool

	diskSettingsMu    sync.Mutex
	diskSettings      diskSettingsState
	diskSettingsDirty bool
	repoGCMu          sync.Mutex
	repoGC            map[string]int64
	codexShareDir     string
	codexBinDir       string

	mu             sync.Mutex
	maxJobs        int
	paused         bool
	active         map[string]*runningJob
	pendingStart   map[string]int
	pendingEnds    map[string]*pendingEnd
	orphanFlush    map[string]*pendingEnd
	worktrees      map[string]worktreeRecord
	shuttingDown   bool
	replaced       bool
	finishing      bool
	finishExpired  bool
	finishDone     bool
	finishDeadline time.Time
	finishTimer    *time.Timer
	noFinishing    atomic.Bool
	noFinishLog    atomic.Bool
	auxOps         atomic.Int64
	proxyBlocked   atomic.Bool
	runCtx         context.Context
	stopRoot       context.CancelFunc

	pollMu       sync.Mutex
	pollCancel   context.CancelFunc
	pollWakeDue  bool
	pollWakeTime time.Time
	pollTimer    *time.Timer

	wtMu            sync.Mutex
	inUseIssues     map[string]string
	inUseWorktrees  map[string]string
	inUseGitActions map[string]string
	cleaningIssues  map[string]chan struct{}

	ownerMu        sync.Mutex
	procLock       *repo.FileLock
	ownedJobs      map[string]*repo.FileLock
	ownedIssues    map[string]*repo.FileLock
	ownedWorktrees map[string]*repo.FileLock
	cleanLocks     map[string]cleanLockPair

	updateCheckedAt time.Time
	recoverStateAt  time.Time
	restartLogged   string
	restartBad      string
	restartDue      bool
	restartVersion  string

	jobsWG sync.WaitGroup
}

// New builds a Runner ready for Run.
func New(opts Options) (*Runner, error) {
	if opts.Dir == "" {
		return nil, errors.New("runner directory is required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Sleep == nil {
		opts.Sleep = defaultSleep
	}
	if opts.Jitter == nil {
		opts.Jitter = defaultJitter
	}
	if opts.InitialBackoff <= 0 {
		opts.InitialBackoff = time.Second
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = 30 * time.Second
	}
	if opts.StepFlushDelay <= 0 {
		opts.StepFlushDelay = 500 * time.Millisecond
	}
	if opts.TextFlushDelay <= 0 {
		opts.TextFlushDelay = defaultTextFlushDelay
	}
	if opts.StopGrace <= 0 {
		opts.StopGrace = 10 * time.Second
	}
	if opts.ShutdownFlushTimeout <= 0 {
		opts.ShutdownFlushTimeout = 5 * time.Second
	}
	if opts.PollWakeMinInterval <= 0 {
		opts.PollWakeMinInterval = time.Second
	}
	if opts.IdlePollPause <= 0 {
		opts.IdlePollPause = time.Second
	}
	if opts.MissingProgramInterval <= 0 {
		opts.MissingProgramInterval = 10 * time.Minute
	}
	if opts.SignedInProgramInterval <= 0 {
		opts.SignedInProgramInterval = 6 * time.Hour
	}
	if opts.SignedOutWatchInterval <= 0 {
		opts.SignedOutWatchInterval = 3 * time.Second
	}
	if opts.SignedOutProbeInterval <= 0 {
		opts.SignedOutProbeInterval = 15 * time.Second
	}
	if opts.SpoolBytes <= 0 {
		opts.SpoolBytes = defaultSpoolBytes
	}
	if opts.SpoolSteps <= 0 {
		opts.SpoolSteps = defaultSpoolSteps
	}
	if opts.DiskSpace == nil {
		opts.DiskSpace = diskSpaceBytes
	}
	if opts.BrainTurnMinDuration <= 0 {
		opts.BrainTurnMinDuration = defaultBrainTurnMinDuration
	}
	if opts.BrainTurnTimeout <= 0 {
		opts.BrainTurnTimeout = defaultBrainTurnTimeout
	}
	if opts.BrainTurnMinRemaining <= 0 {
		opts.BrainTurnMinRemaining = defaultBrainTurnMinRemaining
	}
	if opts.QueuedInputTimeout <= 0 {
		opts.QueuedInputTimeout = defaultQueuedInputTimeout
	}
	if opts.UpdateCheckInterval <= 0 {
		opts.UpdateCheckInterval = time.Hour
	}
	if opts.RecoverInterval <= 0 {
		opts.RecoverInterval = defaultRecoverInterval
	}
	if opts.WillRestart == nil {
		opts.WillRestart = defaultWillRestart
	}
	if opts.InContainer == nil {
		opts.InContainer = update.InContainer
	}
	if opts.CheckSandbox == nil {
		opts.CheckSandbox = program.CheckSandbox
	}
	if opts.SleepCheckInterval <= 0 {
		opts.SleepCheckInterval = defaultSleepCheckInterval
	}
	if opts.SleepGapThreshold <= 0 {
		opts.SleepGapThreshold = defaultSleepGapThreshold
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	if opts.Programs == nil {
		opts.Programs = map[string]program.Program{}
	}

	client := opts.Client
	if client == nil {
		var err error
		client, err = NewClient(opts.Config.ServerURL, opts.Config.Token, opts.Version)
		if err != nil {
			return nil, err
		}
	}

	reposDir := filepath.Join(opts.Dir, "repos")
	workDir := filepath.Join(opts.Dir, "work")
	jobsDir := filepath.Join(opts.Dir, "jobs")
	syncDir := filepath.Join(opts.Dir, "sync")
	stateDir := filepath.Join(opts.Dir, "state")
	for _, d := range []string{opts.Dir, reposDir, workDir, jobsDir, syncDir, stateDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}

	rm, err := repo.NewManager(reposDir, workDir, syncDir)
	if err != nil {
		return nil, err
	}
	if err := rm.SetStateDir(stateDir); err != nil {
		return nil, err
	}

	var rawID [16]byte
	if _, err := rand.Read(rawID[:]); err != nil {
		return nil, err
	}
	instance := hex.EncodeToString(rawID[:])
	rm.SetInstance(instance)

	wtMap, err := readWorktreesState(stateDir)
	if err != nil {
		opts.Log.Warn("could not load worktree index, starting empty", "err", err)
		wtMap = make(map[string]worktreeRecord)
	}

	r := &Runner{
		opts:            opts,
		cfg:             opts.Config,
		client:          client,
		repo:            rm,
		log:             opts.Log,
		instance:        instance,
		reposDir:        reposDir,
		workDir:         workDir,
		jobsDir:         jobsDir,
		syncDir:         syncDir,
		stateDir:        stateDir,
		programs:        opts.Programs,
		programStatuses: make(map[string]program.Status, len(opts.Programs)),
		authStamps:      make(map[string]string, len(opts.Programs)),
		authRecheck:     make(map[string]bool, len(opts.Programs)),
		progWake:        make(chan struct{}, 1),
		maxJobs:         2,
		active:          make(map[string]*runningJob),
		pendingStart:    make(map[string]int),
		pendingEnds:     make(map[string]*pendingEnd),
		orphanFlush:     make(map[string]*pendingEnd),
		worktrees:       wtMap,
		diskSettings:    readDiskSettingsStateLocked(stateDir),
		repoGC:          readRepoGCStateLocked(stateDir),
		inUseIssues:     make(map[string]string),
		inUseWorktrees:  make(map[string]string),
		inUseGitActions: make(map[string]string),
		cleaningIssues:  make(map[string]chan struct{}),
		ownedJobs:       make(map[string]*repo.FileLock),
		ownedIssues:     make(map[string]*repo.FileLock),
		ownedWorktrees:  make(map[string]*repo.FileLock),
		cleanLocks:      make(map[string]cleanLockPair),
	}
	r.builds = newBuildManager(r)
	return r, nil
}

// Run executes the runner loop until ctx is canceled, replaced by another process,
// git is too old, or an unrecoverable authentication error occurs.
func (r *Runner) Run(ctx context.Context) error {
	if !supported {
		return ErrUnsupported
	}
	if err := r.repo.CheckGitVersion(ctx); err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	r.runCtx = runCtx
	r.stopRoot = cancel
	r.mu.Unlock()
	defer cancel()

	if fl, ok, err := repo.AcquireOwnerLock(ownerTableLockPath(r.stateDir), procLockPath(r.stateDir, r.instance), false); err == nil && ok {
		r.ownerMu.Lock()
		r.procLock = fl
		r.ownerMu.Unlock()
	} else if err != nil {
		r.log.Warn("could not acquire process lock", "err", err)
	}
	defer r.releaseProcessLock()

	r.clearProxyBlock()
	r.cleanTempDirs()
	r.checkPrograms(runCtx)
	r.recoverState(runCtx)
	r.recoverStateAt = r.now()
	r.cleanupWorktrees(runCtx, false)
	r.pruneCodexPackages()
	r.refreshDiskUsed(true)
	r.jobsWG.Add(1)
	go func() {
		defer r.jobsWG.Done()
		r.gcIdleRepos(runCtx)
	}()

	progDone := make(chan struct{})
	go func() {
		defer close(progDone)
		r.programRefreshLoop(runCtx)
	}()
	buildsDone := make(chan struct{})
	go func() {
		defer close(buildsDone)
		r.builds.runLoops(runCtx)
	}()

	r.log.Info("runner started", "server", r.cfg.ServerURL, "name", r.cfg.Name, "programs", len(r.programStatusesSnapshot()))

	backoff := time.Duration(0)
	proxyBackoff := time.Duration(0)
	var proxyAuthSince time.Time
	nextWait := time.Duration(0)
	capToProxyLimit := false
	var loopErr error
	for {
		if runCtx.Err() != nil {
			break
		}
		if r.checkFinishExpired() {
			break
		}
		if nextWait > 0 {
			wait := r.jitter(nextWait)
			if capToProxyLimit {
				if limit := time.Duration(r.cfg.proxyRetryHours()) * time.Hour; limit > 0 && !proxyAuthSince.IsZero() {
					if rem := limit - r.now().Sub(proxyAuthSince); rem > 0 && wait > rem {
						wait = rem
					}
				}
			}
			if rem, ok := r.finishRemaining(); ok {
				if rem <= 0 {
					r.markFinishExpired()
					break
				}
				if wait > rem {
					wait = rem
				}
			}
			if err := r.opts.Sleep(runCtx, wait); err != nil {
				break
			}
			if r.checkFinishExpired() {
				break
			}
		}

		r.maybeRecoverState(runCtx)
		if r.hasPendingEnds() {
			r.flushPendingEnds(runCtx)
			if runCtx.Err() != nil {
				break
			}
		}

		if !r.isFinishing() && r.maybeUpdateAndRestart(runCtx) {
			break
		}

		callCtx, callCancel := context.WithCancel(runCtx)
		r.pollMu.Lock()
		if r.pollWakeDue {
			r.pollWakeDue = false
		}
		r.pollCancel = callCancel
		r.pollMu.Unlock()

		r.refreshDiskUsed(false)
		if !r.isFinishing() {
			r.checkDiskLow(runCtx)
		}
		r.mu.Lock()
		restartDue, restartVersion := r.restartDue, r.restartVersion
		r.mu.Unlock()
		usedBytes, runnerBytes, buildBytes, freeBytes, totalBytes, buildReady := r.diskReport()
		inContainer := r.opts.InContainer()
		running := r.runningList()
		sentEmpty := len(running) == 0
		req := PollRequest{
			Instance:          r.instance,
			Finishing:         r.pollFinishingFlag(),
			Version:           r.opts.Version,
			RestartDue:        restartDue,
			RestartVersion:    restartVersion,
			Platform:          platformName(),
			Programs:          r.programStatusesSnapshot(),
			ProgramsCheckedAt: r.programsCheckedAtSnapshot(),
			Running:           running,
			Free:              r.freeSlots(),
			DiskUsedBytes:     usedBytes,
			DiskRunnerBytes:   runnerBytes,
			DiskBuildBytes:    buildBytes,
			DiskFreeBytes:     freeBytes,
			DiskTotalBytes:    totalBytes,
			DiskLow:           r.isDiskLow(),
			UnpushedWorktrees: r.unpushedWorktreesSnapshot(),
			MemoryBytes:       memoryBytes(),
			BuildReady:        buildReady,
			InContainer:       &inContainer,
			BrowserReady:      r.builds.isBrowserReady(),
		}
		resp, err := r.client.Poll(callCtx, req)
		callCancel()

		r.pollMu.Lock()
		r.pollCancel = nil
		if r.pollTimer != nil {
			r.pollTimer.Stop()
			r.pollTimer = nil
		}
		woken := r.pollWakeDue
		r.pollWakeDue = false
		r.pollMu.Unlock()

		if err != nil {
			if errors.Is(err, ErrReplaced) {
				r.log.Warn("runner was replaced by another process with the same token")
				loopErr = ErrReplaced
				r.triggerReplaced()
				break
			}
			if errors.Is(err, ErrUnauthorized) {
				loopErr = ErrUnauthorized
				r.log.Error("runner token rejected", "err", r.scrubRunnerToken(err.Error()))
				break
			}
			if runCtx.Err() != nil {
				break
			}
			if !r.noFinishing.Load() && isUnexpectedFinishingError(err) {
				r.noFinishing.Store(true)
				if r.noFinishLog.CompareAndSwap(false, true) {
					r.log.Warn("server does not support finishing runners; using legacy replacement")
				}
				backoff = 0
				nextWait = 0
				capToProxyLimit = false
				continue
			}
			if errors.Is(err, context.Canceled) && woken {
				// Poll canceled intentionally by wakePoll; ask again immediately.
				backoff = 0
				nextWait = 0
				capToProxyLimit = false
				continue
			}
			if isProxyAuthError(err) {
				now := r.now()
				if proxyAuthSince.IsZero() {
					proxyAuthSince = now
				}
				limitHours := r.cfg.proxyRetryHours()
				limit := time.Duration(limitHours) * time.Hour
				if limit > 0 && now.Sub(proxyAuthSince) >= limit {
					var ae *APIError
					_ = errors.As(err, &ae)
					r.enterProxyBlocked(ae.Status, proxyAuthSince, now, limitHours)
					<-runCtx.Done()
					break
				}
				if proxyBackoff == 0 {
					proxyBackoff = min(r.opts.InitialBackoff, defaultProxyMaxBackoff)
				} else {
					proxyBackoff = nextBackoff(proxyBackoff, defaultProxyMaxBackoff)
				}
				nextWait = proxyBackoff
				capToProxyLimit = true
				r.log.Warn("poll blocked by proxy, CDN or firewall; retrying",
					"err", r.scrubRunnerToken(err.Error()),
					"retry_in", nextWait.String(),
					"since", proxyAuthSince.UTC().Format(time.RFC3339),
				)
				continue
			}
			if backoff == 0 {
				backoff = r.opts.InitialBackoff
			} else {
				backoff = nextBackoff(backoff, r.opts.MaxBackoff)
			}
			nextWait = backoff
			capToProxyLimit = false
			r.log.Warn("poll failed", "err", r.scrubRunnerToken(err.Error()))
			continue
		}
		backoff = 0
		proxyBackoff = 0
		proxyAuthSince = time.Time{}
		nextWait = 0
		capToProxyLimit = false
		if r.isProxyBlocked() {
			r.clearProxyBlock()
		}
		if r.hasOrphanFlushes() {
			r.flushOrphans(runCtx)
		}
		changed := r.applyPollResponse(runCtx, resp)
		if r.checkFinishExpired() {
			break
		}
		if r.isFinishing() && r.isFinishingIdle() {
			if sentEmpty && len(resp.Inputs) == 0 && len(resp.Stop) == 0 {
				r.markFinishDone()
				break
			}
			// Poll again immediately with Running: [] so the server clears drain_instance.
			continue
		}
		if !changed && !r.consumePollWake() && runCtx.Err() == nil {
			pause := r.opts.IdlePollPause
			if rem, ok := r.finishRemaining(); ok {
				if rem <= 0 {
					r.markFinishExpired()
					break
				}
				if pause > rem {
					pause = rem
				}
			}
			// Pause briefly after an answer that brought nothing new to avoid spin loops.
			if err := r.opts.Sleep(runCtx, pause); err != nil {
				break
			}
		}
	}

	cancel()
	<-progDone
	<-buildsDone
	r.shutdown(loopErr == ErrReplaced)
	if loopErr != nil {
		return loopErr
	}
	return nil
}

func (r *Runner) consumePollWake() bool {
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	w := r.pollWakeDue
	r.pollWakeDue = false
	return w
}

func (r *Runner) isProxyBlocked() bool {
	return r.proxyBlocked.Load()
}

func (r *Runner) enterProxyBlocked(status int, since, now time.Time, limitHours int) {
	msg := formatProxyBlockMessage(status, since, limitHours)
	r.proxyBlocked.Store(true)
	r.client.halt()
	st := proxyBlockState{
		Status:     status,
		Since:      since.UnixMilli(),
		GaveUpAt:   now.UnixMilli(),
		LimitHours: limitHours,
		Message:    msg,
	}
	if err := saveProxyBlockState(r.stateDir, st); err != nil {
		r.log.Warn("could not save proxy block state", "err", err)
	}
	r.log.Error(msg, "status", status, "since", since.UTC().Format(time.RFC3339), "limit_hours", limitHours)
}

func (r *Runner) clearProxyBlock() {
	r.proxyBlocked.Store(false)
	r.client.unhalt()
	removeProxyBlockState(r.stateDir)
}

func (r *Runner) wakePoll() {
	r.mu.Lock()
	stopped := r.shuttingDown || r.replaced || r.proxyBlocked.Load()
	r.mu.Unlock()
	if stopped {
		return
	}

	now := r.now()
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	r.pollWakeDue = true
	if r.pollCancel == nil {
		return
	}
	elapsed := now.Sub(r.pollWakeTime)
	if r.pollWakeTime.IsZero() || elapsed >= r.opts.PollWakeMinInterval {
		r.pollWakeTime = now
		r.pollCancel()
		return
	}
	if r.pollTimer == nil {
		wait := r.opts.PollWakeMinInterval - elapsed
		r.pollTimer = time.AfterFunc(wait, func() {
			r.pollMu.Lock()
			r.pollTimer = nil
			if r.pollWakeDue && r.pollCancel != nil {
				r.pollWakeTime = r.now()
				r.pollCancel()
			}
			r.pollMu.Unlock()
		})
	}
}

func (r *Runner) applyPollResponse(ctx context.Context, resp PollResponse) bool {
	changed := false

	if resp.Finishing {
		r.enterFinishing()
	}
	finishing := r.isFinishing()

	r.mu.Lock()
	if resp.MaxJobs >= 1 && resp.MaxJobs <= 32 {
		r.maxJobs = resp.MaxJobs
	}
	r.paused = resp.Paused
	r.mu.Unlock()
	r.builds.applyPollConfig(resp.BuildPlaces, resp.BuildOrder)
	if !finishing {
		if r.applyRemoteDiskSettings(ctx, resp.Disk) {
			changed = true
		}
		if r.applyRemoteCheckRequest(ctx, resp.CheckPrograms, resp.CheckRequestID) {
			changed = true
		}
		if len(resp.WorktreeActions) > 0 {
			r.handleWorktreeActions(ctx, resp.WorktreeActions)
			changed = true
		}
		if len(resp.GitActions) > 0 {
			r.handleGitActions(ctx, resp.GitActions)
			changed = true
		}
	}

	for _, s := range resp.Stop {
		r.mu.Lock()
		rj := r.active[s.Job]
		r.mu.Unlock()
		reason := stopServer
		if s.Reason == "move" {
			reason = stopMove
		}
		if rj != nil && rj.requestStop(reason, s.Reason) {
			changed = true
		}
	}

	if !finishing {
		// Start new jobs before applying inputs so inputs delivered in the same handoff attach at once.
		for _, job := range resp.Jobs {
			if r.handleIncomingJob(ctx, job) {
				changed = true
			}
		}
	}

	for _, in := range resp.Inputs {
		r.mu.Lock()
		rj := r.active[in.Job]
		r.mu.Unlock()
		if rj != nil && rj.enqueueInputs(in.Items) {
			changed = true
		}
	}
	return changed
}

func (r *Runner) handleIncomingJob(ctx context.Context, job Job) bool {
	if err := validateJobID(job.ID); err != nil {
		r.log.Warn("ignoring job with invalid id", "err", err)
		return false
	}
	if job.Attempt <= 0 {
		r.log.Warn("ignoring job with invalid attempt", "job", job.ID, "attempt", job.Attempt)
		return false
	}

	r.mu.Lock()
	if r.shuttingDown || r.replaced || r.finishing {
		r.mu.Unlock()
		return false
	}
	supersededPE := false
	if pe, ok := r.pendingEnds[job.ID]; ok {
		if job.Attempt <= pe.attempt {
			r.mu.Unlock()
			return false
		}
		delete(r.pendingEnds, job.ID)
		supersededPE = true
		r.mu.Unlock()
		pe.mu.Lock()
		pe.spool.Remove()
		removeJobState(r.stateDir, job.ID)
		pe.mu.Unlock()
		r.mu.Lock()
	}
	if cur, ok := r.active[job.ID]; ok {
		if job.Attempt <= cur.job.Attempt {
			r.mu.Unlock()
			if supersededPE {
				r.releaseOwnedJobLockIfUnused(job.ID)
			}
			return false
		}
		if r.pendingStart[job.ID] >= job.Attempt {
			r.mu.Unlock()
			if supersededPE {
				r.releaseOwnedJobLockIfUnused(job.ID)
			}
			return false
		}
		r.pendingStart[job.ID] = job.Attempt
		r.mu.Unlock()
		if supersededPE {
			r.releaseOwnedJobLockIfUnused(job.ID)
		}
		cur.requestStop(stopOldAttempt, "superseded by newer attempt")
		r.jobsWG.Add(1)
		go func() {
			defer r.jobsWG.Done()
			<-cur.done
			r.mu.Lock()
			wanted := r.pendingStart[job.ID]
			if wanted == job.Attempt {
				delete(r.pendingStart, job.ID)
			}
			stop := r.shuttingDown || r.replaced || r.finishing || wanted != job.Attempt
			r.mu.Unlock()
			if !stop && ctx.Err() == nil {
				r.startJob(job)
			}
		}()
		return true
	}
	r.mu.Unlock()
	started := r.startJob(job)
	if !started && supersededPE {
		r.releaseOwnedJobLockIfUnused(job.ID)
	}
	return started
}

func (r *Runner) releaseProcessLock() {
	r.ownerMu.Lock()
	fl := r.procLock
	r.procLock = nil
	r.ownerMu.Unlock()
	if r.repo != nil {
		r.repo.RemoveTempDir()
	}
	if fl != nil {
		repo.ReleaseOwnerLock(ownerTableLockPath(r.stateDir), fl)
	}
}

func (r *Runner) acquireOwnedJobLock(jobID string, reuseExisting bool) (acquired, ok bool) {
	r.ownerMu.Lock()
	if r.ownedJobs[jobID] != nil {
		r.ownerMu.Unlock()
		return false, reuseExisting
	}
	r.ownerMu.Unlock()
	fl, got, err := repo.AcquireOwnerLock(ownerTableLockPath(r.stateDir), jobLockPath(r.stateDir, jobID), false)
	if err != nil || !got {
		return false, false
	}
	r.ownerMu.Lock()
	if r.ownedJobs[jobID] != nil {
		r.ownerMu.Unlock()
		repo.ReleaseOwnerLock(ownerTableLockPath(r.stateDir), fl)
		return false, reuseExisting
	}
	r.ownedJobs[jobID] = fl
	r.ownerMu.Unlock()
	return true, true
}

func (r *Runner) releaseOwnedJobLockIfUnused(jobID string) {
	r.mu.Lock()
	unused := r.active[jobID] == nil && r.pendingEnds[jobID] == nil && r.orphanFlush[jobID] == nil
	r.mu.Unlock()
	if unused {
		r.releaseOwnedJobLock(jobID)
	}
}

func (r *Runner) releaseOwnedJobLock(jobID string) {
	r.ownerMu.Lock()
	fl := r.ownedJobs[jobID]
	delete(r.ownedJobs, jobID)
	r.ownerMu.Unlock()
	if fl != nil {
		repo.ReleaseOwnerLock(ownerTableLockPath(r.stateDir), fl)
	}
}

func (r *Runner) releaseAllOwnedJobs() {
	r.ownerMu.Lock()
	locks := make([]*repo.FileLock, 0, len(r.ownedJobs))
	for id, fl := range r.ownedJobs {
		locks = append(locks, fl)
		delete(r.ownedJobs, id)
	}
	r.ownerMu.Unlock()
	tbl := ownerTableLockPath(r.stateDir)
	for _, fl := range locks {
		repo.ReleaseOwnerLock(tbl, fl)
	}
}

func (r *Runner) readWorktrees() (map[string]worktreeRecord, error) {
	list, err := readWorktreesState(r.stateDir)
	if err != nil {
		return nil, err
	}
	r.wtMu.Lock()
	r.worktrees = maps.Clone(list)
	r.wtMu.Unlock()
	return list, nil
}

func (r *Runner) updateWorktrees(fn func(map[string]worktreeRecord) bool) error {
	list, err := updateWorktreesState(r.stateDir, fn)
	if list != nil {
		r.wtMu.Lock()
		r.worktrees = maps.Clone(list)
		r.wtMu.Unlock()
	}
	return err
}

func (r *Runner) reserveIssue(ctx context.Context, issueKey, jobID string) bool {
	return r.reserveJob(ctx, issueKey, "", jobID)
}

func (r *Runner) reserveJob(ctx context.Context, issueKey, wtKey, jobID string) bool {
	tbl := ownerTableLockPath(r.stateDir)
	for {
		r.wtMu.Lock()
		if holder, busy := r.inUseIssues[issueKey]; busy && holder != jobID {
			r.wtMu.Unlock()
			r.log.Warn("refusing second concurrent job for issue", "issue", issueKey, "job", jobID, "active_job", holder)
			return false
		}
		if holder, busy := r.inUseGitActions[issueKey]; busy && holder != jobID {
			r.wtMu.Unlock()
			r.log.Warn("refusing job while git action runs for issue", "issue", issueKey, "job", jobID, "action", holder)
			return false
		}
		if wtKey != "" {
			if holder, busy := r.inUseWorktrees[wtKey]; busy && holder != jobID {
				r.wtMu.Unlock()
				r.log.Warn("refusing second concurrent job for worktree", "worktree", wtKey, "job", jobID, "active_job", holder)
				return false
			}
			if doneCh, cleaning := r.cleaningIssues[wtKey]; cleaning {
				r.wtMu.Unlock()
				select {
				case <-doneCh:
					continue
				case <-ctx.Done():
					return false
				}
			}
		}
		if doneCh, cleaning := r.cleaningIssues[issueKey]; cleaning {
			r.wtMu.Unlock()
			select {
			case <-doneCh:
				continue
			case <-ctx.Done():
				return false
			}
		}
		r.inUseIssues[issueKey] = jobID
		if wtKey != "" {
			r.inUseWorktrees[wtKey] = jobID
		}
		r.wtMu.Unlock()

		issueLock, ok, err := repo.AcquireOwnerLock(tbl, issueLockPath(r.stateDir, issueKey), false)
		if err != nil || !ok {
			r.releaseInMemoryJob(issueKey, wtKey, jobID)
			if err == nil {
				r.log.Warn("refusing second concurrent job for issue held by another runner process", "issue", issueKey, "job", jobID)
			}
			return false
		}
		var wtLock *repo.FileLock
		if wtKey != "" {
			wtLock, ok, err = repo.AcquireOwnerLock(tbl, wtLockPath(r.stateDir, wtKey), false)
			if err != nil || !ok {
				repo.ReleaseOwnerLock(tbl, issueLock)
				r.releaseInMemoryJob(issueKey, wtKey, jobID)
				if err == nil {
					r.log.Warn("refusing second concurrent job for worktree held by another runner process", "worktree", wtKey, "job", jobID)
				}
				return false
			}
		}
		r.ownerMu.Lock()
		r.ownedIssues[issueKey] = issueLock
		if wtLock != nil {
			r.ownedWorktrees[wtKey] = wtLock
		}
		r.ownerMu.Unlock()
		return true
	}
}

func (r *Runner) releaseInMemoryJob(issueKey, wtKey, jobID string) {
	r.wtMu.Lock()
	if r.inUseIssues[issueKey] == jobID {
		delete(r.inUseIssues, issueKey)
	}
	if wtKey != "" && r.inUseWorktrees[wtKey] == jobID {
		delete(r.inUseWorktrees, wtKey)
	}
	r.wtMu.Unlock()
}

func (r *Runner) releaseIssue(issueKey, jobID string) {
	r.releaseJob(issueKey, "", jobID)
}

func (r *Runner) releaseJob(issueKey, wtKey, jobID string) {
	var issueLock, wtLock *repo.FileLock
	r.wtMu.Lock()
	releaseIssue := r.inUseIssues[issueKey] == jobID
	if releaseIssue {
		if ga := r.inUseGitActions[issueKey]; ga != "" {
			// Transfer the issue lock to the concurrent git action running beside a read-only job.
			r.inUseIssues[issueKey] = ga
			releaseIssue = false
		} else {
			delete(r.inUseIssues, issueKey)
		}
	}
	releaseWT := wtKey != "" && r.inUseWorktrees[wtKey] == jobID
	if releaseWT {
		delete(r.inUseWorktrees, wtKey)
	}
	r.wtMu.Unlock()

	r.ownerMu.Lock()
	if releaseIssue {
		issueLock = r.ownedIssues[issueKey]
		delete(r.ownedIssues, issueKey)
	}
	if releaseWT {
		wtLock = r.ownedWorktrees[wtKey]
		delete(r.ownedWorktrees, wtKey)
	}
	r.ownerMu.Unlock()

	tbl := ownerTableLockPath(r.stateDir)
	if wtLock != nil {
		repo.ReleaseOwnerLock(tbl, wtLock)
	}
	if issueLock != nil {
		repo.ReleaseOwnerLock(tbl, issueLock)
	}
}

func (r *Runner) acquireJobResourceLocks(ctx context.Context, job Job) (repoLock, projLock, codexPending *repo.FileLock, err error) {
	tbl := ownerTableLockPath(r.stateDir)
	release := func() {
		if codexPending != nil {
			codexPending.Unlock()
		}
		if projLock != nil {
			repo.ReleaseOwnerLock(tbl, projLock)
		}
		if repoLock != nil {
			repo.ReleaseOwnerLock(tbl, repoLock)
		}
	}
	if job.Repo != nil && job.Repo.Name != "" {
		fl, lockErr := waitOwnerLock(ctx, tbl, repoUseLockPath(r.stateDir, job.Repo.Name), true)
		if lockErr != nil {
			release()
			return nil, nil, nil, lockErr
		}
		repoLock = fl
	}
	if projID := program.SessionProjectID(job.Project.ID, job.Project.Key); projID != "" {
		fl, lockErr := waitOwnerLock(ctx, tbl, projLockPath(r.stateDir, projID), true)
		if lockErr != nil {
			release()
			return nil, nil, nil, lockErr
		}
		projLock = fl
	}
	if job.Program == program.Codex {
		fl, lockErr := waitSharedFileLock(ctx, codexPendingLockPath(r.stateDir))
		if lockErr != nil {
			release()
			return nil, nil, nil, lockErr
		}
		codexPending = fl
	}
	return repoLock, projLock, codexPending, nil
}

func (r *Runner) startJob(job Job) bool {
	if err := validateJobID(job.ID); err != nil {
		return false
	}
	issueKey := jobIssueLockKey(job)
	wtKey := r.resolveWorktreeKey(job, job.Reason == "review" || job.Project.ReadOnly)
	ctx := r.runCtx
	if ctx == nil {
		ctx = context.Background()
	}

	r.mu.Lock()
	_, alreadyActive := r.active[job.ID]
	_, hasOrphan := r.orphanFlush[job.ID]
	r.mu.Unlock()
	if alreadyActive {
		return false
	}
	// Reuse the job lock when taking over our own orphanFlush or superseded pendingEnd.
	acquired, ok := r.acquireOwnedJobLock(job.ID, hasOrphan || r.hasOwnedJobLock(job.ID))
	if !ok {
		r.log.Warn("refusing job already owned by another runner process", "job", job.ID)
		return false
	}
	releaseIfUnused := func() {
		if acquired {
			r.releaseOwnedJobLockIfUnused(job.ID)
		}
	}
	if !r.reserveJob(ctx, issueKey, wtKey, job.ID) {
		releaseIfUnused()
		return false
	}

	prog := r.programs[job.Program]
	rj, err := newRunningJob(r, job, prog)
	if err != nil {
		r.releaseJob(issueKey, wtKey, job.ID)
		releaseIfUnused()
		r.log.Error("cannot initialize job", "job", job.ID, "err", r.scrubRunnerToken(err.Error()))
		return false
	}

	r.mu.Lock()
	if r.shuttingDown || r.replaced || r.finishing {
		r.mu.Unlock()
		r.releaseJob(issueKey, wtKey, job.ID)
		releaseIfUnused()
		return false
	}
	if _, exists := r.active[job.ID]; exists {
		r.mu.Unlock()
		r.releaseJob(issueKey, wtKey, job.ID)
		releaseIfUnused()
		return false
	}
	r.active[job.ID] = rj
	delete(r.orphanFlush, job.ID)
	r.mu.Unlock()

	r.jobsWG.Add(1)
	go func() {
		defer r.jobsWG.Done()
		rj.run()
	}()
	return true
}

func (r *Runner) hasOwnedJobLock(jobID string) bool {
	r.ownerMu.Lock()
	defer r.ownerMu.Unlock()
	return r.ownedJobs[jobID] != nil
}

func (r *Runner) finishActive(rj *runningJob) {
	r.mu.Lock()
	if r.active[rj.job.ID] == rj {
		delete(r.active, rj.job.ID)
	}
	r.mu.Unlock()
	rj.releaseResourceLocks()
	r.releaseJob(rj.issueKey, rj.wtKey, rj.job.ID)
	r.releaseOwnedJobLock(rj.job.ID)
}

func (r *Runner) moveToPendingEnd(rj *runningJob, endReq EndRequest) {
	rj.stateMu.Lock()
	st := rj.state
	st.PendingEnd = &endReq
	rj.stateMu.Unlock()

	pe := &pendingEnd{
		jobID:   rj.job.ID,
		attempt: st.Attempt,
		state:   st,
		spool:   rj.spool,
	}

	r.mu.Lock()
	if r.active[rj.job.ID] == rj {
		delete(r.active, rj.job.ID)
	}
	r.pendingEnds[rj.job.ID] = pe
	baseCtx := r.runCtx
	r.mu.Unlock()
	rj.releaseResourceLocks()
	r.releaseJob(rj.issueKey, rj.wtKey, rj.job.ID)

	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, callTimeout)
	r.flushOnePendingEnd(ctx, rj.job.ID)
	cancel()
}

func (r *Runner) hasPendingEnds() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pendingEnds) > 0
}

func (r *Runner) flushPendingEnds(ctx context.Context) {
	r.mu.Lock()
	ids := make([]string, 0, len(r.pendingEnds))
	for id := range r.pendingEnds {
		ids = append(ids, id)
	}
	r.mu.Unlock()

	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		r.flushOnePendingEnd(ctx, id)
	}
}

func (r *Runner) flushOnePendingEnd(ctx context.Context, jobID string) {
	if r.isProxyBlocked() {
		return
	}
	r.mu.Lock()
	pe, ok := r.pendingEnds[jobID]
	r.mu.Unlock()
	if !ok {
		return
	}

	// Serialize all flushes for the same job so state updates and spool Acks never race.
	pe.mu.Lock()
	defer pe.mu.Unlock()

	r.mu.Lock()
	stillCurrent := r.pendingEnds[jobID] == pe
	r.mu.Unlock()
	if !stillCurrent || pe.state.PendingEnd == nil {
		return
	}

	if pe.state.Session != "" && pe.state.Session != pe.state.SessionSynced {
		err := r.client.SetSession(ctx, jobID, SessionRequest{Attempt: pe.state.Attempt, Session: pe.state.Session})
		if err != nil {
			if !isPermanentClientError(err) {
				r.handlePendingEndErr(jobID, pe, err)
				return
			}
			r.log.Warn("dropping permanently rejected session update", "job", jobID, "err", r.scrubRunnerToken(err.Error()))
		}
		pe.state.SessionSynced = pe.state.Session
		_ = saveJobState(r.stateDir, pe.state)
	}
	if len(pe.state.PendingInputsAck) > 0 {
		ackIDs := slices.Clone(pe.state.PendingInputsAck)
		if err := r.client.AckInputs(ctx, jobID, InputsAckRequest{Delivered: ackIDs}); err != nil {
			if !isPermanentClientError(err) {
				r.handlePendingEndErr(jobID, pe, err)
				return
			}
			r.log.Warn("dropping permanently rejected input ack", "job", jobID, "err", r.scrubRunnerToken(err.Error()))
		}
		pe.state.PendingInputsAck = nil
		_ = saveJobState(r.stateDir, pe.state)
	}
	if err := r.flushSpoolSteps(ctx, jobID, pe.state.Attempt, pe.spool); err != nil {
		r.handlePendingEndErr(jobID, pe, err)
		return
	}

	err := r.client.EndJob(ctx, jobID, *pe.state.PendingEnd)
	if err != nil && isPermanentClientError(err) {
		if !pe.state.MinimalEndTried {
			minimal := EndRequest{
				Attempt: pe.state.Attempt,
				Outcome: pe.state.PendingEnd.Outcome,
				Detail:  singleLine(pe.state.PendingEnd.Detail, 120),
				Usage:   []program.Usage{},
			}
			pe.state.MinimalEndTried = true
			pe.state.PendingEnd = &minimal
			_ = saveJobState(r.stateDir, pe.state)
			err = r.client.EndJob(ctx, jobID, minimal)
		}
		if err != nil && isPermanentClientError(err) {
			r.log.Error("dropping permanently rejected job end", "job", jobID, "attempt", pe.state.Attempt, "err", r.scrubRunnerToken(err.Error()))
			r.clearPendingEndLocked(jobID, pe)
			r.wakePoll()
			return
		}
	}
	if err != nil {
		r.handlePendingEndErr(jobID, pe, err)
		return
	}

	r.clearPendingEndLocked(jobID, pe)
	r.wakePoll()
}

func (r *Runner) flushSpoolSteps(ctx context.Context, jobID string, attempt int, spool *stepSpool) error {
	_, err := r.flushSpoolStepsWithUsage(ctx, jobID, attempt, spool, nil)
	return err
}

func (r *Runner) flushSpoolStepsWithUsage(ctx context.Context, jobID string, attempt int, spool *stepSpool, usage []program.Usage) (bool, error) {
	stepCap := maxBatchSteps
	usageSent := len(usage) == 0
	for spool.Len() > 0 {
		if ctx.Err() != nil {
			return !usageSent, ctx.Err()
		}
		req, count, err := spool.NextBatchMax(attempt, stepCap)
		if err != nil || count == 0 {
			return !usageSent, err
		}
		if !usageSent {
			req.Usage = usage
		}
		err = r.client.SendSteps(ctx, jobID, req)
		if err == nil {
			if !usageSent {
				usageSent = true
			}
			if ackErr := spool.Ack(count); ackErr != nil {
				return true, ackErr
			}
			stepCap = maxBatchSteps
			continue
		}
		if isPermanentClientError(err) {
			if count > 1 {
				stepCap = max(1, count/2)
				continue
			}
			dropped, _ := spool.DropFrontWithMarker(r.now().UnixMilli())
			r.log.Warn("dropped permanently rejected step", "job", jobID, "seq", dropped.Seq, "err", r.scrubRunnerToken(err.Error()))
			stepCap = maxBatchSteps
			continue
		}
		return false, err
	}
	return usageSent && len(usage) > 0, nil
}

func (r *Runner) handlePendingEndErr(jobID string, pe *pendingEnd, err error) bool {
	if errors.Is(err, ErrReplaced) {
		r.triggerReplaced()
		return true
	}
	if errors.Is(err, ErrStopped) {
		r.clearPendingEndLocked(jobID, pe)
		r.wakePoll()
		return true
	}
	return false
}

func (r *Runner) clearPendingEndLocked(jobID string, pe *pendingEnd) {
	pe.spool.Remove()
	removeJobState(r.stateDir, jobID)
	releaseLock := false
	r.mu.Lock()
	if r.pendingEnds[jobID] == pe {
		delete(r.pendingEnds, jobID)
		releaseLock = r.active[jobID] == nil && r.orphanFlush[jobID] == nil
	}
	r.mu.Unlock()
	if releaseLock {
		r.releaseOwnedJobLock(jobID)
	}
}

func (r *Runner) pollFinishingFlag() *bool {
	if r.noFinishing.Load() {
		return nil
	}
	r.mu.Lock()
	f := r.finishing
	r.mu.Unlock()
	return &f
}

func (r *Runner) isFinishing() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.finishing
}

func (r *Runner) isFinishingIdle() bool {
	r.mu.Lock()
	idle := len(r.active) == 0 && len(r.pendingStart) == 0 && len(r.pendingEnds) == 0 && len(r.orphanFlush) == 0
	r.mu.Unlock()
	return idle && r.auxOps.Load() == 0
}

func (r *Runner) finishAuxOp() {
	if r.auxOps.Add(-1) == 0 && r.isFinishing() && r.isFinishingIdle() {
		r.wakePoll()
	}
}

func (r *Runner) enterFinishing() bool {
	r.mu.Lock()
	if r.finishing || r.shuttingDown || r.replaced {
		r.mu.Unlock()
		return false
	}
	r.finishing = true
	limitMin := r.cfg.finishMinutes()
	limit := time.Duration(limitMin) * time.Minute
	now := r.now()
	r.finishDeadline = now.Add(limit)
	if limit <= 0 {
		r.finishExpired = true
		r.mu.Unlock()
		r.log.Info("runner was replaced; finish_minutes is 0, stopping running jobs now")
		return true
	}
	r.finishTimer = time.AfterFunc(limit, r.onFinishDeadline)
	r.mu.Unlock()
	r.log.Info("runner was replaced; finishing running jobs before exiting",
		"limit_minutes", limitMin,
		"deadline", now.Add(limit).UTC().Format(time.RFC3339),
	)
	return true
}

func (r *Runner) finishRemaining() (time.Duration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.finishing || r.finishDeadline.IsZero() {
		return 0, false
	}
	return r.finishDeadline.Sub(r.now()), true
}

func (r *Runner) checkFinishExpired() bool {
	r.mu.Lock()
	if !r.finishing || r.shuttingDown || r.replaced {
		r.mu.Unlock()
		return false
	}
	if r.finishExpired {
		r.mu.Unlock()
		return true
	}
	if !r.finishDeadline.IsZero() && !r.now().Before(r.finishDeadline) {
		r.finishExpired = true
		if r.finishTimer != nil {
			r.finishTimer.Stop()
			r.finishTimer = nil
		}
		r.mu.Unlock()
		r.log.Warn("runner finishing time limit reached; stopping remaining jobs and returning them to the queue")
		return true
	}
	r.mu.Unlock()
	return false
}

func (r *Runner) markFinishExpired() {
	r.mu.Lock()
	if !r.finishExpired {
		r.finishExpired = true
		r.log.Warn("runner finishing time limit reached; stopping remaining jobs and returning them to the queue")
	}
	if r.finishTimer != nil {
		r.finishTimer.Stop()
		r.finishTimer = nil
	}
	r.mu.Unlock()
}

func (r *Runner) markFinishDone() {
	r.mu.Lock()
	r.finishDone = true
	if r.finishTimer != nil {
		r.finishTimer.Stop()
		r.finishTimer = nil
	}
	r.mu.Unlock()
}

func (r *Runner) onFinishDeadline() {
	r.mu.Lock()
	if !r.finishing || r.shuttingDown || r.replaced || r.finishExpired || r.finishDone {
		r.mu.Unlock()
		return
	}
	if rem := r.finishDeadline.Sub(r.now()); rem > 0 {
		r.finishTimer = time.AfterFunc(rem, r.onFinishDeadline)
		r.mu.Unlock()
		return
	}
	r.finishExpired = true
	r.finishTimer = nil
	cancel := r.stopRoot
	r.mu.Unlock()
	r.log.Warn("runner finishing time limit reached; stopping remaining jobs and returning them to the queue")
	if cancel != nil {
		cancel()
	}
}

func (r *Runner) triggerReplaced() {
	r.mu.Lock()
	r.replaced = true
	if r.finishTimer != nil {
		r.finishTimer.Stop()
		r.finishTimer = nil
	}
	cancel := r.stopRoot
	jobs := make([]*runningJob, 0, len(r.active))
	for _, rj := range r.active {
		jobs = append(jobs, rj)
	}
	r.mu.Unlock()

	for _, rj := range jobs {
		rj.requestStop(stopReplaced, "replaced")
	}
	if cancel != nil {
		cancel()
	}
}

func (r *Runner) shutdown(replaced bool) {
	r.mu.Lock()
	r.shuttingDown = true
	skipFinalPoll := r.finishDone
	if r.finishTimer != nil {
		r.finishTimer.Stop()
		r.finishTimer = nil
	}
	jobs := make([]*runningJob, 0, len(r.active))
	for _, rj := range r.active {
		jobs = append(jobs, rj)
	}
	r.mu.Unlock()

	r.pollMu.Lock()
	if r.pollTimer != nil {
		r.pollTimer.Stop()
		r.pollTimer = nil
	}
	r.pollMu.Unlock()

	reason := stopShutdown
	if replaced {
		reason = stopReplaced
	}
	for _, rj := range jobs {
		rj.requestStop(reason, "runner stopped")
	}
	r.jobsWG.Wait()

	if replaced || r.isProxyBlocked() {
		r.releaseAllOwnedJobs()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), r.opts.ShutdownFlushTimeout)
	defer cancel()
	r.flushPendingEnds(ctx)
	defer r.releaseAllOwnedJobs()

	if skipFinalPoll {
		return
	}

	pollCtx, pollCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer pollCancel()
	rb := r.diskUsedBytes.Load()
	var freePtr, totalPtr *int64
	if r.diskSpaceOK.Load() {
		f, tot := r.diskFreeBytes.Load(), r.diskTotalBytes.Load()
		if f >= 0 && tot > 0 {
			freePtr, totalPtr = &f, &tot
		}
	}
	inContainer := r.opts.InContainer()
	_, _ = r.client.Poll(pollCtx, PollRequest{
		Instance:          r.instance,
		Finishing:         r.pollFinishingFlag(),
		Version:           r.opts.Version,
		Platform:          platformName(),
		Programs:          r.programStatusesSnapshot(),
		ProgramsCheckedAt: r.programsCheckedAtSnapshot(),
		Running:           r.pendingEndRunningList(),
		Free:              0,
		DiskUsedBytes:     rb,
		DiskRunnerBytes:   &rb,
		DiskFreeBytes:     freePtr,
		DiskTotalBytes:    totalPtr,
		DiskLow:           r.isDiskLow(),
		UnpushedWorktrees: r.unpushedWorktreesSnapshot(),
		MemoryBytes:       memoryBytes(),
		InContainer:       &inContainer,
	})
}

func (r *Runner) runningList() []RunningJob {
	r.mu.Lock()
	active := make([]*runningJob, 0, len(r.active))
	for _, rj := range r.active {
		active = append(active, rj)
	}
	ends := make([]RunningJob, 0, len(r.pendingEnds))
	for _, pe := range r.pendingEnds {
		ends = append(ends, RunningJob{Job: pe.jobID, Attempt: pe.attempt})
	}
	r.mu.Unlock()

	out := make([]RunningJob, 0, len(active)+len(ends))
	for _, rj := range active {
		out = append(out, RunningJob{
			Job:     rj.job.ID,
			Attempt: rj.job.Attempt,
			Holds:   rj.heldInputs(),
		})
	}
	out = append(out, ends...)
	return out
}

func (r *Runner) pendingEndRunningList() []RunningJob {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RunningJob, 0, len(r.pendingEnds))
	for _, pe := range r.pendingEnds {
		out = append(out, RunningJob{Job: pe.jobID, Attempt: pe.attempt})
	}
	return out
}

const (
	maxUnpushedWorktrees   = 50
	diskLowCleanCooldown   = 5 * time.Minute
	repoGCInterval         = 24 * time.Hour
	defaultProxyMaxBackoff = 5 * time.Minute
	defaultRecoverInterval = 5 * time.Minute
)

func (r *Runner) effectiveCfg() Config {
	r.diskSettingsMu.Lock()
	st, err := readDiskSettingsStateLockedErr(r.stateDir)
	if err != nil {
		st = r.diskSettings
	} else if r.diskSettingsDirty {
		st = mergeDiskSettingsState(st, r.diskSettings)
		r.diskSettings = st
	} else {
		r.diskSettings = st
	}
	r.diskSettingsMu.Unlock()
	if !st.HasRemote {
		return r.cfg
	}
	eff, _ := mergeDiskSettings(r.cfg, st.Remote)
	return eff
}

func (r *Runner) applyRemoteDiskSettings(ctx context.Context, ds *DiskSettings) bool {
	if ds == nil {
		return false
	}
	clean, warnings := sanitizeRemoteDiskSettings(*ds)
	for _, w := range warnings {
		r.log.Warn("invalid server disk setting", "detail", w)
	}

	var limitsChanged, triggerClean bool
	r.diskSettingsMu.Lock()
	stCopy, dirty, err := updateDiskSettingsStateWithFallback(r.stateDir, r.diskSettings, r.diskSettingsDirty, func(st *diskSettingsState) bool {
		limitsChanged = !st.HasRemote || !diskSettingsLimitsEqual(st.Remote, clean)
		st.Remote = clean
		st.HasRemote = true
		if ds.CleanNow && ds.CleanRequestID != "" && len(ds.CleanRequestID) <= 128 && safeJobIDRe.MatchString(ds.CleanRequestID) {
			if !slices.Contains(st.SeenCleanIDs, ds.CleanRequestID) {
				st.SeenCleanIDs = append(st.SeenCleanIDs, ds.CleanRequestID)
				if len(st.SeenCleanIDs) > maxSeenCleanIDs {
					st.SeenCleanIDs = st.SeenCleanIDs[len(st.SeenCleanIDs)-maxSeenCleanIDs:]
				}
				triggerClean = true
			}
		}
		return limitsChanged || triggerClean
	})
	r.diskSettings = stCopy
	r.diskSettingsDirty = dirty
	r.diskSettingsMu.Unlock()
	if err != nil {
		r.log.Warn("could not save server disk settings", "err", err)
	}

	if limitsChanged {
		if r.runCtx != nil {
			r.jobsWG.Add(1)
			go func() {
				defer r.jobsWG.Done()
				r.builds.pushLimits(r.runCtx)
			}()
		} else {
			r.builds.pushLimits(ctx)
		}
	}
	if triggerClean {
		if r.runCtx != nil {
			r.jobsWG.Add(1)
			go func() {
				defer r.jobsWG.Done()
				r.runManualClean(r.runCtx)
			}()
		} else {
			r.runManualClean(ctx)
		}
	}
	return limitsChanged || triggerClean
}

func (r *Runner) applyRemoteCheckRequest(ctx context.Context, checkNow bool, checkID string) bool {
	if !checkNow || checkID == "" || len(checkID) > 128 || !safeJobIDRe.MatchString(checkID) {
		return false
	}
	var added bool
	r.diskSettingsMu.Lock()
	stCopy, dirty, err := updateDiskSettingsStateWithFallback(r.stateDir, r.diskSettings, r.diskSettingsDirty, func(st *diskSettingsState) bool {
		if slices.Contains(st.SeenCheckIDs, checkID) {
			return false
		}
		st.SeenCheckIDs = append(st.SeenCheckIDs, checkID)
		if len(st.SeenCheckIDs) > maxSeenCleanIDs {
			st.SeenCheckIDs = st.SeenCheckIDs[len(st.SeenCheckIDs)-maxSeenCleanIDs:]
		}
		added = true
		return true
	})
	r.diskSettings = stCopy
	r.diskSettingsDirty = dirty
	r.diskSettingsMu.Unlock()
	if err != nil {
		r.log.Warn("could not save program check request state", "err", err)
	}
	if !added {
		return false
	}
	if r.runCtx != nil {
		r.triggerProgramCheck()
	} else {
		r.checkPrograms(ctx)
	}
	return true
}

func diskSettingsLimitsEqual(a, b DiskSettings) bool {
	eq := func(x, y *int) bool {
		if (x == nil) != (y == nil) {
			return false
		}
		return x == nil || *x == *y
	}
	return eq(a.DiskLimitGB, b.DiskLimitGB) &&
		eq(a.WorktreeDays, b.WorktreeDays) &&
		eq(a.BuildDiskLimitGB, b.BuildDiskLimitGB) &&
		eq(a.BuildCopyHours, b.BuildCopyHours) &&
		eq(a.MinFreeGB, b.MinFreeGB)
}

func (r *Runner) runManualClean(ctx context.Context) {
	if !r.cleanNowRunning.CompareAndSwap(false, true) {
		return
	}
	defer r.cleanNowRunning.Store(false)
	r.cleanFinishedWorktrees(ctx)
	r.builds.cleanNow(ctx, true)
	r.pruneCodexPackages()
	r.gcIdleRepos(ctx)
	r.refreshDiskUsed(true)
	r.wakePoll()
}

func (r *Runner) diskReport() (used int64, runnerBytes, buildBytes, freeBytes, totalBytes *int64, buildReady bool) {
	rb := r.diskUsedBytes.Load()
	runnerBytes = &rb
	var bb int64
	bb, buildReady = r.builds.diskUsage()
	if buildReady {
		buildBytes = &bb
	}
	used = rb + bb
	if r.diskSpaceOK.Load() {
		f, tot := r.diskFreeBytes.Load(), r.diskTotalBytes.Load()
		if f >= 0 && tot > 0 {
			freeBytes, totalBytes = &f, &tot
		}
	}
	return used, runnerBytes, buildBytes, freeBytes, totalBytes, buildReady
}

func (r *Runner) checkDiskLow(ctx context.Context) bool {
	diskSpace := r.opts.DiskSpace
	if diskSpace == nil {
		diskSpace = diskSpaceBytes
	}
	free, total, err := diskSpace(r.opts.Dir)
	if err != nil || (free == 0 && total == 0) {
		r.diskSpaceOK.Store(false)
		return r.diskLow.Load()
	}
	if total <= math.MaxInt64 && free <= math.MaxInt64 {
		r.diskFreeBytes.Store(int64(free))
		r.diskTotalBytes.Store(int64(total))
		r.diskSpaceOK.Store(true)
	}
	eff := r.effectiveCfg()
	low := effectiveMinFreeBytes(total, eff.MinFreeGB)
	if eff.MinFreeGB == 0 && r.opts.MinDiskFreeBytes > 0 {
		low = r.opts.MinDiskFreeBytes
	}
	resume := resumeFreeThreshold(low, total, eff.MinFreeGB)

	switch {
	case !r.diskLow.Load() && free < low:
		r.diskLow.Store(true)
		r.log.Warn("disk space low, pausing new jobs and cleaning", "free_bytes", free, "min_free_bytes", low)
	case r.diskLow.Load() && free >= resume:
		r.diskLow.Store(false)
		r.log.Info("disk space recovered, resuming new jobs", "free_bytes", free, "resume_bytes", resume)
		return false
	case !r.diskLow.Load():
		return false
	}

	nowMS := r.now().UnixMilli()
	if prev := r.diskLowCleanAt.Load(); prev != 0 && nowMS-prev < diskLowCleanCooldown.Milliseconds() {
		return true
	}
	r.diskLowCleanAt.Store(nowMS)
	clean := func(ctx context.Context) {
		r.cleanFinishedWorktrees(ctx)
		r.builds.cleanNow(ctx, false)
		if free, total, err := diskSpace(r.opts.Dir); err == nil {
			if total > 0 && total <= math.MaxInt64 && free <= math.MaxInt64 {
				r.diskFreeBytes.Store(int64(free))
				r.diskTotalBytes.Store(int64(total))
				r.diskSpaceOK.Store(true)
			}
			if free >= resume && r.diskLow.CompareAndSwap(true, false) {
				r.log.Info("disk space recovered after cleanup, resuming new jobs", "free_bytes", free, "resume_bytes", resume)
				r.wakePoll()
			}
		}
	}
	// Cleaning takes a while; the poll goes on, so that running jobs stay connected.
	if r.runCtx == nil {
		clean(ctx)
		return r.diskLow.Load()
	}
	r.jobsWG.Add(1)
	go func() {
		defer r.jobsWG.Done()
		clean(r.runCtx)
	}()
	return true
}

func (r *Runner) isDiskLow() bool {
	return r.diskLow.Load()
}

func (r *Runner) unpushedWorktreesSnapshot() []UnpushedWorktree {
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		wtMap = maps.Clone(r.worktrees)
		r.wtMu.Unlock()
	}
	out := make([]UnpushedWorktree, 0, min(len(wtMap), maxUnpushedWorktrees))
	for _, rec := range wtMap {
		if rec.UnpushedReason == "" || rec.IssueKey == "" {
			continue
		}
		out = append(out, UnpushedWorktree{
			IssueKey: rec.IssueKey,
			Branch:   rec.Branch,
			Reason:   rec.UnpushedReason,
			Bytes:    max(0, rec.UnpushedBytes),
			Commits:  max(0, rec.UnpushedCommits),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IssueKey != out[j].IssueKey {
			return out[i].IssueKey < out[j].IssueKey
		}
		return out[i].Branch < out[j].Branch
	})
	if len(out) > maxUnpushedWorktrees {
		out = out[:maxUnpushedWorktrees]
	}
	return out
}

func (r *Runner) freeSlots() int {
	r.mu.Lock()
	paused := r.paused || r.shuttingDown || r.replaced || r.finishing
	free := r.maxJobs - len(r.active)
	r.mu.Unlock()
	if paused || free <= 0 || r.isDiskLow() {
		return 0
	}
	return free
}

// markProgramSignedOut clears cached signed_in immediately after a signed_out job end
// so the next poll cannot heal the server with a stale pre-check value.
func (r *Runner) markProgramSignedOut(name, detail string) {
	if name == "" {
		return
	}
	r.progMu.Lock()
	st, ok := r.programStatuses[name]
	if ok && st.SignedIn {
		st.SignedIn = false
		if detail != "" {
			st.Detail = singleLine(detail, 200)
		}
		r.programStatuses[name] = st
	}
	r.progMu.Unlock()
}

func (r *Runner) programStatusesSnapshot() map[string]program.Status {
	r.progMu.RLock()
	defer r.progMu.RUnlock()
	return maps.Clone(r.programStatuses)
}

func (r *Runner) programsCheckedAtSnapshot() *int64 {
	v := r.programsCheckedAt.Load()
	if v <= 0 {
		return nil
	}
	return &v
}

func (r *Runner) hasSignedOutInstalledProgram() bool {
	r.progMu.RLock()
	defer r.progMu.RUnlock()
	for _, st := range r.programStatuses {
		if st.Version != "" && !st.SignedIn && (st.SandboxOK == nil || *st.SandboxOK) {
			return true
		}
	}
	return false
}

func (r *Runner) programRefreshInterval() time.Duration {
	r.progMu.RLock()
	defer r.progMu.RUnlock()
	for _, st := range r.programStatuses {
		if st.Version == "" || !st.SignedIn {
			return r.opts.MissingProgramInterval
		}
	}
	return r.opts.SignedInProgramInterval
}

func (r *Runner) triggerProgramCheck() {
	r.progCheckPending.Store(true)
	select {
	case r.progWake <- struct{}{}:
	default:
	}
}

func (r *Runner) programRefreshLoop(ctx context.Context) {
	lastProbe := make(map[string]time.Time)
	r.seedSignedOutProbeTimes(lastProbe, r.now())
	nextFull := r.now().Add(r.jitter(r.programRefreshInterval()))
	for {
		now := r.now()
		wait := nextFull.Sub(now)
		if r.hasSignedOutInstalledProgram() && r.opts.SignedOutWatchInterval < wait {
			wait = r.opts.SignedOutWatchInterval
		}
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		woken := false
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-r.progWake:
			timer.Stop()
			woken = true
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		if woken {
			if !r.progCheckPending.Load() {
				continue
			}
			r.checkPrograms(ctx)
			r.seedSignedOutProbeTimes(lastProbe, r.now())
			nextFull = r.now().Add(r.jitter(r.programRefreshInterval()))
			continue
		}
		if !r.now().Before(nextFull) || r.progCheckPending.Load() {
			r.checkPrograms(ctx)
			r.seedSignedOutProbeTimes(lastProbe, r.now())
			nextFull = r.now().Add(r.jitter(r.programRefreshInterval()))
			continue
		}
		if r.watchSignedOutPrograms(ctx, lastProbe) || r.progCheckPending.Load() {
			r.checkPrograms(ctx)
			r.seedSignedOutProbeTimes(lastProbe, r.now())
			nextFull = r.now().Add(r.jitter(r.programRefreshInterval()))
		}
	}
}

func (r *Runner) seedSignedOutProbeTimes(lastProbe map[string]time.Time, now time.Time) {
	r.progMu.RLock()
	for name, st := range r.programStatuses {
		if st.Version != "" && !st.SignedIn && (st.SandboxOK == nil || *st.SandboxOK) {
			lastProbe[name] = now
		} else {
			delete(lastProbe, name)
		}
	}
	r.progMu.RUnlock()
}

func (r *Runner) watchSignedOutPrograms(ctx context.Context, lastProbe map[string]time.Time) bool {
	type candidate struct {
		name      string
		watcher   program.AuthWatcher
		prevStamp string
	}
	var cands []candidate
	r.progMu.RLock()
	for name, st := range r.programStatuses {
		if st.Version == "" || st.SignedIn || (st.SandboxOK != nil && !*st.SandboxOK) {
			continue
		}
		w, ok := r.programs[name].(program.AuthWatcher)
		if !ok {
			continue
		}
		cands = append(cands, candidate{name: name, watcher: w, prevStamp: r.authStamps[name]})
	}
	r.progMu.RUnlock()

	if len(cands) == 0 {
		return false
	}
	watchCtx := program.WithWallRunnerDir(ctx, r.opts.Dir)
	now := r.now()
	for _, c := range cands {
		if ctx.Err() != nil {
			return false
		}
		curStamp := c.watcher.AuthStamp()
		stampChanged := curStamp != c.prevStamp
		last := lastProbe[c.name]
		probeDue := (c.watcher.MayUseKeychain() || r.authRecheck[c.name]) && (last.IsZero() || now.Sub(last) >= r.opts.SignedOutProbeInterval)
		if !stampChanged && !probeDue {
			continue
		}
		lastProbe[c.name] = now
		signedIn, err := c.watcher.CheckSignedIn(watchCtx)
		if err == nil && signedIn {
			delete(r.authRecheck, c.name)
			return true
		}
		// A status command may write the watched files itself (OpenCode touches its
		// database on every start), so the stamp that counts is the one after it. A
		// sign-in that ended during the command is found by one more look later on.
		after := c.watcher.AuthStamp()
		r.progMu.Lock()
		r.authStamps[c.name] = after
		r.progMu.Unlock()
		if stampChanged && after != curStamp {
			r.authRecheck[c.name] = true
		} else {
			delete(r.authRecheck, c.name)
		}
	}
	return false
}

func (r *Runner) checkPrograms(ctx context.Context) {
	r.progCheckPending.Store(true)
	for {
		if !r.progChecking.CompareAndSwap(false, true) {
			return
		}
		for r.progCheckPending.Swap(false) {
			if ctx.Err() != nil {
				r.progChecking.Store(false)
				return
			}
			r.runProgramCheckOnce(ctx)
		}
		r.progChecking.Store(false)
		if !r.progCheckPending.Load() || ctx.Err() != nil {
			return
		}
	}
}

func (r *Runner) runProgramCheckOnce(ctx context.Context) {
	next := make(map[string]program.Status, len(r.programs))
	stamps := make(map[string]string, len(r.programs))
	sandbox := r.opts.CheckSandbox(ctx)
	checkCtx := program.WithWallProbe(program.WithWallRunnerDir(ctx, r.opts.Dir), sandbox)
	for name, prog := range r.programs {
		if ctx.Err() != nil {
			return
		}
		var stamp string
		if w, ok := prog.(program.AuthWatcher); ok {
			// Snapshot before Check so a sign-in finishing mid-check triggers the next watch tick.
			stamp = w.AuthStamp()
		}
		st, err := prog.Check(checkCtx)
		if err != nil {
			st = program.Status{Detail: singleLine(err.Error(), 200)}
		} else {
			program.ApplySandbox(name, &st, sandbox)
		}
		next[name] = st
		if st.Version != "" && !st.SignedIn {
			stamps[name] = stamp
		}
	}
	if ctx.Err() != nil {
		return
	}

	checkedAt := r.now().UnixMilli()
	prevHostnameBlocked := r.hostnameBlocked.Swap(sandbox.HostnameBlocked)
	if _, hasAntigravity := next[program.Antigravity]; hasAntigravity && sandbox.HostnameBlocked && !prevHostnameBlocked {
		r.log.Warn("sethostname is blocked inside nested sandbox namespaces; Antigravity shell commands cannot start until you take the new runner/seccomp-bwrap.json")
	}
	r.progMu.Lock()
	r.programStatuses = next
	r.authStamps = stamps
	r.programsCheckedAt.Store(checkedAt)
	r.progMu.Unlock()

	if !r.progCheckPending.Load() {
		r.wakePoll()
	}
}

func (r *Runner) cleanTempDirs() {
	tbl := ownerTableLockPath(r.stateDir)
	if entries, err := os.ReadDir(r.jobsDir); err == nil {
		for _, e := range entries {
			_, _ = repo.WithCleanOwnerLock(tbl, jobLockPath(r.stateDir, e.Name()), func() error {
				return repo.RemoveTree(filepath.Join(r.jobsDir, e.Name()))
			})
		}
	}
	if entries, err := os.ReadDir(r.syncDir); err == nil {
		for _, e := range entries {
			name := e.Name()
			if name == ".empty-home" || name == "snap-idx" {
				continue
			}
			if inst, ok := strings.CutPrefix(name, "run-"); ok && inst != "" {
				_, _ = repo.WithCleanOwnerLock(tbl, procLockPath(r.stateDir, inst), func() error {
					return repo.RemoveTree(filepath.Join(r.syncDir, name))
				})
				continue
			}
			_ = repo.RemoveTree(filepath.Join(r.syncDir, name))
		}
	}
}

func (r *Runner) maybeRecoverState(ctx context.Context) {
	if r.isFinishing() || r.isProxyBlocked() || ctx.Err() != nil {
		return
	}
	now := r.now()
	if !r.recoverStateAt.IsZero() && now.Sub(r.recoverStateAt) < r.opts.RecoverInterval {
		return
	}
	r.recoverStateAt = now
	r.recoverState(ctx)
}

func (r *Runner) recoverState(ctx context.Context) {
	if r.isFinishing() || r.isProxyBlocked() {
		return
	}
	states, err := listJobStates(r.stateDir)
	if err != nil {
		r.log.Warn("could not list saved job states", "err", err)
		return
	}
	for _, st := range states {
		if _, ok := r.acquireOwnedJobLock(st.JobID, false); !ok {
			continue
		}
		cur, exists, err := loadJobState(r.stateDir, st.JobID)
		if err != nil || !exists {
			r.releaseOwnedJobLock(st.JobID)
			continue
		}
		st = cur
		r.mu.Lock()
		skip := r.shuttingDown || r.replaced || r.finishing ||
			r.active[st.JobID] != nil || r.pendingEnds[st.JobID] != nil || r.orphanFlush[st.JobID] != nil
		r.mu.Unlock()
		if skip {
			r.releaseOwnedJobLock(st.JobID)
			continue
		}
		spoolPath, err := jobSpoolPath(r.stateDir, st.JobID)
		if err != nil {
			r.releaseOwnedJobLock(st.JobID)
			continue
		}
		spool, _, err := newStepSpool(spoolPath, r.opts.SpoolBytes, r.opts.SpoolSteps)
		if err != nil {
			r.releaseOwnedJobLock(st.JobID)
			continue
		}
		if st.PendingEnd != nil {
			pe := &pendingEnd{jobID: st.JobID, attempt: st.Attempt, state: st, spool: spool}
			r.mu.Lock()
			r.pendingEnds[st.JobID] = pe
			r.mu.Unlock()
			flushCtx, cancel := context.WithTimeout(ctx, r.opts.ShutdownFlushTimeout)
			r.flushOnePendingEnd(flushCtx, st.JobID)
			cancel()
			continue
		}
		if (st.Session != "" && st.Session != st.SessionSynced) || len(st.PendingInputsAck) > 0 || spool.Len() > 0 {
			flushCtx, cancel := context.WithTimeout(ctx, r.opts.ShutdownFlushTimeout)
			r.flushOrphan(flushCtx, &st, spool)
			cancel()
		}
		if spool.Len() == 0 && len(st.PendingInputsAck) == 0 && (st.Session == "" || st.Session == st.SessionSynced) {
			spool.Remove()
			removeJobState(r.stateDir, st.JobID)
			r.releaseOwnedJobLock(st.JobID)
		} else {
			r.mu.Lock()
			r.orphanFlush[st.JobID] = &pendingEnd{jobID: st.JobID, attempt: st.Attempt, state: st, spool: spool}
			r.mu.Unlock()
		}
	}
}

func (r *Runner) hasOrphanFlushes() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.orphanFlush) > 0
}

func (r *Runner) flushOrphans(ctx context.Context) {
	r.mu.Lock()
	ids := make([]string, 0, len(r.orphanFlush))
	for id := range r.orphanFlush {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		pe, ok := r.orphanFlush[id]
		_, active := r.active[id]
		r.mu.Unlock()
		if !ok || active {
			continue
		}
		pe.mu.Lock()
		r.flushOrphan(ctx, &pe.state, pe.spool)
		done := pe.spool.Len() == 0 && len(pe.state.PendingInputsAck) == 0 && (pe.state.Session == "" || pe.state.Session == pe.state.SessionSynced)
		pe.mu.Unlock()
		if done {
			pe.spool.Remove()
			removeJobState(r.stateDir, id)
			releaseLock := false
			r.mu.Lock()
			if r.orphanFlush[id] == pe {
				delete(r.orphanFlush, id)
				releaseLock = r.active[id] == nil && r.pendingEnds[id] == nil
			}
			r.mu.Unlock()
			if releaseLock {
				r.releaseOwnedJobLock(id)
			}
		}
	}
}

func (r *Runner) flushOrphan(ctx context.Context, st *jobState, spool *stepSpool) {
	if r.isProxyBlocked() {
		return
	}
	if st.Session != "" && st.Session != st.SessionSynced {
		err := r.client.SetSession(ctx, st.JobID, SessionRequest{Attempt: st.Attempt, Session: st.Session})
		if errors.Is(err, ErrReplaced) {
			r.triggerReplaced()
			return
		}
		if errors.Is(err, ErrStopped) {
			st.SessionSynced = st.Session
			st.PendingInputsAck = nil
			spool.Remove()
			removeJobState(r.stateDir, st.JobID)
			return
		}
		if err == nil || isPermanentClientError(err) {
			st.SessionSynced = st.Session
			_ = saveJobState(r.stateDir, *st)
		}
	}
	if len(st.PendingInputsAck) > 0 {
		err := r.client.AckInputs(ctx, st.JobID, InputsAckRequest{Delivered: slices.Clone(st.PendingInputsAck)})
		if errors.Is(err, ErrReplaced) {
			r.triggerReplaced()
			return
		}
		if errors.Is(err, ErrStopped) {
			st.SessionSynced = st.Session
			st.PendingInputsAck = nil
			spool.Remove()
			removeJobState(r.stateDir, st.JobID)
			return
		}
		if err == nil || isPermanentClientError(err) {
			st.PendingInputsAck = nil
			_ = saveJobState(r.stateDir, *st)
		}
	}
	if err := r.flushSpoolSteps(ctx, st.JobID, st.Attempt, spool); err != nil {
		if errors.Is(err, ErrReplaced) {
			r.triggerReplaced()
			return
		}
		if errors.Is(err, ErrStopped) {
			st.SessionSynced = st.Session
			st.PendingInputsAck = nil
			spool.Remove()
			removeJobState(r.stateDir, st.JobID)
		}
	}
}

func (r *Runner) resolveWorktreeKey(job Job, review bool) string {
	if job.Repo != nil && job.Issue.ID != "" {
		wtMap, err := r.readWorktrees()
		if err != nil {
			r.wtMu.Lock()
			wtMap = maps.Clone(r.worktrees)
			r.wtMu.Unlock()
		}
		for _, rec := range wtMap {
			if rec.Displaced || rec.isReview() != review {
				continue
			}
			if rec.IssueID == job.Issue.ID && rec.Branch == job.Repo.Branch {
				return rec.storageKey()
			}
		}
	}
	branch := ""
	if job.Repo != nil {
		branch = job.Repo.Branch
	}
	return repo.WorktreeKey(job.Issue.Key, job.Issue.ID, branch, job.Issue.FormerKeys, review)
}

func (r *Runner) recordDisplacedWorktree(wtKey string, disp *repo.DisplacedWorktree, fallbackIssueKey string) {
	err := r.updateWorktrees(func(list map[string]worktreeRecord) bool {
		prev := list[wtKey]
		delete(list, wtKey)
		rec := worktreeRecord{
			IssueID:         disp.IssueID,
			IssueKey:        disp.IssueKey,
			FormerKeys:      slices.Clone(disp.FormerKeys),
			WorktreeKey:     disp.WorktreeKey,
			RepoID:          disp.RepoID,
			RepoName:        disp.RepoName,
			Branch:          disp.Branch,
			DefaultBranch:   disp.DefaultBranch,
			BaseOID:         disp.BaseOID,
			RemoteOID:       disp.RemoteOID,
			Review:          disp.ReadOnly,
			Displaced:       true,
			FinishedAt:      disp.FinishedAt,
			UnpushedReason:  disp.Reason,
			UnpushedBytes:   disp.Bytes,
			UnpushedCommits: disp.Commits,
		}
		if rec.IssueKey == "" {
			if prev.IssueKey != "" {
				rec.IssueKey = prev.IssueKey
			} else {
				rec.IssueKey = fallbackIssueKey
			}
		}
		if rec.FinishedAt == 0 {
			rec.FinishedAt = r.now().UnixMilli()
		}
		list[disp.WorktreeKey] = rec
		return true
	})
	if err != nil {
		r.log.Warn("could not save displaced worktree record", "err", err)
	}
}

func (r *Runner) dropWorktreeRecord(wtKey string) {
	r.dropWorktreeRecordExcept(wtKey, "")
}

func (r *Runner) dropWorktreeRecordExcept(wtKey, keepSession string) {
	var prev worktreeRecord
	var ok bool
	err := r.updateWorktrees(func(list map[string]worktreeRecord) bool {
		prev, ok = list[wtKey]
		if !ok {
			return false
		}
		delete(list, wtKey)
		return true
	})
	if err != nil {
		r.log.Warn("could not save worktree index", "err", err)
	}
	if !ok {
		return
	}
	if keepSession != "" {
		prev.Transcripts = slices.DeleteFunc(slices.Clone(prev.Transcripts), func(tr transcriptRef) bool {
			return tr.SessionID == keepSession
		})
	}
	r.removeTranscripts(prev)
}

func (r *Runner) saveWorktreeRecord(rec worktreeRecord) {
	key := rec.storageKey()
	err := r.updateWorktrees(func(list map[string]worktreeRecord) bool {
		if prev, ok := list[key]; ok {
			sameIdentity := !prev.Displaced &&
				prev.IssueID == rec.IssueID &&
				repo.SameRepo(prev.RepoID, prev.RepoName, rec.RepoID, rec.RepoName) &&
				prev.Branch == rec.Branch
			if sameIdentity {
				if rec.BaseOID == "" {
					rec.BaseOID = prev.BaseOID
				}
				if rec.RemoteOID == "" {
					rec.RemoteOID = prev.RemoteOID
				}
				if rec.PushedHeadSHA == "" {
					rec.PushedHeadSHA = prev.PushedHeadSHA
				}
				if len(rec.CreatedCommits) == 0 && prev.IssueID != "" && len(prev.CreatedCommits) > 0 {
					rec.CreatedCommits = slices.Clone(prev.CreatedCommits)
				}
				if rec.ProjectID == "" {
					rec.ProjectID = prev.ProjectID
				}
				for _, tr := range prev.Transcripts {
					if !slices.Contains(rec.Transcripts, tr) {
						rec.Transcripts = append(rec.Transcripts, tr)
					}
				}
				if rec.MergeSecondParent == "" && len(rec.ConflictFiles) == 0 {
					rec.MergeSecondParent = prev.MergeSecondParent
					rec.ConflictBranch = prev.ConflictBranch
					rec.ConflictFiles = slices.Clone(prev.ConflictFiles)
					rec.ConflictState = maps.Clone(prev.ConflictState)
					rec.ConflictRenames = cloneConflictRenames(prev.ConflictRenames)
				}
			}
		}
		list[key] = rec
		return true
	})
	if err != nil {
		r.log.Warn("could not save worktree index", "err", err)
	}
}

func (r *Runner) hasWorktreeRecord(wtKey string) bool {
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		defer r.wtMu.Unlock()
		_, ok := r.worktrees[wtKey]
		return ok
	}
	_, ok := wtMap[wtKey]
	return ok
}

// removeTranscripts deletes what the programs saved about a removed worktree. Call it before
// endClean, so that no new job of the same issue has begun yet.
func (r *Runner) removeTranscripts(rec worktreeRecord) {
	wtPath, err := r.repo.WorktreePath(rec.storageKey())
	if err != nil {
		return
	}
	for _, tr := range rec.Transcripts {
		program.RemoveTranscript(tr.Program, r.opts.Dir, rec.ProjectID, wtPath, tr.SessionID)
	}
}

func (r *Runner) worktreePushedHead(wtKey string, job Job) string {
	if job.Repo == nil || wtKey == "" {
		return ""
	}
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		rec, ok := r.worktrees[wtKey]
		r.wtMu.Unlock()
		if !ok {
			return ""
		}
		return matchingWorktreePushedHead(rec, job)
	}
	rec, ok := wtMap[wtKey]
	if !ok {
		return ""
	}
	return matchingWorktreePushedHead(rec, job)
}

func sameWorktreeJob(rec worktreeRecord, job Job) bool {
	if rec.Displaced || rec.IssueID == "" || job.Repo == nil {
		return false
	}
	repoID := repo.RepoIdentity(job.Repo.GitHubID, job.Repo.Name)
	return rec.IssueID == job.Issue.ID &&
		repo.SameRepo(rec.RepoID, rec.RepoName, repoID, job.Repo.Name) &&
		rec.Branch == job.Repo.Branch
}

func matchingWorktreePushedHead(rec worktreeRecord, job Job) string {
	if rec.Displaced || rec.PushedHeadSHA == "" || job.Repo == nil {
		return ""
	}
	repoID := repo.RepoIdentity(job.Repo.GitHubID, job.Repo.Name)
	if rec.IssueID != job.Issue.ID ||
		!repo.SameRepo(rec.RepoID, rec.RepoName, repoID, job.Repo.Name) ||
		rec.Branch != job.Repo.Branch {
		return ""
	}
	return rec.PushedHeadSHA
}

func mergeCommitLists(prev, cur []string, limit int) []string {
	seen := make(map[string]struct{}, len(prev)+len(cur))
	out := make([]string, 0, len(prev)+len(cur))
	for _, list := range [][]string{prev, cur} {
		for _, raw := range list {
			sha := strings.ToLower(strings.TrimSpace(raw))
			if sha == "" {
				continue
			}
			if _, dup := seen[sha]; dup {
				continue
			}
			seen[sha] = struct{}{}
			out = append(out, sha)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (r *Runner) worktreeCreatedCommits(wtKey string, job Job) []string {
	if job.Repo == nil || wtKey == "" {
		return nil
	}
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		rec, ok := r.worktrees[wtKey]
		r.wtMu.Unlock()
		if !ok || !sameWorktreeJob(rec, job) {
			return nil
		}
		return slices.Clone(rec.CreatedCommits)
	}
	rec, ok := wtMap[wtKey]
	if !ok || !sameWorktreeJob(rec, job) {
		return nil
	}
	return slices.Clone(rec.CreatedCommits)
}

func (r *Runner) recordWorktreeCreatedCommit(wtKey string, job Job, baseOID, remoteOID, oid string) {
	oid = strings.ToLower(strings.TrimSpace(oid))
	if job.Repo == nil || wtKey == "" || oid == "" || job.Issue.ID == "" {
		return
	}
	err := r.updateWorktrees(func(list map[string]worktreeRecord) bool {
		rec, ok := list[wtKey]
		if !ok || !sameWorktreeJob(rec, job) {
			rec = worktreeRecord{
				IssueID:       job.Issue.ID,
				IssueKey:      job.Issue.Key,
				FormerKeys:    slices.Clone(job.Issue.FormerKeys),
				WorktreeKey:   wtKey,
				ProjectID:     program.SessionProjectID(job.Project.ID, job.Project.Key),
				RepoID:        repo.RepoIdentity(job.Repo.GitHubID, job.Repo.Name),
				RepoName:      job.Repo.Name,
				Branch:        job.Repo.Branch,
				DefaultBranch: job.Repo.DefaultBranch,
				BaseOID:       baseOID,
				RemoteOID:     remoteOID,
				LastJobID:     job.ID,
			}
		} else {
			if rec.BaseOID == "" {
				rec.BaseOID = baseOID
			}
			if rec.RemoteOID == "" {
				rec.RemoteOID = remoteOID
			}
		}
		merged := mergeCommitLists(rec.CreatedCommits, []string{oid}, maxCreatedCommits)
		if slices.Equal(rec.CreatedCommits, merged) {
			return false
		}
		rec.CreatedCommits = merged
		list[wtKey] = rec
		return true
	})
	if err != nil {
		r.log.Warn("could not save created commit in worktree index", "err", err)
	}
}

func (r *Runner) clearWorktreeCreatedCommits(wtKey string, job Job, reported []string) {
	if job.Repo == nil || wtKey == "" || len(reported) == 0 {
		return
	}
	drop := make(map[string]struct{}, len(reported))
	for _, raw := range reported {
		if sha := strings.ToLower(strings.TrimSpace(raw)); sha != "" {
			drop[sha] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return
	}
	err := r.updateWorktrees(func(list map[string]worktreeRecord) bool {
		rec, ok := list[wtKey]
		if !ok || !sameWorktreeJob(rec, job) || len(rec.CreatedCommits) == 0 {
			return false
		}
		kept := slices.DeleteFunc(slices.Clone(rec.CreatedCommits), func(sha string) bool {
			_, found := drop[strings.ToLower(strings.TrimSpace(sha))]
			return found
		})
		if len(kept) == len(rec.CreatedCommits) {
			return false
		}
		if len(kept) == 0 {
			kept = nil
		}
		rec.CreatedCommits = kept
		list[wtKey] = rec
		return true
	})
	if err != nil {
		r.log.Warn("could not clear reported commits from worktree index", "err", err)
	}
}

func (r *Runner) worktreeConflicts(wtKey string) (string, []string) {
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		wtMap = maps.Clone(r.worktrees)
		r.wtMu.Unlock()
	}
	rec, ok := wtMap[wtKey]
	if !ok {
		return "", nil
	}
	return rec.MergeSecondParent, slices.Clone(rec.ConflictFiles)
}

func (r *Runner) worktreeConflictBranch(wtKey string) string {
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		wtMap = maps.Clone(r.worktrees)
		r.wtMu.Unlock()
	}
	return wtMap[wtKey].ConflictBranch
}

func (r *Runner) worktreeConflictState(wtKey string) map[string]string {
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		wtMap = maps.Clone(r.worktrees)
		r.wtMu.Unlock()
	}
	return maps.Clone(wtMap[wtKey].ConflictState)
}

func cloneConflictRenames(src map[string][]string) map[string][]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string][]string, len(src))
	for k, v := range src {
		out[k] = slices.Clone(v)
	}
	return out
}

func (r *Runner) worktreeConflictRenames(wtKey string) map[string][]string {
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		wtMap = maps.Clone(r.worktrees)
		r.wtMu.Unlock()
	}
	return cloneConflictRenames(wtMap[wtKey].ConflictRenames)
}

func (r *Runner) setWorktreeConflicts(wtKey string, job Job, secondParent, conflictBranch string, files []string, state map[string]string, renames map[string][]string) {
	err := r.updateWorktrees(func(list map[string]worktreeRecord) bool {
		rec := list[wtKey]
		rec.IssueID = job.Issue.ID
		rec.IssueKey = job.Issue.Key
		rec.FormerKeys = slices.Clone(job.Issue.FormerKeys)
		rec.WorktreeKey = wtKey
		if job.Repo != nil {
			rec.RepoID = repo.RepoIdentity(job.Repo.GitHubID, job.Repo.Name)
			rec.RepoName = job.Repo.Name
			rec.Branch = job.Repo.Branch
			rec.DefaultBranch = job.Repo.DefaultBranch
		}
		rec.LastJobID = job.ID
		rec.MergeSecondParent = secondParent
		rec.ConflictBranch = conflictBranch
		rec.ConflictFiles = slices.Clone(files)
		rec.ConflictState = maps.Clone(state)
		rec.ConflictRenames = cloneConflictRenames(renames)
		list[wtKey] = rec
		return true
	})
	if err != nil {
		r.log.Warn("could not save worktree index", "err", err)
	}
}

func (r *Runner) clearWorktreeConflicts(issueKey string) {
	err := r.updateWorktrees(func(list map[string]worktreeRecord) bool {
		rec, ok := list[issueKey]
		if !ok || (rec.MergeSecondParent == "" && rec.ConflictBranch == "" && len(rec.ConflictFiles) == 0 && len(rec.ConflictState) == 0 && len(rec.ConflictRenames) == 0) {
			return false
		}
		rec.MergeSecondParent = ""
		rec.ConflictBranch = ""
		rec.ConflictFiles = nil
		rec.ConflictState = nil
		rec.ConflictRenames = nil
		list[issueKey] = rec
		return true
	})
	if err != nil {
		r.log.Warn("could not save worktree index", "err", err)
	}
}

func (r *Runner) ensureDiskRoom() {
	size, err := repo.DirSize(r.opts.Dir)
	limit := r.effectiveCfg().diskLimitBytes()
	if err != nil {
		r.log.Warn("could not measure runner disk usage", "err", err, "bytes", size)
	}
	if size < limit {
		return
	}
	r.cleanupWorktrees(context.Background(), true)
}

func (r *Runner) maybeCleanup() {
	if r.isFinishing() {
		return
	}
	ctx := r.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	r.cleanupWorktrees(ctx, false)
	r.builds.cleanNow(ctx, false)
	r.pruneCodexPackages()
	r.gcIdleRepos(ctx)
}

func (r *Runner) gcIdleRepos(ctx context.Context) {
	if ctx.Err() != nil || r.repo == nil || r.isFinishing() {
		return
	}
	if !r.gcRunning.CompareAndSwap(false, true) {
		return
	}
	defer r.gcRunning.Store(false)

	repos, err := r.repo.ListBareRepos()
	if err != nil || len(repos) == 0 {
		return
	}
	tbl := ownerTableLockPath(r.stateDir)
	nowMS := r.now().UnixMilli()
	cutoff := nowMS - repoGCInterval.Milliseconds()
	for _, name := range repos {
		if ctx.Err() != nil {
			break
		}
		curGC := readRepoGCStateLocked(r.stateDir)
		r.repoGCMu.Lock()
		r.repoGC = maps.Clone(curGC)
		last := curGC[name]
		r.repoGCMu.Unlock()
		if last > 0 && last > cutoff {
			continue
		}
		var (
			ran         bool
			gcErr       error
			beforeBytes int64
			afterBytes  int64
			dur         time.Duration
		)
		repoDir := filepath.Join(r.reposDir, filepath.FromSlash(name)+".git")
		// Serialize gc per repository without waiting for jobs to leave the repo idle;
		// GCBareRepo itself takes the non-blocking repo-op lock so active fetches win.
		busy, lockErr := repo.WithCleanOwnerLock(tbl, repoGCLockPath(r.stateDir, name), func() error {
			beforeBytes, _ = repo.DirSize(repoDir)
			start := time.Now()
			ran, gcErr = r.repo.GCBareRepo(ctx, name)
			dur = time.Since(start)
			if ran {
				afterBytes, _ = repo.DirSize(repoDir)
			}
			return nil
		})
		if ctx.Err() != nil {
			break
		}
		if lockErr != nil || busy {
			continue
		}
		if ran {
			r.log.Info("packed bare repository", "repo", name, "before_bytes", beforeBytes, "after_bytes", afterBytes, "duration_ms", dur.Milliseconds())
		}
		if gcErr != nil {
			r.log.Warn("git gc failed for bare repository", "repo", name, "err", gcErr)
		}
		// A failure also waits for the next day, else every end of a job would try again.
		if ran || gcErr != nil {
			ts := r.now().UnixMilli()
			updated, err := updateRepoGCState(r.stateDir, func(st map[string]int64) bool {
				st[name] = ts
				return true
			})
			if err != nil {
				r.log.Warn("could not save repo gc state", "err", err)
			} else {
				r.repoGCMu.Lock()
				r.repoGC = maps.Clone(updated)
				r.repoGCMu.Unlock()
			}
		}
	}
}

func (r *Runner) pruneCodexPackages() {
	shareDir := r.codexShareDir
	if shareDir == "" {
		var err error
		shareDir, err = DefaultShareDir()
		if err != nil {
			return
		}
	}
	binDir := r.codexBinDir
	if binDir == "" {
		var err error
		binDir, err = DefaultBinDir()
		if err != nil {
			return
		}
	}
	keepDirs := map[string]bool{}
	r.mu.Lock()
	for _, rj := range r.active {
		if rj.job.Program != program.Codex {
			continue
		}
		rj.stateMu.Lock()
		dir := rj.codexDir
		rj.stateMu.Unlock()
		if dir == "" {
			// Skip pruning when an active Codex job's package directory is unknown.
			r.mu.Unlock()
			return
		}
		keepDirs[dir] = true
	}
	r.mu.Unlock()
	pendingLock, ok, err := repo.TryLockFile(codexPendingLockPath(r.stateDir))
	if err != nil || !ok {
		return
	}
	defer pendingLock.Unlock()
	guard := func(dir string) func() {
		fl, ok, err := repo.TryLockFile(codexLockPath(r.stateDir, dir))
		if err != nil || !ok {
			return nil
		}
		return fl.Unlock
	}
	if removed := pruneOldCodexVersionsWithGuard(shareDir, binDir, keepDirs, guard); len(removed) > 0 {
		r.log.Info("removed old codex packages", "count", len(removed))
	}
}

const diskRefreshInterval = 5 * time.Minute

func (r *Runner) refreshDiskUsed(force bool) {
	now := r.now().UnixMilli()
	prev := r.diskCheckedAt.Load()
	if !force && prev > 0 && now-prev < diskRefreshInterval.Milliseconds() {
		return
	}
	size, err := repo.DirSize(r.opts.Dir)
	if err != nil {
		r.log.Warn("could not measure runner disk usage", "err", err, "bytes", size)
	}
	if size >= 0 && (err == nil || size > 0) {
		r.diskUsedBytes.Store(size)
		r.diskCheckedAt.Store(now)
	}
}

func (r *Runner) tryBeginClean(issueKey string) (chan struct{}, bool) {
	return r.tryBeginCleanFor(issueKey, issueKey)
}

func (r *Runner) tryBeginCleanFor(issueLockKey, wtKey string) (chan struct{}, bool) {
	r.wtMu.Lock()
	if issueLockKey != "" && (r.inUseIssues[issueLockKey] != "" || r.inUseGitActions[issueLockKey] != "") {
		r.wtMu.Unlock()
		return nil, false
	}
	if wtKey != "" && r.inUseWorktrees[wtKey] != "" {
		r.wtMu.Unlock()
		return nil, false
	}
	if _, already := r.cleaningIssues[wtKey]; already {
		r.wtMu.Unlock()
		return nil, false
	}
	done := make(chan struct{})
	r.cleaningIssues[wtKey] = done
	r.wtMu.Unlock()

	tbl := ownerTableLockPath(r.stateDir)
	var pair cleanLockPair
	if issueLockKey != "" {
		fl, ok, err := repo.AcquireOwnerLock(tbl, issueLockPath(r.stateDir, issueLockKey), false)
		if err != nil || !ok {
			r.endClean(wtKey, done)
			return nil, false
		}
		pair.issue = fl
	}
	if wtKey != "" {
		fl, ok, err := repo.AcquireOwnerLock(tbl, wtLockPath(r.stateDir, wtKey), false)
		if err != nil || !ok {
			if pair.issue != nil {
				repo.ReleaseOwnerLock(tbl, pair.issue)
			}
			r.endClean(wtKey, done)
			return nil, false
		}
		pair.wt = fl
	}
	r.ownerMu.Lock()
	r.cleanLocks[wtKey] = pair
	r.ownerMu.Unlock()
	return done, true
}

func (r *Runner) endClean(issueKey string, done chan struct{}) {
	r.ownerMu.Lock()
	pair := r.cleanLocks[issueKey]
	delete(r.cleanLocks, issueKey)
	r.ownerMu.Unlock()
	tbl := ownerTableLockPath(r.stateDir)
	if pair.wt != nil {
		repo.ReleaseOwnerLock(tbl, pair.wt)
	}
	if pair.issue != nil {
		repo.ReleaseOwnerLock(tbl, pair.issue)
	}
	r.wtMu.Lock()
	if r.cleaningIssues[issueKey] == done {
		delete(r.cleaningIssues, issueKey)
	}
	r.wtMu.Unlock()
	close(done)
}

func (r *Runner) cleanupWorktrees(ctx context.Context, forceLimit bool) {
	r.cleanupWorktreesTo(ctx, forceLimit, r.effectiveCfg().diskLimitBytes())
}

// cleanFinishedWorktrees removes all clean worktrees of finished jobs, whatever their
// age and the size of the folder.
func (r *Runner) cleanFinishedWorktrees(ctx context.Context) {
	r.cleanupWorktreesTo(ctx, true, 0)
}

func (r *Runner) cleanupWorktreesTo(ctx context.Context, forceLimit bool, limitBytes int64) {
	eff := r.effectiveCfg()
	maxAge := time.Duration(eff.worktreeDays()) * 24 * time.Hour
	copyMaxAge := time.Duration(eff.buildCopyHours()) * time.Hour
	now := r.now()
	cutoff := now.Add(-maxAge).UnixMilli()
	copyCutoff := now.Add(-copyMaxAge).UnixMilli()

	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		wtMap = maps.Clone(r.worktrees)
		r.wtMu.Unlock()
	}
	snapshot := make([]worktreeRecord, 0, len(wtMap))
	for _, rec := range wtMap {
		if rec.FinishedAt != 0 {
			snapshot = append(snapshot, rec)
		}
	}

	removedKeys := make(map[string]bool)

	removeRec := func(rec worktreeRecord) (bool, int64, string, error) {
		if rec.Displaced && (rec.RepoName == "" || rec.Branch == "") {
			return false, 0, rec.UnpushedReason, nil
		}
		if rec.UnpushedReason == "missing worktree record" {
			return false, 0, rec.UnpushedReason, nil
		}
		if rec.isReview() {
			return r.repo.RemoveReadOnlyWorktree(ctx, rec.storageKey())
		}
		if r.hasOtherWorktreeForBranch(rec.storageKey(), rec.RepoName, rec.Branch) {
			return r.repo.RemoveWorktreeKeepRefFor(ctx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.storageKey(), rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys)
		}
		return r.repo.RemoveWorktreeAtFor(ctx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.storageKey(), rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys)
	}

	deleteRecord := func(key string) {
		if err := r.updateWorktrees(func(list map[string]worktreeRecord) bool {
			if _, ok := list[key]; !ok {
				return false
			}
			delete(list, key)
			return true
		}); err != nil {
			r.log.Warn("could not save worktree index", "err", err)
		}
	}
	updateUnpushed := func(key, reason string, size int64, commits int) {
		if err := r.updateWorktrees(func(list map[string]worktreeRecord) bool {
			cur, exists := list[key]
			if !exists {
				return false
			}
			if cur.UnpushedReason == reason && cur.UnpushedBytes == size && cur.UnpushedCommits == commits {
				return false
			}
			cur.UnpushedReason = reason
			cur.UnpushedBytes = size
			cur.UnpushedCommits = commits
			list[key] = cur
			return true
		}); err != nil {
			r.log.Warn("could not save worktree index", "err", err)
		}
	}

	// Runners up to 2.4.4 wrote this reason for every branch named after the ID of its issue.
	// Commits that were not pushed may have reached the default branch in another way since then.
	// Look again, so that the list of unsaved work holds only what is unsaved.
	for _, rec := range snapshot {
		if rec.UnpushedReason != repo.InvalidBranchReason && rec.UnpushedReason != repo.UnpushedCommitsReason || rec.isReview() {
			continue
		}
		unpushed, reason, err := r.repo.CheckUnpushedFor(ctx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.storageKey(), rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys)
		switch {
		case !unpushed:
			updateUnpushed(rec.storageKey(), "", 0, 0)
		case err != nil && reason == rec.UnpushedReason:
			r.log.Warn("could not check worktree for unsaved work", "issue", rec.storageKey(), "err", err)
		default:
			// Runners up to 2.2.1 wrote no number, and a removal is refused when more commits are found than shown.
			commits := r.repo.CountUnpushedCommitsFor(ctx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys)
			updateUnpushed(rec.storageKey(), reason, rec.UnpushedBytes, commits)
		}
	}

	// Pass 1: remove finished worktrees older than WorktreeDays.
	var (
		pass1Removed int
		pass1Freed   int64
	)
	for _, rec := range snapshot {
		if rec.FinishedAt > cutoff {
			continue
		}
		key := rec.storageKey()
		done, ok := r.tryBeginCleanFor(rec.lockKey(), key)
		if !ok {
			continue
		}
		removed, freed, reason, err := removeRec(rec)
		if removed {
			r.removeTranscripts(rec)
			if !rec.isReview() {
				r.builds.removeWorkCopy(ctx, key)
			}
			deleteRecord(key)
			removedKeys[key] = true
			pass1Removed++
			pass1Freed += freed
		}
		r.endClean(key, done)
		if removed {
			continue
		}
		if reason != "" {
			if !rec.isReview() && !r.builds.hasJobOrBuild(key) && rec.FinishedAt <= copyCutoff {
				r.builds.removeWorkCopy(ctx, key)
			}
			var size int64
			if wtPath, pathErr := r.repo.WorktreePath(key); pathErr == nil {
				if sz, szErr := repo.DirSize(wtPath); szErr == nil && sz >= 0 {
					size = sz
				}
			}
			commits := r.repo.CountUnpushedCommitsFor(ctx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys)
			if reason != rec.UnpushedReason || size != rec.UnpushedBytes || commits != rec.UnpushedCommits {
				updateUnpushed(key, reason, size, commits)
			}
			if reason != rec.UnpushedReason {
				r.log.Warn("keeping worktree with unsaved work", "issue", key, "reason", reason, "bytes", size, "err", err)
			}
		}
	}
	if pass1Removed > 0 {
		r.log.Info("removed expired worktrees", "count", pass1Removed, "bytes", pass1Freed)
	}

	// Pass 2: measure folder size once and subtract freed bytes after each removal.
	size, err := repo.DirSize(r.opts.Dir)
	if err != nil {
		r.log.Warn("could not measure runner disk usage", "err", err, "bytes", size)
	}
	hasSize := size >= 0 && (err == nil || size > 0)
	if hasSize {
		r.diskUsedBytes.Store(size)
		r.diskCheckedAt.Store(r.now().UnixMilli())
	}
	if (hasSize && size >= limitBytes) || forceLimit {
		var (
			candidates   []worktreeRecord
			pass2Removed int
			pass2Freed   int64
		)
		for _, rec := range snapshot {
			if removedKeys[rec.storageKey()] {
				continue
			}
			candidates = append(candidates, rec)
		}
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].FinishedAt < candidates[j].FinishedAt
		})
		for _, rec := range candidates {
			if hasSize && limitBytes > 0 && size < limitBytes {
				break
			}
			key := rec.storageKey()
			done, ok := r.tryBeginCleanFor(rec.lockKey(), key)
			if !ok {
				continue
			}
			removed, freed, reason, rmErr := removeRec(rec)
			if removed {
				r.removeTranscripts(rec)
				if !rec.isReview() {
					r.builds.removeWorkCopy(ctx, key)
				}
				deleteRecord(key)
				pass2Removed++
				pass2Freed += freed
				if hasSize {
					size = max(0, size-freed)
				}
			}
			r.endClean(key, done)
			if removed {
				continue
			}
			if reason != "" {
				if !rec.isReview() && !r.builds.hasJobOrBuild(key) {
					r.builds.removeWorkCopy(ctx, key)
				}
				var szBytes int64
				if wtPath, pathErr := r.repo.WorktreePath(key); pathErr == nil {
					if sz, szErr := repo.DirSize(wtPath); szErr == nil && sz >= 0 {
						szBytes = sz
					}
				}
				commits := r.repo.CountUnpushedCommitsFor(ctx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys)
				if reason != rec.UnpushedReason || szBytes != rec.UnpushedBytes || commits != rec.UnpushedCommits {
					updateUnpushed(key, reason, szBytes, commits)
				}
				if reason != rec.UnpushedReason {
					r.log.Warn("keeping worktree with unsaved work", "issue", key, "reason", reason, "bytes", szBytes, "err", rmErr)
				}
			}
		}
		if pass2Removed > 0 {
			r.log.Info("removed worktrees for disk limit", "count", pass2Removed, "bytes", pass2Freed, "remaining_bytes", size, "limit_bytes", limitBytes)
		}
		if hasSize && limitBytes > 0 && size >= limitBytes {
			var keptCount int
			var keptBytes int64
			if curMap, readErr := r.readWorktrees(); readErr == nil {
				for _, rec := range curMap {
					if rec.UnpushedReason != "" {
						keptCount++
						keptBytes += max(0, rec.UnpushedBytes)
					}
				}
			}
			r.log.Warn("runner disk usage is over limit", "bytes", size, "limit_bytes", limitBytes, "kept_count", keptCount, "kept_bytes", keptBytes)
		}
		if hasSize {
			r.diskUsedBytes.Store(max(0, size))
			r.diskCheckedAt.Store(r.now().UnixMilli())
		}
	}

	var sizePtr *int64
	if hasSize {
		sizePtr = &size
	}
	r.cleanupSessions(ctx, cutoff, sizePtr, limitBytes)
}

// cleanupSessions removes per-project program session folders under state/sessions
// older than the worktree age limit, and oldest inactive ones when still over limitBytes.
func (r *Runner) cleanupSessions(ctx context.Context, cutoffMS int64, size *int64, limitBytes int64) {
	root := filepath.Join(r.stateDir, "sessions")
	projEntries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	activeProjects := map[string]bool{}
	r.mu.Lock()
	for _, rj := range r.active {
		if pid := program.SessionProjectID(rj.job.Project.ID, rj.job.Project.Key); pid != "" {
			activeProjects[pid] = true
		}
	}
	r.mu.Unlock()

	tbl := ownerTableLockPath(r.stateDir)
	type sessCandidate struct {
		path      string
		projName  string
		projPath  string
		newestMS  int64
		sizeBytes int64
	}
	var remaining []sessCandidate
	var removedCount int
	var freedBytes int64
	for _, pe := range projEntries {
		if ctx.Err() != nil {
			return
		}
		if !pe.IsDir() || activeProjects[pe.Name()] {
			continue
		}
		projName := pe.Name()
		projPath := filepath.Join(root, projName)
		_, _ = repo.WithCleanOwnerLock(tbl, projLockPath(r.stateDir, projName), func() error {
			progEntries, err := os.ReadDir(projPath)
			if err != nil {
				return nil
			}
			for _, pge := range progEntries {
				if !pge.IsDir() {
					continue
				}
				pPath := filepath.Join(projPath, pge.Name())
				newestMS, bytes := dirNewestMtimeAndSize(pPath)
				if newestMS > 0 && newestMS <= cutoffMS {
					if repo.RemoveTree(pPath) == nil {
						if size != nil && *size >= 0 {
							*size = max(0, *size-bytes)
						}
						removedCount++
						freedBytes += bytes
					}
					continue
				}
				remaining = append(remaining, sessCandidate{
					path:      pPath,
					projName:  projName,
					projPath:  projPath,
					newestMS:  newestMS,
					sizeBytes: bytes,
				})
			}
			_ = os.Remove(projPath) // Removes project dir only if now empty.
			return nil
		})
	}

	if size != nil && limitBytes > 0 && *size >= limitBytes {
		sort.Slice(remaining, func(i, j int) bool {
			return remaining[i].newestMS < remaining[j].newestMS
		})
		for _, c := range remaining {
			if *size < limitBytes || ctx.Err() != nil {
				break
			}
			_, _ = repo.WithCleanOwnerLock(tbl, projLockPath(r.stateDir, c.projName), func() error {
				if repo.RemoveTree(c.path) == nil {
					*size = max(0, *size-c.sizeBytes)
					removedCount++
					freedBytes += c.sizeBytes
					_ = os.Remove(c.projPath)
				}
				return nil
			})
		}
	}
	if removedCount > 0 {
		r.log.Info("removed inactive session folders", "count", removedCount, "bytes", freedBytes)
		if size != nil {
			r.diskUsedBytes.Store(max(0, *size))
			r.diskCheckedAt.Store(r.now().UnixMilli())
		}
	}
}

func dirNewestMtimeAndSize(root string) (newestMS, totalBytes int64) {
	if st, err := os.Lstat(root); err == nil {
		newestMS = st.ModTime().UnixMilli()
	}
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if ms := info.ModTime().UnixMilli(); ms > newestMS {
			newestMS = ms
		}
		return nil
	})
	totalBytes, _ = repo.DirSize(root)
	return newestMS, totalBytes
}

func (r *Runner) now() time.Time {
	return r.opts.Now()
}

func (r *Runner) jitter(d time.Duration) time.Duration {
	return r.opts.Jitter(d)
}

func (r *Runner) sleepJitter(ctx context.Context, d time.Duration) error {
	return r.opts.Sleep(ctx, r.opts.Jitter(d))
}

func (r *Runner) scrubRunnerToken(s string) string {
	s = redactToken(s, r.cfg.Token)
	if tok := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN"); len(tok) >= 8 {
		s = redactToken(s, tok)
	}
	return singleLine(s, 300)
}

func redactToken(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "[redacted]")
}

func defaultSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func defaultJitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	half := d / 2
	return half + time.Duration(randv2.Int64N(int64(half)+1))
}

func nextBackoff(cur, maxD time.Duration) time.Duration {
	next := cur * 2
	if next > maxD || next <= 0 {
		return maxD
	}
	return next
}

// String formats a concise summary for logs.
func (c Config) String() string {
	return fmt.Sprintf("%s (%s)", c.Name, c.ServerURL)
}

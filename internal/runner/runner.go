package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	randv2 "math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

// Options configures a Runner. Zero fields use safe defaults.
type Options struct {
	Dir                  string
	Config               Config
	Version              string
	Programs             map[string]program.Program
	Log                  *slog.Logger
	Client               *Client
	Now                  func() time.Time
	Sleep                func(ctx context.Context, d time.Duration) error
	Jitter               func(d time.Duration) time.Duration
	InitialBackoff       time.Duration
	MaxBackoff           time.Duration
	StepFlushDelay       time.Duration
	StopGrace            time.Duration
	ShutdownFlushTimeout time.Duration
	SpoolBytes           int
	SpoolSteps           int
	MinDiskFreeBytes     uint64
}

type pendingEnd struct {
	state jobState
	spool *stepSpool
}

// Runner connects outward to Kura, supervises jobs, and manages repositories and disk space.
type Runner struct {
	opts     Options
	cfg      Config
	client   *Client
	repo     *repo.Manager
	log      *slog.Logger
	instance string

	reposDir string
	workDir  string
	jobsDir  string
	syncDir  string
	stateDir string

	programs        map[string]program.Program
	programStatuses map[string]program.Status

	mu           sync.Mutex
	maxJobs      int
	paused       bool
	active       map[string]*runningJob
	pendingStart map[string]int
	pendingEnds  map[string]*pendingEnd
	orphanFlush  map[string]*pendingEnd
	worktrees    map[string]worktreeRecord
	shuttingDown bool
	replaced     bool
	runCtx       context.Context
	stopRoot     context.CancelFunc

	wtMu   sync.Mutex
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
	if opts.StopGrace <= 0 {
		opts.StopGrace = 10 * time.Second
	}
	if opts.ShutdownFlushTimeout <= 0 {
		opts.ShutdownFlushTimeout = 5 * time.Second
	}
	if opts.SpoolBytes <= 0 {
		opts.SpoolBytes = defaultSpoolBytes
	}
	if opts.SpoolSteps <= 0 {
		opts.SpoolSteps = defaultSpoolSteps
	}
	if opts.MinDiskFreeBytes == 0 {
		opts.MinDiskFreeBytes = 256 << 20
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

	var rawID [16]byte
	if _, err := rand.Read(rawID[:]); err != nil {
		return nil, err
	}

	wtMap, err := loadWorktrees(stateDir)
	if err != nil {
		opts.Log.Warn("could not load worktree index, starting empty", "err", err)
		wtMap = make(map[string]worktreeRecord)
	}

	return &Runner{
		opts:            opts,
		cfg:             opts.Config,
		client:          client,
		repo:            rm,
		log:             opts.Log,
		instance:        hex.EncodeToString(rawID[:]),
		reposDir:        reposDir,
		workDir:         workDir,
		jobsDir:         jobsDir,
		syncDir:         syncDir,
		stateDir:        stateDir,
		programs:        opts.Programs,
		programStatuses: make(map[string]program.Status, len(opts.Programs)),
		maxJobs:         2,
		active:          make(map[string]*runningJob),
		pendingStart:    make(map[string]int),
		pendingEnds:     make(map[string]*pendingEnd),
		orphanFlush:     make(map[string]*pendingEnd),
		worktrees:       wtMap,
	}, nil
}

// Run executes the runner loop until ctx is canceled, replaced by another process,
// or an unrecoverable authentication error occurs.
func (r *Runner) Run(ctx context.Context) error {
	if !supported {
		return ErrUnsupported
	}

	runCtx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	r.runCtx = runCtx
	r.stopRoot = cancel
	r.mu.Unlock()
	defer cancel()

	r.cleanTempDirs()
	r.checkPrograms(runCtx)
	r.recoverState(runCtx)
	r.maybeCleanup()

	r.log.Info("runner started", "server", r.cfg.ServerURL, "name", r.cfg.Name, "programs", len(r.programStatuses))

	backoff := time.Duration(0)
	var loopErr error
	for {
		if runCtx.Err() != nil {
			break
		}
		if backoff > 0 {
			if err := r.sleepJitter(runCtx, backoff); err != nil {
				break
			}
		}

		// Flush any pending ends from previous crashes/outages once the server is reachable.
		if r.hasPendingEnds() {
			r.flushPendingEnds(runCtx)
			if runCtx.Err() != nil {
				break
			}
		}

		req := PollRequest{
			Instance: r.instance,
			Version:  r.opts.Version,
			Platform: platformName(),
			Programs: r.programStatuses,
			Running:  r.runningList(),
			Free:     r.freeSlots(),
		}
		resp, err := r.client.Poll(runCtx, req)
		if err != nil {
			if errors.Is(err, ErrReplaced) {
				r.log.Warn("runner was replaced by another process with the same token")
				loopErr = ErrReplaced
				r.triggerReplaced()
				break
			}
			if errors.Is(err, ErrUnauthorized) {
				loopErr = ErrUnauthorized
				r.log.Error("runner token rejected")
				break
			}
			if runCtx.Err() != nil {
				break
			}
			if backoff == 0 {
				backoff = r.opts.InitialBackoff
			} else {
				backoff = nextBackoff(backoff, r.opts.MaxBackoff)
			}
			r.log.Warn("poll failed", "err", r.scrubRunnerToken(err.Error()))
			continue
		}
		backoff = 0
		if r.hasOrphanFlushes() {
			r.flushOrphans(runCtx)
		}
		r.applyPollResponse(runCtx, resp)
	}

	r.shutdown(loopErr == ErrReplaced)
	if loopErr != nil {
		return loopErr
	}
	return nil
}

func (r *Runner) applyPollResponse(ctx context.Context, resp PollResponse) {
	r.mu.Lock()
	if resp.MaxJobs >= 1 && resp.MaxJobs <= 32 {
		r.maxJobs = resp.MaxJobs
	}
	r.paused = resp.Paused
	r.mu.Unlock()

	for _, s := range resp.Stop {
		r.mu.Lock()
		rj := r.active[s.Job]
		r.mu.Unlock()
		if rj != nil {
			rj.requestStop(stopServer, s.Reason)
		}
	}

	for _, in := range resp.Inputs {
		r.mu.Lock()
		rj := r.active[in.Job]
		r.mu.Unlock()
		if rj != nil {
			rj.enqueueInputs(in.Items)
		}
	}

	for _, job := range resp.Jobs {
		r.handleIncomingJob(ctx, job)
	}
}

func (r *Runner) handleIncomingJob(ctx context.Context, job Job) {
	if err := validateJobID(job.ID); err != nil {
		r.log.Warn("ignoring job with invalid id", "err", err)
		return
	}
	if job.Attempt <= 0 {
		r.log.Warn("ignoring job with invalid attempt", "job", job.ID, "attempt", job.Attempt)
		return
	}

	r.mu.Lock()
	if r.shuttingDown || r.replaced {
		r.mu.Unlock()
		return
	}
	if pe, ok := r.pendingEnds[job.ID]; ok {
		if job.Attempt <= pe.state.Attempt {
			// Already finished locally; pending end flusher handles reporting it.
			r.mu.Unlock()
			return
		}
		// Server moved on to a newer attempt; drop the obsolete pending end.
		pe.spool.Remove()
		removeJobState(r.stateDir, job.ID)
		delete(r.pendingEnds, job.ID)
	}
	if cur, ok := r.active[job.ID]; ok {
		if job.Attempt <= cur.job.Attempt {
			r.mu.Unlock()
			return
		}
		if r.pendingStart[job.ID] >= job.Attempt {
			r.mu.Unlock()
			return
		}
		r.pendingStart[job.ID] = job.Attempt
		r.mu.Unlock()
		// Wait for the older attempt to stop cleanly before starting the newer attempt.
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
			stop := r.shuttingDown || r.replaced || wanted != job.Attempt
			r.mu.Unlock()
			if !stop && ctx.Err() == nil {
				r.startJob(job)
			}
		}()
		return
	}
	// Remove any obsolete orphan flush record if the server resumed this job.
	delete(r.orphanFlush, job.ID)
	r.mu.Unlock()
	r.startJob(job)
}

func (r *Runner) startJob(job Job) {
	prog := r.programs[job.Program]
	rj, err := newRunningJob(r, job, prog)
	if err != nil {
		r.log.Error("cannot initialize job", "job", job.ID, "err", r.scrubRunnerToken(err.Error()))
		return
	}

	r.mu.Lock()
	if r.shuttingDown || r.replaced {
		r.mu.Unlock()
		return
	}
	if _, exists := r.active[job.ID]; exists {
		r.mu.Unlock()
		return
	}
	r.active[job.ID] = rj
	r.mu.Unlock()

	r.jobsWG.Add(1)
	go func() {
		defer r.jobsWG.Done()
		rj.run()
	}()
}

func (r *Runner) finishActive(rj *runningJob) {
	r.mu.Lock()
	if r.active[rj.job.ID] == rj {
		delete(r.active, rj.job.ID)
	}
	r.mu.Unlock()
}

func (r *Runner) moveToPendingEnd(rj *runningJob, endReq EndRequest) {
	rj.stateMu.Lock()
	st := rj.state
	st.PendingEnd = &endReq
	rj.stateMu.Unlock()

	r.mu.Lock()
	if r.active[rj.job.ID] == rj {
		delete(r.active, rj.job.ID)
	}
	r.pendingEnds[rj.job.ID] = &pendingEnd{state: st, spool: rj.spool}
	r.mu.Unlock()

	// Try sending immediately without blocking shutdown if the server is slow.
	baseCtx := context.Background()
	r.mu.Lock()
	if r.runCtx != nil {
		baseCtx = r.runCtx
	}
	r.mu.Unlock()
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
	r.mu.Lock()
	pe, ok := r.pendingEnds[jobID]
	r.mu.Unlock()
	if !ok || pe.state.PendingEnd == nil {
		return
	}

	// Flush remaining session, input acks, and steps first.
	if pe.state.Session != "" && pe.state.Session != pe.state.SessionSynced {
		err := r.client.SetSession(ctx, jobID, SessionRequest{Attempt: pe.state.Attempt, Session: pe.state.Session})
		if err != nil {
			if r.handlePendingEndErr(jobID, pe, err) {
				return
			}
			return
		}
		pe.state.SessionSynced = pe.state.Session
		_ = saveJobState(r.stateDir, pe.state)
	}
	if len(pe.state.PendingInputsAck) > 0 {
		ackIDs := slices.Clone(pe.state.PendingInputsAck)
		if err := r.client.AckInputs(ctx, jobID, InputsAckRequest{Delivered: ackIDs}); err != nil {
			if r.handlePendingEndErr(jobID, pe, err) {
				return
			}
			return
		}
		pe.state.PendingInputsAck = nil
		_ = saveJobState(r.stateDir, pe.state)
	}
	for pe.spool.Len() > 0 {
		req, count, err := pe.spool.NextBatch(pe.state.Attempt)
		if err != nil || count == 0 {
			break
		}
		if err := r.client.SendSteps(ctx, jobID, req); err != nil {
			if r.handlePendingEndErr(jobID, pe, err) {
				return
			}
			return
		}
		_ = pe.spool.Ack(count)
	}
	if err := r.client.EndJob(ctx, jobID, *pe.state.PendingEnd); err != nil {
		if r.handlePendingEndErr(jobID, pe, err) {
			return
		}
		return
	}

	r.clearPendingEnd(jobID, pe)
}

func (r *Runner) handlePendingEndErr(jobID string, pe *pendingEnd, err error) bool {
	if errors.Is(err, ErrReplaced) {
		r.triggerReplaced()
		return true
	}
	if errors.Is(err, ErrStopped) {
		r.clearPendingEnd(jobID, pe)
		return true
	}
	return false
}

func (r *Runner) clearPendingEnd(jobID string, pe *pendingEnd) {
	pe.spool.Remove()
	removeJobState(r.stateDir, jobID)
	r.mu.Lock()
	if r.pendingEnds[jobID] == pe {
		delete(r.pendingEnds, jobID)
	}
	r.mu.Unlock()
}

func (r *Runner) triggerReplaced() {
	r.mu.Lock()
	r.replaced = true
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
	jobs := make([]*runningJob, 0, len(r.active))
	for _, rj := range r.active {
		jobs = append(jobs, rj)
	}
	r.mu.Unlock()

	reason := stopShutdown
	if replaced {
		reason = stopReplaced
	}
	for _, rj := range jobs {
		rj.requestStop(reason, "runner stopped")
	}
	r.jobsWG.Wait()

	if replaced {
		return
	}

	// Best-effort flush of pending ends and a final poll with free=0 so the server
	// sees interrupted jobs at once and resumes them on restart.
	ctx, cancel := context.WithTimeout(context.Background(), r.opts.ShutdownFlushTimeout)
	defer cancel()
	r.flushPendingEnds(ctx)

	pollCtx, pollCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer pollCancel()
	_, _ = r.client.Poll(pollCtx, PollRequest{
		Instance: r.instance,
		Version:  r.opts.Version,
		Platform: platformName(),
		Programs: r.programStatuses,
		Running:  r.pendingEndRunningList(),
		Free:     0,
	})
}

func (r *Runner) runningList() []RunningJob {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RunningJob, 0, len(r.active)+len(r.pendingEnds))
	for _, rj := range r.active {
		out = append(out, RunningJob{Job: rj.job.ID, Attempt: rj.job.Attempt})
	}
	for _, pe := range r.pendingEnds {
		out = append(out, RunningJob{Job: pe.state.JobID, Attempt: pe.state.Attempt})
	}
	return out
}

func (r *Runner) pendingEndRunningList() []RunningJob {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RunningJob, 0, len(r.pendingEnds))
	for _, pe := range r.pendingEnds {
		out = append(out, RunningJob{Job: pe.state.JobID, Attempt: pe.state.Attempt})
	}
	return out
}

func (r *Runner) freeSlots() int {
	r.mu.Lock()
	paused := r.paused || r.shuttingDown || r.replaced
	free := r.maxJobs - len(r.active)
	r.mu.Unlock()
	if paused || free <= 0 {
		return 0
	}
	if freeBytes, err := diskFreeBytes(r.opts.Dir); err == nil && freeBytes > 0 && freeBytes < r.opts.MinDiskFreeBytes {
		return 0
	}
	return free
}

func (r *Runner) checkPrograms(ctx context.Context) {
	for name, prog := range r.programs {
		st, err := prog.Check(ctx)
		if err != nil {
			st = program.Status{Detail: singleLine(err.Error(), 200)}
		}
		r.programStatuses[name] = st
	}
}

func (r *Runner) cleanTempDirs() {
	for _, dir := range []string{r.jobsDir, r.syncDir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if dir == r.syncDir && e.Name() == ".empty-home" {
				continue
			}
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

func (r *Runner) recoverState(ctx context.Context) {
	states, err := listJobStates(r.stateDir)
	if err != nil {
		r.log.Warn("could not list saved job states", "err", err)
		return
	}
	for _, st := range states {
		spoolPath, err := jobSpoolPath(r.stateDir, st.JobID)
		if err != nil {
			continue
		}
		spool, _, err := newStepSpool(spoolPath, r.opts.SpoolBytes, r.opts.SpoolSteps)
		if err != nil {
			continue
		}
		if st.PendingEnd != nil {
			r.mu.Lock()
			r.pendingEnds[st.JobID] = &pendingEnd{state: st, spool: spool}
			r.mu.Unlock()
			flushCtx, cancel := context.WithTimeout(ctx, r.opts.ShutdownFlushTimeout)
			r.flushOnePendingEnd(flushCtx, st.JobID)
			cancel()
			continue
		}
		// Interrupted job from a prior process: flush session/steps best effort so
		// the server can resume in the same session after the first poll.
		if (st.Session != "" && st.Session != st.SessionSynced) || len(st.PendingInputsAck) > 0 || spool.Len() > 0 {
			flushCtx, cancel := context.WithTimeout(ctx, r.opts.ShutdownFlushTimeout)
			r.flushOrphan(flushCtx, &st, spool)
			cancel()
		}
		// Keep unsent orphan state to retry after the next successful poll.
		if spool.Len() == 0 && len(st.PendingInputsAck) == 0 && (st.Session == "" || st.Session == st.SessionSynced) {
			spool.Remove()
			removeJobState(r.stateDir, st.JobID)
		} else {
			r.mu.Lock()
			r.orphanFlush[st.JobID] = &pendingEnd{state: st, spool: spool}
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
		r.flushOrphan(ctx, &pe.state, pe.spool)
		if pe.spool.Len() == 0 && len(pe.state.PendingInputsAck) == 0 && (pe.state.Session == "" || pe.state.Session == pe.state.SessionSynced) {
			pe.spool.Remove()
			removeJobState(r.stateDir, id)
			r.mu.Lock()
			if r.orphanFlush[id] == pe {
				delete(r.orphanFlush, id)
			}
			r.mu.Unlock()
		}
	}
}

func (r *Runner) flushOrphan(ctx context.Context, st *jobState, spool *stepSpool) {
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
		if err == nil {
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
		if err == nil {
			st.PendingInputsAck = nil
			_ = saveJobState(r.stateDir, *st)
		}
	}
	for spool.Len() > 0 {
		req, count, err := spool.NextBatch(st.Attempt)
		if err != nil || count == 0 {
			return
		}
		if err := r.client.SendSteps(ctx, st.JobID, req); err != nil {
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
			return
		}
		_ = spool.Ack(count)
	}
}

func (r *Runner) saveWorktreeRecord(rec worktreeRecord) {
	r.wtMu.Lock()
	defer r.wtMu.Unlock()
	if prev, ok := r.worktrees[rec.IssueKey]; ok {
		if rec.BaseOID == "" {
			rec.BaseOID = prev.BaseOID
		}
		if rec.RemoteOID == "" {
			rec.RemoteOID = prev.RemoteOID
		}
	}
	r.worktrees[rec.IssueKey] = rec
	if err := saveWorktrees(r.stateDir, r.worktrees); err != nil {
		r.log.Warn("could not save worktree index", "err", err)
	}
}

func (r *Runner) activeIssueKeys() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys := make(map[string]bool, len(r.active))
	for _, rj := range r.active {
		keys[rj.job.Issue.Key] = true
	}
	return keys
}

func (r *Runner) ensureDiskRoom() {
	size, err := repo.DirSize(r.opts.Dir)
	if err != nil || size < r.cfg.diskLimitBytes() {
		return
	}
	r.cleanupWorktrees(context.Background(), true)
}

func (r *Runner) maybeCleanup() {
	r.cleanupWorktrees(context.Background(), false)
}

func (r *Runner) cleanupWorktrees(ctx context.Context, forceLimit bool) {
	activeKeys := r.activeIssueKeys()
	limitBytes := r.cfg.diskLimitBytes()
	maxAge := time.Duration(r.cfg.worktreeDays()) * 24 * time.Hour
	cutoff := r.now().Add(-maxAge).UnixMilli()

	r.wtMu.Lock()
	defer r.wtMu.Unlock()

	changed := false
	// Pass 1: remove finished worktrees older than WorktreeDays.
	for key, rec := range r.worktrees {
		if activeKeys[key] || rec.FinishedAt == 0 || rec.FinishedAt > cutoff {
			continue
		}
		removed, reason, err := r.repo.RemoveWorktree(ctx, rec.RepoName, rec.IssueKey, rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID)
		if removed {
			delete(r.worktrees, key)
			changed = true
			continue
		}
		if reason != "" && reason != rec.UnpushedReason {
			rec.UnpushedReason = reason
			r.worktrees[key] = rec
			changed = true
			r.log.Warn("keeping worktree with unsaved work", "issue", key, "reason", reason, "err", err)
		}
	}

	// Pass 2: if disk usage exceeds the limit, remove oldest clean finished worktrees.
	size, err := repo.DirSize(r.opts.Dir)
	if err == nil && (size >= limitBytes || forceLimit) {
		var candidates []worktreeRecord
		for key, rec := range r.worktrees {
			if activeKeys[key] || rec.FinishedAt == 0 {
				continue
			}
			candidates = append(candidates, rec)
		}
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].FinishedAt < candidates[j].FinishedAt
		})
		for _, rec := range candidates {
			if size < limitBytes {
				break
			}
			removed, reason, rmErr := r.repo.RemoveWorktree(ctx, rec.RepoName, rec.IssueKey, rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID)
			if removed {
				delete(r.worktrees, rec.IssueKey)
				changed = true
				size, _ = repo.DirSize(r.opts.Dir)
				continue
			}
			if reason != "" && reason != rec.UnpushedReason {
				rec.UnpushedReason = reason
				r.worktrees[rec.IssueKey] = rec
				changed = true
				r.log.Warn("keeping worktree with unsaved work", "issue", rec.IssueKey, "reason", reason, "err", rmErr)
			}
		}
		if size >= limitBytes {
			r.log.Warn("runner disk usage is over limit", "bytes", size, "limit_bytes", limitBytes)
		}
	}

	if changed {
		if err := saveWorktrees(r.stateDir, r.worktrees); err != nil {
			r.log.Warn("could not save worktree index", "err", err)
		}
	}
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
	if r.cfg.Token == "" {
		return s
	}
	return singleLine(redactToken(s, r.cfg.Token), 300)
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

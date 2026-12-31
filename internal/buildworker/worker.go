// Package buildworker runs isolated build and test commands inside the
// separate builder container, communicating with the runner over a unix socket.
// It holds no Kura tokens, sign-ins, or server addresses.
package buildworker

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emresimseeek/kura/internal/buildenv"
	"github.com/emresimseeek/kura/internal/buildproto"
)

const (
	defaultStopGrace     = 3 * time.Second
	defaultDiskInterval  = 60 * time.Second
	maxFileReadBytes     = buildproto.MaxSyncOutFileBytes
	listCopiesChunkLimit = 200
)

// Options configures a build worker server.
type Options struct {
	Dir     string // root volume, e.g. /work
	Socket  string // unix socket path, e.g. /run/kura-build/build.sock
	Version string
	Log     *slog.Logger
	// Optional initial limits (runner overrides via health/run/clean messages).
	BuildDiskLimitGB int
	BuildCopyHours   int
	MinFreeGB        int
	// Optional hooks for tests and environments without Landlock.
	Unconfined        bool
	BrowserNoSandbox  bool
	ExecHelper        string
	Now               func() time.Time
	DiskInterval      time.Duration
	FreeCheckInterval time.Duration
	Statfs            func(path string) (freeBytes, totalBytes uint64, err error)
	Ready             chan struct{} // closed once the unix socket is listening
}

// Worker accepts build commands from the paired runner over a unix socket.
type Worker struct {
	dir              string
	projects         string
	tmpDir           string
	sock             string
	version          string
	log              *slog.Logger
	now              func() time.Time
	ready            chan struct{}
	unconfined       bool
	browserBin       string
	browserNoSandbox bool
	execHelper       string

	reapMu            sync.Mutex
	execMu            sync.RWMutex
	mu                sync.Mutex
	active            map[string]*activeRun
	apps              map[string]*activeRun
	browsers          map[string]*activeBrowser
	starting          map[string]buildproto.BuildCopyRef
	startingApps      map[string]bool
	helperPIDs        map[int]bool
	removing          map[string]bool
	removeDoneCh      chan struct{}
	activeTmp         map[string]bool
	busyCopies        map[string]bool
	hasBusyKeys       bool
	buildDiskLimitGB  int
	buildCopyHours    int
	minFreeGBVal      int
	drainForClean     bool
	drainMode         cleanMode
	cleanPending      bool
	cleanPendingMode  cleanMode
	cleaning          bool
	cleanDoneCh       chan struct{}
	diskMeta          diskState
	cleanMu           sync.Mutex
	sem               chan struct{}
	appSem            chan struct{}
	browserSem        chan struct{}
	wg                sync.WaitGroup
	diskUsed          atomic.Int64
	diskInterval      time.Duration
	freeCheckInterval time.Duration
	waitDelay         time.Duration
	sizeFn            func(context.Context, string) int64
	statfsFn          func(path string) (freeBytes, totalBytes uint64, err error)
	tmpNoexecFn       func() bool
	afterRegisterTmp  func(key string)
	onZombieReaped    func(pid int)
}

type activeRun struct {
	projectID string
	workKey   string
	runToken  string
	done      bool
	tmpDir    string
	cancel    context.CancelFunc
	pgid      int
	reaping   bool
	reaped    bool
	diskErr   atomic.Pointer[string]
	mu        sync.Mutex
}

func (a *activeRun) setDiskErr(msg string) {
	a.diskErr.CompareAndSwap(nil, &msg)
}

func (a *activeRun) setPGID(pgid int) {
	a.mu.Lock()
	a.pgid = pgid
	a.reaping = false
	a.reaped = false
	a.mu.Unlock()
}

func (a *activeRun) markReapingAndKill() {
	a.mu.Lock()
	pgid := a.pgid
	canKill := pgid > 0 && !a.reaping && !a.reaped
	if canKill {
		a.reaping = true
	}
	a.mu.Unlock()
	if canKill {
		killProcGroup(pgid, true)
	}
}

func (a *activeRun) markReaped() {
	a.mu.Lock()
	a.pgid = 0
	a.reaping = true
	a.reaped = true
	a.mu.Unlock()
}

func (a *activeRun) kill(hard bool) {
	a.mu.Lock()
	pgid := a.pgid
	canKill := pgid > 0 && !a.reaping && !a.reaped
	a.mu.Unlock()
	if canKill {
		killProcGroup(pgid, hard)
	}
}

// New prepares directories and returns a Worker ready to Run.
func New(opts Options) (*Worker, error) {
	if !platformSupported {
		return nil, errors.New("build worker is not supported on Windows yet")
	}
	if opts.Dir == "" {
		return nil, errors.New("build worker dir is empty")
	}
	if opts.Socket == "" {
		opts.Socket = buildproto.DefaultWorkerSocket
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	dir := filepath.Clean(opts.Dir)
	projects := filepath.Join(dir, "projects")
	tmpDir := filepath.Join(dir, "tmp")
	sockDir := filepath.Dir(opts.Socket)
	for _, d := range []string{dir, projects, tmpDir, sockDir} {
		if err := ensureRealDir(d); err != nil {
			return nil, err
		}
	}
	execHelper := opts.ExecHelper
	if execHelper == "" {
		if exe, err := os.Executable(); err == nil {
			execHelper = exe
		}
	}
	limitGB := opts.BuildDiskLimitGB
	if limitGB <= 0 || limitGB > buildproto.MaxBuildDiskLimitGB {
		limitGB = buildproto.DefaultBuildDiskLimitGB
	}
	copyHours := opts.BuildCopyHours
	if copyHours <= 0 || copyHours > buildproto.MaxBuildCopyHours {
		copyHours = buildproto.DefaultBuildCopyHours
	}
	minFreeGB := opts.MinFreeGB
	if minFreeGB < 0 || minFreeGB > buildproto.MaxMinFreeGB {
		minFreeGB = 0
	}
	diskInterval := opts.DiskInterval
	if diskInterval <= 0 {
		diskInterval = defaultDiskInterval
	}
	freeInterval := opts.FreeCheckInterval
	if freeInterval <= 0 {
		freeInterval = defaultFreeCheckInterval
	}
	statfsFn := opts.Statfs
	if statfsFn == nil {
		statfsFn = statfsBytes
	}
	w := &Worker{
		dir:               dir,
		projects:          projects,
		tmpDir:            tmpDir,
		sock:              opts.Socket,
		version:           opts.Version,
		log:               opts.Log,
		now:               opts.Now,
		unconfined:        opts.Unconfined,
		browserBin:        FindBrowserBinary(),
		browserNoSandbox:  opts.BrowserNoSandbox,
		execHelper:        execHelper,
		active:            map[string]*activeRun{},
		apps:              map[string]*activeRun{},
		browsers:          map[string]*activeBrowser{},
		starting:          map[string]buildproto.BuildCopyRef{},
		startingApps:      map[string]bool{},
		helperPIDs:        map[int]bool{},
		removing:          map[string]bool{},
		removeDoneCh:      make(chan struct{}),
		activeTmp:         map[string]bool{},
		busyCopies:        map[string]bool{},
		buildDiskLimitGB:  limitGB,
		buildCopyHours:    copyHours,
		minFreeGBVal:      minFreeGB,
		cleanDoneCh:       make(chan struct{}),
		sem:               make(chan struct{}, buildproto.MaxConcurrentRuns),
		appSem:            make(chan struct{}, buildproto.MaxConcurrentApps),
		browserSem:        make(chan struct{}, buildproto.MaxConcurrentBrowsers),
		diskInterval:      diskInterval,
		freeCheckInterval: freeInterval,
		waitDelay:         defaultStopGrace,
		sizeFn:            dirSizeCtx,
		statfsFn:          statfsFn,
		ready:             opts.Ready,
	}
	w.diskMeta = w.loadDiskState()
	return w, nil
}

func ensureRealDir(d string) error {
	if err := os.MkdirAll(d, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", d, err)
	}
	st, err := os.Lstat(d)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return fmt.Errorf("%s must be a real directory", d)
	}
	return nil
}

func newRunToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Run listens on the unix socket until ctx is canceled.
func (w *Worker) Run(ctx context.Context) error {
	if err := setChildSubreaper(); err != nil {
		return fmt.Errorf("set child subreaper: %w", err)
	}
	if st, err := os.Lstat(w.sock); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("socket path %s is a symlink", w.sock)
		}
		if err := os.Remove(w.sock); err != nil {
			return fmt.Errorf("remove stale socket: %w", err)
		}
	}
	// Restrict socket permissions from creation.
	restoreUmask := setSocketUmask()
	ln, err := net.Listen("unix", w.sock)
	restoreUmask()
	if err != nil {
		return fmt.Errorf("listen %s: %w", w.sock, err)
	}
	if err := os.Chmod(w.sock, 0o600); err != nil {
		ln.Close()
		os.Remove(w.sock)
		return err
	}
	w.startZombieReaper(ctx)
	if w.ready != nil {
		close(w.ready)
	}
	defer func() {
		ln.Close()
		_ = os.Remove(w.sock)
	}()

	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		w.refreshDiskLoop(ctx)
	}()

	go func() {
		<-ctx.Done()
		w.cancelAll()
		_ = ln.Close()
	}()

	w.log.Info("build worker listening", "socket", w.sock, "dir", w.dir, "version", w.version)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			w.log.Warn("accept failed", "err", err)
			continue
		}
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			defer conn.Close()
			if !allowPeer(conn) {
				_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: "forbidden peer"})
				if uc, ok := conn.(*net.UnixConn); ok {
					_ = uc.CloseWrite()
				}
				return
			}
			w.handleConn(ctx, conn)
		}()
	}
	w.wg.Wait()
	w.reapOrphans()
	return nil
}

func (w *Worker) cancelAll() {
	w.mu.Lock()
	runs := make([]*activeRun, 0, len(w.active))
	for _, r := range w.active {
		runs = append(runs, r)
	}
	w.mu.Unlock()
	for _, r := range runs {
		r.cancel()
		r.kill(false)
	}
	w.stopActiveAppsAndBrowsers()
}

func (w *Worker) handleConn(ctx context.Context, conn net.Conn) {
	var first buildproto.WorkerMsg
	if err := buildproto.ReadFrame(conn, &first); err != nil {
		if !errors.Is(err, io.EOF) {
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: err.Error()})
		}
		return
	}
	switch first.Type {
	case buildproto.MsgHealth:
		w.applyLimits(first.BuildDiskLimitGB, first.BuildCopyHours, first.MinFreeGB, first.HasBusyKeys, first.BusyCopies)
		w.mu.Lock()
		active := len(w.active)
		w.mu.Unlock()
		free, total, _ := w.statfsFn(w.dir)
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type:         buildproto.MsgHealth,
			Protocol:     buildproto.ProtocolVersion,
			OK:           true,
			Version:      w.version,
			DiskUsed:     w.diskUsed.Load(),
			DiskFree:     int64(free),
			DiskTotal:    int64(total),
			Active:       active,
			BrowserReady: w.browserBin != "",
		})
	case buildproto.MsgList:
		w.applyLimits(first.BuildDiskLimitGB, first.BuildCopyHours, first.MinFreeGB, first.HasBusyKeys, first.BusyCopies)
		w.handleList(conn)
	case buildproto.MsgClean:
		w.applyLimits(first.BuildDiskLimitGB, first.BuildCopyHours, first.MinFreeGB, first.HasBusyKeys, first.BusyCopies)
		mode := cleanFree
		if first.CleanAll {
			mode = cleanAll
		}
		removed := w.cleanVolume(ctx, buildproto.BuildCopyRef{}, mode)
		sortCopyRefs(removed)
		for i := 0; i < len(removed); i += listCopiesChunkLimit {
			end := min(i+listCopiesChunkLimit, len(removed))
			if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
				Type:          buildproto.MsgClean,
				RemovedCopies: removed[i:end],
			}); err != nil {
				return
			}
		}
		free, total, _ := w.statfsFn(w.dir)
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type:      buildproto.MsgDone,
			OK:        true,
			DiskUsed:  w.diskUsed.Load(),
			DiskFree:  int64(free),
			DiskTotal: int64(total),
		})
	case buildproto.MsgCancel:
		if first.ID != "" {
			w.mu.Lock()
			ar := w.active[first.ID]
			w.mu.Unlock()
			if ar != nil {
				ar.cancel()
				ar.kill(false)
			}
		}
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
	case buildproto.MsgRemove:
		if err := buildproto.ValidateProjectID(first.ProjectID); err != nil {
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: err.Error()})
			return
		}
		if err := buildproto.ValidateWorkKey(first.WorkKey); err != nil {
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: err.Error()})
			return
		}
		ref := buildproto.BuildCopyRef{ProjectID: first.ProjectID, WorkKey: first.WorkKey}
		if !w.tryReserveCopyRemoval(ref, buildproto.BuildCopyRef{}) {
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: "build copy is in use"})
			return
		}
		err := w.removeBuildCopy(ref.ProjectID, ref.WorkKey)
		w.releaseCopyRemoval(ref)
		if err != nil {
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: err.Error()})
			return
		}
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
	case buildproto.MsgRemoveHome:
		if err := w.removeOwnHome(ctx, first.ProjectID); err != nil {
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: err.Error()})
			return
		}
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
	case buildproto.MsgRun:
		w.handleRun(ctx, conn, first)
	case buildproto.MsgAppStart:
		w.handleAppStart(ctx, conn, first)
	case buildproto.MsgAppStop:
		w.handleAppStop(conn, first)
	case buildproto.MsgBrowserOpen:
		w.handleBrowserSession(ctx, conn, first)
	default:
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: "unknown message type"})
	}
}

func (w *Worker) stopActiveForDisk(msg string) {
	w.mu.Lock()
	runs := make([]*activeRun, 0, len(w.active))
	for _, r := range w.active {
		runs = append(runs, r)
	}
	w.mu.Unlock()
	for _, r := range runs {
		r.setDiskErr(msg)
		r.cancel()
		r.kill(false)
	}
}

// refreshDiskOnce measures the volume, cleans what is due and stops the running
// builds when they still hold more than twice the limit afterwards.
func (w *Worker) refreshDiskOnce(ctx context.Context) {
	w.cleanVolume(ctx, buildproto.BuildCopyRef{}, cleanLimit)
	if ctx.Err() != nil {
		return
	}
	if used, limit := w.diskUsed.Load(), w.limitBytes(); used > 2*limit {
		w.stopActiveForDisk(formatOverDoubleLimit(used, limit))
	}
}

func (w *Worker) refreshDiskLoop(ctx context.Context) {
	interval := w.diskInterval
	if interval <= 0 {
		interval = defaultDiskInterval
	}
	w.refreshDiskOnce(ctx)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			w.refreshDiskOnce(ctx)
		}
	}
}

func (w *Worker) handleList(conn net.Conn) {
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: err.Error()})
		return
	}
	defer root.Close()
	var copies []buildproto.BuildCopyRef
	for _, pid := range listProjects(root) {
		entries, err := readRootDir(root, path.Join("projects", pid, "builds"))
		if err != nil {
			continue
		}
		for _, e := range entries {
			wk := e.Name()
			if buildproto.ValidateWorkKey(wk) != nil || e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
				continue
			}
			copies = append(copies, buildproto.BuildCopyRef{ProjectID: pid, WorkKey: wk})
		}
	}
	sortCopyRefs(copies)
	homes := slices.DeleteFunc(listProjects(root), func(pid string) bool { return !buildproto.IsOwnHomeID(pid) })
	for i := 0; i < len(homes); i += listCopiesChunkLimit {
		end := min(i+listCopiesChunkLimit, len(homes))
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgList, Homes: homes[i:end]}); err != nil {
			return
		}
	}
	for i := 0; i < len(copies); i += listCopiesChunkLimit {
		end := min(i+listCopiesChunkLimit, len(copies))
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type:   buildproto.MsgList,
			Copies: copies[i:end],
		}); err != nil {
			return
		}
	}
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
}

func (w *Worker) watchDiskDuringRun(stopCh <-chan struct{}, ar *activeRun) {
	interval := w.freeCheckInterval
	if interval <= 0 {
		interval = defaultFreeCheckInterval
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	check := func() bool {
		free, total, err := w.statfsFn(w.dir)
		if err == nil && total > 0 {
			halfNeed := EffectiveMinFreeBytes(total, w.minFreeGB()) / 2
			if halfNeed > 0 && free < halfNeed {
				ar.setDiskErr(formatNotEnoughSpace(free, halfNeed))
				ar.cancel()
				ar.kill(false)
				return true
			}
		}
		limit := w.limitBytes()
		if used := w.diskUsed.Load(); used > 2*limit {
			ar.setDiskErr(formatOverDoubleLimit(used, limit))
			ar.cancel()
			ar.kill(false)
			return true
		}
		return false
	}
	for {
		select {
		case <-stopCh:
			return
		case <-tick.C:
			if check() {
				return
			}
		}
	}
}

func (w *Worker) waitIfDrainingOrRemoving(ctx context.Context, runID string, ref buildproto.BuildCopyRef, isApp bool, onWait func(string)) error {
	ck := copyKey(ref.ProjectID, ref.WorkKey)
	lastReason := ""
	notify := func(reason string) {
		if onWait != nil && reason != lastReason {
			lastReason = reason
			onWait(reason)
		}
	}
	for {
		w.mu.Lock()
		if _, exists := w.active[runID]; exists {
			w.mu.Unlock()
			return errors.New("duplicate run id")
		}
		if _, exists := w.starting[runID]; exists {
			w.mu.Unlock()
			return errors.New("duplicate run id")
		}
		if isApp {
			if _, exists := w.apps[runID]; exists {
				w.mu.Unlock()
				return errors.New("duplicate app id")
			}
		}
		if w.drainForClean || w.cleaning {
			ch := w.cleanDoneCh
			w.mu.Unlock()
			notify(buildproto.WaitCleaningDisk)
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if w.removing[ck] || w.removing[copyKey(ref.ProjectID, "")] {
			ch := w.removeDoneCh
			w.mu.Unlock()
			notify(buildproto.WaitRemovingCopy)
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		w.starting[runID] = ref
		if isApp {
			w.startingApps[runID] = true
		}
		w.mu.Unlock()
		notify("")
		return nil
	}
}

func (w *Worker) handleRun(parentCtx context.Context, conn net.Conn, req buildproto.WorkerMsg) {
	var writeMu sync.Mutex
	send := func(m buildproto.WorkerMsg) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return buildproto.WriteFrame(conn, m)
	}
	// release gives back the place and the copy. It runs before the last message, because
	// the runner may start the next build or remove the copy as soon as it has that one.
	release := func() {}
	last := func(m buildproto.WorkerMsg) {
		release()
		_ = send(m)
	}
	failMsg := func(err error) {
		last(buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, Error: err.Error()})
	}

	if req.Protocol != buildproto.ProtocolVersion {
		failMsg(fmt.Errorf("unsupported protocol version %d", req.Protocol))
		return
	}
	if req.ID == "" || len(req.ID) > 128 {
		failMsg(errors.New("invalid run id"))
		return
	}
	if err := buildproto.ValidateProjectID(req.ProjectID); err != nil {
		failMsg(err)
		return
	}
	if err := buildproto.ValidateWorkKey(req.WorkKey); err != nil {
		failMsg(err)
		return
	}
	if len(req.Command) == 0 || len(req.Command) > buildproto.MaxCommandBytes {
		failMsg(errors.New("invalid command length"))
		return
	}
	if len(req.SetupCmd) > buildproto.MaxSetupBytes {
		failMsg(errors.New("invalid setup command length"))
		return
	}
	if len(req.Env) > buildenv.MaxEntries {
		failMsg(errors.New("too many env variables"))
		return
	}
	for k, v := range req.Env {
		if err := buildenv.Check(k, v); err != nil {
			failMsg(err)
			return
		}
	}
	if err := buildenv.CheckTotal(req.Env); err != nil {
		failMsg(err)
		return
	}
	if req.ProxyURL != "" && (!strings.HasPrefix(req.ProxyURL, "http://") || strings.ContainsAny(req.ProxyURL, "\r\n\x00")) {
		failMsg(errors.New("invalid proxy url"))
		return
	}
	timeoutSec := req.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 600
	}
	if timeoutSec > buildproto.MaxBuildMinutes*60 {
		timeoutSec = buildproto.MaxBuildMinutes * 60
	}

	w.applyLimits(req.BuildDiskLimitGB, req.BuildCopyHours, req.MinFreeGB, req.HasBusyKeys, req.BusyCopies)

	if !w.unconfined {
		if _, err := probeLandlock(); err != nil {
			failMsg(err)
			w.drainSyncFrames(conn, conn)
			return
		}
	}

	copyRef := buildproto.BuildCopyRef{ProjectID: req.ProjectID, WorkKey: req.WorkKey}

	// Hold back new builds while cache cleanup drains active builds. The wait and
	// the cleaning before the start have their own time, not the one of the build.
	waitCtx, waitCancel := context.WithTimeout(parentCtx, buildproto.StartWait(timeoutSec))
	defer waitCancel()
	var lastWait string
	sendWait := func(reason string) {
		if reason == lastWait {
			return
		}
		lastWait = reason
		_ = send(buildproto.WorkerMsg{Type: buildproto.MsgStatus, ID: req.ID, WaitReason: reason})
	}
	if err := w.waitIfDrainingOrRemoving(waitCtx, req.ID, copyRef, false, sendWait); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.New("the builder was still cleaning its disk; try again")
		}
		failMsg(err)
		return
	}
	hasPlace := false
	released := false
	release = func() {
		// Once only: the runner may ask again with the same run ID while this one ends.
		if released {
			return
		}
		released = true
		w.mu.Lock()
		delete(w.starting, req.ID)
		delete(w.active, req.ID)
		w.mu.Unlock()
		if hasPlace {
			<-w.sem
		}
	}
	defer func() {
		release()
		w.maybeDrainClean(parentCtx)
	}()

	select {
	case w.sem <- struct{}{}:
		hasPlace = true
	default:
		failMsg(errors.New("build worker is busy"))
		return
	}

	// Clean before starting when volume is over limit or free space is below min_free_gb.
	free, total, fsErr := w.statfsFn(w.dir)
	needFree := EffectiveMinFreeBytes(total, w.minFreeGB())
	if (fsErr == nil && total > 0 && free < needFree) || w.diskUsed.Load() > w.limitBytes() {
		sendWait(buildproto.WaitCleaningDisk)
		w.cleanVolume(waitCtx, copyRef, cleanFree)
		sendWait("")
		free, total, fsErr = w.statfsFn(w.dir)
		needFree = EffectiveMinFreeBytes(total, w.minFreeGB())
	}
	if fsErr == nil && total > 0 && free < needFree {
		failMsg(errors.New(formatNotEnoughSpace(free, needFree)))
		w.drainSyncFrames(conn, conn)
		return
	}

	projRoot, err := w.openProjectRoot(req.ProjectID, true)
	if err != nil {
		failMsg(err)
		w.drainSyncFrames(conn, conn)
		return
	}
	defer projRoot.Close()
	buildsRoot, err := openSubdirRoot(projRoot, "builds", true)
	if err != nil {
		failMsg(err)
		w.drainSyncFrames(conn, conn)
		return
	}
	defer buildsRoot.Close()
	tmpRoot, err := openSubdirRoot(projRoot, "tmp", true)
	if err != nil {
		failMsg(err)
		w.drainSyncFrames(conn, conn)
		return
	}
	defer tmpRoot.Close()

	isFresh := false
	if _, err := buildsRoot.Lstat(req.WorkKey); errors.Is(err, os.ErrNotExist) {
		isFresh = true
		if !req.FullSync {
			last(buildproto.WorkerMsg{Type: buildproto.MsgNeedFull, ID: req.ID, NeedFull: true, Error: "copy missing"})
			w.drainSyncFrames(conn, conn)
			return
		}
	} else if err != nil {
		failMsg(err)
		w.drainSyncFrames(conn, conn)
		return
	}
	copyRoot, err := openSubdirRoot(buildsRoot, req.WorkKey, isFresh)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !req.FullSync {
			last(buildproto.WorkerMsg{Type: buildproto.MsgNeedFull, ID: req.ID, NeedFull: true, Error: "copy missing"})
			w.drainSyncFrames(conn, conn)
			return
		}
		failMsg(err)
		w.drainSyncFrames(conn, conn)
		return
	}
	defer copyRoot.Close()

	if req.IsolateCopy {
		for _, sub := range []string{".cache", ".local", ".config", ".bun", ".gradle"} {
			r, subErr := openSubdirRoot(projRoot, sub, true)
			if subErr != nil {
				failMsg(subErr)
				w.drainSyncFrames(conn, conn)
				return
			}
			_ = r.Close()
		}
	}

	projDir := filepath.Join(w.projects, req.ProjectID)
	buildDir := filepath.Join(projDir, "builds", req.WorkKey)
	isolateBuildDir := ""
	if req.IsolateCopy {
		isolateBuildDir = buildDir
	}

	waitCancel()
	runCtx, cancel := context.WithTimeout(parentCtx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	runToken, err := newRunToken()
	if err != nil {
		failMsg(err)
		return
	}

	tmpName, tmpKey, err := w.mkdirRegisteredTemp(tmpRoot, req.ProjectID, "run-")
	if err != nil {
		failMsg(err)
		return
	}
	runTmpDir := filepath.Join(projDir, "tmp", tmpName)
	defer func() {
		_ = removeTreeNoFollow(context.Background(), tmpRoot, tmpName, true)
		w.unregisterActiveTmp(tmpKey)
	}()

	ar := &activeRun{projectID: req.ProjectID, workKey: req.WorkKey, runToken: runToken, tmpDir: runTmpDir, cancel: cancel}
	w.mu.Lock()
	delete(w.starting, req.ID)
	w.active[req.ID] = ar
	w.mu.Unlock()

	// Receive streamed files and deletions before starting.
	received, err := w.receiveSync(conn, copyRoot)
	if err != nil {
		failMsg(err)
		return
	}
	if req.FullSync {
		if err := w.removeExtraneousNonIgnored(runCtx, copyRoot, buildDir, received); err != nil {
			w.log.Warn("prune extraneous build files failed", "project_id", req.ProjectID, "work_key", req.WorkKey, "err", err)
		}
	}

	w.touchCopy(req.ProjectID, req.WorkKey)

	// Listen for an out-of-band cancel message on the same socket while executing.
	go func() {
		for {
			var msg buildproto.WorkerMsg
			if err := buildproto.ReadFrame(conn, &msg); err != nil {
				cancel()
				ar.kill(false)
				return
			}
			if msg.Type == buildproto.MsgCancel {
				cancel()
				ar.kill(false)
				return
			}
		}
	}()

	// Snapshot non-ignored files before running commands so only real changes return.
	preSnap, err := w.snapshotNonIgnored(runCtx, copyRoot, buildDir)
	if err != nil {
		w.log.Warn("pre-run snapshot failed", "project_id", req.ProjectID, "work_key", req.WorkKey, "err", err)
		preSnap = map[string]snapEntry{}
	}

	watchStop := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		w.watchDiskDuringRun(watchStop, ar)
	}()

	start := w.now()
	env := w.buildEnv(projDir, req.Env, runTmpDir, runToken, req.ProxyURL)
	streamWriter := &frameLogWriter{send: send, id: req.ID}
	var cmdTail noexecTail
	outWriter := io.MultiWriter(streamWriter, &cmdTail)

	setupRan := false
	setupOK := true
	exitCode := 0
	timedOut := false
	canceled := false
	runErrMsg := ""

	if req.SetupCmd != "" && (req.RunSetup || isFresh) {
		setupRan = true
		_, _ = fmt.Fprintf(streamWriter, "==> build_setup\n")
		code, to, ccl, runErr := w.execShell(runCtx, ar, projDir, buildDir, runTmpDir, isolateBuildDir, env, req.SetupCmd, outWriter)
		if runErr != nil {
			runErrMsg = runErr.Error()
			_, _ = fmt.Fprintf(streamWriter, "build worker: %v\n", runErr)
			if code == 0 {
				code = 1
			}
		}
		if code != 0 || to || ccl {
			if !to && !ccl {
				if hint := tmpNoexecHint(w.isTmpNoexec(), code, cmdTail.String(), runTmpDir); hint != "" {
					_, _ = io.WriteString(streamWriter, hint)
				}
			}
			setupOK = false
			exitCode = code
			timedOut = to
			canceled = ccl
		}
	}

	if setupOK {
		cmdTail.Reset()
		code, to, ccl, runErr := w.execShell(runCtx, ar, projDir, buildDir, runTmpDir, isolateBuildDir, env, req.Command, outWriter)
		if runErr != nil {
			runErrMsg = runErr.Error()
			_, _ = fmt.Fprintf(streamWriter, "build worker: %v\n", runErr)
			if code == 0 {
				code = 1
			}
		}
		if !to && !ccl {
			if hint := tmpNoexecHint(w.isTmpNoexec(), code, cmdTail.String(), runTmpDir); hint != "" {
				_, _ = io.WriteString(streamWriter, hint)
			}
		}
		exitCode = code
		timedOut = to
		canceled = ccl
	}
	close(watchStop)
	<-watchDone
	streamWriter.Flush()

	// Kill and reap any detached child of this finished run before touching the build copy.
	w.mu.Lock()
	ar.done = true
	w.mu.Unlock()
	w.reapOrphans()

	if diskErr := ar.diskErr.Load(); diskErr != nil {
		// Remove this build's copy and report failure without syncing back partial outputs.
		_ = w.removeBuildCopy(req.ProjectID, req.WorkKey)
		failMsg(errors.New(*diskErr))
		return
	}

	w.touchCopy(req.ProjectID, req.WorkKey)
	w.touchMiseTools(req.ProjectID, req.SetupCmd, req.Command)

	if !canceled && !req.IsolateCopy {
		postSnap, snapErr := w.snapshotNonIgnored(context.Background(), copyRoot, buildDir)
		if snapErr == nil {
			if err := w.sendSyncBack(send, req.ID, copyRoot, preSnap, postSnap); err != nil {
				w.log.Warn("sync back failed", "project_id", req.ProjectID, "work_key", req.WorkKey, "err", err)
			}
		}
	}

	dur := max(w.now().Sub(start).Milliseconds(), 0)
	last(buildproto.WorkerMsg{
		Type:       buildproto.MsgDone,
		ID:         req.ID,
		ExitCode:   exitCode,
		DurationMS: dur,
		TimedOut:   timedOut,
		Canceled:   canceled,
		SetupRan:   setupRan,
		SetupOK:    setupOK,
		Error:      runErrMsg,
	})
}

func (w *Worker) receiveSync(conn net.Conn, copyRoot *os.Root) (map[string]bool, error) {
	received := map[string]bool{}
	var (
		fileCount  int
		totalBytes int64
		curEntry   *buildproto.FileEntry
		curTmp     *os.File
		curTmpRel  string
		curRel     string
		curWritten int64
	)
	closeCur := func(remove bool) {
		if curTmp != nil {
			_ = curTmp.Close()
			if remove && curTmpRel != "" {
				_ = copyRoot.Remove(curTmpRel)
			}
			curTmp = nil
			curTmpRel = ""
		}
	}
	defer closeCur(true)

	for {
		var msg buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &msg); err != nil {
			return nil, err
		}
		switch msg.Type {
		case buildproto.MsgRunStart:
			if curTmp != nil {
				return nil, errors.New("incomplete file upload")
			}
			return received, nil
		case buildproto.MsgSyncDelete:
			for _, rel := range msg.Deleted {
				if !buildproto.IsSafeRelPath(rel) {
					continue
				}
				if err := checkNoSymlinkParentsRoot(copyRoot, rel); err != nil {
					continue
				}
				st, err := copyRoot.Lstat(rel)
				if err != nil {
					continue
				}
				if !st.IsDir() {
					_ = copyRoot.Remove(rel)
				}
			}
		case buildproto.MsgFileStart:
			if curTmp != nil || msg.File == nil {
				return nil, errors.New("unexpected file_start")
			}
			fileCount++
			if fileCount > buildproto.MaxSyncInFiles {
				return nil, errors.New("too many files synced")
			}
			ent := *msg.File
			if !buildproto.IsSafeRelPath(ent.Path) {
				return nil, fmt.Errorf("unsafe path %q", ent.Path)
			}
			if ent.Mode == "120000" {
				if err := buildproto.ValidateSymlinkTarget(ent.Path, ent.Target); err != nil {
					return nil, err
				}
				if err := ensureDirsRoot(copyRoot, ent.Path); err != nil {
					return nil, err
				}
				if st, err := copyRoot.Lstat(ent.Path); err == nil && st.IsDir() {
					_ = removeTreeNoFollow(context.Background(), copyRoot, ent.Path, true)
				} else if err == nil {
					_ = copyRoot.Remove(ent.Path)
				}
				if err := copyRoot.Symlink(ent.Target, ent.Path); err != nil {
					return nil, err
				}
				received[ent.Path] = true
				continue
			}
			if ent.Mode != "100644" && ent.Mode != "100755" {
				return nil, fmt.Errorf("unsupported file mode %q", ent.Mode)
			}
			if ent.Size < 0 || ent.Size > buildproto.MaxSyncInFileBytes {
				return nil, fmt.Errorf("file %q exceeds size cap", ent.Path)
			}
			if err := ensureDirsRoot(copyRoot, ent.Path); err != nil {
				return nil, err
			}
			tmpRel, tmp, err := createTempRoot(copyRoot, path.Dir(ent.Path), ".kura-sync-")
			if err != nil {
				return nil, err
			}
			curEntry = &ent
			curTmp = tmp
			curTmpRel = tmpRel
			curRel = ent.Path
			curWritten = 0
		case buildproto.MsgFileData:
			if curTmp == nil {
				return nil, errors.New("unexpected file_data")
			}
			if len(msg.Data) > buildproto.MaxChunkBytes {
				return nil, errors.New("file chunk exceeds limit")
			}
			curWritten += int64(len(msg.Data))
			totalBytes += int64(len(msg.Data))
			if curWritten > buildproto.MaxSyncInFileBytes || totalBytes > buildproto.MaxSyncInTotal {
				return nil, errors.New("synced data exceeds size cap")
			}
			if _, err := curTmp.Write(msg.Data); err != nil {
				return nil, err
			}
		case buildproto.MsgFileEnd:
			if curTmp == nil || curEntry == nil {
				return nil, errors.New("unexpected file_end")
			}
			mode := os.FileMode(0o644)
			if curEntry.Mode == "100755" {
				mode = 0o755
			}
			tmpRel := curTmpRel
			if err := curTmp.Chmod(mode); err != nil {
				return nil, err
			}
			if err := curTmp.Close(); err != nil {
				_ = copyRoot.Remove(tmpRel)
				curTmp = nil
				curTmpRel = ""
				return nil, err
			}
			curTmp = nil
			curTmpRel = ""
			if st, err := copyRoot.Lstat(curRel); err == nil && st.IsDir() {
				_ = removeTreeNoFollow(context.Background(), copyRoot, curRel, true)
			}
			if err := copyRoot.Rename(tmpRel, curRel); err != nil {
				_ = copyRoot.Remove(tmpRel)
				return nil, err
			}
			received[curEntry.Path] = true
			curEntry = nil
		default:
			return nil, fmt.Errorf("unexpected sync message %q", msg.Type)
		}
	}
}

// miseIdiomaticTools enables mise's idiomatic version files (such as go.mod,
// go.work, .go-version, package.json devEngines/packageManager, .nvmrc,
// .node-version, .python-version, rust-toolchain.toml, etc.). mise reads
// .tool-versions and mise.toml without this setting, and intentionally ignores
// compatibility ranges like package.json engines.node.
const miseIdiomaticTools = "bun,deno,dotnet,elixir,erlang,go,java,node,npm,pnpm,python,ruby,rust,swift,yarn,zig"

func (w *Worker) buildEnv(projDir string, extra map[string]string, tmpDir, runToken, proxyURL string) []string {
	if tmpDir == "" {
		tmpDir = w.tmpDir
	}
	miseData := filepath.Join(projDir, ".local", "share", "mise")
	miseCache := filepath.Join(projDir, ".cache", "mise")
	miseCfg := filepath.Join(projDir, ".config", "mise")
	miseState := filepath.Join(projDir, ".local", "state", "mise")
	cacheDir := filepath.Join(projDir, ".cache")
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys)+27)
	for _, k := range keys {
		env = append(env, k+"="+extra[k])
	}
	// Controlled paths and run token are appended last so dummy env cannot override them.
	env = append(env,
		"HOME="+projDir,
		"USER=kura",
		"LOGNAME=kura",
		"LANG=C.UTF-8",
		"TERM=xterm",
		"TMPDIR="+tmpDir,
		"GOTMPDIR="+tmpDir,
		"XDG_CONFIG_HOME="+filepath.Join(projDir, ".config"),
		"XDG_DATA_HOME="+filepath.Join(projDir, ".local", "share"),
		"XDG_CACHE_HOME="+cacheDir,
		"XDG_STATE_HOME="+filepath.Join(projDir, ".local", "state"),
		"MISE_DATA_DIR="+miseData,
		"MISE_CACHE_DIR="+miseCache,
		"MISE_CONFIG_DIR="+miseCfg,
		"MISE_STATE_DIR="+miseState,
		"MISE_DISABLE_UPDATE_WARNING=1",
		"MISE_IDIOMATIC_VERSION_FILE_ENABLE_TOOLS="+miseIdiomaticTools,
		"MISE_NOT_FOUND_AUTO_INSTALL=0",
		"MISE_NOT_FOUND_SYSTEM_FALLBACK=0",
		"GOCACHE="+filepath.Join(cacheDir, "go-build"),
		"GOPATH="+filepath.Join(cacheDir, "go"),
		"GOMODCACHE="+filepath.Join(cacheDir, "go", "pkg", "mod"),
		"npm_config_cache="+filepath.Join(cacheDir, "npm"),
		"CARGO_HOME="+filepath.Join(cacheDir, "cargo"),
		"RUSTUP_HOME="+filepath.Join(projDir, ".local", "share", "rustup"),
		"BUN_INSTALL="+filepath.Join(projDir, ".bun"),
		"GRADLE_USER_HOME="+filepath.Join(projDir, ".gradle"),
		"PIP_CACHE_DIR="+filepath.Join(cacheDir, "pip"),
		"UV_CACHE_DIR="+filepath.Join(cacheDir, "uv"),
		"PATH="+filepath.Join(miseData, "shims")+":/usr/local/bin:/usr/bin:/bin",
		runIDEnvKey+"="+runToken,
	)
	if proxyURL != "" {
		env = append(env,
			"HTTP_PROXY="+proxyURL,
			"HTTPS_PROXY="+proxyURL,
			"http_proxy="+proxyURL,
			"https_proxy="+proxyURL,
			"ALL_PROXY="+proxyURL,
			"all_proxy="+proxyURL,
			"NO_PROXY=localhost,127.0.0.1,::1",
			"no_proxy=localhost,127.0.0.1,::1",
		)
	}
	return env
}

func (w *Worker) startTracked(cmd *exec.Cmd) (func() error, error) {
	w.execMu.RLock()
	err := cmd.Start()
	if err != nil {
		w.execMu.RUnlock()
		return nil, err
	}
	pid := cmd.Process.Pid
	w.mu.Lock()
	w.helperPIDs[pid] = true
	w.mu.Unlock()
	w.execMu.RUnlock()
	return func() error {
		wErr := cmd.Wait()
		w.mu.Lock()
		delete(w.helperPIDs, pid)
		w.mu.Unlock()
		return wErr
	}, nil
}

func (w *Worker) execShell(ctx context.Context, ar *activeRun, projDir, workDir, tmpDir, isolateBuildDir string, env []string, command string, out io.Writer) (exitCode int, timedOut, canceled bool, err error) {
	waitDelay := w.waitDelay
	if waitDelay <= 0 {
		waitDelay = defaultStopGrace
	}
	var cmd *exec.Cmd
	if w.unconfined {
		cmd = exec.Command("/bin/sh", "-c", command)
	} else {
		if w.execHelper == "" {
			return 1, false, false, errors.New("build exec helper path is empty")
		}
		args := []string{"build-exec", "--project-dir", projDir, "--tmp-dir", tmpDir}
		if isolateBuildDir != "" {
			args = append(args, "--build-dir", isolateBuildDir)
		}
		args = append(args, "--", "/bin/sh", "-c", command)
		cmd = exec.Command(w.execHelper, args...)
	}
	cmd.Dir = workDir
	cmd.Env = env
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = waitDelay
	configureProcGroup(cmd)

	w.execMu.RLock()
	startErr := cmd.Start()
	if startErr != nil {
		w.execMu.RUnlock()
		return 1, false, false, startErr
	}
	pid := cmd.Process.Pid
	ar.setPGID(pid)
	w.execMu.RUnlock()

	done := make(chan error, 1)
	go func() {
		// Wait without reaping so any background child still in the group is
		// killed before the kernel can reuse pid/pgid, preventing cmd.Wait from
		// hanging until timeout when that child keeps stdout/stderr open.
		waitLeaderExit(pid)
		ar.markReapingAndKill()
		waitErr := cmd.Wait()
		ar.markReaped()
		done <- waitErr
	}()

	select {
	case err = <-done:
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			timedOut = true
		} else {
			canceled = true
		}
		ar.kill(false)
		timer := time.NewTimer(waitDelay)
		select {
		case err = <-done:
			timer.Stop()
		case <-timer.C:
			ar.markReapingAndKill()
			err = <-done
		}
	}
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil {
		err = nil
		if cmd.ProcessState.ExitCode() != 0 {
			return cmd.ProcessState.ExitCode(), timedOut, canceled, nil
		}
		return 0, timedOut, canceled, nil
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), timedOut, canceled, nil
		}
		return 1, timedOut, canceled, err
	}
	if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() != 0 {
		return cmd.ProcessState.ExitCode(), timedOut, canceled, nil
	}
	return 0, timedOut, canceled, nil
}

type snapEntry struct {
	mode string
	hash string
	size int64
}

func (w *Worker) listNonIgnoredPaths(ctx context.Context, buildDir string) ([]string, error) {
	tmpRoot, err := os.OpenRoot(w.tmpDir)
	if err != nil {
		return nil, err
	}
	defer tmpRoot.Close()
	tmpName, tmpKey, err := w.mkdirRegisteredTemp(tmpRoot, "", "kura-git-")
	if err != nil {
		return nil, err
	}
	tmpGit := filepath.Join(w.tmpDir, tmpName)
	defer func() {
		_ = removeTreeNoFollow(context.Background(), tmpRoot, tmpName, true)
		w.unregisterActiveTmp(tmpKey)
	}()

	gitEnv := []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + tmpGit,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_COUNT=6",
		"GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/dev/null",
		"GIT_CONFIG_KEY_1=core.fsmonitor", "GIT_CONFIG_VALUE_1=false",
		"GIT_CONFIG_KEY_2=core.attributesFile", "GIT_CONFIG_VALUE_2=/dev/null",
		"GIT_CONFIG_KEY_3=core.excludesFile", "GIT_CONFIG_VALUE_3=/dev/null",
		"GIT_CONFIG_KEY_4=submodule.recurse", "GIT_CONFIG_VALUE_4=false",
		"GIT_CONFIG_KEY_5=gc.auto", "GIT_CONFIG_VALUE_5=0",
	}
	initCmd := exec.CommandContext(ctx, "git", "init", "--bare", tmpGit)
	initCmd.Env = gitEnv
	waitInit, err := w.startTracked(initCmd)
	if err != nil {
		return nil, err
	}
	if err := waitInit(); err != nil {
		return nil, err
	}
	lsCmd := exec.CommandContext(ctx, "git", "--git-dir="+tmpGit, "--work-tree="+buildDir,
		"ls-files", "--others", "--exclude-standard", "-z")
	lsCmd.Env = gitEnv
	var lsOut bytes.Buffer
	lsCmd.Stdout = &lsOut
	waitLS, err := w.startTracked(lsCmd)
	if err != nil {
		return nil, err
	}
	if err := waitLS(); err != nil {
		return nil, err
	}
	raw := lsOut.Bytes()
	parts := bytes.Split(raw, []byte{0})
	paths := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		rel := string(p)
		if !buildproto.IsSafeRelPath(rel) {
			continue
		}
		paths = append(paths, rel)
	}
	return paths, nil
}

func (w *Worker) removeExtraneousNonIgnored(ctx context.Context, copyRoot *os.Root, buildDir string, received map[string]bool) error {
	paths, err := w.listNonIgnoredPaths(ctx, buildDir)
	if err != nil {
		return err
	}
	for _, rel := range paths {
		if received[rel] {
			continue
		}
		if err := checkNoSymlinkParentsRoot(copyRoot, rel); err != nil {
			continue
		}
		st, err := copyRoot.Lstat(rel)
		if err != nil || st.IsDir() {
			continue
		}
		if err := copyRoot.Remove(rel); err == nil {
			pruneEmptyParentsRoot(copyRoot, path.Dir(rel))
		}
	}
	return nil
}

func pruneEmptyParentsRoot(root *os.Root, dir string) {
	dir = path.Clean(dir)
	for dir != "." && dir != "" && dir != "/" {
		if err := root.Remove(dir); err != nil {
			return
		}
		dir = path.Dir(dir)
	}
}

func (w *Worker) snapshotNonIgnored(ctx context.Context, copyRoot *os.Root, buildDir string) (map[string]snapEntry, error) {
	paths, err := w.listNonIgnoredPaths(ctx, buildDir)
	if err != nil {
		return nil, err
	}
	out := map[string]snapEntry{}
	for _, rel := range paths {
		if len(out) >= buildproto.MaxSyncInFiles {
			break
		}
		if err := checkNoSymlinkParentsRoot(copyRoot, rel); err != nil {
			continue
		}
		st, err := copyRoot.Lstat(rel)
		if err != nil {
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 {
			target, err := copyRoot.Readlink(rel)
			if err != nil || buildproto.ValidateSymlinkTarget(rel, target) != nil {
				continue
			}
			sum := sha256.Sum256([]byte("symlink\x00" + target))
			out[rel] = snapEntry{mode: "120000", hash: hex.EncodeToString(sum[:]), size: int64(len(target))}
			continue
		}
		if !st.Mode().IsRegular() || st.Size() > maxFileReadBytes {
			continue
		}
		hash, err := hashFileRootNoFollow(copyRoot, rel)
		if err != nil {
			continue
		}
		mode := "100644"
		if st.Mode()&0o111 != 0 {
			mode = "100755"
		}
		out[rel] = snapEntry{mode: mode, hash: hash, size: st.Size()}
	}
	return out, nil
}

func (w *Worker) sendSyncBack(send func(buildproto.WorkerMsg) error, id string, copyRoot *os.Root, pre, post map[string]snapEntry) error {
	var changed []string
	for rel, after := range post {
		before, ok := pre[rel]
		if !ok || before.mode != after.mode || before.hash != after.hash {
			changed = append(changed, rel)
		}
	}
	sort.Strings(changed)
	var deleted []string
	for rel := range pre {
		if _, ok := post[rel]; !ok {
			deleted = append(deleted, rel)
		}
	}
	sort.Strings(deleted)
	if len(deleted) > buildproto.MaxDeletedFiles {
		deleted = deleted[:buildproto.MaxDeletedFiles]
	}
	if len(changed) == 0 && len(deleted) == 0 {
		return nil
	}
	if err := send(buildproto.WorkerMsg{Type: buildproto.MsgSyncStart, ID: id}); err != nil {
		return err
	}
	var totalBytes int64
	sentFiles := 0
	buf := make([]byte, buildproto.MaxChunkBytes)
	for _, rel := range changed {
		if sentFiles >= buildproto.MaxSyncOutFiles {
			break
		}
		ent := post[rel]
		if !buildproto.IsSafeRelPath(rel) || checkNoSymlinkParentsRoot(copyRoot, rel) != nil {
			continue
		}
		if ent.mode == "120000" {
			target, err := copyRoot.Readlink(rel)
			if err != nil || buildproto.ValidateSymlinkTarget(rel, target) != nil {
				continue
			}
			sentFiles++
			if err := send(buildproto.WorkerMsg{
				Type: buildproto.MsgFileStart,
				ID:   id,
				File: &buildproto.FileEntry{Path: rel, Mode: "120000", Target: target},
			}); err != nil {
				return err
			}
			continue
		}
		if ent.size > buildproto.MaxSyncOutFileBytes || totalBytes+ent.size > buildproto.MaxSyncOutTotal {
			continue
		}
		f, err := openFileRootNoFollow(copyRoot, rel)
		if err != nil {
			continue
		}
		if err := send(buildproto.WorkerMsg{
			Type: buildproto.MsgFileStart,
			ID:   id,
			File: &buildproto.FileEntry{Path: rel, Mode: ent.mode, Size: ent.size},
		}); err != nil {
			f.Close()
			return err
		}
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				totalBytes += int64(n)
				if totalBytes > buildproto.MaxSyncOutTotal {
					break
				}
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				if err := send(buildproto.WorkerMsg{Type: buildproto.MsgFileData, ID: id, Data: chunk}); err != nil {
					f.Close()
					return err
				}
			}
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				f.Close()
				return rerr
			}
		}
		f.Close()
		sentFiles++
		if err := send(buildproto.WorkerMsg{Type: buildproto.MsgFileEnd, ID: id}); err != nil {
			return err
		}
	}
	if len(deleted) > 0 {
		for i := 0; i < len(deleted); i += 100 {
			end := min(i+100, len(deleted))
			if err := send(buildproto.WorkerMsg{Type: buildproto.MsgSyncDelete, ID: id, Deleted: deleted[i:end]}); err != nil {
				return err
			}
		}
	}
	return nil
}

type frameLogWriter struct {
	send func(buildproto.WorkerMsg) error
	id   string
	mu   sync.Mutex
	buf  []byte
}

func (f *frameLogWriter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := len(p)
	for len(p) > 0 {
		n := min(len(p), buildproto.MaxChunkBytes)
		chunk := make([]byte, n)
		copy(chunk, p[:n])
		_ = f.send(buildproto.WorkerMsg{Type: buildproto.MsgOutput, ID: f.id, Data: chunk})
		p = p[n:]
	}
	return total, nil
}

func (f *frameLogWriter) Flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.flushLocked()
}

func (f *frameLogWriter) flushLocked() {
	if len(f.buf) == 0 {
		return
	}
	chunk := make([]byte, len(f.buf))
	copy(chunk, f.buf)
	f.buf = f.buf[:0]
	_ = f.send(buildproto.WorkerMsg{Type: buildproto.MsgOutput, ID: f.id, Data: chunk})
}

func (w *Worker) openProjectRoot(projectID string, create bool) (*os.Root, error) {
	workRoot, err := os.OpenRoot(w.dir)
	if err != nil {
		return nil, err
	}
	defer workRoot.Close()
	projectsRoot, err := openSubdirRoot(workRoot, "projects", create)
	if err != nil {
		return nil, err
	}
	defer projectsRoot.Close()
	return openSubdirRoot(projectsRoot, projectID, create)
}

func openSubdirRoot(parent *os.Root, name string, create bool) (*os.Root, error) {
	if create {
		if err := parent.Mkdir(name, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("create %s: %w", name, err)
		}
	}
	st, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil, fmt.Errorf("%s must be a real directory", name)
	}
	return parent.OpenRoot(name)
}

func (w *Worker) mkdirRegisteredTemp(root *os.Root, projectID, prefix string) (string, string, error) {
	var b [8]byte
	for range 32 {
		if _, err := rand.Read(b[:]); err != nil {
			return "", "", err
		}
		name := prefix + hex.EncodeToString(b[:])
		key := name
		if projectID != "" {
			key = projectTmpKey(projectID, name)
		}
		w.mu.Lock()
		if w.activeTmp[key] {
			w.mu.Unlock()
			continue
		}
		w.activeTmp[key] = true
		hook := w.afterRegisterTmp
		w.mu.Unlock()
		if hook != nil {
			hook(key)
		}
		if err := root.Mkdir(name, 0o700); err == nil {
			return name, key, nil
		} else if errors.Is(err, os.ErrExist) {
			w.unregisterActiveTmp(key)
			continue
		} else {
			w.unregisterActiveTmp(key)
			return "", "", err
		}
	}
	return "", "", errors.New("could not create unique temp directory")
}

func createTempRoot(root *os.Root, dirRel, prefix string) (string, *os.File, error) {
	var b [8]byte
	for range 32 {
		if _, err := rand.Read(b[:]); err != nil {
			return "", nil, err
		}
		name := prefix + hex.EncodeToString(b[:])
		rel := name
		if dirRel != "" && dirRel != "." {
			rel = path.Join(dirRel, name)
		}
		f, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err == nil {
			return rel, f, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", nil, err
		}
	}
	return "", nil, errors.New("could not create unique temp file")
}

func ensureDirsRoot(root *os.Root, rel string) error {
	dir := path.Dir(rel)
	if dir == "." || dir == "" {
		return nil
	}
	cur := ""
	for _, part := range strings.Split(dir, "/") {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur = path.Join(cur, part)
		}
		st, err := root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if err := root.Mkdir(cur, 0o755); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return fmt.Errorf("parent %q is not a real directory", part)
		}
	}
	return nil
}

func checkNoSymlinkParentsRoot(root *os.Root, rel string) error {
	dir := path.Dir(rel)
	if dir == "." || dir == "" {
		return nil
	}
	cur := ""
	for _, part := range strings.Split(dir, "/") {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur = path.Join(cur, part)
		}
		st, err := root.Lstat(cur)
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return fmt.Errorf("parent %q is not a real directory", part)
		}
	}
	return nil
}

func hashFileRootNoFollow(root *os.Root, rel string) (string, error) {
	f, err := openFileRootNoFollow(root, rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

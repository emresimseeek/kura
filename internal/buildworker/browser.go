package buildworker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/browser"
	"github.com/emresimseeek/kura/internal/buildenv"
	"github.com/emresimseeek/kura/internal/buildproto"
)

type activeBrowser struct {
	id        string
	projectID string
	workKey   string
	runToken  string
	done      bool
	mu        sync.Mutex
	pgid      int
	reaped    bool
	cancel    context.CancelFunc
	sess      *browser.Session
}

func (b *activeBrowser) setPGID(pgid int) {
	b.mu.Lock()
	b.pgid = pgid
	b.reaped = false
	b.mu.Unlock()
}

func (b *activeBrowser) kill(hard bool) {
	b.mu.Lock()
	pgid := b.pgid
	reaped := b.reaped
	b.mu.Unlock()
	if pgid > 0 && !reaped {
		killProcGroup(pgid, hard)
	}
}

func (b *activeBrowser) markReaped() {
	b.mu.Lock()
	b.pgid = 0
	b.reaped = true
	b.mu.Unlock()
}

// FindBrowserBinary locates the Debian chromium-headless-shell binary in the builder image.
func FindBrowserBinary() string {
	if custom := strings.TrimSpace(os.Getenv("KURA_BROWSER_BIN")); custom != "" {
		if st, err := os.Stat(custom); err == nil && !st.IsDir() {
			return custom
		}
		return ""
	}
	if p, err := exec.LookPath("chromium-headless-shell"); err == nil {
		return p
	}
	for _, p := range []string{"/usr/bin/chromium-headless-shell", "/usr/lib/chromium/chromium-headless-shell"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func (w *Worker) stopActiveAppsAndBrowsers() {
	w.mu.Lock()
	apps := make([]*activeRun, 0, len(w.apps))
	for _, a := range w.apps {
		apps = append(apps, a)
	}
	browsers := make([]*activeBrowser, 0, len(w.browsers))
	for _, b := range w.browsers {
		browsers = append(browsers, b)
	}
	w.mu.Unlock()
	for _, a := range apps {
		a.cancel()
		a.kill(false)
	}
	for _, b := range browsers {
		b.cancel()
		b.kill(false)
	}
}

func (w *Worker) handleAppStop(conn net.Conn, req buildproto.WorkerMsg) {
	if req.ID != "" {
		w.mu.Lock()
		ar := w.apps[req.ID]
		w.mu.Unlock()
		if ar != nil {
			ar.cancel()
			ar.kill(false)
		}
	}
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
}

func (w *Worker) handleAppStart(parentCtx context.Context, conn net.Conn, req buildproto.WorkerMsg) {
	var writeMu sync.Mutex
	synced := false // set before anything else writes, then only read
	send := func(m buildproto.WorkerMsg) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		m.Synced = synced && m.Type != buildproto.MsgOutput
		return buildproto.WriteFrame(conn, m)
	}
	failMsg := func(err error) {
		_ = send(buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, Error: err.Error()})
	}

	if req.Protocol != buildproto.ProtocolVersion {
		failMsg(fmt.Errorf("unsupported protocol version %d", req.Protocol))
		return
	}
	if req.ID == "" || len(req.ID) > 128 {
		failMsg(errors.New("invalid app id"))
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
	if req.Port <= 0 || req.Port > 65535 {
		failMsg(errors.New("port must be between 1 and 65535"))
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
	startTimeout := req.TimeoutSec
	if startTimeout <= 0 {
		startTimeout = buildproto.DefaultAppTimeoutSec
	}
	if startTimeout > buildproto.MaxAppTimeoutSec {
		startTimeout = buildproto.MaxAppTimeoutSec
	}
	if !w.unconfined {
		if _, err := probeLandlock(); err != nil {
			failMsg(err)
			w.drainSyncFrames(conn, conn)
			return
		}
	}

	// Apps use their own semaphore separate from w.sem so running apps never block builds.
	select {
	case w.appSem <- struct{}{}:
		defer func() { <-w.appSem }()
	default:
		failMsg(errors.New("too many apps running on this builder"))
		w.drainSyncFrames(conn, conn)
		return
	}

	w.mu.Lock()
	_, exists := w.apps[req.ID]
	w.mu.Unlock()
	if exists {
		failMsg(errors.New("duplicate app id"))
		w.drainSyncFrames(conn, conn)
		return
	}

	// Like a build: nothing starts in a copy that is being cleaned or removed.
	waitCtx, waitCancel := context.WithTimeout(parentCtx, time.Minute)
	defer waitCancel()
	if err := w.waitIfDrainingOrRemoving(waitCtx, req.ID, buildproto.BuildCopyRef{ProjectID: req.ProjectID, WorkKey: req.WorkKey}); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.New("the builder was still cleaning its disk; try again")
		}
		failMsg(err)
		w.drainSyncFrames(conn, conn)
		return
	}
	defer func() {
		w.mu.Lock()
		delete(w.starting, req.ID)
		w.mu.Unlock()
		w.maybeDrainClean(parentCtx)
	}()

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
			_ = send(buildproto.WorkerMsg{Type: buildproto.MsgNeedFull, ID: req.ID, NeedFull: true, Error: "copy missing"})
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
		failMsg(err)
		w.drainSyncFrames(conn, conn)
		return
	}
	defer copyRoot.Close()

	projDir := filepath.Join(w.projects, req.ProjectID)
	buildDir := filepath.Join(projDir, "builds", req.WorkKey)

	runToken, err := newRunToken()
	if err != nil {
		failMsg(err)
		return
	}
	tmpName, tmpKey, err := w.mkdirRegisteredTemp(tmpRoot, req.ProjectID, "app-")
	if err != nil {
		failMsg(err)
		return
	}
	appTmpDir := filepath.Join(projDir, "tmp", tmpName)
	defer func() {
		_ = removeTreeNoFollow(context.Background(), tmpRoot, tmpName, true)
		w.unregisterActiveTmp(tmpKey)
	}()

	appCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	ar := &activeRun{projectID: req.ProjectID, workKey: req.WorkKey, runToken: runToken, tmpDir: appTmpDir, cancel: cancel}
	w.mu.Lock()
	delete(w.starting, req.ID)
	w.apps[req.ID] = ar
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		ar.done = true
		delete(w.apps, req.ID)
		w.mu.Unlock()
		w.reapOrphans()
	}()

	received, err := w.receiveSync(conn, copyRoot)
	if err != nil {
		failMsg(err)
		return
	}
	if req.FullSync {
		if err := w.removeExtraneousNonIgnored(appCtx, copyRoot, buildDir, received); err != nil {
			w.log.Warn("prune extraneous build files failed", "project_id", req.ProjectID, "work_key", req.WorkKey, "err", err)
		}
	}
	synced = true
	w.touchCopy(req.ProjectID, req.WorkKey)

	// Listen for MsgAppStop / MsgCancel / EOF on the persistent app socket.
	go func() {
		for {
			var msg buildproto.WorkerMsg
			if err := buildproto.ReadFrame(conn, &msg); err != nil {
				cancel()
				ar.kill(false)
				return
			}
			if msg.Type == buildproto.MsgAppStop || msg.Type == buildproto.MsgCancel {
				cancel()
				ar.kill(false)
				return
			}
		}
	}()

	watchStop, watchDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watchDone)
		w.watchDiskDuringRun(watchStop, ar)
	}()
	defer func() {
		close(watchStop)
		<-watchDone
	}()

	misePaths, miseTools := w.resolveMiseBinPaths(appCtx, projDir, buildDir, appTmpDir)
	defer func() {
		w.touchMiseTools(req.ProjectID, req.SetupCmd, req.Command, miseTools...)
	}()
	env := w.buildEnv(projDir, req.Env, appTmpDir, runToken, req.ProxyURL, misePaths...)
	streamWriter := &frameLogWriter{send: send, id: req.ID}
	var cmdTail noexecTail
	outWriter := io.MultiWriter(streamWriter, &cmdTail)

	setupRan := false
	setupOK := true
	if req.SetupCmd != "" && (req.RunSetup || isFresh) {
		setupRan = true
		_, _ = fmt.Fprintf(streamWriter, "==> build_setup\n")
		setupCtx, setupCancel := context.WithTimeout(appCtx, time.Duration(buildproto.MaxAppTimeoutSec)*time.Second)
		code, to, ccl, runErr := w.execShell(setupCtx, ar, projDir, buildDir, appTmpDir, env, req.SetupCmd, outWriter)
		setupCancel()
		if runErr != nil && code == 0 {
			code = 1
		}
		if code != 0 || to || ccl {
			if !to && !ccl {
				if hint := tmpNoexecHint(w.isTmpNoexec(), code, cmdTail.String(), appTmpDir); hint != "" {
					_, _ = io.WriteString(streamWriter, hint)
				}
			}
			setupOK = false
			streamWriter.Flush()
			_ = send(buildproto.WorkerMsg{
				Type:     buildproto.MsgDone,
				ID:       req.ID,
				ExitCode: code,
				TimedOut: to,
				Canceled: ccl,
				SetupRan: true,
				SetupOK:  false,
				Error:    "build_setup failed",
			})
			return
		}
		var newTools []string
		misePaths, newTools = w.resolveMiseBinPaths(appCtx, projDir, buildDir, appTmpDir)
		miseTools = mergeUniqueStrings(miseTools, newTools)
		env = w.buildEnv(projDir, req.Env, appTmpDir, runToken, req.ProxyURL, misePaths...)
	}

	// The builder has one loopback for all jobs. An app that already listens there belongs
	// to another job, or to the one that this job has just stopped, and must not be taken
	// for the one that starts now.
	if !waitPortFree(appCtx, req.Port, buildproto.AppPortWait) {
		_ = send(buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, SetupRan: setupRan, SetupOK: setupOK,
			Error: fmt.Sprintf("port %d is in use by another app on this builder; start yours on another port", req.Port)})
		return
	}

	// Start the app process group and wait until the port accepts TCP connections.
	cmdTail.Reset()
	exitCh := make(chan struct {
		code int
		err  error
	}, 1)
	go func() {
		code, to, ccl, err := w.execShell(appCtx, ar, projDir, buildDir, appTmpDir, env, req.Command, outWriter)
		if !to && !ccl {
			if hint := tmpNoexecHint(w.isTmpNoexec(), code, cmdTail.String(), appTmpDir); hint != "" {
				_, _ = io.WriteString(streamWriter, hint)
			}
		}
		exitCh <- struct {
			code int
			err  error
		}{code: code, err: err}
	}()

	readyDeadline := time.NewTimer(time.Duration(startTimeout) * time.Second)
	defer readyDeadline.Stop()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()

	ready := false
	for !ready {
		if portOpen(appCtx, req.Port) {
			ready = true
			break
		}
		select {
		case res := <-exitCh:
			streamWriter.Flush()
			msg := fmt.Sprintf("app exited (code %d) before port %d became ready", res.code, req.Port)
			if res.err != nil {
				msg = msg + ": " + res.err.Error()
			}
			_ = send(buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, ExitCode: res.code, SetupRan: setupRan, SetupOK: setupOK, Error: msg})
			return
		case <-readyDeadline.C:
			cancel()
			ar.kill(false)
			res := <-exitCh
			streamWriter.Flush()
			_ = send(buildproto.WorkerMsg{
				Type:     buildproto.MsgError,
				ID:       req.ID,
				ExitCode: res.code,
				TimedOut: true,
				SetupRan: setupRan,
				SetupOK:  setupOK,
				Error:    fmt.Sprintf("app did not open port %d within %ds", req.Port, startTimeout),
			})
			return
		case <-appCtx.Done():
			res := <-exitCh
			streamWriter.Flush()
			_ = send(buildproto.WorkerMsg{Type: buildproto.MsgDone, ID: req.ID, ExitCode: res.code, Canceled: true, SetupRan: setupRan, SetupOK: setupOK})
			return
		case <-tick.C:
		}
	}

	if err := send(buildproto.WorkerMsg{Type: buildproto.MsgAppReady, ID: req.ID, Port: req.Port, SetupRan: setupRan, SetupOK: setupOK}); err != nil {
		cancel()
		ar.kill(false)
		<-exitCh
		return
	}

	// Keep streaming app logs until process exits or caller closes/stops the app.
	res := <-exitCh
	streamWriter.Flush()
	endErr := ""
	if diskErr := ar.diskErr.Load(); diskErr != nil {
		endErr = *diskErr
	}
	_ = send(buildproto.WorkerMsg{
		Type:     buildproto.MsgDone,
		ID:       req.ID,
		ExitCode: res.code,
		Error:    endErr,
		Canceled: appCtx.Err() != nil,
		SetupRan: setupRan,
		SetupOK:  setupOK,
	})
}

// portOpen asks both loopback addresses: servers that listen on "localhost" may take only ::1.
func portOpen(ctx context.Context, port int) bool {
	d := net.Dialer{Timeout: 400 * time.Millisecond}
	for _, host := range []string{"127.0.0.1", "::1"} {
		if c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port))); err == nil {
			_ = c.Close()
			return true
		}
	}
	return false
}

// waitPortFree gives an app that was just stopped a moment to let go of its port.
func waitPortFree(ctx context.Context, port int, wait time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for portOpen(ctx, port) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(150 * time.Millisecond):
		}
	}
	return ctx.Err() == nil
}

func (w *Worker) handleBrowserSession(parentCtx context.Context, conn net.Conn, req buildproto.WorkerMsg) {
	send := func(m buildproto.WorkerMsg) error {
		return buildproto.WriteFrame(conn, m)
	}
	failMsg := func(err error) {
		_ = send(buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, Error: err.Error()})
	}

	if req.Protocol != buildproto.ProtocolVersion {
		failMsg(fmt.Errorf("unsupported protocol version %d", req.Protocol))
		return
	}
	if w.browserBin == "" {
		failMsg(errors.New("browser is not installed in this builder image"))
		return
	}
	if req.ID == "" || len(req.ID) > 128 {
		failMsg(errors.New("invalid browser session id"))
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
	safeURL, err := browser.ValidatePageURL(req.URL, req.Port)
	if err != nil {
		failMsg(err)
		return
	}
	if !w.unconfined {
		if _, err := probeLandlock(); err != nil {
			failMsg(err)
			return
		}
	}

	select {
	case w.browserSem <- struct{}{}:
		defer func() { <-w.browserSem }()
	default:
		failMsg(errors.New("browser limit reached on this builder"))
		return
	}

	projRoot, err := w.openProjectRoot(req.ProjectID, true)
	if err != nil {
		failMsg(err)
		return
	}
	defer projRoot.Close()
	tmpRoot, err := openSubdirRoot(projRoot, "tmp", true)
	if err != nil {
		failMsg(err)
		return
	}
	defer tmpRoot.Close()

	projDir := filepath.Join(w.projects, req.ProjectID)
	runToken, err := newRunToken()
	if err != nil {
		failMsg(err)
		return
	}
	tmpName, tmpKey, err := w.mkdirRegisteredTemp(tmpRoot, req.ProjectID, "browser-")
	if err != nil {
		failMsg(err)
		return
	}
	browserTmpDir := filepath.Join(projDir, "tmp", tmpName)
	profileDir := filepath.Join(browserTmpDir, "profile")
	defer func() {
		_ = removeTreeNoFollow(context.Background(), tmpRoot, tmpName, true)
		w.unregisterActiveTmp(tmpKey)
	}()

	sessCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	ab := &activeBrowser{
		id:        req.ID,
		projectID: req.ProjectID,
		workKey:   req.WorkKey,
		runToken:  runToken,
		cancel:    cancel,
	}
	w.mu.Lock()
	if _, exists := w.browsers[req.ID]; exists {
		w.mu.Unlock()
		failMsg(errors.New("duplicate browser session id"))
		return
	}
	w.browsers[req.ID] = ab
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		ab.done = true
		delete(w.browsers, req.ID)
		w.mu.Unlock()
		w.reapOrphans()
	}()

	execHelper := ""
	if !w.unconfined {
		execHelper = w.execHelper
	}
	env := w.buildEnv(projDir, nil, browserTmpDir, runToken, "")
	sess, err := browser.Launch(sessCtx, browser.LaunchOptions{
		Binary:        w.browserBin,
		ProfileDir:    profileDir,
		AppPort:       req.Port,
		NoSandbox:     w.browserNoSandbox,
		ExecHelper:    execHelper,
		ProjectDir:    projDir,
		TmpDir:        browserTmpDir,
		Env:           env,
		ProxyAddr:     req.ProxyAddr,
		ProxyUser:     req.ProxyUser,
		ProxyPass:     req.ProxyPass,
		ConfigureProc: configureProcGroup,
		KillProc:      killProcGroup,
		WaitLeader:    waitLeaderExit,
		LockStart:     w.execMu.RLock,
		UnlockStart:   w.execMu.RUnlock,
		OnStarted:     ab.setPGID,
	})
	if err != nil {
		failMsg(err)
		return
	}
	ab.sess = sess
	defer func() {
		if err := sess.Close(); err != nil && w.log != nil {
			w.log.Warn("browser session close failed", "err", err)
		}
		ab.markReaped()
	}()

	openCtx, openCancel := context.WithTimeout(sessCtx, 30*time.Second)
	info, err := sess.Open(openCtx, safeURL, req.Width, req.Height, req.Theme)
	openCancel()
	if err != nil {
		failMsg(err)
		return
	}
	if err := send(buildproto.WorkerMsg{
		Type:          buildproto.MsgDone,
		ID:            req.ID,
		OK:            true,
		URL:           info.URL,
		Title:         info.Title,
		ConsoleErrors: info.ConsoleErrors,
	}); err != nil {
		return
	}

	// Serve follow-up commands on this same socket until closed or idle.
	for {
		var msg buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &msg); err != nil {
			return
		}
		if sessCtx.Err() != nil {
			return
		}
		switch msg.Type {
		case buildproto.MsgBrowserClose:
			_ = send(buildproto.WorkerMsg{Type: buildproto.MsgDone, ID: req.ID, OK: true})
			return
		case buildproto.MsgBrowserOpen:
			cCtx, cCancel := context.WithTimeout(sessCtx, 30*time.Second)
			info, err := sess.Open(cCtx, msg.URL, msg.Width, msg.Height, msg.Theme)
			cCancel()
			if err != nil {
				_ = send(buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, Error: err.Error()})
				continue
			}
			_ = send(buildproto.WorkerMsg{
				Type:          buildproto.MsgDone,
				ID:            req.ID,
				OK:            true,
				URL:           info.URL,
				Title:         info.Title,
				ConsoleErrors: info.ConsoleErrors,
			})
		case buildproto.MsgBrowserAct:
			steps := make([]browser.Step, 0, len(msg.Steps))
			for _, st := range msg.Steps {
				steps = append(steps, browser.Step{
					Action:    st.Action,
					Selector:  st.Selector,
					Text:      st.Text,
					Key:       st.Key,
					Value:     st.Value,
					Clear:     st.Clear,
					X:         st.X,
					Y:         st.Y,
					TimeoutMS: st.TimeoutMS,
				})
			}
			cCtx, cCancel := context.WithTimeout(sessCtx, 60*time.Second)
			info, done, err := sess.Act(cCtx, steps)
			cCancel()
			if err != nil {
				_ = send(buildproto.WorkerMsg{
					Type:           buildproto.MsgError,
					ID:             req.ID,
					Error:          err.Error(),
					URL:            info.URL,
					Title:          info.Title,
					ConsoleErrors:  info.ConsoleErrors,
					CompletedSteps: done,
				})
				continue
			}
			_ = send(buildproto.WorkerMsg{
				Type:           buildproto.MsgDone,
				ID:             req.ID,
				OK:             true,
				URL:            info.URL,
				Title:          info.Title,
				ConsoleErrors:  info.ConsoleErrors,
				CompletedSteps: done,
			})
		case buildproto.MsgBrowserLook:
			cCtx, cCancel := context.WithTimeout(sessCtx, 30*time.Second)
			res, err := sess.Look(cCtx, browser.LookOptions{
				FullPage: msg.FullPage,
				Selector: msg.Selector,
				Format:   msg.Format,
			})
			cCancel()
			if err != nil {
				_ = send(buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, Error: err.Error()})
				continue
			}
			if err := send(buildproto.WorkerMsg{
				Type: buildproto.MsgFileStart,
				ID:   req.ID,
				File: &buildproto.FileEntry{Path: "shot", Mode: "100644", Size: int64(len(res.Data))},
			}); err != nil {
				return
			}
			for off := 0; off < len(res.Data); off += buildproto.MaxChunkBytes {
				end := min(off+buildproto.MaxChunkBytes, len(res.Data))
				if err := send(buildproto.WorkerMsg{Type: buildproto.MsgFileData, ID: req.ID, Data: res.Data[off:end]}); err != nil {
					return
				}
			}
			if err := send(buildproto.WorkerMsg{Type: buildproto.MsgFileEnd, ID: req.ID}); err != nil {
				return
			}
			if err := send(buildproto.WorkerMsg{
				Type:          buildproto.MsgDone,
				ID:            req.ID,
				OK:            true,
				URL:           res.URL,
				Title:         res.Title,
				ConsoleErrors: res.ConsoleErrors,
				ImageMIME:     res.MIME,
				ImageWidth:    res.Width,
				ImageHeight:   res.Height,
			}); err != nil {
				return
			}
		case buildproto.MsgBrowserRead:
			cCtx, cCancel := context.WithTimeout(sessCtx, 15*time.Second)
			info, text, err := sess.Read(cCtx, msg.ReadMode)
			cCancel()
			if err != nil {
				_ = send(buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, Error: err.Error()})
				continue
			}
			_ = send(buildproto.WorkerMsg{
				Type:          buildproto.MsgDone,
				ID:            req.ID,
				OK:            true,
				URL:           info.URL,
				Title:         info.Title,
				ConsoleErrors: info.ConsoleErrors,
				Text:          text,
			})
		default:
			_ = send(buildproto.WorkerMsg{Type: buildproto.MsgError, ID: req.ID, Error: "unknown browser message"})
		}
	}
}

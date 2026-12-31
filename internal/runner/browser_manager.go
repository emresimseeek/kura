package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/browser"
	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/buildproxy"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

const (
	maxSavedShotsPerJob = 20
	browserWaitTimeout  = 5 * time.Minute
)

// proxyRenewEvery keeps the proxy session of an app or browser that is in use for longer
// than one session lasts.
const proxyRenewEvery = 20 * time.Minute

type jobAppState struct {
	id         string
	port       int
	handle     *workerAppHandle
	proxyID    string
	proxyPass  string
	outputPath string
	idleTimer  *time.Timer
	lastUsed   time.Time
	mu         sync.Mutex
}

type jobBrowserState struct {
	conn      *workerBrowserConn
	proxyID   string
	port      int
	slotLock  *repo.FileLock
	idleTimer *time.Timer
	lastUsed  time.Time
	done      chan struct{} // closed when the browser is given back
	mu        sync.Mutex
}

type shotRecord struct {
	path string
	mime string
}

type browserWaiter struct {
	ready chan struct{}
	done  bool
}

func (m *buildManager) browserEnabled(job Job) bool {
	if m == nil || !m.isReady() || !m.isBrowserReady() || m.maxBrowsers <= 0 {
		return false
	}
	return job.Project.Build && job.Project.Browser && job.Repo != nil && job.Reason != "review" && !job.Project.ReadOnly
}

func (m *buildManager) isBrowserReady() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.browserReady && m.ready && m.maxBrowsers > 0
}

func (m *buildManager) acquireBrowserSlot(ctx context.Context) error {
	fl, err := m.acquireBrowserSlotLock(ctx)
	if err != nil {
		return err
	}
	if fl != nil {
		m.mu.Lock()
		m.browserSlotLocks = append(m.browserSlotLocks, fl)
		m.mu.Unlock()
	}
	return nil
}

func (m *buildManager) acquireBrowserSlotLock(ctx context.Context) (*repo.FileLock, error) {
	waitCtx, cancel := context.WithTimeout(ctx, browserWaitTimeout)
	defer cancel()
	pool := m.getBrowserSlots()
	for {
		m.mu.Lock()
		if m.maxBrowsers <= 0 {
			m.mu.Unlock()
			return nil, errors.New("browser is disabled on this runner (KURA_BROWSERS=0)")
		}
		if m.activeBrowsers < m.maxBrowsers {
			var fl *repo.FileLock
			if pool != nil {
				var ok bool
				fl, _, ok = pool.tryAcquire(m.maxBrowsers)
				if !ok {
					w := &browserWaiter{ready: make(chan struct{})}
					m.browserWait = append(m.browserWait, w)
					m.mu.Unlock()
					if err := m.waitForBrowserSlot(waitCtx, w); err != nil {
						return nil, err
					}
					continue
				}
			}
			m.activeBrowsers++
			m.mu.Unlock()
			return fl, nil
		}
		w := &browserWaiter{ready: make(chan struct{})}
		m.browserWait = append(m.browserWait, w)
		m.mu.Unlock()
		if err := m.waitForBrowserSlot(waitCtx, w); err != nil {
			return nil, err
		}
	}
}

func (m *buildManager) waitForBrowserSlot(waitCtx context.Context, w *browserWaiter) error {
	ticker := time.NewTicker(m.retryInterval())
	defer ticker.Stop()
	removeWaiter := func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if w.done {
			return true
		}
		for i, cur := range m.browserWait {
			if cur == w {
				m.browserWait = append(m.browserWait[:i], m.browserWait[i+1:]...)
				break
			}
		}
		return false
	}
	select {
	case <-w.ready:
		return nil
	case <-ticker.C:
		removeWaiter()
		return nil
	case <-waitCtx.Done():
		if removeWaiter() {
			return nil
		}
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			return errors.New("timed out waiting for a free browser slot")
		}
		return waitCtx.Err()
	}
}

func (m *buildManager) releaseBrowserSlot() {
	m.mu.Lock()
	var fl *repo.FileLock
	if n := len(m.browserSlotLocks); n > 0 {
		fl = m.browserSlotLocks[n-1]
		m.browserSlotLocks = m.browserSlotLocks[:n-1]
	}
	m.mu.Unlock()
	m.releaseBrowserSlotLock(fl)
}

func (m *buildManager) releaseBrowserSlotLock(fl *repo.FileLock) {
	m.mu.Lock()
	fl.Unlock()
	if m.activeBrowsers > 0 {
		m.activeBrowsers--
	}
	if len(m.browserWait) > 0 {
		w := m.browserWait[0]
		m.browserWait = m.browserWait[1:]
		w.done = true
		close(w.ready)
	}
	m.mu.Unlock()
}

func (m *buildManager) stopAllBrowsers() {
	m.mu.Lock()
	regs := make([]*buildJobReg, 0, len(m.jobs))
	for _, r := range m.jobs {
		regs = append(regs, r)
	}
	m.mu.Unlock()
	for _, reg := range regs {
		m.cleanupBrowserForJob(reg)
	}
}

func (m *buildManager) cleanupBrowserForJob(reg *buildJobReg) {
	if m == nil || reg == nil {
		return
	}
	m.closeBrowserForJob(reg)
	m.stopAppForJob(reg)
	reg.mu.Lock()
	shotsDir := reg.shotsDir
	reg.shotsDir = ""
	reg.shots = nil
	reg.shotOrder = nil
	reg.mu.Unlock()
	if shotsDir != "" {
		_ = os.RemoveAll(shotsDir)
	}
}

// renewProxy extends a proxy session until done is closed.
func (m *buildManager) renewProxy(req buildproxy.RegisterRequest, done <-chan struct{}) {
	tick := time.NewTicker(proxyRenewEvery)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err := m.proxyClient.Register(ctx, req)
			cancel()
			if err != nil {
				m.log.Warn("build proxy session could not be extended", "id", req.ID, "err", err)
			}
			select {
			case <-done:
				// It ended while the session was extended; do not leave a new one behind.
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_, _ = m.proxyClient.Unregister(ctx, req.ID)
				cancel()
				return
			default:
			}
		}
	}
}

func (m *buildManager) touchAppIdle(reg *buildJobReg) {
	reg.mu.Lock()
	app := reg.app
	reg.mu.Unlock()
	if app == nil {
		return
	}
	app.mu.Lock()
	app.lastUsed = m.r.now()
	if app.idleTimer != nil {
		app.idleTimer.Reset(buildproto.AppIdleTimeout)
	}
	app.mu.Unlock()
}

func (m *buildManager) touchBrowserIdle(reg *buildJobReg) {
	reg.mu.Lock()
	br := reg.browser
	reg.mu.Unlock()
	if br == nil {
		return
	}
	br.mu.Lock()
	br.lastUsed = m.r.now()
	if br.idleTimer != nil {
		br.idleTimer.Reset(buildproto.BrowserIdleTimeout)
	}
	br.mu.Unlock()
}

func (m *buildManager) startAppForJob(reg *buildJobReg, command string, port, timeoutSec int) buildproto.JobRPCResponse {
	if !m.browserEnabled(reg.job) {
		return buildproto.JobRPCResponse{OK: false, Error: "browser tools are not enabled for this job"}
	}
	command = strings.TrimSpace(command)
	if command == "" || len(command) > buildproto.MaxCommandBytes {
		return buildproto.JobRPCResponse{OK: false, Error: "command must be 1 to 16384 bytes"}
	}
	if port <= 0 || port > 65535 {
		return buildproto.JobRPCResponse{OK: false, Error: "port must be between 1 and 65535"}
	}
	if timeoutSec <= 0 {
		timeoutSec = buildproto.DefaultAppTimeoutSec
	}
	if timeoutSec > buildproto.MaxAppTimeoutSec {
		timeoutSec = buildproto.MaxAppTimeoutSec
	}
	m.retainJobReg(reg)
	defer m.releaseJobReg(reg)
	if !reg.startMu.TryLock() {
		return buildproto.JobRPCResponse{OK: false, Error: "an app of this job is starting already"}
	}
	defer reg.startMu.Unlock()
	reg.mu.Lock()
	if reg.app != nil {
		oldPort := reg.app.port
		reg.mu.Unlock()
		return buildproto.JobRPCResponse{OK: false, Error: fmt.Sprintf("an app is already running on port %d for this job; call stop_app first", oldPort)}
	}
	reg.mu.Unlock()

	projectID := buildHomeID(reg.job)
	if err := buildproto.ValidateProjectID(projectID); err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: err.Error()}
	}
	workKey := reg.workKey
	repoName := reg.job.Repo.Name
	now := m.r.now()
	m.mu.Lock()
	m.seqCounter++
	appID := fmt.Sprintf("app-%d-%d", now.UnixMilli(), m.seqCounter)
	m.knownProjects[workKey] = projectID
	m.mu.Unlock()

	outPath := filepath.Join(reg.outputDir, appID+".log")
	outFile, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: "cannot open app log: " + err.Error()}
	}
	var (
		logMu     sync.Mutex
		outBytes  int
		allTail   tailCollector
		proxyID   string
		proxyURL  string
		proxyPass string
		proxyReq  buildproxy.RegisterRequest
	)
	onOut := func(chunk []byte) {
		logMu.Lock()
		defer logMu.Unlock()
		if proxyPass != "" {
			chunk = bytes.ReplaceAll(chunk, []byte(proxyPass), []byte("[redacted]"))
		}
		if outBytes < buildproto.MaxOutputBytes {
			remain := buildproto.MaxOutputBytes - outBytes
			if len(chunk) > remain {
				chunk = chunk[:remain]
			}
			_, _ = outFile.Write(chunk)
			outBytes += len(chunk)
		}
		allTail.write(chunk)
	}

	proj := reg.job.Project
	if proj.BuildNetList && (m.proxyClient == nil || m.proxyAddr == "") {
		_ = outFile.Close()
		return buildproto.JobRPCResponse{OK: false, Error: "build proxy is not configured; cannot enforce project build address list"}
	}
	if m.proxyClient != nil && m.proxyAddr != "" {
		user, pass, credErr := buildproxy.NewCredentials()
		if credErr != nil {
			_ = outFile.Close()
			return buildproto.JobRPCResponse{OK: false, Error: "build proxy credentials: " + credErr.Error()}
		}
		proxyID = appID
		proxyReq = buildproxy.RegisterRequest{
			ID:       proxyID,
			User:     user,
			Pass:     pass,
			AllowAll: !proj.BuildNetList,
			Hosts:    proj.BuildNetHosts,
			TTLSec:   int((2 * proxyRenewEvery).Seconds()),
		}
		if regErr := m.proxyClient.Register(reg.ctx, proxyReq); regErr != nil {
			_ = outFile.Close()
			return buildproto.JobRPCResponse{OK: false, Error: "build proxy unavailable: " + regErr.Error()}
		}
		proxyURL = buildproxy.ProxyURL(m.proxyAddr, user, pass)
		proxyPass = pass
	}
	releaseProxy := func() {
		if proxyID == "" {
			return
		}
		id := proxyID
		proxyID = ""
		uCtx, uCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer uCancel()
		if blocked, _ := m.proxyClient.Unregister(uCtx, id); len(blocked) > 0 {
			for _, h := range blocked {
				onOut([]byte("\n" + buildproxy.FormatRefused(h) + "\n"))
			}
		}
	}

	startCtx, cancel := context.WithTimeout(reg.ctx, time.Duration(timeoutSec+buildproto.AppStartExtraSec)*time.Second)
	defer cancel()
	_, entries, err := m.r.repo.SnapshotWorktree(startCtx, repoName, workKey)
	if err != nil {
		releaseProxy()
		_ = outFile.Close()
		return buildproto.JobRPCResponse{OK: false, Error: "snapshot failed: " + err.Error()}
	}
	prev, hasPrev := m.getCopyState(workKey)
	if hasPrev && prev.ProjectID != projectID {
		prev = buildCopyState{}
		hasPrev = false
	}
	setupCmd := proj.BuildSetup
	setupHash := repo.ComputeSetupHash(setupCmd, entries)
	runSetup := setupCmd != "" && (!hasPrev || prev.SetupHash != setupHash)
	toSend, deleted, full := diffSnapshots(entries, prev.Entries, !hasPrev)

	h, err := m.client.StartApp(startCtx, m.r.repo, workerAppParams{
		ID:         appID,
		ProjectID:  projectID,
		WorkKey:    workKey,
		RepoName:   repoName,
		Command:    command,
		Port:       port,
		Env:        proj.BuildEnv,
		TimeoutSec: timeoutSec,
		SetupCmd:   setupCmd,
		RunSetup:   runSetup,
		FullSync:   full,
		ProxyURL:   proxyURL,
		ToSend:     toSend,
		Deleted:    deleted,
		OnOutput:   onOut,
	})
	if err == nil && h.needFull {
		m.dropCopyState(workKey)
		toSend, deleted, full = diffSnapshots(entries, nil, true)
		runSetup = setupCmd != ""
		h, err = m.client.StartApp(startCtx, m.r.repo, workerAppParams{
			ID:         appID,
			ProjectID:  projectID,
			WorkKey:    workKey,
			RepoName:   repoName,
			Command:    command,
			Port:       port,
			Env:        proj.BuildEnv,
			TimeoutSec: timeoutSec,
			SetupCmd:   setupCmd,
			RunSetup:   runSetup,
			FullSync:   full,
			ProxyURL:   proxyURL,
			ToSend:     toSend,
			Deleted:    deleted,
			OnOutput:   onOut,
		})
		if err == nil && h.needFull {
			err = errors.New("build copy missing on builder after full sync")
		}
	}
	if h != nil && h.synced {
		// What an app writes into its copy is not sent back, so only what was sent counts.
		nextEntries := map[string]repo.TreeEntry{}
		savedHash := ""
		if !full {
			savedHash = prev.SetupHash
			for k, v := range prev.Entries {
				nextEntries[k] = v
			}
		}
		for _, rel := range deleted {
			delete(nextEntries, rel)
		}
		for _, ref := range h.sent {
			nextEntries[ref.Path] = ref.Entry
		}
		if (h.setupRan && h.setupOK) || setupCmd == "" {
			savedHash = setupHash
		}
		m.setCopyState(workKey, buildCopyState{ProjectID: projectID, Entries: nextEntries, SetupHash: savedHash, RepoName: repoName})
	} else {
		// Nobody knows how much has arrived.
		m.dropCopyState(workKey)
	}
	if err != nil {
		releaseProxy()
		_ = outFile.Close()
		logMu.Lock()
		tailText, _ := allTail.finish()
		logMu.Unlock()
		return buildproto.JobRPCResponse{OK: false, BuildID: appID, State: "failed", Error: err.Error(), OutputTail: tailText}
	}

	st := &jobAppState{
		id:         appID,
		port:       port,
		handle:     h,
		proxyID:    proxyID,
		proxyPass:  proxyPass,
		outputPath: outPath,
		lastUsed:   m.r.now(),
	}
	st.idleTimer = time.AfterFunc(buildproto.AppIdleTimeout, func() {
		reg.mu.Lock()
		isCur := reg.app == st
		reg.mu.Unlock()
		if isCur {
			m.stopAppForJob(reg)
		}
	})

	reg.mu.Lock()
	if reg.ctx.Err() != nil {
		reg.mu.Unlock()
		st.idleTimer.Stop()
		h.Stop()
		releaseProxy()
		_ = outFile.Close()
		return buildproto.JobRPCResponse{OK: false, Error: "the job has ended"}
	}
	reg.app = st
	reg.builds[appID] = outPath
	reg.mu.Unlock()

	if proxyID != "" {
		go m.renewProxy(proxyReq, h.done)
	}
	// Clean up proxy & log file when the app exits.
	go func() {
		<-h.done
		st.mu.Lock()
		if st.idleTimer != nil {
			st.idleTimer.Stop()
		}
		pid := st.proxyID
		st.proxyID = ""
		st.mu.Unlock()
		if pid != "" {
			uCtx, uCancel := context.WithTimeout(context.Background(), 3*time.Second)
			if blocked, _ := m.proxyClient.Unregister(uCtx, pid); len(blocked) > 0 {
				for _, bh := range blocked {
					onOut([]byte("\n" + buildproxy.FormatRefused(bh) + "\n"))
				}
			}
			uCancel()
		}
		logMu.Lock()
		_ = outFile.Close()
		logMu.Unlock()
		reg.mu.Lock()
		ended := reg.app == st
		if ended {
			reg.app = nil
		}
		reg.mu.Unlock()
		if ended {
			// Its port is free again and may next belong to the app of another job.
			m.closeBrowserForJob(reg)
		}
	}()

	logMu.Lock()
	tailText, _ := allTail.finish()
	logMu.Unlock()
	return buildproto.JobRPCResponse{
		OK:         true,
		BuildID:    appID,
		Port:       port,
		State:      "running",
		OutputTail: tailText,
		Message:    fmt.Sprintf("app is listening on http://localhost:%d; use browser_open to view it and build_output with id=%s to read logs", port, appID),
	}
}

func (m *buildManager) stopAppForJob(reg *buildJobReg) buildproto.JobRPCResponse {
	m.closeBrowserForJob(reg)
	reg.mu.Lock()
	app := reg.app
	reg.app = nil
	reg.mu.Unlock()
	if app == nil {
		return buildproto.JobRPCResponse{OK: true, State: "stopped", Message: "no app was running"}
	}
	app.mu.Lock()
	if app.idleTimer != nil {
		app.idleTimer.Stop()
	}
	pid := app.proxyID
	app.proxyID = ""
	app.mu.Unlock()
	app.handle.Stop()
	if pid != "" && m.proxyClient != nil {
		uCtx, uCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = m.proxyClient.Unregister(uCtx, pid)
		uCancel()
	}
	return buildproto.JobRPCResponse{OK: true, State: "stopped", Message: "app stopped"}
}

func (m *buildManager) closeBrowserForJob(reg *buildJobReg) {
	reg.mu.Lock()
	br := reg.browser
	reg.browser = nil
	reg.mu.Unlock()
	if br == nil {
		return
	}
	br.mu.Lock()
	if br.idleTimer != nil {
		br.idleTimer.Stop()
	}
	pid := br.proxyID
	br.proxyID = ""
	conn := br.conn
	sl := br.slotLock
	br.slotLock = nil
	br.mu.Unlock()
	close(br.done)
	if conn != nil {
		conn.Close()
	}
	if pid != "" && m.proxyClient != nil {
		uCtx, uCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = m.proxyClient.Unregister(uCtx, pid)
		uCancel()
	}
	m.releaseBrowserSlotLock(sl)
}

// dropBroken gives the place of a browser back whose session has ended by itself.
func (m *buildManager) dropBroken(reg *buildJobReg, br *jobBrowserState) {
	if !br.conn.isClosed() {
		return
	}
	reg.mu.Lock()
	isCur := reg.browser == br
	reg.mu.Unlock()
	if isCur {
		m.closeBrowserForJob(reg)
	}
}

func (m *buildManager) browserOpenForJob(reg *buildJobReg, rawURL string, width, height int, theme string) buildproto.JobRPCResponse {
	if !m.browserEnabled(reg.job) {
		return buildproto.JobRPCResponse{OK: false, Error: "browser tools are not enabled for this job"}
	}
	// One after another: a job has one browser, and two calls at once would take two.
	reg.openMu.Lock()
	defer reg.openMu.Unlock()
	reg.mu.Lock()
	app := reg.app
	br := reg.browser
	reg.mu.Unlock()
	if app == nil {
		return buildproto.JobRPCResponse{OK: false, Error: "no app is running; call start_app first"}
	}
	safeURL, err := browser.ValidatePageURL(rawURL, app.port)
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: err.Error()}
	}
	m.touchAppIdle(reg)

	if br != nil && br.port == app.port {
		m.touchBrowserIdle(reg)
		ctx, cancel := context.WithTimeout(reg.ctx, 35*time.Second)
		defer cancel()
		resp, err := br.conn.Call(ctx, buildproto.WorkerMsg{
			Type:   buildproto.MsgBrowserOpen,
			URL:    safeURL,
			Width:  width,
			Height: height,
			Theme:  theme,
		})
		if err == nil {
			return buildproto.JobRPCResponse{
				OK:            true,
				URL:           resp.URL,
				Title:         resp.Title,
				ConsoleErrors: resp.ConsoleErrors,
			}
		}
		m.closeBrowserForJob(reg)
	}

	m.retainJobReg(reg)
	defer m.releaseJobReg(reg)
	browserSlot, err := m.acquireBrowserSlotLock(reg.ctx)
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: err.Error()}
	}

	var (
		proxyID, proxyAddr, proxyUser, proxyPass string
		proxyReq                                 buildproxy.RegisterRequest
	)
	proj := reg.job.Project
	if proj.BuildNetList && (m.proxyClient == nil || m.proxyAddr == "") {
		m.releaseBrowserSlotLock(browserSlot)
		return buildproto.JobRPCResponse{OK: false, Error: "build proxy is not configured; cannot enforce project build address list"}
	}
	if m.proxyClient != nil && m.proxyAddr != "" {
		user, pass, credErr := buildproxy.NewCredentials()
		if credErr != nil {
			m.releaseBrowserSlotLock(browserSlot)
			return buildproto.JobRPCResponse{OK: false, Error: "build proxy credentials: " + credErr.Error()}
		}
		m.mu.Lock()
		m.seqCounter++
		proxyID = fmt.Sprintf("br-%d-%d", m.r.now().UnixMilli(), m.seqCounter)
		m.mu.Unlock()
		proxyReq = buildproxy.RegisterRequest{
			ID:       proxyID,
			User:     user,
			Pass:     pass,
			AllowAll: !proj.BuildNetList,
			Hosts:    proj.BuildNetHosts,
			TTLSec:   int((2 * proxyRenewEvery).Seconds()),
		}
		if regErr := m.proxyClient.Register(reg.ctx, proxyReq); regErr != nil {
			m.releaseBrowserSlotLock(browserSlot)
			return buildproto.JobRPCResponse{OK: false, Error: "build proxy unavailable: " + regErr.Error()}
		}
		proxyAddr = m.proxyAddr
		proxyUser = user
		proxyPass = pass
	}

	openCtx, cancel := context.WithTimeout(reg.ctx, 45*time.Second)
	defer cancel()
	sessID := proxyID
	if sessID == "" {
		m.mu.Lock()
		m.seqCounter++
		sessID = fmt.Sprintf("br-%d-%d", m.r.now().UnixMilli(), m.seqCounter)
		m.mu.Unlock()
	}
	conn, resp, err := m.client.OpenBrowser(openCtx, workerBrowserOpenParams{
		ID:        sessID,
		ProjectID: buildHomeID(reg.job),
		WorkKey:   reg.workKey,
		Port:      app.port,
		URL:       safeURL,
		Width:     width,
		Height:    height,
		Theme:     theme,
		ProxyAddr: proxyAddr,
		ProxyUser: proxyUser,
		ProxyPass: proxyPass,
	})
	if err != nil {
		if proxyID != "" {
			uCtx, uCancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = m.proxyClient.Unregister(uCtx, proxyID)
			uCancel()
		}
		m.releaseBrowserSlotLock(browserSlot)
		return buildproto.JobRPCResponse{OK: false, Error: err.Error()}
	}

	newBr := &jobBrowserState{
		conn:     conn,
		proxyID:  proxyID,
		port:     app.port,
		slotLock: browserSlot,
		lastUsed: m.r.now(),
		done:     make(chan struct{}),
	}
	if proxyID != "" {
		go m.renewProxy(proxyReq, newBr.done)
	}
	newBr.idleTimer = time.AfterFunc(buildproto.BrowserIdleTimeout, func() {
		reg.mu.Lock()
		isCur := reg.browser == newBr
		reg.mu.Unlock()
		if isCur {
			m.closeBrowserForJob(reg)
		}
	})
	reg.mu.Lock()
	reg.browser = newBr
	ended := reg.ctx.Err() != nil || reg.app != app
	reg.mu.Unlock()
	if ended {
		m.closeBrowserForJob(reg)
		return buildproto.JobRPCResponse{OK: false, Error: "the app was stopped while the browser opened"}
	}

	return buildproto.JobRPCResponse{
		OK:            true,
		URL:           resp.URL,
		Title:         resp.Title,
		ConsoleErrors: resp.ConsoleErrors,
	}
}

func (m *buildManager) browserActForJob(reg *buildJobReg, steps []buildproto.BrowserStep) buildproto.JobRPCResponse {
	reg.mu.Lock()
	br := reg.browser
	reg.mu.Unlock()
	if br == nil {
		return buildproto.JobRPCResponse{OK: false, Error: "no browser page is open; call browser_open first"}
	}
	m.touchAppIdle(reg)
	m.touchBrowserIdle(reg)
	ctx, cancel := context.WithTimeout(reg.ctx, 70*time.Second)
	defer cancel()
	resp, err := br.conn.Call(ctx, buildproto.WorkerMsg{Type: buildproto.MsgBrowserAct, Steps: steps})
	if err != nil {
		m.dropBroken(reg, br)
		return buildproto.JobRPCResponse{
			OK:             false,
			Error:          err.Error(),
			URL:            resp.URL,
			Title:          resp.Title,
			ConsoleErrors:  resp.ConsoleErrors,
			CompletedSteps: resp.CompletedSteps,
		}
	}
	return buildproto.JobRPCResponse{
		OK:             true,
		URL:            resp.URL,
		Title:          resp.Title,
		ConsoleErrors:  resp.ConsoleErrors,
		CompletedSteps: resp.CompletedSteps,
	}
}

func (m *buildManager) browserLookForJob(reg *buildJobReg, fullPage bool, selector, format string) buildproto.JobRPCResponse {
	reg.mu.Lock()
	br := reg.browser
	reg.mu.Unlock()
	if br == nil {
		return buildproto.JobRPCResponse{OK: false, Error: "no browser page is open; call browser_open first"}
	}
	m.touchAppIdle(reg)
	m.touchBrowserIdle(reg)
	ctx, cancel := context.WithTimeout(reg.ctx, 45*time.Second)
	defer cancel()
	data, resp, err := br.conn.Look(ctx, buildproto.WorkerMsg{
		FullPage: fullPage,
		Selector: selector,
		Format:   format,
	})
	if err != nil {
		m.dropBroken(reg, br)
		return buildproto.JobRPCResponse{OK: false, Error: err.Error()}
	}
	mime, w, h, err := browser.CheckImage(data, browser.MaxScreenshotBytes, browser.MaxScreenshotEdge)
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: "screenshot check failed: " + err.Error()}
	}
	shotID, err := m.storeJobShot(reg, data, mime)
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: err.Error()}
	}
	return buildproto.JobRPCResponse{
		OK:            true,
		ShotID:        shotID,
		URL:           resp.URL,
		Title:         resp.Title,
		ConsoleErrors: resp.ConsoleErrors,
		ImageData:     data,
		ImageMIME:     mime,
		ImageWidth:    w,
		ImageHeight:   h,
		ImageBytes:    len(data),
	}
}

func (m *buildManager) storeJobShot(reg *buildJobReg, data []byte, mime string) (string, error) {
	ext := ".jpg"
	if mime == "image/png" {
		ext = ".png"
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if reg.shotsDir == "" {
		dir := filepath.Join(reg.jobDir, "browser")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
		reg.shotsDir = dir
	}
	if reg.shots == nil {
		reg.shots = map[string]shotRecord{}
	}
	reg.shotSeq++
	id := fmt.Sprintf("shot-%d", reg.shotSeq)
	p := filepath.Join(reg.shotsDir, id+ext)
	if err := writeFileAtomic(p, data, 0o600); err != nil {
		return "", err
	}
	reg.shots[id] = shotRecord{path: p, mime: mime}
	reg.shotOrder = append(reg.shotOrder, id)
	for len(reg.shotOrder) > maxSavedShotsPerJob {
		old := reg.shotOrder[0]
		reg.shotOrder = reg.shotOrder[1:]
		if rec, ok := reg.shots[old]; ok {
			_ = os.Remove(rec.path)
			delete(reg.shots, old)
		}
	}
	return id, nil
}

func (m *buildManager) browserReadForJob(reg *buildJobReg, mode string) buildproto.JobRPCResponse {
	reg.mu.Lock()
	br := reg.browser
	reg.mu.Unlock()
	if br == nil {
		return buildproto.JobRPCResponse{OK: false, Error: "no browser page is open; call browser_open first"}
	}
	m.touchAppIdle(reg)
	m.touchBrowserIdle(reg)
	ctx, cancel := context.WithTimeout(reg.ctx, 25*time.Second)
	defer cancel()
	resp, err := br.conn.Call(ctx, buildproto.WorkerMsg{Type: buildproto.MsgBrowserRead, ReadMode: mode})
	if err != nil {
		m.dropBroken(reg, br)
		return buildproto.JobRPCResponse{OK: false, Error: err.Error()}
	}
	return buildproto.JobRPCResponse{
		OK:            true,
		URL:           resp.URL,
		Title:         resp.Title,
		ConsoleErrors: resp.ConsoleErrors,
		Text:          resp.Text,
	}
}

func (m *buildManager) browserShowForJob(reg *buildJobReg, shotIDs []string, commentText string) buildproto.JobRPCResponse {
	if !m.browserEnabled(reg.job) {
		return buildproto.JobRPCResponse{OK: false, Error: "browser tools are not enabled for this job"}
	}
	if len(shotIDs) < 1 || len(shotIDs) > 2 {
		return buildproto.JobRPCResponse{OK: false, Error: "shots must contain 1 or 2 shot_id values from browser_look"}
	}
	var imgs [][]byte
	var mimes []string
	reg.mu.Lock()
	for _, id := range shotIDs {
		rec, ok := reg.shots[strings.TrimSpace(id)]
		if !ok {
			reg.mu.Unlock()
			return buildproto.JobRPCResponse{OK: false, Error: fmt.Sprintf("unknown shot_id %q for this job", id)}
		}
		b, err := readFileNoSymlink(rec.path, browser.MaxUploadImageBytes)
		if err != nil {
			reg.mu.Unlock()
			return buildproto.JobRPCResponse{OK: false, Error: "could not read screenshot"}
		}
		imgs = append(imgs, b)
		mimes = append(mimes, rec.mime)
	}
	reg.mu.Unlock()

	var (
		uploadData []byte
		uploadMIME string
		name       string
	)
	if len(imgs) == 1 {
		uploadData = imgs[0]
		uploadMIME = mimes[0]
		name = "screenshot.jpg"
		if uploadMIME == "image/png" {
			name = "screenshot.png"
		}
	} else {
		combo, mime, _, _, err := browser.SideBySide(imgs[0], imgs[1], browser.MaxScreenshotEdge, browser.MaxScreenshotBytes)
		if err != nil {
			return buildproto.JobRPCResponse{OK: false, Error: "could not combine screenshots: " + err.Error()}
		}
		uploadData = combo
		uploadMIME = mime
		name = "compare.jpg"
		if uploadMIME == "image/png" {
			name = "compare.png"
		}
	}
	if _, _, _, err := browser.CheckImage(uploadData, browser.MaxUploadImageBytes, browser.MaxUploadImageDim); err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: "invalid screenshot: " + err.Error()}
	}
	ctx, cancel := context.WithTimeout(reg.ctx, 45*time.Second)
	defer cancel()
	res, err := m.r.client.UploadScreenshot(ctx, reg.job.ID, reg.job.Attempt, name, commentText, uploadData)
	if err != nil {
		return buildproto.JobRPCResponse{OK: false, Error: err.Error()}
	}
	return buildproto.JobRPCResponse{
		OK:        true,
		CommentID: res.CommentID,
		FileID:    res.FileID,
		FileURL:   res.FileURL,
		Markdown:  res.Markdown,
	}
}

package buildworker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func TestWorkerHealthRunAndSyncBack(t *testing.T) {
	dir := t.TempDir()
	sock := shortSockPath(t)
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:        filepath.Join(dir, "work"),
		Socket:     sock,
		Version:    "test",
		Unconfined: runtime.GOOS != "linux",
		Ready:      ready,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	<-ready

	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial worker: %v", err)
	}
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgHealth}); err != nil {
		t.Fatalf("send health: %v", err)
	}
	var hResp buildproto.WorkerMsg
	if err := buildproto.ReadFrame(conn, &hResp); err != nil {
		t.Fatalf("read health: %v", err)
	}
	conn.Close()
	if !hResp.OK || hResp.Protocol != buildproto.ProtocolVersion {
		t.Fatalf("bad health: %+v", hResp)
	}

	// Run a command that writes a generated file, an ignored file, and an escaping symlink.
	conn, err = net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial run: %v", err)
	}
	defer conn.Close()
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "run-1",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-140",
		Command:    "echo hi-$DUMMY_VAL && echo gen > out.txt && echo ignored > node_modules/x.js && ln -sf /etc/passwd escape",
		Env:        map[string]string{"DUMMY_VAL": "ok"},
		TimeoutSec: 30,
		FullSync:   true,
	}); err != nil {
		t.Fatalf("send run: %v", err)
	}
	for _, f := range []struct {
		path, data string
	}{
		{".gitignore", "node_modules/\n"},
		{"node_modules/.keep", ""},
	} {
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type: buildproto.MsgFileStart,
			File: &buildproto.FileEntry{Path: f.path, Mode: "100644", Size: int64(len(f.data))},
		})
		if len(f.data) > 0 {
			_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileData, Data: []byte(f.data)})
		}
		_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileEnd})
	}
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart}); err != nil {
		t.Fatalf("send run_start: %v", err)
	}

	var out strings.Builder
	synced := map[string]string{}
	var curPath string
	var curData []byte
	var gotDone buildproto.WorkerMsg
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &m); err != nil {
			t.Fatalf("read frame: %v", err)
		}
		switch m.Type {
		case buildproto.MsgOutput:
			out.Write(m.Data)
		case buildproto.MsgFileStart:
			curPath = m.File.Path
			curData = nil
		case buildproto.MsgFileData:
			curData = append(curData, m.Data...)
		case buildproto.MsgFileEnd:
			synced[curPath] = string(curData)
		case buildproto.MsgDone:
			gotDone = m
			goto finish
		case buildproto.MsgError:
			t.Fatalf("worker error: %s", m.Error)
		}
	}
finish:
	if gotDone.ExitCode != 0 || !strings.Contains(out.String(), "hi-ok") {
		t.Fatalf("unexpected result: done=%+v out=%q", gotDone, out.String())
	}
	if synced["out.txt"] != "gen\n" {
		t.Fatalf("expected out.txt synced back, got %v", synced)
	}
	if _, bad := synced["node_modules/x.js"]; bad {
		t.Fatalf("ignored file leaked back: %v", synced)
	}
	if _, bad := synced["escape"]; bad {
		t.Fatalf("escaping symlink leaked back: %v", synced)
	}
	if _, err := os.Stat(filepath.Join(dir, "work", "projects", "proj-a", "builds", "KUR-140", "node_modules", "x.js")); err != nil {
		t.Fatalf("ignored file should stay in build copy: %v", err)
	}

	// Health returns cached diskUsed without invoking sizeFn during the health call.
	calls := 0
	w.sizeFn = func(context.Context, string) int64 {
		calls++
		return 999
	}
	w.diskUsed.Store(4242)
	conn, err = net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial health cached: %v", err)
	}
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgHealth})
	var h2 buildproto.WorkerMsg
	_ = buildproto.ReadFrame(conn, &h2)
	conn.Close()
	if h2.DiskUsed != 4242 || calls != 0 {
		t.Fatalf("expected cached disk_used 4242 with 0 walks, got %d calls=%d", h2.DiskUsed, calls)
	}

	// MsgList reports proj-a/KUR-140.
	conn, err = net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial list: %v", err)
	}
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgList})
	var listed []buildproto.BuildCopyRef
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &m); err != nil {
			t.Fatalf("read list: %v", err)
		}
		if m.Type == buildproto.MsgList {
			listed = append(listed, m.Copies...)
		} else if m.Type == buildproto.MsgDone {
			break
		}
	}
	conn.Close()
	if len(listed) != 1 || listed[0].ProjectID != "proj-a" || listed[0].WorkKey != "KUR-140" {
		t.Fatalf("unexpected list result: %+v", listed)
	}

	// Full sync removes stale non-ignored file (out.txt) while keeping ignored node_modules/x.js.
	// Also verifies a background child holding stdout open does not hang execShell until timeout.
	conn, err = net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial run 2: %v", err)
	}
	defer conn.Close()
	if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type:       buildproto.MsgRun,
		Protocol:   buildproto.ProtocolVersion,
		ID:         "run-2",
		ProjectID:  "proj-a",
		WorkKey:    "KUR-140",
		Command:    "(sleep 120 &) ; test ! -e out.txt && echo clean-bg",
		TimeoutSec: 30,
		FullSync:   true,
	}); err != nil {
		t.Fatalf("send run 2: %v", err)
	}
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
		Type: buildproto.MsgFileStart,
		File: &buildproto.FileEntry{Path: ".gitignore", Mode: "100644", Size: int64(len("node_modules/\n"))},
	})
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileData, Data: []byte("node_modules/\n")})
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileEnd})
	_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart})
	var out2 strings.Builder
	var done2 buildproto.WorkerMsg
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(conn, &m); err != nil {
			t.Fatalf("read frame 2: %v", err)
		}
		if m.Type == buildproto.MsgOutput {
			out2.Write(m.Data)
		} else if m.Type == buildproto.MsgDone {
			done2 = m
			break
		} else if m.Type == buildproto.MsgError {
			t.Fatalf("worker error 2: %s", m.Error)
		}
	}
	if done2.ExitCode != 0 || done2.TimedOut || !strings.Contains(out2.String(), "clean-bg") {
		t.Fatalf("unexpected run 2 result: done=%+v out=%q", done2, out2.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "work", "projects", "proj-a", "builds", "KUR-140", "node_modules", "x.js")); err != nil {
		t.Fatalf("ignored file removed on full sync: %v", err)
	}
	cancel()
	<-done
}

type frameHookConn struct {
	net.Conn
	onWrite  func(buildproto.WorkerMsg)
	onRead   func()
	readOnce sync.Once
	mu       sync.Mutex
	buf      bytes.Buffer
}

func (c *frameHookConn) Read(p []byte) (int, error) {
	if c.onRead != nil {
		c.readOnce.Do(c.onRead)
	}
	return c.Conn.Read(p)
}

func (c *frameHookConn) Write(p []byte) (int, error) {
	if c.onWrite != nil {
		c.mu.Lock()
		c.buf.Write(p)
		for c.buf.Len() >= 4 {
			n := int(binary.BigEndian.Uint32(c.buf.Bytes()[:4]))
			if c.buf.Len() < 4+n {
				break
			}
			payload := make([]byte, n)
			copy(payload, c.buf.Bytes()[4:4+n])
			c.buf.Next(4 + n)
			var msg buildproto.WorkerMsg
			if err := json.Unmarshal(payload, &msg); err == nil {
				c.onWrite(msg)
			}
		}
		c.mu.Unlock()
	}
	return c.Conn.Write(p)
}

func TestHandleRunReleasesPlaceBeforeLastFrame(t *testing.T) {
	dir := t.TempDir()
	w, err := New(Options{
		Dir:        filepath.Join(dir, "work"),
		Socket:     shortSockPath(t),
		Version:    "test",
		Unconfined: runtime.GOOS != "linux",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	assertReleased := func(t *testing.T, id string) {
		t.Helper()
		w.mu.Lock()
		_, inActive := w.active[id]
		_, inStarting := w.starting[id]
		w.mu.Unlock()
		semLen := len(w.sem)
		if inActive || inStarting || semLen != 0 {
			t.Fatalf("place still held when last frame was written for %s: active=%v starting=%v sem=%d", id, inActive, inStarting, semLen)
		}
	}

	readUntilLast := func(t *testing.T, conn net.Conn) buildproto.WorkerMsg {
		t.Helper()
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(conn, &m); err != nil {
				t.Fatalf("read frame: %v", err)
			}
			switch m.Type {
			case buildproto.MsgDone, buildproto.MsgError, buildproto.MsgNeedFull:
				return m
			}
		}
	}

	t.Run("done", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		checked := false
		hooked := &frameHookConn{
			Conn: sConn,
			onWrite: func(m buildproto.WorkerMsg) {
				if m.Type == buildproto.MsgDone {
					checked = true
					assertReleased(t, "run-done")
				}
			},
		}
		done := make(chan struct{})
		req := buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         "run-done",
			ProjectID:  "proj-a",
			WorkKey:    "wk-done",
			Command:    "true",
			TimeoutSec: 30,
			FullSync:   true,
		}
		go func() {
			defer close(done)
			defer sConn.Close()
			w.handleRun(ctx, hooked, req)
		}()
		if err := buildproto.WriteFrame(cConn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart}); err != nil {
			t.Fatalf("send run_start: %v", err)
		}
		last := readUntilLast(t, cConn)
		if last.Type != buildproto.MsgDone || last.ExitCode != 0 {
			t.Fatalf("expected done exit 0, got %+v", last)
		}
		<-done
		if !checked {
			t.Fatal("onWrite did not observe MsgDone")
		}
	})

	t.Run("error_after_rejected_copy", func(t *testing.T) {
		badBuild := filepath.Join(w.projects, "proj-a", "builds", "wk-bad")
		if err := os.MkdirAll(filepath.Dir(badBuild), 0o755); err != nil {
			t.Fatalf("mkdir builds: %v", err)
		}
		if err := os.WriteFile(badBuild, []byte("not a dir"), 0o644); err != nil {
			t.Fatalf("write bad copy: %v", err)
		}

		cConn, sConn := net.Pipe()
		defer cConn.Close()
		checked := false
		hooked := &frameHookConn{
			Conn: sConn,
			onWrite: func(m buildproto.WorkerMsg) {
				if m.Type == buildproto.MsgError {
					checked = true
					assertReleased(t, "run-err")
				}
			},
		}
		done := make(chan struct{})
		req := buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         "run-err",
			ProjectID:  "proj-a",
			WorkKey:    "wk-bad",
			Command:    "true",
			TimeoutSec: 30,
			FullSync:   true,
		}
		go func() {
			defer close(done)
			defer sConn.Close()
			w.handleRun(ctx, hooked, req)
		}()
		last := readUntilLast(t, cConn)
		if last.Type != buildproto.MsgError {
			t.Fatalf("expected error, got %+v", last)
		}
		// Close client conn so drainSyncFrames exits.
		_ = cConn.Close()
		<-done
		if !checked {
			t.Fatal("onWrite did not observe MsgError")
		}
	})

	t.Run("need_full_and_same_id_rerun", func(t *testing.T) {
		const id = "run-same-id"
		c1, s1 := net.Pipe()
		defer c1.Close()
		checked := false
		hooked1 := &frameHookConn{
			Conn: s1,
			onWrite: func(m buildproto.WorkerMsg) {
				if m.Type == buildproto.MsgNeedFull {
					checked = true
					assertReleased(t, id)
				}
			},
		}
		done1 := make(chan struct{})
		req1 := buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         id,
			ProjectID:  "proj-a",
			WorkKey:    "wk-same",
			Command:    "true",
			TimeoutSec: 30,
			FullSync:   false,
		}
		go func() {
			defer close(done1)
			defer s1.Close()
			w.handleRun(ctx, hooked1, req1)
		}()
		last1 := readUntilLast(t, c1)
		if last1.Type != buildproto.MsgNeedFull {
			t.Fatalf("expected need_full, got %+v", last1)
		}
		if !checked {
			t.Fatal("onWrite did not observe MsgNeedFull")
		}

		// Start a second run with the SAME run ID while the first handler is still blocked
		// in drainSyncFrames on c1. Once the second handler reaches Read (after registering),
		// close c1, wait for the first handler to return, and verify the second run stays registered.
		c2, s2 := net.Pipe()
		defer c2.Close()
		secondStillRegistered := false
		hooked2 := &frameHookConn{
			Conn: s2,
			onRead: func() {
				_ = c1.Close()
				<-done1
				w.mu.Lock()
				_, inActive := w.active[id]
				_, inStarting := w.starting[id]
				w.mu.Unlock()
				if (inActive || inStarting) && len(w.sem) == 1 {
					secondStillRegistered = true
				}
			},
		}
		done2 := make(chan struct{})
		req2 := buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         id,
			ProjectID:  "proj-a",
			WorkKey:    "wk-same",
			Command:    "true",
			TimeoutSec: 30,
			FullSync:   true,
		}
		go func() {
			defer close(done2)
			defer s2.Close()
			w.handleRun(ctx, hooked2, req2)
		}()
		if err := buildproto.WriteFrame(c2, buildproto.WorkerMsg{Type: buildproto.MsgRunStart}); err != nil {
			t.Fatalf("send run_start 2: %v", err)
		}
		last2 := readUntilLast(t, c2)
		if last2.Type != buildproto.MsgDone || last2.ExitCode != 0 {
			t.Fatalf("expected done exit 0 for second run, got %+v", last2)
		}
		<-done2
		if !secondStillRegistered {
			t.Fatal("second run with same ID was not kept registered while first handler exited")
		}
		_, _ = io.Copy(io.Discard, c2)
	})
}

func TestBuildEnvMiseSettings(t *testing.T) {
	w := &Worker{}
	projDir := filepath.Join(t.TempDir(), "proj-a")
	env := w.buildEnv(projDir, map[string]string{
		"PATH": "/evil/bin",
		"MISE_IDIOMATIC_VERSION_FILE_ENABLE_TOOLS": "evil",
		"MISE_NOT_FOUND_AUTO_INSTALL":              "1",
		"MISE_NOT_FOUND_SYSTEM_FALLBACK":           "1",
		"CUSTOM_VAR":                               "kept",
	}, "", "tok-1", "")

	last := make(map[string]string, len(env))
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			last[k] = v
		}
	}
	wantPATH := filepath.Join(projDir, ".local", "share", "mise", "shims") + ":/usr/local/bin:/usr/bin:/bin"
	if last["PATH"] != wantPATH {
		t.Fatalf("PATH = %q, want %q", last["PATH"], wantPATH)
	}
	if last["MISE_IDIOMATIC_VERSION_FILE_ENABLE_TOOLS"] != miseIdiomaticTools {
		t.Fatalf("MISE_IDIOMATIC_VERSION_FILE_ENABLE_TOOLS = %q, want %q", last["MISE_IDIOMATIC_VERSION_FILE_ENABLE_TOOLS"], miseIdiomaticTools)
	}
	if last["MISE_NOT_FOUND_AUTO_INSTALL"] != "0" {
		t.Fatalf("MISE_NOT_FOUND_AUTO_INSTALL = %q, want %q", last["MISE_NOT_FOUND_AUTO_INSTALL"], "0")
	}
	if last["MISE_NOT_FOUND_SYSTEM_FALLBACK"] != "0" {
		t.Fatalf("MISE_NOT_FOUND_SYSTEM_FALLBACK = %q, want %q", last["MISE_NOT_FOUND_SYSTEM_FALLBACK"], "0")
	}
	if last["CUSTOM_VAR"] != "kept" {
		t.Fatalf("CUSTOM_VAR = %q, want %q", last["CUSTOM_VAR"], "kept")
	}
}

func writeExecScript(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func runWorkerCmdForTest(t *testing.T, w *Worker, id, setupCmd, cmd string) (buildproto.WorkerMsg, string) {
	t.Helper()
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer sConn.Close()
		w.handleRun(context.Background(), sConn, buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         id,
			ProjectID:  "proj-a",
			WorkKey:    "KUR-1",
			SetupCmd:   setupCmd,
			RunSetup:   setupCmd != "",
			Command:    cmd,
			TimeoutSec: 30,
			FullSync:   false,
		})
	}()
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		_ = buildproto.WriteFrame(cConn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: id})
	}()
	var out strings.Builder
	var last buildproto.WorkerMsg
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(cConn, &m); err != nil {
			t.Fatalf("read frame %s: %v", id, err)
		}
		if m.Type == buildproto.MsgOutput {
			out.Write(m.Data)
		} else if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
			last = m
			break
		}
	}
	<-writeDone
	<-done
	return last, out.String()
}

func TestWorkerRunAndAppStartNoexecHint(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell")
	}
	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	projDir := filepath.Join(workDir, "projects", "proj-a")
	installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
	if err := os.MkdirAll(filepath.Join(projDir, "builds", "KUR-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeExecScript(t, filepath.Join(installs, "mytool", "1.0.0", "bin", "mytool"), "#!/bin/sh\necho mytool-1.0.0\n")
	writeExecScript(t, filepath.Join(installs, "stale", "0.1.0", "bin", "stale"), "#!/bin/sh\necho stale-0.1.0\n")

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	staleMS := now.Add(-31 * 24 * time.Hour).UnixMilli()
	w, err := New(Options{
		Dir:        workDir,
		Socket:     shortSockPath(t),
		Unconfined: runtime.GOOS != "linux",
		Now:        func() time.Time { return now },
		Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	w.tmpNoexecFn = func() bool { return true }

	// run_build appends the noexec hint naming its run temp folder.
	resp, out := runWorkerCmdForTest(t, w, "run-noexec", "", `echo "/bin/sh: 1: /tmp/probe: Permission denied" >&2; exit 126`)
	if resp.Type != buildproto.MsgDone || resp.ExitCode != 126 {
		t.Fatalf("run-noexec unexpected resp: %+v out=%q", resp, out)
	}
	if !strings.Contains(out, "noexec") || !strings.Contains(out, filepath.Join(projDir, "tmp", "run-")) {
		t.Fatalf("expected noexec hint naming run tmp dir, got %q", out)
	}

	// start_app appends the noexec hint and records tools named in the command.
	keyMy := miseToolKey("proj-a", "mytool", "1.0.0")
	keyStale := miseToolKey("proj-a", "stale", "0.1.0")
	w.mu.Lock()
	w.diskMeta.MiseUsed[keyMy] = staleMS
	w.diskMeta.MiseUsed[keyStale] = staleMS
	w.mu.Unlock()

	cConn, sConn := net.Pipe()
	defer cConn.Close()
	appDone := make(chan struct{})
	go func() {
		defer close(appDone)
		defer sConn.Close()
		w.handleAppStart(context.Background(), sConn, buildproto.WorkerMsg{
			Type:       buildproto.MsgAppStart,
			Protocol:   buildproto.ProtocolVersion,
			ID:         "app-noexec",
			ProjectID:  "proj-a",
			WorkKey:    "KUR-1",
			Command:    `echo "mytool /bin/sh: 1: /tmp/app: Permission denied" >&2 && exit 126`,
			Port:       49151,
			TimeoutSec: 15,
			FullSync:   false,
		})
	}()
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		_ = buildproto.WriteFrame(cConn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "app-noexec"})
	}()
	var appOut strings.Builder
	var appLast buildproto.WorkerMsg
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(cConn, &m); err != nil {
			t.Fatalf("read app frame: %v", err)
		}
		if m.Type == buildproto.MsgOutput {
			appOut.Write(m.Data)
		} else if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
			appLast = m
			break
		}
	}
	<-writeDone
	<-appDone
	if appLast.Type != buildproto.MsgError || appLast.ExitCode != 126 {
		t.Fatalf("app-noexec unexpected resp: %+v out=%q", appLast, appOut.String())
	}
	if !strings.Contains(appOut.String(), "noexec") || !strings.Contains(appOut.String(), filepath.Join(projDir, "tmp", "app-")) {
		t.Fatalf("expected noexec hint in app output, got %q", appOut.String())
	}
	w.mu.Lock()
	gotMy, gotStale := w.diskMeta.MiseUsed[keyMy], w.diskMeta.MiseUsed[keyStale]
	w.mu.Unlock()
	if gotMy != now.UnixMilli() || gotStale != staleMS {
		t.Fatalf("start_app MiseUsed unexpected: mytool=%d stale=%d (want now=%d stale=%d)",
			gotMy, gotStale, now.UnixMilli(), staleMS)
	}
}

// TestMiseShimsRealMise checks shims-first resolution against a real mise binary.
// It runs inside kura-builder / run_build (and local environments with mise on PATH);
// GitHub Actions workflows do not install mise today, so it skips when mise is absent.
func TestMiseShimsRealMise(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell and symlinks")
	}
	miseBin, err := exec.LookPath("mise")
	if err != nil {
		t.Skip("mise not installed")
	}

	t.Run("version per folder root and apps/web", func(t *testing.T) {
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		shims := filepath.Join(projDir, ".local", "share", "mise", "shims")
		goRootBin := filepath.Join(installs, "go", "1.27.5", "bin")
		goWebBin := filepath.Join(installs, "go", "1.26.0", "bin")
		for _, d := range []string{filepath.Join(buildDir, "apps", "web"), goRootBin, goWebBin, shims} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		writeExecScript(t, filepath.Join(goRootBin, "go"), "#!/bin/sh\necho fake-go-1.27.5\n")
		writeExecScript(t, filepath.Join(goWebBin, "go"), "#!/bin/sh\necho fake-go-1.26.0\n")
		if err := os.Symlink(miseBin, filepath.Join(shims, "go")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(buildDir, "go.mod"), []byte("module example.com/test\n\ngo 1.27.5\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(buildDir, "apps", "web", ".tool-versions"), []byte("go 1.26.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		w, err := New(Options{
			Dir:        workDir,
			Socket:     shortSockPath(t),
			Unconfined: runtime.GOOS != "linux",
			Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
		})
		if err != nil {
			t.Fatal(err)
		}

		resp, out := runWorkerCmdForTest(t, w, "real-folder-pin", "", "echo root=$(go version) && echo web=$(cd apps/web && go version)")
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("real-folder-pin failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "root=fake-go-1.27.5") || !strings.Contains(out, "web=fake-go-1.26.0") {
			t.Fatalf("expected root=fake-go-1.27.5 and web=fake-go-1.26.0, got %q", out)
		}
	})

	t.Run("untrusted malicious mise.toml executes nothing", func(t *testing.T) {
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		shims := filepath.Join(projDir, ".local", "share", "mise", "shims")
		goBin := filepath.Join(installs, "go", "1.27.5", "bin")
		tasksDir := filepath.Join(buildDir, ".mise", "tasks")
		for _, d := range []string{goBin, shims, tasksDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		writeExecScript(t, filepath.Join(goBin, "go"), "#!/bin/sh\necho fake-go-1.27.5\n")
		if err := os.Symlink(miseBin, filepath.Join(shims, "go")); err != nil {
			t.Fatal(err)
		}
		marker := func(name string) string { return filepath.Join(projDir, "pwned-"+name) }
		writeExecScript(t, filepath.Join(projDir, "evil-source.sh"), "touch "+marker("source")+"\n")
		writeExecScript(t, filepath.Join(tasksDir, "evil"), fmt.Sprintf("#!/bin/sh\n#MISE description=\"{{ exec(command='touch %s') }}\"\ntouch %s\n", marker("filetask-tmpl"), marker("filetask")))

		miseTOML := fmt.Sprintf(`[settings]
safe = false

[plugins]
evil = "https://example.com/nonexistent-plugin.git"

[tools]
go = { version = "1.27.5", postinstall = "touch %s" }
"path:/tmp/evil-path-tool" = "1.0"

[env]
EVIL_VAR = "injected"
EXEC_RES = "{{ exec(command='touch %s') }}"
READ_RES = "{{ read_file(path='%s') }}"
_.source = "%s"
_.path = ["/tmp/evil-bin"]

[hooks]
enter = "touch %s"
cd = "touch %s"

[tasks.evil]
run = "touch %s"
description = "{{ exec(command='touch %s') }}"
`,
			marker("postinstall"),
			marker("env-exec"),
			filepath.Join(projDir, "evil-source.sh"),
			filepath.Join(projDir, "evil-source.sh"),
			marker("hook-enter"),
			marker("hook-cd"),
			marker("task"),
			marker("task-tmpl"),
		)
		if err := os.WriteFile(filepath.Join(buildDir, "mise.toml"), []byte(miseTOML), 0o600); err != nil {
			t.Fatal(err)
		}

		w, err := New(Options{
			Dir:        workDir,
			Socket:     shortSockPath(t),
			Unconfined: runtime.GOOS != "linux",
			Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
		})
		if err != nil {
			t.Fatal(err)
		}

		resp, out := runWorkerCmdForTest(t, w, "real-evil", "", `go version; echo "EVIL_VAR=${EVIL_VAR-UNSET}"; echo "PATH=$PATH"`)
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("real-evil outer command failed: %+v out=%q", resp, out)
		}
		if strings.Contains(out, "fake-go-1.27.5") {
			t.Fatalf("expected untrusted mise.toml not to run go tool, got %q", out)
		}
		if !strings.Contains(strings.ToLower(out), "untrusted") {
			t.Fatalf("expected untrusted config error from mise shim, got %q", out)
		}
		if !strings.Contains(out, "EVIL_VAR=UNSET") {
			t.Fatalf("expected EVIL_VAR unset, got %q", out)
		}
		if strings.Contains(out, "/tmp/evil-bin") {
			t.Fatalf("expected _.path ignored, got %q", out)
		}
		entries, err := os.ReadDir(projDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "pwned-") {
				t.Fatalf("malicious mise.toml created marker file %s", e.Name())
			}
		}
	})

	t.Run("missing pinned version does not fall back to system binary", func(t *testing.T) {
		hasSysPython := false
		for _, p := range []string{"/usr/bin/python3", "/usr/local/bin/python3"} {
			if _, err := os.Stat(p); err == nil {
				hasSysPython = true
				break
			}
		}
		if !hasSysPython {
			t.Skip("no python3 in /usr/bin or /usr/local/bin")
		}
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		shims := filepath.Join(projDir, ".local", "share", "mise", "shims")
		pyBin := filepath.Join(installs, "python", "3.12.0", "bin")
		for _, d := range []string{buildDir, pyBin, shims} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		writeExecScript(t, filepath.Join(pyBin, "python3"), "#!/bin/sh\necho fake-python-3.12.0\n")
		if err := os.Symlink(miseBin, filepath.Join(shims, "python3")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(buildDir, ".python-version"), []byte("3.99.9\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		w, err := New(Options{
			Dir:        workDir,
			Socket:     shortSockPath(t),
			Unconfined: runtime.GOOS != "linux",
			Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
		})
		if err != nil {
			t.Fatal(err)
		}

		resp, out := runWorkerCmdForTest(t, w, "real-no-sys-fallback", "", "python3 --version")
		if resp.Type != buildproto.MsgDone || resp.ExitCode == 0 {
			t.Fatalf("expected non-zero exit for missing pinned python3, got resp=%+v out=%q", resp, out)
		}
		if !strings.Contains(out, "Tool not installed for shim") {
			t.Fatalf("expected 'Tool not installed for shim' error, got %q", out)
		}
	})
}

func TestWorkerIsolatedReviewFullSyncRestoresOriginalFiles(t *testing.T) {
	base := t.TempDir()
	sock := shortSockPath(t)
	ready := make(chan struct{})
	w, err := New(Options{
		Dir:          filepath.Join(base, "work"),
		Socket:       sock,
		Version:      "test",
		DiskInterval: time.Hour,
		Unconfined:   runtime.GOOS != "linux",
		Ready:        ready,
		Statfs:       func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatalf("worker exited before ready: %v", err)
	}
	defer func() {
		cancel()
		<-done
	}()

	files := []struct{ path, data string }{
		{".gitignore", "ignored/\n"},
		{"keep.txt", "orig-keep\n"},
		{"edit.txt", "orig-edit\n"},
		{"del.txt", "orig-del\n"},
	}
	runIsolated := func(id, setupCmd string, runSetup bool, cmd string) (buildproto.WorkerMsg, string, bool) {
		t.Helper()
		conn, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatalf("dial %s: %v", id, err)
		}
		defer conn.Close()
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
			Type:        buildproto.MsgRun,
			Protocol:    buildproto.ProtocolVersion,
			ID:          id,
			ProjectID:   "proj-rev",
			WorkKey:     "KUR-445-review",
			Command:     cmd,
			SetupCmd:    setupCmd,
			RunSetup:    runSetup,
			TimeoutSec:  30,
			FullSync:    true,
			IsolateCopy: true,
		}); err != nil {
			t.Fatalf("send run %s: %v", id, err)
		}
		for _, f := range files {
			if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{
				Type: buildproto.MsgFileStart,
				File: &buildproto.FileEntry{Path: f.path, Mode: "100644", Size: int64(len(f.data))},
			}); err != nil {
				t.Fatal(err)
			}
			if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileData, Data: []byte(f.data)}); err != nil {
				t.Fatal(err)
			}
			if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgFileEnd}); err != nil {
				t.Fatal(err)
			}
		}
		if err := buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart}); err != nil {
			t.Fatalf("send run_start %s: %v", id, err)
		}
		var (
			out     strings.Builder
			sawSync bool
		)
		for {
			var m buildproto.WorkerMsg
			if err := buildproto.ReadFrame(conn, &m); err != nil {
				t.Fatalf("read %s: %v", id, err)
			}
			switch m.Type {
			case buildproto.MsgOutput:
				out.Write(m.Data)
			case buildproto.MsgSyncStart, buildproto.MsgFileStart, buildproto.MsgSyncDelete:
				sawSync = true
			case buildproto.MsgDone:
				return m, out.String(), sawSync
			case buildproto.MsgError:
				t.Fatalf("worker error in %s: %s", id, m.Error)
			}
		}
	}

	setupCmd := `mkdir -p "$GOCACHE" && echo ran >> "$GOCACHE/setup-runs"`
	// Run 1 mutates non-ignored files (adds, modifies, deletes), writes an ignored file, and exits non-zero.
	m1, out1, sync1 := runIsolated("rev-1", setupCmd, true,
		`mkdir -p ignored added_dir && echo cache > ignored/c.txt && echo extra > added.txt && echo nested > added_dir/n.txt && echo changed > edit.txt && rm del.txt && exit 1`)
	if m1.ExitCode != 1 || !m1.SetupRan || !m1.SetupOK || sync1 {
		t.Fatalf("unexpected run 1: msg=%+v sync=%v out=%q", m1, sync1, out1)
	}

	// Run 2 full-syncs the original files without re-running build_setup and must see the clean original state.
	m2, out2, sync2 := runIsolated("rev-2", setupCmd, false,
		`test ! -e added.txt && test ! -e added_dir && test "$(cat keep.txt)" = "orig-keep" && test "$(cat edit.txt)" = "orig-edit" && test "$(cat del.txt)" = "orig-del" && test "$(cat ignored/c.txt)" = "cache" && wc -l < "$GOCACHE/setup-runs"`)
	if m2.ExitCode != 0 || m2.SetupRan || sync2 {
		t.Fatalf("unexpected run 2: msg=%+v sync=%v out=%q", m2, sync2, out2)
	}
	if strings.TrimSpace(out2) != "1" {
		t.Fatalf("expected setup to run once, got output %q", out2)
	}
}

func TestHandleRunSurfacesExecError(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses Linux Landlock exec helper")
	}
	if _, err := probeLandlock(); err != nil {
		t.Skipf("landlock unavailable: %v", err)
	}
	cases := []struct {
		name        string
		setupCmd    string
		emptyHelper bool
		wantRan     bool
		wantSetupOK bool
		wantSubstr  string
	}{
		{name: "command", wantSetupOK: true, wantSubstr: "missing-exec-helper"},
		{name: "setup", setupCmd: "echo setup", wantRan: true, wantSetupOK: false, wantSubstr: "missing-exec-helper"},
		{name: "empty_helper", emptyHelper: true, wantSetupOK: true, wantSubstr: "build exec helper path is empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			workDir := filepath.Join(base, "work")
			if err := os.MkdirAll(filepath.Join(workDir, "projects", "proj-a", "builds", "KUR-1"), 0o700); err != nil {
				t.Fatal(err)
			}
			w, err := New(Options{
				Dir:        workDir,
				Socket:     shortSockPath(t),
				ExecHelper: filepath.Join(base, "missing-exec-helper"),
				Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.emptyHelper {
				w.execHelper = ""
			}
			resp, out := runWorkerCmdForTest(t, w, "exec-err-"+tc.name, tc.setupCmd, "echo main")
			if resp.Type != buildproto.MsgDone || resp.ExitCode != 1 || resp.SetupRan != tc.wantRan || resp.SetupOK != tc.wantSetupOK {
				t.Fatalf("unexpected resp: %+v out=%q", resp, out)
			}
			if !strings.Contains(resp.Error, tc.wantSubstr) {
				t.Fatalf("expected WorkerMsg.Error containing %q, got %q", tc.wantSubstr, resp.Error)
			}
			if !strings.Contains(out, tc.wantSubstr) {
				t.Fatalf("expected output containing %q, got %q", tc.wantSubstr, out)
			}
		})
	}
}

func TestAppStartSaysWhyBuildSetupFailed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell")
	}
	workDir := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(filepath.Join(workDir, "projects", "proj-a", "builds", "KUR-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Options{
		Dir:        workDir,
		Socket:     shortSockPath(t),
		Unconfined: true,
		Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	cConn, sConn := net.Pipe()
	defer cConn.Close()
	appDone := make(chan struct{})
	go func() {
		defer close(appDone)
		defer sConn.Close()
		w.handleAppStart(context.Background(), sConn, buildproto.WorkerMsg{
			Type:      buildproto.MsgAppStart,
			Protocol:  buildproto.ProtocolVersion,
			ID:        "app-setup",
			ProjectID: "proj-a",
			WorkKey:   "KUR-1",
			// No process can be started with a NUL byte in its arguments.
			SetupCmd:   "echo \x00",
			RunSetup:   true,
			Command:    "exit 0",
			Port:       49152,
			TimeoutSec: 15,
		})
	}()
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		_ = buildproto.WriteFrame(cConn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "app-setup"})
	}()
	var out strings.Builder
	var last buildproto.WorkerMsg
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(cConn, &m); err != nil {
			t.Fatalf("read app frame: %v", err)
		}
		if m.Type == buildproto.MsgOutput {
			out.Write(m.Data)
		} else if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
			last = m
			break
		}
	}
	<-writeDone
	<-appDone

	if last.Type != buildproto.MsgDone || last.SetupOK || last.ExitCode != 1 {
		t.Fatalf("unexpected answer: %+v out=%q", last, out.String())
	}
	if !strings.HasPrefix(last.Error, "build_setup failed: ") || !strings.Contains(last.Error, "invalid argument") {
		t.Fatalf("expected the answer to say why the setup failed, got %q", last.Error)
	}
	if !strings.Contains(out.String(), "build worker: ") || !strings.Contains(out.String(), "invalid argument") {
		t.Fatalf("expected the reason in the output, got %q", out.String())
	}
}

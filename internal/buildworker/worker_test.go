package buildworker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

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

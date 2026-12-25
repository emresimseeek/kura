package buildworker

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

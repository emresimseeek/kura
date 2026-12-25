package buildworker

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func TestWorkerHealthRunAndSyncBack(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "sock", "build.sock")
	w, err := New(Options{Dir: filepath.Join(dir, "work"), Socket: sock, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	// Wait until socket exists by polling dial cleanly.
	var conn net.Conn
	for range 200 {
		conn, err = net.Dial("unix", sock)
		if err == nil {
			break
		}
	}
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
	if _, err := os.Stat(filepath.Join(dir, "work", "builds", "KUR-140", "node_modules", "x.js")); err != nil {
		t.Fatalf("ignored file should stay in build copy: %v", err)
	}
	cancel()
	<-done
}

package buildmcp

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func TestBuildMCPTools(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "job.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var req buildproto.JobRPCRequest
			if err := buildproto.ReadFrame(c, &req); err != nil {
				c.Close()
				continue
			}
			if req.Token != "secret-job-tok" {
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{OK: false, Error: "unauthorized"})
				c.Close()
				continue
			}
			switch req.Method {
			case "run_build":
				code := 0
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK: true, BuildID: "b-1", State: "done", ExitCode: &code, OutputTail: "PASS", TotalLines: 1,
				})
			case "build_output":
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK: true, BuildID: req.BuildID, From: 1, TotalLines: 1, Lines: []string{"PASS"},
				})
			case "build_queue":
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK: true, BuildPlaces: 2, Queue: []buildproto.QueueEntry{{ID: "b-1", IssueKey: "KUR-1", State: "running", Position: 0}},
				})
			}
			c.Close()
		}
	}()

	srv := NewServer("test", Client{Socket: sock, Token: "secret-job-tok"})
	st, ct := sdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx, st) }()

	cli := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	sess, err := cli.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer sess.Close()

	tools, err := sess.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 3 {
		t.Fatalf("expected 3 tools, got %v err=%v", tools, err)
	}
	res, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "run_build", Arguments: map[string]any{"command": "go test ./..."}})
	if err != nil || res.IsError {
		t.Fatalf("run_build failed: res=%+v err=%v", res, err)
	}
	res2, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "build_output", Arguments: map[string]any{"id": "b-1"}})
	if err != nil || res2.IsError {
		t.Fatalf("build_output failed: res=%+v err=%v", res2, err)
	}
	res3, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "build_queue"})
	if err != nil || res3.IsError {
		t.Fatalf("build_queue failed: res=%+v err=%v", res3, err)
	}
}

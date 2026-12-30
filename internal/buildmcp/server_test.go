package buildmcp

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func TestBuildMCPTools(t *testing.T) {
	sockDir, err := os.MkdirTemp("/tmp", "km-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "job.sock")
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
				if req.WaitSeconds != 20 {
					_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{OK: false, Error: "expected wait_seconds 20"})
					c.Close()
					continue
				}
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK: true, BuildID: "b-1", State: "running", StillRunning: true,
					Message: "still running; call build_wait",
				})
			case "build_wait":
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK: true, BuildID: req.BuildID, State: "running", StillRunning: true,
					WaitReason: buildproto.WaitCleaningDisk, Message: "build waits until the builder has cleaned its disk after 20s",
				})
			case "build_output":
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK: true, BuildID: req.BuildID, State: "running", StillRunning: true, WaitReason: buildproto.WaitCleaningDisk,
					From: 1, TotalLines: 10, NextFrom: 2, Truncated: true,
					Lines: []string{"PASS"}, Message: "waits until the builder has cleaned its disk; output capped; call build_output with from=2",
				})
			case "build_queue":
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK: true, BuildPlaces: 2, Queue: []buildproto.QueueEntry{{
						ID: "b-1", IssueKey: "KUR-1", State: "running", Position: 0,
						WaitReason: buildproto.WaitCleaningDisk, Message: "waits until the builder has cleaned its disk",
					}},
				})
			}
			c.Close()
		}
	}()

	srv := NewServer("test", Client{Socket: sock, Token: "secret-job-tok", WaitSeconds: 20})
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
	if err != nil || len(tools.Tools) != 4 {
		t.Fatalf("expected 4 tools, got %v err=%v", tools, err)
	}
	res, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "run_build", Arguments: map[string]any{"command": "go test ./..."}})
	if err != nil || res.IsError {
		t.Fatalf("run_build failed: res=%+v err=%v", res, err)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if strings.Contains(string(raw), "output_file") || !strings.Contains(string(raw), `"still_running":true`) {
		t.Fatalf("unexpected run_build result: %s", raw)
	}
	resWait, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "build_wait", Arguments: map[string]any{"id": "b-1"}})
	if err != nil || resWait.IsError {
		t.Fatalf("build_wait failed: res=%+v err=%v", resWait, err)
	}
	rawWait, _ := json.Marshal(resWait.StructuredContent)
	if !strings.Contains(string(rawWait), `"wait_reason":"cleaning_disk"`) {
		t.Fatalf("unexpected build_wait result: %s", rawWait)
	}
	res2, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "build_output", Arguments: map[string]any{"id": "b-1"}})
	if err != nil || res2.IsError {
		t.Fatalf("build_output failed: res=%+v err=%v", res2, err)
	}
	raw2, _ := json.Marshal(res2.StructuredContent)
	if !strings.Contains(string(raw2), `"next_from":2`) || !strings.Contains(string(raw2), `"truncated":true`) || !strings.Contains(string(raw2), `"wait_reason":"cleaning_disk"`) {
		t.Fatalf("unexpected build_output result: %s", raw2)
	}
	res3, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "build_queue"})
	if err != nil || res3.IsError {
		t.Fatalf("build_queue failed: res=%+v err=%v", res3, err)
	}
	raw3, _ := json.Marshal(res3.StructuredContent)
	if !strings.Contains(string(raw3), `"wait_reason":"cleaning_disk"`) || !strings.Contains(string(raw3), "cleaned its disk") {
		t.Fatalf("unexpected build_queue result: %s", raw3)
	}
}

func TestBuildMCPArtifactTool(t *testing.T) {
	sockDir, err := os.MkdirTemp("/tmp", "kma-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "job.sock")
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
			if req.Method == "ci_artifact" && req.ArtifactName == "" {
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK:   true,
					Repo: "acme/app",
					Tag:  req.Tag,
					Artifacts: []buildproto.ArtifactEntry{{
						ID: 12, Name: "upgrade-data", SizeInBytes: 2048,
						Run: buildproto.ArtifactRun{ID: 77, Event: "workflow_dispatch", Status: "completed"},
					}},
				})
			} else if req.Method == "ci_artifact" {
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK:         true,
					Repo:       "acme/app",
					Tag:        req.Tag,
					Digest:     "sha256:" + strings.Repeat("a", 64),
					FilesTotal: 1,
					TotalBytes: 123,
					Files:      []buildproto.UnpackedArtifactFile{{Path: "a.gz", Size: 123, SHA256: "sha256:" + strings.Repeat("b", 64)}},
				})
			} else {
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{OK: false, Error: "unexpected method"})
			}
			c.Close()
		}
	}()

	srv := NewServer("test", Client{Socket: sock, Token: "tok", Artifacts: true, NoBuilds: true})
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
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "ci_artifact" {
		t.Fatalf("expected only ci_artifact, got %+v err=%v", tools, err)
	}
	listRes, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "ci_artifact", Arguments: map[string]any{"tag": "v2.5.7"}})
	if err != nil || listRes.IsError {
		t.Fatalf("ci_artifact list failed: %+v err=%v", listRes, err)
	}
	rawList, _ := json.Marshal(listRes.StructuredContent)
	if !strings.Contains(string(rawList), `"upgrade-data"`) || !strings.Contains(string(rawList), `"workflow_dispatch"`) {
		t.Fatalf("unexpected list result: %s", rawList)
	}
	dlRes, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: "ci_artifact", Arguments: map[string]any{"tag": "v2.5.7", "name": "upgrade-data"}})
	if err != nil || dlRes.IsError {
		t.Fatalf("ci_artifact download failed: %+v err=%v", dlRes, err)
	}
	rawDL, _ := json.Marshal(dlRes.StructuredContent)
	if !strings.Contains(string(rawDL), `"a.gz"`) || !strings.Contains(string(rawDL), `"files_total":1`) {
		t.Fatalf("unexpected download result: %s", rawDL)
	}
}

func TestBuildMCPCIRunsReadOnlyAndCombined(t *testing.T) {
	sockDir, err := os.MkdirTemp("/tmp", "km-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "ci.sock")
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
			if req.Method == "ci_artifact" && req.Jobs && req.PullRequest == 190 && (req.JobID == 0 || req.JobID == 77) {
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK:          true,
					Repo:        "acme/app",
					PullRequest: &buildproto.CIRunPullRequest{Number: 190, State: "draft", Draft: true, HeadSHA: strings.Repeat("a", 40)},
					RunsTotal:   1,
					Notice:      "untrusted",
					Runs:        []buildproto.CIRun{{ID: 99, Name: "CI", Event: "pull_request", HeadSHA: strings.Repeat("a", 40), Status: "completed", Conclusion: "failure"}},
				})
			} else if req.Method == "ci_artifact" && !req.Jobs && req.Tag == "v2.6.0" {
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{
					OK:   true,
					Repo: "acme/app",
					Tag:  req.Tag,
				})
			} else {
				_ = buildproto.WriteFrame(c, buildproto.JobRPCResponse{OK: false, Error: "unexpected request"})
			}
			c.Close()
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Read-only CI mode (review / divides jobs).
	roSrv := NewServer("test", Client{Socket: sock, Token: "tok", CI: true, NoBuilds: true})
	roST, roCT := sdk.NewInMemoryTransports()
	go func() { _ = roSrv.Run(ctx, roST) }()
	roCli := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	roSess, err := roCli.Connect(ctx, roCT, nil)
	if err != nil {
		t.Fatalf("connect ro: %v", err)
	}
	defer roSess.Close()
	roTools, err := roSess.ListTools(ctx, nil)
	if err != nil || len(roTools.Tools) != 1 || roTools.Tools[0].Name != "ci_artifact" || !roTools.Tools[0].Annotations.ReadOnlyHint {
		t.Fatalf("expected single read-only ci_artifact tool, got %+v err=%v", roTools, err)
	}
	ciRes, err := roSess.CallTool(ctx, &sdk.CallToolParams{Name: "ci_artifact", Arguments: map[string]any{"pull_request": 190, "job_id": 77}})
	if err != nil || ciRes.IsError {
		t.Fatalf("read-only ci_artifact failed: %+v err=%v", ciRes, err)
	}
	rawCI, _ := json.Marshal(ciRes.StructuredContent)
	if !strings.Contains(string(rawCI), `"draft":true`) || !strings.Contains(string(rawCI), `"runs_total":1`) {
		t.Fatalf("unexpected CI result: %s", rawCI)
	}

	// Combined writable mode routes pull_request to CI runs and tag to artifacts.
	rwSrv := NewServer("test", Client{Socket: sock, Token: "tok", Artifacts: true, CI: true, NoBuilds: true})
	rwST, rwCT := sdk.NewInMemoryTransports()
	go func() { _ = rwSrv.Run(ctx, rwST) }()
	rwCli := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	rwSess, err := rwCli.Connect(ctx, rwCT, nil)
	if err != nil {
		t.Fatalf("connect rw: %v", err)
	}
	defer rwSess.Close()
	rwCI, err := rwSess.CallTool(ctx, &sdk.CallToolParams{Name: "ci_artifact", Arguments: map[string]any{"pull_request": 190}})
	if err != nil || rwCI.IsError {
		t.Fatalf("combined CI call failed: %+v err=%v", rwCI, err)
	}
	rwArt, err := rwSess.CallTool(ctx, &sdk.CallToolParams{Name: "ci_artifact", Arguments: map[string]any{"tag": "v2.6.0"}})
	if err != nil || rwArt.IsError {
		t.Fatalf("combined artifact call failed: %+v err=%v", rwArt, err)
	}
}

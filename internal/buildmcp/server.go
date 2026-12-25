// Package buildmcp serves the local stdio MCP server "runner" that lets an
// agent job run builds and tests on the runner's isolated build worker without
// exposing a shell or letting one job act for another.
package buildmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/buildproto"
)

const (
	defaultWaitSeconds = 1200 // 20 minutes: under Claude's 30m stdio idle limit and Codex's tool_timeout_sec.
	maxWaitSeconds     = 7200
)

const instructions = `Build and test tools for this job. Only use run_build for builds and tests; run the checks for what you changed (the full suite runs in CI). If run_build or build_wait returns still_running=true, NEVER call run_build again for the same command; call build_wait with the returned id or build_output to inspect progress.`

// Client calls the runner's private per-job unix socket with its fixed token.
type Client struct {
	Socket      string
	Token       string
	WaitSeconds int
}

func (c Client) waitSec(requested int) int {
	limit := c.WaitSeconds
	if limit <= 0 {
		limit = defaultWaitSeconds
	}
	if limit > maxWaitSeconds {
		limit = maxWaitSeconds
	}
	if requested > 0 && requested < limit {
		return requested
	}
	return limit
}

func (c Client) call(ctx context.Context, req buildproto.JobRPCRequest) (buildproto.JobRPCResponse, error) {
	req.Token = c.Token
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return buildproto.JobRPCResponse{}, fmt.Errorf("cannot reach runner build service: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if err := buildproto.WriteFrame(conn, req); err != nil {
		return buildproto.JobRPCResponse{}, err
	}
	var resp buildproto.JobRPCResponse
	if err := buildproto.ReadFrame(conn, &resp); err != nil {
		return buildproto.JobRPCResponse{}, err
	}
	if !resp.OK {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

// Serve runs the stdio MCP server until stdin closes or ctx is canceled.
func Serve(ctx context.Context, version string, sock, token string, waitSec int) error {
	if sock == "" || token == "" {
		return errors.New("KURA_BUILD_JOB_SOCKET and KURA_BUILD_JOB_TOKEN are required")
	}
	srv := NewServer(version, Client{Socket: sock, Token: token, WaitSeconds: waitSec})
	return srv.Run(ctx, &sdk.StdioTransport{})
}

func runResultMap(resp buildproto.JobRPCResponse) map[string]any {
	out := map[string]any{
		"id":            resp.BuildID,
		"state":         resp.State,
		"still_running": resp.StillRunning,
		"exit_code":     resp.ExitCode,
		"duration_ms":   resp.DurationMS,
		"timed_out":     resp.TimedOut,
		"output_tail":   resp.OutputTail,
		"total_lines":   resp.TotalLines,
		"truncated":     resp.Truncated,
	}
	if resp.Position > 0 {
		out["position"] = resp.Position
	}
	if resp.Message != "" {
		out["message"] = resp.Message
	}
	if len(resp.KeptFiles) > 0 {
		out["kept_files"] = resp.KeptFiles
	}
	return out
}

// NewServer constructs the MCP server wired to c.
func NewServer(version string, c Client) *sdk.Server {
	srv := sdk.NewServer(&sdk.Implementation{Name: "runner", Version: version}, &sdk.ServerOptions{
		Instructions: instructions,
	})
	sdk.AddTool(srv, &sdk.Tool{
		Name:        "run_build",
		Description: "Run a build or test command in the project's isolated build copy on the runner. Returns exit code, duration, and the last lines of output; if still_running=true, do NOT start the build again—call build_wait with the returned id or build_output.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: new(false)},
	}, func(ctx context.Context, _ *sdk.CallToolRequest, in struct {
		Command        string `json:"command" jsonschema:"Shell command to run in the build copy"`
		TimeoutMinutes int    `json:"timeout_minutes,omitempty" jsonschema:"Optional timeout in minutes (capped by the project build_minutes setting)"`
	}) (*sdk.CallToolResult, any, error) {
		waitSec := c.waitSec(0)
		callCtx, cancel := context.WithTimeout(ctx, time.Duration(waitSec+30)*time.Second)
		defer cancel()
		resp, err := c.call(callCtx, buildproto.JobRPCRequest{
			Method:         "run_build",
			Command:        in.Command,
			TimeoutMinutes: in.TimeoutMinutes,
			WaitSeconds:    waitSec,
		})
		if err != nil {
			return nil, nil, err
		}
		return nil, runResultMap(resp), nil
	})

	sdk.AddTool(srv, &sdk.Tool{
		Name:        "build_wait",
		Description: "Wait for a build already started by run_build in this job to finish, or read its current state if it is still running.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
	}, func(ctx context.Context, _ *sdk.CallToolRequest, in struct {
		ID          string `json:"id" jsonschema:"Build ID returned by run_build"`
		WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"Optional wait window in seconds (capped by this program's tool timeout)"`
	}) (*sdk.CallToolResult, any, error) {
		waitSec := c.waitSec(in.WaitSeconds)
		callCtx, cancel := context.WithTimeout(ctx, time.Duration(waitSec+30)*time.Second)
		defer cancel()
		resp, err := c.call(callCtx, buildproto.JobRPCRequest{
			Method:      "build_wait",
			BuildID:     in.ID,
			WaitSeconds: waitSec,
		})
		if err != nil {
			return nil, nil, err
		}
		return nil, runResultMap(resp), nil
	})

	sdk.AddTool(srv, &sdk.Tool{
		Name:        "build_output",
		Description: "Read a slice of lines from the output of a build started by this job.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
	}, func(ctx context.Context, _ *sdk.CallToolRequest, in struct {
		ID    string `json:"id" jsonschema:"Build ID returned by run_build"`
		From  int    `json:"from,omitempty" jsonschema:"First line to return (1-indexed, default 1)"`
		Lines int    `json:"lines,omitempty" jsonschema:"Number of lines to return (default 200, max 500)"`
	}) (*sdk.CallToolResult, any, error) {
		resp, err := c.call(ctx, buildproto.JobRPCRequest{
			Method:  "build_output",
			BuildID: in.ID,
			From:    in.From,
			Lines:   in.Lines,
		})
		if err != nil {
			return nil, nil, err
		}
		out := map[string]any{
			"id":            resp.BuildID,
			"state":         resp.State,
			"still_running": resp.StillRunning,
			"from":          resp.From,
			"total_lines":   resp.TotalLines,
			"lines":         resp.Lines,
			"truncated":     resp.Truncated,
		}
		if resp.ExitCode != nil {
			out["exit_code"] = resp.ExitCode
		}
		if resp.DurationMS > 0 {
			out["duration_ms"] = resp.DurationMS
		}
		if resp.TimedOut {
			out["timed_out"] = true
		}
		if resp.NextFrom > 0 {
			out["next_from"] = resp.NextFrom
		}
		if resp.Message != "" {
			out["message"] = resp.Message
		}
		return nil, out, nil
	})

	sdk.AddTool(srv, &sdk.Tool{
		Name:        "build_queue",
		Description: "List waiting and running builds on this runner and the number of build places.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)},
	}, func(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		resp, err := c.call(ctx, buildproto.JobRPCRequest{Method: "build_queue"})
		if err != nil {
			return nil, nil, err
		}
		raw, _ := json.Marshal(resp.Queue)
		var q any
		_ = json.Unmarshal(raw, &q)
		return nil, map[string]any{
			"build_places": resp.BuildPlaces,
			"queue":        q,
		}, nil
	})
	return srv
}

// ServeEnv reads KURA_BUILD_JOB_SOCKET, KURA_BUILD_JOB_TOKEN, and optional KURA_BUILD_WAIT_SEC.
func ServeEnv(ctx context.Context, version string) error {
	waitSec := defaultWaitSeconds
	if raw := strings.TrimSpace(os.Getenv("KURA_BUILD_WAIT_SEC")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			waitSec = n
		}
	}
	return Serve(ctx, version, os.Getenv("KURA_BUILD_JOB_SOCKET"), os.Getenv("KURA_BUILD_JOB_TOKEN"), waitSec)
}

package program

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
)

var (
	testSandboxProbeOnce sync.Once
	testSandboxProbeVal  SandboxProbe
)

func okTestSandboxProbe() SandboxProbe {
	return SandboxProbe{OK: true, HasSocat: true, Checked: true}
}

func testSandboxProbe() SandboxProbe {
	testSandboxProbeOnce.Do(func() {
		testSandboxProbeVal = CheckSandbox(context.Background())
	})
	return testSandboxProbeVal
}

// withoutWallIfUnavailable lets unit tests of protocol and answer parsing run
// on Linux machines without bubblewrap, while CI always fails if bwrap is broken.
func withoutWallIfUnavailable(t *testing.T) {
	t.Helper()
	if !wallEnabled() {
		return
	}
	probe := testSandboxProbe()
	if probe.OK {
		return
	}
	if os.Getenv("CI") != "" {
		t.Fatalf("bwrap unavailable in CI: %s", probe.Detail)
	}
	prev := wallEnabled
	wallEnabled = func() bool { return false }
	t.Cleanup(func() { wallEnabled = prev })
}

func TestMain(m *testing.M) {
	kind := os.Getenv("KURA_TEST_FAKE_PROGRAM")
	if kind == "" {
		os.Exit(m.Run())
	}
	os.Exit(runFakeProgram(kind, os.Args[1:]))
}

func runFakeProgram(kind string, args []string) int {
	switch kind {
	case "claude-ok":
		return fakeClaudeCheck(args, true)
	case "claude-signedout":
		return fakeClaudeCheck(args, false)
	case "claude-stream":
		return fakeClaudeStream(args, os.Getenv("KURA_TEST_MODE"))
	case "codex-ok":
		return fakeCodexCheck(args, true)
	case "codex-signedout":
		return fakeCodexCheck(args, false)
	case "codex-app":
		return fakeCodexApp(args, os.Getenv("KURA_TEST_MODE"))
	case "agy-ok":
		return fakeAgyCheck(args, true)
	case "agy-signedout":
		return fakeAgyCheck(args, false)
	case "opencode-ok":
		return fakeOpenCodeCheck(args, true)
	case "opencode-signedout":
		return fakeOpenCodeCheck(args, false)
	case "acp-agent":
		return fakeACPAgent(args, os.Getenv("KURA_TEST_MODE"))
	case "stubborn-tree":
		return fakeStubbornTree()
	case "leader-obeys-child-ignores":
		return fakeLeaderObeysChildIgnores()
	case "normal-exit-bg-child":
		return fakeNormalExitBgChild()
	case "setsid-orphan":
		return fakeSetsidOrphan()
	case "stubborn-child":
		signal.Ignore(syscall.SIGTERM)
		select {}
	default:
		fmt.Fprintf(os.Stderr, "unknown fake program %q\n", kind)
		return 2
	}
}

type fakeRecord struct {
	Args  []string          `json:"args"`
	Env   []string          `json:"env"`
	Files map[string]string `json:"files,omitempty"`
	Seen  []json.RawMessage `json:"seen,omitempty"`
}

func writeFakeRecord(rec fakeRecord) {
	path := os.Getenv("KURA_TEST_RECORD")
	if path == "" {
		return
	}
	b, _ := json.Marshal(rec)
	_ = os.WriteFile(path, b, 0o600)
}

func readFlagValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func fakeClaudeCheck(args []string, loggedIn bool) int {
	if slices.Contains(args, "--version") {
		fmt.Println("2.1.358 (Claude Code)")
		return 0
	}
	if len(args) >= 2 && args[0] == "auth" && args[1] == "status" {
		if loggedIn {
			fmt.Println(`{"loggedIn":true,"email":"user@example.invalid","orgName":"Example Org","orgId":"org-fake"}`)
			return 0
		}
		fmt.Println(`{"loggedIn":false}`)
		return 1
	}
	if slices.Contains(args, "-p") && slices.Contains(args, "stream-json") {
		mode := os.Getenv("KURA_TEST_MODELS_MODE")
		if mode == "" {
			return 2
		}
		br := bufio.NewReaderSize(os.Stdin, 16<<10)
		line, err := br.ReadBytes('\n')
		if err != nil && len(line) == 0 {
			return 1
		}
		switch mode {
		case "good":
			writeLine(os.Stdout, map[string]any{"type": "system", "subtype": "init"})
			writeLine(os.Stdout, map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": "models",
					"response": map[string]any{
						"models": []any{
							map[string]any{"value": "default", "resolvedModel": "claude-opus-5-6", "displayName": "Default", "supportedEffortLevels": []string{"low", "medium", "high", "xhigh", "max"}},
							map[string]any{"value": "opus", "resolvedModel": "claude-opus-5-6", "displayName": "Opus 5.6", "supportedEffortLevels": []string{"low", "medium", "high", "xhigh", "max"}},
							map[string]any{"value": "claude-haiku-4-5-20251001", "resolvedModel": "claude-haiku-4-5-20251001", "displayName": "Haiku 4.5"},
						},
					},
				},
			})
			return 0
		case "empty":
			writeLine(os.Stdout, map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": "models",
					"response":   map[string]any{"models": []any{}},
				},
			})
			return 0
		case "broken":
			fmt.Println("not-json{{{")
			return 1
		}
	}
	return 2
}

func writeLine(w io.Writer, v any) {
	b, _ := json.Marshal(v)
	b = append(b, '\n')
	_, _ = w.Write(b)
}

func fakeClaudeStream(args []string, mode string) int {
	rec := fakeRecord{
		Args:  args,
		Env:   os.Environ(),
		Files: map[string]string{},
	}
	for _, flag := range []string{"--mcp-config", "--settings", "--append-system-prompt-file"} {
		if p := readFlagValue(args, flag); p != "" {
			if b, err := os.ReadFile(p); err == nil {
				info, _ := os.Stat(p)
				rec.Files[flag] = fmt.Sprintf("%04o:%s", info.Mode().Perm(), string(b))
			}
		}
	}
	defer func() { writeFakeRecord(rec) }()

	if mode == "longline" {
		writeLine(os.Stdout, map[string]any{
			"type":    "assistant",
			"message": map[string]any{"id": "m1", "model": "claude-test", "content": []any{map[string]any{"type": "text", "text": strings.Repeat("x", 4096)}}},
		})
		return 0
	}

	br := bufio.NewReaderSize(os.Stdin, 64<<10)
	readUser := func() (string, bool) {
		line, err := br.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			return "", false
		}
		rec.Seen = append(rec.Seen, json.RawMessage(strings.TrimSpace(string(line))))
		var msg struct {
			Type    string `json:"type"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &msg) != nil {
			return "", false
		}
		return msg.Message.Content, true
	}

	first, ok := readUser()
	if !ok {
		return 1
	}
	_ = first

	mcpServers := []any{
		map[string]any{"name": "kura", "status": "connected"},
	}
	if mode == "broken-kura-mcp" {
		mcpServers = []any{
			map[string]any{"name": "kura", "status": "failed"},
		}
	}
	if mode == "broken-doc-mcp" {
		mcpServers = append(mcpServers, map[string]any{"name": "context7", "status": "failed"})
	}
	writeLine(os.Stdout, map[string]any{
		"type":        "system",
		"subtype":     "init",
		"session_id":  "sess-fake-1",
		"mcp_servers": mcpServers,
	})

	switch mode {
	case "eof-no-result":
		return 0
	case "broken-kura-mcp":
		writeLine(os.Stdout, map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"result":     "should never run",
			"session_id": "s-kura-fail",
		})
		return 0
	case "broken-doc-mcp":
		writeLine(os.Stdout, map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"result":     "completed without context7",
			"session_id": "sess-fake-1",
		})
		return 0
	case "signedout":
		writeLine(os.Stdout, map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   true,
			"error":      "authentication_failed",
			"result":     "Not logged in",
			"session_id": "sess-fake-1",
		})
		return 0
	case "limit":
		writeLine(os.Stdout, map[string]any{
			"type": "rate_limit_event",
			"rate_limit_info": map[string]any{
				"status":   "rejected",
				"resetsAt": int64(1798761600),
			},
		})
		writeLine(os.Stdout, map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   true,
			"error":      "rate_limit",
			"result":     "limit reached",
			"session_id": "sess-fake-1",
		})
		return 0
	case "hang":
		signal.Ignore(syscall.SIGTERM)
		writeLine(os.Stdout, map[string]any{
			"type":    "assistant",
			"message": map[string]any{"id": "m1", "model": "claude-test", "content": []any{map[string]any{"type": "text", "text": "working"}}},
		})
		select {}
	case "linger-after-turn":
		signal.Ignore(syscall.SIGTERM)
		writeLine(os.Stdout, map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"result":     "done",
			"session_id": "sess-fake-1",
		})
		// Stay alive ignoring stdin close and SIGTERM until Finish kills the group.
		wait := make(chan os.Signal, 1)
		signal.Notify(wait, syscall.SIGINT)
		<-wait
	case "crash-usage":
		writeLine(os.Stdout, map[string]any{
			"type":       "result",
			"subtype":    "success",
			"is_error":   false,
			"result":     "turn-1",
			"session_id": "sess-fake-1",
			"modelUsage": map[string]any{
				"claude-test": map[string]any{
					"inputTokens":              10,
					"cacheCreationInputTokens": 20,
					"cacheReadInputTokens":     30,
					"outputTokens":             40,
				},
			},
		})
		if _, ok := readUser(); !ok {
			return 1
		}
		parent := "tool-1"
		writeLine(os.Stdout, map[string]any{
			"type":               "assistant",
			"parent_tool_use_id": parent,
			"message": map[string]any{
				"id":    "m-helper",
				"model": "claude-helper",
				"content": []any{
					map[string]any{"type": "text", "text": "partial"},
				},
				"usage": map[string]any{
					"input_tokens":                1,
					"cache_creation_input_tokens": 2,
					"cache_read_input_tokens":     3,
					"output_tokens":               4,
				},
			},
		})
		fmt.Fprintln(os.Stderr, "simulated crash")
		return 1
	}

	// Default 2-turn conversation (used for normal + end-of-turn race tests).
	writeLine(os.Stdout, map[string]any{
		"type":       "assistant",
		"session_id": "sess-fake-1",
		"message": map[string]any{
			"id":    "m1",
			"model": "claude-test",
			"content": []any{
				map[string]any{"type": "text", "text": "ONE"},
				map[string]any{"type": "tool_use", "id": "tu-1", "name": "Read", "input": map[string]any{"file_path": "a.go"}},
			},
			"usage": map[string]any{"input_tokens": 2, "cache_creation_input_tokens": 6, "cache_read_input_tokens": 10, "output_tokens": 5},
		},
	})
	writeLine(os.Stdout, map[string]any{
		"type":       "user",
		"session_id": "sess-fake-1",
		"message": map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "tu-1", "content": "file contents"},
			},
		},
	})
	writeLine(os.Stdout, map[string]any{
		"type":       "result",
		"subtype":    "success",
		"is_error":   false,
		"result":     "ONE",
		"session_id": "sess-fake-1",
		"modelUsage": map[string]any{
			"claude-test": map[string]any{
				"inputTokens":              2,
				"cacheCreationInputTokens": 6,
				"cacheReadInputTokens":     10,
				"outputTokens":             5,
			},
		},
	})

	second, ok := readUser()
	if !ok {
		return 0
	}
	writeLine(os.Stdout, map[string]any{
		"type":       "assistant",
		"session_id": "sess-fake-1",
		"message": map[string]any{
			"id":      "m2",
			"model":   "claude-test",
			"content": []any{map[string]any{"type": "text", "text": "GOT:" + second}},
			"usage":   map[string]any{"input_tokens": 4, "cache_creation_input_tokens": 1, "cache_read_input_tokens": 20, "output_tokens": 5},
		},
	})
	writeLine(os.Stdout, map[string]any{
		"type":       "result",
		"subtype":    "success",
		"is_error":   false,
		"result":     "GOT:" + second,
		"session_id": "sess-fake-1",
		"modelUsage": map[string]any{
			"claude-test": map[string]any{
				"inputTokens":              6,
				"cacheCreationInputTokens": 7,
				"cacheReadInputTokens":     30,
				"outputTokens":             10,
			},
		},
	})
	return 0
}

func fakeCodexCheck(args []string, loggedIn bool) int {
	if slices.Contains(args, "--version") {
		fmt.Println("codex-cli 0.180.0")
		return 0
	}
	if len(args) >= 2 && args[0] == "login" && args[1] == "status" {
		if loggedIn {
			fmt.Println("Logged in using fake-account-secret")
			return 0
		}
		fmt.Fprintln(os.Stderr, "Not logged in")
		return 1
	}
	if len(args) >= 2 && args[0] == "app-server" && args[1] == "--stdio" {
		mode := os.Getenv("KURA_TEST_MODELS_MODE")
		if mode == "" {
			return 2
		}
		if mode == "broken" {
			fmt.Println("{bad-json")
			return 1
		}
		br := bufio.NewReaderSize(os.Stdin, 16<<10)
		for {
			line, err := br.ReadBytes('\n')
			if len(line) == 0 && err != nil {
				return 0
			}
			var msg rpcMessage
			if json.Unmarshal(line, &msg) != nil {
				return 1
			}
			switch msg.Method {
			case "initialize":
				writeLine(os.Stdout, map[string]any{"id": msg.ID, "result": map[string]any{}})
			case "model/list":
				var params struct {
					Cursor string `json:"cursor"`
				}
				_ = json.Unmarshal(msg.Params, &params)
				if mode == "empty" {
					writeLine(os.Stdout, map[string]any{"id": msg.ID, "result": map[string]any{"data": []any{}, "nextCursor": nil}})
					continue
				}
				if params.Cursor == "" {
					writeLine(os.Stdout, map[string]any{
						"id": msg.ID,
						"result": map[string]any{
							"data": []any{
								map[string]any{
									"id": "gpt-6.3-astra", "model": "gpt-6.3-astra", "displayName": "GPT-6.3-Astra",
									"hidden": false, "isDefault": true,
									"supportedReasoningEfforts": []any{
										map[string]any{"reasoningEffort": "low"},
										map[string]any{"reasoningEffort": "high"},
										map[string]any{"reasoningEffort": "max"},
									},
								},
								map[string]any{"id": "hidden-m", "model": "hidden-m", "hidden": true},
							},
							"nextCursor": "page-2",
						},
					})
				} else {
					writeLine(os.Stdout, map[string]any{
						"id": msg.ID,
						"result": map[string]any{
							"data": []any{
								map[string]any{"id": "gpt-6-luna", "model": "gpt-6-luna", "displayName": "GPT-6-Luna", "hidden": false, "isDefault": false},
							},
							"nextCursor": nil,
						},
					})
				}
			}
		}
	}
	return 2
}

func fakeCodexApp(args []string, mode string) int {
	rec := fakeRecord{Args: args, Env: os.Environ()}
	defer func() { writeFakeRecord(rec) }()

	br := bufio.NewReaderSize(os.Stdin, 64<<10)
	send := func(v any) { writeLine(os.Stdout, v) }
	readMsg := func() (rpcMessage, bool) {
		line, err := br.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			return rpcMessage{}, false
		}
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			return rpcMessage{}, true
		}
		rec.Seen = append(rec.Seen, json.RawMessage(trimmed))
		var msg rpcMessage
		if json.Unmarshal([]byte(trimmed), &msg) != nil {
			return rpcMessage{}, false
		}
		return msg, true
	}

	threadID := "thr-fake-1"
	turnNum := 0
	activeTurn := ""

	for {
		msg, ok := readMsg()
		if !ok {
			return 0
		}
		if msg.Method == "" {
			continue
		}
		switch msg.Method {
		case "initialize":
			send(map[string]any{
				"id": msg.ID,
				"result": map[string]any{
					"codexHome":      "/fake/home",
					"platformFamily": "unix",
					"platformOs":     "macos",
					"userAgent":      "fake",
				},
			})
		case "initialized":
		case "account/read":
			if mode == "signed-out-acct" {
				send(map[string]any{
					"id":     msg.ID,
					"result": map[string]any{"requiresOpenaiAuth": true, "account": nil},
				})
				continue
			}
			send(map[string]any{
				"id": msg.ID,
				"result": map[string]any{
					"requiresOpenaiAuth": true,
					"account":            map[string]any{"type": "chatgpt"},
				},
			})
		case "config/read":
			send(map[string]any{
				"id": msg.ID,
				"result": map[string]any{
					"config": map[string]any{
						"mcp_servers": map[string]any{
							"other-one": map[string]any{"url": "https://example.invalid/one"},
							"other-two": map[string]any{"command": "echo"},
						},
					},
				},
			})
		case "thread/start", "thread/resume":
			var p struct {
				ThreadID string `json:"threadId"`
				Config   struct {
					MCPServers map[string]json.RawMessage `json:"mcp_servers"`
				} `json:"config"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if _, hasCtx7 := p.Config.MCPServers["context7"]; mode == "broken-doc-mcp" && hasCtx7 {
				send(map[string]any{
					"id":    msg.ID,
					"error": map[string]any{"code": -32000, "message": "mcp server context7 unreachable"},
				})
				continue
			}
			if p.ThreadID != "" {
				threadID = p.ThreadID
			}
			send(map[string]any{
				"id": msg.ID,
				"result": map[string]any{
					"thread": map[string]any{"id": threadID},
					"model":  "codex-model-1",
				},
			})
		case "turn/start":
			turnNum++
			activeTurn = fmt.Sprintf("turn-%d", turnNum)
			var p struct {
				Input []struct {
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			text := ""
			if len(p.Input) > 0 {
				text = p.Input[0].Text
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"turn": map[string]any{"id": activeTurn}}})
			send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": threadID, "turn": map[string]any{"id": activeTurn}}})

			switch mode {
			case "longline":
				send(map[string]any{
					"method": "item/completed",
					"params": map[string]any{
						"threadId": threadID,
						"turnId":   activeTurn,
						"item":     map[string]any{"type": "agentMessage", "id": "m1", "text": strings.Repeat("y", 4096)},
					},
				})
			case "exit-mid-turn", "broken-doc-mcp":
				return 0
			case "interrupt-hang":
				signal.Ignore(syscall.SIGTERM)
				send(map[string]any{
					"method": "item/started",
					"params": map[string]any{
						"threadId": threadID,
						"turnId":   activeTurn,
						"item":     map[string]any{"type": "commandExecution", "id": "c1", "command": "sleep"},
					},
				})
				// Wait for turn/interrupt and record it before hanging until SIGKILL.
				for {
					im, ok := readMsg()
					if !ok {
						select {}
					}
					if im.Method == "turn/interrupt" {
						writeFakeRecord(rec)
						select {}
					}
				}
			case "signed-out-turn":
				send(map[string]any{
					"method": "turn/completed",
					"params": map[string]any{
						"threadId": threadID,
						"turn": map[string]any{
							"id":     activeTurn,
							"status": "failed",
							"error":  map[string]any{"message": "login expired", "codexErrorInfo": "unauthorized"},
						},
					},
				})
				activeTurn = ""
			case "limit-turn":
				send(map[string]any{
					"method": "account/rateLimits/updated",
					"params": map[string]any{
						"rateLimits": map[string]any{
							"rateLimitReachedType": "rate_limit_reached",
							"primary":              map[string]any{"usedPercent": 100, "resetsAt": int64(1798761600)},
						},
					},
				})
				send(map[string]any{
					"method": "turn/completed",
					"params": map[string]any{
						"threadId": threadID,
						"turn": map[string]any{
							"id":     activeTurn,
							"status": "failed",
							"error":  map[string]any{"message": "usage limit exceeded", "codexErrorInfo": "usageLimitExceeded"},
						},
					},
				})
				activeTurn = ""
			case "normal":
				if turnNum == 1 {
					// Emit server approval/input requests to verify every one fails closed.
					for idx, req := range []struct {
						method string
						params map[string]any
					}{
						{"item/commandExecution/requestApproval", map[string]any{"itemId": "c1"}},
						{"item/fileChange/requestApproval", map[string]any{"itemId": "f1"}},
						{"execCommandApproval", map[string]any{}},
						{"applyPatchApproval", map[string]any{}},
						{"item/permissions/requestApproval", map[string]any{}},
						{"item/tool/requestUserInput", map[string]any{}},
						{"mcpServer/elicitation/request", map[string]any{}},
					} {
						send(map[string]any{"id": 900 + idx, "method": req.method, "params": req.params})
						if _, ok := readMsg(); !ok {
							return 0
						}
					}
					send(map[string]any{
						"method": "item/started",
						"params": map[string]any{
							"threadId": threadID, "turnId": activeTurn,
							"item": map[string]any{"type": "mcpToolCall", "id": "mc1", "server": "kura", "tool": "get_task"},
						},
					})
					send(map[string]any{
						"method": "item/completed",
						"params": map[string]any{
							"threadId": threadID, "turnId": activeTurn,
							"item": map[string]any{
								"type": "mcpToolCall", "id": "mc1", "server": "kura", "tool": "get_task", "status": "completed", "durationMs": 42,
								"result": map[string]any{"content": []any{map[string]any{"text": "task body"}}},
							},
						},
					})
					send(map[string]any{
						"method": "model/rerouted",
						"params": map[string]any{"fromModel": "codex-model-1", "toModel": "codex-model-2", "reason": "capacity", "threadId": threadID, "turnId": activeTurn},
					})
					send(map[string]any{
						"method": "thread/tokenUsage/updated",
						"params": map[string]any{
							"threadId": threadID, "turnId": activeTurn,
							"tokenUsage": map[string]any{
								"total": map[string]any{
									"inputTokens":           100,
									"cachedInputTokens":     60,
									"cacheWriteInputTokens": 10,
									"outputTokens":          25,
									"totalTokens":           125,
								},
							},
						},
					})
					send(map[string]any{
						"method": "item/completed",
						"params": map[string]any{
							"threadId": threadID, "turnId": activeTurn,
							"item": map[string]any{"type": "agentMessage", "id": "a1", "text": "hello:" + text},
						},
					})
					// Keep turn-1 open so the test can exercise turn/steer mid-turn.
				}
			case "steer-race":
				send(map[string]any{
					"method": "item/completed",
					"params": map[string]any{
						"threadId": threadID, "turnId": activeTurn,
						"item": map[string]any{"type": "agentMessage", "id": "a-" + activeTurn, "text": "turn:" + text},
					},
				})
				if turnNum >= 2 {
					send(map[string]any{
						"method": "turn/completed",
						"params": map[string]any{
							"threadId": threadID,
							"turn":     map[string]any{"id": activeTurn, "status": "completed", "items": []any{}},
						},
					})
					activeTurn = ""
				}
			}

		case "turn/steer":
			var p struct {
				Input []struct {
					Text string `json:"text"`
				} `json:"input"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			text := ""
			if len(p.Input) > 0 {
				text = p.Input[0].Text
			}
			if mode == "steer-race" {
				// Simulate the turn finishing right as turn/steer arrives.
				send(map[string]any{
					"id":    msg.ID,
					"error": map[string]any{"code": -32000, "message": "expected turn is no longer active"},
				})
				send(map[string]any{
					"method": "turn/completed",
					"params": map[string]any{
						"threadId": threadID,
						"turn":     map[string]any{"id": activeTurn, "status": "completed", "items": []any{}},
					},
				})
				activeTurn = ""
				continue
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"turnId": activeTurn}})
			send(map[string]any{
				"method": "item/completed",
				"params": map[string]any{
					"threadId": threadID, "turnId": activeTurn,
					"item": map[string]any{"type": "agentMessage", "id": "a-steer", "text": "steered:" + text},
				},
			})
			send(map[string]any{
				"method": "turn/completed",
				"params": map[string]any{
					"threadId": threadID,
					"turn":     map[string]any{"id": activeTurn, "status": "completed", "items": []any{}},
				},
			})
			activeTurn = ""

		case "turn/interrupt":
			send(map[string]any{"id": msg.ID, "result": map[string]any{}})
		}
	}
}

func fakeStubbornTree() int {
	signal.Ignore(syscall.SIGTERM)
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), "KURA_TEST_FAKE_PROGRAM=stubborn-child")
	child.Stdout = os.Stdout
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if pidFile := os.Getenv("KURA_TEST_CHILD_PID"); pidFile != "" {
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
	}
	fmt.Println("ready")
	select {}
}

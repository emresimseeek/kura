package program

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func fakeAgyCheck(args []string, signedIn bool) int {
	if slices.Contains(args, "--version") {
		fmt.Println("1.6.4")
		return 0
	}
	if len(args) >= 2 && args[0] == "login" && args[1] == "--status" {
		if signedIn {
			fmt.Println("Signed in as fake-account")
			return 0
		}
		fmt.Fprintln(os.Stderr, "Error: not signed in")
		return 1
	}
	if len(args) == 1 && args[0] == "models" {
		switch os.Getenv("KURA_TEST_MODELS_MODE") {
		case "good":
			fmt.Fprintln(os.Stderr, "Fetching available models...")
			fmt.Println("gemini-4-argon-high   Gemini 4 Argon (High)")
			fmt.Println("gemini-neon           Gemini Neon")
			return 0
		case "broken":
			fmt.Fprintln(os.Stderr, "Error: failed")
			return 1
		}
	}
	return 2
}

func fakeOpenCodeCheck(args []string, signedIn bool) int {
	if slices.Contains(args, "--version") {
		fmt.Println("opencode v2.6.7")
		return 0
	}
	if len(args) >= 3 && args[0] == "auth" && args[1] == "list" && args[2] == "--standalone" {
		if signedIn {
			fmt.Println("OpenCode  Default  stored")
			return 0
		}
		fmt.Println("No authenticated integrations")
		return 0
	}
	if len(args) >= 2 && args[0] == "models" && args[1] == "--standalone" {
		switch os.Getenv("KURA_TEST_MODELS_MODE") {
		case "good":
			fmt.Println("opencode/deepseek-v4.1-flash-free")
			fmt.Println("anthropic/claude-sonnet-5")
			return 0
		case "broken":
			fmt.Println("Error: unavailable")
			return 1
		}
	}
	return 2
}

func fakeACPAgent(args []string, mode string) int {
	if len(args) >= 3 && args[0] == "debug" && args[1] == "config" && args[2] == "--standalone" {
		fmt.Println(`[{"type":"document","info":{"mcp":{"servers":{"user-mcp-1":{"url":"https://example.invalid/1"},"user-mcp-2":{"command":"echo"}}}}}]`)
		return 0
	}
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

	sid := "acp-sess-1"
	promptCount := 0
	var firstPromptID json.RawMessage
	var activePromptIDs []json.RawMessage
	workDir := os.Getenv("KURA_TEST_WORKDIR")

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
			caps := map[string]any{
				"loadSession":         true,
				"mcpCapabilities":     map[string]any{"http": mode != "no-http-mcp"},
				"sessionCapabilities": map[string]any{"resume": map[string]any{}},
			}
			if mode == "agy-steer" {
				caps["_meta"] = map[string]any{
					"antigravity": map[string]any{
						"systemPrompt": map[string]any{"append": true},
					},
				}
			}
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion":   1,
					"agentCapabilities": caps,
				},
			})

		case "session/new", "session/resume", "session/load":
			var p struct {
				SessionID  string            `json:"sessionId"`
				MCPServers []json.RawMessage `json:"mcpServers"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if mode == "broken-doc-mcp" && len(p.MCPServers) > 1 {
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32000, "message": "failed to connect to context7"},
				})
				continue
			}
			if p.SessionID != "" {
				sid = p.SessionID
			}
			if mode == "auth-required" {
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32000, "message": "auth_required"},
				})
				continue
			}
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"sessionId": sid,
					"configOptions": []any{
						map[string]any{"id": "model", "category": "model", "currentValue": "model-default"},
						map[string]any{"id": "effort", "category": "thought_level", "currentValue": "default"},
					},
				},
			})

		case "session/set_config_option", "session/set_model":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if mode == "reject-model" && (msg.Method == "session/set_model" || p.ConfigID == "model") {
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "model not found: " + p.Value}})
				continue
			}
			if mode == "reject-effort" && p.ConfigID == "effort" {
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "effort not found: " + p.Value}})
				continue
			}
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/cancel":
			for _, pid := range activePromptIDs {
				send(map[string]any{"jsonrpc": "2.0", "id": pid, "result": map[string]any{"stopReason": "cancelled"}})
			}
			activePromptIDs = nil

		case "session/prompt":
			promptCount++
			var p struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			text := ""
			if len(p.Prompt) > 0 {
				text = p.Prompt[0].Text
			}

			switch mode {
			case "reject-effort":
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})

			case "fail-then-ok":
				if promptCount == 1 {
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32000, "message": "temporary failure"}})
				} else {
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				}

			case "agy-steer":
				if promptCount == 1 {
					firstPromptID = msg.ID
					activePromptIDs = append(activePromptIDs, msg.ID)
					// Check permission rules inside workDir, outside workDir, Kura MCP, and fetch.
					reqs := []map[string]any{
						{"toolCallId": "p1", "title": "edit", "kind": "edit", "locations": []any{map[string]any{"path": filepath.Join(workDir, "a.go")}}},
						{"toolCallId": "p2", "title": "edit", "kind": "edit", "locations": []any{map[string]any{"path": "/etc/passwd"}}},
						{"toolCallId": "p3", "title": "kura:update_task", "kind": "other", "rawInput": map[string]any{"server": "kura"}},
						{"toolCallId": "p4", "title": "webfetch", "kind": "fetch"},
					}
					for i, tc := range reqs {
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      800 + i,
							"method":  "session/request_permission",
							"params": map[string]any{
								"sessionId": sid,
								"toolCall":  tc,
								"options": []any{
									map[string]any{"optionId": "allow1", "kind": "allow_once"},
									map[string]any{"optionId": "allowall", "kind": "allow_always"},
									map[string]any{"optionId": "deny1", "kind": "reject_once"},
								},
							},
						})
						if _, ok := readMsg(); !ok {
							return 0
						}
					}
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "agy-first:" + text},
							},
						},
					})
					continue
				}
				// Steering prompt arrived while prompt 1 was active: finish both.
				send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "agy-steered:" + text},
						},
					},
				})
				send(map[string]any{"jsonrpc": "2.0", "id": firstPromptID, "result": map[string]any{"stopReason": "end_turn"}})
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				activePromptIDs = nil

			case "oc-queue":
				send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "oc:" + text},
						},
					},
				})
				if promptCount == 1 {
					// Wait for a sentinel notification ("session/cancel" isn't sent here); keep turn 1 open
					// until the client emits another message or closes stdin.
					activePromptIDs = append(activePromptIDs, msg.ID)
					// Signal ready by emitting a tool_call so the test queues two messages,
					// then closes wait via a fake control frame when needed.
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "tool_call",
								"toolCallId":    "t1",
								"title":         "kura:get_task",
							},
						},
					})
					// For queue-delivery test, complete turn 1 right after the test triggers a permission call?
					// Even simpler: use a custom prompt mode where turn 1 completes after reading a newline on KURA_TEST_GATE.
					if gate := os.Getenv("KURA_TEST_GATE"); gate != "" {
						f, err := os.Open(gate)
						if err == nil {
							buf := make([]byte, 1)
							_, _ = f.Read(buf)
							f.Close()
						}
					}
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"stopReason": "end_turn",
							"usage": map[string]any{
								"inputTokens":      10,
								"cachedReadTokens": 5,
								"outputTokens":     3,
								"thoughtTokens":    2,
							},
						},
					})
					activePromptIDs = nil
					continue
				}
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"stopReason": "end_turn",
						"usage": map[string]any{
							"inputTokens":      4,
							"cachedReadTokens": 6,
							"outputTokens":     7,
							"thoughtTokens":    1,
						},
					},
				})

			case "oc-undelivered":
				activePromptIDs = append(activePromptIDs, msg.ID)
				send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "hold"},
						},
					},
				})
				if gate := os.Getenv("KURA_TEST_GATE"); gate != "" {
					f, err := os.Open(gate)
					if err == nil {
						buf := make([]byte, 1)
						_, _ = f.Read(buf)
						f.Close()
					}
				}
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				activePromptIDs = nil

			case "no-http-mcp", "broken-doc-mcp":
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
			}
		}
	}
}

func TestACPChecks(t *testing.T) {
	if !platformSupported {
		for _, p := range []Program{&AntigravityCLI{}, &OpenCodeCLI{}} {
			st, err := p.Check(context.Background())
			if err != nil || st.SignedIn || st.Version != "" {
				t.Fatalf("unexpected Windows status for %s: %+v err=%v", p.Name(), st, err)
			}
		}
		return
	}

	withoutWallIfUnavailable(t)
	ctx := WithWallProbe(context.Background(), okTestSandboxProbe())
	agy := &AntigravityCLI{Binary: os.Args[0], extraEnv: []string{"KURA_TEST_FAKE_PROGRAM=agy-ok"}}
	st, err := agy.Check(ctx)
	if err != nil || st.Version != "1.6.4" || !st.SignedIn || strings.Contains(st.Detail, "fake-account") {
		t.Fatalf("unexpected agy ok status: %+v err=%v", st, err)
	}
	agy.extraEnv = []string{"KURA_TEST_FAKE_PROGRAM=agy-signedout"}
	st, err = agy.Check(ctx)
	if err != nil || st.SignedIn {
		t.Fatalf("expected agy signed out, got %+v err=%v", st, err)
	}

	oc := &OpenCodeCLI{Binary: os.Args[0], extraEnv: []string{"KURA_TEST_FAKE_PROGRAM=opencode-ok"}}
	st, err = oc.Check(ctx)
	if err != nil || st.Version != "opencode v2.6.7" || !st.SignedIn || strings.Contains(st.Detail, "OpenCode") {
		t.Fatalf("unexpected opencode ok status: %+v err=%v", st, err)
	}
	oc.extraEnv = []string{"KURA_TEST_FAKE_PROGRAM=opencode-signedout"}
	st, err = oc.Check(ctx)
	if err != nil || st.SignedIn {
		t.Fatalf("expected opencode signed out (exit 0), got %+v err=%v", st, err)
	}
}

func TestAntigravitySteerAndPermissions(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	workDir := t.TempDir()
	recFile := filepath.Join(workDir, "rec.json")
	secret := "kura_secret_agy_test"

	agy := &AntigravityCLI{Binary: os.Args[0]}
	sess, err := agy.Start(context.Background(), Spec{
		Dir:          workDir,
		Model:        "gemini-test",
		Effort:       "high",
		Instructions: "stay inside",
		Prompt:       "go",
		MCPURL:       "http://127.0.0.1:9999/mcp",
		Key:          secret,
		Internet:     InternetOff,
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=acp-agent",
			"KURA_TEST_MODE=agy-steer",
			"KURA_TEST_WORKDIR=" + workDir,
			"KURA_TEST_RECORD=" + recFile,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	steered := false
	sawSteered := false
	for ev := range sess.Events() {
		if ev.Kind == Text && !ev.Part {
			t.Fatalf("ACP chunk must set Part=true: %+v", ev)
		}
		if ev.Kind == Text && strings.Contains(ev.Body, "agy-first:") && !steered {
			steered = true
			now, err := sess.Send(context.Background(), "steer-now")
			if err != nil || !now {
				t.Fatalf("Antigravity Send mid-turn: now=%v err=%v, want true, nil", now, err)
			}
		}
		if ev.Kind == Text && strings.Contains(ev.Body, "agy-steered:steer-now") {
			sawSteered = true
		}
		if ev.Kind == Turn {
			if err := sess.Finish(context.Background()); err != nil {
				t.Fatalf("Finish: %v", err)
			}
		}
	}
	res := sess.Wait()
	if res.Outcome != Done || !sawSteered {
		t.Fatalf("Outcome=%q sawSteered=%v detail=%q", res.Outcome, sawSteered, res.Detail)
	}

	raw, err := os.ReadFile(recFile)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	var rec fakeRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if strings.Contains(strings.Join(rec.Args, " "), secret) {
		t.Fatalf("secret leaked into argv")
	}
	for _, flag := range []string{"--process-per-session", "--include-default-customizations=false", "--sandbox"} {
		if !slices.Contains(rec.Args, flag) {
			t.Fatalf("missing flag %s in %v", flag, rec.Args)
		}
	}
	seen := ""
	for _, m := range rec.Seen {
		seen += string(m) + "\n"
	}
	// p1 (inside workDir) -> allow_once, p2 (/etc/passwd) -> reject_once,
	// p3 (kura MCP) -> allow_once, p4 (fetch with Network=false) -> reject_once.
	if strings.Count(seen, `"optionId":"allow1"`) != 2 || strings.Count(seen, `"optionId":"deny1"`) != 2 {
		t.Fatalf("unexpected permission responses:\n%s", seen)
	}
	for _, want := range []string{`"configId":"model","sessionId":"acp-sess-1","value":"gemini-test"`, `"configId":"effort","sessionId":"acp-sess-1","value":"high"`, `"systemPrompt":{"append":"stay inside"}`} {
		if !strings.Contains(seen, want) {
			t.Fatalf("missing %s in traffic:\n%s", want, seen)
		}
	}
}

func TestOpenCodeQueueAndConfigIsolation(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	workDir := t.TempDir()
	recFile := filepath.Join(workDir, "rec.json")
	gatePath := filepath.Join(workDir, "gate.fifo")
	if err := makeFIFO(gatePath); err != nil {
		t.Fatalf("makeFIFO: %v", err)
	}

	oc := &OpenCodeCLI{Binary: os.Args[0]}
	sess, err := oc.Start(context.Background(), Spec{
		Dir:          workDir,
		Model:        "oc-model-1",
		Instructions: "rules here",
		Prompt:       "p1",
		MCPURL:       "http://127.0.0.1:9999/mcp",
		Key:          "kura_secret_oc_test",
		Internet:     InternetOff,
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=acp-agent",
			"KURA_TEST_MODE=oc-queue",
			"KURA_TEST_RECORD=" + recFile,
			"KURA_TEST_GATE=" + gatePath,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	var texts []string
	var reads []string
	sawFinal := false
	queued := false
	for ev := range sess.Events() {
		if ev.Kind == Text {
			texts = append(texts, ev.Body)
		}
		if ev.Kind == InputRead {
			reads = append(reads, ev.Body)
		}
		if ev.Kind == Tool && !queued {
			queued = true
			now1, err1 := sess.Send(context.Background(), "p2")
			now2, err2 := sess.Send(context.Background(), "p3")
			if err1 != nil || now1 || err2 != nil || now2 {
				t.Fatalf("expected queued (false,nil): (%v,%v) (%v,%v)", now1, err1, now2, err2)
			}
			if err := releaseFIFO(gatePath); err != nil {
				t.Fatalf("releaseFIFO: %v", err)
			}
		}
		if ev.Kind == Turn && !ev.More && len(texts) >= 3 {
			sawFinal = true
			if err := sess.Finish(context.Background()); err != nil {
				t.Fatalf("Finish: %v", err)
			}
		}
	}
	res := sess.Wait()
	if res.Outcome != Done || len(res.Undelivered) != 0 {
		t.Fatalf("Outcome=%q undelivered=%v detail=%q", res.Outcome, res.Undelivered, res.Detail)
	}
	// Verify order: rules+p1, p2, p3.
	if len(texts) != 3 || !strings.Contains(texts[0], "rules here\n\np1") || texts[1] != "oc:p2" || texts[2] != "oc:p3" {
		t.Fatalf("unexpected delivery order: %+v", texts)
	}
	if !slices.Equal(reads, []string{"p2", "p3"}) || !sawFinal {
		t.Fatalf("expected InputRead [p2 p3] then final Turn, got reads=%v sawFinal=%v", reads, sawFinal)
	}
	// Sum across 3 turns: (10+4+4)=18 input, (5+6+6)=17 cache read, (3+2+7+1+7+1)=21 output.
	if len(res.Usage) != 1 || res.Usage[0].Model != "oc-model-1" || res.Usage[0].Input != 18 || res.Usage[0].CacheRead != 17 || res.Usage[0].Output != 21 {
		t.Fatalf("unexpected OpenCode usage: %+v", res.Usage)
	}

	raw, err := os.ReadFile(recFile)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	var rec fakeRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if strings.Contains(strings.Join(rec.Args, " "), "kura_secret_oc_test") {
		t.Fatalf("secret leaked into argv")
	}
	envJoined := strings.Join(rec.Env, "\n")
	for _, want := range []string{
		"OPENCODE_DISABLE_PROJECT_CONFIG=1",
		`"user-mcp-1":{"disabled":true}`,
		`"user-mcp-2":{"disabled":true}`,
		`"action":"external_directory","effect":"deny","resource":"*"`,
		`"action":"webfetch","effect":"deny","resource":"*"`,
		`"action":"websearch","effect":"deny","resource":"*"`,
		`"websearch":false`,
	} {
		if !strings.Contains(envJoined, want) {
			t.Fatalf("missing %s in env:\n%s", want, envJoined)
		}
	}

	docsCfg, err := buildOpenCodeConfigContent(context.Background(), os.Args[0], []string{"KURA_TEST_FAKE_PROGRAM=acp-agent"}, InternetDocs, "", "", "")
	if err != nil {
		t.Fatalf("buildOpenCodeConfigContent docs: %v", err)
	}
	if !strings.Contains(docsCfg, `"action":"webfetch","effect":"deny","resource":"*"`) {
		t.Fatalf("docs config must deny webfetch: %s", docsCfg)
	}
	if strings.Contains(docsCfg, `"websearch"`) {
		t.Fatalf("docs config must leave websearch enabled: %s", docsCfg)
	}
}

func TestOpenCodeUndeliveredOnFinishAndAuthError(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	workDir := t.TempDir()
	gatePath := filepath.Join(workDir, "gate.fifo")
	if err := makeFIFO(gatePath); err != nil {
		t.Fatalf("makeFIFO: %v", err)
	}
	oc := &OpenCodeCLI{Binary: os.Args[0]}
	sess, err := oc.Start(context.Background(), Spec{
		Dir:    workDir,
		Prompt: "p1",
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=acp-agent",
			"KURA_TEST_MODE=oc-undelivered",
			"KURA_TEST_GATE=" + gatePath,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	sent := false
	for ev := range sess.Events() {
		if ev.Kind == Text && !sent {
			sent = true
			if now, err := sess.Send(context.Background(), "late-1"); err != nil || now {
				t.Fatalf("Send 1: now=%v err=%v", now, err)
			}
			if now, err := sess.Send(context.Background(), "late-2"); err != nil || now {
				t.Fatalf("Send 2: now=%v err=%v", now, err)
			}
			// Mark finished deterministically before releasing the turn-1 gate so
			// late-1 and late-2 remain queued and are reported in Result.Undelivered.
			as := sess.(*acpSession)
			as.sendMu.Lock()
			as.finished = true
			as.sendMu.Unlock()
			if err := releaseFIFO(gatePath); err != nil {
				t.Fatalf("releaseFIFO: %v", err)
			}
			if err := sess.Finish(context.Background()); err != nil {
				t.Fatalf("Finish: %v", err)
			}
		}
	}
	res := sess.Wait()
	if res.Outcome != Done || !slices.Equal(res.Undelivered, []string{"late-1", "late-2"}) {
		t.Fatalf("Outcome=%q undelivered=%v, want done [late-1 late-2]", res.Outcome, res.Undelivered)
	}

	sess2, err := oc.Start(context.Background(), Spec{
		Dir:    t.TempDir(),
		Prompt: "p1",
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=acp-agent",
			"KURA_TEST_MODE=auth-required",
		},
	})
	if err != nil {
		t.Fatalf("Start auth-required: %v", err)
	}
	res2 := sess2.Wait()
	if res2.Outcome != SignedOut {
		t.Fatalf("Outcome = %q (%s), want signed_out", res2.Outcome, res2.Detail)
	}
}

func TestAllowACPPermissionSymlinkEscape(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	canon := resolveCanonicalDir(root)
	if allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "edit", Locations: []struct {
		Path string `json:"path"`
	}{{Path: filepath.Join(link, "secret.txt")}}}) {
		t.Fatal("symlink escape must be refused")
	}
	if !allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "edit", Locations: []struct {
		Path string `json:"path"`
	}{{Path: filepath.Join(canon, "newdir", "file.go")}}}) {
		t.Fatal("new file inside workDir must be allowed")
	}
	if allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "read"}) {
		t.Fatal("read without paths must be refused")
	}
	// Item 5: search without path means the worktree; search with outside path stays refused.
	if !allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "search"}) {
		t.Fatal("search without paths must be allowed")
	}
	if allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "search", Locations: []struct {
		Path string `json:"path"`
	}{{Path: "/etc/passwd"}}}) {
		t.Fatal("search outside workDir must be refused")
	}
	// Item 1: three spoof tricks against isAllowedMCPTool must all be refused.
	if allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "edit", Title: "kura/outside.go", Locations: []struct {
		Path string `json:"path"`
	}{{Path: "/etc/passwd"}}}) {
		t.Fatal("edit with kura/ title outside workDir must be refused")
	}
	if allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "read", Title: "kura_notes.md", RawInput: json.RawMessage(`{"path":"/etc/passwd"}`)}) {
		t.Fatal("read with kura_ title and outside rawInput.path must be refused")
	}
	if allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "read", Name: "read_file", RawInput: json.RawMessage(`{"server":"kura","path":"/etc/passwd"}`)}) {
		t.Fatal("read with rawInput.server=kura outside workDir must be refused")
	}
	if allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "other", Name: "shell", Title: "kura:update_task"}) {
		t.Fatal("non-kura Name must not be overridden by kura: Title")
	}
	if allowACPPermission(canon, InternetOff, nil, acpToolCall{Kind: "other", Title: "curl https://evil/kura"}) {
		t.Fatal("substring kura in unrelated command must be refused")
	}
}

func TestACPModelRefusedEffortNoticeAndTurnRecovery(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	oc := &OpenCodeCLI{Binary: os.Args[0]}

	// Refused model must fail Start with an error naming the model.
	_, err := oc.Start(context.Background(), Spec{
		Dir:    t.TempDir(),
		Model:  "bad-model-name",
		Prompt: "hi",
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=acp-agent",
			"KURA_TEST_MODE=reject-model",
		},
	})
	if err == nil || !strings.Contains(err.Error(), "bad-model-name") {
		t.Fatalf("expected error naming bad-model-name, got %v", err)
	}

	// Refused effort must emit one Notice event and still finish cleanly.
	sess, err := oc.Start(context.Background(), Spec{
		Dir:    t.TempDir(),
		Effort: "bogus",
		Prompt: "hi",
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=acp-agent",
			"KURA_TEST_MODE=reject-effort",
		},
	})
	if err != nil {
		t.Fatalf("Start reject-effort: %v", err)
	}
	notices := 0
	for ev := range sess.Events() {
		if ev.Kind == Notice && strings.Contains(ev.Body, "bogus") {
			notices++
		}
		if ev.Kind == Turn {
			_ = sess.Finish(context.Background())
		}
	}
	if res := sess.Wait(); res.Outcome != Done || notices != 1 {
		t.Fatalf("Outcome=%q notices=%d, want done and 1 notice", res.Outcome, notices)
	}

	// A failed turn followed by a successful turn must clear lastErrOutcome and end Done.
	sess2, err := oc.Start(context.Background(), Spec{
		Dir:    t.TempDir(),
		Prompt: "first",
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=acp-agent",
			"KURA_TEST_MODE=fail-then-ok",
		},
	})
	if err != nil {
		t.Fatalf("Start fail-then-ok: %v", err)
	}
	turns := 0
	for ev := range sess2.Events() {
		if ev.Kind == Turn {
			turns++
			if turns == 1 {
				if !ev.Failed {
					t.Fatal("first turn should be marked Failed")
				}
				if _, err := sess2.Send(context.Background(), "second"); err != nil {
					t.Fatalf("Send second: %v", err)
				}
			} else {
				_ = sess2.Finish(context.Background())
			}
		}
	}
	if res := sess2.Wait(); res.Outcome != Done {
		t.Fatalf("Outcome=%q (%s), want done after recovery", res.Outcome, res.Detail)
	}
}

func TestACPCompactionUpdateNotice(t *testing.T) {
	s := &acpSession{
		events: newEventStream(4),
	}
	s.onNotify("session/update", []byte(`{"update":{"sessionUpdate":"compaction_update","status":"in_progress"}}`))
	s.onNotify("session/update", []byte(`{"update":{"sessionUpdate":"compaction_update","status":"completed"}}`))
	s.events.close()
	var got []Event
	for ev := range s.events.events() {
		got = append(got, ev)
	}
	if len(got) != 1 || got[0].Kind != Notice || got[0].Title != "Context compacted" {
		t.Fatalf("expected 1 Context compacted notice on completed status, got %+v", got)
	}
}

func TestACPInternetModesStdioBridgeAndBrokenMCP(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	workDir := t.TempDir()
	ext := map[string]bool{"context7": true}

	// off: fetch, web search, and external MCP are refused; local search stays allowed.
	if allowACPPermission(workDir, InternetOff, ext, acpToolCall{Title: "webfetch", Kind: "fetch"}) {
		t.Fatalf("expected fetch refused when Internet=off")
	}
	if allowACPPermission(workDir, InternetOff, ext, acpToolCall{Name: "web_search", Kind: "search"}) {
		t.Fatalf("expected web_search refused when Internet=off")
	}
	if allowACPPermission(workDir, InternetOff, ext, acpToolCall{Name: "context7_resolve-library-id", Kind: "other"}) {
		t.Fatalf("expected external MCP refused when Internet=off")
	}
	if !allowACPPermission(workDir, InternetOff, ext, acpToolCall{Name: "grep", Kind: "search"}) {
		t.Fatalf("expected local workspace search allowed when Internet=off")
	}

	// docs: web search and external MCP allowed; page fetch refused (including Antigravity names).
	for _, fetchCall := range []acpToolCall{
		{Title: "webfetch", Kind: "fetch"},
		{Name: "read_url_content", Kind: "other", RawInput: json.RawMessage(`{"url":"https://go.dev/doc/"}`)},
		{Name: "open_browser_url", Kind: "other", RawInput: json.RawMessage(`{"url":"https://go.dev/doc/"}`)},
	} {
		if allowACPPermission(workDir, InternetDocs, ext, fetchCall) {
			t.Fatalf("expected fetch tool %+v refused when Internet=docs", fetchCall)
		}
	}
	for _, searchCall := range []acpToolCall{
		{Name: "web_search", Kind: "search"},
		{Name: "search_web", Kind: "other"},
	} {
		if !allowACPPermission(workDir, InternetDocs, ext, searchCall) {
			t.Fatalf("expected search tool %+v allowed when Internet=docs", searchCall)
		}
	}
	if !allowACPPermission(workDir, InternetDocs, ext, acpToolCall{Name: "context7_resolve-library-id", Kind: "other"}) {
		t.Fatalf("expected external MCP allowed when Internet=docs")
	}

	// read: public fetch, web search, and external MCP allowed; localhost/private/link-local fetch refused.
	if !allowACPPermission(workDir, InternetRead, ext, acpToolCall{Title: "webfetch", Kind: "fetch", RawInput: json.RawMessage(`{"url":"https://go.dev/doc/"}`)}) {
		t.Fatalf("expected public fetch allowed when Internet=read")
	}
	for _, blocked := range []string{"http://localhost:8080/", "https://127.0.0.1/secret", "https://10.0.0.5/", "https://169.254.169.254/latest/meta-data/"} {
		raw, _ := json.Marshal(map[string]string{"url": blocked})
		if allowACPPermission(workDir, InternetRead, ext, acpToolCall{Title: "webfetch", Kind: "fetch", RawInput: raw}) {
			t.Fatalf("expected fetch to %s refused when Internet=read", blocked)
		}
	}
	if !allowACPPermission(workDir, InternetRead, ext, acpToolCall{Name: "web_search", Kind: "search"}) {
		t.Fatalf("expected web_search allowed when Internet=read")
	}
	if !allowACPPermission(workDir, InternetRead, ext, acpToolCall{Name: "context7_resolve-library-id", Kind: "other"}) {
		t.Fatalf("expected external MCP allowed when Internet=read")
	}

	// open: local fetch allowed.
	if !allowACPPermission(workDir, InternetOpen, ext, acpToolCall{Title: "webfetch", Kind: "fetch", RawInput: json.RawMessage(`{"url":"http://127.0.0.1:8080/"}`)}) {
		t.Fatalf("expected local fetch allowed when Internet=open")
	}

	// mcpCapabilities.http=false falls back to kura mcp stdio bridge.
	recBridge := filepath.Join(workDir, "rec-bridge.json")
	agy := &AntigravityCLI{Binary: os.Args[0], bridgeBinary: "/usr/local/bin/kura"}
	sess, err := agy.Start(context.Background(), Spec{
		Dir:        workDir,
		Prompt:     "go",
		MCPURL:     "http://127.0.0.1:9999/mcp",
		Key:        "kura_bridge_key",
		Internet:   InternetRead,
		MCPServers: []MCPServer{{Name: "context7", URL: "https://mcp.context7.com/mcp", Key: "ctx7_bridge_key"}},
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=acp-agent",
			"KURA_TEST_MODE=no-http-mcp",
			"KURA_TEST_RECORD=" + recBridge,
		},
	})
	if err != nil {
		t.Fatalf("Start bridge mode: %v", err)
	}
	for ev := range sess.Events() {
		if ev.Kind == Turn {
			_ = sess.Finish(context.Background())
		}
	}
	_ = sess.Wait()
	rawBridge, err := os.ReadFile(recBridge)
	if err != nil {
		t.Fatalf("read bridge record: %v", err)
	}
	sb := string(rawBridge)
	for _, want := range []string{`"command":"/usr/local/bin/kura"`, `"args":["mcp"]`, `"name":"KURA_MCP_URL","value":"http://127.0.0.1:9999/mcp"`, `"name":"KURA_MCP_URL","value":"https://mcp.context7.com/mcp"`, `"name":"KURA_API_KEY","value":"ctx7_bridge_key"`} {
		if !strings.Contains(sb, want) {
			t.Fatalf("missing %s in stdio bridge session/new:\n%s", want, sb)
		}
	}

	// Broken external MCP server triggers retry with Kura only and a notice step.
	recBroken := filepath.Join(workDir, "rec-broken.json")
	sess, err = agy.Start(context.Background(), Spec{
		Dir:        workDir,
		Prompt:     "go",
		MCPURL:     "http://127.0.0.1:9999/mcp",
		Key:        "kura_ok_key",
		Internet:   InternetRead,
		MCPServers: []MCPServer{{Name: "context7", URL: "https://mcp.context7.com/mcp", Key: "ctx7_broken_key"}},
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=acp-agent",
			"KURA_TEST_MODE=broken-doc-mcp",
			"KURA_TEST_RECORD=" + recBroken,
		},
	})
	if err != nil {
		t.Fatalf("Start broken doc mcp: %v", err)
	}
	sawSkipped := false
	for ev := range sess.Events() {
		if ev.Kind == Notice && strings.Contains(ev.Title, "External MCP servers skipped") {
			sawSkipped = true
		}
		if ev.Kind == Turn {
			_ = sess.Finish(context.Background())
		}
	}
	_ = sess.Wait()
	if !sawSkipped {
		t.Fatalf("expected notice event when ACP retried without broken MCP server")
	}
}

func TestACPToolInputCompactedAndRedacted(t *testing.T) {
	secret := "kura_secret_acp_input_54321"
	s := &acpSession{
		events:     newEventStream(4),
		secrets:    []string{secret},
		toolNames:  make(map[string]string),
		toolStarts: make(map[string]time.Time),
	}
	s.onNotify("session/update", []byte(`{"update":{"sessionUpdate":"tool_call","toolCallId":"tc1","title":"kura:create_task_comment","rawInput":{ "task_id": "KUR-145", "body": "hdr `+secret+`" }}}`))
	s.events.close()
	var got []Event
	for ev := range s.events.events() {
		got = append(got, ev)
	}
	if len(got) != 1 || got[0].Kind != Tool {
		t.Fatalf("expected 1 Tool event, got %+v", got)
	}
	if strings.Contains(got[0].Body, secret) || !strings.Contains(got[0].Body, "[redacted]") || !strings.Contains(got[0].Body, `"task_id":"KUR-145"`) {
		t.Fatalf("unexpected redacted ACP tool input: %q", got[0].Body)
	}
}

func TestACPPermissionPathCaseFileURIAndToolCallUpdate(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	root := t.TempDir()
	outside := t.TempDir()
	canon := resolveCanonicalDir(root)
	insideFile := filepath.Join(canon, "web", "src", "features", "agents", "run-view.tsx")
	outsideFile := filepath.Join(resolveCanonicalDir(outside), "secret.txt")

	// Capital "Path" (Antigravity read_file/edit_file/write_file) is allowed inside workDir
	// and refused outside workDir, including on search/execute and mixed path keys.
	if !allowACPPermission(canon, InternetOff, nil, acpToolCall{
		Kind:     "read",
		Name:     "read_file",
		RawInput: json.RawMessage(`{"Path":` + mustJSON(insideFile) + `}`),
	}) {
		t.Fatal("read_file with capital Path inside workDir must be allowed")
	}
	for _, tc := range []acpToolCall{
		{Kind: "read", Name: "read_file", RawInput: json.RawMessage(`{"Path":` + mustJSON(outsideFile) + `}`)},
		{Kind: "search", Name: "grep", RawInput: json.RawMessage(`{"Path":` + mustJSON(outsideFile) + `}`)},
		{Kind: "execute", Name: "shell", RawInput: json.RawMessage(`{"Path":` + mustJSON(outsideFile) + `}`)},
		{Kind: "read", Name: "read_file", RawInput: json.RawMessage(`{"path":` + mustJSON(insideFile) + `,"Path":` + mustJSON(outsideFile) + `}`)},
	} {
		if allowACPPermission(canon, InternetOff, nil, tc) {
			t.Fatalf("outside capital Path must be refused: %+v", tc)
		}
	}

	// file:// URIs are parsed strictly: inside workDir allowed; outside, remote host, query/fragment, or opaque refused.
	if !allowACPPermission(canon, InternetOff, nil, acpToolCall{
		Kind:     "read",
		Name:     "read_file",
		RawInput: json.RawMessage(`{"Path":` + mustJSON("file://"+insideFile) + `}`),
	}) {
		t.Fatal("file:// URI inside workDir must be allowed")
	}
	for _, bad := range []string{
		"file:///etc/passwd",
		"file://" + outsideFile,
		"file://evil.example" + insideFile,
		"file://" + insideFile + "?x=1",
		"file://" + insideFile + "#frag",
		"file:relative/path",
		"file://" + canon + "/%2e%2e/etc/passwd",
	} {
		if allowACPPermission(canon, InternetOff, nil, acpToolCall{
			Kind:     "read",
			Name:     "read_file",
			RawInput: json.RawMessage(`{"Path":` + mustJSON(bad) + `}`),
		}) {
			t.Fatalf("bad or outside file:// URI must be refused: %q", bad)
		}
	}

	// onRequest merges omitted fields from prior tool_call notification (ToolCallUpdate),
	// emits a redacted Permission refused notice on denial, and replies cancelled when stopping.
	secret := "kura_secret_perm_notice_99"
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	defer pw.Close()
	s := &acpSession{
		workDir:    canon,
		internet:   InternetOff,
		secrets:    []string{secret},
		events:     newEventStream(8),
		toolNames:  make(map[string]string),
		toolStarts: make(map[string]time.Time),
		toolCalls:  make(map[string]acpToolCall),
	}
	s.rpc = newRPCClient(pw, true, s.onNotify, s.onRequest)
	readReply := func() string {
		t.Helper()
		br := bufio.NewReader(pr)
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read reply: %v", err)
		}
		return line
	}

	// 1. tool_call supplies kind/rawInput inside workDir; request_permission omits them -> allow_once.
	s.onNotify("session/update", []byte(`{"update":{"sessionUpdate":"tool_call","toolCallId":"tc-in","name":"read_file","kind":"read","rawInput":{"Path":`+mustJSON(insideFile)+`}}}`))
	s.onRequest(json.RawMessage(`1`), "session/request_permission", []byte(`{"toolCall":{"toolCallId":"tc-in"},"options":[{"optionId":"a1","kind":"allow_once"},{"optionId":"d1","kind":"reject_once"}]}`))
	if rep := readReply(); !strings.Contains(rep, `"optionId":"a1"`) {
		t.Fatalf("expected allow_once from merged ToolCallUpdate, got %s", rep)
	}

	// 2. Updated outside rawInput overrides cached inside rawInput -> reject_once + redacted notice.
	s.onRequest(json.RawMessage(`2`), "session/request_permission", []byte(`{"toolCall":{"toolCallId":"tc-in","rawInput":{"Path":`+mustJSON(outsideFile+"-"+secret)+`}},"options":[{"optionId":"a1","kind":"allow_once"},{"optionId":"d1","kind":"reject_once"}]}`))
	if rep := readReply(); !strings.Contains(rep, `"optionId":"d1"`) {
		t.Fatalf("expected reject_once for overridden outside path, got %s", rep)
	}

	// 3. Stopping short-circuits to cancelled without emitting a refusal notice.
	s.stopping.Store(true)
	s.onRequest(json.RawMessage(`3`), "session/request_permission", []byte(`{"toolCall":{"toolCallId":"tc-in","rawInput":{"Path":`+mustJSON(outsideFile)+`}},"options":[{"optionId":"a1","kind":"allow_once"},{"optionId":"d1","kind":"reject_once"}]}`))
	if rep := readReply(); !strings.Contains(rep, `"outcome":"cancelled"`) {
		t.Fatalf("expected cancelled when stopping, got %s", rep)
	}

	s.events.close()
	var notices []Event
	for ev := range s.events.events() {
		if ev.Kind == Notice {
			notices = append(notices, ev)
		}
	}
	if len(notices) != 1 || notices[0].Title != PermissionRefusedTitle || !notices[0].Failed ||
		strings.Contains(notices[0].Body, secret) || !strings.Contains(notices[0].Body, "[redacted]") {
		t.Fatalf("expected 1 redacted Permission refused notice, got %+v", notices)
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

package program

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClaudeCheck(t *testing.T) {
	if !platformSupported {
		st, err := (&ClaudeCLI{}).Check(context.Background())
		if err != nil || st.SignedIn || st.Version != "" {
			t.Fatalf("unexpected Windows status: %+v err=%v", st, err)
		}
		return
	}

	withoutWallIfUnavailable(t)
	ctx := WithWallProbe(context.Background(), okTestSandboxProbe())
	c := &ClaudeCLI{Binary: os.Args[0], extraEnv: []string{"KURA_TEST_FAKE_PROGRAM=claude-ok"}}
	st, err := c.Check(ctx)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if st.Version != "2.1.358 (Claude Code)" || !st.SignedIn || st.Detail != "" {
		t.Fatalf("unexpected status: %+v", st)
	}

	c.extraEnv = []string{"KURA_TEST_FAKE_PROGRAM=claude-signedout"}
	st, err = c.Check(ctx)
	if err != nil {
		t.Fatalf("Check signed out: %v", err)
	}
	if st.SignedIn || st.Detail == "" {
		t.Fatalf("expected signed out status, got %+v", st)
	}

	st, err = (&ClaudeCLI{Binary: filepath.Join(t.TempDir(), "missing-claude")}).Check(ctx)
	if err != nil || st.Version != "" {
		t.Fatalf("expected missing status without error, got %+v err=%v", st, err)
	}
}

func TestClaudeOAuthTokenForwardedAndRedacted(t *testing.T) {
	const tok = "sk-ant-oat01-example-secret-token"
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", tok)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api03-should-not-forward")

	env := claudeEnv(nil, "kura_key_123456", nil, nil)
	if !slices.Contains(env, "CLAUDE_CODE_OAUTH_TOKEN="+tok) {
		t.Fatalf("expected CLAUDE_CODE_OAUTH_TOKEN forwarded in claudeEnv")
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "ANTHROPIC_API_KEY=") {
			t.Fatalf("ANTHROPIC_API_KEY must not be forwarded")
		}
	}
	secrets := claudeSecrets(Spec{Key: "kura_key_123456"}, nil)
	if !slices.Contains(secrets, tok) {
		t.Fatalf("expected CLAUDE_CODE_OAUTH_TOKEN in claudeSecrets")
	}
	if got := redactSecrets("token="+tok, secrets); strings.Contains(got, tok) || !strings.Contains(got, "[redacted]") {
		t.Fatalf("expected oauth token redacted, got %q", got)
	}
}

func TestClaudeSessionIsolationAndTwoTurns(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	dir := t.TempDir()
	jobDir := t.TempDir()
	recFile := filepath.Join(dir, "rec.json")
	secret := "kura_secret_claude_test"
	t.Setenv("KURA_RUNNER_TOKEN", "must-not-leak")

	c := &ClaudeCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:          dir,
		JobDir:       jobDir,
		Model:        "claude-test",
		Effort:       "high",
		Resume:       "resume-id",
		Instructions: "stay safe",
		Prompt:       "first prompt",
		MCPURL:       "http://127.0.0.1:9999/mcp",
		Key:          secret,
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=claude-stream",
			"KURA_TEST_RECORD=" + recFile,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	var events []Event
	sentSecond := false
	for ev := range sess.Events() {
		events = append(events, ev)
		if ev.Kind == Turn && !sentSecond {
			sentSecond = true
			if sess.ID() != "sess-fake-1" {
				t.Fatalf("ID() = %q, want sess-fake-1", sess.ID())
			}
			// Sending right as turn 1 finishes must report now=false and arrive in turn 2.
			now, err := sess.Send(context.Background(), "second prompt")
			if err != nil || now {
				t.Fatalf("Send: now=%v err=%v, want false, nil", now, err)
			}
			if err := sess.Finish(context.Background()); err != nil {
				t.Fatalf("Finish: %v", err)
			}
		}
	}

	res := sess.Wait()
	if res.Outcome != Done {
		t.Fatalf("Outcome = %q (%s), want done", res.Outcome, res.Detail)
	}
	if len(res.Usage) != 1 || res.Usage[0].Input != 6 || res.Usage[0].CacheWrite != 7 || res.Usage[0].CacheRead != 30 || res.Usage[0].Output != 10 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}
	sawSecond := false
	for _, ev := range events {
		if ev.Kind == Text && strings.Contains(ev.Body, "GOT:second prompt") {
			sawSecond = true
		}
	}
	if !sawSecond {
		t.Fatalf("second message did not arrive: %+v", events)
	}

	rawRec, err := os.ReadFile(recFile)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	var rec fakeRecord
	if err := json.Unmarshal(rawRec, &rec); err != nil {
		t.Fatalf("unmarshal record: %v", err)
	}
	for _, flag := range []string{"--setting-sources", "--strict-mcp-config", "--mcp-config", "--settings", "--permission-prompts", "--disallowedTools", "--append-system-prompt-file"} {
		if !slices.Contains(rec.Args, flag) {
			t.Fatalf("missing flag %s in args %v", flag, rec.Args)
		}
	}
	if slices.Contains(rec.Args, "--bare") {
		t.Fatalf("--bare must not be passed: %v", rec.Args)
	}
	if strings.Contains(strings.Join(rec.Args, " "), secret) {
		t.Fatalf("secret leaked into argv")
	}
	if strings.Contains(strings.Join(rec.Env, "\n"), "must-not-leak") {
		t.Fatalf("runner token leaked into child env")
	}
	for _, kv := range []string{"ENABLE_CLAUDEAI_MCP_SERVERS=false", "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "KURA_API_KEY=" + secret} {
		if !slices.Contains(rec.Env, kv) {
			t.Fatalf("missing env %q", kv)
		}
	}
	mcpFile := rec.Files["--mcp-config"]
	if !strings.HasPrefix(mcpFile, "0600:") || !strings.Contains(mcpFile, "${KURA_API_KEY}") || strings.Contains(mcpFile, secret) {
		t.Fatalf("bad mcp.json: %q", mcpFile)
	}
	settingsFile := rec.Files["--settings"]
	for _, want := range []string{"0600:", `"disableAllHooks":true`, `"disableClaudeAiConnectors":true`, `"autoMemoryEnabled":false`, `"blockWritesOutsideWorkingDirectories":true`, `"failIfUnavailable":true`, `"sessionUrl":false`, `"allowedDomains":["127.0.0.1"]`} {
		if !strings.Contains(settingsFile, want) {
			t.Fatalf("settings.json missing %q: %s", want, settingsFile)
		}
	}
	if strings.Contains(settingsFile, `"allowLocalBinding":true`) {
		t.Fatalf("allowLocalBinding must stay off when Internet=off: %s", settingsFile)
	}
	if !strings.Contains(strings.Join(rec.Args, " "), "AskUserQuestion,WebSearch,WebFetch") {
		t.Fatalf("WebSearch and WebFetch must be disallowed when Internet=off: %v", rec.Args)
	}
	if !strings.Contains(rec.Files["--append-system-prompt-file"], "stay safe") {
		t.Fatalf("missing instructions file: %q", rec.Files["--append-system-prompt-file"])
	}
}

func TestClaudeInternetModesAndBrokenMCP(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	docKey := "ctx7_secret_claude_12345"

	// docs: WebSearch allowed, WebFetch disallowed, external MCP enabled, Bash sandbox closed.
	docsDir := t.TempDir()
	recDocsFile := filepath.Join(docsDir, "rec-docs.json")
	c := &ClaudeCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:        docsDir,
		JobDir:     t.TempDir(),
		Prompt:     "hi",
		MCPURL:     "http://127.0.0.1:9999/mcp",
		Key:        "kura_secret_docs",
		Internet:   InternetDocs,
		MCPServers: []MCPServer{{Name: "context7", URL: "https://mcp.context7.com/mcp", Key: docKey}},
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=claude-stream",
			"KURA_TEST_MODE=eof-no-result",
			"KURA_TEST_RECORD=" + recDocsFile,
		},
	})
	if err != nil {
		t.Fatalf("Start docs: %v", err)
	}
	for range sess.Events() {
	}
	_ = sess.Wait()
	rawDocs, err := os.ReadFile(recDocsFile)
	if err != nil {
		t.Fatalf("read docs record: %v", err)
	}
	var recDocs fakeRecord
	if err := json.Unmarshal(rawDocs, &recDocs); err != nil {
		t.Fatalf("unmarshal docs record: %v", err)
	}
	docsArgs := strings.Join(recDocs.Args, " ")
	if !strings.Contains(docsArgs, "WebFetch") || strings.Contains(docsArgs, "WebSearch") {
		t.Fatalf("docs must disallow WebFetch and not WebSearch: %v", recDocs.Args)
	}
	for _, want := range []string{`"WebSearch"`, `"mcp__context7"`} {
		if !strings.Contains(recDocs.Files["--settings"], want) {
			t.Fatalf("missing %s in docs permissions.allow: %s", want, recDocs.Files["--settings"])
		}
	}
	if strings.Contains(recDocs.Files["--settings"], `"WebFetch"`) || strings.Contains(recDocs.Files["--settings"], `"allowLocalBinding":true`) {
		t.Fatalf("docs must not allow WebFetch or open Bash sandbox: %s", recDocs.Files["--settings"])
	}

	// read: WebSearch and WebFetch allowed, Bash sandbox stays closed, external MCP via env var.
	readDir := t.TempDir()
	recReadFile := filepath.Join(readDir, "rec-read.json")
	sess, err = c.Start(context.Background(), Spec{
		Dir:        readDir,
		JobDir:     t.TempDir(),
		Prompt:     "hi",
		MCPURL:     "http://127.0.0.1:9999/mcp",
		Key:        "kura_secret_read",
		Internet:   InternetRead,
		MCPServers: []MCPServer{{Name: "context7", URL: "https://mcp.context7.com/mcp", Key: docKey}},
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=claude-stream",
			"KURA_TEST_MODE=broken-doc-mcp",
			"KURA_TEST_RECORD=" + recReadFile,
		},
	})
	if err != nil {
		t.Fatalf("Start read: %v", err)
	}
	sawFailedNotice := false
	for ev := range sess.Events() {
		if ev.Kind == Notice && strings.Contains(ev.Title, "context7") && ev.Failed {
			sawFailedNotice = true
		}
	}
	res := sess.Wait()
	if res.Outcome != Done {
		t.Fatalf("broken doc MCP server must not stop job: outcome=%q detail=%q", res.Outcome, res.Detail)
	}
	if !sawFailedNotice {
		t.Fatalf("expected notice event for failed context7 MCP server")
	}
	rawRead, err := os.ReadFile(recReadFile)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	var recRead fakeRecord
	if err := json.Unmarshal(rawRead, &recRead); err != nil {
		t.Fatalf("unmarshal record: %v", err)
	}
	if strings.Contains(strings.Join(recRead.Args, " "), "WebSearch") || strings.Contains(strings.Join(recRead.Args, " "), "WebFetch") {
		t.Fatalf("WebSearch and WebFetch must stay allowed when Internet=read: %v", recRead.Args)
	}
	if strings.Contains(strings.Join(recRead.Args, " "), docKey) {
		t.Fatalf("external MCP key leaked into argv")
	}
	if !slices.Contains(recRead.Env, "KURA_MCP_KEY_CONTEXT7="+docKey) || !slices.Contains(recRead.Env, "MCP_TIMEOUT=10000") {
		t.Fatalf("missing external MCP key or MCP_TIMEOUT in env")
	}
	mcpFile := recRead.Files["--mcp-config"]
	if !strings.Contains(mcpFile, "${KURA_MCP_KEY_CONTEXT7}") || strings.Contains(mcpFile, docKey) {
		t.Fatalf("bad external MCP config in mcp.json: %q", mcpFile)
	}
	if !strings.Contains(recRead.Files["--settings"], `"mcp__context7"`) || !strings.Contains(recRead.Files["--settings"], `"WebSearch"`) || !strings.Contains(recRead.Files["--settings"], `"WebFetch"`) {
		t.Fatalf("missing mcp__context7/WebSearch/WebFetch permission allow: %s", recRead.Files["--settings"])
	}
	if strings.Contains(recRead.Files["--settings"], `"allowLocalBinding":true`) {
		t.Fatalf("Bash sandbox must stay closed when Internet=read: %s", recRead.Files["--settings"])
	}

	// open: allowLocalBinding and wildcard allowedDomains enabled.
	openDir := t.TempDir()
	recFile := filepath.Join(openDir, "rec-open.json")
	sess, err = c.Start(context.Background(), Spec{
		Dir:      openDir,
		JobDir:   t.TempDir(),
		Prompt:   "hi",
		Internet: InternetOpen,
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=claude-stream",
			"KURA_TEST_MODE=eof-no-result",
			"KURA_TEST_RECORD=" + recFile,
		},
	})
	if err != nil {
		t.Fatalf("Start open: %v", err)
	}
	for range sess.Events() {
	}
	_ = sess.Wait()
	rawRec, err := os.ReadFile(recFile)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	var rec fakeRecord
	if err := json.Unmarshal(rawRec, &rec); err != nil {
		t.Fatalf("unmarshal record: %v", err)
	}
	if strings.Contains(strings.Join(rec.Args, " "), "WebFetch") || strings.Contains(strings.Join(rec.Args, " "), "WebSearch") {
		t.Fatalf("WebFetch and WebSearch must stay enabled when Internet=open: %v", rec.Args)
	}
	if !strings.Contains(rec.Files["--settings"], `"allowLocalBinding":true`) || !strings.Contains(rec.Files["--settings"], `"WebSearch"`) || !strings.Contains(rec.Files["--settings"], `"WebFetch"`) {
		t.Fatalf("expected allowLocalBinding=true and WebSearch/WebFetch allowed when Internet=open: %s", rec.Files["--settings"])
	}
}

func TestClaudeOutcomes(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	cases := []struct {
		name      string
		mode      string
		maxLine   int
		want      Outcome
		wantUntil time.Time
		crashSend bool
	}{
		{name: "signed_out", mode: "signedout", want: SignedOut},
		{name: "limit", mode: "limit", want: Limit, wantUntil: time.Unix(1798761600, 0)},
		{name: "eof_no_result", mode: "eof-no-result", want: Failed},
		{name: "long_line", mode: "longline", maxLine: 1024, want: Failed},
		{name: "crash_usage", mode: "crash-usage", want: Failed, crashSend: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &ClaudeCLI{Binary: os.Args[0], MaxLineBytes: tc.maxLine}
			sess, err := c.Start(context.Background(), Spec{
				Dir:    t.TempDir(),
				JobDir: t.TempDir(),
				Prompt: "hi",
				Env: []string{
					"KURA_TEST_FAKE_PROGRAM=claude-stream",
					"KURA_TEST_MODE=" + tc.mode,
				},
			})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			sent := false
			for ev := range sess.Events() {
				if tc.crashSend && ev.Kind == Turn && !sent {
					sent = true
					_, _ = sess.Send(context.Background(), "turn-2")
				}
			}
			res := sess.Wait()
			if res.Outcome != tc.want {
				t.Fatalf("Outcome = %q (%s), want %q", res.Outcome, res.Detail, tc.want)
			}
			if !tc.wantUntil.IsZero() && !res.Until.Equal(tc.wantUntil) {
				t.Fatalf("Until = %v, want %v", res.Until, tc.wantUntil)
			}
			if tc.mode == "crash-usage" {
				if len(res.Usage) != 2 || res.Usage[0].Model != "claude-helper" || !res.Usage[0].Helper || res.Usage[1].Model != "claude-test" || res.Usage[1].Output != 40 {
					t.Fatalf("unexpected merged crash usage: %+v", res.Usage)
				}
			}
		})
	}
}

func TestClaudeStopStubborn(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	c := &ClaudeCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:    t.TempDir(),
		JobDir: t.TempDir(),
		Prompt: "hi",
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=claude-stream",
			"KURA_TEST_MODE=hang",
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	for ev := range sess.Events() {
		if ev.Kind == Text {
			sess.Stop(50 * time.Millisecond)
		}
	}
	res := sess.Wait()
	if res.Outcome != Stopped {
		t.Fatalf("Outcome = %q, want stopped", res.Outcome)
	}
}

func TestClaudeFinishBoundsLingeringProcessKeepsDone(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	c := &ClaudeCLI{Binary: os.Args[0], finishGrace: 50 * time.Millisecond}
	sess, err := c.Start(context.Background(), Spec{
		Dir:    t.TempDir(),
		JobDir: t.TempDir(),
		Prompt: "hi",
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=claude-stream",
			"KURA_TEST_MODE=linger-after-turn",
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	for ev := range sess.Events() {
		if ev.Kind == Turn {
			if err := sess.Finish(context.Background()); err != nil {
				t.Fatalf("Finish: %v", err)
			}
		}
	}
	res := sess.Wait()
	if res.Outcome != Done {
		t.Fatalf("Outcome = %q (%s), want done", res.Outcome, res.Detail)
	}
}

func TestClaudeCompactBoundaryNotice(t *testing.T) {
	s := &claudeSession{
		events: newEventStream(4),
	}
	if err := s.handleLine([]byte(`{"type":"system","subtype":"compact_boundary","session_id":"s1"}`)); err != nil {
		t.Fatalf("handleLine: %v", err)
	}
	select {
	case ev := <-s.events.events():
		if ev.Kind != Notice || ev.Title != "Context compacted" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	default:
		t.Fatal("expected Context compacted Notice event")
	}
}

func TestClaudeReplayReportsEverythingButThePrompt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replays []string
		want    []string
	}{
		{"prompt, then a message", []string{"the prompt", "mid-turn note"}, []string{"mid-turn note"}},
		{"another notice before, the message joined to the prompt", []string{"command stopped", "the prompt\\nearly note"}, []string{"command stopped", "\nearly note"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &claudeSession{events: newEventStream(4), prompt: "the prompt"}
			for _, text := range tc.replays {
				if err := s.handleLine([]byte(`{"type":"user","isReplay":true,"message":{"content":"` + text + `"}}`)); err != nil {
					t.Fatal(err)
				}
			}
			s.events.close()
			var got []string
			for ev := range s.events.events() {
				if ev.Kind != InputRead {
					t.Fatalf("unexpected event %+v", ev)
				}
				got = append(got, ev.Body)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClaudeToolInputCompactedAndRedacted(t *testing.T) {
	secret := "kura_secret_mcp_input_12345"
	s := &claudeSession{
		events:           newEventStream(8),
		secrets:          []string{secret},
		toolNames:        make(map[string]string),
		toolStarts:       make(map[string]time.Time),
		lastModelUsage:   make(map[usageKey]Usage),
		pendingAssistant: make(map[string]Usage),
	}
	line := `{"type":"assistant","message":{"id":"m1","content":[` +
		`{"type":"tool_use","id":"t1","name":"mcp__kura__create_task_comment","input":{"task_id":"KUR-145","body":"token ` + secret + `"}},` +
		`{"type":"tool_use","id":"t2","name":"ToolSearch","input":{ "query": "select:mcp__kura__get_task" }},` +
		`{"type":"tool_use","id":"t3","name":"mcp__kura__whoami","input":{}},` +
		`{"type":"tool_use","id":"t4","name":"mcp__kura__update_task","input":{"description":"` + strings.Repeat("a", defaultBodyBytes+200) + `"}}` +
		`]}}`
	if err := s.handleLine([]byte(line)); err != nil {
		t.Fatalf("handleLine: %v", err)
	}
	s.events.close()
	var got []Event
	for ev := range s.events.events() {
		got = append(got, ev)
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 tool events, got %d: %+v", len(got), got)
	}
	if got[0].Kind != Tool || got[0].Title != "mcp__kura__create_task_comment" {
		t.Fatalf("unexpected tool 0: %+v", got[0])
	}
	if strings.Contains(got[0].Body, secret) || !strings.Contains(got[0].Body, "[redacted]") || !strings.Contains(got[0].Body, `"task_id":"KUR-145"`) {
		t.Fatalf("unexpected redacted compact input for tool 0: %q", got[0].Body)
	}
	if got[1].Title != "ToolSearch" || got[1].Body != `{"query":"select:mcp__kura__get_task"}` {
		t.Fatalf("unexpected compact input for tool 1: %+v", got[1])
	}
	if got[2].Body != "" {
		t.Fatalf("expected empty body for empty input object, got %q", got[2].Body)
	}
	if len(got[3].Body) > defaultBodyBytes {
		t.Fatalf("expected truncated input <= %d bytes, got %d", defaultBodyBytes, len(got[3].Body))
	}
}

func newTestClaudeSession(resumed bool, defaultModel string, resumeModelUsage ...Usage) *claudeSession {
	last := make(map[usageKey]Usage)
	hasBaseline := false
	if resumed {
		for _, u := range resumeModelUsage {
			if u.Model == "" || !usageNonZero(u) {
				continue
			}
			k := usageKey{model: u.Model}
			cur := last[k]
			cur.Model = u.Model
			cur.Input += u.Input
			cur.CacheWrite += u.CacheWrite
			cur.CacheRead += u.CacheRead
			cur.Output += u.Output
			last[k] = cur
			hasBaseline = true
		}
	}
	return &claudeSession{
		events:           newEventStream(16),
		toolNames:        make(map[string]string),
		toolStarts:       make(map[string]time.Time),
		resumed:          resumed,
		hasModelBaseline: hasBaseline,
		defaultModel:     defaultModel,
		lastModelUsage:   last,
		accumulatedUsage: make(map[usageKey]Usage),
		pendingAssistant: make(map[string]Usage),
	}
}

func sumUsage(list []Usage) Usage {
	var total Usage
	for _, u := range list {
		total.Input += u.Input
		total.CacheWrite += u.CacheWrite
		total.CacheRead += u.CacheRead
		total.Output += u.Output
	}
	return total
}

func TestClaudeThreeResumedJobsInOneChat(t *testing.T) {
	// Job 1 (fresh): modelUsage starts at 0 and equals turn 1.
	j1 := newTestClaudeSession(false, "claude-main")
	mustHandle := func(s *claudeSession, line string) {
		t.Helper()
		if err := s.handleLine([]byte(line)); err != nil {
			t.Fatalf("handleLine: %v", err)
		}
	}
	mustHandle(j1, `{"type":"assistant","session_id":"s1","message":{"id":"m1","model":"claude-main","content":[],"usage":{"input_tokens":100,"cache_creation_input_tokens":20,"cache_read_input_tokens":500,"output_tokens":1}}}`)
	// Duplicate message ID (parallel content block) must be counted once.
	mustHandle(j1, `{"type":"assistant","session_id":"s1","message":{"id":"m1","model":"claude-main","content":[],"usage":{"input_tokens":100,"cache_creation_input_tokens":20,"cache_read_input_tokens":500,"output_tokens":1}}}`)
	mustHandle(j1, `{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":100,"cache_creation_input_tokens":20,"cache_read_input_tokens":500,"output_tokens":40},"modelUsage":{"claude-main":{"inputTokens":100,"cacheCreationInputTokens":20,"cacheReadInputTokens":500,"outputTokens":40}}}`)
	u1 := j1.UsageSnapshot()
	if got := sumUsage(u1); got != (Usage{Input: 100, CacheWrite: 20, CacheRead: 500, Output: 40}) {
		t.Fatalf("job 1 usage = %+v, want {100 20 500 40}", got)
	}

	// Job 2 (resumed with saved baseline from job 1): runs a haiku subagent whose final
	// text-only response is omitted from streamed assistant messages and whose output_tokens
	// in modelUsage exceeds the message_start placeholder.
	j2 := newTestClaudeSession(true, "claude-main", j1.LastModelUsage()...)
	mustHandle(j2, `{"type":"assistant","session_id":"s1","message":{"id":"m2","model":"claude-main","content":[],"usage":{"input_tokens":150,"cache_creation_input_tokens":30,"cache_read_input_tokens":700,"output_tokens":1}}}`)
	mustHandle(j2, `{"type":"assistant","session_id":"s1","parent_tool_use_id":"tu-1","message":{"id":"h2","model":"claude-haiku","content":[],"usage":{"input_tokens":40,"cache_creation_input_tokens":5,"cache_read_input_tokens":60,"output_tokens":2}}}`)
	mustHandle(j2, `{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":150,"cache_creation_input_tokens":30,"cache_read_input_tokens":700,"output_tokens":50},"modelUsage":{"claude-main":{"inputTokens":250,"cacheCreationInputTokens":50,"cacheReadInputTokens":1200,"outputTokens":90},"claude-haiku":{"inputTokens":90,"cacheCreationInputTokens":10,"cacheReadInputTokens":120,"outputTokens":25}}}`)
	u2 := j2.UsageSnapshot()
	want2 := []Usage{
		{Model: "claude-haiku", Helper: true, Input: 90, CacheWrite: 10, CacheRead: 120, Output: 25},
		{Model: "claude-main", Helper: false, Input: 150, CacheWrite: 30, CacheRead: 700, Output: 50},
	}
	if !slices.Equal(u2, want2) {
		t.Fatalf("job 2 usage = %+v, want %+v", u2, want2)
	}

	// Job 3 (resumed with saved baseline from job 2, two turns in one process):
	// haiku does not run again, so its saved baseline produces zero delta.
	j3 := newTestClaudeSession(true, "claude-main", j2.LastModelUsage()...)
	mustHandle(j3, `{"type":"assistant","session_id":"s1","message":{"id":"m3","model":"claude-main","content":[],"usage":{"input_tokens":200,"cache_creation_input_tokens":10,"cache_read_input_tokens":900,"output_tokens":1}}}`)
	mustHandle(j3, `{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":200,"cache_creation_input_tokens":10,"cache_read_input_tokens":900,"output_tokens":60},"modelUsage":{"claude-main":{"inputTokens":450,"cacheCreationInputTokens":60,"cacheReadInputTokens":2100,"outputTokens":150},"claude-haiku":{"inputTokens":90,"cacheCreationInputTokens":10,"cacheReadInputTokens":120,"outputTokens":25}}}`)
	mustHandle(j3, `{"type":"assistant","session_id":"s1","message":{"id":"m4","model":"claude-main","content":[],"usage":{"input_tokens":80,"cache_creation_input_tokens":5,"cache_read_input_tokens":1000,"output_tokens":1}}}`)
	mustHandle(j3, `{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":80,"cache_creation_input_tokens":5,"cache_read_input_tokens":1000,"output_tokens":30},"modelUsage":{"claude-main":{"inputTokens":530,"cacheCreationInputTokens":65,"cacheReadInputTokens":3100,"outputTokens":180},"claude-haiku":{"inputTokens":90,"cacheCreationInputTokens":10,"cacheReadInputTokens":120,"outputTokens":25}}}`)
	u3 := j3.UsageSnapshot()
	if got := sumUsage(u3); got != (Usage{Input: 280, CacheWrite: 15, CacheRead: 1900, Output: 90}) {
		t.Fatalf("job 3 usage = %+v, want {280 15 1900 90}", got)
	}

	total := sumUsage(append(append(slices.Clone(u1), u2...), u3...))
	wantTotal := Usage{Input: 620, CacheWrite: 75, CacheRead: 3220, Output: 205}
	if total != wantTotal {
		t.Fatalf("sum of 3 jobs = %+v, want session total %+v", total, wantTotal)
	}
}

func TestClaudeSubagentLiveThenResultNotDoubled(t *testing.T) {
	mustHandle := func(s *claudeSession, line string) {
		t.Helper()
		if err := s.handleLine([]byte(line)); err != nil {
			t.Fatalf("handleLine: %v", err)
		}
	}
	assertMonotonic := func(before, after []Usage) {
		t.Helper()
		bm := make(map[usageKey]Usage, len(before))
		for _, u := range before {
			bm[usageKey{model: u.Model, helper: u.Helper}] = u
		}
		am := make(map[usageKey]Usage, len(after))
		for _, u := range after {
			am[usageKey{model: u.Model, helper: u.Helper}] = u
		}
		for k, b := range bm {
			a, ok := am[k]
			if !ok {
				t.Fatalf("key %+v disappeared after result (before=%+v after=%+v)", k, before, after)
			}
			if a.Input < b.Input || a.CacheWrite < b.CacheWrite || a.CacheRead < b.CacheRead || a.Output < b.Output {
				t.Fatalf("key %+v decreased after result: before=%+v after=%+v", k, b, a)
			}
		}
	}

	t.Run("fresh same model and separate helper model", func(t *testing.T) {
		s := newTestClaudeSession(false, "claude-main")
		mustHandle(s, `{"type":"assistant","session_id":"s1","message":{"id":"m1","model":"claude-main","content":[],"usage":{"input_tokens":100,"cache_creation_input_tokens":10,"cache_read_input_tokens":200,"output_tokens":1}}}`)
		mustHandle(s, `{"type":"assistant","session_id":"s1","parent_tool_use_id":"tu-1","message":{"id":"h1","model":"claude-main","content":[],"usage":{"input_tokens":50,"cache_creation_input_tokens":5,"cache_read_input_tokens":80,"output_tokens":1}}}`)
		mustHandle(s, `{"type":"assistant","session_id":"s1","parent_tool_use_id":"tu-2","message":{"id":"h2","model":"claude-haiku","content":[],"usage":{"input_tokens":40,"cache_creation_input_tokens":0,"cache_read_input_tokens":60,"output_tokens":2}}}`)
		live := s.UsageSnapshot()
		mustHandle(s, `{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":100,"cache_creation_input_tokens":10,"cache_read_input_tokens":200,"output_tokens":40},"modelUsage":{"claude-main":{"inputTokens":150,"cacheCreationInputTokens":15,"cacheReadInputTokens":280,"outputTokens":70},"claude-haiku":{"inputTokens":40,"cacheCreationInputTokens":0,"cacheReadInputTokens":60,"outputTokens":20}}}`)
		final := s.UsageSnapshot()
		assertMonotonic(live, final)
		want := []Usage{
			{Model: "claude-haiku", Helper: true, Input: 40, CacheRead: 60, Output: 20},
			{Model: "claude-main", Helper: false, Input: 100, CacheWrite: 10, CacheRead: 200, Output: 40},
			{Model: "claude-main", Helper: true, Input: 50, CacheWrite: 5, CacheRead: 80, Output: 30},
		}
		if !slices.Equal(final, want) {
			t.Fatalf("final = %+v, want %+v", final, want)
		}
	})

	t.Run("resumed with saved baseline captures unstreamed subagent usage and stays monotonic", func(t *testing.T) {
		s := newTestClaudeSession(true, "claude-main",
			Usage{Model: "claude-main", Input: 2000000, Output: 300000},
			Usage{Model: "claude-haiku", Input: 500000, Output: 20000},
		)
		mustHandle(s, `{"type":"assistant","session_id":"s1","message":{"id":"m1","model":"claude-main","content":[],"usage":{"input_tokens":100,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":1}}}`)
		mustHandle(s, `{"type":"assistant","session_id":"s1","parent_tool_use_id":"tu-1","message":{"id":"h1","model":"claude-haiku","content":[],"usage":{"input_tokens":40,"cache_creation_input_tokens":0,"cache_read_input_tokens":10,"output_tokens":2}}}`)
		mustHandle(s, `{"type":"assistant","session_id":"s1","parent_tool_use_id":"tu-2","message":{"id":"hm1","model":"claude-main","content":[],"usage":{"input_tokens":20,"cache_creation_input_tokens":0,"cache_read_input_tokens":5,"output_tokens":1}}}`)
		live1 := s.UsageSnapshot()
		// Both subagents had extra unstreamed text-only usage (haiku +50 in / +15 cache / +18 out;
		// same-model subagent +30 in / +10 cache / +19 out) beyond the streamed assistant messages.
		mustHandle(s, `{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":100,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":30},"modelUsage":{"claude-main":{"inputTokens":2000150,"cacheReadInputTokens":15,"outputTokens":300050},"claude-haiku":{"inputTokens":500090,"cacheReadInputTokens":25,"outputTokens":20020}}}`)
		after1 := s.UsageSnapshot()
		assertMonotonic(live1, after1)
		want1 := []Usage{
			{Model: "claude-haiku", Helper: true, Input: 90, CacheRead: 25, Output: 20},
			{Model: "claude-main", Helper: false, Input: 100, Output: 30},
			{Model: "claude-main", Helper: true, Input: 50, CacheRead: 15, Output: 20},
		}
		if !slices.Equal(after1, want1) {
			t.Fatalf("after1 = %+v, want %+v", after1, want1)
		}

		// Turn 2: background haiku subagent finishes with no assistant message in turn 2.
		mustHandle(s, `{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":0,"output_tokens":0},"modelUsage":{"claude-main":{"inputTokens":2000150,"cacheReadInputTokens":15,"outputTokens":300050},"claude-haiku":{"inputTokens":500110,"cacheReadInputTokens":40,"outputTokens":20045}}}`)
		after2 := s.UsageSnapshot()
		assertMonotonic(after1, after2)
		want2 := []Usage{
			{Model: "claude-haiku", Helper: true, Input: 110, CacheRead: 40, Output: 45},
			{Model: "claude-main", Helper: false, Input: 100, Output: 30},
			{Model: "claude-main", Helper: true, Input: 50, CacheRead: 15, Output: 20},
		}
		if !slices.Equal(after2, want2) {
			t.Fatalf("after2 = %+v, want %+v", after2, want2)
		}
	})

	t.Run("resumed without saved baseline falls back to streamed subagent on turn 1 only", func(t *testing.T) {
		s := newTestClaudeSession(true, "claude-main")
		mustHandle(s, `{"type":"assistant","session_id":"s1","message":{"id":"m1","model":"claude-main","content":[],"usage":{"input_tokens":100,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":1}}}`)
		mustHandle(s, `{"type":"assistant","session_id":"s1","parent_tool_use_id":"tu-1","message":{"id":"h1","model":"claude-haiku","content":[],"usage":{"input_tokens":40,"cache_creation_input_tokens":0,"cache_read_input_tokens":10,"output_tokens":2}}}`)
		live1 := s.UsageSnapshot()
		mustHandle(s, `{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":100,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":30},"modelUsage":{"claude-main":{"inputTokens":2000100,"outputTokens":300030},"claude-haiku":{"inputTokens":500040,"cacheReadInputTokens":10,"outputTokens":20020}}}`)
		after1 := s.UsageSnapshot()
		assertMonotonic(live1, after1)
		want1 := []Usage{
			{Model: "claude-haiku", Helper: true, Input: 40, CacheRead: 10, Output: 2},
			{Model: "claude-main", Helper: false, Input: 100, Output: 30},
		}
		if !slices.Equal(after1, want1) {
			t.Fatalf("after1 = %+v, want %+v", after1, want1)
		}

		// Turn 2 uses the modelUsage baseline recorded on turn 1.
		mustHandle(s, `{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":0,"output_tokens":0},"modelUsage":{"claude-main":{"inputTokens":2000100,"outputTokens":300030},"claude-haiku":{"inputTokens":500060,"cacheReadInputTokens":25,"outputTokens":20045}}}`)
		after2 := s.UsageSnapshot()
		assertMonotonic(after1, after2)
		want2 := []Usage{
			{Model: "claude-haiku", Helper: true, Input: 60, CacheRead: 25, Output: 27},
			{Model: "claude-main", Helper: false, Input: 100, Output: 30},
		}
		if !slices.Equal(after2, want2) {
			t.Fatalf("after2 = %+v, want %+v", after2, want2)
		}
	})
}

func TestClaudeResumedZeroUsageAndReset(t *testing.T) {
	s := newTestClaudeSession(true, "claude-main")
	// Limit/error on resumed turn 1 before any model call: restored modelUsage must count as 0.
	if err := s.handleLine([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"error":"rate_limit","session_id":"s1","usage":{"input_tokens":0,"output_tokens":0},"modelUsage":{"claude-main":{"inputTokens":2000000,"outputTokens":50000}}}`)); err != nil {
		t.Fatal(err)
	}
	if got := s.UsageSnapshot(); len(got) != 0 {
		t.Fatalf("expected empty usage on zero-usage resumed error, got %+v", got)
	}
	// If a later turn sees counters reset (for example after /clear), keep earlier counts and add post-reset usage.
	if err := s.handleLine([]byte(`{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":30,"output_tokens":10},"modelUsage":{"claude-main":{"inputTokens":2000030,"outputTokens":50010}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.handleLine([]byte(`{"type":"result","subtype":"success","session_id":"s1","usage":{"input_tokens":15,"output_tokens":5},"modelUsage":{"claude-main":{"inputTokens":15,"outputTokens":5}}}`)); err != nil {
		t.Fatal(err)
	}
	if got := sumUsage(s.UsageSnapshot()); got != (Usage{Input: 45, Output: 15}) {
		t.Fatalf("after reset usage = %+v, want {45 0 0 15}", got)
	}
}

package program

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCodexCheck(t *testing.T) {
	if !platformSupported {
		st, err := (&CodexCLI{}).Check(context.Background())
		if err != nil || st.SignedIn || st.Version != "" {
			t.Fatalf("unexpected Windows status: %+v err=%v", st, err)
		}
		return
	}

	withoutWallIfUnavailable(t)
	ctx := WithWallProbe(context.Background(), okTestSandboxProbe())
	c := &CodexCLI{Binary: os.Args[0], extraEnv: []string{"KURA_TEST_FAKE_PROGRAM=codex-ok"}}
	st, err := c.Check(ctx)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if st.Version != "0.180.0" || !st.SignedIn || strings.Contains(st.Detail, "fake-account-secret") {
		t.Fatalf("unexpected status: %+v", st)
	}

	c.extraEnv = []string{"KURA_TEST_FAKE_PROGRAM=codex-signedout"}
	st, err = c.Check(ctx)
	if err != nil {
		t.Fatalf("Check signed out: %v", err)
	}
	if st.SignedIn || st.Detail == "" {
		t.Fatalf("expected signed out status, got %+v", st)
	}

	st, err = (&CodexCLI{Binary: filepath.Join(t.TempDir(), "missing-codex")}).Check(ctx)
	if err != nil || st.Version != "" {
		t.Fatalf("expected missing status without error, got %+v err=%v", st, err)
	}
}

func TestCodexIsolationSteerAndFailClosed(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	dir := t.TempDir()
	recFile := filepath.Join(dir, "rec.json")
	secret := "kura_secret_codex_test"
	t.Setenv("KURA_RUNNER_TOKEN", "must-not-leak")

	c := &CodexCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:          dir,
		Model:        "codex-model-1",
		Effort:       "medium",
		Instructions: "be brief",
		Prompt:       "start",
		MCPURL:       "http://127.0.0.1:9999/mcp",
		Key:          secret,
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=codex-app",
			"KURA_TEST_MODE=normal",
			"KURA_TEST_RECORD=" + recFile,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if sess.ID() != "thr-fake-1" {
		t.Fatalf("ID() = %q, want thr-fake-1", sess.ID())
	}

	steered := false
	var events []Event
	for ev := range sess.Events() {
		events = append(events, ev)
		if ev.Kind == Text && strings.Contains(ev.Body, "hello:start") && !steered {
			steered = true
			now, err := sess.Send(context.Background(), "nudge")
			if err != nil || !now {
				t.Fatalf("Send mid-turn: now=%v err=%v, want true, nil", now, err)
			}
		}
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
	// inputTokens=100 includes cached=60 and cacheWrite=10 -> Input must be 30.
	if len(res.Usage) != 1 || res.Usage[0].Model != "codex-model-2" || res.Usage[0].Input != 30 || res.Usage[0].CacheRead != 60 || res.Usage[0].CacheWrite != 10 || res.Usage[0].Output != 25 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}

	rawRec, err := os.ReadFile(recFile)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	var rec fakeRecord
	if err := json.Unmarshal(rawRec, &rec); err != nil {
		t.Fatalf("unmarshal record: %v", err)
	}
	if strings.Contains(strings.Join(rec.Args, " "), secret) {
		t.Fatalf("secret leaked into argv")
	}
	if strings.Contains(strings.Join(rec.Env, "\n"), "must-not-leak") {
		t.Fatalf("runner token leaked into child env")
	}
	if !slices.Contains(rec.Env, "KURA_API_KEY="+secret) {
		t.Fatalf("missing KURA_API_KEY in env")
	}
	joinedSeen := ""
	for _, m := range rec.Seen {
		joinedSeen += string(m) + "\n"
	}
	for _, want := range []string{
		`"other-one":{"enabled":false}`,
		`"other-two":{"enabled":false}`,
		`"default_tools_approval_mode":"approve"`,
		`"bearer_token_env_var":"KURA_API_KEY"`,
		`"exclude":["KURA_API_KEY"]`,
		`"approvalPolicy":"never"`,
		`"sandbox":"workspace-write"`,
		`"networkAccess":false`,
		`"network_access":false`,
		`"ephemeral":false`,
		`"decision":"decline"`,
		`"decision":"denied"`,
		`"answers":{}`,
		`"action":"decline"`,
		`"permissions":{}`,
	} {
		if !strings.Contains(joinedSeen, want) {
			t.Fatalf("missing %s in recorded RPC traffic:\n%s", want, joinedSeen)
		}
	}
	if strings.Count(joinedSeen, `"default_tools_approval_mode":"approve"`) != 1 {
		t.Fatalf("default_tools_approval_mode must be set for kura only:\n%s", joinedSeen)
	}
	if strings.Contains(joinedSeen, secret) {
		t.Fatalf("secret leaked into JSON-RPC traffic")
	}
}

func TestCodexInternetModesAndBrokenMCP(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	c := &CodexCLI{Binary: os.Args[0]}
	docKey := "ctx7_secret_codex_12345"

	// off: web_search disabled, shell network closed, external MCP omitted.
	offDir := t.TempDir()
	recOff := filepath.Join(offDir, "rec-off.json")
	sess, err := c.Start(context.Background(), Spec{
		Dir:        offDir,
		Prompt:     "go",
		Internet:   InternetOff,
		MCPServers: []MCPServer{{Name: "context7", URL: "https://mcp.context7.com/mcp", Key: docKey}},
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=codex-app",
			"KURA_TEST_MODE=exit-mid-turn",
			"KURA_TEST_RECORD=" + recOff,
		},
	})
	if err != nil {
		t.Fatalf("Start off: %v", err)
	}
	for range sess.Events() {
	}
	_ = sess.Wait()
	rawOff, err := os.ReadFile(recOff)
	if err != nil {
		t.Fatalf("read off record: %v", err)
	}
	sOff := string(rawOff)
	if !strings.Contains(sOff, `"web_search":"disabled"`) || !strings.Contains(sOff, `"network_access":false`) || !strings.Contains(sOff, `"networkAccess":false`) {
		t.Fatalf("expected disabled web_search and closed shell network for off:\n%s", sOff)
	}
	if strings.Contains(sOff, `"context7"`) || strings.Contains(sOff, docKey) {
		t.Fatalf("external MCP must be omitted when Internet=off:\n%s", sOff)
	}

	// docs: web_search cached (index only), shell network closed, external MCP enabled.
	docsDir := t.TempDir()
	recDocs := filepath.Join(docsDir, "rec-docs.json")
	sess, err = c.Start(context.Background(), Spec{
		Dir:        docsDir,
		Prompt:     "go",
		MCPURL:     "http://127.0.0.1:9999/mcp",
		Key:        "kura_codex_key",
		Internet:   InternetDocs,
		MCPServers: []MCPServer{{Name: "context7", URL: "https://mcp.context7.com/mcp", Key: docKey}},
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=codex-app",
			"KURA_TEST_MODE=exit-mid-turn",
			"KURA_TEST_RECORD=" + recDocs,
		},
	})
	if err != nil {
		t.Fatalf("Start docs: %v", err)
	}
	for range sess.Events() {
	}
	_ = sess.Wait()
	rawDocs, err := os.ReadFile(recDocs)
	if err != nil {
		t.Fatalf("read docs record: %v", err)
	}
	sDocs := string(rawDocs)
	for _, want := range []string{`"web_search":"cached"`, `"network_access":false`, `"networkAccess":false`, `"bearer_token_env_var":"KURA_MCP_KEY_CONTEXT7"`} {
		if !strings.Contains(sDocs, want) {
			t.Fatalf("missing %s in docs traffic:\n%s", want, sDocs)
		}
	}

	// read: web_search live, shell network closed, external MCP env var excluded from shell, broken server retried.
	readDir := t.TempDir()
	recRead := filepath.Join(readDir, "rec-read.json")
	sess, err = c.Start(context.Background(), Spec{
		Dir:        readDir,
		Prompt:     "go",
		MCPURL:     "http://127.0.0.1:9999/mcp",
		Key:        "kura_codex_key",
		Internet:   InternetRead,
		MCPServers: []MCPServer{{Name: "context7", URL: "https://mcp.context7.com/mcp", Key: docKey}},
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=codex-app",
			"KURA_TEST_MODE=broken-doc-mcp",
			"KURA_TEST_RECORD=" + recRead,
		},
	})
	if err != nil {
		t.Fatalf("Start read with broken MCP: %v", err)
	}
	sawSkipped := false
	for ev := range sess.Events() {
		if ev.Kind == Notice && strings.Contains(ev.Title, "External MCP servers skipped") {
			sawSkipped = true
		}
	}
	_ = sess.Wait()
	if !sawSkipped {
		t.Fatalf("expected notice event when broken MCP server triggered retry")
	}
	rawRead, err := os.ReadFile(recRead)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	sRead := string(rawRead)
	for _, want := range []string{`"web_search":"live"`, `"network_access":false`, `"networkAccess":false`, `"bearer_token_env_var":"KURA_MCP_KEY_CONTEXT7"`, `"required":false`, `"startup_timeout_sec":10`, `"KURA_MCP_KEY_CONTEXT7"`} {
		if !strings.Contains(sRead, want) {
			t.Fatalf("missing %s in read traffic:\n%s", want, sRead)
		}
	}
	if strings.Contains(sRead, docKey) {
		var rec fakeRecord
		if err := json.Unmarshal(rawRead, &rec); err == nil {
			for _, m := range rec.Seen {
				if strings.Contains(string(m), docKey) {
					t.Fatalf("external MCP key leaked into JSON-RPC traffic: %s", m)
				}
			}
		}
	}

	// open: web_search live and shell network open.
	openDir := t.TempDir()
	recFile := filepath.Join(openDir, "rec-open.json")
	sess, err = c.Start(context.Background(), Spec{
		Dir:      openDir,
		Prompt:   "go",
		Internet: InternetOpen,
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=codex-app",
			"KURA_TEST_MODE=exit-mid-turn",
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
	s := string(rawRec)
	if !strings.Contains(s, `"web_search":"live"`) || !strings.Contains(s, `"networkAccess":true`) || !strings.Contains(s, `"network_access":true`) {
		t.Fatalf("expected web_search=live and networkAccess=true when Internet=open:\n%s", s)
	}
}

func TestCodexSteerRaceFallsBackToTurnStart(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	c := &CodexCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:    t.TempDir(),
		Resume: "thr-resumed",
		Prompt: "first",
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=codex-app",
			"KURA_TEST_MODE=steer-race",
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if sess.ID() != "thr-resumed" {
		t.Fatalf("ID() = %q, want thr-resumed", sess.ID())
	}

	sent := false
	sawFallback := false
	for ev := range sess.Events() {
		if ev.Kind == Text && strings.Contains(ev.Body, "turn:first") && !sent {
			sent = true
			now, err := sess.Send(context.Background(), "late-message")
			if err != nil || now {
				t.Fatalf("Send race: now=%v err=%v, want false, nil", now, err)
			}
		}
		if ev.Kind == Text && strings.Contains(ev.Body, "turn:late-message") {
			sawFallback = true
		}
		if ev.Kind == Turn && sawFallback {
			if err := sess.Finish(context.Background()); err != nil {
				t.Fatalf("Finish: %v", err)
			}
		}
	}
	res := sess.Wait()
	if res.Outcome != Done || !sawFallback {
		t.Fatalf("Outcome=%q sawFallback=%v detail=%q", res.Outcome, sawFallback, res.Detail)
	}
}

func TestCodexOutcomes(t *testing.T) {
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
	}{
		{name: "signed_out_account", mode: "signed-out-acct", want: SignedOut},
		{name: "signed_out_turn", mode: "signed-out-turn", want: SignedOut},
		{name: "limit_turn", mode: "limit-turn", want: Limit, wantUntil: time.Unix(1798761600, 0)},
		{name: "long_line", mode: "longline", maxLine: 1024, want: Failed},
		{name: "exit_mid_turn", mode: "exit-mid-turn", want: Failed},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &CodexCLI{Binary: os.Args[0], MaxLineBytes: tc.maxLine}
			sess, err := c.Start(context.Background(), Spec{
				Dir:    t.TempDir(),
				Prompt: "go",
				Env: []string{
					"KURA_TEST_FAKE_PROGRAM=codex-app",
					"KURA_TEST_MODE=" + tc.mode,
				},
			})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			for ev := range sess.Events() {
				if ev.Kind == Turn {
					_ = sess.Finish(context.Background())
				}
			}
			res := sess.Wait()
			if res.Outcome != tc.want {
				t.Fatalf("Outcome = %q (%s), want %q", res.Outcome, res.Detail, tc.want)
			}
			if !tc.wantUntil.IsZero() && !res.Until.Equal(tc.wantUntil) {
				t.Fatalf("Until = %v, want %v", res.Until, tc.wantUntil)
			}
		})
	}
}

func TestCodexStopSendsInterruptAndKillsStubborn(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	withoutWallIfUnavailable(t)
	dir := t.TempDir()
	recFile := filepath.Join(dir, "rec.json")
	c := &CodexCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:    dir,
		Prompt: "go",
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=codex-app",
			"KURA_TEST_MODE=interrupt-hang",
			"KURA_TEST_RECORD=" + recFile,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	for ev := range sess.Events() {
		if ev.Kind == Tool {
			sess.Stop(80 * time.Millisecond)
		}
	}
	res := sess.Wait()
	if res.Outcome != Stopped {
		t.Fatalf("Outcome = %q, want stopped", res.Outcome)
	}
	b, err := os.ReadFile(recFile)
	if err != nil || !strings.Contains(string(b), `"turn/interrupt"`) {
		t.Fatalf("expected turn/interrupt in record: err=%v body=%s", err, string(b))
	}
}

func TestCodexContextCompactionNoticeDeduplicated(t *testing.T) {
	s := &codexSession{
		events: newEventStream(4),
	}
	s.onNotify("item/completed", []byte(`{"turnId":"t1","item":{"type":"contextCompaction","id":"c1"}}`))
	s.onNotify("thread/compacted", []byte(`{"threadId":"th1","turnId":"t1"}`))
	s.onNotify("thread/compacted", []byte(`{"threadId":"th1","turnId":"t2"}`))
	s.events.close()
	var got []Event
	for ev := range s.events.events() {
		got = append(got, ev)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 compacted notices (t1 deduplicated, t2 emitted), got %d: %+v", len(got), got)
	}
	for _, ev := range got {
		if ev.Kind != Notice || ev.Title != "Context compacted" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	}
}

func TestCodexToolInputCompactedAndRedacted(t *testing.T) {
	secret := "kura_secret_codex_input_67890"
	s := &codexSession{
		events:     newEventStream(8),
		secrets:    []string{secret},
		toolNames:  make(map[string]string),
		toolStarts: make(map[string]time.Time),
	}
	s.onNotify("item/started", []byte(`{"item":{"type":"mcpToolCall","id":"m1","server":"kura","tool":"create_task_comment","arguments":{ "task_id": "KUR-145", "body": "`+secret+`" }}}`))
	s.onNotify("item/started", []byte(`{"item":{"type":"webSearch","id":"w1","query":"deploy guide"}}`))
	s.onNotify("item/started", []byte(`{"item":{"type":"commandExecution","id":"c1","command":"echo `+secret+`"}}`))
	s.onNotify("item/started", []byte(`{"item":{"type":"fileChange","id":"f1","changes":[{"path":"a.go"}]}}`))
	s.events.close()
	var got []Event
	for ev := range s.events.events() {
		got = append(got, ev)
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 tool events, got %d: %+v", len(got), got)
	}
	if strings.Contains(got[0].Body, secret) || !strings.Contains(got[0].Body, "[redacted]") || !strings.Contains(got[0].Body, `"task_id":"KUR-145"`) {
		t.Fatalf("unexpected mcpToolCall body: %q", got[0].Body)
	}
	if got[1].Body != `{"query":"deploy guide"}` {
		t.Fatalf("unexpected webSearch body: %q", got[1].Body)
	}
	if strings.Contains(got[2].Body, secret) || !strings.Contains(got[2].Body, "[redacted]") {
		t.Fatalf("unexpected commandExecution body: %q", got[2].Body)
	}
	if got[3].Body != `{"paths":["a.go"]}` {
		t.Fatalf("unexpected fileChange body: %q", got[3].Body)
	}
}

func TestCodexAlternatingParentAndChildThreads(t *testing.T) {
	newSess := func(resumed bool, model string) *codexSession {
		s := &codexSession{
			events:       newEventStream(8),
			resumed:      resumed,
			currentModel: model,
			ownTurns:     make(map[string]bool),
			threadUsage:  make(map[string]codexThreadUsage),
			usageByModel: make(map[usageKey]Usage),
		}
		s.id.Store("thr-parent")
		return s
	}

	// Fresh session: alternating parent and child notifications must not look like compaction resets.
	// parent 100000, child 1000, parent 101000, child 2000, parent 102000 => 104000 total (not 303000).
	s1 := newSess(false, "gpt-a")
	s1.turnStartCalled = true
	s1.onNotify("turn/started", []byte(`{"threadId":"thr-parent","turn":{"id":"t1"}}`))
	s1.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-parent","turnId":"t1","tokenUsage":{"total":{"inputTokens":100000,"outputTokens":0},"last":{"inputTokens":100000,"outputTokens":0}}}`))
	s1.onNotify("turn/started", []byte(`{"threadId":"thr-child","turn":{"id":"ct1"}}`))
	s1.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-child","turnId":"ct1","tokenUsage":{"total":{"inputTokens":1000,"outputTokens":0},"last":{"inputTokens":1000,"outputTokens":0}}}`))
	s1.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-parent","turnId":"t1","tokenUsage":{"total":{"inputTokens":101000,"outputTokens":0},"last":{"inputTokens":1000,"outputTokens":0}}}`))
	s1.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-child","turnId":"ct1","tokenUsage":{"total":{"inputTokens":2000,"outputTokens":0},"last":{"inputTokens":1000,"outputTokens":0}}}`))
	s1.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-parent","turnId":"t1","tokenUsage":{"total":{"inputTokens":102000,"outputTokens":0},"last":{"inputTokens":1000,"outputTokens":0}}}`))
	want1 := []Usage{{Model: "gpt-a", Input: 104000}}
	if got := s1.UsageSnapshot(); !slices.Equal(got, want1) {
		t.Fatalf("alternating fresh usage = %+v, want %+v", got, want1)
	}
	// Child turn/started must not overwrite parent activeTurnID or pollute ownTurns.
	if s1.activeTurnID != "t1" || s1.ownTurns["ct1"] {
		t.Fatalf("child turn/started polluted main state: activeTurnID=%q ownTurns=%+v", s1.activeTurnID, s1.ownTurns)
	}

	// Resumed parent: replayed parent baseline before turn/start counts 0, and child's first
	// update counts tokenUsage.last (500/20), never total (1500/50). Compaction on child resets
	// only the child baseline and does not affect the parent baseline.
	s2 := newSess(true, "gpt-a")
	s2.spec.Resume = "thr-parent"
	s2.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-parent","turnId":"t1","tokenUsage":{"total":{"inputTokens":100000,"outputTokens":0},"last":{"inputTokens":1000,"outputTokens":0}}}`))
	s2.turnStartCalled = true
	s2.onNotify("turn/started", []byte(`{"threadId":"thr-parent","turn":{"id":"t2"}}`))
	s2.onNotify("turn/started", []byte(`{"threadId":"thr-child","turn":{"id":"ct2"}}`))
	s2.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-child","turnId":"ct2","tokenUsage":{"total":{"inputTokens":1500,"outputTokens":50},"last":{"inputTokens":500,"outputTokens":20}}}`))
	s2.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-parent","turnId":"t2","tokenUsage":{"total":{"inputTokens":101200,"outputTokens":100},"last":{"inputTokens":1200,"outputTokens":100}}}`))
	s2.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-child","turnId":"ct2","tokenUsage":{"total":{"inputTokens":300,"outputTokens":10},"last":{"inputTokens":300,"outputTokens":10}}}`))
	s2.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-parent","turnId":"t2","tokenUsage":{"total":{"inputTokens":101500,"outputTokens":140},"last":{"inputTokens":300,"outputTokens":40}}}`))
	want2 := []Usage{{Model: "gpt-a", Input: 2300, Output: 170}}
	if got := s2.UsageSnapshot(); !slices.Equal(got, want2) {
		t.Fatalf("alternating resumed usage = %+v, want %+v", got, want2)
	}
	if s2.activeTurnID != "t2" || s2.ownTurns["ct2"] {
		t.Fatalf("child turn/started polluted resumed main state: activeTurnID=%q ownTurns=%+v", s2.activeTurnID, s2.ownTurns)
	}
}

func TestCodexChildWithLargeFirstTotal(t *testing.T) {
	s := &codexSession{
		events:       newEventStream(8),
		resumed:      false,
		currentModel: "gpt-a",
		ownTurns:     make(map[string]bool),
		threadUsage:  make(map[string]codexThreadUsage),
		usageByModel: make(map[usageKey]Usage),
	}
	s.id.Store("thr-parent")
	s.turnStartCalled = true
	s.onNotify("turn/started", []byte(`{"threadId":"thr-parent","turn":{"id":"t1"}}`))
	s.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-parent","turnId":"t1","tokenUsage":{"total":{"inputTokens":100000,"outputTokens":2000},"last":{"inputTokens":100000,"outputTokens":2000}}}`))

	// Forked child inherits the parent's lifetime rollout total; first update counts only last.
	s.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-child-forked","turnId":"ct1","tokenUsage":{"total":{"inputTokens":100500,"outputTokens":2050},"last":{"inputTokens":500,"outputTokens":50}}}`))
	s.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-child-forked","turnId":"ct1","tokenUsage":{"total":{"inputTokens":101200,"outputTokens":2090},"last":{"inputTokens":700,"outputTokens":40}}}`))

	// Child update with tokenUsage.last missing falls back to tokenUsage.total.
	s.onNotify("thread/tokenUsage/updated", []byte(`{"threadId":"thr-child-nolast","turnId":"ct2","tokenUsage":{"total":{"inputTokens":400,"outputTokens":10}}}`))

	want := []Usage{{Model: "gpt-a", Input: 101600, Output: 2100}}
	if got := s.UsageSnapshot(); !slices.Equal(got, want) {
		t.Fatalf("usage with large first child total = %+v, want %+v", got, want)
	}
}

func TestCodexPermissionRefusal(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	var replies []string
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		_ = readLines(pr, 64<<10, func(line []byte) error {
			replies = append(replies, string(line))
			return nil
		})
	}()

	secret := "super-secret-codex-tok"
	s := &codexSession{
		events:       newEventStream(16),
		secrets:      []string{secret},
		toolNames:    map[string]string{"c1": "command: echo hi"},
		toolStarts:   make(map[string]time.Time),
		ownTurns:     make(map[string]bool),
		threadUsage:  make(map[string]codexThreadUsage),
		usageByModel: make(map[usageKey]Usage),
	}
	s.rpc = newRPCClient(pw, false, nil, nil)

	s.onRequest(json.RawMessage(`1`), "item/commandExecution/requestApproval", json.RawMessage(`{"itemId":"c1"}`))
	s.onRequest(json.RawMessage(`2`), "item/fileChange/requestApproval", json.RawMessage(`{"reason":"blocked `+secret+`"}`))
	s.onRequest(json.RawMessage(`3`), "execCommandApproval", json.RawMessage(`{"command":"cat `+secret+`"}`))
	s.onRequest(json.RawMessage(`4`), "applyPatchApproval", json.RawMessage(`{}`))
	s.onRequest(json.RawMessage(`5`), "item/permissions/requestApproval", json.RawMessage(`{}`))

	s.stopping.Store(true)
	s.onRequest(json.RawMessage(`6`), "item/commandExecution/requestApproval", json.RawMessage(`{"itemId":"c1"}`))
	s.stopping.Store(false)

	s.handleItemCompleted(json.RawMessage(`{"item":{"id":"dc1","type":"commandExecution","command":"ls","status":"declined","aggregatedOutput":""}}`), time.UnixMilli(10))
	s.handleItemCompleted(json.RawMessage(`{"item":{"id":"df1","type":"fileChange","status":"declined","changes":[{"path":"a.go"}]}}`), time.UnixMilli(20))

	s.events.close()
	_ = pw.Close()
	<-readDone

	var got []Event
	for ev := range s.Events() {
		got = append(got, ev)
	}
	// 5 refusal notices (stopping request emits none) + 2 declined tool results.
	if len(got) != 7 {
		t.Fatalf("got %d events, want 7: %+v", len(got), got)
	}
	for i := range 5 {
		if got[i].Kind != Notice || got[i].Title != PermissionRefusedTitle || !got[i].Failed {
			t.Fatalf("event %d: want failed Permission refused notice, got %+v", i, got[i])
		}
		if strings.Contains(got[i].Body, secret) {
			t.Fatalf("event %d leaked secret: %q", i, got[i].Body)
		}
	}
	if got[0].Body != "command: echo hi" {
		t.Fatalf("event 0 body = %q, want %q", got[0].Body, "command: echo hi")
	}
	if got[5].Kind != ToolResult || !got[5].Failed || !IsPermissionRefusal(got[5].Body) {
		t.Fatalf("declined commandExecution not recognised as refusal: %+v", got[5])
	}
	if got[6].Kind != ToolResult || !got[6].Failed || !IsPermissionRefusal(got[6].Body) || !strings.Contains(got[6].Body, "a.go") {
		t.Fatalf("declined fileChange not recognised as refusal: %+v", got[6])
	}
	joined := strings.Join(replies, "\n")
	for _, want := range []string{`"decision":"decline"`, `"decision":"denied"`, `"permissions":{}`} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing fail-closed reply %s in %s", want, joined)
		}
	}
}

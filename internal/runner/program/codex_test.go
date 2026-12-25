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

func TestCodexCheck(t *testing.T) {
	if !platformSupported {
		st, err := (&CodexCLI{}).Check(context.Background())
		if err != nil || st.SignedIn || st.Version != "" {
			t.Fatalf("unexpected Windows status: %+v err=%v", st, err)
		}
		return
	}

	c := &CodexCLI{Binary: os.Args[0], extraEnv: []string{"KURA_TEST_FAKE_PROGRAM=codex-ok"}}
	st, err := c.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if st.Version != "0.180.0" || !st.SignedIn || strings.Contains(st.Detail, "fake-account-secret") {
		t.Fatalf("unexpected status: %+v", st)
	}

	c.extraEnv = []string{"KURA_TEST_FAKE_PROGRAM=codex-signedout"}
	st, err = c.Check(context.Background())
	if err != nil {
		t.Fatalf("Check signed out: %v", err)
	}
	if st.SignedIn || st.Detail == "" {
		t.Fatalf("expected signed out status, got %+v", st)
	}

	st, err = (&CodexCLI{Binary: filepath.Join(t.TempDir(), "missing-codex")}).Check(context.Background())
	if err != nil || st.Version != "" {
		t.Fatalf("expected missing status without error, got %+v err=%v", st, err)
	}
}

func TestCodexIsolationSteerAndFailClosed(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	recFile := filepath.Join(t.TempDir(), "rec.json")
	secret := "kura_secret_codex_test"
	t.Setenv("KURA_RUNNER_TOKEN", "must-not-leak")

	c := &CodexCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:          t.TempDir(),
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

func TestCodexNetworkOpen(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	recFile := filepath.Join(t.TempDir(), "rec.json")
	c := &CodexCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:     t.TempDir(),
		Prompt:  "go",
		Network: true,
		Env: []string{
			"KURA_TEST_FAKE_PROGRAM=codex-app",
			"KURA_TEST_MODE=exit-mid-turn",
			"KURA_TEST_RECORD=" + recFile,
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	for range sess.Events() {
	}
	_ = sess.Wait()
	rawRec, err := os.ReadFile(recFile)
	if err != nil {
		t.Fatalf("read record: %v", err)
	}
	s := string(rawRec)
	if !strings.Contains(s, `"networkAccess":true`) || !strings.Contains(s, `"network_access":true`) {
		t.Fatalf("expected networkAccess=true when Network=true:\n%s", s)
	}
}

func TestCodexSteerRaceFallsBackToTurnStart(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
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
	recFile := filepath.Join(t.TempDir(), "rec.json")
	c := &CodexCLI{Binary: os.Args[0]}
	sess, err := c.Start(context.Background(), Spec{
		Dir:    t.TempDir(),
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
		events:      make(chan Event, 4),
		abortEvents: make(chan struct{}),
	}
	s.onNotify("item/completed", []byte(`{"turnId":"t1","item":{"type":"contextCompaction","id":"c1"}}`))
	s.onNotify("thread/compacted", []byte(`{"threadId":"th1","turnId":"t1"}`))
	s.onNotify("thread/compacted", []byte(`{"threadId":"th1","turnId":"t2"}`))
	close(s.events)
	var got []Event
	for ev := range s.events {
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

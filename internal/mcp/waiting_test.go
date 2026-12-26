package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

func (w *world) newAgentKeyActor(name string, scopes []string, projects ...string) (service.Actor, string) {
	w.t.Helper()
	m := must(w.CreateAgent(w.t.Context(), w.owner, w.ws, name))(w.t)
	_, tok, err := w.CreateAPIKey(w.t.Context(), w.owner, service.APIKeyInput{
		UserID: m.User.ID, Name: "Key", Scopes: scopes, ProjectIDs: projects,
	})
	must(tok, err)(w.t)
	return must(w.KeyActor(w.t.Context(), tok, "mcp", ""))(w.t), tok
}

func connectActor(t *testing.T, s *service.Service, a service.Actor, clientName, protocolVersion string) *sdk.ClientSession {
	t.Helper()
	srv := httptest.NewServer(Handler(s, func(context.Context) service.Actor { return a }))
	t.Cleanup(srv.Close)
	var opts *sdk.ClientSessionOptions
	if protocolVersion != "" {
		opts = &sdk.ClientSessionOptions{ProtocolVersion: protocolVersion}
	}
	cs := must(sdk.NewClient(&sdk.Implementation{Name: clientName, Version: "1"}, nil).Connect(
		t.Context(),
		&sdk.StreamableClientTransport{Endpoint: srv.URL, DisableStandaloneSSE: true},
		opts,
	))(t)
	t.Cleanup(func() { cs.Close() })
	return cs
}

func (w *world) askForOwner(projID, title string) service.IssueDetail {
	w.t.Helper()
	ctx := w.t.Context()
	asker, _ := w.newAgentKeyActor("Asker-"+title, []string{service.ScopeRead, service.ScopeWrite})
	is := must(w.CreateIssue(ctx, w.owner, projID, service.IssueInput{Title: &title}))(w.t)
	must(w.ClaimIssue(ctx, asker, is.ID, service.ClaimInput{}))(w.t)
	must(w.AskQuestion(ctx, asker, is.ID, service.QuestionInput{
		Body: "SECRET_QUESTION_BODY", Explanation: "SECRET_EXPLANATION",
		Options: []string{"A", "B"}, ToUserID: w.owner.UserID,
	}))(w.t)
	return is
}

func TestWaitingQuestionsOnConnect(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		bot, _ := w.newAgentKeyActor("Bot", []string{service.ScopeRead, service.ScopeWrite})
		versions := []string{"2025-11-25", "2026-07-28"}

		// Nothing waiting: exact fixed instructions.
		for _, ver := range versions {
			cs := connectActor(t, w.Service, bot, "client-"+ver, ver)
			if got := cs.InitializeResult().Instructions; got != instructions {
				t.Errorf("%s with none waiting: instructions changed: %q", ver, got)
			}
		}

		// Ask a question in w.p and another in an unreachable project.
		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		visible := w.askForOwner(w.p.ID, "SECRET_VISIBLE_TITLE")
		hidden := w.askForOwner(other.ID, "SECRET_HIDDEN_TITLE")

		// Full key on both legacy initialize and server/discover: first session is told once,
		// second session of the same owner is suppressed during the 10-minute hold.
		for _, ver := range versions {
			must(0, w.DB.Q().Exec(ctx, `DELETE FROM mailbox_items`))(t)
			key, _ := w.newAgentKeyActor("Full-"+ver, []string{service.ScopeRead, service.ScopeWrite})
			name1, name2 := "same-client", "same-client"
			if ver == "2026-07-28" {
				// Stateless 2026-07-28 sends no session ID; fallback separates clients by program name.
				name1, name2 = "client-a", "client-b"
			}
			c1 := connectActor(t, w.Service, key, name1, ver)
			c2 := connectActor(t, w.Service, key, name2, ver)
			got := c1.InitializeResult().Instructions
			if !strings.HasPrefix(got, instructions+"\n\n") {
				t.Fatalf("%s session 0 missing prefix instructions: %q", ver, got)
			}
			tail := strings.TrimPrefix(got, instructions+"\n\n")
			if !strings.Contains(tail, "2 questions wait for your owner:") ||
				!strings.Contains(tail, visible.Key) || !strings.Contains(tail, hidden.Key) {
				t.Errorf("%s session 0 unexpected notice: %q", ver, tail)
			}
			if strings.Contains(tail, "SECRET_") {
				t.Errorf("%s session 0 leaked secret text: %q", ver, tail)
			}
			// Next tool call must NOT repeat what connect already said.
			res := must(c1.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
			if len(res.Content) != 1 {
				t.Errorf("%s session 0 repeated notice on next tool call: %+v", ver, res.Content)
			}
			if got2 := c2.InitializeResult().Instructions; got2 != instructions {
				t.Errorf("%s session 1 got notice inside 10-minute hold: %q", ver, got2)
			}
		}

		// Limited key hears only visible.Key, neither key nor count of hidden.Key.
		lim, _ := w.newAgentKeyActor("Limited", []string{service.ScopeRead}, w.p.ID)
		for _, ver := range versions {
			must(0, w.DB.Q().Exec(ctx, `DELETE FROM mailbox_items`))(t)
			cs := connectActor(t, w.Service, lim, "lim-"+ver, ver)
			tail := strings.TrimPrefix(cs.InitializeResult().Instructions, instructions+"\n\n")
			if !strings.Contains(tail, "1 question waits for your owner: "+visible.Key+".") || strings.Contains(tail, hidden.Key) {
				t.Errorf("%s limited key leaked or missed: %q", ver, tail)
			}
		}

		// Job key hears nothing on connect or on tool calls.
		job, _ := w.newAgentKeyActor("JobBot", []string{service.ScopeRead, service.ScopeWrite})
		job.JobID = "job-1"
		for _, ver := range versions {
			cs := connectActor(t, w.Service, job, "job-"+ver, ver)
			if got := cs.InitializeResult().Instructions; got != instructions {
				t.Errorf("%s job key got extra instructions: %q", ver, got)
			}
			res := must(cs.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
			if len(res.Content) != 1 {
				t.Errorf("%s job key got extra tool content: %+v", ver, res.Content)
			}
		}
	})
}

func TestWaitingQuestionsToolCallBatchAndErrors(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		is := w.askForOwner(w.p.ID, "SECRET_BATCH_TITLE")

		type rpcContent struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		type rpcResult struct {
			Content           []rpcContent   `json:"content"`
			StructuredContent map[string]any `json:"structuredContent"`
			IsError           bool           `json:"isError"`
		}
		type rpcResp struct {
			Result rpcResult `json:"result"`
		}

		postTo := func(url, token, body, ua, proto string) string {
			t.Helper()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if proto != "" {
				req.Header.Set("MCP-Protocol-Version", proto)
			}
			if ua != "" {
				req.Header.Set("User-Agent", ua)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			raw, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status=%d body=%s", res.StatusCode, raw)
			}
			return string(raw)
		}

		// Tool error (IsError: true) gets the extra block while staying IsError: true.
		bot, tok := w.newAgentKeyActor("BatchBot", []string{service.ScopeRead, service.ScopeWrite})
		srv := httptest.NewServer(Handler(w.Service, func(context.Context) service.Actor { return bot }))
		t.Cleanup(srv.Close)

		errRaw := postTo(srv.URL, tok, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_task","arguments":{"task_id":"NOVA-999"}}}`, "prog-err/1.0", "2025-11-25")
		var errResp rpcResp
		if err := json.Unmarshal([]byte(errRaw), &errResp); err != nil {
			t.Fatalf("unmarshal errResp %s: %v", errRaw, err)
		}
		if !errResp.Result.IsError {
			t.Errorf("expected IsError=true, got %+v", errResp.Result)
		}
		if len(errResp.Result.Content) != 2 {
			t.Fatalf("expected 2 content blocks on tool error, got %d: %s", len(errResp.Result.Content), errRaw)
		}
		if txt := errResp.Result.Content[1].Text; !strings.Contains(txt, is.Key) || strings.Contains(txt, "SECRET_") {
			t.Errorf("unexpected extra block on tool error: %q", txt)
		}
		// Repeat call with same program has only 1 content block.
		errRaw2 := postTo(srv.URL, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_task","arguments":{"task_id":"NOVA-999"}}}`, "prog-err/1.0", "2025-11-25")
		var errResp2 rpcResp
		if err := json.Unmarshal([]byte(errRaw2), &errResp2); err != nil {
			t.Fatalf("unmarshal errResp2 %s: %v", errRaw2, err)
		}
		if len(errResp2.Result.Content) != 1 || !errResp2.Result.IsError {
			t.Errorf("expected 1 error block on repeat, got %d isError=%v", len(errResp2.Result.Content), errResp2.Result.IsError)
		}

		// StructuredContent stays intact on a normal tool call.
		must(0, w.DB.Q().Exec(ctx, `DELETE FROM mailbox_items`))(t)
		structBot, tok2 := w.newAgentKeyActor("StructBot", []string{service.ScopeRead})
		srv2 := httptest.NewServer(Handler(w.Service, func(context.Context) service.Actor { return structBot }))
		t.Cleanup(srv2.Close)
		whoRaw := postTo(srv2.URL, tok2, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`, "struct-prog/1.0", "2025-11-25")
		var whoResp rpcResp
		if err := json.Unmarshal([]byte(whoRaw), &whoResp); err != nil {
			t.Fatalf("unmarshal whoResp %s: %v", whoRaw, err)
		}
		if whoResp.Result.IsError || whoResp.Result.StructuredContent == nil || len(whoResp.Result.Content) != 2 {
			t.Fatalf("unexpected structured result: %s", whoRaw)
		}
		if txt := whoResp.Result.Content[1].Text; !strings.Contains(txt, is.Key) {
			t.Errorf("missing key %s in extra block: %q", is.Key, txt)
		}
		// Ensure waitingQuestionsFor did not pollute the recorded call subject of whoami.
		must(0, w.FlushCalls(ctx))(t)
		calls := must(w.APIKeyCalls(ctx, w.owner, structBot.KeyID, service.APIKeyCallQuery{}))(t)
		if len(calls) != 1 || calls[0].Action != "whoami" || calls[0].IssueID != nil || calls[0].ProjectID != nil {
			t.Errorf("unexpected recorded call for whoami: %+v", calls)
		}

		// Concurrent JSON-RPC batch (2025-03-26 / header omitted) delivers the waiting question notice exactly once.
		must(0, w.DB.Q().Exec(ctx, `DELETE FROM mailbox_items`))(t)
		batchBot, batchTok := w.newAgentKeyActor("BatchRace", []string{service.ScopeRead})
		srv3 := httptest.NewServer(Handler(w.Service, func(context.Context) service.Actor { return batchBot }))
		t.Cleanup(srv3.Close)
		callsJSON := make([]string, 8)
		for i := range callsJSON {
			callsJSON[i] = fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`, i+1)
		}
		batchRaw := postTo(srv3.URL, batchTok, "["+strings.Join(callsJSON, ",")+"]", "batch-prog/1.0", "")
		var batchResp []rpcResp
		if err := json.Unmarshal([]byte(batchRaw), &batchResp); err != nil {
			t.Fatalf("unmarshal batchResp %s: %v", batchRaw, err)
		}
		withNotice := 0
		for _, r := range batchResp {
			if len(r.Result.Content) == 2 {
				withNotice++
			} else if len(r.Result.Content) != 1 {
				t.Errorf("unexpected content count %d", len(r.Result.Content))
			}
		}
		if withNotice != 1 {
			t.Errorf("expected exactly 1 call in batch with notice, got %d", withNotice)
		}
	})
}

func TestWaitingQuestionsFailingReadIsSilent(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		bot, _ := w.newAgentKeyActor("FailBot", []string{service.ScopeRead})
		must(0, w.DB.Q().Exec(ctx, `ALTER TABLE questions RENAME TO questions_gone`))(t)
		t.Cleanup(func() {
			_ = w.DB.Q().Exec(context.Background(), `ALTER TABLE questions_gone RENAME TO questions`)
		})
		for _, ver := range []string{"2025-11-25", "2026-07-28"} {
			cs := connectActor(t, w.Service, bot, "fail-"+ver, ver)
			if got := cs.InitializeResult().Instructions; got != instructions {
				t.Errorf("%s failing read changed instructions: %q", ver, got)
			}
			res := must(cs.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
			if res.IsError || len(res.Content) != 1 {
				t.Errorf("%s failing read affected tool call: isError=%v blocks=%d", ver, res.IsError, len(res.Content))
			}
		}
	})
}

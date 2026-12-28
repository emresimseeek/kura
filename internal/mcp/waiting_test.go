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

func TestWaitingQuestionsOnConnectAndProjectScope(t *testing.T) {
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

		// Ask a question in w.p and another in another project.
		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		visible := w.askForOwner(w.p.ID, "SECRET_VISIBLE_TITLE")
		hidden := w.askForOwner(other.ID, "SECRET_HIDDEN_TITLE")

		// Connect sends NO waiting list (no project is known yet), on both protocol versions.
		for _, ver := range versions {
			must(0, w.DB.Q().Exec(ctx, `DELETE FROM mailbox_items`))(t)
			key, _ := w.newAgentKeyActor("Full-"+ver, []string{service.ScopeRead, service.ScopeWrite})
			c1 := connectActor(t, w.Service, key, "client-a", ver)
			c2 := connectActor(t, w.Service, key, "client-b", ver)
			if got := c1.InitializeResult().Instructions; got != instructions {
				t.Fatalf("%s connect unexpectedly sent notice: %q", ver, got)
			}
			// Calls that do not name a project (and workspace-wide list/search/activity calls)
			// must NOT reveal or hold project-scoped questions.
			for _, tc := range []struct {
				name string
				args map[string]any
			}{
				{"whoami", nil},
				{"list_projects", nil},
				{"search", map[string]any{"query": "SECRET"}},
				{"list_tasks", nil},
				{"list_pages", nil},
				{"list_activity", map[string]any{"since": "2026-12-25"}},
				{"get_task", map[string]any{"task_id": "NOVA-999"}},
			} {
				res := must(c1.CallTool(ctx, &sdk.CallToolParams{Name: tc.name, Arguments: tc.args}))(t)
				if len(res.Content) != 1 {
					t.Errorf("%s %s without project leaked notice: %+v", ver, tc.name, res.Content)
				}
			}
			// Calling get_project in w.p tells ONLY w.p's question, and does NOT hold other's question.
			res1 := must(c1.CallTool(ctx, &sdk.CallToolParams{Name: "get_project", Arguments: map[string]any{"project": w.p.Key}}))(t)
			if len(res1.Content) != 2 {
				t.Fatalf("%s first w.p call expected notice block, got %d: %+v", ver, len(res1.Content), res1.Content)
			}
			tail1 := res1.Content[1].(*sdk.TextContent).Text
			if !strings.Contains(tail1, "1 question waits for your owner: "+visible.Key+".") ||
				strings.Contains(tail1, hidden.Key) || strings.Contains(tail1, "SECRET_") {
				t.Errorf("%s w.p notice unexpected: %q", ver, tail1)
			}
			// Next call in the same session does not repeat visible.Key and still does not mention hidden.Key.
			resRepeat := must(c1.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
			if len(resRepeat.Content) != 1 {
				t.Errorf("%s session 1 repeated notice: %+v", ver, resRepeat.Content)
			}
			// Second session calling get_project in other immediately hears hidden.Key (not held by c1).
			res2 := must(c2.CallTool(ctx, &sdk.CallToolParams{Name: "get_project", Arguments: map[string]any{"project": other.Key}}))(t)
			if len(res2.Content) != 2 {
				t.Fatalf("%s other project session expected notice block, got %d: %+v", ver, len(res2.Content), res2.Content)
			}
			tail2 := res2.Content[1].(*sdk.TextContent).Text
			if !strings.Contains(tail2, "1 question waits for your owner: "+hidden.Key+".") || strings.Contains(tail2, visible.Key) {
				t.Errorf("%s other notice unexpected: %q", ver, tail2)
			}
			// list_notifications continues returning everything across projects with project_id.
			notifRes := must(c1.CallTool(ctx, &sdk.CallToolParams{Name: "list_notifications"}))(t)
			notifText := notifRes.Content[0].(*sdk.TextContent).Text
			if !strings.Contains(notifText, visible.Key) || !strings.Contains(notifText, hidden.Key) ||
				!strings.Contains(notifText, `"project_id":"`+w.p.ID+`"`) || !strings.Contains(notifText, `"project_id":"`+other.ID+`"`) {
				t.Errorf("%s list_notifications missing waiting items or project_id: %s", ver, notifText)
			}
		}

		// Limited key hears only visible.Key, neither key nor count of hidden.Key.
		lim, _ := w.newAgentKeyActor("Limited", []string{service.ScopeRead}, w.p.ID)
		for _, ver := range versions {
			must(0, w.DB.Q().Exec(ctx, `DELETE FROM mailbox_items`))(t)
			cs := connectActor(t, w.Service, lim, "lim-"+ver, ver)
			res := must(cs.CallTool(ctx, &sdk.CallToolParams{Name: "get_project", Arguments: map[string]any{"project": w.p.Key}}))(t)
			if len(res.Content) != 2 {
				t.Fatalf("%s limited key missing notice block: %+v", ver, res.Content)
			}
			tail := res.Content[1].(*sdk.TextContent).Text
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
			res := must(cs.CallTool(ctx, &sdk.CallToolParams{Name: "get_task", Arguments: map[string]any{"task_id": visible.Key}}))(t)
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

		// Tool error (IsError: true) on a readable project gets the extra block while staying IsError: true.
		bot, tok := w.newAgentKeyActor("BatchBot", []string{service.ScopeRead})
		srv := httptest.NewServer(Handler(w.Service, func(context.Context) service.Actor { return bot }))
		t.Cleanup(srv.Close)

		errRaw := postTo(srv.URL, tok, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"update_task","arguments":{"task_id":"%s","title":"Nope"}}}`, is.Key), "prog-err/1.0", "2025-11-25")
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
		errRaw2 := postTo(srv.URL, tok, fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"update_task","arguments":{"task_id":"%s","title":"Nope"}}}`, is.Key), "prog-err/1.0", "2025-11-25")
		var errResp2 rpcResp
		if err := json.Unmarshal([]byte(errRaw2), &errResp2); err != nil {
			t.Fatalf("unmarshal errResp2 %s: %v", errRaw2, err)
		}
		if len(errResp2.Result.Content) != 1 || !errResp2.Result.IsError {
			t.Errorf("expected 1 error block on repeat, got %d isError=%v", len(errResp2.Result.Content), errResp2.Result.IsError)
		}

		// StructuredContent stays intact on a normal tool call that names the project.
		must(0, w.DB.Q().Exec(ctx, `DELETE FROM mailbox_items`))(t)
		structBot, tok2 := w.newAgentKeyActor("StructBot", []string{service.ScopeRead})
		srv2 := httptest.NewServer(Handler(w.Service, func(context.Context) service.Actor { return structBot }))
		t.Cleanup(srv2.Close)
		whoRaw := postTo(srv2.URL, tok2, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_project","arguments":{"project":"%s"}}}`, w.p.Key), "struct-prog/1.0", "2025-11-25")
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
		// Ensure waitingQuestionsFor did not pollute whoami.
		whoOnlyRaw := postTo(srv2.URL, tok2, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`, "struct-prog/1.0", "2025-11-25")
		var whoOnlyResp rpcResp
		if err := json.Unmarshal([]byte(whoOnlyRaw), &whoOnlyResp); err != nil {
			t.Fatalf("unmarshal whoOnlyResp %s: %v", whoOnlyRaw, err)
		}
		if len(whoOnlyResp.Result.Content) != 1 {
			t.Errorf("whoami without session ID leaked project notice: %s", whoOnlyRaw)
		}
		must(0, w.FlushCalls(ctx))(t)
		calls := must(w.APIKeyCalls(ctx, w.owner, structBot.KeyID, service.APIKeyCallQuery{}))(t)
		if len(calls) != 2 || calls[0].Action != "whoami" || calls[0].IssueID != nil || calls[0].ProjectID != nil {
			t.Errorf("unexpected recorded call for whoami: %+v", calls)
		}

		// Concurrent JSON-RPC batch (2025-03-26 / header omitted) delivers the waiting question notice exactly once.
		must(0, w.DB.Q().Exec(ctx, `DELETE FROM mailbox_items`))(t)
		batchBot, batchTok := w.newAgentKeyActor("BatchRace", []string{service.ScopeRead})
		srv3 := httptest.NewServer(Handler(w.Service, func(context.Context) service.Actor { return batchBot }))
		t.Cleanup(srv3.Close)
		callsJSON := make([]string, 8)
		for i := range callsJSON {
			callsJSON[i] = fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"get_project","arguments":{"project":"%s"}}}`, i+1, w.p.Key)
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

func TestLostWakeHookNoticeOrder(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		w.Service.Version = "2.4.1"
		agent := must(w.CreateAgentWith(ctx, w.owner, w.ws, service.CreateAgentInput{Name: "HookBot", Program: ptr("claude code")}))(t)
		oldKey, _, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{UserID: agent.User.ID, Name: "Old Mac", Scopes: []string{service.ScopeRead, service.ScopeWrite}})
		must(oldKey, err)(t)
		must(w.CreateWakeKey(ctx, w.owner, oldKey.ID))(t)
		must(0, w.DB.Q().Exec(ctx, `UPDATE api_keys SET last_used_client = 'claude-code 2.1.0', created_at = created_at - 60000 WHERE id = ?`, oldKey.ID))(t)

		newKeyRow, newTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{UserID: agent.User.ID, Name: "New Mac", Scopes: []string{service.ScopeRead, service.ScopeWrite}})
		must(newKeyRow, err)(t)
		newKey := must(w.KeyActor(ctx, newTok, "mcp", ""))(t)

		// Bump version so release news is also waiting for newKey.
		w.Service.Version = "2.4.2"
		// Queue a waiting question in w.p.
		is := w.askForOwner(w.p.ID, "Order check")

		c1 := connectActor(t, w.Service, newKey, "claude-code", "2025-11-25")
		c2 := connectActor(t, w.Service, newKey, "claude-code", "2025-11-25")

		// 1. Waiting question notice comes first.
		res1 := must(c1.CallTool(ctx, &sdk.CallToolParams{Name: "get_project", Arguments: map[string]any{"project": w.p.Key}}))(t)
		if len(res1.Content) != 2 || !strings.Contains(res1.Content[1].(*sdk.TextContent).Text, is.Key) {
			t.Fatalf("expected waiting question notice first, got %+v", res1.Content)
		}

		// 2. Lost wake hook notice comes next (before release news).
		res2 := must(c1.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
		if len(res2.Content) != 2 {
			t.Fatalf("expected lost wake hook notice on second call, got %+v", res2.Content)
		}
		tail2 := res2.Content[1].(*sdk.TextContent).Text
		if !strings.Contains(tail2, "Claude Code") || !strings.Contains(tail2, "program=claude-code") {
			t.Fatalf("unexpected lost wake hook notice: %q", tail2)
		}

		// 3. Release news comes after lost wake hook notice.
		res3 := must(c2.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
		if len(res3.Content) != 2 || !strings.Contains(res3.Content[1].(*sdk.TextContent).Text, "Kura 2.4.2:") {
			t.Fatalf("expected release news on third call, got %+v", res3.Content)
		}

		// 4. Subsequent calls across sessions stay silent.
		res4 := must(c2.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
		if len(res4.Content) != 1 {
			t.Fatalf("expected no further notices, got %+v", res4.Content)
		}
		res5 := must(c1.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
		if len(res5.Content) != 1 {
			t.Fatalf("expected no repeat notice in session 1, got %+v", res5.Content)
		}

		// Unhooked program (Antigravity) and runner jobs stay silent.
		ag := must(w.CreateAgentWith(ctx, w.owner, w.ws, service.CreateAgentInput{Name: "NoHookBot", Program: ptr("antigravity")}))(t)
		agOld, _, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{UserID: ag.User.ID, Name: "Old", Scopes: []string{service.ScopeRead}})
		must(agOld, err)(t)
		must(w.CreateWakeKey(ctx, w.owner, agOld.ID))(t)
		must(0, w.DB.Q().Exec(ctx, `UPDATE api_keys SET last_used_client = 'antigravity-client 1.0', created_at = created_at - 60000 WHERE id = ?`, agOld.ID))(t)
		_, agTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{UserID: ag.User.ID, Name: "New", Scopes: []string{service.ScopeRead}})
		must(agTok, err)(t)
		agNew := must(w.KeyActor(ctx, agTok, "mcp", ""))(t)
		agClient := connectActor(t, w.Service, agNew, "antigravity-client", "2025-11-25")
		if res := must(agClient.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t); len(res.Content) != 1 {
			t.Fatalf("expected no lost wake hook notice for Antigravity, got %+v", res.Content)
		}

		// Job actor (with release news already told for its agent) hears no lost wake hook notice.
		jobAgent := must(w.CreateAgentWith(ctx, w.owner, w.ws, service.CreateAgentInput{Name: "JobHookBot", Program: ptr("claude code")}))(t)
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO release_news_told (scope_kind, scope_id, version, told_at) VALUES ('agent', ?, '2.4.2', 1)`, jobAgent.User.ID))(t)
		jobOld, _, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{UserID: jobAgent.User.ID, Name: "Old", Scopes: []string{service.ScopeRead}})
		must(jobOld, err)(t)
		must(w.CreateWakeKey(ctx, w.owner, jobOld.ID))(t)
		must(0, w.DB.Q().Exec(ctx, `UPDATE api_keys SET last_used_client = 'claude-code 2.1.0', created_at = created_at - 60000 WHERE id = ?`, jobOld.ID))(t)
		_, jobTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{UserID: jobAgent.User.ID, Name: "New", Scopes: []string{service.ScopeRead}})
		must(jobTok, err)(t)
		jobActor := must(w.KeyActor(ctx, jobTok, "mcp", ""))(t)
		jobActor.JobID = "job-999"
		jobClient := connectActor(t, w.Service, jobActor, "claude-code", "2025-11-25")
		if res := must(jobClient.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t); len(res.Content) != 1 {
			t.Fatalf("expected no lost wake hook notice for runner job, got %+v", res.Content)
		}
	})
}

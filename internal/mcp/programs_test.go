package mcp

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

// serve answers with whoever has the key of a request, like the server does.
func (w *world) serve() string {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		a, err := w.KeyActor(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "mcp", "")
		if err != nil {
			http.Error(rw, err.Error(), http.StatusUnauthorized)
			return
		}
		Handler(w.Service, func(context.Context) service.Actor { return a }).ServeHTTP(rw, r)
	}))
	w.t.Cleanup(srv.Close)
	return srv.URL
}

func (w *world) agentKey(name string) string {
	w.t.Helper()
	m := must(w.CreateAgent(w.t.Context(), w.owner, w.ws, name))(w.t)
	_, token, err := w.CreateAPIKey(w.t.Context(), w.owner, service.APIKeyInput{UserID: m.User.ID, Name: "Key"})
	return must(token, err)(w.t)
}

// names lists the accounts of agents in the workspace.
func (w *world) names() string {
	w.t.Helper()
	var out []string
	for _, m := range must(w.Members(w.t.Context(), w.owner, w.ws))(w.t) {
		if m.User.Kind == "agent" {
			out = append(out, m.User.Name)
		}
	}
	return strings.Join(out, ", ")
}

type me struct {
	Name  string `json:"name"`
	Agent string `json:"agent"`
}

func (c client) whoami() (got me) {
	c.t.Helper()
	res := must(c.CallTool(c.t.Context(), &sdk.CallToolParams{Name: "whoami"}))(c.t)
	must(0, json.Unmarshal([]byte(res.Content[0].(*sdk.TextContent).Text), &got))(c.t)
	return got
}

// Older programs say who they are only when they connect, and newer ones in every request.
func TestProgramsWorkUnderTheirNames(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		url := w.serve()
		for _, version := range sdk.SupportedProtocolVersions() {
			agent := "Agent " + version
			token := w.agentKey(agent)
			program := func(name string) client {
				t.Helper()
				c := must(sdk.NewClient(&sdk.Implementation{Name: name, Title: "The " + name, Version: "1.0"}, nil).Connect(t.Context(),
					&sdk.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true},
					&sdk.ClientSessionOptions{ProtocolVersion: version}))(t)
				t.Cleanup(func() { c.Close() })
				return client{t, c}
			}
			engine, before := program("opencode"), w.names()
			if n := len(engine.tools()); n == 0 || w.names() != before {
				t.Errorf("%s: a list of %d tools made the names %s", version, n, w.names())
			}
			if got := engine.whoami(); got != (me{agent, agent}) || w.names() != before {
				t.Errorf("%s: reading before writing gave %+v, names %s", version, got, w.names())
			}
			first := program("codex-mcp-client")
			if got := first.whoami(); got != (me{agent, agent}) || w.names() != before {
				t.Errorf("%s: the first program reading gave %+v, names %s", version, got, w.names())
			}
			if out, ok := first.call("mark_notifications_read", map[string]any{"all": true}); !ok {
				t.Fatalf("%s: first write failed: %s", version, out)
			}
			if out, ok := engine.call("mark_notifications_read", map[string]any{"all": true}); !ok {
				t.Fatalf("%s: second write failed: %s", version, out)
			}
			name := "OpenCode"
			if version != sdk.SupportedProtocolVersions()[0] {
				name += " · " + agent
			}
			if got := engine.whoami(); got != (me{name, agent}) {
				t.Errorf("%s: the second program is %+v, want %s", version, got, name)
			}
			if got := program("codex-mcp-client").whoami(); got.Name != agent {
				t.Errorf("%s: connected again the first program is %+v", version, got)
			}
			// What stands between passes on who calls.
			between := program("kura-stdio")
			res := must(between.CallTool(t.Context(), &sdk.CallToolParams{Name: "whoami",
				Meta: sdk.Meta{sdk.MetaKeyClientInfo: &sdk.Implementation{Name: "opencode", Version: "2.0"}}}))(t)
			if text := res.Content[0].(*sdk.TextContent).Text; !strings.Contains(text, name) {
				t.Errorf("%s: behind another program it is %s", version, text)
			}
			if got := between.whoami(); got.Name != agent {
				t.Errorf("%s: a program that says nothing is %+v", version, got)
			}
		}
	})
}

func TestWhoIsCalling(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		url := w.serve()
		token, other := w.agentKey("Agent"), w.agentKey("Other")
		send := func(method, token, body string, headers map[string]string) (*http.Response, string) {
			t.Helper()
			r := must(http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body)))(t)
			for k, v := range map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json", "Accept": "application/json, text/event-stream",
				"MCP-Protocol-Version": "2025-06-18", "User-Agent": "node"} {
				r.Header.Set(k, v)
			}
			for k, v := range headers {
				r.Header.Set(k, v)
			}
			res := must(http.DefaultClient.Do(r))(t)
			defer res.Body.Close()
			return res, string(must(io.ReadAll(res.Body))(t))
		}
		connect := func(token, name string) string {
			t.Helper()
			res, body := send("POST", token, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"`+name+`","version":"1"}}}`, nil)
			id := res.Header.Get(sessionHeader)
			if res.StatusCode != http.StatusOK || id == "" {
				t.Fatalf("connecting is answered with %d %s and the session %q", res.StatusCode, body, id)
			}
			return id
		}
		const call = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`
		const touch = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mark_notifications_read","arguments":{"all":true}}}`
		// The first program is the agent itself.
		codex := connect(token, "codex-mcp-client")
		otherCodex := connect(other, "codex-mcp-client")
		send("POST", token, call, map[string]string{sessionHeader: codex})
		send("POST", other, touch, map[string]string{sessionHeader: otherCodex})
		rocket, foreign := connect(token, "opencode"), connect(other, "opencode")
		if w.names() != "Agent, Other" {
			t.Errorf("connecting made the names %s", w.names())
		}
		if _, body := send("POST", token, call, map[string]string{sessionHeader: rocket}); !strings.Contains(body, `\"name\":\"Agent`) {
			t.Errorf("reading before writing made a name: %s", body)
		}
		sent := slices.Sorted(maps.Keys(service.KnownPrograms))[0]
		product, label := sent+"/3.1 (x)", service.KnownPrograms[sent]
		send("POST", token, touch, map[string]string{sessionHeader: codex})
		send("POST", token, touch, map[string]string{sessionHeader: rocket})
		send("POST", token, touch, map[string]string{"User-Agent": product})
		for _, test := range []struct{ name, session, agent, want string }{
			{"nothing", "", "node", "Agent"},
			{"its session", rocket, "node", "OpenCode"},
			{"its session and a known user agent", rocket, product, "OpenCode"},
			{"a known user agent", "", product, label},
			{"a session of another key", foreign, "node", "Agent"},
			{"half a session", rocket[:20], "node", "Agent"},
			{"a made up session and a known user agent", "0f8fad5b-d9cb-469f-a165-70867728950e", product, label},
		} {
			headers := map[string]string{"User-Agent": test.agent}
			if test.session != "" {
				headers[sessionHeader] = test.session
			}
			res, body := send("POST", token, call, headers)
			if want := `\"name\":\"` + test.want; res.StatusCode != http.StatusOK || !strings.Contains(body, want) {
				t.Errorf("%s: answered %d %s, want %s", test.name, res.StatusCode, body, test.want)
			}
			if res.Header.Get(sessionHeader) != "" {
				t.Errorf("%s: a call got a session", test.name)
			}
		}
		// There are no sessions to listen to or to end.
		for _, method := range []string{"GET", "DELETE"} {
			if res, _ := send(method, token, "", map[string]string{sessionHeader: rocket}); res.StatusCode != http.StatusMethodNotAllowed {
				t.Errorf("%s is answered with %d", method, res.StatusCode)
			}
		}
	})
}

func TestProgramsAssignThemselves(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		url, token := w.serve(), w.agentKey("Agent")
		program := func(name string) client {
			t.Helper()
			c := must(sdk.NewClient(&sdk.Implementation{Name: name}, nil).Connect(t.Context(),
				&sdk.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true}, nil))(t)
			t.Cleanup(func() { c.Close() })
			return client{t, c}
		}
		first, second := program("codex-mcp-client"), program("opencode")
		for i, c := range []client{first, second} {
			key := []string{"NOVA-1", "NOVA-2"}[i]
			if out, ok := c.call("claim_task", map[string]any{"task_id": key}); !ok {
				t.Fatalf("%s: %s", key, out)
			}
			want := []string{"Agent", "OpenCode"}[i]
			is := must(w.Issue(t.Context(), w.owner, key))(t)
			for _, m := range must(w.Members(t.Context(), w.owner, w.ws))(t) {
				if is.AssigneeID == nil || m.User.ID == *is.AssigneeID && m.User.Name != want {
					t.Errorf("%s belongs to %s, not to %s", key, m.User.Name, want)
				}
			}
			if out, ok := c.call("list_tasks", map[string]any{"project": "NOVA", "assignee": "me"}); !ok || !strings.Contains(out, key) || strings.Contains(out, []string{"NOVA-2", "NOVA-1"}[i]) {
				t.Errorf("what %s has is %s", want, out)
			}
		}
		// The record of the key says which program did what, on the issue that it was about.
		must(0, w.FlushCalls(t.Context()))(t)
		keys := must(w.APIKeys(t.Context(), w.owner, service.APIKeyQuery{Agents: true}))(t)
		calls := must(w.APIKeyCalls(t.Context(), w.owner, keys[0].ID, service.APIKeyCallQuery{}))(t)
		if len(calls) != 4 || calls[1].Client != "OpenCode" || calls[1].Key != "NOVA-2" || calls[3].Client != "Codex" || calls[3].Key != "NOVA-1" {
			t.Errorf("the calls are %+v", calls)
		}
	})
}

func TestReadOnlyCallsLeaveNoProgramName(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		url := w.serve()
		agent := must(w.CreateAgent(ctx, w.owner, w.ws, "ProbeBot"))(t).User.ID
		_, fullTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			UserID: agent, Name: "Full", Scopes: []string{service.ScopeRead, service.ScopeWrite, service.ScopeDelete},
		})
		must(fullTok, err)(t)
		_, readTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			UserID: agent, Name: "ReadOnly", Scopes: []string{service.ScopeRead},
		})
		must(readTok, err)(t)
		off := false
		_, noNamesTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			UserID: agent, Name: "NoNames", Scopes: []string{service.ScopeRead, service.ScopeWrite}, OwnNames: &off,
		})
		must(noNamesTok, err)(t)
		dial := func(tok, name string) client {
			t.Helper()
			c := must(sdk.NewClient(&sdk.Implementation{Name: name, Version: "1.0"}, nil).Connect(ctx,
				&sdk.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: bearer(tok)}, DisableStandaloneSSE: true}, nil))(t)
			t.Cleanup(func() { c.Close() })
			return client{t, c}
		}
		count := func(query string, args ...any) int {
			t.Helper()
			var n int
			must(0, w.DB.Q().Get(ctx, &n, query, args...))(t)
			return n
		}
		checkCounts := func(label string, wantUsers, wantPrograms int) {
			t.Helper()
			if n := count(`SELECT COUNT(*) FROM users WHERE program_of = ?`, agent); n != wantUsers {
				t.Errorf("%s: users with program_of = %d, want %d", label, n, wantUsers)
			}
			if n := count(`SELECT COUNT(*) FROM agent_programs WHERE agent_id = ?`, agent); n != wantPrograms {
				t.Errorf("%s: agent_programs = %d, want %d", label, n, wantPrograms)
			}
		}

		// Reads before any write leave no rows in users or agent_programs and do not set users.program.
		claude, opencode := dial(fullTok, "claude-code"), dial(fullTok, "opencode")
		for _, c := range []client{claude, opencode} {
			if len(c.tools()) == 0 {
				t.Fatal("expected tools")
			}
			if got := c.whoami(); got != (me{"ProbeBot", "ProbeBot"}) {
				t.Errorf("whoami before write = %+v, want ProbeBot", got)
			}
			for _, tool := range []struct {
				name string
				args map[string]any
			}{
				{"list_workspaces", nil},
				{"list_projects", nil},
				{"list_tasks", map[string]any{"project": "NOVA", "assignee": "me"}},
				{"list_notifications", nil},
			} {
				if out, ok := c.call(tool.name, tool.args); !ok {
					t.Errorf("%s failed: %s", tool.name, out)
				}
			}
		}
		checkCounts("after reads", 0, 0)
		if n := count(`SELECT COUNT(*) FROM users WHERE id = ? AND program IS NOT NULL`, agent); n != 0 {
			t.Errorf("reads set users.program on agent")
		}

		// A read-only key attempting write or delete tools creates no name either.
		readOnly := dial(readTok, "opencode")
		if _, ok := readOnly.call("update_task", map[string]any{"task_id": "NOVA-1", "title": "Nope"}); ok {
			t.Error("read-only key updated task")
		}
		if _, err := readOnly.CallTool(ctx, &sdk.CallToolParams{Name: "delete_task", Arguments: map[string]any{"task_id": "NOVA-1"}}); err == nil {
			t.Error("read-only key deleted task")
		}
		checkCounts("after read-only writes", 0, 0)
		// The calls are in the database when the first one that writes looks who did the most.
		must(0, w.FlushCalls(ctx))(t)

		// First write assigns the agent itself to codex; opencode still reads as ProbeBot until it writes.
		codex := dial(fullTok, "codex-mcp-client")
		if out, ok := codex.call("claim_task", map[string]any{"task_id": "NOVA-1"}); !ok {
			t.Fatalf("codex claim_task failed: %s", out)
		}
		checkCounts("after first write", 0, 1)
		if n := count(`SELECT COUNT(*) FROM agent_programs WHERE agent_id = ? AND program = 'codex' AND user_id = ?`, agent, agent); n != 1 {
			t.Error("codex, the first that worked, is not the agent itself")
		}
		if got := opencode.whoami(); got != (me{"ProbeBot", "ProbeBot"}) {
			t.Errorf("opencode whoami before its first write = %+v", got)
		}
		if out, ok := opencode.call("list_tasks", map[string]any{"project": "NOVA", "assignee": "me"}); !ok || !strings.Contains(out, "NOVA-1") {
			t.Errorf("opencode list_tasks before write = %s", out)
		}
		checkCounts("after opencode read", 0, 1)

		// claim_task as opencode's first write creates OpenCode before claiming, so NOVA-2 belongs to OpenCode.
		if out, ok := opencode.call("claim_task", map[string]any{"task_id": "NOVA-2"}); !ok {
			t.Fatalf("opencode claim_task failed: %s", out)
		}
		checkCounts("after opencode claim", 1, 2)
		is := must(w.Issue(ctx, w.owner, "NOVA-2"))(t)
		var openCodeID string
		for _, m := range must(w.Members(ctx, w.owner, w.ws))(t) {
			if m.User.Name == "OpenCode" && m.User.ProgramOf != nil && *m.User.ProgramOf == agent {
				openCodeID = m.User.ID
			}
		}
		if openCodeID == "" || is.AssigneeID == nil || *is.AssigneeID != openCodeID {
			t.Fatalf("NOVA-2 assignee = %v, want OpenCode (%q)", is.AssigneeID, openCodeID)
		}

		// Once OpenCode has a name, reads sign with it for whoami, assignee=me, and its own inbox.
		if got := opencode.whoami(); got != (me{"OpenCode", "ProbeBot"}) {
			t.Errorf("opencode whoami after write = %+v, want OpenCode", got)
		}
		if out, ok := opencode.call("list_tasks", map[string]any{"project": "NOVA", "assignee": "me"}); !ok || !strings.Contains(out, "NOVA-2") || strings.Contains(out, "NOVA-1") {
			t.Errorf("opencode list_tasks after write = %s", out)
		}
		must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("ForOpenCode"), AssigneeID: &openCodeID}))(t)
		if out, ok := opencode.call("list_notifications", map[string]any{"unread": true}); !ok || !strings.Contains(out, `\"unread\":1`) {
			t.Errorf("opencode inbox = %s", out)
		}
		if out, ok := codex.call("list_notifications", map[string]any{"unread": true}); !ok || !strings.Contains(out, `\"unread\":0`) {
			t.Errorf("codex inbox = %s", out)
		}

		// own_names=false keys and unknown programs still leave no extra rows on writes.
		if out, ok := dial(noNamesTok, "cursor").call("create_task", map[string]any{"project": "NOVA", "title": "No name"}); !ok {
			t.Fatalf("own_names=false create_task failed: %s", out)
		}
		if out, ok := dial(fullTok, "kura-probe").call("create_task", map[string]any{"project": "NOVA", "title": "Unknown"}); !ok {
			t.Fatalf("unknown program create_task failed: %s", out)
		}
		checkCounts("after own_names=false and unknown program", 1, 2)
	})
}

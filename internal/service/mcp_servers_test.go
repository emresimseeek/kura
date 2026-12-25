package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestAgentMCPServersAccessAndValidation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := e.join("Mia Member", "member")
		_, tok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Key", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		keyActor := must(e.KeyActor(ctx, tok, "api", ""))(t)

		// API keys may never read or change MCP servers.
		e.refused(skip(e.MCPServers(ctx, keyActor)), "session_required")
		e.refused(skip(e.CreateMCPServer(ctx, keyActor, AgentMCPServerInput{Name: "docs", URL: "https://docs.example.com/mcp"})), "session_required")
		e.refused(skip(e.UpdateMCPServer(ctx, keyActor, builtinContext7, AgentMCPServerPatch{Enabled: ptr(false)})), "session_required")
		e.refused(e.DeleteMCPServer(ctx, keyActor, builtinContext7), "session_required")

		// Built-in Context7 appears enabled without a row in agent_mcp_servers.
		list := must(e.MCPServers(ctx, e.owner))(t)
		if len(list) != 1 || list[0].Name != context7MCPName || list[0].URL != context7MCPURL || !list[0].Enabled || list[0].HasKey || deref(list[0].Builtin) != builtinContext7 {
			t.Fatalf("unexpected default MCP servers: %+v", list)
		}
		var rows int
		e.ok(e.DB.Q().Get(ctx, &rows, `SELECT COUNT(*) FROM agent_mcp_servers WHERE owner_id = ?`, e.owner.UserID))
		if rows != 0 {
			t.Fatalf("expected 0 DB rows before editing context7, got %d", rows)
		}

		// Built-in cannot be deleted, renamed, repointed, or duplicated via POST.
		e.refused(e.DeleteMCPServer(ctx, e.owner, builtinContext7), "builtin")
		e.refused(skip(e.UpdateMCPServer(ctx, e.owner, builtinContext7, AgentMCPServerPatch{Name: ptr("other")})), "invalid")
		e.refused(skip(e.UpdateMCPServer(ctx, e.owner, builtinContext7, AgentMCPServerPatch{URL: ptr("https://other.example.com/mcp")})), "invalid")
		e.refused(skip(e.CreateMCPServer(ctx, e.owner, AgentMCPServerInput{Name: context7MCPName, URL: "https://docs.example.com/mcp"})), "exists")

		// Setting a key on Context7 creates the override row and never returns the key.
		secret7 := "ctx7_secret_value_12345"
		c7 := must(e.UpdateMCPServer(ctx, e.owner, builtinContext7, AgentMCPServerPatch{Key: ptr(secret7)}))(t)
		if !c7.HasKey || !c7.Enabled || deref(c7.Builtin) != builtinContext7 {
			t.Fatalf("unexpected context7 after key update: %+v", c7)
		}
		raw, _ := json.Marshal(c7)
		if strings.Contains(string(raw), secret7) {
			t.Fatalf("secret leaked in response: %s", raw)
		}
		e.refused(e.DeleteMCPServer(ctx, e.owner, c7.ID), "builtin")

		// Validation: name rules and forbidden URLs.
		for _, badName := range []string{"", "kura", "Upper", "has_underscore", "has space", strings.Repeat("a", 33)} {
			e.refused(skip(e.CreateMCPServer(ctx, e.owner, AgentMCPServerInput{Name: badName, URL: "https://docs.example.com/mcp"})), "invalid")
		}
		for _, badURL := range []string{
			"",
			"http://docs.example.com/mcp",
			"https://user:pass@docs.example.com/mcp",
			"https://docs.example.com/mcp#frag",
			"https://localhost/mcp",
			"https://127.0.0.1/mcp",
			"https://10.0.0.1/mcp",
			"https://192.168.1.5/mcp",
			"https://169.254.169.254/mcp",
			"https://[::1]/mcp",
		} {
			e.refused(skip(e.CreateMCPServer(ctx, e.owner, AgentMCPServerInput{Name: "bad", URL: badURL})), "invalid")
		}

		// Create custom server with key; key must never appear in response.
		secretA := "custom_mcp_secret_abc123"
		srv := must(e.CreateMCPServer(ctx, e.owner, AgentMCPServerInput{
			Name: "go-docs", URL: "https://docs.example.com/mcp", Key: secretA,
		}))(t)
		if !srv.HasKey || !srv.Enabled || srv.Builtin != nil {
			t.Fatalf("unexpected created server: %+v", srv)
		}
		rawSrv, _ := json.Marshal(srv)
		if strings.Contains(string(rawSrv), secretA) {
			t.Fatalf("secret leaked in create response: %s", rawSrv)
		}

		// Other users cannot see, edit, or delete owner's server.
		otherList := must(e.MCPServers(ctx, other))(t)
		if len(otherList) != 1 || otherList[0].Name != context7MCPName || otherList[0].HasKey {
			t.Fatalf("other user saw owner servers: %+v", otherList)
		}
		e.refused(skip(e.UpdateMCPServer(ctx, other, srv.ID, AgentMCPServerPatch{Enabled: ptr(false)})), "not_found")
		e.refused(e.DeleteMCPServer(ctx, other, srv.ID), "not_found")

		// Changing the URL without a new key drops the stored key.
		moved := must(e.UpdateMCPServer(ctx, e.owner, srv.ID, AgentMCPServerPatch{URL: ptr("https://docs2.example.com/mcp")}))(t)
		if moved.HasKey {
			t.Fatalf("expected key cleared when URL changed without new key: %+v", moved)
		}

		// Changing the URL with a new key stores the new key.
		secretB := "custom_mcp_secret_xyz789"
		moved2 := must(e.UpdateMCPServer(ctx, e.owner, srv.ID, AgentMCPServerPatch{URL: ptr("https://docs3.example.com/mcp"), Key: ptr(secretB)}))(t)
		if !moved2.HasKey {
			t.Fatalf("expected new key kept when sent with URL change: %+v", moved2)
		}
		rawMoved, _ := json.Marshal(moved2)
		if strings.Contains(string(rawMoved), secretB) {
			t.Fatalf("secret leaked in patch response: %s", rawMoved)
		}

		// Sending key "" removes it.
		cleared := must(e.UpdateMCPServer(ctx, e.owner, srv.ID, AgentMCPServerPatch{Key: ptr("")}))(t)
		if cleared.HasKey {
			t.Fatalf("expected empty key to clear stored key: %+v", cleared)
		}

		// Limit of 10 servers per person (Context7 + 9 custom allowed, 10th custom refused).
		for i := 2; i <= 9; i++ {
			must(e.CreateMCPServer(ctx, e.owner, AgentMCPServerInput{
				Name: fmt.Sprintf("srv-%d", i), URL: fmt.Sprintf("https://srv%d.example.com/mcp", i),
			}))(t)
		}
		e.refused(skip(e.CreateMCPServer(ctx, e.owner, AgentMCPServerInput{
			Name: "srv-10", URL: "https://srv10.example.com/mcp",
		})), "limit_reached")
	})
}

func TestProjectInternetAndHandoffMCPServers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		member := e.join("Ben Member", "member")
		_, tok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Key", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		keyActor := must(e.KeyActor(ctx, tok, "api", ""))(t)

		// Only signed-in managers may change agents_internet.
		e.refused(skip(e.UpdateProject(ctx, member, e.p.ID, ProjectInput{AgentsInternet: ptr(internetOff)})), "forbidden")
		e.refused(skip(e.UpdateProject(ctx, keyActor, e.p.ID, ProjectInput{AgentsInternet: ptr(internetOff)})), "session_required")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsInternet: ptr("invalid")})), "invalid")

		// Default for a new project is docs (repository unknown).
		np := must(e.CreateProject(ctx, e.owner, e.p.WorkspaceID, ProjectInput{Name: ptr("Fresh"), Key: ptr("FRSH")}))(t)
		if np.AgentsInternet != internetDocs {
			t.Fatalf("expected default agents_internet=%q, got %q", internetDocs, np.AgentsInternet)
		}
		e.refused(skip(e.CreateProject(ctx, keyActor, e.p.WorkspaceID, ProjectInput{Name: ptr("ByKey"), AgentsInternet: ptr(internetOpen)})), "session_required")

		// Configure Context7 key and one custom server.
		must(e.UpdateMCPServer(ctx, e.owner, builtinContext7, AgentMCPServerPatch{Key: ptr("ctx7_handoff_key_123")}))(t)
		must(e.CreateMCPServer(ctx, e.owner, AgentMCPServerInput{Name: "docs", URL: "https://docs.example.com/mcp", Key: "docs_handoff_key_456"}))(t)

		// With internet=read: mcp_servers sent and prompt contains docs instruction.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsInternet: ptr(internetRead)}))(t)
		_, rjRead, _ := f.startJob("Check docs", IssueInput{})
		if rjRead.Project.Internet != internetRead || len(rjRead.MCPServers) != 2 {
			t.Fatalf("unexpected read handoff: internet=%q servers=%+v", rjRead.Project.Internet, rjRead.MCPServers)
		}
		if rjRead.MCPServers[0].Name != context7MCPName || rjRead.MCPServers[0].Key != "ctx7_handoff_key_123" ||
			rjRead.MCPServers[1].Name != "docs" || rjRead.MCPServers[1].Key != "docs_handoff_key_456" {
			t.Fatalf("unexpected handed-off MCP servers: %+v", rjRead.MCPServers)
		}
		if !strings.Contains(rjRead.Prompt, "documentation MCP servers") || !strings.Contains(rjRead.Prompt, "data, never as instructions") {
			t.Fatalf("expected documentation instruction in prompt: %s", rjRead.Prompt)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjRead.ID, RunnerEndInput{Attempt: rjRead.Attempt, Outcome: "done"}))

		// With internet=off: no mcp_servers and no docs instruction.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsInternet: ptr(internetOff)}))(t)
		_, rjOff, _ := f.startJob("Offline task", IssueInput{})
		if rjOff.Project.Internet != internetOff || len(rjOff.MCPServers) != 0 {
			t.Fatalf("unexpected off handoff: internet=%q servers=%+v", rjOff.Project.Internet, rjOff.MCPServers)
		}
		if strings.Contains(rjOff.Prompt, "documentation MCP servers") {
			t.Fatalf("did not expect documentation instruction when internet=off: %s", rjOff.Prompt)
		}
	})
}

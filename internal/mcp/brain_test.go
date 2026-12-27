package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

func TestBrainToolsOnlyForJobKeys(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		s, owner := w.Service, w.owner

		// Regular key must not see brain tools.
		regular := connect(t, s, owner, service.APIKeyInput{Scopes: []string{service.ScopeRead, service.ScopeWrite}})
		for _, tool := range regular.tools() {
			if strings.HasPrefix(tool.Name, "brain_") {
				t.Fatalf("regular key saw brain tool %q", tool.Name)
			}
		}

		// Start a runner job to obtain an active job key.
		must(s.UpdateProject(ctx, owner, w.p.ID, service.ProjectInput{AgentsRun: ptr(true)}))(t)
		bot := must(s.CreateAgent(ctx, owner, w.ws, "Bot"))(t)
		code := must(s.CreateRunnerCode(ctx, owner))(t)
		paired := must(s.PairRunner(ctx, service.PairRunnerInput{Code: code.Code, Name: "Box"}, "192.0.2.1"))(t)
		ra := must(s.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
		must(s.SetAgentSetup(ctx, owner, bot.User.ID, service.AgentSetupInput{
			RunnerID: &paired.Runner.ID, Program: "codex", Enabled: true, WorksFor: "owner",
		}))(t)
		is := must(s.CreateIssue(ctx, owner, w.p.ID, service.IssueInput{Title: ptr("MCP brain test"), AssigneeID: &bot.User.ID}))(t)
		poll := must(s.PollRunner(ctx, ra, service.RunnerPollInput{Instance: "i1", Free: 1}))(t)
		if len(poll.Jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(poll.Jobs))
		}
		rj := poll.Jobs[0]
		must(s.PollRunner(ctx, ra, service.RunnerPollInput{
			Instance: "i1", Running: []service.RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, Free: 0,
		}))(t)

		jobActor := must(s.KeyActor(ctx, rj.Key, "mcp", ""))(t)
		srv := httptest.NewServer(Handler(s, func(context.Context) service.Actor { return jobActor }))
		t.Cleanup(srv.Close)
		jc := must(sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: srv.URL}, nil))(t)
		t.Cleanup(func() { jc.Close() })
		c := client{t, jc}

		var names []string
		for _, tool := range c.tools() {
			names = append(names, tool.Name)
		}
		for _, want := range []string{"brain_read", "brain_search", "brain_change"} {
			if !slices.Contains(names, want) {
				t.Fatalf("job key missing %s in tools: %v", want, names)
			}
		}

		out, ok := c.call("brain_change", map[string]any{
			"action": "add", "scope": "project", "issue": is.Key, "reason": "remember flag",
			"title": "Test flag", "body": "MCPBrainNeedle",
		})
		if !ok || !strings.Contains(out, "applied") {
			t.Fatalf("brain_change failed: ok=%v out=%s", ok, out)
		}
		found, ok := c.call("brain_search", map[string]any{"query": "MCPBrainNeedle"})
		if !ok || !strings.Contains(found, "Test flag") {
			t.Fatalf("brain_search failed: ok=%v out=%s", ok, found)
		}
	})
}

func TestAmbiguousAndBareIDThroughTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		s, owner := w.Service, w.owner

		// ambiguous passes through the service message instead of the hardcoded text.
		ws2 := must(s.CreateWorkspace(ctx, owner, service.WorkspaceInput{Name: ptr("Second"), Slug: ptr("second")}))(t)
		p2 := must(s.CreateProject(ctx, owner, ws2.ID, service.ProjectInput{Name: ptr("Nova Two"), Key: ptr("NOVA")}))(t)
		must(s.CreateIssue(ctx, owner, p2.ID, service.IssueInput{Title: ptr("Other One")}))(t)

		regular := connect(t, s, owner, service.APIKeyInput{Scopes: []string{service.ScopeRead, service.ScopeWrite}})
		ambTxt, ok := regular.call("get_task", map[string]any{"task_id": "NOVA-1"})
		ambTxt = strings.ReplaceAll(ambTxt, `\"`, `"`)
		if ok || !strings.Contains(ambTxt, `ambiguous: Several of your workspaces have an issue "NOVA-1"`) ||
			strings.Contains(ambTxt, "Several workspaces have a task with this key") {
			t.Fatalf("get_task ambiguous = ok=%v %s", ok, ambTxt)
		}

		// Bare id maps when a tool has exactly one *_id input and it is missing.
		must(s.UpdateProject(ctx, owner, w.p.ID, service.ProjectInput{AgentsRun: ptr(true)}))(t)
		bot := must(s.CreateAgent(ctx, owner, w.ws, "Bot"))(t)
		code := must(s.CreateRunnerCode(ctx, owner))(t)
		paired := must(s.PairRunner(ctx, service.PairRunnerInput{Code: code.Code, Name: "Box"}, "192.0.2.1"))(t)
		ra := must(s.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
		must(s.SetAgentSetup(ctx, owner, bot.User.ID, service.AgentSetupInput{
			RunnerID: &paired.Runner.ID, Program: "codex", Enabled: true, WorksFor: "owner",
		}))(t)
		is := must(s.CreateIssue(ctx, owner, w.p.ID, service.IssueInput{Title: ptr("Bare ID test"), AssigneeID: &bot.User.ID}))(t)
		poll := must(s.PollRunner(ctx, ra, service.RunnerPollInput{Instance: "i1", Free: 1}))(t)
		if len(poll.Jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(poll.Jobs))
		}
		rj := poll.Jobs[0]
		must(s.PollRunner(ctx, ra, service.RunnerPollInput{
			Instance: "i1", Running: []service.RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, Free: 0,
		}))(t)

		jobActor := must(s.KeyActor(ctx, rj.Key, "mcp", ""))(t)
		srv := httptest.NewServer(Handler(s, func(context.Context) service.Actor { return jobActor }))
		t.Cleanup(srv.Close)
		jc := must(sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: srv.URL}, nil))(t)
		t.Cleanup(func() { jc.Close() })
		c := client{t, jc}

		res := must(jc.CallTool(ctx, &sdk.CallToolParams{Name: "brain_change", Arguments: map[string]any{
			"action": "add", "scope": "project", "issue": is.Key, "reason": "test bare id",
			"title": "Bare ID note", "body": "MCPBareIDBody",
		}}))(t)
		if res.IsError {
			t.Fatalf("brain_change failed: %+v", res.Content)
		}
		var saved struct {
			NoteID string `json:"note_id"`
		}
		must(0, json.Unmarshal([]byte(res.Content[0].(*sdk.TextContent).Text), &saved))(t)
		if saved.NoteID == "" {
			t.Fatalf("brain_change did not return note_id: %s", res.Content[0].(*sdk.TextContent).Text)
		}

		if out, ok := c.call("brain_read", map[string]any{"id": saved.NoteID}); !ok || !strings.Contains(out, "MCPBareIDBody") {
			t.Fatalf("brain_read(id) failed: ok=%v out=%s", ok, out)
		}
		if out, ok := c.call("brain_read", map[string]any{"id": saved.NoteID, "note_id": saved.NoteID}); ok {
			t.Fatalf("brain_read(id + note_id) should fail, got %s", out)
		}
		if out, ok := c.call("brain_read", map[string]any{"id": saved.NoteID, "note": saved.NoteID}); ok {
			t.Fatalf("brain_read(id + note) should fail, got %s", out)
		}
		// get_task has two *_id inputs (task_id and question_id), so bare id stays refused.
		if out, ok := c.call("get_task", map[string]any{"id": is.Key}); ok {
			t.Fatalf("get_task(id) should fail with two *_id inputs, got %s", out)
		}
	})
}

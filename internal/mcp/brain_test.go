package mcp

import (
	"context"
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

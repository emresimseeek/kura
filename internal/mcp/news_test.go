package mcp

import (
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

func TestReleaseNewsAfterWaitingQuestionsAndWhoami(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		w.Version = "2.4.1"
		bot, _ := w.newAgentKeyActor("NewsBot", []string{service.ScopeRead, service.ScopeWrite})
		is := w.askForOwner(w.p.ID, "WAITING_FOR_NEWS_TEST")

		// Upgrade after bot's key was created on 2.4.1.
		w.Version = "2.4.2"
		cs := connectActor(t, w.Service, bot, "news-client", "2025-11-25")

		// First call on the project returns the waiting question notice ONLY (never release news together).
		res1 := must(cs.CallTool(ctx, &sdk.CallToolParams{
			Name:      "get_project",
			Arguments: map[string]any{"project": w.p.Key},
		}))(t)
		if len(res1.Content) != 2 {
			t.Fatalf("expected 2 content blocks on first call, got %d: %+v", len(res1.Content), res1.Content)
		}
		tail1 := res1.Content[1].(*sdk.TextContent).Text
		if !strings.Contains(tail1, is.Key) || strings.Contains(tail1, "Kura 2.4.2:") {
			t.Fatalf("waiting question notice must go first alone, got: %q", tail1)
		}

		// Second call receives the release news notice once.
		res2 := must(cs.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
		if len(res2.Content) != 2 {
			t.Fatalf("expected release news notice on second call, got %d: %+v", len(res2.Content), res2.Content)
		}
		tail2 := res2.Content[1].(*sdk.TextContent).Text
		if !strings.HasPrefix(tail2, "Kura 2.4.2:") {
			t.Fatalf("expected Kura 2.4.2 notice, got: %q", tail2)
		}
		if strings.Contains(res2.Content[0].(*sdk.TextContent).Text, `"news"`) {
			t.Fatalf("whoami without news: true must omit news: %s", res2.Content[0].(*sdk.TextContent).Text)
		}

		// Third call receives neither notice, and news: true returns the full agent notes.
		res3 := must(cs.CallTool(ctx, &sdk.CallToolParams{
			Name:      "whoami",
			Arguments: map[string]any{"news": true},
		}))(t)
		if len(res3.Content) != 1 {
			t.Fatalf("expected no repeated notice on third call, got %d: %+v", len(res3.Content), res3.Content)
		}
		body3 := res3.Content[0].(*sdk.TextContent).Text
		if !strings.Contains(body3, `"news":[`) || !strings.Contains(body3, `"version":"2.4.2"`) {
			t.Fatalf("expected full agent news from whoami(news: true), got: %s", body3)
		}

		// Runner job hears release news once per agent across distinct jobs/keys.
		w.Version = "2.4.1"
		runnerMember := must(w.CreateAgentWith(ctx, w.owner, w.ws, service.CreateAgentInput{Name: "JobNews", Type: "runner"}))(t)
		w.Version = "2.4.2"
		job1 := service.Actor{UserID: runnerMember.User.ID, AgentID: runnerMember.User.ID, Name: "JobNews", Kind: "agent", KeyID: "jk-1", JobID: "j-1", Scopes: []string{service.ScopeRead}}
		job2 := service.Actor{UserID: runnerMember.User.ID, AgentID: runnerMember.User.ID, Name: "JobNews", Kind: "agent", KeyID: "jk-2", JobID: "j-2", Scopes: []string{service.ScopeRead}}

		jr1 := connectActor(t, w.Service, job1, "runner", "2025-11-25")
		jRes1 := must(jr1.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
		if len(jRes1.Content) != 2 || !strings.HasPrefix(jRes1.Content[1].(*sdk.TextContent).Text, "Kura 2.4.2:") {
			t.Fatalf("expected runner job 1 to receive release news once, got: %+v", jRes1.Content)
		}
		jr2 := connectActor(t, w.Service, job2, "runner", "2025-11-25")
		jRes2 := must(jr2.CallTool(ctx, &sdk.CallToolParams{Name: "whoami"}))(t)
		if len(jRes2.Content) != 1 {
			t.Fatalf("expected runner job 2 not to repeat release news, got: %+v", jRes2.Content)
		}
	})
}

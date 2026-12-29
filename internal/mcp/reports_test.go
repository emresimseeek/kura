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

func TestReportToKuraTool(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		w.Service.DB.Q().Exec(ctx, `UPDATE users SET is_admin = TRUE WHERE id = ?`, w.owner.UserID)
		w.owner.IsAdmin = true

		toolNames := func(c client) []string {
			var out []string
			for _, tool := range c.tools() {
				out = append(out, tool.Name)
			}
			return out
		}

		// Hidden while no receiving project is set.
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		if slices.Contains(toolNames(c), "report_to_kura") {
			t.Fatal("report_to_kura must not be listed before a receiving project is set")
		}

		// Enable reporting: tool appears immediately and stays within the definition size budget.
		must(w.SetSettings(ctx, w.owner, service.SettingsInput{ReportsProjectID: &w.p.ID}))(t)
		cOn := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write", "delete"}})
		tools := cOn.tools()
		var names []string
		for _, tool := range tools {
			names = append(names, tool.Name)
		}
		if !slices.Contains(names, "report_to_kura") {
			t.Fatal("report_to_kura missing once receiving project is set")
		}
		if size := len(must(json.Marshal(tools))(t)); size > maxDefinitions {
			t.Errorf("tool definitions with report_to_kura = %d bytes, exceeds %d", size, maxDefinitions)
		}

		// Submit and list.
		createdText, ok := cOn.call("report_to_kura", map[string]any{"kind": "broken", "title": "Search typo", "body": "Details"})
		if !ok || !strings.Contains(createdText, `R-1`) || strings.Contains(createdText, "NOVA") {
			t.Fatalf("unexpected create response: ok=%v text=%s", ok, createdText)
		}
		listText, ok := cOn.call("report_to_kura", map[string]any{})
		if !ok || !strings.Contains(listText, `Search typo`) || !strings.Contains(listText, `received`) {
			t.Fatalf("unexpected list response: ok=%v text=%s", ok, listText)
		}

		// Read-only key can list own reports but cannot submit.
		ro := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read"}})
		if text, ok := ro.call("report_to_kura", map[string]any{}); !ok || !strings.Contains(text, `R-1`) {
			t.Fatalf("read-only list failed: ok=%v text=%s", ok, text)
		}
		if text, ok := ro.call("report_to_kura", map[string]any{"kind": "missing", "title": "Nope"}); ok || !strings.Contains(text, "forbidden") {
			t.Fatalf("read-only create should be refused: ok=%v text=%s", ok, text)
		}

		// Disabling hides it again immediately.
		must(w.SetSettings(ctx, w.owner, service.SettingsInput{ReportsProjectID: ptr("")}))(t)
		if slices.Contains(toolNames(cOn), "report_to_kura") {
			t.Fatal("report_to_kura must disappear once receiving project is cleared")
		}
		// decline_report is only offered to job keys, never regular keys.
		if slices.Contains(toolNames(cOn), "decline_report") {
			t.Fatal("decline_report must not be listed for non-job keys")
		}
		// A regular key calling decline_report is refused at the transport layer.
		if _, err := cOn.CallTool(ctx, &sdk.CallToolParams{Name: "decline_report", Arguments: map[string]any{"kind": "declined", "reason": "No"}}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Fatalf("non-job decline_report should be refused as unknown tool, got err=%v", err)
		}
	})
}

func TestDeclineAndAnswerReportTools(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		s, owner := w.Service, w.owner
		s.DB.Q().Exec(ctx, `UPDATE users SET is_admin = TRUE WHERE id = ?`, owner.UserID)
		owner.IsAdmin = true

		must(s.UpdateProject(ctx, owner, w.p.ID, service.ProjectInput{AgentsRun: ptr(true)}))(t)
		bot := must(s.CreateAgent(ctx, owner, w.ws, "Lead"))(t)
		code := must(s.CreateRunnerCode(ctx, owner))(t)
		paired := must(s.PairRunner(ctx, service.PairRunnerInput{Code: code.Code, Name: "Box"}, "192.0.2.1"))(t)
		ra := must(s.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
		must(s.SetAgentSetup(ctx, owner, bot.User.ID, service.AgentSetupInput{
			RunnerID: &paired.Runner.ID, Program: "codex", Enabled: true, WorksFor: "owner",
		}))(t)
		must(s.CreateTeamNode(ctx, owner, w.p.ID, service.TeamNodeInput{Role: "Lead", AgentID: bot.User.ID}))(t)
		must(s.SetSettings(ctx, owner, service.SettingsInput{ReportsProjectID: &w.p.ID}))(t)

		senderClient := connect(t, s, owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		if text, ok := senderClient.call("report_to_kura", map[string]any{"kind": "missing", "title": "Dark mode option"}); !ok || !strings.Contains(text, "R-1") {
			t.Fatalf("create report failed: ok=%v text=%s", ok, text)
		}

		// Runner polls the report job and gets decline_report on the job key.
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

		var jobTools []string
		for _, tool := range c.tools() {
			jobTools = append(jobTools, tool.Name)
		}
		if !slices.Contains(jobTools, "decline_report") {
			t.Fatalf("decline_report missing on report job key: %v", jobTools)
		}
		if slices.Contains(jobTools, "report_to_kura") {
			t.Fatalf("report_to_kura must not be offered to confined job key")
		}

		// Ask a question on the report issue and answer via report_to_kura.
		if text, ok := c.call("ask_question", map[string]any{"task_id": rj.Issue.Key, "question": "Which screen?"}); !ok {
			t.Fatalf("ask_question on report failed: %s", text)
		}
		if text, ok := senderClient.call("report_to_kura", map[string]any{"number": 1, "answer": "The settings screen"}); !ok || !strings.Contains(strings.ReplaceAll(text, `\"`, `"`), `"open_question":""`) {
			t.Fatalf("report_to_kura answer failed: ok=%v text=%s", ok, text)
		} else if strings.Contains(text, `": R-1`) {
			t.Fatalf("waiting notice missing report label: %s", text)
		}

		// A person's question and the agent's question can both be open and answered individually by question_id.
		pq := must(s.AskReportSender(ctx, owner, rj.Issue.ID, service.ReportQuestionInput{Body: "Which theme?"}))(t)
		aqText, ok := c.call("ask_question", map[string]any{"task_id": rj.Issue.Key, "question": "Which button?"})
		if !ok {
			t.Fatalf("second ask_question failed: %s", aqText)
		}
		if errText, ok := senderClient.call("report_to_kura", map[string]any{"number": 1, "answer": "Dark"}); ok || !strings.Contains(errText, "several_questions") {
			t.Fatalf("expected several_questions without question_id: ok=%v text=%s", ok, errText)
		}
		if text, ok := senderClient.call("report_to_kura", map[string]any{"number": 1, "question_id": pq.ID, "answer": "Dark"}); !ok || !strings.Contains(strings.ReplaceAll(text, `\"`, `"`), `"open_questions":[{`) {
			t.Fatalf("answering person question by question_id failed: ok=%v text=%s", ok, text)
		}

		// Decline the report via decline_report (without echoing the reason).
		decText, ok := c.call("decline_report", map[string]any{"kind": "exists", "reason": "Already available in Display settings"})
		if !ok || !strings.Contains(strings.ReplaceAll(decText, `\"`, `"`), `"status":"declined"`) || !strings.Contains(strings.ReplaceAll(decText, `\"`, `"`), `"kind":"exists"`) || strings.Contains(decText, "Already available in Display settings") {
			t.Fatalf("decline_report failed: ok=%v text=%s", ok, decText)
		}
		listText, ok := senderClient.call("report_to_kura", map[string]any{})
		if !ok || !strings.Contains(strings.ReplaceAll(listText, `\"`, `"`), `"state":"declined"`) || !strings.Contains(listText, "Already available in Display settings") {
			t.Fatalf("sender list after decline unexpected: ok=%v text=%s", ok, listText)
		}
		// Confined job key cannot read the Declined reports wiki page created by decline_report.
		var dec struct {
			PageID string `json:"page_id"`
		}
		var content []struct {
			Text string `json:"text"`
		}
		must(0, json.Unmarshal([]byte(decText), &content))(t)
		must(0, json.Unmarshal([]byte(content[0].Text), &dec))(t)
		if text, ok := c.call("get_page", map[string]any{"page_id": dec.PageID}); ok || !strings.Contains(text, "outside_scope") {
			t.Fatalf("confined job key read declined page: ok=%v text=%s", ok, text)
		}
	})
}

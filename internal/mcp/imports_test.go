package mcp

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/jira/jiratest"
	"github.com/emresimseeek/kura/internal/service"
)

// fakeJira is a Jira with one project of one issue, on an address that this server may reach.
func (w *world) fakeJira(t *testing.T) *jiratest.Fake {
	t.Helper()
	fake := jiratest.New(jira.KindCloud)
	task := jira.IssueType{ID: "2", Name: "Task"}
	todo := jira.Status{ID: "s1", Name: "Todo", StatusCategory: jira.StatusCategory{Key: "new"}}
	fake.AddProject(jira.Project{ID: "p-ops", Key: "OPS", Name: "Ops"})
	fake.SetIssueTypes("OPS", []jira.IssueType{task})
	fake.SetStatuses("OPS", []jira.IssueTypeWithStatuses{{ID: "2", Name: "Task", Statuses: []jira.Status{todo}}})
	fake.AddIssue("OPS", jiratest.FakeIssue{
		ID: "1", Key: "OPS-1",
		Fields: map[string]any{"summary": "One", "issuetype": task, "status": todo, "created": "2026-01-01T00:00:00Z", "updated": "2026-01-01T00:00:00Z"},
	})
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	fake.SetBaseURL(srv.URL)
	w.Cfg.ImportPrivateHosts = []string{strings.TrimPrefix(srv.URL, "http://")}
	return fake
}

func TestJiraImportThroughTheTool(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		fake := w.fakeJira(t)
		c := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		var answers strings.Builder
		use := func(args map[string]any, want ...string) map[string]any {
			t.Helper()
			res := must(c.CallTool(ctx, &sdk.CallToolParams{Name: "jira_import", Arguments: args}))(t)
			text := string(must(json.Marshal(res))(t))
			answers.WriteString(text)
			plain := strings.ReplaceAll(text, `\"`, `"`)
			for _, part := range want {
				if !strings.Contains(plain, part) {
					t.Errorf("%v says %s, want %s", args, text, part)
				}
			}
			var out map[string]any
			if !res.IsError {
				must(0, json.Unmarshal(must(json.Marshal(res.StructuredContent))(t), &out))(t)
			}
			return out
		}
		// The test turns the imports itself, so nothing runs while a call looks.
		turns := func() {
			t.Helper()
			for range 20 {
				if !must(w.RunNextImport(ctx))(t) {
					return
				}
			}
			t.Fatal("the import did not end within 20 turns")
		}

		use(map[string]any{"do": "check", "jira_key": "OPS"}, "takes no token", "/settings/w/", "/transfer/jira",
			"jira-token.txt", "http://kura.test/api/v1/workspaces/"+w.ws+"/import-connections")
		conn := must(w.ConnectImport(ctx, w.owner, w.ws, service.ImportConnectionInput{
			Kind: service.ImportSourceJiraCloud, Address: fake.BaseURL(), Account: fake.Email(), Token: fake.Token(),
		}))(t)
		use(map[string]any{"do": "check"}, `"from":"jira"`, "OPS · Ops")
		use(map[string]any{"do": "check", "jira_key": "OPS", "mapping": map[string]any{"colour": "red"}}, "invalid: mapping")
		use(map[string]any{"do": "start"}, "needs import")
		use(map[string]any{"do": "delete"}, "do is one of")

		id := use(map[string]any{"do": "check", "jira_key": "ops"}, `"from":"jira"`, `"state":"running"`)["import"]
		turns()
		use(map[string]any{"do": "progress", "import": id}, `"state":"done"`, `"ready":true`, `"name":"Task"`, `"category":"todo"`)
		use(map[string]any{"do": "start", "import": id, "mapping": map[string]any{"outside": false}}, "session_required")

		run := use(map[string]any{"do": "start", "import": id, "mapping": map[string]any{"target_key": "OPSX"}}, `"target_key":"OPSX"`)["import"]
		use(map[string]any{"do": "stop", "import": run}, `"state":"stopped"`)
		use(map[string]any{"do": "resume", "import": run}, `"state":"running"`)
		turns()
		use(map[string]any{"do": "progress", "import": run}, `"state":"done"`, "report tells")
		use(map[string]any{"do": "report", "import": run}, `"from":"jira"`, "issues: 1 in Jira, 1 imported")
		use(map[string]any{"do": "progress"}, `"imports":[`, "OPS · Ops")

		// The token went with the last import of its connection.
		use(map[string]any{"do": "check", "jira_key": "OPS"}, "import_token_missing",
			"-X PUT", "/api/v1/import-connections/"+conn.ID+"/token")
		if strings.Contains(answers.String(), fake.Token()) {
			t.Error("an answer has the token of Jira")
		}

		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Other"), Key: ptr("OTHER")}))(t)
		for code, key := range map[string]service.APIKeyInput{
			"This key can only read":   {Scopes: []string{"read"}},
			"right to create projects": {Scopes: []string{"read", "write"}, ProjectIDs: []string{other.ID}},
		} {
			refused := connect(t, w.Service, w.owner, key)
			for _, args := range []map[string]any{{"do": "progress"}, {"do": "check", "jira_key": "OPS"}} {
				if text, ok := refused.call("jira_import", args); ok || !strings.Contains(text, "forbidden") || !strings.Contains(text, code) {
					t.Errorf("%v with %v says %s", args, key, text)
				}
			}
			for _, do := range []string{"progress", "stop", "report"} {
				if text, ok := refused.call("jira_import", map[string]any{"do": do, "import": run}); ok {
					t.Errorf("%s with %v says %s", do, key, text)
				}
			}
		}
	})
}

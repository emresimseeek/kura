package mcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

func TestJobDeleteTaskRelation(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		lead := must(w.CreateAgent(ctx, w.owner, w.ws, "Lead"))(t)
		coder := must(w.CreateAgent(ctx, w.owner, w.ws, "Coder"))(t)

		// Issue keys before switching the test agents to runner accounts.
		_, leadTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			Name: "LeadJob", UserID: lead.User.ID, Scopes: []string{service.ScopeRead, service.ScopeWrite}, ProjectIDs: []string{w.p.ID},
		})
		must(leadTok, err)(t)
		leadKey := must(w.KeyActor(ctx, leadTok, "mcp", ""))(t)
		_, coderTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			Name: "CoderJob", UserID: coder.User.ID, Scopes: []string{service.ScopeRead, service.ScopeWrite}, ProjectIDs: []string{w.p.ID},
		})
		must(coderTok, err)(t)
		coderKey := must(w.KeyActor(ctx, coderTok, "mcp", ""))(t)

		for _, id := range []string{lead.User.ID, coder.User.ID} {
			must(0, w.DB.Q().Exec(ctx, `UPDATE users SET agent_type = 'runner' WHERE id = ?`, id))(t)
		}
		nLead := must(w.CreateTeamNode(ctx, w.owner, w.p.ID, service.TeamNodeInput{Role: "Lead", AgentID: lead.User.ID}))(t)
		must(w.CreateTeamNode(ctx, w.owner, w.p.ID, service.TeamNodeInput{Role: "Coder", AgentID: coder.User.ID, ParentID: &nLead.ID}))(t)

		// Active job key for lead (read, write — no delete scope).
		leadJobID := store.NewID()
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, key_id, program, reason, state, attempt, detail, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'running', 1, '', 1)`,
			leadJobID, lead.User.ID, w.args["task_id"], w.p.ID, leadKey.KeyID))(t)
		leadJob := must(w.KeyActor(ctx, leadTok, "mcp", ""))(t)
		if leadJob.JobID != leadJobID {
			t.Fatalf("expected JobID %s, got %q", leadJobID, leadJob.JobID)
		}

		// Active outside job key for coder (outside_issue = true).
		coderJobID := store.NewID()
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, key_id, program, reason, state, attempt, detail, outside_issue, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'running', 1, '', TRUE, 1)`,
			coderJobID, coder.User.ID, w.args["target_task_id"], w.p.ID, coderKey.KeyID))(t)
		outsideJob := must(w.KeyActor(ctx, coderTok, "mcp", ""))(t)
		if !outsideJob.JobOutside {
			t.Fatal("expected outside job actor")
		}

		// Job key with read scope only.
		readOnlyJob := leadJob
		readOnlyJob.Scopes = []string{service.ScopeRead}

		jobClient := client{t, connectActor(t, w.Service, leadJob, "test", "")}
		outsideClient := client{t, connectActor(t, w.Service, outsideJob, "test", "")}
		readJobClient := client{t, connectActor(t, w.Service, readOnlyJob, "test", "")}
		_, writeTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			Name: "WriteKey", Scopes: []string{service.ScopeRead, service.ScopeWrite},
		})
		must(writeTok, err)(t)
		writeKey := must(w.KeyActor(ctx, writeTok, "mcp", ""))(t)
		writeClient := client{t, connectActor(t, w.Service, writeKey, "test", "")}
		readClient := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{service.ScopeRead}})
		fullClient := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{service.ScopeRead, service.ScopeWrite, service.ScopeDelete}})

		hasTool := func(c client, name string) *sdk.Tool {
			for _, tool := range c.tools() {
				if tool.Name == name {
					return tool
				}
			}
			return nil
		}

		unlinkTool := hasTool(jobClient, "delete_task_relation")
		if unlinkTool == nil {
			t.Fatal("normal job key should be offered delete_task_relation")
		}
		if unlinkTool.Annotations == nil || unlinkTool.Annotations.ReadOnlyHint || unlinkTool.Annotations.DestructiveHint == nil || !*unlinkTool.Annotations.DestructiveHint {
			t.Errorf("unexpected delete_task_relation annotations: %+v", unlinkTool.Annotations)
		}
		for _, tool := range jobClient.tools() {
			if strings.HasPrefix(tool.Name, "delete_") && tool.Name != "delete_task_relation" {
				t.Errorf("job key must not be offered %s", tool.Name)
			}
		}
		for label, c := range map[string]client{
			"outside job":   outsideClient,
			"read-only job": readJobClient,
			"write key":     writeClient,
			"read key":      readClient,
		} {
			if hasTool(c, "delete_task_relation") != nil {
				t.Errorf("%s must not be offered delete_task_relation", label)
			}
		}
		if hasTool(fullClient, "delete_task_relation") == nil {
			t.Error("key with delete scope must still be offered delete_task_relation")
		}

		// Lead job removes a relation created by coder and history reports both sides with keys.
		three := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Three")}))(t)
		rel := must(w.LinkIssue(ctx, coderKey, w.args["task_id"].(string), "blocks", three.ID))(t)
		for label, c := range map[string]client{"outside job": outsideClient, "non-job write key": writeClient} {
			if res, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "delete_task_relation", Arguments: map[string]any{"relation_id": rel.ID}}); err == nil && !res.IsError {
				t.Errorf("%s removed relation", label)
			}
		}
		if text, ok := jobClient.call("delete_task_relation", map[string]any{"relation_id": rel.ID}); !ok {
			t.Fatalf("lead job failed to remove coder relation: %s", text)
		}
		// Unoffered calls by outside job and non-job write key are recorded as forbidden.
		must(0, w.FlushCalls(ctx))(t)
		for label, keyID := range map[string]string{"outside job": outsideJob.KeyID, "non-job write key": writeKey.KeyID} {
			var status string
			must(0, w.DB.Q().Get(ctx, &status, `SELECT status FROM api_key_calls WHERE api_key_id = ? AND action = 'delete_task_relation' ORDER BY created_at DESC LIMIT 1`, keyID))(t)
			if status != "forbidden" {
				t.Errorf("%s delete_task_relation call status = %q, want forbidden", label, status)
			}
		}

		checkActivity := func(taskKey, wantFrom string) {
			t.Helper()
			text, ok := jobClient.call("list_task_activity", map[string]any{"task_id": taskKey})
			if !ok {
				t.Fatalf("list_task_activity(%s) failed: %s", taskKey, text)
			}
			var content []struct {
				Text string `json:"text"`
			}
			must(0, json.Unmarshal([]byte(text), &content))(t)
			var res struct {
				Activity []activity `json:"activity"`
			}
			must(0, json.Unmarshal([]byte(content[0].Text), &res))(t)
			if !slices.ContainsFunc(res.Activity, func(ev activity) bool {
				return ev.Field == "links" && ev.From == wantFrom && ev.Actor == "Lead · Olga"
			}) {
				t.Errorf("list_task_activity(%s) missing links from=%q actor=Lead · Olga: %+v", taskKey, wantFrom, res.Activity)
			}
		}
		checkActivity("NOVA-1", "blocks "+three.Key)
		checkActivity(three.Key, "blocked_by NOVA-1")

		// A person's relation stays refused for the job key.
		personRel := must(w.LinkIssue(ctx, w.owner, "NOVA-1", "relates", "NOVA-2"))(t)
		if text, ok := jobClient.call("delete_task_relation", map[string]any{"relation_id": personRel.ID}); ok || !strings.Contains(text, "forbidden:") || !strings.Contains(text, "person") {
			t.Errorf("person relation refusal = ok=%v text=%s", ok, text)
		}

		// Limited key cannot see hidden project's key or UUID in list_task_activity.
		other := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Hidden"), Key: ptr("HID")}))(t)
		hiddenIssue := must(w.CreateIssue(ctx, w.owner, other.ID, service.IssueInput{Title: ptr("Secret")}))(t)
		cross := must(w.LinkIssue(ctx, w.owner, "NOVA-1", "blocks", hiddenIssue.ID))(t)
		must(0, w.UnlinkIssues(ctx, w.owner, cross.ID))(t)
		limited := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{service.ScopeRead}, ProjectIDs: []string{w.p.ID}})
		text, ok := limited.call("list_task_activity", map[string]any{"task_id": "NOVA-1"})
		if !ok {
			t.Fatalf("limited list_task_activity failed: %s", text)
		}
		var content []struct {
			Text string `json:"text"`
		}
		must(0, json.Unmarshal([]byte(text), &content))(t)
		var res struct {
			Activity []activity `json:"activity"`
		}
		must(0, json.Unmarshal([]byte(content[0].Text), &res))(t)
		if len(res.Activity) == 0 || res.Activity[0].Field != "links" || res.Activity[0].From != "blocks" {
			t.Errorf("limited list_task_activity removal entry = %+v, want field=links from=blocks", res.Activity)
		}
		if strings.Contains(res.Activity[0].From, "HID-1") || strings.Contains(res.Activity[0].From, hiddenIssue.ID) {
			t.Errorf("limited list_task_activity leaked hidden issue in removal: %+v", res.Activity[0])
		}
	})
}

package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

func TestWriteToolsOmitEchoedText(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		ownerClient := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})

		decode := func(name string, args map[string]any) (string, map[string]any) {
			t.Helper()
			res := must(ownerClient.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args}))(t)
			if res.IsError {
				t.Fatalf("%s failed: %s", name, res.Content[0].(*sdk.TextContent).Text)
			}
			raw := res.Content[0].(*sdk.TextContent).Text
			var out map[string]any
			must(0, json.Unmarshal([]byte(raw), &out))(t)
			return raw, out
		}
		assertAbsent := func(label, raw, needle string) {
			t.Helper()
			if strings.Contains(raw, needle) {
				t.Errorf("%s echoed %q: %s", label, needle, raw)
			}
		}

		// Projects omit description on create and update.
		const projDesc = "LONG_PROJECT_DESCRIPTION_NEEDLE"
		projRaw, proj := decode("create_project", map[string]any{"name": "Brief", "key": "BRIEF", "description": projDesc})
		assertAbsent("create_project", projRaw, projDesc)
		if proj["id"] == "" || proj["key"] != "BRIEF" {
			t.Errorf("create_project metadata missing: %+v", proj)
		}
		updProjRaw, updProj := decode("update_project", map[string]any{"project": "BRIEF", "description": projDesc + "_2"})
		assertAbsent("update_project", updProjRaw, projDesc)
		if updProj["id"] != proj["id"] {
			t.Errorf("update_project id = %v, want %v", updProj["id"], proj["id"])
		}

		// Sprints omit goal on create and update.
		const sprintGoal = "LONG_SPRINT_GOAL_NEEDLE"
		spRaw, sp := decode("create_sprint", map[string]any{"project": "NOVA", "name": "Sprint X", "goal": sprintGoal})
		assertAbsent("create_sprint", spRaw, sprintGoal)
		if sp["id"] == "" || sp["state"] != "planned" {
			t.Errorf("create_sprint metadata missing: %+v", sp)
		}
		updSpRaw, _ := decode("update_sprint", map[string]any{"project": "NOVA", "sprint": "Sprint X", "goal": sprintGoal + "_2"})
		assertAbsent("update_sprint", updSpRaw, sprintGoal)

		// Time entries omit note on create and update.
		const timeNote = "LONG_TIME_NOTE_NEEDLE"
		teRaw, te := decode("create_time_entry", map[string]any{"task_id": "NOVA-1", "minutes": 15, "note": timeNote})
		assertAbsent("create_time_entry", teRaw, timeNote)
		if te["id"] == "" || te["seconds"] != float64(900) || te["started_at"] == "" {
			t.Errorf("create_time_entry metadata missing: %+v", te)
		}
		updTeRaw, _ := decode("update_time_entry", map[string]any{"time_entry_id": te["id"], "note": timeNote + "_2"})
		assertAbsent("update_time_entry", updTeRaw, timeNote)

		// Page templates omit body and section guidance while keeping heading/required.
		const tplBody = "## Scope\nTEMPLATE_GUIDANCE_NEEDLE\n"
		tplRaw, tpl := decode("save_page_template", map[string]any{"project": "NOVA", "name": "Spec", "body": tplBody})
		assertAbsent("save_page_template", tplRaw, "TEMPLATE_GUIDANCE_NEEDLE")
		if tpl["id"] == "" || !strings.Contains(tplRaw, `"heading":"Scope"`) {
			t.Errorf("save_page_template metadata missing: %s", tplRaw)
		}

		// Task and page comments omit body on create and update.
		const commentBody = "LONG_COMMENT_BODY_NEEDLE"
		tcRaw, tc := decode("create_task_comment", map[string]any{"task_id": "NOVA-1", "body": commentBody})
		assertAbsent("create_task_comment", tcRaw, commentBody)
		if tc["id"] == "" || tc["created_at"] == "" {
			t.Errorf("create_task_comment metadata missing: %+v", tc)
		}
		utRaw, ut := decode("update_task_comment", map[string]any{"comment_id": tc["id"], "body": commentBody + "_EDITED"})
		assertAbsent("update_task_comment", utRaw, commentBody)
		if ut["id"] != tc["id"] || ut["edited_at"] == "" {
			t.Errorf("update_task_comment metadata missing: %+v", ut)
		}
		pageID := w.args["page_id"].(string)
		pcRaw, pc := decode("create_page_comment", map[string]any{"page_id": pageID, "body": commentBody + "_PAGE"})
		assertAbsent("create_page_comment", pcRaw, commentBody)
		if pc["id"] == "" || pc["created_at"] == "" {
			t.Errorf("create_page_comment metadata missing: %+v", pc)
		}

		// claim_task returns linked page id/title without body; get_task include pages returns body.
		const pageBody = "LINKED_PAGE_BODY_NEEDLE"
		linkedPage := must(w.CreatePage(ctx, w.owner, w.p.SpaceID, service.NewPageInput{Title: "Design Doc", Body: ptr(pageBody)}))(t)
		must(0, w.LinkPageIssue(ctx, w.owner, linkedPage.ID, "NOVA-1"))(t)
		claimRaw, claimed := decode("claim_task", map[string]any{"task_id": "NOVA-1"})
		assertAbsent("claim_task", claimRaw, pageBody)
		pages, _ := claimed["task"].(map[string]any)["pages"].([]any)
		if len(pages) != 1 || pages[0].(map[string]any)["id"] != linkedPage.ID || pages[0].(map[string]any)["title"] != "Design Doc" {
			t.Errorf("claim_task pages = %+v", pages)
		}
		getRaw, _ := decode("get_task", map[string]any{"task_id": "NOVA-1", "include": []string{"pages"}})
		if !strings.Contains(getRaw, pageBody) {
			t.Errorf("get_task include pages missing page body: %s", getRaw)
		}

		// Question note, ask_question withdraw, and decide_plan omit echoed texts.
		bobID := store.NewID()
		must(0, w.DB.Q().Insert(ctx, "users", "id, kind, email, name, created_at, updated_at", bobID, "human", "bob@example.com", "Bob", 1, 1))(t)
		must(0, w.DB.Q().Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", w.ws, bobID, "member", 1))(t)
		bob := service.Actor{UserID: bobID, Name: "Bob", Kind: "human", Via: "web"}
		aliceBot := must(w.CreateAgent(ctx, w.owner, w.ws, "AliceBot"))(t)
		bobBot := must(w.CreateAgent(ctx, bob, w.ws, "BobBot"))(t)
		cAlice := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: aliceBot.User.ID, Scopes: []string{"read", "write"}})
		cBob := connect(t, w.Service, bob, service.APIKeyInput{UserID: bobBot.User.ID, Scopes: []string{"read", "write"}})

		callFor := func(c client, name string, args map[string]any) (string, map[string]any) {
			t.Helper()
			res := must(c.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args}))(t)
			if res.IsError {
				t.Fatalf("%s failed: %s", name, res.Content[0].(*sdk.TextContent).Text)
			}
			raw := res.Content[0].(*sdk.TextContent).Text
			var out map[string]any
			must(0, json.Unmarshal([]byte(raw), &out))(t)
			return raw, out
		}
		const qBody = "QUESTION_BODY_NEEDLE"
		const qExpl = "QUESTION_EXPLANATION_NEEDLE"
		const qNote = "QUESTION_NOTE_NEEDLE"
		const qNote2 = "QUESTION_NOTE_SECOND_NEEDLE"
		askRaw, askOut := callFor(cAlice, "ask_question", map[string]any{
			"project": "NOVA", "to": "Bob", "question": qBody, "explanation": qExpl, "options": []string{"Alpha", "Beta"},
		})
		assertAbsent("ask_question", askRaw, qBody)
		assertAbsent("ask_question", askRaw, qExpl)
		assertAbsent("ask_question", askRaw, "Alpha")
		qID := askOut["question"].(map[string]any)["id"].(string)

		note1Raw, note1 := callFor(cAlice, "answer_question", map[string]any{"question_id": qID, "answer": qNote, "note": true})
		assertAbsent("answer_question note 1", note1Raw, qBody)
		assertAbsent("answer_question note 1", note1Raw, qNote)
		texts1, _ := note1["question"].(map[string]any)["texts"].([]any)
		if len(texts1) != 1 || texts1[0].(map[string]any)["id"] == "" || texts1[0].(map[string]any)["at"] == "" {
			t.Errorf("answer_question note 1 texts = %+v", texts1)
		}
		callFor(cBob, "answer_question", map[string]any{"question_id": qID, "answer": "Alpha"})
		note2Raw, note2 := callFor(cAlice, "answer_question", map[string]any{"question_id": qID, "answer": qNote2, "note": true})
		assertAbsent("answer_question note 2", note2Raw, qBody)
		assertAbsent("answer_question note 2", note2Raw, qNote)
		assertAbsent("answer_question note 2", note2Raw, qNote2)
		assertAbsent("answer_question note 2", note2Raw, "Alpha")
		texts2, _ := note2["question"].(map[string]any)["texts"].([]any)
		if len(texts2) != 1 || texts2[0].(map[string]any)["id"] == texts1[0].(map[string]any)["id"] {
			t.Errorf("answer_question note 2 texts = %+v, want only new text", texts2)
		}

		// ask_question withdraw omits question body.
		const wBody = "WITHDRAW_BODY_NEEDLE"
		_, wAsk := callFor(cAlice, "ask_question", map[string]any{"project": "NOVA", "to": "Bob", "question": wBody, "options": []string{"One", "Two"}})
		wqID := wAsk["question"].(map[string]any)["id"].(string)
		wdRaw, _ := callFor(cAlice, "ask_question", map[string]any{"question_id": wqID, "withdraw": true})
		assertAbsent("ask_question withdraw", wdRaw, wBody)

		// decide_plan omits plan body and decision note.
		const planBody = "LONG_PLAN_BODY_NEEDLE"
		const planNote = "PLAN_DECISION_NOTE_NEEDLE"
		callFor(cAlice, "claim_task", map[string]any{"task_id": "NOVA-2"})
		_, pAsk := callFor(cAlice, "ask_question", map[string]any{"task_id": "NOVA-2", "to": "Bob", "plan": planBody})
		pID := pAsk["plan"].(map[string]any)["id"].(string)
		decRaw, dec := callFor(cBob, "decide_plan", map[string]any{"question_id": pID, "decision": "send_back", "note": planNote})
		assertAbsent("decide_plan", decRaw, planBody)
		assertAbsent("decide_plan", decRaw, planNote)
		if dec["plan"].(map[string]any)["state"] != "sent_back" {
			t.Errorf("decide_plan state = %+v", dec)
		}
	})
}

func TestRunnerWriteToolsOmitEchoedText(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		s, owner := w.Service, w.owner
		must(s.UpdateProject(ctx, owner, w.p.ID, service.ProjectInput{AgentsRun: ptr(true)}))(t)
		lead := must(s.CreateAgent(ctx, owner, w.ws, "Lead"))(t)
		worker := must(s.CreateAgent(ctx, owner, w.ws, "Worker"))(t)
		code := must(s.CreateRunnerCode(ctx, owner))(t)
		paired := must(s.PairRunner(ctx, service.PairRunnerInput{Code: code.Code, Name: "Box"}, "192.0.2.1"))(t)
		ra := must(s.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
		for _, id := range []string{lead.User.ID, worker.User.ID} {
			must(s.SetAgentSetup(ctx, owner, id, service.AgentSetupInput{
				RunnerID: &paired.Runner.ID, Program: "codex", Enabled: true, WorksFor: "owner",
			}))(t)
		}
		nLead := must(s.CreateTeamNode(ctx, owner, w.p.ID, service.TeamNodeInput{Role: "Lead", AgentID: lead.User.ID}))(t)
		must(s.CreateTeamNode(ctx, owner, w.p.ID, service.TeamNodeInput{Role: "Worker", AgentID: worker.User.ID, ParentID: &nLead.ID}))(t)
		is := must(s.CreateIssue(ctx, owner, w.p.ID, service.IssueInput{Title: ptr("Team write test"), AssigneeID: &lead.User.ID}))(t)

		poll := must(s.PollRunner(ctx, ra, service.RunnerPollInput{Instance: "i1", Free: 1}))(t)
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

		decode := func(name string, args map[string]any) (string, map[string]any) {
			t.Helper()
			res := must(c.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args}))(t)
			if res.IsError {
				t.Fatalf("%s failed: %s", name, res.Content[0].(*sdk.TextContent).Text)
			}
			raw := res.Content[0].(*sdk.TextContent).Text
			var out map[string]any
			must(0, json.Unmarshal([]byte(raw), &out))(t)
			return raw, out
		}

		// message_agent with delivery == nil omits body and formats created_at as ISO 8601.
		const msgText = "RUNNER_MESSAGE_BODY_NEEDLE"
		msgRaw, msg := decode("message_agent", map[string]any{"to": worker.User.ID, "task": is.Key, "text": msgText})
		if strings.Contains(msgRaw, msgText) {
			t.Errorf("message_agent echoed text: %s", msgRaw)
		}
		cm := msg["comment"].(map[string]any)
		createdAt, _ := cm["created_at"].(string)
		if cm["id"] == "" || cm["issue_id"] != is.ID || !strings.Contains(createdAt, "T") {
			t.Errorf("message_agent comment = %+v", cm)
		}

		// propose_agent omits instructions and reason.
		const instr = "PROPOSAL_INSTRUCTIONS_NEEDLE"
		const reason = "PROPOSAL_REASON_NEEDLE"
		propRaw, prop := decode("propose_agent", map[string]any{
			"project": "NOVA", "role": "Docs", "program": "codex", "instructions": instr, "reason": reason,
		})
		if strings.Contains(propRaw, instr) || strings.Contains(propRaw, reason) {
			t.Errorf("propose_agent echoed text: %s", propRaw)
		}
		propCreated, _ := prop["created_at"].(string)
		if prop["id"] == "" || prop["state"] != "open" || !strings.Contains(propCreated, "T") {
			t.Errorf("propose_agent metadata = %+v", prop)
		}

		// review_task omits findings on a review job.
		must(s.UpdateProject(ctx, owner, w.p.ID, service.ProjectInput{AgentsReviewerID: &lead.User.ID}))(t)
		must(0, s.RunnerEnd(ctx, ra, rj.ID, service.RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))(t)
		revStatus := w.p.Statuses[2].ID
		for _, st := range w.p.Statuses {
			if st.Category == "in_progress" && st.Name == "In Review" {
				revStatus = st.ID
			}
		}
		revIssue := must(s.CreateIssue(ctx, owner, w.p.ID, service.IssueInput{Title: ptr("Review me"), AssigneeID: &worker.User.ID}))(t)
		must(0, w.DB.Q().Exec(ctx, `UPDATE issues SET status_id = ? WHERE id = ?`, revStatus, revIssue.ID))(t)
		revJobID := store.NewID()
		must(0, w.DB.Q().Exec(ctx, `INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, head_sha, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'review', 'queued', 0, '', 'abc123', 1)`, revJobID, lead.User.ID, revIssue.ID, w.p.ID, paired.Runner.ID))(t)
		revPoll := must(s.PollRunner(ctx, ra, service.RunnerPollInput{Instance: "i1", Free: 5}))(t)
		var revJob *service.RunnerJob
		for i := range revPoll.Jobs {
			if revPoll.Jobs[i].ID == revJobID {
				revJob = &revPoll.Jobs[i]
			}
		}
		if revJob == nil {
			t.Fatalf("did not receive review job %s (got %d jobs)", revJobID, len(revPoll.Jobs))
		}
		must(s.PollRunner(ctx, ra, service.RunnerPollInput{
			Instance: "i1", Running: []service.RunnerRunningRef{{Job: revJob.ID, Attempt: revJob.Attempt}}, Free: 0,
		}))(t)
		revActor := must(s.KeyActor(ctx, revJob.Key, "mcp", ""))(t)
		revSrv := httptest.NewServer(Handler(s, func(context.Context) service.Actor { return revActor }))
		t.Cleanup(revSrv.Close)
		rjc := must(sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: revSrv.URL}, nil))(t)
		t.Cleanup(func() { rjc.Close() })
		rc := client{t, rjc}

		const findingText = "REVIEW_FINDING_NEEDLE"
		revRes := must(rc.CallTool(ctx, &sdk.CallToolParams{Name: "review_task", Arguments: map[string]any{
			"task_id": revIssue.Key, "verdict": "changes", "findings": []map[string]any{{"where": "main.go:10", "problem": findingText}},
		}}))(t)
		if revRes.IsError {
			t.Fatalf("review_task failed: %s", revRes.Content[0].(*sdk.TextContent).Text)
		}
		revRaw := revRes.Content[0].(*sdk.TextContent).Text
		if strings.Contains(revRaw, findingText) || strings.Contains(revRaw, "main.go:10") {
			t.Errorf("review_task echoed findings: %s", revRaw)
		}
		var revOut map[string]any
		must(0, json.Unmarshal([]byte(revRaw), &revOut))(t)
		revCreated, _ := revOut["created_at"].(string)
		if revOut["id"] == "" || revOut["verdict"] != "changes" || !strings.Contains(revCreated, "T") {
			t.Errorf("review_task metadata = %+v", revOut)
		}
	})
}

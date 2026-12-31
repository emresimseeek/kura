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

func requireStringField(t *testing.T, label string, m map[string]any, key string) string {
	t.Helper()
	s, ok := m[key].(string)
	if !ok || s == "" {
		t.Errorf("%s missing or empty string %q: %+v", label, key, m)
		return ""
	}
	return s
}

func requireTimeField(t *testing.T, label string, m map[string]any, key string) string {
	t.Helper()
	s := requireStringField(t, label, m, key)
	if s != "" && !strings.Contains(s, "T") {
		t.Errorf("%s %q is not ISO 8601: %q", label, key, s)
	}
	return s
}

func requireAbsentKey(t *testing.T, label string, m map[string]any, key string) {
	t.Helper()
	if v, ok := m[key]; ok {
		t.Errorf("%s unexpectedly included %q: %v", label, key, v)
	}
}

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
		projID := requireStringField(t, "create_project", proj, "id")
		if proj["key"] != "BRIEF" {
			t.Errorf("create_project key = %v, want BRIEF", proj["key"])
		}
		updProjRaw, updProj := decode("update_project", map[string]any{"project": "BRIEF", "description": projDesc + "_2"})
		assertAbsent("update_project", updProjRaw, projDesc)
		if got := requireStringField(t, "update_project", updProj, "id"); got != projID {
			t.Errorf("update_project id = %q, want %q", got, projID)
		}

		// Sprints omit goal on create and update.
		const sprintGoal = "LONG_SPRINT_GOAL_NEEDLE"
		spRaw, sp := decode("create_sprint", map[string]any{"project": "NOVA", "name": "Sprint X", "goal": sprintGoal})
		assertAbsent("create_sprint", spRaw, sprintGoal)
		spID := requireStringField(t, "create_sprint", sp, "id")
		if sp["state"] != "planned" {
			t.Errorf("create_sprint state = %v, want planned", sp["state"])
		}
		updSpRaw, updSp := decode("update_sprint", map[string]any{"project": "NOVA", "sprint": "Sprint X", "goal": sprintGoal + "_2"})
		assertAbsent("update_sprint", updSpRaw, sprintGoal)
		if got := requireStringField(t, "update_sprint", updSp, "id"); got != spID {
			t.Errorf("update_sprint id = %q, want %q", got, spID)
		}

		// Time entries omit note on create and update.
		const timeNote = "LONG_TIME_NOTE_NEEDLE"
		teRaw, te := decode("create_time_entry", map[string]any{"task_id": "NOVA-1", "minutes": 15, "note": timeNote})
		assertAbsent("create_time_entry", teRaw, timeNote)
		teID := requireStringField(t, "create_time_entry", te, "id")
		if te["seconds"] != float64(900) {
			t.Errorf("create_time_entry seconds = %v, want 900", te["seconds"])
		}
		requireTimeField(t, "create_time_entry", te, "started_at")
		updTeRaw, updTe := decode("update_time_entry", map[string]any{"time_entry_id": teID, "note": timeNote + "_2"})
		assertAbsent("update_time_entry", updTeRaw, timeNote)
		if got := requireStringField(t, "update_time_entry", updTe, "id"); got != teID {
			t.Errorf("update_time_entry id = %q, want %q", got, teID)
		}

		// Page templates omit body and section guidance while keeping heading/required.
		const tplBody = "## Scope\nTEMPLATE_GUIDANCE_NEEDLE\n"
		tplRaw, tpl := decode("save_page_template", map[string]any{"project": "NOVA", "name": "Spec", "body": tplBody})
		assertAbsent("save_page_template", tplRaw, "TEMPLATE_GUIDANCE_NEEDLE")
		requireStringField(t, "save_page_template", tpl, "id")
		if !strings.Contains(tplRaw, `"heading":"Scope"`) {
			t.Errorf("save_page_template metadata missing heading: %s", tplRaw)
		}

		// Task and page comments omit body on create and update.
		const commentBody = "LONG_COMMENT_BODY_NEEDLE"
		tcRaw, tc := decode("create_task_comment", map[string]any{"task_id": "NOVA-1", "body": commentBody})
		assertAbsent("create_task_comment", tcRaw, commentBody)
		tcID := requireStringField(t, "create_task_comment", tc, "id")
		requireTimeField(t, "create_task_comment", tc, "created_at")
		requireAbsentKey(t, "create_task_comment", tc, "body")
		utRaw, ut := decode("update_task_comment", map[string]any{"comment_id": tcID, "body": commentBody + "_EDITED"})
		assertAbsent("update_task_comment", utRaw, commentBody)
		if got := requireStringField(t, "update_task_comment", ut, "id"); got != tcID {
			t.Errorf("update_task_comment id = %q, want %q", got, tcID)
		}
		requireTimeField(t, "update_task_comment", ut, "edited_at")
		requireAbsentKey(t, "update_task_comment", ut, "body")
		pageID := w.args["page_id"].(string)
		pcRaw, pc := decode("create_page_comment", map[string]any{"page_id": pageID, "body": commentBody + "_PAGE"})
		assertAbsent("create_page_comment", pcRaw, commentBody)
		requireStringField(t, "create_page_comment", pc, "id")
		requireTimeField(t, "create_page_comment", pc, "created_at")
		requireAbsentKey(t, "create_page_comment", pc, "body")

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

		// Question note, ask_question withdraw, decide_plan, and multi-receiver answers omit echoed texts.
		addMember := func(name, email string) service.Actor {
			id := store.NewID()
			must(0, w.DB.Q().Insert(ctx, "users", "id, kind, email, name, created_at, updated_at", id, "human", email, name, 1, 1))(t)
			must(0, w.DB.Q().Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", w.ws, id, "member", 1))(t)
			return service.Actor{UserID: id, Name: name, Kind: "human", Via: "web"}
		}
		bob := addMember("Bob", "bob@example.com")
		carol := addMember("Carol", "carol@example.com")
		aliceBot := must(w.CreateAgent(ctx, w.owner, w.ws, "AliceBot"))(t)
		bobBot := must(w.CreateAgent(ctx, bob, w.ws, "BobBot"))(t)
		carolBot := must(w.CreateAgent(ctx, carol, w.ws, "CarolBot"))(t)
		cAlice := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: aliceBot.User.ID, Scopes: []string{"read", "write"}})
		cBob := connect(t, w.Service, bob, service.APIKeyInput{UserID: bobBot.User.ID, Scopes: []string{"read", "write"}})
		cCarol := connect(t, w.Service, carol, service.APIKeyInput{UserID: carolBot.User.ID, Scopes: []string{"read", "write"}})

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
		askQ, _ := askOut["question"].(map[string]any)
		qID := requireStringField(t, "ask_question question", askQ, "id")
		requireTimeField(t, "ask_question question", askQ, "at")

		note1Raw, note1 := callFor(cAlice, "answer_question", map[string]any{"question_id": qID, "answer": qNote, "note": true})
		assertAbsent("answer_question note 1", note1Raw, qBody)
		assertAbsent("answer_question note 1", note1Raw, qNote)
		texts1, _ := note1["question"].(map[string]any)["texts"].([]any)
		if len(texts1) != 1 {
			t.Fatalf("answer_question note 1 texts = %+v, want 1 entry", texts1)
		}
		t1 := texts1[0].(map[string]any)
		t1ID := requireStringField(t, "answer_question note 1 texts[0]", t1, "id")
		requireTimeField(t, "answer_question note 1 texts[0]", t1, "at")
		requireAbsentKey(t, "answer_question note 1 texts[0]", t1, "body")

		callFor(cBob, "answer_question", map[string]any{"question_id": qID, "answer": "Alpha"})
		note2Raw, note2 := callFor(cAlice, "answer_question", map[string]any{"question_id": qID, "answer": qNote2, "note": true})
		assertAbsent("answer_question note 2", note2Raw, qBody)
		assertAbsent("answer_question note 2", note2Raw, qNote)
		assertAbsent("answer_question note 2", note2Raw, qNote2)
		assertAbsent("answer_question note 2", note2Raw, "Alpha")
		texts2, _ := note2["question"].(map[string]any)["texts"].([]any)
		if len(texts2) != 1 {
			t.Fatalf("answer_question note 2 texts = %+v, want 1 entry", texts2)
		}
		t2 := texts2[0].(map[string]any)
		t2ID := requireStringField(t, "answer_question note 2 texts[0]", t2, "id")
		requireTimeField(t, "answer_question note 2 texts[0]", t2, "at")
		requireAbsentKey(t, "answer_question note 2 texts[0]", t2, "body")
		if t2ID == t1ID {
			t.Errorf("answer_question note 2 texts[0].id = %q, want new text ID", t2ID)
		}

		// ask_question withdraw omits question body.
		const wBody = "WITHDRAW_BODY_NEEDLE"
		_, wAsk := callFor(cAlice, "ask_question", map[string]any{"project": "NOVA", "to": "Bob", "question": wBody, "options": []string{"One", "Two"}})
		wqID := requireStringField(t, "ask_question withdraw setup", wAsk["question"].(map[string]any), "id")
		wdRaw, wdOut := callFor(cAlice, "ask_question", map[string]any{"question_id": wqID, "withdraw": true})
		assertAbsent("ask_question withdraw", wdRaw, wBody)
		wdQ, _ := wdOut["question"].(map[string]any)
		if got := requireStringField(t, "ask_question withdraw question", wdQ, "id"); got != wqID {
			t.Errorf("ask_question withdraw id = %q, want %q", got, wqID)
		}
		if wdQ["state"] != "withdrawn" {
			t.Errorf("ask_question withdraw state = %v, want withdrawn", wdQ["state"])
		}

		// decide_plan omits plan body and decision note.
		const planBody = "LONG_PLAN_BODY_NEEDLE"
		const planNote = "PLAN_DECISION_NOTE_NEEDLE"
		callFor(cAlice, "claim_task", map[string]any{"task_id": "NOVA-2"})
		_, pAsk := callFor(cAlice, "ask_question", map[string]any{"task_id": "NOVA-2", "to": "Bob", "plan": planBody})
		pID := requireStringField(t, "ask_question plan", pAsk["plan"].(map[string]any), "id")
		decRaw, dec := callFor(cBob, "decide_plan", map[string]any{"question_id": pID, "decision": "send_back", "note": planNote})
		assertAbsent("decide_plan", decRaw, planBody)
		assertAbsent("decide_plan", decRaw, planNote)
		decPlan, _ := dec["plan"].(map[string]any)
		if got := requireStringField(t, "decide_plan plan", decPlan, "id"); got != pID {
			t.Errorf("decide_plan id = %q, want %q", got, pID)
		}
		if decPlan["state"] != "sent_back" {
			t.Errorf("decide_plan state = %+v, want sent_back", decPlan["state"])
		}

		// Multi-receiver wait_for=all: ask-back, asker reply by task_id without ask_back, and receiver answers.
		multiIssue := must(w.CreateIssue(ctx, w.owner, w.p.ID, service.IssueInput{Title: ptr("Multi receiver test")}))(t)
		callFor(cAlice, "claim_task", map[string]any{"task_id": multiIssue.Key})
		const mBody = "MULTI_QUESTION_BODY_NEEDLE"
		const mAskBack = "MULTI_ASK_BACK_NEEDLE"
		const mReply = "MULTI_REPLY_BY_TASK_NEEDLE"
		const mBobAns = "MULTI_BOB_ANSWER_NEEDLE"
		const mCarolAns = "MULTI_CAROL_ANSWER_NEEDLE"
		mAskRaw, mAsk := callFor(cAlice, "ask_question", map[string]any{
			"task_id": multiIssue.Key, "to": []string{"Bob", "Carol"}, "wait_for": "all",
			"question": mBody, "options": []string{"OptOne", "OptTwo"},
		})
		assertAbsent("multi ask_question", mAskRaw, mBody)
		assertAbsent("multi ask_question", mAskRaw, "OptOne")
		mQ, _ := mAsk["question"].(map[string]any)
		mID := requireStringField(t, "multi ask_question", mQ, "id")
		requireTimeField(t, "multi ask_question", mQ, "at")

		mABRaw, mAB := callFor(cBob, "answer_question", map[string]any{"question_id": mID, "answer": mAskBack, "ask_back": true})
		assertAbsent("multi ask_back", mABRaw, mBody)
		assertAbsent("multi ask_back", mABRaw, mAskBack)
		mABTexts, _ := mAB["question"].(map[string]any)["texts"].([]any)
		if len(mABTexts) != 1 {
			t.Fatalf("multi ask_back texts = %+v, want 1 entry", mABTexts)
		}
		mABT := mABTexts[0].(map[string]any)
		mABTID := requireStringField(t, "multi ask_back texts[0]", mABT, "id")
		requireTimeField(t, "multi ask_back texts[0]", mABT, "at")
		requireAbsentKey(t, "multi ask_back texts[0]", mABT, "body")

		mRepRaw, mRep := callFor(cAlice, "answer_question", map[string]any{"task_id": multiIssue.Key, "answer": mReply})
		assertAbsent("multi reply by task_id", mRepRaw, mBody)
		assertAbsent("multi reply by task_id", mRepRaw, mAskBack)
		assertAbsent("multi reply by task_id", mRepRaw, mReply)
		mRepQ, _ := mRep["question"].(map[string]any)
		mRepTexts, _ := mRepQ["texts"].([]any)
		if len(mRepTexts) != 1 {
			t.Fatalf("multi reply by task_id texts = %+v, want 1 entry", mRepTexts)
		}
		mRepT := mRepTexts[0].(map[string]any)
		mRepTID := requireStringField(t, "multi reply by task_id texts[0]", mRepT, "id")
		requireTimeField(t, "multi reply by task_id texts[0]", mRepT, "at")
		requireAbsentKey(t, "multi reply by task_id texts[0]", mRepT, "body")
		if mRepTID == mABTID {
			t.Errorf("multi reply by task_id texts[0].id = %q, want distinct ID", mRepTID)
		}

		mBobRaw, mBob := callFor(cBob, "answer_question", map[string]any{"question_id": mID, "answer": mBobAns})
		assertAbsent("multi bob answer", mBobRaw, mBody)
		assertAbsent("multi bob answer", mBobRaw, mAskBack)
		assertAbsent("multi bob answer", mBobRaw, mReply)
		assertAbsent("multi bob answer", mBobRaw, mBobAns)
		mBobQ, _ := mBob["question"].(map[string]any)
		if mBobQ["state"] != "open" {
			t.Errorf("multi bob answer state = %v, want open", mBobQ["state"])
		}
		requireAbsentKey(t, "multi bob answer", mBobQ, "texts")
		requireAbsentKey(t, "multi bob answer", mBobQ, "answer")
		bobRecs, _ := mBobQ["receivers"].([]any)
		if len(bobRecs) != 2 {
			t.Fatalf("multi bob answer receivers = %+v, want 2", bobRecs)
		}
		for i, item := range bobRecs {
			rec := item.(map[string]any)
			requireAbsentKey(t, "multi bob answer receiver", rec, "answer")
			if i == 0 {
				requireStringField(t, "multi bob answer receivers[0]", rec, "answered_by")
				requireTimeField(t, "multi bob answer receivers[0]", rec, "answered_at")
			}
		}

		mCarolRaw, mCarol := callFor(cCarol, "answer_question", map[string]any{"question_id": mID, "answer": mCarolAns})
		assertAbsent("multi carol answer", mCarolRaw, mBody)
		assertAbsent("multi carol answer", mCarolRaw, mAskBack)
		assertAbsent("multi carol answer", mCarolRaw, mReply)
		assertAbsent("multi carol answer", mCarolRaw, mCarolAns)
		mCarolQ, _ := mCarol["question"].(map[string]any)
		if mCarolQ["state"] != "answered" {
			t.Errorf("multi carol answer state = %v, want answered", mCarolQ["state"])
		}
		requireAbsentKey(t, "multi carol answer", mCarolQ, "texts")
		requireAbsentKey(t, "multi carol answer", mCarolQ, "answer")
		requireStringField(t, "multi carol answer", mCarolQ, "answered_by")
		requireTimeField(t, "multi carol answer", mCarolQ, "answered_at")
		carolRecs, _ := mCarolQ["receivers"].([]any)
		if len(carolRecs) != 2 {
			t.Fatalf("multi carol answer receivers = %+v, want 2", carolRecs)
		}
		for _, item := range carolRecs {
			requireAbsentKey(t, "multi carol answer receiver", item.(map[string]any), "answer")
		}

		readMultiRaw, _ := callFor(cAlice, "get_task", map[string]any{"question_id": mID})
		for _, needle := range []string{mAskBack, mReply, mBobAns, mCarolAns} {
			if !strings.Contains(readMultiRaw, needle) {
				t.Errorf("get_task(question_id) missing %q: %s", needle, readMultiRaw)
			}
		}
	})
}

func TestRunnerWriteToolsOmitEchoedText(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		s, owner := w.Service, w.owner
		must(s.UpdateProject(ctx, owner, w.p.ID, service.ProjectInput{AgentsRun: ptr(true), AgentsAnswer: ptr("above")}))(t)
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
		requireStringField(t, "message_agent comment", cm, "id")
		if cm["issue_id"] != is.ID {
			t.Errorf("message_agent comment.issue_id = %v, want %s", cm["issue_id"], is.ID)
		}
		requireTimeField(t, "message_agent comment", cm, "created_at")
		requireAbsentKey(t, "message_agent comment", cm, "body")

		// propose_agent omits instructions and reason.
		const instr = "PROPOSAL_INSTRUCTIONS_NEEDLE"
		const reason = "PROPOSAL_REASON_NEEDLE"
		propRaw, prop := decode("propose_agent", map[string]any{
			"project": "NOVA", "role": "Docs", "program": "codex", "instructions": instr, "reason": reason,
		})
		if strings.Contains(propRaw, instr) || strings.Contains(propRaw, reason) {
			t.Errorf("propose_agent echoed text: %s", propRaw)
		}
		requireStringField(t, "propose_agent", prop, "id")
		if prop["state"] != "open" {
			t.Errorf("propose_agent state = %v, want open", prop["state"])
		}
		requireTimeField(t, "propose_agent", prop, "created_at")

		// answer_question with to_person omits question body and pass-on text.
		passIssue := must(s.CreateIssue(ctx, owner, w.p.ID, service.IssueInput{Title: ptr("Pass on test"), AssigneeID: &worker.User.ID}))(t)
		workerPoll := must(s.PollRunner(ctx, ra, service.RunnerPollInput{
			Instance: "i1", Running: []service.RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, Free: 1,
		}))(t)
		if len(workerPoll.Jobs) != 1 {
			t.Fatalf("expected 1 worker job, got %d", len(workerPoll.Jobs))
		}
		workerJob := workerPoll.Jobs[0]
		must(s.PollRunner(ctx, ra, service.RunnerPollInput{
			Instance: "i1", Running: []service.RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}, {Job: workerJob.ID, Attempt: workerJob.Attempt}}, Free: 0,
		}))(t)
		workerActor := must(s.KeyActor(ctx, workerJob.Key, "mcp", ""))(t)
		const pqBody = "PASS_ON_QUESTION_BODY_NEEDLE"
		const passReason = "PASS_ON_REASON_NEEDLE"
		pq := must(s.AskQuestion(ctx, workerActor, passIssue.ID, service.QuestionInput{Body: pqBody, Options: []string{"Left", "Right"}}))(t)
		passRaw, passOut := decode("answer_question", map[string]any{
			"question_id": pq.ID, "to_person": true, "to": owner.UserID, "answer": passReason,
		})
		if strings.Contains(passRaw, pqBody) || strings.Contains(passRaw, passReason) {
			t.Errorf("answer_question to_person echoed text: %s", passRaw)
		}
		passQ, _ := passOut["question"].(map[string]any)
		if got := requireStringField(t, "answer_question to_person", passQ, "id"); got != pq.ID {
			t.Errorf("answer_question to_person id = %q, want %q", got, pq.ID)
		}
		requireTimeField(t, "answer_question to_person", passQ, "at")
		if passQ["state"] != "open" || passQ["for_person"] != true {
			t.Errorf("answer_question to_person state/for_person = %+v", passQ)
		}
		requireStringField(t, "answer_question to_person", passQ, "for")
		requireStringField(t, "answer_question to_person", passQ, "passed_on_by")
		requireAbsentKey(t, "answer_question to_person", passQ, "texts")
		requireAbsentKey(t, "answer_question to_person", passQ, "answer")
		must(0, s.RunnerEnd(ctx, ra, workerJob.ID, service.RunnerEndInput{Attempt: workerJob.Attempt, Outcome: "done"}))(t)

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
		const proofTest = "PROOF_TEST_NEEDLE"
		const proofOut = "PROOF_OUTPUT_NEEDLE"
		revRes := must(rc.CallTool(ctx, &sdk.CallToolParams{Name: "review_task", Arguments: map[string]any{
			"task_id": revIssue.Key,
			"verdict": "changes",
			"findings": []map[string]any{{
				"where":   "main.go:10",
				"problem": findingText,
				"proof":   map[string]any{"test": proofTest, "output": proofOut},
			}},
		}}))(t)
		if revRes.IsError {
			t.Fatalf("review_task failed: %s", revRes.Content[0].(*sdk.TextContent).Text)
		}
		revRaw := revRes.Content[0].(*sdk.TextContent).Text
		if strings.Contains(revRaw, findingText) || strings.Contains(revRaw, proofTest) || strings.Contains(revRaw, proofOut) || strings.Contains(revRaw, "main.go:10") {
			t.Errorf("review_task echoed findings or proof: %s", revRaw)
		}
		var revOut map[string]any
		must(0, json.Unmarshal([]byte(revRaw), &revOut))(t)
		requireStringField(t, "review_task", revOut, "id")
		if revOut["verdict"] != "changes" {
			t.Errorf("review_task verdict = %v, want changes", revOut["verdict"])
		}
		requireTimeField(t, "review_task", revOut, "created_at")
	})
}

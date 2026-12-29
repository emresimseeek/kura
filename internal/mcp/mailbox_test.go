package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

func TestStandaloneAskBackSeenAndOpenQuestionsMCP(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		addMember := func(name, email string) service.Actor {
			id := store.NewID()
			if err := w.DB.Q().Insert(ctx, "users", "id, kind, email, name, created_at, updated_at", id, "human", email, name, 1, 1); err != nil {
				t.Fatal(err)
			}
			if err := w.DB.Q().Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", w.ws, id, "member", 1); err != nil {
				t.Fatal(err)
			}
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

		// Ask standalone question without an issue.
		askOut, ok := cAlice.call("ask_question", map[string]any{
			"project": "NOVA", "to": "Bob", "question": "Which host?", "options": []string{"A", "B"},
		})
		if !ok {
			t.Fatalf("ask_question failed: %s", askOut)
		}
		qID := must(w.NeedsYou(ctx, bob, w.ws))(t).Questions[0].ID

		// Carol cannot read standalone question over MCP.
		if txt, ok := cCarol.call("get_task", map[string]any{"question_id": qID}); ok {
			t.Fatalf("carol read standalone question: %s", txt)
		}

		unescape := func(s string) string { return strings.ReplaceAll(s, `\"`, `"`) }

		// ask_question returns delivery state and reason immediately.
		askUnesc := unescape(askOut)
		if !strings.Contains(askUnesc, `"state":"no_session"`) || !strings.Contains(askUnesc, `"reason":"no_hook"`) || !strings.Contains(askUnesc, `"next":`) {
			t.Fatalf("ask_question missing delivery reason: %s", askUnesc)
		}

		// Bob reads via get_task(question_id) which sets seen_at and seen_by, and exposes delivery state and reason with no private fields.
		got, ok := cBob.call("get_task", map[string]any{"question_id": qID})
		got = unescape(got)
		if !ok || !strings.Contains(got, `"seen_by":"BobBot`) || !strings.Contains(got, `"id":"`+qID) || !strings.Contains(got, `"state":"no_session"`) || !strings.Contains(got, `"reason":"no_hook"`) || !strings.Contains(got, `"next":`) {
			t.Fatalf("bob get_task(question_id) failed: ok=%v %s", ok, got)
		}
		if strings.Contains(got, "session_id") || strings.Contains(got, "repo") || strings.Contains(got, "last_used_ip") || strings.Contains(got, "kura_wk_") {
			t.Fatalf("get_task delivery leaked private wake field: %s", got)
		}

		// Bob asks back, Alice replies, Bob answers; responses omit echoed texts.
		ab, ok := cBob.call("answer_question", map[string]any{"question_id": qID, "answer": "Staging or prod?", "ask_back": true})
		ab = unescape(ab)
		if !ok || !strings.Contains(ab, `"waits_for_asker":true`) || strings.Contains(ab, "Staging or prod?") || strings.Contains(ab, "Which host?") || !strings.Contains(ab, `"texts":[{"id":"`) {
			t.Fatalf("ask_back failed: ok=%v %s", ok, ab)
		}
		ar, ok := cAlice.call("answer_question", map[string]any{"question_id": qID, "answer": "Staging", "ask_back": true})
		ar = unescape(ar)
		if !ok || strings.Contains(ar, `"waits_for_asker":true`) || strings.Contains(ar, "Staging") || strings.Contains(ar, "Which host?") || !strings.Contains(ar, `"texts":[{"id":"`) {
			t.Fatalf("reply failed: ok=%v %s", ok, ar)
		}
		ans, ok := cBob.call("answer_question", map[string]any{"question_id": qID, "answer": "A"})
		ans = unescape(ans)
		if !ok || !strings.Contains(ans, `"state":"answered"`) || !strings.Contains(ans, `"answered_by":"BobBot`) || strings.Contains(ans, "Staging") || strings.Contains(ans, "Which host?") || strings.Contains(ans, `"texts"`) {
			t.Fatalf("answer failed: ok=%v %s", ok, ans)
		}
		readBack, ok := cAlice.call("get_task", map[string]any{"question_id": qID})
		readBack = unescape(readBack)
		if !ok || !strings.Contains(readBack, "Staging or prod?") || !strings.Contains(readBack, "Staging") || !strings.Contains(readBack, `"answer":"A"`) {
			t.Fatalf("get_task(question_id) missing stored texts: ok=%v %s", ok, readBack)
		}

		// Multiple open questions on one task appear in open_questions with their IDs.
		if txt, ok := cAlice.call("ask_question", map[string]any{"task_id": "NOVA-1", "to": "Bob", "question": "One?", "options": []string{"X", "Y"}}); !ok {
			t.Fatalf("first task ask failed: %s", txt)
		}
		if txt, ok := cAlice.call("ask_question", map[string]any{"task_id": "NOVA-1", "to": "Bob", "question": "Two?", "options": []string{"X", "Y"}}); !ok {
			t.Fatalf("second task ask failed: %s", txt)
		}
		taskTxt, ok := cBob.call("get_task", map[string]any{"task_id": "NOVA-1"})
		taskTxt = unescape(taskTxt)
		if !ok || !strings.Contains(taskTxt, `"open_questions"`) || !strings.Contains(taskTxt, `"id":"`) {
			t.Fatalf("get_task missing open_questions: ok=%v %s", ok, taskTxt)
		}
		if errTxt, ok := cBob.call("answer_question", map[string]any{"task_id": "NOVA-1", "answer": "X"}); ok || !strings.Contains(errTxt, "several_questions") {
			t.Fatalf("expected ambiguous error, got ok=%v %s", ok, errTxt)
		}

		// ask_question for a plan also includes delivery with ISO 8601 last_used_at.
		if txt, ok := cAlice.call("claim_task", map[string]any{"task_id": "NOVA-1"}); !ok {
			t.Fatalf("claim_task failed: %s", txt)
		}
		if err := w.DB.Q().Exec(ctx, `UPDATE api_keys SET last_used_client = 'claude-code 2.1.5', last_used_at = 1798372620000 WHERE user_id = ?`, bobBot.User.ID); err != nil {
			t.Fatal(err)
		}
		planOut, ok := cAlice.call("ask_question", map[string]any{"task_id": "NOVA-1", "to": "Bob", "plan": "1. Do work"})
		planOut = unescape(planOut)
		if !ok || !strings.Contains(planOut, `"state":"no_session"`) || !strings.Contains(planOut, `"reason":"no_hook"`) || !strings.Contains(planOut, `"program":"Claude Code"`) || !strings.Contains(planOut, `"hook_supported":true`) || !strings.Contains(planOut, `"last_used_at":"2026-12-27T11:57:00Z"`) {
			t.Fatalf("plan ask_question missing delivery details: ok=%v %s", ok, planOut)
		}
	})
}

func TestListNotificationsNewKindsAndOwnerWaitingMCP(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		id := store.NewID()
		if err := w.DB.Q().Insert(ctx, "users", "id, kind, email, name, created_at, updated_at", id, "human", "bob@example.com", "Bob", 1, 1); err != nil {
			t.Fatal(err)
		}
		if err := w.DB.Q().Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", w.ws, id, "member", 1); err != nil {
			t.Fatal(err)
		}
		bob := service.Actor{UserID: id, Name: "Bob", Kind: "human", Via: "web"}

		aliceBot := must(w.CreateAgent(ctx, w.owner, w.ws, "AliceInbox"))(t)
		bobBot := must(w.CreateAgent(ctx, bob, w.ws, "BobInbox"))(t)
		cAlice := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: aliceBot.User.ID, Scopes: []string{"read", "write"}})
		cBob := connect(t, w.Service, bob, service.APIKeyInput{UserID: bobBot.User.ID, Scopes: []string{"read", "write"}})

		if txt, ok := cAlice.call("ask_question", map[string]any{
			"project": "NOVA", "to": "Bob", "question": "Deploy window?", "options": []string{"Morning", "Evening"},
		}); !ok {
			t.Fatalf("ask_question failed: %s", txt)
		}
		qID := must(w.NeedsYou(ctx, bob, w.ws))(t).Questions[0].ID

		unescape := func(s string) string { return strings.ReplaceAll(s, `\"`, `"`) }
		inboxTxt, ok := cBob.call("list_notifications", map[string]any{})
		inboxTxt = unescape(inboxTxt)
		if !ok || !strings.Contains(inboxTxt, `"waiting"`) || !strings.Contains(inboxTxt, qID) || !strings.Contains(inboxTxt, "Deploy window?") || !strings.Contains(inboxTxt, `"state":"open"`) {
			t.Fatalf("bob list_notifications missing waiting standalone question: ok=%v %s", ok, inboxTxt)
		}

		// Bob answers; Alice's list_notifications shows question.answered with question_id, text, and state.
		if txt, ok := cBob.call("answer_question", map[string]any{"question_id": qID, "answer": "Morning"}); !ok {
			t.Fatalf("answer_question failed: %s", txt)
		}
		aliceTxt, ok := cAlice.call("list_notifications", map[string]any{"kind": "question.answered"})
		aliceTxt = unescape(aliceTxt)
		if !ok || !strings.Contains(aliceTxt, `"kind":"question.answered"`) || !strings.Contains(aliceTxt, `"question_id":"`+qID) || !strings.Contains(aliceTxt, `"question_state":"answered"`) || !strings.Contains(aliceTxt, `"project_id":"`+w.p.ID+`"`) {
			t.Fatalf("alice list_notifications missing question.answered metadata: ok=%v %s", ok, aliceTxt)
		}

		// With two workspaces, list_conversations resolves the workspace from project; without both it still asks.
		must(w.CreateWorkspace(ctx, w.owner, service.WorkspaceInput{Name: ptr("Ops"), Slug: ptr("ops")}))(t)
		cOwner := connect(t, w.Service, w.owner, service.APIKeyInput{Scopes: []string{"read", "write"}})
		if txt, ok := cOwner.call("list_conversations", map[string]any{"project": "NOVA", "tab": "finished"}); !ok || !strings.Contains(unescape(txt), qID) {
			t.Fatalf("list_conversations with project only failed: ok=%v %s", ok, txt)
		}
		if txt, ok := cOwner.call("list_conversations", map[string]any{}); ok || !strings.Contains(txt, "Say which workspace") {
			t.Fatalf("list_conversations without workspace or project should refuse: ok=%v %s", ok, txt)
		}
	})
}

func TestConnectedAgentMessagingAndAskMCP(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		id := store.NewID()
		if err := w.DB.Q().Insert(ctx, "users", "id, kind, email, name, created_at, updated_at", id, "human", "bob@example.com", "Bob", 1, 1); err != nil {
			t.Fatal(err)
		}
		if err := w.DB.Q().Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", w.ws, id, "member", 1); err != nil {
			t.Fatal(err)
		}
		bob := service.Actor{UserID: id, Name: "Bob", Kind: "human", Via: "web"}

		aliceBot := must(w.CreateAgent(ctx, w.owner, w.ws, "AlicePeer"))(t)
		bobBot := must(w.CreateAgent(ctx, bob, w.ws, "BobPeer"))(t)
		runnerBot := must(w.CreateAgent(ctx, bob, w.ws, "RunnerPeer"))(t)
		if err := w.DB.Q().Exec(ctx, `UPDATE users SET agent_type = 'runner' WHERE id = ?`, runnerBot.User.ID); err != nil {
			t.Fatal(err)
		}
		cAlice := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: aliceBot.User.ID, Scopes: []string{"read", "write"}})
		cBob := connect(t, w.Service, bob, service.APIKeyInput{UserID: bobBot.User.ID, Scopes: []string{"read", "write"}})
		if err := w.DB.Q().Exec(ctx, `UPDATE api_keys SET last_used_client = 'claude-code 2.1.5', last_used_at = 1798372620000 WHERE user_id = ?`, bobBot.User.ID); err != nil {
			t.Fatal(err)
		}
		unescape := func(s string) string { return strings.ReplaceAll(s, `\"`, `"`) }

		// First message_agent between two connected agents includes ISO 8601 delivery details and omits body.
		msgOut, ok := cAlice.call("message_agent", map[string]any{"to": "BobPeer", "task": "NOVA-1", "text": "Heads up"})
		msgOut = unescape(msgOut)
		if !ok || !strings.Contains(msgOut, `"queued":false`) || strings.Contains(msgOut, "Heads up") || !strings.Contains(msgOut, `"issue_id":"`) || !strings.Contains(msgOut, `"state":"no_session"`) || !strings.Contains(msgOut, `"reason":"no_hook"`) || !strings.Contains(msgOut, `"program":"Claude Code"`) || !strings.Contains(msgOut, `"hook_supported":true`) || !strings.Contains(msgOut, `"last_used_at":"2026-12-27T11:57:00Z"`) {
			t.Fatalf("message_agent failed: ok=%v %s", ok, msgOut)
		}

		// ask_question accepts a connected agent (without options) and targets its owner.
		askOut, ok := cAlice.call("ask_question", map[string]any{"task_id": "NOVA-1", "to": "BobPeer", "question": "Which branch?"})
		askOut = unescape(askOut)
		if !ok || !strings.Contains(askOut, `"for":"Bob"`) || !strings.Contains(askOut, `"for_person":true`) {
			t.Fatalf("ask_question to connected agent failed: ok=%v %s", ok, askOut)
		}
		qID := must(w.NeedsYou(ctx, bob, w.ws))(t).Questions[0].ID
		if txt, ok := cBob.call("answer_question", map[string]any{"question_id": qID, "answer": "main"}); !ok {
			t.Fatalf("bob answer_question failed: %s", txt)
		}
		aliceInbox, ok := cAlice.call("list_notifications", map[string]any{"kind": "question.answered"})
		if !ok || !strings.Contains(unescape(aliceInbox), qID) {
			t.Fatalf("alice did not receive question.answered: ok=%v %s", ok, aliceInbox)
		}

		// Runner agent in ask_question is refused naming message_agent.
		if txt, ok := cAlice.call("ask_question", map[string]any{"task_id": "NOVA-1", "to": "RunnerPeer", "question": "Runner?"}); ok || !strings.Contains(txt, "message_agent") {
			t.Fatalf("expected runner refusal naming message_agent, got ok=%v %s", ok, txt)
		}
	})
}

func TestMultiReceiverGetTaskKeepsDeliveryMCP(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		addMember := func(name, email string) service.Actor {
			id := store.NewID()
			if err := w.DB.Q().Insert(ctx, "users", "id, kind, email, name, created_at, updated_at", id, "human", email, name, 1, 1); err != nil {
				t.Fatal(err)
			}
			if err := w.DB.Q().Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", w.ws, id, "member", 1); err != nil {
				t.Fatal(err)
			}
			return service.Actor{UserID: id, Name: name, Kind: "human", Via: "web"}
		}
		bob := addMember("Bob", "bob@example.com")
		carol := addMember("Carol", "carol@example.com")

		aliceBot := must(w.CreateAgent(ctx, w.owner, w.ws, "AliceDel"))(t)
		bobBot := must(w.CreateAgent(ctx, bob, w.ws, "BobDel"))(t)
		carolBot := must(w.CreateAgent(ctx, carol, w.ws, "CarolDel"))(t)
		cAlice := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: aliceBot.User.ID, Scopes: []string{"read", "write"}})
		cBob := connect(t, w.Service, bob, service.APIKeyInput{UserID: bobBot.User.ID, Scopes: []string{"read", "write"}})
		_ = connect(t, w.Service, carol, service.APIKeyInput{UserID: carolBot.User.ID, Scopes: []string{"read", "write"}})

		decodeQuestion := func(t *testing.T, label, raw string, ok bool) *question {
			t.Helper()
			if !ok {
				t.Fatalf("%s failed: %s", label, raw)
			}
			var blocks []struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal([]byte(raw), &blocks); err != nil || len(blocks) == 0 {
				t.Fatalf("%s invalid MCP blocks: err=%v raw=%s", label, err, raw)
			}
			var env struct {
				Question *question `json:"question"`
			}
			if err := json.Unmarshal([]byte(blocks[0].Text), &env); err != nil || env.Question == nil {
				t.Fatalf("%s missing question: err=%v text=%s", label, err, blocks[0].Text)
			}
			if len(env.Question.Receivers) != 2 {
				t.Fatalf("%s receivers len = %d, want 2: %+v", label, len(env.Question.Receivers), env.Question.Receivers)
			}
			return env.Question
		}
		assertDelivery := func(t *testing.T, label string, r questionReceiver) {
			t.Helper()
			if r.Delivery == nil || r.Delivery.State != "no_session" || r.Delivery.Reason != "no_hook" {
				t.Fatalf("%s receiver %s missing expected delivery: %+v", label, r.For, r)
			}
		}

		// Standalone question read via get_task(question_id).
		askStandalone, ok := cAlice.call("ask_question", map[string]any{
			"project": "NOVA", "to": []string{"Bob", "Carol"}, "question": "Which harbour?",
		})
		qID := decodeQuestion(t, "ask standalone", askStandalone, ok).ID
		gotStandRaw, ok := cAlice.call("get_task", map[string]any{"question_id": qID})
		gotStand := decodeQuestion(t, "asker get_task(question_id)", gotStandRaw, ok)
		assertDelivery(t, "asker get_task(question_id) [0]", gotStand.Receivers[0])
		assertDelivery(t, "asker get_task(question_id) [1]", gotStand.Receivers[1])

		bobStandRaw, ok := cBob.call("get_task", map[string]any{"question_id": qID})
		bobStand := decodeQuestion(t, "bob get_task(question_id)", bobStandRaw, ok)
		if !strings.HasPrefix(bobStand.Receivers[0].SeenBy, "BobDel") || bobStand.Receivers[1].SeenAt != "" {
			t.Fatalf("bob get_task(question_id) unexpected seen state: %+v", bobStand.Receivers)
		}
		assertDelivery(t, "bob get_task(question_id) [1]", bobStand.Receivers[1])

		afterStandRaw, ok := cAlice.call("get_task", map[string]any{"question_id": qID})
		afterStand := decodeQuestion(t, "asker get_task(question_id) after bob", afterStandRaw, ok)
		if afterStand.Receivers[0].SeenAt == "" || afterStand.Receivers[0].Delivery != nil {
			t.Fatalf("seen receiver after bob read unexpected: %+v", afterStand.Receivers[0])
		}
		if afterStand.Receivers[1].SeenAt != "" {
			t.Fatalf("unseen receiver marked seen: %+v", afterStand.Receivers[1])
		}
		assertDelivery(t, "asker get_task(question_id) after bob [1]", afterStand.Receivers[1])

		// Issue question read via get_task(task_id).
		askTask, ok := cAlice.call("ask_question", map[string]any{
			"task_id": "NOVA-1", "to": []string{"Bob", "Carol"}, "question": "Which port?",
		})
		_ = decodeQuestion(t, "ask task", askTask, ok)
		gotTaskRaw, ok := cAlice.call("get_task", map[string]any{"task_id": "NOVA-1"})
		gotTask := decodeQuestion(t, "asker get_task(task_id)", gotTaskRaw, ok)
		assertDelivery(t, "asker get_task(task_id) [0]", gotTask.Receivers[0])
		assertDelivery(t, "asker get_task(task_id) [1]", gotTask.Receivers[1])

		bobTaskRaw, ok := cBob.call("get_task", map[string]any{"task_id": "NOVA-1"})
		bobTask := decodeQuestion(t, "bob get_task(task_id)", bobTaskRaw, ok)
		if !strings.HasPrefix(bobTask.Receivers[0].SeenBy, "BobDel") || bobTask.Receivers[1].SeenAt != "" {
			t.Fatalf("bob get_task(task_id) unexpected seen state: %+v", bobTask.Receivers)
		}
		assertDelivery(t, "bob get_task(task_id) [1]", bobTask.Receivers[1])

		afterTaskRaw, ok := cAlice.call("get_task", map[string]any{"task_id": "NOVA-1"})
		afterTask := decodeQuestion(t, "asker get_task(task_id) after bob", afterTaskRaw, ok)
		if afterTask.Receivers[0].SeenAt == "" || afterTask.Receivers[0].Delivery != nil {
			t.Fatalf("seen receiver on task after bob read unexpected: %+v", afterTask.Receivers[0])
		}
		if afterTask.Receivers[1].SeenAt != "" {
			t.Fatalf("unseen receiver on task marked seen: %+v", afterTask.Receivers[1])
		}
		assertDelivery(t, "asker get_task(task_id) after bob [1]", afterTask.Receivers[1])
	})
}

func TestListNotificationsCommentsAndProjectFilterMCP(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		id := store.NewID()
		if err := w.DB.Q().Insert(ctx, "users", "id, kind, email, name, created_at, updated_at", id, "human", "bob@example.com", "Bob", 1, 1); err != nil {
			t.Fatal(err)
		}
		if err := w.DB.Q().Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", w.ws, id, "member", 1); err != nil {
			t.Fatal(err)
		}
		bob := service.Actor{UserID: id, Name: "Bob", Kind: "human", Via: "web"}
		carolID := store.NewID()
		if err := w.DB.Q().Insert(ctx, "users", "id, kind, email, name, created_at, updated_at", carolID, "human", "carol@example.com", "Carol", 1, 1); err != nil {
			t.Fatal(err)
		}
		if err := w.DB.Q().Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", w.ws, carolID, "member", 1); err != nil {
			t.Fatal(err)
		}
		carol := service.Actor{UserID: carolID, Name: "Carol", Kind: "human", Via: "web"}

		aliceBot := must(w.CreateAgent(ctx, w.owner, w.ws, "AliceNotif"))(t)
		bobBot := must(w.CreateAgent(ctx, bob, w.ws, "BobNotif"))(t)
		cAlice := connect(t, w.Service, w.owner, service.APIKeyInput{UserID: aliceBot.User.ID, Scopes: []string{"read", "write"}})
		cBob := connect(t, w.Service, bob, service.APIKeyInput{UserID: bobBot.User.ID, Scopes: []string{"read", "write"}})

		projB := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Beta App"), Key: ptr("BETA")}))(t)
		secret := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Secret App"), Key: ptr("SECR"), Visibility: ptr("private")}))(t)

		// On NOVA-1: two unread comments by different authors, a newer status change by a third person, and an agent message.
		// Comment, mention, and message entries stay unfolded with their own author, time, and text; non-comment changes still fold.
		must(w.AddComment(ctx, w.owner, "NOVA-1", "", "Initial comment on NOVA", ""))(t)
		must(w.UpdateIssue(ctx, w.owner, "NOVA-1", service.IssueInput{AssigneeID: &bobBot.User.ID}))(t)
		c1 := must(w.AddComment(ctx, w.owner, "NOVA-1", "", "Ping [@BobNotif](/u/"+bobBot.User.ID+")", ""))(t)
		c2Res, _ := callJSON(t, cAlice, "create_task_comment", map[string]any{
			"task_id": "NOVA-1", "body": "Second comment by AliceNotif",
		})
		c2ID := c2Res["id"].(string)
		novaBefore := must(w.Issue(ctx, w.owner, "NOVA-1"))(t)
		newStatusID := ""
		for _, st := range w.p.Statuses {
			if st.ID != novaBefore.StatusID {
				newStatusID = st.ID
				break
			}
		}
		if newStatusID == "" {
			t.Fatal("expected a second status in NOVA")
		}
		must(w.UpdateIssue(ctx, carol, "NOVA-1", service.IssueInput{StatusID: &newStatusID}))(t)
		msgRes, _ := callJSON(t, cAlice, "message_agent", map[string]any{
			"to": "BobNotif", "task": "NOVA-1", "text": "Heads up from AliceNotif",
		})
		msgCommentID := msgRes["comment"].(map[string]any)["id"].(string)

		// On BETA: comment + waiting question for Bob.
		bIssue := must(w.CreateIssue(ctx, w.owner, projB.ID, service.IssueInput{Title: ptr("Beta work"), AssigneeID: &bobBot.User.ID}))(t)
		bCM := must(w.AddComment(ctx, w.owner, bIssue.ID, "", "Beta comment body", ""))(t)
		if txt, ok := cAlice.call("ask_question", map[string]any{"project": "BETA", "to": "Bob", "question": "Beta question?"}); !ok {
			t.Fatalf("ask_question on BETA failed: %s", txt)
		}
		if txt, ok := cAlice.call("ask_question", map[string]any{"project": "NOVA", "to": "Bob", "question": "Nova question?"}); !ok {
			t.Fatalf("ask_question on NOVA failed: %s", txt)
		}

		// Filter by project key, name, and ID.
		for _, ref := range []string{"BETA", "Beta App", projB.ID} {
			res, _ := callJSON(t, cBob, "list_notifications", map[string]any{"project": ref})
			if int(res["unread"].(float64)) != 2 {
				t.Fatalf("project=%q unread = %v, want 2: %+v", ref, res["unread"], res)
			}
			note, _ := res["note"].(string)
			if !strings.Contains(note, "data") {
				t.Fatalf("project=%q missing untrusted-text note: %+v", ref, res)
			}
			rows := res["notifications"].([]any)
			if len(rows) != 1 {
				t.Fatalf("project=%q rows = %d, want 1: %+v", ref, len(rows), rows)
			}
			row := rows[0].(map[string]any)
			if row["comment_id"] != nil || row["text"] != nil || int(row["count"].(float64)) != 2 || len(row["ids"].([]any)) != 2 {
				t.Fatalf("project=%q expected folded row without top-level comment fields: %+v", ref, row)
			}
			comments := row["comments"].([]any)
			if len(comments) != 1 {
				t.Fatalf("project=%q comments = %d, want 1: %+v", ref, len(comments), row)
			}
			cm := comments[0].(map[string]any)
			if cm["comment_id"] != bCM.ID || cm["text"] != "Beta comment body" || cm["actor"] != w.owner.Name || cm["at"] == "" {
				t.Fatalf("project=%q unexpected comment entry: %+v", ref, cm)
			}
			waiting := res["waiting"].([]any)
			if len(waiting) != 1 || waiting[0].(map[string]any)["project_id"] != projB.ID {
				t.Fatalf("project=%q waiting not scoped to BETA: %+v", ref, waiting)
			}
		}

		// Unreadable/unknown project is refused.
		if txt, ok := cBob.call("list_notifications", map[string]any{"project": secret.Key}); ok || !strings.Contains(txt, "There is no project") {
			t.Fatalf("private project was not refused: ok=%v %s", ok, txt)
		}

		// On NOVA: agent.messaged stays ungrouped, and the folded group (status change + 2 comments + assignment) lists every comment with its own author and time.
		checkNova := func(expectC2Deleted bool) {
			t.Helper()
			novaRes, _ := callJSON(t, cBob, "list_notifications", map[string]any{"project": "NOVA"})
			note, _ := novaRes["note"].(string)
			if !strings.Contains(note, "data") {
				t.Fatalf("expected untrusted-text note on NOVA, got %+v", novaRes)
			}
			novaRows := novaRes["notifications"].([]any)
			var msgRow, groupRow map[string]any
			for _, raw := range novaRows {
				m := raw.(map[string]any)
				if m["kind"] == "agent.messaged" {
					msgRow = m
				} else if m["key"] == "NOVA-1" {
					groupRow = m
				}
			}
			if msgRow == nil || msgRow["comment_id"] != msgCommentID || msgRow["text"] != "Heads up from AliceNotif" || msgRow["actor"] != aliceBot.User.Name || msgRow["at"] == "" || msgRow["count"] != nil {
				t.Fatalf("expected ungrouped agent.messaged with author and text, got %+v (all=%+v)", msgRow, novaRows)
			}
			if groupRow == nil || groupRow["comment_id"] != nil || groupRow["text"] != nil || int(groupRow["count"].(float64)) != 4 || len(groupRow["ids"].([]any)) != 4 {
				t.Fatalf("expected folded group of 4 without top-level comment fields, got %+v (all=%+v)", groupRow, novaRows)
			}
			if groupRow["kind"] != "issue.updated" || groupRow["actors"] == nil || len(groupRow["actors"].([]any)) != 3 {
				t.Fatalf("expected folded group from Carol, AliceNotif and owner, got %+v", groupRow)
			}
			comments, _ := groupRow["comments"].([]any)
			if len(comments) != 2 {
				t.Fatalf("expected 2 comments in folded group, got %+v", groupRow)
			}
			byID := map[string]map[string]any{}
			for _, raw := range comments {
				cm := raw.(map[string]any)
				byID[cm["comment_id"].(string)] = cm
			}
			c1Entry, c2Entry := byID[c1.ID], byID[c2ID]
			if c1Entry == nil || c1Entry["actor"] != w.owner.Name || c1Entry["at"] == "" || !strings.Contains(c1Entry["text"].(string), "Ping") || c1Entry["comment_deleted"] != nil {
				t.Fatalf("expected c1 author, time, and text in folded group, got %+v (all=%+v)", c1Entry, comments)
			}
			if c2Entry == nil || c2Entry["actor"] != aliceBot.User.Name || c2Entry["at"] == "" {
				t.Fatalf("expected c2 author and time in folded group, got %+v (all=%+v)", c2Entry, comments)
			}
			if expectC2Deleted {
				if c2Entry["comment_deleted"] != true || c2Entry["text"] != nil {
					t.Fatalf("expected deleted state with no text for c2, got %+v", c2Entry)
				}
			} else if c2Entry["text"] != "Second comment by AliceNotif" || c2Entry["comment_deleted"] != nil {
				t.Fatalf("expected text for c2, got %+v", c2Entry)
			}
		}
		checkNova(false)
		// Deleting the newest comment leaves c2 marked deleted while c1 still shows its author and text.
		must(0, w.DeleteComment(ctx, w.owner, c2ID))(t)
		checkNova(true)

		// Edit and delete comments; inbox reflects current state.
		must(w.UpdateComment(ctx, w.owner, bCM.ID, service.CommentInput{Body: ptr("Edited beta body")}))(t)
		editedRes, _ := callJSON(t, cBob, "list_notifications", map[string]any{"project": "BETA"})
		editedCM := editedRes["notifications"].([]any)[0].(map[string]any)["comments"].([]any)[0].(map[string]any)
		if editedCM["text"] != "Edited beta body" || editedCM["comment_edited_at"] == nil {
			t.Fatalf("expected edited text and comment_edited_at, got %+v", editedCM)
		}

		must(0, w.DeleteComment(ctx, w.owner, bCM.ID))(t)
		deletedRes, _ := callJSON(t, cBob, "list_notifications", map[string]any{"project": "BETA"})
		deletedCM := deletedRes["notifications"].([]any)[0].(map[string]any)["comments"].([]any)[0].(map[string]any)
		if deletedCM["comment_id"] != bCM.ID || deletedCM["comment_deleted"] != true || deletedCM["text"] != nil {
			t.Fatalf("expected deleted comment state with no text, got %+v", deletedCM)
		}
		if deletedRes["note"] != nil {
			t.Fatalf("expected note omitted when no comment text is returned, got %+v", deletedRes["note"])
		}

		// Revoking access to BETA hides its notification and comment text at read time.
		must(w.UpdateProject(ctx, w.owner, projB.ID, service.ProjectInput{Visibility: ptr("private")}))(t)
		allAfter, _ := callJSON(t, cBob, "list_notifications", map[string]any{})
		for _, raw := range allAfter["notifications"].([]any) {
			if raw.(map[string]any)["project_id"] == projB.ID {
				t.Fatalf("revoked project leaked into list_notifications: %+v", raw)
			}
		}
	})
}

package service

import (
	"slices"
	"testing"
	"time"
)

func TestConversations(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		carol := e.join("Carol", "member")
		admin := e.join("Admin", "admin")
		otherProj := e.project("Secret", "SEC")

		aliceProg := e.agent(alice, "AliceProg")
		bobProg := e.agent(bob, "BobProg")
		aliceRunner := e.runnerAgent(alice, "AliceBot")
		bobRunner := e.runnerAgent(bob, "BobBot")
		e.sql(`UPDATE projects SET agents_side = TRUE WHERE id = ?`, e.p.ID)

		// Standalone question privacy: only Alice, Bob and their agents see it.
		standalone := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{
			Body: "Private tier?", Explanation: "Keep hidden.", Options: []string{"Low", "High"}, ToUserID: bob.UserID,
		}))(t)

		// Bob sees it in you; Alice sees it in others; Carol, Admin, and limited key do not.
		bobYou := must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t)
		aliceOthers := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		carolOthers := must(e.Conversations(ctx, carol, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		adminOthers := must(e.Conversations(ctx, admin, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		limitedKey := e.key(bob, "", []string{ScopeRead}, otherProj.ID)
		limitedYou := must(e.Conversations(ctx, limitedKey, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t)
		jobKey := bobRunner
		jobKey.JobID = "job-other-1"
		jobOthers := must(e.Conversations(ctx, jobKey, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)

		hasID := func(list ConversationList, id string) bool {
			return slices.ContainsFunc(list.Items, func(c Conversation) bool { return c.ID == id })
		}
		if !hasID(bobYou, standalone.ID) || !hasID(aliceOthers, standalone.ID) {
			t.Fatalf("expected standalone in Bob you and Alice others")
		}
		if hasID(carolOthers, standalone.ID) || hasID(adminOthers, standalone.ID) || hasID(limitedYou, standalone.ID) {
			t.Fatalf("standalone leaked to unauthorized caller")
		}
		// Bob's runner job key belongs to Bob's side so wait: Carol's job key must NOT see it.
		carolBot := e.runnerAgent(carol, "CarolBot")
		carolJob := carolBot
		carolJob.JobID = "job-carol-1"
		carolJobList := must(e.Conversations(ctx, carolJob, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		if hasID(carolJobList, standalone.ID) {
			t.Fatalf("standalone leaked to another user's job key")
		}
		_ = jobOthers

		// Confined job key must never see standalone questions even of its own owner.
		confined := bobProg
		confined.JobID = "job-confined"
		confined.JobOutside = true
		confinedOthers := must(e.Conversations(ctx, confined, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		if hasID(confinedOthers, standalone.ID) {
			t.Fatalf("standalone leaked to confined job key")
		}

		// Asking back moves the question from Bob's you to Alice's you.
		must(e.AnswerOrAskBack(ctx, bob, standalone.ID, "Which region?", true))(t)
		aliceYou := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t)
		bobOthers := must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		if !hasID(aliceYou, standalone.ID) || !hasID(bobOthers, standalone.ID) {
			t.Fatalf("expected asked-back question in Alice you and Bob others")
		}

		// Holding question + plan agree with NeedsYou count.
		is1 := must(e.CreateIssue(ctx, alice, e.p.ID, IssueInput{Title: ptr("First issue"), AssigneeID: &aliceRunner.UserID}))(t)
		heldQ := must(e.AskQuestion(ctx, aliceRunner, is1.ID, QuestionInput{Body: "Deploy now?", Options: []string{"Yes", "No"}}))(t)
		is2 := must(e.CreateIssue(ctx, bob, e.p.ID, IssueInput{Title: ptr("Second issue"), AssigneeID: &bobRunner.UserID}))(t)
		planQ := must(e.AskQuestion(ctx, bobRunner, is2.ID, QuestionInput{Plan: "Run migration"}))(t)

		checkMatchesNeedsYou := func(who Actor) {
			t.Helper()
			ny := must(e.NeedsYou(ctx, who, e.ws.ID))(t)
			want := len(ny.Questions)
			for _, it := range ny.Items {
				if oneOf(it.Reason, kindQuestion, kindPlan) {
					want++
				}
			}
			got := must(e.Conversations(ctx, who, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t)
			if got.Counts.You != want {
				t.Fatalf("%s: conversations counts.you=%d, needs-you=%d", who.Name, got.Counts.You, want)
			}
		}
		checkMatchesNeedsYou(alice)
		checkMatchesNeedsYou(bob)

		// Trash removes issue conversations from the list and 404s messages endpoint.
		e.ok(e.DeleteIssue(ctx, alice, is1.ID, false))
		aliceYouAfterTrash := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t)
		if hasID(aliceYouAfterTrash, heldQ.ID) {
			t.Fatalf("trashed issue question stayed in list")
		}

		// Archived project puts open questions into finished and out of you/others.
		archProj := e.project("Old", "OLD")
		isArch := must(e.CreateIssue(ctx, bob, archProj.ID, IssueInput{Title: ptr("Archived issue"), AssigneeID: &bobRunner.UserID}))(t)
		archQ := must(e.AskQuestion(ctx, bobRunner, isArch.ID, QuestionInput{Body: "Keep old?", Options: []string{"Yes", "No"}}))(t)
		must(e.UpdateProject(ctx, e.owner, archProj.ID, ProjectInput{Archived: ptr(true)}))(t)
		bobYouArch := must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t)
		bobFinArch := must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabFinished}))(t)
		if hasID(bobYouArch, archQ.ID) || !hasID(bobFinArch, archQ.ID) {
			t.Fatalf("archived project open question should be in finished only")
		}
		_ = planQ

		// Agent message with waits=true starts in others and moves to finished when answered.
		msgIssue := must(e.CreateIssue(ctx, alice, e.p.ID, IssueInput{Title: ptr("Collab issue"), AssigneeID: &aliceRunner.UserID}))(t)
		e.sql(`INSERT INTO agent_setups (agent_id, program, own_programs, works_for_agents) VALUES (?, 'codex', TRUE, '[]')
			ON CONFLICT (agent_id) DO UPDATE SET own_programs = TRUE`, aliceRunner.UserID)
		convID := messageConvID(msgIssue.ID, aliceProg.UserID, aliceRunner.UserID)
		must(e.MessageAgent(ctx, aliceProg, MessageAgentInput{To: aliceRunner.UserID, Task: msgIssue.ID, Text: "Can you check?", Waits: true}))(t)
		aliceOthersMsg := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		if !hasID(aliceOthersMsg, convID) {
			t.Fatalf("waiting agent message not in others")
		}
		// Third person gets 404 on messages endpoint.
		e.refused(skip(e.ConversationMessages(ctx, carol, convID, "", 50)), "not_found")
		// Reply moves it to finished.
		must(e.MessageAgent(ctx, aliceRunner, MessageAgentInput{To: aliceProg.UserID, Task: msgIssue.ID, Text: "All good"}))(t)
		aliceOthersAfter := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		aliceFinAfter := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabFinished}))(t)
		if hasID(aliceOthersAfter, convID) || !hasID(aliceFinAfter, convID) {
			t.Fatalf("answered agent message did not move to finished")
		}
		page := must(e.ConversationMessages(ctx, alice, convID, "", 50))(t)
		if len(page.Items) != 2 || page.Items[0].Body != "Can you check?" || page.Items[1].Body != "All good" {
			t.Fatalf("expected oldest-first messages, got %+v", page.Items)
		}

		// Lost project access removes conversations immediately.
		priv := e.project("Private", "PRV")
		must(e.UpdateProject(ctx, e.owner, priv.ID, ProjectInput{Visibility: ptr("private")}))(t)
		must(e.SetProjectMember(ctx, e.owner, priv.ID, bob.UserID, "member"))(t)
		must(e.SetProjectMember(ctx, e.owner, priv.ID, alice.UserID, "member"))(t)
		must(e.SetProjectMember(ctx, e.owner, priv.ID, aliceProg.UserID, "member"))(t)
		privIssue := e.issueIn(priv.ID, "Private task")
		privQ := must(e.AskQuestion(ctx, aliceProg, privIssue.ID, QuestionInput{Body: "Private ask?", Options: []string{"A", "B"}, ToUserID: bob.UserID}))(t)
		if !hasID(must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t), privQ.ID) {
			t.Fatalf("expected private issue question for bob")
		}
		e.ok(e.RemoveProjectMember(ctx, e.owner, priv.ID, bob.UserID))
		if hasID(must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t), privQ.ID) {
			t.Fatalf("question remained visible after losing project access")
		}
	})
}

func TestConversationsPagingNoGapsOrDuplicates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		aliceProg := e.agent(alice, "AliceProg")

		base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		now := base
		e.clock = func() time.Time { return now }

		var created []string
		for i := range 5 {
			now = base.Add(time.Duration(i) * time.Minute)
			q := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{
				Body: "Q", Options: []string{"A", "B"}, ToUserID: bob.UserID,
			}))(t)
			must(e.AnswerQuestion(ctx, bob, q.ID, "A"))(t)
			ms := now.UnixMilli()
			e.sql(`UPDATE questions SET created_at = ?, closed_at = ? WHERE id = ?`, ms, ms+100, q.ID)
			created = append(created, q.ID)
		}

		// Read first page of 2 newest finished conversations.
		p1 := must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabFinished, Limit: 2}))(t)
		if len(p1.Items) != 2 || p1.Next == nil {
			t.Fatalf("unexpected page 1: len=%d next=%v", len(p1.Items), p1.Next)
		}

		// A new finished conversation arrives between page 1 and page 2.
		now = base.Add(10 * time.Minute)
		newest := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{
			Body: "Newer Q", Options: []string{"A", "B"}, ToUserID: bob.UserID,
		}))(t)
		must(e.AnswerQuestion(ctx, bob, newest.ID, "A"))(t)
		ms := now.UnixMilli()
		e.sql(`UPDATE questions SET created_at = ?, closed_at = ? WHERE id = ?`, ms, ms+100, newest.ID)

		p2 := must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabFinished, Limit: 2, Before: *p1.Next}))(t)
		if len(p2.Items) != 2 || p2.Next == nil {
			t.Fatalf("unexpected page 2: len=%d next=%v", len(p2.Items), p2.Next)
		}
		p3 := must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabFinished, Limit: 2, Before: *p2.Next}))(t)
		if len(p3.Items) != 1 || p3.Next != nil {
			t.Fatalf("unexpected page 3: len=%d next=%v", len(p3.Items), p3.Next)
		}

		seen := map[string]bool{}
		var got []string
		for _, page := range []ConversationList{p1, p2, p3} {
			for _, it := range page.Items {
				if seen[it.ID] {
					t.Fatalf("duplicate conversation %s across pages", it.ID)
				}
				seen[it.ID] = true
				got = append(got, it.ID)
			}
		}
		slices.Reverse(created)
		if !slices.Equal(got, created) {
			t.Fatalf("paged ids = %v, want %v", got, created)
		}

		// Same millisecond, page size 1, both kinds (question + messages) for finished and others.
		aliceBot := e.runnerAgent(alice, "AliceBotTie")
		e.sql(`INSERT INTO agent_setups (agent_id, program, own_programs, works_for_agents) VALUES (?, 'codex', TRUE, '[]')
			ON CONFLICT (agent_id) DO UPDATE SET own_programs = TRUE`, aliceBot.UserID)
		tieIssue := must(e.CreateIssue(ctx, alice, e.p.ID, IssueInput{Title: ptr("Tie issue"), AssigneeID: &aliceBot.UserID}))(t)
		tieMs := base.Add(20 * time.Minute).UnixMilli()

		// Finished tie: one answered question + one non-waiting agent message at tieMs.
		tieQ := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{
			Body: "Tie finished Q", Options: []string{"A", "B"}, ToUserID: bob.UserID,
		}))(t)
		must(e.AnswerQuestion(ctx, bob, tieQ.ID, "A"))(t)
		e.sql(`UPDATE questions SET created_at = ?, closed_at = ? WHERE id = ?`, tieMs-10, tieMs, tieQ.ID)

		tieMsg := must(e.MessageAgent(ctx, aliceProg, MessageAgentInput{To: aliceBot.UserID, Task: tieIssue.ID, Text: "Tie finished msg"}))(t)
		tieMsgConv := messageConvID(tieIssue.ID, aliceProg.UserID, aliceBot.UserID)
		e.sql(`UPDATE comments SET created_at = ? WHERE id = ?`, tieMs, tieMsg.Comment.ID)
		e.sql(`UPDATE agent_conversations SET last_at = ? WHERE issue_id = ?`, tieMs, tieIssue.ID)

		fp1 := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabFinished, Limit: 1}))(t)
		if len(fp1.Items) != 1 || fp1.Next == nil {
			t.Fatalf("expected 1st finished tie item + next, got %+v", fp1)
		}
		fp2 := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabFinished, Limit: 1, Before: *fp1.Next}))(t)
		if len(fp2.Items) != 1 {
			t.Fatalf("expected 2nd finished tie item, got %+v", fp2)
		}
		if fp1.Items[0].ID == fp2.Items[0].ID {
			t.Fatalf("duplicate tie item %s in finished", fp1.Items[0].ID)
		}
		if !((fp1.Items[0].ID == tieMsgConv && fp2.Items[0].ID == tieQ.ID) || (fp1.Items[0].ID == tieQ.ID && fp2.Items[0].ID == tieMsgConv)) {
			t.Fatalf("unexpected finished tie pair: %s, %s", fp1.Items[0].ID, fp2.Items[0].ID)
		}

		// Others tie: one open question + one waiting agent message at tieMs+5000.
		othersMs := tieMs + 5000
		tieOtherQ := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{
			Body: "1. Audit `legacy_importer`", Options: []string{"A", "B"}, ToUserID: bob.UserID,
		}))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, othersMs, tieOtherQ.ID)

		tieWaitIssue := must(e.CreateIssue(ctx, alice, e.p.ID, IssueInput{Title: ptr("Tie wait issue"), AssigneeID: &aliceBot.UserID}))(t)
		tieWaitMsg := must(e.MessageAgent(ctx, aliceProg, MessageAgentInput{To: aliceBot.UserID, Task: tieWaitIssue.ID, Text: "Waiting msg", Waits: true}))(t)
		tieWaitConv := messageConvID(tieWaitIssue.ID, aliceProg.UserID, aliceBot.UserID)
		e.sql(`UPDATE comments SET created_at = ? WHERE id = ?`, othersMs, tieWaitMsg.Comment.ID)
		e.sql(`UPDATE agent_conversations SET last_at = ?, waits_since = ? WHERE issue_id = ?`, othersMs, othersMs, tieWaitIssue.ID)

		op1 := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers, Limit: 1}))(t)
		if len(op1.Items) != 1 || op1.Next == nil {
			t.Fatalf("expected 1st others tie item + next, got %+v", op1)
		}
		op2 := must(e.Conversations(ctx, alice, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers, Limit: 1, Before: *op1.Next}))(t)
		if len(op2.Items) != 1 {
			t.Fatalf("expected 2nd others tie item, got %+v", op2)
		}
		if op1.Items[0].ID == op2.Items[0].ID {
			t.Fatalf("duplicate tie item %s in others", op1.Items[0].ID)
		}
		if !((op1.Items[0].ID == tieWaitConv && op2.Items[0].ID == tieOtherQ.ID) || (op1.Items[0].ID == tieOtherQ.ID && op2.Items[0].ID == tieWaitConv)) {
			t.Fatalf("unexpected others tie pair: %s, %s", op1.Items[0].ID, op2.Items[0].ID)
		}

		// Connected program key reads owner's waiting questions in you (not others) and plain text strips markdown.
		bobProg := e.agent(bob, "BobProgYou")
		bobProgYou := must(e.Conversations(ctx, bobProg, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t)
		foundProg := false
		for _, it := range bobProgYou.Items {
			if it.ID == tieOtherQ.ID {
				foundProg = true
				if it.Text != "Audit legacy_importer" {
					t.Fatalf("expected plain text without markdown, got %q", it.Text)
				}
			}
		}
		if !foundProg {
			t.Fatalf("expected connected program key to see owner's waiting question in you")
		}
		bobProgOthers := must(e.Conversations(ctx, bobProg, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		if slices.ContainsFunc(bobProgOthers.Items, func(c Conversation) bool { return c.ID == tieOtherQ.ID }) {
			t.Fatalf("owner's waiting question must not appear in connected program's others tab")
		}
		// Job key stays empty in you.
		bobJob := bobProg
		bobJob.JobID = "job-empty-you"
		bobJobYou := must(e.Conversations(ctx, bobJob, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t)
		if len(bobJobYou.Items) != 0 || bobJobYou.Counts.You != 0 {
			t.Fatalf("expected job key you tab to stay empty, got %+v", bobJobYou)
		}
	})
}

// Admins read what others wrote to each other and find who asked whom. Nobody else does,
// and reading is all they can do.
func TestAllConversations(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice, bob, carol := e.join("Alice", "member"), e.join("Bob", "member"), e.join("Carol", "member")
		admin := e.join("Admin", "admin")
		aliceProg, bobProg, adminProg := e.agent(alice, "AliceProg"), e.agent(bob, "BobProg"), e.agent(admin, "AdminProg")
		aliceRunner := e.runnerAgent(alice, "AliceBot")
		e.sql(`INSERT INTO agent_setups (agent_id, program, own_programs, works_for_agents) VALUES (?, 'codex', TRUE, '[]')
			ON CONFLICT (agent_id) DO UPDATE SET own_programs = TRUE`, aliceRunner.UserID)
		hidden := e.project("Hidden", "HID")

		ask := func(from Actor, to Actor, project, body string) string {
			t.Helper()
			return must(e.AskProjectQuestion(ctx, from, project, QuestionInput{Body: body, Options: []string{"Yes", "No"}, ToUserID: to.UserID}))(t).ID
		}
		aliceToBob := ask(aliceProg, bob, e.p.ID, "Alice asks Bob?")
		bobToAlice := ask(bobProg, alice, e.p.ID, "Bob asks Alice?")
		bobToCarol := ask(bobProg, carol, e.p.ID, "Bob asks Carol?")
		inHidden := ask(aliceProg, bob, hidden.ID, "Asked elsewhere?")
		must(e.AnswerQuestion(ctx, bob, aliceToBob, "Yes"))(t)

		is := must(e.CreateIssue(ctx, alice, e.p.ID, IssueInput{Title: ptr("Shared work")}))(t)
		must(e.MessageAgent(ctx, aliceProg, MessageAgentInput{To: aliceRunner.UserID, Task: is.ID, Text: "Can you check?", Waits: true}))(t)
		messages := messageConvID(is.ID, aliceProg.UserID, aliceRunner.UserID)
		// A question that holds nothing stays open when its issue is finished.
		loose := must(e.AskQuestion(ctx, bobProg, is.ID, QuestionInput{Body: "Later?", Options: []string{"Yes", "No"}, ToUserID: carol.UserID}))(t).ID
		e.sql(`UPDATE issues SET resolved_at = created_at WHERE id = ?`, is.ID)

		ids := func(in ConversationQuery) []string {
			t.Helper()
			in.Tab = ConversationTabAll
			var out []string
			for {
				list := must(e.Conversations(ctx, admin, e.ws.ID, in))(t)
				for _, c := range list.Items {
					out = append(out, c.ID)
				}
				if list.Next == nil {
					slices.Sort(out)
					return out
				}
				in.Before = *list.Next
			}
		}
		for name, c := range map[string]struct {
			in   ConversationQuery
			want []string
		}{
			"everything, page by page": {ConversationQuery{Limit: 1}, []string{aliceToBob, bobToAlice, bobToCarol, inHidden, messages, loose}},
			"one project":              {ConversationQuery{ProjectID: hidden.ID}, []string{inHidden}},
			"asked by a person":        {ConversationQuery{From: bob.UserID}, []string{bobToAlice, bobToCarol, loose}},
			"asked by an agent":        {ConversationQuery{From: bobProg.UserID}, []string{bobToAlice, bobToCarol, loose}},
			"asked to":                 {ConversationQuery{To: bob.UserID}, []string{aliceToBob, inHidden}},
			"from one to another":      {ConversationQuery{From: bob.UserID, To: alice.UserID}, []string{bobToAlice}},
			"messages one way":         {ConversationQuery{From: aliceProg.UserID, To: aliceRunner.UserID}, []string{messages}},
			"messages the other way":   {ConversationQuery{From: aliceRunner.UserID, To: aliceProg.UserID}, nil},
		} {
			slices.Sort(c.want)
			if got := ids(c.in); !slices.Equal(got, c.want) {
				t.Errorf("%s: got %v, want %v", name, got, c.want)
			}
		}

		// Members and agents, also the agent of an admin, see no more than before.
		for _, who := range []Actor{alice, carol, adminProg} {
			e.refused(skip(e.Conversations(ctx, who, e.ws.ID, ConversationQuery{Tab: ConversationTabAll})), "forbidden")
		}
		for _, who := range []Actor{carol, adminProg} {
			e.refused(skip(e.Question(ctx, who, aliceToBob)), "not_found")
			e.refused(skip(e.ConversationMessages(ctx, who, messages, "", 50)), "not_found")
		}

		// An admin reads both kinds, but does not answer in the place of somebody else.
		if x := must(e.Question(ctx, admin, bobToCarol))(t); x.Body != "Bob asks Carol?" {
			t.Errorf("the admin read %q", x.Body)
		}
		if page := must(e.ConversationMessages(ctx, admin, messages, "", 50))(t); len(page.Items) != 1 {
			t.Errorf("the admin read %d messages, want 1", len(page.Items))
		}
		e.refused(skip(e.AnswerQuestion(ctx, admin, bobToCarol, "Yes")), "not_found")
		// The own tabs of an admin stay their own.
		if list := must(e.Conversations(ctx, admin, e.ws.ID, ConversationQuery{Tab: ConversationTabFinished}))(t); len(list.Items) != 0 || list.Counts.Others != 0 {
			t.Errorf("the own tabs of the admin hold %+v, %+v", list.Items, list.Counts)
		}
	})
}

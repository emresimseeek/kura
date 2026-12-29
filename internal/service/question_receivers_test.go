package service

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestQuestionSeveralReceivers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		carol := e.join("Carol", "member")
		dave := e.join("Dave", "member")
		viewer := e.join("Vera", "viewer")
		_, aliceKey, _, _ := newWakeConnection(t, e, alice, "AliceProg")
		_, bobKey, _, bobWake := newWakeConnection(t, e, bob, "BobProg")
		_, carolKey, _, carolWake := newWakeConnection(t, e, carol, "CarolProg")
		daveProg := e.agent(dave, "DaveProg")
		runner := e.agent(alice, "RunnerBot")
		e.sql(`UPDATE users SET agent_type = ? WHERE id = ?`, agentRunner, runner.UserID)
		aliceOther := e.agent(alice, "AliceOther")

		outsider := e.person("Secret Outsider")

		// Private project member limited to privProj cannot see e.p.
		privProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Private"), Key: ptr("PRV"), Visibility: ptr("private")}))(t)
		privMember := e.join("Hidden Member", "member")
		e.sql(`UPDATE workspace_members SET limited = TRUE WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, privMember.UserID)
		must(e.SetProjectMember(ctx, e.owner, privProj.ID, privMember.UserID, "member"))(t)

		// Add a project repo address so wake hooks match e.p.
		const repo = "example.test/team/app"
		must(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: repo}))(t)

		// Validation refusals leave nothing written.
		is := e.issue("Multi target", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, is.ID, ClaimInput{}))(t)
		beforeQ := e.count(`SELECT COUNT(*) FROM questions`)

		e.refused(skip(e.AskQuestion(ctx, aliceKey, is.ID, QuestionInput{Body: "Both?", ToUserID: bob.UserID, ToUserIDs: []string{carol.UserID}})), "invalid")
		e.refused(skip(e.AskQuestion(ctx, aliceKey, is.ID, QuestionInput{Plan: "Plan", ToUserIDs: []string{bob.UserID, carol.UserID}})), "invalid")
		tooMany := make([]string, 11)
		for i := range tooMany {
			tooMany[i] = bob.UserID
		}
		e.refused(skip(e.AskQuestion(ctx, aliceKey, is.ID, QuestionInput{Body: "Many?", ToUserIDs: tooMany})), "invalid")

		// Outsider and hidden project member: refuse by what the caller wrote, never leaking account name.
		_, errOut := e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Leak?", ToUserIDs: []string{bob.UserID, outsider.UserID}})
		e.refused(errOut, "invalid")
		if !strings.Contains(errOut.Error(), outsider.UserID) || strings.Contains(errOut.Error(), "Secret Outsider") {
			t.Fatalf("outsider error leaked or omitted ID: %q", errOut.Error())
		}
		// Viewer in the project: error names the visible member.
		_, errViewer := e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Viewer?", ToUserIDs: []string{bob.UserID, viewer.UserID}})
		e.refused(errViewer, "invalid")
		if !strings.Contains(errViewer.Error(), "Vera") {
			t.Fatalf("viewer error should name Vera: %q", errViewer.Error())
		}
		// Runner agent: refused naming runner agent.
		_, errRunner := e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Runner?", ToUserIDs: []string{bob.UserID, runner.UserID}})
		e.refused(errRunner, "invalid")
		if !strings.Contains(errRunner.Error(), "RunnerBot") || !strings.Contains(errRunner.Error(), "message_agent") {
			t.Fatalf("runner error should name RunnerBot and message_agent: %q", errRunner.Error())
		}
		// Private project member cannot be asked in a project they cannot read: ID only.
		_, errPriv := e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Hidden?", ToUserIDs: []string{bob.UserID, privMember.UserID}})
		e.refused(errPriv, "invalid")
		if strings.Contains(errPriv.Error(), "Hidden Member") {
			t.Fatalf("private member error leaked name: %q", errPriv.Error())
		}
		if got := e.count(`SELECT COUNT(*) FROM questions`); got != beforeQ {
			t.Fatalf("refused calls wrote %d questions", got-beforeQ)
		}

		// Agent and its owner, or duplicate person, deduplicate to one receiver with no question_receivers rows.
		single := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Dup?", ToUserIDs: []string{bob.UserID, bobKey.UserID, bob.UserID}}))(t)
		if deref(single.ToUserID) != bob.UserID || single.WaitFor != waitForOne || len(single.Receivers) != 0 {
			t.Fatalf("deduped question = %+v, want single to bob with empty receivers", single)
		}
		if n := e.count(`SELECT COUNT(*) FROM question_receivers WHERE question_id = ?`, single.ID); n != 0 {
			t.Fatalf("deduped single question wrote %d receiver rows", n)
		}
		singleAliceCh, stopSingleAlice := e.watchMailbox(alice.UserID)
		singleBobCh, stopSingleBob := e.watchMailbox(bob.UserID)
		must(e.WithdrawQuestion(ctx, aliceKey, single.ID))(t)
		stopSingleAlice()
		stopSingleBob()
		for name, ch := range map[string]<-chan struct{}{"alice": singleAliceCh, "bob": singleBobCh} {
			select {
			case <-ch:
			default:
				t.Fatalf("withdraw of single-receiver question did not wake %s", name)
			}
		}
		if ny := must(e.NeedsYou(ctx, bob, e.ws.ID))(t); len(ny.Questions) != 0 {
			t.Fatalf("bob still has withdrawn single-receiver question in NeedsYou: %+v", ny.Questions)
		}
		if wq, _, err := e.OwnerWaitingQuestions(ctx, bobKey, e.ws.ID, ""); err != nil || len(wq) != 0 {
			t.Fatalf("bob still has withdrawn single-receiver question in OwnerWaitingQuestions: %+v (%v)", wq, err)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.kind = 'agent.withdrew' AND ev.new_value = ?`, single.ID); n != 0 {
			t.Fatalf("expected 0 notifications for withdrawn single-receiver question, got %d", n)
		}

		// Ask standalone question to Bob and Carol; Dave is a third person.
		q := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Which harbour?", ToUserIDs: []string{bob.UserID, carolKey.UserID}}))(t)
		if q.WaitFor != waitForOne || deref(q.ToUserID) != bob.UserID || len(q.Receivers) != 2 {
			t.Fatalf("unexpected multi-receiver question: %+v", q)
		}
		if deref(q.Receivers[0].UserID) != bob.UserID || deref(q.Receivers[1].UserID) != carol.UserID {
			t.Fatalf("receiver order = %+v, want [bob, carol]", q.Receivers)
		}
		if q.Delivery != nil || q.Receivers[0].Delivery == nil || q.Receivers[1].Delivery == nil {
			t.Fatalf("expected delivery on each receiver only, got q.Delivery=%+v r0=%+v r1=%+v", q.Delivery, q.Receivers[0].Delivery, q.Receivers[1].Delivery)
		}

		// Third person sees nothing of a standalone question.
		e.refused(skip(e.Question(ctx, dave, q.ID)), "not_found")
		e.refused(skip(e.Question(ctx, daveProg, q.ID)), "not_found")
		e.refused(skip(e.AnswerOrAskBack(ctx, dave, q.ID, "Nope", false)), "not_found")
		e.refused(skip(e.NoteOnQuestion(ctx, dave, q.ID, "Nope")), "not_found")
		if needs := must(e.NeedsYou(ctx, dave, e.ws.ID))(t); len(needs.Questions) != 0 {
			t.Fatalf("third person saw standalone question in NeedsYou: %+v", needs.Questions)
		}
		if convs := must(e.Conversations(ctx, dave, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t); len(convs.Items) != 0 {
			t.Fatalf("third person saw standalone question in Conversations: %+v", convs.Items)
		}
		if notifs := must(e.Notifications(ctx, dave, NotificationQuery{}))(t); len(notifs.Items) != 0 {
			t.Fatalf("third person got notification: %+v", notifs.Items)
		}

		// Both Bob and Carol see it in NeedsYou and Conversations (with to_ids), and both hear it in waiting notices and wake.
		for _, who := range []Actor{bob, carol} {
			ny := must(e.NeedsYou(ctx, who, e.ws.ID))(t)
			if len(ny.Questions) != 1 || ny.Questions[0].ID != q.ID {
				t.Fatalf("%s NeedsYou questions = %+v, want [%s]", who.UserID, ny.Questions, q.ID)
			}
			convs := must(e.Conversations(ctx, who, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t)
			if len(convs.Items) != 1 || convs.Items[0].ID != q.ID || !slices.Equal(convs.Items[0].ToIDs, []string{bob.UserID, carol.UserID}) {
				t.Fatalf("%s Conversations you = %+v, want q with to_ids", who.UserID, convs.Items)
			}
		}

		// Seen is tracked per receiver; first fills questions.seen_at/seen_by, second still marks its own row.
		seenBob := must(e.MarkQuestionSeen(ctx, bobKey, q.ID))(t)
		if seenBob.SeenAt == nil || deref(seenBob.SeenBy) != bobKey.UserID {
			t.Fatalf("first seen did not fill question: %+v", seenBob)
		}
		if seenBob.Receivers[0].SeenAt == nil || deref(seenBob.Receivers[0].SeenBy) != bobKey.UserID || seenBob.Receivers[1].SeenAt != nil {
			t.Fatalf("bob seen rows wrong: %+v", seenBob.Receivers)
		}
		seenCarol := must(e.MarkQuestionSeen(ctx, carolKey, q.ID))(t)
		if deref(seenCarol.SeenBy) != bobKey.UserID {
			t.Fatalf("second seen overwrote question.seen_by: %+v", seenCarol)
		}
		if seenCarol.Receivers[1].SeenAt == nil || deref(seenCarol.Receivers[1].SeenBy) != carolKey.UserID {
			t.Fatalf("carol seen row not recorded: %+v", seenCarol.Receivers)
		}
		// Calling Question again shows no delivery on either seen receiver.
		qSeen := must(e.Question(ctx, aliceKey, q.ID))(t)
		if qSeen.Receivers[0].Delivery != nil || qSeen.Receivers[1].Delivery != nil {
			t.Fatalf("seen receivers should omit delivery: %+v", qSeen.Receivers)
		}

		// Bob asks back: waits_for_asker stays false, Carol is NOT woken and Carol's mail item stays at :0.
		aliceABCh, stopAliceAB := e.watchMailbox(alice.UserID)
		ab := must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", q.ID, "North or south?", false, "", true))(t)
		stopAliceAB()
		select {
		case <-aliceABCh:
		default:
			t.Fatalf("bob ask-back on multi-receiver question did not wake alice")
		}
		if ab.WaitsForAsker || ab.State != "open" {
			t.Fatalf("ask-back turned question round: %+v", ab)
		}
		if c, _, err := receiverTextCountAndLastAt(ctx, e.DB.Q(), q.ID); err != nil || c != 0 {
			t.Fatalf("receiverTextCount after ask-back = %d (%v), want 0", c, err)
		}
		// Mark Carol's :0 already opened so we verify Bob's ask-back doesn't trigger a new wake for Carol.
		e.clock = func() time.Time { return time.UnixMilli(ab.Texts[0].CreatedAt + 1000) }
		e.sql(`INSERT INTO mailbox_items (user_id, item, session, opened_at) VALUES (?, ?, '', ?) ON CONFLICT (user_id, item) DO UPDATE SET opened_at = excluded.opened_at`,
			carol.UserID, questionMailItem(q.ID, 0), ab.CreatedAt)
		carolPoll := must(e.PollWake(ctx, carolWake, WakePollInput{SessionID: "c1", Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
		if len(carolPoll.Items) != 0 {
			t.Fatalf("carol was woken by bob's ask-back: %+v", carolPoll.Items)
		}
		// Asker gets question.asked_back notification.
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'question.asked_back' AND ev.new_value = ?`, aliceKey.UserID, q.ID); n != 1 {
			t.Fatalf("asker expected 1 question.asked_back notice, got %d", n)
		}

		// Asking agent replies with answer_question (no ask_back): never ends the question, bumps count to 1, wakes both Bob and Carol.
		bobRepCh, stopBobRep := e.watchMailbox(bob.UserID)
		carolRepCh, stopCarolRep := e.watchMailbox(carol.UserID)
		rep := must(e.AnswerOrAskBackAsAgent(ctx, aliceKey, "", q.ID, "North harbour", false, "", false))(t)
		stopBobRep()
		stopCarolRep()
		for name, ch := range map[string]<-chan struct{}{"bob": bobRepCh, "carol": carolRepCh} {
			select {
			case <-ch:
			default:
				t.Fatalf("asker reply on multi-receiver question did not wake %s", name)
			}
		}
		if rep.State != "open" || rep.WaitsForAsker || len(rep.Texts) != 2 {
			t.Fatalf("asker reply ended question or lost text: %+v", rep)
		}
		if c, _, err := receiverTextCountAndLastAt(ctx, e.DB.Q(), q.ID); err != nil || c != 1 {
			t.Fatalf("receiverTextCount after asker reply = %d (%v), want 1", c, err)
		}
		e.clock = func() time.Time { return time.UnixMilli(rep.Texts[1].CreatedAt + 1000) }
		// Bob hasn't answered, Carol hasn't answered; Carol now wakes for :1.
		carolPoll2 := must(e.PollWake(ctx, carolWake, WakePollInput{SessionID: "c1", Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
		if !slices.ContainsFunc(carolPoll2.Items, func(it WakeItem) bool { return it.ID == q.ID }) {
			t.Fatalf("carol was not woken by asker reply: %+v", carolPoll2.Items)
		}

		// Asking agent's owner (not a receiver) cannot reply on a standalone question once the asking agent already replied.
		e.refused(skip(e.AnswerOrAskBack(ctx, alice, q.ID, "Not a receiver", false)), "forbidden")

		// First answer ends it for all; Carol loses it from NeedsYou, waiting notice, and wake, and still finds it in Conversations.
		aliceAnsCh, stopAliceAns := e.watchMailbox(alice.UserID)
		ans := must(e.AnswerOrAskBack(ctx, bob, q.ID, "Go north", false))(t)
		stopAliceAns()
		select {
		case <-aliceAnsCh:
		default:
			t.Fatalf("bob answer on multi-receiver question did not wake alice")
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'question.answered' AND ev.new_value = ?`, aliceKey.UserID, q.ID); n != 1 {
			t.Fatalf("asker expected 1 question.answered notice, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.kind = 'agent.answered' AND ev.new_value = ?`, q.ID); n != 0 {
			t.Fatalf("expected 0 agent.answered notifications for multi-receiver question, got %d", n)
		}
		if ans.State != "answered" || deref(ans.Answer) != "Go north" || deref(ans.AnsweredBy) != bob.UserID {
			t.Fatalf("unexpected answered question: %+v", ans)
		}
		if deref(ans.Receivers[0].Answer) != "Go north" || deref(ans.Receivers[0].AnsweredBy) != bob.UserID || ans.Receivers[0].AnsweredAt == nil || ans.Receivers[1].Answer != nil {
			t.Fatalf("receiver answer fields wrong: %+v", ans.Receivers)
		}
		if ny := must(e.NeedsYou(ctx, carol, e.ws.ID))(t); len(ny.Questions) != 0 {
			t.Fatalf("carol still has answered question in NeedsYou: %+v", ny.Questions)
		}
		if wq, _, err := e.OwnerWaitingQuestions(ctx, carolKey, e.ws.ID, ""); err != nil || len(wq) != 0 {
			t.Fatalf("carol still has answered question in OwnerWaitingQuestions: %+v (%v)", wq, err)
		}
		if bobPoll := must(e.PollWake(ctx, bobWake, WakePollInput{SessionID: "b1", Repo: repo, WaitSeconds: ptr(int64(0))}))(t); slices.ContainsFunc(bobPoll.Items, func(it WakeItem) bool { return it.ID == q.ID }) {
			t.Fatalf("bob woken for answered question: %+v", bobPoll.Items)
		}
		for _, who := range []Actor{bob, carol} {
			fin := must(e.Conversations(ctx, who, e.ws.ID, ConversationQuery{Tab: ConversationTabFinished}))(t)
			if !slices.ContainsFunc(fin.Items, func(it Conversation) bool {
				return it.ID == q.ID && it.Question != nil && deref(it.Question.Answer) == "Go north" && slices.Equal(it.ToIDs, []string{bob.UserID, carol.UserID})
			}) {
				t.Fatalf("%s cannot find answered multi-receiver question in Conversations finished: %+v", who.UserID, fin.Items)
			}
		}

		// Note after answer: asker notes -> tells both receivers; receiver notes -> tells asker.
		must(e.NoteOnQuestion(ctx, aliceKey, q.ID, "Confirmed, thanks"))(t)
		for _, recv := range []Actor{bob, carol} {
			if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'question.noted' AND ev.new_value = ?`, recv.UserID, q.ID); n != 1 {
				t.Fatalf("receiver %s expected 1 question.noted after asker note, got %d", recv.UserID, n)
			}
		}
		must(e.NoteOnQuestion(ctx, carol, q.ID, "Noted on my end"))(t)
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'question.noted' AND ev.new_value = ?`, aliceKey.UserID, q.ID); n != 1 {
			t.Fatalf("asker expected 1 question.noted after receiver note, got %d", n)
		}

		// Issue-linked multi-receiver question: passing on refused, team_collab lists both, talk hides it, race allows one winner.
		qIssue := must(e.AskQuestion(ctx, aliceKey, is.ID, QuestionInput{Body: "Pick one?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qIssue.ID, "Pass", true, dave.UserID, false)), "wrong_state")
		ts := must(e.TeamStatus(ctx, alice, e.p.ID))(t)
		if !slices.ContainsFunc(ts.WaitingForPerson, func(wi TeamWaitingItem) bool {
			return wi.Key == is.Key && wi.For == "Bob, Carol"
		}) {
			t.Fatalf("team_status waiting for_name = %+v, want %s for Bob, Carol", ts.WaitingForPerson, is.Key)
		}
		if n := e.count(`SELECT COUNT(*) FROM talk_questions WHERE question_id = ?`, qIssue.ID); n != 0 {
			t.Fatalf("multi-receiver question entered talk_questions: %d", n)
		}
		// Two answers at once: exactly one wins, the other gets wrong_state.
		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, who := range []Actor{bob, carol} {
			wg.Add(1)
			go func(idx int, a Actor) {
				defer wg.Done()
				<-start
				_, errs[idx] = e.AnswerOrAskBack(ctx, a, qIssue.ID, fmt.Sprintf("Answer %d", idx), false)
			}(i, who)
		}
		close(start)
		wg.Wait()
		wins, conflicts := 0, 0
		for _, err := range errs {
			if err == nil {
				wins++
				continue
			}
			var apiErr *Error
			if errors.As(err, &apiErr) && apiErr.Code == "wrong_state" {
				conflicts++
			} else {
				t.Fatalf("unexpected concurrent answer error: %v", err)
			}
		}
		if wins != 1 || conflicts != 1 {
			t.Fatalf("concurrent answers: wins=%d conflicts=%d errs=%v", wins, conflicts, errs)
		}

		// When the asker's owner is a receiver too, it appears in their project chat and marks it unread.
		qOwnerRecv := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Both agree?", ToUserIDs: []string{alice.UserID, bob.UserID}}))(t)
		if n := e.count(`SELECT COUNT(*) FROM talk_questions WHERE question_id = ?`, qOwnerRecv.ID); n != 1 {
			t.Fatalf("expected multi-receiver question including owner in talk_questions, got %d", n)
		}
		if talk := must(e.ProjectTalk(ctx, alice, e.p.ID, aliceKey.UserID))(t); !talk.Unread || talk.OpenQuestions != 1 {
			t.Fatalf("owner chat = %+v, want unread=true open_questions=1", talk)
		}
		if msgs := questionMsgs(must(e.TalkMessages(ctx, alice, e.p.ID, aliceKey.UserID, "", 50))(t)); !slices.ContainsFunc(msgs, func(m TalkMessage) bool { return m.Question != nil && m.Question.ID == qOwnerRecv.ID }) {
			t.Fatalf("owner chat missing qOwnerRecv: %+v", msgs)
		}
		if ny := must(e.NeedsYou(ctx, alice, e.ws.ID))(t); !slices.ContainsFunc(ny.Questions, func(nq NeedQuestion) bool { return nq.ID == qOwnerRecv.ID }) {
			t.Fatalf("owner missing qOwnerRecv in NeedsYou: %+v", ny.Questions)
		}
		// Verify TalkAgentID is set for owner and empty for the other receiver on a holding issue question including owner.
		isOwnerRecv := e.issue("Owner recv issue", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, isOwnerRecv.ID, ClaimInput{}))(t)
		qOwnerIssue := must(e.AskQuestion(ctx, aliceKey, isOwnerRecv.ID, QuestionInput{Body: "Owner and Bob?", ToUserIDs: []string{alice.UserID, bob.UserID}}))(t)
		if ny := must(e.NeedsYou(ctx, alice, e.ws.ID))(t); !slices.ContainsFunc(ny.Items, func(n Need) bool {
			return n.Question != nil && n.Question.ID == qOwnerIssue.ID && n.TalkAgentID == aliceKey.UserID
		}) {
			t.Fatalf("owner NeedsYou missing talk_agent_id=%s for %s: %+v", aliceKey.UserID, qOwnerIssue.ID, ny.Items)
		}
		if ny := must(e.NeedsYou(ctx, bob, e.ws.ID))(t); !slices.ContainsFunc(ny.Items, func(n Need) bool { return n.Question != nil && n.Question.ID == qOwnerIssue.ID && n.TalkAgentID == "" }) {
			t.Fatalf("bob NeedsYou unexpectedly had talk_agent_id for %s: %+v", qOwnerIssue.ID, ny.Items)
		}
		must(e.AnswerOrAskBack(ctx, bob, qOwnerIssue.ID, "Settled", false))(t)

		// When the asker's owner is a receiver too, their own words count as an answer.
		must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qOwnerRecv.ID, "Clarify?", false, "", true))(t)
		ownerReply := must(e.AnswerOrAskBackAsAgent(ctx, aliceKey, "", qOwnerRecv.ID, "Clarified", false, "", false))(t)
		if ownerReply.State != "open" {
			t.Fatalf("asking agent reply ended question when owner was receiver: %+v", ownerReply)
		}
		ownerAns := must(e.AnswerOrAskBack(ctx, alice, qOwnerRecv.ID, "My answer", false))(t)
		if ownerAns.State != "answered" || deref(ownerAns.Answer) != "My answer" {
			t.Fatalf("asker owner answer did not end question: %+v", ownerAns)
		}
		// Same rule for another agent of the asker's owner.
		qOwnerRecv2 := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Second?", ToUserIDs: []string{alice.UserID, bob.UserID}}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qOwnerRecv2.ID, "Clarify 2?", false, "", true))(t)
		otherAgentAns := must(e.AnswerOrAskBackAsAgent(ctx, aliceOther, "", qOwnerRecv2.ID, "Owner agent answer", false, "", false))(t)
		if otherAgentAns.State != "answered" {
			t.Fatalf("owner's other agent did not end question: %+v", otherAgentAns)
		}

		// Second receiver cannot overwrite first answer by another receiver's program; that program's owner still can.
		qCorrStand := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Stand corr?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)
		aliceCorrAnsCh, stopAliceCorrAns := e.watchMailbox(alice.UserID)
		must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qCorrStand.ID, "BobProg says A", false, "", false))(t)
		stopAliceCorrAns()
		select {
		case <-aliceCorrAnsCh:
		default:
			t.Fatalf("agent answer on multi-receiver standalone question did not wake alice")
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'question.answered' AND ev.new_value = ?`, aliceKey.UserID, qCorrStand.ID); n != 1 {
			t.Fatalf("asker expected 1 question.answered notice on qCorrStand, got %d", n)
		}
		e.refused(skip(e.AnswerOrAskBack(ctx, carol, qCorrStand.ID, "Carol override", false)), "wrong_state")
		if got := must(e.Question(ctx, aliceKey, qCorrStand.ID))(t); deref(got.Answer) != "BobProg says A" || got.Receivers[1].Answer != nil {
			t.Fatalf("second receiver overwrote standalone answer: %+v", got)
		}
		aliceCorrCh, stopAliceCorr := e.watchMailbox(alice.UserID)
		corrStand := must(e.AnswerOrAskBack(ctx, bob, qCorrStand.ID, "Bob says B", false))(t)
		stopAliceCorr()
		select {
		case <-aliceCorrCh:
		default:
			t.Fatalf("owner correction on multi-receiver standalone question did not wake alice")
		}
		if deref(corrStand.Answer) != "Bob says B" || deref(corrStand.Receivers[0].Answer) != "Bob says B" || corrStand.Receivers[1].Answer != nil {
			t.Fatalf("owner correction failed on standalone question: %+v", corrStand)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'question.corrected' AND new_value = ?`, qCorrStand.ID); n != 1 {
			t.Fatalf("expected 1 question.corrected event, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'question.corrected' AND ev.new_value = ?`, aliceKey.UserID, qCorrStand.ID); n != 1 {
			t.Fatalf("asker expected 1 question.corrected notice on qCorrStand, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.kind = 'agent.answered' AND ev.new_value = ?`, qCorrStand.ID); n != 0 {
			t.Fatalf("expected 0 agent.answered notifications on qCorrStand, got %d", n)
		}
		qCorrIssue := must(e.AskQuestion(ctx, aliceKey, is.ID, QuestionInput{Body: "Issue corr?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qCorrIssue.ID, "BobProg issue A", false, "", false))(t)
		e.refused(skip(e.AnswerOrAskBack(ctx, carol, qCorrIssue.ID, "Carol issue override", false)), "wrong_state")
		if got := must(e.Question(ctx, aliceKey, qCorrIssue.ID))(t); deref(got.Answer) != "BobProg issue A" || got.Receivers[1].Answer != nil {
			t.Fatalf("second receiver overwrote issue answer: %+v", got)
		}
		corrIssue := must(e.AnswerOrAskBack(ctx, bob, qCorrIssue.ID, "Bob issue B", false))(t)
		if deref(corrIssue.Answer) != "Bob issue B" || deref(corrIssue.Receivers[0].Answer) != "Bob issue B" {
			t.Fatalf("owner correction failed on issue question: %+v", corrIssue)
		}

		// Issue question to Bob and Carol: Bob asks back, agent replies, agent's owner can answer (agent itself still cannot).
		isOwnerAns := e.issue("Owner answers after reply", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, isOwnerAns.ID, ClaimInput{}))(t)
		qOwnerAns := must(e.AskQuestion(ctx, aliceKey, isOwnerAns.ID, QuestionInput{Body: "Which branch?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qOwnerAns.ID, "Main or dev?", false, "", true))(t)
		rep1 := must(e.AnswerOrAskBackAsAgent(ctx, aliceKey, "", qOwnerAns.ID, "Main", false, "", false))(t)
		if rep1.State != "open" {
			t.Fatalf("asking agent ended question on reply: %+v", rep1)
		}
		rep2 := must(e.AnswerOrAskBackAsAgent(ctx, aliceKey, "", qOwnerAns.ID, "Still main", false, "", false))(t)
		if rep2.State != "open" {
			t.Fatalf("asking agent ended question on second reply: %+v", rep2)
		}
		ownerFinished := must(e.AnswerOrAskBack(ctx, alice, qOwnerAns.ID, "Owner decides main", false))(t)
		if ownerFinished.State != "answered" || deref(ownerFinished.Answer) != "Owner decides main" {
			t.Fatalf("asker owner could not answer issue question after reply: %+v", ownerFinished)
		}

		// Issue question to Bob and Carol: asking agent's owner (not a receiver) asks back first,
		// neither receiver wakes or gets question.asked_back, and the asking agent can reply (staying open).
		isOwnerAB := e.issue("Owner asks back first", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, isOwnerAB.ID, ClaimInput{}))(t)
		qOwnerAB := must(e.AskQuestion(ctx, aliceKey, isOwnerAB.ID, QuestionInput{Body: "Deploy now?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)
		e.clock = func() time.Time { return time.UnixMilli(qOwnerAB.CreatedAt + 1000) }
		for _, r := range []Actor{bob, carol} {
			e.sql(`UPDATE notifications SET read_at = ? WHERE user_id = ? AND read_at IS NULL`, qOwnerAB.CreatedAt, r.UserID)
			e.sql(`INSERT INTO mailbox_items (user_id, item, session, opened_at) VALUES (?, ?, '', ?) ON CONFLICT (user_id, item) DO UPDATE SET opened_at = excluded.opened_at`,
				r.UserID, questionMailItem(qOwnerAB.ID, 0), qOwnerAB.CreatedAt)
		}
		abOwner := must(e.AnswerOrAskBack(ctx, alice, qOwnerAB.ID, "What did you check?", true))(t)
		if abOwner.State != "open" || abOwner.WaitsForAsker {
			t.Fatalf("owner ask-back changed state or waits_for_asker: %+v", abOwner)
		}
		if c, _, err := receiverTextCountAndLastAt(ctx, e.DB.Q(), qOwnerAB.ID); err != nil || c != 0 {
			t.Fatalf("receiverTextCount after owner ask-back = %d (%v), want 0", c, err)
		}
		for _, r := range []struct {
			who  Actor
			wake WakeActor
			sess string
		}{{bob, bobWake, "b-oab"}, {carol, carolWake, "c-oab"}} {
			if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'question.asked_back' AND ev.new_value = ?`, r.who.UserID, qOwnerAB.ID); n != 0 {
				t.Fatalf("receiver %s got %d question.asked_back notices from owner ask-back", r.who.UserID, n)
			}
			poll := must(e.PollWake(ctx, r.wake, WakePollInput{SessionID: r.sess, Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
			if slices.ContainsFunc(poll.Items, func(it WakeItem) bool { return it.ID == qOwnerAB.ID }) {
				t.Fatalf("receiver %s was woken by owner ask-back: %+v", r.who.UserID, poll.Items)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'question.asked_back' AND ev.new_value = ?`, aliceKey.UserID, qOwnerAB.ID); n != 1 {
			t.Fatalf("asking agent expected 1 question.asked_back notice from owner ask-back, got %d", n)
		}
		ownerABRep := must(e.AnswerOrAskBackAsAgent(ctx, aliceKey, "", qOwnerAB.ID, "Checked smoke tests", false, "", false))(t)
		if ownerABRep.State != "open" || ownerABRep.WaitsForAsker {
			t.Fatalf("asking agent reply to owner ask-back ended question: %+v", ownerABRep)
		}
		if c, _, err := receiverTextCountAndLastAt(ctx, e.DB.Q(), qOwnerAB.ID); err != nil || c != 1 {
			t.Fatalf("receiverTextCount after agent reply to owner ask-back = %d (%v), want 1", c, err)
		}
		must(e.AnswerOrAskBack(ctx, bob, qOwnerAB.ID, "Go ahead", false))(t)

		// A note from the asker's owner (not a receiver) targets receivers and must not let the asking agent reply.
		qOwnerNote := must(e.AskQuestion(ctx, aliceKey, is.ID, QuestionInput{Body: "Need signoff?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)
		must(e.NoteOnQuestion(ctx, alice, qOwnerNote.ID, "FYI blocking release"))(t)
		if c, _, err := receiverTextCountAndLastAt(ctx, e.DB.Q(), qOwnerNote.ID); err != nil || c != 1 {
			t.Fatalf("receiverTextCount after owner note = %d (%v), want 1", c, err)
		}
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, aliceKey, "", qOwnerNote.ID, "Not allowed", false, "", false)), "forbidden")
		// Sibling agent asking back (when owner is a receiver) also marks for_asker so AliceProg can reply without waking Bob.
		qSibAB := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Staging or prod?", ToUserIDs: []string{alice.UserID, bob.UserID}}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, aliceOther, "", qSibAB.ID, "Which region?", false, "", true))(t)
		if c, _, err := receiverTextCountAndLastAt(ctx, e.DB.Q(), qSibAB.ID); err != nil || c != 0 {
			t.Fatalf("receiverTextCount after sibling agent ask-back = %d (%v), want 0", c, err)
		}
		sibRep := must(e.AnswerOrAskBackAsAgent(ctx, aliceKey, "", qSibAB.ID, "EU", false, "", false))(t)
		if sibRep.State != "open" || sibRep.WaitsForAsker {
			t.Fatalf("asking agent reply to sibling agent ask-back ended question: %+v", sibRep)
		}
		if c, _, err := receiverTextCountAndLastAt(ctx, e.DB.Q(), qSibAB.ID); err != nil || c != 1 {
			t.Fatalf("receiverTextCount after agent reply to sibling ask-back = %d (%v), want 1", c, err)
		}
		must(e.AnswerOrAskBack(ctx, bob, qOwnerNote.ID, "Signed off", false))(t)
		must(e.AnswerOrAskBack(ctx, bob, qSibAB.ID, "Prod", false))(t)

		// Owner asking back first does not trap the owner from answering directly before the agent replies.
		qOwnerDirect := must(e.AskQuestion(ctx, aliceKey, is.ID, QuestionInput{Body: "Which port?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)
		must(e.AnswerOrAskBack(ctx, alice, qOwnerDirect.ID, "Check defaults", true))(t)
		directAns := must(e.AnswerOrAskBack(ctx, alice, qOwnerDirect.ID, "Use 8080", false))(t)
		if directAns.State != "answered" || deref(directAns.Answer) != "Use 8080" {
			t.Fatalf("owner could not answer directly after own ask-back: %+v", directAns)
		}

		// Carol asking back after Bob's holding session asked back does not trigger Bob's 10-minute reminder.
		isRemind := e.issue("Holder reminder multi", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, bobKey, isRemind.ID, ClaimInput{}))(t)
		must(0, e.NoteWakeWrote(ctx, bobWake, WakeWroteInput{SessionID: "b-hold", Repo: repo, TaskID: isRemind.Key, Claim: true}))(t)
		qRemind := must(e.AskQuestion(ctx, aliceKey, isRemind.ID, QuestionInput{Body: "Holder check?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)
		e.sql(`UPDATE notifications SET read_at = ? WHERE user_id IN (?, ?) AND read_at IS NULL`, qRemind.CreatedAt, bob.UserID, bobKey.UserID)
		e.waiting.dropOwners(bob.UserID)
		remindClock := time.UnixMilli(qRemind.CreatedAt + 1000)
		e.clock = func() time.Time { return remindClock }
		must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qRemind.ID, "Bob asks back", false, "", true))(t)
		must(0, e.NoteWakeWrote(ctx, bobWake, WakeWroteInput{SessionID: "b-hold", Repo: repo, QuestionID: qRemind.ID}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, carolKey, "", qRemind.ID, "Carol asks back later", false, "", true))(t)
		remindClock = remindClock.Add(11 * time.Minute)
		e.RecordCall(ctx, bobKey, Call{Action: "get_task", Client: "test 1.0"})
		remPoll := must(e.PollWake(ctx, bobWake, WakePollInput{SessionID: "b-hold", Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
		if remPoll.Count != 0 {
			t.Fatalf("Carol's ask-back triggered Bob's holding session reminder (or unexpected item): %+v", remPoll.Items)
		}
		repRemind := must(e.AnswerOrAskBackAsAgent(ctx, aliceKey, "", qRemind.ID, "Alice replies", false, "", false))(t)
		e.sql(`UPDATE question_texts SET created_at = ? WHERE id = ?`, qRemind.CreatedAt+2000, repRemind.Texts[len(repRemind.Texts)-1].ID)
		e.waiting.dropOwners(bob.UserID)
		remPoll2 := must(e.PollWake(ctx, bobWake, WakePollInput{SessionID: "b-hold", Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
		if !slices.ContainsFunc(remPoll2.Items, func(it WakeItem) bool { return it.ID == qRemind.ID }) {
			t.Fatalf("asking side reply did not wake Bob's holding session: remPoll=%+v remPoll2=%+v", remPoll.Items, remPoll2.Items)
		}
		must(e.AnswerOrAskBack(ctx, bob, qRemind.ID, "Done", false))(t)

		// Withdraw ends it for all, wakes connected sessions without an inbox notification, and keeps written texts.
		qW := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Cancel me?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qW.ID, "Hold on?", false, "", true))(t)
		aliceCh, stopAlice := e.watchMailbox(alice.UserID)
		bobCh, stopBob := e.watchMailbox(bob.UserID)
		carolCh, stopCarol := e.watchMailbox(carol.UserID)
		w := must(e.WithdrawQuestion(ctx, aliceKey, qW.ID))(t)
		stopAlice()
		stopBob()
		stopCarol()
		if w.State != "withdrawn" || len(w.Texts) != 1 {
			t.Fatalf("withdraw = %+v, want withdrawn keeping 1 text", w)
		}
		for name, ch := range map[string]<-chan struct{}{"alice": aliceCh, "bob": bobCh, "carol": carolCh} {
			select {
			case <-ch:
			default:
				t.Fatalf("withdraw of multi-receiver question did not wake %s", name)
			}
		}
		for _, pair := range []struct{ user, key Actor }{{bob, bobKey}, {carol, carolKey}} {
			if ny := must(e.NeedsYou(ctx, pair.user, e.ws.ID))(t); len(ny.Questions) != 0 {
				t.Fatalf("receiver %s still has withdrawn question in NeedsYou: %+v", pair.user.UserID, ny.Questions)
			}
			if wq, _, err := e.OwnerWaitingQuestions(ctx, pair.key, e.ws.ID, ""); err != nil || len(wq) != 0 {
				t.Fatalf("receiver %s still has withdrawn question in OwnerWaitingQuestions: %+v (%v)", pair.user.UserID, wq, err)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'agent.withdrew' AND new_value = ?`, qW.ID); n != 1 {
			t.Fatalf("expected 1 agent.withdrew event, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.kind = 'agent.withdrew' AND ev.new_value = ?`, qW.ID); n != 0 {
			t.Fatalf("expected 0 notifications for withdrawn multi-receiver question, got %d", n)
		}

		// Deleted receiver: answer and row survive with NULL user_id/answered_by, and the remaining receiver can still read/answer.
		qDel := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Survive deletion?", ToUserIDs: []string{dave.UserID, bob.UserID}}))(t)
		must(e.MarkQuestionSeen(ctx, dave, qDel.ID))(t)
		e.ok(e.AdminDeleteUser(ctx, e.admin(), dave.UserID))
		afterDel := must(e.Question(ctx, bob, qDel.ID))(t)
		if len(afterDel.Receivers) != 2 || afterDel.Receivers[0].UserID != nil || afterDel.Receivers[0].SeenAt == nil || deref(afterDel.Receivers[1].UserID) != bob.UserID {
			t.Fatalf("deleted receiver row lost: %+v", afterDel.Receivers)
		}
		answeredDel := must(e.AnswerOrAskBack(ctx, bob, qDel.ID, "Still here", false))(t)
		if answeredDel.State != "answered" || deref(answeredDel.Receivers[1].Answer) != "Still here" {
			t.Fatalf("remaining receiver could not answer after deletion: %+v", answeredDel)
		}

		// Legacy single-receiver row (no question_receivers row) still works as before.
		legacy := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Legacy?", ToUserID: bob.UserID}))(t)
		if len(legacy.Receivers) != 0 || legacy.WaitFor != waitForOne {
			t.Fatalf("legacy single-receiver shape changed: %+v", legacy)
		}
		if ny := must(e.NeedsYou(ctx, bob, e.ws.ID))(t); !slices.ContainsFunc(ny.Questions, func(nq NeedQuestion) bool { return nq.ID == legacy.ID }) {
			t.Fatalf("bob missing legacy question in NeedsYou: %+v", ny.Questions)
		}
		if ny := must(e.NeedsYou(ctx, carol, e.ws.ID))(t); len(ny.Questions) != 0 {
			t.Fatalf("carol saw legacy question in NeedsYou: %+v", ny.Questions)
		}
		// Ensure question_receivers survives when the answering user itself is deleted.
		qDelAns := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Delete answerer?", ToUserIDs: []string{carol.UserID, bob.UserID}}))(t)
		must(e.AnswerOrAskBack(ctx, carol, qDelAns.ID, "Final word", false))(t)
		e.ok(e.AdminDeleteUser(ctx, e.admin(), carol.UserID))
		afterDelAns := must(e.Question(ctx, bob, qDelAns.ID))(t)
		if len(afterDelAns.Receivers) != 2 || afterDelAns.Receivers[0].UserID != nil || afterDelAns.Receivers[0].AnsweredBy != nil || deref(afterDelAns.Receivers[0].Answer) != "Final word" {
			t.Fatalf("answer did not survive deleting answering receiver: %+v", afterDelAns.Receivers)
		}
	})
}

func TestQuestionWaitForAll(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		carol := e.join("Carol", "member")
		dave := e.join("Dave", "member")
		eve := e.join("Eve", "member")
		_, aliceKey, _, aliceWake := newWakeConnection(t, e, alice, "AliceProg")
		_, bobKey, _, bobWake := newWakeConnection(t, e, bob, "BobProg")
		_, carolKey, _, carolWake := newWakeConnection(t, e, carol, "CarolProg")
		_, _, _, daveWake := newWakeConnection(t, e, dave, "DaveProg")
		eveProg := e.agent(eve, "EveProg")
		bobOther := e.agent(bob, "BobOther")
		const repo = "example.test/team/allapp"
		must(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: repo}))(t)

		// Validation: invalid wait_for refused; plan with wait_for="all" refused; single/deduped receiver becomes wait_for="one".
		isVal := e.issue("WaitFor validation", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, isVal.ID, ClaimInput{}))(t)
		e.refused(skip(e.AskQuestion(ctx, aliceKey, isVal.ID, QuestionInput{Body: "Bad?", ToUserIDs: []string{bob.UserID, carol.UserID}, WaitFor: "some"})), "invalid")
		e.refused(skip(e.AskQuestion(ctx, aliceKey, isVal.ID, QuestionInput{Plan: "Plan", ToUserID: bob.UserID, WaitFor: waitForAll})), "invalid")
		e.refused(skip(e.AskQuestion(ctx, aliceKey, isVal.ID, QuestionInput{Plan: "Plan", WaitFor: waitForAll})), "invalid")

		oneAll := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{Body: "Only Bob?", ToUserIDs: []string{bob.UserID, bobKey.UserID}, WaitFor: waitForAll}))(t)
		if oneAll.WaitFor != waitForOne || len(oneAll.Receivers) != 0 {
			t.Fatalf("deduped wait_for=all should normalize to one: %+v", oneAll)
		}
		must(e.WithdrawQuestion(ctx, aliceKey, oneAll.ID))(t)

		// 1. Holding issue question to 3 receivers (Bob, Carol, Dave) with wait_for="all".
		is := e.issue("Three way vote", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, is.ID, ClaimInput{}))(t)
		q := must(e.AskQuestion(ctx, aliceKey, is.ID, QuestionInput{
			Body:      "Approve cutover?",
			ToUserIDs: []string{bob.UserID, carol.UserID, dave.UserID},
			WaitFor:   waitForAll,
		}))(t)
		if q.WaitFor != waitForAll || len(q.Receivers) != 3 || !q.Holds {
			t.Fatalf("unexpected wait_for=all question: %+v", q)
		}
		// Mark Carol's initial :0 opened so we verify Bob's/Dave's answers never wake Carol again.
		e.clock = func() time.Time { return time.UnixMilli(q.CreatedAt + 1000) }
		for _, r := range []struct {
			owner Actor
			wake  WakeActor
			sid   string
		}{{bob, bobWake, "b1"}, {carol, carolWake, "c1"}, {dave, daveWake, "d1"}} {
			poll := must(e.PollWake(ctx, r.wake, WakePollInput{SessionID: r.sid, Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
			if !slices.ContainsFunc(poll.Items, func(it WakeItem) bool { return it.ID == q.ID }) {
				t.Fatalf("receiver %s not woken initially: %+v", r.owner.UserID, poll.Items)
			}
		}

		// Non-receiver (Eve, EveProg, and Alice's owner who wasn't asked) gets 403 naming all missing receivers and pointing to a comment.
		_, errEve := e.AnswerOrAskBack(ctx, eve, q.ID, "Count me in", false)
		e.refused(errEve, "forbidden")
		for _, want := range []string{"Bob", "Carol", "Dave", "comment"} {
			if !strings.Contains(errEve.Error(), want) {
				t.Fatalf("non-receiver error missing %q: %q", want, errEve.Error())
			}
		}
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, eveProg, "", q.ID, "Agent vote", false, "", false)), "forbidden")
		e.refused(skip(e.AnswerOrAskBack(ctx, alice, q.ID, "Asker owner vote", false)), "forbidden")

		// First answer (Bob): still open, questions.answer/answered_by nil, issue still waiting,
		// Bob leaves NeedsYou/OwnerWaitingQuestions/wake/Conversations(you)->others, Carol/Dave stay, asker woken once.
		a1 := must(e.AnswerOrAskBack(ctx, bob, q.ID, "Bob yes", false))(t)
		if a1.State != "open" || a1.Answer != nil || a1.AnsweredBy != nil || a1.ClosedAt != nil || a1.CommentID != nil {
			t.Fatalf("first answer should keep question open with empty summary fields: %+v", a1)
		}
		if deref(a1.Receivers[0].Answer) != "Bob yes" || deref(a1.Receivers[0].AnsweredBy) != bob.UserID || a1.Receivers[0].CommentID == nil {
			t.Fatalf("bob receiver row wrong: %+v", a1.Receivers[0])
		}
		if got := e.state(is.ID); got != agentWaiting {
			t.Fatalf("issue left waiting after 1 of 3: %s", got)
		}
		if ny := must(e.NeedsYou(ctx, bob, e.ws.ID))(t); len(ny.Items) != 0 || len(ny.Questions) != 0 {
			t.Fatalf("bob still sees answered question in NeedsYou: %+v", ny)
		}
		if wq, _, err := e.OwnerWaitingQuestions(ctx, bobKey, e.ws.ID, ""); err != nil || len(wq) != 0 {
			t.Fatalf("bob still has question in OwnerWaitingQuestions: %+v (%v)", wq, err)
		}
		if convYou := must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabYou}))(t); len(convYou.Items) != 0 {
			t.Fatalf("bob still has question in Conversations you: %+v", convYou.Items)
		}
		if convOthers := must(e.Conversations(ctx, bob, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t); !slices.ContainsFunc(convOthers.Items, func(it Conversation) bool { return it.ID == q.ID }) {
			t.Fatalf("bob should see open question in Conversations others: %+v", convOthers.Items)
		}
		for _, who := range []Actor{carol, dave} {
			if ny := must(e.NeedsYou(ctx, who, e.ws.ID))(t); !slices.ContainsFunc(ny.Items, func(n Need) bool { return n.Question != nil && n.Question.ID == q.ID }) {
				t.Fatalf("%s lost question from NeedsYou after Bob answered: %+v", who.UserID, ny.Items)
			}
		}
		if ts := must(e.TeamStatus(ctx, alice, e.p.ID))(t); !slices.ContainsFunc(ts.WaitingForPerson, func(wi TeamWaitingItem) bool {
			return wi.Key == is.Key && wi.For == "Carol, Dave"
		}) {
			t.Fatalf("team_status waiting should list Carol, Dave, got %+v", ts.WaitingForPerson)
		}
		// Bob's second answer (human or agent, or ask_back) is refused pointing to note; note still works.
		_, errDup := e.AnswerOrAskBack(ctx, bob, q.ID, "Bob changed", false)
		e.refused(errDup, "wrong_state")
		if !strings.Contains(errDup.Error(), "note") {
			t.Fatalf("duplicate answer refusal should point to note: %q", errDup.Error())
		}
		_, errDupAgent := e.AnswerOrAskBackAsAgent(ctx, bobKey, "", q.ID, "BobProg dup", false, "", false)
		e.refused(errDupAgent, "wrong_state")
		if !strings.Contains(errDupAgent.Error(), "note") {
			t.Fatalf("duplicate agent answer refusal should point to note: %q", errDupAgent.Error())
		}
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, bobOther, "", q.ID, "BobOther dup", false, "", false)), "wrong_state")
		e.refused(skip(e.AnswerOrAskBack(ctx, bob, q.ID, "Late ask-back", true)), "wrong_state")
		must(e.NoteOnQuestion(ctx, bob, q.ID, "Extra context from Bob"))(t)
		// Carol is NOT woken again by Bob's answer (or Bob's note, wait: note wakes target! Clear Carol's note notif check before checking question wake).
		carolPoll := must(e.PollWake(ctx, carolWake, WakePollInput{SessionID: "c1", Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
		if slices.ContainsFunc(carolPoll.Items, func(it WakeItem) bool { return it.ID == q.ID }) {
			t.Fatalf("carol woken again for question %s after bob answered: %+v", q.ID, carolPoll.Items)
		}
		// Asker woken once for Bob's answer.
		e.clock = func() time.Time { return time.UnixMilli(q.CreatedAt + 2000) }
		alicePoll1 := must(e.PollWake(ctx, aliceWake, WakePollInput{SessionID: "a1", Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
		if alicePoll1.Count != 1 {
			t.Fatalf("asker expected 1 wake after first answer, got %+v", alicePoll1)
		}
		e.clock = func() time.Time { return time.UnixMilli(q.CreatedAt + 2500) }
		e.RecordCall(ctx, aliceKey, Call{Action: "get_task", Client: "test 1.0"})

		// Second answer (Carol's agent): still open, Carol leaves NeedsYou, asker woken a second time.
		a2 := must(e.AnswerOrAskBackAsAgent(ctx, carolKey, "", q.ID, "CarolProg tentative", false, "", false))(t)
		if a2.State != "open" || a2.Answer != nil || deref(a2.Receivers[1].AnsweredBy) != carolKey.UserID {
			t.Fatalf("second answer wrong: %+v", a2)
		}
		if got := e.state(is.ID); got != agentWaiting {
			t.Fatalf("issue left waiting after 2 of 3: %s", got)
		}
		// Non-receiver error now names only Dave.
		_, errEve2 := e.AnswerOrAskBack(ctx, eve, q.ID, "Still trying", false)
		e.refused(errEve2, "forbidden")
		if !strings.Contains(errEve2.Error(), "Dave") || strings.Contains(errEve2.Error(), "Bob") || strings.Contains(errEve2.Error(), "Carol") {
			t.Fatalf("expected only Dave named as missing, got %q", errEve2.Error())
		}
		e.clock = func() time.Time { return time.UnixMilli(q.CreatedAt + 3000) }
		alicePoll2 := must(e.PollWake(ctx, aliceWake, WakePollInput{SessionID: "a1", Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
		if alicePoll2.Count != 1 {
			t.Fatalf("asker expected 1 wake after second answer, got %+v", alicePoll2)
		}
		e.clock = func() time.Time { return time.UnixMilli(q.CreatedAt + 3500) }
		e.RecordCall(ctx, aliceKey, Call{Action: "get_task", Client: "test 1.0"})

		// Carol corrects her own agent's answer while Dave is still missing; Dave cannot correct it.
		e.refused(skip(e.AnswerOrAskBack(ctx, bob, q.ID, "Bob overrides Carol", false)), "wrong_state")
		corr := must(e.AnswerOrAskBack(ctx, carol, q.ID, "Carol final", false))(t)
		if corr.State != "open" || corr.Answer != nil || deref(corr.Receivers[0].Answer) != "Bob yes" || deref(corr.Receivers[1].Answer) != "Carol final" || deref(corr.Receivers[1].AnsweredBy) != carol.UserID || corr.Receivers[2].Answer != nil {
			t.Fatalf("owner correction while open wrong: %+v", corr)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'question.corrected' AND new_value = ?`, q.ID); n != 1 {
			t.Fatalf("expected 1 question.corrected event, got %d", n)
		}
		e.clock = func() time.Time { return time.UnixMilli(q.CreatedAt + 4000) }
		alicePollCorr := must(e.PollWake(ctx, aliceWake, WakePollInput{SessionID: "a1", Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
		if alicePollCorr.Count != 1 {
			t.Fatalf("asker expected 1 wake after correction while open, got %+v", alicePollCorr)
		}
		e.clock = func() time.Time { return time.UnixMilli(q.CreatedAt + 4500) }
		e.RecordCall(ctx, aliceKey, Call{Action: "get_task", Client: "test 1.0"})

		// Third answer (Dave): ends the question, fills summary fields with Dave's answer, moves issue to working, comments = 4 (3 answers + 1 correction).
		a3 := must(e.AnswerOrAskBack(ctx, dave, q.ID, "Dave approved", false))(t)
		if a3.State != "answered" || deref(a3.Answer) != "Dave approved" || deref(a3.AnsweredBy) != dave.UserID || a3.ClosedAt == nil || a3.CommentID == nil {
			t.Fatalf("third answer should settle question: %+v", a3)
		}
		if got := e.state(is.ID); got != agentWorking {
			t.Fatalf("issue should return to working after final answer, got %s", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM comments WHERE issue_id = ?`, is.ID); n != 4 {
			t.Fatalf("expected 4 answer/correction comments on issue, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'agent.answered' AND issue_id = ?`, is.ID); n != 1 {
			t.Fatalf("expected exactly 1 agent.answered event, got %d", n)
		}
		e.clock = func() time.Time { return time.UnixMilli(q.CreatedAt + 5000) }
		alicePoll3 := must(e.PollWake(ctx, aliceWake, WakePollInput{SessionID: "a1", Repo: repo, WaitSeconds: ptr(int64(0))}))(t)
		if alicePoll3.Count != 1 {
			t.Fatalf("asker expected 1 wake after third answer, got %+v", alicePoll3)
		}

		// 2. Two last answers at once (3 receivers: Bob answers first, Carol and Dave race for last).
		qRace := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{
			Body:      "Race last?",
			ToUserIDs: []string{bob.UserID, carol.UserID, dave.UserID},
			WaitFor:   waitForAll,
		}))(t)
		must(e.AnswerOrAskBack(ctx, bob, qRace.ID, "First", false))(t)
		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, who := range []Actor{carol, dave} {
			wg.Add(1)
			go func(idx int, a Actor) {
				defer wg.Done()
				<-start
				_, errs[idx] = e.AnswerOrAskBack(ctx, a, qRace.ID, fmt.Sprintf("Race %d", idx), false)
			}(i, who)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("racer %d failed unexpectedly: %v", i, err)
			}
		}
		raceFinal := must(e.Question(ctx, aliceKey, qRace.ID))(t)
		if raceFinal.State != "answered" || raceFinal.Answer == nil {
			t.Fatalf("race question should be settled: %+v", raceFinal)
		}
		for i, r := range raceFinal.Receivers {
			if r.Answer == nil {
				t.Fatalf("race receiver %d missing answer: %+v", i, raceFinal.Receivers)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'agent.answered' AND new_value = ? AND field = ''`, qRace.ID); n != 1 {
			t.Fatalf("expected exactly 1 final agent.answered event for concurrent last answers, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'question.answered' AND new_value = ? AND field = 'partial'`, qRace.ID); n != 2 {
			t.Fatalf("expected 2 partial question.answered events, got %d", n)
		}

		// 3. Correction of an agent's non-final answer after settlement updates only that receiver's row.
		qLateCorr := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{
			Body:      "Late corr?",
			ToUserIDs: []string{bob.UserID, carol.UserID},
			WaitFor:   waitForAll,
		}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qLateCorr.ID, "BobProg draft", false, "", false))(t)
		must(e.AnswerOrAskBack(ctx, carol, qLateCorr.ID, "Carol final", false))(t)
		lateCorrected := must(e.AnswerOrAskBack(ctx, bob, qLateCorr.ID, "Bob fixed", false))(t)
		if deref(lateCorrected.Answer) != "Carol final" || deref(lateCorrected.AnsweredBy) != carol.UserID || deref(lateCorrected.Receivers[0].Answer) != "Bob fixed" {
			t.Fatalf("late correction overwrote ending summary: %+v", lateCorrected)
		}

		// 3b. Correction of the ending agent answer on an issue updates both questions.* and
		// the receiver row, whether the ending answer's comment was deleted or is still there.
		isCorrDel := e.issue("Ending answer comment deleted", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, isCorrDel.ID, ClaimInput{}))(t)
		qCorrDel := must(e.AskQuestion(ctx, aliceKey, isCorrDel.ID, QuestionInput{
			Body:      "Final comment deleted?",
			ToUserIDs: []string{bob.UserID, carol.UserID},
			WaitFor:   waitForAll,
		}))(t)
		must(e.AnswerOrAskBack(ctx, bob, qCorrDel.ID, "Bob early", false))(t)
		settledDel := must(e.AnswerOrAskBackAsAgent(ctx, carolKey, "", qCorrDel.ID, "CarolProg wrong", false, "", false))(t)
		if settledDel.CommentID == nil {
			t.Fatalf("expected comment_id on settled issue question: %+v", settledDel)
		}
		e.ok(e.DeleteComment(ctx, e.owner, *settledDel.CommentID))
		corrDel := must(e.AnswerOrAskBack(ctx, carol, qCorrDel.ID, "Carol fixed", false))(t)
		if deref(corrDel.Answer) != "Carol fixed" || deref(corrDel.AnsweredBy) != carol.UserID || corrDel.CommentID == nil || deref(corrDel.Receivers[0].Answer) != "Bob early" || deref(corrDel.Receivers[1].Answer) != "Carol fixed" || deref(corrDel.Receivers[1].AnsweredBy) != carol.UserID || deref(corrDel.Receivers[1].CommentID) != deref(corrDel.CommentID) {
			t.Fatalf("correction after deleting ending comment did not update both question and receiver row: %+v", corrDel)
		}

		isCorrKeep := e.issue("Ending answer comment kept", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, isCorrKeep.ID, ClaimInput{}))(t)
		qCorrKeep := must(e.AskQuestion(ctx, aliceKey, isCorrKeep.ID, QuestionInput{
			Body:      "Final comment kept?",
			ToUserIDs: []string{bob.UserID, carol.UserID},
			WaitFor:   waitForAll,
		}))(t)
		must(e.AnswerOrAskBack(ctx, bob, qCorrKeep.ID, "Bob early", false))(t)
		settledKeep := must(e.AnswerOrAskBackAsAgent(ctx, carolKey, "", qCorrKeep.ID, "CarolProg wrong", false, "", false))(t)
		if settledKeep.CommentID == nil {
			t.Fatalf("expected comment_id on settled issue question: %+v", settledKeep)
		}
		corrKeep := must(e.AnswerOrAskBack(ctx, carol, qCorrKeep.ID, "Carol fixed", false))(t)
		if deref(corrKeep.Answer) != "Carol fixed" || deref(corrKeep.AnsweredBy) != carol.UserID || corrKeep.CommentID == nil || deref(corrKeep.CommentID) == deref(settledKeep.CommentID) || deref(corrKeep.Receivers[0].Answer) != "Bob early" || deref(corrKeep.Receivers[1].Answer) != "Carol fixed" || deref(corrKeep.Receivers[1].AnsweredBy) != carol.UserID || deref(corrKeep.Receivers[1].CommentID) != deref(corrKeep.CommentID) {
			t.Fatalf("correction with ending comment intact did not update both question and receiver row: %+v", corrKeep)
		}

		// 4. Receiver without access any more (viewer, disabled, deleted):
		// (a) loses write access before the other answers -> other answer settles the question.
		lost := e.join("Lost", "member")
		qLost := must(e.AskProjectQuestion(ctx, aliceKey, e.p.ID, QuestionInput{
			Body:      "Lost access?",
			ToUserIDs: []string{bob.UserID, lost.UserID},
			WaitFor:   waitForAll,
		}))(t)
		e.sql(`UPDATE workspace_members SET role = 'viewer' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, lost.UserID)
		afterLost := must(e.AnswerOrAskBack(ctx, bob, qLost.ID, "Bob alone", false))(t)
		if afterLost.State != "answered" || deref(afterLost.Answer) != "Bob alone" || afterLost.Receivers[1].Answer != nil {
			t.Fatalf("answering with only ineligible receiver remaining should settle: %+v", afterLost)
		}
		// (b) last missing receiver leaves afterwards -> issue falls back in NeedsYou and asker withdraws; refusal notes no receiver left.
		isLeave := e.issue("Last leaves", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, isLeave.ID, ClaimInput{}))(t)
		gone := e.join("Gone", "member")
		qGone := must(e.AskQuestion(ctx, aliceKey, isLeave.ID, QuestionInput{
			Body:      "Gone later?",
			ToUserIDs: []string{bob.UserID, gone.UserID},
			WaitFor:   waitForAll,
		}))(t)
		must(e.AnswerOrAskBack(ctx, bob, qGone.ID, "Bob here", false))(t)
		e.ok(e.AdminDeleteUser(ctx, e.admin(), gone.UserID))
		if ny := must(e.NeedsYou(ctx, alice, e.ws.ID))(t); !slices.ContainsFunc(ny.Items, func(n Need) bool { return n.Question != nil && n.Question.ID == qGone.ID }) {
			t.Fatalf("asker should see holding issue in NeedsYou once last missing receiver is deleted: %+v", ny.Items)
		}
		_, errNoRecv := e.AnswerOrAskBack(ctx, eve, qGone.ID, "Nobody left", false)
		e.refused(errNoRecv, "forbidden")
		if !strings.Contains(errNoRecv.Error(), "No receiver is left") {
			t.Fatalf("expected no-receiver refusal, got %q", errNoRecv.Error())
		}
		wGone := must(e.WithdrawQuestion(ctx, aliceKey, qGone.ID))(t)
		if wGone.State != "withdrawn" || deref(wGone.Receivers[0].Answer) != "Bob here" || wGone.Receivers[1].UserID != nil {
			t.Fatalf("withdraw after last receiver deleted lost partial answer: %+v", wGone)
		}

		// 5. Withdrawn and closed (issue finished / taken) keep received answers.
		isClose := e.issue("Close keeps answers", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, isClose.ID, ClaimInput{}))(t)
		qClose := must(e.AskQuestion(ctx, aliceKey, isClose.ID, QuestionInput{
			Body:      "Keep me?",
			ToUserIDs: []string{bob.UserID, carol.UserID},
			WaitFor:   waitForAll,
		}))(t)
		must(e.AnswerOrAskBack(ctx, bob, qClose.ID, "Bob kept", false))(t)
		must(e.UpdateIssue(ctx, e.owner, isClose.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		closedQ := must(e.Question(ctx, aliceKey, qClose.ID))(t)
		if closedQ.State != "closed" || deref(closedQ.Receivers[0].Answer) != "Bob kept" || closedQ.Receivers[1].Answer != nil {
			t.Fatalf("closing finished issue lost partial answer: %+v", closedQ)
		}

		isTake := e.issue("Take keeps answers", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceKey, isTake.ID, ClaimInput{}))(t)
		qTake := must(e.AskQuestion(ctx, aliceKey, isTake.ID, QuestionInput{
			Body:      "Keep on take?",
			ToUserIDs: []string{bob.UserID, carol.UserID},
			WaitFor:   waitForAll,
		}))(t)
		must(e.AnswerOrAskBack(ctx, bob, qTake.ID, "Bob taken", false))(t)
		must(e.TakeBackAgent(ctx, e.owner, isTake.ID))(t)
		takenQ := must(e.Question(ctx, aliceKey, qTake.ID))(t)
		if takenQ.State != "closed" || deref(takenQ.Receivers[0].Answer) != "Bob taken" {
			t.Fatalf("taking back issue lost partial answer: %+v", takenQ)
		}

		// 6. Runner agent as asker gets exactly one job (reason="answered") for each answer.
		// Verify both a human partial answer and an agent partial answer create 1 job each, never 2.
		f := e.runnerSetup("AllBox", worksForMembers)
		isRun := e.issue("Runner wait all", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, f.bot, isRun.ID, ClaimInput{}))(t)
		qRun := must(e.AskQuestion(ctx, f.bot, isRun.ID, QuestionInput{
			Body:      "Runner vote?",
			ToUserIDs: []string{bob.UserID, carol.UserID, dave.UserID},
			WaitFor:   waitForAll,
		}))(t)
		if e.state(isRun.ID) != agentWaiting {
			t.Fatalf("runner issue should be waiting, got %s", e.state(isRun.ID))
		}
		runPollAndEnd := func(wantJobCount int, wantState string) {
			t.Helper()
			if got := e.state(isRun.ID); got != wantState {
				t.Fatalf("job %d before poll: state=%s, want %s", wantJobCount, got, wantState)
			}
			jobs := must(e.IssueJobs(ctx, e.owner, isRun.ID))(t)
			if len(jobs) != wantJobCount {
				t.Fatalf("expected %d runner jobs on %s, got %d: %+v", wantJobCount, isRun.Key, len(jobs), jobs)
			}
			newest := jobs[0]
			if newest.Reason != "answered" || newest.State != jobQueued {
				t.Fatalf("newest runner job = %+v, want state=queued reason=answered", newest)
			}
			polled := f.poll("inst-all", nil, 2)
			var target *RunnerJob
			for i := range polled.Jobs {
				if polled.Jobs[i].ID == newest.ID {
					target = &polled.Jobs[i]
				}
			}
			if target == nil {
				t.Fatalf("expected runner job %s handed out, got %+v", newest.ID, polled.Jobs)
			}
			// Confirm handoff so the job transitions to running.
			f.poll("inst-all", []RunnerRunningRef{{Job: target.ID, Attempt: target.Attempt}}, 0)
			if got := must(e.Job(ctx, e.owner, target.ID))(t); got.State != jobRunning {
				t.Fatalf("job %d after confirm handoff: state=%s, want running", wantJobCount, got.State)
			}
			if got := e.state(isRun.ID); got != wantState {
				t.Fatalf("job %d while running: state=%s, want %s", wantJobCount, got, wantState)
			}
			if wantState == agentWaiting {
				if got := deref(e.load(isRun.ID).OpenQuestion); got != "question" {
					t.Fatalf("job %d while running: open_question=%q, want question", wantJobCount, got)
				}
			}
			for _, ji := range polled.Inputs {
				if ji.Job == target.ID && len(ji.Items) > 0 {
					ids := make([]string, len(ji.Items))
					for i, it := range ji.Items {
						ids[i] = it.ID
					}
					e.ok(e.RunnerInputs(ctx, f.ra, target.ID, RunnerInputsAck{Attempt: &target.Attempt, Delivered: ids}))
				}
			}
			e.ok(e.RunnerEnd(ctx, f.ra, target.ID, RunnerEndInput{Attempt: target.Attempt, Outcome: "done"}))
			if got := e.state(isRun.ID); got != wantState {
				t.Fatalf("job %d after done: state=%s, want %s", wantJobCount, got, wantState)
			}
		}
		// Human partial answer -> exactly 1 job with reason="answered", question still open, issue stays waiting.
		must(e.AnswerOrAskBack(ctx, bob, qRun.ID, "Human Bob", false))(t)
		if cur := must(e.Question(ctx, f.bot, qRun.ID))(t); cur.State != "open" {
			t.Fatalf("runner question closed after 1/3: %+v", cur)
		}
		runPollAndEnd(1, agentWaiting)
		// MarkQuietAgents (even with take-back enabled) must leave the waiting issue and open question alone.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{QuietMinutes: ptr(int64(30)), TakeBack: ptr(true)}))(t)
		e.sql(`UPDATE issues SET agent_seen_at = 1 WHERE id = ?`, isRun.ID)
		e.ok(e.MarkQuietAgents(ctx, time.Now().Add(2*time.Hour)))
		if got := e.state(isRun.ID); got != agentWaiting {
			t.Fatalf("MarkQuietAgents changed waiting issue to %s", got)
		}
		if cur := must(e.Question(ctx, f.bot, qRun.ID))(t); cur.State != "open" {
			t.Fatalf("MarkQuietAgents closed open wait_for=all question: %+v", cur)
		}
		// Agent partial answer -> exactly 1 more job with reason="answered", question still open, issue stays waiting.
		must(e.AnswerOrAskBackAsAgent(ctx, carolKey, "", qRun.ID, "Agent Carol", false, "", false))(t)
		if cur := must(e.Question(ctx, f.bot, qRun.ID))(t); cur.State != "open" {
			t.Fatalf("runner question closed after 2/3: %+v", cur)
		}
		runPollAndEnd(2, agentWaiting)
		// Even a human correction of Carol's agent while open queues exactly 1 job (reason="answered") and keeps waiting.
		must(e.AnswerOrAskBack(ctx, carol, qRun.ID, "Human Carol", false))(t)
		if cur := must(e.Question(ctx, f.bot, qRun.ID))(t); cur.State != "open" {
			t.Fatalf("runner question closed after correction while open: %+v", cur)
		}
		runPollAndEnd(3, agentWaiting)
		// Final human answer -> exactly 1 more job with reason="answered", question now answered, issue working.
		must(e.AnswerOrAskBack(ctx, dave, qRun.ID, "Human Dave", false))(t)
		if cur := must(e.Question(ctx, f.bot, qRun.ID))(t); cur.State != "answered" || deref(cur.Answer) != "Human Dave" {
			t.Fatalf("runner question not settled after 3/3: %+v", cur)
		}
		runPollAndEnd(4, agentWorking)

		// 7. Runner asker with works_for "owner" or "managers": partial answers (and comments while open)
		// must not trigger askApproval or close the open holding question.
		for _, tc := range []struct {
			name     string
			botName  string
			worksFor string
		}{
			{"owner", "OwnerBot", worksForOwner},
			{"managers", "MgrBot", worksForManagers},
		} {
			bot := e.runnerAgent(e.owner, tc.botName)
			must(e.SetAgentSetup(ctx, e.owner, bot.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: tc.worksFor, MaxMinutes: 60, Enabled: true,
			}))(t)
			isGuard := e.issue("Guard "+tc.name, IssueInput{StatusID: ptr(e.p.status("Todo")), AssigneeID: &bot.UserID})
			jInit := f.jobID(isGuard.ID)
			polledInit := f.poll("inst-guard-"+tc.name, nil, 2)
			var targetInit *RunnerJob
			for i := range polledInit.Jobs {
				if polledInit.Jobs[i].ID == jInit {
					targetInit = &polledInit.Jobs[i]
				}
			}
			if targetInit == nil {
				t.Fatalf("works_for=%s: expected initial job %s handed out, got %+v", tc.worksFor, jInit, polledInit.Jobs)
			}
			f.poll("inst-guard-"+tc.name, []RunnerRunningRef{{Job: targetInit.ID, Attempt: targetInit.Attempt}}, 0)
			for _, ji := range polledInit.Inputs {
				if ji.Job == targetInit.ID && len(ji.Items) > 0 {
					ids := make([]string, len(ji.Items))
					for i, it := range ji.Items {
						ids[i] = it.ID
					}
					e.ok(e.RunnerInputs(ctx, f.ra, targetInit.ID, RunnerInputsAck{Attempt: &targetInit.Attempt, Delivered: ids}))
				}
			}
			qGuard := must(e.AskQuestion(ctx, bot, isGuard.ID, QuestionInput{
				Body:      "Guard vote " + tc.name + "?",
				ToUserIDs: []string{bob.UserID, carol.UserID},
				WaitFor:   waitForAll,
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, targetInit.ID, RunnerEndInput{Attempt: targetInit.Attempt, Outcome: "done"}))
			if got := e.state(isGuard.ID); got != agentWaiting {
				t.Fatalf("works_for=%s: after ending asker job state=%s, want waiting", tc.worksFor, got)
			}
			must(e.AnswerOrAskBack(ctx, bob, qGuard.ID, "Bob "+tc.name, false))(t)
			if cur := must(e.Question(ctx, bot, qGuard.ID))(t); cur.State != "open" {
				t.Fatalf("works_for=%s: partial answer closed question: %+v", tc.worksFor, cur)
			}
			if got := e.state(isGuard.ID); got != agentWaiting {
				t.Fatalf("works_for=%s: partial answer moved issue to %s, want waiting", tc.worksFor, got)
			}
			if jobs := must(e.IssueJobs(ctx, e.owner, isGuard.ID))(t); len(jobs) != 1 {
				t.Fatalf("works_for=%s: partial answer queued unauthorized job: %+v", tc.worksFor, jobs)
			}
			must(e.AddComment(ctx, eve, isGuard.ID, "", "Bystander comment", ""))(t)
			if cur := must(e.Question(ctx, bot, qGuard.ID))(t); cur.State != "open" {
				t.Fatalf("works_for=%s: bystander comment closed question: %+v", tc.worksFor, cur)
			}
			if got := e.state(isGuard.ID); got != agentWaiting {
				t.Fatalf("works_for=%s: bystander comment moved issue to %s, want waiting", tc.worksFor, got)
			}
			if jobs := must(e.IssueJobs(ctx, e.owner, isGuard.ID))(t); len(jobs) != 1 {
				t.Fatalf("works_for=%s: bystander comment queued unauthorized job: %+v", tc.worksFor, jobs)
			}
			settled := must(e.AnswerOrAskBack(ctx, carol, qGuard.ID, "Carol "+tc.name, false))(t)
			if settled.State != "answered" || deref(settled.Receivers[0].Answer) != "Bob "+tc.name || deref(settled.Receivers[1].Answer) != "Carol "+tc.name {
				t.Fatalf("works_for=%s: second receiver could not settle question: %+v", tc.worksFor, settled)
			}
		}
	})
}

func TestQuestionWaitForAllFromChat(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("TalkAllBox", worksForMembers)
		worker := f.bot
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(true)}))(t)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 4, Enabled: true,
		}))(t)
		talkKey, talkJob := activeJobActor(t, e, f, worker, e.p.ID)
		bob := e.join("Bob", "member")
		carol := e.join("Carol", "member")
		dave := e.join("Dave", "member")
		carolProg := e.agent(carol, "CarolProg")

		findQuestionMsgs := func(questionID string) []string {
			t.Helper()
			tag := "[question " + questionID + "]"
			msgs := must(e.TalkMessages(ctx, e.owner, e.p.ID, worker.UserID, "", 50))(t)
			var out []string
			for _, m := range msgs {
				if strings.Contains(m.Body, tag) {
					out = append(out, m.Body)
				}
			}
			return out
		}

		// 1. Standalone wait_for="all" question asked from a chat job (3 receivers):
		// person answer, agent answer, owner correction while open, and final person answer.
		now := time.Now().UTC().Add(time.Second)
		e.clock = func() time.Time { return now }
		step := func() { now = now.Add(time.Second) }

		qTalk := must(e.AskProjectQuestion(ctx, talkKey, e.p.ID, QuestionInput{
			Body:      "Approve from chat?",
			ToUserIDs: []string{bob.UserID, carol.UserID, dave.UserID},
			WaitFor:   waitForAll,
		}))(t)
		if deref(qTalk.AskedTalk) != deref(talkJob.TalkID) {
			t.Fatalf("expected asked_talk=%s, got %s", deref(talkJob.TalkID), deref(qTalk.AskedTalk))
		}
		step()
		must(e.AnswerOrAskBack(ctx, bob, qTalk.ID, "Bob talk yes", false))(t)
		step()
		must(e.AnswerOrAskBackAsAgent(ctx, carolProg, "", qTalk.ID, "CarolProg talk draft", false, "", false))(t)
		step()
		must(e.AnswerOrAskBack(ctx, carol, qTalk.ID, "Carol talk final", false))(t)
		step()
		finalTalk := must(e.AnswerOrAskBack(ctx, dave, qTalk.ID, "Dave talk yes", false))(t)
		if finalTalk.State != "answered" {
			t.Fatalf("expected standalone chat question answered, got %+v", finalTalk)
		}
		// TalkMessages returns newest-first.
		wantTalk := []string{
			fmt.Sprintf("Question answered [question %s]:\nDave talk yes", qTalk.ID),
			fmt.Sprintf("Question answer corrected (still open, waiting for Dave) [question %s]:\nCarol talk final", qTalk.ID),
			fmt.Sprintf("Question answered (still open, waiting for Dave) [question %s]:\nCarolProg talk draft", qTalk.ID),
			fmt.Sprintf("Question answered (still open, waiting for Carol, Dave) [question %s]:\nBob talk yes", qTalk.ID),
		}
		gotTalk := findQuestionMsgs(qTalk.ID)
		if !slices.Equal(gotTalk, wantTalk) {
			t.Fatalf("standalone chat messages mismatch:\ngot:  %q\nwant: %q", gotTalk, wantTalk)
		}

		// 2. Issue-linked wait_for="all" question asked from a chat job (2 receivers):
		// agent partial answer keeps the issue key and lists missing receivers; final answer reads normally.
		isTalk := e.issue("Chat issue vote", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		qIssue := must(e.AskQuestion(ctx, talkKey, isTalk.ID, QuestionInput{
			Body:      "Issue approve from chat?",
			ToUserIDs: []string{bob.UserID, carol.UserID},
			WaitFor:   waitForAll,
		}))(t)
		step()
		must(e.AnswerOrAskBackAsAgent(ctx, carolProg, "", qIssue.ID, "CarolProg issue yes", false, "", false))(t)
		step()
		finalIssue := must(e.AnswerOrAskBack(ctx, bob, qIssue.ID, "Bob issue yes", false))(t)
		if finalIssue.State != "answered" {
			t.Fatalf("expected issue chat question answered, got %+v", finalIssue)
		}
		wantIssue := []string{
			fmt.Sprintf("Question answered (%s) [question %s]:\nBob issue yes", isTalk.Key, qIssue.ID),
			fmt.Sprintf("Question answered (still open, waiting for Bob) (%s) [question %s]:\nCarolProg issue yes", isTalk.Key, qIssue.ID),
		}
		gotIssue := findQuestionMsgs(qIssue.ID)
		if !slices.Equal(gotIssue, wantIssue) {
			t.Fatalf("issue chat messages mismatch:\ngot:  %q\nwant: %q", gotIssue, wantIssue)
		}
	})
}

func TestMultiReceiverPassOnByTaskID(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		carol := e.join("Carol", "member")
		dave := e.join("Dave", "member")
		_, aliceKey, _, _ := newWakeConnection(t, e, alice, "AliceProg")
		_, bobKey, _, _ := newWakeConnection(t, e, bob, "BobProg")
		_, daveKey, _, _ := newWakeConnection(t, e, dave, "DaveProg")

		assertRefusal := func(t *testing.T, label string, err error, wantStatus int, wantCode, wantSub string) {
			t.Helper()
			if err == nil {
				t.Fatalf("%s: expected error, got nil", label)
			}
			gotStatus, gotCode, gotMsg := StatusOf(err)
			if gotStatus != wantStatus || gotCode != wantCode || !strings.Contains(gotMsg, wantSub) {
				t.Fatalf("%s: got (%d, %q, %q), want (%d, %q, containing %q)", label, gotStatus, gotCode, gotMsg, wantStatus, wantCode, wantSub)
			}
		}

		// Issue with one open multi-receiver question.
		is := e.issue("Pass on by task", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.AskQuestion(ctx, aliceKey, is.ID, QuestionInput{Body: "Pick one?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)

		_, errBob := e.AnswerOrAskBackAsAgent(ctx, bobKey, is.ID, "", "Pass", true, dave.UserID, false)
		assertRefusal(t, "receiver program pass on by task_id", errBob, 409, "wrong_state", "cannot be passed on. Answer it, or ask the new person")

		_, errDave := e.AnswerOrAskBackAsAgent(ctx, daveKey, is.ID, "", "Pass", true, carol.UserID, false)
		assertRefusal(t, "non-receiver program pass on by task_id", errDave, 403, "forbidden", "Only Bob, Carol or their agent can answer this question")

		// Earlier single-receiver question for Carol does not hide the multi-receiver question for Bob's program.
		is2 := e.issue("Pass on mixed", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.AskQuestion(ctx, aliceKey, is2.ID, QuestionInput{Body: "Carol only?", ToUserID: carol.UserID}))(t)
		must(e.AskQuestion(ctx, aliceKey, is2.ID, QuestionInput{Body: "Both?", ToUserIDs: []string{bob.UserID, carol.UserID}}))(t)

		_, errBob2 := e.AnswerOrAskBackAsAgent(ctx, bobKey, is2.ID, "", "Pass", true, dave.UserID, false)
		assertRefusal(t, "receiver program pass on mixed open questions", errBob2, 409, "wrong_state", "cannot be passed on. Answer it, or ask the new person")

		_, errDave2 := e.AnswerOrAskBackAsAgent(ctx, daveKey, is2.ID, "", "Pass", true, carol.UserID, false)
		assertRefusal(t, "non-receiver program pass on mixed open questions", errDave2, 403, "forbidden", "Only Carol or their agent can answer this question")
	})
}

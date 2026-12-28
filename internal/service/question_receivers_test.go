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
		if wq, _, err := e.OwnerWaitingQuestions(ctx, bobKey, e.ws.ID); err != nil || len(wq) != 0 {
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
		ab := must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", q.ID, "North or south?", false, "", true))(t)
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
		rep := must(e.AnswerOrAskBackAsAgent(ctx, aliceKey, "", q.ID, "North harbour", false, "", false))(t)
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
		ans := must(e.AnswerOrAskBack(ctx, bob, q.ID, "Go north", false))(t)
		if ans.State != "answered" || deref(ans.Answer) != "Go north" || deref(ans.AnsweredBy) != bob.UserID {
			t.Fatalf("unexpected answered question: %+v", ans)
		}
		if deref(ans.Receivers[0].Answer) != "Go north" || deref(ans.Receivers[0].AnsweredBy) != bob.UserID || ans.Receivers[0].AnsweredAt == nil || ans.Receivers[1].Answer != nil {
			t.Fatalf("receiver answer fields wrong: %+v", ans.Receivers)
		}
		if ny := must(e.NeedsYou(ctx, carol, e.ws.ID))(t); len(ny.Questions) != 0 {
			t.Fatalf("carol still has answered question in NeedsYou: %+v", ny.Questions)
		}
		if wq, _, err := e.OwnerWaitingQuestions(ctx, carolKey, e.ws.ID); err != nil || len(wq) != 0 {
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
		must(e.AnswerOrAskBackAsAgent(ctx, bobKey, "", qCorrStand.ID, "BobProg says A", false, "", false))(t)
		e.refused(skip(e.AnswerOrAskBack(ctx, carol, qCorrStand.ID, "Carol override", false)), "wrong_state")
		if got := must(e.Question(ctx, aliceKey, qCorrStand.ID))(t); deref(got.Answer) != "BobProg says A" || got.Receivers[1].Answer != nil {
			t.Fatalf("second receiver overwrote standalone answer: %+v", got)
		}
		corrStand := must(e.AnswerOrAskBack(ctx, bob, qCorrStand.ID, "Bob says B", false))(t)
		if deref(corrStand.Answer) != "Bob says B" || deref(corrStand.Receivers[0].Answer) != "Bob says B" || corrStand.Receivers[1].Answer != nil {
			t.Fatalf("owner correction failed on standalone question: %+v", corrStand)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'question.corrected' AND new_value = ?`, qCorrStand.ID); n != 1 {
			t.Fatalf("expected 1 question.corrected event, got %d", n)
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
			if wq, _, err := e.OwnerWaitingQuestions(ctx, pair.key, e.ws.ID); err != nil || len(wq) != 0 {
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

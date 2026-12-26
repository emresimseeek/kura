package service

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestStandaloneQuestionPrivacyAndNoMail(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		carol := e.join("Carol", "member")
		admin := e.join("Admin", "admin")
		viewer := e.join("Vera", "viewer")

		aliceProg := e.agent(alice, "AliceProg")
		bobProg := e.agent(bob, "BobProg")
		carolProg := e.agent(carol, "CarolProg")
		adminProg := e.agent(admin, "AdminProg")

		// Enable email for everyone and attach a workspace-wide webhook.
		for _, u := range []Actor{alice, bob, carol, admin} {
			e.sql(`UPDATE users SET email_verified_at = 1 WHERE id = ?`, u.UserID)
			must(e.SetNotificationSettings(ctx, u, NotificationSettingsInput{Email: ptr(true)}))(t)
		}
		hookID, _ := e.hook(nowhere, "", "", hookKinds...)

		subCarol := e.Live.Subscribe(carol.UserID, 0)
		defer e.Live.Unsubscribe(subCarol)
		subAdmin := e.Live.Subscribe(admin.UserID, 0)
		defer e.Live.Unsubscribe(subAdmin)
		subBob := e.Live.Subscribe(bob.UserID, 0)
		defer e.Live.Unsubscribe(subBob)

		// Standalone question requires a target and forbids plans.
		e.refused(skip(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{Body: "No target?", Options: twoWays})), "invalid")
		e.refused(skip(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{Plan: "Plan", ToUserID: bob.UserID})), "invalid")
		e.refused(skip(e.AskProjectQuestion(ctx, alice, e.p.ID, QuestionInput{Body: "Human?", Options: twoWays, ToUserID: bob.UserID})), "forbidden")
		e.refused(skip(e.AskProjectQuestion(ctx, viewer, e.p.ID, QuestionInput{Body: "Viewer?", Options: twoWays, ToUserID: bob.UserID})), "forbidden")

		confined := aliceProg
		confined.JobOutside = true
		e.refused(skip(e.AskProjectQuestion(ctx, confined, e.p.ID, QuestionInput{Body: "Confined?", Options: twoWays, ToUserID: bob.UserID})), "outside_scope")

		secret := "UNLISTED_STANDALONE_SECRET_XYZ"
		x := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{
			Body: secret + "?", Explanation: "Context " + secret, Options: twoWays, ToUserID: bob.UserID,
		}))(t)
		if x.IssueID != nil || deref(x.ProjectID) != e.p.ID || x.Holds || !x.ForPerson || x.WaitsForAsker {
			t.Fatalf("unexpected standalone question: %+v", x)
		}

		// Bob sees it in NeedsYou (and total counts it); Carol, Admin, and Alice do not.
		bobNeeds := must(e.NeedsYou(ctx, bob, e.ws.ID))(t)
		if len(bobNeeds.Questions) != 1 || bobNeeds.Questions[0].ID != x.ID || bobNeeds.Total != 1 {
			t.Fatalf("bob needs = %+v", bobNeeds)
		}
		for _, other := range []Actor{alice, carol, admin} {
			n := must(e.NeedsYou(ctx, other, e.ws.ID))(t)
			if len(n.Questions) != 0 || n.Total != 0 {
				t.Errorf("%s saw standalone question in needs-you: %+v", other.Name, n)
			}
		}

		// Third member, admin, and their agents find nothing anywhere. Only the admin can read
		// the question itself, see TestAllConversations.
		for _, other := range []Actor{carol, admin, carolProg, adminProg, viewer} {
			if other.UserID != admin.UserID {
				e.refused(skip(e.Question(ctx, other, x.ID)), "not_found")
			}
			e.refused(skip(e.MarkQuestionSeen(ctx, other, x.ID)), "not_found")
			wantCode := "not_found"
			if other.Kind != "agent" {
				wantCode = "forbidden"
			}
			e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, other, "", x.ID, "Guess", false, "", false)), wantCode)
			if hits := must(e.Search(ctx, other, e.ws.ID, SearchInput{Q: secret}))(t); len(hits) != 0 {
				t.Errorf("%s found standalone question in search: %+v", other.Name, hits)
			}
			if acts := must(e.Activity(ctx, other, e.ws.ID, ActivityQuery{}))(t); len(acts) != 0 {
				t.Errorf("%s saw standalone question in activity: %+v", other.Name, acts)
			}
			notifs := must(e.Notifications(ctx, other, NotificationQuery{WorkspaceID: e.ws.ID}))(t)
			if len(notifs.Items) != 0 {
				t.Errorf("%s saw standalone question in notifications: %+v", other.Name, notifs.Items)
			}
		}
		// Bob does get a notification without leaking the secret body text.
		bobNotifs := must(e.Notifications(ctx, bob, NotificationQuery{WorkspaceID: e.ws.ID}))(t)
		if len(bobNotifs.Items) != 1 || strings.Contains(bobNotifs.Items[0].Title, secret) {
			t.Fatalf("unexpected bob notification: %+v", bobNotifs.Items)
		}

		// Webhook receives nothing; Carol and Admin receive zero live messages; Bob receives one.
		if deliveries := e.queued(hookID); len(deliveries) != 0 {
			t.Fatalf("webhook saw standalone question: %+v", deliveries)
		}
		drainLive := func(sub *live.Subscriber) []live.Message {
			var out []live.Message
			for {
				select {
				case m := <-sub.C:
					out = append(out, m)
				default:
					return out
				}
			}
		}
		if got := drainLive(subCarol); len(got) != 0 {
			t.Fatalf("carol received live messages: %+v", got)
		}
		if got := drainLive(subAdmin); len(got) != 0 {
			t.Fatalf("admin received live messages: %+v", got)
		}
		if got := drainLive(subBob); len(got) == 0 {
			t.Fatalf("bob expected live message")
		}

		// Export hides standalone questions from admin and carol, keeps them for alice and bob.
		exportFor := func(a Actor) string {
			t.Helper()
			dl := must(e.ExportProject(ctx, a, e.p.ID, "json"))(t)
			var buf bytes.Buffer
			e.ok(dl.Write(&buf))
			return buf.String()
		}
		for _, other := range []Actor{carol, admin} {
			raw := exportFor(other)
			if strings.Contains(raw, x.ID) || strings.Contains(raw, secret) {
				t.Errorf("%s export leaked standalone question", other.Name)
			}
		}
		for _, party := range []Actor{alice, bob} {
			raw := exportFor(party)
			if !strings.Contains(raw, x.ID) || !strings.Contains(raw, secret) {
				t.Errorf("%s export missing standalone question", party.Name)
			}
		}

		// Asker reading/marking seen does NOT set seen_at.
		seenAsker := must(e.MarkQuestionSeen(ctx, aliceProg, x.ID))(t)
		if seenAsker.SeenAt != nil || seenAsker.SeenBy != nil {
			t.Fatalf("asker marked own question seen: %+v", seenAsker)
		}
		// Bob's agent marks seen once.
		seenBob := must(e.MarkQuestionSeen(ctx, bobProg, x.ID))(t)
		if seenBob.SeenAt == nil || deref(seenBob.SeenBy) != bobProg.UserID {
			t.Fatalf("bob agent failed to mark seen: %+v", seenBob)
		}
		// Subsequent call by Bob does not overwrite seen_by.
		seenAgain := must(e.MarkQuestionSeen(ctx, bob, x.ID))(t)
		if deref(seenAgain.SeenBy) != bobProg.UserID {
			t.Fatalf("seen_by overwritten: %+v", seenAgain)
		}

		// Bob's connected agent answers with question_id; name on answer is bobProg.
		ans := must(e.AnswerOrAskBackAsAgent(ctx, bobProg, "", x.ID, "PostgreSQL", false, "", false))(t)
		if ans.State != "answered" || deref(ans.AnsweredBy) != bobProg.UserID || ans.CommentID != nil {
			t.Fatalf("unexpected answer: %+v", ans)
		}

		// Bob (human) can correct his agent's standalone answer; Alice and Admin cannot.
		e.refused(skip(e.AnswerQuestion(ctx, alice, x.ID, "SQLite")), "forbidden")
		e.refused(skip(e.AnswerQuestion(ctx, admin, x.ID, "SQLite")), "not_found")
		corr := must(e.AnswerQuestion(ctx, bob, x.ID, "Actually SQLite"))(t)
		if deref(corr.Answer) != "Actually SQLite" || deref(corr.AnsweredBy) != bob.UserID || corr.CommentID != nil {
			t.Fatalf("unexpected standalone correction: %+v", corr)
		}

		// Zero mails planned or sent for standalone question.
		if n := e.count(`SELECT COUNT(*) FROM notification_mails`); n != 0 {
			t.Fatalf("expected 0 notification_mails, got %d", n)
		}
		if len(e.mails()) != 0 {
			t.Fatalf("expected 0 sent mails, got %v", e.mails())
		}
	})
}

func TestMultipleNonHoldingQuestionsAndCloseReasons(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		holder := e.agent(e.owner, "Holder")
		askerA := e.agent(alice, "AskerA")
		askerB := e.agent(bob, "AskerB")
		bobProg := e.agent(bob, "BobProg")

		is := e.issue("Shared work", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, holder, is.ID, ClaimInput{}))(t)

		// Two non-holding questions with to=bob on an issue someone else holds.
		q1 := must(e.AskQuestion(ctx, askerA, is.ID, QuestionInput{Body: "Q1?", Options: twoWays, ToUserID: bob.UserID}))(t)
		q2 := must(e.AskQuestion(ctx, askerB, is.ID, QuestionInput{Body: "Q2?", Options: twoWays, ToUserID: bob.UserID}))(t)
		if q1.Holds || q2.Holds {
			t.Fatalf("expected non-holding questions: %+v %+v", q1, q2)
		}

		// Issue state stays working, NeedsYou does not show the issue as waiting, Report does not list it as stuck.
		detail := e.load(is.ID)
		if deref(detail.AgentState) != agentWorking || detail.OpenQuestion != nil {
			t.Fatalf("issue state changed by non-holding questions: %s %v", deref(detail.AgentState), detail.OpenQuestion)
		}
		if n := must(e.NeedsYou(ctx, bob, e.ws.ID))(t); len(n.Items) != 0 || len(n.Questions) != 2 || n.Total != 2 {
			t.Fatalf("bob does not see the two questions for him: %+v", n)
		}
		e.needsAre(e.owner)
		rep := must(e.Report(ctx, e.owner, e.ws.ID, ReportQuery{Since: store.Now() - 3600_000}))(t)
		for _, p := range rep.Projects {
			if len(p.Groups.Stuck) != 0 {
				t.Fatalf("expected 0 stuck items in report, got %+v", p.Groups.Stuck)
			}
		}
		st := must(e.TeamStatusSince(ctx, e.owner, e.p.ID, 1))(t)
		if len(st.WaitingForPerson) != 0 {
			t.Fatalf("expected no waiting_for_person for non-holding questions, got %+v", st.WaitingForPerson)
		}

		// Answering by task_id refuses with several_questions and names both question IDs.
		err := skip(e.AnswerQuestionAsAgent(ctx, bobProg, is.ID, "SQLite", false, ""))
		e.refused(err, "several_questions")
		if !strings.Contains(err.Error(), q1.ID) || !strings.Contains(err.Error(), q2.ID) {
			t.Fatalf("several_questions error did not name both IDs: %v", err)
		}

		// Taking back holder's holding question sets closed_reason=issue_taken while keeping q1/q2 open.
		qHold := must(e.AskQuestion(ctx, holder, is.ID, QuestionInput{Body: "Hold?", Options: twoWays}))(t)
		if !qHold.Holds || e.state(is.ID) != agentWaiting {
			t.Fatalf("holder question did not hold issue")
		}
		must(e.TakeBackAgent(ctx, e.owner, is.ID))(t)
		qHoldAfter := must(e.Question(ctx, e.owner, qHold.ID))(t)
		if qHoldAfter.State != "closed" || deref(qHoldAfter.ClosedReason) != closedIssueTaken {
			t.Fatalf("expected closed_reason=issue_taken, got %+v", qHoldAfter)
		}
		if must(e.Question(ctx, bob, q1.ID))(t).State != "open" || must(e.Question(ctx, bob, q2.ID))(t).State != "open" {
			t.Fatalf("taking back holder closed non-holding questions")
		}

		// Stopping holder closes its holding question with agent_stopped.
		must(e.ClaimIssue(ctx, holder, is.ID, ClaimInput{}))(t)
		qHold2 := must(e.AskQuestion(ctx, holder, is.ID, QuestionInput{Body: "Hold2?", Options: twoWays}))(t)
		must(e.StopAgent(ctx, e.owner, is.ID))(t)
		if got := must(e.Question(ctx, e.owner, qHold2.ID))(t); got.State != "closed" || deref(got.ClosedReason) != closedAgentStopped {
			t.Fatalf("expected closed_reason=agent_stopped, got %+v", got)
		}

		// Finishing issue closes remaining non-holding open questions with issue_finished.
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		for _, id := range []string{q1.ID, q2.ID} {
			got := must(e.Question(ctx, bob, id))(t)
			if got.State != "closed" || deref(got.ClosedReason) != closedIssueFinished {
				t.Fatalf("expected %s closed with issue_finished, got %+v", id, got)
			}
		}
	})
}

func TestAskBackLimitAndNoMail(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		aliceProg := e.agent(alice, "AliceProg")
		bobProg := e.agent(bob, "BobProg")
		e.sql(`UPDATE users SET email_verified_at = 1 WHERE id IN (?, ?)`, alice.UserID, bob.UserID)
		must(e.SetNotificationSettings(ctx, alice, NotificationSettingsInput{Email: ptr(true)}))(t)
		must(e.SetNotificationSettings(ctx, bob, NotificationSettingsInput{Email: ptr(true)}))(t)

		x := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{Body: "Which?", Options: twoWays, ToUserID: bob.UserID}))(t)
		// 10 agent follow-ups turn the question back and forth.
		for i := range maxAgentQuestionTexts {
			if i%2 == 0 {
				e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, aliceProg, "", x.ID, "Out of turn", false, "", true)), "forbidden")
				x = must(e.AnswerOrAskBackAsAgent(ctx, bobProg, "", x.ID, "Bob follow-up", false, "", true))(t)
				if !x.WaitsForAsker || x.State != "open" {
					t.Fatalf("turn %d: expected waits_for_asker=true, got %+v", i, x)
				}
			} else {
				e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, bobProg, "", x.ID, "Out of turn", false, "", true)), "forbidden")
				// The reply of the asker turns the question round, whatever it says.
				x = must(e.AnswerOrAskBackAsAgent(ctx, aliceProg, "", x.ID, "Alice reply", false, "", i%4 == 1))(t)
				if x.WaitsForAsker || x.State != "open" {
					t.Fatalf("turn %d: expected waits_for_asker=false, got %+v", i, x)
				}
			}
		}
		if len(x.Texts) != maxAgentQuestionTexts {
			t.Fatalf("expected %d texts, got %d", maxAgentQuestionTexts, len(x.Texts))
		}
		// 11th agent call is refused for both ask_back and final answer.
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, bobProg, "", x.ID, "One more", false, "", true)), "limit_reached")
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, bobProg, "", x.ID, "Final", false, "", false)), "limit_reached")

		// The two humans can still continue and finish it.
		x = must(e.AnswerOrAskBack(ctx, bob, x.ID, "Human follow-up", true))(t)
		if !x.WaitsForAsker || len(x.Texts) != maxAgentQuestionTexts+1 {
			t.Fatalf("human ask-back failed: %+v", x)
		}
		x = must(e.AnswerOrAskBack(ctx, alice, x.ID, "Human reply", false))(t)
		if x.State != "open" || x.WaitsForAsker || len(x.Texts) != maxAgentQuestionTexts+2 {
			t.Fatalf("the reply of the asker's owner did not turn the question round: %+v", x)
		}
		x = must(e.AnswerOrAskBack(ctx, bob, x.ID, "Human final", false))(t)
		if x.State != "answered" || deref(x.Answer) != "Human final" {
			t.Fatalf("human final answer failed: %+v", x)
		}
		if e.count(`SELECT COUNT(*) FROM notification_mails`) != 0 || len(e.mails()) != 0 {
			t.Fatalf("expected zero mail for ask-back and standalone questions")
		}
	})
}

// Who asked back does not wait for itself: the question waits for the side that asked.
func TestAskedBackWaitsForAsker(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice, bob := e.join("Alice", "member"), e.join("Bob", "member")
		holder, aliceProg, aliceOther, bobProg := e.agent(e.owner, "Holder"), e.agent(alice, "AliceProg"), e.agent(alice, "AliceOther"), e.agent(bob, "BobProg")
		is := e.issue("Shared work", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, holder, is.ID, ClaimInput{}))(t)

		waits := func(who string, a, prog Actor, want ...string) {
			t.Helper()
			n := must(e.NeedsYou(ctx, a, e.ws.ID))(t)
			var got []string
			for _, x := range n.Questions {
				got = append(got, x.ID)
				if (x.IssueID != nil) != (x.IssueKey == is.Key && x.IssueTitle == "Shared work") {
					t.Errorf("%s: a question names the wrong issue: %+v", who, x)
				}
			}
			if !slices.Equal(got, want) || n.Total != len(want) {
				t.Errorf("%s: questions %v, total %d, want %v", who, got, n.Total, want)
			}
			key := e.key(a, prog.UserID, []string{ScopeRead, ScopeWrite})
			items, _, err := e.waitingQuestionsFor(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			got = nil
			for _, item := range items {
				if oneOf(item.Kind, kindQuestion, kindPlan) {
					got = append(got, item.ID)
				}
			}
			for _, id := range want {
				if must(e.Question(ctx, a, id))(t).IssueID != nil && !slices.Contains(got, id) {
					t.Errorf("%s: the notice does not know %s", who, id)
				}
			}
			if len(got) > len(want) {
				t.Errorf("%s: the notice has %v, want at most %v", who, got, want)
			}
		}

		on := must(e.AskQuestion(ctx, aliceProg, is.ID, QuestionInput{Body: "On an issue?", Options: twoWays, ToUserID: bob.UserID}))(t)
		off := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{Body: "Without one?", Options: twoWays, ToUserID: bob.UserID}))(t)
		waits("bob asked", bob, bobProg, on.ID, off.ID)
		waits("alice asked", alice, aliceProg)
		for _, id := range []string{on.ID, off.ID} {
			must(e.AnswerOrAskBackAsAgent(ctx, bobProg, "", id, "For which version?", false, "", true))(t)
		}
		waits("bob asked back", bob, bobProg)
		waits("alice asked back", alice, aliceProg, on.ID, off.ID)
		// Her other agent replies on the issue, she herself on the other one.
		must(e.AnswerOrAskBackAsAgent(ctx, aliceOther, "", on.ID, "For the next one", false, "", false))(t)
		must(e.AnswerOrAskBack(ctx, alice, off.ID, "For the next one", false))(t)
		waits("bob got the reply", bob, bobProg, on.ID, off.ID)
		waits("alice replied", alice, aliceProg)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		waits("the issue is done", bob, bobProg, off.ID)

		// An agent asked its own owner: only its reply turns the question round, the
		// words of the owner are the answer.
		own := e.issue("Own work", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.ClaimIssue(ctx, aliceProg, own.ID, ClaimInput{}))(t)
		ask := func() string {
			x := must(e.AskQuestion(ctx, aliceProg, own.ID, QuestionInput{Body: "Which?", Options: twoWays, ToUserID: alice.UserID}))(t)
			if x = must(e.AnswerOrAskBack(ctx, alice, x.ID, "What is the difference?", true))(t); !x.WaitsForAsker {
				t.Fatalf("not asked back: %+v", x)
			}
			return x.ID
		}
		id := ask()
		if x := must(e.AnswerOrAskBackAsAgent(ctx, aliceProg, "", id, "The first is faster", false, "", false))(t); x.State != "open" || x.WaitsForAsker {
			t.Fatalf("the reply of the asker ended its own question: %+v", x)
		}
		if x := must(e.AnswerOrAskBack(ctx, alice, id, "The first", false))(t); x.State != "answered" {
			t.Fatalf("the owner could not answer: %+v", x)
		}
		if x := must(e.AnswerOrAskBack(ctx, alice, ask(), "The second, then", false))(t); x.State != "answered" {
			t.Fatalf("the owner could not answer after asking back: %+v", x)
		}
		if x := must(e.AnswerOrAskBackAsAgent(ctx, aliceOther, "", ask(), "She says the first", false, "", false))(t); x.State != "answered" {
			t.Fatalf("another agent of the owner could not answer after asking back: %+v", x)
		}
	})
}

func TestOwnAgentAnswersAndDecidesPlans(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nora := e.join("Nora", "member")
		mia := e.join("Mia", "member")
		viewer := e.join("Vera", "member")
		noraProg := e.agent(nora, "NoraProg")
		miaProg := e.agent(mia, "MiaProg")
		viewerProg := e.agent(viewer, "ViewerProg")
		e.sql(`UPDATE workspace_members SET role = 'viewer' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, viewer.UserID)

		// Keep project settings on people-only to prove owner's connected program/chat job bypass them.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsAnswer: ptr(answerPeople), AgentsPlans: ptr(answerPeople), AgentsRun: ptr(true)}))(t)

		f := e.runnerSetup("OwnAgentBox", worksForMembers)
		runnerBot := f.bot
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(10))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, runnerBot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 4, Enabled: true,
		}))(t)
		ownerChatKey, _ := activeJobActor(t, e, f, runnerBot, e.p.ID)
		ownerProg := e.agent(e.owner, "OwnerProg")

		// Question for Nora with for_person=true.
		isQ := must(e.CreateIssue(ctx, mia, e.p.ID, IssueInput{Title: ptr("For Nora")}))(t)
		must(e.ClaimIssue(ctx, runnerBot, isQ.ID, ClaimInput{}))(t)
		q := must(e.AskQuestion(ctx, runnerBot, isQ.ID, QuestionInput{Body: "Pick one?", Options: twoWays, ForPerson: true, ToUserID: nora.UserID}))(t)

		// Wrong owner, viewer, runner key without job, and confined chat job are refused.
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, miaProg, "", q.ID, "SQLite", false, "", false)), "forbidden")
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, viewerProg, "", q.ID, "SQLite", false, "", false)), "forbidden")
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, runnerBot, "", q.ID, "SQLite", false, "", false)), "forbidden")
		confinedChat := ownerChatKey
		confinedChat.JobOutside = true
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, confinedChat, "", q.ID, "SQLite", false, "", false)), "outside_scope")

		// Limited key without the project is refused with not_found.
		otherProj := e.project("Other", "OTH")
		limKey := e.key(nora, noraProg.UserID, []string{ScopeRead, ScopeWrite}, otherProj.ID)
		e.refused(skip(e.AnswerOrAskBackAsAgent(ctx, limKey, "", q.ID, "SQLite", false, "", false)), "not_found")

		// Nora's connected program answers without Nora clicking; answered_by is NoraProg.
		ans := must(e.AnswerOrAskBackAsAgent(ctx, noraProg, "", q.ID, "PostgreSQL", false, "", false))(t)
		if ans.State != "answered" || deref(ans.AnsweredBy) != noraProg.UserID {
			t.Fatalf("unexpected answer: %+v", ans)
		}

		// Plan with plan_person=true: owner's chat job can approve, owner's connected program can send back; other owner refused.
		isP := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Plan"), PlanPerson: ptr(true)}))(t)
		must(e.ClaimIssue(ctx, ownerProg, isP.ID, ClaimInput{}))(t)
		pl := must(e.AskQuestion(ctx, ownerProg, isP.ID, QuestionInput{Plan: "1. Build it", ForPerson: true}))(t)
		e.refused(skip(e.DecidePlanByIDAsAgent(ctx, miaProg, pl.ID, "approve", "", "")), "forbidden")
		e.refused(skip(e.DecidePlanByIDAsAgent(ctx, confinedChat, pl.ID, "approve", "", "")), "outside_scope")
		decided := must(e.DecidePlanByIDAsAgent(ctx, ownerChatKey, pl.ID, "approve", "Ship it", ""))(t)
		if decided.State != "answered" || decided.Approved == nil || !*decided.Approved || deref(decided.AnsweredBy) != runnerBot.UserID {
			t.Fatalf("unexpected decided plan: %+v", decided)
		}
		// Send back another plan via connected program.
		pl2 := must(e.AskQuestion(ctx, ownerProg, isP.ID, QuestionInput{Plan: "2. Second", ForPerson: true}))(t)
		sb := must(e.DecidePlanByIDAsAgent(ctx, ownerProg, pl2.ID, "send_back", "Add tests", ""))(t)
		if sb.Approved == nil || *sb.Approved || deref(sb.AnsweredBy) != ownerProg.UserID {
			t.Fatalf("unexpected sent-back plan: %+v", sb)
		}
	})
}

func TestConcurrentAnswersAndClaimWake(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		aliceProg := e.agent(alice, "AliceProg")
		bobProg := e.agent(bob, "BobProg")
		bobProg2 := e.agent(bob, "BobProg2")

		x := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{Body: "Race?", Options: twoWays, ToUserID: bob.UserID}))(t)

		// Two simultaneous answers: exactly one succeeds, one receives wrong_state.
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for i, caller := range []Actor{bobProg, bobProg2} {
			wg.Add(1)
			go func(idx int, a Actor) {
				defer wg.Done()
				<-start
				_, errs[idx] = e.AnswerOrAskBackAsAgent(ctx, a, "", x.ID, "PostgreSQL", false, "", false)
			}(i, caller)
		}
		close(start)
		wg.Wait()
		okCount, conflictCount := 0, 0
		for _, err := range errs {
			if err == nil {
				okCount++
			} else if _, code, _ := StatusOf(err); code == "wrong_state" {
				conflictCount++
			} else {
				t.Fatalf("unexpected error: %v", err)
			}
		}
		if okCount != 1 || conflictCount != 1 {
			t.Fatalf("got ok=%d conflict=%d errs=%v", okCount, conflictCount, errs)
		}

		// Two simultaneous claimWake calls on the same (user_id, item): exactly one wins.
		item0 := questionMailItem(x.ID, 0)
		claimed := make([]bool, 2)
		claimErrs := make([]error, 2)
		start2 := make(chan struct{})
		for i, sess := range []string{"sess-a", "sess-b"} {
			wg.Add(1)
			go func(idx int, s string) {
				defer wg.Done()
				<-start2
				claimed[idx], claimErrs[idx] = claimWake(ctx, e.DB.Q(), bob.UserID, item0, s, 1000, 100)
			}(i, sess)
		}
		close(start2)
		wg.Wait()
		wins := 0
		for i := range 2 {
			e.ok(claimErrs[i])
			if claimed[i] {
				wins++
			}
		}
		if wins != 1 {
			t.Fatalf("expected 1 claimWake winner, got %d (%v)", wins, claimed)
		}
		// Asking back increments the item number, allowing a new wake claim.
		won, err := claimWake(ctx, e.DB.Q(), bob.UserID, questionMailItem(x.ID, 1), "sess-b", 2000, 200)
		e.ok(err)
		if !won {
			t.Fatalf("expected new item after ask-back to claim cleanly")
		}
	})
}

func TestMailArrivedDropsCacheAndWakesChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		db := storetest.Empty(t, store.SQLite)
		if err := db.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		s := newService(t, db)
		e := &env{Service: s, t: t}
		e.owner = e.person("Owner")
		e.ws = must(s.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("WS")}))(t)
		e.p = must(s.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Nova"), Key: ptr("NOVA")}))(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		nora := e.join("Nora", "member")
		asker := e.agent(e.owner, "Asker")
		noraBot := e.agent(nora, "NoraBot")
		if got := e.WaitingQuestionsNotice(ctx, noraBot, "", "codex", e.p.ID); got != "" {
			t.Fatalf("expected empty notice, got %q", got)
		}

		ch, stop := s.watchMailbox(nora.UserID)
		defer stop()
		woken := false
		go func() {
			<-ch
			woken = true
		}()
		synctest.Wait()

		is := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Wake test")}))(t)
		must(e.ClaimIssue(ctx, asker, is.ID, ClaimInput{}))(t)
		must(e.AskQuestion(ctx, asker, is.ID, QuestionInput{Body: "Now?", Options: twoWays, ToUserID: nora.UserID}))(t)
		synctest.Wait()
		if !woken {
			t.Fatalf("expected mailArrived to wake channel waiter")
		}
		// Cache was dropped immediately after commit, without advancing the 1-minute clock.
		if got := e.WaitingQuestionsNotice(ctx, noraBot, "", "codex", e.p.ID); !strings.Contains(got, is.Key) {
			t.Fatalf("expected immediate notice after mailArrived, got %q", got)
		}
	})
}

func TestExportImportPreservesQuestionFields(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bob := e.join("Bob", "member")
		aliceProg := e.agent(e.owner, "AliceProg")
		bobProg := e.agent(bob, "BobProg")

		x := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{Body: "Keep fields?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(e.MarkQuestionSeen(ctx, bob, x.ID))(t)
		x = must(e.AnswerOrAskBack(ctx, bob, x.ID, "Clarify please", true))(t)

		file := []byte(e.export(e.p.ID))
		var parsed dump
		if err := json.Unmarshal(file, &parsed); err != nil {
			t.Fatal(err)
		}
		if len(parsed.Questions) != 1 || parsed.Questions[0].SeenAt == nil || deref(parsed.Questions[0].SeenBy) != bob.UserID || len(parsed.Questions[0].Texts) != 1 || !parsed.Questions[0].WaitsForAsker {
			t.Fatalf("export missing fields: %+v", parsed.Questions)
		}

		res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: file, Key: "IMPQ"}))(t)
		qs := must(selectQuestions(ctx, e.DB.Q(), `WHERE project_id = ? AND issue_id IS NULL`, res.ProjectID))(t)
		if len(qs) != 1 {
			t.Fatalf("expected 1 imported standalone question, got %+v", qs)
		}
		imp := qs[0]
		if imp.State != "closed" || deref(imp.ClosedReason) != closedImported || imp.SeenAt == nil || deref(imp.SeenBy) != bob.UserID || imp.Holds || imp.WaitsForAsker || len(imp.Texts) != 1 || imp.Texts[0].Body != "Clarify please" || deref(imp.Texts[0].AuthorID) != bob.UserID {
			t.Fatalf("imported question lost fields: %+v", imp)
		}
		// Also verify agent-authored follow-up keeps its name as imported_name.
		x2 := must(e.AskProjectQuestion(ctx, aliceProg, e.p.ID, QuestionInput{Body: "Agent text?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, bobProg, "", x2.ID, "Agent follow-up", false, "", true))(t)
		file2 := []byte(e.export(e.p.ID))
		res2 := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: file2, Key: "IMPQ2"}))(t)
		qs2 := must(selectQuestions(ctx, e.DB.Q(), `WHERE project_id = ? AND issue_id IS NULL AND body = ?`, res2.ProjectID, "Agent text?"))(t)
		if len(qs2) != 1 || len(qs2[0].Texts) != 1 || deref(qs2[0].Texts[0].Imported) != "BobProg" {
			t.Fatalf("imported agent follow-up lost imported_name: %+v", qs2)
		}
		if !slices.ContainsFunc([]string{deref(imp.ProjectID)}, func(id string) bool { return id == res.ProjectID }) {
			t.Fatalf("project_id not remapped: %+v", imp)
		}
	})
}

package service

import (
	"strings"
	"testing"
	"time"
)

var twoWays = []string{"PostgreSQL", "SQLite"}

func (e *env) ask(bot Actor, issueID string) Question {
	e.t.Helper()
	return must(e.AskQuestion(e.t.Context(), bot, issueID, QuestionInput{Body: "Which database?", Explanation: "Both work", Options: twoWays}))(e.t)
}

func TestQuestion(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot, other, rep, viewer := e.agent(e.owner, "Bot"), e.agent(e.owner, "Other"), e.join("Rob Reporter", "member"), e.join("Vera Viewer", "viewer")
		is := must(e.CreateIssue(ctx, rep, e.p.ID, IssueInput{Title: ptr("Work")}))(t)
		ask := func(a Actor, in QuestionInput) error { return skip(e.AskQuestion(ctx, a, is.ID, in)) }
		good := QuestionInput{Body: "Which database?", Options: twoWays}
		e.refused(ask(bot, good), "wrong_state")
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		e.refused(ask(other, good), "held")
		e.refused(ask(e.owner, good), "forbidden")
		for _, in := range []QuestionInput{{Body: " ", Options: twoWays}, {Body: "Which?", Options: twoWays[:1]}, {Body: "Which?", Options: []string{"A", " A"}},
			{Body: strings.Repeat("ş", maxQuestion+1), Options: twoWays}} {
			e.refused(ask(bot, in), "invalid")
		}
		if got := e.state(is.ID); got != agentWorking {
			t.Errorf("after refused questions the agent is %s", got)
		}

		x := e.ask(bot, is.ID)
		if d := e.load(is.ID); deref(d.AgentState) != agentWaiting || deref(d.OpenQuestion) != kindQuestion || d.Question == nil || d.Question.ID != x.ID || len(d.Question.Options) != 2 {
			t.Errorf("the issue is %s with the question %+v", deref(d.AgentState), d.Question)
		}
		e.refused(ask(bot, good), "question_open")
		notices := func(a Actor) int {
			return e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.kind = 'agent.asked' AND n.user_id = ?`, a.UserID)
		}
		if notices(rep) != 1 || notices(e.owner) != 0 {
			t.Errorf("%d notices for the reporter, %d for the owner", notices(rep), notices(e.owner))
		}

		e.refused(skip(e.AnswerQuestion(ctx, bot, x.ID, "SQLite")), "session_required")
		e.refused(skip(e.AnswerQuestion(ctx, e.key(rep, "", nil), x.ID, "SQLite")), "session_required")
		e.refused(skip(e.AnswerQuestion(ctx, viewer, x.ID, "SQLite")), "forbidden")
		e.refused(skip(e.AnswerQuestion(ctx, rep, x.ID, " ")), "invalid")
		e.refused(skip(e.WithdrawQuestion(ctx, other, x.ID)), "forbidden")
		x = must(e.AnswerQuestion(ctx, rep, x.ID, " Neither "))(t)
		if x.State != "answered" || deref(x.Answer) != "Neither" || deref(x.AnsweredBy) != rep.UserID || x.ClosedAt == nil {
			t.Errorf("the question is %+v", x)
		}
		comments := must(e.Comments(ctx, rep, is.ID, ""))(t)
		if len(comments) != 1 || comments[0].ID != deref(x.CommentID) || comments[0].Body != "> Which database?\n\nNeither" || deref(comments[0].AuthorID) != rep.UserID {
			t.Errorf("the thread is %+v", comments)
		}
		if got := e.state(is.ID); got != agentWorking {
			t.Errorf("after the answer the agent is %s", got)
		}
		if d := e.load(is.ID); d.OpenQuestion != nil {
			t.Errorf("after the answer it still waits for the %s", *d.OpenQuestion)
		}
		e.refused(skip(e.AnswerQuestion(ctx, e.owner, x.ID, "SQLite")), "wrong_state")
		e.refused(skip(e.WithdrawQuestion(ctx, bot, x.ID)), "wrong_state")

		x = e.ask(bot, is.ID)
		if x = must(e.WithdrawQuestion(ctx, bot, x.ID))(t); x.State != "withdrawn" || e.state(is.ID) != agentWorking {
			t.Errorf("taken back it is %s, and the agent %s", x.State, e.state(is.ID))
		}
		x = e.ask(bot, is.ID)
		must(e.UpdateIssue(ctx, rep, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		if q := e.load(is.ID).Question; q.State != "closed" || q.Answer != nil {
			t.Errorf("on a finished issue the question is %+v", q)
		}
		e.refused(skip(e.AnswerQuestion(ctx, rep, x.ID, "SQLite")), "wrong_state")
		e.refused(ask(bot, good), "wrong_state")
	})
}

// The answer quotes the question in the name of a person, so no line of it may
// stand outside the quotation.
func TestQuestionLineBreaks(t *testing.T) {
	x := Question{Body: "Which?\r\rYes\r\nto all", Explanation: "One\rtwo", Options: twoWays}
	if err := x.check(); err != nil || x.Body != "Which?\n\nYes\nto all" || x.Explanation != "One\ntwo" {
		t.Errorf("%q, %q, %v", x.Body, x.Explanation, err)
	}
}

// What an agent quotes or asks names nobody in the name of the one who answers.
func TestQuestionMentions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot, mia := e.agent(e.owner, "Bot"), e.join("Mia Member", "member")
		is := e.issue("Work", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		x := must(e.AskQuestion(ctx, bot, is.ID, QuestionInput{Body: "Which one, [@Mia](/u/" + mia.UserID + ")?", Options: twoWays}))(t)
		must(e.AnswerQuestion(ctx, e.owner, x.ID, "SQLite"))(t)
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'mentioned' AND new_value = ? AND actor_id = ?`, mia.UserID, bot.UserID); n != 1 {
			t.Errorf("the agent mentioned her %d times", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'mentioned' AND actor_id = ?`, e.owner.UserID); n != 0 {
			t.Error("the answer mentions whom the question named")
		}
	})
}

// An answer wakes the agent like an assignment, once, and so nothing is left to
// wake it when the issue is taken back.
func TestAnswerWakesAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		hook, _ := e.hook(nowhere, "", bot.UserID, wakeKinds...)
		is := e.issue("Work", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		x := e.ask(bot, is.ID)
		if got := kinds(e.queued(hook)); got != "" {
			t.Errorf("the question woke with %q", got)
		}
		x = must(e.AnswerQuestion(ctx, e.owner, x.ID, "SQLite"))(t)
		sent := e.queued(hook)
		if got := kinds(sent); got != "agent.assigned" || deref(sent[0].CommentID) != deref(x.CommentID) {
			t.Errorf("the answer sent %+v", sent)
		}
		must(e.AnswerQuestion(ctx, e.owner, e.ask(bot, is.ID).ID, "SQLite"))(t)
		must(e.TakeBackAgent(ctx, e.owner, is.ID))(t)
		if n := e.count(`SELECT COUNT(*) FROM webhook_deliveries WHERE state = 'pending' AND webhook_id = ?`, hook); n != 0 {
			t.Errorf("%d requests to start are left", n)
		}
	})
}

// The time without a sign starts anew when an answer comes late.
func TestQuietAfterAnswer(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{TakeBack: ptr(true)}))(t)
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Work", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		x := e.ask(bot, is.ID)
		e.sql(`UPDATE issues SET agent_seen_at = 1 WHERE id = ?`, is.ID)
		x = must(e.AnswerQuestion(ctx, e.owner, x.ID, "SQLite"))(t)
		answered := time.UnixMilli(*x.ClosedAt)
		for _, step := range []struct {
			after time.Duration
			want  string
		}{{59 * time.Minute, agentWorking}, {time.Hour, agentQuiet}, {119 * time.Minute, agentQuiet}, {2 * time.Hour, ""}} {
			e.ok(e.MarkQuietAgents(ctx, answered.Add(step.after)))
			if got := e.state(is.ID); got != step.want {
				t.Errorf("%s after the answer the agent is %q, want %q", step.after, got, step.want)
			}
		}
	})
}

func TestQuestionToUser(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nora := e.join("Nora", "member")
		mia := e.join("Mia", "member")
		viewer := e.join("Ada Viewer", "viewer")
		disabled := e.join("Ada Disabled", "member")
		e.sql(`UPDATE users SET disabled_at = 1 WHERE id = ?`, disabled.UserID)
		stranger := e.person("Ada Stranger")

		f := e.runnerSetup("AskToBox", worksForMembers)
		above := f.bot
		mid := e.runnerAgent(e.owner, "Mid")
		must(e.SetAgentSetup(ctx, e.owner, mid.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		nAbove := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Top", AgentID: above.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Mid", AgentID: mid.UserID, ParentID: &nAbove.ID}))(t)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(10))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, above.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 4, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsAnswer: ptr(answerAbove), AgentsPlans: ptr(answerAbove)}))(t)
		aboveKey, _ := activeJobActor(t, e, f, above, e.p.ID)

		notices := func(userID, kind string) int {
			return e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = ?`, userID, kind)
		}

		// Refusals: viewer, agent, disabled, stranger, missing ID (same error text as stranger).
		is := must(e.CreateIssue(ctx, mia, e.p.ID, IssueInput{Title: ptr("Target checks")}))(t)
		must(e.ClaimIssue(ctx, mid, is.ID, ClaimInput{}))(t)
		askTo := func(a Actor, to string) error {
			return skip(e.AskQuestion(ctx, a, is.ID, QuestionInput{Body: "Which?", Options: twoWays, ToUserID: to}))
		}
		e.refused(askTo(mid, viewer.UserID), "invalid")
		e.refused(askTo(mid, above.UserID), "invalid")
		e.refused(askTo(mid, disabled.UserID), "invalid")
		errStranger := askTo(mid, stranger.UserID)
		errMissing := askTo(mid, "no-such-user")
		e.refused(errStranger, "invalid")
		e.refused(errMissing, "invalid")
		if errStranger.Error() != errMissing.Error() {
			t.Errorf("stranger error %q differs from missing error %q", errStranger.Error(), errMissing.Error())
		}

		// An outside-confined actor gets the same refusal for stranger and missing IDs.
		confined := mid
		confined.JobOutside = true
		errOutStranger := askTo(confined, stranger.UserID)
		errOutMissing := askTo(confined, "no-such-user")
		if errOutStranger == nil || errOutMissing == nil || errOutStranger.Error() != errOutMissing.Error() {
			t.Errorf("confined stranger/missing errors differ: %v vs %v", errOutStranger, errOutMissing)
		}

		// Mentioning Nora in the question text while naming her sends only one notification (agent.asked).
		x := must(e.AskQuestion(ctx, mid, is.ID, QuestionInput{
			Body:     "Which database, [@Nora](/u/" + nora.UserID + ")?",
			Options:  twoWays,
			ToUserID: nora.UserID,
		}))(t)
		if !x.ForPerson || deref(x.ToUserID) != nora.UserID {
			t.Fatalf("expected for_person=true and to_user_id=%s, got %+v", nora.UserID, x)
		}
		if notices(nora.UserID, "agent.asked") != 1 || notices(nora.UserID, "mentioned") != 0 ||
			notices(mia.UserID, "agent.asked") != 0 || notices(e.owner.UserID, "agent.asked") != 0 {
			t.Errorf("unexpected notices: nora(asked=%d,ment=%d) mia=%d owner=%d",
				notices(nora.UserID, "agent.asked"), notices(nora.UserID, "mentioned"),
				notices(mia.UserID, "agent.asked"), notices(e.owner.UserID, "agent.asked"))
		}
		e.needsAre(nora, "question Target checks")
		e.needsAre(mia)
		e.needsAre(e.owner)
		e.needsAre(viewer)
		e.needsAre(mid)

		// team_status names Nora.
		st := must(e.TeamStatusSince(ctx, e.owner, e.p.ID, 1))(t)
		foundWait := false
		for _, w := range st.WaitingForPerson {
			if w.Key == is.Key && w.For == "Nora" && w.ForPerson {
				foundWait = true
			}
		}
		if !foundWait {
			t.Fatalf("expected team_status waiting_for_person to name Nora on %s, got %+v", is.Key, st.WaitingForPerson)
		}

		// Agent above cannot answer a question with to_user_id.
		e.refused(skip(e.AnswerQuestionAsAgent(ctx, aboveKey, is.ID, "SQLite", false, "")), "forbidden")
		e.refused(skip(e.AnswerQuestionAsAgent(ctx, aboveKey, is.ID, "SQLite", false, nora.UserID)), "invalid")

		// Losing write access makes the old rule apply again without any job.
		e.sql(`UPDATE workspace_members SET role = 'viewer' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, nora.UserID)
		e.needsAre(nora)
		e.needsAre(mia, "question Target checks")
		e.needsAre(e.owner, "question Target checks")
		st = must(e.TeamStatusSince(ctx, e.owner, e.p.ID, 1))(t)
		for _, w := range st.WaitingForPerson {
			if w.Key == is.Key && w.For != "" {
				t.Errorf("downgraded person should not be named in team_status: %+v", w)
			}
		}
		// Restore write access; disabling Nora also falls back to old rule.
		e.sql(`UPDATE workspace_members SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, nora.UserID)
		e.needsAre(nora, "question Target checks")
		e.needsAre(mia)
		e.sql(`UPDATE users SET disabled_at = 1 WHERE id = ?`, nora.UserID)
		e.needsAre(mia, "question Target checks")
		e.needsAre(e.owner, "question Target checks")
		e.sql(`UPDATE users SET disabled_at = NULL WHERE id = ?`, nora.UserID)
		e.needsAre(nora, "question Target checks")

		// Somebody else can answer so absence does not block work; Needs You clears.
		must(e.AnswerQuestion(ctx, mia, x.ID, "SQLite"))(t)
		e.needsAre(nora)
		e.needsAre(mia)
		e.needsAre(e.owner)

		// Without a name: old rule applies (reporter notified, reporter and agent owner see Needs You).
		isPlain := must(e.CreateIssue(ctx, mia, e.p.ID, IssueInput{Title: ptr("Plain question")}))(t)
		must(e.ClaimIssue(ctx, mid, isPlain.ID, ClaimInput{}))(t)
		plainQ := must(e.AskQuestion(ctx, mid, isPlain.ID, QuestionInput{Body: "Plain?", Options: twoWays}))(t)
		if notices(mia.UserID, "agent.asked") != 1 || notices(nora.UserID, "agent.asked") != 1 {
			t.Errorf("plain question notices wrong: mia=%d nora=%d", notices(mia.UserID, "agent.asked"), notices(nora.UserID, "agent.asked"))
		}
		e.needsAre(mia, "question Plain question")
		e.needsAre(e.owner, "question Plain question")
		e.needsAre(nora)

		// Passing on a question to Nora (while note also mentions Nora) tells only Nora once.
		e.refused(skip(e.AnswerQuestionAsAgent(ctx, aboveKey, isPlain.ID, "See Nora", false, nora.UserID)), "invalid")
		passed := must(e.AnswerQuestionAsAgent(ctx, aboveKey, isPlain.ID, "Please check [@Nora](/u/"+nora.UserID+")", true, nora.UserID))(t)
		if !passed.ForPerson || deref(passed.PassedOnBy) != above.UserID || deref(passed.ToUserID) != nora.UserID {
			t.Fatalf("unexpected passed question: %+v", passed)
		}
		if notices(nora.UserID, "agent.passed_question") != 1 || notices(nora.UserID, "mentioned") != 0 ||
			notices(mia.UserID, "agent.passed_question") != 0 || notices(e.owner.UserID, "agent.passed_question") != 0 {
			t.Errorf("unexpected pass-on notices: nora(passed=%d,ment=%d) mia=%d owner=%d",
				notices(nora.UserID, "agent.passed_question"), notices(nora.UserID, "mentioned"),
				notices(mia.UserID, "agent.passed_question"), notices(e.owner.UserID, "agent.passed_question"))
		}
		e.needsAre(nora, "question Plain question")
		e.needsAre(mia)
		e.needsAre(e.owner)
		must(e.AnswerQuestion(ctx, e.owner, plainQ.ID, "SQLite"))(t)
		e.needsAre(nora)

		// Handing in a plan to Nora directly.
		isPlan := must(e.CreateIssue(ctx, mia, e.p.ID, IssueInput{Title: ptr("Direct plan")}))(t)
		must(e.ClaimIssue(ctx, mid, isPlan.ID, ClaimInput{}))(t)
		pl := must(e.AskQuestion(ctx, mid, isPlan.ID, QuestionInput{Plan: "Step 1", ToUserID: nora.UserID}))(t)
		if !pl.ForPerson || deref(pl.ToUserID) != nora.UserID || notices(nora.UserID, "agent.asked") != 2 {
			t.Fatalf("unexpected direct plan: %+v nora asked=%d", pl, notices(nora.UserID, "agent.asked"))
		}
		e.needsAre(nora, "plan Direct plan")
		e.needsAre(mia)
		must(e.ApprovePlan(ctx, e.owner, pl.ID, "Go ahead"))(t)
		e.needsAre(nora)

		// Passing on a plan to Nora.
		isPassPlan := must(e.CreateIssue(ctx, mia, e.p.ID, IssueInput{Title: ptr("Passed plan")}))(t)
		must(e.ClaimIssue(ctx, mid, isPassPlan.ID, ClaimInput{}))(t)
		must(e.AskQuestion(ctx, mid, isPassPlan.ID, QuestionInput{Plan: "Step 2"}))(t)
		e.refused(skip(e.DecidePlanAsAgent(ctx, aboveKey, isPassPlan.ID, "approve", "", nora.UserID)), "invalid")
		passedPlan := must(e.DecidePlanAsAgent(ctx, aboveKey, isPassPlan.ID, "pass_on", "Need Nora", nora.UserID))(t)
		if !passedPlan.ForPerson || deref(passedPlan.PassedOnBy) != above.UserID || deref(passedPlan.ToUserID) != nora.UserID {
			t.Fatalf("unexpected passed plan: %+v", passedPlan)
		}
		if notices(nora.UserID, "agent.passed_plan") != 1 || notices(mia.UserID, "agent.passed_plan") != 0 {
			t.Errorf("unexpected passed_plan notices: nora=%d mia=%d", notices(nora.UserID, "agent.passed_plan"), notices(mia.UserID, "agent.passed_plan"))
		}
		e.needsAre(nora, "plan Passed plan")
		e.needsAre(mia)
		e.needsAre(e.owner)
	})
}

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

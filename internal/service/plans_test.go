package service

import (
	"context"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func (e *env) planFirst(typeID string, on bool) {
	e.t.Helper()
	must(e.UpdateType(e.t.Context(), e.owner, typeID, TypeInput{PlanFirst: &on}))(e.t)
}

func (e *env) plan(bot Actor, issueID string) Question {
	e.t.Helper()
	return must(e.AskQuestion(e.t.Context(), bot, issueID, QuestionInput{Plan: "1. Read it\n2. Write it"}))(e.t)
}

// A plan holds back an agent until a person has approved one.
func TestPlanFirst(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia, viewer := e.join("Mia Member", "member"), e.join("Vera Viewer", "viewer")
		bot := e.agent(e.owner, "Bot")
		hook, _ := e.hook(nowhere, "", bot.UserID, wakeKinds...)
		task, bug := e.p.kind("Task"), e.p.kind("Bug")
		review := must(e.UpdateStatus(ctx, e.owner, e.p.status("In Review"), StatusInput{WaitsForPerson: ptr(true)}))(t).ID
		testing := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Testing"), Category: ptr("in_progress")}))(t).ID
		e.planFirst(task, true)
		is := e.issue("Work", IssueInput{})
		set := func(a Actor, in IssueInput) error { return skip(e.UpdateIssue(ctx, a, is.ID, in)) }
		state := func(want string) {
			t.Helper()
			if got := must(e.PlanState(ctx, e.load(is.ID).Issue))(t); got != want {
				t.Errorf("the plan is %q, want %q", got, want)
			}
		}
		held := func() {
			t.Helper()
			for _, in := range []IssueInput{{StatusID: ptr(e.p.status("Done"))}, {StatusID: &review}, {StatusID: &testing}, {TypeID: &bug}, {TypeID: &bug, StatusID: &review}} {
				e.refused(set(bot, in), "plan_needed")
			}
		}
		// Sorting and starting stay free.
		e.ok(set(bot, IssueInput{StatusID: ptr(e.p.status("Backlog"))}))
		e.ok(set(bot, IssueInput{StatusID: ptr(e.p.status("Todo")), Priority: ptr("high")}))
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		state(planNeeded)
		held()
		e.refused(skip(e.CreateIssue(ctx, bot, e.p.ID, IssueInput{Title: ptr("New"), StatusID: &review})), "plan_needed")
		must(e.CreateIssue(ctx, bot, e.p.ID, IssueInput{Title: ptr("New")}))(t)

		e.refused(skip(e.AskQuestion(ctx, bot, is.ID, QuestionInput{Plan: "Mine", Body: "Or this?"})), "invalid")
		e.refused(skip(e.AskQuestion(ctx, bot, is.ID, QuestionInput{Plan: "Mine", Options: twoWays})), "invalid")
		e.refused(skip(e.AskQuestion(ctx, bot, is.ID, QuestionInput{Plan: strings.Repeat("ş", maxPlan+1)})), "invalid")
		x := e.plan(bot, is.ID)
		if d := e.load(is.ID); deref(d.AgentState) != agentWaiting || deref(d.OpenQuestion) != kindPlan || d.Plan == nil || d.Plan.ID != x.ID || d.Question.ID != x.ID {
			t.Errorf("the issue is %s with the plan %+v", deref(d.AgentState), d.Plan)
		}
		state(planWaiting)
		held()
		e.refused(skip(e.AskQuestion(ctx, bot, is.ID, QuestionInput{Body: "Which?", Options: twoWays})), "question_open")
		e.needsAre(e.owner, "plan Work")

		// Only signed-in people with write access decide, about a plan and nothing else.
		for _, a := range []Actor{bot, e.key(e.owner, "", nil)} {
			e.refused(skip(e.ApprovePlan(ctx, a, x.ID, "")), "session_required")
			e.refused(skip(e.SendBackPlan(ctx, a, x.ID, "No")), "session_required")
		}
		e.refused(skip(e.ApprovePlan(ctx, viewer, x.ID, "")), "forbidden")
		e.refused(skip(e.AnswerQuestion(ctx, mia, x.ID, "Yes")), "wrong_state")
		e.refused(skip(e.SendBackPlan(ctx, mia, x.ID, " ")), "invalid")

		x = must(e.SendBackPlan(ctx, mia, x.ID, " Tests first "))(t)
		if x.State != "answered" || x.Approved == nil || *x.Approved || deref(x.Answer) != "Tests first" || x.CommentID == nil {
			t.Errorf("sent back it is %+v", x)
		}
		if c := must(e.Comments(ctx, mia, is.ID, ""))(t); len(c) != 1 || c[0].Body != "Tests first" || deref(c[0].AuthorID) != mia.UserID {
			t.Errorf("the thread is %+v", c)
		}
		if got := e.queued(hook); kinds(got) != "agent.assigned" || deref(got[0].CommentID) != *x.CommentID {
			t.Errorf("sending it back woke with %+v", got)
		}
		e.refused(skip(e.ApprovePlan(ctx, e.owner, x.ID, "")), "wrong_state")
		state(planSentBack)
		held()

		second := e.plan(bot, is.ID)
		must(e.WithdrawQuestion(ctx, bot, second.ID))(t)
		if d := e.load(is.ID); d.Plan == nil || d.Plan.ID != x.ID || deref(d.Plan.Answer) != "Tests first" || d.Question.ID != second.ID {
			t.Errorf("without the second plan the issue has %+v", d.Plan)
		}
		e.refused(skip(e.ApprovePlan(ctx, mia, second.ID, "")), "wrong_state")
		held()

		x = must(e.ApprovePlan(ctx, mia, e.plan(bot, is.ID).ID, ""))(t)
		if x.Approved == nil || !*x.Approved || deref(x.Answer) != "" || x.Answer == nil || x.CommentID != nil || e.state(is.ID) != agentWorking {
			t.Errorf("approved it is %+v, the agent %s", x, e.state(is.ID))
		}
		if got := kinds(e.queued(hook)); got != "agent.assigned" {
			t.Errorf("approving woke with %q", got)
		}
		if got := e.count(`SELECT COUNT(*) FROM comments`); got != 1 {
			t.Errorf("Kura wrote a comment of its own, now there are %d", got)
		}
		for want, n := range map[string]int{"plan": 3, "approved": 1, "sent_back": 1} {
			if got := e.count(`SELECT COUNT(*) FROM events WHERE kind IN ('agent.asked', 'agent.answered') AND old_value = ?`, want); got != n {
				t.Errorf("%d entries say %s", got, want)
			}
		}
		// For good, also after another plan was sent back.
		must(e.SendBackPlan(ctx, mia, e.plan(bot, is.ID).ID, "Rather not"))(t)
		state(planApproved)
		e.ok(set(bot, IssueInput{StatusID: &testing}))
		e.ok(set(bot, IssueInput{StatusID: &review}))
	})
}

// A duplicate is closed without the work that a plan is for, however far that is.
func TestDuplicateNeedsNoPlan(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		e.planFirst(e.p.kind("Task"), true)
		original := e.issue("Original", IssueInput{})
		for state, prepare := range map[string]func(id string){
			planNeeded:   func(string) {},
			planWaiting:  func(id string) { e.plan(bot, id) },
			planSentBack: func(id string) { must(e.SendBackPlan(ctx, e.owner, e.plan(bot, id).ID, "No"))(t) },
		} {
			is := e.issue("Again", IssueInput{})
			must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
			prepare(is.ID)
			if got := must(e.PlanState(ctx, e.load(is.ID).Issue))(t); got != state {
				t.Fatalf("the plan is %q, want %q", got, state)
			}
			must(e.CloseDuplicate(ctx, bot, is.ID, "duplicates", original.ID))(t)
			if e.load(is.ID).ResolvedAt == nil {
				t.Errorf("with a plan %s the duplicate is still open", state)
			}
		}
	})
}

// Whom the switch does not hold back.
func TestPlanNotNeeded(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		one, two := e.agent(e.owner, "One"), e.agent(e.owner, "Two")
		task := e.p.kind("Task")
		done := IssueInput{StatusID: ptr(e.p.status("Done"))}
		running, person, merged, passed := e.issue("Running", IssueInput{}), e.issue("Person", IssueInput{}), e.issue("Merged", IssueInput{}), e.issue("Passed on", IssueInput{})
		for _, is := range []IssueDetail{running, passed} {
			must(e.ClaimIssue(ctx, one, is.ID, ClaimInput{}))(t)
		}
		e.sql(`UPDATE issues SET claimed_at = claimed_at - 1000 WHERE claimed_at IS NOT NULL`)
		e.planFirst(task, true)

		// Work that went on when the switch was turned on, a person, and Kura itself.
		must(e.UpdateIssue(ctx, one, running.ID, done))(t)
		must(e.UpdateIssue(ctx, e.key(e.owner, "", nil), person.ID, done))(t)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			is, acc, err := e.Service.issue(ctx, q, e.owner, merged.ID, canWrite)
			if err != nil {
				return err
			}
			return e.changeIssue(ctx, q, systemActor, acc, &is, done)
		}))
		// Whoever takes it after that needs one.
		must(e.TakeBackAgent(ctx, e.owner, passed.ID))(t)
		must(e.ClaimIssue(ctx, two, passed.ID, ClaimInput{}))(t)
		e.refused(skip(e.UpdateIssue(ctx, two, passed.ID, done)), "plan_needed")
		// Another project is no way around it, and off means off. The refusal says what is held.
		other := e.project("Other", "OTHER")
		must(e.UpdateIssue(ctx, e.owner, passed.ID, IssueInput{Title: ptr("Passed")}))(t)
		for want, err := range map[string]error{
			"The issue cannot go to another project before": skip(e.TransferIssue(ctx, two, passed.ID, TransferInput{ProjectID: other.ID})),
			"The issue cannot get another type before":      skip(e.UpdateIssue(ctx, two, passed.ID, IssueInput{TypeID: ptr(e.p.kind("Bug"))})),
			`The issue cannot go to "Done" before`:          skip(e.UpdateIssue(ctx, two, passed.ID, done)),
			`A new issue cannot go to "Done" before`:        skip(e.CreateIssue(ctx, two, e.p.ID, IssueInput{Title: ptr("New"), StatusID: done.StatusID})),
		} {
			if e.refused(err, "plan_needed"); !strings.HasPrefix(err.Error(), want) {
				t.Errorf("refused with %v, want %s", err, want)
			}
		}
		e.planFirst(task, false)
		must(e.TransferIssue(ctx, two, passed.ID, TransferInput{ProjectID: other.ID}))(t)
	})
}

// An issue that comes into being, or gets the type, where only a plan leads.
func TestPlanNotBypassed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		task, bug, done := e.p.kind("Task"), e.p.kind("Bug"), e.p.status("Done")
		review := must(e.UpdateStatus(ctx, e.owner, e.p.status("In Review"), StatusInput{WaitsForPerson: ptr(true)}))(t).ID
		plain := e.project("Plain", "PLAIN")
		e.planFirst(task, true)

		// Another type, or another project, once it is there.
		for _, status := range []string{review, done} {
			is := must(e.CreateIssue(ctx, bot, e.p.ID, IssueInput{Title: ptr("Bug"), TypeID: &bug, StatusID: &status}))(t)
			e.refused(skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{TypeID: &task})), "plan_needed")
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{TypeID: &task}))(t)
		}
		is := must(e.CreateIssue(ctx, bot, plain.ID, IssueInput{Title: ptr("Finished"), StatusID: ptr(plain.status("Done"))}))(t)
		to := TransferInput{ProjectID: e.p.ID}
		if err := skip(e.TransferIssue(ctx, bot, is.ID, to)); codeOf(err) != "plan_needed" || !strings.HasSuffix(err.Error(), "It is finished, so a person has to do that") {
			t.Errorf("a finished one from another project: %v", err)
		}
		must(e.TransferIssue(ctx, e.owner, is.ID, to))(t)
		is = must(e.CreateIssue(ctx, bot, e.p.ID, IssueInput{Title: ptr("Early"), TypeID: &bug}))(t)
		must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{TypeID: &task}))(t)

		// A copy has no plan.
		from := e.issue("Original", IssueInput{StatusID: &review})
		if got := must(e.DuplicateIssue(ctx, bot, from.ID, nil))(t); got.StatusID != e.p.status("Todo") {
			t.Errorf("the copy of an agent begins in %s", got.StatusID)
		}
		if got := must(e.DuplicateIssue(ctx, e.owner, from.ID, nil))(t); got.StatusID != review {
			t.Errorf("the copy of a person begins in %s", got.StatusID)
		}

		// Rows of a file.
		file := ImportInput{ProjectID: e.p.ID, Data: []byte("title,type,status\nOne,Task,Done\nTwo,Task,In Review\nThree,Task,Todo\nFour,Bug,Done\n")}
		if got := must(e.Import(ctx, bot, e.ws.ID, file))(t); got.Created != 2 || len(got.Failed) != 2 || !strings.Contains(got.Failed[0].Detail, "before a person has approved a plan") {
			t.Errorf("the import of an agent: %+v", got)
		}
		if got := must(e.Import(ctx, e.owner, e.ws.ID, file))(t); got.Created != 4 {
			t.Errorf("the import of a person: %+v", got)
		}
	})
}

// Two people who decide at once, and one who approves what was just stopped.
func TestPlanDecidedTwice(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Work", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		x := e.plan(bot, is.ID)
		results := make(chan error, 2)
		for _, decide := range []func(context.Context, Actor, string, string) (Question, error){e.ApprovePlan, e.SendBackPlan} {
			go func() { results <- skip(decide(ctx, e.owner, x.ID, "So be it")) }()
		}
		first, second := <-results, <-results
		if (first == nil) == (second == nil) || codeOf(first)+codeOf(second) != "wrong_state" {
			t.Errorf("both decisions gave %v and %v", first, second)
		}
		x = e.plan(bot, is.ID)
		e.stop(is.Issue, e.owner)
		e.refused(skip(e.ApprovePlan(ctx, e.owner, x.ID, "")), "stopped")
	})
}

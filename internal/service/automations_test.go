package service

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// rule makes an automation that is on.
func (e *env) rule(a Actor, name string, in AutomationInput) Automation {
	e.t.Helper()
	in.Name, in.Enabled = &name, ptr(true)
	return must(e.CreateAutomation(e.t.Context(), a, e.p.ID, in))(e.t)
}

// work does what waits, and returns the newest run of a rule.
func (e *env) work(r Automation) AutomationRun {
	e.t.Helper()
	e.ok(e.RunAutomations(e.t.Context()))
	runs := must(e.AutomationRuns(e.t.Context(), e.owner, e.p.ID, r.ID, "", 0))(e.t)
	if len(runs) == 0 {
		return AutomationRun{}
	}
	return runs[0]
}

func does(actions ...AutomationAction) *[]AutomationAction { return &actions }

func TestAutomationActsForWhoeverWroteIt(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		member := e.join("Mia Member", "member")
		r := e.rule(member, "Urgent", AutomationInput{
			Trigger:   &AutomationTrigger{On: onIssueChanged, Field: "priority", To: []string{"urgent"}},
			Condition: &map[string]string{"category": "todo"},
			Actions:   does(AutomationAction{Do: doSet, DueInDays: ptr(1)}, AutomationAction{Do: doComment, Text: "{{key}} is urgent now"}),
		})
		is := e.issue("Broken", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("high")}))(t)
		if run := e.work(r); run.ID != "" {
			t.Fatalf("another value started it: %+v", run)
		}
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("urgent")}))(t)
		if run := e.work(r); run.State != "done" || len(run.Steps) != 2 || deref(run.ActorID) != e.owner.UserID {
			t.Fatalf("run: %+v", run)
		}
		comments := must(e.Comments(ctx, e.owner, is.ID, ""))(t)
		if len(comments) != 1 || deref(comments[0].AuthorID) != member.UserID || comments[0].Body != is.Key+" is urgent now" || comments[0].Automation != "Urgent" {
			t.Fatalf("comments: %+v", comments)
		}
		if e.load(is.ID).DueDate == nil {
			t.Error("the due date is missing")
		}
		if n := e.count(`SELECT COUNT(*) FROM automation_events WHERE rule_id = ? AND rule_name = 'Urgent'`, r.ID); n < 2 {
			t.Errorf("%d entries of the history name the rule", n)
		}

		// Whoever changes what it does lends it their own rights, so nobody borrows more.
		editor := e.join("Ed Editor", "member")
		if got := must(e.UpdateAutomation(ctx, editor, e.p.ID, r.ID, AutomationInput{Name: ptr("Very urgent")}))(t); deref(got.RunsAs) != member.UserID {
			t.Error("another name took the rule over")
		}
		if got := must(e.UpdateAutomation(ctx, editor, e.p.ID, r.ID, AutomationInput{MaxPerHour: ptr(5)}))(t); deref(got.RunsAs) != editor.UserID {
			t.Error("the rule still acts for someone who did not write what it does now")
		}

		// Without the right to write it ends, and says so to them.
		must(e.UpdateMember(ctx, e.owner, e.ws.ID, editor.UserID, MemberInput{Role: ptr("viewer")}))(t)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("low")}))(t)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("urgent")}))(t)
		if run := e.work(r); run.State != "skipped" {
			t.Fatalf("it ran for someone who may not write: %+v", run)
		}
		if got := must(e.Automation(ctx, e.owner, e.p.ID, r.ID))(t); got.Enabled || deref(got.OffReason) == "" {
			t.Errorf("it is still on: %+v", got)
		}
		e.refused(skip(e.UpdateAutomation(ctx, editor, e.p.ID, r.ID, AutomationInput{Enabled: ptr(true)})), "forbidden")
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE n.user_id = ? AND ev.kind = 'automation.stopped'`, editor.UserID); n != 1 {
			t.Errorf("%d notices about the end", n)
		}
	})
}

func TestAutomationOfAKeyEndsWithTheKey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		key := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		r := e.rule(key, "By key", AutomationInput{Trigger: &AutomationTrigger{On: onIssueCreated}, Actions: does(AutomationAction{Do: doSet, Priority: "low"})})
		is := e.issue("One", IssueInput{})
		if run := e.work(r); run.State != "done" || e.load(is.ID).Priority != "low" {
			t.Fatalf("run: %+v", run)
		}
		e.ok(e.RevokeAPIKey(ctx, e.owner, key.KeyID))
		is = e.issue("Two", IssueInput{})
		if run := e.work(r); run.State != "skipped" || e.load(is.ID).Priority == "low" {
			t.Fatalf("it went on without the key: %+v", run)
		}

		// A job on words of a stranger cannot leave a rule behind that goes on after it.
		confined := e.agent(e.owner, "Bot")
		confined.JobOutside = true
		e.refused(skip(e.CreateAutomation(ctx, confined, e.p.ID, AutomationInput{Name: ptr("X"), Trigger: &AutomationTrigger{On: onIssueCreated},
			Actions: does(AutomationAction{Do: doComment, Text: "x"})})), "outside_scope")
	})
}

func TestAutomationIsDoneAsAWholeOrNotAtAll(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		// Finishing asks for ticked boxes, and a rule is no way around that.
		e.standards(true)
		e.asks(e.p, DoneBoxes)
		done := e.p.status("Done")
		r := e.rule(e.owner, "Finish", AutomationInput{Trigger: &AutomationTrigger{On: onCommentCreated},
			Actions: does(AutomationAction{Do: doSet, Priority: "high"}, AutomationAction{Do: doSet, StatusID: "Done"})})
		if got := r.Actions[1].StatusID; got != done {
			t.Fatalf("the name of a status became %q", got)
		}
		is := e.issue("Open", IssueInput{Description: ptr("- [ ] Not yet")})
		for i := range ruleFailures {
			must(e.AddComment(ctx, e.owner, is.ID, "", "Go", ""))(t)
			run := e.work(r)
			if run.State != "failed" || !strings.HasPrefix(run.Reason, "Action 2: ") {
				t.Fatalf("run %d: %+v", i, run)
			}
		}
		if got := e.load(is.ID); got.Priority != "none" || got.ResolvedAt != nil {
			t.Errorf("half of it was done: %s, %v", got.Priority, got.ResolvedAt)
		}
		if got := must(e.Automation(ctx, e.owner, e.p.ID, r.ID))(t); got.Enabled || got.OffReason == nil {
			t.Error("it goes on although every run fails")
		}
	})
}

func TestAutomationsDoNotRunInCircles(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		in := AutomationInput{Trigger: &AutomationTrigger{On: onIssueCreated}, Actions: does(AutomationAction{Do: doCreateIssue, Title: "After {{title}}"})}
		quiet := e.rule(e.owner, "Once", in)
		e.issue("One", IssueInput{})
		e.work(quiet)
		if n := e.count(`SELECT COUNT(*) FROM issues`); n != 2 {
			t.Fatalf("%d issues: it started itself", n)
		}
		must(e.UpdateAutomation(t.Context(), e.owner, e.p.ID, quiet.ID, AutomationInput{AfterRules: ptr(true)}))(t)
		e.issue("Two", IssueInput{})
		if run := e.work(quiet); run.State != "skipped" || run.Depth != maxRuleDepth+1 {
			t.Fatalf("the end of the chain: %+v", run)
		}
		if n := e.count(`SELECT COUNT(*) FROM issues`); n != 3+maxRuleDepth {
			t.Errorf("%d issues", n)
		}

		must(e.UpdateAutomation(t.Context(), e.owner, e.p.ID, quiet.ID, AutomationInput{AfterRules: ptr(false), MaxPerHour: ptr(5)}))(t)
		e.issue("Three", IssueInput{})
		e.work(quiet)
		e.issue("Four", IssueInput{})
		e.work(quiet)
		if got := must(e.Automation(t.Context(), e.owner, e.p.ID, quiet.ID))(t); got.Enabled {
			t.Error("more runs within an hour than it may have did not end it")
		}
	})
}

func TestAutomationStartsAnAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		jobs := func(id string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ?`, id, f.bot.UserID)
		}
		start := AutomationInput{Trigger: &AutomationTrigger{On: onIssueCreated}, Actions: does(AutomationAction{Do: doStartAgent, AgentID: f.bot.UserID, Text: "Please look at {{key}}"})}

		// Someone for whom the agent does not work cannot start it by a rule either.
		start.Name = ptr("Foreign")
		e.refused(skip(e.CreateAutomation(ctx, e.join("Mia Member", "member"), e.p.ID, start)), "forbidden")

		// The agent may write a rule that starts itself.
		r := e.rule(f.bot, "Mine", start)
		is := e.issue("Work", IssueInput{})
		if run := e.work(r); run.State != "done" {
			t.Fatalf("run: %+v", run)
		}
		if got := e.load(is.ID); deref(got.AssigneeID) != f.bot.UserID || jobs(is.ID) != 1 {
			t.Fatalf("assignee %v, %d jobs", got.AssigneeID, jobs(is.ID))
		}

		// What that agent changes counts as one deeper, so that rules and agents cannot feed each other.
		key := f.bot
		key.JobID = f.jobID(is.ID)
		found := must(e.CreateIssue(ctx, key, e.p.ID, IssueInput{Title: ptr("Found")}))(t)
		if run := e.work(r); run.Depth != 2 || deref(run.IssueID) != found.ID {
			t.Errorf("a change by the agent that a rule started: %+v", run)
		}

		// A comment of a rule wakes nobody: the starts would not be counted.
		must(e.UpdateAutomation(ctx, e.owner, e.p.ID, r.ID, AutomationInput{Enabled: ptr(false)}))(t)
		e.sql(`DELETE FROM agent_jobs`)
		talk := e.rule(e.owner, "Talk", AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "priority"}, Actions: does(AutomationAction{Do: doComment, Text: "Hello"})})
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("high")}))(t)
		if run := e.work(talk); run.State != "done" || jobs(is.ID) != 0 {
			t.Errorf("a comment of a rule: %+v, %d jobs", run, jobs(is.ID))
		}

		// Work that a person stopped stays stopped, whoever wrote the rule. That is no failure of the rule.
		must(e.UpdateAutomation(ctx, e.owner, e.p.ID, talk.ID, AutomationInput{Actions: does(AutomationAction{Do: doSet, StatusID: "In Progress"})}))(t)
		e.sql(`UPDATE issues SET agent_state = 'stopped' WHERE id = ?`, is.ID)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("low")}))(t)
		if run := e.work(talk); run.State != "skipped" || e.load(is.ID).StatusID == e.p.status("In Progress") {
			t.Errorf("a stopped issue: %+v", run)
		}

		// An agent that begins work has the issue. A rule of an agent does not, or it would start the
		// agent without counting it.
		sly := e.rule(f.bot, "Sly", AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "estimate"},
			Actions: does(AutomationAction{Do: doCreateIssue, Title: "Begun", StatusID: "In Progress"})})
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Estimate: ptr(3.0)}))(t)
		if run := e.work(sly); run.State != "done" || e.load(run.Steps[0].IssueID).AssigneeID != nil || jobs(run.Steps[0].IssueID) != 0 {
			t.Errorf("an issue that a rule of an agent began: %+v", run)
		}

		// Starts cost money, so there is a most for each day.
		r = e.rule(e.owner, "Many", start)
		for range ruleAgentsPerDay + ruleFailures {
			f.now = f.now.Add(2 * time.Minute)
			e.issue("More", IssueInput{})
			e.work(r)
		}
		if n := e.count(`SELECT COUNT(*) FROM automation_runs WHERE rule_id = ? AND agent_issue_id IS NOT NULL`, r.ID); n != ruleAgentsPerDay {
			t.Errorf("%d starts within a day", n)
		}
		if got := must(e.Automation(ctx, e.owner, e.p.ID, r.ID))(t); got.Enabled {
			t.Error("it goes on trying")
		}
	})
}

func TestAutomationsByTheClock(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.sql(`UPDATE users SET time_zone = 'UTC' WHERE id = ?`, e.owner.UserID)
		old := e.issue("Late already", IssueInput{DueDate: ptr("2026-12-20")})
		today := e.issue("Due today", IssueInput{DueDate: ptr("2026-12-25")})
		late := e.rule(e.owner, "Late", AutomationInput{Trigger: &AutomationTrigger{On: onIssueOverdue}, Actions: does(AutomationAction{Do: doSet, Priority: "high"})})
		daily := e.rule(e.owner, "Daily", AutomationInput{Trigger: &AutomationTrigger{On: onSchedule, Every: "1d", Time: "09:00"},
			Condition: &map[string]string{"priority": "high"}, Actions: does(AutomationAction{Do: doComment, Text: "Still open on {{date}}"})})

		tick := func(at time.Time) {
			now = at
			e.ok(e.QueueDueRules(ctx))
			e.ok(e.RunAutomations(ctx))
		}
		tick(now.Add(2 * time.Hour))
		if n := e.count(`SELECT COUNT(*) FROM automation_runs`); n != 0 {
			t.Fatalf("%d runs although nothing matches", n)
		}
		// The server was off for a day: what passed meanwhile is caught up with, once.
		tick(time.Date(2026, 12, 27, 0, 30, 0, 0, time.UTC))
		tick(time.Date(2026, 12, 27, 0, 40, 0, 0, time.UTC))
		if e.load(today.ID).Priority != "high" || e.load(old.ID).Priority != "none" {
			t.Errorf("today's is %s, the old one %s", e.load(today.ID).Priority, e.load(old.ID).Priority)
		}
		if n := e.count(`SELECT COUNT(*) FROM automation_runs WHERE rule_id = ?`, late.ID); n != 1 {
			t.Errorf("%d runs for one overdue issue", n)
		}
		tick(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
		if run := e.work(daily); run.State != "done" || deref(run.IssueID) != today.ID {
			t.Errorf("the daily run: %+v", run)
		}
	})
}

func TestTrialOfAnAutomationChangesNothing(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		for _, p := range []string{"urgent", "low"} {
			is := e.issue("With "+p, IssueInput{})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: &p}))(t)
		}
		in := AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "priority"}, Condition: &map[string]string{"priority": "urgent"},
			Actions: does(AutomationAction{Do: doComment, Text: "x"})}
		got := must(e.TryAutomation(ctx, e.owner, e.p.ID, "", in))(t)
		if got.Matched != 2 || got.Runs != 1 || len(got.Issues) != 1 || got.Issues[0].Title != "With urgent" {
			t.Errorf("trial: %+v", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM comments`) + e.count(`SELECT COUNT(*) FROM automation_rules`) + e.count(`SELECT COUNT(*) FROM automation_runs`); n != 0 {
			t.Errorf("a trial left %d rows", n)
		}
	})
}

// Everything that touches a rule at the same time takes its locks in one order. On
// PostgreSQL another order ends in a deadlock now and then, and a run is lost.
func TestAutomationsSideBySide(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.sql(`UPDATE projects SET agents_run = FALSE WHERE id = ?`, e.p.ID)
		is := e.issue("Busy", IssueInput{})
		in := AutomationInput{Trigger: &AutomationTrigger{On: onCommentCreated}, MaxPerHour: ptr(maxRunsPerHour),
			Actions: does(AutomationAction{Do: doSet, StatusID: "In Progress", DueInDays: ptr(1)}, AutomationAction{Do: doCreateIssue, Title: "Next", Child: true})}
		var failed atomic.Pointer[error]
		note := func(err error) {
			if err != nil && codeOf(err) != "not_found" {
				failed.CompareAndSwap(nil, &err)
			}
		}
		var working sync.WaitGroup
		for worker := range 4 {
			working.Go(func() {
				for i := range 12 {
					switch worker {
					case 0:
						in := in
						in.Name, in.Enabled = ptr("Rule"), ptr(true)
						r, err := e.CreateAutomation(ctx, e.owner, e.p.ID, in)
						note(err)
						for range 3 {
							_, err = e.AddComment(ctx, e.owner, is.ID, "", "Go", "")
							note(err)
						}
						_, err = e.UpdateAutomation(ctx, e.owner, e.p.ID, r.ID, AutomationInput{MaxPerHour: ptr(400 + i)})
						note(err)
						if i > 0 {
							note(e.DeleteAutomation(ctx, e.owner, e.p.ID, r.ID))
						}
					case 1:
						_, err := e.AddComment(ctx, e.owner, is.ID, "", "Go", "")
						note(err)
					default:
						note(e.RunAutomations(ctx))
						_, err := e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Other")})
						note(err)
					}
				}
			})
		}
		working.Wait()
		must(e.AddComment(ctx, e.owner, is.ID, "", "Once more", ""))(t)
		e.ok(e.RunAutomations(ctx))
		if err := failed.Load(); err != nil {
			t.Fatal(*err)
		}
		if n := e.count(`SELECT COUNT(*) FROM automation_runs WHERE state NOT IN ('done', 'skipped') OR attempts > 1`); n != 0 {
			t.Errorf("%d runs were tried again or failed", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM automation_runs WHERE state = 'done'`); n == 0 {
			t.Error("nothing ran")
		}
	})
}

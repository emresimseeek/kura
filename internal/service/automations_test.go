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

		// The key of a connected program is no different.
		bot := e.agent(e.owner, "Program")
		program := e.rule(bot, "By program", AutomationInput{Trigger: &AutomationTrigger{On: onIssueCreated}, Actions: does(AutomationAction{Do: doComment, Text: "x"})})
		e.ok(e.RevokeAPIKey(ctx, e.owner, bot.KeyID))
		e.issue("Three", IssueInput{})
		if run := e.work(program); run.State != "skipped" {
			t.Errorf("the rule of a program went on without its key: %+v", run)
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

// What Kura adds to a change of a rule by itself is the rule's as well.
func TestAutomationDoesNotStartItselfThroughKura(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		loop := e.rule(e.owner, "Loop", AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "start_date"},
			Actions: does(AutomationAction{Do: doCreateIssue, Title: "Next", StatusID: "In Progress"})})
		is := e.issue("One", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("In Progress"))}))(t)
		e.work(loop)
		if n := e.count(`SELECT COUNT(*) FROM issues`); n != 2 {
			t.Errorf("%d issues: the start date of the new one started it again", n)
		}

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ParentDone: ptr(parentFinish)}))(t)
		parent := e.issue("Parent", IssueInput{})
		child := e.issue("Child", IssueInput{ParentID: &parent.ID, TypeID: ptr(e.p.kind("Subtask"))})
		tell := e.rule(e.owner, "Tell", AutomationInput{Trigger: &AutomationTrigger{On: onIssueResolved}, Actions: does(AutomationAction{Do: doComment, Text: "Over"})})
		finish := e.rule(e.owner, "Finish", AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "priority"}, Actions: does(AutomationAction{Do: doSet, StatusID: "Done"})})
		must(e.UpdateIssue(ctx, e.owner, child.ID, IssueInput{Priority: ptr("high")}))(t)
		if run := e.work(finish); run.State != "done" || e.load(parent.ID).ResolvedAt == nil {
			t.Fatalf("the parent is not finished: %+v", run)
		}
		if run := e.work(tell); run.ID != "" {
			t.Errorf("the end of the parent started another rule: %+v", run)
		}
	})
}

// A rule on words of a stranger hands them on with their mark, and a stranger cannot
// switch a rule off.
func TestAutomationOnTextFromOutside(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		accepted := func() IssueDetail {
			is := e.issue("Words of a stranger", IssueInput{})
			e.sql(`INSERT INTO error_issues (issue_id, project_id, source_id, fingerprint, level, count, first_at, last_at) VALUES (?, ?, NULL, ?, 'error', 1, 1, 1)`, is.ID, e.p.ID, is.ID)
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("high")}))(t)
			return is
		}
		in := AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "priority"},
			Actions: does(AutomationAction{Do: doCreateIssue, Title: "Look at {{title}}", AssigneeID: f.bot.UserID})}
		person := e.rule(e.owner, "Hand on", in)
		accepted()
		if run := e.work(person); run.State != "done" || !must(issueFromOutsideSource(ctx, e.DB.Q(), run.Steps[0].IssueID))(t) {
			t.Errorf("the new issue lost the mark: %+v", run)
		}
		agent := e.rule(f.bot, "By itself", in)
		for range ruleFailures {
			accepted()
			if run := e.work(agent); run.State != "skipped" {
				t.Fatalf("an agent handed the words on with nobody asked: %+v", run)
			}
		}
		if !must(e.Automation(ctx, e.owner, e.p.ID, agent.ID))(t).Enabled {
			t.Error("issues of a stranger switched the rule off")
		}
	})
}

func TestReviewsThatAnAutomationStartsCount(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &reviewer.UserID}))(t)
		r := e.rule(f.bot, "To review", AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "priority"}, Actions: does(AutomationAction{Do: doSet, StatusID: "In Review"})})
		for range ruleAgentsPerDay + 2 {
			is := e.issue("Work", IssueInput{})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("high")}))(t)
			if run := e.work(r); run.State != "done" || e.load(is.ID).StatusID != e.p.status("In Review") {
				t.Fatalf("run: %+v", run)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = 'review'`); n != ruleAgentsPerDay {
			t.Errorf("%d reviews within a day", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE kind = 'issue.review_needed'`); n != 2 {
			t.Errorf("a person was asked for %d of the other 2", n)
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

		kept := e.rule(key, "Kept", AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "title"}, Actions: does(AutomationAction{Do: doComment, Text: "x"})})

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
		if n := e.count(`SELECT COUNT(*) FROM automation_starts WHERE rule_id = ?`, r.ID); n != ruleAgentsPerDay {
			t.Errorf("%d starts within a day", n)
		}
		if got := must(e.Automation(ctx, e.owner, e.p.ID, r.ID))(t); got.Enabled {
			t.Error("it goes on trying")
		}

		// The key of a job ends with the job. What the agent wrote with it stays.
		e.ok(e.RevokeAPIKey(ctx, e.owner, key.KeyID))
		must(e.UpdateIssue(ctx, e.owner, found.ID, IssueInput{Title: ptr("Found again")}))(t)
		if run := e.work(kept); run.State != "done" {
			t.Errorf("the rule ended with the job: %+v", run)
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

func TestAutomationTakesAllOverdueIssues(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.sql(`UPDATE users SET time_zone = 'UTC' WHERE id = ?`, e.owner.UserID)
		for range 6 {
			e.issue("Due", IssueInput{DueDate: ptr("2026-12-25")})
		}
		r := e.rule(e.owner, "Late", AutomationInput{Trigger: &AutomationTrigger{On: onIssueOverdue}, MaxPerHour: ptr(2), Actions: does(AutomationAction{Do: doSet, Priority: "high"})})
		now = time.Date(2026, 12, 26, 0, 30, 0, 0, time.UTC)
		for hour, want := range []int{2, 4, 5} {
			e.ok(e.QueueDueRules(ctx))
			e.ok(e.RunAutomations(ctx))
			if n := e.count(`SELECT COUNT(*) FROM issues WHERE priority = 'high'`); n != want {
				t.Fatalf("%d issues after %d hours, want %d", n, hour, want)
			}
			if hour == 1 {
				// One of those that wait is finished meanwhile.
				var id string
				e.ok(e.DB.Q().Get(ctx, &id, `SELECT id FROM issues WHERE priority = 'none' ORDER BY id LIMIT 1`))
				must(e.UpdateIssue(ctx, e.owner, id, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
			}
			now = now.Add(time.Hour)
		}
		if !must(e.Automation(ctx, e.owner, e.p.ID, r.ID))(t).Enabled {
			t.Error("many overdue issues switched it off")
		}
	})
}

// Runs that wait for hours belong to the rule as it was, and a pause loses none.
func TestAutomationsThatWait(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		night := func(day, hour int) {
			now = time.Date(2026, 12, day, hour, 30, 0, 0, time.UTC)
			e.ok(e.QueueDueRules(ctx))
			e.ok(e.RunAutomations(ctx))
		}
		bot := e.agent(e.owner, "Bot")
		e.sql(`UPDATE users SET time_zone = 'UTC'`)
		late := AutomationInput{Trigger: &AutomationTrigger{On: onIssueOverdue}, MaxPerHour: ptr(1), Actions: does(AutomationAction{Do: doSet, Priority: "high"})}
		high := func() int { return e.count(`SELECT COUNT(*) FROM issues WHERE priority = 'high'`) }
		pause := func(since *int) {
			e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, since, bot.UserID)
		}

		r := e.rule(bot, "Late", late)
		e.issue("Due", IssueInput{DueDate: ptr("2026-12-25")})
		pause(ptr(1))
		night(26, 0)
		pause(nil)
		night(27, 0)
		if n := high(); n != 1 {
			t.Fatalf("%d issues: what became overdue during a pause is lost", n)
		}
		for range 3 {
			e.issue("Due", IssueInput{DueDate: ptr("2026-12-27")})
		}
		night(28, 0)
		pause(ptr(1))
		night(28, 2)
		pause(nil)
		night(28, 4)
		if n := high(); n != 3 {
			t.Fatalf("%d issues: the run that began during a pause is lost", n)
		}

		must(e.UpdateAutomation(ctx, bot, e.p.ID, r.ID, AutomationInput{Trigger: &AutomationTrigger{On: onIssueCreated}, Actions: does(AutomationAction{Do: doComment, Text: "Welcome"})}))(t)
		night(28, 6)
		night(28, 8)
		if n := e.count(`SELECT COUNT(*) FROM comments`); n != 0 {
			t.Errorf("%d welcomes on issues that nobody created", n)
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

func TestAutomationCustomFieldTriggerValues(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		makeField := func(name, kind string, options ...string) string {
			in := FieldInput{Name: &name, Type: &kind}
			if len(options) > 0 {
				in.Options = &options
			}
			return must(e.CreateField(ctx, e.owner, e.p.ID, in))(t).ID
		}
		tags := makeField("Tags", "multi_select", "Low", "Critical", "R&D", `say "hi"`)
		team := makeField("Team", "select", "R&D", `say "hi"`, "a<b>c")
		note := makeField("Note", "text")
		docs := makeField("Docs", "url")

		watch := func(name, fieldID string, from, to []string) Automation {
			return e.rule(e.owner, name, AutomationInput{
				Trigger: &AutomationTrigger{On: onIssueChanged, Field: "field:" + fieldID, From: from, To: to},
				Actions: does(AutomationAction{Do: doComment, Text: name}),
			})
		}
		rMultiAddLow := watch("multi-add-low", tags, []string{"none"}, []string{"Low"})
		rMultiStayLow := watch("multi-to-low", tags, nil, []string{"Low"})
		rMultiAddCrit := watch("multi-to-crit", tags, nil, []string{"Critical"})
		rMultiRmLow := watch("multi-rm-low", tags, []string{"Low"}, nil)
		rMultiClearCrit := watch("multi-clear-crit", tags, []string{"Critical"}, []string{"none"})
		rMultiAmp := watch("multi-amp", tags, nil, []string{"R&D"})
		rMultiQuote := watch("multi-quote", tags, nil, []string{`say "hi"`})
		rSelectAmp := watch("select-amp", team, nil, []string{"R&D"})
		rSelectQuote := watch("select-quote", team, nil, []string{`say "hi"`})
		rSelectAngle := watch("select-angle", team, nil, []string{"a<b>c"})
		rText := watch("text-special", note, nil, []string{`R&D "core"`})
		rURL := watch("url-amp", docs, nil, []string{"https://example.com/?a=1&b=2"})

		is := e.issue("Custom values", IssueInput{})
		set := func(fieldID string, value any) {
			t.Helper()
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Fields: map[string]any{fieldID: value}}))(t)
			e.ok(e.RunAutomations(ctx))
		}
		runs := func(r Automation) int {
			return e.count(`SELECT COUNT(*) FROM automation_runs WHERE rule_id = ?`, r.ID)
		}

		set(tags, []any{"Low"})
		set(tags, []any{"Low", "Critical"})
		set(tags, []any{"Critical"})
		set(tags, []any{})
		set(tags, []any{"R&D", `say "hi"`})

		set(team, "R&D")
		set(team, `say "hi"`)
		set(team, "a<b>c")
		set(note, `R&D "core"`)
		set(docs, "https://example.com/?a=1&b=2")

		for _, tc := range []struct {
			name string
			rule Automation
			want int
		}{
			{"multi add from empty", rMultiAddLow, 1},
			{"multi to low ignores unchanged low", rMultiStayLow, 1},
			{"multi to critical ignores unchanged critical", rMultiAddCrit, 1},
			{"multi from low matches removal", rMultiRmLow, 1},
			{"multi clear to none", rMultiClearCrit, 1},
			{"multi option with ampersand", rMultiAmp, 1},
			{"multi option with quote", rMultiQuote, 1},
			{"select option with ampersand", rSelectAmp, 1},
			{"select option with quote", rSelectQuote, 1},
			{"select option with angle brackets", rSelectAngle, 1},
			{"text with ampersand and quote", rText, 1},
			{"url with ampersand", rURL, 1},
		} {
			if got := runs(tc.rule); got != tc.want {
				t.Errorf("%s: got %d runs, want %d", tc.name, got, tc.want)
			}
		}

		for _, r := range []Automation{rMultiAddCrit, rSelectAmp, rSelectQuote} {
			got := must(e.TryAutomation(ctx, e.owner, e.p.ID, r.ID, AutomationInput{}))(t)
			if got.Runs != 1 {
				t.Errorf("trial %s: got %d runs, want 1", r.Name, got.Runs)
			}
		}
	})
}

func TestAutomationRefusalsKeepCaseAndFieldHint(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		field := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Story Points"), Type: ptr("number")}))(t)
		sev := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Severity"), Type: ptr("select"), Options: &[]string{"Low", "High"}}))(t)
		e.agent(e.owner, "Helper")
		checkInvalid := func(in AutomationInput, want ...string) {
			t.Helper()
			in.Name = ptr("Check")
			_, err := e.CreateAutomation(ctx, e.owner, e.p.ID, in)
			e.refused(err, "invalid")
			msg := err.Error()
			for _, part := range want {
				if !strings.Contains(msg, part) {
					t.Errorf("got %q, want %q", msg, part)
				}
			}
		}
		comment := does(AutomationAction{Do: doComment, Text: "x"})
		checkInvalid(AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "bogus"}, Actions: comment},
			"field:ID", "field:NAME")
		checkInvalid(AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "field:Nope"}, Actions: comment},
			"There are: Severity, Story Points")
		checkInvalid(AutomationInput{Trigger: &AutomationTrigger{On: onIssueChanged, Field: "status_id", To: []string{"Nonexistent"}}, Actions: comment},
			"There are: Backlog, Done, In Progress, In Review, Todo")
		_, err := e.CreateAutomation(ctx, e.owner, e.p.ID, AutomationInput{
			Name:    ptr("Bad person"),
			Trigger: &AutomationTrigger{On: onIssueChanged, Field: "assignee_id", To: []string{"Nobody"}},
			Actions: comment,
		})
		e.refused(err, "invalid")
		wantAgent := "Helper · " + e.owner.Name
		if msg := err.Error(); !strings.Contains(msg, wantAgent) || strings.Contains(msg, ", helper") {
			t.Errorf("person refusal = %q, want %q without lowercased duplicate", msg, wantAgent)
		}
		byName := must(e.CreateAutomation(ctx, e.owner, e.p.ID, AutomationInput{
			Name:    ptr("By custom name"),
			Trigger: &AutomationTrigger{On: onIssueChanged, Field: "field:story points"},
			Actions: comment,
		}))(t)
		byID := must(e.CreateAutomation(ctx, e.owner, e.p.ID, AutomationInput{
			Name:    ptr("By custom ID"),
			Trigger: &AutomationTrigger{On: onIssueChanged, Field: "field:" + field.ID},
			Actions: comment,
		}))(t)
		if byName.Trigger.Field != "field:"+field.ID || byID.Trigger.Field != "field:"+field.ID {
			t.Errorf("fields resolved to %q and %q, want field:%s", byName.Trigger.Field, byID.Trigger.Field, field.ID)
		}

		// Condition keys resolve custom field names to IDs across all four prefixes.
		condIn := AutomationInput{
			Name:    ptr("By condition field names"),
			Trigger: &AutomationTrigger{On: onIssueChanged, Field: "priority"},
			Condition: &map[string]string{
				"field.severity":          "High",
				"field_from.Story Points": "1",
				"field_to.story points":   "10",
				"field_empty.Severity":    "false",
			},
			Actions: comment,
		}
		condRule := must(e.CreateAutomation(ctx, e.owner, e.p.ID, condIn))(t)
		for key, want := range map[string]string{
			"field." + sev.ID:        "High",
			"field_from." + field.ID: "1",
			"field_to." + field.ID:   "10",
			"field_empty." + sev.ID:  "false",
		} {
			if got := condRule.Condition[key]; got != want {
				t.Errorf("condition[%q] = %q, want %q (all: %v)", key, got, want, condRule.Condition)
			}
		}
		updated := must(e.UpdateAutomation(ctx, e.owner, e.p.ID, byID.ID, AutomationInput{
			Condition: &map[string]string{"field.severity": "High"},
		}))(t)
		if got := updated.Condition["field."+sev.ID]; got != "High" || len(updated.Condition) != 1 {
			t.Errorf("updated condition = %v, want field.%s=High", updated.Condition, sev.ID)
		}
		checkInvalid(AutomationInput{
			Trigger:   &AutomationTrigger{On: onIssueCreated},
			Condition: &map[string]string{"field.Nope": "High"},
			Actions:   comment,
		}, "There are: Severity, Story Points")
		checkInvalid(AutomationInput{
			Trigger:   &AutomationTrigger{On: onIssueCreated},
			Condition: &map[string]string{"field.Severity": "High", "field.severity": "Low"},
			Actions:   comment,
		}, "Use either", "not both")
		checkInvalid(AutomationInput{
			Trigger:   &AutomationTrigger{On: onIssueCreated},
			Condition: &map[string]string{"field.Severity": "High", "field." + sev.ID: "Low"},
			Actions:   comment,
		}, "Use either", "not both")

		for _, opt := range []string{"High", "Low"} {
			is := e.issue("Sev "+opt, IssueInput{Fields: map[string]any{sev.ID: opt}})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("high")}))(t)
		}
		trial := must(e.TryAutomation(ctx, e.owner, e.p.ID, "", AutomationInput{
			Trigger:   &AutomationTrigger{On: onIssueChanged, Field: "priority"},
			Condition: &map[string]string{"field.severity": "High"},
			Actions:   comment,
		}))(t)
		if trial.Matched != 2 || trial.Runs != 1 || len(trial.Issues) != 1 || trial.Issues[0].Title != "Sev High" {
			t.Errorf("trial with field name condition = %+v", trial)
		}

		// Empty link issue_id is invalid; an unknown given issue stays not_found.
		for _, empty := range []string{"", "   "} {
			checkInvalid(AutomationInput{
				Trigger: &AutomationTrigger{On: onIssueCreated},
				Actions: does(AutomationAction{Do: doLink, Kind: "blocks", IssueID: empty}),
			}, "Action 1:", "link needs issue_id")
		}
		_, err = e.CreateAutomation(ctx, e.owner, e.p.ID, AutomationInput{
			Name:    ptr("Missing target"),
			Trigger: &AutomationTrigger{On: onIssueCreated},
			Actions: does(AutomationAction{Do: doLink, Kind: "blocks", IssueID: "NOVA-999"}),
		})
		e.refused(err, "not_found")
	})
}

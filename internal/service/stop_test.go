package service

import (
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

// stop stops the agent of an issue.
func (e *env) stop(is Issue, by Actor) {
	e.t.Helper()
	if got := must(e.StopAgent(e.t.Context(), by, is.ID))(e.t); deref(got.AgentState) != agentStopped || deref(got.AssigneeID) != deref(is.AssigneeID) && is.AssigneeID != nil {
		e.t.Fatalf("stopped it is %+v", got)
	}
}

// Who may stop an agent on an issue, and when.
func TestStop(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia, viewer := e.join("Mia Member", "member"), e.join("Vera Viewer", "viewer")
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Work", IssueInput{})
		e.refused(skip(e.StopAgent(ctx, mia, is.ID)), "wrong_state")
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		x := e.ask(bot, is.ID)
		e.refused(skip(e.StopAgent(ctx, viewer, is.ID)), "forbidden")
		e.refused(skip(e.StopAgent(ctx, bot, is.ID)), "forbidden")
		e.refused(skip(e.StopAgent(ctx, e.key(e.owner, "", nil), is.ID)), "session_required")
		e.stop(is.Issue, mia)
		e.refused(skip(e.StopAgent(ctx, mia, is.ID)), "wrong_state")
		// Whoever answers at the same moment and comes second.
		e.refused(skip(e.AnswerQuestion(ctx, e.owner, x.ID, "SQLite")), "stopped")
		if q := e.load(is.ID).Question; q.State != "closed" {
			t.Errorf("the question is %s", q.State)
		}

		// Start again asks for a new session, also without a webhook.
		got := must(e.ResendAgent(ctx, mia, is.ID))(t)
		if deref(got.AgentState) != agentQueued || deref(got.AssigneeID) != bot.UserID || e.load(is.ID).Stop != nil {
			t.Errorf("started again it is %+v", got)
		}
		if c := must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t); c.AlreadyHeld != nil || deref(c.Issue.AgentState) != agentWorking {
			t.Errorf("claimed again it is %s, held %+v", deref(c.Issue.AgentState), c.AlreadyHeld)
		}

		// Neither a merge nor a person who finishes it is held back.
		e.stop(is.Issue, mia)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		if got := e.state(is.ID); got != "" {
			t.Errorf("finished, the agent is %s", got)
		}
		e.refused(skip(e.StopAgent(ctx, mia, is.ID)), "wrong_state")

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
		w := must(e.CreateIssue(ctx, mia, e.p.ID, IssueInput{Title: ptr("Ask first"), AssigneeID: &bot.UserID}))(t)
		e.refused(skip(e.StopAgent(ctx, mia, w.ID)), "wrong_state")
	})
}

func TestStopOpenJobOnFinishedIssue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Lead", worksForOwner)
		worker1 := e.runnerAgent(e.owner, "Worker One")
		worker2 := e.runnerAgent(e.owner, "Worker Two")
		otherOwner := e.join("Other Owner", "member")
		outsider := e.runnerAgent(otherOwner, "Outsider")
		for _, ag := range []Actor{worker1, worker2} {
			must(e.SetAgentSetup(ctx, e.owner, ag.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 1, Enabled: true,
			}))(t)
		}
		nLead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker One", AgentID: worker1.UserID, ParentID: &nLead.ID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker Two", AgentID: worker2.UserID, ParentID: &nLead.ID}))(t)

		leadKey := Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-lead", Via: "mcp", AgentID: f.bot.UserID, Scopes: []string{ScopeRead, ScopeWrite}}
		worker1Key := Actor{UserID: worker1.UserID, Kind: "agent", KeyID: "k-w1", Via: "mcp", AgentID: worker1.UserID, Scopes: []string{ScopeRead, ScopeWrite}}
		worker2Key := Actor{UserID: worker2.UserID, Kind: "agent", KeyID: "k-w2", Via: "mcp", AgentID: worker2.UserID, Scopes: []string{ScopeRead, ScopeWrite}}

		addJob := func(issueID, agentID, state, reason string) string {
			t.Helper()
			id := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, NULL, 'codex', ?, ?, 0, '', 1)`, id, agentID, issueID, e.p.ID, reason, state)
			return id
		}
		jobState := func(id string) string {
			t.Helper()
			var st string
			e.ok(e.DB.Q().Get(ctx, &st, `SELECT state FROM agent_jobs WHERE id = ?`, id))
			return st
		}

		// Finished issue assigned to someone else, with an open job of worker1.
		doneStatus := e.p.status("Done")
		done := e.issue("Finished task", IssueInput{StatusID: &doneStatus, AssigneeID: &worker2.UserID})
		jW1 := addJob(done.ID, worker1.UserID, jobQueued, "assigned")

		e.refused(skip(e.StopAgent(ctx, worker1Key, done.ID)), "forbidden")
		e.refused(skip(e.StopAgent(ctx, worker2Key, done.ID)), "forbidden")
		if got := jobState(jW1); got != jobQueued {
			t.Fatalf("refused stop changed job state to %s", got)
		}
		got := must(e.StopAgent(ctx, leadKey, done.ID))(t)
		if got.StatusID != doneStatus || got.ResolvedAt == nil || deref(got.AssigneeID) != worker2.UserID {
			t.Fatalf("finished issue changed: status=%s resolved=%v assignee=%v", got.StatusID, got.ResolvedAt, got.AssigneeID)
		}
		if st := jobState(jW1); st != jobStopped {
			t.Fatalf("expected job stopped, got %s", st)
		}

		// Only one stoppable job alongside another owner's job: stops the stoppable one silently.
		jW1b := addJob(done.ID, worker1.UserID, jobQueued, "comment")
		jOut := addJob(done.ID, outsider.UserID, jobWaiting, "assigned")
		_, stoppedID, err := e.StopAgentJob(ctx, leadKey, done.ID, "")
		e.ok(err)
		if stoppedID != jW1b || jobState(jW1b) != jobStopped || jobState(jOut) != jobWaiting {
			t.Fatalf("single stoppable job: stoppedID=%s jW1b=%s jOut=%s", stoppedID, jobState(jW1b), jobState(jOut))
		}

		// Multiple stoppable jobs plus another owner's job: ambiguous lists only stoppable ones.
		jW1c := addJob(done.ID, worker1.UserID, jobQueued, "comment")
		jW2 := addJob(done.ID, worker2.UserID, jobRunning, "review")
		_, _, err = e.StopAgentJob(ctx, leadKey, done.ID, "")
		e.refused(err, "ambiguous")
		for _, want := range []string{jW1c, jW2, "Worker One", "Worker Two"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("ambiguous error %q missing %q", err.Error(), want)
			}
		}
		if strings.Contains(err.Error(), jOut) || strings.Contains(err.Error(), "Outsider") {
			t.Errorf("ambiguous error leaked non-stoppable job: %q", err.Error())
		}
		e.refused(skip3(e.StopAgentJob(ctx, leadKey, done.ID, jOut)), "forbidden")
		otherIssue := e.issue("Other", IssueInput{})
		e.refused(skip3(e.StopAgentJob(ctx, leadKey, otherIssue.ID, jW2)), "not_found")
		if jobState(jW2) != jobRunning || jobState(jOut) != jobWaiting {
			t.Fatalf("refused job_id stops changed states: jW2=%s jOut=%s", jobState(jW2), jobState(jOut))
		}

		got, stoppedID, err = e.StopAgentJob(ctx, leadKey, done.ID, jW2)
		e.ok(err)
		if stoppedID != jW2 || jobState(jW2) != jobStopped || jobState(jW1c) != jobQueued || jobState(jOut) != jobWaiting {
			t.Fatalf("picked job stop: stoppedID=%s jW2=%s jW1c=%s jOut=%s", stoppedID, jobState(jW2), jobState(jW1c), jobState(jOut))
		}
		if got.StatusID != doneStatus || got.ResolvedAt == nil || deref(got.AssigneeID) != worker2.UserID {
			t.Fatalf("finished issue changed after job_id stop: status=%s resolved=%v assignee=%v", got.StatusID, got.ResolvedAt, got.AssigneeID)
		}
		e.refused(skip3(e.StopAgentJob(ctx, leadKey, done.ID, jW2)), "wrong_state")

		// Open issue assigned to a stopped agent still lets another agent's open job be stopped.
		open := e.issue("Open stopped", IssueInput{AssigneeID: &worker1.UserID})
		e.stop(open.Issue, e.owner)
		jW2Open := addJob(open.ID, worker2.UserID, jobQueued, "review")
		got = must(e.StopAgent(ctx, leadKey, open.ID))(t)
		if deref(got.AssigneeID) != worker1.UserID || deref(got.AgentState) != agentStopped || jobState(jW2Open) != jobStopped {
			t.Fatalf("open stopped issue: assignee=%v state=%v job=%s", got.AssigneeID, got.AgentState, jobState(jW2Open))
		}
		e.refused(skip(e.StopAgent(ctx, leadKey, open.ID)), "wrong_state")
	})
}

func skip3[A, B any](_ A, _ B, err error) error { return err }

// Every write to a project goes through the two places that hold back a stopped agent.
func TestWritesOfStoppedAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		elsewhere := e.project("Atlas", "ATL")
		f := e.fixture()
		bot := e.agent(e.owner, "Bot")
		all := e.key(e.owner, bot.UserID, []string{"read", "write", "delete"})
		must(e.Sign(ctx, all, Client{Name: "codex-mcp-client"}))(t)
		named := must(e.Sign(ctx, all, Client{Name: "opencode"}))(t)
		must(e.ClaimIssue(ctx, all, f.issue.ID, ClaimInput{}))(t)
		e.stop(f.issue.Issue, e.owner)

		// Those of ignore409 hide a conflict and MoveAll has it in its answer, so the history
		// has to tell. No other may.
		hides := []string{"MoveAll", "ClaimIssue", "ClaimNext", "AskQuestion", "TakeBackAgent", "ShipRelease"}
		tries := func(who string, a Actor, ops []operation) {
			t.Helper()
			for _, op := range ops {
				before := e.count(`SELECT COUNT(*) FROM events`)
				err := op.run(ctx, a)
				if op.need == canRead && op.person {
					// Such as a reminder, which changes nothing for anybody else.
					e.refused(err, "session_required")
				} else if op.need == canRead {
					e.ok(err)
				} else if codeOf(err) != "stopped" && (err != nil || !slices.Contains(hides, op.name)) || e.count(`SELECT COUNT(*) FROM events`) != before {
					t.Errorf("%s: %s answered %v", who, op.name, err)
				}
			}
		}
		ops := slices.DeleteFunc(e.operations(f, elsewhere), func(op operation) bool { return op.need == canManage })
		paused, pausedName := all, named
		paused.paused, pausedName.paused = true, true
		tries("all its work stopped", paused, ops)
		tries("all its work stopped, another program", pausedName, ops)
		onIssue := []string{"UpdateIssue", "MoveIssue", "ClaimIssue", "AskQuestion", "TakeBackAgent", "LinkIssue", "AddIssueURL", "UpdateIssueURL", "AddTime",
			"StartTimer", "AddComment", "AddFile", "LinkPageIssue", "DeleteIssueURL", "UnlinkIssues", "DeleteFile", "DeleteIssue", "SetReleaseIssues", "MoveAll"}
		ops = slices.DeleteFunc(ops, func(op operation) bool { return !slices.Contains(onIssue, op.name) })
		tries("stopped on the issue", all, ops)
		tries("stopped on the issue, another program", named, ops)
	})
}

// What an agent does to another issue, a sprint or a release changes nothing on an issue
// on which it is stopped.
func TestStoppedOnOneOfThem(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		elsewhere := e.project("Atlas", "ATL")
		bot := e.agent(e.owner, "Bot")
		all := e.key(e.owner, bot.UserID, []string{"read", "write", "delete"})
		sprint := must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr("One")}))(t).ID
		must(e.StartSprint(ctx, e.owner, sprint, ptr(day(0)), ptr(day(7))))(t)
		release := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.0")}))(t).ID
		parent, other := e.issue("Parent", IssueInput{}), e.issue("Other", IssueInput{})
		sub := e.issue("Sub", IssueInput{ParentID: &parent.ID, TypeID: ptr(e.p.kind("Subtask")), ReleaseIDs: &[]string{release}})
		e.sql(`UPDATE issues SET sprint_id = ? WHERE id = ?`, sprint, sub.ID)
		must(e.ClaimIssue(ctx, bot, sub.ID, ClaimInput{}))(t)
		e.stop(sub.Issue, e.owner)

		tries := func(a Actor) map[string]error {
			return map[string]error{
				"moving its parent":     skip(e.TransferIssue(ctx, a, parent.ID, TransferInput{ProjectID: elsewhere.ID})),
				"a link to it":          skip(e.LinkIssue(ctx, a, other.ID, "blocks", sub.ID)),
				"a duplicate of it":     skip(e.CloseDuplicate(ctx, a, other.ID, "duplicates", sub.ID)),
				"closing the sprint":    skip(e.CloseSprint(ctx, a, sprint, "")),
				"deleting the sprint":   e.DeleteSprint(ctx, a, sprint),
				"releasing":             skip(e.ShipRelease(ctx, a, release, "none")),
				"deleting the release":  e.DeleteRelease(ctx, a, release),
				"deleting its parent":   e.DeleteIssue(ctx, a, parent.ID, false),
				"a plan that waits for": skip(e.CreateIssuePlan(ctx, a, e.p.ID, IssuePlanInput{Issue: IssueInput{Title: ptr("Main")}, Plan: []PlannedIssue{entry("One", PlannedIssue{BlockedBy: []string{sub.Key}})}})),
			}
		}
		for what, err := range tries(all) {
			want := "stopped"
			if what == "a plan that waits for" {
				want = "invalid" // With all else that is wrong.
			}
			if codeOf(err) != want {
				t.Errorf("%s is answered with %v", what, err)
			}
		}
		if got := e.load(sub.ID); got.ProjectID != e.p.ID || deref(got.SprintID) != sprint || len(got.ReleaseIDs) != 1 || len(got.Links) != 0 || got.DeletedAt != nil {
			t.Errorf("the issue is %+v", got)
		}
		// A person takes it along, stop and all.
		must(e.TransferIssue(ctx, e.owner, parent.ID, TransferInput{ProjectID: elsewhere.ID}))(t)
		if got := e.load(sub.ID); got.ProjectID != elsewhere.ID || deref(got.AgentState) != agentStopped {
			t.Errorf("moved by a person the issue is %+v", got.Issue)
		}
	})
}

func TestPauseAndResume(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		admin := e.join("Ada Admin", "admin")
		bot := e.agent(e.owner, "Bot")
		general, _ := e.hook(nowhere, "", "", "agent.assigned", "agent.stopped")
		own, _ := e.hook(nowhere, "", bot.UserID, "agent.assigned", "agent.stopped", "comment.created", "mentioned")
		one, two := e.issue("One", IssueInput{AssigneeID: &bot.UserID}), e.issue("Two", IssueInput{})
		must(e.ClaimIssue(ctx, bot, two.ID, ClaimInput{}))(t)
		must(e.AddComment(ctx, e.owner, two.ID, "", "Go on", ""))(t)
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Page"}))(t)
		must(e.AddComment(ctx, e.owner, "", page.ID, "[@Bot](/u/"+bot.UserID+")", ""))(t)

		// Not somebody who only manages the workspace, not with a key, and nobody themselves.
		e.refused(skip(e.PauseAgent(ctx, admin, bot.UserID)), "not_found")
		e.refused(skip(e.PauseAgent(ctx, e.key(e.owner, "", nil), bot.UserID)), "session_required")
		e.refused(skip(e.PauseAgent(ctx, e.owner, e.owner.UserID)), "not_found")
		e.refused(skip(e.ResumeAgent(ctx, admin, bot.UserID, true)), "not_found")

		got := must(e.PauseAgent(ctx, e.owner, bot.UserID))(t)
		if got.Issues != 2 || got.PausedAt == nil || e.state(one.ID) != agentStopped || e.state(two.ID) != agentStopped {
			t.Errorf("paused: %+v, %s and %s", got, e.state(one.ID), e.state(two.ID))
		}
		// Nothing is left that would start it.
		for _, hook := range []string{own, general} {
			if got := kinds(e.queued(hook)); got != "agent.stopped agent.stopped" {
				t.Errorf("the stop left %q", got)
			}
		}
		must(e.AddComment(ctx, e.owner, two.ID, "", "Hello [@Bot](/u/"+bot.UserID+")", ""))(t)
		must(e.AddComment(ctx, e.owner, "", page.ID, "[@Bot](/u/"+bot.UserID+") again", ""))(t)
		three := e.issue("Three", IssueInput{AssigneeID: &bot.UserID})
		if d := e.load(three.ID); deref(d.AgentState) != agentStopped || d.Stop == nil || deref(d.Stop.By) != e.owner.UserID {
			t.Errorf("what it is given is %s, stopped %+v", deref(d.AgentState), d.Stop)
		}
		// A call that was let in just before.
		four := e.issue("Four", IssueInput{})
		must(e.ClaimIssue(ctx, bot, four.ID, ClaimInput{}))(t)
		if got := e.state(four.ID); got != agentStopped {
			t.Errorf("what it takes meanwhile is %s", got)
		}
		if got := kinds(e.queued(own)) + kinds(e.queued(general)); got != "" {
			t.Errorf("while its work is stopped it hears %q", got)
		}
		e.refused(skip(e.ResendAgent(ctx, e.owner, one.ID)), "agent_paused")
		if again := must(e.PauseAgent(ctx, e.owner, bot.UserID))(t); again.Issues != 0 || again.PausedAt == nil || *again.PausedAt != *got.PausedAt {
			t.Errorf("stopped once more: %+v, before %+v", again, got)
		}

		if got := must(e.ResumeAgent(ctx, e.owner, bot.UserID, false))(t); got.Issues != 0 || got.PausedAt != nil || e.state(one.ID) != agentStopped {
			t.Errorf("may work again: %+v, %s", got, e.state(one.ID))
		}
		must(e.ResendAgent(ctx, e.owner, one.ID))(t)
		if got := must(e.ResumeAgent(ctx, e.owner, bot.UserID, true))(t); got.Issues != 3 {
			t.Errorf("%d issues were started again", got.Issues)
		}
		if got := kinds(e.queued(own)); got != strings.TrimSpace(strings.Repeat("agent.assigned ", 4)) {
			t.Errorf("started again it hears %q", got)
		}
	})
}

// The owner lets an agent work again while its issues are still being stopped one by one.
func TestResumeWhilePausing(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		is := e.issue("One", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		must(e.setPaused(ctx, e.owner, bot.UserID, true))(t)
		must(e.ResumeAgent(ctx, e.owner, bot.UserID, true))(t)
		if n := must(e.stopAll(ctx, e.owner, bot.UserID))(t); n != 0 || e.state(is.ID) != agentWorking {
			t.Errorf("%d issues were stopped after that, the agent is %s", n, e.state(is.ID))
		}
	})
}

// A stop that could not be sent yet must not reach a session that began after it.
func TestLateStop(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		one, two := e.agent(e.owner, "One"), e.agent(e.owner, "Two")
		hook, _ := e.hook(nowhere, "", one.UserID, "agent.assigned", "agent.stopped")
		is := e.issue("Work", IssueInput{AssigneeID: &one.UserID})
		e.stop(is.Issue, e.owner)
		must(e.ResendAgent(ctx, e.owner, is.ID))(t)
		if got := kinds(e.queued(hook)); got != "agent.assigned" {
			t.Errorf("after stop and start it hears %q", got)
		}
		// Another agent does not take that message away.
		e.stop(is.Issue, e.owner)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &two.UserID}))(t)
		if got := kinds(e.queued(hook)); got != "agent.stopped" {
			t.Errorf("after stop and another assignee it hears %q", got)
		}
	})
}

func TestStoppedAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot, other := e.agent(e.owner, "Bot"), e.agent(e.owner, "Other")
		is, next := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		e.stop(is.Issue, e.owner)
		if stop := e.load(is.ID).Stop; stop == nil || deref(stop.By) != e.owner.UserID || stop.Handover {
			t.Errorf("the stop reads %+v", stop)
		}

		for what, err := range map[string]error{
			"a field":     skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{Title: ptr("New")})),
			"a comment":   skip(e.AddComment(ctx, bot, is.ID, "", "Still here", "")),
			"a question":  skip(e.AskQuestion(ctx, bot, is.ID, QuestionInput{Body: "Why?"})),
			"a claim":     skip(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{})),
			"giving back": skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{AssigneeID: ptr("")})),
			"a note with more": skip(e.UpdateIssue(ctx, bot, is.ID, IssueInput{Handover: &HandoverInput{Done: "Half"},
				StatusID: ptr(e.p.status("Done"))})),
		} {
			if e.refused(err, "stopped"); !strings.Contains(err.Error(), "stopped the work on "+is.Key+". Do not go on") {
				t.Errorf("%s is refused with %v", what, err)
			}
		}
		// The other end of a link and a page are no way around it.
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Page"}))(t)
		linked := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Linked"}))(t)
		e.ok(e.LinkPageIssue(ctx, e.owner, linked.ID, is.ID))
		for _, kind := range []string{"blocks", "blocked_by", "relates", "duplicates", "duplicated_by"} {
			e.refused(skip(e.LinkIssue(ctx, bot, next.ID, kind, is.ID)), "stopped")
		}
		e.refused(skip(e.CloseDuplicate(ctx, bot, next.ID, "duplicates", is.ID)), "stopped")
		e.refused(e.LinkPageIssue(ctx, bot, page.ID, is.ID), "stopped")
		e.refused(e.UnlinkPageIssue(ctx, bot, linked.ID, is.ID), "stopped")
		if d := e.load(is.ID); len(d.Links) != 0 || len(d.Pages) != 1 || d.Pages[0].ID != linked.ID || e.load(next.ID).ResolvedAt != nil {
			t.Errorf("the stopped issue has the links %+v and pages %+v", d.Links, d.Pages)
		}
		e.ok(e.LinkPageIssue(ctx, bot, page.ID, next.ID))

		// Reading goes on, and so does work on another issue.
		must(e.Issue(ctx, bot, is.ID))(t)
		must(e.AddComment(ctx, bot, next.ID, "", "Hello", ""))(t)

		got := must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{Handover: &HandoverInput{Done: "Half"}}))(t)
		if deref(got.AgentState) != agentStopped || got.Stop == nil || !got.Stop.Handover {
			t.Errorf("after the note the issue is %+v, %+v", got.AgentState, got.Stop)
		}

		// Only a person ends it, not the program of one and not another agent. Those were not
		// stopped themselves, so the code is another one.
		script := e.key(e.owner, e.owner.UserID, nil)
		for _, a := range []Actor{other, script} {
			e.refused(skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{AssigneeID: &other.UserID})), "held")
			e.refused(skip(e.UpdateIssue(ctx, a, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))})), "held")
			e.refused(skip(e.TakeBackAgent(ctx, a, is.ID)), "held")
			e.refused(skip(e.CloseDuplicate(ctx, a, is.ID, "duplicates", next.ID)), "held")
		}
		must(e.UpdateIssue(ctx, script, is.ID, IssueInput{Priority: ptr("high")}))(t)
		must(e.TakeBackAgent(ctx, e.owner, is.ID))(t)
		if got := e.load(is.ID); got.AgentState != nil || got.AssigneeID != nil || got.Stop != nil {
			t.Errorf("taken back it is %+v", got.Issue)
		}
	})
}

func TestPausedAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		is, stopped := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{})
		must(e.ClaimIssue(ctx, bot, stopped.ID, ClaimInput{}))(t)
		e.stop(stopped.Issue, e.owner)
		working := bot
		bot.paused = true // As its key says from now on.

		note := IssueInput{Handover: &HandoverInput{Done: "Half"}}
		e.refused(skip(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{})), "stopped")
		e.refused(skip(e.AddComment(ctx, bot, is.ID, "", "Hello", "")), "stopped")
		e.refused(skip(e.CreateIssue(ctx, bot, e.p.ID, IssueInput{Title: ptr("New")})), "stopped")
		e.refused(skip(e.UpdateIssue(ctx, bot, is.ID, note)), "stopped")
		must(e.UpdateIssue(ctx, bot, stopped.ID, note))(t)
		must(e.Issue(ctx, bot, is.ID))(t)
		// What only it sees counts as well.
		own := must(e.CreateFilter(ctx, working, e.ws.ID, FilterInput{Name: ptr("Mine"), Query: &map[string]string{}}))(t)
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Page"}))(t)
		for what, err := range map[string]error{
			"watching an issue": e.SetWatching(ctx, bot, is.ID, "", true),
			"watching a page":   e.SetWatching(ctx, bot, "", page.ID, true),
			"a new filter":      skip(e.CreateFilter(ctx, bot, e.ws.ID, FilterInput{Name: ptr("More"), Query: &map[string]string{}})),
			"a filter":          skip(e.UpdateFilter(ctx, bot, own.ID, FilterInput{Name: ptr("Other")})),
			"a pin":             e.PinFilter(ctx, bot, own.ID, PinInput{}),
		} {
			if codeOf(err) != "stopped" {
				t.Errorf("%s is answered with %v", what, err)
			}
		}
		if got := must(e.Filters(ctx, bot, e.ws.ID))(t); len(got) != 1 {
			t.Errorf("it sees %d filters", len(got))
		}
	})
}

func TestOnlyHandover(t *testing.T) {
	note := &HandoverInput{Done: "Half"}
	for want, in := range map[bool][]IssueInput{
		true:  {{Handover: note}},
		false: {{}, {Title: ptr("New")}, {Handover: note, Title: ptr("New")}, {Handover: note, StatusID: ptr("")}, {Handover: note, LabelIDs: &[]string{}}},
	} {
		for _, in := range in {
			if in.onlyHandover() != want {
				t.Errorf("%+v is only a note: %v", in, !want)
			}
		}
	}
}

func TestActionID(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		is := e.issue("One", IssueInput{})
		for _, tt := range []struct {
			what string
			undo bool
			in   IssueInput
		}{
			{"nothing", false, IssueInput{Priority: ptr(is.Priority)}},
			{"a title", false, IssueInput{Title: ptr("Two")}},
			{"a priority", true, IssueInput{Priority: ptr("high")}},
			{"a status", true, IssueInput{StatusID: ptr(e.p.status("In Progress"))}},
		} {
			ctx := WithAction(t.Context())
			must(e.UpdateIssue(ctx, e.owner, is.ID, tt.in))(t)
			id := ActionID(ctx)
			if (id != "") != tt.undo {
				t.Errorf("after %s the ID is %q", tt.what, id)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE action_id = ?`, id); (n > 0) != tt.undo {
				t.Errorf("after %s %d entries have the ID", tt.what, n)
			}
		}
		// Without a signed-in person, and for a change that failed, there is none.
		must(e.UpdateIssue(t.Context(), e.owner, is.ID, IssueInput{Priority: ptr("low")}))(t)
		ctx := WithAction(t.Context())
		e.refused(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("urgent"), StatusID: ptr("nowhere")})), "invalid")
		if id := ActionID(ctx); id != "" {
			t.Errorf("a change that failed has the ID %s", id)
		}
	})
}

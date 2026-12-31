package service

import (
	"strings"
	"testing"
)

// listed is an issue as the list of a shows it.
func (e *env) listed(a Actor, id string) Issue {
	e.t.Helper()
	for _, is := range must(e.Issues(e.t.Context(), a, e.ws.ID, IssueFilter{}))(e.t).Items {
		if is.ID == id {
			return is
		}
	}
	e.t.Fatal("the issue is not in the list")
	return Issue{}
}

func TestListSaysWhoWorks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		review := e.p.status("In Review")
		must(e.UpdateStatus(ctx, e.owner, review, StatusInput{WaitsForPerson: ptr(true)}))(t)
		viewer, bot := e.join("Vera Viewer", "viewer"), e.agent(e.owner, "Bot")
		is := e.issue("Work", IssueInput{})
		quiet := func(a Actor, when string) {
			t.Helper()
			if got := e.listed(a, is.ID); got.RunStartedAt != nil || got.RunLine != "" {
				t.Errorf("%s: a run since %s, %q", when, toJSON(got.RunStartedAt), got.RunLine)
			}
		}
		quiet(viewer, "before the claim")

		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		run := must(e.UpdateRun(ctx, bot, is.ID, RunInput{Line: ptr("Reading the rules")}))(t)
		for _, got := range []Issue{e.listed(viewer, is.ID), e.listed(bot, is.ID), e.load(is.ID).Issue} {
			if got.RunStartedAt == nil || *got.RunStartedAt != run.StartedAt || got.RunLine != "Reading the rules" || got.WaitsFor != nil {
				t.Errorf("a run since %s, %q, waits for %q", toJSON(got.RunStartedAt), got.RunLine, deref(got.WaitsFor))
			}
		}

		// While it waits for an answer the run goes on.
		x := e.ask(bot, is.ID)
		for _, a := range []Actor{e.owner, viewer, bot} {
			got := e.listed(a, is.ID)
			if deref(got.WaitsFor) != "question" || got.WaitsSince == nil || *got.WaitsSince != x.CreatedAt || got.RunStartedAt == nil {
				t.Errorf("for %s it waits for %q since %s", a.Name, deref(got.WaitsFor), toJSON(got.WaitsSince))
			}
			if got.WaitsForYou != (a.UserID == e.owner.UserID) {
				t.Errorf("it waits for %s: %v", a.Name, got.WaitsForYou)
			}
		}
		must(e.AnswerQuestion(ctx, e.owner, x.ID, "SQLite"))(t)

		must(e.UpdateIssue(ctx, bot, is.ID, IssueInput{StatusID: &review}))(t)
		quiet(viewer, "in review")
		if got := e.listed(viewer, is.ID); deref(got.WaitsFor) != "status" || got.WaitsForYou {
			t.Errorf("in review it waits for %q", deref(got.WaitsFor))
		}
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		quiet(viewer, "when it is done")
		if got := e.listed(e.owner, is.ID); got.WaitsFor != nil {
			t.Errorf("when it is done it waits for %q", *got.WaitsFor)
		}
	})
}

func TestApprovalInTheList(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		mia, bot := e.join("Mia Member", "member"), e.agent(e.owner, "Bot")
		is := e.issue("Work", IssueInput{})
		must(e.ClaimIssue(t.Context(), bot, is.ID, ClaimInput{}))(t)
		e.sql(`UPDATE issues SET agent_state = ? WHERE id = ?`, agentNeedsApproval, is.ID)
		for _, a := range []Actor{e.owner, mia} {
			if got := e.listed(a, is.ID); deref(got.WaitsFor) != "approval" || got.WaitsForYou != (a.UserID == e.owner.UserID) {
				t.Errorf("for %s it waits for %q, for them: %v", a.Name, deref(got.WaitsFor), got.WaitsForYou)
			}
		}
	})
}

func TestEpicOfAnIssue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		of := func(kind, parent string) IssueInput {
			in := IssueInput{TypeID: ptr(e.p.kind(kind))}
			if parent != "" {
				in.ParentID = &parent
			}
			return in
		}
		epic := e.issue("Epic", of("Epic", ""))
		task := e.issue("Task", of("Task", epic.ID))
		below := e.issue("Task below", of("Task", task.ID))
		sub := e.issue("Subtask", of("Subtask", below.ID))
		alone := e.issue("Alone", of("Task", ""))
		for id, want := range map[string]string{epic.ID: "", task.ID: epic.ID, below.ID: epic.ID, sub.ID: epic.ID, alone.ID: ""} {
			if got := e.listed(e.owner, id); deref(got.EpicID) != want {
				t.Errorf("%s is below %q, want %q", got.Title, deref(got.EpicID), want)
			}
		}
		// A filter that leaves the parents out changes nothing.
		only := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{TypeID: []string{e.p.kind("Subtask")}}))(t)
		if len(only.Items) != 1 || deref(only.Items[0].EpicID) != epic.ID {
			t.Errorf("alone in the list the subtask is below %s", toJSON(only.Items))
		}
		e.ok(e.DeleteIssue(ctx, e.owner, epic.ID, false))
		if got := e.listed(e.owner, sub.ID); got.EpicID != nil {
			t.Error("it is below an epic in the trash")
		}
	})
}

func TestPublicIssuesSayNothingOfAgents(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot, is := e.agent(e.owner, "Bot"), e.issue("Work", IssueInput{})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		must(e.UpdateRun(ctx, bot, is.ID, RunInput{Line: ptr("Reading the rules")}))(t)
		e.ask(bot, is.ID)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("public")}))(t)
		got := toJSON(must(e.PublicIssues(ctx, "198.51.100.1", e.p.ID, 0, 0))(t)) + toJSON(must(e.PublicIssue(ctx, "198.51.100.1", e.p.ID, is.ID))(t))
		for _, name := range []string{"run_", "waits_", "epic_id", "agent_", "Reading the rules"} {
			if strings.Contains(got, name) {
				t.Errorf("visitors can read %s", name)
			}
		}
	})
}

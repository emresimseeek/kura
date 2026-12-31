package service

import "testing"

func TestAuthorHearsOfACommentNoAgentReadBeforeTheIssueWasFinished(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForMembers)
		mia := e.join("Mia Member", "member")
		done := e.p.status("Done")

		told := func(issueID string, who Actor) int {
			return e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id
				WHERE ev.issue_id = ? AND ev.kind = ? AND n.user_id = ?`, issueID, eventCommentUnread, who.UserID)
		}
		comment := func(who Actor, issueID, body string) {
			must(e.AddComment(ctx, who, issueID, "", body, ""))(t)
		}
		noJobLeft := func(issueID string) {
			t.Helper()
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state IN ('queued', 'running', 'waiting')`, issueID); n != 0 {
				t.Fatalf("expected no job left or started, got %d", n)
			}
			if got := e.load(issueID); got.StatusID != done {
				t.Fatalf("expected the issue to stay finished, got status %s", got.StatusID)
			}
		}

		// The agent finishes the issue before it reads what two people wrote.
		closed := e.issue("Agent closes", IssueInput{AssigneeID: &f.bot.UserID})
		j := f.handoffOne("inst-1")
		comment(e.owner, closed.ID, "Also the second page")
		comment(e.owner, closed.ID, "And the third")
		comment(mia, closed.ID, "One more thing")
		must(e.UpdateIssue(ctx, actorForJob(t, e, f.bot.UserID, j.ID), closed.ID, IssueInput{StatusID: &done}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "done"}))
		if told(closed.ID, e.owner) != 1 || told(closed.ID, mia) != 1 {
			t.Fatalf("expected each author told once, got owner=%d member=%d", told(closed.ID, e.owner), told(closed.ID, mia))
		}
		noJobLeft(closed.ID)

		// A person closes while another one's comment waits for a job of its own; their own stays quiet.
		waiting := e.issue("Person closes", IssueInput{AssigneeID: &f.bot.UserID})
		first := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, first.ID, RunnerEndInput{Attempt: first.Attempt, Outcome: "done"}))
		comment(mia, waiting.ID, "Please check the dates")
		comment(e.owner, waiting.ID, "Or leave it")
		must(e.UpdateIssue(ctx, e.owner, waiting.ID, IssueInput{StatusID: &done}))(t)
		if told(waiting.ID, mia) != 1 || told(waiting.ID, e.owner) != 0 {
			t.Fatalf("expected only the member told, got member=%d owner=%d", told(waiting.ID, mia), told(waiting.ID, e.owner))
		}
		noJobLeft(waiting.ID)

		// What the runner acknowledged was read.
		read := e.issue("Read in time", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		comment(mia, read.ID, "Use the new name")
		out := f.poll("inst-1", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 0)
		if len(out.Inputs) != 1 || len(out.Inputs[0].Items) != 1 {
			t.Fatalf("expected the comment sent to the runner, got %+v", out.Inputs)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, rj.ID, RunnerInputsAck{Attempt: &rj.Attempt, Delivered: []string{out.Inputs[0].Items[0].ID}}))
		must(e.UpdateIssue(ctx, actorForJob(t, e, f.bot.UserID, rj.ID), read.ID, IssueInput{StatusID: &done}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
		if n := told(read.ID, mia); n != 0 {
			t.Fatalf("expected nothing for a comment that was read, got %d", n)
		}

		// Given to somebody else while the first agent still works, which then finishes it.
		other := e.runnerAgent(e.owner, "OtherBot")
		must(e.SetAgentSetup(ctx, e.owner, other.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, MaxMinutes: 60, Enabled: true,
		}))(t)
		moved := e.issue("Reassigned", IssueInput{AssigneeID: &f.bot.UserID})
		mj := f.handoffOne("inst-1")
		comment(mia, moved.ID, "Mind the footer")
		must(e.UpdateIssue(ctx, e.owner, moved.ID, IssueInput{AssigneeID: &other.UserID}))(t)
		must(e.UpdateIssue(ctx, actorForJob(t, e, f.bot.UserID, mj.ID), moved.ID, IssueInput{StatusID: &done}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, mj.ID, RunnerEndInput{Attempt: mj.Attempt, Outcome: "done"}))
		if n := told(moved.ID, mia); n != 1 {
			t.Fatalf("expected the author told once after a reassignment, got %d", n)
		}
		noJobLeft(moved.ID)
	})
}

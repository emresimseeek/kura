package service

import (
	"fmt"
	"strings"
	"testing"
)

func TestFoundIssuesBacklogAndRefusedMoves(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)

		// Default for a new project is backlog.
		np := must(e.CreateProject(ctx, e.owner, e.p.WorkspaceID, ProjectInput{Name: ptr("Found"), Key: ptr("FND")}))(t)
		if np.AgentsFound != foundBacklog {
			t.Fatalf("expected default agents_found=%q, got %q", foundBacklog, np.AgentsFound)
		}
		if len(foundRulesPrompt) > 900 {
			t.Fatalf("foundRulesPrompt is %d bytes, limit is 900", len(foundRulesPrompt))
		}

		// Find backlog, todo, and done status IDs plus subtask type ID.
		var backlogID, todoID, doneID, subtaskTypeID string
		e.ok(e.DB.Q().Get(ctx, &backlogID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'backlog' ORDER BY rank LIMIT 1`, e.p.ID))
		e.ok(e.DB.Q().Get(ctx, &todoID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'todo' ORDER BY rank LIMIT 1`, e.p.ID))
		e.ok(e.DB.Q().Get(ctx, &doneID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank LIMIT 1`, e.p.ID))
		e.ok(e.DB.Q().Get(ctx, &subtaskTypeID, `SELECT id FROM issue_types WHERE project_id = ? AND level = 'subtask' ORDER BY rank LIMIT 1`, e.p.ID))

		own, rj, jobKey := f.startJob("Main work", IssueInput{})
		if !strings.Contains(rj.Prompt, "Fault caused by your own change") || !strings.Contains(rj.Prompt, "blocked_by") {
			t.Fatalf("expected found-issue rules in job prompt: %s", rj.Prompt)
		}

		// Unrelated issue without status lands in backlog.
		found := must(e.CreateIssue(ctx, jobKey, e.p.ID, IssueInput{Title: ptr("Unrelated bug")}))(t)
		if found.StatusID != backlogID {
			t.Fatalf("expected found issue in backlog %s, got %s", backlogID, found.StatusID)
		}

		// Creating an unrelated issue directly assigned to an agent is refused (403).
		e.refused(skip(e.CreateIssue(ctx, jobKey, e.p.ID, IssueInput{Title: ptr("Assigned bug"), AssigneeID: &f.bot.UserID})), "forbidden")

		// Moving or assigning the self-created found issue out of backlog is refused (403).
		e.refused(skip(e.UpdateIssue(ctx, jobKey, found.ID, IssueInput{StatusID: &todoID})), "forbidden")
		e.refused(skip(e.MoveIssue(ctx, jobKey, found.ID, MoveInput{StatusID: &todoID})), "forbidden")
		e.refused(skip(e.UpdateIssue(ctx, jobKey, found.ID, IssueInput{AssigneeID: &f.bot.UserID})), "forbidden")

		// Sub-issue of the job's own issue is always planned (lands in todo).
		sub := must(e.CreateIssue(ctx, jobKey, e.p.ID, IssueInput{Title: ptr("Split step"), TypeID: &subtaskTypeID, ParentID: &own.ID}))(t)
		if sub.StatusID != todoID {
			t.Fatalf("expected sub-issue in todo %s, got %s", todoID, sub.StatusID)
		}

		// Top team agent in a talk may create planned issues and assign them to agents.
		lead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		worker := e.runnerAgent(e.owner, "WorkerBot")
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: worker.UserID, ParentID: &lead.ID}))(t)
		talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "plan sprint"))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
		talkPoll := f.poll("inst-talk", nil, 1)
		if len(talkPoll.Jobs) != 1 || talkJob.ID == "" {
			t.Fatalf("expected talk job handed out, got %+v", talkPoll.Jobs)
		}
		talkKey := must(f.KeyActor(ctx, talkPoll.Jobs[0].Key, "mcp", ""))(t)
		delegated := must(e.CreateIssue(ctx, talkKey, e.p.ID, IssueInput{Title: ptr("Delegated task"), AssigneeID: &worker.UserID}))(t)
		if delegated.StatusID != todoID || deref(delegated.AssigneeID) != worker.UserID {
			t.Fatalf("expected top team agent in talk to create planned assigned issue, got status=%s assignee=%s", delegated.StatusID, deref(delegated.AssigneeID))
		}
		_ = doneID
	})
}

func TestFoundIssuesTodoQueueOrder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsFound: ptr(foundTodo)}))(t)

		var todoID string
		e.ok(e.DB.Q().Get(ctx, &todoID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'todo' ORDER BY rank LIMIT 1`, e.p.ID))

		_, rj, jobKey := f.startJob("Main work", IssueInput{})

		// With agents_found=todo, an unrelated issue is planned, assigned to the same agent, and queued as "found".
		found := must(e.CreateIssue(ctx, jobKey, e.p.ID, IssueInput{Title: ptr("Found urgent bug"), Priority: ptr("urgent")}))(t)
		if found.StatusID != todoID || deref(found.AssigneeID) != f.bot.UserID {
			t.Fatalf("expected found issue in todo assigned to %s, got status=%s assignee=%s", f.bot.UserID, found.StatusID, deref(found.AssigneeID))
		}
		foundJobs := must(e.IssueJobs(ctx, e.owner, found.ID))(t)
		if len(foundJobs) != 1 || foundJobs[0].State != jobQueued || foundJobs[0].Reason != "found" {
			t.Fatalf("expected queued found job, got %+v", foundJobs)
		}

		// A person-assigned low-priority issue must be handed out before the urgent found issue.
		humanIssue := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Human task"), Priority: ptr("low"), AssigneeID: &f.bot.UserID}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
		nextPoll := f.poll("inst-order", nil, 1)
		if len(nextPoll.Jobs) != 1 || nextPoll.Jobs[0].Issue.ID != humanIssue.ID {
			t.Fatalf("expected human-assigned issue %s before found issue %s, got %+v", humanIssue.ID, found.ID, nextPoll.Jobs)
		}
	})
}

func TestFoundIssuesCap(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)

		// Limit of 10 issues per job (plan of 9 + 1 single = 10 total ok; 11th returns 409).
		_, rj, jobKey := f.startJob("Cap work", IssueInput{})
		plan := make([]PlannedIssue, 8)
		for i := range plan {
			plan[i] = PlannedIssue{IssueInput: IssueInput{Title: ptr(fmt.Sprintf("Plan %d", i))}}
		}
		madePlan := must(e.CreateIssuePlan(ctx, jobKey, e.p.ID, IssuePlanInput{
			Issue: IssueInput{Title: ptr("Plan main")},
			Plan:  plan,
		}))(t)
		if len(madePlan.Issues) != 9 {
			t.Fatalf("expected 9 issues from plan, got %d", len(madePlan.Issues))
		}
		// Idempotent retry of the exact same plan must succeed without counting again.
		again := must(e.CreateIssuePlan(ctx, jobKey, e.p.ID, IssuePlanInput{
			Issue: IssueInput{Title: ptr("Plan main")},
			Plan:  plan,
		}))(t)
		if !again.AlreadyCreated {
			t.Fatalf("expected idempotent plan retry to return already_created")
		}
		// 10th issue allowed.
		must(e.CreateIssue(ctx, jobKey, e.p.ID, IssueInput{Title: ptr("Issue 10")}))(t)
		// 11th issue refused with 409 limit_reached.
		e.refused(skip(e.CreateIssue(ctx, jobKey, e.p.ID, IssueInput{Title: ptr("Issue 11")})), "limit_reached")
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
	})
}

func TestBlockedJobResumesWhenBlockerDone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)

		var doneID string
		e.ok(e.DB.Q().Get(ctx, &doneID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank LIMIT 1`, e.p.ID))

		own, rj, jobKey := f.startJob("Blocked work", IssueInput{})
		blocker := must(e.CreateIssue(ctx, jobKey, e.p.ID, IssueInput{Title: ptr("Large blocker")}))(t)
		must(e.LinkIssue(ctx, jobKey, own.ID, "blocked_by", blocker.ID))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		jobs := must(e.IssueJobs(ctx, e.owner, own.ID))(t)
		if len(jobs) < 2 {
			t.Fatalf("expected follow-up queued resume job while blocked, got %+v", jobs)
		}
		var queued *AgentJob
		for i := range jobs {
			if jobs[i].State == jobQueued {
				queued = &jobs[i]
				break
			}
		}
		if queued == nil || queued.Detail != waitBlocker {
			t.Fatalf("expected queued job waiting on blocker, got %+v", jobs)
		}

		// While blocker is open, runner must not receive the blocked job (check synchronously without waiting).
		inBlocked := RunnerPollInput{Instance: "inst-blocked", Version: "2.2.0", Platform: "darwin/arm64", Free: 1}
		_, seq, replaced, err := f.beginPoll(ctx, f.ra, inBlocked, "{}")
		e.ok(err)
		pBlocked, _, _, err := f.pollStep(ctx, f.ra, seq, replaced, inBlocked, nil)
		e.ok(err)
		if len(pBlocked.Jobs) != 0 {
			t.Fatalf("expected no handed-out job while blocked, got %+v", pBlocked.Jobs)
		}

		// Resolving the blocker clears the wait and hands out the resume job automatically.
		must(e.UpdateIssue(ctx, e.owner, blocker.ID, IssueInput{StatusID: &doneID}))(t)
		pResumed := f.poll("inst-resumed", nil, 1)
		if len(pResumed.Jobs) != 1 || pResumed.Jobs[0].Issue.ID != own.ID || pResumed.Jobs[0].Reason != "resume" {
			t.Fatalf("expected resumed job for %s, got %+v", own.ID, pResumed.Jobs)
		}
	})
}

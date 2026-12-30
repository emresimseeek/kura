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

		// Find backlog and todo status IDs plus subtask type ID.
		var backlogID, todoID, subtaskTypeID string
		e.ok(e.DB.Q().Get(ctx, &backlogID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'backlog' ORDER BY rank LIMIT 1`, e.p.ID))
		e.ok(e.DB.Q().Get(ctx, &todoID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'todo' ORDER BY rank LIMIT 1`, e.p.ID))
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

func TestFailedAndTimedOutBlockedJobResumes(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)

		var doneID string
		e.ok(e.DB.Q().Get(ctx, &doneID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank LIMIT 1`, e.p.ID))

		pollNone := func() {
			t.Helper()
			in := RunnerPollInput{Instance: "inst-1", Version: "2.2.0", Platform: "darwin/arm64", Free: 1}
			_, seq, replaced, err := f.beginPoll(ctx, f.ra, in, "{}")
			e.ok(err)
			p, _, _, err := f.pollStep(ctx, f.ra, seq, replaced, in, nil)
			e.ok(err)
			if len(p.Jobs) != 0 {
				t.Fatalf("expected no handed-out job, got %+v", p.Jobs)
			}
		}
		inNeedsYou := func(issueID string) bool {
			ny := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
			for _, it := range ny.Items {
				if it.Issue.ID == issueID {
					return true
				}
			}
			return false
		}
		linkBlock := func(blockerID, targetID string, at int64) {
			e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`,
				storeID(), blockerID, targetID, at)
		}
		queuedJobID := func(issueID string) string {
			t.Helper()
			var id string
			e.ok(e.DB.Q().Get(ctx, &id, `SELECT id FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, issueID))
			return id
		}

		// 1. Failed job on a blocked issue with an undelivered non-exempt input (outside_job=true)
		// keeps the failed job text, skips lead/person alerts, moves the input, waits while blocked,
		// starts when the blocker finishes, and does not loop if it fails again once unblocked.
		blocker1 := e.issue("Blocker 1", IssueInput{})
		own1, rj1, _ := f.startJob("Failed blocked work", IssueInput{})
		linkBlock(blocker1.ID, own1.ID, f.now.UnixMilli())
		commentInpID := storeID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside_job, created_at) VALUES (?, ?, 'comment', 'Keep this note', TRUE, ?)`,
			commentInpID, rj1.ID, f.now.UnixMilli())

		// Put a lead above the worker so we also verify no lead_stuck row is created.
		lead := e.runnerAgent(e.owner, "LeadBot")
		must(e.SetAgentSetup(ctx, e.owner, lead.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		nLead := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: lead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: f.bot.UserID, ParentID: &nLead.ID}))(t)

		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "failed", Detail: "exit 1"}))
		ended1 := must(e.Job(ctx, e.owner, rj1.ID))(t)
		if ended1.State != jobFailed || ended1.Detail != "exit 1" {
			t.Fatalf("expected failed job keeping exact detail, got state=%q detail=%q", ended1.State, ended1.Detail)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, own1.ID); n != 0 {
			t.Fatalf("expected no agent.job_failed event when resume queued, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ?`, own1.ID, stuckCauseJobFailed); n != 0 {
			t.Fatalf("expected no lead_stuck job_failed when resume queued, got %d", n)
		}
		if inNeedsYou(own1.ID) {
			t.Fatal("expected blocked failed issue with queued resume hidden from NeedsYou")
		}
		var queued1 []AgentJob
		e.ok(e.DB.Q().Select(ctx, &queued1, jobSelect+`WHERE j.issue_id = ? AND j.state = 'queued'`, own1.ID))
		if len(queued1) != 1 || queued1[0].Reason != "resume" || queued1[0].Detail != waitBlocker || queued1[0].IgnoresBlockers || !queued1[0].OutsideIssue {
			t.Fatalf("expected 1 queued outside_issue resume waiting on blocker, got %+v", queued1)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE id = ? AND job_id = ? AND delivered_at IS NULL`, commentInpID, queued1[0].ID); n != 1 {
			t.Fatalf("expected undelivered comment input moved to resume job %s", queued1[0].ID)
		}
		pollNone()

		must(e.UpdateIssue(ctx, e.owner, blocker1.ID, IssueInput{StatusID: &doneID}))(t)
		p1 := f.poll("inst-1", nil, 1)
		if len(p1.Jobs) != 1 || p1.Jobs[0].ID != queued1[0].ID || p1.Jobs[0].Reason != "resume" {
			t.Fatalf("expected resumed job %s, got %+v", queued1[0].ID, p1.Jobs)
		}
		var foundComment bool
		for _, g := range p1.Inputs {
			if g.Job == queued1[0].ID {
				for _, it := range g.Items {
					if it.ID == commentInpID {
						foundComment = true
					}
				}
			}
		}
		if !foundComment {
			t.Fatalf("expected moved comment input %s delivered on resume handoff, got %+v", commentInpID, p1.Inputs)
		}
		// Failing again after the blocker is done queues no new resume and alerts the lead.
		e.ok(e.RunnerEnd(ctx, f.ra, p1.Jobs[0].ID, RunnerEndInput{Attempt: p1.Jobs[0].Attempt, Outcome: "failed", Detail: "still broken"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, own1.ID); n != 0 {
			t.Fatalf("expected no queued resume after unblocked failure, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ?`, own1.ID, stuckCauseJobFailed); n != 1 {
			t.Fatalf("expected lead_stuck job_failed after unblocked failure, got %d", n)
		}

		// 2. Time outcome on a blocked issue queues a waiting resume with default failure text.
		blocker2 := e.issue("Blocker 2", IssueInput{})
		own2, rj2, _ := f.startJob("Timed out blocked work", IssueInput{})
		linkBlock(blocker2.ID, own2.ID, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "time"}))
		ended2 := must(e.Job(ctx, e.owner, rj2.ID))(t)
		if ended2.State != jobFailed || ended2.Detail != "Time limit reached" {
			t.Fatalf("expected failed timeout job with default text, got state=%q detail=%q", ended2.State, ended2.Detail)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ?`, own2.ID, stuckCauseJobFailed); n != 0 {
			t.Fatalf("expected no lead_stuck on blocked timeout, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume' AND detail = ?`, own2.ID, waitBlocker); n != 1 {
			t.Fatalf("expected 1 queued resume waiting on blocker for timeout, got %d", n)
		}
		pollNone()
		must(e.UpdateIssue(ctx, e.owner, blocker2.ID, IssueInput{StatusID: &doneID}))(t)
		p2 := f.poll("inst-1", nil, 1)
		if len(p2.Jobs) != 1 || p2.Jobs[0].Issue.ID != own2.ID || p2.Jobs[0].Reason != "resume" {
			t.Fatalf("expected resumed job for timed out issue %s, got %+v", own2.ID, p2.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, p2.Jobs[0].ID, RunnerEndInput{Attempt: p2.Jobs[0].Attempt, Outcome: "done"}))

		// 3. Delayed non-exempt undelivered input preserves not_before on the queued resume job.
		blocker3 := e.issue("Blocker 3", IssueInput{})
		own3, rj3, _ := f.startJob("Delayed input blocked work", IssueInput{})
		linkBlock(blocker3.ID, own3.ID, f.now.UnixMilli())
		delayedAt := f.now.UnixMilli() + 60_000
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, available_at, created_at) VALUES (?, ?, 'issue_blocked', 'later', ?, ?)`,
			storeID(), rj3.ID, delayedAt, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "failed", Detail: "err"}))
		var nb *int64
		e.ok(e.DB.Q().Get(ctx, &nb, `SELECT not_before FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume'`, own3.ID))
		if nb == nil || *nb != delayedAt {
			t.Fatalf("expected not_before=%d preserved on resume job, got %v", delayedAt, nb)
		}
		must(e.StopJob(ctx, e.owner, queuedJobID(own3.ID)))(t)

		// 4. Child issue failing while blocked skips child_failed wake on parent agent.
		parent := e.issue("Parent", IssueInput{AssigneeID: &lead.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, parent.ID)
		childBlocker := e.issue("Child blocker", IssueInput{})
		child, rjChild, _ := f.startJob("Child blocked", IssueInput{ParentID: &parent.ID})
		linkBlock(childBlocker.ID, child.ID, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rjChild.ID, RunnerEndInput{Attempt: rjChild.Attempt, Outcome: "failed", Detail: "child boom"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = 'child_failed'`); n != 0 {
			t.Fatalf("expected no child_failed input when blocked child resumes, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'resume' AND detail = ?`, child.ID, waitBlocker); n != 1 {
			t.Fatalf("expected queued resume for blocked child, got %d", n)
		}
		must(e.StopJob(ctx, e.owner, queuedJobID(child.ID)))(t)

		// Remove the lead node so subsequent failure assertions check direct agent.job_failed events.
		e.sql(`DELETE FROM team_nodes WHERE project_id = ?`, e.p.ID)

		// 5. Failed blocked job with an undelivered no-blocker input does not queue a resume loop.
		blockerMsg := e.issue("Blocker msg", IssueInput{})
		ownMsg, rjMsg, _ := f.startJob("Blocked with urgent msg", IssueInput{})
		linkBlock(blockerMsg.ID, ownMsg.ID, f.now.UnixMilli())
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES (?, ?, 'message', 'Urgent', ?)`,
			storeID(), rjMsg.ID, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsg.ID, RunnerEndInput{Attempt: rjMsg.Attempt, Outcome: "failed", Detail: "boom"}))
		endedMsg := must(e.Job(ctx, e.owner, rjMsg.ID))(t)
		if endedMsg.State != jobFailed || endedMsg.Detail != "boom; 1 message waiting" {
			t.Fatalf("expected failed job noting waiting message, got state=%q detail=%q", endedMsg.State, endedMsg.Detail)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, ownMsg.ID); n != 0 {
			t.Fatalf("expected no queued resume when undelivered no-blocker input waits, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, ownMsg.ID); n != 1 {
			t.Fatalf("expected 1 agent.job_failed event, got %d", n)
		}

		// 6. Failed job without a blocker queues no resume and records agent.job_failed.
		ownPlain, rjPlain, _ := f.startJob("Unblocked fail", IssueInput{})
		e.ok(e.RunnerEnd(ctx, f.ra, rjPlain.ID, RunnerEndInput{Attempt: rjPlain.Attempt, Outcome: "failed", Detail: "plain err"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, ownPlain.ID); n != 0 {
			t.Fatalf("expected no queued resume without blocker, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, ownPlain.ID); n != 1 {
			t.Fatalf("expected 1 agent.job_failed without blocker, got %d", n)
		}

		// 7. Job stopped by a person on a blocked issue never resumes when the blocker finishes.
		blockerStop := e.issue("Blocker stop", IssueInput{})
		ownStop, rjStop, _ := f.startJob("Stopped blocked work", IssueInput{})
		linkBlock(blockerStop.ID, ownStop.ID, f.now.UnixMilli())
		stoppedJob := must(e.StopJob(ctx, e.owner, rjStop.ID))(t)
		if stoppedJob.State != jobStopped {
			t.Fatalf("expected stopped state, got %q", stoppedJob.State)
		}
		must(e.UpdateIssue(ctx, e.owner, blockerStop.ID, IssueInput{StatusID: &doneID}))(t)
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, ownStop.ID); n != 0 {
			t.Fatalf("expected no queued resume after person stopped job, got %d", n)
		}
		pollNone()

		// 8. Exempt reason (ci) failing on an already-blocked issue queues no resume.
		blockerCI := e.issue("Blocker CI", IssueInput{})
		ownCI := e.issue("CI blocked", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, ownCI.ID)
		linkBlock(blockerCI.ID, ownCI.ID, f.now.UnixMilli()-1000)
		ciJobID := storeID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, handed_at, first_started_at, started_at, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'ci', TRUE, 'running', 1, '', ?, ?, ?, ?)`,
			ciJobID, f.bot.UserID, ownCI.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli(), f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, ciJobID, RunnerEndInput{Attempt: 1, Outcome: "failed", Detail: "ci err"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, ownCI.ID); n != 0 {
			t.Fatalf("expected no queued resume for exempt ci job, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, ownCI.ID); n != 1 {
			t.Fatalf("expected 1 agent.job_failed for exempt ci job, got %d", n)
		}

		// 9. Reassigned issue failing while blocked queues no resume for the previous agent.
		blockerRe := e.issue("Blocker reassign", IssueInput{})
		ownRe, rjRe, _ := f.startJob("Reassigned blocked", IssueInput{})
		linkBlock(blockerRe.ID, ownRe.ID, f.now.UnixMilli())
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, e.owner.UserID, ownRe.ID)
		e.ok(e.RunnerEnd(ctx, f.ra, rjRe.ID, RunnerEndInput{Attempt: rjRe.Attempt, Outcome: "failed", Detail: "gone"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, ownRe.ID); n != 0 {
			t.Fatalf("expected no queued resume after reassignment, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, ownRe.ID); n != 1 {
			t.Fatalf("expected 1 agent.job_failed after reassignment, got %d", n)
		}
	})
}

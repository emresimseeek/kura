package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestHeldIssueBlockedFollowsOnJobEnd(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("HeldBox", worksForOwner)

		// Lead takes a blocked issue from a job on another issue;
		// nothing starts while that job runs, then ending it queues a blocked job,
		// and resolving the blocker starts it with a self_assigned input.
		blocker := e.issue("Blocker", IssueInput{})
		isMain := e.issue("Main work", IssueInput{AssigneeID: &f.bot.UserID})
		isBlocked := e.issue("Taken blocked", IssueInput{})
		isClaimed := e.issue("Claimed blocked", IssueInput{})
		isFinished := e.issue("Finished inside job", IssueInput{})
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", isBlocked.ID))(t)
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", isClaimed.ID))(t)

		mainJobID := f.jobID(isMain.ID)
		p1 := f.poll("inst-held", nil, 2)
		if len(p1.Jobs) != 1 || p1.Jobs[0].ID != mainJobID {
			t.Fatalf("expected main job handed out, got %+v", p1.Jobs)
		}
		mainJob := p1.Jobs[0]
		f.poll("inst-held", []RunnerRunningRef{{Job: mainJob.ID, Attempt: mainJob.Attempt}}, 2)
		jobKey := must(e.KeyActor(ctx, mainJob.Key, "mcp", ""))(t)

		must(e.UpdateIssue(ctx, jobKey, isBlocked.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		must(e.ClaimIssue(ctx, jobKey, isClaimed.ID, ClaimInput{}))(t)
		must(e.UpdateIssue(ctx, jobKey, isFinished.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		must(e.UpdateIssue(ctx, jobKey, isFinished.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)

		// Nothing starts while the holding job is still running.
		if pMid := f.poll("inst-held", []RunnerRunningRef{{Job: mainJob.ID, Attempt: mainJob.Attempt}}, 2); len(pMid.Jobs) != 0 {
			t.Fatalf("expected no second job while main job runs, got %+v", pMid.Jobs)
		}
		for _, id := range []string{isBlocked.ID, isClaimed.ID, isFinished.ID} {
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, id); n != 0 {
				t.Fatalf("issue %s: expected 0 jobs while main job runs, got %d", id, n)
			}
		}

		e.ok(e.RunnerEnd(ctx, f.ra, mainJob.ID, RunnerEndInput{Attempt: mainJob.Attempt, Outcome: "done"}))

		// The issue finished inside the job gets no job.
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, isFinished.ID); n != 0 {
			t.Fatalf("expected 0 jobs for issue finished in holding job, got %d", n)
		}
		// Both held blocked issues get one queued job waiting on the blocker.
		for _, taken := range []IssueDetail{isBlocked, isClaimed} {
			jobs := must(e.IssueJobs(ctx, e.owner, taken.ID))(t)
			if len(jobs) != 1 {
				t.Fatalf("%s: expected 1 job after holding job ended, got %d", taken.Key, len(jobs))
			}
			j := jobs[0]
			if j.State != jobQueued || j.Reason != "assigned" || j.Detail != waitBlocker {
				t.Fatalf("%s: expected queued assigned job waiting for blocker, got state=%q reason=%q detail=%q", taken.Key, j.State, j.Reason, j.Detail)
			}
			if deref(j.StartedBy) != f.bot.UserID {
				t.Fatalf("%s: expected started_by=%q, got %q", taken.Key, f.bot.UserID, deref(j.StartedBy))
			}
			if got := deref(e.load(taken.ID).AgentState); got != agentQueued {
				t.Fatalf("%s: expected agent_state=%q, got %q", taken.Key, agentQueued, got)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, j.ID, inputKindSelfAssigned); n != 1 {
				t.Fatalf("%s: expected 1 self_assigned input, got %d", taken.Key, n)
			}
		}

		// While the blocker is open, polling does not start the taken jobs.
		if pWait := f.poll("inst-held", nil, 2); len(pWait.Jobs) != 0 {
			t.Fatalf("expected blocked taken issues not to start yet, got %+v", pWait.Jobs)
		}

		// Once the blocker is resolved, the taken issues start.
		must(e.UpdateIssue(ctx, e.owner, blocker.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		pReady := f.poll("inst-held", nil, 2)
		if len(pReady.Jobs) != 1 {
			t.Fatalf("expected 1 job started with default at_once=1, got %d", len(pReady.Jobs))
		}
		rj := pReady.Jobs[0]
		if rj.Issue.ID != isBlocked.ID && rj.Issue.ID != isClaimed.ID {
			t.Fatalf("unexpected started issue %q", rj.Issue.ID)
		}
		if rj.Reason != "assigned" {
			t.Fatalf("expected reason=assigned, got %q", rj.Reason)
		}
		var sawSelfInput bool
		for _, group := range pReady.Inputs {
			if group.Job != rj.ID {
				continue
			}
			for _, it := range group.Items {
				if it.Kind == inputKindSelfAssigned && strings.Contains(it.Text, rj.Issue.Key) {
					sawSelfInput = true
				}
			}
		}
		if !sawSelfInput {
			t.Fatalf("expected self_assigned input mentioning %s, got %+v", rj.Issue.Key, pReady.Inputs)
		}
		// Second held issue waits for the free place (at_once=1).
		if pFull := f.poll("inst-held", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 2); len(pFull.Jobs) != 0 {
			t.Fatalf("expected second held issue to wait for at_once slot, got %+v", pFull.Jobs)
		}
	})
}

func TestHeldIssueOutcomesAndLimits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("HeldLimitBox", worksForOwner)

		// failed and time endings also queue jobs for held issues, and a quiet talk job can hold one too.
		for _, outcome := range []string{"failed", "time"} {
			isMain := e.issue("Main "+outcome, IssueInput{AssigneeID: &f.bot.UserID})
			isHeld := e.issue("Held "+outcome, IssueInput{})
			p := f.poll("inst-out", nil, 1)
			if len(p.Jobs) != 1 || p.Jobs[0].Issue.ID != isMain.ID {
				t.Fatalf("%s: expected main job, got %+v", outcome, p.Jobs)
			}
			mainJob := p.Jobs[0]
			f.poll("inst-out", []RunnerRunningRef{{Job: mainJob.ID, Attempt: mainJob.Attempt}}, 1)
			jobKey := must(e.KeyActor(ctx, mainJob.Key, "mcp", ""))(t)
			must(e.UpdateIssue(ctx, jobKey, isHeld.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, mainJob.ID, RunnerEndInput{Attempt: mainJob.Attempt, Outcome: outcome}))

			jobs := must(e.IssueJobs(ctx, e.owner, isHeld.ID))(t)
			if len(jobs) != 1 || jobs[0].State != jobQueued || jobs[0].Reason != "assigned" {
				t.Fatalf("%s: expected 1 queued assigned job for held issue, got %+v", outcome, jobs)
			}
			// Drain the queued job before the next loop iteration.
			e.ok(skip(e.StopJob(ctx, e.owner, jobs[0].ID)))
		}

		// Quiet hours hold back the newly queued job until quiet hours end.
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{
			QuietHours: &QuietHours{
				Enabled: true,
				Days:    []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"},
				From:    "00:00",
				To:      "23:59",
			},
		}))(t)
		talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Handle quiet issue"))(t)
		// Temporarily turn quiet hours off to hand out the talk job, then turn back on before it ends.
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{QuietHours: &QuietHours{Enabled: false}}))(t)
		pTalk := f.poll("inst-out", nil, 1)
		if len(pTalk.Jobs) != 1 || pTalk.Jobs[0].ID != talkJob.ID {
			t.Fatalf("expected talk job, got %+v", pTalk.Jobs)
		}
		rjTalk := pTalk.Jobs[0]
		f.poll("inst-out", []RunnerRunningRef{{Job: rjTalk.ID, Attempt: rjTalk.Attempt}}, 1)
		talkKey := must(e.KeyActor(ctx, rjTalk.Key, "mcp", ""))(t)

		isQuiet := e.issue("Quiet held issue", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isQuiet.ID)
		e.sql(`UPDATE issues SET agent_state = ?, claimed_at = NULL, claimed_key_id = NULL WHERE id = ?`, agentQuiet, isQuiet.ID)
		must(e.ClaimIssue(ctx, talkKey, isQuiet.ID, ClaimInput{}))(t)

		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{
			QuietHours: &QuietHours{
				Enabled: true,
				Days:    []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"},
				From:    "00:00",
				To:      "23:59",
			},
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjTalk.ID, RunnerEndInput{Attempt: rjTalk.Attempt, Outcome: "done"}))

		quietJobs := must(e.IssueJobs(ctx, e.owner, isQuiet.ID))(t)
		if len(quietJobs) != 1 || quietJobs[0].State != jobQueued || quietJobs[0].WaitCause != waitCauseQuietHours {
			t.Fatalf("expected queued job waiting for quiet_hours, got %+v", quietJobs)
		}
		if pQuiet := f.poll("inst-out", nil, 1); len(pQuiet.Jobs) != 0 {
			t.Fatalf("expected quiet hours to prevent starting held issue job, got %+v", pQuiet.Jobs)
		}
	})
}

func TestHeldIssueSkippedCases(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("SkipBox", worksForOwner)

		e.issue("Main skipper", IssueInput{AssigneeID: &f.bot.UserID})
		p1 := f.poll("inst-skip", nil, 1)
		mainJob := p1.Jobs[0]
		f.poll("inst-skip", []RunnerRunningRef{{Job: mainJob.ID, Attempt: mainJob.Attempt}}, 1)
		jobKey := must(e.KeyActor(ctx, mainJob.Key, "mcp", ""))(t)

		// 1. Backlog
		isBacklog := e.issue("Backlog held", IssueInput{StatusID: ptr(e.p.status("Backlog"))})
		must(e.UpdateIssue(ctx, jobKey, isBacklog.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)

		// 2. Review
		isReview := e.issue("Review held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isReview.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		must(e.UpdateIssue(ctx, jobKey, isReview.ID, IssueInput{StatusID: ptr(e.p.status("In Review"))}))(t)

		// 3. Stopped
		isStopped := e.issue("Stopped held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isStopped.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.sql(`UPDATE issues SET agent_state = ? WHERE id = ?`, agentStopped, isStopped.ID)

		// 4. Waiting for approval
		isNeedsApp := e.issue("Needs approval held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isNeedsApp.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.sql(`UPDATE issues SET agent_state = ? WHERE id = ?`, agentNeedsApproval, isNeedsApp.ID)

		// 5. Waiting for an answer (holding question)
		isQuestion := e.issue("Question held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isQuestion.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		must(e.AskQuestion(ctx, jobKey, isQuestion.ID, QuestionInput{Body: "Which path?", Options: []string{"A", "B"}}))(t)

		// 6. Waiting for plan approval (holding plan)
		isPlan := e.issue("Plan held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isPlan.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.plan(jobKey, isPlan.ID)

		// 7. Outside (issues.outside)
		isOutside := e.issue("Outside held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isOutside.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, isOutside.ID)

		// 8. Outside (git_issues.outside)
		isGitOut := e.issue("Git outside held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isGitOut.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at) VALUES ('ga-h', ?, 'token', 1, 'org', 's', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES ('gr-h', ?, 'ga-h', 1, 'org/repo', 'main', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled_at, created_at) VALUES ('pr-h', ?, 'gr-h', 1, 1)`, e.p.ID)
		e.sql(`INSERT INTO git_issues (id, project_repo_id, external_id, number, url, place, issue_id, title, outside, state, changed_at, created_at) VALUES ('gi-h', 'pr-h', 1, 1, 'https://example.com/i/1', 'taken', ?, 'Ext', TRUE, 'open', 1, 1)`, isGitOut.ID)

		// 9. Already has an open job
		isOpenJob := e.issue("Open job held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isOpenJob.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		existingJobID := store.NewID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at) VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
			existingJobID, f.bot.UserID, isOpenJob.ID, e.p.ID, f.runner.ID, f.now.UnixMilli())

		// 10. Reassigned away before job ends
		otherBot := e.agent(e.owner, "OtherBot")
		isReassigned := e.issue("Reassigned held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isReassigned.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		must(e.UpdateIssue(ctx, e.owner, isReassigned.ID, IssueInput{AssigneeID: &otherBot.UserID}))(t)

		// 11. Control: normal held issue gets a job when mainJob ends.
		isNormal := e.issue("Normal held", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isNormal.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)

		// End mainJob normally.
		e.ok(e.RunnerEnd(ctx, f.ra, mainJob.ID, RunnerEndInput{Attempt: mainJob.Attempt, Outcome: "done"}))

		for _, tc := range []struct {
			name string
			id   string
			want int
		}{
			{"backlog", isBacklog.ID, 0},
			{"review", isReview.ID, 0},
			{"stopped", isStopped.ID, 0},
			{"needs_approval", isNeedsApp.ID, 0},
			{"holding_question", isQuestion.ID, 0},
			{"holding_plan", isPlan.ID, 0},
			{"issues_outside", isOutside.ID, 0},
			{"git_issues_outside", isGitOut.ID, 0},
			{"already_open_job", isOpenJob.ID, 1},
			{"reassigned", isReassigned.ID, 0},
			{"normal", isNormal.ID, 1},
		} {
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, tc.id); n != tc.want {
				t.Fatalf("%s: expected %d job(s), got %d", tc.name, tc.want, n)
			}
		}

		// Clear normal and synthetic open jobs before testing job-level skips.
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?)`, isNormal.ID, isOpenJob.ID)
		e.sql(`UPDATE issues SET agent_state = NULL, claimed_at = NULL, claimed_key_id = NULL WHERE id IN (?, ?)`, isNormal.ID, isOpenJob.ID)

		// 12. Paused agent -> no job.
		startAndHold := func(label string, setupFn func(mainJob RunnerJob, jobKey Actor)) (RunnerJob, IssueDetail) {
			t.Helper()
			m := e.issue("Main "+label, IssueInput{AssigneeID: &f.bot.UserID})
			h := e.issue("Held "+label, IssueInput{})
			p := f.poll("inst-skip", nil, 1)
			if len(p.Jobs) != 1 || p.Jobs[0].Issue.ID != m.ID {
				t.Fatalf("%s: expected main job for %s, got %+v", label, m.Key, p.Jobs)
			}
			rj := p.Jobs[0]
			f.poll("inst-skip", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 1)
			k := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
			must(e.UpdateIssue(ctx, k, h.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			if setupFn != nil {
				setupFn(rj, k)
			}
			return rj, h
		}

		rjPaused, hPaused := startAndHold("paused", func(rj RunnerJob, _ Actor) {
			e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, f.now.UnixMilli(), f.bot.UserID)
		})
		e.ok(e.RunnerEnd(ctx, f.ra, rjPaused.ID, RunnerEndInput{Attempt: rjPaused.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, hPaused.ID); n != 0 {
			t.Fatalf("paused agent: expected 0 jobs, got %d", n)
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, f.bot.UserID)

		// 13. Stopped by a person -> no job (even after late RunnerEnd).
		rjPersonStop, hPersonStop := startAndHold("person-stop", func(rj RunnerJob, _ Actor) {
			must(e.StopJob(ctx, e.owner, rj.ID))(t)
		})
		if err := e.RunnerEnd(ctx, f.ra, rjPersonStop.ID, RunnerEndInput{Attempt: rjPersonStop.Attempt, Outcome: "done"}); err != errRunnerStopped {
			t.Fatalf("person-stop: expected errRunnerStopped, got %v", err)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, hPersonStop.ID); n != 0 {
			t.Fatalf("person-stop: expected 0 jobs, got %d", n)
		}

		// 14. Runner ended with outcome stopped -> no job.
		rjOutcomeStop, hOutcomeStop := startAndHold("outcome-stop", nil)
		e.ok(e.RunnerEnd(ctx, f.ra, rjOutcomeStop.ID, RunnerEndInput{Attempt: rjOutcomeStop.Attempt, Outcome: "stopped"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, hOutcomeStop.ID); n != 0 {
			t.Fatalf("outcome-stop: expected 0 jobs, got %d", n)
		}

		// 15. Job worked on outside text (outside_issue on job) -> no job.
		rjOutside, hOutside := startAndHold("job-outside", func(rj RunnerJob, _ Actor) {
			e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE id = ?`, rj.ID)
		})
		e.ok(e.RunnerEnd(ctx, f.ra, rjOutside.ID, RunnerEndInput{Attempt: rjOutside.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, hOutside.ID); n != 0 {
			t.Fatalf("job-outside: expected 0 jobs, got %d", n)
		}

		// 16. Job worked on outside text (delivered outside_job input on talk job) -> no job.
		talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Outside talk"))(t)
		pTalk := f.poll("inst-skip", nil, 1)
		if len(pTalk.Jobs) != 1 || pTalk.Jobs[0].ID != talkJob.ID {
			t.Fatalf("expected talk job, got %+v", pTalk.Jobs)
		}
		rjTalk := pTalk.Jobs[0]
		f.poll("inst-skip", []RunnerRunningRef{{Job: rjTalk.ID, Attempt: rjTalk.Attempt}}, 1)
		talkKey := must(e.KeyActor(ctx, rjTalk.Key, "mcp", ""))(t)
		for _, g := range pTalk.Inputs {
			if g.Job != rjTalk.ID || len(g.Items) == 0 {
				continue
			}
			ids := make([]string, len(g.Items))
			for i, it := range g.Items {
				ids[i] = it.ID
			}
			att := rjTalk.Attempt
			e.ok(e.RunnerInputs(ctx, f.ra, rjTalk.ID, RunnerInputsAck{Attempt: &att, Delivered: ids}))
		}
		hTalkOut := e.issue("Talk outside held", IssueInput{})
		must(e.UpdateIssue(ctx, talkKey, hTalkOut.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, outside, outside_job, created_at, delivered_at) VALUES (?, ?, 'agent_message', 'ext', TRUE, TRUE, ?, ?)`,
			store.NewID(), rjTalk.ID, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rjTalk.ID, RunnerEndInput{Attempt: rjTalk.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, hTalkOut.ID); n != 0 {
			t.Fatalf("talk outside_job input: expected 0 jobs, got %d", n)
		}

		// 17. agent_approval turned on after self-assign -> no job, asks approval.
		rjAppOff, hAppOff := startAndHold("approval-turned-on", func(RunnerJob, Actor) {
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
		})
		e.ok(e.RunnerEnd(ctx, f.ra, rjAppOff.ID, RunnerEndInput{Attempt: rjAppOff.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, hAppOff.ID); n != 0 {
			t.Fatalf("approval turned on: expected 0 jobs, got %d", n)
		}
		if got := deref(e.load(hAppOff.ID).AgentState); got != agentNeedsApproval {
			t.Fatalf("approval turned on: expected agent_state=%q, got %q", agentNeedsApproval, got)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.approval_needed'`, hAppOff.ID); n != 1 {
			t.Fatalf("approval turned on: expected 1 agent.approval_needed event, got %d", n)
		}

		// 18. agent_approval stays on, owner already assigned/approved -> claiming while quiet and ending job queues one job.
		isOwnerApproved := e.issue("Owner approved", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isOwnerApproved.ID)
		e.sql(`UPDATE issues SET agent_state = ?, claimed_at = NULL, claimed_key_id = NULL WHERE id = ?`, agentQuiet, isOwnerApproved.ID)
		isMainApp := e.issue("Main with approval", IssueInput{AssigneeID: &f.bot.UserID})
		pApp := f.poll("inst-skip", nil, 1)
		if len(pApp.Jobs) != 1 || pApp.Jobs[0].Issue.ID != isMainApp.ID {
			t.Fatalf("expected main approval job, got %+v", pApp.Jobs)
		}
		rjApp := pApp.Jobs[0]
		f.poll("inst-skip", []RunnerRunningRef{{Job: rjApp.ID, Attempt: rjApp.Attempt}}, 1)
		appKey := must(e.KeyActor(ctx, rjApp.Key, "mcp", ""))(t)
		must(e.ClaimIssue(ctx, appKey, isOwnerApproved.ID, ClaimInput{}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjApp.ID, RunnerEndInput{Attempt: rjApp.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, isOwnerApproved.ID); n != 1 {
			t.Fatalf("owner-approved under agent_approval: expected 1 job, got %d", n)
		}
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isOwnerApproved.ID)

		// 19. wakes.assigned turned off -> no job and no approval request.
		noAssign := defaultWakes()
		noAssign.Assigned = false
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, Wakes: &noAssign, Enabled: true,
		}))(t)
		isMainNoWake := e.issue("Main no wake", IssueInput{})
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at) VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
			store.NewID(), f.bot.UserID, isMainNoWake.ID, e.p.ID, f.runner.ID, f.now.UnixMilli())
		pNoWake := f.poll("inst-skip", nil, 1)
		if len(pNoWake.Jobs) != 1 || pNoWake.Jobs[0].Issue.ID != isMainNoWake.ID {
			t.Fatalf("wakes.assigned off: expected main job, got %+v", pNoWake.Jobs)
		}
		rjNoWake := pNoWake.Jobs[0]
		f.poll("inst-skip", []RunnerRunningRef{{Job: rjNoWake.ID, Attempt: rjNoWake.Attempt}}, 1)
		noWakeKey := must(e.KeyActor(ctx, rjNoWake.Key, "mcp", ""))(t)
		hNoWake := e.issue("No wake held", IssueInput{})
		// Claim while owner-assigned and quiet so agent_approval stays satisfied and only wakes.assigned blocks queueing.
		must(e.UpdateIssue(ctx, e.owner, hNoWake.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, hNoWake.ID)
		e.sql(`UPDATE issues SET agent_state = ?, claimed_at = NULL, claimed_key_id = NULL WHERE id = ?`, agentQuiet, hNoWake.ID)
		must(e.ClaimIssue(ctx, noWakeKey, hNoWake.ID, ClaimInput{}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjNoWake.ID, RunnerEndInput{Attempt: rjNoWake.Attempt, Outcome: "done"}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, hNoWake.ID); n != 0 {
			t.Fatalf("wakes.assigned off: expected 0 jobs, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.approval_needed'`, hNoWake.ID); n != 0 {
			t.Fatalf("wakes.assigned off: expected no approval request, got %d", n)
		}
	})
}

func TestHeldIssueNoCircles(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("CircleBox", worksForOwner)

		aliasID := store.NewID()
		e.sql(`INSERT INTO users (id, kind, owner_id, program_of, program, name, created_at, updated_at) VALUES (?, 'agent', ?, ?, 'claude code', 'Claude Code', 1, 1)`, aliasID, e.owner.UserID, f.bot.UserID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, aliasID)
		e.sql(`INSERT INTO agent_programs (agent_id, program, label, user_id, created_at) VALUES (?, 'claude code', 'Claude Code', ?, 1)`, f.bot.UserID, aliasID)
		aliasTok := newAPIKey()
		e.sql(`INSERT INTO api_keys (id, user_id, name, prefix, key_hash, scopes, limited, own_names, hidden, created_at)
			VALUES (?, ?, 'AliasKey', ?, ?, 'read,write', FALSE, TRUE, FALSE, ?)`,
			store.NewID(), aliasID, aliasTok[:10], hashToken(aliasTok), store.Now())
		aliasActor := must(e.KeyActor(ctx, aliasTok, "mcp", ""))(t)
		otherBot := e.agent(e.owner, "HelperBot")

		target := e.issue("Circle target", IssueInput{})

		takeAndEnd := func(label, holderTitle string, rehold bool, beforeEnd func(rj RunnerJob, key Actor)) int {
			t.Helper()
			holder := e.issue(holderTitle, IssueInput{AssigneeID: &f.bot.UserID})
			p := f.poll("inst-circle", nil, 1)
			if len(p.Jobs) != 1 || p.Jobs[0].Issue.ID != holder.ID {
				t.Fatalf("%s: expected job for %s, got %+v", label, holder.Key, p.Jobs)
			}
			rj := p.Jobs[0]
			f.poll("inst-circle", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 1)
			key := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
			if rehold {
				e.sql(`UPDATE issues SET agent_state = ?, claimed_at = NULL, claimed_key_id = NULL WHERE id = ?`, agentQuiet, target.ID)
			}
			must(e.ClaimIssue(ctx, key, target.ID, ClaimInput{}))(t)
			if gotKey := deref(e.load(target.ID).ClaimedKeyID); gotKey == "" {
				t.Fatalf("%s: expected target claimed_key_id set", label)
			}
			if beforeEnd != nil {
				beforeEnd(rj, key)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, target.ID)
		}

		ackInputs := func(p RunnerPollOutput, rj RunnerJob) {
			t.Helper()
			for _, g := range p.Inputs {
				if g.Job != rj.ID || len(g.Items) == 0 {
					continue
				}
				ids := make([]string, len(g.Items))
				for i, it := range g.Items {
					ids[i] = it.ID
				}
				att := rj.Attempt
				e.ok(e.RunnerInputs(ctx, f.ra, rj.ID, RunnerInputsAck{Attempt: &att, Delivered: ids}))
			}
		}

		// 1. First hold gets one job.
		if got := takeAndEnd("first", "Holder 1", false, nil); got != 1 {
			t.Fatalf("first hold: expected 1 job, got %d", got)
		}
		// Run and end that job without finishing target.
		p2 := f.poll("inst-circle", nil, 1)
		if len(p2.Jobs) != 1 || p2.Jobs[0].Issue.ID != target.ID {
			t.Fatalf("expected target job to start, got %+v", p2.Jobs)
		}
		j2 := p2.Jobs[0]
		f.poll("inst-circle", []RunnerRunningRef{{Job: j2.ID, Attempt: j2.Attempt}}, 1)
		ackInputs(p2, j2)
		e.ok(e.RunnerEnd(ctx, f.ra, j2.ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))

		// 2. Taking target again without anyone else touching it creates no second job.
		if got := takeAndEnd("second without other", "Holder 2", true, nil); got != 1 {
			t.Fatalf("second hold: expected still 1 job, got %d", got)
		}

		// 3. Same agent (and program alias) editing/commenting and a system event do not unlock another job.
		if got := takeAndEnd("same agent and system", "Holder 3", true, func(_ RunnerJob, key Actor) {
			must(e.UpdateIssue(ctx, key, target.ID, IssueInput{Description: ptr("self edit")}))(t)
			must(e.AddComment(ctx, key, target.ID, "", "self comment", ""))(t)
			must(e.UpdateIssue(ctx, aliasActor, target.ID, IssueInput{Description: ptr("alias edit")}))(t)
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				return e.record(ctx, q, systemActor, issueEvent(e.p.Project, target.ID, "agent.job_failed"))
			}))
		}); got != 1 {
			t.Fatalf("same agent/alias/system changes: expected still 1 job, got %d", got)
		}

		// 4. Another person changing the issue unlocks one more job.
		must(e.UpdateIssue(ctx, e.owner, target.ID, IssueInput{Description: ptr("owner updated")}))(t)
		if got := takeAndEnd("after owner edit", "Holder 4", true, nil); got != 2 {
			t.Fatalf("after owner edit: expected 2 jobs, got %d", got)
		}
		p5 := f.poll("inst-circle", nil, 1)
		if len(p5.Jobs) != 1 || p5.Jobs[0].Issue.ID != target.ID {
			t.Fatalf("expected second target job to start, got %+v", p5.Jobs)
		}
		j5 := p5.Jobs[0]
		f.poll("inst-circle", []RunnerRunningRef{{Job: j5.ID, Attempt: j5.Attempt}}, 1)
		ackInputs(p5, j5)
		e.ok(e.RunnerEnd(ctx, f.ra, j5.ID, RunnerEndInput{Attempt: j5.Attempt, Outcome: "done"}))

		// 5. Without another external change, taking again creates no third job.
		if got := takeAndEnd("after second without other", "Holder 5", true, nil); got != 2 {
			t.Fatalf("after second without other: expected still 2 jobs, got %d", got)
		}

		// 6. Another agent commenting on the issue unlocks one more job.
		must(e.AddComment(ctx, otherBot, target.ID, "", "another agent wrote", ""))(t)
		if got := takeAndEnd("after other agent comment", "Holder 6", true, nil); got != 3 {
			t.Fatalf("after other agent comment: expected 3 jobs, got %d", got)
		}
		p8 := f.poll("inst-circle", nil, 1)
		if len(p8.Jobs) != 1 || p8.Jobs[0].Issue.ID != target.ID {
			t.Fatalf("expected third target job to start, got %+v", p8.Jobs)
		}
		j8 := p8.Jobs[0]
		f.poll("inst-circle", []RunnerRunningRef{{Job: j8.ID, Attempt: j8.Attempt}}, 1)
		ackInputs(p8, j8)
		e.ok(e.RunnerEnd(ctx, f.ra, j8.ID, RunnerEndInput{Attempt: j8.Attempt, Outcome: "done"}))

		// 7. Mutual A <-> B circle stops once B has already had its held-issue job.
		isA := e.issue("Mutual A", IssueInput{AssigneeID: &f.bot.UserID})
		isB := e.issue("Mutual B", IssueInput{})
		pa := f.poll("inst-circle", nil, 1)
		ja := pa.Jobs[0]
		f.poll("inst-circle", []RunnerRunningRef{{Job: ja.ID, Attempt: ja.Attempt}}, 1)
		ka := must(e.KeyActor(ctx, ja.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, ka, isB.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, ja.ID, RunnerEndInput{Attempt: ja.Attempt, Outcome: "done"}))

		pb := f.poll("inst-circle", nil, 1)
		if len(pb.Jobs) != 1 || pb.Jobs[0].Issue.ID != isB.ID {
			t.Fatalf("mutual: expected job on B, got %+v", pb.Jobs)
		}
		jb := pb.Jobs[0]
		f.poll("inst-circle", []RunnerRunningRef{{Job: jb.ID, Attempt: jb.Attempt}}, 1)
		ackInputs(pb, jb)
		kb := must(e.KeyActor(ctx, jb.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, kb, isA.ID, IssueInput{AssigneeID: ptr("")}))(t)
		must(e.UpdateIssue(ctx, kb, isA.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, jb.ID, RunnerEndInput{Attempt: jb.Attempt, Outcome: "done"}))

		pa2 := f.poll("inst-circle", nil, 1)
		if len(pa2.Jobs) != 1 || pa2.Jobs[0].Issue.ID != isA.ID {
			t.Fatalf("mutual: expected follow-up job on A, got %+v", pa2.Jobs)
		}
		ja2 := pa2.Jobs[0]
		f.poll("inst-circle", []RunnerRunningRef{{Job: ja2.ID, Attempt: ja2.Attempt}}, 1)
		ackInputs(pa2, ja2)
		ka2 := must(e.KeyActor(ctx, ja2.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, ka2, isB.ID, IssueInput{AssigneeID: ptr("")}))(t)
		must(e.UpdateIssue(ctx, ka2, isB.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, ja2.ID, RunnerEndInput{Attempt: ja2.Attempt, Outcome: "done"}))

		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, isB.ID); n != 1 {
			t.Fatalf("mutual: expected circle to stop at 1 job for B, got %d", n)
		}
	})
}

func TestHeldIssueCarriesAcrossRehandoff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("RehandBox", worksForOwner)

		// 1. Limit: hold taken in attempt 1 follows the job's new key in attempt 2.
		isLim := e.issue("Limit main", IssueInput{AssigneeID: &f.bot.UserID})
		heldLim := e.issue("Limit held", IssueInput{})
		p1 := f.poll("inst-rh-1", nil, 1)
		j1 := p1.Jobs[0]
		f.poll("inst-rh-1", []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}, 1)
		k1 := must(e.KeyActor(ctx, j1.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, k1, heldLim.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		if got := deref(e.load(heldLim.ID).ClaimedKeyID); got != k1.KeyID {
			t.Fatalf("limit attempt 1: expected claimed_key_id=%q, got %q", k1.KeyID, got)
		}
		until := f.now.Add(10 * time.Minute).UnixMilli()
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "limit", Until: &until}))
		f.now = f.now.Add(11 * time.Minute)
		p2 := f.poll("inst-rh-1", nil, 1)
		if len(p2.Jobs) != 1 || p2.Jobs[0].ID != j1.ID || p2.Jobs[0].Attempt != 2 {
			t.Fatalf("limit attempt 2: expected same job attempt 2, got %+v", p2.Jobs)
		}
		j2 := p2.Jobs[0]
		k2 := must(e.KeyActor(ctx, j2.Key, "mcp", ""))(t)
		if k2.KeyID == k1.KeyID {
			t.Fatal("expected new key minted on attempt 2")
		}
		if got := deref(e.load(heldLim.ID).ClaimedKeyID); got != k2.KeyID {
			t.Fatalf("limit attempt 2: expected claimed_key_id carried to %q, got %q", k2.KeyID, got)
		}
		f.poll("inst-rh-1", []RunnerRunningRef{{Job: j2.ID, Attempt: j2.Attempt}}, 1)
		e.ok(e.RunnerEnd(ctx, f.ra, j2.ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))
		limJobs := must(e.IssueJobs(ctx, e.owner, heldLim.ID))(t)
		if len(limJobs) != 1 || limJobs[0].State != jobQueued || limJobs[0].Reason != "assigned" {
			t.Fatalf("limit: expected 1 queued assigned job for held issue, got %+v", limJobs)
		}
		e.ok(skip(e.StopJob(ctx, e.owner, limJobs[0].ID)))
		if got := isLim.ID; got == "" {
			t.Fatal("missing main issue")
		}

		// 2. Interruption (runner restart): hold survives attempt 1 -> interrupted -> attempt 2.
		isInt := e.issue("Interrupt main", IssueInput{AssigneeID: &f.bot.UserID})
		heldInt := e.issue("Interrupt held", IssueInput{})
		pi1 := f.poll("inst-rh-a", nil, 1)
		if len(pi1.Jobs) != 1 || pi1.Jobs[0].Issue.ID != isInt.ID {
			t.Fatalf("interrupt attempt 1: expected %s, got %+v", isInt.Key, pi1.Jobs)
		}
		ji1 := pi1.Jobs[0]
		f.poll("inst-rh-a", []RunnerRunningRef{{Job: ji1.ID, Attempt: ji1.Attempt}}, 1)
		ki1 := must(e.KeyActor(ctx, ji1.Key, "mcp", ""))(t)
		must(e.ClaimIssue(ctx, ki1, heldInt.ID, ClaimInput{}))(t)

		// New runner instance reports no running jobs, interrupting attempt 1 and requeuing the same row.
		pi2 := f.poll("inst-rh-b", nil, 1)
		if len(pi2.Jobs) != 1 || pi2.Jobs[0].ID != ji1.ID || pi2.Jobs[0].Attempt != 2 {
			t.Fatalf("interrupt attempt 2: expected same job attempt 2, got %+v", pi2.Jobs)
		}
		ji2 := pi2.Jobs[0]
		ki2 := must(e.KeyActor(ctx, ji2.Key, "mcp", ""))(t)
		if got := deref(e.load(heldInt.ID).ClaimedKeyID); got != ki2.KeyID {
			t.Fatalf("interrupt attempt 2: expected claimed_key_id carried to %q, got %q", ki2.KeyID, got)
		}
		f.poll("inst-rh-b", []RunnerRunningRef{{Job: ji2.ID, Attempt: ji2.Attempt}}, 1)
		e.ok(e.RunnerEnd(ctx, f.ra, ji2.ID, RunnerEndInput{Attempt: ji2.Attempt, Outcome: "done"}))
		intJobs := must(e.IssueJobs(ctx, e.owner, heldInt.ID))(t)
		if len(intJobs) != 1 || intJobs[0].State != jobQueued || intJobs[0].Reason != "assigned" {
			t.Fatalf("interrupt: expected 1 queued assigned job for held issue, got %+v", intJobs)
		}
		e.ok(skip(e.StopJob(ctx, e.owner, intJobs[0].ID)))

		// 3. Double interruption (waiting) followed by RetryJobWith keeps the same job row and carries the hold.
		isWait := e.issue("Waiting main", IssueInput{AssigneeID: &f.bot.UserID})
		heldWait := e.issue("Waiting held", IssueInput{})
		pw1 := f.poll("inst-rh-w1", nil, 1)
		if len(pw1.Jobs) != 1 || pw1.Jobs[0].Issue.ID != isWait.ID {
			t.Fatalf("waiting attempt 1: expected %s, got %+v", isWait.Key, pw1.Jobs)
		}
		jw1 := pw1.Jobs[0]
		f.poll("inst-rh-w1", []RunnerRunningRef{{Job: jw1.ID, Attempt: jw1.Attempt}}, 1)
		kw1 := must(e.KeyActor(ctx, jw1.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, kw1, heldWait.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		pw2 := f.poll("inst-rh-w2", nil, 1)
		jw2 := pw2.Jobs[0]
		f.poll("inst-rh-w2", []RunnerRunningRef{{Job: jw2.ID, Attempt: jw2.Attempt}}, 1)
		f.poll("inst-rh-w3", nil, 1)
		if st := must(e.Job(ctx, e.owner, jw1.ID))(t).State; st != jobWaiting {
			t.Fatalf("expected job waiting after second interrupt, got %s", st)
		}
		must(e.RetryJob(ctx, e.owner, jw1.ID))(t)
		pw3 := f.poll("inst-rh-w3", nil, 1)
		if len(pw3.Jobs) != 1 || pw3.Jobs[0].ID != jw1.ID || pw3.Jobs[0].Attempt != 3 {
			t.Fatalf("waiting retry: expected same job attempt 3, got %+v", pw3.Jobs)
		}
		jw3 := pw3.Jobs[0]
		f.poll("inst-rh-w3", []RunnerRunningRef{{Job: jw3.ID, Attempt: jw3.Attempt}}, 1)
		e.ok(e.RunnerEnd(ctx, f.ra, jw3.ID, RunnerEndInput{Attempt: jw3.Attempt, Outcome: "done"}))
		waitJobs := must(e.IssueJobs(ctx, e.owner, heldWait.ID))(t)
		if len(waitJobs) != 1 || waitJobs[0].State != jobQueued || waitJobs[0].Reason != "assigned" {
			t.Fatalf("waiting retry: expected 1 queued assigned job for held issue, got %+v", waitJobs)
		}
		e.ok(skip(e.StopJob(ctx, e.owner, waitJobs[0].ID)))

		// 4. Talk job holding an issue across a limit re-handoff also carries the hold.
		talkJob := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Hold across limit"))(t)
		heldTalk := e.issue("Talk held", IssueInput{})
		pt1 := f.poll("inst-rh-t", nil, 1)
		if len(pt1.Jobs) != 1 || pt1.Jobs[0].ID != talkJob.ID {
			t.Fatalf("talk attempt 1: expected talk job, got %+v", pt1.Jobs)
		}
		jt1 := pt1.Jobs[0]
		f.poll("inst-rh-t", []RunnerRunningRef{{Job: jt1.ID, Attempt: jt1.Attempt}}, 1)
		kt1 := must(e.KeyActor(ctx, jt1.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, kt1, heldTalk.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		untilTalk := f.now.Add(10 * time.Minute).UnixMilli()
		e.ok(e.RunnerEnd(ctx, f.ra, jt1.ID, RunnerEndInput{Attempt: jt1.Attempt, Outcome: "limit", Until: &untilTalk}))
		f.now = f.now.Add(11 * time.Minute)
		pt2 := f.poll("inst-rh-t", nil, 1)
		if len(pt2.Jobs) != 1 || pt2.Jobs[0].ID != talkJob.ID || pt2.Jobs[0].Attempt != 2 {
			t.Fatalf("talk attempt 2: expected talk job attempt 2, got %+v", pt2.Jobs)
		}
		jt2 := pt2.Jobs[0]
		kt2 := must(e.KeyActor(ctx, jt2.Key, "mcp", ""))(t)
		if got := deref(e.load(heldTalk.ID).ClaimedKeyID); got != kt2.KeyID {
			t.Fatalf("talk attempt 2: expected claimed_key_id carried to %q, got %q", kt2.KeyID, got)
		}
		f.poll("inst-rh-t", []RunnerRunningRef{{Job: jt2.ID, Attempt: jt2.Attempt}}, 1)
		e.ok(e.RunnerEnd(ctx, f.ra, jt2.ID, RunnerEndInput{Attempt: jt2.Attempt, Outcome: "done"}))
		talkHeldJobs := must(e.IssueJobs(ctx, e.owner, heldTalk.ID))(t)
		if len(talkHeldJobs) != 1 || talkHeldJobs[0].State != jobQueued || talkHeldJobs[0].Reason != "assigned" {
			t.Fatalf("talk limit: expected 1 queued assigned job for held issue, got %+v", talkHeldJobs)
		}
	})
}

func TestHeldIssueFollowUpOnRepeatEndAndUnpushedErr(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("RepeatBox", worksForOwner)

		// 1. Failing notifyUnpushedAfterMerge still runs held-issue follow-up before returning the error,
		// and repeating RunnerEnd does not create a duplicate job.
		isMain := e.issue("Unpushed main", IssueInput{AssigneeID: &f.bot.UserID})
		heldUnp := e.issue("Unpushed held", IssueInput{})
		p1 := f.poll("inst-rep", nil, 1)
		j1 := p1.Jobs[0]
		f.poll("inst-rep", []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}, 1)
		k1 := must(e.KeyActor(ctx, j1.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, k1, heldUnp.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.sql(`UPDATE agent_jobs SET branch = 'feat/held-unpushed' WHERE id = ?`, j1.ID)

		var unpushed int64 = 1
		endReq := RunnerEndInput{
			Attempt: j1.Attempt, Outcome: "done",
			UnpushedCommits: &unpushed, UnpushedAfterMerge: true,
			UnpushedFiles: []string{"a.go"},
		}
		e.beforeUnpushedDeliver = func(*store.Q) error { return errors.New("delivery boom") }
		firstErr := e.RunnerEnd(ctx, f.ra, j1.ID, endReq)
		e.beforeUnpushedDeliver = nil
		if firstErr == nil {
			t.Fatal("expected error from failing unpushed delivery")
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, heldUnp.ID); n != 1 {
			t.Fatalf("expected held issue job created even when unpushed delivery failed, got %d", n)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, endReq))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, heldUnp.ID); n != 1 {
			t.Fatalf("expected repeat end not to duplicate held issue job, got %d", n)
		}
		e.ok(skip(e.StopJob(ctx, e.owner, must(e.IssueJobs(ctx, e.owner, heldUnp.ID))(t)[0].ID)))
		if isMain.ID == "" {
			t.Fatal("missing main issue")
		}

		// 2. Simulated stop between commit and follow-up: repeated done and failed ends collect and queue once.
		for _, tc := range []struct {
			outcome string
			state   string
		}{
			{"done", jobDone},
			{"failed", jobFailed},
		} {
			mainIs := e.issue("Crash main "+tc.outcome, IssueInput{AssigneeID: &f.bot.UserID})
			heldIs := e.issue("Crash held "+tc.outcome, IssueInput{})
			p := f.poll("inst-rep", nil, 1)
			if len(p.Jobs) != 1 || p.Jobs[0].Issue.ID != mainIs.ID {
				t.Fatalf("%s: expected job for %s, got %+v", tc.outcome, mainIs.Key, p.Jobs)
			}
			rj := p.Jobs[0]
			f.poll("inst-rep", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 1)
			k := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
			must(e.UpdateIssue(ctx, k, heldIs.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			// Simulate the ending transaction committed without running followUpHeldIssues yet.
			e.sql(`UPDATE agent_jobs SET state = ?, instance = '', handed_at = NULL, handed_seq = 0, ended_at = ? WHERE id = ?`,
				tc.state, f.now.UnixMilli(), rj.ID)
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, heldIs.ID); n != 0 {
				t.Fatalf("%s: expected 0 jobs before repeat end, got %d", tc.outcome, n)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: tc.outcome}))
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, heldIs.ID); n != 1 {
				t.Fatalf("%s: expected repeat end to create 1 job for held issue, got %d", tc.outcome, n)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: tc.outcome}))
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, heldIs.ID); n != 1 {
				t.Fatalf("%s: expected second repeat end not to duplicate job, got %d", tc.outcome, n)
			}
			e.ok(skip(e.StopJob(ctx, e.owner, must(e.IssueJobs(ctx, e.owner, heldIs.ID))(t)[0].ID)))
		}
	})
}

func TestHeldIssueOnResolvedCancellation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("ResolvedBox", worksForOwner)

		inst := "inst-res"
		startAndHold := func(label string) (IssueDetail, RunnerJob, IssueDetail) {
			t.Helper()
			mainIs := e.issue("Main "+label, IssueInput{AssigneeID: &f.bot.UserID})
			heldIs := e.issue("Held "+label, IssueInput{})
			p := f.poll(inst, nil, 1)
			if len(p.Jobs) != 1 || p.Jobs[0].Issue.ID != mainIs.ID {
				t.Fatalf("%s: expected job for %s, got %+v", label, mainIs.Key, p.Jobs)
			}
			rj := p.Jobs[0]
			f.poll(inst, []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 1)
			k := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
			must(e.UpdateIssue(ctx, k, heldIs.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
			return mainIs, rj, heldIs
		}

		// 1. Running job canceled because its own issue was resolved externally -> RunnerEnd queues held issue.
		mainRes, rjRes, heldRes := startAndHold("resolved-running")
		must(e.UpdateIssue(ctx, e.owner, mainRes.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		if j := must(e.Job(ctx, e.owner, rjRes.ID))(t); j.State != jobCanceled || j.Detail != jobCanceledResolvedDetail {
			t.Fatalf("expected canceled resolved job, got state=%q detail=%q", j.State, j.Detail)
		}
		if err := e.RunnerEnd(ctx, f.ra, rjRes.ID, RunnerEndInput{Attempt: rjRes.Attempt, Outcome: "done"}); err != errRunnerStopped {
			t.Fatalf("resolved running: expected errRunnerStopped, got %v", err)
		}
		resJobs := must(e.IssueJobs(ctx, e.owner, heldRes.ID))(t)
		if len(resJobs) != 1 || resJobs[0].State != jobQueued || resJobs[0].Reason != "assigned" {
			t.Fatalf("resolved running: expected 1 queued assigned job, got %+v", resJobs)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, resJobs[0].ID, inputKindSelfAssigned); n != 1 {
			t.Fatalf("resolved running: expected 1 self_assigned input, got %d", n)
		}
		e.ok(skip(e.StopJob(ctx, e.owner, resJobs[0].ID)))

		// 2. Queued (unhanded) job after limit canceled because its issue was resolved -> held issue queued immediately.
		mainQL, rjQL, heldQL := startAndHold("resolved-queued-limit")
		until := f.now.Add(10 * time.Minute).UnixMilli()
		e.ok(e.RunnerEnd(ctx, f.ra, rjQL.ID, RunnerEndInput{Attempt: rjQL.Attempt, Outcome: "limit", Until: &until}))
		must(e.UpdateIssue(ctx, e.owner, mainQL.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		qlJobs := must(e.IssueJobs(ctx, e.owner, heldQL.ID))(t)
		if len(qlJobs) != 1 || qlJobs[0].State != jobQueued || qlJobs[0].Reason != "assigned" {
			t.Fatalf("resolved queued limit: expected 1 queued assigned job without RunnerEnd, got %+v", qlJobs)
		}
		e.ok(skip(e.StopJob(ctx, e.owner, qlJobs[0].ID)))
		f.now = f.now.Add(11 * time.Minute)

		// 3. Waiting job after double interruption canceled because its issue was resolved -> held issue queued immediately.
		mainWait, jw1, heldWait := startAndHold("resolved-waiting-interrupt")
		pw2 := f.poll("inst-res-w2", nil, 1)
		if len(pw2.Jobs) != 1 || pw2.Jobs[0].ID != jw1.ID || pw2.Jobs[0].Attempt != 2 {
			t.Fatalf("resolved waiting interrupt 1: expected same job attempt 2, got %+v", pw2.Jobs)
		}
		jw2 := pw2.Jobs[0]
		f.poll("inst-res-w2", []RunnerRunningRef{{Job: jw2.ID, Attempt: jw2.Attempt}}, 1)
		f.poll("inst-res-w3", nil, 1)
		inst = "inst-res-w3"
		if st := must(e.Job(ctx, e.owner, jw1.ID))(t).State; st != jobWaiting {
			t.Fatalf("resolved waiting: expected job waiting after second interrupt, got %s", st)
		}
		must(e.UpdateIssue(ctx, e.owner, mainWait.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		if j := must(e.Job(ctx, e.owner, jw1.ID))(t); j.State != jobCanceled || j.Detail != jobCanceledResolvedDetail {
			t.Fatalf("resolved waiting: expected canceled resolved job, got state=%q detail=%q", j.State, j.Detail)
		}
		waitJobs := must(e.IssueJobs(ctx, e.owner, heldWait.ID))(t)
		if len(waitJobs) != 1 || waitJobs[0].State != jobQueued || waitJobs[0].Reason != "assigned" {
			t.Fatalf("resolved waiting: expected 1 queued assigned job without RunnerEnd, got %+v", waitJobs)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ?`, waitJobs[0].ID, inputKindSelfAssigned); n != 1 {
			t.Fatalf("resolved waiting: expected 1 self_assigned input, got %d", n)
		}
		e.ok(skip(e.StopJob(ctx, e.owner, waitJobs[0].ID)))

		// 4. Lost access cancellation -> no job.
		_, rjAccess, heldAccess := startAndHold("lost-access")
		e.sql(`UPDATE agent_jobs SET state = 'canceled', detail = 'Access or setup changed' WHERE id = ?`, rjAccess.ID)
		if err := e.RunnerEnd(ctx, f.ra, rjAccess.ID, RunnerEndInput{Attempt: rjAccess.Attempt, Outcome: "done"}); err != errRunnerStopped {
			t.Fatalf("lost access: expected errRunnerStopped, got %v", err)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, heldAccess.ID); n != 0 {
			t.Fatalf("lost access: expected 0 jobs, got %d", n)
		}

		// 5. Resolved while job worked on outside text -> no job.
		mainOut, rjOut, heldOut := startAndHold("resolved-outside")
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE id = ?`, rjOut.ID)
		must(e.UpdateIssue(ctx, e.owner, mainOut.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		if err := e.RunnerEnd(ctx, f.ra, rjOut.ID, RunnerEndInput{Attempt: rjOut.Attempt, Outcome: "done"}); err != errRunnerStopped {
			t.Fatalf("resolved outside: expected errRunnerStopped, got %v", err)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, heldOut.ID); n != 0 {
			t.Fatalf("resolved outside: expected 0 jobs, got %d", n)
		}

		// 6. Stopped by a person -> no job.
		_, rjStop, heldStop := startAndHold("person-stop")
		must(e.StopJob(ctx, e.owner, rjStop.ID))(t)
		if err := e.RunnerEnd(ctx, f.ra, rjStop.ID, RunnerEndInput{Attempt: rjStop.Attempt, Outcome: "done"}); err != errRunnerStopped {
			t.Fatalf("person stop: expected errRunnerStopped, got %v", err)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, heldStop.ID); n != 0 {
			t.Fatalf("person stop: expected 0 jobs, got %d", n)
		}

		// 7. Paused agent even when issue is resolved -> no job.
		mainPause, rjPause, heldPause := startAndHold("paused-resolved")
		must(e.UpdateIssue(ctx, e.owner, mainPause.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, f.now.UnixMilli(), f.bot.UserID)
		if err := e.RunnerEnd(ctx, f.ra, rjPause.ID, RunnerEndInput{Attempt: rjPause.Attempt, Outcome: "done"}); err != errRunnerStopped {
			t.Fatalf("paused resolved: expected errRunnerStopped, got %v", err)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, heldPause.ID); n != 0 {
			t.Fatalf("paused resolved: expected 0 jobs, got %d", n)
		}
	})
}

func TestHeldIssueSelfAssignedOwedWork(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("OwedBox", worksForOwner)

		blocker := e.issue("Owed blocker", IssueInput{})

		// 1. Unread agent_message + self_assigned on a blocked issue -> followUpJobWith picks assigned
		// (so after the message turn finishes, a resume job waits on the blocker).
		isMix := e.issue("Mix unread", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isMix.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at) VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
			store.NewID(), f.bot.UserID, isMix.ID, e.p.ID, f.runner.ID, f.now.UnixMilli())
		pMix := f.poll("inst-owed", nil, 1)
		if len(pMix.Jobs) != 1 || pMix.Jobs[0].Issue.ID != isMix.ID {
			t.Fatalf("mix unread: expected job for %s, got %+v", isMix.Key, pMix.Jobs)
		}
		jMix := pMix.Jobs[0]
		f.poll("inst-owed", []RunnerRunningRef{{Job: jMix.ID, Attempt: jMix.Attempt}}, 1)
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", isMix.ID))(t)
		now := f.now.UnixMilli()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES (?, ?, 'agent_message', 'ping', ?)`, store.NewID(), jMix.ID, now)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, created_at) VALUES (?, ?, ?, ?)`, store.NewID(), jMix.ID, inputKindSelfAssigned, now)
		e.ok(e.RunnerEnd(ctx, f.ra, jMix.ID, RunnerEndInput{Attempt: jMix.Attempt, Outcome: "done"}))
		mixJobs := must(e.IssueJobs(ctx, e.owner, isMix.ID))(t)
		if len(mixJobs) != 2 {
			t.Fatalf("mix unread: expected 2 jobs, got %+v", mixJobs)
		}
		var nextMix AgentJob
		for _, j := range mixJobs {
			if j.ID != jMix.ID {
				nextMix = j
			}
		}
		if nextMix.State != jobQueued || nextMix.Reason != "assigned" {
			t.Fatalf("mix unread: expected queued assigned next job, got state=%q reason=%q detail=%q", nextMix.State, nextMix.Reason, nextMix.Detail)
		}
		// Run and complete nextMix: because reason is assigned (owed work), it queues a resume waiting on blocker.
		pNextMix := f.poll("inst-owed", nil, 1)
		if len(pNextMix.Jobs) != 1 || pNextMix.Jobs[0].ID != nextMix.ID {
			t.Fatalf("mix unread follow-up: expected %s handed out, got %+v", nextMix.ID, pNextMix.Jobs)
		}
		jNextMix := pNextMix.Jobs[0]
		f.poll("inst-owed", []RunnerRunningRef{{Job: jNextMix.ID, Attempt: jNextMix.Attempt}}, 1)
		for _, g := range pNextMix.Inputs {
			if g.Job != jNextMix.ID || len(g.Items) == 0 {
				continue
			}
			ids := make([]string, len(g.Items))
			for i, it := range g.Items {
				ids[i] = it.ID
			}
			att := jNextMix.Attempt
			e.ok(e.RunnerInputs(ctx, f.ra, jNextMix.ID, RunnerInputsAck{Attempt: &att, Delivered: ids}))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, jNextMix.ID, RunnerEndInput{Attempt: jNextMix.Attempt, Outcome: "done"}))
		mixAfter := must(e.IssueJobs(ctx, e.owner, isMix.ID))(t)
		var resumeMix AgentJob
		for _, j := range mixAfter {
			if j.ID != jMix.ID && j.ID != jNextMix.ID {
				resumeMix = j
			}
		}
		if resumeMix.ID == "" || resumeMix.State != jobQueued || resumeMix.Reason != "resume" || resumeMix.Detail != waitBlocker {
			t.Fatalf("mix unread: expected queued resume waiting on blocker after follow-up, got %+v", resumeMix)
		}
		e.ok(skip(e.StopJob(ctx, e.owner, resumeMix.ID)))

		// 2. agent_message job that received a delivered self_assigned input owes blocker resume.
		isDel := e.issue("Delivered self_assigned", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", isDel.ID))(t)
		e.sql(`UPDATE agent_jobs SET reason = 'agent_message', detail = '' WHERE issue_id = ?`, isDel.ID)
		pDel := f.poll("inst-owed", nil, 1)
		if len(pDel.Jobs) != 1 || pDel.Jobs[0].Issue.ID != isDel.ID {
			t.Fatalf("delivered self_assigned: expected job for %s, got %+v", isDel.Key, pDel.Jobs)
		}
		jDel := pDel.Jobs[0]
		f.poll("inst-owed", []RunnerRunningRef{{Job: jDel.ID, Attempt: jDel.Attempt}}, 1)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, created_at, delivered_at) VALUES (?, ?, ?, ?, ?)`,
			store.NewID(), jDel.ID, inputKindSelfAssigned, now, now)
		e.ok(e.RunnerEnd(ctx, f.ra, jDel.ID, RunnerEndInput{Attempt: jDel.Attempt, Outcome: "done"}))
		delJobs := must(e.IssueJobs(ctx, e.owner, isDel.ID))(t)
		var nextDel AgentJob
		for _, j := range delJobs {
			if j.ID != jDel.ID {
				nextDel = j
			}
		}
		if nextDel.ID == "" || nextDel.State != jobQueued || nextDel.Reason != "resume" || nextDel.Detail != waitBlocker {
			t.Fatalf("delivered self_assigned: expected queued resume waiting on blocker, got %+v", nextDel)
		}
		e.ok(skip(e.StopJob(ctx, e.owner, nextDel.ID)))

		// 3. Merged branch keeps unread self_assigned (alone and mixed with agent_message) and maps it to reason assigned.
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at) VALUES ('ga-ow', ?, 'token', 1, 'org', 's', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES ('gr-ow', ?, 'ga-ow', 1, 'org/repo', 'main', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled_at, created_at) VALUES ('pr-ow', ?, 'gr-ow', 1, 1)`, e.p.ID)
		for _, tc := range []struct {
			name     string
			branch   string
			prNumber int
			withMsg  bool
		}{
			{"only self_assigned", "feat/sa-only", 101, false},
			{"self_assigned with agent_message", "feat/sa-mix", 102, true},
		} {
			isM := e.issue("Merged "+tc.name, IssueInput{AssigneeID: &f.bot.UserID})
			e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, branch, base, state, fork, changed_at, created_at)
				VALUES (?, 'gr-ow', ?, 'Merged PR', 'https://example.com/pr', ?, 'main', 'merged', FALSE, ?, ?)`,
				store.NewID(), tc.prNumber, tc.branch, now, now)
			e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, created_at)
				VALUES ('gr-ow', ?, ?, ?, ?)`, tc.prNumber, isM.ID, tc.branch, now)
			pm := f.poll("inst-owed", nil, 1)
			if len(pm.Jobs) != 1 || pm.Jobs[0].Issue.ID != isM.ID {
				t.Fatalf("%s: expected job for %s, got %+v", tc.name, isM.Key, pm.Jobs)
			}
			jm := pm.Jobs[0]
			f.poll("inst-owed", []RunnerRunningRef{{Job: jm.ID, Attempt: jm.Attempt}}, 1)
			e.sql(`UPDATE agent_jobs SET repo_id = 'gr-ow', branch = ? WHERE id = ?`, tc.branch, jm.ID)
			if tc.withMsg {
				e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES (?, ?, 'agent_message', 'ping', ?)`, store.NewID(), jm.ID, now)
			}
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, created_at) VALUES (?, ?, ?, ?)`, store.NewID(), jm.ID, inputKindSelfAssigned, now)
			e.ok(e.RunnerEnd(ctx, f.ra, jm.ID, RunnerEndInput{Attempt: jm.Attempt, Outcome: "failed"}))
			mJobs := must(e.IssueJobs(ctx, e.owner, isM.ID))(t)
			var nextM AgentJob
			for _, j := range mJobs {
				if j.ID != jm.ID {
					nextM = j
				}
			}
			if nextM.ID == "" || nextM.State != jobQueued || nextM.Reason != "assigned" || nextM.Branch != "" {
				t.Fatalf("%s: expected queued assigned next job with empty branch, got %+v", tc.name, nextM)
			}
			e.ok(skip(e.StopJob(ctx, e.owner, nextM.ID)))
		}
	})
}

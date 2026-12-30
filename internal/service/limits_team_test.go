package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestTokenLimitsAndMonotonicUsage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LimitBox", worksForOwner)
		e.sql(`UPDATE users SET time_zone = 'Europe/Istanbul' WHERE id = ?`, e.owner.UserID)
		defSetup := must(e.AgentSetup(ctx, e.owner, f.bot.UserID))(t)
		if defSetup.MaxJobTokens != 3_000_000 || defSetup.MaxDayTokens != 15_000_000 {
			t.Fatalf("unexpected default setup token limits: %+v", defSetup)
		}
		defProj := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if defProj.AgentsMonthTokens != 100_000_000 {
			t.Fatalf("unexpected default project token limit: %d", defProj.AgentsMonthTokens)
		}

		// Set tight job, daily and monthly caps; cache_read must never count toward them.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60,
			MaxJobTokens: ptr(int64(100)), MaxDayTokens: ptr(int64(150)), Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMonthTokens: ptr(int64(220))}))(t)

		// 1. Job limit stops the running job and ignores cache_read and duplicate reports.
		is1 := e.issue("First job", IssueInput{AssigneeID: &f.bot.UserID})
		poll := f.poll("i1", nil, 1)
		if len(poll.Jobs) != 1 {
			t.Fatalf("expected 1 job, got %d", len(poll.Jobs))
		}
		j1 := poll.Jobs[0]
		f.poll("i1", []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}, 0)

		usageBelow := []UsageLine{{Model: "m1", Tokens: Tokens{Input: 40, CacheWrite: 20, CacheRead: 999_999, Output: 10}}}
		e.ok(e.RunnerSteps(ctx, f.ra, j1.ID, RunnerStepsInput{Attempt: j1.Attempt, Usage: usageBelow}))
		// Repeat same report and a smaller report: counted tokens stay at 70, cache_read stays at 999999.
		e.ok(e.RunnerSteps(ctx, f.ra, j1.ID, RunnerStepsInput{Attempt: j1.Attempt, Usage: usageBelow}))
		e.ok(e.RunnerSteps(ctx, f.ra, j1.ID, RunnerStepsInput{Attempt: j1.Attempt, Usage: []UsageLine{{Model: "m1", Tokens: Tokens{Input: 5, Output: 5}}}}))
		got1 := must(e.Job(ctx, e.owner, j1.ID))(t)
		if got1.State != jobRunning || got1.TokensUsed != 70 || got1.CacheReadTokens != 999_999 {
			t.Fatalf("unexpected job1 after below-limit usage: state=%s used=%d cache=%d", got1.State, got1.TokensUsed, got1.CacheReadTokens)
		}

		// Exceeding job cap (100) stops job1 via normal stop with a clear detail.
		err := e.RunnerSteps(ctx, f.ra, j1.ID, RunnerStepsInput{
			Attempt: j1.Attempt,
			Usage:   []UsageLine{{Model: "m1", Tokens: Tokens{Input: 70, CacheWrite: 20, CacheRead: 1_000_000, Output: 20}}},
		})
		e.refused(err, codeStopped)
		got1 = must(e.Job(ctx, e.owner, j1.ID))(t)
		if got1.State != jobStopped || !strings.Contains(got1.Detail, "Job token limit reached") || got1.TokensUsed != 110 {
			t.Fatalf("expected stopped job1 for job limit, got state=%s detail=%q used=%d", got1.State, got1.Detail, got1.TokensUsed)
		}
		is1After := must(e.Issue(ctx, e.owner, is1.ID))(t)
		if deref(is1After.AgentState) != agentStopped {
			t.Fatalf("expected issue1 agent_state stopped, got %q", deref(is1After.AgentState))
		}

		// 2. Daily limit stops job2 (110 + 50 = 160 >= 150) and blocks job3 until limit raised or next day in owner zone.
		is2 := e.issue("Second job", IssueInput{AssigneeID: &f.bot.UserID})
		poll = f.poll("i1", nil, 1)
		if len(poll.Jobs) != 1 || poll.Jobs[0].Issue.ID != is2.ID {
			t.Fatalf("expected job2, got %+v", poll.Jobs)
		}
		j2 := poll.Jobs[0]
		f.poll("i1", []RunnerRunningRef{{Job: j2.ID, Attempt: j2.Attempt}}, 0)
		err = e.RunnerSteps(ctx, f.ra, j2.ID, RunnerStepsInput{
			Attempt: j2.Attempt,
			Usage:   []UsageLine{{Model: "m1", Tokens: Tokens{Input: 40, Output: 10}}},
		})
		e.refused(err, codeStopped)
		got2 := must(e.Job(ctx, e.owner, j2.ID))(t)
		if got2.State != jobQueued || got2.WaitCause != waitCauseDayLimit || got2.Detail != waitDayLimit {
			t.Fatalf("expected daily limit requeue on job2, got state=%s cause=%s detail=%q", got2.State, got2.WaitCause, got2.Detail)
		}

		is3 := e.issue("Third job", IssueInput{AssigneeID: &f.bot.UserID})
		j3ID := f.jobID(is3.ID)
		e.pollTimeout = 5 * time.Millisecond
		poll = f.poll("i1", nil, 1)
		if len(poll.Jobs) != 0 {
			t.Fatalf("expected job3 blocked by daily limit, got %d jobs", len(poll.Jobs))
		}
		got3 := must(e.Job(ctx, e.owner, j3ID))(t)
		if got3.Detail != waitDayLimit {
			t.Fatalf("expected waitDayLimit detail, got %q", got3.Detail)
		}

		// Advancing past midnight in Europe/Istanbul (UTC+3: 20:59Z -> 21:01Z) unblocks resumed job2, then job3.
		f.now = time.Date(2026, 12, 25, 21, 1, 0, 0, time.UTC)
		poll = f.poll("i1", nil, 1)
		if len(poll.Jobs) != 1 || poll.Jobs[0].Issue.ID != is2.ID {
			t.Fatalf("expected job2 resumed after Istanbul midnight, got %+v", poll.Jobs)
		}
		j2 = poll.Jobs[0]
		f.poll("i1", []RunnerRunningRef{{Job: j2.ID, Attempt: j2.Attempt}}, 0)
		e.ok(e.RunnerEnd(ctx, f.ra, j2.ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))
		poll = f.poll("i1", nil, 1)
		if len(poll.Jobs) != 1 || poll.Jobs[0].Issue.ID != is3.ID {
			t.Fatalf("expected job3 unblocked after Istanbul midnight, got %d jobs", len(poll.Jobs))
		}
		j3 := poll.Jobs[0]
		f.poll("i1", []RunnerRunningRef{{Job: j3.ID, Attempt: j3.Attempt}}, 0)
		// 160 + 70 = 230 >= monthly cap 220.
		err = e.RunnerSteps(ctx, f.ra, j3.ID, RunnerStepsInput{
			Attempt: j3.Attempt,
			Usage:   []UsageLine{{Model: "m1", Tokens: Tokens{Input: 60, Output: 10}}},
		})
		e.refused(err, codeStopped)
		got3 = must(e.Job(ctx, e.owner, j3.ID))(t)
		if got3.State != jobQueued || got3.WaitCause != waitCauseMonthLimit || got3.Detail != waitMonthLimit {
			t.Fatalf("expected monthly limit requeue on job3, got state=%s cause=%s detail=%q", got3.State, got3.WaitCause, got3.Detail)
		}

		// 3. Raising the monthly limit unblocks resumed job3, then job4 immediately.
		is4 := e.issue("Fourth job", IssueInput{AssigneeID: &f.bot.UserID})
		j4ID := f.jobID(is4.ID)
		poll = f.poll("i1", nil, 1)
		if len(poll.Jobs) != 0 {
			t.Fatalf("expected job4 blocked by monthly limit, got %d jobs", len(poll.Jobs))
		}
		if got4 := must(e.Job(ctx, e.owner, j4ID))(t); got4.Detail != waitMonthLimit {
			t.Fatalf("expected waitMonthLimit detail, got %q", got4.Detail)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMonthTokens: ptr(int64(500))}))(t)
		poll = f.poll("i1", nil, 1)
		if len(poll.Jobs) != 1 || poll.Jobs[0].Issue.ID != is3.ID {
			t.Fatalf("expected job3 resumed after raising monthly limit, got %+v", poll.Jobs)
		}
		j3 = poll.Jobs[0]
		f.poll("i1", []RunnerRunningRef{{Job: j3.ID, Attempt: j3.Attempt}}, 0)
		e.ok(e.RunnerEnd(ctx, f.ra, j3.ID, RunnerEndInput{Attempt: j3.Attempt, Outcome: "done"}))
		poll = f.poll("i1", nil, 1)
		if len(poll.Jobs) != 1 || poll.Jobs[0].Issue.ID != is4.ID {
			t.Fatalf("expected job4 unblocked after raising monthly limit, got %d jobs", len(poll.Jobs))
		}
	})
}

func TestQuietHoursAndRunnerMetrics(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("QuietBox", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)
		e.sql(`UPDATE users SET time_zone = 'Europe/Istanbul' WHERE id = ?`, e.owner.UserID)

		// Overnight quiet hours: Friday 22:00 to Saturday 07:00 Istanbul time.
		qh := QuietHours{Enabled: true, Days: []string{"fri"}, From: "22:00", To: "07:00"}
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{QuietHours: &qh}))(t)

		// 2026-12-25 is a Friday. Start a job at 18:55Z (21:55 Istanbul) before quiet hours.
		f.now = time.Date(2026, 12, 25, 18, 55, 0, 0, time.UTC)
		is1 := e.issue("Running before quiet", IssueInput{AssigneeID: &f.bot.UserID})
		pollResp := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "i1", Version: "2.2.0", Platform: "linux/amd64",
			Programs:      map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:          2,
			DiskUsedBytes: 123456,
			MemoryBytes:   654321,
		}))(t)
		if len(pollResp.Jobs) != 1 || pollResp.Jobs[0].Issue.ID != is1.ID {
			t.Fatalf("expected job1 before quiet hours, got %d", len(pollResp.Jobs))
		}
		j1 := pollResp.Jobs[0]
		f.poll("i1", []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}, 1)

		// Move past midnight into Saturday 06:30 Istanbul (2026-12-26 03:30Z): still in Friday's overnight window!
		f.now = time.Date(2026, 12, 26, 3, 30, 0, 0, time.UTC)
		e.issue("Queued during quiet", IssueInput{AssigneeID: &f.bot.UserID})
		e.pollTimeout = 5 * time.Millisecond
		pollResp = must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance:      "i1",
			Version:       "2.2.0",
			Platform:      "darwin/arm64",
			Programs:      map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Running:       []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}},
			Free:          1,
			DiskUsedBytes: 123456,
			MemoryBytes:   654321,
		}))(t)
		if len(pollResp.Jobs) != 0 || len(pollResp.Stop) != 0 {
			t.Fatalf("expected running job kept and new job blocked during quiet hours, got jobs=%d stop=%d", len(pollResp.Jobs), len(pollResp.Stop))
		}
		runners := must(e.Runners(ctx, e.owner))(t)
		if len(runners) != 1 || runners[0].State != "quiet" || !runners[0].InQuietHours || runners[0].DiskUsedBytes != 123456 || runners[0].MemoryBytes != 654321 {
			t.Fatalf("unexpected runner state/metrics: %+v", runners)
		}

		// Move to Saturday 07:01 Istanbul (04:01Z): quiet hours ended, new job starts.
		f.now = time.Date(2026, 12, 26, 4, 1, 0, 0, time.UTC)
		pollResp = must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance:      "i1",
			Version:       "2.2.0",
			Platform:      "darwin/arm64",
			Programs:      map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Running:       []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}},
			Free:          1,
			DiskUsedBytes: 123456,
			MemoryBytes:   654321,
		}))(t)
		if len(pollResp.Jobs) != 1 {
			t.Fatalf("expected queued job handed out after quiet hours, got %d", len(pollResp.Jobs))
		}
	})
}

func TestTeamTreePermissionsOverridesAndWithdrawal(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LeadBox", worksForMembers)
		other := e.join("Mia Member", "member")
		otherAgent := e.runnerAgent(other, "MiaBot")
		otherCode := must(e.CreateRunnerCode(ctx, other))(t)
		otherRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: otherCode.Code, Name: "MiaBox"}, "192.0.2.9"))(t)
		must(e.SetAgentSetup(ctx, other, otherAgent.UserID, AgentSetupInput{
			RunnerID: &otherRunner.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)

		// Manager creates root node with overrides.
		root := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID, Model: ptr("override-model"), Instructions: ptr("Lead instructions"),
		}))(t)
		if root.EffectiveModel != "override-model" || root.EffectiveInstructions != "Lead instructions" {
			t.Fatalf("unexpected overrides: %+v", root)
		}

		// Second root rejected; duplicate agent in same project rejected.
		worker := e.runnerAgent(e.owner, "WorkerBot")
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		e.refused(skip(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "SecondRoot", AgentID: worker.UserID})), "exists")
		e.refused(skip(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Dup", AgentID: f.bot.UserID, ParentID: &root.ID})), "exists")

		// Same agent allowed in another project.
		p2 := e.project("Second", "SEC")
		must(e.CreateTeamNode(ctx, e.owner, p2.ID, TeamNodeInput{Role: "Lead2", AgentID: f.bot.UserID}))(t)

		// Another person's agent cannot be added to owner's team even with works_for=managers.
		e.refused(skip(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Ext", AgentID: otherAgent.UserID, ParentID: &root.ID})), "forbidden")
		must(e.SetAgentSetup(ctx, other, otherAgent.UserID, AgentSetupInput{
			RunnerID: &otherRunner.Runner.ID, Program: "codex", WorksFor: worksForManagers, MaxMinutes: 60, Enabled: true,
		}))(t)
		e.refused(skip(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Ext", AgentID: otherAgent.UserID, ParentID: &root.ID})), "forbidden")
		e.refused(skip(e.CreateTeamNode(ctx, e.owner, p2.ID, TeamNodeInput{Role: "Ext2", AgentID: otherAgent.UserID, Model: ptr("m")})), "forbidden")

		// Writer sets up their own team with their own agent and overrides.
		e.refused(skip(e.CreateTeamNode(ctx, other, e.p.ID, TeamNodeInput{Role: "Nope", AgentID: otherAgent.UserID, ParentID: &root.ID})), "invalid")
		otherRoot := must(e.CreateTeamNode(ctx, other, e.p.ID, TeamNodeInput{Role: "MiaLead", AgentID: otherAgent.UserID, Model: ptr("owner-model"), Instructions: ptr("Owner secret")}))(t)
		if otherRoot.TeamOf != other.UserID || otherRoot.EffectiveModel != "owner-model" {
			t.Fatalf("expected own team root for other, got %+v", otherRoot)
		}
		// Manager cannot update another person's team node (role, place, or overrides).
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, otherRoot.ID, TeamNodePatch{Instructions: ptr("nope")})), "forbidden")
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, otherRoot.ID, TeamNodePatch{Role: ptr("Hijack")})), "forbidden")
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, otherRoot.ID, TeamNodePatch{Position: ptr(int64(9))})), "forbidden")
		// Manager cannot swap root's agent to another person's agent.
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, root.ID, TeamNodePatch{AgentID: &otherAgent.UserID})), "forbidden")

		// Non-owner reader (even a manager) sees role, agent, program and place without overrides.
		otherReadsOwner := must(e.TeamNodes(ctx, other, e.p.ID, e.owner.UserID))(t)
		if len(otherReadsOwner) != 1 || otherReadsOwner[0].ID != root.ID {
			t.Fatalf("expected 1 node in owner team, got %+v", otherReadsOwner)
		}
		n := otherReadsOwner[0]
		if n.Model != nil || n.Effort != nil || n.Instructions != nil || n.EffectiveModel != "" || n.EffectiveEffort != "" || n.EffectiveInstructions != "" {
			t.Fatalf("expected non-owner reader not to see overrides on root, got %+v", n)
		}
		if n.Role != "Lead" || n.AgentID != f.bot.UserID || n.EffectiveProgram == "" {
			t.Fatalf("expected role, agent and program visible, got %+v", n)
		}
		ownerReadsOther := must(e.TeamNodes(ctx, e.owner, e.p.ID, other.UserID))(t)
		if len(ownerReadsOther) != 1 || ownerReadsOther[0].EffectiveInstructions != "" || ownerReadsOther[0].EffectiveModel != "" {
			t.Fatalf("expected manager not to see overrides on another person's team, got %+v", ownerReadsOther)
		}
		otherOwn := must(e.TeamNodes(ctx, other, e.p.ID, ""))(t)
		if len(otherOwn) != 1 || otherOwn[0].EffectiveInstructions != "Owner secret" || otherOwn[0].EffectiveModel != "owner-model" {
			t.Fatalf("expected agent owner to see own node overrides, got %+v", otherOwn)
		}

		// Child in owner's team and cycle rejected.
		childNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: worker.UserID, ParentID: &root.ID}))(t)
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, root.ID, TeamNodePatch{ParentID: &childNode.ID})), "invalid")

		// Manager may delete another person's team node.
		e.ok(e.DeleteTeamNode(ctx, e.owner, e.p.ID, otherRoot.ID))
		if got := must(e.TeamNodes(ctx, other, e.p.ID, ""))(t); len(got) != 0 {
			t.Fatalf("expected other team empty after manager removal, got %+v", got)
		}

		// Verify owner's tree intact and node override applies on handoff.
		nodes := must(e.TeamNodes(ctx, e.owner, e.p.ID, ""))(t)
		if len(nodes) != 2 {
			t.Fatalf("expected 2 nodes in owner team, got %d: %+v", len(nodes), nodes)
		}
		e.issue("Override test", IssueInput{AssigneeID: &f.bot.UserID})
		poll := f.poll("i1", nil, 1)
		if len(poll.Jobs) != 1 || poll.Jobs[0].Model != "override-model" || poll.Jobs[0].Instructions != "Lead instructions" {
			t.Fatalf("expected node override on handoff, got %+v", poll.Jobs)
		}
	})
}

func TestDelegationNoCirclesAndBatchedSubIssueWake(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("TeamBox", worksForOwner)
		worker := e.runnerAgent(e.owner, "WorkerBot")
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: worker.UserID, ParentID: &leadNode.ID}))(t)

		// Lead creates parent and sub-issues; assigning down starts worker.
		parent := e.issue("Epic goal", IssueInput{AssigneeID: &f.bot.UserID})
		parentJob := f.poll("i1", nil, 1).Jobs[0]
		f.poll("i1", []RunnerRunningRef{{Job: parentJob.ID, Attempt: parentJob.Attempt}}, 0)
		e.ok(e.RunnerEnd(ctx, f.ra, parentJob.ID, RunnerEndInput{Attempt: parentJob.Attempt, Outcome: "done"}))

		c1 := must(e.CreateIssue(ctx, f.bot, e.p.ID, IssueInput{Title: ptr("Sub 1"), ParentID: &parent.ID, AssigneeID: &worker.UserID}))(t)
		c2 := must(e.CreateIssue(ctx, f.bot, e.p.ID, IssueInput{Title: ptr("Sub 2"), ParentID: &parent.ID, AssigneeID: &worker.UserID}))(t)
		c3 := must(e.CreateIssue(ctx, f.bot, e.p.ID, IssueInput{Title: ptr("Sub 3"), ParentID: &parent.ID, AssigneeID: &worker.UserID}))(t)

		if len(must(e.IssueJobs(ctx, e.owner, c1.ID))(t)) != 1 {
			t.Fatalf("expected lead assignment to queue job for worker on c1")
		}
		// Upward assignment or mention between team agents does NOT wake.
		e.issue("Reverse assign", IssueInput{Title: ptr("Nope")})
		rev := must(e.CreateIssue(ctx, worker, e.p.ID, IssueInput{Title: ptr("Upward"), AssigneeID: &f.bot.UserID}))(t)
		if jobs := must(e.IssueJobs(ctx, e.owner, rev.ID))(t); len(jobs) != 0 {
			t.Fatalf("expected upward assignment not to wake lead, got %d jobs", len(jobs))
		}

		// Two sub-issues finishing while parent has no running job collapse into ONE queued job with two inputs.
		doneStatus := e.p.status("Done")
		must(e.UpdateIssue(ctx, worker, c1.ID, IssueInput{StatusID: &doneStatus}))(t)
		must(e.UpdateIssue(ctx, worker, c2.ID, IssueInput{StatusID: &doneStatus}))(t)

		pJobs := must(e.IssueJobs(ctx, e.owner, parent.ID))(t)
		openCount := 0
		var openJobID string
		for _, j := range pJobs {
			if j.State == jobQueued {
				openCount++
				openJobID = j.ID
			}
		}
		if openCount != 1 {
			t.Fatalf("expected 1 batched queued job on parent, got %d (%+v)", openCount, pJobs)
		}
		var inputCount int
		e.ok(e.DB.Q().Get(ctx, &inputCount, `SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'child_done'`, openJobID))
		if inputCount != 2 {
			t.Fatalf("expected 2 child_done inputs on batched job, got %d", inputCount)
		}
		poll := f.poll("i1", nil, 1)
		var foundPrompt string
		for _, rj := range poll.Jobs {
			if rj.ID == openJobID {
				foundPrompt = rj.Prompt
			}
		}
		if !strings.Contains(foundPrompt, "Finished: "+c1.Key+", "+c2.Key) || !strings.Contains(foundPrompt, "Still open: "+c3.Key) {
			t.Fatalf("expected finished/open summary in prompt, got %q", foundPrompt)
		}
	})
}

func TestRemoveTopTeamNodeWithThreeChildrenAndDeletes(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		// Remove top node with 3 children via DeleteTeamNode, then delete the human owner.
		p2 := e.project("DelProj", "DL")
		mia := e.join("Mia", "member")
		miaCode := must(e.CreateRunnerCode(ctx, mia))(t)
		miaRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: miaCode.Code, Name: "MiaDelBox"}, "192.0.2.5"))(t)
		miaRoot := e.runnerAgent(mia, "MiaRoot")
		m2, m3, m4 := e.runnerAgent(mia, "MiaC1"), e.runnerAgent(mia, "MiaC2"), e.runnerAgent(mia, "MiaC3")
		must(e.SetAgentSetup(ctx, mia, miaRoot.UserID, AgentSetupInput{
			RunnerID: &miaRunner.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		r2 := must(e.CreateTeamNode(ctx, mia, p2.ID, TeamNodeInput{Role: "Lead", AgentID: miaRoot.UserID}))(t)
		must(e.CreateTeamNode(ctx, mia, p2.ID, TeamNodeInput{Role: "C1", AgentID: m2.UserID, ParentID: &r2.ID}))(t)
		must(e.CreateTeamNode(ctx, mia, p2.ID, TeamNodeInput{Role: "C2", AgentID: m3.UserID, ParentID: &r2.ID}))(t)
		must(e.CreateTeamNode(ctx, mia, p2.ID, TeamNodeInput{Role: "C3", AgentID: m4.UserID, ParentID: &r2.ID}))(t)
		e.ok(e.DeleteTeamNode(ctx, e.owner, p2.ID, r2.ID))
		p2Nodes := must(e.TeamNodes(ctx, e.owner, p2.ID, mia.UserID))(t)
		if len(p2Nodes) != 3 {
			t.Fatalf("expected 3 nodes left after manager removing Mia root, got %d: %+v", len(p2Nodes), p2Nodes)
		}
		p2Roots := 0
		var newRootID string
		for _, n := range p2Nodes {
			if n.ParentID == nil {
				p2Roots++
				newRootID = n.ID
			}
		}
		if p2Roots != 1 {
			t.Fatalf("expected 1 root after removing Mia root, got %d: %+v", p2Roots, p2Nodes)
		}
		for _, n := range p2Nodes {
			if n.ID != newRootID && deref(n.ParentID) != newRootID {
				t.Fatalf("expected child %s reparented to %s, got %q", n.ID, newRootID, deref(n.ParentID))
			}
		}
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.removeUser(ctx, q, e.owner, mia.UserID)
		}))
		if left := must(e.TeamNodes(ctx, e.owner, p2.ID, mia.UserID))(t); len(left) != 0 {
			t.Fatalf("expected Mia's team removed after deleting Mia, got %+v", left)
		}

		// Removing an agent owner from the workspace drops their team cleanly.
		p3 := e.project("LeaveProj", "LV")
		gus := e.join("Gus", "member")
		gusCode := must(e.CreateRunnerCode(ctx, gus))(t)
		gusRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: gusCode.Code, Name: "GusBox"}, "192.0.2.6"))(t)
		gusRoot := e.runnerAgent(gus, "GusRoot")
		must(e.SetAgentSetup(ctx, gus, gusRoot.UserID, AgentSetupInput{
			RunnerID: &gusRunner.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, gus, p3.ID, TeamNodeInput{Role: "Lead", AgentID: gusRoot.UserID}))(t)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, gus.UserID))
		p3Nodes := must(e.TeamNodes(ctx, e.owner, p3.ID, gus.UserID))(t)
		if len(p3Nodes) != 0 {
			t.Fatalf("expected Gus's team removed after workspace removal, got %d: %+v", len(p3Nodes), p3Nodes)
		}
	})
}

func TestProjectTalkReadOnlyAndAccess(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("TalkBox", worksForOwner)
		member := e.join("Mia Member", "member")
		viewer := e.join("Vic Viewer", "viewer")

		// Member may not start owner-only agent talk; viewer may not write in the project.
		e.refused(skip(e.PostTalkMessage(ctx, member, e.p.ID, f.bot.UserID, "Hi")), "forbidden")
		e.refused(skip(e.PostTalkMessage(ctx, viewer, e.p.ID, f.bot.UserID, "Hi")), "forbidden")

		memberSub := e.Live.Subscribe(member.UserID, 0)
		defer e.Live.Unsubscribe(memberSub)
		viewerSub := e.Live.Subscribe(viewer.UserID, 0)
		defer e.Live.Unsubscribe(viewerSub)

		j := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "What is open?"))(t)
		if j.IssueID != nil || j.TalkID == nil {
			t.Fatalf("expected talk job with nil issue_id, got %+v", j)
		}

		// Non-owner writer, viewer, and admin may not read or write the owner's talk.
		msgs := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, "", 50))(t)
		if len(msgs) != 1 || msgs[0].Body != "What is open?" {
			t.Fatalf("unexpected talk messages: %+v", msgs)
		}
		admin := e.join("Ada Admin", "admin")
		for _, nonOwner := range []Actor{member, viewer, admin} {
			if talks := must(e.ProjectTalks(ctx, nonOwner, e.p.ID))(t); len(talks) != 0 {
				t.Fatalf("expected non-owner to see no talks, got %d", len(talks))
			}
			e.refused(skip(e.ProjectTalk(ctx, nonOwner, e.p.ID, f.bot.UserID)), "forbidden")
			e.refused(skip(e.TalkJobs(ctx, nonOwner, e.p.ID, f.bot.UserID)), "forbidden")
			e.refused(skip(e.TalkMessages(ctx, nonOwner, e.p.ID, f.bot.UserID, "", 50)), "forbidden")
			e.refused(skip(e.PostTalkMessage(ctx, nonOwner, e.p.ID, f.bot.UserID, "Nope")), "forbidden")
			e.refused(skip(e.Job(ctx, nonOwner, j.ID)), "forbidden")
			e.refused(skip(e.JobSteps(ctx, nonOwner, j.ID, 0)), "forbidden")
			e.refused(skip(e.JobSummary(ctx, nonOwner, j.ID)), "forbidden")
			e.refused(skip(e.MessageJob(ctx, nonOwner, j.ID, "Nope")), "forbidden")
			e.refused(skip(e.RetryJob(ctx, nonOwner, j.ID)), "forbidden")
			e.refused(skip(e.StopJob(ctx, nonOwner, j.ID)), "forbidden")
		}

		// Runner handoff gives no repo, local rights, and a project-limited read+write API key (no delete).
		poll := f.poll("i1", nil, 1)
		if len(poll.Jobs) != 1 {
			t.Fatalf("expected 1 talk job, got %d", len(poll.Jobs))
		}
		rj := poll.Jobs[0]
		if rj.Repo != nil || rj.Project.Rights != rightsLocal {
			t.Fatalf("expected no repo and local rights for talk, got repo=%+v rights=%q", rj.Repo, rj.Project.Rights)
		}
		if !strings.Contains(rj.Prompt, "create issues") || !strings.Contains(rj.Prompt, "team below") || !strings.Contains(rj.Prompt, "only a person can decide") {
			t.Fatalf("unexpected talk prompt: %q", rj.Prompt)
		}
		talkActor := must(e.KeyActor(ctx, rj.Key, "mcp", ""))(t)
		if !talkActor.allows(ScopeRead) || !talkActor.allows(ScopeWrite) || talkActor.allows(ScopeDelete) || !talkActor.limited() {
			t.Fatalf("expected project-limited read+write key (no delete) for talk, got scopes=%v projects=%v", talkActor.Scopes, talkActor.Projects)
		}
		e.ok(e.RunnerSteps(ctx, f.ra, rj.ID, RunnerStepsInput{
			Attempt: rj.Attempt,
			Steps:   []RunnerStepInput{{Seq: 1, Kind: "text", Body: "Two issues are open."}},
		}))
		steps := must(e.JobSteps(ctx, e.owner, rj.ID, 0))(t)
		if len(steps) != 1 || steps[0].Body != "Two issues are open." {
			t.Fatalf("unexpected talk steps: %+v", steps)
		}
		select {
		case m := <-memberSub.C:
			t.Fatalf("non-owner writer must not receive talk live message, got %+v", m)
		default:
		}
		select {
		case m := <-viewerSub.C:
			t.Fatalf("viewer must not receive talk live message, got %+v", m)
		default:
		}

		// Agent owner who is a viewer can still read their agent's talk and receive live updates,
		// but cannot post to the talk without write rights.
		viewerOwner := e.join("Vera Owner", "member")
		voCode := must(e.CreateRunnerCode(ctx, viewerOwner))(t)
		voRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: voCode.Code, Name: "VeraBox"}, "192.0.2.8"))(t)
		voBot := e.runnerAgent(viewerOwner, "VeraBot")
		must(e.SetAgentSetup(ctx, viewerOwner, voBot.UserID, AgentSetupInput{
			RunnerID: &voRunner.Runner.ID, Program: "codex", WorksFor: worksForMembers, MaxMinutes: 60, Enabled: true,
		}))(t)
		voJob := must(e.PostTalkMessage(ctx, viewerOwner, e.p.ID, voBot.UserID, "Hello VeraBot"))(t)
		must(e.UpdateMember(ctx, e.owner, e.ws.ID, viewerOwner.UserID, MemberInput{Role: ptr("viewer")}))(t)
		voSub := e.Live.Subscribe(viewerOwner.UserID, 0)
		defer e.Live.Unsubscribe(voSub)
		e.refused(skip(e.PostTalkMessage(ctx, viewerOwner, e.p.ID, voBot.UserID, "No write")), "forbidden")
		e.refused(skip(e.PostTalkMessage(ctx, member, e.p.ID, voBot.UserID, "Not owner")), "forbidden")
		if talks := must(e.ProjectTalks(ctx, viewerOwner, e.p.ID))(t); len(talks) != 1 || talks[0].AgentID != voBot.UserID {
			t.Fatalf("expected agent owner viewer to see own agent talk, got %+v", talks)
		}
		if got := must(e.TalkMessages(ctx, viewerOwner, e.p.ID, voBot.UserID, "", 50))(t); len(got) != 1 {
			t.Fatalf("expected agent owner viewer to read own agent talk messages, got %d", len(got))
		}
		_ = must(e.Job(ctx, viewerOwner, voJob.ID))(t)
		_ = must(e.JobSteps(ctx, viewerOwner, voJob.ID, 0))(t)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.publishJobTarget(ctx, q, voJob.ID, nil, voJob.TalkID, e.p.ID, "job.changed", nil)
		}))
		select {
		case m := <-voSub.C:
			if m.TalkID != *voJob.TalkID {
				t.Fatalf("expected owner viewer live message for talk %s, got %+v", *voJob.TalkID, m)
			}
		default:
			t.Fatalf("expected agent owner viewer to receive live message for own talk")
		}

		// Pagination: newest messages come back first, with before=<id> to go back past 200 messages.
		now := f.now.UnixMilli()
		for i := 1; i <= 205; i++ {
			id := store.NewID()
			e.ok(e.DB.Q().Insert(ctx, "agent_job_inputs", "id, job_id, kind, author_id, body, created_at",
				id, j.ID, "message", e.owner.UserID, fmt.Sprintf("msg-%03d", i), now+int64(i)))
		}
		page1 := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, "", 200))(t)
		if len(page1) != 200 || page1[0].Body != "msg-205" || page1[199].Body != "msg-006" {
			t.Fatalf("unexpected newest page of talk messages: len=%d first=%q last=%q", len(page1), page1[0].Body, page1[len(page1)-1].Body)
		}
		page2 := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, page1[len(page1)-1].ID, 200))(t)
		if len(page2) != 6 || page2[0].Body != "msg-005" || page2[5].Body != "What is open?" {
			t.Fatalf("unexpected older page of talk messages: len=%d first=%q last=%q", len(page2), page2[0].Body, page2[len(page2)-1].Body)
		}
	})
}

func TestProposalsLimitAcceptAndRefuse(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("PropBox", worksForOwner)
		worker := e.runnerAgent(e.owner, "WorkerBot")
		root := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: worker.UserID, ParentID: &root.ID}))(t)

		// Non-root agent and read-only key cannot propose.
		e.refused(skip(e.ProposeAgent(ctx, worker, e.p.ID, AgentProposalInput{Role: "QA", Program: "codex"})), "forbidden")
		readKey := f.bot
		readKey.KeyID = "test-read-key"
		readKey.Scopes = []string{ScopeRead}
		e.refused(skip(e.ProposeAgent(ctx, readKey, e.p.ID, AgentProposalInput{Role: "QA", Program: "codex"})), "forbidden")

		member := e.join("Mia Member", "member")
		writeKey := f.bot
		writeKey.KeyID = "test-write-key"
		writeKey.Scopes = []string{ScopeRead, ScopeWrite}
		var first AgentProposal
		for i := 0; i < 5; i++ {
			p := must(e.ProposeAgent(ctx, writeKey, e.p.ID, AgentProposalInput{
				Role: "Role " + string(rune('A'+i)), Program: "codex", Model: "gpt-5", Instructions: "Secret instructions", Reason: "Need help",
			}))(t)
			if i == 0 {
				first = p
			}
		}
		// Non-owner does not see another person's proposals.
		memberProps := must(e.AgentProposals(ctx, member, e.p.ID, "open"))(t)
		if len(memberProps) != 0 {
			t.Fatalf("expected non-owner not to see owner proposals, got %+v", memberProps)
		}
		ownerProps := must(e.AgentProposals(ctx, e.owner, e.p.ID, "open"))(t)
		if len(ownerProps) != 5 || ownerProps[0].Instructions != "Secret instructions" {
			t.Fatalf("expected proposal instructions visible to owner, got %+v", ownerProps[0])
		}
		// 6th open proposal refused for owner's team.
		e.refused(skip(e.ProposeAgent(ctx, writeKey, e.p.ID, AgentProposalInput{Role: "Sixth", Program: "codex"})), "wrong_state")
		// Non-owner cannot accept or refuse owner's proposal.
		e.refused(skip(e.AcceptAgentProposal(ctx, member, e.p.ID, first.ID, AcceptProposalInput{})), "forbidden")
		e.refused(skip(e.RefuseAgentProposal(ctx, member, e.p.ID, first.ID)), "forbidden")

		// Accepting creates agent, setup and child node under root with acceptor's runner.
		accepted := must(e.AcceptAgentProposal(ctx, e.owner, e.p.ID, first.ID, AcceptProposalInput{}))(t)
		if accepted.Proposal.State != "accepted" || deref(accepted.Setup.RunnerID) != f.runner.ID || deref(accepted.Node.ParentID) != root.ID {
			t.Fatalf("unexpected accepted proposal: %+v", accepted)
		}
		// Refusing another proposal leaves no agent.
		open := must(e.AgentProposals(ctx, e.owner, e.p.ID, "open"))(t)
		if len(open) != 4 {
			t.Fatalf("expected 4 open proposals, got %d", len(open))
		}
		refused := must(e.RefuseAgentProposal(ctx, e.owner, e.p.ID, open[0].ID))(t)
		if refused.State != "refused" || refused.AgentID != nil {
			t.Fatalf("unexpected refused proposal: %+v", refused)
		}
	})
}

func TestPlannedWorkRecurrenceAndSkipWhenOpen(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("PlanBox", worksForOwner)
		now := time.Date(2026, 12, 25, 8, 55, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.sql(`UPDATE users SET time_zone = 'UTC' WHERE id = ?`, e.owner.UserID)

		pw := must(e.CreatePlannedWork(ctx, e.owner, e.p.ID, PlannedWorkInput{
			Title: "Daily triage", Description: "Check open items", AgentID: &f.bot.UserID,
			Date: "2026-12-25", Time: "09:00", Recurrence: ptr("1d"),
		}))(t)

		// Before 09:00 nothing is created.
		e.ok(e.RunPlannedWork(ctx, now))
		if cur := must(e.PlannedWorks(ctx, e.owner, e.p.ID))(t); cur[0].LastIssueID != nil {
			t.Fatalf("expected no issue before due time, got %v", *cur[0].LastIssueID)
		}

		// At 09:00 first issue is created and assigned to bot.
		now = time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
		e.ok(e.RunPlannedWork(ctx, now))
		list := must(e.PlannedWorks(ctx, e.owner, e.p.ID))(t)
		if list[0].LastIssueID == nil || list[0].NextRunDate != "2026-12-26" {
			t.Fatalf("unexpected planned work after first run: %+v", list[0])
		}
		firstID := *list[0].LastIssueID

		// Next day while first issue is still open: skipped!
		now = time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
		e.ok(e.RunPlannedWork(ctx, now))
		list = must(e.PlannedWorks(ctx, e.owner, e.p.ID))(t)
		if deref(list[0].LastIssueID) != firstID || list[0].LastSkippedAt == nil || list[0].NextRunDate != "2026-12-27" {
			t.Fatalf("expected run skipped while first issue open: %+v", list[0])
		}

		// Close first issue; next day creates a new one.
		doneStatus := e.p.status("Done")
		must(e.UpdateIssue(ctx, e.owner, firstID, IssueInput{StatusID: &doneStatus}))(t)
		now = time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
		e.ok(e.RunPlannedWork(ctx, now))
		list = must(e.PlannedWorks(ctx, e.owner, e.p.ID))(t)
		if list[0].LastIssueID == nil || *list[0].LastIssueID == firstID {
			t.Fatalf("expected second issue created after first closed: %+v", list[0])
		}
		secondID := *list[0].LastIssueID

		// Switch off via PATCH.
		off := must(e.UpdatePlannedWork(ctx, e.owner, e.p.ID, pw.ID, PlannedWorkPatch{Enabled: ptr(false)}))(t)
		if off.Enabled {
			t.Fatalf("expected planned work disabled")
		}
		now = time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
		e.ok(e.RunPlannedWork(ctx, now))
		list = must(e.PlannedWorks(ctx, e.owner, e.p.ID))(t)
		if deref(list[0].LastIssueID) != secondID {
			t.Fatalf("disabled planned work should not run: got %s, want %s", deref(list[0].LastIssueID), secondID)
		}

		// A failing entry does not block later due entries, and last_run_at is only recorded when the issue exists.
		bad := must(e.CreatePlannedWork(ctx, e.owner, e.p.ID, PlannedWorkInput{
			Title: "Will fail", Date: "2026-12-29", Time: "08:00",
		}))(t)
		good := must(e.CreatePlannedWork(ctx, e.owner, e.p.ID, PlannedWorkInput{
			Title: "Should still run", Date: "2026-12-29", Time: "08:30",
		}))(t)
		e.sql(`UPDATE planned_work SET title = '', template_id = NULL WHERE id = ?`, bad.ID)
		now = time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
		e.ok(e.RunPlannedWork(ctx, now))
		for _, item := range must(e.PlannedWorks(ctx, e.owner, e.p.ID))(t) {
			if item.ID == bad.ID && (item.LastIssueID != nil || item.LastRunAt != nil) {
				t.Fatalf("failed planned work must not record last_run_at or last_issue_id: %+v", item)
			}
			if item.ID == good.ID && (item.LastIssueID == nil || item.LastRunAt == nil) {
				t.Fatalf("later planned work should have run despite earlier failure: %+v", item)
			}
		}
	})
}

func TestTeamNodeHasSetupAndFirstSaveEnabled(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.runnerAgent(e.owner, "Fresh Bot")
		node := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role:    "Fresh",
			AgentID: bot.UserID,
		}))(t)
		if node.HasSetup || node.SetupEnabled {
			t.Fatalf("new team node must have has_setup=false and setup_enabled=false, got %+v", node)
		}

		must(e.SetAgentSetup(ctx, e.owner, bot.UserID, AgentSetupInput{
			Program: "claude code", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		nodes := must(e.TeamNodes(ctx, e.owner, e.p.ID, ""))(t)
		if len(nodes) != 1 || !nodes[0].HasSetup || !nodes[0].SetupEnabled {
			t.Fatalf("expected enabled setup on node after first save, got %+v", nodes)
		}

		must(e.SetAgentSetup(ctx, e.owner, bot.UserID, AgentSetupInput{
			Program: "claude code", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: false,
		}))(t)
		nodes = must(e.TeamNodes(ctx, e.owner, e.p.ID, ""))(t)
		if len(nodes) != 1 || !nodes[0].HasSetup || nodes[0].SetupEnabled {
			t.Fatalf("disabled existing setup must remain has_setup=true, setup_enabled=false, got %+v", nodes)
		}
	})
}

func TestLongStepTitleIsCut(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LongTitleBox", worksForOwner)
		must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Hello"))(t)
		job := f.poll("i-title", nil, 1).Jobs[0]
		e.ok(e.RunnerSteps(ctx, f.ra, job.ID, RunnerStepsInput{Attempt: job.Attempt, Steps: []RunnerStepInput{
			{Seq: 1, Kind: "tool", Title: "Bash: " + strings.Repeat("é", 230)},
		}}))
		steps := must(e.JobSteps(ctx, e.owner, job.ID, 0))(t)
		if len(steps) != 1 || len([]rune(steps[0].Title)) != 200 || !strings.HasPrefix(steps[0].Title, "Bash: é") {
			t.Fatalf("a long title must be cut, not dropped: %+v", steps)
		}
	})
}

func TestTalkMessagesEmptyAndNotFound(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("EmptyTalkBox", worksForOwner)
		member := e.join("Mia Writer", "member")
		viewer := e.join("Vik Viewer", "viewer")
		outsider := e.join("Oto Outsider", "member")
		other := e.agent(e.owner, "OutsideBot")

		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		e.ok(e.DB.Q().Exec(ctx, `DELETE FROM workspace_members WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, outsider.UserID))

		// Team agent before the first message returns an empty list only for its owner.
		e.refused(skip(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, "", 50)), "forbidden")
		e.refused(skip(e.TalkJobs(ctx, member, e.p.ID, f.bot.UserID)), "forbidden")
		if got := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, "", 50))(t); len(got) != 0 {
			t.Fatalf("expected empty talk list for agent owner, got %+v", got)
		}
		if got := must(e.TalkJobs(ctx, e.owner, e.p.ID, f.bot.UserID))(t); len(got) != 0 {
			t.Fatalf("expected no talk jobs, got %+v", got)
		}
		e.refused(skip(e.TalkJobs(ctx, e.owner, e.p.ID, other.UserID)), "not_found")
		// Viewer who does not own the agent is still refused.
		e.refused(skip(e.TalkMessages(ctx, viewer, e.p.ID, f.bot.UserID, "", 50)), "forbidden")
		// Agent outside the team and callers without project access stay 404.
		e.refused(skip(e.TalkMessages(ctx, e.owner, e.p.ID, other.UserID, "", 50)), "not_found")
		e.refused(skip(e.TalkMessages(ctx, outsider, e.p.ID, f.bot.UserID, "", 50)), "not_found")
	})
}

func TestAgentJobModelAndEffort(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("ModelEffortBox", worksForMembers)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "claude code", Model: "configured-model", Effort: "high", WorksFor: worksForMembers, MaxMinutes: 60, Enabled: true,
		}))(t)
		j := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Check status"))(t)
		if j.Model != "" || j.Effort != "high" {
			t.Fatalf("expected empty actual model and setup effort high, got model=%q effort=%q", j.Model, j.Effort)
		}

		// Record helper and main usage rows; model must come from helper=false only.
		now := f.now.UnixMilli()
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			_, err := saveAgentJobUsage(ctx, q, j.ID, 1, []UsageLine{
				{Model: "helper-model", Helper: true, Input: 5000, Output: 500},
				{Model: "claude-opus-4-6", Helper: false, Input: 100, Output: 50},
			}, now)
			return err
		}))
		loaded := must(e.Job(ctx, e.owner, j.ID))(t)
		if loaded.Model != "claude-opus-4-6" || loaded.Effort != "high" {
			t.Fatalf("expected model=claude-opus-4-6 effort=high, got model=%q effort=%q", loaded.Model, loaded.Effort)
		}

		// Team node effort overrides the setup effort.
		xhigh := "xhigh"
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID, Effort: &xhigh,
		}))(t)
		loaded = must(e.Job(ctx, e.owner, j.ID))(t)
		if loaded.Effort != "xhigh" {
			t.Fatalf("expected team node effort override xhigh, got %q", loaded.Effort)
		}
	})
}

func TestTalkAnswerStoredAndSurvivesStepTrim(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("AnswerBox", worksForMembers)
		member := e.join("Ana Member", "member")
		viewer := e.join("Val Viewer", "viewer")

		j1 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "First line\nSecond line"))(t)
		if j1.TalkTitle != "First line" {
			t.Fatalf("expected talk_title %q, got %q", "First line", j1.TalkTitle)
		}
		poll := f.poll("i-ans", nil, 1)
		if len(poll.Jobs) != 1 {
			t.Fatalf("expected 1 handed talk job, got %d", len(poll.Jobs))
		}
		rj := poll.Jobs[0]
		// Send a second message while the first job runs; it must stay ordered before the final answer.
		f.now = f.now.Add(5 * time.Second)
		_ = must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Follow-up while running"))(t)

		e.ok(e.RunnerSteps(ctx, f.ra, rj.ID, RunnerStepsInput{
			Attempt: rj.Attempt,
			Steps: []RunnerStepInput{
				{Seq: 1, Kind: "text", Body: "Checking first.", At: f.now.UnixMilli()},
				{Seq: 2, Kind: "tool", Title: "mcp__kura__list_projects", At: f.now.UnixMilli() + 1},
				{Seq: 3, Kind: "text", Body: "Part 1 ", At: f.now.UnixMilli() + 2},
				{Seq: 4, Kind: "text", Body: "and Part 2.", At: f.now.UnixMilli() + 2},
			},
		}))
		f.now = f.now.Add(10 * time.Second)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		// Answer row is stored with delivered_at set so runner never receives it again.
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'answer' AND delivered_at IS NOT NULL`, rj.ID); n != 1 {
			t.Fatalf("expected 1 delivered answer input row, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'answer' AND delivered_at IS NULL`, rj.ID); n != 0 {
			t.Fatalf("answer row must never stay undelivered, got %d", n)
		}

		// Delete all steps; the answer must survive.
		e.sql(`DELETE FROM agent_job_steps WHERE job_id = ?`, rj.ID)

		msgs := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, "", 50))(t)
		if len(msgs) != 3 {
			t.Fatalf("expected 3 talk messages (2 human + 1 answer), got %+v", msgs)
		}
		// Newest first: answer, follow-up, first message.
		if msgs[0].AuthorID != nil || msgs[0].Body != "Part 1 and Part 2." {
			t.Fatalf("unexpected newest message (answer): %+v", msgs[0])
		}
		if deref(msgs[1].AuthorID) != e.owner.UserID || msgs[1].Body != "Follow-up while running" {
			t.Fatalf("unexpected second message: %+v", msgs[1])
		}
		if deref(msgs[2].AuthorID) != e.owner.UserID || msgs[2].Body != "First line\nSecond line" {
			t.Fatalf("unexpected oldest message: %+v", msgs[2])
		}
		e.refused(skip(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, "", 50)), "forbidden")
		e.refused(skip(e.TalkMessages(ctx, viewer, e.p.ID, f.bot.UserID, "", 50)), "forbidden")
	})
}

func TestTalkAnswerLegacyStepsAndPaging(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LegacyTalkBox", worksForMembers)
		j := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Legacy question"))(t)
		endedAt := f.now.Add(15 * time.Second).UnixMilli()
		e.sql(`UPDATE agent_jobs SET state = 'done', attempt = 1, ended_at = ? WHERE id = ?`, endedAt, j.ID)
		e.sql(`INSERT INTO agent_job_steps (job_id, seq, attempt, kind, title, body, at, ms) VALUES
			(?, 1, 1, 'text', '', 'Before tool', ?, 0),
			(?, 2, 1, 'tool', 'Read', '', ?, 10)`, j.ID, endedAt-200, j.ID, endedAt-100)

		// Empty text after last tool falls back to the text before it.
		page1 := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, "", 1))(t)
		if len(page1) != 1 || page1[0].AuthorID != nil || page1[0].Body != "Before tool" {
			t.Fatalf("expected legacy answer fallback on page 1, got %+v", page1)
		}
		page2 := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, page1[0].ID, 10))(t)
		if len(page2) != 1 || page2[0].Body != "Legacy question" {
			t.Fatalf("expected human message on page 2 after legacy anchor, got %+v", page2)
		}
	})
}

func TestTalkAnswerFailedAndStopped(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("FailStopTalkBox", worksForMembers)

		// Failed job records a one-line answer.
		j1 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Do fail"))(t)
		poll := f.poll("i-fail", nil, 1)
		if len(poll.Jobs) != 1 || poll.Jobs[0].ID != j1.ID {
			t.Fatalf("expected j1 handed, got %+v", poll.Jobs)
		}
		// The agent has read the message, so the answer does not say that one is waiting.
		in := f.poll("i-fail", []RunnerRunningRef{{Job: j1.ID, Attempt: poll.Jobs[0].Attempt}}, 0)
		if len(in.Inputs) != 1 || len(in.Inputs[0].Items) != 1 {
			t.Fatalf("expected the message as input, got %+v", in.Inputs)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, j1.ID, RunnerInputsAck{Delivered: []string{in.Inputs[0].Items[0].ID}}))
		f.now = f.now.Add(5 * time.Second)
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: poll.Jobs[0].Attempt, Outcome: "failed", Detail: "crash"}))

		// Stopped job records a one-line answer.
		f.now = f.now.Add(5 * time.Second)
		j2 := must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Do stop"))(t)
		f.now = f.now.Add(2 * time.Second)
		_ = must(e.StopJob(ctx, e.owner, j2.ID))(t)

		msgs := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, "", 10))(t)
		if len(msgs) != 4 {
			t.Fatalf("expected 4 messages, got %+v", msgs)
		}
		if msgs[0].AuthorID != nil || msgs[0].Body != "Stopped" {
			t.Fatalf("expected stopped answer newest, got %+v", msgs[0])
		}
		if msgs[2].AuthorID != nil || msgs[2].Body != "Failed: crash" {
			t.Fatalf("expected failed answer, got %+v", msgs[2])
		}
	})
}

func TestTeamNodesStatusAndTokensToday(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("TeamLiveBox", worksForMembers)
		e.sql(`UPDATE users SET time_zone = 'UTC' WHERE id = ?`, e.owner.UserID)
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		manual := e.runnerAgent(e.owner, "ManualBot")
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Manual", AgentID: manual.UserID, ParentID: &leadNode.ID,
		}))(t)

		nowMs := f.now.UnixMilli()
		yesterdayMs := f.now.Add(-25 * time.Hour).UnixMilli()
		is := e.issue("In review issue", IssueInput{})
		e.sql(`UPDATE issues SET assignee_id = ?, agent_state = 'working' WHERE id = ?`, f.bot.UserID, is.ID)

		// Done issue job today (99k), done talk job today (65k), old job yesterday (10k).
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, tokens_used, created_at, started_at, ended_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'done', 1, '', 99000, ?, ?, ?)`,
			store.NewID(), f.bot.UserID, is.ID, e.p.ID, f.runner.ID, nowMs, nowMs, nowMs+1000)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, tokens_used, created_at, started_at, ended_at)
			VALUES (?, ?, NULL, ?, ?, 'codex', 'message', 'done', 1, '', 65000, ?, ?, ?)`,
			store.NewID(), f.bot.UserID, e.p.ID, f.runner.ID, nowMs, nowMs, nowMs+1000)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, tokens_used, created_at, started_at, ended_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'done', 1, '', 10000, ?, ?, ?)`,
			store.NewID(), f.bot.UserID, is.ID, e.p.ID, f.runner.ID, yesterdayMs, yesterdayMs, yesterdayMs+1000)

		nodes := must(e.TeamNodes(ctx, e.owner, e.p.ID, ""))(t)
		var lead, man *TeamNode
		for i := range nodes {
			if nodes[i].AgentID == f.bot.UserID {
				lead = &nodes[i]
			}
			if nodes[i].AgentID == manual.UserID {
				man = &nodes[i]
			}
		}
		if lead == nil || !lead.HasRunner || lead.ActiveJob != nil || lead.TokensToday != 164000 {
			t.Fatalf("unexpected lead node (expected has_runner=true, active_job=nil, tokens_today=164000): %+v", lead)
		}
		if man == nil || man.HasRunner || man.TokensToday != 0 {
			t.Fatalf("unexpected manual node: %+v", man)
		}

		// When a running issue job exists, active_job exposes it.
		openID := store.NewID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'running', 1, '', ?, ?)`,
			openID, f.bot.UserID, is.ID, e.p.ID, f.runner.ID, nowMs, nowMs)
		nodes = must(e.TeamNodes(ctx, e.owner, e.p.ID, ""))(t)
		for i := range nodes {
			if nodes[i].AgentID == f.bot.UserID {
				if nodes[i].ActiveJob == nil || nodes[i].ActiveJob.ID != openID {
					t.Fatalf("expected active_job %s, got %+v", openID, nodes[i].ActiveJob)
				}
			}
		}
	})
}

func TestPersonalTeamsIsolationAndLimits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nora := e.join("Nora", "member")
		ada := e.join("Ada", "member")
		mia := e.join("Mia", "admin")

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRun:    ptr(true),
			AgentsAnswer: ptr(answerAbove),
			AgentsPlans:  ptr(answerAbove),
			AgentsSide:   ptr(true),
			AgentsAtOnce: ptr(int64(1)),
		}))(t)

		setupPerson := func(p Actor, name string) (Actor, Actor, RunnerActor) {
			code := must(e.CreateRunnerCode(ctx, p))(t)
			paired := must(e.PairRunner(ctx, PairRunnerInput{Code: code.Code, Name: name + "Box"}, "192.0.2.10"))(t)
			lead := e.runnerAgent(p, name+"Lead")
			worker := e.runnerAgent(p, name+"Worker")
			for _, ag := range []Actor{lead, worker} {
				must(e.SetAgentSetup(ctx, p, ag.UserID, AgentSetupInput{
					RunnerID: &paired.Runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 4, MaxMinutes: 60, Enabled: true,
				}))(t)
			}
			must(e.UpdateRunner(ctx, p, paired.Runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
			return lead, worker, RunnerActor{RunnerID: paired.Runner.ID, UserID: p.UserID}
		}

		noraLead, noraWorker, noraRA := setupPerson(nora, "Nora")
		adaLead, adaWorker, adaRA := setupPerson(ada, "Ada")

		noraTop := must(e.CreateTeamNode(ctx, nora, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: noraLead.UserID, Instructions: ptr("nora secret")}))(t)
		must(e.CreateTeamNode(ctx, nora, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: noraWorker.UserID, ParentID: &noraTop.ID}))(t)
		adaTop := must(e.CreateTeamNode(ctx, ada, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: adaLead.UserID, Instructions: ptr("ada secret")}))(t)
		must(e.CreateTeamNode(ctx, ada, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: adaWorker.UserID, ParentID: &adaTop.ID}))(t)

		// Each person has their own root; ProjectTeams lists caller first, then by name.
		teamsForNora := must(e.ProjectTeams(ctx, nora, e.p.ID))(t)
		if len(teamsForNora) != 2 || teamsForNora[0].UserID != nora.UserID || teamsForNora[1].UserID != ada.UserID || teamsForNora[0].AgentCount != 2 {
			t.Fatalf("unexpected ProjectTeams for Nora: %+v", teamsForNora)
		}
		teamsForMia := must(e.ProjectTeams(ctx, mia, e.p.ID))(t)
		if len(teamsForMia) != 2 || teamsForMia[0].UserID != ada.UserID || teamsForMia[1].UserID != nora.UserID {
			t.Fatalf("unexpected ProjectTeams order for Mia: %+v", teamsForMia)
		}

		// Agent key cannot inspect another person's team.
		e.refused(skip(e.TeamNodes(ctx, noraLead, e.p.ID, ada.UserID)), "forbidden")
		if got := must(e.TeamNodes(ctx, noraLead, e.p.ID, ""))(t); len(got) != 2 || got[0].TeamOf != nora.UserID {
			t.Fatalf("expected agent default team to be owner's team, got %+v", got)
		}

		// TeamStatus contains only the calling agent owner's team.
		st := must(e.TeamStatus(ctx, noraLead, e.p.ID))(t)
		if len(st.Members) != 2 {
			t.Fatalf("expected 2 members in Nora team_status, got %+v", st.Members)
		}
		for _, m := range st.Members {
			if m.AgentID == adaLead.UserID || m.AgentID == adaWorker.UserID {
				t.Fatalf("Nora team_status leaked Ada agent: %+v", st.Members)
			}
		}

		// Cross-team talk is hidden from non-owner admin (Mia) in ProjectJobs/AgentJobs/TeamNodes.
		talkJob := must(e.PostTalkMessage(ctx, ada, e.p.ID, adaLead.UserID, "Private plan"))(t)
		e.ok(e.DB.Q().Exec(ctx, `UPDATE agent_jobs SET state = 'running', tokens_used = 1234 WHERE id = ?`, talkJob.ID))
		if page := must(e.ProjectJobs(ctx, mia, e.p.ID, JobsQuery{}))(t); len(page.Jobs) != 0 {
			t.Fatalf("expected Ada talk job hidden from ProjectJobs for Mia, got %+v", page.Jobs)
		}
		if page := must(e.AgentJobs(ctx, mia, adaLead.UserID, JobsQuery{}))(t); len(page.Jobs) != 0 {
			t.Fatalf("expected Ada talk job hidden from AgentJobs for Mia, got %+v", page.Jobs)
		}
		adaSeenByMia := must(e.TeamNodes(ctx, mia, e.p.ID, ada.UserID))(t)
		for _, n := range adaSeenByMia {
			if n.ID == adaTop.ID && (n.ActiveJob != nil || n.TokensToday != 0 || n.EffectiveInstructions != "") {
				t.Fatalf("expected talk active_job, talk tokens, and instructions hidden from Mia: %+v", n)
			}
		}
		e.ok(e.DB.Q().Exec(ctx, `UPDATE agent_jobs SET state = 'done' WHERE id = ?`, talkJob.ID))

		// agents_at_once=1 is per team: Nora's 2nd issue waits, Ada's issue starts concurrently.
		n1 := e.issue("Nora 1", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		n2 := e.issue("Nora 2", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		a1 := e.issue("Ada 1", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, nora, n1.ID, IssueInput{AssigneeID: &noraLead.UserID}))(t)
		must(e.UpdateIssue(ctx, nora, n2.ID, IssueInput{AssigneeID: &noraWorker.UserID}))(t)
		must(e.UpdateIssue(ctx, ada, a1.ID, IssueInput{AssigneeID: &adaWorker.UserID}))(t)

		nPoll := must(e.PollRunner(ctx, noraRA, RunnerPollInput{Instance: "n1", Free: 4}))(t)
		if len(nPoll.Jobs) != 1 || nPoll.Jobs[0].Issue.ID != n1.ID {
			t.Fatalf("expected exactly 1 job started for Nora under agents_at_once=1, got %+v", nPoll.Jobs)
		}
		aPoll := must(e.PollRunner(ctx, adaRA, RunnerPollInput{Instance: "a1", Free: 4}))(t)
		if len(aPoll.Jobs) != 1 || aPoll.Jobs[0].Issue.ID != a1.ID {
			t.Fatalf("expected Ada's job to start independently of Nora's limit, got %+v", aPoll.Jobs)
		}
		var n2Detail string
		e.ok(e.DB.Q().Get(ctx, &n2Detail, `SELECT detail FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, n2.ID))
		if n2Detail != waitProjectLimit {
			t.Fatalf("expected Nora's 2nd job waiting with %q, got %q", waitProjectLimit, n2Detail)
		}

		var nKeyID, aKeyID string
		e.ok(e.DB.Q().Get(ctx, &nKeyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, nPoll.Jobs[0].ID))
		e.ok(e.DB.Q().Get(ctx, &aKeyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, aPoll.Jobs[0].ID))
		nKey := Actor{UserID: noraLead.UserID, Kind: "agent", KeyID: nKeyID, Via: "mcp", AgentID: noraLead.UserID, JobID: nPoll.Jobs[0].ID, JobProjectID: e.p.ID, Scopes: []string{ScopeRead, ScopeWrite}}
		aKey := Actor{UserID: adaWorker.UserID, Kind: "agent", KeyID: aKeyID, Via: "mcp", AgentID: adaWorker.UserID, JobID: aPoll.Jobs[0].ID, JobProjectID: e.p.ID, Scopes: []string{ScopeRead, ScopeWrite}}

		// Cross-team assignment, comment wake, message, question answer, plan decision, stop, and parent summary never cross.
		crossAssign := e.issue("Cross assign", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.UpdateIssue(ctx, nKey, crossAssign.ID, IssueInput{AssigneeID: &adaWorker.UserID}))(t)
		if jobs := must(e.IssueJobs(ctx, ada, crossAssign.ID))(t); len(jobs) != 0 {
			t.Fatalf("expected cross-team agent assignment not to wake Ada's agent, got %+v", jobs)
		}
		must(e.AddComment(ctx, nKey, a1.ID, "", "Hey @AdaWorker", ""))(t)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind IN ('comment', 'mentioned')`, aPoll.Jobs[0].ID); n != 0 {
			t.Fatalf("expected cross-team comment not to wake Ada's agent, got %d inputs", n)
		}
		e.refused(skip(e.MessageAgent(ctx, nKey, MessageAgentInput{To: adaWorker.UserID, Task: a1.ID, Text: "Cross"})), "forbidden")
		q := must(e.AskQuestion(ctx, aKey, a1.ID, QuestionInput{Body: "Pick?", Options: []string{"A", "B"}}))(t)
		e.refused(skip(e.AnswerQuestionByIDAsAgent(ctx, nKey, q.ID, "A", false, "")), "forbidden")
		planIss := e.issue("Ada plan", IssueInput{StatusID: ptr(e.p.status("Todo")), AssigneeID: &adaWorker.UserID})
		pl := must(e.AskQuestion(ctx, adaWorker, planIss.ID, QuestionInput{Plan: "Plan body"}))(t)
		e.refused(skip(e.DecidePlanByIDAsAgent(ctx, nKey, pl.ID, "approve", "", "")), "forbidden")
		e.refused(skip(e.StopAgent(ctx, nKey, a1.ID)), "forbidden")

		// Sub-issue owned by Ada finishing does not notify Nora's parent issue.
		sub := e.issue("Cross child", IssueInput{StatusID: ptr(e.p.status("Todo")), ParentID: &n1.ID, AssigneeID: &adaWorker.UserID})
		doneStatus := e.p.status("Done")
		must(e.UpdateIssue(ctx, ada, sub.ID, IssueInput{StatusID: &doneStatus}))(t)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'child_done'`, nPoll.Jobs[0].ID); n != 0 {
			t.Fatalf("expected cross-team child completion not to wake Nora parent job, got %d", n)
		}

		// Manager cannot edit Ada's node, but can remove it (reparenting Ada's child to root).
		e.refused(skip(e.UpdateTeamNode(ctx, mia, e.p.ID, adaTop.ID, TeamNodePatch{Role: ptr("No")})), "forbidden")
		e.ok(e.DeleteTeamNode(ctx, mia, e.p.ID, adaTop.ID))
		adaLeft := must(e.TeamNodes(ctx, mia, e.p.ID, ada.UserID))(t)
		if len(adaLeft) != 1 || adaLeft[0].ParentID != nil || adaLeft[0].AgentID != adaWorker.UserID {
			t.Fatalf("expected Ada's worker promoted to root after manager removal, got %+v", adaLeft)
		}
	})
}

func TestTeamLimitStatusNoticeAndPrivacy(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("QuotaBox", worksForMembers)
		e.sql(`UPDATE users SET time_zone = 'Europe/Istanbul' WHERE id = ?`, e.owner.UserID)
		other := e.join("Mia Reader", "member")
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		helper := e.runnerAgent(e.owner, "HelperBot")
		must(e.SetAgentSetup(ctx, e.owner, helper.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, WorksForAgents: &[]string{f.bot.UserID}, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Helper", AgentID: helper.UserID, ParentID: &leadNode.ID}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, WorksForAgents: &[]string{helper.UserID},
			MaxJobTokens: ptr(int64(1000)), MaxDayTokens: ptr(int64(150)), Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMonthTokens: ptr(int64(400))}))(t)

		// Set clock before Istanbul midnight (20:00Z = 23:00+03:00).
		f.now = time.Date(2026, 12, 25, 20, 0, 0, 0, time.UTC)
		wantResume := time.Date(2026, 12, 25, 21, 0, 0, 0, time.UTC).UnixMilli()
		f.poll("inst-collab", nil, 1)

		// First job spends 150 tokens and hits the daily limit; second and third jobs wait behind it.
		is1 := e.issue("First job", IssueInput{AssigneeID: &f.bot.UserID})
		poll := f.poll("inst-collab", nil, 1)
		if len(poll.Jobs) != 1 || poll.Jobs[0].Issue.ID != is1.ID {
			t.Fatalf("expected job1, got %+v", poll.Jobs)
		}
		j1 := poll.Jobs[0]
		f.poll("inst-collab", []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}, 0)
		e.refused(e.RunnerSteps(ctx, f.ra, j1.ID, RunnerStepsInput{
			Attempt: j1.Attempt,
			Usage:   []UsageLine{{Model: "m1", Tokens: Tokens{Input: 100, Output: 50}}},
		}), codeStopped)

		is2 := e.issue("Second job", IssueInput{AssigneeID: &f.bot.UserID})
		e.issue("Third job", IssueInput{AssigneeID: &f.bot.UserID})
		e.pollTimeout = 5 * time.Millisecond
		if p := f.poll("inst-collab", nil, 3); len(p.Jobs) != 0 {
			t.Fatalf("expected no jobs handed out at daily limit, got %d", len(p.Jobs))
		}

		// team_status shows daily limit, numbers, resume timestamp and waiting count instead of "free".
		st := must(e.TeamStatus(ctx, e.owner, e.p.ID))(t)
		var leadStatus TeamMemberStatus
		for _, m := range st.Members {
			if m.AgentID == f.bot.UserID {
				leadStatus = m
			}
		}
		if leadStatus.State == "free" || !strings.Contains(leadStatus.State, "daily token limit") || !strings.Contains(leadStatus.State, "150/150") || !strings.Contains(leadStatus.State, "2026-12-26T00:00:00+03:00") {
			t.Fatalf("unexpected team_status state: %q", leadStatus.State)
		}
		if leadStatus.Limit == nil || leadStatus.Limit.Cause != waitCauseDayLimit || derefInt(leadStatus.Limit.Used) != 150 || derefInt(leadStatus.Limit.Allowed) != 150 || derefInt(leadStatus.Limit.ResumeAt) != wantResume || leadStatus.Limit.Waiting != 3 {
			t.Fatalf("unexpected team_status limit: %+v", leadStatus.Limit)
		}

		// Owner sees numbers on TeamNodes; another member sees no numbers.
		ownNodes := must(e.TeamNodes(ctx, e.owner, e.p.ID, ""))((t))
		var ownLead TeamNode
		for _, n := range ownNodes {
			if n.AgentID == f.bot.UserID {
				ownLead = n
			}
		}
		if ownLead.LimitWait == nil || ownLead.LimitWait.Cause != waitCauseDayLimit || derefInt(ownLead.LimitWait.Used) != 150 || derefInt(ownLead.LimitWait.Allowed) != 150 || derefInt(ownLead.LimitWait.ResumeAt) != wantResume || ownLead.LimitWait.Waiting != 3 {
			t.Fatalf("unexpected owner TeamNode limit_wait: %+v", ownLead.LimitWait)
		}
		otherNodes := must(e.TeamNodes(ctx, other, e.p.ID, e.owner.UserID))(t)
		var otherLead TeamNode
		for _, n := range otherNodes {
			if n.AgentID == f.bot.UserID {
				otherLead = n
			}
		}
		if otherLead.LimitWait == nil || otherLead.LimitWait.Cause != waitCauseDayLimit || otherLead.LimitWait.Used != nil || otherLead.LimitWait.Allowed != nil {
			t.Fatalf("expected other owner to see cause without numbers, got %+v", otherLead.LimitWait)
		}

		// Exactly one inbox notice, no mail queued, with structured details.
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, e.owner.UserID, noticeRunnerLimit); n != 1 {
			t.Fatalf("expected 1 limit notice, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notification_mails`); n != 0 {
			t.Fatalf("expected no mail queued for limit notice, got %d", n)
		}

		// message_agent and AgentLimitNote report the limit and resume time.
		helperKey, _ := activeJobActor(t, e, f, helper, e.p.ID)
		msgRes := must(e.MessageAgent(ctx, helperKey, MessageAgentInput{To: f.bot.UserID, Task: is2.ID, Text: "Status?"}))(t)
		if !msgRes.Queued || !strings.Contains(msgRes.Note, "daily token limit") || !strings.Contains(msgRes.Note, "2026-12-26T00:00:00+03:00") {
			t.Fatalf("unexpected message_agent note at limit: queued=%v note=%q", msgRes.Queued, msgRes.Note)
		}
		otherNote := must(e.AgentLimitNote(ctx, other, e.p.ID, f.bot.UserID))(t)
		if !strings.Contains(otherNote, "daily token limit") || strings.Contains(otherNote, "150/150") {
			t.Fatalf("expected other owner note without numbers, got %q", otherNote)
		}

		// Raising the daily limit lifts the wait immediately and allows a new notice if hit again today.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, WorksForAgents: &[]string{helper.UserID},
			MaxJobTokens: ptr(int64(1000)), MaxDayTokens: ptr(int64(250)), Enabled: true,
		}))(t)
		st = must(e.TeamStatus(ctx, e.owner, e.p.ID))(t)
		for _, m := range st.Members {
			if m.AgentID == f.bot.UserID && (m.State != "free" || m.Limit != nil) {
				t.Fatalf("expected free after raising limit, got state=%q limit=%+v", m.State, m.Limit)
			}
		}
		poll = f.poll("inst-collab", nil, 1)
		if len(poll.Jobs) != 1 {
			t.Fatalf("expected job resumed after lifting limit, got %d", len(poll.Jobs))
		}
		j1 = poll.Jobs[0]
		f.poll("inst-collab", []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}, 0)
		e.refused(e.RunnerSteps(ctx, f.ra, j1.ID, RunnerStepsInput{
			Attempt: j1.Attempt,
			Usage:   []UsageLine{{Model: "m1", Tokens: Tokens{Input: 200, Output: 50}}},
		}), codeStopped)
		if p := f.poll("inst-collab", nil, 2); len(p.Jobs) != 0 {
			t.Fatalf("expected jobs blocked after hitting raised limit, got %d", len(p.Jobs))
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, e.owner.UserID, noticeRunnerLimit); n != 2 {
			t.Fatalf("expected second limit notice after lifting and hitting anew, got %d", n)
		}

		// Advancing past Istanbul midnight clears day_limit even before the runner polls again;
		// the project monthly cap (150 + 250 = 400) is now shown until raised.
		f.now = time.Date(2026, 12, 25, 21, 1, 0, 0, time.UTC)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)
		st = must(e.TeamStatus(ctx, e.owner, e.p.ID))(t)
		for _, m := range st.Members {
			if m.AgentID == f.bot.UserID {
				if m.Limit == nil || m.Limit.Cause != waitCauseMonthLimit || derefInt(m.Limit.Used) != 400 || derefInt(m.Limit.Allowed) != 400 {
					t.Fatalf("expected month_limit after midnight rollover, got state=%q limit=%+v", m.State, m.Limit)
				}
			}
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMonthTokens: ptr(int64(1000))}))(t)
		st = must(e.TeamStatus(ctx, e.owner, e.p.ID))(t)
		for _, m := range st.Members {
			if m.AgentID == f.bot.UserID && (m.State != "free" || m.Limit != nil) {
				t.Fatalf("expected free after raising monthly limit, got state=%q limit=%+v", m.State, m.Limit)
			}
		}

		// Program usage limit also replaces "free" without numbers and sends one notice per episode.
		until1 := f.now.Add(15 * time.Minute).UnixMilli()
		until2 := f.now.Add(30 * time.Minute).UnixMilli()
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			_, err := e.recordProgramLimit(ctx, q, f.runner.ID, "codex", "rate limit", &until1, f.now.UnixMilli())
			return err
		}))
		if p := f.poll("inst-collab", nil, 2); len(p.Jobs) != 0 {
			t.Fatalf("expected blocked by program limit, got %d", len(p.Jobs))
		}
		st = must(e.TeamStatus(ctx, e.owner, e.p.ID))(t)
		for _, m := range st.Members {
			if m.AgentID == f.bot.UserID {
				if m.Limit == nil || m.Limit.Cause != waitCauseLimit || m.Limit.Used != nil || m.Limit.Allowed != nil || derefInt(m.Limit.ResumeAt) != until1 {
					t.Fatalf("unexpected program limit status: %+v", m.Limit)
				}
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, e.owner.UserID, noticeRunnerLimit); n != 3 {
			t.Fatalf("expected 3rd notice for program limit, got %d", n)
		}
		// Extending an active limit does not send another notice.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			_, err := e.recordProgramLimit(ctx, q, f.runner.ID, "codex", "rate limit", &until2, f.now.UnixMilli())
			return err
		}))
		if p := f.poll("inst-collab", nil, 2); len(p.Jobs) != 0 {
			t.Fatalf("expected still blocked by extended program limit, got %d", len(p.Jobs))
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, e.owner.UserID, noticeRunnerLimit); n != 3 {
			t.Fatalf("expected still 3 notices after extending active limit, got %d", n)
		}
		// After success clears the limit, hitting it anew notifies once more.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return resetProgramAfterSuccess(ctx, q, f.runner.ID, "codex", f.now.UnixMilli())
		}))
		f.now = f.now.Add(time.Minute)
		until3 := f.now.Add(15 * time.Minute).UnixMilli()
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			_, err := e.recordProgramLimit(ctx, q, f.runner.ID, "codex", "rate limit", &until3, f.now.UnixMilli())
			return err
		}))
		if p := f.poll("inst-collab", nil, 2); len(p.Jobs) != 0 {
			t.Fatalf("expected blocked by new program limit, got %d", len(p.Jobs))
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, e.owner.UserID, noticeRunnerLimit); n != 4 {
			t.Fatalf("expected 4th notice after reset and new program limit, got %d", n)
		}
	})
}

// A job that ran into the limit of its program does not sit it out when the team gives its agent another one.
func TestTeamProgramChangeStartsWaitingJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		node := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		poll := func(running ...RunnerRunningRef) []RunnerJob {
			return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-1", Version: "2.4.1", Platform: "darwin/arm64", Free: 1 - len(running), Running: running,
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}, "claude code": {Version: "2.0", SignedIn: true}},
			}))(t).Jobs
		}
		e.issue("Work", IssueInput{AssigneeID: &f.bot.UserID})
		j := poll()[0]
		poll(RunnerRunningRef{Job: j.ID, Attempt: j.Attempt})
		until := f.now.Add(5 * time.Hour).UnixMilli()
		e.ok(e.RunnerEnd(ctx, f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "limit", Detail: "limit", Until: &until}))
		if got := poll(); len(got) != 0 {
			t.Fatalf("at the limit the runner got %+v, want nothing", got)
		}
		must(e.UpdateTeamNode(ctx, e.owner, e.p.ID, node.ID, TeamNodePatch{Program: ptr("claude code")}))(t)
		if got := poll(); len(got) != 1 || got[0].Program != "claude code" {
			t.Fatalf("after the change of the program the runner got %+v, want the job for it", got)
		}
	})
}

// resolveAgentLimitWait loads agent_setups (runner_id ON DELETE SET NULL) before loadRunnerStateAt,
// so a deleted runner can only reach the errNotFound branch via a concurrent delete between those queries.
func TestResolveAgentLimitWaitLoadRunnerFault(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LimitFaultBox", worksForOwner)
		var p Project
		e.ok(e.DB.Q().Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, e.p.ID))

		e.sql(`ALTER TABLE runner_program_states RENAME TO runner_program_states_gone`)
		lw, owner, err := resolveAgentLimitWait(ctx, e.DB.Q(), p, f.bot.UserID, f.now.UnixMilli(), 1, AgentJob{}, false)
		if err == nil || errors.Is(err, errNotFound) || lw != nil || owner != "" {
			t.Fatalf("expected database error from resolveAgentLimitWait, got lw=%+v owner=%q err=%v", lw, owner, err)
		}
	})
}

func derefInt(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func TestRepeatedTalkJobUsesNewAttemptAnswer(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("RepeatTalkBox", worksForMembers)

		must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.bot.UserID, "Summarize status"))(t)
		p1 := f.poll("i-talk", nil, 1)
		if len(p1.Jobs) != 1 || p1.Jobs[0].Attempt != 1 || p1.Jobs[0].NextSeq != 1 {
			t.Fatalf("expected talk attempt 1 with next_seq 1, got %+v", p1.Jobs)
		}
		rj1 := p1.Jobs[0]
		in := f.poll("i-talk", []RunnerRunningRef{{Job: rj1.ID, Attempt: rj1.Attempt}}, 0)
		var ackIDs []string
		for _, batch := range in.Inputs {
			if batch.Job == rj1.ID {
				for _, it := range batch.Items {
					ackIDs = append(ackIDs, it.ID)
				}
			}
		}
		if len(ackIDs) > 0 {
			e.ok(e.RunnerInputs(ctx, f.ra, rj1.ID, RunnerInputsAck{Attempt: &rj1.Attempt, Delivered: ackIDs}))
		}
		e.ok(e.RunnerSteps(ctx, f.ra, rj1.ID, RunnerStepsInput{
			Attempt: rj1.Attempt,
			Steps: []RunnerStepInput{
				{Seq: rj1.NextSeq, Kind: "text", Body: "First attempt answer", At: f.now.UnixMilli()},
			},
		}))

		until := f.now.Add(30 * time.Minute).UnixMilli()
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "limit", Until: &until}))
		f.now = f.now.Add(31 * time.Minute)

		p2 := f.poll("i-talk", nil, 1)
		if len(p2.Jobs) != 1 || p2.Jobs[0].ID != rj1.ID || p2.Jobs[0].Attempt != 2 || p2.Jobs[0].NextSeq != 2 {
			t.Fatalf("expected talk attempt 2 with next_seq 2, got %+v", p2.Jobs)
		}
		rj2 := p2.Jobs[0]
		f.poll("i-talk", []RunnerRunningRef{{Job: rj2.ID, Attempt: rj2.Attempt}}, 0)
		e.ok(e.RunnerSteps(ctx, f.ra, rj2.ID, RunnerStepsInput{
			Attempt: rj2.Attempt,
			Steps: []RunnerStepInput{
				{Seq: rj2.NextSeq, Kind: "text", Body: "Second attempt answer", At: f.now.UnixMilli()},
			},
		}))
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))

		steps := must(e.JobSteps(ctx, e.owner, rj2.ID, -1))(t)
		if len(steps) != 2 || steps[0].Attempt != 1 || steps[0].Seq != 1 || steps[1].Attempt != 2 || steps[1].Seq != 2 {
			t.Fatalf("expected steps from both attempts, got %+v", steps)
		}
		msgs := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, "", 10))(t)
		if len(msgs) != 2 || msgs[0].AuthorID != nil || msgs[0].Body != "Second attempt answer" {
			t.Fatalf("expected attempt 2 answer newest, got %+v", msgs)
		}
	})
}

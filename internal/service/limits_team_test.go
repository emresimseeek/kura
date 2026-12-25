package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestTokenLimitsAndMonotonicUsage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		if defaultMaxJobTokens != 3_000_000 || defaultMaxDayTokens != 15_000_000 || defaultProjectMonthTokens != 100_000_000 {
			t.Fatalf("unexpected default limits: job=%d day=%d month=%d", defaultMaxJobTokens, defaultMaxDayTokens, defaultProjectMonthTokens)
		}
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
		var stored struct {
			TokensUsed      int64 `db:"tokens_used"`
			CacheReadTokens int64 `db:"cache_read_tokens"`
		}
		e.ok(e.DB.Q().Get(ctx, &stored, `SELECT tokens_used, cache_read_tokens FROM agent_jobs WHERE id = ?`, j1.ID))
		if stored.TokensUsed != 70 || stored.CacheReadTokens != 999_999 {
			t.Fatalf("unexpected stored agent_jobs totals: %+v", stored)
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
			Instance: "i1", Version: "2.1.0", Platform: "linux/amd64",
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
			Version:       "2.1.0",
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
			Version:       "2.1.0",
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
		otherAgent := e.agent(other, "MiaBot")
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
		worker := e.agent(e.owner, "WorkerBot")
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		e.refused(skip(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "SecondRoot", AgentID: worker.UserID})), "exists")
		e.refused(skip(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Dup", AgentID: f.bot.UserID, ParentID: &root.ID})), "exists")

		// Same agent allowed in another project.
		p2 := e.project("Second", "SEC")
		must(e.CreateTeamNode(ctx, e.owner, p2.ID, TeamNodeInput{Role: "Lead2", AgentID: f.bot.UserID}))(t)

		// Another person's agent with works_for=owner cannot be added; allowed once managers is enabled.
		e.refused(skip(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Ext", AgentID: otherAgent.UserID, ParentID: &root.ID})), "forbidden")
		must(e.SetAgentSetup(ctx, other, otherAgent.UserID, AgentSetupInput{
			RunnerID: &otherRunner.Runner.ID, Program: "codex", WorksFor: worksForManagers, MaxMinutes: 60, Enabled: true,
		}))(t)
		extNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Ext", AgentID: otherAgent.UserID, ParentID: &root.ID}))(t)
		childNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: worker.UserID, ParentID: &extNode.ID}))(t)

		// Manager may not set program/model/effort/instructions on another person's agent node.
		e.refused(skip(e.CreateTeamNode(ctx, e.owner, p2.ID, TeamNodeInput{Role: "Ext2", AgentID: otherAgent.UserID, Model: ptr("m")})), "forbidden")
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, extNode.ID, TeamNodePatch{Instructions: ptr("nope")})), "forbidden")
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, extNode.ID, TeamNodePatch{Program: ptr("claude code")})), "forbidden")
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, extNode.ID, TeamNodePatch{Effort: ptr("low")})), "forbidden")
		// Manager still updates role and place.
		extNode = must(e.UpdateTeamNode(ctx, e.owner, e.p.ID, extNode.ID, TeamNodePatch{Role: ptr("External"), Position: ptr(int64(2))}))(t)
		if extNode.Role != "External" || extNode.Position != 2 {
			t.Fatalf("expected manager to update role/position, got %+v", extNode)
		}
		// Non-manager owner updates overrides on their own agent node, but cannot change role/place.
		extNode = must(e.UpdateTeamNode(ctx, other, e.p.ID, extNode.ID, TeamNodePatch{Model: ptr("owner-model"), Instructions: ptr("Owner secret")}))(t)
		if extNode.Model == nil || *extNode.Model != "owner-model" || extNode.EffectiveInstructions != "Owner secret" {
			t.Fatalf("expected owner to set overrides, got %+v", extNode)
		}
		e.refused(skip(e.UpdateTeamNode(ctx, other, e.p.ID, extNode.ID, TeamNodePatch{Role: ptr("Hijack")})), "forbidden")
		e.refused(skip(e.UpdateTeamNode(ctx, other, e.p.ID, extNode.ID, TeamNodePatch{Position: ptr(int64(9))})), "forbidden")
		// Manager cannot swap root's agent (which has overrides) to another person's agent.
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, root.ID, TeamNodePatch{AgentID: &otherAgent.UserID})), "forbidden")

		// Non-manager reader sees only role, agent, program and place on nodes they do not own.
		otherNodes := must(e.TeamNodes(ctx, other, e.p.ID))(t)
		for _, n := range otherNodes {
			if n.ID == root.ID {
				if n.Model != nil || n.Effort != nil || n.Instructions != nil || n.EffectiveModel != "" || n.EffectiveEffort != "" || n.EffectiveInstructions != "" {
					t.Fatalf("expected non-manager reader not to see overrides on root, got %+v", n)
				}
				if n.Role != "Lead" || n.AgentID != f.bot.UserID || n.EffectiveProgram == "" {
					t.Fatalf("expected role, agent and program visible, got %+v", n)
				}
			}
			if n.ID == extNode.ID && (n.EffectiveInstructions != "Owner secret" || n.EffectiveModel != "owner-model") {
				t.Fatalf("expected agent owner to see own node overrides, got %+v", n)
			}
		}

		// Cycle rejected.
		e.refused(skip(e.UpdateTeamNode(ctx, e.owner, e.p.ID, root.ID, TeamNodePatch{ParentID: &childNode.ID})), "invalid")
		// Non-manager cannot create team nodes.
		e.refused(skip(e.CreateTeamNode(ctx, other, e.p.ID, TeamNodeInput{Role: "Nope", AgentID: otherAgent.UserID, ParentID: &root.ID})), "forbidden")

		// Withdrawing works_for removes extNode from the project team and reparents childNode to root.
		must(e.SetAgentSetup(ctx, other, otherAgent.UserID, AgentSetupInput{
			RunnerID: &otherRunner.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		nodes := must(e.TeamNodes(ctx, e.owner, e.p.ID))(t)
		if len(nodes) != 2 {
			t.Fatalf("expected 2 nodes after withdrawal, got %d: %+v", len(nodes), nodes)
		}
		for _, n := range nodes {
			if n.ID == childNode.ID && deref(n.ParentID) != root.ID {
				t.Fatalf("expected child reparented to root %s, got %q", root.ID, deref(n.ParentID))
			}
		}

		// Verify node override applies on handoff.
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
		worker := e.agent(e.owner, "WorkerBot")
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
		b1 := e.agent(e.owner, "RootBot")
		b2 := e.agent(e.owner, "Child1")
		b3 := e.agent(e.owner, "Child2")
		b4 := e.agent(e.owner, "Child3")
		root := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: b1.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "C1", AgentID: b2.UserID, ParentID: &root.ID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "C2", AgentID: b3.UserID, ParentID: &root.ID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "C3", AgentID: b4.UserID, ParentID: &root.ID}))(t)

		// Directly remove top node with three children via removeTeamNodeRow on both databases.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return removeTeamNodeRow(ctx, q, root)
		}))
		nodes := must(e.TeamNodes(ctx, e.owner, e.p.ID))(t)
		if len(nodes) != 3 {
			t.Fatalf("expected 3 nodes left, got %d: %+v", len(nodes), nodes)
		}
		roots := 0
		var newRootID string
		for _, n := range nodes {
			if n.ParentID == nil {
				roots++
				newRootID = n.ID
			}
		}
		if roots != 1 {
			t.Fatalf("expected 1 root after removing top node with 3 children, got %d: %+v", roots, nodes)
		}
		for _, n := range nodes {
			if n.ID != newRootID && deref(n.ParentID) != newRootID {
				t.Fatalf("expected child %s reparented to %s, got %q", n.ID, newRootID, deref(n.ParentID))
			}
		}

		// Delete a human owner whose agent is the top node with 3 children belonging to another user.
		p2 := e.project("DelProj", "DL")
		mia := e.join("Mia", "member")
		miaCode := must(e.CreateRunnerCode(ctx, mia))(t)
		miaRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: miaCode.Code, Name: "MiaDelBox"}, "192.0.2.5"))(t)
		miaRoot := e.agent(mia, "MiaRoot")
		must(e.SetAgentSetup(ctx, mia, miaRoot.UserID, AgentSetupInput{
			RunnerID: &miaRunner.Runner.ID, Program: "codex", WorksFor: worksForMembers, MaxMinutes: 60, Enabled: true,
		}))(t)
		r2 := must(e.CreateTeamNode(ctx, e.owner, p2.ID, TeamNodeInput{Role: "Lead", AgentID: miaRoot.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, p2.ID, TeamNodeInput{Role: "C1", AgentID: b2.UserID, ParentID: &r2.ID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, p2.ID, TeamNodeInput{Role: "C2", AgentID: b3.UserID, ParentID: &r2.ID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, p2.ID, TeamNodeInput{Role: "C3", AgentID: b4.UserID, ParentID: &r2.ID}))(t)

		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.removeUser(ctx, q, e.owner, mia.UserID)
		}))
		p2Nodes := must(e.TeamNodes(ctx, e.owner, p2.ID))(t)
		if len(p2Nodes) != 3 {
			t.Fatalf("expected 3 nodes left after deleting top agent owner, got %d: %+v", len(p2Nodes), p2Nodes)
		}
		p2Roots := 0
		for _, n := range p2Nodes {
			if n.ParentID == nil {
				p2Roots++
			}
		}
		if p2Roots != 1 {
			t.Fatalf("expected 1 root after deleting top agent owner, got %d: %+v", p2Roots, p2Nodes)
		}

		// Removing an agent from the workspace drops its root node with remaining children cleanly.
		p3 := e.project("LeaveProj", "LV")
		gus := e.join("Gus", "member")
		gusCode := must(e.CreateRunnerCode(ctx, gus))(t)
		gusRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: gusCode.Code, Name: "GusBox"}, "192.0.2.6"))(t)
		gusRoot := e.agent(gus, "GusRoot")
		must(e.SetAgentSetup(ctx, gus, gusRoot.UserID, AgentSetupInput{
			RunnerID: &gusRunner.Runner.ID, Program: "codex", WorksFor: worksForMembers, MaxMinutes: 60, Enabled: true,
		}))(t)
		r3 := must(e.CreateTeamNode(ctx, e.owner, p3.ID, TeamNodeInput{Role: "Lead", AgentID: gusRoot.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, p3.ID, TeamNodeInput{Role: "C1", AgentID: b2.UserID, ParentID: &r3.ID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, p3.ID, TeamNodeInput{Role: "C2", AgentID: b3.UserID, ParentID: &r3.ID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, p3.ID, TeamNodeInput{Role: "C3", AgentID: b4.UserID, ParentID: &r3.ID}))(t)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, gus.UserID))
		p3Nodes := must(e.TeamNodes(ctx, e.owner, p3.ID))(t)
		if len(p3Nodes) != 3 {
			t.Fatalf("expected 3 nodes left after removing top agent owner from workspace, got %d: %+v", len(p3Nodes), p3Nodes)
		}
		p3Roots := 0
		for _, n := range p3Nodes {
			if n.ParentID == nil {
				p3Roots++
			}
		}
		if p3Roots != 1 {
			t.Fatalf("expected 1 root after workspace removal, got %d: %+v", p3Roots, p3Nodes)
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

		// Writer sees talk, jobs and messages; viewer does not.
		msgs := must(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, "", 50))(t)
		if len(msgs) != 1 || msgs[0].Body != "What is open?" {
			t.Fatalf("unexpected talk messages: %+v", msgs)
		}
		if talks := must(e.ProjectTalks(ctx, viewer, e.p.ID))(t); len(talks) != 0 {
			t.Fatalf("expected viewer to see no talks, got %d", len(talks))
		}
		e.refused(skip(e.ProjectTalk(ctx, viewer, e.p.ID, f.bot.UserID)), "forbidden")
		e.refused(skip(e.TalkJobs(ctx, viewer, e.p.ID, f.bot.UserID)), "forbidden")
		e.refused(skip(e.TalkMessages(ctx, viewer, e.p.ID, f.bot.UserID, "", 50)), "forbidden")
		e.refused(skip(e.Job(ctx, viewer, j.ID)), "forbidden")
		e.refused(skip(e.JobSteps(ctx, viewer, j.ID, 0)), "forbidden")
		e.refused(skip(e.MessageJob(ctx, viewer, j.ID, "Nope")), "forbidden")
		e.refused(skip(e.RetryJob(ctx, viewer, j.ID)), "forbidden")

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
		steps := must(e.JobSteps(ctx, member, rj.ID, 0))(t)
		if len(steps) != 1 || steps[0].Body != "Two issues are open." {
			t.Fatalf("unexpected talk steps: %+v", steps)
		}
		select {
		case m := <-memberSub.C:
			if m.TalkID != *j.TalkID {
				t.Fatalf("expected live message with talk_id %s, got %+v", *j.TalkID, m)
			}
		default:
			t.Fatalf("expected live message for project writer")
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
		voBot := e.agent(viewerOwner, "VeraBot")
		must(e.SetAgentSetup(ctx, viewerOwner, voBot.UserID, AgentSetupInput{
			RunnerID: &voRunner.Runner.ID, Program: "codex", WorksFor: worksForMembers, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.UpdateMember(ctx, e.owner, e.ws.ID, viewerOwner.UserID, MemberInput{Role: ptr("viewer")}))(t)
		voSub := e.Live.Subscribe(viewerOwner.UserID, 0)
		defer e.Live.Unsubscribe(voSub)
		e.refused(skip(e.PostTalkMessage(ctx, viewerOwner, e.p.ID, voBot.UserID, "No write")), "forbidden")
		voJob := must(e.PostTalkMessage(ctx, member, e.p.ID, voBot.UserID, "Hello VeraBot"))(t)
		if talks := must(e.ProjectTalks(ctx, viewerOwner, e.p.ID))(t); len(talks) != 1 || talks[0].AgentID != voBot.UserID {
			t.Fatalf("expected agent owner viewer to see own agent talk, got %+v", talks)
		}
		if got := must(e.TalkMessages(ctx, viewerOwner, e.p.ID, voBot.UserID, "", 50))(t); len(got) != 1 {
			t.Fatalf("expected agent owner viewer to read own agent talk messages, got %d", len(got))
		}
		_ = must(e.Job(ctx, viewerOwner, voJob.ID))(t)
		_ = must(e.JobSteps(ctx, viewerOwner, voJob.ID, 0))(t)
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
		page1 := must(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, "", 200))(t)
		if len(page1) != 200 || page1[0].Body != "msg-205" || page1[199].Body != "msg-006" {
			t.Fatalf("unexpected newest page of talk messages: len=%d first=%q last=%q", len(page1), page1[0].Body, page1[len(page1)-1].Body)
		}
		page2 := must(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, page1[len(page1)-1].ID, 200))(t)
		if len(page2) != 6 || page2[0].Body != "msg-005" || page2[5].Body != "What is open?" {
			t.Fatalf("unexpected older page of talk messages: len=%d first=%q last=%q", len(page2), page2[0].Body, page2[len(page2)-1].Body)
		}
	})
}

func TestProposalsLimitAcceptAndRefuse(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("PropBox", worksForOwner)
		worker := e.agent(e.owner, "WorkerBot")
		root := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: worker.UserID, ParentID: &root.ID}))(t)

		// Non-root agent and read-only key cannot propose.
		e.refused(skip(e.ProposeAgent(ctx, worker, e.p.ID, AgentProposalInput{Role: "QA", Program: "codex"})), "forbidden")
		readKey := e.key(e.owner, f.bot.UserID, []string{ScopeRead}, e.p.ID)
		e.refused(skip(e.ProposeAgent(ctx, readKey, e.p.ID, AgentProposalInput{Role: "QA", Program: "codex"})), "forbidden")

		member := e.join("Mia Member", "member")
		writeKey := e.key(e.owner, f.bot.UserID, []string{ScopeRead, ScopeWrite}, e.p.ID)
		var first AgentProposal
		for i := 0; i < 5; i++ {
			p := must(e.ProposeAgent(ctx, writeKey, e.p.ID, AgentProposalInput{
				Role: "Role " + string(rune('A'+i)), Program: "codex", Model: "gpt-5", Instructions: "Secret instructions", Reason: "Need help",
			}))(t)
			if i == 0 {
				first = p
			}
		}
		// Non-manager reader who does not own the proposing/created agent gets no proposal instructions.
		memberProps := must(e.AgentProposals(ctx, member, e.p.ID, "open"))(t)
		if len(memberProps) != 5 || memberProps[0].Instructions != "" {
			t.Fatalf("expected proposal instructions hidden from non-manager, got %+v", memberProps[0])
		}
		ownerProps := must(e.AgentProposals(ctx, e.owner, e.p.ID, "open"))(t)
		if len(ownerProps) != 5 || ownerProps[0].Instructions != "Secret instructions" {
			t.Fatalf("expected proposal instructions visible to manager, got %+v", ownerProps[0])
		}
		// 6th open proposal refused.
		e.refused(skip(e.ProposeAgent(ctx, writeKey, e.p.ID, AgentProposalInput{Role: "Sixth", Program: "codex"})), "wrong_state")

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
		bot := e.agent(e.owner, "Fresh Bot")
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
		nodes := must(e.TeamNodes(ctx, e.owner, e.p.ID))(t)
		if len(nodes) != 1 || !nodes[0].HasSetup || !nodes[0].SetupEnabled {
			t.Fatalf("expected enabled setup on node after first save, got %+v", nodes)
		}

		must(e.SetAgentSetup(ctx, e.owner, bot.UserID, AgentSetupInput{
			Program: "claude code", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: false,
		}))(t)
		nodes = must(e.TeamNodes(ctx, e.owner, e.p.ID))(t)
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

		// Team agent before the first message returns an empty list for readers who can see its talk.
		if got := must(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, "", 50))(t); len(got) != 0 {
			t.Fatalf("expected empty talk list for writer, got %+v", got)
		}
		if got := must(e.TalkMessages(ctx, e.owner, e.p.ID, f.bot.UserID, "", 50))(t); len(got) != 0 {
			t.Fatalf("expected empty talk list for agent owner, got %+v", got)
		}
		if got := must(e.TalkJobs(ctx, member, e.p.ID, f.bot.UserID))(t); len(got) != 0 {
			t.Fatalf("expected no talk jobs, got %+v", got)
		}
		e.refused(skip(e.TalkJobs(ctx, member, e.p.ID, other.UserID)), "not_found")
		// Viewer who does not own the agent is still refused.
		e.refused(skip(e.TalkMessages(ctx, viewer, e.p.ID, f.bot.UserID, "", 50)), "forbidden")
		// Agent outside the team and callers without project access stay 404.
		e.refused(skip(e.TalkMessages(ctx, member, e.p.ID, other.UserID, "", 50)), "not_found")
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

		j1 := must(e.PostTalkMessage(ctx, member, e.p.ID, f.bot.UserID, "First line\nSecond line"))(t)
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
		_ = must(e.PostTalkMessage(ctx, member, e.p.ID, f.bot.UserID, "Follow-up while running"))(t)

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

		msgs := must(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, "", 50))(t)
		if len(msgs) != 3 {
			t.Fatalf("expected 3 talk messages (2 human + 1 answer), got %+v", msgs)
		}
		// Newest first: answer, follow-up, first message.
		if msgs[0].AuthorID != nil || msgs[0].Body != "Part 1 and Part 2." {
			t.Fatalf("unexpected newest message (answer): %+v", msgs[0])
		}
		if deref(msgs[1].AuthorID) != member.UserID || msgs[1].Body != "Follow-up while running" {
			t.Fatalf("unexpected second message: %+v", msgs[1])
		}
		if deref(msgs[2].AuthorID) != member.UserID || msgs[2].Body != "First line\nSecond line" {
			t.Fatalf("unexpected oldest message: %+v", msgs[2])
		}
		e.refused(skip(e.TalkMessages(ctx, viewer, e.p.ID, f.bot.UserID, "", 50)), "forbidden")
	})
}

func TestTalkAnswerLegacyStepsAndPaging(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LegacyTalkBox", worksForMembers)
		member := e.join("Leo Member", "member")

		j := must(e.PostTalkMessage(ctx, member, e.p.ID, f.bot.UserID, "Legacy question"))(t)
		endedAt := f.now.Add(15 * time.Second).UnixMilli()
		e.sql(`UPDATE agent_jobs SET state = 'done', attempt = 1, ended_at = ? WHERE id = ?`, endedAt, j.ID)
		e.sql(`INSERT INTO agent_job_steps (job_id, seq, attempt, kind, title, body, at, ms) VALUES
			(?, 1, 1, 'text', '', 'Before tool', ?, 0),
			(?, 2, 1, 'tool', 'Read', '', ?, 10)`, j.ID, endedAt-200, j.ID, endedAt-100)

		// Empty text after last tool falls back to the text before it.
		page1 := must(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, "", 1))(t)
		if len(page1) != 1 || page1[0].AuthorID != nil || page1[0].Body != "Before tool" {
			t.Fatalf("expected legacy answer fallback on page 1, got %+v", page1)
		}
		page2 := must(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, page1[0].ID, 10))(t)
		if len(page2) != 1 || page2[0].Body != "Legacy question" {
			t.Fatalf("expected human message on page 2 after legacy anchor, got %+v", page2)
		}
	})
}

func TestTalkAnswerFailedAndStopped(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("FailStopTalkBox", worksForMembers)
		member := e.join("Sam Member", "member")

		// Failed job records a one-line answer.
		j1 := must(e.PostTalkMessage(ctx, member, e.p.ID, f.bot.UserID, "Do fail"))(t)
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
		j2 := must(e.PostTalkMessage(ctx, member, e.p.ID, f.bot.UserID, "Do stop"))(t)
		f.now = f.now.Add(2 * time.Second)
		_ = must(e.StopJob(ctx, member, j2.ID))(t)

		msgs := must(e.TalkMessages(ctx, member, e.p.ID, f.bot.UserID, "", 10))(t)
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
		manual := e.agent(e.owner, "ManualBot")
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

		nodes := must(e.TeamNodes(ctx, e.owner, e.p.ID))(t)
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
		nodes = must(e.TeamNodes(ctx, e.owner, e.p.ID))(t)
		for i := range nodes {
			if nodes[i].AgentID == f.bot.UserID {
				if nodes[i].ActiveJob == nil || nodes[i].ActiveJob.ID != openID {
					t.Fatalf("expected active_job %s, got %+v", openID, nodes[i].ActiveJob)
				}
			}
		}
	})
}

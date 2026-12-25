package service

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestRunnerProgramQueueStateAndBackoff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("box-a", worksForOwner)

		// Add a second agent using claude code on the same runner.
		claudeBot := e.runnerAgent(e.owner, "ClaudeBot")
		must(e.SetAgentSetup(ctx, e.owner, claudeBot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "claude code",
			WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)

		is1 := e.issue("Codex 1", IssueInput{AssigneeID: &f.bot.UserID})
		is2 := e.issue("Codex 2", IssueInput{AssigneeID: &f.bot.UserID})
		isC := e.issue("Claude 1", IssueInput{AssigneeID: &claudeBot.UserID})

		poll := func(progs map[string]RunnerProgram, free int) RunnerPollOutput {
			return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-1", Version: "2.2.0", Platform: "darwin/arm64",
				Programs: progs, Free: free,
			}))(t)
		}
		bothOK := map[string]RunnerProgram{
			"codex":       {Version: "1.0", SignedIn: true},
			"claude code": {Version: "2.0", SignedIn: true},
		}
		codexOut := map[string]RunnerProgram{
			"codex":       {Version: "1.0", SignedIn: false},
			"claude code": {Version: "2.0", SignedIn: true},
		}

		// Hand out Codex 1 and confirm running.
		p1 := poll(bothOK, 1)
		if len(p1.Jobs) != 1 || p1.Jobs[0].Issue.ID != is1.ID {
			t.Fatalf("expected Codex 1, got %+v", p1.Jobs)
		}
		j1 := p1.Jobs[0]
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Programs: bothOK,
			Running: []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}, Free: 0,
		}))(t)

		// Sign-out stops the codex queue, re-queues j1 without failing it, notifies once,
		// and lets claude code keep running on the same runner.
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "signed_out", Detail: "login expired"}))
		// Idempotent repeat must not notify twice.
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "signed_out", Detail: "login expired"}))

		j1After := must(e.Job(ctx, e.owner, j1.ID))(t)
		if j1After.State != jobQueued || j1After.WaitCause != waitCauseSignedOut {
			t.Fatalf("expected signed_out job back in queued, got state=%s cause=%s", j1After.State, j1After.WaitCause)
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, e.owner.UserID, noticeRunnerSignedOut); n != 1 {
			t.Fatalf("expected 1 signed_out notice, got %d", n)
		}

		p2 := poll(codexOut, 2)
		if len(p2.Jobs) != 1 || p2.Jobs[0].Issue.ID != isC.ID {
			t.Fatalf("expected only claude job handed out while codex is signed out, got %+v", p2.Jobs)
		}
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Programs: codexOut,
			Running: []RunnerRunningRef{{Job: p2.Jobs[0].ID, Attempt: p2.Jobs[0].Attempt}}, Free: 0,
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, p2.Jobs[0].ID, RunnerEndInput{Attempt: p2.Jobs[0].Attempt, Outcome: "done"}))
		if j2 := must(e.Job(ctx, e.owner, f.jobID(is2.ID)))(t); j2.WaitCause != waitCauseSignedOut {
			t.Fatalf("expected second codex job waiting on signed_out, got cause=%s detail=%s", j2.WaitCause, j2.Detail)
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, e.owner.UserID, noticeRunnerSignedOut); n != 1 {
			t.Fatalf("expected still 1 signed_out notice with 2 jobs waiting, got %d", n)
		}

		// Reporting signed_in true again heals codex and hands out codex jobs.
		p3 := poll(bothOK, 2)
		if len(p3.Jobs) == 0 || p3.Jobs[0].Program != "codex" {
			t.Fatalf("expected codex to resume after signed_in report, got %+v", p3.Jobs)
		}
		codexJob := p3.Jobs[0]
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Programs: bothOK,
			Running: []RunnerRunningRef{{Job: codexJob.ID, Attempt: codexJob.Attempt}}, Free: 0,
		}))(t)

		// Limits without reset time back off 15, 30, 60, 120 minutes, then reset after a done job.
		for i, want := range []time.Duration{15 * time.Minute, 30 * time.Minute, 60 * time.Minute, 120 * time.Minute, 120 * time.Minute} {
			start := f.now
			e.ok(e.RunnerEnd(ctx, f.ra, codexJob.ID, RunnerEndInput{Attempt: codexJob.Attempt, Outcome: "limit", Detail: "rate limited"}))
			got := must(e.Job(ctx, e.owner, codexJob.ID))(t)
			wantUntil := start.Add(want).UnixMilli()
			if got.NotBefore == nil || *got.NotBefore != wantUntil {
				t.Fatalf("step %d: got not_before=%v want %d", i, got.NotBefore, wantUntil)
			}
			// Sibling codex job must also wait while codex is limited.
			if pMid := poll(bothOK, 2); len(pMid.Jobs) != 0 {
				t.Fatalf("step %d: expected no codex jobs handed out before backoff expires, got %+v", i, pMid.Jobs)
			}
			f.now = f.now.Add(want)
			pNext := poll(bothOK, 1)
			if len(pNext.Jobs) != 1 || pNext.Jobs[0].ID != codexJob.ID {
				t.Fatalf("step %d: expected codexJob after backoff, got %+v", i, pNext.Jobs)
			}
			codexJob = pNext.Jobs[0]
			must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-1", Programs: bothOK,
				Running: []RunnerRunningRef{{Job: codexJob.ID, Attempt: codexJob.Attempt}}, Free: 0,
			}))(t)
		}

		// Job ends done -> backoff resets back to 15 minutes.
		e.ok(e.RunnerEnd(ctx, f.ra, codexJob.ID, RunnerEndInput{Attempt: codexJob.Attempt, Outcome: "done"}))
		pOther := poll(bothOK, 1)
		if len(pOther.Jobs) != 1 {
			t.Fatalf("expected second codex job after first done, got %+v", pOther.Jobs)
		}
		jOther := pOther.Jobs[0]
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Programs: bothOK,
			Running: []RunnerRunningRef{{Job: jOther.ID, Attempt: jOther.Attempt}}, Free: 0,
		}))(t)
		resetBase := f.now
		e.ok(e.RunnerEnd(ctx, f.ra, jOther.ID, RunnerEndInput{Attempt: jOther.Attempt, Outcome: "limit"}))
		gotReset := must(e.Job(ctx, e.owner, jOther.ID))(t)
		if gotReset.NotBefore == nil || *gotReset.NotBefore != resetBase.Add(15*time.Minute).UnixMilli() {
			t.Fatalf("expected backoff reset to 15m after done job, got %v", gotReset.NotBefore)
		}
	})
}

// The sign-in check of a program can say yes for a login that the provider refuses. Then
// the job must not start again and again.
func TestRunnerRefusedLoginPauses(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("box-r", worksForOwner)
		e.issue("Codex", IssueInput{AssigneeID: &f.bot.UserID})
		progs := map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}
		poll := func() []RunnerJob {
			return must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs, Free: 1}))(t).Jobs
		}
		refuse := func() RunnerJob {
			t.Helper()
			jobs := poll()
			if len(jobs) != 1 {
				t.Fatalf("expected one job, got %+v", jobs)
			}
			must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Programs: progs,
				Running: []RunnerRunningRef{{Job: jobs[0].ID, Attempt: jobs[0].Attempt}}}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, jobs[0].ID, RunnerEndInput{Attempt: jobs[0].Attempt, Outcome: "signed_out"}))
			return jobs[0]
		}
		refuse()
		j := refuse()
		if jobs := poll(); len(jobs) != 0 {
			t.Fatalf("a refused login started a job without a pause: %+v", jobs)
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, e.owner.UserID, noticeRunnerSignedOut); n != 1 {
			t.Fatalf("got %d notices, want 1", n)
		}
		f.now = f.now.Add(15 * time.Minute)
		refuse()
		if jobs := poll(); len(jobs) != 0 {
			t.Fatalf("expected a longer pause, got %+v", jobs)
		}
		// A person who signed in again does not have to wait.
		if got := must(e.RetryJob(ctx, e.owner, j.ID))(t); got.WaitCause != "" {
			t.Fatalf("the job still waits: %s", got.WaitCause)
		}
		if jobs := poll(); len(jobs) != 1 {
			t.Fatalf("expected the job after a retry, got %+v", jobs)
		}
	})
}

func TestRunnerNoticesNeedsYouAndReport(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		// Non-admin member owns a runner and must see their own runner.* notices, not install notices.
		member := e.join("Mina", "member")
		mBot := e.runnerAgent(member, "MinaBot")
		mCode := must(e.CreateRunnerCode(ctx, member))(t)
		mPair := must(e.PairRunner(ctx, PairRunnerInput{Code: mCode.Code, Name: "mina-box"}, "192.0.2.2"))(t)
		mRA := must(e.RunnerActor(ctx, mPair.Token, "192.0.2.2"))(t)
		now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.pollTimeout = time.Millisecond

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(true), TakeBack: ptr(true)}))(t)
		must(e.SetAgentSetup(ctx, member, mBot.UserID, AgentSetupInput{
			RunnerID: &mPair.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)

		title := "Disk and unpushed check"
		is := must(e.CreateIssue(ctx, member, e.p.ID, IssueInput{Title: &title, AssigneeID: &mBot.UserID}))(t)
		progs := map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}

		// Poll with disk_low and unpushed_worktrees notifies once and shows up on Runner and NeedsYou.
		must(e.PollRunner(ctx, mRA, RunnerPollInput{
			Instance: "m1", Programs: progs, Free: 0, DiskLow: true,
			UnpushedWorktrees: []UnpushedWorktree{{IssueKey: is.Key, Reason: "unpushed commits", Bytes: 2048}},
		}))(t)
		must(e.PollRunner(ctx, mRA, RunnerPollInput{
			Instance: "m1", Programs: progs, Free: 0, DiskLow: true,
			UnpushedWorktrees: []UnpushedWorktree{{IssueKey: is.Key, Reason: "unpushed commits", Bytes: 2048}},
		}))(t)

		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, member.UserID, noticeRunnerDiskLow); n != 1 {
			t.Fatalf("expected 1 disk_low notice, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, member.UserID, noticeRunnerUnpushed); n != 1 {
			t.Fatalf("expected 1 unpushed notice, got %d", n)
		}

		// Add an admin-only notice to ensure non-admin sees only runner.* notices.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.addNotice(ctx, q, member.UserID, noticeBackupFailed, map[string]any{"name": "nightly"})
		}))
		inbox := must(e.Notifications(ctx, member, NotificationQuery{}))(t)
		for _, item := range inbox.Items {
			if !strings.HasPrefix(item.Event.Kind, "runner.") && item.Event.Via == systemActor.Via {
				t.Fatalf("non-admin received non-runner system notice: %+v", item)
			}
		}

		runners := must(e.Runners(ctx, member))(t)
		if len(runners) != 1 || !runners[0].DiskLow || len(runners[0].UnpushedWorktrees) != 1 {
			t.Fatalf("unexpected runner state: %+v", runners)
		}

		// Unseen for 15 minutes with work waiting sends one runner.away notice.
		now = now.Add(16 * time.Minute)
		e.ok(e.CheckMissingRunners(ctx, now))
		e.ok(e.CheckMissingRunners(ctx, now))
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE user_id = ? AND kind = ?`, member.UserID, noticeRunnerAway); n != 1 {
			t.Fatalf("expected 1 runner.away notice, got %d", n)
		}

		needs := must(e.NeedsYou(ctx, member, e.ws.ID))(t)
		kinds := make([]string, 0, len(needs.Agents))
		for _, an := range needs.Agents {
			kinds = append(kinds, an.Kind)
		}
		for _, want := range []string{"disk_low", "unpushed", "runner_away"} {
			if !slices.Contains(kinds, want) {
				t.Fatalf("expected %q in NeedsYou.Agents, got %v", want, kinds)
			}
		}

		// Clearing disk_low and unpushed_worktrees and polling removes them from NeedsYou.
		pHand := must(e.PollRunner(ctx, mRA, RunnerPollInput{
			Instance: "m1", Programs: progs, Free: 1, DiskLow: false,
			UnpushedWorktrees: []UnpushedWorktree{},
		}))(t)
		if len(pHand.Jobs) != 1 {
			t.Fatalf("expected job handed out after recovery, got %+v", pHand.Jobs)
		}
		j := pHand.Jobs[0]
		must(e.PollRunner(ctx, mRA, RunnerPollInput{
			Instance: "m1", Programs: progs,
			Running: []RunnerRunningRef{{Job: j.ID, Attempt: j.Attempt}}, Free: 0,
			DiskLow: false, UnpushedWorktrees: []UnpushedWorktree{},
		}))(t)
		needsAfter := must(e.NeedsYou(ctx, member, e.ws.ID))(t)
		if len(needsAfter.Agents) != 0 {
			t.Fatalf("expected resolved runner needs gone, got %+v", needsAfter.Agents)
		}

		// Failing the job notifies responsibleFor and appears in NeedsYou and Report with next_step.
		e.ok(e.RunnerEnd(ctx, mRA, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "failed", Detail: "compile error"}))
		needsFail := must(e.NeedsYou(ctx, member, e.ws.ID))(t)
		if !slices.ContainsFunc(needsFail.Items, func(n Need) bool {
			return n.Issue.ID == is.ID && n.Reason == "failed" && n.NextStep == "Retry"
		}) {
			t.Fatalf("expected failed job in NeedsYou, got %+v", needsFail.Items)
		}
		rep := must(e.Report(ctx, member, e.ws.ID, ReportQuery{}))(t)
		foundInReport := false
		for _, pr := range rep.Projects {
			for _, it := range pr.Groups.Stuck {
				if it.ID == is.ID && it.Reason == "failed" && it.NextStep == "Retry" {
					foundInReport = true
				}
			}
		}
		if !foundInReport {
			t.Fatalf("expected failed job in Report.Projects.Groups.Stuck, got %+v", rep.Projects)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.kind = 'agent.job_failed' AND n.user_id = ?`, member.UserID); n != 1 {
			t.Fatalf("expected 1 agent.job_failed notification, got %d", n)
		}
	})
}

func TestLateEndAndQuietSuppression(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("box-net", worksForOwner)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{TakeBack: ptr(true), QuietMinutes: ptr(int64(30))}))(t)

		is := e.issue("Network outage", IssueInput{AssigneeID: &f.bot.UserID})
		p := f.poll("n1", nil, 1)
		j := p.Jobs[0]
		f.poll("n1", []RunnerRunningRef{{Job: j.ID, Attempt: j.Attempt}}, 0)
		e.sql(`UPDATE issues SET agent_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), is.ID)

		// Runner seen 5 minutes ago counts as sign of life: quiet must NOT fire.
		f.now = f.now.Add(40 * time.Minute)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.Add(-5*time.Minute).UnixMilli(), f.runner.ID)
		e.ok(e.MarkQuietAgents(ctx, f.now))
		if got := e.state(is.ID); got != agentWorking {
			t.Fatalf("expected working while runner seen <15m ago, got %q", got)
		}

		// Runner away >15 minutes and even past takeBack threshold: issue must NOT be taken back.
		f.now = f.now.Add(3 * time.Hour)
		e.ok(e.MarkQuietAgents(ctx, f.now))
		if got := e.load(is.ID); got.AssigneeID == nil || *got.AssigneeID != f.bot.UserID {
			t.Fatalf("expected issue NOT taken back while open job exists, got assignee=%v", got.AssigneeID)
		}

		// After 24h waitGoneRunnerJobs moves the job to waiting with runner_gone.
		f.now = f.now.Add(24 * time.Hour)
		e.ok(e.waitGoneRunnerJobs(ctx))
		waiting := must(e.Job(ctx, e.owner, j.ID))(t)
		if waiting.State != jobWaiting || waiting.WaitCause != waitCauseRunnerGone {
			t.Fatalf("expected waiting with runner_gone, got state=%s cause=%s", waiting.State, waiting.WaitCause)
		}
		// Still not marked not_started or taken back while waiting.
		e.ok(e.MarkIdleAgents(ctx))
		e.ok(e.MarkQuietAgents(ctx, f.now.Add(2*time.Hour)))
		if got := e.load(is.ID); got.AssigneeID == nil || *got.AssigneeID != f.bot.UserID {
			t.Fatalf("expected waiting issue kept assigned, got assignee=%v", got.AssigneeID)
		}

		// Late result from same runner & attempt is accepted idempotently.
		e.ok(e.RunnerEnd(ctx, f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "done", Detail: "finished offline"}))
		e.ok(e.RunnerEnd(ctx, f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "done", Detail: "finished offline"}))
		doneJob := must(e.Job(ctx, e.owner, j.ID))(t)
		if doneJob.State != jobDone {
			t.Fatalf("expected late done accepted, got %s", doneJob.State)
		}

		// Late result after human reassignment is rejected.
		is2 := e.issue("Reassigned offline", IssueInput{AssigneeID: &f.bot.UserID})
		p2 := f.poll("n1", nil, 1)
		j2 := p2.Jobs[0]
		f.poll("n1", []RunnerRunningRef{{Job: j2.ID, Attempt: j2.Attempt}}, 0)
		f.now = f.now.Add(25 * time.Hour)
		e.ok(e.waitGoneRunnerJobs(ctx))
		other := e.join("Other", "member")
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{AssigneeID: &other.UserID}))(t)
		e.refused(e.RunnerEnd(ctx, f.ra, j2.ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}), "stopped")
	})
}

func TestMidJobDayLimitRequeuesWithoutParentFail(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("box-lim", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner,
			MaxMinutes: 60, MaxJobTokens: ptr(int64(10000)), MaxDayTokens: ptr(int64(100)), Enabled: true,
		}))(t)
		parent := e.issue("Parent", IssueInput{AssigneeID: &f.bot.UserID, Priority: ptr("low")})
		child := e.issue("Child", IssueInput{ParentID: &parent.ID, AssigneeID: &f.bot.UserID, Priority: ptr("urgent")})

		p := f.poll("l1", nil, 1)
		j := p.Jobs[0]
		f.poll("l1", []RunnerRunningRef{{Job: j.ID, Attempt: j.Attempt}}, 0)

		err := e.RunnerSteps(ctx, f.ra, j.ID, RunnerStepsInput{
			Attempt: j.Attempt,
			Usage:   []UsageLine{{Model: "gpt-5", Input: 150}},
		})
		if err == nil || !strings.Contains(err.Error(), "no longer running") {
			t.Fatalf("expected stopped on mid-job day limit, got %v", err)
		}
		got := must(e.Job(ctx, e.owner, j.ID))(t)
		if got.State != jobQueued || got.WaitCause != waitCauseDayLimit || got.NotBefore == nil {
			t.Fatalf("expected queued day_limit with not_before, got %+v", got)
		}
		if e.state(child.ID) == agentStopped {
			t.Fatalf("expected child issue not stopped on day limit")
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = 'child_failed'`); n != 0 {
			t.Fatalf("expected no child_failed input on day limit, got %d", n)
		}

		// Raising the daily limit clears not_before and wakes the job immediately.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner,
			MaxMinutes: 60, MaxJobTokens: ptr(int64(10000)), MaxDayTokens: ptr(int64(5000)), Enabled: true,
		}))(t)
		woken := must(e.Job(ctx, e.owner, j.ID))(t)
		if woken.NotBefore != nil || woken.WaitCause != "" {
			t.Fatalf("expected not_before and wait_cause cleared after raising limit, got %+v", woken)
		}
	})
}

func TestProposalAndBrainPendingNoticesAndNeedsYou(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("box-pb", worksForOwner)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)

		// Proposal notifies project managers and appears in NeedsYou.Agents until refused.
		agentKey := f.bot
		agentKey.KeyID = "test-key"
		agentKey.Scopes = []string{ScopeRead, ScopeWrite}
		prop := must(e.ProposeAgent(ctx, agentKey, e.p.ID, AgentProposalInput{
			Role: "Tester", Program: "codex", Reason: "Need tests",
		}))(t)
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.kind = 'agent.proposal_created' AND n.user_id = ?`, e.owner.UserID); n != 1 {
			t.Fatalf("expected 1 proposal notification, got %d", n)
		}
		needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		if !slices.ContainsFunc(needs.Agents, func(an AgentNeed) bool { return an.Kind == "proposal" && an.ID == prop.ID }) {
			t.Fatalf("expected proposal in NeedsYou.Agents, got %+v", needs.Agents)
		}
		must(e.RefuseAgentProposal(ctx, e.owner, e.p.ID, prop.ID))(t)
		needs2 := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		if slices.ContainsFunc(needs2.Agents, func(an AgentNeed) bool { return an.Kind == "proposal" && an.ID == prop.ID }) {
			t.Fatalf("expected refused proposal removed from NeedsYou.Agents, got %+v", needs2.Agents)
		}
	})
}

func TestDeleteRunnerRequeuesOnlyDeletedRunnerJobs(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("box-del-1", worksForOwner)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)

		// is1 stays queued (never started). is2 is running. is3 waits for a different cause.
		is1 := e.issue("Queued before delete", IssueInput{AssigneeID: &f.bot.UserID})
		j1 := must(e.IssueJobs(ctx, e.owner, is1.ID))(t)[0]

		is2 := e.issue("Running before delete", IssueInput{AssigneeID: &f.bot.UserID})
		j2 := must(e.IssueJobs(ctx, e.owner, is2.ID))(t)[0]
		pStart := f.poll("d1", nil, 1)
		if len(pStart.Jobs) != 1 {
			t.Fatalf("expected 1 started job, got %d", len(pStart.Jobs))
		}
		if pStart.Jobs[0].ID == j1.ID {
			j1, j2 = j2, j1
			is1, is2 = is2, is1
		}
		f.poll("d1", []RunnerRunningRef{{Job: j2.ID, Attempt: pStart.Jobs[0].Attempt}}, 0)

		is3 := e.issue("Waiting for repo", IssueInput{AssigneeID: &f.bot.UserID})
		j3 := must(e.IssueJobs(ctx, e.owner, is3.ID))(t)[0]
		e.sql(`UPDATE agent_jobs SET state = 'waiting', wait_cause = ?, detail = 'Choose a repo' WHERE id = ?`, waitCauseRepo, j3.ID)
		e.sql(`UPDATE issues SET agent_state = ? WHERE id = ?`, agentWaiting, is3.ID)

		// Delete the runner: queued and running jobs become waiting with runner_deleted; issue agent_state matches.
		e.ok(e.DeleteRunner(ctx, e.owner, f.runner.ID))
		for _, tc := range []struct {
			name    string
			jobID   string
			issueID string
			cause   string
		}{
			{"queued", j1.ID, is1.ID, waitCauseRunnerDeleted},
			{"running", j2.ID, is2.ID, waitCauseRunnerDeleted},
			{"other", j3.ID, is3.ID, waitCauseRepo},
		} {
			gotJob := must(e.Job(ctx, e.owner, tc.jobID))(t)
			if gotJob.State != jobWaiting || gotJob.WaitCause != tc.cause {
				t.Fatalf("%s job: got state=%s wait_cause=%q, want waiting/%q", tc.name, gotJob.State, gotJob.WaitCause, tc.cause)
			}
			gotIssue := must(e.Issue(ctx, e.owner, tc.issueID))(t)
			if deref(gotIssue.AgentState) != agentWaiting {
				t.Fatalf("%s issue: got agent_state=%q, want %q", tc.name, deref(gotIssue.AgentState), agentWaiting)
			}
		}

		// Pair a replacement runner and assign it to the agent setup.
		code := must(e.CreateRunnerCode(ctx, e.owner))(t)
		r2 := must(e.PairRunner(ctx, PairRunnerInput{Code: code.Code, Name: "box-del-2"}, "192.0.2.9"))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &r2.Runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)

		// Only runner_deleted jobs return to queued; other waiting jobs stay waiting.
		for _, tc := range []struct {
			name    string
			jobID   string
			issueID string
		}{
			{"queued", j1.ID, is1.ID},
			{"running", j2.ID, is2.ID},
		} {
			gotJob := must(e.Job(ctx, e.owner, tc.jobID))(t)
			if gotJob.State != jobQueued || gotJob.WaitCause != waitCauseRunnerAway || deref(gotJob.RunnerID) != r2.Runner.ID {
				t.Fatalf("%s job after reassign: %+v", tc.name, gotJob)
			}
			gotIssue := must(e.Issue(ctx, e.owner, tc.issueID))(t)
			if deref(gotIssue.AgentState) != agentQueued {
				t.Fatalf("%s issue after reassign: got agent_state=%q, want %q", tc.name, deref(gotIssue.AgentState), agentQueued)
			}
		}
		gotOther := must(e.Job(ctx, e.owner, j3.ID))(t)
		if gotOther.State != jobWaiting || gotOther.WaitCause != waitCauseRepo {
			t.Fatalf("unrelated waiting job must stay waiting/repo, got state=%s wait_cause=%q", gotOther.State, gotOther.WaitCause)
		}

		// Both requeued jobs are handed out on the new runner's poll.
		ra2 := must(e.RunnerActor(ctx, r2.Token, "192.0.2.9"))(t)
		poll2 := must(e.PollRunner(ctx, ra2, RunnerPollInput{
			Instance: "d2",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:     2,
		}))(t)
		if len(poll2.Jobs) != 2 {
			t.Fatalf("expected 2 requeued jobs handed out on new runner poll, got %d", len(poll2.Jobs))
		}
	})
}

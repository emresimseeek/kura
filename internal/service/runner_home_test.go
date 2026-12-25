package service

import (
	"slices"
	"testing"
	"time"
)

func TestRunnerAwayAndBackOrder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("home-laptop", worksForOwner)
		is := e.issue("Laptop sleeps", IssueInput{AssigneeID: &f.bot.UserID})

		p1 := f.poll("i1", nil, 1)
		if len(p1.Jobs) != 1 {
			t.Fatalf("expected 1 handed job, got %+v", p1.Jobs)
		}
		j := p1.Jobs[0]
		f.poll("i1", []RunnerRunningRef{{Job: j.ID, Attempt: j.Attempt}}, 0)

		// Away past 15m: marked away, still kept on this runner and never handed out twice.
		f.now = f.now.Add(20 * time.Minute)
		e.ok(e.CheckMissingRunners(ctx, f.now))
		awayJob := must(e.Job(ctx, e.owner, j.ID))(t)
		if !awayJob.RunnerAway || awayJob.State != jobRunning {
			t.Fatalf("expected running job with runner_away=true, got %+v", awayJob)
		}
		needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		if !slices.ContainsFunc(needs.Agents, func(n AgentNeed) bool { return n.Kind == "runner_away" }) {
			t.Fatalf("expected runner_away need, got %+v", needs.Agents)
		}
		e.ok(e.waitGoneRunnerJobs(ctx))
		still := must(e.Job(ctx, e.owner, j.ID))(t)
		if still.State != jobRunning {
			t.Fatalf("job must stay running before 24h limit, got %s", still.State)
		}

		// Back before the 24h limit: keeps running same attempt and delivers new inputs.
		f.now = f.now.Add(2 * time.Hour)
		must(e.MessageJob(ctx, e.owner, j.ID, "keep going"))(t)
		back := f.poll("i1", []RunnerRunningRef{{Job: j.ID, Attempt: j.Attempt}}, 0)
		if len(back.Stop) != 0 {
			t.Fatalf("runner returning before limit must not be stopped, got %+v", back.Stop)
		}
		if len(back.Inputs) != 1 || len(back.Inputs[0].Items) != 1 {
			t.Fatalf("expected queued input delivered on return, got %+v", back.Inputs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "done"}))
		if got := must(e.Job(ctx, e.owner, j.ID))(t); got.State != jobDone {
			t.Fatalf("expected done, got %s", got.State)
		}

		// Second job: away past 24h limit moves it to waiting (runner_gone).
		is2 := e.issue("Laptop gone", IssueInput{AssigneeID: &f.bot.UserID})
		p2 := f.poll("i1", nil, 1)
		j2 := p2.Jobs[0]
		f.poll("i1", []RunnerRunningRef{{Job: j2.ID, Attempt: j2.Attempt}}, 0)
		f.now = f.now.Add(25 * time.Hour)
		e.ok(e.waitGoneRunnerJobs(ctx))
		if got := must(e.Job(ctx, e.owner, j2.ID))(t); got.State != jobWaiting || got.WaitCause != waitCauseRunnerGone {
			t.Fatalf("expected waiting runner_gone after 24h, got %+v", got)
		}
		// Returning after 24h without reassignment gets stop order on poll, but late /end still succeeds.
		backLate := f.poll("i1", []RunnerRunningRef{{Job: j2.ID, Attempt: j2.Attempt}}, 0)
		if len(backLate.Stop) != 1 || backLate.Stop[0].Job != j2.ID {
			t.Fatalf("expected stop order on return after 24h, got %+v", backLate.Stop)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j2.ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done"}))
		if got := e.load(is.ID); got.ID == "" {
			t.Fatal("missing first issue")
		}
		if got := e.load(is2.ID); got.ID == "" {
			t.Fatal("missing second issue")
		}
	})
}

func TestMoveAgentToAnotherRunner(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("home-a", worksForOwner)
		code2 := must(e.CreateRunnerCode(ctx, e.owner))(t)
		r2 := must(e.PairRunner(ctx, PairRunnerInput{Code: code2.Code, Name: "home-b", Platform: "windows/amd64"}, "127.0.0.1"))(t)
		ra2 := RunnerActor{RunnerID: r2.Runner.ID, UserID: e.owner.UserID, Name: r2.Runner.Name}
		home := false
		cloud := true
		f.poll("a1", nil, 1)
		must(e.PollRunner(ctx, ra2, RunnerPollInput{
			Instance:    "b1",
			InContainer: &cloud,
			Programs:    map[string]RunnerProgram{"codex": {Version: "0.180.0", SignedIn: true}},
			Free:        1,
		}))(t)
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance:    "a1",
			InContainer: &home,
			Programs:    map[string]RunnerProgram{"codex": {Version: "0.180.0", SignedIn: true}},
			Free:        1,
		}))(t)

		runners := must(e.Runners(ctx, e.owner))(t)
		var gotA, gotB *Runner
		for i := range runners {
			if runners[i].ID == f.runner.ID {
				gotA = &runners[i]
			}
			if runners[i].ID == r2.Runner.ID {
				gotB = &runners[i]
			}
		}
		if gotA == nil || gotA.InContainer == nil || *gotA.InContainer {
			t.Fatalf("expected home-a in_container=false, got %+v", gotA)
		}
		if gotB == nil || gotB.InContainer == nil || !*gotB.InContainer {
			t.Fatalf("expected home-b in_container=true, got %+v", gotB)
		}

		// Security: another user cannot move this agent or point it at their runner.
		other := e.join("Other", "member")
		e.refused(skip(e.SetAgentSetup(ctx, other, f.bot.UserID, AgentSetupInput{
			RunnerID: &r2.Runner.ID, Program: "codex", WorksFor: worksForOwner, Enabled: true,
		})), "not_found")
		otherCode := must(e.CreateRunnerCode(ctx, other))(t)
		otherRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: otherCode.Code, Name: "other-box"}, "127.0.0.1"))(t)
		e.refused(skip(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &otherRunner.Runner.ID, Program: "codex", WorksFor: worksForOwner, Enabled: true,
		})), "not_found")

		// Case 1: old runner online -> confirms stop, hands over with stop reason "move", then moves on /end.
		is1 := e.issue("Online move", IssueInput{AssigneeID: &f.bot.UserID})
		p1 := f.poll("a1", nil, 1)
		j1 := p1.Jobs[0]
		f.poll("a1", []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}, 0)
		e.ok(e.RunnerSession(ctx, f.ra, j1.ID, RunnerSessionInput{Attempt: j1.Attempt, Session: "sess-a"}))

		noStop := false
		e.refused(skip(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &r2.Runner.ID, Program: "codex", WorksFor: worksForOwner, StopRunning: &noStop, Enabled: true,
		})), "job_running")

		yesStop := true
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &r2.Runner.ID, Program: "codex", WorksFor: worksForOwner, StopRunning: &yesStop, Enabled: true,
		}))(t)

		movePoll := f.poll("a1", []RunnerRunningRef{{Job: j1.ID, Attempt: j1.Attempt}}, 0)
		if len(movePoll.Stop) != 1 || movePoll.Stop[0].Job != j1.ID || movePoll.Stop[0].Reason != "move" {
			t.Fatalf("expected move stop order for old runner, got %+v", movePoll.Stop)
		}
		// While handing over, the old runner can still append handover steps.
		e.ok(e.RunnerSteps(ctx, f.ra, j1.ID, RunnerStepsInput{
			Attempt: j1.Attempt,
			Steps:   []RunnerStepInput{{Seq: 1, Kind: "status", Title: "Handover left"}},
		}))
		// Finishing the old attempt completes the move and queues resume on home-b without old session.
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "stopped", Detail: "Moved to another runner"}))
		afterMove := must(e.Job(ctx, e.owner, j1.ID))(t)
		if afterMove.State != jobQueued || deref(afterMove.RunnerID) != r2.Runner.ID || afterMove.Reason != "resume" {
			t.Fatalf("expected queued resume on home-b, got %+v", afterMove)
		}
		pB := must(e.PollRunner(ctx, ra2, RunnerPollInput{
			Instance: "b1",
			Programs: map[string]RunnerProgram{"codex": {Version: "0.180.0", SignedIn: true}},
			Free:     1,
		}))(t)
		if len(pB.Jobs) != 1 || pB.Jobs[0].ID != j1.ID || pB.Jobs[0].Session != "" {
			t.Fatalf("expected home-b to receive resumed job with fresh session, got %+v", pB.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, ra2, j1.ID, RunnerEndInput{Attempt: pB.Jobs[0].Attempt, Outcome: "done"}))
		if is1.ID == "" {
			t.Fatal("missing issue")
		}

		// Case 2: old runner away -> moves immediately, old runner learns job ended on return and cannot push.
		is2 := e.issue("Away move", IssueInput{AssigneeID: &f.bot.UserID})
		p2 := must(e.PollRunner(ctx, ra2, RunnerPollInput{
			Instance: "b1",
			Programs: map[string]RunnerProgram{"codex": {Version: "0.180.0", SignedIn: true}},
			Free:     1,
		}))(t)
		j2 := p2.Jobs[0]
		must(e.PollRunner(ctx, ra2, RunnerPollInput{
			Instance: "b1",
			Running:  []RunnerRunningRef{{Job: j2.ID, Attempt: j2.Attempt}},
			Programs: map[string]RunnerProgram{"codex": {Version: "0.180.0", SignedIn: true}},
			Free:     0,
		}))(t)
		f.now = f.now.Add(5 * time.Minute)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, StopRunning: &yesStop, Enabled: true,
		}))(t)
		movedAway := must(e.Job(ctx, e.owner, j2.ID))(t)
		if movedAway.State != jobQueued || deref(movedAway.RunnerID) != f.runner.ID {
			t.Fatalf("expected immediate move to home-a, got %+v", movedAway)
		}
		// Returning old runner learns its job ended and cannot request git tokens.
		oldBack := must(e.PollRunner(ctx, ra2, RunnerPollInput{
			Instance: "b1",
			Running:  []RunnerRunningRef{{Job: j2.ID, Attempt: j2.Attempt}},
			Programs: map[string]RunnerProgram{"codex": {Version: "0.180.0", SignedIn: true}},
			Free:     0,
		}))(t)
		if len(oldBack.Stop) != 1 || oldBack.Stop[0].Job != j2.ID {
			t.Fatalf("expected stop order for returning away runner, got %+v", oldBack.Stop)
		}
		e.refused(skip(e.RunnerGitToken(ctx, ra2, j2.ID, RunnerGitTokenInput{Attempt: j2.Attempt, For: "push"})), "stopped")
		if is2.ID == "" {
			t.Fatal("missing issue 2")
		}
	})
}

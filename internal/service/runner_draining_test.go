package service

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func (f *runnerFixture) pollVer(instance, version string, finishing *bool, running []RunnerRunningRef, free int) RunnerPollOutput {
	f.t.Helper()
	return must(f.PollRunner(f.t.Context(), f.ra, RunnerPollInput{
		Instance: instance, Version: version, Finishing: finishing, Platform: "darwin/arm64",
		Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
		Running:  running, Free: free,
	}))(f.t)
}

func (f *runnerFixture) loadMyRunner() Runner {
	f.t.Helper()
	for _, r := range must(f.Runners(f.t.Context(), f.owner))(f.t) {
		if r.ID == f.runner.ID {
			return r
		}
	}
	f.t.Fatalf("runner %s not found", f.runner.ID)
	return Runner{}
}

func TestRunnerFinishingOnReplaceAndIsolation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, Enabled: true,
		}))(t)

		is1 := e.issue("Old job", IssueInput{AssigneeID: &f.bot.UserID})
		j1 := f.jobID(is1.ID)
		pA1 := f.pollVer("inst-A", "2.4.0", ptr(false), nil, 4)
		if len(pA1.Jobs) != 1 || pA1.Jobs[0].ID != j1 {
			t.Fatalf("expected j1 handed to A, got %+v", pA1.Jobs)
		}
		f.pollVer("inst-A", "2.4.0", ptr(false), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 3)

		// Queue j2 while A still runs j1. B (2.4.1) replaces A.
		is2 := e.issue("New job", IssueInput{AssigneeID: &f.bot.UserID})
		j2 := f.jobID(is2.ID)
		pB1 := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)
		if pB1.Finishing {
			t.Fatal("new active process B must not be marked finishing")
		}
		if len(pB1.Jobs) != 1 || pB1.Jobs[0].ID != j2 {
			t.Fatalf("expected only j2 handed to B, got %+v", pB1.Jobs)
		}
		if got1 := must(e.Job(ctx, e.owner, j1))(t); got1.State != jobRunning || got1.Interrupts != 0 {
			t.Fatalf("B's poll disturbed A's running job j1: %+v", got1)
		}
		f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 3)

		// Runners list shows A finishing 1 job with version 2.4.0 while B stays 2.4.1.
		rMid := f.loadMyRunner()
		if rMid.Version != "2.4.1" || rMid.Finishing == nil || rMid.Finishing.Version != "2.4.0" || rMid.Finishing.RunningJobs != 1 {
			t.Fatalf("unexpected runner finishing state: version=%q finishing=%+v", rMid.Version, rMid.Finishing)
		}

		// Messages reach only the owning process.
		must(e.MessageJob(ctx, e.owner, j1, "for A"))(t)
		must(e.MessageJob(ctx, e.owner, j2, "for B"))(t)

		// Even an in-flight finishing:false poll from A stays in the finishing slot and gets only j1's message.
		pA2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-A", Version: "2.4.0", Finishing: ptr(false), Platform: "linux/arm64",
			Programs: map[string]RunnerProgram{"claude code": {Version: "9.9.9", SignedIn: true}},
			Running:  []RunnerRunningRef{{Job: j1, Attempt: 1}, {Job: j2, Attempt: 1}}, Free: 4,
		}))(t)
		if !pA2.Finishing {
			t.Fatal("expected A to receive finishing=true")
		}
		if len(pA2.Jobs) != 0 {
			t.Fatalf("finishing process A must not get new jobs: %+v", pA2.Jobs)
		}
		if len(pA2.Inputs) != 1 || pA2.Inputs[0].Job != j1 {
			t.Fatalf("expected only j1 input for A, got %+v", pA2.Inputs)
		}
		if len(pA2.Stop) != 1 || pA2.Stop[0].Job != j2 || pA2.Stop[0].Reason != jobStopped {
			t.Fatalf("expected stop order for foreign job j2 reported by A, got %+v", pA2.Stop)
		}
		if got2 := must(e.Job(ctx, e.owner, j2))(t); got2.State != jobRunning {
			t.Fatalf("A falsely reporting j2 must not modify j2: %+v", got2)
		}
		// A's poll must not overwrite B's metadata/programs.
		rAfterA := f.loadMyRunner()
		if _, leaked := rAfterA.Programs["claude code"]; leaked || rAfterA.Version != "2.4.1" {
			t.Fatalf("A's poll overwrote B's metadata: %+v", rAfterA.Programs)
		}

		// B reporting j1 gets stop without disturbing j1, and gets only j2's input.
		pB2 := f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j1, Attempt: 1}, {Job: j2, Attempt: 1}}, 3)
		if len(pB2.Inputs) != 1 || pB2.Inputs[0].Job != j2 {
			t.Fatalf("expected only j2 input for B, got %+v", pB2.Inputs)
		}
		if len(pB2.Stop) != 1 || pB2.Stop[0].Job != j1 || pB2.Stop[0].Reason != jobStopped {
			t.Fatalf("expected stop order for foreign job j1 reported by B, got %+v", pB2.Stop)
		}
		if got1 := must(e.Job(ctx, e.owner, j1))(t); got1.State != jobRunning {
			t.Fatalf("B falsely reporting j1 must not modify j1: %+v", got1)
		}

		// Ending j1 hides runner.finishing immediately and lets A finish cleanly, then refuse A with 409 replaced.
		e.ok(e.RunnerEnd(ctx, f.ra, j1, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		if rDone := f.loadMyRunner(); rDone.Finishing != nil {
			t.Fatalf("expected runner.finishing omitted once last job ended, got %+v", rDone.Finishing)
		}
		pADone := f.pollVer("inst-A", "2.4.0", ptr(true), nil, 0)
		if !pADone.Finishing || len(pADone.Jobs) != 0 || len(pADone.Inputs) != 0 || len(pADone.Stop) != 0 {
			t.Fatalf("expected clean finishing answer for A, got %+v", pADone)
		}
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Finishing: ptr(false), Free: 1})), "replaced")

		// B's job is untouched.
		if got2 := must(e.Job(ctx, e.owner, j2))(t); got2.State != jobRunning {
			t.Fatalf("expected j2 still running on B, got %+v", got2)
		}
	})
}

func TestRunnerDualLongPollsIndependentSeqSynctest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			f := e.runnerSetup("DualBox", worksForOwner)
			e.clock = time.Now
			f.pollTimeout = 25 * time.Second
			must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(2))}))(t)
			must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
			}))(t)

			is1 := e.issue("A job", IssueInput{AssigneeID: &f.bot.UserID})
			j1 := f.jobID(is1.ID)
			pA := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Version: "2.4.0", Finishing: ptr(false), Free: 2}))(t)
			must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Version: "2.4.0", Finishing: ptr(false), Running: []RunnerRunningRef{{Job: pA.Jobs[0].ID, Attempt: 1}}, Free: 1}))(t)
			// B replaces A with no queued job, so A moves into the finishing slot.
			must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-B", Version: "2.4.1", Finishing: ptr(false), Free: 2}))(t)

			// Both A and B long-poll concurrently without superseding each other.
			resA := make(chan RunnerPollOutput, 1)
			resB := make(chan RunnerPollOutput, 1)
			var wg sync.WaitGroup
			wg.Go(func() {
				out, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Version: "2.4.0", Finishing: ptr(true), Running: []RunnerRunningRef{{Job: j1, Attempt: 1}}, Free: 0})
				if err != nil {
					t.Errorf("A poll failed: %v", err)
				}
				resA <- out
			})
			wg.Go(func() {
				out, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-B", Version: "2.4.1", Finishing: ptr(false), Free: 1})
				if err != nil {
					t.Errorf("B poll failed: %v", err)
				}
				resB <- out
			})
			synctest.Wait()
			f.runners.mu.Lock()
			_, waitA := f.runners.waiters[runnerWaitKey{runnerID: f.runner.ID, drain: true}]
			_, waitB := f.runners.waiters[runnerWaitKey{runnerID: f.runner.ID, drain: false}]
			f.runners.mu.Unlock()
			if !waitA || !waitB {
				t.Fatalf("expected both polls waiting concurrently, waitA=%v waitB=%v", waitA, waitB)
			}

			// A message to j1 wakes A with the input; B wakes without j1's input.
			must(e.MessageJob(ctx, e.owner, j1, "hello A"))(t)
			select {
			case outA := <-resA:
				if !outA.Finishing || len(outA.Inputs) != 1 || outA.Inputs[0].Job != j1 {
					t.Fatalf("unexpected woken A output: %+v", outA)
				}
			case <-time.After(time.Second):
				t.Fatal("A was not woken")
			}
			wg.Wait()
			outB := <-resB
			if outB.Finishing || len(outB.Inputs) != 0 || len(outB.Jobs) != 0 {
				t.Fatalf("unexpected B output: %+v", outB)
			}
		})
	})
}

func TestRunnerSelfInitiatedFinishing(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("SelfBox", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(2))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)

		// Unknown instance trying to finish is refused with 409 replaced.
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "ghost", Finishing: ptr(true), Free: 0})), "replaced")

		// Active instance with no jobs finishes cleanly right away, then gets 409 replaced.
		f.pollVer("inst-idle", "2.4.0", ptr(false), nil, 2)
		pIdle := f.pollVer("inst-idle", "2.4.0", ptr(true), nil, 0)
		if !pIdle.Finishing || len(pIdle.Jobs) != 0 {
			t.Fatalf("expected immediate finishing output when idle, got %+v", pIdle)
		}
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-idle", Finishing: ptr(false), Free: 1})), "replaced")

		// Active instance with one confirmed job and one unconfirmed handed job enters self-drain:
		// reporting only the confirmed job revokes the unconfirmed job so a new process takes it.
		is1 := e.issue("Keep job", IssueInput{AssigneeID: &f.bot.UserID})
		is2 := e.issue("Drop unconfirmed", IssueInput{AssigneeID: &f.bot.UserID})
		j1, j2 := f.jobID(is1.ID), f.jobID(is2.ID)
		p1 := f.pollVer("inst-A", "2.4.0", ptr(false), nil, 2)
		if len(p1.Jobs) != 2 {
			t.Fatalf("expected 2 jobs handed, got %d", len(p1.Jobs))
		}
		var k2 string
		for _, rj := range p1.Jobs {
			if rj.ID == j2 {
				k2 = rj.Key
			}
		}
		// Self-drain reporting only j1 in running.
		pDrain := f.pollVer("inst-A", "2.4.0", ptr(true), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 0)
		if !pDrain.Finishing {
			t.Fatal("expected finishing=true on self-drain")
		}
		e.refused(skip(e.KeyActor(ctx, k2, "mcp", "")), "bad_key")
		if got1 := must(e.Job(ctx, e.owner, j1))(t); got1.State != jobRunning {
			t.Fatalf("expected j1 confirmed running on self-drain, got %+v", got1)
		}
		rSelf := f.loadMyRunner()
		if !rSelf.Online || rSelf.Finishing == nil || rSelf.Finishing.RunningJobs != 1 || rSelf.Finishing.Version != "2.4.0" {
			t.Fatalf("expected online runner with finishing=1 job during self-drain, got %+v", rSelf)
		}

		// New process B arrives and takes j2 while A still finishes j1.
		pB := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 2)
		if len(pB.Jobs) != 1 || pB.Jobs[0].ID != j2 {
			t.Fatalf("expected B to take released j2, got %+v", pB.Jobs)
		}
	})
}

func TestRunnerFinishingLimitsAndActions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LimBox", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(2))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)

		is1 := e.issue("Drain task", IssueInput{AssigneeID: &f.bot.UserID})
		is2 := e.issue("Active task", IssueInput{AssigneeID: &f.bot.UserID})
		is3 := e.issue("Overflow task", IssueInput{AssigneeID: &f.bot.UserID})
		j1, j2, j3 := f.jobID(is1.ID), f.jobID(is2.ID), f.jobID(is3.ID)

		pA := f.pollVer("inst-A", "2.4.0", ptr(false), nil, 1)
		if len(pA.Jobs) != 1 || pA.Jobs[0].ID != j1 {
			t.Fatalf("expected j1 on A, got %+v", pA.Jobs)
		}
		f.pollVer("inst-A", "2.4.0", ptr(false), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 0)

		// B polls with free=5, but max_jobs=2 minus A's 1 job allows only 1 job (j2, not j3).
		pB := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 5)
		if len(pB.Jobs) != 1 || pB.Jobs[0].ID != j2 {
			t.Fatalf("expected shared max_jobs cap to hand only j2 to B, got %+v", pB.Jobs)
		}
		f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 4)
		if pBMore := f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 4); len(pBMore.Jobs) != 0 {
			t.Fatalf("expected j3 blocked by shared max_jobs, got %+v", pBMore.Jobs)
		}
		_ = j3

		// Insert a worktree action on is1 (held by A), one on is3 (free), and a git action on is1 (held by A).
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at) VALUES ('ga-d', ?, 'token', 1, 'org', 's', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES ('gr-d', ?, 'ga-d', 1, 'org/repo', 'main', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled_at, created_at) VALUES ('pr-d', ?, 'gr-d', 1, 1)`, e.p.ID)
		nowMs := f.now.UnixMilli()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, created_at, updated_at)
			VALUES ('wt-held', ?, ?, '', 1, 'push', 'queued', '', ?, ?),
			       ('wt-free', ?, ?, '', 1, 'push', 'queued', '', ?, ?)`,
			f.runner.ID, is1.Key, nowMs, nowMs,
			f.runner.ID, is3.Key, nowMs, nowMs)
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at)
			VALUES ('gt-held', ?, 'gr-d', ?, ?, ?, 1, 'follow', 'kura/b1', 'main', 'abc', 'def', 'behind', 'Bot', 'b@example.com', 'queued', '', ?, ?, ?)`,
			f.runner.ID, e.p.ID, is1.ID, f.bot.UserID, nowMs, nowMs, nowMs)

		// Finishing process A never receives worktree or git actions.
		pAact := f.pollVer("inst-A", "2.4.0", ptr(true), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 0)
		if len(pAact.WorktreeActions) != 0 || len(pAact.GitActions) != 0 {
			t.Fatalf("finishing process received actions: wt=%+v git=%+v", pAact.WorktreeActions, pAact.GitActions)
		}
		// Active process B receives only wt-free; wt-held and gt-held wait.
		pBact := f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 4)
		if len(pBact.WorktreeActions) != 1 || pBact.WorktreeActions[0].ID != "wt-free" || len(pBact.GitActions) != 0 {
			t.Fatalf("expected only wt-free for B while A holds is1, got wt=%+v git=%+v", pBact.WorktreeActions, pBact.GitActions)
		}

		// Even past the 1-hour expiry window, actions blocked by A's job stay queued instead of failing.
		f.now = f.now.Add(2 * time.Hour)
		f.pollVer("inst-A", "2.4.0", ptr(true), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 0)
		f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 4)
		if st := e.count(`SELECT COUNT(*) FROM runner_worktree_actions WHERE id = 'wt-held' AND state = 'queued'`); st != 1 {
			t.Fatal("wt-held expired while finishing job held its copy")
		}
		if st := e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE id = 'gt-held' AND state = 'queued'`); st != 1 {
			t.Fatal("gt-held expired while finishing job held its copy")
		}

		// Once A finishes j1, B immediately receives wt-held and gt-held.
		e.ok(e.RunnerEnd(ctx, f.ra, j1, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		pBafter := f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 4)
		if len(pBafter.WorktreeActions) != 1 || pBafter.WorktreeActions[0].ID != "wt-held" {
			t.Fatalf("expected wt-held delivered after j1 ended, got %+v", pBafter.WorktreeActions)
		}
		if len(pBafter.GitActions) != 1 || pBafter.GitActions[0].ID != "gt-held" {
			t.Fatalf("expected gt-held delivered after j1 ended, got %+v", pBafter.GitActions)
		}
	})
}

func TestRunnerFinishingThirdProcessRule(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("ThirdBox", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, Enabled: true,
		}))(t)

		is1 := e.issue("Job A", IssueInput{AssigneeID: &f.bot.UserID})
		j1 := f.jobID(is1.ID)
		pA := f.pollVer("inst-A", "2.4.0", ptr(false), nil, 4)
		kA := pA.Jobs[0].Key
		f.pollVer("inst-A", "2.4.0", ptr(false), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 3)

		// B replaces A -> A enters finishing slot.
		is2 := e.issue("Job B", IssueInput{AssigneeID: &f.bot.UserID})
		j2 := f.jobID(is2.ID)
		pB := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)
		if len(pB.Jobs) != 1 || pB.Jobs[0].ID != j2 {
			t.Fatalf("expected j2 handed to B, got %+v", pB.Jobs)
		}
		f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 3)

		// C arrives when B is idle? First verify an idle legacy B2 does NOT evict A.
		// Start with B having 1 job: C replaces B -> B enters finishing slot, A is evicted and j1 re-queued once.
		f.pollVer("inst-C", "2.4.2", ptr(false), nil, 4)
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Finishing: ptr(true), Running: []RunnerRunningRef{{Job: j1, Attempt: 1}}, Free: 0})), "replaced")
		e.refused(skip(e.KeyActor(ctx, kA, "mcp", "")), "bad_key")
		got1 := must(e.Job(ctx, e.owner, j1))(t)
		if got1.State != jobQueued || got1.Interrupts != 1 || got1.Reason != "resume" {
			t.Fatalf("expected evicted A's job j1 re-queued once, got %+v", got1)
		}
		if rNow := f.loadMyRunner(); rNow.Finishing == nil || rNow.Finishing.Version != "2.4.1" || rNow.Finishing.RunningJobs != 1 {
			t.Fatalf("expected B in finishing slot, got %+v", rNow.Finishing)
		}

		// Legacy runner D (omits finishing) replaces C (which has 0 running jobs) -> B keeps the finishing slot!
		f.pollVer("inst-D", "2.3.0", nil, nil, 4)
		pBkeep := f.pollVer("inst-B", "2.4.1", ptr(true), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 0)
		if !pBkeep.Finishing {
			t.Fatal("expected B to remain in finishing slot when C had no running jobs")
		}
		// Replacing D (legacy 2.3.0) with E returns 409 replaced to D immediately, still keeping B.
		f.pollVer("inst-E", "2.4.3", ptr(false), nil, 4)
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-D", Free: 1})), "replaced")
		if rAfter := f.loadMyRunner(); rAfter.Finishing == nil || rAfter.Finishing.Version != "2.4.1" {
			t.Fatalf("expected B still in finishing slot, got %+v", rAfter.Finishing)
		}
	})
}

func TestRunnerFinishingSilenceTimeoutAndLegacy(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("TimeoutBox", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(2))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)

		is1 := e.issue("Silent drain", IssueInput{AssigneeID: &f.bot.UserID})
		j1 := f.jobID(is1.ID)
		pA := f.pollVer("inst-A", "2.4.0", ptr(false), nil, 2)
		kA := pA.Jobs[0].Key
		f.pollVer("inst-A", "2.4.0", ptr(false), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 1)

		// B replaces A; A stops polling and disappears past runnerMissingAfter (15m).
		f.pollVer("inst-B", "2.4.1", ptr(false), nil, 2)
		f.now = f.now.Add(16 * time.Minute)
		e.ok(e.CheckMissingRunners(ctx, f.now))

		// A is barred with 409 replaced, its key is revoked, and j1 is queued once (not running twice).
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Finishing: ptr(true), Running: []RunnerRunningRef{{Job: j1, Attempt: 1}}, Free: 0})), "replaced")
		e.refused(skip(e.KeyActor(ctx, kA, "mcp", "")), "bad_key")
		got1 := must(e.Job(ctx, e.owner, j1))(t)
		if got1.State != jobQueued || got1.Interrupts != 1 || got1.Reason != "resume" {
			t.Fatalf("expected silent drain job re-queued once, got %+v", got1)
		}
		if rAfter := f.loadMyRunner(); rAfter.Finishing != nil {
			t.Fatalf("expected finishing cleared after timeout, got %+v", rAfter.Finishing)
		}

		// B picks up j1 (attempt 2), then disappears after self-drain -> second interruption moves j1 to waiting.
		pB := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 2)
		if len(pB.Jobs) != 1 || pB.Jobs[0].ID != j1 || pB.Jobs[0].Attempt != 2 {
			t.Fatalf("expected B to pick up j1 attempt 2, got %+v", pB.Jobs)
		}
		f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j1, Attempt: 2}}, 1)
		// C replaces B; C's poll past 15m expires B inside active pollStepWith too.
		f.pollVer("inst-C", "2.4.2", ptr(false), nil, 2)
		f.now = f.now.Add(16 * time.Minute)
		pC := f.pollVer("inst-C", "2.4.2", ptr(false), nil, 2)
		if len(pC.Jobs) != 0 {
			t.Fatalf("second interruption must not hand out j1 again: %+v", pC.Jobs)
		}
		if got2 := must(e.Job(ctx, e.owner, j1))(t); got2.State != jobWaiting {
			t.Fatalf("expected waiting after second interruption, got %+v", got2)
		}
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-B", Finishing: ptr(true), Free: 0})), "replaced")
	})
}

package service

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/live"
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

func seedGitForDrainTest(e *env, idSuffix string) {
	e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at) VALUES (?, ?, 'token', 1, 'org', 's', 1, 1)`, "ga-"+idSuffix, e.ws.ID)
	e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES (?, ?, ?, 1, 'org/repo', 'main', 1, 1)`, "gr-"+idSuffix, e.ws.ID, "ga-"+idSuffix)
	e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled_at, created_at) VALUES (?, ?, ?, 1, 1)`, "pr-"+idSuffix, e.p.ID, "gr-"+idSuffix)
}

func TestRunnerFinishingServerEndHoldsCopyAndNextJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("HoldBox", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, Enabled: true,
		}))(t)
		bot2 := e.runnerAgent(e.owner, "Bot Two")
		must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, Enabled: true,
		}))(t)
		seedGitForDrainTest(e, "hold")

		// Case 1: StopJob + RetryJob while A finishes j1.
		is1 := e.issue("Stop while draining", IssueInput{AssigneeID: &f.bot.UserID})
		j1 := f.jobID(is1.ID)
		pA := f.pollVer("inst-A", "2.4.0", ptr(false), nil, 4)
		if len(pA.Jobs) != 1 || pA.Jobs[0].ID != j1 {
			t.Fatalf("expected j1 handed to A, got %+v", pA.Jobs)
		}
		f.pollVer("inst-A", "2.4.0", ptr(false), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 3)
		e.sql(`UPDATE agent_jobs SET branch = 'kura/b1' WHERE id = ?`, j1)
		// B replaces A so A moves into drain_instance.
		f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)

		must(e.StopJob(ctx, e.owner, j1))(t)
		j1Retry := must(e.RetryJob(ctx, e.owner, j1))(t).ID
		nowMs := f.now.UnixMilli()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, created_at, updated_at)
			VALUES ('wt-stop-disc', ?, ?, 'kura/b1', 1, 'discard', 'queued', '', ?, ?),
			       ('wt-stop-push', ?, ?, 'kura/b1', 1, 'push', 'queued', '', ?, ?)`,
			f.runner.ID, is1.Key, nowMs, nowMs,
			f.runner.ID, is1.Key, nowMs, nowMs)
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at)
			VALUES ('gt-stop', ?, 'gr-hold', ?, ?, ?, 1, 'follow', 'kura/b1', 'main', 'abc', 'def', 'behind', 'Bot', 'b@example.com', 'queued', '', ?, ?, ?)`,
			f.runner.ID, e.p.ID, is1.ID, f.bot.UserID, nowMs, nowMs, nowMs)

		// B polls before A: must get neither j1Retry nor any worktree/git action for is1.
		pB1 := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)
		if len(pB1.Jobs) != 0 || len(pB1.WorktreeActions) != 0 || len(pB1.GitActions) != 0 {
			t.Fatalf("B took copy while A still held stopped j1: jobs=%+v wt=%+v git=%+v", pB1.Jobs, pB1.WorktreeActions, pB1.GitActions)
		}

		// A polls with j1 still running: gets stop reason "stopped", B still blocked.
		pAStop := f.pollVer("inst-A", "2.4.0", ptr(true), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 0)
		if len(pAStop.Stop) != 1 || pAStop.Stop[0].Job != j1 || pAStop.Stop[0].Reason != jobStopped {
			t.Fatalf("expected stop order 'stopped' for A, got %+v", pAStop.Stop)
		}
		pB2 := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)
		if len(pB2.Jobs) != 0 || len(pB2.WorktreeActions) != 0 || len(pB2.GitActions) != 0 {
			t.Fatalf("B took copy before A dropped j1: jobs=%+v wt=%+v git=%+v", pB2.Jobs, pB2.WorktreeActions, pB2.GitActions)
		}

		// A polls without j1: A exits drain cleanly, and B immediately gets j1Retry and all 3 actions.
		pADone := f.pollVer("inst-A", "2.4.0", ptr(true), nil, 0)
		if !pADone.Finishing || len(pADone.Stop) != 0 {
			t.Fatalf("expected clean exit for A, got %+v", pADone)
		}
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Finishing: ptr(true), Free: 0})), "replaced")
		pBAfter := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)
		if len(pBAfter.Jobs) != 1 || pBAfter.Jobs[0].ID != j1Retry {
			t.Fatalf("expected j1Retry handed to B after A dropped j1, got %+v", pBAfter.Jobs)
		}
		if len(pBAfter.WorktreeActions) != 2 || len(pBAfter.GitActions) != 1 {
			t.Fatalf("expected 2 worktree actions and 1 git action after A dropped j1, got wt=%+v git=%+v", pBAfter.WorktreeActions, pBAfter.GitActions)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j1Retry, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// Case 2: Reassign while B finishes j2 and C replaces B.
		is2 := e.issue("Reassign while draining", IssueInput{AssigneeID: &f.bot.UserID})
		j2 := f.jobID(is2.ID)
		pBStart := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)
		if len(pBStart.Jobs) != 1 || pBStart.Jobs[0].ID != j2 {
			t.Fatalf("expected j2 handed to B, got %+v", pBStart.Jobs)
		}
		f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 3)
		e.sql(`UPDATE agent_jobs SET branch = 'kura/b2' WHERE id = ?`, j2)
		f.pollVer("inst-C", "2.4.2", ptr(false), nil, 4)

		member := e.join("Mia Member", "member")
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{AssigneeID: &member.UserID}))(t)
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{AssigneeID: &bot2.UserID}))(t)
		j2New := f.jobID(is2.ID)
		if j2New == j2 {
			t.Fatal("expected a new queued job for bot2 after reassignment")
		}
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, created_at, updated_at)
			VALUES ('wt-re', ?, ?, 'kura/b2', 1, 'discard', 'queued', '', ?, ?)`, f.runner.ID, is2.Key, nowMs, nowMs)
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at)
			VALUES ('gt-re', ?, 'gr-hold', ?, ?, ?, 2, 'follow', 'kura/b2', 'main', 'abc', 'def', 'behind', 'Bot', 'b@example.com', 'queued', '', ?, ?, ?)`,
			f.runner.ID, e.p.ID, is2.ID, bot2.UserID, nowMs, nowMs, nowMs)

		pC1 := f.pollVer("inst-C", "2.4.2", ptr(false), nil, 4)
		if len(pC1.Jobs) != 0 || len(pC1.WorktreeActions) != 0 || len(pC1.GitActions) != 0 {
			t.Fatalf("C took reassigned issue copy while B held j2: jobs=%+v wt=%+v git=%+v", pC1.Jobs, pC1.WorktreeActions, pC1.GitActions)
		}
		pBCancel := f.pollVer("inst-B", "2.4.1", ptr(true), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 0)
		if len(pBCancel.Stop) != 1 || pBCancel.Stop[0].Job != j2 || pBCancel.Stop[0].Reason != jobCanceled {
			t.Fatalf("expected stop reason 'canceled' for B, got %+v", pBCancel.Stop)
		}
		f.pollVer("inst-B", "2.4.1", ptr(true), nil, 0)
		pCAfter := f.pollVer("inst-C", "2.4.2", ptr(false), nil, 4)
		if len(pCAfter.Jobs) != 1 || pCAfter.Jobs[0].ID != j2New || len(pCAfter.WorktreeActions) != 1 || len(pCAfter.GitActions) != 1 {
			t.Fatalf("expected j2New and actions delivered to C after B dropped j2, got jobs=%+v wt=%+v git=%+v", pCAfter.Jobs, pCAfter.WorktreeActions, pCAfter.GitActions)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j2New, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// Case 3: Active instance_can_finish runner stopped then replaced before polling moves to drain.
		is3 := e.issue("Stop active then replace", IssueInput{AssigneeID: &f.bot.UserID})
		j3 := f.jobID(is3.ID)
		f.pollVer("inst-C", "2.4.2", ptr(false), nil, 4)
		f.pollVer("inst-C", "2.4.2", ptr(false), []RunnerRunningRef{{Job: j3, Attempt: 1}}, 3)
		must(e.StopJob(ctx, e.owner, j3))(t)
		j3Retry := must(e.RetryJob(ctx, e.owner, j3))(t).ID
		pD1 := f.pollVer("inst-D", "2.4.3", ptr(false), nil, 4)
		if len(pD1.Jobs) != 0 {
			t.Fatalf("D got j3Retry before replaced C released j3: %+v", pD1.Jobs)
		}
		pCStop := f.pollVer("inst-C", "2.4.2", ptr(false), []RunnerRunningRef{{Job: j3, Attempt: 1}}, 0)
		if !pCStop.Finishing || len(pCStop.Stop) != 1 || pCStop.Stop[0].Job != j3 || pCStop.Stop[0].Reason != jobStopped {
			t.Fatalf("expected C moved to finishing with stopped order for j3, got %+v", pCStop)
		}
		f.pollVer("inst-C", "2.4.2", ptr(true), nil, 0)
		if pDAfter := f.pollVer("inst-D", "2.4.3", ptr(false), nil, 4); len(pDAfter.Jobs) != 1 || pDAfter.Jobs[0].ID != j3Retry {
			t.Fatalf("expected j3Retry delivered to D after C dropped j3, got %+v", pDAfter.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j3Retry, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// Case 4: Silent finishing process expires while holding a server-stopped job.
		is4 := e.issue("Expire held stopped job", IssueInput{AssigneeID: &f.bot.UserID})
		j4 := f.jobID(is4.ID)
		f.pollVer("inst-D", "2.4.3", ptr(false), nil, 4)
		f.pollVer("inst-D", "2.4.3", ptr(false), []RunnerRunningRef{{Job: j4, Attempt: 1}}, 3)
		f.pollVer("inst-E", "2.4.4", ptr(false), nil, 4)
		must(e.StopJob(ctx, e.owner, j4))(t)
		j4Retry := must(e.RetryJob(ctx, e.owner, j4))(t).ID
		if pEBlocked := f.pollVer("inst-E", "2.4.4", ptr(false), nil, 4); len(pEBlocked.Jobs) != 0 {
			t.Fatalf("expected j4Retry held while D still alive, got %+v", pEBlocked.Jobs)
		}
		f.now = f.now.Add(16 * time.Minute)
		e.ok(e.CheckMissingRunners(ctx, f.now))
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-D", Finishing: ptr(true), Free: 0})), "replaced")
		if pEAfter := f.pollVer("inst-E", "2.4.4", ptr(false), nil, 4); len(pEAfter.Jobs) != 1 || pEAfter.Jobs[0].ID != j4Retry {
			t.Fatalf("expected j4Retry handed to E after D expired, got %+v", pEAfter.Jobs)
		}
	})
}

func TestRunnerFinishingStopsMovesAndReasons(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f1 := e.runnerSetup("SrcBox", worksForOwner)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsAtOnce: ptr(int64(10))}))(t)
		must(e.UpdateRunner(ctx, e.owner, f1.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f1.bot.UserID, AgentSetupInput{
			RunnerID: &f1.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, Enabled: true,
		}))(t)
		// Second agent stays on f1 so B always has an active job untouched by bot1 moves/stops.
		botB := e.runnerAgent(e.owner, "Active Bot")
		must(e.SetAgentSetup(ctx, e.owner, botB.UserID, AgentSetupInput{
			RunnerID: &f1.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, Enabled: true,
		}))(t)
		// Third agent for testing waiting (setup disabled) without disturbing bot1.
		botWait := e.runnerAgent(e.owner, "Wait Bot")
		must(e.SetAgentSetup(ctx, e.owner, botWait.UserID, AgentSetupInput{
			RunnerID: &f1.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)
		// Fourth agent for testing ended (daily token limit hit via RunnerSteps).
		botLim := e.runnerAgent(e.owner, "Limit Bot")
		must(e.SetAgentSetup(ctx, e.owner, botLim.UserID, AgentSetupInput{
			RunnerID: &f1.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxDayTokens: ptr(int64(100)), MaxMinutes: 60, Enabled: true,
		}))(t)
		// Target runner for move test.
		code := must(e.CreateRunnerCode(ctx, e.owner))(t)
		paired2 := must(e.PairRunner(ctx, PairRunnerInput{Code: code.Code, Name: "DstBox", Platform: "linux/arm64", Version: "2.4.0"}, "192.0.2.2"))(t)
		ra2 := must(e.RunnerActor(ctx, paired2.Token, "192.0.2.2"))(t)
		f2 := &runnerFixture{env: e, now: f1.now, runner: paired2.Runner, token: paired2.Token, ra: ra2, bot: f1.bot}

		// Start jStop, jMove, jCancel, jWait, jEnd on A.
		isStop := e.issue("Stop A job", IssueInput{AssigneeID: &f1.bot.UserID})
		isMove := e.issue("Move A job", IssueInput{AssigneeID: &f1.bot.UserID})
		isCancel := e.issue("Cancel A job", IssueInput{AssigneeID: &f1.bot.UserID})
		isWait := e.issue("Wait A job", IssueInput{AssigneeID: &botWait.UserID})
		isEnd := e.issue("End A job", IssueInput{AssigneeID: &botLim.UserID})
		jStop, jMove, jCancel, jWait, jEnd := f1.jobID(isStop.ID), f1.jobID(isMove.ID), f1.jobID(isCancel.ID), f1.jobID(isWait.ID), f1.jobID(isEnd.ID)
		must(e.UpdateRunner(ctx, e.owner, f1.runner.ID, RunnerInput{MaxJobs: ptr(int64(8))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f1.bot.UserID, AgentSetupInput{
			RunnerID: &f1.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 8, MaxMinutes: 60, Enabled: true,
		}))(t)

		pA := f1.pollVer("inst-A", "2.4.0", ptr(false), nil, 8)
		if len(pA.Jobs) != 5 {
			t.Fatalf("expected 5 jobs handed to A, got %d", len(pA.Jobs))
		}
		runningA := []RunnerRunningRef{
			{Job: jStop, Attempt: 1},
			{Job: jMove, Attempt: 1},
			{Job: jCancel, Attempt: 1},
			{Job: jWait, Attempt: 1},
			{Job: jEnd, Attempt: 1},
		}
		f1.pollVer("inst-A", "2.4.0", ptr(false), runningA, 3)

		// B replaces A and picks up jB.
		isB := e.issue("Active B job", IssueInput{AssigneeID: &botB.UserID})
		jB := f1.jobID(isB.ID)
		pB := f1.pollVer("inst-B", "2.4.1", ptr(false), nil, 8)
		if len(pB.Jobs) != 1 || pB.Jobs[0].ID != jB {
			t.Fatalf("expected only jB on B, got %+v", pB.Jobs)
		}
		f1.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: jB, Attempt: 1}}, 7)

		// Trigger stop, cancel (reassign to person), waiting (disable setup), ended (day token limit), and move to f2.
		member := e.join("Mia Cancel", "member")
		must(e.StopJob(ctx, e.owner, jStop))(t)
		must(e.UpdateIssue(ctx, e.owner, isCancel.ID, IssueInput{AssigneeID: &member.UserID}))(t)
		must(e.SetAgentSetup(ctx, e.owner, botWait.UserID, AgentSetupInput{
			RunnerID: &f1.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: false,
		}))(t)
		e.refused(e.RunnerSteps(ctx, f1.ra, jEnd, RunnerStepsInput{
			Attempt: 1,
			Usage:   []UsageLine{{Model: "m1", Tokens: Tokens{Input: 200, Output: 50}}},
		}), codeStopped)
		must(e.SetAgentSetup(ctx, e.owner, f1.bot.UserID, AgentSetupInput{
			RunnerID: &f2.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 8, MaxMinutes: 60, Enabled: true, StopRunning: ptr(true),
		}))(t)

		// Active B on f1 sees NO stop orders (jB keeps running), and f2 does NOT receive jMove yet.
		pBCheck := f1.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: jB, Attempt: 1}}, 7)
		if len(pBCheck.Stop) != 0 {
			t.Fatalf("active B got stop orders meant for A: %+v", pBCheck.Stop)
		}
		if pR2Early := f2.pollVer("inst-R2", "2.4.0", ptr(false), nil, 2); len(pR2Early.Jobs) != 0 {
			t.Fatalf("target runner received jMove before A stopped reporting it: %+v", pR2Early.Jobs)
		}

		// Finishing A gets every real reason: stopped, move, canceled, waiting, ended.
		pAOrders := f1.pollVer("inst-A", "2.4.0", ptr(true), runningA, 0)
		reasons := map[string]string{}
		for _, so := range pAOrders.Stop {
			reasons[so.Job] = so.Reason
		}
		want := map[string]string{
			jStop:   jobStopped,
			jMove:   "move",
			jCancel: jobCanceled,
			jWait:   jobWaiting,
			jEnd:    "ended",
		}
		for jobID, wantReason := range want {
			if reasons[jobID] != wantReason {
				t.Errorf("job %s: got stop reason %q, want %q (all=%+v)", jobID, reasons[jobID], wantReason, reasons)
			}
		}

		// Once A polls without those jobs, jMove moves to f2 exactly once and jB stays running on B.
		f1.pollVer("inst-A", "2.4.0", ptr(true), nil, 0)
		pR2 := f2.pollVer("inst-R2", "2.4.0", ptr(false), nil, 2)
		if len(pR2.Jobs) != 1 || pR2.Jobs[0].ID != jMove {
			t.Fatalf("expected jMove handed to target runner once, got %+v", pR2.Jobs)
		}
		if pBStill := f1.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: jB, Attempt: 1}}, 7); len(pBStill.Jobs) != 0 || len(pBStill.Stop) != 0 {
			t.Fatalf("expected B undisturbed with jB running, got jobs=%+v stop=%+v", pBStill.Jobs, pBStill.Stop)
		}
		if gotB := must(e.Job(ctx, e.owner, jB))(t); gotB.State != jobRunning {
			t.Fatalf("expected jB still running on B, got %+v", gotB)
		}
	})
}

func TestRunnerActionExpiryWithoutFinishingProcess(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("ExpBox", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(2))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)
		seedGitForDrainTest(e, "exp")

		// Part 1: Legacy 2.3.0 runner (finishing == nil) — normal job ending in between must NOT extend expiry.
		is1 := e.issue("Legacy expiry", IssueInput{AssigneeID: &f.bot.UserID})
		j1 := f.jobID(is1.ID)
		f.pollVer("inst-230", "2.3.0", nil, nil, 2)
		f.pollVer("inst-230", "2.3.0", nil, []RunnerRunningRef{{Job: j1, Attempt: 1}}, 1)
		t0 := f.now.UnixMilli()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, created_at, updated_at)
			VALUES ('wt-leg', ?, ?, 'kura/l1', 1, 'push', 'queued', '', ?, ?)`, f.runner.ID, is1.Key, t0, t0)
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at)
			VALUES ('gt-leg', ?, 'gr-exp', ?, ?, ?, 1, 'follow', 'kura/l1', 'main', 'abc', 'def', 'behind', 'Bot', 'b@example.com', 'queued', '', ?, ?, ?)`,
			f.runner.ID, e.p.ID, is1.ID, f.bot.UserID, t0, t0, t0)
		// Action handed at t=0, normal job ends at t=30m, unanswered past 1h -> must fail at t=61m.
		f.now = f.now.Add(30 * time.Minute)
		e.ok(e.RunnerEnd(ctx, f.ra, j1, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		f.now = f.now.Add(31 * time.Minute)
		f.pollVer("inst-230", "2.3.0", nil, nil, 2)
		if n := e.count(`SELECT COUNT(*) FROM runner_worktree_actions WHERE id = 'wt-leg' AND state = 'failed'`); n != 1 {
			t.Fatal("legacy worktree action did not fail after 1h despite no finishing process")
		}
		if n := e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE id = 'gt-leg' AND state = 'failed'`); n != 1 {
			t.Fatal("legacy git action did not fail after 1h despite no finishing process")
		}

		// Part 2: 2.4+ runner with no finishing process — normal job ending in between must NOT extend expiry.
		is2 := e.issue("Active-only expiry", IssueInput{AssigneeID: &f.bot.UserID})
		j2 := f.jobID(is2.ID)
		f.pollVer("inst-240", "2.4.0", ptr(false), nil, 2)
		f.pollVer("inst-240", "2.4.0", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 1)
		t2 := f.now.UnixMilli()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, created_at, updated_at)
			VALUES ('wt-24', ?, ?, 'kura/l2', 1, 'push', 'queued', '', ?, ?)`, f.runner.ID, is2.Key, t2, t2)
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at)
			VALUES ('gt-24', ?, 'gr-exp', ?, ?, ?, 2, 'follow', 'kura/l2', 'main', 'abc', 'def', 'behind', 'Bot', 'b@example.com', 'queued', '', ?, ?, ?)`,
			f.runner.ID, e.p.ID, is2.ID, f.bot.UserID, t2, t2, t2)
		f.now = f.now.Add(30 * time.Minute)
		e.ok(e.RunnerEnd(ctx, f.ra, j2, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		f.now = f.now.Add(31 * time.Minute)
		f.pollVer("inst-240", "2.4.0", ptr(false), nil, 2)
		if n := e.count(`SELECT COUNT(*) FROM runner_worktree_actions WHERE id = 'wt-24' AND state = 'failed'`); n != 1 {
			t.Fatal("2.4+ worktree action did not fail after 1h despite no finishing process")
		}
		if n := e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE id = 'gt-24' AND state = 'failed'`); n != 1 {
			t.Fatal("2.4+ git action did not fail after 1h despite no finishing process")
		}

		// Part 3: Finishing process holds action past 1h (with NO active poll in between);
		// fresh hour runs from finishing job end, and a later normal job does NOT prolong it.
		is3 := e.issue("Held then fresh hour", IssueInput{AssigneeID: &f.bot.UserID})
		j3 := f.jobID(is3.ID)
		f.pollVer("inst-240", "2.4.0", ptr(false), nil, 2)
		f.pollVer("inst-240", "2.4.0", ptr(false), []RunnerRunningRef{{Job: j3, Attempt: 1}}, 1)
		f.pollVer("inst-241", "2.4.1", ptr(false), nil, 2)
		t3 := f.now.UnixMilli()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, created_at, updated_at)
			VALUES ('wt-h', ?, ?, 'kura/l3', 1, 'push', 'queued', '', ?, ?)`, f.runner.ID, is3.Key, t3, t3)
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at)
			VALUES ('gt-h', ?, 'gr-exp', ?, ?, ?, 3, 'follow', 'kura/l3', 'main', 'abc', 'def', 'behind', 'Bot', 'b@example.com', 'queued', '', ?, ?, ?)`,
			f.runner.ID, e.p.ID, is3.ID, f.bot.UserID, t3, t3, t3)
		// Advance 2h with zero B polls in between, then end j3 via RunnerEnd.
		f.now = f.now.Add(2 * time.Hour)
		e.ok(e.RunnerEnd(ctx, f.ra, j3, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		f.now = f.now.Add(time.Minute)
		pFresh := f.pollVer("inst-241", "2.4.1", ptr(false), nil, 2)
		if len(pFresh.WorktreeActions) != 1 || pFresh.WorktreeActions[0].ID != "wt-h" {
			t.Fatalf("expected wt-h preserved with fresh hour after finishing job ended, got %+v", pFresh.WorktreeActions)
		}
		if len(pFresh.GitActions) != 1 || pFresh.GitActions[0].ID != "gt-h" {
			t.Fatalf("expected gt-h preserved with fresh hour after finishing job ended, got %+v", pFresh.GitActions)
		}
		// Run and end a normal active job on is3 30m later; it must NOT extend the fresh hour.
		j3Norm := must(e.MessageJob(ctx, e.owner, j3, "follow-up"))(t).ID
		f.now = f.now.Add(29 * time.Minute)
		pNorm := f.pollVer("inst-241", "2.4.1", ptr(false), nil, 2)
		if len(pNorm.Jobs) != 1 || pNorm.Jobs[0].ID != j3Norm {
			t.Fatalf("expected j3Norm handed to active runner, got %+v", pNorm.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, j3Norm, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		// At t3 + 3h01m (1h01m after j3 ended, only 31m after j3Norm ended), both actions must expire.
		f.now = f.now.Add(31 * time.Minute)
		f.pollVer("inst-241", "2.4.1", ptr(false), nil, 2)
		if n := e.count(`SELECT COUNT(*) FROM runner_worktree_actions WHERE id = 'wt-h' AND state = 'failed'`); n != 1 {
			t.Fatal("held worktree action was prolonged past its fresh hour by a normal job")
		}
		if n := e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE id = 'gt-h' AND state = 'failed'`); n != 1 {
			t.Fatal("held git action was prolonged past its fresh hour by a normal job")
		}
	})
}

func drainLiveJobChanged(sub *live.Subscriber, jobID string) bool {
	saw := false
	for {
		select {
		case m := <-sub.C:
			if m.Kind == "job.changed" && m.ID == jobID {
				saw = true
			}
		default:
			return saw
		}
	}
}

func TestRunnerFinishingLiveUpdates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LiveBox", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(2))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 2, MaxMinutes: 60, Enabled: true,
		}))(t)
		ownerSub := e.Live.Subscribe(e.owner.UserID, 0)
		defer e.Live.Unsubscribe(ownerSub)

		// Part 1: replacement enters finishing slot (publishes job.changed); StopJob keeps finishing=1
		// until A polls without the job, at which point finishing is omitted and job.changed is published.
		is1 := e.issue("Live stop poll", IssueInput{AssigneeID: &f.bot.UserID})
		j1 := f.jobID(is1.ID)
		pA := f.pollVer("inst-A", "2.4.0", ptr(false), nil, 2)
		if len(pA.Jobs) != 1 || pA.Jobs[0].ID != j1 {
			t.Fatalf("expected j1 handed to A, got %+v", pA.Jobs)
		}
		f.pollVer("inst-A", "2.4.0", ptr(false), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 1)
		drainLiveJobChanged(ownerSub, j1)

		f.pollVer("inst-B", "2.4.1", ptr(false), nil, 2)
		if !drainLiveJobChanged(ownerSub, j1) {
			t.Fatal("expected job.changed when A entered finishing slot via replacement")
		}
		if r := f.loadMyRunner(); r.Finishing == nil || r.Finishing.RunningJobs != 1 {
			t.Fatalf("expected finishing=1 after replacement, got %+v", r.Finishing)
		}

		must(e.StopJob(ctx, e.owner, j1))(t)
		drainLiveJobChanged(ownerSub, j1)
		if r := f.loadMyRunner(); r.Finishing == nil || r.Finishing.RunningJobs != 1 {
			t.Fatalf("expected finishing=1 still shown after StopJob before A drops it, got %+v", r.Finishing)
		}
		pAStop := f.pollVer("inst-A", "2.4.0", ptr(true), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 0)
		if len(pAStop.Stop) != 1 || pAStop.Stop[0].Job != j1 || pAStop.Stop[0].Reason != jobStopped {
			t.Fatalf("expected stopped order for A, got %+v", pAStop.Stop)
		}
		drainLiveJobChanged(ownerSub, j1)
		if r := f.loadMyRunner(); r.Finishing == nil || r.Finishing.RunningJobs != 1 {
			t.Fatalf("expected finishing=1 still shown while A reports stopped j1, got %+v", r.Finishing)
		}

		f.pollVer("inst-A", "2.4.0", ptr(true), nil, 0)
		if !drainLiveJobChanged(ownerSub, j1) {
			t.Fatal("expected job.changed when A released stopped j1 via poll without it")
		}
		if r := f.loadMyRunner(); r.Finishing != nil {
			t.Fatalf("expected finishing omitted after A dropped j1, got %+v", r.Finishing)
		}

		// Part 2: self-initiated finishing enters finishing slot (publishes job.changed); StopJob keeps
		// finishing=1 until RunnerEnd on the stopped job clears instance and publishes job.changed.
		is2 := e.issue("Live stop RunnerEnd", IssueInput{AssigneeID: &f.bot.UserID})
		j2 := f.jobID(is2.ID)
		pB := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 2)
		if len(pB.Jobs) != 1 || pB.Jobs[0].ID != j2 {
			t.Fatalf("expected j2 handed to B, got %+v", pB.Jobs)
		}
		f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 1)
		drainLiveJobChanged(ownerSub, j2)

		pBDrain := f.pollVer("inst-B", "2.4.1", ptr(true), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 0)
		if !pBDrain.Finishing {
			t.Fatal("expected B in finishing mode")
		}
		if !drainLiveJobChanged(ownerSub, j2) {
			t.Fatal("expected job.changed when B entered finishing slot via self-drain")
		}
		if r := f.loadMyRunner(); r.Finishing == nil || r.Finishing.RunningJobs != 1 {
			t.Fatalf("expected finishing=1 during self-drain, got %+v", r.Finishing)
		}

		must(e.StopJob(ctx, e.owner, j2))(t)
		drainLiveJobChanged(ownerSub, j2)
		if r := f.loadMyRunner(); r.Finishing == nil || r.Finishing.RunningJobs != 1 {
			t.Fatalf("expected finishing=1 still shown after StopJob before RunnerEnd, got %+v", r.Finishing)
		}

		e.refused(e.RunnerEnd(ctx, f.ra, j2, RunnerEndInput{Attempt: 1, Outcome: "stopped"}), codeStopped)
		if !drainLiveJobChanged(ownerSub, j2) {
			t.Fatal("expected job.changed when RunnerEnd released stopped j2")
		}
		if r := f.loadMyRunner(); r.Finishing != nil {
			t.Fatalf("expected finishing omitted after RunnerEnd on stopped j2, got %+v", r.Finishing)
		}
	})
}

func TestRunnerFinishingBlockedDayLimitAndPermissions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("KeepInstBox", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, MaxDayTokens: ptr(int64(100)), Enabled: true,
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		accountID, repoID, _ := e.connected(app, instID, repo)
		e.sql(`UPDATE git_accounts SET external_id = ? WHERE id = ?`, ownerIDs(e, accountID)[0], accountID)

		// Case 1: day limit hit in RunnerSteps on a finishing job whose issue has an open blocker.
		// refreshJobWait changes detail to waitBlocker and must keep agent_jobs.instance.
		is1 := e.issue("Day limit blocked", IssueInput{AssigneeID: &f.bot.UserID})
		j1 := f.jobID(is1.ID)
		pA := f.pollVer("inst-A", "2.4.0", ptr(false), nil, 4)
		if len(pA.Jobs) != 1 || pA.Jobs[0].ID != j1 {
			t.Fatalf("expected j1 handed to A, got %+v", pA.Jobs)
		}
		f.pollVer("inst-A", "2.4.0", ptr(false), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 3)
		e.sql(`UPDATE agent_jobs SET branch = 'kura/dlim' WHERE id = ?`, j1)
		f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)

		blocker := e.issue("Open blocker", IssueInput{})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES ('lnk-dlim', 'blocks', ?, ?, ?)`, blocker.ID, is1.ID, fake.Now().UnixMilli())

		e.refused(e.RunnerSteps(ctx, f.ra, j1, RunnerStepsInput{
			Attempt: 1,
			Usage:   []UsageLine{{Model: "m1", Tokens: Tokens{Input: 200, Output: 50}}},
		}), codeStopped)
		got1 := must(e.Job(ctx, e.owner, j1))(t)
		if got1.State != jobQueued || got1.Detail != waitBlocker {
			t.Fatalf("expected queued with blocker detail after day limit + refreshJobWait, got %+v", got1)
		}
		nowMs := fake.Now().UnixMilli()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, created_at, updated_at)
			VALUES ('wt-dlim', ?, ?, 'kura/dlim', 1, 'discard', 'queued', '', ?, ?)`, f.runner.ID, is1.Key, nowMs, nowMs)
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at)
			VALUES ('gt-dlim', ?, ?, ?, ?, ?, 1, 'follow', 'kura/dlim', 'main', 'abc', 'def', 'behind', 'Bot', 'b@example.com', 'queued', '', ?, ?, ?)`,
			f.runner.ID, repoID, e.p.ID, is1.ID, f.bot.UserID, nowMs, nowMs, nowMs)

		pB1 := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)
		if len(pB1.Jobs) != 0 || len(pB1.WorktreeActions) != 0 || len(pB1.GitActions) != 0 {
			t.Fatalf("B received job or actions while A still held day-limited blocked j1: jobs=%+v wt=%+v git=%+v", pB1.Jobs, pB1.WorktreeActions, pB1.GitActions)
		}
		pA1 := f.pollVer("inst-A", "2.4.0", ptr(true), []RunnerRunningRef{{Job: j1, Attempt: 1}}, 0)
		if len(pA1.Stop) != 1 || pA1.Stop[0].Job != j1 || pA1.Stop[0].Reason != "ended" {
			t.Fatalf("expected ended stop order for A, got %+v", pA1.Stop)
		}
		f.pollVer("inst-A", "2.4.0", ptr(true), nil, 0)
		pBAfter1 := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)
		if len(pBAfter1.WorktreeActions) != 1 || pBAfter1.WorktreeActions[0].ID != "wt-dlim" || len(pBAfter1.GitActions) != 1 || pBAfter1.GitActions[0].ID != "gt-dlim" {
			t.Fatalf("expected held actions delivered to B after A dropped j1, got wt=%+v git=%+v", pBAfter1.WorktreeActions, pBAfter1.GitActions)
		}

		// Raise day limit so Case 2 runs cleanly on a fresh agent on the same runner.
		botPerm := e.runnerAgent(e.owner, "Perm Bot")
		must(e.SetAgentSetup(ctx, e.owner, botPerm.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 4, MaxMinutes: 60, Enabled: true,
		}))(t)

		// Case 2: permission wait on a finishing job requeued via checkGitAccount must keep instance.
		is2 := e.issue("Perm wait draining", IssueInput{AssigneeID: &botPerm.UserID})
		j2 := f.jobID(is2.ID)
		pBStart := f.pollVer("inst-B", "2.4.1", ptr(false), nil, 4)
		if len(pBStart.Jobs) != 1 || pBStart.Jobs[0].ID != j2 {
			t.Fatalf("expected j2 handed to B, got %+v", pBStart.Jobs)
		}
		branch2 := pBStart.Jobs[0].Repo.Branch
		f.pollVer("inst-B", "2.4.1", ptr(false), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 3)
		f.pollVer("inst-C", "2.4.2", ptr(false), nil, 4)

		app.SetPermissions(github.ReadPermissions)
		e.refused(skip(e.RunnerGitToken(ctx, f.ra, j2, RunnerGitTokenInput{Attempt: 1, For: "push"})), codeGitPermissions)
		if got2 := must(e.Job(ctx, e.owner, j2))(t); got2.State != jobWaiting || got2.WaitCause != waitCausePermissions {
			t.Fatalf("expected j2 waiting on permissions, got %+v", got2)
		}
		app.SetPermissions(github.Permissions)
		if state := must(e.checkGitAccount(ctx, accountID, false))(t); state != "ok" {
			t.Fatalf("expected checkGitAccount ok, got %q", state)
		}
		if got2 := must(e.Job(ctx, e.owner, j2))(t); got2.State != jobQueued || got2.WaitCause != "" {
			t.Fatalf("expected j2 requeued after permissions restored, got %+v", got2)
		}
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, created_at, updated_at)
			VALUES ('wt-perm', ?, ?, ?, 1, 'push', 'queued', '', ?, ?)`, f.runner.ID, is2.Key, branch2, nowMs, nowMs)
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at)
			VALUES ('gt-perm', ?, ?, ?, ?, ?, 2, 'follow', ?, 'main', 'abc', 'def', 'behind', 'Bot', 'b@example.com', 'queued', '', ?, ?, ?)`,
			f.runner.ID, repoID, e.p.ID, is2.ID, botPerm.UserID, branch2, nowMs, nowMs, nowMs)

		pC1 := f.pollVer("inst-C", "2.4.2", ptr(false), nil, 4)
		if len(pC1.Jobs) != 0 || len(pC1.WorktreeActions) != 0 || len(pC1.GitActions) != 0 {
			t.Fatalf("C received job or actions while B still held requeued permission j2: jobs=%+v wt=%+v git=%+v", pC1.Jobs, pC1.WorktreeActions, pC1.GitActions)
		}
		pBWait := f.pollVer("inst-B", "2.4.1", ptr(true), []RunnerRunningRef{{Job: j2, Attempt: 1}}, 0)
		if len(pBWait.Stop) != 1 || pBWait.Stop[0].Job != j2 || pBWait.Stop[0].Reason != "ended" {
			t.Fatalf("expected ended stop order for B, got %+v", pBWait.Stop)
		}
		f.pollVer("inst-B", "2.4.1", ptr(true), nil, 0)
		pCAfter := f.pollVer("inst-C", "2.4.2", ptr(false), nil, 4)
		if len(pCAfter.Jobs) != 1 || pCAfter.Jobs[0].ID != j2 || len(pCAfter.WorktreeActions) != 1 || pCAfter.WorktreeActions[0].ID != "wt-perm" || len(pCAfter.GitActions) != 1 || pCAfter.GitActions[0].ID != "gt-perm" {
			t.Fatalf("expected j2 and held actions delivered to C after B dropped j2, got jobs=%+v wt=%+v git=%+v", pCAfter.Jobs, pCAfter.WorktreeActions, pCAfter.GitActions)
		}
	})
}

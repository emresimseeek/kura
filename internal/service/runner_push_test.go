package service

import (
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

// A runner from before the server passed pushes on gets no job that may push: it would
// do the work and then could not bring it to the repository.
func TestJobThatMayPushWaitsForTheRunnerUpdate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		_, repoID, _ := e.connected(app, app.Install(repo), repo)
		poll := func(version string) RunnerPollOutput {
			t.Helper()
			return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst", Version: version, Platform: "darwin/arm64",
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}, Free: 1,
			}))(t)
		}
		is := e.issue("Add widget", IssueInput{AssigneeID: &f.bot.UserID})
		if p := poll("2.7.0"); len(p.Jobs) != 0 {
			t.Fatalf("a 2.7.0 runner got %+v", p.Jobs)
		}
		jobID := f.jobID(is.ID)
		if j := must(e.Job(ctx, e.owner, jobID))(t); j.State != jobQueued || j.Detail != waitPushRunner {
			t.Fatalf("the job says %q in state %s", j.Detail, j.State)
		}

		// Whether the wait is a standstill that the lead hears of.
		standstill := func() (team, issue bool) {
			t.Helper()
			q, now := e.DB.Q(), e.clock().UnixMilli()
			var p Project
			e.ok(q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, e.p.ID))
			setup := must(loadSetup(ctx, q, f.bot.UserID))(t)
			coming := must(agentHasRunningOrStartableJob(ctx, q, p, setup, f.bot.UserID, now))(t)
			d := must(loadNoNextPageData(ctx, q, []noNextIssueRow{{ID: is.ID, ProjectID: e.p.ID, AssigneeID: &f.bot.UserID}}, now))(t)
			next := d.isJobNextEvent(e.p.ID, p.AgentsAtOnce, d.openJobs[is.ID][0], now, now-noNextEventDelay.Milliseconds())
			return !coming, !next
		}
		if team, issue := standstill(); team || issue {
			t.Fatalf("a fresh wait counts as a standstill: team %v, issue %v", team, issue)
		}
		fake.Pass(pushRunnerPatience + time.Minute)
		poll("2.7.0")
		if team, issue := standstill(); !team || !issue {
			t.Fatalf("a wait of more than a day counts as no standstill: team %v, issue %v", team, issue)
		}

		p := poll("2.7.1")
		if len(p.Jobs) != 1 || p.Jobs[0].ID != jobID {
			t.Fatalf("the updated runner got %+v", p.Jobs)
		}
		if j := must(e.Job(ctx, e.owner, jobID))(t); j.Detail != "" {
			t.Fatalf("the handed job still says %q", j.Detail)
		}

		// An action that brings the branch of a pull request up to date pushes too.
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 7, 'follow', 'kura/nova-1', 'main', 'abc1234', 'def5678', 'queued', ?, ?, ?)`,
			store.NewID(), f.runner.ID, repoID, e.p.ID, is.ID, f.bot.UserID, e.clock().UnixMilli(), e.clock().UnixMilli(), e.clock().UnixMilli())
		if p := poll("2.7.0"); len(p.GitActions) != 0 {
			t.Fatalf("a 2.7.0 runner got %+v", p.GitActions)
		}
		if p := poll("2.7.1"); len(p.GitActions) != 1 {
			t.Fatalf("the updated runner got %+v", p.GitActions)
		}
	})
}

// A job that cannot push goes to a runner of any version.
func TestJobThatOnlyReadsGoesToAnOlderRunner(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		e.connected(app, app.Install(repo), repo)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", Duty: dutyDivides, AgentID: f.bot.UserID}))(t)
		is := e.issue("Divide work", IssueInput{AssigneeID: &f.bot.UserID})

		p := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst", Version: "2.7.0", Platform: "darwin/arm64",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}}, Free: 1,
		}))(t)
		if len(p.Jobs) != 1 || p.Jobs[0].Issue.ID != is.ID || p.Jobs[0].Repo == nil {
			t.Fatalf("expected the job that reads, got %+v", p.Jobs)
		}
	})
}

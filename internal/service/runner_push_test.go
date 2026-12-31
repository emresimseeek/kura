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

// The wait for an update of the runner is counted from its begin, also when the job said
// something else in between, and starts anew with another runner.
func TestWaitForTheRunnerUpdateKeepsItsBegin(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		e.connected(app, app.Install(repo), repo)
		poll := func(version string, signedIn bool) RunnerPollOutput {
			t.Helper()
			return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst", Version: version, Platform: "darwin/arm64",
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: signedIn}}, Free: 1,
			}))(t)
		}
		is := e.issue("Add widget", IssueInput{AssigneeID: &f.bot.UserID})
		poll("2.7.0", true)
		jobID := f.jobID(is.ID)
		waits := func() (since *int64, detail string) {
			t.Helper()
			var j struct {
				Since  *int64 `db:"runner_wait_at"`
				Detail string `db:"detail"`
			}
			e.ok(e.DB.Q().Get(ctx, &j, `SELECT runner_wait_at, detail FROM agent_jobs WHERE id = ?`, jobID))
			return j.Since, j.Detail
		}
		begin, detail := waits()
		if begin == nil || detail != waitPushRunner {
			t.Fatalf("the job says %q since %v", detail, begin)
		}

		fake.Pass(20 * time.Hour)
		poll("2.7.0", false)
		if _, detail := waits(); detail == waitPushRunner {
			t.Fatalf("a signed out program is not named: %q", detail)
		}
		fake.Pass(6 * time.Hour)
		poll("2.7.0", true)
		since, detail := waits()
		if since == nil || *since != *begin || !pushRunnerOverdue(detail, since, e.clock().UnixMilli()) {
			t.Fatalf("after 26 hours the job says %q since %v, begun at %d", detail, since, *begin)
		}

		code := must(e.CreateRunnerCode(ctx, e.owner))(t)
		other := must(e.PairRunner(ctx, PairRunnerInput{Code: code.Code, Name: "Other", Platform: "darwin/arm64", Version: "2.7.1"}, "192.0.2.2"))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &other.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		if since, _ := waits(); since != nil {
			t.Fatalf("another runner inherits a wait since %d", *since)
		}

		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		poll("2.7.0", true)
		if since, _ := waits(); since == nil || *since != e.clock().UnixMilli() {
			t.Fatalf("the wait at this runner begins at %v", since)
		}
		if p := poll("2.7.1", true); len(p.Jobs) != 1 {
			t.Fatalf("the updated runner got %+v", p.Jobs)
		}
		if since, _ := waits(); since != nil {
			t.Fatalf("a handed job still waits since %d", *since)
		}
	})
}

// A worktree stays with its repository, also when the newest job of the issue works in
// another one: its commits go there, and to no repository where the issue never had the
// branch.
func TestWorktreePushGoesToItsRepository(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		app := fake.NewApp("nova-works")
		alpha := fake.NewRepo("nova-works/alpha", true)
		beta, gamma := fake.NewRepo("nova-works/beta", true), fake.NewRepo("nova-works/gamma", true)
		installation := app.Install(alpha, beta, gamma)
		accountID, alphaID, _ := e.connected(app, installation, alpha)
		is := e.issue("Add widget", IssueInput{AssigneeID: &f.bot.UserID})
		if p := f.poll("inst", nil, 1); len(p.Jobs) != 1 {
			t.Fatalf("expected a job, got %+v", p.Jobs)
		}
		jobID, now := f.jobID(is.ID), e.clock().UnixMilli()
		var branch string
		e.ok(e.DB.Q().Get(ctx, &branch, `SELECT branch FROM agent_jobs WHERE id = ?`, jobID))

		connect := func(repo *githubtest.Repo) string {
			t.Helper()
			id := store.NewID()
			e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES (?, ?, ?, ?, ?, 'main', ?, ?)`,
				id, e.ws.ID, accountID, repo.ID(), repo.Name(), now, now)
			e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`, store.NewID(), e.p.ID, id, now, now)
			return id
		}
		betaID := connect(beta)
		connect(gamma)
		// The issue had its branch and a pull request in alpha and then moved to beta.
		e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, created_at) VALUES (?, 3, ?, ?, ?)`, alphaID, is.ID, branch, now)
		e.sql(`UPDATE agent_jobs SET repo_id = ? WHERE id = ?`, betaID, jobID)

		action := store.NewID()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, requested_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, 2, 'push', 'sent', ?, ?, ?)`, action, f.runner.ID, is.Key, branch, e.owner.UserID, now, now)
		ask := func(repo string) (RunnerGitTokenOutput, error) {
			return e.RunnerWorktreeGitToken(ctx, f.ra, action, RunnerWorktreeGitTokenInput{ThroughServer: true, Repo: repo})
		}
		for name, id := range map[string]string{alpha.Name(): alphaID, beta.Name(): betaID} {
			out := must(ask(name))(t)
			if out.Repo != name || out.PushPath != "/worktrees/"+action+"/push/"+id+"/repo.git" {
				t.Fatalf("for %s: %+v", name, out)
			}
		}
		e.refused(skip(ask(gamma.Name())), "repo_mismatch")
		e.refused(skip(ask("nova-works/unknown")), "repo_mismatch")
		e.refused(skip(ask("")), "invalid")
	})
}

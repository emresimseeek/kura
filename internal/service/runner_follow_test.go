package service

import (
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func TestFollowPullNeededAndAlways(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		// New projects default to agents_follow = "needed".
		proj := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if proj.AgentsFollow != followNeeded {
			t.Fatalf("expected new project agents_follow=needed, got %q", proj.AgentsFollow)
		}

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		is := e.issue("Fix clock test", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")

		repo.Branch(rj.Repo.Branch, "main")
		head1 := repo.Commit(rj.Repo.Branch, "bot", "Fix widget")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head1, Title: is.Key + " Fix clock test", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		// Default branch moves forward, PR head1 is green -> "needed" does not follow yet.
		repo.Commit("main", "alice", "Fix clock helper")
		suite1 := repo.AddCheckSuite(head1, "completed", "success")
		repo.AddCheckRun(suite1, "unit", "completed", "success", "https://github.com/check/1")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ?`, pr.Number) != 0 {
			t.Fatal("expected no follow action for behind+green under agents_follow=needed")
		}

		// When PR head1 is red and behind, "needed" queues a debounced follow action and does NOT wake the agent.
		suiteRed := repo.AddCheckSuite(head1, "completed", "failure")
		repo.AddCheckRun(suiteRed, "unit", "completed", "failure", "https://github.com/check/2")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, is.ID) != 0 {
			t.Fatal("expected agent NOT to wake while behind+red follow merge is queued")
		}
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND state = 'queued'`, pr.Number) != 1 {
			t.Fatal("expected 1 queued follow action")
		}

		// A second move of main within the debounce window coalesces into the same queued action.
		main2 := repo.Commit("main", "alice", "Follow-up fix")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND state = 'queued'`, pr.Number) != 1 {
			t.Fatal("expected rapid moves to coalesce into 1 queued follow action")
		}

		// Not handed out before debounce expires; handed out once the controlled clock advances.
		pBefore := f.poll("inst-1", nil, 1)
		if len(pBefore.GitActions) != 0 {
			t.Fatalf("expected debounced action not ready yet, got %+v", pBefore.GitActions)
		}
		fake.Pass(followDebounce + time.Second)
		pAfter := f.poll("inst-1", nil, 1)
		if len(pAfter.GitActions) != 1 || pAfter.GitActions[0].TargetSHA != main2 {
			t.Fatalf("expected 1 follow action targeting %s, got %+v", main2, pAfter.GitActions)
		}
		act := pAfter.GitActions[0]

		// Scoped tokens work while action is active.
		tok := must(e.RunnerGitActionToken(ctx, f.ra, act.ID, RunnerGitActionTokenInput{For: "push"}))(t)
		_, perms, _, ok := fake.TokenInfo(tok.Token)
		if !ok || perms["contents"] != "write" || len(perms) != 1 {
			t.Fatalf("unexpected git action token perms: %v", perms)
		}

		// Reporting merged updates PR head and push origin without waking the agent.
		mergedSHA := repo.Commit(rj.Repo.Branch, "bot", "Merge main")
		e.ok(e.RunnerGitActionResult(ctx, f.ra, act.ID, RunnerGitActionResultInput{
			Status: "merged", HeadOID: mergedSHA, TargetOID: main2,
		}))
		if e.count(`SELECT COUNT(*) FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr.Number, mergedSHA) != 1 {
			t.Fatal("expected merged SHA recorded in agent_job_pushes")
		}
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, is.ID) != 0 {
			t.Fatal("expected no agent job after clean follow merge")
		}

		// Conflict report wakes the agent with merge_default=true.
		main3 := repo.Commit("main", "alice", "Conflicting change")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsFollow: ptr(followAlways)}))(t)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		fake.Pass(followDebounce + time.Second)
		pConf := f.poll("inst-1", nil, 1)
		if len(pConf.GitActions) != 1 {
			t.Fatalf("expected 1 follow action under always, got %+v", pConf.GitActions)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, pConf.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "conflict", HeadOID: mergedSHA, TargetOID: main3, ConflictFiles: []string{"pkg/a.go"},
		}))
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued' AND reason = 'conflict' AND merge_default = TRUE`, is.ID) != 1 {
			t.Fatal("expected conflict wake job with merge_default=true")
		}
	})
}

func TestFollowSkipsDefaultBranchRedAndHumanPush(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		is := e.issue("Add feature", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")

		repo.Branch(rj.Repo.Branch, "main")
		head1 := repo.Commit(rj.Repo.Branch, "bot", "Feature")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head1, Title: is.Key + " Add feature", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		// Same check name failing on default branch head -> do NOT wake agent, show default_red_checks on issue.
		mainRed := repo.Commit("main", "alice", "Broken main")
		ds := repo.AddCheckSuite(mainRed, "completed", "failure")
		repo.AddCheckRun(ds, "unit-tests", "completed", "failure", "https://github.com/check/m1")
		ps := repo.AddCheckSuite(head1, "completed", "failure")
		repo.AddCheckRun(ps, "unit-tests", "completed", "failure", "https://github.com/check/p1")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, is.ID) != 0 {
			t.Fatal("expected agent NOT to wake when check is also red on default branch")
		}
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ?`, pr.Number) != 0 {
			t.Fatal("expected no follow action while default branch is red with the same check")
		}
		det := must(e.Issue(ctx, e.owner, is.ID))(t)
		if !strings.Contains(det.DefaultRedChecks, "unit-tests") {
			t.Fatalf("expected issue.default_red_checks to mention unit-tests, got %q", det.DefaultRedChecks)
		}

		// Once default branch turns green, default_red_checks clears and behind+red PR follows.
		mainGreen := repo.Commit("main", "alice", "Fix main")
		gs := repo.AddCheckSuite(mainGreen, "completed", "success")
		repo.AddCheckRun(gs, "unit-tests", "completed", "success", "https://github.com/check/m2")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		det = must(e.Issue(ctx, e.owner, is.ID))(t)
		if det.DefaultRedChecks != "" {
			t.Fatalf("expected default_red_checks cleared, got %q", det.DefaultRedChecks)
		}
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND state = 'queued'`, pr.Number) != 1 {
			t.Fatal("expected follow action once default branch is green again")
		}

		// A branch whose head was pushed by a person after the agent never gets a follow action.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsFollow: ptr(followAlways)}))(t)
		humanHead := repo.Commit(rj.Repo.Branch, "human", "Manual edit")
		e.sql(`UPDATE git_changes SET head = ? WHERE repo_id = ? AND number = ?`, humanHead, repoID, pr.Number)
		e.sql(`DELETE FROM runner_git_actions`)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ?`, pr.Number) != 0 {
			t.Fatal("expected no follow action after human push to branch")
		}
	})
}

func TestFollowBeforeAutoMergeAndActiveJobInput(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeAuto),
			AgentsFollow: ptr(followNeeded),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		is := e.issue("Green PR behind main", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		repo.Branch(rj.Repo.Branch, "main")
		head1 := repo.Commit(rj.Repo.Branch, "bot", "Change")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head1, Title: is.Key + " Green PR", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		suite := repo.AddCheckSuite(head1, "completed", "success")
		repo.AddCheckRun(suite, "ci", "completed", "success", "https://github.com/check/1")
		repo.Build(head1, "SUCCESS")
		main2 := repo.Commit("main", "alice", "New commit on main")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		if repo.MergedMethod(pr.Number) != "" {
			t.Fatal("expected auto-merge to wait for follow merge when behind main")
		}
		p := f.poll("inst-1", nil, 1)
		if len(p.GitActions) != 1 || p.GitActions[0].TargetSHA != main2 {
			t.Fatalf("expected immediate before_merge follow action for %s, got %+v", main2, p.GitActions)
		}

		// When a job is active on the issue and main moves, send a default_moved input instead of pushing behind its back.
		e.sql(`DELETE FROM runner_git_actions`)
		is2 := e.issue("Active job", IssueInput{AssigneeID: &f.bot.UserID})
		rj2 := f.handoffOne("inst-1")
		repo.Branch(rj2.Repo.Branch, "main")
		head2 := repo.Commit(rj2.Repo.Branch, "bot", "WIP")
		must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: head2, Title: is2.Key + " Active", Body: "WIP",
		}))(t)
		repo.Commit("main", "alice", "Move main during job")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsFollow: ptr(followAlways)}))(t)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'default_moved'`, rj2.ID) != 1 {
			t.Fatal("expected default_moved input delivered to active job")
		}
	})
}

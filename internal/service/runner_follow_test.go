package service

import (
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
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

		// Not handed out before debounce expires.
		pBefore := f.poll("inst-1", nil, 1)
		if len(pBefore.GitActions) != 0 {
			t.Fatalf("expected debounced action not ready yet, got %+v", pBefore.GitActions)
		}
		// A second move of main within the debounce window coalesces into the same queued action.
		main2 := repo.Commit("main", "alice", "Follow-up fix")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND state = 'queued'`, pr.Number) != 1 {
			t.Fatal("expected rapid moves to coalesce into 1 queued follow action")
		}
		fake.Pass(followDebounce + time.Second)
		pAfter := f.poll("inst-1", nil, 1)
		if len(pAfter.GitActions) != 1 || pAfter.GitActions[0].TargetSHA != main2 {
			t.Fatalf("expected 1 follow action targeting %s, got %+v", main2, pAfter.GitActions)
		}
		act := pAfter.GitActions[0]

		// Scoped tokens work while action is active.
		tok := must(e.RunnerGitActionToken(ctx, f.ra, act.ID, RunnerGitActionTokenInput{For: "push", ThroughServer: true}))(t)
		_, perms, _, ok := fake.TokenInfo(tok.Token)
		if !ok || perms["contents"] != "read" || len(perms) != 1 || tok.PushPath != "/git-actions/"+act.ID+"/push/repo.git" {
			t.Fatalf("unexpected git action token perms: %v", perms)
		}

		// Reporting merged updates PR head and push origin without waking the agent.
		mergedSHA := repo.Commit(rj.Repo.Branch, "bot", "Merge main")
		repo.SetPullHead(pr.Number, mergedSHA)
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
		e.sql(`UPDATE projects SET agents_merge_reviewed = FALSE WHERE id = ?`, e.p.ID)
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

func TestFollowRevokedBeforeToken(t *testing.T) {
	cases := []struct {
		name   string
		revoke func(t *testing.T, e *env, f *runnerFixture, secondRunnerID string)
	}{
		{"owner_removed_from_project", nil},
		{"agent_paused", func(t *testing.T, e *env, f *runnerFixture, _ string) {
			must(e.PauseAgent(t.Context(), e.owner, f.bot.UserID))(t)
		}},
		{"agent_on_another_runner", func(t *testing.T, e *env, f *runnerFixture, secondRunnerID string) {
			must(e.SetAgentSetup(t.Context(), e.owner, f.bot.UserID, AgentSetupInput{
				RunnerID: &secondRunnerID, Program: "codex", WorksFor: worksForOwner, Enabled: true,
			}))(t)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				fake := githubtest.New()
				e.HTTP = fake.Client()
				var ownerActor Actor
				if tc.name == "owner_removed_from_project" {
					// Make a non-owner member own the runner/agent so they can be removed from the private project.
					member := e.join("Runner Owner", "member")
					must(e.SetProjectMember(ctx, e.owner, e.p.ID, member.UserID, "member"))(t)
					bot := e.runnerAgent(member, "MemberBot")
					c := must(e.CreateRunnerCode(ctx, member))(t)
					paired := must(e.PairRunner(ctx, PairRunnerInput{Code: c.Code, Name: "MBox", Version: "2.7.1"}, "192.0.2.1"))(t)
					ra := must(e.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
					must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(true), AgentsRights: ptr(rightsPullRequest), AgentsFollow: ptr(followAlways)}))(t)
					must(e.SetAgentSetup(ctx, member, bot.UserID, AgentSetupInput{
						RunnerID: &paired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
					}))(t)
					ownerActor = member
					f := &runnerFixture{env: e, now: fake.Now(), bot: bot, runner: paired.Runner, token: paired.Token, ra: ra}
					f.pollTimeout = time.Millisecond
					e.clock = fake.Now
					repo := fake.NewRepo("nova-works/rocket", true)
					app := fake.NewApp("nova-works")
					instID := app.Install(repo)
					e.connected(app, instID, repo)
					is := e.issue("Follow revoked", IssueInput{AssigneeID: &bot.UserID})
					rj := f.handoffOne("inst-1")
					repo.Branch(rj.Repo.Branch, "main")
					h1 := repo.Commit(rj.Repo.Branch, "bot", "Change")
					pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
						Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: is.Key + " Follow", Body: "Done",
					}))(t)
					e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
					repo.Commit("main", "alice", "Move main")
					e.sql(`UPDATE git_repos SET next_read_at = 0`)
					e.ok(e.ReadGitRepos(ctx))
					fake.Pass(followDebounce + time.Second)
					p1 := f.poll("inst-1", nil, 1)
					if len(p1.GitActions) != 1 {
						t.Fatalf("expected 1 follow action, got %+v", p1.GitActions)
					}
					actID := p1.GitActions[0].ID
					must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("private")}))(t)
					e.ok(e.RemoveProjectMember(ctx, e.owner, e.p.ID, ownerActor.UserID))
					_, err := e.RunnerGitActionToken(ctx, f.ra, actID, RunnerGitActionTokenInput{For: "push"})
					if st, _, _ := StatusOf(err); st != 403 {
						t.Fatalf("expected 403 for token after removal, got status=%d err=%v", st, err)
					}
					e.sql(`DELETE FROM runner_git_actions WHERE pr_number = ?`, pr.Number)
					e.sql(`UPDATE git_repos SET next_read_at = 0`)
					e.ok(e.ReadGitRepos(ctx))
					if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE runner_id = ?`, f.runner.ID) != 0 {
						t.Fatal("expected no follow action queued for old runner after removal")
					}
					return
				}

				f := e.runnerSetup("Box", worksForOwner)
				e.clock = fake.Now
				must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsFollow: ptr(followAlways)}))(t)
				c2 := must(e.CreateRunnerCode(ctx, e.owner))(t)
				r2 := must(e.PairRunner(ctx, PairRunnerInput{Code: c2.Code, Name: "Box2", Version: "2.7.1"}, "192.0.2.2"))(t)
				repo := fake.NewRepo("nova-works/rocket", true)
				app := fake.NewApp("nova-works")
				instID := app.Install(repo)
				e.connected(app, instID, repo)
				is := e.issue("Follow revoked", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				h1 := repo.Commit(rj.Repo.Branch, "bot", "Change")
				pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
					Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: is.Key + " Follow", Body: "Done",
				}))(t)
				e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
				repo.Commit("main", "alice", "Move main")
				e.sql(`UPDATE git_repos SET next_read_at = 0`)
				e.ok(e.ReadGitRepos(ctx))
				fake.Pass(followDebounce + time.Second)
				p1 := f.poll("inst-1", nil, 1)
				if len(p1.GitActions) != 1 {
					t.Fatalf("expected 1 follow action, got %+v", p1.GitActions)
				}
				actID := p1.GitActions[0].ID
				tc.revoke(t, e, f, r2.Runner.ID)
				_, err := e.RunnerGitActionToken(ctx, f.ra, actID, RunnerGitActionTokenInput{For: "push"})
				if st, _, _ := StatusOf(err); st != 403 {
					t.Fatalf("expected 403 for token after %s, got status=%d err=%v", tc.name, st, err)
				}
				e.sql(`DELETE FROM runner_git_actions WHERE pr_number = ?`, pr.Number)
				e.sql(`UPDATE git_repos SET next_read_at = 0`)
				e.ok(e.ReadGitRepos(ctx))
				if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE runner_id = ?`, f.runner.ID) != 0 {
					t.Fatalf("expected no follow action queued for old runner after %s", tc.name)
				}
			})
		})
	}
}

func TestOldRunnerVersionGatingAndNewVersions(t *testing.T) {
	for _, v := range []string{"dev", "2.2.0-rc.1", "2.1.1-35-gabc"} {
		if lacksRunnerWork(v) {
			t.Fatalf("expected version %q to count as new", v)
		}
	}
	if !lacksRunnerWork("2.1.1") {
		t.Fatal("expected 2.1.1 to count as old")
	}

	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("OldBox", worksForOwner)
		e.clock = fake.Now

		// Connect a repository so the 2.2.0 job also gets a branch for the red-check part below.
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		// Set runner version to 2.1.1 and enable builds + address list.
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-old", Version: "2.1.1", Platform: "darwin/arm64",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:     0,
		}))(t)
		is := e.issue("Needs 2.2", IssueInput{AssigneeID: &f.bot.UserID})
		pWait := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-old", Version: "2.1.1", Platform: "darwin/arm64",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:     1,
		}))(t)
		if len(pWait.Jobs) != 0 {
			t.Fatalf("expected 2.1.1 runner not to receive build+netlist job, got %+v", pWait.Jobs)
		}
		if got := must(e.Job(ctx, e.owner, f.jobID(is.ID)))(t); got.Detail != waitOldRunner {
			t.Fatalf("expected waitOldRunner detail %q, got %q", waitOldRunner, got.Detail)
		}

		// Same runner polling as 2.2.0 starts the job and clears detail.
		pNew := f.poll("inst-old", nil, 1)
		if len(pNew.Jobs) != 1 || pNew.Jobs[0].Issue.ID != is.ID {
			t.Fatalf("expected job started on 2.2.0, got %+v", pNew.Jobs)
		}
		if got := must(e.Job(ctx, e.owner, pNew.Jobs[0].ID))(t); got.Detail != "" {
			t.Fatalf("expected empty detail after 2.2.0 start, got %q", got.Detail)
		}

		// Downgrade runner to 2.1.1: red check behind main skips git action and wakes agent directly.
		rj := pNew.Jobs[0]
		f.poll("inst-old", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 0)
		repo.Branch(rj.Repo.Branch, "main")
		h1 := repo.Commit(rj.Repo.Branch, "bot", "Change")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: is.Key + " Old runner", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-old", Version: "2.1.1", Platform: "darwin/arm64",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:     0,
		}))(t)
		repo.Commit("main", "alice", "Move main")
		sRed := repo.AddCheckSuite(h1, "completed", "failure")
		repo.AddCheckRun(sRed, "ci", "completed", "failure", "")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ?`, pr.Number) != 0 {
			t.Fatal("expected no git action queued for 2.1.1 runner")
		}
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'ci' AND state = 'queued'`, is.ID) != 1 {
			t.Fatal("expected red check to reach agent on 2.1.1 runner")
		}
	})
}

func TestLeadReviewBehindMainUpdatesAndMerges(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		lead := e.runnerAgent(e.owner, "Lead")
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, enabled) VALUES (?, ?, 'codex', TRUE)`, lead.UserID, f.runner.ID)
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, lead.UserID, "member"))(t)
		now := fake.Now().UnixMilli()
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at) VALUES (?, ?, ?, 'Lead', ?, NULL, ?, ?)`,
			storeID(), e.p.ID, e.owner.UserID, lead.UserID, now, now)
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at)
			SELECT ?, ?, team_of, 'Worker', ?, id, ?, ? FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id IS NULL`,
			storeID(), e.p.ID, f.bot.UserID, now, now, e.p.ID, e.owner.UserID)

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsFollow:     ptr(followNeeded),
			AgentsReviewerID: ptr(lead.UserID),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		is := e.issue("Behind PR", IssueInput{AssigneeID: &f.bot.UserID})
		rjWorker := f.handoffOne("inst-1")
		repo.Branch(rjWorker.Repo.Branch, "main")
		h1 := repo.CommitWithFiles(rjWorker.Repo.Branch, "bot", "Add a.go", github.CommitFile{
			SHA: "a1", Filename: "a.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package a",
		})
		pr := must(e.RunnerPullRequest(ctx, f.ra, rjWorker.ID, RunnerPullRequestInput{
			Attempt: rjWorker.Attempt, Branch: rjWorker.Repo.Branch, Head: h1, Title: "Add a.go", Body: "Done",
		}))(t)
		repo.EditPull(pr.Number, "Add a.go", "Done", false)
		e.ok(e.RunnerEnd(ctx, f.ra, rjWorker.ID, RunnerEndInput{Attempt: rjWorker.Attempt, Outcome: "done"}))

		passCI := func(sha string) {
			s := repo.AddCheckSuite(sha, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/"+sha)
			repo.Build(sha, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		main2 := repo.CommitWithFiles("main", "alice", "Add b.go", github.CommitFile{
			SHA: "b1", Filename: "b.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package b",
		})
		passCI(h1)

		// Lead's review job approves h1 and calls merge_pull_request while behind main.
		revJob := f.handoffOne("inst-1")
		if revJob.Reason != jobReasonReview || revJob.Agent.ID != lead.UserID {
			t.Fatalf("expected review job for lead, got reason=%q agent=%q", revJob.Reason, revJob.Agent.ID)
		}
		revActor := actorForJob(t, e, lead.UserID, revJob.ID)
		must(e.ReviewIssue(ctx, revActor, is.ID, ReviewInput{Verdict: "ok"}))(t)
		_, mergeErr := e.MergeIssuePullRequest(ctx, revActor, is.ID)
		e.refused(mergeErr, "wrong_state")
		if !strings.Contains(mergeErr.Error(), "an update merge has been queued") {
			t.Fatalf("expected queued update message, got %q", mergeErr.Error())
		}
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND state = 'queued' AND expected_head = ? AND target_sha = ?`, repoID, pr.Number, h1, main2) != 1 {
			t.Fatal("expected follow action queued for behind PR")
		}

		// Older runner defers the action while the lead's review job is still active.
		p1 := f.poll("inst-1", []RunnerRunningRef{{Job: revJob.ID, Attempt: revJob.Attempt}}, 0)
		if len(p1.GitActions) != 1 {
			t.Fatalf("expected follow action handed out, got %+v", p1.GitActions)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, p1.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "deferred", TargetOID: main2, Detail: "active job will merge between turns",
		}))
		// While the review job is still running, do not burn a retry right away.
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND state = 'queued'`, repoID, pr.Number) != 0 {
			t.Fatal("expected deferred action to wait while active review job runs")
		}

		// Once the review job ends, the deferred action is immediately re-queued.
		e.ok(e.RunnerEnd(ctx, f.ra, revJob.ID, RunnerEndInput{Attempt: revJob.Attempt, Outcome: "done"}))
		p2 := f.poll("inst-1", nil, 0)
		if len(p2.GitActions) != 1 || p2.GitActions[0].ExpectedHead != h1 || p2.GitActions[0].TargetSHA != main2 {
			t.Fatalf("expected deferred follow action re-queued immediately after review job ended, got %+v", p2.GitActions)
		}

		// Runner completes the clean follow merge; CI passes on m2.
		m2 := repo.MergeBranch(rjWorker.Repo.Branch, "main", "bot", "Merge main")
		repo.SetPullHead(pr.Number, m2)
		e.ok(e.RunnerGitActionResult(ctx, f.ra, p2.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "merged", HeadOID: m2, TargetOID: main2,
		}))
		passCI(m2)

		// The ok on h1 still counts: no second review job, and tryTopAgentMergeWake queues a merge job for m2.
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is.ID, jobReasonReview); n != 1 {
			t.Fatalf("expected no second review job after clean follow merge, got %d", n)
		}
		mergeJob := f.handoffOne("inst-1")
		if mergeJob.Reason != jobReasonMerge {
			t.Fatalf("expected merge job queued for updated head, got reason=%q", mergeJob.Reason)
		}
		mergeActor := actorForJob(t, e, lead.UserID, mergeJob.ID)
		res := must(e.MergeIssuePullRequest(ctx, mergeActor, is.ID))(t)
		if res.Number != pr.Number || res.SHA != m2 || repo.MergedMethod(pr.Number) == "" {
			t.Fatalf("expected PR merged at %s, got res=%+v method=%q", m2, res, repo.MergedMethod(pr.Number))
		}
	})
}

func TestDeferredGitActionRetryLimitAndHonestMergeRefusal(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		lead := e.runnerAgent(e.owner, "Lead")
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, enabled) VALUES (?, ?, 'codex', TRUE)`, lead.UserID, f.runner.ID)
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, lead.UserID, "member"))(t)
		now := fake.Now().UnixMilli()
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at) VALUES (?, ?, ?, 'Lead', ?, NULL, ?, ?)`,
			storeID(), e.p.ID, e.owner.UserID, lead.UserID, now, now)
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at)
			SELECT ?, ?, team_of, 'Worker', ?, id, ?, ? FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id IS NULL`,
			storeID(), e.p.ID, f.bot.UserID, now, now, e.p.ID, e.owner.UserID)

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsFollow:     ptr(followAlways),
			AgentsReviewerID: ptr(lead.UserID),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		// 1. Writable job deferred without pushing -> re-queued immediately; after maxGitActionDefers (3), stops.
		is := e.issue("Defer limit", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		repo.Branch(rj.Repo.Branch, "main")
		h1 := repo.Commit(rj.Repo.Branch, "bot", "Change")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: "Defer limit", Body: "Done",
		}))(t)
		repo.EditPull(pr.Number, "Defer limit", "Done", false)
		main2 := repo.Commit("main", "alice", "Move main")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		// Acknowledge the default_moved input so ending rj does not leave a follow-up author job blocking merge checks.
		inRJ := f.poll("inst-1", []RunnerRunningRef{{Job: rj.ID, Attempt: rj.Attempt}}, 0)
		for _, g := range inRJ.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		// Hand a follow action manually to simulate defer #1 during active writable job.
		act1 := storeID()
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'follow', ?, 'main', ?, ?, 'always', 'sent', ?, ?, ?)`,
			act1, f.runner.ID, repoID, e.p.ID, is.ID, f.bot.UserID, pr.Number, rj.Repo.Branch, h1, main2, now, now, now)
		e.ok(e.RunnerGitActionResult(ctx, f.ra, act1, RunnerGitActionResultInput{
			Status: "deferred", TargetOID: main2, Detail: "active job will merge between turns",
		}))
		// Still active -> nothing queued yet.
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND state = 'queued'`, pr.Number) != 0 {
			t.Fatal("expected deferred action not re-queued while writable job is running")
		}
		// Writable job ends without pushing -> retry #2 queued immediately.
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
		p2 := f.poll("inst-1", nil, 0)
		if len(p2.GitActions) != 1 {
			t.Fatalf("expected retry #2 immediately after writable job ended without pushing, got %+v", p2.GitActions)
		}
		// Defer #2 with no active job -> re-queued after followDebounce (not before).
		e.ok(e.RunnerGitActionResult(ctx, f.ra, p2.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "deferred", TargetOID: main2, Detail: "issue is busy",
		}))
		if pEarly := f.poll("inst-1", nil, 0); len(pEarly.GitActions) != 0 {
			t.Fatalf("expected no-active-job retry debounced, got %+v", pEarly.GitActions)
		}
		fake.Pass(followDebounce + time.Second)
		p3 := f.poll("inst-1", nil, 0)
		if len(p3.GitActions) != 1 {
			t.Fatalf("expected retry #3 after debounce, got %+v", p3.GitActions)
		}
		// Defer #3 hits maxGitActionDefers (3) -> no more retries queued.
		e.ok(e.RunnerGitActionResult(ctx, f.ra, p3.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "deferred", TargetOID: main2, Detail: "issue is busy",
		}))
		fake.Pass(followDebounce + time.Second)
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND state = 'queued'`, pr.Number) != 0 {
			t.Fatal("expected deferred action to stop retrying at maxGitActionDefers")
		}

		// Check honest refusal in MergeIssuePullRequest when defer limit is reached, and when pushAgent is empty.
		s1 := repo.AddCheckSuite(h1, "completed", "success")
		repo.AddCheckRun(s1, "unit", "completed", "success", "https://github.com/check/1")
		repo.Build(h1, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{Verdict: "ok"}))(t)
		must(e.PostTalkMessage(ctx, e.owner, e.p.ID, lead.UserID, "Merge check"))(t)
		leadTalk := f.handoffOne("inst-1")
		leadIn := f.poll("inst-1", []RunnerRunningRef{{Job: leadTalk.ID, Attempt: leadTalk.Attempt}}, 0)
		for _, g := range leadIn.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		leadActor := actorForJob(t, e, lead.UserID, leadTalk.ID)
		_, limitErr := e.MergeIssuePullRequest(ctx, leadActor, is.ID)
		e.refused(limitErr, "wrong_state")
		if strings.Contains(limitErr.Error(), "has been queued") || !strings.Contains(limitErr.Error(), "no update merge was queued:") {
			t.Fatalf("expected honest refusal after defer limit, got %q", limitErr.Error())
		}

		// Missing agent push record -> honest refusal (never claims queued).
		e.sql(`DELETE FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr.Number, h1)
		e.sql(`UPDATE projects SET agents_merge_reviewed = FALSE WHERE id = ?`, e.p.ID)
		_, noPushErr := e.MergeIssuePullRequest(ctx, leadActor, is.ID)
		e.refused(noPushErr, "wrong_state")
		if strings.Contains(noPushErr.Error(), "has been queued") || !strings.Contains(noPushErr.Error(), "no update merge was queued:") {
			t.Fatalf("expected honest refusal without push agent, got %q", noPushErr.Error())
		}
		e.ok(e.RunnerEnd(ctx, f.ra, leadTalk.ID, RunnerEndInput{Attempt: leadTalk.Attempt, Outcome: "done"}))

		// 2. Writable job ending WITH a newer pushedHeadSHA does NOT re-queue a deferred action for the old head.
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, is.ID)
		is2 := e.issue("Writer pushed new head", IssueInput{AssigneeID: &f.bot.UserID})
		rj2 := f.handoffOne("inst-1")
		repo.Branch(rj2.Repo.Branch, "main")
		hOld := repo.Commit(rj2.Repo.Branch, "bot", "Old head")
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: hOld, Title: "New head", Body: "WIP",
		}))(t)
		hNew := repo.Commit(rj2.Repo.Branch, "bot", "New head")
		actOld := storeID()
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, detail, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'follow', ?, 'main', ?, ?, 'always', 'canceled', 'active job will merge between turns', ?, ?, ?)`,
			actOld, f.runner.ID, repoID, e.p.ID, is2.ID, f.bot.UserID, pr2.Number, rj2.Repo.Branch, hOld, main2, now, now, now)
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done", PushedHeadSHA: hNew}))
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND state = 'queued'`, pr2.Number) != 0 {
			t.Fatal("expected deferred action NOT re-queued when job pushed a newer head")
		}
	})
}

func TestReadReposSkipsReadOnlyJobsForSync(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		lead := e.runnerAgent(e.owner, "Lead")
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, enabled) VALUES (?, ?, 'codex', TRUE)`, lead.UserID, f.runner.ID)
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, lead.UserID, "member"))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsFollow:     ptr(followAlways),
			AgentsReviewerID: ptr(lead.UserID),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		is := e.issue("Review active on main move", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		repo.Branch(rj.Repo.Branch, "main")
		h1 := repo.Commit(rj.Repo.Branch, "bot", "Change")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: "Change", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

		// Insert a running read-only review job for the lead.
		revJobID := storeID()
		now := fake.Now().UnixMilli()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, pr_number, head_sha, handed_at, started_at, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'review', 'running', 1, '', (SELECT id FROM git_repos LIMIT 1), ?, ?, ?, ?, ?, ?)`,
			revJobID, lead.UserID, is.ID, e.p.ID, f.runner.ID, rj.Repo.Branch, pr.Number, h1, now, now, now)

		// Default branch moves while only the review job is active -> follow action queued, NO default_moved on review job.
		repo.Commit("main", "alice", "Advance main")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind IN ('default_moved', 'conflict')`, revJobID) != 0 {
			t.Fatal("expected no sync input delivered to read-only review job")
		}
		if e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE pr_number = ? AND state = 'queued'`, pr.Number) != 1 {
			t.Fatal("expected follow action queued while only read-only review job is active")
		}

		// Conflict while only the review job is active -> NO conflict input on review job, author woken instead.
		falseVal := false
		repo.SetMergeable(pr.Number, &falseVal, "dirty")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind IN ('default_moved', 'conflict')`, revJobID) != 0 {
			t.Fatal("expected no conflict input delivered to read-only review job")
		}
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ? AND reason = 'conflict' AND state = 'queued'`, is.ID, f.bot.UserID) != 1 {
			t.Fatal("expected author woken for conflict while only read-only review job is active")
		}
	})
}

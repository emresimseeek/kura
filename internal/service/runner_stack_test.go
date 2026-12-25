package service

import (
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func TestStackStartsOnGreenBlockerLimitsDepthAndStopsOnClose(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		e.clock = fake.Now
		f := e.runnerSetup("Box", worksForOwner)

		// Default off: blocked issue waits even when blocker PR is green.
		proj := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if proj.AgentsStack {
			t.Fatal("expected agents_stack off by default")
		}

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		is1 := e.issue("Step 1", IssueInput{AssigneeID: &f.bot.UserID})
		rj1 := f.handoffOne("inst-1")
		repo.Branch(rj1.Repo.Branch, "main")
		h1 := repo.Commit(rj1.Repo.Branch, "bot", "Step 1")
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: h1, Title: is1.Key + " Step 1", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		s1 := repo.AddCheckSuite(h1, "completed", "success")
		repo.AddCheckRun(s1, "ci", "completed", "success", "")
		repo.Build(h1, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		is2 := e.issue("Step 2", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`,
			"lnk-1-2", is1.ID, is2.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is2.ID))
		if pOff := f.poll("inst-1", nil, 1); len(pOff.Jobs) != 0 {
			t.Fatal("expected blocked issue to wait when agents_stack is off")
		}

		// Enable agents_stack: step 2 starts from step 1's branch.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsStack:  ptr(true),
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeAuto),
		}))(t)
		e.ok(e.refreshIssueWaitTx(ctx, is2.ID))
		rj2 := f.handoffOne("inst-1")
		if rj2.Issue.ID != is2.ID || rj2.Repo == nil || rj2.Repo.BaseBranch != rj1.Repo.Branch {
			t.Fatalf("expected step 2 stacked on %s, got %+v", rj1.Repo.Branch, rj2.Repo)
		}
		repo.Branch(rj2.Repo.Branch, rj1.Repo.Branch)
		h2 := repo.Commit(rj2.Repo.Branch, "bot", "Step 2")
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: h2, Title: is2.Key + " Step 2", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))
		s2 := repo.AddCheckSuite(h2, "completed", "success")
		repo.AddCheckRun(s2, "ci", "completed", "success", "")
		repo.Build(h2, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		// Step 2 must NEVER merge before step 1.
		if repo.MergedMethod(pr2.Number) != "" {
			t.Fatal("expected stacked PR #2 not to merge before blocker PR #1")
		}

		// Step 3 starts on step 2 (depth 3 allowed); step 4 waits (max 3 steps).
		is3 := e.issue("Step 3", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`,
			"lnk-2-3", is2.ID, is3.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is3.ID))
		rj3 := f.handoffOne("inst-1")
		if rj3.Issue.ID != is3.ID || rj3.Repo == nil || rj3.Repo.BaseBranch != rj2.Repo.Branch {
			t.Fatalf("expected step 3 stacked on %s, got %+v", rj2.Repo.Branch, rj3.Repo)
		}
		repo.Branch(rj3.Repo.Branch, rj2.Repo.Branch)
		h3 := repo.Commit(rj3.Repo.Branch, "bot", "Step 3")
		must(e.RunnerPullRequest(ctx, f.ra, rj3.ID, RunnerPullRequestInput{
			Attempt: rj3.Attempt, Branch: rj3.Repo.Branch, Head: h3, Title: is3.Key + " Step 3", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "done"}))
		s3 := repo.AddCheckSuite(h3, "completed", "success")
		repo.AddCheckRun(s3, "ci", "completed", "success", "")
		repo.Build(h3, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		is4 := e.issue("Step 4", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`,
			"lnk-3-4", is3.ID, is4.ID, fake.Now().UnixMilli())
		e.ok(e.refreshIssueWaitTx(ctx, is4.ID))
		if p4 := f.poll("inst-1", nil, 1); len(p4.Jobs) != 0 {
			t.Fatalf("expected step 4 to wait beyond maxStackDepth=3, got %+v", p4.Jobs)
		}

		// Closing blocker PR #1 without merging stops upper PR #2 and emits issue.stack_base_closed.
		e.sql(`UPDATE git_changes SET state = 'closed' WHERE repo_id = ? AND number = ?`, repoID, pr1.Number)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.stack_base_closed'`, is2.ID) != 1 {
			t.Fatal("expected issue.stack_base_closed on upper issue")
		}
		if det2 := must(e.Issue(ctx, e.owner, is2.ID))(t); det2.AgentState == nil || !strings.EqualFold(*det2.AgentState, agentWaiting) {
			t.Fatalf("expected upper issue agent_state=waiting after blocker closed, got %v", det2.AgentState)
		}
		_ = repoID
	})
}

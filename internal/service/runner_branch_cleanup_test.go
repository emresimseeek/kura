package service

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func TestBranchCleanupCases(t *testing.T) {
	cases := []struct {
		name      string
		wantGone  bool
		wantEvent bool
		setup     func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (issueID, branch, lastSHA string)
	}{
		{
			name:     "merged_branch_kept_by_github",
			wantGone: true,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Merged PR", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				head := repo.Commit(rj.Repo.Branch, "bot", "Implement")
				pr := must(e.RunnerPullRequest(t.Context(), f.ra, rj.ID, RunnerPullRequestInput{
					Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: "Merged", Body: "Done",
				}))(t)
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done", HeadSHA: head}))
				repo.Merge(pr.Number, "merge")
				return is.ID, rj.Repo.Branch, head
			},
		},
		{
			name:      "closed_unmerged",
			wantGone:  true,
			wantEvent: true,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Closed PR", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				head := repo.Commit(rj.Repo.Branch, "bot", "Unmerged work")
				pr := must(e.RunnerPullRequest(t.Context(), f.ra, rj.ID, RunnerPullRequestInput{
					Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: "Closed", Body: "Nope",
				}))(t)
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done", HeadSHA: head}))
				repo.Close(pr.Number)
				return is.ID, rj.Repo.Branch, head
			},
		},
		{
			name:      "finished_without_pr",
			wantGone:  true,
			wantEvent: true,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Done without PR", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				head := repo.Commit(rj.Repo.Branch, "bot", "Pushed without PR")
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done", HeadSHA: head, PushedHeadSHA: head}))
				var doneID string
				if err := e.DB.Q().Get(t.Context(), &doneID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank LIMIT 1`, e.p.ID); err != nil {
					t.Fatal(err)
				}
				must(e.UpdateIssue(t.Context(), e.owner, is.ID, IssueInput{StatusID: &doneID}))(t)
				return is.ID, rj.Repo.Branch, head
			},
		},
		{
			name:      "trashed_without_pr",
			wantGone:  true,
			wantEvent: true,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Trashed without PR", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				head := repo.Commit(rj.Repo.Branch, "bot", "Pushed before trash")
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done", HeadSHA: head, PushedHeadSHA: head}))
				e.ok(e.DeleteIssue(t.Context(), e.owner, is.ID, false))
				return is.ID, rj.Repo.Branch, head
			},
		},
		{
			name:     "kept_open_pr",
			wantGone: false,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Open PR", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				head := repo.Commit(rj.Repo.Branch, "bot", "Open work")
				must(e.RunnerPullRequest(t.Context(), f.ra, rj.ID, RunnerPullRequestInput{
					Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: "Open", Body: "WIP",
				}))(t)
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done", HeadSHA: head}))
				return is.ID, rj.Repo.Branch, head
			},
		},
		{
			name:     "kept_stacked_base",
			wantGone: false,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is1 := e.issue("Lower PR", IssueInput{AssigneeID: &f.bot.UserID})
				rj1 := f.handoffOne("inst-1")
				repo.Branch(rj1.Repo.Branch, "main")
				h1 := repo.Commit(rj1.Repo.Branch, "bot", "Lower")
				pr1 := must(e.RunnerPullRequest(t.Context(), f.ra, rj1.ID, RunnerPullRequestInput{
					Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: h1, Title: "Lower", Body: "Base",
				}))(t)
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done", HeadSHA: h1}))

				is2 := e.issue("Upper PR", IssueInput{AssigneeID: &f.bot.UserID})
				rj2 := f.handoffOne("inst-1")
				repo.Branch(rj2.Repo.Branch, rj1.Repo.Branch)
				h2 := repo.Commit(rj2.Repo.Branch, "bot", "Upper")
				repo.Open(githubtest.Pull{Title: "Upper", Branch: rj2.Repo.Branch, Base: rj1.Repo.Branch})
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done", HeadSHA: h2}))
				_ = is2

				repo.Merge(pr1.Number, "merge")
				return is1.ID, rj1.Repo.Branch, h1
			},
		},
		{
			name:     "kept_active_job",
			wantGone: false,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Active job", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				head := repo.Commit(rj.Repo.Branch, "bot", "Work")
				pr := must(e.RunnerPullRequest(t.Context(), f.ra, rj.ID, RunnerPullRequestInput{
					Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: "PR", Body: "Body",
				}))(t)
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done", HeadSHA: head}))
				repo.Merge(pr.Number, "merge")
				// Queue a follow-up job on the same branch.
				var repoID string
				if err := e.DB.Q().Get(t.Context(), &repoID, `SELECT repo_id FROM agent_jobs WHERE id = ?`, rj.ID); err != nil {
					t.Fatal(err)
				}
				e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, created_at)
					VALUES (?, ?, ?, ?, ?, 'claude code', 'message', 'queued', 0, '', ?, ?, ?)`,
					store.NewID(), f.bot.UserID, is.ID, e.p.ID, f.runner.ID, repoID, rj.Repo.Branch, e.clock().UnixMilli())
				return is.ID, rj.Repo.Branch, head
			},
		},
		{
			name:     "kept_person_branch_named_kura",
			wantGone: false,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Person branch", IssueInput{})
				branch := "kura/" + strings.ToLower(is.Key)
				repo.Branch(branch, "main")
				head := repo.Commit(branch, "ada", "Human work")
				num := repo.Open(githubtest.Pull{Title: is.Key + " Human PR", Branch: branch})
				head = repo.BranchHead(branch)
				repo.Close(num)
				// Even with a job row naming the branch but never having pushed (empty head_sha), leave it alone.
				var repoID string
				if err := e.DB.Q().Get(t.Context(), &repoID, `SELECT id FROM git_repos LIMIT 1`); err != nil {
					t.Fatal(err)
				}
				e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, head_sha, created_at)
					VALUES (?, ?, ?, ?, ?, 'claude code', 'assigned', 'failed', 1, 'remote exists', ?, ?, '', ?)`,
					store.NewID(), f.bot.UserID, is.ID, e.p.ID, f.runner.ID, repoID, branch, e.clock().UnixMilli())
				return is.ID, branch, head
			},
		},
		{
			name:     "kept_foreign_commit",
			wantGone: false,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Foreign commit", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				head := repo.Commit(rj.Repo.Branch, "bot", "Agent commit")
				pr := must(e.RunnerPullRequest(t.Context(), f.ra, rj.ID, RunnerPullRequestInput{
					Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: "PR", Body: "Body",
				}))(t)
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done", HeadSHA: head}))
				foreign := repo.Commit(rj.Repo.Branch, "ada", "Human follow-up")
				repo.SetPullHead(pr.Number, foreign)
				repo.Close(pr.Number)
				return is.ID, rj.Repo.Branch, head
			},
		},
		{
			name:     "kept_fetched_head_only",
			wantGone: false,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Fetched person branch", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				foreign := repo.Commit(rj.Repo.Branch, "ada", "Human work")
				// Simulate an older runner that reported a fetched remote head in head_sha only.
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done", HeadSHA: foreign}))
				var doneID string
				if err := e.DB.Q().Get(t.Context(), &doneID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank LIMIT 1`, e.p.ID); err != nil {
					t.Fatal(err)
				}
				must(e.UpdateIssue(t.Context(), e.owner, is.ID, IssueInput{StatusID: &doneID}))(t)
				return is.ID, rj.Repo.Branch, foreign
			},
		},
		{
			name:     "kept_foreign_commit_after_old_runner_fetch",
			wantGone: false,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Foreign commit fetched by older runner", IssueInput{AssigneeID: &f.bot.UserID})
				rj1 := f.handoffOne("inst-1")
				repo.Branch(rj1.Repo.Branch, "main")
				head := repo.Commit(rj1.Repo.Branch, "bot", "Agent commit")
				pr := must(e.RunnerPullRequest(t.Context(), f.ra, rj1.ID, RunnerPullRequestInput{
					Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: head, Title: "PR", Body: "Body",
				}))(t)
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done", HeadSHA: head}))

				foreign := repo.Commit(rj1.Repo.Branch, "ada", "Human follow-up")
				repo.SetPullHead(pr.Number, foreign)
				t2 := e.clock().Add(time.Second)
				e.clock = func() time.Time { return t2 }
				must(e.MessageJob(t.Context(), e.owner, rj1.ID, "Take a look"))(t)
				rj2 := f.handoffOne("inst-1")
				// Simulate an older runner that fetched foreign without pushing and reported head_sha only.
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done", HeadSHA: foreign}))
				repo.Close(pr.Number)
				return is.ID, rj1.Repo.Branch, foreign
			},
		},
		{
			name:     "merged_pr_after_worktree_push",
			wantGone: true,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Merged PR after worktree push", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				head := repo.Commit(rj.Repo.Branch, "bot", "Initial commit")
				pr := must(e.RunnerPullRequest(t.Context(), f.ra, rj.ID, RunnerPullRequestInput{
					Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: "PR", Body: "Body",
				}))(t)
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done", HeadSHA: head, PushedHeadSHA: head}))

				t2 := e.clock().Add(time.Second)
				e.clock = func() time.Time { return t2 }
				wtHead := repo.Commit(rj.Repo.Branch, "bot", "Leftover commit")
				actID := store.NewID()
				now := t2.UnixMilli()
				e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
					VALUES (?, ?, ?, ?, 1, 'push', 'sent', '', ?, ?, ?)`,
					actID, f.runner.ID, is.Key, rj.Repo.Branch, e.owner.UserID, now, now)
				e.ok(e.RunnerWorktreeActionResult(t.Context(), f.ra, actID, RunnerWorktreeActionResultInput{
					OK: true, Detail: "Pushed " + rj.Repo.Branch, HeadSHA: wtHead,
				}))
				repo.SetPullHead(pr.Number, wtHead)
				repo.Merge(pr.Number, "merge")
				return is.ID, rj.Repo.Branch, wtHead
			},
		},
		{
			name:      "finished_without_pr_after_worktree_push",
			wantGone:  true,
			wantEvent: true,
			setup: func(t *testing.T, e *env, f *runnerFixture, repo *githubtest.Repo) (string, string, string) {
				is := e.issue("Done without PR after worktree push", IssueInput{AssigneeID: &f.bot.UserID})
				rj := f.handoffOne("inst-1")
				repo.Branch(rj.Repo.Branch, "main")
				wtHead := repo.Commit(rj.Repo.Branch, "bot", "Unpushed leftover")
				e.ok(e.RunnerEnd(t.Context(), f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))

				t2 := e.clock().Add(time.Second)
				e.clock = func() time.Time { return t2 }
				actID := store.NewID()
				now := t2.UnixMilli()
				e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
					VALUES (?, ?, ?, ?, 1, 'push', 'sent', '', ?, ?, ?)`,
					actID, f.runner.ID, is.Key, rj.Repo.Branch, e.owner.UserID, now, now)
				e.ok(e.RunnerWorktreeActionResult(t.Context(), f.ra, actID, RunnerWorktreeActionResultInput{
					OK: true, Detail: "Pushed " + rj.Repo.Branch, HeadSHA: wtHead,
				}))
				var doneID string
				if err := e.DB.Q().Get(t.Context(), &doneID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank LIMIT 1`, e.p.ID); err != nil {
					t.Fatal(err)
				}
				must(e.UpdateIssue(t.Context(), e.owner, is.ID, IssueInput{StatusID: &doneID}))(t)
				return is.ID, rj.Repo.Branch, wtHead
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				fake := githubtest.New()
				e.HTTP = fake.Client()
				f := e.runnerSetup("Box", worksForOwner)
				e.clock = fake.Now

				repo := fake.NewRepo("nova-works/rocket", true)
				app := fake.NewApp("nova-works")
				instID := app.Install(repo)
				e.connected(app, instID, repo)

				issueID, branch, lastSHA := tc.setup(t, e, f, repo)
				e.sql(`UPDATE git_repos SET next_read_at = 0`)
				e.ok(e.ReadGitRepos(ctx))

				gotHead := repo.BranchHead(branch)
				if tc.wantGone && gotHead != "" {
					t.Fatalf("expected branch %s deleted, still at %s", branch, gotHead)
				}
				if !tc.wantGone && gotHead == "" {
					t.Fatalf("expected branch %s kept, but it was deleted", branch)
				}

				gotEvents := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.branch_deleted' AND old_value = ? AND new_value = ?`,
					issueID, branch, lastSHA)
				if tc.wantEvent && gotEvents != 1 {
					t.Fatalf("expected 1 issue.branch_deleted event for %s (%s), got %d", branch, lastSHA, gotEvents)
				}
				if !tc.wantEvent && gotEvents != 0 {
					t.Fatalf("expected no issue.branch_deleted event, got %d", gotEvents)
				}
			})
		})
	}
}

func TestBranchCleanupRetryMissingAndReopen(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		var doneID, openID string
		if err := e.DB.Q().Get(ctx, &doneID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank LIMIT 1`, e.p.ID); err != nil {
			t.Fatal(err)
		}
		if err := e.DB.Q().Get(ctx, &openID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'in_progress' ORDER BY rank LIMIT 1`, e.p.ID); err != nil {
			t.Fatal(err)
		}

		// 422 "Reference does not exist" counts as done.
		isMiss := e.issue("Already gone ref", IssueInput{AssigneeID: &f.bot.UserID})
		rjMiss := f.handoffOne("inst-1")
		repo.Branch(rjMiss.Repo.Branch, "main")
		hMiss := repo.Commit(rjMiss.Repo.Branch, "bot", "Work")
		e.ok(e.RunnerEnd(ctx, f.ra, rjMiss.ID, RunnerEndInput{Attempt: rjMiss.Attempt, Outcome: "done", HeadSHA: hMiss, PushedHeadSHA: hMiss}))
		must(e.UpdateIssue(ctx, e.owner, isMiss.ID, IssueInput{StatusID: &doneID}))(t)
		repo.SetDeleteRefFailure(http.StatusUnprocessableEntity, "Reference does not exist")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE id = ? AND branch_deleted_at IS NOT NULL`, rjMiss.ID); n != 1 {
			t.Fatal("expected 422 Reference does not exist to mark branch_deleted_at")
		}

		// Repeated 500 errors stop after maxBranchDeleteTries.
		isRetry := e.issue("Retry limit", IssueInput{AssigneeID: &f.bot.UserID})
		rjRetry := f.handoffOne("inst-1")
		repo.Branch(rjRetry.Repo.Branch, "main")
		hRetry := repo.Commit(rjRetry.Repo.Branch, "bot", "Work")
		e.ok(e.RunnerEnd(ctx, f.ra, rjRetry.ID, RunnerEndInput{Attempt: rjRetry.Attempt, Outcome: "done", HeadSHA: hRetry, PushedHeadSHA: hRetry}))
		must(e.UpdateIssue(ctx, e.owner, isRetry.ID, IssueInput{StatusID: &doneID}))(t)
		repo.SetDeleteRefFailure(http.StatusInternalServerError, "boom")
		for range maxBranchDeleteTries + 2 {
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
			fake.Pass(2 * time.Hour)
		}
		var row struct {
			Tries  int64  `db:"branch_delete_tries"`
			NextAt *int64 `db:"branch_delete_next_at"`
		}
		if err := e.DB.Q().Get(ctx, &row, `SELECT branch_delete_tries, branch_delete_next_at FROM agent_jobs WHERE id = ?`, rjRetry.ID); err != nil {
			t.Fatal(err)
		}
		if row.Tries != maxBranchDeleteTries || row.NextAt != nil {
			t.Fatalf("expected retry stopped at %d with nil next_at, got %+v", maxBranchDeleteTries, row)
		}

		// Clearing the failure does not resurrect a stopped branch, and deleting a branch
		// makes reopening the issue start on a fresh numbered branch (-2).
		repo.SetDeleteRefFailure(0, "")
		isReopen := e.issue("Reopen after delete", IssueInput{AssigneeID: &f.bot.UserID})
		rjReopen := f.handoffOne("inst-1")
		repo.Branch(rjReopen.Repo.Branch, "main")
		hReopen := repo.Commit(rjReopen.Repo.Branch, "bot", "First run")
		e.ok(e.RunnerEnd(ctx, f.ra, rjReopen.ID, RunnerEndInput{Attempt: rjReopen.Attempt, Outcome: "done", HeadSHA: hReopen, PushedHeadSHA: hReopen}))
		must(e.UpdateIssue(ctx, e.owner, isReopen.ID, IssueInput{StatusID: &doneID}))(t)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if repo.BranchHead(rjReopen.Repo.Branch) != "" {
			t.Fatalf("expected %s deleted", rjReopen.Repo.Branch)
		}

		must(e.UpdateIssue(ctx, e.owner, isReopen.ID, IssueInput{StatusID: &openID}))(t)
		must(e.MessageJob(ctx, e.owner, rjReopen.ID, "Reopened, try again"))(t)
		rj2 := f.handoffOne("inst-1")
		wantBranch := rjReopen.Repo.Branch + "-2"
		if rj2.Repo == nil || rj2.Repo.Branch != wantBranch || !rj2.Repo.ExpectNewBranch || rj2.Repo.PushedHeadSHA != "" {
			t.Fatalf("expected reopened job on fresh %s with expect_new_branch=true and empty pushed_head_sha, got %+v", wantBranch, rj2.Repo)
		}
	})
}

func TestResolveJobRepoPushedHeadSHA(t *testing.T) {
	cases := []struct {
		name           string
		sendPushedHead bool
		wtPushOffset   time.Duration
		addWTPush      bool
		want           string
	}{
		{name: "head_sha_only", sendPushedHead: false, want: ""},
		{name: "pushed_head_sha", sendPushedHead: true, want: "job"},
		{name: "worktree_push_without_job_pushed_head", sendPushedHead: false, addWTPush: true, wtPushOffset: time.Second, want: "wt"},
		{name: "worktree_push_newer_than_job_pushed_head", sendPushedHead: true, addWTPush: true, wtPushOffset: time.Second, want: "wt"},
		{name: "worktree_push_older_than_job_pushed_head", sendPushedHead: true, addWTPush: true, wtPushOffset: -time.Second, want: "job"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				ctx := t.Context()
				fake := githubtest.New()
				e.HTTP = fake.Client()
				f := e.runnerSetup("Box", worksForOwner)
				e.clock = fake.Now

				repo := fake.NewRepo("nova-works/rocket", true)
				app := fake.NewApp("nova-works")
				instID := app.Install(repo)
				e.connected(app, instID, repo)

				is := e.issue("Follow-up repo pushed head", IssueInput{AssigneeID: &f.bot.UserID})
				rj1 := f.handoffOne("inst-1")
				repo.Branch(rj1.Repo.Branch, "main")
				head := repo.Commit(rj1.Repo.Branch, "bot", "Branch commit")
				endIn := RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done", HeadSHA: head}
				if tc.sendPushedHead {
					endIn.PushedHeadSHA = head
				}
				e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, endIn))

				wtHead := ""
				if tc.addWTPush {
					wtAt := e.clock().Add(tc.wtPushOffset)
					wtHead = repo.Commit(rj1.Repo.Branch, "bot", "Worktree push commit")
					e.clock = func() time.Time { return wtAt }
					actID := store.NewID()
					now := wtAt.UnixMilli()
					e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
						VALUES (?, ?, ?, ?, 1, 'push', 'sent', '', ?, ?, ?)`,
						actID, f.runner.ID, is.Key, rj1.Repo.Branch, e.owner.UserID, now, now)
					e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, actID, RunnerWorktreeActionResultInput{
						OK: true, Detail: "Pushed " + rj1.Repo.Branch, HeadSHA: wtHead,
					}))
					e.clock = fake.Now
				}

				must(e.MessageJob(ctx, e.owner, rj1.ID, "Continue"))(t)
				rj2 := f.handoffOne("inst-1")
				if rj2.Repo == nil {
					t.Fatal("expected Repo on follow-up job")
				}
				want := ""
				switch tc.want {
				case "job":
					want = head
				case "wt":
					want = wtHead
				}
				if rj2.Repo.PushedHeadSHA != want {
					t.Fatalf("expected Repo.PushedHeadSHA=%q, got %q", want, rj2.Repo.PushedHeadSHA)
				}
			})
		})
	}
}

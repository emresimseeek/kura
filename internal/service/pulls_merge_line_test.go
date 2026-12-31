package service

import (
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

type beforeMergeLineFixture struct {
	t            *testing.T
	e            *env
	fake         *githubtest.Fake
	ra           RunnerActor
	lead         TeamNode
	worker       TeamNode
	repoID       string
	repo         *githubtest.Repo
	reviewStatus string
}

func setupBeforeMergeLine(t *testing.T, e *env, mode string) *beforeMergeLineFixture {
	t.Helper()
	ctx := t.Context()
	fake, _, ra, lead, worker, _, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
	e.sql(`UPDATE projects SET agents_merge_reviewed = TRUE WHERE id = ?`, e.p.ID)
	must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
		AgentsRights:     ptr(rightsFull),
		AgentsMerge:      ptr(mode),
		AgentsFollow:     ptr(followNeeded),
		AgentsReviewerID: ptr(lead.AgentID),
		AgentsLeadWatch:  ptr(false),
	}))(t)
	return &beforeMergeLineFixture{
		t:            t,
		e:            e,
		fake:         fake,
		ra:           ra,
		lead:         lead,
		worker:       worker,
		repoID:       repoID,
		repo:         repo,
		reviewStatus: e.p.status("In Review"),
	}
}

func (f *beforeMergeLineFixture) readRepos() {
	f.t.Helper()
	f.e.sql(`UPDATE git_repos SET next_read_at = 0`)
	f.e.ok(f.e.ReadGitRepos(f.t.Context()))
}

func (f *beforeMergeLineFixture) passCI(head string) int64 {
	f.t.Helper()
	s := f.repo.AddCheckSuite(head, "completed", "success")
	f.repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/"+head)
	f.repo.Build(head, "SUCCESS")
	return s
}

func (f *beforeMergeLineFixture) openPR(title string) (IssueDetail, int64, string, string) {
	f.t.Helper()
	ctx := f.t.Context()
	is := f.e.issue(title, IssueInput{AssigneeID: &f.worker.AgentID})
	wj := handoffOneJob(f.t, f.e, f.ra, "inst-1")
	if wj.Repo == nil || wj.Reason == jobReasonMerge || wj.Reason == jobReasonReview {
		f.t.Fatalf("expected worker job for %s, got id=%s reason=%s", title, wj.ID, wj.Reason)
	}
	f.repo.Branch(wj.Repo.Branch, "main")
	head := f.repo.CommitWithFiles(wj.Repo.Branch, "worker", title, github.CommitFile{
		SHA: store.NewID(), Filename: title + ".go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
	})
	pr := must(f.e.RunnerPullRequest(ctx, f.ra, wj.ID, RunnerPullRequestInput{
		Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: head, Commits: []string{head}, Title: title, Body: "Done",
	}))(f.t)
	f.repo.EditPull(pr.Number, title, "Done", false)
	f.e.ok(f.e.RunnerEnd(ctx, f.ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
	must(f.e.UpdateIssue(ctx, f.e.owner, is.ID, IssueInput{StatusID: &f.reviewStatus}))(f.t)
	return is, pr.Number, wj.Repo.Branch, head
}

func (f *beforeMergeLineFixture) approve(issueID string) {
	f.t.Helper()
	f.fake.Pass(time.Second)
	f.keepRunnerOnline()
	must(f.e.ReviewIssue(f.t.Context(), f.e.owner, issueID, ReviewInput{Verdict: "ok"}))(f.t)
}

func (f *beforeMergeLineFixture) moveMain(name string) string {
	f.t.Helper()
	return f.repo.CommitWithFiles("main", "alice", name, github.CommitFile{
		SHA: store.NewID(), Filename: name + ".go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
	})
}

func (f *beforeMergeLineFixture) keepRunnerOnline() {
	f.e.sql(`UPDATE runners SET last_seen_at = ?`, f.fake.Now().UnixMilli())
}

func (f *beforeMergeLineFixture) followCount(prNum int64) int {
	return f.e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND kind = 'follow' AND reason = 'before_merge'`, f.repoID, prNum)
}

func (f *beforeMergeLineFixture) mergeJobCount(issueID string) int {
	return f.e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, issueID, jobReasonMerge)
}

func (f *beforeMergeLineFixture) pollFollowAction(issueID string) RunnerGitActionRef {
	f.t.Helper()
	p := must(f.e.PollRunner(f.t.Context(), f.ra, RunnerPollInput{Instance: "inst-1", Version: "2.7.1", Platform: "linux/amd64"}))(f.t)
	for _, a := range p.GitActions {
		if a.IssueID == issueID {
			return a
		}
	}
	f.t.Fatalf("expected follow action for issue %s, got %+v", issueID, p.GitActions)
	return RunnerGitActionRef{}
}

func (f *beforeMergeLineFixture) completeMergedFollow(prNum int64, branch, issueID, targetSHA string) string {
	f.t.Helper()
	act := f.pollFollowAction(issueID)
	m := f.repo.MergeBranch(branch, "main", "worker", "Merge main")
	f.repo.SetPullHead(prNum, m)
	f.e.ok(f.e.RunnerGitActionResult(f.t.Context(), f.ra, act.ID, RunnerGitActionResultInput{
		Status: "merged", HeadOID: m, TargetOID: targetSHA,
	}))
	return m
}

func TestBeforeMergeLineOrderingAndSingleActive(t *testing.T) {
	t.Run("top_agent", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := setupBeforeMergeLine(t, e, mergeTopAgent)

			// Open PR1, PR2, PR3, then approve in order PR2 (oldest), PR1, PR3 (newest)
			// while gc.changed_at DESC puts PR3 first.
			is1, pr1, br1, h1 := f.openPR("LinePR1")
			is2, pr2, br2, h2 := f.openPR("LinePR2")
			is3, pr3, _, h3 := f.openPR("LinePR3")
			f.approve(is2.ID)
			f.approve(is1.ID)
			f.approve(is3.ID)

			main2 := f.moveMain("main2")
			f.passCI(h1)
			f.passCI(h2)
			f.passCI(h3)
			f.readRepos()

			if f.followCount(pr2) != 1 || f.followCount(pr1) != 0 || f.followCount(pr3) != 0 {
				t.Fatalf("expected only oldest-approved PR #%d to update, got pr1=%d pr2=%d pr3=%d",
					pr2, f.followCount(pr1), f.followCount(pr2), f.followCount(pr3))
			}
			if f.mergeJobCount(is1.ID) != 0 || f.mergeJobCount(is2.ID) != 0 || f.mergeJobCount(is3.ID) != 0 {
				t.Fatalf("expected zero merge jobs while PR #%d updates, got pr1=%d pr2=%d pr3=%d",
					pr2, f.mergeJobCount(is1.ID), f.mergeJobCount(is2.ID), f.mergeJobCount(is3.ID))
			}

			// After PR2 pushes its update merge commit, CI is still pending: PR2 must still hold the line.
			m2 := f.completeMergedFollow(pr2, br2, is2.ID, main2)
			f.readRepos()
			if f.followCount(pr1) != 0 || f.followCount(pr3) != 0 || f.mergeJobCount(is1.ID) != 0 || f.mergeJobCount(is3.ID) != 0 {
				t.Fatalf("expected PR #%d to hold the line while CI is pending on %s, got follows=(%d,%d) merges=(%d,%d)",
					pr2, m2, f.followCount(pr1), f.followCount(pr3), f.mergeJobCount(is1.ID), f.mergeJobCount(is3.ID))
			}

			// Green CI on m2 wakes PR2's merge job while PR1 and PR3 keep waiting.
			f.passCI(m2)
			f.readRepos()
			if f.mergeJobCount(is2.ID) != 1 || f.followCount(pr1) != 0 || f.followCount(pr3) != 0 {
				t.Fatalf("expected 1 merge job on PR #%d and others waiting, got mj2=%d f1=%d f3=%d",
					pr2, f.mergeJobCount(is2.ID), f.followCount(pr1), f.followCount(pr3))
			}
			mj2 := handoffOneJob(t, e, f.ra, "inst-1")
			if mj2.Reason != jobReasonMerge || mj2.Issue.ID != is2.ID {
				t.Fatalf("expected merge job for PR #%d, got reason=%q issue=%s", pr2, mj2.Reason, mj2.Issue.ID)
			}
			must(e.MergeIssuePullRequest(ctx, actorForJob(t, e, f.lead.AgentID, mj2.ID), is2.ID))(t)

			// Once PR2 merges, PR1 (second oldest approval) advances and PR3 still waits.
			f.readRepos()
			if f.followCount(pr1) != 1 || f.followCount(pr3) != 0 {
				t.Fatalf("after PR #%d merged: expected pr1=1 pr3=0, got pr1=%d pr3=%d",
					pr2, f.followCount(pr1), f.followCount(pr3))
			}
			mainWithPR2 := f.repo.BranchHead("main")
			m1 := f.completeMergedFollow(pr1, br1, is1.ID, mainWithPR2)
			f.passCI(m1)
			f.readRepos()
			mj1 := handoffOneJob(t, e, f.ra, "inst-1")
			must(e.MergeIssuePullRequest(ctx, actorForJob(t, e, f.lead.AgentID, mj1.ID), is1.ID))(t)

			// Once PR1 merges, PR3 advances.
			f.readRepos()
			if f.followCount(pr3) != 1 {
				t.Fatalf("after PR #%d merged: expected pr3=1, got %d", pr1, f.followCount(pr3))
			}
		})
	})

	t.Run("auto", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			f := setupBeforeMergeLine(t, e, mergeAuto)

			is1, pr1, _, h1 := f.openPR("AutoPR1")
			is2, pr2, br2, h2 := f.openPR("AutoPR2")
			f.approve(is2.ID)
			f.approve(is1.ID)

			main2 := f.moveMain("auto_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()

			if f.followCount(pr2) != 1 || f.followCount(pr1) != 0 {
				t.Fatalf("auto mode: expected only PR #%d to update, got pr1=%d pr2=%d", pr2, f.followCount(pr1), f.followCount(pr2))
			}
			if f.repo.MergedMethod(pr1) != "" || f.repo.MergedMethod(pr2) != "" {
				t.Fatal("auto mode: neither PR should merge before update CI passes")
			}

			m2 := f.completeMergedFollow(pr2, br2, is2.ID, main2)
			f.readRepos()
			if f.followCount(pr1) != 0 {
				t.Fatalf("auto mode: expected PR #%d to keep waiting while PR #%d CI is pending, got %d", pr1, pr2, f.followCount(pr1))
			}

			f.passCI(m2)
			f.readRepos()
			if f.repo.MergedMethod(pr2) == "" {
				t.Fatalf("auto mode: expected PR #%d to auto-merge once updated head %s is green", pr2, m2)
			}
			f.readRepos()
			if f.followCount(pr1) != 1 {
				t.Fatalf("auto mode: expected PR #%d to advance after PR #%d merged, got %d", pr1, pr2, f.followCount(pr1))
			}
		})
	})
}

func TestBeforeMergeLineCoveredUpdateHoldsSlot(t *testing.T) {
	t.Run("covered_by_merge", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := setupBeforeMergeLine(t, e, mergeAuto)
			is1, pr1, br1, h1 := f.openPR("CovPR1")
			is2, pr2, _, h2 := f.openPR("CovPR2")
			f.approve(is1.ID)
			f.approve(is2.ID)

			f.moveMain("cov_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()
			if f.followCount(pr1) != 1 || f.followCount(pr2) != 0 {
				t.Fatalf("expected pr1=1 pr2=0, got pr1=%d pr2=%d", f.followCount(pr1), f.followCount(pr2))
			}

			// First action becomes sent; main moves again and auto mode queues a second action.
			act1 := f.pollFollowAction(is1.ID)
			main3 := f.moveMain("cov_main3")
			f.readRepos()
			if f.followCount(pr1) != 2 || f.followCount(pr2) != 0 {
				t.Fatalf("expected pr1=2 pr2=0 after main moved, got pr1=%d pr2=%d", f.followCount(pr1), f.followCount(pr2))
			}
			var act2ID string
			e.ok(e.DB.Q().Get(ctx, &act2ID, `SELECT id FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND id <> ?`, f.repoID, pr1, act1.ID))

			// First action merges main3 directly and cancels act2 as "covered by merge".
			m1 := f.repo.MergeBranch(br1, "main", "worker", "Merge cov_main3")
			f.repo.SetPullHead(pr1, m1)
			e.ok(e.RunnerGitActionResult(ctx, f.ra, act1.ID, RunnerGitActionResultInput{
				Status: "merged", HeadOID: m1, TargetOID: main3,
			}))
			var act2State, act2Detail string
			e.ok(e.DB.Q().Get(ctx, &act2State, `SELECT state FROM runner_git_actions WHERE id = ?`, act2ID))
			e.ok(e.DB.Q().Get(ctx, &act2Detail, `SELECT detail FROM runner_git_actions WHERE id = ?`, act2ID))
			if act2State != "canceled" || act2Detail != "covered by merge" {
				t.Fatalf("expected act2 canceled/covered by merge, got %q/%q", act2State, act2Detail)
			}

			// PR1 must keep holding the line while CI on m1 is pending.
			f.readRepos()
			if f.followCount(pr2) != 0 {
				t.Fatalf("expected PR #%d to wait while PR #%d CI is pending after covered update, got %d", pr2, pr1, f.followCount(pr2))
			}

			// Once m1 is green and merges, PR2 advances.
			f.passCI(m1)
			f.readRepos()
			if f.repo.MergedMethod(pr1) == "" {
				t.Fatalf("expected PR #%d to auto-merge once %s is green", pr1, m1)
			}
			f.readRepos()
			if f.followCount(pr2) != 1 {
				t.Fatalf("expected PR #%d to advance after PR #%d merged, got %d", pr2, pr1, f.followCount(pr2))
			}
		})
	})

	t.Run("already_up_to_date", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := setupBeforeMergeLine(t, e, mergeAuto)
			is1, pr1, _, h1 := f.openPR("UtdPR1")
			is2, pr2, _, h2 := f.openPR("UtdPR2")
			f.approve(is1.ID)
			f.approve(is2.ID)

			f.moveMain("utd_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()
			if f.followCount(pr1) != 1 || f.followCount(pr2) != 0 {
				t.Fatalf("expected pr1=1 pr2=0, got pr1=%d pr2=%d", f.followCount(pr1), f.followCount(pr2))
			}

			// First action becomes sent; main moves again and auto mode queues a second action.
			act1 := f.pollFollowAction(is1.ID)
			main3 := f.moveMain("utd_main3")
			f.readRepos()
			if f.followCount(pr1) != 2 || f.followCount(pr2) != 0 {
				t.Fatalf("expected pr1=2 pr2=0 after main moved, got pr1=%d pr2=%d", f.followCount(pr1), f.followCount(pr2))
			}
			var act2ID string
			e.ok(e.DB.Q().Get(ctx, &act2ID, `SELECT id FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND id <> ?`, f.repoID, pr1, act1.ID))

			// First action reports up_to_date for main3 and cancels act2 as "already up to date".
			e.ok(e.RunnerGitActionResult(ctx, f.ra, act1.ID, RunnerGitActionResultInput{
				Status: "up_to_date", TargetOID: main3,
			}))
			var act2State, act2Detail string
			e.ok(e.DB.Q().Get(ctx, &act2State, `SELECT state FROM runner_git_actions WHERE id = ?`, act2ID))
			e.ok(e.DB.Q().Get(ctx, &act2Detail, `SELECT detail FROM runner_git_actions WHERE id = ?`, act2ID))
			if act2State != "canceled" || act2Detail != "already up to date" {
				t.Fatalf("expected act2 canceled/already up to date, got %q/%q", act2State, act2Detail)
			}

			activePR, active, err := e.activeBeforeMergePull(ctx, e.DB.Q(), f.repoID, "main", nil, f.fake.Now().UnixMilli())
			if err != nil || !active || activePR != pr1 {
				t.Fatalf("activeBeforeMergePull = (%d, %v, %v), want (%d, true, nil)", activePR, active, err, pr1)
			}
			f.readRepos()
			if f.followCount(pr2) != 0 {
				t.Fatalf("expected PR #%d to keep waiting after PR #%d up_to_date covered act2, got %d", pr2, pr1, f.followCount(pr2))
			}
		})
	})
}

func TestBeforeMergeLineFalloutsAndBypass(t *testing.T) {
	t.Run("red_check", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			f := setupBeforeMergeLine(t, e, mergeTopAgent)
			is1, pr1, br1, h1 := f.openPR("RedPR1")
			is2, pr2, _, h2 := f.openPR("RedPR2")
			f.approve(is1.ID)
			f.approve(is2.ID)

			main2 := f.moveMain("red_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()
			if f.followCount(pr1) != 1 || f.followCount(pr2) != 0 {
				t.Fatalf("expected pr1=1 pr2=0, got pr1=%d pr2=%d", f.followCount(pr1), f.followCount(pr2))
			}

			m1 := f.completeMergedFollow(pr1, br1, is1.ID, main2)
			sFail := f.repo.AddCheckSuite(m1, "completed", "failure")
			f.repo.AddCheckRun(sFail, "unit", "completed", "failure", "https://github.com/check/"+m1)
			f.repo.Build(m1, "FAILURE")
			f.readRepos()
			if f.followCount(pr2) != 1 {
				t.Fatalf("expected PR #%d to advance when PR #%d turns red, got %d", pr2, pr1, f.followCount(pr2))
			}
		})
	})

	t.Run("conflict_runner_and_github", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			f := setupBeforeMergeLine(t, e, mergeTopAgent)
			is1, pr1, br1, h1 := f.openPR("ConfPR1")
			is2, pr2, br2, h2 := f.openPR("ConfPR2")
			is3, pr3, _, h3 := f.openPR("ConfPR3")
			f.approve(is1.ID)
			f.approve(is2.ID)
			f.approve(is3.ID)

			main2 := f.moveMain("conf_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.passCI(h3)
			f.readRepos()
			if f.followCount(pr1) != 1 || f.followCount(pr2) != 0 || f.followCount(pr3) != 0 {
				t.Fatalf("expected only pr1 active, got (%d,%d,%d)", f.followCount(pr1), f.followCount(pr2), f.followCount(pr3))
			}

			// Custom detail string verifies conflict fall-out does not rely on literal detail=="conflict".
			act1 := f.pollFollowAction(is1.ID)
			f.e.ok(f.e.RunnerGitActionResult(t.Context(), f.ra, act1.ID, RunnerGitActionResultInput{
				Status: "conflict", TargetOID: main2, ConflictFiles: []string{"main.go"}, Detail: "merge conflict in main.go",
			}))
			var nextRead1 int64
			f.e.ok(f.e.DB.Q().Get(t.Context(), &nextRead1, `SELECT next_read_at FROM git_repos WHERE id = ?`, f.repoID))
			if asked := f.e.count(`SELECT COUNT(*) FROM git_repos WHERE id = ? AND asked_at IS NOT NULL`, f.repoID); asked != 1 || nextRead1 < 0 {
				t.Fatalf("expected askGitRepo after before_merge conflict, got asked=%d next_read_at=%d", asked, nextRead1)
			}
			// Push a new head on PR1 after conflict (approved, CI still pending): the old failed
			// before_merge action from h1 must not hold the line for the new head.
			h1b := f.repo.CommitWithFiles(br1, "worker", "ConfPR1Fix", github.CommitFile{
				SHA: store.NewID(), Filename: "ConfPR1Fix.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
			})
			f.repo.SetPullHead(pr1, h1b)
			f.e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
				is1.ID, f.repoID, pr1, h1b, f.worker.AgentID, f.fake.Now().UnixMilli())
			f.approve(is1.ID)
			f.readRepos()
			if f.followCount(pr2) != 1 || f.followCount(pr3) != 0 {
				t.Fatalf("after runner conflict and new PR1 head: expected pr2=1 pr3=0, got pr2=%d pr3=%d", f.followCount(pr2), f.followCount(pr3))
			}

			// Push PR2 update merge, then mark PR2 dirty on GitHub -> PR3 advances in the same readRepos().
			f.completeMergedFollow(pr2, br2, is2.ID, main2)
			f.repo.SetMergeable(pr2, ptr(false), "dirty")
			f.readRepos()
			if f.followCount(pr3) != 1 {
				t.Fatalf("after GitHub conflict on PR #%d: expected pr3=1, got %d", pr2, f.followCount(pr3))
			}
		})
	})

	t.Run("changes_verdict", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := setupBeforeMergeLine(t, e, mergeTopAgent)
			is1, pr1, _, h1 := f.openPR("ChgPR1")
			is2, pr2, _, h2 := f.openPR("ChgPR2")
			f.approve(is1.ID)
			f.approve(is2.ID)

			f.moveMain("chg_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()
			if f.followCount(pr1) != 1 || f.followCount(pr2) != 0 {
				t.Fatalf("expected pr1=1 pr2=0, got pr1=%d pr2=%d", f.followCount(pr1), f.followCount(pr2))
			}

			f.e.sql(`UPDATE git_repos SET asked_at = NULL WHERE id = ?`, f.repoID)
			must(e.ReviewIssue(ctx, e.owner, is1.ID, ReviewInput{
				Verdict: "changes", Findings: []ReviewFinding{{Where: "a.go:1", Problem: "fix"}},
			}))(t)
			if asked := f.e.count(`SELECT COUNT(*) FROM git_repos WHERE id = ? AND asked_at IS NOT NULL`, f.repoID); asked != 1 {
				t.Fatal("expected askGitRepo after changes verdict on active before_merge PR")
			}
			f.readRepos()
			if f.followCount(pr2) != 1 {
				t.Fatalf("expected PR #%d to advance after changes verdict on PR #%d, got %d", pr2, pr1, f.followCount(pr2))
			}
		})
	})

	t.Run("held_back", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := setupBeforeMergeLine(t, e, mergeTopAgent)
			rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.7.0")}))(t)

			// PR0 is approved oldest and held for a release before main moves; it must never block PR1.
			is0, pr0, _, h0 := f.openPR("HeldPR0")
			f.approve(is0.ID)
			f.passCI(h0)
			f.readRepos()
			mj0 := handoffOneJob(t, e, f.ra, "inst-1")
			must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, f.lead.AgentID, mj0.ID), is0.ID, HoldMergeInput{WaitForRelease: rel.Name}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, mj0.ID, RunnerEndInput{Attempt: mj0.Attempt, Outcome: "done"}))

			is1, pr1, br1, h1 := f.openPR("HeldPR1")
			is2, pr2, _, h2 := f.openPR("HeldPR2")
			f.approve(is1.ID)
			f.approve(is2.ID)

			main2 := f.moveMain("held_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()
			if f.followCount(pr0) != 0 || f.followCount(pr1) != 1 || f.followCount(pr2) != 0 {
				t.Fatalf("expected held PR #%d skipped and PR #%d active, got pr0=%d pr1=%d pr2=%d",
					pr0, pr1, f.followCount(pr0), f.followCount(pr1), f.followCount(pr2))
			}

			// PR1 completes update merge and CI passes, then lead holds PR1 for a reason -> PR2 advances.
			m1 := f.completeMergedFollow(pr1, br1, is1.ID, main2)
			f.passCI(m1)
			f.readRepos()
			mj1 := handoffOneJob(t, e, f.ra, "inst-1")
			f.e.sql(`UPDATE git_repos SET asked_at = NULL WHERE id = ?`, f.repoID)
			must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, f.lead.AgentID, mj1.ID), is1.ID, HoldMergeInput{HoldReason: "wait for docs"}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, mj1.ID, RunnerEndInput{Attempt: mj1.Attempt, Outcome: "done"}))
			if asked := f.e.count(`SELECT COUNT(*) FROM git_repos WHERE id = ? AND asked_at IS NOT NULL`, f.repoID); asked != 1 {
				t.Fatal("expected askGitRepo after holding active before_merge PR")
			}
			f.readRepos()
			if f.followCount(pr2) != 1 {
				t.Fatalf("expected PR #%d to advance after PR #%d was held, got %d", pr2, pr1, f.followCount(pr2))
			}
		})
	})

	t.Run("closed", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			f := setupBeforeMergeLine(t, e, mergeTopAgent)
			is1, pr1, _, h1 := f.openPR("ClosePR1")
			is2, pr2, _, h2 := f.openPR("ClosePR2")
			f.approve(is1.ID)
			f.approve(is2.ID)

			f.moveMain("close_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()
			if f.followCount(pr1) != 1 || f.followCount(pr2) != 0 {
				t.Fatalf("expected pr1=1 pr2=0, got pr1=%d pr2=%d", f.followCount(pr1), f.followCount(pr2))
			}

			f.repo.Close(pr1)
			f.readRepos()
			if f.followCount(pr2) != 1 {
				t.Fatalf("expected PR #%d to advance when PR #%d closes, got %d", pr2, pr1, f.followCount(pr2))
			}
		})
	})

	t.Run("timeout_60m_sent_with_resends", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			f := setupBeforeMergeLine(t, e, mergeTopAgent)
			is1, pr1, _, h1 := f.openPR("TimeoutSentPR1")
			is2, pr2, _, h2 := f.openPR("TimeoutSentPR2")
			f.approve(is1.ID)
			f.approve(is2.ID)

			f.moveMain("to_sent_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()
			_ = f.pollFollowAction(is1.ID)

			// Resend at 58m bumps updated_at without changing created_at; must still time out at 60m.
			f.fake.Pass(58 * time.Minute)
			f.keepRunnerOnline()
			_ = f.pollFollowAction(is1.ID)

			f.fake.Pass(time.Minute)
			f.keepRunnerOnline()
			f.readRepos()
			if f.followCount(pr2) != 0 {
				t.Fatalf("at 59m: expected PR #%d still waiting, got %d", pr2, f.followCount(pr2))
			}

			f.fake.Pass(time.Minute)
			f.keepRunnerOnline()
			f.readRepos()
			if f.followCount(pr1) != 1 || f.followCount(pr2) != 1 {
				t.Fatalf("at 60m: expected PR #%d still 1 and PR #%d to advance, got pr1=%d pr2=%d", pr1, pr2, f.followCount(pr1), f.followCount(pr2))
			}
		})
	})

	t.Run("timeout_60m_pending_ci_and_merge_job", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			f := setupBeforeMergeLine(t, e, mergeTopAgent)
			is1, pr1, br1, h1 := f.openPR("TimeoutCIPR1")
			is2, pr2, _, h2 := f.openPR("TimeoutCIPR2")
			f.approve(is1.ID)
			f.approve(is2.ID)

			main2 := f.moveMain("to_ci_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()

			// Push PR1 update merge; CI stays pending for 59m (still holds), then 60m (times out).
			m1 := f.completeMergedFollow(pr1, br1, is1.ID, main2)
			f.fake.Pass(59 * time.Minute)
			f.keepRunnerOnline()
			f.readRepos()
			if f.followCount(pr2) != 0 {
				t.Fatalf("pending CI at 59m: expected PR #%d still waiting, got %d", pr2, f.followCount(pr2))
			}

			// Passing CI and queuing a merge job at 59m counts as progress, starting a fresh 60m window.
			f.passCI(m1)
			f.readRepos()
			if f.mergeJobCount(is1.ID) != 1 || f.followCount(pr2) != 0 {
				t.Fatalf("expected merge job on PR #%d and PR #%d still waiting, got mj1=%d f2=%d", pr1, pr2, f.mergeJobCount(is1.ID), f.followCount(pr2))
			}
			f.fake.Pass(59 * time.Minute)
			f.keepRunnerOnline()
			f.readRepos()
			if f.followCount(pr2) != 0 {
				t.Fatalf("merge job at 59m: expected PR #%d still waiting, got %d", pr2, f.followCount(pr2))
			}
			f.fake.Pass(time.Minute)
			f.keepRunnerOnline()
			f.readRepos()
			if f.followCount(pr2) != 1 {
				t.Fatalf("merge job at 60m: expected PR #%d to advance, got %d", pr2, f.followCount(pr2))
			}
		})
	})

	t.Run("explicit_merge_pull_request_bypasses_and_other_branch_independent", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := setupBeforeMergeLine(t, e, mergeTopAgent)
			is1, pr1, _, h1 := f.openPR("BypassPR1")
			is2, pr2, _, h2 := f.openPR("BypassPR2")
			f.approve(is1.ID)
			f.approve(is2.ID)

			f.moveMain("bypass_main2")
			f.passCI(h1)
			f.passCI(h2)
			f.readRepos()
			if f.followCount(pr1) != 1 || f.followCount(pr2) != 0 {
				t.Fatalf("expected pr1=1 pr2=0, got pr1=%d pr2=%d", f.followCount(pr1), f.followCount(pr2))
			}

			// Explicit merge_pull_request on PR2 queues its before_merge update even while PR1 holds the line.
			must(e.PostTalkMessage(ctx, e.owner, e.p.ID, f.lead.AgentID, "Merge PR2 explicitly"))(t)
			leadTalk := handoffOneJob(t, e, f.ra, "inst-1")
			leadIn := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-1", Version: "2.7.1", Platform: "linux/amd64",
				Running: []RunnerRunningRef{{Job: leadTalk.ID, Attempt: leadTalk.Attempt}},
			}))(t)
			for _, g := range leadIn.Inputs {
				var ids []string
				for _, it := range g.Items {
					ids = append(ids, it.ID)
				}
				e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
			}
			_, err := e.MergeIssuePullRequest(ctx, actorForJob(t, e, f.lead.AgentID, leadTalk.ID), is2.ID)
			if err == nil || !strings.Contains(err.Error(), "an update merge has been queued") {
				t.Fatalf("expected explicit merge_pull_request to queue update merge, got err=%v", err)
			}
			if f.followCount(pr2) != 1 {
				t.Fatalf("expected explicit merge_pull_request to queue before_merge for PR #%d, got %d", pr2, f.followCount(pr2))
			}
			e.ok(e.RunnerEnd(ctx, f.ra, leadTalk.ID, RunnerEndInput{Attempt: leadTalk.Attempt, Outcome: "done"}))

			// A before_merge action on a different target branch does not block PR3 on main.
			is3, pr3, _, h3 := f.openPR("OtherBranchPR3")
			f.approve(is3.ID)
			f.moveMain("bypass_main3")
			f.passCI(h3)
			now := f.fake.Now().UnixMilli()
			f.e.sql(`UPDATE runner_git_actions SET state = 'canceled', detail = 'test' WHERE repo_id = ? AND pr_number IN (?, ?)`, f.repoID, pr1, pr2)
			f.e.sql(`UPDATE agent_merge_wakes SET hold_kind = '', follow_action_id = NULL, stopped_by_person = TRUE WHERE repo_id = ? AND pr_number IN (?, ?)`, f.repoID, pr1, pr2)
			f.e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, detail, not_before, created_at, updated_at)
				VALUES (?, (SELECT id FROM runners LIMIT 1), ?, ?, ?, ?, ?, 'follow', 'feat-other', 'release/1.0', ?, 'rel-sha', 'before_merge', 'queued', '', ?, ?, ?)`,
				store.NewID(), f.repoID, e.p.ID, is1.ID, f.worker.AgentID, pr1, h1, now, now, now)
			f.readRepos()
			if f.followCount(pr3) != 1 {
				t.Fatalf("expected PR #%d on main not blocked by another target branch, got %d", pr3, f.followCount(pr3))
			}
		})
	})
}

package service

import (
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func TestAgentsMergeSettingAndRightsNote(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		keyActor := e.key(e.owner, "", []string{ScopeRead, ScopeWrite}, e.p.ID)

		// Requires manage rights in a browser session.
		e.refused(skip(e.UpdateProject(ctx, keyActor, e.p.ID, ProjectInput{AgentsMerge: ptr(mergeAuto)})), "session_required")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMerge: ptr("invalid")})), "invalid")

		// Combining agents_merge != person with agents_rights != full returns agents_merge_note.
		d := must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights: ptr(rightsPullRequest),
			AgentsMerge:  ptr(mergeAuto),
		}))(t)
		if d.AgentsMerge != mergeAuto || d.AgentsMergeNote == nil || !strings.Contains(*d.AgentsMergeNote, "agents_rights") {
			t.Fatalf("expected agents_merge_note with pull_request rights, got %+v", d.AgentsMergeNote)
		}

		// With agents_rights=full, note disappears.
		d = must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRights: ptr(rightsFull)}))(t)
		if d.AgentsMergeNote != nil {
			t.Fatalf("expected no agents_merge_note with full rights, got %+v", *d.AgentsMergeNote)
		}

		// Copied via settingsOf.
		copied := must(e.CreateProjectFrom(ctx, e.owner, e.p.WorkspaceID, NewProjectInput{
			ProjectInput: ProjectInput{Name: ptr("Copy")},
			CopyFrom:     e.p.ID,
		}))(t)
		if copied.AgentsMerge != mergeAuto {
			t.Fatalf("expected copied agents_merge=%q, got %q", mergeAuto, copied.AgentsMerge)
		}
	})
}

func TestAutoMergeDraftReadyAndRefusal(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeAuto),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		repo.SetMergeMethods(false, true, true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		// Repo with no checks: stays draft during grace, becomes ready after 2 minutes, never auto-merges.
		isNoCI := e.issue("No CI", IssueInput{AssigneeID: &f.bot.UserID})
		rj1 := f.handoffOne("inst-1")
		repo.Branch(rj1.Repo.Branch, "main")
		head1 := repo.Commit(rj1.Repo.Branch, "bot", "No CI change")
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: head1, Title: isNoCI.Key + " No CI", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		if !repo.IsPullDraft(pr1.Number) {
			t.Fatal("expected PR to open as draft")
		}
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if !repo.IsPullDraft(pr1.Number) {
			t.Fatal("expected PR to remain draft during grace period")
		}
		fake.Pass(noChecksGrace + time.Second)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if repo.IsPullDraft(pr1.Number) {
			t.Fatal("expected PR to become ready after no-checks grace period")
		}
		if repo.MergedMethod(pr1.Number) != "" {
			t.Fatal("repository without checks must never auto-merge")
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isNoCI.ID) != 1 {
			t.Fatal("expected one merge_refused event explaining no CI checks")
		}

		// New project with green CI and no reviewer set must not auto-merge.
		isNoReviewer := e.issue("No reviewer PR", IssueInput{AssigneeID: &f.bot.UserID})
		rjNoRev := f.handoffOne("inst-1")
		repo.Branch(rjNoRev.Repo.Branch, "main")
		headNoRev := repo.Commit(rjNoRev.Repo.Branch, "bot", "No reviewer change")
		prNoRev := must(e.RunnerPullRequest(ctx, f.ra, rjNoRev.ID, RunnerPullRequestInput{
			Attempt: rjNoRev.Attempt, Branch: rjNoRev.Repo.Branch, Head: headNoRev, Title: isNoReviewer.Key + " No reviewer PR", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjNoRev.ID, RunnerEndInput{Attempt: rjNoRev.Attempt, Outcome: "done"}))
		suiteNoRev := repo.AddCheckSuite(headNoRev, "completed", "success")
		repo.AddCheckRun(suiteNoRev, "test", "completed", "success", "")
		repo.Build(headNoRev, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if repo.MergedMethod(prNoRev.Number) != "" {
			t.Fatal("new project without reviewer must not auto-merge")
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isNoReviewer.ID) != 1 {
			t.Fatal("expected one merge_refused event explaining missing reviewer")
		}

		// Legacy project (from before the update) with green CI and no reviewer still auto-merges using merge.
		e.sql(`UPDATE projects SET agents_merge_reviewed = FALSE WHERE id = ?`, e.p.ID)
		isGreen := e.issue("Green PR", IssueInput{AssigneeID: &f.bot.UserID})
		rj2 := f.handoffOne("inst-1")
		repo.Branch(rj2.Repo.Branch, "main")
		head2 := repo.Commit(rj2.Repo.Branch, "bot", "Green change")
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: head2, Title: isGreen.Key + " Green PR", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))
		suite := repo.AddCheckSuite(head2, "completed", "success")
		repo.AddCheckRun(suite, "test", "completed", "success", "")
		repo.Build(head2, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if repo.MergedMethod(pr2.Number) != "merge" {
			t.Fatalf("expected auto-merge with 'merge', got %q", repo.MergedMethod(pr2.Number))
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.pull_merged' AND new_value = 'auto'`, isGreen.ID) != 1 {
			t.Fatal("expected issue.pull_merged event for auto")
		}

		// Foreign commit on the branch (not at tip, behind runner tip) blocks auto-merge via PullCommits.
		isForeign := e.issue("Foreign commit", IssueInput{AssigneeID: &f.bot.UserID})
		rj3 := f.handoffOne("inst-1")
		repo.Branch(rj3.Repo.Branch, "main")
		humanMid := repo.Commit(rj3.Repo.Branch, "ada", "Human commit")
		agentTip := repo.Commit(rj3.Repo.Branch, "bot", "Agent commit")
		pr3 := must(e.RunnerPullRequest(ctx, f.ra, rj3.ID, RunnerPullRequestInput{
			Attempt: rj3.Attempt, Branch: rj3.Repo.Branch, Head: agentTip, Title: isForeign.Key + " Foreign", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "done"}))
		_ = humanMid
		suite3 := repo.AddCheckSuite(agentTip, "completed", "success")
		repo.AddCheckRun(suite3, "test", "completed", "success", "")
		repo.Build(agentTip, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if repo.MergedMethod(pr3.Number) != "" {
			t.Fatal("PR with non-runner commit must not auto-merge")
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isForeign.ID) != 1 {
			t.Fatal("expected merge_refused event for non-runner commit")
		}
	})
}

func TestDraftFallbackClosedPullAndEmptyDone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/rocket", true)
		repo.SetNoDrafts(true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		// Private repo refusing drafts falls back to opening a normal PR.
		is := e.issue("No drafts", IssueInput{AssigneeID: &f.bot.UserID})
		rj := f.handoffOne("inst-1")
		repo.Branch(rj.Repo.Branch, "main")
		head := repo.Commit(rj.Repo.Branch, "bot", "Work")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
			Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " No drafts", Body: "",
		}))(t)
		if repo.IsPullDraft(pr.Number) {
			t.Fatal("expected non-draft fallback when repository refuses drafts")
		}

		// Closing PR without merging stops open job and waits for a person.
		repo.Close(pr.Number)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		got := e.load(is.ID)
		if deref(got.AgentState) != agentWaiting {
			t.Fatalf("expected issue agent_state=waiting after close, got %q", deref(got.AgentState))
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.pull_closed'`, is.ID) != 1 {
			t.Fatal("expected issue.pull_closed event")
		}

		// Job ending done without commit and without PR records emptyDoneDetailText.
		isEmpty := e.issue("No code change", IssueInput{AssigneeID: &f.bot.UserID})
		rjEmpty := f.handoffOne("inst-1")
		if rjEmpty.Issue.ID != isEmpty.ID {
			t.Fatalf("expected empty-done issue %s, got %s", isEmpty.ID, rjEmpty.Issue.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjEmpty.ID, RunnerEndInput{Attempt: rjEmpty.Attempt, Outcome: "done"}))
		job := must(e.Job(ctx, e.owner, rjEmpty.ID))(t)
		if job.Detail != emptyDoneDetailText || job.State != jobDone {
			t.Fatalf("expected empty done detail %q, got %q (state=%q)", emptyDoneDetailText, job.Detail, job.State)
		}

		// Reopening continues work by queuing a resume job.
		repo.ReopenPull(pr.Number)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, is.ID) != 1 {
			t.Fatal("expected reopened PR to queue a resume job")
		}
	})
}

func TestTopAgentMergeAndStaleReviewRequeue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		lead := e.runnerAgent(e.owner, "Lead")
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, enabled) VALUES (?, ?, 'codex', TRUE)`, lead.UserID, f.runner.ID)
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, lead.UserID, "member"))(t)
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at) VALUES (?, ?, ?, 'Lead', ?, NULL, ?, ?)`,
			storeID(), e.p.ID, e.owner.UserID, lead.UserID, fake.Now().UnixMilli(), fake.Now().UnixMilli())
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at)
			SELECT ?, ?, team_of, 'Worker', ?, id, ?, ? FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id IS NULL`,
			storeID(), e.p.ID, f.bot.UserID, fake.Now().UnixMilli(), fake.Now().UnixMilli(), e.p.ID, e.owner.UserID)

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeTopAgent),
		}))(t)
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		e.connected(app, instID, repo)

		is := e.issue("Top agent merge", IssueInput{AssigneeID: &f.bot.UserID})
		rjWorker := f.handoffOne("inst-1")
		repo.Branch(rjWorker.Repo.Branch, "main")
		head := repo.Commit(rjWorker.Repo.Branch, "bot", "Worker commit")
		pr := must(e.RunnerPullRequest(ctx, f.ra, rjWorker.ID, RunnerPullRequestInput{
			Attempt: rjWorker.Attempt, Branch: rjWorker.Repo.Branch, Head: head, Title: is.Key + " Top merge", Body: "",
		}))(t)
		suite := repo.AddCheckSuite(head, "completed", "success")
		repo.AddCheckRun(suite, "test", "completed", "success", "")
		repo.Build(head, "SUCCESS")

		// Author agent cannot merge its own PR.
		workerActor := Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-worker", JobID: rjWorker.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		e.sql(`UPDATE agent_jobs SET key_id = 'k-worker' WHERE id = ?`, rjWorker.ID)
		e.refused(skip(e.MergeIssuePullRequest(ctx, workerActor, is.ID)), "forbidden")
		e.ok(e.RunnerEnd(ctx, f.ra, rjWorker.ID, RunnerEndInput{Attempt: rjWorker.Attempt, Outcome: "done"}))

		// Top team agent in a talk job merges cleanly once PR is ready for review.
		repo.EditPull(pr.Number, is.Key+" Top merge", "", false)
		must(e.PostTalkMessage(ctx, e.owner, e.p.ID, lead.UserID, "Merge it if green"))(t)
		rjLead := f.handoffOne("inst-1")
		inLead := f.poll("inst-1", []RunnerRunningRef{{Job: rjLead.ID, Attempt: rjLead.Attempt}}, 0)
		for _, g := range inLead.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		e.sql(`UPDATE agent_jobs SET key_id = 'k-lead' WHERE id = ?`, rjLead.ID)
		leadActor := Actor{UserID: lead.UserID, Kind: "agent", KeyID: "k-lead", JobID: rjLead.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		// New project without a reviewer refuses top_agent merge.
		e.refused(skip(e.MergeIssuePullRequest(ctx, leadActor, is.ID)), "wrong_state")
		// Legacy project without a reviewer keeps previous behavior.
		e.sql(`UPDATE projects SET agents_merge_reviewed = FALSE WHERE id = ?`, e.p.ID)
		res := must(e.MergeIssuePullRequest(ctx, leadActor, is.ID))(t)
		if res.Number != pr.Number || res.Rule != mergeTopAgent || repo.MergedMethod(pr.Number) != "squash" {
			t.Fatalf("unexpected top_agent merge result: %+v method=%q", res, repo.MergedMethod(pr.Number))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjLead.ID, RunnerEndInput{Attempt: rjLead.Attempt, Outcome: "done"}))

		// New push while in review after an ok verdict re-queues the reviewer.
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: ptr(lead.UserID),
			AgentsMerge:      ptr(mergeAuto),
		}))(t)
		isRev := e.issue("Stale review", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.UpdateIssue(ctx, e.owner, isRev.ID, IssueInput{StatusID: &reviewStatus}))(t)
		rjRev1 := f.handoffOne("inst-1")
		repo.Branch(rjRev1.Repo.Branch, "main")
		h1 := repo.Commit(rjRev1.Repo.Branch, "bot", "First head")
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rjRev1.ID, RunnerPullRequestInput{
			Attempt: rjRev1.Attempt, Branch: rjRev1.Repo.Branch, Head: h1, Title: isRev.Key + " Stale review", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rjRev1.ID, RunnerEndInput{Attempt: rjRev1.Attempt, Outcome: "done"}))
		must(e.ReviewIssue(ctx, e.owner, isRev.ID, ReviewInput{Verdict: "ok"}))(t)
		h2 := repo.Commit(rjRev1.Repo.Branch, "bot", "Second head")
		repo.SetPullHead(pr2.Number, h2)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
			SELECT issue_id, repo_id, pr_number, ?, agent_id, job_id, ? FROM agent_job_pushes WHERE head_sha = ?`,
			h2, fake.Now().UnixMilli(), h1)
		s2 := repo.AddCheckSuite(h2, "completed", "success")
		repo.AddCheckRun(s2, "test", "completed", "success", "")
		repo.Build(h2, "SUCCESS")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ? AND reason = ? AND head_sha = ?`, isRev.ID, lead.UserID, jobReasonReview, h2) != 1 {
			t.Fatal("expected stale ok review to re-queue reviewer for new head")
		}
		if github.KindOf(nil) != 0 {
			t.Fatal("unreachable")
		}
	})
}

func storeID() string { return store.NewID() }

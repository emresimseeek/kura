package service

import (
	"errors"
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
		repo.Commit(rj3.Repo.Branch, "ada", "Human commit")
		agentTip := repo.Commit(rj3.Repo.Branch, "bot", "Agent commit")
		pr3 := must(e.RunnerPullRequest(ctx, f.ra, rj3.ID, RunnerPullRequestInput{
			Attempt: rj3.Attempt, Branch: rj3.Repo.Branch, Head: agentTip, Title: isForeign.Key + " Foreign", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "done"}))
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
	})
}

func TestPostMergeUnpushedNotificationAndMergeHold(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, _, _, _, repo, _ := setupAutoMergeWorld(t, e)
		doneStatus := e.p.status("Done")
		reviewStatus := e.p.status("In Review")

		// 1. Active author job holds back both automatic merge and merge_pull_request.
		isHold := e.issue("Hold while author runs", IssueInput{AssigneeID: &worker.AgentID, StatusID: &reviewStatus})
		wJob := handoffOneJob(t, e, ra, "inst-1")
		must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64", Free: 0,
			Running: []RunnerRunningRef{{Job: wJob.ID, Attempt: wJob.Attempt}},
		}))(t)
		repo.Branch(wJob.Repo.Branch, "main")
		h1 := repo.CommitWithFiles(wJob.Repo.Branch, "worker", "First", github.CommitFile{
			SHA: "h1", Filename: "a.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
		})
		pr := must(e.RunnerPullRequest(ctx, ra, wJob.ID, RunnerPullRequestInput{
			Attempt: wJob.Attempt, Branch: wJob.Repo.Branch, Head: h1, Title: "Hold merge", Body: "Done",
		}))(t)
		repo.EditPull(pr.Number, "Hold merge", "Done", false)
		must(e.ReviewIssue(ctx, e.owner, isHold.ID, ReviewInput{Verdict: "ok"}))(t)
		var wState string
		e.ok(e.DB.Q().Get(ctx, &wState, `SELECT state FROM agent_jobs WHERE id = ?`, wJob.ID))
		if wState != jobRunning {
			t.Fatalf("expected author job still running after review ok, got %q", wState)
		}
		passAutoMergeCI(t, e, repo, h1)
		if repo.MergedMethod(pr.Number) != "" {
			t.Fatal("auto-merge must wait while author job is running")
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMerge: ptr(mergeTopAgent)}))(t)
		must(e.PostTalkMessage(ctx, e.owner, e.p.ID, lead.AgentID, "Check merge"))(t)
		leadPoll := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:     1,
			Running:  []RunnerRunningRef{{Job: wJob.ID, Attempt: wJob.Attempt}},
		}))(t)
		if len(leadPoll.Jobs) != 1 {
			t.Fatalf("expected 1 lead talk job, got %d", len(leadPoll.Jobs))
		}
		leadTalk := leadPoll.Jobs[0]
		leadIn := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64", Free: 0,
			Running: []RunnerRunningRef{{Job: wJob.ID, Attempt: wJob.Attempt}, {Job: leadTalk.ID, Attempt: leadTalk.Attempt}},
		}))(t)
		for _, g := range leadIn.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		leadActor := actorForJob(t, e, lead.AgentID, leadTalk.ID)
		_, runMergeErr := e.MergeIssuePullRequest(ctx, leadActor, isHold.ID)
		e.refused(runMergeErr, "wrong_state")
		for _, want := range []string{jobRunning, isHold.Key, "stop_agent_job"} {
			if !strings.Contains(runMergeErr.Error(), want) {
				t.Fatalf("expected running-job refusal to contain %q, got %q", want, runMergeErr.Error())
			}
		}

		// Waiting author job (e.g. secret guard wait_cause leak) also holds back both merge paths.
		e.ok(e.RunnerEnd(ctx, ra, wJob.ID, RunnerEndInput{Attempt: wJob.Attempt, Outcome: "done"}))
		waitingJobID := storeID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, wait_cause, attempt, detail, repo_id, branch, pr_number, head_sha, handed_at, created_at)
			SELECT ?, agent_id, issue_id, project_id, runner_id, program, 'ci', 'waiting', 'leak', 1, 'Secret guard blocked commit', repo_id, branch, pr_number, head_sha, NULL, ? FROM agent_jobs WHERE id = ?`,
			waitingJobID, fake.Now().UnixMilli(), wJob.ID)
		_, waitMergeErr := e.MergeIssuePullRequest(ctx, leadActor, isHold.ID)
		e.refused(waitMergeErr, "wrong_state")
		for _, want := range []string{jobWaiting, isHold.Key, "stop_agent_job"} {
			if !strings.Contains(waitMergeErr.Error(), want) {
				t.Fatalf("expected waiting-job refusal to contain %q, got %q", want, waitMergeErr.Error())
			}
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMerge: ptr(mergeAuto)}))(t)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if repo.MergedMethod(pr.Number) != "" {
			t.Fatal("auto-merge must wait while author job is waiting")
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMerge: ptr(mergeTopAgent)}))(t)

		// Queued author job without handed_at (e.g. waiting on a blocker, limit, or quiet hours) also holds back both merge paths.
		e.sql(`UPDATE agent_jobs SET state = 'queued', wait_cause = '', attempt = 0, detail = 'Waiting for a blocker' WHERE id = ?`, waitingJobID)
		_, queuedMergeErr := e.MergeIssuePullRequest(ctx, leadActor, isHold.ID)
		e.refused(queuedMergeErr, "wrong_state")
		for _, want := range []string{jobQueued, isHold.Key, "stop_agent_job"} {
			if !strings.Contains(queuedMergeErr.Error(), want) {
				t.Fatalf("expected queued-job refusal to contain %q, got %q", want, queuedMergeErr.Error())
			}
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMerge: ptr(mergeAuto)}))(t)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if repo.MergedMethod(pr.Number) != "" {
			t.Fatal("auto-merge must wait while author job is queued without handed_at")
		}

		// Calling StopAgent (stop_agent_job) as the lead stops the queued author job and sets agent_state='stopped'.
		// Auto-merge must stay blocked while stopped, while the lead's merge_pull_request succeeds (even with a review job open).
		must(e.StopAgent(ctx, leadActor, isHold.Key))(t)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if repo.MergedMethod(pr.Number) != "" {
			t.Fatal("auto-merge must remain blocked when issue is stopped")
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsMerge: ptr(mergeTopAgent)}))(t)
		revJobID := storeID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, pr_number, head_sha, handed_at, created_at)
			SELECT ?, ?, issue_id, project_id, runner_id, program, 'review', 'running', 1, '', repo_id, branch, pr_number, head_sha, ?, ? FROM agent_jobs WHERE id = ?`,
			revJobID, lead.AgentID, fake.Now().UnixMilli(), fake.Now().UnixMilli(), wJob.ID)
		must(e.MergeIssuePullRequest(ctx, leadActor, isHold.ID))(t)
		e.sql(`UPDATE agent_jobs SET state = 'done' WHERE id = ?`, revJobID)
		if repo.MergedMethod(pr.Number) == "" {
			t.Fatal("expected merge_pull_request to succeed once lead stopped author job (even with review job open)")
		}

		// A stop by a person still blocks merge_pull_request.
		isPersonStop := e.issue("Person stopped PR", IssueInput{AssigneeID: &worker.AgentID, StatusID: &reviewStatus})
		psPoll := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:     1,
			Running:  []RunnerRunningRef{{Job: leadTalk.ID, Attempt: leadTalk.Attempt}},
		}))(t)
		if len(psPoll.Jobs) != 1 || psPoll.Jobs[0].Repo == nil {
			t.Fatalf("expected 1 worker job with repo for isPersonStop, got %+v", psPoll.Jobs)
		}
		psJob := psPoll.Jobs[0]
		must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64", Free: 0,
			Running: []RunnerRunningRef{{Job: leadTalk.ID, Attempt: leadTalk.Attempt}, {Job: psJob.ID, Attempt: psJob.Attempt}},
		}))(t)
		repo.Branch(psJob.Repo.Branch, "main")
		hPS := repo.CommitWithFiles(psJob.Repo.Branch, "worker", "PS", github.CommitFile{
			SHA: "hps", Filename: "ps.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
		})
		psPR := must(e.RunnerPullRequest(ctx, ra, psJob.ID, RunnerPullRequestInput{
			Attempt: psJob.Attempt, Branch: psJob.Repo.Branch, Head: hPS, Title: "Person stopped", Body: "Done",
		}))(t)
		repo.EditPull(psPR.Number, "Person stopped", "Done", false)
		e.ok(e.RunnerEnd(ctx, ra, psJob.ID, RunnerEndInput{Attempt: psJob.Attempt, Outcome: "done"}))
		must(e.ReviewIssue(ctx, e.owner, isPersonStop.ID, ReviewInput{Verdict: "ok"}))(t)
		passAutoMergeCI(t, e, repo, hPS)
		must(e.StopAgent(ctx, e.owner, isPersonStop.Key))(t)
		_, psMergeErr := e.MergeIssuePullRequest(ctx, leadActor, isPersonStop.ID)
		e.refused(psMergeErr, "wrong_state")
		if !strings.Contains(psMergeErr.Error(), "stopped or waiting for approval") {
			t.Fatalf("expected person-stop refusal, got %q", psMergeErr.Error())
		}
		e.ok(e.RunnerEnd(ctx, ra, leadTalk.ID, RunnerEndInput{Attempt: leadTalk.Attempt, Outcome: "done"}))

		// Move issue to Done via git read, then verify push/PR calls for the merged branch are refused.
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		// Reopen momentarily to test RunnerGitToken / RunnerPullRequest refusal while PR is merged.
		e.sql(`UPDATE issues SET status_id = ?, resolved_at = NULL WHERE id = ?`, reviewStatus, isHold.ID)
		corrJobID := storeID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, pr_number, head_sha, handed_at, created_at)
			SELECT ?, agent_id, issue_id, project_id, runner_id, program, 'ci', 'running', 1, '', repo_id, branch, pr_number, head_sha, ?, ? FROM agent_jobs WHERE id = ?`,
			corrJobID, fake.Now().UnixMilli(), fake.Now().UnixMilli(), wJob.ID)
		e.refused(skip(e.RunnerGitToken(ctx, ra, corrJobID, RunnerGitTokenInput{Attempt: 1, For: "push"})), codeBranchMerged)
		e.refused(skip(e.RunnerPullRequest(ctx, ra, corrJobID, RunnerPullRequestInput{
			Attempt: 1, Branch: wJob.Repo.Branch, Head: h1, Title: "Retry", Body: "Body",
		})), codeBranchMerged)

		// 2. Issue resolved (Done) and job canceled: read token stays allowed to refresh origin/<default>,
		// push token is refused, failed first delivery rolls back the event, and retry wakes parent agent ONCE.
		e.sql(`UPDATE issues SET status_id = ?, resolved_at = ? WHERE id = ?`, doneStatus, fake.Now().UnixMilli(), isHold.ID)
		e.sql(`UPDATE agent_jobs SET state = 'canceled', detail = 'The issue was resolved' WHERE id = ?`, corrJobID)
		if tok := must(e.RunnerGitToken(ctx, ra, corrJobID, RunnerGitTokenInput{Attempt: 1, For: "read"}))(t); tok.Token == "" {
			t.Fatal("expected read token for job canceled after issue resolved")
		}
		e.refused(skip(e.RunnerGitToken(ctx, ra, corrJobID, RunnerGitTokenInput{Attempt: 1, For: "push"})), codeStopped)
		var corrJob AgentJob
		e.ok(e.DB.Q().Get(ctx, &corrJob, jobSelect+`WHERE j.id = ?`, corrJobID))
		if err := e.notifyUnpushedAfterMergeWith(ctx, corrJob, 2, []string{"a.go", "b.go"}, 3, true, func(*store.Q) error {
			return errors.New("delivery boom")
		}); err == nil {
			t.Fatal("expected injected delivery error")
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.unpushed_after_merge'`, isHold.ID); n != 0 {
			t.Fatalf("expected failed delivery to roll back event, got %d", n)
		}
		var unpushed int64 = 2
		endReq := RunnerEndInput{
			Attempt: 1, Outcome: "failed", Detail: "pull request for this branch was already merged",
			UnpushedCommits: &unpushed, UnpushedAfterMerge: true,
			UnpushedFiles: []string{"a.go", "b.go"}, UnpushedFilesMore: 3,
		}
		e.refused(e.RunnerEnd(ctx, ra, corrJobID, endReq), codeStopped)
		// Duplicate report after restart sends nothing more.
		e.refused(e.RunnerEnd(ctx, ra, corrJobID, endReq), codeStopped)
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.unpushed_after_merge'`, isHold.ID); n != 1 {
			t.Fatalf("expected 1 agent.unpushed_after_merge event, got %d", n)
		}
		var body string
		e.ok(e.DB.Q().Get(ctx, &body, `SELECT inp.body FROM agent_job_inputs inp
			JOIN agent_jobs j ON j.id = inp.job_id
			WHERE j.agent_id = ? AND inp.kind = ? ORDER BY inp.created_at DESC LIMIT 1`, lead.AgentID, jobReasonLeadStuck))
		for _, want := range []string{isHold.Key, "2 unpushed commits", "a.go", "b.go", "and 3 more", "UNTRUSTED EXTERNAL DATA"} {
			if !strings.Contains(body, want) {
				t.Fatalf("lead message missing %q: %s", want, body)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs inp JOIN agent_jobs j ON j.id = inp.job_id WHERE j.agent_id = ? AND inp.kind = ? AND inp.body LIKE ?`,
			lead.AgentID, jobReasonLeadStuck, "%"+isHold.Key+"%"); n != 1 {
			t.Fatalf("expected exactly 1 lead_stuck input for %s, got %d", isHold.Key, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, isHold.ID); n != 0 {
			t.Fatalf("expected no agent.job_failed alongside unpushed_after_merge, got %d", n)
		}

		// Drain the lead_stuck talk job before checking the solo and closed cases.
		leadWake := handoffOneJob(t, e, ra, "inst-1")
		if leadWake.Repo != nil || leadWake.Reason != jobReasonLeadStuck {
			t.Fatalf("expected lead_stuck talk job, got %+v", leadWake)
		}
		lwIn := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64", Free: 0,
			Running: []RunnerRunningRef{{Job: leadWake.ID, Attempt: leadWake.Attempt}},
		}))(t)
		for _, g := range lwIn.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		e.ok(e.RunnerEnd(ctx, ra, leadWake.ID, RunnerEndInput{Attempt: leadWake.Attempt, Outcome: "done"}))

		// Reopened issue whose merged branch was not deleted gets -2 and can push + open a PR.
		e.sql(`UPDATE issues SET status_id = ?, resolved_at = NULL, agent_state = NULL WHERE id = ?`, reviewStatus, isHold.ID)
		reopenJobID := storeID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			SELECT ?, agent_id, issue_id, project_id, runner_id, program, 'assigned', 'queued', 0, '', ? FROM agent_jobs WHERE id = ?`,
			reopenJobID, fake.Now().UnixMilli(), wJob.ID)
		reopenJob := handoffOneJob(t, e, ra, "inst-1")
		if reopenJob.Repo == nil || reopenJob.Repo.Branch != wJob.Repo.Branch+"-2" || !reopenJob.Repo.ExpectNewBranch {
			t.Fatalf("expected merged non-deleted branch to switch to %s-2 (ExpectNewBranch=true), got %+v", wJob.Repo.Branch, reopenJob.Repo)
		}
		repo.Branch(reopenJob.Repo.Branch, "main")
		hReopen := repo.Commit(reopenJob.Repo.Branch, "worker", "Follow-up after merge")
		if tok := must(e.RunnerGitToken(ctx, ra, reopenJob.ID, RunnerGitTokenInput{Attempt: reopenJob.Attempt, For: "push"}))(t); tok.Token == "" {
			t.Fatal("expected push token to succeed on -2 branch")
		}
		must(e.RunnerPullRequest(ctx, ra, reopenJob.ID, RunnerPullRequestInput{
			Attempt: reopenJob.Attempt, Branch: reopenJob.Repo.Branch, Head: hReopen, Title: "Follow-up", Body: "Body",
		}))(t)
		e.ok(e.RunnerEnd(ctx, ra, reopenJob.ID, RunnerEndInput{Attempt: reopenJob.Attempt, Outcome: "done"}))

		// 3. No parent agent above (solo agent): notifies responsibleFor person ONCE with NO email,
		// and does not emit agent.job_failed when branchGone happened before ReadGitRepos.
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		e.sql(`UPDATE users SET email_verified_at = 1 WHERE id = ?`, e.owner.UserID)
		must(e.SetNotificationSettings(ctx, e.owner, NotificationSettingsInput{Email: ptr(true)}))(t)
		var runnerID string
		e.ok(e.DB.Q().Get(ctx, &runnerID, `SELECT runner_id FROM agent_jobs WHERE id = ?`, wJob.ID))
		solo := e.runnerAgent(e.owner, "Solo")
		e.sql(`INSERT INTO agent_setups (agent_id, runner_id, program, enabled) VALUES (?, ?, 'codex', TRUE)`, solo.UserID, runnerID)
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, solo.UserID, "member"))(t)
		isSolo := e.issue("Solo PR", IssueInput{AssigneeID: &solo.UserID})
		soloJob := handoffOneJob(t, e, ra, "inst-1")
		repo.Branch(soloJob.Repo.Branch, "main")
		hSolo := repo.Commit(soloJob.Repo.Branch, "solo", "Solo")
		must(e.RunnerPullRequest(ctx, ra, soloJob.ID, RunnerPullRequestInput{
			Attempt: soloJob.Attempt, Branch: soloJob.Repo.Branch, Head: hSolo, Title: "Solo", Body: "Body",
		}))(t)
		var one int64 = 1
		soloEnd := RunnerEndInput{
			Attempt: soloJob.Attempt, Outcome: "failed", Detail: "remote branch moved: remote branch was removed",
			UnpushedCommits: &one, UnpushedAfterMerge: true, UnpushedFiles: []string{"solo.go"},
		}
		e.ok(e.RunnerEnd(ctx, ra, soloJob.ID, soloEnd))
		e.ok(e.RunnerEnd(ctx, ra, soloJob.ID, soloEnd))
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'agent.unpushed_after_merge' AND n.user_id = ?`,
			isSolo.ID, e.owner.UserID); n != 1 {
			t.Fatalf("expected 1 inbox notification for owner, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'agent.unpushed_after_merge' AND n.mail_waits = TRUE`, isSolo.ID); n != 0 {
			t.Fatalf("expected agent.unpushed_after_merge to send no mail, got mail_waits=true count=%d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notification_mails WHERE user_id = ? AND subject_id = ?`, e.owner.UserID, isSolo.ID); n != 0 {
			t.Fatalf("expected no notification_mails entry for agent.unpushed_after_merge, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, isSolo.ID); n != 0 {
			t.Fatalf("expected no duplicate agent.job_failed on unpushed_after_merge, got %d", n)
		}

		// 4. Rejects more than 10 unpushed files.
		tooMany := make([]string, 11)
		for i := range tooMany {
			tooMany[i] = "f.go"
		}
		e.refused(e.RunnerEnd(ctx, ra, soloJob.ID, RunnerEndInput{
			Attempt: soloJob.Attempt, Outcome: "failed", UnpushedCommits: &one, UnpushedFiles: tooMany,
		}), "invalid")

		// 5. Closed-without-merge PR does not send agent.unpushed_after_merge, and unrelated canceled jobs get no read token.
		isClosed := e.issue("Closed PR", IssueInput{AssigneeID: &worker.AgentID})
		cJob := handoffOneJob(t, e, ra, "inst-1")
		repo.Branch(cJob.Repo.Branch, "main")
		hClosed := repo.Commit(cJob.Repo.Branch, "worker", "Closed")
		cPR := must(e.RunnerPullRequest(ctx, ra, cJob.ID, RunnerPullRequestInput{
			Attempt: cJob.Attempt, Branch: cJob.Repo.Branch, Head: hClosed, Title: "Closed", Body: "Body",
		}))(t)
		e.sql(`UPDATE git_changes SET state = 'closed' WHERE number = ?`, cPR.Number)
		e.ok(e.RunnerEnd(ctx, ra, cJob.ID, RunnerEndInput{
			Attempt: cJob.Attempt, Outcome: "failed", UnpushedCommits: &one, UnpushedAfterMerge: true, UnpushedFiles: []string{"closed.go"},
		}))
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.unpushed_after_merge'`, isClosed.ID); n != 0 {
			t.Fatalf("expected no unpushed_after_merge event for closed-without-merge PR, got %d", n)
		}
		e.sql(`UPDATE agent_jobs SET state = 'canceled', detail = 'Access or setup changed' WHERE id = ?`, cJob.ID)
		e.refused(skip(e.RunnerGitToken(ctx, ra, cJob.ID, RunnerGitTokenInput{Attempt: cJob.Attempt, For: "read"})), codeStopped)
	})
}

func storeID() string { return store.NewID() }

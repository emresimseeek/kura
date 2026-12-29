package service

import (
	"net/http"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func setupAutoMergeWorld(t *testing.T, e *env) (fake *githubtest.Fake, runner Runner, ra RunnerActor, lead, worker TeamNode, accID, repoID, prLinkID string, repo *githubtest.Repo, app *githubtest.App) {
	t.Helper()
	ctx := t.Context()
	fake = githubtest.New()
	e.HTTP = fake.Client()
	e.clock = fake.Now
	e.pollTimeout = time.Millisecond

	code := must(e.CreateRunnerCode(ctx, e.owner))(t)
	paired := must(e.PairRunner(ctx, PairRunnerInput{
		Code: code.Code, Name: "Box", Platform: "linux/amd64", Version: "2.2.0",
	}, "192.0.2.1"))(t)
	ra = must(e.RunnerActor(ctx, paired.Token, "192.0.2.1"))(t)
	runner = paired.Runner
	must(e.PollRunner(ctx, ra, RunnerPollInput{
		Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64",
		Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
		Free:     0,
	}))(t)

	repo = fake.NewRepo("nova-works/rocket", true)
	app = fake.NewApp("nova-works")
	instID := app.Install(repo)
	accID, repoID, prLinkID = e.connected(app, instID, repo)

	first := must(e.CreateQuickTeamAgent(ctx, e.owner, e.p.ID, QuickTeamAgentInput{Program: "codex", Name: ptr("Lead")}))(t)
	second := must(e.CreateQuickTeamAgent(ctx, e.owner, e.p.ID, QuickTeamAgentInput{Program: "codex", Name: ptr("Worker")}))(t)
	lead, worker = first.Node, second.Node
	return fake, runner, ra, lead, worker, accID, repoID, prLinkID, repo, app
}

func passAutoMergeCI(t *testing.T, e *env, repo *githubtest.Repo, sha string) {
	t.Helper()
	suite := repo.AddCheckSuite(sha, "completed", "success")
	repo.AddCheckRun(suite, "ci", "completed", "success", "")
	repo.Build(sha, "SUCCESS")
	e.sql(`UPDATE git_repos SET next_read_at = 0`)
	e.ok(e.ReadGitRepos(t.Context()))
}

func failAutoMergeCI(t *testing.T, e *env, repo *githubtest.Repo, sha string) {
	t.Helper()
	suite := repo.AddCheckSuite(sha, "completed", "failure")
	repo.AddCheckRun(suite, "ci", "completed", "failure", "")
	repo.Build(sha, "FAILURE")
	e.sql(`UPDATE git_repos SET next_read_at = 0`)
	e.ok(e.ReadGitRepos(t.Context()))
}

func handoffOneJob(t *testing.T, e *env, ra RunnerActor, instance string) RunnerJob {
	t.Helper()
	polled := must(e.PollRunner(t.Context(), ra, RunnerPollInput{
		Instance: instance, Version: "2.2.0", Platform: "linux/amd64",
		Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
		Free:     1,
	}))(t)
	if len(polled.Jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(polled.Jobs))
	}
	return polled.Jobs[0]
}

func actorForJob(t *testing.T, e *env, agentID, jobID string) Actor {
	t.Helper()
	var keyID string
	e.ok(e.DB.Q().Get(t.Context(), &keyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, jobID))
	return Actor{UserID: agentID, Kind: "agent", KeyID: keyID, JobID: jobID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
}

func TestTeamAutoMergeEndToEnd(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		_, _, ra, lead, worker, _, _, prLinkID, repo, _ := setupAutoMergeWorld(t, e)
		doneStatus := e.p.status("Done")
		reviewStatus := e.p.status("In Review")

		// Setting up the team enabled auto-merge, full rights, reviewer=lead, and filled empty merged_status_id.
		proj := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if proj.AgentsMerge != mergeAuto || proj.AgentsRights != rightsFull || deref(proj.AgentsReviewerID) != lead.AgentID {
			t.Fatalf("unexpected project defaults: merge=%s rights=%s reviewer=%s", proj.AgentsMerge, proj.AgentsRights, deref(proj.AgentsReviewerID))
		}
		var mergedStatus *string
		e.ok(e.DB.Q().Get(ctx, &mergedStatus, `SELECT merged_status_id FROM project_repos WHERE id = ?`, prLinkID))
		if deref(mergedStatus) != doneStatus {
			t.Fatalf("expected merged_status_id=%s, got %q", doneStatus, deref(mergedStatus))
		}

		// Lead hands an issue out to the worker before work begins.
		is := e.issue("End to end merge", IssueInput{AssigneeID: &lead.AgentID})
		leadJob := handoffOneJob(t, e, ra, "inst-1")
		leadActor := actorForJob(t, e, lead.AgentID, leadJob.ID)
		must(e.UpdateIssue(ctx, leadActor, is.ID, IssueInput{AssigneeID: &worker.AgentID}))(t)
		e.ok(e.RunnerEnd(ctx, ra, leadJob.ID, RunnerEndInput{Attempt: leadJob.Attempt, Outcome: "done"}))

		// Worker builds and opens a pull request.
		workerJob := handoffOneJob(t, e, ra, "inst-1")
		repo.Branch(workerJob.Repo.Branch, "main")
		head := repo.CommitWithFiles(workerJob.Repo.Branch, "worker", "Implement feature", github.CommitFile{
			SHA: "f1", Filename: "feature.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package main",
		})
		pr := must(e.RunnerPullRequest(ctx, ra, workerJob.ID, RunnerPullRequestInput{
			Attempt: workerJob.Attempt, Branch: workerJob.Repo.Branch, Head: head, Title: "Implement feature", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, ra, workerJob.ID, RunnerEndInput{Attempt: workerJob.Attempt, Outcome: "done"}))

		// Green CI moves issue to review and queues the lead as reviewer.
		passAutoMergeCI(t, e, repo, head)
		if e.load(is.ID).StatusID != reviewStatus {
			t.Fatalf("expected issue in review after green CI")
		}
		if repo.MergedMethod(pr.Number) != "" {
			t.Fatal("must not merge before reviewer approves")
		}

		// Lead reviews ok; next git read merges automatically and finishes the issue without a person.
		revJob := handoffOneJob(t, e, ra, "inst-1")
		revActor := actorForJob(t, e, lead.AgentID, revJob.ID)
		must(e.ReviewIssue(ctx, revActor, is.ID, ReviewInput{Verdict: "ok"}))(t)
		e.ok(e.RunnerEnd(ctx, ra, revJob.ID, RunnerEndInput{Attempt: revJob.Attempt, Outcome: "done"}))
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		if repo.MergedMethod(pr.Number) == "" {
			t.Fatal("expected pull request to be auto-merged after reviewer ok and green CI")
		}
		final := e.load(is.ID)
		if final.StatusID != doneStatus || final.ResolvedAt == nil {
			t.Fatalf("expected issue finished in Done status after merge, status=%s resolved=%v", final.StatusID, final.ResolvedAt)
		}
	})
}

func TestRepoPreviewAndConnectDefaultMergedStatus(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, _, _, _, accID, _, _, _, app := setupAutoMergeWorld(t, e)
		doneStatus := e.p.status("Done")

		// Existing connection with an explicit merged status keeps its status when team defaults apply.
		pKeep := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Keep")}))(t)
		var keepInProgress string
		for _, st := range pKeep.Statuses {
			if st.Name == "In Progress" {
				keepInProgress = st.ID
				break
			}
		}
		repoKeep := fake.NewRepo("nova-works/keep", true)
		app.Install(repoKeep)
		keepLink := must(e.ConnectProjectRepo(ctx, e.owner, pKeep.ID, ProjectRepoInput{
			AccountID: accID, ExternalID: repoKeep.ID(), MergedStatusID: &keepInProgress,
		}))(t)
		must(e.CreateQuickTeamAgent(ctx, e.owner, pKeep.ID, QuickTeamAgentInput{Program: "codex"}))(t)
		must(e.CreateQuickTeamAgent(ctx, e.owner, pKeep.ID, QuickTeamAgentInput{Program: "codex"}))(t)
		var gotKeep *string
		e.ok(e.DB.Q().Get(ctx, &gotKeep, `SELECT merged_status_id FROM project_repos WHERE id = ?`, keepLink.ID))
		if deref(gotKeep) != keepInProgress {
			t.Fatalf("existing merged_status_id must stay %s, got %q", keepInProgress, deref(gotKeep))
		}

		// Later connection on a new project with automated team merging offers and defaults Done.
		repoLater := fake.NewRepo("nova-works/later", true)
		app.Install(repoLater)
		preview := must(e.PreviewProjectRepo(ctx, e.owner, e.p.ID, ProjectRepoInput{
			AccountID: accID, ExternalID: repoLater.ID(),
		}))(t)
		if deref(preview.MergedStatusID) != doneStatus {
			t.Fatalf("expected preview merged_status_id=%s, got %q", doneStatus, deref(preview.MergedStatusID))
		}
		connectedLater := must(e.ConnectProjectRepo(ctx, e.owner, e.p.ID, ProjectRepoInput{
			AccountID: accID, ExternalID: repoLater.ID(),
		}))(t)
		if deref(connectedLater.MergedStatusID) != doneStatus {
			t.Fatalf("expected connected merged_status_id=%s, got %q", doneStatus, deref(connectedLater.MergedStatusID))
		}

		// Explicit empty string still leaves merged_status_id null.
		repoLeave := fake.NewRepo("nova-works/leave", true)
		app.Install(repoLeave)
		connectedLeave := must(e.ConnectProjectRepo(ctx, e.owner, e.p.ID, ProjectRepoInput{
			AccountID: accID, ExternalID: repoLeave.ID(), MergedStatusID: ptr(""),
		}))(t)
		if connectedLeave.MergedStatusID != nil {
			t.Fatalf("explicit empty merged_status_id must stay null, got %q", *connectedLeave.MergedStatusID)
		}
	})
}

func TestLegacyDatabaseBeforeAutoMerge(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/legacy", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		accID, _, _ := e.connected(app, instID, repo)

		// Legacy project with person keeps person/pull_request and null merged_status_id even after team setup.
		pLegacy := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("LegacyPerson")}))(t)
		e.sql(`UPDATE projects SET agents_merge_reviewed = FALSE WHERE id = ?`, pLegacy.ID)
		repo2 := fake.NewRepo("nova-works/legacy-person", true)
		app.Install(repo2)
		link := must(e.ConnectProjectRepo(ctx, e.owner, pLegacy.ID, ProjectRepoInput{
			AccountID: accID, ExternalID: repo2.ID(),
		}))(t)
		if link.MergedStatusID != nil {
			t.Fatalf("legacy project repo must keep null merged_status_id, got %q", *link.MergedStatusID)
		}
		must(e.CreateQuickTeamAgent(ctx, e.owner, pLegacy.ID, QuickTeamAgentInput{Program: "codex"}))(t)
		second := must(e.CreateQuickTeamAgent(ctx, e.owner, pLegacy.ID, QuickTeamAgentInput{Program: "codex"}))(t)
		detail := must(e.Project(ctx, e.owner, pLegacy.ID))(t)
		if detail.AgentsMerge != mergePerson || detail.AgentsRights != rightsPullRequest {
			t.Fatalf("legacy person project must keep person/pull_request after team setup, got %s/%s", detail.AgentsMerge, detail.AgentsRights)
		}
		if len(second.NeedsManager) != 0 {
			t.Fatalf("legacy project must not ask manager for merge/rights, got %v", second.NeedsManager)
		}
		var gotMerged *string
		e.ok(e.DB.Q().Get(ctx, &gotMerged, `SELECT merged_status_id FROM project_repos WHERE id = ?`, link.ID))
		if gotMerged != nil {
			t.Fatalf("legacy repo merged_status_id must stay null after team setup, got %q", *gotMerged)
		}
	})
}

func TestAutoMergeBlockedConditions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		_, _, ra, _, worker, _, _, _, repo, _ := setupAutoMergeWorld(t, e)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsFollow: ptr(followNever)}))(t)

		openPR := func(title string) (IssueDetail, int64, string, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &worker.AgentID})
			rj := handoffOneJob(t, e, ra, "inst-1")
			repo.Branch(rj.Repo.Branch, "main")
			head := repo.CommitWithFiles(rj.Repo.Branch, "worker", title, github.CommitFile{
				SHA: store.NewID(), Filename: title + ".go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+x",
			})
			pr := must(e.RunnerPullRequest(ctx, ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: title, Body: "",
			}))(t)
			e.ok(e.RunnerEnd(ctx, ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, pr.Number, rj.Repo.Branch, head
		}

		// Red CI: stays unmerged even after reviewer ok.
		inReview := e.p.status("In Review")
		isRed, prRed, _, hRed := openPR("redci")
		must(e.UpdateIssue(ctx, e.owner, isRed.ID, IssueInput{StatusID: &inReview}))(t)
		must(e.ReviewIssue(ctx, e.owner, isRed.ID, ReviewInput{Verdict: "ok"}))(t)
		failAutoMergeCI(t, e, repo, hRed)
		if repo.MergedMethod(prRed) != "" {
			t.Fatal("must not auto-merge with red CI")
		}
		// Drain the CI wake job so subsequent handoffOneJob calls pick up the next issue's job.
		redJob := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, redJob.ID, RunnerEndInput{Attempt: redJob.Attempt, Outcome: "done"}))

		// Open question: stays unmerged even with reviewer ok and green CI.
		isQ, prQ, _, hQ := openPR("openq")
		must(e.UpdateIssue(ctx, e.owner, isQ.ID, IssueInput{StatusID: &inReview}))(t)
		must(e.ReviewIssue(ctx, e.owner, isQ.ID, ReviewInput{Verdict: "ok"}))(t)
		workerActor := Actor{UserID: worker.AgentID, Kind: "agent", KeyID: "k-q", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.AskQuestion(ctx, workerActor, isQ.ID, QuestionInput{Body: "Wait for answer?", Options: []string{"Yes", "No"}}))(t)
		passAutoMergeCI(t, e, repo, hQ)
		if repo.MergedMethod(prQ) != "" {
			t.Fatal("must not auto-merge with open question")
		}
	})
}

func TestAutoMergeOKAfterBaseMerge(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, accID, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsFollow: ptr(followNever)}))(t)

		approvedPR := func(title string) (IssueDetail, int64, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &worker.AgentID})
			rj := handoffOneJob(t, e, ra, "inst-1")
			repo.Branch(rj.Repo.Branch, "main")
			h1 := repo.CommitWithFiles(rj.Repo.Branch, "worker", title, github.CommitFile{
				SHA: "w-" + title, Filename: title + ".go", Status: "modified", Additions: 1, Deletions: 1, Changes: 2, Patch: "@@ -1 +1 @@\n-a\n+b",
			})
			pr := must(e.RunnerPullRequest(ctx, ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: title, Body: "",
			}))(t)
			e.ok(e.RunnerEnd(ctx, ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			passAutoMergeCI(t, e, repo, h1)
			revJob := handoffOneJob(t, e, ra, "inst-1")
			must(e.ReviewIssue(ctx, actorForJob(t, e, lead.AgentID, revJob.ID), is.ID, ReviewInput{Verdict: "ok"}))(t)
			e.ok(e.RunnerEnd(ctx, ra, revJob.ID, RunnerEndInput{Attempt: revJob.Attempt, Outcome: "done"}))
			return is, pr.Number, rj.Repo.Branch
		}
		recordPush := func(isID string, prNum int64, sha string) {
			e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
				VALUES (?, ?, ?, ?, ?, NULL, ?)`, isID, repoID, prNum, sha, worker.AgentID, fake.Now().UnixMilli())
		}
		reviewJobs := func(isID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, isID)
		}

		// Clean base merge + green CI -> merges without a new review.
		isClean, prClean, brClean := approvedPR("clean")
		mainFile := github.CommitFile{SHA: "m1", Filename: "main.go", Status: "modified", Additions: 1, Deletions: 1, Changes: 2, Patch: "@@ -1 +1 @@\n-x\n+y"}
		repo.CommitWithFiles("main", "alice", "Advance main", mainFile)
		mClean := repo.MergeBranch(brClean, "main", "worker", "Merge main")
		repo.SetPullHead(prClean, mClean)
		recordPush(isClean.ID, prClean, mClean)
		passAutoMergeCI(t, e, repo, mClean)
		if repo.MergedMethod(prClean) == "" {
			t.Fatal("expected clean base merge with green CI to auto-merge after ok")
		}
		if reviewJobs(isClean.ID) != 1 {
			t.Fatalf("clean base merge must not open a second review, got %d", reviewJobs(isClean.ID))
		}

		// Clean base merge + red CI -> not merged.
		isRed, prRed, brRed := approvedPR("redmerge")
		repo.CommitWithFiles("main", "alice", "Advance main red", mainFile)
		mRed := repo.MergeBranch(brRed, "main", "worker", "Merge main")
		repo.SetPullHead(prRed, mRed)
		recordPush(isRed.ID, prRed, mRed)
		failAutoMergeCI(t, e, repo, mRed)
		if repo.MergedMethod(prRed) != "" {
			t.Fatal("clean base merge with red CI must not auto-merge")
		}
		redCIJob := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, redCIJob.ID, RunnerEndInput{Attempt: redCIJob.Attempt, Outcome: "done"}))

		// Conflict resolved to base version (same blob SHA) -> not merged, new review opened.
		isConf, prConf, brConf := approvedPR("confmerge")
		repo.CommitWithFiles("main", "alice", "Base conflict edit", mainFile)
		resolved := mainFile
		resolved.Patch = "@@ -1 +1 @@\n-b\n+y"
		mConf := repo.MergeBranch(brConf, "main", "worker", "Merge main conflict", resolved)
		repo.SetPullHead(prConf, mConf)
		recordPush(isConf.ID, prConf, mConf)
		passAutoMergeCI(t, e, repo, mConf)
		if repo.MergedMethod(prConf) != "" || reviewJobs(isConf.ID) != 2 {
			t.Fatalf("conflict-resolved merge must not auto-merge and must open a new review (merged=%q reviews=%d)", repo.MergedMethod(prConf), reviewJobs(isConf.ID))
		}
		rjConf := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, rjConf.ID, RunnerEndInput{Attempt: rjConf.Attempt, Outcome: "done"}))

		// New commit of work -> not merged, new review opened.
		isNew, prNew, brNew := approvedPR("newwork")
		hNew := repo.CommitWithFiles(brNew, "worker", "Extra change", github.CommitFile{
			SHA: "nw1", Filename: "newwork.go", Status: "modified", Additions: 1, Deletions: 1, Changes: 2, Patch: "@@ -1 +1 @@\n-b\n+c",
		})
		repo.SetPullHead(prNew, hNew)
		recordPush(isNew.ID, prNew, hNew)
		passAutoMergeCI(t, e, repo, hNew)
		if repo.MergedMethod(prNew) != "" || reviewJobs(isNew.ID) != 2 {
			t.Fatalf("new commit after ok must not auto-merge and must open a new review (merged=%q reviews=%d)", repo.MergedMethod(prNew), reviewJobs(isNew.ID))
		}
		rjNew := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, rjNew.ID, RunnerEndInput{Attempt: rjNew.Attempt, Outcome: "done"}))

		// Unreadable history (500 on commit lookup) -> not merged, new review opened.
		isErr, prErr, brErr := approvedPR("unreadable")
		repo.CommitWithFiles("main", "alice", "Advance main unreadable", mainFile)
		mErr := repo.MergeBranch(brErr, "main", "worker", "Merge main")
		repo.SetPullHead(prErr, mErr)
		recordPush(isErr.ID, prErr, mErr)
		baseClient := fake.Client()
		e.HTTP = &http.Client{Transport: failPathTransport{base: baseClient.Transport, sub: "/commits/" + mErr, suffix: true, status: http.StatusInternalServerError}}
		e.dropGitClient(accID)
		passAutoMergeCI(t, e, repo, mErr)
		e.HTTP = baseClient
		e.dropGitClient(accID)
		if repo.MergedMethod(prErr) != "" || reviewJobs(isErr.ID) != 2 {
			t.Fatalf("unreadable history must not auto-merge and must open a new review (merged=%q reviews=%d)", repo.MergedMethod(prErr), reviewJobs(isErr.ID))
		}
	})
}

func TestMergedPullWaitsAndRefusalEvent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		_, _, _, _, worker, _, _, _, repo, _ := setupAutoMergeWorld(t, e)
		doneStatus := e.p.status("Done")
		inReview := e.p.status("In Review")

		// Second open pull request keeps the issue open; merging the last one finishes it.
		isTwo := e.issue("Two PRs", IssueInput{})
		pr1 := repo.Open(githubtest.Pull{Title: isTwo.Key + " First", Branch: "one"})
		pr2 := repo.Open(githubtest.Pull{Title: isTwo.Key + " Second", Branch: "two"})
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		repo.Merge(pr1, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(isTwo.ID).ResolvedAt != nil {
			t.Fatal("second open pull request must keep issue open")
		}
		repo.Merge(pr2, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(isTwo.ID).StatusID != doneStatus || e.load(isTwo.ID).ResolvedAt == nil {
			t.Fatal("closing the last open pull request must finish the issue")
		}

		// Open question keeps the issue open after merge; answering it lets the next read finish the issue.
		isQ := e.issue("Question open", IssueInput{AssigneeID: &worker.AgentID})
		workerActor := Actor{UserID: worker.AgentID, Kind: "agent", KeyID: "k-worker-q", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		q := must(e.AskQuestion(ctx, workerActor, isQ.ID, QuestionInput{Body: "Finish after answer?", Options: []string{"Yes", "No"}}))(t)
		prQ := repo.Open(githubtest.Pull{Title: isQ.Key + " Work", Branch: "with-q"})
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		repo.Merge(prQ, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(isQ.ID).ResolvedAt != nil {
			t.Fatal("open question must keep issue open after merge")
		}
		must(e.AnswerQuestion(ctx, e.owner, q.ID, "Yes"))(t)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(isQ.ID).StatusID != doneStatus || e.load(isQ.ID).ResolvedAt == nil {
			t.Fatal("answering the last open question must let the merged pull request finish the issue")
		}

		// Refused merged move records issue.merge_refused (field=move) once with the reason.
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		e.sql(`UPDATE users SET email_verified_at = 1 WHERE id = ?`, e.owner.UserID)
		must(e.SetNotificationSettings(ctx, e.owner, NotificationSettingsInput{Email: ptr(true)}))(t)
		mia := e.join("Mia", "member")
		isRef := e.issue("Refused move", IssueInput{StatusID: &inReview})
		e.sql(`INSERT INTO watchers (id, user_id, issue_id, created_at) VALUES (?, ?, ?, ?)`, store.NewID(), mia.UserID, isRef.ID, store.Now())
		beforeAssigned := must(e.Notifications(ctx, e.owner, NotificationQuery{Unread: true, Kind: []string{"assigned"}}))(t)
		must(e.SetTransitions(ctx, e.owner, e.p.ID, []TransitionInput{
			{FromStatusID: e.p.status("In Progress"), ToStatusID: doneStatus, MinRole: "admin"},
		}))(t)
		prRef := repo.Open(githubtest.Pull{Title: isRef.Key + " Refused", Branch: "refused"})
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		repo.Merge(prRef, "squash")
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if e.load(isRef.ID).ResolvedAt != nil {
			t.Fatal("refused transition must keep issue open")
		}
		if e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused' AND field = 'move'`, isRef.ID) != 1 {
			t.Fatal("expected one issue.merge_refused event with field=move on the issue")
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.merge_refused' AND ev.field = 'move' AND n.user_id = ?`, isRef.ID, e.owner.UserID); n != 1 {
			t.Fatalf("expected 1 move merge_refused notification for manager, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.merge_refused' AND n.user_id = ?`, isRef.ID, mia.UserID); n != 0 {
			t.Fatalf("expected 0 merge_refused notifications for non-manager watcher, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.merge_refused' AND n.mail_waits = TRUE`, isRef.ID); n != 0 {
			t.Fatalf("expected move issue.merge_refused to send no mail, got mail_waits=true count=%d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notification_mails WHERE user_id = ? AND subject_id = ?`, e.owner.UserID, isRef.ID); n != 0 {
			t.Fatalf("expected no notification_mails entry for move issue.merge_refused, got %d", n)
		}
		afterMove := must(e.Notifications(ctx, e.owner, NotificationQuery{Unread: true, Kind: []string{"assigned"}}))(t)
		if len(afterMove.Items) != len(beforeAssigned.Items)+1 || afterMove.Items[0].Event.Kind != "issue.merge_refused" ||
			afterMove.Items[0].Event.Field != "move" || deref(afterMove.Items[0].Event.IssueID) != isRef.ID {
			t.Fatalf("expected new unread assigned move merge_refused item, before=%d after=%+v", len(beforeAssigned.Items), afterMove)
		}
		afterAll := must(e.Notifications(ctx, e.owner, NotificationQuery{Unread: true}))(t)
		if afterAll.Unread != len(afterAll.Items) || afterAll.UnreadByWorkspace[e.ws.ID] != afterAll.Unread {
			t.Fatalf("expected matching unread counts for manager inbox, got %+v", afterAll)
		}
		// Recording field=merge while field=move is unread keeps both entries in the inbox.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			managers, err := projectManagers(ctx, q, e.p.WorkspaceID, e.p.ID)
			if err != nil {
				return err
			}
			ev := issueEvent(e.p.Project, isRef.ID, "issue.merge_refused").changed("merge", optional("deadbeef"), optional("Blocked by checks"))
			ev.Tell = managers
			return e.record(ctx, q, systemActor, ev)
		}))
		afterBoth := must(e.Notifications(ctx, e.owner, NotificationQuery{Unread: true, Kind: []string{"assigned"}}))(t)
		if len(afterBoth.Items) != len(beforeAssigned.Items)+2 || afterBoth.Items[0].Event.Field != "merge" || afterBoth.Items[1].Event.Field != "move" {
			t.Fatalf("expected distinct unread merge and move issue.merge_refused notifications, got %+v", afterBoth.Items)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.merge_refused' AND n.mail_waits = TRUE`, isRef.ID); n != 0 {
			t.Fatalf("expected issue.merge_refused to send no mail, got mail_waits=true count=%d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notification_mails WHERE user_id = ? AND subject_id = ?`, e.owner.UserID, isRef.ID); n != 0 {
			t.Fatalf("expected no notification_mails entry for issue.merge_refused, got %d", n)
		}
	})
}

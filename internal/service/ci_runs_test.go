package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
)

func TestRunnerCIRunsDraftPRCommitRunAndSafety(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		mainRepo := fake.NewRepo("nova-works/app", false)
		toolsRepo := fake.NewRepo("nova-works/tools", false)
		otherRepo := fake.NewRepo("other-org/secret", false)
		mainRepo.LogRedirect(true)

		app := fake.NewApp("nova-works")
		instID := app.Install(mainRepo, toolsRepo, otherRepo)
		accID, mainRepoID, _ := e.connected(app, instID, mainRepo)
		e.connectRepoToProject(e.p.ID, accID, toolsRepo, e.clock().UnixMilli())
		otherProj := e.project("Other", "OTH")
		e.connectRepoToProject(otherProj.ID, accID, otherRepo, e.clock().UnixMilli())

		// Open a draft PR and attach a failing pull_request workflow run with timestamps and secrets.
		prBranch := "feat/draft-ci"
		prNum := mainRepo.Open(githubtest.Pull{
			Title:  "Draft fix",
			Branch: prBranch,
			Base:   "main",
			Draft:  true,
		})
		prHead := mainRepo.PullHead(prNum)
		t0 := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
		tStart := t0.Add(10 * time.Second)
		tStep1End := tStart.Add(20 * time.Second)
		tStep2End := tStep1End.Add(45 * time.Second)
		tEnd := tStep2End.Add(5 * time.Second)

		ghTok := "gh" + "s_" + strings.Repeat("aB12", 9)
		signedURL := "https://storage.example.test/blob?sig=secret-signature&sv=2025-01-01"
		failLog := strings.Join([]string{
			"2026-12-30T10:00:12.000Z checkout done",
			"2026-12-30T10:00:35.000Z === RUN   TestOrderLock",
			"2026-12-30T10:00:40.000Z --- FAIL: TestOrderLock (0.04s)",
			"2026-12-30T10:00:40.000Z     lock_test.go:42: deadlock connecting to 10.20.30.40:5432 and db.internal",
			"2026-12-30T10:00:40.000Z     leak token " + ghTok + " bearer eyJ" + strings.Repeat("Ab12", 6) + " url " + signedURL,
			"2026-12-30T10:00:40.000Z     v6 [fd00::1234]:8080 and 192.168.1.9",
			"2026-12-30T10:00:41.000Z FAIL",
			"2026-12-30T10:00:41.000Z ##[error]Process completed with exit code 1.",
			"2026-12-30T10:01:18.000Z cleanup done",
		}, "\n")

		suiteID := mainRepo.AddCheckSuite(prHead, "completed", "failure")
		runID := mainRepo.AddWorkflowRunFor(suiteID, 1, "CI", "pull_request", prBranch, prHead, "completed", "failure")
		mainRepo.SetWorkflowRunTimes(runID, t0, tStart)

		passJobID := mainRepo.AddWorkflowJob(runID, "lint", "completed", "success", "all good")
		mainRepo.SetWorkflowJobTimes(passJobID, t0, tStart, tStep1End)
		mainRepo.SetWorkflowJobSteps(passJobID, []github.WorkflowJobStep{
			{Number: 1, Name: "Lint", Status: "completed", Conclusion: "success", StartedAt: tStart.Format(time.RFC3339), CompletedAt: tStep1End.Format(time.RFC3339)},
		})

		failJobID := mainRepo.AddWorkflowJob(runID, "test", "completed", "failure", failLog)
		mainRepo.SetWorkflowJobTimes(failJobID, t0, tStart, tEnd)
		mainRepo.SetWorkflowJobSteps(failJobID, []github.WorkflowJobStep{
			{Number: 1, Name: "Checkout", Status: "completed", Conclusion: "success", StartedAt: tStart.Format(time.RFC3339), CompletedAt: tStep1End.Format(time.RFC3339)},
			{Number: 2, Name: "Go test", Status: "completed", Conclusion: "failure", StartedAt: tStep1End.Format(time.RFC3339), CompletedAt: tStep2End.Format(time.RFC3339)},
		})

		// Run in a second project repo and another repo outside the project.
		toolsCommit := toolsRepo.Commit("main", "alice", "Tools commit")
		toolsSuite := toolsRepo.AddCheckSuite(toolsCommit, "completed", "success")
		toolsRun := toolsRepo.AddWorkflowRunFor(toolsSuite, 2, "Tools CI", "push", "main", toolsCommit, "completed", "success")
		toolsRepo.AddWorkflowJob(toolsRun, "build", "completed", "success", "ok")

		otherCommit := otherRepo.Commit("main", "alice", "Secret commit")
		otherSuite := otherRepo.AddCheckSuite(otherCommit, "completed", "success")
		otherRun := otherRepo.AddWorkflowRunFor(otherSuite, 3, "Secret CI", "push", "main", otherCommit, "completed", "success")

		is := e.issue("Inspect CI", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &mainRepoID})
		rj := f.handoffOne("inst-ci")

		// 1. Draft pull request lookup returns jobs, timestamps, steps, and scrubbed failure log.
		res := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, PullRequest: prNum}))(t)
		if res.Repo != mainRepo.Name() || res.CommitSHA != prHead || res.PullRequest == nil || !res.PullRequest.Draft || res.PullRequest.State != "draft" {
			t.Fatalf("unexpected PR metadata: %+v", res)
		}
		if len(res.Runs) != 1 || res.RunsTotal != 1 || len(res.Runs[0].Jobs) != 2 {
			t.Fatalf("unexpected runs/jobs: %+v", res.Runs)
		}
		var gotFail *RunnerCIRunJob
		var gotPass *RunnerCIRunJob
		for i := range res.Runs[0].Jobs {
			jb := &res.Runs[0].Jobs[i]
			switch jb.Name {
			case "test":
				gotFail = jb
			case "lint":
				gotPass = jb
			}
		}
		if gotPass == nil || gotFail == nil {
			t.Fatalf("missing expected jobs: %+v", res.Runs[0].Jobs)
		}
		if gotPass.CreatedAt != t0.Format(time.RFC3339) || gotPass.StartedAt != tStart.Format(time.RFC3339) || gotPass.CompletedAt != tStep1End.Format(time.RFC3339) {
			t.Fatalf("missing job timestamps: %+v", gotPass)
		}
		if gotPass.FailureLog != "" {
			t.Fatalf("passing job must not include failure_log: %+v", gotPass)
		}
		if len(gotFail.Steps) != 2 || gotFail.Steps[1].Name != "Go test" || gotFail.Steps[1].StartedAt != tStep1End.Format(time.RFC3339) || gotFail.Steps[1].CompletedAt != tStep2End.Format(time.RFC3339) {
			t.Fatalf("unexpected failed job steps: %+v", gotFail.Steps)
		}
		for _, want := range []string{"UNTRUSTED EXTERNAL DATA", "TestOrderLock", "lock_test.go:42", "=== Failed step: Go test ==="} {
			if !strings.Contains(gotFail.FailureLog, want) {
				t.Fatalf("failure_log missing %q:\n%s", want, gotFail.FailureLog)
			}
		}
		for _, leakStr := range []string{ghTok, "secret-signature", "10.20.30.40", "192.168.1.9", "fd00::1234", "db.internal", "eyJAb12"} {
			if strings.Contains(gotFail.FailureLog, leakStr) {
				t.Fatalf("failure_log leaked %q:\n%s", leakStr, gotFail.FailureLog)
			}
		}
		if res.Notice == "" {
			t.Fatal("expected untrusted data notice")
		}

		// 2. Commit lookup (full SHA and short 7-char SHA) and run_id lookup with workflow filter.
		byFull := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Commit: prHead}))(t)
		if len(byFull.Runs) != 1 || byFull.Runs[0].ID != runID {
			t.Fatalf("commit lookup failed: %+v", byFull)
		}
		byShort := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Commit: prHead[:8]}))(t)
		if len(byShort.Runs) != 1 || byShort.Runs[0].ID != runID || byShort.CommitSHA != prHead {
			t.Fatalf("short commit lookup failed: %+v", byShort)
		}
		byRun := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, RunID: runID, Workflow: "ci.yml"}))(t)
		if len(byRun.Runs) != 1 || byRun.Runs[0].ID != runID {
			t.Fatalf("run_id lookup failed: %+v", byRun)
		}
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, RunID: runID, Workflow: "other.yml"})), "forbidden")

		// 3. Another enabled repo in the same project works; another project's repo is 404.
		toolsRes := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Repo: toolsRepo.Name(), RunID: toolsRun}))(t)
		if toolsRes.Repo != toolsRepo.Name() || len(toolsRes.Runs) != 1 {
			t.Fatalf("tools repo lookup failed: %+v", toolsRes)
		}
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Repo: otherRepo.Name(), RunID: otherRun})), "not_found")
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, RunID: otherRun})), "not_found")

		// 4. Validation and job ownership checks.
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt})), "invalid")
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, PullRequest: prNum, RunID: runID})), "invalid")
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Commit: "not-a-sha"})), "invalid")
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, PullRequest: -1})), "invalid")
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt + 1, RunID: runID})), codeStopped)
		_ = is
	})
}

func TestRunnerCIRunsReviewAndDividesAllowed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/app", false)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &f.bot.UserID}))(t)

		prNum := repo.Open(githubtest.Pull{Title: "Draft PR", Branch: "feat/rev", Base: "main", Draft: true})
		prHead := repo.PullHead(prNum)
		suiteID := repo.AddCheckSuite(prHead, "completed", "failure")
		runID := repo.AddWorkflowRunFor(suiteID, 1, "CI", "pull_request", "feat/rev", prHead, "completed", "failure")
		repo.AddWorkflowJob(runID, "unit", "completed", "failure", "--- FAIL: TestRev (0.01s)\n    rev_test.go:9: boom\nFAIL\n")

		is := e.issue("Review target", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoID})
		j1ID := f.jobID(is.ID)
		e.sql(`UPDATE agent_jobs SET reason = ? WHERE id = ?`, jobReasonReview, j1ID)
		rj := f.handoffOne("inst-rev")

		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, rj.ID, RunnerArtifactsInput{Attempt: rj.Attempt, RunID: runID})), "forbidden")
		res := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, PullRequest: prNum}))(t)
		if len(res.Runs) != 1 || len(res.Runs[0].Jobs) != 1 || !strings.Contains(res.Runs[0].Jobs[0].FailureLog, "TestRev") {
			t.Fatalf("review job CI lookup failed: %+v", res)
		}
	})
}

func TestRunnerCIRunsDividesAllowed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/app", false)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", Duty: dutyDivides, AgentID: f.bot.UserID}))(t)

		prNum := repo.Open(githubtest.Pull{Title: "Draft PR", Branch: "feat/div", Base: "main", Draft: true})
		prHead := repo.PullHead(prNum)
		suiteID := repo.AddCheckSuite(prHead, "completed", "failure")
		runID := repo.AddWorkflowRunFor(suiteID, 1, "CI", "pull_request", "feat/div", prHead, "completed", "failure")
		repo.AddWorkflowJob(runID, "unit", "completed", "failure", "--- FAIL: TestDiv (0.01s)\nFAIL\n")

		e.issue("Divide target", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoID})
		divRJ := f.handoffOne("inst-div")
		e.refused(skip(e.RunnerListArtifacts(ctx, f.ra, divRJ.ID, RunnerArtifactsInput{Attempt: divRJ.Attempt, RunID: runID})), "forbidden")
		divRes := must(e.RunnerCIRuns(ctx, f.ra, divRJ.ID, RunnerCIRunsInput{Attempt: divRJ.Attempt, PullRequest: prNum}))(t)
		if len(divRes.Runs) != 1 || !strings.Contains(divRes.Runs[0].Jobs[0].FailureLog, "TestDiv") {
			t.Fatalf("divides job CI lookup failed: %+v", divRes)
		}
	})
}

func TestRunnerCIRunsOutsideJobRestrictedToOwnPR(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		mainRepo := fake.NewRepo("nova-works/app", false)
		toolsRepo := fake.NewRepo("nova-works/tools", false)
		app := fake.NewApp("nova-works")
		instID := app.Install(mainRepo, toolsRepo)
		accID, mainRepoID, _ := e.connected(app, instID, mainRepo)
		e.connectRepoToProject(e.p.ID, accID, toolsRepo, e.clock().UnixMilli())

		ownPR := mainRepo.Open(githubtest.Pull{Title: "Own PR", Branch: "feat/own", Base: "main", Draft: true})
		ownHead := mainRepo.PullHead(ownPR)
		ownSuite := mainRepo.AddCheckSuite(ownHead, "completed", "failure")
		ownRun := mainRepo.AddWorkflowRunFor(ownSuite, 1, "CI", "pull_request", "feat/own", ownHead, "completed", "failure")
		mainRepo.AddWorkflowJob(ownRun, "test", "completed", "failure", "--- FAIL: TestOwn (0.01s)\nFAIL\n")

		otherPR := mainRepo.Open(githubtest.Pull{Title: "Other PR", Branch: "feat/other", Base: "main"})
		otherHead := mainRepo.PullHead(otherPR)
		otherSuite := mainRepo.AddCheckSuite(otherHead, "completed", "failure")
		otherRun := mainRepo.AddWorkflowRunFor(otherSuite, 1, "CI", "pull_request", "feat/other", otherHead, "completed", "failure")
		mainRepo.AddWorkflowJob(otherRun, "test", "completed", "failure", "--- FAIL: TestOther (0.01s)\nFAIL\n")

		is := e.issue("Outside issue", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &mainRepoID})
		j1ID := f.jobID(is.ID)
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE id = ?`, j1ID)
		rj := f.handoffOne("inst-out")

		// No own PR attached yet -> refused.
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, PullRequest: ownPR})), "outside_scope")

		// Attach own PR to the job.
		e.sql(`UPDATE agent_jobs SET pr_number = ? WHERE id = ?`, ownPR, j1ID)

		// Own PR by PR number, commit SHA, short SHA, and run ID all succeed.
		resPR := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, PullRequest: ownPR}))(t)
		if len(resPR.Runs) != 1 || resPR.Runs[0].ID != ownRun {
			t.Fatalf("outside job own PR failed: %+v", resPR)
		}
		resCommit := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Commit: ownHead[:8]}))(t)
		if len(resCommit.Runs) != 1 || resCommit.Runs[0].ID != ownRun {
			t.Fatalf("outside job own commit failed: %+v", resCommit)
		}
		resRun := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, RunID: ownRun}))(t)
		if len(resRun.Runs) != 1 || resRun.Runs[0].ID != ownRun {
			t.Fatalf("outside job own run failed: %+v", resRun)
		}

		// Other PR, other commit, other run, and other repo (even same project) are refused.
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, PullRequest: otherPR})), "outside_scope")
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Commit: otherHead})), "outside_scope")
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, RunID: otherRun})), "outside_scope")
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Repo: toolsRepo.Name(), PullRequest: ownPR})), "outside_scope")
	})
}

func TestRunnerCIRunsCapsAndTruncation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/app", false)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		commitSHA := repo.Commit("main", "alice", "Many runs")
		suiteID := repo.AddCheckSuite(commitSHA, "completed", "failure")
		t0 := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
		for i := range 12 {
			runID := repo.AddWorkflowRunFor(suiteID, int64(i+1), fmt.Sprintf("WF-%d", i), "push", "main", commitSHA, "completed", "failure")
			repo.SetWorkflowRunTimes(runID, t0.Add(time.Duration(i)*time.Minute), t0.Add(time.Duration(i)*time.Minute))
			repo.AddWorkflowJob(runID, fmt.Sprintf("job-%d", i), "completed", "failure", fmt.Sprintf("--- FAIL: TestCap%d (0.01s)\nFAIL\n", i))
		}

		e.issue("Many CI runs", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoID})
		rj := f.handoffOne("inst-cap")

		res := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Commit: commitSHA}))(t)
		if !res.RunsTruncated || res.RunsTotal != 12 || len(res.Runs) != maxCIRuns {
			t.Fatalf("expected runs truncated 10/12, got truncated=%v total=%d len=%d", res.RunsTruncated, res.RunsTotal, len(res.Runs))
		}
		if !res.LogsTruncated || !strings.Contains(res.Message, "10 of 12 runs") {
			t.Fatalf("expected logs truncated and message, got logsTrunc=%v msg=%q", res.LogsTruncated, res.Message)
		}
		if res.Runs[0].Name != "WF-11" {
			t.Fatalf("expected newest run first, got %q", res.Runs[0].Name)
		}
		if !strings.Contains(res.Runs[0].Jobs[0].FailureLog, "TestCap11") {
			t.Fatalf("expected newest run failure log included, got %q", res.Runs[0].Jobs[0].FailureLog)
		}
		if res.Runs[6].Jobs[0].FailureLog != "" || !strings.Contains(res.Runs[6].Jobs[0].FailureLogError, "limit") {
			t.Fatalf("expected 7th failed job log skipped with explanation, got %+v", res.Runs[6].Jobs[0])
		}
	})
}

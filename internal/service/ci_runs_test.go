package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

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
			"2026-12-30T10:00:40.000Z     inet addr:192.168.1.5 host:10.20.30.40 ::ffff:10.0.0.5:5432 [::ffff:10.0.0.5]:80 addr:fe80::1%eth0 ::ffff:c0a8:0105 pub=::ffff:1.2.3.4:5432 pub4=8.8.8.8:53",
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
		for _, leakStr := range []string{ghTok, "secret-signature", "10.20.30.40", "192.168.1.9", "192.168.1.5", "10.0.0.5", "fe80::1", "c0a8:0105", "fd00::1234", "db.internal", "eyJAb12"} {
			if strings.Contains(gotFail.FailureLog, leakStr) {
				t.Fatalf("failure_log leaked %q:\n%s", leakStr, gotFail.FailureLog)
			}
		}
		for _, pub := range []string{"::ffff:1.2.3.4:5432", "8.8.8.8:53"} {
			if !strings.Contains(gotFail.FailureLog, pub) {
				t.Fatalf("expected public address %q preserved:\n%s", pub, gotFail.FailureLog)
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
		e.refused(skip(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, RunID: runID, JobID: -1})), "invalid")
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
		if !strings.Contains(res.Runs[6].Jobs[0].FailureLogError, fmt.Sprintf("run_id=%d", res.Runs[6].ID)) ||
			!strings.Contains(res.Runs[6].Jobs[0].FailureLogError, fmt.Sprintf("job_id=%d", res.Runs[6].Jobs[0].ID)) {
			t.Fatalf("expected skipped log error to name run_id and job_id, got %q", res.Runs[6].Jobs[0].FailureLogError)
		}
		// Narrowing with run_id and job_id fetches the skipped failed job's log.
		single := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{
			Attempt: rj.Attempt,
			RunID:   res.Runs[6].ID,
			JobID:   res.Runs[6].Jobs[0].ID,
		}))(t)
		if len(single.Runs) != 1 || len(single.Runs[0].Jobs) != 1 || !strings.Contains(single.Runs[0].Jobs[0].FailureLog, "TestCap5") {
			t.Fatalf("expected narrowed job_id log fetched, got %+v", single.Runs)
		}
	})
}

func TestRunnerCIRunsLateFailureAndJobsError(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		baseRT := fake.Client().Transport
		var failJobsRunID atomic.Int64
		e.HTTP = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if id := failJobsRunID.Load(); id > 0 && strings.Contains(req.URL.Path, fmt.Sprintf("/actions/runs/%d/jobs", id)) {
				return &http.Response{
					StatusCode: http.StatusBadGateway,
					Status:     "502 Bad Gateway",
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"message":"temporary error"}`)),
					Request:    req,
				}, nil
			}
			return baseRT.RoundTrip(req)
		})}
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		repo := fake.NewRepo("nova-works/app", false)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		commitSHA := repo.Commit("main", "alice", "Many jobs")
		suiteID := repo.AddCheckSuite(commitSHA, "completed", "failure")
		t0 := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)

		// Run 1: 45 jobs where job #44 fails and has 65 steps where step #64 fails.
		run1 := repo.AddWorkflowRunFor(suiteID, 1, "Big", "push", "main", commitSHA, "completed", "failure")
		repo.SetWorkflowRunTimes(run1, t0.Add(time.Minute), t0.Add(time.Minute))
		var lateJobID int64
		for i := range 45 {
			conclusion := "success"
			logText := "ok"
			if i == 43 {
				conclusion = "failure"
				logText = "2026-12-30T09:05:01.000Z --- FAIL: TestLateJob (0.01s)\n2026-12-30T09:05:02.000Z FAIL\n"
			}
			jID := repo.AddWorkflowJob(run1, fmt.Sprintf("job-%02d", i), "completed", conclusion, logText)
			repo.SetWorkflowJobTimes(jID, t0.Add(time.Duration(i)*time.Second), t0.Add(time.Duration(i)*time.Second), t0.Add(time.Duration(i+1)*time.Second))
			if i == 43 {
				lateJobID = jID
				steps := make([]github.WorkflowJobStep, 65)
				for si := range steps {
					sc := "success"
					st := t0.Add(time.Duration(si) * time.Second)
					if si == 63 {
						sc = "failure"
						st = time.Date(2026, 12, 30, 9, 5, 0, 0, time.UTC)
					}
					steps[si] = github.WorkflowJobStep{
						Number:      si + 1,
						Name:        fmt.Sprintf("step-%02d", si),
						Status:      "completed",
						Conclusion:  sc,
						StartedAt:   st.Format(time.RFC3339),
						CompletedAt: st.Add(5 * time.Second).Format(time.RFC3339),
					}
				}
				repo.SetWorkflowJobSteps(jID, steps)
			}
		}

		// Run 2: temporary 502 error on /jobs should only populate JobsError, not fail the call.
		run2 := repo.AddWorkflowRunFor(suiteID, 2, "Flaky", "push", "main", commitSHA, "completed", "success")
		repo.SetWorkflowRunTimes(run2, t0.Add(2*time.Minute), t0.Add(2*time.Minute))
		failJobsRunID.Store(run2)

		e.issue("Late failure", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoID})
		rj := f.handoffOne("inst-late")

		res := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Commit: commitSHA}))(t)
		if len(res.Runs) != 2 {
			t.Fatalf("expected 2 runs, got %d", len(res.Runs))
		}
		if res.Runs[0].ID != run2 || res.Runs[0].JobsError == "" {
			t.Fatalf("expected temporary /jobs error isolated in jobs_error, got %+v", res.Runs[0])
		}
		big := res.Runs[1]
		if !big.JobsTruncated || big.JobsTotal != 45 || len(big.Jobs) != maxCIJobsPerRun {
			t.Fatalf("expected jobs truncated 40/45, got truncated=%v total=%d len=%d", big.JobsTruncated, big.JobsTotal, len(big.Jobs))
		}
		var gotLate *RunnerCIRunJob
		for i := range big.Jobs {
			if big.Jobs[i].ID == lateJobID {
				gotLate = &big.Jobs[i]
				break
			}
		}
		if gotLate == nil || !strings.Contains(gotLate.FailureLog, "TestLateJob") {
			t.Fatalf("late failed job missing or lacks failure log: %+v", gotLate)
		}
		if !gotLate.StepsTruncated || gotLate.StepsTotal != 65 || len(gotLate.Steps) != maxCIStepsPerJob {
			t.Fatalf("expected late job steps truncated 60/65, got %+v", gotLate)
		}
		foundLateStep := false
		for _, st := range gotLate.Steps {
			if st.Name == "step-63" && st.Conclusion == "failure" {
				foundLateStep = true
				break
			}
		}
		if !foundLateStep {
			t.Fatalf("late failed step-63 missing from steps: %+v", gotLate.Steps)
		}
		// Narrowing to job_id works across the multi-run response.
		onlyLate := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, Commit: commitSHA, JobID: lateJobID}))(t)
		if len(onlyLate.Runs) != 1 || onlyLate.Runs[0].ID != run1 || len(onlyLate.Runs[0].Jobs) != 1 || onlyLate.Runs[0].Jobs[0].ID != lateJobID {
			t.Fatalf("unexpected job_id filter result: %+v", onlyLate.Runs)
		}
	})
}

func TestFetchCIFailureLogsTimeBudget(t *testing.T) {
	runs := []RunnerCIRun{{
		ID: 101,
		Jobs: []RunnerCIRunJob{
			{ID: 1, Name: "j1", Status: "completed", Conclusion: "failure"},
			{ID: 2, Name: "j2", Status: "completed", Conclusion: "failure"},
			{ID: 3, Name: "j3", Status: "completed", Conclusion: "failure"},
		},
	}}
	refs := []ciFailedJobRef{
		{runIdx: 0, jobIdx: 0, job: github.WorkflowJob{ID: 1}},
		{runIdx: 0, jobIdx: 1, job: github.WorkflowJob{ID: 2}},
		{runIdx: 0, jobIdx: 2, job: github.WorkflowJob{ID: 3}},
	}
	truncated := fetchCIFailureLogs(context.Background(), runs, refs, 30*time.Millisecond, 30*time.Millisecond, func(ctx context.Context, job github.WorkflowJob, _ int) (string, bool, error) {
		if job.ID == 1 {
			return "--- FAIL: TestFirst (0.01s)\nFAIL", false, nil
		}
		<-ctx.Done()
		return "", false, ctx.Err()
	})
	if !truncated {
		t.Fatal("expected logsTruncated=true when time budget expires")
	}
	if !strings.Contains(runs[0].Jobs[0].FailureLog, "TestFirst") {
		t.Fatalf("expected first log preserved, got %+v", runs[0].Jobs[0])
	}
	if !strings.Contains(runs[0].Jobs[1].FailureLogError, "timed out") {
		t.Fatalf("expected second job timed out error, got %+v", runs[0].Jobs[1])
	}
	if !strings.Contains(runs[0].Jobs[2].FailureLogError, "time budget") {
		t.Fatalf("expected third job skipped for time budget, got %+v", runs[0].Jobs[2])
	}
}

func TestRunnerCIRunsScrubAndLongLineTruncation(t *testing.T) {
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

		commitSHA := repo.Commit("main", "alice", "Scrub across cut")
		suiteID := repo.AddCheckSuite(commitSHA, "completed", "failure")
		runID := repo.AddWorkflowRunFor(suiteID, 1, "CI", "push", "main", commitSHA, "completed", "failure")

		// Job 1: without scrubbing first, the 5461-byte tail cut would land right inside ghs_ token.
		ghTok := "gh" + "s_" + strings.Repeat("K8m2", 9)
		signedURL := "https://blob.example.test/data?sig=secret-tail-sig"
		keyLine := "MIIEowIBAAKCAQEAunterminatedkeybody0123456789"
		perJob3 := maxCIRunTotalLogBytes / 3
		tailLog := "prefix " + strings.Repeat("p", 30) + " " + ghTok + " " + signedURL + " " + strings.Repeat("t", perJob3-55)
		repo.AddWorkflowJob(runID, "tail-cut", "completed", "failure", tailLog)

		// Job 2: long line well under perJobBudget-128 causes stepWindow.render to drop it.
		tStart := time.Date(2026, 12, 30, 11, 0, 0, 0, time.UTC)
		longLog := strings.Join([]string{
			"2026-12-30T11:00:01.000Z --- FAIL: TestLongCut (0.01s)",
			"2026-12-30T11:00:02.000Z " + "-----BEGIN RSA " + "PRIVATE KEY-----",
			"2026-12-30T11:00:02.100Z " + keyLine,
		}, "\n")
		// With 2 failed jobs, perJobBudget is maxCIFailureLogBytes (8192).
		j2 := repo.AddWorkflowJob(runID, "key-and-long", "completed", "failure", longLog)
		repo.SetWorkflowJobSteps(j2, []github.WorkflowJobStep{
			{Number: 1, Name: "Test", Status: "completed", Conclusion: "failure", StartedAt: tStart.Format(time.RFC3339), CompletedAt: tStart.Add(30 * time.Second).Format(time.RFC3339)},
		})

		// Job 3: triggers long-line truncation (1000-byte line pushed past 16 KiB/3 = 5461 budget).
		j3Log := "2026-12-30T11:00:01.000Z --- FAIL: TestDrop (0.01s)\n" +
			"2026-12-30T11:00:05.000Z " + strings.Repeat("L", 5000) + "\n" +
			"2026-12-30T11:00:10.000Z " + strings.Repeat("M", 600) + "\n"
		j3 := repo.AddWorkflowJob(runID, "long-drop", "completed", "failure", j3Log)
		repo.SetWorkflowJobSteps(j3, []github.WorkflowJobStep{
			{Number: 1, Name: "Test", Status: "completed", Conclusion: "failure", StartedAt: tStart.Format(time.RFC3339), CompletedAt: tStart.Add(30 * time.Second).Format(time.RFC3339)},
		})

		e.issue("Scrub cut", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoID})
		rj := f.handoffOne("inst-scrub")

		res := must(e.RunnerCIRuns(ctx, f.ra, rj.ID, RunnerCIRunsInput{Attempt: rj.Attempt, RunID: runID}))(t)
		var gotTail, gotKey, gotLong *RunnerCIRunJob
		for i := range res.Runs[0].Jobs {
			jb := &res.Runs[0].Jobs[i]
			switch jb.Name {
			case "tail-cut":
				gotTail = jb
			case "key-and-long":
				gotKey = jb
			case "long-drop":
				gotLong = jb
			}
		}
		if gotTail == nil || gotKey == nil || gotLong == nil {
			t.Fatalf("missing jobs: %+v", res.Runs[0].Jobs)
		}
		if !gotTail.FailureLogTruncated || strings.Contains(gotTail.FailureLog, "K8m2") || strings.Contains(gotTail.FailureLog, "secret-tail-sig") {
			t.Fatalf("tail-cut failed check (trunc=%v):\n%s", gotTail.FailureLogTruncated, gotTail.FailureLog)
		}
		if strings.Contains(gotKey.FailureLog, keyLine) || !strings.Contains(gotKey.FailureLog, "[redacted]") {
			t.Fatalf("key-and-long leaked private key or lost marker:\n%s", gotKey.FailureLog)
		}
		if !gotLong.FailureLogTruncated || !res.LogsTruncated {
			t.Fatalf("expected long-drop truncated=true and res.LogsTruncated=true (got=%v, overall=%v, len=%d):\n%s", gotLong.FailureLogTruncated, res.LogsTruncated, len(gotLong.FailureLog), gotLong.FailureLog)
		}
	})
}

func TestTrimCIRunsOutputPassingJobsBeforeFailedLogsAndTailKept(t *testing.T) {
	makeFailedRun := func(id int64, failLog string) RunnerCIRun {
		jobs := make([]RunnerCIRunJob, 40)
		for ji := range jobs {
			steps := []RunnerCIRunStep{
				{Number: 1, Name: "Checkout repository and restore caches for build", Status: "completed", Conclusion: "success", StartedAt: "2026-12-30T10:00:00Z", CompletedAt: "2026-12-30T10:00:05Z"},
				{Number: 2, Name: "Run verification suite step", Status: "completed", Conclusion: "success", StartedAt: "2026-12-30T10:00:05Z", CompletedAt: "2026-12-30T10:00:30Z"},
			}
			conclusion := "success"
			logText := ""
			if ji == 0 {
				conclusion = "failure"
				logText = failLog
				steps = append(steps, RunnerCIRunStep{
					Number: 3, Name: "Assert integration check", Status: "completed", Conclusion: "failure", StartedAt: "2026-12-30T10:00:30Z", CompletedAt: "2026-12-30T10:00:40Z",
				})
			}
			jobs[ji] = RunnerCIRunJob{
				ID:          id*100 + int64(ji+1),
				Name:        fmt.Sprintf("check-matrix-job-%02d-linux-amd64", ji),
				Status:      "completed",
				Conclusion:  conclusion,
				RunAttempt:  1,
				CreatedAt:   "2026-12-30T10:00:00Z",
				StartedAt:   "2026-12-30T10:00:02Z",
				CompletedAt: "2026-12-30T10:00:40Z",
				URL:         fmt.Sprintf("https://github.com/nova-works/app/actions/runs/%d/job/%d", id, id*100+int64(ji+1)),
				Steps:       steps,
				StepsTotal:  len(steps),
				FailureLog:  logText,
			}
		}
		return RunnerCIRun{
			ID:           id,
			Name:         fmt.Sprintf("CI-%d", id),
			WorkflowPath: ".github/workflows/ci.yml",
			Event:        "pull_request",
			HeadSHA:      strings.Repeat("a", 40),
			Status:       "completed",
			Conclusion:   "failure",
			Jobs:         jobs,
			JobsTotal:    len(jobs),
		}
	}

	log1 := wrapUntrustedCILog("=== Failed step: TestOne ===\n" + strings.Repeat("log line one detail\n", 390) + "FINAL_MARKER_ONE")
	log2 := wrapUntrustedCILog("=== Failed step: TestTwo ===\n" + strings.Repeat("log line two detail\n", 390) + "FINAL_MARKER_TWO")
	out := RunnerCIRunsOutput{
		Repo:      "nova-works/app",
		CommitSHA: strings.Repeat("a", 40),
		Runs: []RunnerCIRun{
			makeFailedRun(2000, log1),
			makeFailedRun(1000, log2),
		},
		RunsTotal: 2,
		Notice:    ciRunsNotice,
	}

	trimCIRunsOutput(&out, nil, maxCIRunsResponseBytes)

	encoded, err := json.Marshal(out)
	if err != nil || len(encoded) > maxCIRunsResponseBytes {
		t.Fatalf("expected response <= %d bytes, got %d err=%v", maxCIRunsResponseBytes, len(encoded), err)
	}
	if len(out.Runs) != 2 {
		t.Fatalf("expected both failed runs kept, got %d", len(out.Runs))
	}
	keptTotal := len(out.Runs[0].Jobs) + len(out.Runs[1].Jobs)
	dropped := 80 - keptTotal
	if dropped <= 0 {
		t.Fatalf("expected some non-failed jobs dropped, got keptTotal=%d msg=%q", keptTotal, out.Message)
	}
	wantCount := fmt.Sprintf("%d non-failed jobs", dropped)
	if dropped == 1 {
		wantCount = "1 non-failed job"
	}
	if !strings.Contains(out.Message, wantCount) || strings.Contains(out.Message, fmt.Sprintf("%d passing job", dropped)) {
		t.Fatalf("expected message to include %q and not report them as passing jobs, got %q", wantCount, out.Message)
	}
	if out.LogsTruncated {
		t.Fatalf("expected failure logs untouched while non-failed jobs remained, got msg=%q", out.Message)
	}
	for i, want := range []struct {
		id     int64
		marker string
		full   string
	}{
		{2000, "FINAL_MARKER_ONE", log1},
		{1000, "FINAL_MARKER_TWO", log2},
	} {
		if len(out.Runs[i].Jobs) == 0 || out.Runs[i].Jobs[0].ID != want.id*100+1 {
			t.Fatalf("run %d missing failed job: %+v", want.id, out.Runs[i].Jobs)
		}
		fj := out.Runs[i].Jobs[0]
		if len(fj.Steps) != 1 || fj.Steps[0].Conclusion != "failure" {
			t.Fatalf("run %d should keep its failed step while passing jobs are dropped, got %+v", want.id, fj.Steps)
		}
		if fj.FailureLogTruncated || fj.FailureLog != want.full || !strings.Contains(fj.FailureLog, want.marker) {
			t.Fatalf("run %d failure log changed unexpectedly (trunc=%v)", want.id, fj.FailureLogTruncated)
		}
	}

	// When logs still exceed the limit after all passing jobs are removed, keep the tail.
	bigBody := "HEAD_MARKER_UNIQUE\n" + strings.Repeat("middle line café\n", 2100) + "TAIL_MARKER_UNIQUE"
	bigLog := wrapUntrustedCILog(bigBody)
	huge := RunnerCIRunsOutput{
		Repo:      "nova-works/app",
		CommitSHA: strings.Repeat("a", 40),
		Runs:      []RunnerCIRun{makeFailedRun(3000, bigLog)},
		RunsTotal: 1,
		Notice:    ciRunsNotice,
	}
	trimCIRunsOutput(&huge, nil, maxCIRunsResponseBytes)

	encodedHuge, err := json.Marshal(huge)
	if err != nil || len(encodedHuge) > maxCIRunsResponseBytes {
		t.Fatalf("expected huge response <= %d bytes, got %d err=%v", maxCIRunsResponseBytes, len(encodedHuge), err)
	}
	if len(huge.Runs) != 1 || len(huge.Runs[0].Jobs) != 1 {
		t.Fatalf("expected all 39 non-failed jobs dropped before shrinking log, got %d jobs msg=%q", len(huge.Runs[0].Jobs), huge.Message)
	}
	if !strings.Contains(huge.Message, "39 non-failed jobs") || strings.Contains(huge.Message, "39 passing job") {
		t.Fatalf("expected message to report 39 non-failed jobs cut, got %q", huge.Message)
	}
	gotLog := huge.Runs[0].Jobs[0].FailureLog
	if !huge.LogsTruncated || !huge.Runs[0].Jobs[0].FailureLogTruncated || !utf8.ValidString(gotLog) {
		t.Fatalf("expected valid truncated failure log, trunc=%v valid=%v", huge.LogsTruncated, utf8.ValidString(gotLog))
	}
	if strings.Contains(gotLog, "HEAD_MARKER_UNIQUE") || !strings.Contains(gotLog, "TAIL_MARKER_UNIQUE") {
		t.Fatalf("expected log cut from the front keeping the tail, got len=%d", len(gotLog))
	}
	if !strings.Contains(gotLog, "... [cut to fit limit]\n") || !strings.Contains(gotLog, "</untrusted_ci_log_") {
		t.Fatalf("expected cut prefix and intact untrusted closing marker, got %q", gotLog[:min(len(gotLog), 200)])
	}

	// Cancelled and in-progress jobs must not be reported as passing jobs.
	mixedRun := makeFailedRun(4000, bigLog)
	mixedRun.Status = "in_progress"
	mixedRun.Conclusion = ""
	for ji := 1; ji < len(mixedRun.Jobs); ji++ {
		if ji <= 19 {
			mixedRun.Jobs[ji].Status = "completed"
			mixedRun.Jobs[ji].Conclusion = "cancelled"
		} else {
			mixedRun.Jobs[ji].Status = "in_progress"
			mixedRun.Jobs[ji].Conclusion = ""
			mixedRun.Jobs[ji].CompletedAt = ""
			mixedRun.Jobs[ji].Steps[1].Status = "in_progress"
			mixedRun.Jobs[ji].Steps[1].Conclusion = ""
			mixedRun.Jobs[ji].Steps[1].CompletedAt = ""
		}
	}
	mixed := RunnerCIRunsOutput{
		Repo:      "nova-works/app",
		CommitSHA: strings.Repeat("a", 40),
		Runs:      []RunnerCIRun{mixedRun},
		RunsTotal: 1,
		Notice:    ciRunsNotice,
	}
	trimCIRunsOutput(&mixed, nil, maxCIRunsResponseBytes)

	encodedMixed, err := json.Marshal(mixed)
	if err != nil || len(encodedMixed) > maxCIRunsResponseBytes {
		t.Fatalf("expected mixed response <= %d bytes, got %d err=%v", maxCIRunsResponseBytes, len(encodedMixed), err)
	}
	if len(mixed.Runs) != 1 || len(mixed.Runs[0].Jobs) != 1 || mixed.Runs[0].Jobs[0].ID != 4000*100+1 {
		t.Fatalf("expected all 39 cancelled/in-progress jobs dropped, got %d jobs msg=%q", len(mixed.Runs[0].Jobs), mixed.Message)
	}
	if !strings.Contains(mixed.Message, "39 non-failed jobs") || strings.Contains(mixed.Message, "39 passing job") {
		t.Fatalf("expected cancelled/in-progress jobs reported as 39 non-failed jobs, got %q", mixed.Message)
	}
}

func TestTrimCIRunsOutputNonFailedWording(t *testing.T) {
	makeNonFailedRun := func(id int64, status, conclusion string) RunnerCIRun {
		jobs := make([]RunnerCIRunJob, 15)
		completedAt := "2026-12-30T10:00:40Z"
		if status != "completed" {
			completedAt = ""
		}
		for ji := range jobs {
			steps := []RunnerCIRunStep{
				{Number: 1, Name: "Checkout repository and restore caches for build", Status: "completed", Conclusion: "success", StartedAt: "2026-12-30T10:00:00Z", CompletedAt: "2026-12-30T10:00:05Z"},
				{Number: 2, Name: "Run verification suite step", Status: status, Conclusion: conclusion, StartedAt: "2026-12-30T10:00:05Z", CompletedAt: completedAt},
			}
			jobs[ji] = RunnerCIRunJob{
				ID:          id*100 + int64(ji+1),
				Name:        fmt.Sprintf("check-matrix-job-%02d-linux-amd64", ji),
				Status:      status,
				Conclusion:  conclusion,
				RunAttempt:  1,
				CreatedAt:   "2026-12-30T10:00:00Z",
				StartedAt:   "2026-12-30T10:00:02Z",
				CompletedAt: completedAt,
				URL:         fmt.Sprintf("https://github.com/nova-works/app/actions/runs/%d/job/%d", id, id*100+int64(ji+1)),
				Steps:       steps,
				StepsTotal:  len(steps),
			}
		}
		return RunnerCIRun{
			ID:           id,
			Name:         fmt.Sprintf("CI-%d", id),
			WorkflowPath: ".github/workflows/ci.yml",
			Event:        "pull_request",
			HeadSHA:      strings.Repeat("a", 40),
			Status:       status,
			Conclusion:   conclusion,
			Jobs:         jobs,
			JobsTotal:    len(jobs),
		}
	}

	failJobs := make([]RunnerCIRunJob, 4)
	for ji := range failJobs {
		logText := wrapUntrustedCILog("=== Failed step: TestCheck ===\n" + strings.Repeat("failure log line detail\n", 285) + "END_MARKER")
		failJobs[ji] = RunnerCIRunJob{
			ID:          300000 + int64(ji+1),
			Name:        fmt.Sprintf("failed-job-%02d", ji),
			Status:      "completed",
			Conclusion:  "failure",
			RunAttempt:  1,
			CreatedAt:   "2026-12-30T10:00:00Z",
			StartedAt:   "2026-12-30T10:00:02Z",
			CompletedAt: "2026-12-30T10:00:40Z",
			URL:         fmt.Sprintf("https://github.com/nova-works/app/actions/runs/3000/job/%d", 300000+int64(ji+1)),
			Steps: []RunnerCIRunStep{
				{Number: 1, Name: "Test", Status: "completed", Conclusion: "failure", StartedAt: "2026-12-30T10:00:10Z", CompletedAt: "2026-12-30T10:00:40Z"},
			},
			StepsTotal: 1,
			FailureLog: logText,
		}
	}
	failedRun := RunnerCIRun{
		ID:           3000,
		Name:         "CI-3000",
		WorkflowPath: ".github/workflows/ci.yml",
		Event:        "pull_request",
		HeadSHA:      strings.Repeat("a", 40),
		Status:       "completed",
		Conclusion:   "failure",
		Jobs:         failJobs,
		JobsTotal:    len(failJobs),
	}

	out := RunnerCIRunsOutput{
		Repo:      "nova-works/app",
		CommitSHA: strings.Repeat("a", 40),
		Runs: []RunnerCIRun{
			failedRun,
			makeNonFailedRun(2000, "completed", "cancelled"),
			makeNonFailedRun(1000, "in_progress", ""),
		},
		RunsTotal: 3,
		Notice:    ciRunsNotice,
	}

	trimCIRunsOutput(&out, nil, maxCIRunsResponseBytes)

	encoded, err := json.Marshal(out)
	if err != nil || len(encoded) > maxCIRunsResponseBytes {
		t.Fatalf("expected response <= %d bytes, got %d err=%v", maxCIRunsResponseBytes, len(encoded), err)
	}
	if !out.RunsTruncated || len(out.Runs) != 1 || out.Runs[0].ID != 3000 {
		t.Fatalf("expected cancelled and in-progress runs dropped and failed run kept, got trunc=%v runs=%d msg=%q", out.RunsTruncated, len(out.Runs), out.Message)
	}
	if out.LogsTruncated {
		t.Fatalf("expected failure logs untouched, got msg=%q", out.Message)
	}
	if !strings.Contains(out.Message, "steps of non-failed jobs") || !strings.Contains(out.Message, "non-failed runs") {
		t.Fatalf("expected non-failed wording for steps and runs, got %q", out.Message)
	}
	if strings.Contains(out.Message, "passing") || strings.Contains(out.Message, "non-failed steps of failed jobs") {
		t.Fatalf("unexpected wording in message: %q", out.Message)
	}
}

package service

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func TestMergeHoldReleaseLifecycle(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, _, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsReviewerID: ptr(lead.AgentID),
			AgentsLeadWatch:  ptr(false),
		}))(t)

		passCI := func(head string) int64 {
			s := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/1")
			repo.Build(head, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
			return s
		}
		readRepos := func() {
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		openApprovedPR := func(title string) (IssueDetail, int64, string) {
			is := e.issue(title, IssueInput{AssigneeID: &worker.AgentID})
			wj := handoffOneJob(t, e, ra, "inst-1")
			if wj.Repo == nil {
				t.Fatalf("expected repo job for %s, got job=%s reason=%s issue=%v", title, wj.ID, wj.Reason, wj.Issue)
			}
			repo.Branch(wj.Repo.Branch, "main")
			head := repo.Commit(wj.Repo.Branch, "worker", title)
			pr := must(e.RunnerPullRequest(ctx, ra, wj.ID, RunnerPullRequestInput{
				Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: head, Commits: []string{head}, Title: title, Body: "Done",
			}))(t)
			repo.EditPull(pr.Number, title, "Done", false)
			e.ok(e.RunnerEnd(ctx, ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{Verdict: "ok"}))(t)
			return is, pr.Number, head
		}
		// Refresh runner last_seen_at so lead eligibility stays green after fake clock advances.
		keepRunnerOnline := func() {
			e.sql(`UPDATE runners SET last_seen_at = ?`, fake.Now().UnixMilli())
		}

		planned := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.5.10")}))(t)
		shipped := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.5.9"), State: ptr("released")}))(t)
		archived := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.5.0"), State: ptr("archived")}))(t)

		// Missing agent_merge_wakes row is refused with a clear message.
		isNoWake, _, _ := openApprovedPR("No wake row")
		must(e.PostTalkMessage(ctx, e.owner, e.p.ID, lead.AgentID, "check"))(t)
		talkJob := handoffOneJob(t, e, ra, "inst-1")
		talkPoll := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64",
			Running: []RunnerRunningRef{{Job: talkJob.ID, Attempt: talkJob.Attempt}},
		}))(t)
		for _, g := range talkPoll.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		talkActor := actorForJob(t, e, lead.AgentID, talkJob.ID)
		_, noWakeErr := e.HoldIssuePullRequest(ctx, talkActor, isNoWake.ID, HoldMergeInput{WaitForRelease: planned.Name})
		e.refused(noWakeErr, "wrong_state")
		if !strings.Contains(noWakeErr.Error(), "No merge wake exists") {
			t.Fatalf("expected clear missing-wake error, got %q", noWakeErr.Error())
		}
		e.ok(e.RunnerEnd(ctx, ra, talkJob.ID, RunnerEndInput{Attempt: talkJob.Attempt, Outcome: "done"}))

		// 1. Hold for planned release -> ships while green -> new merge job for same head, auto_tries still 0.
		isRel, prRel, headRel := openApprovedPR("Wait for 2.5.10")
		passCI(headRel)
		mj1 := handoffOneJob(t, e, ra, "inst-1")
		if mj1.Reason != jobReasonMerge {
			t.Fatalf("expected merge job, got %+v", mj1)
		}
		mj1Actor := actorForJob(t, e, lead.AgentID, mj1.ID)

		// Reject already-released, archived, and unknown releases.
		_, relErr := e.HoldIssuePullRequest(ctx, mj1Actor, isRel.ID, HoldMergeInput{WaitForRelease: shipped.Name})
		e.refused(relErr, "wrong_state")
		if !strings.Contains(relErr.Error(), "already out") {
			t.Fatalf("expected already-out error, got %q", relErr.Error())
		}
		_, archErr := e.HoldIssuePullRequest(ctx, mj1Actor, isRel.ID, HoldMergeInput{WaitForRelease: archived.Name})
		e.refused(archErr, "wrong_state")
		if !strings.Contains(archErr.Error(), "archived") {
			t.Fatalf("expected archived error, got %q", archErr.Error())
		}
		e.refused(skip(e.HoldIssuePullRequest(ctx, mj1Actor, isRel.ID, HoldMergeInput{WaitForRelease: "9.9.9"})), "invalid")

		// Hold for planned release never merges.
		holdRes := must(e.HoldIssuePullRequest(ctx, mj1Actor, isRel.ID, HoldMergeInput{
			WaitForRelease: planned.Name, HoldReason: "Hold until 2.5.10 tag",
		}))(t)
		if !holdRes.Held || holdRes.Kind != "release" || holdRes.WaitReleaseName != "2.5.10" || repo.MergedMethod(prRel) != "" {
			t.Fatalf("expected unmerged release hold, got %+v merged=%q", holdRes, repo.MergedMethod(prRel))
		}
		detail := must(e.Issue(ctx, e.owner, isRel.ID))(t)
		if detail.MergeHold == nil || detail.MergeHold.Kind != "release" || detail.MergeHold.WaitReleaseName != "2.5.10" || detail.MergeHold.Reason != "Hold until 2.5.10 tag" {
			t.Fatalf("expected IssueDetail.merge_hold release, got %+v", detail.MergeHold)
		}
		e.ok(e.RunnerEnd(ctx, ra, mj1.ID, RunnerEndInput{Attempt: mj1.Attempt, Outcome: "done"}))

		// Even 3 hours later while release is planned, no timer wake fires.
		fake.Pass(3 * time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isRel.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected still 1 merge job while release planned, got %d", n)
		}

		// Ship release -> 1 new merge job for same head, prompt says release is out, auto_tries remains 0.
		must(e.ShipRelease(ctx, e.owner, planned.ID, ""))(t)
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isRel.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected 2nd merge job after release shipped, got %d", n)
		}
		mj2 := handoffOneJob(t, e, ra, "inst-1")
		if mj2.Reason != jobReasonMerge || !strings.Contains(mj2.Prompt, "Release 2.5.10 is out.") {
			t.Fatalf("expected merge job prompt to mention release out, got reason=%q prompt=%q", mj2.Reason, mj2.Prompt)
		}
		var autoTries int64
		e.ok(e.DB.Q().Get(ctx, &autoTries, `SELECT auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prRel, headRel))
		if autoTries != 0 {
			t.Fatalf("expected release wake not to count toward auto_tries, got %d", autoTries)
		}
		// Calling MergeIssuePullRequest without hold fields merges even if a hold is present.
		holdAgain := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.5.11")}))(t)
		mj2Actor := actorForJob(t, e, lead.AgentID, mj2.ID)
		must(e.HoldIssuePullRequest(ctx, mj2Actor, isRel.ID, HoldMergeInput{WaitForRelease: holdAgain.Name}))(t)
		resMerge := must(e.MergeIssuePullRequest(ctx, mj2Actor, isRel.ID))(t)
		if resMerge.Number != prRel || repo.MergedMethod(prRel) == "" {
			t.Fatalf("expected merge without hold fields to succeed even with active hold, got %+v", resMerge)
		}
		if j := must(e.Job(ctx, e.owner, mj2.ID))(t); j.State == jobRunning {
			e.ok(e.RunnerEnd(ctx, ra, mj2.ID, RunnerEndInput{Attempt: mj2.Attempt, Outcome: "done"}))
		}
		if d := must(e.Issue(ctx, e.owner, isRel.ID))(t); d.MergeHold != nil {
			t.Fatalf("expected merge_hold cleared after merge, got %+v", d.MergeHold)
		}

		// 2. Release ships while PR is NOT green -> wake stays pending until green.
		relRed := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.5.12")}))(t)
		isWaitGreen, _, headWaitGreen := openApprovedPR("Wait green after release")
		suiteWG := passCI(headWaitGreen)
		mjWG1 := handoffOneJob(t, e, ra, "inst-1")
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjWG1.ID), isWaitGreen.ID, HoldMergeInput{WaitForRelease: relRed.Name}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjWG1.ID, RunnerEndInput{Attempt: mjWG1.Attempt, Outcome: "done"}))
		repo.SetCheckSuite(suiteWG, "completed", "failure")
		repo.Build(headWaitGreen, "FAILURE")
		readRepos()
		// Drain the CI wake job queued by the failure so it does not block the later merge wake.
		ciJob := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, ciJob.ID, RunnerEndInput{Attempt: ciJob.Attempt, Outcome: "done"}))
		must(e.ShipRelease(ctx, e.owner, relRed.ID, ""))(t)
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isWaitGreen.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected no merge job while PR is red after release, got %d", n)
		}
		if d := must(e.Issue(ctx, e.owner, isWaitGreen.ID))(t); d.MergeHold == nil || d.MergeHold.Kind != "retry" {
			t.Fatalf("expected pending retry notice while waiting for green CI, got %+v", d.MergeHold)
		}
		repo.SetCheckSuite(suiteWG, "completed", "success")
		repo.Build(headWaitGreen, "SUCCESS")
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isWaitGreen.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected merge job once PR turns green after release, got %d", n)
		}
		mjWG2 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjWG2.ID, RunnerEndInput{Attempt: mjWG2.Attempt, Outcome: "done"}))

		// 3. Archived release ends hold and new job says so.
		relArch := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.5.13")}))(t)
		isArch, _, headArch := openApprovedPR("Wait for archived release")
		passCI(headArch)
		mjA1 := handoffOneJob(t, e, ra, "inst-1")
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjA1.ID), isArch.ID, HoldMergeInput{WaitForRelease: relArch.Name}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjA1.ID, RunnerEndInput{Attempt: mjA1.Attempt, Outcome: "done"}))
		must(e.UpdateRelease(ctx, e.owner, relArch.ID, ReleaseInput{State: ptr("archived")}))(t)
		readRepos()
		mjA2 := handoffOneJob(t, e, ra, "inst-1")
		if !strings.Contains(mjA2.Prompt, "Release 2.5.13 was archived") {
			t.Fatalf("expected archived note in prompt, got %q", mjA2.Prompt)
		}
		e.ok(e.RunnerEnd(ctx, ra, mjA2.ID, RunnerEndInput{Attempt: mjA2.Attempt, Outcome: "done"}))

		// 4. Deleted release ends hold and new job says so.
		relDel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.5.14")}))(t)
		isDel, _, headDel := openApprovedPR("Wait for deleted release")
		passCI(headDel)
		mjD1 := handoffOneJob(t, e, ra, "inst-1")
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjD1.ID), isDel.ID, HoldMergeInput{WaitForRelease: relDel.Name}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjD1.ID, RunnerEndInput{Attempt: mjD1.Attempt, Outcome: "done"}))
		e.ok(e.DeleteRelease(ctx, e.owner, relDel.ID))
		readRepos()
		mjD2 := handoffOneJob(t, e, ra, "inst-1")
		if !strings.Contains(mjD2.Prompt, "Release 2.5.14 was deleted") {
			t.Fatalf("expected deleted note in prompt, got %q", mjD2.Prompt)
		}
		e.ok(e.RunnerEnd(ctx, ra, mjD2.ID, RunnerEndInput{Attempt: mjD2.Attempt, Outcome: "done"}))
	})
}

func TestMergeHoldBackoffAndEndConditions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, _, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsReviewerID: ptr(lead.AgentID),
			AgentsLeadWatch:  ptr(false),
		}))(t)

		passCI := func(head string) {
			s := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/1")
			repo.Build(head, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		readRepos := func() {
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		keepRunnerOnline := func() {
			e.sql(`UPDATE runners SET last_seen_at = ?`, fake.Now().UnixMilli())
		}
		openApprovedPR := func(title string) (IssueDetail, int64, string, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &worker.AgentID})
			wj := handoffOneJob(t, e, ra, "inst-1")
			if wj.Repo == nil || wj.Reason == jobReasonMerge || wj.Reason == jobReasonReview {
				t.Fatalf("expected worker job for %s, got id=%s reason=%s agent=%s", title, wj.ID, wj.Reason, wj.Agent.ID)
			}
			repo.Branch(wj.Repo.Branch, "main")
			head := repo.Commit(wj.Repo.Branch, "worker", title)
			pr, prErr := e.RunnerPullRequest(ctx, ra, wj.ID, RunnerPullRequestInput{
				Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: head, Commits: []string{head}, Title: title, Body: "Done",
			})
			if prErr != nil {
				t.Fatalf("RunnerPullRequest failed for %s (job=%s reason=%s agent=%s worker=%s): %v", title, wj.ID, wj.Reason, wj.Agent.ID, worker.AgentID, prErr)
			}
			repo.EditPull(pr.Number, title, "Done", false)
			e.ok(e.RunnerEnd(ctx, ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{Verdict: "ok"}))(t)
			passCI(head)
			return is, pr.Number, wj.Repo.Branch, head
		}

		// 1. No reason: 2 automatic tries (30m, then 2h), then none.
		isBackoff, prBackoff, _, headBackoff := openApprovedPR("No reason backoff")
		mj1 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mj1.ID, RunnerEndInput{Attempt: mj1.Attempt, Outcome: "done"}))
		fake.Pass(29 * time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isBackoff.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected no retry at 29m, got %d", n)
		}
		if d := must(e.Issue(ctx, e.owner, isBackoff.ID))(t); d.MergeHold == nil || d.MergeHold.Kind != "retry" || d.MergeHold.NextWakeAt == nil {
			t.Fatalf("expected retry merge_hold with next_wake_at at 29m, got %+v", d.MergeHold)
		}
		fake.Pass(time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isBackoff.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected 1st auto retry at 30m, got %d", n)
		}
		mj2 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mj2.ID, RunnerEndInput{Attempt: mj2.Attempt, Outcome: "done"}))
		fake.Pass(119 * time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isBackoff.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected no 2nd auto retry at 1h59m, got %d", n)
		}
		fake.Pass(time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isBackoff.ID, jobReasonMerge); n != 3 {
			t.Fatalf("expected 2nd auto retry at 2h, got %d", n)
		}
		mj3 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mj3.ID, RunnerEndInput{Attempt: mj3.Attempt, Outcome: "done"}))
		fake.Pass(24 * time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isBackoff.ID, jobReasonMerge); n != 3 {
			t.Fatalf("expected capped at 3 jobs (1 + 2 auto retries), got %d", n)
		}
		if d := must(e.Issue(ctx, e.owner, isBackoff.ID))(t); d.MergeHold == nil || d.MergeHold.Kind != "exhausted" || d.MergeHold.AutoTries != 2 {
			t.Fatalf("expected exhausted merge_hold after 2 auto tries, got %+v", d.MergeHold)
		}
		_ = prBackoff
		_ = headBackoff

		// 1b. Reason-only hold shares the same 2-try limit (30m, then 2h, then none).
		isReason, _, _, _ := openApprovedPR("Reason-only hold")
		mjR1 := handoffOneJob(t, e, ra, "inst-1")
		reasonRes := must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjR1.ID), isReason.ID, HoldMergeInput{
			HoldReason: "waiting for CI flake check",
		}))(t)
		if !reasonRes.Held || reasonRes.Kind != "reason" || reasonRes.NextWakeAt == nil {
			t.Fatalf("expected reason hold with next_wake_at, got %+v", reasonRes)
		}
		if d := must(e.Issue(ctx, e.owner, isReason.ID))(t); d.MergeHold == nil || d.MergeHold.Kind != "reason" || d.MergeHold.Reason != "waiting for CI flake check" {
			t.Fatalf("expected reason merge_hold on issue detail, got %+v", d.MergeHold)
		}
		e.ok(e.RunnerEnd(ctx, ra, mjR1.ID, RunnerEndInput{Attempt: mjR1.Attempt, Outcome: "done"}))
		fake.Pass(30 * time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		mjR2 := handoffOneJob(t, e, ra, "inst-1")
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjR2.ID), isReason.ID, HoldMergeInput{
			HoldReason: "still checking",
		}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjR2.ID, RunnerEndInput{Attempt: mjR2.Attempt, Outcome: "done"}))
		fake.Pass(2 * time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		mjR3 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjR3.ID, RunnerEndInput{Attempt: mjR3.Attempt, Outcome: "done"}))
		fake.Pass(24 * time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isReason.ID, jobReasonMerge); n != 3 {
			t.Fatalf("expected reason-only hold capped at 3 jobs (1 + 2 auto tries), got %d", n)
		}

		// 2. Stopped by a person -> no automatic try.
		isStop, _, _, _ := openApprovedPR("Stopped by person")
		mjStop := handoffOneJob(t, e, ra, "inst-1")
		must(e.StopJob(ctx, e.owner, mjStop.ID))(t)
		fake.Pass(24 * time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isStop.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected no auto retry after person stop, got %d", n)
		}
		if d := must(e.Issue(ctx, e.owner, isStop.ID))(t); d.MergeHold == nil || d.MergeHold.Kind != "stopped" {
			t.Fatalf("expected stopped merge_hold, got %+v", d.MergeHold)
		}

		// 3. Holding question blocks automatic retry until answered.
		isQ, _, _, _ := openApprovedPR("Open holding question")
		mjQ := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjQ.ID, RunnerEndInput{Attempt: mjQ.Attempt, Outcome: "done"}))
		workerActor := Actor{UserID: worker.AgentID, Kind: "agent", AgentID: worker.AgentID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		q := must(e.AskQuestion(ctx, workerActor, isQ.ID, QuestionInput{Body: "Merge now?", Options: []string{"Yes", "No"}}))(t)
		if !q.Holds {
			t.Fatalf("expected holding question, got %+v", q)
		}
		fake.Pass(time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isQ.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected no auto retry while holding question open, got %d", n)
		}
		must(e.AnswerQuestion(ctx, e.owner, q.ID, "Yes"))(t)
		// Drain the worker's answered wake job so it no longer blocks the merge check.
		ansJob := handoffOneJob(t, e, ra, "inst-1")
		ansPoll := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64",
			Running: []RunnerRunningRef{{Job: ansJob.ID, Attempt: ansJob.Attempt}},
		}))(t)
		for _, g := range ansPoll.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		e.ok(e.RunnerEnd(ctx, ra, ansJob.ID, RunnerEndInput{Attempt: ansJob.Attempt, Outcome: "done"}))
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isQ.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected auto retry after holding question answered, got %d", n)
		}
		mjQ2 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjQ2.ID, RunnerEndInput{Attempt: mjQ2.Attempt, Outcome: "done"}))

		// 4. New head, closed PR, and verdict "changes" each end the hold.
		rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.6.0")}))(t)

		isNewHead, prNewHead, brNewHead, oldHead := openApprovedPR("New head ends hold")
		mjNH := handoffOneJob(t, e, ra, "inst-1")
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjNH.ID), isNewHead.ID, HoldMergeInput{WaitForRelease: rel.Name}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjNH.ID, RunnerEndInput{Attempt: mjNH.Attempt, Outcome: "done"}))
		h2 := repo.Commit(brNewHead, "worker", "new head")
		repo.SetPullHead(prNewHead, h2)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isNewHead.ID, repoID, prNewHead, h2, worker.AgentID, fake.Now().UnixMilli())
		readRepos()
		var oldHoldKind string
		e.ok(e.DB.Q().Get(ctx, &oldHoldKind, `SELECT hold_kind FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prNewHead, oldHead))
		if oldHoldKind != "" {
			t.Fatalf("expected old head hold cleared on new head, got %q", oldHoldKind)
		}
		if d := must(e.Issue(ctx, e.owner, isNewHead.ID))(t); d.MergeHold != nil {
			t.Fatalf("expected merge_hold nil on new head, got %+v", d.MergeHold)
		}

		isClosed, prClosed, _, _ := openApprovedPR("Closed PR ends hold")
		mjC := handoffOneJob(t, e, ra, "inst-1")
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjC.ID), isClosed.ID, HoldMergeInput{WaitForRelease: rel.Name}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjC.ID, RunnerEndInput{Attempt: mjC.Attempt, Outcome: "done"}))
		repo.Close(prClosed)
		readRepos()
		if d := must(e.Issue(ctx, e.owner, isClosed.ID))(t); d.MergeHold != nil {
			t.Fatalf("expected merge_hold nil after PR closed, got %+v", d.MergeHold)
		}

		isChg, prChg, _, headChg := openApprovedPR("Changes ends hold")
		mjChg := handoffOneJob(t, e, ra, "inst-1")
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjChg.ID), isChg.ID, HoldMergeInput{WaitForRelease: rel.Name}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjChg.ID, RunnerEndInput{Attempt: mjChg.Attempt, Outcome: "done"}))
		must(e.ReviewIssue(ctx, e.owner, isChg.ID, ReviewInput{
			Verdict: "changes", Findings: []ReviewFinding{{Where: "a.go:1", Problem: "fix it"}},
		}))(t)
		var chgHoldKind string
		e.ok(e.DB.Q().Get(ctx, &chgHoldKind, `SELECT hold_kind FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prChg, headChg))
		if chgHoldKind != "" {
			t.Fatalf("expected hold cleared after changes verdict, got %q", chgHoldKind)
		}
		if d := must(e.Issue(ctx, e.owner, isChg.ID))(t); d.MergeHold != nil {
			t.Fatalf("expected merge_hold nil after changes verdict, got %+v", d.MergeHold)
		}
		// Shipping the release does not wake the PR with changes verdict.
		must(e.ShipRelease(ctx, e.owner, rel.ID, ""))(t)
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isChg.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected no merge job after release for changes verdict, got %d", n)
		}
	})
}

func TestMergeHoldReasonAfterTemporaryRefusal(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, _, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsReviewerID: ptr(lead.AgentID),
			AgentsLeadWatch:  ptr(false),
		}))(t)

		passCI := func(head string) int64 {
			s := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/1")
			repo.Build(head, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
			return s
		}
		readRepos := func() {
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		keepRunnerOnline := func() {
			e.sql(`UPDATE runners SET last_seen_at = ?`, fake.Now().UnixMilli())
		}
		openApprovedPR := func(title string) (IssueDetail, int64, string, int64) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &worker.AgentID})
			wj := handoffOneJob(t, e, ra, "inst-1")
			repo.Branch(wj.Repo.Branch, "main")
			head := repo.Commit(wj.Repo.Branch, "worker", title)
			pr := must(e.RunnerPullRequest(ctx, ra, wj.ID, RunnerPullRequestInput{
				Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: head, Commits: []string{head}, Title: title, Body: "Done",
			}))(t)
			repo.EditPull(pr.Number, title, "Done", false)
			e.ok(e.RunnerEnd(ctx, ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{Verdict: "ok"}))(t)
			suite := passCI(head)
			return is, pr.Number, head, suite
		}
		type wakeState struct {
			Attempts  int64  `db:"attempts"`
			RefusedAt *int64 `db:"refused_at"`
			HoldKind  string `db:"hold_kind"`
			AutoTries int64  `db:"auto_tries"`
			WakeDueAt *int64 `db:"wake_due_at"`
		}
		loadWake := func(prNum int64, head string) wakeState {
			t.Helper()
			var ws wakeState
			e.ok(e.DB.Q().Get(ctx, &ws, `SELECT attempts, refused_at, hold_kind, auto_tries, wake_due_at FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prNum, head))
			return ws
		}

		// 1. Temporary refusal, then hold_reason in the same job: hold replaces the refusal,
		// schedules the 30m/2h timer, counts the wake in auto_tries, and caps at 2 auto tries (3 jobs total).
		is1, pr1, head1, suite1 := openApprovedPR("Refusal then hold_reason")
		mj1 := handoffOneJob(t, e, ra, "inst-1")
		mj1Actor := actorForJob(t, e, lead.AgentID, mj1.ID)

		repo.SetCheckSuite(suite1, "completed", "failure")
		repo.Build(head1, "FAILURE")
		_, refuseErr := e.MergeIssuePullRequest(ctx, mj1Actor, is1.ID)
		e.refused(refuseErr, "wrong_state")
		if ws := loadWake(pr1, head1); ws.Attempts != 1 || ws.RefusedAt == nil || ws.AutoTries != 0 {
			t.Fatalf("expected KUR-390 refusal state before hold_reason, got %+v", ws)
		}

		hold1 := must(e.HoldIssuePullRequest(ctx, mj1Actor, is1.ID, HoldMergeInput{HoldReason: "waiting for CI rerun"}))(t)
		if !hold1.Held || hold1.Kind != "reason" || hold1.NextWakeAt == nil {
			t.Fatalf("expected scheduled reason hold after temporary refusal, got %+v", hold1)
		}
		if ws := loadWake(pr1, head1); ws.Attempts != 1 || ws.RefusedAt != nil || ws.HoldKind != "reason" || ws.AutoTries != 0 || ws.WakeDueAt == nil {
			t.Fatalf("expected reason hold to clear refused_at and schedule wake_due_at, got %+v", ws)
		}
		e.ok(e.RunnerEnd(ctx, ra, mj1.ID, RunnerEndInput{Attempt: mj1.Attempt, Outcome: "done"}))

		// CI returns green before timer: no early KUR-390 wake while the reason hold timer is active.
		// repo.SetCheckSuite/Build tick githubtest's clock, so step to 1m before NextWakeAt.
		repo.SetCheckSuite(suite1, "completed", "success")
		repo.Build(head1, "SUCCESS")
		before1 := time.UnixMilli(*hold1.NextWakeAt).Sub(fake.Now()) - time.Minute
		if before1 <= 0 {
			t.Fatalf("expected remaining wait before 30m timer, got %v", before1)
		}
		fake.Pass(before1)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is1.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected no merge job before 30m timer, got %d (wake=%+v now=%d)", n, loadWake(pr1, head1), fake.Now().UnixMilli())
		}

		// At 30m: exactly 1 new merge job for the same head, counted as auto_tries=1.
		fake.Pass(time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is1.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected 1st auto retry at 30m after refusal+hold_reason, got %d", n)
		}
		if ws := loadWake(pr1, head1); ws.Attempts != 1 || ws.RefusedAt != nil || ws.AutoTries != 1 || ws.HoldKind != "" {
			t.Fatalf("expected auto_tries=1 and attempts=1 on mj2, got %+v", ws)
		}

		// Repeat refusal + hold_reason in mj2: waits 2h, then wakes mj3 with auto_tries=2.
		mj2 := handoffOneJob(t, e, ra, "inst-1")
		mj2Actor := actorForJob(t, e, lead.AgentID, mj2.ID)
		repo.SetCheckSuite(suite1, "completed", "failure")
		repo.Build(head1, "FAILURE")
		e.refused(skip(e.MergeIssuePullRequest(ctx, mj2Actor, is1.ID)), "wrong_state")
		hold2 := must(e.HoldIssuePullRequest(ctx, mj2Actor, is1.ID, HoldMergeInput{HoldReason: "still checking CI"}))(t)
		if !hold2.Held || hold2.NextWakeAt == nil {
			t.Fatalf("expected 2nd scheduled reason hold, got %+v", hold2)
		}
		e.ok(e.RunnerEnd(ctx, ra, mj2.ID, RunnerEndInput{Attempt: mj2.Attempt, Outcome: "done"}))
		repo.SetCheckSuite(suite1, "completed", "success")
		repo.Build(head1, "SUCCESS")
		before2 := time.UnixMilli(*hold2.NextWakeAt).Sub(fake.Now()) - time.Minute
		if before2 <= 0 {
			t.Fatalf("expected remaining wait before 2h timer, got %v", before2)
		}
		fake.Pass(before2)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is1.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected no 2nd auto retry at 1h59m, got %d", n)
		}
		fake.Pass(time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is1.ID, jobReasonMerge); n != 3 {
			t.Fatalf("expected 2nd auto retry at 2h, got %d", n)
		}
		if ws := loadWake(pr1, head1); ws.Attempts != 1 || ws.RefusedAt != nil || ws.AutoTries != 2 {
			t.Fatalf("expected auto_tries=2 and attempts=1 on mj3, got %+v", ws)
		}

		// Repeat refusal + hold_reason in mj3: limit reached, no 4th merge job.
		mj3 := handoffOneJob(t, e, ra, "inst-1")
		mj3Actor := actorForJob(t, e, lead.AgentID, mj3.ID)
		repo.SetCheckSuite(suite1, "completed", "failure")
		repo.Build(head1, "FAILURE")
		e.refused(skip(e.MergeIssuePullRequest(ctx, mj3Actor, is1.ID)), "wrong_state")
		hold3 := must(e.HoldIssuePullRequest(ctx, mj3Actor, is1.ID, HoldMergeInput{HoldReason: "giving up"}))(t)
		if !hold3.Held || hold3.NextWakeAt != nil {
			t.Fatalf("expected no further auto try after limit reached, got %+v", hold3)
		}
		e.ok(e.RunnerEnd(ctx, ra, mj3.ID, RunnerEndInput{Attempt: mj3.Attempt, Outcome: "done"}))
		repo.SetCheckSuite(suite1, "completed", "success")
		repo.Build(head1, "SUCCESS")
		fake.Pass(24 * time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is1.ID, jobReasonMerge); n != 3 {
			t.Fatalf("expected capped at 3 merge jobs (1 + 2 auto tries), got %d", n)
		}

		// 2. Reverse order (hold_reason first, then temporary refusal in the same job, or a
		// pre-existing row with hold_kind='reason' and refused_at set): sweep still fires at 30m
		// and clears refused_at so auto_tries increments to 1.
		is2, pr2, head2, suite2 := openApprovedPR("Hold then refusal")
		mjR1 := handoffOneJob(t, e, ra, "inst-1")
		mjR1Actor := actorForJob(t, e, lead.AgentID, mjR1.ID)
		must(e.HoldIssuePullRequest(ctx, mjR1Actor, is2.ID, HoldMergeInput{HoldReason: "holding first"}))(t)
		repo.SetCheckSuite(suite2, "completed", "failure")
		repo.Build(head2, "FAILURE")
		e.refused(skip(e.MergeIssuePullRequest(ctx, mjR1Actor, is2.ID)), "wrong_state")
		e.sql(`UPDATE agent_merge_wakes SET wake_due_at = NULL WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr2, head2)
		if ws := loadWake(pr2, head2); ws.RefusedAt == nil || ws.HoldKind != "reason" {
			t.Fatalf("expected refused_at set on reason hold row, got %+v", ws)
		}
		e.ok(e.RunnerEnd(ctx, ra, mjR1.ID, RunnerEndInput{Attempt: mjR1.Attempt, Outcome: "done"}))
		repo.SetCheckSuite(suite2, "completed", "success")
		repo.Build(head2, "SUCCESS")
		fake.Pass(30 * time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is2.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected pre-existing reason+refused_at row to wake at 30m, got %d", n)
		}
		if ws := loadWake(pr2, head2); ws.Attempts != 1 || ws.RefusedAt != nil || ws.AutoTries != 1 || ws.HoldKind != "" {
			t.Fatalf("expected refused_at cleared and auto_tries=1 after sweep wake, got %+v", ws)
		}
		mjR2 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjR2.ID, RunnerEndInput{Attempt: mjR2.Attempt, Outcome: "done"}))
	})
}

func TestMergeHoldLeadPauseNotPersonStop(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, _, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsReviewerID: ptr(lead.AgentID),
			AgentsLeadWatch:  ptr(false),
		}))(t)

		passCI := func(head string) {
			s := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/1")
			repo.Build(head, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		readRepos := func() {
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		keepRunnerOnline := func() {
			e.sql(`UPDATE runners SET last_seen_at = ?`, fake.Now().UnixMilli())
		}
		openApprovedPR := func(title string) (IssueDetail, int64, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &worker.AgentID})
			wj := handoffOneJob(t, e, ra, "inst-1")
			repo.Branch(wj.Repo.Branch, "main")
			head := repo.Commit(wj.Repo.Branch, "worker", title)
			pr := must(e.RunnerPullRequest(ctx, ra, wj.ID, RunnerPullRequestInput{
				Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: head, Commits: []string{head}, Title: title, Body: "Done",
			}))(t)
			repo.EditPull(pr.Number, title, "Done", false)
			e.ok(e.RunnerEnd(ctx, ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{Verdict: "ok"}))(t)
			passCI(head)
			return is, pr.Number, head
		}

		// Pause lead while merge job is open, resume after 5m, wait until 30m -> 1 new merge job.
		is1, pr1, head1 := openApprovedPR("Lead paused briefly")
		mj1 := handoffOneJob(t, e, ra, "inst-1")
		if mj1.Reason != jobReasonMerge {
			t.Fatalf("expected merge job, got %+v", mj1)
		}
		must(e.PauseAgent(ctx, e.owner, lead.AgentID))(t)
		var stoppedByPerson bool
		e.ok(e.DB.Q().Get(ctx, &stoppedByPerson, `SELECT stopped_by_person FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr1, head1))
		if stoppedByPerson {
			t.Fatalf("expected pausing the lead not to set stopped_by_person")
		}
		if d := must(e.Issue(ctx, e.owner, is1.ID))(t); d.MergeHold != nil && d.MergeHold.Kind == "stopped" {
			t.Fatalf("expected merge_hold not stopped after pausing lead, got %+v", d.MergeHold)
		}
		fake.Pass(5 * time.Minute)
		keepRunnerOnline()
		must(e.ResumeAgent(ctx, e.owner, lead.AgentID, false))(t)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is1.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected retry to wait 30m after paused job ended, got %d", n)
		}
		fake.Pass(25 * time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is1.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected 1 new merge job after resume + 30m, got %d", n)
		}
		var autoTries int64
		e.ok(e.DB.Q().Get(ctx, &autoTries, `SELECT auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr1, head1))
		if autoTries != 1 {
			t.Fatalf("expected auto_tries=1 after pause wake, got %d", autoTries)
		}
		mj2 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mj2.ID, RunnerEndInput{Attempt: mj2.Attempt, Outcome: "done"}))

		// Pause lead for longer than 30m: sweep while paused must not start a job, then resume + readRepos starts 1 job.
		is2, pr2, head2 := openApprovedPR("Lead paused past timer")
		_ = handoffOneJob(t, e, ra, "inst-1")
		must(e.PauseAgent(ctx, e.owner, lead.AgentID))(t)
		fake.Pass(35 * time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is2.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected no merge job while lead is paused, got %d", n)
		}
		must(e.ResumeAgent(ctx, e.owner, lead.AgentID, false))(t)
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is2.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected 1 new merge job once resumed past 30m, got %d", n)
		}
		e.ok(e.DB.Q().Get(ctx, &autoTries, `SELECT auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr2, head2))
		if autoTries != 1 {
			t.Fatalf("expected auto_tries=1 after long pause wake, got %d", autoTries)
		}
		mj2b := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mj2b.ID, RunnerEndInput{Attempt: mj2b.Attempt, Outcome: "done"}))

		// Stopping the single merge job on the issue via StopAgentJob still sets stopped_by_person=true.
		is3, pr3, head3 := openApprovedPR("StopAgentJob marks stopped")
		mj3 := handoffOneJob(t, e, ra, "inst-1")
		_, _, stopErr := e.StopAgentJob(ctx, e.owner, is3.ID, mj3.ID)
		e.ok(stopErr)
		e.ok(e.DB.Q().Get(ctx, &stoppedByPerson, `SELECT stopped_by_person FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr3, head3))
		if !stoppedByPerson {
			t.Fatalf("expected StopAgentJob on merge job to set stopped_by_person")
		}
		fake.Pass(24 * time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is3.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected no retry after StopAgentJob on merge job, got %d", n)
		}
	})
}

func TestMergeHoldFollowCanceledAndFailed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, _, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsFollow:     ptr(followNeeded),
			AgentsReviewerID: ptr(lead.AgentID),
			AgentsLeadWatch:  ptr(false),
		}))(t)

		passCI := func(head string) {
			s := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/1")
			repo.Build(head, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		readRepos := func() {
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		keepRunnerOnline := func() {
			e.sql(`UPDATE runners SET last_seen_at = ?`, fake.Now().UnixMilli())
		}

		is := e.issue("Follow cancel and fail", IssueInput{AssigneeID: &worker.AgentID})
		wj := handoffOneJob(t, e, ra, "inst-1")
		repo.Branch(wj.Repo.Branch, "main")
		h1 := repo.Commit(wj.Repo.Branch, "worker", "work commit")
		pr := must(e.RunnerPullRequest(ctx, ra, wj.ID, RunnerPullRequestInput{
			Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: h1, Commits: []string{h1}, Title: "Follow test", Body: "Done",
		}))(t)
		repo.EditPull(pr.Number, "Follow test", "Done", false)
		e.ok(e.RunnerEnd(ctx, ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{Verdict: "ok"}))(t)
		passCI(h1)

		// Move main so merge_pull_request queues a follow action.
		main2 := repo.Commit("main", "alice", "main moves")
		mj1 := handoffOneJob(t, e, ra, "inst-1")
		_, err1 := e.MergeIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mj1.ID), is.ID)
		e.refused(err1, "wrong_state")
		if !strings.Contains(err1.Error(), "an update merge has been queued") {
			t.Fatalf("expected follow queued message, got %q", err1.Error())
		}
		var holdKind string
		e.ok(e.DB.Q().Get(ctx, &holdKind, `SELECT hold_kind FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr.Number, h1))
		if holdKind != "follow" {
			t.Fatalf("expected hold_kind='follow', got %q", holdKind)
		}

		// Runner defers (cancels) the follow action while mj1 is active, and simulate no active follow left after mj1 ends.
		poll1 := must(e.PollRunner(ctx, ra, RunnerPollInput{Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64", Running: []RunnerRunningRef{{Job: mj1.ID, Attempt: mj1.Attempt}}}))(t)
		if len(poll1.GitActions) != 1 {
			t.Fatalf("expected 1 git action handed out, got %+v", poll1.GitActions)
		}
		e.ok(e.RunnerGitActionResult(ctx, ra, poll1.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "deferred", TargetOID: main2, Detail: "active job will merge between turns",
		}))
		// Mark prior defers at limit so RunnerEnd won't re-queue a fresh follow action.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, fake.Now().UnixMilli(), mj1.ID)

		// Immediately after end, still in 30m backoff -> no 2nd merge job yet.
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is.ID, jobReasonMerge); n != 1 {
			t.Fatalf("expected canceled follow to wait 30m, got %d merge jobs", n)
		}
		fake.Pass(30 * time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is.ID, jobReasonMerge); n != 2 {
			t.Fatalf("expected 1st auto retry after canceled update merge, got %d", n)
		}

		// Second merge job queues another follow action, which FAILS -> uses 2nd auto try AT ONCE.
		polled2 := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:     1,
		}))(t)
		if len(polled2.Jobs) != 1 {
			t.Fatalf("expected 1 merge job (mj2), got %d", len(polled2.Jobs))
		}
		mj2 := polled2.Jobs[0]
		if !strings.Contains(mj2.Prompt, "Update merge was canceled") {
			t.Fatalf("expected canceled update note in prompt, got %q", mj2.Prompt)
		}
		_, err2 := e.MergeIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mj2.ID), is.ID)
		e.refused(err2, "wrong_state")
		if !strings.Contains(err2.Error(), "an update merge has been queued") {
			t.Fatalf("expected 2nd follow queued message, got %q", err2.Error())
		}
		poll2 := must(e.PollRunner(ctx, ra, RunnerPollInput{Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64", Running: []RunnerRunningRef{{Job: mj2.ID, Attempt: mj2.Attempt}}}))(t)
		if len(poll2.GitActions) != 1 {
			t.Fatalf("expected 2nd git action handed out, got %+v", poll2.GitActions)
		}
		e.ok(e.RunnerGitActionResult(ctx, ra, poll2.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "failed", TargetOID: main2, Detail: "push rejected",
		}))
		e.ok(e.RunnerEnd(ctx, ra, mj2.ID, RunnerEndInput{Attempt: mj2.Attempt, Outcome: "done"}))
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is.ID, jobReasonMerge); n != 3 {
			t.Fatalf("expected failed follow to trigger 2nd auto try at once, got %d", n)
		}
		mj3 := handoffOneJob(t, e, ra, "inst-1")
		if !strings.Contains(mj3.Prompt, "Update merge failed: push rejected") {
			t.Fatalf("expected failed update note in prompt, got %q", mj3.Prompt)
		}
		e.ok(e.RunnerEnd(ctx, ra, mj3.ID, RunnerEndInput{Attempt: mj3.Attempt, Outcome: "done"}))

		// Limit reached (2 auto tries spent) -> no 4th merge job even 24h later.
		fake.Pass(24 * time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is.ID, jobReasonMerge); n != 3 {
			t.Fatalf("expected cap at 3 merge jobs (1 + 2 auto tries), got %d", n)
		}
	})
}

func TestMergeHoldIdleLeadNotice(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, _, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsReviewerID: ptr(lead.AgentID),
		}))(t)

		passCI := func(head string) {
			s := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/1")
			repo.Build(head, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		keepRunnerOnline := func() {
			e.sql(`UPDATE runners SET last_seen_at = ?`, fake.Now().UnixMilli())
		}
		openApprovedPR := func(title string) (IssueDetail, int64, string, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &worker.AgentID})
			wj := handoffOneJob(t, e, ra, "inst-1")
			if wj.Repo == nil || wj.Reason == jobReasonMerge || wj.Reason == jobReasonReview {
				t.Fatalf("expected worker job for %s, got id=%s reason=%s agent=%s", title, wj.ID, wj.Reason, wj.Agent.ID)
			}
			repo.Branch(wj.Repo.Branch, "main")
			head := repo.Commit(wj.Repo.Branch, "worker", title)
			pr, prErr := e.RunnerPullRequest(ctx, ra, wj.ID, RunnerPullRequestInput{
				Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: head, Commits: []string{head}, Title: title, Body: "Done",
			})
			if prErr != nil {
				t.Fatalf("RunnerPullRequest failed for %s (job=%s reason=%s agent=%s worker=%s): %v", title, wj.ID, wj.Reason, wj.Agent.ID, worker.AgentID, prErr)
			}
			repo.EditPull(pr.Number, title, "Done", false)
			e.ok(e.RunnerEnd(ctx, ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{Verdict: "ok"}))(t)
			passCI(head)
			return is, pr.Number, wj.Repo.Branch, head
		}

		rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.5.10")}))(t)

		// PR 1: held for planned release (should be listed).
		isRel, prRel, brRel, _ := openApprovedPR("Idle held release")
		mjRel := handoffOneJob(t, e, ra, "inst-1")
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjRel.ID), isRel.ID, HoldMergeInput{
			WaitForRelease: rel.Name, HoldReason: "tag first",
		}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjRel.ID, RunnerEndInput{Attempt: mjRel.Attempt, Outcome: "done"}))

		// PR 2: automatic tries used up (should be listed).
		_, prExh, _, headExh := openApprovedPR("Idle exhausted")
		mjExh := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjExh.ID, RunnerEndInput{Attempt: mjExh.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_merge_wakes SET auto_tries = 2 WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prExh, headExh)

		// PR 4: try still to come (must NOT be listed).
		isDue, prDue, _, headDue := openApprovedPR("Idle due later")
		mjDue := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjDue.ID, RunnerEndInput{Attempt: mjDue.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_merge_wakes SET wake_due_at = ? WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, fake.Now().Add(time.Hour).UnixMilli(), repoID, prDue, headDue)

		// PR 3: open merge job (must NOT be listed).
		isOpen, _, _, _ := openApprovedPR("Idle open job")
		mjOpen := handoffOneJob(t, e, ra, "inst-1")

		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		var msgs []string
		e.ok(e.DB.Q().Select(ctx, &msgs, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at, id`, jobReasonLeadWaiting))
		if len(msgs) != 1 {
			t.Fatalf("expected 1 lead_waiting message, got %d", len(msgs))
		}
		msg := msgs[0]
		for _, want := range []string{fmt.Sprintf("PR #%d", prRel), "2.5.10", "tag first", fmt.Sprintf("PR #%d", prExh), "automatic merge tries used up"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("expected idle notice to contain %q:\n%s", want, msg)
			}
		}
		for _, forbid := range []string{isOpen.Key, isDue.Key} {
			if strings.Contains(msg, forbid) {
				t.Fatalf("expected idle notice to exclude %s:\n%s", forbid, msg)
			}
		}
		e.ok(e.RunnerEnd(ctx, ra, mjOpen.ID, RunnerEndInput{Attempt: mjOpen.Attempt, Outcome: "done"}))
		// Drain the lead_waiting talk job so it does not precede mjNew later.
		lwJob := handoffOneJob(t, e, ra, "inst-1")
		lwPoll := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64",
			Running: []RunnerRunningRef{{Job: lwJob.ID, Attempt: lwJob.Attempt}},
		}))(t)
		for _, g := range lwPoll.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		e.ok(e.RunnerEnd(ctx, ra, lwJob.ID, RunnerEndInput{Attempt: lwJob.Attempt, Outcome: "done"}))

		// Even 25 hours later (past lead_waiting_named 24h TTL), the same heads are NOT named again.
		// First cancel PR 4's scheduled try so it doesn't queue a merge job at +25h and interfere with handoffOneJob.
		e.sql(`UPDATE agent_merge_wakes SET wake_due_at = NULL, stopped_by_person = TRUE WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prDue, headDue)
		fake.Pass(25 * time.Hour)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadWaiting); n != 1 {
			t.Fatalf("expected same heads not repeated after 25h, got %d messages", n)
		}

		// A new head on PR 1 held for the release IS named once again.
		hNew := repo.Commit(brRel, "worker", "new head for idle notice")
		repo.SetPullHead(prRel, hNew)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isRel.ID, repoID, prRel, hNew, worker.AgentID, fake.Now().UnixMilli())
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		must(e.ReviewIssue(ctx, e.owner, isRel.ID, ReviewInput{Verdict: "ok"}))(t)
		passCI(hNew)
		mjNew := handoffOneJob(t, e, ra, "inst-1")
		if mjNew.Reason != jobReasonMerge || mjNew.Issue.ID != isRel.ID {
			t.Fatalf("expected merge job for %s new head, got reason=%q issue=%+v", isRel.Key, mjNew.Reason, mjNew.Issue)
		}
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjNew.ID), isRel.ID, HoldMergeInput{WaitForRelease: rel.Name}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjNew.ID, RunnerEndInput{Attempt: mjNew.Attempt, Outcome: "done"}))
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadWaiting); n != 2 {
			t.Fatalf("expected new head named once again, got %d messages", n)
		}
	})
}

func TestSweepAgentMergeWakesPast200ReleaseHolds(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		e.clock = fake.Now
		repo := fake.NewRepo("nova-works/sweep", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRun:    ptr(true),
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeTopAgent),
		}))(t)

		rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.9.0")}))(t)
		heldIssue := e.issue("Planned release holds", IssueInput{})
		retryIssue := e.issue("Retry after ended merge job", IssueInput{})
		dueIssue := e.issue("Due retry after holds", IssueInput{})

		now := fake.Now()
		nowMs := now.UnixMilli()
		baseMs := now.Add(-2 * time.Hour).UnixMilli()
		retryJobID := store.NewID()
		const (
			prRetry = int64(maxLeadSweepBatch + 1)
			prDue   = int64(maxLeadSweepBatch + 2)
		)
		headRetry := fmt.Sprintf("head-%04d", prRetry)
		headDue := fmt.Sprintf("head-%04d", prDue)

		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			for i := int64(1); i <= maxLeadSweepBatch; i++ {
				head := fmt.Sprintf("head-%04d", i)
				branch := fmt.Sprintf("feat-%04d", i)
				url := fmt.Sprintf("https://github.com/nova-works/sweep/pull/%d", i)
				if err := q.Exec(ctx, `INSERT INTO git_changes (id, repo_id, number, title, url, branch, base, head, state, fork, changed_at, created_at)
					VALUES (?, ?, ?, ?, ?, ?, 'main', ?, 'open', FALSE, ?, ?)`,
					store.NewID(), repoID, i, fmt.Sprintf("Held PR %d", i), url, branch, head, baseMs, baseMs); err != nil {
					return err
				}
				if err := q.Exec(ctx, `INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, head_sha, created_at)
					VALUES (?, ?, ?, ?, ?, ?)`,
					repoID, i, heldIssue.ID, branch, head, baseMs); err != nil {
					return err
				}
				if err := q.Exec(ctx, `INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, hold_kind, hold_reason, wait_release_id, wait_release_name, created_at, updated_at)
					VALUES (?, ?, ?, ?, 'release', 'wait for release', ?, ?, ?, ?)`,
					repoID, i, head, heldIssue.ID, rel.ID, rel.Name, baseMs, baseMs); err != nil {
					return err
				}
			}

			// Row 201 shares updated_at with row 200 to cover keyset tie-breaking across pages.
			if err := q.Exec(ctx, `INSERT INTO agent_jobs (id, issue_id, project_id, reason, state, attempt, created_at, ended_at)
				VALUES (?, ?, ?, ?, 'failed', 1, ?, ?)`,
				retryJobID, retryIssue.ID, e.p.ID, jobReasonMerge, nowMs-2*time.Hour.Milliseconds(), nowMs-time.Hour.Milliseconds()); err != nil {
				return err
			}
			if err := q.Exec(ctx, `INSERT INTO git_changes (id, repo_id, number, title, url, branch, base, head, state, fork, changed_at, created_at)
				VALUES (?, ?, ?, 'Retry PR', ?, 'feat-retry', 'main', ?, 'open', FALSE, ?, ?)`,
				store.NewID(), repoID, prRetry, fmt.Sprintf("https://github.com/nova-works/sweep/pull/%d", prRetry), headRetry, baseMs, baseMs); err != nil {
				return err
			}
			if err := q.Exec(ctx, `INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, head_sha, created_at)
				VALUES (?, ?, ?, 'feat-retry', ?, ?)`,
				repoID, prRetry, retryIssue.ID, headRetry, baseMs); err != nil {
				return err
			}
			if err := q.Exec(ctx, `INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, job_id, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				repoID, prRetry, headRetry, retryIssue.ID, retryJobID, baseMs, baseMs); err != nil {
				return err
			}

			// Row 202 has a strictly newer updated_at.
			if err := q.Exec(ctx, `INSERT INTO git_changes (id, repo_id, number, title, url, branch, base, head, state, fork, changed_at, created_at)
				VALUES (?, ?, ?, 'Due PR', ?, 'feat-due', 'main', ?, 'open', FALSE, ?, ?)`,
				store.NewID(), repoID, prDue, fmt.Sprintf("https://github.com/nova-works/sweep/pull/%d", prDue), headDue, baseMs+1000, baseMs+1000); err != nil {
				return err
			}
			if err := q.Exec(ctx, `INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, head_sha, created_at)
				VALUES (?, ?, ?, 'feat-due', ?, ?)`,
				repoID, prDue, dueIssue.ID, headDue, baseMs+1000); err != nil {
				return err
			}
			if err := q.Exec(ctx, `INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, wake_due_at, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				repoID, prDue, headDue, dueIssue.ID, nowMs-1000, baseMs+1000, baseMs+1000); err != nil {
				return err
			}
			return nil
		}))
		e.sql(`UPDATE git_repos SET asked_at = NULL WHERE id = ?`, repoID)

		e.ok(e.sweepAgentMergeWakes(ctx, now))

		if n := e.count(`SELECT COUNT(*) FROM agent_merge_wakes WHERE repo_id = ? AND pr_number <= ? AND hold_kind = 'release' AND updated_at = ?`,
			repoID, maxLeadSweepBatch, baseMs); n != maxLeadSweepBatch {
			t.Fatalf("expected all %d planned release holds to remain unchanged, got %d", maxLeadSweepBatch, n)
		}
		for _, tc := range []struct {
			name string
			pr   int64
			head string
		}{
			{"ended merge job", prRetry, headRetry},
			{"due retry", prDue, headDue},
		} {
			var row struct {
				WakeKind  string `db:"wake_kind"`
				WakeDueAt *int64 `db:"wake_due_at"`
				UpdatedAt int64  `db:"updated_at"`
			}
			e.ok(e.DB.Q().Get(ctx, &row, `SELECT wake_kind, wake_due_at, updated_at FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
				repoID, tc.pr, tc.head))
			if row.WakeKind != "auto" || row.WakeDueAt != nil || row.UpdatedAt != nowMs {
				t.Fatalf("%s: expected wake_kind=auto wake_due_at=nil updated_at=%d, got %+v", tc.name, nowMs, row)
			}
		}
		var askedAt *int64
		e.ok(e.DB.Q().Get(ctx, &askedAt, `SELECT asked_at FROM git_repos WHERE id = ?`, repoID))
		if askedAt == nil || *askedAt != nowMs {
			t.Fatalf("expected git_repos.asked_at=%d after retry wake, got %v", nowMs, askedAt)
		}
	})
}

func TestReviewRequeueAfterChangesWhileInReview(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, _, _, _, repo, _ := setupAutoMergeWorld(t, e)
		inProgress := e.p.status("In Progress")
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsPullRequest),
			AgentsReviewerID: ptr(lead.AgentID),
		}))(t)

		passCI := func(head string) {
			s := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/1")
			repo.Build(head, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		reviewJobCount := func(issueID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, issueID, jobReasonReview)
		}

		// Subcase A: changes on h1 -> repaired to h2 -> In Review before CI green (no review job yet) -> h3 pushed without status change -> CI green -> exactly 1 review job.
		isA := e.issue("Changes then new head in review", IssueInput{AssigneeID: &worker.AgentID})
		wjA := handoffOneJob(t, e, ra, "inst-1")
		repo.Branch(wjA.Repo.Branch, "main")
		h1 := repo.Commit(wjA.Repo.Branch, "worker", "first")
		prA := must(e.RunnerPullRequest(ctx, ra, wjA.ID, RunnerPullRequestInput{
			Attempt: wjA.Attempt, Branch: wjA.Repo.Branch, Head: h1, Commits: []string{h1}, Title: "PR A", Body: "Body",
		}))(t)
		repo.EditPull(prA.Number, "PR A", "Body", false)
		e.ok(e.RunnerEnd(ctx, ra, wjA.ID, RunnerEndInput{Attempt: wjA.Attempt, Outcome: "done"}))
		passCI(h1)
		revA1 := handoffOneJob(t, e, ra, "inst-1")
		if revA1.Reason != jobReasonReview {
			t.Fatalf("expected initial review job, got %+v", revA1)
		}
		must(e.ReviewIssue(ctx, actorForJob(t, e, lead.AgentID, revA1.ID), isA.ID, ReviewInput{
			Verdict: "changes", Findings: []ReviewFinding{{Where: "main.go:1", Problem: "fix bug"}},
		}))(t)
		e.ok(e.RunnerEnd(ctx, ra, revA1.ID, RunnerEndInput{Attempt: revA1.Attempt, Outcome: "done"}))
		fixA := handoffOneJob(t, e, ra, "inst-1")
		h2 := repo.Commit(wjA.Repo.Branch, "worker", "repair h2")
		repo.SetPullHead(prA.Number, h2)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isA.ID, mustRepoID(t, e), prA.Number, h2, worker.AgentID, fake.Now().UnixMilli())
		e.ok(e.RunnerEnd(ctx, ra, fixA.ID, RunnerEndInput{Attempt: fixA.Attempt, Outcome: "done"}))
		// Move to In Review before CI is green (by owner so afterStatusToReview doesn't start h2's job).
		must(e.UpdateIssue(ctx, e.owner, isA.ID, IssueInput{StatusID: &reviewStatus}))(t)
		if n := reviewJobCount(isA.ID); n != 1 {
			t.Fatalf("expected still 1 review job before CI green, got %d", n)
		}
		// Push h3 without changing status.
		fake.Pass(time.Minute)
		h3 := repo.Commit(wjA.Repo.Branch, "worker", "extra commit h3")
		repo.SetPullHead(prA.Number, h3)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isA.ID, mustRepoID(t, e), prA.Number, h3, worker.AgentID, fake.Now().UnixMilli())
		passCI(h3)
		if n := reviewJobCount(isA.ID); n != 2 {
			t.Fatalf("expected exactly 1 new review job for h3 after green CI (total 2), got %d", n)
		}
		// Repeating ReadGitRepos keeps 1 review job for h3.
		passCI(h3)
		if n := reviewJobCount(isA.ID); n != 2 {
			t.Fatalf("expected no duplicate review job for h3, got %d", n)
		}
		revA2 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, revA2.ID, RunnerEndInput{Attempt: revA2.Attempt, Outcome: "done"}))

		// Subcase B: agent sets In Review on h2 (afterStatusToReview starts 1 job for h2) -> CI green on h2 -> still 1 job;
		// h3 pushed while h2 job is open -> CI green on h3 -> still 1 job, and once h2 job ends without verdict, h3 gets 1 job.
		isB := e.issue("Agent sets in review before CI", IssueInput{AssigneeID: &worker.AgentID})
		wjB := handoffOneJob(t, e, ra, "inst-1")
		repo.Branch(wjB.Repo.Branch, "main")
		bh1 := repo.Commit(wjB.Repo.Branch, "worker", "b1")
		prB := must(e.RunnerPullRequest(ctx, ra, wjB.ID, RunnerPullRequestInput{
			Attempt: wjB.Attempt, Branch: wjB.Repo.Branch, Head: bh1, Commits: []string{bh1}, Title: "PR B", Body: "Body",
		}))(t)
		repo.EditPull(prB.Number, "PR B", "Body", false)
		e.ok(e.RunnerEnd(ctx, ra, wjB.ID, RunnerEndInput{Attempt: wjB.Attempt, Outcome: "done"}))
		passCI(bh1)
		revB1 := handoffOneJob(t, e, ra, "inst-1")
		must(e.ReviewIssue(ctx, actorForJob(t, e, lead.AgentID, revB1.ID), isB.ID, ReviewInput{
			Verdict: "changes", Findings: []ReviewFinding{{Where: "b.go:1", Problem: "fix"}},
		}))(t)
		e.ok(e.RunnerEnd(ctx, ra, revB1.ID, RunnerEndInput{Attempt: revB1.Attempt, Outcome: "done"}))
		fixB := handoffOneJob(t, e, ra, "inst-1")
		bh2 := repo.Commit(wjB.Repo.Branch, "worker", "b2")
		repo.SetPullHead(prB.Number, bh2)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isB.ID, mustRepoID(t, e), prB.Number, bh2, worker.AgentID, fake.Now().UnixMilli())
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		must(e.UpdateIssue(ctx, actorForJob(t, e, worker.AgentID, fixB.ID), isB.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, ra, fixB.ID, RunnerEndInput{Attempt: fixB.Attempt, Outcome: "done"}))
		if n := reviewJobCount(isB.ID); n != 2 {
			t.Fatalf("expected afterStatusToReview to start review for bh2 (total 2), got %d", n)
		}
		passCI(bh2)
		if n := reviewJobCount(isB.ID); n != 2 {
			t.Fatalf("expected requeueStaleReviewOnce to count review started by afterStatusToReview for bh2, got %d", n)
		}
		revB2 := handoffOneJob(t, e, ra, "inst-1")
		// Push bh3 while revB2 (for bh2) is still running and turn CI green on bh3.
		bh3 := repo.Commit(wjB.Repo.Branch, "worker", "b3")
		repo.SetPullHead(prB.Number, bh3)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isB.ID, mustRepoID(t, e), prB.Number, bh3, worker.AgentID, fake.Now().UnixMilli())
		passCI(bh3)
		if n := reviewJobCount(isB.ID); n != 2 {
			t.Fatalf("expected no duplicate review job while revB2 is open, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_pr_events WHERE pr_number = ? AND head_sha = ? AND kind = 'review'`, prB.Number, bh3); n != 0 {
			t.Fatalf("expected requeue event for bh3 not burned while revB2 is open, got %d", n)
		}
		// End revB2 without verdict -> next green CI read queues 1 review job for bh3 (event was not burned).
		e.ok(e.RunnerEnd(ctx, ra, revB2.ID, RunnerEndInput{Attempt: revB2.Attempt, Outcome: "done"}))
		passCI(bh3)
		if n := reviewJobCount(isB.ID); n != 3 {
			t.Fatalf("expected 1 review job for bh3 once revB2 ended without verdict (total 3), got %d", n)
		}
		revB3 := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, revB3.ID, RunnerEndInput{Attempt: revB3.Attempt, Outcome: "done"}))

		// Subcase C: clean base merge while already in In Review after changes starts NO review.
		isC := e.issue("Clean base merge after changes", IssueInput{AssigneeID: &worker.AgentID})
		wjC := handoffOneJob(t, e, ra, "inst-1")
		repo.Branch(wjC.Repo.Branch, "main")
		ch1 := repo.CommitWithFiles(wjC.Repo.Branch, "worker", "c1", github.CommitFile{
			SHA: "c1", Filename: "c.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package c",
		})
		prC := must(e.RunnerPullRequest(ctx, ra, wjC.ID, RunnerPullRequestInput{
			Attempt: wjC.Attempt, Branch: wjC.Repo.Branch, Head: ch1, Commits: []string{ch1}, Title: "PR C", Body: "Body",
		}))(t)
		repo.EditPull(prC.Number, "PR C", "Body", false)
		e.ok(e.RunnerEnd(ctx, ra, wjC.ID, RunnerEndInput{Attempt: wjC.Attempt, Outcome: "done"}))
		passCI(ch1)
		revC1 := handoffOneJob(t, e, ra, "inst-1")
		must(e.ReviewIssue(ctx, actorForJob(t, e, lead.AgentID, revC1.ID), isC.ID, ReviewInput{
			Verdict: "changes", Findings: []ReviewFinding{{Where: "c.go:1", Problem: "fix"}},
		}))(t)
		e.ok(e.RunnerEnd(ctx, ra, revC1.ID, RunnerEndInput{Attempt: revC1.Attempt, Outcome: "done"}))
		fixC := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, fixC.ID, RunnerEndInput{Attempt: fixC.Attempt, Outcome: "done"}))
		must(e.UpdateIssue(ctx, e.owner, isC.ID, IssueInput{StatusID: &reviewStatus}))(t)
		repo.CommitWithFiles("main", "alice", "unrelated main", github.CommitFile{
			SHA: "m1", Filename: "other.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package other",
		})
		chMerge := repo.MergeBranch(wjC.Repo.Branch, "main", "worker", "Merge main")
		repo.SetPullHead(prC.Number, chMerge)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isC.ID, mustRepoID(t, e), prC.Number, chMerge, worker.AgentID, fake.Now().UnixMilli())
		passCI(chMerge)
		if n := reviewJobCount(isC.ID); n != 1 {
			t.Fatalf("expected no review job for clean base merge after changes, got %d", n)
		}
		_ = inProgress
	})
}

func mustRepoID(t *testing.T, e *env) string {
	t.Helper()
	var id string
	e.ok(e.DB.Q().Get(t.Context(), &id, `SELECT id FROM git_repos LIMIT 1`))
	return id
}

func TestMergeWakeBehindMainUpdatesAndRespectsHolds(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, accID, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsFollow:     ptr(followNeeded),
			AgentsReviewerID: ptr(lead.AgentID),
			AgentsLeadWatch:  ptr(false),
		}))(t)

		baseTransport := fake.Client().Transport
		var compareCalls int
		var failCompare bool
		e.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/compare/") {
				compareCalls++
				if failCompare {
					return &http.Response{
						StatusCode: http.StatusInternalServerError,
						Header:     make(http.Header),
						Body:       http.NoBody,
						Request:    r,
					}, nil
				}
			}
			return baseTransport.RoundTrip(r)
		})}
		e.dropGitClient(accID)

		readRepos := func() {
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		passCI := func(head string) {
			s := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/"+head)
			repo.Build(head, "SUCCESS")
			readRepos()
		}
		openApprovedPR := func(title string) (IssueDetail, int64, string, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &worker.AgentID})
			wj := handoffOneJob(t, e, ra, "inst-1")
			if wj.Repo == nil || wj.Reason == jobReasonMerge || wj.Reason == jobReasonReview {
				t.Fatalf("expected worker job for %s, got id=%s reason=%s", title, wj.ID, wj.Reason)
			}
			repo.Branch(wj.Repo.Branch, "main")
			head := repo.CommitWithFiles(wj.Repo.Branch, "worker", title, github.CommitFile{
				SHA: store.NewID(), Filename: title + ".go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
			})
			pr := must(e.RunnerPullRequest(ctx, ra, wj.ID, RunnerPullRequestInput{
				Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: head, Commits: []string{head}, Title: title, Body: "Done",
			}))(t)
			repo.EditPull(pr.Number, title, "Done", false)
			e.ok(e.RunnerEnd(ctx, ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{Verdict: "ok"}))(t)
			return is, pr.Number, wj.Repo.Branch, head
		}
		followCount := func(prNum int64) int {
			return e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND kind = 'follow'`, repoID, prNum)
		}
		mergeJobCount := func(issueID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, issueID, jobReasonMerge)
		}

		// 1. Behind main: queues one before_merge follow action (held_by NULL, job_id NULL) and zero merge jobs;
		// second visit for the same head and main makes zero compare calls and queues no second update;
		// merged new head with green CI queues one merge job and zero extra review jobs.
		is1, pr1, br1, h1 := openApprovedPR("BehindBeforeWake")
		main2 := repo.CommitWithFiles("main", "alice", "Move main 2", github.CommitFile{
			SHA: "m2", Filename: "main2.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
		})
		compareCalls = 0
		passCI(h1)
		if compareCalls != 1 || followCount(pr1) != 1 || mergeJobCount(is1.ID) != 0 {
			t.Fatalf("behind PR: expected compare=1 follow=1 mergeJobs=0, got compare=%d follow=%d mergeJobs=%d", compareCalls, followCount(pr1), mergeJobCount(is1.ID))
		}
		var w1 struct {
			JobID    *string `db:"job_id"`
			HoldKind string  `db:"hold_kind"`
			HeldBy   *string `db:"held_by"`
		}
		e.ok(e.DB.Q().Get(ctx, &w1, `SELECT job_id, hold_kind, held_by FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr1, h1))
		if w1.JobID != nil || w1.HoldKind != "follow" || w1.HeldBy != nil {
			t.Fatalf("expected jobless follow hold without held_by, got %+v", w1)
		}
		var actReason string
		e.ok(e.DB.Q().Get(ctx, &actReason, `SELECT reason FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND kind = 'follow'`, repoID, pr1))
		if actReason != "before_merge" {
			t.Fatalf("expected follow reason before_merge, got %q", actReason)
		}
		if d := must(e.Issue(ctx, e.owner, is1.ID))(t); d.MergeHold == nil || d.MergeHold.Kind != "follow" || d.MergeHold.HeldBy != nil {
			t.Fatalf("expected IssueDetail.merge_hold follow with nil held_by, got %+v", d.MergeHold)
		}

		// Second visit while held: zero compare calls, still one follow action and zero merge jobs.
		compareCalls = 0
		readRepos()
		if compareCalls != 0 || followCount(pr1) != 1 || mergeJobCount(is1.ID) != 0 {
			t.Fatalf("second visit on held follow: expected compare=0 follow=1 mergeJobs=0, got compare=%d follow=%d mergeJobs=%d", compareCalls, followCount(pr1), mergeJobCount(is1.ID))
		}

		// Complete update merge -> new head m2 turns green -> approval on h1 still counts -> 1 merge job, 0 extra reviews.
		poll1 := must(e.PollRunner(ctx, ra, RunnerPollInput{Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64"}))(t)
		if len(poll1.GitActions) != 1 || poll1.GitActions[0].ExpectedHead != h1 || poll1.GitActions[0].TargetSHA != main2 {
			t.Fatalf("expected 1 follow action for (%s, %s), got %+v", h1, main2, poll1.GitActions)
		}
		m2 := repo.MergeBranch(br1, "main", "worker", "Merge main")
		repo.SetPullHead(pr1, m2)
		e.ok(e.RunnerGitActionResult(ctx, ra, poll1.GitActions[0].ID, RunnerGitActionResultInput{
			Status: "merged", HeadOID: m2, TargetOID: main2,
		}))
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		passCI(m2)
		if mergeJobCount(is1.ID) != 1 {
			t.Fatalf("expected 1 merge job on green updated head %s, got %d", m2, mergeJobCount(is1.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, is1.ID, jobReasonReview); n != 0 {
			t.Fatalf("expected no review job on clean follow merge, got %d", n)
		}
		mj1 := handoffOneJob(t, e, ra, "inst-1")
		if mj1.Reason != jobReasonMerge || mj1.Issue.ID != is1.ID {
			t.Fatalf("expected merge job for %s, got reason=%q issue=%+v", is1.Key, mj1.Reason, mj1.Issue)
		}
		e.ok(e.RunnerEnd(ctx, ra, mj1.ID, RunnerEndInput{Attempt: mj1.Attempt, Outcome: "done"}))
		// Prevent old head/auto-retries from interfering with subsequent handoffOneJob calls.
		e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, is1.ID)

		// 2. Held PR (release hold) when main moves: neither compare, update, nor new merge job.
		rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.7.0")}))(t)
		isHeld, prHeld, _, hHeld := openApprovedPR("HeldReleaseNoUpdate")
		passCI(hHeld)
		mjHeld := handoffOneJob(t, e, ra, "inst-1")
		must(e.HoldIssuePullRequest(ctx, actorForJob(t, e, lead.AgentID, mjHeld.ID), isHeld.ID, HoldMergeInput{WaitForRelease: rel.Name}))(t)
		e.ok(e.RunnerEnd(ctx, ra, mjHeld.ID, RunnerEndInput{Attempt: mjHeld.Attempt, Outcome: "done"}))
		repo.CommitWithFiles("main", "alice", "Move main 3", github.CommitFile{
			SHA: "m3", Filename: "main3.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
		})
		compareCalls = 0
		readRepos()
		if compareCalls != 0 || followCount(prHeld) != 0 || mergeJobCount(isHeld.ID) != 1 {
			t.Fatalf("held PR: expected compare=0 follow=0 mergeJobs=1, got compare=%d follow=%d mergeJobs=%d", compareCalls, followCount(prHeld), mergeJobCount(isHeld.ID))
		}
		// Shipping the release on an eligible wake (auto_tries=0, no refusal, not stopped) queues an update merge first.
		must(e.ShipRelease(ctx, e.owner, rel.ID, ""))(t)
		readRepos()
		if followCount(prHeld) != 1 || mergeJobCount(isHeld.ID) != 1 {
			t.Fatalf("eligible release wake while behind: expected follow=1 mergeJobs=1, got follow=%d mergeJobs=%d", followCount(prHeld), mergeJobCount(isHeld.ID))
		}
		// Clear the queued follow action and hold so subsequent tests stay clean.
		e.sql(`UPDATE runner_git_actions SET state = 'canceled', detail = 'test cleanup' WHERE repo_id = ? AND pr_number = ?`, repoID, prHeld)
		e.sql(`UPDATE agent_merge_wakes SET hold_kind = '', follow_action_id = NULL, stopped_by_person = TRUE WHERE issue_id = ?`, isHeld.ID)

		// 3. Release wakes with auto_tries exhausted, stopped_by_person, or refused_at set wake the lead directly (no update).
		for _, tc := range []struct {
			name string
			sql  string
		}{
			{"exhausted", `UPDATE agent_merge_wakes SET auto_tries = 2 WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`},
			{"stopped", `UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`},
			{"refused", `UPDATE agent_merge_wakes SET refused_reason = 'temp', refused_at = 1 WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`},
		} {
			isT, prT, _, hT := openApprovedPR("RelDirect" + tc.name)
			repo.CommitWithFiles("main", "alice", "Move main "+tc.name, github.CommitFile{
				SHA: store.NewID(), Filename: "m_" + tc.name + ".go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
			})
			e.sql(`INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, attempts, wake_kind, created_at, updated_at)
				VALUES (?, ?, ?, ?, 1, 'release', ?, ?)`, repoID, prT, hT, isT.ID, fake.Now().UnixMilli(), fake.Now().UnixMilli())
			e.sql(tc.sql, repoID, prT, hT)
			compareCalls = 0
			passCI(hT)
			if compareCalls != 0 || followCount(prT) != 0 || mergeJobCount(isT.ID) != 1 {
				t.Fatalf("release wake (%s): expected compare=0 follow=0 mergeJobs=1, got compare=%d follow=%d mergeJobs=%d", tc.name, compareCalls, followCount(prT), mergeJobCount(isT.ID))
			}
			mjT := handoffOneJob(t, e, ra, "inst-1")
			e.ok(e.RunnerEnd(ctx, ra, mjT.ID, RunnerEndInput{Attempt: mjT.Attempt, Outcome: "done"}))
			e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isT.ID)
		}

		// 4. Failing GitHub comparison wakes the lead directly without queueing an update.
		isFail, prFail, _, hFail := openApprovedPR("CompareFails")
		failCompare = true
		compareCalls = 0
		passCI(hFail)
		failCompare = false
		if compareCalls != 1 || followCount(prFail) != 0 || mergeJobCount(isFail.ID) != 1 {
			t.Fatalf("failing compare: expected compare=1 follow=0 mergeJobs=1, got compare=%d follow=%d mergeJobs=%d", compareCalls, followCount(prFail), mergeJobCount(isFail.ID))
		}
		mjFail := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjFail.ID, RunnerEndInput{Attempt: mjFail.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isFail.ID)

		// 5. Open lead job blocks queueing an update merge until the lead job ends.
		isBusy, prBusy, _, hBusy := openApprovedPR("LeadBusyNoUpdate")
		repo.CommitWithFiles("main", "alice", "Move main busy", github.CommitFile{
			SHA: "mbusy", Filename: "mbusy.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
		})
		must(e.PostTalkMessage(ctx, e.owner, e.p.ID, lead.AgentID, "Check busy"))(t)
		leadTalk := handoffOneJob(t, e, ra, "inst-1")
		leadIn := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64",
			Running: []RunnerRunningRef{{Job: leadTalk.ID, Attempt: leadTalk.Attempt}},
		}))(t)
		for _, g := range leadIn.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		// Tie the open lead job to isBusy so leadOpen triggers.
		e.sql(`UPDATE agent_jobs SET talk_id = NULL, issue_id = ? WHERE id = ?`, isBusy.ID, leadTalk.ID)
		passCI(hBusy)
		if followCount(prBusy) != 0 || mergeJobCount(isBusy.ID) != 0 {
			t.Fatalf("lead open job: expected follow=0 mergeJobs=0, got follow=%d mergeJobs=%d", followCount(prBusy), mergeJobCount(isBusy.ID))
		}
		e.ok(e.RunnerEnd(ctx, ra, leadTalk.ID, RunnerEndInput{Attempt: leadTalk.Attempt, Outcome: "done"}))
		readRepos()
		if followCount(prBusy) != 1 || mergeJobCount(isBusy.ID) != 0 {
			t.Fatalf("after lead job ended: expected follow=1 mergeJobs=0, got follow=%d mergeJobs=%d", followCount(prBusy), mergeJobCount(isBusy.ID))
		}
		e.sql(`UPDATE runner_git_actions SET state = 'canceled', detail = 'test cleanup' WHERE repo_id = ? AND pr_number = ?`, repoID, prBusy)
		e.sql(`UPDATE agent_merge_wakes SET hold_kind = '', follow_action_id = NULL, stopped_by_person = TRUE WHERE issue_id = ?`, isBusy.ID)

		// 6. Unqueueable update (earlier follow for the same commits failed) wakes the lead directly.
		isUnq, prUnq, brUnq, hUnq := openApprovedPR("UnqueueableFollow")
		mainUnq := repo.CommitWithFiles("main", "alice", "Move main unq", github.CommitFile{
			SHA: "munq", Filename: "munq.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
		})
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, detail, not_before, created_at, updated_at)
			VALUES (?, (SELECT id FROM runners LIMIT 1), ?, ?, ?, ?, ?, 'follow', ?, 'main', ?, ?, 'before_merge', 'failed', 'push rejected', 0, ?, ?)`,
			store.NewID(), repoID, e.p.ID, isUnq.ID, worker.AgentID, prUnq, brUnq, hUnq, mainUnq, fake.Now().UnixMilli(), fake.Now().UnixMilli())
		passCI(hUnq)
		if followCount(prUnq) != 1 || mergeJobCount(isUnq.ID) != 1 {
			t.Fatalf("unqueueable follow: expected no new follow (total 1) and mergeJobs=1, got follow=%d mergeJobs=%d", followCount(prUnq), mergeJobCount(isUnq.ID))
		}
		mjUnq := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjUnq.ID, RunnerEndInput{Attempt: mjUnq.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isUnq.ID)

		// 7. agents_follow = never: zero compare calls, zero updates, wakes the lead directly even when behind.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsFollow: ptr(followNever)}))(t)
		isNever, prNever, _, hNever := openApprovedPR("FollowNeverWakesLead")
		repo.CommitWithFiles("main", "alice", "Move main never", github.CommitFile{
			SHA: "mnever", Filename: "mnever.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
		})
		compareCalls = 0
		passCI(hNever)
		if compareCalls != 0 || followCount(prNever) != 0 || mergeJobCount(isNever.ID) != 1 {
			t.Fatalf("agents_follow=never: expected compare=0 follow=0 mergeJobs=1, got compare=%d follow=%d mergeJobs=%d", compareCalls, followCount(prNever), mergeJobCount(isNever.ID))
		}
	})
}

func TestMergeWakeJoblessFollowRecoveryAndTraps(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake, _, ra, lead, worker, accID, repoID, _, repo, _ := setupAutoMergeWorld(t, e)
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeTopAgent),
			AgentsFollow:     ptr(followNeeded),
			AgentsReviewerID: ptr(lead.AgentID),
			AgentsLeadWatch:  ptr(false),
		}))(t)

		baseTransport := fake.Client().Transport
		var compareCalls int
		e.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/compare/") {
				compareCalls++
			}
			return baseTransport.RoundTrip(r)
		})}
		e.dropGitClient(accID)

		readRepos := func() {
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		passCI := func(head string) {
			s := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(s, "unit", "completed", "success", "https://github.com/check/"+head)
			repo.Build(head, "SUCCESS")
			readRepos()
		}
		openBehindApprovedPR := func(title string) (IssueDetail, int64, string, string, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &worker.AgentID})
			wj := handoffOneJob(t, e, ra, "inst-1")
			if wj.Repo == nil || wj.Reason == jobReasonMerge || wj.Reason == jobReasonReview {
				t.Fatalf("expected worker job for %s, got id=%s reason=%s", title, wj.ID, wj.Reason)
			}
			repo.Branch(wj.Repo.Branch, "main")
			h := repo.CommitWithFiles(wj.Repo.Branch, "worker", title, github.CommitFile{
				SHA: store.NewID(), Filename: title + ".go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
			})
			pr := must(e.RunnerPullRequest(ctx, ra, wj.ID, RunnerPullRequestInput{
				Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: h, Commits: []string{h}, Title: title, Body: "Done",
			}))(t)
			repo.EditPull(pr.Number, title, "Done", false)
			e.ok(e.RunnerEnd(ctx, ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{Verdict: "ok"}))(t)
			mainSHA := repo.CommitWithFiles("main", "alice", "Move main for "+title, github.CommitFile{
				SHA: store.NewID(), Filename: "m_" + title + ".go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
			})
			return is, pr.Number, wj.Repo.Branch, h, mainSHA
		}
		followCount := func(prNum int64) int {
			return e.count(`SELECT COUNT(*) FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND kind = 'follow'`, repoID, prNum)
		}
		mergeJobCount := func(issueID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, issueID, jobReasonMerge)
		}
		pollFollowAction := func(issueID string) RunnerGitActionRef {
			t.Helper()
			p := must(e.PollRunner(ctx, ra, RunnerPollInput{Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64"}))(t)
			for _, a := range p.GitActions {
				if a.IssueID == issueID {
					return a
				}
			}
			t.Fatalf("expected follow action for issue %s, got %+v", issueID, p.GitActions)
			return RunnerGitActionRef{}
		}

		// 1. Failed update merge queued without a lead job wakes the lead once with the failure note and bumps auto_tries=1.
		isFail, prFail, _, hFail, mainFail := openBehindApprovedPR("JoblessFollowFailed")
		passCI(hFail)
		actFail := pollFollowAction(isFail.ID)
		e.ok(e.RunnerGitActionResult(ctx, ra, actFail.ID, RunnerGitActionResultInput{
			Status: "failed", TargetOID: mainFail, Detail: "push rejected",
		}))
		compareCalls = 0
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if compareCalls != 0 || followCount(prFail) != 1 || mergeJobCount(isFail.ID) != 1 {
			t.Fatalf("failed jobless follow: expected compare=0 follow=1 mergeJobs=1, got compare=%d follow=%d mergeJobs=%d", compareCalls, followCount(prFail), mergeJobCount(isFail.ID))
		}
		mjFail := handoffOneJob(t, e, ra, "inst-1")
		if !strings.Contains(mjFail.Prompt, "Update merge failed: push rejected") {
			t.Fatalf("expected failure note in prompt, got %q", mjFail.Prompt)
		}
		var autoTries int64
		e.ok(e.DB.Q().Get(ctx, &autoTries, `SELECT auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prFail, hFail))
		if autoTries != 1 {
			t.Fatalf("expected auto_tries=1 after failed jobless follow, got %d", autoTries)
		}
		e.ok(e.RunnerEnd(ctx, ra, mjFail.ID, RunnerEndInput{Attempt: mjFail.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isFail.ID)

		// 2. Trap 1 (up_to_date) and Trap 2 (auto) wake the lead directly without comparing or queueing another update.
		for _, tc := range []struct {
			kind      string
			startTry  int64
			expectTry int64
		}{
			{"up_to_date", 0, 0},
			{"auto", 1, 2},
		} {
			isT, prT, _, hT, _ := openBehindApprovedPR("Trap_" + tc.kind)
			e.sql(`INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, attempts, wake_kind, auto_tries, created_at, updated_at)
				VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?)`, repoID, prT, hT, isT.ID, tc.kind, tc.startTry, fake.Now().UnixMilli(), fake.Now().UnixMilli())
			compareCalls = 0
			passCI(hT)
			if compareCalls != 0 || followCount(prT) != 0 || mergeJobCount(isT.ID) != 1 {
				t.Fatalf("wake_kind=%s: expected compare=0 follow=0 mergeJobs=1, got compare=%d follow=%d mergeJobs=%d", tc.kind, compareCalls, followCount(prT), mergeJobCount(isT.ID))
			}
			var gotTries int64
			e.ok(e.DB.Q().Get(ctx, &gotTries, `SELECT auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prT, hT))
			if gotTries != tc.expectTry {
				t.Fatalf("wake_kind=%s: expected auto_tries=%d, got %d", tc.kind, tc.expectTry, gotTries)
			}
			mjT := handoffOneJob(t, e, ra, "inst-1")
			e.ok(e.RunnerEnd(ctx, ra, mjT.ID, RunnerEndInput{Attempt: mjT.Attempt, Outcome: "done"}))
			e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isT.ID)
		}

		// 3. Trap 4: jobless follow hold cleared while head stays the same wakes the lead once (auto_tries stays 0).
		for _, tc := range []struct {
			name   string
			mutate func(actionID string)
		}{
			{"action_gone", func(actionID string) {
				e.sql(`DELETE FROM runner_git_actions WHERE id = ?`, actionID)
			}},
			{"covered_by_merge", func(actionID string) {
				e.sql(`UPDATE runner_git_actions SET state = 'canceled', detail = 'covered by merge' WHERE id = ?`, actionID)
			}},
			{"retargeted", func(actionID string) {
				e.sql(`UPDATE runner_git_actions SET state = 'canceled', detail = 'retargeted to default branch' WHERE id = ?`, actionID)
			}},
		} {
			isT, prT, _, hT, _ := openBehindApprovedPR("Trap4_" + tc.name)
			passCI(hT)
			act := pollFollowAction(isT.ID)
			tc.mutate(act.ID)
			compareCalls = 0
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			readRepos()
			if compareCalls != 0 || mergeJobCount(isT.ID) != 1 {
				t.Fatalf("trap4 %s: expected compare=0 mergeJobs=1, got compare=%d mergeJobs=%d", tc.name, compareCalls, mergeJobCount(isT.ID))
			}
			var gotTries int64
			e.ok(e.DB.Q().Get(ctx, &gotTries, `SELECT auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prT, hT))
			if gotTries != 0 {
				t.Fatalf("trap4 %s: expected auto_tries=0, got %d", tc.name, gotTries)
			}
			mjT := handoffOneJob(t, e, ra, "inst-1")
			e.ok(e.RunnerEnd(ctx, ra, mjT.ID, RunnerEndInput{Attempt: mjT.Attempt, Outcome: "done"}))
			e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isT.ID)
		}

		// 4. Trap 4: changes verdict clears the jobless follow row so "ok" again on the same head works
		// (re-attaches if action is still active, or wakes the lead once if the action failed).
		isChg, prChg, _, hChg, _ := openBehindApprovedPR("Trap4ChangesOk")
		passCI(hChg)
		actChg := pollFollowAction(isChg.ID)
		must(e.ReviewIssue(ctx, e.owner, isChg.ID, ReviewInput{
			Verdict: "changes", Findings: []ReviewFinding{{Where: "a.go:1", Problem: "nit"}},
		}))(t)
		if n := e.count(`SELECT COUNT(*) FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prChg, hChg); n != 0 {
			t.Fatalf("expected jobless follow wake row deleted on changes verdict, got %d", n)
		}
		// Clear the worker's review_changes job so merge conditions pass when ok returns.
		e.sql(`UPDATE agent_jobs SET state = 'canceled', ended_at = ? WHERE issue_id = ? AND reason = 'review_changes'`, fake.Now().UnixMilli(), isChg.ID)
		e.sql(`UPDATE runner_git_actions SET state = 'failed', detail = 'push rejected' WHERE id = ?`, actChg.ID)
		must(e.UpdateIssue(ctx, e.owner, isChg.ID, IssueInput{StatusID: &reviewStatus}))(t)
		must(e.ReviewIssue(ctx, e.owner, isChg.ID, ReviewInput{Verdict: "ok"}))(t)
		readRepos()
		if mergeJobCount(isChg.ID) != 1 {
			t.Fatalf("expected 1 merge job after changes->ok on same head when follow failed, got %d", mergeJobCount(isChg.ID))
		}
		mjChg := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjChg.ID, RunnerEndInput{Attempt: mjChg.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isChg.ID)

		// 5. Conflict on an unchanged jobless head wakes nobody at once, then wakes the lead once after the 30-minute delay;
		// done with a merged new head deletes the unwoken old-head row and leaves it quiet before CI passes on the new head.
		isDone, prDone, _, hDone, mainDone := openBehindApprovedPR("Trap4DoneConflict")
		passCI(hDone)
		actDone := pollFollowAction(isDone.ID)
		e.ok(e.RunnerGitActionResult(ctx, ra, actDone.ID, RunnerGitActionResultInput{
			Status: "conflict", TargetOID: mainDone, ConflictFiles: []string{"a.go"},
		}))
		// Drain the author's conflict wake job (and ack its input) without pushing so the head remains hDone.
		confJob := handoffOneJob(t, e, ra, "inst-1")
		confIn := must(e.PollRunner(ctx, ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.2.0", Platform: "linux/amd64",
			Running: []RunnerRunningRef{{Job: confJob.ID, Attempt: confJob.Attempt}},
		}))(t)
		for _, g := range confIn.Inputs {
			var ids []string
			for _, it := range g.Items {
				ids = append(ids, it.ID)
			}
			e.ok(e.RunnerInputs(ctx, ra, g.Job, RunnerInputsAck{Delivered: ids}))
		}
		e.ok(e.RunnerEnd(ctx, ra, confJob.ID, RunnerEndInput{Attempt: confJob.Attempt, Outcome: "done"}))
		compareCalls = 0
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if mergeJobCount(isDone.ID) != 0 {
			t.Fatalf("expected no merge job immediately after conflict, got %d", mergeJobCount(isDone.ID))
		}
		var confWake struct {
			HoldKind  string `db:"hold_kind"`
			WakeDueAt *int64 `db:"wake_due_at"`
			AutoTries int64  `db:"auto_tries"`
		}
		e.ok(e.DB.Q().Get(ctx, &confWake, `SELECT hold_kind, wake_due_at, auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prDone, hDone))
		if confWake.HoldKind != "" || confWake.WakeDueAt == nil || confWake.AutoTries != 0 {
			t.Fatalf("expected conflict retry scheduled without hold and auto_tries=0, got %+v", confWake)
		}
		keepRunnerOnline := func() {
			e.sql(`UPDATE runners SET last_seen_at = ?`, fake.Now().UnixMilli())
		}
		fake.Pass(29 * time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if mergeJobCount(isDone.ID) != 0 {
			t.Fatalf("expected no merge job before 30m conflict delay elapsed, got %d", mergeJobCount(isDone.ID))
		}
		fake.Pass(time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if compareCalls != 0 || followCount(prDone) != 1 || mergeJobCount(isDone.ID) != 1 {
			t.Fatalf("after 30m conflict delay: expected compare=0 follow=1 mergeJobs=1, got compare=%d follow=%d mergeJobs=%d", compareCalls, followCount(prDone), mergeJobCount(isDone.ID))
		}
		e.ok(e.DB.Q().Get(ctx, &confWake, `SELECT hold_kind, wake_due_at, auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prDone, hDone))
		if confWake.AutoTries != 1 {
			t.Fatalf("expected auto_tries=1 after conflict retry wake, got %d", confWake.AutoTries)
		}
		mjDone := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjDone.ID, RunnerEndInput{Attempt: mjDone.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isDone.ID)

		isMerged, prMerged, brMerged, hMerged, mainMerged := openBehindApprovedPR("Trap4DoneMerged")
		passCI(hMerged)
		actMerged := pollFollowAction(isMerged.ID)
		mNew := repo.MergeBranch(brMerged, "main", "worker", "Merge main")
		repo.SetPullHead(prMerged, mNew)
		e.ok(e.RunnerGitActionResult(ctx, ra, actMerged.ID, RunnerGitActionResultInput{
			Status: "merged", HeadOID: mNew, TargetOID: mainMerged,
		}))
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if mergeJobCount(isMerged.ID) != 0 {
			t.Fatalf("expected old head %s after merged follow not to wake lead before CI passes on %s, got %d merge jobs", hMerged, mNew, mergeJobCount(isMerged.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prMerged, hMerged); n != 0 {
			t.Fatalf("expected unwoken old-head wake row deleted after head moved to %s, got %d", mNew, n)
		}
		// Prevent the pending update merge from holding the single before_merge line during subsequent subtests.
		e.sql(`UPDATE issues SET agent_state = 'stopped' WHERE id = ?`, isMerged.ID)

		// 6. Canceled (deferred) jobless update that cannot be requeued waits 30 minutes, then wakes the lead once
		// with the cancel note, auto_tries=1, and no extra update.
		isDef, prDef, _, hDef, mainDef := openBehindApprovedPR("JoblessFollowDeferred")
		passCI(hDef)
		for i := range maxGitActionDefers {
			if i > 0 {
				fake.Pass(followDebounce)
				keepRunnerOnline()
			}
			actDef := pollFollowAction(isDef.ID)
			e.ok(e.RunnerGitActionResult(ctx, ra, actDef.ID, RunnerGitActionResultInput{
				Status: "deferred", TargetOID: mainDef, Detail: "busy",
			}))
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		}
		compareCalls = 0
		readRepos()
		if followCount(prDef) != maxGitActionDefers || mergeJobCount(isDef.ID) != 0 {
			t.Fatalf("after final deferred update: expected follow=%d mergeJobs=0, got follow=%d mergeJobs=%d", maxGitActionDefers, followCount(prDef), mergeJobCount(isDef.ID))
		}
		var defWake struct {
			HoldKind  string `db:"hold_kind"`
			WakeDueAt *int64 `db:"wake_due_at"`
			AutoTries int64  `db:"auto_tries"`
		}
		e.ok(e.DB.Q().Get(ctx, &defWake, `SELECT hold_kind, wake_due_at, auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prDef, hDef))
		if defWake.HoldKind != "" || defWake.WakeDueAt == nil || defWake.AutoTries != 0 {
			t.Fatalf("expected deferred retry timer without hold and auto_tries=0, got %+v", defWake)
		}
		fake.Pass(29 * time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if mergeJobCount(isDef.ID) != 0 || followCount(prDef) != maxGitActionDefers {
			t.Fatalf("before 30m deferred delay: expected mergeJobs=0 follow=%d, got mergeJobs=%d follow=%d", maxGitActionDefers, mergeJobCount(isDef.ID), followCount(prDef))
		}
		fake.Pass(time.Minute)
		keepRunnerOnline()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		readRepos()
		if compareCalls != 0 || followCount(prDef) != maxGitActionDefers || mergeJobCount(isDef.ID) != 1 {
			t.Fatalf("after 30m deferred delay: expected compare=0 follow=%d mergeJobs=1, got compare=%d follow=%d mergeJobs=%d", maxGitActionDefers, compareCalls, followCount(prDef), mergeJobCount(isDef.ID))
		}
		mjDef := handoffOneJob(t, e, ra, "inst-1")
		if !strings.Contains(mjDef.Prompt, "Update merge was canceled: busy") {
			t.Fatalf("expected cancel note in prompt, got %q", mjDef.Prompt)
		}
		e.ok(e.DB.Q().Get(ctx, &defWake, `SELECT hold_kind, wake_due_at, auto_tries FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prDef, hDef))
		if defWake.AutoTries != 1 {
			t.Fatalf("expected auto_tries=1 after deferred retry wake, got %d", defWake.AutoTries)
		}
		e.ok(e.RunnerEnd(ctx, ra, mjDef.ID, RunnerEndInput{Attempt: mjDef.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isDef.ID)

		// 7. Clearing an unwoken row on close/reopen or agents_run off/on deletes it so the same green approved head proceeds again.
		isCR, prCR, _, hCR, _ := openBehindApprovedPR("ClearOnCloseReopen")
		passCI(hCR)
		if n := e.count(`SELECT COUNT(*) FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND job_id IS NULL AND hold_kind = 'follow'`, repoID, prCR, hCR); n != 1 {
			t.Fatalf("expected 1 unwoken follow wake row before close, got %d", n)
		}
		repo.Close(prCR)
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prCR, hCR); n != 0 {
			t.Fatalf("expected unwoken follow wake row deleted on PR close, got %d", n)
		}
		// Simulate the queued follow failing while closed so reopening must wake the lead instead of stalling.
		e.sql(`UPDATE runner_git_actions SET state = 'failed', detail = 'push rejected' WHERE repo_id = ? AND pr_number = ?`, repoID, prCR)
		repo.Reopen(prCR)
		readRepos()
		if mergeJobCount(isCR.ID) != 1 {
			t.Fatalf("expected 1 merge job after PR close/reopen on same head, got %d", mergeJobCount(isCR.ID))
		}
		mjCR := handoffOneJob(t, e, ra, "inst-1")
		e.ok(e.RunnerEnd(ctx, ra, mjCR.ID, RunnerEndInput{Attempt: mjCR.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_merge_wakes SET stopped_by_person = TRUE WHERE issue_id = ?`, isCR.ID)

		isRun, prRun, _, hRun, _ := openBehindApprovedPR("ClearOnAgentsRunToggle")
		passCI(hRun)
		if n := e.count(`SELECT COUNT(*) FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND job_id IS NULL AND hold_kind = 'follow'`, repoID, prRun, hRun); n != 1 {
			t.Fatalf("expected 1 unwoken follow wake row before agents_run=false, got %d", n)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(false)}))(t)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prRun, hRun); n != 0 {
			t.Fatalf("expected unwoken follow wake row deleted when agents_run=false, got %d", n)
		}
		mainRun2 := repo.CommitWithFiles("main", "alice", "Move main after agents_run", github.CommitFile{
			SHA: store.NewID(), Filename: "m_run2.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+package p",
		})
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(true)}))(t)
		readRepos()
		if mergeJobCount(isRun.ID) != 0 || followCount(prRun) != 1 {
			t.Fatalf("after agents_run restored: expected mergeJobs=0 follow=1, got mergeJobs=%d follow=%d", mergeJobCount(isRun.ID), followCount(prRun))
		}
		var runWake struct {
			HoldKind       string  `db:"hold_kind"`
			FollowActionID *string `db:"follow_action_id"`
		}
		e.ok(e.DB.Q().Get(ctx, &runWake, `SELECT hold_kind, follow_action_id FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, prRun, hRun))
		if runWake.HoldKind != "follow" || runWake.FollowActionID == nil {
			t.Fatalf("expected follow hold restored after agents_run=true, got %+v", runWake)
		}
		var targetSHA string
		e.ok(e.DB.Q().Get(ctx, &targetSHA, `SELECT target_sha FROM runner_git_actions WHERE id = ?`, *runWake.FollowActionID))
		if targetSHA != mainRun2 {
			t.Fatalf("expected follow action retargeted to %s after agents_run=true, got %s", mainRun2, targetSHA)
		}
	})
}

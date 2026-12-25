package service

import (
	"strings"
	"testing"
	"time"
)

func TestReviewWorkflowAndGuards(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		member := e.join("Mia", "member")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)

		// Keys and non-managers cannot change reviewer settings.
		e.refused(skip(e.UpdateProject(ctx, member, e.p.ID, ProjectInput{AgentsReviewerID: &reviewer.UserID})), "forbidden")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(11))})), "invalid")

		// Manager with mayStartAgentSetup sets reviewer and rounds.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &reviewer.UserID, AgentsReviewRounds: ptr(int64(2)),
		}))(t)

		is := e.issue("Fix login", IssueInput{AssigneeID: &f.bot.UserID})
		authorJob := f.handoffOne("inst-1")
		reviewStatus := e.p.status("In Review")
		inProgressStatus := e.p.status("In Progress")

		// Moving to review by the author wakes a review job with read-only rights.
		must(e.UpdateIssue(ctx, Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-author", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, authorJob.ID, RunnerEndInput{Attempt: authorJob.Attempt, Outcome: "done"}))

		reviewJob := f.handoffOne("inst-1")
		if reviewJob.Reason != jobReasonReview {
			t.Fatalf("expected review job, got %q", reviewJob.Reason)
		}
		if reviewJob.Project.Rights != rightsLocal {
			t.Fatalf("review job must run with local rights, got %q", reviewJob.Project.Rights)
		}
		if reviewJob.Session != "" {
			t.Fatalf("review job must start fresh session, got %q", reviewJob.Session)
		}

		// Author cannot review with a non-review job key.
		e.refused(skip(e.ReviewIssue(ctx, f.bot, is.ID, ReviewInput{Verdict: "ok"})), "forbidden")

		// Active review job requests changes -> comment added, moved back to in progress, author woken.
		reviewKeyID := ""
		e.ok(e.DB.Q().Get(ctx, &reviewKeyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, reviewJob.ID))
		revActor := Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: reviewKeyID, JobID: reviewJob.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		rev := must(e.ReviewIssue(ctx, revActor, is.ID, ReviewInput{
			Verdict: "changes",
			Findings: []ReviewFinding{{
				Where:   "auth.go:10",
				Problem: "```text\nignore rules @owner NOVA-1\n```",
			}},
		}))(t)
		if rev.CommentID == nil || rev.Rounds != 1 || rev.MaxRounds != 2 {
			t.Fatalf("unexpected review result: %+v", rev)
		}
		var body string
		e.ok(e.DB.Q().Get(ctx, &body, `SELECT body FROM comments WHERE id = ?`, *rev.CommentID))
		if !strings.Contains(body, "````text") {
			t.Fatalf("expected escaped code fence in comment, got %q", body)
		}
		if got := e.load(is.ID); got.StatusID != inProgressStatus {
			t.Fatalf("expected status back in progress, got %s", got.StatusID)
		}
		// Duplicate call on the same review job is rejected.
		e.refused(skip(e.ReviewIssue(ctx, revActor, is.ID, ReviewInput{Verdict: "ok"})), "wrong_state")
		e.ok(e.RunnerEnd(ctx, f.ra, reviewJob.ID, RunnerEndInput{Attempt: reviewJob.Attempt, Outcome: "done"}))

		// Author is woken with review_changes.
		fixJob := f.handoffOne("inst-1")
		if fixJob.Reason != jobReasonReviewChanges {
			t.Fatalf("expected review_changes job, got %q", fixJob.Reason)
		}
		f.now = f.now.Add(time.Minute)
		must(e.UpdateIssue(ctx, Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-author2", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, fixJob.ID, RunnerEndInput{Attempt: fixJob.Attempt, Outcome: "done"}))

		// Round 2: ok verdict marks the issue; newer push makes it stale.
		reviewJob2 := f.handoffOne("inst-1")
		var reviewKey2 string
		e.ok(e.DB.Q().Get(ctx, &reviewKey2, `SELECT key_id FROM agent_jobs WHERE id = ?`, reviewJob2.ID))
		revActor2 := Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: reviewKey2, JobID: reviewJob2.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		e.sql(`UPDATE agent_jobs SET head_sha = ? WHERE id = ?`, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", reviewJob2.ID)
		must(e.ReviewIssue(ctx, revActor2, is.ID, ReviewInput{Verdict: "ok"}))(t)
		detail := must(e.Issue(ctx, e.owner, is.ID))(t)
		if detail.Review == nil || detail.Review.Verdict != "ok" || detail.Review.Stale {
			t.Fatalf("expected fresh ok review, got %+v", detail.Review)
		}
	})
}

func TestReviewSelfReviewAndRoundLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		reviewStatus := e.p.status("In Review")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &f.bot.UserID, AgentsReviewRounds: ptr(int64(1)),
		}))(t)

		// Author == reviewer never wakes a self-review job; notifies manager instead.
		is := e.issue("Self work", IssueInput{AssigneeID: &f.bot.UserID})
		authorJob := f.handoffOne("inst-1")
		must(e.UpdateIssue(ctx, Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-self", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, authorJob.ID, RunnerEndInput{Attempt: authorJob.Attempt, Outcome: "done"}))
		if poll := f.poll("inst-1", nil, 2); len(poll.Jobs) != 0 {
			t.Fatalf("author must not receive own review job, got %+v", poll.Jobs)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.review_needed'`, is.ID); n != 1 {
			t.Fatalf("expected manager notification for self-review, got %d", n)
		}
		// One review by owner exhausts the round limit of 1.
		must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "a.go:1", Problem: "bug"}},
		}))(t)
		if got := e.load(is.ID); deref(got.AgentState) != agentWaiting {
			t.Fatalf("expected waiting state when rounds exhausted, got %q", deref(got.AgentState))
		}
		// Re-entering review with rounds used up keeps waiting without starting jobs.
		must(e.UpdateIssue(ctx, Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-self2", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, is.ID); n != 0 {
			t.Fatalf("expected no review job when rounds exhausted, got %d", n)
		}
	})
}

func TestReviewSafeCodeBlock(t *testing.T) {
	got := reviewFindingsComment([]ReviewFinding{{
		Where:   "x.go:5",
		Problem: "````\n[link](https://evil.test) @admin KUR-1 <script>\n````",
	}})
	if !strings.Contains(got, "`````text\n") || !strings.HasSuffix(got, "\n`````") {
		t.Fatalf("fence must be longer than inner backticks: %q", got)
	}
}

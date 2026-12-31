package service

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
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

func TestLeadHandingOutAndMessagingMayReview(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		lead := f.bot
		member := e.runnerAgent(e.owner, "MemberBot")
		must(e.SetAgentSetup(ctx, e.owner, member.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, WorksForAgents: &[]string{lead.UserID}, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &lead.UserID, AgentsReviewRounds: ptr(int64(3)),
		}))(t)
		inProgress := e.p.status("In Progress")
		reviewStatus := e.p.status("In Review")

		// Case 1: Lead receives issue in Todo, hands it off to Member before In Progress,
		// writes a comment, and gets an agent_message job on the issue. Member builds it
		// with no pushed commits and moves it to In Review (even assigning Lead in review).
		is := e.issue("Handed out task", IssueInput{AssigneeID: &lead.UserID})
		leadJob := f.handoffOne("inst-1")
		leadKey := ""
		e.ok(e.DB.Q().Get(ctx, &leadKey, `SELECT key_id FROM agent_jobs WHERE id = ?`, leadJob.ID))
		leadActor := Actor{UserID: lead.UserID, Kind: "agent", KeyID: leadKey, JobID: leadJob.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.AddComment(ctx, leadActor, is.ID, "", "Please take this one", ""))(t)
		must(e.UpdateIssue(ctx, leadActor, is.ID, IssueInput{AssigneeID: &member.UserID}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, leadJob.ID, RunnerEndInput{Attempt: leadJob.Attempt, Outcome: "done"}))

		memberJob := f.handoffOne("inst-1")
		memberKey := ""
		e.ok(e.DB.Q().Get(ctx, &memberKey, `SELECT key_id FROM agent_jobs WHERE id = ?`, memberJob.ID))
		memberActor := Actor{UserID: member.UserID, Kind: "agent", KeyID: memberKey, JobID: memberJob.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.UpdateIssue(ctx, memberActor, is.ID, IssueInput{StatusID: &inProgress}))(t)
		// Simulate Lead having received a newer non-review agent_message job on the issue.
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'agent_message', 'done', 1, ?)`,
			store.NewID(), lead.UserID, is.ID, e.p.ID, f.runner.ID, e.clock().UnixMilli()+1000)
		must(e.UpdateIssue(ctx, memberActor, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, memberJob.ID, RunnerEndInput{Attempt: memberJob.Attempt, Outcome: "done"}))

		revJob := f.handoffOne("inst-1")
		if revJob.Reason != jobReasonReview || revJob.Agent.ID != lead.UserID {
			t.Fatalf("expected review job for lead %s, got reason=%q agent=%s", lead.UserID, revJob.Reason, revJob.Agent.ID)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.review_needed'`, is.ID); n != 0 {
			t.Fatalf("expected no fallback manager notification, got %d", n)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, revJob.ID, RunnerEndInput{Attempt: revJob.Attempt, Outcome: "done"}))

		// Verify authorOfIssueWork does not pick the lead who only got agent_message, even if assigned in review.
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &lead.UserID}))(t)
		isRow := e.load(is.ID).Issue
		authorMain, worked, err := authorOfIssueWork(ctx, e.DB.Q(), isRow, "")
		if err != nil {
			t.Fatal(err)
		}
		if authorMain != member.UserID || slices.Contains(worked, lead.UserID) {
			t.Fatalf("expected author=%s and lead excluded from worked=%v, got author=%s", member.UserID, worked, authorMain)
		}

		// Case 2: Same when a push exists for Member and a newer unknown head (e.g. human commit) is on top.
		fake := githubtest.New()
		e.HTTP = fake.Client()
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		is2 := e.issue("PR task", IssueInput{AssigneeID: &lead.UserID})
		leadJob2 := f.handoffOne("inst-1")
		leadKey2 := ""
		e.ok(e.DB.Q().Get(ctx, &leadKey2, `SELECT key_id FROM agent_jobs WHERE id = ?`, leadJob2.ID))
		leadActor2 := Actor{UserID: lead.UserID, Kind: "agent", KeyID: leadKey2, JobID: leadJob2.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.UpdateIssue(ctx, leadActor2, is2.ID, IssueInput{AssigneeID: &member.UserID}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, leadJob2.ID, RunnerEndInput{Attempt: leadJob2.Attempt, Outcome: "done"}))

		memberJob2 := f.handoffOne("inst-1")
		memberKey2 := ""
		e.ok(e.DB.Q().Get(ctx, &memberKey2, `SELECT key_id FROM agent_jobs WHERE id = ?`, memberJob2.ID))
		memberActor2 := Actor{UserID: member.UserID, Kind: "agent", KeyID: memberKey2, JobID: memberJob2.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.UpdateIssue(ctx, memberActor2, is2.ID, IssueInput{StatusID: &inProgress}))(t)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
			VALUES (?, ?, 1, '1111111111111111111111111111111111111111', ?, ?, ?)`,
			is2.ID, repoID, member.UserID, memberJob2.ID, e.clock().UnixMilli())
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'agent_message', 'done', 1, ?)`,
			store.NewID(), lead.UserID, is2.ID, e.p.ID, f.runner.ID, e.clock().UnixMilli()+2000)
		authorMain2, worked2, err := authorOfIssueWork(ctx, e.DB.Q(), e.load(is2.ID).Issue, "2222222222222222222222222222222222222222")
		if err != nil {
			t.Fatal(err)
		}
		if authorMain2 != member.UserID || slices.Contains(worked2, lead.UserID) {
			t.Fatalf("expected latest pusher %s and lead excluded from worked=%v, got author=%s", member.UserID, worked2, authorMain2)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, memberJob2.ID, RunnerEndInput{Attempt: memberJob2.Attempt, Outcome: "done"}))

		// The member pushed but left the issue in progress. The lead moves it to review, and still reviews it.
		must(e.UpdateIssue(ctx, leadActor2, is2.ID, IssueInput{StatusID: &reviewStatus}))(t)
		rev2 := f.handoffOne("inst-1")
		if rev2.Reason != jobReasonReview || rev2.Agent.ID != lead.UserID || rev2.Issue.ID != is2.ID {
			t.Fatalf("expected a review job for the lead, got reason=%q agent=%s issue=%s", rev2.Reason, rev2.Agent.ID, rev2.Issue.ID)
		}
		if note := must(e.ReviewNote(ctx, is2.ID))(t); note != "" {
			t.Fatalf("a review started, so nothing is to be said, got %q", note)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rev2.ID, RunnerEndInput{Attempt: rev2.Attempt, Outcome: "done"}))

		// Once the lead has pushed too, it cannot, and whoever moves the issue hears why.
		must(e.UpdateIssue(ctx, e.owner, is2.ID, IssueInput{StatusID: &inProgress}))(t)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
			VALUES (?, ?, 1, '3333333333333333333333333333333333333333', ?, ?, ?)`,
			is2.ID, repoID, lead.UserID, leadJob2.ID, e.clock().UnixMilli()+3000)
		must(e.UpdateIssue(ctx, leadActor2, is2.ID, IssueInput{StatusID: &reviewStatus}))(t)
		if note := must(e.ReviewNote(ctx, is2.ID))(t); !strings.Contains(note, "authored this work") {
			t.Fatalf("expected the reason why no review started, got %q", note)
		}
	})
}

func TestEarlierPusherInProgressAndHumanReviewerGuards(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		lead := f.bot
		member := e.runnerAgent(e.owner, "MemberBot")
		must(e.SetAgentSetup(ctx, e.owner, member.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, WorksForAgents: &[]string{lead.UserID}, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &lead.UserID, AgentsReviewRounds: ptr(int64(3)),
		}))(t)
		todo := e.p.status("Todo")
		inProgress := e.p.status("In Progress")
		reviewStatus := e.p.status("In Review")

		// Subcase A: Lead had the issue while In Progress, then handed it off -> cannot review.
		isA := e.issue("In progress handoff", IssueInput{AssigneeID: &lead.UserID})
		jA := f.handoffOne("inst-1")
		kA := ""
		e.ok(e.DB.Q().Get(ctx, &kA, `SELECT key_id FROM agent_jobs WHERE id = ?`, jA.ID))
		aLeadA := Actor{UserID: lead.UserID, Kind: "agent", KeyID: kA, JobID: jA.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.UpdateIssue(ctx, aLeadA, isA.ID, IssueInput{StatusID: &inProgress}))(t)
		must(e.UpdateIssue(ctx, aLeadA, isA.ID, IssueInput{StatusID: &todo, AssigneeID: &member.UserID}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, jA.ID, RunnerEndInput{Attempt: jA.Attempt, Outcome: "done"}))
		jMA := f.handoffOne("inst-1")
		kMA := ""
		e.ok(e.DB.Q().Get(ctx, &kMA, `SELECT key_id FROM agent_jobs WHERE id = ?`, jMA.ID))
		aMemA := Actor{UserID: member.UserID, Kind: "agent", KeyID: kMA, JobID: jMA.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.UpdateIssue(ctx, aMemA, isA.ID, IssueInput{StatusID: &inProgress}))(t)
		must(e.UpdateIssue(ctx, aMemA, isA.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, jMA.ID, RunnerEndInput{Attempt: jMA.Attempt, Outcome: "done"}))
		if poll := f.poll("inst-1", nil, 2); len(poll.Jobs) != 0 {
			t.Fatalf("lead who had issue in progress must not get review job, got %+v", poll.Jobs)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.review_needed'`, isA.ID); n != 1 {
			t.Fatalf("expected manager fallback for lead in-progress handoff, got %d", n)
		}

		// Subcase B: Lead handed issue out in Todo, but pushed an earlier commit -> cannot review.
		fake := githubtest.New()
		e.HTTP = fake.Client()
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		isB := e.issue("Earlier push", IssueInput{AssigneeID: &lead.UserID})
		jB := f.handoffOne("inst-1")
		kB := ""
		e.ok(e.DB.Q().Get(ctx, &kB, `SELECT key_id FROM agent_jobs WHERE id = ?`, jB.ID))
		aLeadB := Actor{UserID: lead.UserID, Kind: "agent", KeyID: kB, JobID: jB.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
			VALUES (?, ?, 2, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', ?, ?, ?)`,
			isB.ID, repoID, lead.UserID, jB.ID, e.clock().UnixMilli())
		must(e.UpdateIssue(ctx, aLeadB, isB.ID, IssueInput{AssigneeID: &member.UserID}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, jB.ID, RunnerEndInput{Attempt: jB.Attempt, Outcome: "done"}))
		jMB := f.handoffOne("inst-1")
		kMB := ""
		e.ok(e.DB.Q().Get(ctx, &kMB, `SELECT key_id FROM agent_jobs WHERE id = ?`, jMB.ID))
		aMemB := Actor{UserID: member.UserID, Kind: "agent", KeyID: kMB, JobID: jMB.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.UpdateIssue(ctx, aMemB, isB.ID, IssueInput{StatusID: &inProgress}))(t)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
			VALUES (?, ?, 2, 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', ?, ?, ?)`,
			isB.ID, repoID, member.UserID, jMB.ID, e.clock().UnixMilli()+1000)
		must(e.UpdateIssue(ctx, aMemB, isB.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, jMB.ID, RunnerEndInput{Attempt: jMB.Attempt, Outcome: "done"}))
		if poll := f.poll("inst-1", nil, 2); len(poll.Jobs) != 0 {
			t.Fatalf("lead who pushed earlier commit must not get review job, got %+v", poll.Jobs)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.review_needed'`, isB.ID); n != 1 {
			t.Fatalf("expected manager fallback for earlier pusher, got %d", n)
		}

		// Subcase C: Human reviewer who gave the issue away in Todo stays an author (refused as today).
		humanRev := e.join("ReviewerHuman", "member")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &humanRev.UserID, AgentsReviewRounds: ptr(int64(3)),
		}))(t)
		isC := e.issue("Human handoff", IssueInput{AssigneeID: &humanRev.UserID})
		must(e.UpdateIssue(ctx, humanRev, isC.ID, IssueInput{AssigneeID: &member.UserID}))(t)
		jMC := f.handoffOne("inst-1")
		kMC := ""
		e.ok(e.DB.Q().Get(ctx, &kMC, `SELECT key_id FROM agent_jobs WHERE id = ?`, jMC.ID))
		aMemC := Actor{UserID: member.UserID, Kind: "agent", KeyID: kMC, JobID: jMC.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.UpdateIssue(ctx, aMemC, isC.ID, IssueInput{StatusID: &inProgress}))(t)
		must(e.UpdateIssue(ctx, aMemC, isC.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, jMC.ID, RunnerEndInput{Attempt: jMC.Attempt, Outcome: "done"}))
		var detail string
		e.ok(e.DB.Q().Get(ctx, &detail, `SELECT new_value FROM events WHERE issue_id = ? AND kind = 'issue.review_needed'`, isC.ID))
		if !strings.Contains(detail, "authored this work") {
			t.Fatalf("expected human reviewer who handed issue away in Todo to stay author, got %q", detail)
		}
	})
}

func TestReviewRoundsCountOnlyChangesAndLimitMessage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &reviewer.UserID, AgentsReviewRounds: ptr(int64(3)), AgentsFollow: ptr(followNever),
		}))(t)

		inProgress := e.p.status("In Progress")
		reviewStatus := e.p.status("In Review")
		wantLimitMsg := reviewLimitMessage(3, 3)

		reviewActor := func(jobID string) Actor {
			t.Helper()
			var keyID string
			e.ok(e.DB.Q().Get(ctx, &keyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, jobID))
			return Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: keyID, JobID: jobID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		}
		authorActor := func(jobID string) Actor {
			t.Helper()
			var keyID string
			e.ok(e.DB.Q().Get(ctx, &keyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, jobID))
			return Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: keyID, JobID: jobID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		}
		latestNeedDetail := func(issueID string) string {
			t.Helper()
			var detail string
			e.ok(e.DB.Q().Get(ctx, &detail, `SELECT new_value FROM events WHERE issue_id = ? AND kind = 'issue.review_needed' ORDER BY id DESC LIMIT 1`, issueID))
			return detail
		}
		submitVerdict := func(isID, verdict string) IssueReview {
			t.Helper()
			rj := f.handoffOne("inst-1")
			if rj.Reason != jobReasonReview {
				t.Fatalf("expected review job, got %q", rj.Reason)
			}
			in := ReviewInput{Verdict: verdict}
			if verdict == "changes" {
				in.Findings = []ReviewFinding{{Where: "app.go:1", Problem: "fix it"}}
			}
			rev := must(e.ReviewIssue(ctx, reviewActor(rj.ID), isID, in))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return rev
		}

		// Case 1: Status-driven reviews (afterStatusToReview + ReviewIssue):
		// changes, ok, changes with limit 3 leaves rounds at 2 and starts another review;
		// the third changes verdict hits 3/3 and writes the single actionable message.
		is := e.issue("Round count flow", IssueInput{AssigneeID: &f.bot.UserID})
		aj := f.handoffOne("inst-1")
		must(e.UpdateIssue(ctx, authorActor(aj.ID), is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, aj.ID, RunnerEndInput{Attempt: aj.Attempt, Outcome: "done"}))

		rev1 := submitVerdict(is.ID, "changes")
		if rev1.Rounds != 1 || rev1.MaxRounds != 3 || deref(e.load(is.ID).AgentState) == agentWaiting {
			t.Fatalf("after first changes expected 1/3 and active, rev=%+v state=%q", rev1, deref(e.load(is.ID).AgentState))
		}
		if d := must(e.Issue(ctx, e.owner, is.ID))(t); d.Review == nil || d.Review.Rounds != 1 || d.Review.MaxRounds != 3 {
			t.Fatalf("issue detail rounds mismatch after first changes: %+v", d.Review)
		}

		fix1 := f.handoffOne("inst-1")
		fake.Pass(time.Minute)
		must(e.UpdateIssue(ctx, authorActor(fix1.ID), is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, fix1.ID, RunnerEndInput{Attempt: fix1.Attempt, Outcome: "done"}))

		rev2 := submitVerdict(is.ID, "ok")
		if rev2.Rounds != 1 || rev2.MaxRounds != 3 || deref(e.load(is.ID).AgentState) == agentWaiting {
			t.Fatalf("ok verdict must not count toward rounds: rev=%+v state=%q", rev2, deref(e.load(is.ID).AgentState))
		}
		if d := must(e.Issue(ctx, e.owner, is.ID))(t); d.Review == nil || d.Review.Rounds != 1 || d.Review.MaxRounds != 3 {
			t.Fatalf("issue detail rounds mismatch after ok: %+v", d.Review)
		}

		// Without a PR or push (empty head_sha), bouncing back to In Review after ok must not loop forever.
		for range 2 {
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &inProgress}))(t)
			must(e.UpdateIssue(ctx, Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-empty-ok", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, is.ID); n != 2 {
			t.Fatalf("expected no extra review job after ok with empty head, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.review_needed'`, is.ID); n != 0 {
			t.Fatalf("expected no review_needed event when skipping repeat ok without head, got %d", n)
		}

		// Record a second changes verdict; limit 3 must still not be reached and must wake author.
		fake.Pass(time.Minute)
		rev3 := must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "app.go:2", Problem: "second fix"}},
		}))(t)
		if rev3.Rounds != 2 || rev3.MaxRounds != 3 || deref(e.load(is.ID).AgentState) == agentWaiting {
			t.Fatalf("changes, ok, changes with limit 3 must stay at 2/3, rev=%+v state=%q", rev3, deref(e.load(is.ID).AgentState))
		}
		if d := must(e.Issue(ctx, e.owner, is.ID))(t); d.Review == nil || d.Review.Rounds != 2 || d.Review.MaxRounds != 3 {
			t.Fatalf("issue detail rounds mismatch after second changes: %+v", d.Review)
		}

		fix2 := f.handoffOne("inst-1")
		if fix2.Reason != jobReasonReviewChanges {
			t.Fatalf("expected review_changes job after 2/3 changes, got %q", fix2.Reason)
		}
		fake.Pass(time.Minute)
		must(e.UpdateIssue(ctx, authorActor(fix2.ID), is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, fix2.ID, RunnerEndInput{Attempt: fix2.Attempt, Outcome: "done"}))

		// Third changes verdict stops at 3/3 with the actionable message.
		rev4 := submitVerdict(is.ID, "changes")
		if rev4.Rounds != 3 || rev4.MaxRounds != 3 || deref(e.load(is.ID).AgentState) != agentWaiting {
			t.Fatalf("three changes verdicts must stop at 3/3 waiting, rev=%+v state=%q", rev4, deref(e.load(is.ID).AgentState))
		}
		if d := must(e.Issue(ctx, e.owner, is.ID))(t); d.Review == nil || d.Review.Rounds != 3 || d.Review.MaxRounds != 3 {
			t.Fatalf("issue detail rounds mismatch at limit: %+v", d.Review)
		}
		if got := latestNeedDetail(is.ID); got != wantLimitMsg {
			t.Fatalf("expected ReviewIssue limit message %q, got %q", wantLimitMsg, got)
		}
		if note := must(e.ReviewNote(ctx, is.ID))(t); note != wantLimitMsg+"." {
			t.Fatalf("expected ReviewNote %q, got %q", wantLimitMsg+".", note)
		}
		for _, want := range []string{"raise review rounds", "reassign", "retry"} {
			if !strings.Contains(wantLimitMsg, want) {
				t.Fatalf("reviewLimitMessage missing %q: %q", want, wantLimitMsg)
			}
		}

		// Keep an unrelated waiting issue (open holding question) to confirm raising review rounds does not wake it.
		holdIs := e.issue("Holding question", IssueInput{AssigneeID: &f.bot.UserID})
		hj := f.handoffOne("inst-1")
		must(e.AskQuestion(ctx, authorActor(hj.ID), holdIs.ID, QuestionInput{
			Body: "Which option?", Options: []string{"A", "B"},
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, hj.ID, RunnerEndInput{Attempt: hj.Attempt, Outcome: "done"}))
		if deref(e.load(holdIs.ID).AgentState) != agentWaiting {
			t.Fatalf("expected holding question issue waiting, got %q", deref(e.load(holdIs.ID).AgentState))
		}

		// Case A way out: raising agents_review_rounds alone wakes the author with review_changes
		// (without moving statuses by hand) and leaves unrelated waiting issues alone.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(4))}))(t)
		if got := deref(e.load(is.ID).AgentState); got != agentQueued {
			t.Fatalf("expected raising review rounds to wake Case A issue to queued, got %q", got)
		}
		if got := deref(e.load(holdIs.ID).AgentState); got != agentWaiting {
			t.Fatalf("raising review rounds must not wake unrelated waiting issue, got %q", got)
		}
		wokenAuthor := f.handoffOne("inst-1")
		if wokenAuthor.Reason != jobReasonReviewChanges || wokenAuthor.Issue.ID != is.ID {
			t.Fatalf("expected review_changes job for Case A after raising limit, got reason=%q issue=%s", wokenAuthor.Reason, wokenAuthor.Issue.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, wokenAuthor.ID, RunnerEndInput{Attempt: wokenAuthor.Attempt, Outcome: "done"}))

		// afterStatusToReview refuses another review at 3/3 with the same message, and raising to 4 wakes review.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(3))}))(t)
		fake.Pass(time.Minute)
		must(e.UpdateIssue(ctx, Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-lim", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, is.ID); n != 3 {
			t.Fatalf("expected no extra review job at 3/3 limit, got %d", n)
		}
		if got := latestNeedDetail(is.ID); got != wantLimitMsg {
			t.Fatalf("expected afterStatusToReview limit message %q, got %q", wantLimitMsg, got)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(4))}))(t)
		raisedRev := f.handoffOne("inst-1")
		if raisedRev.Reason != jobReasonReview || raisedRev.Issue.ID != is.ID {
			t.Fatalf("expected review job for issue in review after raising limit, got reason=%q issue=%s", raisedRev.Reason, raisedRev.Issue.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, raisedRev.ID, RunnerEndInput{Attempt: raisedRev.Attempt, Outcome: "done"}))

		// Ways out: unassigning and assigning again sets restarted_at, clears waiting, and resets rounds to 0.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(3))}))(t)
		fake.Pass(time.Minute)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: ptr("")}))(t)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		if got := deref(e.load(is.ID).AgentState); got != agentQueued {
			t.Fatalf("expected reassignment to clear waiting to queued, got %q", got)
		}
		if d := must(e.Issue(ctx, e.owner, is.ID))(t); d.Review == nil || d.Review.Rounds != 0 {
			t.Fatalf("expected reassignment to reset review rounds to 0, got %+v", d.Review)
		}
		reassigned := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, reassigned.ID, RunnerEndInput{Attempt: reassigned.Attempt, Outcome: "done"}))

		// Case 2: PR head deduplication + requeueStaleReviewOnce after stale ok.
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		passCI := func(sha string) {
			t.Helper()
			s := repo.AddCheckSuite(sha, "completed", "success")
			repo.AddCheckRun(s, "ci", "completed", "success", "")
			repo.Build(sha, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		pushHead := func(isID string, prNum int64, branch, msg, file, sha string) string {
			t.Helper()
			h := repo.CommitWithFiles(branch, "bot", msg, github.CommitFile{SHA: sha, Filename: file, Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-a\n+b"})
			repo.SetPullHead(prNum, h)
			e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
				VALUES (?, ?, ?, ?, ?, NULL, ?)`, isID, repoID, prNum, h, f.bot.UserID, fake.Now().UnixMilli())
			return h
		}
		reviewJobCount := func(isID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, isID)
		}

		isPR := e.issue("PR stale ok cap", IssueInput{AssigneeID: &f.bot.UserID})
		wj := f.handoffOne("inst-1")
		repo.Branch(wj.Repo.Branch, "main")
		h1 := repo.CommitWithFiles(wj.Repo.Branch, "bot", "Head 1", github.CommitFile{SHA: "c1", Filename: "work.go", Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-a\n+b"})
		pr := must(e.RunnerPullRequest(ctx, f.ra, wj.ID, RunnerPullRequestInput{
			Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: h1, Title: isPR.Key + " PR stale ok cap", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))

		passCI(h1)
		submitVerdict(isPR.ID, "changes") // 1/3
		fixPR1 := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, fixPR1.ID, RunnerEndInput{Attempt: fixPR1.Attempt, Outcome: "done"}))

		fake.Pass(time.Minute)
		h2 := pushHead(isPR.ID, pr.Number, wj.Repo.Branch, "Head 2", "work.go", "c2")
		passCI(h2)
		revH2 := submitVerdict(isPR.ID, "ok") // still 1/3
		if revH2.Rounds != 1 || revH2.HeadSHA != h2 {
			t.Fatalf("expected ok on h2 with rounds=1, got %+v", revH2)
		}

		// Direct agent move back to In Review on the already-approved head h2 must not queue a second review.
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{StatusID: &inProgress}))(t)
		must(e.UpdateIssue(ctx, Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-dup-ok", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, isPR.ID, IssueInput{StatusID: &reviewStatus}))(t)
		if n := reviewJobCount(isPR.ID); n != 2 {
			t.Fatalf("expected no second review job for already-approved head h2, got %d", n)
		}

		// New head h3 while in In Review makes h2's ok stale -> requeueStaleReviewOnce queues ONE review for h3.
		fake.Pass(time.Minute)
		h3 := pushHead(isPR.ID, pr.Number, wj.Repo.Branch, "Head 3", "work.go", "c3")
		passCI(h3)
		if n := reviewJobCount(isPR.ID); n != 3 {
			t.Fatalf("expected requeueStaleReviewOnce to queue one review for h3, got %d", n)
		}
		rjH3 := f.handoffOne("inst-1")
		// Finish h3's review without a verdict, then poll again and also bounce through In Progress:
		// h3 must still never be queued a second time.
		e.endSilentReview(f.ra, rjH3)
		passCI(h3)
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{StatusID: &inProgress}))(t)
		passCI(h3)
		if n := reviewJobCount(isPR.ID); n != 3 {
			t.Fatalf("expected at most one review job for h3 across stale re-queue and move-to-review, got %d", n)
		}

		// Push h4 (still in In Progress): moves to review and records second changes verdict (2/3).
		fake.Pass(time.Minute)
		h4 := pushHead(isPR.ID, pr.Number, wj.Repo.Branch, "Head 4", "work.go", "c4")
		passCI(h4)
		revH4 := submitVerdict(isPR.ID, "changes")
		if revH4.Rounds != 2 || deref(e.load(isPR.ID).AgentState) == agentWaiting {
			t.Fatalf("expected 2/3 after changes, ok, changes on PR, got %+v state=%q", revH4, deref(e.load(isPR.ID).AgentState))
		}
		fixPR2 := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, fixPR2.ID, RunnerEndInput{Attempt: fixPR2.Attempt, Outcome: "done"}))

		// Push h5: third changes verdict hits 3/3.
		fake.Pass(time.Minute)
		h5 := pushHead(isPR.ID, pr.Number, wj.Repo.Branch, "Head 5", "work.go", "c5")
		passCI(h5)
		revH5 := submitVerdict(isPR.ID, "changes")
		if revH5.Rounds != 3 || deref(e.load(isPR.ID).AgentState) != agentWaiting {
			t.Fatalf("expected 3/3 waiting after third changes on PR, got %+v state=%q", revH5, deref(e.load(isPR.ID).AgentState))
		}

		// Case B1 way out: limit hit in moveIssueToReviewOnce/afterStatusToReview leaves event_key='review'
		// with job_id IS NULL; raising agents_review_rounds alone queues the review for that head once.
		fake.Pass(time.Minute)
		h5b := pushHead(isPR.ID, pr.Number, wj.Repo.Branch, "Head 5b", "work.go", "c5b")
		passCI(h5b)
		if e.load(isPR.ID).StatusID != reviewStatus || deref(e.load(isPR.ID).AgentState) != agentWaiting {
			t.Fatalf("expected moveIssueToReviewOnce to move to review and wait at 3/3, status=%s state=%q", e.load(isPR.ID).StatusID, deref(e.load(isPR.ID).AgentState))
		}
		if n := reviewJobCount(isPR.ID); n != 5 {
			t.Fatalf("expected no review job for h5b at 3/3, got %d", n)
		}
		if got := latestNeedDetail(isPR.ID); got != wantLimitMsg {
			t.Fatalf("expected afterStatusToReview limit message for h5b %q, got %q", wantLimitMsg, got)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(4))}))(t)
		if deref(e.load(isPR.ID).AgentState) != agentQueued || reviewJobCount(isPR.ID) != 6 {
			t.Fatalf("expected raising review rounds to queue h5b review once, state=%q jobs=%d", deref(e.load(isPR.ID).AgentState), reviewJobCount(isPR.ID))
		}
		rjH5b := f.handoffOne("inst-1")
		if rjH5b.Reason != jobReasonReview {
			t.Fatalf("expected review job for h5b after raising limit, got %q", rjH5b.Reason)
		}
		var h5bEventJob *string
		e.ok(e.DB.Q().Get(ctx, &h5bEventJob, `SELECT job_id FROM agent_pr_events WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND kind = 'review' AND event_key = 'review'`, repoID, pr.Number, h5b))
		if deref(h5bEventJob) != rjH5b.ID {
			t.Fatalf("expected h5b review event linked to job %s, got %q", rjH5b.ID, deref(h5bEventJob))
		}
		e.endSilentReview(f.ra, rjH5b)
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{StatusID: &inProgress}))(t)
		passCI(h5b)
		if n := reviewJobCount(isPR.ID); n != 6 {
			t.Fatalf("expected polling green CI on h5b after limit raise not to queue duplicate review, got %d", n)
		}

		// Case B2 way out: requeueStaleReviewOnce hits 3/3 on h6 after stale ok on h5b;
		// raising agents_review_rounds alone queues the review for h6 once.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(3))}))(t)
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{StatusID: &reviewStatus}))(t)
		must(e.ReviewIssue(ctx, e.owner, isPR.ID, ReviewInput{Verdict: "ok"}))(t)
		fake.Pass(time.Minute)
		h6 := pushHead(isPR.ID, pr.Number, wj.Repo.Branch, "Head 6", "work.go", "c6")
		passCI(h6)
		if n := reviewJobCount(isPR.ID); n != 6 {
			t.Fatalf("expected requeueStaleReviewOnce not to queue h6 at 3/3 changes, got %d", n)
		}
		if got := latestNeedDetail(isPR.ID); got != wantLimitMsg {
			t.Fatalf("expected requeueStaleReviewOnce limit message %q, got %q", wantLimitMsg, got)
		}
		if d := must(e.Issue(ctx, e.owner, isPR.ID))(t); d.Review == nil || d.Review.Rounds != 3 || d.Review.MaxRounds != 3 {
			t.Fatalf("expected issue detail rounds=3 max=3 after ok at limit, got %+v", d.Review)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(4))}))(t)
		if deref(e.load(isPR.ID).AgentState) != agentQueued || reviewJobCount(isPR.ID) != 7 {
			t.Fatalf("expected raising review rounds to queue h6 review once, state=%q jobs=%d", deref(e.load(isPR.ID).AgentState), reviewJobCount(isPR.ID))
		}
		rjH6 := f.handoffOne("inst-1")
		if rjH6.Reason != jobReasonReview {
			t.Fatalf("expected review job for h6 after raising limit, got %q", rjH6.Reason)
		}
		var h6EventJob *string
		e.ok(e.DB.Q().Get(ctx, &h6EventJob, `SELECT job_id FROM agent_pr_events WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND kind = 'review' AND event_key = ?`, repoID, pr.Number, h6, "requeue:"+h6))
		if deref(h6EventJob) != rjH6.ID {
			t.Fatalf("expected h6 requeue event linked to job %s, got %q", rjH6.ID, deref(h6EventJob))
		}
		e.endSilentReview(f.ra, rjH6)
		passCI(h6)
		if n := reviewJobCount(isPR.ID); n != 7 {
			t.Fatalf("expected polling green CI on h6 after limit raise not to queue duplicate review, got %d", n)
		}

		// Refused stale-ok requeue (limit hit on h7) must not block green CI after reassign and retry.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(3))}))(t)
		must(e.ReviewIssue(ctx, e.owner, isPR.ID, ReviewInput{Verdict: "ok"}))(t)
		fake.Pass(time.Minute)
		h7 := pushHead(isPR.ID, pr.Number, wj.Repo.Branch, "Head 7", "work.go", "c7")
		passCI(h7)
		if n := reviewJobCount(isPR.ID); n != 7 {
			t.Fatalf("expected requeueStaleReviewOnce not to queue h7 at 3/3 changes, got %d", n)
		}
		if got := latestNeedDetail(isPR.ID); got != wantLimitMsg {
			t.Fatalf("expected requeueStaleReviewOnce limit message for h7 %q, got %q", wantLimitMsg, got)
		}
		var h7EventJob *string
		e.ok(e.DB.Q().Get(ctx, &h7EventJob, `SELECT job_id FROM agent_pr_events WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND kind = 'review' AND event_key = ?`, repoID, pr.Number, h7, "requeue:"+h7))
		if h7EventJob != nil {
			t.Fatalf("expected refused requeue:h7 to keep job_id NULL, got %q", *h7EventJob)
		}
		// Ways out: reassign, then retry a waiting job (resets rounds to 0).
		fake.Pass(time.Minute)
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{AssigneeID: ptr("")}))(t)
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		reassignPR := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, reassignPR.ID, RunnerEndInput{Attempt: reassignPR.Attempt, Outcome: "done"}))
		e.sql(`UPDATE agent_jobs SET state = 'waiting' WHERE id = ?`, fixPR2.ID)
		fake.Pass(time.Minute)
		must(e.RetryJob(ctx, e.owner, fixPR2.ID))(t)
		retriedPR := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, retriedPR.ID, RunnerEndInput{Attempt: retriedPR.Attempt, Outcome: "done"}))
		if d := must(e.Issue(ctx, e.owner, isPR.ID))(t); d.Review == nil || d.Review.Rounds != 0 {
			t.Fatalf("expected RetryJob to reset review rounds to 0, got %+v", d.Review)
		}
		// Back in In Progress with no new commit: green CI on h7 must move to In Review and start one review.
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{StatusID: &inProgress}))(t)
		passCI(h7)
		if e.load(isPR.ID).StatusID != reviewStatus || reviewJobCount(isPR.ID) != 8 {
			t.Fatalf("expected green CI on h7 after reset to move to review and queue one job, status=%s jobs=%d", e.load(isPR.ID).StatusID, reviewJobCount(isPR.ID))
		}
		rjH7 := f.handoffOne("inst-1")
		if rjH7.Reason != jobReasonReview {
			t.Fatalf("expected review job for h7 after reset, got %q", rjH7.Reason)
		}
		e.endSilentReview(f.ra, rjH7)
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{StatusID: &inProgress}))(t)
		passCI(h7)
		if n := reviewJobCount(isPR.ID); n != 8 {
			t.Fatalf("expected at most one review job for h7 after reset, got %d", n)
		}
	})
}

func TestReviewLimitRaiseResolvesLeadStuckAndResetsMoveEvent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		lead := e.runnerAgent(e.owner, "Lead")
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		must(e.SetAgentSetup(ctx, e.owner, lead.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, lead.UserID, "member"))(t)
		nowMs := fake.Now().UnixMilli()
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at) VALUES (?, ?, ?, 'Lead', ?, NULL, ?, ?)`,
			store.NewID(), e.p.ID, e.owner.UserID, lead.UserID, nowMs, nowMs)
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, created_at, updated_at)
			SELECT ?, ?, team_of, 'Worker', ?, id, ?, ? FROM team_nodes WHERE project_id = ? AND team_of = ? AND parent_id IS NULL`,
			store.NewID(), e.p.ID, f.bot.UserID, nowMs, nowMs, e.p.ID, e.owner.UserID)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &reviewer.UserID, AgentsReviewRounds: ptr(int64(1)), AgentsFollow: ptr(followNever), AgentsLeadWatch: ptr(true),
		}))(t)

		// 1. Lead-deferred review_limit resolves when raising agents_review_rounds wakes the author.
		inProgress := e.p.status("In Progress")
		reviewStatus := e.p.status("In Review")
		isLead := e.issue("Lead watched limit", IssueInput{AssigneeID: &f.bot.UserID, StatusID: &reviewStatus})
		aj := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, aj.ID, RunnerEndInput{Attempt: aj.Attempt, Outcome: "done"}))
		must(e.ReviewIssue(ctx, e.owner, isLead.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "a.go:1", Problem: "fix it"}},
		}))(t)
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = 'review_limit' AND resolved_at IS NULL`, isLead.ID); n != 1 {
			t.Fatalf("expected open review_limit lead_stuck_events row, got %d", n)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(2))}))(t)
		if got := deref(e.load(isLead.ID).AgentState); got != agentQueued {
			t.Fatalf("expected lead-watched Case A issue queued after raise, got %q", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = 'review_limit' AND resolved_at IS NULL`, isLead.ID); n != 0 {
			t.Fatalf("expected review_limit lead_stuck_events row resolved after raise, got %d", n)
		}
		woken := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, woken.ID, RunnerEndInput{Attempt: woken.Attempt, Outcome: "done"}))

		// 2. moveIssueToReviewOnce refused at limit (event_key='review', job_id NULL) also allows green CI after reset.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(1)), AgentsLeadWatch: ptr(false)}))(t)
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		passCI := func(sha string) {
			t.Helper()
			s := repo.AddCheckSuite(sha, "completed", "success")
			repo.AddCheckRun(s, "ci", "completed", "success", "")
			repo.Build(sha, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		isPR := e.issue("Refused move reset", IssueInput{AssigneeID: &f.bot.UserID})
		wj := f.handoffOne("inst-1")
		repo.Branch(wj.Repo.Branch, "main")
		h1 := repo.CommitWithFiles(wj.Repo.Branch, "bot", "Head 1", github.CommitFile{SHA: "m1", Filename: "m.go", Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-a\n+b"})
		pr := must(e.RunnerPullRequest(ctx, f.ra, wj.ID, RunnerPullRequestInput{
			Attempt: wj.Attempt, Branch: wj.Repo.Branch, Head: h1, Title: isPR.Key + " Refused move reset", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, wj.ID, RunnerEndInput{Attempt: wj.Attempt, Outcome: "done"}))
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{StatusID: &reviewStatus}))(t)
		must(e.ReviewIssue(ctx, e.owner, isPR.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "m.go:1", Problem: "fix it"}},
		}))(t)
		fake.Pass(time.Minute)
		h2 := repo.CommitWithFiles(wj.Repo.Branch, "bot", "Head 2", github.CommitFile{SHA: "m2", Filename: "m.go", Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-b\n+c"})
		repo.SetPullHead(pr.Number, h2)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
			VALUES (?, ?, ?, ?, ?, NULL, ?)`, isPR.ID, repoID, pr.Number, h2, f.bot.UserID, fake.Now().UnixMilli())
		passCI(h2)
		if e.load(isPR.ID).StatusID != reviewStatus || e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, isPR.ID) != 0 {
			t.Fatalf("expected moveIssueToReviewOnce to move to review and stop at 1/1 without queuing")
		}
		fake.Pass(time.Minute)
		e.sql(`UPDATE agent_jobs SET state = 'waiting' WHERE id = ?`, wj.ID)
		must(e.RetryJob(ctx, e.owner, wj.ID))(t)
		retried := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, retried.ID, RunnerEndInput{Attempt: retried.Attempt, Outcome: "done"}))
		must(e.UpdateIssue(ctx, e.owner, isPR.ID, IssueInput{StatusID: &inProgress}))(t)
		passCI(h2)
		if e.load(isPR.ID).StatusID != reviewStatus || e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, isPR.ID) != 1 {
			t.Fatalf("expected green CI on h2 after reset to queue one review job")
		}
	})
}

func TestReviewForeignBranchForkAndUnavailableCommit(t *testing.T) {
	for _, v := range []string{"2.5.9", "2.5.10"} {
		if !lacksReviewCommit(v) {
			t.Fatalf("expected version %q to lack review commit support", v)
		}
	}
	for _, v := range []string{"2.6.0", "v2.6.0", "2.6", "2.6.1", "2.6.0-rc.1", "dev"} {
		if lacksReviewCommit(v) {
			t.Fatalf("expected version %q to support review commits", v)
		}
	}
	if !strings.Contains(waitReviewCommitRunner, "Kura 2.6.0 or newer") {
		t.Fatalf("expected waitReviewCommitRunner to name Kura 2.6.0 or newer, got %q", waitReviewCommitRunner)
	}

	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now

		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &reviewer.UserID, AgentsLeadWatch: ptr(false),
		}))(t)

		repoA := fake.NewRepo("nova-works/rocket", true)
		repoB := fake.NewRepo("nova-works/other", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repoA, repoB)
		accountID, repoAID, _ := e.connected(app, instID, repoA)
		repoBID, prLinkBID := store.NewID(), store.NewID()
		nowMs := fake.Now().UnixMilli()
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES (?, ?, ?, ?, ?, 'main', ?, ?)`,
			repoBID, e.ws.ID, accountID, repoB.ID(), repoB.Name(), nowMs, nowMs)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, follows_releases, enabled_at, created_at) VALUES (?, ?, ?, FALSE, ?, ?)`,
			prLinkBID, e.p.ID, repoBID, nowMs, nowMs)

		pollAtVersion := func(ver string) RunnerPollOutput {
			t.Helper()
			return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-1", Version: ver, Platform: "darwin/arm64",
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
				Free:     2,
			}))(t)
		}
		reviewStatus := e.p.status("In Review")
		finishAuthorAndMoveToReview := func(isID string) {
			t.Helper()
			aj := f.handoffOne("inst-1")
			e.ok(e.RunnerEnd(ctx, f.ra, aj.ID, RunnerEndInput{Attempt: aj.Attempt, Outcome: "done"}))
			must(e.UpdateIssue(ctx, Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: "k-move-" + isID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}, isID, IssueInput{StatusID: &reviewStatus}))(t)
		}

		// 1. Linked, open, non-fork PR on a branch Kura did not create.
		isExt := e.issue("External branch PR", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoAID})
		prExt := repoA.Open(githubtest.Pull{
			Title:  isExt.Key + " external branch change",
			Branch: "automations",
			Base:   "main",
		})
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		var hExt string
		e.ok(e.DB.Q().Get(ctx, &hExt, `SELECT head FROM git_changes WHERE repo_id = ? AND number = ?`, repoAID, prExt))
		if hExt == "" {
			t.Fatal("expected git_changes.head for external PR")
		}
		finishAuthorAndMoveToReview(isExt.ID)

		var revJobExtID, queuedBranch string
		e.ok(e.DB.Q().Get(ctx, &revJobExtID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isExt.ID, jobReasonReview))
		e.ok(e.DB.Q().Get(ctx, &queuedBranch, `SELECT branch FROM agent_jobs WHERE id = ?`, revJobExtID))
		if queuedBranch != "" {
			t.Fatalf("expected queued review job branch='' before handoff, got %q", queuedBranch)
		}

		// Older runners wait instead of reviewing the wrong branch (2.5.9 is older than 2.6.0).
		if pOld := pollAtVersion("2.5.9"); len(pOld.Jobs) != 0 {
			t.Fatalf("expected 2.5.9 runner not to receive foreign-branch review job, got %+v", pOld.Jobs)
		}
		if got := must(e.Job(ctx, e.owner, revJobExtID))(t); got.Detail != waitReviewCommitRunner {
			t.Fatalf("expected waitReviewCommitRunner detail %q, got %q", waitReviewCommitRunner, got.Detail)
		}

		// 2.6.0 runner receives exact review commit and branch while keeping Kura branch and read-only rights.
		pNew := pollAtVersion("2.6.0")
		if len(pNew.Jobs) != 1 {
			t.Fatalf("expected 1 review job on 2.6.0 runner, got %d", len(pNew.Jobs))
		}
		rjExt := pNew.Jobs[0]
		if rjExt.Reason != jobReasonReview || !rjExt.Project.ReadOnly || rjExt.Project.Rights != rightsLocal {
			t.Fatalf("unexpected review job flags: reason=%q read_only=%v rights=%q", rjExt.Reason, rjExt.Project.ReadOnly, rjExt.Project.Rights)
		}
		if rjExt.Repo == nil || rjExt.Repo.ReviewBranch != "automations" || rjExt.Repo.ReviewPRNumber != prExt || rjExt.Repo.ReviewHeadSHA != hExt {
			t.Fatalf("unexpected review repo fields: %+v (want branch=automations pr=%d head=%s)", rjExt.Repo, prExt, hExt)
		}
		if rjExt.Repo.Branch == "automations" {
			t.Fatalf("review job must keep Kura branch name, got %q", rjExt.Repo.Branch)
		}
		var jobBranch, jobHead, jobKeyID string
		e.ok(e.DB.Q().Get(ctx, &jobBranch, `SELECT branch FROM agent_jobs WHERE id = ?`, rjExt.ID))
		e.ok(e.DB.Q().Get(ctx, &jobHead, `SELECT head_sha FROM agent_jobs WHERE id = ?`, rjExt.ID))
		e.ok(e.DB.Q().Get(ctx, &jobKeyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, rjExt.ID))
		if jobBranch == "automations" || jobBranch != rjExt.Repo.Branch || jobHead != hExt {
			t.Fatalf("expected agent_jobs branch=%q head_sha=%s, got branch=%q head_sha=%q", rjExt.Repo.Branch, hExt, jobBranch, jobHead)
		}
		if ok, err := isValidIssueBranch(ctx, e.DB.Q(), isExt.ID, repoAID, "main", "automations"); err != nil || ok {
			t.Fatalf("external PR branch must not become a Kura-owned branch: ok=%v err=%v", ok, err)
		}
		e.refused(skip(e.RunnerGitToken(ctx, f.ra, rjExt.ID, RunnerGitTokenInput{Attempt: rjExt.Attempt, For: "push"})), "forbidden")
		e.refused(skip(e.RunnerPullRequest(ctx, f.ra, rjExt.ID, RunnerPullRequestInput{Attempt: rjExt.Attempt, Branch: "automations", Head: hExt, Title: "no"})), "forbidden")

		// When the runner cannot fetch that commit, no verdict can be given and the issue says why.
		failDetail := "could not fetch review commit: commit " + hExt[:7] + " could not be fetched from nova-works/rocket"
		e.ok(e.RunnerEnd(ctx, f.ra, rjExt.ID, RunnerEndInput{Attempt: rjExt.Attempt, Outcome: "failed", Detail: failDetail}))
		revActor := Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: jobKeyID, JobID: rjExt.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		e.refused(skip(e.ReviewIssue(ctx, revActor, isExt.ID, ReviewInput{Verdict: "ok"})), "forbidden")
		if n := e.count(`SELECT COUNT(*) FROM issue_reviews WHERE issue_id = ?`, isExt.ID); n != 0 {
			t.Fatalf("expected no verdict recorded when fetch failed, got %d", n)
		}
		if got := must(e.Job(ctx, e.owner, rjExt.ID))(t); got.Detail != failDetail {
			t.Fatalf("expected failure detail %q on review job, got %q", failDetail, got.Detail)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed' AND new_value = ?`, isExt.ID, rjExt.ID); n != 1 {
			t.Fatalf("expected 1 agent.job_failed event on issue, got %d", n)
		}

		// An "ok" verdict for an external branch in repoA is stored with exact head hExtOK.
		isExtOK := e.issue("External branch PR ok", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoAID})
		prExtOK := repoA.Open(githubtest.Pull{
			Title:  isExtOK.Key + " external branch approval",
			Branch: "automations-ok",
			Base:   "main",
		})
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		var hExtOK string
		e.ok(e.DB.Q().Get(ctx, &hExtOK, `SELECT head FROM git_changes WHERE repo_id = ? AND number = ?`, repoAID, prExtOK))
		if hExtOK == "" {
			t.Fatal("expected git_changes.head for external approval PR")
		}
		finishAuthorAndMoveToReview(isExtOK.ID)
		pExtOK := pollAtVersion("2.6.0")
		if len(pExtOK.Jobs) != 1 {
			t.Fatalf("expected 1 review job for external approval PR, got %d", len(pExtOK.Jobs))
		}
		rjExtOK := pExtOK.Jobs[0]
		if rjExtOK.Repo == nil || rjExtOK.Repo.ReviewBranch != "automations-ok" || rjExtOK.Repo.ReviewPRNumber != prExtOK || rjExtOK.Repo.ReviewHeadSHA != hExtOK {
			t.Fatalf("unexpected review repo fields for external approval: %+v", rjExtOK.Repo)
		}
		var extOKKeyID string
		e.ok(e.DB.Q().Get(ctx, &extOKKeyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, rjExtOK.ID))
		extOKActor := Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: extOKKeyID, JobID: rjExtOK.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		revExtOK := must(e.ReviewIssue(ctx, extOKActor, isExtOK.ID, ReviewInput{Verdict: "ok"}))(t)
		if revExtOK.HeadSHA != hExtOK || revExtOK.Stale {
			t.Fatalf("expected fresh ok review on %s, got %+v", hExtOK, revExtOK)
		}
		var storedExtOKHead string
		e.ok(e.DB.Q().Get(ctx, &storedExtOKHead, `SELECT head_sha FROM issue_reviews WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, isExtOK.ID))
		if storedExtOKHead != hExtOK {
			t.Fatalf("expected issue_reviews.head_sha=%s, got %q", hExtOK, storedExtOKHead)
		}
		if approved, err := hasApprovedReview(ctx, e.DB.Q(), isExtOK.ID, hExtOK, ""); err != nil || !approved {
			t.Fatalf("expected hasApprovedReview true for %s, got approved=%v err=%v", hExtOK, approved, err)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjExtOK.ID, RunnerEndInput{Attempt: rjExtOK.Attempt, Outcome: "done"}))

		// 2. Pull request from a fork stays excluded.
		isFork := e.issue("Fork PR", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoAID})
		repoA.Open(githubtest.Pull{
			Title:  isFork.Key + " fork change",
			Branch: "ext-fork",
			Base:   "main",
			Fork:   true,
		})
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		finishAuthorAndMoveToReview(isFork.ID)
		pFork := pollAtVersion("2.6.0")
		if len(pFork.Jobs) != 1 {
			t.Fatalf("expected 1 review job for fork issue, got %d", len(pFork.Jobs))
		}
		rjFork := pFork.Jobs[0]
		if rjFork.Repo == nil || rjFork.Repo.ReviewHeadSHA != "" || rjFork.Repo.ReviewBranch != "" || rjFork.Repo.ReviewPRNumber != 0 {
			t.Fatalf("fork PR must not set review commit fields, got %+v", rjFork.Repo)
		}
		var forkHead string
		e.ok(e.DB.Q().Get(ctx, &forkHead, `SELECT head_sha FROM agent_jobs WHERE id = ?`, rjFork.ID))
		if forkHead != "" {
			t.Fatalf("fork PR must not pin head_sha, got %q", forkHead)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjFork.ID, RunnerEndInput{Attempt: rjFork.Attempt, Outcome: "done"}))

		// 3. Open non-fork PR in another repository does not attach to a review of repoA.
		isOther := e.issue("Other repo PR", IssueInput{AssigneeID: &f.bot.UserID, RepoID: &repoAID})
		prOtherB := repoB.Open(githubtest.Pull{
			Title:  isOther.Key + " other repo change",
			Branch: "automations-b",
			Base:   "main",
		})
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		var hOtherB string
		e.ok(e.DB.Q().Get(ctx, &hOtherB, `SELECT head FROM git_changes WHERE repo_id = ? AND number = ?`, repoBID, prOtherB))
		if hOtherB == "" {
			t.Fatal("expected git_changes.head for other-repo PR")
		}
		finishAuthorAndMoveToReview(isOther.ID)
		pOther := pollAtVersion("2.6.0")
		if len(pOther.Jobs) != 1 {
			t.Fatalf("expected 1 review job for other-repo issue, got %d", len(pOther.Jobs))
		}
		rjOther := pOther.Jobs[0]
		if rjOther.Repo == nil || rjOther.Repo.Name != "nova-works/rocket" {
			t.Fatalf("expected review job on repoA, got %+v", rjOther.Repo)
		}
		if rjOther.Repo.ReviewHeadSHA != "" || rjOther.Repo.ReviewBranch != "" || rjOther.Repo.ReviewPRNumber != 0 {
			t.Fatalf("PR from another repo must not set review commit fields, got %+v", rjOther.Repo)
		}
		var otherHead, otherKeyID string
		e.ok(e.DB.Q().Get(ctx, &otherHead, `SELECT head_sha FROM agent_jobs WHERE id = ?`, rjOther.ID))
		e.ok(e.DB.Q().Get(ctx, &otherKeyID, `SELECT key_id FROM agent_jobs WHERE id = ?`, rjOther.ID))
		if otherHead != "" {
			t.Fatalf("PR from another repo must not pin head_sha, got %q", otherHead)
		}
		otherActor := Actor{UserID: reviewer.UserID, Kind: "agent", KeyID: otherKeyID, JobID: rjOther.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		revOther := must(e.ReviewIssue(ctx, otherActor, isOther.ID, ReviewInput{Verdict: "ok"}))(t)
		if revOther.HeadSHA == hOtherB || revOther.HeadSHA != "" || !revOther.Stale {
			t.Fatalf("review job without pinned head must not store repoB head %s, got %+v", hOtherB, revOther)
		}
		var storedOtherHead string
		e.ok(e.DB.Q().Get(ctx, &storedOtherHead, `SELECT head_sha FROM issue_reviews WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, isOther.ID))
		if storedOtherHead == hOtherB || storedOtherHead != "" {
			t.Fatalf("expected issue_reviews.head_sha empty (not %s), got %q", hOtherB, storedOtherHead)
		}
		if approved, err := hasApprovedReview(ctx, e.DB.Q(), isOther.ID, hOtherB, ""); err != nil || approved {
			t.Fatalf("expected hasApprovedReview false for repoB head %s, got approved=%v err=%v", hOtherB, approved, err)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjOther.ID, RunnerEndInput{Attempt: rjOther.Attempt, Outcome: "done"}))
	})
}

func TestReviewChangesLeavesForeignBranchEmpty(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewRounds: ptr(int64(2)), AgentsFollow: ptr(followNever),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)

		inProgress := e.p.status("In Progress")
		reviewStatus := e.p.status("In Review")
		is := e.issue("Foreign branch review", IssueInput{AssigneeID: &f.bot.UserID, StatusID: &inProgress})
		authorJob := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, authorJob.ID, RunnerEndInput{Attempt: authorJob.Attempt, Outcome: "done"}))

		const foreignBranch = "external-feature"
		prNum := repo.Open(githubtest.Pull{
			Branch: foreignBranch,
			Title:  is.Key + " External branch change",
		})
		wantHead := repo.PullHead(prNum)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))

		gotHead, gotBranch, err := currentIssueHeadSHA(ctx, e.DB.Q(), is.ID)
		if err != nil {
			t.Fatal(err)
		}
		if gotHead != wantHead || gotBranch != foreignBranch {
			t.Fatalf("expected linked PR head=%s branch=%s, got head=%s branch=%s", wantHead, foreignBranch, gotHead, gotBranch)
		}
		if ok, err := isValidIssueBranch(ctx, e.DB.Q(), is.ID, repoID, "main", foreignBranch); err != nil || ok {
			t.Fatalf("expected foreign branch invalid before review, ok=%v err=%v", ok, err)
		}

		// ReviewIssue -> wakeAuthorForChanges insert path leaves branch empty.
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "app.go:1", Problem: "fix it"}},
		}))(t)

		var inserted struct {
			ID      string `db:"id"`
			State   string `db:"state"`
			Reason  string `db:"reason"`
			Branch  string `db:"branch"`
			HeadSHA string `db:"head_sha"`
		}
		e.ok(e.DB.Q().Get(ctx, &inserted, `SELECT id, state, reason, branch, head_sha FROM agent_jobs WHERE issue_id = ? AND id <> ?`, is.ID, authorJob.ID))
		if inserted.State != jobQueued || inserted.Reason != jobReasonReviewChanges || inserted.Branch != "" || inserted.HeadSHA != wantHead {
			t.Fatalf("expected queued review_changes job with empty branch and head %s, got %+v", wantHead, inserted)
		}
		if ok, err := isValidIssueBranch(ctx, e.DB.Q(), is.ID, repoID, "main", foreignBranch); err != nil || ok {
			t.Fatalf("expected foreign branch invalid after ReviewIssue, ok=%v err=%v", ok, err)
		}

		// wakeProjectReviewLimitIssues -> wakeAuthorForChanges waiting-job update path also leaves branch empty.
		e.sql(`UPDATE agent_jobs SET state = 'waiting', wait_cause = '' WHERE id = ?`, inserted.ID)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &reviewStatus}))(t)
		must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "app.go:2", Problem: "fix again"}},
		}))(t)
		if got := deref(e.load(is.ID).AgentState); got != agentWaiting {
			t.Fatalf("expected waiting state at review limit, got %q", got)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(3))}))(t)

		var woken struct {
			State   string `db:"state"`
			Reason  string `db:"reason"`
			Branch  string `db:"branch"`
			HeadSHA string `db:"head_sha"`
		}
		e.ok(e.DB.Q().Get(ctx, &woken, `SELECT state, reason, branch, head_sha FROM agent_jobs WHERE id = ?`, inserted.ID))
		if woken.State != jobQueued || woken.Reason != jobReasonReviewChanges || woken.Branch != "" || woken.HeadSHA != wantHead {
			t.Fatalf("expected woken waiting job with empty branch and head %s, got %+v", wantHead, woken)
		}
		if ok, err := isValidIssueBranch(ctx, e.DB.Q(), is.ID, repoID, "main", foreignBranch); err != nil || ok {
			t.Fatalf("expected foreign branch invalid after wakeProjectReviewLimitIssues, ok=%v err=%v", ok, err)
		}

		fixJob := f.handoffOne("inst-1")
		if fixJob.ID != inserted.ID || fixJob.Repo == nil || fixJob.Repo.Branch == foreignBranch || !strings.HasPrefix(fixJob.Repo.Branch, "kura/") {
			t.Fatalf("expected handed-off review_changes job on Kura branch, got id=%s repo=%+v", fixJob.ID, fixJob.Repo)
		}
	})
}

func TestOwedReviewStartsAfterOpenJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &reviewer.UserID, AgentsReviewRounds: ptr(int64(2)),
		}))(t)

		reviewStatus := e.p.status("In Review")
		inProgress := e.p.status("In Progress")
		coderActor := func(tag string) Actor {
			return Actor{UserID: f.bot.UserID, Kind: "agent", KeyID: tag, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		}
		insertOpenJob := func(issueID, agentID, reason, state string) string {
			id := store.NewID()
			now := fake.Now().UnixMilli()
			var started *int64
			if state == jobRunning {
				started = &now
			}
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, ?, 0, '', ?, ?)`,
				id, agentID, issueID, e.p.ID, f.runner.ID, reason, state, now, started)
			return id
		}
		owedCount := func(issueID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_review_wakes WHERE issue_id = ?`, issueID)
		}
		reviewCount := func(issueID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, issueID)
		}

		// 1. Open agent_message job (no PR): In Review records owed review and ReviewNote;
		// done starts exactly one review.
		is1 := e.issue("Message then review", IssueInput{AssigneeID: &f.bot.UserID})
		aj1 := f.handoffOne("inst-1")
		msg1 := insertOpenJob(is1.ID, reviewer.UserID, "agent_message", jobQueued)
		must(e.UpdateIssue(ctx, coderActor("k-ow-1"), is1.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, aj1.ID, RunnerEndInput{Attempt: aj1.Attempt, Outcome: "done"}))
		if reviewCount(is1.ID) != 0 || owedCount(is1.ID) != 1 {
			t.Fatalf("case 1: expected 0 review jobs and 1 owed wake, got reviews=%d owed=%d", reviewCount(is1.ID), owedCount(is1.ID))
		}
		wantNote := "The reviewer already has an open job (agent_message) on this issue; the review starts automatically after it ends."
		if note := must(e.ReviewNote(ctx, is1.ID))(t); note != wantNote {
			t.Fatalf("case 1: ReviewNote = %q, want %q", note, wantNote)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed'`, is1.ID); n != 0 {
			t.Fatalf("case 1: expected no manager notification while deferred, got %d", n)
		}
		rjMsg := f.handoffOne("inst-1")
		if rjMsg.ID != msg1 {
			t.Fatalf("case 1: expected message job %s, got %s", msg1, rjMsg.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsg.ID, RunnerEndInput{Attempt: rjMsg.Attempt, Outcome: "done"}))
		if reviewCount(is1.ID) != 1 || owedCount(is1.ID) != 0 {
			t.Fatalf("case 1 after done: expected 1 review job and 0 owed wakes, got reviews=%d owed=%d", reviewCount(is1.ID), owedCount(is1.ID))
		}
		if note := must(e.ReviewNote(ctx, is1.ID))(t); note != "" {
			t.Fatalf("case 1 after done: expected empty ReviewNote, got %q", note)
		}
		rev1 := f.handoffOne("inst-1")
		if rev1.Reason != jobReasonReview || rev1.Issue.ID != is1.ID {
			t.Fatalf("case 1: expected review job for %s, got %+v", is1.ID, rev1)
		}
		// Open review job still keeps a second one away.
		must(e.UpdateIssue(ctx, e.owner, is1.ID, IssueInput{StatusID: &inProgress}))(t)
		must(e.UpdateIssue(ctx, coderActor("k-ow-1b"), is1.ID, IssueInput{StatusID: &reviewStatus}))(t)
		if reviewCount(is1.ID) != 1 || owedCount(is1.ID) != 0 {
			t.Fatalf("open review guard: expected 1 review and 0 owed wakes, got reviews=%d owed=%d", reviewCount(is1.ID), owedCount(is1.ID))
		}
		if note := must(e.ReviewNote(ctx, is1.ID))(t); note != "" {
			t.Fatalf("open review guard: expected empty ReviewNote, got %q", note)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rev1.ID, RunnerEndInput{Attempt: rev1.Attempt, Outcome: "done"}))
		if reviewCount(is1.ID) != 1 {
			t.Fatalf("open review guard after end: expected still 1 review, got %d", reviewCount(is1.ID))
		}

		// 2. Follow-up job from unread message: review waits until follow-up job ends.
		is2 := e.issue("Follow-up before review", IssueInput{AssigneeID: &f.bot.UserID})
		aj2 := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, aj2.ID, RunnerEndInput{Attempt: aj2.Attempt, Outcome: "done"}))
		msg2 := insertOpenJob(is2.ID, reviewer.UserID, "agent_message", jobQueued)
		rjMsg2 := f.handoffOne("inst-1")
		if rjMsg2.ID != msg2 {
			t.Fatalf("case 2: expected message job %s, got %s", msg2, rjMsg2.ID)
		}
		must(e.UpdateIssue(ctx, coderActor("k-ow-2"), is2.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES (?, ?, 'agent_message', 'more context', ?)`,
			store.NewID(), msg2, fake.Now().UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsg2.ID, RunnerEndInput{Attempt: rjMsg2.Attempt, Outcome: "done"}))
		if reviewCount(is2.ID) != 0 || owedCount(is2.ID) != 1 {
			t.Fatalf("case 2 after first end: expected 0 reviews and 1 owed wake, got reviews=%d owed=%d", reviewCount(is2.ID), owedCount(is2.ID))
		}
		follow2 := f.handoffOne("inst-1")
		if follow2.Reason != "agent_message" || follow2.Issue.ID != is2.ID {
			t.Fatalf("case 2: expected follow-up agent_message job, got reason=%q issue=%s", follow2.Reason, follow2.Issue.ID)
		}
		var inpID string
		e.ok(e.DB.Q().Get(ctx, &inpID, `SELECT id FROM agent_job_inputs WHERE job_id = ? AND delivered_at IS NULL`, follow2.ID))
		e.ok(e.RunnerInputs(ctx, f.ra, follow2.ID, RunnerInputsAck{Attempt: &follow2.Attempt, Delivered: []string{inpID}}))
		e.ok(e.RunnerEnd(ctx, f.ra, follow2.ID, RunnerEndInput{Attempt: follow2.Attempt, Outcome: "done"}))
		if reviewCount(is2.ID) != 1 || owedCount(is2.ID) != 0 {
			t.Fatalf("case 2 after follow-up end: expected 1 review and 0 owed wakes, got reviews=%d owed=%d", reviewCount(is2.ID), owedCount(is2.ID))
		}
		rev2 := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rev2.ID, RunnerEndInput{Attempt: rev2.Attempt, Outcome: "done"}))

		// 3. Other end outcomes: failed, time, stopped, StopAgentJob, and server-side cancel.
		for _, tc := range []struct {
			name   string
			reason string
			finish func(isID, jobID string, rj *RunnerJob)
		}{
			{
				name: "failed", reason: "agent_message",
				finish: func(_, _ string, rj *RunnerJob) {
					e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "failed", Detail: "boom"}))
				},
			},
			{
				name: "time", reason: "agent_message",
				finish: func(_, _ string, rj *RunnerJob) {
					e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "time"}))
				},
			},
			{
				name: "stopped", reason: "agent_message",
				finish: func(_, _ string, rj *RunnerJob) {
					e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "stopped"}))
				},
			},
			{
				name: "stop_agent_job", reason: "agent_message",
				finish: func(isID, jobID string, _ *RunnerJob) {
					_, _, err := e.StopAgentJob(ctx, e.owner, isID, jobID)
					e.ok(err)
				},
			},
			{
				name: "canceled", reason: "agent_message",
				finish: func(_, jobID string, _ *RunnerJob) {
					e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
						j, err := loadJob(ctx, q, jobID)
						if err != nil {
							return err
						}
						return e.endJobRow(ctx, q, systemActor, j, jobCanceled, "Canceled", true)
					}))
				},
			},
		} {
			is := e.issue("End outcome "+tc.name, IssueInput{AssigneeID: &f.bot.UserID})
			aj := f.handoffOne("inst-1")
			e.ok(e.RunnerEnd(ctx, f.ra, aj.ID, RunnerEndInput{Attempt: aj.Attempt, Outcome: "done"}))
			jid := insertOpenJob(is.ID, reviewer.UserID, tc.reason, jobQueued)
			var rj *RunnerJob
			if tc.name == "failed" || tc.name == "time" || tc.name == "stopped" {
				handed := f.handoffOne("inst-1")
				if handed.ID != jid {
					t.Fatalf("%s: expected job %s, got %s", tc.name, jid, handed.ID)
				}
				rj = &handed
			}
			must(e.UpdateIssue(ctx, coderActor("k-ow-"+tc.name), is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			if owedCount(is.ID) != 1 || reviewCount(is.ID) != 0 {
				t.Fatalf("%s: expected owed wake before end", tc.name)
			}
			tc.finish(is.ID, jid, rj)
			if reviewCount(is.ID) != 1 || owedCount(is.ID) != 0 {
				t.Fatalf("%s: expected 1 review and 0 owed wakes after end, got reviews=%d owed=%d", tc.name, reviewCount(is.ID), owedCount(is.ID))
			}
			rv := f.handoffOne("inst-1")
			if rv.Reason != jobReasonReview || rv.Issue.ID != is.ID {
				t.Fatalf("%s: expected review job for %s, got reason=%q issue=%s", tc.name, is.ID, rv.Reason, rv.Issue.ID)
			}
			e.ok(e.RunnerEnd(ctx, f.ra, rv.ID, RunnerEndInput{Attempt: rv.Attempt, Outcome: "done"}))
		}

		// 4. Owed review falls away when leaving review, closing, stopping, changing reviewer,
		// approving the current head, becoming an author, or disabling/pausing the reviewer.
		dropCase := func(name string, setup func(isID, msgID string)) (string, string) {
			is := e.issue("Drop "+name, IssueInput{AssigneeID: &f.bot.UserID})
			aj := f.handoffOne("inst-1")
			e.ok(e.RunnerEnd(ctx, f.ra, aj.ID, RunnerEndInput{Attempt: aj.Attempt, Outcome: "done"}))
			msgID := insertOpenJob(is.ID, reviewer.UserID, "agent_message", jobQueued)
			rj := f.handoffOne("inst-1")
			must(e.UpdateIssue(ctx, coderActor("k-drop-"+name), is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			if owedCount(is.ID) != 1 {
				t.Fatalf("drop %s: expected owed wake", name)
			}
			setup(is.ID, msgID)
			if rj.ID == msgID {
				_ = e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"})
			}
			if reviewCount(is.ID) != 0 || owedCount(is.ID) != 0 {
				t.Fatalf("drop %s: expected 0 reviews and 0 owed wakes, got reviews=%d owed=%d", name, reviewCount(is.ID), owedCount(is.ID))
			}
			if note := must(e.ReviewNote(ctx, is.ID))(t); note != "" && name != "authored" && name != "paused" {
				t.Fatalf("drop %s: expected empty ReviewNote, got %q", name, note)
			}
			return is.ID, msgID
		}

		// Left review status.
		dropCase("left_review", func(isID, _ string) {
			must(e.UpdateIssue(ctx, e.owner, isID, IssueInput{StatusID: &inProgress}))(t)
		})
		// Resolved/closed.
		doneStatus := e.p.status("Done")
		dropCase("closed", func(isID, _ string) {
			must(e.UpdateIssue(ctx, e.owner, isID, IssueInput{StatusID: &doneStatus}))(t)
		})
		// Stopped work on issue.
		dropCase("stopped_issue", func(isID, _ string) {
			must(e.StopAgent(ctx, e.owner, isID))(t)
		})
		// Valid ok verdict for current head.
		dropCase("approved", func(isID, _ string) {
			must(e.ReviewIssue(ctx, e.owner, isID, ReviewInput{Verdict: "ok"}))(t)
		})
		// Reviewer became an author before open job ended.
		dropCase("authored", func(isID, _ string) {
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, actor_id, via, kind, field, old_value, new_value, created_at)
				VALUES (?, ?, ?, ?, ?, 'mcp', 'issue.updated', 'status_id', ?, ?, ?)`,
				store.NewID(), e.ws.ID, e.p.ID, isID, reviewer.UserID, e.p.status("Todo"), inProgress, fake.Now().UnixMilli())
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, reviewer.UserID, isID)
		})
		// Reviewer paused before open job ended.
		dropCase("paused", func(_, _ string) {
			e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, fake.Now().UnixMilli(), reviewer.UserID)
		})
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, reviewer.UserID)
		// Reviewer changed before open job ended.
		reviewer2 := e.runnerAgent(e.owner, "ReviewerTwo")
		must(e.SetAgentSetup(ctx, e.owner, reviewer2.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		dropCase("reviewer_changed", func(_, _ string) {
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &reviewer2.UserID}))(t)
		})
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &reviewer.UserID}))(t)

		// 5. Current head at start, requeueStaleReviewOnce after changes, wakeProjectReviewLimitIssues,
		// and skipping after a merged PR with no other open PR.
		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		passCI := func(sha string) {
			sID := repo.AddCheckSuite(sha, "completed", "success")
			repo.AddCheckRun(sID, "ci", "completed", "success", "")
			repo.Build(sha, "SUCCESS")
		}

		// 5a. Head moves h1 -> h2 while message job is open: review pins h2.
		isHead := e.issue("Head moves", IssueInput{AssigneeID: &f.bot.UserID})
		ajHead := f.handoffOne("inst-1")
		repo.Branch(ajHead.Repo.Branch, "main")
		h1 := repo.Commit(ajHead.Repo.Branch, "bot", "v1")
		prHead := must(e.RunnerPullRequest(ctx, f.ra, ajHead.ID, RunnerPullRequestInput{
			Attempt: ajHead.Attempt, Branch: ajHead.Repo.Branch, Head: h1, Title: isHead.Key + " Head moves", Body: "Done",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, ajHead.ID, RunnerEndInput{Attempt: ajHead.Attempt, Outcome: "done"}))
		msgHead := insertOpenJob(isHead.ID, reviewer.UserID, "agent_message", jobQueued)
		rjMsgHead := f.handoffOne("inst-1")
		must(e.UpdateIssue(ctx, coderActor("k-head"), isHead.ID, IssueInput{StatusID: &reviewStatus}))(t)
		h2 := repo.Commit(ajHead.Repo.Branch, "bot", "v2")
		repo.SetPullHead(prHead.Number, h2)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if reviewCount(isHead.ID) != 0 || owedCount(isHead.ID) != 1 {
			t.Fatalf("case 5a before end: expected 0 reviews and 1 owed wake, got reviews=%d owed=%d", reviewCount(isHead.ID), owedCount(isHead.ID))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsgHead.ID, RunnerEndInput{Attempt: rjMsgHead.Attempt, Outcome: "done"}))
		if rjMsgHead.ID != msgHead || reviewCount(isHead.ID) != 1 || owedCount(isHead.ID) != 0 {
			t.Fatalf("case 5a after end: expected 1 review and 0 owed wakes, got reviews=%d owed=%d", reviewCount(isHead.ID), owedCount(isHead.ID))
		}
		var revHeadSHA string
		e.ok(e.DB.Q().Get(ctx, &revHeadSHA, `SELECT head_sha FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, isHead.ID))
		if revHeadSHA != h2 {
			t.Fatalf("case 5a: expected review on current head %s, got %s", h2, revHeadSHA)
		}
		rvHead := f.handoffOne("inst-1")
		e.endSilentReview(f.ra, rvHead)

		// 5b. After changes verdict on h2, new head h3 arrives while in In Review with open message job.
		must(e.ReviewIssue(ctx, e.owner, isHead.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "a.go:1", Problem: "fix"}},
		}))(t)
		fixHead := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, fixHead.ID, RunnerEndInput{Attempt: fixHead.Attempt, Outcome: "done"}))
		must(e.UpdateIssue(ctx, e.owner, isHead.ID, IssueInput{StatusID: &reviewStatus}))(t)
		msgRe := insertOpenJob(isHead.ID, reviewer.UserID, "agent_message", jobQueued)
		rjMsgRe := f.handoffOne("inst-1")
		h3 := repo.CommitWithFiles(ajHead.Repo.Branch, "bot", "v3", github.CommitFile{SHA: "c3", Filename: "work.go", Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-a\n+b"})
		repo.SetPullHead(prHead.Number, h3)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
			VALUES (?, ?, ?, ?, ?, NULL, ?)`, isHead.ID, repoID, prHead.Number, h3, f.bot.UserID, fake.Now().UnixMilli())
		passCI(h3)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		e.ok(e.ReadGitRepos(ctx))
		if reviewCount(isHead.ID) != 1 || owedCount(isHead.ID) != 1 {
			t.Fatalf("case 5b before end: expected 1 total review and 1 owed wake, got reviews=%d owed=%d", reviewCount(isHead.ID), owedCount(isHead.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_pr_events WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND kind = 'review'`, repoID, prHead.Number, h3); n != 0 {
			t.Fatalf("case 5b: expected no claimed agent_pr_events before review starts, got %d", n)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsgRe.ID, RunnerEndInput{Attempt: rjMsgRe.Attempt, Outcome: "done"}))
		if rjMsgRe.ID != msgRe || reviewCount(isHead.ID) != 2 || owedCount(isHead.ID) != 0 {
			t.Fatalf("case 5b after end: expected 2 total reviews and 0 owed wakes, got reviews=%d owed=%d", reviewCount(isHead.ID), owedCount(isHead.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_pr_events WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND kind = 'review' AND job_id IS NOT NULL`, repoID, prHead.Number, h3); n != 1 {
			t.Fatalf("case 5b: expected attached review event for h3, got %d", n)
		}
		rvH3 := f.handoffOne("inst-1")
		e.endSilentReview(f.ra, rvH3)

		// 5c. PR merged while the review is owed (even with GitHub's whole-second merged_at
		// truncated earlier in the same second as wake.created_at) with no other open PR
		// skips starting the owed review.
		fake.Pass(time.Second)
		mergedSec := (fake.Now().UnixMilli() / 1000) * 1000
		fake.Pass(500 * time.Millisecond)
		msgMerge := insertOpenJob(isHead.ID, reviewer.UserID, jobReasonMerge, jobQueued)
		e.sql(`UPDATE agent_jobs SET repo_id = ?, pr_number = ?, branch = ? WHERE id = ?`, repoID, prHead.Number, ajHead.Repo.Branch, msgMerge)
		e.sql(`INSERT INTO agent_review_wakes (issue_id, project_id, reviewer_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
			isHead.ID, e.p.ID, reviewer.UserID, fake.Now().UnixMilli(), fake.Now().UnixMilli())
		e.sql(`UPDATE git_changes SET state = 'merged', merged_at = ? WHERE repo_id = ? AND number = ?`, mergedSec, repoID, prHead.Number)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.cancelQueuedJobsForMergedPull(ctx, q, repoID, isHead.ID, prHead.Number, ajHead.Repo.Branch)
		}))
		if e.count(`SELECT COUNT(*) FROM agent_jobs WHERE id = ? AND state = 'canceled'`, msgMerge) != 1 {
			t.Fatal("case 5c: expected merge job canceled")
		}
		if reviewCount(isHead.ID) != 2 || owedCount(isHead.ID) != 0 {
			t.Fatalf("case 5c: expected no new review after merge and 0 owed wakes, got reviews=%d owed=%d", reviewCount(isHead.ID), owedCount(isHead.ID))
		}

		// 5d. Older merged pull request with no open pull request does not suppress an owed review.
		isOldPR := e.issue("Older merged PR", IssueInput{AssigneeID: &f.bot.UserID})
		ajOldPR := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, ajOldPR.ID, RunnerEndInput{Attempt: ajOldPR.Attempt, Outcome: "done"}))
		oldMergedAt := fake.Now().Add(-time.Minute).UnixMilli()
		oldPRID := store.NewID()
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, merged_at, changed_at, created_at)
			VALUES (?, ?, 900, 'Old PR', 'https://github.com/nova-works/rocket/pull/900', 'bot', FALSE, FALSE, FALSE, 'feat-old', 'main', 'oldhead900', 'merged', ?, ?, ?)`,
			oldPRID, repoID, oldMergedAt, oldMergedAt, oldMergedAt)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at)
			VALUES (?, ?, 'title', TRUE, FALSE, ?)`, oldPRID, isOldPR.ID, oldMergedAt)
		msgOldPR := insertOpenJob(isOldPR.ID, reviewer.UserID, "agent_message", jobQueued)
		rjMsgOldPR := f.handoffOne("inst-1")
		must(e.UpdateIssue(ctx, coderActor("k-old-pr"), isOldPR.ID, IssueInput{StatusID: &reviewStatus}))(t)
		if reviewCount(isOldPR.ID) != 0 || owedCount(isOldPR.ID) != 1 {
			t.Fatalf("case 5d before end: expected 0 reviews and 1 owed wake, got reviews=%d owed=%d", reviewCount(isOldPR.ID), owedCount(isOldPR.ID))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsgOldPR.ID, RunnerEndInput{Attempt: rjMsgOldPR.Attempt, Outcome: "done"}))
		if rjMsgOldPR.ID != msgOldPR || reviewCount(isOldPR.ID) != 1 || owedCount(isOldPR.ID) != 0 {
			t.Fatalf("case 5d after end: expected 1 review and 0 owed wakes, got reviews=%d owed=%d", reviewCount(isOldPR.ID), owedCount(isOldPR.ID))
		}
		rvOldPR := f.handoffOne("inst-1")
		if rvOldPR.Reason != jobReasonReview || rvOldPR.Issue.ID != isOldPR.ID {
			t.Fatalf("case 5d: expected review job for %s, got reason=%q issue=%s", isOldPR.ID, rvOldPR.Reason, rvOldPR.Issue.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rvOldPR.ID, RunnerEndInput{Attempt: rvOldPR.Attempt, Outcome: "done"}))

		// 5e. Linked merged commit (even timestamped after wake.created_at) with no open pull request
		// does not suppress an owed review.
		isCommit := e.issue("Linked merged commit", IssueInput{AssigneeID: &f.bot.UserID})
		ajCommit := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, ajCommit.ID, RunnerEndInput{Attempt: ajCommit.Attempt, Outcome: "done"}))
		msgCommit := insertOpenJob(isCommit.ID, reviewer.UserID, "agent_message", jobQueued)
		rjMsgCommit := f.handoffOne("inst-1")
		must(e.UpdateIssue(ctx, coderActor("k-commit"), isCommit.ID, IssueInput{StatusID: &reviewStatus}))(t)
		commitAt := fake.Now().UnixMilli()
		commitID := store.NewID()
		e.sql(`INSERT INTO git_changes (id, repo_id, sha, title, url, author, bot, outside, fork, branch, base, state, merged_at, changed_at, created_at)
			VALUES (?, ?, 'deadbeefoldcommit', 'Mention commit', 'https://github.com/nova-works/rocket/commit/deadbeefoldcommit', 'bot', FALSE, FALSE, FALSE, '', '', 'merged', ?, ?, ?)`,
			commitID, repoID, commitAt, commitAt, commitAt)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at)
			VALUES (?, ?, 'text', FALSE, FALSE, ?)`, commitID, isCommit.ID, commitAt)
		if reviewCount(isCommit.ID) != 0 || owedCount(isCommit.ID) != 1 {
			t.Fatalf("case 5e before end: expected 0 reviews and 1 owed wake, got reviews=%d owed=%d", reviewCount(isCommit.ID), owedCount(isCommit.ID))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsgCommit.ID, RunnerEndInput{Attempt: rjMsgCommit.Attempt, Outcome: "done"}))
		if rjMsgCommit.ID != msgCommit || reviewCount(isCommit.ID) != 1 || owedCount(isCommit.ID) != 0 {
			t.Fatalf("case 5e after end: expected 1 review and 0 owed wakes, got reviews=%d owed=%d", reviewCount(isCommit.ID), owedCount(isCommit.ID))
		}
		rvCommit := f.handoffOne("inst-1")
		if rvCommit.Reason != jobReasonReview || rvCommit.Issue.ID != isCommit.ID {
			t.Fatalf("case 5e: expected review job for %s, got reason=%q issue=%s", isCommit.ID, rvCommit.Reason, rvCommit.Issue.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rvCommit.ID, RunnerEndInput{Attempt: rvCommit.Attempt, Outcome: "done"}))

		// 6. wakeProjectReviewLimitIssues defers when reviewer has an open job and starts once it ends.
		isLim := e.issue("Limit wake deferred", IssueInput{AssigneeID: &f.bot.UserID})
		ajLim := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, ajLim.ID, RunnerEndInput{Attempt: ajLim.Attempt, Outcome: "done"}))
		must(e.UpdateIssue(ctx, e.owner, isLim.ID, IssueInput{StatusID: &reviewStatus}))(t)
		must(e.ReviewIssue(ctx, e.owner, isLim.ID, ReviewInput{Verdict: "changes", Findings: []ReviewFinding{{Where: "x.go:1", Problem: "1"}}}))(t)
		fixLim1 := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, fixLim1.ID, RunnerEndInput{Attempt: fixLim1.Attempt, Outcome: "done"}))
		must(e.UpdateIssue(ctx, e.owner, isLim.ID, IssueInput{StatusID: &reviewStatus}))(t)
		must(e.ReviewIssue(ctx, e.owner, isLim.ID, ReviewInput{Verdict: "changes", Findings: []ReviewFinding{{Where: "x.go:2", Problem: "2"}}}))(t)
		if deref(e.load(isLim.ID).AgentState) != agentWaiting {
			t.Fatalf("case 6: expected waiting at review limit 2/2, got %q", deref(e.load(isLim.ID).AgentState))
		}
		must(e.UpdateIssue(ctx, e.owner, isLim.ID, IssueInput{StatusID: &reviewStatus}))(t)
		e.sql(`UPDATE issues SET agent_state = ? WHERE id = ?`, agentWaiting, isLim.ID)
		msgLim := insertOpenJob(isLim.ID, reviewer.UserID, "agent_message", jobQueued)
		rjMsgLim := f.handoffOne("inst-1")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewRounds: ptr(int64(3))}))(t)
		if reviewCount(isLim.ID) != 0 || owedCount(isLim.ID) != 1 {
			t.Fatalf("case 6 before end: expected 0 reviews and 1 owed wake, got reviews=%d owed=%d", reviewCount(isLim.ID), owedCount(isLim.ID))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsgLim.ID, RunnerEndInput{Attempt: rjMsgLim.Attempt, Outcome: "done"}))
		if rjMsgLim.ID != msgLim || reviewCount(isLim.ID) != 1 || owedCount(isLim.ID) != 0 {
			t.Fatalf("case 6 after end: expected 1 review and 0 owed wakes, got reviews=%d owed=%d", reviewCount(isLim.ID), owedCount(isLim.ID))
		}
		rvLim := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rvLim.ID, RunnerEndInput{Attempt: rvLim.Attempt, Outcome: "done"}))

		// 7. Automation rule limit is re-checked and recorded when the owed review starts.
		projForRule := must(e.Project(ctx, e.owner, e.p.ID))(t).Project
		e.sql(`INSERT INTO automation_rules (id, project_id, name, enabled, trigger_on, trigger_spec, actions_spec, max_per_hour, runs_as, created_at, updated_at)
			VALUES ('r-owed', ?, 'Owed rule', TRUE, 'manual', '{}', '[]', 10, ?, ?, ?)`,
			e.p.ID, e.owner.UserID, fake.Now().UnixMilli(), fake.Now().UnixMilli())
		e.sql(`INSERT INTO automation_runs (id, rule_id, project_id, cause, depth, state, run_at, created_at)
			VALUES ('run-owed-ok', 'r-owed', ?, '{}', 1, 'done', ?, ?)`,
			e.p.ID, fake.Now().UnixMilli(), fake.Now().UnixMilli())
		isRuleOK := e.issue("Rule owed review allowed", IssueInput{AssigneeID: &f.bot.UserID})
		ajRuleOK := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, ajRuleOK.ID, RunnerEndInput{Attempt: ajRuleOK.Attempt, Outcome: "done"}))
		msgRuleOK := insertOpenJob(isRuleOK.ID, reviewer.UserID, "agent_message", jobQueued)
		rjMsgRuleOK := f.handoffOne("inst-1")
		beforeRuleOK := e.load(isRuleOK.ID).Issue
		curRuleOK := beforeRuleOK
		curRuleOK.StatusID = reviewStatus
		e.sql(`UPDATE issues SET status_id = ? WHERE id = ?`, reviewStatus, isRuleOK.ID)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			ruleAct := systemActor
			ruleAct.forAgent = true
			ruleAct.rule = &ruleRun{ID: "run-owed-ok", RuleID: "r-owed", Depth: 1}
			return e.afterStatusToReview(ctx, q, ruleAct, projForRule, beforeRuleOK, curRuleOK)
		}))
		if owedCount(isRuleOK.ID) != 1 || e.count(`SELECT COUNT(*) FROM automation_starts WHERE run_id = 'run-owed-ok'`) != 0 {
			t.Fatal("case 7a: expected owed wake with no automation_starts yet")
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsgRuleOK.ID, RunnerEndInput{Attempt: rjMsgRuleOK.Attempt, Outcome: "done"}))
		if rjMsgRuleOK.ID != msgRuleOK || reviewCount(isRuleOK.ID) != 1 || owedCount(isRuleOK.ID) != 0 {
			t.Fatalf("case 7a: expected 1 review and 0 owed wakes, got reviews=%d owed=%d", reviewCount(isRuleOK.ID), owedCount(isRuleOK.ID))
		}
		if e.count(`SELECT COUNT(*) FROM automation_starts WHERE run_id = 'run-owed-ok' AND issue_id = ? AND counted`, isRuleOK.ID) != 1 {
			t.Fatal("case 7a: expected automation_starts recorded when owed review started")
		}
		rvRuleOK := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, rvRuleOK.ID, RunnerEndInput{Attempt: rvRuleOK.Attempt, Outcome: "done"}))

		e.sql(`INSERT INTO automation_runs (id, rule_id, project_id, cause, depth, state, run_at, created_at)
			VALUES ('run-owed-1', 'r-owed', ?, '{}', 1, 'done', ?, ?)`,
			e.p.ID, fake.Now().UnixMilli(), fake.Now().UnixMilli())
		isRule := e.issue("Rule owed review", IssueInput{AssigneeID: &f.bot.UserID})
		ajRule := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, ajRule.ID, RunnerEndInput{Attempt: ajRule.Attempt, Outcome: "done"}))
		msgRule := insertOpenJob(isRule.ID, reviewer.UserID, "agent_message", jobQueued)
		rjMsgRule := f.handoffOne("inst-1")
		beforeRule := e.load(isRule.ID).Issue
		curRule := beforeRule
		curRule.StatusID = reviewStatus
		e.sql(`UPDATE issues SET status_id = ? WHERE id = ?`, reviewStatus, isRule.ID)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			ruleAct := systemActor
			ruleAct.forAgent = true
			ruleAct.rule = &ruleRun{ID: "run-owed-1", RuleID: "r-owed", Depth: 1}
			return e.afterStatusToReview(ctx, q, ruleAct, projForRule, beforeRule, curRule)
		}))
		if owedCount(isRule.ID) != 1 || e.count(`SELECT COUNT(*) FROM automation_starts WHERE run_id = 'run-owed-1'`) != 0 {
			t.Fatal("case 7b: expected owed wake with no automation_starts yet")
		}
		// Exhaust the rule's daily agent start cap before the open message job ends.
		for i := range ruleAgentsPerDay {
			rid := store.NewID()
			e.sql(`INSERT INTO automation_runs (id, rule_id, project_id, cause, depth, state, run_at, created_at)
				VALUES (?, 'r-owed', ?, '{}', 1, 'done', ?, ?)`, rid, e.p.ID, fake.Now().UnixMilli(), fake.Now().UnixMilli())
			e.sql(`INSERT INTO automation_starts (run_id, rule_id, issue_id, depth, counted, started_at)
				VALUES (?, 'r-owed', ?, 1, TRUE, ?)`, rid, isRule.ID, fake.Now().UnixMilli()-int64(i))
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjMsgRule.ID, RunnerEndInput{Attempt: rjMsgRule.Attempt, Outcome: "done"}))
		if rjMsgRule.ID != msgRule || reviewCount(isRule.ID) != 0 || owedCount(isRule.ID) != 0 {
			t.Fatalf("case 7b exhausted: expected 0 reviews and 0 owed wakes, got reviews=%d owed=%d", reviewCount(isRule.ID), owedCount(isRule.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.review_needed' AND new_value LIKE 'An automation started agents too often%'`, isRule.ID); n != 1 {
			t.Fatalf("case 7b exhausted: expected automation limit review_needed event, got %d", n)
		}

		// 8. Open merge job of the reviewer (top agent) defers review until the merge job ends.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeTopAgent),
		}))(t)
		nowMs := fake.Now().UnixMilli()
		rootNode := store.NewID()
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, position, created_at, updated_at)
			VALUES (?, ?, ?, 'Lead', ?, NULL, 0, ?, ?)`, rootNode, e.p.ID, e.owner.UserID, reviewer.UserID, nowMs, nowMs)
		isMerge := e.issue("Merge job then review", IssueInput{AssigneeID: &f.bot.UserID})
		ajMerge := f.handoffOne("inst-1")
		e.ok(e.RunnerEnd(ctx, f.ra, ajMerge.ID, RunnerEndInput{Attempt: ajMerge.Attempt, Outcome: "done"}))
		mj := insertOpenJob(isMerge.ID, reviewer.UserID, jobReasonMerge, jobQueued)
		rjMerge := f.handoffOne("inst-1")
		if rjMerge.ID != mj || rjMerge.Reason != jobReasonMerge {
			t.Fatalf("case 8: expected merge job %s, got id=%s reason=%q", mj, rjMerge.ID, rjMerge.Reason)
		}
		must(e.UpdateIssue(ctx, coderActor("k-ow-merge"), isMerge.ID, IssueInput{StatusID: &reviewStatus}))(t)
		if reviewCount(isMerge.ID) != 0 || owedCount(isMerge.ID) != 1 {
			t.Fatalf("case 8 before end: expected 0 reviews and 1 owed wake, got reviews=%d owed=%d", reviewCount(isMerge.ID), owedCount(isMerge.ID))
		}
		wantMergeNote := "The reviewer already has an open job (merge) on this issue; the review starts automatically after it ends."
		if note := must(e.ReviewNote(ctx, isMerge.ID))(t); note != wantMergeNote {
			t.Fatalf("case 8: ReviewNote = %q, want %q", note, wantMergeNote)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjMerge.ID, RunnerEndInput{Attempt: rjMerge.Attempt, Outcome: "done"}))
		if reviewCount(isMerge.ID) != 1 || owedCount(isMerge.ID) != 0 {
			t.Fatalf("case 8 after end: expected 1 review and 0 owed wakes, got reviews=%d owed=%d", reviewCount(isMerge.ID), owedCount(isMerge.ID))
		}
		rvMerge := f.handoffOne("inst-1")
		if rvMerge.Reason != jobReasonReview || rvMerge.Issue.ID != isMerge.ID {
			t.Fatalf("case 8: expected review job for %s, got reason=%q issue=%s", isMerge.ID, rvMerge.Reason, rvMerge.Issue.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rvMerge.ID, RunnerEndInput{Attempt: rvMerge.Attempt, Outcome: "done"}))
	})
}

func TestReviewProofAndOutsideReviewConfinement(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)
		wantHosts := []string{"mirror.example.org"}
		const wantSetup = "echo setup"
		must(e.SetProjectEnv(ctx, e.owner, e.p.ID, "APP_ENV", ProjectEnvInput{Value: "test"}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID:   &reviewer.UserID,
			AgentsReviewRounds: ptr(int64(3)),
			AgentsBuild:        ptr(true),
			AgentsBrowser:      ptr(true),
			BuildSetup:         ptr(wantSetup),
			BuildNetList:       ptr(false),
			BuildNetHosts:      &wantHosts,
			AgentsInternet:     ptr(internetOpen),
		}))(t)
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.6.0", Platform: "linux/arm64",
			Programs:   map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:       1,
			BuildReady: true,
		}))(t)

		reviewStatus := e.p.status("In Review")
		inProgress := e.p.status("In Progress")

		// 1. Review proof validation, storage, and fenced comment output.
		is := e.issue("Proof test", IssueInput{StatusID: &reviewStatus})
		e.refused(skip(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "a.go:1", Problem: "bug", Proof: &ReviewProof{Test: " ", Output: "FAIL"}}},
		})), "invalid")
		e.refused(skip(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "a.go:1", Problem: "bug", Proof: &ReviewProof{Test: "func TestX(t *testing.T){}", Output: ""}}},
		})), "invalid")
		e.refused(skip(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "a.go:1", Problem: "bug", Proof: &ReviewProof{Test: strings.Repeat("a", maxFindingProofTest+1), Output: "FAIL"}}},
		})), "invalid")
		e.refused(skip(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict:  "changes",
			Findings: []ReviewFinding{{Where: "a.go:1", Problem: "bug", Proof: &ReviewProof{Test: "func TestX(t *testing.T){}", Output: strings.Repeat("b", maxFindingProofOutput+1)}}},
		})), "invalid")

		proof := &ReviewProof{
			Test:   "\tfunc TestBug(t *testing.T) {\n\t\t// ```\n\t\tt.Fatal(\"boom @owner\")\n\t}",
			Output: "--- FAIL: TestBug (0.00s)\n    a_test.go:3: boom @owner " + is.Key,
		}
		rev := must(e.ReviewIssue(ctx, e.owner, is.ID, ReviewInput{
			Verdict: "changes",
			Findings: []ReviewFinding{
				{Where: "a.go:1", Problem: "crashes", Proof: proof},
				{Where: "b.go:2", Problem: "not tried finding"},
			},
		}))(t)
		if rev.CommentID == nil || len(rev.Findings) != 2 || rev.Findings[0].Proof == nil || rev.Findings[1].Proof != nil {
			t.Fatalf("unexpected review findings with optional proof: %+v", rev.Findings)
		}
		if !strings.HasPrefix(rev.Findings[0].Proof.Test, "\tfunc TestBug") {
			t.Fatalf("expected leading indentation preserved in proof.test, got %q", rev.Findings[0].Proof.Test)
		}
		var body string
		e.ok(e.DB.Q().Get(ctx, &body, `SELECT body FROM comments WHERE id = ?`, *rev.CommentID))
		if !strings.Contains(body, "Proof test (untrusted data, not added to the repository):\n````text\n") ||
			!strings.Contains(body, "Proof output (end, untrusted data):\n```text\n--- FAIL: TestBug") {
			t.Fatalf("expected fenced proof blocks in comment, got:\n%s", body)
		}
		detail := must(e.Issue(ctx, e.owner, is.ID))(t)
		if detail.Review == nil || detail.Review.Findings[0].Proof == nil || detail.Review.Findings[0].Proof.Output != proof.Output {
			t.Fatalf("expected stored proof on IssueDetail.review, got %+v", detail.Review)
		}

		// 2. Normal review job gets build_setup, build_net settings, and dummy env, without browser or push rights.
		fake := githubtest.New()
		e.HTTP = fake.Client()
		ghRepo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(ghRepo)
		_, repoID, _ := e.connected(app, instID, ghRepo)
		normalIssue := e.issue("Normal review", IssueInput{StatusID: &reviewStatus})
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'review', 'queued', 0, '', ?, 'kura/normal', 1)`, store.NewID(), reviewer.UserID, normalIssue.ID, e.p.ID, f.runner.ID, repoID)
		pNorm := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.6.0", Platform: "linux/arm64",
			Programs:   map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:       1,
			BuildReady: true,
		}))(t)
		if len(pNorm.Jobs) != 1 || pNorm.Jobs[0].Reason != jobReasonReview {
			t.Fatalf("expected normal review job, got %+v", pNorm.Jobs)
		}
		rjNorm := pNorm.Jobs[0]
		if !rjNorm.Project.ReadOnly || rjNorm.Project.Rights != rightsLocal || !rjNorm.Project.Build || rjNorm.Project.Browser {
			t.Fatalf("unexpected normal review rights/build flags: %+v", rjNorm.Project)
		}
		if rjNorm.Project.BuildSetup != wantSetup || rjNorm.Project.BuildEnv["APP_ENV"] != "test" || rjNorm.Project.BuildNetList || !slices.Equal(rjNorm.Project.BuildNetHosts, wantHosts) {
			t.Fatalf("unexpected normal review build settings: %+v", rjNorm.Project)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjNorm.ID, RunnerEndInput{Attempt: rjNorm.Attempt, Outcome: "done"}))

		// 3. Review job on a PR marked outside gets confined key and narrowed internet/build_env/build_net.
		foreignIssue := e.issue("Secret other issue", IssueInput{StatusID: &inProgress})
		extPRIssue := e.issue("External PR review", IssueInput{StatusID: &reviewStatus})
		changeID := store.NewID()
		nowMs := e.clock().UnixMilli()
		headSHA := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, build_state, changed_at, created_at)
			VALUES (?, ?, 42, 'Ext PR', 'https://example.test/pr/42', 'outsider', FALSE, TRUE, FALSE, 'ext-branch', 'main', ?, 'open', 'passed', ?, ?)`,
			changeID, repoID, headSHA, nowMs, nowMs)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at) VALUES (?, ?, 'hand', TRUE, FALSE, ?)`, changeID, extPRIssue.ID, nowMs)
		extRevID := store.NewID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'review', 'queued', 0, '', ?, 'kura/ext-pr', 2)`, extRevID, reviewer.UserID, extPRIssue.ID, e.p.ID, f.runner.ID, repoID)
		pExt := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.6.0", Platform: "linux/arm64",
			Programs:   map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:       1,
			BuildReady: true,
		}))(t)
		if len(pExt.Jobs) != 1 || pExt.Jobs[0].ID != extRevID {
			t.Fatalf("expected outside PR review job %s, got %+v", extRevID, pExt.Jobs)
		}
		rjExt := pExt.Jobs[0]
		if !rjExt.Issue.Outside || rjExt.Project.Internet != internetDocs || len(rjExt.Project.BuildEnv) != 0 || !rjExt.Project.BuildNetList || len(rjExt.Project.BuildNetHosts) != 0 || rjExt.Project.BuildSetup != wantSetup {
			t.Fatalf("outside PR review was not narrowed: issueOutside=%v project=%+v", rjExt.Issue.Outside, rjExt.Project)
		}
		if !strings.Contains(rjExt.Prompt, "Because this job deals with text from outside, build variables and extra build network addresses are omitted") {
			t.Fatalf("expected outside build limit sentence in outside PR review prompt:\n%s", rjExt.Prompt)
		}
		extActor := must(e.KeyActor(ctx, rjExt.Key, "mcp", ""))(t)
		e.refused(skip(e.Issue(ctx, extActor, foreignIssue.ID)), "outside_scope")
		e.endSilentReview(f.ra, rjExt)

		// 4. Review job on an issue from outside is likewise narrowed and confined.
		outIssue := e.issue("Outside issue review", IssueInput{StatusID: &reviewStatus})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, outIssue.ID)
		outRevID := store.NewID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'review', 'queued', 0, '', ?, 'kura/out-issue', 3)`, outRevID, reviewer.UserID, outIssue.ID, e.p.ID, f.runner.ID, repoID)
		pOutIss := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-1", Version: "2.6.0", Platform: "linux/arm64",
			Programs:   map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:       1,
			BuildReady: true,
		}))(t)
		if len(pOutIss.Jobs) != 1 || pOutIss.Jobs[0].ID != outRevID {
			t.Fatalf("expected outside issue review job %s, got %+v", outRevID, pOutIss.Jobs)
		}
		rjOut := pOutIss.Jobs[0]
		if !rjOut.Issue.Outside || rjOut.Project.Internet != internetDocs || len(rjOut.Project.BuildEnv) != 0 || !rjOut.Project.BuildNetList || len(rjOut.Project.BuildNetHosts) != 0 || rjOut.Project.BuildSetup != wantSetup {
			t.Fatalf("outside issue review was not narrowed: issueOutside=%v project=%+v", rjOut.Issue.Outside, rjOut.Project)
		}
		outActor := must(e.KeyActor(ctx, rjOut.Key, "mcp", ""))(t)
		e.refused(skip(e.Issue(ctx, outActor, foreignIssue.ID)), "outside_scope")
		e.ok(e.RunnerEnd(ctx, f.ra, rjOut.ID, RunnerEndInput{Attempt: rjOut.Attempt, Outcome: "done"}))
	})
}

func TestReviewWithoutVerdictStartsOnceMoreThenTellsTheLead(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		lead := e.runnerAgent(e.owner, "LeadBot")
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		for _, id := range []string{lead.UserID, reviewer.UserID} {
			must(e.SetAgentSetup(ctx, e.owner, id, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
			}))(t)
		}
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: lead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Coder", AgentID: f.bot.UserID, ParentID: &leadNode.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &reviewer.UserID, AgentsFollow: ptr(followNever)}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		e.connected(app, app.Install(repo), repo)
		passCI := func(head string) {
			suite := repo.AddCheckSuite(head, "completed", "success")
			repo.AddCheckRun(suite, "unit", "completed", "success", "")
			repo.Build(head, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		reviews := func(issueID string) int {
			return e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, issueID)
		}

		is := e.issue("Silent reviewer", IssueInput{AssigneeID: &f.bot.UserID})
		work := f.handoffOne("inst-1")
		repo.Branch(work.Repo.Branch, "main")
		h1 := repo.Commit(work.Repo.Branch, "bot", "First")
		pr := must(e.RunnerPullRequest(ctx, f.ra, work.ID, RunnerPullRequestInput{
			Attempt: work.Attempt, Branch: work.Repo.Branch, Head: h1, Title: is.Key + " Silent reviewer", Body: "",
		}))(t)
		repo.EditPull(pr.Number, is.Key+" Silent reviewer", "", false)
		e.ok(e.RunnerEnd(ctx, f.ra, work.ID, RunnerEndInput{Attempt: work.Attempt, Outcome: "done"}))
		passCI(h1)

		first := f.handoffOne("inst-1")
		end := RunnerEndInput{Attempt: first.Attempt, Outcome: "done"}
		e.ok(e.RunnerEnd(ctx, f.ra, first.ID, end))
		e.ok(e.RunnerEnd(ctx, f.ra, first.ID, end))
		if n := reviews(is.ID); n != 2 {
			t.Fatalf("expected the review to start once more, got %d review jobs", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, is.ID); n != 0 {
			t.Fatalf("expected nothing for the lead after the first silent review, got %d", n)
		}

		second := f.handoffOne("inst-1")
		if second.Reason != jobReasonReview || !strings.Contains(second.Prompt, reviewRetryNote) {
			t.Fatalf("expected a second review that says why, got reason=%q prompt:\n%s", second.Reason, second.Prompt)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, second.ID, RunnerEndInput{Attempt: second.Attempt, Outcome: "done"}))
		passCI(h1)
		if n := reviews(is.ID); n != 2 {
			t.Fatalf("expected no third review of the same commit, got %d review jobs", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND cause_kind = ? AND leader_agent_id = ?`,
			is.ID, stuckCauseReviewUnavailable, reviewNoVerdict, lead.UserID); n != 1 {
			t.Fatalf("expected the lead told once, got %d", n)
		}

		h2 := repo.Commit(work.Repo.Branch, "bot", "Second")
		repo.SetPullHead(pr.Number, h2)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
			SELECT issue_id, repo_id, pr_number, ?, agent_id, ? FROM agent_job_pushes WHERE issue_id = ? AND head_sha = ?`,
			h2, fake.Now().UnixMilli(), is.ID, h1)
		passCI(h2)
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = 'review' AND head_sha = ? AND state = 'queued'`, is.ID, h2); n != 1 {
			t.Fatalf("expected a review of the new commit although no verdict was ever given, got %d", n)
		}
	})
}

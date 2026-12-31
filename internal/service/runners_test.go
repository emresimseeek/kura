package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

type runnerFixture struct {
	*env
	now    time.Time
	bot    Actor
	runner Runner
	token  string
	ra     RunnerActor
	// version is what the runner says it is, 2.7.1 when empty.
	version string
}

func (e *env) runnerSetup(name string, worksFor string) *runnerFixture {
	e.t.Helper()
	ctx := e.t.Context()
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	e.clock = func() time.Time { return now }
	f := &runnerFixture{env: e, now: now}
	f.pollTimeout = time.Millisecond
	e.clock = func() time.Time { return f.now }

	bot := e.runnerAgent(e.owner, "RunnerBot")
	f.bot = bot
	code := must(e.CreateRunnerCode(ctx, e.owner))(e.t)
	paired := must(e.PairRunner(ctx, PairRunnerInput{Code: code.Code, Name: name, Platform: "darwin/arm64", Version: "2.7.1"}, "192.0.2.1"))(e.t)
	f.runner, f.token = paired.Runner, paired.Token
	f.ra = must(e.RunnerActor(ctx, f.token, "192.0.2.1"))(e.t)

	must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(true), AgentsRights: ptr(rightsPullRequest), AgentsBuild: ptr(true), AgentsInternet: ptr(internetOpen)}))(e.t)
	must(e.SetAgentSetup(ctx, e.owner, bot.UserID, AgentSetupInput{
		RunnerID: &f.runner.ID, Program: "codex", Model: "gpt-5", Effort: "high",
		Instructions: "Follow repository rules.", WorksFor: worksFor, MaxMinutes: 60,
		GitName: "Runner Bot", GitEmail: "bot@example.com", Enabled: true,
	}))(e.t)
	return f
}

func (f *runnerFixture) poll(instance string, running []RunnerRunningRef, free int) RunnerPollOutput {
	f.t.Helper()
	return must(f.PollRunner(f.t.Context(), f.ra, RunnerPollInput{
		Instance: instance, Version: firstNonEmpty(f.version, "2.7.1"), Platform: "darwin/arm64",
		Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
		Running:  running, Free: free,
	}))(f.t)
}

func (f *runnerFixture) jobID(issueID string) string {
	f.t.Helper()
	jobs := must(f.IssueJobs(f.t.Context(), f.owner, issueID))(f.t)
	if len(jobs) == 0 {
		f.t.Fatalf("no jobs for issue %s", issueID)
	}
	return jobs[0].ID
}

func TestRunnerPairAndManage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		other := e.join("Mia Member", "member")
		code := must(e.CreateRunnerCode(ctx, e.owner))(t)
		if !strings.Contains(code.Command, code.Code) {
			t.Fatalf("command missing code: %q", code.Command)
		}
		// Expired code fails identically to unknown code.
		now = now.Add(11 * time.Minute)
		e.refused(skip(e.PairRunner(ctx, PairRunnerInput{Code: code.Code, Name: "Box"}, "192.0.2.2")), "expired")
		e.refused(skip(e.PairRunner(ctx, PairRunnerInput{Code: "nope", Name: "Box"}, "192.0.2.2")), "expired")

		// Fresh code works once only.
		code2 := must(e.CreateRunnerCode(ctx, e.owner))(t)
		paired := must(e.PairRunner(ctx, PairRunnerInput{Code: code2.Code, Name: "Box", Platform: "linux/amd64", Version: "2.1"}, "192.0.2.3"))(t)
		e.refused(skip(e.PairRunner(ctx, PairRunnerInput{Code: code2.Code, Name: "Box2"}, "192.0.2.3")), "expired")

		// A runner token is refused by KeyActor.
		e.refused(skip(e.KeyActor(ctx, paired.Token, "api", "")), "bad_key")
		// An API key is refused by RunnerActor.
		_, apiToken, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Key"})
		e.ok(err)
		e.refused(skip(e.RunnerActor(ctx, apiToken, "")), "bad_key")

		// Other person cannot see or touch runner.
		if got := must(e.Runners(ctx, other))(t); len(got) != 0 {
			t.Fatalf("other saw %d runners", len(got))
		}
		e.refused(skip(e.UpdateRunner(ctx, other, paired.Runner.ID, RunnerInput{Paused: ptr(true)})), "not_found")
		e.refused(e.DeleteRunner(ctx, other, paired.Runner.ID), "not_found")

		// Owner can update and delete; API keys cannot.
		rk := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		e.refused(skip(e.CreateRunnerCode(ctx, rk)), "session_required")
		e.refused(skip(e.UpdateRunner(ctx, rk, paired.Runner.ID, RunnerInput{Paused: ptr(true)})), "session_required")
		e.refused(e.DeleteRunner(ctx, rk, paired.Runner.ID), "session_required")

		upd := must(e.UpdateRunner(ctx, e.owner, paired.Runner.ID, RunnerInput{Name: ptr("Workbox"), MaxJobs: ptr(int64(4)), Paused: ptr(true)}))(t)
		if upd.Name != "Workbox" || upd.MaxJobs != 4 || upd.PausedAt == nil {
			t.Fatalf("unexpected runner: %+v", upd)
		}
		e.ok(e.DeleteRunner(ctx, e.owner, paired.Runner.ID))
		e.refused(skip(e.RunnerActor(ctx, paired.Token, "")), "bad_key")
	})
}

func TestRunnerJobsWithoutWebhooksAndWorksFor(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		// Ensure zero webhooks exist.
		if n := e.count(`SELECT COUNT(*) FROM webhooks`); n != 0 {
			t.Fatalf("expected no webhooks, got %d", n)
		}
		mia := e.join("Mia Member", "member")
		mgr := e.join("Max Manager", "admin")

		// Member cannot start owner-only agent; issue gets needs_approval and no job is created.
		is1 := e.issue("Member assigned", IssueInput{})
		must(e.UpdateIssue(ctx, mia, is1.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		if got := deref(e.load(is1.ID).AgentState); got != agentNeedsApproval {
			t.Fatalf("expected needs_approval, got %q", got)
		}
		if jobs := must(e.IssueJobs(ctx, e.owner, is1.ID))(t); len(jobs) != 0 {
			t.Fatalf("expected 0 jobs, got %d", len(jobs))
		}
		// Owner approval creates the job.
		must(e.ApproveAgent(ctx, e.owner, is1.ID))(t)
		jobs := must(e.IssueJobs(ctx, e.owner, is1.ID))(t)
		if len(jobs) != 1 || jobs[0].State != jobQueued || jobs[0].Reason != "assigned" {
			t.Fatalf("unexpected jobs after approve: %+v", jobs)
		}

		// Runner is away (never polled): MarkIdleAgents must NOT mark the issue not_started.
		f.now = f.now.Add(2 * time.Hour)
		e.ok(e.MarkIdleAgents(ctx))
		d := e.load(is1.ID)
		if deref(d.AgentState) != agentQueued {
			t.Fatalf("expected queued while runner away, got %q", deref(d.AgentState))
		}
		if d.Job == nil || !d.Job.RunnerAway {
			t.Fatalf("expected issue detail job.runner_away=true, got %+v", d.Job)
		}

		// Unauthorized comment on open job drops input without turning issue into needs_approval.
		must(e.AddComment(ctx, mia, is1.ID, "", "secret injection", ""))(t)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ?`, jobs[0].ID); n != 0 {
			t.Fatalf("unauthorized comment added %d inputs", n)
		}
		if got := deref(e.load(is1.ID).AgentState); got != agentQueued {
			t.Fatalf("unauthorized comment changed state to %q", got)
		}

		// Owner comment adds an input to the open job instead of making a second job.
		must(e.AddComment(ctx, e.owner, is1.ID, "", "owner follow-up note", ""))(t)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = 'comment'`, jobs[0].ID); n != 1 {
			t.Fatalf("expected 1 comment input, got %d", n)
		}

		// Setup works_for=managers allows admin but not member.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForManagers, MaxMinutes: 60, Enabled: true,
		}))(t)
		is2 := e.issue("Manager task", IssueInput{})
		must(e.UpdateIssue(ctx, mgr, is2.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		if n := len(must(e.IssueJobs(ctx, e.owner, is2.ID))(t)); n != 1 {
			t.Fatalf("manager should create job, got %d", n)
		}

		// External comment (git_comments / system) never creates a job or input.
		is3 := e.issue("External test", IssueInput{AssigneeID: &f.bot.UserID})
		j3 := f.jobID(is3.ID)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			ev := issueEvent(e.p.Project, is3.ID, "comment.created").changed("", nil, ptr("c-sys"))
			return e.record(ctx, q, systemActor, ev)
		}))
		// A comment linked in git_comments also never creates an input even with a human actor.
		cm := must(e.AddComment(ctx, e.owner, is3.ID, "", "synced from github", ""))(t)
		e.sql(`DELETE FROM agent_job_inputs WHERE job_id = ?`, j3)
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at) VALUES ('ga1', ?, 'token', 1, 'org', 's', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at) VALUES ('gr1', ?, 'ga1', 1, 'org/repo', 'main', 1, 1)`, e.ws.ID)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled_at, created_at) VALUES ('pr1', ?, 'gr1', 1, 1)`, e.p.ID)
		e.sql(`INSERT INTO git_issues (id, project_repo_id, external_id, number, url, place, issue_id, title, outside, state, changed_at, created_at) VALUES ('gi1', 'pr1', 1, 1, 'https://example.com/i/1', 'taken', ?, 'Ext', TRUE, 'open', 1, 1)`, is3.ID)
		e.sql(`INSERT INTO git_comments (id, git_issue_id, external_id, url, place, comment_id, outside, changed_at, created_at) VALUES ('gc1', 'gi1', 1, 'https://example.com/c/1', 'taken', ?, TRUE, 1, 1)`, cm.ID)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			ev := issueEvent(e.p.Project, is3.ID, "comment.created").changed("", nil, &cm.ID)
			ev.Ref = cm.ID
			return e.record(ctx, q, e.owner, ev)
		}))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ?`, j3); n != 0 {
			t.Fatalf("external event created %d inputs", n)
		}
	})
}

func TestRunnerLostAnswerAndInstanceReplace(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		is := e.issue("Fix login\nnewline", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.AddComment(ctx, e.owner, is.ID, "", "STRANGER_COMMENT_BODY", ""))(t)
		jID := f.jobID(is.ID)

		// Poll 1 hands out job (attempt 1, key K1); suppose answer is lost on the network.
		p1 := f.poll("inst-A", nil, 2)
		if len(p1.Jobs) != 1 || p1.Jobs[0].ID != jID || p1.Jobs[0].Attempt != 1 {
			t.Fatalf("poll 1: %+v", p1.Jobs)
		}
		k1 := p1.Jobs[0].Key
		if p1.Jobs[0].Project.Internet != internetOpen || !p1.Jobs[0].Project.Build || p1.Jobs[0].Project.Rights != rightsPullRequest {
			t.Fatalf("unexpected project flags: %+v", p1.Jobs[0].Project)
		}
		if strings.Contains(p1.Jobs[0].Prompt, "STRANGER_COMMENT_BODY") || strings.Contains(p1.Jobs[0].Prompt, "\nnewline") || !strings.Contains(strings.ToLower(p1.Jobs[0].Prompt), "do not commit") {
			t.Fatalf("unexpected prompt: %q", p1.Jobs[0].Prompt)
		}
		// Hidden key is not listed in APIKeys or AdminAPIKeys.
		for _, key := range must(e.APIKeys(ctx, e.owner, APIKeyQuery{Agents: true, Revoked: true}))(t) {
			if key.Hidden || strings.HasPrefix(key.Name, "Job ") {
				t.Fatalf("hidden job key leaked in APIKeys: %+v", key)
			}
		}
		// Job key has read+write (not delete) limited to project.
		k1Actor := must(e.KeyActor(ctx, k1, "mcp", ""))(t)
		if k1Actor.allows(ScopeDelete) || !k1Actor.Limited || len(k1Actor.Projects) != 1 || k1Actor.Projects[0] != e.p.ID || k1Actor.ownNames {
			t.Fatalf("unexpected job key actor: %+v", k1Actor)
		}

		// Poll 2 from same instance lacks job (lost answer) -> same attempt 1, NEW key K2, K1 revoked!
		p2 := f.poll("inst-A", nil, 2)
		if len(p2.Jobs) != 1 || p2.Jobs[0].ID != jID || p2.Jobs[0].Attempt != 1 {
			t.Fatalf("poll 2 should re-hand same attempt: %+v", p2.Jobs)
		}
		k2 := p2.Jobs[0].Key
		if k2 == k1 {
			t.Fatal("re-handoff reused the same key")
		}
		e.refused(skip(e.KeyActor(ctx, k1, "mcp", "")), "bad_key")
		must(e.KeyActor(ctx, k2, "mcp", ""))(t)

		// Poll 3 names job in running -> confirms it as running and returns undelivered input safely.
		p3 := f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 1)
		if len(p3.Jobs) != 0 || len(p3.Inputs) != 1 || len(p3.Inputs[0].Items) != 1 {
			t.Fatalf("poll 3: %+v", p3)
		}
		if strings.Contains(p3.Inputs[0].Items[0].Text, "STRANGER_COMMENT_BODY") {
			t.Fatalf("input leaked comment body: %q", p3.Inputs[0].Items[0].Text)
		}
		// Store session on inst-A.
		e.ok(e.RunnerSession(ctx, f.ra, jID, RunnerSessionInput{Attempt: 1, Session: "sess-abc"}))

		// New instance B replaces A -> A gets 409 replaced forever; job interrupted once (resume, attempt 2, same session).
		pB := f.poll("inst-B", nil, 2)
		if len(pB.Jobs) != 1 || pB.Jobs[0].ID != jID || pB.Jobs[0].Attempt != 2 || pB.Jobs[0].Reason != "resume" || pB.Jobs[0].Session != "sess-abc" {
			t.Fatalf("instance B should resume job on attempt 2: %+v", pB.Jobs)
		}
		e.refused(skip(e.KeyActor(ctx, k2, "mcp", "")), "bad_key")
		e.refused(skip(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Free: 1})), "replaced")

		// Confirm attempt 2, then interrupt a second time -> waiting.
		f.poll("inst-B", []RunnerRunningRef{{Job: jID, Attempt: 2}}, 1)
		pB2 := f.poll("inst-B", nil, 2)
		if len(pB2.Jobs) != 0 {
			t.Fatalf("second interruption must not re-queue: %+v", pB2.Jobs)
		}
		j := must(e.Job(ctx, e.owner, jID))(t)
		if j.State != jobWaiting {
			t.Fatalf("expected waiting after second interruption, got %s", j.State)
		}
		e.refused(skip(e.KeyActor(ctx, pB.Jobs[0].Key, "mcp", "")), "bad_key")
	})
}

func TestRunnerStopEndLimitAndSteps(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		is := e.issue("Build feature", IssueInput{AssigneeID: &f.bot.UserID})
		jID := f.jobID(is.ID)

		p1 := f.poll("inst-A", nil, 1)
		k1 := p1.Jobs[0].Key
		f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)

		// Steps: 4 KB UTF-8 truncation and duplicate seq idempotency.
		big := strings.Repeat("ğ", 3000) // 6000 bytes
		e.ok(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{
			{Seq: 0, Kind: "text", Title: "Working", Body: big},
			{Seq: 0, Kind: "text", Title: "Duplicate", Body: "ignored"},
		}}))
		steps := must(e.JobSteps(ctx, e.owner, jID, -1))(t)
		if len(steps) != 1 || steps[0].Title != "Working" || len(steps[0].Body) > maxJobStepBodyBytes || !utf8.ValidString(steps[0].Body) {
			t.Fatalf("unexpected steps: len=%d bodyLen=%d valid=%v", len(steps), len(steps[0].Body), utf8.ValidString(steps[0].Body))
		}
		if after0 := must(e.JobSteps(ctx, e.owner, jID, 0))(t); len(after0) != 0 {
			t.Fatalf("expected no steps after seq 0, got %d", len(after0))
		}

		// Limit outcome re-queues with not_before until future time.
		until := f.now.Add(30 * time.Minute).UnixMilli()
		e.ok(e.RunnerEnd(ctx, f.ra, jID, RunnerEndInput{Attempt: 1, Outcome: "limit", Until: &until}))
		// Idempotent repeat.
		e.ok(e.RunnerEnd(ctx, f.ra, jID, RunnerEndInput{Attempt: 1, Outcome: "limit", Until: &until}))
		e.refused(skip(e.KeyActor(ctx, k1, "mcp", "")), "bad_key")
		if pEarly := f.poll("inst-A", nil, 1); len(pEarly.Jobs) != 0 {
			t.Fatalf("limit job handed out before until: %+v", pEarly.Jobs)
		}
		f.now = f.now.Add(31 * time.Minute)
		pLimit := f.poll("inst-A", nil, 1)
		if len(pLimit.Jobs) != 1 || pLimit.Jobs[0].Attempt != 2 || pLimit.Jobs[0].Reason != "limit" {
			t.Fatalf("expected limit retry attempt 2: %+v", pLimit.Jobs)
		}
		f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 2}}, 0)

		// Stop wins before End: End returns 409 stopped and leaves state stopped.
		must(e.StopJob(ctx, e.owner, jID))(t)
		e.refused(skip(e.KeyActor(ctx, pLimit.Jobs[0].Key, "mcp", "")), "bad_key")
		e.refused(e.RunnerEnd(ctx, f.ra, jID, RunnerEndInput{Attempt: 2, Outcome: "done"}), "stopped")
		if got := must(e.Job(ctx, e.owner, jID))(t); got.State != jobStopped {
			t.Fatalf("end overwrote stopped job to %s", got.State)
		}

		// Retry creates a new job; undelivered input on done makes the next job.
		retried := must(e.RetryJob(ctx, e.owner, jID))(t)
		pR := f.poll("inst-A", nil, 1)
		if len(pR.Jobs) != 1 || pR.Jobs[0].ID != retried.ID {
			t.Fatalf("retry job not handed out: %+v", pR.Jobs)
		}
		f.poll("inst-A", []RunnerRunningRef{{Job: retried.ID, Attempt: 1}}, 0)
		must(e.MessageJob(ctx, e.owner, retried.ID, "Please check edge cases"))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, retried.ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		e.ok(e.RunnerEnd(ctx, f.ra, retried.ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		jobs := must(e.IssueJobs(ctx, e.owner, is.ID))(t)
		if len(jobs) < 3 || jobs[0].State != jobQueued || jobs[0].ID == retried.ID {
			t.Fatalf("expected follow-up queued job from undelivered message, got %+v", jobs)
		}
	})
}

func TestRunnerLifecycleAccessAndReassign(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("BoxA", worksForOwner)

		// Second runner for reassignment test.
		cB := must(e.CreateRunnerCode(ctx, e.owner))(t)
		rB := must(e.PairRunner(ctx, PairRunnerInput{Code: cB.Code, Name: "BoxB"}, "192.0.2.1"))(t)

		is := e.issue("Move agent", IssueInput{AssigneeID: &f.bot.UserID})
		jID := f.jobID(is.ID)
		p1 := f.poll("inst-A", nil, 1)
		f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)

		// Reassign agent to runner B while job runs on online runner A -> A gets move order and
		// keeps its job key and step reporting until it finishes handover.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &rB.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true, StopRunning: ptr(true),
		}))(t)
		if _, err := e.KeyActor(ctx, p1.Jobs[0].Key, "mcp", ""); err != nil {
			t.Fatalf("expected old key to stay valid while online runner hands over: %v", err)
		}
		e.ok(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{{Seq: 0, Kind: "text", Body: "handover"}}}))
		if pStop := f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0); len(pStop.Stop) != 1 || pStop.Stop[0].Job != jID || pStop.Stop[0].Reason != "move" {
			t.Fatalf("expected move stop order for old runner: %+v", pStop.Stop)
		}
		// Handover end revokes A's key and queues the resumed job on runner B.
		e.ok(e.RunnerEnd(ctx, f.ra, jID, RunnerEndInput{Attempt: 1, Outcome: "stopped", Detail: "Handed over"}))
		e.refused(skip(e.KeyActor(ctx, p1.Jobs[0].Key, "mcp", "")), "bad_key")
		e.refused(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{{Seq: 1, Kind: "text", Body: "after handover"}}}), "stopped")
		if j := must(e.Job(ctx, e.owner, jID))(t); j.State != jobQueued || deref(j.RunnerID) != rB.Runner.ID || j.Reason != "resume" {
			t.Fatalf("unexpected job after handover move: %+v", j)
		}

		// Pause agent stops open jobs and revokes keys.
		raB := must(e.RunnerActor(ctx, rB.Token, ""))(t)
		pB := must(e.PollRunner(ctx, raB, RunnerPollInput{Instance: "inst-B", Free: 1}))(t)
		must(e.PauseAgent(ctx, e.owner, f.bot.UserID))(t)
		e.refused(skip(e.KeyActor(ctx, pB.Jobs[0].Key, "mcp", "")), "bad_key")
		if j := must(e.Job(ctx, e.owner, jID))(t); j.State != jobStopped {
			t.Fatalf("expected stopped on pause, got %s", j.State)
		}

		// Transfer issue to another project cancels/waits and moves project_id.
		must(e.ResumeAgent(ctx, e.owner, f.bot.UserID, true))(t)
		other := e.project("Other", "OTH")
		j2 := f.jobID(is.ID)
		pB2 := must(e.PollRunner(ctx, raB, RunnerPollInput{Instance: "inst-B", Free: 1}))(t)
		must(e.TransferIssue(ctx, e.owner, is.ID, TransferInput{ProjectID: other.ID}))(t)
		e.refused(skip(e.KeyActor(ctx, pB2.Jobs[0].Key, "mcp", "")), "bad_key")
		if j := must(e.Job(ctx, e.owner, j2))(t); j.ProjectID != other.ID || j.State != jobCanceled {
			t.Fatalf("expected canceled in new project, got %+v", j)
		}

		// Undo of unassign after stop re-stops the agent and cancels any new job.
		// Undo compares events.created_at (wall clock) against s.clock().
		e.clock = time.Now
		is2 := e.issue("Undo stop", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.StopAgent(ctx, e.owner, is2.ID))(t)
		undoCtx := WithAction(ctx)
		must(e.UpdateIssue(undoCtx, e.owner, is2.ID, IssueInput{AssigneeID: new("")}))(t)
		actID := ActionID(undoCtx)
		if actID == "" {
			t.Fatal("expected action ID")
		}
		must(e.Undo(ctx, e.owner, UndoInput{ActionIDs: []string{actID}}))(t)
		if deref(e.load(is2.ID).AgentState) != agentStopped {
			t.Fatalf("expected stopped after undo, got %q", deref(e.load(is2.ID).AgentState))
		}
	})
}

func TestDoneWhileMovingEndsDoneWithoutRequeue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("BoxA", worksForOwner)
		cB := must(e.CreateRunnerCode(ctx, e.owner))(t)
		rB := must(e.PairRunner(ctx, PairRunnerInput{Code: cB.Code, Name: "BoxB", Version: "2.7.1"}, "192.0.2.2"))(t)
		raB := must(e.RunnerActor(ctx, rB.Token, "192.0.2.2"))(t)

		is := e.issue("Finish during move", IssueInput{AssigneeID: &f.bot.UserID})
		jID := f.jobID(is.ID)
		p1 := f.poll("inst-A", nil, 1)
		f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)

		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &rB.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true, StopRunning: ptr(true),
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, jID, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		e.refused(skip(e.KeyActor(ctx, p1.Jobs[0].Key, "mcp", "")), "bad_key")
		got := must(e.Job(ctx, e.owner, jID))(t)
		if got.State != jobDone || deref(got.RunnerID) != f.runner.ID {
			t.Fatalf("expected done on original runner without move, got %+v", got)
		}
		pB := must(e.PollRunner(ctx, raB, RunnerPollInput{
			Instance: "inst-B", Version: "2.7.1",
			Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			Free:     1,
		}))(t)
		if len(pB.Jobs) != 0 {
			t.Fatalf("expected no job queued on new runner after done, got %+v", pB.Jobs)
		}
	})
}

func TestRunnerPollWakeAndTimeoutSynctest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForOwner)
			e.clock = time.Now
			f.pollTimeout = 25 * time.Second

			// Empty poll returns after virtual 25s with no real sleep.
			start := time.Now()
			out := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Free: 1}))(t)
			if len(out.Jobs) != 0 || time.Since(start) < 25*time.Second {
				t.Fatalf("empty poll took %v, jobs=%d", time.Since(start), len(out.Jobs))
			}

			// Creating a job wakes a waiting poll immediately via memory hub.
			done := make(chan RunnerPollOutput, 1)
			var wg sync.WaitGroup
			wg.Go(func() {
				res, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Free: 1})
				if err != nil {
					t.Errorf("poll error: %v", err)
				}
				done <- res
			})
			synctest.Wait()
			is := e.issue("Wake me", IssueInput{AssigneeID: &f.bot.UserID})
			select {
			case res := <-done:
				if len(res.Jobs) != 1 || res.Jobs[0].Issue.ID != is.ID {
					t.Fatalf("woken poll returned %+v", res.Jobs)
				}
			case <-time.After(time.Second):
				t.Fatal("poll was not woken in memory")
			}
			wg.Wait()
		})
	})
}

func TestRunnerDeletionsAccessAndMerge(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForMembers)
		mia := e.join("Mia Member", "member")

		// MergeName preserves setup and open job on the main agent.
		subID := store.NewID()
		e.sql(`INSERT INTO users (id, kind, owner_id, program_of, program, name, created_at, updated_at) VALUES (?, 'agent', ?, ?, 'claude code', 'Claude Code', 1, 1)`, subID, e.owner.UserID, f.bot.UserID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, subID)
		e.sql(`INSERT INTO agent_programs (agent_id, program, label, user_id, created_at) VALUES (?, 'claude code', 'Claude Code', ?, 1)`, f.bot.UserID, subID)
		is := e.issue("Keep job on merge", IssueInput{AssigneeID: &f.bot.UserID})
		jID := f.jobID(is.ID)
		must(e.MergeName(ctx, e.owner, e.ws.ID, subID, MergeInput{Into: f.bot.UserID}))(t)
		if j := must(e.Job(ctx, e.owner, jID))(t); j.State != jobQueued || deref(j.AgentID) != f.bot.UserID {
			t.Fatalf("merge disrupted job: %+v", j)
		}

		// DeleteRunner moves queued and running jobs to waiting and revokes keys.
		p1 := f.poll("inst-A", nil, 1)
		f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)
		is2 := e.issue("Queued when runner deleted", IssueInput{AssigneeID: &f.bot.UserID})
		j2 := f.jobID(is2.ID)
		e.ok(e.DeleteRunner(ctx, e.owner, f.runner.ID))
		e.refused(skip(e.KeyActor(ctx, p1.Jobs[0].Key, "mcp", "")), "bad_key")
		if j := must(e.Job(ctx, e.owner, jID))(t); j.State != jobWaiting {
			t.Fatalf("expected running job waiting on delete, got %s", j.State)
		}
		if j := must(e.Job(ctx, e.owner, j2))(t); j.State != jobWaiting {
			t.Fatalf("expected queued job waiting on delete, got %s", j.State)
		}

		// Re-pair runner and attach to bot; turning off agents_run cancels open jobs.
		code := must(e.CreateRunnerCode(ctx, e.owner))(t)
		paired := must(e.PairRunner(ctx, PairRunnerInput{Code: code.Code, Name: "Box2"}, "192.0.2.1"))(t)
		f.runner, f.token = paired.Runner, paired.Token
		f.ra = must(e.RunnerActor(ctx, f.token, ""))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, MaxMinutes: 60, Enabled: true}))(t)
		if j := must(e.Job(ctx, e.owner, jID))(t); j.State != jobQueued || j.WaitCause != waitCauseRunnerAway {
			t.Fatalf("expected runner_deleted job requeued on setup runner assignment, got %+v", j)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(false)}))(t)
		if j := must(e.Job(ctx, e.owner, jID))(t); j.State != jobCanceled {
			t.Fatalf("expected canceled when agents_run turned off, got %s", j.State)
		}

		// Server enforces max_jobs even if runner reports larger free count.
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(1))}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(true)}))(t)
		a1 := e.issue("Cap 1", IssueInput{AssigneeID: &f.bot.UserID})
		a2 := e.issue("Cap 2", IssueInput{AssigneeID: &f.bot.UserID})
		pCap := f.poll("cap-1", nil, 10)
		if len(pCap.Jobs) != 1 {
			t.Fatalf("expected max_jobs=1 cap, got %d jobs", len(pCap.Jobs))
		}
		f.poll("cap-1", []RunnerRunningRef{{Job: pCap.Jobs[0].ID, Attempt: 1}}, 10)
		e.ok(e.DeleteIssue(ctx, e.owner, a1.ID, false))
		e.ok(e.DeleteIssue(ctx, e.owner, a2.ID, false))

		// Re-enable; soft delete issue and permanent delete project revoke keys.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(true)}))(t)
		is3 := e.issue("Trash me", IssueInput{AssigneeID: &f.bot.UserID})
		j3 := f.jobID(is3.ID)
		p3 := f.poll("inst-A", nil, 1)
		e.ok(e.DeleteIssue(ctx, e.owner, is3.ID, false))
		e.refused(skip(e.KeyActor(ctx, p3.Jobs[0].Key, "mcp", "")), "bad_key")
		if j := must(e.Job(ctx, e.owner, j3))(t); j.State != jobCanceled {
			t.Fatalf("expected canceled in trash, got %s", j.State)
		}

		// Losing write access (downgrade agent owner or private project) stops runner on next call.
		other := e.project("Priv", "PRV")
		must(e.UpdateProject(ctx, e.owner, other.ID, ProjectInput{AgentsRun: ptr(true), Visibility: ptr("private")}))(t)
		must(e.SetProjectMember(ctx, e.owner, other.ID, mia.UserID, "member"))(t)
		miaBot := e.runnerAgent(mia, "MiaBot")
		must(e.SetProjectMember(ctx, e.owner, other.ID, miaBot.UserID, "member"))(t)
		cM := must(e.CreateRunnerCode(ctx, mia))(t)
		rM := must(e.PairRunner(ctx, PairRunnerInput{Code: cM.Code, Name: "MiaBox"}, "192.0.2.2"))(t)
		raM := must(e.RunnerActor(ctx, rM.Token, ""))(t)
		must(e.SetAgentSetup(ctx, mia, miaBot.UserID, AgentSetupInput{RunnerID: &rM.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true}))(t)
		is4 := must(e.CreateIssue(ctx, mia, other.ID, IssueInput{Title: ptr("Priv task"), AssigneeID: &miaBot.UserID}))(t)
		j4 := must(e.IssueJobs(ctx, mia, is4.ID))(t)[0].ID
		pM := must(e.PollRunner(ctx, raM, RunnerPollInput{Instance: "m1", Free: 1}))(t)
		e.ok(e.RemoveProjectMember(ctx, e.owner, other.ID, mia.UserID))
		e.refused(skip(e.KeyActor(ctx, pM.Jobs[0].Key, "mcp", "")), "bad_key")
		if pStop := must(e.PollRunner(ctx, raM, RunnerPollInput{Instance: "m1", Running: []RunnerRunningRef{{Job: j4, Attempt: 1}}, Free: 0}))(t); len(pStop.Stop) != 1 {
			t.Fatalf("expected stop after access loss: %+v", pStop)
		}

		// DeleteProject revokes keys of open jobs before cascade.
		e.issue("Project delete", IssueInput{AssigneeID: &f.bot.UserID})
		p5 := f.poll("inst-A", nil, 1)
		e.ok(e.DeleteProject(ctx, e.owner, e.p.ID))
		e.refused(skip(e.KeyActor(ctx, p5.Jobs[0].Key, "mcp", "")), "bad_key")

		// Cleanup removes expired codes and old steps using job_steps_days.
		e.sql(`INSERT INTO runner_codes (code_hash, user_id, expires_at) VALUES ('old-code', ?, ?)`, e.owner.UserID, f.now.UnixMilli()-1000)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error { return e.cleanRunnerCodes(ctx, q) }))
		if n := e.count(`SELECT COUNT(*) FROM runner_codes WHERE code_hash = 'old-code'`); n != 0 {
			t.Fatalf("expired code not cleaned")
		}
		stepJob := store.NewID()
		stepIssue := must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Steps cleanup")}))(t)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, created_at) VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'done', 1, ?)`,
			stepJob, f.bot.UserID, stepIssue.ID, other.ID, f.runner.ID, f.now.UnixMilli())
		oldAt := f.now.Add(-31 * 24 * time.Hour).UnixMilli()
		e.sql(`INSERT INTO agent_job_steps (job_id, seq, attempt, kind, title, body, at, ms) VALUES (?, 0, 1, 'text', 'old', 'x', ?, 0), (?, 1, 1, 'text', 'new', 'y', ?, 0)`,
			stepJob, oldAt, stepJob, f.now.UnixMilli())
		e.ok(e.trimJobSteps(ctx))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_steps WHERE job_id = ?`, stepJob); n != 1 {
			t.Fatalf("expected 1 step kept after retention cleanup, got %d", n)
		}

		// Disabling a runner owner cancels their jobs and revokes tokens/keys.
		cM2 := must(e.CreateRunnerCode(ctx, mia))(t)
		rM2 := must(e.PairRunner(ctx, PairRunnerInput{Code: cM2.Code, Name: "MiaBox2"}, "192.0.2.3"))(t)
		raM2 := must(e.RunnerActor(ctx, rM2.Token, ""))(t)
		must(e.SetProjectMember(ctx, e.owner, other.ID, mia.UserID, "member"))(t)
		must(e.SetAgentSetup(ctx, mia, miaBot.UserID, AgentSetupInput{RunnerID: &rM2.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true}))(t)
		isDis := must(e.CreateIssue(ctx, mia, other.ID, IssueInput{Title: ptr("Dis task"), AssigneeID: &miaBot.UserID}))(t)
		pDis := must(e.PollRunner(ctx, raM2, RunnerPollInput{Instance: "d1", Free: 1}))(t)
		must(e.AdminUpdateUser(ctx, e.admin(), mia.UserID, AdminUserInput{Disabled: ptr(true)}))(t)
		e.refused(skip(e.KeyActor(ctx, pDis.Jobs[0].Key, "mcp", "")), "bad_key")
		e.refused(skip(e.RunnerActor(ctx, rM2.Token, "")), "bad_key")
		if j := must(e.IssueJobs(ctx, e.owner, isDis.ID))(t)[0]; j.State != jobCanceled {
			t.Fatalf("expected canceled when owner disabled, got %s", j.State)
		}
	})
}

func TestRunnerLiveMessagesPrivacy(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		outsider := e.person("Oscar Outsider")
		ownerSub := e.Live.Subscribe(e.owner.UserID, 0)
		defer e.Live.Unsubscribe(ownerSub)
		outsiderSub := e.Live.Subscribe(outsider.UserID, 0)
		defer e.Live.Unsubscribe(outsiderSub)

		is := e.issue("Live test", IssueInput{AssigneeID: &f.bot.UserID})
		jID := f.jobID(is.ID)

		var sawChanged bool
		for len(ownerSub.C) > 0 {
			m := <-ownerSub.C
			if m.Kind == "job.changed" && m.ID == jID && m.IssueID == is.ID {
				sawChanged = true
			}
		}
		if !sawChanged {
			t.Fatal("owner did not receive job.changed")
		}
		f.poll("inst-A", nil, 1)
		f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)
		e.ok(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{{Seq: 0, Kind: "text", Body: "hi"}}}))
		var sawSteps bool
		for len(ownerSub.C) > 0 {
			m := <-ownerSub.C
			if m.Kind == "job.steps" && m.ID == jID && m.Seq != nil && *m.Seq == 0 {
				sawSteps = true
			}
		}
		if !sawSteps {
			t.Fatal("owner did not receive job.steps")
		}
		if len(outsiderSub.C) != 0 {
			t.Fatalf("outsider received %d live messages", len(outsiderSub.C))
		}
	})
}

func TestRunnerOrderBlockersAndReopen(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(8))}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsAtOnce: ptr(int64(8))}))(t)
		done := e.p.status("Done")
		todo := e.p.status("Todo")
		backlog := e.p.status("Backlog")

		// 1. Ten issues given at once with at_once=1 and max_jobs=8 run one at a time in exact order:
		// message/answer -> begun work -> priority -> board rank -> age.
		mk := func(title, prio string) IssueDetail {
			in := IssueInput{AssigneeID: &f.bot.UserID}
			if prio != "" {
				in.Priority = &prio
			}
			return e.issue(title, in)
		}
		iUrgentLate := mk("urgent-late", "urgent")
		iUrgentEarly := mk("urgent-early", "urgent")
		// Put urgent-early before urgent-late on the board.
		must(e.MoveIssue(ctx, e.owner, iUrgentEarly.ID, MoveInput{AfterID: new("")}))(t)
		iHigh := mk("high", "high")
		iMedOld := mk("med-old", "medium")
		iMedNew := mk("med-new", "medium")
		// Give med-old and med-new equal rank in a second project test? Here rank already orders med-old before med-new;
		// align med-new's rank with med-old and set created_at explicitly to test age tie-break.
		iMedRank := mk("med-same-rank", "medium")
		e.sql(`UPDATE issues SET rank = (SELECT rank FROM issues WHERE id = ?) WHERE id = ?`, iMedNew.ID, iMedRank.ID)
		e.sql(`UPDATE agent_jobs SET created_at = 100 WHERE issue_id = ?`, iMedRank.ID)
		e.sql(`UPDATE agent_jobs SET created_at = 200 WHERE issue_id = ?`, iMedNew.ID)
		iLow := mk("low", "low")
		iNone := mk("none", "none")
		iBegun := mk("begun", "low")
		e.sql(`INSERT INTO agent_sessions (agent_id, issue_id, program, runner_id, session, updated_at) VALUES (?, ?, 'codex', ?, 'prev-sess', 1)`,
			f.bot.UserID, iBegun.ID, f.runner.ID)
		iMsg := mk("message", "none")
		must(e.MessageJob(ctx, e.owner, f.jobID(iMsg.ID), "Handle this first"))(t)
		iExtra := mk("extra", "none")

		want := []string{
			iMsg.ID,
			iBegun.ID,
			iUrgentEarly.ID,
			iUrgentLate.ID,
			iHigh.ID,
			iMedOld.ID,
			iMedRank.ID,
			iMedNew.ID,
			iLow.ID,
			iNone.ID,
			iExtra.ID,
		}
		var got []string
		for i := range want {
			p := f.poll("ord-1", nil, 8)
			if len(p.Jobs) != 1 {
				t.Fatalf("step %d: expected 1 job at a time (at_once=1), got %d", i, len(p.Jobs))
			}
			j := p.Jobs[0]
			got = append(got, j.Issue.ID)
			f.poll("ord-1", []RunnerRunningRef{{Job: j.ID, Attempt: j.Attempt}}, 7)
			// While running, no second job may be handed out even with free=7.
			pBusy := f.poll("ord-1", []RunnerRunningRef{{Job: j.ID, Attempt: j.Attempt}}, 7)
			if len(pBusy.Jobs) != 0 {
				t.Fatalf("step %d: handed out second job while at_once=1 busy", i)
			}
			for _, group := range pBusy.Inputs {
				var ids []string
				for _, item := range group.Items {
					ids = append(ids, item.ID)
				}
				if len(ids) > 0 {
					e.ok(e.RunnerInputs(ctx, f.ra, group.Job, RunnerInputsAck{Delivered: ids}))
				}
			}
			e.ok(e.RunnerEnd(ctx, f.ra, j.ID, RunnerEndInput{Attempt: j.Attempt, Outcome: "done"}))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("order mismatch at %d: got %s, want %s (full got=%v want=%v)", i, got[i], want[i], got, want)
			}
		}

		// 2. Chain of blockers (A -> B -> C) runs through automatically; backlog issue D waits until planned.
		iA := mk("chain-A", "low")
		iB := mk("chain-B", "urgent")
		iC := mk("chain-C", "urgent")
		iD := e.issue("backlog-D", IssueInput{StatusID: &backlog, Priority: ptr("urgent"), AssigneeID: &f.bot.UserID})
		must(e.LinkIssue(ctx, e.owner, iA.ID, "blocks", iB.ID))(t)
		must(e.LinkIssue(ctx, e.owner, iB.ID, "blocks", iC.ID))(t)
		if d := must(e.Job(ctx, e.owner, f.jobID(iB.ID)))(t).Detail; d != waitBlocker {
			t.Fatalf("expected B waiting for blocker, got %q", d)
		}
		if d := must(e.Job(ctx, e.owner, f.jobID(iD.ID)))(t).Detail; d != waitBacklog {
			t.Fatalf("expected D waiting in backlog, got %q", d)
		}
		pA := f.poll("ord-1", nil, 8)
		if len(pA.Jobs) != 1 || pA.Jobs[0].Issue.ID != iA.ID {
			t.Fatalf("expected only unblocked A, got %+v", pA.Jobs)
		}
		f.poll("ord-1", []RunnerRunningRef{{Job: pA.Jobs[0].ID, Attempt: 1}}, 7)
		must(e.UpdateIssue(ctx, must(e.KeyActor(ctx, pA.Jobs[0].Key, "mcp", ""))(t), iA.ID, IssueInput{StatusID: &done}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, pA.Jobs[0].ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		pB := f.poll("ord-1", nil, 8)
		if len(pB.Jobs) != 1 || pB.Jobs[0].Issue.ID != iB.ID {
			t.Fatalf("expected B after A finished, got %+v", pB.Jobs)
		}
		f.poll("ord-1", []RunnerRunningRef{{Job: pB.Jobs[0].ID, Attempt: 1}}, 7)
		must(e.UpdateIssue(ctx, must(e.KeyActor(ctx, pB.Jobs[0].Key, "mcp", ""))(t), iB.ID, IssueInput{StatusID: &done}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, pB.Jobs[0].ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		pC := f.poll("ord-1", nil, 8)
		if len(pC.Jobs) != 1 || pC.Jobs[0].Issue.ID != iC.ID {
			t.Fatalf("expected C after B finished, got %+v", pC.Jobs)
		}
		f.poll("ord-1", []RunnerRunningRef{{Job: pC.Jobs[0].ID, Attempt: 1}}, 7)
		must(e.UpdateIssue(ctx, must(e.KeyActor(ctx, pC.Jobs[0].Key, "mcp", ""))(t), iC.ID, IssueInput{StatusID: &done}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, pC.Jobs[0].ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// D stays waiting until moved out of backlog.
		if pNone := f.poll("ord-1", nil, 8); len(pNone.Jobs) != 0 {
			t.Fatalf("backlog issue D should not start: %+v", pNone.Jobs)
		}
		must(e.UpdateIssue(ctx, e.owner, iD.ID, IssueInput{StatusID: &todo}))(t)
		pD := f.poll("ord-1", nil, 8)
		if len(pD.Jobs) != 1 || pD.Jobs[0].Issue.ID != iD.ID {
			t.Fatalf("expected D after leaving backlog, got %+v", pD.Jobs)
		}
		f.poll("ord-1", []RunnerRunningRef{{Job: pD.Jobs[0].ID, Attempt: 1}}, 7)
		e.ok(e.RunnerEnd(ctx, f.ra, pD.Jobs[0].ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// 3. Blocker reopened before next job begins (both queued and unconfirmed handoff).
		iX := e.issue("blocker-X", IssueInput{StatusID: &done})
		iY := mk("blocked-Y", "urgent")
		must(e.LinkIssue(ctx, e.owner, iX.ID, "blocks", iY.ID))(t)
		// X is done so Y is ready; hand out Y (unconfirmed), then reopen X before confirmation!
		pY := f.poll("ord-1", nil, 1)
		if len(pY.Jobs) != 1 || pY.Jobs[0].Issue.ID != iY.ID {
			t.Fatalf("expected Y handed out while X done, got %+v", pY.Jobs)
		}
		must(e.UpdateIssue(ctx, e.owner, iX.ID, IssueInput{StatusID: &todo}))(t)
		e.refused(skip(e.KeyActor(ctx, pY.Jobs[0].Key, "mcp", "")), "bad_key")
		if jY := must(e.Job(ctx, e.owner, pY.Jobs[0].ID))(t); jY.Detail != waitBlocker {
			t.Fatalf("expected Y back to waiting for blocker, got %+v", jY)
		}
		if pBlocked := f.poll("ord-1", []RunnerRunningRef{{Job: pY.Jobs[0].ID, Attempt: 1}}, 1); len(pBlocked.Jobs) != 0 || len(pBlocked.Stop) != 1 {
			t.Fatalf("expected no job and stop order when blocker reopened before confirm: %+v", pBlocked)
		}
		// Finishing X via child_done (parent_done='finish') unblocks Y automatically.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ParentDone: ptr(parentFinish)}))(t)
		child := e.issue("child-of-X", IssueInput{ParentID: &iX.ID})
		must(e.UpdateIssue(ctx, e.owner, child.ID, IssueInput{StatusID: &done}))(t)
		pY2 := f.poll("ord-1", nil, 1)
		if len(pY2.Jobs) != 1 || pY2.Jobs[0].Issue.ID != iY.ID {
			t.Fatalf("expected Y ready after parent X finished via last child, got %+v", pY2.Jobs)
		}

		// Bulk status change out of backlog and Undo back into backlog update wait state cleanly.
		// Undo compares events.created_at (wall clock) against s.clock().
		e.clock = time.Now
		iBulk := e.issue("bulk-backlog", IssueInput{StatusID: &backlog, AssigneeID: &f.bot.UserID})
		jBulkID := f.jobID(iBulk.ID)
		if d := must(e.Job(ctx, e.owner, jBulkID))(t).Detail; d != waitBacklog {
			t.Fatalf("expected backlog wait detail, got %q", d)
		}
		bulkCtx := WithAction(ctx)
		must(e.BulkIssues(bulkCtx, e.owner, BulkInput{IDs: []string{iBulk.ID}, Change: &IssueInput{StatusID: &todo}}))(t)
		if j := must(e.Job(ctx, e.owner, jBulkID))(t); j.State != jobQueued || j.WaitCause != waitCauseRunnerAway {
			t.Fatalf("expected wait detail cleared after bulk plan, got %+v", j)
		}
		must(e.Undo(ctx, e.owner, UndoInput{ActionIDs: []string{ActionID(bulkCtx)}}))(t)
		if d := must(e.Job(ctx, e.owner, jBulkID))(t).Detail; d != waitBacklog {
			t.Fatalf("expected wait detail restored after undo, got %q", d)
		}
	})
}

func TestRunnerOneJobPerIssueAcrossAgentsAndRunners(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("BoxA", worksForOwner)

		// Second agent on a second runner.
		bot2 := e.runnerAgent(e.owner, "RunnerBot2")
		cB := must(e.CreateRunnerCode(ctx, e.owner))(t)
		rB := must(e.PairRunner(ctx, PairRunnerInput{Code: cB.Code, Name: "BoxB"}, "192.0.2.2"))(t)
		raB := must(e.RunnerActor(ctx, rB.Token, ""))(t)
		must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
			RunnerID: &rB.Runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)

		// Assign bot1 and mention bot2 on the same issue so both agents have queued jobs.
		is := e.issue("Shared branch", IssueInput{AssigneeID: &f.bot.UserID})
		must(e.AddComment(ctx, e.owner, is.ID, "", "Also [@RunnerBot2](/u/"+bot2.UserID+") please look", ""))(t)
		if got := must(e.IssueJobs(ctx, e.owner, is.ID))(t); len(got) != 2 {
			t.Fatalf("expected 2 queued jobs on issue, got %+v", got)
		}

		// Two polls at the same moment from different runners: at most ONE job is handed out.
		start := make(chan struct{})
		type pollRes struct {
			runner string
			out    RunnerPollOutput
			err    error
		}
		results := make(chan pollRes, 2)
		var wg sync.WaitGroup
		f.pollTimeout = 10 * time.Millisecond
		for _, tc := range []struct {
			name string
			ra   RunnerActor
			inst string
		}{
			{"A", f.ra, "inst-A"},
			{"B", raB, "inst-B"},
		} {
			wg.Go(func() {
				<-start
				out, err := e.PollRunner(ctx, tc.ra, RunnerPollInput{Instance: tc.inst, Free: 2})
				results <- pollRes{tc.name, out, err}
			})
		}
		close(start)
		wg.Wait()
		close(results)

		var handed []RunnerJob
		var winnerRA RunnerActor
		var winnerInst string
		var loserRA RunnerActor
		var loserInst string
		for r := range results {
			if r.err != nil {
				t.Fatalf("runner %s poll failed: %v", r.runner, r.err)
			}
			if len(r.out.Jobs) > 0 {
				handed = append(handed, r.out.Jobs...)
				if r.runner == "A" {
					winnerRA, winnerInst = f.ra, "inst-A"
					loserRA, loserInst = raB, "inst-B"
				} else {
					winnerRA, winnerInst = raB, "inst-B"
					loserRA, loserInst = f.ra, "inst-A"
				}
			}
		}
		if len(handed) != 1 {
			t.Fatalf("expected exactly 1 handed job across runners, got %d", len(handed))
		}
		if handed[0].Repo != nil && handed[0].Repo.MergeDefault {
			t.Fatal("expected repo.merge_default to be false")
		}

		// While the winning job is unconfirmed (lost answer), the loser STILL gets nothing and sees waitIssueBusy.
		if pLoser := must(e.PollRunner(ctx, loserRA, RunnerPollInput{Instance: loserInst, Free: 2}))(t); len(pLoser.Jobs) != 0 {
			t.Fatalf("loser runner received second job on same issue: %+v", pLoser.Jobs)
		}
		jobs := must(e.IssueJobs(ctx, e.owner, is.ID))(t)
		var otherID string
		for _, j := range jobs {
			if j.ID != handed[0].ID {
				otherID = j.ID
				if j.Detail != waitIssueBusy {
					t.Fatalf("expected waiting job detail %q, got %q", waitIssueBusy, j.Detail)
				}
			}
		}

		// Confirm winner, finish it -> loser is allowed and its wait detail clears.
		must(e.PollRunner(ctx, winnerRA, RunnerPollInput{Instance: winnerInst, Running: []RunnerRunningRef{{Job: handed[0].ID, Attempt: handed[0].Attempt}}, Free: 1}))(t)
		e.ok(e.RunnerEnd(ctx, winnerRA, handed[0].ID, RunnerEndInput{Attempt: handed[0].Attempt, Outcome: "done"}))
		if jOther := must(e.Job(ctx, e.owner, otherID))(t); jOther.Detail != "" {
			t.Fatalf("expected wait detail cleared after first job finished, got %q", jOther.Detail)
		}
		pLoser2 := must(e.PollRunner(ctx, loserRA, RunnerPollInput{Instance: loserInst, Free: 2}))(t)
		if len(pLoser2.Jobs) != 1 || pLoser2.Jobs[0].ID != otherID {
			t.Fatalf("expected loser job handed out after winner ended, got %+v", pLoser2.Jobs)
		}
	})
}

func TestRunnerCanceledPollAndRepeatedInputsSynctest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForOwner)
			e.clock = time.Now
			f.pollTimeout = 25 * time.Second

			// Canceling a waiting poll releases its waiter slot immediately.
			pollCtx, cancel := context.WithCancel(ctx)
			errCh := make(chan error, 1)
			go func() {
				_, err := e.PollRunner(pollCtx, f.ra, RunnerPollInput{Instance: "inst-A", Free: 1})
				errCh <- err
			}()
			synctest.Wait()
			cancel()
			synctest.Wait()
			if err := <-errCh; err != context.Canceled {
				t.Fatalf("expected context.Canceled, got %v", err)
			}
			f.runners.mu.Lock()
			_, stillWaiting := f.runners.waiters[runnerWaitKey{runnerID: f.runner.ID, drain: false}]
			f.runners.mu.Unlock()
			if stillWaiting {
				t.Fatal("canceled poll left a waiter registered")
			}

			// Use the synctest bubble's context so PollRunner's select is durably blocked.
			poll := func(instance string, running []RunnerRunningRef, free int) RunnerPollOutput {
				return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
					Instance: instance, Version: "2.7.1", Platform: "darwin/arm64",
					Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
					Running:  running, Free: free,
				}))(t)
			}

			// Hand out a job for the repeated-input and end-wakeup checks.
			e.issue("Dropped answer", IssueInput{AssigneeID: &f.bot.UserID})
			p1 := poll("inst-A", nil, 1)
			if len(p1.Jobs) != 1 || p1.Jobs[0].Attempt != 1 {
				t.Fatalf("poll 1: %+v", p1.Jobs)
			}
			jID := p1.Jobs[0].ID

			// Inputs repeat on every poll until acknowledged.
			poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)
			must(e.MessageJob(ctx, e.owner, jID, "Keep sending until ack"))(t)
			in1 := poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)
			in2 := poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)
			if len(in1.Inputs) != 1 || len(in1.Inputs[0].Items) != 1 || len(in2.Inputs) != 1 || len(in2.Inputs[0].Items) != 1 {
				t.Fatalf("expected unacked input on every poll: in1=%+v in2=%+v", in1.Inputs, in2.Inputs)
			}
			itemID := in1.Inputs[0].Items[0].ID
			e.ok(e.RunnerInputs(ctx, f.ra, jID, RunnerInputsAck{Delivered: []string{itemID}}))

			// Ending a job wakes a waiting poll of the same runner immediately.
			done := make(chan RunnerPollOutput, 1)
			go func() {
				res, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-A", Running: []RunnerRunningRef{{Job: jID, Attempt: 1}}, Free: 1})
				if err != nil {
					t.Errorf("waiting poll error: %v", err)
				}
				done <- res
			}()
			synctest.Wait()
			e.ok(e.RunnerEnd(ctx, f.ra, jID, RunnerEndInput{Attempt: 1, Outcome: "done"}))
			select {
			case res := <-done:
				if len(res.Stop) != 1 || res.Stop[0].Job != jID {
					t.Fatalf("expected waiting poll woken with stop on end, got %+v", res)
				}
			case <-time.After(time.Second):
				t.Fatal("ending job did not wake waiting poll")
			}
		})
	})
}

func TestRunnerOwnKeyChangesNeverEndJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(8))}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsAtOnce: ptr(int64(8))}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, AtOnce: 6, MaxMinutes: 60, Enabled: true,
		}))(t)
		doneID := e.p.status("Done")
		mia := e.join("Mia Reviewer", "member")
		reviewer := e.runnerAgent(e.owner, "ReviewerBot")
		must(e.SetAgentSetup(ctx, e.owner, reviewer.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)

		// A queued unhanded job on an issue resolved by the owner is canceled as before.
		isQ := e.issue("Queued resolve", IssueInput{AssigneeID: &f.bot.UserID})
		jQ := f.jobID(isQ.ID)
		must(e.UpdateIssue(ctx, e.owner, isQ.ID, IssueInput{StatusID: &doneID}))(t)
		if got := must(e.Job(ctx, e.owner, jQ))(t); got.State != jobCanceled {
			t.Fatalf("expected queued job canceled on resolve, got %+v", got)
		}

		// Resolving the issue with the running job's own key never ends that job, and done skips follow-up.
		is1 := e.issue("Self resolve running", IssueInput{AssigneeID: &f.bot.UserID})
		is2 := e.issue("Self resolve handed", IssueInput{AssigneeID: &f.bot.UserID})
		is3 := e.issue("Self reassign human", IssueInput{AssigneeID: &f.bot.UserID})
		is4 := e.issue("Self reassign approval", IssueInput{AssigneeID: &f.bot.UserID})
		is5 := e.issue("Owner resolve running", IssueInput{AssigneeID: &f.bot.UserID})
		is6 := e.issue("Trash running", IssueInput{AssigneeID: &f.bot.UserID})

		p := f.poll("inst-A", nil, 6)
		if len(p.Jobs) != 6 {
			t.Fatalf("expected 6 handed jobs, got %d", len(p.Jobs))
		}
		byIssue := map[string]RunnerJob{}
		for _, rj := range p.Jobs {
			byIssue[rj.Issue.ID] = rj
		}
		rj1, rj2, rj3, rj4, rj5, rj6 := byIssue[is1.ID], byIssue[is2.ID], byIssue[is3.ID], byIssue[is4.ID], byIssue[is5.ID], byIssue[is6.ID]

		// Confirm rj1, rj3, rj4, rj5, rj6 as running; leave rj2 handed out (unconfirmed).
		f.poll("inst-A", []RunnerRunningRef{
			{Job: rj1.ID, Attempt: 1},
			{Job: rj3.ID, Attempt: 1},
			{Job: rj4.ID, Attempt: 1},
			{Job: rj5.ID, Attempt: 1},
			{Job: rj6.ID, Attempt: 1},
		}, 0)

		k1Actor := must(e.KeyActor(ctx, rj1.Key, "mcp", ""))(t)
		must(e.MessageJob(ctx, e.owner, rj1.ID, "late note"))(t)
		must(e.UpdateIssue(ctx, k1Actor, is1.ID, IssueInput{StatusID: &doneID}))(t)
		if got := must(e.Job(ctx, e.owner, rj1.ID))(t); got.State != jobRunning {
			t.Fatalf("own key resolve should keep running job alive, got %+v", got)
		}
		e.ok(e.RunnerSteps(ctx, f.ra, rj1.ID, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{{Seq: 1, Kind: "text", Body: "closing"}}}))
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))
		if jobs := must(e.IssueJobs(ctx, e.owner, is1.ID))(t); len(jobs) != 1 || jobs[0].State != jobDone {
			t.Fatalf("resolved issue must not spawn follow-up job on done, got %+v", jobs)
		}

		// Handed-out job resolved with its own key stays active and confirms to running.
		k2Actor := must(e.KeyActor(ctx, rj2.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, k2Actor, is2.ID, IssueInput{StatusID: &doneID}))(t)
		pConf := f.poll("inst-A", []RunnerRunningRef{
			{Job: rj2.ID, Attempt: 1},
			{Job: rj3.ID, Attempt: 1},
			{Job: rj4.ID, Attempt: 1},
			{Job: rj5.ID, Attempt: 1},
			{Job: rj6.ID, Attempt: 1},
		}, 0)
		if len(pConf.Stop) != 0 {
			t.Fatalf("expected handed job resolved by own key to confirm, got stop=%+v", pConf.Stop)
		}
		if got := must(e.Job(ctx, e.owner, rj2.ID))(t); got.State != jobRunning {
			t.Fatalf("expected rj2 running after confirm, got %+v", got)
		}

		// Reassigning to a human reviewer or another agent needing approval with the job's own key keeps it running.
		k3Actor := must(e.KeyActor(ctx, rj3.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, k3Actor, is3.ID, IssueInput{AssigneeID: &mia.UserID}))(t)
		if got := must(e.Job(ctx, e.owner, rj3.ID))(t); got.State != jobRunning {
			t.Fatalf("own key reassign to human should keep job running, got %+v", got)
		}
		k4Actor := must(e.KeyActor(ctx, rj4.Key, "mcp", ""))(t)
		must(e.UpdateIssue(ctx, k4Actor, is4.ID, IssueInput{AssigneeID: &reviewer.UserID}))(t)
		if got := must(e.Job(ctx, e.owner, rj4.ID))(t); got.State != jobRunning {
			t.Fatalf("own key reassign to reviewer needing approval should keep job running, got %+v", got)
		}
		must(e.KeyActor(ctx, rj4.Key, "mcp", ""))(t)
		e.ok(e.RunnerSteps(ctx, f.ra, rj4.ID, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{{Seq: 1, Kind: "text", Body: "handoff"}}}))

		// Resolving by someone else cancels the running job and revokes its key.
		must(e.UpdateIssue(ctx, e.owner, is5.ID, IssueInput{StatusID: &doneID}))(t)
		if got := must(e.Job(ctx, e.owner, rj5.ID))(t); got.State != jobCanceled {
			t.Fatalf("owner resolve should cancel running job, got %+v", got)
		}
		e.refused(skip(e.KeyActor(ctx, rj5.Key, "mcp", "")), "bad_key")

		// Moving an issue to the trash always cancels its running job.
		e.ok(e.DeleteIssue(ctx, e.owner, is6.ID, false))
		if got := must(e.Job(ctx, e.owner, rj6.ID))(t); got.State != jobCanceled {
			t.Fatalf("trash should cancel running job, got %+v", got)
		}
	})
}

func TestRunnerPollSeqStaleSuperseded(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)

		e.issue("Confirmed job", IssueInput{AssigneeID: &f.bot.UserID})
		p0 := f.poll("inst-A", nil, 1)
		if len(p0.Jobs) != 1 {
			t.Fatalf("expected 1 job, got %+v", p0.Jobs)
		}
		j1 := p0.Jobs[0].ID
		k1 := p0.Jobs[0].Key
		f.poll("inst-A", []RunnerRunningRef{{Job: j1, Attempt: 1}}, 0)

		// Add a second queued issue to verify stale handoffJob also does nothing.
		is2 := e.issue("Queued job", IssueInput{AssigneeID: &f.bot.UserID})
		j2 := f.jobID(is2.ID)

		// Poll 1 begins with stale empty running list; before it runs reconcile/handoff, Poll 2 begins with j1 running.
		inStale := RunnerPollInput{Instance: "inst-A", Version: "2.7.1", Platform: "darwin/arm64", Free: 2}
		inFresh := RunnerPollInput{Instance: "inst-A", Version: "2.7.1", Platform: "darwin/arm64", Running: []RunnerRunningRef{{Job: j1, Attempt: 1}}, Free: 1}
		_, seq1, rep1, err := e.beginPoll(ctx, f.ra, inStale, `{}`)
		e.ok(err)
		_, seq2, rep2, err := e.beginPoll(ctx, f.ra, inFresh, `{}`)
		e.ok(err)
		if seq2 <= seq1 {
			t.Fatalf("expected seq2 > seq1, got %d <= %d", seq2, seq1)
		}

		// Poll 2 completes its step first and confirms j1 stays running.
		_, _, stale2, err := e.pollStep(ctx, f.ra, seq2, rep2, inFresh, map[string]runningEntry{j1: {attempt: 1}})
		e.ok(err)
		if stale2 {
			t.Fatal("fresh poll should not be stale")
		}

		// Now stale Poll 1 runs reconcileJob (missing j1!), handoffJob (for j2), and pollStep.
		_, _, _, recStale, err := e.reconcileJob(ctx, f.ra, seq1, rep1, f.now.UnixMilli(), j1, 0, nil, false)
		e.ok(err)
		if !recStale {
			t.Fatal("expected stale reconcileJob to abort")
		}
		_, _, handed, _, handStale, err := e.handoffJob(ctx, f.ra, seq1, f.now.UnixMilli(), j2, 2, map[string]runningEntry{})
		e.ok(err)
		if !handStale || handed {
			t.Fatalf("expected stale handoffJob to abort without handoff, handed=%v stale=%v", handed, handStale)
		}
		outStale, _, stepStale, err := e.pollStep(ctx, f.ra, seq1, rep1, inStale, map[string]runningEntry{})
		e.ok(err)
		if !stepStale || len(outStale.Jobs) != 0 || len(outStale.Inputs) != 0 || len(outStale.Stop) != 0 {
			t.Fatalf("expected empty stale pollStep, stale=%v out=%+v", stepStale, outStale)
		}

		// j1 stayed running untouched with its original key; j2 stayed queued without handoff.
		got1 := must(e.Job(ctx, e.owner, j1))(t)
		if got1.State != jobRunning || got1.Attempt != 1 || got1.Interrupts != 0 {
			t.Fatalf("stale poll modified j1: %+v", got1)
		}
		must(e.KeyActor(ctx, k1, "mcp", ""))(t)
		got2 := must(e.Job(ctx, e.owner, j2))(t)
		if got2.State != jobQueued || got2.HandedAt != nil {
			t.Fatalf("stale poll modified j2: %+v", got2)
		}
	})
}

func TestRunnerHoldsSuppressesResendAndWakeSynctest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForOwner)
			e.clock = time.Now
			f.pollTimeout = 25 * time.Second

			// Use the synctest bubble's context so PollRunner's select is durably blocked.
			poll := func(instance string, running []RunnerRunningRef, free int) RunnerPollOutput {
				return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
					Instance: instance, Version: "2.7.1", Platform: "darwin/arm64",
					Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
					Running:  running, Free: free,
				}))(t)
			}

			e.issue("Held inputs", IssueInput{AssigneeID: &f.bot.UserID})
			p1 := poll("inst-A", nil, 1)
			jID := p1.Jobs[0].ID
			poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)

			must(e.MessageJob(ctx, e.owner, jID, "first held message"))(t)
			in1 := poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)
			if len(in1.Inputs) != 1 || len(in1.Inputs[0].Items) != 1 {
				t.Fatalf("expected 1 input, got %+v", in1.Inputs)
			}
			id1 := in1.Inputs[0].Items[0].ID

			// Waiting poll holding id1 must stay sleeping.
			done := make(chan RunnerPollOutput, 1)
			go func() {
				res, err := e.PollRunner(ctx, f.ra, RunnerPollInput{
					Instance: "inst-A",
					Running:  []RunnerRunningRef{{Job: jID, Attempt: 1, Holds: []string{id1}}},
					Free:     0,
				})
				if err != nil {
					t.Errorf("poll with holds failed: %v", err)
				}
				done <- res
			}()
			synctest.Wait()
			select {
			case res := <-done:
				t.Fatalf("poll holding only input returned early: %+v", res)
			default:
			}

			// A second input wakes the poll and returns only the new input, not the held one.
			must(e.MessageJob(ctx, e.owner, jID, "second fresh message"))(t)
			res := <-done
			if len(res.Inputs) != 1 || len(res.Inputs[0].Items) != 1 || res.Inputs[0].Items[0].ID == id1 {
				t.Fatalf("expected only second input, got %+v", res.Inputs)
			}

			// Because id1 was held and not acknowledged, polling without holds sends both again.
			inAll := f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)
			if len(inAll.Inputs) != 1 || len(inAll.Inputs[0].Items) != 2 {
				t.Fatalf("expected both unacked inputs without holds, got %+v", inAll.Inputs)
			}
		})
	})
}

func TestRunnerAccessLossCommitsEndBeforeStopped(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(4))}))(t)

		cases := []struct {
			name string
			call func(jID string, inputID string) error
		}{
			{"inputs", func(jID, inputID string) error {
				return e.RunnerInputs(ctx, f.ra, jID, RunnerInputsAck{Attempt: ptr(int64(1)), Delivered: []string{inputID}})
			}},
			{"session", func(jID, _ string) error {
				return e.RunnerSession(ctx, f.ra, jID, RunnerSessionInput{Attempt: 1, Session: "sess-1"})
			}},
			{"steps", func(jID, _ string) error {
				return e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{{Seq: 1, Kind: "text", Body: "hi"}}})
			}},
		}
		for _, tc := range cases {
			e.sql(`UPDATE agent_setups SET enabled = TRUE WHERE agent_id = ?`, f.bot.UserID)
			is := e.issue("Access loss "+tc.name, IssueInput{AssigneeID: &f.bot.UserID})
			p := f.poll("inst-A", nil, 1)
			jID := p.Jobs[0].ID
			k := p.Jobs[0].Key
			f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)
			must(e.MessageJob(ctx, e.owner, jID, "msg"))(t)
			in := f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)
			inputID := in.Inputs[0].Items[0].ID

			// Flip setup directly so the job is still 'running' when the runner endpoint checks access.
			e.sql(`UPDATE agent_setups SET enabled = FALSE WHERE agent_id = ?`, f.bot.UserID)
			e.refused(tc.call(jID, inputID), codeStopped)
			if got := must(e.Job(ctx, e.owner, jID))(t); got.State != jobCanceled {
				t.Fatalf("%s: expected job cancellation committed before stopped error, got %+v", tc.name, got)
			}
			e.refused(skip(e.KeyActor(ctx, k, "mcp", "")), "bad_key")
			e.sql(`UPDATE issues SET deleted_at = ? WHERE id = ?`, f.now.UnixMilli(), is.ID)
		}
	})
}

func TestRunnerUndeliveredInputsOnEndRetryAndMessage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)

		// failed -> no auto follow-up, detail notes waiting message, RetryJob moves it to the new job.
		is1 := e.issue("Failed with input", IssueInput{AssigneeID: &f.bot.UserID})
		p1 := f.poll("inst-A", nil, 1)
		j1 := p1.Jobs[0].ID
		f.poll("inst-A", []RunnerRunningRef{{Job: j1, Attempt: 1}}, 0)
		must(e.MessageJob(ctx, e.owner, j1, "after fail"))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, j1, RunnerEndInput{Attempt: 1, Outcome: "failed", Detail: "boom"}))
		if jobs := must(e.IssueJobs(ctx, e.owner, is1.ID))(t); len(jobs) != 1 || jobs[0].State != jobFailed || !strings.Contains(jobs[0].Detail, "1 message waiting") {
			t.Fatalf("failed job should note 1 waiting message without auto follow-up: %+v", jobs)
		}
		retried := must(e.RetryJob(ctx, e.owner, j1))(t)
		pR := f.poll("inst-A", nil, 1)
		if len(pR.Jobs) != 1 || pR.Jobs[0].ID != retried.ID {
			t.Fatalf("expected retried job handed out, got %+v", pR.Jobs)
		}
		inR := f.poll("inst-A", []RunnerRunningRef{{Job: retried.ID, Attempt: 1}}, 0)
		if len(inR.Inputs) != 1 || len(inR.Inputs[0].Items) != 1 || inR.Inputs[0].Items[0].Text != "Message from Olga Owner:\nafter fail" {
			t.Fatalf("expected undelivered input moved to retried job, got %+v", inR.Inputs)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, retried.ID, RunnerInputsAck{Delivered: []string{inR.Inputs[0].Items[0].ID}}))
		e.ok(e.RunnerEnd(ctx, f.ra, retried.ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// time -> notes 2 waiting messages, MessageJob moves them to the new job alongside the new message.
		is2 := e.issue("Time with inputs", IssueInput{AssigneeID: &f.bot.UserID})
		p2 := f.poll("inst-A", nil, 1)
		j2 := p2.Jobs[0].ID
		f.poll("inst-A", []RunnerRunningRef{{Job: j2, Attempt: 1}}, 0)
		must(e.MessageJob(ctx, e.owner, j2, "queued one"))(t)
		must(e.MessageJob(ctx, e.owner, j2, "queued two"))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, j2, RunnerEndInput{Attempt: 1, Outcome: "time"}))
		if jobs := must(e.IssueJobs(ctx, e.owner, is2.ID))(t); len(jobs) != 1 || !strings.Contains(jobs[0].Detail, "2 messages waiting") {
			t.Fatalf("time-ended job should note 2 waiting messages: %+v", jobs)
		}
		msgJob := must(e.MessageJob(ctx, e.owner, j2, "third message"))(t)
		pM := f.poll("inst-A", nil, 1)
		if len(pM.Jobs) != 1 || pM.Jobs[0].ID != msgJob.ID {
			t.Fatalf("expected messaged job handed out, got %+v", pM.Jobs)
		}
		inM := f.poll("inst-A", []RunnerRunningRef{{Job: msgJob.ID, Attempt: 1}}, 0)
		if len(inM.Inputs) != 1 || len(inM.Inputs[0].Items) != 3 {
			t.Fatalf("expected all 3 inputs on new job from MessageJob, got %+v", inM.Inputs)
		}
		var ackIDs []string
		for _, it := range inM.Inputs[0].Items {
			ackIDs = append(ackIDs, it.ID)
		}
		e.ok(e.RunnerInputs(ctx, f.ra, msgJob.ID, RunnerInputsAck{Delivered: ackIDs}))
		e.ok(e.RunnerEnd(ctx, f.ra, msgJob.ID, RunnerEndInput{Attempt: 1, Outcome: "done"}))

		// stopped via RunnerEnd -> notes waiting message, no auto follow-up.
		is3 := e.issue("Stopped with input", IssueInput{AssigneeID: &f.bot.UserID})
		p3 := f.poll("inst-A", nil, 1)
		j3 := p3.Jobs[0].ID
		f.poll("inst-A", []RunnerRunningRef{{Job: j3, Attempt: 1}}, 0)
		must(e.MessageJob(ctx, e.owner, j3, "still waiting"))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, j3, RunnerEndInput{Attempt: 1, Outcome: "stopped"}))
		if jobs := must(e.IssueJobs(ctx, e.owner, is3.ID))(t); len(jobs) != 1 || jobs[0].State != jobStopped || !strings.Contains(jobs[0].Detail, "1 message waiting") {
			t.Fatalf("stopped job should note 1 waiting message without auto follow-up: %+v", jobs)
		}
	})
}

func TestRunnerMissingAndGoneRunner(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)

		e.issue("Missing runner", IssueInput{AssigneeID: &f.bot.UserID})
		p := f.poll("inst-A", nil, 1)
		jID := p.Jobs[0].ID
		k := p.Jobs[0].Key
		f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)

		f.now = f.now.Add(16 * time.Minute)
		got16 := must(e.Job(ctx, e.owner, jID))(t)
		if got16.State != jobRunning || !got16.RunnerAway {
			t.Fatalf("expected running job with runner_away after 15m, got %+v", got16)
		}

		f.now = f.now.Add(24 * time.Hour)
		e.ok(e.CleanUp(ctx))
		got24 := must(e.Job(ctx, e.owner, jID))(t)
		if got24.State != jobWaiting || !strings.Contains(got24.Detail, "24 hours") {
			t.Fatalf("expected waiting job after 24h cleanup, got %+v", got24)
		}
		e.refused(skip(e.KeyActor(ctx, k, "mcp", "")), "bad_key")
	})
}

func TestRunnerProgramModelsSanitizedAndOldRunnerCompatible(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("ModelBox", worksForOwner)

		many := make([]RunnerModel, 0, maxRunnerModels+10)
		many = append(many,
			RunnerModel{ID: strings.Repeat("x", maxRunnerModelID+5), Label: "too long"},
			RunnerModel{ID: "opus\x00\u202e", Label: "Opus\n5.6\x07", Efforts: []string{"LOW", "low", "max"}, Default: true},
		)
		for i := range maxRunnerModels + 5 {
			many = append(many, RunnerModel{ID: fmt.Sprintf("m-%d", i), Label: strings.Repeat("L", maxRunnerModelLabel+20)})
		}
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance: "inst-models",
			Platform: "linux/amd64",
			Programs: map[string]RunnerProgram{
				"claude code": {Version: "2.1.358", SignedIn: true, Models: many},
				"codex":       {Version: "0.180.0", SignedIn: true},
			},
			Free: 1,
		}))(t)

		runners := must(e.Runners(ctx, e.owner))(t)
		var got Runner
		for _, r := range runners {
			if r.ID == f.runner.ID {
				got = r
				break
			}
		}
		cc := got.Programs["claude code"]
		if !cc.SignedIn || len(cc.Models) != maxRunnerModels {
			t.Fatalf("expected signed in with %d capped models, got %d (%+v)", maxRunnerModels, len(cc.Models), cc)
		}
		if cc.Models[0].ID != "opus" || cc.Models[0].Label != "Opus 5.6" || !cc.Models[0].Default {
			t.Fatalf("expected sanitized first model, got %+v", cc.Models[0])
		}
		if len(cc.Models[1].Label) > maxRunnerModelLabel {
			t.Fatalf("expected truncated label, got len=%d", len(cc.Models[1].Label))
		}
		codex := got.Programs["codex"]
		if !codex.SignedIn || len(codex.Models) != 0 {
			t.Fatalf("older runner without models should keep working: %+v", codex)
		}
	})
}

func TestRunnerPollLoadRunnerErrors(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		other := e.join("Mia Member", "member")
		in := RunnerPollInput{Instance: "inst-err", Free: 1}
		_, seq, _, _, _, err := e.beginPollWith(ctx, f.ra, in, "", "", false)
		e.ok(err)

		checkUnauthorized := func(name string, err error) {
			t.Helper()
			status, code, _ := StatusOf(err)
			if status != http.StatusUnauthorized || code != "bad_key" {
				t.Fatalf("%s: got %d %q (%v), want 401 bad_key", name, status, code, err)
			}
		}

		// Missing runner: beginPollWith stays 401 bad_key, pollStepWith marks stale.
		missingRA := RunnerActor{RunnerID: "missing-runner", UserID: e.owner.UserID}
		_, _, _, _, _, err = e.beginPollWith(ctx, missingRA, in, "", "", false)
		checkUnauthorized("beginPollWith missing runner", err)
		if _, _, stale, err := e.pollStepWith(ctx, missingRA, seq, false, false, in, nil); err != nil || !stale {
			t.Fatalf("pollStepWith missing runner: got stale=%v err=%v, want stale=true err=nil", stale, err)
		}

		// Wrong owner: both stay 401 bad_key.
		wrongOwnerRA := RunnerActor{RunnerID: f.runner.ID, UserID: other.UserID}
		_, _, _, _, _, err = e.beginPollWith(ctx, wrongOwnerRA, in, "", "", false)
		checkUnauthorized("beginPollWith wrong owner", err)
		_, _, _, err = e.pollStepWith(ctx, wrongOwnerRA, seq, false, false, in, nil)
		checkUnauthorized("pollStepWith wrong owner", err)

		// Context canceled inside loadRunner (2nd s.clock call, after Tx begun and Lock ran).
		origClock := e.clock
		defer func() { e.clock = origClock }()
		for _, tc := range []struct {
			name string
			run  func(context.Context) (bool, error)
		}{
			{"beginPollWith", func(c context.Context) (bool, error) {
				_, _, _, _, _, err := e.beginPollWith(c, f.ra, in, "", "", false)
				return false, err
			}},
			{"pollStepWith", func(c context.Context) (bool, error) {
				_, _, stale, err := e.pollStepWith(c, f.ra, seq, false, false, in, nil)
				return stale, err
			}},
		} {
			cctx, cancel := context.WithCancel(ctx)
			defer cancel()
			calls := 0
			e.clock = func() time.Time {
				calls++
				if calls == 2 {
					cancel()
				}
				return f.now
			}
			stale, err := tc.run(cctx)
			if calls != 2 || !errors.Is(cctx.Err(), context.Canceled) {
				t.Fatalf("%s: expected cancel inside loadRunner (calls=%d, ctx.Err=%v, err=%v)", tc.name, calls, cctx.Err(), err)
			}
			if stale || !errors.Is(err, context.Canceled) {
				t.Fatalf("%s canceled in loadRunner: got stale=%v err=%v, want stale=false context.Canceled", tc.name, stale, err)
			}
		}

		// Real database error inside loadRunner (runner_program_states is queried only in loadRunnerStateAt).
		e.clock = origClock
		e.sql(`ALTER TABLE runner_program_states RENAME TO runner_program_states_gone`)
		for _, tc := range []struct {
			name string
			run  func(context.Context) (bool, error)
		}{
			{"beginPollWith", func(c context.Context) (bool, error) {
				_, _, _, _, _, err := e.beginPollWith(c, f.ra, in, "", "", false)
				return false, err
			}},
			{"pollStepWith", func(c context.Context) (bool, error) {
				_, _, stale, err := e.pollStepWith(c, f.ra, seq, false, false, in, nil)
				return stale, err
			}},
		} {
			stale, err := tc.run(ctx)
			status, code, _ := StatusOf(err)
			if stale || status != http.StatusInternalServerError || code != "internal" {
				t.Fatalf("%s DB error in loadRunner: got stale=%v %d %q (%v), want stale=false 500 internal", tc.name, stale, status, code, err)
			}
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), "runner_program_states") {
				t.Fatalf("%s DB error lost original cause: %v", tc.name, err)
			}
		}
	})
}

func TestHandoffJobDeletedRunnerAndFaults(t *testing.T) {
	t.Run("deleted runner", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("GoneBox", worksForOwner)
			is := e.issue("Queued job", IssueInput{AssigneeID: &f.bot.UserID})
			j := f.jobID(is.ID)

			in := RunnerPollInput{Instance: "inst-A", Version: "2.7.1", Platform: "darwin/arm64", Free: 1}
			_, seq, _, err := e.beginPoll(ctx, f.ra, in, `{}`)
			e.ok(err)

			e.ok(e.DeleteRunner(ctx, e.owner, f.runner.ID))
			_, _, handed, _, stale, err := e.handoffJob(ctx, f.ra, seq, f.now.UnixMilli(), j, 2, map[string]runningEntry{})
			if err != nil || !stale || handed {
				t.Fatalf("expected deleted runner handoff to end stale without error, got handed=%v stale=%v err=%v", handed, stale, err)
			}
		})
	})

	t.Run("loadRunner faults", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("FaultBox", worksForOwner)
			is := e.issue("Queued job", IssueInput{AssigneeID: &f.bot.UserID})
			j := f.jobID(is.ID)

			in := RunnerPollInput{Instance: "inst-A", Version: "2.7.1", Platform: "darwin/arm64", Free: 1}
			_, seq, _, err := e.beginPoll(ctx, f.ra, in, `{}`)
			e.ok(err)

			cctx, cancel := context.WithCancel(ctx)
			defer cancel()
			origClock := e.clock
			defer func() { e.clock = origClock }()
			calls := 0
			e.clock = func() time.Time {
				calls++
				if calls == 1 {
					cancel()
				}
				return origClock()
			}
			_, _, handed, _, stale, err := e.handoffJob(cctx, f.ra, seq, f.now.UnixMilli(), j, 2, map[string]runningEntry{})
			e.clock = origClock
			if calls != 1 || !errors.Is(cctx.Err(), context.Canceled) {
				t.Fatalf("expected cancel inside loadRunner, got calls=%d ctxErr=%v", calls, cctx.Err())
			}
			if !errors.Is(err, context.Canceled) || stale || handed {
				t.Fatalf("expected context.Canceled from handoffJob, got handed=%v stale=%v err=%v", handed, stale, err)
			}

			e.sql(`ALTER TABLE runner_program_states RENAME TO runner_program_states_gone`)
			_, _, handed, _, stale, err = e.handoffJob(ctx, f.ra, seq, f.now.UnixMilli(), j, 2, map[string]runningEntry{})
			if err == nil || errors.Is(err, errNotFound) || stale || handed {
				t.Fatalf("expected database error from handoffJob, got handed=%v stale=%v err=%v", handed, stale, err)
			}
		})
	})
}

func TestQueueRunnerJobsSkipsDeletedIssue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("QueueBox", worksForOwner)
		live := e.issue("Live issue", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, live.ID)

		goneID := store.NewID()
		gone := &notice{
			Event: Event{
				ID:          store.NewID(),
				WorkspaceID: e.ws.ID,
				ProjectID:   &e.p.ID,
				IssueID:     &goneID,
				Kind:        "agent.assigned",
				NewValue:    &f.bot.UserID,
			},
			kind: "agent.assigned",
			by:   e.owner,
		}
		alive := &notice{
			Event: Event{
				ID:          store.NewID(),
				WorkspaceID: e.ws.ID,
				ProjectID:   &e.p.ID,
				IssueID:     &live.ID,
				Kind:        "agent.assigned",
				NewValue:    &f.bot.UserID,
			},
			kind: "agent.assigned",
			by:   e.owner,
		}
		// Pre-populated places mirrors queueWebhooks when the first issue is deleted before loadIssue.
		places := map[*notice]place{
			gone: {WorkspaceID: e.ws.ID, ProjectID: &e.p.ID, Key: e.p.Key, AssigneeID: &f.bot.UserID},
		}
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.queueRunnerJobs(ctx, q, []*notice{gone, alive}, places)
		}))

		var jobs int
		e.ok(e.DB.Q().Get(ctx, &jobs, `SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND agent_id = ?`, live.ID, f.bot.UserID))
		if jobs != 1 {
			t.Fatalf("expected job queued for live issue after deleted issue was skipped, got %d", jobs)
		}
	})
}

func TestAgentSelfAssignWithActiveJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("SelfBox", worksForOwner)

		isMain := e.issue("Main issue", IssueInput{AssigneeID: &f.bot.UserID})
		mainJobID := f.jobID(isMain.ID)
		p1 := f.poll("inst-self", nil, 2)
		if len(p1.Jobs) != 1 || p1.Jobs[0].ID != mainJobID {
			t.Fatalf("expected main job handed out, got %+v", p1.Jobs)
		}
		mainJob := p1.Jobs[0]
		f.poll("inst-self", []RunnerRunningRef{{Job: mainJob.ID, Attempt: mainJob.Attempt}}, 2)
		jobKey := must(e.KeyActor(ctx, mainJob.Key, "mcp", ""))(t)

		checkHeld := func(label, issueID string, wantJobs int) {
			t.Helper()
			d := e.load(issueID)
			if deref(d.AssigneeID) != f.bot.UserID {
				t.Fatalf("%s: expected assignee %s, got %q", label, f.bot.UserID, deref(d.AssigneeID))
			}
			if deref(d.AgentState) != agentWorking {
				t.Fatalf("%s: expected agent_state=%q, got %q", label, agentWorking, deref(d.AgentState))
			}
			if d.ClaimedAt == nil || deref(d.ClaimedKeyID) != jobKey.KeyID {
				t.Fatalf("%s: expected claimed_at and claimed_key_id=%q, got at=%v key=%q", label, jobKey.KeyID, d.ClaimedAt, deref(d.ClaimedKeyID))
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind IN ('agent.approval_needed', 'agent.assigned')`, issueID); n != 0 {
				t.Fatalf("%s: expected no approval/assigned events, got %d", label, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, issueID); n != wantJobs {
				t.Fatalf("%s: expected %d job(s), got %d", label, wantJobs, n)
			}
		}

		// 1. Active job clears assignee on its own issue and assigns it back to itself.
		e.sql(`DELETE FROM events WHERE issue_id = ? AND kind = 'agent.assigned'`, isMain.ID)
		must(e.UpdateIssue(ctx, jobKey, isMain.ID, IssueInput{AssigneeID: ptr("")}))(t)
		if got := e.load(isMain.ID).AssigneeID; got != nil {
			t.Fatalf("expected unassigned before self-assign, got %q", *got)
		}
		must(e.UpdateIssue(ctx, jobKey, isMain.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		checkHeld("self-assign own active issue", isMain.ID, 1)
		if pCheck := f.poll("inst-self", []RunnerRunningRef{{Job: mainJob.ID, Attempt: mainJob.Attempt}}, 2); len(pCheck.Stop) != 0 || len(pCheck.Jobs) != 0 {
			t.Fatalf("expected running job to continue without second job, got stop=%+v jobs=%+v", pCheck.Stop, pCheck.Jobs)
		}
		var mainState string
		e.ok(e.DB.Q().Get(ctx, &mainState, `SELECT state FROM agent_jobs WHERE id = ?`, mainJob.ID))
		if mainState != jobRunning {
			t.Fatalf("expected main job still running, got %q", mainState)
		}

		// 2. Assigning another unassigned issue to itself holds it as working without a second job.
		isOther := e.issue("Other unassigned", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isOther.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		checkHeld("self-assign other issue", isOther.ID, 0)

		// 3. ClaimIssue on an unassigned issue goes through assignAgent and also holds it as working.
		isClaim := e.issue("Claim unassigned", IssueInput{})
		claimed := must(e.ClaimIssue(ctx, jobKey, isClaim.ID, ClaimInput{}))(t)
		if claimed.Issue.StatusID != e.p.status("In Progress") {
			t.Fatalf("expected In Progress after claim, got status %s", claimed.Issue.StatusID)
		}
		checkHeld("claim unassigned issue", isClaim.ID, 0)

		// ClaimIssue on an issue already assigned to the agent also holds it as working.
		isAlready := e.issue("Already assigned", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isAlready.ID)
		e.sql(`DELETE FROM events WHERE issue_id = ? AND kind = 'agent.assigned'`, isAlready.ID)
		must(e.ClaimIssue(ctx, jobKey, isAlready.ID, ClaimInput{}))(t)
		checkHeld("claim already assigned issue", isAlready.ID, 0)

		// 4. Creating a sub-issue assigned to itself holds it as working without a second job.
		isSub := must(e.CreateIssue(ctx, jobKey, e.p.ID, IssueInput{
			Title:      ptr("Sub for self"),
			ParentID:   &isMain.ID,
			AssigneeID: &f.bot.UserID,
		}))(t)
		checkHeld("create sub-issue for self", isSub.ID, 0)

		// 5. Reassigning from another agent releases the old waiting state, holding question, and queued job.
		otherBot := e.agent(e.owner, "OtherBot")
		isStolen := e.issue("Held by other", IssueInput{AssigneeID: &otherBot.UserID})
		stolenQ := must(e.AskQuestion(ctx, otherBot, isStolen.ID, QuestionInput{Body: "Which way?", Options: []string{"A", "B"}}))(t)
		e.sql(`DELETE FROM events WHERE issue_id = ? AND kind = 'agent.assigned'`, isStolen.ID)
		must(e.UpdateIssue(ctx, jobKey, isStolen.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		checkHeld("reassign waiting issue to self", isStolen.ID, 0)
		var qState, qReason string
		e.ok(e.DB.Q().Get(ctx, &qState, `SELECT state FROM questions WHERE id = ?`, stolenQ.ID))
		e.ok(e.DB.Q().Get(ctx, &qReason, `SELECT COALESCE(closed_reason, '') FROM questions WHERE id = ?`, stolenQ.ID))
		if qState != "closed" || qReason != closedIssueTaken {
			t.Fatalf("expected holding question closed with %q, got state=%q reason=%q", closedIssueTaken, qState, qReason)
		}

		// 6. With works_for=members, an active job still skips queuing a second job on self-assign.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, MaxMinutes: 60, Enabled: true,
		}))(t)
		isMem := e.issue("Members mode self-assign", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isMem.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		checkHeld("self-assign under works_for=members", isMem.ID, 0)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForOwner, MaxMinutes: 60, Enabled: true,
		}))(t)

		// 7. Without a running job in the project, self-assign and claim still ask for approval.
		checkNeedsApproval := func(label, issueID string) {
			t.Helper()
			if got := deref(e.load(issueID).AgentState); got != agentNeedsApproval {
				t.Fatalf("%s: expected %q, got %q", label, agentNeedsApproval, got)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.approval_needed'`, issueID); n != 1 {
				t.Fatalf("%s: expected 1 agent.approval_needed event, got %d", label, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, issueID); n != 0 {
				t.Fatalf("%s: expected 0 jobs, got %d", label, n)
			}
		}

		isNoJob := e.issue("No active job update", IssueInput{})
		must(e.UpdateIssue(ctx, f.bot, isNoJob.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		checkNeedsApproval("no active job update", isNoJob.ID)

		isNoJobClaim := e.issue("No active job claim", IssueInput{})
		must(e.ClaimIssue(ctx, f.bot, isNoJobClaim.ID, ClaimInput{}))(t)
		checkNeedsApproval("no active job claim", isNoJobClaim.ID)

		otherProj := e.project("Second", "SEC")
		must(e.UpdateProject(ctx, e.owner, otherProj.ID, ProjectInput{AgentsRun: ptr(true)}))(t)
		isOtherProj := must(e.CreateIssue(ctx, e.owner, otherProj.ID, IssueInput{Title: ptr("Other project")}))(t)
		crossKey := jobKey
		crossKey.Projects = []string{e.p.ID, otherProj.ID}
		must(e.UpdateIssue(ctx, crossKey, isOtherProj.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		checkNeedsApproval("active job in different project", isOtherProj.ID)

		// 8. Project agent_approval still requires approval even with an active job in the project.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
		isProjApp := e.issue("Project approval update", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isProjApp.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		checkNeedsApproval("project agent_approval update", isProjApp.ID)
		isProjAppClaim := e.issue("Project approval claim", IssueInput{})
		e.refused(skip(e.ClaimIssue(ctx, jobKey, isProjAppClaim.ID, ClaimInput{})), "approval_needed")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(false)}))(t)

		// 9. Outside issues still require approval even with an active job in the project.
		isOut := e.issue("Outside update", IssueInput{})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, isOut.ID)
		must(e.UpdateIssue(ctx, jobKey, isOut.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		checkNeedsApproval("outside issue update", isOut.ID)
		isOutClaim := e.issue("Outside claim", IssueInput{})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, isOutClaim.ID)
		e.refused(skip(e.ClaimIssue(ctx, jobKey, isOutClaim.ID, ClaimInput{})), "approval_needed")

		// 10. A paused agent stays stopped even if its job row has not been canceled yet.
		isPaused := e.issue("Paused self-assign", IssueInput{})
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, f.now.UnixMilli(), f.bot.UserID)
		must(e.UpdateIssue(ctx, jobKey, isPaused.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		if got := deref(e.load(isPaused.ID).AgentState); got != agentStopped {
			t.Fatalf("paused agent self-assign: expected %q, got %q", agentStopped, got)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ?`, isPaused.ID); n != 0 {
			t.Fatalf("paused agent self-assign: expected 0 jobs, got %d", n)
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, f.bot.UserID)

		// 11. An ended job key can no longer self-assign without approval.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, f.now.UnixMilli(), mainJob.ID)
		isEnded := e.issue("Ended job self-assign", IssueInput{})
		must(e.UpdateIssue(ctx, jobKey, isEnded.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		checkNeedsApproval("ended job update", isEnded.ID)
	})
}

func TestRepeatedJobStepsKeepSequenceAndWarnOnConflict(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("RepeatBox", worksForOwner)
		is := e.issue("Repeated job", IssueInput{AssigneeID: &f.bot.UserID})
		jID := f.jobID(is.ID)

		var logs bytes.Buffer
		prevLog := e.Log
		e.Log = slog.New(slog.NewTextHandler(&logs, nil))
		defer func() { e.Log = prevLog }()

		p1 := f.poll("inst-A", nil, 1)
		if len(p1.Jobs) != 1 || p1.Jobs[0].Attempt != 1 || p1.Jobs[0].NextSeq != 1 {
			t.Fatalf("expected attempt 1 with next_seq 1, got %+v", p1.Jobs)
		}
		f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 1}}, 0)

		// Attempt 1 writes seq 1 (server fills At) and seq 2.
		e.ok(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{
			{Seq: 1, Kind: "text", Title: "First title", Body: "First body", At: 0},
			{Seq: 2, Kind: "tool", Title: "Second title", Body: "Second body", At: f.now.UnixMilli() + 1, MS: 15},
		}}))
		// Repeating the same step with a different timestamp stays stored once and logs nothing.
		e.ok(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{
			{Seq: 1, Kind: "text", Title: "First title", Body: "First body", At: f.now.UnixMilli() + 999},
		}}))
		if logs.Len() != 0 {
			t.Fatalf("expected no warning for idempotent repeat, got %q", logs.String())
		}

		// Re-queue after a limit wait and hand out attempt 2.
		until := f.now.Add(30 * time.Minute).UnixMilli()
		e.ok(e.RunnerEnd(ctx, f.ra, jID, RunnerEndInput{Attempt: 1, Outcome: "limit", Until: &until}))
		f.now = f.now.Add(31 * time.Minute)
		p2 := f.poll("inst-A", nil, 1)
		if len(p2.Jobs) != 1 || p2.Jobs[0].Attempt != 2 || p2.Jobs[0].NextSeq != 3 {
			t.Fatalf("expected attempt 2 with next_seq 3, got %+v", p2.Jobs)
		}
		f.poll("inst-A", []RunnerRunningRef{{Job: jID, Attempt: 2}}, 0)

		// Attempt 2 starts from the server's next_seq; both attempts remain visible in order.
		next := p2.Jobs[0].NextSeq
		e.ok(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 2, Steps: []RunnerStepInput{
			{Seq: next, Kind: "text", Title: "Third title", Body: "Third body", At: f.now.UnixMilli()},
			{Seq: next + 1, Kind: "text", Title: "Fourth title", Body: "Fourth body", At: f.now.UnixMilli() + 1},
		}}))
		steps := must(e.JobSteps(ctx, e.owner, jID, -1))(t)
		if len(steps) != 4 {
			t.Fatalf("expected 4 steps across both attempts, got %d: %+v", len(steps), steps)
		}
		want := []struct {
			seq     int64
			attempt int64
			title   string
		}{
			{1, 1, "First title"},
			{2, 1, "Second title"},
			{3, 2, "Third title"},
			{4, 2, "Fourth title"},
		}
		for i, w := range want {
			if steps[i].Seq != w.seq || steps[i].Attempt != w.attempt || steps[i].Title != w.title {
				t.Fatalf("step %d = %+v, want seq=%d attempt=%d title=%q", i, steps[i], w.seq, w.attempt, w.title)
			}
		}

		// Two conflicts (sent out of order) plus one exact repeat emit one warning without title or body.
		logs.Reset()
		e.ok(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 2, Steps: []RunnerStepInput{
			{Seq: 2, Kind: "tool", Title: "Secret title A", Body: "Secret body A", MS: 15},
			{Seq: 1, Kind: "text", Title: "Secret title B", Body: "Secret body B"},
			{Seq: 3, Kind: "text", Title: "Third title", Body: "Third body"},
		}}))
		gotLog := logs.String()
		if n := strings.Count(gotLog, "level=WARN"); n != 1 {
			t.Fatalf("expected 1 warning for conflicting batch, got %d: %q", n, gotLog)
		}
		for _, wantSub := range []string{"job=" + jID, "attempt=2", "count=2", "first_seq=1"} {
			if !strings.Contains(gotLog, wantSub) {
				t.Fatalf("warning missing %q: %q", wantSub, gotLog)
			}
		}
		for _, secret := range []string{"Secret title", "Secret body", "First title", "First body", "Second title", "Second body", "Third title", "Third body"} {
			if strings.Contains(gotLog, secret) {
				t.Fatalf("warning leaked step content %q: %q", secret, gotLog)
			}
		}

		// Same attempt with different content also warns.
		logs.Reset()
		e.ok(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 2, Steps: []RunnerStepInput{
			{Seq: 3, Kind: "text", Title: "Changed third", Body: "Changed body"},
		}}))
		gotLog = logs.String()
		if strings.Count(gotLog, "level=WARN") != 1 || !strings.Contains(gotLog, "count=1") || !strings.Contains(gotLog, "first_seq=3") {
			t.Fatalf("expected 1 warning for same-attempt conflict, got %q", gotLog)
		}
		if strings.Contains(gotLog, "Changed third") || strings.Contains(gotLog, "Changed body") {
			t.Fatalf("warning leaked step content: %q", gotLog)
		}

		// Different attempt with identical content still warns.
		logs.Reset()
		e.ok(e.RunnerSteps(ctx, f.ra, jID, RunnerStepsInput{Attempt: 2, Steps: []RunnerStepInput{
			{Seq: 1, Kind: "text", Title: "First title", Body: "First body"},
		}}))
		gotLog = logs.String()
		if strings.Count(gotLog, "level=WARN") != 1 || !strings.Contains(gotLog, "count=1") || !strings.Contains(gotLog, "first_seq=1") {
			t.Fatalf("expected 1 warning for cross-attempt identical conflict, got %q", gotLog)
		}

		// Stored rows keep their original content.
		stepsAfter := must(e.JobSteps(ctx, e.owner, jID, -1))(t)
		if len(stepsAfter) != 4 || stepsAfter[0].Title != "First title" || stepsAfter[0].Attempt != 1 || stepsAfter[1].Title != "Second title" || stepsAfter[2].Title != "Third title" {
			t.Fatalf("stored steps were modified on conflict: %+v", stepsAfter)
		}

		// A job with only seq 0 hands out next_seq 1 on retry.
		e.ok(e.RunnerEnd(ctx, f.ra, jID, RunnerEndInput{Attempt: 2, Outcome: "done"}))
		isZero := e.issue("Seq zero job", IssueInput{AssigneeID: &f.bot.UserID})
		jZero := f.jobID(isZero.ID)
		pZ1 := f.poll("inst-A", nil, 1)
		if len(pZ1.Jobs) != 1 || pZ1.Jobs[0].ID != jZero || pZ1.Jobs[0].NextSeq != 1 {
			t.Fatalf("expected seq-zero job handed out with next_seq 1, got %+v", pZ1.Jobs)
		}
		f.poll("inst-A", []RunnerRunningRef{{Job: jZero, Attempt: 1}}, 0)
		e.ok(e.RunnerSteps(ctx, f.ra, jZero, RunnerStepsInput{Attempt: 1, Steps: []RunnerStepInput{
			{Seq: 0, Kind: "text", Title: "Zero", Body: "Zero body"},
		}}))
		untilZero := f.now.Add(30 * time.Minute).UnixMilli()
		e.ok(e.RunnerEnd(ctx, f.ra, jZero, RunnerEndInput{Attempt: 1, Outcome: "limit", Until: &untilZero}))
		f.now = f.now.Add(31 * time.Minute)
		pZ2 := f.poll("inst-A", nil, 1)
		if len(pZ2.Jobs) != 1 || pZ2.Jobs[0].ID != jZero || pZ2.Jobs[0].Attempt != 2 || pZ2.Jobs[0].NextSeq != 1 {
			t.Fatalf("expected seq-zero retry attempt 2 with next_seq 1, got %+v", pZ2.Jobs)
		}
	})
}

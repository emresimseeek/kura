package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func setupTeamIdleFixture(t *testing.T, e *env) (f *runnerFixture, leadNodeID string, coder1, coder2 Actor) {
	t.Helper()
	ctx := t.Context()
	f = e.runnerSetup("IdleBox", worksForMembers)
	f.poll("inst-idle", nil, 1)
	leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
		Role: "Lead", Duty: dutyDivides, AgentID: f.bot.UserID,
	}))(t)
	mkCoder := func(name string) Actor {
		ag := e.runnerAgent(e.owner, name)
		must(e.SetAgentSetup(ctx, e.owner, ag.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", Duty: dutyWorks, AgentID: ag.UserID, ParentID: &leadNode.ID,
		}))(t)
		return ag
	}
	return f, leadNode.ID, mkCoder("Coder-1"), mkCoder("Coder-2")
}

func TestLeadTeamIdleStallRebuilt(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f, _, coder1, coder2 := setupTeamIdleFixture(t, e)
		base := time.Date(2026, 12, 30, 16, 17, 0, 0, time.UTC)
		f.now = base
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)

		// Email enabled on owner to verify Needs you sends no mail.
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		e.sql(`UPDATE users SET email_verified_at = 1 WHERE id = ?`, e.owner.UserID)
		must(e.SetNotificationSettings(ctx, e.owner, NotificationSettingsInput{Email: ptr(true)}))(t)

		manager := e.join("Mina", "member", e.p.ID)
		must(e.SetProjectMember(ctx, e.owner, e.p.ID, manager.UserID, "lead"))(t)
		viewer := e.join("Vik", "viewer", e.p.ID)

		// Root blocker waits until next day 14:00 UTC.
		waitUntil := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)
		root := e.issue("Root blocker", IssueInput{AssigneeID: &coder1.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, root.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, not_before, created_at)
			VALUES ('job-root', ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?, ?)`,
			coder1.UserID, root.ID, e.p.ID, f.runner.ID, waitUntil.UnixMilli(), base.UnixMilli())

		// 9 planned issues queued for coders: 6 directly blocked by root, 3 transitively via mid.
		var midID string
		for i := range 9 {
			assignee := coder1.UserID
			if i%2 == 1 {
				assignee = coder2.UserID
			}
			is := e.issue(fmt.Sprintf("Queued %d", i), IssueInput{AssigneeID: &assignee})
			if i == 0 {
				midID = is.ID
			}
			blockerID := root.ID
			if i >= 6 {
				blockerID = midID
			}
			must(e.LinkIssue(ctx, e.owner, blockerID, "blocks", is.ID))(t)
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
				fmt.Sprintf("job-q-%d", i), assignee, is.ID, e.p.ID, f.runner.ID, base.UnixMilli()+int64(i))
		}

		advance := func(d time.Duration) {
			f.now = base.Add(d)
			e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)
			e.ok(e.SweepLeadWatch(ctx, f.now))
		}

		// At t0: existing checkWaitingForLeader stays silent (WaitingCount > 0), and team idle starts tracking.
		advance(0)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind IN (?, ?)`, jobReasonLeadWaiting, jobReasonLeadTeamIdle); n != 0 {
			t.Fatalf("expected 0 lead messages at t0, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_team_idle_agents WHERE project_id = ?`, e.p.ID); n != 2 {
			t.Fatalf("expected 2 tracked idle working agents, got %d", n)
		}

		// At 29m: still silent.
		advance(29 * time.Minute)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle); n != 0 {
			t.Fatalf("expected 0 messages at 29m, got %d", n)
		}

		// At 30m: exactly one message naming both coders and root holding 9 issues until 14:00 UTC.
		advance(30 * time.Minute)
		var msgs []string
		e.ok(e.DB.Q().Select(ctx, &msgs, `SELECT body FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle))
		if len(msgs) != 1 {
			t.Fatalf("expected 1 lead_team_idle message at 30m, got %d", len(msgs))
		}
		msg := msgs[0]
		for _, want := range []string{
			"Coder-1", "Coder-2",
			root.Key + " holds 9 issues; nothing works on it until 2026-12-31 14:00 UTC",
			"real dependency or only an order",
			"delete_task_relation",
			"backlog",
			"team_idle_hold",
		} {
			if !strings.Contains(msg, want) {
				t.Fatalf("message missing %q:\n%s", want, msg)
			}
		}

		// Within 4h: no second message.
		advance(2*time.Hour + 29*time.Minute)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle); n != 1 {
			t.Fatalf("expected still 1 message within 4h, got %d", n)
		}
		if needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t); slices.ContainsFunc(needs.Agents, func(an AgentNeed) bool { return an.Kind == "team_idle" }) {
			t.Fatalf("expected no team_idle in NeedsYou before 2h after message, got %+v", needs.Agents)
		}

		// At 2h30m (2h after message): escalates to NeedsYou for owner & manager, not viewer, with no mail.
		advance(2*time.Hour + 30*time.Minute)
		ownerNeeds := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		if !slices.ContainsFunc(ownerNeeds.Agents, func(an AgentNeed) bool {
			return an.Kind == "team_idle" && an.ProjectID == e.p.ID && an.IssueKey == root.Key && strings.Contains(an.Reason, root.Key+" holds 9 issues")
		}) {
			t.Fatalf("expected team_idle in owner NeedsYou, got %+v", ownerNeeds.Agents)
		}
		mgrNeeds := must(e.NeedsYou(ctx, manager, e.ws.ID))(t)
		if !slices.ContainsFunc(mgrNeeds.Agents, func(an AgentNeed) bool { return an.Kind == "team_idle" }) {
			t.Fatalf("expected team_idle in manager NeedsYou, got %+v", mgrNeeds.Agents)
		}
		viewerNeeds := must(e.NeedsYou(ctx, viewer, e.ws.ID))(t)
		if len(viewerNeeds.Agents) != 0 {
			t.Fatalf("expected empty Agents in viewer NeedsYou, got %+v", viewerNeeds.Agents)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications WHERE mail_waits = TRUE`); n != 0 {
			t.Fatalf("expected 0 mail_waits notifications, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notification_mails`); n != 0 {
			t.Fatalf("expected 0 notification_mails rows, got %d", n)
		}

		// At 4h30m (4h after first message): second message goes out, NeedsYou stays open.
		advance(4*time.Hour + 30*time.Minute)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle); n != 2 {
			t.Fatalf("expected 2 messages after 4h cooldown, got %d", n)
		}
		if needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t); !slices.ContainsFunc(needs.Agents, func(an AgentNeed) bool { return an.Kind == "team_idle" }) {
			t.Fatalf("expected team_idle to stay in NeedsYou after reminder, got %+v", needs.Agents)
		}

		// Resolving the blocker makes queued jobs startable and clears NeedsYou.
		e.sql(`UPDATE issues SET resolved_at = ? WHERE id = ?`, f.now.UnixMilli(), root.ID)
		e.sql(`UPDATE agent_jobs SET not_before = NULL WHERE id = 'job-root'`)
		advance(4*time.Hour + 31*time.Minute)
		if needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t); slices.ContainsFunc(needs.Agents, func(an AgentNeed) bool { return an.Kind == "team_idle" }) {
			t.Fatalf("expected team_idle cleared once root blocker resolved, got %+v", needs.Agents)
		}
	})
}

func TestLeadTeamIdleExclusionsOpenWorkAndReset(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f, _, coder1, coder2 := setupTeamIdleFixture(t, e)
		base := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
		advance := func(d time.Duration) {
			f.now = base.Add(d)
			e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)
			e.ok(e.SweepLeadWatch(ctx, f.now))
		}

		// Pause coder1, leave coder2 without open work -> no timers for paused coder1, no message with no open work.
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, base.UnixMilli(), coder1.UserID)
		// Backlog issue NOT in a planned release and an unassigned epic do NOT count as open work.
		e.issue("Plain backlog", IssueInput{StatusID: ptr(e.p.status("Backlog"))})
		e.issue("Umbrella epic", IssueInput{TypeID: ptr(e.p.kind("Epic"))})
		advance(0)
		advance(40 * time.Minute)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle); n != 0 {
			t.Fatalf("expected 0 messages with no open work, got %d", n)
		}

		// Unpause coder1 but put it at daily token limit; put coder2 offline on another runner.
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, coder1.UserID)
		e.sql(`UPDATE agent_setups SET max_day_tokens = 100 WHERE agent_id = ?`, coder1.UserID)
		usedIs := e.issue("Used tokens", IssueInput{AssigneeID: &coder1.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, usedIs.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, tokens_used, created_at, started_at, ended_at)
			VALUES ('job-tok', ?, ?, ?, ?, 'codex', 'assigned', 'done', 1, '', 150, ?, ?, ?)`,
			coder1.UserID, usedIs.ID, e.p.ID, f.runner.ID, base.UnixMilli(), base.UnixMilli(), base.UnixMilli())
		// Put coder2 on a second offline runner.
		code2 := must(e.CreateRunnerCode(ctx, e.owner))(t)
		offRunner := must(e.PairRunner(ctx, PairRunnerInput{Code: code2.Code, Name: "OffBox", Platform: "linux/amd64", Version: "2.6.0"}, "192.0.2.2"))(t)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, base.Add(-10*time.Minute).UnixMilli(), offRunner.Runner.ID)
		must(e.SetAgentSetup(ctx, e.owner, coder2.UserID, AgentSetupInput{
			RunnerID: &offRunner.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		// Add open work (planned unassigned issue).
		unassigned := e.issue("Planned unassigned", IssueInput{})
		advance(41 * time.Minute)
		advance(90 * time.Minute)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle); n != 0 {
			t.Fatalf("expected 0 messages when agents are limited/offline, got %d", n)
		}

		// Clear limit and remove unassigned issue; add a backlog issue in a planned release (kind=fixes).
		e.sql(`UPDATE agent_setups SET max_day_tokens = 0 WHERE agent_id = ?`, coder1.UserID)
		must(e.UpdateIssue(ctx, e.owner, unassigned.ID, IssueInput{StatusID: ptr(e.p.status("Backlog"))}))(t)
		rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.7.0")}))(t)
		relBacklog := e.issue("Planned release backlog", IssueInput{StatusID: ptr(e.p.status("Backlog"))})
		e.sql(`INSERT INTO issue_releases (issue_id, release_id, kind) VALUES (?, ?, 'fixes')`, relBacklog.ID, rel.ID)

		// Verify continuous 30m resets when a job ran between sweeps.
		advance(95 * time.Minute)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at, ended_at)
			VALUES ('job-mid', ?, ?, ?, ?, 'codex', 'assigned', 'done', 1, '', ?, ?, ?)`,
			coder1.UserID, usedIs.ID, e.p.ID, f.runner.ID, base.Add(100*time.Minute).UnixMilli(), base.Add(100*time.Minute).UnixMilli(), base.Add(110*time.Minute).UnixMilli())
		advance(125 * time.Minute) // Only 15m since job-mid ended at 110m.
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle); n != 0 {
			t.Fatalf("expected 0 messages 15m after intermediate job ended, got %d", n)
		}
		advance(140 * time.Minute) // 30m since job-mid ended at 110m.
		var msg string
		e.ok(e.DB.Q().Get(ctx, &msg, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC LIMIT 1`, jobReasonLeadTeamIdle))
		if !strings.Contains(msg, "Coder-1") || !strings.Contains(msg, "1 backlog issue in a planned release") {
			t.Fatalf("unexpected backlog-release message:\n%s", msg)
		}
		if strings.Contains(msg, "Coder-2") {
			t.Fatalf("expected offline Coder-2 omitted from message:\n%s", msg)
		}
	})
}

func TestLeadTeamIdleHoldAndBlockerChange(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f, _, coder1, _ := setupTeamIdleFixture(t, e)
		base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
		f.now = base
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)

		// Validation refusals.
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			TeamIdleHold: &TeamIdleHoldInput{Until: base.Add(time.Hour).Format(time.RFC3339)},
		})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			TeamIdleHold: &TeamIdleHoldInput{Reason: "waiting"},
		})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			TeamIdleHold: &TeamIdleHoldInput{Reason: "waiting", Until: "not-a-time"},
		})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			TeamIdleHold: &TeamIdleHoldInput{Reason: "waiting", Until: base.Add(-time.Minute).Format(time.RFC3339)},
		})), "invalid")
		e.refused(skip(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			TeamIdleHold: &TeamIdleHoldInput{Reason: "waiting", Until: base.Add(15 * 24 * time.Hour).Format(time.RFC3339)},
		})), "invalid")

		// Access control: member and coder agent refused; lead agent job key allowed (even with only canWrite).
		member := e.join("Mem", "member", e.p.ID)
		holdIn := ProjectInput{TeamIdleHold: &TeamIdleHoldInput{Reason: "Waiting on release", Until: base.Add(6 * time.Hour).Format(time.RFC3339)}}
		e.refused(skip(e.UpdateProject(ctx, member, e.p.ID, holdIn)), "forbidden")

		mintJobActor := func(jobID, agentID string, outside bool) Actor {
			_, tok, err := e.DBTxMintJobKey(ctx, agentID, e.p.ID, "job:"+jobID)
			e.ok(err)
			a := must(e.KeyActor(ctx, tok, "mcp", ""))(t)
			a.JobID = jobID
			a.JobOutside = outside
			return a
		}

		// Mint job key for coder1 (owned by workspace owner, so canManage, yet NOT top team lead).
		e.sql(`INSERT INTO agent_jobs (id, agent_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at)
			VALUES ('job-coder-key', ?, ?, ?, 'codex', 'assigned', 'running', 1, '', ?, ?)`,
			coder1.UserID, e.p.ID, f.runner.ID, base.UnixMilli(), base.UnixMilli())
		coderKey := mintJobActor("job-coder-key", coder1.UserID, false)
		e.refused(skip(e.UpdateProject(ctx, coderKey, e.p.ID, holdIn)), "forbidden")
		e.sql(`DELETE FROM agent_jobs WHERE id = 'job-coder-key'`)

		// Lead job key sets hold; combining with Name is still refused for job key (no manage rights for other fields).
		e.sql(`INSERT INTO agent_jobs (id, agent_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at)
			VALUES ('job-lead-key', ?, ?, ?, 'codex', 'assigned', 'running', 1, '', ?, ?)`,
			f.bot.UserID, e.p.ID, f.runner.ID, base.UnixMilli(), base.UnixMilli())
		leadKey := mintJobActor("job-lead-key", f.bot.UserID, false)
		e.refused(skip(e.UpdateProject(ctx, leadKey, e.p.ID, ProjectInput{
			Name:         ptr("Nope"),
			TeamIdleHold: holdIn.TeamIdleHold,
		})), "forbidden")
		must(e.UpdateProject(ctx, leadKey, e.p.ID, holdIn))(t)
		outsideLeadKey := mintJobActor("job-lead-key", f.bot.UserID, true)
		e.refused(skip(e.UpdateProject(ctx, outsideLeadKey, e.p.ID, holdIn)), "outside_scope")
		e.sql(`DELETE FROM agent_jobs WHERE id = 'job-lead-key'`)

		// A member-owned top team lead (only canWrite) can also set and clear team_idle_hold from a job.
		memberLead := e.runnerAgent(e.owner, "MemberLead")
		e.sql(`UPDATE users SET owner_id = ? WHERE id = ?`, member.UserID, memberLead.UserID)
		must(e.CreateTeamNode(ctx, member, e.p.ID, TeamNodeInput{
			Role: "Lead", Duty: dutyDivides, AgentID: memberLead.UserID,
		}))(t)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at)
			VALUES ('job-mlead-key', ?, ?, ?, 'codex', 'assigned', 'running', 1, '', ?, ?)`,
			memberLead.UserID, e.p.ID, f.runner.ID, base.UnixMilli(), base.UnixMilli())
		mLeadKey := mintJobActor("job-mlead-key", memberLead.UserID, false)
		must(e.UpdateProject(ctx, mLeadKey, e.p.ID, holdIn))(t)
		must(e.UpdateProject(ctx, mLeadKey, e.p.ID, ProjectInput{TeamIdleHold: &TeamIdleHoldInput{}}))(t)
		e.sql(`DELETE FROM agent_jobs WHERE id = 'job-mlead-key'`)

		// Setup stall: blockerA holds queued issue.
		blockerA := e.issue("Blocker A", IssueInput{})
		blockerB := e.issue("Blocker B", IssueInput{})
		waiting := e.issue("Waiting", IssueInput{AssigneeID: &coder1.UserID})
		must(e.LinkIssue(ctx, e.owner, blockerA.ID, "blocks", waiting.ID))(t)
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, waiting.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES ('job-w', ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
			coder1.UserID, waiting.ID, e.p.ID, f.runner.ID, base.UnixMilli())

		advance := func(d time.Duration) {
			f.now = base.Add(d)
			e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)
			e.ok(e.SweepLeadWatch(ctx, f.now))
		}

		// Silent while hold is active (even past 30m and 3h).
		advance(0)
		advance(30 * time.Minute)
		advance(3 * time.Hour)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle); n != 0 {
			t.Fatalf("expected 0 messages while hold active, got %d", n)
		}
		if needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t); slices.ContainsFunc(needs.Agents, func(an AgentNeed) bool { return an.Kind == "team_idle" }) {
			t.Fatalf("expected no NeedsYou entry while hold active")
		}

		// Hold expires at 6h -> message goes out naming blockerA.
		advance(6 * time.Hour)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle); n != 1 {
			t.Fatalf("expected 1 message once hold expired, got %d", n)
		}

		// Swap blockerA for blockerB within 4h -> wakes immediately because blocker changed!
		e.sql(`DELETE FROM issue_links WHERE source_id = ? AND target_id = ?`, blockerA.ID, waiting.ID)
		must(e.LinkIssue(ctx, e.owner, blockerB.ID, "blocks", waiting.ID))(t)
		advance(6*time.Hour + 5*time.Minute)
		var msgs []string
		e.ok(e.DB.Q().Select(ctx, &msgs, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at, id`, jobReasonLeadTeamIdle))
		if len(msgs) != 2 || !strings.Contains(msgs[1], blockerB.Key) {
			t.Fatalf("expected 2nd message for different blocker %s, got %d msgs: %v", blockerB.Key, len(msgs), msgs)
		}
	})
}

func TestLeadTeamIdleUnwokenLeadEscalates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f, _, coder1, _ := setupTeamIdleFixture(t, e)
		base := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
		// Pause the lead so it cannot be woken.
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, base.UnixMilli(), f.bot.UserID)

		e.issue("Planned unassigned", IssueInput{})
		advance := func(d time.Duration) {
			f.now = base.Add(d)
			e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)
			e.ok(e.SweepLeadWatch(ctx, f.now))
		}
		_ = coder1
		advance(0)
		advance(30 * time.Minute)
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle); n != 0 {
			t.Fatalf("expected 0 wake messages when lead is paused, got %d", n)
		}
		advance(2*time.Hour + 29*time.Minute)
		if needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t); slices.ContainsFunc(needs.Agents, func(an AgentNeed) bool { return an.Kind == "team_idle" }) {
			t.Fatalf("expected no NeedsYou before 2h since episode_at, got %+v", needs.Agents)
		}
		advance(2*time.Hour + 30*time.Minute)
		if needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t); !slices.ContainsFunc(needs.Agents, func(an AgentNeed) bool { return an.Kind == "team_idle" }) {
			t.Fatalf("expected unwoken paused lead stall to escalate to NeedsYou at 2h30m, got %+v", needs.Agents)
		}
	})
}

func TestLeadTeamIdleStartableQueuedJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f, _, coder1, coder2 := setupTeamIdleFixture(t, e)
		base := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
		e.issue("Planned unassigned", IssueInput{})

		// Queued job on coder1 waits only for runner_full -> counts as startable.
		is1 := e.issue("Slot waiting", IssueInput{AssigneeID: &coder1.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is1.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, wait_cause, detail, created_at)
			VALUES ('job-slot', ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, ?, '', ?)`,
			coder1.UserID, is1.ID, e.p.ID, f.runner.ID, waitCauseRunnerFull, base.UnixMilli())

		// Queued job on coder2 waits for future not_before -> NOT startable.
		is2 := e.issue("Future job", IssueInput{AssigneeID: &coder2.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is2.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, not_before, created_at)
			VALUES ('job-future', ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?, ?)`,
			coder2.UserID, is2.ID, e.p.ID, f.runner.ID, base.Add(4*time.Hour).UnixMilli(), base.UnixMilli())

		advance := func(d time.Duration) {
			f.now = base.Add(d)
			e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)
			e.ok(e.SweepLeadWatch(ctx, f.now))
		}
		advance(0)
		advance(30 * time.Minute)
		var msg string
		e.ok(e.DB.Q().Get(ctx, &msg, `SELECT body FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadTeamIdle))
		if strings.Contains(msg, "Coder-1") {
			t.Fatalf("expected slot-waiting Coder-1 to count as startable, got:\n%s", msg)
		}
		if !strings.Contains(msg, "Coder-2") {
			t.Fatalf("expected future-waiting Coder-2 to count as idle, got:\n%s", msg)
		}
	})
}

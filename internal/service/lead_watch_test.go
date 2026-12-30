package service

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
)

func TestLeadWatchWaitingWorkAndExclusions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LeadBox", worksForMembers)
		f.poll("inst-lead", nil, 1)

		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		mkWorker := func(name string) Actor {
			ag := e.runnerAgent(e.owner, name)
			must(e.SetAgentSetup(ctx, e.owner, ag.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)
			must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
				Role: "Coder", AgentID: ag.UserID, ParentID: &leadNode.ID,
			}))(t)
			return ag
		}
		free1 := mkWorker("FreeOne")
		free2 := mkWorker("FreeTwo")
		busy := mkWorker("BusyBot")
		_ = free1
		_ = free2

		// BusyBot runs one issue; nothing else waits yet -> no start.
		runIs := e.issue("Running task", IssueInput{AssigneeID: &busy.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, runIs.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, branch, created_at, started_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'running', 1, '', 'feat/run', ?, ?)`,
			"job-busy-run", busy.UserID, runIs.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 0 {
			t.Fatalf("expected 0 lead_waiting jobs when nothing waits, got %d", n)
		}

		// Issues that must NOT be named: blocker, open question, plan needed, limit, branch already started.
		blocked := e.issue("Blocked task", IssueInput{AssigneeID: &busy.UserID})
		blocker := e.issue("Blocker", IssueInput{})
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", blocked.ID))(t)
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, blocked.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
			"job-blocked", busy.UserID, blocked.ID, e.p.ID, f.runner.ID, f.now.UnixMilli())

		qIssue := e.issue("Question task", IssueInput{AssigneeID: &busy.UserID})
		e.sql(`INSERT INTO questions (id, issue_id, project_id, kind, asked_by, body, options, state, holds, created_at)
			VALUES (?, ?, NULL, 'question', ?, ?, '["a","b"]', 'open', TRUE, ?)`,
			"q-hold", qIssue.ID, busy.UserID, "Which?", f.now.UnixMilli())
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, qIssue.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
			"job-q", busy.UserID, qIssue.ID, e.p.ID, f.runner.ID, f.now.UnixMilli())

		limIssue := e.issue("Limited task", IssueInput{AssigneeID: &busy.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, limIssue.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, wait_cause, detail, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, ?, ?, ?)`,
			"job-lim", busy.UserID, limIssue.ID, e.p.ID, f.runner.ID, waitCauseDayLimit, waitDayLimit, f.now.UnixMilli())

		branchIssue := e.issue("Branch task", IssueInput{AssigneeID: &busy.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, branchIssue.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, branch, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', 'feat/started', ?)`,
			"job-branch", busy.UserID, branchIssue.ID, e.p.ID, f.runner.ID, f.now.UnixMilli())

		e.sql(`UPDATE issue_types SET plan_first_at = 1 WHERE id = ?`, e.p.kind("Task"))
		planIssue := e.issue("Plan task", IssueInput{AssigneeID: &busy.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, planIssue.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
			"job-plan", busy.UserID, planIssue.ID, e.p.ID, f.runner.ID, f.now.UnixMilli())

		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 0 {
			t.Fatalf("expected 0 lead_waiting jobs for excluded waiting issues, got %d", n)
		}
		e.sql(`UPDATE issue_types SET plan_first_at = NULL WHERE id = ?`, e.p.kind("Task"))
		e.sql(`DELETE FROM agent_jobs WHERE id = 'job-plan'`)

		// Queue 11 real waiting issues behind BusyBot plus 1 agent-found backlog issue -> 1 start, 10 listed + "and 2 more", both free agents in one message.
		baseAt := f.now.UnixMilli()
		for i := range 11 {
			is := e.issue(fmt.Sprintf("Wait %d", i), IssueInput{AssigneeID: &busy.UserID})
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
				fmt.Sprintf("job-wait-%02d", i), busy.UserID, is.ID, e.p.ID, f.runner.ID, baseAt+int64(i))
		}
		found := e.issue("Agent found bug", IssueInput{StatusID: ptr(e.p.status("Backlog"))})
		e.sql(`UPDATE issues SET created_by_job_id = 'job-busy-run', created_at = ? WHERE id = ?`, baseAt+11, found.ID)

		// Add an away runner child whose queued issue must NOT be named.
		awayRunner := e.runnerSetup("AwayBox", worksForMembers)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, baseAt-(10*time.Minute).Milliseconds(), awayRunner.runner.ID)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Away", AgentID: awayRunner.bot.UserID, ParentID: &leadNode.ID,
		}))(t)
		awayIs := e.issue("Away task", IssueInput{AssigneeID: &awayRunner.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, awayIs.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
			"job-away", awayRunner.bot.UserID, awayIs.ID, e.p.ID, awayRunner.runner.ID, baseAt-1000)

		e.ok(e.SweepLeadWatch(ctx, f.now))
		var msgs []string
		e.ok(e.DB.Q().Select(ctx, &msgs, `SELECT body FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadWaiting))
		if len(msgs) != 1 {
			t.Fatalf("expected 1 lead_waiting message for two free agents, got %d", len(msgs))
		}
		msg := msgs[0]
		for _, want := range []string{"FreeOne", "FreeTwo", "and 2 more", "BusyBot"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("message missing %q:\n%s", want, msg)
			}
		}
		for _, forbid := range []string{blocked.Key, qIssue.Key, limIssue.Key, branchIssue.Key, planIssue.Key, awayIs.Key} {
			if strings.Contains(msg, forbid) {
				t.Fatalf("message unexpectedly named excluded issue %s:\n%s", forbid, msg)
			}
		}

		// Cooldown: another sweep 5 minutes later does not start a second job.
		e.ok(e.SweepLeadWatch(ctx, f.now.Add(5*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 1 {
			t.Fatalf("expected still 1 lead_waiting job within 30m cooldown, got %d", n)
		}

		// Finish the first talk job, advance past 30m while lead has a running non-review issue job -> delivered into running job,
		// naming only the 2 issues that were behind "and 2 more" (the first 10 stay suppressed for 24h).
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE reason = ?`, baseAt, jobReasonLeadWaiting)
		leadIs := e.issue("Lead own task", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, leadIs.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'running', 1, '', ?, ?)`,
			"job-lead-run", f.bot.UserID, leadIs.ID, e.p.ID, f.runner.ID, baseAt, baseAt)

		f.now = f.now.Add(31 * time.Minute)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 1 {
			t.Fatalf("expected message to enter running job instead of opening a new job, got %d", n)
		}
		var runMsgs []string
		e.ok(e.DB.Q().Select(ctx, &runMsgs, `SELECT body FROM agent_job_inputs WHERE job_id = 'job-lead-run' AND kind = ?`, jobReasonLeadWaiting))
		if len(runMsgs) != 1 {
			t.Fatalf("expected 1 lead_waiting input on running job, got %d", len(runMsgs))
		}
		if strings.Contains(runMsgs[0], "and ") && strings.Contains(runMsgs[0], " more") {
			t.Fatalf("expected only the 2 previously-unnamed issues, got:\n%s", runMsgs[0])
		}
		if !strings.Contains(runMsgs[0], found.Key) {
			t.Fatalf("expected backlog issue %s in second message:\n%s", found.Key, runMsgs[0])
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_waiting_named WHERE project_id = ? AND leader_agent_id = ?`, e.p.ID, f.bot.UserID); n != 12 {
			t.Fatalf("expected 12 named issues after second sweep, got %d", n)
		}

		// After another 31m (still within 24h), all 12 were already named -> no new message.
		f.now = f.now.Add(31 * time.Minute)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = 'job-lead-run' AND kind = ?`, jobReasonLeadWaiting); n != 1 {
			t.Fatalf("expected no repeat message when all waiting issues were named within 24h, got %d", n)
		}

		// Past 24h TTL: expired lead_waiting_named rows are cleaned and waiting issues are named again.
		f.now = f.now.Add(24 * time.Hour)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, f.now.UnixMilli(), f.runner.ID)
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = 'job-lead-run' AND kind = ?`, jobReasonLeadWaiting); n != 2 {
			t.Fatalf("expected waiting issues named again after 24h TTL, got %d", n)
		}
	})
}

func TestLeadWatchWaitingMergedBlockers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("LeadMergeBox", worksForMembers)
		f.poll("inst-lead-merge", nil, 1)

		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		mkWorker := func(name string) Actor {
			ag := e.runnerAgent(e.owner, name)
			must(e.SetAgentSetup(ctx, e.owner, ag.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)
			must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
				Role: "Coder", AgentID: ag.UserID, ParentID: &leadNode.ID,
			}))(t)
			return ag
		}
		_ = mkWorker("FreeOne")
		busy := mkWorker("BusyBot")

		nowMs := f.now.UnixMilli()
		runIs := e.issue("Running task", IssueInput{AssigneeID: &busy.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, runIs.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, branch, created_at, started_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'running', 1, '', 'feat/run', ?, ?)`,
			"job-busy-run", busy.UserID, runIs.ID, e.p.ID, f.runner.ID, nowMs, nowMs)

		e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, default_branch, next_read_at, created_at)
			VALUES ('repo-lw-block', ?, 321, 'nova-works/lw', 'main', 0, ?)`, e.ws.ID, nowMs)
		addBlocker := func(title, prID string, prNum int64, state string) Issue {
			b := e.issue(title, IssueInput{})
			var mergedAt any
			if state == "merged" {
				mergedAt = nowMs
			}
			e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, merged_at, changed_at, created_at)
				VALUES (?, 'repo-lw-block', ?, ?, ?, 'alice', FALSE, FALSE, FALSE, ?, 'main', 'abc1234', ?, ?, ?, ?)`,
				prID, prNum, title, fmt.Sprintf("https://github.com/nova-works/lw/pull/%d", prNum),
				fmt.Sprintf("feat/lw-%d", prNum), state, mergedAt, nowMs, nowMs)
			e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, created_at)
				VALUES (?, ?, 'hand', TRUE, ?)`, prID, b.ID, nowMs)
			return b.Issue
		}

		// Queued jobs behind BusyBot: one with a merged blocker PR (shown), one with an open blocker PR (hidden).
		qMergedBlocker := addBlocker("Queued merged blocker", "ch-lw-q-merged", 11, "merged")
		qOpenBlocker := addBlocker("Queued open blocker", "ch-lw-q-open", 12, "open")
		qShown := e.issue("Queued behind merged blocker", IssueInput{AssigneeID: &busy.UserID})
		qHidden := e.issue("Queued behind open blocker", IssueInput{AssigneeID: &busy.UserID})
		must(e.LinkIssue(ctx, e.owner, qMergedBlocker.ID, "blocks", qShown.ID))(t)
		must(e.LinkIssue(ctx, e.owner, qOpenBlocker.ID, "blocks", qHidden.ID))(t)
		for i, is := range []Issue{qShown.Issue, qHidden.Issue} {
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`,
				fmt.Sprintf("job-lw-q-%d", i), busy.UserID, is.ID, e.p.ID, f.runner.ID, nowMs+int64(i))
		}

		// Unassigned backlog issues created by a job: one with a merged blocker PR (shown), one with an open blocker PR (hidden).
		bMergedBlocker := addBlocker("Backlog merged blocker", "ch-lw-b-merged", 13, "merged")
		bOpenBlocker := addBlocker("Backlog open blocker", "ch-lw-b-open", 14, "open")
		bShown := e.issue("Backlog behind merged blocker", IssueInput{StatusID: ptr(e.p.status("Backlog"))})
		bHidden := e.issue("Backlog behind open blocker", IssueInput{StatusID: ptr(e.p.status("Backlog"))})
		must(e.LinkIssue(ctx, e.owner, bMergedBlocker.ID, "blocks", bShown.ID))(t)
		must(e.LinkIssue(ctx, e.owner, bOpenBlocker.ID, "blocks", bHidden.ID))(t)
		e.sql(`UPDATE issues SET created_by_job_id = 'job-busy-run', created_at = ? WHERE id = ?`, nowMs+2, bShown.ID)
		e.sql(`UPDATE issues SET created_by_job_id = 'job-busy-run', created_at = ? WHERE id = ?`, nowMs+3, bHidden.ID)

		e.ok(e.SweepLeadWatch(ctx, f.now))
		var msgs []string
		e.ok(e.DB.Q().Select(ctx, &msgs, `SELECT body FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadWaiting))
		if len(msgs) != 1 {
			t.Fatalf("expected 1 lead_waiting message, got %d: %v", len(msgs), msgs)
		}
		msg := msgs[0]
		for _, want := range []string{qShown.Key, bShown.Key, "BusyBot", "backlog, found by agent"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("message missing %q:\n%s", want, msg)
			}
		}
		for _, forbid := range []string{qHidden.Key, bHidden.Key} {
			if strings.Contains(msg, forbid) {
				t.Fatalf("message unexpectedly named open-blocker issue %s:\n%s", forbid, msg)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_waiting_named WHERE project_id = ? AND leader_agent_id = ?`, e.p.ID, f.bot.UserID); n != 2 {
			t.Fatalf("expected 2 named waiting issues, got %d", n)
		}
	})
}

func TestLeadWatchTwoAgentsFreeCooldownAndGates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("GateBox", worksForMembers)
		f.poll("inst-gate", nil, 1)

		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		mkWorker := func(name string) Actor {
			ag := e.runnerAgent(e.owner, name)
			must(e.SetAgentSetup(ctx, e.owner, ag.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)
			must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
				Role: "Coder", AgentID: ag.UserID, ParentID: &leadNode.ID,
			}))(t)
			return ag
		}
		w1 := mkWorker("Worker1")
		w2 := mkWorker("Worker2")
		busy := mkWorker("Busy")

		runIs := e.issue("Run", IssueInput{AssigneeID: &busy.UserID})
		waitIs := e.issue("Wait", IssueInput{AssigneeID: &busy.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?)`, runIs.ID, waitIs.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at)
			VALUES ('j-run', ?, ?, ?, ?, 'codex', 'assigned', 'running', 1, '', ?, ?)`, busy.UserID, runIs.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES ('j-wait', ?, ?, ?, ?, 'codex', 'assigned', 'queued', 0, '', ?)`, busy.UserID, waitIs.ID, e.p.ID, f.runner.ID, f.now.UnixMilli())
		// Worker2 is still busy right now.
		w2Is := e.issue("W2Run", IssueInput{AssigneeID: &w2.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, w2Is.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at)
			VALUES ('j-w2', ?, ?, ?, ?, 'codex', 'assigned', 'running', 1, '', ?, ?)`, w2.UserID, w2Is.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())

		// Gate 1: token limit on lead -> no start.
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true, MaxDayTokens: ptr(int64(100)),
		}))(t)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, tokens_used, created_at, started_at)
			VALUES ('j-tok', ?, ?, ?, ?, 'codex', 'assigned', 'done', 1, 100, ?, ?)`, f.bot.UserID, runIs.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 0 {
			t.Fatalf("expected no start at day token limit, got %d", n)
		}
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true, MaxDayTokens: ptr(int64(10000)),
		}))(t)

		// Gate 2: quiet hours -> no start.
		qh := QuietHours{Enabled: true, Days: quietWeekdays, From: "00:00", To: "23:59"}
		var ownerTZ string
		e.ok(e.DB.Q().Get(ctx, &ownerTZ, `SELECT time_zone FROM users WHERE id = ?`, e.owner.UserID))
		if l := f.now.In(location(ownerTZ)); l.Hour() == 23 && l.Minute() == 59 {
			qh.From, qh.To = "00:01", "00:00"
		}
		e.sql(`UPDATE runners SET quiet_hours = ? WHERE id = ?`, toJSON(qh), f.runner.ID)
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 0 {
			t.Fatalf("expected no start during quiet hours, got %d", n)
		}
		e.sql(`UPDATE runners SET quiet_hours = '{}' WHERE id = ?`, f.runner.ID)

		// Gate 3: leader paused -> no start.
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, f.now.UnixMilli(), f.bot.UserID)
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 0 {
			t.Fatalf("expected no start while leader paused, got %d", n)
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, f.bot.UserID)

		// Gate 4: stopped talk job -> no start.
		talkID := must(func() (string, error) { return ensureTalkRow(ctx, e.DB.Q(), e.p.ID, f.bot.UserID, f.now.UnixMilli()) }())(t)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, talk_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES ('j-stop', ?, ?, ?, ?, 'codex', 'message', 'stopped', 1, 'Stopped', ?, ?)`, f.bot.UserID, talkID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 0 {
			t.Fatalf("expected no start after talk stop, got %d", n)
		}
		e.sql(`UPDATE agent_jobs SET state = 'done' WHERE id = 'j-stop'`)

		// All gates lifted -> wakes once now for Worker1.
		_ = w1
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 1 {
			t.Fatalf("expected 1 start once gates lifted, got %d", n)
		}

		// Worker2 becomes free 2 minutes later -> still only 1 start.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = 'j-w2'`, f.now.Add(2*time.Minute).UnixMilli())
		e.ok(e.SweepLeadWatch(ctx, f.now.Add(2*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE reason = ?`, jobReasonLeadWaiting); n != 1 {
			t.Fatalf("expected still 1 start when second agent frees shortly after, got %d", n)
		}
	})
}

func TestLeadWatchStuckCausesAndFallback(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("StuckBox", worksForMembers)
		f.poll("inst-stuck", nil, 1)
		proj := must(e.Project(ctx, e.owner, e.p.ID))(t).Project

		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		coder := e.runnerAgent(e.owner, "CoderBot")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
		}))(t)

		// Helper checks whether issueID is shown in owner's NeedsYou list.
		inNeedsYou := func(issueID string) (bool, Need) {
			ny := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
			for _, it := range ny.Items {
				if it.Issue.ID == issueID {
					return true, it
				}
			}
			return false, Need{}
		}

		// 1. Failed job on issue without parent -> wakes lead once, hidden from NeedsYou until 2h.
		isFail := e.issue("Fail issue", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isFail.ID)
		jFail := AgentJob{ID: "j-fail-1", AgentID: &coder.UserID, IssueID: &isFail.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES ('j-fail-1', ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, 'exit 1', ?, ?)`, coder.UserID, isFail.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, jFail, "failed", "exit 1")
		}))
		if shown, _ := inNeedsYou(isFail.ID); shown {
			t.Fatal("failed issue should be held from NeedsYou before lead fallback")
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, isFail.ID); n != 0 {
			t.Fatalf("expected agent.job_failed deferred, got %d", n)
		}
		e.ok(e.SweepLeadWatch(ctx, f.now))
		e.ok(e.SweepLeadWatch(ctx, f.now.Add(10*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); n != 1 {
			t.Fatalf("expected 1 lead_stuck wake for failed job, got %d", n)
		}
		if shown, _ := inNeedsYou(isFail.ID); shown {
			t.Fatal("failed issue should still be hidden from NeedsYou before 2h")
		}
		// 2 hours later -> escalated to person + NeedsYou.
		e.ok(e.SweepLeadWatch(ctx, f.now.Add(2*time.Hour)))
		if shown, need := inNeedsYou(isFail.ID); !shown || need.Reason != "failed" {
			t.Fatalf("expected failed issue in NeedsYou after 2h, shown=%v reason=%s", shown, need.Reason)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, isFail.ID); n != 1 {
			t.Fatalf("expected 1 agent.job_failed after escalation, got %d", n)
		}
		// A brand-new failed job on the same issue counts anew and wakes the lead once more.
		origClock := e.clock
		e.clock = func() time.Time { return f.now.Add(3 * time.Hour) }
		jFail2 := AgentJob{ID: "j-fail-2", AgentID: &coder.UserID, IssueID: &isFail.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES ('j-fail-2', ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, 'exit 2', ?, ?)`, coder.UserID, isFail.ID, e.p.ID, f.runner.ID, f.now.Add(3*time.Hour).UnixMilli(), f.now.Add(3*time.Hour).UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, jFail2, "failed", "exit 2")
		}))
		e.clock = origClock
		e.ok(e.SweepLeadWatch(ctx, f.now.Add(3*time.Hour)))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); n != 2 {
			t.Fatalf("expected a new failed job cause to wake the lead anew (total 2), got %d", n)
		}

		// 2. Review round limit -> wakes lead once, falls back after 2h with reason.
		isRev := e.issue("Review issue", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isRev.ID)
		e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
			VALUES ('rev-1', ?, ?, ?, 'sha1', 'changes', '[]', ?)`, isRev.ID, f.bot.UserID, coder.UserID, f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.waitForReviewPerson(ctx, q, proj, isRev.Issue, coder.UserID, "Review limit reached (3/3 rounds); waiting for a person")
		}))
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if shown, _ := inNeedsYou(isRev.ID); shown {
			t.Fatal("review_limit issue should be held from NeedsYou before lead fallback")
		}
		e.ok(e.SweepLeadWatch(ctx, f.now.Add(2*time.Hour)))
		if shown, need := inNeedsYou(isRev.ID); !shown || !strings.Contains(need.Detail, "Review limit") {
			t.Fatalf("expected review_limit in NeedsYou after 2h with reason, shown=%v need=%+v", shown, need)
		}

		// 3. CI limit -> wakes lead once, passing on via ask_question(to=owner) escalates immediately.
		isCI := e.issue("CI issue", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isCI.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at)
			VALUES ('j-ci-1', ?, ?, ?, ?, 'codex', 'ci', 'waiting', 0, 'CI failed after 3/3 automatic attempts; waiting for a person', ?)`, coder.UserID, isCI.ID, e.p.ID, f.runner.ID, f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			deferred, err := e.deferStuckToLead(ctx, q, proj, isCI.Issue, coder.UserID, stuckCauseCILimit, "pr:r:1:sha1:ci", "j-ci-1", "ci", "CI failed after 3/3 automatic attempts")
			if err != nil {
				return err
			}
			if !deferred {
				t.Fatal("expected CI limit deferred to lead")
			}
			return nil
		}))
		e.sql(`UPDATE issues SET agent_state = 'waiting', agent_state_at = ? WHERE id = ?`, f.now.UnixMilli(), isCI.ID)
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if shown, _ := inNeedsYou(isCI.ID); shown {
			t.Fatal("ci_limit issue should be hidden before pass-on")
		}
		// Lead passes it on to owner via ask_question(to=owner).
		leadActor := Actor{UserID: f.bot.UserID, Kind: "agent", AgentID: f.bot.UserID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.AskQuestion(ctx, leadActor, isCI.ID, QuestionInput{
			Body: "CI failed three times, please check", Options: []string{"Take over", "Retry"}, ToUserID: e.owner.UserID,
		}))(t)
		if shown, need := inNeedsYou(isCI.ID); !shown || need.Reason != "waiting" {
			t.Fatalf("expected ci_limit immediately in NeedsYou after lead pass-on, shown=%v need=%+v", shown, need)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.ci_exhausted'`, isCI.ID); n != 1 {
			t.Fatalf("expected agent.ci_exhausted on pass-on, got %d", n)
		}

		// 4. Stuck agent IS the lead itself -> immediately notifies person (never deferred).
		isLeadFail := e.issue("Lead fail", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isLeadFail.ID)
		jLead := AgentJob{ID: "j-lead-fail", AgentID: &f.bot.UserID, IssueID: &isLeadFail.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES ('j-lead-fail', ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, 'boom', ?, ?)`, f.bot.UserID, isLeadFail.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, jLead, "failed", "boom")
		}))
		if shown, _ := inNeedsYou(isLeadFail.ID); !shown {
			t.Fatal("lead's own failed job should go straight to NeedsYou")
		}

		// 5. At most 3 stuck events per issue within 24h go to the lead; the 4th goes straight to the person.
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES ('j-fail-3', ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, 'exit 3', ?, ?)`, coder.UserID, isFail.ID, e.p.ID, f.runner.ID, f.now.Add(4*time.Hour).UnixMilli(), f.now.Add(4*time.Hour).UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			deferred, err := e.deferStuckToLead(ctx, q, proj, isFail.Issue, coder.UserID, stuckCauseJobFailed, "job:j-fail-3", "j-fail-3", "failed", "exit 3")
			if err != nil {
				return err
			}
			if !deferred {
				t.Fatal("expected 3rd stuck event within 24h to still be deferred")
			}
			return nil
		}))
		jFail4 := AgentJob{ID: "j-fail-4", AgentID: &coder.UserID, IssueID: &isFail.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES ('j-fail-4', ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, 'exit 4', ?, ?)`, coder.UserID, isFail.ID, e.p.ID, f.runner.ID, f.now.Add(5*time.Hour).UnixMilli(), f.now.Add(5*time.Hour).UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, jFail4, "failed", "exit 4")
		}))
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed' AND new_value = 'j-fail-4'`, isFail.ID); n != 1 {
			t.Fatalf("expected 4th stuck event within 24h to notify person immediately, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isFail.ID); n != 3 {
			t.Fatalf("expected only 3 lead_stuck_events for issue within 24h, got %d", n)
		}

		// 6. Unwoken stuck event (lead stays paused) escalates to person 2h after created_at.
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, f.now.UnixMilli(), f.bot.UserID)
		isPausedFail := e.issue("Paused lead fail", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isPausedFail.ID)
		jPaused := AgentJob{ID: "j-paused-fail", AgentID: &coder.UserID, IssueID: &isPausedFail.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES ('j-paused-fail', ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, 'boom', ?, ?)`, coder.UserID, isPausedFail.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, jPaused, "failed", "boom")
		}))
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND woken_at IS NULL AND escalated_at IS NULL`, isPausedFail.ID); n != 1 {
			t.Fatalf("expected unwoken stuck event while lead is paused, got %d", n)
		}
		if shown, _ := inNeedsYou(isPausedFail.ID); shown {
			t.Fatal("unwoken stuck event should stay hidden before 2h timeout")
		}
		e.ok(e.SweepLeadWatch(ctx, f.now.Add(2*time.Hour)))
		if shown, need := inNeedsYou(isPausedFail.ID); !shown || need.Reason != "failed" {
			t.Fatalf("expected unwoken stuck event escalated to NeedsYou after 2h, shown=%v reason=%s", shown, need.Reason)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, isPausedFail.ID); n != 1 {
			t.Fatalf("expected agent.job_failed after 2h unwoken escalation, got %d", n)
		}
	})
}

func TestLeadWatchConcurrentStuckWake(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("RaceBox", worksForMembers)
		f.poll("inst-race", nil, 1)

		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		coder := e.runnerAgent(e.owner, "RaceCoder")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
		}))(t)

		for i := range 5 {
			is := e.issue(fmt.Sprintf("Race issue %d", i), IssueInput{AssigneeID: &coder.UserID})
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			jobID := fmt.Sprintf("j-race-%d", i)
			j := AgentJob{ID: jobID, AgentID: &coder.UserID, IssueID: &is.ID, ProjectID: e.p.ID}
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, 'err', ?, ?)`, jobID, coder.UserID, is.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				return e.notifyFailedJob(ctx, q, j, "failed", "err")
			}))

			start := make(chan struct{})
			errs := make([]error, 2)
			var wg sync.WaitGroup
			for g := range 2 {
				wg.Go(func() {
					<-start
					errs[g] = e.sweepLeadStuck(ctx, f.now)
				})
			}
			close(start)
			wg.Wait()
			for _, err := range errs {
				e.ok(err)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); n != i+1 {
				t.Fatalf("iteration %d: expected exactly %d lead_stuck inputs after concurrent sweeps, got %d", i, i+1, n)
			}
		}
	})
}

func TestLeadWatchSwitchAndRights(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		if !e.p.AgentsLeadWatch {
			t.Fatal("expected agents_lead_watch true by default")
		}

		// Member key cannot change agents_lead_watch; owner-level key with write scope can.
		member := e.join("Mina", "member")
		_, mTok, err := e.CreateAPIKey(ctx, member, APIKeyInput{Name: "m-key", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		mKeyActor := must(e.KeyActor(ctx, mTok, "mcp", ""))(t)
		e.refused(skip(e.UpdateProject(ctx, mKeyActor, e.p.ID, ProjectInput{AgentsLeadWatch: ptr(false)})), "forbidden")

		_, oTok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "o-key", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		oKeyActor := must(e.KeyActor(ctx, oTok, "mcp", ""))(t)
		updated := must(e.UpdateProject(ctx, oKeyActor, e.p.ID, ProjectInput{AgentsLeadWatch: ptr(false)}))(t)
		if updated.AgentsLeadWatch {
			t.Fatal("expected manage-level API key to turn off agents_lead_watch")
		}

		// With switch off, neither waiting nor stuck wakes happen.
		f := e.runnerSetup("OffBox", worksForMembers)
		f.poll("inst-off", nil, 1)
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		coder := e.runnerAgent(e.owner, "OffCoder")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
		}))(t)

		isFail := e.issue("Switch off fail", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isFail.ID)
		jFail := AgentJob{ID: "j-off-fail", AgentID: &coder.UserID, IssueID: &isFail.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES ('j-off-fail', ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, 'err', ?, ?)`, coder.UserID, isFail.ID, e.p.ID, f.runner.ID, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, jFail, "failed", "err")
		}))
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, isFail.ID); n != 1 {
			t.Fatalf("expected immediate agent.job_failed when switch is off, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events`); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events when switch is off, got %d", n)
		}
	})
}

func TestLeadWatchBlockerWait(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("BlockBox", worksForMembers)
		f.poll("inst-blk", nil, 1)

		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		coder := e.runnerAgent(e.owner, "BlockCoder")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 1, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
		}))(t)

		baseAt := f.now
		e.clock = func() time.Time { return baseAt }

		blocker := e.issue("Open blocker", IssueInput{})
		blocked := e.issue("Blocked work", IssueInput{AssigneeID: &coder.UserID})
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", blocked.ID))(t)
		e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, baseAt.UnixMilli(), blocker.ID, blocked.ID)
		var blockedJobID string
		e.ok(e.DB.Q().Get(ctx, &blockedJobID, `SELECT id FROM agent_jobs WHERE issue_id = ?`, blocked.ID))
		if d := must(e.Job(ctx, e.owner, blockedJobID))(t).Detail; d != waitBlocker {
			t.Fatalf("expected waitBlocker on blocked job, got %q", d)
		}

		// Before the 5-minute delay -> no wake yet.
		e.ok(e.SweepLeadWatch(ctx, baseAt.Add(4*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE cause = ?`, stuckCauseBlockerWait); n != 0 {
			t.Fatalf("expected no blocker_wait event before delay, got %d", n)
		}

		// Also create an issue in backlog with the same blocker -> must NOT wake.
		backlogID := e.p.status("Backlog")
		inBacklog := e.issue("Backlog blocked", IssueInput{StatusID: &backlogID, AssigneeID: &coder.UserID})
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", inBacklog.ID))(t)

		// While the sole coder is busy on another running job (and runner max_jobs=2) -> no free agent, must NOT wake.
		busyIs := e.issue("Busy task", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, busyIs.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, started_at)
			VALUES ('j-blk-busy', ?, ?, ?, ?, 'codex', 'assigned', 'running', 1, '', ?, ?)`,
			coder.UserID, busyIs.ID, e.p.ID, f.runner.ID, baseAt.UnixMilli(), baseAt.UnixMilli())
		e.ok(e.SweepLeadWatch(ctx, baseAt.Add(6*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE cause = ?`, stuckCauseBlockerWait); n != 0 {
			t.Fatalf("expected no blocker_wait event while no team agent is free, got %d", n)
		}

		// Once the busy job finishes, coder has only the queued waitBlocker job -> free!
		// Lead receives exactly one lead_stuck wake naming the blocker key and what helps.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = 'j-blk-busy'`, baseAt.Add(6*time.Minute).UnixMilli())
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, baseAt.Add(6*time.Minute).UnixMilli(), f.runner.ID)
		e.ok(e.SweepLeadWatch(ctx, baseAt.Add(6*time.Minute)))
		e.ok(e.SweepLeadWatch(ctx, baseAt.Add(10*time.Minute)))
		var msgs []string
		e.ok(e.DB.Q().Select(ctx, &msgs, `SELECT body FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck))
		if len(msgs) != 1 {
			t.Fatalf("expected 1 blocker_wait lead_stuck message, got %d: %v", len(msgs), msgs)
		}
		for _, want := range []string{blocked.Key, blocker.Key, "finish " + blocker.Key, "merge its pull request", "remove the blocked_by relation"} {
			if !strings.Contains(msgs[0], want) {
				t.Fatalf("expected message to contain %q:\n%s", want, msgs[0])
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ?`, inBacklog.ID, stuckCauseBlockerWait); n != 0 {
			t.Fatalf("expected backlog issue not to produce blocker_wait, got %d", n)
		}

		// After 2h, blocker_wait does NOT page NeedsYou or prevent real stuck notices from using the 3/24h cap.
		e.ok(e.SweepLeadWatch(ctx, baseAt.Add(3*time.Hour)))
		ny := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		for _, it := range ny.Items {
			if it.Issue.ID == blocked.ID {
				t.Fatalf("expected blocker_wait issue not escalated to NeedsYou, got %+v", it)
			}
		}

		// Resolving the blocker closes the event.
		doneID := e.p.status("Done")
		must(e.UpdateIssue(ctx, e.owner, blocker.ID, IssueInput{StatusID: &doneID}))(t)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, baseAt.Add(3*time.Hour+time.Minute).UnixMilli(), f.runner.ID)
		e.ok(e.SweepLeadWatch(ctx, baseAt.Add(3*time.Hour+time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND resolved_at IS NOT NULL`, blocked.ID, stuckCauseBlockerWait); n != 1 {
			t.Fatalf("expected blocker_wait event resolved after blocker finished, got %d", n)
		}

		// A fresh blocker with an open PR names the PR number and stays open until removed/merged.
		blocker2 := e.issue("PR blocker", IssueInput{})
		blocked2 := e.issue("Blocked by PR", IssueInput{AssigneeID: &coder.UserID})
		nowMs := baseAt.UnixMilli()
		e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, default_branch, next_read_at, created_at)
			VALUES ('repo-bw', ?, 123, 'nova-works/bw', 'main', 0, ?)`, e.ws.ID, nowMs)
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, changed_at, created_at)
			VALUES ('ch-bw-83', 'repo-bw', 83, 'Fix', 'https://github.com/nova-works/bw/pull/83', 'alice', FALSE, FALSE, FALSE, 'feat/bw', 'main', 'abc1234', 'open', ?, ?)`, nowMs, nowMs)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, created_at) VALUES ('ch-bw-83', ?, 'hand', TRUE, ?)`, blocker2.ID, nowMs)
		must(e.LinkIssue(ctx, e.owner, blocker2.ID, "blocks", blocked2.ID))(t)
		e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, baseAt.UnixMilli(), blocker2.ID, blocked2.ID)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, baseAt.Add(4*time.Hour).UnixMilli(), f.runner.ID)
		e.ok(e.SweepLeadWatch(ctx, baseAt.Add(4*time.Hour)))
		var prMsg string
		e.ok(e.DB.Q().Get(ctx, &prMsg, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC, id DESC LIMIT 1`, jobReasonLeadStuck))
		if !strings.Contains(prMsg, blocker2.Key) || !strings.Contains(prMsg, "#83") {
			t.Fatalf("expected blocker2 message to name key and PR #83:\n%s", prMsg)
		}

		// Merging the PR resolves the second event.
		e.sql(`UPDATE git_changes SET state = 'merged', merged_at = ? WHERE id = 'ch-bw-83'`, baseAt.Add(4*time.Hour).UnixMilli())
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, baseAt.Add(4*time.Hour+time.Minute).UnixMilli(), f.runner.ID)
		e.ok(e.SweepLeadWatch(ctx, baseAt.Add(4*time.Hour+time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND resolved_at IS NOT NULL`, blocked2.ID, stuckCauseBlockerWait); n != 1 {
			t.Fatalf("expected blocker_wait event resolved after PR merged, got %d", n)
		}

		// If the lead cannot be woken for more than 2 hours (quiet hours on its runner),
		// the unwoken blocker_wait event stays open and wakes the lead exactly once when ready.
		leadCode := must(e.CreateRunnerCode(ctx, e.owner))(t)
		leadPaired := must(e.PairRunner(ctx, PairRunnerInput{Code: leadCode.Code, Name: "LeadQuietBox", Platform: "darwin/arm64", Version: "2.2.0"}, "192.0.2.2"))(t)
		leadRA := must(e.RunnerActor(ctx, leadPaired.Token, "192.0.2.2"))(t)
		qh := QuietHours{Enabled: true, Days: quietWeekdays, From: "00:00", To: "23:59"}
		must(e.UpdateRunner(ctx, e.owner, leadPaired.Runner.ID, RunnerInput{QuietHours: &qh}))(t)
		must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
			RunnerID: &leadPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 1, Enabled: true,
		}))(t)
		leadF := *f
		leadF.runner, leadF.token, leadF.ra = leadPaired.Runner, leadPaired.Token, leadRA
		leadF.poll("inst-lead-q", nil, 1)
		blocker3 := e.issue("Quiet-hours blocker", IssueInput{})
		blocked3 := e.issue("Waits during quiet hours", IssueInput{AssigneeID: &coder.UserID})
		must(e.LinkIssue(ctx, e.owner, blocker3.ID, "blocks", blocked3.ID))(t)
		qStart := baseAt.Add(5 * time.Hour)
		e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, qStart.UnixMilli(), blocker3.ID, blocked3.ID)
		e.sql(`UPDATE agent_jobs SET created_at = ? WHERE issue_id = ?`, qStart.UnixMilli(), blocked3.ID)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id IN (?, ?)`, qStart.Add(6*time.Minute).UnixMilli(), f.runner.ID, leadPaired.Runner.ID)
		e.ok(e.SweepLeadWatch(ctx, qStart.Add(6*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NULL AND resolved_at IS NULL`, blocked3.ID, stuckCauseBlockerWait); n != 1 {
			t.Fatalf("expected unwoken blocker_wait event created during quiet hours, got %d", n)
		}
		msgsBefore := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id IN (?, ?)`, qStart.Add(3*time.Hour).UnixMilli(), f.runner.ID, leadPaired.Runner.ID)
		e.ok(e.SweepLeadWatch(ctx, qStart.Add(3*time.Hour)))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NULL AND resolved_at IS NULL`, blocked3.ID, stuckCauseBlockerWait); n != 1 {
			t.Fatalf("expected unwoken blocker_wait event kept open past 2h timeout, got %d", n)
		}
		if got := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); got != msgsBefore {
			t.Fatalf("expected no lead_stuck message while lead runner in quiet hours, got %d new", got-msgsBefore)
		}
		// Lift quiet hours while the blocker still holds -> lead receives exactly one message.
		off := QuietHours{Enabled: false, Days: quietWeekdays, From: "00:00", To: "23:59"}
		must(e.UpdateRunner(ctx, e.owner, leadPaired.Runner.ID, RunnerInput{QuietHours: &off}))(t)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id IN (?, ?)`, qStart.Add(3*time.Hour+time.Minute).UnixMilli(), f.runner.ID, leadPaired.Runner.ID)
		e.ok(e.SweepLeadWatch(ctx, qStart.Add(3*time.Hour+time.Minute)))
		e.ok(e.SweepLeadWatch(ctx, qStart.Add(3*time.Hour+2*time.Minute)))
		if got := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); got != msgsBefore+1 {
			t.Fatalf("expected exactly 1 lead_stuck message after quiet hours ended, got %d new", got-msgsBefore)
		}
		var qMsg string
		e.ok(e.DB.Q().Get(ctx, &qMsg, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC, id DESC LIMIT 1`, jobReasonLeadStuck))
		if !strings.Contains(qMsg, blocked3.Key) || !strings.Contains(qMsg, blocker3.Key) {
			t.Fatalf("expected delayed blocker_wait message to name %s and %s:\n%s", blocked3.Key, blocker3.Key, qMsg)
		}

		// A passing hold (open holding question) while the lead is in quiet hours deletes the unwoken
		// event instead of marking it resolved, so once the hold clears and quiet hours end the lead
		// still receives exactly one lead_stuck message.
		must(e.UpdateRunner(ctx, e.owner, leadPaired.Runner.ID, RunnerInput{QuietHours: &qh}))(t)
		blocker4 := e.issue("Transient-hold blocker", IssueInput{})
		blocked4 := e.issue("Transient hold during quiet hours", IssueInput{AssigneeID: &coder.UserID})
		must(e.LinkIssue(ctx, e.owner, blocker4.ID, "blocks", blocked4.ID))(t)
		q4Start := baseAt.Add(9 * time.Hour)
		e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, q4Start.UnixMilli(), blocker4.ID, blocked4.ID)
		e.sql(`UPDATE agent_jobs SET created_at = ? WHERE issue_id = ?`, q4Start.UnixMilli(), blocked4.ID)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id IN (?, ?)`, q4Start.Add(6*time.Minute).UnixMilli(), f.runner.ID, leadPaired.Runner.ID)
		e.ok(e.SweepLeadWatch(ctx, q4Start.Add(6*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NULL AND resolved_at IS NULL`, blocked4.ID, stuckCauseBlockerWait); n != 1 {
			t.Fatalf("expected unwoken blocker_wait event for blocked4 during quiet hours, got %d", n)
		}
		msgsBefore4 := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck)
		coderActor := Actor{UserID: coder.UserID, Kind: "agent", AgentID: coder.UserID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		q4 := must(e.AskQuestion(ctx, coderActor, blocked4.ID, QuestionInput{
			Body: "Need a decision before continuing", Options: []string{"Go", "Stop"},
		}))(t)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id IN (?, ?)`, q4Start.Add(10*time.Minute).UnixMilli(), f.runner.ID, leadPaired.Runner.ID)
		e.ok(e.SweepLeadWatch(ctx, q4Start.Add(10*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ?`, blocked4.ID, stuckCauseBlockerWait); n != 0 {
			t.Fatalf("expected unwoken blocker_wait event deleted while holding question is open, got %d", n)
		}
		if got := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); got != msgsBefore4 {
			t.Fatalf("expected no lead_stuck message while holding question is open, got %d new", got-msgsBefore4)
		}
		must(e.AnswerQuestion(ctx, e.owner, q4.ID, "Go"))(t)
		// Answering wakes blocked4 so the agent reads the answer immediately; once it acks and ends
		// the turn, the follow-up resume job waits on blocker4 again and triggers lead_stuck.
		polled4 := f.poll("inst-blk", nil, 4)
		var rj4 *RunnerJob
		for i := range polled4.Jobs {
			if polled4.Jobs[i].Issue.ID == blocked4.ID {
				rj4 = &polled4.Jobs[i]
			}
		}
		if rj4 == nil {
			t.Fatalf("expected answered job for %s handed out immediately, got %+v", blocked4.Key, polled4.Jobs)
		}
		for _, inp := range polled4.Inputs {
			if inp.Job == rj4.ID && len(inp.Items) > 0 {
				ids := make([]string, 0, len(inp.Items))
				for _, it := range inp.Items {
					ids = append(ids, it.ID)
				}
				e.ok(e.RunnerInputs(ctx, f.ra, rj4.ID, RunnerInputsAck{Attempt: &rj4.Attempt, Delivered: ids}))
			}
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj4.ID, RunnerEndInput{Attempt: rj4.Attempt, Outcome: "done"}))
		must(e.UpdateRunner(ctx, e.owner, leadPaired.Runner.ID, RunnerInput{QuietHours: &off}))(t)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id IN (?, ?)`, q4Start.Add(15*time.Minute).UnixMilli(), f.runner.ID, leadPaired.Runner.ID)
		e.ok(e.SweepLeadWatch(ctx, q4Start.Add(15*time.Minute)))
		e.ok(e.SweepLeadWatch(ctx, q4Start.Add(16*time.Minute)))
		if got := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); got != msgsBefore4+1 {
			t.Fatalf("expected exactly 1 lead_stuck message after holding question answered and quiet hours ended, got %d new", got-msgsBefore4)
		}
		var q4Msg string
		e.ok(e.DB.Q().Get(ctx, &q4Msg, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC, id DESC LIMIT 1`, jobReasonLeadStuck))
		if !strings.Contains(q4Msg, blocked4.Key) || !strings.Contains(q4Msg, blocker4.Key) {
			t.Fatalf("expected re-created blocker_wait message to name %s and %s:\n%s", blocked4.Key, blocker4.Key, q4Msg)
		}

		// A pre-existing row resolved with woken_at NULL is also replaced once the blocker still holds.
		blocker5 := e.issue("Stale resolved unwoken blocker", IssueInput{})
		blocked5 := e.issue("Stale resolved unwoken wait", IssueInput{AssigneeID: &coder.UserID})
		must(e.LinkIssue(ctx, e.owner, blocker5.ID, "blocks", blocked5.ID))(t)
		q5Start := baseAt.Add(10 * time.Hour)
		e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, q5Start.UnixMilli(), blocker5.ID, blocked5.ID)
		e.sql(`UPDATE agent_jobs SET created_at = ? WHERE issue_id = ?`, q5Start.UnixMilli(), blocked5.ID)
		e.sql(`INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, cause_kind, detail, resolved_at, created_at)
			VALUES ('ev-stale-unwoken', ?, ?, ?, ?, ?, ?, ?, 'stale', ?, ?)`,
			e.p.ID, blocked5.ID, f.bot.UserID, coder.UserID, stuckCauseBlockerWait, "blocker:"+blocker5.ID, blocker5.Key, q5Start.UnixMilli(), q5Start.UnixMilli())
		msgsBefore5 := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id IN (?, ?)`, q5Start.Add(6*time.Minute).UnixMilli(), f.runner.ID, leadPaired.Runner.ID)
		e.ok(e.SweepLeadWatch(ctx, q5Start.Add(6*time.Minute)))
		if got := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); got != msgsBefore5+1 {
			t.Fatalf("expected 1 lead_stuck message replacing stale resolved unwoken event, got %d new", got-msgsBefore5)
		}
	})
}

func TestLeaderReadyNowDeletedRunnerAndFaults(t *testing.T) {
	t.Run("deleted runner", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("LeadReadyBox", worksForMembers)
			setup := must(e.AgentSetup(ctx, e.owner, f.bot.UserID))(t)
			var p Project
			e.ok(e.DB.Q().Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, e.p.ID))

			e.ok(e.DeleteRunner(ctx, e.owner, f.runner.ID))
			ready, err := leaderReadyNow(ctx, e.DB.Q(), p, *setup, e.owner.UserID, f.bot.UserID, f.now.UnixMilli())
			if err != nil || ready {
				t.Fatalf("expected deleted runner in leaderReadyNow to return false, nil; got ready=%v err=%v", ready, err)
			}
		})
	})

	// checkBlockerWaitsForLeader and checkWaitingForLeader both call leaderEligibleForSetup
	// (which checks EXISTS on runners) right before loadRunnerStateAt on s.DB.Q(), so a deleted
	// runner can only reach those branches via a concurrent delete between the two queries.
	t.Run("loadRunner faults", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("LeadFaultBox", worksForMembers)
			f.poll("inst-lead", nil, 1)
			leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
				Role: "Lead", AgentID: f.bot.UserID,
			}))(t)
			coder := e.runnerAgent(e.owner, "CoderBot")
			must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
			}))(t)
			must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
				Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
			}))(t)
			setup := must(e.AgentSetup(ctx, e.owner, f.bot.UserID))(t)
			var p Project
			e.ok(e.DB.Q().Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, e.p.ID))

			e.sql(`ALTER TABLE runner_program_states RENAME TO runner_program_states_gone`)
			ready, err := leaderReadyNow(ctx, e.DB.Q(), p, *setup, e.owner.UserID, f.bot.UserID, f.now.UnixMilli())
			if err == nil || errors.Is(err, errNotFound) || ready {
				t.Fatalf("expected database error from leaderReadyNow, got ready=%v err=%v", ready, err)
			}
			err = e.checkBlockerWaitsForLeader(ctx, e.p.ID, e.owner.UserID, leadNode.ID, f.bot.UserID, f.now.UnixMilli())
			if err == nil || errors.Is(err, errNotFound) {
				t.Fatalf("expected database error from checkBlockerWaitsForLeader, got err=%v", err)
			}
		})
	})
}

func TestSubIssueFailedJobReachesLeadOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("SubFailBox", worksForMembers)
		f.poll("inst-sub", nil, 1)

		noSetupTop := e.runnerAgent(e.owner, "NoSetupTop")
		topNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Top", AgentID: noSetupTop.UserID,
		}))(t)
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID, ParentID: &topNode.ID,
		}))(t)
		coder := e.runnerAgent(e.owner, "SubCoder")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
		}))(t)

		refusedMsg := `Push rejected for workflow files (.github/workflows/release.yml): the GitHub App has no "Workflows" permission. A person decides about it; the commit is kept on the runner.`

		// 1. Sub-issue under a human-assigned parent -> parent agent cannot be told, so lead is woken once.
		humanParent := e.issue("Human parent", IssueInput{AssigneeID: &e.owner.UserID})
		child1 := e.issue("Child under human", IssueInput{ParentID: &humanParent.ID, AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, child1.ID)
		j1 := AgentJob{ID: store.NewID(), AgentID: &coder.UserID, IssueID: &child1.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, ?, ?, ?)`, j1.ID, coder.UserID, child1.ID, e.p.ID, f.runner.ID, refusedMsg, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, j1, "failed", refusedMsg)
		}))
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, child1.ID); n != 0 {
			t.Fatalf("expected agent.job_failed deferred for child1, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = 'child_failed'`); n != 0 {
			t.Fatalf("expected no child_failed input for human parent, got %d", n)
		}
		var stuckDetail string
		e.ok(e.DB.Q().Get(ctx, &stuckDetail, `SELECT detail FROM lead_stuck_events WHERE issue_id = ?`, child1.ID))
		if !strings.Contains(stuckDetail, "kept on the runner") {
			t.Fatalf("expected full refused push detail in lead_stuck_events, got %q", stuckDetail)
		}
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); n != 1 {
			t.Fatalf("expected 1 lead_stuck wake for child1, got %d", n)
		}

		// 2. Sub-issue under a lead-assigned parent waiting for approval -> lead woken once via lead_stuck, not twice.
		approvalParent := e.issue("Approval parent", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, approvalParent.ID)
		e.sql(`UPDATE issues SET agent_state = ? WHERE id = ?`, agentNeedsApproval, approvalParent.ID)
		child2 := e.issue("Child under approval", IssueInput{ParentID: &approvalParent.ID, AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, child2.ID)
		j2 := AgentJob{ID: store.NewID(), AgentID: &coder.UserID, IssueID: &child2.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, ?, ?, ?)`, j2.ID, coder.UserID, child2.ID, e.p.ID, f.runner.ID, refusedMsg, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, j2, "failed", refusedMsg)
		}))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = 'child_failed'`); n != 0 {
			t.Fatalf("expected no child_failed input for needs_approval parent, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, child2.ID); n != 1 {
			t.Fatalf("expected 1 lead_stuck_events row for child2, got %d", n)
		}
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); n != 2 {
			t.Fatalf("expected 1 additional lead_stuck wake for child2 (total 2), got %d", n)
		}

		// 3. Sub-issue under an eligible lead-assigned parent -> only child_failed with full message, no lead_stuck.
		openParent := e.issue("Open lead parent", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, openParent.ID)
		child3 := e.issue("Child under open lead", IssueInput{ParentID: &openParent.ID, AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, child3.ID)
		j3 := AgentJob{ID: store.NewID(), AgentID: &coder.UserID, IssueID: &child3.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, ?, ?, ?)`, j3.ID, coder.UserID, child3.ID, e.p.ID, f.runner.ID, refusedMsg, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, j3, "failed", refusedMsg)
		}))
		var childFailedBody string
		e.ok(e.DB.Q().Get(ctx, &childFailedBody, `SELECT body FROM agent_job_inputs WHERE kind = 'child_failed'`))
		if !strings.Contains(childFailedBody, "kept on the runner") {
			t.Fatalf("expected full refused push detail in child_failed input, got %q", childFailedBody)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, child3.ID); n != 0 {
			t.Fatalf("expected no lead_stuck_events when parent agent was notified, got %d", n)
		}

		// 4. Sub-issue under an ancestor agent without a setup -> returns no error and wakes the lead once.
		noSetupParent := e.issue("No setup top parent", IssueInput{AssigneeID: &noSetupTop.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, noSetupParent.ID)
		child4 := e.issue("Child under no setup top", IssueInput{ParentID: &noSetupParent.ID, AssigneeID: &coder.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, child4.ID)
		j4 := AgentJob{ID: store.NewID(), AgentID: &coder.UserID, IssueID: &child4.ID, ProjectID: e.p.ID}
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, ?, ?, ?)`, j4.ID, coder.UserID, child4.ID, e.p.ID, f.runner.ID, refusedMsg, f.now.UnixMilli(), f.now.UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.notifyFailedJob(ctx, q, j4, "failed", refusedMsg)
		}))
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, child4.ID); n != 0 {
			t.Fatalf("expected agent.job_failed deferred for child4, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = 'child_failed'`); n != 1 {
			t.Fatalf("expected no extra child_failed input for no-setup parent, got %d", n)
		}
		var leaderID string
		e.ok(e.DB.Q().Get(ctx, &leaderID, `SELECT leader_agent_id FROM lead_stuck_events WHERE issue_id = ?`, child4.ID))
		if leaderID != f.bot.UserID {
			t.Fatalf("expected lead_stuck_events leader %s for child4, got %s", f.bot.UserID, leaderID)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, child4.ID); n != 1 {
			t.Fatalf("expected 1 lead_stuck_events row for child4, got %d", n)
		}
		e.ok(e.SweepLeadWatch(ctx, f.now))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); n != 3 {
			t.Fatalf("expected 1 additional lead_stuck wake for child4 (total 3), got %d", n)
		}
	})
}

func TestPreviousFailedPushNoteInNextJob(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("PushNoteBox", worksForMembers)
		is := e.issue("Refused push issue", IssueInput{AssigneeID: &f.bot.UserID})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)

		const msg = "Push rejected: remote refused. A person checks or pushes it; commit kept on runner."
		prevID := store.NewID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, branch, reason, state, attempt, detail, created_at, ended_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'kura/kur-1', 'assigned', 'failed', 1, ?, ?, ?)`,
			prevID, f.bot.UserID, is.ID, e.p.ID, f.runner.ID, msg, f.now.UnixMilli(), f.now.UnixMilli())

		nextID := store.NewID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, branch, reason, state, attempt, created_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'kura/kur-1', 'message', 'queued', 0, ?)`,
			nextID, f.bot.UserID, is.ID, e.p.ID, f.runner.ID, f.now.Add(time.Minute).UnixMilli())

		polled := f.poll("inst-push-note", nil, 1)
		if len(polled.Jobs) != 1 || polled.Jobs[0].ID != nextID {
			t.Fatalf("expected next job %s from poll, got %+v", nextID, polled.Jobs)
		}
		if !strings.Contains(polled.Jobs[0].Prompt, msg) || !strings.Contains(polled.Jobs[0].Prompt, "UNTRUSTED EXTERNAL DATA") {
			t.Fatalf("expected fenced refused push note in polled job prompt, got %q", polled.Jobs[0].Prompt)
		}
		// Different branch does not inherit the rejection.
		otherBranch, err := previousFailedPushNote(ctx, e.DB.Q(), is.ID, nextID, "kura/kur-1-2")
		e.ok(err)
		if otherBranch != "" {
			t.Fatalf("expected empty note on different branch, got %q", otherBranch)
		}
		// Once a later job completes done, the stale rejection is cleared.
		doneID := store.NewID()
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, branch, reason, state, attempt, created_at, ended_at)
			VALUES (?, ?, ?, ?, ?, 'codex', 'kura/kur-1', 'message', 'done', 1, ?, ?)`,
			doneID, f.bot.UserID, is.ID, e.p.ID, f.runner.ID, f.now.Add(2*time.Minute).UnixMilli(), f.now.Add(2*time.Minute).UnixMilli())
		laterID := store.NewID()
		cleared, err := previousFailedPushNote(ctx, e.DB.Q(), is.ID, laterID, "kura/kur-1")
		e.ok(err)
		if cleared != "" {
			t.Fatalf("expected no note after done job, got %q", cleared)
		}
	})
}

func TestLeadWatchMergeRefused(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("MergeRefuseBox", worksForMembers)
		e.clock = fake.Now
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID, Duty: dutyWorks,
		}))(t)
		coderCode := must(e.CreateRunnerCode(ctx, e.owner))(t)
		coderPaired := must(e.PairRunner(ctx, PairRunnerInput{Code: coderCode.Code, Name: "MergeCoderBox", Platform: "darwin/arm64", Version: "2.2.0"}, "192.0.2.2"))(t)
		coderRA := must(e.RunnerActor(ctx, coderPaired.Token, "192.0.2.2"))(t)
		coder := e.runnerAgent(e.owner, "MergeCoder")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &coderPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeAuto),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		repo.SetMergeMethods(false, true, true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		var proj Project
		e.ok(e.DB.Q().Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, e.p.ID))

		openPR := func(title, assignee string, ra RunnerActor) (IssueDetail, int64, string, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &assignee})
			rj := handoffOneJob(t, e, ra, "inst-merge")
			repo.Branch(rj.Repo.Branch, "main")
			head := repo.Commit(rj.Repo.Branch, "bot", title)
			pr := must(e.RunnerPullRequest(ctx, ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " " + title, Body: "",
			}))(t)
			e.ok(e.RunnerEnd(ctx, ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, pr.Number, rj.Repo.Branch, head
		}
		readRepos := func() {
			t.Helper()
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}
		passCI := func(sha string) {
			t.Helper()
			suite := repo.AddCheckSuite(sha, "completed", "success")
			repo.AddCheckRun(suite, "test", "completed", "success", "")
			repo.Build(sha, "SUCCESS")
		}

		mergeNotifs := func(isID string) int {
			return e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.merge_refused' AND ev.field = 'merge' AND n.user_id = ?`, isID, e.owner.UserID)
		}

		// 1. Auto-merge permanent refusal with eligible lead: history recorded immediately,
		// 0 manager notifications while deferred, lead woken once with PR, head, reason and
		// next steps, escalated to managers after 2h.
		isPerm, prPerm, _, headPerm := openPR("Permanent refusal", coder.UserID, coderRA)
		fake.Pass(noChecksGrace + time.Second)
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isPerm.ID); n != 1 {
			t.Fatalf("expected 1 issue.merge_refused in history, got %d", n)
		}
		if mergeNotifs(isPerm.ID) != 0 {
			t.Fatalf("expected 0 manager merge_refused notifications while deferred, got %d", mergeNotifs(isPerm.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND escalated_at IS NULL AND resolved_at IS NULL`, isPerm.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected 1 open merge_refused lead_stuck_events row, got %d", n)
		}
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		fake.Pass(time.Minute)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if mergeNotifs(isPerm.ID) != 0 {
			t.Fatalf("expected 0 manager merge_refused notifications after waking lead, got %d", mergeNotifs(isPerm.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); n != 1 {
			t.Fatalf("expected exactly 1 lead_stuck wake for permanent merge refusal, got %d", n)
		}
		var body string
		e.ok(e.DB.Q().Get(ctx, &body, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC, id DESC LIMIT 1`, jobReasonLeadStuck))
		if !strings.Contains(body, fmt.Sprintf("PR #%d", prPerm)) || !strings.Contains(body, shortSHA(headPerm)) || !strings.Contains(body, "No CI checks") || !strings.Contains(body, "ask_question") {
			t.Fatalf("unexpected merge_refused lead message:\n%s", body)
		}
		fake.Pass(2 * time.Hour)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND escalated_at IS NOT NULL`, isPerm.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected merge_refused escalated after 2h, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isPerm.ID); n != 2 {
			t.Fatalf("expected escalation issue.merge_refused event after 2h, got %d", n)
		}
		if mergeNotifs(isPerm.ID) != 1 {
			t.Fatalf("expected 1 manager merge_refused notification after 2h, got %d", mergeNotifs(isPerm.ID))
		}

		// 2. Temporary refusal wakes lead once per head, and resolves when head moves before escalation.
		isTemp, prTemp, brTemp, headTemp := openPR("Temporary refusal", coder.UserID, coderRA)
		tempReason := "Commits from open PR #99 must merge into main first"
		e.ok(e.recordTemporaryMergeRefusalOnce(ctx, systemActor, proj, isTemp.ID, repoID, prTemp, headTemp, tempReason))
		e.ok(e.recordTemporaryMergeRefusalOnce(ctx, systemActor, proj, isTemp.ID, repoID, prTemp, headTemp, tempReason))
		if mergeNotifs(isTemp.ID) != 0 {
			t.Fatalf("expected 0 manager merge_refused notifications while temporary refusal deferred, got %d", mergeNotifs(isTemp.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND cause_kind = 'temporary'`, isTemp.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected 1 temporary merge_refused row, got %d", n)
		}
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); n != 2 {
			t.Fatalf("expected 1 lead_stuck wake for temporary refusal (total 2), got %d", n)
		}
		var tempBody string
		e.ok(e.DB.Q().Get(ctx, &tempBody, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC, id DESC LIMIT 1`, jobReasonLeadStuck))
		if !strings.Contains(tempBody, fmt.Sprintf("PR #%d", prTemp)) || !strings.Contains(tempBody, shortSHA(headTemp)) || !strings.Contains(tempBody, "PR #99") {
			t.Fatalf("unexpected temporary merge_refused message:\n%s", tempBody)
		}
		headTemp2 := repo.Commit(brTemp, "bot", "New push")
		repo.SetPullHead(prTemp, headTemp2)
		readRepos()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND resolved_at IS NOT NULL AND escalated_at IS NULL`, isTemp.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected temporary merge_refused resolved when head moved, got %d", n)
		}
		if mergeNotifs(isTemp.ID) != 0 {
			t.Fatalf("expected 0 manager merge_refused notifications after resolved temporary refusal, got %d", mergeNotifs(isTemp.ID))
		}

		// 3. Issue assigned to top lead itself (no parent): goes straight to managers, no lead_stuck_events.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE agent_id = ? AND talk_id IS NOT NULL AND state IN ('queued', 'running')`, fake.Now().UnixMilli(), f.bot.UserID)
		isLeadOwn, _, _, _ := openPR("Lead own PR", f.bot.UserID, f.ra)
		fake.Pass(noChecksGrace + time.Second)
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isLeadOwn.ID); n != 1 {
			t.Fatalf("expected issue.merge_refused for lead's own PR, got %d", n)
		}
		if mergeNotifs(isLeadOwn.ID) != 1 {
			t.Fatalf("expected 1 manager merge_refused notification for lead's own PR, got %d", mergeNotifs(isLeadOwn.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isLeadOwn.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events for lead's own PR, got %d", n)
		}

		// 4. Outside issue stays with people (no lead_stuck_events).
		isOutside, _, _, _ := openPR("Outside PR", coder.UserID, coderRA)
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, isOutside.ID)
		fake.Pass(noChecksGrace + time.Second)
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isOutside.ID); n != 1 {
			t.Fatalf("expected issue.merge_refused for outside issue, got %d", n)
		}
		if mergeNotifs(isOutside.ID) != 1 {
			t.Fatalf("expected 1 manager merge_refused notification for outside issue, got %d", mergeNotifs(isOutside.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isOutside.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events for outside issue, got %d", n)
		}

		// 5. lead_watch off: goes straight to managers, no lead_stuck_events.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsLeadWatch: ptr(false)}))(t)
		isOff, _, _, _ := openPR("Switch off PR", coder.UserID, coderRA)
		fake.Pass(noChecksGrace + time.Second)
		readRepos()
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isOff.ID); n != 1 {
			t.Fatalf("expected issue.merge_refused with lead_watch off, got %d", n)
		}
		if mergeNotifs(isOff.ID) != 1 {
			t.Fatalf("expected 1 manager merge_refused notification with lead_watch off, got %d", mergeNotifs(isOff.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isOff.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events with lead_watch off, got %d", n)
		}

		// 6. When the lead made the refused merge_pull_request call itself: no lead_stuck_events or wake.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE agent_id = ? AND talk_id IS NOT NULL AND state IN ('queued', 'running')`, fake.Now().UnixMilli(), f.bot.UserID)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsLeadWatch: ptr(true),
			AgentsMerge:     ptr(mergeTopAgent),
		}))(t)
		e.sql(`UPDATE projects SET agents_merge_reviewed = FALSE WHERE id = ?`, e.p.ID)
		repo.SetMergeMethods(false, false, false)
		isSelfCall, _, _, headSelf := openPR("Lead self-call refused", coder.UserID, coderRA)
		e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
			VALUES (?, ?, ?, ?, ?, 'ok', '[]', ?)`, store.NewID(), isSelfCall.ID, f.bot.UserID, coder.UserID, headSelf, fake.Now().UnixMilli())
		passCI(headSelf)
		readRepos()
		mj := handoffOneJob(t, e, f.ra, "inst-lead")
		if mj.Reason != jobReasonMerge {
			t.Fatalf("expected merge job for lead, got %+v", mj)
		}
		_, callErr := e.MergeIssuePullRequest(ctx, actorForJob(t, e, f.bot.UserID, mj.ID), isSelfCall.ID)
		e.refused(callErr, "merge_refused")
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isSelfCall.ID); n != 1 {
			t.Fatalf("expected 1 issue.merge_refused for lead's own refused call, got %d", n)
		}
		if mergeNotifs(isSelfCall.ID) != 1 {
			t.Fatalf("expected 1 manager merge_refused notification for lead's own refused call, got %d", mergeNotifs(isSelfCall.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isSelfCall.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events when lead made the refused call itself, got %d", n)
		}

		// 7. Assignee is a person or another agent (author is still coder under lead):
		// do not defer; record issue.merge_refused immediately without lead_stuck_events.
		repo.SetMergeMethods(false, true, true)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsLeadWatch: ptr(true),
			AgentsMerge:     ptr(mergeAuto),
		}))(t)
		otherCoder := e.runnerAgent(e.owner, "MergeOtherCoder")
		must(e.SetAgentSetup(ctx, e.owner, otherCoder.UserID, AgentSetupInput{
			RunnerID: &coderPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		for _, tc := range []struct {
			name     string
			assignee string
		}{
			{"person", e.owner.UserID},
			{"other agent", otherCoder.UserID},
		} {
			isOther, _, _, _ := openPR("Merge refused assigned to "+tc.name, coder.UserID, coderRA)
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, tc.assignee, isOther.ID)
			fake.Pass(noChecksGrace + time.Second)
			readRepos()
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isOther.ID); n != 1 {
				t.Fatalf("%s: expected 1 issue.merge_refused immediately, got %d", tc.name, n)
			}
			if mergeNotifs(isOther.ID) != 1 {
				t.Fatalf("%s: expected 1 manager merge_refused notification immediately, got %d", tc.name, mergeNotifs(isOther.ID))
			}
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isOther.ID); n != 0 {
				t.Fatalf("%s: expected 0 lead_stuck_events when assignee != author, got %d", tc.name, n)
			}
		}

		// 8. Assignee changed before the lead could be woken (lead paused):
		// escalate while cause is still open; resolve silently once cause is gone.
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, fake.Now().UnixMilli(), f.bot.UserID)
		for _, tc := range []struct {
			name     string
			assignee string
		}{
			{"person", e.owner.UserID},
			{"other agent", otherCoder.UserID},
		} {
			isRe, _, _, _ := openPR("Merge refused reassigned "+tc.name, coder.UserID, coderRA)
			fake.Pass(noChecksGrace + time.Second)
			readRepos()
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isRe.ID, stuckCauseMergeRefused); n != 1 {
				t.Fatalf("%s: expected 1 unwoken merge_refused event while lead paused, got %d", tc.name, n)
			}
			if mergeNotifs(isRe.ID) != 0 {
				t.Fatalf("%s: expected 0 manager merge_refused notifications before escalation, got %d", tc.name, mergeNotifs(isRe.ID))
			}
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, tc.assignee, isRe.ID)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NOT NULL AND passed_on_at IS NULL`, isRe.ID, stuckCauseMergeRefused); n != 1 {
				t.Fatalf("%s: expected unwoken merge_refused escalated when reassigned, got %d", tc.name, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.merge_refused'`, isRe.ID); n != 2 {
				t.Fatalf("%s: expected escalation issue.merge_refused event, got %d", tc.name, n)
			}
			if mergeNotifs(isRe.ID) != 1 {
				t.Fatalf("%s: expected 1 manager merge_refused notification after reassignment escalation, got %d", tc.name, mergeNotifs(isRe.ID))
			}
		}
		isReGone, prReGone, brReGone, _ := openPR("Merge refused reassigned and fixed", coder.UserID, coderRA)
		fake.Pass(noChecksGrace + time.Second)
		readRepos()
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, e.owner.UserID, isReGone.ID)
		headReFixed := repo.Commit(brReGone, "bot", "Fixed head")
		repo.SetPullHead(prReGone, headReFixed)
		readRepos()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND resolved_at IS NOT NULL AND escalated_at IS NULL`, isReGone.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected merge_refused resolved (not escalated) when head moved before reassignment sweep, got %d", n)
		}
		if mergeNotifs(isReGone.ID) != 0 {
			t.Fatalf("expected 0 manager merge_refused notifications when cause cleared, got %d", mergeNotifs(isReGone.ID))
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, f.bot.UserID)

		// 9. Lead woken, then assignee changed to another agent:
		// keep open and escalate after 2h while cause is still open; resolve silently if cause clears.
		isWokenOpen, _, _, _ := openPR("Merge refused woken then reassigned open", coder.UserID, coderRA)
		fake.Pass(noChecksGrace + time.Second)
		readRepos()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWokenOpen.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected 1 woken merge_refused row, got %d", n)
		}
		if mergeNotifs(isWokenOpen.ID) != 0 {
			t.Fatalf("expected 0 manager notifications after waking lead, got %d", mergeNotifs(isWokenOpen.ID))
		}
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, otherCoder.UserID, isWokenOpen.ID)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWokenOpen.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected woken merge_refused kept open after reassignment to another agent, got %d", n)
		}
		if mergeNotifs(isWokenOpen.ID) != 0 {
			t.Fatalf("expected 0 manager notifications before 2h elapses, got %d", mergeNotifs(isWokenOpen.ID))
		}
		fake.Pass(2 * time.Hour)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND escalated_at IS NOT NULL AND passed_on_at IS NULL`, isWokenOpen.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected woken merge_refused escalated after 2h despite reassignment to another agent, got %d", n)
		}
		if mergeNotifs(isWokenOpen.ID) != 1 {
			t.Fatalf("expected 1 manager merge_refused notification after 2h, got %d", mergeNotifs(isWokenOpen.ID))
		}

		isWokenGone, prWokenGone, brWokenGone, _ := openPR("Merge refused woken then reassigned fixed", coder.UserID, coderRA)
		fake.Pass(noChecksGrace + time.Second)
		readRepos()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWokenGone.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected 1 woken merge_refused row for cleared case, got %d", n)
		}
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, otherCoder.UserID, isWokenGone.ID)
		headWokenFixed := repo.Commit(brWokenGone, "bot", "Fixed after wake")
		repo.SetPullHead(prWokenGone, headWokenFixed)
		readRepos()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		fake.Pass(2 * time.Hour)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND resolved_at IS NOT NULL AND escalated_at IS NULL`, isWokenGone.ID, stuckCauseMergeRefused); n != 1 {
			t.Fatalf("expected woken merge_refused resolved when head moved after reassignment, got %d", n)
		}
		if mergeNotifs(isWokenGone.ID) != 0 {
			t.Fatalf("expected 0 manager merge_refused notifications when cause cleared after wake, got %d", mergeNotifs(isWokenGone.ID))
		}
	})
}

func TestLeadWatchOutsideCommit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("OutsideCommitBox", worksForMembers)
		e.clock = fake.Now
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID, Duty: dutyWorks,
		}))(t)
		coderCode := must(e.CreateRunnerCode(ctx, e.owner))(t)
		coderPaired := must(e.PairRunner(ctx, PairRunnerInput{Code: coderCode.Code, Name: "OutsideCoderBox", Platform: "darwin/arm64", Version: "2.2.0"}, "192.0.2.2"))(t)
		coderRA := must(e.RunnerActor(ctx, coderPaired.Token, "192.0.2.2"))(t)
		coder := e.runnerAgent(e.owner, "OutsideCoder")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &coderPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsFollow: ptr(followNever),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		inProgress := e.p.status("In Progress")

		openPR := func(title, assignee string, ra RunnerActor) (IssueDetail, int64, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &assignee, StatusID: &inProgress})
			rj := handoffOneJob(t, e, ra, "inst-out")
			repo.Branch(rj.Repo.Branch, "main")
			h1 := repo.CommitWithFiles(rj.Repo.Branch, "bot", title, github.CommitFile{
				SHA: "w-" + store.NewID()[:6], Filename: "work.go", Status: "modified", Additions: 1, Changes: 1, Patch: "@@ -1 +1 @@\n-a\n+b",
			})
			pr := must(e.RunnerPullRequest(ctx, ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: is.Key + " " + title, Body: "",
			}))(t)
			e.ok(e.RunnerEnd(ctx, ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, pr.Number, rj.Repo.Branch
		}
		readWithCI := func(sha string) {
			t.Helper()
			s := repo.AddCheckSuite(sha, "completed", "success")
			repo.AddCheckRun(s, "ci", "completed", "success", "")
			repo.Build(sha, "SUCCESS")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
		}

		// 1. With eligible lead: issue.pull_outside_commit has 0 notifications, lead gets 1 wake,
		// escalated to managers via issue.review_needed after 2h.
		isOut, prOut, brOut := openPR("Outside commit with lead", coder.UserID, coderRA)
		hOut := repo.CommitWithFiles(brOut, "alice", "External edit", github.CommitFile{
			SHA: "ext-1", Filename: "ext.go", Status: "added", Additions: 1, Changes: 1,
		})
		repo.SetPullHead(prOut, hOut)
		readWithCI(hOut)
		readWithCI(hOut)
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.pull_outside_commit'`, isOut.ID); n != 1 {
			t.Fatalf("expected 1 issue.pull_outside_commit event, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.pull_outside_commit'`, isOut.ID); n != 0 {
			t.Fatalf("expected 0 notifications on issue.pull_outside_commit, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed'`, isOut.ID); n != 0 {
			t.Fatalf("expected 0 manager notifications before escalation, got %d", n)
		}
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		fake.Pass(time.Minute)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck); n != 1 {
			t.Fatalf("expected exactly 1 lead_stuck wake for outside commit, got %d", n)
		}
		var outBody string
		e.ok(e.DB.Q().Get(ctx, &outBody, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC, id DESC LIMIT 1`, jobReasonLeadStuck))
		if !strings.Contains(outBody, fmt.Sprintf("PR #%d", prOut)) || !strings.Contains(outBody, shortSHA(hOut)) || !strings.Contains(outBody, "cannot merge") {
			t.Fatalf("unexpected outside_commit lead message:\n%s", outBody)
		}
		fake.Pass(2 * time.Hour)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed' AND n.user_id = ?`, isOut.ID, e.owner.UserID); n != 1 {
			t.Fatalf("expected 1 manager escalation notification after 2h, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.pull_outside_commit'`, isOut.ID); n != 0 {
			t.Fatalf("expected issue.pull_outside_commit to stay notification-free after escalation, got %d", n)
		}

		// 2. Resolved when PR moves to a runner-pushed head before sweep wakes the lead.
		isRes, prRes, brRes := openPR("Resolved outside commit", coder.UserID, coderRA)
		hOutRes := repo.CommitWithFiles(brRes, "alice", "External edit 2", github.CommitFile{
			SHA: "ext-2", Filename: "ext2.go", Status: "added", Additions: 1, Changes: 1,
		})
		repo.SetPullHead(prRes, hOutRes)
		readWithCI(hOutRes)
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND resolved_at IS NULL`, isRes.ID, stuckCauseOutsideCommit); n != 1 {
			t.Fatalf("expected 1 unwoken outside_commit row, got %d", n)
		}
		hFixed := repo.CommitWithFiles(brRes, "bot", "Runner fix", github.CommitFile{
			SHA: "fix-2", Filename: "fix2.go", Status: "added", Additions: 1, Changes: 1,
		})
		repo.SetPullHead(prRes, hFixed)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isRes.ID, repoID, prRes, hFixed, coder.UserID, fake.Now().UnixMilli())
		readWithCI(hFixed)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND resolved_at IS NOT NULL AND woken_at IS NULL`, isRes.ID, stuckCauseOutsideCommit); n != 1 {
			t.Fatalf("expected outside_commit resolved before waking lead, got %d", n)
		}

		// 3. Without lead (lead's own PR): history only, 0 lead_stuck_events, 0 notifications.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE agent_id = ? AND talk_id IS NOT NULL AND state IN ('queued', 'running')`, fake.Now().UnixMilli(), f.bot.UserID)
		isNoLead, prNoLead, brNoLead := openPR("Outside commit no lead", f.bot.UserID, f.ra)
		hNoLead := repo.CommitWithFiles(brNoLead, "alice", "External edit 3", github.CommitFile{
			SHA: "ext-3", Filename: "ext3.go", Status: "added", Additions: 1, Changes: 1,
		})
		repo.SetPullHead(prNoLead, hNoLead)
		readWithCI(hNoLead)
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.pull_outside_commit'`, isNoLead.ID); n != 1 {
			t.Fatalf("expected 1 issue.pull_outside_commit without lead, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isNoLead.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events without lead, got %d", n)
		}

		// 4. With lead_watch off: history only, 0 lead_stuck_events.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsLeadWatch: ptr(false)}))(t)
		isOff, prOff, brOff := openPR("Outside commit switch off", coder.UserID, coderRA)
		hOff := repo.CommitWithFiles(brOff, "alice", "External edit 4", github.CommitFile{
			SHA: "ext-4", Filename: "ext4.go", Status: "added", Additions: 1, Changes: 1,
		})
		repo.SetPullHead(prOff, hOff)
		readWithCI(hOff)
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'issue.pull_outside_commit'`, isOff.ID); n != 1 {
			t.Fatalf("expected 1 issue.pull_outside_commit with lead_watch off, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isOff.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events with lead_watch off, got %d", n)
		}

		// 5. Assignee is a person or another agent (author is still coder under lead):
		// do not defer; managers receive issue.review_needed immediately while pull_outside_commit stays silent.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsLeadWatch: ptr(true)}))(t)
		otherCoder := e.runnerAgent(e.owner, "OutsideOtherCoder")
		must(e.SetAgentSetup(ctx, e.owner, otherCoder.UserID, AgentSetupInput{
			RunnerID: &coderPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		for i, tc := range []struct {
			name     string
			assignee string
		}{
			{"person", e.owner.UserID},
			{"other agent", otherCoder.UserID},
		} {
			isOther, prOther, brOther := openPR("Outside commit assigned to "+tc.name, coder.UserID, coderRA)
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, tc.assignee, isOther.ID)
			hOther := repo.CommitWithFiles(brOther, "alice", "External edit other", github.CommitFile{
				SHA: fmt.Sprintf("ext-o-%d", i), Filename: fmt.Sprintf("exto%d.go", i), Status: "added", Additions: 1, Changes: 1,
			})
			repo.SetPullHead(prOther, hOther)
			readWithCI(hOther)
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isOther.ID); n != 0 {
				t.Fatalf("%s: expected 0 lead_stuck_events when assignee != author, got %d", tc.name, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.pull_outside_commit'`, isOther.ID); n != 0 {
				t.Fatalf("%s: expected 0 notifications on issue.pull_outside_commit, got %d", tc.name, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed' AND n.user_id = ?`, isOther.ID, e.owner.UserID); n != 1 {
				t.Fatalf("%s: expected 1 manager issue.review_needed notification immediately, got %d", tc.name, n)
			}
		}

		// 6. Assignee changed before the lead could be woken (lead paused):
		// escalate unwoken event to managers while outside commit is still on the head.
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, fake.Now().UnixMilli(), f.bot.UserID)
		for i, tc := range []struct {
			name     string
			assignee string
		}{
			{"person", e.owner.UserID},
			{"other agent", otherCoder.UserID},
		} {
			isRe, prRe, brRe := openPR("Outside commit reassigned "+tc.name, coder.UserID, coderRA)
			hRe := repo.CommitWithFiles(brRe, "alice", "External edit reassigned", github.CommitFile{
				SHA: fmt.Sprintf("ext-r-%d", i), Filename: fmt.Sprintf("extr%d.go", i), Status: "added", Additions: 1, Changes: 1,
			})
			repo.SetPullHead(prRe, hRe)
			readWithCI(hRe)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isRe.ID, stuckCauseOutsideCommit); n != 1 {
				t.Fatalf("%s: expected 1 unwoken outside_commit row while lead paused, got %d", tc.name, n)
			}
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, tc.assignee, isRe.ID)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NOT NULL AND passed_on_at IS NULL`, isRe.ID, stuckCauseOutsideCommit); n != 1 {
				t.Fatalf("%s: expected unwoken outside_commit escalated when reassigned, got %d", tc.name, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed' AND n.user_id = ?`, isRe.ID, e.owner.UserID); n != 1 {
				t.Fatalf("%s: expected 1 manager escalation notification, got %d", tc.name, n)
			}
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, f.bot.UserID)

		// 7. Lead woken, then assignee changed to another agent:
		// keep open and escalate after 2h while outside commit remains; resolve silently if fixed.
		isWokenOpen, prWokenOpen, brWokenOpen := openPR("Outside commit woken then reassigned open", coder.UserID, coderRA)
		hWokenOut := repo.CommitWithFiles(brWokenOpen, "alice", "External edit woken open", github.CommitFile{
			SHA: "ext-wo-1", Filename: "extwo1.go", Status: "added", Additions: 1, Changes: 1,
		})
		repo.SetPullHead(prWokenOpen, hWokenOut)
		readWithCI(hWokenOut)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWokenOpen.ID, stuckCauseOutsideCommit); n != 1 {
			t.Fatalf("expected 1 woken outside_commit row, got %d", n)
		}
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, otherCoder.UserID, isWokenOpen.ID)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWokenOpen.ID, stuckCauseOutsideCommit); n != 1 {
			t.Fatalf("expected woken outside_commit kept open after reassignment to another agent, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed'`, isWokenOpen.ID); n != 0 {
			t.Fatalf("expected 0 manager notifications before 2h elapses, got %d", n)
		}
		fake.Pass(2 * time.Hour)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND escalated_at IS NOT NULL AND passed_on_at IS NULL`, isWokenOpen.ID, stuckCauseOutsideCommit); n != 1 {
			t.Fatalf("expected woken outside_commit escalated after 2h despite reassignment to another agent, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed' AND n.user_id = ?`, isWokenOpen.ID, e.owner.UserID); n != 1 {
			t.Fatalf("expected 1 manager escalation notification after 2h, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.pull_outside_commit'`, isWokenOpen.ID); n != 0 {
			t.Fatalf("expected issue.pull_outside_commit to stay notification-free, got %d", n)
		}

		isWokenGone, prWokenGone, brWokenGone := openPR("Outside commit woken then reassigned fixed", coder.UserID, coderRA)
		hWokenOut2 := repo.CommitWithFiles(brWokenGone, "alice", "External edit woken fixed", github.CommitFile{
			SHA: "ext-wo-2", Filename: "extwo2.go", Status: "added", Additions: 1, Changes: 1,
		})
		repo.SetPullHead(prWokenGone, hWokenOut2)
		readWithCI(hWokenOut2)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWokenGone.ID, stuckCauseOutsideCommit); n != 1 {
			t.Fatalf("expected 1 woken outside_commit row for cleared case, got %d", n)
		}
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, otherCoder.UserID, isWokenGone.ID)
		hWokenFix := repo.CommitWithFiles(brWokenGone, "bot", "Runner fix after wake", github.CommitFile{
			SHA: "fix-wo-2", Filename: "fixwo2.go", Status: "added", Additions: 1, Changes: 1,
		})
		repo.SetPullHead(prWokenGone, hWokenFix)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isWokenGone.ID, repoID, prWokenGone, hWokenFix, otherCoder.UserID, fake.Now().UnixMilli())
		readWithCI(hWokenFix)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		fake.Pass(2 * time.Hour)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND resolved_at IS NOT NULL AND escalated_at IS NULL`, isWokenGone.ID, stuckCauseOutsideCommit); n != 1 {
			t.Fatalf("expected woken outside_commit resolved when head pushed by runner after reassignment, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed'`, isWokenGone.ID); n != 0 {
			t.Fatalf("expected 0 manager notifications when outside commit cleared after wake, got %d", n)
		}
	})
}

func TestLeadWatchReviewUnavailable(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("RevUnavailBox", worksForMembers)
		e.clock = fake.Now
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		coderCode := must(e.CreateRunnerCode(ctx, e.owner))(t)
		coderPaired := must(e.PairRunner(ctx, PairRunnerInput{Code: coderCode.Code, Name: "RevCoderBox", Platform: "darwin/arm64", Version: "2.2.0"}, "192.0.2.2"))(t)
		coderRA := must(e.RunnerActor(ctx, coderPaired.Token, "192.0.2.2"))(t)
		coder := e.runnerAgent(e.owner, "RevCoder")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &coderPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
		}))(t)
		revBot := e.runnerAgent(e.owner, "SeparateReviewer")
		must(e.SetAgentSetup(ctx, e.owner, revBot.UserID, AgentSetupInput{
			RunnerID: &coderPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &revBot.UserID, AgentsReviewRounds: ptr(int64(3)), AgentsFollow: ptr(followNever),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		inProgress := e.p.status("In Progress")
		reviewStatus := e.p.status("In Review")
		moveToReview := func(isID string) {
			t.Helper()
			coderJob := handoffOneJob(t, e, coderRA, "inst-rev")
			must(e.UpdateIssue(ctx, actorForJob(t, e, coder.UserID, coderJob.ID), isID, IssueInput{StatusID: &reviewStatus}))(t)
			e.ok(e.RunnerEnd(ctx, coderRA, coderJob.ID, RunnerEndInput{Attempt: coderJob.Attempt, Outcome: "done"}))
		}
		reviewNotifs := func(isID string) int {
			return e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id = ? AND ev.kind = 'issue.review_needed' AND n.user_id = ?`, isID, e.owner.UserID)
		}
		leadWakes := func() int {
			return e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonLeadStuck)
		}
		latestLeadBody := func() string {
			t.Helper()
			var body string
			e.ok(e.DB.Q().Get(ctx, &body, `SELECT body FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC, id DESC LIMIT 1`, jobReasonLeadStuck))
			return body
		}
		var proj Project
		e.ok(e.DB.Q().Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, e.p.ID))

		// 1. Separate reviewer disabled (afterStatusToReview): history and ReviewNote kept,
		// 0 manager notifications before escalation, lead woken once with restart hint, manager notified after 2h.
		e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, fake.Now().UnixMilli(), revBot.UserID)
		isDis := e.issue("Disabled reviewer", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isDis.ID)
		if note := must(e.ReviewNote(ctx, isDis.ID))(t); !strings.Contains(note, "disabled") {
			t.Fatalf("expected ReviewNote to show disabled reason, got %q", note)
		}
		if reviewNotifs(isDis.ID) != 0 {
			t.Fatalf("expected 0 manager notifications while deferred to lead, got %d", reviewNotifs(isDis.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND cause_kind = 'disabled'`, isDis.ID, stuckCauseReviewUnavailable); n != 1 {
			t.Fatalf("expected 1 review_unavailable disabled row, got %d", n)
		}
		wakesBefore := leadWakes()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if leadWakes() != wakesBefore+1 {
			t.Fatalf("expected 1 lead_stuck wake for disabled reviewer, got %d", leadWakes()-wakesBefore)
		}
		if body := latestLeadBody(); !strings.Contains(body, "out of review and back") {
			t.Fatalf("expected lead message to explain moving out of review and back:\n%s", body)
		}
		fake.Pass(2 * time.Hour)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if reviewNotifs(isDis.ID) != 1 {
			t.Fatalf("expected manager notification after 2h escalation, got %d", reviewNotifs(isDis.ID))
		}

		// 2. Separate reviewer re-enabled before sweep without starting a review:
		// event stays open, lead is still woken, and managers are notified after 2h.
		isDisFix := e.issue("Re-enabled reviewer", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isDisFix.ID)
		e.sql(`UPDATE users SET disabled_at = NULL WHERE id = ?`, revBot.UserID)
		wakesBefore = leadWakes()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if leadWakes() != wakesBefore+1 {
			t.Fatalf("expected lead woken after reviewer re-enabled with no review started, got %d", leadWakes()-wakesBefore)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isDisFix.ID, stuckCauseReviewUnavailable); n != 1 {
			t.Fatalf("expected disabled review_unavailable kept open when reviewer re-enabled without review job, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isDisFix.ID, jobReasonReview); n != 0 {
			t.Fatalf("expected 0 review jobs started on re-enable, got %d", n)
		}
		if reviewNotifs(isDisFix.ID) != 0 {
			t.Fatalf("expected 0 manager notifications before 2h, got %d", reviewNotifs(isDisFix.ID))
		}
		fake.Pass(2 * time.Hour)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND escalated_at IS NOT NULL AND resolved_at IS NULL`, isDisFix.ID, stuckCauseReviewUnavailable); n != 1 {
			t.Fatalf("expected re-enabled review_unavailable escalated after 2h, got %d", n)
		}
		if reviewNotifs(isDisFix.ID) != 1 {
			t.Fatalf("expected 1 manager notification after 2h when reviewer re-enabled without review, got %d", reviewNotifs(isDisFix.ID))
		}

		// 2b. Unwoken while the lead is paused, then reviewer enabled/resumed/replaced and lead resumed
		// with no review started: lead is woken and managers are notified after 2h.
		revBot2 := e.runnerAgent(e.owner, "ReplacementReviewer")
		must(e.SetAgentSetup(ctx, e.owner, revBot2.UserID, AgentSetupInput{
			RunnerID: &coderPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		for _, tc := range []struct {
			name    string
			breakFn func()
			fixFn   func()
		}{
			{
				name: "disabled",
				breakFn: func() {
					e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, fake.Now().UnixMilli(), revBot.UserID)
				},
				fixFn: func() {
					e.sql(`UPDATE users SET disabled_at = NULL WHERE id = ?`, revBot.UserID)
				},
			},
			{
				name: "cannot_start paused",
				breakFn: func() {
					e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, fake.Now().UnixMilli(), revBot.UserID)
				},
				fixFn: func() {
					e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, revBot.UserID)
				},
			},
			{
				name: "replaced reviewer",
				breakFn: func() {
					e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, fake.Now().UnixMilli(), revBot.UserID)
				},
				fixFn: func() {
					must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &revBot2.UserID}))(t)
				},
			},
		} {
			e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, fake.Now().UnixMilli(), f.bot.UserID)
			tc.breakFn()
			isWait := e.issue("Unwoken "+tc.name, IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
			moveToReview(isWait.ID)
			wakesBefore = leadWakes()
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if leadWakes() != wakesBefore {
				t.Fatalf("%s: expected 0 wakes while lead paused, got %d", tc.name, leadWakes()-wakesBefore)
			}
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWait.ID, stuckCauseReviewUnavailable); n != 1 {
				t.Fatalf("%s: expected 1 unwoken review_unavailable row, got %d", tc.name, n)
			}
			if reviewNotifs(isWait.ID) != 0 {
				t.Fatalf("%s: expected 0 manager notifications while unwoken, got %d", tc.name, reviewNotifs(isWait.ID))
			}
			tc.fixFn()
			e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, f.bot.UserID)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if leadWakes() != wakesBefore+1 {
				t.Fatalf("%s: expected lead woken after fix and resume with no review started, got %d", tc.name, leadWakes()-wakesBefore)
			}
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWait.ID, stuckCauseReviewUnavailable); n != 1 {
				t.Fatalf("%s: expected review_unavailable kept open after fix and resume, got %d", tc.name, n)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ?`, isWait.ID, jobReasonReview); n != 0 {
				t.Fatalf("%s: expected 0 review jobs started, got %d", tc.name, n)
			}
			if reviewNotifs(isWait.ID) != 0 {
				t.Fatalf("%s: expected 0 manager notifications before 2h, got %d", tc.name, reviewNotifs(isWait.ID))
			}
			fake.Pass(2 * time.Hour)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND escalated_at IS NOT NULL AND resolved_at IS NULL`, isWait.ID, stuckCauseReviewUnavailable); n != 1 {
				t.Fatalf("%s: expected review_unavailable escalated after 2h, got %d", tc.name, n)
			}
			if reviewNotifs(isWait.ID) != 1 {
				t.Fatalf("%s: expected 1 manager notification after 2h, got %d", tc.name, reviewNotifs(isWait.ID))
			}
		}
		e.sql(`UPDATE users SET disabled_at = NULL, agent_paused_at = NULL WHERE id = ?`, revBot.UserID)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &revBot.UserID}))(t)
		e.ok(e.DB.Q().Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, e.p.ID))

		// 3. Separate reviewer cannot start (paused): deferred to lead.
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, fake.Now().UnixMilli(), revBot.UserID)
		isPaused := e.issue("Paused reviewer", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isPaused.ID)
		if reviewNotifs(isPaused.ID) != 0 {
			t.Fatalf("expected 0 manager notifications for paused reviewer with lead, got %d", reviewNotifs(isPaused.ID))
		}
		wakesBefore = leadWakes()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if leadWakes() != wakesBefore+1 {
			t.Fatalf("expected 1 lead_stuck wake for paused reviewer, got %d", leadWakes()-wakesBefore)
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, revBot.UserID)

		// 4. Separate reviewer authored earlier commit (requeueStaleReviewOnce): deferred to lead with PR & head.
		isReq := e.issue("Requeue authored", IssueInput{AssigneeID: &coder.UserID, StatusID: &reviewStatus})
		rjReq := handoffOneJob(t, e, coderRA, "inst-rev")
		repo.Branch(rjReq.Repo.Branch, "main")
		h1 := repo.Commit(rjReq.Repo.Branch, "bot", "First")
		prReq := must(e.RunnerPullRequest(ctx, coderRA, rjReq.ID, RunnerPullRequestInput{
			Attempt: rjReq.Attempt, Branch: rjReq.Repo.Branch, Head: h1, Title: isReq.Key + " Req", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, coderRA, rjReq.ID, RunnerEndInput{Attempt: rjReq.Attempt, Outcome: "done"}))
		h2 := repo.Commit(rjReq.Repo.Branch, "bot", "Second")
		repo.SetPullHead(prReq.Number, h2)
		e.sql(`UPDATE git_changes SET head = ? WHERE repo_id = ? AND number = ?`, h2, repoID, prReq.Number)
		e.sql(`UPDATE agent_job_pushes SET agent_id = ? WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
			revBot.UserID, repoID, prReq.Number, h1)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			isReq.ID, repoID, prReq.Number, h2, coder.UserID, fake.Now().UnixMilli()+1000)
		e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
			VALUES ('rev-stale-1', ?, ?, ?, ?, 'ok', '[]', ?)`, isReq.ID, revBot.UserID, coder.UserID, h1, fake.Now().UnixMilli())
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.requeueStaleReviewOnce(ctx, q, proj, isReq.Issue, repoID, prReq.Number, h2, rjReq.Repo.Branch, "", "")
		}))
		if reviewNotifs(isReq.ID) != 0 {
			t.Fatalf("expected 0 manager notifications for requeue authored with lead, got %d", reviewNotifs(isReq.ID))
		}
		wakesBefore = leadWakes()
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if leadWakes() != wakesBefore+1 {
			t.Fatalf("expected 1 lead_stuck wake for requeue authored, got %d", leadWakes()-wakesBefore)
		}
		reqBody := latestLeadBody()
		if !strings.Contains(reqBody, fmt.Sprintf("PR #%d", prReq.Number)) || !strings.Contains(reqBody, shortSHA(h2)) || !strings.Contains(reqBody, "authored") || !strings.Contains(reqBody, "out of review and back") {
			t.Fatalf("unexpected review_unavailable requeue message:\n%s", reqBody)
		}

		// 5. Lead IS itself the reviewer that cannot start (cannot_start, authored, disabled):
		// managers are notified AT ONCE with 0 lead_stuck_events rows.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &f.bot.UserID, AgentsReviewRounds: ptr(int64(3)),
		}))(t)
		e.ok(e.DB.Q().Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, e.p.ID))

		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, fake.Now().UnixMilli(), f.bot.UserID)
		isLeadPaused := e.issue("Lead reviewer paused", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isLeadPaused.ID)
		if reviewNotifs(isLeadPaused.ID) != 1 {
			t.Fatalf("expected immediate manager notification when lead reviewer is paused, got %d", reviewNotifs(isLeadPaused.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isLeadPaused.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events when lead reviewer is paused, got %d", n)
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, f.bot.UserID)

		isLeadAuth := e.issue("Lead reviewer authored", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, 77, '1111111111111111111111111111111111111111', ?, ?)`,
			isLeadAuth.ID, repoID, f.bot.UserID, fake.Now().UnixMilli())
		moveToReview(isLeadAuth.ID)
		if reviewNotifs(isLeadAuth.ID) != 1 {
			t.Fatalf("expected immediate manager notification when lead reviewer authored work, got %d", reviewNotifs(isLeadAuth.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isLeadAuth.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events when lead reviewer authored work, got %d", n)
		}

		e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, fake.Now().UnixMilli(), f.bot.UserID)
		isLeadDis := e.issue("Lead reviewer disabled", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isLeadDis.ID)
		if reviewNotifs(isLeadDis.ID) != 1 {
			t.Fatalf("expected immediate manager notification when lead reviewer is disabled, got %d", reviewNotifs(isLeadDis.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isLeadDis.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events when lead reviewer is disabled, got %d", n)
		}
		e.sql(`UPDATE users SET disabled_at = NULL WHERE id = ?`, f.bot.UserID)

		// 6. lead_watch off: manager notified at once, 0 lead_stuck_events.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &revBot.UserID, AgentsLeadWatch: ptr(false),
		}))(t)
		e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, fake.Now().UnixMilli(), revBot.UserID)
		isOff := e.issue("Switch off review unavailable", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isOff.ID)
		if reviewNotifs(isOff.ID) != 1 {
			t.Fatalf("expected immediate manager notification with lead_watch off, got %d", reviewNotifs(isOff.ID))
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isOff.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events with lead_watch off, got %d", n)
		}

		// 7. Assignee is a person or another agent (author is still coder under lead):
		// do not defer; managers notified immediately with 0 lead_stuck_events.
		e.sql(`UPDATE users SET disabled_at = NULL WHERE id = ?`, revBot.UserID)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID: &revBot.UserID, AgentsLeadWatch: ptr(true),
		}))(t)
		e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, fake.Now().UnixMilli(), revBot.UserID)
		e.ok(e.DB.Q().Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, e.p.ID))
		otherCoder := e.runnerAgent(e.owner, "RevOtherCoder")
		must(e.SetAgentSetup(ctx, e.owner, otherCoder.UserID, AgentSetupInput{
			RunnerID: &coderPaired.Runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		coderActor := Actor{UserID: coder.UserID, Kind: "agent"}
		for i, tc := range []struct {
			name     string
			assignee string
		}{
			{"person", e.owner.UserID},
			{"other agent", otherCoder.UserID},
		} {
			isOther := e.issue("Review unavailable assigned to "+tc.name, IssueInput{AssigneeID: &tc.assignee, StatusID: &reviewStatus})
			sha := fmt.Sprintf("222222222222222222222222222222222222222%d", i)
			e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
				isOther.ID, repoID, 200+i, sha, coder.UserID, fake.Now().UnixMilli())
			before := isOther.Issue
			before.StatusID = inProgress
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				return e.afterStatusToReview(ctx, q, coderActor, proj, before, isOther.Issue)
			}))
			if reviewNotifs(isOther.ID) != 1 {
				t.Fatalf("%s: expected immediate manager notification when assignee != author, got %d", tc.name, reviewNotifs(isOther.ID))
			}
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, isOther.ID); n != 0 {
				t.Fatalf("%s: expected 0 lead_stuck_events when assignee != author, got %d", tc.name, n)
			}
		}

		// 8. Assignee changed before the lead could be woken (lead paused):
		// escalate unwoken event to managers while reviewer is still disabled.
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, fake.Now().UnixMilli(), f.bot.UserID)
		for _, tc := range []struct {
			name     string
			assignee string
		}{
			{"person", e.owner.UserID},
			{"other agent", otherCoder.UserID},
		} {
			isRe := e.issue("Review unavailable reassigned "+tc.name, IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
			moveToReview(isRe.ID)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isRe.ID, stuckCauseReviewUnavailable); n != 1 {
				t.Fatalf("%s: expected 1 unwoken review_unavailable row while lead paused, got %d", tc.name, n)
			}
			if reviewNotifs(isRe.ID) != 0 {
				t.Fatalf("%s: expected 0 manager notifications before reassignment escalation, got %d", tc.name, reviewNotifs(isRe.ID))
			}
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, tc.assignee, isRe.ID)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NULL AND escalated_at IS NOT NULL AND passed_on_at IS NULL`, isRe.ID, stuckCauseReviewUnavailable); n != 1 {
				t.Fatalf("%s: expected unwoken review_unavailable escalated when reassigned, got %d", tc.name, n)
			}
			if reviewNotifs(isRe.ID) != 1 {
				t.Fatalf("%s: expected 1 manager escalation notification, got %d", tc.name, reviewNotifs(isRe.ID))
			}
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, f.bot.UserID)

		// 9. Lead woken, then assignee changed to another agent:
		// keep open and escalate after 2h both while disabled and even after re-enabled with no review started.
		for _, reenable := range []bool{false, true} {
			label := "disabled"
			if reenable {
				label = "re-enabled without review"
			}
			e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, fake.Now().UnixMilli(), revBot.UserID)
			isWoken := e.issue("Review unavailable woken then reassigned "+label, IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
			moveToReview(isWoken.ID)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWoken.ID, stuckCauseReviewUnavailable); n != 1 {
				t.Fatalf("%s: expected 1 woken review_unavailable row, got %d", label, n)
			}
			if reviewNotifs(isWoken.ID) != 0 {
				t.Fatalf("%s: expected 0 manager notifications after waking lead, got %d", label, reviewNotifs(isWoken.ID))
			}
			e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, otherCoder.UserID, isWoken.ID)
			if reenable {
				e.sql(`UPDATE users SET disabled_at = NULL WHERE id = ?`, revBot.UserID)
			}
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND escalated_at IS NULL AND resolved_at IS NULL`, isWoken.ID, stuckCauseReviewUnavailable); n != 1 {
				t.Fatalf("%s: expected woken review_unavailable kept open after reassignment to another agent, got %d", label, n)
			}
			if reviewNotifs(isWoken.ID) != 0 {
				t.Fatalf("%s: expected 0 manager notifications before 2h elapses, got %d", label, reviewNotifs(isWoken.ID))
			}
			fake.Pass(2 * time.Hour)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND escalated_at IS NOT NULL AND passed_on_at IS NULL AND resolved_at IS NULL`, isWoken.ID, stuckCauseReviewUnavailable); n != 1 {
				t.Fatalf("%s: expected woken review_unavailable escalated after 2h despite reassignment to another agent, got %d", label, n)
			}
			if reviewNotifs(isWoken.ID) != 1 {
				t.Fatalf("%s: expected 1 manager escalation notification after 2h, got %d", label, reviewNotifs(isWoken.ID))
			}
		}

		// 10. Real ways to close review_unavailable, each with 0 manager notifications even after 2h:
		// head moved, issue left review, ok verdict, changes verdict (ignoring an earlier same-ms changes verdict),
		// ok verdict after reassignment, and review job queued.
		openAndMoveToReviewWithPR := func(title string) (IssueDetail, int64, string) {
			t.Helper()
			is := e.issue(title, IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
			rj := handoffOneJob(t, e, coderRA, "inst-rev")
			repo.Branch(rj.Repo.Branch, "main")
			head := repo.Commit(rj.Repo.Branch, "bot", title)
			pr := must(e.RunnerPullRequest(ctx, coderRA, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: head, Title: is.Key + " " + title, Body: "",
			}))(t)
			e.ok(e.ReadGitRepos(ctx))
			must(e.UpdateIssue(ctx, actorForJob(t, e, coder.UserID, rj.ID), is.ID, IssueInput{StatusID: &reviewStatus}))(t)
			e.ok(e.RunnerEnd(ctx, coderRA, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			return is, pr.Number, rj.Repo.Branch
		}
		assertClosedSilently := func(name, isID string) {
			t.Helper()
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			fake.Pass(2 * time.Hour)
			e.ok(e.SweepLeadWatch(ctx, fake.Now()))
			if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND resolved_at IS NOT NULL AND escalated_at IS NULL`, isID, stuckCauseReviewUnavailable); n != 1 {
				t.Fatalf("%s: expected review_unavailable resolved without escalation, got %d", name, n)
			}
			if reviewNotifs(isID) != 0 {
				t.Fatalf("%s: expected 0 manager notifications, got %d", name, reviewNotifs(isID))
			}
		}

		e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, fake.Now().UnixMilli(), revBot.UserID)

		// 10a. Head moves.
		isHeadMoved, prHead, brHead := openAndMoveToReviewWithPR("Head moved closes review_unavailable")
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND cause_key LIKE 'pr:%' AND woken_at IS NOT NULL AND resolved_at IS NULL`, isHeadMoved.ID, stuckCauseReviewUnavailable); n != 1 {
			t.Fatalf("head moved: expected 1 open PR-scoped review_unavailable row, got %d", n)
		}
		newHead := repo.Commit(brHead, "bot", "Moved head")
		repo.SetPullHead(prHead, newHead)
		e.sql(`UPDATE git_changes SET head = ? WHERE repo_id = ? AND number = ?`, newHead, repoID, prHead)
		assertClosedSilently("head moved", isHeadMoved.ID)

		// 10b. Issue leaves review.
		isLeftReview := e.issue("Left review closes review_unavailable", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isLeftReview.ID)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		must(e.UpdateIssue(ctx, e.owner, isLeftReview.ID, IssueInput{StatusID: &inProgress}))(t)
		assertClosedSilently("left review", isLeftReview.ID)

		// 10c. Verdict 'ok' given for the head.
		isOK := e.issue("OK verdict closes review_unavailable", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isOK.ID)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		must(e.ReviewIssue(ctx, e.owner, isOK.ID, ReviewInput{Verdict: "ok"}))(t)
		assertClosedSilently("ok verdict", isOK.ID)

		// 10d. Verdict 'changes' given for the head while still in review (earlier same-ms 'changes' must not close it).
		isChg := e.issue("Changes verdict closes review_unavailable", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
			VALUES (?, ?, ?, ?, '', 'changes', '[]', ?)`, store.NewID(), isChg.ID, e.owner.UserID, coder.UserID, fake.Now().UnixMilli())
		moveToReview(isChg.ID)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND woken_at IS NOT NULL AND resolved_at IS NULL AND escalated_at IS NULL`, isChg.ID, stuckCauseReviewUnavailable); n != 1 {
			t.Fatalf("changes verdict: expected earlier same-ms changes verdict not to close review_unavailable, got %d", n)
		}
		e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
			VALUES (?, ?, ?, ?, '', 'changes', '[]', ?)`, store.NewID(), isChg.ID, e.owner.UserID, coder.UserID, fake.Now().UnixMilli())
		assertClosedSilently("changes verdict", isChg.ID)

		// 10e. Woken, reassigned to another agent, then verdict given for the head.
		isReVerdict := e.issue("Reassigned verdict closes review_unavailable", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isReVerdict.ID)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, otherCoder.UserID, isReVerdict.ID)
		must(e.ReviewIssue(ctx, e.owner, isReVerdict.ID, ReviewInput{Verdict: "ok"}))(t)
		assertClosedSilently("reassigned verdict", isReVerdict.ID)

		// 10f. Review job queued (re-enable reviewer, move out of review and back).
		isJobQueued := e.issue("Review job queued closes review_unavailable", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		moveToReview(isJobQueued.ID)
		e.ok(e.SweepLeadWatch(ctx, fake.Now()))
		e.sql(`UPDATE users SET disabled_at = NULL WHERE id = ?`, revBot.UserID)
		must(e.UpdateIssue(ctx, e.owner, isJobQueued.ID, IssueInput{StatusID: &inProgress}))(t)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			cur, err := loadIssue(ctx, q, isJobQueued.ID)
			if err != nil {
				return err
			}
			before := cur
			if err := q.Exec(ctx, `UPDATE issues SET status_id = ? WHERE id = ?`, reviewStatus, cur.ID); err != nil {
				return err
			}
			cur.StatusID = reviewStatus
			return e.afterStatusToReview(ctx, q, coderActor, proj, before, cur)
		}))
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ? AND state = 'queued'`, isJobQueued.ID, jobReasonReview); n != 1 {
			t.Fatalf("review job queued: expected 1 queued review job, got %d", n)
		}
		assertClosedSilently("review job queued", isJobQueued.ID)

		e.sql(`UPDATE users SET agent_paused_at = NULL, disabled_at = NULL WHERE id = ?`, f.bot.UserID)
		e.sql(`UPDATE users SET disabled_at = NULL WHERE id = ?`, revBot.UserID)
	})
}

func TestLeadWatchNewCausesDoNotBlockReviewRoundsOrNeedsYou(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("NoBlockBox", worksForMembers)
		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		coder := e.runnerAgent(e.owner, "NoBlockCoder")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
		}))(t)
		revBot := e.runnerAgent(e.owner, "NoBlockReviewer")
		must(e.SetAgentSetup(ctx, e.owner, revBot.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		inProgress := e.p.status("In Progress")
		now := e.clock().UnixMilli()

		causes := []struct {
			cause     string
			escalated bool
		}{
			{stuckCauseMergeRefused, false},
			{stuckCauseMergeRefused, true},
			{stuckCauseOutsideCommit, false},
			{stuckCauseReviewUnavailable, false},
		}

		// 1. Raising agents_review_rounds continues waiting review-limit issues even with open rows of the new causes.
		for i, tc := range causes {
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
				AgentsReviewerID:   &revBot.UserID,
				AgentsReviewRounds: ptr(int64(1)),
			}))(t)
			var proj Project
			e.ok(e.DB.Q().Get(ctx, &proj, `SELECT * FROM projects WHERE id = ?`, e.p.ID))
			is := e.issue(fmt.Sprintf("Review limit %s %d", tc.cause, i), IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
				VALUES (?, ?, ?, ?, 'aaaa', 'changes', '[]', ?)`, store.NewID(), is.ID, revBot.UserID, coder.UserID, now)
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				return e.waitForReviewPerson(ctx, q, proj, is.Issue, coder.UserID, reviewLimitMessage(1, 1))
			}))
			var escalatedAt *int64
			if tc.escalated {
				escalatedAt = &now
			}
			e.sql(`INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, cause_kind, detail, escalated_at, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, '', 'open cause', ?, ?)`,
				store.NewID(), e.p.ID, is.ID, f.bot.UserID, coder.UserID, tc.cause, fmt.Sprintf("pr:r:%d:aaaa", 10+i), escalatedAt, now)
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
				AgentsReviewRounds: ptr(int64(2)),
			}))(t)
			var stateAfter *string
			e.ok(e.DB.Q().Get(ctx, &stateAfter, `SELECT agent_state FROM issues WHERE id = ?`, is.ID))
			if deref(stateAfter) == agentWaiting {
				t.Fatalf("cause %s (escalated=%v): expected issue to continue after raising agents_review_rounds, still waiting", tc.cause, tc.escalated)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ? AND state = 'queued'`, is.ID, jobReasonReviewChanges); n != 1 {
				t.Fatalf("cause %s (escalated=%v): expected queued review_changes job after raise, got %d", tc.cause, tc.escalated, n)
			}
		}

		// 1b. Review-limit notice sent straight to managers (no review_limit row because the
		// 24h cap of 3 stuck events was already filled by the new causes), followed by an
		// outside_commit issue.review_needed notice: raising agents_review_rounds still continues it.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewerID:   &revBot.UserID,
			AgentsReviewRounds: ptr(int64(1)),
		}))(t)
		var capProj Project
		e.ok(e.DB.Q().Get(ctx, &capProj, `SELECT * FROM projects WHERE id = ?`, e.p.ID))
		isCap := e.issue("Review limit hidden by outside commit", IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isCap.ID)
		e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
			VALUES (?, ?, ?, ?, 'cccc', 'changes', '[]', ?)`, store.NewID(), isCap.ID, revBot.UserID, coder.UserID, now)
		for i, cause := range []string{stuckCauseMergeRefused, stuckCauseOutsideCommit, stuckCauseReviewUnavailable} {
			e.sql(`INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, cause_kind, detail, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, '', 'cap filler', ?)`,
				store.NewID(), e.p.ID, isCap.ID, f.bot.UserID, coder.UserID, cause, fmt.Sprintf("pr:r:%d:cccc", 90+i), now)
		}
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.waitForReviewPerson(ctx, q, capProj, isCap.Issue, coder.UserID, reviewLimitMessage(1, 1))
		}))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ?`, isCap.ID, stuckCauseReviewLimit); n != 0 {
			t.Fatalf("expected 0 review_limit rows when daily cap filled, got %d", n)
		}
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.deferOutsideCommitToLead(ctx, q, capProj, isCap.Issue, coder.UserID, "pr:r:99:cccc", "PR #99 has commit cccc that was not pushed by Kura")
		}))
		var newestNeed string
		e.ok(e.DB.Q().Get(ctx, &newestNeed, `SELECT new_value FROM events WHERE issue_id = ? AND kind = 'issue.review_needed' ORDER BY id DESC LIMIT 1`, isCap.ID))
		if strings.HasPrefix(newestNeed, reviewLimitPrefix) {
			t.Fatalf("expected outside_commit issue.review_needed to be newest event, got %q", newestNeed)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsReviewRounds: ptr(int64(2)),
		}))(t)
		var capStateAfter *string
		e.ok(e.DB.Q().Get(ctx, &capStateAfter, `SELECT agent_state FROM issues WHERE id = ?`, isCap.ID))
		if deref(capStateAfter) == agentWaiting {
			t.Fatal("expected capped review-limit issue to continue after raising agents_review_rounds despite later outside_commit notice, still waiting")
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ? AND state = 'queued'`, isCap.ID, jobReasonReviewChanges); n != 1 {
			t.Fatalf("expected queued review_changes job after raise for capped issue, got %d", n)
		}

		// 2. Needs you still shows a failed job next to an open unwoken row of any of the new causes,
		// including when the failed job itself was already escalated to people.
		inNeedsYou := func(issueID string) (bool, string) {
			ny := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
			for _, it := range ny.Items {
				if it.Issue.ID == issueID {
					return true, it.Reason
				}
			}
			return false, ""
		}
		for i, cause := range []string{stuckCauseMergeRefused, stuckCauseOutsideCommit, stuckCauseReviewUnavailable} {
			is := e.issue(fmt.Sprintf("Failed next to %s", cause), IssueInput{AssigneeID: &coder.UserID, StatusID: &inProgress})
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			jobID := store.NewID()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at, ended_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', 'failed', 1, 'exit 1', ?, ?)`,
				jobID, coder.UserID, is.ID, e.p.ID, f.runner.ID, now, now)
			e.sql(`INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, cause_job_id, cause_kind, detail, escalated_at, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'failed', 'exit 1', ?, ?)`,
				store.NewID(), e.p.ID, is.ID, f.bot.UserID, coder.UserID, stuckCauseJobFailed, "job:"+jobID, jobID, now, now)
			e.sql(`INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, cause_kind, detail, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, '', 'open cause', ?)`,
				store.NewID(), e.p.ID, is.ID, f.bot.UserID, coder.UserID, cause, fmt.Sprintf("pr:r:%d:bbbb", 50+i), now)
			if shown, reason := inNeedsYou(is.ID); !shown || reason != "failed" {
				t.Fatalf("cause %s: expected failed issue to remain visible in NeedsYou, shown=%v reason=%q", cause, shown, reason)
			}
		}
	})
}

func TestSweepLeadStuckPast200Rows(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		lead := e.runnerAgent(e.owner, "SweepLead")
		coder := e.runnerAgent(e.owner, "SweepCoder")
		doneStatus := e.p.status("Done")
		waiting := e.issue("Still waiting at CI limit", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`UPDATE issues SET agent_state = ? WHERE id = ?`, agentWaiting, waiting.ID)
		resolved := e.issue("Already resolved", IssueInput{AssigneeID: &coder.UserID})
		must(e.UpdateIssue(ctx, e.owner, resolved.ID, IssueInput{StatusID: &doneStatus}))(t)

		now := e.clock()
		nowMs := now.UnixMilli()
		baseMs := now.Add(-10 * time.Minute).UnixMilli()

		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			for i := 1; i <= maxLeadSweepBatch; i++ {
				if err := q.Exec(ctx, `INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, detail, woken_at, escalated_at, created_at)
					VALUES (?, ?, ?, ?, ?, ?, ?, 'waiting', ?, NULL, ?)`,
					fmt.Sprintf("ev-open-%03d", i), e.p.ID, waiting.ID, lead.UserID, coder.UserID, stuckCauseCILimit, fmt.Sprintf("ci:%d", i), nowMs, baseMs); err != nil {
					return err
				}
				if err := q.Exec(ctx, `INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, detail, woken_at, escalated_at, created_at)
					VALUES (?, ?, ?, ?, ?, ?, ?, 'waiting', ?, ?, ?)`,
					fmt.Sprintf("ev-esc-%03d", i), e.p.ID, waiting.ID, lead.UserID, coder.UserID, stuckCauseCILimit, fmt.Sprintf("ci-esc:%d", i), baseMs, baseMs, baseMs); err != nil {
					return err
				}
			}
			// Both trailing events share created_at with row 200 to cover keyset tie-breaking.
			if err := q.Exec(ctx, `INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, detail, woken_at, escalated_at, created_at)
				VALUES ('ev-open-201', ?, ?, ?, ?, ?, 'ci:201', 'resolved', ?, NULL, ?)`,
				e.p.ID, resolved.ID, lead.UserID, coder.UserID, stuckCauseCILimit, nowMs, baseMs); err != nil {
				return err
			}
			return q.Exec(ctx, `INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, detail, woken_at, escalated_at, created_at)
				VALUES ('ev-esc-201', ?, ?, ?, ?, ?, 'ci-esc:201', 'resolved', ?, ?, ?)`,
				e.p.ID, resolved.ID, lead.UserID, coder.UserID, stuckCauseCILimit, baseMs, baseMs, baseMs)
		}))

		e.ok(e.sweepLeadStuck(ctx, now))

		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND resolved_at IS NULL`, waiting.ID); n != 2*maxLeadSweepBatch {
			t.Fatalf("expected all %d active stuck events to stay unresolved, got %d", 2*maxLeadSweepBatch, n)
		}
		for _, id := range []string{"ev-open-201", "ev-esc-201"} {
			var resolvedAt *int64
			e.ok(e.DB.Q().Get(ctx, &resolvedAt, `SELECT resolved_at FROM lead_stuck_events WHERE id = ?`, id))
			if resolvedAt == nil || *resolvedAt != nowMs {
				t.Fatalf("expected %s to be resolved at %d, got %v", id, nowMs, resolvedAt)
			}
		}
	})
}

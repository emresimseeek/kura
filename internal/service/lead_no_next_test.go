package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

type noNextFixture struct {
	*runnerFixture
	repoID     string
	lead       Actor
	leadNodeID string
	coder      Actor
	baseMs     int64
}

func newNoNextFixture(t *testing.T, e *env) *noNextFixture {
	t.Helper()
	ctx := t.Context()
	f := e.runnerSetup("NetBox", worksForMembers)
	f.poll("inst-net", nil, 4)

	lead := f.bot
	coder := e.runnerAgent(e.owner, "CoderBot")
	must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
		RunnerID: &f.runner.ID, Program: "codex", Model: "gpt-5", WorksFor: worksForMembers, Enabled: true,
	}))(t)
	leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
		Role: "Lead", AgentID: lead.UserID,
	}))(t)
	must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
		Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID,
	}))(t)
	must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
		AgentsRun:        ptr(true),
		AgentsRights:     ptr(rightsFull),
		AgentsMerge:      ptr(mergeTopAgent),
		AgentsReviewerID: &lead.UserID,
		AgentsLeadWatch:  ptr(true),
	}))(t)

	repoID := store.NewID()
	baseMs := f.now.UnixMilli()
	e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, default_branch, next_read_at, created_at)
		VALUES (?, ?, 9101, 'nova-works/net', 'main', ?, ?)`, repoID, e.ws.ID, baseMs, baseMs)

	return &noNextFixture{
		runnerFixture: f,
		repoID:        repoID,
		lead:          lead,
		leadNodeID:    leadNode.ID,
		coder:         coder,
		baseMs:        baseMs,
	}
}

func (nf *noNextFixture) pairExtraRunner(name string) (Runner, Actor) {
	nf.t.Helper()
	ctx := nf.t.Context()
	code := must(nf.CreateRunnerCode(ctx, nf.owner))(nf.t)
	paired := must(nf.PairRunner(ctx, PairRunnerInput{Code: code.Code, Name: name, Platform: "darwin/arm64", Version: "2.2.0"}, "192.0.2.2"))(nf.t)
	bot := nf.runnerAgent(nf.owner, name+"Bot")
	must(nf.SetAgentSetup(ctx, nf.owner, bot.UserID, AgentSetupInput{
		RunnerID: &paired.Runner.ID, Program: "codex", Model: "gpt-5", WorksFor: worksForMembers, Enabled: true,
	}))(nf.t)
	must(nf.CreateTeamNode(ctx, nf.owner, nf.p.ID, TeamNodeInput{
		Role: name + "Coder", AgentID: bot.UserID, ParentID: &nf.leadNodeID,
	}))(nf.t)
	return paired.Runner, bot
}

func (nf *noNextFixture) addIssue(title, statusName string, assignee *string) IssueDetail {
	nf.t.Helper()
	is := nf.issue(title, IssueInput{StatusID: ptr(nf.p.status(statusName)), AssigneeID: assignee})
	nf.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
	nf.sql(`UPDATE issues SET agent_state = NULL, agent_state_at = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
		nf.baseMs, nf.baseMs, is.ID)
	return is
}

func (nf *noNextFixture) addKuraPR(issueID string, prNum int64, head, buildState string) {
	nf.addKuraPRState(issueID, prNum, "open", head, buildState)
}

func (nf *noNextFixture) addKuraPRState(issueID string, prNum int64, state, head, buildState string) {
	nf.t.Helper()
	chID := store.NewID()
	var build any
	if buildState != "" {
		build = buildState
	}
	nf.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, build_state, changed_at, created_at)
		VALUES (?, ?, ?, 'Sensitive PR title', 'https://github.com/nova-works/net/pull/1', 'kura', TRUE, FALSE, FALSE, ?, 'main', ?, ?, ?, ?, ?)`,
		chID, nf.repoID, prNum, fmt.Sprintf("kura/pr-%d", prNum), head, state, build, nf.baseMs, nf.baseMs)
	nf.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, created_at)
		VALUES (?, ?, 'hand', TRUE, ?)`, chID, issueID, nf.baseMs)
	nf.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, opened_by_kura, head_sha, head_seen_at, created_at)
		VALUES (?, ?, ?, ?, TRUE, ?, ?, ?)`, nf.repoID, prNum, issueID, fmt.Sprintf("kura/pr-%d", prNum), head, nf.baseMs, nf.baseMs)
}

func (nf *noNextFixture) addFollowedUpdate(issueID string, prNum int64, oldHead, newHead string) {
	nf.t.Helper()
	nf.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, old_value, new_value, created_at)
		VALUES (?, ?, ?, ?, 'system', 'issue.pull_followed', 'head', ?, ?, ?)`,
		store.NewID(), nf.ws.ID, nf.p.ID, issueID, oldHead, newHead, nf.baseMs)
	nf.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
		VALUES (?, ?, ?, ?, ?, NULL, ?)`,
		issueID, nf.repoID, prNum, newHead, nf.coder.UserID, nf.baseMs)
}

func (nf *noNextFixture) addReview(issueID, head, verdict string, at int64) {
	nf.t.Helper()
	nf.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
		VALUES (?, ?, ?, ?, ?, ?, '[]', ?)`,
		store.NewID(), issueID, nf.lead.UserID, nf.coder.UserID, head, verdict, at)
}

func (nf *noNextFixture) addMergeWake(issueID string, prNum int64, head string, holdKind, holdReason string, wakeDueAt *int64, wakeKind string, autoTries int64, stopped bool, namedAt *int64, releaseID string, followActionID string) {
	nf.t.Helper()
	var relArg, actArg any
	if releaseID != "" {
		relArg = releaseID
	}
	if followActionID != "" {
		actArg = followActionID
	}
	nf.sql(`INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, job_id, attempts, refused_reason, refused_at, hold_kind, hold_reason, wait_release_id, wait_release_name, held_at, follow_action_id, auto_tries, wake_due_at, wake_kind, stopped_by_person, named_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, NULL, 1, '', NULL, ?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nf.repoID, prNum, head, issueID, holdKind, holdReason, relArg, nf.baseMs, actArg, autoTries, wakeDueAt, wakeKind, stopped, namedAt, nf.baseMs, nf.baseMs)
}

func (nf *noNextFixture) addJob(id, issueID, agentID, state, reason, waitCause string, notBefore *int64, endedAt *int64) {
	nf.t.Helper()
	nf.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at, started_at, ended_at)
		VALUES (?, ?, ?, ?, ?, 'codex', 'gpt-5', ?, ?, 1, 'Sensitive detail', ?, ?, ?, ?, ?)`,
		id, agentID, issueID, nf.p.ID, nf.runner.ID, reason, state, waitCause, notBefore, nf.baseMs, nf.baseMs, endedAt)
}

func TestLeadNoNextEventsDetectedAndExclusions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		var logs bytes.Buffer
		prevLog := e.Log
		e.Log = slog.New(slog.NewTextHandler(&logs, nil))
		defer func() { e.Log = prevLog }()

		nf := newNoNextFixture(t, e)
		base := nf.now

		// 1. Held PR that never came back (merge wake row with no hold and no wake_due_at).
		heldPR := nf.addIssue("Private held title", "In Review", &nf.coder.UserID)
		nf.addKuraPR(heldPR.ID, 1, "head-held", "passed")
		nf.addReview(heldPR.ID, "head-held", "ok", nf.baseMs)
		nf.addMergeWake(heldPR.ID, 1, "head-held", "", "Private hold note", nil, "", 0, false, nil, "", "")

		// 2. Review skipped because reviewer had another job (no row in agent_review_wakes).
		skippedRev := nf.addIssue("Private review title", "In Review", &nf.coder.UserID)
		nf.addKuraPR(skippedRev.ID, 2, "head-rev", "passed")
		nf.addJob("job-rev-other", skippedRev.ID, nf.lead.UserID, jobDone, "agent_message", "", nil, ptr(nf.baseMs))

		// 3. Update merge ended in conflict on the same head and woke nobody (KUR-446 review finding).
		// Row is set directly rather than through sweepOneMergeWake so the test stays valid after KUR-446.
		conflictPR := nf.addIssue("Private conflict title", "In Review", &nf.coder.UserID)
		nf.addKuraPR(conflictPR.ID, 3, "head-conflict", "passed")
		nf.addReview(conflictPR.ID, "head-conflict", "ok", nf.baseMs)
		nf.addMergeWake(conflictPR.ID, 3, "head-conflict", "", "", nil, "", 0, false, nil, "", "")
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, detail, not_before, created_at, updated_at)
			VALUES ('act-conflict', ?, ?, ?, ?, ?, 3, 'follow', 'kura/pr-3', 'main', 'head-conflict', 'main-1', 'before_merge', 'done', 'conflict', ?, ?, ?)`,
			nf.runner.ID, nf.repoID, e.p.ID, conflictPR.ID, nf.coder.UserID, nf.baseMs, nf.baseMs, nf.baseMs)

		// 4. Accepted outside issue IS recorded and marked outside=true.
		outsideIs := nf.addIssue("External issue", "In Progress", &nf.coder.UserID)
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, outsideIs.ID)

		// 5. Owed review row whose waiting job already ended IS found and snapshots review_wake_json.
		staleRW := nf.addIssue("Stale owed review", "In Review", &nf.coder.UserID)
		nf.addKuraPR(staleRW.ID, 5, "head-rw", "passed")
		nf.addJob("job-rw-ended", staleRW.ID, nf.lead.UserID, jobDone, "agent_message", "", nil, ptr(nf.baseMs))
		e.sql(`INSERT INTO agent_review_wakes (issue_id, project_id, reviewer_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?)`, staleRW.ID, e.p.ID, nf.lead.UserID, nf.baseMs, nf.baseMs)

		// Exclusions: must never be recorded.
		nf.addIssue("Backlog item", "Backlog", &nf.coder.UserID)

		stoppedIs := nf.addIssue("Stopped item", "In Progress", &nf.coder.UserID)
		e.sql(`UPDATE issues SET agent_state = 'stopped' WHERE id = ?`, stoppedIs.ID)

		approvalIs := nf.addIssue("Needs approval", "In Progress", &nf.coder.UserID)
		e.sql(`UPDATE issues SET agent_state = 'needs_approval' WHERE id = ?`, approvalIs.ID)

		nf.addIssue("Human assigned", "In Progress", &e.owner.UserID)
		nf.addIssue("Unassigned no PR", "Todo", nil)

		noRunner := e.agent(e.owner, "ExternalAgent")
		nf.addIssue("No runner agent", "In Progress", &noRunner.UserID)
		noRunnerInTeam := e.agent(e.owner, "ExternalTeamAgent")
		e.sql(`INSERT INTO team_nodes (id, project_id, team_of, role, agent_id, parent_id, position, created_at, updated_at)
			VALUES (?, ?, ?, 'External', ?, ?, 5, ?, ?)`,
			store.NewID(), e.p.ID, e.owner.UserID, noRunnerInTeam.UserID, nf.leadNodeID, nf.baseMs, nf.baseMs)
		nf.addIssue("No runner team agent", "In Progress", &noRunnerInTeam.UserID)

		otherProj := e.project("OffProj", "OFF")
		must(e.UpdateProject(ctx, e.owner, otherProj.ID, ProjectInput{AgentsRun: ptr(true), AgentsLeadWatch: ptr(false)}))(t)
		offAgent := e.runnerAgent(e.owner, "OffCoder")
		must(e.SetAgentSetup(ctx, e.owner, offAgent.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		must(e.CreateTeamNode(ctx, e.owner, otherProj.ID, TeamNodeInput{Role: "Coder", AgentID: offAgent.UserID}))(t)
		offIs := e.issueIn(otherProj.ID, "Lead watch off")
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, offIs.ID)
		e.sql(`UPDATE issues SET assignee_id = ?, created_at = ?, updated_at = ? WHERE id = ?`, offAgent.UserID, nf.baseMs, nf.baseMs, offIs.ID)

		noRunProj := e.project("NoRunProj", "NORUN")
		noRunIs := e.issueIn(noRunProj.ID, "Agents run off")
		e.sql(`UPDATE issues SET assignee_id = ?, created_at = ?, updated_at = ? WHERE id = ?`, nf.coder.UserID, nf.baseMs, nf.baseMs, noRunIs.ID)

		// At 29 minutes: nothing found yet.
		finds29, err := FindNoNextEvents(ctx, e.DB, base.Add(29*time.Minute))
		e.ok(err)
		if len(finds29) != 0 {
			t.Fatalf("expected 0 finds at 29m, got %d: %+v", len(finds29), finds29)
		}

		// On SQLite, verify OpenReadOnly reads the same finds and refuses writes.
		if e.DB.Dialect == store.SQLite && e.DB.Path != "" {
			ro, err := store.OpenReadOnly(ctx, "", e.DB.Path)
			e.ok(err)
			defer ro.Close()
			roFinds, err := FindNoNextEvents(ctx, ro, base.Add(30*time.Minute))
			e.ok(err)
			if len(roFinds) != 5 {
				t.Fatalf("expected 5 finds via OpenReadOnly, got %d", len(roFinds))
			}
			if err := ro.Q().Exec(ctx, `DELETE FROM lead_no_next_events`); err == nil {
				t.Fatal("expected write on OpenReadOnly database to fail")
			}
		}

		// At 30 minutes: all 5 stalled issues are found, zero exclusions.
		at30 := base.Add(30 * time.Minute)
		e.ok(e.SweepLeadWatch(ctx, at30))

		var stored []struct {
			ID             string `db:"id"`
			IssueID        string `db:"issue_id"`
			Outside        bool   `db:"outside"`
			Missing        string `db:"missing"`
			SinceAt        int64  `db:"since_at"`
			StatusName     string `db:"status_name"`
			AssigneeKind   string `db:"assignee_kind"`
			LastJobState   string `db:"last_job_state"`
			LastJobReason  string `db:"last_job_reason"`
			PRNumber       *int64 `db:"pr_number"`
			PRHeadSHA      string `db:"pr_head_sha"`
			PRBuildState   string `db:"pr_build_state"`
			ReviewVerdict  string `db:"review_verdict"`
			MergeWakeJSON  string `db:"merge_wake_json"`
			ReviewWakeJSON string `db:"review_wake_json"`
			ResolvedAt     *int64 `db:"resolved_at"`
		}
		e.ok(e.DB.Q().Select(ctx, &stored, `SELECT id, issue_id, outside, missing, since_at, status_name, assignee_kind, last_job_state, last_job_reason, pr_number, pr_head_sha, pr_build_state, review_verdict, merge_wake_json, review_wake_json, resolved_at FROM lead_no_next_events ORDER BY issue_id`))
		byIssue := map[string]int{}
		for i, r := range stored {
			byIssue[r.IssueID] = i
		}
		if len(stored) != 5 {
			t.Fatalf("expected 5 stored finds, got %d: %+v", len(stored), stored)
		}

		gotHeld := stored[byIssue[heldPR.ID]]
		if gotHeld.Outside || gotHeld.SinceAt != nf.baseMs || derefInt(gotHeld.PRNumber) != 1 || gotHeld.PRHeadSHA != "head-held" || gotHeld.PRBuildState != "passed" || gotHeld.ReviewVerdict != "ok" || gotHeld.AssigneeKind != "agent" {
			t.Fatalf("unexpected held PR find: %+v", gotHeld)
		}
		if !strings.Contains(gotHeld.Missing, "no hold") || !strings.Contains(gotHeld.MergeWakeJSON, `"head_sha":"head-held"`) {
			t.Fatalf("expected missing/wake snapshot for held PR, got %+v", gotHeld)
		}
		for _, forbidden := range []string{"Private held title", "Private hold note", "Sensitive PR title", "Sensitive detail"} {
			if strings.Contains(gotHeld.Missing, forbidden) || strings.Contains(gotHeld.MergeWakeJSON, forbidden) || strings.Contains(logs.String(), forbidden) {
				t.Fatalf("unexpected user text %q leaked into stored find or log", forbidden)
			}
		}

		gotRev := stored[byIssue[skippedRev.ID]]
		if gotRev.LastJobState != jobDone || gotRev.LastJobReason != "agent_message" || !strings.Contains(gotRev.Missing, "no review job") {
			t.Fatalf("unexpected skipped review find: %+v", gotRev)
		}

		gotConf := stored[byIssue[conflictPR.ID]]
		if !strings.Contains(gotConf.Missing, "conflict") || !strings.Contains(gotConf.Missing, "no merge job") {
			t.Fatalf("unexpected conflict find: %+v", gotConf)
		}

		gotOut := stored[byIssue[outsideIs.ID]]
		if !gotOut.Outside {
			t.Fatalf("expected outside=true on accepted outside issue find, got %+v", gotOut)
		}

		gotRW := stored[byIssue[staleRW.ID]]
		if gotRW.ReviewWakeJSON == "" || !strings.Contains(gotRW.ReviewWakeJSON, nf.lead.UserID) {
			t.Fatalf("expected review_wake_json populated for stale owed review, got %+v", gotRW)
		}
		var parsedRW reviewWakeSnapshot
		e.ok(json.Unmarshal([]byte(gotRW.ReviewWakeJSON), &parsedRW))
		if parsedRW.IssueID != staleRW.ID {
			t.Fatalf("unexpected review wake snapshot issue_id: %+v", parsedRW)
		}

		if got := strings.Count(logs.String(), "lead watch found issue with no next event"); got != 5 {
			t.Fatalf("expected 5 log lines for 5 new finds, got %d:\n%s", got, logs.String())
		}

		// Two rounds make one find and no extra log line.
		e.ok(e.SweepLeadWatch(ctx, base.Add(35*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE resolved_at IS NULL`); n != 5 {
			t.Fatalf("expected still 5 open finds after second sweep, got %d", n)
		}
		if got := strings.Count(logs.String(), "lead watch found issue with no next event"); got != 5 {
			t.Fatalf("expected still 5 log lines after second sweep, got %d", got)
		}

		// Editing the description of a found issue keeps the same open row and since_at (no new find or log).
		nf.now = base.Add(36 * time.Minute)
		must(e.UpdateIssue(ctx, e.owner, heldPR.ID, IssueInput{Description: ptr("Edited description")}))(t)
		nf.now = base
		e.ok(e.SweepLeadWatch(ctx, base.Add(37*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL AND since_at = ?`, heldPR.ID, nf.baseMs); n != 1 {
			t.Fatalf("expected description edit to keep 1 open find with same since_at, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, heldPR.ID); n != 1 {
			t.Fatalf("expected no duplicate row for heldPR after description edit, got %d", n)
		}
		if got := strings.Count(logs.String(), "lead watch found issue with no next event"); got != 5 {
			t.Fatalf("expected still 5 log lines after description edit, got %d", got)
		}

		// Updating only git_changes.changed_at (comment, label, or title edit on the PR)
		// keeps the same open row and since_at with no new log line.
		e.sql(`UPDATE git_changes SET changed_at = ? WHERE repo_id = ? AND number = 1`,
			base.Add(38*time.Minute).UnixMilli(), nf.repoID)
		e.ok(e.SweepLeadWatch(ctx, base.Add(38*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL AND since_at = ?`, heldPR.ID, nf.baseMs); n != 1 {
			t.Fatalf("expected PR changed_at update to keep 1 open find with same since_at, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, heldPR.ID); n != 1 {
			t.Fatalf("expected no duplicate row for heldPR after PR changed_at update, got %d", n)
		}
		if got := strings.Count(logs.String(), "lead watch found issue with no next event"); got != 5 {
			t.Fatalf("expected still 5 log lines after PR changed_at update, got %d", got)
		}

		// Giving heldPR a next event closes its find; a job that starts and ends between sweeps
		// closes skippedRev's old find and opens a new one 30m after the job ends.
		nf.addJob("job-recover", heldPR.ID, nf.lead.UserID, jobRunning, jobReasonMerge, "", nil, nil)
		jobEnd := base.Add(39 * time.Minute).UnixMilli()
		nf.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at, started_at, ended_at)
			VALUES ('job-between', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'done', 1, '', '', NULL, ?, ?, ?)`,
			nf.coder.UserID, skippedRev.ID, e.p.ID, nf.runner.ID, base.Add(38*time.Minute).UnixMilli(), base.Add(38*time.Minute).UnixMilli(), jobEnd)
		e.ok(e.SweepLeadWatch(ctx, base.Add(40*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NOT NULL`, heldPR.ID); n != 1 {
			t.Fatalf("expected heldPR find to be closed after open job appeared, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NOT NULL`, skippedRev.ID); n != 1 {
			t.Fatalf("expected skippedRev find closed after job started and ended between sweeps, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL`, skippedRev.ID); n != 0 {
			t.Fatalf("expected no open find for skippedRev right after job ended, got %d", n)
		}
		e.ok(e.SweepLeadWatch(ctx, base.Add(68*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL`, skippedRev.ID); n != 0 {
			t.Fatalf("expected no new find for skippedRev 29m after job ended, got %d", n)
		}
		e.ok(e.SweepLeadWatch(ctx, base.Add(69*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, skippedRev.ID); n != 2 {
			t.Fatalf("expected 2 total finds for skippedRev 30m after job ended, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL AND since_at = ?`, skippedRev.ID, jobEnd); n != 1 {
			t.Fatalf("expected new open find for skippedRev with since_at=%d, got %d", jobEnd, n)
		}

		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = 'job-recover'`, base.Add(45*time.Minute).UnixMilli())
		e.ok(e.SweepLeadWatch(ctx, base.Add(75*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, heldPR.ID); n != 2 {
			t.Fatalf("expected a new second find after stalling again, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL`, heldPR.ID); n != 1 {
			t.Fatalf("expected 1 open find for heldPR, got %d", n)
		}

		// CleanUp deletes old closed finds while keeping recent closed and open finds.
		oldAt := time.Now().Add(-keepFinished - time.Hour).UnixMilli()
		e.sql(`UPDATE lead_no_next_events SET resolved_at = ? WHERE issue_id = ? AND resolved_at IS NOT NULL`, oldAt, heldPR.ID)
		e.ok(e.CleanUp(ctx))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, heldPR.ID); n != 1 {
			t.Fatalf("expected CleanUp to delete old closed find and keep open find, got %d", n)
		}
	})
}

func TestLeadNoNextEventsEachNextEventStaysSilent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nf := newNoNextFixture(t, e)
		// Keep before_merge line serialization off here: CreateProject defaults agents_follow to 'needed',
		// and act-follow below hits its 60-minute slot limit right at `at`, which resets other eligible PRs' timers.
		// The before_merge line itself is covered by TestLeadNoNextEventsBeforeMergeLine.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsFollow: ptr(followNever),
		}))(t)
		base := nf.now
		at := base.Add(60 * time.Minute)
		nf.now = at
		nf.poll("inst-net", nil, 4)
		nf.now = base

		relPlanned := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("9.0")}))(t)
		relReleased := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("8.0")}))(t)
		e.sql(`UPDATE releases SET state = 'released' WHERE id = ?`, relReleased.ID)

		// 1. Open running job.
		isRun := nf.addIssue("Running", "In Progress", &nf.coder.UserID)
		nf.addJob("j-run", isRun.ID, nf.coder.UserID, jobRunning, "assigned", "", nil, nil)

		// 2. Queued job with future not_before.
		isDue := nf.addIssue("Due later", "In Progress", &nf.coder.UserID)
		nf.addJob("j-due", isDue.ID, nf.coder.UserID, jobQueued, "assigned", "", ptr(at.Add(10*time.Minute).UnixMilli()), nil)

		// 3. Open holding question.
		isQ := nf.addIssue("Question", "In Progress", &nf.coder.UserID)
		e.sql(`INSERT INTO questions (id, issue_id, project_id, kind, asked_by, body, options, state, holds, created_at)
			VALUES ('q-nn', ?, NULL, 'question', ?, 'Which option', '["a","b"]', 'open', TRUE, ?)`, isQ.ID, nf.coder.UserID, nf.baseMs)

		// 4. Open holding plan.
		isPlan := nf.addIssue("Plan", "In Progress", &nf.coder.UserID)
		e.sql(`INSERT INTO questions (id, issue_id, project_id, kind, asked_by, body, options, state, holds, created_at)
			VALUES ('p-nn', ?, NULL, 'plan', ?, 'Plan', '[]', 'open', TRUE, ?)`, isPlan.ID, nf.coder.UserID, nf.baseMs)

		// 5. Open holding blocker.
		isBlocked := nf.addIssue("Blocked", "Todo", &nf.coder.UserID)
		blocker := nf.addIssue("Blocker", "Backlog", nil)
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", isBlocked.ID))(t)

		// 6. Held merge waiting on a planned release.
		isRelHold := nf.addIssue("Release hold", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isRelHold.ID, 10, "h-rel", "passed")
		nf.addReview(isRelHold.ID, "h-rel", "ok", nf.baseMs)
		nf.addMergeWake(isRelHold.ID, 10, "h-rel", "release", "wait", nil, "", 0, false, nil, relPlanned.ID, "")

		// 7. Held merge with reason timer not yet overdue.
		isReasonHold := nf.addIssue("Reason hold", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isReasonHold.ID, 11, "h-reason", "passed")
		nf.addReview(isReasonHold.ID, "h-reason", "ok", nf.baseMs)
		nf.addMergeWake(isReasonHold.ID, 11, "h-reason", "reason", "later", ptr(at.Add(5*time.Minute).UnixMilli()), "", 0, false, nil, "", "")

		// 8. Checks running.
		isChecks := nf.addIssue("Checks running", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isChecks.ID, 12, "h-checks", "running")

		// 9. Update merge queued (follow hold + active runner_git_actions).
		isFollow := nf.addIssue("Follow queued", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isFollow.ID, 13, "h-follow", "passed")
		nf.addReview(isFollow.ID, "h-follow", "ok", nf.baseMs)
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, detail, not_before, created_at, updated_at)
			VALUES ('act-follow', ?, ?, ?, ?, ?, 13, 'follow', 'kura/pr-13', 'main', 'h-follow', 'main-2', 'before_merge', 'queued', '', ?, ?, ?)`,
			nf.runner.ID, nf.repoID, e.p.ID, isFollow.ID, nf.coder.UserID, at.Add(time.Minute).UnixMilli(), nf.baseMs, nf.baseMs)
		nf.addMergeWake(isFollow.ID, 13, "h-follow", "follow", "updating", nil, "", 0, false, nil, "", "act-follow")

		// 10. Active owed review wake with reviewer's open job.
		isRW := nf.addIssue("Owed review", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isRW.ID, 14, "h-rw", "passed")
		nf.addJob("j-rw-open", isRW.ID, nf.lead.UserID, jobRunning, "agent_message", "", nil, nil)
		e.sql(`INSERT INTO agent_review_wakes (issue_id, project_id, reviewer_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?)`, isRW.ID, e.p.ID, nf.lead.UserID, nf.baseMs, nf.baseMs)

		// 11. Limit with a known end (program limit_until, model limit_until, and quiet hours).
		limRunner, limBot := nf.pairExtraRunner("LimBox")
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, at.UnixMilli(), limRunner.ID)
		e.sql(`INSERT INTO runner_program_states (runner_id, program, signed_out, limit_until, limit_hits, limit_detail, updated_at)
			VALUES (?, 'codex', FALSE, ?, 1, 'rate limit', ?)`, limRunner.ID, at.Add(20*time.Minute).UnixMilli(), nf.baseMs)
		isLimit := nf.addIssue("Limited", "In Progress", &limBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-lim', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', ?, ?, ?)`,
			limBot.UserID, isLimit.ID, e.p.ID, limRunner.ID, waitCauseLimit, nf.baseMs, nf.baseMs)

		modelLimRunner, modelLimBot := nf.pairExtraRunner("ModelLim")
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, at.UnixMilli(), modelLimRunner.ID)
		e.sql(`INSERT INTO runner_model_limits (runner_id, program, model, limit_until, limit_hits, limit_detail, updated_at)
			VALUES (?, 'codex', 'gpt-5', ?, 1, 'model limit', ?)`, modelLimRunner.ID, at.Add(20*time.Minute).UnixMilli(), nf.baseMs)
		isModelLimit := nf.addIssue("Model limited", "In Progress", &modelLimBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-mlim', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', ?, ?, ?)`,
			modelLimBot.UserID, isModelLimit.ID, e.p.ID, modelLimRunner.ID, waitCauseLimit, nf.baseMs, nf.baseMs)

		quietRunner, quietBot := nf.pairExtraRunner("QuietBox")
		dayName := strings.ToLower(at.UTC().Weekday().String()[:3])
		qhJSON := fmt.Sprintf(`{"enabled":true,"days":[%q],"from":"00:00","to":"23:59"}`, dayName)
		e.sql(`UPDATE runners SET last_seen_at = ?, quiet_hours = ? WHERE id = ?`, at.UnixMilli(), qhJSON, quietRunner.ID)
		isQuiet := nf.addIssue("Quiet hours", "In Progress", &quietBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-quiet', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', ?, ?, ?)`,
			quietBot.UserID, isQuiet.ID, e.p.ID, quietRunner.ID, waitCauseQuietHours, nf.baseMs, nf.baseMs)

		// 12. Runner away and already reported, paused runner, waiting job, and active merge claim.
		awayRunner, awayBot := nf.pairExtraRunner("AwayBox")
		e.sql(`UPDATE runners SET last_seen_at = ?, missing_notified_at = ? WHERE id = ?`,
			nf.baseMs, nf.baseMs+(15*time.Minute).Milliseconds(), awayRunner.ID)
		isAway := nf.addIssue("Away reported", "In Progress", &awayBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-away', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', '', NULL, ?)`,
			awayBot.UserID, isAway.ID, e.p.ID, awayRunner.ID, nf.baseMs)

		pausedRunner, pausedBot := nf.pairExtraRunner("PausedBox")
		e.sql(`UPDATE runners SET last_seen_at = ?, paused_at = ? WHERE id = ?`, at.UnixMilli(), nf.baseMs, pausedRunner.ID)
		isPausedRunner := nf.addIssue("Paused runner", "In Progress", &pausedBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-paused', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', '', NULL, ?)`,
			pausedBot.UserID, isPausedRunner.ID, e.p.ID, pausedRunner.ID, nf.baseMs)

		isWaitingJob := nf.addIssue("Waiting job", "In Progress", &nf.coder.UserID)
		nf.addJob("j-wait", isWaitingJob.ID, nf.coder.UserID, jobWaiting, "ci", "", nil, nil)

		isClaimed := nf.addIssue("Claimed merge", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isClaimed.ID, 24, "h-claim", "passed")
		nf.addReview(isClaimed.ID, "h-claim", "ok", nf.baseMs)
		e.sql(`UPDATE agent_pulls SET merge_claimed_head = 'h-claim', merge_claimed_at = ? WHERE repo_id = ? AND pr_number = 24`,
			at.Add(-time.Minute).UnixMilli(), nf.repoID)

		// 13. Sub-issue outside backlog keeps parent silent (child itself has a running job).
		isParent := nf.addIssue("Parent", "In Progress", &nf.lead.UserID)
		isChild := nf.addIssue("Child", "In Progress", &nf.coder.UserID)
		e.sql(`UPDATE issues SET parent_id = ? WHERE id = ?`, isParent.ID, isChild.ID)
		nf.addJob("j-child", isChild.ID, nf.coder.UserID, jobRunning, "assigned", "", nil, nil)

		// 14. Open lead_stuck_events row (both unwoken and escalated).
		isStuckOpen := nf.addIssue("Stuck open", "In Progress", &nf.coder.UserID)
		e.sql(`INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, detail, created_at)
			VALUES ('lse-1', ?, ?, ?, ?, 'job_failed', 'k1', 'err', ?)`, e.p.ID, isStuckOpen.ID, nf.lead.UserID, nf.coder.UserID, nf.baseMs)
		isStuckEsc := nf.addIssue("Stuck escalated", "In Progress", &nf.coder.UserID)
		e.sql(`INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, detail, escalated_at, created_at)
			VALUES ('lse-2', ?, ?, ?, ?, 'job_failed', 'k2', 'err', ?, ?)`, e.p.ID, isStuckEsc.ID, nf.lead.UserID, nf.coder.UserID, nf.baseMs, nf.baseMs)

		// 15. Merge that ran out of automatic tries with named_at within 24 hours.
		isNamed := nf.addIssue("Named exhausted", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isNamed.ID, 15, "h-named", "passed")
		nf.addReview(isNamed.ID, "h-named", "ok", nf.baseMs)
		nf.addMergeWake(isNamed.ID, 15, "h-named", "", "", nil, "", maxMergeAutoTries, false, ptr(at.Add(-23*time.Hour).UnixMilli()), "", "")

		// 16. Person stopped pull request.
		isStoppedPR := nf.addIssue("Person stopped PR", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isStoppedPR.ID, 16, "h-stop", "passed")
		nf.addReview(isStoppedPR.ID, "h-stop", "ok", nf.baseMs)
		nf.addMergeWake(isStoppedPR.ID, 16, "h-stop", "", "", nil, "", 0, true, nil, "", "")

		// 17. Stacked PR waiting on an open base PR.
		isBasePR := nf.addIssue("Base PR", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isBasePR.ID, 17, "h-base", "running")
		isStackPR := nf.addIssue("Stacked PR", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isStackPR.ID, 18, "h-stack", "passed")
		nf.addReview(isStackPR.ID, "h-stack", "ok", nf.baseMs)
		e.sql(`UPDATE agent_pulls SET base_pr_number = 17 WHERE repo_id = ? AND pr_number = 18`, nf.repoID)

		// 18. Permanently refused merge head.
		isRefused := nf.addIssue("Refused PR", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isRefused.ID, 19, "h-ref", "passed")
		nf.addReview(isRefused.ID, "h-ref", "ok", nf.baseMs)
		e.sql(`UPDATE agent_pulls SET merge_refused_head = 'h-ref' WHERE repo_id = ? AND pr_number = 19`, nf.repoID)

		// 19. Active talk waiter with future deadline.
		isTalk := nf.addIssue("Talk waiter", "In Progress", &nf.coder.UserID)
		talkID := store.NewID()
		e.sql(`INSERT INTO project_talks (id, project_id, agent_id, session, runner_id, program, created_at, updated_at)
			VALUES (?, ?, ?, 's-nn', ?, 'codex', ?, ?)`, talkID, e.p.ID, nf.lead.UserID, nf.runner.ID, nf.baseMs, nf.baseMs)
		e.sql(`INSERT INTO talk_waiters (id, talk_id, project_id, issue_id, asker_agent_id, asked_agent_id, state, created_at, deadline_at)
			VALUES ('tw-nn', ?, ?, ?, ?, ?, 'waiting', ?, ?)`, talkID, e.p.ID, isTalk.ID, nf.lead.UserID, nf.coder.UserID, nf.baseMs, at.Add(5*time.Minute).UnixMilli())

		// 20. Status waits for a person (non-review status).
		waitStID := store.NewID()
		e.sql(`INSERT INTO statuses (id, project_id, name, slug, category, waits_for_person, rank)
			VALUES (?, ?, 'QA Wait', 'qa-wait', 'in_progress', TRUE, 'z')`, waitStID, e.p.ID)
		isWaitSt := nf.addIssue("QA waiting", "In Progress", &nf.coder.UserID)
		e.sql(`UPDATE issues SET status_id = ? WHERE id = ?`, waitStID, isWaitSt.ID)

		// 21. Latest job failed (already shown in Needs you).
		isFailed := nf.addIssue("Failed job", "In Progress", &nf.coder.UserID)
		nf.addJob("j-fail", isFailed.ID, nf.coder.UserID, jobFailed, "assigned", "", nil, ptr(nf.baseMs))

		// 22. Person merges and person reviews (separate project).
		personProj := e.project("PersonProj", "PER")
		pCoder := e.runnerAgent(e.owner, "PersonProjCoder")
		must(e.SetAgentSetup(ctx, e.owner, pCoder.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		must(e.CreateTeamNode(ctx, e.owner, personProj.ID, TeamNodeInput{Role: "Coder", AgentID: pCoder.UserID}))(t)
		must(e.UpdateProject(ctx, e.owner, personProj.ID, ProjectInput{
			AgentsRun:       ptr(true),
			AgentsRights:    ptr(rightsFull),
			AgentsMerge:     ptr(mergePerson),
			AgentsLeadWatch: ptr(true),
		}))(t)
		pRepoID := store.NewID()
		e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, default_branch, next_read_at, created_at)
			VALUES (?, ?, 9102, 'nova-works/per', 'main', ?, ?)`, pRepoID, e.ws.ID, nf.baseMs, nf.baseMs)

		addPerPR := func(title string, prNum int64, head, build, verdict string) {
			is := e.issueIn(personProj.ID, title)
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
				personProj.status("In Review"), pCoder.UserID, nf.baseMs, nf.baseMs, is.ID)
			chID := store.NewID()
			e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, build_state, changed_at, created_at)
				VALUES (?, ?, ?, 'PR', 'https://github.com/nova-works/per/pull/1', 'kura', TRUE, FALSE, FALSE, ?, 'main', ?, 'open', ?, ?, ?)`,
				chID, pRepoID, prNum, fmt.Sprintf("kura/per-%d", prNum), head, build, nf.baseMs, nf.baseMs)
			e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, created_at) VALUES (?, ?, 'hand', TRUE, ?)`, chID, is.ID, nf.baseMs)
			e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, opened_by_kura, head_sha, head_seen_at, created_at)
				VALUES (?, ?, ?, ?, TRUE, ?, ?, ?)`, pRepoID, prNum, is.ID, fmt.Sprintf("kura/per-%d", prNum), head, nf.baseMs, nf.baseMs)
			if verdict != "" {
				e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
					VALUES (?, ?, ?, ?, ?, ?, '[]', ?)`, store.NewID(), is.ID, e.owner.UserID, pCoder.UserID, head, verdict, nf.baseMs)
			}
		}
		addPerPR("Person reviews", 21, "hp-rev", "passed", "")
		addPerPR("Person merges", 22, "hp-merge", "passed", "ok")

		// 23. Unexpired wake_due_at without hold.
		isWakeDue := nf.addIssue("Wake due future", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isWakeDue.ID, 23, "h-wd", "passed")
		nf.addReview(isWakeDue.ID, "h-wd", "ok", nf.baseMs)
		nf.addMergeWake(isWakeDue.ID, 23, "h-wd", "", "", ptr(at.Add(-29*time.Minute).UnixMilli()), "", 0, false, nil, "", "")

		// 24. Cases that MUST still be found (expired/invalid versions of the above).
		isExpiredRel := nf.addIssue("Expired release hold", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isExpiredRel.ID, 30, "h-exprel", "passed")
		nf.addReview(isExpiredRel.ID, "h-exprel", "ok", nf.baseMs)
		nf.addMergeWake(isExpiredRel.ID, 30, "h-exprel", "release", "shipped", nil, "", 0, false, nil, relReleased.ID, "")

		isExpiredReason := nf.addIssue("Expired reason hold", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isExpiredReason.ID, 31, "h-expreason", "passed")
		nf.addReview(isExpiredReason.ID, "h-expreason", "ok", nf.baseMs)
		nf.addMergeWake(isExpiredReason.ID, 31, "h-expreason", "reason", "wait", ptr(at.Add(-30*time.Minute).UnixMilli()), "", 0, false, nil, "", "")

		isExpiredDue := nf.addIssue("Expired wake due", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isExpiredDue.ID, 32, "h-expdue", "passed")
		nf.addReview(isExpiredDue.ID, "h-expdue", "ok", nf.baseMs)
		nf.addMergeWake(isExpiredDue.ID, 32, "h-expdue", "", "", ptr(at.Add(-30*time.Minute).UnixMilli()), "", 0, false, nil, "", "")

		isExpiredNamed := nf.addIssue("Expired named", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isExpiredNamed.ID, 33, "h-expnamed", "passed")
		nf.addReview(isExpiredNamed.ID, "h-expnamed", "ok", nf.baseMs)
		nf.addMergeWake(isExpiredNamed.ID, 33, "h-expnamed", "", "", nil, "", maxMergeAutoTries, false, ptr(at.Add(-24*time.Hour-30*time.Minute).UnixMilli()), "", "")

		isParentBacklogSub := nf.addIssue("Parent backlog child", "In Progress", &nf.lead.UserID)
		isBacklogChild := nf.addIssue("Backlog child", "Backlog", nil)
		e.sql(`UPDATE issues SET parent_id = ? WHERE id = ?`, isParentBacklogSub.ID, isBacklogChild.ID)

		isUnreportedAway := nf.addIssue("Away unreported", "In Progress", &nf.coder.UserID)
		unrepRunner, _ := nf.pairExtraRunner("UnrepBox")
		e.sql(`UPDATE runners SET last_seen_at = ?, missing_notified_at = NULL WHERE id = ?`, nf.baseMs, unrepRunner.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-unrep', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', '', NULL, ?)`,
			nf.coder.UserID, isUnreportedAway.ID, e.p.ID, unrepRunner.ID, nf.baseMs)

		overdueRunner, overdueBot := nf.pairExtraRunner("OverdueBox")
		e.sql(`UPDATE runners SET last_seen_at = ?, max_jobs = 2 WHERE id = ?`, at.UnixMilli(), overdueRunner.ID)
		isOverdueJob := nf.addIssue("Overdue job", "In Progress", &overdueBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-overdue', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', '', ?, ?)`,
			overdueBot.UserID, isOverdueJob.ID, e.p.ID, overdueRunner.ID, at.Add(-30*time.Minute).UnixMilli(), nf.baseMs)

		// 25. Queued job with passed not_before waits silently while agent is at at_once=1 (other issue or talk),
		// and when the runner is full (max_jobs=1). Found when no other job holds the slot.
		busyRunner, busyBot := nf.pairExtraRunner("BusyBox")
		e.sql(`UPDATE runners SET last_seen_at = ?, max_jobs = 2 WHERE id = ?`, at.UnixMilli(), busyRunner.ID)
		e.sql(`UPDATE agent_setups SET at_once = 1 WHERE agent_id = ?`, busyBot.UserID)
		isBusyActive := nf.addIssue("Busy active", "In Progress", &busyBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at, started_at)
			VALUES ('j-busy-run', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'running', 1, '', '', NULL, ?, ?)`,
			busyBot.UserID, isBusyActive.ID, e.p.ID, busyRunner.ID, nf.baseMs, nf.baseMs)
		isBusyQueued := nf.addIssue("Busy queued past due", "In Progress", &busyBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-busy-q', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', '', ?, ?)`,
			busyBot.UserID, isBusyQueued.ID, e.p.ID, busyRunner.ID, at.Add(-2*time.Hour).UnixMilli(), nf.baseMs)

		fullRunner, fullBot := nf.pairExtraRunner("FullBox")
		_, fullOther := nf.pairExtraRunner("FullOther")
		e.sql(`UPDATE agent_setups SET runner_id = ? WHERE agent_id = ?`, fullRunner.ID, fullOther.UserID)
		e.sql(`UPDATE runners SET last_seen_at = ?, max_jobs = 1 WHERE id = ?`, at.UnixMilli(), fullRunner.ID)
		fullTalkID := store.NewID()
		e.sql(`INSERT INTO project_talks (id, project_id, agent_id, session, runner_id, program, created_at, updated_at)
			VALUES (?, ?, ?, 's-full', ?, 'codex', ?, ?)`, fullTalkID, e.p.ID, fullOther.UserID, fullRunner.ID, nf.baseMs, nf.baseMs)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, talk_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at, started_at)
			VALUES ('j-full-talk', ?, ?, ?, ?, 'codex', 'gpt-5', 'message', 'running', 1, '', '', NULL, ?, ?)`,
			fullOther.UserID, fullTalkID, e.p.ID, fullRunner.ID, nf.baseMs, nf.baseMs)
		isFullQueued := nf.addIssue("Runner full queued", "In Progress", &fullBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-full-q', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', '', ?, ?)`,
			fullBot.UserID, isFullQueued.ID, e.p.ID, fullRunner.ID, at.Add(-2*time.Hour).UnixMilli(), nf.baseMs)

		freeRunner, freeBot := nf.pairExtraRunner("FreeBox")
		e.sql(`UPDATE runners SET last_seen_at = ?, max_jobs = 2 WHERE id = ?`, at.UnixMilli(), freeRunner.ID)
		e.sql(`UPDATE agent_setups SET at_once = 1 WHERE agent_id = ?`, freeBot.UserID)
		isFreeOverdue := nf.addIssue("Free past due", "In Progress", &freeBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-free-q', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', '', ?, ?)`,
			freeBot.UserID, isFreeOverdue.ID, e.p.ID, freeRunner.ID, at.Add(-2*time.Hour).UnixMilli(), nf.baseMs)

		// 26. Queued jobs waiting on Kura day_limit and month_limit with not_before NULL stay silent while reached,
		// and a day_limit job whose limit is no longer reached is found.
		dayRunner, dayBot := nf.pairExtraRunner("DayLimBox")
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, at.UnixMilli(), dayRunner.ID)
		e.sql(`UPDATE agent_setups SET max_day_tokens = 100 WHERE agent_id = ?`, dayBot.UserID)
		isDaySpent := nf.addIssue("Day spent", "Done", &dayBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, tokens_used, created_at, started_at, ended_at)
			VALUES ('j-day-spent', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'done', 1, '', '', 100, ?, ?, ?)`,
			dayBot.UserID, isDaySpent.ID, e.p.ID, dayRunner.ID, at.UnixMilli(), at.UnixMilli(), at.UnixMilli())
		isDayWait := nf.addIssue("Day limit wait", "In Progress", &dayBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-day-wait', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', ?, NULL, ?)`,
			dayBot.UserID, isDayWait.ID, e.p.ID, dayRunner.ID, waitCauseDayLimit, nf.baseMs)

		dayClearRunner, dayClearBot := nf.pairExtraRunner("DayClrBox")
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, at.UnixMilli(), dayClearRunner.ID)
		e.sql(`UPDATE agent_setups SET max_day_tokens = 100 WHERE agent_id = ?`, dayClearBot.UserID)
		isDayClear := nf.addIssue("Day limit cleared", "In Progress", &dayClearBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-day-clr', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', ?, NULL, ?)`,
			dayClearBot.UserID, isDayClear.ID, e.p.ID, dayClearRunner.ID, waitCauseDayLimit, nf.baseMs)

		monthProj := e.project("MonthLimProj", "MLIM")
		monthRunner, monthBot := nf.pairExtraRunner("MonLimBox")
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, at.UnixMilli(), monthRunner.ID)
		must(e.CreateTeamNode(ctx, e.owner, monthProj.ID, TeamNodeInput{Role: "Coder", AgentID: monthBot.UserID}))(t)
		must(e.UpdateProject(ctx, e.owner, monthProj.ID, ProjectInput{
			AgentsRun:         ptr(true),
			AgentsLeadWatch:   ptr(true),
			AgentsMonthTokens: ptr(int64(200)),
		}))(t)
		isMonthSpent := e.issueIn(monthProj.ID, "Month spent")
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isMonthSpent.ID)
		e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ?, resolved_at = ? WHERE id = ?`,
			monthProj.status("Done"), monthBot.UserID, nf.baseMs, nf.baseMs, nf.baseMs, isMonthSpent.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, tokens_used, created_at, started_at, ended_at)
			VALUES ('j-mon-spent', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'done', 1, '', '', 200, ?, ?, ?)`,
			monthBot.UserID, isMonthSpent.ID, monthProj.ID, monthRunner.ID, at.UnixMilli(), at.UnixMilli(), at.UnixMilli())
		isMonthWait := e.issueIn(monthProj.ID, "Month limit wait")
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isMonthWait.ID)
		e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
			monthProj.status("In Progress"), monthBot.UserID, nf.baseMs, nf.baseMs, isMonthWait.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-mon-wait', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', ?, NULL, ?)`,
			monthBot.UserID, isMonthWait.ID, monthProj.ID, monthRunner.ID, waitCauseMonthLimit, nf.baseMs)

		// 27. Draft pull requests: running checks stay silent; green checks without review are found with number, head, and draft state.
		isDraftRun := nf.addIssue("Draft running", "In Review", &nf.coder.UserID)
		nf.addKuraPRState(isDraftRun.ID, 40, "draft", "h-draft-run", "running")
		isDraftGreen := nf.addIssue("Draft green", "In Review", nil)
		nf.addKuraPRState(isDraftGreen.ID, 41, "draft", "h-draft-green", "passed")

		// 28. Followed update preserves approval: silent when a person merges; found with "no merge job" (not "no review job") when lead merges.
		isPerFollow := e.issueIn(personProj.ID, "Person merges followed")
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isPerFollow.ID)
		e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
			personProj.status("In Review"), pCoder.UserID, nf.baseMs, nf.baseMs, isPerFollow.ID)
		chPF := store.NewID()
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, build_state, changed_at, created_at)
			VALUES (?, ?, 25, 'PR', 'https://github.com/nova-works/per/pull/25', 'kura', TRUE, FALSE, FALSE, 'kura/per-25', 'main', 'hp-fol-2', 'open', 'passed', ?, ?)`,
			chPF, pRepoID, nf.baseMs, nf.baseMs)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, created_at) VALUES (?, ?, 'hand', TRUE, ?)`, chPF, isPerFollow.ID, nf.baseMs)
		e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, opened_by_kura, head_sha, head_seen_at, created_at)
			VALUES (?, 25, ?, 'kura/per-25', TRUE, 'hp-fol-2', ?, ?)`, pRepoID, isPerFollow.ID, nf.baseMs, nf.baseMs)
		e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
			VALUES (?, ?, ?, ?, 'hp-fol-1', 'ok', '[]', ?)`, store.NewID(), isPerFollow.ID, e.owner.UserID, pCoder.UserID, nf.baseMs)
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, old_value, new_value, created_at)
			VALUES (?, ?, ?, ?, 'system', 'issue.pull_followed', 'head', 'hp-fol-1', 'hp-fol-2', ?)`,
			store.NewID(), e.ws.ID, personProj.ID, isPerFollow.ID, nf.baseMs)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
			VALUES (?, ?, 25, 'hp-fol-2', ?, NULL, ?)`, isPerFollow.ID, pRepoID, pCoder.UserID, nf.baseMs)

		isLeadFollow := nf.addIssue("Lead merges followed", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isLeadFollow.ID, 42, "h-lf-2", "passed")
		nf.addReview(isLeadFollow.ID, "h-lf-1", "ok", nf.baseMs)
		nf.addFollowedUpdate(isLeadFollow.ID, 42, "h-lf-1", "h-lf-2")

		// 29. Scope for merges: unassigned or no-runner agent with unapproved PR In Progress stays silent; approved is found.
		noRunPRBot := e.agent(e.owner, "NoRunnerPRBot")
		isNoRunUnapp := nf.addIssue("No runner unapproved", "In Progress", &noRunPRBot.UserID)
		nf.addKuraPR(isNoRunUnapp.ID, 43, "h-nr-u", "passed")
		isUnassUnapp := nf.addIssue("Unassigned unapproved", "In Progress", nil)
		nf.addKuraPR(isUnassUnapp.ID, 44, "h-un-u", "passed")
		isNoRunApp := nf.addIssue("No runner approved", "In Progress", &noRunPRBot.UserID)
		nf.addKuraPR(isNoRunApp.ID, 45, "h-nr-a", "passed")
		nf.addReview(isNoRunApp.ID, "h-nr-a", "ok", nf.baseMs)
		isUnassApp := nf.addIssue("Unassigned approved", "In Progress", nil)
		nf.addKuraPR(isUnassApp.ID, 46, "h-un-a", "passed")
		nf.addReview(isUnassApp.ID, "h-un-a", "ok", nf.baseMs)

		// 30. Custom waits_for_person review status: found when agent reviewer owes a review on a green PR; silent when a person reviews.
		codeCheckID := store.NewID()
		e.sql(`INSERT INTO statuses (id, project_id, name, slug, category, waits_for_person, rank)
			VALUES (?, ?, 'Code check', 'code-check', 'in_progress', TRUE, 'y')`, codeCheckID, e.p.ID)
		isCodeCheckAgent := nf.addIssue("Code check agent", "In Progress", &nf.coder.UserID)
		e.sql(`UPDATE issues SET status_id = ? WHERE id = ?`, codeCheckID, isCodeCheckAgent.ID)
		nf.addKuraPR(isCodeCheckAgent.ID, 47, "h-cc-ag", "passed")

		perCheckID := store.NewID()
		e.sql(`INSERT INTO statuses (id, project_id, name, slug, category, waits_for_person, rank)
			VALUES (?, ?, 'Code check', 'code-check', 'in_progress', TRUE, 'y')`, perCheckID, personProj.ID)
		isCodeCheckPerson := e.issueIn(personProj.ID, "Code check person")
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isCodeCheckPerson.ID)
		e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
			perCheckID, pCoder.UserID, nf.baseMs, nf.baseMs, isCodeCheckPerson.ID)
		chCCP := store.NewID()
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, build_state, changed_at, created_at)
			VALUES (?, ?, 26, 'PR', 'https://github.com/nova-works/per/pull/26', 'kura', TRUE, FALSE, FALSE, 'kura/per-26', 'main', 'hp-cc', 'open', 'passed', ?, ?)`,
			chCCP, pRepoID, nf.baseMs, nf.baseMs)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, created_at) VALUES (?, ?, 'hand', TRUE, ?)`, chCCP, isCodeCheckPerson.ID, nf.baseMs)
		e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, opened_by_kura, head_sha, head_seen_at, created_at)
			VALUES (?, 26, ?, 'kura/per-26', TRUE, 'hp-cc', ?, ?)`, pRepoID, isCodeCheckPerson.ID, nf.baseMs, nf.baseMs)

		// 31. Additional next events: paused agent (and unpaused reviewer/lead still owing a step),
		// queued wait_causes (signed_out, program_missing, sandbox), notified signed-out program state,
		// runner_git_action_holds, active retarget action, and non-overdue sent update.
		_, pausedAgent := nf.pairExtraRunner("PausedAg")
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, nf.baseMs, pausedAgent.UserID)
		nf.addIssue("Paused agent no PR", "In Progress", &pausedAgent.UserID)
		isPausedAgRev := nf.addIssue("Paused agent needs review", "In Review", &pausedAgent.UserID)
		nf.addKuraPR(isPausedAgRev.ID, 48, "h-pa-rev", "passed")
		isPausedAgMerge := nf.addIssue("Paused agent needs merge", "In Review", &pausedAgent.UserID)
		nf.addKuraPR(isPausedAgMerge.ID, 49, "h-pa-mrg", "passed")
		nf.addReview(isPausedAgMerge.ID, "h-pa-mrg", "ok", nf.baseMs)

		for i, cause := range []string{waitCauseSignedOut, waitCauseProgramMissing, waitCauseSandbox} {
			isWC := nf.addIssue("Wait cause "+cause, "In Progress", &nf.coder.UserID)
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', ?, NULL, ?)`,
				fmt.Sprintf("j-wc-%d", i), nf.coder.UserID, isWC.ID, e.p.ID, nf.runner.ID, cause, nf.baseMs)
		}

		soRunner, soBot := nf.pairExtraRunner("SignOutBox")
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, at.UnixMilli(), soRunner.ID)
		e.sql(`INSERT INTO runner_program_states (runner_id, program, signed_out, signed_out_notified_at, limit_hits, limit_detail, updated_at)
			VALUES (?, 'codex', TRUE, ?, 0, '', ?)`, soRunner.ID, nf.baseMs, nf.baseMs)
		isSONotified := nf.addIssue("Signed out notified", "In Progress", &soBot.UserID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-so-not', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', '', NULL, ?)`,
			soBot.UserID, isSONotified.ID, e.p.ID, soRunner.ID, nf.baseMs)

		isHeldAct := nf.addIssue("Held git action", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isHeldAct.ID, 50, "h-act-held", "passed")
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, detail, not_before, created_at, updated_at)
			VALUES ('act-held', ?, ?, ?, ?, ?, 50, 'follow', 'kura/pr-50', 'main', 'h-act-held', 'main-3', 'before_merge', 'queued', '', ?, ?, ?)`,
			nf.runner.ID, nf.repoID, e.p.ID, isHeldAct.ID, nf.coder.UserID, nf.baseMs, nf.baseMs, nf.baseMs)
		e.sql(`INSERT INTO runner_git_action_holds (action_id, held_at) VALUES ('act-held', ?)`, nf.baseMs)

		isRetarget := nf.addIssue("Retarget action", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isRetarget.ID, 51, "h-retarget", "passed")
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, detail, not_before, created_at, updated_at)
			VALUES ('act-retgt', ?, ?, ?, ?, ?, 51, 'retarget', 'kura/pr-51', 'main', 'h-retarget', 'main-3', 'retarget', 'queued', '', ?, ?, ?)`,
			nf.runner.ID, nf.repoID, e.p.ID, isRetarget.ID, nf.coder.UserID, at.Add(time.Minute).UnixMilli(), nf.baseMs, nf.baseMs)

		isSentAct := nf.addIssue("Sent update fresh", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isSentAct.ID, 52, "h-sent", "passed")
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, detail, not_before, created_at, updated_at)
			VALUES ('act-sent', ?, ?, ?, ?, ?, 52, 'follow', 'kura/pr-52', 'main', 'h-sent', 'main-3', 'before_merge', 'sent', '', ?, ?, ?)`,
			nf.runner.ID, nf.repoID, e.p.ID, isSentAct.ID, nf.coder.UserID, nf.baseMs, nf.baseMs, at.Add(-29*time.Minute).UnixMilli())

		// 32. Project agents_at_once=1 keeps a queued job with passed not_before silent while another
		// agent of the same owner runs on another issue of the project (even when runner and agent have free slots).
		projLimProj := e.project("ProjLimit", "PLIM")
		must(e.UpdateProject(ctx, e.owner, projLimProj.ID, ProjectInput{
			AgentsRun:       ptr(true),
			AgentsLeadWatch: ptr(true),
			AgentsAtOnce:    ptr(int64(1)),
		}))(t)
		plCode := must(e.CreateRunnerCode(ctx, e.owner))(t)
		plPaired := must(e.PairRunner(ctx, PairRunnerInput{Code: plCode.Code, Name: "ProjLimBox", Platform: "darwin/arm64", Version: "2.2.0"}, "192.0.2.3"))(t)
		e.sql(`UPDATE runners SET last_seen_at = ?, max_jobs = 4 WHERE id = ?`, at.UnixMilli(), plPaired.Runner.ID)
		plRunBot := e.runnerAgent(e.owner, "ProjLimRunBot")
		plWaitBot := e.runnerAgent(e.owner, "ProjLimWaitBot")
		var plParentID *string
		for _, bot := range []Actor{plRunBot, plWaitBot} {
			must(e.SetAgentSetup(ctx, e.owner, bot.UserID, AgentSetupInput{
				RunnerID: &plPaired.Runner.ID, Program: "codex", Model: "gpt-5", WorksFor: worksForMembers, Enabled: true,
			}))(t)
			e.sql(`UPDATE agent_setups SET at_once = 2 WHERE agent_id = ?`, bot.UserID)
			node := must(e.CreateTeamNode(ctx, e.owner, projLimProj.ID, TeamNodeInput{Role: "Coder", AgentID: bot.UserID, ParentID: plParentID}))(t)
			if plParentID == nil {
				plParentID = &node.ID
			}
		}
		isProjLimActive := e.issueIn(projLimProj.ID, "Project limit active")
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isProjLimActive.ID)
		e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
			projLimProj.status("In Progress"), plRunBot.UserID, nf.baseMs, nf.baseMs, isProjLimActive.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at, started_at)
			VALUES ('j-projlim-run', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'running', 1, '', '', NULL, ?, ?)`,
			plRunBot.UserID, isProjLimActive.ID, projLimProj.ID, plPaired.Runner.ID, nf.baseMs, nf.baseMs)
		isProjLimWait := e.issueIn(projLimProj.ID, "Project limit queued")
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isProjLimWait.ID)
		e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
			projLimProj.status("In Progress"), plWaitBot.UserID, nf.baseMs, nf.baseMs, isProjLimWait.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, not_before, created_at)
			VALUES ('j-projlim-q', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'queued', 0, '', '', ?, ?)`,
			plWaitBot.UserID, isProjLimWait.ID, projLimProj.ID, plPaired.Runner.ID, at.Add(-2*time.Hour).UnixMilli(), nf.baseMs)

		finds, err := FindNoNextEvents(ctx, e.DB, at)
		e.ok(err)
		byKey := make(map[string]NoNextEventFind, len(finds))
		gotKeys := make([]string, 0, len(finds))
		for _, f := range finds {
			gotKeys = append(gotKeys, f.IssueKey)
			byKey[f.IssueKey] = f
		}
		slices.Sort(gotKeys)
		wantKeys := []string{
			isExpiredRel.Key, isExpiredReason.Key, isExpiredDue.Key, isExpiredNamed.Key,
			isParentBacklogSub.Key, isUnreportedAway.Key, isOverdueJob.Key,
			isFreeOverdue.Key, isDayClear.Key, isDraftGreen.Key, isLeadFollow.Key,
			isNoRunApp.Key, isUnassApp.Key, isCodeCheckAgent.Key,
			isPausedAgRev.Key, isPausedAgMerge.Key,
		}
		slices.Sort(wantKeys)
		if !slices.Equal(gotKeys, wantKeys) {
			t.Fatalf("unexpected finds:\n got: %v\nwant: %v\ndetails: %+v", gotKeys, wantKeys, finds)
		}
		if fg := byKey[isDraftGreen.Key]; fg.PRNumber != 41 || fg.PRHeadSHA != "h-draft-green" || fg.PRBuildState != "passed" || !strings.Contains(fg.Missing, "draft") {
			t.Fatalf("unexpected draft green find: %+v", fg)
		}
		if fl := byKey[isLeadFollow.Key]; !strings.Contains(fl.Missing, "no merge job") || strings.Contains(fl.Missing, "no review job") {
			t.Fatalf("unexpected lead followed-update find: %+v", fl)
		}

		// Once the other issue's running job ends, the same queued job with passed not_before is found.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = 'j-projlim-run'`, at.UnixMilli())
		e.sql(`UPDATE issues SET status_id = ?, resolved_at = ? WHERE id = ?`, projLimProj.status("Done"), at.UnixMilli(), isProjLimActive.ID)
		afterFinds, err := FindNoNextEvents(ctx, e.DB, at)
		e.ok(err)
		afterFound := false
		for _, f := range afterFinds {
			if f.IssueKey == isProjLimWait.Key {
				afterFound = true
				break
			}
		}
		if !afterFound {
			t.Fatalf("expected %s to be found after project agents_at_once slot freed, got %+v", isProjLimWait.Key, afterFinds)
		}
	})
}

func TestLeadNoNextEventsPagingOverBatchLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nf := newNoNextFixture(t, e)

		const total = maxLeadSweepBatch + 15
		lastKey := ""
		lastID := ""
		for i := range total {
			is := nf.addIssue(fmt.Sprintf("Stalled %03d", i), "In Progress", &nf.coder.UserID)
			if is.ID > lastID {
				lastID = is.ID
				lastKey = is.Key
			}
		}

		at := nf.now.Add(30 * time.Minute)
		e.ok(e.SweepLeadWatch(ctx, at))

		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE resolved_at IS NULL`); n != total {
			t.Fatalf("expected %d open finds across pages, got %d", total, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL`, lastID); n != 1 {
			t.Fatalf("expected last issue %s (%s) to be recorded", lastKey, lastID)
		}

		// Close all via a running job check: switch lead_watch off so all >200 finds close across pages.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsLeadWatch: ptr(false)}))(t)
		e.ok(e.SweepLeadWatch(ctx, at.Add(time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE resolved_at IS NULL`); n != 0 {
			t.Fatalf("expected 0 open finds after paged close, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE resolved_at IS NOT NULL`); n != total {
			t.Fatalf("expected %d closed finds, got %d", total, n)
		}
	})
}

func TestFindNoNextEventsReadOnly(t *testing.T) {
	pgURL := strings.TrimSpace(os.Getenv("KURA_CHECK_DATABASE_URL"))
	sqlitePath := strings.TrimSpace(os.Getenv("KURA_CHECK_SQLITE"))
	if pgURL == "" && sqlitePath == "" {
		t.Skip("set KURA_CHECK_SQLITE or KURA_CHECK_DATABASE_URL to inspect a database read-only")
	}
	at := time.Now().UTC()
	if raw := strings.TrimSpace(os.Getenv("KURA_CHECK_AT")); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			t.Fatalf("parse KURA_CHECK_AT %q: %v", raw, err)
		}
		at = parsed.UTC()
	}
	ctx := t.Context()
	db, err := store.OpenReadOnly(ctx, pgURL, sqlitePath)
	if err != nil {
		t.Fatalf("open database read-only: %v", err)
	}
	defer db.Close()

	finds, err := FindNoNextEvents(ctx, db, at)
	if err != nil {
		t.Fatalf("find no next events: %v", err)
	}
	slices.SortFunc(finds, func(a, b NoNextEventFind) int {
		if a.SinceAt != b.SinceAt {
			if a.SinceAt < b.SinceAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.IssueKey, b.IssueKey)
	})
	for _, f := range finds {
		tag := ""
		if f.Outside {
			tag = " [outside]"
		}
		t.Logf("%s since=%s%s missing=%s", f.IssueKey, time.UnixMilli(f.SinceAt).UTC().Format(time.RFC3339), tag, f.Missing)
	}
	t.Logf("total: %d finds at %s", len(finds), at.Format(time.RFC3339))
}

func (nf *noNextFixture) leadNoNextMessages(agentID string) []string {
	nf.t.Helper()
	var bodies []string
	nf.ok(nf.DB.Q().Select(nf.t.Context(), &bodies, `SELECT inp.body
		FROM agent_job_inputs inp
		JOIN agent_jobs j ON j.id = inp.job_id
		WHERE j.agent_id = ? AND inp.kind = ? AND inp.body LIKE 'Work with no next event%'
		ORDER BY inp.created_at, inp.id`, agentID, jobReasonLeadStuck))
	return bodies
}

func (nf *noNextFixture) needItemFor(issueID string) (Need, bool) {
	nf.t.Helper()
	ny := must(nf.NeedsYou(nf.t.Context(), nf.owner, nf.ws.ID))(nf.t)
	for _, it := range ny.Items {
		if it.Issue.ID == issueID {
			return it, true
		}
	}
	return Need{}, false
}

func TestLeadNoNextEventsNotifyBatchCooldownAndCut(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nf := newNoNextFixture(t, e)
		base := nf.now

		// 1. Multiple finds in one round produce one message containing key, status,
		// since timestamp, plain-word missing description, helpful call, and fault-of-Kura guidance.
		isWork := nf.addIssue("Work stall", "In Progress", &nf.coder.UserID)
		nf.addJob("j-work-done", isWork.ID, nf.coder.UserID, jobDone, "assigned", "", nil, ptr(nf.baseMs))

		isRev := nf.addIssue("Review stall", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isRev.ID, 60, "h-rev-60", "passed")

		isMerge := nf.addIssue("Merge stall", "In Review", &nf.coder.UserID)
		nf.addKuraPR(isMerge.ID, 61, "h-mrg-61", "passed")
		nf.addReview(isMerge.ID, "h-mrg-61", "ok", nf.baseMs)
		nf.addMergeWake(isMerge.ID, 61, "h-mrg-61", "", "", nil, "", 0, false, nil, "", "")

		at30 := base.Add(30 * time.Minute)
		nf.now = at30
		e.ok(e.SweepLeadWatch(ctx, at30))

		msgs := nf.leadNoNextMessages(nf.lead.UserID)
		if len(msgs) != 1 {
			t.Fatalf("expected 1 batched message for 3 finds, got %d: %v", len(msgs), msgs)
		}
		body := msgs[0]
		for _, want := range []string{
			isWork.Key, "[In Progress]", "last job done (assigned), no open job", "update_task_assignee",
			isRev.Key, "[In Review]", "pull request #60 open and green, no verdict, no review job", "update_task_status", "out of review and back",
			isMerge.Key, "no merge job", "merge_pull_request",
			"fault of Kura", "create_task",
			base.UTC().Format("2006-01-02T15:04Z"),
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("expected %q in lead message:\n%s", want, body)
			}
		}
		if strings.Contains(body, "review_task") {
			t.Fatalf("did not expect review_task in lead message:\n%s", body)
		}

		// The talk job started by the message itself is not a change on the issues;
		// another sweep within 24h sends no second message (even if the find closes and reopens unchanged).
		at35 := base.Add(35 * time.Minute)
		nf.now = at35
		e.ok(e.SweepLeadWatch(ctx, at35))
		if got := len(nf.leadNoNextMessages(nf.lead.UserID)); got != 1 {
			t.Fatalf("expected still 1 message after repeat sweep, got %d", got)
		}
		e.sql(`UPDATE lead_no_next_events SET resolved_at = ? WHERE issue_id = ? AND resolved_at IS NULL`, at35.UnixMilli(), isWork.ID)
		at40 := base.Add(40 * time.Minute)
		nf.now = at40
		e.ok(e.SweepLeadWatch(ctx, at40))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, isWork.ID); n != 2 {
			t.Fatalf("expected reopened row after blip, got %d", n)
		}
		if got := len(nf.leadNoNextMessages(nf.lead.UserID)); got != 1 {
			t.Fatalf("expected 24h per-issue cooldown to suppress second message after unchanged reopen, got %d", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL AND woken_at IS NULL`, isWork.ID); n != 1 {
			t.Fatalf("expected reopened row within cooldown to stay woken_at IS NULL, got %d", n)
		}

		// A meaningful change of the issue (status change) starts the count again once 30m pass.
		e.sql(`UPDATE events SET created_at = ? WHERE issue_id = ?`, nf.baseMs, isRev.ID)
		changeAt := base.Add(45 * time.Minute)
		nf.now = changeAt
		must(e.UpdateIssue(ctx, e.owner, isRev.ID, IssueInput{StatusID: ptr(e.p.status("In Progress"))}))(t)
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isRev.ID)
		e.sql(`UPDATE events SET created_at = ? WHERE issue_id = ? AND created_at > ?`, changeAt.UnixMilli(), isRev.ID, nf.baseMs)
		e.ok(e.SweepLeadWatch(ctx, changeAt.Add(time.Minute)))
		at75 := changeAt.Add(30 * time.Minute)
		nf.now = at75
		e.ok(e.SweepLeadWatch(ctx, at75))
		msgs = nf.leadNoNextMessages(nf.lead.UserID)
		if len(msgs) != 2 || !strings.Contains(msgs[1], isRev.Key) || strings.Contains(msgs[1], isWork.Key) || strings.Contains(msgs[1], isMerge.Key) {
			t.Fatalf("expected second message only for changed issue %s, got %v", isRev.Key, msgs)
		}

		// After 24h with no change, a reopened row may notify again.
		e.sql(`UPDATE lead_no_next_events SET resolved_at = ? WHERE issue_id = ? AND resolved_at IS NULL`, at75.UnixMilli(), isWork.ID)
		at25h := at30.Add(24 * time.Hour)
		nf.now = at25h
		e.ok(e.SweepLeadWatch(ctx, at25h))
		msgs = nf.leadNoNextMessages(nf.lead.UserID)
		if len(msgs) != 3 || !strings.Contains(msgs[2], isWork.Key) {
			t.Fatalf("expected message for %s after 24h cooldown elapsed, got %v", isWork.Key, msgs)
		}

		// 2. Long list (> maxLeadWaitingList) is cut with "and N more"; cut items stay
		// woken_at IS NULL and are named in the next round's message.
		proj2 := e.project("CutProj", "CUT")
		cutLead := e.runnerAgent(e.owner, "CutLead")
		cutCoder := e.runnerAgent(e.owner, "CutCoder")
		must(e.SetAgentSetup(ctx, e.owner, cutLead.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		must(e.SetAgentSetup(ctx, e.owner, cutCoder.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		cutLeadNode := must(e.CreateTeamNode(ctx, e.owner, proj2.ID, TeamNodeInput{Role: "Lead", AgentID: cutLead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, proj2.ID, TeamNodeInput{Role: "Coder", AgentID: cutCoder.UserID, ParentID: &cutLeadNode.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, proj2.ID, ProjectInput{AgentsRun: ptr(true), AgentsLeadWatch: ptr(true)}))(t)

		const extraTotal = maxLeadWaitingList + 2
		for i := range extraTotal {
			is := e.issueIn(proj2.ID, fmt.Sprintf("Cut %02d", i))
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
				proj2.status("In Progress"), cutCoder.UserID, at25h.UnixMilli(), at25h.UnixMilli(), is.ID)
		}

		cutRound1 := at25h.Add(30 * time.Minute)
		nf.now = cutRound1
		e.ok(e.SweepLeadWatch(ctx, cutRound1))
		cutMsgs := nf.leadNoNextMessages(cutLead.UserID)
		if len(cutMsgs) != 1 || !strings.Contains(cutMsgs[0], "and 2 more") {
			t.Fatalf("expected 1 cut message with 'and 2 more', got %v", cutMsgs)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE project_id = ? AND woken_at IS NOT NULL`, proj2.ID); n != maxLeadWaitingList {
			t.Fatalf("expected %d rows marked told in round 1, got %d", maxLeadWaitingList, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE project_id = ? AND woken_at IS NULL`, proj2.ID); n != 2 {
			t.Fatalf("expected 2 cut rows left unclaimed, got %d", n)
		}

		cutRound2 := cutRound1.Add(time.Minute)
		nf.now = cutRound2
		e.ok(e.SweepLeadWatch(ctx, cutRound2))
		cutMsgs = nf.leadNoNextMessages(cutLead.UserID)
		if len(cutMsgs) != 2 || strings.Contains(cutMsgs[1], "and ") {
			t.Fatalf("expected 2nd message with remaining 2 cut issues, got %v", cutMsgs)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE project_id = ? AND woken_at IS NULL`, proj2.ID); n != 0 {
			t.Fatalf("expected all %d cut rows marked told after round 2, got %d untold", extraTotal, n)
		}
	})
}

func TestLeadNoNextEventsEscalationNoMailAndResolution(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nf := newNoNextFixture(t, e)
		base := nf.now

		// Enable email on owner to verify Needs you escalation sends no email.
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		e.sql(`UPDATE users SET email_verified_at = 1 WHERE id = ?`, e.owner.UserID)
		must(e.SetNotificationSettings(ctx, e.owner, NotificationSettingsInput{Email: ptr(true)}))(t)

		isStall := nf.addIssue("Escalate me", "In Progress", &nf.coder.UserID)
		isStop := nf.addIssue("Stop me", "In Progress", &nf.coder.UserID)
		isDone := nf.addIssue("Finish me", "In Progress", &nf.coder.UserID)

		// Known cause (lead_stuck_events) must not be reported twice by no-next-event.
		isKnown := nf.addIssue("Known stuck", "In Progress", &nf.coder.UserID)
		nf.addJob("j-known-fail", isKnown.ID, nf.coder.UserID, jobFailed, "assigned", "", nil, ptr(nf.baseMs))
		e.sql(`INSERT INTO lead_stuck_events (id, project_id, issue_id, leader_agent_id, stuck_agent_id, cause, cause_key, cause_job_id, detail, created_at)
			VALUES ('lse-nn', ?, ?, ?, ?, 'job_failed', 'k-nn', 'j-known-fail', 'err', ?)`, e.p.ID, isKnown.ID, nf.lead.UserID, nf.coder.UserID, nf.baseMs)

		// At 30m: lead woken once for the 3 unknown stalls (not isKnown).
		at30 := base.Add(30 * time.Minute)
		nf.now = at30
		e.ok(e.SweepLeadWatch(ctx, at30))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, isKnown.ID); n != 0 {
			t.Fatalf("expected known stuck issue excluded from lead_no_next_events, got %d", n)
		}
		msgs := nf.leadNoNextMessages(nf.lead.UserID)
		if len(msgs) != 1 || strings.Contains(msgs[0], isKnown.Key) {
			t.Fatalf("expected 1 message without known stuck issue, got %v", msgs)
		}
		if _, shown := nf.needItemFor(isStall.ID); shown {
			t.Fatal("expected stalled issue hidden from Needs you before 2h")
		}

		// At 2h29m after wake: still hidden.
		atBefore2h := at30.Add(2*time.Hour - time.Minute)
		nf.now = atBefore2h
		e.ok(e.SweepLeadWatch(ctx, atBefore2h))
		if _, shown := nf.needItemFor(isStall.ID); shown {
			t.Fatal("expected stalled issue still hidden 1m before 2h deadline")
		}

		// Snapshot notification counts before the escalation sweep (creation emits assignment notices).
		notifBefore := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id IN (?, ?, ?)`, isStall.ID, isStop.ID, isDone.ID)
		mailBefore := e.count(`SELECT COUNT(*) FROM notification_mails WHERE subject_id IN (?, ?, ?)`, isStall.ID, isStop.ID, isDone.ID)

		// At 2h after wake: shows in Needs you as waiting with no mail.
		at2h := at30.Add(2 * time.Hour)
		nf.now = at2h
		e.ok(e.SweepLeadWatch(ctx, at2h))
		for _, id := range []string{isStall.ID, isStop.ID, isDone.ID} {
			need, shown := nf.needItemFor(id)
			if !shown {
				t.Fatalf("expected %s in Needs you after 2h", id)
			}
			if need.Reason != "waiting" || need.NextStep != "Review the issue and decide how to continue" || !strings.HasPrefix(need.Detail, "No next event: ") {
				t.Fatalf("unexpected Needs you entry for %s: %+v", id, need)
			}
			if need.Since != nf.baseMs {
				t.Fatalf("expected since=%d, got %d", nf.baseMs, need.Since)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications n JOIN events ev ON ev.id = n.event_id WHERE ev.issue_id IN (?, ?, ?)`, isStall.ID, isStop.ID, isDone.ID); n != notifBefore {
			t.Fatalf("expected no new notifications for escalated no-next issues, before=%d after=%d", notifBefore, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notification_mails WHERE subject_id IN (?, ?, ?)`, isStall.ID, isStop.ID, isDone.ID); n != mailBefore {
			t.Fatalf("expected no new notification_mails for escalated no-next issues, before=%d after=%d", mailBefore, n)
		}

		// Stopping leaves Needs you immediately; finishing leaves Needs you immediately;
		// adding a next event leaves Needs you on the next sweep.
		e.sql(`UPDATE issues SET agent_state = 'stopped' WHERE id = ?`, isStop.ID)
		if _, shown := nf.needItemFor(isStop.ID); shown {
			t.Fatal("expected stopped issue to leave Needs you immediately")
		}
		must(e.UpdateIssue(ctx, e.owner, isDone.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
		if _, shown := nf.needItemFor(isDone.ID); shown {
			t.Fatal("expected resolved issue to leave Needs you immediately")
		}
		nf.addJob("j-next-event", isStall.ID, nf.coder.UserID, jobRunning, "assigned", "", nil, nil)
		atNext := at2h.Add(time.Minute)
		nf.now = atNext
		e.ok(e.SweepLeadWatch(ctx, atNext))
		if _, shown := nf.needItemFor(isStall.ID); shown {
			t.Fatal("expected issue with a new next event to leave Needs you")
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE resolved_at IS NULL`); n != 0 {
			t.Fatalf("expected all no-next rows closed, got %d open", n)
		}
	})
}

func TestLeadNoNextEventsRoutingPausedTopOutsideAndFailedBlocker(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nf := newNoNextFixture(t, e)
		base := nf.now

		// Add a nested team: lead -> subLead -> nestedCoder.
		_, subLead := nf.pairExtraRunner("SubLead")
		subNodeID := ""
		e.ok(e.DB.Q().Get(ctx, &subNodeID, `SELECT id FROM team_nodes WHERE project_id = ? AND agent_id = ?`, e.p.ID, subLead.UserID))
		nestedRunner, nestedCoder := nf.pairExtraRunner("NestedBox")
		e.sql(`UPDATE team_nodes SET parent_id = ? WHERE project_id = ? AND agent_id = ?`, subNodeID, e.p.ID, nestedCoder.UserID)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, base.UnixMilli(), nestedRunner.ID)

		// 1. Issue of the top agent itself wakes the top agent.
		isTop := nf.addIssue("Top agent issue", "In Progress", &nf.lead.UserID)

		// 2. Work issue of nested coder wakes its direct parent (subLead), not top lead.
		isNestedWork := nf.addIssue("Nested work", "In Progress", &nestedCoder.UserID)

		// 3. Approved PR of nested coder needing merge wakes top lead, not subLead.
		isNestedMerge := nf.addIssue("Nested merge", "In Review", &nestedCoder.UserID)
		nf.addKuraPR(isNestedMerge.ID, 70, "h-nm-70", "passed")
		nf.addReview(isNestedMerge.ID, "h-nm-70", "ok", nf.baseMs)
		nf.addMergeWake(isNestedMerge.ID, 70, "h-nm-70", "", "", nil, "", 0, false, nil, "", "")

		// 4. Accepted issue from outside wakes no lead and goes to Needs you directly.
		isOutside := nf.addIssue("Outside stall", "In Progress", &nf.coder.UserID)
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, isOutside.ID)

		// 5. Issue whose last job failed and whose blocker is done since stays excluded from
		// lead_no_next_events (it is already surfaced by lead_stuck_events / Needs you as failed).
		isFailedBlocked := nf.addIssue("Failed then blocker done", "In Progress", &nf.coder.UserID)
		blocker := nf.addIssue("Done blocker", "In Progress", nil)
		must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", isFailedBlocked.ID))(t)
		nf.addJob("j-failed-blk", isFailedBlocked.ID, nf.coder.UserID, jobFailed, "assigned", "", nil, ptr(nf.baseMs))
		must(e.UpdateIssue(ctx, e.owner, blocker.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)

		// Pause subLead so isNestedWork cannot wake subLead right away.
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, base.UnixMilli(), subLead.UserID)

		at30 := base.Add(30 * time.Minute)
		nf.now = at30
		e.ok(e.SweepLeadWatch(ctx, at30))

		// Outside issue goes to Needs you immediately with no lead message.
		if _, shown := nf.needItemFor(isOutside.ID); !shown {
			t.Fatal("expected outside issue in Needs you immediately")
		}
		// Failed job after blocker finished is excluded from no-next-events and shown as failed in Needs you.
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, isFailedBlocked.ID); n != 0 {
			t.Fatalf("expected failed job with done blocker excluded from lead_no_next_events, got %d", n)
		}
		if need, shown := nf.needItemFor(isFailedBlocked.ID); !shown || need.Reason != "failed" {
			t.Fatalf("expected failed job with done blocker in Needs you as failed, shown=%v need=%+v", shown, need)
		}

		// Top lead receives isTop and isNestedMerge in one message, and NOT isNestedWork or isOutside.
		topMsgs := nf.leadNoNextMessages(nf.lead.UserID)
		if len(topMsgs) != 1 {
			t.Fatalf("expected 1 message to top lead, got %d: %v", len(topMsgs), topMsgs)
		}
		for _, want := range []string{isTop.Key, isNestedMerge.Key} {
			if !strings.Contains(topMsgs[0], want) {
				t.Fatalf("expected %s in top lead message:\n%s", want, topMsgs[0])
			}
		}
		for _, forbid := range []string{isNestedWork.Key, isOutside.Key, isFailedBlocked.Key} {
			if strings.Contains(topMsgs[0], forbid) {
				t.Fatalf("did not expect %s in top lead message:\n%s", forbid, topMsgs[0])
			}
		}

		// While subLead is paused, isNestedWork waits up to 2h before escalating to Needs you.
		if got := len(nf.leadNoNextMessages(subLead.UserID)); got != 0 {
			t.Fatalf("expected paused subLead not woken, got %d messages", got)
		}
		if _, shown := nf.needItemFor(isNestedWork.ID); shown {
			t.Fatal("expected paused-lead issue hidden from Needs you before 2h")
		}

		at2h29 := at30.Add(2*time.Hour - time.Minute)
		nf.now = at2h29
		e.ok(e.SweepLeadWatch(ctx, at2h29))
		if _, shown := nf.needItemFor(isNestedWork.ID); shown {
			t.Fatal("expected paused-lead issue still hidden 1m before 2h")
		}

		at2h30 := at30.Add(2 * time.Hour)
		nf.now = at2h30
		e.ok(e.SweepLeadWatch(ctx, at2h30))
		if need, shown := nf.needItemFor(isNestedWork.ID); !shown || need.Reason != "waiting" {
			t.Fatalf("expected paused-lead issue in Needs you after 2h, shown=%v need=%+v", shown, need)
		}

		// No eligible lead (disabled lead setup) goes to Needs you directly without waking.
		projNoLead := e.project("NoLeadProj", "NOL")
		nlDeadLead := e.runnerAgent(e.owner, "DeadLead")
		must(e.SetAgentSetup(ctx, e.owner, nlDeadLead.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: false}))(t)
		nlDeadNode := must(e.CreateTeamNode(ctx, e.owner, projNoLead.ID, TeamNodeInput{Role: "Lead", AgentID: nlDeadLead.UserID}))(t)
		nlCoder := e.runnerAgent(e.owner, "NoLeadCoder")
		must(e.SetAgentSetup(ctx, e.owner, nlCoder.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		must(e.CreateTeamNode(ctx, e.owner, projNoLead.ID, TeamNodeInput{Role: "Coder", AgentID: nlCoder.UserID, ParentID: &nlDeadNode.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, projNoLead.ID, ProjectInput{AgentsRun: ptr(true), AgentsLeadWatch: ptr(true)}))(t)
		isNoLead := e.issueIn(projNoLead.ID, "No lead stall")
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isNoLead.ID)
		e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
			projNoLead.status("In Progress"), nlCoder.UserID, at2h30.UnixMilli(), at2h30.UnixMilli(), isNoLead.ID)

		atNoLead := at2h30.Add(30 * time.Minute)
		nf.now = atNoLead
		e.ok(e.SweepLeadWatch(ctx, atNoLead))
		if _, shown := nf.needItemFor(isNoLead.ID); !shown {
			t.Fatal("expected issue with disabled (ineligible) lead in Needs you immediately")
		}
		if got := len(nf.leadNoNextMessages(nlDeadLead.UserID)); got != 0 {
			t.Fatalf("expected disabled lead not woken, got %d messages", got)
		}

		// Also verify unpaused subLead receives a message when unpaused before 2h.
		isNestedWork2 := nf.addIssue("Nested work 2", "In Progress", &nestedCoder.UserID)
		e.sql(`UPDATE issues SET created_at = ?, updated_at = ? WHERE id = ?`, at2h30.UnixMilli(), at2h30.UnixMilli(), isNestedWork2.ID)
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, subLead.UserID)
		nf.now = atNoLead
		e.ok(e.SweepLeadWatch(ctx, atNoLead))
		subMsgs := nf.leadNoNextMessages(subLead.UserID)
		if len(subMsgs) != 1 || !strings.Contains(subMsgs[0], isNestedWork2.Key) || strings.Contains(subMsgs[0], isNestedMerge.Key) {
			t.Fatalf("expected subLead woken for %s only, got %v", isNestedWork2.Key, subMsgs)
		}
	})
}

func TestLeadNoNextEventsWaitingTalkAndCutOverflow(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nf := newNoNextFixture(t, e)
		base := nf.now

		// Lead has an open talk job in 'waiting': leaderReadyNow returns true,
		// while wakeTeamLeaderInput returns woke=false. The find must escalate 2h after found_at.
		talkID := store.NewID()
		e.sql(`INSERT INTO project_talks (id, project_id, agent_id, session, runner_id, program, created_at, updated_at)
			VALUES (?, ?, ?, 's-wait', ?, 'codex', ?, ?)`, talkID, e.p.ID, nf.lead.UserID, nf.runner.ID, nf.baseMs, nf.baseMs)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, talk_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, created_at)
			VALUES ('j-talk-wait', ?, ?, ?, ?, 'codex', 'gpt-5', 'message', 'waiting', 1, 'runner gone', '', ?)`,
			nf.lead.UserID, talkID, e.p.ID, nf.runner.ID, nf.baseMs)

		isWaitTalk := nf.addIssue("Waiting talk stall", "In Progress", &nf.coder.UserID)

		at30 := base.Add(30 * time.Minute)
		nf.now = at30
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, at30))
		if got := len(nf.leadNoNextMessages(nf.lead.UserID)); got != 0 {
			t.Fatalf("expected lead with waiting talk not woken, got %d messages", got)
		}
		if _, shown := nf.needItemFor(isWaitTalk.ID); shown {
			t.Fatal("expected waiting-talk stall hidden from Needs you before 2h")
		}

		atBefore2h := at30.Add(2*time.Hour - time.Minute)
		nf.now = atBefore2h
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, atBefore2h))
		if _, shown := nf.needItemFor(isWaitTalk.ID); shown {
			t.Fatal("expected waiting-talk stall still hidden 1m before 2h")
		}

		at2h := at30.Add(2 * time.Hour)
		nf.now = at2h
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, at2h))
		if need, shown := nf.needItemFor(isWaitTalk.ID); !shown || need.Reason != "waiting" {
			t.Fatalf("expected waiting-talk stall in Needs you after 2h, shown=%v need=%+v", shown, need)
		}

		// Rows cut from a message that was sent must NOT escalate even when found_at is 2h+ old.
		projCut := e.project("CutOver", "COVR")
		cutLead := e.runnerAgent(e.owner, "CutOverLead")
		cutCoder := e.runnerAgent(e.owner, "CutOverCoder")
		must(e.SetAgentSetup(ctx, e.owner, cutLead.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		must(e.SetAgentSetup(ctx, e.owner, cutCoder.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		cutLeadNode := must(e.CreateTeamNode(ctx, e.owner, projCut.ID, TeamNodeInput{Role: "Lead", AgentID: cutLead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, projCut.ID, TeamNodeInput{Role: "Coder", AgentID: cutCoder.UserID, ParentID: &cutLeadNode.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, projCut.ID, ProjectInput{AgentsRun: ptr(true), AgentsLeadWatch: ptr(true)}))(t)

		const cutTotal = maxLeadWaitingList + 2
		for i := range cutTotal {
			is := e.issueIn(projCut.ID, fmt.Sprintf("CutOver %02d", i))
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
				projCut.status("In Progress"), cutCoder.UserID, base.UnixMilli(), base.UnixMilli(), is.ID)
			e.sql(`INSERT INTO lead_no_next_events (id, project_id, issue_id, outside, missing, since_at, found_at, status_name, step_agent_id, step_kind, seen_rounds)
				VALUES (?, ?, ?, FALSE, 'in progress, no open job', ?, ?, 'In Progress', ?, 'work', 1)`,
				store.NewID(), projCut.ID, is.ID, base.UnixMilli(), base.UnixMilli(), cutCoder.UserID)
		}
		e.ok(e.SweepLeadWatch(ctx, at2h))
		if got := len(nf.leadNoNextMessages(cutLead.UserID)); got != 1 {
			t.Fatalf("expected 1 sent batch message for CutOver, got %d", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE project_id = ? AND woken_at IS NOT NULL`, projCut.ID); n != maxLeadWaitingList {
			t.Fatalf("expected %d rows woken, got %d", maxLeadWaitingList, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE project_id = ? AND woken_at IS NULL AND escalated_at IS NULL`, projCut.ID); n != 2 {
			t.Fatalf("expected 2 cut rows kept unescalated after sent message, got %d", n)
		}
	})
}

func TestLeadNoNextEventsQuietAndNotStartedNoReset(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nf := newNoNextFixture(t, e)
		base := nf.now

		// 1. MarkQuietAgents between message and escalation keeps one message and escalates on time.
		isQuietMid := nf.addIssue("Quiet mid", "In Progress", &nf.coder.UserID)
		e.sql(`UPDATE issues SET agent_state = 'working', agent_state_at = ?, agent_seen_at = ? WHERE id = ?`, nf.baseMs, nf.baseMs, isQuietMid.ID)
		nf.addJob("j-qm", isQuietMid.ID, nf.coder.UserID, jobDone, "assigned", "", nil, ptr(nf.baseMs))

		// 2. MarkQuietAgents after escalation keeps the entry in Needs you with its original since and text.
		quietProj := e.project("QuietLater", "QLAT")
		qLead := e.runnerAgent(e.owner, "QLatLead")
		qCoder := e.runnerAgent(e.owner, "QLatCoder")
		must(e.SetAgentSetup(ctx, e.owner, qLead.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		must(e.SetAgentSetup(ctx, e.owner, qCoder.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		qLeadNode := must(e.CreateTeamNode(ctx, e.owner, quietProj.ID, TeamNodeInput{Role: "Lead", AgentID: qLead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, quietProj.ID, TeamNodeInput{Role: "Coder", AgentID: qCoder.UserID, ParentID: &qLeadNode.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, quietProj.ID, ProjectInput{AgentsRun: ptr(true), AgentsLeadWatch: ptr(true), QuietMinutes: ptr(int64(240))}))(t)
		isQuietAfter := e.issueIn(quietProj.ID, "Quiet after")
		e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, isQuietAfter.ID)
		e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = 'working', agent_state_at = ?, agent_seen_at = ?, created_at = ?, updated_at = ? WHERE id = ?`,
			quietProj.status("In Progress"), qCoder.UserID, nf.baseMs, nf.baseMs, nf.baseMs, nf.baseMs, isQuietAfter.ID)
		nf.addJob("j-qa", isQuietAfter.ID, qCoder.UserID, jobDone, "assigned", "", nil, ptr(nf.baseMs))
		e.sql(`UPDATE agent_jobs SET project_id = ? WHERE id = 'j-qa'`, quietProj.ID)

		at30 := base.Add(30 * time.Minute)
		nf.now = at30
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, at30))

		at60 := base.Add(60 * time.Minute)
		nf.now = at60
		nf.poll("inst-net", nil, 4)
		e.ok(e.MarkQuietAgents(ctx, at60))
		if got := e.state(isQuietMid.ID); got != agentQuiet {
			t.Fatalf("expected %s quiet after MarkQuietAgents, got %q", isQuietMid.ID, got)
		}
		at95 := base.Add(95 * time.Minute)
		nf.now = at95
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, at95))
		if got := len(nf.leadNoNextMessages(nf.lead.UserID)); got != 1 {
			t.Fatalf("expected quiet mark not to trigger a second message, got %d", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, isQuietMid.ID); n != 1 {
			t.Fatalf("expected 1 no-next row for quiet mid issue, got %d", n)
		}

		at2h30 := at30.Add(2 * time.Hour)
		nf.now = at2h30
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, at2h30))
		for _, id := range []string{isQuietMid.ID, isQuietAfter.ID} {
			need, shown := nf.needItemFor(id)
			if !shown || need.Reason != "waiting" || need.Since != nf.baseMs || !strings.HasPrefix(need.Detail, "No next event: ") {
				t.Fatalf("unexpected Needs you for %s at 2h30m: shown=%v need=%+v", id, shown, need)
			}
		}

		at4h := base.Add(4 * time.Hour)
		nf.now = at4h
		nf.poll("inst-net", nil, 4)
		e.ok(e.MarkQuietAgents(ctx, at4h))
		if got := e.state(isQuietAfter.ID); got != agentQuiet {
			t.Fatalf("expected %s quiet at 4h, got %q", isQuietAfter.ID, got)
		}
		at4h35 := at4h.Add(35 * time.Minute)
		nf.now = at4h35
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, at4h35))
		if got := len(nf.leadNoNextMessages(qLead.UserID)); got != 1 {
			t.Fatalf("expected quiet mark after escalation not to send a second message, got %d", got)
		}
		if need, shown := nf.needItemFor(isQuietAfter.ID); !shown || need.Reason != "waiting" || need.Since != nf.baseMs || !strings.HasPrefix(need.Detail, "No next event: ") {
			t.Fatalf("expected quiet-after issue to keep Needs you entry, shown=%v need=%+v", shown, need)
		}

		// 3. MarkIdleAgents (not_started) uses store.Now(): verify before 30m, between message and escalation, and after escalation.
		idleProj := e.project("IdleProj", "IDLE")
		iLead := e.runnerAgent(e.owner, "IdleLead")
		iCoder := e.runnerAgent(e.owner, "IdleCoder")
		must(e.SetAgentSetup(ctx, e.owner, iLead.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		must(e.SetAgentSetup(ctx, e.owner, iCoder.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		iLeadNode := must(e.CreateTeamNode(ctx, e.owner, idleProj.ID, TeamNodeInput{Role: "Lead", AgentID: iLead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, idleProj.ID, TeamNodeInput{Role: "Coder", AgentID: iCoder.UserID, ParentID: &iLeadNode.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, idleProj.ID, ProjectInput{AgentsRun: ptr(true), AgentsLeadWatch: ptr(true)}))(t)

		wall := time.Now().UTC().Truncate(time.Second)
		mkIdle := func(title string, baseAt time.Time, state string) IssueDetail {
			nf.now = baseAt
			is := e.issueIn(idleProj.ID, title)
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = ?, agent_state_at = ?, created_at = ?, updated_at = ? WHERE id = ?`,
				idleProj.status("In Progress"), iCoder.UserID, state, baseAt.UnixMilli(), baseAt.UnixMilli(), baseAt.UnixMilli(), is.ID)
			e.sql(`UPDATE events SET created_at = ? WHERE issue_id = ?`, baseAt.UnixMilli(), is.ID)
			return is
		}

		// 3a. Before 30m: MarkIdleAgents marks not_started around +15m, yet the 30m rule still fires at +30m.
		base30 := wall.Add(-15 * time.Minute)
		isIdle30 := mkIdle("Idle early", base30, agentQueued)
		e.ok(e.MarkIdleAgents(ctx))
		if got := e.state(isIdle30.ID); got != agentNotStarted {
			t.Fatalf("expected %s not_started, got %q", isIdle30.ID, got)
		}
		nf.now = base30.Add(29 * time.Minute)
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, nf.now))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, isIdle30.ID); n != 0 {
			t.Fatalf("expected no find at 29m for idle issue, got %d", n)
		}
		nf.now = base30.Add(30 * time.Minute)
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, nf.now))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL AND since_at = ?`, isIdle30.ID, base30.UnixMilli()); n != 1 {
			t.Fatalf("expected find at 30m with original since_at=%d, got %d", base30.UnixMilli(), n)
		}

		// 3b. Between message and escalation: MarkIdleAgents keeps one message and escalates at baseMid + 2h30m.
		baseMid := wall.Add(-time.Hour)
		isIdleMid := mkIdle("Idle mid", baseMid, agentQueued)
		nf.now = baseMid.Add(30 * time.Minute)
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, nf.now))
		msgsBefore := len(nf.leadNoNextMessages(iLead.UserID))
		e.ok(e.MarkIdleAgents(ctx))
		if got := e.state(isIdleMid.ID); got != agentNotStarted {
			t.Fatalf("expected %s not_started mid, got %q", isIdleMid.ID, got)
		}
		nf.now = wall.Add(35 * time.Minute)
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, nf.now))
		if got := len(nf.leadNoNextMessages(iLead.UserID)); got != msgsBefore {
			t.Fatalf("expected not_started mark mid-stall not to send another message, before=%d after=%d", msgsBefore, got)
		}
		nf.now = baseMid.Add(2*time.Hour + 30*time.Minute)
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, nf.now))
		if need, shown := nf.needItemFor(isIdleMid.ID); !shown || need.Reason != "waiting" || need.Since != baseMid.UnixMilli() || !strings.HasPrefix(need.Detail, "No next event: ") {
			t.Fatalf("expected idle-mid issue in Needs you at 2h30m, shown=%v need=%+v", shown, need)
		}

		// 3c. After escalation: MarkIdleAgents keeps the entry in Needs you with its original since and text.
		baseAfter := wall.Add(-3 * time.Hour)
		isIdleAfter := mkIdle("Idle after", baseAfter, agentWorking)
		nf.now = baseAfter.Add(30 * time.Minute)
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, nf.now))
		nf.now = baseAfter.Add(2*time.Hour + 30*time.Minute)
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, nf.now))
		msgsAfterEsc := len(nf.leadNoNextMessages(iLead.UserID))
		e.sql(`UPDATE issues SET agent_state = 'queued', agent_state_at = ? WHERE id = ?`, baseAfter.UnixMilli(), isIdleAfter.ID)
		e.ok(e.MarkIdleAgents(ctx))
		if got := e.state(isIdleAfter.ID); got != agentNotStarted {
			t.Fatalf("expected %s not_started after escalation, got %q", isIdleAfter.ID, got)
		}
		nf.now = wall.Add(35 * time.Minute)
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, nf.now))
		if got := len(nf.leadNoNextMessages(iLead.UserID)); got != msgsAfterEsc {
			t.Fatalf("expected not_started mark after escalation not to send another message, before=%d after=%d", msgsAfterEsc, got)
		}
		if need, shown := nf.needItemFor(isIdleAfter.ID); !shown || need.Reason != "waiting" || need.Since != baseAfter.UnixMilli() || !strings.HasPrefix(need.Detail, "No next event: ") {
			t.Fatalf("expected idle-after issue to keep Needs you entry, shown=%v need=%+v", shown, need)
		}
	})
}

func TestLeadNoNextEventsStaleOpenStepsSetWorkAndReport(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nf := newNoNextFixture(t, e)
		base := nf.now

		// Nested team: lead -> subLead -> nestedCoder, with nestedCoder as project reviewer
		// so review routes to subLead while merge routes to top lead.
		_, subLead := nf.pairExtraRunner("StaleSubLead")
		subNodeID := ""
		e.ok(e.DB.Q().Get(ctx, &subNodeID, `SELECT id FROM team_nodes WHERE project_id = ? AND agent_id = ?`, e.p.ID, subLead.UserID))
		nestedRunner, nestedCoder := nf.pairExtraRunner("StaleNested")
		e.sql(`UPDATE team_nodes SET parent_id = ? WHERE project_id = ? AND agent_id = ?`, subNodeID, e.p.ID, nestedCoder.UserID)
		e.sql(`UPDATE runners SET last_seen_at = ? WHERE id = ?`, base.UnixMilli(), nestedRunner.ID)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsReviewerID: &nestedCoder.UserID}))(t)

		// Open pre-0095/changeover rows with empty step_kind and NULL step_agent_id.
		isStaleMerge := nf.addIssue("Stale merge row", "In Review", &nestedCoder.UserID)
		nf.addKuraPR(isStaleMerge.ID, 80, "h-sm-80", "passed")
		nf.addReview(isStaleMerge.ID, "h-sm-80", "ok", nf.baseMs)
		nf.addMergeWake(isStaleMerge.ID, 80, "h-sm-80", "", "", nil, "", 0, false, nil, "", "")
		e.sql(`INSERT INTO lead_no_next_events (id, project_id, issue_id, outside, missing, since_at, found_at, status_name, step_agent_id, step_kind, seen_rounds)
			VALUES ('lnn-stale-merge', ?, ?, FALSE, 'old text', ?, ?, 'In Review', NULL, '', 1)`,
			e.p.ID, isStaleMerge.ID, nf.baseMs, base.Add(30*time.Minute).UnixMilli())

		isStaleRev := nf.addIssue("Stale unassigned review row", "In Review", nil)
		nf.addKuraPR(isStaleRev.ID, 81, "h-sr-81", "passed")
		e.sql(`INSERT INTO lead_no_next_events (id, project_id, issue_id, outside, missing, since_at, found_at, status_name, step_agent_id, step_kind, seen_rounds)
			VALUES ('lnn-stale-rev', ?, ?, FALSE, 'old text', ?, ?, 'In Review', NULL, '', 1)`,
			e.p.ID, isStaleRev.ID, nf.baseMs, base.Add(30*time.Minute).UnixMilli())

		// Escalated outside issue with agent_state NULL and non-waiting status for setWork and Report.
		isEscalated := nf.addIssue("Escalated setWork and report", "In Progress", &nf.coder.UserID)
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, isEscalated.ID)

		at30 := base.Add(30 * time.Minute)
		nf.now = at30
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, at30))

		// Merge row refreshed and routed to top lead with merge_pull_request call.
		var mStepKind string
		var mStepAgent *string
		e.ok(e.DB.Q().Get(ctx, &mStepKind, `SELECT step_kind FROM lead_no_next_events WHERE id = 'lnn-stale-merge'`))
		e.ok(e.DB.Q().Get(ctx, &mStepAgent, `SELECT step_agent_id FROM lead_no_next_events WHERE id = 'lnn-stale-merge'`))
		if mStepKind != noNextStepMerge || mStepAgent != nil {
			t.Fatalf("expected stale merge row updated to merge/nil, got %q/%v", mStepKind, mStepAgent)
		}
		topMsgs := nf.leadNoNextMessages(nf.lead.UserID)
		if len(topMsgs) != 1 || !strings.Contains(topMsgs[0], isStaleMerge.Key) || !strings.Contains(topMsgs[0], "merge_pull_request") {
			t.Fatalf("expected top lead woken for stale merge row, got %v", topMsgs)
		}

		// Unassigned review row refreshed and routed to reviewer's parent (subLead), NOT escalated as no-lead.
		var rStepKind string
		var rStepAgent *string
		e.ok(e.DB.Q().Get(ctx, &rStepKind, `SELECT step_kind FROM lead_no_next_events WHERE id = 'lnn-stale-rev'`))
		e.ok(e.DB.Q().Get(ctx, &rStepAgent, `SELECT step_agent_id FROM lead_no_next_events WHERE id = 'lnn-stale-rev'`))
		if rStepKind != noNextStepReview || deref(rStepAgent) != nestedCoder.UserID {
			t.Fatalf("expected stale review row updated to review/%s, got %q/%v", nestedCoder.UserID, rStepKind, rStepAgent)
		}
		if _, shown := nf.needItemFor(isStaleRev.ID); shown {
			t.Fatal("expected stale unassigned review row routed to reviewer's parent, not escalated as no-lead")
		}
		subMsgs := nf.leadNoNextMessages(subLead.UserID)
		if len(subMsgs) != 1 || !strings.Contains(subMsgs[0], isStaleRev.Key) || !strings.Contains(subMsgs[0], "update_task_status") || strings.Contains(subMsgs[0], isStaleMerge.Key) {
			t.Fatalf("expected subLead woken for stale review row only, got %v", subMsgs)
		}

		// setWork marks the escalated agent_state=NULL issue as waits_for='waiting' and waits_for_you=true for owner.
		gotOwner := must(e.Issue(ctx, e.owner, isEscalated.ID))(t)
		if deref(gotOwner.WaitsFor) != "waiting" || gotOwner.WaitsSince == nil || *gotOwner.WaitsSince != nf.baseMs || !gotOwner.WaitsForYou {
			t.Fatalf("expected owner Issue waits_for=waiting/since=%d/you=true, got waits_for=%v since=%v you=%v",
				nf.baseMs, gotOwner.WaitsFor, gotOwner.WaitsSince, gotOwner.WaitsForYou)
		}
		gotAgent := must(e.Issue(ctx, nf.coder, isEscalated.ID))(t)
		if deref(gotAgent.WaitsFor) != "waiting" || gotAgent.WaitsForYou {
			t.Fatalf("expected agent Issue waits_for=waiting/you=false, got waits_for=%v you=%v",
				gotAgent.WaitsFor, gotAgent.WaitsForYou)
		}

		// Report includes the escalated issue in Stuck as waiting with detail, next_step, and since_at.
		rep := must(e.Report(ctx, e.owner, e.ws.ID, ReportQuery{Since: at30.UnixMilli()}))(t)
		var found *ReportItem
		for i := range rep.Projects {
			if rep.Projects[i].ProjectID != e.p.ID {
				continue
			}
			for j := range rep.Projects[i].Groups.Stuck {
				if rep.Projects[i].Groups.Stuck[j].ID == isEscalated.ID {
					found = &rep.Projects[i].Groups.Stuck[j]
				}
			}
		}
		if found == nil {
			t.Fatalf("expected escalated issue %s in report Stuck group, got %+v", isEscalated.Key, rep.Projects)
		}
		if found.Reason != "waiting" || found.At != nf.baseMs || !strings.HasPrefix(found.Detail, "No next event: ") || found.NextStep != "Review the issue and decide how to continue" {
			t.Fatalf("unexpected report stuck item: %+v", *found)
		}

		// Once given a next event and swept, it leaves Report Stuck.
		nf.addJob("j-esc-recover", isEscalated.ID, nf.coder.UserID, jobRunning, "assigned", "", nil, nil)
		nf.now = at30.Add(time.Minute)
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, nf.now))
		repAfter := must(e.Report(ctx, e.owner, e.ws.ID, ReportQuery{Since: nf.now.UnixMilli()}))(t)
		for i := range repAfter.Projects {
			for _, it := range repAfter.Projects[i].Groups.Stuck {
				if it.ID == isEscalated.ID {
					t.Fatalf("expected recovered issue to leave report Stuck, got %+v", it)
				}
			}
		}
	})
}

func TestLeadNoNextEventsBeforeMergeLine(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nf := newNoNextFixture(t, e)
		base := nf.now
		t0 := nf.baseMs

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsFollow: ptr(followNeeded),
		}))(t)

		nextExtID := int64(9200)
		addRepo := func(name string) string {
			nextExtID++
			id := store.NewID()
			e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, default_branch, next_read_at, created_at)
				VALUES (?, ?, ?, ?, 'main', ?, ?)`, id, e.ws.ID, nextExtID, name, t0, t0)
			return id
		}
		addIssueIn := func(projID, title, statusName string, assignee *string) IssueDetail {
			is := e.issueIn(projID, title)
			e.sql(`DELETE FROM agent_jobs WHERE issue_id = ?`, is.ID)
			var stID string
			e.ok(e.DB.Q().Get(ctx, &stID, `SELECT id FROM statuses WHERE project_id = ? AND name = ?`, projID, statusName))
			e.sql(`UPDATE issues SET status_id = ?, assignee_id = ?, agent_state = NULL, agent_state_at = NULL, created_at = ?, updated_at = ? WHERE id = ?`,
				stID, assignee, t0, t0, is.ID)
			return is
		}
		addPR := func(repoID, issueID string, prNum int64, baseBranch, state, head, buildState string, changedAt int64) {
			chID := store.NewID()
			var build any
			if buildState != "" {
				build = buildState
			}
			e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, build_state, changed_at, created_at)
				VALUES (?, ?, ?, 'PR title', 'https://github.com/nova-works/net/pull/1', 'kura', TRUE, FALSE, FALSE, ?, ?, ?, ?, ?, ?, ?)`,
				chID, repoID, prNum, fmt.Sprintf("kura/pr-%d", prNum), baseBranch, head, state, build, changedAt, t0)
			e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, created_at)
				VALUES (?, ?, 'hand', TRUE, ?)`, chID, issueID, t0)
			e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, opened_by_kura, head_sha, head_seen_at, created_at)
				VALUES (?, ?, ?, ?, TRUE, ?, ?, ?)`, repoID, prNum, issueID, fmt.Sprintf("kura/pr-%d", prNum), head, changedAt, t0)
		}
		addAction := func(id, repoID, projID, issueID string, prNum int64, targetBranch, expectedHead, state, detail string, createdAt, updatedAt int64) {
			e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, state, detail, not_before, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, 'follow', ?, ?, ?, 'main-next', 'before_merge', ?, ?, ?, ?, ?)`,
				id, nf.runner.ID, repoID, projID, issueID, nf.coder.UserID, prNum, fmt.Sprintf("kura/pr-%d", prNum), targetBranch, expectedHead, state, detail, createdAt, createdAt, updatedAt)
		}
		addReviewBy := func(reviewerID, issueID, head, verdict string, at int64) {
			e.sql(`INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
				VALUES (?, ?, ?, ?, ?, ?, '[]', ?)`,
				store.NewID(), issueID, reviewerID, nf.coder.UserID, head, verdict, at)
		}

		// 1. PR1 holds the line on e.p (top_agent, agents_follow=needed); PR2 (no wake row),
		// PR3 (post-release wake row), and PR4 (deferred before_merge action) must stay silent past 30m.
		// Refused, tries-used-up, unapproved, and wrong-target-branch PRs must NOT be covered.
		isHold := addIssueIn(e.p.ID, "Line holder", "In Review", &nf.coder.UserID)
		addPR(nf.repoID, isHold.ID, 101, "main", "open", "h-line-101", "passed", t0)
		nf.addReview(isHold.ID, "h-line-101", "ok", t0)
		addAction("act-line-101", nf.repoID, e.p.ID, isHold.ID, 101, "main", "h-line-101", "queued", "", t0, t0)

		isWaitNoWake := addIssueIn(e.p.ID, "Wait no wake", "In Review", &nf.coder.UserID)
		addPR(nf.repoID, isWaitNoWake.ID, 102, "main", "open", "h-line-102", "passed", t0)
		nf.addReview(isWaitNoWake.ID, "h-line-102", "ok", t0)

		isWaitRelease := addIssueIn(e.p.ID, "Wait release wake", "In Review", &nf.coder.UserID)
		addPR(nf.repoID, isWaitRelease.ID, 103, "main", "open", "h-line-103", "passed", t0)
		nf.addReview(isWaitRelease.ID, "h-line-103", "ok", t0)
		nf.addMergeWake(isWaitRelease.ID, 103, "h-line-103", "", "", nil, "release", 0, false, nil, "", "")

		isWaitDeferred := addIssueIn(e.p.ID, "Wait deferred action", "In Review", &nf.coder.UserID)
		addPR(nf.repoID, isWaitDeferred.ID, 104, "main", "open", "h-line-104", "passed", t0)
		nf.addReview(isWaitDeferred.ID, "h-line-104", "ok", t0)
		addAction("act-line-104", nf.repoID, e.p.ID, isWaitDeferred.ID, 104, "main", "h-line-104", "canceled", "issue is busy", t0, t0)
		nf.addMergeWake(isWaitDeferred.ID, 104, "h-line-104", "follow", "updating", nil, "", 0, false, nil, "", "act-line-104")

		isRefusedWake := addIssueIn(e.p.ID, "Refused wake", "In Review", &nf.coder.UserID)
		addPR(nf.repoID, isRefusedWake.ID, 105, "main", "open", "h-line-105", "passed", t0)
		nf.addReview(isRefusedWake.ID, "h-line-105", "ok", t0)
		e.sql(`INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, job_id, attempts, refused_reason, refused_at, hold_kind, hold_reason, wait_release_id, wait_release_name, held_at, follow_action_id, auto_tries, wake_due_at, wake_kind, stopped_by_person, named_at, created_at, updated_at)
			VALUES (?, 105, 'h-line-105', ?, NULL, 1, 'bad commit', ?, '', '', NULL, '', NULL, NULL, 0, NULL, 'release', FALSE, NULL, ?, ?)`,
			nf.repoID, isRefusedWake.ID, t0, t0, t0)

		isExhausted := addIssueIn(e.p.ID, "Tries exhausted", "In Review", &nf.coder.UserID)
		addPR(nf.repoID, isExhausted.ID, 106, "main", "open", "h-line-106", "passed", t0)
		nf.addReview(isExhausted.ID, "h-line-106", "ok", t0)
		nf.addMergeWake(isExhausted.ID, 106, "h-line-106", "", "", nil, "release", maxMergeAutoTries, false, nil, "", "")

		isUnapproved := addIssueIn(e.p.ID, "Unapproved PR", "In Review", &nf.coder.UserID)
		addPR(nf.repoID, isUnapproved.ID, 107, "main", "open", "h-line-107", "passed", t0)

		isOtherTarget := addIssueIn(e.p.ID, "Other target branch", "In Review", &nf.coder.UserID)
		addPR(nf.repoID, isOtherTarget.ID, 108, "release-1", "open", "h-line-108", "passed", t0)
		nf.addReview(isOtherTarget.ID, "h-line-108", "ok", t0)

		// 2. Same with agents_merge = auto.
		autoProj := e.project("AutoLine", "ALIN")
		autoLead := e.runnerAgent(e.owner, "AutoLineLead")
		autoCoder := e.runnerAgent(e.owner, "AutoLineCoder")
		must(e.SetAgentSetup(ctx, e.owner, autoLead.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		must(e.SetAgentSetup(ctx, e.owner, autoCoder.UserID, AgentSetupInput{RunnerID: &nf.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true}))(t)
		autoLeadNode := must(e.CreateTeamNode(ctx, e.owner, autoProj.ID, TeamNodeInput{Role: "Lead", AgentID: autoLead.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, autoProj.ID, TeamNodeInput{Role: "Coder", AgentID: autoCoder.UserID, ParentID: &autoLeadNode.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, autoProj.ID, ProjectInput{
			AgentsRun:        ptr(true),
			AgentsRights:     ptr(rightsFull),
			AgentsMerge:      ptr(mergeAuto),
			AgentsFollow:     ptr(followNeeded),
			AgentsReviewerID: &autoLead.UserID,
			AgentsLeadWatch:  ptr(true),
		}))(t)
		autoRepo := addRepo("nova-works/auto-line")
		isAutoHold := addIssueIn(autoProj.ID, "Auto holder", "In Review", &autoCoder.UserID)
		addPR(autoRepo, isAutoHold.ID, 201, "main", "open", "h-auto-201", "passed", t0)
		addReviewBy(autoLead.UserID, isAutoHold.ID, "h-auto-201", "ok", t0)
		addAction("act-auto-201", autoRepo, autoProj.ID, isAutoHold.ID, 201, "main", "h-auto-201", "queued", "", t0, t0)
		isAutoWait := addIssueIn(autoProj.ID, "Auto waiter", "In Review", &autoCoder.UserID)
		addPR(autoRepo, isAutoWait.ID, 202, "main", "open", "h-auto-202", "passed", t0)
		addReviewBy(autoLead.UserID, isAutoWait.ID, "h-auto-202", "ok", t0)

		// 3. Line frees on merge, fall-out (conflict and red check), and 60-minute limit.
		mergeRepo := addRepo("nova-works/line-merge")
		isMergeHold := addIssueIn(e.p.ID, "Merge holder", "In Review", &nf.coder.UserID)
		addPR(mergeRepo, isMergeHold.ID, 301, "main", "open", "h-mrg-301-m", "passed", t0)
		nf.addReview(isMergeHold.ID, "h-mrg-301", "ok", t0)
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, old_value, new_value, created_at)
			VALUES (?, ?, ?, ?, 'system', 'issue.pull_followed', 'head', 'h-mrg-301', 'h-mrg-301-m', ?)`,
			store.NewID(), e.ws.ID, e.p.ID, isMergeHold.ID, t0)
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at)
			VALUES (?, ?, 301, 'h-mrg-301-m', ?, NULL, ?)`, isMergeHold.ID, mergeRepo, nf.coder.UserID, t0)
		addAction("act-mrg-301", mergeRepo, e.p.ID, isMergeHold.ID, 301, "main", "h-mrg-301", "done", "merged", t0, t0)
		isMergeWait := addIssueIn(e.p.ID, "Merge waiter", "In Review", &nf.coder.UserID)
		addPR(mergeRepo, isMergeWait.ID, 302, "main", "open", "h-mrg-302", "passed", t0)
		nf.addReview(isMergeWait.ID, "h-mrg-302", "ok", t0)

		falloutRepo := addRepo("nova-works/line-fallout")
		isFallHold := addIssueIn(e.p.ID, "Fallout holder", "In Review", &nf.coder.UserID)
		addPR(falloutRepo, isFallHold.ID, 401, "main", "open", "h-fall-401", "passed", t0)
		nf.addReview(isFallHold.ID, "h-fall-401", "ok", t0)
		addAction("act-fall-401", falloutRepo, e.p.ID, isFallHold.ID, 401, "main", "h-fall-401", "queued", "", t0, t0)
		isFallWait := addIssueIn(e.p.ID, "Fallout waiter", "In Review", &nf.coder.UserID)
		addPR(falloutRepo, isFallWait.ID, 402, "main", "open", "h-fall-402", "passed", t0)
		nf.addReview(isFallWait.ID, "h-fall-402", "ok", t0)

		redRepo := addRepo("nova-works/line-red")
		isRedHold := addIssueIn(e.p.ID, "Red holder", "In Review", &nf.coder.UserID)
		addPR(redRepo, isRedHold.ID, 451, "main", "open", "h-red-451", "passed", t0)
		nf.addReview(isRedHold.ID, "h-red-451", "ok", t0)
		addAction("act-red-451", redRepo, e.p.ID, isRedHold.ID, 451, "main", "h-red-451", "queued", "", t0, t0)
		isRedWait := addIssueIn(e.p.ID, "Red waiter", "In Review", &nf.coder.UserID)
		addPR(redRepo, isRedWait.ID, 452, "main", "open", "h-red-452", "passed", t0)
		nf.addReview(isRedWait.ID, "h-red-452", "ok", t0)

		timeoutRepo := addRepo("nova-works/line-timeout")
		isTimeoutHold := addIssueIn(e.p.ID, "Timeout holder", "In Review", &nf.coder.UserID)
		addPR(timeoutRepo, isTimeoutHold.ID, 501, "main", "open", "h-to-501", "passed", t0)
		nf.addReview(isTimeoutHold.ID, "h-to-501", "ok", t0)
		addAction("act-to-501", timeoutRepo, e.p.ID, isTimeoutHold.ID, 501, "main", "h-to-501", "queued", "", t0, t0)
		isTimeoutWait := addIssueIn(e.p.ID, "Timeout waiter", "In Review", &nf.coder.UserID)
		addPR(timeoutRepo, isTimeoutWait.ID, 502, "main", "open", "h-to-502", "passed", t0)
		nf.addReview(isTimeoutWait.ID, "h-to-502", "ok", t0)

		// 4. Holders on another target branch or in another repository must NOT cover PR2.
		otherBranchRepo := addRepo("nova-works/line-branch")
		isOtherBrHold := addIssueIn(e.p.ID, "Other branch holder", "In Review", &nf.coder.UserID)
		addPR(otherBranchRepo, isOtherBrHold.ID, 601, "release-1", "open", "h-br-601", "passed", t0)
		nf.addReview(isOtherBrHold.ID, "h-br-601", "ok", t0)
		addAction("act-br-601", otherBranchRepo, e.p.ID, isOtherBrHold.ID, 601, "release-1", "h-br-601", "queued", "", t0, t0)
		isOtherBrWait := addIssueIn(e.p.ID, "Main waiter on branch repo", "In Review", &nf.coder.UserID)
		addPR(otherBranchRepo, isOtherBrWait.ID, 602, "main", "open", "h-br-602", "passed", t0)
		nf.addReview(isOtherBrWait.ID, "h-br-602", "ok", t0)

		otherRepoA := addRepo("nova-works/line-other-a")
		otherRepoB := addRepo("nova-works/line-other-b")
		isOtherRepoHold := addIssueIn(e.p.ID, "Other repo holder", "In Review", &nf.coder.UserID)
		addPR(otherRepoA, isOtherRepoHold.ID, 701, "main", "open", "h-ra-701", "passed", t0)
		nf.addReview(isOtherRepoHold.ID, "h-ra-701", "ok", t0)
		addAction("act-ra-701", otherRepoA, e.p.ID, isOtherRepoHold.ID, 701, "main", "h-ra-701", "queued", "", t0, t0)
		isOtherRepoWait := addIssueIn(e.p.ID, "Other repo waiter", "In Review", &nf.coder.UserID)
		addPR(otherRepoB, isOtherRepoWait.ID, 702, "main", "open", "h-rb-702", "passed", t0)
		nf.addReview(isOtherRepoWait.ID, "h-rb-702", "ok", t0)

		// 5. Open find closes when the PR begins waiting in the line.
		closeRepo := addRepo("nova-works/line-close")
		isCloseWait := addIssueIn(e.p.ID, "Close on wait", "In Review", &nf.coder.UserID)
		addPR(closeRepo, isCloseWait.ID, 802, "main", "open", "h-cl-802", "passed", t0)
		nf.addReview(isCloseWait.ID, "h-cl-802", "ok", t0)

		findMap := func(at time.Time) map[string]NoNextEventFind {
			finds, err := FindNoNextEvents(ctx, e.DB, at)
			e.ok(err)
			m := make(map[string]NoNextEventFind, len(finds))
			for _, f := range finds {
				m[f.IssueID] = f
			}
			return m
		}

		// Sweep at +35m: waiting PRs have no find, no lead message, nothing in Needs you.
		at35 := base.Add(35 * time.Minute)
		nf.now = at35
		nf.poll("inst-net", nil, 4)
		e.ok(e.SweepLeadWatch(ctx, at35))

		coveredIDs := []struct {
			name string
			id   string
			key  string
		}{
			{"top_agent no wake", isWaitNoWake.ID, isWaitNoWake.Key},
			{"top_agent release wake", isWaitRelease.ID, isWaitRelease.Key},
			{"top_agent deferred action", isWaitDeferred.ID, isWaitDeferred.Key},
			{"auto waiter", isAutoWait.ID, isAutoWait.Key},
			{"merge waiter", isMergeWait.ID, isMergeWait.Key},
			{"fallout waiter", isFallWait.ID, isFallWait.Key},
			{"red waiter", isRedWait.ID, isRedWait.Key},
			{"timeout waiter", isTimeoutWait.ID, isTimeoutWait.Key},
		}
		isKeyChar := func(b byte) bool {
			return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '_' || b == '-'
		}
		containsIssueKey := func(msg, key string) bool {
			for start := 0; start < len(msg); {
				i := strings.Index(msg[start:], key)
				if i < 0 {
					return false
				}
				pos := start + i
				after := pos + len(key)
				leftOK := pos == 0 || !isKeyChar(msg[pos-1])
				rightOK := after == len(msg) || !isKeyChar(msg[after])
				if leftOK && rightOK {
					return true
				}
				start = pos + 1
			}
			return false
		}
		leadMsgs := strings.Join(nf.leadNoNextMessages(nf.lead.UserID), "\n")
		for _, c := range coveredIDs {
			if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ?`, c.id); n != 0 {
				t.Fatalf("expected 0 finds for %s (%s) while holder is active, got %d", c.name, c.key, n)
			}
			if containsIssueKey(leadMsgs, c.key) {
				t.Fatalf("expected %s (%s) omitted from lead message, got:\n%s", c.name, c.key, leadMsgs)
			}
			if _, shown := nf.needItemFor(c.id); shown {
				t.Fatalf("expected %s (%s) absent from Needs you", c.name, c.key)
			}
		}
		if autoMsgs := nf.leadNoNextMessages(autoLead.UserID); len(autoMsgs) != 0 {
			t.Fatalf("expected 0 lead messages for auto project while holder is active, got %v", autoMsgs)
		}

		// Negative cases, other-branch/other-repo holders, and close-repo (no holder yet) MUST be found.
		mustFind35 := []struct {
			name string
			id   string
		}{
			{"refused wake", isRefusedWake.ID},
			{"exhausted tries", isExhausted.ID},
			{"unapproved PR", isUnapproved.ID},
			{"other target branch", isOtherTarget.ID},
			{"holder on other branch", isOtherBrWait.ID},
			{"holder in other repo", isOtherRepoWait.ID},
			{"close on wait before holder", isCloseWait.ID},
		}
		for _, c := range mustFind35 {
			if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL`, c.id); n != 1 {
				t.Fatalf("expected open find at 35m for %s, got %d", c.name, n)
			}
		}

		// Scenario 5: PR1 starts holding closeRepo at +35m; PR2's open find closes immediately.
		isCloseHold := addIssueIn(e.p.ID, "Close holder", "In Review", &nf.coder.UserID)
		addPR(closeRepo, isCloseHold.ID, 801, "main", "open", "h-cl-801", "passed", at35.UnixMilli())
		nf.addReview(isCloseHold.ID, "h-cl-801", "ok", at35.UnixMilli())
		addAction("act-cl-801", closeRepo, e.p.ID, isCloseHold.ID, 801, "main", "h-cl-801", "queued", "", at35.UnixMilli(), at35.UnixMilli())
		e.ok(e.SweepLeadWatch(ctx, at35))
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NULL`, isCloseWait.ID); n != 0 {
			t.Fatalf("expected open find for %s closed once holder entered line, got %d open", isCloseWait.Key, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_no_next_events WHERE issue_id = ? AND resolved_at IS NOT NULL`, isCloseWait.ID); n != 1 {
			t.Fatalf("expected closed find row for %s, got %d", isCloseWait.Key, n)
		}

		// Scenario 3: at +40m, mergeRepo holder merges, falloutRepo holder conflicts, redRepo holder fails CI.
		// Still no find at +40m or +69m; found at +70m with since_at = t40.
		at40 := base.Add(40 * time.Minute)
		t40 := at40.UnixMilli()
		e.sql(`UPDATE git_changes SET state = 'merged', merged_at = ?, changed_at = ? WHERE repo_id = ? AND number = 301`, t40, t40, mergeRepo)
		e.sql(`UPDATE agent_pulls SET merged_by_rule = 'top_agent' WHERE repo_id = ? AND pr_number = 301`, mergeRepo)
		e.sql(`UPDATE runner_git_actions SET state = 'done', detail = 'conflict', updated_at = ? WHERE id = 'act-fall-401'`, t40)
		e.sql(`UPDATE git_changes SET build_state = 'failed', changed_at = ? WHERE repo_id = ? AND number = 451`, t40, redRepo)

		nf.now = at40
		nf.poll("inst-net", nil, 4)
		f40 := findMap(at40)
		for _, c := range []struct {
			name string
			id   string
		}{
			{"merge waiter at 40m", isMergeWait.ID},
			{"fallout waiter at 40m", isFallWait.ID},
			{"red waiter at 40m", isRedWait.ID},
		} {
			if _, ok := f40[c.id]; ok {
				t.Fatalf("expected no immediate find for %s, got %+v", c.name, f40[c.id])
			}
		}

		// At +59m, timeoutRepo holder still holds the line. At +60m, timeoutRepo hits the 60m limit.
		at59 := base.Add(59 * time.Minute)
		nf.now = at59
		nf.poll("inst-net", nil, 4)
		if f, ok := findMap(at59)[isTimeoutWait.ID]; ok {
			t.Fatalf("expected timeout waiter covered at 59m, got %+v", f)
		}
		at60 := base.Add(60 * time.Minute)
		nf.now = at60
		nf.poll("inst-net", nil, 4)
		if f, ok := findMap(at60)[isTimeoutWait.ID]; ok {
			t.Fatalf("expected timeout waiter waiting right after 60m limit, got %+v", f)
		}

		at69 := base.Add(69 * time.Minute)
		nf.now = at69
		nf.poll("inst-net", nil, 4)
		f69 := findMap(at69)
		for _, id := range []string{isMergeWait.ID, isFallWait.ID, isRedWait.ID, isTimeoutWait.ID} {
			if f, ok := f69[id]; ok {
				t.Fatalf("expected no find at 69m for %s, got %+v", id, f)
			}
		}

		at70 := base.Add(70 * time.Minute)
		nf.now = at70
		nf.poll("inst-net", nil, 4)
		f70 := findMap(at70)
		for _, c := range []struct {
			name string
			id   string
		}{
			{"merge waiter at 70m", isMergeWait.ID},
			{"fallout waiter at 70m", isFallWait.ID},
			{"red waiter at 70m", isRedWait.ID},
		} {
			got, ok := f70[c.id]
			if !ok {
				t.Fatalf("expected find for %s 30m after line freed", c.name)
			}
			if got.SinceAt != t40 {
				t.Fatalf("expected %s since_at=%d, got %d", c.name, t40, got.SinceAt)
			}
		}
		if f, ok := f70[isTimeoutWait.ID]; ok {
			t.Fatalf("expected timeout waiter still waiting at 70m, got %+v", f)
		}

		at89 := base.Add(89 * time.Minute)
		nf.now = at89
		nf.poll("inst-net", nil, 4)
		if f, ok := findMap(at89)[isTimeoutWait.ID]; ok {
			t.Fatalf("expected timeout waiter still waiting at 89m, got %+v", f)
		}
		at90 := base.Add(90 * time.Minute)
		nf.now = at90
		nf.poll("inst-net", nil, 4)
		gotTO, ok := findMap(at90)[isTimeoutWait.ID]
		if !ok {
			t.Fatal("expected timeout waiter found at 90m (30m after 60m slot limit)")
		}
		if gotTO.SinceAt != at60.UnixMilli() {
			t.Fatalf("expected timeout waiter since_at=%d, got %d", at60.UnixMilli(), gotTO.SinceAt)
		}
	})
}

func containsIssueKey(text, key string) bool {
	if key == "" {
		return false
	}
	isKeyChar := func(b byte) bool {
		return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '-'
	}
	for off := 0; off < len(text); {
		idx := strings.Index(text[off:], key)
		if idx < 0 {
			return false
		}
		start := off + idx
		end := start + len(key)
		leftOK := start == 0 || !isKeyChar(text[start-1])
		rightOK := end == len(text) || !isKeyChar(text[end])
		if leftOK && rightOK {
			return true
		}
		off = start + 1
	}
	return false
}

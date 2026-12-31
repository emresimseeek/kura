package service

import (
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestUsageJobKind(t *testing.T) {
	cases := []struct {
		name            string
		reason          string
		standalone      bool
		ignoresBlockers bool
		hasPRNumber     bool
		restarted       bool
		firstPREvent    string
		firstInputKind  string
		want            string
	}{
		{name: "assigned", reason: "assigned", want: usageKindBuild},
		{name: "found", reason: "found", want: usageKindBuild},
		{name: "review", reason: "review", ignoresBlockers: true, want: usageKindReview},
		{name: "review_changes", reason: "review_changes", ignoresBlockers: true, want: usageKindReviewChanges},
		{name: "conflict", reason: "conflict", ignoresBlockers: true, hasPRNumber: true, want: usageKindConflict},
		{name: "ci", reason: "ci", ignoresBlockers: true, hasPRNumber: true, want: usageKindCI},
		{name: "merge", reason: "merge", ignoresBlockers: true, hasPRNumber: true, want: usageKindMerge},
		{name: "agent_message", reason: "agent_message", want: usageKindMessages},
		{name: "message", reason: "message", want: usageKindMessages},
		{name: "answered", reason: "answered", want: usageKindMessages},
		{name: "mentioned", reason: "mentioned", want: usageKindMessages},
		{name: "comment", reason: "comment", want: usageKindMessages},
		{name: "pr_comment", reason: "pr_comment", ignoresBlockers: true, hasPRNumber: true, want: usageKindMessages},
		{name: "child_done", reason: "child_done", want: usageKindMessages},
		{name: "child_question", reason: "child_question", want: usageKindMessages},
		{name: "child_failed", reason: "child_failed", want: usageKindMessages},
		{name: "lead_waiting", reason: "lead_waiting", standalone: true, want: usageKindLeadWatch},
		{name: "lead_stuck", reason: "lead_stuck", standalone: true, want: usageKindLeadWatch},
		{name: "lead_team_idle", reason: "lead_team_idle", standalone: true, want: usageKindLeadWatch},
		{name: "talk message", reason: "message", standalone: true, want: usageKindMessages},
		{name: "talk answer", reason: "talk_answer", standalone: true, want: usageKindMessages},
		{name: "talk no answer", reason: "talk_no_answer", standalone: true, want: usageKindMessages},
		{name: "release_ready", reason: "release_ready", standalone: true, want: usageKindOther},
		{name: "release_tag", reason: "release_tag", standalone: true, want: usageKindOther},
		{name: "unknown_future", reason: "unknown_future", want: usageKindOther},
		// Rewritten issue reasons recover where stored and stay visibly other when unknown.
		{name: "limited ci event", reason: "limit", ignoresBlockers: true, hasPRNumber: true, firstPREvent: "ci", want: usageKindCI},
		{name: "resumed conflict event", reason: "resume", ignoresBlockers: true, hasPRNumber: true, firstPREvent: "conflict", want: usageKindConflict},
		{name: "retried pr_comment event", reason: "retry", ignoresBlockers: true, hasPRNumber: true, firstPREvent: "pr_comment", want: usageKindMessages},
		{name: "limited pr_comment input fallback", reason: "limit", ignoresBlockers: true, hasPRNumber: true, firstInputKind: "pr_comment", want: usageKindMessages},
		{name: "limited pr job without hint", reason: "limit", ignoresBlockers: true, hasPRNumber: true, want: usageKindOther},
		{name: "resumed review_changes", reason: "resume", ignoresBlockers: true, want: usageKindReviewChanges},
		{name: "resumed review_changes with carried input", reason: "resume", ignoresBlockers: true, firstInputKind: "review_changes", want: usageKindReviewChanges},
		{name: "limited follow-up ci without pr_number", reason: "limit", ignoresBlockers: true, firstInputKind: "ci", want: usageKindCI},
		{name: "resumed follow-up conflict without pr_number", reason: "resume", ignoresBlockers: true, firstInputKind: "conflict", want: usageKindConflict},
		{name: "limited follow-up pr_comment without pr_number", reason: "limit", ignoresBlockers: true, firstInputKind: "pr_comment", want: usageKindMessages},
		{name: "retried ci without pr_number or carried input", reason: "retry", ignoresBlockers: true, restarted: true, want: usageKindOther},
		{name: "limited retried ci without pr_number or carried input", reason: "limit", ignoresBlockers: true, restarted: true, want: usageKindOther},
		{name: "retried ci without pr_number with carried ci input", reason: "retry", ignoresBlockers: true, restarted: true, firstInputKind: "ci", want: usageKindCI},
		{name: "limited self_assigned", reason: "limit", firstInputKind: "self_assigned", want: usageKindBuild},
		{name: "resume unknown issue", reason: "resume", want: usageKindOther},
		{name: "limit unknown issue", reason: "limit", want: usageKindOther},
		{name: "retry unknown issue", reason: "retry", want: usageKindOther},
		{name: "retry unknown issue ignores later pr_comment input", reason: "retry", firstInputKind: "pr_comment", want: usageKindOther},
		// Rewritten talk reasons recover from the first agent_job_inputs row.
		{name: "limited lead_waiting talk", reason: "limit", standalone: true, firstInputKind: "lead_waiting", want: usageKindLeadWatch},
		{name: "resumed lead_stuck talk", reason: "resume", standalone: true, firstInputKind: "lead_stuck", want: usageKindLeadWatch},
		{name: "limited lead_team_idle talk", reason: "limit", standalone: true, firstInputKind: "lead_team_idle", want: usageKindLeadWatch},
		{name: "resumed lead_team_idle talk", reason: "resume", standalone: true, firstInputKind: "lead_team_idle", want: usageKindLeadWatch},
		{name: "resumed message talk", reason: "resume", standalone: true, firstInputKind: "message", want: usageKindMessages},
		{name: "limited talk_answer", reason: "limit", standalone: true, firstInputKind: "talk_answer", want: usageKindMessages},
		{name: "retried talk release_ready", reason: "retry", standalone: true, firstInputKind: "release_ready", want: usageKindOther},
		{name: "retried talk without input", reason: "retry", standalone: true, want: usageKindOther},
	}
	for _, tc := range cases {
		if got := usageJobKind(tc.reason, tc.standalone, tc.ignoresBlockers, tc.hasPRNumber, tc.restarted, tc.firstPREvent, tc.firstInputKind); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestProjectPullUsage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		base := time.Date(2026, 12, 29, 3, 0, 0, 0, time.UTC)
		since := base.UnixMilli()
		until := base.Add(26 * time.Hour).UnixMilli()
		e.clock = func() time.Time { return base.Add(26 * time.Hour) }

		lead := e.agent(e.owner, "LeadBot")
		worker := e.agent(e.owner, "WorkerBot")
		viewer := e.join("Mia", "viewer")

		// Seed a connected git account and repository.
		acctID := store.NewID()
		repoID := store.NewID()
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at) VALUES (?, ?, 'token', 1, 'acme', 'sec', ?, ?)`, acctID, e.ws.ID, since, since)
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, private, next_read_at, created_at) VALUES (?, ?, ?, 101, 'acme/app', 'main', FALSE, ?, ?)`, repoID, e.ws.ID, acctID, since, since)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled, enabled_at, created_at) VALUES (?, ?, ?, TRUE, ?, ?)`, store.NewID(), e.p.ID, repoID, since, since)

		insertPR := func(number int64, state string, mergedAt *int64) string {
			changeID := store.NewID()
			e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, merged_at, changed_at, created_at)
				VALUES (?, ?, ?, 'PR', 'https://github.com/acme/app/pull/1', 'bot', TRUE, FALSE, FALSE, 'feat', 'main', 'abc', ?, ?, ?, ?)`,
				changeID, repoID, number, state, mergedAt, since, since)
			return changeID
		}
		linkChange := func(changeID, issueID string, moves, removed bool) {
			e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at) VALUES (?, ?, 'hand', ?, ?, ?)`,
				changeID, issueID, moves, removed, since)
		}
		insertAgentPull := func(number int64, issueID string) {
			e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, opened_by_kura, created_at) VALUES (?, ?, ?, 'feat', TRUE, ?)`,
				repoID, number, issueID, since)
		}
		ensureTalk := func(agentID string) string {
			tid := store.NewID()
			var existing string
			err := e.DB.Q().Get(ctx, &existing, `SELECT id FROM project_talks WHERE project_id = ? AND agent_id = ?`, e.p.ID, agentID)
			if store.NotFound(err) {
				e.sql(`INSERT INTO project_talks (id, project_id, agent_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, tid, e.p.ID, agentID, since, since)
				return tid
			}
			e.ok(err)
			return existing
		}
		insertJob := func(agentID string, issueID *string, talkID *string, prNum *int64, reason string, startedAt int64, entries ...struct {
			attempt int64
			line    UsageLine
		}) string {
			jobID := store.NewID()
			var rID *string
			if prNum != nil {
				rID = &repoID
			}
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, talk_id, project_id, program, reason, state, attempt, repo_id, pr_number, created_at, started_at, ended_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, 'done', 1, ?, ?, ?, ?, ?)`,
				jobID, agentID, issueID, talkID, e.p.ID, reason, rID, prNum, startedAt, startedAt, startedAt+1000)
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				for _, r := range entries {
					if _, err := saveAgentJobUsage(ctx, q, jobID, r.attempt, []UsageLine{r.line}, startedAt+500); err != nil {
						return err
					}
				}
				return nil
			}))
			return jobID
		}
		entry := func(attempt int64, line UsageLine) struct {
			attempt int64
			line    UsageLine
		} {
			return struct {
				attempt int64
				line    UsageLine
			}{attempt, line}
		}
		tok := func(model string, in, cw, cr, out int64) UsageLine {
			return UsageLine{Model: model, Tokens: Tokens{Input: in, CacheWrite: cw, CacheRead: cr, Output: out}}
		}

		// Issue 1: PR #10 merged in period; also linked to issue 2 (same PR counted once!).
		// Build started BEFORE since (even before 2.5.4) so older_jobs increments.
		is1 := e.issue("Feature one", IssueInput{})
		is2 := e.issue("Feature one follow-on", IssueInput{})
		pr10Merged := base.Add(4 * time.Hour).UnixMilli()
		pr10 := insertPR(10, "merged", &pr10Merged)
		insertAgentPull(10, is1.ID)
		linkChange(pr10, is2.ID, true, false)

		pre254 := time.Date(2026, 12, 27, 22, 0, 0, 0, time.UTC).UnixMilli()
		insertJob(worker.UserID, &is1.ID, nil, nil, "assigned", pre254,
			entry(1, tok("helium", 1000, 100, 5000, 200)),
			entry(1, helped(tok("helium", 100, 20, 300, 50))),
		)
		insertJob(lead.UserID, &is1.ID, nil, nil, "review", base.Add(1*time.Hour).UnixMilli(),
			entry(1, tok("opus", 200, 400, 2000, 150)))
		insertJob(worker.UserID, &is1.ID, nil, nil, "review_changes", base.Add(2*time.Hour).UnixMilli(),
			entry(1, tok("helium", 300, 30, 1000, 80)))
		pr10Num := int64(10)
		insertJob(worker.UserID, &is1.ID, nil, &pr10Num, "conflict", base.Add(2*time.Hour+10*time.Minute).UnixMilli(),
			entry(1, tok("helium", 150, 10, 400, 40)))
		insertJob(worker.UserID, &is2.ID, nil, &pr10Num, "ci", base.Add(2*time.Hour+20*time.Minute).UnixMilli(),
			entry(1, tok("helium", 250, 20, 600, 60)))
		insertJob(lead.UserID, &is1.ID, nil, &pr10Num, "merge", base.Add(3*time.Hour).UnixMilli(),
			entry(1, tok("opus", 50, 100, 800, 30)))
		insertJob(lead.UserID, &is1.ID, nil, nil, "agent_message", base.Add(3*time.Hour+10*time.Minute).UnixMilli(),
			entry(1, tok("opus", 40, 80, 500, 20)))

		// Issue 3: earlier PR #8 merged before period, PR #12 merged in period (whole-second merged_at!).
		is3 := e.issue("Two PRs", IssueInput{})
		pr8Merged := base.Add(-12 * time.Hour).UnixMilli()
		pr8 := insertPR(8, "merged", &pr8Merged)
		linkChange(pr8, is3.ID, true, false)
		pr12Merged := base.Add(10 * time.Hour).Truncate(time.Second).UnixMilli()
		pr12 := insertPR(12, "merged", &pr12Merged)
		linkChange(pr12, is3.ID, true, false)
		// Job for PR #8 must NOT be attributed to PR #12.
		insertJob(worker.UserID, &is3.ID, nil, nil, "assigned", base.Add(-14*time.Hour).UnixMilli(),
			entry(1, tok("helium", 9999, 0, 0, 9999)))
		// Job started inside PR #12's final second (ms > whole-second merged_at) MUST match PR #12.
		insertJob(lead.UserID, &is3.ID, nil, nil, "review", pr12Merged+500,
			entry(1, tok("opus", 100, 200, 1000, 70)))
		// Job started well after PR #12 merged belongs to other_issues, NOT PR #12.
		insertJob(worker.UserID, &is3.ID, nil, nil, "assigned", base.Add(15*time.Hour).UnixMilli(),
			entry(1, tok("helium", 400, 0, 0, 50)))

		// Human-only merged PR #13 (no runner jobs) must NOT dilute merged_pulls.
		isHuman := e.issue("Human change", IssueInput{})
		pr13Merged := base.Add(6 * time.Hour).UnixMilli()
		pr13 := insertPR(13, "merged", &pr13Merged)
		linkChange(pr13, isHuman.ID, true, false)

		// Non-moving reference and removed link must NOT count PR #14.
		isRef := e.issue("Mentioned only", IssueInput{})
		pr14Merged := base.Add(7 * time.Hour).UnixMilli()
		pr14 := insertPR(14, "merged", &pr14Merged)
		linkChange(pr14, isRef.ID, false, false)
		linkChange(pr14, isHuman.ID, true, true)
		insertJob(worker.UserID, &isRef.ID, nil, nil, "assigned", base.Add(5*time.Hour).UnixMilli(),
			entry(1, tok("helium", 77, 0, 0, 11)))

		// Open issue job in period -> other_issues (not pulls, not standalone).
		isOpen := e.issue("Still open", IssueInput{})
		insertJob(worker.UserID, &isOpen.ID, nil, nil, "assigned", base.Add(8*time.Hour).UnixMilli(),
			entry(1, tok("helium", 500, 50, 1000, 100)))

		// Standalone talk jobs (lead chat + lead watch) -> standalone (never divided by merged_pulls).
		leadTalk := ensureTalk(lead.UserID)
		insertJob(lead.UserID, nil, &leadTalk, nil, "lead_waiting", base.Add(5*time.Hour).UnixMilli(),
			entry(1, tok("opus", 120, 300, 1500, 90)))
		insertJob(lead.UserID, nil, &leadTalk, nil, "message", base.Add(6*time.Hour).UnixMilli(),
			entry(1, tok("opus", 80, 150, 900, 60)))
		insertJob(lead.UserID, nil, &leadTalk, nil, "release_ready", base.Add(7*time.Hour).UnixMilli(),
			entry(1, tok("opus", 10, 20, 100, 5)))
		// Talk job outside period excluded.
		insertJob(lead.UserID, nil, &leadTalk, nil, "message", base.Add(-2*time.Hour).UnixMilli(),
			entry(1, tok("opus", 7777, 0, 0, 7777)))

		// Owner sees everything (2 merged PRs: #10 and #12).
		r := must(e.ProjectPullUsage(ctx, e.owner, e.p.ID, PullUsageQuery{Since: since, Until: until}))(t)
		if r.MergedPulls != 2 || r.OlderJobs != 1 || r.ValidFrom != usageValidFromDate || r.ValidFromVersion != usageValidFromVersion {
			t.Fatalf("header = %+v", r)
		}
		if len(r.Pulls) != 2 || r.Pulls[0].Model != "helium" || r.Pulls[1].Model != "opus" {
			t.Fatalf("pulls models = %+v, want [helium, opus]", r.Pulls)
		}
		helium := r.Pulls[0]
		if helium.Jobs != 4 || helium.Input != 1800 || helium.CacheWrite != 180 || helium.CacheRead != 7300 || helium.Output != 430 {
			t.Errorf("helium totals = %+v", helium)
		}
		if helium.PerPull == nil || helium.PerPull.Jobs != 2 || helium.PerPull.Input != 900 || helium.PerPull.Output != 215 {
			t.Errorf("helium per_pull = %+v", helium.PerPull)
		}
		if len(helium.Kinds) != 4 || helium.Kinds[0].Kind != usageKindBuild || helium.Kinds[1].Kind != usageKindReviewChanges ||
			helium.Kinds[2].Kind != usageKindConflict || helium.Kinds[3].Kind != usageKindCI {
			t.Errorf("helium kinds = %+v", helium.Kinds)
		}
		opus := r.Pulls[1]
		if opus.Jobs != 4 || opus.Input != 390 || opus.CacheWrite != 780 || opus.CacheRead != 4300 || opus.Output != 270 {
			t.Errorf("opus totals = %+v", opus)
		}
		if len(opus.Kinds) != 3 || opus.Kinds[0].Kind != usageKindReview || opus.Kinds[0].Jobs != 2 ||
			opus.Kinds[1].Kind != usageKindMerge || opus.Kinds[2].Kind != usageKindMessages {
			t.Errorf("opus kinds = %+v", opus.Kinds)
		}
		if opus.Kinds[0].PerPull == nil || opus.Kinds[0].PerPull.Jobs != 1 || opus.Kinds[0].PerPull.CacheWrite != 300 {
			t.Errorf("opus review per_pull = %+v", opus.Kinds[0].PerPull)
		}

		// Standalone has lead_watch, messages, and other (release_ready), never divided by merged_pulls.
		if len(r.Standalone) != 1 || r.Standalone[0].Model != "opus" || r.Standalone[0].Jobs != 3 || r.Standalone[0].PerPull != nil {
			t.Fatalf("standalone = %+v", r.Standalone)
		}
		if len(r.Standalone[0].Kinds) != 3 || r.Standalone[0].Kinds[0].Kind != usageKindMessages ||
			r.Standalone[0].Kinds[1].Kind != usageKindLeadWatch || r.Standalone[0].Kinds[2].Kind != usageKindOther {
			t.Errorf("standalone kinds = %+v", r.Standalone[0].Kinds)
		}

		// OtherIssues holds open issue, non-moving ref issue, and post-merge job on is3.
		if len(r.OtherIssues) != 1 || r.OtherIssues[0].Model != "helium" || r.OtherIssues[0].Jobs != 3 || r.OtherIssues[0].Input != 977 {
			t.Errorf("other_issues = %+v", r.OtherIssues)
		}

		// Viewer sees NO talk tokens; LeadBot sees its own talk tokens; WorkerBot sees NO lead talk tokens.
		viewerRep := must(e.ProjectPullUsage(ctx, viewer, e.p.ID, PullUsageQuery{Since: since, Until: until}))(t)
		if len(viewerRep.Standalone) != 0 {
			t.Errorf("viewer saw standalone talk tokens: %+v", viewerRep.Standalone)
		}
		leadRep := must(e.ProjectPullUsage(ctx, lead, e.p.ID, PullUsageQuery{Since: since, Until: until}))(t)
		if len(leadRep.Standalone) != 1 || leadRep.Standalone[0].Jobs != 3 {
			t.Errorf("lead did not see own standalone talk tokens: %+v", leadRep.Standalone)
		}
		workerRep := must(e.ProjectPullUsage(ctx, worker, e.p.ID, PullUsageQuery{Since: since, Until: until}))(t)
		if len(workerRep.Standalone) != 0 {
			t.Errorf("worker saw lead talk tokens: %+v", workerRep.Standalone)
		}

		// Invalid query ranges and access checks.
		for name, q := range map[string]PullUsageQuery{
			"negative since": {Since: -1, Until: until},
			"negative until": {Since: since, Until: -1},
			"since >= until": {Since: until, Until: since},
			"too wide":       {Since: since, Until: base.Add(367 * 24 * time.Hour).UnixMilli()},
		} {
			if _, err := e.ProjectPullUsage(ctx, e.owner, e.p.ID, q); codeOf(err) != "invalid" {
				t.Errorf("%s: got %v, want invalid", name, err)
			}
		}
		secret := e.project("Secret", "SEC")
		must(e.UpdateProject(ctx, e.owner, secret.ID, ProjectInput{Visibility: ptr("private")}))(t)
		e.refused(skip(e.ProjectPullUsage(ctx, viewer, secret.ID, PullUsageQuery{})), "not_found")

		confined := e.owner
		confined.JobID = "j-out"
		confined.JobOutside = true
		e.refused(skip(e.ProjectPullUsage(ctx, confined, e.p.ID, PullUsageQuery{})), "outside_scope")
	})
}

func TestProjectPullUsageRecoveredAndResumed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
		since := base.UnixMilli()
		until := base.Add(24 * time.Hour).UnixMilli()
		e.clock = func() time.Time { return base.Add(24 * time.Hour) }

		lead := e.agent(e.owner, "LeadBot")
		worker := e.agent(e.owner, "WorkerBot")

		acctID := store.NewID()
		repoID := store.NewID()
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state_at, created_at) VALUES (?, ?, 'token', 1, 'acme', 'sec', ?, ?)`, acctID, e.ws.ID, since, since)
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, private, next_read_at, created_at) VALUES (?, ?, ?, 102, 'acme/app', 'main', FALSE, ?, ?)`, repoID, e.ws.ID, acctID, since, since)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled, enabled_at, created_at) VALUES (?, ?, ?, TRUE, ?, ?)`, store.NewID(), e.p.ID, repoID, since, since)

		is1 := e.issue("Recovered kinds", IssueInput{})
		prMerged := base.Add(3 * time.Hour).UnixMilli()
		prChangeID := store.NewID()
		prNum := int64(21)
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, merged_at, changed_at, created_at)
			VALUES (?, ?, ?, 'PR 21', 'https://github.com/acme/app/pull/21', 'bot', TRUE, FALSE, FALSE, 'feat', 'main', 'abc', 'merged', ?, ?, ?)`,
			prChangeID, repoID, prNum, prMerged, since, since)
		e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, opened_by_kura, created_at) VALUES (?, ?, ?, 'feat', TRUE, ?)`,
			repoID, prNum, is1.ID, since)

		insertJob := func(agentID string, issueID, talkID *string, prNumber *int64, reason string, ignoresBlockers bool, firstStartedAt *int64, startedAt int64, model string, input int64) string {
			jobID := store.NewID()
			var rID *string
			if prNumber != nil {
				rID = &repoID
			}
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, talk_id, project_id, program, reason, ignores_blockers, state, attempt, repo_id, pr_number, created_at, first_started_at, started_at, ended_at)
				VALUES (?, ?, ?, ?, ?, 'codex', ?, ?, 'done', 1, ?, ?, ?, ?, ?, ?)`,
				jobID, agentID, issueID, talkID, e.p.ID, reason, ignoresBlockers, rID, prNumber, startedAt, firstStartedAt, startedAt, startedAt+1000)
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				_, err := saveAgentJobUsage(ctx, q, jobID, 1, []UsageLine{{Model: model, Tokens: Tokens{Input: input}}}, startedAt+500)
				return err
			}))
			return jobID
		}
		insertEvent := func(issueID string, prNumber int64, headSHA, kind, key, jobID string, at int64) {
			e.sql(`INSERT INTO agent_pr_events (issue_id, repo_id, pr_number, head_sha, kind, event_key, job_id, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, issueID, repoID, prNumber, headSHA, kind, key, jobID, at)
		}
		insertInput := func(jobID, kind string, at int64) {
			e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES (?, ?, ?, '', ?)`,
				store.NewID(), jobID, kind, at)
		}

		// 1. Limited CI job (ignores_blockers + pr_number + earliest event 'ci', followed by later 'pr_comment').
		ciJob := insertJob(worker.UserID, &is1.ID, nil, &prNum, "limit", true, nil, base.Add(1*time.Hour).UnixMilli(), "helium", 100)
		insertEvent(is1.ID, prNum, "sha1", "ci", "suite-1", ciJob, base.Add(1*time.Hour).UnixMilli())
		insertEvent(is1.ID, prNum, "", "pr_comment", "c-late", ciJob, base.Add(1*time.Hour+5*time.Minute).UnixMilli())
		insertInput(ciJob, "pr_comment", base.Add(1*time.Hour+5*time.Minute).UnixMilli())

		// 2. Resumed conflict job (ignores_blockers + pr_number + event 'conflict').
		confJob := insertJob(worker.UserID, &is1.ID, nil, &prNum, "resume", true, nil, base.Add(1*time.Hour+10*time.Minute).UnixMilli(), "helium", 200)
		insertEvent(is1.ID, prNum, "sha2", "conflict", "c1", confJob, base.Add(1*time.Hour+10*time.Minute).UnixMilli())

		// 3. Limited review_changes job (ignores_blockers, no pr_number). Later pr_comment event/input must not hijack it.
		rcJob := insertJob(worker.UserID, &is1.ID, nil, nil, "limit", true, nil, base.Add(1*time.Hour+20*time.Minute).UnixMilli(), "helium", 300)
		insertEvent(is1.ID, prNum, "", "pr_comment", "c-on-rc", rcJob, base.Add(1*time.Hour+25*time.Minute).UnixMilli())
		insertInput(rcJob, "pr_comment", base.Add(1*time.Hour+25*time.Minute).UnixMilli())

		// 4. Resumed pr_comment job (ignores_blockers + pr_number + event/input 'pr_comment').
		prcJob := insertJob(worker.UserID, &is1.ID, nil, &prNum, "resume", true, nil, base.Add(1*time.Hour+30*time.Minute).UnixMilli(), "helium", 400)
		insertEvent(is1.ID, prNum, "", "pr_comment", "c-own", prcJob, base.Add(1*time.Hour+30*time.Minute).UnixMilli())
		insertInput(prcJob, "pr_comment", base.Add(1*time.Hour+30*time.Minute).UnixMilli())

		// 5. Retried unknown issue job (ignores_blockers=false, no pr_number). Later CI event must not hijack it; goes to other, not build.
		retryJob := insertJob(worker.UserID, &is1.ID, nil, nil, "retry", false, nil, base.Add(1*time.Hour+40*time.Minute).UnixMilli(), "helium", 500)
		insertEvent(is1.ID, prNum, "sha3", "ci", "suite-on-retry", retryJob, base.Add(1*time.Hour+45*time.Minute).UnixMilli())

		// 6. Limited self_assigned job recovers as build via first input.
		selfJob := insertJob(worker.UserID, &is1.ID, nil, nil, "limit", false, nil, base.Add(1*time.Hour+50*time.Minute).UnixMilli(), "helium", 600)
		insertInput(selfJob, inputKindSelfAssigned, base.Add(1*time.Hour+50*time.Minute).UnixMilli())

		// 6b. Retried ci jobs without pr_number (and no carried input) keep restarted_at even after a
		// later limit and must count as other, not review_changes.
		retryCIAt := base.Add(1*time.Hour + 52*time.Minute).UnixMilli()
		retryCIJob := insertJob(worker.UserID, &is1.ID, nil, nil, "retry", true, nil, retryCIAt, "helium", 110)
		e.sql(`UPDATE agent_jobs SET restarted_at = ? WHERE id = ?`, retryCIAt, retryCIJob)
		limitRetryCIAt := base.Add(1*time.Hour + 54*time.Minute).UnixMilli()
		limitRetryCIJob := insertJob(worker.UserID, &is1.ID, nil, nil, "limit", true, nil, limitRetryCIAt, "helium", 120)
		e.sql(`UPDATE agent_jobs SET restarted_at = ? WHERE id = ?`, limitRetryCIAt, limitRetryCIJob)

		// 6c. Follow-up ci and conflict jobs without pr_number recover from carried inputs
		// (created_at <= job.created_at) in followUpJobWith order, ignoring later inputs.
		fuCIAt := base.Add(1*time.Hour + 56*time.Minute).UnixMilli()
		fuCIJob := insertJob(worker.UserID, &is1.ID, nil, nil, "limit", true, nil, fuCIAt, "helium", 130)
		insertInput(fuCIJob, "ci", fuCIAt)
		insertInput(fuCIJob, "pr_comment", fuCIAt+5*time.Minute.Milliseconds())
		fuConfAt := base.Add(1*time.Hour + 58*time.Minute).UnixMilli()
		fuConfJob := insertJob(worker.UserID, &is1.ID, nil, nil, "resume", true, nil, fuConfAt, "helium", 140)
		insertInput(fuConfJob, "ci", fuConfAt-10*time.Second.Milliseconds())
		insertInput(fuConfJob, "conflict", fuConfAt-5*time.Second.Milliseconds())
		insertInput(fuConfJob, "pr_comment", fuConfAt+5*time.Minute.Milliseconds())

		// 7. Review job started before the merge, interrupted and resumed after the merge (first_started_at < merged_at < started_at).
		is2 := e.issue("Resumed after merge", IssueInput{})
		pr2Merged := base.Add(4 * time.Hour).UnixMilli()
		pr2ChangeID := store.NewID()
		e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, merged_at, changed_at, created_at)
			VALUES (?, ?, 22, 'PR 22', 'https://github.com/acme/app/pull/22', 'bot', TRUE, FALSE, FALSE, 'feat2', 'main', 'def', 'merged', ?, ?, ?)`,
			pr2ChangeID, repoID, pr2Merged, since, since)
		e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at) VALUES (?, ?, 'hand', TRUE, FALSE, ?)`,
			pr2ChangeID, is2.ID, since)
		beforeMerge := base.Add(3 * time.Hour).UnixMilli()
		afterMerge := base.Add(5 * time.Hour).UnixMilli()
		insertJob(lead.UserID, &is2.ID, nil, nil, "review", true, &beforeMerge, afterMerge, "opus", 700)

		// 8. Standalone talk jobs: limited lead_waiting, resumed lead_stuck, retried unknown, and a talk job resumed past until & from before 2.5.4.
		leadTalk := store.NewID()
		e.sql(`INSERT INTO project_talks (id, project_id, agent_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, leadTalk, e.p.ID, lead.UserID, since, since)
		lwJob := insertJob(lead.UserID, nil, &leadTalk, nil, "limit", false, nil, base.Add(2*time.Hour).UnixMilli(), "opus", 50)
		insertInput(lwJob, "lead_waiting", base.Add(2*time.Hour).UnixMilli())
		insertInput(lwJob, "message", base.Add(2*time.Hour+5*time.Minute).UnixMilli())
		lsJob := insertJob(lead.UserID, nil, &leadTalk, nil, "resume", false, nil, base.Add(2*time.Hour+10*time.Minute).UnixMilli(), "opus", 60)
		insertInput(lsJob, "lead_stuck", base.Add(2*time.Hour+10*time.Minute).UnixMilli())
		insertJob(lead.UserID, nil, &leadTalk, nil, "lead_team_idle", false, nil, base.Add(2*time.Hour+12*time.Minute).UnixMilli(), "opus", 10)
		ltiLim := insertJob(lead.UserID, nil, &leadTalk, nil, "limit", false, nil, base.Add(2*time.Hour+14*time.Minute).UnixMilli(), "opus", 20)
		insertInput(ltiLim, "lead_team_idle", base.Add(2*time.Hour+14*time.Minute).UnixMilli())
		ltiRes := insertJob(lead.UserID, nil, &leadTalk, nil, "resume", false, nil, base.Add(2*time.Hour+16*time.Minute).UnixMilli(), "opus", 30)
		insertInput(ltiRes, "lead_team_idle", base.Add(2*time.Hour+16*time.Minute).UnixMilli())
		insertJob(lead.UserID, nil, &leadTalk, nil, "retry", false, nil, base.Add(2*time.Hour+20*time.Minute).UnixMilli(), "opus", 70)
		// Started inside period, resumed after until -> still in standalone.
		inPeriodFirst := base.Add(22 * time.Hour).UnixMilli()
		afterUntil := base.Add(26 * time.Hour).UnixMilli()
		msgJob := insertJob(lead.UserID, nil, &leadTalk, nil, "resume", false, &inPeriodFirst, afterUntil, "opus", 80)
		insertInput(msgJob, "message", inPeriodFirst)
		// Started before 2.5.4 (2026-12-28) on is1, resumed after -> counted in older_jobs.
		pre254 := time.Date(2026, 12, 27, 23, 0, 0, 0, time.UTC).UnixMilli()
		insertJob(lead.UserID, &is1.ID, nil, nil, "review", true, &pre254, base.Add(2*time.Hour).UnixMilli(), "opus", 90)

		r := must(e.ProjectPullUsage(ctx, e.owner, e.p.ID, PullUsageQuery{Since: since, Until: until}))(t)
		if r.MergedPulls != 2 {
			t.Fatalf("merged_pulls = %d, want 2 (resumed review must keep PR 22)", r.MergedPulls)
		}
		if r.OlderJobs != 1 {
			t.Errorf("older_jobs = %d, want 1 (first_started_at before 2026-12-28)", r.OlderJobs)
		}
		if len(r.OtherIssues) != 0 {
			t.Errorf("other_issues = %+v, want empty (resumed review must not move to other_issues)", r.OtherIssues)
		}

		kindInputs := func(models []PullUsageModel, modelName string) map[string]int64 {
			out := map[string]int64{}
			for _, m := range models {
				if m.Model != modelName {
					continue
				}
				for _, k := range m.Kinds {
					out[k.Kind] = k.Input
				}
			}
			return out
		}

		wantHelium := map[string]int64{
			usageKindBuild:         600,
			usageKindReviewChanges: 300,
			usageKindConflict:      340,
			usageKindCI:            230,
			usageKindMessages:      400,
			usageKindOther:         730,
		}
		gotHelium := kindInputs(r.Pulls, "helium")
		for k, w := range wantHelium {
			if gotHelium[k] != w {
				t.Errorf("helium[%s] = %d, want %d (all=%v)", k, gotHelium[k], w, gotHelium)
			}
		}

		gotOpusPulls := kindInputs(r.Pulls, "opus")
		if gotOpusPulls[usageKindReview] != 790 {
			t.Errorf("opus pulls review = %d, want 790 (all=%v)", gotOpusPulls[usageKindReview], gotOpusPulls)
		}

		wantStandalone := map[string]int64{
			usageKindLeadWatch: 170,
			usageKindMessages:  80,
			usageKindOther:     70,
		}
		gotStandalone := kindInputs(r.Standalone, "opus")
		for k, w := range wantStandalone {
			if gotStandalone[k] != w {
				t.Errorf("standalone opus[%s] = %d, want %d (all=%v)", k, gotStandalone[k], w, gotStandalone)
			}
		}
	})
}

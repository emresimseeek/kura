package service

import (
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestUsageJobKind(t *testing.T) {
	cases := []struct {
		reason     string
		standalone bool
		want       string
	}{
		{"assigned", false, usageKindBuild},
		{"found", false, usageKindBuild},
		{"resume", false, usageKindBuild},
		{"limit", false, usageKindBuild},
		{"retry", false, usageKindBuild},
		{"review", false, usageKindReview},
		{"review_changes", false, usageKindReviewChanges},
		{"conflict", false, usageKindConflict},
		{"ci", false, usageKindCI},
		{"merge", false, usageKindMerge},
		{"agent_message", false, usageKindMessages},
		{"message", false, usageKindMessages},
		{"answered", false, usageKindMessages},
		{"mentioned", false, usageKindMessages},
		{"comment", false, usageKindMessages},
		{"pr_comment", false, usageKindMessages},
		{"child_done", false, usageKindMessages},
		{"child_question", false, usageKindMessages},
		{"child_failed", false, usageKindMessages},
		{"lead_waiting", true, usageKindLeadWatch},
		{"lead_stuck", true, usageKindLeadWatch},
		{"message", true, usageKindMessages},
		{"resume", true, usageKindMessages},
		{"limit", true, usageKindMessages},
		{"retry", true, usageKindMessages},
		{"talk_answer", true, usageKindMessages},
		{"talk_no_answer", true, usageKindMessages},
		{"release_ready", true, usageKindOther},
		{"release_tag", true, usageKindOther},
		{"unknown_future", false, usageKindOther},
	}
	for _, tc := range cases {
		if got := usageJobKind(tc.reason, tc.standalone); got != tc.want {
			t.Errorf("usageJobKind(%q, %v) = %q, want %q", tc.reason, tc.standalone, got, tc.want)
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

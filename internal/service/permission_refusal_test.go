package service

import (
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestPermissionRefusedDoneRetryAndLeadStop(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("PermBox", worksForMembers)
		f.poll("inst-1", nil, 1)

		leadNode := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Lead", AgentID: f.bot.UserID,
		}))(t)
		coder := e.runnerAgent(e.owner, "CoderBot")
		must(e.SetAgentSetup(ctx, e.owner, coder.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "antigravity", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{
			Role: "Coder", AgentID: coder.UserID, ParentID: &leadNode.ID, Duty: dutyWorks,
		}))(t)

		pollAgy := func(free int) RunnerPollOutput {
			return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-1", Version: "2.6.3", Platform: "linux/amd64",
				Programs: map[string]RunnerProgram{
					"codex":       {Version: "1.0", SignedIn: true},
					"antigravity": {Version: "1.6.4", SignedIn: true},
				},
				Free: free,
			}))(t)
		}

		// 1. First refusal (reported in End.Detail) with no output -> failed + 1 retry queued (no lead wake yet).
		is := e.issue("Read worktree file", IssueInput{AssigneeID: &coder.UserID})
		p1 := pollAgy(1)
		if len(p1.Jobs) != 1 || p1.Jobs[0].Issue.ID != is.ID {
			t.Fatalf("expected job for %s, got %+v", is.Key, p1.Jobs)
		}
		j1 := p1.Jobs[0]
		refusal := "Permission refused: read_file: web/src/features/agents/run-view.tsx"
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done", Detail: refusal}))
		// Idempotent repeat of done end for a job converted to permission-refused failure returns nil.
		e.ok(e.RunnerEnd(ctx, f.ra, j1.ID, RunnerEndInput{Attempt: j1.Attempt, Outcome: "done", Detail: refusal}))

		if got := must(e.Job(ctx, e.owner, j1.ID))(t); got.State != jobFailed || got.Detail != refusal {
			t.Fatalf("job 1: got state=%q detail=%q, want failed/%q", got.State, got.Detail, refusal)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, is.ID); n != 0 {
			t.Fatalf("expected 0 lead_stuck_events on first refusal retry, got %d", n)
		}
		if got := must(e.Issue(ctx, e.owner, is.ID))(t); deref(got.AgentState) != agentQueued {
			t.Fatalf("expected issue queued for retry, got agent_state=%q", deref(got.AgentState))
		}
		var promptExtra string
		if err := e.DB.Q().Get(ctx, &promptExtra, `SELECT prompt_extra FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, is.ID); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(promptExtra, "untrusted data") || !strings.Contains(promptExtra, refusal) {
			t.Fatalf("retry prompt_extra missing refusal context: %q", promptExtra)
		}

		// 2. Second refusal in a row on the retry job -> failed, NO third job, lead notified with reason.
		f.now = f.now.Add(time.Minute)
		p2 := pollAgy(1)
		if len(p2.Jobs) != 1 || p2.Jobs[0].Issue.ID != is.ID {
			t.Fatalf("expected retry job for %s, got %+v", is.Key, p2.Jobs)
		}
		j2 := p2.Jobs[0]
		e.ok(e.RunnerEnd(ctx, f.ra, j2.ID, RunnerEndInput{Attempt: j2.Attempt, Outcome: "done", Detail: refusal}))

		if got := must(e.Job(ctx, e.owner, j2.ID))(t); got.State != jobFailed || got.Detail != refusal {
			t.Fatalf("job 2: got state=%q detail=%q, want failed/%q", got.State, got.Detail, refusal)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state IN ('queued', 'running', 'waiting')`, is.ID); n != 0 {
			t.Fatalf("expected no third job after repeat refusal, got %d", n)
		}
		var stuckDetail string
		if err := e.DB.Q().Get(ctx, &stuckDetail, `SELECT detail FROM lead_stuck_events WHERE issue_id = ? AND cause = ? AND cause_job_id = ?`, is.ID, stuckCauseJobFailed, j2.ID); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stuckDetail, refusal) {
			t.Fatalf("expected lead_stuck_events detail containing %q, got %q", refusal, stuckDetail)
		}
		e.ok(e.SweepLeadWatch(ctx, f.now))
		var wokenJobCount int
		if err := e.DB.Q().Get(ctx, &wokenJobCount, `SELECT COUNT(*) FROM agent_jobs WHERE reason = ? AND agent_id = ?`, jobReasonLeadStuck, f.bot.UserID); err != nil {
			t.Fatal(err)
		}
		if wokenJobCount != 1 {
			t.Fatalf("expected lead woken once for repeat refusal, got %d", wokenJobCount)
		}
		// Drain the lead_stuck talk job (acking its input so followUpJob does not re-queue it).
		if pl := pollAgy(1); len(pl.Jobs) == 1 && pl.Jobs[0].Reason == jobReasonLeadStuck {
			lw := pl.Jobs[0]
			lwIn := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-1", Version: "2.6.3", Platform: "linux/amd64", Free: 0,
				Running: []RunnerRunningRef{{Job: lw.ID, Attempt: lw.Attempt}},
			}))(t)
			for _, g := range lwIn.Inputs {
				var ids []string
				for _, it := range g.Items {
					ids = append(ids, it.ID)
				}
				e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
			}
			e.ok(e.RunnerEnd(ctx, f.ra, lw.ID, RunnerEndInput{Attempt: lw.Attempt, Outcome: "done"}))
		} else {
			t.Fatalf("expected lead_stuck talk job to drain, got %+v", pl.Jobs)
		}

		// 3. Older runner fallback via agent_job_steps (empty End.Detail) retries once and stops on repeat.
		isStep := e.issue("Old runner refusal", IssueInput{AssigneeID: &coder.UserID})
		pOld1 := pollAgy(1)
		if len(pOld1.Jobs) != 1 || pOld1.Jobs[0].Issue.ID != isStep.ID {
			t.Fatalf("expected job for %s, got %+v", isStep.Key, pOld1.Jobs)
		}
		o1 := pOld1.Jobs[0]
		e.sql(`INSERT INTO agent_job_steps (job_id, seq, attempt, kind, title, body, at, ms) VALUES (?, 1, ?, 'error', 'read_file', 'permission check failed: user denied permission', ?, 10)`,
			o1.ID, o1.Attempt, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, o1.ID, RunnerEndInput{Attempt: o1.Attempt, Outcome: "done"}))
		if got := must(e.Job(ctx, e.owner, o1.ID))(t); got.State != jobFailed || !strings.HasPrefix(got.Detail, permissionRefusedPrefix) {
			t.Fatalf("old runner job 1: got state=%q detail=%q", got.State, got.Detail)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, isStep.ID); n != 1 {
			t.Fatalf("expected 1 retry queued for old runner refusal, got %d", n)
		}
		// Drain old runner retry from queue before creating and polling later issues.
		pOld2 := pollAgy(1)
		if len(pOld2.Jobs) != 1 || pOld2.Jobs[0].Issue.ID != isStep.ID {
			t.Fatalf("expected old runner retry job for %s, got %+v", isStep.Key, pOld2.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pOld2.Jobs[0].ID, RunnerEndInput{Attempt: pOld2.Jobs[0].Attempt, Outcome: "stopped"}))

		// Later succeeding result step clears refusal even on older runners.
		isRecovered := e.issue("Old runner recovered", IssueInput{AssigneeID: &coder.UserID})
		pRec := pollAgy(1)
		if len(pRec.Jobs) != 1 || pRec.Jobs[0].Issue.ID != isRecovered.ID {
			t.Fatalf("expected job for %s, got %+v", isRecovered.Key, pRec.Jobs)
		}
		rc := pRec.Jobs[0]
		e.sql(`INSERT INTO agent_job_steps (job_id, seq, attempt, kind, title, body, at, ms) VALUES
			(?, 1, ?, 'error', 'read_file', 'permission check failed: user denied permission', ?, 10),
			(?, 2, ?, 'result', 'read_file', 'ok', ?, 10)`,
			rc.ID, rc.Attempt, f.now.UnixMilli(), rc.ID, rc.Attempt, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rc.ID, RunnerEndInput{Attempt: rc.Attempt, Outcome: "done"}))
		if got := must(e.Job(ctx, e.owner, rc.ID))(t); got.State != jobDone {
			t.Fatalf("expected recovered job done, got state=%q detail=%q", got.State, got.Detail)
		}

		// 4. Jobs that left output (comment, handover, commit, question) stay done.
		for _, tc := range []struct {
			name  string
			leave func(j RunnerJob) RunnerEndInput
		}{
			{
				name: "comment",
				leave: func(j RunnerJob) RunnerEndInput {
					e.sql(`INSERT INTO comments (id, issue_id, author_id, job_id, body, created_at) VALUES (?, ?, ?, ?, 'Blocked on access', ?)`,
						store.NewID(), j.Issue.ID, coder.UserID, j.ID, f.now.UnixMilli())
					return RunnerEndInput{Attempt: j.Attempt, Outcome: "done", Detail: refusal}
				},
			},
			{
				name: "handover",
				leave: func(j RunnerJob) RunnerEndInput {
					e.sql(`INSERT INTO handovers (id, issue_id, author_id, done, not_done, created_at) VALUES (?, ?, ?, 'Checked code', 'Stopped', ?)`,
						store.NewID(), j.Issue.ID, coder.UserID, f.now.UnixMilli())
					return RunnerEndInput{Attempt: j.Attempt, Outcome: "done", Detail: refusal}
				},
			},
			{
				name: "question",
				leave: func(j RunnerJob) RunnerEndInput {
					e.sql(`INSERT INTO questions (id, issue_id, project_id, kind, asked_by, body, options, state, holds, created_at) VALUES (?, ?, NULL, 'question', ?, ?, '["yes"]', 'open', TRUE, ?)`,
						store.NewID(), j.Issue.ID, coder.UserID, "Allow?", f.now.UnixMilli())
					return RunnerEndInput{Attempt: j.Attempt, Outcome: "done", Detail: refusal}
				},
			},
			{
				name: "commit",
				leave: func(j RunnerJob) RunnerEndInput {
					commits := int64(1)
					return RunnerEndInput{Attempt: j.Attempt, Outcome: "done", Detail: refusal, CommitsCount: &commits}
				},
			},
		} {
			f.now = f.now.Add(time.Minute)
			outIs := e.issue("Output "+tc.name, IssueInput{AssigneeID: &coder.UserID})
			pr := pollAgy(1)
			if len(pr.Jobs) != 1 || pr.Jobs[0].Issue.ID != outIs.ID {
				t.Fatalf("%s: expected job for %s, got %+v", tc.name, outIs.Key, pr.Jobs)
			}
			in := tc.leave(pr.Jobs[0])
			e.ok(e.RunnerEnd(ctx, f.ra, pr.Jobs[0].ID, in))
			if got := must(e.Job(ctx, e.owner, pr.Jobs[0].ID))(t); got.State != jobDone {
				t.Fatalf("%s: expected job done when output exists, got state=%q detail=%q", tc.name, got.State, got.Detail)
			}
			if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, outIs.ID); n != 0 {
				t.Fatalf("%s: expected no retry when output exists, got %d", tc.name, n)
			}
		}

		// 5. When retry cannot be queued (agent paused), lead is notified immediately on first refusal.
		f.now = f.now.Add(time.Minute)
		pausedIs := e.issue("Paused agent refusal", IssueInput{AssigneeID: &coder.UserID})
		pp := pollAgy(1)
		if len(pp.Jobs) != 1 || pp.Jobs[0].Issue.ID != pausedIs.ID {
			t.Fatalf("expected job for %s, got %+v", pausedIs.Key, pp.Jobs)
		}
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, f.now.UnixMilli(), coder.UserID)
		e.ok(e.RunnerEnd(ctx, f.ra, pp.Jobs[0].ID, RunnerEndInput{Attempt: pp.Jobs[0].Attempt, Outcome: "done", Detail: refusal}))
		if got := must(e.Job(ctx, e.owner, pp.Jobs[0].ID))(t); got.State != jobFailed {
			t.Fatalf("expected failed when paused agent hits refusal, got %q", got.State)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ? AND cause = ?`, pausedIs.ID, stuckCauseJobFailed); n != 1 {
			t.Fatalf("expected lead notified immediately when retry cannot queue, got %d", n)
		}
		e.sql(`UPDATE users SET agent_paused_at = NULL WHERE id = ?`, coder.UserID)

		// 6. Outside issue keeps outside_issue = TRUE on retry and does not wake a lead on repeat.
		f.now = f.now.Add(time.Minute)
		extIs := e.issue("Outside refusal", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, extIs.ID)
		e.sql(`UPDATE agent_jobs SET outside_issue = TRUE WHERE issue_id = ? AND state = 'queued'`, extIs.ID)
		pe1 := pollAgy(1)
		if len(pe1.Jobs) != 1 || pe1.Jobs[0].Issue.ID != extIs.ID {
			t.Fatalf("expected outside job for %s, got %+v", extIs.Key, pe1.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pe1.Jobs[0].ID, RunnerEndInput{Attempt: pe1.Jobs[0].Attempt, Outcome: "done", Detail: refusal}))
		var nextOutside bool
		if err := e.DB.Q().Get(ctx, &nextOutside, `SELECT outside_issue FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, extIs.ID); err != nil {
			t.Fatal(err)
		}
		if !nextOutside {
			t.Fatal("expected outside_issue preserved on permission refusal retry")
		}
		pe2 := pollAgy(1)
		e.ok(e.RunnerEnd(ctx, f.ra, pe2.Jobs[0].ID, RunnerEndInput{Attempt: pe2.Jobs[0].Attempt, Outcome: "done", Detail: refusal}))
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, extIs.ID); n != 0 {
			t.Fatalf("expected no lead_stuck_events for outside issue, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND kind = 'agent.job_failed'`, extIs.ID); n != 1 {
			t.Fatalf("expected agent.job_failed recorded for outside issue repeat refusal, got %d", n)
		}

		// 7. Solo agent (no lead above): second refusal records agent.job_failed and shows in NeedsYou.
		f.now = f.now.Add(time.Minute)
		soloIs := e.issue("Solo refusal", IssueInput{AssigneeID: &f.bot.UserID})
		ps1 := f.poll("inst-1", nil, 1)
		if len(ps1.Jobs) != 1 || ps1.Jobs[0].Issue.ID != soloIs.ID {
			t.Fatalf("expected solo job for %s, got %+v", soloIs.Key, ps1.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, ps1.Jobs[0].ID, RunnerEndInput{Attempt: ps1.Jobs[0].Attempt, Outcome: "done", Detail: refusal}))
		ps2 := f.poll("inst-1", nil, 1)
		e.ok(e.RunnerEnd(ctx, f.ra, ps2.Jobs[0].ID, RunnerEndInput{Attempt: ps2.Jobs[0].Attempt, Outcome: "done", Detail: refusal}))
		needs := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		found := false
		for _, it := range needs.Items {
			if it.Issue.ID == soloIs.ID && it.Reason == "failed" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected solo issue %s in NeedsYou as failed, got %+v", soloIs.Key, needs.Items)
		}

		// 8. Runner-made merge commit ("Merged main") with no agent commit still fails on refusal;
		// a conflict job whose whole task was that merge stays done.
		f.now = f.now.Add(time.Minute)
		mergeDefIs := e.issue("Merge default refusal", IssueInput{AssigneeID: &coder.UserID})
		pm := pollAgy(1)
		if len(pm.Jobs) != 1 || pm.Jobs[0].Issue.ID != mergeDefIs.ID {
			t.Fatalf("expected job for %s, got %+v", mergeDefIs.Key, pm.Jobs)
		}
		mj := pm.Jobs[0]
		mergeSHA := "abcdef1234567890abcdef1234567890abcdef12"
		repoID := store.NewID()
		e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, private, default_branch, next_read_at, created_at) VALUES (?, ?, 527, 'acme/perm', TRUE, 'main', 0, ?)`,
			repoID, e.ws.ID, f.now.UnixMilli())
		e.sql(`INSERT INTO agent_job_steps (job_id, seq, attempt, kind, title, body, at, ms) VALUES (?, 1, ?, 'status', 'Merged main', 'abcdef1', ?, 0)`,
			mj.ID, mj.Attempt, f.now.UnixMilli())
		e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, job_id, created_at) VALUES (?, ?, 12, ?, ?, ?, ?)`,
			mergeDefIs.ID, repoID, mergeSHA, coder.UserID, mj.ID, f.now.UnixMilli())
		oneCommit := int64(1)
		e.ok(e.RunnerEnd(ctx, f.ra, mj.ID, RunnerEndInput{
			Attempt: mj.Attempt, Outcome: "done", Detail: refusal,
			CommitsCount: &oneCommit, HeadSHA: mergeSHA, PushedHeadSHA: mergeSHA,
		}))
		if got := must(e.Job(ctx, e.owner, mj.ID))(t); got.State != jobFailed || !strings.HasPrefix(got.Detail, permissionRefusedPrefix) {
			t.Fatalf("merge_default job without agent commit: got state=%q detail=%q, want failed", got.State, got.Detail)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, mergeDefIs.ID); n != 1 {
			t.Fatalf("expected 1 retry for merge_default refusal, got %d", n)
		}
		// Drain retry from queue.
		pmRetry := pollAgy(1)
		e.ok(e.RunnerEnd(ctx, f.ra, pmRetry.Jobs[0].ID, RunnerEndInput{Attempt: pmRetry.Jobs[0].Attempt, Outcome: "stopped"}))

		f.now = f.now.Add(time.Minute)
		confIs := e.issue("Conflict clean merge", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`UPDATE agent_jobs SET reason = 'conflict', merge_default = TRUE WHERE issue_id = ? AND state = 'queued'`, confIs.ID)
		pc := pollAgy(1)
		if len(pc.Jobs) != 1 || pc.Jobs[0].Issue.ID != confIs.ID {
			t.Fatalf("expected conflict job for %s, got %+v", confIs.Key, pc.Jobs)
		}
		cj := pc.Jobs[0]
		e.sql(`INSERT INTO agent_job_steps (job_id, seq, attempt, kind, title, body, at, ms) VALUES (?, 1, ?, 'status', 'Merged main', 'abcdef1', ?, 0)`,
			cj.ID, cj.Attempt, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, cj.ID, RunnerEndInput{
			Attempt: cj.Attempt, Outcome: "done", Detail: refusal,
			CommitsCount: &oneCommit, HeadSHA: mergeSHA, PushedHeadSHA: mergeSHA,
		}))
		if got := must(e.Job(ctx, e.owner, cj.ID))(t); got.State != jobDone {
			t.Fatalf("conflict job whose merge succeeded should stay done, got state=%q detail=%q", got.State, got.Detail)
		}

		// 9. Board events (lead creating a sub-issue) and merge job events count as output.
		f.now = f.now.Add(time.Minute)
		leadIs := e.issue("Lead splits issue", IssueInput{AssigneeID: &coder.UserID})
		pld := pollAgy(1)
		if len(pld.Jobs) != 1 || pld.Jobs[0].Issue.ID != leadIs.ID {
			t.Fatalf("expected lead job for %s, got %+v", leadIs.Key, pld.Jobs)
		}
		lj := pld.Jobs[0]
		childIs := e.issue("Sub-issue", IssueInput{ParentID: &leadIs.ID})
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, actor_id, job_id, via, kind, created_at) VALUES (?, ?, ?, ?, ?, ?, 'mcp', 'issue.created', ?)`,
			store.NewID(), e.ws.ID, e.p.ID, childIs.ID, coder.UserID, lj.ID, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, lj.ID, RunnerEndInput{Attempt: lj.Attempt, Outcome: "done", Detail: refusal}))
		if got := must(e.Job(ctx, e.owner, lj.ID))(t); got.State != jobDone {
			t.Fatalf("lead job that created sub-issue should stay done, got state=%q detail=%q", got.State, got.Detail)
		}

		// Taking the issue up is not a result: a job that only claims it fails.
		f.now = f.now.Add(time.Minute)
		claimIs := e.issue("Claim then refusal", IssueInput{AssigneeID: &coder.UserID})
		pcl := pollAgy(1)
		if len(pcl.Jobs) != 1 || pcl.Jobs[0].Issue.ID != claimIs.ID {
			t.Fatalf("expected job for %s, got %+v", claimIs.Key, pcl.Jobs)
		}
		clj := pcl.Jobs[0]
		var claimKey string
		if err := e.DB.Q().Get(ctx, &claimKey, `SELECT key_id FROM agent_jobs WHERE id = ?`, clj.ID); err != nil {
			t.Fatal(err)
		}
		jobActor := Actor{UserID: coder.UserID, Kind: "agent", KeyID: claimKey, AgentID: coder.UserID, JobID: clj.ID, JobProjectID: e.p.ID, JobIssueID: claimIs.ID, Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		must(e.ClaimIssue(ctx, jobActor, claimIs.ID, ClaimInput{}))(t)
		if n := e.count(`SELECT COUNT(*) FROM events WHERE job_id = ? AND issue_id = ? AND field = 'status_id'`, clj.ID, claimIs.ID); n != 1 {
			t.Fatalf("expected the claim to move the status, got %d events", n)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, clj.ID, RunnerEndInput{Attempt: clj.Attempt, Outcome: "done", Detail: refusal}))
		if got := must(e.Job(ctx, e.owner, clj.ID))(t); got.State != jobFailed {
			t.Fatalf("job that only claimed its issue: got state=%q detail=%q, want failed", got.State, got.Detail)
		}
		pclRetry := pollAgy(1)
		if len(pclRetry.Jobs) != 1 || pclRetry.Jobs[0].Issue.ID != claimIs.ID {
			t.Fatalf("expected retry job for %s, got %+v", claimIs.Key, pclRetry.Jobs)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pclRetry.Jobs[0].ID, RunnerEndInput{Attempt: pclRetry.Jobs[0].Attempt, Outcome: "stopped"}))

		f.now = f.now.Add(time.Minute)
		e.sql(`UPDATE projects SET agents_merge = ?, agents_rights = ? WHERE id = ?`, mergeTopAgent, rightsFull, e.p.ID)
		mJobIs := e.issue("Merge job output", IssueInput{AssigneeID: &coder.UserID})
		e.sql(`UPDATE agent_jobs SET agent_id = ?, program = 'codex', reason = 'merge' WHERE issue_id = ? AND state = 'queued'`, f.bot.UserID, mJobIs.ID)
		pmj := f.poll("inst-1", nil, 1)
		if len(pmj.Jobs) != 1 || pmj.Jobs[0].Issue.ID != mJobIs.ID {
			t.Fatalf("expected merge job for %s, got %+v", mJobIs.Key, pmj.Jobs)
		}
		mj2 := pmj.Jobs[0]
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, actor_id, job_id, via, kind, field, created_at) VALUES (?, ?, ?, ?, ?, ?, 'mcp', 'issue.pull_merged', 'merge', ?)`,
			store.NewID(), e.ws.ID, e.p.ID, mJobIs.ID, f.bot.UserID, mj2.ID, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, mj2.ID, RunnerEndInput{Attempt: mj2.Attempt, Outcome: "done", Detail: refusal}))
		if got := must(e.Job(ctx, e.owner, mj2.ID))(t); got.State != jobDone {
			t.Fatalf("merge job that merged PR should stay done, got state=%q detail=%q", got.State, got.Detail)
		}
		// Restore original project merge/rights settings for later scenarios.
		e.sql(`UPDATE projects SET agents_merge = 'person', agents_rights = 'pull_request' WHERE id = ?`, e.p.ID)

		// 10. Retry preserves talk_waiter linked to an undelivered agent_message input.
		f.now = f.now.Add(time.Minute)
		twIs := e.issue("Talk waiter retry", IssueInput{AssigneeID: &coder.UserID})
		ptw := pollAgy(1)
		if len(ptw.Jobs) != 1 || ptw.Jobs[0].Issue.ID != twIs.ID {
			t.Fatalf("expected job for %s, got %+v", twIs.Key, ptw.Jobs)
		}
		twj := ptw.Jobs[0]
		var talkID string
		if err := e.DB.Q().Get(ctx, &talkID, `SELECT id FROM project_talks WHERE project_id = ? AND agent_id = ?`, e.p.ID, f.bot.UserID); err != nil {
			t.Fatal(err)
		}
		inpID := store.NewID()
		waiterID := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES (?, ?, 'agent_message', 'Status please', ?)`,
			inpID, twj.ID, f.now.UnixMilli())
		e.sql(`INSERT INTO talk_waiters (id, talk_id, project_id, issue_id, asker_agent_id, asked_agent_id, target_job_id, question_input_id, state, created_at, deadline_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'waiting', ?, ?)`,
			waiterID, talkID, e.p.ID, twIs.ID, f.bot.UserID, coder.UserID, twj.ID, inpID, f.now.UnixMilli(), f.now.Add(10*time.Minute).UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, twj.ID, RunnerEndInput{Attempt: twj.Attempt, Outcome: "done", Detail: refusal}))
		var twState, twTarget string
		if err := e.DB.Q().Get(ctx, &twState, `SELECT state FROM talk_waiters WHERE id = ?`, waiterID); err != nil {
			t.Fatal(err)
		}
		if err := e.DB.Q().Get(ctx, &twTarget, `SELECT target_job_id FROM talk_waiters WHERE id = ?`, waiterID); err != nil {
			t.Fatal(err)
		}
		var twRetryID string
		if err := e.DB.Q().Get(ctx, &twRetryID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, twIs.ID); err != nil {
			t.Fatal(err)
		}
		if twState != "waiting" || twTarget != twRetryID {
			t.Fatalf("expected talk waiter moved to retry job %s and still waiting, got state=%q target=%q", twRetryID, twState, twTarget)
		}
		ptwRetry := pollAgy(1)
		e.ok(e.RunnerEnd(ctx, f.ra, ptwRetry.Jobs[0].ID, RunnerEndInput{Attempt: ptwRetry.Jobs[0].Attempt, Outcome: "stopped"}))
		// Stopping the retry job closes the talk waiter and queues talk_no_answer; drain it before later polls.
		if ptna := pollAgy(1); len(ptna.Jobs) == 1 && ptna.Jobs[0].Reason == inputKindTalkNoAnswer {
			tj := ptna.Jobs[0]
			tIn := must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "inst-1", Version: "2.6.3", Platform: "linux/amd64", Free: 0,
				Running: []RunnerRunningRef{{Job: tj.ID, Attempt: tj.Attempt}},
			}))(t)
			for _, g := range tIn.Inputs {
				var ids []string
				for _, it := range g.Items {
					ids = append(ids, it.ID)
				}
				e.ok(e.RunnerInputs(ctx, f.ra, g.Job, RunnerInputsAck{Delivered: ids}))
			}
			e.ok(e.RunnerEnd(ctx, f.ra, tj.ID, RunnerEndInput{Attempt: tj.Attempt, Outcome: "done"}))
		} else {
			t.Fatalf("expected talk_no_answer job to drain after stopping retry, got %+v", ptna.Jobs)
		}

		// 11. Second refusal with a new person message starts a follow-up job;
		// refusal after handover delivers undelivered inputs to the new assignee.
		f.now = f.now.Add(time.Minute)
		msgIs := e.issue("Repeat refusal with new message", IssueInput{AssigneeID: &coder.UserID})
		pmsg1 := pollAgy(1)
		e.ok(e.RunnerEnd(ctx, f.ra, pmsg1.Jobs[0].ID, RunnerEndInput{Attempt: pmsg1.Jobs[0].Attempt, Outcome: "done", Detail: refusal}))
		pmsg2 := pollAgy(1)
		if len(pmsg2.Jobs) != 1 || pmsg2.Jobs[0].Issue.ID != msgIs.ID {
			t.Fatalf("expected second job for %s, got %+v", msgIs.Key, pmsg2.Jobs)
		}
		msgInpID := store.NewID()
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, author_id, body, created_at) VALUES (?, ?, 'message', ?, 'Try reading docs/api.md instead', ?)`,
			msgInpID, pmsg2.Jobs[0].ID, e.owner.UserID, f.now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, pmsg2.Jobs[0].ID, RunnerEndInput{Attempt: pmsg2.Jobs[0].Attempt, Outcome: "done", Detail: refusal}))
		var nextMsgJob struct {
			ID     string `db:"id"`
			Reason string `db:"reason"`
		}
		if err := e.DB.Q().Get(ctx, &nextMsgJob, `SELECT id, reason FROM agent_jobs WHERE issue_id = ? AND state = 'queued'`, msgIs.ID); err != nil {
			t.Fatalf("expected follow-up job queued for new message on second refusal: %v", err)
		}
		if nextMsgJob.Reason != "message" {
			t.Fatalf("expected follow-up reason 'message', got %q", nextMsgJob.Reason)
		}
		var movedInpJob string
		if err := e.DB.Q().Get(ctx, &movedInpJob, `SELECT job_id FROM agent_job_inputs WHERE id = ?`, msgInpID); err != nil {
			t.Fatal(err)
		}
		if movedInpJob != nextMsgJob.ID {
			t.Fatalf("expected message input moved to %s, got %s", nextMsgJob.ID, movedInpJob)
		}
		if n := e.count(`SELECT COUNT(*) FROM lead_stuck_events WHERE issue_id = ?`, msgIs.ID); n != 0 {
			t.Fatalf("expected no lead_stuck_events when new message started a follow-up job, got %d", n)
		}
		pmsg3 := pollAgy(1)
		e.ok(e.RunnerEnd(ctx, f.ra, pmsg3.Jobs[0].ID, RunnerEndInput{Attempt: pmsg3.Jobs[0].Attempt, Outcome: "stopped"}))

		f.now = f.now.Add(time.Minute)
		hoIs := e.issue("Handover refusal input", IssueInput{AssigneeID: &coder.UserID})
		pho1 := pollAgy(1)
		if len(pho1.Jobs) != 1 || pho1.Jobs[0].Issue.ID != hoIs.ID {
			t.Fatalf("expected job for %s, got %+v", hoIs.Key, pho1.Jobs)
		}
		hoInpID := store.NewID()
		// Reassign to lead bot (which triggers lostIssueByHandover), then attach an undelivered input to the old running job.
		must(e.UpdateIssue(ctx, e.owner, hoIs.ID, IssueInput{AssigneeID: &f.bot.UserID}))(t)
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, author_id, body, created_at) VALUES (?, ?, 'message', ?, 'Carry this to the new assignee', ?)`,
			hoInpID, pho1.Jobs[0].ID, e.owner.UserID, f.now.UnixMilli())
		var newAssigneeJobID string
		if err := e.DB.Q().Get(ctx, &newAssigneeJobID, `SELECT id FROM agent_jobs WHERE issue_id = ? AND agent_id = ? AND state = 'queued'`, hoIs.ID, f.bot.UserID); err != nil {
			t.Fatal(err)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, pho1.Jobs[0].ID, RunnerEndInput{Attempt: pho1.Jobs[0].Attempt, Outcome: "done", Detail: refusal}))
		var hoMovedTo, hoAgent string
		if err := e.DB.Q().Get(ctx, &hoMovedTo, `SELECT job_id FROM agent_job_inputs WHERE id = ?`, hoInpID); err != nil {
			t.Fatal(err)
		}
		if err := e.DB.Q().Get(ctx, &hoAgent, `SELECT agent_id FROM agent_jobs WHERE id = ?`, hoMovedTo); err != nil {
			t.Fatal(err)
		}
		if hoMovedTo == pho1.Jobs[0].ID || hoMovedTo != newAssigneeJobID || hoAgent != f.bot.UserID {
			t.Fatalf("expected handover input moved to new assignee job %s (%s), got %s (%s)", newAssigneeJobID, f.bot.UserID, hoMovedTo, hoAgent)
		}
		phoDrain := f.poll("inst-1", nil, 1)
		if len(phoDrain.Jobs) == 1 {
			e.ok(e.RunnerEnd(ctx, f.ra, phoDrain.Jobs[0].ID, RunnerEndInput{Attempt: phoDrain.Jobs[0].Attempt, Outcome: "stopped"}))
		}

		// 12. Older runner step fallback handles parallel calls and non-refusal failures.
		for _, tc := range []struct {
			name     string
			steps    string
			wantFail bool
		}{
			{
				name: "earlier parallel call succeeds after refusal",
				steps: `(?, 1, ?, 'tool', 'run_command', 'echo ok', ?, 0),
					(?, 2, ?, 'tool', 'read_file', 'secret', ?, 0),
					(?, 3, ?, 'error', 'read_file', 'permission check failed: user denied permission', ?, 10),
					(?, 4, ?, 'result', 'run_command', 'ok', ?, 10)`,
				wantFail: true,
			},
			{
				name: "earlier parallel call non-refusal failure after refusal",
				steps: `(?, 1, ?, 'tool', 'run_command', 'false', ?, 0),
					(?, 2, ?, 'tool', 'read_file', 'secret', ?, 0),
					(?, 3, ?, 'error', 'read_file', 'permission check failed: user denied permission', ?, 10),
					(?, 4, ?, 'error', 'run_command', 'exit status 1', ?, 10)`,
				wantFail: true,
			},
			{
				name: "later started call succeeds after refusal",
				steps: `(?, 1, ?, 'tool', 'read_file', 'secret', ?, 0),
					(?, 2, ?, 'error', 'read_file', 'permission check failed: user denied permission', ?, 10),
					(?, 3, ?, 'tool', 'run_command', 'echo ok', ?, 0),
					(?, 4, ?, 'result', 'run_command', 'ok', ?, 10)`,
				wantFail: false,
			},
			{
				name: "later started call non-refusal failure clears refusal",
				steps: `(?, 1, ?, 'tool', 'read_file', 'secret', ?, 0),
					(?, 2, ?, 'error', 'read_file', 'permission check failed: user denied permission', ?, 10),
					(?, 3, ?, 'tool', 'run_command', 'false', ?, 0),
					(?, 4, ?, 'error', 'run_command', 'exit status 1', ?, 10)`,
				wantFail: false,
			},
		} {
			f.now = f.now.Add(time.Minute)
			parIs := e.issue("Parallel "+tc.name, IssueInput{AssigneeID: &coder.UserID})
			ppar := pollAgy(1)
			if len(ppar.Jobs) != 1 || ppar.Jobs[0].Issue.ID != parIs.ID {
				t.Fatalf("%s: expected job for %s, got %+v", tc.name, parIs.Key, ppar.Jobs)
			}
			pj := ppar.Jobs[0]
			ts := f.now.UnixMilli()
			e.sql(`INSERT INTO agent_job_steps (job_id, seq, attempt, kind, title, body, at, ms) VALUES `+tc.steps,
				pj.ID, pj.Attempt, ts,
				pj.ID, pj.Attempt, ts,
				pj.ID, pj.Attempt, ts,
				pj.ID, pj.Attempt, ts)
			e.ok(e.RunnerEnd(ctx, f.ra, pj.ID, RunnerEndInput{Attempt: pj.Attempt, Outcome: "done"}))
			got := must(e.Job(ctx, e.owner, pj.ID))(t)
			wantState := jobDone
			if tc.wantFail {
				wantState = jobFailed
			}
			if got.State != wantState {
				t.Fatalf("%s: got state=%q detail=%q, want %q", tc.name, got.State, got.Detail, wantState)
			}
			if tc.wantFail {
				if dr := pollAgy(1); len(dr.Jobs) == 1 {
					e.ok(e.RunnerEnd(ctx, f.ra, dr.Jobs[0].ID, RunnerEndInput{Attempt: dr.Jobs[0].Attempt, Outcome: "stopped"}))
				}
			}
		}
	})
}

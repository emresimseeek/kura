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
	})
}

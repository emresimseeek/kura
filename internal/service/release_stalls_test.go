package service

import (
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func (f *releaseTagFixture) stallMessages() []string {
	f.e.t.Helper()
	var bodies []string
	f.e.ok(f.e.DB.Q().Select(f.e.t.Context(), &bodies, `SELECT inp.body
		FROM agent_job_inputs inp
		JOIN agent_jobs j ON j.id = inp.job_id
		WHERE j.agent_id = ? AND inp.kind = ? AND (inp.body LIKE 'Release stalled:%' OR inp.body LIKE 'Release ready without a tag:%')
		ORDER BY inp.created_at, inp.id`, f.runner.bot.UserID, jobReasonLeadStuck))
	return bodies
}

func (f *releaseTagFixture) stalledNeedFor(a Actor, releaseID string) (ReleaseNeed, bool) {
	f.e.t.Helper()
	ny := must(f.e.NeedsYou(f.e.t.Context(), a, f.e.ws.ID))(f.e.t)
	for _, rn := range ny.Releases {
		if rn.ReleaseID == releaseID && rn.Kind == "stalled" {
			return rn, true
		}
	}
	return ReleaseNeed{}, false
}

func (f *releaseTagFixture) stampIssueAt(id string, atMs int64, resolved bool) {
	f.e.t.Helper()
	if resolved {
		f.e.sql(`UPDATE issues SET created_at = ?, updated_at = ?, resolved_at = ? WHERE id = ?`, atMs, atMs, atMs, id)
	} else {
		f.e.sql(`UPDATE issues SET created_at = ?, updated_at = ?, resolved_at = NULL WHERE id = ?`, atMs, atMs, id)
	}
}

func TestReleaseStall261Scenario(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()
		baseMs := base.UnixMilli()

		// Enable email on owner to verify Needs you escalation sends no mail.
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		e.sql(`UPDATE users SET email_verified_at = 1 WHERE id = ?`, e.owner.UserID)
		must(e.SetNotificationSettings(ctx, e.owner, NotificationSettingsInput{Email: ptr(true)}))(t)
		viewer := e.join("ReleaseViewer", "viewer")

		// Rebuild 2.6.1: version/merge issue done, replaced open issue blocked by an issue in 2.6.2,
		// and no open job on the open issue.
		isDone := e.issue("Version commit merged", IssueInput{StatusID: ptr(e.p.status("Done"))})
		isReplaced := e.issue("Replaced task", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		isBlocker := e.issue("Future blocker", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, isBlocker.ID, "blocks", isReplaced.ID))(t)

		rel261 := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("2.6.1")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{isDone.ID, isReplaced.ID}},
		}))(t).Release
		must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("2.6.2")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{isBlocker.ID}},
		}))(t)

		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?)`, isDone.ID, isReplaced.ID, isBlocker.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, created_at, started_at, ended_at)
			VALUES ('j-261-merge', ?, ?, ?, ?, 'codex', 'gpt-5', 'merge', 'done', 1, '', '', ?, ?, ?)`,
			f.runner.bot.UserID, isDone.ID, e.p.ID, f.runner.runner.ID, baseMs, baseMs, baseMs)
		f.stampIssueAt(isDone.ID, baseMs, true)
		f.stampIssueAt(isReplaced.ID, baseMs, false)
		f.stampIssueAt(isBlocker.ID, baseMs, false)
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, rel261.ID)
		e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, baseMs, isBlocker.ID, isReplaced.ID)

		// Initial sweep at base records the stall as first seen.
		e.ok(e.SweepReleases(ctx, base))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message on first find, got %v", msgs)
		}

		// At 29m: silent.
		e.ok(e.SweepReleases(ctx, base.Add(29*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message at 29m, got %v", msgs)
		}

		// At 30m: lead receives one message naming release, open issue, outside blocker, and ways out.
		at30 := base.Add(30 * time.Minute)
		e.ok(e.SweepReleases(ctx, at30))
		msgs := f.stallMessages()
		if len(msgs) != 1 {
			t.Fatalf("expected 1 stall message at 30m, got %d: %v", len(msgs), msgs)
		}
		for _, want := range []string{
			"2.6.1", isReplaced.Key, isBlocker.Key,
			"update_task_status", "remove_tasks", "add_tasks",
			"Needs you",
		} {
			if !strings.Contains(msgs[0], want) {
				t.Fatalf("expected %q in stall message:\n%s", want, msgs[0])
			}
		}
		if _, shown := f.stalledNeedFor(e.owner, rel261.ID); shown {
			t.Fatal("expected stalled release hidden from Needs you before 2h")
		}

		// Repeat sweep within 24h sends no second message.
		e.ok(e.SweepReleases(ctx, base.Add(35*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 1 {
			t.Fatalf("expected still 1 stall message within 24h, got %d", len(msgs))
		}

		// 1m before 2h escalation: still hidden.
		e.ok(e.SweepReleases(ctx, at30.Add(2*time.Hour-time.Minute)))
		if _, shown := f.stalledNeedFor(e.owner, rel261.ID); shown {
			t.Fatal("expected stalled release still hidden 1m before 2h deadline")
		}

		mailWaitBefore := e.count(`SELECT COUNT(*) FROM notifications WHERE mail_waits = TRUE`)
		mailBefore := e.count(`SELECT COUNT(*) FROM notification_mails`)

		// At 2h after lead was told: visible in Needs you with no mail; hidden from viewer.
		atEsc := at30.Add(2 * time.Hour)
		e.ok(e.SweepReleases(ctx, atEsc))
		rn, shown := f.stalledNeedFor(e.owner, rel261.ID)
		if !shown {
			t.Fatal("expected stalled release in Needs you after 2h")
		}
		if rn.ReleaseName != "2.6.1" || rn.Since != baseMs || !strings.Contains(rn.Detail, isReplaced.Key) || !strings.Contains(rn.Detail, isBlocker.Key) {
			t.Fatalf("unexpected stalled release need: %+v", rn)
		}
		if _, viewerShown := f.stalledNeedFor(viewer, rel261.ID); viewerShown {
			t.Fatal("expected viewer not to see stalled release in Needs you")
		}
		if got := e.count(`SELECT COUNT(*) FROM notifications WHERE mail_waits = TRUE`); got != mailWaitBefore {
			t.Fatalf("expected no waiting mail for escalated release stall, before=%d after=%d", mailWaitBefore, got)
		}
		if got := e.count(`SELECT COUNT(*) FROM notification_mails`); got != mailBefore {
			t.Fatalf("expected no notification_mails for escalated release stall, before=%d after=%d", mailBefore, got)
		}

		// Removing the blocked issue clears Needs you on the next sweep and wakes the normal ready notice.
		must(e.SetReleaseIssues(ctx, e.owner, rel261.ID, ReleaseIssuesInput{Remove: []string{isReplaced.ID}}))(t)
		e.ok(e.SweepReleases(ctx, atEsc.Add(time.Minute)))
		if _, shown := f.stalledNeedFor(e.owner, rel261.ID); shown {
			t.Fatal("expected stalled release to leave Needs you after removing blocked issue")
		}
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ? AND resolved_at IS NULL`, rel261.ID); n != 0 {
			t.Fatalf("expected open stall row closed, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE kind = ?`, jobReasonReleaseReady); n != 1 {
			t.Fatalf("expected normal ready message once blocked issue was removed, got %d", n)
		}
	})
}

func TestReleaseStallReadyUnrequestedCooldownCapsAndEscalation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()
		baseMs := base.UnixMilli()

		rel, _ := f.plannedDoneRelease(t, "1.0.0")
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, rel.ID)

		// Initial ready wake creates a talk job.
		e.ok(e.SweepReleases(ctx, base))
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 1 {
			t.Fatalf("expected 1 initial ready wake, got %d", n)
		}
		var wakeJobID string
		e.ok(e.DB.Q().Get(ctx, &wakeJobID, `SELECT job_id FROM release_ready_wakes WHERE release_id = ?`, rel.ID))

		// While the ready wake job is still open: silent even after 60m.
		e.ok(e.SweepReleases(ctx, base.Add(60*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message while ready job is open, got %v", msgs)
		}

		// End the ready wake job at +60m.
		endAt := base.Add(60 * time.Minute)
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, endAt.UnixMilli(), wakeJobID)

		// At +89m (29m after end): still silent.
		e.ok(e.SweepReleases(ctx, endAt.Add(29*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message 29m after ready job ended, got %v", msgs)
		}

		// At +90m (30m after end): reminder sent with publish_release and tag: true, counted in release_ready_wakes.
		atRemind := endAt.Add(30 * time.Minute)
		e.ok(e.SweepReleases(ctx, atRemind))
		msgs := f.stallMessages()
		if len(msgs) != 1 {
			t.Fatalf("expected 1 ready-unrequested stall message, got %d: %v", len(msgs), msgs)
		}
		for _, want := range []string{"1.0.0", "publish_release", "tag: true"} {
			if !strings.Contains(msgs[0], want) {
				t.Fatalf("expected %q in ready stall message:\n%s", want, msgs[0])
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 2 {
			t.Fatalf("expected stall wake counted in release_ready_wakes (2), got %d", n)
		}

		// Close and reopen the stall row within 24h -> 24h cooldown suppresses a second stall message.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE state IN ('queued', 'running', 'waiting')`, atRemind.Add(5*time.Minute).UnixMilli())
		e.ok(e.SweepReleases(ctx, atRemind.Add(35*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 1 {
			t.Fatalf("expected still 1 stall message within 24h while row stays open, got %d", len(msgs))
		}
		e.sql(`UPDATE release_stalls SET resolved_at = ? WHERE release_id = ? AND resolved_at IS NULL`, atRemind.Add(40*time.Minute).UnixMilli(), rel.ID)
		e.ok(e.SweepReleases(ctx, atRemind.Add(45*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 1 {
			t.Fatalf("expected 24h per-release cooldown to block second stall message, got %d", len(msgs))
		}
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ? AND resolved_at IS NULL AND woken_at IS NULL`, rel.ID); n != 1 {
			t.Fatalf("expected reopened stall row to remain unwoken during cooldown, got %d", n)
		}

		// After 24h passes, a reopened stall row may send a second message (total wakes = 3, still <= maxReleaseReadyPerDay).
		at24h := atRemind.Add(releaseStallCooldown)
		e.ok(e.SweepReleases(ctx, at24h))
		if msgs := f.stallMessages(); len(msgs) != 2 {
			t.Fatalf("expected 2nd stall message after 24h cooldown, got %d", len(msgs))
		}
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 3 {
			t.Fatalf("expected 3 total release_ready_wakes, got %d", n)
		}

		// maxReleaseReadyPerDay holds: a release already at 3 wakes in 24h gets no stall message,
		// and escalates to Needs you after 2h.
		relCap, _ := f.plannedDoneRelease(t, "1.1.0")
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, at24h.UnixMilli(), relCap.ID)
		e.sql(`UPDATE release_ready_state SET dirty = FALSE, is_ready = TRUE, ready_seq = 1, woken_seq = 1, updated_at = ? WHERE release_id = ?`, at24h.UnixMilli(), relCap.ID)
		for i := range maxReleaseReadyPerDay {
			jID := store.NewID()
			wAt := at24h.Add(time.Duration(i) * time.Minute).UnixMilli()
			e.sql(`INSERT INTO agent_jobs (id, agent_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, created_at, started_at, ended_at)
				VALUES (?, ?, ?, ?, 'codex', 'gpt-5', 'release_ready', 'done', 1, '', '', ?, ?, ?)`,
				jID, f.runner.bot.UserID, e.p.ID, f.runner.runner.ID, wAt, wAt, wAt)
			e.sql(`INSERT INTO release_ready_wakes (id, release_id, project_id, job_id, woken_at) VALUES (?, ?, ?, ?, ?)`,
				store.NewID(), relCap.ID, e.p.ID, jID, wAt)
		}
		capCheck := at24h.Add(40 * time.Minute)
		e.ok(e.SweepReleases(ctx, capCheck))
		if msgs := f.stallMessages(); len(msgs) != 2 {
			t.Fatalf("expected capped release not to send a 4th wake, got %d messages", len(msgs))
		}
		if _, shown := f.stalledNeedFor(e.owner, relCap.ID); shown {
			t.Fatal("expected capped release hidden from Needs you before 2h")
		}
		e.ok(e.SweepReleases(ctx, capCheck.Add(2*time.Hour)))
		if rn, shown := f.stalledNeedFor(e.owner, relCap.ID); !shown || rn.Detail != "Ready with no tag requested" {
			t.Fatalf("expected capped release in Needs you after 2h, shown=%v rn=%+v", shown, rn)
		}

		// CleanUp removes old resolved rows and preserves open rows.
		oldAt := time.Now().Add(-keepFinished - time.Hour).UnixMilli()
		e.sql(`UPDATE release_stalls SET resolved_at = ? WHERE release_id = ? AND resolved_at IS NOT NULL`, oldAt, rel.ID)
		e.ok(e.CleanUp(ctx))
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ? AND resolved_at IS NOT NULL`, rel.ID); n != 0 {
			t.Fatalf("expected old resolved release_stalls cleaned up, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ? AND resolved_at IS NULL`, relCap.ID); n != 1 {
			t.Fatalf("expected open release_stalls preserved, got %d", n)
		}
	})
}

func TestReleaseStallCase1ToCase2SharesCooldownAndSilentCases(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()
		baseMs := base.UnixMilli()
		head := f.repo.BranchHead("main")
		f.markHeadGreen(head)

		makeBlockedRelease := func(name string) (Release, Issue, Issue) {
			doneIs := e.issue("Done "+name, IssueInput{StatusID: ptr(e.p.status("Done"))})
			openIs := e.issue("Open "+name, IssueInput{StatusID: ptr(e.p.status("Todo"))})
			blkIs := e.issue("Blk "+name, IssueInput{StatusID: ptr(e.p.status("Todo"))})
			must(e.LinkIssue(ctx, e.owner, blkIs.ID, "blocks", openIs.ID))(t)
			rel := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
				ReleaseInput:       ReleaseInput{Name: ptr(name)},
				ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{doneIs.ID, openIs.ID}},
			}))(t).Release
			e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?)`, doneIs.ID, openIs.ID, blkIs.ID)
			f.stampIssueAt(doneIs.ID, baseMs, true)
			f.stampIssueAt(openIs.ID, baseMs, false)
			f.stampIssueAt(blkIs.ID, baseMs, false)
			e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, rel.ID)
			e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, baseMs, blkIs.ID, openIs.ID)
			return rel, openIs.Issue, blkIs.Issue
		}

		// 1. Case 1 fires -> blocked issue removed -> normal ready wake runs -> ready job ends ->
		// Case 2 opens row within 24h but does NOT send a second stall message.
		relShared, openShared, _ := makeBlockedRelease("2.0.0")

		// 2. Open job on the blocked open issue keeps Case 1 silent (use a separate worker agent
		// so wakeTeamLeader does not deliver the lead's stall messages into j-open-blk).
		worker := e.runnerAgent(e.owner, "StallWorker")
		relOpenJob, openWithJob, _ := makeBlockedRelease("2.0.1")
		e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, created_at)
			VALUES ('j-open-blk', ?, ?, ?, ?, 'codex', 'gpt-5', 'assigned', 'running', 1, '', '', ?)`,
			worker.UserID, openWithJob.ID, e.p.ID, f.runner.runner.ID, baseMs)

		// 3. Only inside blocker (no outside blocker) stays silent.
		doneIn := e.issue("Done in", IssueInput{StatusID: ptr(e.p.status("Done"))})
		openIn := e.issue("Open in", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		blkIn := e.issue("Blk in", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, blkIn.ID, "blocks", openIn.ID))(t)
		relInside := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("2.0.2")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{doneIn.ID, openIn.ID, blkIn.ID}},
		}))(t).Release
		f.stampIssueAt(doneIn.ID, baseMs, true)
		f.stampIssueAt(openIn.ID, baseMs, false)
		f.stampIssueAt(blkIn.ID, baseMs, false)
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relInside.ID)

		// 4. Zero done issues (all blocked outside) stays silent.
		openOnly := e.issue("Open only", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		blkOnly := e.issue("Blk only", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, blkOnly.ID, "blocks", openOnly.ID))(t)
		relZeroDone := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("2.0.3")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{openOnly.ID}},
		}))(t).Release
		f.stampIssueAt(openOnly.ID, baseMs, false)
		f.stampIssueAt(blkOnly.ID, baseMs, false)
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relZeroDone.ID)

		// 5. Announced tag stays silent (commit moved to waitHead with pending CI so checkAnnouncedReleaseTag keeps it announced).
		waitHead := f.repo.Commit("main", "ada", "Pending CI")
		waitSuite := f.repo.AddCheckSuite(waitHead, "in_progress", "")
		f.repo.AddCheckRun(waitSuite, "ci", "in_progress", "", "")
		relAnn, _ := f.plannedDoneRelease(t, "v2.1.0")
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relAnn.ID)
		e.sql(`INSERT INTO release_tags (release_id, project_id, repo_id, tag_name, commit_sha, default_branch, state, requested_by, requested_at, tag_at, updated_at)
			SELECT ?, ?, id, 'v2.1.0', ?, 'main', 'announced', ?, ?, ?, ? FROM git_repos LIMIT 1`,
			relAnn.ID, e.p.ID, waitHead, f.runner.bot.UserID, baseMs, base.Add(4*time.Hour).UnixMilli(), baseMs)

		// 6. Waiting for CI stays silent (pending check suite keeps sweepReleaseWaits waiting).
		relWait, _ := f.plannedDoneRelease(t, "v2.2.0")
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relWait.ID)
		e.sql(`INSERT INTO release_tag_waits (release_id, project_id, repo_id, tag_name, commit_sha, default_branch, requested_by, requested_at, updated_at)
			SELECT ?, ?, id, 'v2.2.0', ?, 'main', ?, ?, ? FROM git_repos LIMIT 1`,
			relWait.ID, e.p.ID, waitHead, f.runner.bot.UserID, baseMs, baseMs)

		// 7. Stopped by a person stays silent (even with ready_seq == woken_seq and ended job).
		relStop, _ := f.plannedDoneRelease(t, "2.3.0")
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relStop.ID)
		e.sql(`UPDATE release_ready_state SET dirty = FALSE, is_ready = TRUE, ready_seq = 1, woken_seq = 1, updated_at = ? WHERE release_id = ?`, baseMs, relStop.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, created_at, started_at, ended_at)
			VALUES ('j-stop-wake', ?, ?, ?, 'codex', 'gpt-5', 'release_ready', 'done', 1, '', '', ?, ?, ?)`,
			f.runner.bot.UserID, e.p.ID, f.runner.runner.ID, baseMs, baseMs, baseMs)
		e.sql(`INSERT INTO release_ready_wakes (id, release_id, project_id, job_id, woken_at) VALUES (?, ?, ?, 'j-stop-wake', ?)`,
			store.NewID(), relStop.ID, e.p.ID, baseMs)
		e.sql(`INSERT INTO release_tags (release_id, project_id, repo_id, tag_name, commit_sha, default_branch, state, requested_by, requested_at, tag_at, ended_by, ended_at, end_reason, updated_at)
			SELECT ?, ?, id, 'v2.3.0', ?, 'main', 'stopped', ?, ?, 0, ?, ?, 'stopped', ? FROM git_repos LIMIT 1`,
			relStop.ID, e.p.ID, head, f.runner.bot.UserID, baseMs, e.owner.UserID, baseMs, baseMs)

		// 7b. Ready release where the lead was never woken (woken_seq < ready_seq) stays silent.
		relUnwoken, _ := f.plannedDoneRelease(t, "2.3.1")
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relUnwoken.ID)
		e.sql(`UPDATE release_ready_state SET dirty = FALSE, is_ready = TRUE, ready_seq = 1, woken_seq = 0, updated_at = ? WHERE release_id = ?`, baseMs, relUnwoken.ID)
		e.sql(`INSERT INTO agent_jobs (id, agent_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, created_at, started_at, ended_at)
			VALUES ('j-unwoken-prev', ?, ?, ?, 'codex', 'gpt-5', 'release_ready', 'done', 1, '', '', ?, ?, ?)`,
			f.runner.bot.UserID, e.p.ID, f.runner.runner.ID, baseMs, baseMs, baseMs)
		e.sql(`INSERT INTO release_ready_wakes (id, release_id, project_id, job_id, woken_at) VALUES (?, ?, ?, 'j-unwoken-prev', ?)`,
			store.NewID(), relUnwoken.ID, e.p.ID, baseMs)

		// 8. Empty release stays silent.
		relEmpty := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.4.0")}))(t)
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relEmpty.ID)

		// Initial sweep at base records Case 1 row as first seen (using sweepReleaseStalls so relUnwoken keeps woken_seq = 0).
		e.ok(e.sweepReleaseStalls(ctx, base))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message on first find at base, got %v", msgs)
		}

		// Run sweepReleaseStalls first so relUnwoken is checked while woken_seq is still 0.
		at35 := base.Add(35 * time.Minute)
		e.ok(e.sweepReleaseStalls(ctx, at35))
		for _, silentRel := range []string{relOpenJob.ID, relInside.ID, relZeroDone.ID, relAnn.ID, relWait.ID, relStop.ID, relUnwoken.ID, relEmpty.ID} {
			if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ?`, silentRel); n != 0 {
				t.Fatalf("expected silent release %s to have no stall row, got %d", silentRel, n)
			}
		}
		msgs := f.stallMessages()
		if len(msgs) != 1 || !strings.Contains(msgs[0], "2.0.0") {
			t.Fatalf("expected only relShared (2.0.0) stall message, got %v", msgs)
		}

		// Also run full SweepReleases and verify relAnn stayed announced and relWait stayed waiting_ci.
		e.ok(e.SweepReleases(ctx, at35))
		if got := must(e.Release(ctx, e.owner, relAnn.ID))(t).Tag; got == nil || got.State != releaseTagAnnounced {
			t.Fatalf("expected relAnn to stay announced, got %+v", got)
		}
		if got := must(e.Release(ctx, e.owner, relWait.ID))(t).Tag; got == nil || got.State != releaseTagWaitingCI {
			t.Fatalf("expected relWait to stay waiting_ci, got %+v", got)
		}
		// Archive relUnwoken after asserting it stayed silent so the Case 1->Case 2 step below isolates relShared.
		e.sql(`UPDATE releases SET state = 'archived' WHERE id = ?`, relUnwoken.ID)
		// Transition relShared from Case 1 to Case 2 inside 24h: no second stall message.
		must(e.SetReleaseIssues(ctx, e.owner, relShared.ID, ReleaseIssuesInput{Remove: []string{openShared.ID}}))(t)
		e.ok(e.SweepReleases(ctx, at35.Add(time.Minute)))
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id IN (SELECT job_id FROM release_ready_wakes WHERE release_id = ?) AND state IN ('queued', 'running', 'waiting')`,
			at35.Add(2*time.Minute).UnixMilli(), relShared.ID)
		e.ok(e.SweepReleases(ctx, at35.Add(35*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 1 {
			t.Fatalf("expected Case 1->Case 2 transition within 24h not to send second stall message, got %d: %v", len(msgs), msgs)
		}
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ? AND kind = ? AND resolved_at IS NULL`, relShared.ID, releaseStallReadyNoTag); n != 1 {
			t.Fatalf("expected open ready_unrequested row for relShared, got %d", n)
		}

		// 9. Paused lead waits 2h after the 30m stall delay before escalating to Needs you.
		relPaused, _, _ := makeBlockedRelease("2.5.0")
		e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, at35.UnixMilli(), f.runner.bot.UserID)
		pAt := at35.Add(40 * time.Minute)
		e.ok(e.SweepReleases(ctx, pAt))
		e.ok(e.SweepReleases(ctx, pAt.Add(30*time.Minute)))
		if _, shown := f.stalledNeedFor(e.owner, relPaused.ID); shown {
			t.Fatal("expected paused-lead stall hidden before 2h")
		}
		e.ok(e.SweepReleases(ctx, pAt.Add(30*time.Minute+2*time.Hour)))
		if _, shown := f.stalledNeedFor(e.owner, relPaused.ID); !shown {
			t.Fatal("expected paused-lead stall in Needs you after 2h")
		}

		// 10. agents_run = false and agents_release = person stay silent (and hide previously escalated rows).
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(false)}))(t)
		if _, shown := f.stalledNeedFor(e.owner, relPaused.ID); shown {
			t.Fatal("expected Needs you entry hidden when agents_run is off")
		}
		relNoRun, _, _ := makeBlockedRelease("2.6.0")
		e.ok(e.SweepReleases(ctx, pAt.Add(3*time.Hour)))
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ?`, relNoRun.ID); n != 0 {
			t.Fatalf("expected no stall row when agents_run is off, got %d", n)
		}

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsRun: ptr(true), AgentsRelease: ptr(releaseWhoPerson)}))(t)
		relPerson, _, _ := makeBlockedRelease("2.7.0")
		e.ok(e.SweepReleases(ctx, pAt.Add(4*time.Hour)))
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ?`, relPerson.ID); n != 0 {
			t.Fatalf("expected no stall row when agents_release is person, got %d", n)
		}

		// 11. No eligible lead escalates immediately once the 30m stall delay passes.
		projNoLead := e.project("NoLeadRel", "NLR")
		must(e.UpdateProject(ctx, e.owner, projNoLead.ID, ProjectInput{AgentsRun: ptr(true), AgentsRelease: ptr(releaseWhoTopAgent)}))(t)
		nlDone := e.issueIn(projNoLead.ID, "Done no lead")
		nlOpen := e.issueIn(projNoLead.ID, "Open no lead")
		nlBlk := e.issueIn(projNoLead.ID, "Blk no lead")
		must(e.UpdateIssue(ctx, e.owner, nlDone.ID, IssueInput{StatusID: ptr(projNoLead.status("Done"))}))(t)
		must(e.LinkIssue(ctx, e.owner, nlBlk.ID, "blocks", nlOpen.ID))(t)
		relNoLead := must(e.CreateFilledRelease(ctx, e.owner, projNoLead.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("1.0.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{nlDone.ID, nlOpen.ID}},
		}))(t).Release
		f.stampIssueAt(nlDone.ID, baseMs, true)
		f.stampIssueAt(nlOpen.ID, baseMs, false)
		f.stampIssueAt(nlBlk.ID, baseMs, false)
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relNoLead.ID)
		e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, baseMs, nlBlk.ID, nlOpen.ID)
		e.ok(e.SweepReleases(ctx, base))
		e.ok(e.SweepReleases(ctx, base.Add(29*time.Minute)))
		if _, shown := f.stalledNeedFor(e.owner, relNoLead.ID); shown {
			t.Fatal("expected stall with no eligible lead hidden before 30m")
		}
		e.ok(e.SweepReleases(ctx, base.Add(30*time.Minute)))
		if _, shown := f.stalledNeedFor(e.owner, relNoLead.ID); !shown {
			t.Fatal("expected stall with no eligible lead in Needs you immediately after 30m")
		}
	})
}

func TestReleaseStallHiddenAndCrossProjectBlockers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()

		// Private project visible only to e.owner (not to limitedWriter and not to the lead agent).
		projPriv := e.project("PrivateBlk", "PRV")
		must(e.UpdateProject(ctx, e.owner, projPriv.ID, ProjectInput{Visibility: ptr("private")}))(t)
		privBlk := e.issueIn(projPriv.ID, "Secret blocker")
		limitedWriter := e.join("LimitedWriter", "member", e.p.ID)
		e.sql(`DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, projPriv.ID, f.runner.bot.UserID)
		if lvl, err := agentProjectLevel(ctx, e.DB.Q(), f.runner.bot.UserID, projPriv.ID); err != nil || lvl != none {
			t.Fatalf("expected lead agent to have no access to private project, lvl=%v err=%v", lvl, err)
		}

		isDone := e.issue("Done hidden", IssueInput{StatusID: ptr(e.p.status("Done"))})
		isOpen := e.issue("Open hidden", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, privBlk.ID, "blocks", isOpen.ID))(t)
		relPriv := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("3.0.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{isDone.ID, isOpen.ID}},
		}))(t).Release
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?)`, isDone.ID, isOpen.ID, privBlk.ID)

		// First sweep records the stall; 30m later the lead message hides privBlk.Key and omits add_tasks.
		e.ok(e.SweepReleases(ctx, base))
		at30 := base.Add(30 * time.Minute)
		e.ok(e.SweepReleases(ctx, at30))
		msgs := f.stallMessages()
		if len(msgs) != 1 {
			t.Fatalf("expected 1 stall message, got %d: %v", len(msgs), msgs)
		}
		if strings.Contains(msgs[0], privBlk.Key) {
			t.Fatalf("expected private blocker key hidden from lead message:\n%s", msgs[0])
		}
		if !strings.Contains(msgs[0], "1 hidden blocker") {
			t.Fatalf("expected hidden blocker count in lead message:\n%s", msgs[0])
		}
		if strings.Contains(msgs[0], "add_tasks") {
			t.Fatalf("expected add_tasks omitted when no visible same-project blocker:\n%s", msgs[0])
		}

		// After 2h, limitedWriter sees "1 hidden blocker" without the key; e.owner sees privBlk.Key.
		e.ok(e.SweepReleases(ctx, at30.Add(2*time.Hour)))
		rnLimited, shown := f.stalledNeedFor(limitedWriter, relPriv.ID)
		if !shown {
			t.Fatal("expected stalled release visible to limitedWriter")
		}
		if strings.Contains(rnLimited.Detail, privBlk.Key) || !strings.Contains(rnLimited.Detail, "1 hidden blocker") {
			t.Fatalf("expected hidden blocker without key for limitedWriter, got %+v", rnLimited)
		}
		rnOwner, shown := f.stalledNeedFor(e.owner, relPriv.ID)
		if !shown || !strings.Contains(rnOwner.Detail, privBlk.Key) {
			t.Fatalf("expected owner to see private blocker key %s, got shown=%v rn=%+v", privBlk.Key, shown, rnOwner)
		}

		// Visible cross-project blocker (another project, accessible to lead): named, but add_tasks omitted.
		projOther := e.project("OtherProj", "OTH")
		otherBlk := e.issueIn(projOther.ID, "Cross project blocker")
		must(e.SetProjectMember(ctx, e.owner, projOther.ID, f.runner.bot.UserID, "viewer"))(t)
		if lvl, err := agentProjectLevel(ctx, e.DB.Q(), f.runner.bot.UserID, projOther.ID); err != nil || lvl <= none {
			t.Fatalf("expected lead agent to read projOther, lvl=%v err=%v", lvl, err)
		}
		isDone2 := e.issue("Done cross", IssueInput{StatusID: ptr(e.p.status("Done"))})
		isOpen2 := e.issue("Open cross", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, otherBlk.ID, "blocks", isOpen2.ID))(t)
		relOther := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("3.1.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{isDone2.ID, isOpen2.ID}},
		}))(t).Release
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?)`, isDone2.ID, isOpen2.ID, otherBlk.ID)

		tOther := at30.Add(3 * time.Hour)
		e.ok(e.SweepReleases(ctx, tOther))
		e.ok(e.SweepReleases(ctx, tOther.Add(30*time.Minute)))
		msgs = f.stallMessages()
		if len(msgs) != 2 {
			t.Fatalf("expected 2nd stall message for cross-project blocker, got %d: %v", len(msgs), msgs)
		}
		if !strings.Contains(msgs[1], otherBlk.Key) || strings.Contains(msgs[1], "add_tasks") {
			t.Fatalf("expected cross-project blocker named without add_tasks:\n%s", msgs[1])
		}
		e.sql(`UPDATE releases SET state = 'archived' WHERE id IN (?, ?)`, relPriv.ID, relOther.ID)

		// Mixed cross-project + same-project blocker: add_tasks is offered for the same-project blocker.
		isDone3 := e.issue("Done mixed", IssueInput{StatusID: ptr(e.p.status("Done"))})
		isOpen3 := e.issue("Open mixed", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		sameBlk := e.issue("Same project blocker", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, otherBlk.ID, "blocks", isOpen3.ID))(t)
		must(e.LinkIssue(ctx, e.owner, sameBlk.ID, "blocks", isOpen3.ID))(t)
		must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("3.2.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{isDone3.ID, isOpen3.ID}},
		}))(t)
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?)`, isDone3.ID, isOpen3.ID, sameBlk.ID)

		tMixed := tOther.Add(time.Hour)
		e.ok(e.SweepReleases(ctx, tMixed))
		e.ok(e.SweepReleases(ctx, tMixed.Add(30*time.Minute)))
		msgs = f.stallMessages()
		if len(msgs) != 3 {
			t.Fatalf("expected 3rd stall message for mixed blockers, got %d: %v", len(msgs), msgs)
		}
		if !strings.Contains(msgs[2], sameBlk.Key) || !strings.Contains(msgs[2], otherBlk.Key) || !strings.Contains(msgs[2], "add_tasks") {
			t.Fatalf("expected mixed blockers with add_tasks:\n%s", msgs[2])
		}
	})
}

func TestReleaseStallChainsParentsAndCycles(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()

		// 1. Chain inside release: A blocked by X outside, B blocked by A inside.
		d1 := e.issue("Chain done", IssueInput{StatusID: ptr(e.p.status("Done"))})
		a1 := e.issue("Chain A", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		b1 := e.issue("Chain B", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		x1 := e.issue("Chain X outside", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, x1.ID, "blocks", a1.ID))(t)
		must(e.LinkIssue(ctx, e.owner, a1.ID, "blocks", b1.ID))(t)
		relChain := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("4.0.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{d1.ID, a1.ID, b1.ID}},
		}))(t).Release
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?, ?)`, d1.ID, a1.ID, b1.ID, x1.ID)

		// 2. Parent waiting only for open sub-issue inside release blocked by outside X.
		d2 := e.issue("Parent done", IssueInput{StatusID: ptr(e.p.status("Done"))})
		parent2 := e.issue("Parent open", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		child2 := e.issue("Child blocked", IssueInput{StatusID: ptr(e.p.status("Todo")), TypeID: ptr(e.p.kind("Subtask")), ParentID: ptr(parent2.ID)})
		x2 := e.issue("Parent X outside", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, x2.ID, "blocks", child2.ID))(t)
		relParent := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("4.1.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{d2.ID, parent2.ID, child2.ID}},
		}))(t).Release
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?, ?)`, d2.ID, parent2.ID, child2.ID, x2.ID)

		// 3. Parent with an additional unblocked child inside release stays silent.
		d3 := e.issue("Parent movable done", IssueInput{StatusID: ptr(e.p.status("Done"))})
		parent3 := e.issue("Parent movable", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		child3Blk := e.issue("Child3 blocked", IssueInput{StatusID: ptr(e.p.status("Todo")), TypeID: ptr(e.p.kind("Subtask")), ParentID: ptr(parent3.ID)})
		child3Free := e.issue("Child3 free", IssueInput{StatusID: ptr(e.p.status("Todo")), TypeID: ptr(e.p.kind("Subtask")), ParentID: ptr(parent3.ID)})
		x3 := e.issue("Parent3 X outside", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, x3.ID, "blocks", child3Blk.ID))(t)
		relParentFree := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("4.2.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{d3.ID, parent3.ID, child3Blk.ID, child3Free.ID}},
		}))(t).Release

		// 4. Parent with an open child outside the release stays silent.
		d4 := e.issue("Parent out done", IssueInput{StatusID: ptr(e.p.status("Done"))})
		parent4 := e.issue("Parent out", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		child4In := e.issue("Child4 in", IssueInput{StatusID: ptr(e.p.status("Todo")), TypeID: ptr(e.p.kind("Subtask")), ParentID: ptr(parent4.ID)})
		e.issue("Child4 out", IssueInput{StatusID: ptr(e.p.status("Todo")), TypeID: ptr(e.p.kind("Subtask")), ParentID: ptr(parent4.ID)})
		x4 := e.issue("Parent4 X outside", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, x4.ID, "blocks", child4In.ID))(t)
		relParentOut := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("4.3.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{d4.ID, parent4.ID, child4In.ID}},
		}))(t).Release

		// 5. Pure cycle inside release (A <-> B, no outside blocker): terminates and stays silent.
		d5 := e.issue("Cycle done", IssueInput{StatusID: ptr(e.p.status("Done"))})
		a5 := e.issue("Cycle A", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		b5 := e.issue("Cycle B", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, a5.ID, "blocks", b5.ID))(t)
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`, store.NewID(), b5.ID, a5.ID, base.UnixMilli())
		relCycle := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("4.4.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{d5.ID, a5.ID, b5.ID}},
		}))(t).Release

		// 6. Cycle with an outside blocker (A <-> B, and A blocked by X outside): terminates and reports both.
		d6 := e.issue("CycleExt done", IssueInput{StatusID: ptr(e.p.status("Done"))})
		a6 := e.issue("CycleExt A", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		b6 := e.issue("CycleExt B", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		x6 := e.issue("CycleExt X outside", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, a6.ID, "blocks", b6.ID))(t)
		e.sql(`INSERT INTO issue_links (id, kind, source_id, target_id, created_at) VALUES (?, 'blocks', ?, ?, ?)`, store.NewID(), b6.ID, a6.ID, base.UnixMilli())
		must(e.LinkIssue(ctx, e.owner, x6.ID, "blocks", a6.ID))(t)
		relCycleExt := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("4.5.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{d6.ID, a6.ID, b6.ID}},
		}))(t).Release
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?, ?)`, d6.ID, a6.ID, b6.ID, x6.ID)

		e.ok(e.SweepReleases(ctx, base))
		at30 := base.Add(30 * time.Minute)
		e.ok(e.SweepReleases(ctx, at30))

		for _, silent := range []string{relParentFree.ID, relParentOut.ID, relCycle.ID} {
			if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ?`, silent); n != 0 {
				t.Fatalf("expected silent release %s to have no stall row, got %d", silent, n)
			}
		}
		msgs := f.stallMessages()
		if len(msgs) != 3 {
			t.Fatalf("expected 3 stall messages (chain, parent, cycle+outside), got %d: %v", len(msgs), msgs)
		}
		joined := strings.Join(msgs, "\n---\n")
		for _, want := range []string{"4.0.0", a1.Key, b1.Key, x1.Key, "4.1.0", parent2.Key, child2.Key, x2.Key, "4.5.0", a6.Key, b6.Key, x6.Key} {
			if !strings.Contains(joined, want) {
				t.Fatalf("expected %q across stall messages:\n%s", want, joined)
			}
		}
		// Escalate to Needs you after 2h.
		e.ok(e.SweepReleases(ctx, at30.Add(2*time.Hour)))
		for _, rid := range []string{relChain.ID, relParent.ID, relCycleExt.ID} {
			if _, shown := f.stalledNeedFor(e.owner, rid); !shown {
				t.Fatalf("expected release %s in Needs you after 2h", rid)
			}
		}
	})
}

func TestReleaseStallFirstSeenTimer(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()
		baseMs := base.UnixMilli()

		// A: last movable issue removed from the release hours after creation.
		dA := e.issue("Move done", IssueInput{StatusID: ptr(e.p.status("Done"))})
		blkA := e.issue("Move blocked", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		movA := e.issue("Move free", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		xA := e.issue("Move outside", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, xA.ID, "blocks", blkA.ID))(t)
		relA := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("5.0.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{dA.ID, blkA.ID, movA.ID}},
		}))(t).Release
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?, ?)`, dA.ID, blkA.ID, movA.ID, xA.ID)
		f.stampIssueAt(dA.ID, baseMs, true)
		f.stampIssueAt(blkA.ID, baseMs, false)
		f.stampIssueAt(movA.ID, baseMs, false)
		f.stampIssueAt(xA.ID, baseMs, false)
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relA.ID)
		e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, baseMs, xA.ID, blkA.ID)

		// B: blocker reopened hours after creation.
		dB := e.issue("Reopen done", IssueInput{StatusID: ptr(e.p.status("Done"))})
		blkB := e.issue("Reopen blocked", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		xB := e.issue("Reopen outside", IssueInput{StatusID: ptr(e.p.status("Done"))})
		must(e.LinkIssue(ctx, e.owner, xB.ID, "blocks", blkB.ID))(t)
		relB := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("5.1.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{dB.ID, blkB.ID}},
		}))(t).Release
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?)`, dB.ID, blkB.ID, xB.ID)
		f.stampIssueAt(dB.ID, baseMs, true)
		f.stampIssueAt(blkB.ID, baseMs, false)
		f.stampIssueAt(xB.ID, baseMs, true)
		e.sql(`UPDATE releases SET created_at = ? WHERE id = ?`, baseMs, relB.ID)
		e.sql(`UPDATE issue_links SET created_at = ? WHERE source_id = ? AND target_id = ?`, baseMs, xB.ID, blkB.ID)

		e.ok(e.SweepReleases(ctx, base.Add(2*time.Hour)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message before transitions, got %v", msgs)
		}

		// Transition both at base+3h.
		tChange := base.Add(3 * time.Hour)
		must(e.SetReleaseIssues(ctx, e.owner, relA.ID, ReleaseIssuesInput{Remove: []string{movA.ID}}))(t)
		must(e.UpdateIssue(ctx, e.owner, xB.ID, IssueInput{StatusID: ptr(e.p.status("Todo"))}))(t)

		e.ok(e.SweepReleases(ctx, tChange))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no immediate stall message on first find, got %v", msgs)
		}
		e.ok(e.SweepReleases(ctx, tChange.Add(29*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message at 29m after first find, got %v", msgs)
		}
		e.ok(e.SweepReleases(ctx, tChange.Add(30*time.Minute)))
		msgs := f.stallMessages()
		if len(msgs) != 2 {
			t.Fatalf("expected 2 stall messages at 30m after first find, got %d: %v", len(msgs), msgs)
		}
		wantSince := tChange.UTC().Format("2006-01-02T15:04Z")
		for _, m := range msgs {
			if !strings.Contains(m, wantSince) {
				t.Fatalf("expected since %s in stall message:\n%s", wantSince, m)
			}
		}
	})
}

func TestReleaseStallCleanUpKeepsPlannedWake(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()

		rel, _ := f.plannedDoneRelease(t, "6.0.0")
		e.ok(e.SweepReleases(ctx, base))
		var wakeJobID string
		e.ok(e.DB.Q().Get(ctx, &wakeJobID, `SELECT job_id FROM release_ready_wakes WHERE release_id = ?`, rel.ID))
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, base.UnixMilli(), wakeJobID)

		atRemind := base.Add(30 * time.Minute)
		e.ok(e.SweepReleases(ctx, atRemind))
		atEsc := atRemind.Add(2 * time.Hour)
		e.ok(e.SweepReleases(ctx, atEsc))
		if _, shown := f.stalledNeedFor(e.owner, rel.ID); !shown {
			t.Fatal("expected stalled release in Needs you before CleanUp")
		}

		// Backdate wake past keepFinished while the release is still planned and stalled.
		oldAt := time.Now().Add(-keepFinished - time.Hour).UnixMilli()
		e.sql(`UPDATE release_ready_wakes SET woken_at = ? WHERE release_id = ?`, oldAt, rel.ID)
		e.sql(`UPDATE agent_jobs SET ended_at = ? WHERE id = ?`, oldAt, wakeJobID)
		e.ok(e.CleanUp(ctx))

		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n == 0 {
			t.Fatal("expected CleanUp to keep release_ready_wakes while release is planned or stalled")
		}
		e.ok(e.SweepReleases(ctx, atEsc.Add(time.Minute)))
		if _, shown := f.stalledNeedFor(e.owner, rel.ID); !shown {
			t.Fatal("expected stalled release to remain in Needs you after CleanUp past keepFinished")
		}

		// Once archived and resolved, CleanUp removes old wakes and resolved stall rows.
		e.sql(`UPDATE releases SET state = 'archived' WHERE id = ?`, rel.ID)
		e.ok(e.SweepReleases(ctx, atEsc.Add(2*time.Minute)))
		e.sql(`UPDATE release_stalls SET resolved_at = ? WHERE release_id = ? AND resolved_at IS NOT NULL`, oldAt, rel.ID)
		e.ok(e.CleanUp(ctx))
		if n := e.count(`SELECT COUNT(*) FROM release_ready_wakes WHERE release_id = ?`, rel.ID); n != 0 {
			t.Fatalf("expected old release_ready_wakes deleted after archive/resolve, got %d", n)
		}
	})
}

func TestReleaseStallMovedReadyInputAndOpenTagNotice(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()

		// 1. Ready input moved from ended talk job J1 to open talk job J2.
		relMove, _ := f.plannedDoneRelease(t, "7.0.0")
		e.ok(e.SweepReleases(ctx, base))
		var j1 string
		e.ok(e.DB.Q().Get(ctx, &j1, `SELECT job_id FROM release_ready_wakes WHERE release_id = ?`, relMove.ID))
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, base.Add(10*time.Minute).UnixMilli(), j1)

		var j2 string
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Share(ctx, "workspaces", e.ws.ID); err != nil {
				return err
			}
			if err := q.Share(ctx, "projects", e.p.ID); err != nil {
				return err
			}
			var p Project
			if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, e.p.ID); err != nil {
				return err
			}
			setup, err := loadSetup(ctx, q, f.runner.bot.UserID)
			if err != nil {
				return err
			}
			var woke bool
			j2, _, woke, err = e.wakeTeamLeaderInput(ctx, q, p, f.runner.bot.UserID, setup, jobReasonLeadWaiting, "follow up", talkInputMeta{}, base.Add(15*time.Minute).UnixMilli())
			if err != nil {
				return err
			}
			if !woke {
				t.Fatal("expected wakeTeamLeaderInput to open J2")
			}
			return nil
		}))
		if j2 == j1 {
			t.Fatalf("expected new talk job J2 != J1 (%s)", j1)
		}

		// 50m after J1 ended, while J2 is open: silent.
		e.ok(e.SweepReleases(ctx, base.Add(60*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message while moved ready input waits in open job J2, got %v", msgs)
		}
		// End J2 at +60m: silent at +89m, reminds at +90m.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, base.Add(60*time.Minute).UnixMilli(), j2)
		e.ok(e.SweepReleases(ctx, base.Add(89*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message 29m after J2 ended, got %v", msgs)
		}
		e.ok(e.SweepReleases(ctx, base.Add(90*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 1 || !strings.Contains(msgs[0], "7.0.0") {
			t.Fatalf("expected 1 stall message 30m after J2 ended, got %v", msgs)
		}
		e.sql(`UPDATE releases SET state = 'archived' WHERE id = ?`, relMove.ID)

		// 2. Open release_tag notice job after a cancelled tag keeps Case 2 silent until it ends.
		relTag, _ := f.plannedDoneRelease(t, "7.1.0")
		tBase2 := base.Add(2 * time.Hour)
		e.ok(e.SweepReleases(ctx, tBase2))
		var jTagWake string
		e.ok(e.DB.Q().Get(ctx, &jTagWake, `SELECT job_id FROM release_ready_wakes WHERE release_id = ?`, relTag.ID))
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, tBase2.Add(10*time.Minute).UnixMilli(), jTagWake)
		cancelAt := tBase2.Add(15 * time.Minute).UnixMilli()
		head := f.repo.BranchHead("main")
		e.sql(`INSERT INTO release_tags (release_id, project_id, repo_id, tag_name, commit_sha, default_branch, state, requested_by, requested_at, tag_at, ended_at, end_reason, lead_notice, lead_notice_at, updated_at)
			SELECT ?, ?, id, 'v7.1.0', ?, 'main', 'cancelled', ?, ?, 0, ?, 'new_commit', 'Tag cancelled by new commit', ?, ? FROM git_repos LIMIT 1`,
			relTag.ID, e.p.ID, head, f.runner.bot.UserID, tBase2.UnixMilli(), cancelAt, cancelAt, cancelAt)
		e.ok(e.deliverReleaseLeadNotice(ctx, relTag.ID, cancelAt))
		var jNotice string
		e.ok(e.DB.Q().Get(ctx, &jNotice, `SELECT job_id FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC LIMIT 1`, jobReasonReleaseTag))

		// 45m after tag ended, while notice job J3 is still open: silent.
		e.ok(e.SweepReleases(ctx, tBase2.Add(60*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 1 {
			t.Fatalf("expected no stall message while release_tag notice job is open, got %v", msgs)
		}
		// End notice job at +60m: silent at +89m, reminds at +90m.
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, tBase2.Add(60*time.Minute).UnixMilli(), jNotice)
		e.ok(e.SweepReleases(ctx, tBase2.Add(89*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 1 {
			t.Fatalf("expected no stall message 29m after notice job ended, got %v", msgs)
		}
		e.ok(e.SweepReleases(ctx, tBase2.Add(90*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 2 || !strings.Contains(msgs[1], "7.1.0") {
			t.Fatalf("expected 2nd stall message 30m after notice job ended, got %v", msgs)
		}
	})
}

func TestReleaseStallWaitingTalkJobEscalates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()
		baseMs := base.UnixMilli()

		isDone := e.issue("Done waiting talk", IssueInput{StatusID: ptr(e.p.status("Done"))})
		isOpen := e.issue("Open waiting talk", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		isBlk := e.issue("Blocker waiting talk", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		must(e.LinkIssue(ctx, e.owner, isBlk.ID, "blocks", isOpen.ID))(t)
		rel := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{
			ReleaseInput:       ReleaseInput{Name: ptr("8.0.0")},
			ReleaseIssuesInput: ReleaseIssuesInput{Add: []string{isDone.ID, isOpen.ID}},
		}))(t).Release
		e.sql(`DELETE FROM agent_jobs WHERE issue_id IN (?, ?, ?)`, isDone.ID, isOpen.ID, isBlk.ID)

		// Put the lead's talk job in 'waiting' so leaderReadyNow is true while wakeTeamLeader refuses to wake.
		var talkID string
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			var err error
			talkID, err = ensureTalkRow(ctx, q, e.p.ID, f.runner.bot.UserID, baseMs)
			return err
		}))
		e.sql(`INSERT INTO agent_jobs (id, agent_id, talk_id, project_id, runner_id, program, model, reason, state, attempt, detail, wait_cause, created_at)
			VALUES ('j-talk-wait', ?, ?, ?, ?, 'codex', 'gpt-5', 'lead_waiting', 'waiting', 1, '', 'runner_missing', ?)`,
			f.runner.bot.UserID, talkID, e.p.ID, f.runner.runner.ID, baseMs)

		e.ok(e.SweepReleases(ctx, base))
		atDue := base.Add(30 * time.Minute)
		e.ok(e.SweepReleases(ctx, atDue))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message while talk job is waiting, got %v", msgs)
		}
		if _, shown := f.stalledNeedFor(e.owner, rel.ID); shown {
			t.Fatal("expected waiting-talk stall hidden from Needs you before 2h")
		}

		e.ok(e.SweepReleases(ctx, atDue.Add(2*time.Hour-time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message 1m before 2h escalation, got %v", msgs)
		}
		if _, shown := f.stalledNeedFor(e.owner, rel.ID); shown {
			t.Fatal("expected waiting-talk stall still hidden 1m before 2h deadline")
		}

		e.ok(e.SweepReleases(ctx, atDue.Add(2*time.Hour)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected still no stall message when talk job cannot be woken, got %v", msgs)
		}
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ? AND resolved_at IS NULL AND woken_at IS NULL AND escalated_at IS NOT NULL`, rel.ID); n != 1 {
			t.Fatalf("expected untold escalated stall row after 2h, got %d", n)
		}
		if rn, shown := f.stalledNeedFor(e.owner, rel.ID); !shown || !strings.Contains(rn.Detail, isOpen.Key) || !strings.Contains(rn.Detail, isBlk.Key) {
			t.Fatalf("expected waiting-talk stall in Needs you after 2h, shown=%v rn=%+v", shown, rn)
		}
	})
}

func TestReleaseStallReminderKeepsMovedTagNotice(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := newReleaseTagFixture(t, e, 30)
		e.ok(e.RunnerEnd(ctx, f.runner.ra, f.leadJob.ID, RunnerEndInput{Attempt: f.leadJob.Attempt, Outcome: "done"}))
		base := f.fake.Now()

		rel, _ := f.plannedDoneRelease(t, "7.2.0")
		e.ok(e.SweepReleases(ctx, base))
		var jReady string
		e.ok(e.DB.Q().Get(ctx, &jReady, `SELECT job_id FROM release_ready_wakes WHERE release_id = ?`, rel.ID))
		// Mark the release_ready input delivered so only the undelivered release_tag notice moves into the reminder job.
		e.sql(`UPDATE agent_job_inputs SET delivered_at = ? WHERE job_id = ? AND kind = ?`, base.Add(10*time.Minute).UnixMilli(), jReady, jobReasonReleaseReady)
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, base.Add(10*time.Minute).UnixMilli(), jReady)

		cancelAt := base.Add(15 * time.Minute).UnixMilli()
		head := f.repo.BranchHead("main")
		e.sql(`INSERT INTO release_tags (release_id, project_id, repo_id, tag_name, commit_sha, default_branch, state, requested_by, requested_at, tag_at, ended_at, end_reason, lead_notice, lead_notice_at, updated_at)
			SELECT ?, ?, id, 'v7.2.0', ?, 'main', 'cancelled', ?, ?, 0, ?, 'new_commit', 'Tag cancelled by new commit', ?, ? FROM git_repos LIMIT 1`,
			rel.ID, e.p.ID, head, f.runner.bot.UserID, base.UnixMilli(), cancelAt, cancelAt, cancelAt)
		e.ok(e.deliverReleaseLeadNotice(ctx, rel.ID, cancelAt))
		var jTag string
		e.ok(e.DB.Q().Get(ctx, &jTag, `SELECT job_id FROM agent_job_inputs WHERE kind = ? ORDER BY created_at DESC LIMIT 1`, jobReasonReleaseTag))
		// End the tag notice job without delivering its input.
		endTag := base.Add(20 * time.Minute)
		e.sql(`UPDATE agent_jobs SET state = 'done', ended_at = ? WHERE id = ?`, endTag.UnixMilli(), jTag)

		e.ok(e.SweepReleases(ctx, endTag.Add(29*time.Minute)))
		if msgs := f.stallMessages(); len(msgs) != 0 {
			t.Fatalf("expected no stall message 29m after tag notice job ended, got %v", msgs)
		}

		// At 30m after jTag ended, the reminder opens a new talk job and wakeTeamLeaderInput moves the undelivered tag notice into it.
		atRemind := endTag.Add(30 * time.Minute)
		e.ok(e.SweepReleases(ctx, atRemind))
		if msgs := f.stallMessages(); len(msgs) != 1 || !strings.Contains(msgs[0], "7.2.0") {
			t.Fatalf("expected 1 stall reminder at 30m, got %v", msgs)
		}
		var jRemind string
		e.ok(e.DB.Q().Get(ctx, &jRemind, `SELECT job_id FROM release_stalls WHERE release_id = ? AND resolved_at IS NULL`, rel.ID))
		if jRemind == jTag {
			t.Fatalf("expected reminder job != jTag (%s)", jTag)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_job_inputs WHERE job_id = ? AND kind = ? AND delivered_at IS NULL`, jRemind, jobReasonReleaseTag); n != 1 {
			t.Fatalf("expected undelivered release_tag notice moved into reminder job %s, got %d", jRemind, n)
		}

		// Next sweep while reminder job is still open must keep the stall row open.
		e.ok(e.SweepReleases(ctx, atRemind.Add(5*time.Minute)))
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ? AND resolved_at IS NULL`, rel.ID); n != 1 {
			t.Fatalf("expected stall row kept open while reminder job holds moved tag notice, got %d", n)
		}
		if _, shown := f.stalledNeedFor(e.owner, rel.ID); shown {
			t.Fatal("expected stall row hidden from Needs you before 2h")
		}

		e.ok(e.SweepReleases(ctx, atRemind.Add(2*time.Hour-time.Minute)))
		if _, shown := f.stalledNeedFor(e.owner, rel.ID); shown {
			t.Fatal("expected stall row still hidden 1m before 2h deadline")
		}
		e.ok(e.SweepReleases(ctx, atRemind.Add(2*time.Hour)))
		if n := e.count(`SELECT COUNT(*) FROM release_stalls WHERE release_id = ? AND resolved_at IS NULL AND escalated_at IS NOT NULL`, rel.ID); n != 1 {
			t.Fatalf("expected stall row still open and escalated after 2h, got %d", n)
		}
		if rn, shown := f.stalledNeedFor(e.owner, rel.ID); !shown || rn.Detail != "Ready with no tag requested" {
			t.Fatalf("expected stalled release in Needs you 2h after reminder, shown=%v rn=%+v", shown, rn)
		}
	})
}

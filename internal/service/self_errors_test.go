package service

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/update"
)

func setupReportsProjectForSelfErrors(t *testing.T, e *env) *runnerFixture {
	t.Helper()
	ctx := t.Context()
	e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
	e.owner.IsAdmin = true
	f := e.runnerSetup("self-err-box", worksForOwner)
	must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true), AgentsInternet: ptr(internetDocs)}))(t)
	must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
	must(e.SetSettings(ctx, e.owner, SettingsInput{ReportsProjectID: &e.p.ID}))(t)
	return f
}

func TestSelfErrorsDisabledWhenUnsetOrOff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		res := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "db down"}))(t)
		if res.Status != "ignored" {
			t.Fatalf("expected ignored when unset, got %+v", res)
		}
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 0 {
			t.Fatalf("expected 0 error_issues, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM error_sources`); n != 0 {
			t.Fatalf("expected 0 error_sources, got %d", n)
		}

		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		e.owner.IsAdmin = true
		must(e.SetSettings(ctx, e.owner, SettingsInput{ReportsProjectID: &e.p.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Archived: ptr(true)}))(t)
		res = must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "db down"}))(t)
		if res.Status != "ignored" {
			t.Fatalf("expected ignored when archived, got %+v", res)
		}
	})
}

func TestSelfErrorsDedupeReopenScrubAndConfined(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.Version = "2.5.6"
		e.Cfg = config.Config{
			BaseURL:     "https://board.internal.example",
			DatabaseURL: "postgres://dbuser:superSecretDbPass@db.internal:5432/kura",
			SMTPURL:     "smtp://mailuser:superSecretMailPass@smtp.internal:587",
			SecretKey:   bytes.Repeat([]byte{0xab}, 32),
		}
		e.selfErr = newSelfErrors(e.Cfg)
		f := setupReportsProjectForSelfErrors(t, e)
		e.clock = func() time.Time { return now }
		secretIssue := e.issue("Private unrelated issue", IssueInput{})

		// First occurrence with secrets, URLs, emails, IPs, UUIDs, timestamps, durations, home path, and issue key.
		kuraTok := "kura" + "_runner_0123456789abcdefABCDEF"
		r1 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "request failed",
			Detail: fmt.Sprintf("timeout after 250ms at 2026-12-28T12:00:01Z for 01a2bc7c-15fa-74ff-b31f-f99ca6a287a6 on 192.168.10.20:5432 and [2001:db8::1]:8080 user alice@example.com url https://board.internal.example/secret key=%s db=%s mail=superSecretMailPass path=/home/alice/data ref=ACME-42",
				kuraTok, e.Cfg.DatabaseURL),
			Path: "/w/private-ws/issue/ACME-42?token=abc123",
			At:   now,
		}))(t)
		if r1.Status != "created" || r1.Count != 1 {
			t.Fatalf("expected created count 1, got %+v", r1)
		}

		detail := must(e.Issue(ctx, e.owner, r1.ID))(t)
		if detail.Outside {
			t.Fatal("self-error issue must have outside=false so it does not wait for accept")
		}
		if detail.StatusID != e.p.status("Todo") {
			t.Fatalf("expected Todo status, got %s", detail.StatusID)
		}
		if detail.TypeID != e.p.kind("Bug") {
			t.Fatalf("expected Bug type, got %s", detail.TypeID)
		}
		if deref(detail.ReporterID) != e.owner.UserID {
			t.Fatalf("expected reporter=%s, got %s", e.owner.UserID, deref(detail.ReporterID))
		}
		if deref(detail.AssigneeID) != f.bot.UserID {
			t.Fatalf("expected assignee=%s, got %s", f.bot.UserID, deref(detail.AssigneeID))
		}
		if detail.Error == nil || detail.Error.Count != 1 || detail.Error.Version != "2.5.6" || detail.Error.SourceName != selfErrorSourceName || detail.Error.FirstAt != now.UnixMilli() || detail.Error.LastAt != now.UnixMilli() {
			t.Fatalf("unexpected IssueError metadata: %+v", detail.Error)
		}

		var flags struct {
			Outside        bool `db:"outside"`
			FromOutsideJob bool `db:"from_outside_job"`
		}
		e.ok(e.DB.Q().Get(ctx, &flags, `SELECT outside, from_outside_job FROM issues WHERE id = ?`, r1.ID))
		if flags.Outside || !flags.FromOutsideJob {
			t.Fatalf("expected outside=false from_outside_job=true, got %+v", flags)
		}

		// Verify no secrets, addresses, names, paths, or keys leaked into title or description.
		combined := detail.Title + "\n" + detail.Description
		for _, forbidden := range []string{
			kuraTok, "superSecretDbPass", "superSecretMailPass", "board.internal.example",
			"192.168.10.20", "2001:db8::1", "alice@example.com", "/home/alice", "ACME-42", "private-ws", "token=abc123",
		} {
			if strings.Contains(combined, forbidden) {
				t.Errorf("self-error issue leaked %q:\n%s", forbidden, combined)
			}
		}

		// Hidden internal error source does not show in ErrorSources and cannot be changed or deleted.
		if list := must(e.ErrorSources(ctx, e.owner, e.p.ID))(t); len(list) != 0 {
			t.Fatalf("internal self-error source must stay hidden, got %+v", list)
		}
		srcID := deref(detail.Error.SourceID)
		e.refused(skip(e.UpdateErrorSource(ctx, e.owner, srcID, ErrorSourceInput{Enabled: ptr(false)})), "not_found")
		e.refused(e.DeleteErrorSource(ctx, e.owner, srcID), "not_found")

		// Job starts immediately with a confined key and fenced title.
		polled := f.poll("inst-1", nil, 1)
		if len(polled.Jobs) != 1 || polled.Jobs[0].Issue.ID != r1.ID {
			t.Fatalf("expected queued job for %s, got %+v", r1.ID, polled.Jobs)
		}
		rj := polled.Jobs[0]
		if !rj.Issue.Outside || rj.Issue.Title != "" || rj.Issue.Description != "" {
			t.Fatalf("expected confined RunnerJobIssue, got %+v", rj.Issue)
		}
		jobKey := must(e.KeyActor(ctx, rj.Key, "api", ""))(t)
		e.refused(skip(e.Issue(ctx, jobKey, secretIssue.ID)), "outside_scope")

		// Same error with different ID, time, duration, IPv4/IPv6, URL, email, and key deduplicates.
		t2 := now.Add(2 * time.Minute)
		now = t2
		r2 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "request failed",
			Detail: "timeout after 9s at 2026-12-28T12:02:09+03:00 for 99b2bc7c-15fa-74ff-b31f-f99ca6a287ff on 10.0.0.5:5432 and [fe80::1]:8080 user bob@example.org url https://other.example/x key=" + "kura" + "_runner_999988887777666655 db=postgres://u:p@h/d mail=superSecretMailPass path=/home/bob/data ref=WEB-9",
			Path:   "/w/other-ws/issue/WEB-9",
			At:     t2,
		}))(t)
		if r2.Status != "updated" || r2.ID != r1.ID || r2.Count != 2 {
			t.Fatalf("expected deduped update count 2, got %+v", r2)
		}
		detail = must(e.Issue(ctx, e.owner, r1.ID))(t)
		if detail.Error.FirstAt != now.Add(-2*time.Minute).UnixMilli() || detail.Error.LastAt != t2.UnixMilli() {
			t.Fatalf("unexpected timestamps after update: %+v", detail.Error)
		}
		if n := e.count(`SELECT COUNT(*) FROM comments WHERE issue_id = ?`, r1.ID); n != 0 {
			t.Fatalf("expected no comment on repeat, got %d", n)
		}

		// Resolving and repeating in the SAME version updates count without reopening.
		doneStatus := e.p.status("Done")
		todoStatus := e.p.status("Todo")
		must(e.UpdateIssue(ctx, e.owner, r1.ID, IssueInput{StatusID: &doneStatus}))(t)
		t3 := now.Add(time.Minute)
		now = t3
		r3 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "request failed",
			Detail: "timeout after 4s at 2026-12-28T12:03:00Z for 11111111-1111-7111-8111-111111111111 on 172.16.0.1:5432 and [::1]:8080 user c@example.net url https://c.example/y key=" + "kura" + "_runner_abcdef123456789012 db=postgres://u3:p3@h3/d3 mail=superSecretMailPass path=/home/carol/data ref=OPS-1",
			Path:   "/w/third-ws/issue/OPS-1",
			At:     t3,
		}))(t)
		if r3.Status != "updated" || r3.Count != 3 {
			t.Fatalf("same version must not reopen, got %+v", r3)
		}
		if e.load(r1.ID).StatusID != doneStatus {
			t.Fatalf("issue should remain Done on same version")
		}

		// Repeating in a NEWER version reopens to Todo with version comment.
		e.Version = "2.5.7"
		t4 := now.Add(time.Minute)
		now = t4
		r4 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "request failed",
			Detail: "timeout after 1s at 2026-12-28T12:04:00Z for 22222222-2222-7222-8222-222222222222 on 198.51.100.7:5432 and [2001:db8::2]:8080 user d@example.net url https://d.example/z key=" + "kura" + "_runner_fedcba098765432109 db=postgres://u4:p4@h4/d4 mail=superSecretMailPass path=/home/dan/data ref=DEV-7",
			Path:   "/w/fourth-ws/issue/DEV-7",
			At:     t4,
		}))(t)
		if r4.Status != "reopened" || r4.ID != r1.ID || r4.Count != 4 {
			t.Fatalf("newer version must reopen, got %+v", r4)
		}
		detail = must(e.Issue(ctx, e.owner, r1.ID))(t)
		if detail.StatusID != todoStatus || detail.Error.Version != "2.5.7" {
			t.Fatalf("expected reopened Todo at 2.5.7, got status=%s err=%+v", detail.StatusID, detail.Error)
		}
		var reopenComment string
		e.ok(e.DB.Q().Get(ctx, &reopenComment, `SELECT body FROM comments WHERE issue_id = ?`, r1.ID))
		if !strings.Contains(reopenComment, "2.5.7") || !strings.Contains(reopenComment, "#4") {
			t.Fatalf("unexpected reopen comment: %q", reopenComment)
		}
	})
}

func TestSelfErrorsHourlyCap(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		setupReportsProjectForSelfErrors(t, e)
		e.clock = func() time.Time { return now }

		for i := range defaultErrorPerHour {
			r := must(e.ReportSelfError(ctx, SelfError{
				Source: "server",
				Title:  fmt.Sprintf("distinct fault %c", 'a'+i),
				At:     now,
			}))(t)
			if r.Status != "created" {
				t.Fatalf("error %d: got %+v, want created", i, r)
			}
		}
		limited := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "distinct fault z",
			At:     now,
		}))(t)
		if limited.Status != "limited" {
			t.Fatalf("11th error: got %+v, want limited", limited)
		}
		var dropped int64
		e.ok(e.DB.Q().Get(ctx, &dropped, `SELECT dropped_count FROM error_sources WHERE token_hash = ?`, selfErrorTokenPrefix+e.p.ID))
		if dropped != 1 {
			t.Fatalf("expected dropped_count=1, got %d", dropped)
		}

		// After an hour, new self-errors can be created again.
		now = now.Add(61 * time.Minute)
		after := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "distinct fault z",
			At:     now,
		}))(t)
		if after.Status != "created" {
			t.Fatalf("after 61m: got %+v, want created", after)
		}
	})
}

func TestSelfErrorsLogHandlerAndBackoff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.selfErr = newSelfErrors(e.Cfg)
		setupReportsProjectForSelfErrors(t, e)
		e.clock = func() time.Time { return now }

		var buf bytes.Buffer
		logger := slog.New(e.SelfErrorHandler(slog.NewTextHandler(&buf, nil)))
		// Non-ERROR logs and guarded ERROR logs must never enqueue.
		logger.Info("just info")
		logger.Warn("just warn")
		logger.ErrorContext(withSelfErrorGuard(ctx), "guarded error", "err", errors.New("boom"))
		select {
		case got := <-e.selfErr.ch:
			t.Fatalf("unexpected enqueued event: %+v", got)
		default:
		}

		// Unguarded ERROR keeps only allowlisted fields and drops user/file/panic value attrs.
		logger.Error("download failed",
			"name", "private-contract.pdf",
			"user", "user-123",
			"file", "file-456",
			"value", "secret user message",
			"task", "deliveries",
			"path", "/w/acme/issue/ACME-7",
			"err", errors.New("missing blob"),
		)
		var ev SelfError
		select {
		case ev = <-e.selfErr.ch:
		default:
			t.Fatal("expected ERROR log event in queue")
		}
		res := must(e.ReportSelfError(ctx, ev))(t)
		if res.Status != "created" {
			t.Fatalf("expected created, got %+v", res)
		}
		detail := must(e.Issue(ctx, e.owner, res.ID))(t)
		text := detail.Title + "\n" + detail.Description
		for _, dropped := range []string{"private-contract.pdf", "user-123", "file-456", "secret user message", "acme", "ACME-7"} {
			if strings.Contains(text, dropped) {
				t.Errorf("log handler leaked %q in %q", dropped, text)
			}
		}
		if !strings.Contains(text, "deliveries") || !strings.Contains(text, "missing blob") {
			t.Fatalf("expected safe task/err in issue: %q", text)
		}

		// Backoff stops enqueuing until selfErrorBackoff passes.
		e.tripSelfErrorBackoff()
		logger.Error("during backoff")
		select {
		case got := <-e.selfErr.ch:
			t.Fatalf("expected enqueue suppressed during backoff, got %+v", got)
		default:
		}
		now = now.Add(selfErrorBackoff + time.Second)
		logger.Error("after backoff")
		select {
		case <-e.selfErr.ch:
		default:
			t.Fatal("expected enqueue resumed after backoff")
		}
	})
}

func TestSelfErrorsRunnerAndUpdateHooks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.Version = "2.5.6"
		f := setupReportsProjectForSelfErrors(t, e)
		f.now = now
		e.clock = func() time.Time { return now }

		// Auto-update reports: started ignored; failed/rolled-back create issues with scrubbed detail.
		e.ok(e.RecordAutoUpdateReport(ctx, now, "started", "2.5.7", ""))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 0 {
			t.Fatalf("started update must not create error issue, got %d", n)
		}
		e.ok(e.RecordAutoUpdateReport(ctx, now, "failed", "2.5.7", "pull failed from https://registry.example/kura as bob@example.com"))
		e.ok(e.RecordAutoUpdateReport(ctx, now, "rolled-back", "2.5.7", "health failed on 10.0.0.2"))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 2 {
			t.Fatalf("expected 2 update error issues (failed + rolled-back), got %d", n)
		}
		// Bad signature via AutoUpdateNext creates one issue even if checked twice.
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		e.ok(err)
		otherPub, _, err := ed25519.GenerateKey(rand.Reader)
		e.ok(err)
		_ = pub
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		must(e.SetSettings(ctx, e.owner, SettingsInput{AutoUpdateMode: ptr("minor"), AutoUpdateWaitHours: ptr(0)}))(t)
		ft := &fakeReleaseTransport{
			releases: []github.Release{{Tag: "v2.5.8", PublishedAt: now.Add(-time.Hour)}},
			assets:   signTestAssets(priv, "2.5.8", testManifest("2.5.8", false, "2.4.0")),
		}
		e.HTTP = &http.Client{Transport: ft}
		dec, err := e.AutoUpdateNext(ctx, now, "auto", update.Options{PublicKeys: []string{hex.EncodeToString(otherPub)}, HTTPClient: e.HTTP})
		e.ok(err)
		if dec.Action != "bad_signature" {
			t.Fatalf("expected bad_signature, got %+v", dec)
		}
		_, err = e.AutoUpdateNext(ctx, now.Add(time.Minute), "auto", update.Options{PublicKeys: []string{hex.EncodeToString(otherPub)}, HTTPClient: e.HTTP})
		e.ok(err)
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 3 {
			t.Fatalf("expected 3 update error issues after bad signature, got %d", n)
		}

		// Raise runner capacity and agent at_once so the queued update error jobs do not block test jobs.
		must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(10))}))(t)
		e.sql(`UPDATE agent_setups SET at_once = 8 WHERE agent_id = ?`, f.bot.UserID)

		// RunnerEnd with Outcome=failed reports once (idempotent retry does not bump count).
		is := e.issue("Work for runner", IssueInput{AssigneeID: &f.bot.UserID})
		polled := f.poll("inst-r", nil, 10)
		var rj *RunnerJob
		for i := range polled.Jobs {
			if polled.Jobs[i].Issue.ID == is.ID {
				rj = &polled.Jobs[i]
			}
		}
		if rj == nil {
			t.Fatalf("expected job for %s", is.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "failed", Detail: "program crashed at 192.168.1.9"}))
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "failed", Detail: "program crashed at 192.168.1.9"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 4 {
			t.Fatalf("expected 4 error issues after RunnerEnd failed, got %d", n)
		}
		var jobErrCount int64
		e.ok(e.DB.Q().Get(ctx, &jobErrCount, `SELECT ei.count FROM error_issues ei JOIN issues i ON i.id = ei.issue_id WHERE i.title LIKE 'Kura runner: Runner job failed%'`))
		if jobErrCount != 1 {
			t.Fatalf("idempotent RunnerEnd retry must not double count, got %d", jobErrCount)
		}

		// RunnerEnd with Outcome=time does not report a runner error issue.
		isTime := e.issue("Slow work", IssueInput{AssigneeID: &f.bot.UserID})
		polled = f.poll("inst-r", nil, 10)
		rj = nil
		for i := range polled.Jobs {
			if polled.Jobs[i].Issue.ID == isTime.ID {
				rj = &polled.Jobs[i]
			}
		}
		if rj == nil {
			t.Fatalf("expected job for %s", isTime.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "time"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 4 {
			t.Fatalf("Outcome=time must not create error issue, got %d", n)
		}

		// RunnerWorktreeActionResult with OK=false creates a runner error issue (and retry does not duplicate).
		wtID := store.NewID()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
			VALUES (?, ?, ?, 'kura/test', 1, 'push', 'sent', '', ?, ?, ?)`, wtID, f.runner.ID, is.Key, e.owner.UserID, now.UnixMilli(), now.UnixMilli())
		e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, wtID, RunnerWorktreeActionResultInput{OK: false, Detail: "push rejected by alice@example.com"}))
		e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, wtID, RunnerWorktreeActionResultInput{OK: false, Detail: "push rejected by alice@example.com"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 5 {
			t.Fatalf("expected 5 error issues after failed worktree action, got %d", n)
		}
		var wtErrCount int64
		e.ok(e.DB.Q().Get(ctx, &wtErrCount, `SELECT ei.count FROM error_issues ei JOIN issues i ON i.id = ei.issue_id WHERE i.title LIKE 'Kura runner: Runner worktree push failed%'`))
		if wtErrCount != 1 {
			t.Fatalf("duplicate worktree failure must not double count, got %d", wtErrCount)
		}

		// RunnerGitActionResult with Status=failed creates a runner error issue; conflict does not.
		fake := githubtest.New()
		e.HTTP = fake.Client()
		ghRepo := fake.NewRepo("nova-works/app", true)
		ghApp := fake.NewApp("nova-works")
		instID := ghApp.Install(ghRepo)
		_, repoID, _ := e.connected(ghApp, instID, ghRepo)
		gaConfID := store.NewID()
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 1, 'follow', 'kura/b', 'main', 'abc1234', 'def5678', 'sent', ?, ?, ?)`,
			gaConfID, f.runner.ID, repoID, e.p.ID, is.ID, f.bot.UserID, now.UnixMilli(), now.UnixMilli(), now.UnixMilli())
		e.ok(e.RunnerGitActionResult(ctx, f.ra, gaConfID, RunnerGitActionResultInput{Status: "conflict", Detail: "merge conflict"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 5 {
			t.Fatalf("conflict git action must not create error issue, got %d", n)
		}
		gaID := store.NewID()
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 2, 'follow', 'kura/c', 'main', 'abc1234', 'def5678', 'sent', ?, ?, ?)`,
			gaID, f.runner.ID, repoID, e.p.ID, is.ID, f.bot.UserID, now.UnixMilli(), now.UnixMilli(), now.UnixMilli())
		e.ok(e.RunnerGitActionResult(ctx, f.ra, gaID, RunnerGitActionResultInput{Status: "failed", Detail: "git fetch failed"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 6 {
			t.Fatalf("expected 6 error issues after failed git action, got %d", n)
		}

		// Verify no update/runner error issues leaked addresses or emails.
		var rows []struct {
			Title string `db:"title"`
			Desc  string `db:"description"`
		}
		e.ok(e.DB.Q().Select(ctx, &rows, `SELECT i.title, i.description FROM issues i JOIN error_issues ei ON ei.issue_id = i.id`))
		for _, row := range rows {
			txt := row.Title + "\n" + row.Desc
			for _, bad := range []string{"registry.example", "bob@example.com", "alice@example.com", "10.0.0.2", "192.168.1.9"} {
				if strings.Contains(txt, bad) {
					t.Errorf("leaked %q in %q", bad, txt)
				}
			}
		}
	})
}

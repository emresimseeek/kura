package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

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

		// Resolving, reassigning, and repeating in the SAME version updates count without reopening or starting a job.
		doneStatus := e.p.status("Done")
		todoStatus := e.p.status("Todo")
		must(e.UpdateIssue(ctx, e.owner, r1.ID, IssueInput{StatusID: &doneStatus, AssigneeID: &e.owner.UserID}))(t)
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
		if got := e.load(r1.ID); got.StatusID != doneStatus || deref(got.AssigneeID) != e.owner.UserID {
			t.Fatalf("issue should remain Done assigned to owner on same version, got status=%s assignee=%v", got.StatusID, got.AssigneeID)
		}

		// Repeating in a NEWER version reopens to Todo, reassigns to the lead, and queues a job.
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
		if detail.StatusID != todoStatus || deref(detail.AssigneeID) != f.bot.UserID || detail.Error.Version != "2.5.7" {
			t.Fatalf("expected reopened Todo assigned to lead at 2.5.7, got status=%s assignee=%v err=%+v", detail.StatusID, detail.AssigneeID, detail.Error)
		}
		reopenPolled := f.poll("inst-1", nil, 1)
		if len(reopenPolled.Jobs) != 1 || reopenPolled.Jobs[0].Issue.ID != r1.ID {
			t.Fatalf("expected queued job for reopened self-error %s, got %+v", r1.ID, reopenPolled.Jobs)
		}
		var reopenComment string
		e.ok(e.DB.Q().Get(ctx, &reopenComment, `SELECT body FROM comments WHERE issue_id = ?`, r1.ID))
		if !strings.Contains(reopenComment, "2.5.7") || !strings.Contains(reopenComment, "#4") {
			t.Fatalf("unexpected reopen comment: %q", reopenComment)
		}
	})
}

func TestSelfErrorsScrubHostsConfigAndOpaqueIDs(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.Cfg = config.Config{
			BaseURL:     "https://kura.io",
			DatabaseURL: "postgres://acme_user:superSecretDbPass@pg:5432/acme_prod",
			SMTPURL:     "smtp://mailer_acct:superSecretMailPass@smtp.company.example:587",
			SMTPFrom:    "noreply@alerts.company.example",
			OIDC:        config.OIDC{Issuer: "https://sso.company.example/realms/main"},
			S3:          config.S3{Endpoint: "https://objects.company.example", Bucket: "acme-uploads"},
		}
		e.selfErr = newSelfErrors(e.Cfg)
		setupReportsProjectForSelfErrors(t, e)
		e.clock = func() time.Time { return now }

		// Bare hostnames (DNS lookup, x509 cert, pgx connect), short BASE_URL host, single-label DB host, DB user/name, and S3 bucket.
		dns1 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "smtp failed",
			Detail: "dial tcp: lookup smtp.company.example on 127.0.0.11:53: no such host",
			At:     now,
		}))(t)
		dns2 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "smtp failed",
			Detail: "dial tcp: lookup mail.other.example on 127.0.0.53:53: no such host",
			At:     now.Add(time.Second),
		}))(t)
		if dns1.Status != "created" || dns2.Status != "updated" || dns2.ID != dns1.ID {
			t.Fatalf("differing DNS hosts should share fingerprint: %+v vs %+v", dns1, dns2)
		}

		cert1 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "tls failed",
			Detail: "tls: failed to verify certificate: x509: certificate is valid for a.example, not b.example",
			At:     now,
		}))(t)
		pgx1 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "db connect failed",
			Detail: "failed to connect to `user=acme_user database=acme_prod`: 127.0.0.1:5432 (pg): dial error; base=kura.io s3=acme-uploads host=objects.company.example:443 oidc=sso.company.example from=alerts.company.example",
			At:     now,
		}))(t)
		pgx2 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "db short",
			Detail: "failed to connect to `user=kura database=kura`: dial tcp pg:5432: connection refused",
			At:     now,
		}))(t)
		for _, tc := range []struct {
			id  string
			bad []string
		}{
			{dns1.ID, []string{"smtp.company.example", "127.0.0.11"}},
			{cert1.ID, []string{"a.example", "b.example"}},
			{pgx1.ID, []string{"acme_user", "acme_prod", "127.0.0.1", "(pg)", "kura.io", "acme-uploads", "objects.company.example", "sso.company.example", "alerts.company.example"}},
			{pgx2.ID, []string{"user=kura", "database=kura", "pg:5432"}},
		} {
			d := must(e.Issue(ctx, e.owner, tc.id))(t)
			txt := d.Title + "\n" + d.Description
			for _, bad := range tc.bad {
				if strings.Contains(txt, bad) {
					t.Errorf("issue %s leaked %q in:\n%s", tc.id, bad, txt)
				}
			}
		}

		// Go socket pairs (IPv4->IPv4, host:port->IPv4, single-label configured host:port->IPv4, IPv4->[IPv6]:port)
		// scrub both sides in title and description while keeping hyphenated hosts intact.
		pair1 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "read tcp 10.0.0.5:43210->10.0.0.9:5432: read: connection reset by peer",
			Detail: "read tcp 10.0.0.5:43210->10.0.0.9:5432: read: connection reset by peer",
			At:     now,
		}))(t)
		pair2 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "read tcp 172.16.0.8:51111->192.0.2.10:5432: read: connection reset by peer",
			Detail: "read tcp 172.16.0.8:51111->192.0.2.10:5432: read: connection reset by peer",
			At:     now.Add(time.Second),
		}))(t)
		if pair1.Status != "created" || pair2.Status != "updated" || pair2.ID != pair1.ID || pair2.Count != 2 {
			t.Fatalf("differing IPv4 socket pairs should deduplicate: %+v vs %+v", pair1, pair2)
		}
		pairHost := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "dial tcp db-1.internal:43210->10.0.0.9:5432: read: connection reset by peer",
			Detail: "dial tcp db-1.internal:43210->10.0.0.9:5432: read: connection reset by peer",
			At:     now,
		}))(t)
		pairShortHost := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "dial tcp pg:5432->10.0.0.9:5432: read: connection reset by peer",
			Detail: "dial tcp pg:5432->10.0.0.9:5432: read: connection reset by peer",
			At:     now,
		}))(t)
		pairMixed := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "write tcp 10.0.0.5:43210->[2001:db8::1]:5432: write: broken pipe",
			Detail: "write tcp 10.0.0.5:43210->[2001:db8::1]:5432: write: broken pipe",
			At:     now,
		}))(t)
		hyphenHost := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "dial tcp db-1.internal:5432: connection refused",
			Detail: "dial tcp db-1.internal:5432: connection refused",
			At:     now,
		}))(t)
		for _, tc := range []struct {
			id  string
			bad []string
		}{
			{pair1.ID, []string{"10.0.0.5", "43210", "10.0.0.9", "5432"}},
			{pairHost.ID, []string{"db-1.internal", "43210", "10.0.0.9", "5432"}},
			{pairShortHost.ID, []string{"pg:5432", "10.0.0.9", "5432"}},
			{pairMixed.ID, []string{"10.0.0.5", "43210", "2001:db8::1", "5432"}},
			{hyphenHost.ID, []string{"db-1.internal", "5432"}},
		} {
			d := must(e.Issue(ctx, e.owner, tc.id))(t)
			for _, field := range []struct{ name, txt string }{{"title", d.Title}, {"description", d.Description}} {
				for _, bad := range tc.bad {
					if strings.Contains(field.txt, bad) {
						t.Errorf("issue %s %s leaked %q in:\n%s", tc.id, field.name, bad, field.txt)
					}
				}
			}
		}

		// Non-UUID mixed letter/digit request IDs collapse into a single fingerprint.
		req1 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "upstream error",
			Detail: `{"type":"error","request_id":"req_011CSHoEeqsABC123"}`,
			At:     now,
		}))(t)
		req2 := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "upstream error",
			Detail: `{"type":"error","request_id":"req_992XYZaBbCdEfG789"}`,
			At:     now.Add(time.Second),
		}))(t)
		if req1.Status != "created" || req2.Status != "updated" || req2.ID != req1.ID || req2.Count != 2 {
			t.Fatalf("different request IDs must deduplicate: %+v vs %+v", req1, req2)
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
		// Non-ERROR logs, guarded ERROR logs, and context.Canceled errors must never enqueue.
		logger.Info("just info")
		logger.Warn("just warn")
		logger.ErrorContext(withSelfErrorGuard(ctx), "guarded error", "err", errors.New("boom"))
		logger.Error("tool failed", "tool", "get_task", "err", context.Canceled)
		logger.Error("tool failed", "tool", "get_task", "err", fmt.Errorf("aborted: %w", context.Canceled))
		logger.With("err", context.Canceled).Error("tool failed", "tool", "get_task")
		select {
		case got := <-e.selfErr.ch:
			t.Fatalf("unexpected enqueued event: %+v", got)
		default:
		}

		// context.DeadlineExceeded, syscall.ECONNRESET, and syscall.EPIPE still enqueue in the handler
		// (the last two can mean a lost database connection; client download aborts are filtered at transfer sites).
		for _, tc := range []struct {
			name string
			err  error
		}{
			{"deadline", context.DeadlineExceeded},
			{"connreset", syscall.ECONNRESET},
			{"epipe", syscall.EPIPE},
		} {
			logger.Error("tool failed", "tool", "get_task", "err", tc.err)
			select {
			case got := <-e.selfErr.ch:
				if got.Tool != "get_task" || !strings.Contains(got.Detail, tc.err.Error()) {
					t.Fatalf("%s: unexpected event: %+v", tc.name, got)
				}
			default:
				t.Fatalf("expected %s event in queue", tc.name)
			}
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

func TestSelfErrorsSkipsUnreachableDB(t *testing.T) {
	pgConnectErr := func(t *testing.T, setup func(*pgconn.Config, *<-chan struct{})) error {
		t.Helper()
		cfg, err := pgconn.ParseConfig("postgres://tester:wrong@db.test:5432/app?sslmode=disable")
		if err != nil {
			t.Fatal(err)
		}
		var done <-chan struct{}
		setup(cfg, &done)
		_, err = pgconn.ConnectConfig(t.Context(), cfg)
		if done != nil {
			<-done
		}
		if err == nil {
			t.Fatal("expected connect error")
		}
		return err
	}
	pgServerErr := func(t *testing.T, code, message string) error {
		return pgConnectErr(t, func(cfg *pgconn.Config, done *<-chan struct{}) {
			cfg.LookupFunc = func(context.Context, string) ([]string, error) { return []string{"127.0.0.1"}, nil }
			cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
				client, server := net.Pipe()
				ch := make(chan struct{})
				*done = ch
				go func() {
					defer close(ch)
					defer server.Close()
					var lenBuf [4]byte
					if _, err := io.ReadFull(server, lenBuf[:]); err != nil {
						return
					}
					if n := int(binary.BigEndian.Uint32(lenBuf[:])); n > 4 && n <= 16<<10 {
						if _, err := io.ReadFull(server, make([]byte, n-4)); err != nil {
							return
						}
					}
					payload := []byte("SFATAL\x00C" + code + "\x00M" + message + "\x00\x00")
					msg := make([]byte, 5+len(payload))
					msg[0] = 'E'
					binary.BigEndian.PutUint32(msg[1:5], uint32(4+len(payload)))
					copy(msg[5:], payload)
					_, _ = server.Write(msg)
				}()
				return client, nil
			}
		})
	}

	dnsErr := pgConnectErr(t, func(cfg *pgconn.Config, _ *<-chan struct{}) {
		cfg.LookupFunc = func(context.Context, string) ([]string, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "db.test", Server: "127.0.0.11:53", IsNotFound: true}
		}
	})
	dialErr := pgConnectErr(t, func(cfg *pgconn.Config, _ *<-chan struct{}) {
		cfg.LookupFunc = func(context.Context, string) ([]string, error) { return []string{"127.0.0.1"}, nil }
		cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
		}
	})
	wrongPassword := pgServerErr(t, "28P01", "password authentication failed")
	unknownDB := pgServerErr(t, "3D000", "database \"app\" does not exist")
	otherHostDial := &url.Error{Op: "Get", URL: "https://hooks.example.test", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}

	each(t, func(t *testing.T, e *env) {
		now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.selfErr = newSelfErrors(e.Cfg)
		setupReportsProjectForSelfErrors(t, e)
		e.clock = func() time.Time { return now }

		var buf bytes.Buffer
		logger := slog.New(e.SelfErrorHandler(slog.NewTextHandler(&buf, nil)))

		for _, tc := range []struct {
			name string
			err  error
		}{
			{"dns", dnsErr},
			{"dial", dialErr},
			{"wrapped dns", fmt.Errorf("connect to postgres: %w", dnsErr)},
		} {
			status, code, _ := StatusOf(tc.err)
			if status != http.StatusServiceUnavailable || code != "database_unavailable" {
				t.Fatalf("%s: StatusOf = (%d, %q), want (503, database_unavailable)", tc.name, status, code)
			}
			logger.Error("background work failed", "task", "watching", "err", tc.err)
			logger.With("err", tc.err).Error("database unreachable")
			select {
			case got := <-e.selfErr.ch:
				t.Fatalf("%s: unexpected enqueued event: %+v", tc.name, got)
			default:
			}
		}

		for _, tc := range []struct {
			name string
			err  error
		}{
			{"wrong password", wrongPassword},
			{"unknown database", unknownDB},
			{"other host dial", otherHostDial},
		} {
			status, code, _ := StatusOf(tc.err)
			if status != http.StatusInternalServerError || code != "internal" {
				t.Fatalf("%s: StatusOf = (%d, %q), want (500, internal)", tc.name, status, code)
			}
			logger.Error("request failed", "err", tc.err)
			select {
			case <-e.selfErr.ch:
			default:
				t.Fatalf("%s: expected event in self-error queue", tc.name)
			}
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

		// RunnerEnd with Outcome=failed reports once (idempotent retry does not bump count),
		// drops unknown free text and file names, and ignores waiting-message suffixes.
		is := e.issue("Work for runner", IssueInput{AssigneeID: &f.bot.UserID})
		var selfErrIssueID string
		e.ok(e.DB.Q().Get(ctx, &selfErrIssueID, `SELECT ei.issue_id FROM error_issues ei JOIN issues i ON i.id = ei.issue_id WHERE i.title LIKE 'Kura update:%' ORDER BY i.id LIMIT 1`))
		polled := f.poll("inst-r", nil, 10)
		var rj, selfJob *RunnerJob
		for i := range polled.Jobs {
			if polled.Jobs[i].Issue.ID == is.ID {
				rj = &polled.Jobs[i]
			}
			if polled.Jobs[i].Issue.ID == selfErrIssueID {
				selfJob = &polled.Jobs[i]
			}
		}
		if rj == nil {
			t.Fatalf("expected job for %s", is.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "failed", Detail: "private-roadmap.md confidential customer text at 192.168.1.9"}))
		e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "failed", Detail: "private-roadmap.md confidential customer text at 192.168.1.9"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 4 {
			t.Fatalf("expected 4 error issues after RunnerEnd failed, got %d", n)
		}
		var jobErrCount int64
		e.ok(e.DB.Q().Get(ctx, &jobErrCount, `SELECT ei.count FROM error_issues ei JOIN issues i ON i.id = ei.issue_id WHERE i.title LIKE 'Kura runner: Runner job failed%'`))
		if jobErrCount != 1 {
			t.Fatalf("idempotent RunnerEnd retry must not double count, got %d", jobErrCount)
		}

		// A second failure with a waiting message and different free text/file name deduplicates with the first.
		isWait := e.issue("Work with waiting input", IssueInput{AssigneeID: &f.bot.UserID})
		polled = f.poll("inst-r", nil, 10)
		var rjWait *RunnerJob
		for i := range polled.Jobs {
			if polled.Jobs[i].Issue.ID == isWait.ID {
				rjWait = &polled.Jobs[i]
			}
		}
		if rjWait == nil {
			t.Fatalf("expected job for %s", isWait.ID)
		}
		e.sql(`INSERT INTO agent_job_inputs (id, job_id, kind, group_key, body, created_at) VALUES (?, ?, 'comment', 'k1', 'waiting note', ?)`,
			store.NewID(), rjWait.ID, now.UnixMilli())
		e.ok(e.RunnerEnd(ctx, f.ra, rjWait.ID, RunnerEndInput{Attempt: rjWait.Attempt, Outcome: "failed", Detail: "other-secret.go: agent text"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 4 {
			t.Fatalf("waiting-message suffix and free text must not split fingerprint, got %d issues", n)
		}
		e.ok(e.DB.Q().Get(ctx, &jobErrCount, `SELECT ei.count FROM error_issues ei JOIN issues i ON i.id = ei.issue_id WHERE i.title LIKE 'Kura runner: Runner job failed%'`))
		if jobErrCount != 2 {
			t.Fatalf("expected Runner job failed count 2, got %d", jobErrCount)
		}

		// Workflow push rejection reports only the fixed class without workflow file names.
		isWF := e.issue("Workflow push job", IssueInput{AssigneeID: &f.bot.UserID})
		polled = f.poll("inst-r", nil, 10)
		var rjWF *RunnerJob
		for i := range polled.Jobs {
			if polled.Jobs[i].Issue.ID == isWF.ID {
				rjWF = &polled.Jobs[i]
			}
		}
		if rjWF == nil {
			t.Fatalf("expected job for %s", isWF.ID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, rjWF.ID, RunnerEndInput{Attempt: rjWF.Attempt, Outcome: "failed", Detail: `Push rejected for workflow files (.github/workflows/secret-deploy.yml): the GitHub App has no "Workflows" permission.`}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 5 {
			t.Fatalf("expected 5 error issues after workflow push rejection, got %d", n)
		}

		// A failed job working on a self-error issue must not report a new self-error (loop guard).
		if selfJob == nil {
			t.Fatalf("expected running job for self-error issue %s", selfErrIssueID)
		}
		e.ok(e.RunnerEnd(ctx, f.ra, selfJob.ID, RunnerEndInput{Attempt: selfJob.Attempt, Outcome: "failed", Detail: "repository or worktree metadata was altered"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 5 {
			t.Fatalf("failed job on self-error issue must not create a new error issue, got %d", n)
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
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 5 {
			t.Fatalf("Outcome=time must not create error issue, got %d", n)
		}

		// Expected worktree refusals are marked failed on the action without creating error issues.
		expectedRefusals := []string{
			"A job for this issue is running",
			"Worktree cleanup is already running",
			"The worktree has more unpushed commits than were confirmed",
			"Uncommitted changes remain in this worktree; only committed work can be pushed",
			"Worktree not found on this runner",
		}
		for i, reason := range expectedRefusals {
			refID := store.NewID()
			action := "push"
			if i == 2 {
				action = "discard"
			}
			e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
				VALUES (?, ?, ?, ?, 1, ?, 'sent', '', ?, ?, ?)`, refID, f.runner.ID, is.Key, fmt.Sprintf("kura/ref-%d", i), action, e.owner.UserID, now.UnixMilli(), now.UnixMilli())
			e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, refID, RunnerWorktreeActionResultInput{OK: false, Detail: reason}))
			var gotState string
			e.ok(e.DB.Q().Get(ctx, &gotState, `SELECT state FROM runner_worktree_actions WHERE id = ?`, refID))
			if gotState != "failed" {
				t.Fatalf("expected action %q state=failed, got %q", reason, gotState)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 5 {
			t.Fatalf("expected worktree refusals must not create error issues, got %d", n)
		}

		// RunnerWorktreeActionResult with OK=false creates a runner error issue (and retry does not duplicate).
		wtID := store.NewID()
		e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
			VALUES (?, ?, ?, 'kura/test', 1, 'push', 'sent', '', ?, ?, ?)`, wtID, f.runner.ID, is.Key, e.owner.UserID, now.UnixMilli(), now.UnixMilli())
		e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, wtID, RunnerWorktreeActionResultInput{OK: false, Detail: "push rejected by alice@example.com for private-file.txt"}))
		e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, wtID, RunnerWorktreeActionResultInput{OK: false, Detail: "push rejected by alice@example.com for private-file.txt"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 6 {
			t.Fatalf("expected 6 error issues after failed worktree action, got %d", n)
		}
		var wtErrCount int64
		e.ok(e.DB.Q().Get(ctx, &wtErrCount, `SELECT ei.count FROM error_issues ei JOIN issues i ON i.id = ei.issue_id WHERE i.title LIKE 'Kura runner: Runner worktree push failed%'`))
		if wtErrCount != 1 {
			t.Fatalf("duplicate worktree failure must not double count, got %d", wtErrCount)
		}

		// RunnerGitActionResult with Status=failed creates a runner error issue; conflict and self-error issues do not.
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
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 6 {
			t.Fatalf("conflict git action must not create error issue, got %d", n)
		}
		gaSelfID := store.NewID()
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 3, 'follow', 'kura/self', 'main', 'abc1234', 'def5678', 'sent', ?, ?, ?)`,
			gaSelfID, f.runner.ID, repoID, e.p.ID, selfErrIssueID, f.bot.UserID, now.UnixMilli(), now.UnixMilli(), now.UnixMilli())
		e.ok(e.RunnerGitActionResult(ctx, f.ra, gaSelfID, RunnerGitActionResultInput{Status: "failed", Detail: "git merge-tree: leaked.go"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 6 {
			t.Fatalf("failed git action on self-error issue must not create error issue, got %d", n)
		}
		gaID := store.NewID()
		e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 2, 'follow', 'kura/c', 'main', 'abc1234', 'def5678', 'sent', ?, ?, ?)`,
			gaID, f.runner.ID, repoID, e.p.ID, is.ID, f.bot.UserID, now.UnixMilli(), now.UnixMilli(), now.UnixMilli())
		e.ok(e.RunnerGitActionResult(ctx, f.ra, gaID, RunnerGitActionResultInput{Status: "failed", Detail: "git fetch failed for secret-branch.go"}))
		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 7 {
			t.Fatalf("expected 7 error issues after failed git action, got %d", n)
		}

		// Verify no update/runner error issues leaked addresses, emails, file names, or free text.
		var rows []struct {
			Title string `db:"title"`
			Desc  string `db:"description"`
		}
		e.ok(e.DB.Q().Select(ctx, &rows, `SELECT i.title, i.description FROM issues i JOIN error_issues ei ON ei.issue_id = i.id`))
		for _, row := range rows {
			txt := row.Title + "\n" + row.Desc
			for _, bad := range []string{
				"registry.example", "bob@example.com", "alice@example.com", "10.0.0.2", "192.168.1.9",
				"private-roadmap.md", "confidential customer text", "other-secret.go", "agent text",
				"secret-deploy.yml", "private-file.txt", "secret-branch.go", "leaked.go", "waiting message",
			} {
				if strings.Contains(txt, bad) {
					t.Errorf("leaked %q in %q", bad, txt)
				}
			}
		}
	})
}

func TestSelfErrorsPanicStacksAndEnvPath(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.Version = "2.5.6"
		setupReportsProjectForSelfErrors(t, e)
		e.clock = func() time.Time { return now }

		// Dynamic env variable names in /projects/{id}/env/{name} are scrubbed from path and fingerprint.
		for _, tc := range []struct {
			in, want string
		}{
			{"/projects/01a2bc7c-15fa-74ff-b31f-f99ca6a287a6/env/MY_SECRET_TOKEN", "/projects/#/env/#"},
			{"/api/v1/projects/proj-1/env/DATABASE_PASSWORD?foo=bar", "/api/v1/projects/#/env/#"},
		} {
			if got := scrubRoutePath(tc.in); got != tc.want {
				t.Errorf("scrubRoutePath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
		env1 := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "panic", Path: "/projects/p1/env/ALPHA_SECRET", At: now}))(t)
		env2 := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "panic", Path: "/projects/p2/env/BETA_SECRET", At: now.Add(time.Second)}))(t)
		if env1.Status != "created" || env2.Status != "updated" || env2.ID != env1.ID {
			t.Fatalf("env paths with different var names should share one issue: %+v vs %+v", env1, env2)
		}
		envDetail := must(e.Issue(ctx, e.owner, env1.ID))(t)
		if strings.Contains(envDetail.Description, "ALPHA_SECRET") || strings.Contains(envDetail.Description, "BETA_SECRET") {
			t.Fatalf("env variable name leaked in:\n%s", envDetail.Description)
		}

		// Direct unit checks for topFrame across the three real call sites and runtime.sigpanic.
		jobStackA := "goroutine 42 [running]:\n" +
			"runtime/debug.Stack()\n" +
			"\t/usr/local/go/src/runtime/debug/stack.go:26 +0x5e\n" +
			"github.com/emresimseeek/kura/internal/jobs.try.func1()\n" +
			"\t/build/kura/internal/jobs/jobs.go:259 +0x52\n" +
			"panic({0x10a8b40?, 0x10d8a20?})\n" +
			"\t/usr/local/go/src/runtime/panic.go:792 +0x132\n" +
			"github.com/emresimseeek/kura/internal/service.(*Service).WatchBackups(0xc000123400, {0x1100000, 0xc000042000}, {0xc000555000, 0x10, 0x20})\n" +
			"\t/build/kura/internal/service/backups.go:123 +0x45\n" +
			"github.com/emresimseeek/kura/internal/jobs.try({0x1100000, 0xc000042000}, 0xc000123400, {0x109a000, 0x10}, 0x10b0000)\n" +
			"\t/build/kura/internal/jobs/jobs.go:265 +0x89\n"
		jobStackADiffPtrs := "goroutine 901 [running]:\n" +
			"runtime/debug.Stack()\n" +
			"\t/usr/local/go/src/runtime/debug/stack.go:26 +0x5e\n" +
			"github.com/emresimseeek/kura/internal/jobs.try.func1()\n" +
			"\t/srv/other/kura/internal/jobs/jobs.go:259 +0x9f\n" +
			"panic({0x10a8b40?, 0x22d8a99?})\n" +
			"\t/usr/local/go/src/runtime/panic.go:792 +0x132\n" +
			"github.com/emresimseeek/kura/internal/service.(*Service).WatchBackups(0xc000abcdef, {0x1100000, 0xc000999999}, {0xc000888000, 0x33, 0x40})\n" +
			"\t/srv/other/kura/internal/service/backups.go:123 +0x88\n" +
			"github.com/emresimseeek/kura/internal/jobs.try({0x1100000, 0xc000999999}, 0xc000abcdef, {0x109a000, 0x10}, 0x10b0000)\n" +
			"\t/srv/other/kura/internal/jobs/jobs.go:265 +0x11\n"
		jobStackB := "goroutine 43 [running]:\n" +
			"runtime/debug.Stack()\n" +
			"\t/usr/local/go/src/runtime/debug/stack.go:26 +0x5e\n" +
			"github.com/emresimseeek/kura/internal/jobs.try.func1()\n" +
			"\t/build/kura/internal/jobs/jobs.go:259 +0x52\n" +
			"panic({0x10a8b40?, 0x10d8a20?})\n" +
			"\t/usr/local/go/src/runtime/panic.go:792 +0x132\n" +
			"runtime.sigpanic()\n" +
			"\t/usr/local/go/src/runtime/signal_unix.go:900 +0x101\n" +
			"github.com/emresimseeek/kura/internal/service.(*Service).CheckVersion(0xc000123400, {0x1100000, 0xc000042000})\n" +
			"\t/build/kura/internal/service/version.go:88 +0x22\n" +
			"github.com/emresimseeek/kura/internal/jobs.try({0x1100000, 0xc000042000}, 0xc000123400, {0x109a000, 0x10}, 0x10b0000)\n" +
			"\t/build/kura/internal/jobs/jobs.go:265 +0x89\n"

		mcpStackA := "goroutine 77 [running]:\n" +
			"runtime/debug.Stack()\n" +
			"\t/usr/local/go/src/runtime/debug/stack.go:26 +0x5e\n" +
			"github.com/emresimseeek/kura/internal/mcp.addSchema[...].func1.1()\n" +
			"\t/build/kura/internal/mcp/server.go:264 +0x7a\n" +
			"panic({0x10a8b40?, 0x10d8a20?})\n" +
			"\t/usr/local/go/src/runtime/panic.go:792 +0x132\n" +
			"github.com/emresimseeek/kura/internal/mcp.registerItems.func1({0x1100000, 0xc000042000}, 0xc000123400, {0xc0001, 0x2})\n" +
			"\t/build/kura/internal/mcp/items.go:45 +0x2c\n"
		mcpStackB := "goroutine 78 [running]:\n" +
			"runtime/debug.Stack()\n" +
			"\t/usr/local/go/src/runtime/debug/stack.go:26 +0x5e\n" +
			"github.com/emresimseeek/kura/internal/mcp.addSchema[...].func1.1()\n" +
			"\t/build/kura/internal/mcp/server.go:264 +0x7a\n" +
			"panic({0x10a8b40?, 0x10d8a20?})\n" +
			"\t/usr/local/go/src/runtime/panic.go:792 +0x132\n" +
			"github.com/emresimseeek/kura/internal/mcp.registerItems.func2({0x1100000, 0xc000042000}, 0xc000123400, {0xc0001, 0x2})\n" +
			"\t/build/kura/internal/mcp/items.go:120 +0x2c\n"

		apiStackA := "goroutine 17 [running]:\n" +
			"runtime/debug.Stack()\n" +
			"\t/usr/local/go/src/runtime/debug/stack.go:26 +0x5e\n" +
			"github.com/emresimseeek/kura/internal/api.(*Server).logged.func1.1()\n" +
			"\t/build/kura/internal/api/middleware.go:89 +0x8a\n" +
			"panic({0x10a8b40?, 0x10d8a20?})\n" +
			"\t/usr/local/go/src/runtime/panic.go:792 +0x132\n" +
			"github.com/emresimseeek/kura/internal/api.handleIssues(0xc000123400, {0x1100000, 0xc000042000})\n" +
			"\t/build/kura/internal/api/issues.go:50 +0x1e\n"
		apiStackB := "goroutine 18 [running]:\n" +
			"runtime/debug.Stack()\n" +
			"\t/usr/local/go/src/runtime/debug/stack.go:26 +0x5e\n" +
			"github.com/emresimseeek/kura/internal/api.(*Server).logged.func1.1()\n" +
			"\t/build/kura/internal/api/middleware.go:89 +0x8a\n" +
			"panic({0x10a8b40?, 0x10d8a20?})\n" +
			"\t/usr/local/go/src/runtime/panic.go:792 +0x132\n" +
			"github.com/emresimseeek/kura/internal/api.handleWiki(0xc000123400, {0x1100000, 0xc000042000})\n" +
			"\t/build/kura/internal/api/wiki.go:70 +0x1e\n"

		for _, tc := range []struct {
			name, stack, want string
		}{
			{"job", jobStackA, "github.com/emresimseeek/kura/internal/service.(*Service).WatchBackups(...)"},
			{"job-sigpanic", jobStackB, "github.com/emresimseeek/kura/internal/service.(*Service).CheckVersion(...)"},
			{"mcp-1", mcpStackA, "github.com/emresimseeek/kura/internal/mcp.registerItems.func1(...)"},
			{"mcp-2", mcpStackB, "github.com/emresimseeek/kura/internal/mcp.registerItems.func2(...)"},
			{"api-1", apiStackA, "github.com/emresimseeek/kura/internal/api.handleIssues(...)"},
			{"api-2", apiStackB, "github.com/emresimseeek/kura/internal/api.handleWiki(...)"},
		} {
			_, got := scrubPanicStack(tc.stack, e.selfErr.scrubber)
			if got != tc.want {
				t.Errorf("%s: topFrame = %q, want %q", tc.name, got, tc.want)
			}
		}

		// Two panics at different places in the same background task create two issues;
		// the same panic with different pointers and goroutine number deduplicates into one.
		j1 := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "panic in background work", Task: "watching", Stack: jobStackA, At: now}))(t)
		j1dup := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "panic in background work", Task: "watching", Stack: jobStackADiffPtrs, At: now.Add(time.Second)}))(t)
		j2 := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "panic in background work", Task: "watching", Stack: jobStackB, At: now.Add(2 * time.Second)}))(t)
		if j1.Status != "created" || j1dup.Status != "updated" || j1dup.ID != j1.ID || j1dup.Count != 2 {
			t.Fatalf("same job panic with different pointers/goroutines should merge: %+v vs %+v", j1, j1dup)
		}
		if j2.Status != "created" || j2.ID == j1.ID {
			t.Fatalf("different job panic in same task must create a second issue: %+v vs %+v", j1, j2)
		}

		// Two panics at different closures in the same MCP tool create two issues.
		m1 := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "panic", Tool: "get_task", Stack: mcpStackA, At: now}))(t)
		m2 := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "panic", Tool: "get_task", Stack: mcpStackB, At: now.Add(time.Second)}))(t)
		if m1.Status != "created" || m2.Status != "created" || m2.ID == m1.ID {
			t.Fatalf("different MCP panics in same tool must create two issues: %+v vs %+v", m1, m2)
		}

		// Two panics at different handlers on the same API path create two issues.
		a1 := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "panic", Path: "/issues/1", Stack: apiStackA, At: now}))(t)
		a2 := must(e.ReportSelfError(ctx, SelfError{Source: "server", Title: "panic", Path: "/issues/1", Stack: apiStackB, At: now.Add(time.Second)}))(t)
		if a1.Status != "created" || a2.Status != "created" || a2.ID == a1.ID {
			t.Fatalf("different API panics on same path must create two issues: %+v vs %+v", a1, a2)
		}
	})
}

func TestClassifyRunnerJobDetail(t *testing.T) {
	const leak = "private-customer-secret"
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"initialize", "antigravity initialize: " + leak, "program initialize failed"},
		{"initialize opencode", "opencode initialize: " + leak, "program initialize failed"},
		{"initialize claude code", "Claude Code initialize: " + leak, "program initialize failed"},
		{"initialize codex", "codex initialize: " + leak, "program initialize failed"},
		{"unknown program initialize", "custom initialize: " + leak, ""},
		{"prefixed program initialize", "my antigravity initialize: " + leak, ""},
		{"suffix program initialize", "antigravityx initialize: " + leak, ""},

		{"session new", "antigravity session/new: " + leak, "program session start failed"},
		{"session resume", "opencode session/resume: " + leak, "program session resume failed"},
		{"session load", "antigravity session/load: " + leak, "program session resume failed"},
		{"unknown program session new", "other session/new: " + leak, ""},

		{"session prompt", "antigravity session/prompt: " + leak, "program prompt failed"},
		{"session prompt wraps rpc", "opencode session/prompt: rpc error -32603: " + leak, "program prompt failed"},
		{"session prompt context full wins", "antigravity session/prompt: rpc error -32603: prompt is too long: " + leak, "context window exceeded"},

		{"rejected model", `antigravity rejected model "private-model-id": ` + leak, "program rejected model"},
		{"rejected model unquoted", "antigravity rejected model " + leak, ""},

		{"no resume support", "opencode does not support resuming sessions", "program does not support resuming sessions"},
		{"unknown program no resume", "other does not support resuming sessions", ""},

		{"no http mcp", "antigravity does not support HTTP MCP and " + leak, "program does not support HTTP MCP"},
		{"unknown program no http mcp", "other does not support HTTP MCP and " + leak, ""},

		{"empty session id new", "antigravity session/new returned empty session id", "program returned empty session id"},
		{"empty session id resume", "opencode session/resume returned empty session id", "program returned empty session id"},
		{"empty session id load", "antigravity session/load returned empty session id", "program returned empty session id"},
		{"empty session id unknown method", "antigravity session/" + leak + " returned empty session id", ""},

		{"line too long exact", "program output line exceeds maximum length", "program output line too long"},
		{"line too long limit", "program output line exceeds maximum length (limit 16777216 bytes) " + leak, "program output line too long"},

		{"rpc error negative", "rpc error -32603: " + leak, "program rpc error -32603"},
		{"rpc error positive", "rpc error 429: " + leak, "program rpc error 429"},
		{"rpc error empty detail", "rpc error -32000:", "program rpc error -32000"},
		{"rpc error bare code", "rpc error -32601", "program rpc error -32601"},
		{"rpc error context full wins", "rpc error -32603: context_length_exceeded " + leak, "context window exceeded"},
		{"rpc error non-numeric", "rpc error " + leak + ": oops", ""},
		{"rpc error overflow", "rpc error 99999999999999999999: " + leak, ""},
		{"rpc error plus sign", "rpc error +42: " + leak, ""},
		{"rpc error leading zero", "rpc error 007: " + leak, ""},

		{"session full prompt_too_long", "error: prompt_too_long " + leak, "context window exceeded"},
		{"session full context_window_exceeded", "context_window_exceeded: " + leak, "context window exceeded"},
		{"session full context window exceeded", "context window exceeded " + leak, "context window exceeded"},
		{"session full contextwindowexceeded", "ContextWindowExceeded " + leak, "context window exceeded"},
		{"session full max context", "This model's maximum context length is 128000 tokens. " + leak, "context window exceeded"},
		{"session full input too long", "input is too long for model " + leak, "context window exceeded"},
		{"session full input token count", "input token count exceeds limit " + leak, "context window exceeded"},
		{"session full max tokens", "exceeds the maximum number of tokens " + leak, "context window exceeded"},
		{"session full exceeds window", "exceeds the context window " + leak, "context window exceeded"},

		{"exit status 1", "exit status 1", "program exited with an error"},
		{"exit status 137", "exit status 137", "program exited with an error"},
		{"exit status negative", "exit status -1", ""},
		{"exit status trailing text", "exit status 1 " + leak, ""},
		{"signal killed", "signal: killed", "program exited with an error"},
		{"signal custom", "signal: " + leak, "program exited with an error"},
		{"signal empty", "signal:", ""},

		{"server answered known code with detail", "server answered 422 git_refused: GitHub refused the pull request: Validation Failed " + leak, "server answered 422 git_refused"},
		{"server answered known code bare", "server answered 409 replaced", "server answered 409 replaced"},
		{"server answered status only", "server answered 500", "server answered 500"},
		{"server answered unknown code with detail", "server answered 422 " + leak + ": secret body", "server answered 422"},
		{"server answered unknown code bare", "server answered 422 " + leak, "server answered 422"},
		{"server answered bad status", "server answered 999 git_refused: " + leak, ""},
		{"server answered extra words no colon", "server answered 502 " + leak + " extra", ""},
		{"server answered missing code", "server answered 422 : " + leak, ""},
		{"server answered space in code", "server answered 422 bad code: " + leak, ""},
		{"server answered beats session full", "server answered 422 git_refused: context_length_exceeded " + leak, "server answered 422 git_refused"},
		{"repo detail beats session full", "push rejected: prompt is too long " + leak, "push rejected"},
		{"setup detail beats session full", "cannot create job directory: context_length_exceeded " + leak, "cannot create job directory"},

		{"unknown free text", "unexpected failure " + leak, ""},
		{"empty", "   ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyRunnerJobDetail(tc.raw)
			if got != tc.want {
				t.Fatalf("classifyRunnerJobDetail(%q) = %q, want %q", tc.raw, got, tc.want)
			}
			for _, bad := range []string{leak, "private-model-id", "Validation Failed", "GitHub refused", "16777216"} {
				if strings.Contains(got, bad) {
					t.Errorf("classifyRunnerJobDetail(%q) leaked %q in %q", tc.raw, bad, got)
				}
			}
		})
	}
}

func TestClassifyRunnerGitActionDetail(t *testing.T) {
	const leak = "private-customer-secret"
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"fixed unknown git action", "unknown git action", "unknown git action"},
		{"fixed invalid read token", "invalid read token", "invalid read token"},
		{"fixed push token callback", "push token callback is required", "push token callback is required"},
		{"fixed merge-tree result", "unexpected merge-tree result", "unexpected merge-tree result"},
		{"fixed merge commit id", "unexpected merge commit id", "unexpected merge commit id"},
		{"fixed remote branch not found", "remote branch was not found", "remote branch was not found"},
		{"fixed remote branch moved check", "remote branch moved since last check", "remote branch moved since last check"},
		{"fixed remote branch moved push", "remote branch moved before push", "remote branch moved before push"},
		{"fixed proxy blocked", "runner stopped sending requests after repeated 401/403 answers from something in front of Kura", "runner stopped sending requests after repeated 401/403 answers from something in front of Kura"},

		{"git not found", `git not found: exec: "git": executable file not found in $PATH ` + leak, "git not found"},
		{"git rev-parse failed", "git rev-parse: exit status 128: fatal: " + leak, "git rev-parse failed"},
		{"git rev-parse timed out", "git rev-parse: context deadline exceeded", "git rev-parse timed out"},
		{"git rev-parse canceled", "git rev-parse: context canceled", "git rev-parse canceled"},
		{"git init failed", "git init: exit status 1: " + leak, "git init failed"},
		{"git init timed out", "git init: context deadline exceeded", "git init timed out"},
		{"git merge-base failed", "git merge-base: exit status 128: " + leak, "git merge-base failed"},
		{"git merge-base canceled", "git merge-base: context canceled", "git merge-base canceled"},
		{"git merge-tree failed", "git merge-tree: exit status 128: fatal: " + leak, "git merge-tree failed"},
		{"git merge-tree fake timeout in stderr", "git merge-tree: exit status 128: context deadline exceeded " + leak, "git merge-tree failed"},
		{"git merge-tree wrapped timeout", "git merge-tree: git merge-tree: context deadline exceeded: " + leak, "git merge-tree timed out"},
		{"git merge-tree wrapped timeout bare", "git merge-tree: git merge-tree: context deadline exceeded:", "git merge-tree timed out"},
		{"git merge-tree wrapped cancel", "git merge-tree: git merge-tree: context canceled: " + leak, "git merge-tree canceled"},
		{"git merge-tree direct timeout", "git merge-tree: context deadline exceeded", "git merge-tree timed out"},
		{"git merge-tree git not found", "git merge-tree: git not found: " + leak, "git not found"},
		{"git commit-tree failed", "git commit-tree: exit status 128: " + leak, "git commit-tree failed"},
		{"git commit-tree timed out", "git commit-tree: context deadline exceeded", "git commit-tree timed out"},
		{"git fetch failed", "git fetch: exit status 128: fatal: bad object " + leak, "git fetch failed"},
		{"git fetch fake timeout in stderr", "git fetch: exit status 128: context deadline exceeded", "git fetch failed"},
		{"git fetch timed out", "git fetch: context deadline exceeded", "git fetch timed out"},
		{"git fetch canceled", "git fetch: context canceled", "git fetch canceled"},
		{"git push timed out", "git push: context deadline exceeded", "git push timed out"},
		{"git push canceled", "git push: context canceled", "git push canceled"},
		{"git push failed", "git push: exit status 1: " + leak, "git push failed"},
		{"git unknown verb", "git " + leak + ": oops", ""},
		{"git fetch without colon", "git fetch failed for " + leak, ""},

		{"unexpected commit id", "unexpected commit id for refs/heads/" + leak, "unexpected commit id"},
		{"default branch missing", `default branch "` + leak + `" not found on remote`, "default branch not found on remote"},
		{"default branch missing unclosed", `default branch "` + leak + ` not found on remote`, ""},

		{"repo remote unreachable", "remote unreachable: git ls-remote: exit status 128: " + leak, "remote unreachable"},
		{"repo push rejected", "push rejected: git push: exit status 1: " + leak, "push rejected"},
		{"repo tampered", "repository or worktree metadata was altered: " + leak, "repository or worktree metadata was altered"},
		{"repo invalid name", "invalid repository or branch name: " + leak, "invalid repository or branch name"},
		{"repo invalid url", "invalid clone URL: " + leak, "invalid clone URL"},
		{"repo invalid token", "invalid git token", "invalid git token"},

		{"server answered wrong_state", "server answered 409 wrong_state: The pull request moved since this action was queued", "server answered 409 wrong_state"},
		{"server answered git_down", "server answered 502 git_down: GitHub did not answer " + leak, "server answered 502 git_down"},
		{"server answered git_account_gone", "server answered 409 git_account_gone: " + leak, "server answered 409 git_account_gone"},
		{"server answered git_missing", "server answered 409 git_missing: " + leak, "server answered 409 git_missing"},
		{"server answered redirect", "server answered 302 redirect: unexpected redirect from server", "server answered 302 redirect"},
		{"server answered unknown code", "server answered 500 " + leak + ": secret", "server answered 500"},
		{"server answered status only", "server answered 503", "server answered 503"},
		{"server answered bad status", "server answered 999 git_down: " + leak, ""},

		{"proxy answered 403", "something in front of Kura answered 403, not Kura itself: a proxy, CDN or firewall may refuse the address of this machine", "something in front of Kura answered 403"},
		{"proxy answered 502 with extra", "something in front of Kura answered 502, not Kura itself: " + leak, "something in front of Kura answered 502"},
		{"proxy answered bare status", "something in front of Kura answered 401", "something in front of Kura answered 401"},
		{"proxy answered bad status", "something in front of Kura answered 999, not Kura itself", ""},
		{"proxy answered leading zero", "something in front of Kura answered 0403, not Kura itself", ""},
		{"proxy answered extra without comma", "something in front of Kura answered 403 " + leak, ""},
		{"proxy answered unexpected comma tail", "something in front of Kura answered 403, " + leak, ""},

		{"invalid response from git-actions", "invalid response from /git-actions/act-" + leak + "/git: invalid character 'x' " + leak, "invalid response from server"},
		{"invalid response other path", "invalid response from /jobs/" + leak + "/git: oops", ""},
		{"server request timed out", `Post "https://` + leak + `/api/v1/runner/git-actions/1/git": context deadline exceeded`, "server request timed out"},
		{"server request timed out client timeout", `Post "https://` + leak + `/api/v1/runner/git-actions/1/git": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`, "server request timed out"},
		{"server request canceled", `Post "http://127.0.0.1:8080/api/v1/runner/git-actions/` + leak + `/git": context canceled`, "server request canceled"},
		{"server request connection refused", `Post "https://` + leak + `/api/v1/runner/git-actions/1/git": dial tcp 192.0.2.10:443: connect: connection refused`, "server request failed"},
		{"server request connection reset", `Post "https://` + leak + `/api/v1/runner/git-actions/1/git": read tcp 10.0.0.5:43210->192.0.2.10:443: read: connection reset by peer`, "server request failed"},
		{"server request eof", `Post "https://` + leak + `/api/v1/runner/git-actions/1/git": EOF`, "server request failed"},
		{"server request dns failure", `Post "https://` + leak + `/api/v1/runner/git-actions/1/git": dial tcp: lookup example.invalid: no such host`, "server request failed"},
		{"server request tls failure", `Post "https://` + leak + `/api/v1/runner/git-actions/1/git": tls: failed to verify certificate: ` + leak, "server request failed"},
		{"server request malformed without separator", `Post "https://` + leak + `/api/v1/runner/git-actions/1/git"`, ""},
		{"server request non-http scheme", `Post "httpd://` + leak + `/api/v1/runner/git-actions/1/git": connection refused`, ""},
		{"server body read timed out", "context deadline exceeded", "server request timed out"},
		{"server body read client timeout", "context deadline exceeded (Client.Timeout or context cancellation while reading body)", "server request timed out"},
		{"server body read canceled", "context canceled", "server request canceled"},
		{"server body read unexpected eof", "unexpected EOF", "server response truncated"},
		{"server body read tcp reset", "read tcp 10.0.0.5:43210->192.0.2.10:443: read: connection reset by peer", "server response read failed"},
		{"server body read tcp4 reset", "read tcp4 10.0.0.5:43210->192.0.2.10:443: connection reset by peer", "server response read failed"},
		{"server body read tcp6 timeout", "read tcp6 [2001:db8::1]:43210->[2001:db8::2]:443: i/o timeout", "server request timed out"},
		{"server body read tcp without separator", "read tcp " + leak, ""},

		{"fs no space left", "mkdir /data/" + leak + "/sync/fetch-1: no space left on device", "no space left on device"},
		{"fs disk quota exceeded", "write /data/" + leak + "/repos/app.git/.tmp-1: disk quota exceeded", "disk quota exceeded"},
		{"fs permission denied", "openat /data/" + leak + "/repos/app.git/config: permission denied", "permission denied"},
		{"fs read-only file system", "mkdir /data/" + leak + "/repos/org: read-only file system", "read-only file system"},
		{"fs too many open files", "lstat /data/" + leak + "/repos/app.git: too many open files", "too many open files"},
		{"fs too many open files in system", "open /data/" + leak + "/repos/app.git: too many open files in system", "too many open files in system"},
		{"fs input/output error", "sync /data/" + leak + "/repos/app.git/.tmp-1: input/output error", "input/output error"},
		{"fs operation not permitted", "chmod /data/" + leak + "/sync/fetch-1: operation not permitted", "operation not permitted"},
		{"fs directory not empty", "rename /data/" + leak + "/sync/fetch-1 /data/" + leak + "/repos/app.git: directory not empty", "directory not empty"},
		{"fs cross-device link", "rename /data/" + leak + "/sync/fetch-1 /data/" + leak + "/repos/app.git: invalid cross-device link", "invalid cross-device link"},
		{"fs file exists", "openat /data/" + leak + "/repos/app.git/.tmp-1: file exists", "file exists"},
		{"fs no such file", "open /data/" + leak + "/repos/app.git: no such file or directory", "no such file or directory"},
		{"fs not a directory", "lstat /data/" + leak + "/repos/app.git/config: not a directory", "not a directory"},
		{"fs is a directory", "openat /data/" + leak + "/repos/app.git/config: is a directory", "is a directory"},
		{"fs file name too long", "mkdir /data/" + leak + "/repos/app.git: file name too long", "file name too long"},
		{"fs bare error", "no space left on device", "no space left on device"},
		{"fs suffix with trailing text", "mkdir /data/" + leak + "/sync/fetch-1: no space left on device extra", ""},
		{"fs suffix without colon", "unexpected failure no space left on device", ""},
		{"fs git prefix takes precedence", "git fetch: exit status 128: /data/" + leak + ": permission denied", "git fetch failed"},
		{"fs repo prefix takes precedence", "remote unreachable: mkdir /data/" + leak + ": read-only file system", "remote unreachable"},
		{"fs server request takes precedence", `Post "https://` + leak + `/api/v1/runner/git-actions/1/git": permission denied`, "server request failed"},

		{"unknown free text", "unexpected failure " + leak, ""},
		{"empty", "   ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyRunnerGitActionDetail(tc.raw)
			if got != tc.want {
				t.Fatalf("classifyRunnerGitActionDetail(%q) = %q, want %q", tc.raw, got, tc.want)
			}
			for _, bad := range []string{leak, "refs/heads/", "bad object", "invalid character", "127.0.0.1", "10.0.0.5", "192.0.2.10", "2001:db8::", "example.invalid", "/data/", "fetch-1", "app.git"} {
				if strings.Contains(got, bad) {
					t.Errorf("classifyRunnerGitActionDetail(%q) leaked %q in %q", tc.raw, bad, got)
				}
			}
		})
	}
}

func TestSelfErrorsRunnerGitActionRaces(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		e.Version = "2.6.0"
		f := setupReportsProjectForSelfErrors(t, e)
		f.now = now
		e.clock = func() time.Time { return now }
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(false), AgentsFollow: ptr(followAlways)}))(t)

		fake := githubtest.New()
		e.HTTP = fake.Client()
		ghRepo := fake.NewRepo("nova-works/app", true)
		ghApp := fake.NewApp("nova-works")
		instID := ghApp.Install(ghRepo)
		_, repoID, _ := e.connected(ghApp, instID, ghRepo)

		formatTokenErr := func(t *testing.T, err error) string {
			t.Helper()
			if err == nil {
				t.Fatal("expected RunnerGitActionToken refusal")
			}
			st, code, msg := StatusOf(err)
			if st == 0 || code == "" {
				t.Fatalf("unexpected error shape: st=%d code=%q err=%v", st, code, err)
			}
			return fmt.Sprintf("server answered %d %s: %s", st, code, msg)
		}

		// Create a queued issue, PR, and push record so RunnerGitActionToken exercises each refusal.
		insertAction := func(issueID string, prNum int64, branch, expectedHead string) string {
			t.Helper()
			actID := store.NewID()
			e.sql(`INSERT INTO runner_git_actions (id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, 'follow', ?, 'main', ?, 'def5678', 'sent', ?, ?, ?)`,
				actID, f.runner.ID, repoID, e.p.ID, issueID, f.bot.UserID, prNum, branch, expectedHead, now.UnixMilli(), now.UnixMilli(), now.UnixMilli())
			return actID
		}
		insertPR := func(issueID string, prNum int64, branch, head, state string) {
			t.Helper()
			e.sql(`INSERT INTO git_changes (id, repo_id, number, state, title, url, branch, base, head, author, fork, created_at, changed_at)
				VALUES (?, ?, ?, ?, 'Change', 'https://github.com/nova-works/app/pull/1', ?, 'main', ?, 'bot', FALSE, ?, ?)`,
				store.NewID(), repoID, prNum, state, branch, head, now.UnixMilli(), now.UnixMilli())
			e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, head_sha, created_at)
				VALUES (?, ?, ?, ?, ?, ?)`,
				repoID, prNum, issueID, branch, head, now.UnixMilli())
		}
		insertPush := func(issueID string, prNum int64, head string) {
			t.Helper()
			e.sql(`INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
				VALUES (?, ?, ?, ?, ?, ?)`,
				issueID, repoID, prNum, head, f.bot.UserID, now.UnixMilli())
		}
		assertActionFailed := func(t *testing.T, actID, wantDetail string) {
			t.Helper()
			var row struct {
				State  string `db:"state"`
				Detail string `db:"detail"`
			}
			e.ok(e.DB.Q().Get(ctx, &row, `SELECT state, detail FROM runner_git_actions WHERE id = ?`, actID))
			if row.State != "failed" || row.Detail != wantDetail {
				t.Fatalf("action %s = (%q, %q), want (\"failed\", %q)", actID, row.State, row.Detail, wantDetail)
			}
		}

		// 1. Expected normal races produce no error issue, while the row stays failed with its stored detail.
		// Case 1a: issue no longer open.
		isClosed := e.issue("Resolved issue", IssueInput{AssigneeID: &f.bot.UserID})
		brClosed := "kura/" + strings.ToLower(isClosed.Key)
		insertPR(isClosed.ID, 10, brClosed, "aaa1111", "open")
		insertPush(isClosed.ID, 10, "aaa1111")
		actIssueClosed := insertAction(isClosed.ID, 10, brClosed, "aaa1111")
		doneStatus := e.p.status("Done")
		must(e.UpdateIssue(ctx, e.owner, isClosed.ID, IssueInput{StatusID: &doneStatus}))(t)
		_, err := e.RunnerGitActionToken(ctx, f.ra, actIssueClosed, RunnerGitActionTokenInput{For: "read"})
		detailIssueClosed := formatTokenErr(t, err)
		if want := "server answered 409 wrong_state: The issue is not open for automated updates"; detailIssueClosed != want {
			t.Fatalf("got %q, want %q", detailIssueClosed, want)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, actIssueClosed, RunnerGitActionResultInput{Status: "failed", Detail: detailIssueClosed}))
		assertActionFailed(t, actIssueClosed, detailIssueClosed)

		// Case 1b: pull request closed.
		isPRClosed := e.issue("PR closed", IssueInput{AssigneeID: &f.bot.UserID})
		brPRClosed := "kura/" + strings.ToLower(isPRClosed.Key)
		insertPR(isPRClosed.ID, 11, brPRClosed, "bbb2222", "closed")
		insertPush(isPRClosed.ID, 11, "bbb2222")
		actPRClosed := insertAction(isPRClosed.ID, 11, brPRClosed, "bbb2222")
		_, err = e.RunnerGitActionToken(ctx, f.ra, actPRClosed, RunnerGitActionTokenInput{For: "read"})
		detailPRClosed := formatTokenErr(t, err)
		if want := "server answered 409 wrong_state: The pull request is closed or from a fork"; detailPRClosed != want {
			t.Fatalf("got %q, want %q", detailPRClosed, want)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, actPRClosed, RunnerGitActionResultInput{Status: "failed", Detail: detailPRClosed}))
		assertActionFailed(t, actPRClosed, detailPRClosed)

		// Case 1c: pull request moved since queued.
		isPRMoved := e.issue("PR moved", IssueInput{AssigneeID: &f.bot.UserID})
		brPRMoved := "kura/" + strings.ToLower(isPRMoved.Key)
		insertPR(isPRMoved.ID, 12, brPRMoved, "ccc3333", "open")
		insertPush(isPRMoved.ID, 12, "ccc0000")
		actPRMoved := insertAction(isPRMoved.ID, 12, brPRMoved, "ccc0000")
		_, err = e.RunnerGitActionToken(ctx, f.ra, actPRMoved, RunnerGitActionTokenInput{For: "read"})
		detailPRMoved := formatTokenErr(t, err)
		if want := "server answered 409 wrong_state: The pull request moved since this action was queued"; detailPRMoved != want {
			t.Fatalf("got %q, want %q", detailPRMoved, want)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, actPRMoved, RunnerGitActionResultInput{Status: "failed", Detail: detailPRMoved}))
		assertActionFailed(t, actPRMoved, detailPRMoved)

		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 0 {
			t.Fatalf("expected 0 error issues for normal token races, got %d", n)
		}

		// 2. Non-race wrong_state refusals MUST still create an error issue.
		// Case 2a: pull request head not pushed by an agent.
		isNoPush := e.issue("Head not pushed", IssueInput{AssigneeID: &f.bot.UserID})
		brNoPush := "kura/" + strings.ToLower(isNoPush.Key)
		insertPR(isNoPush.ID, 13, brNoPush, "ddd4444", "open")
		actNoPush := insertAction(isNoPush.ID, 13, brNoPush, "ddd4444")
		_, err = e.RunnerGitActionToken(ctx, f.ra, actNoPush, RunnerGitActionTokenInput{For: "push"})
		detailNoPush := formatTokenErr(t, err)
		if want := "server answered 409 wrong_state: The pull request head was not pushed by an agent"; detailNoPush != want {
			t.Fatalf("got %q, want %q", detailNoPush, want)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, actNoPush, RunnerGitActionResultInput{Status: "failed", Detail: detailNoPush}))
		assertActionFailed(t, actNoPush, detailNoPush)

		// Case 2b: wrong branch (PR keeps issue branch, action asks for a different branch).
		isBadBranch := e.issue("Wrong branch", IssueInput{AssigneeID: &f.bot.UserID})
		brBadBranch := "kura/" + strings.ToLower(isBadBranch.Key)
		insertPR(isBadBranch.ID, 14, brBadBranch, "eee5555", "open")
		insertPush(isBadBranch.ID, 14, "eee5555")
		actBadBranch := insertAction(isBadBranch.ID, 14, "kura/other-branch", "eee5555")
		_, err = e.RunnerGitActionToken(ctx, f.ra, actBadBranch, RunnerGitActionTokenInput{For: "push"})
		detailBadBranch := formatTokenErr(t, err)
		if want := "server answered 409 wrong_state: The branch does not match the branch Kura keeps for this issue"; detailBadBranch != want {
			t.Fatalf("got %q, want %q", detailBadBranch, want)
		}
		e.ok(e.RunnerGitActionResult(ctx, f.ra, actBadBranch, RunnerGitActionResultInput{Status: "failed", Detail: detailBadBranch}))
		assertActionFailed(t, actBadBranch, detailBadBranch)

		// 3. Another server answered failure creates an error issue with its class in the title and no leaked detail.
		actDown := insertAction(isBadBranch.ID, 15, "kura/other-branch", "fff6666")
		detailDown := "server answered 502 git_down: GitHub did not answer private-secret-token"
		e.ok(e.RunnerGitActionResult(ctx, f.ra, actDown, RunnerGitActionResultInput{Status: "failed", Detail: detailDown}))
		assertActionFailed(t, actDown, detailDown)

		if n := e.count(`SELECT COUNT(*) FROM error_issues`); n != 2 {
			t.Fatalf("expected 2 error issues (wrong_state + git_down), got %d", n)
		}
		var rows []struct {
			Title string `db:"title"`
			Desc  string `db:"description"`
			Count int64  `db:"count"`
		}
		e.ok(e.DB.Q().Select(ctx, &rows, `SELECT i.title, i.description, ei.count FROM issues i JOIN error_issues ei ON ei.issue_id = i.id ORDER BY i.title`))
		var sawWrongState, sawGitDown bool
		for _, r := range rows {
			txt := r.Title + "\n" + r.Desc
			for _, bad := range []string{"private-secret-token", "not pushed by an agent", "does not match the branch"} {
				if strings.Contains(txt, bad) {
					t.Errorf("error issue leaked %q in:\n%s", bad, txt)
				}
			}
			switch {
			case strings.Contains(r.Title, "server answered 409 wrong_state") && r.Count == 2:
				sawWrongState = true
			case strings.Contains(r.Title, "server answered 502 git_down") && r.Count == 1:
				sawGitDown = true
			default:
				t.Errorf("unexpected error issue row: %+v", r)
			}
		}
		if !sawWrongState || !sawGitDown {
			t.Fatalf("missing expected error issues: wrongState=%v gitDown=%v rows=%+v", sawWrongState, sawGitDown, rows)
		}
	})
}

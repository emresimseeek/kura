package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

func newWakeConnection(t *testing.T, e *env, owner Actor, name string, projects ...string) (APIKey, Actor, WakeKeyCreated, WakeActor) {
	t.Helper()
	ctx := t.Context()
	prog := e.agent(owner, name)
	keyRow, keyTok, err := e.CreateAPIKey(ctx, owner, APIKeyInput{
		UserID:     prog.UserID,
		Name:       name + " Key",
		Scopes:     []string{ScopeRead, ScopeWrite},
		ProjectIDs: projects,
	})
	if err != nil {
		t.Fatal(err)
	}
	keyActor, err := e.KeyActor(ctx, keyTok, "mcp", "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	wk, err := e.CreateWakeKey(ctx, owner, keyRow.ID)
	if err != nil {
		t.Fatal(err)
	}
	wa, err := e.WakeKeyActor(ctx, wk.Token, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	return keyRow, keyActor, wk, wa
}

func TestNormalizeWakeRepo(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://user:secret@github.com/Nova-Works/Rocket.git?ref=main#frag", "github.com/nova-works/rocket"},
		{"https://token@github.com/nova-works/rocket/", "github.com/nova-works/rocket"},
		{"https://GitHub.COM./Nova-Works/Rocket.git", "github.com/nova-works/rocket"},
		{"git@github.com:nova-works/rocket.git", "github.com/nova-works/rocket"},
		{"ssh://git@github.com:22/nova-works/rocket.git", "github.com/nova-works/rocket"},
		{"https://gitlab.example.com:8443/Group-A/Team/App.git", "gitlab.example.com/group-a/team/app"},
		{"git@gitlab.example.com:group-b/team/app.git", "gitlab.example.com/group-b/team/app"},
		{"https://user:bad%zz@gitlab.com/Acme/App.git?tok=1", "gitlab.com/acme/app"},
		{"ssh://git@[::1]:22/acme/app.git", "[::1]/acme/app"},
		{"git@github-work:Acme/App.git", "acme/app"},
		{"ssh://git@github-work:22/acme/app.git", "acme/app"},
		{"https://localhost:3000/acme/app.git", "acme/app"},
		{"github.com/nova-works/rocket", "github.com/nova-works/rocket"},
		{"nova-works/rocket", "nova-works/rocket"},
		{"group-a/team/app", "group-a/team/app"},
		{"my.org/app", "my.org/app"},
		{"file:///tmp/acme/app.git", ""},
		{"https://github.com/onlyone", ""},
		{"https://github.com/onlyone.git", ""},
		{"acme/../other/app", ""},
		{"", ""},
		{"not-a-repo", ""},
		{strings.Repeat("a", wakeMaxRepoLen+1), ""},
	}
	for _, tc := range cases {
		if got := normalizeWakeRepo(tc.in); got != tc.want {
			t.Errorf("normalizeWakeRepo(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWakeKeyLifecycleAndIsolation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		keyRow, _, wk, _ := newWakeConnection(t, e, alice, "AliceClient")

		if !strings.HasPrefix(wk.Token, WakeKeyPrefix) {
			t.Fatalf("expected wake prefix, got %q", wk.Prefix)
		}
		// Wake keys are never accepted as regular API keys or OAuth access tokens.
		if _, err := e.KeyActor(ctx, wk.Token, "api", "192.0.2.1"); statusOf(err) != http.StatusUnauthorized {
			t.Fatalf("KeyActor accepted wake key: %v", err)
		}
		if _, err := e.OAuthAccessActor(ctx, wk.Token, "192.0.2.1"); statusOf(err) != http.StatusUnauthorized {
			t.Fatalf("OAuthAccessActor accepted wake key: %v", err)
		}

		// API keys and non-owners cannot manage wake keys.
		apiOnly := e.key(alice, "", []string{ScopeRead, ScopeWrite})
		e.refused(skip(e.CreateWakeKey(ctx, apiOnly, keyRow.ID)), "session_required")
		e.refused(skip(e.WakeKeyStatus(ctx, apiOnly, keyRow.ID)), "session_required")
		e.refused(e.DeleteWakeKey(ctx, apiOnly, keyRow.ID), "session_required")
		e.refused(skip(e.CreateWakeKey(ctx, bob, keyRow.ID)), "not_found")
		e.refused(skip(e.WakeKeyStatus(ctx, bob, keyRow.ID)), "not_found")
		e.refused(e.DeleteWakeKey(ctx, bob, keyRow.ID), "not_found")

		st := must(e.WakeKeyStatus(ctx, alice, keyRow.ID))(t)
		if !st.Exists || deref(st.Prefix) != wk.Prefix {
			t.Fatalf("unexpected wake status: %+v", st)
		}

		// Revoking the parent connection invalidates the wake key immediately.
		must(0, e.RevokeAPIKey(ctx, alice, keyRow.ID))(t)
		if _, err := e.WakeKeyActor(ctx, wk.Token, "192.0.2.1"); statusOf(err) != http.StatusUnauthorized {
			t.Fatalf("expected revoked connection to reject wake key, got %v", err)
		}
	})
}

func TestWakePollScenarios(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			e.clock = time.Now
			e.wakePollTimeout = 5 * time.Second
			alice := e.join("Alice", "member")
			asker := e.agent(alice, "Asker")
			is1 := e.issue("First", IssueInput{AssigneeID: &asker.UserID})
			_, mcpActor, _, wa := newWakeConnection(t, e, alice, "Client")
			const repoURL = "github.com/nova-works/poll"
			e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-poll', ?, ?, ?)`, e.p.ID, repoURL, store.Now())

			// 1. Timeout returns empty when nothing arrives.
			waitSec := int64(2)
			out, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-timeout", Repo: repoURL, WaitSeconds: &waitSec})
			if err != nil || len(out.Items) != 0 || out.Count != 0 || out.Replaced {
				t.Fatalf("timeout result = %+v, err = %v", out, err)
			}

			// 2. Two idle sessions wait at once; a new question wakes exactly one.
			type pollRes struct {
				out WakePollOutput
				err error
			}
			ch1 := make(chan pollRes, 1)
			ch2 := make(chan pollRes, 1)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s1", Repo: repoURL, WaitSeconds: &waitSec})
				ch1 <- pollRes{res, err}
			}()
			synctest.Wait()
			time.Sleep(100 * time.Millisecond)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s2", Repo: repoURL, WaitSeconds: &waitSec})
				ch2 <- pollRes{res, err}
			}()
			synctest.Wait()

			q1 := must(e.AskQuestion(ctx, asker, is1.ID, QuestionInput{Body: "Which way?", Options: twoWays, ToUserID: alice.UserID}))(t)
			synctest.Wait()

			r2 := <-ch2
			if r2.err != nil || r2.out.Count != 1 || r2.out.Items[0].ID != q1.ID || r2.out.Items[0].Key != is1.Key {
				t.Fatalf("expected newer session s2 to wake for %s, got %+v err=%v", is1.Key, r2.out, r2.err)
			}
			// s1 did not wake for the same item and finishes empty on timeout.
			r1 := <-ch1
			if r1.err != nil || r1.out.Count != 0 {
				t.Fatalf("expected s1 to stay silent, got %+v err=%v", r1.out, r1.err)
			}

			// 3. Hook claim leaves held_until NULL so MCP notice can still open the item.
			var row struct {
				HeldUntil *int64 `db:"held_until"`
				WokenAt   *int64 `db:"woken_at"`
			}
			if err := e.DB.Q().Get(ctx, &row, `SELECT held_until, woken_at FROM mailbox_items WHERE user_id = ? AND item = ?`, alice.UserID, questionMailItem(q1.ID, 0)); err != nil {
				t.Fatal(err)
			}
			if row.HeldUntil != nil || row.WokenAt == nil {
				t.Fatalf("expected held_until=nil and woken_at set, got held=%v woken=%v", row.HeldUntil, row.WokenAt)
			}
			if notice := e.WaitingQuestionsNotice(ctx, mcpActor, "", "codex", e.p.ID); !strings.Contains(notice, is1.Key) {
				t.Fatalf("expected woken MCP session to still see %s, got %q", is1.Key, notice)
			}

			// 4. Server restart (new Service on same DB): already-woken item never wakes again.
			restarted, err := New(e.DB, config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", SecretKey: e.Cfg.SecretKey},
				slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
			if err != nil {
				t.Fatal(err)
			}
			restarted.clock = time.Now
			restarted.wakePollTimeout = 5 * time.Second
			zero := int64(0)
			out, err = restarted.PollWake(ctx, wa, WakePollInput{SessionID: "s-after-restart", Repo: repoURL, WaitSeconds: &zero})
			if err != nil || out.Count != 0 {
				t.Fatalf("expected already-woken item not to re-wake after restart, got %+v err=%v", out, err)
			}

			// 5. Question answered before waiter checks never wakes the session.
			is2 := e.issue("Second", IssueInput{AssigneeID: &asker.UserID})
			q2 := must(e.AskQuestion(ctx, asker, is2.ID, QuestionInput{Body: "Quick?", Options: twoWays, ToUserID: alice.UserID}))(t)
			must(e.AnswerQuestion(ctx, alice, q2.ID, "Yes"))(t)
			chAns := make(chan pollRes, 1)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-answered", Repo: repoURL, WaitSeconds: &waitSec})
				chAns <- pollRes{res, err}
			}()
			synctest.Wait()
			e.waiting.dropOwners(alice.UserID)
			e.mailbox.wake(alice.UserID)
			synctest.Wait()
			rAns := <-chAns
			if rAns.err != nil || rAns.out.Count != 0 {
				t.Fatalf("answered question woke waiter: %+v err=%v", rAns.out, rAns.err)
			}

			// 6. Newer poll for the same session replaces the old one.
			chOld := make(chan pollRes, 1)
			chNew := make(chan pollRes, 1)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-same", Repo: repoURL, WaitSeconds: &waitSec})
				chOld <- pollRes{res, err}
			}()
			synctest.Wait()
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-same", Repo: repoURL, WaitSeconds: &waitSec})
				chNew <- pollRes{res, err}
			}()
			synctest.Wait()
			rOld := <-chOld
			if rOld.err != nil || !rOld.out.Replaced || rOld.out.Count != 0 {
				t.Fatalf("expected replaced=true for old poll, got %+v err=%v", rOld.out, rOld.err)
			}
			rNew := <-chNew
			if rNew.err != nil || rNew.out.Replaced {
				t.Fatalf("expected new poll to finish normally, got %+v err=%v", rNew.out, rNew.err)
			}

			// 7. Ending the connection while waiting immediately stops the poll with 401.
			chRev := make(chan pollRes, 1)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-revoked", Repo: repoURL, WaitSeconds: &waitSec})
				chRev <- pollRes{res, err}
			}()
			synctest.Wait()
			must(0, e.RevokeAPIKey(ctx, alice, wa.ConnectionID))(t)
			synctest.Wait()
			rRev := <-chRev
			if statusOf(rRev.err) != http.StatusUnauthorized {
				t.Fatalf("expected 401 when connection ends while waiting, got %+v err=%v", rRev.out, rRev.err)
			}
		})
	})
}

func TestWakePrefersProjectRepository(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			e.clock = time.Now
			e.wakePollTimeout = 5 * time.Second
			alice := e.join("Alice", "member")
			asker := e.agent(alice, "Asker")
			is := e.issue("RepoTask", IssueInput{AssigneeID: &asker.UserID})

			nowMs := store.Now()
			e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state, state_at, created_at)
				VALUES ('ga-wake', ?, 'token', 99, 'acct', 'sec', 'ok', ?, ?)`, e.ws.ID, nowMs, nowMs)
			e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at)
				VALUES ('gr-wake', ?, 'ga-wake', 100, 'nova-works/rocket', 'main', ?, ?)`, e.ws.ID, nowMs, nowMs)
			e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled, enabled_at, created_at)
				VALUES ('pr-wake', ?, 'gr-wake', TRUE, ?, ?)`, e.p.ID, nowMs, nowMs)

			_, _, _, wa := newWakeConnection(t, e, alice, "Client")
			waitSec := int64(2)

			type pollRes struct {
				out WakePollOutput
				err error
			}
			chRepo := make(chan pollRes, 1)
			chOther := make(chan pollRes, 1)

			// Session in matching repository starts earlier (older last_active_at), with credentials in URL.
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{
					SessionID:   "s-repo",
					Repo:        "https://user:token@github.com/nova-works/rocket.git",
					WaitSeconds: &waitSec,
				})
				chRepo <- pollRes{res, err}
			}()
			synctest.Wait()

			// Session in a different repository is more recently active.
			time.Sleep(500 * time.Millisecond)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{
					SessionID:   "s-other",
					Repo:        "https://github.com/nova-works/other.git",
					WaitSeconds: &waitSec,
				})
				chOther <- pollRes{res, err}
			}()
			synctest.Wait()

			q := must(e.AskQuestion(ctx, asker, is.ID, QuestionInput{Body: "Deploy now?", Options: twoWays, ToUserID: alice.UserID}))(t)
			synctest.Wait()

			rRepo := <-chRepo
			if rRepo.err != nil || rRepo.out.Count != 1 || rRepo.out.Items[0].ID != q.ID {
				t.Fatalf("expected repo-matching session to win, got %+v err=%v", rRepo.out, rRepo.err)
			}
			rOther := <-chOther
			if rOther.err != nil || rOther.out.Count != 0 {
				t.Fatalf("expected non-matching newer session to stay quiet, got %+v err=%v", rOther.out, rOther.err)
			}

			// Verify credentials were stripped from wake_sessions storage.
			var storedRepo string
			if err := e.DB.Q().Get(ctx, &storedRepo, `SELECT repo FROM wake_sessions WHERE session_id = 's-repo'`); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(storedRepo, "token") || strings.Contains(storedRepo, "user") || storedRepo != "github.com/nova-works/rocket" {
				t.Fatalf("unexpected stored repo %q", storedRepo)
			}
		})
	})
}

func TestWakeContextCancelAndExpiry(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			e.clock = time.Now
			alice := e.join("Alice", "member")
			keyRow, _, wk, wa := newWakeConnection(t, e, alice, "ExpiringClient")
			exp := time.Now().Add(1 * time.Second).UnixMilli()
			e.sql(`UPDATE api_keys SET expires_at = ? WHERE id = ?`, exp, keyRow.ID)
			wa = must(e.WakeKeyActor(ctx, wk.Token, "192.0.2.1"))(t)

			// Context cancellation returns immediately.
			cctx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() {
				_, err := e.PollWake(cctx, wa, WakePollInput{SessionID: "s-cancel"})
				done <- err
			}()
			synctest.Wait()
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}

			// Expiring while waiting stops the poll with 401.
			waitSec := int64(5)
			_, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-exp", WaitSeconds: &waitSec})
			if statusOf(err) != http.StatusUnauthorized {
				t.Fatalf("expected 401 on expiry while waiting, got %v", err)
			}
		})
	})
}

func statusOf(err error) int {
	code, _, _ := StatusOf(err)
	return code
}

func TestWakeInboxUsesMailItemAndMatchesRepo(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		nowMs := store.Now()

		// Project repo for e.p.ID so inbox items resolve project_id from notifications JOIN events.
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state, state_at, created_at)
			VALUES ('ga-in', ?, 'token', 101, 'acct', 'sec', 'ok', ?, ?)`, e.ws.ID, nowMs, nowMs)
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at)
			VALUES ('gr-in', ?, 'ga-in', 102, 'nova-works/inbox-repo', 'main', ?, ?)`, e.ws.ID, nowMs, nowMs)
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled, enabled_at, created_at)
			VALUES ('pr-in', ?, 'gr-in', TRUE, ?, ?)`, e.p.ID, nowMs, nowMs)

		otherProj := e.project("Other", "OTH")
		progRow, _, _, wa := newWakeConnection(t, e, alice, "InboxClient")
		_, _, _, limWA := newWakeConnection(t, e, alice, "LimitedClient", otherProj.ID)

		is := e.issue("Answered", IssueInput{})
		q := must(e.AskQuestion(ctx, Actor{UserID: progRow.UserID, Kind: "agent", AgentID: progRow.UserID, Via: "mcp", KeyID: progRow.ID, Scopes: []string{ScopeRead, ScopeWrite}}, is.ID, QuestionInput{Body: "Go?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(e.AnswerQuestion(ctx, bob, q.ID, "Yes"))(t)

		var notifID string
		if err := e.DB.Q().Get(ctx, &notifID, `SELECT n.id FROM notifications n JOIN events e ON e.id = n.event_id WHERE n.user_id = ? AND e.kind = 'question.answered' ORDER BY n.id DESC LIMIT 1`, progRow.UserID); err != nil {
			t.Fatal(err)
		}

		// Limited key that does not reach e.p.ID must not receive the inbox wake.
		zero := int64(0)
		limOut := must(e.PollWake(ctx, limWA, WakePollInput{SessionID: "s-lim", WaitSeconds: &zero}))(t)
		if limOut.Count != 0 {
			t.Fatalf("limited key woke for other project inbox item: %+v", limOut)
		}

		// Full key wakes once using notificationMailItem ("n:<id>"), matching repo preference.
		t.Run("prefers matching repo", func(t *testing.T) {
			if e.DB.Dialect != store.SQLite {
				t.Skip("synctest cannot wrap network database sockets")
			}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				e.clock = time.Now
				waitSec := int64(2)
				type pollRes struct {
					out WakePollOutput
					err error
				}
				chMatch := make(chan pollRes, 1)
				chOther := make(chan pollRes, 1)
				go func() {
					out, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-match", Repo: "nova-works/inbox-repo", WaitSeconds: &waitSec})
					chMatch <- pollRes{out, err}
				}()
				synctest.Wait()
				time.Sleep(200 * time.Millisecond)
				go func() {
					out, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-other", Repo: "nova-works/elsewhere", WaitSeconds: &waitSec})
					chOther <- pollRes{out, err}
				}()
				synctest.Wait()

				rMatch := <-chMatch
				if rMatch.err != nil || rMatch.out.Count != 1 || rMatch.out.News != 1 || rMatch.out.Items[0].ID != notifID {
					t.Fatalf("expected repo-matching session to wake with %s, got %+v err=%v", notifID, rMatch.out, rMatch.err)
				}
				rOther := <-chOther
				if rOther.err != nil || rOther.out.Count != 0 {
					t.Fatalf("expected other session to stay quiet, got %+v err=%v", rOther.out, rOther.err)
				}
				// Item key in mailbox_items must be n:<notifID>.
				var stored int
				if err := e.DB.Q().Get(ctx, &stored, `SELECT COUNT(*) FROM mailbox_items WHERE user_id = ? AND item = ? AND woken_at IS NOT NULL`, alice.UserID, notificationMailItem(notifID)); err != nil || stored != 1 {
					t.Fatalf("expected mailbox_items row for %s, count=%d err=%v", notificationMailItem(notifID), stored, err)
				}
			})
		})
	})
}

func TestWakeInboxKindsFilter(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		progRow, mcpActor, _, wa := newWakeConnection(t, e, alice, "FilterClient")
		const repoURL = "github.com/nova-works/filter-repo"
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-filter', ?, ?, ?)`, e.p.ID, repoURL, now.UnixMilli())
		is := e.issue("KindCheck", IssueInput{})

		insertNotif := func(userID, issueID, id, kind, field string, newValue any) {
			evID := store.NewID()
			at := now.UnixMilli()
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
				VALUES (?, ?, ?, ?, 'api', ?, ?, ?, ?)`, evID, e.ws.ID, e.p.ID, issueID, kind, field, newValue, at)
			e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES (?, ?, ?, ?)`, id, userID, evID, at)
		}
		// Non-actionable kinds, comments, assignments to others (including owner), and other assigned-bucket events must never wake.
		insertNotif(progRow.UserID, is.ID, "n-status", "issue.updated", "status_id", nil)
		insertNotif(progRow.UserID, is.ID, "n-due", "issue.due", "", nil)
		insertNotif(progRow.UserID, is.ID, "n-comment", "comment.created", "", nil)
		insertNotif(progRow.UserID, is.ID, "n-assign-other", "issue.updated", "assignee_id", bob.UserID)
		insertNotif(progRow.UserID, is.ID, "n-assign-owner", "issue.updated", "assignee_id", alice.UserID)
		insertNotif(progRow.UserID, is.ID, "n-planned", "issue.planned", "", "3")
		insertNotif(progRow.UserID, is.ID, "n-quiet", "agent.quiet", "", nil)
		insertNotif(progRow.UserID, is.ID, "n-job-failed", "agent.job_failed", "", nil)
		insertNotif(progRow.UserID, is.ID, "n-ci-exhausted", "agent.ci_exhausted", "", nil)
		insertNotif(progRow.UserID, is.ID, "n-approval", "agent.approval_needed", "", progRow.UserID)
		zero := int64(0)
		out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-none", Repo: repoURL, WaitSeconds: &zero}))(t)
		if out.Count != 0 || out.News != 0 {
			t.Fatalf("non-waking notifications woke hook: %+v", out)
		}
		// The next MCP call notice still reports comments, assignments, and planned events.
		notice := e.WaitingQuestionsNotice(ctx, mcpActor, "", "codex", e.p.ID)
		if !strings.Contains(notice, is.Key) || !strings.Contains(notice, "comment") || !strings.Contains(notice, "assignment") {
			t.Fatalf("expected WaitingQuestionsNotice to keep non-waking events for %s, got %q", is.Key, notice)
		}

		// Every allowed inbox kind (plus assigning an issue to this agent itself) wakes PollWake.
		// Each gets its own issue so per-issue merging does not hide a dropped kind.
		now = now.Add(time.Second)
		allowed := []struct {
			id       string
			evKind   string
			field    string
			newValue any
			wantKind string
		}{
			{"n-q-answered", "question.answered", "", nil, "question.answered"},
			{"n-q-corrected", "question.corrected", "", nil, "question.corrected"},
			{"n-q-plan-decided", "question.plan_decided", "", nil, "question.plan_decided"},
			{"n-q-asked-back", "question.asked_back", "", nil, "question.asked_back"},
			{"n-q-closed", "question.closed", "", nil, "question.closed"},
			{"n-agent-msg", "agent.messaged", "", nil, "agent.messaged"},
			{"n-mentioned", "mentioned", "", nil, "mentioned"},
			{"n-assigned", "issue.updated", "assignee_id", progRow.UserID, "assigned"},
		}
		for _, tc := range allowed {
			itemIs := e.issue(tc.id, IssueInput{})
			insertNotif(progRow.UserID, itemIs.ID, tc.id, tc.evKind, tc.field, tc.newValue)
		}
		e.waiting.dropOwners(alice.UserID)
		out = must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-wake", Repo: repoURL, WaitSeconds: &zero}))(t)
		got := make(map[string]string, len(out.Items))
		for _, item := range out.Items {
			got[item.ID] = item.Kind
		}
		if out.Count != len(allowed) || out.News != len(allowed) {
			t.Fatalf("expected %d allowed inbox kinds to wake (no status/due/comment/other-assignee), got %+v", len(allowed), out)
		}
		for _, tc := range allowed {
			if got[tc.id] != tc.wantKind {
				t.Errorf("expected %s (%s) to wake with kind %q, got %q", tc.id, tc.evKind, tc.wantKind, got[tc.id])
			}
		}

		// Human-only events: issue.review_needed wakes its recipient, agent.approval_needed does not.
		ownerKey, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{Name: "AliceKey", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		ownerWK := must(e.CreateWakeKey(ctx, alice, ownerKey.ID))(t)
		ownerWA := must(e.WakeKeyActor(ctx, ownerWK.Token, "192.0.2.1"))(t)
		now = now.Add(time.Second)
		insertNotif(alice.UserID, is.ID, "n-owner-approval", "agent.approval_needed", "", progRow.UserID)
		e.waiting.dropOwners(alice.UserID)
		out = must(e.PollWake(ctx, ownerWA, WakePollInput{SessionID: "s-owner-no", Repo: repoURL, WaitSeconds: &zero}))(t)
		if out.Count != 0 {
			t.Fatalf("agent.approval_needed woke human hook: %+v", out)
		}
		now = now.Add(time.Second)
		insertNotif(alice.UserID, is.ID, "n-owner-review", "issue.review_needed", "", "Ready for review")
		e.waiting.dropOwners(alice.UserID)
		out = must(e.PollWake(ctx, ownerWA, WakePollInput{SessionID: "s-owner-review", Repo: repoURL, WaitSeconds: &zero}))(t)
		if out.Count != 1 || out.News != 1 || out.Items[0].ID != "n-owner-review" {
			t.Fatalf("expected issue.review_needed to wake human hook, got %+v", out)
		}

		for _, allowedKind := range []string{"question.answered", "question.corrected", "question.plan_decided", "question.asked_back", "question.closed", "agent.messaged", "mentioned"} {
			if !isWakeInboxKind(allowedKind) {
				t.Errorf("expected %q to be wakeable", allowedKind)
			}
		}
		for _, denied := range []string{"assigned", "commented", "status", "due"} {
			if isWakeInboxKind(denied) {
				t.Errorf("expected %q not to be wakeable", denied)
			}
		}
	})
}

func TestWakeOutputCountsQuestionsPlansAndNews(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		asker := e.agent(alice, "Asker")
		progRow, _, _, wa := newWakeConnection(t, e, alice, "CountClient")
		const repoURL = "github.com/nova-works/count-repo"
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-count', ?, ?, ?)`, e.p.ID, repoURL, store.Now())

		isQ := e.issue("QTask", IssueInput{AssigneeID: &asker.UserID})
		isP := e.issue("PTask", IssueInput{AssigneeID: &asker.UserID})
		isN := e.issue("NTask", IssueInput{})

		must(e.AskQuestion(ctx, asker, isQ.ID, QuestionInput{Body: "Question?", Options: twoWays, ToUserID: alice.UserID}))(t)
		must(e.AskQuestion(ctx, asker, isP.ID, QuestionInput{Plan: "Plan steps", ToUserID: alice.UserID}))(t)

		evID := store.NewID()
		nowMs := store.Now()
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
			VALUES (?, ?, ?, ?, 'api', 'mentioned', '', ?, ?)`, evID, e.ws.ID, e.p.ID, isN.ID, progRow.UserID, nowMs)
		e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES ('n-count', ?, ?, ?)`, progRow.UserID, evID, nowMs)
		e.waiting.dropOwners(alice.UserID)

		zero := int64(0)
		out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-count", Repo: repoURL, WaitSeconds: &zero}))(t)
		if out.Count != 3 || out.Questions != 1 || out.Plans != 1 || out.News != 1 {
			t.Fatalf("unexpected counts: %+v", out)
		}
	})
}

func TestWakePauseUntilCall(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		alice := e.join("Alice", "member")
		prog1, mcp1, _, wa1 := newWakeConnection(t, e, alice, "PauseClient1")
		prog2, _, _, wa2 := newWakeConnection(t, e, alice, "PauseClient2")
		const pauseRepo = "github.com/nova-works/pause-repo"
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-pause', ?, ?, ?)`, e.p.ID, pauseRepo, now.UnixMilli())
		is1 := e.issue("WakeOne", IssueInput{})
		is2 := e.issue("WakeTwo", IssueInput{})
		is3 := e.issue("WakeThree", IssueInput{})

		insertMention := func(userID, notifID, issueID string, at int64) {
			evID := store.NewID()
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
				VALUES (?, ?, ?, ?, 'api', 'mentioned', '', ?, ?)`, evID, e.ws.ID, e.p.ID, issueID, userID, at)
			e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES (?, ?, ?, ?)`, notifID, userID, evID, at)
			e.waiting.dropOwners(alice.UserID)
		}

		// 1. First item wakes s1 and pauses it at now.
		insertMention(prog1.UserID, "n-p1", is1.ID, now.UnixMilli())
		zero := int64(0)
		out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s1", Repo: pauseRepo, WaitSeconds: &zero}))(t)
		if out.Count != 1 || out.Items[0].ID != "n-p1" {
			t.Fatalf("expected s1 to wake for n-p1, got %+v", out)
		}

		// 2. While s1 has not called Kura, a second item does not wake s1 — even after PUT /usage or UseKey.
		now = now.Add(time.Second)
		insertMention(prog1.UserID, "n-p2", is2.ID, now.UnixMilli())
		e.RecordCall(ctx, mcp1, Call{Action: reportsUsage, Client: "kura 2.3.0", Writes: true})
		e.UseKey(mcp1, "claude-code 2.1")
		e.ok(e.FlushCalls(ctx))
		out = must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s1", Repo: pauseRepo, WaitSeconds: &zero}))(t)
		if out.Count != 0 {
			t.Fatalf("paused s1 woke after usage/UseKey: %+v", out)
		}

		// 3. Pause survives a server restart.
		restarted := must(New(e.DB, config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", SecretKey: e.Cfg.SecretKey},
			slog.New(slog.NewTextHandler(io.Discard, nil)), "test"))(t)
		restarted.clock = func() time.Time { return now }
		out = must(restarted.PollWake(ctx, wa1, WakePollInput{SessionID: "s1", Repo: pauseRepo, WaitSeconds: &zero}))(t)
		if out.Count != 0 {
			t.Fatalf("paused s1 woke after restart: %+v", out)
		}

		// 4. A real call later than the wake lifts the pause immediately (before FlushCalls writes last_used_at),
		// and after FlushCalls + restart s1 stays unpaused for its next item.
		now = now.Add(time.Second)
		restarted.RecordCall(ctx, mcp1, Call{Action: "list_notifications", Client: "claude-code 2.1"})
		out = must(restarted.PollWake(ctx, wa1, WakePollInput{SessionID: "s1", Repo: pauseRepo, WaitSeconds: &zero}))(t)
		if out.Count != 1 || out.Items[0].ID != "n-p2" {
			t.Fatalf("expected call to lift pause for n-p2 before flush, got %+v", out)
		}
		// Now s1 is paused again at the second wake until another call arrives.
		now = now.Add(time.Second)
		restarted.RecordCall(ctx, mcp1, Call{Action: "get_task", Client: "claude-code 2.1"})
		e.ok(restarted.FlushCalls(ctx))
		restarted2 := must(New(e.DB, config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", SecretKey: e.Cfg.SecretKey},
			slog.New(slog.NewTextHandler(io.Discard, nil)), "test"))(t)
		restarted2.clock = func() time.Time { return now }
		insertMention(prog1.UserID, "n-p3", is3.ID, now.UnixMilli())
		out = must(restarted2.PollWake(ctx, wa1, WakePollInput{SessionID: "s1", Repo: pauseRepo, WaitSeconds: &zero}))(t)
		if out.Count != 1 || out.Items[0].ID != "n-p3" {
			t.Fatalf("expected flushed call to keep pause lifted across restart, got %+v", out)
		}

		// 5. Concurrent waiters: preferred skips a paused session in the same repo (never waking an unrelated repo),
		// and a call lifts the pause for a poll that is already waiting.
		t.Run("preferred skips paused and waiting poll resumes on call", func(t *testing.T) {
			if e.DB.Dialect != store.SQLite {
				t.Skip("synctest cannot wrap network database sockets")
			}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				e.clock = time.Now
				e.wakePollTimeout = 5 * time.Second
				nowMs := store.Now()
				e.sql(`UPDATE wake_keys SET created_at = ? WHERE id IN (?, ?)`, nowMs-1000, wa1.WakeKeyID, wa2.WakeKeyID)
				e.sql(`UPDATE wake_sessions SET last_woken_at = ? WHERE connection_id = ? AND session_id = 's1'`, nowMs, wa1.ConnectionID)
				e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state, state_at, created_at)
					VALUES ('ga-pause', ?, 'token', 111, 'acct', 'sec', 'ok', ?, ?)`, e.ws.ID, nowMs, nowMs)
				e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at)
					VALUES ('gr-pause', ?, 'ga-pause', 112, 'nova-works/pause-repo', 'main', ?, ?)`, e.ws.ID, nowMs, nowMs)
				e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled, enabled_at, created_at)
					VALUES ('pr-pause', ?, 'gr-pause', TRUE, ?, ?)`, e.p.ID, nowMs, nowMs)

				type pollRes struct {
					out WakePollOutput
					err error
				}
				waitSec := int64(3)
				ch1 := make(chan pollRes, 1)
				ch2 := make(chan pollRes, 1)
				chOther := make(chan pollRes, 1)
				// Unrelated repository session must never be woken even while s1 is paused.
				go func() {
					res, err := e.PollWake(ctx, wa2, WakePollInput{SessionID: "s-unrelated", Repo: "gitlab.com/nova-works/other", WaitSeconds: &waitSec})
					chOther <- pollRes{res, err}
				}()
				synctest.Wait()
				// Older matching-repo s2 registers next.
				go func() {
					res, err := e.PollWake(ctx, wa2, WakePollInput{SessionID: "s2", Repo: pauseRepo, WaitSeconds: &waitSec})
					ch2 <- pollRes{res, err}
				}()
				synctest.Wait()
				time.Sleep(100 * time.Millisecond)
				// Newer matching-repo s1 registers while paused.
				go func() {
					res, err := e.PollWake(ctx, wa1, WakePollInput{SessionID: "s1", Repo: pauseRepo, WaitSeconds: &waitSec})
					ch1 <- pollRes{res, err}
				}()
				synctest.Wait()

				// Item targeting prog2 must go to unpaused matching s2 instead of paused s1 or unrelated session.
				is4 := e.issue("WakeFour", IssueInput{})
				ev4 := store.NewID()
				e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
					VALUES (?, ?, ?, ?, 'api', 'mentioned', '', ?, ?)`, ev4, e.ws.ID, e.p.ID, is4.ID, prog2.UserID, store.Now())
				e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES ('n-p4', ?, ?, ?)`, prog2.UserID, ev4, store.Now())
				e.waiting.dropOwners(alice.UserID)
				e.mailbox.wake(alice.UserID)
				synctest.Wait()

				r2 := <-ch2
				if r2.err != nil || r2.out.Count != 1 || r2.out.Items[0].ID != "n-p4" {
					t.Fatalf("expected unpaused s2 to win over paused s1, got %+v err=%v", r2.out, r2.err)
				}
				// Now insert an item for prog1 while s1 is still waiting and paused.
				is5 := e.issue("WakeFive", IssueInput{})
				ev5 := store.NewID()
				e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
					VALUES (?, ?, ?, ?, 'api', 'mentioned', '', ?, ?)`, ev5, e.ws.ID, e.p.ID, is5.ID, prog1.UserID, store.Now())
				e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES ('n-p5', ?, ?, ?)`, prog1.UserID, ev5, store.Now())
				e.waiting.dropOwners(alice.UserID)
				e.mailbox.wake(alice.UserID)
				synctest.Wait()
				select {
				case r := <-ch1:
					t.Fatalf("paused s1 woke before call arrived: %+v err=%v", r.out, r.err)
				default:
				}
				select {
				case r := <-chOther:
					t.Fatalf("unrelated repo session woke while matching s1 was paused: %+v err=%v", r.out, r.err)
				default:
				}
				// A call arriving later lifts the pause and wakes the waiting poll immediately.
				time.Sleep(100 * time.Millisecond)
				e.RecordCall(ctx, mcp1, Call{Action: "list_notifications", Client: "claude-code 2.1"})
				synctest.Wait()
				r1 := <-ch1
				if r1.err != nil || r1.out.Count != 1 || r1.out.Items[0].ID != "n-p5" {
					t.Fatalf("expected waiting s1 to wake after RecordCall, got %+v err=%v", r1.out, r1.err)
				}
				rOther := <-chOther
				if rOther.err != nil || rOther.out.Count != 0 {
					t.Fatalf("unrelated session woke: %+v err=%v", rOther.out, rOther.err)
				}
			})
		})
	})
}

func TestWakeMergesDuplicateIssues(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		alice := e.join("Alice", "member")
		asker := e.agent(alice, "Asker")
		progRow, mcpActor, _, wa := newWakeConnection(t, e, alice, "MergeClient")
		const mergeRepo = "github.com/nova-works/merge-repo"
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-merge', ?, ?, ?)`, e.p.ID, mergeRepo, now.UnixMilli())

		isQ := e.issue("QuestionAndNews", IssueInput{AssigneeID: &asker.UserID})
		isP := e.issue("PlanAndNews", IssueInput{AssigneeID: &asker.UserID})
		isN := e.issue("OnlyNews", IssueInput{})

		q := must(e.AskQuestion(ctx, asker, isQ.ID, QuestionInput{Body: "Which way?", Options: twoWays, ToUserID: alice.UserID}))(t)
		p := must(e.AskQuestion(ctx, asker, isP.ID, QuestionInput{Plan: "Plan steps", ToUserID: alice.UserID}))(t)

		nowMs := now.UnixMilli()
		e.sql(`UPDATE questions SET created_at = ? WHERE id IN (?, ?)`, nowMs, q.ID, p.ID)
		insertNotif := func(id, issueID, kind, newValue string) {
			evID := store.NewID()
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
				VALUES (?, ?, ?, ?, 'api', ?, '', ?, ?)`, evID, e.ws.ID, e.p.ID, issueID, kind, newValue, nowMs)
			e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES (?, ?, ?, ?)`, id, progRow.UserID, evID, nowMs)
		}
		insertNotif("n-mq1", isQ.ID, "mentioned", progRow.UserID)
		insertNotif("n-mq2", isQ.ID, "agent.messaged", progRow.UserID)
		insertNotif("n-mp1", isP.ID, "mentioned", progRow.UserID)
		insertNotif("n-mn1", isN.ID, "mentioned", progRow.UserID)
		insertNotif("n-mn2", isN.ID, "agent.messaged", progRow.UserID)
		insertNotif("n-mn3", isN.ID, "question.answered", q.ID)
		e.waiting.dropOwners(alice.UserID)

		zero := int64(0)
		out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-merge", Repo: mergeRepo, WaitSeconds: &zero}))(t)
		if out.Count != 3 || len(out.Items) != 3 || out.Questions != 1 || out.Plans != 1 || out.News != 1 {
			t.Fatalf("unexpected merged output: %+v", out)
		}
		byKey := map[string]WakeItem{}
		for _, it := range out.Items {
			if _, dup := byKey[it.Key]; dup {
				t.Fatalf("duplicate key %s in merged output: %+v", it.Key, out.Items)
			}
			byKey[it.Key] = it
		}
		if byKey[isQ.Key].ID != q.ID || byKey[isQ.Key].Kind != kindQuestion {
			t.Fatalf("expected %s to keep question %s, got %+v", isQ.Key, q.ID, byKey[isQ.Key])
		}
		if byKey[isP.Key].ID != p.ID || byKey[isP.Key].Kind != kindPlan {
			t.Fatalf("expected %s to keep plan %s, got %+v", isP.Key, p.ID, byKey[isP.Key])
		}
		if _, ok := byKey[isN.Key]; !ok {
			t.Fatalf("missing news key %s in %+v", isN.Key, out.Items)
		}

		// Every underlying entry (including merged-away ones) must carry woken_at and never re-wake.
		for _, item := range []string{
			questionMailItem(q.ID, 0),
			questionMailItem(p.ID, 0),
			notificationMailItem("n-mq1"),
			notificationMailItem("n-mq2"),
			notificationMailItem("n-mp1"),
			notificationMailItem("n-mn1"),
			notificationMailItem("n-mn2"),
			notificationMailItem("n-mn3"),
		} {
			if n := e.count(`SELECT COUNT(*) FROM mailbox_items WHERE user_id = ? AND item = ? AND woken_at IS NOT NULL`, alice.UserID, item); n != 1 {
				t.Errorf("expected woken_at set for %s, count=%d", item, n)
			}
		}
		now = now.Add(time.Second)
		e.RecordCall(ctx, mcpActor, Call{Action: "list_notifications", Client: "claude-code 2.1"})
		again := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-merge", Repo: mergeRepo, WaitSeconds: &zero}))(t)
		if again.Count != 0 {
			t.Fatalf("merged entries re-woke: %+v", again)
		}
	})
}

func TestWakeOldEntriesAndStaggeredHolds(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		now := t0
		e.clock = func() time.Time { return now }

		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		asker := e.agent(alice, "Asker")
		progRow, mcpActor, err := e.CreateAPIKey(ctx, alice, APIKeyInput{
			UserID: e.agent(alice, "OldClient").UserID,
			Name:   "OldClient Key",
			Scopes: []string{ScopeRead, ScopeWrite},
		})
		e.ok(err)
		mcpActorObj := must(e.KeyActor(ctx, mcpActor, "mcp", "192.0.2.1"))(t)

		isQ := e.issue("OldQ", IssueInput{AssigneeID: &asker.UserID})
		isP := e.issue("OldP", IssueInput{AssigneeID: &asker.UserID})
		isBack := e.issue("OldBack", IssueInput{AssigneeID: &asker.UserID})
		isPassQOld := e.issue("OldPassQ", IssueInput{AssigneeID: &asker.UserID})
		isPassPOld := e.issue("OldPassP", IssueInput{AssigneeID: &asker.UserID})
		isPassQNew := e.issue("NewPassQ", IssueInput{AssigneeID: &asker.UserID})
		isPassPNew := e.issue("NewPassP", IssueInput{AssigneeID: &asker.UserID})
		isN1 := e.issue("OldN1", IssueInput{})
		isN2 := e.issue("OldN2", IssueInput{})
		isN3 := e.issue("OldN3", IssueInput{})

		qOld := must(e.AskQuestion(ctx, asker, isQ.ID, QuestionInput{Body: "Old question?", Options: twoWays, ToUserID: alice.UserID}))(t)
		pOld := must(e.AskQuestion(ctx, asker, isP.ID, QuestionInput{Plan: "Old plan", ToUserID: alice.UserID}))(t)
		qBack := must(e.AskQuestion(ctx, asker, isBack.ID, QuestionInput{Body: "Ask back later?", Options: twoWays, ToUserID: alice.UserID}))(t)
		qPassOld := must(e.AskQuestion(ctx, asker, isPassQOld.ID, QuestionInput{Body: "Passed old Q?", Options: twoWays, ToUserID: alice.UserID}))(t)
		pPassOld := must(e.AskQuestion(ctx, asker, isPassPOld.ID, QuestionInput{Plan: "Passed old P", ToUserID: alice.UserID}))(t)
		qPassNew := must(e.AskQuestion(ctx, asker, isPassQNew.ID, QuestionInput{Body: "Passed new Q?", Options: twoWays, ToUserID: bob.UserID}))(t)
		pPassNew := must(e.AskQuestion(ctx, asker, isPassPNew.ID, QuestionInput{Plan: "Passed new P", ToUserID: bob.UserID}))(t)

		t0Ms := t0.UnixMilli()
		e.sql(`UPDATE questions SET created_at = ? WHERE id IN (?, ?, ?, ?, ?, ?, ?)`, t0Ms-2*time.Hour.Milliseconds(),
			qOld.ID, pOld.ID, qBack.ID, qPassOld.ID, pPassOld.ID, qPassNew.ID, pPassNew.ID)
		e.sql(`INSERT INTO question_texts (id, question_id, author_id, body, created_at) VALUES ('qt-old', ?, ?, 'Old follow-up', ?)`,
			qBack.ID, alice.UserID, t0Ms-30*time.Minute.Milliseconds())
		insertPassEvent := func(issueID, kind, qID string, at int64) {
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
				VALUES (?, ?, ?, ?, 'api', ?, '', ?, ?)`, store.NewID(), e.ws.ID, e.p.ID, issueID, kind, qID, at)
		}
		insertPassEvent(isPassQOld.ID, "agent.passed_question", qPassOld.ID, t0Ms-30*time.Minute.Milliseconds())
		insertPassEvent(isPassPOld.ID, "agent.passed_plan", pPassOld.ID, t0Ms-30*time.Minute.Milliseconds())

		insertMention := func(notifID, issueID string, at int64) {
			evID := store.NewID()
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
				VALUES (?, ?, ?, ?, 'api', 'mentioned', '', ?, ?)`, evID, e.ws.ID, e.p.ID, issueID, progRow.UserID, at)
			e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES (?, ?, ?, ?)`, notifID, progRow.UserID, evID, at)
		}
		insertMention("n-old1", isN1.ID, t0Ms-time.Hour.Milliseconds())
		insertMention("n-old2", isN2.ID, t0Ms-time.Hour.Milliseconds())
		insertMention("n-old3", isN3.ID, t0Ms-time.Hour.Milliseconds())

		// Hold old items so their 10-minute MCP holds expire at different times after wake setup.
		q := e.DB.Q()
		e.ok(skipErr(holdMailboxItem(ctx, q, alice.UserID, notificationMailItem("n-old1"), "mcp-sess", t0.Add(10*time.Minute).UnixMilli(), t0Ms)))
		e.ok(skipErr(holdMailboxItem(ctx, q, alice.UserID, notificationMailItem("n-old2"), "mcp-sess", t0.Add(12*time.Minute).UnixMilli(), t0Ms)))
		e.ok(skipErr(holdMailboxItem(ctx, q, alice.UserID, notificationMailItem("n-old3"), "mcp-sess", t0.Add(12*time.Minute).UnixMilli(), t0Ms)))
		e.ok(skipErr(holdMailboxItem(ctx, q, alice.UserID, questionMailItem(qOld.ID, 0), "mcp-sess", t0.Add(15*time.Minute).UnixMilli(), t0Ms)))
		e.ok(skipErr(holdMailboxItem(ctx, q, alice.UserID, questionMailItem(pOld.ID, 0), "mcp-sess", t0.Add(15*time.Minute).UnixMilli(), t0Ms)))
		e.ok(skipErr(holdMailboxItem(ctx, q, alice.UserID, questionMailItem(qBack.ID, 1), "mcp-sess", t0.Add(15*time.Minute).UnixMilli(), t0Ms)))

		// Create the wake key at t0, after all old entries exist.
		const oldRepo = "github.com/nova-works/old-repo"
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-old', ?, ?, ?)`, e.p.ID, oldRepo, t0Ms)
		wk := must(e.CreateWakeKey(ctx, alice, progRow.ID))(t)
		wa := must(e.WakeKeyActor(ctx, wk.Token, "192.0.2.1"))(t)
		e.waiting.dropOwners(alice.UserID)

		zero := int64(0)
		for _, step := range []time.Duration{0, 10 * time.Minute, 12 * time.Minute, 15 * time.Minute, 20 * time.Minute} {
			now = t0.Add(step)
			out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t)
			if out.Count != 0 {
				t.Fatalf("old entry woke at +%v: %+v", step, out)
			}
		}

		// Old entries are still returned by WaitingQuestionsNotice on the next MCP call.
		notice := e.WaitingQuestionsNotice(ctx, mcpActorObj, "", "codex", e.p.ID)
		if !strings.Contains(notice, isQ.Key) || !strings.Contains(notice, isP.Key) {
			t.Fatalf("expected WaitingQuestionsNotice to keep old entries, got %q", notice)
		}

		// Confirm why held items arrive in separate notices: new items whose 10-minute MCP holds
		// end at different times wake separately as each hold expires.
		isNew1 := e.issue("NewHeld1", IssueInput{})
		isNew2 := e.issue("NewHeld2", IssueInput{})
		newAt := t0.Add(21 * time.Minute)
		now = newAt
		insertMention("n-new1", isNew1.ID, newAt.UnixMilli())
		insertMention("n-new2", isNew2.ID, newAt.UnixMilli())
		e.ok(skipErr(holdMailboxItem(ctx, q, alice.UserID, notificationMailItem("n-new1"), "mcp-sess", newAt.Add(10*time.Minute).UnixMilli(), newAt.UnixMilli())))
		e.ok(skipErr(holdMailboxItem(ctx, q, alice.UserID, notificationMailItem("n-new2"), "mcp-sess", newAt.Add(14*time.Minute).UnixMilli(), newAt.UnixMilli())))
		e.waiting.dropOwners(alice.UserID)

		now = newAt.Add(5 * time.Minute)
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("held new entries woke before hold expiry: %+v", out)
		}
		now = newAt.Add(10 * time.Minute)
		out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t)
		if out.Count != 1 || out.Items[0].ID != "n-new1" {
			t.Fatalf("expected only n-new1 to wake at first hold expiry, got %+v", out)
		}
		now = now.Add(time.Second)
		e.RecordCall(ctx, mcpActorObj, Call{Action: "list_notifications", Client: "claude-code 2.1"})
		now = newAt.Add(12 * time.Minute)
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("n-new2 woke before its hold expiry: %+v", out)
		}
		now = newAt.Add(14 * time.Minute)
		out = must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t)
		if out.Count != 1 || out.Items[0].ID != "n-new2" {
			t.Fatalf("expected n-new2 to wake at second hold expiry, got %+v", out)
		}
		now = now.Add(time.Second)
		e.RecordCall(ctx, mcpActorObj, Call{Action: "list_notifications", Client: "claude-code 2.1"})

		// Asking back on an old question after wake_keys.created_at counts the newest text time and wakes.
		now = t0.Add(36 * time.Minute)
		e.sql(`INSERT INTO question_texts (id, question_id, author_id, body, created_at) VALUES ('qt-new', ?, ?, 'New follow-up', ?)`,
			qBack.ID, alice.UserID, now.UnixMilli())
		e.waiting.dropOwners(alice.UserID)
		out = must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t)
		if out.Count != 1 || out.Questions != 1 || out.Items[0].ID != qBack.ID {
			t.Fatalf("expected asked-back old question with new text to wake, got %+v", out)
		}
		now = now.Add(time.Second)
		e.RecordCall(ctx, mcpActorObj, Call{Action: "list_notifications", Client: "claude-code 2.1"})

		// Passing on an old question or plan after wake_keys.created_at counts the pass-on event time and wakes once.
		now = t0.Add(37 * time.Minute)
		e.sql(`UPDATE questions SET for_person = TRUE, to_user = ? WHERE id = ?`, alice.UserID, qPassNew.ID)
		insertPassEvent(isPassQNew.ID, "agent.passed_question", qPassNew.ID, now.UnixMilli())
		e.waiting.dropOwners(alice.UserID)
		out = must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t)
		if out.Count != 1 || out.Questions != 1 || out.Items[0].ID != qPassNew.ID {
			t.Fatalf("expected old question passed on after setup to wake once, got %+v", out)
		}
		now = now.Add(time.Second)
		e.RecordCall(ctx, mcpActorObj, Call{Action: "list_notifications", Client: "claude-code 2.1"})
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("passed-on question woke a second time: %+v", out)
		}

		now = t0.Add(38 * time.Minute)
		e.sql(`UPDATE questions SET for_person = TRUE, to_user = ? WHERE id = ?`, alice.UserID, pPassNew.ID)
		insertPassEvent(isPassPNew.ID, "agent.passed_plan", pPassNew.ID, now.UnixMilli())
		e.waiting.dropOwners(alice.UserID)
		out = must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t)
		if out.Count != 1 || out.Plans != 1 || out.Items[0].ID != pPassNew.ID {
			t.Fatalf("expected old plan passed on after setup to wake once, got %+v", out)
		}
		now = now.Add(time.Second)
		e.RecordCall(ctx, mcpActorObj, Call{Action: "list_notifications", Client: "claude-code 2.1"})
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-old", Repo: oldRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("passed-on plan woke a second time: %+v", out)
		}
	})
}

func TestWakeProjectIsolation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			e.clock = time.Now
			e.wakePollTimeout = 5 * time.Second
			nowMs := time.Now().UnixMilli()

			alice := e.join("Alice", "member")
			bob := e.join("Bob", "member")
			asker := e.agent(e.owner, "Asker")
			projA := e.p
			projB := e.project("Cedar", "CED")
			projShared := e.project("Shared", "SHR")

			// projA uses a connected GitHub repo; projB uses a repository address on gitlab.com with the SAME owner/name;
			// projA and projShared both share a hostless address acme/shared-tool.
			e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state, state_at, created_at)
				VALUES ('ga-iso', ?, 'token', 201, 'acct', 'sec', 'ok', ?, ?)`, e.ws.ID, nowMs, nowMs)
			e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at)
				VALUES ('gr-iso', ?, 'ga-iso', 202, 'acme/app', 'main', ?, ?)`, e.ws.ID, nowMs, nowMs)
			e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled, enabled_at, created_at)
				VALUES ('pr-iso', ?, 'gr-iso', TRUE, ?, ?)`, projA.ID, nowMs, nowMs)
			must(e.AddProjectRepoAddress(ctx, e.owner, projB.ID, ProjectRepoAddressInput{Address: "https://gitlab.com/acme/app.git"}))(t)
			must(e.AddProjectRepoAddress(ctx, e.owner, projB.ID, ProjectRepoAddressInput{Address: "https://gitlab.com/group-a/team/app.git"}))(t)
			must(e.AddProjectRepoAddress(ctx, e.owner, projA.ID, ProjectRepoAddressInput{Address: "acme/shared-tool"}))(t)
			must(e.AddProjectRepoAddress(ctx, e.owner, projShared.ID, ProjectRepoAddressInput{Address: "acme/shared-tool"}))(t)

			_, _, _, aliceWA := newWakeConnection(t, e, alice, "AliceClient")
			_, _, _, bobWA := newWakeConnection(t, e, bob, "BobClient")

			isA := must(e.CreateIssue(ctx, e.owner, projA.ID, IssueInput{Title: ptr("A")}))(t)
			must(e.ClaimIssue(ctx, asker, isA.ID, ClaimInput{}))(t)
			isB := must(e.CreateIssue(ctx, e.owner, projB.ID, IssueInput{Title: ptr("B")}))(t)
			must(e.ClaimIssue(ctx, asker, isB.ID, ClaimInput{}))(t)
			isS := must(e.CreateIssue(ctx, e.owner, projShared.ID, IssueInput{Title: ptr("S")}))(t)
			must(e.ClaimIssue(ctx, asker, isS.ID, ClaimInput{}))(t)

			// 1. Session of another project (same name on different host, nested group mismatch, and empty folder)
			// must NOT be woken when no session of projA is open; entry stays unread until projA opens.
			qA := must(e.AskQuestion(ctx, asker, isA.ID, QuestionInput{Body: "For A?", Options: twoWays, ToUserID: alice.UserID}))(t)
			zero := int64(0)
			for _, wrongRepo := range []string{
				"https://gitlab.com/acme/app.git",
				"https://gitlab.com/group-b/team/app.git",
				"https://github.com/other/repo.git",
				"",
			} {
				out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-wrong", Repo: wrongRepo, WaitSeconds: &zero}))(t)
				if out.Count != 0 {
					t.Fatalf("wrong repo %q woke for projA question: %+v", wrongRepo, out)
				}
			}
			// Entry is still unread in mailbox_items.
			if n := e.count(`SELECT COUNT(*) FROM mailbox_items WHERE user_id = ? AND item = ? AND woken_at IS NOT NULL`, alice.UserID, questionMailItem(qA.ID, 0)); n != 0 {
				t.Fatalf("projA question was marked woken by wrong repo")
			}

			// Another person (Bob) in the exact matching repo hears nothing for Alice's question.
			bobOut := must(e.PollWake(ctx, bobWA, WakePollInput{SessionID: "s-bob", Repo: "https://github.com/acme/app.git", WaitSeconds: &zero}))(t)
			if bobOut.Count != 0 {
				t.Fatalf("Bob heard Alice's question: %+v", bobOut)
			}

			// 2. When a session of projA opens (including SSH alias without a dot), it hears qA immediately.
			gotA := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-a-open", Repo: "git@github-work:acme/app.git", WaitSeconds: &zero}))(t)
			if gotA.Count != 1 || gotA.Items[0].ID != qA.ID {
				t.Fatalf("expected projA session to hear qA, got %+v", gotA)
			}

			// 3. Two sessions in projB: only the newest one wakes.
			type pollRes struct {
				out WakePollOutput
				err error
			}
			waitSec := int64(2)
			chOld := make(chan pollRes, 1)
			chNew := make(chan pollRes, 1)
			go func() {
				out, err := e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-b-old", Repo: "https://gitlab.com/acme/app.git", WaitSeconds: &waitSec})
				chOld <- pollRes{out, err}
			}()
			synctest.Wait()
			time.Sleep(100 * time.Millisecond)
			go func() {
				out, err := e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-b-new", Repo: "https://gitlab.com/acme/app.git", WaitSeconds: &waitSec})
				chNew <- pollRes{out, err}
			}()
			synctest.Wait()
			qB := must(e.AskQuestion(ctx, asker, isB.ID, QuestionInput{Body: "For B?", Options: twoWays, ToUserID: alice.UserID}))(t)
			synctest.Wait()
			rNew := <-chNew
			if rNew.err != nil || rNew.out.Count != 1 || rNew.out.Items[0].ID != qB.ID {
				t.Fatalf("expected newest projB session to win, got %+v err=%v", rNew.out, rNew.err)
			}
			rOld := <-chOld
			if rOld.err != nil || rOld.out.Count != 0 {
				t.Fatalf("older projB session also woke: %+v err=%v", rOld.out, rOld.err)
			}

			// 4. One repository listed in two projects receives entries of both (hostless address matches any host).
			isA2 := must(e.CreateIssue(ctx, e.owner, projA.ID, IssueInput{Title: ptr("A2")}))(t)
			must(e.ClaimIssue(ctx, asker, isA2.ID, ClaimInput{}))(t)
			qA2 := must(e.AskQuestion(ctx, asker, isA2.ID, QuestionInput{Body: "Second A?", Options: twoWays, ToUserID: alice.UserID}))(t)
			qS := must(e.AskQuestion(ctx, asker, isS.ID, QuestionInput{Body: "For Shared?", Options: twoWays, ToUserID: alice.UserID}))(t)
			sharedOut := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-shared", Repo: "https://gitea.example.net/acme/shared-tool.git", WaitSeconds: &zero}))(t)
			if sharedOut.Count != 2 {
				t.Fatalf("expected shared repo to wake for both projects, got %+v", sharedOut)
			}
			seenIDs := map[string]bool{}
			for _, it := range sharedOut.Items {
				seenIDs[it.ID] = true
			}
			if !seenIDs[qA2.ID] || !seenIDs[qS.ID] {
				t.Fatalf("shared repo missing expected items %s / %s: %+v", qA2.ID, qS.ID, sharedOut.Items)
			}

			// 5. Entry without a project (shared wiki mention) wakes nobody.
			sharedSpace := e.space("")
			sharedPage := must(e.CreatePage(ctx, e.owner, sharedSpace, NewPageInput{Title: "Shared", Body: ptr("Body")}))(t)
			evShared := store.NewID()
			e.sql(`INSERT INTO events (id, workspace_id, project_id, page_id, via, kind, field, new_value, created_at)
				VALUES (?, ?, NULL, ?, 'api', 'mentioned', '', ?, ?)`, evShared, e.ws.ID, sharedPage.ID, alice.UserID, time.Now().UnixMilli())
			e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES ('n-iso-shared', ?, ?, ?)`, alice.UserID, evShared, time.Now().UnixMilli())
			e.waiting.dropOwners(alice.UserID)
			aliceKey, _, err := e.CreateAPIKey(ctx, alice, APIKeyInput{Name: "AliceDirect", Scopes: []string{ScopeRead, ScopeWrite}})
			e.ok(err)
			aliceDirectWK := must(e.CreateWakeKey(ctx, alice, aliceKey.ID))(t)
			aliceDirectWA := must(e.WakeKeyActor(ctx, aliceDirectWK.Token, "192.0.2.1"))(t)
			for _, repo := range []string{"", "https://github.com/acme/app.git"} {
				if out := must(e.PollWake(ctx, aliceDirectWA, WakePollInput{SessionID: "s-no-proj", Repo: repo, WaitSeconds: &zero}))(t); out.Count != 0 {
					t.Fatalf("project-less entry woke repo %q: %+v", repo, out)
				}
			}
		})
	})
}

func TestProjectRepoAddressesService(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mem := e.join("Member", "member")
		vw := e.join("Viewer", "viewer")
		ownerReadKey := e.key(e.owner, "", []string{ScopeRead})
		ownerWriteKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite})
		ownerAllKey := e.key(e.owner, "", []string{ScopeRead, ScopeWrite, ScopeDelete})
		memAllKey := e.key(mem, "", []string{ScopeRead, ScopeWrite, ScopeDelete})
		otherProj := e.project("Second", "SEC")

		// Non-managers and keys without manage level or write scope cannot add.
		e.refused(skip(e.AddProjectRepoAddress(ctx, mem, e.p.ID, ProjectRepoAddressInput{Address: "acme/app"})), "forbidden")
		e.refused(skip(e.AddProjectRepoAddress(ctx, vw, e.p.ID, ProjectRepoAddressInput{Address: "acme/app"})), "forbidden")
		e.refused(skip(e.AddProjectRepoAddress(ctx, ownerReadKey, e.p.ID, ProjectRepoAddressInput{Address: "acme/app"})), "forbidden")
		e.refused(skip(e.AddProjectRepoAddress(ctx, memAllKey, e.p.ID, ProjectRepoAddressInput{Address: "acme/app"})), "forbidden")

		// Invalid, too long, and whitespace inputs are refused without echoing raw secrets.
		e.refused(skip(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: ""})), "invalid")
		e.refused(skip(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: "not-a-repo"})), "invalid")
		e.refused(skip(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: "acme/app extra"})), "invalid")
		e.refused(skip(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: strings.Repeat("a", wakeMaxRepoLen+1)})), "invalid")

		// Credentials are stripped before storage and audit logging.
		added := must(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: "https://user:topsecret@gitlab.example.com/Group/Sub/App.git"}))(t)
		if added.Address != "gitlab.example.com/group/sub/app" {
			t.Fatalf("unexpected normalized address %q", added.Address)
		}
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE details LIKE '%topsecret%'`); n != 0 {
			t.Fatalf("credential leaked into audit_log")
		}
		// Duplicate in same project refused; same address in another project allowed.
		e.refused(skip(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: "git@gitlab.example.com:group/sub/app.git"})), "exists")
		must(e.AddProjectRepoAddress(ctx, e.owner, otherProj.ID, ProjectRepoAddressInput{Address: "gitlab.example.com/group/sub/app"}))(t)

		// Manager API key with write scope can add; deleting also requires delete scope.
		keyAdded := must(e.AddProjectRepoAddress(ctx, ownerWriteKey, e.p.ID, ProjectRepoAddressInput{Address: "acme/key-repo"}))(t)
		e.refused(e.DeleteProjectRepoAddress(ctx, ownerWriteKey, e.p.ID, keyAdded.ID), "forbidden")
		e.refused(e.DeleteProjectRepoAddress(ctx, ownerReadKey, e.p.ID, keyAdded.ID), "forbidden")
		e.refused(e.DeleteProjectRepoAddress(ctx, memAllKey, e.p.ID, keyAdded.ID), "forbidden")
		e.ok(e.DeleteProjectRepoAddress(ctx, ownerAllKey, e.p.ID, keyAdded.ID))

		// Reader can list; non-manager cannot delete.
		list := must(e.ListProjectRepoAddresses(ctx, vw, e.p.ID))(t)
		if len(list) != 1 || list[0].ID != added.ID {
			t.Fatalf("unexpected list: %+v", list)
		}
		e.refused(e.DeleteProjectRepoAddress(ctx, mem, e.p.ID, added.ID), "forbidden")

		// Limit of 50 addresses per project is enforced.
		for i := 1; i < maxProjectRepoAddresses; i++ {
			must(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: "acme/repo-" + string(rune('a'+i/26)) + string(rune('a'+i%26))}))(t)
		}
		e.refused(skip(e.AddProjectRepoAddress(ctx, e.owner, e.p.ID, ProjectRepoAddressInput{Address: "acme/overflow"})), "limit_reached")

		// Manager deletes cleanly.
		e.ok(e.DeleteProjectRepoAddress(ctx, e.owner, e.p.ID, added.ID))
		e.refused(e.DeleteProjectRepoAddress(ctx, e.owner, e.p.ID, added.ID), "not_found")
	})
}

func skipErr(_ bool, err error) error { return err }

func TestWakeRoutingConversationStepsAndGap(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		now := t0
		e.clock = func() time.Time { return now }
		zero := int64(0)

		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		otherProj := e.project("Other", "OTH")
		const projRepo = "github.com/nova-works/routing-proj"
		const otherRepo = "github.com/nova-works/unrelated-folder"
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-route', ?, ?, ?)`, e.p.ID, projRepo, t0.UnixMilli())

		conn1Row, conn1Actor, _, wa1 := newWakeConnection(t, e, alice, "ConnOne")
		conn2Row, conn2Actor, _, wa2 := newWakeConnection(t, e, alice, "ConnTwo")
		_, _, _, limWA := newWakeConnection(t, e, alice, "LimitedOther", otherProj.ID)
		_, _, _, bobWA := newWakeConnection(t, e, bob, "BobConn")

		// 1. Two open sessions of one connection in different folders:
		// the answer wakes the session that asked (not the matching-folder session), once,
		// and sets other_project to the project key.
		is1 := e.issue("RouteAnswer", IssueInput{})
		q1 := must(e.AskQuestion(ctx, conn1Actor, is1.ID, QuestionInput{Body: "Ship?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-writer", Repo: otherRepo, QuestionID: q1.ID}))(t)

		// Another connection of the same owner (and Bob's connection) cannot claim q1.
		e.refused(e.NoteWakeWrote(ctx, wa2, WakeWroteInput{SessionID: "s-steal", Repo: otherRepo, QuestionID: q1.ID}), "not_found")
		e.refused(e.NoteWakeWrote(ctx, bobWA, WakeWroteInput{SessionID: "s-bob", Repo: otherRepo, QuestionID: q1.ID}), "not_found")

		// Both sessions poll right now; s-repo is in the matching folder and more recently active.
		must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-writer", Repo: otherRepo, WaitSeconds: &zero}))(t)
		now = now.Add(5 * time.Second)
		must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-repo", Repo: projRepo, WaitSeconds: &zero}))(t)

		must(e.AnswerQuestion(ctx, bob, q1.ID, "Yes"))(t)
		// Even in the gap between polls (neither waiter is in memory), s-repo must not steal q1 from s-writer.
		now = now.Add(10 * time.Second)
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-repo", Repo: projRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("matching-folder session stole answer from asking session: %+v", out)
		}
		gotWriter := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-writer", Repo: otherRepo, WaitSeconds: &zero}))(t)
		if gotWriter.Count != 1 || gotWriter.Items[0].OtherProject != e.p.Key {
			t.Fatalf("expected asking session to wake with other_project=%q, got %+v", e.p.Key, gotWriter)
		}
		e.MarkConversationOpened(ctx, conn1Actor, q1.ID, "")
		// Once woken, neither s-writer (after pause lifted) nor s-repo wakes again before 10m.
		now = now.Add(time.Second)
		e.RecordCall(ctx, conn1Actor, Call{Action: "list_notifications", Client: "test 1.0"})
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-writer", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("asking session woke twice: %+v", out)
		}
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-repo", Repo: projRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("matching-folder session woke after asking session: %+v", out)
		}

		// NoteWakeWrote also works for a closed question (q1 is now answered/closed).
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-writer-closed", Repo: otherRepo, QuestionID: q1.ID}))(t)

		// Issue conversation ownership: conn1 writes, then conn2 writes; conn1 can no longer claim it.
		isMsg := e.issue("RouteMsg", IssueInput{})
		must(e.AddComment(ctx, conn1Actor, isMsg.ID, "", "First", ""))(t)
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-msg-1", TaskID: isMsg.Key}))(t)
		must(e.AddComment(ctx, conn2Actor, isMsg.ID, "", "Second", ""))(t)
		e.refused(e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-msg-late", TaskID: isMsg.ID}), "not_found")
		must(0, e.NoteWakeWrote(ctx, wa2, WakeWroteInput{SessionID: "s-msg-2", TaskID: isMsg.ID}))(t)

		// 2. Steps 4, 3 (not before 2m, never limited to other projects), 2, and poll gap / restart.
		now = t0.Add(20 * time.Minute) // expire earlier polls past 60s window
		q2At := now
		q2 := must(e.AskQuestion(ctx, conn2Actor, e.issue("RouteStep3", IssueInput{}).ID, QuestionInput{Body: "Step 3?", Options: twoWays, ToUserID: alice.UserID}))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, q2At.UnixMilli(), q2.ID)
		e.waiting.dropOwners(alice.UserID)

		// Step 4: no open session -> delivery reports no_session.
		q2Read := must(e.Question(ctx, conn2Actor, q2.ID))(t)
		if q2Read.Delivery == nil || q2Read.Delivery.State != "no_session" {
			t.Fatalf("expected no_session delivery when no session is open, got %+v", q2Read.Delivery)
		}

		// Step 3 must not wake before 2 minutes.
		now = q2At.Add(119 * time.Second)
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("step 3 woke before 2 minutes: %+v", out)
		}
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3-norepo", Repo: "", WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("step 3 without repo woke before 2 minutes: %+v", out)
		}
		// Limited connection to another project never wakes, even after 2 minutes.
		now = q2At.Add(3 * time.Minute)
		if out := must(e.PollWake(ctx, limWA, WakePollInput{SessionID: "s-lim", Repo: "", WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("limited connection woke for unreadable project on step 3: %+v", out)
		}
		// Session in another repository never wakes when the project has a repository.
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("foreign repository session woke on step 3: %+v", out)
		}
		// Unrestricted session without a repository wakes at >= 2 minutes with other_project set.
		gotStep3 := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3-norepo", Repo: "", WaitSeconds: &zero}))(t)
		if gotStep3.Count != 1 || gotStep3.Items[0].ID != q2.ID || gotStep3.Items[0].OtherProject != e.p.Key {
			t.Fatalf("expected step 3 wake with other_project=%q, got %+v", e.p.Key, gotStep3)
		}
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", q2)
		e.MarkConversationOpened(ctx, conn1Actor, q2.ID, "")

		// Gap between polls + restart: step 2 session polled within 60s protects against step 3 stealing.
		now = t0.Add(40 * time.Minute)
		q3At := now
		q3 := must(e.AskQuestion(ctx, conn2Actor, e.issue("RouteGap", IssueInput{}).ID, QuestionInput{Body: "Gap?", Options: twoWays, ToUserID: alice.UserID}))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, q3At.UnixMilli(), q3.ID)
		e.waiting.dropOwners(alice.UserID)

		// Lift s-step3-norepo pause (flushed to DB before restart), then let s-gap-repo poll at +2m10s (wait=0, so not in hub memory).
		now = q3At.Add(130 * time.Second)
		e.sql(`UPDATE wake_sessions SET last_woken_at = NULL WHERE connection_id = ? AND session_id = 's-step3-norepo'`, conn1Row.ID)
		e.ok(skipErr(holdMailboxItem(ctx, e.DB.Q(), alice.UserID, questionMailItem(q3.ID, 0), "other-mcp", q3At.Add(140*time.Second).UnixMilli(), now.UnixMilli())))
		must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-gap-repo", Repo: projRepo, WaitSeconds: &zero}))(t)

		// Restart server (empty hub) and check at +2m40s (30s after s-gap-repo polled < 60s).
		restarted := must(New(e.DB, config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", SecretKey: e.Cfg.SecretKey},
			slog.New(slog.NewTextHandler(io.Discard, nil)), "test"))(t)
		restarted.clock = func() time.Time { return now }
		now = q3At.Add(160 * time.Second)
		if out := must(restarted.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3-norepo", Repo: "", WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("step 3 stole item from step 2 during 60s poll gap after restart: %+v", out)
		}
		if out := must(restarted.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("foreign repository session stole item during 60s poll gap after restart: %+v", out)
		}
		// Matching session wakes with empty other_project.
		gotGap := must(restarted.PollWake(ctx, wa1, WakePollInput{SessionID: "s-gap-repo", Repo: projRepo, WaitSeconds: &zero}))(t)
		if gotGap.Count != 1 || gotGap.Items[0].ID != q3.ID || gotGap.Items[0].OtherProject != "" {
			t.Fatalf("expected matching session to wake without other_project, got %+v", gotGap)
		}
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", q3)
		e.MarkConversationOpened(ctx, conn1Actor, q3.ID, "")

		// Non-A item (assigned) never falls back to step 3 even after 5 minutes.
		now = t0.Add(60 * time.Minute)
		isAssign := e.issue("RouteAssign", IssueInput{})
		evID := store.NewID()
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
			VALUES (?, ?, ?, ?, 'api', 'issue.updated', 'assignee_id', ?, ?)`, evID, e.ws.ID, e.p.ID, isAssign.ID, conn1Row.UserID, now.UnixMilli())
		e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES ('n-route-assign', ?, ?, ?)`, conn1Row.UserID, evID, now.UnixMilli())
		e.waiting.dropOwners(alice.UserID)
		now = now.Add(5 * time.Minute)
		e.RecordCall(ctx, conn1Actor, Call{Action: "get_task", Client: "test 1.0"})
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-assign-other", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("non-directed assigned item woke unrelated folder on step 3: %+v", out)
		}
		e.sql(`UPDATE notifications SET read_at = ? WHERE id = 'n-route-assign'`, now.UnixMilli())
		e.waiting.dropOwners(alice.UserID)

		// Busy writer (woken, and has not polled again) still counts as open for delivery and holds back step 2
		// until 10 minutes after entry creation; returning before 10m wakes the writer and nobody else.
		now = t0.Add(70 * time.Minute)
		q4At := now
		q4 := must(e.AskQuestion(ctx, conn2Actor, e.issue("RouteBusy", IssueInput{}).ID, QuestionInput{Body: "Busy?", Options: twoWays, ToUserID: alice.UserID}))(t)
		e.sql(`UPDATE wake_conversation_sessions SET connection_id = ?, session_id = 's-busy-w', updated_at = ?
			WHERE owner_id = ? AND question_id = ?`, conn1Row.ID, now.UnixMilli(), alice.UserID, q4.ID)
		// It polled more than 60s ago and has called Kura since, which clears last_woken_at. It still works until it polls again.
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at, working_since)
			VALUES (?, 's-busy-w', ?, ?, ?, ?)`, conn1Row.ID, otherRepo, q4At.Add(-3*time.Minute).UnixMilli(), q4At.Add(-3*time.Minute).UnixMilli(), q4At.Add(-3*time.Minute).UnixMilli())
		if d := must(e.Question(ctx, conn2Actor, q4.ID))(t).Delivery; d != nil {
			t.Fatalf("busy session should still count as open, got delivery=%+v", d)
		}
		// At +5m (< 10m after creation), step 2 must wait for the busy writer.
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, q4At.UnixMilli(), q4.ID)
		e.waiting.dropOwners(alice.UserID)
		now = q4At.Add(5 * time.Minute)
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-unpaused-repo", Repo: projRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("step 2 stole item while writer was busy: %+v", out)
		}
		// When the busy writer finishes its turn (calls Kura and polls again) before 10m, it gets q4.
		now = q4At.Add(6 * time.Minute)
		e.RecordCall(ctx, conn1Actor, Call{Action: "get_task", Client: "test 1.0"})
		gotWriterBusy := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-busy-w", Repo: otherRepo, WaitSeconds: &zero}))(t)
		if gotWriterBusy.Count != 1 || gotWriterBusy.Items[0].ID != q4.ID || gotWriterBusy.Items[0].OtherProject != e.p.Key {
			t.Fatalf("expected returning writer to get q4, got %+v", gotWriterBusy)
		}
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", q4)
		e.MarkConversationOpened(ctx, conn1Actor, q4.ID, "")

		// If the busy writer stays away past 10 minutes after entry creation, step 2 gets the next question.
		now = t0.Add(90 * time.Minute)
		q5At := now
		q5 := must(e.AskQuestion(ctx, conn2Actor, e.issue("RouteBusyExpire", IssueInput{}).ID, QuestionInput{Body: "Away?", Options: twoWays, ToUserID: alice.UserID}))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, q5At.UnixMilli(), q5.ID)
		e.waiting.dropOwners(alice.UserID)
		e.sql(`UPDATE wake_conversation_sessions SET connection_id = ?, session_id = 's-away-w', updated_at = ?
			WHERE owner_id = ? AND question_id = ?`, conn1Row.ID, q5At.UnixMilli(), alice.UserID, q5.ID)
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at, working_since)
			VALUES (?, 's-away-w', ?, ?, ?, ?)`, conn1Row.ID, otherRepo, q5At.UnixMilli(), q5At.UnixMilli(), q5At.UnixMilli())
		now = q5At.Add(9*time.Minute + 59*time.Second)
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-unpaused-repo-2", Repo: projRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("step 2 stole item before 10m busy limit: %+v", out)
		}
		now = q5At.Add(10 * time.Minute)
		gotP2 := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-unpaused-repo-2", Repo: projRepo, WaitSeconds: &zero}))(t)
		if gotP2.Count != 1 || gotP2.Items[0].ID != q5.ID {
			t.Fatalf("expected step 2 to claim q5 once writer stayed away for 10m, got %+v", gotP2)
		}
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", q5)
		e.MarkConversationOpened(ctx, conn1Actor, q5.ID, "")

		// Busy step-2 session holds back step 3 until it counts as gone.
		now = t0.Add(110 * time.Minute)
		q6At := now
		q6 := must(e.AskQuestion(ctx, conn2Actor, e.issue("RouteBusyRepo", IssueInput{}).ID, QuestionInput{Body: "RepoBusy?", Options: twoWays, ToUserID: alice.UserID}))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, q6At.UnixMilli(), q6.ID)
		e.waiting.dropOwners(alice.UserID)
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at, working_since)
			VALUES (?, 's-busy-repo', ?, ?, ?, ?)`, conn1Row.ID, projRepo, q6At.UnixMilli(), q6At.UnixMilli(), q6At.UnixMilli())
		now = q6At.Add(5 * time.Minute)
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3-wait", Repo: "", WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("step 3 stole item while step 2 session was busy: %+v", out)
		}
		now = q6At.Add(119 * time.Minute)
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3-wait", Repo: "", WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("step 3 stole item from a session that still works: %+v", out)
		}
		now = q6At.Add(2 * time.Hour)
		if out := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3-foreign", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("foreign repository session claimed q6 after working session expired: %+v", out)
		}
		gotStep3AfterBusy := must(e.PollWake(ctx, wa1, WakePollInput{SessionID: "s-step3-wait", Repo: "", WaitSeconds: &zero}))(t)
		if gotStep3AfterBusy.Count != 1 || gotStep3AfterBusy.Items[0].ID != q6.ID || gotStep3AfterBusy.Items[0].OtherProject != e.p.Key {
			t.Fatalf("expected step 3 to claim q6 once the working session counts as gone, got %+v", gotStep3AfterBusy)
		}
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", q6)
		e.MarkConversationOpened(ctx, conn1Actor, q6.ID, "")

		// Cascade deletes remove wake_conversation_sessions with question, issue, connection, and person.
		if n := e.count(`SELECT COUNT(*) FROM wake_conversation_sessions WHERE question_id = ?`, q4.ID); n != 1 {
			t.Fatalf("expected wake_conversation_sessions row for q4, got %d", n)
		}
		e.sql(`DELETE FROM questions WHERE id = ?`, q4.ID)
		if n := e.count(`SELECT COUNT(*) FROM wake_conversation_sessions WHERE question_id = ?`, q4.ID); n != 0 {
			t.Fatalf("wake_conversation_sessions row survived question delete")
		}
		e.sql(`DELETE FROM issues WHERE id = ?`, isMsg.ID)
		if n := e.count(`SELECT COUNT(*) FROM wake_conversation_sessions WHERE issue_id = ?`, isMsg.ID); n != 0 {
			t.Fatalf("wake_conversation_sessions row survived issue delete")
		}
		e.sql(`DELETE FROM api_keys WHERE id = ?`, conn1Row.ID)
		if n := e.count(`SELECT COUNT(*) FROM wake_conversation_sessions WHERE connection_id = ?`, conn1Row.ID); n != 0 {
			t.Fatalf("wake_conversation_sessions row survived connection delete")
		}
		if n := e.count(`SELECT COUNT(*) FROM wake_conversation_sessions WHERE owner_id = ?`, alice.UserID); n == 0 {
			t.Fatalf("expected remaining wake_conversation_sessions row for alice")
		}
		e.sql(`DELETE FROM users WHERE id = ?`, alice.UserID)
		if n := e.count(`SELECT COUNT(*) FROM wake_conversation_sessions WHERE owner_id = ?`, alice.UserID); n != 0 {
			t.Fatalf("wake_conversation_sessions row survived person delete")
		}
		_ = conn2Row
	})
}

// The session of a project works for 20 minutes in one turn. What comes for it meanwhile waits, and a
// session in the folder of another project hears nothing of it, also not on the second try.
func TestWakeWaitsForTheSessionOfTheProject(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		t0 := time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)
		now := t0
		e.clock = func() time.Time { return now }
		zero := int64(0)
		alice := e.join("Alice", "member")
		asker := e.agent(e.owner, "Asker")
		const repoURL = "github.com/nova-works/rocket"
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-wait', ?, ?, ?)`, e.p.ID, repoURL, t0.UnixMilli())
		_, mcpActor, _, wa := newWakeConnection(t, e, alice, "Client")
		ask := func(title string) Question {
			t.Helper()
			q := must(e.AskQuestion(ctx, asker, e.issue(title, IssueInput{AssigneeID: &asker.UserID}).ID,
				QuestionInput{Body: title + "?", Options: twoWays, ToUserID: alice.UserID}))(t)
			e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, now.UnixMilli(), q.ID)
			e.waiting.dropOwners(alice.UserID)
			return q
		}
		poll := func(session, repo string) WakePollOutput {
			t.Helper()
			return must(e.PollWake(ctx, wa, WakePollInput{SessionID: session, Repo: repo, WaitSeconds: &zero}))(t)
		}
		other := func(when string) {
			t.Helper()
			if out := poll("s-other", "github.com/nova-works/elsewhere"); out.Count != 0 {
				t.Fatalf("%s: the session of another project was woken: %+v", when, out)
			}
		}

		first := ask("First")
		if out := poll("s-project", repoURL); out.Count != 1 {
			t.Fatalf("expected the session of the project to wake, got %+v", out)
		}
		// It calls Kura, but opens neither question, and its turn goes on.
		now = t0.Add(8 * time.Minute)
		e.RecordCall(ctx, mcpActor, Call{Action: "list_projects", Client: "test 1.0"})
		second := ask("Second")
		for _, m := range []int{9, 11, 19} {
			now = t0.Add(time.Duration(m) * time.Minute)
			other(fmt.Sprintf("minute %d", m))
		}
		if d := must(e.Question(ctx, asker, first.ID))(t).Delivery; d == nil || d.State != "unopened" || d.Tries != 1 {
			t.Fatalf("the asker does not hear that nobody opened the first question: %+v", d)
		}

		now = t0.Add(20 * time.Minute)
		e.RecordCall(ctx, mcpActor, Call{Action: "list_projects", Client: "test 1.0"})
		if out := poll("s-project", repoURL); out.Count != 1 || out.Items[0].ID != second.ID {
			t.Fatalf("expected the second question when the turn ends, got %+v", out)
		}
		now = t0.Add(21 * time.Minute)
		other("after the turn")
	})
}

func TestWakeRetriesAndDeliveryState(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		now := t0
		e.clock = func() time.Time { return now }
		zero := int64(0)

		alice := e.join("Alice", "member")
		asker := e.agent(e.owner, "Asker")
		const repoURL = "github.com/nova-works/retry-repo"
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-retry', ?, ?, ?)`, e.p.ID, repoURL, t0.UnixMilli())
		_, mcpActor, _, wa := newWakeConnection(t, e, alice, "RetryClient")

		// 1. Woken but not opened: next session after 10 minutes, at most 3, then Delivery=unopened(3) and no mail.
		isRetry := e.issue("RetryTask", IssueInput{AssigneeID: &asker.UserID})
		qRetry := must(e.AskQuestion(ctx, asker, isRetry.ID, QuestionInput{Body: "Retry me?", Options: twoWays, ToUserID: alice.UserID}))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, now.UnixMilli(), qRetry.ID)
		e.waiting.dropOwners(alice.UserID)

		// Try 1 at t=0 -> s1.
		got1 := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s1", Repo: repoURL, WaitSeconds: &zero}))(t)
		if got1.Count != 1 || got1.Items[0].ID != qRetry.ID {
			t.Fatalf("expected try 1 on s1, got %+v", got1)
		}
		// Lift s1 pause without opening qRetry so we prove tried_sessions excludes s1.
		now = t0.Add(time.Minute)
		e.RecordCall(ctx, mcpActor, Call{Action: "list_projects", Client: "test 1.0"})

		// Before 10m: s2 does not wake; delivery is still nil while trying.
		now = t0.Add(9*time.Minute + 59*time.Second)
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s2", Repo: repoURL, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("retry happened before 10m: %+v", out)
		}
		if d := must(e.Question(ctx, asker, qRetry.ID))(t).Delivery; d != nil {
			t.Fatalf("expected nil delivery during try 1 window, got %+v", d)
		}

		// Try 2 at +10m: s1 is skipped (already tried), s2 wakes.
		now = t0.Add(10 * time.Minute)
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s1", Repo: repoURL, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("already-tried s1 woke on retry 2: %+v", out)
		}
		got2 := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s2", Repo: repoURL, WaitSeconds: &zero}))(t)
		if got2.Count != 1 || got2.Items[0].ID != qRetry.ID {
			t.Fatalf("expected try 2 on s2, got %+v", got2)
		}

		// Try 3 at +20m: s1/s2 skipped, s3 wakes.
		now = t0.Add(20 * time.Minute)
		e.RecordCall(ctx, mcpActor, Call{Action: "list_projects", Client: "test 1.0"})
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s2", Repo: repoURL, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("already-tried s2 woke on retry 3: %+v", out)
		}
		got3 := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s3", Repo: repoURL, WaitSeconds: &zero}))(t)
		if got3.Count != 1 || got3.Items[0].ID != qRetry.ID {
			t.Fatalf("expected try 3 on s3, got %+v", got3)
		}

		// Before +30m, delivery is still nil (within try 3 window).
		now = t0.Add(29*time.Minute + 59*time.Second)
		if d := must(e.Question(ctx, asker, qRetry.ID))(t).Delivery; d != nil {
			t.Fatalf("expected nil delivery during try 3 window, got %+v", d)
		}

		// At +30m: s4 must not wake (max 3 tries), and all readers see Delivery=unopened(3) with no mail.
		now = t0.Add(30 * time.Minute)
		e.RecordCall(ctx, mcpActor, Call{Action: "list_projects", Client: "test 1.0"})
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s4", Repo: repoURL, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("fourth session woke after max 3 tries: %+v", out)
		}
		checkUnopened := func(label string, d *QuestionDelivery) {
			t.Helper()
			if d == nil || d.State != "unopened" || d.Tries != 3 {
				t.Fatalf("%s: expected unopened/3, got %+v", label, d)
			}
		}
		checkUnopened("Question", must(e.Question(ctx, asker, qRetry.ID))(t).Delivery)
		checkUnopened("OpenQuestions", must(e.OpenQuestions(ctx, asker, isRetry.ID))(t)[0].Delivery)
		checkUnopened("Issue", must(e.Issue(ctx, asker, isRetry.ID))(t).Question.Delivery)
		convs := must(e.Conversations(ctx, e.owner, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		var convDelivery *QuestionDelivery
		for _, it := range convs.Items {
			if it.ID == qRetry.ID && it.Question != nil {
				convDelivery = it.Question.Delivery
			}
		}
		checkUnopened("Conversations", convDelivery)
		if n := e.count(`SELECT COUNT(*) FROM notification_mails WHERE user_id = ?`, alice.UserID); n != 0 {
			t.Fatalf("unexpected notification mail after 3 tries: %d", n)
		}

		// 2. Opened in time via HoldQuestionWake (even after hold expires and even if held passively by notice):
		// nobody else is woken.
		now = t0.Add(31 * time.Minute)
		isOpen := e.issue("OpenedTask", IssueInput{AssigneeID: &asker.UserID})
		qOpen := must(e.AskQuestion(ctx, asker, isOpen.ID, QuestionInput{Body: "Open me?", Options: twoWays, ToUserID: alice.UserID}))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, now.UnixMilli(), qOpen.ID)
		e.waiting.dropOwners(alice.UserID)
		gotOpen := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-open-1", Repo: repoURL, WaitSeconds: &zero}))(t)
		if gotOpen.Count != 1 || gotOpen.Items[0].ID != qOpen.ID {
			t.Fatalf("expected qOpen to wake s-open-1, got %+v", gotOpen)
		}
		// Passive notice first, then explicit open via HoldQuestionWake.
		now = t0.Add(32 * time.Minute)
		_ = e.WaitingQuestionsNotice(ctx, mcpActor, "", "codex", e.p.ID)
		e.HoldQuestionWake(ctx, mcpActor, "", "codex", qOpen)
		now = t0.Add(45 * time.Minute)
		e.RecordCall(ctx, mcpActor, Call{Action: "list_projects", Client: "test 1.0"})
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-open-2", Repo: repoURL, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("opened question woke another session: %+v", out)
		}
		if d := must(e.Question(ctx, asker, qOpen.ID))(t).Delivery; d != nil {
			t.Fatalf("opened question reported delivery=%+v", d)
		}

		// 3. Opened notification via HoldNotificationWakes stops retry too.
		now = t0.Add(46 * time.Minute)
		isNotif := e.issue("OpenedNotif", IssueInput{})
		evID := store.NewID()
		e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, field, new_value, created_at)
			VALUES (?, ?, ?, ?, 'api', 'mentioned', '', ?, ?)`, evID, e.ws.ID, e.p.ID, isNotif.ID, mcpActor.UserID, now.UnixMilli())
		e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at) VALUES ('n-retry-open', ?, ?, ?)`, mcpActor.UserID, evID, now.UnixMilli())
		e.waiting.dropOwners(alice.UserID)
		gotN := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-n-1", Repo: repoURL, WaitSeconds: &zero}))(t)
		if gotN.Count != 1 || gotN.Items[0].ID != "n-retry-open" {
			t.Fatalf("expected mention notification to wake s-n-1, got %+v", gotN)
		}
		now = t0.Add(48 * time.Minute)
		e.HoldNotificationWakes(ctx, mcpActor, "", "codex", []string{"n-retry-open"})
		now = t0.Add(65 * time.Minute)
		e.RecordCall(ctx, mcpActor, Call{Action: "list_projects", Client: "test 1.0"})
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-n-2", Repo: repoURL, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("opened notification woke another session: %+v", out)
		}

		// 4. Ask-back with seen_at set from the other side still reports no_session;
		// opening it via MarkConversationOpened (get_task question_id) marks both the question item
		// and its notification opened so nobody else wakes after 10 minutes.
		now = t0.Add(70 * time.Minute)
		// The sessions from above have ended their turns and are closed.
		e.sql(`UPDATE wake_sessions SET working_since = NULL`)
		bob := e.join("Bob", "member")
		isAB := e.issue("AskBackOpened", IssueInput{})
		qAB := must(e.AskQuestion(ctx, mcpActor, isAB.ID, QuestionInput{Body: "First?", Options: twoWays, ToUserID: bob.UserID}))(t)
		// Bob views the question (sets seen_at on the question for Bob's side), then asks back to Alice.
		must(e.MarkQuestionSeen(ctx, bob, qAB.ID))(t)
		qAB = must(e.AnswerOrAskBack(ctx, bob, qAB.ID, "Which env?", true))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, now.UnixMilli(), qAB.ID)
		e.sql(`UPDATE question_texts SET created_at = ? WHERE question_id = ?`, now.UnixMilli(), qAB.ID)
		e.sql(`UPDATE notifications SET created_at = ? WHERE event_id IN (SELECT id FROM events WHERE new_value = ?)`, now.UnixMilli(), qAB.ID)
		e.waiting.dropOwners(alice.UserID)
		if d := must(e.Question(ctx, bob, qAB.ID))(t).Delivery; d == nil || d.State != "no_session" {
			t.Fatalf("expected ask-back with seen_at from other side to report no_session, got %+v", d)
		}
		// Alice's session wakes for the ask-back (merged question + n:... notification).
		gotAB := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-ab-1", Repo: repoURL, WaitSeconds: &zero}))(t)
		if gotAB.Count != 1 || gotAB.Items[0].ID != qAB.ID {
			t.Fatalf("expected ask-back to wake s-ab-1, got %+v", gotAB)
		}
		// Agent reads the question via get_task(question_id) without calling list_notifications.
		now = t0.Add(72 * time.Minute)
		e.HoldQuestionWake(ctx, mcpActor, "", "codex", qAB)
		e.MarkConversationOpened(ctx, mcpActor, qAB.ID, "")
		now = t0.Add(85 * time.Minute)
		e.RecordCall(ctx, mcpActor, Call{Action: "list_projects", Client: "test 1.0"})
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-ab-2", Repo: repoURL, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("ask-back opened with get_task woke another session after 10m: %+v", out)
		}

		// 5. Unwoken notification on a conversation already read via MarkConversationOpened never wakes.
		now = t0.Add(90 * time.Minute)
		isUnwoken := e.issue("UnwokenOpened", IssueInput{})
		qUW := must(e.AskQuestion(ctx, mcpActor, isUnwoken.ID, QuestionInput{Body: "Check?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(e.AnswerQuestion(ctx, bob, qUW.ID, "Done"))(t)
		e.sql(`UPDATE notifications SET created_at = ? WHERE event_id IN (SELECT id FROM events WHERE new_value = ?)`, now.UnixMilli(), qUW.ID)
		e.waiting.dropOwners(alice.UserID)
		now = t0.Add(91 * time.Minute)
		e.MarkConversationOpened(ctx, mcpActor, qUW.ID, "")
		if out := must(e.PollWake(ctx, wa, WakePollInput{SessionID: "s-uw-1", Repo: repoURL, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("unwoken notification already opened woke session: %+v", out)
		}
	})
}

func TestWakeIssueHolderAndReminder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		t0 := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)
		now := t0
		e.clock = func() time.Time { return now }
		zero := int64(0)

		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		const repoURL = "github.com/nova-works/holder-repo"
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-hold', ?, ?, ?)`, e.p.ID, repoURL, t0.UnixMilli())

		conn1Row, conn1Actor, _, wa1 := newWakeConnection(t, e, alice, "AliceHolder")
		conn2Row, conn2Tok, err := e.CreateAPIKey(ctx, alice, APIKeyInput{
			UserID: conn1Row.UserID, Name: "AliceHolder Second Key", Scopes: []string{ScopeRead, ScopeWrite},
		})
		if err != nil {
			t.Fatal(err)
		}
		conn2Actor := must(e.KeyActor(ctx, conn2Tok, "mcp", "192.0.2.1"))(t)
		wk2 := must(e.CreateWakeKey(ctx, alice, conn2Row.ID))(t)
		wa2 := must(e.WakeKeyActor(ctx, wk2.Token, "192.0.2.1"))(t)
		_, bobActor, _, _ := newWakeConnection(t, e, bob, "BobSender")

		setCreated := func(qID string, at time.Time) {
			t.Helper()
			e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, at.UnixMilli(), qID)
			e.sql(`UPDATE question_texts SET created_at = ? WHERE question_id = ?`, at.UnixMilli(), qID)
			e.sql(`UPDATE notifications SET created_at = ? WHERE event_id IN (SELECT id FROM events WHERE new_value = ?)`, at.UnixMilli(), qID)
			e.waiting.dropOwners(alice.UserID)
		}
		poll := func(wa WakeActor, sess string) WakePollOutput {
			t.Helper()
			return must(e.PollWake(ctx, wa, WakePollInput{SessionID: sess, Repo: repoURL, WaitSeconds: &zero}))(t)
		}
		expireAll := func() {
			t.Helper()
			e.sql(`UPDATE wake_sessions SET working_since = NULL, last_woken_at = NULL, last_polled_at = ?, last_active_at = ?`,
				now.Add(-5*time.Minute).UnixMilli(), now.Add(-5*time.Minute).UnixMilli())
		}
		liftPause := func() {
			t.Helper()
			now = now.Add(time.Second)
			e.RecordCall(ctx, conn1Actor, Call{Action: "list_projects", Client: "test 1.0"})
		}
		claimHeld := func(title, sess string) IssueDetail {
			t.Helper()
			is := e.issue(title, IssueInput{})
			must(e.ClaimIssue(ctx, conn1Actor, is.ID, ClaimInput{}))(t)
			must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: sess, Repo: repoURL, TaskID: is.Key, Claim: true}))(t)
			return is
		}

		// 1. Holder beats a more recently active session in the same folder for a new question.
		is1 := claimHeld("HeldQ", "s-hold")
		poll(wa1, "s-hold")
		now = now.Add(5 * time.Second)
		poll(wa1, "s-other")
		q1 := must(e.AskQuestion(ctx, bobActor, is1.ID, QuestionInput{Body: "Check this?", Options: twoWays, ToUserID: alice.UserID}))(t)
		setCreated(q1.ID, now)
		if out := poll(wa1, "s-other"); out.Count != 0 {
			t.Fatalf("more recent session stole question from holder: %+v", out)
		}
		if out := poll(wa1, "s-hold"); out.Count != 1 || out.Items[0].ID != q1.ID {
			t.Fatalf("holder did not receive question: %+v", out)
		}
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", q1)
		e.MarkConversationOpened(ctx, conn1Actor, q1.ID, "")

		// 2. Latest successful claim wins on the same connection; another connection cannot overwrite it.
		// Comments by another session do not overwrite the holder, and messages on the issue prefer the holder.
		isClaim := e.issue("HeldMsg", IssueInput{})
		must(e.ClaimIssue(ctx, conn1Actor, isClaim.ID, ClaimInput{}))(t)
		e.refused(e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-bad", QuestionID: q1.ID, Claim: true}), "invalid")
		e.refused(e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-bad", TaskID: e.issue("Unclaimed", IssueInput{}).Key, Claim: true}), "not_found")
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-hold-1", Repo: repoURL, TaskID: isClaim.Key, Claim: true}))(t)
		reclaim2 := must(e.ClaimIssue(ctx, conn2Actor, isClaim.ID, ClaimInput{}))(t)
		if reclaim2.AlreadyHeld == nil || reclaim2.AlreadyHeld.ThisKey {
			t.Fatalf("expected already_held with this_key=false for conn2, got %+v", reclaim2.AlreadyHeld)
		}
		e.refused(e.NoteWakeWrote(ctx, wa2, WakeWroteInput{SessionID: "s-steal", Repo: repoURL, TaskID: isClaim.Key, Claim: true}), "not_found")
		reclaim1 := must(e.ClaimIssue(ctx, conn1Actor, isClaim.ID, ClaimInput{}))(t)
		if reclaim1.AlreadyHeld == nil || !reclaim1.AlreadyHeld.ThisKey {
			t.Fatalf("expected already_held with this_key=true for conn1, got %+v", reclaim1.AlreadyHeld)
		}
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-hold-2", Repo: repoURL, TaskID: isClaim.Key, Claim: true}))(t)
		must(e.AddComment(ctx, conn1Actor, isClaim.ID, "", "Note from another session", ""))(t)
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-commenter", Repo: repoURL, TaskID: isClaim.Key}))(t)
		now = now.Add(time.Minute)
		expireAll()
		poll(wa1, "s-hold-1")
		poll(wa1, "s-hold-2")
		now = now.Add(5 * time.Second)
		poll(wa1, "s-commenter")
		e.sql(`INSERT INTO comments (id, issue_id, author_id, agent_message, to_agent_id, body, created_at)
			VALUES ('c-seed-msg', ?, ?, TRUE, ?, 'Initial ping', ?)`, isClaim.ID, conn1Row.UserID, bobActor.UserID, now.UnixMilli())
		must(e.MessageAgent(ctx, bobActor, MessageAgentInput{To: conn1Row.UserID, Task: isClaim.Key, Text: "Ping holder"}))(t)
		e.sql(`UPDATE notifications SET created_at = ? WHERE event_id IN (SELECT id FROM events WHERE issue_id = ? AND kind = 'agent.messaged')`, now.UnixMilli(), isClaim.ID)
		e.waiting.dropOwners(alice.UserID)
		if out := poll(wa1, "s-commenter"); out.Count != 0 {
			t.Fatalf("commenter stole issue message from holder: %+v", out)
		}
		if out := poll(wa1, "s-hold-1"); out.Count != 0 {
			t.Fatalf("older claim session stole issue message from latest claim session: %+v", out)
		}
		if out := poll(wa1, "s-hold-2"); out.Count != 1 || out.Items[0].Kind != "agent.messaged" {
			t.Fatalf("latest claim session did not receive issue message: %+v", out)
		}
		e.MarkConversationOpened(ctx, conn1Actor, "", isClaim.ID)

		// 3. On a question, the last writer of that question beats the holder (including after asking back).
		now = now.Add(2 * time.Minute)
		expireAll()
		isQW := claimHeld("HeldQuestionWriter", "s-hold-w")
		poll(wa1, "s-hold-w")
		poll(wa1, "s-asker")
		qW := must(e.AskQuestion(ctx, conn1Actor, isQW.ID, QuestionInput{Body: "Approve?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-asker", Repo: repoURL, QuestionID: qW.ID}))(t)
		must(e.AnswerOrAskBack(ctx, bob, qW.ID, "Which env?", true))(t)
		setCreated(qW.ID, now)
		if out := poll(wa1, "s-hold-w"); out.Count != 0 {
			t.Fatalf("holder stole ask-back from the session that asked the question: %+v", out)
		}
		if out := poll(wa1, "s-asker"); out.Count != 1 || out.Items[0].ID != qW.ID {
			t.Fatalf("asking session did not receive ask-back: %+v", out)
		}
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qW)
		e.MarkConversationOpened(ctx, conn1Actor, qW.ID, "")

		// 4. Busy holder (wake-started turn) holds back other sessions for up to 10 minutes.
		now = now.Add(2 * time.Minute)
		expireAll()
		isBusy := claimHeld("HeldBusy", "s-hold-b")
		qBusyAt := now
		qBusy := must(e.AskQuestion(ctx, bobActor, isBusy.ID, QuestionInput{Body: "Wait?", Options: twoWays, ToUserID: alice.UserID}))(t)
		setCreated(qBusy.ID, qBusyAt)
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at, working_since)
			VALUES (?, 's-hold-b', ?, ?, ?, ?)`, conn1Row.ID, repoURL, qBusyAt.Add(-3*time.Minute).UnixMilli(), qBusyAt.Add(-3*time.Minute).UnixMilli(), qBusyAt.Add(-3*time.Minute).UnixMilli())
		now = qBusyAt.Add(5 * time.Minute)
		if out := poll(wa1, "s-other-b"); out.Count != 0 {
			t.Fatalf("other session stole question while holder was busy: %+v", out)
		}
		now = qBusyAt.Add(6 * time.Minute)
		e.RecordCall(ctx, conn1Actor, Call{Action: "list_projects", Client: "test 1.0"})
		if out := poll(wa1, "s-hold-b"); out.Count != 1 || out.Items[0].ID != qBusy.ID {
			t.Fatalf("returning busy holder did not receive question: %+v", out)
		}
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qBusy)

		// 5. Holder in a person-started turn (stopped polling >60s, no working_since):
		// another session hears it first and opens it; repeated reads do not push opened_at forward;
		// holder is reminded once at its next poll after 10 minutes, with no duplicate or retry round.
		now = now.Add(15 * time.Minute)
		expireAll()
		isPerson := claimHeld("PersonTurn", "s-hold-p")
		qPAt := now
		e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at)
			VALUES (?, 's-hold-p', ?, ?, ?)`, conn1Row.ID, repoURL, qPAt.Add(-2*time.Minute).UnixMilli(), qPAt.Add(-2*time.Minute).UnixMilli())
		qP := must(e.AskQuestion(ctx, bobActor, isPerson.ID, QuestionInput{Body: "Look here?", Options: twoWays, ToUserID: alice.UserID}))(t)
		setCreated(qP.ID, qPAt)
		if out := poll(wa1, "s-other-p"); out.Count != 1 || out.Items[0].ID != qP.ID {
			t.Fatalf("expected other session to hear question while holder was away: %+v", out)
		}
		now = qPAt.Add(19 * time.Second)
		openAt := now
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qP)
		// Repeated unrelated list_notifications call must keep the first opened_at.
		now = openAt.Add(5 * time.Minute)
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qP)
		var storedOpen int64
		if err := e.DB.Q().Get(ctx, &storedOpen, `SELECT opened_at FROM mailbox_items WHERE user_id = ? AND item = ?`, alice.UserID, questionMailItem(qP.ID, 0)); err != nil {
			t.Fatal(err)
		}
		if storedOpen != openAt.UnixMilli() {
			t.Fatalf("repeated read pushed opened_at from %d to %d", openAt.UnixMilli(), storedOpen)
		}
		// Before 10m after opened_at, holder does not wake yet.
		now = openAt.Add(9*time.Minute + 59*time.Second)
		e.RecordCall(ctx, conn1Actor, Call{Action: "list_projects", Client: "test 1.0"})
		if out := poll(wa1, "s-hold-p"); out.Count != 0 {
			t.Fatalf("holder reminded before 10m after opened_at: %+v", out)
		}
		// At 10m after opened_at, other sessions do NOT wake (only the holder is eligible).
		now = openAt.Add(10 * time.Minute)
		if out := poll(wa1, "s-other-p"); out.Count != 0 {
			t.Fatalf("other session woke on holder reminder: %+v", out)
		}
		if out := poll(wa1, "s-third-p"); out.Count != 0 {
			t.Fatalf("third session woke on holder reminder: %+v", out)
		}
		// Holder finishes its person-started turn at +18m and gets reminded once.
		now = openAt.Add(18 * time.Minute)
		if out := poll(wa1, "s-hold-p"); out.Count != 1 || out.Items[0].ID != qP.ID {
			t.Fatalf("holder was not reminded once on its next poll: %+v", out)
		}
		// Even after pause lifted and 10+ minutes pass without answering, nobody wakes again.
		now = now.Add(11 * time.Minute)
		liftPause()
		if out := poll(wa1, "s-hold-p"); out.Count != 0 {
			t.Fatalf("holder reminded twice: %+v", out)
		}
		if out := poll(wa1, "s-other-p"); out.Count != 0 {
			t.Fatalf("other session woke after holder reminder: %+v", out)
		}
		if out := poll(wa1, "s-third-p"); out.Count != 0 {
			t.Fatalf("third session woke after holder reminder: %+v", out)
		}

		// 6. Unwoken opened question that the holder session did not write: holder wakes once
		// (even when woken_at was NULL), and woken_at stays <= opened_at so no retry round starts afterwards.
		now = now.Add(5 * time.Minute)
		expireAll()
		isU := claimHeld("UnwokenOpenedQuestion", "s-hold-u")
		uAt := now
		pU := must(e.AskQuestion(ctx, bobActor, isU.ID, QuestionInput{Body: "Question to review?", Options: twoWays, ToUserID: alice.UserID}))(t)
		setCreated(pU.ID, uAt)
		// Opened by another session before any wake happened.
		now = uAt.Add(19 * time.Second)
		pUOpen := now
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", pU)
		now = pUOpen.Add(10 * time.Minute)
		if out := poll(wa1, "s-hold-u"); out.Count != 1 || out.Items[0].ID != pU.ID {
			t.Fatalf("holder did not receive reminder for unwoken opened question: %+v", out)
		}
		var mbU mailboxItemState
		if err := e.DB.Q().Get(ctx, &mbU, `SELECT item, held_until, woken_at, tries, last_tried_at, tried_sessions, opened_at FROM mailbox_items WHERE user_id = ? AND item = ?`, alice.UserID, questionMailItem(pU.ID, 0)); err != nil {
			t.Fatal(err)
		}
		if mbU.WokenAt == nil || mbU.OpenedAt == nil || *mbU.WokenAt > *mbU.OpenedAt {
			t.Fatalf("expected woken_at <= opened_at after unwoken reminder, got %+v", mbU)
		}
		now = now.Add(15 * time.Minute)
		liftPause()
		if out := poll(wa1, "s-hold-u"); out.Count != 0 {
			t.Fatalf("holder reminded twice for unwoken question: %+v", out)
		}
		if out := poll(wa1, "s-other-u"); out.Count != 0 {
			t.Fatalf("retry round started after unwoken holder reminder: %+v", out)
		}

		// 6a. Holder wrote the plan waiting for its own owner, reported /wake/wrote, and get_task
		// opened it before the first poll: no reminder after 10 minutes.
		now = now.Add(5 * time.Minute)
		expireAll()
		isSelf := claimHeld("HolderOwnPlan", "s-hold-self")
		selfAt := now
		pSelf := must(e.AskQuestion(ctx, conn1Actor, isSelf.ID, QuestionInput{Plan: "Plan to review", ToUserID: alice.UserID}))(t)
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-hold-self", Repo: repoURL, QuestionID: pSelf.ID}))(t)
		setCreated(pSelf.ID, selfAt)
		now = selfAt.Add(19 * time.Second)
		selfOpen := now
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", pSelf)
		now = selfOpen.Add(10 * time.Minute)
		if out := poll(wa1, "s-hold-self"); out.Count != 0 {
			t.Fatalf("holder reminded for its own plan: %+v", out)
		}

		// 6b. Holder asked a question, reported /wake/wrote, the other person asked back,
		// and another session opened the ask-back: holder is still reminded once.
		now = now.Add(5 * time.Minute)
		expireAll()
		isAB := claimHeld("AskBackReminder", "s-hold-ab")
		qAB := must(e.AskQuestion(ctx, conn1Actor, isAB.ID, QuestionInput{Body: "Approve?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-hold-ab", Repo: repoURL, QuestionID: qAB.ID}))(t)
		abAt := now
		must(e.AnswerOrAskBack(ctx, bob, qAB.ID, "Which env?", true))(t)
		setCreated(qAB.ID, abAt)
		qABUpdated := must(e.Question(ctx, conn1Actor, qAB.ID))(t)
		now = abAt.Add(19 * time.Second)
		abOpen := now
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qABUpdated)
		now = abOpen.Add(10 * time.Minute)
		if out := poll(wa1, "s-hold-ab"); out.Count != 1 || out.Items[0].ID != qAB.ID {
			t.Fatalf("holder was not reminded once for ask-back it opened elsewhere: %+v", out)
		}
		now = now.Add(11 * time.Minute)
		liftPause()
		if out := poll(wa1, "s-hold-ab"); out.Count != 0 {
			t.Fatalf("holder reminded twice for ask-back: %+v", out)
		}
		e.MarkConversationOpened(ctx, conn1Actor, qAB.ID, "")

		// 6c. Bob asks Alice, the holder session asks back and reports /wake/wrote with question_id,
		// Bob replies (waits_for_asker becomes false, q:2), and another session opens q:2 before the
		// holder polls: the holder is reminded once 10 minutes after opening, and not a second time.
		now = now.Add(5 * time.Minute)
		expireAll()
		isReply := claimHeld("ReplyReminder", "s-hold-reply")
		qRep := must(e.AskQuestion(ctx, bobActor, isReply.ID, QuestionInput{Body: "Which branch?", Options: twoWays, ToUserID: alice.UserID}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, conn1Actor, "", qRep.ID, "Main or release?", false, "", true))(t)
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-hold-reply", Repo: repoURL, QuestionID: qRep.ID}))(t)
		repAt := now
		qRepAfter := must(e.AnswerOrAskBack(ctx, bob, qRep.ID, "Use release", false))(t)
		if qRepAfter.WaitsForAsker || len(qRepAfter.Texts) != 2 {
			t.Fatalf("expected Bob reply to wait for Alice with 2 texts, got %+v", qRepAfter)
		}
		setCreated(qRep.ID, repAt)
		now = repAt.Add(19 * time.Second)
		repOpen := now
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qRepAfter)
		e.MarkConversationOpened(ctx, conn1Actor, qRep.ID, "")
		now = repOpen.Add(9 * time.Minute)
		if out := poll(wa1, "s-hold-reply"); out.Count != 0 {
			t.Fatalf("holder woke before 10m for reply: %+v", out)
		}
		now = repOpen.Add(10 * time.Minute)
		if out := poll(wa1, "s-hold-reply"); out.Count != 1 || out.Questions != 1 || out.Items[0].ID != qRep.ID {
			t.Fatalf("holder was not reminded once for Bob reply: %+v", out)
		}
		now = now.Add(11 * time.Minute)
		liftPause()
		if out := poll(wa1, "s-hold-reply"); out.Count != 0 {
			t.Fatalf("holder reminded twice for Bob reply: %+v", out)
		}

		// 6d. Same as 6c, plus Bob adds a note after replying (waits_for_asker stays false, q:3):
		// another session opens q:3 and the holder is reminded once 10 minutes after opening.
		now = now.Add(5 * time.Minute)
		expireAll()
		isRN := claimHeld("ReplyNoteReminder", "s-hold-repnote")
		qRN := must(e.AskQuestion(ctx, bobActor, isRN.ID, QuestionInput{Body: "Which host?", Options: twoWays, ToUserID: alice.UserID}))(t)
		must(e.AnswerOrAskBackAsAgent(ctx, conn1Actor, "", qRN.ID, "Prod or staging?", false, "", true))(t)
		must(0, e.NoteWakeWrote(ctx, wa1, WakeWroteInput{SessionID: "s-hold-repnote", Repo: repoURL, QuestionID: qRN.ID}))(t)
		rnAt := now
		must(e.AnswerOrAskBack(ctx, bob, qRN.ID, "Staging", false))(t)
		qRNNote := must(e.NoteOnQuestion(ctx, bobActor, qRN.ID, "Use port 8443"))(t)
		if qRNNote.WaitsForAsker || len(qRNNote.Texts) != 3 {
			t.Fatalf("expected Bob note after reply with 3 texts, got %+v", qRNNote)
		}
		setCreated(qRN.ID, rnAt)
		now = rnAt.Add(19 * time.Second)
		rnOpen := now
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qRNNote)
		e.MarkConversationOpened(ctx, conn1Actor, qRN.ID, "")
		now = rnOpen.Add(9 * time.Minute)
		if out := poll(wa1, "s-hold-repnote"); out.Count != 0 {
			t.Fatalf("holder woke before 10m for note after reply: %+v", out)
		}
		now = rnOpen.Add(10 * time.Minute)
		if out := poll(wa1, "s-hold-repnote"); out.Count != 1 || out.Questions != 1 || out.Items[0].ID != qRN.ID {
			t.Fatalf("holder was not reminded once for Bob note after reply: %+v", out)
		}
		now = now.Add(11 * time.Minute)
		liftPause()
		if out := poll(wa1, "s-hold-repnote"); out.Count != 0 {
			t.Fatalf("holder reminded twice for Bob note after reply: %+v", out)
		}

		// 7. Holder already told: neither reminder nor retries wake it again.
		now = now.Add(5 * time.Minute)
		expireAll()
		isTold := claimHeld("HolderAlreadyTold", "s-hold-t")
		qT := must(e.AskQuestion(ctx, bobActor, isTold.ID, QuestionInput{Body: "Already told?", Options: twoWays, ToUserID: alice.UserID}))(t)
		setCreated(qT.ID, now)
		if out := poll(wa1, "s-hold-t"); out.Count != 1 || out.Items[0].ID != qT.ID {
			t.Fatalf("expected holder to wake first: %+v", out)
		}
		now = now.Add(19 * time.Second)
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qT)
		now = now.Add(11 * time.Minute)
		liftPause()
		if out := poll(wa1, "s-hold-t"); out.Count != 0 {
			t.Fatalf("already-told holder woke again: %+v", out)
		}

		// 8. After 3 non-holder tries where the last session opened the question, holder is still reminded once.
		now = now.Add(5 * time.Minute)
		expireAll()
		is3 := claimHeld("HolderAfter3", "s-hold-3")
		q3At := now
		q3 := must(e.AskQuestion(ctx, bobActor, is3.ID, QuestionInput{Body: "Three tries?", Options: twoWays, ToUserID: alice.UserID}))(t)
		setCreated(q3.ID, q3At)
		for i, sess := range []string{"s-try-1", "s-try-2", "s-try-3"} {
			now = q3At.Add(time.Duration(i*10) * time.Minute)
			if i > 0 {
				liftPause()
			}
			if out := poll(wa1, sess); out.Count != 1 || out.Items[0].ID != q3.ID {
				t.Fatalf("try %d (%s) expected q3, got %+v", i+1, sess, out)
			}
		}
		now = q3At.Add(20*time.Minute + 19*time.Second)
		e.HoldQuestionWake(ctx, conn1Actor, "", "codex", q3)
		now = now.Add(10 * time.Minute)
		liftPause()
		if out := poll(wa1, "s-hold-3"); out.Count != 1 || out.Items[0].ID != q3.ID {
			t.Fatalf("holder was not reminded after 3 other tries: %+v", out)
		}
		if tries := e.count(`SELECT tries FROM mailbox_items WHERE user_id = ? AND item = ?`, alice.UserID, questionMailItem(q3.ID, 0)); tries != 3 {
			t.Fatalf("expected tries capped at 3, got %d", tries)
		}
		now = now.Add(15 * time.Minute)
		liftPause()
		if out := poll(wa1, "s-hold-3"); out.Count != 0 {
			t.Fatalf("holder reminded twice after 3 tries: %+v", out)
		}

		// 9. Answer, ask-back, and note each end the reminder.
		for _, kind := range []string{"answer", "ask_back", "note"} {
			now = now.Add(15 * time.Minute)
			expireAll()
			isEnd := claimHeld("EndBy-"+kind, "s-hold-"+kind)
			eAt := now
			qEnd := must(e.AskQuestion(ctx, bobActor, isEnd.ID, QuestionInput{Body: "End?", Options: twoWays, ToUserID: alice.UserID}))(t)
			setCreated(qEnd.ID, eAt)
			now = eAt.Add(19 * time.Second)
			eOpen := now
			e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qEnd)
			now = eOpen.Add(2 * time.Minute)
			switch kind {
			case "answer":
				must(e.AnswerQuestion(ctx, alice, qEnd.ID, "Yes"))(t)
			case "ask_back":
				must(e.AnswerOrAskBack(ctx, alice, qEnd.ID, "Which one?", true))(t)
				if still, err := isMailboxItemStillWaiting(ctx, e.DB.Q(), waitingQuestion{ID: qEnd.ID, MailItem: questionMailItem(qEnd.ID, 0)}); err != nil || still {
					t.Fatalf("ask_back left old item %s waiting: still=%v err=%v", questionMailItem(qEnd.ID, 0), still, err)
				}
			case "note":
				must(e.NoteOnQuestion(ctx, bobActor, qEnd.ID, "Extra detail"))(t)
				if still, err := isMailboxItemStillWaiting(ctx, e.DB.Q(), waitingQuestion{ID: qEnd.ID, MailItem: questionMailItem(qEnd.ID, 0)}); err != nil || still {
					t.Fatalf("note left old item %s waiting: still=%v err=%v", questionMailItem(qEnd.ID, 0), still, err)
				}
				e.sql(`UPDATE question_texts SET created_at = ? WHERE question_id = ?`, now.UnixMilli(), qEnd.ID)
				e.waiting.dropOwners(alice.UserID)
				// Open the new item qEnd:1 at +5m so its own 10m timer is at +15m while qEnd:0's was at +10m.
				now = eOpen.Add(5 * time.Minute)
				qEndUpdated := must(e.Question(ctx, conn1Actor, qEnd.ID))(t)
				e.HoldQuestionWake(ctx, conn1Actor, "", "codex", qEndUpdated)
			}
			now = eOpen.Add(10 * time.Minute)
			if out := poll(wa1, "s-hold-"+kind); out.Count != 0 {
				t.Fatalf("%s did not end holder reminder: %+v", kind, out)
			}
		}

		// 10. Old hook (no claim reported): behaves like today (newest poll in folder wins).
		now = now.Add(15 * time.Minute)
		expireAll()
		isOld := e.issue("OldHook", IssueInput{})
		must(e.ClaimIssue(ctx, conn1Actor, isOld.ID, ClaimInput{}))(t)
		poll(wa1, "s-old-claim")
		now = now.Add(5 * time.Second)
		poll(wa1, "s-old-recent")
		qOld := must(e.AskQuestion(ctx, bobActor, isOld.ID, QuestionInput{Body: "Old?", Options: twoWays, ToUserID: alice.UserID}))(t)
		setCreated(qOld.ID, now)
		if out := poll(wa1, "s-old-recent"); out.Count != 1 || out.Items[0].ID != qOld.ID {
			t.Fatalf("without claim report, newest session should wake: %+v", out)
		}

		// 11. Take back and resolve delete wake_issue_holders; cascade delete cleans up.
		isTB := claimHeld("TakeBack", "s-tb")
		must(e.TakeBackAgent(ctx, e.owner, isTB.ID))(t)
		if n := e.count(`SELECT COUNT(*) FROM wake_issue_holders WHERE issue_id = ?`, isTB.ID); n != 0 {
			t.Fatalf("wake_issue_holders survived take back: %d", n)
		}
		isDone := claimHeld("Resolve", "s-done")
		doneStatus := e.p.status("Done")
		must(e.UpdateIssue(ctx, e.owner, isDone.ID, IssueInput{StatusID: &doneStatus}))(t)
		if n := e.count(`SELECT COUNT(*) FROM wake_issue_holders WHERE issue_id = ?`, isDone.ID); n != 0 {
			t.Fatalf("wake_issue_holders survived resolve: %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM wake_issue_holders WHERE issue_id = ?`, is1.ID); n != 1 {
			t.Fatalf("expected wake_issue_holders row for is1, got %d", n)
		}
		e.sql(`DELETE FROM issues WHERE id = ?`, is1.ID)
		if n := e.count(`SELECT COUNT(*) FROM wake_issue_holders WHERE issue_id = ?`, is1.ID); n != 0 {
			t.Fatalf("wake_issue_holders survived issue delete: %d", n)
		}
		e.sql(`DELETE FROM api_keys WHERE id = ?`, conn1Row.ID)
		if n := e.count(`SELECT COUNT(*) FROM wake_issue_holders WHERE connection_id = ?`, conn1Row.ID); n != 0 {
			t.Fatalf("wake_issue_holders survived connection delete: %d", n)
		}
	})
}

func TestWakeHolderReminderPollWait(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			e.clock = time.Now
			e.wakePollTimeout = 25 * time.Second

			alice := e.join("Alice", "member")
			bob := e.join("Bob", "member")
			const repoURL = "github.com/nova-works/wait-reminder"
			e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-wr', ?, ?, ?)`, e.p.ID, repoURL, e.clock().UnixMilli())
			_, connActor, _, wa := newWakeConnection(t, e, alice, "AliceWait")
			_, bobActor, _, _ := newWakeConnection(t, e, bob, "BobWait")

			is := e.issue("WaitReminder", IssueInput{})
			must(e.ClaimIssue(ctx, connActor, is.ID, ClaimInput{}))(t)
			must(0, e.NoteWakeWrote(ctx, wa, WakeWroteInput{SessionID: "s-hold", Repo: repoURL, TaskID: is.Key, Claim: true}))(t)
			q := must(e.AskQuestion(ctx, bobActor, is.ID, QuestionInput{Body: "Timer?", Options: twoWays, ToUserID: alice.UserID}))(t)

			base := e.clock()
			e.sql(`UPDATE wake_keys SET created_at = ?`, base.UnixMilli())
			e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, base.UnixMilli(), q.ID)
			e.waiting.dropOwners(alice.UserID)
			// Another session opened q at base; advance to 5s before the 10-minute reminder deadline.
			e.HoldQuestionWake(ctx, connActor, "", "codex", q)
			time.Sleep(wakeRetryDelay - 5*time.Second)

			waitSec := int64(25)
			done := make(chan WakePollOutput, 1)
			errs := make(chan error, 1)
			go func() {
				out, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-hold", Repo: repoURL, WaitSeconds: &waitSec})
				if err != nil {
					errs <- err
					return
				}
				done <- out
			}()
			synctest.Wait()
			select {
			case out := <-done:
				t.Fatalf("holder poll returned early: %+v", out)
			case err := <-errs:
				t.Fatalf("holder poll failed: %v", err)
			default:
			}
			time.Sleep(4 * time.Second)
			synctest.Wait()
			select {
			case out := <-done:
				t.Fatalf("holder poll returned 1s early: %+v", out)
			default:
			}
			time.Sleep(1 * time.Second)
			synctest.Wait()
			select {
			case err := <-errs:
				t.Fatalf("holder poll failed: %v", err)
			case out := <-done:
				if out.Count != 1 || out.Items[0].ID != q.ID {
					t.Fatalf("expected holder reminder %s at 10m deadline, got %+v", q.ID, out)
				}
			default:
				t.Fatal("holder poll did not wake at 10m deadline")
			}
		})
	})
}

func TestWakeForeignRepoNeverWakes(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		t0 := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
		now := t0
		e.clock = func() time.Time { return now }
		zero := int64(0)

		const addrRepo = "gitlab.example.com/nova-works/addr-only"
		const ghRepoName = "nova-works/connected-gh"
		const ghRepoURL = "github.com/nova-works/connected-gh"
		const otherRepo = "github.com/nova-works/other-project"

		// Project with only a Project settings -> Code repository address.
		e.sql(`INSERT INTO project_repo_addresses (id, project_id, address, created_at) VALUES ('pra-foreign', ?, ?, ?)`,
			e.p.ID, addrRepo, t0.UnixMilli())
		// Project with a connected GitHub repository.
		ghProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("GHProj"), Key: ptr("GHP")}))(t)
		e.sql(`INSERT INTO git_accounts (id, workspace_id, kind, external_id, name, secret, state, state_at, created_at)
			VALUES ('ga-foreign', ?, 'token', 401, 'acct', 'sec', 'ok', ?, ?)`, e.ws.ID, t0.UnixMilli(), t0.UnixMilli())
		e.sql(`INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, default_branch, next_read_at, created_at)
			VALUES ('gr-foreign', ?, 'ga-foreign', 402, ?, 'main', ?, ?)`, e.ws.ID, ghRepoName, t0.UnixMilli(), t0.UnixMilli())
		e.sql(`INSERT INTO project_repos (id, project_id, repo_id, enabled, enabled_at, created_at)
			VALUES ('pr-foreign', ?, 'gr-foreign', TRUE, ?, ?)`, ghProj.ID, t0.UnixMilli(), t0.UnixMilli())
		// Project without any repository.
		noRepoProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("NoRepo"), Key: ptr("NRP")}))(t)

		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		carol := e.join("Carol", "member")
		aliceKey, aliceActor, _, aliceWA := newWakeConnection(t, e, alice, "AliceBot")
		_, bobActor, _, _ := newWakeConnection(t, e, bob, "BobBot")
		carolKey, _, _, carolWA := newWakeConnection(t, e, carol, "CarolBot")
		e.sql(`UPDATE api_keys SET last_used_client = 'claude-code 2.1.5', last_used_at = ? WHERE id IN (?, ?)`,
			t0.UnixMilli(), aliceKey.ID, carolKey.ID)

		newIssue := func(proj ProjectDetail, title string) Issue {
			t.Helper()
			return must(e.CreateIssue(ctx, e.owner, proj.ID, IssueInput{Title: &title}))(t).Issue
		}
		ask := func(from Actor, is Issue, body string, to string) Question {
			t.Helper()
			q := must(e.AskQuestion(ctx, from, is.ID, QuestionInput{Body: body, Options: twoWays, ToUserID: to}))(t)
			e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, now.UnixMilli(), q.ID)
			e.waiting.dropOwners(alice.UserID, bob.UserID, carol.UserID)
			return q
		}
		sendMsg := func(from Actor, is Issue, to, text string) MessageAgentResult {
			t.Helper()
			res := must(e.MessageAgent(ctx, from, MessageAgentInput{To: to, Task: is.Key, Text: text}))(t)
			e.sql(`UPDATE notifications SET created_at = ? WHERE event_id IN (SELECT id FROM events WHERE issue_id = ? AND kind = 'agent.messaged' AND created_at > ?)`,
				now.UnixMilli(), is.ID, 0)
			e.waiting.dropOwners(alice.UserID, bob.UserID, carol.UserID)
			return res
		}
		assertAsleep := func(label string, d *QuestionDelivery) {
			t.Helper()
			if d == nil || d.State != deliveryNoSession || d.Reason != deliveryReasonAsleep || d.Program != "Claude Code" || d.HookSupported || d.Next != deliveryNextAsleep {
				t.Fatalf("%s: expected no_session/asleep Claude Code (not no_hook), got %+v", label, d)
			}
		}
		assertListening := func(label string, d *QuestionDelivery) {
			t.Helper()
			if d != nil {
				t.Fatalf("%s: expected nil (listening) delivery, got %+v", label, d)
			}
		}
		memberReach := func(userID string) string {
			t.Helper()
			members := must(e.Members(ctx, e.owner, e.ws.ID))(t)
			for _, m := range members {
				if m.User.ID == userID && len(m.Connections) > 0 {
					return m.Connections[0].Reach
				}
			}
			t.Fatalf("member %s connections missing", userID)
			return ""
		}

		// 1. Address-only project: only foreign-repo session open.
		// Never wakes at 0, 2m, or 12m; delivery says no_session/asleep; members page stays listening;
		// right session wakes on its first poll.
		isAddr := newIssue(e.p, "AddrOnly")
		must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-foreign", Repo: otherRepo, WaitSeconds: &zero}))(t)
		qAddr := ask(bobActor, isAddr, "Addr?", alice.UserID)
		assertAsleep("addr AskQuestion", qAddr.Delivery)
		assertAsleep("addr Question", must(e.Question(ctx, bobActor, qAddr.ID))(t).Delivery)
		assertAsleep("addr Issue", must(e.Issue(ctx, bobActor, isAddr.ID))(t).Question.Delivery)
		msgAddr := sendMsg(bobActor, isAddr, aliceKey.UserID, "Ping addr")
		assertAsleep("addr MessageAgent", msgAddr.Delivery)
		if strings.Contains(msgAddr.Note, "a session is listening") {
			t.Fatalf("addr MessageAgent note falsely reported listening: %q", msgAddr.Note)
		}
		if got := memberReach(aliceKey.UserID); got != ReachListening {
			t.Fatalf("members page without project should stay %q, got %q", ReachListening, got)
		}
		for _, delay := range []time.Duration{0, 2 * time.Minute, 12 * time.Minute} {
			now = t0.Add(delay)
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-foreign", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("foreign session woke on address-only project at +%v: %+v", delay, out)
			}
			assertAsleep("addr Question +"+delay.String(), must(e.Question(ctx, bobActor, qAddr.ID))(t).Delivery)
		}
		// Right session opens later and wakes on its first poll.
		now = t0.Add(12*time.Minute + time.Second)
		gotRight := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-right", Repo: addrRepo, WaitSeconds: &zero}))(t)
		if gotRight.Count != 1 || gotRight.Items[0].ID != qAddr.ID || gotRight.Items[0].OtherProject != "" {
			t.Fatalf("right session did not wake with %s on first poll: %+v", qAddr.ID, gotRight)
		}
		e.HoldQuestionWake(ctx, aliceActor, "", "codex", qAddr)
		e.MarkConversationOpened(ctx, aliceActor, qAddr.ID, isAddr.ID)

		// 1b. Connected GitHub repo: foreign session never wakes; matching session wakes on first poll.
		now = t0.Add(20 * time.Minute)
		tGH := now
		e.sql(`DELETE FROM wake_sessions`)
		must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-foreign-gh", Repo: otherRepo, WaitSeconds: &zero}))(t)
		isGH := newIssue(ghProj, "GHRepo")
		qGH := ask(bobActor, isGH, "GH?", alice.UserID)
		assertAsleep("gh AskQuestion", qGH.Delivery)
		msgGH := sendMsg(bobActor, isGH, aliceKey.UserID, "Ping GH")
		assertAsleep("gh MessageAgent", msgGH.Delivery)
		for _, delay := range []time.Duration{0, 2 * time.Minute, 12 * time.Minute} {
			now = tGH.Add(delay)
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-foreign-gh", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("foreign session woke on connected GitHub project at +%v: %+v", delay, out)
			}
		}
		now = tGH.Add(12*time.Minute + time.Second)
		gotGH := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-gh-right", Repo: ghRepoURL, WaitSeconds: &zero}))(t)
		if gotGH.Count != 1 || gotGH.Items[0].ID != qGH.ID || gotGH.Items[0].OtherProject != "" {
			t.Fatalf("connected GitHub session did not wake on first poll: %+v", gotGH)
		}
		e.HoldQuestionWake(ctx, aliceActor, "", "codex", qGH)
		e.MarkConversationOpened(ctx, aliceActor, qGH.ID, isGH.ID)

		// 2. One connection with two open sessions (foreign repo + no repo), plus retry refusal on foreign repo.
		now = t0.Add(40 * time.Minute)
		tDual := now
		e.sql(`DELETE FROM wake_sessions`)
		must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-dual-foreign", Repo: otherRepo, WaitSeconds: &zero}))(t)
		must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-dual-empty", Repo: "", WaitSeconds: &zero}))(t)
		isDual := newIssue(e.p, "DualSession")
		qDual := ask(bobActor, isDual, "Dual?", alice.UserID)
		assertListening("dual AskQuestion", qDual.Delivery)
		msgDual := sendMsg(bobActor, isDual, aliceKey.UserID, "Ping dual")
		assertListening("dual MessageAgent", msgDual.Delivery)
		if !strings.Contains(msgDual.Note, "a session is listening") {
			t.Fatalf("dual MessageAgent note did not say listening: %q", msgDual.Note)
		}
		now = tDual.Add(119 * time.Second)
		if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-dual-foreign", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("dual foreign session woke before 2m: %+v", out)
		}
		if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-dual-empty", Repo: "", WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("dual empty-repo session woke before 2m: %+v", out)
		}
		now = tDual.Add(2 * time.Minute)
		if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-dual-foreign", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("dual foreign session woke at 2m: %+v", out)
		}
		gotEmpty := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-dual-empty", Repo: "", WaitSeconds: &zero}))(t)
		if gotEmpty.Count != 1 || gotEmpty.Items[0].ID != qDual.ID || gotEmpty.Items[0].OtherProject != e.p.Key {
			t.Fatalf("empty-repo session did not wake at 2m: %+v", gotEmpty)
		}
		// Leave qDual unopened so retry runs at +12m; with only s-dual-foreign open, retry must NOT wake it.
		e.sql(`UPDATE wake_sessions SET working_since = NULL WHERE connection_id = ? AND session_id = 's-dual-empty'`, aliceKey.ID)
		now = tDual.Add(12 * time.Minute)
		e.RecordCall(ctx, aliceActor, Call{Action: "list_projects", Client: "claude-code 2.1.5"})
		if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-dual-foreign", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("foreign session woke on retry at +12m: %+v", out)
		}
		e.HoldQuestionWake(ctx, aliceActor, "", "codex", qDual)
		e.MarkConversationOpened(ctx, aliceActor, qDual.ID, isDual.ID)

		// 3. Writer and holder in another folder are still woken and count as listening.
		now = t0.Add(60 * time.Minute)
		e.sql(`DELETE FROM wake_sessions`)
		isWriter := newIssue(e.p, "WriterOther")
		qWriter := must(e.AskQuestion(ctx, aliceActor, isWriter.ID, QuestionInput{Body: "Check?", Options: twoWays, ToUserID: bob.UserID}))(t)
		must(0, e.NoteWakeWrote(ctx, aliceWA, WakeWroteInput{SessionID: "s-writer-other", Repo: otherRepo, QuestionID: qWriter.ID}))(t)
		must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-writer-other", Repo: otherRepo, WaitSeconds: &zero}))(t)
		must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-nonwriter-other", Repo: otherRepo, WaitSeconds: &zero}))(t)
		qWriter = must(e.AnswerOrAskBack(ctx, bob, qWriter.ID, "Which env?", true))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, now.UnixMilli(), qWriter.ID)
		e.sql(`UPDATE question_texts SET created_at = ? WHERE question_id = ?`, now.UnixMilli(), qWriter.ID)
		e.sql(`UPDATE notifications SET created_at = ? WHERE event_id IN (SELECT id FROM events WHERE new_value = ?)`, now.UnixMilli(), qWriter.ID)
		e.waiting.dropOwners(alice.UserID)
		assertListening("writer in other folder ask-back", must(e.Question(ctx, bobActor, qWriter.ID))(t).Delivery)
		if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-nonwriter-other", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("non-writer foreign session stole ask-back: %+v", out)
		}
		gotW := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-writer-other", Repo: otherRepo, WaitSeconds: &zero}))(t)
		if gotW.Count != 1 || gotW.Items[0].ID != qWriter.ID || gotW.Items[0].OtherProject != e.p.Key {
			t.Fatalf("writer in other folder did not wake: %+v", gotW)
		}
		e.HoldQuestionWake(ctx, aliceActor, "", "codex", qWriter)
		e.MarkConversationOpened(ctx, aliceActor, qWriter.ID, isWriter.ID)

		// Holder in another folder (plus an unheld question and a multi-receiver question checked together in Conversations).
		now = t0.Add(70 * time.Minute)
		e.sql(`DELETE FROM wake_sessions`)
		isHeld := newIssue(e.p, "HolderOther")
		must(e.ClaimIssue(ctx, aliceActor, isHeld.ID, ClaimInput{}))(t)
		must(0, e.NoteWakeWrote(ctx, aliceWA, WakeWroteInput{SessionID: "s-holder-other", Repo: otherRepo, TaskID: isHeld.Key, Claim: true}))(t)
		must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-holder-other", Repo: otherRepo, WaitSeconds: &zero}))(t)
		must(e.PollWake(ctx, carolWA, WakePollInput{SessionID: "s-carol-other", Repo: otherRepo, WaitSeconds: &zero}))(t)

		qHeld := ask(bobActor, isHeld, "Held?", alice.UserID)
		assertListening("holder in other folder question", qHeld.Delivery)
		isUnheld := newIssue(e.p, "UnheldSameProj")
		qUnheld := ask(bobActor, isUnheld, "Unheld?", alice.UserID)
		assertAsleep("unheld in same project", qUnheld.Delivery)
		qMulti := must(e.AskQuestion(ctx, bobActor, isHeld.ID, QuestionInput{Body: "Both?", Options: twoWays, ToUserIDs: []string{alice.UserID, carol.UserID}}))(t)
		e.sql(`UPDATE questions SET created_at = ? WHERE id = ?`, now.UnixMilli(), qMulti.ID)
		e.waiting.dropOwners(alice.UserID, carol.UserID)
		assertListening("multi receiver alice (holder)", qMulti.Receivers[0].Delivery)
		assertAsleep("multi receiver carol (foreign only)", qMulti.Receivers[1].Delivery)

		// Conversations loads delivery for all three questions in the same project in one batch.
		convs := must(e.Conversations(ctx, e.owner, e.ws.ID, ConversationQuery{Tab: ConversationTabOthers}))(t)
		convByID := map[string]*Question{}
		for _, it := range convs.Items {
			if it.Question != nil {
				convByID[it.ID] = it.Question
			}
		}
		assertListening("conversations qHeld", convByID[qHeld.ID].Delivery)
		assertAsleep("conversations qUnheld", convByID[qUnheld.ID].Delivery)
		assertListening("conversations qMulti alice", convByID[qMulti.ID].Receivers[0].Delivery)
		assertAsleep("conversations qMulti carol", convByID[qMulti.ID].Receivers[1].Delivery)
		e.HoldQuestionWake(ctx, aliceActor, "", "codex", qMulti)
		e.MarkConversationOpened(ctx, aliceActor, qMulti.ID, "")

		// Holder in another folder wakes for qHeld (and not for qUnheld).
		gotHeld := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-holder-other", Repo: otherRepo, WaitSeconds: &zero}))(t)
		if gotHeld.Count != 1 || gotHeld.Items[0].ID != qHeld.ID || gotHeld.Items[0].OtherProject != e.p.Key {
			t.Fatalf("expected holder wake to return only %s with other_project=%q, got %+v", qHeld.ID, e.p.Key, gotHeld)
		}
		e.HoldQuestionWake(ctx, aliceActor, "", "codex", qHeld)
		e.MarkConversationOpened(ctx, aliceActor, qHeld.ID, isHeld.ID)
		e.HoldQuestionWake(ctx, aliceActor, "", "codex", qUnheld)
		e.MarkConversationOpened(ctx, aliceActor, qUnheld.ID, isUnheld.ID)

		// MessageAgent to holder in another folder reports listening and wakes the holder.
		now = now.Add(time.Second)
		e.RecordCall(ctx, aliceActor, Call{Action: "list_projects", Client: "claude-code 2.1.5"})
		msgHeld := sendMsg(bobActor, isHeld, aliceKey.UserID, "Ping holder")
		assertListening("holder MessageAgent", msgHeld.Delivery)
		if !strings.Contains(msgHeld.Note, "a session is listening") {
			t.Fatalf("holder MessageAgent note did not say listening: %q", msgHeld.Note)
		}
		gotHeldMsg := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-holder-other", Repo: otherRepo, WaitSeconds: &zero}))(t)
		if gotHeldMsg.Count != 1 || gotHeldMsg.Items[0].Kind != "agent.messaged" || gotHeldMsg.Items[0].OtherProject != e.p.Key {
			t.Fatalf("expected holder wake for agent.messaged with other_project=%q, got %+v", e.p.Key, gotHeldMsg)
		}
		e.MarkConversationOpened(ctx, aliceActor, "", isHeld.ID)

		// 4. Project without any repository keeps previous behavior (foreign-repo session is listening and wakes after 2m).
		now = t0.Add(90 * time.Minute)
		tNoRepo := now
		e.sql(`DELETE FROM wake_sessions`)
		must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-norepo-proj-other", Repo: otherRepo, WaitSeconds: &zero}))(t)
		isNoRepo := newIssue(noRepoProj, "NoRepoTask")
		qNoRepo := ask(bobActor, isNoRepo, "NoRepo?", alice.UserID)
		assertListening("no-repo project AskQuestion", qNoRepo.Delivery)
		msgNoRepo := sendMsg(bobActor, isNoRepo, aliceKey.UserID, "Ping no-repo")
		assertListening("no-repo project MessageAgent", msgNoRepo.Delivery)
		if !strings.Contains(msgNoRepo.Note, "a session is listening") {
			t.Fatalf("no-repo project MessageAgent note did not say listening: %q", msgNoRepo.Note)
		}
		now = tNoRepo.Add(119 * time.Second)
		if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-norepo-proj-other", Repo: otherRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
			t.Fatalf("no-repo project woke before 2m: %+v", out)
		}
		now = tNoRepo.Add(2 * time.Minute)
		gotNoRepo := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: "s-norepo-proj-other", Repo: otherRepo, WaitSeconds: &zero}))(t)
		if gotNoRepo.Count != 1 || gotNoRepo.Items[0].ID != qNoRepo.ID || gotNoRepo.Items[0].OtherProject != noRepoProj.Key {
			t.Fatalf("no-repo project did not wake foreign-repo session at 2m: %+v", gotNoRepo)
		}
		e.HoldQuestionWake(ctx, aliceActor, "", "codex", qNoRepo)
		e.MarkConversationOpened(ctx, aliceActor, qNoRepo.ID, isNoRepo.ID)

		// 5. Non-empty remotes that normalize to "" (single-segment URLs, file:// remotes)
		// are stored as wakeUnknownRepo without credentials, never wake a project with a
		// repository (not at 0, 2m, 12m, or on retry), report no_session/asleep, still let a
		// session with a blank repo wake at 2m, and still wake for a project without a repository.
		unusableCases := []struct {
			name      string
			repo      string
			blankRepo string
		}{
			{"single-segment", "https://user:secret@git.example.com/dotfiles.git", ""},
			{"file", "file:///srv/git/other.git", "   "},
		}
		for i, uc := range unusableCases {
			tCase := t0.Add(time.Duration(110+i*40) * time.Minute)
			now = tCase
			e.sql(`DELETE FROM wake_sessions`)
			sessUnusable := "s-unusable-" + uc.name
			sessBlank := "s-blank-" + uc.name
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessUnusable, Repo: uc.repo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("unusable %s setup poll unexpectedly woke: %+v", uc.name, out)
			}
			var storedRepo string
			if err := e.DB.Q().Get(ctx, &storedRepo, `SELECT repo FROM wake_sessions WHERE connection_id = ? AND session_id = ?`, aliceKey.ID, sessUnusable); err != nil {
				t.Fatal(err)
			}
			if storedRepo != wakeUnknownRepo || strings.Contains(storedRepo, "secret") || strings.Contains(storedRepo, "user") {
				t.Fatalf("%s: expected stored repo %q without credentials, got %q", uc.name, wakeUnknownRepo, storedRepo)
			}

			isU := newIssue(e.p, "Unusable-"+uc.name)
			qU := ask(bobActor, isU, "Unusable "+uc.name+"?", alice.UserID)
			assertAsleep("unusable "+uc.name+" AskQuestion", qU.Delivery)
			assertAsleep("unusable "+uc.name+" Question", must(e.Question(ctx, bobActor, qU.ID))(t).Delivery)
			msgU := sendMsg(bobActor, isU, aliceKey.UserID, "Ping unusable "+uc.name)
			assertAsleep("unusable "+uc.name+" MessageAgent", msgU.Delivery)
			if strings.Contains(msgU.Note, "a session is listening") {
				t.Fatalf("unusable %s MessageAgent note falsely reported listening: %q", uc.name, msgU.Note)
			}
			for _, delay := range []time.Duration{0, 2 * time.Minute, 12 * time.Minute} {
				now = tCase.Add(delay)
				if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessUnusable, Repo: uc.repo, WaitSeconds: &zero}))(t); out.Count != 0 {
					t.Fatalf("unusable %s session woke on project with repo at +%v: %+v", uc.name, delay, out)
				}
				assertAsleep("unusable "+uc.name+" Question +"+delay.String(), must(e.Question(ctx, bobActor, qU.ID))(t).Delivery)
			}
			e.HoldQuestionWake(ctx, aliceActor, "", "codex", qU)
			e.MarkConversationOpened(ctx, aliceActor, qU.ID, isU.ID)

			// A session with a blank repo still counts as listening and wakes at 2m,
			// while the unusable-remote session does not wake at 2m or on retry at 12m.
			tBlank := tCase.Add(12*time.Minute + time.Second)
			now = tBlank
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessBlank, Repo: uc.blankRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("blank %s setup poll unexpectedly woke: %+v", uc.name, out)
			}
			isBlank := newIssue(e.p, "BlankWithUnusable-"+uc.name)
			qBlank := ask(bobActor, isBlank, "Blank "+uc.name+"?", alice.UserID)
			assertListening("blank beside unusable "+uc.name, qBlank.Delivery)
			now = tBlank.Add(119 * time.Second)
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessUnusable, Repo: uc.repo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("unusable %s woke before 2m: %+v", uc.name, out)
			}
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessBlank, Repo: uc.blankRepo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("blank %s woke before 2m: %+v", uc.name, out)
			}
			now = tBlank.Add(2 * time.Minute)
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessUnusable, Repo: uc.repo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("unusable %s woke at 2m beside blank session: %+v", uc.name, out)
			}
			gotBlank := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessBlank, Repo: uc.blankRepo, WaitSeconds: &zero}))(t)
			if gotBlank.Count != 1 || gotBlank.Items[0].ID != qBlank.ID || gotBlank.Items[0].OtherProject != e.p.Key {
				t.Fatalf("blank %s did not wake at 2m: %+v", uc.name, gotBlank)
			}
			e.sql(`UPDATE wake_sessions SET working_since = NULL WHERE connection_id = ? AND session_id = ?`, aliceKey.ID, sessBlank)
			now = tBlank.Add(12 * time.Minute)
			e.RecordCall(ctx, aliceActor, Call{Action: "list_projects", Client: "claude-code 2.1.5"})
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessUnusable, Repo: uc.repo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("unusable %s woke on retry at +12m: %+v", uc.name, out)
			}
			e.HoldQuestionWake(ctx, aliceActor, "", "codex", qBlank)
			e.MarkConversationOpened(ctx, aliceActor, qBlank.ID, isBlank.ID)

			// A project without any repository still wakes the session with the unusable remote at 2m.
			tNR := tCase.Add(30 * time.Minute)
			now = tNR
			e.sql(`DELETE FROM wake_sessions`)
			sessNR := "s-unusable-nr-" + uc.name
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessNR, Repo: uc.repo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("no-repo unusable %s setup poll unexpectedly woke: %+v", uc.name, out)
			}
			isNR := newIssue(noRepoProj, "NoRepoUnusable-"+uc.name)
			qNR := ask(bobActor, isNR, "NoRepo unusable "+uc.name+"?", alice.UserID)
			assertListening("no-repo unusable "+uc.name+" AskQuestion", qNR.Delivery)
			msgNR := sendMsg(bobActor, isNR, aliceKey.UserID, "Ping no-repo unusable "+uc.name)
			assertListening("no-repo unusable "+uc.name+" MessageAgent", msgNR.Delivery)
			if !strings.Contains(msgNR.Note, "a session is listening") {
				t.Fatalf("no-repo unusable %s MessageAgent note did not say listening: %q", uc.name, msgNR.Note)
			}
			now = tNR.Add(119 * time.Second)
			if out := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessNR, Repo: uc.repo, WaitSeconds: &zero}))(t); out.Count != 0 {
				t.Fatalf("no-repo unusable %s woke before 2m: %+v", uc.name, out)
			}
			now = tNR.Add(2 * time.Minute)
			gotNR := must(e.PollWake(ctx, aliceWA, WakePollInput{SessionID: sessNR, Repo: uc.repo, WaitSeconds: &zero}))(t)
			if gotNR.Count != 1 || gotNR.Items[0].ID != qNR.ID || gotNR.Items[0].OtherProject != noRepoProj.Key {
				t.Fatalf("no-repo project did not wake unusable %s session at 2m: %+v", uc.name, gotNR)
			}
			e.HoldQuestionWake(ctx, aliceActor, "", "codex", qNR)
			e.MarkConversationOpened(ctx, aliceActor, qNR.ID, isNR.ID)
		}
	})
}

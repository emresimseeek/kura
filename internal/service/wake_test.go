package service

import (
	"context"
	"errors"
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

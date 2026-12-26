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
		{"https://user:secret@github.com/Nova-Works/Rocket.git?ref=main", "nova-works/rocket"},
		{"https://token@github.com/nova-works/rocket/", "nova-works/rocket"},
		{"git@github.com:nova-works/rocket.git", "nova-works/rocket"},
		{"ssh://git@github.com:22/nova-works/rocket.git", "nova-works/rocket"},
		{"nova-works/rocket", "nova-works/rocket"},
		{"", ""},
		{"not-a-repo", ""},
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
		ctx := t.Context()
		alice := e.join("Alice", "member")
		asker := e.agent(alice, "Asker")
		is1 := e.issue("First", IssueInput{AssigneeID: &asker.UserID})
		_, mcpActor, _, wa := newWakeConnection(t, e, alice, "Client")
		_ = mcpActor

		synctest.Test(t, func(t *testing.T) {
			now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
			e.clock = func() time.Time { return now }
			e.wakePollTimeout = 5 * time.Second

			// 1. Timeout returns empty when nothing arrives.
			waitSec := int64(2)
			out, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-timeout", WaitSeconds: &waitSec})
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
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s1", WaitSeconds: &waitSec})
				ch1 <- pollRes{res, err}
			}()
			synctest.Wait()
			now = now.Add(100 * time.Millisecond)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s2", WaitSeconds: &waitSec})
				ch2 <- pollRes{res, err}
			}()
			synctest.Wait()

			q1 := must(e.AskQuestion(ctx, asker, is1.ID, QuestionInput{Body: "Which way?", Options: twoWays}))(t)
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
			if notice := e.WaitingQuestionsNotice(ctx, mcpActor, "", "codex"); !strings.Contains(notice, is1.Key) {
				t.Fatalf("expected woken MCP session to still see %s, got %q", is1.Key, notice)
			}

			// 4. Server restart (new Service on same DB): already-woken item never wakes again.
			restarted, err := New(e.DB, config.Config{DataDir: t.TempDir(), BaseURL: "http://kura.test", SecretKey: e.Cfg.SecretKey},
				slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
			if err != nil {
				t.Fatal(err)
			}
			restarted.clock = func() time.Time { return now }
			restarted.wakePollTimeout = 5 * time.Second
			zero := int64(0)
			out, err = restarted.PollWake(ctx, wa, WakePollInput{SessionID: "s-after-restart", WaitSeconds: &zero})
			if err != nil || out.Count != 0 {
				t.Fatalf("expected already-woken item not to re-wake after restart, got %+v err=%v", out, err)
			}

			// 5. Answered while waiting: session does not wake.
			is2 := e.issue("Second", IssueInput{AssigneeID: &asker.UserID})
			chAns := make(chan pollRes, 1)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-answered", WaitSeconds: &waitSec})
				chAns <- pollRes{res, err}
			}()
			synctest.Wait()
			q2 := must(e.AskQuestion(ctx, asker, is2.ID, QuestionInput{Body: "Quick?", Options: twoWays}))(t)
			must(e.AnswerQuestion(ctx, alice, q2.ID, "Yes"))(t)
			synctest.Wait()
			rAns := <-chAns
			if rAns.err != nil || rAns.out.Count != 0 {
				t.Fatalf("answered question woke waiter: %+v err=%v", rAns.out, rAns.err)
			}

			// 6. Newer poll for the same session replaces the old one.
			chOld := make(chan pollRes, 1)
			chNew := make(chan pollRes, 1)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-same", WaitSeconds: &waitSec})
				chOld <- pollRes{res, err}
			}()
			synctest.Wait()
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-same", WaitSeconds: &waitSec})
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
				res, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "s-revoked", WaitSeconds: &waitSec})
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
		ctx := t.Context()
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

		synctest.Test(t, func(t *testing.T) {
			now := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
			e.clock = func() time.Time { return now }
			e.wakePollTimeout = 5 * time.Second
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
			now = now.Add(500 * time.Millisecond)
			go func() {
				res, err := e.PollWake(ctx, wa, WakePollInput{
					SessionID:   "s-other",
					Repo:        "https://github.com/nova-works/other.git",
					WaitSeconds: &waitSec,
				})
				chOther <- pollRes{res, err}
			}()
			synctest.Wait()

			q := must(e.AskQuestion(ctx, asker, is.ID, QuestionInput{Body: "Deploy now?", Options: twoWays}))(t)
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
			if strings.Contains(storedRepo, "token") || strings.Contains(storedRepo, "user") || storedRepo != "nova-works/rocket" {
				t.Fatalf("unexpected stored repo %q", storedRepo)
			}
		})
	})
}

func TestWakeContextCancelAndExpiry(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		alice := e.join("Alice", "member")
		keyRow, _, wk, wa := newWakeConnection(t, e, alice, "ExpiringClient")

		synctest.Test(t, func(t *testing.T) {
			now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
			e.clock = func() time.Time { return now }
			exp := now.Add(1 * time.Second).UnixMilli()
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

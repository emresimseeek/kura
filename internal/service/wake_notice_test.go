package service

import (
	"io"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLostWakeHookNotice(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		nowMs := now.UnixMilli()

		// Helper to create a key actor with explicit created_at and client.
		makeKey := func(userID string, name string, createdAt int64, client string, withWake bool) (APIKey, Actor) {
			t.Helper()
			k, tok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: userID, Name: name, Scopes: []string{ScopeRead, ScopeWrite}})
			e.ok(err)
			e.sql(`UPDATE api_keys SET created_at = ?, last_used_client = ?, last_used_ip = '203.0.113.42' WHERE id = ?`, createdAt, client, k.ID)
			if withWake {
				must(e.CreateWakeKey(ctx, e.owner, k.ID))(t)
				e.sql(`INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at) VALUES (?, 'secret-sess', 'org/secret-repo', ?, ?)`,
					k.ID, createdAt, createdAt)
			}
			a := must(e.KeyActor(ctx, tok, "mcp", ""))(t)
			return k, a
		}

		// 1. Newer Claude Code 2.1.5 without wake key, older Claude Code 2.1.0 with wake key:
		// told exactly once (even concurrently and across restarts), with no sensitive data.
		bot1 := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "Bot1", Program: ptr("claude code")}))(t)
		oldK1, _ := makeKey(bot1.User.ID, "Old Mac", nowMs-2*time.Hour.Milliseconds(), "claude-code 2.1.0", true)
		newK1, newA1 := makeKey(bot1.User.ID, "New Mac", nowMs-time.Hour.Milliseconds(), "claude-code 2.1.5", false)

		var (
			wg    sync.WaitGroup
			mu    sync.Mutex
			heard []string
		)
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if msg := e.LostWakeHookNotice(ctx, newA1, "claude-code 2.1.5"); msg != "" {
					mu.Lock()
					heard = append(heard, msg)
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if len(heard) != 1 {
			t.Fatalf("expected exactly 1 notice across concurrent calls, got %d: %v", len(heard), heard)
		}
		msg := heard[0]
		if !strings.Contains(msg, "Claude Code") || !strings.Contains(msg, "/settings/connect?program=claude-code") || !strings.Contains(msg, "wake key") {
			t.Fatalf("unexpected notice text: %q", msg)
		}
		for _, forbidden := range []string{"203.0.113.42", "secret-sess", "org/secret-repo", oldK1.Prefix, newK1.Prefix, e.ws.Name, e.p.Name} {
			if forbidden != "" && strings.Contains(msg, forbidden) {
				t.Errorf("notice leaked %q: %q", forbidden, msg)
			}
		}
		if again := e.LostWakeHookNotice(ctx, newA1, "claude-code 2.1.5"); again != "" {
			t.Fatalf("expected no repeat notice, got %q", again)
		}
		// Simulate server restart with empty in-memory cache.
		restarted := must(New(e.DB, e.Cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), e.Version))(t)
		restarted.clock = e.clock
		if again := restarted.LostWakeHookNotice(ctx, newA1, "claude-code 2.1.5"); again != "" {
			t.Fatalf("expected no repeat notice after restart, got %q", again)
		}
		// No mail was queued.
		if mails := e.count(`SELECT COUNT(*) FROM notification_mails`); mails != 0 {
			t.Fatalf("expected no mail, got %d rows", mails)
		}

		// 2. Same version-stripped matching works for Codex and OpenCode.
		codexBot := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "CodexBot", Program: ptr("codex")}))(t)
		makeKey(codexBot.User.ID, "CodexOld", nowMs-2*time.Hour.Milliseconds(), "codex-mcp-client 1.0", true)
		_, codexNew := makeKey(codexBot.User.ID, "CodexNew", nowMs-time.Hour.Milliseconds(), "codex-mcp-client 2.0", false)
		if got := e.LostWakeHookNotice(ctx, codexNew, "codex-mcp-client 2.0"); !strings.Contains(got, "Codex") || !strings.Contains(got, "program=codex") {
			t.Fatalf("codex notice = %q", got)
		}

		ocBot := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "OCBot", Program: ptr("opencode")}))(t)
		makeKey(ocBot.User.ID, "OCOld", nowMs-2*time.Hour.Milliseconds(), "opencode 2.6.0", true)
		_, ocNew := makeKey(ocBot.User.ID, "OCNew", nowMs-time.Hour.Milliseconds(), "opencode 2.6.7", false)
		if got := e.LostWakeHookNotice(ctx, ocNew, "opencode 2.6.7"); !strings.Contains(got, "OpenCode") || !strings.Contains(got, "program=opencode") {
			t.Fatalf("opencode notice = %q", got)
		}

		// 3. Silent when calling connection already has a wake key (and fires once if removed later).
		hasKeyBot := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "HasKey", Program: ptr("claude code")}))(t)
		makeKey(hasKeyBot.User.ID, "Old", nowMs-2*time.Hour.Milliseconds(), "claude-code 2.1.0", true)
		curK, curA := makeKey(hasKeyBot.User.ID, "Cur", nowMs-time.Hour.Milliseconds(), "claude-code 2.1.5", true)
		if got := e.LostWakeHookNotice(ctx, curA, "claude-code 2.1.5"); got != "" {
			t.Fatalf("expected silence when current connection has wake key, got %q", got)
		}
		e.ok(e.DeleteWakeKey(ctx, e.owner, curK.ID))
		if got := e.LostWakeHookNotice(ctx, curA, "claude-code 2.1.5"); got == "" {
			t.Fatal("expected notice after current connection wake key was removed")
		}

		// 4. Silent when no older connection has a wake key (even if a newer connection has one).
		noOldBot := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "NoOld", Program: ptr("claude code")}))(t)
		_, olderNoKey := makeKey(noOldBot.User.ID, "OlderNoKey", nowMs-2*time.Hour.Milliseconds(), "claude-code 2.1.0", false)
		makeKey(noOldBot.User.ID, "NewerWithKey", nowMs-time.Hour.Milliseconds(), "claude-code 2.1.5", true)
		if got := e.LostWakeHookNotice(ctx, olderNoKey, "claude-code 2.1.0"); got != "" {
			t.Fatalf("expected silence when only a newer connection has a wake key, got %q", got)
		}

		// 5. Silent when older wake key belongs to a different agent of the same owner.
		otherBot := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "OtherBot", Program: ptr("claude code")}))(t)
		_, otherNew := makeKey(otherBot.User.ID, "OtherNew", nowMs-time.Minute.Milliseconds(), "claude-code 2.1.5", false)
		if got := e.LostWakeHookNotice(ctx, otherNew, "claude-code 2.1.5"); got != "" {
			t.Fatalf("expected silence across different agents, got %q", got)
		}

		// 6. Silent when older wake key belongs to a different program.
		diffProgBot := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "DiffProg", Program: ptr("claude code")}))(t)
		makeKey(diffProgBot.User.ID, "CodexOld", nowMs-2*time.Hour.Milliseconds(), "codex-mcp-client 1.0", true)
		_, claudeNew := makeKey(diffProgBot.User.ID, "ClaudeNew", nowMs-time.Hour.Milliseconds(), "claude-code 2.1.5", false)
		if got := e.LostWakeHookNotice(ctx, claudeNew, "claude-code 2.1.5"); got != "" {
			t.Fatalf("expected silence across different programs, got %q", got)
		}

		// 7. Silent when older connection is revoked, expired, or hidden.
		invBot := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "InvBot", Program: ptr("claude code")}))(t)
		kRev, _ := makeKey(invBot.User.ID, "Rev", nowMs-4*time.Hour.Milliseconds(), "claude-code 2.1.0", true)
		e.sql(`UPDATE api_keys SET revoked_at = ? WHERE id = ?`, nowMs-time.Minute.Milliseconds(), kRev.ID)
		kExp, _ := makeKey(invBot.User.ID, "Exp", nowMs-3*time.Hour.Milliseconds(), "claude-code 2.1.0", true)
		e.sql(`UPDATE api_keys SET expires_at = ? WHERE id = ?`, nowMs, kExp.ID)
		kHid, _ := makeKey(invBot.User.ID, "Hid", nowMs-2*time.Hour.Milliseconds(), "claude-code 2.1.0", true)
		e.sql(`UPDATE api_keys SET hidden = TRUE WHERE id = ?`, kHid.ID)
		_, invNew := makeKey(invBot.User.ID, "InvNew", nowMs-time.Hour.Milliseconds(), "claude-code 2.1.5", false)
		if got := e.LostWakeHookNotice(ctx, invNew, "claude-code 2.1.5"); got != "" {
			t.Fatalf("expected silence for revoked/expired/hidden older connections, got %q", got)
		}

		// 8. Silent for programs without a wake hook (Antigravity, Cursor).
		agBot := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "AGBot", Program: ptr("antigravity")}))(t)
		makeKey(agBot.User.ID, "AGOld", nowMs-2*time.Hour.Milliseconds(), "antigravity-client 1.0", true)
		_, agNew := makeKey(agBot.User.ID, "AGNew", nowMs-time.Hour.Milliseconds(), "antigravity-client 2.0", false)
		if got := e.LostWakeHookNotice(ctx, agNew, "antigravity-client 2.0"); got != "" {
			t.Fatalf("expected silence for Antigravity, got %q", got)
		}
		if got := e.LostWakeHookNotice(ctx, agNew, "cursor 1.0"); got != "" {
			t.Fatalf("expected silence for Cursor, got %q", got)
		}

		// 9. Silent for runner jobs and runner agents.
		jobActor := newA1
		jobActor.JobID = "job-123"
		freshBot := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "JobCheck", Program: ptr("claude code")}))(t)
		makeKey(freshBot.User.ID, "Old", nowMs-2*time.Hour.Milliseconds(), "claude-code 2.1.0", true)
		_, freshNew := makeKey(freshBot.User.ID, "New", nowMs-time.Hour.Milliseconds(), "claude-code 2.1.5", false)
		jobActor = freshNew
		jobActor.JobID = "job-123"
		if got := e.LostWakeHookNotice(ctx, jobActor, "claude-code 2.1.5"); got != "" {
			t.Fatalf("expected silence for runner job, got %q", got)
		}
		runnerActor := freshNew
		runnerActor.agentType = agentRunner
		if got := e.LostWakeHookNotice(ctx, runnerActor, "claude-code 2.1.5"); got != "" {
			t.Fatalf("expected silence for runner agent, got %q", got)
		}

		// 10. Cleanup removes orphaned wake_lost rows older than keepFinished while keeping live ones.
		oldWoken := time.Now().UnixMilli() - keepFinished.Milliseconds() - time.Hour.Milliseconds()
		e.sql(`UPDATE mailbox_items SET woken_at = ? WHERE item = ?`, oldWoken, wakeLostMailItem(newK1.ID))
		e.sql(`INSERT INTO mailbox_items (user_id, item, session, woken_at) VALUES (?, 'wake_lost:deleted-key-id', '', ?)`,
			bot1.User.ID, oldWoken)
		e.ok(e.CleanUp(ctx))
		if n := e.count(`SELECT COUNT(*) FROM mailbox_items WHERE item = 'wake_lost:deleted-key-id'`); n != 0 {
			t.Fatalf("expected orphaned wake_lost row to be cleaned, found %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM mailbox_items WHERE item = ?`, wakeLostMailItem(newK1.ID)); n != 1 {
			t.Fatalf("expected live key wake_lost row to be kept, found %d", n)
		}
	})
}

// TestLostWakeHookNoticeHTTPLibraries covers the two HTTP-library cases linked to KUR-323 finding 2.
func TestLostWakeHookNoticeHTTPLibraries(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		nowMs := now.UnixMilli()

		makeKey := func(userID, name string, createdAt int64, client string, withWake bool) Actor {
			t.Helper()
			k, tok, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: userID, Name: name, Scopes: []string{ScopeRead, ScopeWrite}})
			e.ok(err)
			e.sql(`UPDATE api_keys SET created_at = ?, last_used_client = ? WHERE id = ?`, createdAt, client, k.ID)
			if withWake {
				must(e.CreateWakeKey(ctx, e.owner, k.ID))(t)
			}
			return must(e.KeyActor(ctx, tok, "mcp", ""))(t)
		}

		// Case (a): a Claude Code connection with a wake key and a newer script key used by curl: no notice.
		botA := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "CurlScriptBot", Program: ptr("claude code")}))(t)
		makeKey(botA.User.ID, "Claude", nowMs-2*time.Hour.Milliseconds(), "claude-code 2.1.0", true)
		scriptKey := makeKey(botA.User.ID, "Script", nowMs-time.Hour.Milliseconds(), "curl 8.7.1", false)
		if got := e.LostWakeHookNotice(ctx, scriptKey, "curl 8.7.1"); got != "" {
			t.Fatalf("case (a): expected no notice for curl script key, got %q", got)
		}

		// Case (b): an account with Claude Code and Codex, whose Codex key was last used by curl
		// for an upload: no notice for Claude Code.
		botB := must(e.CreateAgentWith(ctx, e.owner, e.ws.ID, CreateAgentInput{Name: "MixedBot", Program: ptr("claude code")}))(t)
		makeKey(botB.User.ID, "Codex", nowMs-2*time.Hour.Milliseconds(), "curl 8.7.1", true)
		claudeKey := makeKey(botB.User.ID, "Claude", nowMs-time.Hour.Milliseconds(), "claude-code 2.1.5", false)
		if got := e.LostWakeHookNotice(ctx, claudeKey, "claude-code 2.1.5"); got != "" {
			t.Fatalf("case (b): expected no notice for Claude Code when older Codex key was last used by curl, got %q", got)
		}
	})
}

func TestLostWakeHookNoticeOAuthReconnect(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.owner = addTestSession(e, e.owner)
		now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		reg := must(e.RegisterOAuthClient(OAuthRegisterInput{
			ClientName:   "Claude Code",
			RedirectURIs: []string{"http://127.0.0.1:4300/cb"},
		}, "192.0.2.1"))(t)
		verifier, challenge := pkcePair("c-valid-pkce-verifier-string-with-43-plus-chars-3")
		rawReq := oauthQuery(map[string]string{
			"client_id":             reg.ClientID,
			"redirect_uri":          "http://127.0.0.1:4300/cb",
			"response_type":         "code",
			"code_challenge":        challenge,
			"code_challenge_method": "S256",
			"scope":                 "read write",
			"state":                 "reconnect",
		})
		signIn := func(computer string) (OAuthTokenOutput, Actor) {
			t.Helper()
			_ = must(e.OAuthRequest(ctx, e.owner, rawReq, "Macintosh"))(t)
			dec := must(e.DecideOAuth(ctx, e.owner, OAuthDecisionInput{
				Request: rawReq, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read", "write"}, Computer: computer,
			}))(t)
			code := must(url.Parse(dec.RedirectTo))(t).Query().Get("code")
			tok := must(e.ExchangeOAuthToken(ctx, OAuthTokenInput{
				GrantType: "authorization_code", Code: code, RedirectURI: "http://127.0.0.1:4300/cb",
				ClientID: reg.ClientID, CodeVerifier: verifier,
			}, "192.0.2.1"))(t)
			a := must(e.OAuthAccessActor(ctx, tok.AccessToken, "192.0.2.1"))(t)
			return tok, a
		}

		// 1. First sign-in on "Mac" with a wake key and recorded client, replaced by a second sign-in
		// on the same computer name: the new connection hears the notice once.
		_, a1 := signIn("Mac")
		e.sql(`UPDATE api_keys SET last_used_client = 'claude-code 2.1.0' WHERE id = ?`, a1.KeyID)
		must(e.CreateWakeKey(ctx, e.owner, a1.KeyID))(t)

		now = now.Add(time.Hour)
		_, a2 := signIn("Mac")
		if got := e.LostWakeHookNotice(ctx, a2, "claude-code 2.1.5"); !strings.Contains(got, "Claude Code") || !strings.Contains(got, "program=claude-code") {
			t.Fatalf("expected notice after OAuth reconnect replaced wake-key connection, got %q", got)
		}
		if again := e.LostWakeHookNotice(ctx, a2, "claude-code 2.1.5"); again != "" {
			t.Fatalf("expected no repeat notice for replaced reconnect, got %q", again)
		}

		// 2. Chained replacement (a1 -> a2 -> a3) still finds a1's wake key on a3.
		now = now.Add(time.Hour)
		_, a3 := signIn("Mac")
		if got := e.LostWakeHookNotice(ctx, a3, "claude-code 2.1.5"); got == "" {
			t.Fatal("expected notice on third OAuth reconnect when first replaced connection had wake key")
		}

		// 3. Unused replaced browser connection (empty last_used_client) still notifies,
		// including when both sign-ins occur at the exact same timestamp.
		now = now.Add(time.Hour)
		_, u1 := signIn("Studio")
		must(e.CreateWakeKey(ctx, e.owner, u1.KeyID))(t)
		_, u2 := signIn("Studio")
		if got := e.LostWakeHookNotice(ctx, u2, "claude-code 2.1.5"); got == "" {
			t.Fatal("expected notice when unused browser sign-in was replaced at the same timestamp")
		}

		// 4. Purposeful disconnect before signing in again stays silent (even if an earlier link
		// in the chain had been replaced before the owner disconnected).
		now = now.Add(time.Hour)
		_, d1 := signIn("Mini")
		e.sql(`UPDATE api_keys SET last_used_client = 'claude-code 2.1.0' WHERE id = ?`, d1.KeyID)
		must(e.CreateWakeKey(ctx, e.owner, d1.KeyID))(t)
		now = now.Add(15 * time.Minute)
		dTok2, d2 := signIn("Mini")
		must(e.CreateWakeKey(ctx, e.owner, d2.KeyID))(t)
		now = now.Add(15 * time.Minute)
		e.ok(e.RevokeOAuthToken(ctx, dTok2.RefreshToken, "192.0.2.1"))
		now = now.Add(30 * time.Minute)
		_, d3 := signIn("Mini")
		if got := e.LostWakeHookNotice(ctx, d3, "claude-code 2.1.5"); got != "" {
			t.Fatalf("expected silence after purposeful disconnect before reconnect, got %q", got)
		}

		// 5. Replaced browser sign-in whose last call was an HTTP library (for example curl after
		// an upload or download) still notifies the new connection once.
		now = now.Add(time.Hour)
		_, c1 := signIn("Pro")
		e.sql(`UPDATE api_keys SET last_used_client = 'curl 8.7.1' WHERE id = ?`, c1.KeyID)
		must(e.CreateWakeKey(ctx, e.owner, c1.KeyID))(t)
		now = now.Add(time.Hour)
		_, c2 := signIn("Pro")
		if got := e.LostWakeHookNotice(ctx, c2, "claude-code 2.1.5"); !strings.Contains(got, "Claude Code") || !strings.Contains(got, "program=claude-code") {
			t.Fatalf("expected notice when replaced browser sign-in last used curl, got %q", got)
		}
		if again := e.LostWakeHookNotice(ctx, c2, "claude-code 2.1.5"); again != "" {
			t.Fatalf("expected no repeat notice for curl-used browser reconnect, got %q", again)
		}

		// 6. Replaced browser sign-in whose last_used_client named a different known program stays silent.
		now = now.Add(time.Hour)
		_, x1 := signIn("Air")
		e.sql(`UPDATE api_keys SET last_used_client = 'codex-mcp-client 1.0' WHERE id = ?`, x1.KeyID)
		must(e.CreateWakeKey(ctx, e.owner, x1.KeyID))(t)
		now = now.Add(time.Hour)
		_, x2 := signIn("Air")
		if got := e.LostWakeHookNotice(ctx, x2, "claude-code 2.1.5"); got != "" {
			t.Fatalf("expected silence when replaced browser sign-in named codex, got %q", got)
		}

		// 7. No mail was queued.
		if mails := e.count(`SELECT COUNT(*) FROM notification_mails`); mails != 0 {
			t.Fatalf("expected no mail, got %d rows", mails)
		}
	})
}

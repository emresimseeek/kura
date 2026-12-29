package service

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func addTestSession(e *env, a Actor) Actor {
	e.t.Helper()
	id := store.NewID()
	now := store.Now()
	e.sql(`INSERT INTO sessions (id, user_id, token_hash, last_seen_at, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, a.UserID, hashToken("sess-"+id), now, now+(24*time.Hour).Milliseconds(), now)
	a.SessionID = id
	return a
}

func pkcePair(verifier string) (string, string) {
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func oauthQuery(vals map[string]string) string {
	q := url.Values{}
	for k, v := range vals {
		q.Set(k, v)
	}
	return q.Encode()
}

func oauthErrCode(err error) string {
	var oe *OAuthError
	if errors.As(err, &oe) {
		return oe.Code
	}
	return ""
}

func TestOAuthProgramMatchingAndRedirects(t *testing.T) {
	cases := map[string]string{
		"Claude Code":         "claude code",
		"Claude Code (kura)":  "claude code",
		"claude-code":         "claude code",
		"Codex":               "codex",
		"codex-mcp-client":    "codex",
		"Codex Desktop":       "codex",
		"OpenCode":            "opencode",
		"opencode":            "opencode",
		"Google Antigravity":  "antigravity",
		"antigravity-client":  "antigravity",
		"Antigravity":         "antigravity",
		"Cursor":              "cursor",
		"Visual Studio Code":  "vs code",
		"My Evil Claude Code": "",
		"Evil (Claude Code)":  "",
		"Custom Tool":         "",
	}
	for input, want := range cases {
		got := deref(matchKnownOAuthProgram(input))
		if got != want {
			t.Errorf("matchKnownOAuthProgram(%q) = %q, want %q", input, got, want)
		}
	}

	if got := suggestComputerName("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)"); got != "Mac" {
		t.Errorf("Mac UA = %q", got)
	}
	if got := suggestComputerName("Mozilla/5.0 (Windows NT 10.0; Win64; x64)"); got != "Windows" {
		t.Errorf("Windows UA = %q", got)
	}
	if got := suggestComputerName("Mozilla/5.0 (X11; Linux x86_64)"); got != "Linux" {
		t.Errorf("Linux UA = %q", got)
	}
	if got := suggestComputerName("CustomAgent/1.0"); got != "Computer" {
		t.Errorf("Unknown UA = %q", got)
	}

	// Redirect URI validation and loopback port matching (RFC 8252 section 7.3).
	for _, good := range []string{
		"http://localhost:8080/callback",
		"http://127.0.0.1:12345/cb",
		"http://[::1]:54321/cb",
		"https://antigravity.google/oauth-callback",
		"https://antigravity.google.com/oauth/callback",
		"https://claude.ai/api/mcp/auth_callback",
		"https://claude.com/api/mcp/auth_callback",
		"https://vscode.dev/redirect",
	} {
		if _, _, err := validOAuthRedirectURI(good); err != nil {
			t.Errorf("validOAuthRedirectURI(%q) failed: %v", good, err)
		}
	}
	for _, bad := range []string{
		"https://evil.test/callback",
		"https://claude.ai/api/mcp/auth_callback/",
		"https://claude.ai/api/mcp/auth_callback?x=1",
		"http://evil.test/callback",
		"http://127.0.0.1.evil.test/cb",
		"http://localhost@evil.test/cb",
		"http://user:pass@localhost:8080/cb",
		"http://127.0.0.1:8080/cb#",
		"http://127.0.0.1:0/cb",
		"http://127.0.0.1:99999/cb",
		"http://127.0.0.1/cb\\" + "foo",
		"http://127.0.0.1/" + strings.Repeat("a", 500),
	} {
		if _, _, err := validOAuthRedirectURI(bad); err == nil {
			t.Errorf("validOAuthRedirectURI(%q) should fail", bad)
		}
	}

	if _, _, ok := matchOAuthRedirectURI([]string{"http://127.0.0.1:1111/cb"}, "http://127.0.0.1:2222/cb"); !ok {
		t.Error("expected loopback port difference to be accepted")
	}
	if _, _, ok := matchOAuthRedirectURI([]string{"http://127.0.0.1:1111/cb"}, "http://127.0.0.1:2222/other"); ok {
		t.Error("expected different loopback path to be rejected")
	}
	if _, _, ok := matchOAuthRedirectURI([]string{"http://127.0.0.1:1111/cb"}, "http://localhost:2222/cb"); ok {
		t.Error("expected different loopback host to be rejected")
	}
}

func TestOAuthClockLifecycleAndReuse(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.owner = addTestSession(e, e.owner)
		now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }

		reg, err := e.RegisterOAuthClient(OAuthRegisterInput{
			ClientName:              "Claude Code",
			RedirectURIs:            []string{"http://127.0.0.1:4100/cb"},
			TokenEndpointAuthMethod: "client_secret_post",
		}, "192.0.2.1")
		e.ok(err)
		if reg.TokenEndpointAuthMethod != "none" {
			t.Fatalf("auth method = %q, want none", reg.TokenEndpointAuthMethod)
		}

		verifier, challenge := pkcePair("a-valid-pkce-verifier-string-with-43-plus-chars-1")
		rawReq := oauthQuery(map[string]string{
			"client_id":             reg.ClientID,
			"redirect_uri":          "http://127.0.0.1:4200/cb",
			"response_type":         "code",
			"code_challenge":        challenge,
			"code_challenge_method": "S256",
			"scope":                 "read write",
			"state":                 "state-123",
			"resource":              "http://kura.test/mcp/",
		})
		info := must(e.OAuthRequest(ctx, e.owner, rawReq, "Macintosh"))(t)
		if deref(info.Client.Program) != "claude code" || info.Computer != "Mac" || !info.Redirect.Local {
			t.Fatalf("unexpected info: %+v", info)
		}

		// Code expiry after 5 minutes.
		dec := must(e.DecideOAuth(ctx, e.owner, OAuthDecisionInput{
			Request: rawReq, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read", "write"}, Computer: "Mac",
		}))(t)
		u := must(url.Parse(dec.RedirectTo))(t)
		expiredCode := u.Query().Get("code")
		if u.Query().Get("state") != "state-123" || u.Query().Get("iss") != "http://kura.test" {
			t.Fatalf("redirect query = %s", u.RawQuery)
		}
		now = now.Add(5 * time.Minute)
		_, err = e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "authorization_code", Code: expiredCode, RedirectURI: "http://127.0.0.1:4200/cb",
			ClientID: reg.ClientID, CodeVerifier: verifier,
		}, "192.0.2.1")
		if oauthErrCode(err) != "invalid_grant" {
			t.Fatalf("expired code err = %v", err)
		}

		// Fresh code -> exchange -> access token works for 1 hour -> refresh grace & reuse detection.
		dec = must(e.DecideOAuth(ctx, e.owner, OAuthDecisionInput{
			Request: rawReq, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read", "write"}, Computer: "Mac",
		}))(t)
		code := must(url.Parse(dec.RedirectTo))(t).Query().Get("code")
		tok := must(e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "authorization_code", Code: code, RedirectURI: "http://127.0.0.1:4200/cb",
			ClientID: reg.ClientID, CodeVerifier: verifier,
		}, "192.0.2.1"))(t)
		if tok.Scope != "read write" || tok.ExpiresIn != 3600 {
			t.Fatalf("unexpected token: %+v", tok)
		}

		if again := must(e.OAuthRequest(ctx, e.owner, rawReq, "Macintosh"))(t); len(info.Connected) != 0 || !slices.Equal(again.Connected, []string{"Mac"}) {
			t.Fatalf("connected computers: %v, then %v", info.Connected, again.Connected)
		}

		// Access works on MCP before 1h, fails at 1h.
		actor := must(e.OAuthAccessActor(ctx, tok.AccessToken, "192.0.2.1"))(t)
		if actor.Via != "mcp" || actor.Kind != "agent" {
			t.Fatalf("unexpected actor: %+v", actor)
		}
		now = now.Add(time.Hour)
		e.refused(skip(e.OAuthAccessActor(ctx, tok.AccessToken, "192.0.2.1")), "bad_key")

		// Refresh once, then reuse old refresh inside grace (30s) succeeds.
		tok2 := must(e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "refresh_token", RefreshToken: tok.RefreshToken, ClientID: reg.ClientID,
		}, "192.0.2.1"))(t)
		now = now.Add(30 * time.Second)
		tok3 := must(e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "refresh_token", RefreshToken: tok.RefreshToken, ClientID: reg.ClientID,
		}, "192.0.2.1"))(t)
		must(e.OAuthAccessActor(ctx, tok2.AccessToken, "192.0.2.1"))(t)
		must(e.OAuthAccessActor(ctx, tok3.AccessToken, "192.0.2.1"))(t)
		if tok3.RefreshToken != tok2.RefreshToken {
			t.Fatal("the grace gave out a second chain of tokens")
		}

		// Reuse old refresh after grace window ends the entire connection and leaves an audit row.
		now = now.Add(31 * time.Second)
		_, err = e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "refresh_token", RefreshToken: tok.RefreshToken, ClientID: reg.ClientID,
		}, "192.0.2.1")
		if oauthErrCode(err) != "invalid_grant" {
			t.Fatalf("reuse after grace err = %v", err)
		}
		e.refused(skip(e.OAuthAccessActor(ctx, tok2.AccessToken, "192.0.2.1")), "bad_key")
		e.refused(skip(e.OAuthAccessActor(ctx, tok3.AccessToken, "192.0.2.1")), "bad_key")
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'oauth.refresh_reused'`); n != 1 {
			t.Fatalf("audit oauth.refresh_reused count = %d, want 1", n)
		}

		// CleanUp removes expired codes and tokens.
		e.sql(`UPDATE oauth_codes SET expires_at = 1`)
		e.sql(`UPDATE oauth_tokens SET expires_at = 1`)
		e.ok(e.CleanUp(ctx))
		if n := e.count(`SELECT COUNT(*) FROM oauth_codes`); n != 0 {
			t.Errorf("%d oauth_codes survived CleanUp", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM oauth_tokens`); n != 0 {
			t.Errorf("%d oauth_tokens survived CleanUp", n)
		}
	})
}

func TestOAuthAgentReuseReplacementAndUpdateAPIKey(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.owner = addTestSession(e, e.owner)
		ws2 := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Second")}))(t)
		reg := must(e.RegisterOAuthClient(OAuthRegisterInput{
			ClientName:   "Codex",
			RedirectURIs: []string{"http://127.0.0.1:5000/cb"},
		}, "192.0.2.1"))(t)
		verifier, challenge := pkcePair("b-valid-pkce-verifier-string-with-43-plus-chars-2")
		req := oauthQuery(map[string]string{
			"client_id": reg.ClientID, "redirect_uri": "http://127.0.0.1:5000/cb",
			"response_type": "code", "code_challenge": challenge, "code_challenge_method": "S256",
		})

		connect := func(wsID *string, computer string) (OAuthTokenOutput, Actor) {
			dec := must(e.DecideOAuth(ctx, e.owner, OAuthDecisionInput{
				Request: req, Allow: true, WorkspaceID: wsID, Scopes: []string{"read", "write"}, Computer: computer,
			}))(t)
			code := must(url.Parse(dec.RedirectTo))(t).Query().Get("code")
			tok := must(e.ExchangeOAuthToken(ctx, OAuthTokenInput{
				GrantType: "authorization_code", Code: code, RedirectURI: "http://127.0.0.1:5000/cb",
				ClientID: reg.ClientID, CodeVerifier: verifier,
			}, "192.0.2.1"))(t)
			a := must(e.OAuthAccessActor(ctx, tok.AccessToken, "192.0.2.1"))(t)
			return tok, a
		}

		// Connect in ws1 on Mac, then reconnect same program & Mac -> replaces old connection, reuses same agent.
		tok1, a1 := connect(&e.ws.ID, "Mac")
		rule := e.rule(a1, "Mine", AutomationInput{Trigger: &AutomationTrigger{On: onIssueCreated}, Actions: does(AutomationAction{Do: doSet, Priority: "low"})})
		tok2, a2 := connect(&e.ws.ID, "Mac")
		if a1.AgentID != a2.AgentID {
			t.Fatalf("expected same agent, got %s and %s", a1.AgentID, a2.AgentID)
		}
		e.refused(skip(e.OAuthAccessActor(ctx, tok1.AccessToken, "192.0.2.1")), "bad_key")
		must(e.OAuthAccessActor(ctx, tok2.AccessToken, "192.0.2.1"))(t)
		e.issue("After the reconnect", IssueInput{})
		if run := e.work(rule); run.State != "done" {
			t.Errorf("the automation of the program ended with its old key: %+v", run)
		}

		// Connect with "all" (nil): agent in ws1 only (subset of {ws1, ws2}) is reused and added to ws2.
		_, aAll := connect(nil, "Linux")
		if aAll.AgentID != a1.AgentID {
			t.Fatalf("expected all-workspaces to reuse subset agent %s, got %s", a1.AgentID, aAll.AgentID)
		}
		if n := e.count(`SELECT COUNT(*) FROM workspace_members WHERE user_id = ?`, a1.AgentID); n != 2 {
			t.Fatalf("agent memberships = %d, want 2", n)
		}
		_ = ws2

		// Browser connection appears with kind=browser, own_names=false, name=Linux, and UpdateAPIKey works.
		keys := must(e.APIKeys(ctx, e.owner, APIKeyQuery{UserID: a1.AgentID}))(t)
		idx := slices.IndexFunc(keys, func(k APIKey) bool { return k.Name == "Linux" })
		if idx < 0 || keys[idx].Kind != "browser" || keys[idx].OwnNames {
			t.Fatalf("unexpected browser keys: %+v", keys)
		}
		updated := must(e.UpdateAPIKey(ctx, e.owner, keys[idx].ID, APIKeyChange{
			Name: ptr("Workstation"), ProjectIDs: &[]string{e.p.ID},
		}))(t)
		if updated.Name != "Workstation" || !updated.Limited || !slices.Equal(updated.ProjectIDs, []string{e.p.ID}) {
			t.Fatalf("unexpected updated key: %+v", updated)
		}
		e.refused(skip(e.UpdateAPIKey(ctx, e.owner, keys[idx].ID, APIKeyChange{OwnNames: ptr(true)})), "invalid")

		// Unknown program matches by cleaned name with program=nil.
		unknownReg := must(e.RegisterOAuthClient(OAuthRegisterInput{
			ClientName:   "Nora Helper",
			RedirectURIs: []string{"http://127.0.0.1:5001/cb"},
		}, "192.0.2.1"))(t)
		uReq := oauthQuery(map[string]string{
			"client_id": unknownReg.ClientID, "redirect_uri": "http://127.0.0.1:5001/cb",
			"response_type": "code", "code_challenge": challenge, "code_challenge_method": "S256",
		})
		uDec := must(e.DecideOAuth(ctx, e.owner, OAuthDecisionInput{
			Request: uReq, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read"}, Computer: "Mac",
		}))(t)
		uCode := must(url.Parse(uDec.RedirectTo))(t).Query().Get("code")
		uTok := must(e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "authorization_code", Code: uCode, RedirectURI: "http://127.0.0.1:5001/cb",
			ClientID: unknownReg.ClientID, CodeVerifier: verifier,
		}, "192.0.2.1"))(t)
		uActor := must(e.OAuthAccessActor(ctx, uTok.AccessToken, "192.0.2.1"))(t)
		if uActor.program != nil || uActor.Name != "Nora Helper" {
			t.Fatalf("unexpected unknown agent: name=%q program=%v", uActor.Name, uActor.program)
		}

		// Revoking the key ends both access and refresh tokens immediately.
		e.ok(e.RevokeAPIKey(ctx, e.owner, uActor.KeyID))
		e.refused(skip(e.OAuthAccessActor(ctx, uTok.AccessToken, "192.0.2.1")), "bad_key")
		_, err := e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "refresh_token", RefreshToken: uTok.RefreshToken, ClientID: unknownReg.ClientID,
		}, "192.0.2.1")
		if oauthErrCode(err) != "invalid_grant" {
			t.Fatalf("refresh after revoke err = %v", err)
		}
	})
}

func TestOAuthRightsRefusedAndCodeReplay(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		nora := addTestSession(e, e.join("Nora Member", "member"))
		ada := addTestSession(e, e.join("Ada Viewer", "viewer"))
		mia := addTestSession(e, e.join("Mia Limited", "member", e.p.ID))

		reg := must(e.RegisterOAuthClient(OAuthRegisterInput{
			ClientName:   "OpenCode",
			RedirectURIs: []string{"http://127.0.0.1:6000/cb"},
		}, "192.0.2.1"))(t)
		verifier, challenge := pkcePair("c-valid-pkce-verifier-string-with-43-plus-chars-3")
		req := oauthQuery(map[string]string{
			"client_id": reg.ClientID, "redirect_uri": "http://127.0.0.1:6000/cb",
			"response_type": "code", "code_challenge": challenge, "code_challenge_method": "S256",
		})

		// Viewer and limited member get no eligible workspaces and cannot Allow.
		for _, who := range []Actor{ada, mia} {
			info := must(e.OAuthRequest(ctx, who, req, "Linux"))(t)
			if len(info.Workspaces) != 0 {
				t.Errorf("%s saw workspaces %+v, want empty", who.Name, info.Workspaces)
			}
			e.refused(skip(e.DecideOAuth(ctx, who, OAuthDecisionInput{
				Request: req, Allow: true, WorkspaceID: nil, Scopes: []string{"read"}, Computer: "Linux",
			})), "forbidden")
			e.refused(skip(e.DecideOAuth(ctx, who, OAuthDecisionInput{
				Request: req, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read"}, Computer: "Linux",
			})), "forbidden")
		}

		// levelSQL proof: if an owner later becomes viewer or limited, their existing connected
		// program agent is immediately capped to viewer/limited as well.
		dec := must(e.DecideOAuth(ctx, nora, OAuthDecisionInput{
			Request: req, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read", "write"}, Computer: "Mac",
		}))(t)
		code := must(url.Parse(dec.RedirectTo))(t).Query().Get("code")
		tok := must(e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "authorization_code", Code: code, RedirectURI: "http://127.0.0.1:6000/cb",
			ClientID: reg.ClientID, CodeVerifier: verifier,
		}, "192.0.2.1"))(t)

		// Code replay ends the connection created from it.
		_, err := e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "authorization_code", Code: code, RedirectURI: "http://127.0.0.1:6000/cb",
			ClientID: reg.ClientID, CodeVerifier: verifier,
		}, "192.0.2.1")
		if oauthErrCode(err) != "invalid_grant" {
			t.Fatalf("replay err = %v", err)
		}
		e.refused(skip(e.OAuthAccessActor(ctx, tok.AccessToken, "192.0.2.1")), "bad_key")
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'oauth.code_reused'`); n != 1 {
			t.Fatalf("audit oauth.code_reused count = %d, want 1", n)
		}

		// Reconnect Nora, then downgrade Nora to viewer -> agent loses write access.
		dec = must(e.DecideOAuth(ctx, nora, OAuthDecisionInput{
			Request: req, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read", "write"}, Computer: "Mac",
		}))(t)
		code = must(url.Parse(dec.RedirectTo))(t).Query().Get("code")
		tok = must(e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "authorization_code", Code: code, RedirectURI: "http://127.0.0.1:6000/cb",
			ClientID: reg.ClientID, CodeVerifier: verifier,
		}, "192.0.2.1"))(t)
		agent := must(e.OAuthAccessActor(ctx, tok.AccessToken, "192.0.2.1"))(t)
		must(e.UpdateMember(ctx, e.owner, e.ws.ID, nora.UserID, MemberInput{Role: ptr("viewer")}))(t)
		e.refused(skip(e.CreateIssue(ctx, agent, e.p.ID, IssueInput{Title: ptr("Should fail")})), "forbidden")

		// Restore Nora, limit Nora to zero projects -> agent sees zero projects.
		must(e.UpdateMember(ctx, e.owner, e.ws.ID, nora.UserID, MemberInput{Role: ptr("member"), Limited: ptr(true), ProjectIDs: &[]string{}}))(t)
		e.refused(skip(e.Project(ctx, agent, e.p.ID)), "not_found")

		// Person loses workspace between Allow and exchange.
		nora2 := addTestSession(e, e.join("Nora Two", "member"))
		dec = must(e.DecideOAuth(ctx, nora2, OAuthDecisionInput{
			Request: req, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read"}, Computer: "Mac",
		}))(t)
		code = must(url.Parse(dec.RedirectTo))(t).Query().Get("code")
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, nora2.UserID))
		_, err = e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "authorization_code", Code: code, RedirectURI: "http://127.0.0.1:6000/cb",
			ClientID: reg.ClientID, CodeVerifier: verifier,
		}, "192.0.2.1")
		if oauthErrCode(err) != "invalid_grant" {
			t.Fatalf("lost workspace exchange err = %v", err)
		}

		// Person disabled between Allow and exchange.
		nora3 := addTestSession(e, e.join("Nora Three", "member"))
		dec = must(e.DecideOAuth(ctx, nora3, OAuthDecisionInput{
			Request: req, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read"}, Computer: "Mac",
		}))(t)
		code = must(url.Parse(dec.RedirectTo))(t).Query().Get("code")
		e.sql(`UPDATE users SET disabled_at = 1 WHERE id = ?`, nora3.UserID)
		_, err = e.ExchangeOAuthToken(ctx, OAuthTokenInput{
			GrantType: "authorization_code", Code: code, RedirectURI: "http://127.0.0.1:6000/cb",
			ClientID: reg.ClientID, CodeVerifier: verifier,
		}, "192.0.2.1")
		if oauthErrCode(err) != "invalid_grant" {
			t.Fatalf("disabled user exchange err = %v", err)
		}
	})
}

// Once the token that followed is used too, the old one is no slow second session any more.
func TestOAuthOldTokenAfterItsSuccessorEndsTheConnection(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		connect, _ := oauthConnector(e, addTestSession(e, e.owner))
		first, clientID := connect("Mac")
		refresh := func(token string) (OAuthTokenOutput, error) {
			return e.ExchangeOAuthToken(ctx, OAuthTokenInput{GrantType: "refresh_token", RefreshToken: token, ClientID: clientID}, "192.0.2.1")
		}
		second := must(refresh(first.RefreshToken))(t)
		third := must(refresh(second.RefreshToken))(t)
		now = now.Add(10 * time.Second)
		if _, err := refresh(first.RefreshToken); oauthErrCode(err) != "invalid_grant" {
			t.Fatalf("old token after its successor: %v", err)
		}
		e.refused(skip(e.OAuthAccessActor(ctx, third.AccessToken, "192.0.2.1")), "bad_key")
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'oauth.refresh_reused'`); n != 1 {
			t.Fatalf("%d audit entries, want 1", n)
		}
	})
}

func TestOAuthEndsWithThePassword(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		owner := addTestSession(e, e.owner)
		connect, allow := oauthConnector(e, owner)
		tok, _ := connect("Mac")
		key := e.key(owner, "", nil)

		// Ending the sessions takes back what was allowed but not fetched; connections stay.
		waiting := allow("Linux")
		e.ok(e.RevokeSession(ctx, owner, ""))
		if _, err := waiting(); oauthErrCode(err) != "invalid_grant" {
			t.Fatalf("code after the sessions ended: %v", err)
		}
		must(e.OAuthAccessActor(ctx, tok.AccessToken, "192.0.2.1"))(t)

		waiting = allow("Linux")
		e.ok(e.ChangePassword(ctx, owner, "", "another long password"))
		if _, err := waiting(); oauthErrCode(err) != "invalid_grant" {
			t.Fatalf("code after the password changed: %v", err)
		}
		e.refused(skip(e.OAuthAccessActor(ctx, tok.AccessToken, "192.0.2.1")), "bad_key")
		if n := e.count(`SELECT COUNT(*) FROM api_keys WHERE revoked_at IS NULL AND id = '` + key.KeyID + `'`); n != 1 {
			t.Error("the API key ended with the password")
		}
	})
}

// oauthConnector registers a program. connect allows it and fetches its tokens; allow leaves the fetching to the caller.
func oauthConnector(e *env, who Actor) (connect func(computer string) (OAuthTokenOutput, string), allow func(computer string) func() (OAuthTokenOutput, error)) {
	e.t.Helper()
	ctx := e.t.Context()
	reg := must(e.RegisterOAuthClient(OAuthRegisterInput{ClientName: "Codex", RedirectURIs: []string{"http://127.0.0.1:6000/cb"}}, "192.0.2.1"))(e.t)
	verifier, challenge := pkcePair("d-valid-pkce-verifier-string-with-43-plus-chars-4")
	req := oauthQuery(map[string]string{
		"client_id": reg.ClientID, "redirect_uri": "http://127.0.0.1:6000/cb",
		"response_type": "code", "code_challenge": challenge, "code_challenge_method": "S256",
	})
	allow = func(computer string) func() (OAuthTokenOutput, error) {
		dec := must(e.DecideOAuth(ctx, who, OAuthDecisionInput{Request: req, Allow: true, WorkspaceID: &e.ws.ID, Scopes: []string{"read", "write"}, Computer: computer}))(e.t)
		code := must(url.Parse(dec.RedirectTo))(e.t).Query().Get("code")
		return func() (OAuthTokenOutput, error) {
			return e.ExchangeOAuthToken(ctx, OAuthTokenInput{
				GrantType: "authorization_code", Code: code, RedirectURI: "http://127.0.0.1:6000/cb", ClientID: reg.ClientID, CodeVerifier: verifier,
			}, "192.0.2.1")
		}
	}
	connect = func(computer string) (OAuthTokenOutput, string) {
		return must(allow(computer)())(e.t), reg.ClientID
	}
	return connect, allow
}

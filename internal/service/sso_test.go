package service

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

func (e *env) makeAdmin() Actor {
	e.t.Helper()
	e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
	e.owner.IsAdmin = true
	return e.owner
}

func TestAuthProvidersConfiguredFromScreen(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		var logBuf bytes.Buffer
		e.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
		admin := e.makeAdmin()

		const (
			googleID     = "google-client-id"
			googleSecret = "google-top-secret-value"
			githubID     = "github-client-id"
			githubSecret = "github-top-secret-value"
			oidcID       = "oidc-client-id"
			oidcSecret   = "oidc-top-secret-value"
		)

		oidcSrv := newSignInServer(t, e.clock)
		oidcSrv.about["token_endpoint_auth_methods_supported"] = []string{"client_secret_post"}
		oidcSrv.person = person("olga", "olga-owner@example.com", true)
		googleSrv := newGoogleTestServer(t, e.clock, googleID)
		googleSrv.claims = map[string]any{"sub": "g-1", "email": "olga-owner@example.com", "email_verified": true, "name": "Olga"}

		var tokenSeen map[string]string
		e.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if strings.HasPrefix(r.URL.String(), testIssuer) {
				if strings.HasSuffix(r.URL.Path, "/token") {
					_ = r.ParseForm()
					id, secret, _ := r.BasicAuth()
					if id == "" {
						id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
					}
					if id != oidcID || secret != oidcSecret {
						w := httptest.NewRecorder()
						w.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
						return w.Result(), nil
					}
					v, ok := oidcSrv.codes[r.PostFormValue("code")]
					delete(oidcSrv.codes, r.PostFormValue("code"))
					if !ok {
						w := httptest.NewRecorder()
						w.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
						return w.Result(), nil
					}
					claims := map[string]any{
						"iss": testIssuer, "aud": oidcID, "nonce": v.nonce,
						"iat": e.clock().Unix(), "exp": e.clock().Add(5 * time.Minute).Unix(),
						"sub": "olga", "email": "olga-owner@example.com", "email_verified": true, "name": "Olga",
					}
					w := httptest.NewRecorder()
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"access_token": "oidc-access", "token_type": "Bearer",
						"id_token": oidcSrv.sign("ES256", oidcSrv.kid, claims),
					})
					return w.Result(), nil
				}
				return oidcSrv.RoundTrip(r)
			}
			w := httptest.NewRecorder()
			var body any
			switch r.URL.Host + r.URL.Path {
			case "www.googleapis.com/oauth2/v3/certs":
				return googleSrv.RoundTrip(r)
			case "oauth2.googleapis.com/token":
				res, err := googleSrv.RoundTrip(r)
				tokenSeen = map[string]string{"google_id": googleSrv.lastID, "google_secret": googleSrv.lastSecret}
				return res, err
			case "github.com/login/oauth/access_token":
				_ = r.ParseForm()
				tokenSeen = map[string]string{"github_id": r.PostFormValue("client_id"), "github_secret": r.PostFormValue("client_secret")}
				body = map[string]any{"access_token": "ht"}
			case "api.github.com/user":
				body = map[string]any{"id": 42, "login": "olga"}
			case "api.github.com/user/emails":
				body = []any{map[string]any{"email": "olga-owner@example.com", "primary": true, "verified": true}}
			default:
				t.Fatalf("unexpected request: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(body)
			return w.Result(), nil
		})}

		// Token for linking needs a real browser session.
		tok := must(createSession(ctx, e.DB.Q(), admin.UserID, "", ""))(t)
		admin = must(e.SessionActor(ctx, tok, ""))(t)
		admin.IsAdmin = true

		// Initially nothing is configured.
		initial := must(e.AuthProviders(ctx, admin))(t)
		if len(initial) != 3 || initial[0].Configured || initial[1].Configured || initial[2].Configured {
			t.Fatalf("initial providers = %+v", initial)
		}
		if initial[0].RedirectURL != e.Cfg.BaseURL+"/api/v1/auth/oauth/google/callback" ||
			initial[1].RedirectURL != e.Cfg.BaseURL+"/api/v1/auth/oauth/github/callback" ||
			initial[2].RedirectURL != e.Cfg.BaseURL+"/api/v1/auth/oauth/oidc/callback" {
			t.Fatalf("redirect URLs = %+v", initial)
		}

		// Configure Google, GitHub and OIDC without restart.
		gSaved := must(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: googleID, ClientSecret: googleSecret}))(t)
		if !gSaved.Configured || !gSaved.Enabled || gSaved.Source != "db" || !gSaved.HasSecret || gSaved.ClientID != googleID {
			t.Fatalf("google saved = %+v", gSaved)
		}
		ghSaved := must(e.SaveAuthProvider(ctx, admin, "github", AuthProviderInput{ClientID: githubID, ClientSecret: githubSecret}))(t)
		if !ghSaved.Configured || !ghSaved.Enabled || ghSaved.Source != "db" || !ghSaved.HasSecret || ghSaved.ClientID != githubID {
			t.Fatalf("github saved = %+v", ghSaved)
		}
		oSaved := must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
			Issuer: testIssuer, ClientID: oidcID, ClientSecret: oidcSecret, Name: "Team ID", TrustEmail: ptr(true),
		}))(t)
		if !oSaved.Configured || !oSaved.Enabled || oSaved.Source != "db" || !oSaved.HasSecret || oSaved.Issuer != testIssuer || oSaved.Name != "Team ID" || !oSaved.TrustEmail {
			t.Fatalf("oidc saved = %+v", oSaved)
		}

		// Instance and System reflect all three immediately.
		inst := must(e.Instance(ctx))(t)
		if !slices.Equal(inst.Providers, []string{"google", "github", "oidc"}) || inst.OIDCName != "Team ID" {
			t.Fatalf("instance = %+v", inst)
		}
		sys := must(e.System(ctx, admin))(t)
		if !sys.SignIn.Google || !sys.SignIn.GitHub || !sys.SignIn.OIDC {
			t.Fatalf("system sign_in = %+v", sys.SignIn)
		}

		// Each provider works for linking and signing in immediately.
		for _, p := range []string{"google", "github"} {
			redirect, cookie, err := e.StartOAuth(ctx, admin, p, "")
			e.ok(err)
			u := must(url.Parse(redirect))(t)
			if p == "google" {
				googleSrv.set(func() { googleSrv.codes["code"] = u.Query().Get("nonce") })
			}
			if _, err := e.FinishOAuth(ctx, admin, p, u.Query().Get("state"), "code", cookie, ""); err != nil {
				t.Fatalf("%s link failed: %v", p, err)
			}
			if tokenSeen[p+"_secret"] != map[string]string{"google": googleSecret, "github": githubSecret}[p] {
				t.Fatalf("%s secret was not sent to provider: %+v", p, tokenSeen)
			}
			redirect, cookie, err = e.StartOAuth(ctx, Actor{}, p, "")
			e.ok(err)
			u = must(url.Parse(redirect))(t)
			if p == "google" {
				googleSrv.set(func() { googleSrv.codes["code"] = u.Query().Get("nonce") })
			}
			session := must(e.FinishOAuth(ctx, Actor{}, p, u.Query().Get("state"), "code", cookie, ""))(t)
			if session == "" {
				t.Fatalf("%s sign-in returned empty session", p)
			}
		}

		// OIDC links and signs in using the freshly cached discovery document.
		redirect, cookie, err := e.StartOAuth(ctx, admin, "oidc", "")
		e.ok(err)
		u := must(url.Parse(redirect))(t)
		code := store.NewID()
		oidcSrv.set(func() { oidcSrv.codes[code] = visit{u.Query().Get("nonce"), u.Query().Get("code_challenge")} })
		if _, err := e.FinishOAuth(ctx, admin, "oidc", u.Query().Get("state"), code, cookie, ""); err != nil {
			t.Fatalf("oidc link failed: %v", err)
		}
		redirect, cookie, err = e.StartOAuth(ctx, Actor{}, "oidc", "")
		e.ok(err)
		u = must(url.Parse(redirect))(t)
		code = store.NewID()
		oidcSrv.set(func() { oidcSrv.codes[code] = visit{u.Query().Get("nonce"), u.Query().Get("code_challenge")} })
		if session := must(e.FinishOAuth(ctx, Actor{}, "oidc", u.Query().Get("state"), code, cookie, ""))(t); session == "" {
			t.Fatal("oidc sign-in returned empty session")
		}

		// Verify secrets are sealed in DB and absent from API, logs, audit log, and exports.
		rawSettings := must(e.loadSettingsValues(ctx, e.DB.Q()))(t)
		for _, secret := range []string{googleSecret, githubSecret, oidcSecret} {
			for k, val := range rawSettings {
				if strings.Contains(val, secret) {
					t.Fatalf("plaintext secret leaked in settings[%s]", k)
				}
			}
			if strings.Contains(logBuf.String(), secret) {
				t.Fatalf("secret leaked in logs: %s", logBuf.String())
			}
			if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE details LIKE ?`, "%"+secret+"%"); n != 0 {
				t.Fatalf("secret leaked in audit_log (%d rows)", n)
			}
			if raw, err := json.Marshal(must(e.AuthProviders(ctx, admin))(t)); err != nil || strings.Contains(string(raw), secret) {
				t.Fatalf("secret leaked in AuthProviders JSON")
			}
		}
		if rawSettings[settingAuthGoogleSecret] == "" || rawSettings[settingAuthGitHubSecret] == "" || rawSettings[settingAuthOIDCSecret] == "" {
			t.Fatal("expected sealed secrets in settings")
		}
		var exportBuf bytes.Buffer
		e.ok(must(e.ExportProject(ctx, admin, e.p.ID, "json"))(t).Write(&exportBuf))
		archivePath := filepath.Join(t.TempDir(), "kura.tar.gz")
		must(e.Backup(ctx, archivePath))(t)
		archiveRaw := must(os.ReadFile(archivePath))(t)
		gz := must(gzip.NewReader(bytes.NewReader(archiveRaw)))(t)
		tr := tar.NewReader(gz)
		var archiveEntries bytes.Buffer
		for {
			_, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			e.ok(err)
			_, err = io.Copy(&archiveEntries, tr)
			e.ok(err)
		}
		e.ok(gz.Close())
		for _, secret := range []string{googleSecret, githubSecret, oidcSecret} {
			if strings.Contains(exportBuf.String(), secret) {
				t.Fatalf("plaintext secret leaked in project JSON export")
			}
			if bytes.Contains(archiveEntries.Bytes(), []byte(secret)) {
				t.Fatalf("plaintext secret leaked in backup archive")
			}
		}

		// Self-error scrubber scrubs DB-stored secrets and OIDC issuer.
		must(e.UpdateProject(ctx, admin, e.p.ID, ProjectInput{AgentApproval: ptr(true), AgentsInternet: ptr(internetDocs)}))(t)
		f := e.runnerSetup("sso-scrub", worksForOwner)
		must(e.CreateTeamNode(ctx, admin, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: f.bot.UserID}))(t)
		must(e.SetSettings(ctx, admin, SettingsInput{ReportsProjectID: &e.p.ID}))(t)
		res := must(e.ReportSelfError(ctx, SelfError{
			Source: "server",
			Title:  "sso failure",
			Detail: "leaked " + googleSecret + " " + githubSecret + " " + oidcSecret + " " + testIssuer,
		}))(t)
		issue := must(e.Issue(ctx, admin, res.ID))(t)
		for _, secret := range []string{googleSecret, githubSecret, oidcSecret, "id.example.com"} {
			if strings.Contains(issue.Description, secret) {
				t.Fatalf("self-error report leaked %q: %s", secret, issue.Description)
			}
		}

		// Toggle off/on works via SetSettings while DB-configured.
		must(e.SetSettings(ctx, admin, SettingsInput{Google: ptr(false), OIDCJoin: ptr(true)}))(t)
		inst = must(e.Instance(ctx))(t)
		if slices.Contains(inst.Providers, "google") {
			t.Fatalf("google should be off, got %+v", inst.Providers)
		}
		must(e.SetSettings(ctx, admin, SettingsInput{Google: ptr(true)}))(t)

		// Updating name or trust_email without re-entering secret keeps existing secret.
		oUpdated := must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
			Issuer: testIssuer, ClientID: oidcID, Name: "Corp SSO", TrustEmail: ptr(false),
		}))(t)
		if oUpdated.Name != "Corp SSO" || oUpdated.TrustEmail || !oUpdated.HasSecret {
			t.Fatalf("oidc metadata update = %+v", oUpdated)
		}
		if must(e.Instance(ctx))(t).OIDCName != "Corp SSO" {
			t.Fatal("instance oidc_name did not update immediately")
		}

		// Changing client_id or issuer without a secret is refused.
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "other-google"})), "invalid")
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "github", AuthProviderInput{ClientID: "other-github"})), "invalid")
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{Issuer: testIssuer, ClientID: "other-oidc"})), "invalid")
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{Issuer: "https://other.example.com", ClientID: oidcID})), "invalid")

		// Switching issuer with a new secret leaves existing oidc_identities intact.
		otherIssuer := "https://other.example.com/realms/team"
		otherSrv := newSignInServer(t, e.clock)
		otherSrv.about["issuer"] = otherIssuer
		otherSrv.about["authorization_endpoint"] = otherIssuer + "/authorize"
		otherSrv.about["token_endpoint"] = otherIssuer + "/token"
		otherSrv.about["jwks_uri"] = otherIssuer + "/keys"
		otherSrv.about["userinfo_endpoint"] = otherIssuer + "/me"
		prevTransport := e.HTTP.Transport
		e.HTTP.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			if strings.HasPrefix(r.URL.String(), otherIssuer) {
				reqCopy := r.Clone(r.Context())
				u2, _ := url.Parse(strings.Replace(r.URL.String(), otherIssuer, testIssuer, 1))
				reqCopy.URL = u2
				return otherSrv.RoundTrip(reqCopy)
			}
			return prevTransport.RoundTrip(r)
		})
		// Start an auth flow against old issuer before switching.
		_, oldCookie, err := e.StartOAuth(ctx, Actor{}, "oidc", "")
		e.ok(err)
		oldState := fromJSON[oauthState](must(e.unseal("oauth", oldCookie))(t))

		must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
			Issuer: otherIssuer, ClientID: oidcID, ClientSecret: "other-secret-value", Name: "Other",
		}))(t)
		// Flow started against old issuer is rejected without hitting the new issuer.
		_, err = e.FinishOAuth(ctx, Actor{}, "oidc", oldState.State, "code", oldCookie, "")
		e.refused(err, "oauth_expired")

		// Old link still exists in DB, hidden while on otherIssuer, restored when back on testIssuer.
		if n := e.count(`SELECT COUNT(*) FROM oidc_identities WHERE user_id = ? AND issuer = ?`, admin.UserID, testIssuer); n != 1 {
			t.Fatalf("expected old link kept in DB, got %d", n)
		}
		if slices.Contains(must(e.Me(ctx, admin))(t).Providers, "oidc") {
			t.Fatal("old issuer link must not appear active on new issuer")
		}
		must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
			Issuer: testIssuer, ClientID: oidcID, ClientSecret: oidcSecret, Name: "Team ID",
		}))(t)
		if !slices.Contains(must(e.Me(ctx, admin))(t).Providers, "oidc") {
			t.Fatal("old issuer link should be active again when issuer is restored")
		}

		// Corrupted/unreadable secret does not break Instance or AuthProviders.
		e.sql(`UPDATE settings SET value = 'not-valid-ciphertext' WHERE key = ?`, settingAuthGoogleSecret)
		if slices.Contains(must(e.Instance(ctx))(t).Providers, "google") {
			t.Fatal("unreadable google secret must disable provider")
		}
		afterCorrupt := must(e.AuthProviders(ctx, admin))(t)
		if afterCorrupt[0].Configured || afterCorrupt[0].HasSecret || afterCorrupt[0].Source != "db" {
			t.Fatalf("corrupted google view = %+v", afterCorrupt[0])
		}
		// Updating metadata without secret fails when stored secret is unreadable.
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: googleID})), "invalid")

		// Removing provider clears config/secret/toggle but preserves account links.
		e.ok(e.DeleteAuthProvider(ctx, admin, "oidc"))
		if n := e.count(`SELECT COUNT(*) FROM oidc_identities WHERE user_id = ? AND issuer = ?`, admin.UserID, testIssuer); n != 1 {
			t.Fatalf("DeleteAuthProvider must keep account links, got %d", n)
		}
		if slices.Contains(must(e.Instance(ctx))(t).Providers, "oidc") {
			t.Fatal("removed oidc provider must disappear from instance")
		}
	})
}

func TestAuthProvidersEnvWinsAsWholeAndRights(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		admin := e.makeAdmin()

		// Save DB configs first.
		oidcSrv := newSignInServer(t, e.clock)
		e.HTTP = &http.Client{Transport: oidcSrv}
		must(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "db-g-id", ClientSecret: "db-g-secret"}))(t)
		must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
			Issuer: testIssuer, ClientID: "db-o-id", ClientSecret: "db-o-secret", Name: "DB SSO", TrustEmail: ptr(true),
		}))(t)

		// Partial env-only OIDC Name/TrustEmail (without Issuer/ClientID/ClientSecret) must NOT override DB.
		e.Cfg.OIDC = config.OIDC{Name: "Ignored Env Name", TrustEmail: false}
		list := must(e.AuthProviders(ctx, admin))(t)
		if list[2].Source != "db" || list[2].Name != "DB SSO" || !list[2].TrustEmail {
			t.Fatalf("partial env must not override DB: %+v", list[2])
		}

		// Full env config wins as a whole over DB (including Name and TrustEmail).
		e.Cfg.Google = config.OAuthApp{ClientID: "env-g-id", ClientSecret: "env-g-secret"}
		e.Cfg.OIDC = config.OIDC{
			OAuthApp:   config.OAuthApp{ClientID: "env-o-id", ClientSecret: "env-o-secret"},
			Issuer:     "https://env.example.com/realms/main",
			Name:       "",
			TrustEmail: false,
		}
		list = must(e.AuthProviders(ctx, admin))(t)
		if list[0].Source != "env" || list[0].ClientID != "env-g-id" || !list[0].HasSecret {
			t.Fatalf("env google = %+v", list[0])
		}
		if list[2].Source != "env" || list[2].ClientID != "env-o-id" || list[2].Issuer != "https://env.example.com/realms/main" || list[2].Name != "" || list[2].TrustEmail {
			t.Fatalf("env oidc must win as a whole: %+v", list[2])
		}
		// Editing or removing env-configured providers is refused.
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "x", ClientSecret: "y"})), "managed_by_env")
		e.refused(e.DeleteAuthProvider(ctx, admin, "google"), "managed_by_env")
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{Issuer: testIssuer, ClientID: "x", ClientSecret: "y"})), "managed_by_env")
		e.refused(e.DeleteAuthProvider(ctx, admin, "oidc"), "managed_by_env")

		// Unknown provider is 404.
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "facebook", AuthProviderInput{ClientID: "x", ClientSecret: "y"})), "not_found")
		e.refused(e.DeleteAuthProvider(ctx, admin, "facebook"), "not_found")

		// Google/GitHub reject OIDC-only fields.
		e.Cfg.Google = config.OAuthApp{}
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "x", ClientSecret: "y", Issuer: testIssuer})), "invalid")
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "github", AuthProviderInput{ClientID: "x", ClientSecret: "y", Name: "GH"})), "invalid")
		e.refused(skip(e.SaveAuthProvider(ctx, admin, "github", AuthProviderInput{ClientID: "x", ClientSecret: "y", TrustEmail: ptr(true)})), "invalid")

		// Rights: signed-out, non-admin member, admin API key, agent key, and connected OAuth program are refused.
		member := e.join("Mia", "member")
		_, adminKeyToken, err := e.CreateAPIKey(ctx, admin, APIKeyInput{Name: "admin-key", Scopes: []string{ScopeRead, ScopeWrite, ScopeDelete}})
		e.ok(err)
		adminKey := must(e.KeyActor(ctx, adminKeyToken, "api", ""))(t)
		bot := e.agent(admin, "Bot")
		_, agentKeyToken, err := e.CreateAPIKey(ctx, admin, APIKeyInput{Name: "bot-key", UserID: bot.UserID, Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		agentKey := must(e.KeyActor(ctx, agentKeyToken, "api", ""))(t)
		connected := Actor{UserID: admin.UserID, Kind: "human", IsAdmin: true, KeyID: "browser-key", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}

		for name, tc := range map[string]struct {
			actor Actor
			code  string
		}{
			"signed out":        {Actor{}, "unauthenticated"},
			"member":            {member, "forbidden"},
			"admin api key":     {adminKey, "session_required"},
			"agent api key":     {agentKey, "session_required"},
			"connected program": {connected, "session_required"},
		} {
			t.Run(name, func(t *testing.T) {
				e.refused(skip(e.AuthProviders(ctx, tc.actor)), tc.code)
				e.refused(skip(e.SaveAuthProvider(ctx, tc.actor, "github", AuthProviderInput{ClientID: "x", ClientSecret: "y"})), tc.code)
				e.refused(e.DeleteAuthProvider(ctx, tc.actor, "github"), tc.code)
			})
		}
	})
}

func TestAuthProviderOIDCDiscoveryAndAddressRules(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		admin := e.makeAdmin()
		e.Cfg.AllowPrivateWebhooks = true // Screen-entered issuers must still refuse private/local/http addresses.

		// Reject local, private, plain http, credentials, query, fragment even with AllowPrivateWebhooks=true.
		for _, bad := range []string{
			"http://id.example.com/realms/team",
			"http://localhost:9000",
			"https://localhost/realms/team",
			"https://LOCALHOST/realms/team",
			"https://127.0.0.1/realms/team",
			"https://10.0.0.1/realms/team",
			"https://169.254.169.254/latest",
			"https://user:pass@id.example.com/realms/team",
			"https://id.example.com/realms/team?a=1",
			"https://id.example.com/realms/team#frag",
		} {
			_, err := e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{Issuer: bad, ClientID: "kura", ClientSecret: "made-up-secret"})
			e.refused(err, "invalid")
		}

		// Discovery failures return clear reasons and save nothing.
		oidcSrv := newSignInServer(t, e.clock)
		e.HTTP = &http.Client{Transport: oidcSrv}
		cases := []struct {
			name   string
			mutate func()
			want   string
		}{
			{"down", func() { oidcSrv.down = true }, "no answer"},
			{"404", func() { oidcSrv.down = false; oidcSrv.fails = map[string]int{"/.well-known/openid-configuration": 404} }, "404"},
			{"issuer mismatch", func() { oidcSrv.fails = nil; oidcSrv.about["issuer"] = testIssuer + "/" }, "calls itself"},
			{"unsafe endpoint", func() {
				oidcSrv.about["issuer"] = testIssuer
				oidcSrv.about["jwks_uri"] = "https://127.0.0.1/keys"
			}, "jwks_uri"},
			{"symmetric only", func() {
				oidcSrv.about["jwks_uri"] = testIssuer + "/keys"
				oidcSrv.about["id_token_signing_alg_values_supported"] = []string{"HS256", "none"}
			}, "asymmetric"},
		}
		for _, tc := range cases {
			oidcSrv.set(tc.mutate)
			_, err := e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{Issuer: testIssuer, ClientID: "kura", ClientSecret: "made-up-secret"})
			e.refused(err, "invalid")
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: got %q, want substring %q", tc.name, err.Error(), tc.want)
			}
			if strings.Contains(err.Error(), "made-up-secret") {
				t.Errorf("%s: error leaked secret: %q", tc.name, err.Error())
			}
			if n := e.count(`SELECT COUNT(*) FROM settings WHERE key IN (?, ?)`, settingAuthOIDCConfig, settingAuthOIDCSecret); n != 0 {
				t.Fatalf("%s: failed discovery must save nothing, got %d rows", tc.name, n)
			}
		}
	})
}

func TestAuthProviderWarningDeduplicated(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		var logBuf bytes.Buffer
		e.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
		admin := e.makeAdmin()

		oidcSrv := newSignInServer(t, e.clock)
		e.HTTP = &http.Client{Transport: oidcSrv}
		must(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "g-id", ClientSecret: "g-secret"}))(t)
		must(e.SaveAuthProvider(ctx, admin, "github", AuthProviderInput{ClientID: "gh-id", ClientSecret: "gh-secret"}))(t)
		must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{Issuer: testIssuer, ClientID: "o-id", ClientSecret: "o-secret"}))(t)

		countFor := func(provider string) int {
			return strings.Count(logBuf.String(), "provider="+provider)
		}

		// Corrupt all three secrets; repeated Instance calls (which also resolve OIDC twice) warn once per provider.
		for _, k := range []string{settingAuthGoogleSecret, settingAuthGitHubSecret, settingAuthOIDCSecret} {
			e.sql(`UPDATE settings SET value = 'bad-secret-1' WHERE key = ?`, k)
		}
		for range 3 {
			must(e.Instance(ctx))(t)
		}
		for _, provider := range []string{"google", "github", "oidc"} {
			if got := countFor(provider); got != 1 {
				t.Fatalf("%s warned %d times, want 1:\n%s", provider, got, logBuf.String())
			}
		}

		// A different corrupt value warns once more only for the changed provider.
		e.sql(`UPDATE settings SET value = 'bad-secret-2' WHERE key = ?`, settingAuthGoogleSecret)
		for range 2 {
			must(e.Instance(ctx))(t)
		}
		if got := countFor("google"); got != 2 {
			t.Fatalf("google warned %d times after value change, want 2:\n%s", got, logBuf.String())
		}
		if countFor("github") != 1 || countFor("oidc") != 1 {
			t.Fatalf("unchanged providers warned again:\n%s", logBuf.String())
		}

		// Fixing a provider clears its warning state so a later failure warns once again.
		must(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "g-id", ClientSecret: "g-secret-2"}))(t)
		must(e.Instance(ctx))(t)
		e.sql(`UPDATE settings SET value = 'bad-secret-2' WHERE key = ?`, settingAuthGoogleSecret)
		for range 2 {
			must(e.Instance(ctx))(t)
		}
		if got := countFor("google"); got != 3 {
			t.Fatalf("google warned %d times after fix and re-break, want 3:\n%s", got, logBuf.String())
		}
		for _, raw := range []string{"bad-secret-1", "bad-secret-2", "g-secret-2"} {
			if strings.Contains(logBuf.String(), raw) {
				t.Fatalf("log leaked %q:\n%s", raw, logBuf.String())
			}
		}
	})
}

func TestAuthProviderConcurrentChanges(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		admin := e.makeAdmin()

		otherIssuer := "https://other.example.com/realms/team"
		oidcSrv := newSignInServer(t, e.clock)
		otherSrv := newSignInServer(t, e.clock)
		otherSrv.about["issuer"] = otherIssuer
		otherSrv.about["authorization_endpoint"] = otherIssuer + "/authorize"
		otherSrv.about["token_endpoint"] = otherIssuer + "/token"
		otherSrv.about["jwks_uri"] = otherIssuer + "/keys"
		otherSrv.about["userinfo_endpoint"] = otherIssuer + "/me"
		e.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if strings.HasPrefix(r.URL.String(), otherIssuer) {
				reqCopy := r.Clone(r.Context())
				u2, _ := url.Parse(strings.Replace(r.URL.String(), otherIssuer, testIssuer, 1))
				reqCopy.URL = u2
				return otherSrv.RoundTrip(reqCopy)
			}
			return oidcSrv.RoundTrip(r)
		})}

		t.Run("stale oidc save after issuer change", func(t *testing.T) {
			must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
				Issuer: testIssuer, ClientID: "oidc-1", ClientSecret: "secret-1", Name: "Team ID",
			}))(t)
			fired := false
			e.beforeAuthProviderTx = func(op, name string) {
				if fired || op != "save" || name != "oidc" {
					return
				}
				fired = true
				must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
					Issuer: otherIssuer, ClientID: "oidc-1", ClientSecret: "secret-2", Name: "Other",
				}))(t)
			}
			defer func() { e.beforeAuthProviderTx = nil }()

			_, err := e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
				Issuer: testIssuer, ClientID: "oidc-1", Name: "Stale Name",
			})
			e.refused(err, "stale")
			if !fired {
				t.Fatal("beforeAuthProviderTx hook did not run")
			}
			p := must(e.AuthProviders(ctx, admin))(t)[2]
			if !p.Configured || !p.HasSecret || p.Issuer != otherIssuer || p.Name != "Other" {
				t.Fatalf("after stale save, oidc = %+v", p)
			}
		})

		t.Run("stale oidc save after delete", func(t *testing.T) {
			must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
				Issuer: testIssuer, ClientID: "oidc-1", ClientSecret: "secret-1", Name: "Team ID",
			}))(t)
			fired := false
			e.beforeAuthProviderTx = func(op, name string) {
				if fired || op != "save" || name != "oidc" {
					return
				}
				fired = true
				e.ok(e.DeleteAuthProvider(ctx, admin, "oidc"))
			}
			defer func() { e.beforeAuthProviderTx = nil }()

			_, err := e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
				Issuer: testIssuer, ClientID: "oidc-1", Name: "Zombie",
			})
			e.refused(err, "stale")
			p := must(e.AuthProviders(ctx, admin))(t)[2]
			if p.Source != "none" || p.Configured || p.HasSecret {
				t.Fatalf("after stale save following delete, oidc = %+v", p)
			}
			if n := e.count(`SELECT COUNT(*) FROM settings WHERE key IN (?, ?)`, settingAuthOIDCConfig, settingAuthOIDCSecret); n != 0 {
				t.Fatalf("deleted oidc left %d setting rows", n)
			}
		})

		t.Run("stale google save after client id change and delete", func(t *testing.T) {
			must(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "g-1", ClientSecret: "gs-1"}))(t)
			fired := false
			e.beforeAuthProviderTx = func(op, name string) {
				if fired || op != "save" || name != "google" {
					return
				}
				fired = true
				must(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "g-2", ClientSecret: "gs-2"}))(t)
			}
			defer func() { e.beforeAuthProviderTx = nil }()

			_, err := e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "g-1", Enabled: ptr(false)})
			e.refused(err, "stale")
			p := must(e.AuthProviders(ctx, admin))(t)[0]
			if !p.Configured || !p.Enabled || !p.HasSecret || p.ClientID != "g-2" {
				t.Fatalf("after stale google save, google = %+v", p)
			}

			fired = false
			e.beforeAuthProviderTx = func(op, name string) {
				if fired || op != "save" || name != "google" {
					return
				}
				fired = true
				e.ok(e.DeleteAuthProvider(ctx, admin, "google"))
			}
			_, err = e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: "g-2", Enabled: ptr(false)})
			e.refused(err, "stale")
			p = must(e.AuthProviders(ctx, admin))(t)[0]
			if p.Source != "none" || p.Configured || p.HasSecret {
				t.Fatalf("after stale google save following delete, google = %+v", p)
			}
		})

		if e.DB.Dialect == store.Postgres {
			t.Run("postgres advisory lock held during save and delete", func(t *testing.T) {
				seen := map[string]bool{}
				e.afterAuthProviderLock = func(q *store.Q, op, name string) {
					if name != "oidc" {
						return
					}
					var key int64
					err := q.Get(ctx, &key, `SELECT ((classid::bigint << 32) | objid::bigint)
						FROM pg_locks
						WHERE locktype = 'advisory' AND granted AND objsubid = 1
							AND pid = pg_backend_pid()
							AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`)
					e.ok(err)
					var acquired bool
					e.ok(e.DB.Tx(ctx, func(q2 *store.Q) error {
						return q2.Get(ctx, &acquired, `SELECT pg_try_advisory_xact_lock(?)`, key)
					}))
					if acquired {
						t.Fatalf("%s did not block a second transaction from acquiring the auth provider lock", op)
					}
					seen[op] = true
				}
				defer func() { e.afterAuthProviderLock = nil }()

				must(e.SaveAuthProvider(ctx, admin, "oidc", AuthProviderInput{
					Issuer: testIssuer, ClientID: "oidc-lock", ClientSecret: "lock-secret",
				}))(t)
				e.ok(e.DeleteAuthProvider(ctx, admin, "oidc"))
				if !seen["save"] || !seen["delete"] {
					t.Fatalf("expected save and delete locks checked, got %+v", seen)
				}
			})
		}
	})
}

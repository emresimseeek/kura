package service

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

var (
	testGoogleKeysOnce  sync.Once
	testGoogleKey       *rsa.PrivateKey
	testGoogleOtherKey  *rsa.PrivateKey
	testGoogleKeysPanic error
)

func googleTestKeys(t *testing.T) (good, stranger *rsa.PrivateKey) {
	t.Helper()
	testGoogleKeysOnce.Do(func() {
		var err error
		testGoogleKey, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			testGoogleKeysPanic = err
			return
		}
		testGoogleOtherKey, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			testGoogleKeysPanic = err
		}
	})
	if testGoogleKeysPanic != nil {
		t.Fatal(testGoogleKeysPanic)
	}
	return testGoogleKey, testGoogleOtherKey
}

type googleTestServer struct {
	t        *testing.T
	now      func() time.Time
	clientID string

	mu         sync.Mutex
	key        *rsa.PrivateKey
	kid        string
	jwksStatus int
	codes      map[string]string
	claims     map[string]any
	say        func(claims map[string]any)
	rawToken   func(claims map[string]any) string
	noIDToken  bool
	onToken    func()
	lastSecret string
	lastID     string
}

func newGoogleTestServer(t *testing.T, now func() time.Time, clientID string) *googleTestServer {
	t.Helper()
	good, _ := googleTestKeys(t)
	return &googleTestServer{
		t:        t,
		now:      now,
		clientID: clientID,
		key:      good,
		kid:      "google-1",
		codes:    map[string]string{},
	}
}

func (f *googleTestServer) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *googleTestServer) sign(key *rsa.PrivateKey, alg, kid string, claims map[string]any) string {
	f.t.Helper()
	unsigned := encoded([]byte(toJSON(map[string]string{"alg": alg, "kid": kid}))) + "." + encoded([]byte(toJSON(claims)))
	switch alg {
	case "none":
		return unsigned + "."
	case "HS256":
		mac := hmac.New(sha256.New, key.N.Bytes())
		mac.Write([]byte(unsigned))
		return unsigned + "." + encoded(mac.Sum(nil))
	default:
		sum := sha256.Sum256([]byte(unsigned))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		if err != nil {
			f.t.Fatal(err)
		}
		return unsigned + "." + encoded(sig)
	}
}

func (f *googleTestServer) jwks() map[string]any {
	pub := f.key.PublicKey
	return map[string]any{
		"keys": []map[string]string{{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": f.kid,
			"n":   encoded(pub.N.Bytes()),
			"e":   encoded(big.NewInt(int64(pub.E)).Bytes()),
		}},
	}
}

func (f *googleTestServer) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Host + r.URL.Path {
	case "www.googleapis.com/oauth2/v3/certs":
		if f.jwksStatus != 0 {
			w.WriteHeader(f.jwksStatus)
			return w.Result(), nil
		}
		_ = json.NewEncoder(w).Encode(f.jwks())
	case "oauth2.googleapis.com/token":
		if f.onToken != nil {
			onToken := f.onToken
			f.mu.Unlock()
			onToken()
			f.mu.Lock()
		}
		_ = r.ParseForm()
		f.lastID = r.PostFormValue("client_id")
		f.lastSecret = r.PostFormValue("client_secret")
		code := r.PostFormValue("code")
		nonce := f.codes[code]
		delete(f.codes, code)
		if f.noIDToken {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "google-access"})
			return w.Result(), nil
		}
		now := f.now()
		claims := map[string]any{
			"iss":   googleIssuer,
			"aud":   f.clientID,
			"nonce": nonce,
			"iat":   now.Unix(),
			"exp":   now.Add(5 * time.Minute).Unix(),
		}
		maps.Copy(claims, f.claims)
		if f.say != nil {
			f.say(claims)
		}
		tok := f.sign(f.key, "RS256", f.kid, claims)
		if f.rawToken != nil {
			tok = f.rawToken(claims)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "google-access", "token_type": "Bearer", "id_token": tok})
	default:
		f.t.Errorf("unexpected Google request: %s", r.URL)
		w.WriteHeader(http.StatusNotFound)
	}
	return w.Result(), nil
}

func (f *googleTestServer) signIn(e *env, ctx context.Context, a Actor, invite string) (string, error) {
	e.t.Helper()
	redirect, cookie, err := e.StartOAuth(ctx, a, "google", invite)
	e.ok(err)
	u := must(url.Parse(redirect))(e.t)
	if u.Query().Get("nonce") == "" {
		e.t.Fatalf("google redirect missing nonce: %s", redirect)
	}
	if u.Query().Has("hd") {
		e.t.Fatalf("google redirect must not send hd parameter: %s", redirect)
	}
	code := store.NewID()
	f.set(func() { f.codes[code] = u.Query().Get("nonce") })
	return e.FinishOAuth(ctx, a, "google", u.Query().Get("state"), code, cookie, "")
}

func TestGoogleDomainJoin(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		var logBuf bytes.Buffer
		e.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
		at := time.Now()
		e.clock = func() time.Time { return at }
		admin := e.makeAdmin()

		tok := must(createSession(ctx, e.DB.Q(), admin.UserID, "", ""))(t)
		admin = must(e.SessionActor(ctx, tok, ""))(t)
		admin.IsAdmin = true

		// Cannot set non-empty google_domains before Google is configured.
		e.refused(skip(e.SetSettings(ctx, admin, SettingsInput{GoogleDomains: ptr([]string{"acme.example"})})), "invalid")

		// Configure Google via DB so the verifier checks against the active DB client ID.
		const (
			dbClientID     = "db-google-client-id"
			dbClientSecret = "db-google-client-secret"
		)
		googleSrv := newGoogleTestServer(t, e.clock, dbClientID)
		_, strangerKey := googleTestKeys(t)
		e.HTTP = &http.Client{Transport: googleSrv}
		must(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: dbClientID, ClientSecret: dbClientSecret}))(t)

		// Empty list by default lets nobody new in, even with matching hd.
		if got := must(e.AdminSettings(ctx, admin))(t).GoogleDomains; len(got) != 0 {
			t.Fatalf("default google_domains = %v, want empty", got)
		}
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-empty", "email": "new@acme.example", "email_verified": true, "name": "New", "hd": "acme.example"}
		})
		e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, "")), "not_linked")

		// Validation rejects bad domains and enforces the 100-domain cap.
		for _, bad := range []string{
			"", "https://acme.example", "acme.example/path", "@acme.example",
			"*.acme.example", "localhost", "127.0.0.1", "\u212acorp.example",
			"-acme.example", "acme-.example", "acme..example",
		} {
			e.refused(skip(e.SetSettings(ctx, admin, SettingsInput{GoogleDomains: ptr([]string{bad})})), "invalid")
		}
		tooMany := make([]string, 101)
		for i := range tooMany {
			tooMany[i] = "d" + strings.Repeat("a", i%5+1) + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + ".example"
		}
		e.refused(skip(e.SetSettings(ctx, admin, SettingsInput{GoogleDomains: ptr(tooMany)})), "invalid")

		// Rights: signed-out, member, admin API key, agent key, and connected program are refused.
		member := e.join("Mia", "member")
		_, adminKeyTok, err := e.CreateAPIKey(ctx, admin, APIKeyInput{Name: "ak", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		adminKey := must(e.KeyActor(ctx, adminKeyTok, "api", ""))(t)
		bot := e.agent(admin, "Bot")
		_, botKeyTok, err := e.CreateAPIKey(ctx, admin, APIKeyInput{Name: "bk", UserID: bot.UserID, Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		botKey := must(e.KeyActor(ctx, botKeyTok, "api", ""))(t)
		connected := Actor{UserID: admin.UserID, Kind: "human", IsAdmin: true, KeyID: "browser-key", Via: "mcp", Scopes: []string{ScopeRead, ScopeWrite}}
		for name, tc := range map[string]struct {
			actor Actor
			code  string
		}{
			"signed out":        {Actor{}, "unauthenticated"},
			"member":            {member, "forbidden"},
			"admin api key":     {adminKey, "session_required"},
			"agent api key":     {botKey, "session_required"},
			"connected program": {connected, "session_required"},
		} {
			t.Run(name, func(t *testing.T) {
				e.refused(skip(e.SetSettings(ctx, tc.actor, SettingsInput{GoogleDomains: ptr([]string{"acme.example"})})), tc.code)
			})
		}

		// Save normalizes case, deduplicates, sorts, and records an array in audit_log.
		saved := must(e.SetSettings(ctx, admin, SettingsInput{GoogleDomains: ptr([]string{"BETA.EXAMPLE", "acme.example", "Acme.Example"})}))(t)
		wantDomains := []string{"acme.example", "beta.example"}
		if !slices.Equal(saved.GoogleDomains, wantDomains) {
			t.Fatalf("saved google_domains = %v, want %v", saved.GoogleDomains, wantDomains)
		}
		if got := must(e.AuthProviders(ctx, admin))(t)[0].AllowedDomains; !slices.Equal(got, wantDomains) {
			t.Fatalf("AuthProviders google allowed_domains = %v, want %v", got, wantDomains)
		}
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'settings.updated' AND details LIKE '%"google_domains":["acme.example","beta.example"]%'`); n != 1 {
			t.Fatalf("expected clean google_domains array in audit_log, got %d", n)
		}

		// Saving Google metadata preserves allowed_domains in PUT response.
		reSaved := must(e.SaveAuthProvider(ctx, admin, "google", AuthProviderInput{ClientID: dbClientID}))(t)
		if !slices.Equal(reSaved.AllowedDomains, wantDomains) {
			t.Fatalf("SaveAuthProvider google allowed_domains = %v, want %v", reSaved.AllowedDomains, wantDomains)
		}

		// Right domain + verified email creates an account with no workspace or password.
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-alice", "email": "Alice@ACME.example", "email_verified": true, "name": "Alice Acme", "hd": "ACME.EXAMPLE"}
		})
		aliceTok := must(googleSrv.signIn(e, ctx, Actor{}, ""))(t)
		alice := must(e.SessionActor(ctx, aliceTok, ""))(t)
		acc := must(e.Me(ctx, alice))(t)
		if deref(acc.Email) != "alice@acme.example" || !acc.EmailVerified || acc.HasPassword || acc.IsAdmin || acc.Name != "Alice Acme" || !slices.Equal(acc.Providers, []string{"google"}) {
			t.Fatalf("new Google domain account = %+v", acc)
		}
		if ws := must(e.Workspaces(ctx, alice))(t); len(ws) != 0 {
			t.Fatalf("new Google domain account has %d workspaces, want 0", len(ws))
		}

		// Legacy Google issuer "accounts.google.com" is accepted too.
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-legacy", "email": "legacy@beta.example", "email_verified": true, "name": "Legacy", "hd": "beta.example"}
			googleSrv.say = func(c map[string]any) { c["iss"] = googleIssuerBare }
		})
		legacyTok := must(googleSrv.signIn(e, ctx, Actor{}, ""))(t)
		if legacyTok == "" {
			t.Fatal("legacy issuer accounts.google.com should be accepted")
		}
		googleSrv.set(func() { googleSrv.say = nil })

		// hd missing, another hd with matching email, padded hd, and unverified email are refused with not_linked.
		for name, claims := range map[string]map[string]any{
			"hd missing":          {"sub": "g-nohd", "email": "bob@acme.example", "email_verified": true, "name": "Bob"},
			"other hd same email": {"sub": "g-otherhd", "email": "carol@acme.example", "email_verified": true, "name": "Carol", "hd": "other.example"},
			"padded hd":           {"sub": "g-pad", "email": "dan@acme.example", "email_verified": true, "name": "Dan", "hd": " acme.example "},
			"unverified email":    {"sub": "g-unver", "email": "eve@acme.example", "email_verified": false, "name": "Eve", "hd": "acme.example"},
			"missing verified":    {"sub": "g-nover", "email": "frank@acme.example", "name": "Frank", "hd": "acme.example"},
		} {
			googleSrv.set(func() { googleSrv.claims = claims })
			e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, "")), "not_linked")
			if n := e.count(`SELECT COUNT(*) FROM identities WHERE subject = ?`, claims["sub"]); n != 0 {
				t.Fatalf("%s unexpectedly created an identity", name)
			}
		}

		// Invalid tokens are refused with oauth_failed (never trusting hd/email).
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-bad", "email": "bad@acme.example", "email_verified": true, "name": "Bad", "hd": "acme.example"}
		})
		for name, tc := range map[string]struct {
			say      func(c map[string]any)
			rawToken func(c map[string]any) string
			noID     bool
		}{
			"wrong signature": {rawToken: func(c map[string]any) string { return googleSrv.sign(strangerKey, "RS256", "google-1", c) }},
			"alg none":        {rawToken: func(c map[string]any) string { return googleSrv.sign(googleSrv.key, "none", "google-1", c) }},
			"alg HS256":       {rawToken: func(c map[string]any) string { return googleSrv.sign(googleSrv.key, "HS256", "google-1", c) }},
			"changed payload": {rawToken: func(c map[string]any) string {
				parts := strings.Split(googleSrv.sign(googleSrv.key, "RS256", "google-1", c), ".")
				c["hd"] = "beta.example"
				return parts[0] + "." + encoded([]byte(toJSON(c))) + "." + parts[2]
			}},
			"wrong audience":   {say: func(c map[string]any) { c["aud"] = "other-client" }},
			"missing audience": {say: func(c map[string]any) { delete(c, "aud") }},
			"wrong azp":        {say: func(c map[string]any) { c["aud"], c["azp"] = []string{"other", dbClientID}, "other" }},
			"wrong issuer":     {say: func(c map[string]any) { c["iss"] = "https://evil.example.com" }},
			"issuer slash":     {say: func(c map[string]any) { c["iss"] = googleIssuer + "/" }},
			"expired":          {say: func(c map[string]any) { c["exp"] = at.Add(-time.Minute).Unix() }},
			"missing exp":      {say: func(c map[string]any) { delete(c, "exp") }},
			"wrong nonce":      {say: func(c map[string]any) { c["nonce"] = "other-nonce" }},
			"missing nonce":    {say: func(c map[string]any) { delete(c, "nonce") }},
			"non-string hd":    {say: func(c map[string]any) { c["hd"] = 123 }},
			"missing id_token": {noID: true},
		} {
			googleSrv.set(func() { googleSrv.say, googleSrv.rawToken, googleSrv.noIDToken = tc.say, tc.rawToken, tc.noID })
			e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, "")), "oauth_failed")
			if n := e.count(`SELECT COUNT(*) FROM identities WHERE subject = 'g-bad'`); n != 0 {
				t.Fatalf("%s unexpectedly created an identity", name)
			}
		}
		googleSrv.set(func() { googleSrv.say, googleSrv.rawToken, googleSrv.noIDToken = nil, nil, false })

		// Existing unlinked account with the same address is never linked (returns not_linked, not exists).
		must(e.AddUser(ctx, "Existing", "existing@acme.example", password, false))(t)
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-existing", "email": "existing@acme.example", "email_verified": true, "name": "Existing", "hd": "acme.example"}
		})
		e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, "")), "not_linked")
		if n := e.count(`SELECT COUNT(*) FROM identities WHERE subject = 'g-existing'`); n != 0 {
			t.Fatal("existing account must not be linked by email")
		}

		// Invitations while google_domains is set.
		// 1. Unusable invitation (made-up, expired, or for another address) + matching hd + new address:
		//    creates an account without a workspace.
		_, wrongLink, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: "other@acme.example", Role: "member"})
		e.ok(err)
		expInv, expLink, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: "expired@acme.example", Role: "member"})
		e.ok(err)
		e.sql(`UPDATE invitations SET expires_at = ? WHERE id = ?`, store.Now()-1000, expInv.ID)
		for _, tc := range []struct {
			name, sub, email, invite string
		}{
			{"made-up", "g-inv-madeup", "madeup-new@acme.example", "not-a-real-token"},
			{"expired", "g-inv-expired", "expired@acme.example", e.token(expLink)},
			{"wrong email", "g-inv-wrong", "wrong-new@acme.example", e.token(wrongLink)},
		} {
			googleSrv.set(func() {
				googleSrv.claims = map[string]any{"sub": tc.sub, "email": tc.email, "email_verified": true, "name": tc.name, "hd": "acme.example"}
			})
			tok := must(googleSrv.signIn(e, ctx, Actor{}, tc.invite))(t)
			user := must(e.SessionActor(ctx, tok, ""))(t)
			if ws := must(e.Workspaces(ctx, user))(t); len(ws) != 0 {
				t.Fatalf("%s invite + matching hd gave new user %d workspaces, want 0", tc.name, len(ws))
			}
		}

		// 2. Unusable invitation + matching hd + existing unlinked address: returns not_linked, no identity.
		for _, tc := range []struct {
			name, sub, invite string
		}{
			{"made-up", "g-existing-madeup", "not-a-real-token"},
			{"expired", "g-existing-expired", e.token(expLink)},
			{"wrong email", "g-existing-wrong", e.token(wrongLink)},
		} {
			googleSrv.set(func() {
				googleSrv.claims = map[string]any{"sub": tc.sub, "email": "existing@acme.example", "email_verified": true, "name": "Existing", "hd": "acme.example"}
			})
			e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, tc.invite)), "not_linked")
			if n := e.count(`SELECT COUNT(*) FROM identities WHERE subject = ?`, tc.sub); n != 0 {
				t.Fatalf("%s invite + matching hd linked existing account", tc.name)
			}
		}

		// 3. Unusable invitation + another hd: preserves the invitation error, no identity.
		for _, tc := range []struct {
			name, sub, email, invite, want string
		}{
			{"made-up", "g-otherhd-madeup", "m@other.example", "not-a-real-token", "expired"},
			{"expired", "g-otherhd-expired", "expired@acme.example", e.token(expLink), "expired"},
			{"wrong email", "g-otherhd-wrong", "m@other.example", e.token(wrongLink), "wrong_email"},
		} {
			googleSrv.set(func() {
				googleSrv.claims = map[string]any{"sub": tc.sub, "email": tc.email, "email_verified": true, "name": tc.name, "hd": "other.example"}
			})
			e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, tc.invite)), tc.want)
			if n := e.count(`SELECT COUNT(*) FROM identities WHERE subject = ?`, tc.sub); n != 0 {
				t.Fatalf("%s invite + other hd created an identity", tc.name)
			}
		}

		// 4. Valid invitation + matching hd: new address joins its workspace; existing address keeps exists.
		_, validLink, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: "joined@acme.example", Role: "member"})
		e.ok(err)
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-inv-valid", "email": "joined@acme.example", "email_verified": true, "name": "Joined", "hd": "acme.example"}
		})
		joinedTok := must(googleSrv.signIn(e, ctx, Actor{}, e.token(validLink)))(t)
		joined := must(e.SessionActor(ctx, joinedTok, ""))(t)
		if ws := must(e.Workspaces(ctx, joined))(t); len(ws) != 1 || ws[0].ID != e.ws.ID {
			t.Fatalf("valid invite + matching hd workspaces = %+v, want [%s]", ws, e.ws.ID)
		}
		_, existingInvLink, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: "existing@acme.example", Role: "member"})
		e.ok(err)
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-existing-invited", "email": "existing@acme.example", "email_verified": true, "name": "Existing", "hd": "acme.example"}
		})
		e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, e.token(existingInvLink))), "exists")
		if n := e.count(`SELECT COUNT(*) FROM identities WHERE subject = 'g-existing-invited'`); n != 0 {
			t.Fatal("valid invite must not link an existing account")
		}

		// Disabled account stays out: unlinked returns not_linked, linked returns disabled.
		disabledUser := must(e.AddUser(ctx, "Disabled", "disabled@acme.example", password, false))(t)
		e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, store.Now(), disabledUser.ID)
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-disabled", "email": "disabled@acme.example", "email_verified": true, "name": "Disabled", "hd": "acme.example"}
		})
		e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, "")), "not_linked")
		e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, store.Now(), alice.UserID)
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-alice", "email": "alice@acme.example", "email_verified": true, "name": "Alice Acme", "hd": "acme.example"}
		})
		e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, "")), "disabled")

		// Env-configured Google wins as a whole, and google_domains remains editable.
		e.Cfg.Google = config.OAuthApp{ClientID: "env-google-id", ClientSecret: "env-google-secret"}
		googleSrv.clientID = "env-google-id"
		if got := must(e.AuthProviders(ctx, admin))(t)[0]; got.Source != "env" || !slices.Equal(got.AllowedDomains, wantDomains) {
			t.Fatalf("env google view = %+v", got)
		}
		must(e.SetSettings(ctx, admin, SettingsInput{GoogleDomains: ptr([]string{"env.example"})}))(t)
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "g-env", "email": "env@env.example", "email_verified": true, "name": "Env User", "hd": "env.example"}
		})
		if tok := must(googleSrv.signIn(e, ctx, Actor{}, ""))(t); tok == "" {
			t.Fatal("env-configured Google domain join failed")
		}

		// Removing DB-configured Google clears google_domains.
		e.Cfg.Google = config.OAuthApp{}
		e.ok(e.DeleteAuthProvider(ctx, admin, "google"))
		if n := e.count(`SELECT COUNT(*) FROM settings WHERE key = ?`, settingAuthGoogleDomains); n != 0 {
			t.Fatalf("DeleteAuthProvider(google) left %d domain setting rows", n)
		}
		for _, secret := range []string{dbClientSecret, "env-google-secret", "eyJ"} {
			if strings.Contains(logBuf.String(), secret) {
				t.Fatalf("log leaked %q:\n%s", secret, logBuf.String())
			}
		}
	})
}

func TestGoogleDomainTwice(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		admin := e.makeAdmin()
		tok := must(createSession(ctx, e.DB.Q(), admin.UserID, "", ""))(t)
		admin = must(e.SessionActor(ctx, tok, ""))(t)
		admin.IsAdmin = true
		e.Cfg.Google = config.OAuthApp{ClientID: "race-google-id", ClientSecret: "race-google-secret"}
		must(e.SetSettings(ctx, admin, SettingsInput{GoogleDomains: ptr([]string{"acme.example"})}))(t)

		who := oauthIdentity{Subject: "g-race", Email: "race@acme.example", EmailVerified: true, Name: "Race User", HostedDomain: "acme.example"}
		var ready, done sync.WaitGroup
		ready.Add(2)
		start := make(chan struct{})
		tokens := make([]string, 2)
		for i := range tokens {
			done.Go(func() {
				ready.Done()
				<-start
				var err error
				tokens[i], err = e.signInWith(ctx, googleProvider, "", who, "", "", "")
				if err != nil {
					t.Error(err)
				}
			})
		}
		ready.Wait()
		close(start)
		done.Wait()

		if tokens[0] == "" || tokens[1] == "" || tokens[0] == tokens[1] {
			t.Fatalf("tokens = %v, want two distinct non-empty session tokens", tokens)
		}
		a0 := must(e.SessionActor(ctx, tokens[0], ""))(t)
		a1 := must(e.SessionActor(ctx, tokens[1], ""))(t)
		if a0.UserID != a1.UserID {
			t.Fatalf("sessions belong to different users: %s vs %s", a0.UserID, a1.UserID)
		}
		if n := e.count(`SELECT COUNT(*) FROM users WHERE email = 'race@acme.example'`); n != 1 {
			t.Fatalf("users = %d, want 1", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM identities WHERE provider = 'google' AND subject = 'g-race'`); n != 1 {
			t.Fatalf("identities = %d, want 1", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM sessions WHERE user_id = ?`, a0.UserID); n != 2 {
			t.Fatalf("sessions = %d, want 2", n)
		}
	})
}

func TestGoogleKeysOutOfReach(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.Google = config.OAuthApp{ClientID: "id", ClientSecret: "secret"}
		googleSrv := newGoogleTestServer(t, e.clock, "id")
		googleSrv.jwksStatus = http.StatusServiceUnavailable
		googleSrv.claims = map[string]any{"sub": "g-1", "email": "a@example.com", "email_verified": true, "name": "A"}
		e.HTTP = &http.Client{Transport: googleSrv}
		e.refused(skip(googleSrv.signIn(e, ctx, Actor{}, "")), "oauth_unreachable")
	})
}

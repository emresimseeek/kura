package service

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

const testIssuer = "https://id.example.com/realms/team"

// signInServer is an OpenID Connect server without a network. It is an http.RoundTripper,
// so nothing of it listens anywhere.
type signInServer struct {
	t   *testing.T
	now func() time.Time

	mu   sync.Mutex
	down bool
	// fails has the paths that answer with this status, or not at all with 0.
	fails map[string]int
	calls []string
	// about is what discovery answers.
	about map[string]any
	keys  map[string]*ecdsa.PrivateKey
	// kid is the key that signs, and shown are those that the server tells about.
	kid   string
	shown []string
	codes map[string]visit
	// say changes the claims of the next tokens, and token replaces the whole token.
	say   func(claims map[string]any)
	token func(claims map[string]any) string
	// person is who signs in, and info what UserInfo says about them.
	person, info map[string]any
}

type visit struct{ nonce, challenge string }

func newSignInServer(t *testing.T, now func() time.Time) *signInServer {
	f := &signInServer{t: t, now: now, keys: map[string]*ecdsa.PrivateKey{}, codes: map[string]visit{}, about: map[string]any{
		"issuer": testIssuer, "authorization_endpoint": testIssuer + "/authorize", "token_endpoint": testIssuer + "/token",
		"jwks_uri": testIssuer + "/keys", "userinfo_endpoint": testIssuer + "/me", "id_token_signing_alg_values_supported": []string{"ES256", "HS256", "none"},
	}}
	f.newKey("first")
	return f
}

// newKey signs from now on. The one before is no longer shown.
func (f *signInServer) newKey(kid string) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys[kid], f.kid, f.shown = key, kid, []string{kid}
}

func (f *signInServer) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// asked counts the calls to a path since the last time.
func (f *signInServer) asked(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasSuffix(c, path) {
			n++
		}
	}
	f.calls = nil
	return n
}

func (f *signInServer) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.URL.Path)
	if f.down {
		return nil, errors.New("connection refused")
	}
	w := httptest.NewRecorder()
	if status, ok := f.fails[strings.TrimPrefix(r.URL.String(), testIssuer)]; !ok {
		f.serve(w, r)
	} else if status == 0 {
		return nil, errors.New("connection refused")
	} else {
		w.WriteHeader(status)
	}
	return w.Result(), nil
}

func (f *signInServer) serve(w http.ResponseWriter, r *http.Request) {
	answer := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch strings.TrimPrefix(r.URL.String(), testIssuer) {
	case "/.well-known/openid-configuration":
		answer(f.about)
	case "/keys":
		var keys []map[string]string
		for _, kid := range f.shown {
			point, err := f.keys[kid].PublicKey.Bytes()
			if err != nil {
				f.t.Error(err)
			}
			keys = append(keys, map[string]string{"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "kid": kid,
				"x": encoded(point[1:33]), "y": encoded(point[33:])})
		}
		answer(map[string]any{"keys": keys})
	case "/me":
		if r.Header.Get("Authorization") != "Bearer access-of-person" {
			f.t.Error("UserInfo was asked without the access token")
		}
		answer(f.info)
	case "/token":
		id, secret, inHeader := r.BasicAuth()
		if post, _ := f.about["token_endpoint_auth_methods_supported"].([]string); slices.Equal(post, []string{"client_secret_post"}) {
			if inHeader {
				f.t.Error("the secret was sent in the header")
			}
			id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
		}
		v, ok := f.codes[r.PostFormValue("code")]
		delete(f.codes, r.PostFormValue("code"))
		sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		if id != "kura" || secret != "made-up-secret" || !ok || encoded(sum[:]) != v.challenge ||
			r.PostFormValue("redirect_uri") != "http://kura.test/api/v1/auth/oauth/oidc/callback" {
			w.WriteHeader(http.StatusBadRequest)
			answer(map[string]string{"error": "invalid_grant", "error_description": "made-up-secret was not accepted"})
			return
		}
		claims := map[string]any{"iss": testIssuer, "aud": "kura", "nonce": v.nonce, "iat": f.now().Unix(), "exp": f.now().Add(5 * time.Minute).Unix()}
		maps.Copy(claims, f.person)
		if f.say != nil {
			f.say(claims)
		}
		token := f.sign("ES256", f.kid, claims)
		if f.token != nil {
			token = f.token(claims)
		}
		answer(map[string]any{"access_token": "access-of-person", "token_type": "Bearer", "id_token": token})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func encoded(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (f *signInServer) sign(alg, kid string, claims map[string]any) string {
	text := encoded([]byte(toJSON(map[string]string{"alg": alg, "kid": kid}))) + "." + encoded([]byte(toJSON(claims)))
	sum := sha256.Sum256([]byte(text))
	switch alg {
	case "none":
		return text + "."
	case "HS256":
		// The public key as a shared secret, which is an old trick.
		point, err := f.keys[f.kid].PublicKey.Bytes()
		if err != nil {
			f.t.Error(err)
		}
		mac := hmac.New(sha256.New, point)
		mac.Write([]byte(text))
		return text + "." + encoded(mac.Sum(nil))
	}
	r, s, err := ecdsa.Sign(rand.Reader, f.keys[kid], sum[:])
	if err != nil {
		f.t.Error(err)
	}
	return text + "." + encoded(append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...))
}

// visit is the person at the address that Kura sent them to. It returns what the
// server adds to the callback.
func (f *signInServer) visit(redirect string) (state, code string) {
	f.t.Helper()
	u, err := url.Parse(redirect)
	if err != nil {
		f.t.Fatal(err)
	}
	q := u.Query()
	if got := u.Scheme + "://" + u.Host + u.Path; got != testIssuer+"/authorize" || q.Get("scope") != "openid profile email" ||
		q.Get("response_type") != "code" || q.Get("client_id") != "kura" || q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" {
		f.t.Fatalf("the way to the server: %s", redirect)
	}
	code = store.NewID()
	f.set(func() { f.codes[code] = visit{q.Get("nonce"), q.Get("code_challenge")} })
	return q.Get("state"), code
}

// oidcEnv is env with such a server, a clock and what was logged.
type oidcEnv struct {
	*env
	server *signInServer
	at     time.Time
	log    *bytes.Buffer
}

func eachOIDC(t *testing.T, fn func(t *testing.T, e *oidcEnv)) {
	each(t, func(t *testing.T, base *env) {
		e := &oidcEnv{env: base, at: time.Now(), log: &bytes.Buffer{}}
		e.clock = func() time.Time { return e.at }
		e.server = newSignInServer(t, e.clock)
		e.HTTP = &http.Client{Transport: e.server}
		e.Log = slog.New(slog.NewTextHandler(e.log, nil))
		e.Cfg.OIDC = config.OIDC{OAuthApp: config.OAuthApp{ClientID: "kura", ClientSecret: "made-up-secret"}, Issuer: testIssuer, Name: "Team"}
		// Linking needs a real session.
		token := must(createSession(t.Context(), e.DB.Q(), e.owner.UserID, "", ""))(t)
		e.owner = must(e.SessionActor(t.Context(), token, ""))(t)
		fn(t, e)
		for _, secret := range []string{"made-up-secret", "access-of-person", "eyJ"} {
			if strings.Contains(e.log.String(), secret) {
				t.Errorf("the log has %q in it:\n%s", secret, e.log)
			}
		}
	})
}

func (e *oidcEnv) signIn(ctx context.Context, a Actor, invite string) (string, error) {
	redirect, cookie, err := e.StartOAuth(ctx, a, "oidc", invite)
	if err != nil {
		return "", err
	}
	state, code := e.server.visit(redirect)
	return e.FinishOAuth(ctx, a, "oidc", state, code, cookie, "")
}

func person(sub, email string, verified any) map[string]any {
	return map[string]any{"sub": sub, "email": email, "email_verified": verified, "name": "Person " + sub}
}

// Which account somebody gets, or none.
func TestOIDCAccounts(t *testing.T) {
	eachOIDC(t, func(t *testing.T, e *oidcEnv) {
		ctx := t.Context()
		none := Actor{}
		is := func(p map[string]any) { e.server.set(func() { e.server.person = p }) }
		join := func(on bool) {
			e.sql(`INSERT INTO settings (key, value) VALUES ('oidc_join', ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, toJSON(on))
		}
		must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)

		// Nobody is linked by an address, and the answer is the same without an account.
		is(person("tina", "tina@example.com", true))
		e.refused(skip(e.signIn(ctx, none, "")), "not_linked")
		is(person("nils", "nils@example.com", true))
		e.refused(skip(e.signIn(ctx, none, "")), "not_linked")
		join(true)
		is(person("tina", "Tina@example.com", true))
		e.refused(skip(e.signIn(ctx, none, "")), "not_linked")
		if n := e.count(`SELECT COUNT(*) FROM oidc_identities`); n != 0 {
			t.Fatalf("%d links were made", n)
		}

		// Whoever is new joins, but only with a verified address, and gets no workspace.
		is(person("nils", "nils@example.com", false))
		e.refused(skip(e.signIn(ctx, none, "")), "not_linked")
		is(person("nils", "nils@example.com", nil))
		e.refused(skip(e.signIn(ctx, none, "")), "not_linked")
		if n := strings.Count(e.log.String(), "KURA_OIDC_TRUST_EMAIL"); n != 1 {
			t.Errorf("the hint about addresses was logged %d times:\n%s", n, e.log)
		}
		is(person("nils", "Nils@example.com", "true"))
		nils := must(e.SessionActor(ctx, must(e.signIn(ctx, none, ""))(t), ""))(t)
		acc := must(e.Me(ctx, nils))(t)
		if deref(acc.Email) != "nils@example.com" || !acc.EmailVerified || acc.HasPassword || acc.IsAdmin || acc.Name != "Person nils" || !slices.Equal(acc.Providers, []string{"oidc"}) {
			t.Errorf("the new account: %+v", acc)
		}
		if ws := must(e.Workspaces(ctx, nils))(t); len(ws) != 0 {
			t.Errorf("the new account has %d workspaces", len(ws))
		}
		e.refused(e.UnlinkProvider(ctx, nils, "oidc"), "last_sign_in")

		// Who is linked comes in, also with another address, and nothing changes here.
		join(false)
		is(person("nils", "tina@example.com", true))
		again := must(e.SessionActor(ctx, must(e.signIn(ctx, none, ""))(t), ""))(t)
		if again.UserID != nils.UserID || deref(must(e.Me(ctx, again))(t).Email) != "nils@example.com" {
			t.Error("another account, or another address")
		}

		// An invitation is for its address only.
		_, link, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: "gina@example.com", Role: "member"})
		e.ok(err)
		is(person("otto", "otto@example.com", true))
		e.refused(skip(e.signIn(ctx, none, e.token(link))), "wrong_email")
		is(person("gina", "gina@example.com", false))
		e.refused(skip(e.signIn(ctx, none, e.token(link))), "not_linked")
		is(person("gina", "gina@example.com", true))
		gina := must(e.SessionActor(ctx, must(e.signIn(ctx, none, e.token(link)))(t), ""))(t)
		if ws := must(e.Workspaces(ctx, gina))(t); len(ws) != 1 {
			t.Errorf("an invitation led to %d workspaces", len(ws))
		}

		// Linking needs a session, and one owner.
		tina := must(e.login("tina@example.com", password, ""))(t)
		e.refused(skip(e.signIn(ctx, tina, "")), "already_linked")
		is(person("tina", "tina@example.com", false))
		if token := must(e.signIn(ctx, tina, ""))(t); token != "" {
			t.Error("linking opened a session")
		}
		must(e.signIn(ctx, none, ""))(t)

		// The links of another server fit nobody, and count as no way in.
		e.Cfg.OIDC.Issuer = "https://other.example.com"
		if acc := must(e.Me(ctx, tina))(t); len(acc.Providers) != 0 {
			t.Errorf("providers with another server: %v", acc.Providers)
		}
		e.ok(e.linkProvider(ctx, tina, "oidc", e.Cfg.OIDC.Issuer, oauthIdentity{Subject: "tina"}))
		if n := e.count(`SELECT COUNT(*) FROM oidc_identities WHERE user_id = ?`, tina.UserID); n != 1 {
			t.Errorf("%d links after a change of the server", n)
		}
		e.Cfg.OIDC.Issuer = testIssuer
		e.refused(skip(e.signIn(ctx, none, "")), "not_linked")

		// Whoever proves an address for the first time ends every other way in.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error { return dropOtherAccess(ctx, q, tina.UserID) }))
		if n := e.count(`SELECT COUNT(*) FROM oidc_identities WHERE user_id = ?`, tina.UserID); n != 0 {
			t.Error("a link to the server was forgotten")
		}

		// Switched off is as if it was not there, but the links stay.
		e.sql(`INSERT INTO settings (key, value) VALUES ('oidc', 'false')`)
		e.refused(skip(e.signIn(ctx, none, "")), "not_found")
		e.sql(`UPDATE settings SET value = 'true' WHERE key = 'oidc'`)
		is(person("gina", "", nil))
		must(e.signIn(ctx, none, ""))(t)
	})
}

// The same person can come twice at once. Whoever is second finds the account.
func TestOIDCTwice(t *testing.T) {
	eachOIDC(t, func(t *testing.T, e *oidcEnv) {
		ctx := t.Context()
		e.sql(`INSERT INTO settings (key, value) VALUES ('oidc_join', 'true')`)
		who := oauthIdentity{Subject: "nils", Email: "nils@example.com", EmailVerified: true, Name: "Nils"}
		var all sync.WaitGroup
		tokens := make([]string, 4)
		for i := range tokens {
			all.Go(func() {
				var err error
				if tokens[i], err = e.signInWith(ctx, "oidc", e.Cfg.OIDC.Issuer, who, "", "", ""); err != nil {
					t.Error(err)
				}
			})
		}
		all.Wait()
		if n := e.count(`SELECT COUNT(*) FROM users WHERE email = 'nils@example.com'`); n != 1 || slices.Contains(tokens, "") {
			t.Errorf("%d accounts, sessions %v", n, tokens)
		}
	})
}

// Everybody in this test is linked, so a check that is missing opens a session.
func TestOIDCToken(t *testing.T) {
	eachOIDC(t, func(t *testing.T, e *oidcEnv) {
		ctx := t.Context()
		e.server.person = person("olga", "olga-owner@example.com", true)
		must(e.signIn(ctx, e.owner, ""))(t)
		stranger, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		e.ok(err)
		e.server.keys["stranger"] = stranger
		for name, tc := range map[string]struct {
			say   func(c map[string]any)
			token func(c map[string]any) string
			ok    bool
		}{
			"as it should be":        {ok: true},
			"several clients":        {say: func(c map[string]any) { c["aud"], c["azp"] = []string{"other", "kura"}, "kura" }, ok: true},
			"nonce of another":       {say: func(c map[string]any) { c["nonce"] = "other" }},
			"no nonce":               {say: func(c map[string]any) { delete(c, "nonce") }},
			"another party":          {say: func(c map[string]any) { c["aud"], c["azp"] = []string{"other", "kura"}, "other" }},
			"another audience":       {say: func(c map[string]any) { c["aud"] = "other" }},
			"no audience":            {say: func(c map[string]any) { delete(c, "aud") }},
			"another issuer":         {say: func(c map[string]any) { c["iss"] = "https://id.example.com/realms/other" }},
			"issuer with a slash":    {say: func(c map[string]any) { c["iss"] = testIssuer + "/" }},
			"expired":                {say: func(c map[string]any) { c["exp"] = e.at.Add(-time.Minute).Unix() }},
			"no end":                 {say: func(c map[string]any) { delete(c, "exp") }},
			"nobody":                 {say: func(c map[string]any) { delete(c, "sub") }},
			"no token":               {token: func(map[string]any) string { return "" }},
			"not signed":             {token: func(c map[string]any) string { return e.server.sign("none", "first", c) }},
			"signed with the public": {token: func(c map[string]any) string { return e.server.sign("HS256", "first", c) }},
			"key of a stranger":      {token: func(c map[string]any) string { return e.server.sign("ES256", "stranger", c) }},
			"changed afterwards": {token: func(c map[string]any) string {
				parts := strings.Split(e.server.sign("ES256", "first", c), ".")
				c["sub"] = "somebody"
				return parts[0] + "." + encoded([]byte(toJSON(c))) + "." + parts[2]
			}},
		} {
			e.server.set(func() { e.server.say, e.server.token = tc.say, tc.token })
			token, err := e.signIn(ctx, Actor{}, "")
			if tc.ok && (err != nil || token == "") || !tc.ok && (codeOf(err) != "oauth_failed" || token != "") {
				t.Errorf("%s: token %t, %v", name, token != "", err)
			}
		}
		e.server.set(func() { e.server.say, e.server.token = nil, nil })

		// The end of a token goes by the clock of this server, whatever day it really is.
		today := e.at
		for _, days := range []int{-2, 2} {
			e.at = today.AddDate(0, 0, days)
			e.server.set(func() { e.server.say = func(c map[string]any) { c["exp"] = e.at.Add(time.Minute).Unix() } })
			must(e.signIn(ctx, Actor{}, ""))(t)
			e.server.set(func() { e.server.say = func(c map[string]any) { c["exp"] = e.at.Add(-time.Minute).Unix() } })
			e.refused(skip(e.signIn(ctx, Actor{}, "")), "oauth_failed")
		}
		e.at = today
		e.server.set(func() { e.server.say = nil })

		// A code, a state and a cookie belong together, for ten minutes.
		redirect, cookie, err := e.StartOAuth(ctx, Actor{}, "oidc", "")
		e.ok(err)
		state, code := e.server.visit(redirect)
		_, err = e.FinishOAuth(ctx, Actor{}, "oidc", "forged", code, cookie, "")
		e.refused(err, "oauth_expired")
		_, err = e.FinishOAuth(ctx, Actor{}, "google", state, code, cookie, "")
		e.refused(err, "oauth_expired")
		_, err = e.FinishOAuth(ctx, Actor{}, "oidc", state, "", cookie, "") // Cancelled there.
		e.refused(err, "oauth_expired")
		e.at = e.at.Add(10*time.Minute + time.Millisecond)
		_, err = e.FinishOAuth(ctx, Actor{}, "oidc", state, code, cookie, "")
		e.refused(err, "oauth_expired")
		// The code of one sign-in does not work in another one.
		redirect, cookie, err = e.StartOAuth(ctx, Actor{}, "oidc", "")
		e.ok(err)
		state, _ = e.server.visit(redirect)
		_, err = e.FinishOAuth(ctx, Actor{}, "oidc", state, code, cookie, "")
		e.refused(err, "oauth_failed")

		// New keys are fetched when they are needed, and the old ones no more.
		e.server.asked("/keys")
		e.server.newKey("second")
		must(e.signIn(ctx, Actor{}, ""))(t)
		if n := e.server.asked("/keys"); n != 1 {
			t.Errorf("keys were asked for %d times after a change", n)
		}
		must(e.signIn(ctx, Actor{}, ""))(t)
		if n := e.server.asked("/keys"); n != 0 {
			t.Errorf("keys were asked for %d times without a change", n)
		}
		e.server.set(func() { e.server.token = func(c map[string]any) string { return e.server.sign("ES256", "first", c) } })
		e.refused(skip(e.signIn(ctx, Actor{}, "")), "oauth_failed")
	})
}

func TestOIDCUserInfo(t *testing.T) {
	eachOIDC(t, func(t *testing.T, e *oidcEnv) {
		ctx := t.Context()
		e.sql(`INSERT INTO settings (key, value) VALUES ('oidc_join', 'true')`)
		e.server.person = map[string]any{"sub": "nils", "email_verified": true}
		for name, info := range map[string]map[string]any{
			"somebody else": person("otto", "nils@example.com", true),
			"not verified":  {"sub": "nils", "email": "nils@example.com"}, // The yes of the token was for no address.
			"no address":    {"sub": "nils"},
			"broken":        {"sub": "nils", "email": 1},
		} {
			e.server.set(func() { e.server.info = info })
			if _, err := e.signIn(ctx, Actor{}, ""); codeOf(err) != "not_linked" {
				t.Errorf("%s: %v", name, err)
			}
		}
		e.server.set(func() { e.server.info = map[string]any{"sub": "nils", "email": "nils@example.com"} })
		e.Cfg.OIDC.TrustEmail = true
		must(e.signIn(ctx, Actor{}, ""))(t)
		if n := e.count(`SELECT COUNT(*) FROM users WHERE email = 'nils@example.com' AND email_verified_at IS NOT NULL`); n != 1 {
			t.Errorf("%d accounts with the address that is trusted", n)
		}
		// Who is linked does not need an address.
		e.server.set(func() { e.server.info = person("otto", "nils@example.com", true) })
		must(e.signIn(ctx, Actor{}, ""))(t)
	})
}

func TestOIDCDiscovery(t *testing.T) {
	eachOIDC(t, func(t *testing.T, e *oidcEnv) {
		ctx := t.Context()
		const about = "/.well-known/openid-configuration"
		e.server.person = person("olga", "olga-owner@example.com", true)
		start := func() error { _, _, err := e.StartOAuth(ctx, Actor{}, "oidc", ""); return err }
		say := func(key string, value any) { e.server.set(func() { e.server.about[key] = value }) }

		e.server.down = true
		e.refused(start(), "oauth_unreachable")
		e.server.down = false
		// It is not asked again at once, but soon.
		e.server.asked(about)
		e.refused(start(), "oauth_unreachable")
		if n := e.server.asked(about); n != 0 {
			t.Errorf("asked %d times right after a failure", n)
		}
		later := func() { e.at = e.at.Add(firstPause) }
		later()

		// What the server names has to be as safe as the server itself.
		for _, key := range []string{"authorization_endpoint", "token_endpoint", "jwks_uri", "userinfo_endpoint"} {
			right := e.server.about[key]
			say(key, "http://id.example.com/x")
			e.refused(start(), "oauth_unreachable")
			say(key, right)
			later()
		}
		say("issuer", testIssuer+"/")
		e.refused(start(), "oauth_unreachable")
		if !strings.Contains(e.log.String(), "kura_oidc_issuer="+testIssuer+" server="+testIssuer+"/\n") {
			t.Errorf("the log does not show both spellings:\n%s", e.log)
		}
		say("issuer", testIssuer)
		later()
		must(e.signIn(ctx, e.owner, ""))(t)

		// It is asked again after an hour, and the old answer helps while it is silent.
		e.server.asked(about)
		e.at = e.at.Add(59 * time.Minute)
		e.ok(start())
		if n := e.server.asked(about); n != 0 {
			t.Errorf("asked %d times within the hour", n)
		}
		e.at = e.at.Add(time.Minute)
		e.server.set(func() { e.server.down = true })
		e.ok(start())
		e.ok(start())
		if n := e.server.asked(about); n != 1 {
			t.Errorf("a silent server was asked %d times", n)
		}
		e.refused(skip(e.signIn(ctx, Actor{}, "")), "oauth_unreachable")
		e.server.set(func() { e.server.down = false })
		e.at = e.at.Add(time.Minute)
		e.server.asked("/token")
		say("token_endpoint_auth_methods_supported", []string{"client_secret_post"})
		must(e.signIn(ctx, Actor{}, ""))(t)
		if n := e.server.asked("/token"); n != 1 {
			t.Errorf("the code was sent %d times", n)
		}
	})
}

// While the server is silent, everybody shares one question to it. The clock is that of
// synctest, so nobody really waits.
func TestOIDCSilentServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const about = "/.well-known/openid-configuration"
		server := newSignInServer(t, time.Now)
		var silent atomic.Bool
		s := &Service{clock: time.Now, Log: slog.New(slog.DiscardHandler), HTTP: &http.Client{Timeout: 15 * time.Second,
			Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				res, err := server.RoundTrip(r)
				if silent.Load() {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return res, err
			})}}
		s.Cfg.OIDC = config.OIDC{OAuthApp: config.OAuthApp{ClientID: "kura", ClientSecret: "made-up-secret"}, Issuer: testIssuer, Name: "Team"}
		cfg := resolvedOIDC{OIDC: s.Cfg.OIDC, source: sourceEnv, configured: true}
		// click lets many people come while the server is asked. The first leaves again.
		click := func() (first error, others []error) {
			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			gone, results := make(chan error, 1), make(chan error, 20)
			go func() { _, err := s.oidcServer(ctx, cfg); gone <- err }()
			synctest.Wait()
			for range cap(results) {
				go func() { _, err := s.oidcServer(t.Context(), cfg); results <- err }()
			}
			synctest.Wait()
			leave()
			first = <-gone
			for range cap(results) {
				others = append(others, <-results)
			}
			return first, others
		}

		silent.Store(true)
		first, others := click()
		if !errors.Is(first, context.Canceled) {
			t.Errorf("who left got %v", first)
		}
		for _, err := range others {
			if codeOf(err) != "oauth_unreachable" {
				t.Errorf("who waited got %v", err)
			}
		}
		if _, err := s.oidcServer(t.Context(), cfg); codeOf(err) != "oauth_unreachable" {
			t.Errorf("right after the failure: %v", err)
		}
		if n := server.asked(about); n != 1 {
			t.Errorf("a silent server was asked %d times", n)
		}

		// It is back, and what it said helps through the next silence.
		time.Sleep(firstPause)
		silent.Store(false)
		known := must(s.oidcServer(t.Context(), cfg))(t)
		time.Sleep(discoveryLifetime)
		silent.Store(true)
		server.asked(about)
		_, others = click()
		if err := errors.Join(others...); err != nil {
			t.Errorf("with an old answer: %v", err)
		}
		if again := must(s.oidcServer(t.Context(), cfg))(t); again != known {
			t.Error("the old answer was forgotten")
		}
		if n := server.asked(about); n != 1 {
			t.Errorf("a silent server was asked %d times in place of its old answer", n)
		}
	})
}

// Without the keys of the server nobody can tell whether a token is good. That is not
// the fault of who signs in.
func TestOIDCKeysOutOfReach(t *testing.T) {
	eachOIDC(t, func(t *testing.T, e *oidcEnv) {
		ctx := t.Context()
		e.server.person = person("olga", "olga-owner@example.com", true)
		for status, problem := range map[int]string{0: "no answer", 503: "it answered 503"} {
			e.server.set(func() { e.server.fails = map[string]int{"/keys": status} })
			e.refused(skip(e.signIn(ctx, e.owner, "")), "oauth_unreachable")
			if !strings.Contains(e.log.String(), `step=keys problem="`+problem+`"`) {
				t.Errorf("the log does not say %q:\n%s", problem, e.log)
			}
			// The library may hand a question that just failed to the next one who asks. After
			// this time the server is read anew, and the next sign-in asks for itself.
			e.at = e.at.Add(discoveryLifetime)
		}
		e.server.set(func() { e.server.fails = nil })
		must(e.signIn(ctx, e.owner, ""))(t)
		// Keys that are known already are enough.
		e.server.set(func() { e.server.fails = map[string]int{"/keys": 0} })
		must(e.signIn(ctx, Actor{}, ""))(t)
	})
}

// A redirect must not carry the secret away, nor lead to an unsafe address.
func TestOIDCRedirects(t *testing.T) {
	var asked []string
	s := &Service{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.Method+" "+r.URL.String())
		w := httptest.NewRecorder()
		http.Redirect(w, r, r.URL.Query().Get("to"), http.StatusTemporaryRedirect)
		return w.Result(), nil
	})}}
	for _, tc := range []struct {
		method, to string
		calls      int
	}{{"POST", "https://id.example.com/two", 1}, {"GET", "http://id.example.com/two", 1}, {"GET", "https://id.example.com/two", 2}} {
		asked = nil
		req, err := http.NewRequest(tc.method, "https://id.example.com/one?to="+url.QueryEscape(tc.to), strings.NewReader("client_secret=x"))
		if err != nil {
			t.Fatal(err)
		}
		if res, err := s.oidcHTTP(true).Do(req); err == nil {
			res.Body.Close()
		}
		if len(asked) < tc.calls || tc.calls == 1 && len(asked) != 1 {
			t.Errorf("%s to %s: %v", tc.method, tc.to, asked)
		}
	}
	// Screen-configured issuers also refuse redirects to private or local addresses.
	for _, to := range []string{"https://127.0.0.1/two", "http://localhost/two", "https://10.0.0.1/two"} {
		asked = nil
		req, err := http.NewRequest(http.MethodGet, "https://id.example.com/one?to="+url.QueryEscape(to), nil)
		if err != nil {
			t.Fatal(err)
		}
		if res, err := s.oidcHTTP(false).Do(req); err == nil {
			res.Body.Close()
		}
		if len(asked) != 1 {
			t.Errorf("screen redirect to %s: %v", to, asked)
		}
	}
}

// Whoever ends the sessions of somebody else in their account, for example with a new
// password, must not find an account linked that was on its way at that moment.
func TestOIDCLinkAfterTheSession(t *testing.T) {
	eachOIDC(t, func(t *testing.T, e *oidcEnv) {
		ctx := t.Context()
		must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		tina := must(e.login("tina@example.com", password, ""))(t)
		e.server.person = person("stranger", "stranger@example.com", true)
		redirect, cookie, err := e.StartOAuth(ctx, tina, "oidc", "")
		e.ok(err)
		state, code := e.server.visit(redirect)
		// The server is still being asked when the password changes.
		e.server.token = func(c map[string]any) string {
			e.ok(e.SetPasswordByEmail(ctx, "tina@example.com", "another long password"))
			return e.server.sign("ES256", "first", c)
		}
		_, err = e.FinishOAuth(ctx, tina, "oidc", state, code, cookie, "")
		e.refused(err, "unauthenticated")
		if n := e.count(`SELECT COUNT(*) FROM oidc_identities`); n != 0 {
			t.Error("the account of a stranger was linked")
		}
	})
}

// A sign-in that waits for the account looks again whether it is still linked.
func TestSignInWaitsForUnlink(t *testing.T) {
	eachOIDC(t, func(t *testing.T, e *oidcEnv) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		who := oauthIdentity{Subject: "olga"}
		for _, provider := range []string{"oidc", "google"} {
			issuer := ""
			if provider == "oidc" {
				issuer = e.Cfg.OIDC.Issuer
			}
			e.ok(e.linkProvider(ctx, e.owner, provider, issuer, who))
			result := make(chan error, 1)
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				if err := q.Lock(ctx, "users", e.owner.UserID); err != nil {
					return err
				}
				go func() { _, err := e.signInWith(ctx, provider, issuer, who, "", "", ""); result <- err }()
				if err := e.someoneWaits(ctx, result); err != nil {
					return err
				}
				return dropLinks(ctx, q, e.owner.UserID)
			}))
			e.refused(<-result, "not_linked")
		}
	})
}

func TestOIDCLookalikeAddress(t *testing.T) {
	eachOIDC(t, func(t *testing.T, e *oidcEnv) {
		ctx := t.Context()
		for real, lookalike := range lookalikes {
			_, link, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: real, Role: "member"})
			e.ok(err)
			e.server.person = person(lookalike, lookalike, true)
			if _, err := e.signIn(ctx, Actor{}, e.token(link)); err == nil {
				t.Errorf("%+q took the invitation to %s", lookalike, real)
			}
			e.server.person = person(real, strings.ToUpper(real), true)
			must(e.signIn(ctx, Actor{}, e.token(link)))(t)
		}
	})
}

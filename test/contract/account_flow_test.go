package contract

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func (c *client) login(t *testing.T, email, pass, code string) *response {
	t.Helper()
	body := obj{"email": email, "password": pass}
	if code != "" {
		body["code"] = code
	}
	return c.send(t, "POST", "/auth/login", body)
}

// again signs the same person in on another browser.
func (c *client) again(t *testing.T) *client {
	t.Helper()
	other := c.srv.client(c.name + " again")
	other.id, other.email = c.id, c.email
	other.login(t, c.email, password, "").want(t, 200).decode(t, "Account")
	return other
}

func (c *client) signedIn(t *testing.T) bool {
	t.Helper()
	r := c.send(t, "GET", "/me", nil)
	if r.status == 200 {
		return true
	}
	r.refused(t, 401, "unauthenticated")
	return false
}

func TestSetup(t *testing.T) {
	t.Parallel()
	s := ownServer(t, nil)
	c := s.client("first person")
	const shape = instance
	before := c.object(t, "GET", "/instance", nil, shape)
	same(t, "needs_setup before setup", before["needs_setup"], true)
	same(t, "providers without configuration", before["providers"], []string{})
	same(t, "email without configuration", before["email"], false)

	body := obj{"name": "Ada Example", "email": "ada@example.com", "password": password, "workspace": "First", "locale": "tr"}
	for _, missing := range []string{"name", "email", "password", "workspace"} {
		c.send(t, "POST", "/setup", with(body, obj{missing: ""})).refused(t, 422, "invalid")
	}
	r := c.send(t, "POST", "/setup", body).want(t, 200)
	account, _ := r.decode(t, "Account").(obj)
	for field, want := range map[string]any{"kind": "human", "is_admin": true, "has_password": true, "two_factor": false,
		"locale": "tr", "email": "ada@example.com", "providers": []string{}} {
		same(t, "Account."+field, account[field], want)
	}
	i := slices.IndexFunc((&http.Response{Header: r.header}).Cookies(), func(k *http.Cookie) bool { return k.Name == sessionCookie })
	if i < 0 {
		t.Fatal("setup sets no session cookie")
	}
	if k := (&http.Response{Header: r.header}).Cookies()[i]; !k.HttpOnly || k.SameSite != http.SameSiteLaxMode || k.Path != "/" {
		t.Errorf("session cookie: want HttpOnly, SameSite=Lax and Path=/, got %s", strings.ReplaceAll(k.Raw, k.Value, "..."))
	}

	same(t, "needs_setup after setup", c.object(t, "GET", "/instance", nil, shape)["needs_setup"], false)
	s.client("second person").send(t, "POST", "/setup", with(body, obj{"email": "eve@example.com"})).refused(t, 409, "already_set_up")

	list := c.list(t, "/workspaces", "Workspace[]")
	same(t, "workspaces after setup", pluck(list, "name"), []string{"First"})
	same(t, "roles after setup", pluck(list, "role"), []string{"owner"})
	templates := c.list(t, "/workspaces/"+str(list[0], "id")+"/templates", "Template[]")
	sameSet(t, "templates of a new workspace", pluck(templates, "name"), []string{"Spec", "Decision", "Runbook", "Meeting notes"})

	// The only administrator stays one.
	c.send(t, "PATCH", "/admin/users/"+str(account, "id"), obj{"disabled": true}).refused(t, 409, "last_admin")

	// Sign-up is off after the first account.
	same(t, "registration", c.object(t, "GET", "/instance", nil, shape)["registration"], "closed")
	s.client("stranger").send(t, "POST", "/auth/register",
		obj{"name": "Eve", "email": "eve@example.com", "password": password}).refused(t, 403, "registration_closed")
}

func TestLoginAndLogout(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	person := w.register(t, w.ws, "person", "member")
	c := w.srv.client("login")
	c.login(t, person.email, "wrong "+password, "").refused(t, 401, "bad_credentials")
	c.login(t, w.newEmail(), password, "").refused(t, 401, "bad_credentials")
	if c.cookie != nil {
		t.Error("a refused login set a session cookie")
	}
	account, _ := c.login(t, person.email, password, "").want(t, 200).decode(t, "Account").(obj)
	same(t, "account that signed in", str(account, "id"), person.id)
	if c.cookie == nil || !c.signedIn(t) {
		t.Fatal("not signed in after login")
	}

	old := *c
	c.send(t, "POST", "/auth/logout", nil).want(t, 204)
	if old.signedIn(t) {
		t.Error("the session still works after logout")
	}
	if !person.signedIn(t) {
		t.Error("logout ended another session of the same person")
	}

	w.admin.must(t, "PATCH", "/admin/users/"+person.id, obj{"disabled": true})
	if person.signedIn(t) {
		t.Error("the session of a disabled account still works")
	}
	c.login(t, person.email, password, "").refused(t, 401, "bad_credentials")
}

func TestRegister(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	registration := func(value string) {
		out := w.admin.object(t, "PATCH", "/admin/settings", obj{"registration": value}, settings)
		same(t, "registration", out["registration"], value)
	}
	body := func() obj { return obj{"name": "Example person", "email": w.newEmail(), "password": password} }
	registration("closed")
	w.srv.client("stranger").send(t, "POST", "/auth/register", body()).refused(t, 403, "registration_closed")

	registration("open")
	defer registration("closed")
	same(t, "registration in /instance",
		w.callers[signedOut].object(t, "GET", "/instance", nil, answerOf("GET /instance"))["registration"], "open")
	in := body()
	c := w.srv.client("new person")
	account := c.object(t, "POST", "/auth/register", in, "Account")
	same(t, "is_admin of a new person", account["is_admin"], false)
	if !c.signedIn(t) {
		t.Error("not signed in after registering")
	}
	same(t, "workspaces of a new person", c.list(t, "/workspaces", "Workspace[]"), []obj(nil))
	w.srv.client("twin").send(t, "POST", "/auth/register", in).refused(t, 409, "exists")
	for name, bad := range map[string]obj{"no name": {"name": ""}, "no email": {"email": "nobody"}, "short password": {"password": "a"}} {
		t.Run(name, func(t *testing.T) {
			w.srv.client("stranger").send(t, "POST", "/auth/register", with(body(), bad)).refused(t, 422, "invalid")
		})
	}
}

func TestInvitationAccept(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	guest := w.register(t, w.ws2, "guest", "member")
	token := w.invite(t, w.ws, guest.email, "viewer")
	info := w.callers[signedOut].object(t, "GET", "/invitations/"+token, nil, answerOf("GET /invitations/{token}"))
	delete(info, "expires_at")
	same(t, "invitation", info, obj{"workspace_name": "Example", "email": guest.email, "role": "viewer", "has_account": true, "invited_by_name": "Ada Example"})
	fresh := w.newEmail()
	info = w.callers[signedOut].object(t, "GET", "/invitations/"+w.invite(t, w.ws, fresh, "member"), nil, "object")
	same(t, "has_account for an unknown address", info["has_account"], false)

	guest.send(t, "GET", "/workspaces/"+w.ws+"/members", nil).refused(t, 404, "not_found")
	out := guest.object(t, "POST", "/invitations/"+token+"/accept", nil, "Workspace")
	same(t, "accepted workspace", []string{str(out, "id"), str(out, "role")}, []string{w.ws, "viewer"})
	guest.list(t, "/workspaces/"+w.ws+"/members", "Member[]")

	gone := w.admin.object(t, "POST", "/workspaces/"+w.ws+"/invitations", obj{"email": w.newEmail(), "role": "member"}, "Invitation & {url}")
	w.admin.send(t, "DELETE", "/invitations/"+str(gone, "id"), nil).want(t, 204)
	w.callers[signedOut].send(t, "GET", "/invitations/"+tokenIn(str(gone, "url")), nil).refused(t, 410, "expired")
}

func TestProfile(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.register(t, w.ws, "person", "member")
	out := c.object(t, "PATCH", "/me", obj{"name": "New Name"}, "Account")
	same(t, "name", out["name"], "New Name")
	same(t, "email after changing the name", out["email"], c.email)
	same(t, "locale", c.object(t, "PATCH", "/me", obj{"locale": "tr"}, "Account")["locale"], "tr")
	c.send(t, "PATCH", "/me", obj{"name": ""}).refused(t, 422, "invalid")
	c.send(t, "PATCH", "/me", obj{"email": w.admin.email, "password": password}).refused(t, 409, "exists")

	email := w.newEmail()
	same(t, "email", c.object(t, "PATCH", "/me", obj{"email": email, "password": password}, "Account")["email"], email)
	w.srv.client("login").login(t, email, password, "").want(t, 200)

	out, _ = c.send(t, "POST", "/me/avatar", pngFile(t)).want(t, 200).decode(t, "Account").(obj)
	avatar := str(out, "avatar_file_id")
	if avatar == "" {
		t.Fatal("no avatar_file_id after uploading an avatar")
	}
	r := c.send(t, "GET", "/files/"+avatar, nil).want(t, 200)
	if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "image/") {
		t.Errorf("avatar: want an image type, got %q", ct)
	}
	same(t, "cleared avatar", c.object(t, "PATCH", "/me", obj{"avatar_file_id": ""}, "Account")["avatar_file_id"], nil)
	c.send(t, "POST", "/me/avatar", textFile("not an image")).refused(t, 422, "invalid")
}

func TestChangePassword(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.register(t, w.ws, "person", "member")
	const next = "another made-up passphrase"
	c.send(t, "POST", "/me/password", obj{"current": "wrong", "next": next}).refused(t, 403, "bad_password")
	c.send(t, "POST", "/me/password", obj{"current": password, "next": "a"}).refused(t, 422, "invalid")
	c.send(t, "POST", "/me/password", obj{"current": password, "next": next}).want(t, 204)
	other := w.srv.client("login")
	other.login(t, c.email, password, "").refused(t, 401, "bad_credentials")
	other.login(t, c.email, next, "").want(t, 200)
}

func TestSessions(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	first := w.register(t, w.ws, "person", "member")
	second, third := first.again(t), first.again(t)
	currentID := func(c *client) string {
		id := ""
		for _, s := range c.list(t, "/me/sessions", "Session[]") {
			if s["current"] == true {
				if id != "" {
					t.Error("more than one session is current")
				}
				id = str(s, "id")
			}
		}
		if id == "" {
			t.Fatal("no session is current")
		}
		return id
	}
	same(t, "number of sessions", len(first.list(t, "/me/sessions", "Session[]")), 3)
	id := currentID(second)
	w.callers[member].send(t, "DELETE", "/me/sessions/"+id, nil).refused(t, 404, "not_found")
	first.send(t, "DELETE", "/me/sessions/"+id, nil).want(t, 204)
	if second.signedIn(t) || !third.signedIn(t) {
		t.Error("ending one session must end that one only")
	}
	first.send(t, "DELETE", "/me/sessions", nil).want(t, 204)
	if third.signedIn(t) {
		t.Error("another session still works after ending all")
	}
	if !first.signedIn(t) {
		t.Error("ending the other sessions ended this one too")
	}
}

func TestTwoFactor(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.register(t, w.ws, "person", "member")
	c.send(t, "POST", "/me/two-factor", obj{"password": "wrong"}).refused(t, 403, "bad_password")
	out := c.object(t, "POST", "/me/two-factor", obj{"password": password}, answerOf("POST /me/two-factor"))
	secret := str(out, "secret")
	if uri, err := url.Parse(str(out, "uri")); err != nil || uri.Scheme != "otpauth" || uri.Host != "totp" || uri.Query().Get("secret") != secret {
		t.Errorf("uri: want otpauth://totp/...?secret=<the secret>, got scheme %q and host %q", uri.Scheme, uri.Host)
	}
	same(t, "two_factor before confirming", c.object(t, "GET", "/me", nil, "Account")["two_factor"], false)
	c.send(t, "POST", "/me/two-factor/confirm", obj{"code": "abcdef"}).refused(t, 401, "bad_code")
	code, err := totp(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	out = c.object(t, "POST", "/me/two-factor/confirm", obj{"code": code}, answerOf("POST /me/two-factor/confirm"))
	recovery := texts(out["recovery_codes"])
	if len(recovery) < 2 {
		t.Fatalf("want several recovery codes, got %d", len(recovery))
	}
	same(t, "two_factor after confirming", c.object(t, "GET", "/me", nil, "Account")["two_factor"], true)

	other := w.srv.client("login")
	other.login(t, c.email, password, "").refused(t, 401, "two_factor_required")
	other.login(t, c.email, password, "abcdef").refused(t, 401, "bad_code")
	other.login(t, c.email, password, recovery[0]).want(t, 200)

	c.send(t, "POST", "/me/two-factor/disable", obj{"password": password}).want(t, 204)
	w.srv.client("login").login(t, c.email, password, "").want(t, 200)
}

func TestAdminResetPassword(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.register(t, w.ws, "person", "member")
	out := w.admin.object(t, "POST", "/admin/users/"+c.id+"/reset-password", nil, "{url}")
	const next = "another made-up passphrase"
	nobody := w.srv.client("nobody")
	nobody.send(t, "POST", "/auth/reset-password", obj{"token": "made-up", "password": next}).refused(t, 410, "expired")
	body := obj{"token": tokenIn(str(out, "url")), "password": next}
	nobody.send(t, "POST", "/auth/reset-password", body).want(t, 204)
	nobody.send(t, "POST", "/auth/reset-password", body).refused(t, 410, "expired")
	w.srv.client("login").login(t, c.email, password, "").refused(t, 401, "bad_credentials")
	w.srv.client("login").login(t, c.email, next, "").want(t, 200)
}

// TestForgottenPassword runs a server with a mail server of its own.
func TestForgottenPassword(t *testing.T) {
	t.Parallel()
	box := newMailbox(t)
	s := ownServer(t, map[string]string{"KURA_SMTP_URL": "smtp://" + box.addr, "KURA_SMTP_FROM": "kura@example.com"})
	c := s.client("first person")
	c.setup(t, "ada@example.com")
	same(t, "email in /instance", c.object(t, "GET", "/instance", nil, answerOf("GET /instance"))["email"], true)
	c.send(t, "POST", "/admin/test-email", nil).want(t, 204)

	nobody := s.client("nobody")
	nobody.send(t, "POST", "/auth/forgot-password", obj{"email": "nobody@example.com"}).want(t, 204)
	nobody.send(t, "POST", "/auth/forgot-password", obj{"email": "ada@example.com"}).want(t, 204)
	link := box.link(t, "ada@example.com", s.url+"/reset-password")
	const next = "another made-up passphrase"
	nobody.send(t, "POST", "/auth/reset-password", obj{"token": tokenIn(link), "password": next}).want(t, 204)
	s.client("login").login(t, "ada@example.com", next, "").want(t, 200)
}

func TestMailNotConfigured(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	w.admin.send(t, "POST", "/admin/test-email", nil).refused(t, 409, "no_email")
	w.admin.send(t, "POST", "/me/verify-email", nil).refused(t, 409, "no_email")
}

func TestOAuthRedirect(t *testing.T) {
	t.Parallel()
	s := ownServer(t, map[string]string{
		"KURA_GOOGLE_CLIENT_ID": "made-up-google", "KURA_GOOGLE_CLIENT_SECRET": "made-up",
		"KURA_GITHUB_CLIENT_ID": "made-up-github", "KURA_GITHUB_CLIENT_SECRET": "made-up"})
	c := s.client("nobody")
	out := c.object(t, "GET", "/instance", nil, answerOf("GET /instance"))
	sameSet(t, "providers", texts(out["providers"]), []string{"google", "github"})
	for provider, host := range map[string]string{"google": "accounts.google.com", "github": "github.com"} {
		r := c.send(t, "GET", "/auth/oauth/"+provider+"?invite=made-up&hd=ignored.example", nil)
		if r.status < 301 || r.status > 303 && r.status != 307 {
			t.Errorf("%s: want a redirect, got %s", r.sent, r)
			continue
		}
		to, err := url.Parse(r.header.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"https", host, "made-up-" + provider, s.url + "/api/v1/auth/oauth/" + provider + "/callback"}
		same(t, provider+" redirect", []string{to.Scheme, to.Host, to.Query().Get("client_id"), to.Query().Get("redirect_uri")}, want)
		if to.Query().Get("state") == "" {
			t.Errorf("%s: the redirect has no state", provider)
		}
		if provider == "google" {
			if to.Query().Get("nonce") == "" {
				t.Error("google redirect has no nonce")
			}
			if to.Query().Has("hd") {
				t.Errorf("google redirect forwarded hd query parameter: %s", to.RawQuery)
			}
		}
	}
	// The browser would show an answer as a page, so a failure leads back too.
	gone := func(c *client, path string) {
		t.Helper()
		same(t, "redirect from "+path, c.send(t, "GET", path, nil).want(t, 302).header.Get("Location"), "/sign-in?error=not_found")
	}
	gone(c, "/auth/oauth/example")
	gone(getWorld(t).callers[signedOut], "/auth/oauth/google")

	// The way back always redirects, also with nonsense.
	back := c.send(t, "GET", "/auth/oauth/google/callback?state=made-up&code=made-up", nil).want(t, 302)
	same(t, "redirect of a signed-out visitor", back.header.Get("Location"), "/sign-in?error=oauth_expired")
	c.setup(t, "ada@example.com")
	back = c.send(t, "GET", "/auth/oauth/github/callback", nil).want(t, 302)
	same(t, "redirect of someone who is signed in", back.header.Get("Location"), "/settings/account/security?error=oauth_expired")

	// Switched off is as if it was not there.
	c.object(t, "PATCH", "/admin/settings", obj{"github": false}, settings)
	same(t, "redirect to a provider that is off", c.send(t, "GET", "/auth/oauth/github", nil).want(t, 302).header.Get("Location"), "/settings/account/security?error=not_found")
	sameSet(t, "providers that are on", texts(c.object(t, "GET", "/instance", nil, instance)["providers"]), []string{"google"})
}

func TestProviderNotLinked(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	w.callers[member].send(t, "DELETE", "/me/providers/google", nil).refused(t, 404, "not_found")
}

func TestAuthProviderSetup(t *testing.T) {
	t.Parallel()
	s := ownServer(t, map[string]string{
		"KURA_GOOGLE_CLIENT_ID": "env-google-id", "KURA_GOOGLE_CLIENT_SECRET": "env-google-secret",
	})
	admin := s.client("admin")
	admin.setup(t, "ada@example.com")

	list := admin.list(t, "/admin/settings/providers", authProvider+"[]")
	same(t, "google source", str(list[0], "source"), "env")
	same(t, "google client_id", str(list[0], "client_id"), "env-google-id")
	same(t, "google has_secret", list[0]["has_secret"], true)
	same(t, "github source", str(list[1], "source"), "none")
	same(t, "oidc source", str(list[2], "source"), "none")

	// Env provider cannot be edited or removed, but allowed Google domains remain editable.
	admin.send(t, "PUT", "/admin/settings/providers/google", obj{"client_id": "x", "client_secret": "y"}).refused(t, 409, "managed_by_env")
	admin.send(t, "DELETE", "/admin/settings/providers/google", nil).refused(t, 409, "managed_by_env")
	sameSet(t, "default google allowed_domains", texts(list[0]["allowed_domains"]), nil)
	admin.send(t, "PATCH", "/admin/settings", obj{"google_domains": []string{"https://acme.example"}}).refused(t, 422, "invalid")
	updatedSet := admin.object(t, "PATCH", "/admin/settings", obj{"google_domains": []string{"ACME.EXAMPLE"}}, settings)
	sameSet(t, "saved google_domains", texts(updatedSet["google_domains"]), []string{"acme.example"})
	list = admin.list(t, "/admin/settings/providers", authProvider+"[]")
	sameSet(t, "provider allowed_domains", texts(list[0]["allowed_domains"]), []string{"acme.example"})
	clearedSet := admin.object(t, "PATCH", "/admin/settings", obj{"google_domains": []string{}}, settings)
	sameSet(t, "cleared google_domains", texts(clearedSet["google_domains"]), nil)

	// Configure GitHub over the API and verify redirect works immediately without restart.
	secret := "contract-github-secret-123"
	saved := admin.object(t, "PUT", "/admin/settings/providers/github", obj{
		"client_id": "contract-github-id", "client_secret": secret,
	}, authProvider)
	same(t, "github configured", saved["configured"], true)
	same(t, "github has_secret", saved["has_secret"], true)
	same(t, "github source", str(saved, "source"), "db")
	if strings.Contains(mustJSON(t, saved), secret) {
		t.Fatal("secret appeared in API response")
	}
	r := s.client("visitor").send(t, "GET", "/auth/oauth/github", nil).want(t, 302)
	to, err := url.Parse(r.header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	same(t, "github client_id in redirect", to.Query().Get("client_id"), "contract-github-id")

	// Changing client_id without re-entering secret is refused.
	admin.send(t, "PUT", "/admin/settings/providers/github", obj{"client_id": "other-github-id"}).refused(t, 422, "invalid")

	// Local/http OIDC issuer is refused.
	admin.send(t, "PUT", "/admin/settings/providers/oidc", obj{
		"issuer": "http://127.0.0.1:9000", "client_id": "kura", "client_secret": "s",
	}).refused(t, 422, "invalid")

	// Removing GitHub turns it off immediately.
	admin.send(t, "DELETE", "/admin/settings/providers/github", nil).want(t, 204)
	sameSet(t, "providers after delete", texts(admin.object(t, "GET", "/instance", nil, instance)["providers"]), []string{"google"})
}

func TestAPIKeys(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.register(t, w.ws, "person", "member")
	made := c.object(t, "POST", "/me/api-keys", obj{"name": "Script", "scopes": []string{"read"}, "project_ids": []string{}}, "ApiKey & {token}")
	token, id := str(made, "token"), str(made, "id")
	if !strings.HasPrefix(token, "kura_") || !strings.HasPrefix(token, str(made, "prefix")) {
		t.Error("want a token that starts with kura_ and with its prefix")
	}
	same(t, "last_used_at of a new key", made["last_used_at"], nil)
	key := w.srv.client("key")
	key.token = token
	same(t, "owner of the key", str(key.object(t, "GET", "/me", nil, "Account"), "id"), c.id)
	w.callers[member].send(t, "DELETE", "/me/api-keys/"+id, nil).refused(t, 404, "not_found")
	c.send(t, "DELETE", "/me/api-keys/"+id, nil).want(t, 204)
	key.send(t, "GET", "/me", nil).refused(t, 401, "bad_key")
	key.token = "kura_madeup"
	key.send(t, "GET", "/me", nil).refused(t, 401, "bad_key")
	// A request with a cookie and a key is judged by the key alone.
	both := *c
	both.token = "kura_madeup"
	both.send(t, "GET", "/me", nil).refused(t, 401, "bad_key")

	c.send(t, "POST", "/me/api-keys", obj{"name": "Odd", "scopes": []string{"everything"}, "project_ids": []string{}}).refused(t, 422, "invalid")
	c.send(t, "POST", "/me/api-keys",
		obj{"name": "Hidden", "scopes": []string{"read"}, "project_ids": []string{str(w.proj, "id")}}).refused(t, 404, "not_found")

	// "delete is off for new keys"
	out := c.object(t, "POST", "/me/api-keys", obj{"name": "Plain"}, "ApiKey & {token}")
	same(t, "scopes of a key made without any", out["scopes"], []string{"read", "write"})
}

func TestAgentAccount(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	agent := w.callers[agentKey]
	me := agent.object(t, "GET", "/me", nil, "Account")
	same(t, "agent", []any{me["id"], me["kind"], me["owner_id"], me["has_password"], me["is_admin"]}, []any{agent.id, "agent", w.admin.id, false, false})
	keys := w.admin.list(t, "/me/api-keys?user_id="+agent.id, "ApiKey[]")
	// Tests that had this server before may have made more keys for the agent.
	same(t, "whose keys these are", slices.Compact(pluck(keys, "user_id")), []string{agent.id})
	if find(w.admin.list(t, "/me/api-keys", "ApiKey[]"), "user_id", agent.id) != nil {
		t.Error("the list without user_id holds the keys of an agent")
	}
	w.callers[member].send(t, "GET", "/me/api-keys?user_id="+agent.id, nil).refused(t, 404, "not_found")
	w.callers[member].send(t, "POST", "/me/api-keys",
		obj{"user_id": agent.id, "name": "Not mine", "scopes": []string{"read"}, "project_ids": []string{}}).refused(t, 404, "not_found")
	w.callers[member].send(t, "POST", "/me/api-keys",
		obj{"user_id": w.admin.id, "name": "Not mine", "scopes": []string{"read"}, "project_ids": []string{}}).refused(t, 404, "not_found")
	if email := str(me, "email"); email != "" {
		w.srv.client("agent").login(t, email, password, "").refused(t, 401, "bad_credentials")
	}
}

// TestCallsOfKeys: HTTP and MCP requests of an agent key are recorded, and the
// key can be changed without a new secret.
func TestCallsOfKeys(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	agent := w.callers[agentKey]
	made := w.admin.object(t, "POST", "/me/api-keys", obj{"user_id": agent.id, "name": "Watched"}, "ApiKey & {token}")
	path := "/me/api-keys/" + str(made, "id")
	key := w.srv.client("watched")
	key.token = str(made, "token")
	issue := w.admin.issue(t, w.proj, nil)
	key.send(t, "GET", "/issues/"+str(issue, "key"), nil).want(t, 200)
	key.send(t, "DELETE", "/issues/"+str(issue, "id"), nil).refused(t, 403, "forbidden")
	m := key.tools(t, "http")
	m.use(t, "get_task", obj{"task_id": str(issue, "key")})

	var calls []obj
	eventually(t, "the calls of the key", 10*time.Second, func() bool {
		calls = w.admin.list(t, path+"/calls", "ApiKeyCall[]")
		return len(calls) == 3
	})
	same(t, "actions", pluck(calls, "action"), []string{"get_task", "DELETE /issues/{issue}", "GET /issues/{issue}"})
	same(t, "results", pluck(calls, "status"), []string{"ok", "forbidden", "ok"})
	same(t, "issues", pluck(calls, "issue_id"), []string{str(issue, "id"), str(issue, "id"), str(issue, "id")})
	same(t, "client of a tool", calls[0]["client"], "contract 1")
	same(t, "errors", pluck(w.admin.list(t, path+"/calls?only=errors", "ApiKeyCall[]"), "id"), []string{str(calls[1], "id")})
	same(t, "changes", pluck(w.admin.list(t, path+"/calls?only=writes", "ApiKeyCall[]"), "id"), []string{str(calls[1], "id")})
	same(t, "page", pluck(w.admin.list(t, path+"/calls?limit=1&before="+str(calls[0], "id"), "ApiKeyCall[]"), "id"), []string{str(calls[1], "id")})
	k := find(w.admin.list(t, "/me/api-keys?agents=true", "ApiKey[]"), "id", str(made, "id"))
	same(t, "last use", []any{k["last_used_via"], k["last_used_client"], k["last_action"]}, []any{"mcp", "contract 1", "get_task"})
	same(t, "last call", k["last_call"], calls[0])

	out := w.admin.object(t, "PATCH", path, obj{"project_ids": []string{str(w.proj, "id")}, "expires_at": 9000000000000}, "ApiKey")
	same(t, "limited key", []any{out["limited"], out["project_ids"], num(out["expires_at"])}, []any{true, []string{str(w.proj, "id")}, int64(9000000000000)})
	out = w.admin.object(t, "PATCH", path, obj{"limited": false, "expires_at": 0, "own_names": false}, "ApiKey")
	same(t, "key for everything", []any{out["limited"], out["expires_at"], out["own_names"]}, []any{false, nil, false})
}

func TestNotificationSettings(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.register(t, w.ws, "person", "member")
	shape := answerOf("GET /me/notification-settings")
	before := c.object(t, "GET", "/me/notification-settings", nil, shape)
	out := c.object(t, "PATCH", "/me/notification-settings", obj{"due_reminder_minutes": 90}, shape)
	same(t, "changed settings", out, with(before, obj{"due_reminder_minutes": 90}))
	out = c.object(t, "PATCH", "/me/notification-settings", obj{"kinds": []string{}}, shape)
	same(t, "kinds", out["kinds"], []string{})
	same(t, "stored settings", c.object(t, "GET", "/me/notification-settings", nil, shape), out)
}

func TestCalendarFeed(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.callers[member]
	shape := answerOf("GET /me/calendar-feed")
	title := "Due " + letters(8)
	c.issue(t, w.proj, obj{"title": title, "due_date": "2031-05-20", "assignee_id": c.id})
	nobody := w.callers[signedOut]
	feed := func(link string) *response {
		return nobody.send(t, "GET", "/calendar/"+tokenIn(link)+".ics", nil)
	}

	out := c.object(t, "POST", "/me/calendar-feed", obj{}, shape)
	first := str(out, "url")
	if out["active"] != true || first == "" {
		t.Fatalf("want an active feed with a url, got active %v", out["active"])
	}
	if want := w.srv.url + "/api/v1/calendar/" + tokenIn(first) + ".ics"; first != want {
		t.Error("the url is not <base>/api/v1/calendar/<token>.ics")
	}
	same(t, "active", c.object(t, "GET", "/me/calendar-feed", nil, shape)["active"], true)
	r := feed(first).want(t, 200)
	if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "text/calendar") {
		t.Errorf("feed: want text/calendar, got %q", ct)
	}
	text := string(r.body)
	for _, want := range []string{"BEGIN:VCALENDAR", "END:VCALENDAR", title, "20310520"} {
		if !strings.Contains(text, want) {
			t.Errorf("feed: %q is missing", want)
		}
	}

	second := str(c.object(t, "POST", "/me/calendar-feed", obj{"project_id": str(w.other, "id")}, shape), "url")
	feed(first).refused(t, 404, "not_found")
	if strings.Contains(string(feed(second).want(t, 200).body), title) {
		t.Error("the feed of one project holds an issue of another")
	}
	c.send(t, "DELETE", "/me/calendar-feed", nil).want(t, 204)
	same(t, "active after deleting", c.object(t, "GET", "/me/calendar-feed", nil, shape)["active"], false)
	feed(second).refused(t, 404, "not_found")

	hidden := str(w.newProjectWithout(t), "id")
	c.send(t, "POST", "/me/calendar-feed", obj{"project_id": hidden}).refused(t, 404, "not_found")
}

// newProjectWithout makes a private project that only administrators see.
func (w *world) newProjectWithout(t *testing.T) obj {
	t.Helper()
	path := "/projects/" + str(w.admin.object(t, "POST", "/workspaces/"+w.ws+"/projects", obj{"name": "Hidden", "key": letters(5)}, "ProjectDetail"), "id")
	return w.admin.object(t, "PATCH", path, obj{"visibility": "private"}, "ProjectDetail")
}

// TestOriginCheck: a page on another site must not be able to use the session.
func TestOriginCheck(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	c := w.callers[member]
	issue := "/issues/" + str(c.issue(t, w.proj, nil), "id")
	before := c.object(t, "GET", issue, nil, "IssueDetail")
	for _, origin := range []string{"https://attacker.example", "null", w.srv.url + ".attacker.example"} {
		c.send(t, "PATCH", issue, obj{"title": "Taken over"}, "Origin", origin).refused(t, 403, "bad_origin")
		c.send(t, "DELETE", issue, nil, "Origin", origin).refused(t, 403, "bad_origin")
		c.send(t, "POST", issue+"/comments", obj{"body": "Taken over"}, "Origin", origin).refused(t, 403, "bad_origin")
		c.send(t, "POST", issue+"/files", textFile("x"), "Origin", origin).refused(t, 403, "bad_origin")
		c.send(t, "PUT", issue+"/watch", nil, "Origin", origin).refused(t, 403, "bad_origin")
	}
	same(t, "issue after refused requests", c.object(t, "GET", issue, nil, "IssueDetail"), before)
	c.send(t, "PATCH", issue, obj{"title": "Theirs"}, "Origin", "", "Sec-Fetch-Site", "cross-site").refused(t, 403, "bad_origin")
	c.send(t, "GET", "/live", nil, "Origin", "https://attacker.example").refused(t, 403, "bad_origin")
	c.send(t, "PATCH", issue, obj{"title": "Mine"}).want(t, 200)
	// Programs send no Origin, and a key is not sent by a browser on its own.
	w.callers[adminKey].send(t, "PATCH", issue, obj{"title": "Program"}, "Origin", "https://attacker.example").want(t, 200)
}

// TestLoginIsRateLimited has its own server, because the limit also counts by
// address and would stop the other tests.
func TestLoginIsRateLimited(t *testing.T) {
	t.Parallel()
	s := ownServer(t, nil)
	c := s.client("first person")
	c.setup(t, "ada@example.com")
	guesser := s.client("guesser")
	for range 10 {
		guesser.login(t, "ada@example.com", "guess", "").refused(t, 401, "bad_credentials")
	}
	guesser.login(t, "ada@example.com", password, "").refused(t, 429, "rate_limited")
	s.client("at home").login(t, "ada@example.com", password, "").want(t, 200)
}

// TestOpenAPI: "when the two differ, that is a bug".
func TestOpenAPI(t *testing.T) {
	t.Parallel()
	s := getWorld(t).srv
	resp, err := httpClient.Get(s.url + "/api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/openapi.json: status %d, %v", resp.StatusCode, err)
	}
	var spec struct {
		Paths map[string]map[string]any
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	bare := func(path string) string { return pathParam.ReplaceAllString(strings.TrimPrefix(path, "/api/v1"), "{}") }
	published := map[string]bool{}
	for path, methods := range spec.Paths {
		for method := range methods {
			switch m := strings.ToUpper(method); m {
			case "GET", "POST", "PUT", "PATCH", "DELETE":
				published[m+" "+bare(path)] = true
			}
		}
	}
	for _, e := range endpoints {
		if e.root {
			continue
		}
		key := e.method + " " + bare(e.path)
		if !published[key] && e.path != "/live" { // OpenAPI cannot describe a WebSocket
			t.Errorf("%s is in docs/api.md but not in openapi.json", e.key())
		}
		delete(published, key)
	}
	for key := range published {
		t.Errorf("%s is in openapi.json but not in docs/api.md", key)
	}
}

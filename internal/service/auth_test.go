package service

import (
	"bytes"
	"encoding/base32"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

const password = "correct horse"

// login signs in and returns the session.
func (e *env) login(email, password, code string) (Actor, error) {
	e.t.Helper()
	_, token, err := e.Login(e.t.Context(), LoginInput{email, password, code}, "192.0.2.1", "test")
	if err != nil {
		return Actor{}, err
	}
	return must(e.SessionActor(e.t.Context(), token, "192.0.2.1"))(e.t), nil
}

// mails takes the waiting mails out of the queue.
func (e *env) mails() []Mail {
	e.t.Helper()
	const planned = `SELECT COUNT(*) FROM jobs WHERE kind IN ('notifications', 'reset') AND run_at <= ?`
	for range 100 { // A mail that cannot be sent ends a round.
		if e.count(planned, store.Now()) == 0 {
			break
		}
		e.ok(e.runJobs(e.t.Context()))
	}
	var payloads []string
	e.ok(e.DB.Q().Select(e.t.Context(), &payloads, `SELECT payload FROM jobs WHERE kind = 'mail' ORDER BY id`))
	e.sql(`DELETE FROM jobs WHERE kind = 'mail'`)
	out := make([]Mail, len(payloads))
	for i, p := range payloads {
		out[i] = fromJSON[Mail](must(e.unseal("job:mail", p))(e.t))
	}
	return out
}

var linkRe = regexp.MustCompile(`http://kura\.test/[^\s]+`)

// token takes the secret out of the link in a mail or an answer.
func (e *env) token(text string) string {
	e.t.Helper()
	u, err := url.Parse(linkRe.FindString(text))
	e.ok(err)
	if token := u.Query().Get("token"); token != "" {
		return token
	}
	return u.Path[strings.LastIndex(u.Path, "/")+1:]
}

func TestSetupOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		in := SetupInput{Name: "A", Email: "a@example.com", Password: password, Workspace: "W"}
		_, _, err := e.Setup(t.Context(), in, "", "")
		e.refused(err, "already_set_up")
	})
}

func TestPasswordCost(t *testing.T) {
	s := must(New(nil, config.Config{SecretKey: bytes.Repeat([]byte{7}, 32)}, nil, "test"))(t)
	hash := s.hashPassword(password)
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") || !s.checkPassword(hash, password) || s.checkPassword(hash, password+"x") {
		t.Errorf("the hash is %s", hash)
	}
}

func TestTwoFactor(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		u := must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		_, err := e.login("tina@example.com", "wrong password", "")
		e.refused(err, "bad_credentials")
		me := must(e.login("Tina@Example.com ", password, ""))(t)

		e.refused(skip(e.StartTwoFactor(ctx, me, "wrong password")), "bad_password")
		setup := must(e.StartTwoFactor(ctx, me, password))(t)
		secret := must(base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Secret))(t)
		// Both are good for at least half a minute from here.
		step := time.Now().Unix() / 30
		first, next := totp(secret, step), totp(secret, step+1)
		// Until it is confirmed, the password is enough.
		must(e.login("tina@example.com", password, ""))(t)
		e.refused(skip(e.ConfirmTwoFactor(ctx, me, "000000x")), "bad_code")
		codes := must(e.ConfirmTwoFactor(ctx, me, first))(t)
		if len(codes) != 10 {
			t.Fatalf("got %d recovery codes", len(codes))
		}
		e.refused(skip(e.ConfirmTwoFactor(ctx, me, next)), "already_on")
		e.refused(skip(e.StartTwoFactor(ctx, me, password)), "already_on")

		_, err = e.login("tina@example.com", password, "")
		e.refused(err, "two_factor_required")
		_, err = e.login("tina@example.com", "wrong password", next)
		e.refused(err, "bad_credentials")
		_, err = e.login("tina@example.com", password, first)
		e.refused(err, "bad_code")
		must(e.login("tina@example.com", password, next))(t)
		_, err = e.login("tina@example.com", password, next)
		e.refused(err, "bad_code")

		// A recovery code works once, also when it is used twice at the same time.
		spaced := strings.ToUpper(strings.ReplaceAll(codes[0], "-", " "))
		won := race(8, func() error {
			_, _, err := e.Login(ctx, LoginInput{"tina@example.com", password, spaced}, "192.0.2.9", "")
			return err
		})
		if won != 1 {
			t.Errorf("a recovery code opened %d sessions", won)
		}

		// A reset of the password does not switch it off; the command line does.
		e.ok(e.SetPasswordByEmail(ctx, "tina@example.com", "another password"))
		if n := e.count(`SELECT COUNT(*) FROM sessions WHERE user_id = ?`, u.ID); n != 0 {
			t.Errorf("%d sessions survived a new password", n)
		}
		_, err = e.login("tina@example.com", "another password", "")
		e.refused(err, "two_factor_required")
		me = must(e.login("tina@example.com", "another password", codes[1]))(t)
		e.refused(e.DisableTwoFactor(ctx, me, password), "bad_password")
		e.ok(e.DisableTwoFactorByEmail(ctx, "tina@example.com"))
		must(e.login("tina@example.com", "another password", ""))(t)
	})
}

// race runs fn n times at once and returns how often it succeeded.
func race(n int, fn func() error) int {
	var mu sync.Mutex
	var all sync.WaitGroup
	won := 0
	for range n {
		all.Go(func() {
			if fn() == nil {
				mu.Lock()
				won++
				mu.Unlock()
			}
		})
	}
	all.Wait()
	return won
}

func TestPasswordReset(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		admin := must(e.AddUser(ctx, "Ada", "ada@example.com", password, true))(t)
		boss := Actor{UserID: admin.ID, Kind: "human", Via: "web", IsAdmin: true, SessionID: "s"}
		u := must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		e.refused(e.RequestPasswordReset(ctx, "tina@example.com", ""), "no_email")
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"

		me := must(e.login("tina@example.com", password, ""))(t)
		_, key, err := e.CreateAPIKey(ctx, me, APIKeyInput{Name: "Old"})
		e.ok(err)
		// Someone without an account gets the same answer and no mail.
		// The account is looked up later, so the time to answer says nothing either.
		e.ok(e.RequestPasswordReset(ctx, "nobody@example.com", ""))
		if n := e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'reset'`); n != 1 {
			t.Errorf("%d jobs for an unknown address", n)
		}
		e.ok(e.RequestPasswordReset(ctx, "tina@example.com", ""))
		e.ok(e.RequestPasswordReset(ctx, "tina@example.com", ""))
		mails := e.mails()
		if len(mails) != 2 || mails[0].To != "tina@example.com" {
			t.Fatalf("mails: %+v", mails)
		}
		one, two := e.token(mails[0].Text), e.token(mails[1].Text)
		e.refused(e.ResetPassword(ctx, one, "short", ""), "invalid")
		if won := race(6, func() error { return e.ResetPassword(ctx, one, "a new password", "") }); won != 1 {
			t.Errorf("a link worked %d times", won)
		}
		// Using one ends the other, the sessions and, for an address that nobody
		// had proven, everything else that opens the account.
		e.refused(e.ResetPassword(ctx, two, "a newer password", ""), "expired")
		if n := e.count(`SELECT COUNT(*) FROM sessions WHERE user_id = ?`, u.ID); n != 0 {
			t.Errorf("%d sessions survived", n)
		}
		e.refused(skip(e.KeyActor(ctx, key, "api", "")), "bad_key")
		me = must(e.login("tina@example.com", "a new password", ""))(t)
		if !must(e.Me(ctx, me))(t).EmailVerified {
			t.Error("the mailed link did not verify the address")
		}

		// Expired, and handed over by an administrator.
		link := must(e.AdminResetPassword(ctx, boss, u.ID))(t)
		e.sql(`UPDATE password_resets SET expires_at = 1`)
		e.refused(e.ResetPassword(ctx, e.token(link), "a newer password", ""), "expired")
		link = must(e.AdminResetPassword(ctx, boss, u.ID))(t)
		must(e.AdminUpdateUser(ctx, boss, u.ID, AdminUserInput{Disabled: ptr(true)}))(t)
		e.refused(e.ResetPassword(ctx, e.token(link), "a newer password", ""), "expired")
		_, err = e.login("tina@example.com", "a new password", "")
		e.refused(err, "bad_credentials")
		e.refused(skip(e.AdminUpdateUser(ctx, boss, boss.UserID, AdminUserInput{IsAdmin: ptr(false)})), "last_admin")
		e.refused(e.AdminDeleteUser(ctx, boss, boss.UserID), "last_admin")
	})
}

func TestEmailVerification(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		boss := e.person("Ada")
		boss.IsAdmin = true
		must(e.SetSettings(ctx, boss, SettingsInput{Registration: ptr("open"), RequireEmailVerification: ptr(true)}))(t)
		_, token, err := e.Register(ctx, RegisterInput{Name: "New", Email: "new@example.com", Password: password}, "", "")
		if e.refused(err, "email_unverified"); token != "" {
			t.Error("a session was opened")
		}
		mails := e.mails()
		if len(mails) != 1 {
			t.Fatalf("%d mails", len(mails))
		}
		e.ok(e.VerifyEmail(ctx, e.token(mails[0].Text), ""))
		e.refused(e.VerifyEmail(ctx, e.token(mails[0].Text), ""), "expired")
		me := must(e.login("new@example.com", password, ""))(t)

		// A new address counts only after its link was opened.
		e.refused(skip(e.UpdateMe(ctx, me, ProfileInput{Email: ptr("other@example.com")})), "bad_password")
		acc := must(e.UpdateMe(ctx, me, ProfileInput{Email: ptr("other@example.com"), Password: ptr(password)}))(t)
		if *acc.Email != "new@example.com" || deref(acc.PendingEmail) != "other@example.com" {
			t.Errorf("address %s, pending %v", *acc.Email, acc.PendingEmail)
		}
		e.ok(e.VerifyEmail(ctx, e.token(e.mails()[0].Text), ""))
		if acc = must(e.Me(ctx, me))(t); *acc.Email != "other@example.com" || !acc.EmailVerified || acc.PendingEmail != nil {
			t.Errorf("after the link: %+v", acc)
		}

		// A new password ends a change of address that is still open.
		must(e.UpdateMe(ctx, me, ProfileInput{Email: ptr("third@example.com"), Password: ptr(password)}))(t)
		change := e.token(e.mails()[0].Text)
		e.ok(e.RequestPasswordReset(ctx, "other@example.com", ""))
		e.ok(e.ResetPassword(ctx, e.token(e.mails()[0].Text), "a new password", ""))
		e.refused(e.VerifyEmail(ctx, change, ""), "expired")
		me = must(e.login("other@example.com", "a new password", ""))(t)
		if acc = must(e.Me(ctx, me))(t); *acc.Email != "other@example.com" || acc.PendingEmail != nil {
			t.Errorf("after a new password: %+v", acc)
		}
	})
}

// The password is asked for before the account is locked, and a new one can come in between.
// Here it is the same again, so that only the session tells that this happened.
func TestAccountChangesEndWithTheSession(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		u := must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		me := must(e.login("tina@example.com", password, ""))(t)
		e.ok(e.SetPasswordByEmail(ctx, "tina@example.com", password))
		e.refused(skip(e.UpdateMe(ctx, me, ProfileInput{Email: ptr("other@example.com"), Password: ptr(password)})), "unauthenticated")
		e.refused(e.ChangePassword(ctx, me, password, "from the old one"), "unauthenticated")
		if n := e.count(`SELECT COUNT(*) FROM email_verifications WHERE user_id = ?`, u.ID); n != 0 {
			t.Errorf("%d open changes of the address", n)
		}
		must(e.login("tina@example.com", password, ""))(t)
	})
}

func TestTheme(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		acc := must(e.Me(ctx, e.owner))(t)
		if acc.Mode != nil || acc.Ground != "kura" || acc.Accent != "none" || acc.Font != "geist" || acc.CodeFont != "geist-mono" {
			t.Errorf("a new account has %v, %s, %s, %s, %s", acc.Mode, acc.Ground, acc.Accent, acc.Font, acc.CodeFont)
		}
		must(e.UpdateMe(ctx, e.owner, ProfileInput{
			ThemeMode: ptr("dark"), ThemeGround: ptr("taupe"), ThemeAccent: ptr("rose"),
			ThemeFont: ptr("system"), ThemeCodeFont: ptr("system"),
		}))(t)
		acc = must(e.UpdateMe(ctx, e.owner, ProfileInput{Name: ptr("Ada")}))(t)
		if deref(acc.Mode) != "dark" || acc.Ground != "taupe" || acc.Accent != "rose" || acc.Font != "system" || acc.CodeFont != "system" {
			t.Errorf("another change left %v, %s, %s, %s, %s", acc.Mode, acc.Ground, acc.Accent, acc.Font, acc.CodeFont)
		}
		e.refused(skip(e.UpdateMe(ctx, e.owner, ProfileInput{ThemeMode: ptr("")})), "invalid")
		e.refused(skip(e.UpdateMe(ctx, e.owner, ProfileInput{ThemeGround: ptr("sand")})), "invalid")
		e.refused(skip(e.UpdateMe(ctx, e.owner, ProfileInput{ThemeAccent: ptr("purple")})), "invalid")
		e.refused(skip(e.UpdateMe(ctx, e.owner, ProfileInput{ThemeFont: ptr("geist-mono")})), "invalid")
		e.refused(skip(e.UpdateMe(ctx, e.owner, ProfileInput{ThemeCodeFont: ptr("geist")})), "invalid")
	})
}

func TestShowGitHubStar(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		acc := must(e.Me(ctx, e.owner))(t)
		if !acc.StarLink {
			t.Fatal("a new account should show the GitHub star link by default")
		}
		acc = must(e.UpdateMe(ctx, e.owner, ProfileInput{ShowGitHubStar: ptr(false)}))(t)
		if acc.StarLink {
			t.Fatal("expected show_github_star to be false after hiding")
		}
		acc = must(e.UpdateMe(ctx, e.owner, ProfileInput{Name: ptr("Ada")}))(t)
		if acc.StarLink {
			t.Fatal("expected another account change to keep show_github_star false")
		}
		acc = must(e.UpdateMe(ctx, e.owner, ProfileInput{ShowGitHubStar: ptr(true)}))(t)
		if !acc.StarLink {
			t.Fatal("expected show_github_star to be true after turning it back on")
		}
	})
}

func TestInvitations(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		invite := func(email, role string, projects *[]string) (Invitation, string) {
			inv, link, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: email, Role: role, ProjectIDs: projects})
			e.ok(err)
			return inv, e.token(link)
		}
		mia, other := e.person("Mia"), e.person("Otto")
		inv, token := invite("mia@example.com", "member", nil)
		e.refused(skip(e.AcceptInvitation(ctx, other, token)), "wrong_email")
		_, link, err := e.RenewInvitation(ctx, e.owner, inv.ID)
		e.ok(err)
		e.refused(skip(e.AcceptInvitation(ctx, mia, token)), "expired")
		token = e.token(link)
		if won := race(6, func() error { return skip(e.AcceptInvitation(ctx, mia, token)) }); won != 1 {
			t.Errorf("an invitation was used %d times", won)
		}
		if w := must(e.Workspaces(ctx, mia))(t); len(w) != 1 || w[0].Role != "member" {
			t.Errorf("workspaces after joining: %+v", w)
		}
		_, _, err = e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: "mia@example.com", Role: "admin"})
		e.refused(err, "exists")

		// A new one replaces an open one, a withdrawn or old one is gone.
		inv, first := invite("otto@example.com", "viewer", nil)
		_, second := invite("otto@example.com", "viewer", &[]string{e.p.ID})
		e.refused(skip(e.AcceptInvitation(ctx, other, first)), "expired")
		e.refused(e.DeleteInvitation(ctx, e.owner, inv.ID), "not_found")
		if open := must(e.OwnInvitations(ctx, other))(t); len(open) != 1 {
			t.Fatalf("%d open invitations", len(open))
		}
		e.sql(`UPDATE invitations SET expires_at = 1 WHERE email = 'otto@example.com'`)
		e.refused(skip(e.AcceptInvitation(ctx, other, second)), "expired")
		if open := must(e.OwnInvitations(ctx, other))(t); len(open) != 0 {
			t.Error("an expired invitation is still offered")
		}

		// Registration is closed, but an invitation opens it for its address.
		hidden := e.project("Hidden", "HID")
		_, token = invite("lara@example.com", "member", &[]string{e.p.ID})
		_, _, err = e.Register(ctx, RegisterInput{Name: "X", Email: "x@example.com", Password: password}, "", "")
		e.refused(err, "registration_closed")
		_, _, err = e.Register(ctx, RegisterInput{Name: "X", Email: "x@example.com", Password: password, Invite: token}, "", "")
		e.refused(err, "wrong_email")
		_, session, err := e.Register(ctx, RegisterInput{Name: "Lara", Email: "lara@example.com", Password: password, Invite: token}, "", "")
		e.ok(err)
		lara := must(e.SessionActor(ctx, session, ""))(t)
		if got := must(e.Projects(ctx, lara, e.ws.ID, false))(t); len(got) != 1 || got[0].ID != e.p.ID || got[0].Access != "write" {
			t.Errorf("a limited guest sees %+v", got)
		}
		e.refused(skip(e.Project(ctx, lara, hidden.ID)), "not_found")
		_, _, err = e.Register(ctx, RegisterInput{Name: "L", Email: "lara2@example.com", Password: password, Invite: token}, "", "")
		e.refused(err, "expired")
	})
}

type roundTrip func(r *http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProviderSignIn(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.Google = config.OAuthApp{ClientID: "id", ClientSecret: "secret"}
		googleSrv := newGoogleTestServer(t, e.clock, "id")
		e.HTTP = &http.Client{Transport: googleSrv}
		sign := func(a Actor, invite string) (string, error) {
			redirect, cookie, err := e.StartOAuth(ctx, a, "google", invite)
			e.ok(err)
			u := must(url.Parse(redirect))(t)
			_, err = e.FinishOAuth(ctx, a, "google", "forged", "code", cookie, "")
			e.refused(err, "oauth_expired")
			googleSrv.set(func() { googleSrv.codes["code"] = u.Query().Get("nonce") })
			return e.FinishOAuth(ctx, a, "google", u.Query().Get("state"), "code", cookie, "")
		}
		// It never opens sign-up, not even for a known address.
		must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "1", "email": "tina@example.com", "email_verified": true, "name": "Tina"}
		})
		e.refused(skip(sign(Actor{}, "")), "not_linked")
		_, link, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: "gina@example.com", Role: "member"})
		e.ok(err)
		e.refused(skip(sign(Actor{}, e.token(link))), "wrong_email")
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "2", "email": "gina@example.com", "email_verified": false, "name": "Gina"}
		})
		e.refused(skip(sign(Actor{}, e.token(link))), "wrong_email")
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "2", "email": "Gina@example.com", "email_verified": true, "name": "Gina"}
		})
		gina := must(e.SessionActor(ctx, must(sign(Actor{}, e.token(link)))(t), ""))(t)
		if acc := must(e.Me(ctx, gina))(t); !acc.EmailVerified || acc.HasPassword || len(acc.Providers) != 1 {
			t.Errorf("the new account: %+v", acc)
		}
		e.refused(e.UnlinkProvider(ctx, gina, "google"), "last_sign_in")
		must(sign(Actor{}, ""))(t)

		// Linking needs the session it was started from, and one owner.
		tina := must(e.login("tina@example.com", password, ""))(t)
		e.refused(skip(sign(tina, "")), "already_linked")
		googleSrv.set(func() {
			googleSrv.claims = map[string]any{"sub": "3", "email": "tina@example.com", "email_verified": true}
		})
		if token := must(sign(tina, ""))(t); token != "" {
			t.Error("linking opened a session")
		}
		must(sign(Actor{}, ""))(t)
		e.ok(e.UnlinkProvider(ctx, tina, "google"))
		e.refused(skip(sign(Actor{}, "")), "not_linked")
	})
}

func TestAPIKeysEnd(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		k, token, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Key", ProjectIDs: []string{e.p.ID}})
		e.ok(err)
		a := must(e.KeyActor(ctx, token, "api", ""))(t)
		if a.allows(ScopeDelete) {
			t.Error("a new key may delete")
		}
		// Its projects are gone, and it must not become an unlimited key.
		e.project("Other", "OTH")
		e.ok(e.DeleteProject(ctx, e.owner, e.p.ID))
		a = must(e.KeyActor(ctx, token, "api", ""))(t)
		if got := must(e.Projects(ctx, a, e.ws.ID, true))(t); len(got) != 0 {
			t.Errorf("the key sees %d projects", len(got))
		}
		e.ok(e.RevokeAPIKey(ctx, e.owner, k.ID))
		e.refused(skip(e.KeyActor(ctx, token, "api", "")), "bad_key")

		// A key ends at its time.
		k, token, err = e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "Short"})
		e.ok(err)
		must(e.KeyActor(ctx, token, "api", ""))(t)
		e.sql(`UPDATE api_keys SET expires_at = 1 WHERE id = ?`, k.ID)
		e.refused(skip(e.KeyActor(ctx, token, "api", "")), "bad_key")

		// The key of an agent ends with the account of its owner.
		mia := e.join("Mia Member", "member")
		bot := must(e.CreateAgent(ctx, mia, e.ws.ID, "Bot"))(t)
		_, token, err = e.CreateAPIKey(ctx, mia, APIKeyInput{UserID: bot.User.ID, Name: "Bot"})
		e.ok(err)
		_, _, err = e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: bot.User.ID, Name: "Not mine"})
		e.refused(err, "not_found")
		e.sql(`UPDATE users SET disabled_at = 1 WHERE id = ?`, mia.UserID)
		e.refused(skip(e.KeyActor(ctx, token, "api", "")), "bad_key")
	})
}

// In some countries clocks change at midnight, so a day begins at one.
func TestDaysInZones(t *testing.T) {
	for _, tt := range []struct{ zone, date, start, end string }{
		{"Europe/Berlin", "2026-03-29", "2026-03-28T23:00:00Z", "2026-03-29T22:00:00Z"},
		{"America/Santiago", "2026-09-05", "2026-09-05T04:00:00Z", "2026-09-06T04:00:00Z"},
		{"America/Santiago", "2026-09-06", "2026-09-06T04:00:00Z", "2026-09-07T03:00:00Z"},
		{"Africa/Cairo", "2026-04-24", "2026-04-23T22:00:00Z", "2026-04-24T21:00:00Z"},
	} {
		zone := location(tt.zone)
		start, end := must(startOf(tt.date, zone))(t), must(endOf(tt.date, zone))(t)
		if got := start.UTC().Format(time.RFC3339); got != tt.start {
			t.Errorf("%s in %s starts at %s, want %s", tt.date, tt.zone, got, tt.start)
		}
		if got := end.UTC().Format(time.RFC3339); got != tt.end {
			t.Errorf("%s in %s ends at %s, want %s", tt.date, tt.zone, got, tt.end)
		}
	}
}

func TestAPIKeyNeverBeginsLikeAnotherToken(t *testing.T) {
	tokens := []string{"kura_at_x", "kura_rt_x", "kura_wk_x", "kura_runner_x", "kura_good"}
	got := freeOfOtherPrefixes(func() string {
		next := tokens[0]
		tokens = tokens[1:]
		return next
	})
	if got != "kura_good" {
		t.Fatalf("got %q, which is taken for another kind of token", got)
	}
}

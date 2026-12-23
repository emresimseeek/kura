package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

// visitor is who signs in at the provider, with a verified address.
type visitor struct {
	id    int
	email string
}

// eachProvider runs fn with Google and with GitHub, on every database.
func eachProvider(t *testing.T, fn func(t *testing.T, e *providerEnv)) {
	for _, name := range []string{"google", "github"} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, base *env) {
				e := &providerEnv{env: base, provider: name}
				app := config.OAuthApp{ClientID: "id", ClientSecret: "secret"}
				e.Cfg.Google, e.Cfg.GitHub = app, app
				e.HTTP = &http.Client{Transport: roundTrip(e.answer)}
				fn(t, e)
			})
		})
	}
}

type providerEnv struct {
	*env
	provider string
	who      visitor
	// meanwhile happens while Kura asks the provider.
	meanwhile func()
}

func (e *providerEnv) answer(r *http.Request) (*http.Response, error) {
	var body any
	switch r.URL.Host + r.URL.Path {
	case "oauth2.googleapis.com/token", "github.com/login/oauth/access_token":
		if e.meanwhile != nil {
			e.meanwhile()
		}
		body = map[string]any{"access_token": "t"}
	case "openidconnect.googleapis.com/v1/userinfo":
		body = map[string]any{"sub": fmt.Sprint(e.who.id), "email": e.who.email, "email_verified": true, "name": "Person"}
	case "api.github.com/user":
		body = map[string]any{"id": e.who.id, "login": "person"}
	case "api.github.com/user/emails":
		body = []any{map[string]any{"email": e.who.email, "primary": true, "verified": true}}
	default:
		return nil, fmt.Errorf("nobody asks %s", r.URL)
	}
	w := httptest.NewRecorder()
	err := json.NewEncoder(w).Encode(body)
	return w.Result(), err
}

func (e *providerEnv) signIn(ctx context.Context, a Actor, invite string) (string, error) {
	e.t.Helper()
	redirect, cookie, err := e.StartOAuth(ctx, a, e.provider, invite)
	e.ok(err)
	u := must(url.Parse(redirect))(e.t)
	return e.FinishOAuth(ctx, a, e.provider, u.Query().Get("state"), "code", cookie, "")
}

// Whoever ends the sessions of somebody else in their account, for example with a new
// password, must not find an account linked that was on its way at that moment.
func TestLinkAfterTheSession(t *testing.T) {
	eachProvider(t, func(t *testing.T, e *providerEnv) {
		ctx := t.Context()
		must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		tina := must(e.login("tina@example.com", password, ""))(t)
		e.who = visitor{1, "stranger@example.com"}
		e.meanwhile = func() { e.ok(e.SetPasswordByEmail(ctx, "tina@example.com", "another long password")) }
		e.refused(skip(e.signIn(ctx, tina, "")), "unauthenticated")
		if n := e.count(`SELECT COUNT(*) FROM identities`); n != 0 {
			t.Error("the account of a stranger was linked")
		}
	})
}

// A sign-in that waits for the account looks again whether it is still linked.
func TestSignInWaitsForUnlink(t *testing.T) {
	eachProvider(t, func(t *testing.T, e *providerEnv) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		must(e.AddUser(ctx, "Tina", "tina@example.com", password, false))(t)
		tina := must(e.login("tina@example.com", password, ""))(t)
		e.who = visitor{1, "tina@example.com"}
		must(e.signIn(ctx, tina, ""))(t)
		result := make(chan error, 1)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Lock(ctx, "users", tina.UserID); err != nil {
				return err
			}
			go func() {
				_, err := e.signInWith(ctx, e.provider, oauthIdentity{Subject: "1"}, "", "", "")
				result <- err
			}()
			if err := e.someoneWaits(ctx, result); err != nil {
				return err
			}
			return q.Exec(ctx, `DELETE FROM identities WHERE user_id = ?`, tina.UserID)
		}))
		e.refused(<-result, "not_linked")
	})
}

// Some letters outside of ASCII become an ASCII one in lower case, or count as the same.
// To a mail server they are different, so they are another address.
var lookalikes = map[string]string{
	"kim@example.com": "\u212aim@example.com", "sam@example.com": "\u017fam@example.com", "ida@example.com": "\u0130da@example.com",
}

func TestLookalikeAtProvider(t *testing.T) {
	eachProvider(t, func(t *testing.T, e *providerEnv) {
		ctx, id := t.Context(), 0
		for real, lookalike := range lookalikes {
			_, link, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: real, Role: "member"})
			e.ok(err)
			id++
			e.who = visitor{id, lookalike}
			if _, err := e.signIn(ctx, Actor{}, e.token(link)); codeOf(err) != "wrong_email" {
				t.Errorf("%+q with the invitation to %s: %v", lookalike, real, err)
			}
			id++
			e.who = visitor{id, strings.ToUpper(real)}
			if _, err := e.signIn(ctx, Actor{}, e.token(link)); err != nil {
				t.Errorf("%s with their invitation: %v", real, err)
			}

			// Linked to an account that is not verified, it says nothing about its address.
			mail := "un" + real
			must(e.AddUser(ctx, "Person", mail, password, false))(t)
			a := must(e.login(mail, password, ""))(t)
			id++
			e.who = visitor{id, strings.Replace(mail, real, lookalike, 1)}
			must(e.signIn(ctx, a, ""))(t)
			if must(e.Me(ctx, a))(t).EmailVerified {
				t.Errorf("%+q verified %s", e.who.email, mail)
			}
		}
	})
}

func TestLookalikeAddress(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		for real, lookalike := range lookalikes {
			_, link, err := e.Invite(ctx, e.owner, e.ws.ID, InvitationInput{Email: real, Role: "member"})
			e.ok(err)
			if _, _, err := e.Register(ctx, RegisterInput{Name: "L", Email: lookalike, Password: password, Invite: e.token(link)}, "", ""); err == nil {
				t.Errorf("%+q signed up with the invitation to %s", lookalike, real)
			}
			// An account of its own, or none. With one, the invitation is not for it.
			if _, err := e.AddUser(ctx, "Lookalike", lookalike, password, false); err == nil {
				a := must(e.login(lookalike, password, ""))(t)
				if _, err := e.AcceptInvitation(ctx, a, e.token(link)); codeOf(err) != "wrong_email" {
					t.Errorf("%+q accepted the invitation to %s: %v", lookalike, real, err)
				}
			}
			if n := e.count(`SELECT COUNT(*) FROM users WHERE email = ?`, real); n != 0 {
				t.Errorf("%+q became %s", lookalike, real)
			}
			_, session, err := e.Register(ctx, RegisterInput{Name: "Real", Email: strings.ToUpper(real), Password: password, Invite: e.token(link)}, "", "")
			e.ok(err)
			person := must(e.SessionActor(ctx, session, ""))(t)
			if a, err := e.login(lookalike, password, ""); err == nil && a.UserID == person.UserID {
				t.Errorf("%+q signed in as %s", lookalike, real)
			}
			_ = e.SetPasswordByEmail(ctx, lookalike, "another long password")
			if _, err := e.login(real, password, ""); err != nil {
				t.Errorf("%+q changed the password of %s", lookalike, real)
			}

			// A changed address and the people of an import.
			acc, err := e.UpdateMe(ctx, e.owner, ProfileInput{Email: ptr("new" + lookalike)})
			if err == nil && deref(acc.Email) == "new"+real {
				t.Errorf("%+q was taken for %s", "new"+lookalike, "new"+real)
			}
			res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{ProjectID: e.p.ID,
				Data: []byte("title,assignee_email\nOne," + lookalike + "\nTwo," + strings.ToUpper(real) + "\n")}))(t)
			if n := e.count(`SELECT COUNT(*) FROM issues WHERE assignee_id = ?`, person.UserID); n != 1 || res.Created != 2 {
				t.Errorf("an import of %d issues gave %s %d", res.Created, real, n)
			}
		}
	})
}

// The people of an exported project are found by their address too.
func TestLookalikeInExport(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		kim := e.join("Kim", "member")
		must(e.UpdateIssue(ctx, e.owner, e.issue("One", IssueInput{}).ID, IssueInput{AssigneeID: &kim.UserID}))(t)
		data := e.export(e.p.ID)
		for key, tc := range map[string]struct {
			email string
			found int
		}{"REAL": {"KIM@example.com", 1}, "OTHER": {"\u212aim@example.com", 0}} {
			changed := strings.Replace(data, "kim@example.com", tc.email, 1)
			if changed == data {
				t.Fatal("the export has no address")
			}
			res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Key: key, Data: []byte(changed)}))(t)
			if n := e.count(`SELECT COUNT(*) FROM issues WHERE project_id = ? AND assignee_id = ?`, res.ProjectID, kim.UserID); n != tc.found {
				t.Errorf("%+q was found %d times", tc.email, n)
			}
		}
	})
}

package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

type oauthProvider struct {
	app               config.OAuthApp
	authURL, tokenURL string
	scope             string
	identify          func(ctx context.Context, s *Service, accessToken string) (oauthIdentity, error)
}

type oauthIdentity struct {
	Subject, Email, Name string
	EmailVerified        bool
}

func (s *Service) provider(ctx context.Context, name string) (oauthProvider, error) {
	set, err := s.settings(ctx, s.DB.Q())
	if err != nil {
		return oauthProvider{}, err
	}
	switch {
	case name == "google" && set.Google:
		return oauthProvider{s.Cfg.Google, "https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token", "openid email profile", googleIdentity}, nil
	case name == "github" && set.GitHub:
		return oauthProvider{s.Cfg.GitHub, "https://github.com/login/oauth/authorize", "https://github.com/login/oauth/access_token", "read:user user:email", githubIdentity}, nil
	}
	return oauthProvider{}, errNotFound
}

type oauthState struct {
	State, Verifier, Provider, LinkUser, Invite string
	Expires                                     int64
}

// StartOAuth returns the provider URL and a sealed state for a short-lived
// cookie. A signed-in caller links the provider to their account.
func (s *Service) StartOAuth(ctx context.Context, a Actor, provider, invite string) (redirect, cookie string, err error) {
	if a.KeyID != "" {
		return "", "", a.Person()
	}
	p, err := s.provider(ctx, provider)
	if err != nil {
		return "", "", err
	}
	st := oauthState{State: randomToken(""), Verifier: randomToken(""), Provider: provider, LinkUser: a.UserID, Invite: invite,
		Expires: store.Now() + (10 * time.Minute).Milliseconds()}
	sum := sha256.Sum256([]byte(st.Verifier))
	q := url.Values{
		"client_id": {p.app.ClientID}, "redirect_uri": {s.callbackURL(provider)}, "response_type": {"code"}, "scope": {p.scope},
		"state": {st.State}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	return p.authURL + "?" + q.Encode(), s.seal("oauth", toJSON(st)), nil
}

func (s *Service) callbackURL(provider string) string {
	return s.Cfg.BaseURL + "/api/v1/auth/oauth/" + provider + "/callback"
}

// FinishOAuth handles the provider's redirect. It returns a session token, or
// an empty one when the provider was linked to the signed-in caller.
func (s *Service) FinishOAuth(ctx context.Context, a Actor, provider, state, code, cookie, agent string) (string, error) {
	expired := fail(400, "oauth_expired", "The sign-in was cancelled or took too long. Try again")
	raw, err := s.unseal("oauth", cookie)
	if err != nil {
		return "", expired
	}
	st := fromJSON[oauthState](raw)
	if st.State == "" || st.State != state || st.Provider != provider || st.Expires < store.Now() || code == "" {
		return "", expired
	}
	// Linking is for the person who started it, and only while signed in.
	if st.LinkUser != "" && (st.LinkUser != a.UserID || a.KeyID != "") {
		return "", expired
	}
	p, err := s.provider(ctx, provider)
	if err != nil {
		return "", err
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	form := url.Values{"client_id": {p.app.ClientID}, "client_secret": {p.app.ClientSecret}, "code": {code}, "grant_type": {"authorization_code"},
		"redirect_uri": {s.callbackURL(provider)}, "code_verifier": {st.Verifier}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := s.oauthJSON(req, &tok); err != nil || tok.AccessToken == "" {
		s.Log.Warn("sign-in through a provider failed", "provider", provider, "step", "token", "err", err)
		return "", fail(502, "oauth_failed", "The provider did not accept the sign-in")
	}
	who, err := p.identify(ctx, s, tok.AccessToken)
	if err != nil || who.Subject == "" {
		s.Log.Warn("sign-in through a provider failed", "provider", provider, "step", "profile", "err", err)
		return "", fail(502, "oauth_failed", "The provider did not return your profile")
	}
	if st.LinkUser != "" {
		return "", s.linkProvider(ctx, a, provider, who)
	}
	return s.signInWith(ctx, provider, who, st.Invite, a.IP, agent)
}

func addIdentity(ctx context.Context, q *store.Q, userID, provider string, who oauthIdentity) error {
	err := q.Insert(ctx, "identities", "id, user_id, provider, subject, email, created_at", store.NewID(), userID, provider, who.Subject, optional(who.Email), store.Now())
	if store.Conflict(err) {
		return errLinked
	}
	return err
}

var errLinked = fail(409, "already_linked", "This account is already linked")

func (s *Service) linkProvider(ctx context.Context, a Actor, provider string, who oauthIdentity) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		u, err := lockUser(ctx, q, a.UserID)
		if err != nil {
			return err
		}
		// Asking the provider takes time. A session that was ended meanwhile, such as by a
		// new password, must not leave a way back into the account.
		if err := stillSignedIn(ctx, q, a); err != nil {
			return err
		}
		var linked []struct {
			UserID  string `db:"user_id"`
			Subject string `db:"subject"`
		}
		if err := q.Select(ctx, &linked, `SELECT user_id, subject FROM identities WHERE provider = ? AND (subject = ? OR user_id = ?)`, provider, who.Subject, a.UserID); err != nil {
			return err
		}
		if len(linked) == 1 && linked[0].UserID == a.UserID && linked[0].Subject == who.Subject {
			return nil
		}
		// Taken by someone else, or the caller already has another one.
		if len(linked) > 0 {
			return errLinked
		}
		if err := addIdentity(ctx, q, u.ID, provider, who); err != nil {
			return err
		}
		if err := verifiedBy(ctx, q, &u, who); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "provider.linked", "user", u.ID, map[string]any{"provider": provider})
	})
}

// verifiedBy accepts the provider's word for the address of u.
func verifiedBy(ctx context.Context, q *store.Q, u *User, who oauthIdentity) error {
	if u.VerifiedAt != nil || !who.EmailVerified || who.Email != deref(u.Email) {
		return nil
	}
	now := store.Now()
	u.VerifiedAt = &now
	return q.Exec(ctx, `UPDATE users SET email_verified_at = ? WHERE id = ?`, now, u.ID)
}

// signInWith opens a session for the linked account. Without one, only an
// invitation to the provider's verified address creates an account.
func (s *Service) signInWith(ctx context.Context, provider string, who oauthIdentity, invite, ip, agent string) (string, error) {
	var token string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var userID string
		err := q.Get(ctx, &userID, `SELECT user_id FROM identities WHERE provider = ? AND subject = ?`, provider, who.Subject)
		if err != nil && !store.NotFound(err) {
			return err
		}
		var u User
		if err == nil {
			if u, err = lockUser(ctx, q, userID); err != nil {
				return err
			}
			// It may have been unlinked while this waited for the account.
			var linked bool
			if err := q.Get(ctx, &linked, `SELECT EXISTS (SELECT 1 FROM identities WHERE provider = ? AND subject = ? AND user_id = ?)`, provider, who.Subject, u.ID); err != nil {
				return err
			}
			if !linked {
				return errNotLinked
			}
			if u.DisabledAt != nil {
				return fail(403, "disabled", "This account is disabled")
			}
			if err := verifiedBy(ctx, q, &u, who); err != nil {
				return err
			}
			if invite != "" {
				// One that does not fit is no reason to refuse the sign-in.
				if inv, err := openInvitation(ctx, q, invite); err == nil && inv.Email == deref(u.Email) {
					if err := s.joinWorkspace(ctx, q, inv, u.ID); err != nil {
						return err
					}
				}
			}
		} else if u, err = s.joinWith(ctx, q, provider, who, invite); err != nil {
			return err
		}
		token, err = s.signIn(ctx, q, u, ip, agent)
		return err
	})
	if err == nil && token == "" {
		err = errUnverified
	}
	return token, err
}

var errNotLinked = fail(403, "not_linked", "No account is linked to this sign-in. Sign in with your password and link it in settings")

func (s *Service) joinWith(ctx context.Context, q *store.Q, provider string, who oauthIdentity, invite string) (User, error) {
	if invite == "" {
		return User{}, errNotLinked
	}
	inv, err := openInvitation(ctx, q, invite)
	if err != nil {
		return User{}, err
	}
	if !who.EmailVerified || inv.Email != who.Email {
		return User{}, fail(403, "wrong_email", "The invitation was sent to another email address")
	}
	name := []rune(firstNonEmpty(who.Name, who.Email))
	u, err := createUser(ctx, q, newUser{Name: string(name[:min(len(name), 80)]), Email: who.Email, Verified: true})
	if err != nil {
		return u, err
	}
	if err := addIdentity(ctx, q, u.ID, provider, who); err != nil {
		return u, err
	}
	return u, s.joinWorkspace(ctx, q, inv, u.ID)
}

func (s *Service) UnlinkProvider(ctx context.Context, a Actor, provider string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "users", a.UserID); err != nil {
			return err
		}
		var ways int
		if err := q.Get(ctx, &ways, `SELECT (SELECT COUNT(*) FROM passwords WHERE user_id = ?) + (SELECT COUNT(*) FROM identities WHERE user_id = ? AND provider <> ?)`, a.UserID, a.UserID, provider); err != nil {
			return err
		}
		if ways == 0 {
			return fail(409, "last_sign_in", "Set a password first, or you could not sign in again")
		}
		n, err := q.ExecN(ctx, `DELETE FROM identities WHERE user_id = ? AND provider = ?`, a.UserID, provider)
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return s.audit(ctx, q, a, "provider.unlinked", "user", a.UserID, map[string]any{"provider": provider})
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (s *Service) oauthJSON(req *http.Request, out any) error {
	req.Header.Set("Accept", "application/json")
	res, err := s.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("provider answered %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}

func (s *Service) oauthGet(ctx context.Context, target, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return s.oauthJSON(req, out)
}

func googleIdentity(ctx context.Context, s *Service, token string) (oauthIdentity, error) {
	var v struct {
		Sub, Email, Name string
		Verified         bool `json:"email_verified"`
	}
	err := s.oauthGet(ctx, "https://openidconnect.googleapis.com/v1/userinfo", token, &v)
	return oauthIdentity{v.Sub, lowerEmail(v.Email), v.Name, v.Verified}, err
}

func githubIdentity(ctx context.Context, s *Service, token string) (oauthIdentity, error) {
	var u struct {
		ID          int64
		Login, Name string
	}
	var emails []struct {
		Email             string
		Primary, Verified bool
	}
	err := errors.Join(s.oauthGet(ctx, "https://api.github.com/user", token, &u), s.oauthGet(ctx, "https://api.github.com/user/emails", token, &emails))
	if err != nil || u.ID == 0 {
		return oauthIdentity{}, errors.Join(err, errors.New("no profile"))
	}
	who := oauthIdentity{Subject: strconv.FormatInt(u.ID, 10), Name: firstNonEmpty(u.Name, u.Login)}
	for _, e := range emails {
		if e.Primary && e.Verified {
			who.Email, who.EmailVerified = lowerEmail(e.Email), true
		}
	}
	return who, nil
}

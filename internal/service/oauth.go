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

func (s *Service) provider(name string) (oauthProvider, error) {
	var p oauthProvider
	switch name {
	case "google":
		p = oauthProvider{s.Cfg.Google, "https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token", "openid email profile", googleIdentity}
	case "github":
		p = oauthProvider{s.Cfg.GitHub, "https://github.com/login/oauth/authorize", "https://github.com/login/oauth/access_token", "read:user user:email", githubIdentity}
	}
	if !p.app.Enabled() {
		return p, errNotFound
	}
	return p, nil
}

func (s *Service) Providers() []string {
	out := []string{}
	if s.Cfg.Google.Enabled() {
		out = append(out, "google")
	}
	if s.Cfg.GitHub.Enabled() {
		out = append(out, "github")
	}
	return out
}

type oauthState struct {
	State, Verifier, Provider, LinkUser, Invite string
	Expires                                     int64
}

// StartOAuth returns the provider URL and a sealed state for a short-lived
// cookie. A signed-in caller links the provider to their account.
func (s *Service) StartOAuth(a Actor, provider, invite string) (redirect, cookie string, err error) {
	p, err := s.provider(provider)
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
// an empty one when the provider was linked to a signed-in account.
func (s *Service) FinishOAuth(ctx context.Context, provider, state, code, cookie, ip, agent string) (string, error) {
	expired := fail(400, "oauth_expired", "The sign-in took too long. Try again")
	raw, err := s.unseal("oauth", cookie)
	if err != nil {
		return "", expired
	}
	st := fromJSON[oauthState](raw)
	if st.State == "" || st.State != state || st.Provider != provider || st.Expires < store.Now() || code == "" {
		return "", expired
	}
	p, err := s.provider(provider)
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
		return "", fail(502, "oauth_failed", "The provider did not accept the sign-in")
	}
	who, err := p.identify(ctx, s, tok.AccessToken)
	if err != nil || who.Subject == "" {
		return "", fail(502, "oauth_failed", "The provider did not return your profile")
	}
	return s.signInWith(ctx, provider, who, st, ip, agent)
}

func (s *Service) signInWith(ctx context.Context, provider string, who oauthIdentity, st oauthState, ip, agent string) (string, error) {
	var token string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var u User
		err := q.Get(ctx, &u, `SELECT u.* FROM identities i JOIN users u ON u.id = i.user_id WHERE i.provider = ? AND i.subject = ?`, provider, who.Subject)
		if err != nil && !store.NotFound(err) {
			return err
		}
		known := err == nil
		link := func(userID string) error {
			return q.Insert(ctx, "identities", "id, user_id, provider, subject, email, created_at", store.NewID(), userID, provider, who.Subject, optional(who.Email), store.Now())
		}
		if st.LinkUser != "" {
			if known && u.ID != st.LinkUser {
				return fail(409, "already_linked", "This account is already linked to another user")
			}
			if known {
				return nil
			}
			return link(st.LinkUser)
		}
		if !known {
			if st.Invite == "" || !who.EmailVerified {
				return fail(403, "not_linked", "No account is linked to this sign-in. Sign in with your password and link it in settings")
			}
			inv, err := openInvitation(ctx, q, st.Invite)
			if err != nil {
				return err
			}
			if !strings.EqualFold(inv.Email, who.Email) {
				return fail(403, "wrong_email", "The invitation was sent to another email address")
			}
			if u, err = createUser(ctx, q, firstNonEmpty(who.Name, who.Email), who.Email, "", "", false); err != nil {
				return err
			}
			if err := link(u.ID); err != nil {
				return err
			}
			if err := s.joinWorkspace(ctx, q, inv, u.ID); err != nil {
				return err
			}
		}
		if u.DisabledAt != nil {
			return fail(403, "disabled", "This account is disabled")
		}
		token, err = createSession(ctx, q, u.ID, ip, agent)
		return err
	})
	return token, err
}

func (s *Service) UnlinkProvider(ctx context.Context, a Actor, provider string) error {
	if err := a.person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var ways int
		if err := q.Get(ctx, &ways, `SELECT (SELECT COUNT(*) FROM passwords WHERE user_id = ?) + (SELECT COUNT(*) FROM identities WHERE user_id = ? AND provider <> ?)`, a.UserID, a.UserID, provider); err != nil {
			return err
		}
		if ways == 0 {
			return fail(409, "last_sign_in", "Set a password first, or you could not sign in again")
		}
		return q.Exec(ctx, `DELETE FROM identities WHERE user_id = ? AND provider = ?`, a.UserID, provider)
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
	return oauthIdentity{v.Sub, strings.ToLower(v.Email), v.Name, v.Verified}, err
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
			who.Email, who.EmailVerified = strings.ToLower(e.Email), true
		}
	}
	return who, nil
}

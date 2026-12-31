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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	googleIssuer     = "https://accounts.google.com"
	googleIssuerBare = "accounts.google.com"
	googleJWKSURL    = "https://www.googleapis.com/oauth2/v3/certs"
)

type googleKeySetState struct {
	mu   sync.Mutex
	keys oidc.KeySet
}

type oauthProvider struct {
	app               config.OAuthApp
	oidc              resolvedOIDC
	authURL, tokenURL string
	scope             string
	identify          func(ctx context.Context, s *Service, accessToken string) (oauthIdentity, error)
}

type oauthIdentity struct {
	Subject, Email, Name string
	EmailVerified        bool
	HostedDomain         string
}

func (s *Service) provider(ctx context.Context, name string) (oauthProvider, error) {
	v, err := s.loadSSOValues(ctx, s.DB.Q(), allSSOSettingKeys)
	if err != nil {
		return oauthProvider{}, err
	}
	sso := s.resolveSSO(v)
	switch {
	case name == googleProvider && sso.google.configured && v[googleProvider] != "false":
		return oauthProvider{app: sso.google.OAuthApp, authURL: "https://accounts.google.com/o/oauth2/v2/auth", tokenURL: "https://oauth2.googleapis.com/token", scope: "openid email profile"}, nil
	case name == githubProvider && sso.github.configured && v[githubProvider] != "false":
		return oauthProvider{app: sso.github.OAuthApp, authURL: "https://github.com/login/oauth/authorize", tokenURL: "https://github.com/login/oauth/access_token", scope: "read:user user:email", identify: githubIdentity}, nil
	case name == ownProvider && sso.oidc.configured && v[ownProvider] != "false":
		// Its addresses are asked for when they are needed, see oidc.go.
		return oauthProvider{oidc: sso.oidc}, nil
	}
	return oauthProvider{}, errNotFound
}

type oauthState struct {
	State, Verifier, Nonce, Provider, Issuer, LinkUser, Invite string
	Expires                                                    int64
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
	st := oauthState{State: randomToken(""), Verifier: randomToken(""), Nonce: randomToken(""), Provider: provider, Issuer: p.oidc.Issuer, LinkUser: a.UserID, Invite: invite,
		Expires: s.clock().Add(10 * time.Minute).UnixMilli()}
	if provider == ownProvider {
		server, err := s.oidcServer(ctx, p.oidc)
		if err != nil {
			return "", "", err
		}
		return server.start(st), s.seal("oauth", toJSON(st)), nil
	}
	sum := sha256.Sum256([]byte(st.Verifier))
	q := url.Values{
		"client_id": {p.app.ClientID}, "redirect_uri": {s.callbackURL(provider)}, "response_type": {"code"}, "scope": {p.scope},
		"state": {st.State}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	if provider == googleProvider {
		q.Set("nonce", st.Nonce)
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
	if st.State == "" || st.State != state || st.Provider != provider || st.Expires < s.clock().UnixMilli() || code == "" {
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
	var who oauthIdentity
	switch provider {
	case ownProvider:
		if st.Issuer != "" && st.Issuer != p.oidc.Issuer {
			return "", expired
		}
		who, err = s.oidcIdentity(ctx, p.oidc, st, code)
	case googleProvider:
		who, err = s.googleTokenIdentity(ctx, p, st, code)
	default:
		who, err = s.askProvider(ctx, p, provider, st, code)
	}
	if err != nil {
		return "", err
	}
	if st.LinkUser != "" {
		return "", s.linkProvider(ctx, a, provider, p.oidc.Issuer, who)
	}
	return s.signInWith(ctx, provider, p.oidc.Issuer, who, st.Invite, a.IP, agent)
}

// askProvider turns the code of the callback into the profile at Google or GitHub.
func (s *Service) askProvider(ctx context.Context, p oauthProvider, provider string, st oauthState, code string) (oauthIdentity, error) {
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	form := url.Values{"client_id": {p.app.ClientID}, "client_secret": {p.app.ClientSecret}, "code": {code}, "grant_type": {"authorization_code"},
		"redirect_uri": {s.callbackURL(provider)}, "code_verifier": {st.Verifier}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthIdentity{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := s.oauthJSON(req, &tok); err != nil || tok.AccessToken == "" {
		s.Log.Warn("sign-in through a provider failed", "provider", provider, "step", "token", "err", err)
		return oauthIdentity{}, fail(502, "oauth_failed", "The provider did not accept the sign-in")
	}
	who, err := p.identify(ctx, s, tok.AccessToken)
	if err != nil || who.Subject == "" {
		s.Log.Warn("sign-in through a provider failed", "provider", provider, "step", "profile", "err", err)
		return oauthIdentity{}, fail(502, "oauth_failed", "The provider did not return your profile")
	}
	return who, nil
}

var errLinked = fail(409, "already_linked", "This account is already linked")

func (s *Service) linkProvider(ctx context.Context, a Actor, provider, issuer string, who oauthIdentity) error {
	links := linksFor(provider, issuer)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if provider == ownProvider {
			cur, err := s.activeOIDC(ctx, q)
			if err != nil {
				return err
			}
			if !cur.configured || cur.Issuer != issuer {
				return errNotFound
			}
		}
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
		if err := q.Select(ctx, &linked, `SELECT user_id, subject FROM `+links.name+` WHERE `+links.column+` = ? AND (subject = ? OR user_id = ?)`, links.value, who.Subject, a.UserID); err != nil {
			return err
		}
		if len(linked) == 1 && linked[0].UserID == a.UserID && linked[0].Subject == who.Subject {
			return nil
		}
		// Taken by someone else, or the caller already has another one.
		if len(linked) > 0 {
			return errLinked
		}
		if err := addIdentity(ctx, q, u.ID, provider, issuer, who); err != nil {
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

// signInWith opens a session for the linked account. Without one, an invitation to the
// provider's verified address creates an account, or the own server or an allowed Google
// domain when it may.
func (s *Service) signInWith(ctx context.Context, provider, issuer string, who oauthIdentity, invite, ip, agent string) (string, error) {
	token, taken, invited, err := s.sessionWith(ctx, provider, issuer, who, invite, ip, agent)
	if taken {
		// The same person can come twice at the same moment. Then the other one has
		// made the account and its link, which is there now.
		token, taken, invited, err = s.sessionWith(ctx, provider, issuer, who, invite, ip, agent)
	}
	if taken && (provider == ownProvider || (provider == googleProvider && !invited)) {
		// It must not say which addresses have an account.
		err = errNotLinked
	}
	return token, err
}

// sessionWith is one try of signInWith. taken says that a new account could not be
// made, because its address or link belongs to one that exists.
func (s *Service) sessionWith(ctx context.Context, provider, issuer string, who oauthIdentity, invite, ip, agent string) (token string, taken, invited bool, err error) {
	links := linksFor(provider, issuer)
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		var curOIDC resolvedOIDC
		if provider == ownProvider {
			curOIDC, err = s.activeOIDC(ctx, q)
			if err != nil {
				return err
			}
			if !curOIDC.configured || curOIDC.Issuer != issuer {
				return errNotFound
			}
		}
		var userID string
		err := q.Get(ctx, &userID, `SELECT user_id FROM `+links.name+` WHERE `+links.column+` = ? AND subject = ?`, links.value, who.Subject)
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
			if err := q.Get(ctx, &linked, `SELECT EXISTS (SELECT 1 FROM `+links.name+` WHERE `+links.column+` = ? AND subject = ? AND user_id = ?)`, links.value, who.Subject, u.ID); err != nil {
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
		} else if u, invited, err = s.joinWith(ctx, q, provider, curOIDC, who, invite); err != nil {
			_, code, _ := StatusOf(err)
			taken = oneOf(code, "exists", "already_linked")
			return err
		}
		token, err = s.signIn(ctx, q, u, ip, agent)
		return err
	})
	if err == nil && token == "" {
		err = errUnverified
	}
	return token, taken, invited, err
}

var errNotLinked = fail(403, "not_linked", "No account is linked to this sign-in. Sign in with your password and link it in settings")

func (s *Service) joinWith(ctx context.Context, q *store.Q, provider string, oidcCfg resolvedOIDC, who oauthIdentity, invite string) (User, bool, error) {
	inv, err := Invitation{}, errNotLinked
	if invite != "" {
		inv, err = openInvitation(ctx, q, invite)
		if err == nil && (!who.EmailVerified || inv.Email != who.Email) {
			err = fail(403, "wrong_email", "The invitation was sent to another email address")
		}
	}
	invited := err == nil
	if !invited {
		if status, _, _ := StatusOf(err); status >= 500 {
			return User{}, false, err
		}
		switch provider {
		case ownProvider:
			if !who.EmailVerified {
				s.warnUnverified(oidcCfg, who)
				return User{}, false, errNotLinked
			}
			if set, failure := s.settings(ctx, q); failure != nil {
				return User{}, false, failure
			} else if !set.OIDCJoin {
				return User{}, false, err
			}
		case googleProvider:
			set, failure := s.settings(ctx, q)
			if failure != nil {
				return User{}, false, failure
			}
			if !who.EmailVerified || who.Email == "" || who.HostedDomain == "" || !slices.Contains(set.GoogleDomains, who.HostedDomain) {
				return User{}, false, err
			}
		default:
			return User{}, false, err
		}
	}
	name := []rune(firstNonEmpty(who.Name, who.Email))
	u, err := createUser(ctx, q, newUser{Name: string(name[:min(len(name), 80)]), Email: who.Email, Verified: true, SeenVersion: s.newsVersion()})
	if err != nil {
		return u, invited, err
	}
	if err := addIdentity(ctx, q, u.ID, provider, oidcCfg.Issuer, who); err != nil {
		return u, invited, err
	}
	if !invited {
		return u, false, nil
	}
	return u, true, s.joinWorkspace(ctx, q, inv, u.ID)
}

func (s *Service) UnlinkProvider(ctx context.Context, a Actor, provider string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		curOIDC, err := s.activeOIDC(ctx, q)
		if err != nil {
			return err
		}
		links := linksFor(provider, curOIDC.Issuer)
		if err := q.Lock(ctx, "users", a.UserID); err != nil {
			return err
		}
		var passwords int
		if err := q.Get(ctx, &passwords, `SELECT COUNT(*) FROM passwords WHERE user_id = ?`, a.UserID); err != nil {
			return err
		}
		linked, err := s.providersOf(ctx, q, a.UserID)
		if err != nil {
			return err
		}
		if passwords == 0 && !slices.ContainsFunc(linked[a.UserID], func(other string) bool { return other != provider }) {
			return fail(409, "last_sign_in", "Set a password first, or you could not sign in again")
		}
		n, err := q.ExecN(ctx, `DELETE FROM `+links.name+` WHERE user_id = ? AND `+links.column+` = ?`, a.UserID, links.value)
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

func (s *Service) googleKeySet(ctx context.Context) oidc.KeySet {
	s.googleKeys.mu.Lock()
	defer s.googleKeys.mu.Unlock()
	if s.googleKeys.keys == nil {
		client := s.oidcHTTP(true)
		client.Transport = onlyGood{client.Transport}
		s.googleKeys.keys = oidc.NewRemoteKeySet(oidc.ClientContext(context.WithoutCancel(ctx), client), googleJWKSURL)
	}
	return s.googleKeys.keys
}

func (s *Service) googleFailed(step string, err error) {
	s.Log.Warn("sign-in through a provider failed", "provider", googleProvider, "step", step, "problem", oidcKind(err))
}

func (s *Service) googleTokenIdentity(ctx context.Context, p oauthProvider, st oauthState, code string) (oauthIdentity, error) {
	refused := fail(502, "oauth_failed", "The provider did not accept the sign-in")
	form := url.Values{
		"client_id":     {p.app.ClientID},
		"client_secret": {p.app.ClientSecret},
		"code":          {code},
		"grant_type":    {"authorization_code"},
		"redirect_uri":  {s.callbackURL(googleProvider)},
		"code_verifier": {st.Verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthIdentity{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := s.oidcHTTP(true).Do(req)
	if ctx.Err() != nil {
		return oauthIdentity{}, ctx.Err()
	}
	if err != nil {
		s.googleFailed("token", err)
		return oauthIdentity{}, refused
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		s.googleFailed("token", oidcProblem("it answered "+strconv.Itoa(res.StatusCode)))
		return oauthIdentity{}, refused
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxOIDCAnswer)).Decode(&tok); err != nil {
		s.googleFailed("token", oidcProblem("the answer cannot be read"))
		return oauthIdentity{}, refused
	}
	if tok.IDToken == "" {
		s.googleFailed("token", oidcProblem("the answer has no ID token"))
		return oauthIdentity{}, refused
	}
	keys := &askedKeys{KeySet: s.googleKeySet(ctx)}
	// Google permits both "https://accounts.google.com" and legacy "accounts.google.com" as iss;
	// verify id.Issuer strictly against those two values below.
	id, err := oidc.NewVerifier(googleIssuer, keys, &oidc.Config{
		ClientID:             p.app.ClientID,
		SupportedSigningAlgs: asymmetricOIDCAlgs,
		SkipIssuerCheck:      true,
		Now:                  s.clock,
	}).Verify(ctx, tok.IDToken)
	if ctx.Err() != nil {
		return oauthIdentity{}, ctx.Err()
	}
	if _, silent := errors.AsType[*url.Error](keys.err); silent {
		s.googleFailed("keys", keys.err)
		return oauthIdentity{}, oidcUnreachable("Google")
	}
	if err != nil {
		s.googleFailed("id token", err)
		return oauthIdentity{}, refused
	}
	var c struct {
		Party         string `json:"azp"`
		Email         string `json:"email"`
		EmailVerified yes    `json:"email_verified"`
		Name          string `json:"name"`
		HostedDomain  string `json:"hd"`
	}
	switch {
	case !oneOf(id.Issuer, googleIssuer, googleIssuerBare):
		err = oidcProblem("it was issued by another server")
	case st.Nonce == "" || id.Nonce != st.Nonce:
		err = oidcProblem("it belongs to another sign-in")
	case id.Claims(&c) != nil:
		err = oidcProblem("its name or address cannot be read")
	case c.Party != "" && c.Party != p.app.ClientID:
		err = oidcProblem("it was made for another client")
	case id.Subject == "" || len(id.Subject) > 255 || strings.ContainsRune(id.Subject, 0):
		err = oidcProblem("it does not say who signed in")
	}
	if err != nil {
		s.googleFailed("id token", err)
		return oauthIdentity{}, refused
	}
	who := oauthIdentity{
		Subject:       id.Subject,
		Email:         c.Email,
		Name:          c.Name,
		EmailVerified: bool(c.EmailVerified),
		HostedDomain:  lowerDomainClaim(c.HostedDomain),
	}
	if who.Email, err = normalEmail(who.Email); err != nil {
		who.Email, who.EmailVerified = "", false
	}
	return who, nil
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

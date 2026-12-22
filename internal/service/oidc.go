package service

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
)

// ownProvider is the name of the OpenID Connect server that this installation is set
// up with, beside google and github.
const ownProvider = "oidc"

const (
	// discoveryLifetime is how long what the server says about itself is used.
	discoveryLifetime = time.Hour
	// discoveryPause is the wait after a failure while there is still an old answer.
	discoveryPause = time.Minute
	// maxOIDCAnswer is far more than any key set or profile.
	maxOIDCAnswer = 1 << 20
)

// oidcState is what is known about the server.
type oidcState struct {
	mu     sync.Mutex
	server *oidcServer
	next   time.Time
	// warned is for the hint about addresses, once per start.
	warned sync.Once
}

type oidcServer struct {
	provider *oidc.Provider
	oauth    oauth2.Config
}

// start returns the address where the person signs in.
func (o *oidcServer) start(st oauthState) string {
	return o.oauth.AuthCodeURL(st.State, oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier))
}

// oidcHTTP is s.HTTP for calls to the server. Only questions follow a redirect, never
// the call with the secret, and none leads to an address that is not safe.
func (s *Service) oidcHTTP() *http.Client {
	c := *s.HTTP
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Jar, c.Transport = nil, shortAnswers{base}
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if via[0].Method != http.MethodGet || !config.SafeAddress(r.URL) || len(via) > 5 {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return &c
}

// shortAnswers ends an answer that is too long, which then cannot be read.
type shortAnswers struct{ base http.RoundTripper }

func (t shortAnswers) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	res.Body = struct {
		io.Reader
		io.Closer
	}{io.LimitReader(res.Body, maxOIDCAnswer), res.Body}
	return res, nil
}

// oidcServer reads what the server says about itself, at the first sign-in and then
// every hour. While that fails, the old answer is used.
func (s *Service) oidcServer(ctx context.Context) (*oidcServer, error) {
	s.oidc.mu.Lock()
	known, next := s.oidc.server, s.oidc.next
	s.oidc.mu.Unlock()
	now := s.clock()
	if known != nil && now.Before(next) {
		return known, nil
	}
	// Not under the lock, so that nobody waits for more than one slow answer.
	fresh, err := s.discover(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		s.oidcFailed("discovery", err)
	}
	s.oidc.mu.Lock()
	defer s.oidc.mu.Unlock()
	switch {
	case err == nil:
		s.oidc.server, s.oidc.next = fresh, now.Add(discoveryLifetime)
		return fresh, nil
	case known == nil:
		return nil, s.oidcUnreachable()
	case s.oidc.server == known:
		s.oidc.next = now.Add(discoveryPause)
	}
	return known, nil
}

func (s *Service) discover(ctx context.Context) (*oidcServer, error) {
	set := s.Cfg.OIDC
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, s.oidcHTTP()), set.Issuer)
	if err != nil {
		return nil, err
	}
	var said struct {
		Authorize string   `json:"authorization_endpoint"`
		Token     string   `json:"token_endpoint"`
		Keys      string   `json:"jwks_uri"`
		UserInfo  string   `json:"userinfo_endpoint"`
		Methods   []string `json:"token_endpoint_auth_methods_supported"`
	}
	if err := p.Claims(&said); err != nil {
		return nil, err
	}
	for _, x := range []struct{ name, address string }{
		{"authorization_endpoint", said.Authorize}, {"token_endpoint", said.Token}, {"jwks_uri", said.Keys}, {"userinfo_endpoint", said.UserInfo},
	} {
		if x.address == "" && x.name == "userinfo_endpoint" {
			continue
		}
		if u, err := url.Parse(x.address); err != nil || !config.SafeAddress(u) {
			return nil, oidcProblem("its " + x.name + " is missing or has no https")
		}
	}
	endpoint := p.Endpoint()
	// The header is the rule. Trying one way after the other would use up the code.
	endpoint.AuthStyle = oauth2.AuthStyleInHeader
	if slices.Contains(said.Methods, "client_secret_post") && !slices.Contains(said.Methods, "client_secret_basic") {
		endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	return &oidcServer{p, oauth2.Config{ClientID: set.ClientID, ClientSecret: set.ClientSecret, Endpoint: endpoint,
		RedirectURL: s.callbackURL(ownProvider), Scopes: []string{oidc.ScopeOpenID, oidc.ScopeProfile, oidc.ScopeEmail}}}, nil
}

// oidcClaims are what an ID token says besides what the library reads.
type oidcClaims struct {
	Party         string `json:"azp"`
	Email         string `json:"email"`
	EmailVerified yes    `json:"email_verified"`
	Name          string `json:"name"`
}

// yes is true only for true, which some servers write as a string.
type yes bool

func (y *yes) UnmarshalJSON(b []byte) error {
	*y = string(b) == "true" || string(b) == `"true"`
	return nil
}

// oidcIdentity turns the code of the callback into who signed in. Nobody is known
// without an ID token that passed every check of OpenID Connect Core 3.1.3.7.
func (s *Service) oidcIdentity(ctx context.Context, st oauthState, code string) (oauthIdentity, error) {
	refused := fail(502, "oauth_failed", "The provider did not accept the sign-in")
	server, err := s.oidcServer(ctx)
	if err != nil {
		return oauthIdentity{}, err
	}
	ctx = oidc.ClientContext(ctx, s.oidcHTTP())
	tok, err := server.oauth.Exchange(ctx, code, oauth2.VerifierOption(st.Verifier))
	if ctx.Err() != nil {
		return oauthIdentity{}, ctx.Err()
	}
	if err != nil {
		s.oidcFailed("token", err)
		if _, silent := errors.AsType[*url.Error](err); silent {
			return oauthIdentity{}, s.oidcUnreachable()
		}
		return oauthIdentity{}, refused
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		s.oidcFailed("token", oidcProblem("the answer has no ID token"))
		return oauthIdentity{}, refused
	}
	id, err := server.provider.Verifier(&oidc.Config{ClientID: s.Cfg.OIDC.ClientID, Now: s.clock}).Verify(ctx, raw)
	if err != nil {
		s.oidcFailed("id token", err)
		return oauthIdentity{}, refused
	}
	// The library leaves the nonce and the authorized party to its caller.
	var c oidcClaims
	switch {
	case st.Nonce == "" || id.Nonce != st.Nonce:
		err = oidcProblem("it belongs to another sign-in")
	case id.Claims(&c) != nil:
		err = oidcProblem("its name or address cannot be read")
	case c.Party != "" && c.Party != s.Cfg.OIDC.ClientID:
		err = oidcProblem("it was made for another client")
	case id.Subject == "" || len(id.Subject) > 255 || strings.ContainsRune(id.Subject, 0):
		err = oidcProblem("it does not say who signed in")
	}
	if err != nil {
		s.oidcFailed("id token", err)
		return oauthIdentity{}, refused
	}
	who := oauthIdentity{Subject: id.Subject, Email: c.Email, Name: c.Name, EmailVerified: bool(c.EmailVerified)}
	if who.Email == "" && server.provider.UserInfoEndpoint() != "" {
		who = s.withUserInfo(ctx, server, tok, who)
	}
	if who.Email, err = normalEmail(who.Email); err != nil {
		who.Email, who.EmailVerified = "", false
	}
	who.EmailVerified = who.EmailVerified || s.Cfg.OIDC.TrustEmail && who.Email != ""
	return who, nil
}

// withUserInfo asks for the address that the ID token does not have. Without a usable
// answer the person is still known, but has no address.
func (s *Service) withUserInfo(ctx context.Context, server *oidcServer, tok *oauth2.Token, who oauthIdentity) oauthIdentity {
	info, err := server.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
	var c oidcClaims
	switch {
	case err != nil:
	case info.Subject != who.Subject:
		err = oidcProblem("the answer is about somebody else")
	case info.Claims(&c) != nil:
		err = oidcProblem("the answer cannot be read")
	}
	if err != nil {
		s.oidcFailed("user info", err)
		return who
	}
	// Whether an address is verified counts only from where the address is.
	who.Email, who.EmailVerified, who.Name = c.Email, bool(c.EmailVerified), firstNonEmpty(who.Name, c.Name)
	return who
}

func (s *Service) oidcUnreachable() error {
	return fail(502, "oauth_unreachable", s.Cfg.OIDC.Name+" cannot be reached right now. You can sign in with your password")
}

// warnUnverified tells the administrator why nobody new gets in, which the refusal
// that the person sees does not say.
func (s *Service) warnUnverified(who oauthIdentity) {
	s.oidc.warned.Do(func() {
		if who.Email == "" {
			s.Log.Warn("the sign-in server gives no email address, so nobody gets a new account through it", "name", s.Cfg.OIDC.Name)
			return
		}
		s.Log.Warn(s.Cfg.OIDC.Name + " does not say that addresses are verified; see KURA_OIDC_TRUST_EMAIL")
	})
}

// oidcProblem is a failure in our own words, which can be logged.
type oidcProblem string

func (p oidcProblem) Error() string { return string(p) }

// oidcFailed logs the step and the kind of a failure. The errors of the library can
// have the answer of the server in them, so they are never written themselves.
func (s *Service) oidcFailed(step string, err error) {
	if m, ok := errors.AsType[*oidc.IssuerMismatchError](err); ok {
		s.Log.Warn("the sign-in server calls itself something else than KURA_OIDC_ISSUER", "kura_oidc_issuer", m.Provided, "server", m.Discovered)
		return
	}
	s.Log.Warn("sign-in through a provider failed", "provider", ownProvider, "step", step, "problem", oidcKind(err))
}

func oidcKind(err error) string {
	if p, ok := errors.AsType[oidcProblem](err); ok {
		return string(p)
	}
	if e, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		// These are the words of the standard. Anything else could be more than a word.
		if oneOf(e.ErrorCode, "invalid_request", "invalid_client", "invalid_grant", "unauthorized_client", "unsupported_grant_type", "invalid_scope") {
			return e.ErrorCode
		}
		return "it answered " + strconv.Itoa(e.Response.StatusCode)
	}
	if _, ok := errors.AsType[*oidc.TokenExpiredError](err); ok {
		return "expired; is the clock right on both servers?"
	}
	if e, ok := errors.AsType[*url.Error](err); ok {
		if e.Timeout() {
			return "no answer in time"
		}
		if _, ok := errors.AsType[*net.DNSError](err); ok {
			return "the name of the server is not known"
		}
		if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
			return "its certificate is not trusted"
		}
		return "no answer"
	}
	return "the answer was not accepted"
}

// Links between accounts and providers. Those to the own server have a table of their
// own, because they belong to its address. All that is asked or changed about links
// goes through these functions, so that none of them forgets a table.

type linkTable struct {
	name string
	// column is where the value stands that says which provider a link is for.
	column, value string
}

func (s *Service) links(provider string) linkTable {
	if provider == ownProvider {
		return linkTable{"oidc_identities", "issuer", s.Cfg.OIDC.Issuer}
	}
	return linkTable{"identities", "provider", provider}
}

func (s *Service) addIdentity(ctx context.Context, q *store.Q, userID, provider string, who oauthIdentity) error {
	t := s.links(provider)
	if provider == ownProvider {
		// One link for a person. That of a former server counts no more.
		if err := q.Exec(ctx, `DELETE FROM oidc_identities WHERE user_id = ? AND issuer <> ?`, userID, t.value); err != nil {
			return err
		}
	}
	err := q.Insert(ctx, t.name, "id, user_id, "+t.column+", subject, email, created_at", store.NewID(), userID, t.value, who.Subject, optional(who.Email), store.Now())
	if store.Conflict(err) {
		return errLinked
	}
	return err
}

// providersOf lists the providers of one person, or of all when userID is empty. A
// link to a former server is no way in, so it is not among them.
func (s *Service) providersOf(ctx context.Context, q *store.Q, userID string) (map[string][]string, error) {
	var rows []struct {
		UserID   string `db:"user_id"`
		Provider string `db:"provider"`
	}
	query, args := `SELECT user_id, provider FROM (SELECT user_id, provider FROM identities
		UNION ALL SELECT user_id, 'oidc' AS provider FROM oidc_identities WHERE issuer = ?) l`, []any{s.Cfg.OIDC.Issuer}
	if userID != "" {
		query, args = query+` WHERE user_id = ?`, append(args, userID)
	}
	if err := q.Select(ctx, &rows, query+` ORDER BY provider`, args...); err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, r := range rows {
		out[r.UserID] = append(out[r.UserID], r.Provider)
	}
	return out, nil
}

// dropLinks unlinks every provider, also those of a former server.
func dropLinks(ctx context.Context, q *store.Q, userID string) error {
	for _, table := range []string{"identities", "oidc_identities"} {
		if err := q.Exec(ctx, "DELETE FROM "+table+" WHERE user_id = ?", userID); err != nil {
			return err
		}
	}
	return nil
}

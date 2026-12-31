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
	"github.com/emresimseeek/kura/internal/webhook"
)

// ownProvider is the name of the OpenID Connect server that this installation is set
// up with, beside google and github.
const ownProvider = "oidc"

const (
	// discoveryLifetime is how long what the server says about itself is used.
	discoveryLifetime = time.Hour
	// discoveryPause is the wait after a failure while there is still an old answer.
	discoveryPause = time.Minute
	// firstPause is the wait without one. Nobody can sign in there meanwhile, so it is short.
	firstPause = 10 * time.Second
	// maxOIDCAnswer is far more than any key set or profile.
	maxOIDCAnswer = 1 << 20
)

// oidcState is what is known about the server.
type oidcState struct {
	mu     sync.Mutex
	key    [32]byte
	hasKey bool
	gen    uint64
	server *oidcServer
	// next is when the server is asked again, after a good answer or a failure.
	next time.Time
	// asking is the question that is on its way. Everybody who comes meanwhile shares it.
	asking *discovery
	// warned is for the hint about addresses, once per configuration.
	warned bool
}

// discovery is one question to the server. Once done is closed, server is what counts
// now, or nil when nothing is known.
type discovery struct {
	gen    uint64
	done   chan struct{}
	server *oidcServer
}

type oidcServer struct {
	provider *oidc.Provider
	oauth    oauth2.Config
	keys     oidc.KeySet
	// algorithms are those that the server signs with and that need its keys.
	algorithms []string
}

// start returns the address where the person signs in.
func (o *oidcServer) start(st oauthState) string {
	return o.oauth.AuthCodeURL(st.State, oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier))
}

// oidcHTTP returns the HTTP client for calls to the server. Only questions
// follow a redirect, never the call with the secret, and none leads to an
// address that is not allowed. Screen-configured issuers follow the stricter
// address rules for URLs entered by people.
func (s *Service) oidcHTTP(fromEnv bool) *http.Client {
	var c http.Client
	if fromEnv || (s.HTTP != nil && s.HTTP.Transport != nil) {
		c = *s.HTTP
	} else {
		c = *webhook.NewClient(false)
		if s.HTTP != nil && s.HTTP.Timeout > 0 {
			c.Timeout = s.HTTP.Timeout
		}
	}
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Jar, c.Transport = nil, shortAnswers{base}
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if via[0].Method != http.MethodGet || len(via) > 5 {
			return http.ErrUseLastResponse
		}
		if fromEnv {
			if !config.SafeAddress(r.URL) {
				return http.ErrUseLastResponse
			}
			return nil
		}
		if !allowedEnteredAddress(r.URL) {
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

func (s *Service) cacheOIDCDiscovery(cfg config.OIDC, server *oidcServer) {
	fp := oidcFingerprint(cfg)
	s.oidc.mu.Lock()
	defer s.oidc.mu.Unlock()
	s.oidc.key, s.oidc.hasKey = fp, true
	s.oidc.gen++
	s.oidc.server = server
	s.oidc.next = s.clock().Add(discoveryLifetime)
	s.oidc.asking = nil
	s.oidc.warned = false
}

func (s *Service) clearOIDCDiscovery() {
	s.oidc.mu.Lock()
	defer s.oidc.mu.Unlock()
	s.oidc.key, s.oidc.hasKey = [32]byte{}, false
	s.oidc.gen++
	s.oidc.server = nil
	s.oidc.next = time.Time{}
	s.oidc.asking = nil
	s.oidc.warned = false
}

// oidcServer reads what the server says about itself, at the first sign-in and then
// every hour. While that fails, the old answer is used. There is never more than one
// question on its way, and none for a while after a failure, so nobody can tie up
// connections by asking for a sign-in again and again.
func (s *Service) oidcServer(ctx context.Context, cfg resolvedOIDC) (*oidcServer, error) {
	fp := oidcFingerprint(cfg.OIDC)
	s.oidc.mu.Lock()
	if !s.oidc.hasKey || s.oidc.key != fp {
		s.oidc.key, s.oidc.hasKey = fp, true
		s.oidc.gen++
		s.oidc.server, s.oidc.next, s.oidc.asking, s.oidc.warned = nil, time.Time{}, nil, false
	}
	server, asking, gen := s.oidc.server, s.oidc.asking, s.oidc.gen
	if s.clock().Before(s.oidc.next) {
		s.oidc.mu.Unlock()
		if server == nil {
			return nil, oidcUnreachable(cfg.Title())
		}
		return server, nil
	}
	if asking == nil {
		asking = &discovery{gen: gen, done: make(chan struct{})}
		s.oidc.asking = asking
		// The others still wait when the one who came first leaves.
		go s.ask(context.WithoutCancel(ctx), asking, cfg)
	}
	s.oidc.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-asking.done:
	}
	if asking.server == nil {
		return nil, oidcUnreachable(cfg.Title())
	}
	return asking.server, nil
}

// ask ends with the time limit of s.HTTP at the latest.
func (s *Service) ask(ctx context.Context, asking *discovery, cfg resolvedOIDC) {
	fresh, err := s.discover(ctx, cfg.OIDC, cfg.fromEnv())
	if err != nil {
		s.oidcFailed("discovery", err, cfg.fromEnv())
	}
	s.oidc.mu.Lock()
	defer s.oidc.mu.Unlock()
	if s.oidc.gen != asking.gen {
		asking.server = nil
		close(asking.done)
		return
	}
	pause := discoveryLifetime
	switch {
	case err == nil:
		s.oidc.server = fresh
	case s.oidc.server == nil:
		pause = firstPause
	default:
		pause = discoveryPause
	}
	s.oidc.next, s.oidc.asking = s.clock().Add(pause), nil
	asking.server = s.oidc.server
	close(asking.done)
}

var asymmetricOIDCAlgs = []string{
	oidc.RS256, oidc.RS384, oidc.RS512,
	oidc.ES256, oidc.ES384, oidc.ES512,
	oidc.PS256, oidc.PS384, oidc.PS512,
	oidc.EdDSA,
}

func (s *Service) discover(ctx context.Context, cfg config.OIDC, fromEnv bool) (*oidcServer, error) {
	client := s.oidcHTTP(fromEnv)
	discoverClient := *client
	discoverClient.Transport = onlyGood{client.Transport}
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, &discoverClient), cfg.Issuer)
	if err != nil {
		return nil, err
	}
	var said struct {
		Authorize string   `json:"authorization_endpoint"`
		Token     string   `json:"token_endpoint"`
		Keys      string   `json:"jwks_uri"`
		UserInfo  string   `json:"userinfo_endpoint"`
		Methods   []string `json:"token_endpoint_auth_methods_supported"`
		Signs     []string `json:"id_token_signing_alg_values_supported"`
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
		u, err := url.Parse(x.address)
		if fromEnv {
			if err != nil || !config.SafeAddress(u) {
				return nil, oidcProblem("its " + x.name + " is missing or has no https")
			}
		} else if err != nil || !allowedEnteredAddress(u) {
			return nil, oidcProblem("its " + x.name + " is missing or not allowed")
		}
	}
	endpoint := p.Endpoint()
	// The header is the rule. Trying one way after the other would use up the code.
	endpoint.AuthStyle = oauth2.AuthStyleInHeader
	if slices.Contains(said.Methods, "client_secret_post") && !slices.Contains(said.Methods, "client_secret_basic") {
		endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	// An algorithm with a shared secret, or none, is never accepted.
	hadSigns := len(said.Signs) > 0
	algorithms := slices.DeleteFunc(said.Signs, func(a string) bool {
		return !slices.Contains(asymmetricOIDCAlgs, a)
	})
	if hadSigns && len(algorithms) == 0 {
		return nil, oidcProblem("it does not support an asymmetric signing algorithm")
	}
	forKeys := *client
	forKeys.Transport = onlyGood{client.Transport}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.WithoutCancel(ctx), &forKeys), said.Keys)
	return &oidcServer{keys: keys, algorithms: algorithms, provider: p, oauth: oauth2.Config{ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, Endpoint: endpoint,
		RedirectURL: s.callbackURL(ownProvider), Scopes: []string{oidc.ScopeOpenID, oidc.ScopeProfile, oidc.ScopeEmail}}}, nil
}

// onlyGood makes an error of an answer such as 503, for what is of no use without one.
type onlyGood struct{ base http.RoundTripper }

func (t onlyGood) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(r)
	if err == nil && res.StatusCode >= http.StatusBadRequest {
		res.Body.Close()
		return nil, oidcProblem("it answered " + strconv.Itoa(res.StatusCode))
	}
	return res, err
}

// askedKeys remembers why a signature was not accepted. The verifier only tells it as
// text, and keys that nobody could fetch are no fault of the token.
type askedKeys struct {
	oidc.KeySet
	err error
}

func (k *askedKeys) VerifySignature(ctx context.Context, token string) ([]byte, error) {
	payload, err := k.KeySet.VerifySignature(ctx, token)
	k.err = err
	return payload, err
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
func (s *Service) oidcIdentity(ctx context.Context, cfg resolvedOIDC, st oauthState, code string) (oauthIdentity, error) {
	refused := fail(502, "oauth_failed", "The provider did not accept the sign-in")
	server, err := s.oidcServer(ctx, cfg)
	if err != nil {
		return oauthIdentity{}, err
	}
	ctx = oidc.ClientContext(ctx, s.oidcHTTP(cfg.fromEnv()))
	tok, err := server.oauth.Exchange(ctx, code, oauth2.VerifierOption(st.Verifier))
	if ctx.Err() != nil {
		return oauthIdentity{}, ctx.Err()
	}
	if err != nil {
		s.oidcFailed("token", err, cfg.fromEnv())
		if _, silent := errors.AsType[*url.Error](err); silent {
			return oauthIdentity{}, oidcUnreachable(cfg.Title())
		}
		return oauthIdentity{}, refused
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		s.oidcFailed("token", oidcProblem("the answer has no ID token"), cfg.fromEnv())
		return oauthIdentity{}, refused
	}
	keys := &askedKeys{KeySet: server.keys}
	id, err := oidc.NewVerifier(cfg.Issuer, keys, &oidc.Config{ClientID: cfg.ClientID, SupportedSigningAlgs: server.algorithms, Now: s.clock}).Verify(ctx, raw)
	if ctx.Err() != nil {
		return oauthIdentity{}, ctx.Err()
	}
	if _, silent := errors.AsType[*url.Error](keys.err); silent {
		s.oidcFailed("keys", keys.err, cfg.fromEnv())
		return oauthIdentity{}, oidcUnreachable(cfg.Title())
	}
	if err != nil {
		s.oidcFailed("id token", err, cfg.fromEnv())
		return oauthIdentity{}, refused
	}
	// The library leaves the nonce and the authorized party to its caller.
	var c oidcClaims
	switch {
	case st.Nonce == "" || id.Nonce != st.Nonce:
		err = oidcProblem("it belongs to another sign-in")
	case id.Claims(&c) != nil:
		err = oidcProblem("its name or address cannot be read")
	case c.Party != "" && c.Party != cfg.ClientID:
		err = oidcProblem("it was made for another client")
	case id.Subject == "" || len(id.Subject) > 255 || strings.ContainsRune(id.Subject, 0):
		err = oidcProblem("it does not say who signed in")
	}
	if err != nil {
		s.oidcFailed("id token", err, cfg.fromEnv())
		return oauthIdentity{}, refused
	}
	who := oauthIdentity{Subject: id.Subject, Email: c.Email, Name: c.Name, EmailVerified: bool(c.EmailVerified)}
	if who.Email == "" && server.provider.UserInfoEndpoint() != "" {
		who = s.withUserInfo(ctx, server, tok, cfg.fromEnv(), who)
	}
	if who.Email, err = normalEmail(who.Email); err != nil {
		who.Email, who.EmailVerified = "", false
	}
	who.EmailVerified = who.EmailVerified || cfg.TrustEmail && who.Email != ""
	return who, nil
}

// withUserInfo asks for the address that the ID token does not have. Without a usable
// answer the person is still known, but has no address.
func (s *Service) withUserInfo(ctx context.Context, server *oidcServer, tok *oauth2.Token, fromEnv bool, who oauthIdentity) oauthIdentity {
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
		s.oidcFailed("user info", err, fromEnv)
		return who
	}
	// Whether an address is verified counts only from where the address is.
	who.Email, who.EmailVerified, who.Name = c.Email, bool(c.EmailVerified), firstNonEmpty(who.Name, c.Name)
	return who
}

func oidcUnreachable(title string) error {
	return fail(502, "oauth_unreachable", title+" cannot be reached right now. You can sign in with your password")
}

// warnUnverified tells the administrator why nobody new gets in, which the refusal
// that the person sees does not say.
func (s *Service) warnUnverified(cfg resolvedOIDC, who oauthIdentity) {
	s.oidc.mu.Lock()
	if s.oidc.warned {
		s.oidc.mu.Unlock()
		return
	}
	s.oidc.warned = true
	s.oidc.mu.Unlock()
	if who.Email == "" {
		s.Log.Warn("the sign-in server gives no email address, so nobody gets a new account through it", "name", cfg.Title())
		return
	}
	if cfg.fromEnv() {
		s.Log.Warn(cfg.Title() + " does not say that addresses are verified; see KURA_OIDC_TRUST_EMAIL")
		return
	}
	s.Log.Warn(cfg.Title() + " does not say that addresses are verified; enable Trust email addresses in administration settings")
}

// oidcProblem is a failure in our own words, which can be logged.
type oidcProblem string

func (p oidcProblem) Error() string { return string(p) }

// oidcFailed logs the step and the kind of a failure. The errors of the library can
// have the answer of the server in them, so they are never written themselves.
func (s *Service) oidcFailed(step string, err error, fromEnv bool) {
	if m, ok := errors.AsType[*oidc.IssuerMismatchError](err); ok {
		if fromEnv {
			s.Log.Warn("the sign-in server calls itself something else than KURA_OIDC_ISSUER", "kura_oidc_issuer", m.Provided, "server", m.Discovered)
			return
		}
		s.Log.Warn("the sign-in server calls itself something else than the configured issuer", "issuer", m.Provided, "server", cleanReportedIssuer(m.Discovered))
		return
	}
	s.Log.Warn("sign-in through a provider failed", "provider", ownProvider, "step", step, "problem", oidcKind(err))
}

func oidcKind(err error) string {
	if p, ok := errors.AsType[oidcProblem](err); ok {
		return string(p)
	}
	if errors.Is(err, webhook.ErrBlockedAddress) {
		return "this address is not allowed"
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

func linksFor(provider, issuer string) linkTable {
	if provider == ownProvider {
		return linkTable{"oidc_identities", "issuer", issuer}
	}
	return linkTable{"identities", "provider", provider}
}

func addIdentity(ctx context.Context, q *store.Q, userID, provider, issuer string, who oauthIdentity) error {
	t := linksFor(provider, issuer)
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
	cfg, err := s.activeOIDC(ctx, q)
	if err != nil {
		return nil, err
	}
	issuer := ""
	if cfg.configured {
		issuer = cfg.Issuer
	}
	var rows []struct {
		UserID   string `db:"user_id"`
		Provider string `db:"provider"`
	}
	query, args := `SELECT user_id, provider FROM (SELECT user_id, provider FROM identities
		UNION ALL SELECT user_id, 'oidc' AS provider FROM oidc_identities WHERE issuer = ?) l`, []any{issuer}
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

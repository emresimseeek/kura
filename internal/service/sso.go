package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/webhook"
)

const (
	googleProvider = "google"
	githubProvider = "github"

	sourceNone = "none"
	sourceEnv  = "env"
	sourceDB   = "db"

	settingAuthGoogleConfig  = "auth_google_config"
	settingAuthGoogleSecret  = "auth_google_secret"
	settingAuthGoogleDomains = "auth_google_domains"
	settingAuthGitHubConfig  = "auth_github_config"
	settingAuthGitHubSecret  = "auth_github_secret"
	settingAuthOIDCConfig    = "auth_oidc_config"
	settingAuthOIDCSecret    = "auth_oidc_secret"

	maxOIDCIssuerLen        = 500
	maxOAuthClientIDLen     = 500
	maxOAuthClientSecretLen = 2000
	maxOIDCNameLen          = 40
	maxGoogleDomains        = 100
)

type storedOAuthConfig struct {
	ClientID string `json:"client_id"`
}

type storedOIDCConfig struct {
	Issuer     string `json:"issuer"`
	ClientID   string `json:"client_id"`
	Name       string `json:"name,omitempty"`
	TrustEmail bool   `json:"trust_email,omitempty"`
}

type resolvedOAuth struct {
	config.OAuthApp
	source           string
	configured       bool
	hasStoredConfig  bool
	secretUnreadable bool
}

type resolvedOIDC struct {
	config.OIDC
	source           string
	configured       bool
	hasStoredConfig  bool
	secretUnreadable bool
}

func (o resolvedOIDC) fromEnv() bool { return o.source == sourceEnv }

type ssoWarnState struct {
	mu   sync.Mutex
	last map[string][32]byte
}

type resolvedSSO struct {
	google resolvedOAuth
	github resolvedOAuth
	oidc   resolvedOIDC
}

// AuthProvider describes one sign-in provider configuration for administrators.
// Client secrets are never returned.
type AuthProvider struct {
	Provider       string   `json:"provider" enum:"google,github,oidc"`
	Source         string   `json:"source" enum:"none,env,db"`
	Configured     bool     `json:"configured"`
	Enabled        bool     `json:"enabled"`
	ClientID       string   `json:"client_id"`
	HasSecret      bool     `json:"has_secret"`
	RedirectURL    string   `json:"redirect_url"`
	Issuer         string   `json:"issuer"`
	Name           string   `json:"name"`
	TrustEmail     bool     `json:"trust_email"`
	Join           bool     `json:"join"`
	AllowedDomains []string `json:"allowed_domains"`
}

// AuthProviderInput updates one database-stored sign-in provider configuration.
// ClientSecret may be empty only when updating a configured provider without
// changing its issuer or client ID.
type AuthProviderInput struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty" doc:"Required on first setup or when changing issuer or client_id"`
	Issuer       string `json:"issuer,omitempty" doc:"OpenID Connect only"`
	Name         string `json:"name,omitempty" doc:"OpenID Connect only, at most 40 characters"`
	TrustEmail   *bool  `json:"trust_email,omitempty" doc:"OpenID Connect only"`
	Enabled      *bool  `json:"enabled,omitempty"`
}

var (
	allSSOSettingKeys = []string{
		googleProvider, githubProvider, ownProvider, "oidc_join",
		settingAuthGoogleConfig, settingAuthGoogleSecret, settingAuthGoogleDomains,
		settingAuthGitHubConfig, settingAuthGitHubSecret,
		settingAuthOIDCConfig, settingAuthOIDCSecret,
	}
	errManagedByEnv = fail(409, "managed_by_env", "This provider is configured by environment variables on the server. Change or remove them there to edit it here")
)

func providerSettingKeys(name string) (cfgKey, secretKey string, ok bool) {
	switch name {
	case googleProvider:
		return settingAuthGoogleConfig, settingAuthGoogleSecret, true
	case githubProvider:
		return settingAuthGitHubConfig, settingAuthGitHubSecret, true
	case ownProvider:
		return settingAuthOIDCConfig, settingAuthOIDCSecret, true
	default:
		return "", "", false
	}
}

func oauthSecretPurpose(provider, issuer, clientID string) string {
	if provider == ownProvider {
		return "oauth:oidc:" + issuer + "\n" + clientID
	}
	return "oauth:" + provider + ":" + clientID
}

func (s *Service) sealOAuthSecret(provider, issuer, clientID, secret string) string {
	return s.seal(oauthSecretPurpose(provider, issuer, clientID), secret)
}

func (s *Service) unsealOAuthSecret(provider, issuer, clientID, sealed string) (string, error) {
	return s.unseal(oauthSecretPurpose(provider, issuer, clientID), sealed)
}

func oidcFingerprint(cfg config.OIDC) [32]byte {
	return sha256.Sum256([]byte(cfg.Issuer + "\x00" + cfg.ClientID + "\x00" + cfg.ClientSecret))
}

func (s *Service) loadSettingsValues(ctx context.Context, q *store.Q) (map[string]string, error) {
	var rows []struct {
		Key   string `db:"key"`
		Value string `db:"value"`
	}
	if err := q.Select(ctx, &rows, `SELECT key, value FROM settings`); err != nil {
		return nil, err
	}
	v := make(map[string]string, len(rows))
	for _, r := range rows {
		v[r.Key] = r.Value
	}
	return v, nil
}

func (s *Service) loadSSOValues(ctx context.Context, q *store.Q, keys []string) (map[string]string, error) {
	if len(keys) == 0 {
		return map[string]string{}, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",")
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	var rows []struct {
		Key   string `db:"key"`
		Value string `db:"value"`
	}
	if err := q.Select(ctx, &rows, `SELECT key, value FROM settings WHERE key IN (`+marks+`)`, args...); err != nil {
		return nil, err
	}
	v := make(map[string]string, len(rows))
	for _, r := range rows {
		v[r.Key] = r.Value
	}
	return v, nil
}

// resolveSSO is the single place that decides which configuration is in force
// for Google, GitHub and OpenID Connect. Environment variables always win for
// a provider as a whole, never field by field.
func (s *Service) resolveSSO(v map[string]string) resolvedSSO {
	return resolvedSSO{
		google: s.resolveOAuth(googleProvider, s.Cfg.Google, v),
		github: s.resolveOAuth(githubProvider, s.Cfg.GitHub, v),
		oidc:   s.resolveOIDC(v),
	}
}

func (s *Service) resolveOAuth(name string, envApp config.OAuthApp, v map[string]string) resolvedOAuth {
	if envApp.Enabled() {
		s.clearBadSSOConfig(name)
		return resolvedOAuth{OAuthApp: envApp, source: sourceEnv, configured: true}
	}
	cfgKey, secretKey, _ := providerSettingKeys(name)
	raw := v[cfgKey]
	if raw == "" {
		s.clearBadSSOConfig(name)
		return resolvedOAuth{source: sourceNone}
	}
	sealed := v[secretKey]
	var stored storedOAuthConfig
	if err := json.Unmarshal([]byte(raw), &stored); err != nil || stored.ClientID == "" {
		s.warnBadSSOConfig(name, "configuration cannot be read", raw, sealed)
		return resolvedOAuth{source: sourceDB, hasStoredConfig: true, secretUnreadable: true}
	}
	if sealed == "" {
		s.clearBadSSOConfig(name)
		return resolvedOAuth{OAuthApp: config.OAuthApp{ClientID: stored.ClientID}, source: sourceDB, hasStoredConfig: true}
	}
	secret, err := s.unsealOAuthSecret(name, "", stored.ClientID, sealed)
	if err != nil || secret == "" {
		s.warnBadSSOConfig(name, "stored secret cannot be read; re-enter it in administration settings", raw, sealed)
		return resolvedOAuth{OAuthApp: config.OAuthApp{ClientID: stored.ClientID}, source: sourceDB, hasStoredConfig: true, secretUnreadable: true}
	}
	s.clearBadSSOConfig(name)
	return resolvedOAuth{
		OAuthApp:        config.OAuthApp{ClientID: stored.ClientID, ClientSecret: secret},
		source:          sourceDB,
		configured:      true,
		hasStoredConfig: true,
	}
}

func (s *Service) resolveOIDC(v map[string]string) resolvedOIDC {
	if s.Cfg.OIDC.Enabled() {
		s.clearBadSSOConfig(ownProvider)
		return resolvedOIDC{OIDC: s.Cfg.OIDC, source: sourceEnv, configured: true}
	}
	raw := v[settingAuthOIDCConfig]
	if raw == "" {
		s.clearBadSSOConfig(ownProvider)
		return resolvedOIDC{source: sourceNone}
	}
	sealed := v[settingAuthOIDCSecret]
	var stored storedOIDCConfig
	if err := json.Unmarshal([]byte(raw), &stored); err != nil || stored.Issuer == "" || stored.ClientID == "" {
		s.warnBadSSOConfig(ownProvider, "configuration cannot be read", raw, sealed)
		return resolvedOIDC{source: sourceDB, hasStoredConfig: true, secretUnreadable: true}
	}
	base := config.OIDC{
		OAuthApp:   config.OAuthApp{ClientID: stored.ClientID},
		Issuer:     stored.Issuer,
		Name:       stored.Name,
		TrustEmail: stored.TrustEmail,
	}
	if sealed == "" {
		s.clearBadSSOConfig(ownProvider)
		return resolvedOIDC{OIDC: base, source: sourceDB, hasStoredConfig: true}
	}
	secret, err := s.unsealOAuthSecret(ownProvider, stored.Issuer, stored.ClientID, sealed)
	if err != nil || secret == "" {
		s.warnBadSSOConfig(ownProvider, "stored secret cannot be read; re-enter it in administration settings", raw, sealed)
		return resolvedOIDC{OIDC: base, source: sourceDB, hasStoredConfig: true, secretUnreadable: true}
	}
	s.clearBadSSOConfig(ownProvider)
	base.ClientSecret = secret
	return resolvedOIDC{OIDC: base, source: sourceDB, configured: true, hasStoredConfig: true}
}

func (s *Service) warnBadSSOConfig(provider, problem, rawCfg, rawSecret string) {
	if s.Log == nil {
		return
	}
	sum := sha256.Sum256([]byte(problem + "\x00" + rawCfg + "\x00" + rawSecret))
	s.ssoWarn.mu.Lock()
	if s.ssoWarn.last == nil {
		s.ssoWarn.last = make(map[string][32]byte)
	}
	if s.ssoWarn.last[provider] == sum {
		s.ssoWarn.mu.Unlock()
		return
	}
	s.ssoWarn.last[provider] = sum
	s.ssoWarn.mu.Unlock()
	s.Log.Warn("sign-in provider configuration could not be used", "provider", provider, "problem", problem)
}

func (s *Service) clearBadSSOConfig(provider string) {
	s.ssoWarn.mu.Lock()
	delete(s.ssoWarn.last, provider)
	s.ssoWarn.mu.Unlock()
}

func (s *Service) activeOIDC(ctx context.Context, q *store.Q) (resolvedOIDC, error) {
	if s.Cfg.OIDC.Enabled() {
		return resolvedOIDC{OIDC: s.Cfg.OIDC, source: sourceEnv, configured: true}, nil
	}
	v, err := s.loadSSOValues(ctx, q, []string{settingAuthOIDCConfig, settingAuthOIDCSecret})
	if err != nil {
		return resolvedOIDC{}, err
	}
	return s.resolveOIDC(v), nil
}

func (s *Service) authProviderView(name string, sso resolvedSSO, v map[string]string) AuthProvider {
	out := AuthProvider{Provider: name, RedirectURL: s.callbackURL(name), AllowedDomains: []string{}}
	switch name {
	case googleProvider:
		p := sso.google
		out.Source = p.source
		out.Configured = p.configured
		out.Enabled = p.configured && v[googleProvider] != "false"
		out.ClientID = p.ClientID
		out.HasSecret = p.configured && p.ClientSecret != ""
		if p.configured {
			out.AllowedDomains = parseGoogleDomains(v[settingAuthGoogleDomains])
		}
	case githubProvider:
		p := sso.github
		out.Source = p.source
		out.Configured = p.configured
		out.Enabled = p.configured && v[githubProvider] != "false"
		out.ClientID = p.ClientID
		out.HasSecret = p.configured && p.ClientSecret != ""
	case ownProvider:
		p := sso.oidc
		out.Source = p.source
		out.Configured = p.configured
		out.Enabled = p.configured && v[ownProvider] != "false"
		out.ClientID = p.ClientID
		out.HasSecret = p.configured && p.ClientSecret != ""
		out.Issuer = p.Issuer
		out.Name = p.Name
		out.TrustEmail = p.TrustEmail
		out.Join = p.configured && v["oidc_join"] == "true"
	}
	return out
}

// AuthProviders returns the configuration state of Google, GitHub and OpenID Connect.
func (s *Service) AuthProviders(ctx context.Context, a Actor) ([]AuthProvider, error) {
	if err := a.admin(); err != nil {
		return nil, err
	}
	v, err := s.loadSSOValues(ctx, s.DB.Q(), allSSOSettingKeys)
	if err != nil {
		return nil, err
	}
	sso := s.resolveSSO(v)
	return []AuthProvider{
		s.authProviderView(googleProvider, sso, v),
		s.authProviderView(githubProvider, sso, v),
		s.authProviderView(ownProvider, sso, v),
	}, nil
}

func checkSingleLineValue(field, raw string, minLen, maxLen int) (string, error) {
	val := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(val)
	if n < minLen {
		return "", invalid(field + " is required")
	}
	if n > maxLen {
		return "", invalid(field + " is too long")
	}
	if strings.ContainsFunc(val, func(r rune) bool { return unicode.IsControl(r) }) {
		return "", invalid(field + " must not contain control characters")
	}
	return val, nil
}

func checkEnteredURL(raw string) error {
	if err := webhook.CheckURL(raw, false); err != nil {
		if errors.Is(err, webhook.ErrBlockedAddress) {
			return invalid("This address is not allowed")
		}
		return invalid("This URL cannot be used: " + err.Error())
	}
	u, err := url.Parse(raw)
	if err != nil {
		return invalid("This URL cannot be used: invalid URL")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return invalid("This address is not allowed")
	}
	return nil
}

func allowedEnteredAddress(u *url.URL) bool {
	return u != nil && checkEnteredURL(u.String()) == nil
}

func checkEnteredOIDCIssuer(raw string) (string, error) {
	issuer, err := checkSingleLineValue("Issuer", raw, 1, maxOIDCIssuerLen)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(issuer, "?#") {
		return "", invalid("The issuer must not contain a query or fragment")
	}
	if err := checkEnteredURL(issuer); err != nil {
		return "", err
	}
	return issuer, nil
}

func cleanReportedIssuer(raw string) string {
	val := strings.TrimSpace(raw)
	if u, err := url.Parse(val); err == nil && u.User != nil {
		u.User = nil
		val = u.String()
	}
	val = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, val)
	runes := []rune(val)
	if len(runes) > 200 {
		return string(runes[:200])
	}
	return val
}

func oidcDiscoveryError(issuer string, err error) error {
	if m, ok := errors.AsType[*oidc.IssuerMismatchError](err); ok {
		return invalid("The OpenID Connect server calls itself " + QuoteName(cleanReportedIssuer(m.Discovered)) + ", not " + QuoteName(issuer))
	}
	reason := oidcKind(err)
	return invalid("Could not read the OpenID Connect discovery document: " + reason)
}

// SaveAuthProvider validates and stores one sign-in provider configuration.
// Environment variables always win and prevent editing from the screen.
func (s *Service) SaveAuthProvider(ctx context.Context, a Actor, name string, in AuthProviderInput) (AuthProvider, error) {
	if err := a.admin(); err != nil {
		return AuthProvider{}, err
	}
	cfgKey, secretKey, ok := providerSettingKeys(name)
	if !ok {
		return AuthProvider{}, errNotFound
	}
	if name != ownProvider && (strings.TrimSpace(in.Issuer) != "" || strings.TrimSpace(in.Name) != "" || in.TrustEmail != nil) {
		return AuthProvider{}, invalid("Issuer, name and trust_email apply only to OpenID Connect")
	}
	clientID, err := checkSingleLineValue("Client ID", in.ClientID, 1, maxOAuthClientIDLen)
	if err != nil {
		return AuthProvider{}, err
	}
	secretInput, err := checkSingleLineValue("Client secret", in.ClientSecret, 0, maxOAuthClientSecretLen)
	if err != nil {
		return AuthProvider{}, err
	}

	keys := []string{name, cfgKey, secretKey}
	if name == googleProvider {
		keys = append(keys, settingAuthGoogleDomains)
	}
	if name == ownProvider {
		keys = append(keys, "oidc_join")
	}
	curVals, err := s.loadSSOValues(ctx, s.DB.Q(), keys)
	if err != nil {
		return AuthProvider{}, err
	}
	curSSO := s.resolveSSO(curVals)

	var (
		issuer        string
		oidcName      string
		trustEmail    bool
		secretChanged bool
		finalSecret   string
		freshServer   *oidcServer
		nextOIDC      config.OIDC
	)

	if name == ownProvider {
		if curSSO.oidc.source == sourceEnv {
			return AuthProvider{}, errManagedByEnv
		}
		if issuer, err = checkEnteredOIDCIssuer(in.Issuer); err != nil {
			return AuthProvider{}, err
		}
		if oidcName, err = checkSingleLineValue("Button name", in.Name, 0, maxOIDCNameLen); err != nil {
			return AuthProvider{}, err
		}
		if in.TrustEmail != nil {
			trustEmail = *in.TrustEmail
		}
		switch {
		case !curSSO.oidc.configured:
			if secretInput == "" {
				return AuthProvider{}, invalid("Client secret is required")
			}
			secretChanged, finalSecret = true, secretInput
		case issuer != curSSO.oidc.Issuer || clientID != curSSO.oidc.ClientID:
			if secretInput == "" {
				return AuthProvider{}, invalid("Enter the client secret again when changing the issuer or client ID")
			}
			secretChanged, finalSecret = true, secretInput
		case secretInput != "":
			secretChanged, finalSecret = true, secretInput
		default:
			finalSecret = curSSO.oidc.ClientSecret
		}
		nextOIDC = config.OIDC{
			OAuthApp:   config.OAuthApp{ClientID: clientID, ClientSecret: finalSecret},
			Issuer:     issuer,
			Name:       oidcName,
			TrustEmail: trustEmail,
		}
		// Read discovery before saving and outside any database transaction.
		freshServer, err = s.discover(ctx, nextOIDC, false)
		if err != nil {
			return AuthProvider{}, oidcDiscoveryError(issuer, err)
		}
	} else {
		cur := curSSO.google
		if name == githubProvider {
			cur = curSSO.github
		}
		if cur.source == sourceEnv {
			return AuthProvider{}, errManagedByEnv
		}
		switch {
		case !cur.configured:
			if secretInput == "" {
				return AuthProvider{}, invalid("Client secret is required")
			}
			secretChanged, finalSecret = true, secretInput
		case clientID != cur.ClientID:
			if secretInput == "" {
				return AuthProvider{}, invalid("Enter the client secret again when changing the client ID")
			}
			secretChanged, finalSecret = true, secretInput
		case secretInput != "":
			secretChanged, finalSecret = true, secretInput
		default:
			finalSecret = cur.ClientSecret
		}
	}

	if s.beforeAuthProviderTx != nil {
		s.beforeAuthProviderTx("save", name)
	}
	var out AuthProvider
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.LockAuthProviders(ctx); err != nil {
			return err
		}
		txVals, err := s.loadSSOValues(ctx, q, keys)
		if err != nil {
			return err
		}
		if s.afterAuthProviderLock != nil {
			s.afterAuthProviderLock(q, "save", name)
		}
		txSSO := s.resolveSSO(txVals)
		if name == ownProvider {
			if txSSO.oidc.source == sourceEnv {
				return errManagedByEnv
			}
			if !secretChanged && (txSSO.oidc.Issuer != curSSO.oidc.Issuer || txSSO.oidc.ClientID != curSSO.oidc.ClientID || !txSSO.oidc.configured) {
				return errStale
			}
			if err := saveSetting(ctx, q, cfgKey, toJSON(storedOIDCConfig{
				Issuer:     issuer,
				ClientID:   clientID,
				Name:       oidcName,
				TrustEmail: trustEmail,
			})); err != nil {
				return err
			}
		} else {
			txCur := txSSO.google
			cur := curSSO.google
			if name == githubProvider {
				txCur = txSSO.github
				cur = curSSO.github
			}
			if txCur.source == sourceEnv {
				return errManagedByEnv
			}
			if !secretChanged && (txCur.ClientID != cur.ClientID || !txCur.configured) {
				return errStale
			}
			if err := saveSetting(ctx, q, cfgKey, toJSON(storedOAuthConfig{ClientID: clientID})); err != nil {
				return err
			}
		}
		if secretChanged {
			if err := saveSetting(ctx, q, secretKey, s.sealOAuthSecret(name, issuer, clientID, finalSecret)); err != nil {
				return err
			}
		}
		if in.Enabled != nil {
			if err := saveSetting(ctx, q, name, strconv.FormatBool(*in.Enabled)); err != nil {
				return err
			}
		}
		details := map[string]any{
			"provider":       name,
			"client_id":      clientID,
			"secret_changed": secretChanged,
		}
		if name == ownProvider {
			details["issuer"] = issuer
			details["name"] = oidcName
			details["trust_email"] = trustEmail
		}
		if in.Enabled != nil {
			details["enabled"] = *in.Enabled
		}
		if err := s.audit(ctx, q, a, "settings.provider_updated", "settings", name, details); err != nil {
			return err
		}
		afterVals, err := s.loadSSOValues(ctx, q, keys)
		if err != nil {
			return err
		}
		out = s.authProviderView(name, s.resolveSSO(afterVals), afterVals)
		if name == ownProvider {
			q.AfterCommit(func() { s.cacheOIDCDiscovery(nextOIDC, freshServer) })
		}
		return nil
	})
	return out, err
}

// DeleteAuthProvider removes a database-stored sign-in provider configuration.
// Account links stay intact so they work again if the same provider is restored.
func (s *Service) DeleteAuthProvider(ctx context.Context, a Actor, name string) error {
	if err := a.admin(); err != nil {
		return err
	}
	cfgKey, secretKey, ok := providerSettingKeys(name)
	if !ok {
		return errNotFound
	}
	if s.beforeAuthProviderTx != nil {
		s.beforeAuthProviderTx("delete", name)
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.LockAuthProviders(ctx); err != nil {
			return err
		}
		curVals, err := s.loadSSOValues(ctx, q, []string{cfgKey, secretKey})
		if err != nil {
			return err
		}
		if s.afterAuthProviderLock != nil {
			s.afterAuthProviderLock(q, "delete", name)
		}
		curSSO := s.resolveSSO(curVals)
		var hasStored bool
		switch name {
		case googleProvider:
			if curSSO.google.source == sourceEnv {
				return errManagedByEnv
			}
			hasStored = curSSO.google.hasStoredConfig
		case githubProvider:
			if curSSO.github.source == sourceEnv {
				return errManagedByEnv
			}
			hasStored = curSSO.github.hasStoredConfig
		case ownProvider:
			if curSSO.oidc.source == sourceEnv {
				return errManagedByEnv
			}
			hasStored = curSSO.oidc.hasStoredConfig
		}
		delKeys := []string{cfgKey, secretKey, name}
		if name == googleProvider {
			delKeys = append(delKeys, settingAuthGoogleDomains)
		}
		if name == ownProvider {
			delKeys = append(delKeys, "oidc_join")
		}
		deleted := hasStored
		for _, k := range delKeys {
			n, err := q.ExecN(ctx, `DELETE FROM settings WHERE key = ?`, k)
			if err != nil {
				return err
			}
			if n > 0 {
				deleted = true
			}
		}
		if deleted {
			if err := s.audit(ctx, q, a, "settings.provider_removed", "settings", name, map[string]any{"provider": name}); err != nil {
				return err
			}
		}
		if name == ownProvider {
			q.AfterCommit(s.clearOIDCDiscovery)
		}
		return nil
	})
}

func lowerDomainClaim(raw string) string {
	if raw == "" || !isASCII(raw) || strings.TrimSpace(raw) != raw {
		return ""
	}
	return strings.ToLower(raw)
}

func normalizeGoogleDomain(raw string) (string, error) {
	bad := invalid("Enter valid domain names without http:// or @")
	d := strings.TrimSpace(raw)
	if d == "" || len(d) > 253 || !isASCII(d) {
		return "", bad
	}
	d = strings.ToLower(d)
	if strings.ContainsAny(d, ":/\\?#@ \t\r\n*") || strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") {
		return "", bad
	}
	if _, err := netip.ParseAddr(d); err == nil {
		return "", bad
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return "", bad
	}
	for _, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 {
			return "", bad
		}
		for i := range len(lbl) {
			c := lbl[i]
			alnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
			if (i == 0 || i == len(lbl)-1) && !alnum {
				return "", bad
			}
			if !alnum && c != '-' {
				return "", bad
			}
		}
	}
	return d, nil
}

func normalizeGoogleDomains(raw []string) ([]string, error) {
	if len(raw) > maxGoogleDomains {
		return nil, invalid("At most 100 Google domains can be allowed")
	}
	if len(raw) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		d, err := normalizeGoogleDomain(item)
		if err != nil {
			return nil, err
		}
		if seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	slices.Sort(out)
	return out, nil
}

func parseGoogleDomains(raw string) []string {
	if raw == "" {
		return []string{}
	}
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return []string{}
	}
	seen := make(map[string]bool, len(list))
	out := make([]string, 0, len(list))
	for _, item := range list {
		d, err := normalizeGoogleDomain(item)
		if err != nil || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	slices.Sort(out)
	return out
}

func (s *Service) loadDBSSOForScrub(ctx context.Context) (secrets, urls []string) {
	if s.DB == nil {
		return nil, nil
	}
	var keys []string
	if !s.Cfg.Google.Enabled() {
		keys = append(keys, settingAuthGoogleConfig, settingAuthGoogleSecret)
	}
	if !s.Cfg.GitHub.Enabled() {
		keys = append(keys, settingAuthGitHubConfig, settingAuthGitHubSecret)
	}
	if !s.Cfg.OIDC.Enabled() {
		keys = append(keys, settingAuthOIDCConfig, settingAuthOIDCSecret)
	}
	if len(keys) == 0 {
		return nil, nil
	}
	v, err := s.loadSSOValues(ctx, s.DB.Q(), keys)
	if err != nil {
		return nil, nil
	}
	sso := s.resolveSSO(v)
	if sso.google.source == sourceDB && sso.google.ClientSecret != "" {
		secrets = append(secrets, sso.google.ClientSecret)
	}
	if sso.github.source == sourceDB && sso.github.ClientSecret != "" {
		secrets = append(secrets, sso.github.ClientSecret)
	}
	if sso.oidc.source == sourceDB {
		if sso.oidc.ClientSecret != "" {
			secrets = append(secrets, sso.oidc.ClientSecret)
		}
		if sso.oidc.Issuer != "" {
			urls = append(urls, sso.oidc.Issuer)
		}
	}
	return slices.Clip(secrets), slices.Clip(urls)
}

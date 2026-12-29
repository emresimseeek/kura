package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	// OAuthAccessPrefix identifies MCP OAuth access tokens (accepted only at /mcp).
	OAuthAccessPrefix = "kura_at_"
	// OAuthRefreshPrefix identifies MCP OAuth refresh tokens (accepted only at /oauth/token).
	OAuthRefreshPrefix = "kura_rt_"

	oauthCodePrefix   = "kura_ac_"
	oauthClientPrefix = "kura_oc_"

	oauthClientPurpose = "oauth-client"

	oauthCodeLifetime    = 5 * time.Minute
	oauthAccessLifetime  = time.Hour
	oauthRefreshLifetime = 90 * 24 * time.Hour
	oauthRefreshGrace    = 60 * time.Second

	maxOAuthRedirects   = 5
	maxOAuthRedirectLen = 500
	maxOAuthClientID    = 6000
	maxOAuthQueryLen    = 8192
	maxOAuthStateLen    = 1000
	oauthRateMax        = 50
)

// allowedOAuthCallbacks is the exact list of non-loopback HTTPS callback URLs
// documented by known MCP clients.
var allowedOAuthCallbacks = []string{
	"https://antigravity.google/oauth-callback",
	"https://antigravity.google.com/oauth/callback",
	"https://claude.ai/api/mcp/auth_callback",
	"https://claude.com/api/mcp/auth_callback",
	"https://vscode.dev/redirect",
}

// oauthProgramAliases maps documented DCR client_name values that differ from
// KnownPrograms keys and display labels to their canonical program ID.
var oauthProgramAliases = map[string]string{
	"google antigravity": "antigravity",
	"codex desktop":      "codex",
}

// OAuthError is an RFC 6749 / RFC 7591 protocol error returned by /oauth/register
// and /oauth/token.
type OAuthError struct {
	Status      int    `json:"-"`
	Code        string `json:"error"`
	Description string `json:"error_description,omitempty"`
}

func (e *OAuthError) Error() string {
	if e.Description != "" {
		return e.Description
	}
	return e.Code
}

func oauthErr(status int, code, desc string) error {
	return &OAuthError{Status: status, Code: code, Description: desc}
}

func oauthBaseURL(baseURL string) string {
	return strings.TrimRight(baseURL, "/")
}

// MCPChallenge formats the WWW-Authenticate header for 401 answers on /mcp.
func MCPChallenge(baseURL string, invalid bool) string {
	meta := oauthBaseURL(baseURL) + "/.well-known/oauth-protected-resource/mcp"
	if invalid {
		return `Bearer resource_metadata="` + meta + `", error="invalid_token"`
	}
	return `Bearer resource_metadata="` + meta + `"`
}

// OAuthProtectedResourceMetadata describes the /mcp resource (RFC 9728).
type OAuthProtectedResourceMetadata struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	ScopesSupported        []string `json:"scopes_supported"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
	ResourceName           string   `json:"resource_name"`
}

// OAuthProtectedResource returns RFC 9728 metadata for /mcp.
func (s *Service) OAuthProtectedResource() OAuthProtectedResourceMetadata {
	base := oauthBaseURL(s.Cfg.BaseURL)
	return OAuthProtectedResourceMetadata{
		Resource:             base + "/mcp",
		AuthorizationServers: []string{base},
		// Programs ask for everything that is listed here, so delete is left out. The person can still allow it.
		ScopesSupported:        []string{ScopeRead, ScopeWrite},
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "Kura",
	}
}

// OAuthServerMetadata describes this authorization server (RFC 8414).
type OAuthServerMetadata struct {
	Issuer                                     string   `json:"issuer"`
	AuthorizationEndpoint                      string   `json:"authorization_endpoint"`
	TokenEndpoint                              string   `json:"token_endpoint"`
	RegistrationEndpoint                       string   `json:"registration_endpoint"`
	RevocationEndpoint                         string   `json:"revocation_endpoint"`
	ResponseTypesSupported                     []string `json:"response_types_supported"`
	GrantTypesSupported                        []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported              []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported          []string `json:"token_endpoint_auth_methods_supported"`
	ScopesSupported                            []string `json:"scopes_supported"`
	AuthorizationResponseIssParameterSupported bool     `json:"authorization_response_iss_parameter_supported"`
}

// OAuthServerMeta returns RFC 8414 metadata for Kura's built-in authorization server.
// Client ID metadata documents are deliberately not supported or advertised.
func (s *Service) OAuthServerMeta() OAuthServerMetadata {
	base := oauthBaseURL(s.Cfg.BaseURL)
	return OAuthServerMetadata{
		Issuer:                                     base,
		AuthorizationEndpoint:                      base + "/oauth/authorize",
		TokenEndpoint:                              base + "/oauth/token",
		RegistrationEndpoint:                       base + "/oauth/register",
		RevocationEndpoint:                         base + "/oauth/revoke",
		ResponseTypesSupported:                     []string{"code"},
		GrantTypesSupported:                        []string{"authorization_code", "refresh_token"},
		CodeChallengeMethodsSupported:              []string{"S256"},
		TokenEndpointAuthMethodsSupported:          []string{"none"},
		ScopesSupported:                            []string{ScopeRead, ScopeWrite, ScopeDelete},
		AuthorizationResponseIssParameterSupported: true,
	}
}

// Client registration (RFC 7591, stateless)

type oauthClientData struct {
	Name         string   `json:"n"`
	RedirectURIs []string `json:"r"`
	IssuedAt     int64    `json:"t"`
}

// OAuthRegisterInput is the JSON body accepted by POST /oauth/register.
type OAuthRegisterInput struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// OAuthRegisterOutput is the RFC 7591 registration answer.
type OAuthRegisterOutput struct {
	ClientID                string   `json:"client_id"`
	ClientIDIssuedAt        int64    `json:"client_id_issued_at"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// RegisterOAuthClient validates registration metadata and seals it into a
// stateless client_id. No database row is written.
func (s *Service) RegisterOAuthClient(in OAuthRegisterInput, ip string) (OAuthRegisterOutput, error) {
	if _, err := s.limits.take(limit{"oauth-register:" + addressKey(ip), oauthRateMax}); err != nil {
		return OAuthRegisterOutput{}, oauthErr(http.StatusTooManyRequests, "temporarily_unavailable", "Too many attempts. Try again in a few minutes")
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > maxOAuthRedirects {
		return OAuthRegisterOutput{}, oauthErr(http.StatusBadRequest, "invalid_redirect_uri", "Provide between 1 and 5 redirect_uris")
	}
	uris := make([]string, 0, len(in.RedirectURIs))
	for _, raw := range in.RedirectURIs {
		if _, _, err := validOAuthRedirectURI(raw); err != nil {
			return OAuthRegisterOutput{}, oauthErr(http.StatusBadRequest, "invalid_redirect_uri", err.Error())
		}
		if !slices.Contains(uris, raw) {
			uris = append(uris, raw)
		}
	}
	if len(in.GrantTypes) > 0 && !slices.Contains(in.GrantTypes, "authorization_code") {
		return OAuthRegisterOutput{}, oauthErr(http.StatusBadRequest, "invalid_client_metadata", "authorization_code grant_type is required")
	}
	if len(in.ResponseTypes) > 0 && !slices.Contains(in.ResponseTypes, "code") {
		return OAuthRegisterOutput{}, oauthErr(http.StatusBadRequest, "invalid_client_metadata", "code response_type is required")
	}
	// Only public clients (none) are granted. Secret-based requests receive what
	// is actually granted instead of a client_secret.
	if in.TokenEndpointAuthMethod != "" && !oneOf(in.TokenEndpointAuthMethod, "none", "client_secret_post", "client_secret_basic") {
		return OAuthRegisterOutput{}, oauthErr(http.StatusBadRequest, "invalid_client_metadata", "Unsupported token_endpoint_auth_method")
	}
	name := cleanProgram(in.ClientName)
	if name == "" {
		name = "MCP client"
	}
	issuedAt := s.clock().Unix()
	clientID, err := s.sealOAuthClient(oauthClientData{Name: name, RedirectURIs: uris, IssuedAt: issuedAt})
	if err != nil {
		return OAuthRegisterOutput{}, err
	}
	return OAuthRegisterOutput{
		ClientID:                clientID,
		ClientIDIssuedAt:        issuedAt,
		ClientName:              name,
		RedirectURIs:            uris,
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: "none",
	}, nil
}

func (s *Service) sealOAuthClient(data oauthClientData) (string, error) {
	std := s.seal(oauthClientPurpose, toJSON(data))
	raw, err := base64.StdEncoding.DecodeString(std)
	if err != nil {
		return "", err
	}
	return oauthClientPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

func (s *Service) unsealOAuthClient(clientID string) (oauthClientData, error) {
	if len(clientID) > maxOAuthClientID {
		return oauthClientData{}, errors.New("client_id is too long")
	}
	encoded, ok := strings.CutPrefix(clientID, oauthClientPrefix)
	if !ok || encoded == "" {
		return oauthClientData{}, errors.New("invalid client_id")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return oauthClientData{}, errors.New("invalid client_id")
	}
	plain, err := s.unseal(oauthClientPurpose, base64.StdEncoding.EncodeToString(raw))
	if err != nil {
		return oauthClientData{}, errors.New("invalid client_id")
	}
	var data oauthClientData
	if err := json.Unmarshal([]byte(plain), &data); err != nil {
		return oauthClientData{}, errors.New("invalid client_id")
	}
	if data.Name == "" || len(data.RedirectURIs) == 0 || len(data.RedirectURIs) > maxOAuthRedirects {
		return oauthClientData{}, errors.New("invalid client_id")
	}
	for _, uri := range data.RedirectURIs {
		if _, _, err := validOAuthRedirectURI(uri); err != nil {
			return oauthClientData{}, errors.New("invalid client_id")
		}
	}
	return data, nil
}

func validOAuthRedirectURI(raw string) (*url.URL, bool, error) {
	if raw == "" {
		return nil, false, errors.New("redirect_uri cannot be empty")
	}
	if utf8.RuneCountInString(raw) > maxOAuthRedirectLen || len(raw) > maxOAuthRedirectLen*4 {
		return nil, false, errors.New("redirect_uri must be at most 500 characters")
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '#' || r == '\\' }) {
		return nil, false, errors.New("redirect_uri contains forbidden characters")
	}
	if slices.Contains(allowedOAuthCallbacks, raw) {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, false, errors.New("redirect_uri is not a valid URL")
		}
		return u, false, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Opaque != "" || u.User != nil || u.Fragment != "" || strings.ContainsRune(u.Host, '@') {
		return nil, false, errors.New("redirect_uri must be http on localhost, 127.0.0.1, or [::1], or a supported client callback")
	}
	host := u.Hostname()
	if !strings.EqualFold(host, "localhost") && host != "127.0.0.1" && host != "::1" {
		return nil, false, errors.New("redirect_uri must be http on localhost, 127.0.0.1, or [::1], or a supported client callback")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return nil, false, errors.New("redirect_uri has an invalid port")
		}
	}
	if host == "::1" && !strings.HasPrefix(u.Host, "[::1]") {
		return nil, false, errors.New("redirect_uri must use [::1] for IPv6 loopback")
	}
	return u, true, nil
}

// matchOAuthRedirectURI compares a requested redirect_uri against registered URIs.
// Per RFC 8252 section 7.3, loopback URIs ignore port differences while keeping
// scheme, host, path, and query exact. Non-loopback allowlisted URIs match verbatim.
func matchOAuthRedirectURI(registered []string, requested string) (*url.URL, bool, bool) {
	reqU, reqLocal, err := validOAuthRedirectURI(requested)
	if err != nil {
		return nil, false, false
	}
	for _, reg := range registered {
		if !reqLocal {
			if reg == requested {
				return reqU, false, true
			}
			continue
		}
		regU, regLocal, err := validOAuthRedirectURI(reg)
		if err != nil || !regLocal {
			continue
		}
		if strings.EqualFold(regU.Hostname(), reqU.Hostname()) &&
			regU.EscapedPath() == reqU.EscapedPath() &&
			regU.RawQuery == reqU.RawQuery {
			return reqU, true, true
		}
	}
	return nil, false, false
}

func matchKnownOAuthProgram(clientName string) *string {
	clean := strings.ToLower(cleanProgram(clientName))
	// Claude Code adds the name of the server: "Claude Code (kura)".
	if name, rest, ok := strings.Cut(clean, " ("); ok && strings.HasSuffix(rest, ")") {
		clean = name
	}
	if clean == "" {
		return nil
	}
	if label := KnownPrograms[clean]; label != "" {
		id := strings.ToLower(label)
		return &id
	}
	if isKnownProgram(clean) {
		return &clean
	}
	if id := oauthProgramAliases[clean]; id != "" {
		return &id
	}
	return nil
}

func isValidCodeChallenge(challenge string) bool {
	if len(challenge) != 43 {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(challenge)
	if err != nil || len(decoded) != sha256.Size {
		return false
	}
	return base64.RawURLEncoding.EncodeToString(decoded) == challenge
}

func isValidCodeVerifier(verifier string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	for i := range len(verifier) {
		c := verifier[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' || c == '~') {
			return false
		}
	}
	return true
}

func parseOAuthScopes(raw string, requireRead bool) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return []string{ScopeRead, ScopeWrite}, nil
	}
	return normalizeOAuthScopes(strings.Fields(raw), requireRead)
}

func normalizeOAuthScopes(values []string, requireRead bool) ([]string, error) {
	if len(values) == 0 {
		return nil, invalid("Choose at least the read scope")
	}
	seen := map[string]bool{}
	for _, sc := range values {
		if !oneOf(sc, ScopeRead, ScopeWrite, ScopeDelete) {
			return nil, invalid("Unknown scope " + QuoteName(sc))
		}
		seen[sc] = true
	}
	if requireRead && !seen[ScopeRead] {
		return nil, invalid("A connection needs at least the read scope")
	}
	// Always include read in suggested scopes when a client asked only for write or delete.
	seen[ScopeRead] = true
	out := make([]string, 0, 3)
	for _, sc := range []string{ScopeRead, ScopeWrite, ScopeDelete} {
		if seen[sc] {
			out = append(out, sc)
		}
	}
	return out, nil
}

func suggestComputerName(userAgent string) string {
	switch {
	case strings.Contains(userAgent, "Windows"):
		return "Windows"
	case strings.Contains(userAgent, "Macintosh"), strings.Contains(userAgent, "Mac OS X"):
		return "Mac"
	case strings.Contains(userAgent, "Linux"):
		return "Linux"
	default:
		return "Computer"
	}
}

func singleParam(values url.Values, key string) (string, bool, error) {
	list, ok := values[key]
	if !ok {
		return "", false, nil
	}
	if len(list) != 1 {
		return "", true, invalid("Duplicate parameter " + QuoteName(key))
	}
	return list[0], true, nil
}

type parsedOAuthRequest struct {
	ClientID      string
	Client        OAuthClientInfo
	RedirectURI   string
	RedirectURL   *url.URL
	RedirectLocal bool
	Scopes        []string
	CodeChallenge string
	State         string
}

func (s *Service) parseOAuthRequest(rawQuery string) (parsedOAuthRequest, error) {
	rawQuery = strings.TrimPrefix(rawQuery, "?")
	if len(rawQuery) > maxOAuthQueryLen {
		return parsedOAuthRequest{}, invalid("The authorization request is too long")
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return parsedOAuthRequest{}, invalid("The authorization request query is invalid")
	}
	for key, list := range values {
		if len(list) != 1 {
			return parsedOAuthRequest{}, invalid("Duplicate parameter " + QuoteName(key))
		}
	}
	clientID, _, err := singleParam(values, "client_id")
	if err != nil || clientID == "" {
		return parsedOAuthRequest{}, invalid("client_id is required")
	}
	client, err := s.unsealOAuthClient(clientID)
	if err != nil {
		return parsedOAuthRequest{}, invalid("Unknown or invalid client_id")
	}
	redirectURI, _, err := singleParam(values, "redirect_uri")
	if err != nil || redirectURI == "" {
		return parsedOAuthRequest{}, invalid("redirect_uri is required")
	}
	redirectURL, isLocal, ok := matchOAuthRedirectURI(client.RedirectURIs, redirectURI)
	if !ok {
		return parsedOAuthRequest{}, invalid("redirect_uri is not registered for this client")
	}
	responseType, _, err := singleParam(values, "response_type")
	if err != nil || responseType != "code" {
		return parsedOAuthRequest{}, invalid("response_type must be code")
	}
	method, _, err := singleParam(values, "code_challenge_method")
	if err != nil || method != "S256" {
		return parsedOAuthRequest{}, invalid("code_challenge_method must be S256")
	}
	challenge, _, err := singleParam(values, "code_challenge")
	if err != nil || !isValidCodeChallenge(challenge) {
		return parsedOAuthRequest{}, invalid("code_challenge must be a valid S256 challenge")
	}
	resource, hasResource, err := singleParam(values, "resource")
	if err != nil {
		return parsedOAuthRequest{}, err
	}
	expectedResource := oauthBaseURL(s.Cfg.BaseURL) + "/mcp"
	if hasResource && resource != expectedResource && resource != expectedResource+"/" {
		return parsedOAuthRequest{}, invalid("The requested resource does not match this server")
	}
	scopeRaw, _, err := singleParam(values, "scope")
	if err != nil {
		return parsedOAuthRequest{}, err
	}
	scopes, err := parseOAuthScopes(scopeRaw, false)
	if err != nil {
		return parsedOAuthRequest{}, err
	}
	state, _, err := singleParam(values, "state")
	if err != nil {
		return parsedOAuthRequest{}, err
	}
	if utf8.RuneCountInString(state) > maxOAuthStateLen {
		return parsedOAuthRequest{}, invalid("state is too long")
	}
	return parsedOAuthRequest{
		ClientID:      clientID,
		Client:        OAuthClientInfo{Name: client.Name, Program: matchKnownOAuthProgram(client.Name)},
		RedirectURI:   redirectURI,
		RedirectURL:   redirectURL,
		RedirectLocal: isLocal,
		Scopes:        scopes,
		CodeChallenge: challenge,
		State:         state,
	}, nil
}

// Authorize screen API

// OAuthClientInfo identifies the connecting program on the consent screen.
type OAuthClientInfo struct {
	Name    string  `json:"name"`
	Program *string `json:"program"`
}

// OAuthRedirectInfo describes where the browser returns after the decision.
type OAuthRedirectInfo struct {
	Host  string `json:"host"`
	Local bool   `json:"local"`
}

// OAuthWorkspace is a workspace where the person may connect a program.
type OAuthWorkspace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// OAuthRequestInfo is returned by GET /api/v1/oauth/request.
type OAuthRequestInfo struct {
	Client     OAuthClientInfo   `json:"client"`
	Redirect   OAuthRedirectInfo `json:"redirect"`
	Scopes     []string          `json:"scopes"`
	Workspaces []OAuthWorkspace  `json:"workspaces"`
	Computer   string            `json:"computer"`
	// Connected holds the computers where this program is connected already. A sign-in with the same name takes the place of the old one.
	Connected []string `json:"connected"`
}

func eligibleOAuthWorkspaces(ctx context.Context, q *store.Q, userID string) ([]OAuthWorkspace, error) {
	var out []OAuthWorkspace
	err := q.Select(ctx, &out, `SELECT w.id, w.name, w.slug
		FROM workspaces w
		JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = ?
		WHERE NOT wm.limited AND wm.role IN ('owner', 'admin', 'member')
		ORDER BY LOWER(w.name), w.id`, userID)
	return orEmpty(out), err
}

// OAuthRequest validates the /oauth/authorize query string for a browser session
// and returns the details needed to display the consent screen.
func (s *Service) OAuthRequest(ctx context.Context, a Actor, rawQuery, userAgent string) (OAuthRequestInfo, error) {
	if _, err := s.limits.take(limit{"oauth-request:" + addressKey(a.IP), oauthRateMax}); err != nil {
		return OAuthRequestInfo{}, err
	}
	if err := a.Person(); err != nil {
		return OAuthRequestInfo{}, err
	}
	req, err := s.parseOAuthRequest(rawQuery)
	if err != nil {
		return OAuthRequestInfo{}, err
	}
	workspaces, err := eligibleOAuthWorkspaces(ctx, s.DB.Q(), a.UserID)
	if err != nil {
		return OAuthRequestInfo{}, err
	}
	var connected []string
	if err := s.DB.Q().Select(ctx, &connected, `SELECT DISTINCT k.name FROM api_keys k JOIN users u ON u.id = k.user_id
		WHERE u.owner_id = ? AND u.agent_type = ? AND u.program_of IS NULL AND u.disabled_at IS NULL AND k.kind = ? AND k.revoked_at IS NULL
			AND (u.program = ? OR (u.program IS NULL AND u.name = ?)) ORDER BY k.name`,
		a.UserID, agentProgram, apiKeyKindBrowser, deref(req.Client.Program), req.Client.Name); err != nil {
		return OAuthRequestInfo{}, err
	}
	return OAuthRequestInfo{
		Client:     req.Client,
		Redirect:   OAuthRedirectInfo{Host: req.RedirectURL.Host, Local: req.RedirectLocal},
		Scopes:     req.Scopes,
		Workspaces: workspaces,
		Computer:   suggestComputerName(userAgent),
		Connected:  orEmpty(connected),
	}, nil
}

// OAuthDecisionInput is the JSON body for POST /api/v1/oauth/decision.
type OAuthDecisionInput struct {
	Request     string   `json:"request"`
	Allow       bool     `json:"allow"`
	WorkspaceID *string  `json:"workspace_id"`
	Scopes      []string `json:"scopes"`
	Computer    string   `json:"computer"`
}

// OAuthDecisionOutput tells the web app where to redirect the browser.
type OAuthDecisionOutput struct {
	RedirectTo string `json:"redirect_to"`
}

func (s *Service) oauthRedirectURL(base *url.URL, state string, extra map[string]string) string {
	u := *base
	q := u.Query()
	for k, v := range extra {
		q.Set(k, v)
	}
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", oauthBaseURL(s.Cfg.BaseURL))
	u.RawQuery = q.Encode()
	return u.String()
}

// DecideOAuth records the browser user's Allow or Deny decision and returns the
// redirect address. Validation errors never redirect.
func (s *Service) DecideOAuth(ctx context.Context, a Actor, in OAuthDecisionInput) (OAuthDecisionOutput, error) {
	if _, err := s.limits.take(limit{"oauth-decision:" + addressKey(a.IP), oauthRateMax}); err != nil {
		return OAuthDecisionOutput{}, err
	}
	if err := a.Person(); err != nil {
		return OAuthDecisionOutput{}, err
	}
	req, err := s.parseOAuthRequest(in.Request)
	if err != nil {
		return OAuthDecisionOutput{}, err
	}
	if !in.Allow {
		return OAuthDecisionOutput{
			RedirectTo: s.oauthRedirectURL(req.RedirectURL, req.State, map[string]string{"error": "access_denied"}),
		}, nil
	}
	computer, err := line("Computer", in.Computer, 1, 60)
	if err != nil {
		return OAuthDecisionOutput{}, err
	}
	scopes, err := normalizeOAuthScopes(in.Scopes, true)
	if err != nil {
		return OAuthDecisionOutput{}, err
	}
	workspaceID := optional(strings.TrimSpace(deref(in.WorkspaceID)))
	code := randomToken(oauthCodePrefix)
	now := s.clock().UnixMilli()
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if err := stillSignedIn(ctx, q, a); err != nil {
			return err
		}
		if workspaceID != nil {
			if _, err := s.workspaceRole(ctx, q, a, *workspaceID, canWrite); err != nil {
				return err
			}
		} else {
			eligible, err := eligibleOAuthWorkspaces(ctx, q, a.UserID)
			if err != nil {
				return err
			}
			if len(eligible) == 0 {
				return fail(http.StatusForbidden, "forbidden", "You have no workspace where you can connect a program")
			}
		}
		return q.Insert(ctx, "oauth_codes",
			"code_hash, user_id, workspace_id, scopes, client_id, client_name, client_program, redirect_uri, code_challenge, computer, expires_at, created_at",
			hashToken(code), a.UserID, workspaceID, strings.Join(scopes, ","), req.ClientID, req.Client.Name, req.Client.Program,
			req.RedirectURI, req.CodeChallenge, computer, now+oauthCodeLifetime.Milliseconds(), now)
	})
	if err != nil {
		return OAuthDecisionOutput{}, err
	}
	return OAuthDecisionOutput{
		RedirectTo: s.oauthRedirectURL(req.RedirectURL, req.State, map[string]string{"code": code}),
	}, nil
}

// Token endpoint (RFC 6749, RFC 7636, OAuth 2.1)

// OAuthTokenInput carries form parameters for POST /oauth/token.
type OAuthTokenInput struct {
	GrantType    string
	Code         string
	RedirectURI  string
	ClientID     string
	CodeVerifier string
	RefreshToken string
}

// OAuthTokenOutput is the JSON answer of POST /oauth/token.
type OAuthTokenOutput struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// ExchangeOAuthToken handles authorization_code and refresh_token grants.
func (s *Service) ExchangeOAuthToken(ctx context.Context, in OAuthTokenInput, ip string) (OAuthTokenOutput, error) {
	if _, err := s.limits.take(limit{"oauth-token:" + addressKey(ip), oauthRateMax}); err != nil {
		return OAuthTokenOutput{}, oauthErr(http.StatusTooManyRequests, "temporarily_unavailable", "Too many attempts. Try again in a few minutes")
	}
	switch in.GrantType {
	case "authorization_code":
		return s.exchangeOAuthCode(ctx, in, ip)
	case "refresh_token":
		return s.refreshOAuthToken(ctx, in, ip)
	case "":
		return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "invalid_request", "grant_type is required")
	default:
		return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "unsupported_grant_type", "Unsupported grant_type")
	}
}

type oauthCodeRow struct {
	CodeHash      string  `db:"code_hash"`
	UserID        string  `db:"user_id"`
	WorkspaceID   *string `db:"workspace_id"`
	Scopes        string  `db:"scopes"`
	ClientID      string  `db:"client_id"`
	ClientName    string  `db:"client_name"`
	ClientProgram *string `db:"client_program"`
	RedirectURI   string  `db:"redirect_uri"`
	CodeChallenge string  `db:"code_challenge"`
	Computer      string  `db:"computer"`
	ExpiresAt     int64   `db:"expires_at"`
	UsedAt        *int64  `db:"used_at"`
	APIKeyID      *string `db:"api_key_id"`
}

func (s *Service) exchangeOAuthCode(ctx context.Context, in OAuthTokenInput, ip string) (OAuthTokenOutput, error) {
	if in.Code == "" || in.RedirectURI == "" || in.ClientID == "" || in.CodeVerifier == "" {
		return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "invalid_request", "code, redirect_uri, client_id, and code_verifier are required")
	}
	if _, err := s.unsealOAuthClient(in.ClientID); err != nil {
		return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "invalid_client", "Unknown or invalid client_id")
	}
	if !strings.HasPrefix(in.Code, oauthCodePrefix) || !isValidCodeVerifier(in.CodeVerifier) {
		return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "invalid_grant", "The authorization code or verifier is not valid")
	}
	codeHash := hashToken(in.Code)
	var peek struct {
		UserID      string  `db:"user_id"`
		WorkspaceID *string `db:"workspace_id"`
	}
	if err := s.DB.Q().Get(ctx, &peek, `SELECT user_id, workspace_id FROM oauth_codes WHERE code_hash = ?`, codeHash); err != nil {
		if store.NotFound(err) {
			return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "invalid_grant", "The authorization code is not valid")
		}
		return OAuthTokenOutput{}, err
	}
	var out OAuthTokenOutput
	var protoErr error
	now := s.clock().UnixMilli()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		// Lock candidate workspaces in ID order before locking the user, matching lockAgent order.
		var wsIDs []string
		if peek.WorkspaceID != nil {
			wsIDs = []string{*peek.WorkspaceID}
		} else {
			if err := q.Select(ctx, &wsIDs, `SELECT DISTINCT wm.workspace_id FROM workspace_members wm
				JOIN users u ON u.id = wm.user_id
				WHERE u.id = ? OR (u.kind = 'agent' AND u.agent_type = ? AND u.owner_id = ? AND u.program_of IS NULL)
				ORDER BY wm.workspace_id`, peek.UserID, agentProgram, peek.UserID); err != nil {
				return err
			}
		}
		for _, wsID := range wsIDs {
			if err := q.Lock(ctx, "workspaces", wsID); err != nil && !store.NotFound(err) {
				return err
			}
		}
		u, err := lockUser(ctx, q, peek.UserID)
		if err != nil {
			if err == errNotFound {
				protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The account is no longer available")
				return nil
			}
			return err
		}
		var row oauthCodeRow
		if err := q.Get(ctx, &row, `SELECT code_hash, user_id, workspace_id, scopes, client_id, client_name, client_program,
			redirect_uri, code_challenge, computer, expires_at, used_at, api_key_id FROM oauth_codes WHERE code_hash = ?`, codeHash); err != nil {
			if store.NotFound(err) {
				protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The authorization code is not valid")
				return nil
			}
			return err
		}
		owner := Actor{UserID: u.ID, Name: u.Name, Kind: u.Kind, IsAdmin: u.IsAdmin, Via: "web", IP: ip}
		if row.UsedAt != nil {
			if row.APIKeyID != nil {
				if n, err := q.ExecN(ctx, `UPDATE api_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now, *row.APIKeyID); err != nil {
					return err
				} else if n > 0 {
					s.wakeEnded(q, *row.APIKeyID)
					if err := s.audit(ctx, q, owner, "oauth.code_reused", "api_key", *row.APIKeyID, map[string]any{"client": row.ClientName}); err != nil {
						return err
					}
				}
			}
			protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "This authorization code was already used")
			return nil
		}
		if row.ExpiresAt <= now {
			protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The authorization code has expired")
			return nil
		}
		if err := q.Exec(ctx, `UPDATE oauth_codes SET used_at = ? WHERE code_hash = ?`, now, codeHash); err != nil {
			return err
		}
		if row.ClientID != in.ClientID || row.RedirectURI != in.RedirectURI {
			protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The authorization code does not match this client or redirect_uri")
			return nil
		}
		sum := sha256.Sum256([]byte(in.CodeVerifier))
		gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
		if subtle.ConstantTimeCompare([]byte(gotChallenge), []byte(row.CodeChallenge)) != 1 {
			protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The code_verifier is not valid")
			return nil
		}
		if u.Kind != "human" || u.DisabledAt != nil {
			protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "This account cannot connect a program")
			return nil
		}
		var targetWorkspaces []string
		if row.WorkspaceID != nil {
			if _, err := s.workspaceRole(ctx, q, owner, *row.WorkspaceID, canWrite); err != nil {
				protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "You no longer have access to connect a program in this workspace")
				return nil
			}
			targetWorkspaces = []string{*row.WorkspaceID}
		} else {
			eligible, err := eligibleOAuthWorkspaces(ctx, q, u.ID)
			if err != nil {
				return err
			}
			if len(eligible) == 0 {
				protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "You no longer have access to connect a program")
				return nil
			}
			for _, w := range eligible {
				targetWorkspaces = append(targetWorkspaces, w.ID)
			}
		}
		agentID, err := s.findOrCreateProgramAgent(ctx, q, owner, row, targetWorkspaces, now)
		if err != nil {
			return err
		}
		// Revoke any previous browser connection for the same program and computer name.
		var replaced []string
		if err := q.Select(ctx, &replaced, `SELECT id FROM api_keys WHERE user_id = ? AND kind = ? AND name = ? AND revoked_at IS NULL`,
			agentID, apiKeyKindBrowser, row.Computer); err != nil {
			return err
		}
		for _, oldID := range replaced {
			if err := q.Exec(ctx, `UPDATE api_keys SET revoked_at = ? WHERE id = ?`, now, oldID); err != nil {
				return err
			}
			s.wakeEnded(q, oldID)
			if err := s.audit(ctx, q, owner, "oauth.ended", "api_key", oldID, map[string]any{"reason": "replaced", "computer": row.Computer}); err != nil {
				return err
			}
		}
		keyID := store.NewID()
		noKeyHash := hashToken(randomToken("oauth-no-key-"))
		if err := q.Insert(ctx, "api_keys", "id, user_id, kind, name, prefix, key_hash, scopes, limited, own_names, created_at",
			keyID, agentID, apiKeyKindBrowser, row.Computer, "oauth", noKeyHash, row.Scopes, false, false, now); err != nil {
			return err
		}
		// The same program goes on, so its automations do too, with what the new key may do.
		for _, oldID := range replaced {
			if err := q.Exec(ctx, `UPDATE automation_rules SET key_id = ? WHERE key_id = ?`, keyID, oldID); err != nil {
				return err
			}
		}
		if err := s.markNewsTold(ctx, q, newsScopeKey, keyID, now); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE oauth_codes SET api_key_id = ? WHERE code_hash = ?`, keyID, codeHash); err != nil {
			return err
		}
		out, err = issueOAuthTokens(ctx, q, keyID, row.ClientID, row.Scopes, now)
		if err != nil {
			return err
		}
		return s.audit(ctx, q, owner, "oauth.connected", "api_key", keyID, map[string]any{
			"agent_id": agentID, "computer": row.Computer, "client": row.ClientName,
			"scopes": strings.Split(row.Scopes, ","), "workspace_id": row.WorkspaceID,
		})
	})
	if err != nil {
		return OAuthTokenOutput{}, err
	}
	if protoErr != nil {
		return OAuthTokenOutput{}, protoErr
	}
	return out, nil
}

func (s *Service) findOrCreateProgramAgent(ctx context.Context, q *store.Q, owner Actor, row oauthCodeRow, targetWorkspaces []string, now int64) (string, error) {
	var candidates []struct {
		ID      string  `db:"id"`
		Name    string  `db:"name"`
		Program *string `db:"program"`
	}
	if row.ClientProgram != nil {
		if err := q.Select(ctx, &candidates, `SELECT id, name, program FROM users
			WHERE kind = 'agent' AND agent_type = ? AND owner_id = ? AND program_of IS NULL AND disabled_at IS NULL AND program = ?
			ORDER BY id`, agentProgram, owner.UserID, *row.ClientProgram); err != nil {
			return "", err
		}
	} else {
		if err := q.Select(ctx, &candidates, `SELECT id, name, program FROM users
			WHERE kind = 'agent' AND agent_type = ? AND owner_id = ? AND program_of IS NULL AND disabled_at IS NULL AND program IS NULL
			ORDER BY id`, agentProgram, owner.UserID); err != nil {
			return "", err
		}
	}
	targetSet := make(map[string]bool, len(targetWorkspaces))
	for _, wsID := range targetWorkspaces {
		targetSet[wsID] = true
	}
	wantNorm := store.Normalize(row.ClientName)
	var chosenID string
	var chosenMembers map[string]bool
	for _, c := range candidates {
		if row.ClientProgram == nil && store.Normalize(c.Name) != wantNorm {
			continue
		}
		var memberWS []string
		if err := q.Select(ctx, &memberWS, `SELECT workspace_id FROM workspace_members WHERE user_id = ?`, c.ID); err != nil {
			return "", err
		}
		memberSet := make(map[string]bool, len(memberWS))
		inTarget, outside := 0, false
		for _, wsID := range memberWS {
			memberSet[wsID] = true
			if targetSet[wsID] {
				inTarget++
			} else {
				outside = true
			}
		}
		if row.WorkspaceID != nil {
			if len(memberWS) == 1 && memberSet[*row.WorkspaceID] {
				return c.ID, nil
			}
			continue
		}
		// For "all", pick a program agent that is in at least one target workspace and in no other.
		if inTarget > 0 && !outside && (chosenID == "" || inTarget > len(chosenMembers)) {
			chosenID, chosenMembers = c.ID, memberSet
		}
	}
	if chosenID != "" {
		var events changes
		for _, wsID := range targetWorkspaces {
			if chosenMembers[wsID] {
				continue
			}
			if err := q.Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", wsID, chosenID, "member", now); err != nil {
				return "", err
			}
			events = append(events, Event{WorkspaceID: wsID, Kind: "member.created", NewValue: &chosenID})
		}
		if len(events) > 0 {
			if err := s.record(ctx, q, owner, events...); err != nil {
				return "", err
			}
		}
		return chosenID, nil
	}
	name := row.ClientName
	if row.ClientProgram != nil {
		if label := knownProgramLabel(*row.ClientProgram); label != "" {
			name = label
		}
	}
	var err error
	if name, err = line("Name", name, 1, 80); err != nil {
		return "", err
	}
	agentID := store.NewID()
	if err := q.Insert(ctx, "users", "id, kind, agent_type, owner_id, program, name, created_at, updated_at",
		agentID, "agent", agentProgram, owner.UserID, row.ClientProgram, name, now, now); err != nil {
		return "", err
	}
	var events changes
	for _, wsID := range targetWorkspaces {
		if err := q.Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", wsID, agentID, "member", now); err != nil {
			return "", err
		}
		events = append(events, Event{WorkspaceID: wsID, Kind: "member.created", NewValue: &agentID})
	}
	if err := s.audit(ctx, q, owner, "agent.created", "user", agentID, map[string]any{"name": name, "workspace_id": row.WorkspaceID}); err != nil {
		return "", err
	}
	if err := s.record(ctx, q, owner, events...); err != nil {
		return "", err
	}
	return agentID, nil
}

func issueOAuthTokens(ctx context.Context, q *store.Q, apiKeyID, clientID, scopes string, now int64) (OAuthTokenOutput, error) {
	refresh := randomToken(OAuthRefreshPrefix)
	if err := q.Insert(ctx, "oauth_tokens", "token_hash, api_key_id, kind, client_id, expires_at, created_at",
		hashToken(refresh), apiKeyID, "refresh", clientID, now+oauthRefreshLifetime.Milliseconds(), now); err != nil {
		return OAuthTokenOutput{}, err
	}
	return issueOAuthAccess(ctx, q, apiKeyID, clientID, scopes, refresh, now)
}

// issueOAuthAccess gives out a new access token next to a refresh token that is stored already.
func issueOAuthAccess(ctx context.Context, q *store.Q, apiKeyID, clientID, scopes, refresh string, now int64) (OAuthTokenOutput, error) {
	access := randomToken(OAuthAccessPrefix)
	if err := q.Insert(ctx, "oauth_tokens", "token_hash, api_key_id, kind, client_id, expires_at, created_at",
		hashToken(access), apiKeyID, "access", clientID, now+oauthAccessLifetime.Milliseconds(), now); err != nil {
		return OAuthTokenOutput{}, err
	}
	return OAuthTokenOutput{
		AccessToken:  access,
		TokenType:    "Bearer",
		ExpiresIn:    int64(oauthAccessLifetime / time.Second),
		RefreshToken: refresh,
		Scope:        strings.ReplaceAll(scopes, ",", " "),
	}, nil
}

func (s *Service) refreshOAuthToken(ctx context.Context, in OAuthTokenInput, ip string) (OAuthTokenOutput, error) {
	if in.RefreshToken == "" || in.ClientID == "" {
		return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "invalid_request", "refresh_token and client_id are required")
	}
	if _, err := s.unsealOAuthClient(in.ClientID); err != nil {
		return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "invalid_client", "Unknown or invalid client_id")
	}
	if !strings.HasPrefix(in.RefreshToken, OAuthRefreshPrefix) {
		return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "invalid_grant", "The refresh token is not valid")
	}
	tokenHash := hashToken(in.RefreshToken)
	var apiKeyID string
	if err := s.DB.Q().Get(ctx, &apiKeyID, `SELECT api_key_id FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh'`, tokenHash); err != nil {
		if store.NotFound(err) {
			return OAuthTokenOutput{}, oauthErr(http.StatusBadRequest, "invalid_grant", "The refresh token is not valid")
		}
		return OAuthTokenOutput{}, err
	}
	var out OAuthTokenOutput
	var protoErr error
	now := s.clock().UnixMilli()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "api_keys", apiKeyID); err != nil {
			if store.NotFound(err) {
				protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The refresh token is not valid")
				return nil
			}
			return err
		}
		var tok struct {
			APIKeyID   string `db:"api_key_id"`
			ClientID   string `db:"client_id"`
			ExpiresAt  int64  `db:"expires_at"`
			ReplacedAt *int64 `db:"replaced_at"`
			Successor  string `db:"successor"`
		}
		if err := q.Get(ctx, &tok, `SELECT api_key_id, client_id, expires_at, replaced_at, successor FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh'`, tokenHash); err != nil {
			if store.NotFound(err) {
				protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The refresh token is not valid")
				return nil
			}
			return err
		}
		if tok.ClientID != in.ClientID || tok.ExpiresAt <= now {
			protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The refresh token is not valid")
			return nil
		}
		a, err := s.keyActorQ(ctx, q, "k.id = ? AND k.kind = 'browser'", tok.APIKeyID, "mcp", ip)
		if err != nil {
			if status, _, _ := StatusOf(err); status == http.StatusUnauthorized {
				protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The connection is no longer active")
				return nil
			}
			return err
		}
		scopes := strings.Join(a.Scopes, ",")
		sealFor := "oauth-refresh:" + tokenHash
		if tok.ReplacedAt == nil {
			if out, err = issueOAuthTokens(ctx, q, tok.APIKeyID, tok.ClientID, scopes, now); err != nil {
				return err
			}
			return q.Exec(ctx, `UPDATE oauth_tokens SET replaced_at = ?, successor = ? WHERE token_hash = ?`,
				now, s.seal(sealFor, out.RefreshToken), tokenHash)
		}
		// Several sessions of one program may renew at the same moment. Within the grace they
		// all get the same successor, so a connection never has two chains of tokens.
		if now-*tok.ReplacedAt < oauthRefreshGrace.Milliseconds() {
			successor, err := s.unseal(sealFor, tok.Successor)
			if err != nil {
				return err
			}
			var unused int
			if err := q.Get(ctx, &unused, `SELECT COUNT(*) FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh' AND replaced_at IS NULL`, hashToken(successor)); err != nil {
				return err
			}
			if unused > 0 {
				out, err = issueOAuthAccess(ctx, q, tok.APIKeyID, tok.ClientID, scopes, successor, now)
				return err
			}
		}
		var ownerID string
		_ = q.Get(ctx, &ownerID, `SELECT COALESCE(owner_id, id) FROM users WHERE id = ?`, a.AgentID)
		if err := q.Exec(ctx, `UPDATE api_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now, tok.APIKeyID); err != nil {
			return err
		}
		s.wakeEnded(q, tok.APIKeyID)
		if err := s.audit(ctx, q, Actor{UserID: ownerID, Via: "web", IP: ip}, "oauth.refresh_reused", "api_key", tok.APIKeyID, nil); err != nil {
			return err
		}
		protoErr = oauthErr(http.StatusBadRequest, "invalid_grant", "The refresh token was already used")
		return nil
	})
	if err != nil {
		return OAuthTokenOutput{}, err
	}
	if protoErr != nil {
		return OAuthTokenOutput{}, protoErr
	}
	return out, nil
}

// RevokeOAuthToken ends the whole browser connection belonging to token (RFC 7009).
// Unknown or non-OAuth tokens succeed silently.
func (s *Service) RevokeOAuthToken(ctx context.Context, token, ip string) error {
	if _, err := s.limits.take(limit{"oauth-revoke:" + addressKey(ip), oauthRateMax}); err != nil {
		return oauthErr(http.StatusTooManyRequests, "temporarily_unavailable", "Too many attempts. Try again in a few minutes")
	}
	if !strings.HasPrefix(token, OAuthAccessPrefix) && !strings.HasPrefix(token, OAuthRefreshPrefix) {
		return nil
	}
	now := s.clock().UnixMilli()
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var row struct {
			APIKeyID string `db:"api_key_id"`
			OwnerID  string `db:"owner_id"`
		}
		err := q.Get(ctx, &row, `SELECT t.api_key_id, COALESCE(u.owner_id, u.id) AS owner_id
			FROM oauth_tokens t
			JOIN api_keys k ON k.id = t.api_key_id
			JOIN users u ON u.id = k.user_id
			WHERE t.token_hash = ? AND k.kind = 'browser' AND k.revoked_at IS NULL`, hashToken(token))
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if n, err := q.ExecN(ctx, `UPDATE api_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now, row.APIKeyID); err != nil {
			return err
		} else if n > 0 {
			s.wakeEnded(q, row.APIKeyID)
			return s.audit(ctx, q, Actor{UserID: row.OwnerID, Via: "web", IP: ip}, "oauth.ended", "api_key", row.APIKeyID, map[string]any{"reason": "revoked"})
		}
		return nil
	})
}

// OAuthAccessActor resolves a bearer MCP OAuth access token. It is called only for /mcp.
func (s *Service) OAuthAccessActor(ctx context.Context, token, ip string) (Actor, error) {
	if !strings.HasPrefix(token, OAuthAccessPrefix) {
		return Actor{}, fail(http.StatusUnauthorized, "bad_key", "The access token is not valid")
	}
	q := s.DB.Q()
	var apiKeyID string
	err := q.Get(ctx, &apiKeyID, `SELECT api_key_id FROM oauth_tokens WHERE token_hash = ? AND kind = 'access' AND expires_at > ?`,
		hashToken(token), s.clock().UnixMilli())
	if store.NotFound(err) {
		return Actor{}, fail(http.StatusUnauthorized, "bad_key", "The access token is not valid")
	}
	if err != nil {
		return Actor{}, err
	}
	return s.keyActorQ(ctx, q, "k.id = ? AND k.kind = 'browser'", apiKeyID, "mcp", ip)
}

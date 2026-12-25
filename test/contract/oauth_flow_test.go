package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func oauthPKCE(verifier string) (string, string) {
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func sendRoot(t *testing.T, srv *server, method, path, contentType string, body []byte, bearer string) (int, http.Header, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.url+path, r)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-Forwarded-For", "10.88.88.1")
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, raw
}

// TestOAuthConnect checks the full MCP OAuth 2.1 flow outside /api/v1 together
// with the browser-session /oauth/request and /oauth/decision endpoints.
func TestOAuthConnect(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	user := w.callers[member]
	key := w.callers[adminKey]

	// 1. Metadata endpoints.
	for _, path := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/mcp",
	} {
		status, _, body := sendRoot(t, w.srv, "GET", path, "", nil, "")
		if status != 200 {
			t.Fatalf("GET %s: status %d, body %s", path, status, body)
		}
		var meta obj
		if err := json.Unmarshal(body, &meta); err != nil {
			t.Fatalf("GET %s: invalid JSON: %v", path, err)
		}
		if str(meta, "resource") != w.srv.url+"/mcp" {
			t.Fatalf("GET %s: resource = %q, want %q", path, str(meta, "resource"), w.srv.url+"/mcp")
		}
	}
	status, _, body := sendRoot(t, w.srv, "GET", "/.well-known/oauth-authorization-server", "", nil, "")
	if status != 200 {
		t.Fatalf("GET oauth-authorization-server: status %d, body %s", status, body)
	}
	var srvMeta obj
	if err := json.Unmarshal(body, &srvMeta); err != nil {
		t.Fatalf("GET oauth-authorization-server: invalid JSON: %v", err)
	}
	if srvMeta["authorization_response_iss_parameter_supported"] != true {
		t.Fatalf("expected authorization_response_iss_parameter_supported=true, got %v", srvMeta)
	}

	// 2. Dynamic client registration (RFC 7591).
	regBody, _ := json.Marshal(obj{
		"client_name":                "Claude Code",
		"redirect_uris":              []string{"http://127.0.0.1:4100/cb"},
		"token_endpoint_auth_method": "client_secret_post",
	})
	status, _, body = sendRoot(t, w.srv, "POST", "/oauth/register", "application/json", regBody, "")
	if status != 201 {
		t.Fatalf("POST /oauth/register: status %d, body %s", status, body)
	}
	var reg obj
	if err := json.Unmarshal(body, &reg); err != nil {
		t.Fatalf("POST /oauth/register: invalid JSON: %v", err)
	}
	clientID := str(reg, "client_id")
	if clientID == "" || str(reg, "token_endpoint_auth_method") != "none" {
		t.Fatalf("unexpected registration response: %v", reg)
	}

	// 3. Authorize page.
	verifier, challenge := oauthPKCE("contract-pkce-verifier-string-with-43-plus-chars-1")
	rawQuery := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {"http://127.0.0.1:4200/cb"},
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"scope":                 {"read write"},
		"state":                 {"st-123"},
		"resource":              {w.srv.url + "/mcp"},
	}.Encode()
	// The page is the web app. The program of this suite can be built without it, and then says so.
	status, hdr, page := sendRoot(t, w.srv, "GET", "/oauth/authorize?"+rawQuery, "", nil, "")
	if status != 200 && (status != 404 || !strings.Contains(string(page), "The web app is not part of this build")) {
		t.Fatalf("GET /oauth/authorize: status %d", status)
	}
	if !strings.Contains(hdr.Get("Cache-Control"), "no-store") || hdr.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("GET /oauth/authorize headers: Cache-Control=%q Referrer-Policy=%q", hdr.Get("Cache-Control"), hdr.Get("Referrer-Policy"))
	}

	// 4. Browser-session /oauth/request and API key refusal.
	key.send(t, "GET", "/oauth/request?"+rawQuery, nil).refused(t, 403, "session_required")
	refuse := obj{"request": rawQuery, "allow": false, "workspace_id": nil, "scopes": []string{}, "computer": ""}
	key.send(t, "POST", "/oauth/decision", refuse).refused(t, 403, "session_required")
	reqResp := user.send(t, "GET", "/oauth/request?"+rawQuery, nil).want(t, 200)
	var reqInfo obj
	if err := json.Unmarshal(reqResp.body, &reqInfo); err != nil {
		t.Fatalf("GET /oauth/request: invalid JSON: %v", err)
	}
	if str(reqInfo, "client", "name") != "Claude Code" {
		t.Fatalf("unexpected /oauth/request body: %v", reqInfo)
	}

	// 5. Refuse decision redirects with access_denied.
	refuseResp := user.object(t, "POST", "/oauth/decision", refuse, "{redirect_to: id}")
	refuseURL, err := url.Parse(str(refuseResp, "redirect_to"))
	if err != nil {
		t.Fatalf("invalid refuse redirect_to: %v", err)
	}
	if refuseURL.Query().Get("error") != "access_denied" || refuseURL.Query().Get("state") != "st-123" || refuseURL.Query().Get("iss") != w.srv.url {
		t.Fatalf("unexpected refuse redirect query: %s", refuseURL.RawQuery)
	}

	// 6. Allow decision returns authorization code.
	allowResp := user.object(t, "POST", "/oauth/decision", obj{
		"request":      rawQuery,
		"allow":        true,
		"workspace_id": str(w.ws, "id"),
		"scopes":       []string{"read", "write"},
		"computer":     "ContractMac",
	}, "{redirect_to: id}")
	allowURL, err := url.Parse(str(allowResp, "redirect_to"))
	if err != nil {
		t.Fatalf("invalid allow redirect_to: %v", err)
	}
	code := allowURL.Query().Get("code")
	if code == "" || allowURL.Query().Get("state") != "st-123" || allowURL.Query().Get("iss") != w.srv.url {
		t.Fatalf("unexpected allow redirect query: %s", allowURL.RawQuery)
	}

	// 7. Exchange code for tokens with PKCE.
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {"http://127.0.0.1:4200/cb"},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	}.Encode()
	status, hdr, body = sendRoot(t, w.srv, "POST", "/oauth/token", "application/x-www-form-urlencoded", []byte(form), "")
	if status != 200 {
		t.Fatalf("POST /oauth/token (code): status %d, body %s", status, body)
	}
	if !strings.Contains(hdr.Get("Cache-Control"), "no-store") {
		t.Fatalf("POST /oauth/token Cache-Control=%q", hdr.Get("Cache-Control"))
	}
	var tok obj
	if err := json.Unmarshal(body, &tok); err != nil {
		t.Fatalf("POST /oauth/token: invalid JSON: %v", err)
	}
	access := str(tok, "access_token")
	refresh := str(tok, "refresh_token")
	if !strings.HasPrefix(access, "kura_at_") || !strings.HasPrefix(refresh, "kura_rt_") {
		t.Fatalf("unexpected token prefixes: %v", tok)
	}

	// 8. Access token works on /mcp and is refused on /api/v1.
	mcpReq, _ := json.Marshal(obj{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": obj{
		"protocolVersion": "2025-03-26",
		"capabilities":    obj{},
		"clientInfo":      obj{"name": "contract", "version": "1.0"},
	}})
	status, _, body = sendRoot(t, w.srv, "POST", "/mcp", "application/json", mcpReq, access)
	if status != 200 {
		t.Fatalf("POST /mcp with access token: status %d, body %s", status, body)
	}
	badClient := &client{srv: w.srv, name: "oauth-at", token: access, ip: "10.88.88.2"}
	badClient.send(t, "GET", "/me", nil).refused(t, 401, "bad_key")

	// 9. Refresh token rotation.
	refreshForm := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
		"client_id":     {clientID},
	}.Encode()
	status, _, body = sendRoot(t, w.srv, "POST", "/oauth/token", "application/x-www-form-urlencoded", []byte(refreshForm), "")
	if status != 200 {
		t.Fatalf("POST /oauth/token (refresh): status %d, body %s", status, body)
	}
	var tok2 obj
	if err := json.Unmarshal(body, &tok2); err != nil {
		t.Fatalf("POST /oauth/token (refresh): invalid JSON: %v", err)
	}
	access2 := str(tok2, "access_token")
	refresh2 := str(tok2, "refresh_token")

	// 10. Revoke connection and confirm /mcp rejects the token.
	revokeForm := url.Values{"token": {refresh2}}.Encode()
	status, _, body = sendRoot(t, w.srv, "POST", "/oauth/revoke", "application/x-www-form-urlencoded", []byte(revokeForm), "")
	if status != 200 {
		t.Fatalf("POST /oauth/revoke: status %d, body %s", status, body)
	}
	status, hdr, _ = sendRoot(t, w.srv, "POST", "/mcp", "application/json", mcpReq, access2)
	if status != 401 || !strings.Contains(hdr.Get("WWW-Authenticate"), "invalid_token") {
		t.Fatalf("POST /mcp after revoke: status %d, WWW-Authenticate=%q", status, hdr.Get("WWW-Authenticate"))
	}
}

// TestTeamAgentsFlow checks POST /projects/{id}/team/agents with a paired runner.
func TestTeamAgentsFlow(t *testing.T) {
	t.Parallel()
	w := getWorld(t)
	owner := w.callers[member]
	nobody := w.callers[signedOut]
	key := w.callers[adminKey]
	projPath := "/projects/" + str(w.proj, "id") + "/team/agents"

	nobody.send(t, "POST", projPath, obj{"program": "codex"}).refused(t, 401, "unauthenticated")
	key.send(t, "POST", projPath, obj{"program": "codex"}).refused(t, 403, "session_required")

	code := owner.object(t, "POST", "/runners/code", nil, answerOf("POST /runners/code"))
	paired := nobody.object(t, "POST", "/runner/pair", obj{
		"code":     str(code, "code"),
		"name":     "TeamBox-" + str(code, "code"),
		"platform": "linux/amd64",
		"version":  "2.3.0",
	}, answerOf("POST /runner/pair"))
	runnerID := str(paired, "runner", "id")

	resp := owner.send(t, "POST", projPath, obj{
		"program":   "codex",
		"name":      "TeamCodex",
		"runner_id": runnerID,
	}).want(t, 200)
	var out obj
	if err := json.Unmarshal(resp.body, &out); err != nil {
		t.Fatalf("POST %s: invalid JSON: %v", projPath, err)
	}
	if str(out, "agent", "user", "id") == "" || str(out, "node", "id") == "" || str(out, "setup", "agent_id") == "" {
		t.Fatalf("unexpected team/agents response: %v", out)
	}
}

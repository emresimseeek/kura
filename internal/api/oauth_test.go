package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/mcp"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/service/servicetest"
	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func oauthPKCE(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func doReq(w *world, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(w.t.Context(), method, "http://kura.test"+target, body)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	w.ServeHTTP(rec, req)
	return rec
}

func TestOAuthFullFlowAndRefusals(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		var logBuf bytes.Buffer
		cfg := config.Config{
			DataDir: t.TempDir(), BaseURL: "http://kura.test", MaxUploadBytes: 1 << 20,
			SecretKey: bytes.Repeat([]byte{9}, 32), AllowPrivateWebhooks: true,
		}
		s, err := service.New(db, cfg, slog.New(slog.NewTextHandler(&logBuf, nil)), "test")
		if err != nil {
			t.Fatal(err)
		}
		s.HTTP = servicetest.LocalHTTP(t)
		srv := New(s, fstest.MapFS{"index.html": {Data: []byte("oauth-app")}})
		srv.Mux.Handle("/mcp", mcp.Handler(s, ActorOf))
		t.Cleanup(srv.Shutdown)
		w := &world{t: t, Server: srv, tokens: map[string]string{}}
		_, tok, err := s.Setup(t.Context(), service.SetupInput{
			Name: "Nora", Email: "nora@example.com", Password: password, Workspace: "Nova", Locale: "en",
		}, "192.0.2.1", "Macintosh")
		w.tokens["Nora"] = must(tok, err)(t)
		w.owner = must(s.SessionActor(t.Context(), tok, "192.0.2.1"))(t)
		w.ws = must(s.Workspaces(t.Context(), w.owner))(t)[0].ID
		w.p = must(s.CreateProject(t.Context(), w.owner, w.ws, service.ProjectInput{Name: ptr("Nova"), Key: ptr("NOVA")}))(t).ID

		ada := w.person("Ada")
		mia := w.person("Mia")
		w.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, limited, joined_at) VALUES (?, ?, 'viewer', FALSE, 1), (?, ?, 'member', TRUE, 1)`,
			w.ws, ada.UserID, w.ws, mia.UserID)

		// 1. 401 on /mcp with WWW-Authenticate resource_metadata (no error when no header, error=invalid_token when header sent).
		rec := doReq(w, http.MethodPost, "/mcp", strings.NewReader(`{}`), map[string]string{"Content-Type": "application/json"})
		if rec.Code != 401 {
			t.Fatalf("/mcp unauth status = %d", rec.Code)
		}
		wantMeta := `Bearer resource_metadata="http://kura.test/.well-known/oauth-protected-resource/mcp"`
		if got := rec.Header().Get("WWW-Authenticate"); got != wantMeta {
			t.Fatalf("WWW-Authenticate = %q, want %q", got, wantMeta)
		}
		rec = doReq(w, http.MethodPost, "/mcp", strings.NewReader(`{}`), map[string]string{"Authorization": "Bearer wrong"})
		if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != wantMeta+`, error="invalid_token"` {
			t.Fatalf("bad bearer /mcp: %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
		}
		// /api/v1 must NOT carry resource_metadata.
		rec = doReq(w, http.MethodGet, "/api/v1/me", nil, map[string]string{"Authorization": "Bearer wrong"})
		if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("bad bearer /api/v1: %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
		}

		// 2. Metadata endpoints.
		for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
			rec = doReq(w, http.MethodGet, path, nil, nil)
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"resource":"http://kura.test/mcp"`) {
				t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
			}
		}
		rec = doReq(w, http.MethodGet, "/.well-known/oauth-authorization-server", nil, nil)
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "client_id_metadata_document_supported") ||
			!strings.Contains(rec.Body.String(), `"authorization_response_iss_parameter_supported":true`) {
			t.Fatalf("as metadata: %d %s", rec.Code, rec.Body.String())
		}

		// 3. Dynamic client registration (including foreign https refusal and secret method downgraded to none).
		rec = doReq(w, http.MethodPost, "/oauth/register",
			strings.NewReader(`{"client_name":"Evil","redirect_uris":["https://evil.test/cb"]}`),
			map[string]string{"Content-Type": "application/json"})
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "invalid_redirect_uri") {
			t.Fatalf("foreign https register: %d %s", rec.Code, rec.Body.String())
		}
		rec = doReq(w, http.MethodPost, "/oauth/register",
			strings.NewReader(`{"client_name":"Claude Code","redirect_uris":["http://127.0.0.1:4100/callback"],"token_endpoint_auth_method":"client_secret_post"}`),
			map[string]string{"Content-Type": "application/json"})
		if rec.Code != 201 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
		}
		var reg service.OAuthRegisterOutput
		must(0, json.Unmarshal(rec.Body.Bytes(), &reg))(t)
		if reg.TokenEndpointAuthMethod != "none" || strings.Contains(rec.Body.String(), "client_secret") {
			t.Fatalf("unexpected register answer: %s", rec.Body.String())
		}
		otherRegRec := doReq(w, http.MethodPost, "/oauth/register",
			strings.NewReader(`{"client_name":"OpenCode","redirect_uris":["http://127.0.0.1:4100/callback"]}`),
			map[string]string{"Content-Type": "application/json"})
		var otherReg service.OAuthRegisterOutput
		must(0, json.Unmarshal(otherRegRec.Body.Bytes(), &otherReg))(t)

		// 4. GET /oauth/authorize serves app index with strict headers.
		verifier := "http-test-pkce-verifier-with-at-least-43-characters-long"
		challenge := oauthPKCE(verifier)
		state := "secret-state-token-value-123"
		authQuery := url.Values{
			"client_id":             {reg.ClientID},
			"redirect_uri":          {"http://127.0.0.1:4999/callback"}, // different port on loopback accepted
			"response_type":         {"code"},
			"code_challenge":        {challenge},
			"code_challenge_method": {"S256"},
			"scope":                 {"read write"},
			"state":                 {state},
			"resource":              {"http://kura.test/mcp"},
		}.Encode()
		rec = doReq(w, http.MethodGet, "/oauth/authorize?"+authQuery, nil, nil)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" || rec.Body.String() != "oauth-app" {
			t.Fatalf("authorize page: %d headers=%v body=%q", rec.Code, rec.Header(), rec.Body.String())
		}

		// 5. Request API: session required, API key refused, refusals for bad params.
		if rec := doReq(w, http.MethodGet, "/api/v1/oauth/request?"+authQuery, nil, nil); rec.Code != 401 {
			t.Fatalf("no session request: %d", rec.Code)
		}
		apiKey := w.key("read", "write")
		if rec := doReq(w, http.MethodGet, "/api/v1/oauth/request?"+authQuery, nil, apiKey); rec.Code != 403 {
			t.Fatalf("api key request: %d %s", rec.Code, rec.Body.String())
		}
		for name, mod := range map[string]func(q url.Values){
			"plain method":       func(q url.Values) { q.Set("code_challenge_method", "plain") },
			"no challenge":       func(q url.Values) { q.Del("code_challenge") },
			"other redirect":     func(q url.Values) { q.Set("redirect_uri", "http://evil.test/callback") },
			"other loopbackpath": func(q url.Values) { q.Set("redirect_uri", "http://127.0.0.1:4999/other") },
			"changed client_id":  func(q url.Values) { q.Set("client_id", reg.ClientID+"x") },
			"other resource":     func(q url.Values) { q.Set("resource", "https://other.test/mcp") },
			"unknown scope":      func(q url.Values) { q.Set("scope", "read admin") },
		} {
			q, _ := url.ParseQuery(authQuery)
			mod(q)
			if r := doReq(w, http.MethodGet, "/api/v1/oauth/request?"+q.Encode(), nil, w.session("Nora")); r.Code != 422 {
				t.Errorf("%s: got %d %s, want 422", name, r.Code, r.Body.String())
			}
		}

		// Valid request.
		noraHeaders := w.session("Nora")
		noraHeaders["User-Agent"] = "Mozilla/5.0 (Macintosh; Intel Mac OS X)"
		rec = doReq(w, http.MethodGet, "/api/v1/oauth/request?"+authQuery, nil, noraHeaders)
		if rec.Code != 200 {
			t.Fatalf("oauth request: %d %s", rec.Code, rec.Body.String())
		}
		var reqInfo service.OAuthRequestInfo
		must(0, json.Unmarshal(rec.Body.Bytes(), &reqInfo))(t)
		if reqInfo.Client.Program == nil || *reqInfo.Client.Program != "claude code" || reqInfo.Computer != "Mac" || !reqInfo.Redirect.Local || len(reqInfo.Workspaces) != 1 {
			t.Fatalf("unexpected request info: %+v", reqInfo)
		}

		// 6. Decision refusals: foreign origin, no session, api key, viewer, limited member, Deny.
		decisionBody := func(allow bool, wsID *string) io.Reader {
			b, _ := json.Marshal(service.OAuthDecisionInput{
				Request: authQuery, Allow: allow, WorkspaceID: wsID, Scopes: []string{"read", "write"}, Computer: "Mac",
			})
			return bytes.NewReader(b)
		}
		jsonH := func(base map[string]string) map[string]string {
			out := map[string]string{"Content-Type": "application/json"}
			for k, v := range base {
				out[k] = v
			}
			return out
		}
		foreign := jsonH(w.session("Nora"))
		foreign["Origin"] = "http://evil.test"
		if r := doReq(w, http.MethodPost, "/api/v1/oauth/decision", decisionBody(true, &w.ws), foreign); r.Code != 403 || !strings.Contains(r.Body.String(), "bad_origin") {
			t.Fatalf("foreign origin: %d %s", r.Code, r.Body.String())
		}
		if r := doReq(w, http.MethodPost, "/api/v1/oauth/decision", decisionBody(true, &w.ws), jsonH(nil)); r.Code != 401 {
			t.Fatalf("missing session decision: %d", r.Code)
		}
		if r := doReq(w, http.MethodPost, "/api/v1/oauth/decision", decisionBody(true, &w.ws), jsonH(apiKey)); r.Code != 403 {
			t.Fatalf("api key decision: %d", r.Code)
		}
		if r := doReq(w, http.MethodPost, "/api/v1/oauth/decision", decisionBody(true, &w.ws), jsonH(w.session("Ada"))); r.Code != 403 {
			t.Fatalf("viewer decision: %d", r.Code)
		}
		if r := doReq(w, http.MethodPost, "/api/v1/oauth/decision", decisionBody(true, &w.ws), jsonH(w.session("Mia"))); r.Code != 403 {
			t.Fatalf("limited decision: %d", r.Code)
		}
		rec = doReq(w, http.MethodPost, "/api/v1/oauth/decision", decisionBody(false, &w.ws), jsonH(w.session("Nora")))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "error=access_denied") || !strings.Contains(rec.Body.String(), "state="+state) {
			t.Fatalf("deny decision: %d %s", rec.Code, rec.Body.String())
		}

		// Allow decision.
		rec = doReq(w, http.MethodPost, "/api/v1/oauth/decision", decisionBody(true, &w.ws), jsonH(w.session("Nora")))
		if rec.Code != 200 {
			t.Fatalf("allow decision: %d %s", rec.Code, rec.Body.String())
		}
		var dec service.OAuthDecisionOutput
		must(0, json.Unmarshal(rec.Body.Bytes(), &dec))(t)
		redirU := must(url.Parse(dec.RedirectTo))(t)
		code := redirU.Query().Get("code")
		if code == "" || redirU.Query().Get("state") != state || redirU.Query().Get("iss") != "http://kura.test" {
			t.Fatalf("unexpected redirect_to: %s", dec.RedirectTo)
		}

		// 7. Token exchange refusals: wrong verifier, other client.
		postForm := func(path string, vals url.Values) *httptest.ResponseRecorder {
			return doReq(w, http.MethodPost, path, strings.NewReader(vals.Encode()), map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
			})
		}
		badVer := url.Values{
			"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {"http://127.0.0.1:4999/callback"},
			"client_id": {reg.ClientID}, "code_verifier": {strings.Repeat("x", 43)},
		}
		if r := postForm("/oauth/token", badVer); r.Code != 400 || !strings.Contains(r.Body.String(), "invalid_grant") {
			t.Fatalf("wrong verifier: %d %s", r.Code, r.Body.String())
		}
		// Fresh code for another client check.
		rec = doReq(w, http.MethodPost, "/api/v1/oauth/decision", decisionBody(true, &w.ws), jsonH(w.session("Nora")))
		must(0, json.Unmarshal(rec.Body.Bytes(), &dec))(t)
		codeOther := must(url.Parse(dec.RedirectTo))(t).Query().Get("code")
		if r := postForm("/oauth/token", url.Values{
			"grant_type": {"authorization_code"}, "code": {codeOther}, "redirect_uri": {"http://127.0.0.1:4999/callback"},
			"client_id": {otherReg.ClientID}, "code_verifier": {verifier},
		}); r.Code != 400 || !strings.Contains(r.Body.String(), "invalid_grant") {
			t.Fatalf("other client code: %d %s", r.Code, r.Body.String())
		}

		// Valid exchange.
		rec = doReq(w, http.MethodPost, "/api/v1/oauth/decision", decisionBody(true, &w.ws), jsonH(w.session("Nora")))
		must(0, json.Unmarshal(rec.Body.Bytes(), &dec))(t)
		code = must(url.Parse(dec.RedirectTo))(t).Query().Get("code")
		rec = postForm("/oauth/token", url.Values{
			"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {"http://127.0.0.1:4999/callback"},
			"client_id": {reg.ClientID}, "code_verifier": {verifier},
		})
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("token exchange: %d %s", rec.Code, rec.Body.String())
		}
		var tok1 service.OAuthTokenOutput
		must(0, json.Unmarshal(rec.Body.Bytes(), &tok1))(t)

		// 8. Access token works at /mcp tools/list, refused at /api/v1; refresh token refused at /mcp; API key still works.
		mcpList := func(bearer string) *httptest.ResponseRecorder {
			return doReq(w, http.MethodPost, "/mcp",
				strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`),
				map[string]string{
					"Authorization": "Bearer " + bearer,
					"Content-Type":  "application/json",
					"Accept":        "application/json, text/event-stream",
				})
		}
		rec = mcpList(tok1.AccessToken)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"whoami"`) {
			t.Fatalf("/mcp tools/list with access token: %d %s", rec.Code, rec.Body.String())
		}
		if r := doReq(w, http.MethodGet, "/api/v1/me", nil, map[string]string{"Authorization": "Bearer " + tok1.AccessToken}); r.Code != 401 || r.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("access token at /api/v1: %d %q", r.Code, r.Header().Get("WWW-Authenticate"))
		}
		if r := mcpList(tok1.RefreshToken); r.Code != 401 || !strings.Contains(r.Header().Get("WWW-Authenticate"), `error="invalid_token"`) {
			t.Fatalf("refresh token at /mcp: %d %q", r.Code, r.Header().Get("WWW-Authenticate"))
		}
		plainKey := strings.TrimPrefix(apiKey["Authorization"], "Bearer ")
		if r := mcpList(plainKey); r.Code != 200 {
			t.Fatalf("plain API key at /mcp: %d %s", r.Code, r.Body.String())
		}

		// 9. GET /api/v1/me/api-keys exposes kind: "browser".
		rec = doReq(w, http.MethodGet, "/api/v1/me/api-keys?agents=true", nil, w.session("Nora"))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"kind":"browser"`) || !strings.Contains(rec.Body.String(), `"name":"Mac"`) {
			t.Fatalf("api-keys list: %d %s", rec.Code, rec.Body.String())
		}

		// 10. Refresh -> new token works -> revoke ends connection -> unknown token revoke returns 200.
		rec = postForm("/oauth/token", url.Values{
			"grant_type": {"refresh_token"}, "refresh_token": {tok1.RefreshToken}, "client_id": {reg.ClientID},
		})
		if rec.Code != 200 {
			t.Fatalf("refresh: %d %s", rec.Code, rec.Body.String())
		}
		var tok2 service.OAuthTokenOutput
		must(0, json.Unmarshal(rec.Body.Bytes(), &tok2))(t)
		if r := mcpList(tok2.AccessToken); r.Code != 200 {
			t.Fatalf("refreshed access token: %d %s", r.Code, r.Body.String())
		}
		if r := postForm("/oauth/revoke", url.Values{"token": {tok2.RefreshToken}}); r.Code != 200 {
			t.Fatalf("revoke: %d", r.Code)
		}
		if r := postForm("/oauth/revoke", url.Values{"token": {"kura_rt_unknown"}}); r.Code != 200 {
			t.Fatalf("revoke unknown: %d", r.Code)
		}
		if r := mcpList(tok2.AccessToken); r.Code != 401 {
			t.Fatalf("after revoke /mcp: %d", r.Code)
		}

		// 11. Request logs must never contain queries, codes, verifiers, challenges, states, client_id, or tokens.
		logs := logBuf.String()
		for label, secret := range map[string]string{
			"client_id":     reg.ClientID,
			"code":          code,
			"code_other":    codeOther,
			"verifier":      verifier,
			"challenge":     challenge,
			"state":         state,
			"access_token":  tok1.AccessToken,
			"refresh_token": tok1.RefreshToken,
			"access_2":      tok2.AccessToken,
			"refresh_2":     tok2.RefreshToken,
			"query":         "code_challenge=",
		} {
			if strings.Contains(logs, secret) {
				t.Errorf("log leaked %s", label)
			}
		}
	})
}

func TestOAuthRegisterBodyLimitAndFormErrors(t *testing.T) {
	each(t, func(w *world) {
		huge := `{"client_name":"` + strings.Repeat("a", 9000) + `","redirect_uris":["http://127.0.0.1:4100/cb"]}`
		rec := doReq(w, http.MethodPost, "/oauth/register", strings.NewReader(huge), map[string]string{"Content-Type": "application/json"})
		if rec.Code != 413 {
			t.Fatalf("register >8KB: got %d %s, want 413", rec.Code, rec.Body.String())
		}
		// Duplicate form parameter and wrong Content-Type rejected on /oauth/token.
		rec = doReq(w, http.MethodPost, "/oauth/token",
			strings.NewReader("grant_type=authorization_code&grant_type=refresh_token"),
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "invalid_request") {
			t.Fatalf("duplicate form param: %d %s", rec.Code, rec.Body.String())
		}
		rec = doReq(w, http.MethodPost, "/oauth/token", strings.NewReader(`{}`), map[string]string{"Content-Type": "application/json"})
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "invalid_request") {
			t.Fatalf("wrong content-type: %d %s", rec.Code, rec.Body.String())
		}
	})
}

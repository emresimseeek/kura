package mcp

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

func TestSharedServerIsolatesCallers(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := t.Context()
		secret := must(w.CreateProject(ctx, w.owner, w.ws, service.ProjectInput{Name: ptr("Secret"), Key: ptr("SEC"), Visibility: ptr("private")}))(t)
		agentMem := must(w.CreateAgent(ctx, w.owner, w.ws, "LimitedAgent"))(t)
		limitedKeyRow, limitedTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			UserID: agentMem.User.ID, Name: "NoDelete", Scopes: []string{service.ScopeRead, service.ScopeWrite}, ProjectIDs: []string{w.p.ID},
		})
		must(limitedTok, err)(t)
		fullKeyRow, fullTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			Name: "WithDelete", Scopes: []string{service.ScopeRead, service.ScopeWrite, service.ScopeDelete},
		})
		must(fullTok, err)(t)

		type authKey struct{}
		newSrv := func() *httptest.Server {
			h := Handler(w.Service, func(ctx context.Context) service.Actor {
				a, _ := ctx.Value(authKey{}).(service.Actor)
				return a
			})
			srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				a, err := w.KeyActor(r.Context(), tok, "api", "")
				if err != nil {
					http.Error(rw, err.Error(), http.StatusUnauthorized)
					return
				}
				h.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), authKey{}, a)))
			}))
			t.Cleanup(srv.Close)
			return srv
		}
		srv := newSrv()

		post := func(endpoint, tok, body, session, ua string) (int, http.Header, string, error) {
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
			if err != nil {
				return 0, nil, "", err
			}
			r.Header.Set("Authorization", "Bearer "+tok)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			r.Header.Set("MCP-Protocol-Version", "2025-06-18")
			r.Header.Set("User-Agent", ua)
			if session != "" {
				r.Header.Set(sessionHeader, session)
			}
			res, err := http.DefaultClient.Do(r)
			if err != nil {
				return 0, nil, "", err
			}
			defer res.Body.Close()
			raw, err := io.ReadAll(res.Body)
			if err != nil {
				return 0, nil, "", err
			}
			return res.StatusCode, res.Header, string(raw), nil
		}
		initSession := func(endpoint, tok, clientName string) string {
			t.Helper()
			status, hdr, body, err := post(endpoint, tok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"`+clientName+`","version":"1"}}}`, "", "node")
			if err != nil || status != http.StatusOK || hdr.Get(sessionHeader) == "" {
				t.Fatalf("initialize failed: status=%d err=%v body=%s", status, err, body)
			}
			return hdr.Get(sessionHeader)
		}

		// Known user agent for the full caller so the two callers record distinct programs.
		knownKey := slices.Sorted(maps.Keys(service.KnownPrograms))[0]
		knownUA := knownKey + "/1.0"
		knownClient := service.KnownPrograms[knownKey] + " 1.0"

		// Order 1: key without delete initializes first, then key with delete.
		limitedSession := initSession(srv.URL, limitedTok, "opencode")
		otherAgent := must(w.CreateAgent(ctx, w.owner, w.ws, "FullAgent"))(t)
		otherAgentKey, otherAgentTok, err := w.CreateAPIKey(ctx, w.owner, service.APIKeyInput{
			UserID: otherAgent.User.ID, Name: "FullAgentKey", Scopes: []string{service.ScopeRead},
		})
		must(otherAgentTok, err)(t)
		otherSession := initSession(srv.URL, otherAgentTok, "codex-mcp-client")

		// Verify a key cannot borrow another key's session.
		if _, _, body, err := post(srv.URL, otherAgentTok, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`, limitedSession, "node"); err != nil || strings.Contains(body, "OpenCode") || !strings.Contains(body, "FullAgent") {
			t.Errorf("borrowed session leaked: err=%v body=%s", err, body)
		}
		_ = otherAgentKey
		_ = otherSession

		// Order 2: fresh handler where key with delete initializes first.
		srvRev := newSrv()
		for _, tc := range []struct {
			tok  string
			want bool
		}{{fullTok, true}, {limitedTok, false}} {
			_, _, body, err := post(srvRev.URL, tc.tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "", "node")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(body, `"delete_task"`); got != tc.want {
				t.Errorf("reverse order delete_task=%v, want %v", got, tc.want)
			}
		}

		const rounds = 40
		errs := make(chan error, rounds*8)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := range rounds {
				_, _, listBody, err := post(srv.URL, limitedTok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, limitedSession, "node")
				if err != nil || strings.Contains(listBody, `"delete_task"`) {
					errs <- fmt.Errorf("round %d: limited tools/list err=%v saw_delete=%v", i, err, strings.Contains(listBody, `"delete_task"`))
				}
				_, _, whoBody, err := post(srv.URL, limitedTok, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`, limitedSession, "node")
				if err != nil || !strings.Contains(whoBody, "LimitedAgent") || !strings.Contains(whoBody, w.p.ID) || strings.Contains(whoBody, "Olga") {
					errs <- fmt.Errorf("round %d: limited whoami err=%v body=%s", i, err, whoBody)
				}
				_, _, projBody, err := post(srv.URL, limitedTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}`, limitedSession, "node")
				if err != nil || !strings.Contains(projBody, w.p.Key) || strings.Contains(projBody, secret.Key) {
					errs <- fmt.Errorf("round %d: limited list_projects err=%v body=%s", i, err, projBody)
				}
				_, _, delBody, err := post(srv.URL, limitedTok, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delete_task","arguments":{"task_id":"NOVA-1"}}}`, limitedSession, "node")
				if err != nil || !strings.Contains(delBody, `"error"`) {
					errs <- fmt.Errorf("round %d: limited delete_task err=%v body=%s", i, err, delBody)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := range rounds {
				_, _, listBody, err := post(srv.URL, fullTok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "", knownUA)
				if err != nil || !strings.Contains(listBody, `"delete_task"`) {
					errs <- fmt.Errorf("round %d: full tools/list err=%v body=%s", i, err, listBody)
				}
				_, _, whoBody, err := post(srv.URL, fullTok, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`, "", knownUA)
				if err != nil || !strings.Contains(whoBody, "Olga") || strings.Contains(whoBody, "LimitedAgent") || strings.Contains(whoBody, "limited_to_project_ids") {
					errs <- fmt.Errorf("round %d: full whoami err=%v body=%s", i, err, whoBody)
				}
				_, _, projBody, err := post(srv.URL, fullTok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}`, "", knownUA)
				if err != nil || !strings.Contains(projBody, w.p.Key) || !strings.Contains(projBody, secret.Key) {
					errs <- fmt.Errorf("round %d: full list_projects err=%v body=%s", i, err, projBody)
				}
			}
		}()
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}

		must(0, w.FlushCalls(ctx))(t)
		limitedCalls := must(w.APIKeyCalls(ctx, w.owner, limitedKeyRow.ID, service.APIKeyCallQuery{Limit: 200}))(t)
		if len(limitedCalls) == 0 {
			t.Fatal("expected recorded calls for limited key")
		}
		for _, c := range limitedCalls {
			if c.Via != "mcp" {
				t.Errorf("limited call Via=%q, want mcp", c.Via)
			}
			if c.Client != "OpenCode 1" {
				t.Errorf("limited call Client=%q, want %q", c.Client, "OpenCode 1")
			}
			if c.Action == "delete_task" && c.Status != "forbidden" {
				t.Errorf("limited delete_task status=%q, want forbidden", c.Status)
			}
		}
		fullCalls := must(w.APIKeyCalls(ctx, w.owner, fullKeyRow.ID, service.APIKeyCallQuery{Limit: 200}))(t)
		if len(fullCalls) == 0 {
			t.Fatal("expected recorded calls for full key")
		}
		for _, c := range fullCalls {
			if c.Via != "mcp" {
				t.Errorf("full call Via=%q, want mcp", c.Via)
			}
			if c.Client != knownClient {
				t.Errorf("full call Client=%q, want %q", c.Client, knownClient)
			}
		}

		// Revoking the key ends access on the next request through the shared handler.
		must(0, w.RevokeAPIKey(ctx, w.owner, limitedKeyRow.ID))(t)
		status, _, _, err := post(srv.URL, limitedTok, `{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`, limitedSession, "node")
		if err != nil || status != http.StatusUnauthorized {
			t.Errorf("revoked key status=%d err=%v, want 401", status, err)
		}
	})
}

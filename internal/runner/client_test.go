package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPairErrorSaysWhoAnswered(t *testing.T) {
	for _, tc := range []struct {
		name, contentType, body, wantHas, wantNo string
		status                                   int
		wantUnauth                               bool
		wantProxy                                bool
	}{
		{"HTML page", "text/html", "<html><body><h1>Access denied</h1></body></html>", "something in front of Kura answered 403", "Access denied", http.StatusForbidden, false, true},
		{"JSON of a CDN", "application/problem+json", `{"title":"Access denied","status":403,"detail":"blocked by a rule"}`, "something in front of Kura answered 403", "blocked by a rule", http.StatusForbidden, false, true},
		{"JSON of Kura 403", "application/problem+json", `{"status":403,"code":"forbidden","detail":"The code is not valid"}`, "403 forbidden: The code is not valid", "", http.StatusForbidden, true, false},
		{"HTML 401", "text/html", "<html><body><h1>Unauthorized</h1></body></html>", "something in front of Kura answered 401", "Unauthorized", http.StatusUnauthorized, false, true},
		{"JSON of Kura 401", "application/problem+json", `{"status":401,"code":"unauthorized","detail":"bad token"}`, "401 unauthorized: bad token", "", http.StatusUnauthorized, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := Pair(context.Background(), t.TempDir(), srv.URL, "pair-code", "box", "dev")
			if err == nil || !strings.Contains(err.Error(), tc.wantHas) {
				t.Fatalf("got %v, want containing %q", err, tc.wantHas)
			}
			if tc.wantNo != "" && strings.Contains(err.Error(), tc.wantNo) {
				t.Fatalf("error %q leaked body %q", err.Error(), tc.wantNo)
			}
			if got := errors.Is(err, ErrUnauthorized); got != tc.wantUnauth {
				t.Fatalf("errors.Is(ErrUnauthorized) = %v, want %v", got, tc.wantUnauth)
			}
			if got := isProxyAuthError(err); got != tc.wantProxy {
				t.Fatalf("isProxyAuthError = %v, want %v", got, tc.wantProxy)
			}
			if got := isTransient(err); got != tc.wantProxy {
				t.Fatalf("isTransient = %v, want %v", got, tc.wantProxy)
			}
			if isPermanentClientError(err) {
				t.Fatal("401/403 must not be treated as a permanent client error")
			}
		})
	}
}

func TestHasOpenQuestionMarksProxyAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<html>blocked</html>"))
	}))
	defer srv.Close()

	c, err := NewClient(srv.URL, "tok", "dev")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.HasOpenQuestion(context.Background(), "job-1", 1)
	if !isProxyAuthError(err) || errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected proxy auth error without ErrUnauthorized, got %v", err)
	}
}

// A runner that is newer than its server still gets the token with which it pushes, for
// a job and for a git action.
func TestPushAccessFromAnOlderServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, unknown := body["through_server"]; unknown {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"status":422,"code":"invalid","detail":"unexpected property body.through_server"}`))
			return
		}
		_, _ = w.Write([]byte(`{"token":"ghs_older","expires_at":1}`))
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, "kura_runner_test", "dev")
	if err != nil {
		t.Fatal(err)
	}
	for name, ask := range map[string]func() (GitTokenResponse, error){
		"job": func() (GitTokenResponse, error) {
			return c.GitToken(t.Context(), "job-1", GitTokenRequest{Attempt: 1, For: "push"})
		},
		"git action": func() (GitTokenResponse, error) { return c.GitActionToken(t.Context(), "action-1", "push") },
	} {
		resp, err := ask()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if access, err := c.pushAccess(resp); err != nil || access.URL != "" || access.Token != "ghs_older" {
			t.Fatalf("%s: push goes to %q with %q, %v", name, access.URL, access.Token, err)
		}
	}
}

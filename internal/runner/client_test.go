package runner

import (
	"context"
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

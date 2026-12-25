package runner

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPairErrorSaysWhoAnswered(t *testing.T) {
	const inFront = "something in front of Kura answered 403, not Kura itself: a proxy, CDN or firewall may refuse the address of this machine"
	for _, tc := range []struct {
		name, contentType, body, want string
		status                        int
		wantUnauth                    bool
		wantProxy                     bool
	}{
		{"HTML page", "text/html", "<html><body><h1>Access denied</h1></body></html>", inFront, http.StatusForbidden, false, true},
		{"empty answer", "", "", inFront, http.StatusForbidden, false, true},
		{"JSON of a CDN", "application/problem+json", `{"title":"Access denied","status":403,"detail":"blocked by a rule"}`, inFront, http.StatusForbidden, false, true},
		{"JSON of Kura 403", "application/problem+json", `{"status":403,"code":"forbidden","detail":"The code is not valid"}`, "server answered 403 forbidden: The code is not valid", http.StatusForbidden, true, false},
		{"HTML 401", "text/html", "<html><body><h1>Unauthorized</h1></body></html>", "something in front of Kura answered 401, not Kura itself: a proxy, CDN or firewall may refuse the address of this machine", http.StatusUnauthorized, false, true},
		{"JSON of Kura 401", "application/problem+json", `{"status":401,"code":"unauthorized","detail":"bad token"}`, "server answered 401 unauthorized: bad token", http.StatusUnauthorized, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := Pair(context.Background(), t.TempDir(), srv.URL, "pair-code", "box", "dev")
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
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

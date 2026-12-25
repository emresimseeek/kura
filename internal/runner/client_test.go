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
	}{
		{"HTML page", "text/html", "<html><body><h1>Access denied</h1></body></html>", inFront},
		{"empty answer", "", "", inFront},
		{"JSON of a CDN", "application/problem+json", `{"title":"Access denied","status":403,"detail":"blocked by a rule"}`, inFront},
		{"JSON of Kura", "application/problem+json", `{"status":403,"code":"forbidden","detail":"The code is not valid"}`, "server answered 403 forbidden: The code is not valid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			_, err := Pair(context.Background(), t.TempDir(), srv.URL, "pair-code", "box", "dev")
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if !errors.Is(err, ErrUnauthorized) {
				t.Fatal("a 403 must stay ErrUnauthorized")
			}
		})
	}
}

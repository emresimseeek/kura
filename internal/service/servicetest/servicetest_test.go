package servicetest

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// noted counts failures instead of failing.
type noted struct {
	testing.TB
	errors int
}

func (n *noted) Error(...any) { n.errors++ }

func TestLocalHTTP(t *testing.T) {
	out := httptest.NewServer(http.RedirectHandler("https://example.com/", http.StatusFound))
	defer out.Close()
	in := httptest.NewServer(http.NotFoundHandler())
	defer in.Close()
	for _, tc := range []struct {
		target  string
		refused int
	}{{in.URL, 0}, {out.URL, 1}, {"https://api.github.com/", 1}, {"http://127.0.0.1.example.com/", 1}} {
		n := &noted{TB: t}
		res, err := LocalHTTP(n).Get(tc.target)
		if err == nil {
			res.Body.Close()
		}
		if n.errors != tc.refused || (err != nil) != (tc.refused > 0) {
			t.Errorf("%s: %d failures, %v", tc.target, n.errors, err)
		}
	}
}

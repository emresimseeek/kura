package api

import (
	"net/http/httptest"
	"testing"

	"github.com/emresimseeek/kura/internal/config"
	"github.com/emresimseeek/kura/internal/service"
)

func TestClientIP(t *testing.T) {
	for _, c := range []struct {
		trust           bool
		forwarded, want string
	}{
		{false, "192.0.2.1", "198.51.100.9"},
		{true, "", "198.51.100.9"},
		{true, "192.0.2.1", "192.0.2.1"},
		// Only the last entry comes from the proxy.
		{true, "10.0.0.1, 192.0.2.1", "192.0.2.1"},
		{true, "192.0.2.1:51234", "192.0.2.1"},
		{true, "[2001:db8::1]:51234", "2001:db8::1"},
		{true, "2001:db8::1", "2001:db8::1"},
		{true, "unknown", "198.51.100.9"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "198.51.100.9:1234"
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		srv := &Server{s: &service.Service{Cfg: config.Config{TrustProxy: c.trust}}}
		if got := srv.clientIP(r); got != c.want {
			t.Errorf("trust %v, %q: got %s, want %s", c.trust, c.forwarded, got, c.want)
		}
	}
}

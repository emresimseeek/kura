package webhook

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestSign(t *testing.T) {
	// RFC 4231 test case 2.
	got := Sign("Jefe", []byte("what do ya want for nothing?"))
	want := "sha256=5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"
	if got != want {
		t.Fatalf("Sign = %s", got)
	}
}

func TestCheckURL(t *testing.T) {
	tests := []struct {
		url     string
		private bool
		ok      bool
	}{
		{"https://example.org/hook?a=1", false, true},
		{"http://example.org/hook", false, false},
		{"http://localhost:8080/hook", true, true},
		{"http://[fe80::1%25eth0]:8080/hook", true, true},
		{"http://[fe80::1%25eth0]:8080/hook", false, false},
		{"https://user:pass@example.org", false, false},
		{"https://user@example.org", true, false},
		{"https://example.org/#x", false, false},
		{"https://example.org/#", false, false},
		{"ftp://example.org", true, false},
		{"https:///hook", false, false},
		{"https://:443/hook", false, false},
		{"example.org", false, false},
		{"", false, false},
	}
	for _, tt := range tests {
		if err := CheckURL(tt.url, tt.private); (err == nil) != tt.ok {
			t.Errorf("CheckURL(%q, %v) = %v", tt.url, tt.private, err)
		}
	}
}

func TestBlocked(t *testing.T) {
	tests := []struct {
		ip      string
		blocked bool
	}{
		{"8.8.8.8", false}, {"93.184.216.34", false}, {"2606:4700::1111", false},
		{"127.0.0.1", true}, {"::1", true}, {"10.1.2.3", true}, {"172.16.0.1", true}, {"192.168.1.1", true},
		{"169.254.169.254", true}, {"fe80::1", true}, {"fe80::1%en0", true}, {"0.0.0.0", true}, {"::", true},
		{"224.0.0.1", true}, {"ff02::1", true}, {"100.64.0.1", true}, {"100.127.255.255", true}, {"100.128.0.1", false},
		{"0.1.2.3", true}, {"192.0.0.8", true}, {"198.18.0.1", true}, {"198.19.255.255", true}, {"240.0.0.1", true},
		{"255.255.255.255", true}, {"fc00::1", true}, {"fd12::1", true},
		{"::ffff:127.0.0.1", true}, {"::ffff:8.8.8.8", false},
		{"64:ff9b::a00:1", true}, {"64:ff9b::808:808", false},
		{"2002:7f00:1::1", true}, {"2002:808:808::1", false},
	}
	for _, tt := range tests {
		if got := blocked(netip.MustParseAddr(tt.ip)); got != tt.blocked {
			t.Errorf("blocked(%s) = %v", tt.ip, got)
		}
	}
}

func TestSend(t *testing.T) {
	body := []byte(`{"a":1}`)
	var got *http.Request
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		gotBody, _ = io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, strings.Repeat("x", 1<<16))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	tests := []struct {
		path   string
		status int
		ok     bool
	}{{"/ok", 204, true}, {"/redirect", 302, false}, {"/fail", 500, false}}
	for _, tt := range tests {
		status, err := Send(context.Background(), NewClient(true), srv.URL+tt.path, "key", "ev", "dl", body)
		if status != tt.status || (err == nil) != tt.ok {
			t.Errorf("%s: %d, %v", tt.path, status, err)
		}
		if got.URL.Path != tt.path || got.Method != http.MethodPost || string(gotBody) != string(body) {
			t.Errorf("%s: unexpected request %s %s", tt.path, got.Method, got.URL.Path)
		}
		for h, v := range map[string]string{
			"Content-Type": "application/json", "User-Agent": "Kura", "X-Kura-Event": "ev",
			"X-Kura-Delivery": "dl", "X-Kura-Signature": Sign("key", body),
		} {
			if got.Header.Get(h) != v {
				t.Errorf("%s: %s = %q", tt.path, h, got.Header.Get(h))
			}
		}
	}

	got = nil
	for _, url := range []string{srv.URL, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)} {
		if _, err := Send(context.Background(), NewClient(false), url, "key", "ev", "dl", body); !errors.Is(err, ErrBlockedAddress) {
			t.Errorf("%s: err = %v", url, err)
		}
	}
	if got != nil {
		t.Error("blocked request reached the server")
	}
}

func TestRetryDelay(t *testing.T) {
	want := []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}
	for i, d := range want {
		if got, ok := RetryDelay(i + 1); !ok || got != d {
			t.Errorf("RetryDelay(%d) = %v, %v", i+1, got, ok)
		}
	}
	for _, n := range []int{-1, 0, 7} {
		if _, ok := RetryDelay(n); ok {
			t.Errorf("RetryDelay(%d) should stop", n)
		}
	}
}

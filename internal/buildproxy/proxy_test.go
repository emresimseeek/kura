package buildproxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeResolver struct {
	mu    sync.Mutex
	addrs map[string][]netip.Addr
}

func (r *fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ips, ok := r.addrs[host]; ok {
		return slices.Clone(ips), nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func (r *fakeResolver) set(host string, ips ...string) {
	out := make([]netip.Addr, len(ips))
	for i, s := range ips {
		out[i] = netip.MustParseAddr(s)
	}
	r.mu.Lock()
	r.addrs[host] = out
	r.mu.Unlock()
}

func TestValidateAndMatchHosts(t *testing.T) {
	valid := []struct{ in, want string }{
		{"packages.example.com", "packages.example.com"},
		{"  PACKAGES.Example.COM:443  ", "packages.example.com:443"},
		{"mirror.example.org:80", "mirror.example.org:80"},
		{"*.example.com", "*.example.com"},
		{"*.sub.example.com:443", "*.sub.example.com:443"},
	}
	for _, tc := range valid {
		got, err := ValidateHost(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ValidateHost(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	invalid := []string{
		"",
		"https://example.com",
		"http://example.com",
		"example.com/path",
		"example.com?q=1",
		"example.com#frag",
		"user@example.com",
		"example.com:8080",
		"example.com:22",
		"127.0.0.1",
		"10.0.0.1:443",
		"::1",
		"[::1]:443",
		"*",
		"*.com",
		"foo.*.example.com",
		"example.com.",
		".example.com",
		"-bad.example.com",
		"bad_label.example.com",
		"bad host.com",
	}
	for _, raw := range invalid {
		if got, err := ValidateHost(raw); err == nil {
			t.Fatalf("ValidateHost(%q) unexpectedly succeeded with %q", raw, got)
		}
	}

	tooMany := make([]string, MaxCustomHosts+1)
	for i := range tooMany {
		tooMany[i] = "h" + strconv.Itoa(i) + ".example.com"
	}
	if _, err := ValidateHosts(tooMany); err == nil {
		t.Fatalf("expected error for %d hosts", len(tooMany))
	}

	dedup, err := ValidateHosts([]string{"a.example.com", "A.EXAMPLE.COM", "b.example.com"})
	if err != nil || !slices.Equal(dedup, []string{"a.example.com", "b.example.com"}) {
		t.Fatalf("ValidateHosts dedup = (%v, %v)", dedup, err)
	}

	rules := []string{"only443.example.com:443", "*.cdn.example.com", "exact.example.org"}
	if !HostAllowed("only443.example.com", 443, rules) {
		t.Fatal("expected only443.example.com:443 allowed")
	}
	if HostAllowed("only443.example.com", 80, rules) {
		t.Fatal("expected only443.example.com:80 denied")
	}
	if !HostAllowed("only443.example.com.", 443, rules) {
		t.Fatal("expected trailing dot normalized")
	}
	if !HostAllowed("a.cdn.example.com", 443, rules) || !HostAllowed("a.b.cdn.example.com", 80, rules) {
		t.Fatal("expected wildcard subdomain allowed")
	}
	if HostAllowed("cdn.example.com", 443, rules) || HostAllowed("evilcdn.example.com", 443, rules) {
		t.Fatal("wildcard must only match strict subdomains")
	}
	if HostAllowed("exact.example.org", 8080, rules) {
		t.Fatal("non-80/443 port must be denied")
	}
	if HostAllowed("1.1.1.1", 443, []string{"*.1.1.1", "1.1.1.1"}) {
		t.Fatal("IP literals must never match allowlist rules")
	}

	msg := FormatRefused("evil.example.com\r\nforged: line")
	if strings.ContainsAny(msg, "\r\n") || !strings.Contains(msg, "evil.example.com") {
		t.Fatalf("unexpected FormatRefused output: %q", msg)
	}
}

func basicAuth(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

func TestProxyAllowlistAuthAndIPGuards(t *testing.T) {
	if !platformSupported {
		t.Skip("unix socket proxy unsupported on Windows")
	}

	var dialed atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect-blocked" {
			http.Redirect(w, r, "http://evil.example.com/secret", http.StatusFound)
			return
		}
		if r.URL.Path == "/redirect-local" {
			http.Redirect(w, r, "http://rebind.example.com/", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "ok:"+r.Host+":"+r.URL.Path)
	}))
	defer upstream.Close()
	upAddr := upstream.Listener.Addr().String()

	res := &fakeResolver{addrs: map[string][]netip.Addr{}}
	res.set("allowed.example.com", "93.184.216.34")
	res.set("rebind.example.com", "93.184.216.34")
	res.set("mixed.example.com", "93.184.216.34", "10.0.0.5")
	res.set("mapped.example.com", "::ffff:169.254.169.254")
	res.set("private.example.com", "192.168.1.10")
	res.set("evil.example.com", "93.184.216.34")

	now := time.Unix(1_700_000_000, 0)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	sockDir, err := os.MkdirTemp("/tmp", "kp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	ctrlSock := filepath.Join(sockDir, "p.sock")
	ready := make(chan struct{})
	srv, err := New(Options{
		ListenAddr:    "127.0.0.1:0",
		ControlSocket: ctrlSock,
		Resolver:      res,
		Now:           clock,
		Ready:         ready,
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			dialed.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, "tcp", upAddr)
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("srv.Run failed before ready: %v", err)
	}

	client := &Client{Socket: ctrlSock}
	if err := client.Health(ctx); err != nil {
		t.Fatalf("Health: %v", err)
	}

	u1, p1, err := NewCredentials()
	if err != nil {
		t.Fatal(err)
	}
	u2, p2, err := NewCredentials()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Register(ctx, RegisterRequest{
		ID: "build-1", User: u1, Pass: p1, Hosts: []string{"allowed.example.com", "rebind.example.com", "mixed.example.com", "mapped.example.com", "private.example.com"}, TTLSec: 60,
	}); err != nil {
		t.Fatal(err)
	}
	if err := client.Register(ctx, RegisterRequest{
		ID: "build-2", User: u2, Pass: p2, AllowAll: true, TTLSec: 60,
	}); err != nil {
		t.Fatal(err)
	}

	sendRaw := func(reqText string) string {
		t.Helper()
		conn, err := net.DialTimeout("tcp", srv.Addr(), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.WriteString(conn, reqText); err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(conn)
		return string(raw)
	}

	// Unauthenticated and wrong password get 407.
	if resp := sendRaw("GET http://allowed.example.com/ HTTP/1.1\r\nHost: allowed.example.com\r\n\r\n"); !strings.HasPrefix(resp, "HTTP/1.1 407 ") {
		t.Fatalf("expected 407 without auth, got %q", resp)
	}
	if resp := sendRaw("GET http://allowed.example.com/ HTTP/1.1\r\nHost: allowed.example.com\r\nProxy-Authorization: " + basicAuth(u1, p2) + "\r\n\r\n"); !strings.HasPrefix(resp, "HTTP/1.1 407 ") {
		t.Fatalf("expected 407 with wrong pass, got %q", resp)
	}

	// Allowed host succeeds without following redirects.
	okResp := sendRaw("GET http://allowed.example.com/ok HTTP/1.1\r\nHost: allowed.example.com\r\nProxy-Authorization: " + basicAuth(u1, p1) + "\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(okResp, "HTTP/1.1 200 ") || !strings.Contains(okResp, "ok:allowed.example.com:/ok") {
		t.Fatalf("expected 200 for allowed host, got %q", okResp)
	}

	// Redirect is passed back unfollowed.
	redirResp := sendRaw("GET http://allowed.example.com/redirect-blocked HTTP/1.1\r\nHost: allowed.example.com\r\nProxy-Authorization: " + basicAuth(u1, p1) + "\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(redirResp, "HTTP/1.1 302 ") || !strings.Contains(redirResp, "evil.example.com") {
		t.Fatalf("expected unfollowed 302, got %q", redirResp)
	}

	// Host header spoofing must not bypass URI host check.
	spoofResp := sendRaw("GET http://evil.example.com/ HTTP/1.1\r\nHost: allowed.example.com\r\nProxy-Authorization: " + basicAuth(u1, p1) + "\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(spoofResp, "HTTP/1.1 403 ") || !strings.Contains(spoofResp, "build-proxy: refused evil.example.com") {
		t.Fatalf("expected 403 for spoofed Host header, got %q", spoofResp)
	}

	// Private, mixed DNS, and IPv4-mapped IPv6 are refused without dialing.
	beforeDial := dialed.Load()
	for _, host := range []string{"private.example.com", "mixed.example.com", "mapped.example.com", "localhost"} {
		r := sendRaw("CONNECT " + host + ":443 HTTP/1.1\r\nHost: " + host + ":443\r\nProxy-Authorization: " + basicAuth(u1, p1) + "\r\n\r\n")
		if !strings.HasPrefix(r, "HTTP/1.1 403 ") {
			t.Fatalf("expected 403 for %s, got %q", host, r)
		}
	}
	// DNS rebinding: first resolves public, then flips to loopback.
	res.set("rebind.example.com", "127.0.0.1")
	rebindResp := sendRaw("GET http://rebind.example.com/ HTTP/1.1\r\nHost: rebind.example.com\r\nProxy-Authorization: " + basicAuth(u1, p1) + "\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(rebindResp, "HTTP/1.1 403 ") {
		t.Fatalf("expected 403 after DNS flip to loopback, got %q", rebindResp)
	}
	if dialed.Load() != beforeDial {
		t.Fatalf("dialer must not be called for blocked IPs (before=%d after=%d)", beforeDial, dialed.Load())
	}

	// Disallowed port is refused.
	portResp := sendRaw("CONNECT allowed.example.com:22 HTTP/1.1\r\nHost: allowed.example.com:22\r\nProxy-Authorization: " + basicAuth(u1, p1) + "\r\n\r\n")
	if !strings.HasPrefix(portResp, "HTTP/1.1 403 ") {
		t.Fatalf("expected 403 for port 22, got %q", portResp)
	}

	// allow_all session allows evil.example.com (public IP) but still blocks loopback/private.
	openOK := sendRaw("GET http://evil.example.com/hi HTTP/1.1\r\nHost: evil.example.com\r\nProxy-Authorization: " + basicAuth(u2, p2) + "\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(openOK, "HTTP/1.1 200 ") {
		t.Fatalf("expected 200 for allow_all public host, got %q", openOK)
	}
	openBlocked := sendRaw("CONNECT 169.254.169.254:80 HTTP/1.1\r\nHost: 169.254.169.254:80\r\nProxy-Authorization: " + basicAuth(u2, p2) + "\r\n\r\n")
	if !strings.HasPrefix(openBlocked, "HTTP/1.1 403 ") {
		t.Fatalf("expected 403 for link-local metadata IP even in allow_all, got %q", openBlocked)
	}

	// CONNECT tunnel works and is torn down by Unregister.
	tunConn, err := net.DialTimeout("tcp", srv.Addr(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer tunConn.Close()
	_, _ = io.WriteString(tunConn, "CONNECT allowed.example.com:443 HTTP/1.1\r\nHost: allowed.example.com:443\r\nProxy-Authorization: "+basicAuth(u1, p1)+"\r\n\r\n")
	br := bufio.NewReader(tunConn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(statusLine, "HTTP/1.1 200 ") {
		t.Fatalf("CONNECT failed: %q err=%v", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil || line == "\r\n" {
			break
		}
	}

	blocked, err := client.Unregister(ctx, "build-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"evil.example.com", "private.example.com", "mixed.example.com", "mapped.example.com", "localhost", "rebind.example.com", "allowed.example.com:22"} {
		if !slices.Contains(blocked, want) {
			t.Fatalf("expected %q in blocked list %v", want, blocked)
		}
	}

	// Credentials end immediately upon Unregister.
	if resp := sendRaw("GET http://allowed.example.com/ HTTP/1.1\r\nHost: allowed.example.com\r\nProxy-Authorization: " + basicAuth(u1, p1) + "\r\n\r\n"); !strings.HasPrefix(resp, "HTTP/1.1 407 ") {
		t.Fatalf("expected 407 after unregister, got %q", resp)
	}

	// Expired session is refused even before sweepLoop runs.
	nowMu.Lock()
	now = now.Add(2 * time.Minute)
	nowMu.Unlock()
	if resp := sendRaw("GET http://evil.example.com/ HTTP/1.1\r\nHost: evil.example.com\r\nProxy-Authorization: " + basicAuth(u2, p2) + "\r\n\r\n"); !strings.HasPrefix(resp, "HTTP/1.1 407 ") {
		t.Fatalf("expected 407 after TTL expiry, got %q", resp)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
}

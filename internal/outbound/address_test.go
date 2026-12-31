package outbound

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubResolver struct {
	addrs map[string][]netip.Addr
	err   error
}

func (r stubResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.addrs[host], nil
}

func TestIsMetadataIP(t *testing.T) {
	tests := []struct {
		ip   string
		meta bool
	}{
		{"169.254.169.254", true},
		{"169.254.0.1", true},
		{"fe80::1", true},
		{"fe80::1%en0", true},
		{"fd00:ec2::254", true},
		{"fd00:ec2::254%eth0", true},
		{"168.63.129.16", true},
		{"100.100.100.200", true},
		{"::ffff:169.254.169.254", true},
		{"::ffff:100.100.100.200", true},
		{"64:ff9b::a9fe:a9fe", true},
		{"64:ff9b::a83f:8110", true},
		{"64:ff9b::6464:64c8", true},
		{"2002:a9fe:a9fe::1", true},
		{"fd00:ec2::253", false},
		{"10.0.4.7", false},
		{"127.0.0.1", false},
		{"::1", false},
		{"100.100.100.201", false},
		{"168.63.129.17", false},
		{"8.8.8.8", false},
	}
	for _, tt := range tests {
		if got := IsMetadataIP(netip.MustParseAddr(tt.ip)); got != tt.meta {
			t.Errorf("IsMetadataIP(%s) = %v, want %v", tt.ip, got, tt.meta)
		}
		if tt.meta && !IsBlockedIP(netip.MustParseAddr(tt.ip)) {
			t.Errorf("IsBlockedIP(%s) = false, want true", tt.ip)
		}
	}
}

func TestParseHostList(t *testing.T) {
	got, err := ParseHostList(" JIRA.Example.Internal:443 , 10.0.4.7:8080, [::1]:8080, [::ffff:127.0.0.1]:9000, jira.example.internal:443 ")
	if err != nil {
		t.Fatalf("ParseHostList unexpected error: %v", err)
	}
	want := []string{"jira.example.internal:443", "10.0.4.7:8080", "[::1]:8080", "127.0.0.1:9000"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
	if empty, err := ParseHostList("  "); err != nil || len(empty) != 0 {
		t.Fatalf("empty ParseHostList = %v, %v", empty, err)
	}
	for _, bad := range []string{
		"jira.example.internal",
		"*.example.internal:443",
		"10.0.0.0/8",
		"10.0.0.0/24:443",
		"https://jira.example.internal:443",
		"jira.example.internal:443/jira",
		"jira.example.internal:0",
		"jira.example.internal:65536",
		"jira.example.internal:0443",
		"jira.example.internal:443,,10.0.4.7:8080",
		"169.254.169.254:80",
		"168.63.129.16:80",
		"100.100.100.200:80",
		"[fe80::1]:80",
		"[fe80::1%eth0]:80",
		"[fd00:ec2::254]:80",
		"[FD00:EC2::254]:80",
		"[::ffff:169.254.169.254]:80",
		"jira.example.internal:443?x=1",
		"user@jira.example.internal:443",
	} {
		if _, err := ParseHostList(bad); err == nil {
			t.Errorf("ParseHostList(%q) succeeded, want error", bad)
		}
	}
}

func TestPolicyCheckURLAndDial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	_, srvPort, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	allowedHP := net.JoinHostPort("127.0.0.1", srvPort)

	strict := Policy{}
	if err := strict.CheckURL(srv.URL); err == nil {
		t.Error("strict policy accepted plain http loopback")
	}
	if err := strict.CheckURL("https://127.0.0.1:" + srvPort); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("strict policy err = %v, want ErrBlockedAddress", err)
	}
	if err := strict.CheckURL("https://LOCALHOST:" + srvPort); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("strict policy accepted LOCALHOST: %v", err)
	}
	if err := strict.CheckURL("https://sub.localhost:" + srvPort); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("strict policy accepted sub.localhost: %v", err)
	}

	// Host allowlist lets exact host:port use plain http and private IP.
	allowed := Policy{AllowedPrivateHosts: []string{allowedHP, "jira.internal:443", "meta.internal:80"}}
	if err := allowed.CheckURL(srv.URL); err != nil {
		t.Fatalf("allowed host rejected: %v", err)
	}
	res, err := allowed.NewClient(5 * time.Second).Get(srv.URL)
	if err != nil {
		t.Fatalf("allowed GET failed: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d", res.StatusCode)
	}

	// Different port is refused.
	otherPort := "8081"
	if srvPort == otherPort {
		otherPort = "8082"
	}
	if err := allowed.CheckURL("http://127.0.0.1:" + otherPort); err == nil {
		t.Error("different port was allowed")
	}

	// Metadata literal refused even if present directly in AllowedPrivateHosts.
	withMeta := Policy{AllowedPrivateHosts: []string{"169.254.169.254:80", "100.100.100.200:80", "168.63.129.16:80", "[fe80::1]:80", "[fd00:ec2::254]:80"}}
	for _, raw := range []string{"http://169.254.169.254:80", "http://100.100.100.200:80", "http://168.63.129.16:80", "http://[fe80::1]:80", "http://[fd00:ec2::254]:80"} {
		if err := withMeta.CheckURL(raw); !errors.Is(err, ErrMetadataAddress) {
			t.Errorf("%s err = %v, want ErrMetadataAddress", raw, err)
		}
	}

	// Name resolving to a private IP is refused without allowlist.
	dialStrict := (Policy{
		Resolver: stubResolver{addrs: map[string][]netip.Addr{
			"rebind.example.com": {netip.MustParseAddr("10.0.0.5")},
		}},
	}).DialContext(&net.Dialer{})
	if _, err := dialStrict(context.Background(), "tcp", "rebind.example.com:443"); !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("private DNS resolution err = %v, want ErrBlockedAddress", err)
	}

	// Name resolving to metadata IP is refused even when listed in AllowedPrivateHosts.
	for _, metaIP := range []string{"169.254.169.254", "168.63.129.16", "100.100.100.200", "fe80::1", "fd00:ec2::254"} {
		dialMeta := (Policy{
			AllowedPrivateHosts: []string{"meta.internal:80"},
			Resolver: stubResolver{addrs: map[string][]netip.Addr{
				"meta.internal": {netip.MustParseAddr(metaIP)},
			}},
		}).DialContext(&net.Dialer{})
		if _, err := dialMeta(context.Background(), "tcp", "meta.internal:80"); !errors.Is(err, ErrMetadataAddress) {
			t.Errorf("metadata DNS %s err = %v, want ErrMetadataAddress", metaIP, err)
		}
	}

	// Name resolving to both a metadata IP and an allowed private IP still reaches the allowed host.
	dialMixed := (Policy{
		AllowedPrivateHosts: []string{"mixed.internal:" + srvPort},
		Resolver: stubResolver{addrs: map[string][]netip.Addr{
			"mixed.internal": {netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("127.0.0.1")},
		}},
	}).DialContext(&net.Dialer{Timeout: 2 * time.Second})
	conn, err := dialMixed(context.Background(), "tcp", "mixed.internal:"+srvPort)
	if err != nil {
		t.Fatalf("mixed metadata+allowed DNS dial failed: %v", err)
	}
	_ = conn.Close()
}

func TestDialFilterAndFallback(t *testing.T) {
	// Blocked address alongside a public address is skipped rather than refusing the name.
	checked, err := filterAddrs([]netip.Addr{
		netip.MustParseAddr("10.0.0.5"),
		netip.MustParseAddr("93.184.216.34"),
	}, false)
	if err != nil {
		t.Fatalf("filterAddrs(blocked+public) failed: %v", err)
	}
	if len(checked) != 1 || checked[0].String() != "93.184.216.34" {
		t.Fatalf("checked = %v, want [93.184.216.34]", checked)
	}

	// All blocked with one metadata returns ErrMetadataAddress (matching ErrBlockedAddress).
	_, err = filterAddrs([]netip.Addr{
		netip.MustParseAddr("10.0.0.5"),
		netip.MustParseAddr("fd00:ec2::254"),
	}, false)
	if !errors.Is(err, ErrMetadataAddress) || !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("filterAddrs(private+metadata) err = %v, want ErrMetadataAddress", err)
	}

	// Dead IPv6 + live IPv4 races families after FallbackDelay and cancels the dead dial.
	var mu sync.Mutex
	var dialed []string
	deadDone := make(chan struct{})
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()
	dialer := &net.Dialer{Timeout: 10 * time.Second, FallbackDelay: 20 * time.Millisecond}
	start := time.Now()
	conn, err := dialAddrs(context.Background(), dialer, "tcp", "443", []netip.Addr{
		netip.MustParseAddr("2001:db8::1"),
		netip.MustParseAddr("93.184.216.34"),
	}, func(ctx context.Context, _, addr string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, addr)
		mu.Unlock()
		if strings.HasPrefix(addr, "[2001:db8::1]") {
			<-ctx.Done()
			close(deadDone)
			return nil, ctx.Err()
		}
		return clientConn, nil
	})
	if err != nil {
		t.Fatalf("dual-stack fallback failed: %v", err)
	}
	_ = conn.Close()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("dual-stack fallback waited %v, expected fallback delay well under 10s", elapsed)
	}
	<-deadDone
	mu.Lock()
	gotDialed := append([]string(nil), dialed...)
	mu.Unlock()
	if len(gotDialed) != 2 {
		t.Fatalf("dialed = %v, want both addresses", gotDialed)
	}

	// Same-family dead + live splits the dialer timeout so the live address still connects.
	clientConn2, serverConn2 := net.Pipe()
	defer serverConn2.Close()
	dialerSame := &net.Dialer{Timeout: 400 * time.Millisecond}
	var attempts []string
	conn2, err := dialAddrs(context.Background(), dialerSame, "tcp", "443", []netip.Addr{
		netip.MustParseAddr("93.184.216.33"),
		netip.MustParseAddr("93.184.216.34"),
	}, func(ctx context.Context, _, addr string) (net.Conn, error) {
		attempts = append(attempts, addr)
		if addr == "93.184.216.33:443" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return clientConn2, nil
	})
	if err != nil {
		t.Fatalf("same-family partial deadline failed: %v", err)
	}
	_ = conn2.Close()
	if len(attempts) != 2 || attempts[1] != "93.184.216.34:443" {
		t.Fatalf("attempts = %v, want fallback to 93.184.216.34:443", attempts)
	}
}

// Package outbound validates outgoing URLs and addresses and builds HTTP
// clients that refuse internal targets, redirects, and proxies.
package outbound

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrBlockedAddress is returned when a target resolves to or names a refused address.
var ErrBlockedAddress = errors.New("address is not allowed")

// ErrMetadataAddress is returned when a target names or resolves to a cloud
// metadata address. It matches errors.Is(err, ErrBlockedAddress).
var ErrMetadataAddress = fmt.Errorf("metadata %w", ErrBlockedAddress)

// Resolver looks up IP addresses for a hostname.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Policy controls which schemes, hosts, and resolved addresses an outgoing
// request may reach. Its zero value allows only HTTPS and public addresses.
type Policy struct {
	// AllowPrivate permits any non-public address and plain http (used by webhooks).
	AllowPrivate bool
	// AllowedPrivateHosts lists exact "host:port" entries permitted to use plain
	// http and non-public addresses. Cloud metadata addresses remain refused.
	AllowedPrivateHosts []string
	// Resolver overrides net.DefaultResolver when non-nil.
	Resolver Resolver
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud metadata
	netip.MustParsePrefix("168.63.129.16/32"),   // Azure host services
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), // Teredo and other protocol assignments
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
}

var metadataPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("168.63.129.16/32"),   // Azure host services
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud metadata
}

var (
	nat64  = netip.MustParsePrefix("64:ff9b::/96")
	sixToF = netip.MustParsePrefix("2002::/16")
	// All public IPv6 addresses are in this range.
	global = netip.MustParsePrefix("2000::/3")
)

// IsMetadataIP reports whether ip falls into cloud metadata ranges
// (169.254.0.0/16, fe80::/10, 168.63.129.16, 100.100.100.200), including
// IPv4-mapped, NAT64, and 6to4 encodings.
func IsMetadataIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.WithZone("").Unmap()
	b := ip.As16()
	switch {
	case nat64.Contains(ip):
		return IsMetadataIP(netip.AddrFrom4([4]byte(b[12:16])))
	case sixToF.Contains(ip):
		return IsMetadataIP(netip.AddrFrom4([4]byte(b[2:6])))
	}
	for _, p := range metadataPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// IsBlockedIP reports whether ip falls into loopback, private, link-local,
// metadata, or reserved ranges.
func IsBlockedIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return true
	}
	// A zone never makes an address public, and prefixes do not match zoned ones.
	ip = ip.WithZone("").Unmap()
	b := ip.As16()
	switch {
	case nat64.Contains(ip):
		return IsBlockedIP(netip.AddrFrom4([4]byte(b[12:16])))
	case sixToF.Contains(ip):
		return IsBlockedIP(netip.AddrFrom4([4]byte(b[2:6])))
	case ip.Is6() && !global.Contains(ip):
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func isLocalhost(host string) bool {
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

func normalizeHost(raw string) (string, bool) {
	if raw == "" || strings.ContainsRune(raw, '%') {
		return "", false
	}
	host := strings.ToLower(strings.TrimSuffix(raw, "."))
	if host == "" {
		return "", false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String(), true
	}
	return host, true
}

func parsePort(raw string) (string, bool) {
	p, err := strconv.Atoi(raw)
	if err != nil || p < 1 || p > 65535 || strconv.Itoa(p) != raw {
		return "", false
	}
	return raw, true
}

func validHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for i := range len(label) {
			c := label[i]
			ok := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_'
			if !ok {
				return false
			}
		}
	}
	return true
}

// ParseHostList parses a comma-separated list of exact "host:port" entries.
// Wildcards, CIDR ranges, schemes, paths, and cloud metadata IP literals are rejected.
func ParseHostList(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []string
	seen := map[string]bool{}
	for entry := range strings.SplitSeq(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return nil, errors.New("empty entry in host list; use exact host:port values separated by commas")
		}
		if strings.ContainsAny(entry, "*?#@/ \t\r\n") {
			return nil, errors.New("entries must be exact host:port values without wildcards, networks, schemes, or paths")
		}
		rawHost, rawPort, err := net.SplitHostPort(entry)
		if err != nil {
			return nil, errors.New("each entry must be host:port, such as jira.example.internal:443 or 10.0.4.7:8080")
		}
		port, ok := parsePort(rawPort)
		if !ok {
			return nil, errors.New("each entry must have a port from 1 to 65535")
		}
		host, ok := normalizeHost(rawHost)
		if !ok {
			return nil, errors.New("each entry must have a valid host without a zone identifier")
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			if IsMetadataIP(ip) {
				return nil, ErrMetadataAddress
			}
		} else if !validHostname(host) {
			return nil, errors.New("each entry must be a valid hostname or IP address with a port")
		}
		hp := net.JoinHostPort(host, port)
		if !seen[hp] {
			seen[hp] = true
			out = append(out, hp)
		}
	}
	return out, nil
}

// NormalizeHostPort returns the normalized host, effective port (80 for http,
// 443 for https when omitted), and canonical "host:port" for u.
func NormalizeHostPort(u *url.URL) (host, port, hostPort string, ok bool) {
	if u == nil {
		return "", "", "", false
	}
	host, ok = normalizeHost(u.Hostname())
	if !ok {
		return "", "", "", false
	}
	rawPort := u.Port()
	if rawPort == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "http":
			port = "80"
		default:
			return "", "", "", false
		}
	} else {
		port, ok = parsePort(rawPort)
		if !ok {
			return "", "", "", false
		}
	}
	return host, port, net.JoinHostPort(host, port), true
}

// AllowsPrivateHost reports whether host:port exactly matches an entry in p.AllowedPrivateHosts.
func (p Policy) AllowsPrivateHost(host, port string) bool {
	if len(p.AllowedPrivateHosts) == 0 {
		return false
	}
	nh, ok := normalizeHost(host)
	if !ok {
		return false
	}
	np, ok := parsePort(port)
	if !ok {
		return false
	}
	target := net.JoinHostPort(nh, np)
	for _, entry := range p.AllowedPrivateHosts {
		eh, ep, err := net.SplitHostPort(strings.TrimSpace(entry))
		if err != nil {
			continue
		}
		neh, ok := normalizeHost(eh)
		if !ok {
			continue
		}
		nep, ok := parsePort(ep)
		if !ok {
			continue
		}
		if net.JoinHostPort(neh, nep) == target {
			return true
		}
	}
	return false
}

// CheckURL validates an outgoing target URL against p.
func (p Policy) CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	switch {
	case scheme != "https" && scheme != "http":
		return errors.New("URL must use https")
	case u.Hostname() == "":
		return errors.New("URL has no host")
	case u.User != nil:
		return errors.New("URL must not contain credentials")
	case u.Fragment != "" || strings.ContainsRune(raw, '#'):
		return errors.New("URL must not contain a fragment")
	}
	host, port, _, ok := NormalizeHostPort(u)
	if !ok {
		return errors.New("invalid URL")
	}
	hostAllowed := p.AllowsPrivateHost(host, port)
	if scheme == "http" && !p.AllowPrivate && !hostAllowed {
		return errors.New("URL must use https")
	}
	if p.AllowPrivate {
		return nil
	}
	// Names are checked when they are resolved for a request.
	if ip, err := netip.ParseAddr(host); err == nil {
		if IsMetadataIP(ip) {
			return ErrMetadataAddress
		}
		if !hostAllowed && IsBlockedIP(ip) {
			return ErrBlockedAddress
		}
	} else if !hostAllowed && isLocalhost(host) {
		return ErrBlockedAddress
	}
	return nil
}

// CheckURL validates raw allowing plain http and private addresses only when allowPrivate is true.
func CheckURL(raw string, allowPrivate bool) error {
	return (Policy{AllowPrivate: allowPrivate}).CheckURL(raw)
}

func checkAddr(ip netip.Addr, allowPrivateHost bool) error {
	if !ip.IsValid() {
		return ErrBlockedAddress
	}
	if IsMetadataIP(ip) {
		return ErrMetadataAddress
	}
	if !allowPrivateHost && IsBlockedIP(ip) {
		return ErrBlockedAddress
	}
	return nil
}

// Control runs after name resolution, so it sees the address actually dialled.
func Control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || IsBlockedIP(ap.Addr()) {
		return ErrBlockedAddress
	}
	return nil
}

// DialContext returns a dialer function enforcing p at resolution and connect time.
// Resolved IPs are checked before dialing and dialed directly to prevent DNS rebinding.
func (p Policy) DialContext(dialer *net.Dialer) func(ctx context.Context, network, address string) (net.Conn, error) {
	if p.AllowPrivate {
		d := *dialer
		return d.DialContext
	}
	resolver := p.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		rawHost, rawPort, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrBlockedAddress
		}
		host, ok := normalizeHost(rawHost)
		if !ok {
			return nil, ErrBlockedAddress
		}
		port, ok := parsePort(rawPort)
		if !ok {
			return nil, ErrBlockedAddress
		}
		allowedPrivate := p.AllowsPrivateHost(host, port)
		var addrs []netip.Addr
		if ip, err := netip.ParseAddr(host); err == nil {
			addrs = []netip.Addr{ip}
		} else if !allowedPrivate && isLocalhost(host) {
			return nil, ErrBlockedAddress
		} else {
			addrs, err = resolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			if len(addrs) == 0 {
				return nil, ErrBlockedAddress
			}
		}
		checked := make([]netip.Addr, 0, len(addrs))
		for _, a := range addrs {
			if a.Zone() != "" {
				return nil, ErrBlockedAddress
			}
			a = a.Unmap()
			if err := checkAddr(a, allowedPrivate); err != nil {
				return nil, err
			}
			checked = append(checked, a)
		}
		d := *dialer
		d.Control = func(_, addr string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(addr)
			if err != nil {
				return ErrBlockedAddress
			}
			return checkAddr(ap.Addr().Unmap(), allowedPrivate)
		}
		var lastErr error
		for _, ip := range checked {
			conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

// NewClient returns an HTTP client enforcing p. It never follows redirects or uses a proxy.
func (p Policy) NewClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         p.DialContext(dialer),
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout:     30 * time.Second,
			// Callers also bound response body reads.
			MaxResponseHeaderBytes: 16 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

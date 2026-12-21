// Package webhook signs and delivers outgoing webhooks without letting them
// reach internal network addresses.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

// ErrBlockedAddress is returned when a delivery resolves to a refused address.
var ErrBlockedAddress = errors.New("webhook address is not allowed")

// Sign returns the signature header value for body.
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// CheckURL validates a webhook target. Plain http needs allowPrivate.
func CheckURL(raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid URL")
	}
	switch {
	case u.Scheme != "https" && !(u.Scheme == "http" && allowPrivate):
		return errors.New("URL must use https")
	case u.Hostname() == "":
		return errors.New("URL has no host")
	case u.User != nil:
		return errors.New("URL must not contain credentials")
	case u.Fragment != "" || bytes.ContainsRune([]byte(raw), '#'):
		return errors.New("URL must not contain a fragment")
	}
	// Names are checked when they are resolved for a delivery.
	if ip, err := netip.ParseAddr(u.Hostname()); !allowPrivate && (u.Hostname() == "localhost" || (err == nil && blocked(ip))) {
		return ErrBlockedAddress
	}
	return nil
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

var (
	nat64  = netip.MustParsePrefix("64:ff9b::/96")
	sixToF = netip.MustParsePrefix("2002::/16")
)

func blocked(ip netip.Addr) bool {
	if !ip.IsValid() {
		return true
	}
	// A zone never makes an address public, and prefixes do not match zoned ones.
	ip = ip.WithZone("").Unmap()
	b := ip.As16()
	switch {
	case nat64.Contains(ip):
		return blocked(netip.AddrFrom4([4]byte(b[12:16])))
	case sixToF.Contains(ip):
		return blocked(netip.AddrFrom4([4]byte(b[2:6])))
	}
	// IsPrivate covers IPv6 unique local addresses.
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

// control runs after name resolution, so it sees the address actually dialled.
func control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || blocked(ap.Addr()) {
		return ErrBlockedAddress
	}
	return nil
}

// NewClient returns the client used for deliveries. It never follows redirects
// or uses a proxy.
func NewClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		dialer.Control = control
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         dialer.DialContext,
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout:     30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Send posts body once. Any status outside 2xx is an error.
func Send(ctx context.Context, client *http.Client, url, secret, eventID, deliveryID string, body []byte) (status int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Kura")
	req.Header.Set("X-Kura-Event", eventID)
	req.Header.Set("X-Kura-Delivery", deliveryID)
	req.Header.Set("X-Kura-Signature", Sign(secret, body))
	res, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("deliver webhook: %w", err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return res.StatusCode, fmt.Errorf("webhook returned status %d", res.StatusCode)
	}
	return res.StatusCode, nil
}

var delays = []time.Duration{
	10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour,
}

// RetryDelay returns the wait before retry number attempt, counted from 1.
// It reports false when no retry is left.
func RetryDelay(attempt int) (time.Duration, bool) {
	if attempt < 1 || attempt > len(delays) {
		return 0, false
	}
	return delays[attempt-1], true
}

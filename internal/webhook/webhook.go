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
	"time"

	"github.com/emresimseeek/kura/internal/outbound"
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
	err := outbound.CheckURL(raw, allowPrivate)
	if errors.Is(err, outbound.ErrBlockedAddress) {
		return ErrBlockedAddress
	}
	return err
}

// IsBlockedIP reports whether ip falls into loopback, private, link-local,
// metadata, or reserved ranges.
func IsBlockedIP(ip netip.Addr) bool { return outbound.IsBlockedIP(ip) }

func blocked(ip netip.Addr) bool { return outbound.IsBlockedIP(ip) }

// NewClient returns the client used for deliveries. It never follows redirects
// or uses a proxy.
func NewClient(allowPrivate bool) *http.Client {
	c := (outbound.Policy{AllowPrivate: allowPrivate}).NewClient(10 * time.Second)
	if allowPrivate {
		return c
	}
	tr := c.Transport.(*http.Transport)
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if errors.Is(err, outbound.ErrBlockedAddress) {
			return nil, ErrBlockedAddress
		}
		return conn, err
	}
	return c
}

// hideURL removes the address from err, because hook URLs often hold a token.
func hideURL(err error) error {
	if e, ok := errors.AsType[*url.Error](err); ok {
		return e.Err
	}
	return err
}

// Send posts body once. Any status outside 2xx is an error. Errors do not
// contain the target URL.
func Send(ctx context.Context, client *http.Client, target, secret, eventID, deliveryID string, body []byte) (status int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("build request: %w", hideURL(err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Kura")
	req.Header.Set("X-Kura-Event", eventID)
	req.Header.Set("X-Kura-Delivery", deliveryID)
	req.Header.Set("X-Kura-Signature", Sign(secret, body))
	res, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("deliver webhook: %w", hideURL(err))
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

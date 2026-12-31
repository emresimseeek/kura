package service

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// limiter counts attempts in a sliding window.
type limiter struct {
	window time.Duration
	mu     sync.Mutex
	clock  func() time.Time
	hits   map[string][]time.Time
}

func newLimiter(window time.Duration) *limiter {
	return &limiter{window: window, clock: time.Now, hits: map[string][]time.Time{}}
}

func (l *limiter) setClock(fn func() time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if fn == nil {
		fn = time.Now
	}
	l.clock = fn
}

func (l *limiter) now() time.Time {
	l.mu.Lock()
	fn := l.clock
	l.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

func (l *limiter) recent(key string, now time.Time) []time.Time {
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.hits, key)
	} else {
		l.hits[key] = kept
	}
	return kept
}

type limit struct {
	key string
	max int
}

// take counts one attempt against every limit, or against none and fails when
// one is reached. It counts before the outcome is known, so that parallel
// requests cannot get past a limit; undo takes the attempt back.
func (l *limiter) take(limits ...limit) (undo func(), err error) {
	return l.takeAt(l.now(), limits...)
}

func (l *limiter) takeAt(now time.Time, limits ...limit) (undo func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.hits) > 10_000 {
		for k := range l.hits {
			l.recent(k, now)
		}
	}
	for _, x := range limits {
		if len(l.recent(x.key, now)) >= x.max {
			return nil, fail(429, "rate_limited", "Too many attempts. Try again in a few minutes")
		}
	}
	for _, x := range limits {
		l.hits[x.key] = append(l.hits[x.key], now)
	}
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, x := range limits {
			if n := len(l.hits[x.key]); n > 0 {
				l.hits[x.key] = l.hits[x.key][:n-1]
			}
		}
	}, nil
}

// full reports whether one of the limits is reached.
func (l *limiter) full(limits ...limit) bool {
	return l.fullAt(l.now(), limits...)
}

func (l *limiter) fullAt(now time.Time, limits ...limit) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, x := range limits {
		if len(l.recent(x.key, now)) >= x.max {
			return true
		}
	}
	return false
}

// mailbox names who gets the mail for an address. Many servers deliver
// name+anything to name.
func mailbox(email string) string {
	name, host, _ := strings.Cut(email, "@")
	name, _, _ = strings.Cut(name, "+")
	return name + "@" + host
}

// addressKey names a client. One IPv6 customer usually has a whole /64.
func addressKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Unmap().Is4() {
		return ip
	}
	p, _ := addr.WithZone("").Prefix(64)
	return p.String()
}

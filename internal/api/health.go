package api

import (
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	// HealthWindowSeconds is the rolling window tracked for 5xx error rates.
	HealthWindowSeconds = 600
	healthBucketSize    = 5 * time.Second
	healthBuckets       = HealthWindowSeconds / 5
)

type healthBucket struct {
	slot   int64
	total  int64
	errors int64
}

// countsAgainstVersion says which answers above 500 are faults of the server. The
// update script goes back to the old version when too many requests fail, so only
// what a version of the server can get wrong itself counts. Every answer of 500
// counts (an unexpected error or a panic); every code of service.Error above 500
// stands here.
var countsAgainstVersion = map[string]bool{
	"database_unavailable": true,  // The server does not reach its database.
	"not_ready":            false, // Said while the server starts or stops.
	"busy":                 false, // No free short link code was drawn.
	"git_down":             false, // GitHub did not answer.
	"git_limited":          false, // GitHub asks for a pause.
	"artifact_invalid":     false, // GitHub refused the artifact.
	"import_unreachable":   false, // The source of an import did not answer.
	"import_bad_response":  false, // The source of an import answered something else.
	"oauth_failed":         false, // The sign-in provider did not accept.
	"oauth_unreachable":    false, // The sign-in provider did not answer.
	"mail_failed":          false, // The mail server did not take the message.
	"no_space":             false, // The disk has no room for the file of this request.
}

// healthCounter tracks how many requests were answered and how many failed by a
// fault of the server over the last 10 minutes in fixed O(1) memory.
type healthCounter struct {
	mu      sync.Mutex
	now     func() time.Time
	buckets [healthBuckets]healthBucket
}

func newHealthCounter() *healthCounter {
	return &healthCounter{now: time.Now}
}

func (c *healthCounter) record(status int) {
	if status < http.StatusOK {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.current()
	b.total++
	if status == http.StatusInternalServerError {
		b.errors++
	}
}

// fault counts an error of the server whose answer is not a 500. record counts
// the request itself.
func (c *healthCounter) fault() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current().errors++
}

// current is the bucket of now. The caller holds the lock.
func (c *healthCounter) current() *healthBucket {
	slot := c.now().UnixNano() / int64(healthBucketSize)
	idx := int(slot % healthBuckets)
	if idx < 0 {
		idx += healthBuckets
	}
	if c.buckets[idx].slot != slot {
		c.buckets[idx] = healthBucket{slot: slot}
	}
	return &c.buckets[idx]
}

func (c *healthCounter) snapshot() (errors, total int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	nowSlot := c.now().UnixNano() / int64(healthBucketSize)
	minSlot := nowSlot - healthBuckets + 1
	for _, b := range c.buckets {
		if b.slot >= minSlot && b.slot <= nowSlot {
			total += b.total
			errors += b.errors
		}
	}
	return errors, total
}

// HealthStatus is returned on the loopback-only /_internal/autoupdate/health endpoint.
type HealthStatus struct {
	Ready         bool  `json:"ready"`
	WindowSeconds int   `json:"window_seconds"`
	Errors        int64 `json:"errors"`
	Total         int64 `json:"total"`
}

const internalHealthPath = "/_internal/autoupdate/health"

func isDirectLoopback(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Real-IP") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (srv *Server) handleAutoupdateHealth(w http.ResponseWriter, r *http.Request) {
	if !isDirectLoopback(r) {
		writeError(w, http.StatusForbidden, "forbidden", "This endpoint is only reachable from loopback inside the container")
		return
	}
	errs, total := srv.health.snapshot()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(HealthStatus{
		Ready:         srv.s.Ready(),
		WindowSeconds: HealthWindowSeconds,
		Errors:        errs,
		Total:         total,
	})
}

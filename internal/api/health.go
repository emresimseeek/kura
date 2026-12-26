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

// healthCounter tracks total HTTP answers and >=500 answers over the last 10
// minutes in fixed O(1) memory.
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
	slot := c.now().UnixNano() / int64(healthBucketSize)
	idx := int(slot % healthBuckets)
	if idx < 0 {
		idx += healthBuckets
	}
	if c.buckets[idx].slot != slot {
		c.buckets[idx] = healthBucket{slot: slot}
	}
	c.buckets[idx].total++
	if status >= http.StatusInternalServerError {
		c.buckets[idx].errors++
	}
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

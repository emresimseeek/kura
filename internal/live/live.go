// Package live delivers small change messages to connected browsers.
package live

import (
	"slices"
	"sync"
	"time"
)

// Message says what changed. Clients refetch what they show.
type Message struct {
	Kind        string `json:"kind"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	IssueID     string `json:"issue_id,omitempty"`
	TalkID      string `json:"talk_id,omitempty"`
	PageID      string `json:"page_id,omitempty"`
	ActorID     string `json:"actor_id,omitempty"`
	// ID, Seq and RunnerID are used by job.changed, job.steps and build.changed.
	ID       string `json:"id,omitempty"`
	Seq      *int64 `json:"seq,omitempty"`
	RunnerID string `json:"runner_id,omitempty"`
	// Build is only in a message of the kind Build.
	Build string `json:"build,omitempty"`
}

type Subscriber struct {
	UserID string
	C      chan Message
	// Lagged is closed when the subscriber was too slow. It must reconnect.
	Lagged chan struct{}
	once   sync.Once
}

// sent is a message that was published a moment ago.
type sent struct {
	at      time.Time
	message Message
	allowed func(userID string) bool
}

type Hub struct {
	mu   sync.RWMutex
	subs map[*Subscriber]struct{}
	// recent holds the last messages, oldest first, for those who connect a
	// moment after they have loaded their data. before is when the newest
	// message was published that is no longer in it.
	recent []sent
	before time.Time
	now    func() time.Time
}

const (
	// keepFor is longer than a page needs from its first request to its connection.
	keepFor  = 30 * time.Second
	keepMost = 500
	// queue is how many messages a subscriber may be behind.
	queue = 64
)

// Missed tells a client that more has changed than can be told one by one.
const Missed = "missed"

// Build names the web app that the server has. It is the first message of every connection.
const Build = "build"

func NewHub() *Hub { return &Hub{subs: map[*Subscriber]struct{}{}, now: time.Now} }

// MaxPerUser is far above the tabs and devices of one person.
const MaxPerUser = 50

// Subscribe returns nil when the user has MaxPerUser connections already. The
// subscriber also gets the messages of the time back, in which it has loaded
// what it shows, or one of the kind Missed when they are not all there any more.
func (h *Hub) Subscribe(userID string, back time.Duration) *Subscriber {
	s := &Subscriber{UserID: userID, C: make(chan Message, queue), Lagged: make(chan struct{})}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for other := range h.subs {
		if other.UserID == userID {
			n++
		}
	}
	if n >= MaxPerUser {
		return nil
	}
	h.subs[s] = struct{}{}
	if back <= 0 {
		return s
	}
	since := h.now().Add(-back)
	var missed []Message
	for _, r := range h.recent {
		if !r.at.Before(since) && r.allowed(userID) {
			missed = append(missed, r.message)
		}
	}
	if !h.before.Before(since) || len(missed) > queue/2 {
		missed = []Message{{Kind: Missed}}
	}
	for _, m := range missed {
		s.C <- m
	}
	return s
}

// remember keeps m for a while. The caller holds the lock.
func (h *Hub) remember(m Message, allowed func(userID string) bool) {
	now := h.now()
	h.recent = append(h.recent, sent{now, m, allowed})
	gone := max(len(h.recent)-keepMost, 0)
	for gone < len(h.recent) && now.Sub(h.recent[gone].at) > keepFor {
		gone++
	}
	if gone > 0 {
		h.before = h.recent[gone-1].at
		h.recent = slices.Delete(h.recent, 0, gone)
	}
}

func (h *Hub) Unsubscribe(s *Subscriber) {
	h.mu.Lock()
	delete(h.subs, s)
	h.mu.Unlock()
}

func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}

// Disconnect drops a user's connections, for example after losing access.
func (h *Hub) Disconnect(userID string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for s := range h.subs {
		if s.UserID == userID {
			s.once.Do(func() { close(s.Lagged) })
		}
	}
}

// Publish sends m to the users allowed reports true for.
func (h *Hub) Publish(m Message, allowed func(userID string) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.remember(m, allowed)
	for s := range h.subs {
		if !allowed(s.UserID) {
			continue
		}
		select {
		case s.C <- m:
		default:
			s.once.Do(func() { close(s.Lagged) })
		}
	}
}

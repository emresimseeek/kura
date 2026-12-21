// Package live delivers small change messages to connected browsers.
package live

import "sync"

// Message says what changed. Clients refetch what they show.
type Message struct {
	Kind        string `json:"kind"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	IssueID     string `json:"issue_id,omitempty"`
	PageID      string `json:"page_id,omitempty"`
	ActorID     string `json:"actor_id,omitempty"`
}

type Subscriber struct {
	UserID string
	C      chan Message
	// Lagged is closed when the subscriber was too slow. It must reconnect.
	Lagged chan struct{}
	once   sync.Once
}

type Hub struct {
	mu   sync.RWMutex
	subs map[*Subscriber]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[*Subscriber]struct{}{}} }

func (h *Hub) Subscribe(userID string) *Subscriber {
	s := &Subscriber{UserID: userID, C: make(chan Message, 64), Lagged: make(chan struct{})}
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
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
	h.mu.RLock()
	defer h.mu.RUnlock()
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

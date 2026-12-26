package service

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	// WakeKeyPrefix identifies narrow hook keys accepted only by POST /api/v1/wake/poll.
	WakeKeyPrefix = "kura_wk_"

	wakePollTimeout     = 25 * time.Second
	wakeMaxWaitSeconds  = 25
	wakeMaxSessionLen   = 128
	wakeMaxRepoLen      = 300
	wakeLastUsedMinStep = 60_000
	wakeMaxCallConns    = 4096
)

// WakeKeyStatus describes whether a connection has a wake key without exposing its secret.
type WakeKeyStatus struct {
	Exists       bool    `json:"exists"`
	ConnectionID string  `json:"connection_id"`
	ID           *string `json:"id,omitempty"`
	Prefix       *string `json:"prefix,omitempty"`
	LastUsedAt   *int64  `json:"last_used_at,omitempty"`
	CreatedAt    *int64  `json:"created_at,omitempty"`
}

// WakeKeyCreated returns a newly issued wake key once. Only its hash is stored.
type WakeKeyCreated struct {
	ID           string `json:"id"`
	ConnectionID string `json:"connection_id"`
	Prefix       string `json:"prefix"`
	Token        string `json:"token"`
	CreatedAt    int64  `json:"created_at"`
}

// WakeActor is resolved only from a wake key on POST /api/v1/wake/poll.
type WakeActor struct {
	WakeKeyID    string
	ConnectionID string
	OwnerID      string
	CreatedAt    int64
	ExpiresAt    *int64
	ReadActor    Actor
}

// WakePollInput is the request body of POST /api/v1/wake/poll.
type WakePollInput struct {
	SessionID   string `json:"session_id"`
	Repo        string `json:"repo,omitempty"`
	WaitSeconds *int64 `json:"wait_seconds,omitempty"`
	// Active defaults to true; loop continuations send false so idle polling does
	// not override which session was active last.
	Active *bool `json:"active,omitempty"`
}

// WakeItem identifies one waiting mailbox item without exposing message bodies.
type WakeItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Key       string `json:"key,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
}

// WakePollOutput is the response of POST /api/v1/wake/poll.
type WakePollOutput struct {
	Items     []WakeItem `json:"items"`
	Count     int        `json:"count"`
	Questions int        `json:"questions"`
	Plans     int        `json:"plans"`
	News      int        `json:"news"`
	Replaced  bool       `json:"replaced,omitempty"`
}

type wakeWaiter struct {
	connectionID string
	ownerID      string
	sessionID    string
	repo         string
	lastActiveAt int64
	lastWokenAt  int64
	paused       bool
	seq          uint64
	limited      bool
	projects     []string
	ch           chan struct{}
	superseded   chan struct{}
	revoked      chan struct{}
}

func (w *wakeWaiter) reaches(projectID string) bool {
	return projectID == "" || !w.limited || slices.Contains(w.projects, projectID)
}

func (w *wakeWaiter) signal() {
	select {
	case w.ch <- struct{}{}:
	default:
	}
}

// wakeHub tracks active long-pollers in memory so at most one waiter stays active
// per (connection_id, session_id), repo-matching waiters win deterministically,
// and revoking a connection ends its waiting requests immediately.
type wakeHub struct {
	mu             sync.Mutex
	nextSeq        uint64
	bySession      map[wakeSessionKey]*wakeWaiter
	byOwner        map[string]map[*wakeWaiter]struct{}
	byConn         map[string]map[*wakeWaiter]struct{}
	lastCallByConn map[string]int64
}

type wakeSessionKey struct {
	connectionID string
	sessionID    string
}

func (h *wakeHub) register(w *wakeWaiter, lastWokenAt int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.bySession == nil {
		h.bySession = map[wakeSessionKey]*wakeWaiter{}
		h.byOwner = map[string]map[*wakeWaiter]struct{}{}
		h.byConn = map[string]map[*wakeWaiter]struct{}{}
		h.lastCallByConn = map[string]int64{}
	}
	h.nextSeq++
	w.seq = h.nextSeq
	w.lastWokenAt = lastWokenAt
	w.paused = lastWokenAt > 0 && h.lastCallByConn[w.connectionID] <= lastWokenAt
	w.ch = make(chan struct{}, 1)
	w.superseded = make(chan struct{})
	w.revoked = make(chan struct{})

	key := wakeSessionKey{connectionID: w.connectionID, sessionID: w.sessionID}
	if prev := h.bySession[key]; prev != nil {
		close(prev.superseded)
		h.removeLocked(prev)
	}
	h.bySession[key] = w
	if h.byOwner[w.ownerID] == nil {
		h.byOwner[w.ownerID] = map[*wakeWaiter]struct{}{}
	}
	h.byOwner[w.ownerID][w] = struct{}{}
	if h.byConn[w.connectionID] == nil {
		h.byConn[w.connectionID] = map[*wakeWaiter]struct{}{}
	}
	h.byConn[w.connectionID][w] = struct{}{}
	// Wake sibling waiters so repo/recency selection re-runs immediately.
	for other := range h.byOwner[w.ownerID] {
		if other != w {
			other.signal()
		}
	}
}

func (h *wakeHub) unregister(w *wakeWaiter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := wakeSessionKey{connectionID: w.connectionID, sessionID: w.sessionID}
	if cur := h.bySession[key]; cur == w {
		delete(h.bySession, key)
	}
	h.removeLocked(w)
	for other := range h.byOwner[w.ownerID] {
		other.signal()
	}
}

func (h *wakeHub) removeLocked(w *wakeWaiter) {
	if set := h.byOwner[w.ownerID]; set != nil {
		delete(set, w)
		if len(set) == 0 {
			delete(h.byOwner, w.ownerID)
		}
	}
	if set := h.byConn[w.connectionID]; set != nil {
		delete(set, w)
		if len(set) == 0 {
			delete(h.byConn, w.connectionID)
		}
	}
}

func (h *wakeHub) disconnect(connectionIDs ...string) {
	if len(connectionIDs) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range connectionIDs {
		if id == "" {
			continue
		}
		set := h.byConn[id]
		if len(set) == 0 {
			continue
		}
		delete(h.byConn, id)
		for w := range set {
			key := wakeSessionKey{connectionID: w.connectionID, sessionID: w.sessionID}
			if cur := h.bySession[key]; cur == w {
				delete(h.bySession, key)
			}
			if owners := h.byOwner[w.ownerID]; owners != nil {
				delete(owners, w)
				if len(owners) == 0 {
					delete(h.byOwner, w.ownerID)
				}
			}
			close(w.revoked)
		}
	}
}

func (h *wakeHub) noteCall(connectionID string, atMs int64) {
	if connectionID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.lastCallByConn == nil {
		h.lastCallByConn = map[string]int64{}
	}
	if cur, ok := h.lastCallByConn[connectionID]; !ok {
		if len(h.lastCallByConn) >= wakeMaxCallConns {
			var oldestID string
			var oldestAt int64
			for id, ts := range h.lastCallByConn {
				if len(h.byConn[id]) > 0 {
					continue
				}
				if oldestID == "" || ts < oldestAt {
					oldestID, oldestAt = id, ts
				}
			}
			if oldestID != "" {
				delete(h.lastCallByConn, oldestID)
			}
		}
		h.lastCallByConn[connectionID] = atMs
	} else if atMs > cur {
		h.lastCallByConn[connectionID] = atMs
	}
	latest := h.lastCallByConn[connectionID]
	var owners []string
	for w := range h.byConn[connectionID] {
		if w.paused && latest > w.lastWokenAt {
			w.paused = false
			if !slices.Contains(owners, w.ownerID) {
				owners = append(owners, w.ownerID)
			}
		}
	}
	for _, ownerID := range owners {
		for other := range h.byOwner[ownerID] {
			other.signal()
		}
	}
}

func (h *wakeHub) syncPaused(w *wakeWaiter, lastWokenAt int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	paused := lastWokenAt > 0 && h.lastCallByConn[w.connectionID] <= lastWokenAt
	changed := w.paused != paused
	w.lastWokenAt = lastWokenAt
	w.paused = paused
	if changed && paused {
		for other := range h.byOwner[w.ownerID] {
			if other != w {
				other.signal()
			}
		}
	}
	return paused
}

func (h *wakeHub) markWoken(w *wakeWaiter, wokenAt int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.lastCallByConn[w.connectionID] > wokenAt {
		return
	}
	if wokenAt > w.lastWokenAt {
		w.lastWokenAt = wokenAt
	}
	w.paused = true
	for other := range h.byOwner[w.ownerID] {
		if other != w {
			other.signal()
		}
	}
}

// preferred returns the single waiter that should claim an item in projectID
// with normalized repository names repos. Paused waiters are skipped. Waiters
// whose repo matches beat non-matching ones; ties break by newest lastActiveAt,
// then newest seq, then sessionID.
func (h *wakeHub) preferred(ownerID, projectID string, repos map[string]bool) *wakeWaiter {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := h.byOwner[ownerID]
	var best *wakeWaiter
	bestMatches := false
	for w := range set {
		if w.paused || !w.reaches(projectID) {
			continue
		}
		matches := len(repos) > 0 && w.repo != "" && repos[w.repo]
		if best == nil ||
			(matches && !bestMatches) ||
			(matches == bestMatches && (w.lastActiveAt > best.lastActiveAt ||
				(w.lastActiveAt == best.lastActiveAt && (w.seq > best.seq ||
					(w.seq == best.seq && w.sessionID < best.sessionID))))) {
			best = w
			bestMatches = matches
		}
	}
	return best
}

func (s *Service) wakeEnded(q *store.Q, connectionIDs ...string) {
	ids := uniqueNonEmpty(connectionIDs)
	if len(ids) == 0 {
		return
	}
	q.AfterCommit(func() {
		s.wake.disconnect(ids...)
	})
}

func (s *Service) wakeEndedIDs(ctx context.Context, q *store.Q, userID string, browserOnly bool) []string {
	var ids []string
	if browserOnly {
		_ = q.Select(ctx, &ids, `SELECT id FROM api_keys WHERE kind = 'browser' AND revoked_at IS NULL
			AND user_id IN (SELECT id FROM users WHERE owner_id = ?)`, userID)
	} else {
		_ = q.Select(ctx, &ids, `SELECT id FROM api_keys WHERE revoked_at IS NULL
			AND user_id IN (SELECT id FROM users WHERE id = ? OR owner_id = ?)`, userID, userID)
	}
	return ids
}

// WakeKeyStatus returns whether connectionID currently has a wake key.
func (s *Service) WakeKeyStatus(ctx context.Context, a Actor, connectionID string) (WakeKeyStatus, error) {
	out := WakeKeyStatus{ConnectionID: connectionID}
	q := s.DB.Q()
	if err := s.requireManagedConnection(ctx, q, a, connectionID, false); err != nil {
		return out, err
	}
	var row struct {
		ID         string `db:"id"`
		Prefix     string `db:"prefix"`
		LastUsedAt *int64 `db:"last_used_at"`
		CreatedAt  int64  `db:"created_at"`
	}
	err := q.Get(ctx, &row, `SELECT id, prefix, last_used_at, created_at FROM wake_keys WHERE connection_id = ?`, connectionID)
	if store.NotFound(err) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Exists = true
	out.ID = &row.ID
	out.Prefix = &row.Prefix
	out.LastUsedAt = row.LastUsedAt
	out.CreatedAt = &row.CreatedAt
	return out, nil
}

// CreateWakeKey creates or replaces the narrow wake key bound to connectionID.
// Browser session only; returns the token once.
func (s *Service) CreateWakeKey(ctx context.Context, a Actor, connectionID string) (WakeKeyCreated, error) {
	var out WakeKeyCreated
	if err := a.Person(); err != nil {
		return out, err
	}
	token := randomToken(WakeKeyPrefix)
	now := s.clock().UnixMilli()
	out = WakeKeyCreated{
		ID:           store.NewID(),
		ConnectionID: connectionID,
		Prefix:       token[:min(len(token), 12)],
		Token:        token,
		CreatedAt:    now,
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "api_keys", connectionID); err != nil {
			return orNotFound(err)
		}
		if err := s.requireManagedConnection(ctx, q, a, connectionID, true); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM wake_keys WHERE connection_id = ?`, connectionID); err != nil {
			return err
		}
		if err := q.Insert(ctx, "wake_keys", "id, connection_id, prefix, key_hash, created_at",
			out.ID, connectionID, out.Prefix, hashToken(token), now); err != nil {
			return err
		}
		s.wakeEnded(q, connectionID)
		return s.audit(ctx, q, a, "wake_key.created", "api_key", connectionID, map[string]any{"wake_key_id": out.ID})
	})
	return out, err
}

// DeleteWakeKey removes the wake key bound to connectionID and disconnects its waiters.
func (s *Service) DeleteWakeKey(ctx context.Context, a Actor, connectionID string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "api_keys", connectionID); err != nil {
			return orNotFound(err)
		}
		if err := s.requireManagedConnection(ctx, q, a, connectionID, false); err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `DELETE FROM wake_keys WHERE connection_id = ?`, connectionID)
		if err != nil {
			return err
		}
		if n > 0 {
			s.wakeEnded(q, connectionID)
			return s.audit(ctx, q, a, "wake_key.deleted", "api_key", connectionID, nil)
		}
		return nil
	})
}

func (s *Service) requireManagedConnection(ctx context.Context, q *store.Q, a Actor, connectionID string, mustBeActive bool) error {
	if err := a.Person(); err != nil {
		return err
	}
	var row struct {
		UserID    string `db:"user_id"`
		RevokedAt *int64 `db:"revoked_at"`
		ExpiresAt *int64 `db:"expires_at"`
		Hidden    bool   `db:"hidden"`
	}
	err := q.Get(ctx, &row, `SELECT user_id, revoked_at, expires_at, hidden FROM api_keys WHERE id = ?`, connectionID)
	if store.NotFound(err) || row.Hidden {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if _, err := s.managedUser(ctx, q, a, row.UserID); err != nil {
		return err
	}
	if mustBeActive {
		now := s.clock().UnixMilli()
		if row.RevokedAt != nil || (row.ExpiresAt != nil && *row.ExpiresAt <= now) {
			return fail(http.StatusConflict, "wrong_state", "This connection has ended")
		}
	}
	return nil
}

// WakeKeyActor resolves a wake bearer token bound to a live connection.
// Tokens without WakeKeyPrefix, or whose connection ended, are rejected with 401 bad_key.
func (s *Service) WakeKeyActor(ctx context.Context, token, ip string) (WakeActor, error) {
	if !strings.HasPrefix(token, WakeKeyPrefix) {
		return WakeActor{}, fail(http.StatusUnauthorized, "bad_key", "The wake key is not valid")
	}
	return s.wakeKeyActorQ(ctx, s.DB.Q(), "wk.key_hash = ?", hashToken(token), ip)
}

func (s *Service) wakeKeyActorByID(ctx context.Context, wakeKeyID, ip string) (WakeActor, error) {
	return s.wakeKeyActorQ(ctx, s.DB.Q(), "wk.id = ?", wakeKeyID, ip)
}

func (s *Service) wakeKeyActorQ(ctx context.Context, q *store.Q, where, lookup, ip string) (WakeActor, error) {
	var row struct {
		User
		WakeKeyID        string `db:"wake_key_id"`
		WakeKeyCreatedAt int64  `db:"wake_key_created_at"`
		ConnectionID     string `db:"connection_id"`
		Scopes           string `db:"scopes"`
		Limited          bool   `db:"limited"`
		OwnNames         bool   `db:"own_names"`
		ExpiresAt        *int64 `db:"expires_at"`
		OwnerUserID      string `db:"owner_user_id"`
	}
	now := s.clock().UnixMilli()
	err := q.Get(ctx, &row, `SELECT u.*, wk.id AS wake_key_id, wk.created_at AS wake_key_created_at, k.id AS connection_id,
			k.scopes, k.limited, k.own_names, k.expires_at,
			COALESCE(u.owner_id, m.owner_id, u.id) AS owner_user_id
		FROM wake_keys wk
		JOIN api_keys k ON k.id = wk.connection_id
		JOIN users u ON u.id = k.user_id
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users o ON o.id = COALESCE(u.owner_id, m.owner_id)
		WHERE `+where+` AND k.revoked_at IS NULL AND NOT k.hidden
			AND (k.expires_at IS NULL OR k.expires_at > ?)
			AND u.disabled_at IS NULL AND o.disabled_at IS NULL`, lookup, now)
	if store.NotFound(err) {
		return WakeActor{}, fail(http.StatusUnauthorized, "bad_key", "The wake key is not valid")
	}
	if err != nil {
		return WakeActor{}, err
	}
	scopes := strings.Split(row.Scopes, ",")
	if !slices.Contains(scopes, ScopeRead) {
		return WakeActor{}, fail(http.StatusUnauthorized, "bad_key", "The wake key is not valid")
	}
	readActor := Actor{
		UserID:  row.ID,
		Name:    row.Name,
		Kind:    row.Kind,
		Via:     "wake",
		IP:      ip,
		KeyID:   row.ConnectionID,
		Scopes:  scopes,
		Limited: row.Limited,
		paused:  row.PausedAt != nil,
	}
	if err := q.Select(ctx, &readActor.Projects, `SELECT project_id FROM api_key_projects WHERE api_key_id = ?`, row.ConnectionID); err != nil {
		return WakeActor{}, err
	}
	if readActor.Kind == "agent" {
		readActor.AgentID = row.ID
		readActor.AgentName = row.Name
		readActor.ownNames = row.OwnNames
		readActor.agentType = deref(row.AgentType)
		readActor.program = row.Program
	}
	return WakeActor{
		WakeKeyID:    row.WakeKeyID,
		ConnectionID: row.ConnectionID,
		OwnerID:      row.OwnerUserID,
		CreatedAt:    row.WakeKeyCreatedAt,
		ExpiresAt:    row.ExpiresAt,
		ReadActor:    readActor,
	}, nil
}

// normalizeWakeRepo strips any scheme, credentials, port, query, fragment, and
// trailing .git suffix so credentials never enter storage or logs.
func normalizeWakeRepo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) > wakeMaxRepoLen {
		s = s[:wakeMaxRepoLen]
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			// Fall back to stripping anything before '@' in the authority segment.
			if idx := strings.Index(s, "://"); idx >= 0 {
				rest := s[idx+3:]
				if at := strings.IndexByte(rest, '@'); at >= 0 {
					rest = rest[at+1:]
				}
				if slash := strings.IndexByte(rest, '/'); slash >= 0 {
					s = rest[slash+1:]
				} else {
					return ""
				}
			}
		} else {
			u.User = nil
			u.RawQuery = ""
			u.Fragment = ""
			s = strings.TrimPrefix(u.Path, "/")
		}
	} else {
		// SCP-like SSH syntax: git@host:owner/repo.git (or user:pass@host/owner/repo.git).
		if qIdx := strings.IndexAny(s, "?#"); qIdx >= 0 {
			s = s[:qIdx]
		}
		if at := strings.LastIndexByte(s, '@'); at >= 0 {
			s = s[at+1:]
		}
		if colon := strings.IndexByte(s, ':'); colon >= 0 {
			slash := strings.IndexByte(s, '/')
			if slash < 0 || colon < slash {
				s = s[colon+1:]
			}
		}
	}
	s = strings.Trim(s, "/")
	s = strings.TrimSuffix(strings.ToLower(s), ".git")
	s = strings.Trim(s, "/")
	if !strings.Contains(s, "/") {
		return ""
	}
	// Collapse any host prefix (for example github.com/owner/repo) to owner/repo.
	parts := strings.Split(s, "/")
	var clean []string
	for _, p := range parts {
		if p != "" && p != "." && p != ".." {
			clean = append(clean, p)
		}
	}
	if len(clean) < 2 {
		return ""
	}
	if len(clean) >= 3 && strings.ContainsRune(clean[0], '.') {
		clean = clean[len(clean)-2:]
	}
	if len(clean) > 2 {
		return strings.Join(clean[len(clean)-2:], "/")
	}
	return strings.Join(clean, "/")
}

func (s *Service) recordWakeSession(ctx context.Context, wa WakeActor, sessionID, repo string, active bool, nowMs int64) (lastActiveAt, lastWokenAt int64, err error) {
	q := s.DB.Q()
	// Update wake_keys.last_used_at sparsely to avoid unnecessary writes on quiet polls.
	if err := q.Exec(ctx, `UPDATE wake_keys SET last_used_at = ? WHERE id = ? AND (last_used_at IS NULL OR last_used_at <= ?)`,
		nowMs, wa.WakeKeyID, nowMs-wakeLastUsedMinStep); err != nil {
		return 0, 0, err
	}
	if active {
		err := q.Get(ctx, &lastWokenAt, `INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT (connection_id, session_id) DO UPDATE SET repo = excluded.repo, last_active_at = excluded.last_active_at
			RETURNING COALESCE(last_woken_at, 0)`,
			wa.ConnectionID, sessionID, repo, nowMs)
		if err != nil {
			return 0, 0, err
		}
		return nowMs, lastWokenAt, nil
	}
	var row struct {
		LastActiveAt int64 `db:"last_active_at"`
		LastWokenAt  int64 `db:"last_woken_at"`
	}
	err = q.Get(ctx, &row, `SELECT last_active_at, COALESCE(last_woken_at, 0) AS last_woken_at FROM wake_sessions WHERE connection_id = ? AND session_id = ?`,
		wa.ConnectionID, sessionID)
	if store.NotFound(err) {
		if err := q.Exec(ctx, `INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT (connection_id, session_id) DO NOTHING`,
			wa.ConnectionID, sessionID, repo, nowMs); err != nil {
			return 0, 0, err
		}
		err = q.Get(ctx, &row, `SELECT last_active_at, COALESCE(last_woken_at, 0) AS last_woken_at FROM wake_sessions WHERE connection_id = ? AND session_id = ?`,
			wa.ConnectionID, sessionID)
		if err != nil {
			return 0, 0, err
		}
		return row.LastActiveAt, row.LastWokenAt, nil
	}
	if err != nil {
		return 0, 0, err
	}
	if err := q.Exec(ctx, `UPDATE wake_sessions SET repo = ? WHERE connection_id = ? AND session_id = ? AND repo <> ?`,
		repo, wa.ConnectionID, sessionID, repo); err != nil {
		return 0, 0, err
	}
	return row.LastActiveAt, row.LastWokenAt, nil
}

type wakeCandidate struct {
	item      WakeItem
	mailItem  string
	projectID string
	createdAt int64
	isNews    bool
}

func isWakeInboxKind(kind string) bool {
	return oneOf(kind,
		"question.answered",
		"question.corrected",
		"question.plan_decided",
		"question.asked_back",
		"question.closed",
		"agent.messaged",
		"mentioned",
	)
}

func isWakeInboxEvent(userID, kind, eventKind, field string, newValue *string) bool {
	if isWakeInboxKind(kind) {
		return true
	}
	return (field == "assignee_id" && newValue != nil && userID != "" && *newValue == userID) || eventKind == "issue.review_needed"
}

func wakeCandidateRank(c wakeCandidate) int {
	if c.isNews {
		return 1
	}
	if c.item.Kind == kindPlan {
		return 2
	}
	return 3
}

func wakeMergeKey(c wakeCandidate) string {
	if c.item.Key != "" {
		return c.projectID + "\x00" + c.item.Key
	}
	return c.item.ID
}

func mergeWakeCandidates(claimed []wakeCandidate) WakePollOutput {
	merged := make([]wakeCandidate, 0, len(claimed))
	posByKey := make(map[string]int, len(claimed))
	for _, c := range claimed {
		dk := wakeMergeKey(c)
		if idx, seen := posByKey[dk]; seen {
			if wakeCandidateRank(c) > wakeCandidateRank(merged[idx]) {
				merged[idx] = c
			}
			continue
		}
		posByKey[dk] = len(merged)
		merged = append(merged, c)
	}
	out := WakePollOutput{Items: make([]WakeItem, 0, len(merged)), Count: len(merged)}
	for _, c := range merged {
		out.Items = append(out.Items, c.item)
		if c.isNews {
			out.News++
		} else if c.item.Kind == kindPlan {
			out.Plans++
		} else {
			out.Questions++
		}
	}
	return out
}

func (s *Service) wakeCandidates(ctx context.Context, items []waitingQuestion) ([]wakeCandidate, map[string]map[string]bool, error) {
	if len(items) == 0 {
		return nil, nil, nil
	}
	q := s.DB.Q()
	var questionIDs []string
	var notifIDs []string
	for _, it := range items {
		if strings.HasPrefix(it.MailItem, "n:") {
			if it.Wake {
				notifIDs = append(notifIDs, it.ID)
			}
		} else {
			questionIDs = append(questionIDs, it.ID)
		}
	}
	type qMeta struct {
		ID           string `db:"id"`
		Kind         string `db:"kind"`
		ProjectID    string `db:"project_id"`
		TextCount    int    `db:"text_count"`
		CreatedAt    int64  `db:"created_at"`
		LastTextAt   int64  `db:"last_text_at"`
		LastPassedAt int64  `db:"last_passed_at"`
	}
	metaByID := make(map[string]qMeta, len(questionIDs))
	projectSet := map[string]bool{}
	if len(questionIDs) > 0 {
		var metas []qMeta
		if err := q.SelectIn(ctx, &metas, `SELECT x.id, x.kind, COALESCE(x.project_id, i.project_id) AS project_id,
				(SELECT COUNT(*) FROM question_texts qt WHERE qt.question_id = x.id) AS text_count,
				x.created_at,
				COALESCE((SELECT MAX(qt.created_at) FROM question_texts qt WHERE qt.question_id = x.id), 0) AS last_text_at,
				COALESCE((SELECT MAX(e.created_at) FROM events e WHERE e.issue_id = x.issue_id AND e.kind IN ('agent.passed_question', 'agent.passed_plan') AND e.new_value = x.id), 0) AS last_passed_at
			FROM questions x
			LEFT JOIN issues i ON i.id = x.issue_id
			WHERE x.id IN (?)`, uniqueNonEmpty(questionIDs)); err != nil {
			return nil, nil, err
		}
		for _, m := range metas {
			metaByID[m.ID] = m
			if m.ProjectID != "" {
				projectSet[m.ProjectID] = true
			}
		}
	}
	type nMeta struct {
		ID        string `db:"id"`
		ProjectID string `db:"project_id"`
		CreatedAt int64  `db:"created_at"`
	}
	notifByID := make(map[string]nMeta, len(notifIDs))
	if len(notifIDs) > 0 {
		var nRows []nMeta
		if err := q.SelectIn(ctx, &nRows, `SELECT n.id, n.created_at,
				COALESCE(CASE WHEN e.kind IN ('repository.moved', 'agent.proposal_created') OR (e.issue_id IS NULL AND e.page_id IS NULL AND e.kind IN (`+standaloneQuestionEventKinds+`)) THEN e.project_id ELSE COALESCE(i.project_id, sp.project_id) END, e.project_id, '') AS project_id
			FROM notifications n
			JOIN events e ON e.id = n.event_id
			LEFT JOIN issues i ON i.id = e.issue_id
			LEFT JOIN pages pg ON pg.id = e.page_id
			LEFT JOIN spaces sp ON sp.id = pg.space_id
			WHERE n.id IN (?)`, uniqueNonEmpty(notifIDs)); err != nil {
			return nil, nil, err
		}
		for _, nr := range nRows {
			notifByID[nr.ID] = nr
			if nr.ProjectID != "" {
				projectSet[nr.ProjectID] = true
			}
		}
	}
	candidates := make([]wakeCandidate, 0, len(items))
	for _, it := range items {
		if strings.HasPrefix(it.MailItem, "n:") {
			if !it.Wake {
				continue
			}
			nr, ok := notifByID[it.ID]
			if !ok {
				continue
			}
			candidates = append(candidates, wakeCandidate{
				item: WakeItem{
					ID:        it.ID,
					Kind:      it.Kind,
					Key:       it.Key,
					ProjectID: nr.ProjectID,
				},
				mailItem:  it.MailItem,
				projectID: nr.ProjectID,
				createdAt: nr.CreatedAt,
				isNews:    true,
			})
			continue
		}
		if m, ok := metaByID[it.ID]; ok {
			mailItem := it.MailItem
			if mailItem == "" {
				mailItem = questionMailItem(m.ID, m.TextCount)
			}
			candidates = append(candidates, wakeCandidate{
				item: WakeItem{
					ID:        it.ID,
					Kind:      m.Kind,
					Key:       it.Key,
					ProjectID: m.ProjectID,
				},
				mailItem:  mailItem,
				projectID: m.ProjectID,
				createdAt: max(m.CreatedAt, m.LastTextAt, m.LastPassedAt),
			})
		}
	}
	if len(projectSet) == 0 {
		return candidates, nil, nil
	}
	projectIDs := make([]string, 0, len(projectSet))
	for pid := range projectSet {
		projectIDs = append(projectIDs, pid)
	}
	var repoRows []struct {
		ProjectID string `db:"project_id"`
		Name      string `db:"name"`
	}
	if err := q.SelectIn(ctx, &repoRows, `SELECT pr.project_id, LOWER(gr.name) AS name
		FROM project_repos pr
		JOIN git_repos gr ON gr.id = pr.repo_id
		WHERE pr.enabled AND pr.project_id IN (?)`, projectIDs); err != nil {
		return nil, nil, err
	}
	var oldRows []struct {
		ProjectID string `db:"project_id"`
		Name      string `db:"name"`
	}
	if err := q.SelectIn(ctx, &oldRows, `SELECT pr.project_id, LOWER(grn.name) AS name
		FROM project_repos pr
		JOIN git_repo_names grn ON grn.repo_id = pr.repo_id
		WHERE pr.enabled AND pr.project_id IN (?)`, projectIDs); err != nil {
		return nil, nil, err
	}
	reposByProject := map[string]map[string]bool{}
	addRepo := func(pid, name string) {
		name = normalizeWakeRepo(name)
		if name == "" {
			return
		}
		if reposByProject[pid] == nil {
			reposByProject[pid] = map[string]bool{}
		}
		reposByProject[pid][name] = true
	}
	for _, r := range repoRows {
		addRepo(r.ProjectID, r.Name)
	}
	for _, r := range oldRows {
		addRepo(r.ProjectID, r.Name)
	}
	return candidates, reposByProject, nil
}

// PollWake holds a long-poll request until a waiting mailbox item can wake this
// session, the wait expires, a newer poll replaces this session, or the
// connection ends.
func (s *Service) PollWake(ctx context.Context, wa WakeActor, in WakePollInput) (WakePollOutput, error) {
	empty := WakePollOutput{Items: []WakeItem{}}
	sessionID, err := line("session_id", in.SessionID, 1, wakeMaxSessionLen)
	if err != nil || strings.ContainsAny(sessionID, " \t\r\n") {
		return empty, invalid("session_id is required")
	}
	repo := normalizeWakeRepo(in.Repo)
	wait := s.wakePollTimeout
	if wait <= 0 {
		wait = wakePollTimeout
	}
	if in.WaitSeconds != nil {
		if *in.WaitSeconds < 0 || *in.WaitSeconds > wakeMaxWaitSeconds {
			return empty, invalid("wait_seconds must be between 0 and 25")
		}
		wait = time.Duration(*in.WaitSeconds) * time.Second
	}
	active := in.Active == nil || *in.Active

	if s.isStopping() {
		return empty, nil
	}

	now := s.clock()
	nowMs := now.UnixMilli()
	// Confirm the key is still valid before registering.
	wa, err = s.wakeKeyActorByID(ctx, wa.WakeKeyID, wa.ReadActor.IP)
	if errors.Is(err, errWakeStopping) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	lastActiveAt, lastWokenAt, err := s.recordWakeSession(ctx, wa, sessionID, repo, active, nowMs)
	if errors.Is(err, errWakeStopping) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}

	// Subscribe to mailbox arrivals before reading waitingItems so no signal is lost.
	mailCh, stopMail := s.watchMailbox(wa.OwnerID)
	defer stopMail()

	w := &wakeWaiter{
		connectionID: wa.ConnectionID,
		ownerID:      wa.OwnerID,
		sessionID:    sessionID,
		repo:         repo,
		lastActiveAt: lastActiveAt,
		limited:      wa.ReadActor.Limited,
		projects:     slices.Clone(wa.ReadActor.Projects),
	}
	s.wake.register(w, lastWokenAt)
	defer s.wake.unregister(w)

	deadline := now.Add(wait)
	if wa.ExpiresAt != nil {
		exp := time.UnixMilli(*wa.ExpiresAt)
		if exp.Before(deadline) {
			deadline = exp
		}
	}
	var waited time.Duration

	for {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		if s.isStopping() {
			return empty, nil
		}
		select {
		case <-w.revoked:
			return empty, fail(http.StatusUnauthorized, "bad_key", "The wake key is not valid")
		case <-w.superseded:
			out := empty
			out.Replaced = true
			return out, nil
		default:
		}
		checkNow := s.clock()
		cur, err := s.wakeKeyActorByID(ctx, wa.WakeKeyID, wa.ReadActor.IP)
		if err != nil {
			return empty, err
		}
		out, err := s.tryClaimWake(ctx, cur, w, checkNow)
		if err != nil {
			return empty, err
		}
		if len(out.Items) > 0 {
			return out, nil
		}
		if wait == 0 {
			return empty, nil
		}
		remaining := deadline.Sub(checkNow)
		if remaining <= 0 {
			if cur.ExpiresAt != nil && checkNow.UnixMilli() >= *cur.ExpiresAt {
				return empty, fail(http.StatusUnauthorized, "bad_key", "The wake key is not valid")
			}
			return empty, nil
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return empty, ctx.Err()
		case <-s.stoppingDone():
			timer.Stop()
			return empty, nil
		case <-w.revoked:
			timer.Stop()
			return empty, fail(http.StatusUnauthorized, "bad_key", "The wake key is not valid")
		case <-w.superseded:
			timer.Stop()
			out := empty
			out.Replaced = true
			return out, nil
		case <-w.ch:
			timer.Stop()
		case <-mailCh:
			timer.Stop()
		case <-timer.C:
			waited += remaining
			after := s.clock()
			if cur.ExpiresAt != nil && after.UnixMilli() >= *cur.ExpiresAt {
				return empty, fail(http.StatusUnauthorized, "bad_key", "The wake key is not valid")
			}
			if !deadline.After(after) || waited >= wait {
				return empty, nil
			}
		}
	}
}

var errWakeStopping = errors.New("wake polling stopped for shutdown")

func (s *Service) tryClaimWake(ctx context.Context, wa WakeActor, w *wakeWaiter, now time.Time) (WakePollOutput, error) {
	empty := WakePollOutput{Items: []WakeItem{}}
	if s.isStopping() {
		return empty, nil
	}
	q := s.DB.Q()
	var lastWokenAt int64
	if err := q.Get(ctx, &lastWokenAt, `SELECT COALESCE(last_woken_at, 0) FROM wake_sessions WHERE connection_id = ? AND session_id = ?`,
		wa.ConnectionID, w.sessionID); err != nil && !store.NotFound(err) {
		return empty, err
	}
	if s.wake.syncPaused(w, lastWokenAt) {
		return empty, nil
	}
	items, ok := s.waitingItems(ctx, wa.ReadActor, now)
	if !ok || len(items) == 0 {
		return empty, nil
	}
	candidates, reposByProject, err := s.wakeCandidates(ctx, items)
	if errors.Is(err, errWakeStopping) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	if len(candidates) == 0 {
		return empty, nil
	}
	var unwoken []wakeCandidate
	for _, c := range candidates {
		if c.createdAt < wa.CreatedAt {
			continue
		}
		if !w.reaches(c.projectID) {
			continue
		}
		var woken *int64
		err := q.Get(ctx, &woken, `SELECT woken_at FROM mailbox_items WHERE user_id = ? AND item = ?`, wa.OwnerID, c.mailItem)
		if err == nil && woken != nil {
			continue
		}
		if err != nil && !store.NotFound(err) {
			return empty, err
		}
		winner := s.wake.preferred(wa.OwnerID, c.projectID, reposByProject[c.projectID])
		if winner != nil && winner != w {
			winner.signal()
			continue
		}
		unwoken = append(unwoken, c)
	}
	if len(unwoken) == 0 {
		return empty, nil
	}

	nowMs := now.UnixMilli()
	if s.isStopping() {
		return empty, nil
	}
	var claimed []wakeCandidate
	err = s.DB.Tx(ctx, func(tx *store.Q) error {
		// Serialize wake claims per owner so two sessions never wake for the same item,
		// even if claimWake later allows expired holds to be reclaimed.
		if err := tx.Lock(ctx, "users", wa.OwnerID); err != nil {
			return err
		}
		if s.isStopping() {
			return errWakeStopping
		}
		var curWokenAt int64
		if err := tx.Get(ctx, &curWokenAt, `SELECT COALESCE(last_woken_at, 0) FROM wake_sessions WHERE connection_id = ? AND session_id = ?`,
			wa.ConnectionID, w.sessionID); err != nil && !store.NotFound(err) {
			return err
		}
		if s.wake.syncPaused(w, curWokenAt) {
			return nil
		}
		for _, c := range unwoken {
			if s.isStopping() {
				return errWakeStopping
			}
			winner := s.wake.preferred(wa.OwnerID, c.projectID, reposByProject[c.projectID])
			if winner != nil && winner != w {
				winner.signal()
				continue
			}
			var woken *int64
			err := tx.Get(ctx, &woken, `SELECT woken_at FROM mailbox_items WHERE user_id = ? AND item = ?`, wa.OwnerID, c.mailItem)
			if err == nil && woken != nil {
				continue
			}
			if err != nil && !store.NotFound(err) {
				return err
			}
			// holdUntil = 0 so the hook never blocks the woken MCP session from opening the item.
			didClaim, err := claimWake(ctx, tx, wa.OwnerID, c.mailItem, w.sessionID, 0, nowMs)
			if err != nil {
				return err
			}
			if !didClaim {
				continue
			}
			if err := tx.Exec(ctx, `UPDATE mailbox_items SET woken_at = COALESCE(woken_at, ?) WHERE user_id = ? AND item = ?`,
				nowMs, wa.OwnerID, c.mailItem); err != nil {
				return err
			}
			claimed = append(claimed, c)
		}
		if len(claimed) == 0 {
			return nil
		}
		if err := tx.Exec(ctx, `UPDATE wake_sessions SET last_woken_at = ? WHERE connection_id = ? AND session_id = ?`,
			nowMs, wa.ConnectionID, w.sessionID); err != nil {
			return err
		}
		tx.AfterCommit(func() {
			s.wake.markWoken(w, nowMs)
		})
		return nil
	})
	if errors.Is(err, errWakeStopping) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	if len(claimed) == 0 {
		return empty, nil
	}
	return mergeWakeCandidates(claimed), nil
}

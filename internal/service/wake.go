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
	// WakeKeyPrefix identifies narrow hook keys accepted only by POST /api/v1/wake/poll and /api/v1/wake/wrote.
	WakeKeyPrefix = "kura_wk_"

	wakePollTimeout    = 25 * time.Second
	wakeMaxWaitSeconds = 25
	wakeMaxSessionLen  = 128
	wakeMaxRepoLen     = 300
	// wakeUnknownRepo is stored in wake_sessions.repo when a session reports a
	// non-empty remote that cannot be normalized. It has no slash, so splitWakeRepo
	// returns no path and it never matches a project repository, while staying
	// distinct from "" (no repository reported) so step (3) never treats it as
	// repository-less. The raw address is never stored because it may contain credentials.
	wakeUnknownRepo     = "unknown"
	wakeLastUsedMinStep = 60_000
	wakeMaxCallConns    = 4096

	wakeOpenWindow = 60 * time.Second
	// wakeWorkingWindow is how long a woken session counts as working when its hook does not ask again.
	// Turns of an hour happen; past this the session was closed or crashed in its turn.
	wakeWorkingWindow = 2 * time.Hour
	// wakeBusyWindow is how long an entry waits for the busy session that wrote last, before it goes to
	// another session of the project.
	wakeBusyWindow      = 10 * time.Minute
	wakeStep3Delay      = 2 * time.Minute
	wakeRetryDelay      = 10 * time.Minute
	wakeMaxTries        = 3
	wakeMaxOpenSessions = 512
)

// wakeRepoSet holds normalized repository addresses of one project.
// exact stores "host/path", anyHost stores hostless "path" (matches any host),
// and allPaths stores "path" of every entry (matches when a session host is unknown).
type wakeRepoSet struct {
	exact    map[string]bool
	anyHost  map[string]bool
	allPaths map[string]bool
}

func (rs *wakeRepoSet) add(norm string) {
	if norm == "" {
		return
	}
	host, path := splitWakeRepo(norm)
	if path == "" {
		return
	}
	if rs.allPaths == nil {
		rs.allPaths = map[string]bool{}
	}
	rs.allPaths[path] = true
	if host == "" {
		if rs.anyHost == nil {
			rs.anyHost = map[string]bool{}
		}
		rs.anyHost[path] = true
		return
	}
	if rs.exact == nil {
		rs.exact = map[string]bool{}
	}
	rs.exact[host+"/"+path] = true
}

func (rs wakeRepoSet) empty() bool {
	return len(rs.allPaths) == 0
}

func (rs wakeRepoSet) matches(sessionRepo string) bool {
	sHost, sPath := splitWakeRepo(sessionRepo)
	if sPath == "" {
		return false
	}
	if sHost == "" {
		return rs.allPaths[sPath]
	}
	return rs.exact[sHost+"/"+sPath] || rs.anyHost[sPath]
}

// wakeTarget holds the project repositories and conversation-specific sessions
// (last writer and issue holder) used to decide whether an open session can take
// a directed wake item.
type wakeTarget struct {
	repos  wakeRepoSet
	writer *wakeWriter
	holder *wakeHolder
}

// wakeSessionEligible reports whether sess may wake a directed entry for target.
// The conversation's last writer and the issue holder stay eligible in any folder,
// a project without repositories accepts any open session, and a project with
// repositories accepts only a session in one of its repositories or without one.
func wakeSessionEligible(sess wakeOpenSession, t wakeTarget) bool {
	if t.writer != nil && sess.ConnectionID == t.writer.ConnectionID && sess.SessionID == t.writer.SessionID {
		return true
	}
	if t.holder != nil && sess.ConnectionID == t.holder.writer.ConnectionID && sess.SessionID == t.holder.writer.SessionID {
		return true
	}
	if t.repos.empty() {
		return true
	}
	return sess.Repo == "" || t.repos.matches(sess.Repo)
}

func loadProjectWakeRepos(ctx context.Context, q *store.Q, projectIDs []string) (map[string]wakeRepoSet, error) {
	reposByProject := map[string]wakeRepoSet{}
	uniq := uniqueNonEmpty(projectIDs)
	if len(uniq) == 0 {
		return reposByProject, nil
	}
	addRepo := func(pid, raw string, isGitHub bool) {
		norm := normalizeWakeRepo(raw)
		if norm == "" {
			return
		}
		if isGitHub {
			if host, path := splitWakeRepo(norm); host == "" {
				norm = "github.com/" + path
			}
		}
		set := reposByProject[pid]
		set.add(norm)
		reposByProject[pid] = set
	}
	for chunk := range slices.Chunk(uniq, 500) {
		var repoRows []struct {
			ProjectID string `db:"project_id"`
			Name      string `db:"name"`
		}
		if err := q.SelectIn(ctx, &repoRows, `SELECT pr.project_id, LOWER(gr.name) AS name
			FROM project_repos pr
			JOIN git_repos gr ON gr.id = pr.repo_id
			WHERE pr.enabled AND pr.project_id IN (?)`, chunk); err != nil {
			return nil, err
		}
		for _, r := range repoRows {
			addRepo(r.ProjectID, r.Name, true)
		}
		var oldRows []struct {
			ProjectID string `db:"project_id"`
			Name      string `db:"name"`
		}
		if err := q.SelectIn(ctx, &oldRows, `SELECT pr.project_id, LOWER(grn.name) AS name
			FROM project_repos pr
			JOIN git_repo_names grn ON grn.repo_id = pr.repo_id
			WHERE pr.enabled AND pr.project_id IN (?)`, chunk); err != nil {
			return nil, err
		}
		for _, r := range oldRows {
			addRepo(r.ProjectID, r.Name, true)
		}
		var addrRows []struct {
			ProjectID string `db:"project_id"`
			Address   string `db:"address"`
		}
		if err := q.SelectIn(ctx, &addrRows, `SELECT project_id, address
			FROM project_repo_addresses
			WHERE project_id IN (?)`, chunk); err != nil {
			return nil, err
		}
		for _, r := range addrRows {
			addRepo(r.ProjectID, r.Address, false)
		}
	}
	return reposByProject, nil
}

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

// WakeWroteInput is the request body of POST /api/v1/wake/wrote.
type WakeWroteInput struct {
	SessionID  string `json:"session_id"`
	Repo       string `json:"repo,omitempty"`
	QuestionID string `json:"question_id,omitempty"`
	TaskID     string `json:"task_id,omitempty"`
	Claim      bool   `json:"claim,omitempty"`
}

// WakeItem identifies one waiting mailbox item without exposing message bodies.
type WakeItem struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Key          string `json:"key,omitempty"`
	ProjectID    string `json:"project_id,omitempty"`
	OtherProject string `json:"other_project,omitempty"`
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

func (h *wakeHub) lastCall(connectionID string) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastCallByConn[connectionID]
}

func (h *wakeHub) seqOf(connectionID, sessionID string) uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if w := h.bySession[wakeSessionKey{connectionID: connectionID, sessionID: sessionID}]; w != nil {
		return w.seq
	}
	return 0
}

func (h *wakeHub) signalSession(connectionID, sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if w := h.bySession[wakeSessionKey{connectionID: connectionID, sessionID: sessionID}]; w != nil {
		w.signal()
	}
}

func (h *wakeHub) signalAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, set := range h.byOwner {
		for w := range set {
			w.signal()
		}
	}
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

func isKnownRepoHost(host string) bool {
	return strings.ContainsRune(host, '.') || (strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]"))
}

// splitWakeRepo separates a normalized address into (host, path).
// When the host is unknown (owner/name or SSH alias without a dot), host is "".
func splitWakeRepo(norm string) (host, path string) {
	if norm == "" {
		return "", ""
	}
	first, rest, ok := strings.Cut(norm, "/")
	if !ok {
		return "", ""
	}
	if isKnownRepoHost(first) && strings.ContainsRune(rest, '/') {
		return first, rest
	}
	return "", norm
}

func cleanWakeRepoPath(raw string) string {
	s := strings.Trim(raw, "/")
	s = strings.TrimSuffix(strings.ToLower(s), ".git")
	s = strings.Trim(s, "/")
	if !strings.Contains(s, "/") {
		return ""
	}
	parts := strings.Split(s, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		if p == "." || p == ".." {
			return ""
		}
		clean = append(clean, p)
	}
	if len(clean) < 2 {
		return ""
	}
	return strings.Join(clean, "/")
}

// normalizeWakeRepo strips scheme, credentials, port, query, fragment, and trailing
// .git while keeping a known host (one containing a dot, or a bracketed IPv6 host)
// and the full path so credentials never enter storage or logs and different hosts
// or nested groups do not collide.
func normalizeWakeRepo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > wakeMaxRepoLen {
		return ""
	}
	var host, pathPart string
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			// Fall back to stripping credentials before '@' in the authority segment.
			scheme, rest, _ := strings.Cut(s, "://")
			if strings.EqualFold(scheme, "file") {
				return ""
			}
			if qIdx := strings.IndexAny(rest, "?#"); qIdx >= 0 {
				rest = rest[:qIdx]
			}
			authority, p, hasSlash := strings.Cut(rest, "/")
			if !hasSlash {
				return ""
			}
			if at := strings.LastIndexByte(authority, '@'); at >= 0 {
				authority = authority[at+1:]
			}
			if strings.HasPrefix(authority, "[") {
				if end := strings.IndexByte(authority, ']'); end >= 0 {
					host = authority[:end+1]
				}
			} else if h, _, ok := strings.Cut(authority, ":"); ok {
				host = h
			} else {
				host = authority
			}
			pathPart = p
		} else {
			if strings.EqualFold(u.Scheme, "file") {
				return ""
			}
			u.User = nil
			u.RawQuery = ""
			u.Fragment = ""
			h := u.Hostname()
			if h == "" {
				return ""
			}
			if strings.ContainsRune(h, ':') {
				host = "[" + h + "]"
			} else {
				host = h
			}
			pathPart = u.Path
		}
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		path := cleanWakeRepoPath(pathPart)
		if path == "" {
			return ""
		}
		if isKnownRepoHost(host) {
			return host + "/" + path
		}
		return path
	}

	// SCP-like SSH syntax (git@host:owner/repo.git) or host/path or owner/repo.
	if qIdx := strings.IndexAny(s, "?#"); qIdx >= 0 {
		s = s[:qIdx]
	}
	if at := strings.LastIndexByte(s, '@'); at >= 0 {
		s = s[at+1:]
	}
	if colon := strings.IndexByte(s, ':'); colon >= 0 {
		slash := strings.IndexByte(s, '/')
		if slash < 0 || colon < slash {
			host = strings.TrimSuffix(strings.ToLower(s[:colon]), ".")
			pathPart = s[colon+1:]
			path := cleanWakeRepoPath(pathPart)
			if path == "" {
				return ""
			}
			if isKnownRepoHost(host) {
				return host + "/" + path
			}
			return path
		}
	}
	path := cleanWakeRepoPath(s)
	if path == "" {
		return ""
	}
	first, rest, _ := strings.Cut(path, "/")
	if isKnownRepoHost(first) && strings.ContainsRune(rest, '/') {
		return strings.TrimSuffix(first, ".") + "/" + rest
	}
	return path
}

func (s *Service) recordWakeSession(ctx context.Context, wa WakeActor, sessionID, repo string, active bool, nowMs int64) (lastActiveAt, lastWokenAt int64, err error) {
	q := s.DB.Q()
	// Update wake_keys.last_used_at sparsely to avoid unnecessary writes on quiet polls.
	if err := q.Exec(ctx, `UPDATE wake_keys SET last_used_at = ? WHERE id = ? AND (last_used_at IS NULL OR last_used_at <= ?)`,
		nowMs, wa.WakeKeyID, nowMs-wakeLastUsedMinStep); err != nil {
		return 0, 0, err
	}
	if active {
		err := q.Get(ctx, &lastWokenAt, `INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (connection_id, session_id) DO UPDATE SET
				repo = excluded.repo,
				last_active_at = excluded.last_active_at,
				last_polled_at = excluded.last_polled_at,
				working_since = NULL
			RETURNING COALESCE(last_woken_at, 0)`,
			wa.ConnectionID, sessionID, repo, nowMs, nowMs)
		if err != nil {
			return 0, 0, err
		}
		return nowMs, lastWokenAt, nil
	}
	var row struct {
		LastActiveAt int64 `db:"last_active_at"`
		LastWokenAt  int64 `db:"last_woken_at"`
	}
	err = q.Get(ctx, &row, `INSERT INTO wake_sessions (connection_id, session_id, repo, last_active_at, last_polled_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (connection_id, session_id) DO UPDATE SET
			repo = excluded.repo,
			last_polled_at = excluded.last_polled_at,
				working_since = NULL
		RETURNING last_active_at, COALESCE(last_woken_at, 0) AS last_woken_at`,
		wa.ConnectionID, sessionID, repo, nowMs, nowMs)
	if err != nil {
		return 0, 0, err
	}
	return row.LastActiveAt, row.LastWokenAt, nil
}

// recordWakeWriter remembers which connection wrote last on its owner's side of a
// question or issue conversation so POST /api/v1/wake/wrote only binds that connection's session.
// Only connections with a wake key count, because no other one has a session to wake.
func (s *Service) recordWakeWriter(ctx context.Context, q *store.Q, a Actor, questionID, issueID string) error {
	if a.KeyID == "" || a.JobID != "" || a.Via == "web" || a.UserID == "" {
		return nil
	}
	if (questionID == "") == (issueID == "") {
		return nil
	}
	ownerID, err := userHumanOwner(ctx, q, firstNonEmpty(a.AgentID, a.UserID))
	if err != nil || ownerID == "" {
		return err
	}
	nowMs := s.clock().UnixMilli()
	if questionID != "" {
		return q.Exec(ctx, `INSERT INTO wake_conversation_sessions (owner_id, question_id, connection_id, session_id, updated_at)
			SELECT ?, ?, w.connection_id, '', ? FROM wake_keys w WHERE w.connection_id = ?
			ON CONFLICT (owner_id, question_id) WHERE question_id IS NOT NULL DO UPDATE SET
				connection_id = excluded.connection_id,
				session_id = CASE WHEN wake_conversation_sessions.connection_id = excluded.connection_id THEN wake_conversation_sessions.session_id ELSE '' END,
				updated_at = excluded.updated_at`,
			ownerID, questionID, nowMs, a.KeyID)
	}
	return q.Exec(ctx, `INSERT INTO wake_conversation_sessions (owner_id, issue_id, connection_id, session_id, updated_at)
		SELECT ?, ?, w.connection_id, '', ? FROM wake_keys w WHERE w.connection_id = ?
		ON CONFLICT (owner_id, issue_id) WHERE issue_id IS NOT NULL DO UPDATE SET
			connection_id = excluded.connection_id,
			session_id = CASE WHEN wake_conversation_sessions.connection_id = excluded.connection_id THEN wake_conversation_sessions.session_id ELSE '' END,
			updated_at = excluded.updated_at`,
		ownerID, issueID, nowMs, a.KeyID)
}

// NoteWakeWrote binds session_id to a question or issue conversation only when the
// wake key's own connection wrote last on its owner's side of that conversation.
func (s *Service) NoteWakeWrote(ctx context.Context, wa WakeActor, in WakeWroteInput) error {
	sessionID, err := line("session_id", in.SessionID, 1, wakeMaxSessionLen)
	if err != nil || strings.ContainsAny(sessionID, " \t\r\n") {
		return invalid("session_id is required")
	}
	// Apply the same length bound as poll; repo is not written to wake_sessions here
	// so reporting a write never marks a non-polling session as open.
	_ = normalizeWakeRepo(in.Repo)
	qID := strings.TrimSpace(in.QuestionID)
	taskRef := strings.TrimSpace(in.TaskID)
	if (qID == "") == (taskRef == "") {
		return invalid("Give question_id or task_id, not both")
	}
	if len(qID) > wakeMaxSessionLen || len(taskRef) > wakeMaxSessionLen {
		return invalid("ID is too long")
	}
	if in.Claim && qID != "" {
		return invalid("claim requires task_id, not question_id")
	}
	wa, err = s.wakeKeyActorByID(ctx, wa.WakeKeyID, wa.ReadActor.IP)
	if err != nil {
		return err
	}
	nowMs := s.clock().UnixMilli()
	q := s.DB.Q()
	if err := q.Exec(ctx, `UPDATE wake_keys SET last_used_at = ? WHERE id = ? AND (last_used_at IS NULL OR last_used_at <= ?)`,
		nowMs, wa.WakeKeyID, nowMs-wakeLastUsedMinStep); err != nil {
		return err
	}
	if in.Claim {
		is, _, err := s.issue(ctx, q, wa.ReadActor, taskRef, canRead)
		if err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `INSERT INTO wake_issue_holders (issue_id, owner_id, connection_id, session_id, updated_at)
			SELECT i.id, ?, ?, ?, ? FROM issues i
			WHERE i.id = ? AND i.claimed_key_id = ? AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL
			ON CONFLICT (issue_id) DO UPDATE SET
				owner_id = excluded.owner_id,
				connection_id = excluded.connection_id,
				session_id = excluded.session_id,
				updated_at = excluded.updated_at`,
			wa.OwnerID, wa.ConnectionID, sessionID, nowMs, is.ID, wa.ConnectionID)
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return nil
	}
	if qID != "" {
		if _, err := s.Question(ctx, wa.ReadActor, qID); err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `UPDATE wake_conversation_sessions SET session_id = ?, updated_at = ?
			WHERE owner_id = ? AND question_id = ? AND connection_id = ?`,
			sessionID, nowMs, wa.OwnerID, qID, wa.ConnectionID)
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return nil
	}
	is, _, err := s.issue(ctx, q, wa.ReadActor, taskRef, canRead)
	if err != nil {
		return err
	}
	n, err := q.ExecN(ctx, `UPDATE wake_conversation_sessions SET session_id = ?, updated_at = ?
		WHERE owner_id = ? AND issue_id = ? AND connection_id = ?`,
		sessionID, nowMs, wa.OwnerID, is.ID, wa.ConnectionID)
	if err != nil {
		return err
	}
	if n == 0 {
		return errNotFound
	}
	return nil
}

func wakeTriedKey(connID, sessionID string) string {
	return connID + "\n" + sessionID
}

// MarkConversationOpened best-effort marks waiting Rule A entries of a question or
// issue conversation opened for the caller's owner (including unwoken entries).
func (s *Service) MarkConversationOpened(ctx context.Context, a Actor, questionID, issueID string) {
	if err := s.markConversationOpened(withoutSubject(ctx), s.DB.Q(), a, questionID, issueID, ""); err != nil {
		s.Log.WarnContext(ctx, "conversation wake open could not be written", "err", err)
	}
}

func (s *Service) markConversationOpened(ctx context.Context, q *store.Q, a Actor, questionID, issueID, qItem string) error {
	if a.KeyID == "" || a.JobID != "" || a.Via == "web" || a.Via == "wake" || a.UserID == "" {
		return nil
	}
	if questionID == "" && issueID == "" {
		return nil
	}
	ownerID, err := userHumanOwner(ctx, q, firstNonEmpty(a.AgentID, a.UserID))
	if err != nil || ownerID == "" {
		return err
	}
	nowMs := s.clock().UnixMilli()
	if qItem != "" {
		if err := q.Exec(ctx, `INSERT INTO mailbox_items (user_id, item, session, held_until, woken_at, opened_at)
			VALUES (?, ?, '', NULL, NULL, ?)
			ON CONFLICT (user_id, item) DO UPDATE SET opened_at = excluded.opened_at`,
			ownerID, qItem, nowMs); err != nil {
			return err
		}
	}
	if questionID != "" {
		if err := q.Exec(ctx, `INSERT INTO mailbox_items (user_id, item, session, held_until, woken_at, opened_at)
			SELECT ?, 'n:' || n.id, '', NULL, NULL, ?
			FROM notifications n
			JOIN events e ON e.id = n.event_id
			WHERE n.read_at IS NULL
				AND n.user_id IN (
					SELECT id FROM users WHERE id = ? OR owner_id = ? OR program_of IN (SELECT id FROM users WHERE owner_id = ?)
				)
				AND e.new_value = ?
				AND e.kind IN ('question.answered','question.corrected','question.plan_decided','question.asked_back','question.noted','question.closed')
			ON CONFLICT (user_id, item) DO UPDATE SET opened_at = CASE
				WHEN mailbox_items.opened_at IS NULL
					OR (mailbox_items.woken_at IS NOT NULL AND mailbox_items.opened_at < mailbox_items.woken_at)
				THEN excluded.opened_at
				ELSE mailbox_items.opened_at
			END`,
			ownerID, nowMs, ownerID, ownerID, ownerID, questionID); err != nil {
			return err
		}
	}
	if issueID != "" {
		if err := q.Exec(ctx, `INSERT INTO mailbox_items (user_id, item, session, held_until, woken_at, opened_at)
			SELECT ?, 'n:' || n.id, '', NULL, NULL, ?
			FROM notifications n
			JOIN events e ON e.id = n.event_id
			WHERE n.read_at IS NULL
				AND n.user_id IN (
					SELECT id FROM users WHERE id = ? OR owner_id = ? OR program_of IN (SELECT id FROM users WHERE owner_id = ?)
				)
				AND e.issue_id = ?
				AND e.kind IN ('question.answered','question.corrected','question.plan_decided','question.asked_back','question.noted','question.closed','agent.messaged','mentioned')
			ON CONFLICT (user_id, item) DO UPDATE SET opened_at = CASE
				WHEN mailbox_items.opened_at IS NULL
					OR (mailbox_items.woken_at IS NOT NULL AND mailbox_items.opened_at < mailbox_items.woken_at)
				THEN excluded.opened_at
				ELSE mailbox_items.opened_at
			END`,
			ownerID, nowMs, ownerID, ownerID, ownerID, issueID); err != nil {
			return err
		}
	}
	return nil
}

const (
	// ReachListening means the connection has an open wake session (polled within 60 seconds, or busy).
	ReachListening = "listening"
	// ReachAsleep means the connection has a wake key, but no open wake session right now.
	ReachAsleep = "asleep"
	// ReachNoHook means the connection has no wake key.
	ReachNoHook = "no_hook"
)

// ProgramReach summarizes how one program of an agent can be reached across valid connections.
type ProgramReach struct {
	Program    string `json:"program,omitempty"`
	Name       string `json:"name,omitempty"`
	LastUsedAt *int64 `json:"last_used_at,omitempty"`
	Reach      string `json:"reach" enum:"listening,asleep,no_hook"`
}

type wakeOpenSession struct {
	ConnectionID  string `db:"connection_id"`
	UserID        string `db:"user_id"`
	SessionID     string `db:"session_id"`
	Repo          string `db:"repo"`
	LastActiveAt  int64  `db:"last_active_at"`
	LastWokenAt   int64  `db:"last_woken_at"`
	LastPolledAt  int64  `db:"last_polled_at"`
	WorkingSince  int64  `db:"working_since"`
	WakeCreatedAt int64  `db:"wake_created_at"`
	Limited       bool   `db:"limited"`
	Projects      []string
	Paused        bool
	Busy          bool
}

func (s wakeOpenSession) reaches(projectID string) bool {
	return projectID == "" || !s.Limited || slices.Contains(s.Projects, projectID)
}

func (s *Service) wakeSessionBetter(a, b wakeOpenSession) bool {
	if a.LastActiveAt != b.LastActiveAt {
		return a.LastActiveAt > b.LastActiveAt
	}
	seqA := s.wake.seqOf(a.ConnectionID, a.SessionID)
	seqB := s.wake.seqOf(b.ConnectionID, b.SessionID)
	if seqA != seqB {
		return seqA > seqB
	}
	if a.ConnectionID != b.ConnectionID {
		return a.ConnectionID < b.ConnectionID
	}
	return a.SessionID < b.SessionID
}

// loadOpenWakeSessions reads ownerID's sessions that polled within the last 60 seconds
// or still work since they were woken (busy) across restarts and side-by-side servers.
func (s *Service) loadOpenWakeSessions(ctx context.Context, q *store.Q, ownerID string, nowMs int64) ([]wakeOpenSession, error) {
	return s.loadOpenWakeSessionsIn(ctx, q, `k.user_id IN (
				SELECT id FROM users WHERE id = ? OR owner_id = ? OR program_of IN (SELECT id FROM users WHERE owner_id = ?)
			)`, []any{ownerID, ownerID, ownerID}, nowMs, wakeMaxOpenSessions, true)
}

// loadOpenWakeSessionsIn holds the single rule for an open wake session (polled within 60 seconds
// or still working since it was woken, on a valid connection with read scope).
func (s *Service) loadOpenWakeSessionsIn(ctx context.Context, q *store.Q, where string, whereArgs []any, nowMs int64, limit int, includeProjects bool) ([]wakeOpenSession, error) {
	cutoff := nowMs - wakeOpenWindow.Milliseconds()
	busyCutoff := nowMs - wakeWorkingWindow.Milliseconds()
	query := `SELECT ws.connection_id, k.user_id, ws.session_id, ws.repo, ws.last_active_at,
			COALESCE(ws.last_woken_at, 0) AS last_woken_at,
			COALESCE(ws.last_polled_at, ws.last_active_at) AS last_polled_at,
			COALESCE(ws.working_since, 0) AS working_since,
			wk.created_at AS wake_created_at,
			k.limited
		FROM wake_sessions ws
		JOIN wake_keys wk ON wk.connection_id = ws.connection_id
		JOIN api_keys k ON k.id = ws.connection_id
		JOIN users u ON u.id = k.user_id
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users o ON o.id = COALESCE(u.owner_id, m.owner_id)
		WHERE ` + where + `
			AND k.revoked_at IS NULL AND NOT k.hidden
			AND (k.expires_at IS NULL OR k.expires_at > ?)
			AND u.disabled_at IS NULL AND o.disabled_at IS NULL
			AND (',' || k.scopes || ',') LIKE '%,read,%'
			AND (COALESCE(ws.last_polled_at, ws.last_active_at) >= ?
				OR ws.working_since > ?)
		ORDER BY ws.last_active_at DESC, ws.session_id ASC`
	args := make([]any, 0, len(whereArgs)+4)
	args = append(args, whereArgs...)
	args = append(args, nowMs, cutoff, busyCutoff)
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	var rows []wakeOpenSession
	if err := q.Select(ctx, &rows, query, args...); err != nil {
		return nil, err
	}
	var limitedIDs []string
	open := rows[:0]
	for _, r := range rows {
		r.Paused = r.LastWokenAt > 0 && s.wake.lastCall(r.ConnectionID) <= r.LastWokenAt
		// The hook polls again only when the turn that it started has ended.
		r.Busy = r.WorkingSince > busyCutoff
		if r.LastPolledAt < cutoff && !r.Busy {
			continue
		}
		if includeProjects && r.Limited {
			limitedIDs = append(limitedIDs, r.ConnectionID)
		}
		open = append(open, r)
	}
	rows = open
	if includeProjects && len(limitedIDs) > 0 {
		var projRows []struct {
			APIKeyID  string `db:"api_key_id"`
			ProjectID string `db:"project_id"`
		}
		if err := q.SelectIn(ctx, &projRows, `SELECT api_key_id, project_id FROM api_key_projects WHERE api_key_id IN (?)`, uniqueNonEmpty(limitedIDs)); err != nil {
			return nil, err
		}
		byKey := map[string][]string{}
		for _, pr := range projRows {
			byKey[pr.APIKeyID] = append(byKey[pr.APIKeyID], pr.ProjectID)
		}
		for i := range rows {
			if rows[i].Limited {
				rows[i].Projects = byKey[rows[i].ConnectionID]
			}
		}
	}
	return rows, nil
}

// clientProgram derives the canonical program ID (without version) and display name from a
// connection's last_used_client. It falls back to userProgram only when allowFallback is true.
func clientProgram(lastUsedClient string, userProgram *string, allowFallback bool) (id, name string) {
	if said := strings.TrimSpace(lastUsedClient); said != "" {
		rec := recordedClient(said, Client{})
		if rec.Name != "" {
			id, _ = rec.program()
			return id, shownClient(said)
		}
		// HTTP libraries (curl, python, etc.) do not identify the agent's program.
		if allowFallback {
			if p := strings.ToLower(strings.TrimSpace(deref(userProgram))); p != "" {
				if label := knownProgramLabel(p); label != "" {
					return p, label
				}
			}
		}
		return "", shownClient(said)
	}
	if allowFallback {
		if p := strings.ToLower(strings.TrimSpace(deref(userProgram))); p != "" {
			if label := knownProgramLabel(p); label != "" {
				return p, label
			}
			return p, p
		}
	}
	return "", ""
}

type connReachEntry struct {
	id         string
	program    string
	name       string
	lastUsedAt *int64
	createdAt  int64
	reach      string
}

func betterConnReach(a, b connReachEntry) bool {
	if (a.reach == ReachListening) != (b.reach == ReachListening) {
		return a.reach == ReachListening
	}
	if (a.lastUsedAt != nil) != (b.lastUsedAt != nil) {
		return a.lastUsedAt != nil
	}
	if a.lastUsedAt != nil && b.lastUsedAt != nil && *a.lastUsedAt != *b.lastUsedAt {
		return *a.lastUsedAt > *b.lastUsedAt
	}
	if a.createdAt != b.createdAt {
		return a.createdAt > b.createdAt
	}
	return a.id > b.id
}

type reachKeyRow struct {
	ID             string  `db:"id"`
	UserID         string  `db:"user_id"`
	Limited        bool    `db:"limited"`
	LastUsedAt     *int64  `db:"last_used_at"`
	LastUsedClient string  `db:"last_used_client"`
	CreatedAt      int64   `db:"created_at"`
	UserProgram    *string `db:"user_program"`
}

type connectionReachData struct {
	keysByUser    map[string][]reachKeyRow
	hasWakeKey    map[string]bool
	openByConn    map[string][]wakeOpenSession
	namedPrograms map[string]map[string]bool
	knownPrograms map[string]map[string]bool
}

// loadConnectionReachData loads valid connections, wake keys, open sessions, and program
// hints for userIDs in batches so callers can evaluate per-conversation eligibility in memory.
func (s *Service) loadConnectionReachData(ctx context.Context, q *store.Q, userIDs []string, workspaceID, projectID string, nowMs int64) (*connectionReachData, error) {
	data := &connectionReachData{
		keysByUser:    map[string][]reachKeyRow{},
		hasWakeKey:    map[string]bool{},
		openByConn:    map[string][]wakeOpenSession{},
		namedPrograms: map[string]map[string]bool{},
		knownPrograms: map[string]map[string]bool{},
	}
	uniqUsers := uniqueNonEmpty(userIDs)
	if len(uniqUsers) == 0 {
		return data, nil
	}
	var keys []reachKeyRow
	for chunk := range slices.Chunk(uniqUsers, 500) {
		var f filter
		f.in("k.user_id", chunk)
		args := append(slices.Clone(f.args), nowMs)
		var part []reachKeyRow
		if err := q.Select(ctx, &part, `SELECT k.id, k.user_id, k.limited, k.last_used_at, k.last_used_client, k.created_at, u.program AS user_program
			FROM api_keys k
			JOIN users u ON u.id = k.user_id
			LEFT JOIN users m ON m.id = u.program_of
			LEFT JOIN users o ON o.id = COALESCE(u.owner_id, m.owner_id)
			WHERE `+f.String()+`
				AND k.revoked_at IS NULL AND NOT k.hidden
				AND (k.expires_at IS NULL OR k.expires_at > ?)
				AND u.disabled_at IS NULL AND o.disabled_at IS NULL
			ORDER BY k.created_at DESC, k.id DESC`, args...); err != nil {
			return nil, err
		}
		keys = append(keys, part...)
	}
	if len(keys) == 0 {
		return data, nil
	}
	checkScope := workspaceID != "" || projectID != ""
	var limitedIDs []string
	if checkScope {
		for _, k := range keys {
			if k.Limited {
				limitedIDs = append(limitedIDs, k.ID)
			}
		}
	}
	reachableLimited := map[string]bool{}
	if len(limitedIDs) > 0 {
		for chunk := range slices.Chunk(uniqueNonEmpty(limitedIDs), 500) {
			var rows []struct {
				APIKeyID    string `db:"api_key_id"`
				ProjectID   string `db:"project_id"`
				WorkspaceID string `db:"workspace_id"`
			}
			if err := q.SelectIn(ctx, &rows, `SELECT akp.api_key_id, akp.project_id, p.workspace_id
				FROM api_key_projects akp
				JOIN projects p ON p.id = akp.project_id
				WHERE akp.api_key_id IN (?)`, chunk); err != nil {
				return nil, err
			}
			for _, r := range rows {
				if projectID != "" {
					if r.ProjectID == projectID {
						reachableLimited[r.APIKeyID] = true
					}
				} else if r.WorkspaceID == workspaceID {
					reachableLimited[r.APIKeyID] = true
				}
			}
		}
	}
	kept := keys[:0]
	connIDs := make([]string, 0, len(keys))
	for _, k := range keys {
		if checkScope && k.Limited && !reachableLimited[k.ID] {
			continue
		}
		kept = append(kept, k)
		connIDs = append(connIDs, k.ID)
		data.keysByUser[k.UserID] = append(data.keysByUser[k.UserID], k)
	}
	if len(kept) == 0 {
		return data, nil
	}
	var wakeConnIDs []string
	for chunk := range slices.Chunk(uniqueNonEmpty(connIDs), 500) {
		var found []string
		if err := q.SelectIn(ctx, &found, `SELECT connection_id FROM wake_keys WHERE connection_id IN (?)`, chunk); err != nil {
			return nil, err
		}
		for _, id := range found {
			if !data.hasWakeKey[id] {
				data.hasWakeKey[id] = true
				wakeConnIDs = append(wakeConnIDs, id)
			}
		}
	}
	for chunk := range slices.Chunk(wakeConnIDs, 500) {
		var f filter
		f.in("k.id", chunk)
		open, err := s.loadOpenWakeSessionsIn(ctx, q, f.String(), f.args, nowMs, 0, false)
		if err != nil {
			return nil, err
		}
		for _, sess := range open {
			data.openByConn[sess.ConnectionID] = append(data.openByConn[sess.ConnectionID], sess)
		}
	}
	addProgram := func(m map[string]map[string]bool, userID, prog string) {
		if prog == "" {
			return
		}
		if m[userID] == nil {
			m[userID] = map[string]bool{}
		}
		m[userID][prog] = true
	}
	var fallbackUsers []string
	for _, k := range kept {
		said := strings.TrimSpace(k.LastUsedClient)
		if said != "" {
			if rec := recordedClient(said, Client{}); rec.Name != "" {
				progID, _ := rec.program()
				addProgram(data.namedPrograms, k.UserID, progID)
				addProgram(data.knownPrograms, k.UserID, progID)
				continue
			}
		}
		if userProg := strings.ToLower(strings.TrimSpace(deref(k.UserProgram))); userProg != "" {
			addProgram(data.knownPrograms, k.UserID, userProg)
			fallbackUsers = append(fallbackUsers, k.UserID)
		}
	}
	if len(fallbackUsers) > 0 {
		for chunk := range slices.Chunk(uniqueNonEmpty(fallbackUsers), 500) {
			var rows []struct {
				AgentID string `db:"agent_id"`
				Program string `db:"program"`
			}
			if err := q.SelectIn(ctx, &rows, `SELECT agent_id, program FROM agent_programs WHERE agent_id IN (?)`, chunk); err != nil {
				return nil, err
			}
			for _, r := range rows {
				addProgram(data.knownPrograms, r.AgentID, strings.ToLower(strings.TrimSpace(r.Program)))
			}
		}
	}
	return data, nil
}

func (d *connectionReachData) forUsers(userIDs []string, wt *wakeTarget) map[string][]ProgramReach {
	out := map[string][]ProgramReach{}
	if d == nil {
		return out
	}
	type progKey struct{ userID, key string }
	type grouped struct {
		best    connReachEntry
		lastUse *int64
	}
	byGroup := map[progKey]grouped{}
	keysByUser := map[string][]string{}
	for _, userID := range uniqueNonEmpty(userIDs) {
		for _, k := range d.keysByUser[userID] {
			userProg := strings.ToLower(strings.TrimSpace(deref(k.UserProgram)))
			// Never let an HTTP-library or unnamed connection override a connection that named its
			// program, or take the account's program when the account has more than one program.
			allowFallback := userProg != "" && len(d.knownPrograms[k.UserID]) <= 1 && !d.namedPrograms[k.UserID][userProg]
			progID, name := clientProgram(k.LastUsedClient, k.UserProgram, allowFallback)
			key := progID
			if key == "" {
				key = strings.ToLower(name)
			}
			isListening := false
			for _, sess := range d.openByConn[k.ID] {
				if wt == nil || wakeSessionEligible(sess, *wt) {
					isListening = true
					break
				}
			}
			reach := ReachNoHook
			if isListening {
				reach = ReachListening
			} else if d.hasWakeKey[k.ID] {
				reach = ReachAsleep
			}
			entry := connReachEntry{
				id:         k.ID,
				program:    progID,
				name:       name,
				lastUsedAt: k.LastUsedAt,
				createdAt:  k.CreatedAt,
				reach:      reach,
			}
			pk := progKey{userID: k.UserID, key: key}
			cur, exists := byGroup[pk]
			if !exists {
				cur = grouped{best: entry, lastUse: k.LastUsedAt}
				keysByUser[k.UserID] = append(keysByUser[k.UserID], key)
			} else {
				if betterConnReach(entry, cur.best) {
					cur.best = entry
				}
				if k.LastUsedAt != nil && (cur.lastUse == nil || *k.LastUsedAt > *cur.lastUse) {
					cur.lastUse = k.LastUsedAt
				}
			}
			byGroup[pk] = cur
		}
	}
	for userID, gKeys := range keysByUser {
		items := make([]ProgramReach, 0, len(gKeys))
		for _, gk := range gKeys {
			g := byGroup[progKey{userID: userID, key: gk}]
			items = append(items, ProgramReach{
				Program:    g.best.program,
				Name:       g.best.name,
				LastUsedAt: g.lastUse,
				Reach:      g.best.reach,
			})
		}
		slices.SortFunc(items, func(a, b ProgramReach) int {
			if (a.LastUsedAt != nil) != (b.LastUsedAt != nil) {
				if a.LastUsedAt != nil {
					return -1
				}
				return 1
			}
			if a.LastUsedAt != nil && b.LastUsedAt != nil && *a.LastUsedAt != *b.LastUsedAt {
				if *a.LastUsedAt > *b.LastUsedAt {
					return -1
				}
				return 1
			}
			if ap, bp := strings.ToLower(a.Program), strings.ToLower(b.Program); ap != bp {
				return strings.Compare(ap, bp)
			}
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
		out[userID] = items
	}
	return out
}

// connectionReach decides how each valid connection of userIDs can be reached ("listening",
// "asleep", or "no_hook"), grouped per user and program (without version). When workspaceID or
// projectID is set, limited keys count only when they can reach that scope. When projectID is set,
// open sessions are checked with wakeSessionEligible for that project's repositories and wt; when
// wt is nil, the project's repositories are loaded automatically.
func (s *Service) connectionReach(ctx context.Context, q *store.Q, userIDs []string, workspaceID, projectID string, wt *wakeTarget, nowMs int64) (map[string][]ProgramReach, error) {
	if projectID != "" && wt == nil {
		reposByProject, err := loadProjectWakeRepos(ctx, q, []string{projectID})
		if err != nil {
			return nil, err
		}
		t := wakeTarget{repos: reposByProject[projectID]}
		wt = &t
	}
	data, err := s.loadConnectionReachData(ctx, q, userIDs, workspaceID, projectID, nowMs)
	if err != nil {
		return nil, err
	}
	return data.forUsers(userIDs, wt), nil
}

func (s *Service) loadIssueWakeTarget(ctx context.Context, q *store.Q, userID, projectID, issueID string) (wakeTarget, error) {
	reposByProject, err := loadProjectWakeRepos(ctx, q, []string{projectID})
	if err != nil {
		return wakeTarget{}, err
	}
	wt := wakeTarget{repos: reposByProject[projectID]}
	ownerID, err := userHumanOwner(ctx, q, userID)
	if err != nil || ownerID == "" || issueID == "" {
		return wt, err
	}
	_, byIssue, err := loadWakeWritersForOwners(ctx, q, []string{ownerID}, nil, []string{issueID})
	if err != nil {
		return wt, err
	}
	if wr, ok := byIssue[ownerConvKey{ownerID, issueID}]; ok {
		wt.writer = &wr
	}
	holders, err := loadWakeHoldersForOwners(ctx, q, []string{ownerID}, []string{issueID})
	if err != nil {
		return wt, err
	}
	if hr, ok := holders[ownerConvKey{ownerID, issueID}]; ok {
		wt.holder = &hr
	}
	return wt, nil
}

type mailboxItemState struct {
	Item          string `db:"item"`
	HeldUntil     *int64 `db:"held_until"`
	WokenAt       *int64 `db:"woken_at"`
	Tries         int    `db:"tries"`
	LastTriedAt   *int64 `db:"last_tried_at"`
	TriedSessions string `db:"tried_sessions"`
	OpenedAt      *int64 `db:"opened_at"`
}

func (ms mailboxItemState) openedFor(createdAt int64) bool {
	if ms.OpenedAt == nil {
		return false
	}
	if ms.WokenAt != nil {
		return *ms.OpenedAt >= *ms.WokenAt
	}
	return *ms.OpenedAt >= createdAt
}

func (ms mailboxItemState) retryBase() int64 {
	if ms.LastTriedAt != nil {
		return *ms.LastTriedAt
	}
	if ms.WokenAt != nil {
		return *ms.WokenAt
	}
	return 0
}

func loadMailboxStates(ctx context.Context, q *store.Q, userID string, items []string) (map[string]mailboxItemState, error) {
	out := make(map[string]mailboxItemState, len(items))
	uniq := uniqueNonEmpty(items)
	if userID == "" || len(uniq) == 0 {
		return out, nil
	}
	for chunk := range slices.Chunk(uniq, 500) {
		var rows []mailboxItemState
		if err := q.SelectIn(ctx, &rows, `SELECT item, held_until, woken_at, tries, last_tried_at, tried_sessions, opened_at
			FROM mailbox_items WHERE user_id = ? AND item IN (?)`, userID, chunk); err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.Item] = r
		}
	}
	return out, nil
}

type wakeWriter struct {
	ConnectionID string
	SessionID    string
}

type wakeHolder struct {
	writer     wakeWriter
	mainUserID string
}

type ownerConvKey struct{ ownerID, convID string }

func loadWakeWritersForOwners(ctx context.Context, q *store.Q, ownerIDs, qIDs, iIDs []string) (byQ, byIssue map[ownerConvKey]wakeWriter, err error) {
	byQ = map[ownerConvKey]wakeWriter{}
	byIssue = map[ownerConvKey]wakeWriter{}
	uniqOwners := uniqueNonEmpty(ownerIDs)
	if len(uniqOwners) == 0 {
		return byQ, byIssue, nil
	}
	uniqQIDs := uniqueNonEmpty(qIDs)
	if len(uniqQIDs) > 0 {
		for ownerChunk := range slices.Chunk(uniqOwners, 250) {
			for qChunk := range slices.Chunk(uniqQIDs, 250) {
				var f filter
				f.in("owner_id", ownerChunk)
				f.in("question_id", qChunk)
				f.add("session_id <> ''")
				var rows []struct {
					OwnerID      string `db:"owner_id"`
					QuestionID   string `db:"question_id"`
					ConnectionID string `db:"connection_id"`
					SessionID    string `db:"session_id"`
				}
				if err := q.Select(ctx, &rows, `SELECT owner_id, question_id, connection_id, session_id
					FROM wake_conversation_sessions WHERE `+f.String(), f.args...); err != nil {
					return nil, nil, err
				}
				for _, r := range rows {
					byQ[ownerConvKey{r.OwnerID, r.QuestionID}] = wakeWriter{ConnectionID: r.ConnectionID, SessionID: r.SessionID}
				}
			}
		}
	}
	uniqIIDs := uniqueNonEmpty(iIDs)
	if len(uniqIIDs) > 0 {
		for ownerChunk := range slices.Chunk(uniqOwners, 250) {
			for iChunk := range slices.Chunk(uniqIIDs, 250) {
				var f filter
				f.in("owner_id", ownerChunk)
				f.in("issue_id", iChunk)
				f.add("session_id <> ''")
				var rows []struct {
					OwnerID      string `db:"owner_id"`
					IssueID      string `db:"issue_id"`
					ConnectionID string `db:"connection_id"`
					SessionID    string `db:"session_id"`
				}
				if err := q.Select(ctx, &rows, `SELECT owner_id, issue_id, connection_id, session_id
					FROM wake_conversation_sessions WHERE `+f.String(), f.args...); err != nil {
					return nil, nil, err
				}
				for _, r := range rows {
					byIssue[ownerConvKey{r.OwnerID, r.IssueID}] = wakeWriter{ConnectionID: r.ConnectionID, SessionID: r.SessionID}
				}
			}
		}
	}
	return byQ, byIssue, nil
}

func loadWakeWriters(ctx context.Context, q *store.Q, ownerID string, cands []wakeCandidate) (byQ, byIssue map[string]wakeWriter, err error) {
	var qIDs, iIDs []string
	for _, c := range cands {
		if !c.directed || c.convID == "" {
			continue
		}
		if c.convKind == "question" {
			qIDs = append(qIDs, c.convID)
		} else if c.convKind == "issue" {
			iIDs = append(iIDs, c.convID)
		}
	}
	rawQ, rawIssue, err := loadWakeWritersForOwners(ctx, q, []string{ownerID}, qIDs, iIDs)
	if err != nil {
		return nil, nil, err
	}
	byQ = make(map[string]wakeWriter, len(rawQ))
	for k, v := range rawQ {
		byQ[k.convID] = v
	}
	byIssue = make(map[string]wakeWriter, len(rawIssue))
	for k, v := range rawIssue {
		byIssue[k.convID] = v
	}
	return byQ, byIssue, nil
}

func loadWakeHoldersForOwners(ctx context.Context, q *store.Q, ownerIDs, issueIDs []string) (map[ownerConvKey]wakeHolder, error) {
	out := map[ownerConvKey]wakeHolder{}
	uniqOwners := uniqueNonEmpty(ownerIDs)
	uniqIssues := uniqueNonEmpty(issueIDs)
	if len(uniqOwners) == 0 || len(uniqIssues) == 0 {
		return out, nil
	}
	for ownerChunk := range slices.Chunk(uniqOwners, 250) {
		for iChunk := range slices.Chunk(uniqIssues, 250) {
			var f filter
			f.in("h.owner_id", ownerChunk)
			f.in("h.issue_id", iChunk)
			f.add("h.session_id <> ''")
			f.add("i.claimed_key_id = h.connection_id")
			f.add("i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL")
			var rows []struct {
				OwnerID      string `db:"owner_id"`
				IssueID      string `db:"issue_id"`
				ConnectionID string `db:"connection_id"`
				SessionID    string `db:"session_id"`
				MainUserID   string `db:"main_user_id"`
			}
			if err := q.Select(ctx, &rows, `SELECT h.owner_id, h.issue_id, h.connection_id, h.session_id,
					COALESCE(u.program_of, u.id) AS main_user_id
				FROM wake_issue_holders h
				JOIN issues i ON i.id = h.issue_id
				JOIN api_keys k ON k.id = h.connection_id
				JOIN users u ON u.id = k.user_id
				WHERE `+f.String(), f.args...); err != nil {
				return nil, err
			}
			for _, r := range rows {
				out[ownerConvKey{r.OwnerID, r.IssueID}] = wakeHolder{
					writer:     wakeWriter{ConnectionID: r.ConnectionID, SessionID: r.SessionID},
					mainUserID: r.MainUserID,
				}
			}
		}
	}
	return out, nil
}

func loadWakeHolders(ctx context.Context, q *store.Q, ownerID string, cands []wakeCandidate) (map[string]wakeHolder, error) {
	var issueIDs []string
	for _, c := range cands {
		if c.directed && c.issueID != "" {
			issueIDs = append(issueIDs, c.issueID)
		}
	}
	raw, err := loadWakeHoldersForOwners(ctx, q, []string{ownerID}, issueIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]wakeHolder, len(raw))
	for k, v := range raw {
		out[k.convID] = v
	}
	return out, nil
}

func claimDirectedWake(ctx context.Context, q *store.Q, userID, item, sessionID, sessKey string, ms mailboxItemState, createdAt, nowMs int64, holderReminder bool) (bool, error) {
	tried := fromJSON[[]string](ms.TriedSessions)
	if !slices.Contains(tried, sessKey) {
		tried = append(tried, sessKey)
	}
	if holderReminder {
		// Keep woken_at <= opened_at so openedFor stays true and no retry round runs.
		n, err := q.ExecN(ctx, `UPDATE mailbox_items SET
				session = ?,
				held_until = NULL,
				woken_at = COALESCE(woken_at, opened_at, ?),
				tries = CASE WHEN tries < ? THEN tries + 1 ELSE tries END,
				last_tried_at = ?,
				tried_sessions = ?
			WHERE user_id = ? AND item = ?
				AND opened_at IS NOT NULL
				AND ((woken_at IS NULL AND opened_at >= ?)
					OR (woken_at IS NOT NULL AND opened_at >= woken_at))
				AND opened_at + ? <= ?`,
			sessionID, nowMs, wakeMaxTries, nowMs, toJSON(tried),
			userID, item, createdAt, wakeRetryDelay.Milliseconds(), nowMs)
		if err != nil {
			return false, err
		}
		return n == 1, nil
	}
	n, err := q.ExecN(ctx, `INSERT INTO mailbox_items (user_id, item, session, held_until, woken_at, tries, last_tried_at, tried_sessions)
		VALUES (?, ?, ?, NULL, ?, 1, ?, ?)
		ON CONFLICT (user_id, item) DO UPDATE SET
			session = excluded.session,
			held_until = NULL,
			woken_at = COALESCE(mailbox_items.woken_at, excluded.woken_at),
			tries = mailbox_items.tries + 1,
			last_tried_at = excluded.last_tried_at,
			tried_sessions = excluded.tried_sessions
		WHERE (mailbox_items.opened_at IS NULL
				OR (mailbox_items.woken_at IS NULL AND mailbox_items.opened_at < ?)
				OR (mailbox_items.woken_at IS NOT NULL AND mailbox_items.opened_at < mailbox_items.woken_at))
			AND mailbox_items.tries < ?
			AND (
				(mailbox_items.tries = 0 AND mailbox_items.woken_at IS NULL AND (mailbox_items.held_until IS NULL OR mailbox_items.held_until <= ?))
				OR (mailbox_items.tries > 0 AND (mailbox_items.last_tried_at IS NULL OR mailbox_items.last_tried_at + ? <= ?))
			)`,
		userID, item, sessionID, nowMs, nowMs, toJSON(tried),
		createdAt, wakeMaxTries, nowMs, wakeRetryDelay.Milliseconds(), nowMs)
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *Service) pickWakeSession(c wakeCandidate, ms mailboxItemState, writer *wakeWriter, holder *wakeHolder, openSessions []wakeOpenSession, repos wakeRepoSet, nowMs int64) (winner *wakeOpenSession, deferUntil int64, holderReminder bool) {
	if c.projectID == "" && !c.reportNotice {
		return nil, 0, false
	}
	var tried []string
	if !c.directed {
		if ms.WokenAt != nil {
			return nil, 0, false
		}
		if ms.HeldUntil != nil && *ms.HeldUntil > nowMs {
			return nil, *ms.HeldUntil, false
		}
	} else {
		if ms.Tries > 0 || (ms.TriedSessions != "" && ms.TriedSessions != "[]") {
			tried = fromJSON[[]string](ms.TriedSessions)
		}
		if ms.openedFor(c.createdAt) {
			if !c.isNews && c.convKind == "question" && holder != nil {
				if writer != nil && *writer == holder.writer && c.lastAuthorID != "" && c.lastAuthorID == holder.mainUserID {
					return nil, 0, false
				}
				holderKey := wakeTriedKey(holder.writer.ConnectionID, holder.writer.SessionID)
				if !slices.Contains(tried, holderKey) {
					for i := range openSessions {
						sess := &openSessions[i]
						if sess.ConnectionID != holder.writer.ConnectionID || sess.SessionID != holder.writer.SessionID {
							continue
						}
						if !sess.reaches(c.projectID) || c.createdAt < sess.WakeCreatedAt || sess.Busy || sess.Paused {
							return nil, 0, false
						}
						remindAt := *ms.OpenedAt + wakeRetryDelay.Milliseconds()
						if nowMs < remindAt {
							return nil, remindAt, false
						}
						return sess, 0, true
					}
				}
			}
			return nil, 0, false
		}
		if ms.Tries == 0 && ms.WokenAt != nil {
			return nil, 0, false
		}
		if ms.Tries >= wakeMaxTries {
			return nil, 0, false
		}
		if ms.Tries == 0 && ms.HeldUntil != nil && *ms.HeldUntil > nowMs {
			return nil, *ms.HeldUntil, false
		}
		if ms.Tries > 0 {
			nextAt := ms.retryBase() + wakeRetryDelay.Milliseconds()
			if nowMs < nextAt {
				return nil, nextAt, false
			}
		}
	}

	var first, second, holderWriter *wakeWriter
	if holder != nil {
		holderWriter = &holder.writer
	}
	if c.directed {
		if c.convKind == "issue" {
			first, second = holderWriter, writer
		} else {
			first, second = writer, holderWriter
		}
		if first == nil {
			first, second = second, nil
		} else if second != nil && *first == *second {
			second = nil
		}
	}

	busyDeadline := c.createdAt + wakeBusyWindow.Milliseconds()
	target := wakeTarget{repos: repos, writer: writer, holder: holder}
	var (
		firstBusy         bool
		secondBusy        bool
		homeOpen          bool
		homeBusyUntil     int64
		bestSecond        *wakeOpenSession
		bestRepo, bestAny *wakeOpenSession
	)
	for i := range openSessions {
		sess := &openSessions[i]
		if !sess.reaches(c.projectID) || c.createdAt < sess.WakeCreatedAt {
			continue
		}
		isFirst := first != nil && sess.ConnectionID == first.ConnectionID && sess.SessionID == first.SessionID
		isSecond := second != nil && sess.ConnectionID == second.ConnectionID && sess.SessionID == second.SessionID
		isRepo := !repos.empty() && repos.matches(sess.Repo)
		if isFirst || isSecond || isRepo {
			homeOpen = true
			if sess.Busy {
				homeBusyUntil = max(homeBusyUntil, sess.WorkingSince+wakeWorkingWindow.Milliseconds())
			}
		}
		if len(tried) > 0 && slices.Contains(tried, wakeTriedKey(sess.ConnectionID, sess.SessionID)) {
			continue
		}
		if isFirst {
			if sess.Busy {
				firstBusy = true
				continue
			}
			if !sess.Paused {
				return sess, 0, false
			}
			continue
		}
		if isSecond {
			if sess.Busy {
				secondBusy = true
				continue
			}
			if !sess.Paused {
				bestSecond = sess
			}
			continue
		}
		if isRepo {
			if !sess.Busy && !sess.Paused && (bestRepo == nil || s.wakeSessionBetter(*sess, *bestRepo)) {
				bestRepo = sess
			}
			continue
		}
		if (c.reportNotice || (c.directed && wakeSessionEligible(*sess, target))) && !sess.Busy && !sess.Paused && (bestAny == nil || s.wakeSessionBetter(*sess, *bestAny)) {
			bestAny = sess
		}
	}
	if c.reportNotice {
		return bestAny, 0, false
	}
	if firstBusy && nowMs < busyDeadline {
		return nil, busyDeadline, false
	}
	if bestSecond != nil {
		return bestSecond, 0, false
	}
	if secondBusy && nowMs < busyDeadline {
		return nil, busyDeadline, false
	}
	if bestRepo != nil {
		return bestRepo, 0, false
	}
	if !c.directed {
		return nil, 0, false
	}
	// The session that knows the matter is there, at work or told already. One of another project would
	// only lose a turn.
	if homeOpen {
		return nil, homeBusyUntil, false
	}
	step3At := c.createdAt + wakeStep3Delay.Milliseconds()
	if nowMs < step3At {
		return nil, step3At, false
	}
	return bestAny, 0, false
}

type wakeCandidate struct {
	item         WakeItem
	waiting      waitingQuestion
	mailItem     string
	projectID    string
	projectKey   string
	issueID      string
	convKind     string
	convID       string
	createdAt    int64
	isNews       bool
	directed     bool
	reportNotice bool
	lastAuthorID string
}

func isWakeInboxKind(kind string) bool {
	return oneOf(kind,
		"question.answered",
		"question.corrected",
		"question.plan_decided",
		"question.asked_back",
		"question.noted",
		"question.closed",
		"agent.messaged",
		"mentioned",
	)
}

func isWakeInboxEvent(userID, kind, eventKind, field string, newValue *string) bool {
	if isWakeInboxKind(kind) {
		return true
	}
	return (field == "assignee_id" && newValue != nil && userID != "" && *newValue == userID) || eventKind == "issue.review_needed" || eventKind == "agent.message_undelivered"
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

func (s *Service) wakeCandidates(ctx context.Context, ownerID string, items []waitingQuestion) ([]wakeCandidate, map[string]wakeRepoSet, error) {
	if len(items) == 0 {
		return nil, nil, nil
	}
	q := s.DB.Q()
	var questionIDs []string
	var notifIDs []string
	var reportNoticeIDs []string
	for _, it := range items {
		switch {
		case strings.HasPrefix(it.MailItem, "r:"):
			if it.Wake {
				reportNoticeIDs = append(reportNoticeIDs, it.ID)
			}
		case strings.HasPrefix(it.MailItem, "n:"):
			if it.Wake {
				notifIDs = append(notifIDs, it.ID)
			}
		default:
			questionIDs = append(questionIDs, it.ID)
		}
	}
	type qMeta struct {
		ID           string  `db:"id"`
		Kind         string  `db:"kind"`
		IssueID      *string `db:"issue_id"`
		ProjectID    string  `db:"project_id"`
		ProjectKey   string  `db:"project_key"`
		TextCount    int     `db:"text_count"`
		LastAuthorID string  `db:"last_author_id"`
		CreatedAt    int64   `db:"created_at"`
		LastTextAt   int64   `db:"last_text_at"`
		LastPassedAt int64   `db:"last_passed_at"`
	}
	metaByID := make(map[string]qMeta, len(questionIDs))
	projectSet := map[string]bool{}
	if len(questionIDs) > 0 {
		var metas []qMeta
		if err := q.SelectIn(ctx, &metas, `SELECT x.id, x.kind, x.issue_id, COALESCE(x.project_id, i.project_id) AS project_id,
				COALESCE(p.key, '') AS project_key,
				`+questionTextCountsForReceiversSQL("x")+` AS text_count,
				CASE
					WHEN NOT `+questionHasReceiversSQL("x")+` THEN
						COALESCE(
							CASE WHEN EXISTS (SELECT 1 FROM question_texts qt WHERE qt.question_id = x.id) THEN
								(SELECT COALESCE(u.program_of, u.id)
									FROM question_texts qt
									LEFT JOIN users u ON u.id = qt.author_id
									WHERE qt.question_id = x.id
									ORDER BY qt.created_at DESC, qt.id DESC
									LIMIT 1)
							ELSE
								(SELECT COALESCE(u.program_of, u.id)
									FROM users u
									WHERE u.id = x.asked_by)
							END,
							''
						)
					ELSE
						COALESCE(
							(SELECT COALESCE(u.program_of, u.id)
								FROM question_texts qt
								LEFT JOIN users u ON u.id = qt.author_id
								LEFT JOIN users m ON m.id = u.program_of
								WHERE qt.question_id = x.id
									AND ((`+questionTextCountsForReceiverWhereSQL("x", "qt")+`)
										OR (? <> '' AND COALESCE(u.owner_id, m.owner_id, u.id) = ?))
								ORDER BY qt.created_at DESC, qt.id DESC
								LIMIT 1),
							(SELECT COALESCE(u.program_of, u.id)
								FROM users u
								WHERE u.id = x.asked_by),
							''
						)
				END AS last_author_id,
				x.created_at,
				`+questionLastTextAtForReceiversSQL("x")+` AS last_text_at,
				COALESCE((SELECT MAX(e.created_at) FROM events e WHERE e.issue_id = x.issue_id AND e.kind IN ('agent.passed_question', 'agent.passed_plan') AND e.new_value = x.id), 0) AS last_passed_at
			FROM questions x
			LEFT JOIN issues i ON i.id = x.issue_id
			LEFT JOIN projects p ON p.id = COALESCE(x.project_id, i.project_id)
			WHERE x.id IN (?)`, ownerID, ownerID, uniqueNonEmpty(questionIDs)); err != nil {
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
		ID         string  `db:"id"`
		ProjectID  string  `db:"project_id"`
		ProjectKey string  `db:"project_key"`
		IssueID    *string `db:"issue_id"`
		NewValue   *string `db:"new_value"`
		CreatedAt  int64   `db:"created_at"`
	}
	notifByID := make(map[string]nMeta, len(notifIDs))
	if len(notifIDs) > 0 {
		var nRows []nMeta
		if err := q.SelectIn(ctx, &nRows, `SELECT n.id, n.created_at, e.issue_id, e.new_value,
				COALESCE(proj.id, '') AS project_id, COALESCE(proj.key, '') AS project_key
			FROM notifications n
			JOIN events e ON e.id = n.event_id
			LEFT JOIN issues i ON i.id = e.issue_id
			LEFT JOIN pages pg ON pg.id = e.page_id
			LEFT JOIN spaces sp ON sp.id = pg.space_id
			LEFT JOIN projects proj ON proj.id = COALESCE(CASE WHEN e.kind IN ('repository.moved', 'agent.proposal_created') OR `+projectQuietMatch+` OR (e.issue_id IS NULL AND e.page_id IS NULL AND e.kind IN (`+standaloneQuestionEventKinds+`)) THEN e.project_id ELSE COALESCE(i.project_id, sp.project_id) END, e.project_id)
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
	reportByID := make(map[string]SystemNotice, len(reportNoticeIDs))
	if len(reportNoticeIDs) > 0 {
		var rRows []SystemNotice
		if err := q.SelectIn(ctx, &rRows, `SELECT id, user_id, kind, details, read_at, created_at FROM system_notices WHERE id IN (?) AND kind LIKE 'report.%'`, uniqueNonEmpty(reportNoticeIDs)); err != nil {
			return nil, nil, err
		}
		for _, rn := range rRows {
			reportByID[rn.ID] = rn
		}
	}
	candidates := make([]wakeCandidate, 0, len(items))
	for _, it := range items {
		if strings.HasPrefix(it.MailItem, "r:") {
			rn, ok := reportByID[it.ID]
			if !ok {
				continue
			}
			candidates = append(candidates, wakeCandidate{
				item: WakeItem{
					ID:   it.ID,
					Kind: rn.Kind,
					Key:  it.Key,
				},
				waiting:      it,
				mailItem:     it.MailItem,
				createdAt:    rn.CreatedAt,
				isNews:       true,
				reportNotice: true,
			})
			continue
		}
		if strings.HasPrefix(it.MailItem, "n:") {
			if !it.Wake {
				continue
			}
			nr, ok := notifByID[it.ID]
			if !ok {
				continue
			}
			directed := isWakeInboxKind(it.Kind)
			convKind, convID := "", ""
			if directed {
				if oneOf(it.Kind, "agent.messaged", "mentioned") {
					if nr.IssueID != nil && *nr.IssueID != "" {
						convKind, convID = "issue", *nr.IssueID
					}
				} else if nr.NewValue != nil && *nr.NewValue != "" {
					convKind, convID = "question", *nr.NewValue
				}
			}
			candidates = append(candidates, wakeCandidate{
				item: WakeItem{
					ID:        it.ID,
					Kind:      it.Kind,
					Key:       it.Key,
					ProjectID: nr.ProjectID,
				},
				waiting:    it,
				mailItem:   it.MailItem,
				projectID:  nr.ProjectID,
				projectKey: nr.ProjectKey,
				issueID:    deref(nr.IssueID),
				convKind:   convKind,
				convID:     convID,
				createdAt:  nr.CreatedAt,
				isNews:     true,
				directed:   directed,
			})
			continue
		}
		if m, ok := metaByID[it.ID]; ok {
			mailItem := it.MailItem
			if mailItem == "" {
				mailItem = questionMailItem(m.ID, m.TextCount)
			}
			it.MailItem = mailItem
			candidates = append(candidates, wakeCandidate{
				item: WakeItem{
					ID:        it.ID,
					Kind:      m.Kind,
					Key:       it.Key,
					ProjectID: m.ProjectID,
				},
				waiting:      it,
				mailItem:     mailItem,
				projectID:    m.ProjectID,
				projectKey:   m.ProjectKey,
				issueID:      deref(m.IssueID),
				convKind:     "question",
				convID:       m.ID,
				createdAt:    max(m.CreatedAt, m.LastTextAt, m.LastPassedAt),
				directed:     true,
				lastAuthorID: m.LastAuthorID,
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
	reposByProject, err := loadProjectWakeRepos(ctx, q, projectIDs)
	if err != nil {
		return nil, nil, err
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
	if repo == "" && strings.TrimSpace(in.Repo) != "" {
		repo = wakeUnknownRepo
	}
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
		out, nextCheckAtMs, err := s.tryClaimWake(ctx, cur, w, checkNow)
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
		sleepFor := remaining
		if nextCheckAtMs > 0 {
			if d := time.UnixMilli(nextCheckAtMs).Sub(checkNow); d > 0 && d < sleepFor {
				sleepFor = d
			}
		}
		timer := time.NewTimer(sleepFor)
		select {
		case <-ctx.Done():
			timer.Stop()
			return empty, ctx.Err()
		case <-s.StoppingDone():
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
			waited += sleepFor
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

func earlierTime(cur, cand int64) int64 {
	if cand > 0 && (cur == 0 || cand < cur) {
		return cand
	}
	return cur
}

func (s *Service) tryClaimWake(ctx context.Context, wa WakeActor, w *wakeWaiter, now time.Time) (WakePollOutput, int64, error) {
	empty := WakePollOutput{Items: []WakeItem{}}
	if s.isStopping() {
		return empty, 0, nil
	}
	q := s.DB.Q()
	var lastWokenAt int64
	if err := q.Get(ctx, &lastWokenAt, `SELECT COALESCE(last_woken_at, 0) FROM wake_sessions WHERE connection_id = ? AND session_id = ?`,
		wa.ConnectionID, w.sessionID); err != nil && !store.NotFound(err) {
		return empty, 0, err
	}
	if s.wake.syncPaused(w, lastWokenAt) {
		return empty, 0, nil
	}
	items, ok := s.waitingItems(ctx, wa.ReadActor, now)
	if !ok || len(items) == 0 {
		return empty, 0, nil
	}
	candidates, reposByProject, err := s.wakeCandidates(ctx, wa.OwnerID, items)
	if errors.Is(err, errWakeStopping) {
		return empty, 0, nil
	}
	if err != nil {
		return empty, 0, err
	}
	if len(candidates) == 0 {
		return empty, 0, nil
	}
	nowMs := now.UnixMilli()
	openSessions, err := s.loadOpenWakeSessions(ctx, q, wa.OwnerID, nowMs)
	if err != nil {
		return empty, 0, err
	}
	mailItems := make([]string, len(candidates))
	for i, c := range candidates {
		mailItems[i] = c.mailItem
	}
	mbStates, err := loadMailboxStates(ctx, q, wa.OwnerID, mailItems)
	if err != nil {
		return empty, 0, err
	}
	byQ, byIssue, err := loadWakeWriters(ctx, q, wa.OwnerID, candidates)
	if err != nil {
		return empty, 0, err
	}
	holders, err := loadWakeHolders(ctx, q, wa.OwnerID, candidates)
	if err != nil {
		return empty, 0, err
	}
	writerOf := func(c wakeCandidate) *wakeWriter {
		if c.convKind == "question" {
			if wr, ok := byQ[c.convID]; ok {
				return &wr
			}
		} else if c.convKind == "issue" {
			if wr, ok := byIssue[c.convID]; ok {
				return &wr
			}
		}
		return nil
	}
	holderOf := func(c wakeCandidate) *wakeHolder {
		if c.issueID != "" {
			if hr, ok := holders[c.issueID]; ok {
				return &hr
			}
		}
		return nil
	}
	var unwoken []wakeCandidate
	var nextCheckAt int64
	for _, c := range candidates {
		if c.createdAt < wa.CreatedAt {
			continue
		}
		if !c.reportNotice && (c.projectID == "" || !w.reaches(c.projectID)) {
			continue
		}
		winner, deferUntil, _ := s.pickWakeSession(c, mbStates[c.mailItem], writerOf(c), holderOf(c), openSessions, reposByProject[c.projectID], nowMs)
		nextCheckAt = earlierTime(nextCheckAt, deferUntil)
		if winner == nil {
			continue
		}
		if winner.ConnectionID != w.connectionID || winner.SessionID != w.sessionID {
			s.wake.signalSession(winner.ConnectionID, winner.SessionID)
			continue
		}
		unwoken = append(unwoken, c)
	}
	if len(unwoken) == 0 {
		return empty, nextCheckAt, nil
	}

	if s.isStopping() {
		return empty, 0, nil
	}
	sessKey := wakeTriedKey(w.connectionID, w.sessionID)
	var claimed []wakeCandidate
	err = s.DB.Tx(ctx, func(tx *store.Q) error {
		// Serialize wake claims per owner so two sessions (even on different servers)
		// never wake for the same item.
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
		txSessions, err := s.loadOpenWakeSessions(ctx, tx, wa.OwnerID, nowMs)
		if err != nil {
			return err
		}
		txMailItems := make([]string, len(unwoken))
		for i, c := range unwoken {
			txMailItems[i] = c.mailItem
		}
		txStates, err := loadMailboxStates(ctx, tx, wa.OwnerID, txMailItems)
		if err != nil {
			return err
		}
		txByQ, txByIssue, err := loadWakeWriters(ctx, tx, wa.OwnerID, unwoken)
		if err != nil {
			return err
		}
		txHolders, err := loadWakeHolders(ctx, tx, wa.OwnerID, unwoken)
		if err != nil {
			return err
		}
		txWriterOf := func(c wakeCandidate) *wakeWriter {
			if c.convKind == "question" {
				if wr, ok := txByQ[c.convID]; ok {
					return &wr
				}
			} else if c.convKind == "issue" {
				if wr, ok := txByIssue[c.convID]; ok {
					return &wr
				}
			}
			return nil
		}
		txHolderOf := func(c wakeCandidate) *wakeHolder {
			if c.issueID != "" {
				if hr, ok := txHolders[c.issueID]; ok {
					return &hr
				}
			}
			return nil
		}
		for _, c := range unwoken {
			if s.isStopping() {
				return errWakeStopping
			}
			if !c.reportNotice && c.projectID == "" {
				continue
			}
			ms := txStates[c.mailItem]
			winner, deferUntil, holderReminder := s.pickWakeSession(c, ms, txWriterOf(c), txHolderOf(c), txSessions, reposByProject[c.projectID], nowMs)
			nextCheckAt = earlierTime(nextCheckAt, deferUntil)
			if winner == nil {
				continue
			}
			if winner.ConnectionID != w.connectionID || winner.SessionID != w.sessionID {
				s.wake.signalSession(winner.ConnectionID, winner.SessionID)
				continue
			}
			still, err := isMailboxItemStillWaitingFor(ctx, tx, wa.OwnerID, c.waiting)
			if err != nil {
				return err
			}
			if !still {
				continue
			}
			var didClaim bool
			if c.directed {
				didClaim, err = claimDirectedWake(ctx, tx, wa.OwnerID, c.mailItem, w.sessionID, sessKey, ms, c.createdAt, nowMs, holderReminder)
			} else {
				// holdUntil = 0 so the hook never blocks the woken MCP session from opening the item.
				didClaim, err = claimWake(ctx, tx, wa.OwnerID, c.mailItem, w.sessionID, 0, nowMs)
				if err == nil && didClaim {
					err = tx.Exec(ctx, `UPDATE mailbox_items SET woken_at = COALESCE(woken_at, ?) WHERE user_id = ? AND item = ?`,
						nowMs, wa.OwnerID, c.mailItem)
				}
			}
			if err != nil {
				return err
			}
			if !didClaim {
				continue
			}
			if c.projectKey != "" && !reposByProject[c.projectID].matches(w.repo) {
				c.item.OtherProject = c.projectKey
			}
			claimed = append(claimed, c)
		}
		if len(claimed) == 0 {
			return nil
		}
		if err := tx.Exec(ctx, `UPDATE wake_sessions SET last_woken_at = ?, working_since = ? WHERE connection_id = ? AND session_id = ?`,
			nowMs, nowMs, wa.ConnectionID, w.sessionID); err != nil {
			return err
		}
		tx.AfterCommit(func() {
			s.wake.markWoken(w, nowMs)
		})
		return nil
	})
	if errors.Is(err, errWakeStopping) {
		return empty, 0, nil
	}
	if err != nil {
		return empty, 0, err
	}
	if len(claimed) == 0 {
		return empty, nextCheckAt, nil
	}
	return mergeWakeCandidates(claimed), 0, nil
}

// programSupportsWake reports whether a canonical program ID (from clientProgram)
// has a Kura wake hook or plugin that can be set up on Connect a program.
func programSupportsWake(programID string) bool {
	return oneOf(programID, "claude code", "codex", "opencode")
}

func deliveryProgramLabel(p ProgramReach) string {
	if label := knownProgramLabel(p.Program); label != "" {
		return label
	}
	return p.Name
}

func betterDeliveryProgram(a, b ProgramReach) bool {
	if (a.Program != "") != (b.Program != "") {
		return a.Program != ""
	}
	if (a.LastUsedAt != nil) != (b.LastUsedAt != nil) {
		return a.LastUsedAt != nil
	}
	if a.LastUsedAt != nil && b.LastUsedAt != nil && *a.LastUsedAt != *b.LastUsedAt {
		return *a.LastUsedAt > *b.LastUsedAt
	}
	if (a.Reach == ReachAsleep) != (b.Reach == ReachAsleep) {
		return a.Reach == ReachAsleep
	}
	return strings.ToLower(deliveryProgramLabel(a)) < strings.ToLower(deliveryProgramLabel(b))
}

func buildNoSessionDelivery(shown []ProgramReach, hasAny, hasAnyAsleep bool) *QuestionDelivery {
	if !hasAny {
		return &QuestionDelivery{
			State:  deliveryNoSession,
			Reason: deliveryReasonNoConnection,
			Next:   deliveryNextNoConnection,
		}
	}
	if len(shown) == 0 {
		if hasAnyAsleep {
			return &QuestionDelivery{
				State:  deliveryNoSession,
				Reason: deliveryReasonAsleep,
				Next:   deliveryNextAsleep,
			}
		}
		return &QuestionDelivery{
			State:  deliveryNoSession,
			Reason: deliveryReasonNoHook,
			Next:   deliveryNextNoHook,
		}
	}
	best := shown[0]
	for _, item := range shown[1:] {
		if betterDeliveryProgram(item, best) {
			best = item
		}
	}
	d := &QuestionDelivery{
		State:      deliveryNoSession,
		Program:    deliveryProgramLabel(best),
		LastUsedAt: best.LastUsedAt,
	}
	if best.Reach == ReachAsleep {
		d.Reason = deliveryReasonAsleep
		d.Next = deliveryNextAsleep
		return d
	}
	d.Reason = deliveryReasonNoHook
	if programSupportsWake(best.Program) {
		d.HookSupported = true
		d.Next = deliveryNextNoHookSetup
		return d
	}
	d.Next = deliveryNextNoHook
	return d
}

// attachQuestionDelivery fills Delivery for open, unseen questions (at Question.Delivery
// for a single receiver, or at each unseen QuestionReceiver.Delivery when there are several).
// It reports "unopened" with the try count, or "no_session" with the reason from
// connectionReach across all receivers of each project at once.
func (s *Service) attachQuestionDelivery(ctx context.Context, q *store.Q, qs []*Question) error {
	type target struct {
		q           *Question
		receiverIdx int // -1 for single-receiver Question.Delivery
		receiverID  string
		projectID   string
		item        string
		createdAt   int64
	}
	var open []*Question
	var openIDs, askerIDs, issueIDs []string
	for _, x := range qs {
		if x == nil || x.State != "open" {
			continue
		}
		if hasExplicitReceivers(*x) {
			if !slices.ContainsFunc(x.Receivers, func(r QuestionReceiver) bool {
				return r.UserID != nil && *r.UserID != "" && r.SeenAt == nil && r.Answer == nil
			}) {
				continue
			}
			open = append(open, x)
			openIDs = append(openIDs, x.ID)
		} else {
			// On an ask-back (waits_for_asker), seen_at belongs to the other side.
			if x.SeenAt != nil && !x.WaitsForAsker {
				continue
			}
			open = append(open, x)
			openIDs = append(openIDs, x.ID)
			if x.WaitsForAsker && x.AskedBy != nil && *x.AskedBy != "" {
				askerIDs = append(askerIDs, *x.AskedBy)
			}
		}
		if (x.ProjectID == nil || *x.ProjectID == "") && x.IssueID != nil && *x.IssueID != "" {
			issueIDs = append(issueIDs, *x.IssueID)
		}
	}
	if len(open) == 0 {
		return nil
	}
	type textMeta struct {
		ID         string `db:"id"`
		TextCount  int    `db:"text_count"`
		LastTextAt int64  `db:"last_text_at"`
	}
	textMetaByID := make(map[string]textMeta, len(openIDs))
	for chunk := range slices.Chunk(uniqueNonEmpty(openIDs), 500) {
		var rows []textMeta
		if err := q.SelectIn(ctx, &rows, `SELECT x.id, `+questionTextCountsForReceiversSQL("x")+` AS text_count, `+questionLastTextAtForReceiversSQL("x")+` AS last_text_at FROM questions x WHERE x.id IN (?)`, chunk); err != nil {
			return err
		}
		for _, r := range rows {
			textMetaByID[r.ID] = r
		}
	}
	ownerByUser := map[string]string{}
	if len(askerIDs) > 0 {
		var rows []struct {
			ID      string `db:"id"`
			OwnerID string `db:"owner_id"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT u.id, COALESCE(u.owner_id, m.owner_id, u.id) AS owner_id
			FROM users u
			LEFT JOIN users m ON m.id = u.program_of
			WHERE u.id IN (?)`, uniqueNonEmpty(askerIDs)); err != nil {
			return err
		}
		for _, r := range rows {
			ownerByUser[r.ID] = r.OwnerID
		}
	}
	projectByIssue := map[string]string{}
	if len(issueIDs) > 0 {
		var rows []struct {
			ID        string `db:"id"`
			ProjectID string `db:"project_id"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT id, project_id FROM issues WHERE id IN (?)`, uniqueNonEmpty(issueIDs)); err != nil {
			return err
		}
		for _, r := range rows {
			projectByIssue[r.ID] = r.ProjectID
		}
	}
	var targets []target
	var userIDs, items []string
	for _, x := range open {
		projectID := deref(x.ProjectID)
		if projectID == "" {
			projectID = projectByIssue[deref(x.IssueID)]
		}
		if projectID == "" {
			continue
		}
		tm := textMetaByID[x.ID]
		item := questionMailItem(x.ID, tm.TextCount)
		itemCreatedAt := max(x.CreatedAt, tm.LastTextAt)
		if hasExplicitReceivers(*x) {
			for ri, r := range x.Receivers {
				if r.UserID == nil || *r.UserID == "" || r.SeenAt != nil || r.Answer != nil {
					continue
				}
				targets = append(targets, target{q: x, receiverIdx: ri, receiverID: *r.UserID, projectID: projectID, item: item, createdAt: itemCreatedAt})
				userIDs = append(userIDs, *r.UserID)
				items = append(items, item)
			}
			continue
		}
		var receiverID string
		if x.WaitsForAsker {
			receiverID = ownerByUser[deref(x.AskedBy)]
		} else {
			receiverID = deref(x.ToUserID)
		}
		if receiverID == "" {
			continue
		}
		targets = append(targets, target{q: x, receiverIdx: -1, receiverID: receiverID, projectID: projectID, item: item, createdAt: itemCreatedAt})
		userIDs = append(userIDs, receiverID)
		items = append(items, item)
	}
	if len(targets) == 0 {
		return nil
	}
	type mbKey struct{ userID, item string }
	mbByKey := make(map[mbKey]mailboxItemState, len(targets))
	uniqUsers := uniqueNonEmpty(userIDs)
	uniqItems := uniqueNonEmpty(items)
	for chunk := range slices.Chunk(uniqItems, 500) {
		var rows []struct {
			UserID        string `db:"user_id"`
			Item          string `db:"item"`
			HeldUntil     *int64 `db:"held_until"`
			WokenAt       *int64 `db:"woken_at"`
			Tries         int    `db:"tries"`
			LastTriedAt   *int64 `db:"last_tried_at"`
			TriedSessions string `db:"tried_sessions"`
			OpenedAt      *int64 `db:"opened_at"`
		}
		var f filter
		f.in("user_id", uniqUsers)
		f.in("item", chunk)
		if err := q.Select(ctx, &rows, `SELECT user_id, item, held_until, woken_at, tries, last_tried_at, tried_sessions, opened_at
			FROM mailbox_items WHERE `+f.String(), f.args...); err != nil {
			return err
		}
		for _, r := range rows {
			mbByKey[mbKey{r.UserID, r.Item}] = mailboxItemState{
				Item: r.Item, HeldUntil: r.HeldUntil, WokenAt: r.WokenAt,
				Tries: r.Tries, LastTriedAt: r.LastTriedAt, TriedSessions: r.TriedSessions, OpenedAt: r.OpenedAt,
			}
		}
	}
	nowMs := s.clock().UnixMilli()
	var pending []target
	var pendingOwners, pendingProjects []string
	setDelivery := func(t target, d *QuestionDelivery) {
		if t.receiverIdx >= 0 {
			t.q.Receivers[t.receiverIdx].Delivery = d
			return
		}
		t.q.Delivery = d
	}
	for _, t := range targets {
		ms := mbByKey[mbKey{t.receiverID, t.item}]
		if ms.openedFor(t.createdAt) {
			continue
		}
		if ms.Tries > 0 {
			if nowMs >= ms.retryBase()+wakeRetryDelay.Milliseconds() {
				setDelivery(t, &QuestionDelivery{
					State: deliveryUnopened,
					Tries: ms.Tries,
					Next:  deliveryNextUnopened,
				})
			}
			continue
		}
		if ms.WokenAt != nil {
			continue
		}
		pending = append(pending, t)
		pendingOwners = append(pendingOwners, t.receiverID)
		pendingProjects = append(pendingProjects, t.projectID)
	}
	if len(pending) == 0 {
		return nil
	}
	uniqProjects := uniqueNonEmpty(pendingProjects)
	uniqPendingOwners := uniqueNonEmpty(pendingOwners)
	type receiverAccount struct {
		ProjectID string  `db:"project_id"`
		ID        string  `db:"id"`
		OwnerID   string  `db:"owner_id"`
		Kind      string  `db:"kind"`
		ProgramOf *string `db:"program_of"`
	}
	type ownerProjKey struct{ ownerID, projectID string }
	accountsByOwnerProj := map[ownerProjKey][]receiverAccount{}
	for ownerChunk := range slices.Chunk(uniqPendingOwners, 250) {
		for projChunk := range slices.Chunk(uniqProjects, 250) {
			var f filter
			f.in("p.id", projChunk)
			f.in("COALESCE(u.owner_id, m.owner_id, u.id)", ownerChunk)
			f.add(levelSQL + " > 0")
			f.add("u.disabled_at IS NULL")
			f.add("m.disabled_at IS NULL")
			var rows []receiverAccount
			if err := q.Select(ctx, &rows, `SELECT p.id AS project_id, u.id, COALESCE(u.owner_id, m.owner_id, u.id) AS owner_id,
					u.kind, u.program_of
				FROM projects p
				JOIN workspace_members wm ON wm.workspace_id = p.workspace_id
				JOIN users u ON COALESCE(u.program_of, u.id) = wm.user_id
				LEFT JOIN users m ON m.id = u.program_of
				WHERE `+f.String(), f.args...); err != nil {
				return err
			}
			for _, r := range rows {
				k := ownerProjKey{r.OwnerID, r.ProjectID}
				accountsByOwnerProj[k] = append(accountsByOwnerProj[k], r)
			}
		}
	}
	reposByProject, err := loadProjectWakeRepos(ctx, q, uniqProjects)
	if err != nil {
		return err
	}
	pendingQIDs := make([]string, 0, len(pending))
	var pendingIssueIDs []string
	for _, t := range pending {
		pendingQIDs = append(pendingQIDs, t.q.ID)
		if t.q.IssueID != nil && *t.q.IssueID != "" {
			pendingIssueIDs = append(pendingIssueIDs, *t.q.IssueID)
		}
	}
	writersByQ, _, err := loadWakeWritersForOwners(ctx, q, uniqPendingOwners, pendingQIDs, nil)
	if err != nil {
		return err
	}
	holdersByIssue, err := loadWakeHoldersForOwners(ctx, q, uniqPendingOwners, pendingIssueIDs)
	if err != nil {
		return err
	}
	targetsByProject := make(map[string][]target, len(uniqProjects))
	for _, t := range pending {
		targetsByProject[t.projectID] = append(targetsByProject[t.projectID], t)
	}
	for _, projectID := range uniqProjects {
		projTargets := targetsByProject[projectID]
		var projUserIDs []string
		seenOwner := map[string]bool{}
		for _, t := range projTargets {
			if seenOwner[t.receiverID] {
				continue
			}
			seenOwner[t.receiverID] = true
			for _, acc := range accountsByOwnerProj[ownerProjKey{t.receiverID, projectID}] {
				projUserIDs = append(projUserIDs, acc.ID)
			}
		}
		reachData, err := s.loadConnectionReachData(ctx, q, projUserIDs, "", projectID, nowMs)
		if err != nil {
			return err
		}
		projRepos := reposByProject[projectID]
		for _, t := range projTargets {
			var writer *wakeWriter
			if wr, ok := writersByQ[ownerConvKey{t.receiverID, t.q.ID}]; ok {
				writer = &wr
			}
			var holder *wakeHolder
			if t.q.IssueID != nil && *t.q.IssueID != "" {
				if hr, ok := holdersByIssue[ownerConvKey{t.receiverID, *t.q.IssueID}]; ok {
					holder = &hr
				}
			}
			wt := wakeTarget{repos: projRepos, writer: writer, holder: holder}
			accs := accountsByOwnerProj[ownerProjKey{t.receiverID, projectID}]
			accIDs := make([]string, len(accs))
			for i, acc := range accs {
				accIDs[i] = acc.ID
			}
			reachByUser := reachData.forUsers(accIDs, &wt)
			hasOpen := false
			hasAny := false
			hasAnyAsleep := false
			var shown []ProgramReach
			for _, acc := range accs {
				reaches := reachByUser[acc.ID]
				if len(reaches) == 0 {
					continue
				}
				hasAny = true
				for _, pr := range reaches {
					if pr.Reach == ReachListening {
						hasOpen = true
						break
					}
					if pr.Reach == ReachAsleep {
						hasAnyAsleep = true
					}
				}
				if hasOpen {
					break
				}
				// Disclose program details only for accounts shown on the members list.
				if acc.Kind == "agent" && acc.ProgramOf == nil {
					shown = append(shown, reaches...)
				}
			}
			if !hasOpen {
				setDelivery(t, buildNoSessionDelivery(shown, hasAny, hasAnyAsleep))
			}
		}
	}
	return nil
}

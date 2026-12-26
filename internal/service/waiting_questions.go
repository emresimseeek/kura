package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	waitCheckInterval  = time.Minute
	waitSessionTTL     = 24 * time.Hour
	waitMaxKeys        = 1024
	waitMaxSessionsKey = 32
	waitMaxSessions    = 4096
	waitMaxTold        = 1024
	waitMaxShownKeys   = 10
)

type waitingQuestion struct {
	ID   string `db:"id"`
	Kind string `db:"kind"`
	Key  string `db:"issue_key"`
}

type waitingQuestions struct {
	mu           sync.Mutex
	keys         map[string]*waitingKeyEntry
	sessionCount int
}

type waitingKeyEntry struct {
	ownerID    string
	gen        uint64
	checkedAt  time.Time
	lastUsed   time.Time
	refreshing bool
	items      []waitingQuestion
	sessions   map[[32]byte]*waitingSession
}

func (w *waitingQuestions) dropOwners(userIDs ...string) {
	if len(userIDs) == 0 {
		return
	}
	want := make(map[string]bool, len(userIDs))
	for _, id := range userIDs {
		if id != "" {
			want[id] = true
		}
	}
	if len(want) == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, entry := range w.keys {
		// During its first read the owner of a key is not known yet.
		if entry.ownerID == "" || want[entry.ownerID] {
			entry.gen++
			entry.checkedAt = time.Time{}
			entry.items = nil
		}
	}
}

type waitingSession struct {
	lastUsed time.Time
	told     map[string]struct{}
}

func sessionDigest(kind, value string) [32]byte {
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(value))
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

func (w *waitingQuestions) deleteSession(entry *waitingKeyEntry, h [32]byte) {
	if _, ok := entry.sessions[h]; ok {
		delete(entry.sessions, h)
		w.sessionCount--
	}
}

func (w *waitingQuestions) deleteKey(keyID string) {
	entry := w.keys[keyID]
	if entry == nil || entry.refreshing {
		return
	}
	w.sessionCount -= len(entry.sessions)
	delete(w.keys, keyID)
}

func (w *waitingQuestions) sweep(now time.Time) {
	for keyID, entry := range w.keys {
		for h, sess := range entry.sessions {
			if now.Sub(sess.lastUsed) >= waitSessionTTL {
				w.deleteSession(entry, h)
			}
		}
		if !entry.refreshing && now.Sub(entry.lastUsed) >= waitSessionTTL {
			w.deleteKey(keyID)
		}
	}
}

func (w *waitingQuestions) evictKeys(now time.Time) {
	if len(w.keys) < waitMaxKeys {
		return
	}
	w.sweep(now)
	for len(w.keys) >= waitMaxKeys {
		var oldestID string
		var oldest time.Time
		for keyID, entry := range w.keys {
			if entry.refreshing {
				continue
			}
			if oldestID == "" || entry.lastUsed.Before(oldest) {
				oldestID, oldest = keyID, entry.lastUsed
			}
		}
		if oldestID == "" {
			return
		}
		w.deleteKey(oldestID)
	}
}

func (w *waitingQuestions) evictSessions(entry *waitingKeyEntry, now time.Time) {
	for h, sess := range entry.sessions {
		if now.Sub(sess.lastUsed) >= waitSessionTTL {
			w.deleteSession(entry, h)
		}
	}
	for len(entry.sessions) >= waitMaxSessionsKey {
		var oldestHash [32]byte
		var oldest time.Time
		found := false
		for h, sess := range entry.sessions {
			if !found || sess.lastUsed.Before(oldest) {
				oldestHash, oldest, found = h, sess.lastUsed, true
			}
		}
		if !found {
			break
		}
		w.deleteSession(entry, oldestHash)
	}
	if w.sessionCount < waitMaxSessions {
		return
	}
	w.sweep(now)
	for w.sessionCount >= waitMaxSessions {
		var oldestEntry *waitingKeyEntry
		var oldestHash [32]byte
		var oldest time.Time
		for _, e := range w.keys {
			for h, sess := range e.sessions {
				if oldestEntry == nil || sess.lastUsed.Before(oldest) {
					oldestEntry, oldestHash, oldest = e, h, sess.lastUsed
				}
			}
		}
		if oldestEntry == nil {
			return
		}
		w.deleteSession(oldestEntry, oldestHash)
	}
}

// WaitingQuestionsNotice returns a short text naming open questions and plans
// that wait for the owner of the key (or the person of the key) and have not
// yet been told to this session. It returns "" for job keys, when nothing new
// waits, or when the database read fails.
func (s *Service) WaitingQuestionsNotice(ctx context.Context, a Actor, sessionID, program string) string {
	if a.KeyID == "" || a.JobID != "" || a.UserID == "" || !a.allows(ScopeRead) {
		return ""
	}
	sessHash := sessionDigest("program", clientName(program))
	if sessionID != "" {
		if _, ok := s.OpenClient(a, sessionID); ok {
			sessHash = sessionDigest("session", sessionID)
		}
	}
	now := s.clock()
	items, ok := s.waitingItems(ctx, a, now)
	if !ok {
		return ""
	}
	w := &s.waiting
	w.mu.Lock()
	defer w.mu.Unlock()
	entry := w.keys[a.KeyID]
	if entry == nil {
		return ""
	}
	entry.lastUsed = now
	if len(items) == 0 {
		w.deleteSession(entry, sessHash)
		return ""
	}
	sess := entry.sessions[sessHash]
	if sess == nil {
		w.evictSessions(entry, now)
		sess = &waitingSession{lastUsed: now, told: map[string]struct{}{}}
		entry.sessions[sessHash] = sess
		w.sessionCount++
	}
	sess.lastUsed = now
	open := make(map[string]struct{}, len(items))
	var fresh []waitingQuestion
	for _, item := range items {
		open[item.ID] = struct{}{}
		if _, seen := sess.told[item.ID]; !seen {
			fresh = append(fresh, item)
		}
	}
	for id := range sess.told {
		if _, still := open[id]; !still {
			delete(sess.told, id)
		}
	}
	if len(fresh) == 0 {
		return ""
	}
	for _, item := range fresh {
		if len(sess.told) >= waitMaxTold {
			break
		}
		sess.told[item.ID] = struct{}{}
	}
	return formatWaitingNotice(fresh)
}

func (s *Service) waitingItems(ctx context.Context, a Actor, now time.Time) ([]waitingQuestion, bool) {
	w := &s.waiting
	w.mu.Lock()
	if w.keys == nil {
		w.keys = map[string]*waitingKeyEntry{}
	}
	entry := w.keys[a.KeyID]
	needRefresh := entry == nil || entry.checkedAt.IsZero() || now.Sub(entry.checkedAt) >= waitCheckInterval || now.Before(entry.checkedAt)
	if !needRefresh || (entry != nil && entry.refreshing) {
		if entry == nil || entry.checkedAt.IsZero() {
			w.mu.Unlock()
			return nil, false
		}
		entry.lastUsed = now
		items := entry.items
		w.mu.Unlock()
		return items, true
	}
	if entry == nil {
		w.evictKeys(now)
		entry = &waitingKeyEntry{lastUsed: now, sessions: map[[32]byte]*waitingSession{}}
		w.keys[a.KeyID] = entry
	}
	entry.refreshing = true
	entry.lastUsed = now
	startGen := entry.gen
	w.mu.Unlock()

	var (
		fetched []waitingQuestion
		ownerID string
		err     error
		done    bool
	)
	func() {
		defer func() {
			w.mu.Lock()
			entry.refreshing = false
			entry.lastUsed = now
			if ownerID != "" {
				entry.ownerID = ownerID
			}
			// Do not overwrite a concurrent dropOwners invalidation with stale data.
			if entry.gen == startGen {
				entry.checkedAt = now
				if done && err == nil {
					entry.items = fetched
					if len(fetched) == 0 {
						w.sessionCount -= len(entry.sessions)
						clear(entry.sessions)
					}
				}
			}
			w.mu.Unlock()
		}()
		fetched, ownerID, err = s.waitingQuestionsFor(ctx, a)
		done = true
	}()
	if !done || err != nil {
		if err != nil {
			s.Log.WarnContext(ctx, "waiting questions could not be read", "err", err)
		}
		return nil, false
	}
	return fetched, true
}

func (s *Service) waitingQuestionsFor(ctx context.Context, a Actor) ([]waitingQuestion, string, error) {
	if a.KeyID == "" || a.JobID != "" || a.UserID == "" || !a.allows(ScopeRead) {
		return nil, "", nil
	}
	ctx = withoutSubject(ctx)
	q := s.DB.Q()
	var ownerID string
	err := q.Get(ctx, &ownerID, `SELECT u.id FROM users me
		JOIN users u ON u.id = CASE WHEN me.kind = 'human' THEN me.id ELSE me.owner_id END
		WHERE me.id = ? AND me.disabled_at IS NULL AND u.kind = 'human' AND u.disabled_at IS NULL`, firstNonEmpty(a.AgentID, a.UserID))
	if store.NotFound(err) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	workspaces, err := s.Workspaces(ctx, a)
	if err != nil {
		return nil, ownerID, err
	}
	var visible []string
	for _, ws := range workspaces {
		ids, err := s.visibleProjects(ctx, q, a, ws.ID)
		if err != nil {
			return nil, ownerID, err
		}
		visible = append(visible, ids...)
	}
	if len(visible) == 0 {
		return nil, ownerID, nil
	}
	f := filter{args: []any{ownerID}}
	f.in("i.project_id", visible)
	f.add("p.archived_at IS NULL AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL")
	f.add("x.id IS NOT NULL")
	f.add("x.kind IN ('question', 'plan')")
	f.add(needsToValid + " OR x.for_person OR x.waits_for_asker")
	f.add(needsCaller, ownerID, ownerID, ownerID, ownerID, ownerID, ownerID)
	var out []waitingQuestion
	if err := q.Select(ctx, &out, `SELECT x.id, x.kind, p.key || '-' || i.number AS issue_key
		FROM issues i `+needJoins+`
		WHERE `+f.String()+`
		ORDER BY CASE x.kind WHEN 'question' THEN 0 ELSE 1 END, x.created_at, i.rank, i.id, x.id`, f.args...); err != nil {
		return nil, ownerID, err
	}
	loose, err := looseQuestions(ctx, q, ownerID, visible)
	if err != nil {
		return nil, ownerID, err
	}
	for _, l := range loose {
		if l.IssueKey != nil {
			out = append(out, waitingQuestion{ID: l.ID, Kind: kindQuestion, Key: *l.IssueKey})
		}
	}
	return out, ownerID, nil
}

func formatWaitingNotice(items []waitingQuestion) string {
	if len(items) == 0 {
		return ""
	}
	var questions, plans int
	for _, item := range items {
		if item.Kind == kindPlan {
			plans++
		} else {
			questions++
		}
	}
	var what string
	switch {
	case plans == 0 && questions == 1:
		what = "1 question waits"
	case plans == 0:
		what = fmt.Sprintf("%d questions wait", questions)
	case questions == 0 && plans == 1:
		what = "1 plan waits"
	case questions == 0:
		what = fmt.Sprintf("%d plans wait", plans)
	default:
		qWord, pWord := "questions", "plans"
		if questions == 1 {
			qWord = "question"
		}
		if plans == 1 {
			pWord = "plan"
		}
		what = fmt.Sprintf("%d %s and %d %s wait", questions, qWord, plans, pWord)
	}
	shown := min(len(items), waitMaxShownKeys)
	keys := make([]string, shown)
	for i := range shown {
		keys[i] = items[i].Key
	}
	list := strings.Join(keys, ", ")
	if more := len(items) - shown; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	show := "get_task shows each one."
	if len(items) == 1 {
		show = "get_task shows it."
	}
	return fmt.Sprintf("%s for your owner: %s. Answer what you know from this conversation, the issue or the wiki with answer_question or decide_plan; if you do not know, ask your owner in this chat and hand in what they say. Never guess. %s", what, list, show)
}

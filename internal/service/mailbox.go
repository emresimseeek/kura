package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/emresimseeek/kura/internal/store"
)

// mailboxHub wakes long-polling waiters in memory when mailArrived fires after commit.
type mailboxHub struct {
	mu      sync.Mutex
	waiters map[string]map[chan struct{}]struct{}
}

// watchMailbox returns a buffered signal channel notified whenever mail arrives for userID.
func (s *Service) watchMailbox(userID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h := &s.mailbox
	h.mu.Lock()
	if h.waiters == nil {
		h.waiters = map[string]map[chan struct{}]struct{}{}
	}
	set := h.waiters[userID]
	if set == nil {
		set = map[chan struct{}]struct{}{}
		h.waiters[userID] = set
	}
	set[ch] = struct{}{}
	h.mu.Unlock()
	stop := func() {
		h.mu.Lock()
		if cur := h.waiters[userID]; cur != nil {
			delete(cur, ch)
			if len(cur) == 0 {
				delete(h.waiters, userID)
			}
		}
		h.mu.Unlock()
	}
	return ch, stop
}

func (h *mailboxHub) wake(userIDs ...string) {
	if len(userIDs) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.waiters) == 0 {
		return
	}
	for _, userID := range userIDs {
		for ch := range h.waiters[userID] {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}

// questionMailItem returns the mailbox item key for a question at the given follow-up text count.
// Asking back adds a text, producing a new item key so it can wake once on its own.
func questionMailItem(questionID string, textCount int) string {
	return fmt.Sprintf("%s:%d", questionID, textCount)
}

// claimWake claims an item for one session using the (user_id, item) primary key.
// When two sessions race, exactly one receives claimed=true.
func claimWake(ctx context.Context, q *store.Q, userID, item, session string, holdUntil, now int64) (claimed bool, err error) {
	if userID == "" || item == "" {
		return false, invalid("user_id and item are required")
	}
	var held *int64
	if holdUntil > 0 {
		held = &holdUntil
	}
	n, err := q.ExecN(ctx, `INSERT INTO mailbox_items (user_id, item, session, held_until, woken_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (user_id, item) DO NOTHING`,
		userID, item, session, held, now)
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// mailArrived drops cached waiting-question entries for userIDs and wakes any
// channel waiters after the transaction commits.
func (s *Service) mailArrived(q *store.Q, userIDs ...string) {
	ids := uniqueNonEmpty(userIDs)
	if len(ids) == 0 {
		return
	}
	q.AfterCommit(func() {
		s.waiting.dropOwners(ids...)
		s.mailbox.wake(ids...)
	})
}

func uniqueNonEmpty(in []string) []string {
	var out []string
	for _, id := range in {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// userHumanOwner returns the human account behind userID: itself for a human,
// or the owning human for an agent or program sub-account.
func userHumanOwner(ctx context.Context, q *store.Q, userID string) (string, error) {
	if userID == "" {
		return "", nil
	}
	var owner string
	err := q.Get(ctx, &owner, `SELECT COALESCE(u.owner_id, m.owner_id, u.id)
		FROM users u
		LEFT JOIN users m ON m.id = u.program_of
		WHERE u.id = ?`, userID)
	if store.NotFound(err) {
		return "", nil
	}
	return owner, err
}

// questionParties returns the human owners on both sides of a question.
func questionParties(ctx context.Context, q *store.Q, x Question) (askerOwner, toUser string, err error) {
	if x.AskedBy != nil && *x.AskedBy != "" {
		askerOwner, err = userHumanOwner(ctx, q, *x.AskedBy)
		if err != nil {
			return "", "", err
		}
	}
	return askerOwner, deref(x.ToUserID), nil
}

func (s *Service) questionNotifyUsers(ctx context.Context, q *store.Q, x Question) ([]string, error) {
	askerOwner, toUser, err := questionParties(ctx, q, x)
	if err != nil {
		return nil, err
	}
	return uniqueNonEmpty([]string{askerOwner, toUser}), nil
}

func isStandaloneQuestionEvent(e Event) bool {
	return e.IssueID == nil && e.PageID == nil && oneOf(e.Kind, "agent.asked", "agent.answered", "agent.passed_question", "agent.withdrew")
}

func noMailEvent(e Event) bool {
	return isStandaloneQuestionEvent(e) || e.Field == "ask_back" || strings.HasPrefix(e.Kind, "agent.asked_back")
}

func (s *Service) standaloneQuestionAudience(ctx context.Context, q *store.Q, questionID string) (map[string]bool, error) {
	if questionID == "" {
		return map[string]bool{}, nil
	}
	var row struct {
		ProjectID  *string `db:"project_id"`
		AskedBy    *string `db:"asked_by"`
		ToUserID   *string `db:"to_user"`
		AskerOwner *string `db:"asker_owner"`
	}
	err := q.Get(ctx, &row, `SELECT x.project_id, x.asked_by, x.to_user,
		CASE WHEN u.id IS NOT NULL THEN COALESCE(u.owner_id, m.owner_id, u.id) END AS asker_owner
		FROM questions x
		LEFT JOIN users u ON u.id = x.asked_by
		LEFT JOIN users m ON m.id = u.program_of
		WHERE x.id = ? AND x.issue_id IS NULL`, questionID)
	if store.NotFound(err) || (err == nil && row.ProjectID == nil) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	parties := uniqueNonEmpty([]string{deref(row.AskerOwner), deref(row.ToUserID)})
	if len(parties) == 0 {
		return map[string]bool{}, nil
	}
	var f filter
	f.add("p.id = ?", *row.ProjectID)
	f.in("wm.user_id", parties)
	f.add(levelSQL + " > 0")
	return userSet(ctx, q, `SELECT wm.user_id FROM projects p JOIN workspace_members wm ON wm.workspace_id = p.workspace_id WHERE `+f.String(), f.args...)
}

// isStandaloneQuestionParty reports whether a belongs to either human side of a
// standalone question (and is not confined to an outside issue).
func isStandaloneQuestionParty(ctx context.Context, q *store.Q, a Actor, x Question) (bool, error) {
	if a.UserID == "" || a.outsideConfined() || x.IssueID != nil || x.ProjectID == nil {
		return false, nil
	}
	callerOwner, err := userHumanOwner(ctx, q, firstNonEmpty(a.AgentID, a.UserID))
	if err != nil || callerOwner == "" {
		return false, err
	}
	askerOwner, toUser, err := questionParties(ctx, q, x)
	if err != nil {
		return false, err
	}
	return callerOwner == askerOwner || (toUser != "" && callerOwner == toUser), nil
}

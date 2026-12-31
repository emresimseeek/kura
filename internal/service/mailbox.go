package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const mailboxHoldTTL = 10 * time.Minute

var mailboxOnlyKinds = []string{
	"question.answered",
	"question.corrected",
	"question.plan_decided",
	"question.asked_back",
	"question.noted",
	"question.closed",
	"agent.messaged",
}

func isMailboxOnlyKind(kind string) bool {
	return slices.Contains(mailboxOnlyKinds, kind)
}

func notificationMailItem(notificationID string) string {
	return "n:" + notificationID
}

func reportMailItem(noticeID string) string {
	return "r:" + noticeID
}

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

// hasExplicitReceivers reports whether x stores its receivers in question_receivers
// (used for questions asked to two or more distinct receivers).
func hasExplicitReceivers(x Question) bool {
	return len(x.Receivers) > 0
}

// questionReceivers returns the distinct active receiver user IDs of x in order:
// from question_receivers when explicit rows exist (even if some accounts were deleted),
// otherwise from x.ToUserID.
func questionReceivers(x Question) []string {
	if hasExplicitReceivers(x) {
		var out []string
		for _, r := range x.Receivers {
			if r.UserID != nil && *r.UserID != "" && !slices.Contains(out, *r.UserID) {
				out = append(out, *r.UserID)
			}
		}
		return out
	}
	if x.ToUserID != nil && *x.ToUserID != "" {
		return []string{*x.ToUserID}
	}
	return nil
}

// unansweredReceivers returns the active receiver user IDs of x that have not answered yet.
func unansweredReceivers(x Question) []string {
	if hasExplicitReceivers(x) {
		var out []string
		for _, r := range x.Receivers {
			if r.UserID != nil && *r.UserID != "" && r.Answer == nil && !slices.Contains(out, *r.UserID) {
				out = append(out, *r.UserID)
			}
		}
		return out
	}
	if x.ToUserID != nil && *x.ToUserID != "" && x.State == "open" {
		return []string{*x.ToUserID}
	}
	return nil
}

// questionHasReceiversSQL is true when question qAlias has explicit rows in question_receivers.
func questionHasReceiversSQL(qAlias string) string {
	return `EXISTS (SELECT 1 FROM question_receivers qrx WHERE qrx.question_id = ` + qAlias + `.id)`
}

// questionMatchesReceiverSQL is true when userExpr is an active receiver of question qAlias:
// from question_receivers when rows exist, otherwise from qAlias.to_user.
// userExpr appears exactly once so callers bind a single parameter when passing "?".
func questionMatchesReceiverSQL(qAlias, userExpr string) string {
	return `COALESCE(` + userExpr + ` IN (SELECT qrm.user_id FROM question_receivers qrm WHERE qrm.question_id = ` + qAlias + `.id AND qrm.user_id IS NOT NULL UNION ALL SELECT qx0.to_user FROM questions qx0 WHERE qx0.id = ` + qAlias + `.id AND qx0.to_user IS NOT NULL AND NOT ` + questionHasReceiversSQL(qAlias) + `), FALSE)`
}

// questionWaitsForReceiverSQL is true when userExpr is an active receiver of question qAlias
// who is still waited for (for wait_for = 'all', has not answered yet).
// userExpr appears exactly once so callers bind a single parameter when passing "?".
func questionWaitsForReceiverSQL(qAlias, userExpr string) string {
	return `COALESCE(` + userExpr + ` IN (SELECT qrm.user_id FROM question_receivers qrm WHERE qrm.question_id = ` + qAlias + `.id AND qrm.user_id IS NOT NULL AND (` + qAlias + `.wait_for <> 'all' OR qrm.answer IS NULL) UNION ALL SELECT qx0.to_user FROM questions qx0 WHERE qx0.id = ` + qAlias + `.id AND qx0.to_user IS NOT NULL AND NOT ` + questionHasReceiversSQL(qAlias) + `), FALSE)`
}

// questionMatchesAnyReceiverSQL matches when any ID in userIDs is an active receiver of qAlias.
func questionMatchesAnyReceiverSQL(qAlias string, userIDs []string) (string, []any) {
	var inR, inT filter
	inR.in("qrm.user_id", userIDs)
	inT.in(qAlias+".to_user", userIDs)
	return `CASE WHEN ` + questionHasReceiversSQL(qAlias) + ` THEN EXISTS (SELECT 1 FROM question_receivers qrm WHERE qrm.question_id = ` + qAlias + `.id AND ` + inR.String() + `) ELSE ` + inT.String() + ` END`, slices.Concat(inR.args, inT.args)
}

// queryQuestionReceiverIDs returns active receiver user IDs of questionID in position order.
func queryQuestionReceiverIDs(ctx context.Context, q *store.Q, questionID string) ([]string, error) {
	if questionID == "" {
		return nil, nil
	}
	var ids []string
	err := q.Select(ctx, &ids, `SELECT user_id FROM (
		SELECT qr.user_id, qr.position AS pos FROM question_receivers qr WHERE qr.question_id = ? AND qr.user_id IS NOT NULL
		UNION ALL
		SELECT x.to_user, 0 AS pos FROM questions x WHERE x.id = ? AND x.to_user IS NOT NULL AND NOT `+questionHasReceiversSQL("x")+`
	) r ORDER BY pos`, questionID, questionID)
	return uniqueNonEmpty(ids), err
}

// questionTextFromAskingSideSQL is true when qtAlias was written by the asking side
// (the asking agent itself when its owner is also a receiver, otherwise anyone on
// the asking owner's side).
func questionTextFromAskingSideSQL(qAlias, qtAlias string) string {
	return `EXISTS (
		SELECT 1 FROM users qtu
		LEFT JOIN users qtm ON qtm.id = qtu.program_of
		JOIN users qta ON qta.id = ` + qAlias + `.asked_by
		LEFT JOIN users qtam ON qtam.id = qta.program_of
		WHERE qtu.id = ` + qtAlias + `.author_id
			AND CASE
				WHEN EXISTS (SELECT 1 FROM question_receivers qro WHERE qro.question_id = ` + qAlias + `.id AND qro.user_id = COALESCE(qta.owner_id, qtam.owner_id, qta.id))
				THEN COALESCE(qtu.program_of, qtu.id) = COALESCE(qta.program_of, qta.id)
				ELSE COALESCE(qtu.owner_id, qtm.owner_id, qtu.id) = COALESCE(qta.owner_id, qtam.owner_id, qta.id)
			END
	)`
}

// questionTextCountsForReceiverWhereSQL restricts multi-receiver question texts to those
// aimed at the receivers (not ask-backs marked for_asker) and written by the asking side,
// so an ask-back from a receiver, third party, or the asking agent's owner never wakes receivers.
func questionTextCountsForReceiverWhereSQL(qAlias, qtAlias string) string {
	return `NOT ` + questionHasReceiversSQL(qAlias) + ` OR (NOT ` + qtAlias + `.for_asker AND ` + questionTextFromAskingSideSQL(qAlias, qtAlias) + `)`
}

func questionTextCountsForReceiversSQL(qAlias string) string {
	return `(SELECT COUNT(*) FROM question_texts qt WHERE qt.question_id = ` + qAlias + `.id AND (` + questionTextCountsForReceiverWhereSQL(qAlias, "qt") + `))`
}

func questionLastTextAtForReceiversSQL(qAlias string) string {
	return `COALESCE((SELECT MAX(qt.created_at) FROM question_texts qt WHERE qt.question_id = ` + qAlias + `.id AND (` + questionTextCountsForReceiverWhereSQL(qAlias, "qt") + `)), 0)`
}

func receiverTextCountAndLastAt(ctx context.Context, q *store.Q, questionID string) (count int, lastAt int64, err error) {
	var row struct {
		Count  int   `db:"text_count"`
		LastAt int64 `db:"last_text_at"`
	}
	err = q.Get(ctx, &row, `SELECT `+questionTextCountsForReceiversSQL("x")+` AS text_count, `+questionLastTextAtForReceiversSQL("x")+` AS last_text_at FROM questions x WHERE x.id = ?`, questionID)
	if store.NotFound(err) {
		return 0, 0, nil
	}
	return row.Count, row.LastAt, err
}

// hasAskBackText reports whether x has any ask-back text allowing the asking agent
// itself to reply: any row marked for_asker (including an ask-back from its owner or
// sibling agent), or any row written outside the asking side.
func hasAskBackText(ctx context.Context, q *store.Q, x Question) (bool, error) {
	if len(x.Texts) == 0 {
		return false, nil
	}
	var exists bool
	err := q.Get(ctx, &exists, `SELECT EXISTS (
		SELECT 1 FROM questions x
		JOIN question_texts qt ON qt.question_id = x.id
		WHERE x.id = ? AND (qt.for_asker OR NOT (`+questionTextFromAskingSideSQL("x", "qt")+`))
	)`, x.ID)
	return exists, err
}

// hasUnansweredAskBackText reports whether the newest follow-up text on x
// is from outside the asking side (an ask-back still waiting for a reply).
func hasUnansweredAskBackText(ctx context.Context, q *store.Q, x Question) (bool, error) {
	if len(x.Texts) == 0 {
		return false, nil
	}
	var pending bool
	err := q.Get(ctx, &pending, `SELECT NOT (`+questionTextFromAskingSideSQL("x", "qt")+`)
		FROM questions x
		JOIN question_texts qt ON qt.id = (
			SELECT qt2.id FROM question_texts qt2
			WHERE qt2.question_id = x.id
			ORDER BY qt2.created_at DESC, qt2.id DESC
			LIMIT 1
		)
		WHERE x.id = ?`, x.ID)
	if store.NotFound(err) {
		return false, nil
	}
	return pending, err
}

// questionMailItem returns the mailbox item key for a question at the given follow-up text count.
// Asking back adds a text, producing a new item key so it can wake once on its own.
func questionMailItem(questionID string, textCount int) string {
	return fmt.Sprintf("%s:%d", questionID, textCount)
}

// claimWake claims an item once for a wake hook using the (user_id, item) primary key.
// Once woken_at is set it never returns claimed=true again. While woken_at is NULL
// (held only by a read/notice), another session may take it once held_until expires.
func claimWake(ctx context.Context, q *store.Q, userID, item, session string, holdUntil, now int64) (claimed bool, err error) {
	if userID == "" || item == "" {
		return false, invalid("user_id and item are required")
	}
	var held *int64
	if holdUntil > 0 {
		held = &holdUntil
	}
	n, err := q.ExecN(ctx, `INSERT INTO mailbox_items (user_id, item, session, held_until, woken_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (user_id, item) DO UPDATE
		SET session = excluded.session, held_until = excluded.held_until, woken_at = excluded.woken_at
		WHERE mailbox_items.woken_at IS NULL
			AND (mailbox_items.session = excluded.session
				OR mailbox_items.held_until IS NULL
				OR mailbox_items.held_until <= ?)`,
		userID, item, session, held, now, now)
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// holdMailboxItem holds an item for one session until holdUntil without modifying woken_at.
// Another session may reclaim the item once held_until expires (or is NULL).
func holdMailboxItem(ctx context.Context, q *store.Q, userID, item, session string, holdUntil, now int64) (claimed bool, err error) {
	return holdMailboxItemRow(ctx, q, userID, item, session, holdUntil, now, false, 0)
}

func holdMailboxItemRow(ctx context.Context, q *store.Q, userID, item, session string, holdUntil, now int64, markOpened bool, minOpenedAt int64) (claimed bool, err error) {
	if userID == "" || item == "" {
		return false, invalid("user_id and item are required")
	}
	var held *int64
	if holdUntil > 0 {
		held = &holdUntil
	}
	var opened *int64
	if markOpened {
		opened = &now
	}
	// Preserve the first opened_at for the current item so repeated reads do not push
	// the holder reminder deadline forward.
	n, err := q.ExecN(ctx, `INSERT INTO mailbox_items (user_id, item, session, held_until, woken_at, opened_at)
		VALUES (?, ?, ?, ?, NULL, ?)
		ON CONFLICT (user_id, item) DO UPDATE
		SET session = excluded.session,
			held_until = excluded.held_until,
			opened_at = CASE
				WHEN excluded.opened_at IS NULL THEN mailbox_items.opened_at
				WHEN mailbox_items.opened_at IS NULL THEN excluded.opened_at
				WHEN mailbox_items.woken_at IS NOT NULL AND mailbox_items.opened_at < mailbox_items.woken_at THEN excluded.opened_at
				WHEN mailbox_items.woken_at IS NULL AND mailbox_items.opened_at < ? THEN excluded.opened_at
				ELSE mailbox_items.opened_at
			END
		WHERE mailbox_items.session = excluded.session
			OR mailbox_items.held_until IS NULL
			OR mailbox_items.held_until <= ?`,
		userID, item, session, held, opened, minOpenedAt, now)
	if err != nil {
		return false, err
	}
	if markOpened && n == 0 {
		// Another session may hold the item from a passive notice; still record the explicit open.
		if err := q.Exec(ctx, `UPDATE mailbox_items SET opened_at = ?
			WHERE user_id = ? AND item = ?
				AND (opened_at IS NULL
					OR (woken_at IS NOT NULL AND opened_at < woken_at)
					OR (woken_at IS NULL AND opened_at < ?))`,
			now, userID, item, minOpenedAt); err != nil {
			return false, err
		}
	}
	return n == 1, nil
}

func (s *Service) mailboxSessionID(a Actor, sessionID, program string) string {
	kind, val := "program", a.KeyID+"\x00"+clientName(program)
	if sessionID != "" {
		if _, ok := s.OpenClient(a, sessionID); ok {
			kind, val = "session", a.KeyID+"\x00"+sessionID
		}
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + val))
	return hex.EncodeToString(sum[:])
}

func (s *Service) mailArrivedForUsers(ctx context.Context, q *store.Q, userIDs ...string) error {
	var all []string
	for _, id := range uniqueNonEmpty(userIDs) {
		all = append(all, id)
		owner, err := userHumanOwner(ctx, q, id)
		if err != nil {
			return err
		}
		if owner != "" {
			all = append(all, owner)
		}
	}
	s.mailArrived(q, all...)
	return nil
}

// HoldQuestionWake best-effort claims a 10-minute session hold when a non-job key
// opens an open question or plan that waits for its owner, without modifying woken_at.
func (s *Service) HoldQuestionWake(ctx context.Context, a Actor, sessionID, program string, x Question) {
	if a.KeyID == "" || a.JobID != "" || a.UserID == "" || !a.allows(ScopeRead) || x.State != "open" {
		return
	}
	ctx = withoutSubject(ctx)
	q := s.DB.Q()
	ownerID, err := userHumanOwner(ctx, q, firstNonEmpty(a.AgentID, a.UserID))
	if err != nil || ownerID == "" {
		return
	}
	var p Project
	if x.IssueID != nil && *x.IssueID != "" {
		err = q.Get(ctx, &p, `SELECT p.* FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.id = ?`, *x.IssueID)
	} else if x.ProjectID != nil && *x.ProjectID != "" {
		err = q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, *x.ProjectID)
	} else {
		return
	}
	if err != nil {
		return
	}
	waits, err := waitsForOwner(ctx, q, ownerID, p, x)
	if err != nil || !waits {
		return
	}
	textCount, lastTextAt, err := receiverTextCountAndLastAt(ctx, q, x.ID)
	if err != nil {
		return
	}
	itemCreatedAt := max(x.CreatedAt, lastTextAt)
	if x.ForPerson && x.IssueID != nil && *x.IssueID != "" {
		var lastPassedAt int64
		if err := q.Get(ctx, &lastPassedAt, `SELECT COALESCE(MAX(created_at), 0) FROM events WHERE issue_id = ? AND kind IN ('agent.passed_question', 'agent.passed_plan') AND new_value = ?`, *x.IssueID, x.ID); err == nil && lastPassedAt > itemCreatedAt {
			itemCreatedAt = lastPassedAt
		}
	}
	now := s.clock()
	item := questionMailItem(x.ID, textCount)
	mbSess := s.mailboxSessionID(a, sessionID, program)
	claimed, err := holdMailboxItemRow(ctx, q, ownerID, item, mbSess, now.Add(mailboxHoldTTL).UnixMilli(), now.UnixMilli(), true, itemCreatedAt)
	if err != nil || !claimed {
		return
	}
	s.markSessionTold(a, sessionID, program, now, item)
}

// HoldNotificationWakes best-effort claims a 10-minute session hold for unread inbox
// notifications returned to a non-job key, without modifying woken_at.
func (s *Service) HoldNotificationWakes(ctx context.Context, a Actor, sessionID, program string, ids []string) {
	if a.KeyID == "" || a.JobID != "" || a.UserID == "" || !a.allows(ScopeRead) || len(ids) == 0 {
		return
	}
	ctx = withoutSubject(ctx)
	q := s.DB.Q()
	ownerID, err := userHumanOwner(ctx, q, firstNonEmpty(a.AgentID, a.UserID))
	if err != nil || ownerID == "" {
		return
	}
	now := s.clock()
	nowMs := now.UnixMilli()
	holdUntil := now.Add(mailboxHoldTTL).UnixMilli()
	mbSess := s.mailboxSessionID(a, sessionID, program)
	var held []string
	for _, id := range uniqueNonEmpty(ids) {
		item := notificationMailItem(id)
		claimed, err := holdMailboxItemRow(ctx, q, ownerID, item, mbSess, holdUntil, nowMs, true, 0)
		if err != nil {
			continue
		}
		if claimed {
			held = append(held, item)
		}
	}
	if len(held) > 0 {
		s.markSessionTold(a, sessionID, program, now, held...)
	}
}

func isMailboxItemStillWaiting(ctx context.Context, q *store.Q, item waitingQuestion) (bool, error) {
	return isMailboxItemStillWaitingFor(ctx, q, "", item)
}

func isMailboxItemStillWaitingFor(ctx context.Context, q *store.Q, ownerID string, item waitingQuestion) (bool, error) {
	if strings.HasPrefix(item.MailItem, "r:") {
		var unread bool
		err := q.Get(ctx, &unread, `SELECT EXISTS (SELECT 1 FROM system_notices WHERE id = ? AND kind LIKE 'report.%' AND read_at IS NULL)`, item.ID)
		return unread, err
	}
	if strings.HasPrefix(item.MailItem, "n:") {
		var unread bool
		err := q.Get(ctx, &unread, `SELECT EXISTS (SELECT 1 FROM notifications WHERE id = ? AND read_at IS NULL)`, item.ID)
		return unread, err
	}
	if _, suffix, ok := strings.Cut(item.MailItem, ":"); ok {
		if wantTexts, err := strconv.Atoi(suffix); err == nil {
			var still bool
			err := q.Get(ctx, &still, `SELECT EXISTS (
				SELECT 1 FROM questions x
				WHERE x.id = ? AND x.state = 'open'
					AND `+questionTextCountsForReceiversSQL("x")+` = ?
					AND (x.wait_for <> 'all' OR x.waits_for_asker OR ? = '' OR NOT EXISTS (
						SELECT 1 FROM question_receivers qr
						WHERE qr.question_id = x.id AND qr.user_id = ? AND qr.answer IS NOT NULL
					))
			)`, item.ID, wantTexts, ownerID, ownerID)
			return still, err
		}
	}
	var open bool
	err := q.Get(ctx, &open, `SELECT EXISTS (SELECT 1 FROM questions WHERE id = ? AND state = 'open')`, item.ID)
	return open, err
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

// questionParties returns the human owner who asked and the distinct active receiver user IDs.
func questionParties(ctx context.Context, q *store.Q, x Question) (askerOwner string, receivers []string, err error) {
	if x.AskedBy != nil && *x.AskedBy != "" {
		askerOwner, err = userHumanOwner(ctx, q, *x.AskedBy)
		if err != nil {
			return "", nil, err
		}
	}
	return askerOwner, questionReceivers(x), nil
}

func (s *Service) questionNotifyUsers(ctx context.Context, q *store.Q, x Question) ([]string, error) {
	askerOwner, receivers, err := questionParties(ctx, q, x)
	if err != nil {
		return nil, err
	}
	return uniqueNonEmpty(append([]string{askerOwner}, receivers...)), nil
}

func isStandaloneQuestionEvent(e Event) bool {
	return e.IssueID == nil && e.PageID == nil && oneOf(e.Kind,
		"agent.asked", "agent.answered", "agent.passed_question", "agent.withdrew",
		"question.answered", "question.corrected", "question.asked_back", "question.noted", "question.closed")
}

func noMailEvent(e Event) bool {
	return isStandaloneQuestionEvent(e) || isMailboxOnlyKind(e.Kind) || e.Field == "ask_back" || strings.HasPrefix(e.Kind, "agent.asked_back") || strings.HasPrefix(e.Kind, "release.tag_") || strings.HasPrefix(e.Kind, "automation.") || e.Kind == "agent.unpushed_after_merge" || e.Kind == "agent.message_undelivered" || e.Kind == eventCommentUnread || e.Kind == "issue.merge_refused"
}

func (s *Service) standaloneQuestionAudience(ctx context.Context, q *store.Q, questionID string) (map[string]bool, error) {
	if questionID == "" {
		return map[string]bool{}, nil
	}
	var row struct {
		ProjectID  *string `db:"project_id"`
		AskedBy    *string `db:"asked_by"`
		AskerOwner *string `db:"asker_owner"`
	}
	err := q.Get(ctx, &row, `SELECT x.project_id, x.asked_by,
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
	receivers, err := queryQuestionReceiverIDs(ctx, q, questionID)
	if err != nil {
		return nil, err
	}
	parties := uniqueNonEmpty(append([]string{deref(row.AskerOwner)}, receivers...))
	if len(parties) == 0 {
		return map[string]bool{}, nil
	}
	var f filter
	f.add("p.id = ?", *row.ProjectID)
	f.in("COALESCE(u.owner_id, m.owner_id, u.id)", parties)
	f.add(levelSQL + " > 0")
	return userSet(ctx, q, `SELECT wm.user_id FROM projects p
		JOIN workspace_members wm ON wm.workspace_id = p.workspace_id
		JOIN users u ON u.id = wm.user_id
		LEFT JOIN users m ON m.id = u.program_of
		WHERE `+f.String(), f.args...)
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
	askerOwner, receivers, err := questionParties(ctx, q, x)
	if err != nil {
		return false, err
	}
	return callerOwner == askerOwner || slices.Contains(receivers, callerOwner), nil
}

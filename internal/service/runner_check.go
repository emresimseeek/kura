package service

import (
	"context"
	"net/http"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	checkRequestCooldown = time.Minute
	checkRequestLifetime = 10 * time.Minute
)

// CheckRunner records a one-shot program check request for an online runner owned by a.
func (s *Service) CheckRunner(ctx context.Context, a Actor, id string) (Runner, error) {
	var out Runner
	if err := a.Person(); err != nil {
		return out, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "runners", id); err != nil {
			return err
		}
		r, err := s.loadRunner(ctx, q, id)
		if err != nil {
			return err
		}
		if r.UserID != a.UserID {
			return errNotFound
		}
		if !r.Online {
			return fail(http.StatusConflict, "wrong_state", "This runner is offline; start it before checking its programs")
		}
		now := s.clock().UnixMilli()
		if r.CheckRequestedAt != nil && now-*r.CheckRequestedAt < checkRequestCooldown.Milliseconds() {
			return fail(http.StatusTooManyRequests, "rate_limited", "A program check was requested less than a minute ago. Wait a minute and try again.")
		}
		reqID := store.NewID()
		if err := q.Exec(ctx, `UPDATE runners SET check_request_id = ?, check_requested_at = ?, check_sent_seq = 0 WHERE id = ?`, reqID, now, id); err != nil {
			return err
		}
		r.CheckRequestID = reqID
		r.CheckRequestedAt = &now
		r.CheckSentSeq = 0
		r.fill(now)
		out = r
		s.wakeRunners(q, id)
		return s.audit(ctx, q, a, "runner.check_requested", "runner", id, map[string]any{"check_request_id": reqID})
	})
	return out, err
}

// preparePollCheck decides whether this poll should deliver a pending program check request,
// clearing requests that have expired (10 min) or were already delivered on an earlier poll.
func preparePollCheck(ctx context.Context, q *store.Q, runner Runner, seq, now int64) (string, error) {
	if runner.CheckRequestID == "" {
		return "", nil
	}
	expired := runner.CheckRequestedAt == nil || now-*runner.CheckRequestedAt >= checkRequestLifetime.Milliseconds()
	alreadyDelivered := runner.CheckSentSeq > 0 && runner.CheckSentSeq < seq
	if expired || alreadyDelivered {
		if err := q.Exec(ctx, `UPDATE runners SET check_request_id = '', check_sent_seq = 0 WHERE id = ?`, runner.ID); err != nil {
			return "", err
		}
		return "", nil
	}
	return runner.CheckRequestID, nil
}

// markPollCheckSent records which poll sequence received checkID so the next poll clears it.
// If a newer poll superseded seq while pollStep ran, stale is returned true and nothing changes.
func (s *Service) markPollCheckSent(ctx context.Context, runnerID, checkID string, seq int64) (bool, error) {
	stale := false
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "runners", runnerID); err != nil {
			return err
		}
		var cur struct {
			PollSeq        int64  `db:"poll_seq"`
			CheckRequestID string `db:"check_request_id"`
		}
		if err := q.Get(ctx, &cur, `SELECT poll_seq, check_request_id FROM runners WHERE id = ?`, runnerID); store.NotFound(err) {
			stale = true
			return nil
		} else if err != nil {
			return err
		}
		if cur.PollSeq != seq {
			stale = true
			return nil
		}
		if cur.CheckRequestID == checkID {
			return q.Exec(ctx, `UPDATE runners SET check_sent_seq = ? WHERE id = ?`, seq, runnerID)
		}
		return nil
	})
	return stale, err
}

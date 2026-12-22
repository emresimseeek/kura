package service

import (
	"context"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	// awayAfter is how long somebody did nothing when they were away.
	awayAfter = 4 * time.Hour
	oneDay    = 24 * time.Hour
)

// Visit notes that a person is at the web app now. Only the report for that person uses it.
func (s *Service) Visit(ctx context.Context, a Actor, workspaceID string) error {
	if err := a.Person(); err != nil {
		return err
	}
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return err
	}
	// One statement, because two devices can send this at once. The later time counts.
	return q.Exec(ctx, `INSERT INTO visits (user_id, workspace_id, active_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id, workspace_id) DO UPDATE SET
			away_from = CASE WHEN excluded.active_at - visits.active_at >= ? THEN visits.active_at ELSE visits.away_from END,
			active_at = CASE WHEN excluded.active_at > visits.active_at THEN excluded.active_at ELSE visits.active_at END`,
		a.UserID, workspaceID, s.clock().UnixMilli(), awayAfter.Milliseconds())
}

// lastVisit is the time from which a report for the caller begins.
func lastVisit(ctx context.Context, q *store.Q, a Actor, workspaceID string, now time.Time) (int64, error) {
	var visit struct {
		ActiveAt *int64 `db:"active_at"`
		AwayFrom *int64 `db:"away_from"`
	}
	// A program has no last visit, and does not learn that of a person.
	if a.Person() == nil {
		err := q.Get(ctx, &visit, `SELECT active_at, away_from FROM visits WHERE user_id = ? AND workspace_id = ?`, a.UserID, workspaceID)
		if store.NotFound(err) {
			return awayFrom(now, nil, nil), nil
		} else if err != nil {
			return 0, err
		}
	}
	return awayFrom(now, visit.ActiveAt, visit.AwayFrom), nil
}

// awayFrom is since when somebody was away, the last time they were. activeAt is when they
// last did something, and awayFrom when they had done so before that absence. It does not
// matter whether the visit that ends one was noted already.
func awayFrom(now time.Time, activeAt, awayFrom *int64) int64 {
	switch {
	case activeAt != nil && now.UnixMilli()-*activeAt >= awayAfter.Milliseconds():
		return *activeAt
	case awayFrom != nil:
		return *awayFrom
	}
	return now.Add(-oneDay).UnixMilli()
}

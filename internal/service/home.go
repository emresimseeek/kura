package service

import (
	"context"
	"time"
)

// Home is what the start page of a workspace shows the caller.
type Home struct {
	WeekFrom string     `json:"week_from"`
	WeekTo   string     `json:"week_to"`
	ThisWeek []Issue    `json:"this_week"`
	Next     []Issue    `json:"next"`
	Activity []Activity `json:"activity"`
}

var weekStarts = map[string]time.Weekday{"monday": time.Monday, "sunday": time.Sunday, "saturday": time.Saturday}

// Home lists the caller's open issues, those of this week first, and the latest
// activity. Today and the week are those of the caller's time zone.
func (s *Service) Home(ctx context.Context, a Actor, workspaceID string) (Home, error) {
	var out Home
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return out, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return out, err
	}
	var u User
	if err := q.Get(ctx, &u, `SELECT * FROM users WHERE id = ?`, a.UserID); err != nil {
		return out, orNotFound(err)
	}
	zone := location(u.TimeZone)
	now := time.Now().In(zone)
	first := weekOf(now, weekStarts[u.WeekStart])
	today := now.Format(time.DateOnly)
	out.WeekFrom, out.WeekTo = first.Format(time.DateOnly), first.AddDate(0, 0, 6).Format(time.DateOnly)

	// The assignee index narrows this to the caller's issues.
	var mine filter
	mine.add("i.assignee_id = ? AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL AND p.archived_at IS NULL", a.UserID)
	mine.in("i.project_id", visible)
	if err := s.outsideIssueFilter(ctx, q, a, &mine, "i.id"); err != nil {
		return out, err
	}
	// Without a date a comparison is unknown, which counts as not in the week.
	const inWeek = "COALESCE(i.due_date < ? OR i.due_date BETWEEN ? AND ? OR i.start_date BETWEEN ? AND ?, FALSE)"
	args := append(mine.args, today, out.WeekFrom, out.WeekTo, out.WeekFrom, out.WeekTo)
	const byDue = "CASE WHEN i.due_date IS NULL THEN 1 ELSE 0 END, i.due_date"

	if out.ThisWeek, err = selectIssues(ctx, q, "WHERE "+mine.String()+" AND "+inWeek+" ORDER BY "+byDue+", i.rank, i.id LIMIT 50", args...); err != nil {
		return out, err
	}
	if out.Next, err = selectIssues(ctx, q, "JOIN statuses st ON st.id = i.status_id WHERE "+mine.String()+" AND NOT "+inWeek+`
		ORDER BY CASE st.category WHEN 'in_progress' THEN 0 WHEN 'todo' THEN 1 ELSE 2 END, `+byDue+`,
		CASE i.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 WHEN 'low' THEN 3 ELSE 4 END, i.rank, i.id LIMIT 10`, args...); err != nil {
		return out, err
	}
	for _, list := range [][]Issue{out.ThisWeek, out.Next} {
		if err := s.forCaller(ctx, q, a, list); err != nil {
			return out, err
		}
	}
	out.Activity, err = s.Activity(ctx, a, workspaceID, ActivityQuery{Limit: 20})
	return out, err
}

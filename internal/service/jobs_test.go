package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func explainPlan(t *testing.T, e *env, query string, args ...any) string {
	t.Helper()
	if e.DB.Dialect == store.Postgres {
		var lines []string
		e.ok(e.DB.Q().Select(t.Context(), &lines, "EXPLAIN "+query, args...))
		return strings.Join(lines, "\n")
	}
	var steps []struct {
		ID      int    `db:"id"`
		Parent  int    `db:"parent"`
		NotUsed int    `db:"notused"`
		Detail  string `db:"detail"`
	}
	e.ok(e.DB.Q().Select(t.Context(), &steps, "EXPLAIN QUERY PLAN "+query, args...))
	var b strings.Builder
	for _, s := range steps {
		fmt.Fprintf(&b, "%d (parent %d): %s\n", s.ID, s.Parent, s.Detail)
	}
	return b.String()
}

func explainGenericPlan(t *testing.T, e *env, query string) string {
	t.Helper()
	var lines []string
	e.ok(e.DB.Q().Select(t.Context(), &lines, "EXPLAIN (GENERIC_PLAN) "+query))
	return strings.Join(lines, "\n")
}

func checkRemindDuePlan(t *testing.T, label, plan string) {
	t.Helper()
	t.Logf("%s plan:\n%s", label, plan)
	if !strings.Contains(plan, "events_issue") {
		t.Errorf("%s plan does not use events_issue:\n%s", label, plan)
	}
	if strings.Contains(plan, "Seq Scan on events") || strings.Contains(plan, "Seq Scan on notifications") ||
		strings.Contains(plan, "SCAN e") || strings.Contains(plan, "SCAN x") {
		t.Errorf("%s plan scans events or notifications sequentially:\n%s", label, plan)
	}
}

func TestRemindDueHasAnIndex(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		is := e.issue("Due", IssueInput{AssigneeID: &e.owner.UserID, DueDate: ptr(day(0))})
		if e.DB.Dialect == store.Postgres {
			e.sql(`INSERT INTO issues (id, project_id, number, title, status_id, type_id, assignee_id, due_date, rank, created_at, updated_at)
				SELECT 'i' || n, project_id, 1000 + n, 'Other', status_id, type_id, assignee_id, '2020-01-01', rank, created_at, updated_at
				FROM generate_series(1, 500) n, issues WHERE id = ?`, is.ID)
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, new_value, created_at)
				SELECT 'e' || n, ?, ?, 'i' || ((n - 1) % 500 + 1), 'system',
					CASE WHEN n % 100 = 0 THEN 'issue.due' WHEN n % 100 = 1 THEN 'issue.overdue' ELSE 'issue.updated' END,
					'2020-01-01', n
				FROM generate_series(1, 12500) n`, e.ws.ID, e.p.ID)
			e.sql(`INSERT INTO notifications (id, user_id, event_id, created_at)
				SELECT 'n' || n, ?, 'e' || n, n
				FROM generate_series(1, 5000) n`, e.owner.UserID)
			e.sql(`ANALYZE issues`)
			e.sql(`ANALYZE events`)
			e.sql(`ANALYZE notifications`)
		}
		checkRemindDuePlan(t, "custom", explainPlan(t, e, remindDueSQL, remindDueArgs(day(-4), day(2))...))
		if e.DB.Dialect == store.Postgres {
			checkRemindDuePlan(t, "generic", explainGenericPlan(t, e, remindDueSQL))
		}
	})
}

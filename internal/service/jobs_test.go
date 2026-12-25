package service

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jmoiron/sqlx"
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
	var dbName string
	e.ok(e.DB.Q().Get(t.Context(), &dbName, `SELECT current_database()`))
	u, err := url.Parse(os.Getenv("KURA_TEST_POSTGRES_URL"))
	e.ok(err)
	u.Path = "/" + dbName
	// pgx's extended query protocol refuses 0 args when the query has $1..$n (EXPLAIN GENERIC_PLAN);
	// PgConn.Exec sends it over the simple query protocol directly.
	conn, err := pgx.Connect(t.Context(), u.String())
	e.ok(err)
	defer conn.Close(t.Context())
	_, err = conn.Exec(t.Context(), "SET jit = off")
	e.ok(err)
	results, err := conn.PgConn().Exec(t.Context(), "EXPLAIN (GENERIC_PLAN) "+sqlx.Rebind(sqlx.DOLLAR, query)).ReadAll()
	e.ok(err)
	var lines []string
	for _, res := range results {
		e.ok(res.Err)
		for _, row := range res.Rows {
			lines = append(lines, string(row[0]))
		}
	}
	return strings.Join(lines, "\n")
}

func checkRemindDuePlan(t *testing.T, label, plan string) {
	t.Helper()
	t.Logf("%s plan:\n%s", label, plan)
	if !strings.Contains(plan, "events_issue") {
		t.Errorf("%s plan does not use events_issue:\n%s", label, plan)
	}
	if strings.Contains(plan, "Seq Scan on events") || strings.Contains(plan, "Seq Scan on notifications") ||
		strings.Contains(plan, "SCAN c") || strings.Contains(plan, "SCAN e") || strings.Contains(plan, "SCAN x") {
		t.Errorf("%s plan scans events or notifications sequentially:\n%s", label, plan)
	}
}

func TestRemindDueHasAnIndex(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		due := day(0)
		is := e.issue("Due", IssueInput{AssigneeID: &e.owner.UserID, DueDate: &due})
		if e.DB.Dialect == store.Postgres {
			e.sql(`INSERT INTO issues (id, project_id, number, title, status_id, type_id, assignee_id, due_date, rank, created_at, updated_at)
				SELECT 'i' || n, project_id, 1000 + n, 'Other', status_id, type_id, assignee_id, ?, rank, created_at, updated_at
				FROM generate_series(1, 500) n, issues WHERE id = ?`, due, is.ID)
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, new_value, created_at)
				SELECT 'e' || n, ?, ?, 'i' || ((n - 1) % 500 + 1), 'system',
					CASE WHEN n % 100 = 0 THEN 'issue.due' WHEN n % 100 = 1 THEN 'issue.overdue' ELSE 'issue.updated' END,
					?, n
				FROM generate_series(1, 12500) n`, e.ws.ID, e.p.ID, due)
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

func TestRemindDueTwice(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		// 48h lead guarantees day(1) is inside [begin, end) even across UTC midnight.
		e.sql(`INSERT INTO notification_settings (user_id, due_reminder_minutes) VALUES (?, ?)`, e.owner.UserID, 48*60)
		e.issue("Due soon", IssueInput{AssigneeID: &e.owner.UserID, DueDate: ptr(day(1))})
		e.issue("Overdue", IssueInput{AssigneeID: &e.owner.UserID, DueDate: ptr(day(-1))})

		eventsBefore := e.count(`SELECT COUNT(*) FROM events`)
		notifsBefore := e.count(`SELECT COUNT(*) FROM notifications`)
		hooksBefore := e.count(`SELECT COUNT(*) FROM webhook_deliveries`)

		e.ok(e.RemindDue(ctx))
		eventsAfter := e.count(`SELECT COUNT(*) FROM events`)
		notifsAfter := e.count(`SELECT COUNT(*) FROM notifications`)
		hooksAfter := e.count(`SELECT COUNT(*) FROM webhook_deliveries`)
		if eventsAfter-eventsBefore != 2 || notifsAfter-notifsBefore != 2 || hooksAfter != hooksBefore {
			t.Fatalf("first run: events +%d, notifications +%d, deliveries +%d; want +2, +2, +0",
				eventsAfter-eventsBefore, notifsAfter-notifsBefore, hooksAfter-hooksBefore)
		}

		// A second run in the same window sends nothing and writes no events or notifications.
		e.ok(e.RemindDue(ctx))
		if ev, nf, hk := e.count(`SELECT COUNT(*) FROM events`), e.count(`SELECT COUNT(*) FROM notifications`), e.count(`SELECT COUNT(*) FROM webhook_deliveries`); ev != eventsAfter || nf != notifsAfter || hk != hooksAfter {
			t.Errorf("second run: events %d->%d, notifications %d->%d, deliveries %d->%d",
				eventsAfter, ev, notifsAfter, nf, hooksAfter, hk)
		}

		// Even if reminded_until has not advanced (retry after an error), remind deduplicates under the lock.
		e.sql(`UPDATE settings SET value = '0' WHERE key = 'reminded_until'`)
		e.ok(e.RemindDue(ctx))
		if ev, nf, hk := e.count(`SELECT COUNT(*) FROM events`), e.count(`SELECT COUNT(*) FROM notifications`), e.count(`SELECT COUNT(*) FROM webhook_deliveries`); ev != eventsAfter || nf != notifsAfter || hk != hooksAfter {
			t.Errorf("retry run: events %d->%d, notifications %d->%d, deliveries %d->%d",
				eventsAfter, ev, notifsAfter, nf, hooksAfter, hk)
		}
	})
}

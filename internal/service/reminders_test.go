package service

import (
	"strings"
	"testing"
	"time"
)

func TestClockIn(t *testing.T) {
	for _, tc := range []struct{ day, clock, zone, want string }{
		{"2027-03-02", "09:00", "Europe/Istanbul", "2027-03-02T06:00:00Z"},
		{"2027-03-02", "00:30", "Pacific/Kiritimati", "2027-03-01T10:30:00Z"},
		{"2027-03-01", "23:59", "America/New_York", "2027-03-02T04:59:00Z"},
		// Clocks go from 02:00 to 03:00, and in Beirut from 00:00 to 01:00.
		{"2027-03-28", "02:30", "Europe/Berlin", "2027-03-28T01:00:00Z"},
		{"2027-03-14", "02:01", "America/New_York", "2027-03-14T07:00:00Z"},
		{"2027-03-28", "00:15", "Asia/Beirut", "2027-03-27T22:00:00Z"},
		{"2027-03-28", "03:00", "Europe/Berlin", "2027-03-28T01:00:00Z"},
	} {
		if got := must(clockIn(tc.day, tc.clock, location(tc.zone)))(t); !got.Equal(moment(t, tc.want)) {
			t.Errorf("%s %s in %s is %s, want %s", tc.day, tc.clock, tc.zone, got.UTC(), tc.want)
		}
	}
	for _, bad := range [][2]string{{"2027-02-30", "09:00"}, {"tomorrow", "09:00"}, {"2027-03-02", "9:00"}, {"2027-03-02", "24:00"}, {"2027-03-02", ""}} {
		if _, err := clockIn(bad[0], bad[1], time.UTC); codeOf(err) != "invalid" {
			t.Errorf("%s %s: %v", bad[0], bad[1], err)
		}
	}
}

// inbox says what stands there, the newest first, with the notes of reminders.
func (e *env) inbox(a Actor, in NotificationQuery) string {
	e.t.Helper()
	var out []string
	for _, n := range must(e.Notifications(e.t.Context(), a, in))(e.t).Items {
		out = append(out, strings.TrimSpace(n.Event.Kind+" "+deref(n.Note)))
	}
	return strings.Join(out, ", ")
}

func (e *env) remind(a Actor, issue, day, note string) Reminder {
	e.t.Helper()
	return must(e.SetReminder(e.t.Context(), a, issue, "", ReminderInput{Date: day, Time: "09:00", Note: note}))(e.t)
}

func TestReminder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T22:30:00Z")
		e.Cfg.SMTPURL = "smtp://127.0.0.1:1"
		mia, ben := e.join("Mia Member", "member"), e.join("Ben Builder", "member")
		e.sql(`UPDATE users SET time_zone = 'Europe/Istanbul' WHERE id = ?`, mia.UserID)
		must(e.SetNotificationSettings(ctx, mia, NotificationSettingsInput{Email: ptr(true)}))(t)
		is := e.issue("Water the plants", IssueInput{})
		events := e.count(`SELECT COUNT(*) FROM events`)

		// In Istanbul it is the 2nd already.
		e.refused(skip(e.SetReminder(ctx, mia, is.ID, "", ReminderInput{Date: "2027-03-02", Time: "01:30"})), "invalid")
		e.refused(skip(e.SetReminder(ctx, mia, is.ID, "", ReminderInput{Date: "2029-03-03", Time: "09:00"})), "invalid")
		must(e.SetReminder(ctx, mia, is.ID, "", ReminderInput{Date: "2027-03-02", Time: "01:31"}))(t)
		first := e.remind(mia, is.ID, "2027-03-03", "Old")
		r := e.remind(mia, is.Key, "2027-03-04", " The\nblue ones ")
		if want := moment(t, "2027-03-04T06:00:00Z"); r.ID != first.ID || r.RemindAt != want.UnixMilli() || r.Note != "The blue ones" || deref(r.IssueID) != is.ID {
			t.Errorf("the reminder is %+v", r)
		}
		due := time.UnixMilli(r.RemindAt)
		e.ok(e.TellReminders(ctx, due.Add(-time.Millisecond)))
		// What is still to come is nobody's business, and "all" leaves it alone.
		e.ok(e.MarkNotifications(ctx, mia, nil, true, true))
		e.ok(e.DeleteNotifications(ctx, mia, nil, false, true))
		e.ok(e.DeleteNotifications(ctx, mia, []string{r.ID}, false, false))
		if got := must(e.Reminders(ctx, mia))(t); len(got) != 1 || got[0].ID != r.ID || e.inbox(mia, NotificationQuery{}) != "" {
			t.Errorf("before its time: %+v and %q", got, e.inbox(mia, NotificationQuery{}))
		}

		// The server was off, and then two look at the same time.
		late := due.Add(3 * time.Hour)
		done := make(chan error)
		for range 2 {
			go func() { done <- e.TellReminders(ctx, late) }()
		}
		e.ok(<-done)
		e.ok(<-done)
		list := must(e.Notifications(ctx, mia, NotificationQuery{}))(t)
		if len(list.Items) != 1 || list.Unread != 1 {
			t.Fatalf("the inbox has %+v", list)
		}
		n := list.Items[0]
		if n.ID == r.ID || n.Key != is.Key || n.Title != is.Title || deref(n.Note) != "The blue ones" || deref(n.StatusID) != is.StatusID ||
			n.CreatedAt != late.UnixMilli() || n.Event.CreatedAt != r.RemindAt || n.Event.Kind != "reminder" || n.Event.WorkspaceID != e.ws.ID || n.Actor != nil {
			t.Errorf("the entry is %+v", n)
		}
		mails := e.mails()
		if len(mails) != 1 || mails[0].To != "mia-member@example.com" || mails[0].Subject != is.Key+" "+is.Title || !strings.Contains(mails[0].Text, "\nThe blue ones\n") || !strings.Contains(mails[0].Text, "/i/"+is.ID) {
			t.Errorf("mails: %+v", mails)
		}

		// Nobody else knows of it: no other person, no key, no history.
		for name, a := range map[string]Actor{"another person": ben, "the owner": e.owner, "a key of the person": e.key(mia, "", nil)} {
			if got := must(e.Notifications(ctx, a, NotificationQuery{}))(t); got.Unread != 0 || len(got.Items) != 0 {
				t.Errorf("%s sees %+v", name, got)
			}
		}
		e.refused(skip(e.Reminders(ctx, e.key(mia, "", nil))), "session_required")
		if got := e.count(`SELECT COUNT(*) FROM events`); got != events {
			t.Errorf("%d events came from reminders", got-events)
		}

		// A filter for a kind or another workspace leaves it out.
		other := must(e.CreateWorkspace(ctx, mia, WorkspaceInput{Name: ptr("Elsewhere")}))(t)
		for _, in := range []NotificationQuery{{Kind: []string{"due"}}, {WorkspaceID: other.ID}, {Before: n.ID}} {
			if got := e.inbox(mia, in); got != "" {
				t.Errorf("%+v finds %q", in, got)
			}
		}
		// The next one is one of its own, and this one is read and deleted like the others.
		e.remind(mia, is.ID, "2027-04-01", "Again")
		e.ok(e.MarkNotifications(ctx, mia, []string{n.ID}, false, true))
		if got := must(e.Notifications(ctx, mia, NotificationQuery{}))(t); got.Unread != 0 || len(got.Items) != 1 || got.Items[0].ReadAt == nil {
			t.Errorf("after reading: %+v", got)
		}
		e.ok(e.DeleteNotifications(ctx, mia, nil, true, false))
		if got := e.inbox(mia, NotificationQuery{}); got != "" || len(must(e.Reminders(ctx, mia))(t)) != 1 {
			t.Errorf("after deleting: %q", got)
		}
		e.ok(e.DropReminder(ctx, mia, is.ID, ""))
		e.ok(e.DropReminder(ctx, mia, is.ID, ""))
		if n := e.count(`SELECT COUNT(*) FROM reminders`); n != 0 {
			t.Errorf("%d are left", n)
		}
	})
}

// What cannot be read at that time is not told.
func TestReminderOfTheUnreadable(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T10:00:00Z")
		mia := e.join("Mia Member", "member")
		trashed, hidden := e.issue("Trashed", IssueInput{}), must(e.CreateIssue(ctx, e.owner, e.project("Vault", "VLT").ID, IssueInput{Title: ptr("Hidden")}))(t)
		page := must(e.CreatePage(ctx, e.owner, e.space(""), NewPageInput{Title: "Page"}))(t)
		e.remind(mia, trashed.ID, "2027-03-02", "trash")
		e.remind(mia, hidden.ID, "2027-03-02", "secret")
		must(e.SetReminder(ctx, mia, "", page.ID, ReminderInput{Date: "2027-03-03", Time: "09:00", Note: "page"}))(t)
		e.ok(e.DeleteIssue(ctx, e.owner, trashed.ID, false))
		must(e.UpdateProject(ctx, e.owner, hidden.ProjectID, ProjectInput{Visibility: ptr("private")}))(t)
		if got := must(e.Reminders(ctx, mia))(t); len(got) != 1 || deref(got[0].PageID) != page.ID {
			t.Errorf("to come are %+v", got)
		}
		at := moment(t, "2027-03-04T00:00:00Z")
		e.ok(e.TellReminders(ctx, at))
		if got := e.inbox(mia, NotificationQuery{}); got != "reminder page" {
			t.Errorf("the inbox has %q", got)
		}
		must(e.UpdateProject(ctx, e.owner, hidden.ProjectID, ProjectInput{Visibility: ptr("workspace")}))(t)
		must(e.RestoreIssue(ctx, e.owner, trashed.ID))(t)
		e.ok(e.TellReminders(ctx, at.Add(time.Minute)))
		if got := e.inbox(mia, NotificationQuery{Unread: true}); got != "reminder trash, reminder page" {
			t.Errorf("after it is restored the inbox has %q", got)
		}
		e.sql(`DELETE FROM workspace_members WHERE user_id = ?`, mia.UserID)
		if got := must(e.Notifications(ctx, mia, NotificationQuery{}))(t); got.Unread != 0 || len(got.Items) != 0 {
			t.Errorf("who left still sees %+v", got)
		}
	})
}

func TestTooManyReminders(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T10:00:00Z")
		last, one := e.issue("Last", IssueInput{}), e.issue("One", IssueInput{})
		e.remind(e.owner, last.ID, "2027-03-02", "")
		const numbers = `WITH RECURSIVE n (x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM n WHERE x < ?) `
		e.sql(numbers+`INSERT INTO issues (id, project_id, number, title, status_id, type_id, rank, created_at, updated_at)
			SELECT 'copy-' || x, project_id, 1000 + x, title, status_id, type_id, rank, created_at, updated_at FROM n, issues WHERE id = ?`, maxReminders-1, one.ID)
		e.sql(numbers+`INSERT INTO reminders (id, user_id, issue_id, remind_at, created_at) SELECT 'r-' || x, ?, 'copy-' || x, 1, 1 FROM n`, maxReminders-1, e.owner.UserID)
		e.refused(skip(e.SetReminder(ctx, e.owner, one.ID, "", ReminderInput{Date: "2027-03-02", Time: "09:00"})), "invalid")
		e.remind(e.owner, last.ID, "2027-03-05", "")
	})
}

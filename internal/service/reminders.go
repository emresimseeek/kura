package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/mailer"
	"github.com/emresimseeek/kura/internal/store"
)

// Reminders: what a person wants to see again in the inbox, at a time of their choice.
// docs/api.md, "Search, inbox, live updates", has the rules.

// Reminder is one that is still to come. Once told it is an entry of the inbox. No key
// ever gets one, because the note is private.
type Reminder struct {
	ID       string  `db:"id" json:"id"`
	IssueID  *string `db:"issue_id" json:"issue_id"`
	PageID   *string `db:"page_id" json:"page_id" doc:"Exactly one of issue_id and page_id is set"`
	Note     string  `db:"note" json:"note"`
	RemindAt int64   `db:"remind_at" json:"remind_at"`
}

// ReminderInput has the day and time where the person lives.
type ReminderInput struct {
	Date string `json:"date" doc:"YYYY-MM-DD"`
	Time string `json:"time" doc:"HH:MM, from 00:00 to 23:59"`
	Note string `json:"note,omitempty" doc:"One line of up to 300 characters"`
}

const (
	maxReminders    = 200
	maxReminderNote = 300
	reminderYears   = 2
)

// clockIn is the moment when clocks in a zone show a day and time. When they skip it,
// because summer time begins, it is the next time that they show.
func clockIn(day, clock string, zone *time.Location) (time.Time, error) {
	if err := date("Date", day); err != nil {
		return time.Time{}, err
	}
	if _, err := time.Parse("15:04", clock); err != nil || len(clock) != len("15:04") {
		return time.Time{}, invalid("Time must be like 09:00")
	}
	const layout = time.DateOnly + " 15:04"
	want := day + " " + clock
	at, err := time.ParseInLocation(layout, want, zone)
	if err != nil {
		return at, err
	}
	// For a time that is skipped it can be one before or after the change.
	begin, end := at.ZoneBounds()
	if got := at.Format(layout); got > want && !begin.IsZero() {
		return begin, nil
	} else if got < want && !end.IsZero() {
		return end, nil
	}
	return at, nil
}

// SetReminder reminds the caller of an issue or a page; the other one is empty. An open
// reminder for it is replaced.
func (s *Service) SetReminder(ctx context.Context, a Actor, issue, page string, in ReminderInput) (Reminder, error) {
	var out Reminder
	note, err := line("Note", in.Note, 0, maxReminderNote)
	if err != nil {
		return out, err
	}
	return out, s.DB.Tx(ctx, func(q *store.Q) error {
		c, err := s.target(ctx, q, a, issue, page, canRead)
		if err == nil {
			err = a.Person()
		}
		if err != nil {
			return err
		}
		zone, err := zoneOf(ctx, q, a)
		if err != nil {
			return err
		}
		at, err := clockIn(in.Date, in.Time, location(zone))
		if err != nil {
			return err
		}
		if now := s.clock(); at.Before(now.Add(time.Minute)) || at.After(now.AddDate(reminderYears, 0, 0)) {
			return invalid("A reminder comes a minute to two years from now")
		}
		// Two at the same time could both be the last one that there is room for.
		if err := q.Lock(ctx, "users", a.UserID); err != nil {
			return err
		}
		column, id := c.column()
		var others int
		if err := q.Get(ctx, &others, `SELECT COUNT(*) FROM reminders WHERE user_id = ? AND told_at IS NULL AND (`+column+` IS NULL OR `+column+` <> ?)`, a.UserID, id); err != nil {
			return err
		}
		if others >= maxReminders {
			return invalid("You have 200 reminders to come. Cancel some first")
		}
		if err := q.Get(ctx, &out, `INSERT INTO reminders (id, user_id, `+column+`, note, remind_at, created_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, `+column+`) WHERE told_at IS NULL DO UPDATE SET note = excluded.note, remind_at = excluded.remind_at
			RETURNING id, issue_id, page_id, note, remind_at`, store.NewID(), a.UserID, id, note, at.UnixMilli(), store.Now()); err != nil {
			return err
		}
		q.AfterCommit(func() { s.inboxChanged(a.UserID) })
		return nil
	})
}

// DropReminder takes the open reminder for an issue or a page back, if there is one.
func (s *Service) DropReminder(ctx context.Context, a Actor, issue, page string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		c, err := s.target(ctx, q, a, issue, page, canRead)
		if err == nil {
			err = a.Person()
		}
		if err != nil {
			return err
		}
		column, id := c.column()
		n, err := q.ExecN(ctx, `DELETE FROM reminders WHERE user_id = ? AND `+column+` = ? AND told_at IS NULL`, a.UserID, id)
		if err == nil && n > 0 {
			q.AfterCommit(func() { s.inboxChanged(a.UserID) })
		}
		return err
	})
}

// reminderJoins and reminderShown find what somebody is reminded of, as far as they can
// read it now. In the trash it waits until it is restored. The rows of the person's
// membership are missing where they are not in the workspace any more.
const (
	reminderJoins = `FROM reminders r
		LEFT JOIN issues i ON i.id = r.issue_id
		LEFT JOIN pages pg ON pg.id = r.page_id
		LEFT JOIN spaces sp ON sp.id = pg.space_id
		LEFT JOIN projects p ON p.id = COALESCE(i.project_id, sp.project_id)
		LEFT JOIN workspace_members wm ON wm.workspace_id = COALESCE(p.workspace_id, sp.workspace_id) AND wm.user_id = r.user_id`

	reminderReadable = `wm.user_id IS NOT NULL AND (` + subjectVisible + `)`
	reminderKept     = `COALESCE(i.deleted_at, pg.deleted_at) IS NULL`
)

// reminderFilter finds the reminders of a person that they can read.
func reminderFilter(userID, workspaceID string) filter {
	var f filter
	f.add("r.user_id = ?", userID)
	f.add(reminderReadable)
	f.add(reminderKept)
	if workspaceID != "" {
		f.add("wm.workspace_id = ?", workspaceID)
	}
	return f
}

// Reminders are the open ones of the caller, the next one first.
func (s *Service) Reminders(ctx context.Context, a Actor) ([]Reminder, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	f := reminderFilter(a.UserID, "")
	f.add("r.told_at IS NULL")
	var out []Reminder
	err := s.DB.Q().Select(ctx, &out, `SELECT r.id, r.issue_id, r.page_id, r.note, r.remind_at `+reminderJoins+`
		WHERE `+f.String()+` ORDER BY r.remind_at, r.id`, f.args...)
	return orEmpty(out), err
}

func unreadRemindersByWorkspace(ctx context.Context, q *store.Q, userID string) (map[string]int, error) {
	f := reminderFilter(userID, "")
	f.add("r.told_at IS NOT NULL AND r.read_at IS NULL")
	var rows []struct {
		WorkspaceID string `db:"workspace_id"`
		N           int    `db:"n"`
	}
	if err := q.Select(ctx, &rows, `SELECT wm.workspace_id, COUNT(*) AS n `+reminderJoins+` WHERE `+f.String()+` GROUP BY wm.workspace_id`, f.args...); err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		if r.N > 0 {
			out[r.WorkspaceID] = r.N
		}
	}
	return out, nil
}

// toldReminders are those that stand in the inbox. The time of the entry is when it came
// there, that of its event when it was meant to: the server can have been off then.
func toldReminders(ctx context.Context, q *store.Q, userID string, in NotificationQuery) ([]Notification, error) {
	f := reminderFilter(userID, in.WorkspaceID)
	f.add("r.told_at IS NOT NULL")
	if in.Unread {
		f.add("r.read_at IS NULL")
	}
	if in.Before != "" {
		f.add("r.id < ?", in.Before)
	}
	var rows []struct {
		Reminder
		WorkspaceID string  `db:"workspace_id"`
		ProjectID   *string `db:"project_id"`
		StatusID    *string `db:"status_id"`
		Title       string  `db:"title"`
		Key         string  `db:"subject_key"`
		ToldAt      int64   `db:"told_at"`
		ReadAt      *int64  `db:"read_at"`
	}
	if err := q.Select(ctx, &rows, `SELECT r.id, r.issue_id, r.page_id, r.note, r.remind_at, r.told_at, r.read_at, wm.workspace_id, p.id AS project_id, i.status_id,
		COALESCE(i.title, pg.title) AS title, COALESCE(p.key || '-' || i.number, '') AS subject_key `+reminderJoins+`
		WHERE `+f.String()+` ORDER BY r.id DESC LIMIT ?`, append(f.args, in.Limit)...); err != nil {
		return nil, err
	}
	out := make([]Notification, len(rows))
	for i, r := range rows {
		out[i] = Notification{ID: r.ID, Title: r.Title, Key: r.Key, ReadAt: r.ReadAt, CreatedAt: r.ToldAt, Note: optional(r.Note), StatusID: r.StatusID,
			Event: Event{ID: r.ID, WorkspaceID: r.WorkspaceID, ProjectID: r.ProjectID, IssueID: r.IssueID, PageID: r.PageID,
				Via: systemActor.Via, Kind: "reminder", CreatedAt: r.RemindAt}}
	}
	return out, nil
}

// TellReminders puts the reminders whose time has come into the inbox, and into the mail
// of those who want that. What is in the trash waits there.
func (s *Service) TellReminders(ctx context.Context, now time.Time) error {
	var ids []string
	if err := s.DB.Q().Select(ctx, &ids, `SELECT r.id `+reminderJoins+` WHERE r.told_at IS NULL AND r.remind_at <= ? AND `+reminderKept+` ORDER BY r.remind_at, r.id`, now.UnixMilli()); err != nil {
		return err
	}
	var failed error
	for _, id := range ids {
		if err := s.DB.Tx(ctx, func(q *store.Q) error { return s.tellReminder(ctx, q, id, now.UnixMilli()) }); err != nil {
			// One that fails does not keep the others waiting.
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func (s *Service) tellReminder(ctx context.Context, q *store.Q, id string, now int64) error {
	// Only one server gets it, and nobody one that its person has just put off.
	const due = ` WHERE id = ? AND told_at IS NULL AND remind_at <= ?`
	told := store.NewID()
	n, err := q.ExecN(ctx, `UPDATE reminders SET id = ?, told_at = ?`+due, told, now, id, now)
	if err != nil || n == 0 {
		return err
	}
	var r struct {
		Reminder
		UserID      string  `db:"user_id"`
		WorkspaceID *string `db:"workspace_id"`
		Title       string  `db:"title"`
		Key         string  `db:"subject_key"`
		Readable    bool    `db:"readable"`
	}
	if err := q.Get(ctx, &r, `SELECT r.id, r.issue_id, r.page_id, r.note, r.remind_at, r.user_id, wm.workspace_id,
		COALESCE(i.title, pg.title) AS title, COALESCE(p.key || '-' || i.number, '') AS subject_key, COALESCE(`+reminderReadable+`, FALSE) AS readable
		`+reminderJoins+` WHERE r.id = ?`, told); err != nil {
		return err
	}
	if !r.Readable {
		return q.Exec(ctx, `DELETE FROM reminders WHERE id = ?`, told)
	}
	q.AfterCommit(func() { s.inboxChanged(r.UserID) })
	people, err := recipients(ctx, q, deref(r.WorkspaceID), []string{r.UserID})
	if err != nil || len(people) == 0 {
		return err
	}
	to := people[0]
	// A person who wants nothing from this workspace gets no mail from it either.
	if !to.ByEmail || to.Address == nil || s.Cfg.SMTPURL == "" || (to.RuleEnabled != nil && !*to.RuleEnabled) {
		return nil
	}
	set, err := s.settings(ctx, q)
	if err != nil {
		return err
	}
	title, path := strings.TrimSpace(r.Key+" "+r.Title), "/p/"+deref(r.PageID)
	if r.IssueID != nil {
		path = "/i/" + *r.IssueID
	}
	return s.enqueue(ctx, q, "mail", reminderMail(set.title(), *to.Address, to.Locale, title, r.Note, s.Cfg.BaseURL+path, r.IssueID != nil))
}

func reminderMail(installation, to, locale, title, note, link string, isIssue bool) Mail {
	lang := "en"
	if locale == "tr" {
		lang = "tr"
	}
	reason := mailReason("reminder", lang)
	text := reason
	quote := unlinked(title)
	if note != "" {
		text += "\n" + note
		quote += "\n" + unlinked(note)
	}
	heading, button := "Reminder", "Open page"
	if isIssue {
		button = "Open issue"
	}
	if lang == "tr" {
		heading, button = "Hatırlatma", "Sayfayı aç"
		if isIssue {
			button = "Issue'yu aç"
		}
	}
	return Mail{
		To:      to,
		Subject: title,
		Text:    text + "\n\n" + title + "\n" + link + "\n",
		HTML: &mailer.Content{
			Lang:         lang,
			Installation: installation,
			Heading:      heading,
			Paragraphs:   []string{reason},
			Quote:        quote,
			ButtonLabel:  button,
			ButtonURL:    link,
		},
	}
}

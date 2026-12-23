package service

import "context"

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

// SetReminder reminds the caller of an issue or a page; the other one is empty. An open
// reminder for it is replaced.
func (s *Service) SetReminder(ctx context.Context, a Actor, issue, page string, in ReminderInput) (Reminder, error) {
	return Reminder{}, errUnfinished
}

// DropReminder takes the open reminder for an issue or a page back, if there is one.
func (s *Service) DropReminder(ctx context.Context, a Actor, issue, page string) error {
	return errUnfinished
}

// Reminders are the open ones of the caller, the next one first.
func (s *Service) Reminders(ctx context.Context, a Actor) ([]Reminder, error) {
	return nil, errUnfinished
}

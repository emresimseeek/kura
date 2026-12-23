package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func registerReminders(r *router) {
	route(r, "GET", "/me/reminders", "List your reminders", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.Reminder, error) {
		return r.s.Reminders(ctx, a)
	})
	route(r, "PUT", "/issues/{issue}/reminder", "Set a reminder for an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.ReminderInput
	}) (service.Reminder, error) {
		return r.s.SetReminder(ctx, a, in.Issue, "", in.Body)
	})
	action(r, "DELETE", "/issues/{issue}/reminder", "Remove the reminder for an issue", func(ctx context.Context, a service.Actor, in *IssuePath) error {
		return r.s.DropReminder(ctx, a, in.Issue, "")
	})
	route(r, "PUT", "/pages/{id}/reminder", "Set a reminder for a page", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ReminderInput
	}) (service.Reminder, error) {
		return r.s.SetReminder(ctx, a, "", in.ID, in.Body)
	})
	action(r, "DELETE", "/pages/{id}/reminder", "Remove the reminder for a page", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DropReminder(ctx, a, "", in.ID)
	})
}

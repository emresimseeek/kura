package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

type ProjectAutomationPath struct {
	ID           string `path:"id"`
	AutomationID string `path:"automation_id"`
}

func registerAutomations(r *router) {
	route(r, "GET", "/projects/{id}/automations", "List the automations of a project", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Automation, error) {
		return r.s.Automations(ctx, a, in.ID)
	})
	route(r, "POST", "/projects/{id}/automations", "Create an automation", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.AutomationInput
	}) (service.Automation, error) {
		return r.s.CreateAutomation(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/projects/{id}/automations/try", "Try an automation against the last 7 days", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			AutomationID string `json:"automation_id,omitempty" doc:"A stored one. Other fields change it for the trial"`
			service.AutomationInput
		}
	}) (service.AutomationTrial, error) {
		return r.s.TryAutomation(ctx, a, in.ID, in.Body.AutomationID, in.Body.AutomationInput)
	})
	route(r, "GET", "/projects/{id}/automations/{automation_id}", "Get an automation", func(ctx context.Context, a service.Actor, in *ProjectAutomationPath) (service.Automation, error) {
		return r.s.Automation(ctx, a, in.ID, in.AutomationID)
	})
	route(r, "PATCH", "/projects/{id}/automations/{automation_id}", "Change an automation", func(ctx context.Context, a service.Actor, in *struct {
		ProjectAutomationPath
		Body service.AutomationInput
	}) (service.Automation, error) {
		return r.s.UpdateAutomation(ctx, a, in.ID, in.AutomationID, in.Body)
	})
	action(r, "DELETE", "/projects/{id}/automations/{automation_id}", "Delete an automation", func(ctx context.Context, a service.Actor, in *ProjectAutomationPath) error {
		return r.s.DeleteAutomation(ctx, a, in.ID, in.AutomationID)
	})
	route(r, "GET", "/projects/{id}/automations/{automation_id}/runs", "List the runs of an automation, newest first", func(ctx context.Context, a service.Actor, in *struct {
		ProjectAutomationPath
		State  string `query:"state" doc:"Optional filter: queued, done, skipped, failed"`
		Before string `query:"before" doc:"The ID of the last item received"`
		Limit  int    `query:"limit" minimum:"0" maximum:"200" doc:"50 when not given"`
	}) ([]service.AutomationRun, error) {
		return r.s.AutomationRuns(ctx, a, in.ID, in.AutomationID, in.State, in.Before, in.Limit)
	})
}

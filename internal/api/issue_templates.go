package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func registerIssueTemplates(r *router) {
	route(r, "GET", "/projects/{id}/issue-templates", "List issue templates", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.IssueTemplate, error) {
		return r.s.IssueTemplates(ctx, a, in.ID)
	})
	route(r, "POST", "/issues/{issue}/template", "Save an issue as a template", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body struct {
			Name string `json:"name" doc:"Replaces the template of the project that has this name"`
		}
	}) (service.IssueTemplate, error) {
		return r.s.SaveIssueTemplate(ctx, a, in.Issue, in.Body.Name)
	})
	route(r, "PATCH", "/issue-templates/{id}", "Update an issue template", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.IssueTemplateInput
	}) (service.IssueTemplate, error) {
		return r.s.UpdateIssueTemplate(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/issue-templates/{id}", "Delete an issue template", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteIssueTemplate(ctx, a, in.ID)
	})
}

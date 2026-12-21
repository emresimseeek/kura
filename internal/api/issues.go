package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

// IssuePath takes an ID or a key such as NOVA-12. The middleware hands
// workspace_id to the service with the caller.
type IssuePath struct {
	Issue       string `path:"issue" doc:"An ID or a key"`
	WorkspaceID string `query:"workspace_id" doc:"The workspace of the key, when several have one like it"`
}

func registerIssues(r *router) {
	route(r, "GET", "/workspaces/{id}/issues", "List issues", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.IssueFilter
	}) (service.IssueList, error) {
		return r.s.Issues(ctx, a, in.ID, in.IssueFilter)
	})
	route(r, "POST", "/projects/{id}/issues", "Create an issue", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.IssueInput
	}) (service.IssueDetail, error) {
		return r.s.CreateIssue(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/issues/{issue}", "Get an issue", func(ctx context.Context, a service.Actor, in *IssuePath) (service.IssueDetail, error) {
		return r.s.Issue(ctx, a, in.Issue)
	})
	route(r, "PATCH", "/issues/{issue}", "Update an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.IssueInput
	}) (service.IssueDetail, error) {
		return r.s.UpdateIssue(ctx, a, in.Issue, in.Body)
	})
	action(r, "DELETE", "/issues/{issue}", "Delete an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Permanent bool `query:"permanent" doc:"Remove an issue that is already in the trash"`
	}) error {
		return r.s.DeleteIssue(ctx, a, in.Issue, in.Permanent)
	})
	route(r, "POST", "/issues/{issue}/move", "Move an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.MoveInput
	}) (service.Issue, error) {
		return r.s.MoveIssue(ctx, a, in.Issue, in.Body)
	})
	route(r, "POST", "/issues/{issue}/restore", "Restore an issue", func(ctx context.Context, a service.Actor, in *IssuePath) (service.Issue, error) {
		return r.s.RestoreIssue(ctx, a, in.Issue)
	})
}

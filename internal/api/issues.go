package api

import (
	"cmp"
	"context"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/emresimseeek/kura/internal/service"
)

// IssuePath takes an ID or a key such as NOVA-12. The middleware hands
// workspace_id to the service with the caller.
type IssuePath struct {
	Issue       string `path:"issue" doc:"An ID or a key"`
	WorkspaceID string `query:"workspace_id" doc:"The workspace of the key, when several have one like it"`
}

// IssueListInput is the query of the issue list. The names of custom fields are
// not known in advance, so they are read from the query itself.
type IssueListInput struct {
	IDPath
	service.IssueFilter
}

func (in *IssueListInput) Resolve(ctx huma.Context) []error {
	at := ctx.URL()
	for name, values := range at.Query() {
		prefix, id, ok := strings.Cut(name, ".")
		if !ok || id == "" || len(values) == 0 || values[0] == "" {
			continue
		}
		var into *map[string]string
		switch prefix {
		case "field":
			into = &in.Fields
		case "field_from":
			into = &in.FieldFrom
		case "field_to":
			into = &in.FieldTo
		case "field_empty":
			into = &in.FieldEmpty
		default:
			continue
		}
		if *into == nil {
			*into = map[string]string{}
		}
		(*into)[id] = values[0]
	}
	return nil
}

func registerIssues(r *router) {
	route(r, "GET", "/workspaces/{id}/issues", "List issues", func(ctx context.Context, a service.Actor, in *IssueListInput) (service.IssueList, error) {
		return r.s.Issues(ctx, a, in.ID, in.IssueFilter)
	})
	route(r, "POST", "/projects/{id}/issues", "Create an issue", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.NewIssueInput
	}) (service.NewIssue, error) {
		return r.s.CreateIssueFrom(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/projects/{id}/similar", "Find similar issues", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Title  string `query:"title"`
		Except string `query:"except" doc:"The ID of an issue to leave out, such as the one with this title"`
	}) ([]service.SimilarIssue, error) {
		return r.s.SimilarIssues(ctx, a, in.ID, in.Title, in.Except)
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
	route(r, "POST", "/issues/{issue}/claim", "Claim an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body *service.ClaimInput
	}) (service.Claim, error) {
		return r.s.ClaimIssue(ctx, a, in.Issue, *cmp.Or(in.Body, &service.ClaimInput{}))
	})
	route(r, "POST", "/issues/{issue}/review", "Record a review verdict", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.ReviewInput
	}) (service.IssueReview, error) {
		return r.s.ReviewIssue(ctx, a, in.Issue, in.Body)
	})
	route(r, "POST", "/projects/{id}/claim", "Claim the next ready issue", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body *service.ClaimInput
	}) (service.Claim, error) {
		return r.s.ClaimNext(ctx, a, in.ID, *cmp.Or(in.Body, &service.ClaimInput{}))
	})
	route(r, "POST", "/issues/{issue}/restore", "Restore an issue", func(ctx context.Context, a service.Actor, in *IssuePath) (service.Issue, error) {
		return r.s.RestoreIssue(ctx, a, in.Issue)
	})
	route(r, "POST", "/issues/{issue}/duplicate", "Duplicate an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body struct {
			Title *string `json:"title,omitempty" doc:"The title of the original when not given"`
		}
	}) (service.IssueDetail, error) {
		return r.s.DuplicateIssue(ctx, a, in.Issue, in.Body.Title)
	})

	route(r, "GET", "/issues/{issue}/handovers", "List handover notes of an issue", func(ctx context.Context, a service.Actor, in *IssuePath) ([]service.Handover, error) {
		return r.s.Handovers(ctx, a, in.Issue)
	})
	route(r, "GET", "/issues/{issue}/urls", "List addresses of an issue", func(ctx context.Context, a service.Actor, in *IssuePath) ([]service.IssueURL, error) {
		return r.s.IssueURLs(ctx, a, in.Issue)
	})
	route(r, "POST", "/issues/{issue}/urls", "Add an address to an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.IssueURLInput
	}) (service.IssueURL, error) {
		return r.s.AddIssueURL(ctx, a, in.Issue, in.Body)
	})
	route(r, "PATCH", "/issue-urls/{id}", "Update an address of an issue", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.IssueURLChange
	}) (service.IssueURL, error) {
		return r.s.UpdateIssueURL(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/issue-urls/{id}", "Remove an address from an issue", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteIssueURL(ctx, a, in.ID)
	})
}

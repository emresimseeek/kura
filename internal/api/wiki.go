package api

import (
	"context"
	_ "embed"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

// htmlLinks is a script at the end of every HTML page we serve. It tells the app which link was
// clicked, because the sandboxed frame itself can open none.
//
//go:embed html_links.html
var htmlLinks string

// PageIssuePath takes the issue as an ID or a key such as NOVA-12.
type PageIssuePath struct {
	ID    string `path:"id"`
	Issue string `path:"issue"`
}

func registerWiki(r *router) {
	route(r, "GET", "/workspaces/{id}/spaces", "List wiki spaces", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Space, error) {
		return r.s.Spaces(ctx, a, in.ID)
	})
	route(r, "GET", "/spaces/{id}/pages", "List pages", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Archived bool `query:"archived" doc:"Include archived pages"`
	}) ([]service.PageNode, error) {
		return r.s.Pages(ctx, a, in.ID, in.Archived)
	})
	routeWithLimit(r, "POST", "/spaces/{id}/pages", "Create a page", maxPageJSON, func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.NewPageInput
	}) (service.PageDetail, error) {
		return r.s.CreatePage(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/pages/{id}", "Get a page", func(ctx context.Context, a service.Actor, in *IDPath) (service.PageDetail, error) {
		return r.s.Page(ctx, a, in.ID)
	})
	raw(r, "GET", "/html-pages/{id}", "Get an HTML page document", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		id := req.PathValue("id")
		doc, err := r.s.HTMLPage(req.Context(), a, id)
		if err != nil {
			return err
		}
		if strings.EqualFold(req.Header.Get("Sec-Fetch-Dest"), "document") {
			http.Redirect(w, req, "/p/"+url.PathEscape(id), http.StatusFound)
			return nil
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if req.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return nil
		}
		_, err = io.WriteString(w, doc+htmlLinks)
		return err
	})
	routeWithLimit(r, "PATCH", "/pages/{id}", "Update a page", maxPageJSON, func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.PageInput
	}) (service.PageDetail, error) {
		return r.s.UpdatePage(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/pages/{id}", "Delete a page", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Permanent bool `query:"permanent" doc:"Remove a page that is already in the trash"`
	}) error {
		return r.s.DeletePage(ctx, a, in.ID, in.Permanent)
	})
	route(r, "POST", "/pages/{id}/move", "Move a page", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.MovePageInput
	}) (service.PageNode, error) {
		return r.s.MovePage(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/pages/{id}/restore", "Restore a page", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		// A pointer makes the body optional.
		Body *struct {
			Revision *int64 `json:"revision,omitempty" doc:"The version to save again. Absent takes the page out of the trash"`
		}
	}) (service.PageDetail, error) {
		var revision *int64
		if in.Body != nil {
			revision = in.Body.Revision
		}
		return r.s.RestorePage(ctx, a, in.ID, revision)
	})
	route(r, "GET", "/pages/{id}/revisions", "List page revisions", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Revision, error) {
		return r.s.PageRevisions(ctx, a, in.ID)
	})
	route(r, "GET", "/pages/{id}/revisions/{n}", "Get a page revision", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		N int64 `path:"n"`
	}) (service.Revision, error) {
		return r.s.PageRevision(ctx, a, in.ID, in.N)
	})
	action(r, "POST", "/pages/{id}/issues/{issue}", "Link an issue to a page", func(ctx context.Context, a service.Actor, in *PageIssuePath) error {
		return r.s.LinkPageIssue(ctx, a, in.ID, in.Issue)
	})
	action(r, "DELETE", "/pages/{id}/issues/{issue}", "Unlink an issue from a page", func(ctx context.Context, a service.Actor, in *PageIssuePath) error {
		return r.s.UnlinkPageIssue(ctx, a, in.ID, in.Issue)
	})

	route(r, "GET", "/workspaces/{id}/templates", "List page templates", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Template, error) {
		return r.s.Templates(ctx, a, in.ID)
	})
	route(r, "POST", "/workspaces/{id}/templates", "Create a page template", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.TemplateInput
	}) (service.Template, error) {
		return r.s.CreateTemplate(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/templates/{id}", "Update a page template", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			service.TemplateInput
			AfterID *string `json:"after_id,omitempty"`
		}
	}) (service.Template, error) {
		return r.s.UpdateTemplate(ctx, a, in.ID, in.Body.TemplateInput, in.Body.AfterID)
	})
	action(r, "DELETE", "/templates/{id}", "Delete a page template", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteTemplate(ctx, a, in.ID)
	})
}

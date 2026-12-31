package api

import (
	"context"
	_ "embed"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/klauspost/compress/gzhttp"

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
	route(r, "PATCH", "/spaces/{id}", "Update a wiki space", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.SpaceInput
	}) (service.Space, error) {
		return r.s.UpdateSpace(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/spaces/{id}/public-preview", "Preview the public wiki", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.PublicPreview
	}) (service.PublicPageTree, error) {
		return r.s.PreviewPublicPages(ctx, a, in.ID, in.PublicPreview)
	})
	route(r, "GET", "/spaces/{id}/public-preview/pages/{page}", "Preview a public wiki page", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.PublicPreview
		Page string `path:"page"`
	}) (service.PublicPage, error) {
		return r.s.PreviewPublicPage(ctx, a, in.ID, in.Page, in.PublicPreview)
	})
	route(r, "GET", "/public/spaces/{id}/pages", "List public wiki pages", func(ctx context.Context, _ service.Actor, in *IDPath) (service.PublicPageTree, error) {
		return r.s.PublicSpacePages(ctx, exchangeOf(ctx).ip, in.ID)
	})
	route(r, "GET", "/public/spaces/{id}/pages/{page}", "Get a public wiki page", func(ctx context.Context, _ service.Actor, in *struct {
		IDPath
		Page string `path:"page"`
	}) (service.PublicPage, error) {
		return r.s.PublicSpacePage(ctx, exchangeOf(ctx).ip, in.ID, in.Page)
	})
	raw(r, "GET", "/public/spaces/{id}/pages/{page}/markdown", "Get a public wiki page as Markdown", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		d, err := r.s.PublicSpacePageMarkdown(req.Context(), exchangeOf(req.Context()).ip, req.PathValue("id"), req.PathValue("page"))
		if err != nil {
			return err
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		r.send(w, req, d, "inline")
		return nil
	})
	raw(r, "GET", "/public/spaces/{id}/files/{file}", "Get a public wiki file", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		f, content, err := r.s.PublicSpaceFile(req.Context(), exchangeOf(req.Context()).ip, req.PathValue("id"), req.PathValue("file"))
		if err != nil {
			return err
		}
		defer content.Close()
		servePublicFile(w, req, f, content)
		return nil
	})
	raw(r, "GET", "/public/html-pages/{id}/{page}", "Get a public HTML wiki page document", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		spaceID, pageID := req.PathValue("id"), req.PathValue("page")
		doc, err := r.s.PublicSpaceHTMLPage(req.Context(), exchangeOf(req.Context()).ip, spaceID, pageID)
		if err != nil {
			return err
		}
		if strings.EqualFold(req.Header.Get("Sec-Fetch-Dest"), "document") {
			http.Redirect(w, req, "/public/spaces/"+url.PathEscape(spaceID)+"/pages/"+url.PathEscape(pageID), http.StatusFound)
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
	route(r, "PUT", "/pages/{id}/public", "Set the public switch of a page", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.PagePublicInput
	}) (service.PageDetail, error) {
		return r.s.SetPagePublic(ctx, a, in.ID, in.Body)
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

// servePublicFile sends a file from a public wiki without caching validators,
// so switching the wiki off takes effect at once.
func servePublicFile(w http.ResponseWriter, req *http.Request, f service.File, content io.Reader) {
	kind, disposition := "application/octet-stream", "attachment"
	if f.Inline() {
		kind = f.MimeType
		if req.URL.Query().Get("download") != "1" {
			disposition = "inline"
		}
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": f.Name}))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Accept-Ranges", "none")
	h.Set("Content-Length", strconv.FormatInt(f.Size, 10))
	h.Set(gzhttp.HeaderNoCompression, "1")
	if req.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = io.Copy(w, content)
}

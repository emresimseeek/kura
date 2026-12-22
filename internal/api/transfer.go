package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

// send writes a download. Errors after the first byte can only be logged.
func (r *router) send(w http.ResponseWriter, d service.Download, disposition string) {
	w.Header().Set("Content-Type", d.Type)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": d.Name}))
	if err := d.Write(w); err != nil {
		r.s.Log.Error("download failed", "name", d.Name, "err", err)
	}
}

var errImportTooLarge = &service.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Message: "The file is too large"}

// maxImportRequest leaves room for the other fields and the form itself.
const maxImportRequest = service.MaxImportBytes + 1<<20

// importInput reads the multipart form of an import. It calls turn before the
// file goes into memory.
func importInput(req *http.Request, turn func() error) (service.ImportInput, error) {
	in := service.ImportInput{}
	fail := func(err error) (service.ImportInput, error) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return in, errImportTooLarge
		}
		return in, &service.Error{Status: http.StatusUnprocessableEntity, Code: "invalid", Message: "Send a multipart form with a file field"}
	}
	if req.ContentLength > maxImportRequest {
		return in, errImportTooLarge
	}
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		return fail(err)
	}
	defer func() { _ = req.MultipartForm.RemoveAll() }()
	file, header, err := req.FormFile("file")
	if err != nil {
		return fail(err)
	}
	defer file.Close()
	if header.Size > service.MaxImportBytes {
		return in, errImportTooLarge
	}
	if err := turn(); err != nil {
		return in, err
	}
	if in.Data, err = io.ReadAll(file); err != nil {
		return fail(err)
	}
	in.ProjectID, in.Key = req.FormValue("project_id"), strings.TrimSpace(req.FormValue("key"))
	return in, nil
}

type publicIssuesInput struct {
	IDPath
	Limit  int `query:"limit"`
	Offset int `query:"offset"`
}

func registerTransfer(r *router) {
	raw(r, "GET", "/projects/{id}/export", "Export a project", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		d, err := r.s.ExportProject(req.Context(), a, req.PathValue("id"), req.URL.Query().Get("format"))
		if err != nil {
			return err
		}
		r.send(w, d, "attachment")
		return nil
	})
	raw(r, "GET", "/spaces/{id}/export", "Export a wiki", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		d, err := r.s.ExportSpace(req.Context(), a, req.PathValue("id"))
		if err != nil {
			return err
		}
		r.send(w, d, "attachment")
		return nil
	})
	raw(r, "POST", "/workspaces/{id}/import", "Import a project or issues", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		// Refused before the body is read.
		if err := r.s.MayImport(req.Context(), a, req.PathValue("id")); err != nil {
			return err
		}
		done := func() {}
		defer func() { done() }()
		in, err := importInput(req, func() (err error) {
			done, err = r.s.ImportTurn(req.Context())
			return err
		})
		if err != nil {
			return err
		}
		res, err := r.s.Import(req.Context(), a, req.PathValue("id"), in)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(res)
	})

	route(r, "GET", "/me/calendar-feed", "Get your calendar feed", func(ctx context.Context, a service.Actor, _ *struct{}) (service.CalendarFeed, error) {
		return r.s.CalendarFeed(ctx, a)
	})
	route(r, "POST", "/me/calendar-feed", "Create your calendar feed", func(ctx context.Context, a service.Actor, in *struct {
		Body *struct {
			ProjectID string `json:"project_id,omitempty"`
		}
	}) (service.CalendarFeed, error) {
		projectID := ""
		if in.Body != nil {
			projectID = in.Body.ProjectID
		}
		return r.s.CreateCalendarFeed(ctx, a, projectID)
	})
	action(r, "DELETE", "/me/calendar-feed", "Delete your calendar feed", func(ctx context.Context, a service.Actor, _ *struct{}) error {
		return r.s.DeleteCalendarFeed(ctx, a)
	})
	raw(r, "GET", "/calendar/{token}.ics", "Read a calendar feed", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		token, _ := strings.CutSuffix(req.PathValue("token"), ".ics")
		d, err := r.s.Calendar(req.Context(), token)
		if err != nil {
			return err
		}
		r.send(w, d, "inline")
		return nil
	})

	route(r, "GET", "/public/projects/{id}", "Get a public project", func(ctx context.Context, _ service.Actor, in *IDPath) (service.PublicProject, error) {
		return r.s.PublicProject(ctx, in.ID)
	})
	route(r, "GET", "/public/projects/{id}/issues", "List public issues", func(ctx context.Context, _ service.Actor, in *publicIssuesInput) (service.PublicIssueList, error) {
		return r.s.PublicIssues(ctx, in.ID, in.Limit, in.Offset)
	})
	route(r, "GET", "/public/projects/{id}/issues/{issue}", "Get a public issue", func(ctx context.Context, _ service.Actor, in *struct {
		IDPath
		Issue string `path:"issue"`
	}) (service.PublicIssueDetail, error) {
		return r.s.PublicIssue(ctx, in.ID, in.Issue)
	})
}

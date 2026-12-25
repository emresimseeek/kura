package api

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/klauspost/compress/gzip"

	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/service"
)

// exportWriter tracks whether body bytes were sent and lazily starts gzip for
// streamed exports so a failure mid-stream can abort without a closing trailer.
type exportWriter struct {
	w       http.ResponseWriter
	useGzip bool
	wrote   bool
	gw      *gzip.Writer
}

func (ew *exportWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if !ew.wrote {
		ew.wrote = true
		if ew.useGzip {
			ew.w.Header().Set("Content-Encoding", "gzip")
			ew.w.Header().Set("Vary", "Accept-Encoding")
			gw, err := gzip.NewWriterLevel(ew.w, gzip.BestSpeed)
			if err != nil {
				return 0, err
			}
			ew.gw = gw
		}
	}
	if ew.gw != nil {
		return ew.gw.Write(p)
	}
	return ew.w.Write(p)
}

func (ew *exportWriter) close() error {
	if ew.gw == nil {
		return nil
	}
	return ew.gw.Close()
}

// send writes a download. Errors before the first byte return a failure reply;
// errors after the first byte abort the connection so no truncated file looks complete.
func (r *router) send(w http.ResponseWriter, req *http.Request, d service.Download, disposition string) {
	w.Header().Set("Content-Type", d.Type)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": d.Name}))
	useGzip := isExport(req.URL.Path) && acceptsGzip(req) && (strings.HasSuffix(d.Name, ".json") || strings.HasSuffix(d.Name, ".csv"))
	ew := &exportWriter{w: w, useGzip: useGzip}
	if err := d.Write(ew); err != nil {
		if !ew.wrote {
			w.Header().Del("Content-Disposition")
			r.writeFailure(w, err)
			return
		}
		// Leave the gzip writer unclosed so no valid trailer is written before aborting.
		r.s.Log.Error("download failed", "name", d.Name, "err", err)
		panic(http.ErrAbortHandler)
	}
	if err := ew.close(); err != nil {
		r.s.Log.Error("download failed", "name", d.Name, "err", err)
		panic(http.ErrAbortHandler)
	}
}

var errImportTooLarge = &service.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Message: "The file is too large"}

// The limits of the requests leave room for the other fields and the form itself.
const (
	maxImportRequest  = service.MaxImportBytes + 1<<20
	maxWikiZipRequest = service.MaxWikiZip + 1<<20
)

// importForm is the multipart form of an import. Its file is on the disk of the server until
// the form is closed.
type importForm struct {
	file   *files.Held
	fields map[string]string
}

func (f importForm) close() {
	if f.file != nil {
		_ = f.file.Close()
	}
}

// readImport reads the form of an import, whose file can have so many bytes. Close it, also
// after an error.
func readImport(req *http.Request, store *files.Store, limit int64) (importForm, error) {
	const maxFields, maxField = 10, 10_000
	out := importForm{fields: map[string]string{}}
	if req.ContentLength > limit+1<<20 {
		return out, errImportTooLarge
	}
	form, err := req.MultipartReader()
	if err != nil {
		return out, badUpload(err)
	}
	for {
		part, err := form.NextPart()
		if err == io.EOF && out.file != nil {
			return out, nil
		}
		if err != nil {
			return out, badUpload(err)
		}
		from := &sender{Reader: part}
		if part.FormName() == "file" && out.file == nil {
			if out.file, err = store.Hold(from); err != nil && from.err == nil {
				return out, err
			}
		} else if len(out.fields) < maxFields {
			var value []byte
			value, _ = io.ReadAll(io.LimitReader(from, maxField))
			out.fields[part.FormName()] = string(value)
		}
		if from.err != nil {
			return out, badUpload(from.err)
		}
		if out.file != nil && out.file.Size > limit {
			return out, errImportTooLarge
		}
	}
}

// importInput reads an import into memory. It calls turn before the file goes there.
func importInput(req *http.Request, store *files.Store, turn func() error) (service.ImportInput, error) {
	in := service.ImportInput{}
	form, err := readImport(req, store, service.MaxImportBytes)
	defer func() { form.close() }()
	if err != nil {
		return in, err
	}
	if err := turn(); err != nil {
		return in, err
	}
	if in.Data, err = io.ReadAll(io.NewSectionReader(form.file, 0, form.file.Size)); err != nil {
		return in, err
	}
	in.ProjectID, in.Key = form.fields["project_id"], strings.TrimSpace(form.fields["key"])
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
		r.send(w, req, d, "attachment")
		return nil
	})
	raw(r, "GET", "/spaces/{id}/export", "Export a wiki", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		d, err := r.s.ExportSpace(req.Context(), a, req.PathValue("id"))
		if err != nil {
			return err
		}
		r.send(w, req, d, "attachment")
		return nil
	})
	raw(r, "POST", "/spaces/{id}/import", "Import Markdown files into a wiki", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		// Refused before the body is read.
		if err := r.s.MayImportPages(req.Context(), a, req.PathValue("id")); err != nil {
			return err
		}
		form, err := readImport(req, r.s.Files, service.MaxWikiZip)
		defer func() { form.close() }()
		if err != nil {
			return err
		}
		dryRun := false
		if v := form.fields["dry_run"]; v != "" {
			// Whoever asks for a preview in another way must not get the pages.
			if dryRun, err = strconv.ParseBool(v); err != nil {
				return &service.Error{Status: http.StatusUnprocessableEntity, Code: "invalid", Message: "dry_run is true or false"}
			}
		}
		over, err := r.s.ImportTurn(req.Context())
		defer func() { over() }()
		if err != nil {
			return err
		}
		res, err := r.s.ImportPages(req.Context(), a, req.PathValue("id"), service.WikiImportInput{
			ParentID: form.fields["parent_id"], NewPage: form.fields["new_page"], DryRun: dryRun, File: form.file, Size: form.file.Size})
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(res)
	})
	raw(r, "POST", "/workspaces/{id}/import", "Import a project or issues", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		// Refused before the body is read.
		if err := r.s.MayImport(req.Context(), a, req.PathValue("id")); err != nil {
			return err
		}
		done := func() {}
		defer func() { done() }()
		in, err := importInput(req, r.s.Files, func() (err error) {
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
		r.send(w, req, d, "inline")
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

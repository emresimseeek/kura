package api

import (
	"encoding/json"
	"net/http"

	"github.com/emresimseeek/kura/internal/service"
)

// uploadedFile is the File as everywhere, with the Markdown that puts it into
// a description, comment or page.
type uploadedFile struct {
	service.File
	Markdown string `json:"markdown"`
}

func registerUploads(r *router) {
	raw(r, "POST", "/uploads/{token}", "Upload a file for a link from prepare_upload", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		ctx := service.WithCall(req.Context())
		x := exchangeOf(ctx)
		f, err := r.s.UploadFile(ctx, req.PathValue("token"), x.ip, req.ContentLength, req.Body)
		if err != nil {
			return err
		}
		if actor := service.CallActor(ctx); actor.KeyID != "" {
			x.actor = actor
			r.s.RecordCall(ctx, actor, service.Call{Action: "POST /uploads/{token}", Writes: true, Status: "ok", Client: service.ProgramOf(x.agent)})
		}
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(uploadedFile{f, f.Markdown()})
	})
	raw(r, "GET", "/downloads/{token}", "Download a file for a link from get_file", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		ctx := service.WithCall(req.Context())
		x := exchangeOf(ctx)
		consume := req.Method != http.MethodHead
		f, content, err := r.s.DownloadFile(ctx, req.PathValue("token"), x.ip, consume)
		if err != nil {
			return err
		}
		defer content.Close()
		if actor := service.CallActor(ctx); actor.KeyID != "" {
			x.actor = actor
			if consume {
				r.s.RecordCall(ctx, actor, service.Call{Action: "GET /downloads/{token}", Status: "ok", Client: service.ProgramOf(x.agent)})
			}
		}
		serveFile(w, req, f, content, true)
		return nil
	})
}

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
		f, err := r.s.UploadFile(req.Context(), req.PathValue("token"), exchangeOf(req.Context()).ip, req.ContentLength, req.Body)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(uploadedFile{f, f.Markdown()})
	})
	raw(r, "GET", "/downloads/{token}", "Download a file for a link from get_file", func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		f, content, err := r.s.DownloadFile(req.Context(), req.PathValue("token"), exchangeOf(req.Context()).ip, req.Method != http.MethodHead)
		if err != nil {
			return err
		}
		defer content.Close()
		serveFile(w, req, f, content, true)
		return nil
	})
}

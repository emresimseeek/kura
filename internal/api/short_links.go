package api

import (
	"context"
	"io/fs"
	"net/http"

	"github.com/emresimseeek/kura/internal/service"
)

func registerShortLinks(r *router) {
	route(r, "POST", "/short-links", "Create a short link", func(ctx context.Context, a service.Actor, in *struct {
		Body service.ShortLinkInput
	}) (service.ShortLink, error) {
		return r.s.CreateShortLink(ctx, a, in.Body.Path)
	})
}

func (srv *Server) handleShortLink(app fs.FS) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		target, ok, err := srv.s.ResolveShortLink(r.Context(), r.PathValue("code"))
		if err != nil {
			srv.s.Log.Error("short link lookup failed", "err", err)
			w.Header().Set("Cache-Control", "no-store")
			serveIndex(w, r, app, srv.s.Cfg.BaseURL)
			return
		}
		if !ok {
			w.Header().Set("Cache-Control", "no-store")
			serveIndex(w, r, app, srv.s.Cfg.BaseURL)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusFound)
	}
}

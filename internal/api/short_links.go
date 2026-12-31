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
		a, err := srv.pageActor(r)
		var target string
		var ok bool
		if err == nil {
			target, ok, err = srv.s.ResolveShortLink(r.Context(), a, r.PathValue("code"))
		}
		if status, _, _ := service.StatusOf(err); err != nil && status == http.StatusTooManyRequests {
			w.Header().Set("Cache-Control", "no-store")
			srv.writeFailure(w, err)
			return
		}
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

// pageActor is who the session of the browser that asks belongs to, and without
// one only its address. Pages outside the API are not looked at by authenticated.
func (srv *Server) pageActor(r *http.Request) (service.Actor, error) {
	visitor := service.Actor{IP: exchangeOf(r.Context()).ip}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return visitor, nil
	}
	a, err := srv.s.SessionActor(r.Context(), c.Value, visitor.IP)
	if status, _, _ := service.StatusOf(err); status == http.StatusUnauthorized {
		return visitor, nil
	}
	return a, err
}

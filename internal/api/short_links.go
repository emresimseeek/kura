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
		signedIn, err := srv.signedIn(r)
		var target string
		var ok bool
		if err == nil {
			target, ok, err = srv.s.ResolveShortLink(r.Context(), r.PathValue("code"), signedIn)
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

// signedIn says whether the browser that asks has a session. Pages outside the
// API are not looked at by authenticated.
func (srv *Server) signedIn(r *http.Request) (bool, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return false, nil
	}
	_, err = srv.s.SessionActor(r.Context(), c.Value, exchangeOf(r.Context()).ip)
	if status, _, _ := service.StatusOf(err); err != nil && status != http.StatusUnauthorized {
		return false, err
	}
	return err == nil, nil
}

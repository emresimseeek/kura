package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

const maxOAuthBody = 8 << 10

func registerOAuth(r *router, app fs.FS) {
	// Public discovery and protocol endpoints (outside /api/v1).
	r.Mux.HandleFunc("GET /.well-known/oauth-protected-resource", r.oauthProtectedResource)
	r.Mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", r.oauthProtectedResource)
	r.Mux.HandleFunc("GET /.well-known/oauth-authorization-server", r.oauthServerMetadata)
	r.Mux.HandleFunc("POST /oauth/register", r.oauthRegister)
	r.Mux.HandleFunc("GET /oauth/authorize", r.oauthAuthorizePage(app))
	r.Mux.HandleFunc("POST /oauth/token", r.oauthToken)
	r.Mux.HandleFunc("POST /oauth/revoke", r.oauthRevoke)

	// Browser-session endpoints used by the web app consent page.
	raw(r, "GET", "/oauth/request", "Get OAuth request", func(w http.ResponseWriter, req *http.Request, a service.Actor) error {
		out, err := r.s.OAuthRequest(req.Context(), a, req.URL.RawQuery, req.UserAgent())
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, out)
		return nil
	})
	route(r, "POST", "/oauth/decision", "Decide OAuth request", func(ctx context.Context, a service.Actor, in *struct {
		Body service.OAuthDecisionInput
	}) (service.OAuthDecisionOutput, error) {
		return r.s.DecideOAuth(ctx, a, in.Body)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (srv *Server) writeOAuthError(w http.ResponseWriter, err error) {
	var oe *service.OAuthError
	if errors.As(err, &oe) {
		status := oe.Status
		if status == 0 {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, oe)
		return
	}
	if errors.Is(err, context.Canceled) {
		writeJSON(w, statusCanceled, service.OAuthError{Code: "invalid_request", Description: "The request was canceled"})
		return
	}
	srv.s.Log.Error("oauth request failed", "err", err)
	writeJSON(w, http.StatusInternalServerError, service.OAuthError{
		Code:        "server_error",
		Description: "Something went wrong on the server",
	})
}

func (srv *Server) oauthProtectedResource(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, srv.s.OAuthProtectedResource())
}

func (srv *Server) oauthServerMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, srv.s.OAuthServerMeta())
}

func (srv *Server) oauthAuthorizePage(app fs.FS) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		serveIndex(w, r, app, srv.s.Cfg.BaseURL)
	}
}

func (srv *Server) oauthRegister(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthBody)
	if ct := r.Header.Get("Content-Type"); ct != "" {
		if media, _, err := mime.ParseMediaType(ct); err != nil || media != "application/json" {
			writeJSON(w, http.StatusBadRequest, service.OAuthError{
				Code:        "invalid_client_metadata",
				Description: "Content-Type must be application/json",
			})
			return
		}
	}
	var in service.OAuthRegisterInput
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&in); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, http.StatusRequestEntityTooLarge, service.OAuthError{
				Code:        "invalid_client_metadata",
				Description: "Registration body must be at most 8 KB",
			})
			return
		}
		writeJSON(w, http.StatusBadRequest, service.OAuthError{
			Code:        "invalid_client_metadata",
			Description: "Invalid JSON body",
		})
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, service.OAuthError{
			Code:        "invalid_client_metadata",
			Description: "Request body must contain a single JSON object",
		})
		return
	}
	out, err := srv.s.RegisterOAuthClient(in, exchangeOf(r.Context()).ip)
	if err != nil {
		srv.writeOAuthError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func readOAuthForm(w http.ResponseWriter, r *http.Request) (url.Values, *service.OAuthError) {
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthBody)
	if ct := r.Header.Get("Content-Type"); ct != "" {
		if media, _, err := mime.ParseMediaType(ct); err != nil || media != "application/x-www-form-urlencoded" {
			return nil, &service.OAuthError{
				Status:      http.StatusBadRequest,
				Code:        "invalid_request",
				Description: "Content-Type must be application/x-www-form-urlencoded",
			}
		}
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, &service.OAuthError{
				Status:      http.StatusRequestEntityTooLarge,
				Code:        "invalid_request",
				Description: "Request body must be at most 8 KB",
			}
		}
		return nil, &service.OAuthError{
			Status:      http.StatusBadRequest,
			Code:        "invalid_request",
			Description: "Could not read form body",
		}
	}
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, &service.OAuthError{
			Status:      http.StatusBadRequest,
			Code:        "invalid_request",
			Description: "Invalid form body",
		}
	}
	for _, list := range values {
		if len(list) != 1 {
			return nil, &service.OAuthError{
				Status:      http.StatusBadRequest,
				Code:        "invalid_request",
				Description: "Duplicate form parameter",
			}
		}
	}
	return values, nil
}

func (srv *Server) oauthToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	values, ferr := readOAuthForm(w, r)
	if ferr != nil {
		writeJSON(w, ferr.Status, ferr)
		return
	}
	in := service.OAuthTokenInput{
		GrantType:    values.Get("grant_type"),
		Code:         values.Get("code"),
		RedirectURI:  values.Get("redirect_uri"),
		ClientID:     values.Get("client_id"),
		CodeVerifier: values.Get("code_verifier"),
		RefreshToken: values.Get("refresh_token"),
	}
	out, err := srv.s.ExchangeOAuthToken(r.Context(), in, exchangeOf(r.Context()).ip)
	if err != nil {
		srv.writeOAuthError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (srv *Server) oauthRevoke(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	values, ferr := readOAuthForm(w, r)
	if ferr != nil {
		writeJSON(w, ferr.Status, ferr)
		return
	}
	if !values.Has("token") {
		writeJSON(w, http.StatusBadRequest, service.OAuthError{
			Code:        "invalid_request",
			Description: "token is required",
		})
		return
	}
	if err := srv.s.RevokeOAuthToken(r.Context(), strings.TrimSpace(values.Get("token")), exchangeOf(r.Context()).ip); err != nil {
		srv.writeOAuthError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

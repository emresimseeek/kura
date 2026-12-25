package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

const maxErrorRequestBytes = 128 << 10

func isErrorIngest(path string) bool {
	return path == prefix+"/errors" || strings.HasPrefix(path, prefix+"/errors/")
}

func registerErrorSources(r *router) {
	route(r, "GET", "/projects/{id}/error-sources", "List error sources", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ErrorSource, error) {
		return r.s.ErrorSources(ctx, a, in.ID)
	})
	route(r, "POST", "/projects/{id}/error-sources", "Create an error source", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ErrorSourceInput
	}) (service.CreatedErrorSource, error) {
		return r.s.CreateErrorSource(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/error-sources/{id}", "Update an error source", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ErrorSourceInput
	}) (service.ErrorSource, error) {
		return r.s.UpdateErrorSource(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/error-sources/{id}", "Delete an error source", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteErrorSource(ctx, a, in.ID)
	})
	route(r, "POST", "/issues/{issue}/accept", "Accept an outside issue", func(ctx context.Context, a service.Actor, in *IssuePath) (service.IssueDetail, error) {
		return r.s.AcceptOutsideIssue(ctx, a, in.Issue)
	})

	ingest := func(w http.ResponseWriter, req *http.Request, _ service.Actor) error {
		pathTok := strings.TrimSpace(req.PathValue("token"))
		var headerTok string
		if header := req.Header.Get("Authorization"); header != "" {
			scheme, tok, _ := strings.Cut(header, " ")
			if !strings.EqualFold(scheme, "Bearer") {
				return &service.Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "The error token is not valid"}
			}
			headerTok = strings.TrimSpace(tok)
		}
		if pathTok != "" && headerTok != "" && pathTok != headerTok {
			return &service.Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "The error token is not valid"}
		}
		token := headerTok
		if token == "" {
			token = pathTok
		}
		rawBody, err := io.ReadAll(req.Body)
		if err != nil {
			if _, large := errors.AsType[*http.MaxBytesError](err); large {
				return &service.Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Message: "The error payload is too large"}
			}
			return &service.Error{Status: http.StatusBadRequest, Code: "invalid", Message: "The request body could not be read"}
		}
		res, err := r.s.ReceiveError(req.Context(), token, exchangeOf(req.Context()).ip, rawBody)
		if err != nil {
			return err
		}
		status := http.StatusOK
		switch res.Status {
		case "created":
			status = http.StatusCreated
		case "limited":
			status = http.StatusAccepted
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		return json.NewEncoder(w).Encode(res)
	}
	raw(r, "POST", "/errors", "Receive an error event", ingest)
	raw(r, "POST", "/errors/{token}", "Receive an error event with path token", ingest)
}

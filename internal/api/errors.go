package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/emresimseeek/kura/internal/service"
)

// Problem is the body of every error.
type Problem struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
	// Missing says what a standard_unmet or done_unmet lacks.
	Missing []service.StandardMissing `json:"missing,omitempty"`
	// Conflict carries both texts when a brain undo finds a newer revision.
	Conflict   *service.BrainUndoConflict `json:"conflict,omitempty"`
	retryAfter string
}

func (p *Problem) Error() string             { return p.Detail }
func (p *Problem) GetStatus() int            { return p.Status }
func (p *Problem) ContentType(string) string { return "application/problem+json" }
func (p *Problem) GetHeaders() http.Header {
	if p.retryAfter == "" {
		return nil
	}
	return http.Header{"Retry-After": {p.retryAfter}}
}

// brokenBody is what huma says about a body that breaks off, as an error of the server.
const brokenBody = "cannot read request body"

// Decoding and validation errors come from huma, so its error shape and array
// rules are replaced once for the whole program.
func init() {
	huma.DefaultArrayNullable = false
	huma.NewError = func(status int, message string, errs ...error) huma.StatusError {
		code := "invalid"
		if status == http.StatusInternalServerError && message == brokenBody {
			// Whoever sent it has gone, or announced more than they sent.
			status, message, errs = http.StatusUnprocessableEntity, "The request ended before its body was complete", nil
		}
		switch status {
		case http.StatusBadRequest, http.StatusUnsupportedMediaType:
			// A body that cannot be read is as invalid as one with a wrong value.
			status = http.StatusUnprocessableEntity
		case http.StatusNotFound:
			code = "not_found"
		case http.StatusRequestEntityTooLarge:
			code = "too_large"
		}
		if status >= 500 {
			code, message, errs = "internal", "Something went wrong on the server", nil
		}
		var details []string
		for _, err := range errs {
			if d, ok := err.(huma.ErrorDetailer); ok {
				detail := d.ErrorDetail()
				details = append(details, detail.Location+": "+detail.Message)
			} else if err != nil {
				details = append(details, err.Error())
			}
		}
		if len(details) > 0 {
			message = strings.Join(details, "; ")
		}
		return &Problem{Status: status, Code: code, Detail: message}
	}
}

// statusCanceled is not part of HTTP, but the usual number for this in logs.
const (
	statusCanceled     = 499
	retryAfterDatabase = "2"
)

// failure turns a service error into an answer and logs unexpected ones.
func (srv *Server) failure(err error) error {
	if err == nil {
		return nil
	}
	// The browser closed the page or dropped the request. That is no failure, and nobody reads the answer.
	if errors.Is(err, context.Canceled) {
		return &Problem{Status: statusCanceled, Code: "canceled", Detail: "The request was canceled"}
	}
	status, code, message := service.StatusOf(err)
	p := &Problem{Status: status, Code: code, Detail: message, Missing: service.MissingOf(err), Conflict: service.ConflictOf(err)}
	if code == "database_unavailable" {
		srv.s.Log.Error("database unreachable", "err", err)
		p.retryAfter = retryAfterDatabase
	} else if status >= 500 && code == "internal" {
		srv.s.Log.Error("request failed", "err", err)
	}
	return p
}

func (srv *Server) writeFailure(w http.ResponseWriter, err error) {
	p := srv.failure(err).(*Problem)
	if p.retryAfter != "" {
		w.Header().Set("Retry-After", p.retryAfter)
	}
	writeError(w, p.Status, p.Code, p.Detail)
}

func writeError(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Problem{Status: status, Code: code, Detail: detail})
}

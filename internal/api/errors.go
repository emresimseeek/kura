package api

import (
	"encoding/json"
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
	// Missing says what a standard_unmet lacks.
	Missing []service.StandardMissing `json:"missing,omitempty"`
}

func (p *Problem) Error() string             { return p.Detail }
func (p *Problem) GetStatus() int            { return p.Status }
func (p *Problem) ContentType(string) string { return "application/problem+json" }

// Decoding and validation errors come from huma, so its error shape and array
// rules are replaced once for the whole program.
func init() {
	huma.DefaultArrayNullable = false
	huma.NewError = func(status int, message string, errs ...error) huma.StatusError {
		code := "invalid"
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

// failure turns a service error into an answer and logs unexpected ones.
func (srv *Server) failure(err error) error {
	if err == nil {
		return nil
	}
	status, code, message := service.StatusOf(err)
	if status >= 500 && code == "internal" {
		srv.s.Log.Error("request failed", "err", err)
	}
	return &Problem{status, code, message, service.MissingOf(err)}
}

func (srv *Server) writeFailure(w http.ResponseWriter, err error) {
	p := srv.failure(err).(*Problem)
	writeError(w, p.Status, p.Code, p.Detail)
}

func writeError(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Problem{Status: status, Code: code, Detail: detail})
}

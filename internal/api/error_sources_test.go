package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSafePathRedactsErrorToken(t *testing.T) {
	got := safePath("/api/v1/errors/kura_err_secret_token_value")
	if strings.Contains(got, "secret_token_value") || got != "/api/v1/errors/..." {
		t.Fatalf("safePath leaked error token: %q", got)
	}
}

func TestErrorIngestUnauthenticatedResponses(t *testing.T) {
	each(t, func(w *world) {
		var log bytes.Buffer
		w.s.Log = slog.New(slog.NewTextHandler(&log, nil))
		for _, tc := range []struct {
			name   string
			path   string
			header string
			body   string
			want   int
		}{
			{"missing token", "/api/v1/errors", "", `{"title":"boom"}`, http.StatusUnauthorized},
			{"bad bearer token", "/api/v1/errors", "Bearer kura_err_invalid_0123456789abcdef", `{"title":"boom"}`, http.StatusUnauthorized},
			{"bad path token", "/api/v1/errors/kura_err_invalid_0123456789abcdef", "", `{"title":"boom"}`, http.StatusUnauthorized},
			{"mismatched tokens", "/api/v1/errors/kura_err_one_0123456789abcdef", "Bearer kura_err_two_0123456789abcdef", `{"title":"boom"}`, http.StatusUnauthorized},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
				if tc.header != "" {
					req.Header.Set("Authorization", tc.header)
				}
				rec := httptest.NewRecorder()
				w.ServeHTTP(rec, req)
				if rec.Code != tc.want {
					t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.want, rec.Body.String())
				}
			})
		}
		if strings.Contains(log.String(), "0123456789abcdef") {
			t.Fatalf("error token leaked into request logs: %s", log.String())
		}
	})
}

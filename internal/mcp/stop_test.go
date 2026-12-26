package mcp

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/emresimseeek/kura/internal/service"
)

// A program that listens for changes keeps its request open for hours. Without an end of
// its own the server waits for it until its limit and then stops with an error.
func TestStopEndsListeningRequests(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		_, token, err := w.CreateAPIKey(t.Context(), w.owner, service.APIKeyInput{Name: "Key", Scopes: []string{"read"}})
		must(token, err)(t)
		key := must(w.KeyActor(t.Context(), token, "mcp", ""))(t)
		handler := Handler(w.Service, func(context.Context) service.Actor { return key })
		listens := make(chan struct{}, 8)
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			body := must(io.ReadAll(r.Body))(t)
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte("subscriptions/listen")) {
				listens <- struct{}{}
			}
			handler.ServeHTTP(rw, r)
		}))
		t.Cleanup(srv.Close)
		c := must(sdk.NewClient(&sdk.Implementation{Name: "test"}, &sdk.ClientOptions{
			ToolListChangedHandler: func(context.Context, *sdk.ToolListChangedRequest) {},
		}).Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: srv.URL}, nil))(t)
		t.Cleanup(func() { c.Close() })
		select {
		case <-listens:
		case <-time.After(10 * time.Second):
			t.Fatal("the program does not listen")
		}
		w.Shutdown()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := srv.Config.Shutdown(ctx); err != nil {
			t.Errorf("the server did not end: %v", err)
		}
	})
}

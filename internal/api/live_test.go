package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/emresimseeek/kura/internal/live"
)

// The program ends right after Goodbye, so by then every browser must know.
func TestGoodbye(t *testing.T) {
	each(t, func(w *world) {
		server := httptest.NewServer(w.Server)
		defer server.Close()
		header := http.Header{"Origin": {server.URL}, "Cookie": {sessionCookie + "=" + w.tokens["Olga"]}}
		ended := make(chan error, 20)
		for range cap(ended) {
			c, _, err := websocket.Dial(w.t.Context(), server.URL+prefix+"/live", &websocket.DialOptions{HTTPHeader: header})
			if err != nil {
				w.t.Fatal(err)
			}
			go func() {
				_, _, err := c.Read(w.t.Context())
				ended <- err
			}()
		}
		w.Shutdown()
		w.Goodbye()
		for range cap(ended) {
			if err := <-ended; websocket.CloseStatus(err) != websocket.StatusGoingAway {
				w.t.Errorf("a live connection ended with %v", err)
			}
		}
	})
}

// An open page learns from it that the server was updated.
func TestBuildOfTheWebApp(t *testing.T) {
	if got := buildOf(fstest.MapFS{}); got != "" {
		t.Errorf("without a web app the build is %q", got)
	}
	each(t, func(w *world) {
		w.appBuild = buildOf(fstest.MapFS{"index.html": {Data: []byte(`<head><meta name="app-build" content="0a1b"></head>`)}})
		server := httptest.NewServer(w.Server)
		defer server.Close()
		header := http.Header{"Origin": {server.URL}, "Cookie": {sessionCookie + "=" + w.tokens["Olga"]}}
		// It comes before what the page has missed.
		w.s.Live.Publish(live.Message{Kind: "issue.updated"}, func(string) bool { return true })
		c, _, err := websocket.Dial(w.t.Context(), server.URL+prefix+"/live?back=60000", &websocket.DialOptions{HTTPHeader: header})
		if err != nil {
			w.t.Fatal(err)
		}
		defer c.CloseNow()
		var first live.Message
		if err := wsjson.Read(w.t.Context(), c, &first); err != nil || first != (live.Message{Kind: live.Build, Build: "0a1b"}) {
			w.t.Errorf("the first message is %+v, %v", first, err)
		}
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, prefix+"/instance", nil))
		if !strings.Contains(rec.Body.String(), `"build":"0a1b"`) {
			w.t.Errorf("/instance answers %s", rec.Body)
		}
	})
}

package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/coder/websocket"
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
		if n := w.s.Live.Count(); n != 0 {
			w.t.Errorf("%d live connections are still open", n)
		}
		for range cap(ended) {
			if err := <-ended; websocket.CloseStatus(err) != websocket.StatusGoingAway {
				w.t.Errorf("a live connection ended with %v", err)
			}
		}
	})
}

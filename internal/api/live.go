package api

import (
	"context"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/emresimseeek/kura/internal/service"
)

const pingEvery = 30 * time.Second

func registerLive(r *router) {
	raw(r, "GET", "/live", "Open the live connection", r.live)
}

// live sends change messages to a signed-in browser. The connection ends when
// the browser is too slow or loses access; it then connects again.
func (srv *Server) live(w http.ResponseWriter, r *http.Request, a service.Actor) error {
	if err := a.Person(); err != nil {
		return err
	}
	sub := srv.s.Live.Subscribe(a.UserID)
	defer srv.s.Live.Unsubscribe(sub)
	// Accept checks the Origin header against the host and the base URL.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{hostOf(srv.s.Cfg.BaseURL)}})
	if err != nil {
		return nil // Accept has answered already.
	}
	defer c.CloseNow()
	ctx := c.CloseRead(r.Context())
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	timed := func(do func(context.Context) error) error {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return do(ctx)
	}
	for {
		var err error
		select {
		case <-ctx.Done():
			return nil
		case <-srv.stopped.Done():
			_ = c.Close(websocket.StatusGoingAway, "restarting")
			return nil
		case <-sub.Lagged:
			_ = c.Close(websocket.StatusTryAgainLater, "reconnect")
			return nil
		case m := <-sub.C:
			err = timed(func(ctx context.Context) error { return wsjson.Write(ctx, c, m) })
		case <-ping.C:
			err = timed(c.Ping)
		}
		if err != nil {
			return nil
		}
	}
}

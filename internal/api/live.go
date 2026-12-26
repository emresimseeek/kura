package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/service"
)

// pingEvery is also how often the session of a connection is looked up.
const pingEvery = 30 * time.Second

// tooManyConnections closes one connection too many of the same person. The
// range from 4000 is for applications, and the rest is the HTTP status.
const tooManyConnections websocket.StatusCode = 4429

func registerLive(r *router) {
	raw(r, "GET", "/live", "Open the live connection", r.live)
}

// live sends change messages to a signed-in browser. The connection ends when
// the browser is too slow or loses access; it then connects again. It also ends
// with the session.
func (srv *Server) live(w http.ResponseWriter, r *http.Request, a service.Actor) error {
	if err := a.Person(); err != nil {
		return err
	}
	// The middleware lets every GET pass, but this one stays open and cannot be
	// protected by the browser, so it has to come from our own pages like a write.
	handshake := &http.Request{Method: http.MethodPost, URL: r.URL, Host: r.Host, Header: r.Header}
	if err := srv.origins.Check(handshake); err != nil {
		return &service.Error{Status: http.StatusForbidden, Code: "bad_origin", Message: "This request came from another site"}
	}
	srv.lives.Add(1)
	defer srv.lives.Done()
	// Milliseconds since the page began to load its data. Anything else counts as none.
	back, _ := strconv.Atoi(r.URL.Query().Get("back"))
	sub := srv.s.Live.Subscribe(a.UserID, time.Duration(min(max(back, 0), 3_600_000))*time.Millisecond)
	if sub != nil {
		defer srv.s.Live.Unsubscribe(sub)
	}
	// The origin was checked above, in the same way as for other requests.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return nil // Accept has answered already.
	}
	defer c.CloseNow()
	if sub == nil {
		// Browsers show the code only of a connection that was open.
		_ = c.Close(tooManyConnections, "too many connections")
		return nil
	}
	ctx := c.CloseRead(r.Context())
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	timed := func(do func(context.Context) error) error {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return do(ctx)
	}
	if srv.stopped.Err() != nil {
		_ = c.Close(websocket.StatusGoingAway, "restarting")
		return nil
	}
	if srv.appBuild != "" {
		hello := live.Message{Kind: live.Build, Build: srv.appBuild}
		if err := timed(func(ctx context.Context) error { return wsjson.Write(ctx, c, hello) }); err != nil {
			return nil
		}
	}
	for {
		if srv.stopped.Err() != nil {
			_ = c.Close(websocket.StatusGoingAway, "restarting")
			return nil
		}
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
			err = timed(func(ctx context.Context) error { return srv.s.StillSignedIn(ctx, a) })
			if status, _, _ := service.StatusOf(err); err != nil && status == http.StatusUnauthorized {
				_ = c.Close(websocket.StatusPolicyViolation, "signed out")
				return nil
			}
			// A database that does not answer now is no reason to sign anyone out.
			err = timed(c.Ping)
		}
		if err != nil {
			return nil
		}
	}
}

package service

import (
	"context"
	"net/http"
	"runtime"
	"time"
)

// Preparing a text for visitors costs time that grows with its length, and anybody can ask for it.
// So a preparation ends when nobody waits for it any more, and only a few run at the same time.

const (
	// visitorMaxTarget is longer than any address that Kura understands: a short link stores at
	// most maxShortLinkPath bytes of path, and a heading or a query adds little to one. A longer
	// target is hidden like a private one, without being parsed.
	visitorMaxTarget = 4 * maxShortLinkPath
	// visitorHiddenTarget stands for a target that is not looked into and hidden like a private
	// one. No address is written like this.
	visitorHiddenTarget = "\x00hidden"
	// visitorOtherPages and visitorOtherBytes limit what one request reads of other pages to
	// know which of their files a page may show. A page shows files of a handful of them; the
	// files of the pages beyond these limits are hidden.
	visitorOtherPages = 10
	visitorOtherBytes = 1 << 20
	// visitorAnswerBytes limits the release notes that one list prepares. The list ends early
	// with what is beyond, and is read on from there.
	visitorAnswerBytes = 1 << 20
	// visitorLook is how many bytes are read between two looks at whether to go on.
	visitorLook = 4096
	// visitorWait is how long a preparation waits for one of the others to end.
	visitorWait = 2 * time.Second
)

var (
	errVisitorBusy     = &Error{Status: http.StatusServiceUnavailable, Code: "busy", Message: "Many public texts are being prepared. Try again in a moment"}
	errVisitorStopping = &Error{Status: http.StatusServiceUnavailable, Code: "busy", Message: "The server is stopping. Try again in a moment"}
)

// visitorSlots is how many texts are prepared at once: half of the processors, so that visitors
// leave the rest to those who have signed in.
func visitorSlots() int { return max(1, runtime.GOMAXPROCS(0)/2) }

// visitorWork is one preparation of a text. It counts how much the passes have read, which also
// says when to look again at whether the client is still there and the server still serves.
type visitorWork struct {
	ctx     context.Context
	stopped context.Context // ends when the server stops, or nil
	read    int
	next    int
	err     error
}

// step counts n bytes that were read, and reports whether to go on. A pass that is told to stop
// leaves its text half done, which whoever called it throws away.
func (w *visitorWork) step(n int) bool {
	if w == nil {
		return true
	}
	w.read += n
	if w.read >= w.next {
		w.next = w.read + visitorLook
		return w.look() == nil
	}
	return w.err == nil
}

// look says why to stop, or nil to go on.
func (w *visitorWork) look() error {
	switch {
	case w == nil || w.err != nil:
	// The context of a request does not end when the server is told to stop.
	case w.stopped != nil && w.stopped.Err() != nil:
		w.err = errVisitorStopping
	default:
		w.err = w.ctx.Err()
	}
	if w == nil {
		return nil
	}
	return w.err
}

// prepareForVisitors waits for a slot and calls fn with the work that it has to count. The result
// of fn counts only when the error is nil.
func (s *Service) prepareForVisitors(ctx context.Context, fn func(w *visitorWork) error) error {
	select {
	case s.visitorTurns <- struct{}{}:
	default:
		wait := time.NewTimer(s.visitorWait)
		defer wait.Stop()
		select {
		case s.visitorTurns <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		case <-s.StoppingDone():
			return errVisitorStopping
		case <-wait.C:
			return errVisitorBusy
		}
	}
	defer func() { <-s.visitorTurns }()
	w := &visitorWork{ctx: ctx, stopped: s.stopped}
	if !w.step(0) {
		return w.err
	}
	if err := fn(w); err != nil {
		return err
	}
	return w.err
}

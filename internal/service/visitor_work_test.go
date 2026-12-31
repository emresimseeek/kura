package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/config"
)

// visitorService prepares texts that need no database.
func visitorService() *Service {
	stopped, stop := context.WithCancel(context.Background())
	return &Service{
		Cfg:          config.Config{BaseURL: "http://kura.test"},
		visitorTurns: make(chan struct{}, 1), visitorWait: time.Minute,
		stopped: stopped, stop: stop,
	}
}

var visitorWiki = visitorResolver{publicSpaceID: "space", fileURL: func(string) (string, bool) { return "", false }}

// readFor returns how much both passes read of a text: that of the filter and that which looks
// for the files a page shows.
func readFor(t *testing.T, md string) (filter, files int) {
	t.Helper()
	s := visitorService()
	w := &visitorWork{ctx: t.Context()}
	if _, err := s.filterForVisitor(w, nil, md, visitorWiki); err != nil {
		t.Fatal(err)
	}
	f := &visitorWork{ctx: t.Context()}
	shownFileIDsInMarkdown(f, s.Cfg.BaseURL, md, "space")
	return w.read, f.read
}

// Long texts are prepared in time that grows with their length, whatever they are made of. The
// texts repeat what opens a construct, alone and mixed, with and without what closes it.
func TestVisitorTextWorkGrowsWithLength(t *testing.T) {
	type text struct{ open, close string }
	shapes := []text{
		{"[", ""}, {"![", ""}, {"](", ""}, {"<", ""}, {"(", ""}, {"`", ""}, {"<!--", ""}, {"\\", ""},
		{"[a](", ""}, {"[a](<", ""}, {"[a](b \"", ""}, {"[a](b '", ""}, {"[a](b (", ""}, {"[a][", ""}, {"[x]: ", ""},
		{`<a href="/p/x">`, ""}, {`<a x="`, ""}, {"- <a x=\"\n", ""}, {"> - [\n", ""}, {"- [a](\n", ""},
		{"[", "]"}, {"[a](", ")"}, {"![a](", ")"}, {"](", ")"}, {"[a](/p/", ")"}, {"[a](<", ">)"}, {"[a](<", ")"},
		{"[a](b \"", "\")"}, {"[a](x ", ")"}, {"[![", "](x)](y)"}, {"[@![", "](x)](y)"}, {"- [", "]"}, {"- [a](", ")\n"},
		{"> [a](", ")"}, {"[a][", "]"}, {"(", ")"}, {"<a ", ">"}, {"`", "` "}, {"[a]( ![b](<c> [d](", ") )"},
		{"\\[[a](/p/x)", ""}, {"[a](/api/v1/files/f) ", ""}, {"[a]: /p/x\n", ""}, {"A-1 ", ""}, {"- `A-1` [", ""},
	}
	const small = 20_000
	for _, shape := range shapes {
		build := func(size int) string {
			n := size / (len(shape.open) + len(shape.close))
			return strings.Repeat(shape.open, n) + strings.Repeat(shape.close, n)
		}
		one, oneFiles := readFor(t, build(small))
		two, twoFiles := readFor(t, build(2*small))
		for _, pass := range []struct {
			name     string
			one, two int
		}{{"filter", one, two}, {"files", oneFiles, twoFiles}} {
			// Twice the text is about twice the work, and the work is a few times the text.
			if pass.two > pass.one*5/2+visitorLook || pass.two > 160*2*small {
				t.Errorf("%s of %q…%q read %d bytes for %d and %d for %d", pass.name, shape.open, shape.close,
					pass.one, small, pass.two, 2*small)
			}
		}
	}
}

// A target longer than any address is hidden like a private one, wherever it goes.
func TestVisitorTextHidesTooLongTargets(t *testing.T) {
	s := visitorService()
	long := "https://elsewhere.test/" + strings.Repeat("a", visitorMaxTarget)
	short := "https://elsewhere.test/" + strings.Repeat("a", visitorMaxTarget-100)
	for name, md := range map[string]string{
		"link":       "[words](" + long + ")",
		"picture":    "![words](<" + long + ">)",
		"definition": "[words]: " + long + "\n\n[words]",
		"bare":       "see " + long,
		"tag":        `<a href="` + long + `">words</a>`,
		"refused":    "[words](" + long + " and more)",
	} {
		out, err := s.filterTextForVisitor(t.Context(), nil, md, visitorWiki)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "elsewhere.test") || !strings.Contains(out, visitorSignInURL) && name != "definition" {
			t.Errorf("%s with a long target: %.200q", name, out)
		}
	}
	md := "[words](" + short + ")"
	if out, err := s.filterTextForVisitor(t.Context(), nil, md, visitorWiki); err != nil || out != md {
		t.Errorf("a link below the limit changed: %v %.200q", err, out)
	}
}

// leaving is a context that calls leave when it is looked at for the given time.
type leaving struct {
	context.Context
	looks *int
	at    int
	leave func()
}

func (l leaving) Err() error {
	if *l.looks++; *l.looks == l.at {
		l.leave()
	}
	return l.Context.Err()
}

// The work ends when the client has left, and when the server stops: the context of a request
// does not end for that.
func TestVisitorTextEndsWithoutAReader(t *testing.T) {
	md := strings.Repeat("[a](", 20_000) + strings.Repeat(")", 20_000)
	whole, _ := readFor(t, md)
	for name, c := range map[string]struct {
		leave func(s *Service, cancel context.CancelFunc)
		want  error
	}{
		"the client leaves":  {func(_ *Service, cancel context.CancelFunc) { cancel() }, context.Canceled},
		"the server is told": {func(s *Service, _ context.CancelFunc) { s.Shutdown() }, errVisitorStopping},
	} {
		s := visitorService()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		looks, stoppedAt := 0, 0
		var w *visitorWork
		reader := leaving{ctx, &looks, 4, func() {
			stoppedAt = w.read
			c.leave(s, cancel)
		}}
		w = &visitorWork{ctx: reader, stopped: s.stopped}
		out, err := s.filterForVisitor(w, nil, md, visitorWiki)
		if !errors.Is(err, c.want) || out != "" {
			t.Errorf("%s: %v, %d bytes of text", name, err, len(out))
		}
		// What was under way is finished, such as the step that is read then, and no more.
		if stoppedAt == 0 || w.read-stoppedAt > 2*len(md) || w.read >= whole {
			t.Errorf("%s after %d bytes: read %d of %d", name, stoppedAt, w.read, whole)
		}
		if _, err := s.filterTextForVisitor(ctx, nil, md, visitorWiki); !errors.Is(err, c.want) {
			t.Errorf("%s, asked again: %v", name, err)
		}
	}
}

func TestVisitorTextTakesTurns(t *testing.T) {
	s := visitorService()
	s.visitorTurns <- struct{}{} // another text is being prepared
	s.visitorWait = 0
	if _, err := s.filterTextForVisitor(t.Context(), nil, "words", visitorWiki); !errors.Is(err, errVisitorBusy) {
		t.Errorf("no turn: %v", err)
	}
	if _, err := s.shownFiles(t.Context(), "words", "space"); !errors.Is(err, errVisitorBusy) {
		t.Errorf("no turn for the files: %v", err)
	}
	if _, err := s.publicText(t.Context(), "words"); !errors.Is(err, errVisitorBusy) {
		t.Errorf("no turn for a text of a board: %v", err)
	}
	s.visitorWait = time.Minute
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.filterTextForVisitor(gone, nil, "words", visitorWiki); !errors.Is(err, context.Canceled) {
		t.Errorf("waiting without a client: %v", err)
	}
	s.Shutdown()
	if _, err := s.filterTextForVisitor(t.Context(), nil, "words", visitorWiki); !errors.Is(err, errVisitorStopping) {
		t.Errorf("waiting while the server stops: %v", err)
	}
	<-s.visitorTurns
	s = visitorService()
	for range 2 { // a turn is given back
		if out, err := s.filterTextForVisitor(t.Context(), nil, "words", visitorWiki); err != nil || out != "words" {
			t.Errorf("with a turn: %q %v", out, err)
		}
	}
}

// publicText takes out every link into this server, also behind brackets that are never closed,
// which it reads once and not again for each link.
func TestPublicText(t *testing.T) {
	s := visitorService()
	for md, want := range map[string]string{
		"a ![one](/api/v1/files/f) b":                    "a  b",
		"[@Mia](/u/abc) and [two](http://kura.test/p/x)": "@… and …",
		"[see [1] here](/w/s/issue/A-1) out":             "see [1] here out",
		"[out](https://elsewhere.test/p/x)":              "[out](https://elsewhere.test/p/x)",
		"[a]( <http://kura.test/api/v1/files/f> ) end":   "… end",
		`[a \] b](/settings)`:                            `a \] b`,
		"[r]: /p/x\ntext":                                "\ntext",
		`[ [one](/p/x)`:                                  `[ …`,
		`\[[one](/p/x)\[[two](/p/y)`:                     `\[…\[…`,
	} {
		if got := publicTextIn(nil, s.Cfg.BaseURL, md); got != want {
			t.Errorf("publicText(%q) = %q, want %q", md, got, want)
		}
	}
	// Long ones end: each of these took minutes when every link was searched from its bracket on.
	for _, unit := range []string{`\[[a](/p/x)`, `[a](/p/x) `, `![a](/p/x`, `[[a](`, `[a](/`} {
		publicTextIn(nil, s.Cfg.BaseURL, strings.Repeat(unit, 400_000/len(unit)))
	}
}

// A text of a public board ends between two of its rules when nobody reads it any more.
func TestPublicTextEndsWithoutAReader(t *testing.T) {
	md := strings.Repeat("[a](/p/x) ", 20_000)
	whole := &visitorWork{ctx: t.Context()}
	publicTextIn(whole, "http://kura.test", md)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	looks := 0
	w := &visitorWork{ctx: leaving{ctx, &looks, 2, cancel}}
	if out := publicTextIn(w, "http://kura.test", md); out != "" || !errors.Is(w.err, context.Canceled) || w.read >= whole.read {
		t.Errorf("%d bytes of text, %v, read %d of %d", len(out), w.err, w.read, whole.read)
	}
}

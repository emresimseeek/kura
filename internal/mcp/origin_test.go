package mcp

import (
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/service"
)

// An agent hears where a task is from, and when the issue there is over.
func TestOriginOfTask(t *testing.T) {
	gone, hidden, refused := "deleted", "hidden", "1 box is still open"
	for _, x := range []struct {
		g    service.IssueGitHub
		done bool
		note string
	}{
		{service.IssueGitHub{State: "open", Waiting: 3}, false, ""},
		{service.IssueGitHub{State: "closed"}, true, ""},
		{service.IssueGitHub{State: "closed"}, false, "closed at GitHub, so ask"},
		{service.IssueGitHub{State: "closed", Refused: &refused}, false, refused},
		{service.IssueGitHub{State: "open", Gone: &gone}, false, "It was deleted at GitHub"},
		{service.IssueGitHub{State: "open", Gone: &hidden}, false, "no longer be seen"},
	} {
		got := originView(&x.g, x.done, false)
		if got.From != fromGitHub || got.State != x.g.State || !strings.Contains(got.Note, x.note) || (x.note == "") != (got.Note == "") {
			t.Errorf("%+v, done %v: %+v", x.g, x.done, got)
		}
	}
	if originView(nil, false, false) != nil {
		t.Error("a task that was made here is from GitHub")
	}
	if got := originView(nil, false, true); got == nil || got.From != fromGitHub || got.Note == "" {
		t.Errorf("a copy of one by a stranger: %+v", got)
	}
}

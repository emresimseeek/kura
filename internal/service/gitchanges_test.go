package service

import (
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github"
)

func TestSinceTag(t *testing.T) {
	row := func(tag string, at int64) gitRelease {
		return gitRelease{Tag: tag, PublishedAt: &at, SHA: new("a")}
	}
	hotfix, main := row("v1.3.1", 500), row("v1.4.0", 400)
	rows := []gitRelease{row("v1.3.0", 300), main, hotfix}
	// Seen at once or one by one: when v1.4.0 came out there was no v1.3.1 yet.
	if got := sinceTag(main, rows, 100); got != "v1.3.0" {
		t.Errorf("a later hotfix counts: %s", got)
	}
	if got := sinceTag(hotfix, rows, 100); got != "v1.3.0" {
		t.Errorf("hotfix: %s", got)
	}
	// The past is seen as a whole.
	if got := sinceTag(main, rows, 1000); got != "v1.3.1" {
		t.Errorf("in the past: %s", got)
	}
	// Without its tag there is nothing to compare with.
	rows[0].SHA = nil
	if got := sinceTag(main, rows, 100); got != "" {
		t.Errorf("a tag that is gone: %s", got)
	}
}

func TestPullOf(t *testing.T) {
	for _, x := range []struct {
		pulls []github.PullRef
		want  int64
	}{
		{nil, 0},
		{[]github.PullRef{{Number: 1, Base: "main"}}, 0},
		{[]github.PullRef{{Number: 1, Merged: true, Base: "feature"}, {Number: 2, Merged: true, Base: "main"}, {Number: 3, Merged: true, Base: "main"}}, 2},
		{[]github.PullRef{{Number: 1, Merged: true, Base: "feature"}, {Number: 2, Base: "main"}}, 1},
	} {
		if got := pullOf(github.Commit{Pulls: x.pulls}, "main"); got != x.want {
			t.Errorf("%v: got %d, want %d", x.pulls, got, x.want)
		}
	}
}

func TestTextsFromOutsideFit(t *testing.T) {
	if got := gitLine(" a\nb\u202e"+strings.Repeat("ü", 100), 10); got != "a büüüüü" {
		t.Errorf("line %q", got)
	}
	if got := fitNotes(strings.Repeat("a", maxBody-1) + "ü"); len(got) != maxBody-1 {
		t.Errorf("%d bytes", len(got))
	}
	if got := fitNotes("a\r\nb\x00"); got != "a\nb" {
		t.Errorf("notes %q", got)
	}
}

func TestTagFor(t *testing.T) {
	for _, x := range []struct{ name, last, want string }{
		{"1.4.0", "v1.3.0", "v1.4.0"}, {"1.4.0", "1.3.0", "1.4.0"}, {"v1.4.0", "1.3.0", "v1.4.0"}, {"1.4.0", "", "1.4.0"}, {"Big spring", "v1.3.0", "Big-spring"},
	} {
		if got := tagFor(x.name, strings.Fields(x.last)); got != x.want {
			t.Errorf("%s after %s: %s", x.name, x.last, got)
		}
	}
}

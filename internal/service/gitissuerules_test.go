package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/refs"
)

func TestTextOfGitHubHere(t *testing.T) {
	const web = "https://github.com/nova-works/rocket/issues/"
	keys := map[int64]string{7: "NOVA-3"}
	for in, want := range map[string]string{
		"See #7 and #8.":                       "See NOVA-3 and [#8](" + web + "8).",
		"nova-works/rocket#7, Nova-Works/x#7":  "NOVA-3, [Nova-Works/x#7](https://github.com/Nova-Works/x/issues/7)",
		"`#7` and ``a ` #7``, then #7":         "`#7` and ``a ` #7``, then NOVA-3",
		"a ` that never ends #7":               "a ` that never ends NOVA-3",
		"```\n#7\n```\n#7":                     "```\n#7\n```\nNOVA-3",
		"````\n```\n#7\n````\n#7":              "````\n```\n#7\n````\nNOVA-3",
		"- ```go\n  #7\n  ```\n":               "- ```go\n  #7\n  ```\n",
		"`code over\nlines #7` #7":             "`code over\nlines #7` NOVA-3",
		"`open\n\nnext #7":                     "`open\n\nnext NOVA-3",
		"[the #7](https://example.com/#7)":     "[the #7](https://example.com/#7)",
		"https://example.com/a#7 www.x.org/#7": "https://example.com/a#7 www.x.org/#7",
		"<a title=\"#7\">":                     "<a title=\"#7\">",
		"\\#7 &#7; a#7 1#7 ##7 #07 #7a":        "\\#7 &#7; a#7 1#7 ##7 #07 #7a",
		"(#7)":                                 "(NOVA-3)",
		"# 7\n#7":                              "# 7\nNOVA-3",
		"[docs](/docs/a.md)":                   "[docs](https://github.com/docs/a.md)",
		"[docs]( </docs/a.md> \"/x\")":         "[docs]( <https://github.com/docs/a.md> \"/x\")",
		"[docs][d]\n\n> - [d]: /docs/a.md":     "[docs][d]\n\n> - [d]: https://github.com/docs/a.md",
		"a[0]: /tmp and [x](a/b)":              "a[0]: /tmp and [x](a/b)",
		// So GitHub writes a picture that somebody pastes.
		`<img width="820" height="240" alt="Image" src="https://github.com/user-attachments/assets/1" /> #7`:       "![Image](https://github.com/user-attachments/assets/1) NOVA-3",
		"a <IMG src='/x/y/raw/a.png?b=1&amp;c=2'>":                                                                 "a ![](https://github.com/x/y/raw/a.png?b=1&c=2)",
		"<img alt=\"a > b](c) #7\"\nsrc=https://x.org/a>":                                                          "![a b c 7](https://x.org/a)",
		"`<img src=\"https://x.org/a\">`":                                                                          "`<img src=\"https://x.org/a\">`",
		"```\n<img src=\"https://x.org/a\">\n```\n":                                                                "```\n<img src=\"https://x.org/a\">\n```\n",
		"<img src=\"https://x.org/a)b\"> <img> <img data-src=\"https://x.org/a\"> <image src=\"https://x.org/a\">": "<img src=\"https://x.org/a)b\"> <img> <img data-src=\"https://x.org/a\"> <image src=\"https://x.org/a\">",
	} {
		if got := textHere(in, "nova-works/rocket", keys); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
	if got := namedNumbers("#9 #7 `#1` nova-works/rocket#9 other/one#3", "nova-works/rocket"); !slices.Equal(got, []int64{7, 9}) {
		t.Errorf("numbers %v", got)
	}
}

// Whatever a stranger writes, it is no mention, no page and no file of Kura.
func TestTextOfGitHubNamesNobody(t *testing.T) {
	const id = "0199a000-0000-7000-8000-000000000001"
	for _, in := range []string{
		"[@Olga](/u/" + id + ")", "[x](/p/" + id + ")", "[[x]](/p/" + id + ")", "![x](" + filesPath + id + ")", "[@Olga](" + filesPath + "/u/" + id + ")",
		"[@Olga](</u/" + id + ">)", "[@#8](/u/" + id + ")", "`[@Olga](/u/" + id + ")", "[@Olga](http://kura.test" + filesPath + id + ")",
		"<img alt=\"@Olga\" src=\"/u/" + id + "\">", "<img alt=\"@Olga\" src=\"&#47;p/" + id + "\">", "<img src=\"" + filesPath + id + "\">",
	} {
		got := textHere(in, "nova-works/rocket", nil)
		if found := refs.Parse(got); len(found.UserIDs)+len(found.PageIDs) > 0 {
			t.Errorf("%q became %q with %+v", in, got, found)
		}
		if strings.Contains(got, filesPath) {
			t.Errorf("%q shows a file: %q", in, got)
		}
	}
	// Markdown has more ways to write an address that begins with a slash.
	for _, slash := range []string{"/", `\/`, "&#47;", "&#0047;", "&#x2f;", "&#X2F;", "&sol;"} {
		for _, form := range []string{"[@Olga](%s)", "[@Olga]( %s )", "[@Olga](\t\n%s)", "[@Olga](<%s>)", "![x](\n<%s>)", "[@Olga][o]\n\n[o]: %s", "[@Olga][o]\n\n   [o]:<%s>", "[@Olga][o]\n\n- [x] [o]: %s", "[@Olga][o]\n\n1. > [o\\]]: %s 'title'"} {
			in := fmt.Sprintf(form, slash+"u/"+id)
			if want, got := fmt.Sprintf(form, github.Web+"/u/"+id), textHere(in, "nova-works/rocket", nil); got != want {
				t.Errorf("%q became %q", in, got)
			}
		}
	}
}

func TestTextOfGitHubStored(t *testing.T) {
	if got := gitTitle(" \x00 \n "); got != "(no title)" {
		t.Errorf("an empty title is %q", got)
	}
	if got := gitTitle("Two\r\nlines\t here"); got != "Two lines here" {
		t.Errorf("title %q", got)
	}
	long := gitText(strings.Repeat("ü", maxBody), "https://example.com")
	if len(long) > maxBody || !strings.HasSuffix(long, "[…](https://example.com)\n") || strings.Contains(long, "\uFFFD") {
		t.Errorf("a long text has %d bytes and ends with %q", len(long), long[len(long)-40:])
	}
	if got := gitText("a\r\nb\x00\xff", ""); got != "a\nb" {
		t.Errorf("text %q", got)
	}
}

func TestGitIssueChoice(t *testing.T) {
	at := time.UnixMilli(5000)
	open := github.Issue{State: github.Open, Labels: []string{"Bug"}, CreatedAt: at}
	closed := github.Issue{State: github.Closed, CreatedAt: at}
	for _, x := range []struct {
		in           GitIssueChoice
		open, closed bool
	}{
		{GitIssueChoice{State: "none"}, false, false},
		{GitIssueChoice{}, false, false},
		{GitIssueChoice{State: "open"}, true, false},
		{GitIssueChoice{State: "all"}, true, true},
		{GitIssueChoice{State: "all", Labels: []string{"other", "bug"}}, true, false},
		{GitIssueChoice{State: "all", Since: ptr(int64(5000))}, true, true},
		{GitIssueChoice{State: "all", Since: ptr(int64(5001))}, false, false},
	} {
		if x.in.has(open) != x.open || x.in.has(closed) != x.closed {
			t.Errorf("%+v has %v and %v", x.in, x.in.has(open), x.in.has(closed))
		}
	}
	for _, in := range []GitIssueChoice{{}, {State: "closed"}, {State: "all", Labels: make([]string, 101)}} {
		if codeOf(in.check()) != "invalid" {
			t.Errorf("%+v is allowed", in)
		}
	}
}

func TestGitIssueTextDue(t *testing.T) {
	for _, x := range []struct {
		name        string
		gi          gitIssue
		title, body bool
	}{
		{"nothing new", gitIssue{Revision: 2, AcceptedRevision: ptr(int64(2)), TitleFrom: "github", TextFrom: "github"}, false, false},
		{"both follow", gitIssue{Revision: 2, AcceptedRevision: ptr(int64(1)), TitleFrom: "github", TextFrom: "github"}, true, true},
		{"the title was changed here", gitIssue{Revision: 2, AcceptedRevision: ptr(int64(1)), TitleFrom: "own", TextFrom: "github"}, false, true},
		{"both were", gitIssue{Revision: 2, AcceptedRevision: ptr(int64(1)), TitleFrom: "own", TextFrom: "own"}, false, false},
		{"a stranger", gitIssue{Revision: 2, AcceptedRevision: ptr(int64(1)), TitleFrom: "github", TextFrom: "github", Outside: true}, false, false},
	} {
		if title, body := x.gi.textDue(); title != x.title || body != x.body {
			t.Errorf("%s: %v %v", x.name, title, body)
		}
	}
	added, removed := labelChange([]string{"bug", "Old"}, []string{"BUG", "new"})
	if !slices.Equal(added, []string{"new"}) || !slices.Equal(removed, []string{"Old"}) {
		t.Errorf("added %q, removed %q", added, removed)
	}
}

func TestLabelColor(t *testing.T) {
	for hex, want := range map[string]string{
		"d73a4a": "red", "ededed": "gray", "000000": "gray", "ffffff": "gray", "0075ca": "blue", "a2eeef": "teal", "7057ff": "indigo", "008672": "teal",
		"e4e669": "amber", "d876e3": "pink", "b060ff": "purple", "0e8a16": "green", "ff8c00": "orange", "ff69b4": "pink", "": "gray", "zzz": "gray",
	} {
		if got := labelColor(hex); got != want {
			t.Errorf("%s is %s, not %s", hex, got, want)
		}
	}
}

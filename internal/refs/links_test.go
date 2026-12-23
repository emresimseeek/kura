package refs

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestLinks(t *testing.T) {
	type example struct {
		Name, Markdown  string
		Links, Comments []string
	}
	kinds := map[LinkKind]string{WordsLink: "words", PictureLink: "picture", Definition: "definition", BracketsLink: "brackets"}
	for _, tt := range shared[example](t, "links.json") {
		t.Run(tt.Name, func(t *testing.T) {
			md := tt.Markdown
			if tt.Links != nil {
				got := []string{}
				for _, l := range Links(md) {
					got = append(got, strings.Join([]string{kinds[l.Kind], l.Of(md), l.Words.Of(md), l.Target.Of(md)}, " | "))
				}
				if !slices.Equal(got, tt.Links) {
					t.Errorf("%q\n got %q\nwant %q", md, got, tt.Links)
				}
			}
			var comments []string
			rest := md
			for _, c := range slices.Backward(Comments(md)) {
				comments = append([]string{c.Of(md)}, comments...)
				rest = rest[:c.From] + rest[c.To:]
			}
			if !slices.Equal(comments, tt.Comments) {
				t.Errorf("%q\n got %q\nwant %q", md, comments, tt.Comments)
			}
			if got := WithoutComments(md); got != rest {
				t.Errorf("without comments it is %q, want %q", got, rest)
			}
		})
	}
}

func TestRetarget(t *testing.T) {
	const md = "[![a](x.md 't')](<x y.md#z>) `[b](x.md)` [c](x&amp;y\\_.md)\n\n[d]: x.md\n"
	var seen []string
	got := Retarget(md, func(_ Link, address string) (string, bool) {
		seen = append(seen, address)
		return "/" + url.PathEscape(address), address != "x&y_.md"
	})
	if want := "[![a](/x.md 't')](</x%20y.md%23z>) `[b](x.md)` [c](x&amp;y\\_.md)\n\n[d]: /x.md\n"; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if want := []string{"x.md", "x y.md#z", "x&y_.md", "x.md"}; !slices.Equal(seen, want) {
		t.Errorf("the addresses are %q, want %q", seen, want)
	}
}

// A long text that begins the same thing again and again, and never ends
// it. Reading the rest each time would take minutes.
func TestLinksThatNeverEnd(t *testing.T) {
	for _, part := range []string{
		"[", "![", "[a](", "[a](<", "[a](<b", "[a](b \"", "[a](b (", "[a](b(c) ", "[a](b", "](b", "<a:", "<!--", "a <!-- ", "`", "a`` ` ",
		"[a]: b\n", "[a]: <b", "- ", "> ", "- ```\n", "\n<!--", "<pre>\n", "<div>\n\n", "\\", "[a](b)", "[[a](b)",
	} {
		for _, md := range []string{strings.Repeat(part, 200_000/len(part)), strings.Repeat(part, 200_000/len(part)) + ") \" -->"} {
			Links(md)
			Comments(md)
		}
	}
}

package mdtext

import "testing"

func TestFoldLabel(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"  More   details\n\there  ", "More details here"},
		{"<script>alert(1)</script>", "&lt;script&gt;alert(1)&lt;/script&gt;"},
		{"R&D &amp; &#65; & a", "R&amp;D &amp;amp; &amp;#65; & a"},
		{"</summary><img src=x>", "&lt;/summary&gt;&lt;img src=x&gt;"},
	}
	for _, tc := range cases {
		if got := FoldLabel(tc.in); got != tc.want {
			t.Errorf("FoldLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTruncateMarkdownLeavesNoCodeSpanOpen(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"closed again", "a `<b>cd</b>` e", 6, "a `<b`"},
		{"nothing of it fits", "a `bcdef`", 3, "a"},
		{"longer fence", "``a`b`` x", 5, "``a``"},
		{"cut inside the closing run", "``abc`` x", 6, "``ab``"},
		{"after a closed fence", "```\nx\n```\n`abcdef`", 14, "```\nx\n```\n`ab`"},
		{"inside a fence", "```\na ` b\n```", 8, "```\na ` "},
		{"inside a quoted list fence", "- > ```sh\n  > echo `date`", 22, "- > ```sh\n  > echo `da"},
		{"escaped backtick", "\\`abc def", 5, "\\`abc"},
	}
	for _, tc := range cases {
		got, truncated := TruncateMarkdown(tc.in, tc.max)
		if got != tc.want || !truncated {
			t.Errorf("%s: TruncateMarkdown(%q, %d) = %q, %v, want %q", tc.name, tc.in, tc.max, got, truncated, tc.want)
		}
		if len(got) > tc.max {
			t.Errorf("%s: %d bytes exceed %d", tc.name, len(got), tc.max)
		}
	}
}

func TestEmptyCodeWritesNoBackticks(t *testing.T) {
	for _, in := range []string{"", "\n"} {
		if got := InlineCodeSpanLines(in); got != "" {
			t.Errorf("InlineCodeSpanLines(%q) = %q, want nothing", in, got)
		}
	}
	if got := InlineCodeSpan("", false); got != "" {
		t.Errorf("InlineCodeSpan of nothing = %q", got)
	}
}

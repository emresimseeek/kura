package jira

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestConvertWikiExamples(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantMD    string
		wantUnk   map[string]int
		wantFiles []TextFileRef
		wantPpl   []TextPersonRef
		wantKeys  []string
		wantTrunc bool
		wantDepth bool
	}{
		{
			name:   "empty",
			input:  "",
			wantMD: "",
		},
		{
			name:   "headings and non-heading",
			input:  "h1. Big\nh3. Mid\nh6. Small\nh1.nospace",
			wantMD: "# Big\n\n### Mid\n\n###### Small\n\nh1.nospace",
		},
		{
			name:   "emphasis and word boundaries",
			input:  "*bold* _italic_ -strike- +ins+ ??cite?? ^sup^ ~sub~ {{mono}} snake_case foo-bar-baz 2 * 3 * 4",
			wantMD: "**bold** *italic* ~~strike~~ <u>ins</u> *cite* sup sub `mono` snake\\_case foo-bar-baz 2 \\* 3 \\* 4",
		},
		{
			name:   "mixed nested lists",
			input:  "* A\n*# One\n*# Two\n** Sub\n# B\n#* Bullet\n- Dash",
			wantMD: "- A\n  1. One\n  2. Two\n  - Sub\n\n1. B\n   - Bullet\n\n- Dash",
		},
		{
			name:   "table with header links images mono and exclamation",
			input:  "|| Col A || Col B ||\n| [Docs|https://example.com/a|Tip] | {{x|y}} |\n| Wow! | !shot.png|alt=Shot! |",
			wantMD: "| Col A | Col B |\n| --- | --- |\n| [Docs](https://example.com/a \"Tip\") | `x\\|y` |\n| Wow! | \\[Shot\\] |",
			wantFiles: []TextFileRef{
				{Name: "shot.png", Inline: true},
			},
		},
		{
			name:   "links mentions attachments anchors and unsafe schemes",
			input:  "[https://jira.example.com/browse/OPS-7] [Home|https://example.com/h(1)] [bad|javascript:alert(1)] [~alice] [~accountid:557058:abc] [^spec.pdf] [#top] [WIP]",
			wantMD: "[https://jira.example.com/browse/OPS-7](https://jira.example.com/browse/OPS-7) [Home](https://example.com/h%281%29) bad @alice @557058:abc \\[spec.pdf\\] top \\[WIP\\]",
			wantFiles: []TextFileRef{
				{Name: "spec.pdf", Inline: true},
			},
			wantPpl: []TextPersonRef{
				{ID: "alice", Name: "alice"},
				{ID: "557058:abc"},
			},
			wantKeys: []string{"OPS-7"},
		},
		{
			name:   "external and attached pictures vs plain bangs",
			input:  "!https://example.com/pic.png|alt=Logo! !my screenshot.png! Hello! World!",
			wantMD: "![Logo](https://example.com/pic.png) \\[my screenshot.png\\] Hello! World!",
			wantFiles: []TextFileRef{
				{Name: "Logo", URL: "https://example.com/pic.png", External: true, Inline: true},
				{Name: "my screenshot.png", Inline: true},
			},
		},
		{
			name:   "quotes bq and quote macro",
			input:  "bq. Single line\n\n{quote}\nFirst para\n\nSecond para\n{quote}",
			wantMD: "> Single line\n\n> First para\n>\n> Second para",
		},
		{
			name:   "color inline and block",
			input:  "This is {color:red}*hot*{color}.\n\n{color:#0052cc}\nLine one\n\nLine two\n{color}",
			wantMD: "This is **hot**.\n\nLine one\n\nLine two",
		},
		{
			name:   "rules escapes and forced line breaks",
			input:  "----\n\\*not bold\\* \\{not macro\\} \\\\ next\n1. not a list\n\\# not a list",
			wantMD: "---\n\n\\*not bold\\* {not macro}  \nnext\n1\\. not a list\n\\# not a list",
		},
		{
			name:   "code and noformat blocks with title language and backticks",
			input:  "{code:title=App.go|language=go}\nx := ```raw```\n{code}\n\n{noformat:title=Log}\n*raw* _text_ OPS-99\n{noformat}",
			wantMD: "**App.go**\n\n````go\nx := ```raw```\n````\n\n**Log**\n\n```\n*raw* _text_ OPS-99\n```",
		},
		{
			name:   "panel becomes callout with title and inner content",
			input:  "{panel:title=Warning: Check disk}\nRun {code}df -h{code}\n{panel}\n\n{panel}\nPlain note\n{panel}",
			wantMD: "> [!WARNING]\n> **Warning: Check disk**\n>\n> Run `df -h`\n\n> [!NOTE]\n> Plain note",
		},
		{
			name:   "sequential panels do not swallow middle text",
			input:  "{panel}First{panel}\n\nMiddle\n\n{panel}Second{panel}",
			wantMD: "> [!NOTE]\n> First\n\nMiddle\n\n> [!NOTE]\n> Second",
		},
		{
			name:   "unknown macros keep text and are counted",
			input:  "{toc}\n\n{custom}kept *bold*{custom}\n\n{jira:OPS-22}\n\nSet {a} and {\"k\": 1}.",
			wantMD: "kept **bold**\n\nOPS-22\n\nSet {a} and {\"k\": 1}.",
			wantUnk: map[string]int{
				"toc":    1,
				"custom": 1,
				"jira":   1,
			},
			wantKeys: []string{"OPS-22"},
		},
		{
			name:     "bare url is not mangled by underscores or hyphens",
			input:    "See https://example.com/my_page-v2-beta and https://example.com/browse/OPS-15.",
			wantMD:   "See https://example.com/my_page-v2-beta and https://example.com/browse/OPS-15.",
			wantKeys: []string{"OPS-15"},
		},
		{
			name:   "ordinary text cannot become mention page link html or callout",
			input:  "{quote}\n[!NOTE]\n[@Bob](/u/1) [Page](/p/2) <script>x</script> <!-- c -->\n{quote}",
			wantMD: "> \\[!NOTE\\]\n> \\[@Bob\\](/u/1) \\[Page\\](/p/2) \\<script\\>x\\</script\\> \\<!-- c --\\>",
		},
		{
			name:   "inline unknown macro paired on same line does not corrupt later bare tag",
			input:  "{badge}ok{badge} and later {badge}",
			wantMD: "ok and later",
			wantUnk: map[string]int{
				"badge": 2,
			},
		},
		{
			name:   "anchor macro recognized silently",
			input:  "{anchor:top}Hello",
			wantMD: "Hello",
		},
		{
			name:     "issue keys outside code only",
			input:    "OPS-1 *OPS_CORE-12* {{OPS-2}} OPS-3-rc",
			wantMD:   "OPS-1 **OPS\\_CORE-12** `OPS-2` OPS-3-rc",
			wantKeys: []string{"OPS-1", "OPS_CORE-12"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ConvertWiki(tc.input)
			if !utf8.ValidString(got.Markdown) {
				t.Fatalf("output is not valid UTF-8: %q", got.Markdown)
			}
			if got.Markdown != tc.wantMD {
				t.Fatalf("markdown mismatch:\ngot:  %q\nwant: %q", got.Markdown, tc.wantMD)
			}
			if !reflect.DeepEqual(got.Unknown, tc.wantUnk) {
				t.Fatalf("unknown mismatch:\ngot:  %v\nwant: %v", got.Unknown, tc.wantUnk)
			}
			if !reflect.DeepEqual(got.Files, tc.wantFiles) {
				t.Fatalf("files mismatch:\ngot:  %#v\nwant: %#v", got.Files, tc.wantFiles)
			}
			if !reflect.DeepEqual(got.People, tc.wantPpl) {
				t.Fatalf("people mismatch:\ngot:  %#v\nwant: %#v", got.People, tc.wantPpl)
			}
			if !reflect.DeepEqual(got.IssueKeys, tc.wantKeys) {
				t.Fatalf("issue keys mismatch:\ngot:  %v\nwant: %v", got.IssueKeys, tc.wantKeys)
			}
			if got.Truncated != tc.wantTrunc {
				t.Fatalf("truncated = %v, want %v", got.Truncated, tc.wantTrunc)
			}
			if got.DepthExceeded != tc.wantDepth {
				t.Fatalf("depthExceeded = %v, want %v", got.DepthExceeded, tc.wantDepth)
			}
		})
	}
}

func TestConvertWikiBoundsAndLinearTime(t *testing.T) {
	t.Run("oversized wiki input truncated on utf8 boundary", func(t *testing.T) {
		in := strings.Repeat("ğ", TextMaxBytes)
		got := ConvertWiki(in)
		if !got.Truncated {
			t.Fatal("expected Truncated = true")
		}
		if len(got.Markdown) > TextMaxBytes {
			t.Fatalf("len = %d, exceeds %d", len(got.Markdown), TextMaxBytes)
		}
		if !utf8.ValidString(got.Markdown) {
			t.Fatal("output is not valid UTF-8")
		}
	})

	t.Run("deep list and container nesting capped", func(t *testing.T) {
		got := ConvertWiki(strings.Repeat("*", TextMaxDepth+20) + " item")
		if !got.DepthExceeded {
			t.Fatal("expected DepthExceeded = true for deep list")
		}

		panels := strings.Repeat("{panel:title=x}\n", TextMaxDepth+20) + "hi\n" + strings.Repeat("{panel}\n", TextMaxDepth+20)
		gotP := ConvertWiki(panels)
		if !gotP.DepthExceeded {
			t.Fatal("expected DepthExceeded = true for deep panels")
		}
	})

	t.Run("hostile repeated tokens run quickly", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
		}{
			{"unclosed color", strings.Repeat("{color:red}x", 30_000)},
			{"unclosed unknown", strings.Repeat("{foo}x", 30_000)},
			{"unclosed mono", strings.Repeat("{{x", 30_000)},
			{"unclosed brackets", strings.Repeat("[x", 50_000)},
			{"unclosed bangs", strings.Repeat("!x", 50_000)},
			{"unclosed emphasis", strings.Repeat("*a _b -c ", 20_000)},
			{"many table pipes", "|" + strings.Repeat("x|", 50_000)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				start := time.Now()
				got := ConvertWiki(tc.in)
				if time.Since(start) > 2*time.Second {
					t.Fatalf("took too long: %v", time.Since(start))
				}
				if !utf8.ValidString(got.Markdown) {
					t.Fatal("output is not valid UTF-8")
				}
				if len(got.Markdown) > TextMaxBytes {
					t.Fatalf("len = %d, exceeds %d", len(got.Markdown), TextMaxBytes)
				}
			})
		}
	})
}

func FuzzConvertWiki(f *testing.F) {
	f.Add("h1. Title\n*bold* _em_ {{code}}\n{panel:title=Warn}Body{panel}")
	f.Add("{color:red}a{color}{code:go}x{code}[~u][^f.png]!i.png!")
	f.Add("*# a\n#* b\n||h||h||\n|a|b|")
	f.Add("{panel}" + strings.Repeat("{quote}", 120) + "deep")
	f.Add(string([]byte{0xff, '*', '[', '!', '{', '\\', '\\'}))
	f.Fuzz(func(t *testing.T, data string) {
		res := ConvertWiki(data)
		if !utf8.ValidString(res.Markdown) {
			t.Fatalf("invalid UTF-8 output for len=%d", len(data))
		}
		if len(res.Markdown) > TextMaxBytes {
			t.Fatalf("output exceeds TextMaxBytes: %d > %d", len(res.Markdown), TextMaxBytes)
		}
		if len(res.Files) > maxRefsPerKind || len(res.People) > maxRefsPerKind || len(res.IssueKeys) > maxRefsPerKind {
			t.Fatalf("ref slice exceeded bound: files=%d people=%d keys=%d", len(res.Files), len(res.People), len(res.IssueKeys))
		}
		if len(res.Unknown) > maxUnknownKinds+1 {
			t.Fatalf("unknown map exceeded bound: %d", len(res.Unknown))
		}
	})
}

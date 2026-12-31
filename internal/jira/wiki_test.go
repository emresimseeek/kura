package jira

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/mdtext"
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
			wantMD: "| Col A | Col B |\n| --- | --- |\n| [Docs](https://example.com/a \"Tip\") | `x\\|y` |\n| Wow! | ![Shot](jira-file:73686f742e706e67) |",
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
			input:  "{toc}\n\n{custom}kept *bold*{custom}\n\n{jira:OPS-22}\n\nGET /api/{id}/users ${name} https://x.example/{id}/y {foo:bar}\n\nSet {a} and {\"k\": 1}.",
			wantMD: "{toc}\n\n{custom}kept **bold**{custom}\n\n{jira:OPS-22}\n\nGET /api/{id}/users ${name} https://x.example/{id}/y {foo:bar}\n\nSet {a} and {\"k\": 1}.",
			wantUnk: map[string]int{
				"toc":    1,
				"custom": 2,
				"jira":   1,
				"id":     1,
				"name":   1,
				"foo":    1,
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
			name:   "inline unknown macro keeps both tags and does not corrupt later bare tag",
			input:  "{badge}ok{badge} and later {badge}",
			wantMD: "{badge}ok{badge} and later {badge}",
			wantUnk: map[string]int{
				"badge": 3,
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
		{
			name:   "mid-line code and noformat blocks and unclosed openers",
			input:  "Run this: {code:bash}\nls\n{code}\n\nThen *restart*",
			wantMD: "Run this:\n\n```bash\nls\n```\n\nThen **restart**",
		},
		{
			name:   "mid-line code in list heading bq and table cell",
			input:  "# Step {code}\nls\n{code}\n# Next\n\nh2. x {code}\n# comment\n{code}\n\nbq. x {code}\na\n{code}\n\n| a | hi {code}\n# comment\n{code} |",
			wantMD: "1. Step\n   ```\n   ls\n   ```\n2. Next\n\n## x\n\n```\n# comment\n```\n\n> x\n\n```\na\n```\n\n| a | hi `# comment` |\n| --- | --- |",
		},
		{
			name:   "unclosed code and noformat stay literal text",
			input:  "{code:bash}\nls\n\nThen *restart*\n\n{noformat}\nkeep",
			wantMD: "{code:bash}\nls\n\nThen **restart**\n\n{noformat}\nkeep",
		},
		{
			name:   "mid-line quote panel color and unknown macros",
			input:  "He said {quote}\nhello\n{quote}\nrest\n\nNote {panel:title=Warning}\nLine 1\n\nLine 2\n{panel}\nAfter\n\nA {color:red}hi\n\nbye{color} z\n\nB {custom}p\n\nq{custom} r",
			wantMD: "He said\n\n> hello\n\nrest\n\nNote\n\n> [!WARNING]\n> **Warning**\n>\n> Line 1\n>\n> Line 2\n\nAfter\n\nA\n\nhi\n\nbye\n\nz\n\nB {custom}p\n\nq{custom} r",
			wantUnk: map[string]int{
				"custom": 2,
			},
		},
		{
			name:   "emphasis nesting in both orders around underscore",
			input:  "_*bold italic*_ _+u+_ _-s-_ _??c??_ *a*_b_ *_both_*",
			wantMD: "***bold italic*** *<u>u</u>* *~~s~~* **c** **a***b* ***both***",
		},
		{
			name:   "wiki panel title keeps bare url unescaped and link tip pipe escaped in table",
			input:  "{panel:title=See https://example.com/a_b?x=1&y=2}\nbody\n{panel}\n\n| [a|https://x.example/?q=a|tip1|tip2] | ok |",
			wantMD: "> [!NOTE]\n> **See https://example.com/a_b?x=1&y=2**\n>\n> body\n\n| [a](https://x.example/?q=a \"tip1\\|tip2\") | ok |\n| --- | --- |",
		},
		{
			name:   "table row unclosed bang bracket and mono do not swallow separators",
			input:  "|a != b|yes|\n|!important|x|\n|arr[0|x|\n|{{unclosed|x|\n|a != b.c |!x|",
			wantMD: "| a != b | yes |\n| --- | --- |\n| !important | x |\n| arr\\[0 | x |\n| {{unclosed | x |\n| a != b.c | !x |",
		},
		{
			name:   "multi-line table cells join with br and unterminated row stays separate",
			input:  "|Steps|* one\n* two|\n|a\nb|c|\n\n|x|y\nPlain paragraph",
			wantMD: "| Steps | \\* one<br>\\* two |\n| --- | --- |\n| a<br>b | c |\n\n| x | y |\n| --- | --- |\n\nPlain paragraph",
		},
		{
			name:   "list continuation lines code and quote stay in item",
			input:  "# one\nmore\n# two\n\n# step\n{code}\nx\n{code}\n# next\n\n# first\n{quote}\nquoted\n{quote}\n# second",
			wantMD: "1. one\n   more\n2. two\n\n1) step\n   ```\n   x\n   ```\n2) next\n\n1. first\n   > quoted\n2. second",
		},
		{
			name:   "list items escape line-start syntax",
			input:  "* # foo\n* 1. foo\n* + foo\n* ----\n* - - -",
			wantMD: "- \\# foo\n- 1\\. foo\n- \\+ foo\n- \\----\n- \\- - -",
		},
		{
			name:   "trailing bang before wiki link and trailing heading hashes escaped",
			input:  "h1. Issue #\n\nh2. Issue ###\n\nLook![x|https://example.com]",
			wantMD: "# Issue \\#\n\n## Issue \\###\n\nLook\\![x](https://example.com)",
		},
		{
			name:   "lone quote or panel at line start counted once",
			input:  "{quote}\nhello\n\n{panel}\nworld",
			wantMD: "{quote}\nhello\n\n{panel}\nworld",
			wantUnk: map[string]int{
				"quote": 1,
				"panel": 1,
			},
		},
		{
			name:   "adjacent lists switch markers",
			input:  "# a\n# b\n\n# c\n\n* x\n\n* y",
			wantMD: "1. a\n2. b\n\n1) c\n\n- x\n\n* y",
		},
		{
			name:   "multiline code block in table cell emits one span per line",
			input:  "| h |\n| {code}\na|b\nc|d\n{code} |",
			wantMD: "| h |\n| --- |\n| `a\\|b`<br>`c\\|d` |",
		},
		{
			name:   "macro tags directly after bare urls are still parsed",
			input:  "{color:red}https://a.example/x{color}\n\n{quote}see https://a.example/x{quote}\n\nmiddle\n\n{quote}second{quote}\n\nsee https://a.example/x{code}\nls\n{code}\n\nprose\n\n{code}\nb\n{code}\n\nsee https://a.example/x{noformat}\nraw\n{noformat}\n\nsee https://a.example/x{panel:title=Note}\nhi\n{panel}\n\nsee https://x.example/{id}/y and https://a.example/x{color} and https://a.example/x{code}",
			wantMD: "https://a.example/x\n\n> see https://a.example/x\n\nmiddle\n\n> second\n\nsee https://a.example/x\n\n```\nls\n```\n\nprose\n\n```\nb\n```\n\nsee https://a.example/x\n\n```\nraw\n```\n\nsee https://a.example/x\n\n> [!NOTE]\n> **Note**\n>\n> hi\n\nsee https://x.example/{id}/y and https://a.example/x{color} and https://a.example/x{code}",
		},
		{
			name:   "unclosed mono before code block containing double braces",
			input:  "Templates start with {{ here.\n{code}\n{\"a\":{\"b\":1}}\n{code}\nrest\n\n{code}\nsecond\n{code}",
			wantMD: "Templates start with {{ here.\n\n```\n{\"a\":{\"b\":1}}\n```\n\nrest\n\n```\nsecond\n```",
		},
		{
			name:   "frame closer on table row and between continuation lines closes frame",
			input:  "{panel:title=x}\n||a||b||\n|1|2|{panel}\n\nafter\n\n{quote}|a|b|{quote}\n\nafter\n\n{panel:title=y}\n|a|b\n{panel}\ntext|\n\n{panel:title=z}\n|a|b\nc|{panel}\n\ndone",
			wantMD: "> [!NOTE]\n> **x**\n>\n> | a | b |\n> | --- | --- |\n> | 1 | 2 |\n\nafter\n\n> | a | b |\n> | --- | --- |\n\nafter\n\n> [!NOTE]\n> **y**\n>\n> | a | b |\n> | --- | --- |\n\ntext\\|\n\n> [!NOTE]\n> **z**\n>\n> | a | b<br>c |\n> | --- | --- |\n\ndone",
		},
		{
			name:   "repeated placeholders on one line and two lines keep text",
			input:  "GET /api/{id} and PUT /api/{id}\n\nGET /api/{id}\nPUT /api/{id}\n\n${name} ... ${name}",
			wantMD: "GET /api/{id} and PUT /api/{id}\n\nGET /api/{id}\nPUT /api/{id}\n\n${name} ... ${name}",
			wantUnk: map[string]int{
				"id":   4,
				"name": 2,
			},
		},
		{
			name:   "raw mailto text is escaped like ordinary text",
			input:  "mailto:![x](https://evil.example/p.png)@ mailto:[x](https://evil.example)@ mailto:a*b*c_d_e~~f~~`g`@",
			wantMD: "mailto:!\\[x\\](https://evil.example/p.png)@ mailto:\\[x\\](https://evil.example)@ mailto:a\\*b\\*c\\_d\\_e\\~f\\~\\`g\\`@",
		},
		{
			name:   "unclosed table row stops before panel opener and same-line macros merge",
			input:  "|unclosed\n{panel:title=z}\n|a|b\nc|{panel}\n\n|x|y\n{color:red}z{color}|\n\n|p|q\n{code}r{code}|",
			wantMD: "| unclosed |\n| --- |\n\n> [!NOTE]\n> **z**\n>\n> | a | b<br>c |\n> | --- | --- |\n\n| x | y<br>z |\n| --- | --- |\n\n| p | q<br>`r` |\n| --- | --- |",
		},
		{
			name:   "bare www with slash before dot escapes backticks and del ends refused url token",
			input:  "www.a/`x`.y http://\x7f, https://ok.example",
			wantMD: "www.a/\\`x\\`.y http://\x7f, https://ok.example",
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
		var distinctUnknown strings.Builder
		for i := range 80_000 {
			distinctUnknown.WriteByte('{')
			distinctUnknown.WriteByte(byte('a' + (i/17576)%26))
			distinctUnknown.WriteByte(byte('a' + (i/676)%26))
			distinctUnknown.WriteByte(byte('a' + (i/26)%26))
			distinctUnknown.WriteByte(byte('a' + i%26))
			distinctUnknown.WriteByte('}')
		}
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
			{"closed bold emphasis", strings.Repeat("*a* ", 125_000)},
			{"closed italic emphasis", strings.Repeat("_a_ ", 125_000)},
			{"closed strike emphasis", strings.Repeat("-a- ", 125_000)},
			{"closed underline emphasis", strings.Repeat("+a+ ", 125_000)},
			{"closed cite emphasis", strings.Repeat("??a?? ", 80_000)},
			{"closed sup emphasis", strings.Repeat("^a^ ", 125_000)},
			{"closed sub emphasis", strings.Repeat("~a~ ", 125_000)},
			{"deeply nested emphasis", strings.Repeat("*_", 10_000) + "a" + strings.Repeat("_*", 10_000)},
			{"many parameterized unknown openers", strings.Repeat("{ab:x}", 80_000) + "\n{ab}"},
			{"many parameterized color openers", strings.Repeat("{color:a}", 55_000) + "\n{color}"},
			{"many distinct unclosed unknown macros", distinctUnknown.String()},
			{"many table pipes", "|" + strings.Repeat("x|", 50_000)},
			{"wide table then empty rows", "|" + strings.Repeat("x|", 128) + "\n" + strings.Repeat("|\n", 240_000)},
			{"deep nested panels with many lines", strings.Repeat("{panel:title=x}\n", 100) + strings.Repeat("a\n", 240_000) + strings.Repeat("{panel}\n", 100)},
			{"list with many continuation lines", "* a\n" + strings.Repeat("b\n", 249_000)},
			{"list with many quote blocks", "* a\n" + strings.Repeat("{quote}\nb\n{quote}\n", 25_000)},
			{"list with many code blocks", "* a\n" + strings.Repeat("{code}\nb\n{code}\n", 25_000)},
			{"code blocks with pending table row", strings.Repeat("{code}\n{code}|x\n", 31_000)},
			{"quote blocks with pending table row", strings.Repeat("{quote}\n{quote}|x\n", 31_000)},
			{"color blocks with pending table row", strings.Repeat("{color:red}\n{color}|x\n", 22_500)},
			{"repeated http del", strings.Repeat("http://\x7f,", 55_000)},
			{"repeated www del", strings.Repeat("www.\x7f,", 55_000)},
			{"repeated www bracket", strings.Repeat("www.a[", 50_000) + "www.b.c"},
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

func TestConvertWikiKeepsCodeSpansApart(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"monospace spans that touch", "{{x}}{{`<img src=x>`}}", "`x` `` `<img src=x>` ``"},
		{"code macro after monospace", "{{a}}{code}b{code}{noformat}c{noformat}", "`a` `b` `c`"},
		{"span that ends a color", "{color:red}{{a}}{color}{{b}}", "`a` `b`"},
		{"markers that leave nothing", "{{a}}^{{b}}^", "`a` `b`"},
		{"empty code", "a {code}{code}{noformat}{noformat} b", "a  b"},
		{"empty code in a table", "|{code}{code}|x|", "|  | x |\n| --- | --- |"},
		{"empty code before a link", "Look!{code}{code}[x|https://example.com]", "Look\\![x](https://example.com)"},
	}
	for _, tc := range cases {
		if got := ConvertWiki(tc.in).Markdown; got != tc.want {
			t.Errorf("%s: ConvertWiki(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestConvertWikiCutClosesCodeSpan(t *testing.T) {
	// The escapes double the text, so that the limit falls into the code.
	body := strings.Repeat("<", TextMaxBytes/2-10) + "{{" + strings.Repeat("<", 100) + "}}"
	// Inside a macro the body is cut before the whole text is.
	for _, in := range []string{body, "{panel}\n" + body + "\n{panel}", "{quote}\n" + body + "\n{quote}", "{color:red}\n" + body + "\n{color}"} {
		got := ConvertWiki(in)
		if !got.Truncated || len(got.Markdown) > TextMaxBytes || !mdtext.EndsWithCodeSpan(got.Markdown) {
			t.Fatalf("%.10q: truncated %v, len %d, end %q", in, got.Truncated, len(got.Markdown), got.Markdown[len(got.Markdown)-30:])
		}
	}
}

// A link with a text of its own keeps the text and the name of its file.
func TestConvertWikiLabelledFileLinks(t *testing.T) {
	got := ConvertWiki("Look![Contract|^a.pdf] !b.png|alt=Login! [other.txt|^a.pdf]\n|[x|y|^a.pdf]|[^a.pdf]|\n\n[x\\|y|^a.pdf]").Markdown
	var found []string
	plain := MapFileLinks(got, func(image bool, label, target string) string {
		found = append(found, fmt.Sprintf("%v %s %s", image, label, target))
		return "<" + label + ">"
	})
	want := []string{"false Contract a.pdf", "true Login b.png", "false other.txt a.pdf"}
	if len(found) < len(want) || !slices.Equal(found[:len(want)], want) {
		t.Fatalf("links of %q: %q, want %q first", got, found, want)
	}
	if !strings.HasPrefix(plain, `Look\!<Contract> <Login> <other.txt>`) {
		t.Fatalf("text around the links: %q", plain)
	}
	// An escaped "!" in front of a link is text, not the sign of a picture.
	MapFileLinks(`Look\!`+FileLink(false, "x", "f"), func(image bool, _, _ string) string {
		if image {
			t.Error("an escaped ! made a picture")
		}
		return ""
	})
}

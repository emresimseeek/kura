package jira

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/mdtext"
)

func TestConvertADFExamples(t *testing.T) {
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
			name:   "empty and null",
			input:  `null`,
			wantMD: "",
		},
		{
			name:   "whitespace only",
			input:  "  \n\t ",
			wantMD: "",
		},
		{
			name:     "plain json string with key",
			input:    `"See OPS-12 and <script>x</script>"`,
			wantMD:   `See OPS-12 and \<script\>x\</script\>`,
			wantKeys: []string{"OPS-12"},
		},
		{
			name:     "invalid json keeps escaped text",
			input:    `{not json OPS-9 <b>hi</b>`,
			wantMD:   `{not json OPS-9 \<b\>hi\</b\>`,
			wantUnk:  map[string]int{"invalid_adf": 1},
			wantKeys: []string{"OPS-9"},
		},
		{
			name:    "non-object json root",
			input:   `[1,2,3]`,
			wantMD:  `\[1,2,3\]`,
			wantUnk: map[string]int{"invalid_adf": 1},
		},
		{
			name:   "paragraph and hardBreak with line-start escaping",
			input:  `{"version":1,"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"  # not heading"},{"type":"hardBreak"},{"type":"text","text":"1. not list"},{"type":"hardBreak"},{"type":"text","text":"1.5.0 stays plain"}]}]}`,
			wantMD: "\\# not heading  \n1\\. not list  \n1.5.0 stays plain",
		},
		{
			name:   "all headings clamped to 1..6",
			input:  `{"type":"doc","content":[{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"One"}]},{"type":"heading","attrs":{"level":3},"content":[{"type":"text","text":"Three"}]},{"type":"heading","attrs":{"level":9},"content":[{"type":"text","text":"Six"}]}]}`,
			wantMD: "# One\n\n### Three\n\n###### Six",
		},
		{
			name:   "marks merged across adjacent text nodes and whitespace moved outside",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"hello ","marks":[{"type":"strong"}]},{"type":"text","text":"world","marks":[{"type":"strong"}]},{"type":"text","text":" and "},{"type":"text","text":" em ","marks":[{"type":"em"}]},{"type":"text","text":" "},{"type":"text","text":"gone","marks":[{"type":"strike"}]},{"type":"text","text":" "},{"type":"text","text":"line","marks":[{"type":"underline"}]}]}]}`,
			wantMD: "**hello world** and  *em*  ~~gone~~ <u>line</u>",
		},
		{
			name:     "code mark and link mark",
			input:    `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"a` + "`" + `b","marks":[{"type":"code"},{"type":"link","attrs":{"href":"https://example.com/browse/OPS-42","title":"Tip"}}]}]}]}`,
			wantMD:   "[``a`b``](https://example.com/browse/OPS-42 \"Tip\")",
			wantKeys: []string{"OPS-42"},
		},
		{
			name:   "unsafe link href dropped and text preserved",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"click me","marks":[{"type":"link","attrs":{"href":"javascript:alert(1)"}}]}]}]}`,
			wantMD: "click me",
		},
		{
			name:   "documented style/layout marks recognized without html or unknown count",
			input:  `{"type":"doc","content":[{"type":"paragraph","marks":[{"type":"alignment","attrs":{"align":"center"}},{"type":"indentation","attrs":{"level":1}},{"type":"breakout","attrs":{"mode":"wide"}}],"content":[{"type":"text","text":"styled","marks":[{"type":"subsup","attrs":{"type":"sup"}},{"type":"textColor","attrs":{"color":"#ff0000"}},{"type":"backgroundColor","attrs":{"color":"#ffff00"}},{"type":"annotation","attrs":{"id":"a1","annotationType":"inlineComment"}},{"type":"dataConsumer","attrs":{"sources":["s1"]}},{"type":"fragment","attrs":{"localId":"f1"}},{"type":"fontSize","attrs":{"fontSize":"small"}},{"type":"border","attrs":{"color":"#000","size":1}}]}]}]}`,
			wantMD: "styled",
		},
		{
			name:   "blockquote escapes accidental callout",
			input:  `{"type":"doc","content":[{"type":"blockquote","content":[{"type":"paragraph","content":[{"type":"text","text":"[!WARNING]"}]}]}]}`,
			wantMD: `> \[!WARNING\]`,
		},
		{
			name:   "panels map to callouts",
			input:  `{"type":"doc","content":[{"type":"panel","attrs":{"panelType":"info"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Note body"}]}]},{"type":"panel","attrs":{"panelType":"success"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Tip body"}]}]},{"type":"panel","attrs":{"panelType":"warning"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Warn body"}]}]},{"type":"panel","attrs":{"panelType":"error"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Err body"}]}]}]}`,
			wantMD: "> [!NOTE]\n> Note body\n\n> [!TIP]\n> Tip body\n\n> [!WARNING]\n> Warn body\n\n> [!CAUTION]\n> Err body",
		},
		{
			name:   "expand and nestedExpand become bold title and body",
			input:  `{"type":"doc","content":[{"type":"expand","attrs":{"title":"Details [1]"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Body text"}]},{"type":"nestedExpand","attrs":{"title":"Inner"},"content":[{"type":"paragraph","content":[{"type":"text","text":"More"}]}]}]}]}`,
			wantMD: "**Details \\[1\\]**\n\nBody text\n\n**Inner**\n\nMore",
		},
		{
			name:   "bullet and ordered lists nested",
			input:  `{"type":"doc","content":[{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"Parent"}]},{"type":"orderedList","attrs":{"order":3},"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"Third"}]}]},{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"Fourth"}]}]}]}]}]}]}`,
			wantMD: "- Parent\n\n  3. Third\n  4. Fourth",
		},
		{
			name:   "taskList with taskItem and blockTaskItem",
			input:  `{"type":"doc","content":[{"type":"taskList","content":[{"type":"taskItem","attrs":{"state":"TODO"},"content":[{"type":"text","text":"Open task"}]},{"type":"blockTaskItem","attrs":{"state":"DONE"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Done line 1"}]},{"type":"paragraph","content":[{"type":"text","text":"Done line 2"}]}]}]}]}`,
			wantMD: "- [ ] Open task\n- [x] Done line 1\n\n  Done line 2",
		},
		{
			name:   "decisionList and decisionItem",
			input:  `{"type":"doc","content":[{"type":"decisionList","content":[{"type":"decisionItem","attrs":{"state":"DECIDED"},"content":[{"type":"text","text":"Use Markdown"}]},{"type":"decisionItem","attrs":{"state":"PENDING"},"content":[{"type":"text","text":"Pick icon"}]}]}]}`,
			wantMD: "- **Decision:** Use Markdown\n- **Decision (pending):** Pick icon",
		},
		{
			name:   "codeBlock chooses longer backtick fence and sanitizes language",
			input:  "{\"type\":\"doc\",\"content\":[{\"type\":\"codeBlock\",\"attrs\":{\"language\":\"go\\n```evil\"},\"content\":[{\"type\":\"text\",\"text\":\"x := ```hi```\"}]}]}",
			wantMD: "````go\nx := ```hi```\n````",
		},
		{
			name:   "rule",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Before"}]},{"type":"rule"},{"type":"paragraph","content":[{"type":"text","text":"After"}]}]}`,
			wantMD: "Before\n\n---\n\nAfter",
		},
		{
			name:   "table with header colspan rowspan and pipe escaping",
			input:  `{"type":"doc","content":[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","attrs":{"colspan":2},"content":[{"type":"paragraph","content":[{"type":"text","text":"A|B"}]}]},{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"C"}]}]}]},{"type":"tableRow","content":[{"type":"tableCell","attrs":{"rowspan":2},"content":[{"type":"paragraph","content":[{"type":"text","text":"Span"}]}]},{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"L1"},{"type":"hardBreak"},{"type":"text","text":"L2"}]}]},{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"R1"}]}]}]},{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"L3"}]}]},{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"R2"}]}]}]}]}]}`,
			wantMD: "| A\\|B |  | C |\n| --- | --- | --- |\n| Span | L1<br>L2 | R1 |\n|  | L3 | R2 |",
		},
		{
			name:   "nested table escapes cell separator so outer table keeps its columns",
			input:  `{"type":"doc","content":[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"Inner"}]}]},{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"Outer"}]}]}]},{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"A"}]}]},{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"B"}]}]}]},{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"C"}]}]},{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"D"}]}]}]}]}]},{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"Right"}]}]}]}]}]}`,
			wantMD: "| Inner | Outer |\n| --- | --- |\n| A \\| B<br>C \\| D | Right |",
		},
		{
			name:   "mediaSingle with caption mediaGroup and mediaInline",
			input:  `{"type":"doc","content":[{"type":"mediaSingle","content":[{"type":"media","attrs":{"id":"file-1","type":"file","collection":"col","alt":"shot.png"}},{"type":"caption","content":[{"type":"text","text":"Screenshot"}]}]},{"type":"mediaGroup","content":[{"type":"media","attrs":{"id":"file-2","type":"file","__fileName":"log.txt"}},{"type":"media","attrs":{"type":"external","url":"https://example.com/pic.png","alt":"ext"}}]},{"type":"paragraph","content":[{"type":"text","text":"See "},{"type":"mediaInline","attrs":{"id":"file-3","type":"file","alt":"inline.pdf"}}]}]}`,
			wantMD: "\\[shot.png\\]\n*Screenshot*\n\n\\[log.txt\\]\n\n![ext](https://example.com/pic.png)\n\nSee \\[inline.pdf\\]",
			wantFiles: []TextFileRef{
				{ID: "file-1", Name: "shot.png", Collection: "col"},
				{ID: "file-2", Name: "log.txt"},
				{Name: "ext", URL: "https://example.com/pic.png", External: true},
				{ID: "file-3", Name: "inline.pdf", Inline: true},
			},
		},
		{
			name:   "mention emoji date status placeholder",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"mention","attrs":{"id":"acc-1","text":"@Alice [Admin]"}},{"type":"text","text":" "},{"type":"emoji","attrs":{"shortName":":rocket:","text":"🚀"}},{"type":"text","text":" "},{"type":"date","attrs":{"timestamp":"1735689600000"}},{"type":"text","text":" "},{"type":"status","attrs":{"text":"In Progress","color":"blue"}},{"type":"text","text":" "},{"type":"placeholder","attrs":{"text":"Add note"}}]}]}`,
			wantMD: "@Alice \\[Admin\\] 🚀 2025-01-01 \\[In Progress\\] Add note",
			wantPpl: []TextPersonRef{
				{ID: "acc-1", Name: "Alice [Admin]"},
			},
		},
		{
			name:     "inlineCard blockCard embedCard with browse key",
			input:    `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"inlineCard","attrs":{"url":"https://jira.example.com/browse/OPS_CORE-12"}}]},{"type":"blockCard","attrs":{"data":{"url":"https://example.com/doc","name":"Spec"}}},{"type":"embedCard","attrs":{"url":"https://example.com/a(b)"}}]}`,
			wantMD:   "[https://jira.example.com/browse/OPS\\_CORE-12](https://jira.example.com/browse/OPS_CORE-12)\n\n[Spec](https://example.com/doc)\n\n[https://example.com/a(b)](https://example.com/a%28b%29)",
			wantKeys: []string{"OPS_CORE-12"},
		},
		{
			name:   "layoutSection layoutColumn extension bodiedExtension inlineExtension syncBlock bodiedSyncBlock",
			input:  `{"type":"doc","content":[{"type":"layoutSection","content":[{"type":"layoutColumn","attrs":{"width":50},"content":[{"type":"paragraph","content":[{"type":"text","text":"Left"}]}]},{"type":"layoutColumn","attrs":{"width":50},"content":[{"type":"paragraph","content":[{"type":"text","text":"Right"}]}]}]},{"type":"extension","attrs":{"extensionType":"t","extensionKey":"k","text":"ExtText"}},{"type":"bodiedExtension","attrs":{"extensionType":"t","extensionKey":"k"},"content":[{"type":"paragraph","content":[{"type":"text","text":"BodiedExt"}]}]},{"type":"paragraph","content":[{"type":"inlineExtension","attrs":{"extensionType":"t","extensionKey":"k","text":"InlineExt"}}]},{"type":"syncBlock","attrs":{"resourceId":"r1"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Synced"}]}]},{"type":"bodiedSyncBlock","attrs":{"resourceId":"r2"},"content":[{"type":"paragraph","content":[{"type":"text","text":"BodiedSynced"}]}]}]}`,
			wantMD: "Left\n\nRight\n\nExtText\n\nBodiedExt\n\nInlineExt\n\nSynced\n\nBodiedSynced",
		},
		{
			name:   "unknown node and unknown mark keep text and are counted",
			input:  `{"type":"doc","content":[{"type":"weirdBox","content":[{"type":"paragraph","content":[{"type":"text","text":"kept","marks":[{"type":"sparkle"}]}]}]},{"type":"weirdLeaf","text":"leaf"},{"type":"paragraph","content":[{"type":"text","text":"ok"}]}]}`,
			wantMD: "kept\n\nleaf\n\nok",
			wantUnk: map[string]int{
				"weirdBox":     1,
				"weirdLeaf":    1,
				"mark:sparkle": 1,
			},
		},
		{
			name:   "ordinary text cannot forge mention page link html fold or entity",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"[@Bob](/u/1) [Doc](/p/2) <script>alert(1)</script> <!-- c --> &lt;x&gt; <details>"}]}]}`,
			wantMD: `\[@Bob\](/u/1) \[Doc\](/p/2) \<script\>alert(1)\</script\> \<!-- c --\> \&lt;x\&gt; \<details\>`,
		},
		{
			name:   "hostile colspan is capped",
			input:  `{"type":"doc","content":[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","attrs":{"colspan":999999999},"content":[{"type":"paragraph","content":[{"type":"text","text":"Wide"}]}]}]}]}]}`,
			wantMD: "| Wide |" + strings.Repeat("  |", maxTableCols-1) + "\n|" + strings.Repeat(" --- |", maxTableCols),
		},
		{
			name:     "issue keys ignore code and longer words",
			input:    `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"OPS-10 OPS-11-rc fooOPS-12 "},{"type":"text","text":"OPS-13","marks":[{"type":"code"}]},{"type":"text","text":" https://example.com/assets/IMG-99.png https://example.com/browse/OPS-14"}]}]}`,
			wantMD:   "OPS-10 OPS-11-rc fooOPS-12 `OPS-13` https://example.com/assets/IMG-99.png https://example.com/browse/OPS-14",
			wantKeys: []string{"OPS-10", "OPS-14"},
		},
		{
			name:   "utf16 surrogate pair decoded cleanly",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"\uD83D\uDE80 \uD800"}]}]}`,
			wantMD: "🚀 \uFFFD",
		},
		{
			name:   "bare urls stay unescaped outside link labels",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"See https://example.com/my_page?a=1&b=2 and https://example.com/a*b~c"}]},{"type":"expand","attrs":{"title":"Ref https://example.com/e_x?a=1&b=2"},"content":[{"type":"paragraph","content":[{"type":"placeholder","attrs":{"text":"https://example.com/p_x?a=1&b=2"}},{"type":"text","text":" "},{"type":"inlineCard","attrs":{"data":{"name":"https://example.com/c_x?a=1&b=2"}}},{"type":"text","text":" "},{"type":"inlineExtension","attrs":{"extensionType":"t","extensionKey":"k","text":"https://example.com/x_y?a=1&b=2"}}]}]},{"type":"weirdLeaf","text":"https://example.com/u_x?a=1&b=2"},{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"https://example.com/t_x?a=1|b=2&c=3"}]}]}]}]}]}`,
			wantMD: "See https://example.com/my_page?a=1&b=2 and https://example.com/a*b~c\n\n**Ref https://example.com/e_x?a=1&b=2**\n\nhttps://example.com/p_x?a=1&b=2 https://example.com/c_x?a=1&b=2 https://example.com/x_y?a=1&b=2\n\nhttps://example.com/u_x?a=1&b=2\n\n| https://example.com/t_x?a=1\\|b=2&c=3 |\n| --- |",
			wantUnk: map[string]int{
				"weirdLeaf": 1,
			},
		},
		{
			name:   "pipes in link url and title are safe inside tables",
			input:  `{"type":"doc","content":[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"Go","marks":[{"type":"link","attrs":{"href":"https://x.example/?q=a|b","title":"a|b"}}]}]}]},{"type":"tableCell","content":[{"type":"inlineCard","attrs":{"url":"https://x.example/?c=1|2"}}]},{"type":"tableCell","content":[{"type":"media","attrs":{"type":"external","url":"https://x.example/p.png?q=a|b","alt":"pic"}}]}]}]}]}`,
			wantMD: "| [Go](https://x.example/?q=a%7Cb \"a\\|b\") | [https://x.example/?c=1\\|2](https://x.example/?c=1%7C2) | ![pic](https://x.example/p.png?q=a%7Cb) |\n| --- | --- | --- |",
			wantFiles: []TextFileRef{
				{Name: "pic", URL: "https://x.example/p.png?q=a%7Cb", External: true},
			},
		},
		{
			name:   "taskItem escapes line-start syntax after checkbox",
			input:  `{"type":"doc","content":[{"type":"taskList","content":[{"type":"taskItem","attrs":{"state":"TODO"},"content":[{"type":"text","text":"# foo"}]},{"type":"taskItem","attrs":{"state":"DONE"},"content":[{"type":"text","text":"1. foo"}]}]}]}`,
			wantMD: "- [ ] \\# foo\n- [x] 1\\. foo",
		},
		{
			name:   "emphasis next to punctuation uses entity boundary",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Key:","marks":[{"type":"strong"}]},{"type":"text","text":"value"}]},{"type":"paragraph","content":[{"type":"text","text":"foo"},{"type":"text","text":"(bar)","marks":[{"type":"strong"}]}]},{"type":"paragraph","content":[{"type":"text","text":"Key:","marks":[{"type":"em"}]},{"type":"text","text":"value"}]},{"type":"paragraph","content":[{"type":"text","text":"foo"},{"type":"text","text":"(bar)","marks":[{"type":"em"}]}]},{"type":"paragraph","content":[{"type":"text","text":"Key:","marks":[{"type":"strike"}]},{"type":"text","text":"value"}]},{"type":"paragraph","content":[{"type":"text","text":"foo"},{"type":"text","text":"(bar)","marks":[{"type":"strike"}]}]}]}`,
			wantMD: "**Key:**&#118;alue\n\nfo&#111;**(bar)**\n\n*Key:*&#118;alue\n\nfo&#111;*(bar)*\n\n~~Key:~~&#118;alue\n\nfo&#111;~~(bar)~~",
		},
		{
			name:   "trailing bang before link and trailing hashes in heading are escaped",
			input:  `{"type":"doc","content":[{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"Issue #"}]},{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"C#"}]},{"type":"paragraph","content":[{"type":"text","text":"Look!"},{"type":"text","text":"x","marks":[{"type":"link","attrs":{"href":"https://example.com"}}]}]},{"type":"paragraph","content":[{"type":"text","text":"Look!"},{"type":"inlineCard","attrs":{"url":"https://example.com"}}]}]}`,
			wantMD: "# Issue \\#\n\n## C#\n\nLook\\![x](https://example.com)\n\nLook\\![https://example.com](https://example.com)",
		},
		{
			name:   "unknown children inside table list mediaGroup and codeBlock keep text",
			input:  `{"type":"doc","content":[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"H"}]}]}]},{"type":"weirdRow","text":"rowText"}]},{"type":"bulletList","content":[{"type":"weirdItem","text":"itemText"},{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"ok"}]}]}]},{"type":"mediaGroup","content":[{"type":"weirdMedia","text":"mediaText"}]},{"type":"codeBlock","attrs":{"language":"txt"},"content":[{"type":"text","text":"a\n"},{"type":"weirdCode","content":[{"type":"text","text":"b"}]}]}]}`,
			wantMD: "| H |\n| --- |\n| rowText |\n\n- itemText\n- ok\n\nmediaText\n\n```txt\na\nb\n```",
			wantUnk: map[string]int{
				"weirdRow":   1,
				"weirdItem":  1,
				"weirdMedia": 1,
				"weirdCode":  1,
			},
		},
		{
			name:   "empty extensions bad cards and unsafe external media are counted",
			input:  `{"type":"doc","content":[{"type":"extension","attrs":{"extensionKey":"myMacro"}},{"type":"bodiedExtension","attrs":{}},{"type":"paragraph","content":[{"type":"inlineExtension","attrs":{"extensionKey":"inl"}},{"type":"inlineCard","attrs":{"url":"javascript:alert(1)"}}]},{"type":"blockCard","attrs":{}},{"type":"embedCard","attrs":{"url":"ftp://example.com/x"}},{"type":"media","attrs":{"type":"external","url":"javascript:alert(1)"}}]}`,
			wantMD: "",
			wantUnk: map[string]int{
				"extension:myMacro": 1,
				"extension":         1,
				"extension:inl":     1,
				"inlineCard":        1,
				"blockCard":         1,
				"embedCard":         1,
				"media:external":    1,
			},
		},
		{
			name:   "unknown mark counted once when previous text had different marks",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"strong"}]},{"type":"text","text":"b","marks":[{"type":"em"},{"type":"sparkle"}]}]}]}`,
			wantMD: "**a***b*",
			wantUnk: map[string]int{
				"mark:sparkle": 1,
			},
		},
		{
			name:   "adjacent lists switch markers so Kura keeps them separate",
			input:  `{"type":"doc","content":[{"type":"orderedList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]},{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}]},{"type":"orderedList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"c"}]}]}]},{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"x"}]}]}]},{"type":"taskList","content":[{"type":"taskItem","attrs":{"state":"TODO"},"content":[{"type":"text","text":"t"}]}]}]}`,
			wantMD: "1. a\n2. b\n\n1) c\n\n- x\n\n* [ ] t",
		},
		{
			name:   "codeBlock in table cell emits one code span per line",
			input:  `{"type":"doc","content":[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"codeBlock","content":[{"type":"text","text":"a|b\nc|d"}]}]}]}]}]}`,
			wantMD: "| `a\\|b`<br>`c\\|d` |\n| --- |",
		},
		{
			name:   "mailto text is escaped like ordinary text",
			input:  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"mailto:![x](https://evil.example/p.png)@ mailto:[x](https://evil.example)@ mailto:*a* _b_ ~~c~~ ` + "`d`" + `@"}]}]}`,
			wantMD: "mailto:!\\[x\\](https://evil.example/p.png)@ mailto:\\[x\\](https://evil.example)@ mailto:\\*a\\* \\_b\\_ \\~\\~c\\~\\~ \\`d\\`@",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ConvertADF([]byte(tc.input))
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

func TestConvertADFBoundsAndHostileInput(t *testing.T) {
	t.Run("oversized single text node truncated cleanly on utf8 boundary", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"`)
		buf.WriteString(strings.Repeat("é", TextMaxBytes))
		buf.WriteString(`"}]}]}`)
		got := ConvertADF(buf.Bytes())
		if !got.Truncated {
			t.Fatal("expected Truncated = true")
		}
		if len(got.Markdown) > TextMaxBytes {
			t.Fatalf("len = %d, exceeds %d", len(got.Markdown), TextMaxBytes)
		}
		if !utf8.ValidString(got.Markdown) {
			t.Fatal("output is not valid UTF-8")
		}
		if got.Markdown == "" {
			t.Fatal("expected prefix of oversized text node to be preserved")
		}
	})

	t.Run("deep ADF nesting stops at TextMaxDepth", func(t *testing.T) {
		var buf bytes.Buffer
		for range TextMaxDepth + 20 {
			buf.WriteString(`{"type":"blockquote","content":[`)
		}
		buf.WriteString(`{"type":"paragraph","content":[{"type":"text","text":"deep"}]}`)
		for range TextMaxDepth + 20 {
			buf.WriteString(`]}`)
		}
		got := ConvertADF(buf.Bytes())
		if !got.DepthExceeded {
			t.Fatal("expected DepthExceeded = true")
		}
		if got.Unknown["max_depth"] == 0 {
			t.Fatalf("expected max_depth in Unknown, got %v", got.Unknown)
		}
	})

	t.Run("extreme raw json array nesting runs quickly", func(t *testing.T) {
		input := append(bytes.Repeat([]byte("["), 200_000), bytes.Repeat([]byte("]"), 200_000)...)
		start := time.Now()
		got := ConvertADF(input)
		if time.Since(start) > 2*time.Second {
			t.Fatalf("took too long: %v", time.Since(start))
		}
		if !got.DepthExceeded {
			t.Fatal("expected DepthExceeded = true")
		}
	})

	t.Run("distinct unknown kinds capped", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString(`{"type":"doc","content":[`)
		for i := range 300 {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(`{"type":"u`)
			buf.WriteString(strings.Repeat("x", 1+(i%5)))
			buf.WriteString(string(rune('a' + (i / 26))))
			buf.WriteString(string(rune('a' + (i % 26))))
			buf.WriteString(`","text":"t"}`)
		}
		buf.WriteString(`]}`)
		got := ConvertADF(buf.Bytes())
		if len(got.Unknown) > maxUnknownKinds+1 {
			t.Fatalf("unknown map grew too large: %d", len(got.Unknown))
		}
		if got.Unknown["other"] == 0 {
			t.Fatalf("expected overflow unknowns folded into 'other': %v", got.Unknown)
		}
	})

	t.Run("hostile url-like text runs quickly", func(t *testing.T) {
		cases := []struct {
			name string
			text string
		}{
			{"repeated mailto", strings.Repeat("mailto:a,", 50_000)},
			{"repeated http slash", strings.Repeat("http:///,", 50_000)},
			{"repeated www slash", strings.Repeat("www.a/,", 70_000)},
			{"repeated www no dot", strings.Repeat("www.a,", 70_000)},
			{"repeated www double dot", strings.Repeat("www.a..,", 60_000)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				input := []byte(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"` + tc.text + `"}]}]}`)
				start := time.Now()
				got := ConvertADF(input)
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

func FuzzConvertADF(f *testing.F) {
	f.Add([]byte(`{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Hello OPS-1"}]}]}`))
	f.Add([]byte(`{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableCell","attrs":{"colspan":9999,"rowspan":9999},"content":[]}]}]}`))
	f.Add([]byte(`[[[[[[[[[[[[[[[[`))
	f.Add([]byte(`"\uD800\uDC00"`))
	f.Add([]byte{0xff, 0xfe, '{', '"'})
	f.Fuzz(func(t *testing.T, data []byte) {
		res := ConvertADF(data)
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

func TestConvertADFLargeTable(t *testing.T) {
	table := func(cell string, rows int) []byte {
		row := `{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"` + cell + `"}]}]}]}`
		return []byte(`{"type":"doc","content":[{"type":"table","content":[` + strings.Repeat(row+",", rows-1) + row +
			`]},{"type":"paragraph","content":[{"type":"text","text":"after"}]}]}`)
	}

	t.Run("a table over half the limit is whole", func(t *testing.T) {
		got := ConvertADF(table(strings.Repeat("x", 1000), 300))
		if got.Truncated {
			t.Fatal("expected Truncated = false")
		}
		if n := strings.Count(got.Markdown, strings.Repeat("x", 1000)); n != 300 {
			t.Fatalf("rows = %d, want 300", n)
		}
		if !strings.HasSuffix(got.Markdown, "\n\nafter") {
			t.Fatal("the text after the table is lost")
		}
	})

	t.Run("a table over the limit keeps its start and says so", func(t *testing.T) {
		// Every "*" is escaped, so a row is 2000 bytes of Markdown.
		got := ConvertADF(table(strings.Repeat("*", 1000), 300))
		if !got.Truncated || len(got.Markdown) > TextMaxBytes {
			t.Fatalf("truncated = %v, len = %d", got.Truncated, len(got.Markdown))
		}
		if n := strings.Count(got.Markdown, strings.Repeat(`\*`, 1000)); n < 240 {
			t.Fatalf("whole rows = %d, want at least 240", n)
		}
	})

	t.Run("one cell over the limit does not take the table with it", func(t *testing.T) {
		got := ConvertADF(table(strings.Repeat("*", 260_000), 1))
		if !got.Truncated || !strings.HasPrefix(got.Markdown, `| \*\*`) || len(got.Markdown) < TextMaxBytes-10 {
			t.Fatalf("truncated = %v, len = %d", got.Truncated, len(got.Markdown))
		}
	})
}

func TestConvertADFCodeSpans(t *testing.T) {
	doc := func(inlines string) []byte {
		return []byte(`{"type":"doc","content":[{"type":"paragraph","content":[` + inlines + `]}]}`)
	}
	cases := []struct{ name, in, want string }{
		{
			"runs that differ only in emphasis",
			`{"type":"text","text":"a","marks":[{"type":"code"}]},{"type":"text","text":"b","marks":[{"type":"code"},{"type":"strong"}]}`,
			"`ab`",
		},
		{
			"a span inside an unknown node",
			`{"type":"text","text":"a","marks":[{"type":"code"}]},{"type":"x","content":[{"type":"text","text":"b","marks":[{"type":"code"}]}]}`,
			"`a` `b`",
		},
	}
	for _, tc := range cases {
		if got := ConvertADF(doc(tc.in)).Markdown; got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	empty := `{"type":"doc","content":[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableCell","content":[{"type":"codeBlock"}]}]}]}]}`
	if got := ConvertADF([]byte(empty)).Markdown; strings.Contains(got, "`") {
		t.Errorf("empty code block in a cell wrote backticks: %q", got)
	}

	// The escapes double the text, so that the limit falls into the code.
	long := `{"type":"text","text":"` + strings.Repeat("*", TextMaxBytes/2-10) + `"},{"type":"text","text":"` +
		strings.Repeat("<", 100) + `","marks":[{"type":"code"}]}`
	got := ConvertADF(doc(long))
	if !got.Truncated || len(got.Markdown) > TextMaxBytes || !mdtext.EndsWithCodeSpan(got.Markdown) {
		t.Errorf("cut left the code open: truncated %v, len %d, end %q", got.Truncated, len(got.Markdown), got.Markdown[len(got.Markdown)-30:])
	}
}

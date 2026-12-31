package confluence

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestConvertStorageExamples(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		wantMD    string
		wantPages []PageRef
		wantFiles []FileRef
		wantPpl   []PersonRef
		wantKeys  []string
		wantUnk   map[string]int
	}{
		{
			name:   "empty",
			in:     "   \n\t  ",
			wantMD: "",
		},
		{
			name:   "headings and trailing hashes",
			in:     "<h1>Main</h1><h2>Sub ##</h2><h3>Three</h3><h4>Four</h4><h5>Five</h5><h6>Six</h6><h2></h2>",
			wantMD: "# Main\n\n## Sub \\##\n\n### Three\n\n#### Four\n\n##### Five\n\n###### Six",
		},
		{
			name:   "inline marks and emphasis boundaries",
			in:     `<p><strong>Bold</strong>, <em>italic</em>, <b>b</b>, <i>i</i>, <del>gone</del>, <s>s</s>, <strike>st</strike>, <u>under</u>, <code>x := 1</code>, <kbd>Ctrl+C</kbd>, <span style="text-decoration: underline;">u2</span>, <span style="color: red;">red</span></p>`,
			wantMD: "**Bold**, *italic*, **b**, *i*, ~~gone~~, ~~s~~, ~~st~~, <u>under</u>, `x := 1`, `Ctrl+C`, <u>u2</u>, red",
		},
		{
			name:   "nested marks merged",
			in:     `<p><strong><em>a</em><em>b</em></strong> and <strong>Key:</strong>value and foo<strong>(bar)</strong> and <strong>End:</strong>https://example.com</p>`,
			wantMD: "***ab*** and **Key:**&#118;alue and fo&#111;**(bar)** and **End:**[https://example.com](https://example.com)",
		},
		{
			name:   "lists nested and adjacent",
			in:     `<ul><li>One<ul><li>Sub</li></ul></li><li>Two</li></ul><ul><li>Three</li></ul><ol start="3"><li>Item 3</li><li>Item 4</li></ol><ol><li>Item 1</li></ol>`,
			wantMD: "- One\n  - Sub\n- Two\n\n* Three\n\n3. Item 3\n4. Item 4\n\n1) Item 1",
		},
		{
			name:   "task list omits id and uuid metadata",
			in:     `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-uuid>abc-123</ac:task-uuid><ac:task-status>incomplete</ac:task-status><ac:task-body><p>Review draft</p></ac:task-body></ac:task><ac:task><ac:task-id>2</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body><p>Ship it</p><ac:task-list><ac:task><ac:task-status>incomplete</ac:task-status><ac:task-body>Nested task</ac:task-body></ac:task></ac:task-list></ac:task-body></ac:task></ac:task-list>`,
			wantMD: "- [ ] Review draft\n- [x] Ship it\n  - [ ] Nested task",
		},
		{
			name:   "blockquote definition list pre and rule",
			in:     `<blockquote><p>Line one</p><p>Line two</p></blockquote><hr/><dl><dt>Term</dt><dd><p>Definition</p></dd></dl><pre><code class="language-go">fmt.Println("hi")</code></pre>`,
			wantMD: "> Line one\n>\n> Line two\n\n---\n\n**Term**\n\nDefinition\n\n```go\nfmt.Println(\"hi\")\n```",
		},
		{
			name:   "table with thead tbody tfoot caption colspan rowspan and pipe",
			in:     `<table><caption>Summary</caption><thead><tr><th>H1</th><th>H2</th><th>H3</th></tr></thead><tbody><tr><td rowspan="2">Span</td><td colspan="2">Wide | val</td></tr><tr><td>B</td><td>C</td></tr></tbody><tfoot><tr><td>F1</td><td>F2</td><td>F3</td></tr></tfoot></table>`,
			wantMD: "**Summary**\n\n| H1 | H2 | H3 |\n| --- | --- | --- |\n| Span | Wide \\| val |  |\n|  | B | C |\n| F1 | F2 | F3 |",
		},
		{
			name:   "links external browse mailto relative anchor and bang",
			in:     `<p>Look!<a href="https://example.com/browse/OPS-42" title="Issue">here</a> and <a href="mailto:team@example.com">mail</a> and <a href="/wiki/spaces/ENG/pages/12345/Design">Design</a> and <a href="#top">Top</a></p>`,
			wantMD: `Look\![here](https://example.com/browse/OPS-42 "Issue") and [mail](mailto:team@example.com) and Design and Top`,
			wantPages: []PageRef{
				{Kind: "page", URL: "/wiki/spaces/ENG/pages/12345/Design", Label: "Design"},
				{Kind: "anchor", Anchor: "top", Label: "Top"},
			},
			wantKeys: []string{"OPS-42"},
		},
		{
			name:   "cloud and server mentions",
			in:     `<p>Cloud <ac:link><ri:user ri:account-id="5b10ac8d82e05b22cc7d4ef5"/></ac:link> and named <ac:link><ri:user ri:account-id="acc-2"/><ac:plain-text-link-body><![CDATA[@Ada Lovelace]]></ac:plain-text-link-body></ac:link> and server <ac:link><ri:user ri:userkey="ff808081" ri:username="jdoe"/></ac:link></p>`,
			wantMD: "Cloud @5b10ac8d82e05b22cc7d4ef5 and named @Ada Lovelace and server @jdoe",
			wantPpl: []PersonRef{
				{AccountID: "5b10ac8d82e05b22cc7d4ef5"},
				{AccountID: "acc-2", Name: "Ada Lovelace"},
				{UserKey: "ff808081", Username: "jdoe"},
			},
		},
		{
			name:   "page blog space content-entity shortcut and anchor links",
			in:     `<p><ac:link ac:anchor="Overview"><ri:page ri:space-key="ENG" ri:content-title="Architecture" ri:content-id="42"/><ac:plain-text-link-body><![CDATA[Arch doc]]></ac:plain-text-link-body></ac:link>, <ac:link><ri:blog-post ri:space-key="NEWS" ri:content-title="Launch" ri:posting-day="2026-12-01"/></ac:link>, <ac:link><ri:content-entity ri:content-id="99"/></ac:link>, <ac:link><ri:space ri:space-key="OPS"/></ac:link>, <ac:link><ri:shortcut ri:key="jira" ri:parameter="PAY-7"/></ac:link>, <ac:link ac:anchor="Sec1"/></p>`,
			wantMD: "Arch doc, Launch, 99, OPS, jira:PAY-7, Sec1",
			wantPages: []PageRef{
				{Kind: "page", ID: "42", SpaceKey: "ENG", Title: "Architecture", Anchor: "Overview", Label: "Arch doc"},
				{Kind: "blog-post", SpaceKey: "NEWS", Title: "Launch", PostingDay: "2026-12-01"},
				{Kind: "content-entity", ID: "99"},
				{Kind: "space", SpaceKey: "OPS"},
				{Kind: "shortcut", Key: "jira", Parameter: "PAY-7"},
				{Kind: "anchor", Anchor: "Sec1"},
			},
			wantKeys: []string{"PAY-7"},
		},
		{
			name:   "attachments and images with owning page and caption",
			in:     `<p><ac:image ac:alt="Diagram" ac:title="Sys"><ri:attachment ri:filename="arch.png"><ri:page ri:space-key="ENG" ri:content-title="Home" ri:content-id="10"/></ri:attachment><ac:caption><p>System view</p></ac:caption></ac:image></p><p><ac:image ac:alt="Logo"><ri:url ri:value="https://example.com/logo.png"/></ac:image> and <ac:link><ri:attachment ri:filename="spec.pdf"/><ac:plain-text-link-body><![CDATA[Spec]]></ac:plain-text-link-body></ac:link></p><p><img src="https://example.com/pic.png" alt="Pic"/> and <img data-linked-resource-type="attachment" data-linked-resource-id="77" data-linked-resource-default-alias="shot.png" alt="Shot"/></p>`,
			wantMD: "\\[Diagram\\]\n*System view*\n\n![Logo](https://example.com/logo.png) and Spec\n\n![Pic](https://example.com/pic.png) and \\[Shot\\]",
			wantFiles: []FileRef{
				{Name: "arch.png", Label: "Diagram", PageID: "10", PageSpaceKey: "ENG", PageTitle: "Home", Image: true},
				{Name: "Logo", URL: "https://example.com/logo.png", External: true, Image: true},
				{Name: "spec.pdf", Label: "Spec"},
				{Name: "Pic", URL: "https://example.com/pic.png", External: true, Image: true},
				{ID: "77", Name: "shot.png", Label: "Shot", Image: true},
			},
		},
		{
			name:   "emoticon time placeholder inline-comment-marker and layout",
			in:     `<ac:layout><ac:layout-section ac:type="two_equal"><ac:layout-cell><p><ac:inline-comment-marker ac:ref="uuid-1">Note</ac:inline-comment-marker> <time datetime="2026-12-31"/> <ac:emoticon ac:name="thumbs-up"/></p></ac:layout-cell><ac:layout-cell><p><ac:placeholder>Write here</ac:placeholder></p></ac:layout-cell></ac:layout-section></ac:layout>`,
			wantMD: "Note 2026-12-31 👍\n\nWrite here",
		},
		{
			name:   "cloud structured macros code info note tip warning toc expand",
			in:     "<ac:structured-macro ac:name=\"toc\"><ac:parameter ac:name=\"maxLevel\">3</ac:parameter></ac:structured-macro><ac:structured-macro ac:name=\"code\"><ac:parameter ac:name=\"language\">python</ac:parameter><ac:parameter ac:name=\"title\">Hello</ac:parameter><ac:plain-text-body><![CDATA[if a < b && c > d:\n    print(\"`ok`\")]]></ac:plain-text-body></ac:structured-macro><ac:structured-macro ac:name=\"info\"><ac:parameter ac:name=\"title\">Heads up</ac:parameter><ac:rich-text-body><p>Info body</p></ac:rich-text-body></ac:structured-macro><ac:structured-macro ac:name=\"note\"><ac:rich-text-body><p>Note body</p></ac:rich-text-body></ac:structured-macro><ac:structured-macro ac:name=\"tip\"><ac:rich-text-body><p>Tip body</p></ac:rich-text-body></ac:structured-macro><ac:structured-macro ac:name=\"warning\"><ac:rich-text-body><p>Warn body</p></ac:rich-text-body></ac:structured-macro><ac:structured-macro ac:name=\"expand\"><ac:parameter ac:name=\"title\">More &amp; &lt;details&gt;</ac:parameter><ac:rich-text-body><p>Hidden</p></ac:rich-text-body></ac:structured-macro>",
			wantMD: "**Hello**\n\n```python\nif a < b && c > d:\n    print(\"`ok`\")\n```\n\n> [!NOTE]\n> **Heads up**\n>\n> Info body\n\n> [!NOTE]\n> Note body\n\n> [!TIP]\n> Tip body\n\n> [!WARNING]\n> Warn body\n\n<details>\n<summary>More & &lt;details&gt;</summary>\n\nHidden\n\n</details>",
		},
		{
			name:   "self-hosted legacy ac:macro syntax",
			in:     `<ac:macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[println(1)]]></ac:plain-text-body></ac:macro><ac:macro ac:name="warning"><ac:rich-text-body><p>Legacy warning</p></ac:rich-text-body></ac:macro><ac:macro ac:name="expand"><ac:parameter ac:name="title">Legacy</ac:parameter><ac:rich-text-body><p>Body</p></ac:rich-text-body></ac:macro><ac:macro ac:name="toc"/>`,
			wantMD: "```go\nprintln(1)\n```\n\n> [!WARNING]\n> Legacy warning\n\n<details>\n<summary>Legacy</summary>\n\nBody\n\n</details>",
		},
		{
			name:     "jira macro single key keys and jql query",
			in:       `<p>See <ac:structured-macro ac:name="jira"><ac:parameter ac:name="key">ENG-12</ac:parameter></ac:structured-macro> and <ac:structured-macro ac:name="jira"><ac:parameter ac:name="keys">ENG-13, ENG-14</ac:parameter></ac:structured-macro>.</p><ac:structured-macro ac:name="jira"><ac:parameter ac:name="jqlQuery">project = ENG AND key = ENG-15</ac:parameter></ac:structured-macro>`,
			wantMD:   "See ENG-12 and ENG-13, ENG-14.\n\n> **Macro:** `jira`\n>\n> ```jql\n> project = ENG AND key = ENG-15\n> ```",
			wantKeys: []string{"ENG-12", "ENG-13", "ENG-14", "ENG-15"},
			wantUnk:  map[string]int{"macro:jira": 1},
		},
		{
			name:   "unknown macros block inline empty and with page parameter",
			in:     `<ac:structured-macro ac:name="custom-box"><ac:rich-text-body><p>Alpha</p><p>Beta</p></ac:rich-text-body></ac:structured-macro><p><ac:structured-macro ac:name="children"/></p><p>Inline <ac:structured-macro ac:name="status"><ac:parameter ac:name="title">Draft</ac:parameter><ac:rich-text-body><p>WIP</p></ac:rich-text-body></ac:structured-macro> end</p><ac:structured-macro ac:name="include"><ac:parameter ac:name=""><ac:link><ri:page ri:content-title="Shared Intro"/></ac:link></ac:parameter></ac:structured-macro>`,
			wantMD: "> **Macro:** `custom-box`\n>\n> Alpha\n>\n> Beta\n\n> **Macro:** `children`\n\nInline \\[Macro: status: WIP\\] end\n\n> **Macro:** `include`\n>\n> Shared Intro",
			wantPages: []PageRef{
				{Kind: "page", Title: "Shared Intro"},
			},
			wantUnk: map[string]int{
				"macro:custom-box": 1,
				"macro:children":   1,
				"macro:status":     1,
				"macro:include":    1,
			},
		},
		{
			name:   "cloud adf-extension panel expand decision status and unknown",
			in:     `<ac:adf-extension><ac:adf-node type="panel"><ac:adf-attribute key="panel-type">warning</ac:adf-attribute><ac:adf-content><p>Be careful</p></ac:adf-content></ac:adf-node><ac:adf-fallback><p>Should not duplicate</p></ac:adf-fallback></ac:adf-extension><ac:adf-extension><ac:adf-node type="expand"><ac:adf-attribute key="title">Details</ac:adf-attribute><ac:adf-content><p>Inside</p></ac:adf-content></ac:adf-node></ac:adf-extension><ac:adf-extension><ac:adf-node type="decision-list"><ac:adf-node type="decision-item"><ac:adf-attribute key="state">DECIDED</ac:adf-attribute><ac:adf-content>Use Go</ac:adf-content></ac:adf-node></ac:adf-node></ac:adf-extension><p>State: <ac:adf-extension><ac:adf-node type="status"><ac:adf-attribute key="text">DONE</ac:adf-attribute></ac:adf-node></ac:adf-extension></p><ac:adf-extension><ac:adf-node type="widget"><ac:adf-content><p>Widget text</p></ac:adf-content></ac:adf-node></ac:adf-extension>`,
			wantMD: "> [!WARNING]\n> Be careful\n\n<details>\n<summary>Details</summary>\n\nInside\n\n</details>\n\n- **Decision:** Use Go\n\nState: \\[DONE\\]\n\n> **Macro:** `widget`\n>\n> Widget text",
			wantUnk: map[string]int{
				"adf:widget": 1,
			},
		},
		{
			name:   "nested macros and tables",
			in:     "<ac:structured-macro ac:name=\"expand\"><ac:parameter ac:name=\"title\">Outer</ac:parameter><ac:rich-text-body><ac:structured-macro ac:name=\"info\"><ac:rich-text-body><p>Box</p><ac:structured-macro ac:name=\"warning\"><ac:rich-text-body><p>Inner warn</p></ac:rich-text-body></ac:structured-macro></ac:rich-text-body></ac:structured-macro><ac:structured-macro ac:name=\"expand\"><ac:parameter ac:name=\"title\">Inner</ac:parameter><ac:rich-text-body><p>Nested text</p></ac:rich-text-body></ac:structured-macro><ac:structured-macro ac:name=\"code\"><ac:parameter ac:name=\"language\">sh</ac:parameter><ac:plain-text-body><![CDATA[echo ok\n</details>]]></ac:plain-text-body></ac:structured-macro></ac:rich-text-body></ac:structured-macro><table><tr><th>Col</th><th>Data</th></tr><tr><td><ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[a|b\nc]]></ac:plain-text-body></ac:structured-macro></td><td><table><tr><td>X</td><td>Y</td></tr><tr><td>1</td><td>2</td></tr></table></td></tr><tr><td><ac:structured-macro ac:name=\"tip\"><ac:rich-text-body><p>Hint</p></ac:rich-text-body></ac:structured-macro></td><td><ac:structured-macro ac:name=\"expand\"><ac:parameter ac:name=\"title\">Fold</ac:parameter><ac:rich-text-body><p>Body</p></ac:rich-text-body></ac:structured-macro></td></tr></table><ul><li>Item<ac:structured-macro ac:name=\"note\"><ac:rich-text-body><p>In list</p></ac:rich-text-body></ac:structured-macro></li></ul>",
			wantMD: "<details>\n<summary>Outer</summary>\n\n> [!NOTE]\n> Box\n>\n> **Warning:** Inner warn\n\n**Inner**\n\nNested text\n\n```sh\necho ok\n</details>\n```\n\n</details>\n\n| Col | Data |\n| --- | --- |\n| `a\\|b`<br>`c` | X \\| Y<br>1 \\| 2 |\n| **Tip:** Hint | **Fold**<br>Body |\n\n- Item\n\n  **Note:** In list",
		},
		{
			name:   "code fence adapts to backticks inside body",
			in:     "<ac:structured-macro ac:name=\"code\"><ac:parameter ac:name=\"language\">md</ac:parameter><ac:plain-text-body><![CDATA[```\ncode\n```]]></ac:plain-text-body></ac:structured-macro>",
			wantMD: "````md\n```\ncode\n```\n````",
		},
		{
			name:   "entities single pass without double unescaping",
			in:     `<p>a &amp;lt;script&amp;gt; b &nbsp; c &copy; d</p>`,
			wantMD: "a \\&lt;script\\&gt; b \u00a0 c © d",
		},
		{
			name:   "security html script svg iframe escaped text and bad urls",
			in:     `<script>alert(1)</script><style>body{color:red}</style><iframe src="https://evil.example"></iframe><svg><text>xss</text></svg><p>&lt;script&gt;alert(2)&lt;/script&gt; <a href="javascript:alert(3)">js</a> <a href="&#106;avascript:alert(4)">ent</a> <a href="java&#x09;script:alert(5)">tab</a> <a href="data:text/html,hi">data</a> <img src="javascript:alert(6)" alt="badimg"/><ac:image ac:alt="badac"><ri:url ri:value="javascript:alert(7)"/></ac:image></p>`,
			wantMD: "\\<script\\>alert(2)\\</script\\> js ent tab data badimgbadac",
			wantUnk: map[string]int{
				"element:script": 1,
				"element:style":  1,
				"element:iframe": 1,
				"element:svg":    1,
				"unsafe_url":     6,
			},
		},
		{
			name:   "hostile macro name and summary breakout",
			in:     `<ac:structured-macro ac:name="` + "&lt;script&gt;`x`&lt;/script&gt;" + `"><ac:rich-text-body><p>&lt;img src=x onerror=1&gt;</p></ac:rich-text-body></ac:structured-macro><ac:structured-macro ac:name="expand"><ac:parameter ac:name="title">` + "&lt;/summary&gt;&lt;script&gt;x&lt;/script&gt;" + `</ac:parameter><ac:rich-text-body><p>&lt;/details&gt;</p></ac:rich-text-body></ac:structured-macro>`,
			wantMD: "> **Macro:** ``<script>`x`</script>``\n>\n> \\<img src=x onerror=1\\>\n\n<details>\n<summary>&lt;/summary&gt;&lt;script&gt;x&lt;/script&gt;</summary>\n\n\\</details\\>\n\n</details>",
			wantUnk: map[string]int{
				"macro:<script>`x`</script>": 1,
			},
		},
		{
			name:   "malformed raw angle bracket in attribute falls back safely",
			in:     `<ac:structured-macro ac:name="` + "<script>x</script>" + `"><ac:rich-text-body><p>body</p></ac:rich-text-body></ac:structured-macro>`,
			wantMD: "script\\>x\\</script\\>\"\\>\\<ac:rich-text-body\\>\\<p\\>body\\</p\\>\\</ac:rich-text-body\\>\\</ac:structured-macro\\>",
			wantUnk: map[string]int{
				"invalid_xml": 1,
			},
		},
		{
			name:   "doctype external entity and billion laughs are not expanded",
			in:     `<!DOCTYPE lolz [<!ENTITY xxe SYSTEM "file:///etc/passwd"><!ENTITY lol "lol"><!ENTITY lol2 "&lol;&lol;&lol;&lol;"><!ENTITY lol3 "&lol2;&lol2;&lol2;&lol2;">]><p>&xxe; &lol3;</p>`,
			wantMD: "\\&xxe; \\&lol3;",
		},
		{
			name:   "broken unclosed and mismatched markup",
			in:     `<p>Start <strong>bold <em>mixed</strong> text<br><p>Next AT&T</div>`,
			wantMD: "Start **bold** ***mixed*** text\n\nNext AT\\&T",
			wantUnk: map[string]int{
				"unmatched_tag": 1,
			},
		},
		{
			name:     "plain issue keys scanned outside urls",
			in:       `<p>Ref CORE_OPS-9 and https://example.com/path/IGNORE-1 and https://example.com/browse/KEEP-2</p>`,
			wantMD:   "Ref CORE\\_OPS-9 and https://example.com/path/IGNORE-1 and https://example.com/browse/KEEP-2",
			wantKeys: []string{"CORE_OPS-9", "KEEP-2"},
		},
		{
			name:   "markdown syntax in ordinary text stays escaped",
			in:     `<p># Heading</p><p>- bullet</p><p>1. numbered</p><p>&gt; [!NOTE]</p><p>[link](https://evil.example)</p>`,
			wantMD: "\\# Heading\n\n\\- bullet\n\n1\\. numbered\n\n\\> \\[!NOTE\\]\n\n\\[link\\](https://evil.example)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := ConvertStorage(tc.in)
			if !utf8.ValidString(res.Markdown) {
				t.Fatalf("invalid UTF-8 in markdown: %q", res.Markdown)
			}
			if res.Markdown != tc.wantMD {
				t.Errorf("markdown mismatch:\ngot:\n%s\n\nwant:\n%s", res.Markdown, tc.wantMD)
			}
			if !slices.Equal(res.Pages, tc.wantPages) {
				t.Errorf("pages mismatch:\ngot:  %#v\nwant: %#v", res.Pages, tc.wantPages)
			}
			if !slices.Equal(res.Files, tc.wantFiles) {
				t.Errorf("files mismatch:\ngot:  %#v\nwant: %#v", res.Files, tc.wantFiles)
			}
			if !slices.Equal(res.People, tc.wantPpl) {
				t.Errorf("people mismatch:\ngot:  %#v\nwant: %#v", res.People, tc.wantPpl)
			}
			if !slices.Equal(res.IssueKeys, tc.wantKeys) {
				t.Errorf("issueKeys mismatch:\ngot:  %#v\nwant: %#v", res.IssueKeys, tc.wantKeys)
			}
			if len(tc.wantUnk) == 0 && len(res.Unknown) != 0 {
				t.Errorf("expected no unknown entries, got %#v", res.Unknown)
			}
			for k, want := range tc.wantUnk {
				if res.Unknown[k] != want {
					t.Errorf("unknown[%q] = %d, want %d (all: %#v)", k, res.Unknown[k], want, res.Unknown)
				}
			}
			if len(res.Unknown) != len(tc.wantUnk) {
				t.Errorf("unknown len = %d (%#v), want %d (%#v)", len(res.Unknown), res.Unknown, len(tc.wantUnk), tc.wantUnk)
			}
		})
	}
}

func TestConvertStorageBounds(t *testing.T) {
	t.Run("size limit", func(t *testing.T) {
		big := "<p>" + strings.Repeat("a", MaxTextBytes+10_000) + "</p>"
		res := ConvertStorage(big)
		if !res.Truncated {
			t.Fatalf("expected Truncated=true")
		}
		if len(res.Markdown) > MaxTextBytes {
			t.Fatalf("markdown exceeded MaxTextBytes: %d", len(res.Markdown))
		}
		if !utf8.ValidString(res.Markdown) {
			t.Fatalf("invalid UTF-8 after truncation")
		}
	})

	t.Run("depth limit", func(t *testing.T) {
		deep := strings.Repeat("<div>", MaxTreeDepth+25) + "<p>Leaf</p>" + strings.Repeat("</div>", MaxTreeDepth+25)
		res := ConvertStorage(deep)
		if !res.DepthExceeded {
			t.Fatalf("expected DepthExceeded=true")
		}
		if res.Unknown["max_depth"] != 1 {
			t.Fatalf("expected max_depth count 1, got %#v", res.Unknown)
		}
		if !utf8.ValidString(res.Markdown) {
			t.Fatalf("invalid UTF-8")
		}
	})

	t.Run("element count limit", func(t *testing.T) {
		many := strings.Repeat("<b>x</b>", MaxStorageElements+500)
		res := ConvertStorage(many)
		if !res.ElementsExceeded || !res.Truncated {
			t.Fatalf("expected ElementsExceeded=true and Truncated=true, got %+v", res.Unknown)
		}
		if res.Unknown["max_elements"] != 1 {
			t.Fatalf("expected max_elements count 1, got %#v", res.Unknown)
		}
	})

	t.Run("many unmatched closers stay linear", func(t *testing.T) {
		in := strings.Repeat("</div>", 50_000) + "<p>ok</p>"
		res := ConvertStorage(in)
		if res.Markdown != "ok" {
			t.Fatalf("got %q, want %q", res.Markdown, "ok")
		}
		if res.Unknown["unmatched_tag"] != 50_000 {
			t.Fatalf("got unmatched_tag=%d, want 50000", res.Unknown["unmatched_tag"])
		}
	})

	t.Run("huge colspan and rowspan capped", func(t *testing.T) {
		in := `<table><tr><td colspan="999999" rowspan="999999">A</td><td>B</td></tr><tr><td>C</td></tr></table>`
		res := ConvertStorage(in)
		if len(res.Markdown) > MaxTextBytes {
			t.Fatalf("markdown exceeded MaxTextBytes: %d", len(res.Markdown))
		}
		if !strings.Contains(res.Markdown, "| A |") {
			t.Fatalf("expected table cell A, got %q", res.Markdown)
		}
	})

	t.Run("void element close inside overflow does not corrupt depth", func(t *testing.T) {
		in := strings.Repeat("<div>", MaxTreeDepth+1) + "</br></br>" + "<p>ok</p>" + strings.Repeat("</div>", MaxTreeDepth+1)
		res := ConvertStorage(in)
		if !res.DepthExceeded {
			t.Fatalf("expected DepthExceeded=true")
		}
		if !strings.Contains(res.Markdown, "ok") {
			t.Fatalf("expected ok, got %q", res.Markdown)
		}
	})
}

func FuzzConvertStorage(f *testing.F) {
	seeds := []string{
		"",
		"<p>Hello <strong>world</strong></p>",
		`<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[x := 1]]></ac:plain-text-body></ac:structured-macro>`,
		`<ac:structured-macro ac:name="expand"><ac:parameter ac:name="title">T</ac:parameter><ac:rich-text-body><p>B</p></ac:rich-text-body></ac:structured-macro>`,
		`<ac:structured-macro ac:name="unknown"><ac:parameter ac:name=""><ac:link><ri:page ri:content-title="P"/></ac:link></ac:parameter></ac:structured-macro>`,
		`<ac:task-list><ac:task><ac:task-status>complete</ac:task-status><ac:task-body>done</ac:task-body></ac:task></ac:task-list>`,
		`<!DOCTYPE x [<!ENTITY e SYSTEM "file:///etc/passwd">]><p>&e;</p>`,
		`<a href="javascript:alert(1)">click</a>`,
		`<table><tr><td><p>a</p></td></tr></table>`,
		`<ac:adf-extension><ac:adf-node type="panel"><ac:adf-attribute key="panel-type">note</ac:adf-attribute><ac:adf-content><p>hi</p></ac:adf-content></ac:adf-node></ac:adf-extension>`,
		`<div><p>broken<b><i></div>`,
		"\xff\xfe<p>\x00bad</p>",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		res := ConvertStorage(input)
		if !utf8.ValidString(res.Markdown) {
			t.Fatalf("invalid UTF-8 output for %q", input)
		}
		if len(res.Markdown) > MaxTextBytes {
			t.Fatalf("output exceeded MaxTextBytes: %d", len(res.Markdown))
		}
		lower := strings.ToLower(res.Markdown)
		if strings.Contains(lower, "](javascript:") || strings.Contains(lower, "](data:") {
			t.Fatalf("unsafe link destination in output: %q", res.Markdown)
		}
		if again := ConvertStorage(input); again.Markdown != res.Markdown {
			t.Fatalf("non-deterministic output")
		}
	})
}

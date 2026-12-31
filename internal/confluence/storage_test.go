package confluence

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/mdtext"
)

func applyFallbacks(res StorageResult) string {
	md := res.Markdown
	var pairs []string
	for _, p := range res.Pages {
		if p.Marker != "" {
			pairs = append(pairs, p.Marker, p.Fallback)
		}
	}
	for _, f := range res.Files {
		if f.Marker != "" {
			pairs = append(pairs, f.Marker, f.Fallback)
		}
	}
	for _, u := range res.People {
		if u.Marker != "" {
			pairs = append(pairs, u.Marker, u.Fallback)
		}
	}
	if len(pairs) == 0 {
		return md
	}
	repl := strings.NewReplacer(pairs...)
	for range 10 {
		next := repl.Replace(md)
		if next == md {
			break
		}
		md = next
	}
	return md
}

var (
	fenceOpenRe  = regexp.MustCompile(`^ {0,3}(` + "`" + `{3,}|~{3,})`)
	quoteLineRe  = regexp.MustCompile(`^ {0,3}>[ \t]?`)
	summaryRe    = regexp.MustCompile(`^<summary>[^<]*</summary>$`)
	unsafeHrefRe = regexp.MustCompile(`(?i)\]\((?:javascript|data|vbscript|file):`)
)

func stripQuotePrefixes(line string) (string, int) {
	depth := 0
	for {
		loc := quoteLineRe.FindStringIndex(line)
		if loc == nil {
			return line, depth
		}
		line = line[loc[1]:]
		depth++
	}
}

func checkSafeMarkdown(t testing.TB, input string, res StorageResult) {
	t.Helper()
	md := res.Markdown
	if !utf8.ValidString(md) {
		t.Fatalf("invalid UTF-8 in markdown for %q", input)
	}
	if len(md) > MaxTextBytes {
		t.Fatalf("markdown exceeded MaxTextBytes: %d", len(md))
	}
	lines := strings.Split(md, "\n")
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	fenceQuoteDepth := 0
	for i, rawLine := range lines {
		line, qDepth := stripQuotePrefixes(rawLine)
		if inFence {
			if qDepth >= fenceQuoteDepth {
				trimmed := strings.TrimLeft(line, " ")
				if len(line)-len(trimmed) <= 3 {
					run := 0
					for run < len(trimmed) && trimmed[run] == fenceChar {
						run++
					}
					if run >= fenceLen && strings.Trim(trimmed[run:], " \t") == "" {
						inFence = false
						fenceChar = 0
						fenceLen = 0
						fenceQuoteDepth = 0
					}
				}
			}
			continue
		}
		if m := fenceOpenRe.FindStringSubmatch(line); m != nil {
			marks := m[1]
			// Backtick info strings cannot contain backticks in Kura's parser.
			if marks[0] != '`' || !strings.ContainsRune(line[len(m[0]):], '`') {
				inFence = true
				fenceChar = marks[0]
				fenceLen = len(marks)
				fenceQuoteDepth = qDepth
				continue
			}
		}
		if qDepth == 0 && (line == "<details>" || line == "</details>") {
			continue
		}
		if qDepth == 0 && !res.Truncated && summaryRe.MatchString(line) {
			continue
		}
		if qDepth == 0 && res.Truncated && strings.HasPrefix(line, "<summary>") {
			continue
		}
		checkSafeInlineLine(t, input, i+1, line, res.Truncated)
	}
	if !res.Truncated && inFence {
		t.Fatalf("unclosed code fence in markdown for %q:\n%s", input, md)
	}
}

func checkSafeInlineLine(t testing.TB, input string, lineNo int, line string, truncated bool) {
	t.Helper()
	var outside strings.Builder
	bracketDepth := 0
	i := 0
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			i += 2
			continue
		}
		if bracketDepth == 0 && (line[i] == 'h' || line[i] == 'H' || line[i] == 'w' || line[i] == 'W') {
			if u, _, ok := mdtext.BareURLAt(line, i); ok {
				i += len(u)
				continue
			}
		}
		if line[i] == '[' {
			bracketDepth++
		} else if line[i] == ']' && bracketDepth > 0 {
			bracketDepth--
		}
		if line[i] == '`' {
			end := i
			for end < len(line) && line[end] == '`' {
				end++
			}
			runLen := end - i
			// Find matching backtick run of exact same length.
			found := -1
			for j := end; j < len(line); {
				if line[j] != '`' {
					j++
					continue
				}
				k := j
				for k < len(line) && line[k] == '`' {
					k++
				}
				if k-j == runLen {
					found = k
					break
				}
				j = k
			}
			if found >= 0 {
				i = found
				continue
			}
			if runLen >= 3 {
				t.Fatalf("mid-line unescaped fence marker on line %d for %q: %q", lineNo, input, line)
			}
			i = end
			continue
		}
		if line[i] == '<' {
			rest := line[i:]
			if strings.HasPrefix(rest, "<br>") {
				i += 4
				continue
			}
			if strings.HasPrefix(rest, "<u>") {
				i += 3
				continue
			}
			if strings.HasPrefix(rest, "</u>") {
				i += 4
				continue
			}
			if truncated && (strings.HasPrefix("<br>", rest) || strings.HasPrefix("<u>", rest) ||
				strings.HasPrefix("</u>", rest) || strings.HasPrefix("<details>", rest) ||
				strings.HasPrefix("</details>", rest) || strings.HasPrefix("<summary>", rest)) {
				return
			}
			if len(rest) > 1 {
				next := rest[1]
				if (next >= 'A' && next <= 'Z') || (next >= 'a' && next <= 'z') || next == '/' || next == '!' || next == '?' {
					t.Fatalf("raw HTML on line %d for %q: %q", lineNo, input, line)
				}
			}
		}
		outside.WriteByte(line[i])
		i++
	}
	if unsafeHrefRe.MatchString(outside.String()) {
		t.Fatalf("unsafe link destination on line %d for %q: %q", lineNo, input, line)
	}
}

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
			wantMD: `Look\![here](https://example.com/browse/OPS-42 "Issue") and [mail](mailto:team@example.com) and [[kura-ref:p1]] and [[kura-ref:p2]]`,
			wantPages: []PageRef{
				{Kind: "page", URL: "/wiki/spaces/ENG/pages/12345/Design", Label: "Design", Marker: "[[kura-ref:p1]]", Fallback: "Design"},
				{Kind: "anchor", Anchor: "top", Label: "Top", Marker: "[[kura-ref:p2]]", Fallback: "Top"},
			},
			wantKeys: []string{"OPS-42"},
		},
		{
			name:   "cloud and server mentions",
			in:     `<p>Cloud <ac:link><ri:user ri:account-id="5b10ac8d82e05b22cc7d4ef5"/></ac:link> and named <ac:link><ri:user ri:account-id="acc-2"/><ac:plain-text-link-body><![CDATA[@Ada Lovelace]]></ac:plain-text-link-body></ac:link> and server <ac:link><ri:user ri:userkey="ff808081" ri:username="jdoe"/></ac:link></p>`,
			wantMD: "Cloud [[kura-ref:u1]] and named [[kura-ref:u2]] and server [[kura-ref:u3]]",
			wantPpl: []PersonRef{
				{AccountID: "5b10ac8d82e05b22cc7d4ef5", Marker: "[[kura-ref:u1]]", Fallback: "@5b10ac8d82e05b22cc7d4ef5"},
				{AccountID: "acc-2", Name: "Ada Lovelace", Marker: "[[kura-ref:u2]]", Fallback: "@Ada Lovelace"},
				{UserKey: "ff808081", Username: "jdoe", Marker: "[[kura-ref:u3]]", Fallback: "@jdoe"},
			},
		},
		{
			name:   "page blog space content-entity shortcut and anchor links",
			in:     `<p><ac:link ac:anchor="Overview"><ri:page ri:space-key="ENG" ri:content-title="Architecture" ri:content-id="42"/><ac:plain-text-link-body><![CDATA[Arch doc]]></ac:plain-text-link-body></ac:link>, <ac:link><ri:blog-post ri:space-key="NEWS" ri:content-title="Launch" ri:posting-day="2026-12-01"/></ac:link>, <ac:link><ri:content-entity ri:content-id="99"/></ac:link>, <ac:link><ri:space ri:space-key="OPS"/></ac:link>, <ac:link><ri:shortcut ri:key="jira" ri:parameter="PAY-7"/></ac:link>, <ac:link ac:anchor="Sec1"/></p>`,
			wantMD: "[[kura-ref:p1]], [[kura-ref:p2]], [[kura-ref:p3]], [[kura-ref:p4]], [[kura-ref:p5]], [[kura-ref:p6]]",
			wantPages: []PageRef{
				{Kind: "page", ID: "42", SpaceKey: "ENG", Title: "Architecture", Anchor: "Overview", Label: "Arch doc", Marker: "[[kura-ref:p1]]", Fallback: "Arch doc"},
				{Kind: "blog-post", SpaceKey: "NEWS", Title: "Launch", PostingDay: "2026-12-01", Marker: "[[kura-ref:p2]]", Fallback: "Launch"},
				{Kind: "content-entity", ID: "99", Marker: "[[kura-ref:p3]]", Fallback: "99"},
				{Kind: "space", SpaceKey: "OPS", Marker: "[[kura-ref:p4]]", Fallback: "OPS"},
				{Kind: "shortcut", Key: "jira", Parameter: "PAY-7", Marker: "[[kura-ref:p5]]", Fallback: "jira:PAY-7"},
				{Kind: "anchor", Anchor: "Sec1", Marker: "[[kura-ref:p6]]", Fallback: "Sec1"},
			},
			wantKeys: []string{"PAY-7"},
		},
		{
			name:   "attachments and images with owning page and caption",
			in:     `<p><ac:image ac:alt="Diagram" ac:title="Sys"><ri:attachment ri:filename="arch.png"><ri:page ri:space-key="ENG" ri:content-title="Home" ri:content-id="10"/></ri:attachment><ac:caption><p>System view</p></ac:caption></ac:image></p><p><ac:image ac:alt="Logo"><ri:url ri:value="https://example.com/logo.png"/></ac:image> and <ac:link><ri:attachment ri:filename="spec.pdf"/><ac:plain-text-link-body><![CDATA[Spec]]></ac:plain-text-link-body></ac:link></p><p><img src="https://example.com/pic.png" alt="Pic"/> and <img data-linked-resource-type="attachment" data-linked-resource-id="77" data-linked-resource-default-alias="shot.png" alt="Shot"/></p>`,
			wantMD: "[[kura-ref:f1]]\n*System view*\n\n![Logo](https://example.com/logo.png) and [[kura-ref:f2]]\n\n![Pic](https://example.com/pic.png) and [[kura-ref:f3]]",
			wantFiles: []FileRef{
				{Name: "arch.png", Label: "Diagram", PageID: "10", PageSpaceKey: "ENG", PageTitle: "Home", Image: true, Marker: "[[kura-ref:f1]]", Fallback: `\[Diagram\]`},
				{Name: "Logo", URL: "https://example.com/logo.png", External: true, Image: true},
				{Name: "spec.pdf", Label: "Spec", Marker: "[[kura-ref:f2]]", Fallback: "Spec"},
				{Name: "Pic", URL: "https://example.com/pic.png", External: true, Image: true},
				{ID: "77", Name: "shot.png", Label: "Shot", Image: true, Marker: "[[kura-ref:f3]]", Fallback: `\[Shot\]`},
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
			in:     `<ac:structured-macro ac:name="custom-box"><ac:rich-text-body><p>Alpha</p><p>Beta</p></ac:rich-text-body></ac:structured-macro><p><ac:structured-macro ac:name="children"/></p><p>Inline <ac:structured-macro ac:name="status"><ac:parameter ac:name="colour">Green</ac:parameter><ac:parameter ac:name="title">Done</ac:parameter></ac:structured-macro> end</p><ac:structured-macro ac:name="include"><ac:parameter ac:name=""><ac:link><ri:page ri:content-title="Shared Intro"/></ac:link></ac:parameter></ac:structured-macro>`,
			wantMD: "> **Macro:** `custom-box`\n>\n> Alpha\n>\n> Beta\n\n> **Macro:** `children`\n\nInline \\[Macro: status: Done\\] end\n\n> **Macro:** `include`\n>\n> [[kura-ref:p1]]",
			wantPages: []PageRef{
				{Kind: "page", Title: "Shared Intro", Marker: "[[kura-ref:p1]]", Fallback: "Shared Intro"},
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
			name:   "malformed raw angle bracket in attribute falls back safely and continues",
			in:     `<ac:structured-macro ac:name="` + "<script>x</script>" + `"><ac:rich-text-body><p>body</p></ac:rich-text-body></ac:structured-macro>`,
			wantMD: "\\<ac:structured-macro ac:name=\"\\<script\\>x\"\\>\n\nbody",
			wantUnk: map[string]int{
				"invalid_xml":   1,
				"unmatched_tag": 2,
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
			checkSafeMarkdown(t, tc.in, res)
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

func TestConvertStorageReviewFixes(t *testing.T) {
	t.Run("unknown macro readable parameters and refs beside body", func(t *testing.T) {
		in := strings.Join([]string{
			`<p>Status: <ac:structured-macro ac:name="status"><ac:parameter ac:name="colour">Green</ac:parameter><ac:parameter ac:name="title">Done</ac:parameter></ac:structured-macro></p>`,
			`<ac:structured-macro ac:name="panel"><ac:parameter ac:name="borderColor">#ccc</ac:parameter><ac:parameter ac:name="title">Heads up</ac:parameter><ac:rich-text-body><p>Panel body</p></ac:rich-text-body></ac:structured-macro>`,
			`<p>Jump <ac:structured-macro ac:name="anchor"><ac:parameter ac:name="">section-1</ac:parameter></ac:structured-macro></p>`,
			`<ac:structured-macro ac:name="include"><ac:parameter ac:name="">Shared Intro</ac:parameter></ac:structured-macro>`,
			`<ac:structured-macro ac:name="custom"><ac:parameter ac:name="page"><ac:link><ri:page ri:content-title="Ref Page"/></ac:link></ac:parameter><ac:parameter ac:name="title">Card Title</ac:parameter><ac:rich-text-body><p>Card body</p></ac:rich-text-body></ac:structured-macro>`,
			`<p>Draft <ac:structured-macro ac:name="status"><ac:parameter ac:name="title">Draft</ac:parameter><ac:rich-text-body><p>WIP</p></ac:rich-text-body></ac:structured-macro> end</p>`,
		}, "")
		res := ConvertStorage(in)
		checkSafeMarkdown(t, in, res)
		want := strings.Join([]string{
			`Status: \[Macro: status: Done\]`,
			"> **Macro:** `panel`\n>\n> Heads up\n>\n> Panel body",
			`Jump \[Macro: anchor: section-1\]`,
			"> **Macro:** `include`\n>\n> Shared Intro",
			"> **Macro:** `custom`\n>\n> [[kura-ref:p1]]\n>\n> Card Title\n>\n> Card body",
			`Draft \[Macro: status: Draft WIP\] end`,
		}, "\n\n")
		if res.Markdown != want {
			t.Fatalf("markdown mismatch:\ngot:\n%s\n\nwant:\n%s", res.Markdown, want)
		}
		if len(res.Pages) != 1 || res.Pages[0].Title != "Ref Page" || res.Pages[0].Marker != "[[kura-ref:p1]]" {
			t.Fatalf("unexpected pages: %#v", res.Pages)
		}
	})

	t.Run("block content inside inline wrappers never breaks fences or folds", func(t *testing.T) {
		codeMacro := "<ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[a\n\n<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1))]]></ac:plain-text-body></ac:structured-macro>"
		pre := "<pre>a\n\n<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1))</pre>"
		expand := `<ac:structured-macro ac:name="expand"><ac:parameter ac:name="title">More</ac:parameter><ac:rich-text-body><p>Inside</p></ac:rich-text-body></ac:structured-macro>`

		inputs := []string{
			`<p><span>see ` + codeMacro + `</span></p>`,
			`<p><strong>see ` + codeMacro + ` after</strong></p>`,
			`<p><span>see ` + pre + `</span></p>`,
			`<p><strong>see ` + pre + `</strong></p>`,
			`<p><a href="https://example.com">` + pre + `</a></p>`,
			`<p><a href="https://example.com">` + codeMacro + `</a></p>`,
			`<p><ac:link><ri:page ri:content-title="Doc"/><ac:link-body>see ` + pre + `</ac:link-body></ac:link></p>`,
			`<p><ac:link><ri:page ri:content-title="Doc"/><ac:link-body>see ` + codeMacro + `</ac:link-body></ac:link></p>`,
			`<dl><dt>Term ` + pre + `</dt><dd>Desc</dd></dl>`,
			`<dl><dt>Term ` + expand + `</dt><dd>Desc</dd></dl>`,
			`<ac:adf-extension><ac:adf-node type="decision-list"><ac:adf-node type="decision-item"><ac:adf-attribute key="state">DECIDED</ac:adf-attribute><ac:adf-content>` + pre + `</ac:adf-content></ac:adf-node></ac:adf-node></ac:adf-extension>`,
			`<ac:adf-extension><ac:adf-node type="decision-list"><ac:adf-node type="decision-item"><ac:adf-attribute key="state">DECIDED</ac:adf-attribute><ac:adf-content>` + expand + `</ac:adf-content></ac:adf-node></ac:adf-node></ac:adf-extension>`,
			`<p><span>see ` + expand + ` after</span></p>`,
			`<p><strong>see ` + expand + `</strong></p>`,
			`<p><a href="https://example.com">` + expand + `</a></p>`,
			`<p><ac:link><ri:page ri:content-title="Doc"/><ac:link-body>see ` + expand + `</ac:link-body></ac:link></p>`,
		}
		for _, in := range inputs {
			res := ConvertStorage(in)
			checkSafeMarkdown(t, in, res)
			if fb := applyFallbacks(res); fb != res.Markdown {
				checkSafeMarkdown(t, in+" (fallback)", StorageResult{Markdown: fb, Truncated: res.Truncated})
			}
		}

		// Verify the exact reviewer example splits the fence onto its own lines.
		res := ConvertStorage(`<p><span>see ` + codeMacro + `</span></p>`)
		want := "see\n\n```\na\n\n<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1))\n```"
		if res.Markdown != want {
			t.Fatalf("got:\n%s\n\nwant:\n%s", res.Markdown, want)
		}
	})

	t.Run("blocks inside inline wrappers stay separated and recognized", func(t *testing.T) {
		cases := []struct {
			in      string
			wantMD  string
			wantUnk int
		}{
			{
				in:     `<span><p>a</p><p>b</p></span>`,
				wantMD: "a\n\nb",
			},
			{
				in:     `<span>text<ul><li>x</li></ul></span>`,
				wantMD: "text\n\n- x",
			},
			{
				in:     `<a href="https://example.com"><p>a</p><p>b</p></a>`,
				wantMD: `[a b](https://example.com)`,
			},
			{
				in:     `<span><ac:task-list><ac:task><ac:task-status>complete</ac:task-status><ac:task-body>done</ac:task-body></ac:task></ac:task-list></span>`,
				wantMD: "- [x] done",
			},
			{
				in:     `<span><dl><dt>T</dt><dd>D</dd></dl></span>`,
				wantMD: "**T**\n\nD",
			},
			{
				in:     `<span>a<hr/>b</span>`,
				wantMD: "a\n\n---\n\nb",
			},
			{
				in:     `<span><ac:layout><ac:layout-section><ac:layout-cell><p>L1</p></ac:layout-cell><ac:layout-cell><p>L2</p></ac:layout-cell></ac:layout-section></ac:layout></span>`,
				wantMD: "L1\n\nL2",
			},
		}
		for _, tc := range cases {
			res := ConvertStorage(tc.in)
			checkSafeMarkdown(t, tc.in, res)
			if res.Markdown != tc.wantMD {
				t.Errorf("for %q:\ngot:  %q\nwant: %q", tc.in, res.Markdown, tc.wantMD)
			}
			if len(res.Unknown) != tc.wantUnk {
				t.Errorf("for %q: unexpected unknown %#v", tc.in, res.Unknown)
			}
		}
	})

	t.Run("link labels escaped at line start across all paths", func(t *testing.T) {
		cases := []struct {
			name   string
			in     string
			wantFB string
		}{
			{"page title fallback", `<p><ac:link><ri:page ri:content-title="1. Introduction"/></ac:link></p>`, `1\. Introduction`},
			{"page title leading space", `<p>  <ac:link><ri:page ri:content-title="- x"/></ac:link></p>`, `\- x`},
			{"page title hash in list", `<ul><li><ac:link><ri:page ri:content-title="# Roadmap"/></ac:link></li></ul>`, `- \# Roadmap`},
			{"page title after br in task", `<ac:task-list><ac:task><ac:task-status>incomplete</ac:task-status><ac:task-body>Line1<br/><ac:link><ri:page ri:content-title="1. Step"/></ac:link></ac:task-body></ac:task></ac:task-list>`, "- [ ] Line1  \n  1\\. Step"},
			{"plain-text-link-body", `<p><ac:link><ri:page ri:content-title="Doc"/><ac:plain-text-link-body><![CDATA[# Roadmap]]></ac:plain-text-link-body></ac:link></p>`, `\# Roadmap`},
			{"rich link-body", `<p><ac:link><ri:page ri:content-title="Doc"/><ac:link-body>- x</ac:link-body></ac:link></p>`, `\- x`},
			{"attachment label", `<p><ac:link><ri:attachment ri:filename="f.pdf"/><ac:plain-text-link-body><![CDATA[1. Spec]]></ac:plain-text-link-body></ac:link></p>`, `1\. Spec`},
			{"anchor", `<p><ac:link ac:anchor="- section"/></p>`, `\- section`},
			{"relative href", `<p><a href="/wiki/spaces/A/pages/1">1. Introduction</a></p>`, `1\. Introduction`},
			{"relative href after br", `<p>First<br/><a href="/wiki/spaces/A/pages/1"># Roadmap</a></p>`, "First  \n\\# Roadmap"},
			{"hash href", `<p><a href="#top">- x</a></p>`, `\- x`},
			{"anchor without href", `<p><a>1. Introduction</a></p>`, `1\. Introduction`},
			{"refused address", `<p><a href="javascript:alert(1)"># Roadmap</a></p>`, `\# Roadmap`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := ConvertStorage(tc.in)
				checkSafeMarkdown(t, tc.in, res)
				got := applyFallbacks(res)
				if got != tc.wantFB {
					t.Errorf("got %q, want %q (raw markdown: %q, pages: %#v)", got, tc.wantFB, res.Markdown, res.Pages)
				}
			})
		}
	})

	t.Run("byte counting does not double count tables or nested macros", func(t *testing.T) {
		// ~260 KB table followed by a sentinel paragraph must not truncate.
		cell := strings.Repeat("a", 2_600)
		var tb strings.Builder
		tb.WriteString("<table><tr><th>H</th></tr>")
		for range 100 {
			tb.WriteString("<tr><td>")
			tb.WriteString(cell)
			tb.WriteString("</td></tr>")
		}
		tb.WriteString("</table><p>TAIL-OK</p>")
		res := ConvertStorage(tb.String())
		if res.Truncated {
			t.Fatalf("260 KB table should not truncate (len=%d)", len(res.Markdown))
		}
		if !strings.HasSuffix(res.Markdown, "TAIL-OK") {
			t.Fatalf("trailing content after 260 KB table was lost")
		}

		// 170 KB in info inside expand must not count three times.
		boxText := strings.Repeat("b", 170_000)
		nested := `<ac:structured-macro ac:name="expand"><ac:parameter ac:name="title">E</ac:parameter><ac:rich-text-body><ac:structured-macro ac:name="info"><ac:rich-text-body><p>` + boxText + `</p></ac:rich-text-body></ac:structured-macro></ac:rich-text-body></ac:structured-macro><p>AFTER-NESTED</p>`
		res = ConvertStorage(nested)
		if res.Truncated {
			t.Fatalf("170 KB info inside expand should not truncate (len=%d)", len(res.Markdown))
		}
		if !strings.HasSuffix(res.Markdown, "AFTER-NESTED") {
			t.Fatalf("trailing content after nested macros was lost")
		}

		// Table just over MaxTextBytes must truncate without disappearing.
		// Build ~490 KB of XML that expands past 500 KB via Markdown table framing (| ... |).
		var over strings.Builder
		over.WriteString("<table>")
		for range 22_000 {
			over.WriteString("<tr><td>x</td></tr>")
		}
		over.WriteString("</table>")
		res = ConvertStorage(over.String())
		if !res.Truncated {
			t.Fatalf("expected Truncated=true for oversized table (len=%d)", len(res.Markdown))
		}
		if len(res.Markdown) > MaxTextBytes {
			t.Fatalf("markdown exceeded MaxTextBytes: %d", len(res.Markdown))
		}
		if !strings.Contains(res.Markdown, "| x |") {
			t.Fatalf("oversized table disappeared instead of being truncated (len=%d)", len(res.Markdown))
		}

		// Single cell pushing outBytes over the limit must keep the header/table.
		singleBig := `<p>` + strings.Repeat("p", 50_000) + `</p><table><tr><td>` + strings.Repeat("c", 449_000) + `</td></tr></table>`
		res = ConvertStorage(singleBig)
		if !strings.Contains(res.Markdown, "| c") {
			t.Fatalf("table with huge cell disappeared (len=%d, truncated=%v)", len(res.Markdown), res.Truncated)
		}
	})

	t.Run("broken input keeps text and resumes parsing", func(t *testing.T) {
		// (1a) Illegal XML control char U+0008.
		res := ConvertStorage(`<p>before` + "\x08" + `after</p><p><a href="/ok">Link</a></p>`)
		checkSafeMarkdown(t, "u0008", res)
		if !strings.Contains(res.Markdown, "before") || !strings.Contains(res.Markdown, "after") {
			t.Fatalf("lost text around U+0008: %q", res.Markdown)
		}
		if len(res.Pages) != 1 || res.Pages[0].URL != "/ok" {
			t.Fatalf("did not resume parsing after U+0008: %#v", res.Pages)
		}
		if res.Unknown["invalid_xml"] == 0 {
			t.Fatalf("expected invalid_xml count, got %#v", res.Unknown)
		}

		// (1b) Bare ]]> in text.
		res = ConvertStorage(`<p>before]]>after</p><p><a href="/after">Next</a> <ac:structured-macro ac:name="unknown-m"/></p>`)
		checkSafeMarkdown(t, "bare-cdata-close", res)
		if !strings.Contains(res.Markdown, "before") || !strings.Contains(res.Markdown, "after") {
			t.Fatalf("lost text around bare ]]>: %q", res.Markdown)
		}
		if len(res.Pages) != 1 || res.Pages[0].URL != "/after" || res.Unknown["macro:unknown-m"] != 1 {
			t.Fatalf("did not resume parsing after bare ]]>: pages=%#v unk=%#v", res.Pages, res.Unknown)
		}

		// (2) Unclosed CDATA (including input cut past MaxTextBytes inside a code macro).
		unclosed := `<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[line1` + "\n" + `line2`
		res = ConvertStorage(unclosed)
		checkSafeMarkdown(t, "unclosed-cdata", res)
		if !strings.Contains(res.Markdown, "line1\nline2") {
			t.Fatalf("unclosed CDATA dropped code: %q", res.Markdown)
		}
		bigCode := `<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[` + strings.Repeat("z", MaxTextBytes+100) + `]]></ac:plain-text-body></ac:structured-macro>`
		res = ConvertStorage(bigCode)
		if !res.Truncated || !strings.Contains(res.Markdown, "zzzz") {
			t.Fatalf("truncated code macro lost body (truncated=%v, len=%d)", res.Truncated, len(res.Markdown))
		}

		// (3a) Error inside dropped element resumes after </script>.
		res = ConvertStorage(`<script>if(a<b && c)</script><p><a href="/kept">Kept</a></p>`)
		checkSafeMarkdown(t, "broken-script", res)
		if strings.Contains(res.Markdown, "if(a") {
			t.Fatalf("leaked script content: %q", res.Markdown)
		}
		if len(res.Pages) != 1 || res.Pages[0].URL != "/kept" {
			t.Fatalf("lost page after broken script: md=%q pages=%#v", res.Markdown, res.Pages)
		}

		// (3b) Unclosed <style> drops remainder without leaking CSS.
		res = ConvertStorage(`<p>Top</p><style>body{color:red`)
		checkSafeMarkdown(t, "unclosed-style", res)
		if res.Markdown != "Top" {
			t.Fatalf("got %q, want %q", res.Markdown, "Top")
		}

		// Malformed attribute near top still parses later links, files, people, and macros.
		mixed := `<ac:structured-macro ac:name="<script>bad</script>"><ac:rich-text-body><p>kept</p></ac:rich-text-body></ac:structured-macro><p><a href="/p">P</a> <ac:link><ri:user ri:account-id="u1"/></ac:link> <ac:image ac:alt="I"><ri:attachment ri:filename="i.png"/></ac:image> <ac:structured-macro ac:name="my-macro"/></p>`
		res = ConvertStorage(mixed)
		checkSafeMarkdown(t, "mixed-recovery", res)
		if len(res.Pages) != 1 || len(res.People) != 1 || len(res.Files) != 1 || res.Unknown["macro:my-macro"] != 1 {
			t.Fatalf("later elements not parsed after syntax error: pages=%#v people=%#v files=%#v unk=%#v", res.Pages, res.People, res.Files, res.Unknown)
		}

		// Repeated syntax errors stay bounded by retry limit.
		manyBad := strings.Repeat(`<p>a]]>b</p>`, 1_500)
		res = ConvertStorage(manyBad)
		checkSafeMarkdown(t, "many-bad", res)
	})

	t.Run("open references keep every occurrence with collision-free markers", func(t *testing.T) {
		in := `<p>Plain here, <a href="/x">here</a> and <a href="/x">there</a>, file <ac:link><ri:attachment ri:filename="a.pdf"/><ac:plain-text-link-body><![CDATA[one]]></ac:plain-text-link-body></ac:link> and <ac:link><ri:attachment ri:filename="a.pdf"/><ac:plain-text-link-body><![CDATA[two]]></ac:plain-text-link-body></ac:link>, user <ac:link><ri:user ri:account-id="u1"/><ac:plain-text-link-body><![CDATA[Alice]]></ac:plain-text-link-body></ac:link> and <ac:link><ri:user ri:account-id="u1"/><ac:plain-text-link-body><![CDATA[A. Smith]]></ac:plain-text-link-body></ac:link></p>`
		res := ConvertStorage(in)
		checkSafeMarkdown(t, in, res)
		if !strings.HasPrefix(res.Markdown, "Plain here, ") {
			t.Fatalf("ordinary text 'here' was altered: %q", res.Markdown)
		}
		if len(res.Pages) != 2 || res.Pages[0].Label != "here" || res.Pages[1].Label != "there" || res.Pages[0].Marker == res.Pages[1].Marker {
			t.Fatalf("expected 2 distinct page refs: %#v", res.Pages)
		}
		if len(res.Files) != 2 || res.Files[0].Label != "one" || res.Files[1].Label != "two" || res.Files[0].Marker == res.Files[1].Marker {
			t.Fatalf("expected 2 distinct file refs: %#v", res.Files)
		}
		if len(res.People) != 2 || res.People[0].Name != "Alice" || res.People[1].Name != "A. Smith" || res.People[0].Marker == res.People[1].Marker {
			t.Fatalf("expected 2 distinct person refs: %#v", res.People)
		}

		// Collision avoidance when page text and code already contain [[kura-ref:p1]].
		coll := `<p>Literal [[kura-ref:p1]] and <a href="/x">real</a></p><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[[[kura-ref:p1]] [[kura-ref-1:p1]]]]></ac:plain-text-body></ac:structured-macro>`
		res = ConvertStorage(coll)
		checkSafeMarkdown(t, coll, res)
		if len(res.Pages) != 1 {
			t.Fatalf("expected 1 page ref, got %#v", res.Pages)
		}
		if res.Pages[0].Marker == "[[kura-ref:p1]]" || res.Pages[0].Marker == "[[kura-ref-1:p1]]" {
			t.Fatalf("marker collided with input text: %q", res.Pages[0].Marker)
		}
		if !strings.Contains(res.Markdown, res.Pages[0].Marker) {
			t.Fatalf("marker %q not in markdown %q", res.Pages[0].Marker, res.Markdown)
		}
		if !strings.Contains(res.Markdown, "[[kura-ref-1:p1]]") {
			t.Fatalf("code literal was corrupted: %q", res.Markdown)
		}

		// Truncated page prunes refs whose markers were cut off.
		truncIn := `<p><a href="/first">First</a></p><p>` + strings.Repeat("x", MaxTextBytes) + `</p><p><a href="/dropped">Dropped</a></p>`
		res = ConvertStorage(truncIn)
		if !res.Truncated || len(res.Pages) != 1 || res.Pages[0].URL != "/first" {
			t.Fatalf("expected only /first after truncation, got truncated=%v pages=%#v", res.Truncated, res.Pages)
		}
	})

	t.Run("adjacent inline code spans stay separate and safe", func(t *testing.T) {
		const payload = "`&lt;img src=x onerror=alert(1)&gt;"
		const linkPayload = "`[x](javascript:alert(1))"
		exactCases := []struct {
			name   string
			in     string
			wantMD string
		}{
			{
				name:   "equal run lengths in paragraph",
				in:     `<p><code>a</code><code>b</code></p>`,
				wantMD: "`a` `b`",
			},
			{
				name:   "reviewer example in paragraph",
				in:     `<p><code>x</code><code>` + payload + `</code></p>`,
				wantMD: "`x` `` `<img src=x onerror=alert(1)> ``",
			},
			{
				name:   "different run lengths 2 then 1",
				in:     "<p><code>`a`</code><code>b</code></p>",
				wantMD: "`` `a` `` `b`",
			},
			{
				name:   "different run lengths 1 then 2",
				in:     "<p><code>a</code><code>`b`</code></p>",
				wantMD: "`a` `` `b` ``",
			},
			{
				name:   "different run lengths 3 then 2",
				in:     "<p><code>``a``</code><code>`b`</code></p>",
				wantMD: "``` ``a`` ``` `` `b` ``",
			},
			{
				name:   "backtick-only spans",
				in:     "<p><code>`</code><code>``</code></p>",
				wantMD: "`` ` `` ``` `` ```",
			},
			{
				name:   "trailing backslash inside code span",
				in:     `<p><code>\</code><code>` + payload + `</code></p>`,
				wantMD: "`\\` `` `<img src=x onerror=alert(1)> ``",
			},
			{
				name:   "in strong",
				in:     `<p><strong><code>a</code><code>b</code></strong></p>`,
				wantMD: "**`a` `b`**",
			},
			{
				name:   "in link label",
				in:     `<p><a href="https://example.com"><code>a</code><code>b</code></a></p>`,
				wantMD: "[`a` `b`](https://example.com)",
			},
			{
				name:   "in table cell",
				in:     `<table><tr><td><code>a</code><code>b</code></td></tr></table>`,
				wantMD: "| `a` `b` |\n| --- |",
			},
		}
		for _, tc := range exactCases {
			t.Run(tc.name, func(t *testing.T) {
				res := ConvertStorage(tc.in)
				checkSafeMarkdown(t, tc.in, res)
				if res.Markdown != tc.wantMD {
					t.Errorf("got %q, want %q", res.Markdown, tc.wantMD)
				}
			})
		}

		codeMacroX := `<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro>`
		codeMacroBad := "<ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[`<img src=x onerror=alert(1)>]]></ac:plain-text-body></ac:structured-macro>"
		preX := `<pre>x</pre>`
		preBad := "<pre>`<img src=x onerror=alert(1)></pre>"
		safetyCases := []string{
			`<p><code>x</code><code>` + linkPayload + `</code></p>`,
			`<p><strong><code>x</code><code>` + payload + `</code></strong></p>`,
			`<p><strong><code>x</code><code>` + linkPayload + `</code></strong></p>`,
			`<p><a href="https://example.com"><code>x</code><code>` + payload + `</code></a></p>`,
			`<p><a href="https://example.com"><code>x</code><code>` + linkPayload + `</code></a></p>`,
			`<p><ac:link><ri:page ri:content-title="Doc"/><ac:link-body><code>x</code><code>` + payload + `</code></ac:link-body></ac:link></p>`,
			`<table><tr><td><code>x</code><code>` + payload + `</code></td></tr></table>`,
			`<p><strong>` + codeMacroX + codeMacroBad + `</strong></p>`,
			`<p><a href="https://example.com">` + codeMacroX + codeMacroBad + `</a></p>`,
			`<p><ac:link><ri:page ri:content-title="Doc"/><ac:link-body>` + codeMacroX + codeMacroBad + `</ac:link-body></ac:link></p>`,
			`<p><strong>` + preX + preBad + `</strong></p>`,
			`<p><a href="https://example.com">` + preX + preBad + `</a></p>`,
			`<p><ac:link><ri:page ri:content-title="Doc"/><ac:link-body>` + preX + preBad + `</ac:link-body></ac:link></p>`,
			`<p><a href="https://example.com"><code>x</code>` + codeMacroBad + `</a></p>`,
			`<p><a href="https://example.com"><ac:structured-macro ac:name="info"><ac:rich-text-body><code>x</code></ac:rich-text-body></ac:structured-macro><code>` + payload + `</code></a></p>`,
			`<p><code>x</code><ac:link><ri:page ri:content-title="Doc"/><ac:link-body><code>` + payload + `</code></ac:link-body></ac:link></p>`,
			`<p><ac:link><ri:page ri:content-title="A"/><ac:link-body><code>x</code></ac:link-body></ac:link><ac:link><ri:page ri:content-title="B"/><ac:link-body><code>` + payload + `</code></ac:link-body></ac:link></p>`,
			`<p><a><code>x</code></a><a><code>` + payload + `</code></a></p>`,
			`<p><a href="javascript:alert(1)"><code>x</code></a><a href="javascript:alert(1)"><code>` + payload + `</code></a></p>`,
			`<p><code>x</code><a href="/p"><code>` + payload + `</code></a></p>`,
		}
		for _, in := range safetyCases {
			res := ConvertStorage(in)
			checkSafeMarkdown(t, in, res)
			if fb := applyFallbacks(res); fb != res.Markdown {
				checkSafeMarkdown(t, in+" (fallback)", StorageResult{Markdown: fb, Truncated: res.Truncated})
			}
		}
	})

	t.Run("empty inline code body emits nothing and keeps title", func(t *testing.T) {
		emptyCode := `<ac:structured-macro ac:name="code"><ac:plain-text-body></ac:plain-text-body></ac:structured-macro>`
		titledEmptyCode := `<ac:structured-macro ac:name="code"><ac:parameter ac:name="title">Snippet</ac:parameter><ac:plain-text-body></ac:plain-text-body></ac:structured-macro>`
		newlineCode := "<ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[\n]]></ac:plain-text-body></ac:structured-macro>"
		badCode := "<ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[`<img src=x onerror=alert(1)>]]></ac:plain-text-body></ac:structured-macro>"
		cases := []struct {
			name   string
			in     string
			wantMD string
		}{
			{
				name:   "empty code macro then hostile code macro in table cell",
				in:     `<table><tr><td>` + emptyCode + badCode + `</td></tr></table>`,
				wantMD: "| `` `<img src=x onerror=alert(1)> `` |\n| --- |",
			},
			{
				name:   "empty titled code macro in table cell",
				in:     `<table><tr><td>` + titledEmptyCode + badCode + `</td></tr></table>`,
				wantMD: "| **Snippet**<br>`` `<img src=x onerror=alert(1)> `` |\n| --- |",
			},
			{
				name:   "empty code macro alone in table cell",
				in:     `<table><tr><td>` + emptyCode + `</td></tr></table>`,
				wantMD: "|  |\n| --- |",
			},
			{
				name:   "newline-only code macro in table cell",
				in:     `<table><tr><td>` + newlineCode + badCode + `</td></tr></table>`,
				wantMD: "| `` `<img src=x onerror=alert(1)> `` |\n| --- |",
			},
			{
				name:   "empty pre then hostile pre in table cell",
				in:     "<table><tr><td><pre></pre><pre>`<img src=x onerror=alert(1)></pre></td></tr></table>",
				wantMD: "| `` `<img src=x onerror=alert(1)> `` |\n| --- |",
			},
			{
				name:   "empty plain-text-body in table cell",
				in:     `<table><tr><td><ac:plain-text-body></ac:plain-text-body>` + badCode + `</td></tr></table>`,
				wantMD: "| `` `<img src=x onerror=alert(1)> `` |\n| --- |",
			},
			{
				name:   "empty code macro inline with and without title",
				in:     `<p><a href="https://example.com">` + emptyCode + titledEmptyCode + `</a></p>`,
				wantMD: "[**Snippet**](https://example.com)",
			},
			{
				name:   "empty pre and plain-text-body inline",
				in:     `<a href="https://example.com"><pre></pre><ac:plain-text-body></ac:plain-text-body>ok</a>`,
				wantMD: "[ok](https://example.com)",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := ConvertStorage(tc.in)
				checkSafeMarkdown(t, tc.in, res)
				if res.Markdown != tc.wantMD {
					t.Errorf("got %q, want %q", res.Markdown, tc.wantMD)
				}
			})
		}
	})

	t.Run("truncation at MaxTextBytes does not leave inline code span open", func(t *testing.T) {
		assertNoOpenInlineCode := func(t *testing.T, name string, res StorageResult) {
			t.Helper()
			if !res.Truncated {
				t.Fatalf("%s: expected Truncated=true", name)
			}
			if len(res.Markdown) > MaxTextBytes {
				t.Fatalf("%s: markdown exceeded MaxTextBytes: %d", name, len(res.Markdown))
			}
			if !utf8.ValidString(res.Markdown) {
				t.Fatalf("%s: invalid UTF-8", name)
			}
			checkSafeMarkdown(t, name, res)
			lines := strings.Split(res.Markdown, "\n")
			last, _ := stripQuotePrefixes(lines[len(lines)-1])
			for i := 0; i < len(last); {
				if last[i] == '\\' && i+1 < len(last) {
					i += 2
					continue
				}
				if last[i] != '`' {
					i++
					continue
				}
				end := i
				for end < len(last) && last[end] == '`' {
					end++
				}
				runLen := end - i
				found := -1
				for j := end; j < len(last); {
					if last[j] != '`' {
						j++
						continue
					}
					k := j
					for k < len(last) && last[k] == '`' {
						k++
					}
					if k-j == runLen {
						found = k
						break
					}
					j = k
				}
				if found < 0 {
					t.Fatalf("%s: unclosed inline code span (runLen=%d) at offset %d of last line (len=%d)", name, runLen, i, len(last))
				}
				i = found
			}
		}

		cases := []struct {
			name string
			in   string
		}{
			{
				name: "reviewer paragraph example",
				in:   `<p>` + strings.Repeat("*", 100_000) + `</p><p><code>&lt;img src=x onerror=alert(1)&gt;` + strings.Repeat("a", 350_000) + `</code></p>`,
			},
			{
				name: "code macro in table cell",
				in:   `<p>` + strings.Repeat("*", 100_000) + `</p><table><tr><td><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[<img src=x onerror=alert(1)>` + strings.Repeat("a", 350_000) + `]]></ac:plain-text-body></ac:structured-macro></td></tr></table>`,
			},
			{
				name: "trailing backtick run cut inside span",
				in:   `<p>` + strings.Repeat("*", 100_000) + `</p><p><code>&lt;img src=x onerror=alert(1)&gt;` + strings.Repeat("a", 299_960) + strings.Repeat("`", 50) + `</code></p>`,
			},
			{
				name: "backtick-only inline code exceeding MaxTextBytes",
				in:   `<p><code>` + strings.Repeat("`", MaxTextBytes+10) + `</code></p>`,
			},
			{
				name: "two-backtick span cut inside closing fence",
				in:   `<p>` + strings.Repeat("*", 100_000) + `</p><p><code>` + "`" + `&lt;img src=x onerror=alert(1)&gt;` + strings.Repeat("a", 299_964) + `</code></p>`,
			},
			{
				name: "reviewer multibyte paragraph example",
				in:   `<p>` + strings.Repeat("*", 100_000) + `</p><p><code>a` + strings.Repeat("ü", 150_000) + `</code></p>`,
			},
			{
				name: "reviewer blockquote body truncated to exact MaxTextBytes",
				in:   `<blockquote><p>` + strings.Repeat("*", 100_000) + `<code>&lt;img src=x onerror=alert(1)&gt;aa` + strings.Repeat("€", 110_000) + `</code></p></blockquote>`,
			},
			{
				name: "blockquote body truncated under MaxTextBytes with 4-byte rune",
				in:   `<blockquote><p>` + strings.Repeat("*", 100_000) + `<code>&lt;img src=x onerror=alert(1)&gt;aaaa` + strings.Repeat("😀", 80_000) + `</code></p></blockquote>`,
			},
			{
				name: "callout body truncated inside inline code span",
				in:   `<ac:structured-macro ac:name="info"><ac:rich-text-body><p>` + strings.Repeat("*", 100_000) + `<code>&lt;img src=x onerror=alert(1)&gt;aa` + strings.Repeat("€", 110_000) + `</code></p></ac:rich-text-body></ac:structured-macro>`,
			},
			{
				name: "unknown macro body truncated inside inline code span",
				in:   `<ac:structured-macro ac:name="custom"><ac:rich-text-body><p>` + strings.Repeat("*", 100_000) + `<code>&lt;img src=x onerror=alert(1)&gt;aa` + strings.Repeat("€", 110_000) + `</code></p></ac:rich-text-body></ac:structured-macro>`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := ConvertStorage(tc.in)
				assertNoOpenInlineCode(t, tc.name, res)
			})
		}
		for _, runeCase := range []struct {
			name string
			ch   string
		}{
			{name: "2byte", ch: "ü"},
			{name: "3byte", ch: "€"},
			{name: "4byte", ch: "😀"},
		} {
			for _, runLen := range []int{1, 2, 3} {
				prefix := strings.Repeat("`", runLen-1)
				for off := range len(runeCase.ch) {
					name := runeCase.name + "_run" + string(rune('0'+runLen)) + "_off" + string(rune('0'+off))
					t.Run(name, func(t *testing.T) {
						count := (MaxTextBytes-200_000)/len(runeCase.ch) + 20
						in := `<p>` + strings.Repeat("*", 100_000) + strings.Repeat("a", off) + `</p><p><code>` + prefix + strings.Repeat(runeCase.ch, count) + `</code></p>`
						if len(in) >= MaxTextBytes {
							t.Fatalf("input must stay under MaxTextBytes to hit output truncation: %d", len(in))
						}
						res := ConvertStorage(in)
						assertNoOpenInlineCode(t, name, res)
					})
				}
			}
		}
	})

	t.Run("marker prefix checks decoded text across entities element borders and attributes", func(t *testing.T) {
		cases := []struct {
			name      string
			in        string
			wantAvoid []string
			wantInMD  string
			wantPfx   string
		}{
			{
				name:      "entity in pre",
				in:        `<pre>[[kura&#45;ref:p1]]</pre><p><a href="/x">real</a></p>`,
				wantAvoid: []string{"[[kura-ref:p1]]"},
				wantInMD:  "[[kura-ref:p1]]",
			},
			{
				name:      "split across empty element in pre",
				in:        `<pre>kura<b/>-ref:p1</pre><p><a href="/x">real</a></p>`,
				wantAvoid: []string{"[[kura-ref:p1]]"},
				wantInMD:  "kura-ref:p1",
			},
			{
				name:      "hex entity and numbered entity",
				in:        `<p>[[kura&#x2d;ref:p1]] [[kura-ref&#45;1:p1]] <a href="/x">real</a></p>`,
				wantAvoid: []string{"[[kura-ref:p1]]", "[[kura-ref-1:p1]]"},
				wantInMD:  "kura-ref:p1",
				wantPfx:   "[[kura-ref-2:",
			},
			{
				name:      "split numbered prefix across element border",
				in:        `<pre>[[kura-ref:p1]] [[kura-ref-<b/>3:p1]]</pre><p><a href="/x">real</a></p>`,
				wantAvoid: []string{"[[kura-ref:p1]]", "[[kura-ref-3:p1]]"},
				wantInMD:  "kura-ref-3:p1",
				wantPfx:   "[[kura-ref-4:",
			},
			{
				name:      "entity in macro name attribute",
				in:        `<ac:structured-macro ac:name="kura&#45;ref:p1"/><p><a href="/x">real</a></p>`,
				wantAvoid: []string{"[[kura-ref:p1]]"},
				wantInMD:  "kura-ref:p1",
			},
			{
				name:      "shortcut key and parameter join",
				in:        `<p><ac:link><ri:shortcut ri:key="kura-ref" ri:parameter="p1"/></ac:link> <a href="/x">real</a></p>`,
				wantAvoid: []string{"[[kura-ref:p1]]"},
			},
			{
				name:      "uppercase adf node type lowercased in output",
				in:        `<ac:adf-extension><ac:adf-node type="[[KURA-REF:p1]]"/></ac:adf-extension><p><a href="/x">real</a></p>`,
				wantAvoid: []string{"[[kura-ref:p1]]"},
				wantInMD:  "[[kura-ref:p1]]",
			},
			{
				name:      "uppercase adf panel-type and decision state lowercased in output",
				in:        `<ul><li><ac:adf-extension><ac:adf-node type="panel"><ac:adf-attribute key="panel-type">[[KURA-REF:p1]]</ac:adf-attribute></ac:adf-node></ac:adf-extension></li><li><ac:adf-extension><ac:adf-node type="decision-item"><ac:adf-attribute key="state">[[KURA-REF-1:p1]]</ac:adf-attribute></ac:adf-node></ac:adf-extension></li></ul><p><a href="/x">real</a></p>`,
				wantAvoid: []string{"[[kura-ref:p1]]", "[[kura-ref-1:p1]]"},
				wantInMD:  `\[\[kura-ref:p1\]\]`,
				wantPfx:   "[[kura-ref-2:",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := ConvertStorage(tc.in)
				checkSafeMarkdown(t, tc.in, res)
				if len(res.Pages) == 0 {
					t.Fatalf("expected at least 1 page ref")
				}
				linkRef := res.Pages[len(res.Pages)-1]
				for _, p := range res.Pages {
					for _, bad := range tc.wantAvoid {
						if p.Marker == bad {
							t.Errorf("marker %q collided with decoded page content", bad)
						}
					}
				}
				if tc.wantPfx != "" && !strings.HasPrefix(linkRef.Marker, tc.wantPfx) {
					t.Errorf("marker %q does not start with %q", linkRef.Marker, tc.wantPfx)
				}
				if tc.wantInMD != "" && !strings.Contains(res.Markdown, tc.wantInMD) {
					t.Errorf("expected %q preserved in markdown: %q", tc.wantInMD, res.Markdown)
				}
				if !strings.Contains(res.Markdown, linkRef.Marker) {
					t.Errorf("marker %q missing from markdown: %q", linkRef.Marker, res.Markdown)
				}
			})
		}
	})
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
	code := "<ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[a\n\n<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1))]]></ac:plain-text-body></ac:structured-macro>"
	pre := "<pre>a\n\n<img src=x onerror=alert(1)>\n\n[x](javascript:alert(1))</pre>"
	expand := `<ac:structured-macro ac:name="expand"><ac:parameter ac:name="title">T</ac:parameter><ac:rich-text-body><p>B</p></ac:rich-text-body></ac:structured-macro>`
	seeds := []string{
		"",
		"<p>Hello <strong>world</strong></p>",
		`<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[x := 1]]></ac:plain-text-body></ac:structured-macro>`,
		expand,
		`<ac:structured-macro ac:name="unknown"><ac:parameter ac:name=""><ac:link><ri:page ri:content-title="P"/></ac:link></ac:parameter></ac:structured-macro>`,
		`<ac:structured-macro ac:name="status"><ac:parameter ac:name="colour">Green</ac:parameter><ac:parameter ac:name="title">Done</ac:parameter></ac:structured-macro>`,
		`<ac:task-list><ac:task><ac:task-status>complete</ac:task-status><ac:task-body>done</ac:task-body></ac:task></ac:task-list>`,
		`<!DOCTYPE x [<!ENTITY e SYSTEM "file:///etc/passwd">]><p>&e;</p>`,
		`<a href="javascript:alert(1)">click</a>`,
		`<table><tr><td><p>a</p></td></tr></table>`,
		`<ac:adf-extension><ac:adf-node type="panel"><ac:adf-attribute key="panel-type">note</ac:adf-attribute><ac:adf-content><p>hi</p></ac:adf-content></ac:adf-node></ac:adf-extension>`,
		`<div><p>broken<b><i></div>`,
		"\xff\xfe<p>\x00bad</p>",
		`<p><span>see ` + code + `</span></p>`,
		`<p><strong>see ` + code + `</strong></p>`,
		`<p><a href="https://example.com">` + code + `</a></p>`,
		`<p><ac:link><ri:page ri:content-title="P"/><ac:link-body>` + code + `</ac:link-body></ac:link></p>`,
		`<p><span>see ` + pre + `</span></p>`,
		`<p><strong>see ` + pre + `</strong></p>`,
		`<p><a href="https://example.com">` + pre + `</a></p>`,
		`<p><ac:link><ri:page ri:content-title="P"/><ac:link-body>` + pre + `</ac:link-body></ac:link></p>`,
		`<p><span>see ` + expand + `</span></p>`,
		`<p><strong>see ` + expand + `</strong></p>`,
		`<p><a href="https://example.com">` + expand + `</a></p>`,
		`<p><ac:link><ri:page ri:content-title="P"/><ac:link-body>` + expand + `</ac:link-body></ac:link></p>`,
		`<span><p>a</p><p>b</p></span>`,
		`<span>text<ul><li>x</li></ul></span>`,
		`<script>if(a<b && c)</script><p>after</p>`,
		`<p>before]]>after</p><p>next</p>`,
		`<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[unclosed`,
		"<p><code>x</code><code>`&lt;img src=x onerror=alert(1)&gt;</code></p>",
		"<p><code>a</code><code>b</code></p>",
		"<table><tr><td><ac:structured-macro ac:name=\"code\"><ac:plain-text-body></ac:plain-text-body></ac:structured-macro><ac:structured-macro ac:name=\"code\"><ac:plain-text-body><![CDATA[`<img src=x onerror=alert(1)>]]></ac:plain-text-body></ac:structured-macro></td></tr></table>",
		`<pre>[[kura&#45;ref:p1]]</pre><p><a href="/x">real</a></p>`,
		`<pre>kura<b/>-ref:p1</pre><p><a href="/x">real</a></p>`,
		`00000000000 https://](jAvAsCript:`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		res := ConvertStorage(input)
		checkSafeMarkdown(t, input, res)
		if again := ConvertStorage(input); again.Markdown != res.Markdown {
			t.Fatalf("non-deterministic output")
		}
	})
}

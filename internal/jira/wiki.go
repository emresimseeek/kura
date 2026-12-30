package jira

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ConvertWiki converts Jira wiki markup (Text Formatting Notation, used by
// Jira Server/Data Center REST API v2) into Kura Markdown. It performs no I/O,
// never panics, always returns valid UTF-8, and enforces TextMaxBytes and
// TextMaxDepth.
func ConvertWiki(src string) TextResult {
	var c textCollector
	if src == "" {
		return TextResult{}
	}
	if len(src) > TextMaxBytes {
		src, _ = truncateUTF8(src, TextMaxBytes)
		c.truncated = true
	}
	src = sanitizeUTF8(src)
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")

	w := wikiParser{
		c:        &c,
		closers:  countWikiClosers(src),
		openCnt:  map[string]int{},
		outBytes: 0,
	}
	md := w.parse(src)
	if w.truncated {
		c.truncated = true
	}
	return finalizeResult(md, &c)
}

type wikiFrameKind uint8

const (
	frameRoot wikiFrameKind = iota
	frameQuote
	framePanel
	frameColor
	frameUnknown
)

type wikiListLevel struct {
	ordered bool
	count   int
	width   int // column width of marker (e.g. "- " is 2, "1. " is 3)
}

type wikiFrame struct {
	kind      wikiFrameKind
	name      string
	panelKind string
	title     string
	blocks    []string
	para      []string
	table     [][]string
	list      []wikiListLevel
	listLines []string
}

func (f *wikiFrame) flushAll(p *wikiParser) {
	f.flushPara(p)
	f.flushList()
	f.flushTable()
}

func (f *wikiFrame) flushPara(p *wikiParser) {
	if len(f.para) == 0 {
		return
	}
	raw := strings.Join(f.para, "\n")
	f.para = f.para[:0]
	rendered := p.parseInline(raw, false, true)
	rendered = strings.Trim(rendered, " \t")
	if rendered != "" {
		f.addBlock(rendered, p)
	}
}

func (f *wikiFrame) flushList() {
	if len(f.listLines) == 0 {
		return
	}
	f.blocks = append(f.blocks, strings.Join(f.listLines, "\n"))
	f.listLines = f.listLines[:0]
	f.list = f.list[:0]
}

func (f *wikiFrame) flushTable() {
	if len(f.table) == 0 {
		return
	}
	f.blocks = append(f.blocks, formatTable(f.table))
	f.table = f.table[:0]
}

func (f *wikiFrame) addBlock(s string, p *wikiParser) {
	if s == "" {
		return
	}
	f.blocks = append(f.blocks, s)
	// Count bytes only when added to the root frame to avoid double-counting nested blocks.
	if f.kind == frameRoot {
		p.addBytes(len(s) + 2)
	}
}

func (f *wikiFrame) render(p *wikiParser) string {
	f.flushAll(p)
	body := strings.Join(f.blocks, "\n\n")
	switch f.kind {
	case frameQuote:
		if body == "" {
			return ""
		}
		return prefixLines(body, "> ", "> ", ">")
	case framePanel:
		head := "> [!" + f.panelKind + "]"
		if f.title != "" {
			p.c.scanIssueKeys(f.title)
			titleLine := "**" + escapeText(f.title, false) + "**"
			if body == "" {
				body = titleLine
			} else {
				body = titleLine + "\n\n" + body
			}
		}
		if body == "" {
			return head
		}
		return head + "\n" + prefixLines(body, "> ", "> ", ">")
	default:
		return body
	}
}

type wikiParser struct {
	c         *textCollector
	closers   map[string]int
	openCnt   map[string]int
	stack     []wikiFrame
	outBytes  int
	truncated bool
}

func (p *wikiParser) addBytes(n int) {
	p.outBytes += n
	if p.outBytes >= TextMaxBytes {
		p.truncated = true
	}
}

func (p *wikiParser) top() *wikiFrame {
	return &p.stack[len(p.stack)-1]
}

func (p *wikiParser) parse(src string) string {
	p.stack = []wikiFrame{{kind: frameRoot}}
	lines := strings.Split(src, "\n")

	for i := 0; i < len(lines) && !p.truncated; i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// Handle raw {code} and {noformat} block macros first.
		if tag, rest, ok := parseLeadingMacro(line); ok && (tag.name == "code" || tag.name == "noformat") {
			f := p.top()
			f.flushAll(p)
			closeTag := "{" + tag.name + "}"
			var bodyLines []string
			after := ""
			if idx := strings.Index(rest, closeTag); idx >= 0 {
				bodyLines = append(bodyLines, rest[:idx])
				after = rest[idx+len(closeTag):]
			} else {
				bodyLines = append(bodyLines, rest)
				for i+1 < len(lines) {
					i++
					if idx := strings.Index(lines[i], closeTag); idx >= 0 {
						bodyLines = append(bodyLines, lines[i][:idx])
						after = lines[i][idx+len(closeTag):]
						break
					}
					bodyLines = append(bodyLines, lines[i])
				}
			}
			body := strings.Join(bodyLines, "\n")
			body = strings.TrimPrefix(body, "\n")
			body = strings.TrimSuffix(body, "\n")
			lang, title := parseMacroBlockParams(tag.name, tag.params)
			if title != "" {
				p.c.scanIssueKeys(title)
				f.addBlock("**"+escapeText(title, false)+"**", p)
			}
			f.addBlock(fencedCodeBlock(lang, body), p)
			if strings.TrimSpace(after) != "" {
				lines[i] = after
				i--
			}
			continue
		}

		// Handle container macro opener or closer alone (or leading) on a line.
		if tag, rest, ok := parseLeadingMacro(line); ok {
			if p.handleBlockMacro(tag, rest) {
				if strings.TrimSpace(rest) != "" {
					lines[i] = rest
					i--
				}
				continue
			}
		}

		// If a line contains a closing tag for an active container frame (e.g. "text{quote}"
		// or "text{panel}"), split right before the closer so both parts are processed cleanly.
		if len(p.stack) > 1 {
			if before, tag, after, ok := splitBeforeActiveCloser(line, p.openCnt); ok {
				if before != "" {
					p.processNormalLine(before)
				}
				p.closeFrame(tag.name)
				if strings.TrimSpace(after) != "" {
					lines[i] = after
					i--
				}
				continue
			}
		}

		// Blank line closes paragraphs, lists, and tables.
		if trimmed == "" {
			p.top().flushAll(p)
			continue
		}

		p.processNormalLine(line)
	}

	// Flush any unclosed container frames cleanly.
	for len(p.stack) > 1 {
		frame := p.stack[len(p.stack)-1]
		p.stack = p.stack[:len(p.stack)-1]
		p.top().addBlock(frame.render(p), p)
	}
	return p.stack[0].render(p)
}

func (p *wikiParser) handleBlockMacro(tag wikiMacroTag, rest string) bool {
	// First check if this bare tag closes an open frame.
	if !tag.hasParams && p.openCnt[tag.name] > 0 {
		p.closeFrame(tag.name)
		return true
	}

	availClosers := p.closers[tag.name]
	if !tag.hasParams && availClosers > 0 {
		availClosers--
	}

	switch tag.name {
	case "anchor":
		if !tag.hasParams && p.closers[tag.name] > 0 {
			p.closers[tag.name]--
		}
		return true
	case "quote":
		if !tag.hasParams && p.closers[tag.name] > 0 {
			p.closers[tag.name]--
		}
		if availClosers == 0 {
			p.c.addUnknown(tag.name)
			return false
		}
		return p.pushFrame(wikiFrame{kind: frameQuote, name: "quote"})
	case "panel":
		if !tag.hasParams && p.closers[tag.name] > 0 {
			p.closers[tag.name]--
		}
		if availClosers == 0 {
			p.c.addUnknown(tag.name)
			return false
		}
		title := parseMacroParamValue(tag.params, "title")
		return p.pushFrame(wikiFrame{
			kind:      framePanel,
			name:      "panel",
			panelKind: wikiPanelKind(title),
			title:     title,
		})
	case "color":
		// If the matching {color} is on the same line, let inline parsing handle it.
		if strings.Contains(rest, "{color}") || availClosers == 0 {
			return false
		}
		if !tag.hasParams && p.closers[tag.name] > 0 {
			p.closers[tag.name]--
		}
		return p.pushFrame(wikiFrame{kind: frameColor, name: "color"})
	default:
		// Only treat as a block container when there is a matching closer and it is not
		// closed on the same line (otherwise let inline parsing handle it cleanly).
		if strings.Contains(rest, "{"+tag.name+"}") || availClosers == 0 {
			return false
		}
		if !tag.hasParams && p.closers[tag.name] > 0 {
			p.closers[tag.name]--
		}
		p.c.addUnknown(tag.name)
		return p.pushFrame(wikiFrame{kind: frameUnknown, name: tag.name})
	}
}

func (p *wikiParser) pushFrame(frame wikiFrame) bool {
	p.top().flushAll(p)
	if len(p.stack)-1 >= TextMaxDepth {
		p.c.markDepthExceeded()
		return true
	}
	p.stack = append(p.stack, frame)
	p.openCnt[frame.name]++
	return true
}

func (p *wikiParser) closeFrame(name string) {
	if p.closers[name] > 0 {
		p.closers[name]--
	}
	// Pop frames up to the matching opener so mismatched nesting keeps all text.
	for len(p.stack) > 1 {
		frame := p.stack[len(p.stack)-1]
		p.stack = p.stack[:len(p.stack)-1]
		if p.openCnt[frame.name] > 0 {
			p.openCnt[frame.name]--
		}
		rendered := frame.render(p)
		if rendered != "" {
			p.top().addBlock(rendered, p)
		}
		if frame.name == name {
			break
		}
	}
}

func (p *wikiParser) processNormalLine(line string) {
	f := p.top()
	trimmed := strings.TrimSpace(line)

	// Horizontal rule: four or more hyphens alone on a line.
	if isWikiRule(trimmed) {
		f.flushAll(p)
		f.addBlock("---", p)
		return
	}

	// Heading: h1. through h6. followed by whitespace (or end of line).
	if level, body, ok := parseWikiHeading(line); ok {
		f.flushAll(p)
		inner := strings.ReplaceAll(p.parseInline(body, false, false), "\n", " ")
		inner = strings.TrimSpace(inner)
		if inner != "" {
			f.addBlock(strings.Repeat("#", level)+" "+inner, p)
		}
		return
	}

	// Single-paragraph blockquote: bq. text
	if body, ok := parseWikiBQ(line); ok {
		f.flushAll(p)
		inner := p.parseInline(body, false, true)
		if inner != "" {
			f.addBlock(prefixLines(inner, "> ", "> ", ">"), p)
		}
		return
	}

	// List item (bullet '*', dash '-', ordered '#', and mixed nesting like '*#' / '#*').
	if markers, body, ok := parseWikiList(line); ok {
		f.flushPara(p)
		f.flushTable()
		p.addListItem(f, markers, body)
		return
	}

	// Table row starting with '|'.
	if strings.HasPrefix(strings.TrimLeft(line, " \t"), "|") {
		f.flushPara(p)
		f.flushList()
		cells := splitWikiTableRow(strings.TrimLeft(line, " \t"))
		row := make([]string, len(cells))
		for i, cell := range cells {
			row[i] = strings.TrimSpace(p.parseInline(cell, true, false))
		}
		f.table = append(f.table, row)
		return
	}

	// Ordinary paragraph line.
	f.flushList()
	f.flushTable()
	f.para = append(f.para, line)
}

func (p *wikiParser) addListItem(f *wikiFrame, markers, body string) {
	depth := len(markers)
	if depth > TextMaxDepth {
		depth = TextMaxDepth
		p.c.markDepthExceeded()
	}
	ordered := markers[depth-1] == '#'

	// If switching list type at depth 1 (e.g. from bullet to ordered), start a new list block.
	if depth == 1 && len(f.list) > 0 && f.list[0].ordered != ordered {
		f.flushList()
	}

	if len(f.list) > depth {
		f.list = f.list[:depth]
	}
	for len(f.list) < depth-1 {
		lvl := len(f.list)
		lvlOrdered := markers[lvl] == '#'
		width := 2
		if lvlOrdered {
			width = 3
		}
		f.list = append(f.list, wikiListLevel{ordered: lvlOrdered, count: 1, width: width})
	}
	if len(f.list) == depth {
		if f.list[depth-1].ordered != ordered {
			f.list[depth-1] = wikiListLevel{ordered: ordered, count: 0}
		}
	} else {
		f.list = append(f.list, wikiListLevel{ordered: ordered, count: 0})
	}

	cur := &f.list[depth-1]
	cur.count++
	marker := "- "
	if ordered {
		marker = strconv.Itoa(cur.count) + ". "
	}
	cur.width = len(marker)

	indentCols := 0
	for i := range depth - 1 {
		indentCols += f.list[i].width
	}
	indent := strings.Repeat(" ", indentCols)
	rendered := p.parseInline(body, false, false)
	line := prefixLines(rendered, indent+marker, indent+strings.Repeat(" ", len(marker)), "")
	f.listLines = append(f.listLines, line)
	if f.kind == frameRoot {
		p.addBytes(len(line) + 1)
	}
}

// --- Block syntax helpers ---

type wikiMacroTag struct {
	name      string
	params    string
	hasParams bool
}

var (
	wikiHeadingRe = regexp.MustCompile(`^[ \t]*h([1-6])\.[ \t]*(.*)$`)
	wikiBQRe      = regexp.MustCompile(`^[ \t]*bq\.[ \t]+(.*)$`)
)

func isWikiRule(trimmed string) bool {
	if len(trimmed) < 4 {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != '-' {
			return false
		}
	}
	return true
}

func parseWikiHeading(line string) (int, string, bool) {
	m := wikiHeadingRe.FindStringSubmatch(line)
	if m == nil {
		return 0, "", false
	}
	// Require space after dot when text follows (so "h1.foo" is not a heading).
	afterDot := strings.TrimLeft(line, " \t")[3:]
	if afterDot != "" && afterDot[0] != ' ' && afterDot[0] != '\t' {
		return 0, "", false
	}
	return int(m[1][0] - '0'), m[2], true
}

func parseWikiBQ(line string) (string, bool) {
	m := wikiBQRe.FindStringSubmatch(line)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func parseWikiList(line string) (markers, body string, ok bool) {
	s := strings.TrimLeft(line, " \t")
	if s == "" {
		return "", "", false
	}
	i := 0
	for i < len(s) && (s[i] == '*' || s[i] == '#' || s[i] == '-') {
		i++
	}
	if i == 0 || i >= len(s) || (s[i] != ' ' && s[i] != '\t') {
		return "", "", false
	}
	return s[:i], strings.TrimLeft(s[i:], " \t"), true
}

func parseMacroAt(s string, at int) (wikiMacroTag, int, bool) {
	if at >= len(s) || s[at] != '{' {
		return wikiMacroTag{}, 0, false
	}
	// Odd number of preceding backslashes escapes the brace.
	bs := 0
	for j := at - 1; j >= 0 && s[j] == '\\'; j-- {
		bs++
	}
	if bs%2 == 1 {
		return wikiMacroTag{}, 0, false
	}
	i := at + 1
	if i >= len(s) || s[i] < 'a' || s[i] > 'z' {
		return wikiMacroTag{}, 0, false
	}
	nameStart := i
	i++
	for i < len(s) && i-nameStart < 64 {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			i++
			continue
		}
		break
	}
	name := s[nameStart:i]
	if i >= len(s) {
		return wikiMacroTag{}, 0, false
	}
	if s[i] == '}' {
		return wikiMacroTag{name: name}, i + 1, true
	}
	if s[i] != ':' {
		return wikiMacroTag{}, 0, false
	}
	paramStart := i + 1
	closeIdx := -1
	for j := paramStart; j < len(s); j++ {
		if s[j] == '\n' || s[j] == '{' {
			return wikiMacroTag{}, 0, false
		}
		if s[j] == '}' {
			closeIdx = j
			break
		}
	}
	if closeIdx < 0 {
		return wikiMacroTag{}, 0, false
	}
	return wikiMacroTag{
		name:      name,
		params:    s[paramStart:closeIdx],
		hasParams: true,
	}, closeIdx + 1, true
}

func parseLeadingMacro(line string) (wikiMacroTag, string, bool) {
	s := strings.TrimLeft(line, " \t")
	tag, end, ok := parseMacroAt(s, 0)
	if !ok {
		return wikiMacroTag{}, "", false
	}
	// Require length >= 2 for bare unknown macros without params so prose like "{a}" stays literal.
	if !tag.hasParams && len(tag.name) < 2 {
		return wikiMacroTag{}, "", false
	}
	return tag, s[end:], true
}

func splitBeforeActiveCloser(line string, openCnt map[string]int) (before string, tag wikiMacroTag, after string, ok bool) {
	inMono := false
	for i := 0; i < len(line); i++ {
		if line[i] == '\\' && i+1 < len(line) {
			i++
			continue
		}
		if i+1 < len(line) && line[i] == '{' && line[i+1] == '{' {
			inMono = true
			i++
			continue
		}
		if inMono && i+1 < len(line) && line[i] == '}' && line[i+1] == '}' {
			inMono = false
			i++
			continue
		}
		if inMono || line[i] != '{' {
			continue
		}
		t, end, matched := parseMacroAt(line, i)
		if matched && !t.hasParams && openCnt[t.name] > 0 {
			return line[:i], t, line[end:], true
		}
	}
	return "", wikiMacroTag{}, "", false
}

// countWikiClosers counts bare {name} tags outside {code}, {noformat}, and {{...}}
// in one linear pass so openers never eat the rest of a document when unclosed.
func countWikiClosers(src string) map[string]int {
	counts := map[string]int{}
	lastMono := strings.LastIndex(src, "}}")
	i := 0
	for i < len(src) {
		if src[i] == '\\' && i+1 < len(src) {
			i += 2
			continue
		}
		if i+1 < len(src) && src[i] == '{' && src[i+1] == '{' {
			if i < lastMono {
				if idx := strings.Index(src[i+2:], "}}"); idx >= 0 {
					i = i + 2 + idx + 2
					continue
				}
			}
			i += 2
			continue
		}
		if src[i] == '{' {
			if tag, end, ok := parseMacroAt(src, i); ok {
				if tag.name == "code" || tag.name == "noformat" {
					closer := "{" + tag.name + "}"
					if idx := strings.Index(src[end:], closer); idx >= 0 {
						i = end + idx + len(closer)
					} else {
						i = len(src)
					}
					continue
				}
				if !tag.hasParams && len(tag.name) >= 2 {
					counts[tag.name]++
				}
				i = end
				continue
			}
		}
		i++
	}
	return counts
}

func parseMacroBlockParams(name, params string) (lang, title string) {
	if params == "" {
		return "", ""
	}
	parts := strings.Split(params, "|")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, hasEq := strings.Cut(part, "=")
		if !hasEq {
			if i == 0 && name == "code" {
				lang = part
			}
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "language", "lang":
			if name == "code" {
				lang = strings.TrimSpace(v)
			}
		case "title":
			title = strings.TrimSpace(v)
		}
	}
	return lang, title
}

func parseMacroParamValue(params, key string) string {
	for _, part := range strings.Split(params, "|") {
		k, v, hasEq := strings.Cut(part, "=")
		if hasEq && strings.EqualFold(strings.TrimSpace(k), key) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wikiPanelKind(title string) string {
	t := strings.ToLower(strings.TrimSpace(title))
	switch {
	case strings.HasPrefix(t, "warning"), strings.HasPrefix(t, "caution"):
		return "WARNING"
	case strings.HasPrefix(t, "error"), strings.HasPrefix(t, "danger"), strings.HasPrefix(t, "critical"):
		return "CAUTION"
	case strings.HasPrefix(t, "tip"), strings.HasPrefix(t, "success"):
		return "TIP"
	default:
		return "NOTE"
	}
}

func splitWikiTableRow(line string) []string {
	s := strings.TrimSpace(line)
	if strings.HasPrefix(s, "||") {
		s = s[2:]
		s = strings.TrimSuffix(s, "||")
	} else if strings.HasPrefix(s, "|") {
		s = s[1:]
		s = strings.TrimSuffix(s, "|")
	}
	var cells []string
	var cur strings.Builder
	inBrackets := false
	inBang := false
	inMono := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			cur.WriteByte(c)
			cur.WriteByte(s[i+1])
			i++
			continue
		}
		if !inMono && i+1 < len(s) && c == '{' && s[i+1] == '{' {
			inMono = true
			cur.WriteString("{{")
			i++
			continue
		}
		if inMono && i+1 < len(s) && c == '}' && s[i+1] == '}' {
			inMono = false
			cur.WriteString("}}")
			i++
			continue
		}
		if !inMono {
			if c == '[' && !inBrackets {
				inBrackets = true
			} else if c == ']' && inBrackets {
				inBrackets = false
			} else if c == '!' && !inBrackets {
				if inBang {
					inBang = false
				} else if i+1 < len(s) && s[i+1] != '|' && !isASCIIOrUnicodeSpace(s[i+1:]) {
					inBang = true
				}
			} else if c == '|' && !inBrackets && !inBang {
				if i+1 < len(s) && s[i+1] == '|' {
					i++
				}
				if len(cells) >= maxTableCols {
					cur.WriteByte('|')
					continue
				}
				cells = append(cells, cur.String())
				cur.Reset()
				continue
			}
		}
		cur.WriteByte(c)
	}
	if len(cells) >= maxTableCols && len(cells) > 0 {
		cells[len(cells)-1] += "|" + cur.String()
	} else {
		cells = append(cells, cur.String())
	}
	return cells
}

// --- Linear-time inline parser ---

type wikiPieceKind uint8

const (
	wpText wikiPieceKind = iota
	wpRaw                // already-converted Markdown (links, code spans, images, breaks)
	wpDelim
)

type wikiPiece struct {
	kind   wikiPieceKind
	text   string
	delim  string // "*", "_", "-", "+", "??", "^", "~"
	opens  bool
	closes bool
}

func (p *wikiParser) parseInline(s string, inTable, lineStart bool) string {
	return p.parseInlineDepth(s, inTable, lineStart, 0)
}

func (p *wikiParser) parseInlineDepth(s string, inTable, lineStart bool, depth int) string {
	if s == "" {
		return ""
	}
	if depth >= TextMaxDepth {
		p.c.markDepthExceeded()
		if inTable {
			return escapeTableText(s)
		}
		return escapeText(s, lineStart)
	}

	var pieces []wikiPiece
	var plainBuf strings.Builder
	lastMono := strings.LastIndex(s, "}}")
	lastBracket := strings.LastIndexByte(s, ']')
	lastBang := strings.LastIndexByte(s, '!')
	noMacroClose := map[string]bool{}
	atLineStart := lineStart

	addText := func(txt string, raw bool) {
		if txt == "" {
			return
		}
		if raw {
			pieces = append(pieces, wikiPiece{kind: wpRaw, text: txt})
			atLineStart = strings.HasSuffix(txt, "\n")
			return
		}
		p.c.scanIssueKeys(txt)
		var esc string
		if inTable {
			esc = escapeTableText(txt)
		} else {
			esc = escapeText(txt, atLineStart)
		}
		pieces = append(pieces, wikiPiece{kind: wpText, text: esc})
		atLineStart = strings.HasSuffix(txt, "\n")
	}

	flushPlain := func() {
		if plainBuf.Len() == 0 {
			return
		}
		addText(plainBuf.String(), false)
		plainBuf.Reset()
	}

	i := 0
	for i < len(s) {
		c := s[i]

		if c == '\n' {
			flushPlain()
			if inTable {
				pieces = append(pieces, wikiPiece{kind: wpRaw, text: "<br>"})
			} else {
				pieces = append(pieces, wikiPiece{kind: wpRaw, text: "\n"})
			}
			atLineStart = true
			i++
			continue
		}

		// Forced line break \\ and backslash escapes for wiki punctuation.
		if c == '\\' && i+1 < len(s) {
			next := s[i+1]
			if next == '\\' {
				txt := strings.TrimRight(plainBuf.String(), " \t")
				plainBuf.Reset()
				addText(txt, false)
				if inTable {
					pieces = append(pieces, wikiPiece{kind: wpRaw, text: "<br>"})
				} else {
					pieces = append(pieces, wikiPiece{kind: wpRaw, text: "  \n"})
				}
				atLineStart = true
				i += 2
				for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
					i++
				}
				continue
			}
			if isWikiEscapable(next) {
				flushPlain()
				addText(string(next), false)
				i += 2
				continue
			}
		}

		// Monospace / inline code: {{...}}
		if c == '{' && i+1 < len(s) && s[i+1] == '{' {
			if i < lastMono {
				if idx := strings.Index(s[i+2:], "}}"); idx >= 0 {
					flushPlain()
					end := i + 2 + idx
					code := inlineCodeSpan(s[i+2:end], inTable)
					pieces = append(pieces, wikiPiece{kind: wpRaw, text: code})
					atLineStart = false
					i = end + 2
					continue
				}
			}
			plainBuf.WriteString("{{")
			i += 2
			continue
		}

		// Inline macros: {color:...}...{color}, {code}...{code}, {noformat}...{noformat}, {anchor:...}, unknown.
		if c == '{' {
			if tag, end, ok := parseMacroAt(s, i); ok {
				switch tag.name {
				case "code", "noformat":
					flushPlain()
					if !noMacroClose[tag.name] {
						closer := "{" + tag.name + "}"
						if idx := strings.Index(s[end:], closer); idx >= 0 {
							body := s[end : end+idx]
							code := inlineCodeSpan(body, inTable)
							pieces = append(pieces, wikiPiece{kind: wpRaw, text: code})
							atLineStart = false
							i = end + idx + len(closer)
							continue
						}
						noMacroClose[tag.name] = true
					}
					plainBuf.WriteString(s[i:end])
					i = end
					continue
				case "color":
					flushPlain()
					if tag.hasParams {
						if !noMacroClose["color"] {
							closer := "{color}"
							if idx := strings.Index(s[end:], closer); idx >= 0 {
								inner := p.parseInlineDepth(s[end:end+idx], inTable, atLineStart, depth+1)
								pieces = append(pieces, wikiPiece{kind: wpRaw, text: inner})
								atLineStart = strings.HasSuffix(inner, "\n")
								i = end + idx + len(closer)
								continue
							}
							noMacroClose["color"] = true
						}
					}
					// Bare stray {color} without opener: drop cleanly.
					i = end
					continue
				case "anchor":
					flushPlain()
					i = end
					continue
				default:
					if len(tag.name) >= 2 || tag.hasParams {
						flushPlain()
						p.c.addUnknown(tag.name)
						if !noMacroClose[tag.name] {
							closer := "{" + tag.name + "}"
							if idx := strings.Index(s[end:], closer); idx >= 0 {
								inner := p.parseInlineDepth(s[end:end+idx], inTable, atLineStart, depth+1)
								pieces = append(pieces, wikiPiece{kind: wpRaw, text: inner})
								atLineStart = strings.HasSuffix(inner, "\n")
								i = end + idx + len(closer)
								continue
							}
							noMacroClose[tag.name] = true
						}
						if tag.hasParams && tag.params != "" {
							plainBuf.WriteString(tag.params)
						}
						i = end
						continue
					}
				}
			}
		}

		// Links, mentions, and attachment references: [...]
		if c == '[' && i < lastBracket {
			if md, end, ok := p.parseWikiLink(s, i); ok {
				flushPlain()
				pieces = append(pieces, wikiPiece{kind: wpRaw, text: md})
				atLineStart = false
				i = end
				continue
			}
		}

		// Images / pictures: !file.png! or !https://...!
		if c == '!' && i < lastBang {
			if md, end, ok := p.parseWikiImage(s, i); ok {
				flushPlain()
				pieces = append(pieces, wikiPiece{kind: wpRaw, text: md})
				atLineStart = false
				i = end
				continue
			}
		}

		// Bare URLs (avoid mangling underscores/hyphens/pluses inside URLs).
		if (c == 'h' || c == 'H' || c == 'w' || c == 'W' || c == 'm' || c == 'M') && isBareURLStart(s, i) {
			if urlStr, end, ok := scanBareURL(s, i); ok {
				flushPlain()
				p.c.scanBrowseURL(urlStr)
				pieces = append(pieces, wikiPiece{kind: wpRaw, text: urlStr})
				atLineStart = false
				i = end
				continue
			}
		}

		// Emphasis delimiters: *, _, -, +, ??, ^, ~
		if c == '?' && i+1 < len(s) && s[i+1] == '?' {
			opens, closes := wikiDelimBounds(s, i, i+2, '?')
			if opens || closes {
				flushPlain()
				pieces = append(pieces, wikiPiece{kind: wpDelim, delim: "??", opens: opens, closes: closes})
				atLineStart = false
				i += 2
				continue
			}
		}
		if c == '*' || c == '_' || c == '-' || c == '+' || c == '^' || c == '~' {
			opens, closes := wikiDelimBounds(s, i, i+1, c)
			if opens || closes {
				flushPlain()
				pieces = append(pieces, wikiPiece{kind: wpDelim, delim: string(c), opens: opens, closes: closes})
				atLineStart = false
				i++
				continue
			}
		}

		// Append non-active character into contiguous plain text buffer so issue
		// keys like OPS-1 and OPS_CORE-12 are never split at '-' or '_'.
		_, size := utf8.DecodeRuneInString(s[i:])
		plainBuf.WriteString(s[i : i+size])
		i += size
	}
	flushPlain()

	return resolveWikiEmphasis(pieces)
}

func isWikiEscapable(c byte) bool {
	return strings.IndexByte(`\*_+-^~?{}[]!|#()'"`, c) >= 0
}

func wikiDelimBounds(s string, start, end int, ch byte) (opens, closes bool) {
	var prev rune
	hasPrev := start > 0
	if hasPrev {
		prev, _ = utf8.DecodeLastRuneInString(s[:start])
	}
	var next rune
	hasNext := end < len(s)
	if hasNext {
		next, _ = utf8.DecodeRuneInString(s[end:])
	}
	if hasNext && !unicode.IsSpace(next) && next != rune(ch) && (!hasPrev || !isIssueWordRune(prev)) {
		opens = true
	}
	if hasPrev && !unicode.IsSpace(prev) && prev != rune(ch) && (!hasNext || !isIssueWordRune(next)) {
		closes = true
	}
	return opens, closes
}

// resolveWikiEmphasis pairs emphasis delimiters in O(n) using bottom stops,
// matching Kura's web/src/components/editor/markdown/inline.ts strategy.
func resolveWikiEmphasis(pieces []wikiPiece) string {
	bottom := map[string]int{}
	for at := 0; at < len(pieces); {
		closer := pieces[at]
		if closer.kind != wpDelim || !closer.closes {
			at++
			continue
		}
		stop := bottom[closer.delim]
		found := -1
		for from := at - 1; from >= stop; from-- {
			if pieces[from].kind == wpDelim && pieces[from].delim == closer.delim && pieces[from].opens {
				found = from
				break
			}
		}
		if found < 0 || found+1 == at {
			bottom[closer.delim] = at
			at++
			continue
		}
		var inner strings.Builder
		for k := found + 1; k < at; k++ {
			inner.WriteString(pieces[k].text)
		}
		open, close := wikiEmphTags(closer.delim)
		wrapped := open + inner.String() + close
		// Drop inner pieces and replace [found..at] with one wpRaw piece.
		pieces[found] = wikiPiece{kind: wpRaw, text: wrapped}
		pieces = append(pieces[:found+1], pieces[at+1:]...)
		for k, v := range bottom {
			if v > found {
				bottom[k] = found
			}
		}
		at = found + 1
	}
	var out strings.Builder
	for _, pc := range pieces {
		if pc.kind == wpDelim {
			out.WriteString(escapeText(pc.delim, false))
		} else {
			out.WriteString(pc.text)
		}
	}
	return out.String()
}

func wikiEmphTags(delim string) (open, close string) {
	switch delim {
	case "*":
		return "**", "**"
	case "_":
		return "*", "*"
	case "-":
		return "~~", "~~"
	case "+":
		return "<u>", "</u>"
	case "??":
		return "*", "*"
	default:
		// Superscript (^) and subscript (~) keep plain text without raw HTML.
		return "", ""
	}
}

func (p *wikiParser) parseWikiLink(s string, at int) (string, int, bool) {
	end := -1
	for j := at + 1; j < len(s); j++ {
		if s[j] == '\n' || s[j] == '[' {
			return "", 0, false
		}
		if s[j] == '\\' && j+1 < len(s) {
			j++
			continue
		}
		if s[j] == ']' {
			end = j
			break
		}
	}
	if end < 0 || end == at+1 {
		return "", 0, false
	}
	inner := s[at+1 : end]

	// User mention: [~accountid:ID] or [~username]
	if strings.HasPrefix(inner, "~") {
		rawUser := strings.TrimSpace(inner[1:])
		if rawUser == "" {
			return "", 0, false
		}
		id := rawUser
		name := rawUser
		if strings.HasPrefix(strings.ToLower(rawUser), "accountid:") {
			id = strings.TrimSpace(rawUser[len("accountid:"):])
			name = ""
		}
		p.c.addPerson(TextPersonRef{ID: id, Name: name})
		display := name
		if display == "" {
			display = id
		}
		return "@" + escapeText(display, false), end + 1, true
	}

	// Attachment reference: [^filename.ext]
	if strings.HasPrefix(inner, "^") {
		name := strings.TrimSpace(inner[1:])
		if name == "" {
			return "", 0, false
		}
		p.c.addFile(TextFileRef{Name: name, Inline: true})
		return `\[` + escapeText(name, false) + `\]`, end + 1, true
	}

	// Anchor link: [#anchor]
	if strings.HasPrefix(inner, "#") {
		anchor := strings.TrimSpace(inner[1:])
		if anchor == "" {
			return "", 0, false
		}
		return escapeText(anchor, false), end + 1, true
	}

	// Aliased link: [alias|target] or [alias|target|tip]
	if strings.ContainsRune(inner, '|') {
		parts := strings.SplitN(inner, "|", 3)
		alias := strings.TrimSpace(parts[0])
		target := strings.TrimSpace(parts[1])
		tip := ""
		if len(parts) == 3 {
			tip = strings.TrimSpace(parts[2])
		}
		if strings.HasPrefix(target, "^") {
			name := strings.TrimSpace(target[1:])
			p.c.addFile(TextFileRef{Name: name, Inline: true})
			display := alias
			if display == "" {
				display = name
			}
			return `\[` + escapeText(display, false) + `\]`, end + 1, true
		}
		if strings.HasPrefix(target, "~") {
			rawUser := strings.TrimSpace(target[1:])
			id, name := rawUser, rawUser
			if strings.HasPrefix(strings.ToLower(rawUser), "accountid:") {
				id = strings.TrimSpace(rawUser[len("accountid:"):])
				name = ""
			}
			p.c.addPerson(TextPersonRef{ID: id, Name: name})
			display := alias
			if display == "" {
				display = name
				if display == "" {
					display = id
				}
			}
			return escapeText(display, false), end + 1, true
		}
		if strings.HasPrefix(target, "#") {
			display := alias
			if display == "" {
				display = strings.TrimSpace(target[1:])
			}
			return escapeText(display, false), end + 1, true
		}
		p.c.scanIssueKeys(alias)
		p.c.scanBrowseURL(target)
		if md, ok := formatLink(escapeText(alias, false), target, tip); ok {
			return md, end + 1, true
		}
		// Unsafe scheme or non-URL target: keep text escaped with no link.
		if alias != "" {
			return escapeText(alias, false), end + 1, true
		}
		return `\[` + escapeText(inner, false) + `\]`, end + 1, true
	}

	// Bare URL link: [https://example.com] or [mailto:a@b.com]
	p.c.scanBrowseURL(inner)
	if md, ok := formatLink(escapeText(strings.TrimSpace(inner), false), inner, ""); ok {
		return md, end + 1, true
	}
	return "", 0, false
}

func (p *wikiParser) parseWikiImage(s string, at int) (string, int, bool) {
	end := -1
	for j := at + 1; j < len(s); j++ {
		if s[j] == '\n' {
			return "", 0, false
		}
		if s[j] == '!' {
			end = j
			break
		}
	}
	if end < 0 || end == at+1 {
		return "", 0, false
	}
	inner := s[at+1 : end]
	if unicode.IsSpace(rune(inner[0])) || unicode.IsSpace(rune(inner[len(inner)-1])) {
		return "", 0, false
	}
	target, rawAttrs, _ := strings.Cut(inner, "|")
	target = strings.TrimSpace(target)
	if target == "" {
		return "", 0, false
	}
	alt := ""
	if rawAttrs != "" {
		for _, part := range strings.Split(rawAttrs, ",") {
			k, v, hasEq := strings.Cut(part, "=")
			if hasEq && (strings.EqualFold(strings.TrimSpace(k), "alt") || strings.EqualFold(strings.TrimSpace(k), "title")) && alt == "" {
				alt = strings.TrimSpace(v)
			}
		}
	}

	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if strings.ContainsAny(target, " \t") {
			return "", 0, false
		}
		href, ok := safeHref(target)
		if !ok {
			return "", 0, false
		}
		p.c.scanBrowseURL(target)
		p.c.addFile(TextFileRef{
			Name:     alt,
			URL:      href,
			External: true,
			Inline:   true,
		})
		label := strings.ReplaceAll(escapeText(alt, false), "\n", " ")
		return "![" + label + "](" + href + ")", end + 1, true
	}

	name := strings.TrimPrefix(target, "^")
	if !looksLikeFilename(name) {
		return "", 0, false
	}
	p.c.addFile(TextFileRef{Name: name, Inline: true})
	display := alt
	if display == "" {
		display = name
	}
	return `\[` + escapeText(display, false) + `\]`, end + 1, true
}

func looksLikeFilename(s string) bool {
	if s == "" || strings.ContainsAny(s, "<>{}[]\"'\n\r\t") {
		return false
	}
	dot := strings.LastIndexByte(s, '.')
	if dot <= 0 || dot >= len(s)-1 {
		return false
	}
	ext := s[dot+1:]
	if len(ext) > 10 {
		return false
	}
	for i := 0; i < len(ext); i++ {
		c := ext[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func isBareURLStart(s string, at int) bool {
	if at > 0 {
		prev, _ := utf8.DecodeLastRuneInString(s[:at])
		if isIssueWordRune(prev) || strings.ContainsRune("/@.=&-", prev) {
			return false
		}
	}
	rem := s[at:]
	if len(rem) < 8 {
		return false
	}
	lower := strings.ToLower(rem[:min(len(rem), 10)])
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "www.") || strings.HasPrefix(lower, "mailto:")
}

func scanBareURL(s string, at int) (string, int, bool) {
	i := at
	for i < len(s) {
		c := s[i]
		if c <= ' ' || c == '<' || c == '>' || c == '[' || c == ']' || c == '{' || c == '}' || c == '|' || c == '"' || c == '\'' || c == '\\' {
			break
		}
		i++
	}
	raw := s[at:i]
	unmatched := 0
	for k := 0; k < len(raw); k++ {
		if raw[k] == '(' {
			unmatched++
		} else if raw[k] == ')' {
			unmatched--
		}
	}
	end := len(raw)
	for end > 0 {
		last := raw[end-1]
		if last == ')' && unmatched < 0 {
			unmatched++
			end--
		} else if strings.IndexByte("?!.,:*_~", last) >= 0 {
			end--
		} else {
			break
		}
	}
	trimmed := raw[:end]
	if trimmed == "" {
		return "", 0, false
	}
	check := trimmed
	if strings.HasPrefix(strings.ToLower(trimmed), "www.") {
		if !strings.ContainsRune(trimmed[4:], '.') {
			return "", 0, false
		}
		check = "http://" + trimmed
	}
	if _, ok := safeHref(check); !ok {
		return "", 0, false
	}
	return trimmed, at + end, true
}

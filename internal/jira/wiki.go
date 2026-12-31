package jira

import (
	"regexp"
	"sort"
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

	lineStarts, lineEnds := computeLineBounds(src)
	macros, monoClose := pairMacroTags(src, lineStarts, lineEnds)
	w := wikiParser{
		src:            src,
		c:              &c,
		lineStarts:     lineStarts,
		lineEnds:       lineEnds,
		macros:         macros,
		monoClose:      monoClose,
		activeClosePos: map[int]int{},
		skippedClosers: map[int]bool{},
	}
	md := w.parse()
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
)

type wikiListLevel struct {
	ordered bool
	delim   string // "-", "*", ".", ")"
	count   int
	width   int // column width of marker (e.g. "- " is 2, "1. " is 3)
}

type wikiFrame struct {
	kind           wikiFrameKind
	name           string
	panelKind      string
	title          string
	closePos       int // exact byte offset of paired closer, or -1 for root
	inListItem     bool
	listIndent     string
	blocks         []string
	para           []string
	paraOffset     int
	table          [][]string
	tableCols      int
	list           []wikiListLevel
	listLines      []string
	lastListMarker string
}

func (f *wikiFrame) flushAll(p *wikiParser) {
	f.flushPara(p)
	f.flushList()
	f.flushTable(p)
}

func (f *wikiFrame) flushPara(p *wikiParser) {
	if len(f.para) == 0 {
		return
	}
	raw := strings.Join(f.para, "\n")
	off := f.paraOffset
	f.para = f.para[:0]
	rendered, _ := p.parseInlineDepth(raw, off, false, true, 0)
	rendered = strings.Trim(rendered, " \t")
	if rendered != "" {
		if d := len(rendered) - len(raw); d > 0 {
			p.addBytes(d)
		}
		f.appendRenderedBlock(rendered)
	}
}

func (f *wikiFrame) flushList() {
	if len(f.listLines) == 0 {
		return
	}
	if len(f.list) > 0 {
		f.lastListMarker = f.list[0].delim
	}
	f.blocks = append(f.blocks, strings.Join(f.listLines, "\n"))
	f.listLines = f.listLines[:0]
	f.list = f.list[:0]
}

func (f *wikiFrame) flushTable(p *wikiParser) {
	if len(f.table) == 0 {
		return
	}
	table, trunc := formatTable(f.table, TextMaxBytes)
	if trunc {
		p.truncated = true
	}
	if table != "" {
		f.appendRenderedBlock(table)
	}
	f.table = f.table[:0]
	f.tableCols = 0
}

func (f *wikiFrame) listContentIndent() string {
	cols := 0
	for _, lvl := range f.list {
		cols += lvl.width
	}
	return strings.Repeat(" ", cols)
}

func (f *wikiFrame) hasOpenList() bool {
	return len(f.listLines) > 0 && len(f.para) == 0 && len(f.table) == 0
}

func (f *wikiFrame) appendToLastListItem(s string, indent string, p *wikiParser) {
	if s == "" || len(f.listLines) == 0 {
		return
	}
	indented := prefixLines(s, indent, indent, "")
	f.listLines = append(f.listLines, indented)
	p.addBytes(len(indented) + 1 + p.quoteDepth*2*(1+strings.Count(indented, "\n")))
}

func (f *wikiFrame) appendRenderedBlock(s string) {
	if s == "" {
		return
	}
	f.blocks = append(f.blocks, s)
	f.lastListMarker = ""
}

func (f *wikiFrame) addBlock(s string, p *wikiParser) {
	if s == "" {
		return
	}
	f.appendRenderedBlock(s)
	p.addBytes(len(s) + 2 + p.quoteDepth*2*(1+strings.Count(s, "\n")))
}

func (f *wikiFrame) render(p *wikiParser) string {
	f.flushAll(p)
	body := strings.Join(f.blocks, "\n\n")
	if len(body) > TextMaxBytes {
		body = truncateInner(body)
		p.truncated = true
	}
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
		if len(body) > TextMaxBytes {
			body = truncateInner(body)
			p.truncated = true
		}
		return head + "\n" + prefixLines(body, "> ", "> ", ">")
	default:
		return body
	}
}

type wikiMacroTag struct {
	name      string
	params    string
	hasParams bool
}

type wikiMacroMatch struct {
	tag        wikiMacroTag
	openStart  int
	openEnd    int
	closeStart int // -1 if unpaired or closer
	closeEnd   int // -1 if unpaired or closer
	openLine   int
	closeLine  int // -1 if unpaired or closer
	isCloser   bool
}

type wikiParser struct {
	src             string
	c               *textCollector
	lineStarts      []int
	lineEnds        []int
	macros          map[int]wikiMacroMatch
	monoClose       map[int]int
	activeClosePos  map[int]int
	skippedClosers  map[int]bool
	stack           []wikiFrame
	quoteDepth      int
	tableNoCloseEnd int
	outBytes        int
	truncated       bool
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

func computeLineBounds(src string) (starts, ends []int) {
	starts = append(starts, 0)
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			ends = append(ends, i)
			starts = append(starts, i+1)
		}
	}
	ends = append(ends, len(src))
	return starts, ends
}

func isWikiBlockOrColorMacro(name string) bool {
	switch name {
	case "code", "noformat", "quote", "panel", "color":
		return true
	default:
		return false
	}
}

// pairMacroTags pairs {code}, {noformat}, {quote}, {panel}, and {color} by
// position in a single O(n) pass, keeps unknown macros unpaired so repeated
// placeholders never lose text, and indexes single-line {{...}} spans so
// neither the block nor inline parser rescans the input.
func pairMacroTags(src string, lineStarts, lineEnds []int) (map[int]wikiMacroMatch, map[int]int) {
	matches := map[int]wikiMacroMatch{}
	monoClose := map[int]int{}
	openStacks := map[string][]int{}
	noRawClose := map[string]bool{}
	checkedMonoLine := -1
	lineLastMono := -1
	curLine := 0

	for i := 0; i < len(src); {
		for curLine+1 < len(lineStarts) && i >= lineStarts[curLine+1] {
			curLine++
		}
		if src[i] == '\\' && i+1 < len(src) {
			i += 2
			continue
		}
		if src[i] == '{' && i+1 < len(src) && src[i+1] == '{' {
			lineEnd := lineEnds[curLine]
			if checkedMonoLine != curLine {
				checkedMonoLine = curLine
				if idx := strings.LastIndex(src[i+2:lineEnd], "}}"); idx >= 0 {
					lineLastMono = i + 2 + idx
				} else {
					lineLastMono = -1
				}
			}
			if i < lineLastMono {
				if idx := strings.Index(src[i+2:lineEnd], "}}"); idx >= 0 {
					end := i + 2 + idx + 2
					monoClose[i] = end
					i = end
					continue
				}
			}
			i += 2
			continue
		}
		if (src[i] == 'h' || src[i] == 'H' || src[i] == 'w' || src[i] == 'W') && isBareURLStart(src, i) {
			j := i
			for j < len(src) {
				c := src[j]
				if c <= ' ' || c == '<' || c == '>' || c == '[' || c == ']' || c == '|' || c == '"' || c == '\'' || c == '\\' {
					break
				}
				if c == '{' {
					if j+1 < len(src) && src[j+1] == '{' {
						break
					}
					if tag, end, ok := parseMacroAt(src, j); ok {
						if isWikiBlockOrColorMacro(tag.name) {
							break
						}
						j = end
						continue
					}
				}
				j++
			}
			if j > i {
				i = j
				continue
			}
		}
		if src[i] == '{' {
			tag, end, ok := parseMacroAt(src, i)
			if !ok {
				i++
				continue
			}
			if !tag.hasParams && len(tag.name) < 2 {
				i = end
				continue
			}
			if tag.name == "code" || tag.name == "noformat" {
				if !noRawClose[tag.name] {
					closer := "{" + tag.name + "}"
					if idx := strings.Index(src[end:], closer); idx >= 0 {
						cStart := end + idx
						cEnd := cStart + len(closer)
						cLine := sort.Search(len(lineStarts), func(k int) bool {
							return lineStarts[k] > cStart
						}) - 1
						matches[i] = wikiMacroMatch{
							tag:        tag,
							openStart:  i,
							openEnd:    end,
							closeStart: cStart,
							closeEnd:   cEnd,
							openLine:   curLine,
							closeLine:  cLine,
						}
						matches[cStart] = wikiMacroMatch{
							tag:        wikiMacroTag{name: tag.name},
							openStart:  cStart,
							openEnd:    cEnd,
							closeStart: -1,
							closeEnd:   -1,
							openLine:   cLine,
							closeLine:  -1,
							isCloser:   true,
						}
						i = cEnd
						continue
					}
					noRawClose[tag.name] = true
				}
				matches[i] = wikiMacroMatch{
					tag:        tag,
					openStart:  i,
					openEnd:    end,
					closeStart: -1,
					closeEnd:   -1,
					openLine:   curLine,
					closeLine:  -1,
				}
				i = end
				continue
			}
			if !isWikiBlockOrColorMacro(tag.name) {
				matches[i] = wikiMacroMatch{
					tag:        tag,
					openStart:  i,
					openEnd:    end,
					closeStart: -1,
					closeEnd:   -1,
					openLine:   curLine,
					closeLine:  -1,
				}
				i = end
				continue
			}
			stack := openStacks[tag.name]
			if !tag.hasParams && len(stack) > 0 {
				oPos := stack[len(stack)-1]
				openStacks[tag.name] = stack[:len(stack)-1]
				m := matches[oPos]
				m.closeStart = i
				m.closeEnd = end
				m.closeLine = curLine
				matches[oPos] = m
				matches[i] = wikiMacroMatch{
					tag:        tag,
					openStart:  i,
					openEnd:    end,
					closeStart: -1,
					closeEnd:   -1,
					openLine:   curLine,
					closeLine:  -1,
					isCloser:   true,
				}
			} else {
				matches[i] = wikiMacroMatch{
					tag:        tag,
					openStart:  i,
					openEnd:    end,
					closeStart: -1,
					closeEnd:   -1,
					openLine:   curLine,
					closeLine:  -1,
				}
				openStacks[tag.name] = append(stack, i)
			}
			i = end
			continue
		}
		i++
	}
	return matches, monoClose
}

func (p *wikiParser) parse() string {
	p.stack = []wikiFrame{{kind: frameRoot, closePos: -1}}
	hasPending := false
	pendingText := ""
	pendingOff := 0

	for i := 0; i < len(p.lineStarts) && !p.truncated; {
		line := p.src[p.lineStarts[i]:p.lineEnds[i]]
		off := p.lineStarts[i]
		if hasPending {
			line = pendingText
			off = pendingOff
			hasPending = false
		}
		trimmed := strings.TrimSpace(line)

		// Table rows starting with '|' keep multi-line raw {code}/{noformat} blocks,
		// stop before an active closer of an open frame, and continue until a
		// closing unescaped '|' before a blank line, next row, or frame closer.
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "|") {
			rowSrc, rowOff, endLine, closerPos := p.collectTableRow(i, line, off)
			f := p.top()
			f.flushPara(p)
			f.flushList()
			p.addTableRow(f, rowSrc, rowOff)
			if closerPos >= 0 {
				pendingText = p.src[closerPos:p.lineEnds[endLine]]
				pendingOff = closerPos
				hasPending = true
				i = endLine
				continue
			}
			i = endLine + 1
			continue
		}

		// Find the earliest active closer, skipped closer, or multiline paired macro
		// anywhere in the line so mid-line openers never desynchronize later closers.
		if splitIdx, m, kind, found := p.findBlockEvent(line, off, i); found {
			before := line[:splitIdx]
			if strings.TrimSpace(before) != "" {
				p.processNormalLine(before, off)
			}
			switch kind {
			case eventActiveCloser:
				p.closeFrameAt(m.openStart)
				after := p.src[m.openEnd:p.lineEnds[i]]
				if strings.TrimSpace(after) != "" {
					pendingText = after
					pendingOff = m.openEnd
					hasPending = true
					continue
				}
				i++
			case eventSkippedCloser:
				delete(p.skippedClosers, m.openStart)
				after := p.src[m.openEnd:p.lineEnds[i]]
				if strings.TrimSpace(after) != "" {
					pendingText = after
					pendingOff = m.openEnd
					hasPending = true
					continue
				}
				i++
			case eventRawBlock:
				body := p.src[m.openEnd:m.closeStart]
				body = strings.TrimPrefix(body, "\n")
				body = strings.TrimSuffix(body, "\n")
				lang, title := parseMacroBlockParams(m.tag.name, m.tag.params)
				f := p.top()
				var block string
				if title != "" {
					p.c.scanIssueKeys(title)
					block = "**" + escapeText(title, false) + "**\n\n" + fencedCodeBlock(lang, body)
				} else {
					block = fencedCodeBlock(lang, body)
				}
				if f.hasOpenList() {
					f.appendToLastListItem(block, f.listContentIndent(), p)
				} else {
					f.flushAll(p)
					f.addBlock(block, p)
				}
				i = m.closeLine
				after := p.src[m.closeEnd:p.lineEnds[i]]
				if strings.TrimSpace(after) != "" {
					pendingText = after
					pendingOff = m.closeEnd
					hasPending = true
					continue
				}
				i++
			case eventContainerOpen:
				p.openContainer(m)
				after := p.src[m.openEnd:p.lineEnds[i]]
				if strings.TrimSpace(after) != "" {
					pendingText = after
					pendingOff = m.openEnd
					hasPending = true
					continue
				}
				i++
			}
			continue
		}

		// Blank line closes paragraphs, lists, and tables.
		if trimmed == "" {
			p.top().flushAll(p)
			i++
			continue
		}

		p.processNormalLine(line, off)
		i++
	}

	// Flush any unclosed container frames cleanly.
	for len(p.stack) > 1 {
		p.popAndAttach()
	}
	return p.stack[0].render(p)
}

type blockEventKind uint8

const (
	eventActiveCloser blockEventKind = iota + 1
	eventSkippedCloser
	eventRawBlock
	eventContainerOpen
)

func (p *wikiParser) findBlockEvent(line string, off, lineIdx int) (splitIdx int, m wikiMacroMatch, kind blockEventKind, ok bool) {
	for j := 0; j < len(line); j++ {
		if line[j] == '\\' && j+1 < len(line) {
			j++
			continue
		}
		absPos := off + j
		if line[j] == '{' && j+1 < len(line) && line[j+1] == '{' {
			if end, matched := p.monoClose[absPos]; matched {
				rel := end - off
				if rel > j && rel <= len(line) {
					j = rel - 1
					continue
				}
				return 0, wikiMacroMatch{}, 0, false
			}
			j++
			continue
		}
		if line[j] != '{' {
			continue
		}
		match, exists := p.macros[absPos]
		if !exists {
			continue
		}
		if p.activeClosePos[absPos] > 0 {
			return j, match, eventActiveCloser, true
		}
		if p.skippedClosers[absPos] {
			return j, match, eventSkippedCloser, true
		}
		if match.closeStart >= 0 {
			if match.tag.name == "quote" || match.tag.name == "panel" {
				return j, match, eventContainerOpen, true
			}
			if match.closeLine > lineIdx {
				if match.tag.name == "code" || match.tag.name == "noformat" {
					return j, match, eventRawBlock, true
				}
				return j, match, eventContainerOpen, true
			}
		}
		// Jump past same-line or unpaired macro tag.
		if rel := match.openEnd - off; rel > j {
			j = rel - 1
		}
	}
	return 0, wikiMacroMatch{}, 0, false
}

func (p *wikiParser) openContainer(m wikiMacroMatch) {
	var frame wikiFrame
	switch m.tag.name {
	case "quote":
		frame = wikiFrame{kind: frameQuote, name: "quote", closePos: m.closeStart}
	case "panel":
		title := parseMacroParamValue(m.tag.params, "title")
		frame = wikiFrame{
			kind:      framePanel,
			name:      "panel",
			panelKind: wikiPanelKind(title),
			title:     title,
			closePos:  m.closeStart,
		}
	case "color":
		frame = wikiFrame{kind: frameColor, name: "color", closePos: m.closeStart}
	default:
		return
	}

	parent := p.top()
	inList := parent.hasOpenList()
	if inList {
		frame.inListItem = true
		frame.listIndent = parent.listContentIndent()
	} else {
		parent.flushAll(p)
	}
	if len(p.stack)-1 >= TextMaxDepth {
		p.c.markDepthExceeded()
		p.skippedClosers[m.closeStart] = true
		return
	}
	p.stack = append(p.stack, frame)
	p.activeClosePos[m.closeStart]++
	if frame.kind == frameQuote || frame.kind == framePanel {
		p.quoteDepth++
	}
	if frame.kind == framePanel {
		p.addBytes(len(frame.title) + 20 + p.quoteDepth*2)
	}
}

func (p *wikiParser) closeFrameAt(closePos int) {
	for len(p.stack) > 1 {
		frame := p.popAndAttach()
		if frame.closePos == closePos {
			break
		}
	}
}

func (p *wikiParser) popAndAttach() wikiFrame {
	frame := p.stack[len(p.stack)-1]
	p.stack = p.stack[:len(p.stack)-1]
	if frame.closePos >= 0 {
		if p.activeClosePos[frame.closePos] <= 1 {
			delete(p.activeClosePos, frame.closePos)
		} else {
			p.activeClosePos[frame.closePos]--
		}
	}
	if frame.kind == frameQuote || frame.kind == framePanel {
		p.quoteDepth--
	}
	rendered := frame.render(p)
	if rendered != "" {
		parent := p.top()
		if frame.inListItem && len(parent.listLines) > 0 {
			indented := prefixLines(rendered, frame.listIndent, frame.listIndent, "")
			parent.listLines = append(parent.listLines, indented)
			p.addBytes(1 + len(frame.listIndent)*(1+strings.Count(rendered, "\n")))
		} else {
			parent.appendRenderedBlock(rendered)
		}
	}
	return frame
}

func (p *wikiParser) collectTableRow(startLine int, firstLine string, firstOff int) (rowSrc string, rowOff int, endLine int, closerPos int) {
	lead := len(firstLine) - len(strings.TrimLeft(firstLine, " \t"))
	rowOff = firstOff + lead
	endLine = startLine
	curEnd, closerPos, _ := p.scanTableLineEndOrCloser(startLine, firstOff+lead, p.lineEnds[startLine], &endLine, false)
	if closerPos >= 0 {
		return p.src[rowOff:closerPos], rowOff, endLine, closerPos
	}
	if endsWithUnescapedPipe(p.src[rowOff:curEnd]) {
		return p.src[rowOff:curEnd], rowOff, endLine, -1
	}
	// Look ahead for a closing '|' before a blank line, next row, frame closer,
	// or block opener; skip lines already proved non-closing in O(1).
	scanLine := endLine + 1
	if scanLine < p.tableNoCloseEnd {
		return p.src[rowOff:curEnd], rowOff, endLine, -1
	}
	for scanLine < len(p.lineStarts) {
		ls := p.lineStarts[scanLine]
		le := p.lineEnds[scanLine]
		nextText := p.src[ls:le]
		if strings.TrimSpace(nextText) == "" {
			break
		}
		if strings.HasPrefix(strings.TrimLeft(nextText, " \t"), "|") {
			break
		}
		nextEndLine := scanLine
		nextEnd, nextCloser, hitBlock := p.scanTableLineEndOrCloser(scanLine, ls, le, &nextEndLine, true)
		if hitBlock {
			break
		}
		if nextCloser >= 0 {
			if endsWithUnescapedPipe(p.src[ls:nextEnd]) {
				return p.src[rowOff:nextEnd], rowOff, nextEndLine, nextCloser
			}
			break
		}
		if endsWithUnescapedPipe(p.src[ls:nextEnd]) {
			return p.src[rowOff:nextEnd], rowOff, nextEndLine, -1
		}
		scanLine = nextEndLine + 1
	}
	if scanLine > p.tableNoCloseEnd {
		p.tableNoCloseEnd = scanLine
	}
	return p.src[rowOff:curEnd], rowOff, endLine, -1
}

// scanTableLineEndOrCloser advances past any paired raw {code}/{noformat} block
// that opens on the current line and closes on a later line, stopping early at
// an active or depth-skipped closer of an open outer frame. When stopAtBlock is
// true (look-ahead lines), it also stops before a paired quote/panel or
// multiline color opener so outer rows never cross block boundaries.
func (p *wikiParser) scanTableLineEndOrCloser(lineIdx, startOff, endOff int, outEndLine *int, stopAtBlock bool) (end int, closerPos int, hitBlock bool) {
	pos := startOff
	curLine := lineIdx
	for pos < endOff {
		if p.src[pos] == '\\' && pos+1 < endOff {
			pos += 2
			continue
		}
		if p.src[pos] == '{' && pos+1 < endOff && p.src[pos+1] == '{' {
			if end, ok := p.monoClose[pos]; ok {
				if end > endOff {
					return endOff, -1, false
				}
				pos = end
				continue
			}
			pos += 2
			continue
		}
		if p.src[pos] == '{' {
			if p.activeClosePos[pos] > 0 || p.skippedClosers[pos] {
				return pos, pos, false
			}
			if m, ok := p.macros[pos]; ok && m.closeStart >= 0 {
				if stopAtBlock && (m.tag.name == "quote" || m.tag.name == "panel" ||
					(m.tag.name == "color" && m.closeLine > curLine)) {
					return pos, -1, true
				}
				if m.closeLine > curLine && (m.tag.name == "code" || m.tag.name == "noformat") {
					curLine = m.closeLine
					*outEndLine = curLine
					endOff = p.lineEnds[curLine]
					pos = m.closeEnd
					continue
				}
			}
		}
		pos++
	}
	return endOff, -1, false
}

func endsWithUnescapedPipe(s string) bool {
	s = strings.TrimRight(s, " \t")
	if !strings.HasSuffix(s, "|") {
		return false
	}
	bs := 0
	for i := len(s) - 2; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 0
}

func (p *wikiParser) addTableRow(f *wikiFrame, rowSrc string, rowOff int) {
	cells := p.splitWikiTableRow(rowSrc, rowOff)
	row := make([]string, len(cells))
	rowBytes := 2
	for i, cell := range cells {
		rendered, _ := p.parseInlineDepth(cell.text, cell.offset, true, false, 0)
		rendered = strings.TrimSpace(rendered)
		row[i] = rendered
		rowBytes += len(rendered) + 3
	}
	oldCols := f.tableCols
	cols := min(maxTableCols, len(row))
	if cols > f.tableCols {
		f.tableCols = cols
		p.addBytes((f.tableCols - oldCols) * 3 * len(f.table))
	}
	f.table = append(f.table, row)
	est := max(rowBytes, f.tableCols*3+2)
	p.addBytes(est + p.quoteDepth*2)
	if len(f.table) == 1 {
		p.addBytes(f.tableCols*5 + 2 + p.quoteDepth*2)
	}
}

func (p *wikiParser) processNormalLine(line string, off int) {
	f := p.top()
	trimmed := strings.TrimSpace(line)

	// Horizontal rule: four or more hyphens alone on a line.
	if isWikiRule(trimmed) {
		f.flushAll(p)
		f.addBlock("---", p)
		return
	}

	// Heading: h1. through h6. followed by whitespace (or end of line).
	if level, body, bodyRel, ok := parseWikiHeading(line); ok {
		f.flushAll(p)
		inner, _ := p.parseInlineDepth(body, off+bodyRel, false, false, 0)
		inner = strings.TrimSpace(strings.ReplaceAll(inner, "\n", " "))
		if inner != "" {
			inner = escapeTrailingHeadingHashes(inner)
			f.addBlock(strings.Repeat("#", level)+" "+inner, p)
		}
		return
	}

	// Single-paragraph blockquote: bq. text
	if body, bodyRel, ok := parseWikiBQ(line); ok {
		f.flushAll(p)
		inner, _ := p.parseInlineDepth(body, off+bodyRel, false, true, 0)
		inner = strings.TrimRight(inner, " \t")
		if inner != "" {
			f.addBlock(prefixLines(inner, "> ", "> ", ">"), p)
		}
		return
	}

	// List item (bullet '*', dash '-', ordered '#', and mixed nesting like '*#' / '#*').
	if markers, body, bodyRel, ok := parseWikiList(line); ok {
		f.flushPara(p)
		f.flushTable(p)
		p.addListItem(f, markers, body, off+bodyRel)
		return
	}

	// Continuation line directly below a list item stays in that item until a blank line.
	if f.hasOpenList() {
		cont, _ := p.parseInlineDepth(line, off, false, true, 0)
		cont = strings.TrimRight(cont, " \t")
		f.appendToLastListItem(cont, f.listContentIndent(), p)
		return
	}

	// Ordinary paragraph line.
	f.flushList()
	f.flushTable(p)
	if len(f.para) == 0 {
		f.paraOffset = off
	}
	f.para = append(f.para, line)
	p.addBytes(len(line) + 1 + p.quoteDepth*2)
}

func (p *wikiParser) addListItem(f *wikiFrame, markers, body string, bodyOff int) {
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
		delim := "-"
		width := 2
		if lvlOrdered {
			delim = "."
			width = 3
		}
		f.list = append(f.list, wikiListLevel{ordered: lvlOrdered, delim: delim, count: 1, width: width})
	}
	if len(f.list) == depth {
		if f.list[depth-1].ordered != ordered {
			avoid := ""
			if depth == 1 {
				avoid = f.lastListMarker
			}
			f.list[depth-1] = wikiListLevel{ordered: ordered, delim: pickListMarker(ordered, avoid), count: 0}
		}
	} else {
		avoid := ""
		if depth == 1 {
			avoid = f.lastListMarker
		}
		f.list = append(f.list, wikiListLevel{ordered: ordered, delim: pickListMarker(ordered, avoid), count: 0})
	}

	cur := &f.list[depth-1]
	cur.count++
	marker := cur.delim + " "
	if ordered {
		marker = strconv.Itoa(cur.count) + cur.delim + " "
	}
	cur.width = len(marker)

	indentCols := 0
	for i := range depth - 1 {
		indentCols += f.list[i].width
	}
	indent := strings.Repeat(" ", indentCols)
	rendered, _ := p.parseInlineDepth(body, bodyOff, false, true, 0)
	rendered = strings.TrimRight(rendered, " \t")
	line := prefixLines(rendered, indent+marker, indent+strings.Repeat(" ", len(marker)), "")
	f.listLines = append(f.listLines, line)
	p.addBytes(len(line) + 1 + p.quoteDepth*2*(1+strings.Count(line, "\n")))
}

// --- Block syntax helpers ---

var (
	wikiHeadingRe = regexp.MustCompile(`^([ \t]*h([1-6])\.[ \t]*)(.*)$`)
	wikiBQRe      = regexp.MustCompile(`^([ \t]*bq\.[ \t]+)(.*)$`)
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

func parseWikiHeading(line string) (level int, body string, bodyRel int, ok bool) {
	m := wikiHeadingRe.FindStringSubmatchIndex(line)
	if m == nil {
		return 0, "", 0, false
	}
	afterDot := strings.TrimLeft(line, " \t")[3:]
	if afterDot != "" && afterDot[0] != ' ' && afterDot[0] != '\t' {
		return 0, "", 0, false
	}
	return int(line[m[4]] - '0'), line[m[6]:m[7]], m[6], true
}

func parseWikiBQ(line string) (body string, bodyRel int, ok bool) {
	m := wikiBQRe.FindStringSubmatchIndex(line)
	if m == nil {
		return "", 0, false
	}
	return line[m[4]:m[5]], m[4], true
}

func parseWikiList(line string) (markers, body string, bodyRel int, ok bool) {
	lead := len(line) - len(strings.TrimLeft(line, " \t"))
	s := line[lead:]
	if s == "" {
		return "", "", 0, false
	}
	i := 0
	for i < len(s) && (s[i] == '*' || s[i] == '#' || s[i] == '-') {
		i++
	}
	if i == 0 || i >= len(s) || (s[i] != ' ' && s[i] != '\t') {
		return "", "", 0, false
	}
	rest := s[i:]
	gap := len(rest) - len(strings.TrimLeft(rest, " \t"))
	return s[:i], rest[gap:], lead + i + gap, true
}

func parseMacroAt(s string, at int) (wikiMacroTag, int, bool) {
	if at >= len(s) || s[at] != '{' {
		return wikiMacroTag{}, 0, false
	}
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

type wikiCell struct {
	text   string
	offset int
}

func (p *wikiParser) splitWikiTableRow(line string, lineOff int) []wikiCell {
	s := strings.TrimRight(line, " \t")
	startOff := lineOff
	if strings.HasPrefix(s, "||") {
		s = s[2:]
		startOff += 2
		if endsWithUnescapedDoublePipe(s) {
			s = s[:len(s)-2]
		} else if endsWithUnescapedPipe(s) {
			s = s[:len(s)-1]
		}
	} else if strings.HasPrefix(s, "|") {
		s = s[1:]
		startOff++
		if endsWithUnescapedPipe(s) {
			s = s[:len(s)-1]
		}
	}

	var cells []wikiCell
	cellStart := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		absPos := startOff + i
		if c == '{' && i+1 < len(s) && s[i+1] == '{' {
			if end, ok := p.monoClose[absPos]; ok {
				if rel := end - startOff; rel > i && rel <= len(s) {
					i = rel
					continue
				}
			}
			i += 2
			continue
		}
		if c == '{' {
			if m, ok := p.macros[absPos]; ok && m.closeStart >= 0 &&
				(m.tag.name == "code" || m.tag.name == "noformat") {
				if rel := m.closeEnd - startOff; rel > i && rel <= len(s) {
					i = rel
					continue
				}
			}
		}
		if c == '[' {
			if end, ok := findValidWikiLinkEnd(s, i); ok {
				i = end
				continue
			}
		}
		if c == '!' {
			if end, ok := findValidWikiImageEnd(s, i); ok {
				i = end
				continue
			}
		}
		if c == '|' {
			sepEnd := i + 1
			if sepEnd < len(s) && s[sepEnd] == '|' {
				sepEnd++
			}
			if len(cells) >= maxTableCols {
				i = sepEnd
				continue
			}
			cells = append(cells, wikiCell{text: s[cellStart:i], offset: startOff + cellStart})
			cellStart = sepEnd
			i = sepEnd
			continue
		}
		i++
	}
	if len(cells) >= maxTableCols && len(cells) > 0 {
		cells[len(cells)-1].text += "|" + s[cellStart:]
	} else {
		cells = append(cells, wikiCell{text: s[cellStart:], offset: startOff + cellStart})
	}
	return cells
}

func endsWithUnescapedDoublePipe(s string) bool {
	if !strings.HasSuffix(s, "||") {
		return false
	}
	bs := 0
	for i := len(s) - 3; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	return bs%2 == 0
}

func findValidWikiLinkEnd(s string, at int) (int, bool) {
	end := -1
	for j := at + 1; j < len(s); j++ {
		if s[j] == '\n' || s[j] == '[' {
			return 0, false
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
		return 0, false
	}
	inner := s[at+1 : end]
	if strings.HasPrefix(inner, "~") || strings.HasPrefix(inner, "^") || strings.HasPrefix(inner, "#") {
		return end + 1, strings.TrimSpace(inner[1:]) != ""
	}
	if strings.ContainsRune(inner, '|') {
		parts := strings.SplitN(inner, "|", 3)
		target := strings.TrimSpace(parts[1])
		if strings.HasPrefix(target, "~") || strings.HasPrefix(target, "^") || strings.HasPrefix(target, "#") {
			return end + 1, true
		}
		if _, ok := safeHref(target); ok {
			return end + 1, true
		}
		return 0, false
	}
	if _, ok := safeHref(inner); ok {
		return end + 1, true
	}
	return 0, false
}

func findValidWikiImageEnd(s string, at int) (int, bool) {
	if at+1 >= len(s) || s[at+1] == '|' || isASCIIOrUnicodeSpace(s[at+1:]) {
		return 0, false
	}
	end := -1
	for j := at + 1; j < len(s); j++ {
		if s[j] == '\n' {
			return 0, false
		}
		if s[j] == '!' {
			end = j
			break
		}
	}
	if end < 0 || end == at+1 {
		return 0, false
	}
	inner := s[at+1 : end]
	if isASCIIOrUnicodeSpace(inner) || unicode.IsSpace(rune(inner[len(inner)-1])) {
		return 0, false
	}
	target, rawAttrs, hasPipe := strings.Cut(inner, "|")
	if hasPipe && strings.TrimSpace(rawAttrs) == "" {
		return 0, false
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return 0, false
	}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if strings.ContainsAny(target, " \t") {
			return 0, false
		}
		_, ok := safeHref(target)
		return end + 1, ok
	}
	if !looksLikeFilename(strings.TrimPrefix(target, "^")) {
		return 0, false
	}
	return end + 1, true
}

// --- Linear-time inline parser ---

type wikiPieceKind uint8

const (
	wpText wikiPieceKind = iota
	wpRaw                // already-converted Markdown (links, code spans, images, breaks)
	wpDelim
)

type wikiPiece struct {
	text   string // raw/escaped text for wpText/wpRaw; delimiter token for wpDelim
	kind   wikiPieceKind
	opens  bool
	closes bool
	// endsCode says that the text ends with a code span.
	endsCode bool
}

// parseInlineDepth also reports whether the Markdown ends with a code span.
func (p *wikiParser) parseInlineDepth(s string, baseOff int, inTable, lineStart bool, depth int) (string, bool) {
	if s == "" {
		return "", false
	}
	if depth >= TextMaxDepth {
		p.c.markDepthExceeded()
		if inTable {
			return escapeTableText(s), false
		}
		return escapeText(s, lineStart), false
	}

	var pieces []wikiPiece
	plainStart := -1
	lastBracket := strings.LastIndexByte(s, ']')
	lastBang := strings.LastIndexByte(s, '!')
	atLineStart := lineStart
	badWWWEnd := -1
	badHTTPEnd := -1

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

	flushPlain := func(end int) {
		if plainStart < 0 {
			return
		}
		addText(s[plainStart:end], false)
		plainStart = -1
	}

	i := 0
	for i < len(s) {
		c := s[i]

		if c == '\n' {
			flushPlain(i)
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
				if plainStart >= 0 {
					txt := strings.TrimRight(s[plainStart:i], " \t")
					plainStart = -1
					addText(txt, false)
				}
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
				flushPlain(i)
				addText(string(next), false)
				i += 2
				continue
			}
		}

		absPos := baseOff + i

		// Monospace / inline code: {{...}}
		if c == '{' && i+1 < len(s) && s[i+1] == '{' {
			if end, ok := p.monoClose[absPos]; ok {
				relEnd := end - baseOff
				if relEnd > i+4-1 && relEnd <= len(s) {
					flushPlain(i)
					code := inlineCodeSpan(s[i+2:relEnd-2], inTable)
					pieces = append(pieces, wikiPiece{kind: wpRaw, text: code, endsCode: true})
					atLineStart = false
					i = relEnd
					continue
				}
			}
			if plainStart < 0 {
				plainStart = i
			}
			i += 2
			continue
		}

		// Macros indexed in one O(n) pre-pass.
		if c == '{' {
			if m, ok := p.macros[absPos]; ok {
				relOpenEnd := m.openEnd - baseOff
				if relOpenEnd > len(s) {
					relOpenEnd = len(s)
				}
				if m.isCloser {
					// Stray/unpaired closer (paired closers are jumped over by their opener).
					flushPlain(i)
					p.c.addUnknown(m.tag.name)
					addText(s[i:relOpenEnd], false)
					i = relOpenEnd
					continue
				}
				hasPair := m.closeStart >= 0 && m.closeEnd-baseOff <= len(s)
				switch m.tag.name {
				case "code", "noformat":
					flushPlain(i)
					if hasPair {
						relCloseStart := m.closeStart - baseOff
						relCloseEnd := m.closeEnd - baseOff
						body := strings.TrimPrefix(s[relOpenEnd:relCloseStart], "\n")
						body = strings.TrimSuffix(body, "\n")
						var code string
						if inTable {
							code = inlineCodeSpanLines(body)
						} else {
							code = inlineCodeSpan(body, false)
						}
						// An empty piece would hide a "!" from a link that follows.
						if code != "" {
							pieces = append(pieces, wikiPiece{kind: wpRaw, text: code, endsCode: true})
							atLineStart = false
						}
						i = relCloseEnd
						continue
					}
					addText(s[i:relOpenEnd], false)
					i = relOpenEnd
					continue
				case "color":
					flushPlain(i)
					if hasPair {
						relCloseStart := m.closeStart - baseOff
						relCloseEnd := m.closeEnd - baseOff
						inner, innerEndsCode := p.parseInlineDepth(s[relOpenEnd:relCloseStart], m.openEnd, inTable, atLineStart, depth+1)
						if inner != "" {
							pieces = append(pieces, wikiPiece{kind: wpRaw, text: inner, endsCode: innerEndsCode})
							atLineStart = strings.HasSuffix(inner, "\n")
						}
						i = relCloseEnd
						continue
					}
					addText(s[i:relOpenEnd], false)
					i = relOpenEnd
					continue
				case "anchor":
					flushPlain(i)
					i = relOpenEnd
					continue
				default:
					flushPlain(i)
					p.c.addUnknown(m.tag.name)
					addText(s[i:relOpenEnd], false)
					i = relOpenEnd
					continue
				}
			}
		}

		// Links, mentions, and attachment references: [...]
		if c == '[' && i < lastBracket {
			if md, end, ok := p.parseWikiLink(s, i, inTable); ok {
				if strings.HasPrefix(md, "[") {
					flushPlain(i)
					if len(pieces) > 0 && pieces[len(pieces)-1].kind == wpText {
						pieces[len(pieces)-1].text = escapeTrailingBang(pieces[len(pieces)-1].text)
					}
				} else {
					flushPlain(i)
				}
				pieces = append(pieces, wikiPiece{kind: wpRaw, text: md})
				atLineStart = false
				i = end
				continue
			}
		}

		// Images / pictures: !file.png! or !https://...!
		if c == '!' && i < lastBang {
			if md, end, ok := p.parseWikiImage(s, i); ok {
				flushPlain(i)
				pieces = append(pieces, wikiPiece{kind: wpRaw, text: md})
				atLineStart = false
				i = end
				continue
			}
		}

		// Bare URLs (avoid mangling underscores/hyphens/pluses or {id} path templates inside URLs).
		if (c == 'h' || c == 'H' || c == 'w' || c == 'W') && isBareURLStart(s, i) {
			isW := c == 'w' || c == 'W'
			if !(isW && i < badWWWEnd) && !(!isW && i < badHTTPEnd) {
				if urlStr, skipEnd, ok := p.scanBareURL(s, i, baseOff); ok {
					flushPlain(i)
					p.c.scanBrowseURL(urlStr)
					pieces = append(pieces, wikiPiece{kind: wpRaw, text: urlStr})
					atLineStart = false
					i += len(urlStr)
					continue
				} else if skipEnd > i {
					if isW && skipEnd > badWWWEnd {
						badWWWEnd = skipEnd
					} else if !isW && skipEnd > badHTTPEnd {
						badHTTPEnd = skipEnd
					}
				}
			}
		}

		// Emphasis delimiters: *, _, -, +, ??, ^, ~
		if c == '?' && i+1 < len(s) && s[i+1] == '?' {
			opens, closes := wikiDelimBounds(s, i, i+2, '?')
			if opens || closes {
				flushPlain(i)
				pieces = append(pieces, wikiPiece{kind: wpDelim, text: "??", opens: opens, closes: closes})
				atLineStart = false
				i += 2
				continue
			}
		}
		if c == '*' || c == '_' || c == '-' || c == '+' || c == '^' || c == '~' {
			opens, closes := wikiDelimBounds(s, i, i+1, c)
			if opens || closes {
				flushPlain(i)
				pieces = append(pieces, wikiPiece{kind: wpDelim, text: string(c), opens: opens, closes: closes})
				atLineStart = false
				i++
				continue
			}
		}

		// Append non-active character into contiguous plain text span so issue
		// keys like OPS-1 and OPS_CORE-12 are never split at '-' or '_'.
		_, size := utf8.DecodeRuneInString(s[i:])
		if plainStart < 0 {
			plainStart = i
		}
		i += size
	}
	flushPlain(len(s))

	return resolveWikiEmphasis(pieces)
}

func isWikiEscapable(c byte) bool {
	return strings.IndexByte(`\*_+-^~?{}[]!|#()'"`, c) >= 0
}

func isAlphaNumRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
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
	if hasNext && !unicode.IsSpace(next) && next != rune(ch) && (!hasPrev || !isAlphaNumRune(prev)) {
		opens = true
	}
	if hasPrev && !unicode.IsSpace(prev) && prev != rune(ch) && (!hasNext || !isAlphaNumRune(next)) {
		closes = true
	}
	return opens, closes
}

func wikiDelimSlot(delim string) int {
	switch delim {
	case "*":
		return 0
	case "_":
		return 1
	case "-":
		return 2
	case "+":
		return 3
	case "??":
		return 4
	case "^":
		return 5
	default:
		return 6
	}
}

// resolveWikiEmphasis pairs emphasis delimiters in O(n) using an index-backed
// doubly-linked list of active delimiters and bottom stops, avoiding both
// slice shifting and nested string re-copying.
func resolveWikiEmphasis(pieces []wikiPiece) (string, bool) {
	n := len(pieces)
	prevDelim := make([]int, n)
	nextDelim := make([]int, n)
	firstDelim := -1
	lastDelim := -1
	estBytes := 0
	for i := range n {
		prevDelim[i] = -1
		nextDelim[i] = -1
		estBytes += len(pieces[i].text)
		if pieces[i].kind == wpDelim {
			estBytes++
			prevDelim[i] = lastDelim
			if lastDelim >= 0 {
				nextDelim[lastDelim] = i
			} else {
				firstDelim = i
			}
			lastDelim = i
		}
	}
	var bottom [7]int
	for at := firstDelim; at >= 0; {
		closer := pieces[at]
		if closer.kind != wpDelim || !closer.closes {
			at = nextDelim[at]
			continue
		}
		slot := wikiDelimSlot(closer.text)
		stop := bottom[slot]
		found := -1
		for from := prevDelim[at]; from >= stop; from = prevDelim[from] {
			if pieces[from].kind == wpDelim && pieces[from].text == closer.text && pieces[from].opens {
				found = from
				break
			}
		}
		if found < 0 || found+1 == at {
			bottom[slot] = at
			at = nextDelim[at]
			continue
		}
		for d := nextDelim[found]; d >= 0 && d < at; d = nextDelim[d] {
			pieces[d] = wikiPiece{kind: wpRaw, text: escapeText(pieces[d].text, false)}
		}
		open, close := wikiEmphTags(closer.text)
		pieces[found] = wikiPiece{kind: wpRaw, text: open}
		pieces[at] = wikiPiece{kind: wpRaw, text: close}
		pIdx := prevDelim[found]
		nIdx := nextDelim[at]
		if pIdx >= 0 {
			nextDelim[pIdx] = nIdx
		}
		if nIdx >= 0 {
			prevDelim[nIdx] = pIdx
		}
		for k := range bottom {
			if bottom[k] > found {
				bottom[k] = found
			}
		}
		at = nIdx
	}
	var out strings.Builder
	out.Grow(estBytes)
	endsCode := false
	for i := range n {
		text := pieces[i].text
		if pieces[i].kind == wpDelim {
			text = escapeText(text, false)
		}
		// Superscript and subscript markers leave nothing between their neighbors.
		if text == "" {
			continue
		}
		out.WriteString(separateCodeSpan(endsCode, text))
		out.WriteString(text)
		endsCode = pieces[i].endsCode
	}
	return out.String(), endsCode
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

func (p *wikiParser) parseWikiLink(s string, at int, inTable bool) (string, int, bool) {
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
		if md, ok := formatLink(escapeLabel(alias), target, tip, inTable); ok {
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
	if md, ok := formatLink(escapeLabel(strings.TrimSpace(inner)), inner, "", inTable); ok {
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
	if isASCIIOrUnicodeSpace(inner) || unicode.IsSpace(rune(inner[len(inner)-1])) {
		return "", 0, false
	}
	target, rawAttrs, hasPipe := strings.Cut(inner, "|")
	if hasPipe && strings.TrimSpace(rawAttrs) == "" {
		return "", 0, false
	}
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
		label := strings.ReplaceAll(escapeLabel(alt), "\n", " ")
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
		strings.HasPrefix(lower, "www.")
}

func (p *wikiParser) isWikiURLStop(s string, i, baseOff int) bool {
	c := s[i]
	if c <= ' ' || c == '<' || c == '>' || c == '[' || c == ']' || c == '|' || c == '"' || c == '\'' || c == '\\' {
		return true
	}
	if c == '{' {
		if i+1 < len(s) && s[i+1] == '{' {
			return true
		}
		if m, ok := p.macros[baseOff+i]; ok && (m.closeStart >= 0 || m.isCloser || isWikiBlockOrColorMacro(m.tag.name)) {
			return true
		}
	}
	return false
}

// scanBareURL matches bareURLAt's prefix and www. rules while stopping at wiki
// syntax delimiters. It rejects DEL before calling safeHref and returns
// skipEnd on refused spans so parseInlineDepth skips repeated starts in O(1).
func (p *wikiParser) scanBareURL(s string, at, baseOff int) (url string, skipEnd int, ok bool) {
	rem := s[at:]
	if len(rem) < 8 {
		return "", -1, false
	}
	lower := strings.ToLower(rem[:min(len(rem), 8)])
	isWWW := false
	schemeLen := 0
	switch {
	case strings.HasPrefix(lower, "http://"):
		schemeLen = len("http://")
	case strings.HasPrefix(lower, "https://"):
		schemeLen = len("https://")
	case strings.HasPrefix(lower, "www."):
		isWWW = true
	default:
		return "", -1, false
	}
	if isWWW {
		hasDot := false
		for k := 4; k < len(rem); k++ {
			ch := rem[k]
			if p.isWikiURLStop(s, at+k, baseOff) || ch == '/' || ch == '?' || ch == '#' {
				return "", at + k, false
			}
			if ch == '.' {
				if k == 4 || k+1 >= len(rem) || p.isWikiURLStop(s, at+k+1, baseOff) || strings.IndexByte("/?#.", rem[k+1]) >= 0 {
					return "", at + k, false
				}
				hasDot = true
				break
			}
		}
		if !hasDot {
			return "", len(s), false
		}
	} else {
		if len(rem) <= schemeLen || p.isWikiURLStop(s, at+schemeLen, baseOff) || strings.IndexByte("/?#", rem[schemeLen]) >= 0 {
			return "", -1, false
		}
	}
	i := at
	firstDel := -1
	for i < len(s) && !p.isWikiURLStop(s, i, baseOff) {
		if s[i] == 0x7f && firstDel < 0 {
			firstDel = i - at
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
	if trimmed == "" || (firstDel >= 0 && firstDel < end) {
		return "", i, false
	}
	check := trimmed
	if isWWW {
		rest := trimmed[4:]
		dot := strings.IndexByte(rest, '.')
		if dot <= 0 || dot >= len(rest)-1 {
			return "", i, false
		}
		if strings.ContainsAny(rest[:dot], "/?#") || strings.ContainsAny(rest[dot+1:dot+2], "/?#.") {
			return "", i, false
		}
		check = "http://" + trimmed
	} else if len(trimmed) <= schemeLen || strings.IndexByte("/?#", trimmed[schemeLen]) >= 0 {
		return "", i, false
	}
	if _, ok := safeHref(check); !ok {
		return "", i, false
	}
	return trimmed, -1, true
}

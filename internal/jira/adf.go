package jira

import (
	"bytes"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/mdtext"
)

// ConvertADF converts an Atlassian Document Format (ADF) JSON payload into
// Kura Markdown. It performs no I/O, never panics, always returns valid UTF-8,
// and enforces TextMaxBytes and TextMaxDepth.
func ConvertADF(raw []byte) TextResult {
	var c textCollector
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return TextResult{}
	}
	data := trimmed
	truncatedInput := false
	if len(data) > TextMaxBytes {
		data = data[:TextMaxBytes]
		truncatedInput = true
		c.truncated = true
	}
	root, syntaxErr, depthExceeded, _ := parseJSONBounded(data, truncatedInput)
	if depthExceeded {
		c.markDepthExceeded()
	}
	if syntaxErr {
		c.addUnknown("invalid_adf")
		s, trunc := truncateUTF8(sanitizeUTF8(string(data)), TextMaxBytes)
		if trunc {
			c.truncated = true
		}
		c.scanIssueKeys(s)
		return finalizeResult(escapeText(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), true), &c)
	}

	r := adfRenderer{c: &c}
	var out string
	switch root.kind {
	case jNull:
		return finalizeResult("", &c)
	case jString:
		s := strings.ReplaceAll(strings.ReplaceAll(root.s, "\r\n", "\n"), "\r", "\n")
		c.scanIssueKeys(s)
		out = escapeText(s, true)
	case jObject:
		out = r.renderBlockNode(root, false, 0, "")
	default:
		c.addUnknown("invalid_adf")
		s := sanitizeUTF8(string(data))
		c.scanIssueKeys(s)
		out = escapeText(s, true)
	}
	if r.wTruncated {
		c.truncated = true
	}
	return finalizeResult(out, &c)
}

type adfRenderer struct {
	c          *textCollector
	outBytes   int
	wTruncated bool
}

func (r *adfRenderer) addBytes(n int) {
	r.outBytes += n
	if r.outBytes >= TextMaxBytes {
		r.wTruncated = true
	}
}

func (r *adfRenderer) enter(depth int) bool {
	if r.wTruncated {
		return false
	}
	if depth >= TextMaxDepth {
		r.c.markDepthExceeded()
		return false
	}
	return true
}

func (r *adfRenderer) renderBlocks(nodes []jsonVal, inTable bool, depth int) string {
	if !r.enter(depth) {
		return ""
	}
	var parts []string
	prevListMarker := ""
	for _, node := range nodes {
		if r.wTruncated {
			break
		}
		if node.kind != jObject {
			continue
		}
		part, listMarker := r.renderBlockNodeWithMarker(node, inTable, depth+1, prevListMarker)
		if part != "" {
			parts = append(parts, part)
			prevListMarker = listMarker
		}
	}
	sep := "\n\n"
	if inTable {
		sep = "<br>"
	}
	return strings.Join(parts, sep)
}

func (r *adfRenderer) renderBlockNode(node jsonVal, inTable bool, depth int, avoidListMarker string) string {
	s, _ := r.renderBlockNodeWithMarker(node, inTable, depth, avoidListMarker)
	return s
}

func (r *adfRenderer) renderBlockNodeWithMarker(node jsonVal, inTable bool, depth int, avoidListMarker string) (string, string) {
	if !r.enter(depth) {
		return "", ""
	}
	typ := node.str("type")
	attrs := node.objVal("attrs")
	content := node.arrVal("content")

	// Check block-level marks so documented marks are recognized and unknown ones counted.
	r.checkBlockMarks(node.arrVal("marks"))

	switch typ {
	case "doc", "layoutSection", "layoutColumn", "syncBlock", "bodiedSyncBlock":
		return r.renderBlocks(content, inTable, depth), ""
	case "paragraph":
		s := r.renderInlines(content, inTable, depth, true)
		if !inTable {
			s = strings.TrimLeft(s, " \t")
		}
		return s, ""
	case "heading":
		level := attrs.intDefault("level", 1)
		level = min(6, max(1, level))
		inner := r.renderInlines(content, inTable, depth, false)
		inner = strings.ReplaceAll(inner, "\n", " ")
		inner = strings.TrimSpace(inner)
		if inner == "" {
			return "", ""
		}
		if inTable {
			return "**" + inner + "**", ""
		}
		inner = escapeTrailingHeadingHashes(inner)
		r.addBytes(level + 1)
		return strings.Repeat("#", level) + " " + inner, ""
	case "blockquote":
		body := r.renderBlocks(content, inTable, depth)
		if body == "" {
			return "", ""
		}
		if inTable {
			return body, ""
		}
		if len(body) > TextMaxBytes {
			body = truncateInner(body)
			r.wTruncated = true
		}
		return prefixLines(body, "> ", "> ", ">"), ""
	case "panel":
		kind := calloutKind(attrs.str("panelType"))
		body := r.renderBlocks(content, inTable, depth)
		if inTable {
			label := "**" + strings.ToUpper(kind[:1]) + strings.ToLower(kind[1:]) + ":**"
			if body == "" {
				return label, ""
			}
			return label + " " + body, ""
		}
		head := "> [!" + kind + "]"
		if body == "" {
			return head, ""
		}
		if len(body) > TextMaxBytes {
			body = truncateInner(body)
			r.wTruncated = true
		}
		return head + "\n" + prefixLines(body, "> ", "> ", ">"), ""
	case "expand", "nestedExpand":
		title := strings.TrimSpace(strings.ReplaceAll(attrs.str("title"), "\n", " "))
		body := r.renderBlocks(content, inTable, depth)
		var parts []string
		if title != "" {
			r.c.scanIssueKeys(title)
			parts = append(parts, "**"+escapeText(title, false)+"**")
		}
		if body != "" {
			parts = append(parts, body)
		}
		sep := "\n\n"
		if inTable {
			sep = "<br>"
		}
		return strings.Join(parts, sep), ""
	case "bulletList":
		marker := pickListMarker(false, avoidListMarker)
		return r.renderList(content, false, 1, marker, inTable, depth), marker
	case "orderedList":
		start := attrs.intDefault("order", 1)
		if start < 1 {
			start = 1
		}
		marker := pickListMarker(true, avoidListMarker)
		return r.renderList(content, true, start, marker, inTable, depth), marker
	case "listItem":
		return r.renderBlocks(content, inTable, depth), ""
	case "taskList":
		marker := pickListMarker(false, avoidListMarker)
		return r.renderTaskList(content, marker, inTable, depth), marker
	case "taskItem":
		return r.renderTaskItem(attrs, content, false, "-", inTable, depth), ""
	case "blockTaskItem":
		return r.renderTaskItem(attrs, content, true, "-", inTable, depth), ""
	case "decisionList":
		marker := pickListMarker(false, avoidListMarker)
		return r.renderDecisionList(content, marker, inTable, depth), marker
	case "decisionItem":
		return r.renderDecisionItem(attrs, content, "-", inTable, depth), ""
	case "codeBlock":
		body := r.extractCodeText(content, depth+1)
		if inTable {
			s := inlineCodeSpanLines(body)
			r.addBytes(len(s))
			return s, ""
		}
		s := fencedCodeBlock(attrs.str("language"), body)
		r.addBytes(len(s))
		return s, ""
	case "rule":
		return "---", ""
	case "table":
		return r.renderTable(content, inTable, depth), ""
	case "tableRow", "tableHeader", "tableCell":
		return r.renderBlocks(content, inTable, depth), ""
	case "mediaSingle":
		return r.renderMediaSingle(content, inTable, depth), ""
	case "mediaGroup":
		var parts []string
		for _, child := range content {
			if r.wTruncated {
				break
			}
			if child.kind != jObject {
				continue
			}
			if child.str("type") != "media" {
				r.c.addUnknown(child.str("type"))
				if s := r.renderUnknownNode(child, inTable, depth+1); s != "" {
					parts = append(parts, s)
				}
				continue
			}
			if s := r.renderMedia(child, false, inTable); s != "" {
				parts = append(parts, s)
			}
		}
		sep := "\n\n"
		if inTable {
			sep = "<br>"
		}
		return strings.Join(parts, sep), ""
	case "media":
		return r.renderMedia(node, false, inTable), ""
	case "caption":
		text := r.renderInlines(content, inTable, depth, false)
		if text == "" {
			return "", ""
		}
		return wrapEmphasis(text, "*", "*"), ""
	case "inlineCard", "blockCard", "embedCard":
		return r.renderCard(typ, attrs, inTable), ""
	case "extension":
		return r.renderExtension(attrs, nil, inTable, depth), ""
	case "bodiedExtension":
		return r.renderExtension(attrs, content, inTable, depth), ""
	case "inlineExtension":
		return r.renderExtension(attrs, nil, inTable, depth), ""
	case "text", "hardBreak", "mention", "emoji", "date", "status", "mediaInline", "placeholder":
		return r.renderInlineNode(node, inTable, depth, !inTable), ""
	case "":
		r.c.addUnknown("(missing)")
		return r.renderUnknownNode(node, inTable, depth), ""
	default:
		r.c.addUnknown(typ)
		return r.renderUnknownNode(node, inTable, depth), ""
	}
}

func (r *adfRenderer) renderUnknownNode(node jsonVal, inTable bool, depth int) string {
	if t := node.str("text"); t != "" {
		r.c.scanIssueKeys(t)
		var s string
		if inTable {
			s = escapeTableText(t)
		} else {
			s = escapeText(t, true)
		}
		r.addBytes(len(s))
		return s
	}
	if content := node.arrVal("content"); len(content) > 0 {
		return r.renderBlocks(content, inTable, depth)
	}
	if t := node.objVal("attrs").str("text"); t != "" {
		r.c.scanIssueKeys(t)
		var s string
		if inTable {
			s = escapeTableText(t)
		} else {
			s = escapeText(t, true)
		}
		r.addBytes(len(s))
		return s
	}
	return ""
}

func (r *adfRenderer) renderList(items []jsonVal, ordered bool, start int, listDelim string, inTable bool, depth int) string {
	if !r.enter(depth) {
		return ""
	}
	var out []string
	num := start
	for _, item := range items {
		if r.wTruncated {
			break
		}
		if item.kind != jObject {
			continue
		}
		var body string
		if itemType := item.str("type"); itemType != "listItem" {
			r.c.addUnknown(itemType)
			body = r.renderUnknownNode(item, inTable, depth+1)
		} else {
			body = r.renderBlocks(item.arrVal("content"), inTable, depth+1)
		}
		if body == "" {
			if ordered {
				num++
			}
			continue
		}
		marker := listDelim + " "
		if ordered {
			marker = strconv.Itoa(num) + listDelim + " "
			num++
		}
		if inTable {
			out = append(out, marker+body)
		} else {
			indent := strings.Repeat(" ", len(marker))
			out = append(out, prefixLines(body, marker, indent, ""))
		}
	}
	sep := "\n"
	if inTable {
		sep = "<br>"
	}
	return strings.Join(out, sep)
}

func (r *adfRenderer) renderTaskList(items []jsonVal, listDelim string, inTable bool, depth int) string {
	if !r.enter(depth) {
		return ""
	}
	var out []string
	for _, item := range items {
		if r.wTruncated {
			break
		}
		if item.kind != jObject {
			continue
		}
		typ := item.str("type")
		var line string
		switch typ {
		case "taskItem":
			line = r.renderTaskItem(item.objVal("attrs"), item.arrVal("content"), false, listDelim, inTable, depth+1)
		case "blockTaskItem":
			line = r.renderTaskItem(item.objVal("attrs"), item.arrVal("content"), true, listDelim, inTable, depth+1)
		case "taskList":
			nested := r.renderTaskList(item.arrVal("content"), "-", inTable, depth+1)
			if nested != "" && !inTable {
				line = prefixLines(nested, "  ", "  ", "")
			} else {
				line = nested
			}
		default:
			r.c.addUnknown(typ)
			if body := r.renderUnknownNode(item, inTable, depth+1); body != "" {
				if inTable {
					line = listDelim + " " + body
				} else {
					line = prefixLines(body, listDelim+" ", "  ", "")
				}
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	sep := "\n"
	if inTable {
		sep = "<br>"
	}
	return strings.Join(out, sep)
}

func (r *adfRenderer) renderTaskItem(attrs jsonVal, content []jsonVal, block bool, listDelim string, inTable bool, depth int) string {
	box := listDelim + " [ ] "
	if strings.EqualFold(attrs.str("state"), "DONE") {
		box = listDelim + " [x] "
	}
	var body string
	if block {
		body = r.renderBlocks(content, inTable, depth)
	} else {
		body = r.renderInlines(content, inTable, depth, !inTable)
	}
	if inTable {
		return box + body
	}
	return prefixLines(body, box, "  ", "")
}

func (r *adfRenderer) renderDecisionList(items []jsonVal, listDelim string, inTable bool, depth int) string {
	if !r.enter(depth) {
		return ""
	}
	var out []string
	for _, item := range items {
		if r.wTruncated {
			break
		}
		if item.kind != jObject {
			continue
		}
		if typ := item.str("type"); typ != "decisionItem" {
			r.c.addUnknown(typ)
			if s := r.renderUnknownNode(item, inTable, depth+1); s != "" {
				out = append(out, listDelim+" "+s)
			}
			continue
		}
		if s := r.renderDecisionItem(item.objVal("attrs"), item.arrVal("content"), listDelim, inTable, depth+1); s != "" {
			out = append(out, s)
		}
	}
	sep := "\n"
	if inTable {
		sep = "<br>"
	}
	return strings.Join(out, sep)
}

func (r *adfRenderer) renderDecisionItem(attrs jsonVal, content []jsonVal, listDelim string, inTable bool, depth int) string {
	state := strings.TrimSpace(attrs.str("state"))
	label := "**Decision:**"
	if state != "" && !strings.EqualFold(state, "DECIDED") {
		label = "**Decision (" + escapeText(strings.ToLower(state), false) + "):**"
	}
	body := r.renderInlines(content, inTable, depth, false)
	if body == "" {
		return listDelim + " " + label
	}
	if inTable {
		return listDelim + " " + label + " " + body
	}
	return prefixLines(label+" "+body, listDelim+" ", "  ", "")
}

func (r *adfRenderer) renderMediaSingle(content []jsonVal, inTable bool, depth int) string {
	var parts []string
	for _, child := range content {
		if r.wTruncated {
			break
		}
		if child.kind != jObject {
			continue
		}
		switch child.str("type") {
		case "media":
			if s := r.renderMedia(child, false, inTable); s != "" {
				parts = append(parts, s)
			}
		case "caption":
			if s := r.renderInlines(child.arrVal("content"), inTable, depth+1, false); s != "" {
				parts = append(parts, wrapEmphasis(s, "*", "*"))
			}
		default:
			r.c.addUnknown(child.str("type"))
			if s := r.renderUnknownNode(child, inTable, depth+1); s != "" {
				parts = append(parts, s)
			}
		}
	}
	sep := "\n"
	if inTable {
		sep = "<br>"
	}
	return strings.Join(parts, sep)
}

func (r *adfRenderer) renderMedia(node jsonVal, inline bool, inTable bool) string {
	r.checkBlockMarks(node.arrVal("marks"))
	attrs := node.objVal("attrs")
	mediaType := strings.ToLower(attrs.str("type"))
	id := strings.TrimSpace(attrs.str("id"))
	collection := strings.TrimSpace(attrs.str("collection"))
	alt := strings.TrimSpace(attrs.str("alt"))
	if alt == "" {
		alt = strings.TrimSpace(attrs.str("__fileName"))
	}
	rawURL := strings.TrimSpace(attrs.str("url"))
	if mediaType == "external" || (mediaType == "link" && rawURL != "") {
		href, ok := safeHref(rawURL)
		if !ok {
			if alt != "" {
				if inTable {
					return escapeTableText(alt)
				}
				return escapeText(alt, false)
			}
			r.c.addUnknown("media:" + mediaType)
			return ""
		}
		r.c.addFile(TextFileRef{
			ID:       id,
			Name:     alt,
			URL:      href,
			External: true,
			Inline:   inline,
		})
		r.c.scanBrowseURL(rawURL)
		if mediaType == "external" {
			label := strings.ReplaceAll(escapeLabel(alt), "\n", " ")
			s := "![" + label + "](" + href + ")"
			r.addBytes(len(s))
			return s
		}
		s, _ := formatLink(escapeLabel(alt), rawURL, "", inTable)
		r.addBytes(len(s))
		return s
	}
	name := alt
	if name == "" {
		name = id
	}
	if name == "" {
		name = "file"
	}
	r.c.addFile(TextFileRef{
		ID:         id,
		Name:       name,
		Collection: collection,
		Inline:     inline,
	})
	placeholder := escapeText(name, false)
	if inTable {
		placeholder = strings.ReplaceAll(placeholder, "\n", " ")
	}
	s := `\[` + placeholder + `\]`
	r.addBytes(len(s))
	return s
}

func (r *adfRenderer) renderCard(cardType string, attrs jsonVal, inTable bool) string {
	rawURL := strings.TrimSpace(attrs.str("url"))
	label := ""
	if data := attrs.objVal("data"); data.kind == jObject {
		if rawURL == "" {
			rawURL = strings.TrimSpace(data.str("url"))
		}
		label = strings.TrimSpace(data.str("name"))
	}
	if rawURL != "" {
		r.c.scanBrowseURL(rawURL)
		if s, ok := formatLink(escapeLabel(label), rawURL, "", inTable); ok {
			if inTable {
				s = strings.ReplaceAll(s, "\n", " ")
			}
			r.addBytes(len(s))
			return s
		}
	}
	if label != "" {
		r.c.scanIssueKeys(label)
		if inTable {
			return escapeTableText(label)
		}
		return escapeText(label, false)
	}
	r.c.addUnknown(cardType)
	return ""
}

func (r *adfRenderer) renderExtension(attrs jsonVal, content []jsonVal, inTable bool, depth int) string {
	if len(content) > 0 {
		if body := r.renderBlocks(content, inTable, depth); body != "" {
			return body
		}
	}
	if t := strings.TrimSpace(attrs.str("text")); t != "" {
		r.c.scanIssueKeys(t)
		var s string
		if inTable {
			s = escapeTableText(t)
		} else {
			s = escapeText(t, false)
		}
		r.addBytes(len(s))
		return s
	}
	if key := strings.TrimSpace(attrs.str("extensionKey")); key != "" {
		r.c.addUnknown("extension:" + key)
	} else {
		r.c.addUnknown("extension")
	}
	return ""
}

func (r *adfRenderer) renderTable(rowNodes []jsonVal, inTable bool, depth int) string {
	if !r.enter(depth) {
		return ""
	}
	if inTable {
		// Nested tables cannot be represented cleanly in GFM; emit rows sequentially.
		var lines []string
		for _, row := range rowNodes {
			if r.wTruncated {
				break
			}
			if row.kind != jObject {
				continue
			}
			if typ := row.str("type"); typ != "tableRow" {
				r.c.addUnknown(typ)
				if s := r.renderUnknownNode(row, true, depth+1); s != "" {
					lines = append(lines, s)
				}
				continue
			}
			var cells []string
			for _, cell := range row.arrVal("content") {
				if r.wTruncated {
					break
				}
				if cell.kind != jObject {
					continue
				}
				var s string
				if ctyp := cell.str("type"); ctyp != "tableHeader" && ctyp != "tableCell" {
					r.c.addUnknown(ctyp)
					s = r.renderUnknownNode(cell, true, depth+1)
				} else {
					s = r.renderBlocks(cell.arrVal("content"), true, depth+1)
				}
				if s != "" {
					cells = append(cells, s)
				}
			}
			if len(cells) > 0 {
				lines = append(lines, strings.Join(cells, ` \| `))
			}
		}
		return strings.Join(lines, "<br>")
	}

	// Leaves add their bytes while a cell is rendered. The table's own size
	// replaces them, so that no cell counts twice against TextMaxBytes.
	beforeTable := r.outBytes
	var rows [][]string
	var spanLeft [maxTableCols]int
	tableCols := 0
	tableBytes := 0
	for _, rowNode := range rowNodes {
		if r.wTruncated {
			break
		}
		if rowNode.kind != jObject {
			continue
		}
		if typ := rowNode.str("type"); typ != "tableRow" {
			r.c.addUnknown(typ)
			if s := r.renderUnknownNode(rowNode, true, depth+1); s != "" {
				s = strings.ReplaceAll(s, "\n", "<br>")
				rows = append(rows, []string{s})
				tableCols = max(tableCols, 1)
				tableBytes += max(len(s)+5, tableCols*3+2)
				r.outBytes = beforeTable
				r.addBytes(tableBytes)
				if r.wTruncated {
					break
				}
			}
			continue
		}
		var row []string
		col := 0
		flushSpans := func() {
			for col < maxTableCols && spanLeft[col] > 0 {
				row = append(row, "")
				spanLeft[col]--
				col++
			}
		}
		for _, cellNode := range rowNode.arrVal("content") {
			if r.wTruncated {
				break
			}
			if cellNode.kind != jObject {
				continue
			}
			flushSpans()
			cellAttrs := cellNode.objVal("attrs")
			colspan := min(maxTableCols, max(1, cellAttrs.intDefault("colspan", 1)))
			rowspan := min(maxTableRowspan, max(1, cellAttrs.intDefault("rowspan", 1)))
			var cellText string
			cellStart := r.outBytes
			if typ := cellNode.str("type"); typ != "tableHeader" && typ != "tableCell" {
				r.c.addUnknown(typ)
				cellText = r.renderUnknownNode(cellNode, true, depth+1)
			} else {
				cellText = r.renderBlocks(cellNode.arrVal("content"), true, depth+1)
			}
			cellText = strings.ReplaceAll(cellText, "\n", "<br>")
			r.outBytes = cellStart + len(cellText) + 3
			if col >= maxTableCols {
				if cellText != "" {
					last := len(row) - 1
					if row[last] != "" {
						row[last] += " " + cellText
					} else {
						row[last] = cellText
					}
				}
				continue
			}
			row = append(row, cellText)
			if rowspan > 1 {
				spanLeft[col] = rowspan - 1
			}
			col++
			for k := 1; k < colspan && col < maxTableCols; k++ {
				row = append(row, "")
				if rowspan > 1 {
					spanLeft[col] = rowspan - 1
				}
				col++
			}
		}
		flushSpans()
		rows = append(rows, row)
		rowBytes := 2
		for _, cell := range row {
			rowBytes += len(cell) + 3
		}
		if len(row) > tableCols {
			tableBytes += (len(row) - tableCols) * 3 * len(rows)
			tableCols = len(row)
		}
		tableBytes += max(rowBytes, tableCols*3+2)
		r.outBytes = beforeTable
		r.addBytes(tableBytes)
		if r.wTruncated {
			break
		}
	}
	table, trunc := formatTable(rows, TextMaxBytes-beforeTable)
	if trunc {
		r.wTruncated = true
	}
	r.outBytes = beforeTable
	r.addBytes(len(table))
	return table
}

type adfMarks struct {
	strong    bool
	em        bool
	strike    bool
	underline bool
	code      bool
	hasLink   bool
	linkHref  string
	linkTitle string
}

func (m adfMarks) equal(other adfMarks) bool {
	return m == other
}

func (r *adfRenderer) parseMarks(nodes []jsonVal) adfMarks {
	var m adfMarks
	for _, mark := range nodes {
		if mark.kind != jObject {
			continue
		}
		typ := mark.str("type")
		switch typ {
		case "strong":
			m.strong = true
		case "em":
			m.em = true
		case "strike":
			m.strike = true
		case "underline":
			m.underline = true
		case "code":
			m.code = true
		case "link":
			attrs := mark.objVal("attrs")
			href := strings.TrimSpace(attrs.str("href"))
			if href != "" {
				r.c.scanBrowseURL(href)
				if _, ok := safeHref(href); ok {
					m.hasLink = true
					m.linkHref = href
					m.linkTitle = attrs.str("title")
				}
			}
		case "subsup", "textColor", "backgroundColor", "alignment", "indentation",
			"border", "breakout", "annotation", "dataConsumer", "fragment", "fontSize":
			// Documented marks without a direct Markdown equivalent.
		case "":
			r.c.addUnknown("mark:(missing)")
		default:
			r.c.addUnknown("mark:" + typ)
		}
	}
	if m.code {
		// A code span takes no emphasis: runs that differ only there are one span.
		m.strong, m.em, m.strike, m.underline = false, false, false, false
	}
	return m
}

func (r *adfRenderer) checkBlockMarks(nodes []jsonVal) {
	if len(nodes) > 0 {
		_ = r.parseMarks(nodes)
	}
}

type adfInlinePiece struct {
	text         string
	isPlain      bool
	isLink       bool
	openEmph     bool
	closeEmph    bool
	coreFirst    rune
	coreLast     rune
	hasCoreRunes bool
}

func (r *adfRenderer) renderInlines(nodes []jsonVal, inTable bool, depth int, lineStart bool) string {
	if !r.enter(depth) {
		return ""
	}
	var out []byte
	var prev adfInlinePiece
	hasPrev := false
	prevPlainStart := 0
	atLineStart := lineStart
	var cachedMarks adfMarks
	hasCached := false

	appendPiece := func(pc adfInlinePiece) {
		if pc.text == "" {
			return
		}
		// Prevent "Look!" + link from becoming "![...](...)".
		if hasPrev && prev.isPlain && pc.isLink && strings.HasSuffix(prev.text, "!") {
			escaped := escapeTrailingBang(string(out[prevPlainStart:]))
			out = append(out[:prevPlainStart], escaped...)
			prev.text = escaped
		}
		// Prevent "foo" + "**(bar)**" from failing CommonMark left-flanking rules.
		if hasPrev && prev.isPlain && pc.openEmph && pc.hasCoreRunes && !isEmphWordRune(pc.coreFirst) {
			if lastRune, size := utf8.DecodeLastRune(out[prevPlainStart:]); size > 0 && isEmphWordRune(lastRune) {
				if !trailingPlainIsURL(string(out[prevPlainStart:])) {
					ent := "&#" + strconv.Itoa(int(lastRune)) + ";"
					cut := len(out) - size
					out = append(out[:cut], ent...)
					prev.text = string(out[prevPlainStart:])
				}
			}
		}
		// The piece before is read only when this one opens a span.
		endsCode := hasPrev && strings.HasPrefix(pc.text, "`") && mdtext.EndsWithCodeSpan(prev.text)
		if sep := separateCodeSpan(endsCode, pc.text); sep != "" {
			out = append(out, sep...)
			r.addBytes(len(sep))
		}
		if pc.isPlain {
			prevPlainStart = len(out)
		}
		out = append(out, pc.text...)
		prev = pc
		hasPrev = true
		atLineStart = strings.HasSuffix(pc.text, "\n")
	}

	i := 0
	for i < len(nodes) {
		if r.wTruncated {
			break
		}
		node := nodes[i]
		if node.kind != jObject {
			i++
			continue
		}
		typ := node.str("type")
		if typ == "text" {
			var marks adfMarks
			if hasCached {
				marks = cachedMarks
				hasCached = false
			} else {
				marks = r.parseMarks(node.arrVal("marks"))
			}
			var combined strings.Builder
			combined.WriteString(node.str("text"))
			j := i + 1
			for j < len(nodes) && nodes[j].kind == jObject && nodes[j].str("type") == "text" {
				nextMarks := r.parseMarks(nodes[j].arrVal("marks"))
				if !nextMarks.equal(marks) {
					cachedMarks = nextMarks
					hasCached = true
					break
				}
				combined.WriteString(nodes[j].str("text"))
				j++
			}
			i = j
			raw := strings.ReplaceAll(strings.ReplaceAll(combined.String(), "\r\n", "\n"), "\r", "\n")
			encodeFirst := hasPrev && prev.closeEmph && prev.hasCoreRunes && !isEmphWordRune(prev.coreLast) &&
				!marks.code && !marks.hasLink && !marks.underline && !marks.strong && !marks.em && !marks.strike
			pc := r.formatTextRun(raw, marks, inTable, atLineStart && !marks.code && !marks.hasLink, encodeFirst)
			appendPiece(pc)
			continue
		}
		piece := r.renderInlineNode(node, inTable, depth+1, atLineStart)
		isLink := (typ == "inlineCard" || typ == "blockCard" || typ == "embedCard") && strings.HasPrefix(piece, "[")
		appendPiece(adfInlinePiece{text: piece, isLink: isLink})
		i++
	}
	return string(out)
}

func trailingPlainIsURL(s string) bool {
	if s == "" {
		return false
	}
	start := strings.LastIndexAny(s, " \t\n") + 1
	tok := s[start:]
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if c == 'h' || c == 'H' || c == 'w' || c == 'W' || c == 'm' || c == 'M' {
			if u, _, ok := bareURLAt(tok, i); ok && i+len(u) == len(tok) {
				return true
			}
		}
	}
	return false
}

func (r *adfRenderer) formatTextRun(raw string, m adfMarks, inTable bool, lineStart bool, encodeFirstAfterEmph bool) adfInlinePiece {
	if raw == "" {
		return adfInlinePiece{}
	}
	if !m.code {
		r.c.scanIssueKeys(raw)
	}
	var out string
	pc := adfInlinePiece{}
	if m.code {
		out = inlineCodeSpan(raw, inTable)
	} else {
		prefix := ""
		rest := raw
		if encodeFirstAfterEmph {
			if firstRune, size := utf8.DecodeRuneInString(raw); size > 0 && isEmphWordRune(firstRune) {
				if u, _, ok := bareURLAt(raw, 0); ok {
					if linked, okLink := formatLink(escapeLabel(u), u, "", inTable); okLink {
						prefix = linked
						rest = raw[len(u):]
						lineStart = false
					}
				} else {
					prefix = "&#" + strconv.Itoa(int(firstRune)) + ";"
					rest = raw[size:]
					lineStart = false
				}
			}
		}
		if inTable {
			out = prefix + escapeTableText(rest)
		} else {
			out = prefix + escapeText(rest, lineStart)
		}
		hasEmph := m.strong || m.em || m.strike
		trimmed := strings.TrimSpace(out)
		if hasEmph && trimmed != "" {
			firstRune, _ := utf8.DecodeRuneInString(trimmed)
			lastRune, _ := utf8.DecodeLastRuneInString(trimmed)
			pc.coreFirst = firstRune
			pc.coreLast = lastRune
			pc.hasCoreRunes = true
			leadTrimmed := len(out) - len(strings.TrimLeftFunc(out, unicode.IsSpace))
			trailTrimmed := len(out) - len(strings.TrimRightFunc(out, unicode.IsSpace))
			if !m.underline && !m.hasLink {
				pc.openEmph = leadTrimmed == 0
				pc.closeEmph = trailTrimmed == 0
			}
		}
		if m.strong {
			out = wrapEmphasis(out, "**", "**")
		}
		if m.em {
			out = wrapEmphasis(out, "*", "*")
		}
		if m.strike {
			out = wrapEmphasis(out, "~~", "~~")
		}
		if m.underline {
			out = wrapEmphasis(out, "<u>", "</u>")
		}
		if !hasEmph && !m.underline && !m.hasLink {
			pc.isPlain = true
		}
	}
	if m.hasLink {
		if linked, ok := formatLink(out, m.linkHref, m.linkTitle, inTable); ok {
			out = linked
			pc.isLink = true
		}
	}
	pc.text = out
	r.addBytes(len(out))
	return pc
}

func (r *adfRenderer) renderInlineNode(node jsonVal, inTable bool, depth int, lineStart bool) string {
	if !r.enter(depth) {
		return ""
	}
	typ := node.str("type")
	attrs := node.objVal("attrs")
	switch typ {
	case "text":
		marks := r.parseMarks(node.arrVal("marks"))
		raw := strings.ReplaceAll(strings.ReplaceAll(node.str("text"), "\r\n", "\n"), "\r", "\n")
		return r.formatTextRun(raw, marks, inTable, lineStart && !marks.code && !marks.hasLink, false).text
	case "hardBreak":
		if inTable {
			return "<br>"
		}
		return "  \n"
	case "mention":
		id := strings.TrimSpace(attrs.str("id"))
		name := strings.TrimPrefix(strings.TrimSpace(attrs.str("text")), "@")
		r.c.addPerson(TextPersonRef{ID: id, Name: name})
		display := name
		if display == "" {
			display = id
		}
		if display == "" {
			return ""
		}
		s := "@" + escapeText(display, false)
		if inTable {
			s = strings.ReplaceAll(s, "\n", " ")
		}
		r.addBytes(len(s))
		return s
	case "emoji":
		text := attrs.str("text")
		if text == "" {
			text = attrs.str("shortName")
		}
		s := escapeText(text, lineStart)
		if inTable {
			s = strings.ReplaceAll(s, "\n", " ")
		}
		r.addBytes(len(s))
		return s
	case "date":
		rawTS := strings.TrimSpace(attrs.str("timestamp"))
		s := formatADFDate(rawTS)
		s = escapeText(s, lineStart)
		r.addBytes(len(s))
		return s
	case "status":
		label := strings.TrimSpace(attrs.str("text"))
		if label == "" {
			return ""
		}
		r.c.scanIssueKeys(label)
		s := `\[` + escapeText(label, false) + `\]`
		if inTable {
			s = strings.ReplaceAll(s, "\n", " ")
		}
		r.addBytes(len(s))
		return s
	case "mediaInline":
		return r.renderMedia(node, true, inTable)
	case "inlineCard", "blockCard", "embedCard":
		return r.renderCard(typ, attrs, inTable)
	case "placeholder":
		text := attrs.str("text")
		r.c.scanIssueKeys(text)
		var s string
		if inTable {
			s = escapeTableText(text)
		} else {
			s = escapeText(text, lineStart)
		}
		r.addBytes(len(s))
		return s
	case "inlineExtension", "extension":
		return r.renderExtension(attrs, nil, inTable, depth)
	case "bodiedExtension":
		return r.renderExtension(attrs, node.arrVal("content"), inTable, depth)
	default:
		return r.renderBlockNode(node, inTable, depth, "")
	}
}

func formatADFDate(ts string) string {
	if ts == "" {
		return ""
	}
	ms, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return ts
	}
	// Guard against absurd timestamps overflowing Go time formatting.
	const maxReasonableMs = 253_402_300_799_999 // 9999-12-31T23:59:59.999Z
	const minReasonableMs = -62_135_596_800_000 // 0001-01-01T00:00:00.000Z
	if ms < minReasonableMs || ms > maxReasonableMs {
		return ts
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02")
}

func (r *adfRenderer) extractCodeText(nodes []jsonVal, depth int) string {
	var b strings.Builder
	r.writeCodeText(&b, nodes, depth)
	return b.String()
}

func (r *adfRenderer) writeCodeText(b *strings.Builder, nodes []jsonVal, depth int) {
	if depth >= TextMaxDepth {
		r.c.markDepthExceeded()
		return
	}
	for _, n := range nodes {
		if r.wTruncated || b.Len() >= TextMaxBytes {
			r.wTruncated = true
			return
		}
		if n.kind != jObject {
			continue
		}
		typ := n.str("type")
		switch typ {
		case "text":
			b.WriteString(n.str("text"))
		case "hardBreak":
			b.WriteByte('\n')
		default:
			r.c.addUnknown(typ)
			if t := n.str("text"); t != "" {
				b.WriteString(t)
			} else if sub := n.arrVal("content"); len(sub) > 0 {
				r.writeCodeText(b, sub, depth+1)
			} else if t := n.objVal("attrs").str("text"); t != "" {
				b.WriteString(t)
			}
		}
	}
}

// --- Bounded iterative JSON parser ---

type jsonKind uint8

const (
	jNull jsonKind = iota
	jBool
	jNumber
	jString
	jArray
	jObject
)

type jsonVal struct {
	kind jsonKind
	b    bool
	s    string
	arr  []jsonVal
	obj  []jsonField
}

type jsonField struct {
	key string
	val jsonVal
}

func (v jsonVal) get(key string) (jsonVal, bool) {
	if v.kind != jObject {
		return jsonVal{}, false
	}
	for i := range v.obj {
		if v.obj[i].key == key {
			return v.obj[i].val, true
		}
	}
	return jsonVal{}, false
}

func (v jsonVal) str(key string) string {
	fv, ok := v.get(key)
	if !ok {
		return ""
	}
	if fv.kind == jString || fv.kind == jNumber {
		return fv.s
	}
	return ""
}

func (v jsonVal) objVal(key string) jsonVal {
	fv, ok := v.get(key)
	if !ok || fv.kind != jObject {
		return jsonVal{}
	}
	return fv
}

func (v jsonVal) arrVal(key string) []jsonVal {
	fv, ok := v.get(key)
	if !ok || fv.kind != jArray {
		return nil
	}
	return fv.arr
}

func (v jsonVal) intDefault(key string, def int) int {
	fv, ok := v.get(key)
	if !ok || fv.kind != jNumber {
		return def
	}
	n, err := strconv.Atoi(fv.s)
	if err != nil {
		f, ferr := strconv.ParseFloat(fv.s, 64)
		if ferr != nil || f < -1e9 || f > 1e9 {
			return def
		}
		return int(f)
	}
	return n
}

type jsonFrame struct {
	isObject  bool
	val       jsonVal
	expectKey bool
	needComma bool
	hasKey    bool
	key       string
}

// parseJSONBounded parses JSON iteratively with a strict nesting depth cap.
// When truncatedInput is true, an EOF inside a string or container returns the
// valid prefix accumulated so far instead of failing with a syntax error.
func parseJSONBounded(data []byte, truncatedInput bool) (root jsonVal, syntaxErr, depthExceeded, hitEOF bool) {
	p := jsonParser{data: data, truncatedInput: truncatedInput}
	p.skipWS()
	if p.pos >= len(p.data) {
		if truncatedInput {
			return jsonVal{kind: jNull}, false, false, true
		}
		return jsonVal{}, true, false, true
	}

	var stack []jsonFrame
	attach := func(v jsonVal) bool {
		if len(stack) == 0 {
			root = v
			return true
		}
		top := &stack[len(stack)-1]
		if top.isObject {
			top.val.obj = append(top.val.obj, jsonField{key: top.key, val: v})
			top.hasKey = false
			top.key = ""
			top.needComma = true
			top.expectKey = false
		} else {
			top.val.arr = append(top.val.arr, v)
			top.needComma = true
		}
		return true
	}

	for {
		p.skipWS()
		if p.pos >= len(p.data) {
			if truncatedInput {
				hitEOF = true
				for len(stack) > 0 {
					v := stack[len(stack)-1].val
					stack = stack[:len(stack)-1]
					attach(v)
				}
				return root, false, depthExceeded, true
			}
			return jsonVal{}, true, depthExceeded, true
		}

		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			c := p.data[p.pos]
			if top.isObject {
				if c == '}' && !top.hasKey && (!top.needComma || len(top.val.obj) > 0) {
					if top.needComma || len(top.val.obj) == 0 {
						p.pos++
						v := top.val
						stack = stack[:len(stack)-1]
						attach(v)
						if len(stack) == 0 {
							break
						}
						continue
					}
					return jsonVal{}, true, depthExceeded, false
				}
				if top.needComma {
					if c != ',' {
						return jsonVal{}, true, depthExceeded, false
					}
					p.pos++
					top.needComma = false
					top.expectKey = true
					p.skipWS()
					if p.pos >= len(p.data) {
						if truncatedInput {
							continue
						}
						return jsonVal{}, true, depthExceeded, true
					}
				}
				if top.expectKey {
					if p.data[p.pos] != '"' {
						return jsonVal{}, true, depthExceeded, false
					}
					key, ok, eof := p.readString()
					if !ok {
						if truncatedInput && eof {
							continue
						}
						return jsonVal{}, true, depthExceeded, eof
					}
					p.skipWS()
					if p.pos >= len(p.data) {
						if truncatedInput {
							continue
						}
						return jsonVal{}, true, depthExceeded, true
					}
					if p.data[p.pos] != ':' {
						return jsonVal{}, true, depthExceeded, false
					}
					p.pos++
					top.key = key
					top.hasKey = true
					top.expectKey = false
					continue
				}
			} else {
				if c == ']' {
					if top.needComma || len(top.val.arr) == 0 {
						p.pos++
						v := top.val
						stack = stack[:len(stack)-1]
						attach(v)
						if len(stack) == 0 {
							break
						}
						continue
					}
					return jsonVal{}, true, depthExceeded, false
				}
				if top.needComma {
					if c != ',' {
						return jsonVal{}, true, depthExceeded, false
					}
					p.pos++
					top.needComma = false
					p.skipWS()
					if p.pos >= len(p.data) {
						if truncatedInput {
							continue
						}
						return jsonVal{}, true, depthExceeded, true
					}
				}
			}
		}

		c := p.data[p.pos]
		switch c {
		case '{':
			p.pos++
			if len(stack) >= maxJSONDepth {
				depthExceeded = true
				ok, eof := p.skipContainer('{', '}')
				if !ok && !(truncatedInput && eof) {
					return jsonVal{}, true, depthExceeded, eof
				}
				attach(jsonVal{kind: jNull})
				if len(stack) == 0 {
					goto done
				}
				continue
			}
			stack = append(stack, jsonFrame{isObject: true, val: jsonVal{kind: jObject}, expectKey: true})
		case '[':
			p.pos++
			if len(stack) >= maxJSONDepth {
				depthExceeded = true
				ok, eof := p.skipContainer('[', ']')
				if !ok && !(truncatedInput && eof) {
					return jsonVal{}, true, depthExceeded, eof
				}
				attach(jsonVal{kind: jNull})
				if len(stack) == 0 {
					goto done
				}
				continue
			}
			stack = append(stack, jsonFrame{val: jsonVal{kind: jArray}})
		case '"':
			s, ok, eof := p.readString()
			if !ok {
				if truncatedInput && eof {
					attach(jsonVal{kind: jString, s: s})
					hitEOF = true
					for len(stack) > 0 {
						v := stack[len(stack)-1].val
						stack = stack[:len(stack)-1]
						attach(v)
					}
					return root, false, depthExceeded, true
				}
				return jsonVal{}, true, depthExceeded, eof
			}
			attach(jsonVal{kind: jString, s: s})
			if len(stack) == 0 {
				goto done
			}
		case 't':
			ok, eof := p.readLiteral("true")
			if !ok {
				if truncatedInput && eof {
					p.pos = len(p.data)
					continue
				}
				return jsonVal{}, true, depthExceeded, eof
			}
			attach(jsonVal{kind: jBool, b: true})
			if len(stack) == 0 {
				goto done
			}
		case 'f':
			ok, eof := p.readLiteral("false")
			if !ok {
				if truncatedInput && eof {
					p.pos = len(p.data)
					continue
				}
				return jsonVal{}, true, depthExceeded, eof
			}
			attach(jsonVal{kind: jBool, b: false})
			if len(stack) == 0 {
				goto done
			}
		case 'n':
			ok, eof := p.readLiteral("null")
			if !ok {
				if truncatedInput && eof {
					p.pos = len(p.data)
					continue
				}
				return jsonVal{}, true, depthExceeded, eof
			}
			attach(jsonVal{kind: jNull})
			if len(stack) == 0 {
				goto done
			}
		default:
			if c == '-' || (c >= '0' && c <= '9') {
				s, ok := p.readNumber()
				if !ok {
					if truncatedInput && p.pos >= len(p.data) {
						continue
					}
					return jsonVal{}, true, depthExceeded, false
				}
				attach(jsonVal{kind: jNumber, s: s})
				if len(stack) == 0 {
					goto done
				}
				continue
			}
			return jsonVal{}, true, depthExceeded, false
		}
	}

done:
	p.skipWS()
	if p.pos < len(p.data) {
		return jsonVal{}, true, depthExceeded, false
	}
	return root, false, depthExceeded, hitEOF
}

type jsonParser struct {
	data           []byte
	pos            int
	truncatedInput bool
}

func (p *jsonParser) skipWS() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *jsonParser) readLiteral(lit string) (ok, eof bool) {
	rem := len(p.data) - p.pos
	if rem < len(lit) {
		if strings.HasPrefix(lit, string(p.data[p.pos:])) {
			return false, true
		}
		return false, false
	}
	if string(p.data[p.pos:p.pos+len(lit)]) != lit {
		return false, false
	}
	p.pos += len(lit)
	return true, false
}

func (p *jsonParser) readNumber() (string, bool) {
	start := p.pos
	if p.pos < len(p.data) && p.data[p.pos] == '-' {
		p.pos++
	}
	if p.pos >= len(p.data) {
		return "", false
	}
	if p.data[p.pos] == '0' {
		p.pos++
	} else if p.data[p.pos] >= '1' && p.data[p.pos] <= '9' {
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	} else {
		return "", false
	}
	if p.pos < len(p.data) && p.data[p.pos] == '.' {
		p.pos++
		if p.pos >= len(p.data) || p.data[p.pos] < '0' || p.data[p.pos] > '9' {
			return "", false
		}
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	if p.pos < len(p.data) && (p.data[p.pos] == 'e' || p.data[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.data) && (p.data[p.pos] == '+' || p.data[p.pos] == '-') {
			p.pos++
		}
		if p.pos >= len(p.data) || p.data[p.pos] < '0' || p.data[p.pos] > '9' {
			return "", false
		}
		for p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			p.pos++
		}
	}
	return string(p.data[start:p.pos]), true
}

func (p *jsonParser) readString() (string, bool, bool) {
	if p.pos >= len(p.data) || p.data[p.pos] != '"' {
		return "", false, p.pos >= len(p.data)
	}
	p.pos++
	start := p.pos
	var b strings.Builder
	wrote := false
	flush := func(end int) {
		if end > start {
			if !wrote {
				b.Grow(end - start + 8)
				wrote = true
			}
			b.Write(p.data[start:end])
		}
	}
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		if c == '"' {
			if !wrote {
				s := sanitizeUTF8(string(p.data[start:p.pos]))
				p.pos++
				return s, true, false
			}
			flush(p.pos)
			p.pos++
			return sanitizeUTF8(b.String()), true, false
		}
		if c < 0x20 {
			return "", false, false
		}
		if c == '\\' {
			flush(p.pos)
			p.pos++
			if p.pos >= len(p.data) {
				if p.truncatedInput {
					return sanitizeUTF8(b.String()), false, true
				}
				return "", false, true
			}
			esc := p.data[p.pos]
			p.pos++
			wrote = true
			switch esc {
			case '"', '\\', '/':
				b.WriteByte(esc)
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				r, ok, eof := p.readHex4()
				if !ok {
					if p.truncatedInput && eof {
						return sanitizeUTF8(b.String()), false, true
					}
					return "", false, eof
				}
				if utf16.IsSurrogate(r) {
					if r >= 0xD800 && r <= 0xDBFF && p.pos+6 <= len(p.data) && p.data[p.pos] == '\\' && p.data[p.pos+1] == 'u' {
						saved := p.pos
						p.pos += 2
						r2, ok2, _ := p.readHex4()
						if ok2 && r2 >= 0xDC00 && r2 <= 0xDFFF {
							b.WriteRune(utf16.DecodeRune(r, r2))
						} else {
							p.pos = saved
							b.WriteRune(utf8.RuneError)
						}
					} else {
						b.WriteRune(utf8.RuneError)
					}
				} else {
					b.WriteRune(r)
				}
			default:
				return "", false, false
			}
			start = p.pos
			continue
		}
		if c >= 0x80 {
			r, size := utf8.DecodeRune(p.data[p.pos:])
			if r == utf8.RuneError && size == 1 {
				flush(p.pos)
				wrote = true
				b.WriteRune(utf8.RuneError)
				p.pos++
				start = p.pos
				continue
			}
			p.pos += size
			continue
		}
		p.pos++
	}
	if p.truncatedInput {
		if !wrote {
			s := string(p.data[start:p.pos])
			cut := truncateUTF8Len(s, len(s))
			return sanitizeUTF8(s[:cut]), false, true
		}
		flush(p.pos)
		s := b.String()
		return sanitizeUTF8(s[:truncateUTF8Len(s, len(s))]), false, true
	}
	return "", false, true
}

func (p *jsonParser) readHex4() (rune, bool, bool) {
	if p.pos+4 > len(p.data) {
		return 0, false, true
	}
	var val rune
	for i := range 4 {
		c := p.data[p.pos+i]
		val <<= 4
		switch {
		case c >= '0' && c <= '9':
			val |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			val |= rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			val |= rune(c-'A') + 10
		default:
			return 0, false, false
		}
	}
	p.pos += 4
	return val, true, false
}

// skipContainer skips past a deeply nested object or array in O(n) with O(1) memory.
func (p *jsonParser) skipContainer(open, close byte) (ok, eof bool) {
	depth := 1
	inStr := false
	esc := false
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		p.pos++
		if inStr {
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return true, false
			}
		}
	}
	return false, true
}

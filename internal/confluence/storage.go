package confluence

import (
	"encoding/xml"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/mdtext"
)

// Storage conversion safety bounds. Size and nesting limits reuse MaxTextBytes
// and MaxTreeDepth from types.go.
const (
	MaxStorageElements = 50_000

	maxRefsPerKind  = 2_000
	maxUnknownKinds = 200
	maxTableRowspan = 128
	maxTableCells   = 10_000
)

// StorageResult is the Markdown converted from a Confluence storage-format
// XHTML body (Cloud or self-hosted), together with open references and items
// that could not be converted cleanly.
type StorageResult struct {
	Markdown         string
	Unknown          map[string]int
	Pages            []PageRef
	Files            []FileRef
	People           []PersonRef
	IssueKeys        []string
	Truncated        bool
	DepthExceeded    bool
	ElementsExceeded bool
}

// PageRef identifies a Confluence page, blog post, content entity, space,
// shortcut, or anchor referenced by a storage-format body. Nothing is guessed.
type PageRef struct {
	Kind       string // "page", "blog-post", "content-entity", "space", "shortcut", "anchor"
	ID         string
	SpaceKey   string
	Title      string
	PostingDay string
	Anchor     string
	Key        string
	Parameter  string
	URL        string // Confluence-relative path when present on an <a> tag
	Label      string
}

// FileRef identifies an attachment or external image referenced by a
// storage-format body.
type FileRef struct {
	ID           string
	Name         string
	Label        string
	URL          string // safe http:// or https:// URL for external images
	PageID       string
	PageSpaceKey string
	PageTitle    string
	External     bool
	Image        bool
}

// PersonRef identifies a Confluence user mentioned in a storage-format body.
type PersonRef struct {
	AccountID string // Cloud ri:account-id
	UserKey   string // Server / Data Center ri:userkey
	Username  string // Server / Data Center ri:username
	Name      string // Display name from link body when present
}

var (
	storageIssueKeyRe  = regexp.MustCompile(`[A-Z][A-Z0-9_]+-[1-9][0-9]*`)
	storageBrowseURLRe = regexp.MustCompile(`(?i:/browse/)([A-Z][A-Z0-9_]+-[1-9][0-9]*)(?:$|[/?#])`)
	storageBareURLRe   = regexp.MustCompile(`(?i)\b(?:[a-z][a-z0-9+.-]*://|www\.|mailto:)(?:[^\s<>\[\]()]|\([^\s<>\[\]()]*\))*`)
)

// ConvertStorage converts a Confluence storage-format XHTML body (from Cloud
// or self-hosted Confluence) into Kura Markdown. It performs no network or
// database I/O, expands no external or DTD entities, never panics, always
// returns valid UTF-8, and enforces MaxTextBytes, MaxTreeDepth, and
// MaxStorageElements. Broken input is kept readable where possible and counted
// in Unknown rather than returning an error.
func ConvertStorage(storage string) StorageResult {
	var c storageCollector
	if strings.TrimSpace(storage) == "" {
		return StorageResult{}
	}
	input := mdtext.SanitizeUTF8(storage)
	input = strings.ReplaceAll(input, "\r\n", "\n")
	input = strings.ReplaceAll(input, "\r", "\n")
	if len(input) > MaxTextBytes {
		input, _ = mdtext.TruncateUTF8(input, MaxTextBytes)
		c.truncated = true
	}

	root := parseStorageXML(input, &c)
	r := storageRenderer{c: &c}
	out := r.renderBlocks(root.children, renderCtx{})
	if r.wTruncated {
		c.truncated = true
	}
	return finalizeStorageResult(out, &c)
}

func finalizeStorageResult(md string, c *storageCollector) StorageResult {
	md = mdtext.SanitizeUTF8(md)
	md = strings.Trim(md, "\n")
	if len(md) > MaxTextBytes {
		md, _ = mdtext.TruncateUTF8(md, MaxTextBytes)
		c.truncated = true
	}
	return StorageResult{
		Markdown:         md,
		Unknown:          c.unknown,
		Pages:            c.pages,
		Files:            c.files,
		People:           c.people,
		IssueKeys:        c.issueKeys,
		Truncated:        c.truncated,
		DepthExceeded:    c.depthExceeded,
		ElementsExceeded: c.elementsExceeded,
	}
}

// --- Collector ---

type storageCollector struct {
	unknown          map[string]int
	pages            []PageRef
	pageSeen         map[string]bool
	files            []FileRef
	fileSeen         map[string]bool
	people           []PersonRef
	personSeen       map[string]bool
	issueKeys        []string
	issueKeySeen     map[string]bool
	truncated        bool
	depthExceeded    bool
	elementsExceeded bool
}

func (c *storageCollector) addUnknown(name string) {
	if name == "" {
		name = "unknown"
	}
	if c.unknown == nil {
		c.unknown = map[string]int{}
	}
	if _, ok := c.unknown[name]; !ok && len(c.unknown) >= maxUnknownKinds {
		c.unknown["other"]++
		return
	}
	c.unknown[name]++
}

func (c *storageCollector) markDepthExceeded() {
	if !c.depthExceeded {
		c.depthExceeded = true
		c.addUnknown("max_depth")
	}
}

func (c *storageCollector) markElementsExceeded() {
	if !c.elementsExceeded {
		c.elementsExceeded = true
		c.truncated = true
		c.addUnknown("max_elements")
	}
}

func (c *storageCollector) addPage(p PageRef) {
	p.Kind = strings.TrimSpace(p.Kind)
	p.ID = strings.TrimSpace(p.ID)
	p.SpaceKey = strings.TrimSpace(p.SpaceKey)
	p.Title = strings.TrimSpace(p.Title)
	p.PostingDay = strings.TrimSpace(p.PostingDay)
	p.Anchor = strings.TrimSpace(p.Anchor)
	p.Key = strings.TrimSpace(p.Key)
	p.Parameter = strings.TrimSpace(p.Parameter)
	p.URL = strings.TrimSpace(p.URL)
	p.Label = strings.TrimSpace(p.Label)
	if p.Kind == "" {
		return
	}
	if p.ID == "" && p.SpaceKey == "" && p.Title == "" && p.Anchor == "" && p.Key == "" && p.URL == "" {
		return
	}
	key := p.Kind + "\x00" + p.ID + "\x00" + p.SpaceKey + "\x00" + p.Title + "\x00" +
		p.PostingDay + "\x00" + p.Anchor + "\x00" + p.Key + "\x00" + p.Parameter + "\x00" + p.URL
	if c.pageSeen == nil {
		c.pageSeen = map[string]bool{}
	}
	if c.pageSeen[key] {
		return
	}
	if len(c.pages) >= maxRefsPerKind {
		c.truncated = true
		return
	}
	c.pageSeen[key] = true
	c.pages = append(c.pages, p)
}

func (c *storageCollector) addFile(f FileRef) {
	f.ID = strings.TrimSpace(f.ID)
	f.Name = strings.TrimSpace(f.Name)
	f.Label = strings.TrimSpace(f.Label)
	f.URL = strings.TrimSpace(f.URL)
	f.PageID = strings.TrimSpace(f.PageID)
	f.PageSpaceKey = strings.TrimSpace(f.PageSpaceKey)
	f.PageTitle = strings.TrimSpace(f.PageTitle)
	if f.ID == "" && f.Name == "" && f.URL == "" {
		return
	}
	key := f.ID + "\x00" + f.Name + "\x00" + f.URL + "\x00" +
		f.PageID + "\x00" + f.PageSpaceKey + "\x00" + f.PageTitle
	if c.fileSeen == nil {
		c.fileSeen = map[string]bool{}
	}
	if c.fileSeen[key] {
		return
	}
	if len(c.files) >= maxRefsPerKind {
		c.truncated = true
		return
	}
	c.fileSeen[key] = true
	c.files = append(c.files, f)
}

func (c *storageCollector) addPerson(p PersonRef) {
	p.AccountID = strings.TrimSpace(p.AccountID)
	p.UserKey = strings.TrimSpace(p.UserKey)
	p.Username = strings.TrimSpace(p.Username)
	p.Name = strings.TrimPrefix(strings.TrimSpace(p.Name), "@")
	if p.AccountID == "" && p.UserKey == "" && p.Username == "" && p.Name == "" {
		return
	}
	key := p.AccountID + "\x00" + p.UserKey + "\x00" + p.Username
	if key == "\x00\x00" {
		key = "name:" + p.Name
	}
	if c.personSeen == nil {
		c.personSeen = map[string]bool{}
	}
	if c.personSeen[key] {
		return
	}
	if len(c.people) >= maxRefsPerKind {
		c.truncated = true
		return
	}
	c.personSeen[key] = true
	c.people = append(c.people, p)
}

func (c *storageCollector) addIssueKey(key string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	if c.issueKeySeen == nil {
		c.issueKeySeen = map[string]bool{}
	}
	if c.issueKeySeen[key] {
		return
	}
	if len(c.issueKeys) >= maxRefsPerKind {
		c.truncated = true
		return
	}
	c.issueKeySeen[key] = true
	c.issueKeys = append(c.issueKeys, key)
}

func (c *storageCollector) scanBrowseURL(rawURL string) {
	if !strings.Contains(rawURL, "/browse/") && !strings.Contains(strings.ToLower(rawURL), "/browse/") {
		return
	}
	for _, m := range storageBrowseURLRe.FindAllStringSubmatch(rawURL, -1) {
		c.addIssueKey(m[1])
		if len(c.issueKeys) >= maxRefsPerKind {
			return
		}
	}
}

func (c *storageCollector) scanIssueKeys(text string) {
	if strings.IndexByte(text, '-') < 0 && strings.IndexByte(text, '/') < 0 {
		return
	}
	if strings.IndexByte(text, '-') < 0 && !strings.Contains(strings.ToLower(text), "/browse/") {
		return
	}
	pos := 0
	for _, u := range storageBareURLRe.FindAllStringIndex(text, -1) {
		if u[0] > pos {
			c.scanPlainIssueKeys(text[pos:u[0]])
		}
		c.scanBrowseURL(text[u[0]:u[1]])
		pos = u[1]
		if len(c.issueKeys) >= maxRefsPerKind {
			return
		}
	}
	if pos < len(text) {
		c.scanPlainIssueKeys(text[pos:])
	}
}

func (c *storageCollector) scanPlainIssueKeys(text string) {
	for _, loc := range storageIssueKeyRe.FindAllStringIndex(text, -1) {
		if storageIssueKeyBoundary(text, loc[0], loc[1]) {
			c.addIssueKey(text[loc[0]:loc[1]])
			if len(c.issueKeys) >= maxRefsPerKind {
				return
			}
		}
	}
}

func storageIssueKeyBoundary(s string, start, end int) bool {
	if start > 0 {
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		if isStorageWordRune(before) || strings.ContainsRune("-/\\", before) {
			return false
		}
	}
	if end >= len(s) {
		return true
	}
	after, size := utf8.DecodeRuneInString(s[end:])
	if isStorageWordRune(after) {
		return false
	}
	if after == '-' || after == '/' {
		if end+size >= len(s) {
			return true
		}
		next, _ := utf8.DecodeRuneInString(s[end+size:])
		return !isStorageWordRune(next)
	}
	return true
}

func isStorageWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// --- Bounded XML tree builder ---

type xmlNode struct {
	name     string // lowercased tag name including prefix ("ac:structured-macro", "p", ...)
	text     string // non-empty only when name == ""
	attrs    map[string]string
	children []*xmlNode
}

func (n *xmlNode) attr(key string) string {
	if n == nil || n.attrs == nil {
		return ""
	}
	return n.attrs[key]
}

func (n *xmlNode) firstChild(name string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, ch := range n.children {
		if ch.name == name {
			return ch
		}
	}
	return nil
}

func qualifiedLower(n xml.Name) string {
	local := strings.ToLower(n.Local)
	if n.Space == "" {
		return local
	}
	return strings.ToLower(n.Space) + ":" + local
}

func isVoidElement(name string) bool {
	switch name {
	case "br", "hr", "img", "col", "input", "meta", "link",
		"area", "base", "embed", "param", "source", "track", "wbr":
		return true
	}
	return false
}

func isDroppedElement(name string) bool {
	switch name {
	case "script", "style", "noscript", "iframe", "object", "embed",
		"applet", "svg", "math", "template", "head", "meta", "link":
		return true
	}
	return false
}

func isParagraphBreaker(name string) bool {
	switch name {
	case "p", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "dl",
		"table", "blockquote", "pre", "hr", "div", "section", "article",
		"main", "header", "footer", "aside", "figure", "ac:layout",
		"ac:layout-section", "ac:task-list":
		return true
	}
	return false
}

func isScopeBoundary(name string) bool {
	switch name {
	case "td", "th", "li", "blockquote", "table", "ul", "ol", "dl",
		"ac:rich-text-body", "ac:task-body", "ac:adf-content", "ac:adf-fallback",
		"ac:layout-cell", "ac:image", "ac:caption", "ac:link", "ac:link-body",
		"ac:rich-text-link-body", "ac:placeholder", "ac:parameter":
		return true
	}
	return false
}

// parseStorageXML tokenizes Confluence storage-format XHTML iteratively using
// encoding/xml.Decoder.RawToken with Strict=false and Entity=xml.HTMLEntity.
// Declarations (DOCTYPE, ENTITY), processing instructions, and comments are
// discarded so no external or DTD entities are ever expanded.
func parseStorageXML(input string, c *storageCollector) *xmlNode {
	root := &xmlNode{name: "#root"}
	stack := []*xmlNode{root}
	openCount := map[string]int{}
	elements := 0
	tokens := 0
	maxTokens := MaxStorageElements*4 + 1_000
	droppedDepth := 0

	d := xml.NewDecoder(strings.NewReader(input))
	d.Strict = false
	d.AutoClose = nil
	d.Entity = xml.HTMLEntity

	pop := func() {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		openCount[top.name]--
		if openCount[top.name] == 0 {
			delete(openCount, top.name)
		}
		if droppedDepth > 0 {
			droppedDepth--
		}
	}

	autoCloseFor := func(name string) {
		switch {
		case isParagraphBreaker(name):
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == "p" {
					for len(stack) > i {
						pop()
					}
					return
				}
				if isScopeBoundary(stack[i].name) {
					return
				}
			}
		case name == "li":
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == "li" {
					for len(stack) > i {
						pop()
					}
					return
				}
				if stack[i].name == "ul" || stack[i].name == "ol" || isScopeBoundary(stack[i].name) {
					return
				}
			}
		case name == "td" || name == "th":
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == "td" || stack[i].name == "th" {
					for len(stack) > i {
						pop()
					}
					return
				}
				if stack[i].name == "tr" || stack[i].name == "table" || isScopeBoundary(stack[i].name) {
					return
				}
			}
		case name == "tr":
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == "tr" {
					for len(stack) > i {
						pop()
					}
					return
				}
				if stack[i].name == "table" || stack[i].name == "thead" || stack[i].name == "tbody" || stack[i].name == "tfoot" {
					return
				}
			}
		case name == "dt" || name == "dd":
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == "dt" || stack[i].name == "dd" {
					for len(stack) > i {
						pop()
					}
					return
				}
				if stack[i].name == "dl" || isScopeBoundary(stack[i].name) {
					return
				}
			}
		}
	}

	overflowDepth := 0

	for {
		tokens++
		if tokens > maxTokens {
			c.markElementsExceeded()
			break
		}
		tok, err := d.RawToken()
		if err != nil {
			if err != io.EOF {
				c.addUnknown("invalid_xml")
				if off := d.InputOffset(); off >= 0 && off < int64(len(input)) && droppedDepth == 0 {
					tail := input[off:]
					parent := stack[len(stack)-1]
					parent.children = append(parent.children, &xmlNode{text: tail})
				}
			}
			break
		}
		switch t := tok.(type) {
		case xml.Directive, xml.ProcInst, xml.Comment:
			// Discard DOCTYPE, ENTITY declarations, processing instructions, and comments.
			continue
		case xml.CharData:
			if droppedDepth > 0 || len(t) == 0 {
				continue
			}
			parent := stack[len(stack)-1]
			s := string(t)
			if n := len(parent.children); n > 0 && parent.children[n-1].name == "" {
				parent.children[n-1].text += s
			} else {
				parent.children = append(parent.children, &xmlNode{text: s})
			}
		case xml.StartElement:
			elements++
			if elements > MaxStorageElements {
				c.markElementsExceeded()
				return root
			}
			name := qualifiedLower(t.Name)
			if droppedDepth > 0 {
				if !isVoidElement(name) {
					droppedDepth++
					if len(stack)-1+overflowDepth >= MaxTreeDepth {
						c.markDepthExceeded()
						overflowDepth++
					} else {
						node := &xmlNode{name: name}
						stack = append(stack, node)
						openCount[name]++
					}
				}
				continue
			}
			if overflowDepth > 0 {
				c.markDepthExceeded()
				if !isVoidElement(name) {
					overflowDepth++
				}
				continue
			}
			if isDroppedElement(name) {
				c.addUnknown("element:" + name)
				if !isVoidElement(name) {
					if len(stack)-1 >= MaxTreeDepth {
						c.markDepthExceeded()
						overflowDepth++
						droppedDepth++
					} else {
						node := &xmlNode{name: name}
						stack = append(stack, node)
						openCount[name]++
						droppedDepth = 1
					}
				}
				continue
			}
			autoCloseFor(name)
			var attrs map[string]string
			if len(t.Attr) > 0 {
				attrs = make(map[string]string, len(t.Attr))
				for _, a := range t.Attr {
					k := qualifiedLower(a.Name)
					if _, exists := attrs[k]; !exists {
						attrs[k] = a.Value
					}
				}
			}
			node := &xmlNode{name: name, attrs: attrs}
			parent := stack[len(stack)-1]
			if isVoidElement(name) {
				parent.children = append(parent.children, node)
				continue
			}
			if len(stack)-1 >= MaxTreeDepth {
				c.markDepthExceeded()
				overflowDepth = 1
				continue
			}
			parent.children = append(parent.children, node)
			stack = append(stack, node)
			openCount[name]++
		case xml.EndElement:
			name := qualifiedLower(t.Name)
			if overflowDepth > 0 {
				if isVoidElement(name) {
					continue
				}
				overflowDepth--
				if droppedDepth > 0 {
					droppedDepth--
				}
				continue
			}
			if openCount[name] == 0 {
				if !isVoidElement(name) {
					c.addUnknown("unmatched_tag")
				}
				continue
			}
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == name {
					for len(stack) > i {
						pop()
					}
					break
				}
			}
		}
	}
	return root
}

// --- Renderer ---

type renderCtx struct {
	inTable bool
	inQuote bool
	inList  bool
	inFold  bool
	inLink  bool
	depth   int
}

func (ctx renderCtx) child() renderCtx {
	c := ctx
	c.depth++
	return c
}

func (ctx renderCtx) canCallout() bool {
	return !ctx.inTable && !ctx.inQuote && !ctx.inList
}

func (ctx renderCtx) canFold() bool {
	return !ctx.inTable && !ctx.inQuote && !ctx.inList && !ctx.inFold
}

type storageRenderer struct {
	c          *storageCollector
	outBytes   int
	wTruncated bool
}

func (r *storageRenderer) addBytes(n int) {
	r.outBytes += n
	if r.outBytes >= MaxTextBytes {
		r.wTruncated = true
	}
}

func (r *storageRenderer) enter(depth int) bool {
	if r.wTruncated {
		return false
	}
	if depth > MaxTreeDepth {
		r.c.markDepthExceeded()
		return false
	}
	return true
}

func (r *storageRenderer) renderBlocks(nodes []*xmlNode, ctx renderCtx) string {
	if !r.enter(ctx.depth) {
		return ""
	}
	var out strings.Builder
	var pending []*xmlNode
	prevListMarker := ""
	hasPrev := false
	prevIsList := false

	appendPart := func(part string, isList bool, marker string) {
		if part == "" {
			return
		}
		if hasPrev {
			if ctx.inTable {
				out.WriteString("<br>")
			} else if ctx.inList && isList && !prevIsList {
				out.WriteByte('\n')
			} else {
				out.WriteString("\n\n")
			}
		}
		out.WriteString(part)
		hasPrev = true
		prevIsList = isList
		prevListMarker = marker
	}

	flushPending := func() {
		if len(pending) == 0 {
			return
		}
		s := strings.TrimSpace(r.renderInlineSlice(pending, ctx, !ctx.inTable))
		pending = nil
		appendPart(s, false, "")
	}

	for _, n := range nodes {
		if r.wTruncated {
			break
		}
		if isBlockNode(n) {
			flushPending()
			part, marker := r.renderBlockNode(n, ctx.child(), prevListMarker)
			isList := n.name == "ul" || n.name == "ol" || n.name == "ac:task-list"
			appendPart(part, isList, marker)
			continue
		}
		pending = append(pending, n)
	}
	flushPending()
	return out.String()
}

func isBlockNode(n *xmlNode) bool {
	if n == nil || n.name == "" {
		return false
	}
	switch n.name {
	case "h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "section", "article",
		"main", "header", "footer", "aside", "figure", "figcaption", "nav",
		"address", "center", "body", "html", "thead", "tbody", "tfoot",
		"colgroup", "col", "blockquote", "pre", "ul", "ol", "dl", "dt", "dd",
		"table", "hr", "ac:layout", "ac:layout-section", "ac:layout-cell",
		"ac:task-list", "ac:rich-text-body", "ac:plain-text-body",
		"ac:adf-content", "ac:adf-fallback":
		return true
	case "ac:structured-macro", "ac:macro":
		return !isInlineMacroNode(n)
	case "ac:adf-extension":
		return !isInlineADFExtension(n)
	}
	return false
}

func isInlineMacroNode(n *xmlNode) bool {
	name := strings.ToLower(strings.TrimSpace(n.attr("ac:name")))
	switch name {
	case "jira", "jiraissues":
		params := macroParams(n)
		return params["key"] != "" || params["keys"] != ""
	}
	return false
}

func isInlineADFExtension(n *xmlNode) bool {
	adfNode := n.firstChild("ac:adf-node")
	if adfNode == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(adfNode.attr("type"))) {
	case "status", "date", "inline-card", "inlinecard":
		return true
	}
	return false
}

func (r *storageRenderer) renderBlockNode(n *xmlNode, ctx renderCtx, avoidListMarker string) (string, string) {
	if !r.enter(ctx.depth) {
		return "", ""
	}
	switch n.name {
	case "col", "colgroup":
		return "", ""
	case "div", "section", "article", "main", "header", "footer", "aside",
		"figure", "figcaption", "nav", "address", "center", "body", "html",
		"thead", "tbody", "tfoot", "ac:layout", "ac:layout-section",
		"ac:layout-cell", "ac:rich-text-body", "ac:adf-content", "ac:adf-fallback":
		return r.renderBlocks(n.children, ctx), ""
	case "ac:plain-text-body":
		body := extractRawText(n)
		if ctx.inTable {
			s := mdtext.InlineCodeSpanLines(body)
			r.addBytes(len(s))
			return s, ""
		}
		s := mdtext.FencedCodeBlock("", body)
		r.addBytes(len(s))
		return s, ""
	case "p":
		return r.renderParagraph(n, ctx), ""
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(n.name[1] - '0')
		inner := r.renderInlineSlice(n.children, ctx, false)
		inner = strings.ReplaceAll(inner, "\n", " ")
		inner = strings.TrimSpace(inner)
		if inner == "" {
			return "", ""
		}
		if ctx.inTable {
			s := "**" + inner + "**"
			r.addBytes(len(s))
			return s, ""
		}
		inner = mdtext.EscapeTrailingHeadingHashes(inner)
		s := strings.Repeat("#", level) + " " + inner
		r.addBytes(len(s))
		return s, ""
	case "blockquote":
		qctx := ctx
		qctx.inQuote = true
		body := r.renderBlocks(n.children, qctx)
		if body == "" {
			return "", ""
		}
		if ctx.inTable {
			return body, ""
		}
		if len(body) > MaxTextBytes {
			body, _ = mdtext.TruncateUTF8(body, MaxTextBytes)
			r.wTruncated = true
		}
		return mdtext.PrefixLines(body, "> ", "> ", ">"), ""
	case "pre":
		lang := extractCodeLanguage(n)
		body := extractRawText(n)
		if ctx.inTable {
			s := mdtext.InlineCodeSpanLines(body)
			r.addBytes(len(s))
			return s, ""
		}
		s := mdtext.FencedCodeBlock(lang, body)
		r.addBytes(len(s))
		return s, ""
	case "ul":
		marker := mdtext.PickListMarker(false, avoidListMarker)
		return r.renderList(n.children, false, 1, marker, ctx), marker
	case "ol":
		start := 1
		if rawStart := strings.TrimSpace(n.attr("start")); rawStart != "" {
			if parsed, err := strconv.Atoi(rawStart); err == nil && parsed >= 1 && parsed <= 1_000_000 {
				start = parsed
			}
		}
		marker := mdtext.PickListMarker(true, avoidListMarker)
		return r.renderList(n.children, true, start, marker, ctx), marker
	case "dl":
		return r.renderDefinitionList(n.children, ctx), ""
	case "dt":
		s := strings.TrimSpace(r.renderInlineSlice(n.children, ctx, false))
		if s == "" {
			return "", ""
		}
		out := "**" + s + "**"
		r.addBytes(len(out))
		return out, ""
	case "dd":
		return r.renderBlocks(n.children, ctx), ""
	case "hr":
		if ctx.inTable {
			return "", ""
		}
		r.addBytes(3)
		return "---", ""
	case "table":
		return r.renderTable(n, ctx), ""
	case "ac:task-list":
		marker := mdtext.PickListMarker(false, avoidListMarker)
		return r.renderTaskList(n.children, marker, ctx), marker
	case "ac:structured-macro", "ac:macro":
		return r.renderMacro(n, ctx, false), ""
	case "ac:adf-extension":
		return r.renderADFExtension(n, ctx, false), ""
	default:
		r.c.addUnknown("element:" + n.name)
		return r.renderBlocks(n.children, ctx), ""
	}
}

func (r *storageRenderer) renderParagraph(n *xmlNode, ctx renderCtx) string {
	// Confluence occasionally nests block elements/macros inside <p>; splitting
	// them keeps fences, tables, and folds valid in Kura Markdown, while keeping
	// unknown macros inline when text appears beside them.
	if hasStrictBlockChild(n.children) || hasOnlyBlockMacros(n.children) {
		return r.renderBlocks(n.children, ctx)
	}
	s := r.renderInlineSlice(n.children, ctx, !ctx.inTable)
	return strings.TrimSpace(s)
}

func hasStrictBlockChild(nodes []*xmlNode) bool {
	for _, ch := range nodes {
		if !isBlockNode(ch) {
			continue
		}
		if ch.name == "ac:structured-macro" || ch.name == "ac:macro" {
			if isKnownBlockMacro(ch) {
				return true
			}
			continue
		}
		return true
	}
	return false
}

func isKnownBlockMacro(n *xmlNode) bool {
	name := strings.ToLower(strings.TrimSpace(n.attr("ac:name")))
	switch name {
	case "code", "info", "note", "tip", "warning", "expand", "nested-expand", "nestedexpand", "toc":
		return true
	case "jira", "jiraissues":
		params := macroParams(n)
		return params["key"] == "" && params["keys"] == ""
	}
	return false
}

func hasOnlyBlockMacros(nodes []*xmlNode) bool {
	found := false
	for _, ch := range nodes {
		if ch.name == "" && strings.TrimSpace(ch.text) == "" {
			continue
		}
		if (ch.name == "ac:structured-macro" || ch.name == "ac:macro") && !isInlineMacroNode(ch) {
			found = true
			continue
		}
		return false
	}
	return found
}

func (r *storageRenderer) renderList(items []*xmlNode, ordered bool, start int, listDelim string, ctx renderCtx) string {
	lctx := ctx
	lctx.inList = true
	var out []string
	num := start
	for _, item := range items {
		if r.wTruncated {
			break
		}
		if item.name == "" && strings.TrimSpace(item.text) == "" {
			continue
		}
		var body string
		if item.name == "li" {
			body = r.renderBlocks(item.children, lctx.child())
		} else if item.name == "ul" || item.name == "ol" || item.name == "ac:task-list" {
			nested, _ := r.renderBlockNode(item, lctx.child(), "")
			if nested != "" && !ctx.inTable {
				out = append(out, mdtext.PrefixLines(nested, "  ", "  ", ""))
			} else if nested != "" {
				out = append(out, nested)
			}
			continue
		} else {
			body = r.renderBlocks([]*xmlNode{item}, lctx.child())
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
		if ctx.inTable {
			out = append(out, marker+body)
		} else {
			indent := strings.Repeat(" ", len(marker))
			out = append(out, mdtext.PrefixLines(body, marker, indent, ""))
		}
	}
	sep := "\n"
	if ctx.inTable {
		sep = "<br>"
	}
	return strings.Join(out, sep)
}

func (r *storageRenderer) renderTaskList(items []*xmlNode, listDelim string, ctx renderCtx) string {
	lctx := ctx
	lctx.inList = true
	var out []string
	for _, item := range items {
		if r.wTruncated {
			break
		}
		if item.name == "" && strings.TrimSpace(item.text) == "" {
			continue
		}
		switch item.name {
		case "ac:task":
			line := r.renderTaskItem(item, listDelim, lctx.child())
			if line != "" {
				out = append(out, line)
			}
		case "ac:task-list":
			nested := r.renderTaskList(item.children, "-", lctx.child())
			if nested != "" && !ctx.inTable {
				out = append(out, mdtext.PrefixLines(nested, "  ", "  ", ""))
			} else if nested != "" {
				out = append(out, nested)
			}
		default:
			if body := r.renderBlocks([]*xmlNode{item}, lctx.child()); body != "" {
				if ctx.inTable {
					out = append(out, listDelim+" "+body)
				} else {
					out = append(out, mdtext.PrefixLines(body, listDelim+" ", "  ", ""))
				}
			}
		}
	}
	sep := "\n"
	if ctx.inTable {
		sep = "<br>"
	}
	return strings.Join(out, sep)
}

func (r *storageRenderer) renderTaskItem(item *xmlNode, listDelim string, ctx renderCtx) string {
	status := ""
	var bodyNodes []*xmlNode
	for _, ch := range item.children {
		switch ch.name {
		case "ac:task-id", "ac:task-uuid":
			// Metadata only; omit from readable text.
		case "ac:task-status":
			status = strings.ToLower(strings.TrimSpace(extractRawText(ch)))
		case "ac:task-body":
			bodyNodes = append(bodyNodes, ch.children...)
		default:
			bodyNodes = append(bodyNodes, ch)
		}
	}
	box := listDelim + " [ ] "
	if status == "complete" || status == "completed" || status == "done" {
		box = listDelim + " [x] "
	}
	body := r.renderBlocks(bodyNodes, ctx)
	if body == "" {
		return ""
	}
	if ctx.inTable {
		return box + body
	}
	return mdtext.PrefixLines(body, box, "  ", "")
}

func (r *storageRenderer) renderDefinitionList(children []*xmlNode, ctx renderCtx) string {
	var parts []string
	for _, ch := range children {
		if r.wTruncated {
			break
		}
		if ch.name == "" && strings.TrimSpace(ch.text) == "" {
			continue
		}
		part, _ := r.renderBlockNode(ch, ctx.child(), "")
		if part != "" {
			parts = append(parts, part)
		}
	}
	sep := "\n\n"
	if ctx.inTable {
		sep = "<br>"
	}
	return strings.Join(parts, sep)
}

// --- Tables ---

func (r *storageRenderer) renderTable(table *xmlNode, ctx renderCtx) string {
	if !r.enter(ctx.depth) {
		return ""
	}
	var captionText string
	var headRows, bodyRows, footRows []*xmlNode
	collectRows := func(n *xmlNode) {
		switch n.name {
		case "caption":
			captionText = strings.TrimSpace(r.renderInlineSlice(n.children, ctx.child(), false))
		case "thead":
			for _, tr := range n.children {
				if tr.name == "tr" {
					headRows = append(headRows, tr)
				}
			}
		case "tbody":
			for _, tr := range n.children {
				if tr.name == "tr" {
					bodyRows = append(bodyRows, tr)
				}
			}
		case "tfoot":
			for _, tr := range n.children {
				if tr.name == "tr" {
					footRows = append(footRows, tr)
				}
			}
		case "tr":
			bodyRows = append(bodyRows, n)
		}
	}
	for _, ch := range table.children {
		collectRows(ch)
	}
	trNodes := make([]*xmlNode, 0, len(headRows)+len(bodyRows)+len(footRows))
	trNodes = append(trNodes, headRows...)
	trNodes = append(trNodes, bodyRows...)
	trNodes = append(trNodes, footRows...)
	if len(trNodes) == 0 {
		return captionText
	}

	cellCtx := ctx.child()
	cellCtx.inTable = true

	if ctx.inTable {
		// Nested tables cannot be expressed in GFM; emit rows joined with <br>
		// and cells separated by escaped pipes so the outer table stays intact.
		var lines []string
		for _, tr := range trNodes {
			if r.wTruncated {
				break
			}
			var cells []string
			for _, cell := range tr.children {
				if r.wTruncated {
					break
				}
				if cell.name != "td" && cell.name != "th" {
					continue
				}
				s := strings.TrimSpace(r.renderBlocks(cell.children, cellCtx))
				if s != "" {
					cells = append(cells, s)
				}
			}
			if len(cells) > 0 {
				lines = append(lines, strings.Join(cells, ` \| `))
			}
		}
		joined := strings.Join(lines, "<br>")
		if captionText != "" && joined != "" {
			return "**" + captionText + "**<br>" + joined
		}
		if captionText != "" {
			return "**" + captionText + "**"
		}
		return joined
	}

	var rows [][]string
	var spanLeft [mdtext.MaxTableCols]int
	tableCols := 0
	tableBytes := 0
	totalCells := 0

	for _, tr := range trNodes {
		if r.wTruncated {
			break
		}
		var row []string
		col := 0
		flushSpans := func() {
			for col < mdtext.MaxTableCols && spanLeft[col] > 0 {
				row = append(row, "")
				spanLeft[col]--
				col++
			}
		}
		for _, cell := range tr.children {
			if r.wTruncated {
				break
			}
			if cell.name != "td" && cell.name != "th" {
				continue
			}
			totalCells++
			if totalCells > maxTableCells {
				r.wTruncated = true
				break
			}
			flushSpans()
			colspan := parseSpanAttr(cell.attr("colspan"), mdtext.MaxTableCols)
			rowspan := parseSpanAttr(cell.attr("rowspan"), maxTableRowspan)
			cellText := strings.TrimSpace(r.renderBlocks(cell.children, cellCtx))
			cellText = strings.ReplaceAll(cellText, "\n", "<br>")
			if col >= mdtext.MaxTableCols {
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
			for k := 1; k < colspan && col < mdtext.MaxTableCols; k++ {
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
		if r.outBytes+tableBytes >= MaxTextBytes {
			r.wTruncated = true
			break
		}
	}

	budget := max(0, MaxTextBytes-r.outBytes)
	rendered, trunc := mdtext.FormatTable(rows, budget)
	if trunc {
		r.wTruncated = true
	}
	r.addBytes(len(rendered))
	if captionText != "" && rendered != "" {
		return "**" + captionText + "**\n\n" + rendered
	}
	if captionText != "" {
		return "**" + captionText + "**"
	}
	return rendered
}

func parseSpanAttr(raw string, limit int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 1
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 1
	}
	if n > limit {
		return limit
	}
	return n
}

// --- Macros ---

func macroParams(n *xmlNode) map[string]string {
	params := map[string]string{}
	for _, ch := range n.children {
		if ch.name != "ac:parameter" {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(ch.attr("ac:name")))
		if _, exists := params[k]; !exists {
			params[k] = strings.TrimSpace(extractRawText(ch))
		}
	}
	return params
}

func (r *storageRenderer) renderMacro(n *xmlNode, ctx renderCtx, inline bool) string {
	if !r.enter(ctx.depth) {
		return ""
	}
	displayName := strings.TrimSpace(n.attr("ac:name"))
	normName := strings.ToLower(displayName)
	params := macroParams(n)
	plainBodyNode := n.firstChild("ac:plain-text-body")
	richBodyNode := n.firstChild("ac:rich-text-body")

	switch normName {
	case "code":
		body := ""
		if plainBodyNode != nil {
			body = extractRawText(plainBodyNode)
		} else if richBodyNode != nil {
			body = extractRawText(richBodyNode)
		}
		lang := params["language"]
		title := singleLine(params["title"])
		if ctx.inTable {
			code := mdtext.InlineCodeSpanLines(body)
			if title != "" {
				r.c.scanIssueKeys(title)
				out := "**" + mdtext.EscapeTableText(title) + "**<br>" + code
				r.addBytes(len(out))
				return out
			}
			r.addBytes(len(code))
			return code
		}
		code := mdtext.FencedCodeBlock(lang, body)
		if title != "" {
			r.c.scanIssueKeys(title)
			out := "**" + mdtext.EscapeText(title, false) + "**\n\n" + code
			r.addBytes(len(out))
			return out
		}
		r.addBytes(len(code))
		return code

	case "info", "note", "tip", "warning":
		body := ""
		if richBodyNode != nil {
			bctx := ctx.child()
			if ctx.canCallout() {
				bctx.inQuote = true
			}
			body = r.renderBlocks(richBodyNode.children, bctx)
		} else if plainBodyNode != nil {
			raw := strings.TrimSpace(extractRawText(plainBodyNode))
			if raw != "" {
				r.c.scanIssueKeys(raw)
				if ctx.inTable {
					body = mdtext.EscapeTableText(raw)
				} else {
					body = mdtext.EscapeText(raw, true)
				}
			}
		}
		title := singleLine(params["title"])
		if title != "" {
			r.c.scanIssueKeys(title)
		}
		return r.renderCallout(normName, title, body, ctx)

	case "expand", "nested-expand", "nestedexpand":
		title := singleLine(params["title"])
		if title != "" {
			r.c.scanIssueKeys(title)
		}
		body := ""
		if richBodyNode != nil {
			bctx := ctx.child()
			if ctx.canFold() {
				bctx.inFold = true
				// Kura's parser allows callouts directly inside <details>.
				bctx.inQuote = false
				bctx.inList = false
			}
			body = r.renderBlocks(richBodyNode.children, bctx)
		} else if plainBodyNode != nil {
			raw := strings.TrimSpace(extractRawText(plainBodyNode))
			if raw != "" {
				r.c.scanIssueKeys(raw)
				if ctx.inTable {
					body = mdtext.EscapeTableText(raw)
				} else {
					body = mdtext.EscapeText(raw, true)
				}
			}
		}
		return r.renderExpand(title, body, ctx)

	case "toc":
		// Kura generates the page outline automatically from headings.
		// Preserve any unexpected body content so no text is silently dropped.
		if richBodyNode != nil {
			return r.renderBlocks(richBodyNode.children, ctx.child())
		}
		return ""

	case "jira", "jiraissues":
		return r.renderJiraMacro(normName, params, richBodyNode, plainBodyNode, ctx, inline)

	default:
		return r.renderUnknownMacro(n, displayName, normName, richBodyNode, plainBodyNode, ctx, inline)
	}
}

func (r *storageRenderer) renderCallout(kindName, title, body string, ctx renderCtx) string {
	kind := mdtext.CalloutKind(kindName)
	if !ctx.canCallout() {
		labelText := strings.ToUpper(kindName[:1]) + strings.ToLower(kindName[1:])
		if title != "" {
			labelText += ": " + title
		}
		label := "**" + mdtext.EscapeText(labelText, false) + ":**"
		if ctx.inTable {
			label = "**" + mdtext.EscapeTableText(labelText) + ":**"
		}
		if body == "" {
			r.addBytes(len(label))
			return label
		}
		sep := " "
		if !ctx.inTable && strings.ContainsRune(body, '\n') {
			sep = "\n\n"
		}
		out := label + sep + body
		r.addBytes(len(out))
		return out
	}
	var content string
	if title != "" && body != "" {
		content = "**" + mdtext.EscapeText(title, false) + "**\n\n" + body
	} else if title != "" {
		content = "**" + mdtext.EscapeText(title, false) + "**"
	} else {
		content = body
	}
	head := "> [!" + kind + "]"
	if content == "" {
		r.addBytes(len(head))
		return head
	}
	if len(content) > MaxTextBytes {
		content, _ = mdtext.TruncateUTF8(content, MaxTextBytes)
		r.wTruncated = true
	}
	out := head + "\n" + mdtext.PrefixLines(content, "> ", "> ", ">")
	r.addBytes(len(out))
	return out
}

func (r *storageRenderer) renderExpand(title, body string, ctx renderCtx) string {
	if ctx.canFold() {
		label := mdtext.FoldLabel(title)
		var out string
		if body == "" {
			out = "<details>\n<summary>" + label + "</summary>\n\n</details>"
		} else {
			out = "<details>\n<summary>" + label + "</summary>\n\n" + body + "\n\n</details>"
		}
		r.addBytes(len(out))
		return out
	}
	// Kura's parser only recognizes top-level, non-nested <details>.
	var parts []string
	if title != "" {
		if ctx.inTable {
			parts = append(parts, "**"+mdtext.EscapeTableText(title)+"**")
		} else {
			parts = append(parts, "**"+mdtext.EscapeText(title, false)+"**")
		}
	}
	if body != "" {
		parts = append(parts, body)
	}
	sep := "\n\n"
	if ctx.inTable {
		sep = "<br>"
	}
	out := strings.Join(parts, sep)
	r.addBytes(len(out))
	return out
}

func (r *storageRenderer) renderJiraMacro(normName string, params map[string]string, richBody, plainBody *xmlNode, ctx renderCtx, inline bool) string {
	if rawKey := strings.TrimSpace(params["key"]); rawKey != "" {
		r.c.scanIssueKeys(rawKey)
		var out string
		if ctx.inTable {
			out = mdtext.EscapeTableText(rawKey)
		} else if ctx.inLink {
			out = mdtext.EscapeLabel(rawKey)
		} else {
			out = mdtext.EscapeText(rawKey, false)
		}
		r.addBytes(len(out))
		return out
	}
	if rawKeys := strings.TrimSpace(params["keys"]); rawKeys != "" {
		r.c.scanIssueKeys(rawKeys)
		var out string
		if ctx.inTable {
			out = mdtext.EscapeTableText(rawKeys)
		} else if ctx.inLink {
			out = mdtext.EscapeLabel(rawKeys)
		} else {
			out = mdtext.EscapeText(rawKeys, false)
		}
		r.addBytes(len(out))
		return out
	}
	// Dynamic JQL or URL-based Jira table cannot run inside Kura Markdown.
	r.c.addUnknown("macro:" + normName)
	var bodyParts []string
	if jql := strings.TrimSpace(params["jqlquery"]); jql != "" {
		r.c.scanIssueKeys(jql)
		if ctx.inTable || inline {
			bodyParts = append(bodyParts, mdtext.InlineCodeSpan(jql, ctx.inTable))
		} else {
			bodyParts = append(bodyParts, mdtext.FencedCodeBlock("jql", jql))
		}
	} else if rawURL := strings.TrimSpace(params["url"]); rawURL != "" {
		r.c.scanBrowseURL(rawURL)
		if linked, ok := mdtext.FormatLink("", rawURL, "", ctx.inTable); ok {
			bodyParts = append(bodyParts, linked)
		} else {
			r.c.addUnknown("unsafe_url")
		}
	}
	if richBody != nil {
		if b := r.renderBlocks(richBody.children, ctx.child()); b != "" {
			bodyParts = append(bodyParts, b)
		}
	} else if plainBody != nil {
		if raw := strings.TrimSpace(extractRawText(plainBody)); raw != "" {
			r.c.scanIssueKeys(raw)
			bodyParts = append(bodyParts, mdtext.EscapeText(raw, !ctx.inTable && !inline))
		}
	}
	return r.formatUnknownMacro(normName, strings.Join(bodyParts, "\n\n"), ctx, inline)
}

func (r *storageRenderer) renderUnknownMacro(n *xmlNode, displayName, normName string, richBody, plainBody *xmlNode, ctx renderCtx, inline bool) string {
	if normName == "" {
		r.c.addUnknown("macro:(missing)")
		displayName = "unknown"
	} else {
		r.c.addUnknown("macro:" + normName)
	}
	// Collect open references inside parameters (e.g. include, excerpt-include,
	// viewpdf, profile-picture) without duplicating metadata parameters.
	var paramRefs []string
	for _, ch := range n.children {
		if ch.name != "ac:parameter" {
			continue
		}
		if hasRefDescendant(ch) {
			pctx := ctx.child()
			pctx.inLink = false
			if s := strings.TrimSpace(r.renderInlineSlice(ch.children, pctx, false)); s != "" {
				paramRefs = append(paramRefs, s)
			}
		}
	}
	var body string
	if richBody != nil {
		if inline {
			bctx := ctx.child()
			body = strings.ReplaceAll(strings.TrimSpace(r.renderBlocks(richBody.children, bctx)), "\n\n", " ")
		} else {
			bctx := ctx.child()
			bctx.inQuote = true
			body = r.renderBlocks(richBody.children, bctx)
		}
	} else if plainBody != nil {
		raw := extractRawText(plainBody)
		if strings.TrimSpace(raw) != "" {
			r.c.scanIssueKeys(raw)
			if ctx.inTable {
				body = mdtext.InlineCodeSpanLines(raw)
			} else if inline {
				body = mdtext.InlineCodeSpan(raw, false)
			} else {
				body = mdtext.FencedCodeBlock("", raw)
			}
		}
	}
	if body == "" && len(paramRefs) > 0 {
		sep := "\n\n"
		if inline || ctx.inTable {
			sep = " "
		}
		body = strings.Join(paramRefs, sep)
	}
	return r.formatUnknownMacro(displayName, body, ctx, inline)
}

func hasRefDescendant(n *xmlNode) bool {
	for _, ch := range n.children {
		switch ch.name {
		case "ac:link", "ac:image", "ri:page", "ri:blog-post", "ri:content-entity",
			"ri:space", "ri:attachment", "ri:user", "ri:shortcut", "ri:url":
			return true
		}
		if hasRefDescendant(ch) {
			return true
		}
	}
	return false
}

func (r *storageRenderer) formatUnknownMacro(displayName, body string, ctx renderCtx, inline bool) string {
	if inline {
		nameEsc := mdtext.EscapeLabel(displayName)
		if !ctx.inLink {
			nameEsc = mdtext.EscapeText(displayName, false)
		}
		body = strings.ReplaceAll(body, "\n", " ")
		var out string
		if body == "" {
			out = `\[Macro: ` + nameEsc + `\]`
		} else {
			out = `\[Macro: ` + nameEsc + `: ` + body + `\]`
		}
		r.addBytes(len(out))
		return out
	}
	header := "**Macro:** " + mdtext.InlineCodeSpan(displayName, ctx.inTable)
	if ctx.inTable {
		if body == "" {
			r.addBytes(len(header))
			return header
		}
		out := header + "<br>" + strings.ReplaceAll(body, "\n", "<br>")
		r.addBytes(len(out))
		return out
	}
	if ctx.inQuote {
		if body == "" {
			r.addBytes(len(header))
			return header
		}
		out := header + "\n\n" + body
		r.addBytes(len(out))
		return out
	}
	if body == "" {
		out := "> " + header
		r.addBytes(len(out))
		return out
	}
	if len(body) > MaxTextBytes {
		body, _ = mdtext.TruncateUTF8(body, MaxTextBytes)
		r.wTruncated = true
	}
	out := "> " + header + "\n>\n" + mdtext.PrefixLines(body, "> ", "> ", ">")
	r.addBytes(len(out))
	return out
}

// --- Confluence Cloud ADF extensions ---

func (r *storageRenderer) renderADFExtension(n *xmlNode, ctx renderCtx, inline bool) string {
	if !r.enter(ctx.depth) {
		return ""
	}
	adfNode := n.firstChild("ac:adf-node")
	fallback := n.firstChild("ac:adf-fallback")
	if adfNode == nil {
		if fallback != nil {
			if inline {
				return r.renderInlineSlice(fallback.children, ctx.child(), false)
			}
			return r.renderBlocks(fallback.children, ctx.child())
		}
		r.c.addUnknown("adf:(missing)")
		return r.formatUnknownMacro("adf-extension", "", ctx, inline)
	}
	typ := strings.ToLower(strings.TrimSpace(adfNode.attr("type")))
	attrs := map[string]string{}
	for _, ch := range adfNode.children {
		if ch.name == "ac:adf-attribute" {
			k := strings.ToLower(strings.TrimSpace(ch.attr("key")))
			if _, exists := attrs[k]; !exists {
				attrs[k] = strings.TrimSpace(extractRawText(ch))
			}
		}
	}
	content := adfNode.firstChild("ac:adf-content")

	switch typ {
	case "panel":
		panelType := attrs["panel-type"]
		if panelType == "" {
			panelType = "info"
		}
		body := ""
		if content != nil {
			bctx := ctx.child()
			if ctx.canCallout() {
				bctx.inQuote = true
			}
			body = r.renderBlocks(content.children, bctx)
		}
		return r.renderCallout(panelType, singleLine(attrs["title"]), body, ctx)

	case "expand", "nested-expand", "nestedexpand":
		title := singleLine(attrs["title"])
		if title != "" {
			r.c.scanIssueKeys(title)
		}
		body := ""
		if content != nil {
			bctx := ctx.child()
			if ctx.canFold() {
				bctx.inFold = true
				bctx.inQuote = false
				bctx.inList = false
			}
			body = r.renderBlocks(content.children, bctx)
		}
		return r.renderExpand(title, body, ctx)

	case "decision-list", "decisionlist":
		var items []string
		for _, ch := range adfNode.children {
			if ch.name == "ac:adf-node" {
				if s := r.renderADFDecisionNode(ch, ctx.child()); s != "" {
					items = append(items, s)
				}
			}
		}
		if len(items) == 0 && content != nil {
			return r.renderBlocks(content.children, ctx.child())
		}
		sep := "\n"
		if ctx.inTable {
			sep = "<br>"
		}
		return strings.Join(items, sep)

	case "decision-item", "decisionitem":
		return r.renderADFDecisionNode(adfNode, ctx)

	case "status":
		label := strings.TrimSpace(attrs["text"])
		if label == "" {
			return ""
		}
		r.c.scanIssueKeys(label)
		var out string
		if ctx.inTable {
			out = `\[` + mdtext.EscapeTableText(label) + `\]`
		} else if ctx.inLink {
			out = `\[` + mdtext.EscapeLabel(label) + `\]`
		} else {
			out = `\[` + mdtext.EscapeText(label, false) + `\]`
		}
		r.addBytes(len(out))
		return out

	case "date":
		rawTS := strings.TrimSpace(attrs["timestamp"])
		formatted := formatTimestamp(rawTS)
		out := mdtext.EscapeText(formatted, false)
		r.addBytes(len(out))
		return out

	case "inline-card", "inlinecard", "block-card", "blockcard", "embed-card", "embedcard":
		rawURL := strings.TrimSpace(attrs["url"])
		if rawURL != "" {
			r.c.scanBrowseURL(rawURL)
			if linked, ok := mdtext.FormatLink("", rawURL, "", ctx.inTable); ok {
				r.addBytes(len(linked))
				return linked
			}
			r.c.addUnknown("unsafe_url")
			return ""
		}
		if fallback != nil {
			if inline {
				return r.renderInlineSlice(fallback.children, ctx.child(), false)
			}
			return r.renderBlocks(fallback.children, ctx.child())
		}
		return ""

	default:
		if typ == "" {
			typ = "unknown"
			r.c.addUnknown("adf:(missing)")
		} else {
			r.c.addUnknown("adf:" + typ)
		}
		var body string
		if content != nil {
			if inline {
				body = strings.TrimSpace(r.renderInlineSlice(content.children, ctx.child(), false))
			} else {
				body = r.renderBlocks(content.children, ctx.child())
			}
		} else if fallback != nil {
			if inline {
				body = strings.TrimSpace(r.renderInlineSlice(fallback.children, ctx.child(), false))
			} else {
				body = r.renderBlocks(fallback.children, ctx.child())
			}
		}
		return r.formatUnknownMacro(typ, body, ctx, inline)
	}
}

func (r *storageRenderer) renderADFDecisionNode(node *xmlNode, ctx renderCtx) string {
	state := ""
	var bodyNodes []*xmlNode
	for _, ch := range node.children {
		if ch.name == "ac:adf-attribute" && strings.EqualFold(ch.attr("key"), "state") {
			state = strings.TrimSpace(extractRawText(ch))
		} else if ch.name == "ac:adf-content" {
			bodyNodes = append(bodyNodes, ch.children...)
		}
	}
	label := "**Decision:**"
	if state != "" && !strings.EqualFold(state, "DECIDED") {
		label = "**Decision (" + mdtext.EscapeText(strings.ToLower(state), false) + "):**"
	}
	body := strings.TrimSpace(r.renderInlineSlice(bodyNodes, ctx, false))
	if body == "" {
		return "- " + label
	}
	if ctx.inTable {
		return "- " + label + " " + body
	}
	return mdtext.PrefixLines(label+" "+body, "- ", "  ", "")
}

// --- Inline renderer ---

type inlineMarks struct {
	strong    bool
	em        bool
	strike    bool
	underline bool
}

type inlinePiece struct {
	text         string
	isPlain      bool
	isLink       bool
	openEmph     bool
	closeEmph    bool
	coreFirst    rune
	coreLast     rune
	hasCoreRunes bool
}

type inlineBuilder struct {
	out              []byte
	prev             inlinePiece
	hasPrev          bool
	prevPlainStart   int
	atLineStart      bool
	hasPending       bool
	pendingText      string
	pendingMarks     inlineMarks
	pendingLineStart bool
}

func newInlineBuilder(lineStart bool) *inlineBuilder {
	return &inlineBuilder{atLineStart: lineStart}
}

func (b *inlineBuilder) addText(raw string, m inlineMarks, ctx renderCtx, r *storageRenderer) {
	if raw == "" {
		return
	}
	if b.hasPending && b.pendingMarks == m {
		b.pendingText += raw
		return
	}
	b.flush(ctx, r)
	b.hasPending = true
	b.pendingText = raw
	b.pendingMarks = m
	b.pendingLineStart = b.atLineStart
}

func (b *inlineBuilder) flush(ctx renderCtx, r *storageRenderer) {
	if !b.hasPending {
		return
	}
	raw := b.pendingText
	m := b.pendingMarks
	lineStart := b.pendingLineStart
	b.hasPending = false
	b.pendingText = ""
	pc := r.formatTextPiece(raw, m, ctx, lineStart)
	b.appendRaw(pc)
}

func (b *inlineBuilder) append(pc inlinePiece, ctx renderCtx, r *storageRenderer) {
	if pc.text == "" {
		return
	}
	b.flush(ctx, r)
	b.appendRaw(pc)
}

func (b *inlineBuilder) appendRaw(pc inlinePiece) {
	if pc.text == "" {
		return
	}
	if b.hasPrev && b.prev.isPlain && pc.isLink && strings.HasSuffix(b.prev.text, "!") {
		escaped := mdtext.EscapeTrailingBang(string(b.out[b.prevPlainStart:]))
		b.out = append(b.out[:b.prevPlainStart], escaped...)
		b.prev.text = escaped
	}
	if b.hasPrev && b.prev.isPlain && pc.openEmph && pc.hasCoreRunes && !mdtext.IsEmphWordRune(pc.coreFirst) {
		if lastRune, size := utf8.DecodeLastRune(b.out[b.prevPlainStart:]); size > 0 && mdtext.IsEmphWordRune(lastRune) {
			if !trailingPlainIsURL(string(b.out[b.prevPlainStart:])) {
				ent := "&#" + strconv.Itoa(int(lastRune)) + ";"
				cut := len(b.out) - size
				b.out = append(b.out[:cut], ent...)
				b.prev.text = string(b.out[b.prevPlainStart:])
			}
		}
	}
	if b.hasPrev && b.prev.closeEmph && b.prev.hasCoreRunes && !mdtext.IsEmphWordRune(b.prev.coreLast) && pc.isPlain {
		if firstRune, size := utf8.DecodeRuneInString(pc.text); size > 0 && mdtext.IsEmphWordRune(firstRune) {
			if u, _, ok := mdtext.BareURLAt(pc.text, 0); ok {
				if linked, okLink := mdtext.FormatLink(mdtext.EscapeLabel(u), u, "", false); okLink {
					pc.text = linked + pc.text[len(u):]
					pc.isPlain = false
				}
			} else {
				pc.text = "&#" + strconv.Itoa(int(firstRune)) + ";" + pc.text[size:]
			}
		}
	}
	if pc.isPlain {
		b.prevPlainStart = len(b.out)
	}
	b.out = append(b.out, pc.text...)
	b.prev = pc
	b.hasPrev = true
	b.atLineStart = strings.HasSuffix(pc.text, "\n")
}

func trailingPlainIsURL(s string) bool {
	if s == "" {
		return false
	}
	start := strings.LastIndexAny(s, " \t\n") + 1
	tok := s[start:]
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if c == 'h' || c == 'H' || c == 'w' || c == 'W' {
			if u, _, ok := mdtext.BareURLAt(tok, i); ok && i+len(u) == len(tok) {
				return true
			}
		}
	}
	return false
}

func (r *storageRenderer) renderInlineSlice(nodes []*xmlNode, ctx renderCtx, lineStart bool) string {
	b := newInlineBuilder(lineStart)
	r.emitInlines(nodes, inlineMarks{}, ctx, b)
	b.flush(ctx, r)
	return string(b.out)
}

func (r *storageRenderer) emitInlines(nodes []*xmlNode, marks inlineMarks, ctx renderCtx, b *inlineBuilder) {
	if !r.enter(ctx.depth) {
		return
	}
	for _, n := range nodes {
		if r.wTruncated {
			break
		}
		if n.name == "" {
			raw := collapseInlineWhitespace(n.text)
			if raw == "" {
				continue
			}
			b.addText(raw, marks, ctx, r)
			continue
		}
		switch n.name {
		case "strong", "b":
			m := marks
			m.strong = true
			r.emitStyledGroup(n.children, m, ctx, b)
		case "em", "i":
			m := marks
			m.em = true
			r.emitStyledGroup(n.children, m, ctx, b)
		case "s", "del", "strike":
			m := marks
			m.strike = true
			r.emitStyledGroup(n.children, m, ctx, b)
		case "u":
			m := marks
			m.underline = true
			r.emitStyledGroup(n.children, m, ctx, b)
		case "span":
			m := applySpanStyle(marks, n.attr("style"))
			r.emitInlines(n.children, m, ctx.child(), b)
		case "code", "tt", "kbd", "samp", "var":
			raw := extractRawText(n)
			if raw == "" {
				continue
			}
			span := mdtext.InlineCodeSpan(raw, ctx.inTable)
			r.addBytes(len(span))
			b.append(inlinePiece{text: span}, ctx, r)
		case "br":
			if ctx.inTable {
				r.addBytes(4)
				b.append(inlinePiece{text: "<br>"}, ctx, r)
			} else {
				r.addBytes(3)
				b.append(inlinePiece{text: "  \n"}, ctx, r)
			}
		case "a":
			r.emitAnchor(n, marks, ctx, b)
		case "img":
			if s := r.renderHTMLImage(n, ctx); s != "" {
				b.append(inlinePiece{text: s}, ctx, r)
			}
		case "time":
			dt := strings.TrimSpace(n.attr("datetime"))
			if dt == "" {
				dt = strings.TrimSpace(extractRawText(n))
			}
			if dt != "" {
				b.addText(dt, marks, ctx, r)
			}
		case "ac:emoticon":
			em := emoticonText(n)
			if em != "" {
				b.addText(em, marks, ctx, r)
			}
		case "ac:link":
			pc := r.renderACLink(n, ctx)
			b.append(pc, ctx, r)
		case "ac:image":
			if s := r.renderACImage(n, ctx); s != "" {
				b.append(inlinePiece{text: s}, ctx, r)
			}
		case "ac:placeholder":
			r.emitInlines(n.children, marks, ctx.child(), b)
		case "ac:inline-comment-marker":
			r.emitInlines(n.children, marks, ctx.child(), b)
		case "ac:task-id", "ac:task-uuid":
			// Metadata only; omit from readable text.
		case "ac:structured-macro", "ac:macro":
			s := r.renderMacro(n, ctx.child(), true)
			b.append(inlinePiece{text: s}, ctx, r)
		case "ac:adf-extension":
			s := r.renderADFExtension(n, ctx.child(), true)
			b.append(inlinePiece{text: s}, ctx, r)
		case "ri:user":
			pc := r.renderUserRef(n, "")
			b.append(pc, ctx, r)
		case "ri:page", "ri:blog-post", "ri:content-entity", "ri:space", "ri:shortcut":
			pc := r.renderPageRef(n, "", "", ctx)
			b.append(pc, ctx, r)
		case "ri:attachment":
			pc := r.renderAttachmentRef(n, "", ctx)
			b.append(pc, ctx, r)
		case "ri:url":
			pc := r.renderURLRef(n, "", ctx)
			b.append(pc, ctx, r)
		case "font", "sub", "sup", "small", "big", "abbr", "cite", "q", "mark",
			"label", "bdi", "bdo", "wbr", "ac:plain-text-link-body", "ac:link-body",
			"ac:rich-text-link-body", "ac:caption", "ac:task-body":
			r.emitInlines(n.children, marks, ctx.child(), b)
		case "p", "div", "blockquote", "ul", "ol", "table", "pre",
			"h1", "h2", "h3", "h4", "h5", "h6":
			if s := r.renderBlocks([]*xmlNode{n}, ctx.child()); s != "" {
				b.append(inlinePiece{text: s}, ctx, r)
			}
		default:
			r.c.addUnknown("element:" + n.name)
			r.emitInlines(n.children, marks, ctx.child(), b)
		}
	}
}

func (r *storageRenderer) emitStyledGroup(nodes []*xmlNode, marks inlineMarks, ctx renderCtx, b *inlineBuilder) {
	if !r.enter(ctx.depth) {
		return
	}
	if len(nodes) == 0 {
		return
	}
	// When children are simple nested marks/text, emit with marks so adjacent
	// runs like <strong><em>a</em><em>b</em></strong> stay compact (***ab***).
	if allSimpleInline(nodes) {
		r.emitInlines(nodes, marks, ctx.child(), b)
		return
	}
	// Mixed inline elements (e.g. <strong>hello <code>x</code>!</strong>):
	// render inner content once and wrap with the style delimiter.
	innerBuilder := newInlineBuilder(false)
	r.emitInlines(nodes, inlineMarks{}, ctx.child(), innerBuilder)
	innerBuilder.flush(ctx, r)
	inner := string(innerBuilder.out)
	if strings.TrimSpace(inner) == "" {
		return
	}
	pc := wrapInlineMarks(inner, marks)
	b.append(pc, ctx, r)
}

func allSimpleInline(nodes []*xmlNode) bool {
	for _, n := range nodes {
		if n.name == "" {
			continue
		}
		switch n.name {
		case "strong", "b", "em", "i", "s", "del", "strike", "u", "span",
			"font", "sub", "sup", "small", "big", "ac:inline-comment-marker":
			if !allSimpleInline(n.children) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func applySpanStyle(m inlineMarks, style string) inlineMarks {
	if style == "" {
		return m
	}
	lower := strings.ToLower(style)
	if strings.Contains(lower, "text-decoration") {
		if strings.Contains(lower, "underline") {
			m.underline = true
		}
		if strings.Contains(lower, "line-through") {
			m.strike = true
		}
	}
	return m
}

func (r *storageRenderer) formatTextPiece(raw string, m inlineMarks, ctx renderCtx, lineStart bool) inlinePiece {
	if raw == "" {
		return inlinePiece{}
	}
	r.c.scanIssueKeys(raw)
	hasMarks := m.strong || m.em || m.strike || m.underline
	var out string
	switch {
	case ctx.inTable:
		out = mdtext.EscapeTableText(raw)
	case ctx.inLink:
		out = mdtext.EscapeLabel(raw)
	default:
		out = mdtext.EscapeText(raw, lineStart && !hasMarks)
	}
	pc := wrapInlineMarks(out, m)
	r.addBytes(len(pc.text))
	return pc
}

func wrapInlineMarks(out string, m inlineMarks) inlinePiece {
	pc := inlinePiece{}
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
		if !m.underline {
			pc.openEmph = leadTrimmed == 0
			pc.closeEmph = trailTrimmed == 0
		}
	}
	if m.strong {
		out = mdtext.WrapEmphasis(out, "**", "**")
	}
	if m.em {
		out = mdtext.WrapEmphasis(out, "*", "*")
	}
	if m.strike {
		out = mdtext.WrapEmphasis(out, "~~", "~~")
	}
	// Kura's inline parser pairs <u>...</u> only within one block without blank lines.
	if m.underline && trimmed != "" && !strings.Contains(out, "\n\n") {
		out = mdtext.WrapEmphasis(out, "<u>", "</u>")
	}
	if !hasEmph && !m.underline {
		pc.isPlain = true
	}
	pc.text = out
	return pc
}

// --- Links, images, and mentions ---

func (r *storageRenderer) emitAnchor(n *xmlNode, marks inlineMarks, ctx renderCtx, b *inlineBuilder) {
	rawHref := strings.TrimSpace(n.attr("href"))
	title := n.attr("title")
	lctx := ctx.child()
	lctx.inLink = true
	label := strings.TrimSpace(r.renderInlineSlice(n.children, lctx, false))

	if rawHref == "" {
		if label != "" {
			b.append(wrapInlineMarks(label, marks), ctx, r)
		}
		return
	}
	if _, ok := mdtext.SafeHref(rawHref); ok {
		r.c.scanBrowseURL(rawHref)
		if linked, okLink := mdtext.FormatLink(label, rawHref, title, ctx.inTable); okLink {
			r.addBytes(len(linked))
			b.append(inlinePiece{text: linked, isLink: true}, ctx, r)
			return
		}
	}
	if strings.HasPrefix(rawHref, "#") {
		anchor := strings.TrimPrefix(rawHref, "#")
		plainLabel := strings.TrimSpace(extractRawText(n))
		r.c.addPage(PageRef{Kind: "anchor", Anchor: anchor, Label: plainLabel})
		if label != "" {
			b.append(wrapInlineMarks(label, marks), ctx, r)
		}
		return
	}
	if isRelativeConfluencePath(rawHref) {
		plainLabel := strings.TrimSpace(extractRawText(n))
		r.c.addPage(PageRef{Kind: "page", URL: rawHref, Label: plainLabel})
		if label != "" {
			b.append(wrapInlineMarks(label, marks), ctx, r)
		}
		return
	}
	// Unsafe scheme (javascript:, data:, vbscript:, file:, etc.) or control chars.
	r.c.addUnknown("unsafe_url")
	if label != "" {
		b.append(wrapInlineMarks(label, marks), ctx, r)
	}
}

func isRelativeConfluencePath(raw string) bool {
	return strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !hasControlChar(raw)
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func isSafeHTTPURL(raw string) (string, bool) {
	href, ok := mdtext.SafeHref(raw)
	if !ok {
		return "", false
	}
	lower := strings.ToLower(href)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return "", false
	}
	return href, true
}

func (r *storageRenderer) renderHTMLImage(n *xmlNode, ctx renderCtx) string {
	alt := strings.TrimSpace(n.attr("alt"))
	title := strings.TrimSpace(n.attr("title"))
	resType := strings.ToLower(strings.TrimSpace(n.attr("data-linked-resource-type")))
	alias := strings.TrimSpace(n.attr("data-linked-resource-default-alias"))
	resID := strings.TrimSpace(n.attr("data-linked-resource-id"))
	if resType == "attachment" || alias != "" {
		name := alias
		if name == "" {
			name = alt
		}
		if name == "" {
			name = resID
		}
		if name == "" {
			name = "file"
		}
		r.c.addFile(FileRef{ID: resID, Name: name, Label: alt, Image: true})
		return r.formatPlaceholder(firstNonEmpty(alt, name), ctx)
	}
	src := strings.TrimSpace(n.attr("src"))
	if src == "" {
		return r.formatPlainFallback(alt, ctx)
	}
	if href, ok := isSafeHTTPURL(src); ok {
		r.c.addFile(FileRef{Name: alt, URL: href, External: true, Image: true})
		out := formatImage(alt, href, title, ctx.inTable)
		r.addBytes(len(out))
		return out
	}
	if isRelativeConfluencePath(src) {
		r.c.addUnknown("unresolved_image")
		if alt != "" {
			return r.formatPlaceholder(alt, ctx)
		}
		return ""
	}
	r.c.addUnknown("unsafe_url")
	return r.formatPlainFallback(alt, ctx)
}

func (r *storageRenderer) renderACImage(n *xmlNode, ctx renderCtx) string {
	alt := strings.TrimSpace(n.attr("ac:alt"))
	title := strings.TrimSpace(n.attr("ac:title"))
	var refNode, captionNode *xmlNode
	for _, ch := range n.children {
		switch ch.name {
		case "ri:attachment", "ri:url":
			if refNode == nil {
				refNode = ch
			}
		case "ac:caption":
			if captionNode == nil {
				captionNode = ch
			}
		}
	}
	var imgMD string
	if refNode != nil && refNode.name == "ri:url" {
		rawURL := strings.TrimSpace(refNode.attr("ri:value"))
		if href, ok := isSafeHTTPURL(rawURL); ok {
			r.c.addFile(FileRef{Name: alt, URL: href, External: true, Image: true})
			imgMD = formatImage(alt, href, title, ctx.inTable)
		} else {
			r.c.addUnknown("unsafe_url")
			imgMD = r.formatPlainFallback(alt, ctx)
		}
	} else if refNode != nil && refNode.name == "ri:attachment" {
		filename := strings.TrimSpace(refNode.attr("ri:filename"))
		pid, spaceKey, pageTitle := extractOwningPage(refNode)
		r.c.addFile(FileRef{
			Name:         filename,
			Label:        alt,
			PageID:       pid,
			PageSpaceKey: spaceKey,
			PageTitle:    pageTitle,
			Image:        true,
		})
		display := firstNonEmpty(alt, filename, "image")
		imgMD = r.formatPlaceholder(display, ctx)
	} else {
		display := firstNonEmpty(alt, title)
		if display != "" {
			imgMD = r.formatPlaceholder(display, ctx)
		}
	}
	if captionNode != nil {
		capText := strings.ReplaceAll(strings.TrimSpace(r.renderBlocks(captionNode.children, ctx.child())), "\n\n", " ")
		if capText != "" {
			capMD := mdtext.WrapEmphasis(capText, "*", "*")
			if imgMD == "" {
				r.addBytes(len(capMD))
				return capMD
			}
			sep := "\n"
			if ctx.inTable {
				sep = "<br>"
			}
			out := imgMD + sep + capMD
			r.addBytes(len(out))
			return out
		}
	}
	r.addBytes(len(imgMD))
	return imgMD
}

func formatImage(alt, href, title string, inTable bool) string {
	label := strings.ReplaceAll(mdtext.EscapeLabel(alt), "\n", " ")
	title = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(title, "\r", " "), "\n", " "))
	if title != "" {
		title = strings.ReplaceAll(title, `\`, `\\`)
		title = strings.ReplaceAll(title, `"`, `\"`)
		if inTable {
			title = strings.ReplaceAll(title, "|", `\|`)
		}
		return "![" + label + "](" + href + ` "` + title + `")`
	}
	return "![" + label + "](" + href + ")"
}

func (r *storageRenderer) renderACLink(n *xmlNode, ctx renderCtx) inlinePiece {
	anchor := strings.TrimSpace(n.attr("ac:anchor"))
	var target *xmlNode
	var plainLabel string
	var bodyNodes []*xmlNode
	hasRichBody := false

	for _, ch := range n.children {
		switch ch.name {
		case "ri:page", "ri:blog-post", "ri:content-entity", "ri:space",
			"ri:attachment", "ri:user", "ri:shortcut", "ri:url":
			if target == nil {
				target = ch
			}
		case "ac:plain-text-link-body":
			plainLabel = strings.TrimSpace(extractRawText(ch))
		case "ac:link-body", "ac:rich-text-link-body":
			hasRichBody = true
			bodyNodes = append(bodyNodes, ch.children...)
		}
	}

	renderedBody := ""
	if hasRichBody {
		renderedBody = strings.TrimSpace(r.renderInlineSlice(bodyNodes, ctx.child(), false))
		if plainLabel == "" {
			plainLabel = strings.TrimSpace(extractRawText(&xmlNode{children: bodyNodes}))
		}
	} else if plainLabel != "" {
		r.c.scanIssueKeys(plainLabel)
		renderedBody = r.formatPlainFallback(plainLabel, ctx)
	}

	if target == nil {
		if anchor != "" {
			r.c.addPage(PageRef{Kind: "anchor", Anchor: anchor, Label: plainLabel})
			if renderedBody != "" {
				return inlinePiece{text: renderedBody}
			}
			return inlinePiece{text: r.formatPlainFallback(anchor, ctx)}
		}
		return inlinePiece{text: renderedBody}
	}

	switch target.name {
	case "ri:user":
		return r.renderUserRef(target, plainLabel)
	case "ri:attachment":
		if renderedBody != "" {
			pid, spaceKey, pageTitle := extractOwningPage(target)
			r.c.addFile(FileRef{
				Name:         strings.TrimSpace(target.attr("ri:filename")),
				Label:        plainLabel,
				PageID:       pid,
				PageSpaceKey: spaceKey,
				PageTitle:    pageTitle,
			})
			return inlinePiece{text: renderedBody}
		}
		return r.renderAttachmentRef(target, plainLabel, ctx)
	case "ri:url":
		rawURL := strings.TrimSpace(target.attr("ri:value"))
		r.c.scanBrowseURL(rawURL)
		labelMD := renderedBody
		if ctx.inLink && plainLabel != "" {
			labelMD = mdtext.EscapeLabel(plainLabel)
		}
		if linked, ok := mdtext.FormatLink(labelMD, rawURL, "", ctx.inTable); ok {
			r.addBytes(len(linked))
			return inlinePiece{text: linked, isLink: true}
		}
		r.c.addUnknown("unsafe_url")
		return inlinePiece{text: renderedBody}
	default:
		pc := r.renderPageRef(target, anchor, plainLabel, ctx)
		if renderedBody != "" {
			return inlinePiece{text: renderedBody}
		}
		return pc
	}
}

func (r *storageRenderer) renderUserRef(n *xmlNode, linkLabel string) inlinePiece {
	accountID := strings.TrimSpace(n.attr("ri:account-id"))
	userKey := strings.TrimSpace(n.attr("ri:userkey"))
	username := strings.TrimSpace(n.attr("ri:username"))
	name := strings.TrimPrefix(strings.TrimSpace(linkLabel), "@")
	r.c.addPerson(PersonRef{
		AccountID: accountID,
		UserKey:   userKey,
		Username:  username,
		Name:      name,
	})
	display := firstNonEmpty(name, username, accountID, userKey)
	if display == "" {
		return inlinePiece{}
	}
	s := "@" + mdtext.EscapeText(display, false)
	r.addBytes(len(s))
	return inlinePiece{text: s}
}

func (r *storageRenderer) renderAttachmentRef(n *xmlNode, label string, ctx renderCtx) inlinePiece {
	filename := strings.TrimSpace(n.attr("ri:filename"))
	pid, spaceKey, pageTitle := extractOwningPage(n)
	r.c.addFile(FileRef{
		Name:         filename,
		Label:        label,
		PageID:       pid,
		PageSpaceKey: spaceKey,
		PageTitle:    pageTitle,
	})
	display := firstNonEmpty(label, filename, "file")
	return inlinePiece{text: r.formatPlaceholder(display, ctx)}
}

func (r *storageRenderer) renderURLRef(n *xmlNode, label string, ctx renderCtx) inlinePiece {
	rawURL := strings.TrimSpace(n.attr("ri:value"))
	r.c.scanBrowseURL(rawURL)
	labelMD := ""
	if label != "" {
		labelMD = mdtext.EscapeLabel(label)
	}
	if linked, ok := mdtext.FormatLink(labelMD, rawURL, "", ctx.inTable); ok {
		r.addBytes(len(linked))
		return inlinePiece{text: linked, isLink: true}
	}
	r.c.addUnknown("unsafe_url")
	if label != "" {
		return inlinePiece{text: r.formatPlainFallback(label, ctx)}
	}
	return inlinePiece{}
}

func (r *storageRenderer) renderPageRef(n *xmlNode, anchor, label string, ctx renderCtx) inlinePiece {
	ref := PageRef{
		Anchor: anchor,
		Label:  label,
	}
	var fallbackDisplay string
	switch n.name {
	case "ri:page":
		ref.Kind = "page"
		ref.ID = n.attr("ri:content-id")
		ref.SpaceKey = n.attr("ri:space-key")
		ref.Title = n.attr("ri:content-title")
		fallbackDisplay = firstNonEmpty(label, ref.Title, ref.ID, ref.SpaceKey, anchor)
	case "ri:blog-post":
		ref.Kind = "blog-post"
		ref.ID = n.attr("ri:content-id")
		ref.SpaceKey = n.attr("ri:space-key")
		ref.Title = n.attr("ri:content-title")
		ref.PostingDay = n.attr("ri:posting-day")
		fallbackDisplay = firstNonEmpty(label, ref.Title, ref.ID, ref.SpaceKey, anchor)
	case "ri:content-entity":
		ref.Kind = "content-entity"
		ref.ID = n.attr("ri:content-id")
		fallbackDisplay = firstNonEmpty(label, ref.ID, anchor)
	case "ri:space":
		ref.Kind = "space"
		ref.SpaceKey = n.attr("ri:space-key")
		fallbackDisplay = firstNonEmpty(label, ref.SpaceKey, anchor)
	case "ri:shortcut":
		ref.Kind = "shortcut"
		ref.Key = n.attr("ri:key")
		ref.Parameter = n.attr("ri:parameter")
		if strings.EqualFold(strings.TrimSpace(ref.Key), "jira") && ref.Parameter != "" {
			r.c.scanIssueKeys(ref.Parameter)
		}
		if ref.Key != "" && ref.Parameter != "" {
			fallbackDisplay = firstNonEmpty(label, ref.Key+":"+ref.Parameter)
		} else {
			fallbackDisplay = firstNonEmpty(label, ref.Parameter, ref.Key)
		}
	}
	r.c.addPage(ref)
	if fallbackDisplay == "" {
		return inlinePiece{}
	}
	return inlinePiece{text: r.formatPlainFallback(fallbackDisplay, ctx)}
}

func extractOwningPage(att *xmlNode) (id, spaceKey, title string) {
	for _, ch := range att.children {
		switch ch.name {
		case "ri:page", "ri:blog-post":
			return strings.TrimSpace(ch.attr("ri:content-id")),
				strings.TrimSpace(ch.attr("ri:space-key")),
				strings.TrimSpace(ch.attr("ri:content-title"))
		case "ri:content-entity":
			return strings.TrimSpace(ch.attr("ri:content-id")), "", ""
		}
	}
	return "", "", ""
}

func (r *storageRenderer) formatPlaceholder(text string, ctx renderCtx) string {
	var inner string
	if ctx.inTable {
		inner = mdtext.EscapeTableText(text)
	} else if ctx.inLink {
		inner = mdtext.EscapeLabel(text)
	} else {
		inner = mdtext.EscapeText(text, false)
	}
	s := `\[` + inner + `\]`
	r.addBytes(len(s))
	return s
}

func (r *storageRenderer) formatPlainFallback(text string, ctx renderCtx) string {
	if text == "" {
		return ""
	}
	var s string
	switch {
	case ctx.inTable:
		s = mdtext.EscapeTableText(text)
	case ctx.inLink:
		s = mdtext.EscapeLabel(text)
	default:
		s = mdtext.EscapeText(text, false)
	}
	r.addBytes(len(s))
	return s
}

// --- Text and attribute helpers ---

func extractRawText(n *xmlNode) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	writeRawText(&b, n, 0)
	return b.String()
}

func writeRawText(b *strings.Builder, n *xmlNode, depth int) {
	if n == nil || depth > MaxTreeDepth || b.Len() >= MaxTextBytes {
		return
	}
	if n.name == "" {
		b.WriteString(n.text)
		return
	}
	if n.name == "br" {
		b.WriteByte('\n')
		return
	}
	for _, ch := range n.children {
		writeRawText(b, ch, depth+1)
		if b.Len() >= MaxTextBytes {
			return
		}
	}
}

func extractCodeLanguage(pre *xmlNode) string {
	if lang := langFromClass(pre.attr("class")); lang != "" {
		return lang
	}
	if lang := pre.attr("data-language"); lang != "" {
		return lang
	}
	if code := pre.firstChild("code"); code != nil {
		if lang := langFromClass(code.attr("class")); lang != "" {
			return lang
		}
	}
	return ""
}

func langFromClass(cls string) string {
	for tok := range strings.FieldsSeq(cls) {
		if rest, ok := strings.CutPrefix(strings.ToLower(tok), "language-"); ok && rest != "" {
			return rest
		}
		if rest, ok := strings.CutPrefix(strings.ToLower(tok), "lang-"); ok && rest != "" {
			return rest
		}
	}
	return ""
}

func collapseInlineWhitespace(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteByte(c)
	}
	return b.String()
}

func singleLine(s string) string {
	return strings.TrimSpace(collapseInlineWhitespace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func formatTimestamp(ts string) string {
	if ts == "" {
		return ""
	}
	ms, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return ts
	}
	const maxReasonableMs = 253_402_300_799_999
	const minReasonableMs = -62_135_596_800_000
	if ms < minReasonableMs || ms > maxReasonableMs {
		return ts
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02")
}

func emoticonText(n *xmlNode) string {
	if fallback := strings.TrimSpace(n.attr("ac:emoji-fallback")); fallback != "" {
		return fallback
	}
	name := strings.ToLower(strings.TrimSpace(n.attr("ac:name")))
	switch name {
	case "smile":
		return ":)"
	case "sad":
		return ":("
	case "cheeky":
		return ":P"
	case "laugh":
		return ":D"
	case "wink":
		return ";)"
	case "thumbs-up":
		return "👍"
	case "thumbs-down":
		return "👎"
	case "information":
		return "ℹ️"
	case "tick":
		return "✓"
	case "cross":
		return "✗"
	case "warning":
		return "⚠️"
	case "plus":
		return "+"
	case "minus":
		return "-"
	case "question":
		return "?"
	case "light-on":
		return "💡"
	case "yellow-star", "red-star", "green-star", "blue-star":
		return "★"
	case "heart":
		return "❤️"
	case "broken-heart":
		return "💔"
	case "":
		return ""
	default:
		return ":" + name + ":"
	}
}

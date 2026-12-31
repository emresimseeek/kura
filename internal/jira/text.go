package jira

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/mdtext"
)

const (
	// TextMaxBytes bounds both converted Markdown output and input scanned from
	// Jira ADF or wiki markup.
	TextMaxBytes = 500_000
	// TextMaxDepth bounds nesting depth for ADF nodes and wiki containers/lists.
	TextMaxDepth = 100

	maxRefsPerKind  = 2_000
	maxUnknownKinds = 200
	maxTableCols    = mdtext.MaxTableCols
	maxTableRowspan = 128
	maxJSONDepth    = 256
)

// TextResult is the Markdown converted from a Jira ADF document or wiki markup
// text, together with references found in it and elements that were not understood.
type TextResult struct {
	Markdown      string
	Unknown       map[string]int
	Files         []TextFileRef
	People        []TextPersonRef
	IssueKeys     []string
	Truncated     bool
	DepthExceeded bool
}

// TextFileRef identifies a file or image referenced by a Jira text.
type TextFileRef struct {
	ID         string
	Name       string
	URL        string
	Collection string
	External   bool
	Inline     bool
}

// TextPersonRef identifies a person mentioned by a Jira text.
type TextPersonRef struct {
	ID   string
	Name string
}

var (
	issueKeyRe  = regexp.MustCompile(`[A-Z][A-Z0-9_]+-[1-9][0-9]*`)
	browseURLRe = regexp.MustCompile(`(?i:/browse/)([A-Z][A-Z0-9_]+-[1-9][0-9]*)(?:$|[/?#])`)
	bareURLRe   = regexp.MustCompile(`(?i)\b(?:[a-z][a-z0-9+.-]*://|www\.|mailto:)(?:[^\s<>\[\]()]|\([^\s<>\[\]()]*\))*`)
)

// textCollector tracks references and unknown elements with bounded memory.
type textCollector struct {
	unknown       map[string]int
	files         []TextFileRef
	fileSeen      map[string]bool
	people        []TextPersonRef
	personSeen    map[string]bool
	issueKeys     []string
	issueKeySeen  map[string]bool
	truncated     bool
	depthExceeded bool
}

func (c *textCollector) addUnknown(name string) {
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

func (c *textCollector) markDepthExceeded() {
	if !c.depthExceeded {
		c.depthExceeded = true
		c.addUnknown("max_depth")
	}
}

func (c *textCollector) addFile(f TextFileRef) {
	key := ""
	switch {
	case f.ID != "":
		key = "id:" + f.ID
	case f.URL != "":
		key = "url:" + f.URL
	case f.Name != "":
		key = "name:" + f.Name
	default:
		return
	}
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

func (c *textCollector) addPerson(p TextPersonRef) {
	p.Name = strings.TrimPrefix(strings.TrimSpace(p.Name), "@")
	p.ID = strings.TrimSpace(p.ID)
	key := ""
	switch {
	case p.ID != "":
		key = "id:" + p.ID
	case p.Name != "":
		key = "name:" + p.Name
	default:
		return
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

func (c *textCollector) addIssueKey(key string) {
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

func (c *textCollector) scanBrowseURL(rawURL string) {
	if !strings.Contains(rawURL, "/browse/") && !strings.Contains(strings.ToLower(rawURL), "/browse/") {
		return
	}
	for _, m := range browseURLRe.FindAllStringSubmatch(rawURL, -1) {
		c.addIssueKey(m[1])
		if len(c.issueKeys) >= maxRefsPerKind {
			return
		}
	}
}

// scanIssueKeys extracts candidate Jira issue keys outside URLs, while still
// capturing keys embedded in /browse/KEY-123 URLs.
func (c *textCollector) scanIssueKeys(text string) {
	if strings.IndexByte(text, '-') < 0 && strings.IndexByte(text, '/') < 0 {
		return
	}
	if strings.IndexByte(text, '-') < 0 && !strings.Contains(strings.ToLower(text), "/browse/") {
		return
	}
	pos := 0
	for _, u := range bareURLRe.FindAllStringIndex(text, -1) {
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

func (c *textCollector) scanPlainIssueKeys(text string) {
	for _, loc := range issueKeyRe.FindAllStringIndex(text, -1) {
		if issueKeyBoundary(text, loc[0], loc[1]) {
			c.addIssueKey(text[loc[0]:loc[1]])
			if len(c.issueKeys) >= maxRefsPerKind {
				return
			}
		}
	}
}

// issueKeyBoundary matches Kura's internal/refs boundary rules.
func issueKeyBoundary(s string, start, end int) bool {
	if start > 0 {
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		if isIssueWordRune(before) || strings.ContainsRune("-/\\", before) {
			return false
		}
	}
	if end >= len(s) {
		return true
	}
	after, size := utf8.DecodeRuneInString(s[end:])
	if isIssueWordRune(after) {
		return false
	}
	if after == '-' || after == '/' {
		if end+size >= len(s) {
			return true
		}
		next, _ := utf8.DecodeRuneInString(s[end+size:])
		return !isIssueWordRune(next)
	}
	return true
}

func isIssueWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func sanitizeUTF8(s string) string {
	return mdtext.SanitizeUTF8(s)
}

func truncateUTF8Len(s string, maxBytes int) int {
	return mdtext.TruncateUTF8Len(s, maxBytes)
}

func truncateUTF8(s string, maxBytes int) (string, bool) {
	return mdtext.TruncateUTF8(s, maxBytes)
}

func escapeText(s string, lineStart bool) string {
	return mdtext.EscapeText(s, lineStart)
}

func escapeLabel(s string) string {
	return mdtext.EscapeLabel(s)
}

func escapeTableText(s string) string {
	return mdtext.EscapeTableText(s)
}

func bareURLAt(s string, at int) (url string, skipEnd int, ok bool) {
	return mdtext.BareURLAt(s, at)
}

func escapeTrailingBang(s string) string {
	return mdtext.EscapeTrailingBang(s)
}

func escapeTrailingHeadingHashes(s string) string {
	return mdtext.EscapeTrailingHeadingHashes(s)
}

func isEmphWordRune(r rune) bool {
	return mdtext.IsEmphWordRune(r)
}

func pickListMarker(ordered bool, avoid string) string {
	return mdtext.PickListMarker(ordered, avoid)
}

func inlineCodeSpan(s string, inTable bool) string {
	return mdtext.InlineCodeSpan(s, inTable)
}

func inlineCodeSpanLines(s string) string {
	return mdtext.InlineCodeSpanLines(s)
}

func fencedCodeBlock(lang, body string) string {
	return mdtext.FencedCodeBlock(lang, body)
}

func safeHref(raw string) (string, bool) {
	return mdtext.SafeHref(raw)
}

func formatLink(labelMD, rawURL, title string, inTable bool) (string, bool) {
	return mdtext.FormatLink(labelMD, rawURL, title, inTable)
}

func wrapEmphasis(s, open, close string) string {
	return mdtext.WrapEmphasis(s, open, close)
}

func isASCIIOrUnicodeSpace(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsSpace(r)
}

func prefixLines(body, firstPrefix, restPrefix, blankPrefix string) string {
	return mdtext.PrefixLines(body, firstPrefix, restPrefix, blankPrefix)
}

func calloutKind(panelType string) string {
	return mdtext.CalloutKind(panelType)
}

func formatTable(rows [][]string, maxBytes int) (string, bool) {
	return mdtext.FormatTable(rows, maxBytes)
}

// truncateInner keeps a body that goes into a quote, panel or frame from growing
// with every level. It stays over the limit, so that finalizeResult still sees
// the cut and closes what it leaves open, once for all levels.
func truncateInner(s string) string {
	s, _ = truncateUTF8(s, TextMaxBytes+utf8.UTFMax)
	return s
}

// separateCodeSpan returns what goes between prev and next so that the
// backticks of two code spans do not merge. Escaped text never starts with a
// backtick, so one there opens a span.
func separateCodeSpan(prevEndsCode bool, next string) string {
	if prevEndsCode && strings.HasPrefix(next, "`") {
		return " "
	}
	return ""
}

func finalizeResult(md string, c *textCollector) TextResult {
	md = sanitizeUTF8(md)
	md = strings.Trim(md, "\n")
	if len(md) > TextMaxBytes {
		md, _ = mdtext.TruncateMarkdown(md, TextMaxBytes)
		c.truncated = true
	}
	return TextResult{
		Markdown:      md,
		Unknown:       c.unknown,
		Files:         c.files,
		People:        c.people,
		IssueKeys:     c.issueKeys,
		Truncated:     c.truncated,
		DepthExceeded: c.depthExceeded,
	}
}

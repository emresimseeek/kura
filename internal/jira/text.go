package jira

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// TextMaxBytes bounds both converted Markdown output and input scanned from
	// Jira ADF or wiki markup.
	TextMaxBytes = 500_000
	// TextMaxDepth bounds nesting depth for ADF nodes and wiki containers/lists.
	TextMaxDepth = 100

	maxRefsPerKind  = 2_000
	maxUnknownKinds = 200
	maxTableCols    = 128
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
	langTokenRe = regexp.MustCompile(`[^A-Za-z0-9_+#.-]`)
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
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func truncateUTF8Len(s string, maxBytes int) int {
	if len(s) <= maxBytes {
		return len(s)
	}
	if maxBytes <= 0 {
		return 0
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	r, size := utf8.DecodeRuneInString(s[cut:])
	if r == utf8.RuneError && size == 1 {
		return cut
	}
	if cut+size <= maxBytes {
		return cut + size
	}
	return cut
}

func truncateUTF8(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	return s[:truncateUTF8Len(s, maxBytes)], true
}

// escapeText escapes ordinary text so it cannot become Markdown syntax, HTML,
// a link, a mention, or a callout by accident. Bare addresses are left
// unescaped outside link labels to match Kura's urlAt autolink rule.
func escapeText(s string, lineStart bool) string {
	return escapeTextMode(s, lineStart, false, false)
}

// escapeLabel escapes text placed inside a Markdown link label or image alt.
func escapeLabel(s string) string {
	return escapeTextMode(s, false, true, false)
}

// escapeTableText escapes ordinary text inside a Markdown table cell and turns
// newlines into <br>.
func escapeTableText(s string) string {
	escaped := escapeTextMode(s, false, false, true)
	if !strings.ContainsRune(escaped, '\n') {
		return escaped
	}
	return strings.ReplaceAll(escaped, "\n", "<br>")
}

func needsEscapeText(s string, lineStart, inLink bool) bool {
	atStart := lineStart
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\n' {
			atStart = true
			continue
		}
		if atStart && (c == ' ' || c == '\t') {
			continue
		}
		if !inLink && (c == 'h' || c == 'H' || c == 'w' || c == 'W') {
			return true
		}
		if atStart {
			atStart = false
			if c == '#' || c == '-' || c == '+' || c == '=' || (c >= '0' && c <= '9') {
				return true
			}
		}
		switch c {
		case '\\', '*', '_', '`', '~', '[', ']', '<', '>', '|', '&':
			return true
		}
	}
	return false
}

func escapeTextMode(s string, lineStart, inLink, inTable bool) string {
	if s == "" || !needsEscapeText(s, lineStart, inLink) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	atStart := lineStart
	badWWWEnd := -1
	badHTTPEnd := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\n' {
			b.WriteByte('\n')
			atStart = true
			continue
		}
		if atStart && (c == ' ' || c == '\t') {
			b.WriteByte(c)
			continue
		}
		if !inLink && (c == 'h' || c == 'H' || c == 'w' || c == 'W') {
			isW := c == 'w' || c == 'W'
			if !(isW && i < badWWWEnd) && !(!isW && i < badHTTPEnd) {
				if u, skipEnd, ok := bareURLAt(s, i); ok {
					atStart = false
					if inTable && strings.ContainsRune(u, '|') {
						b.WriteString(strings.ReplaceAll(u, "|", `\|`))
					} else {
						b.WriteString(u)
					}
					i += len(u) - 1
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
		if atStart {
			atStart = false
			switch c {
			case '#', '-', '+', '=':
				b.WriteByte('\\')
				b.WriteByte(c)
				continue
			}
			if c >= '0' && c <= '9' {
				j := i
				for j < len(s) && j-i < 9 && s[j] >= '0' && s[j] <= '9' {
					j++
				}
				if j < len(s) && (s[j] == '.' || s[j] == ')') &&
					(j+1 == len(s) || s[j+1] == ' ' || s[j+1] == '\t' || s[j+1] == '\n') {
					b.WriteString(s[i:j])
					b.WriteByte('\\')
					b.WriteByte(s[j])
					i = j
					continue
				}
			}
		}
		switch c {
		case '\\', '*', '_', '`', '~', '[', ']', '<', '>', '|':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '&':
			if i+1 < len(s) && (s[i+1] == '#' || (s[i+1] >= 'A' && s[i+1] <= 'Z') || (s[i+1] >= 'a' && s[i+1] <= 'z')) {
				b.WriteByte('\\')
			}
			b.WriteByte('&')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// bareURLAt matches Kura's web/src/components/editor/markdown/syntax.ts urlAt
// so ordinary addresses stay intact without backslash escapes. Refused
// candidates return skipEnd so later starts of the same kind inside the
// refused span are skipped in O(1).
func bareURLAt(s string, at int) (url string, skipEnd int, ok bool) {
	if at > 0 {
		prev, _ := utf8.DecodeLastRuneInString(s[:at])
		if unicode.IsLetter(prev) || unicode.IsDigit(prev) || strings.ContainsRune("/@.=&-", prev) {
			return "", -1, false
		}
	}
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
			if ch <= ' ' || strings.IndexByte("</?#", ch) >= 0 {
				return "", at + k, false
			}
			if ch == '.' {
				if k == 4 || k+1 >= len(rem) || rem[k+1] <= ' ' || strings.IndexByte("</?#.", rem[k+1]) >= 0 {
					return "", at + k, false
				}
				hasDot = true
				break
			}
		}
		if !hasDot {
			return "", at + len(rem), false
		}
	} else {
		if len(rem) <= schemeLen || rem[schemeLen] <= ' ' || strings.IndexByte("</?#", rem[schemeLen]) >= 0 {
			return "", -1, false
		}
	}
	tokEnd := 0
	for tokEnd < len(rem) {
		c := rem[tokEnd]
		if c <= ' ' || c == '<' {
			break
		}
		tokEnd++
	}
	found := rem[:tokEnd]
	unmatched := 0
	for k := 0; k < len(found); k++ {
		if found[k] == '(' {
			unmatched--
		} else if found[k] == ')' {
			unmatched++
		}
	}
	end := len(found)
	for end > 0 {
		last := found[end-1]
		if last == ')' && unmatched > 0 {
			unmatched--
			end--
		} else if strings.IndexByte("?!.,:*_~'\"", last) >= 0 {
			end--
		} else if last == ';' {
			entStart := trailingEntityStart(found[:end])
			if entStart < 0 {
				break
			}
			end = entStart
		} else {
			break
		}
	}
	trimmed := found[:end]
	if isWWW {
		rest := trimmed[4:]
		dot := strings.IndexByte(rest, '.')
		if dot <= 0 || dot >= len(rest)-1 {
			return "", at + tokEnd, false
		}
		if strings.ContainsAny(rest[:dot], "/?#") || strings.ContainsAny(rest[dot+1:dot+2], "/?#.") {
			return "", at + tokEnd, false
		}
		return trimmed, -1, true
	}
	if len(trimmed) <= schemeLen || strings.ContainsRune("/?#", rune(trimmed[schemeLen])) {
		return "", at + tokEnd, false
	}
	return trimmed, -1, true
}

func trailingEntityStart(s string) int {
	if !strings.HasSuffix(s, ";") {
		return -1
	}
	limit := max(0, len(s)-34)
	for i := len(s) - 2; i >= limit; i-- {
		c := s[i]
		if c == '&' {
			if i+1 < len(s)-1 && ((s[i+1] >= 'A' && s[i+1] <= 'Z') || (s[i+1] >= 'a' && s[i+1] <= 'z')) {
				return i
			}
			return -1
		}
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return -1
		}
	}
	return -1
}

// escapeTrailingBang escapes an unescaped trailing '!' so a link placed right
// after it cannot turn into an image.
func escapeTrailingBang(s string) string {
	if !strings.HasSuffix(s, "!") {
		return s
	}
	bs := 0
	for i := len(s) - 2; i >= 0 && s[i] == '\\'; i-- {
		bs++
	}
	if bs%2 == 1 {
		return s
	}
	return s[:len(s)-1] + `\!`
}

// escapeTrailingHeadingHashes escapes closing '#' signs separated by whitespace
// so Kura does not drop them as ATX heading decoration.
func escapeTrailingHeadingHashes(s string) string {
	end := len(s)
	i := end
	for i > 0 && s[i-1] == '#' {
		i--
	}
	if i == end {
		return s
	}
	if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
		return s[:i] + "\\" + s[i:]
	}
	return s
}

func isEmphWordRune(r rune) bool {
	return !unicode.IsPunct(r) && !unicode.IsSymbol(r) && !unicode.IsSpace(r)
}

func pickListMarker(ordered bool, avoid string) string {
	if ordered {
		if avoid == "." {
			return ")"
		}
		return "."
	}
	if avoid == "-" {
		return "*"
	}
	return "-"
}

// inlineCodeSpan wraps literal text in a backtick span safe for Markdown (and
// escapes pipes when placed inside a table cell).
func inlineCodeSpan(s string, inTable bool) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if inTable {
		s = strings.ReplaceAll(s, "|", `\|`)
	}
	maxRun := maxCharRun(s, '`')
	fence := strings.Repeat("`", maxRun+1)
	if s != "" && (strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") ||
		(strings.HasPrefix(s, " ") && strings.HasSuffix(s, " ") && strings.Trim(s, " ") != "")) {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

// inlineCodeSpanLines keeps line breaks readable inside a Markdown table cell by
// wrapping each line in its own code span joined with <br>.
func inlineCodeSpanLines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if !strings.ContainsRune(s, '\n') {
		return inlineCodeSpan(s, true)
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if line == "" {
			lines[i] = ""
			continue
		}
		lines[i] = inlineCodeSpan(line, true)
	}
	return strings.Join(lines, "<br>")
}

// fencedCodeBlock wraps literal code in a backtick fence longer than any run
// inside body.
func fencedCodeBlock(lang, body string) string {
	lang = sanitizeCodeLang(lang)
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	body = strings.TrimSuffix(body, "\n")
	maxRun := maxCharRun(body, '`')
	fence := strings.Repeat("`", max(3, maxRun+1))
	var b strings.Builder
	b.Grow(len(body) + len(lang) + len(fence)*2 + 4)
	b.WriteString(fence)
	b.WriteString(lang)
	b.WriteByte('\n')
	if body != "" {
		b.WriteString(body)
		b.WriteByte('\n')
	}
	b.WriteString(fence)
	return b.String()
}

func sanitizeCodeLang(lang string) string {
	lang = strings.TrimSpace(lang)
	if lang == "" {
		return ""
	}
	if i := strings.IndexAny(lang, " \t\r\n"); i >= 0 {
		lang = lang[:i]
	}
	lang = langTokenRe.ReplaceAllString(lang, "")
	if len(lang) > 32 {
		lang = lang[:32]
	}
	return lang
}

func maxCharRun(s string, ch byte) int {
	maxRun, cur := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == ch {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	return maxRun
}

// safeHref accepts only http://, https://, and mailto: URLs and encodes
// characters that could break out of a Markdown link destination.
func safeHref(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "http://"):
		if len(s) <= len("http://") {
			return "", false
		}
	case strings.HasPrefix(lower, "https://"):
		if len(s) <= len("https://") {
			return "", false
		}
	case strings.HasPrefix(lower, "mailto:"):
		if len(s) <= len("mailto:") {
			return "", false
		}
	default:
		return "", false
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			return "", false
		}
		switch c {
		case ' ':
			b.WriteString("%20")
		case '<':
			b.WriteString("%3C")
		case '>':
			b.WriteString("%3E")
		case '(':
			b.WriteString("%28")
		case ')':
			b.WriteString("%29")
		case '\\':
			b.WriteString("%5C")
		case '"':
			b.WriteString("%22")
		case '\'':
			b.WriteString("%27")
		case '|':
			b.WriteString("%7C")
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

func formatLink(labelMD, rawURL, title string, inTable bool) (string, bool) {
	href, ok := safeHref(rawURL)
	if !ok {
		return "", false
	}
	if labelMD == "" {
		labelMD = escapeLabel(strings.TrimSpace(rawURL))
	}
	labelMD = strings.ReplaceAll(labelMD, "\n", " ")
	title = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(title, "\r", " "), "\n", " "))
	if title != "" {
		title = strings.ReplaceAll(title, `\`, `\\`)
		title = strings.ReplaceAll(title, `"`, `\"`)
		if inTable {
			title = strings.ReplaceAll(title, "|", `\|`)
		}
		return "[" + labelMD + "](" + href + ` "` + title + `")`, true
	}
	return "[" + labelMD + "](" + href + ")", true
}

// wrapEmphasis places open and close around non-whitespace content so
// CommonMark emphasis rules hold.
func wrapEmphasis(s, open, close string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return s
	}
	leadEnd := 0
	for leadEnd < len(s) && isASCIIOrUnicodeSpace(s[leadEnd:]) {
		_, size := utf8.DecodeRuneInString(s[leadEnd:])
		leadEnd += size
	}
	trailStart := len(s)
	for trailStart > leadEnd {
		r, size := utf8.DecodeLastRuneInString(s[:trailStart])
		if !unicode.IsSpace(r) {
			break
		}
		trailStart -= size
	}
	return s[:leadEnd] + open + s[leadEnd:trailStart] + close + s[trailStart:]
}

func isASCIIOrUnicodeSpace(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsSpace(r)
}

func prefixLines(body, firstPrefix, restPrefix, blankPrefix string) string {
	if body == "" {
		return ""
	}
	lines := strings.Split(body, "\n")
	var b strings.Builder
	b.Grow(len(body) + len(lines)*(len(restPrefix)+1))
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		if i == 0 {
			b.WriteString(firstPrefix)
			b.WriteString(line)
		} else if line == "" {
			b.WriteString(blankPrefix)
		} else {
			b.WriteString(restPrefix)
			b.WriteString(line)
		}
	}
	return b.String()
}

func calloutKind(panelType string) string {
	switch strings.ToLower(strings.TrimSpace(panelType)) {
	case "success", "tip":
		return "TIP"
	case "warning", "caution":
		return "WARNING"
	case "error", "danger":
		return "CAUTION"
	default:
		return "NOTE"
	}
}

func formatTable(rows [][]string, maxBytes int) (string, bool) {
	if len(rows) == 0 {
		return "", false
	}
	cols := 0
	for _, row := range rows {
		if len(row) > cols {
			cols = len(row)
		}
	}
	if cols == 0 {
		return "", false
	}
	if cols > maxTableCols {
		cols = maxTableCols
	}
	if maxBytes <= 0 {
		return "", true
	}
	var b strings.Builder
	writeRow := func(row []string) {
		b.WriteByte('|')
		for i := range cols {
			b.WriteByte(' ')
			if i < len(row) {
				b.WriteString(row[i])
			}
			b.WriteString(" |")
		}
	}
	writeRow(rows[0])
	b.WriteByte('\n')
	b.WriteByte('|')
	for range cols {
		b.WriteString(" --- |")
	}
	truncated := false
	for _, row := range rows[1:] {
		if b.Len() >= maxBytes {
			truncated = true
			break
		}
		b.WriteByte('\n')
		writeRow(row)
	}
	if b.Len() > maxBytes {
		truncated = true
	}
	return b.String(), truncated
}

func finalizeResult(md string, c *textCollector) TextResult {
	md = sanitizeUTF8(md)
	md = strings.Trim(md, "\n")
	if len(md) > TextMaxBytes {
		md, _ = truncateUTF8(md, TextMaxBytes)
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

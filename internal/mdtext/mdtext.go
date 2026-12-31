// Package mdtext holds shared Markdown escaping, link, code, emphasis, fold,
// and table formatting helpers used by import converters targeting Kura Markdown.
package mdtext

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxTableCols caps the column count written by FormatTable.
const MaxTableCols = 128

var langTokenRe = regexp.MustCompile(`[^A-Za-z0-9_+#.-]`)

// SanitizeUTF8 replaces invalid UTF-8 sequences with the Unicode replacement character.
func SanitizeUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

// TruncateUTF8Len returns the largest byte length <= maxBytes that ends on a
// complete UTF-8 rune boundary.
func TruncateUTF8Len(s string, maxBytes int) int {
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

// TruncateUTF8 truncates s to at most maxBytes on a UTF-8 rune boundary and
// reports whether truncation occurred.
func TruncateUTF8(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	return s[:TruncateUTF8Len(s, maxBytes)], true
}

// EscapeText escapes ordinary text so it cannot become Markdown syntax, HTML,
// a link, a mention, or a callout by accident. Bare addresses are left
// unescaped outside link labels to match Kura's urlAt autolink rule.
func EscapeText(s string, lineStart bool) string {
	return escapeTextMode(s, lineStart, false, false)
}

// EscapeLabel escapes text placed inside a Markdown link label or image alt.
func EscapeLabel(s string) string {
	return escapeTextMode(s, false, true, false)
}

// EscapeTableText escapes ordinary text inside a Markdown table cell and turns
// newlines into <br>.
func EscapeTableText(s string) string {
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
				if u, skipEnd, ok := BareURLAt(s, i); ok {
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

// BareURLAt matches Kura's web/src/components/editor/markdown/syntax.ts urlAt
// so ordinary addresses stay intact without backslash escapes. Refused
// candidates return skipEnd so later starts of the same kind inside the
// refused span are skipped in O(1).
func BareURLAt(s string, at int) (url string, skipEnd int, ok bool) {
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

// EscapeTrailingBang escapes an unescaped trailing '!' so a link placed right
// after it cannot turn into an image.
func EscapeTrailingBang(s string) string {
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

// EscapeTrailingHeadingHashes escapes closing '#' signs separated by whitespace
// so Kura does not drop them as ATX heading decoration.
func EscapeTrailingHeadingHashes(s string) string {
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

// IsEmphWordRune reports whether r counts as a word rune for CommonMark
// emphasis flanking boundaries.
func IsEmphWordRune(r rune) bool {
	return !unicode.IsPunct(r) && !unicode.IsSymbol(r) && !unicode.IsSpace(r)
}

// PickListMarker picks a list delimiter alternating with avoid so consecutive
// lists do not merge in Markdown.
func PickListMarker(ordered bool, avoid string) string {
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

// InlineCodeSpan wraps literal text in a backtick span safe for Markdown (and
// escapes pipes when placed inside a table cell). Empty text stays empty, as two
// backticks alone would open a span.
func InlineCodeSpan(s string, inTable bool) string {
	if s == "" {
		return ""
	}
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

// InlineCodeSpanLines keeps line breaks readable inside a Markdown table cell by
// wrapping each line in its own code span joined with <br>.
func InlineCodeSpanLines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if !strings.ContainsRune(s, '\n') {
		return InlineCodeSpan(s, true)
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if line == "" {
			lines[i] = ""
			continue
		}
		lines[i] = InlineCodeSpan(line, true)
	}
	return strings.Join(lines, "<br>")
}

// FencedCodeBlock wraps literal code in a backtick fence longer than any run
// inside body.
func FencedCodeBlock(lang, body string) string {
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

// SafeHref accepts only http://, https://, and mailto: URLs and encodes
// characters that could break out of a Markdown link destination.
func SafeHref(raw string) (string, bool) {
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

// FormatLink renders a Markdown link when rawURL passes SafeHref.
func FormatLink(labelMD, rawURL, title string, inTable bool) (string, bool) {
	href, ok := SafeHref(rawURL)
	if !ok {
		return "", false
	}
	if labelMD == "" {
		labelMD = EscapeLabel(strings.TrimSpace(rawURL))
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

// WrapEmphasis places open and close around non-whitespace content so
// CommonMark emphasis rules hold.
func WrapEmphasis(s, open, close string) string {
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

// PrefixLines prefixes each line of body with firstPrefix on the first line,
// restPrefix on non-empty following lines, and blankPrefix on empty lines.
func PrefixLines(body, firstPrefix, restPrefix, blankPrefix string) string {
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

// CalloutKind maps an Atlassian panel or macro type name to Kura's callout kind.
func CalloutKind(panelType string) string {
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

// FoldLabel normalizes a label for Kura's single-form <details>/<summary>
// syntax so it cannot break out of <summary> or introduce HTML.
func FoldLabel(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if b.Len() > 0 {
				inSpace = true
			}
			continue
		}
		if inSpace {
			b.WriteByte(' ')
			inSpace = false
		}
		b.WriteRune(r)
	}
	collapsed := b.String()
	if collapsed == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(collapsed))
	for i := 0; i < len(collapsed); i++ {
		c := collapsed[i]
		switch c {
		case '<':
			out.WriteString("&lt;")
		case '>':
			out.WriteString("&gt;")
		case '&':
			if i+1 < len(collapsed) && (collapsed[i+1] == '#' ||
				(collapsed[i+1] >= 'A' && collapsed[i+1] <= 'Z') ||
				(collapsed[i+1] >= 'a' && collapsed[i+1] <= 'z')) {
				out.WriteString("&amp;")
			} else {
				out.WriteByte('&')
			}
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}

// FormatTable renders rows as a GFM table bounded by maxBytes and MaxTableCols.
func FormatTable(rows [][]string, maxBytes int) (string, bool) {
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
	if cols > MaxTableCols {
		cols = MaxTableCols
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

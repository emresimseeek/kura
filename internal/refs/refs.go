// Package refs finds issue, user and page references in Markdown.
package refs

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxRefs bounds the work that saving one text can cause.
const maxRefs = 500

// Refs holds unique references in order of first appearance, at most maxRefs of
// each kind.
type Refs struct {
	IssueKeys, UserIDs, PageIDs []string
}

var (
	userRe = regexp.MustCompile(`\[@[^\[\]]*\]\(/u/([A-Za-z0-9_-]+)\)`)
	pageRe = regexp.MustCompile(`\[(?:\[[^\[\]]*\]|[^\[\]])*\]\(/p/([A-Za-z0-9_-]+)(?:#[^()\s]*)?\)`)
	// Link targets, autolinks, reference definitions and bare URLs.
	skipRe  = regexp.MustCompile(`\]\((?:[^()\n]|\([^()\n]*\))*\)|<[A-Za-z][A-Za-z0-9+.-]*:[^<>\s]*>|(?m:^ {0,3}\[[^\]\n]+\]:[ \t]*\S+)|(?i:\b(?:[a-z][a-z0-9+.-]*://|www\.|mailto:)(?:[^\s<>\[\]()]|\([^\s<>\[\]()]*\))*)`)
	issueRe = regexp.MustCompile(`[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*`)
)

// Parse extracts the references of md, ignoring code blocks and code spans.
func Parse(md string) Refs {
	md = stripCode(md)
	r := Refs{UserIDs: targets(userRe, md), PageIDs: targets(pageRe, md)}
	prose := skipRe.ReplaceAllString(md, "] ")
	seen := map[string]bool{}
	for _, loc := range issueRe.FindAllStringIndex(prose, -1) {
		if len(r.IssueKeys) == maxRefs {
			break
		}
		if key := prose[loc[0]:loc[1]]; !seen[key] && boundary(prose, loc[0], loc[1]) {
			seen[key] = true
			r.IssueKeys = append(r.IssueKeys, key)
		}
	}
	return r
}

var checkRe = regexp.MustCompile(`^[ \t]*(?:(?:[-+*]|[0-9]{1,9}[.)])[ \t]+)+\[([ xX])\](?:\s|$)`)

// Checklist counts the checkboxes in a text, outside of code.
func Checklist(md string) (total, done int) {
	for line := range strings.Lines(stripCode(md)) {
		if m := checkRe.FindStringSubmatch(line[len(quoteRe.FindString(line)):]); m != nil {
			total++
			if m[1] != " " {
				done++
			}
		}
	}
	return total, done
}

// targets returns the unique IDs of the links re matches, leaving out images.
func targets(re *regexp.Regexp, md string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, loc := range re.FindAllStringSubmatchIndex(md, -1) {
		if len(ids) == maxRefs {
			break
		}
		id := md[loc[2]:loc[3]]
		if seen[id] || (loc[0] > 0 && md[loc[0]-1] == '!') {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

// boundary reports whether s[start:end] is not part of a longer word or path.
func boundary(s string, start, end int) bool {
	before, _ := utf8.DecodeLastRuneInString(s[:start])
	after, size := utf8.DecodeRuneInString(s[end:])
	if start > 0 && (wordRune(before) || strings.ContainsRune("-/\\", before)) {
		return false
	}
	if size == 0 {
		return true
	}
	if wordRune(after) {
		return false
	}
	// NOVA-12-rc and NOVA-12/x are longer words; a trailing dash or slash is not.
	if after == '-' || after == '/' {
		next, n := utf8.DecodeRuneInString(s[end+size:])
		return n == 0 || !wordRune(next)
	}
	return true
}

func wordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// stripCode replaces code blocks and code spans with blanks and resolves
// backslash escapes.
func stripCode(md string) string {
	return eachBlock(md, func(string) string { return "\n" }, stripSpans, nil)
}

// spanRe finds the signs that stand for a code span.
var spanRe = regexp.MustCompile("\x00([0-9]+)\x00")

// OutsideCode changes a text with fn, which gets it in pieces without code blocks. A code span
// in them is a sign that fn can move or drop, but not look into. Code stays as it is.
func OutsideCode(md string, fn func(text string) string) string {
	return OutsideCodeWithSpans(md, func(text string, _ []string) string { return fn(text) })
}

// OutsideCodeWithSpans is OutsideCode, also giving fn the literal code spans
// that correspond to the \x00n\x00 signs in text.
func OutsideCodeWithSpans(md string, fn func(text string, spans []string) string) string {
	// The signs are made of NUL, so one in the text could stand for a span that it repeats. CommonMark
	// reads NUL as the replacement character.
	md = strings.ReplaceAll(md, "\x00", "\uFFFD")
	return eachBlock(md, func(line string) string { return line }, func(text string) string {
		var out strings.Builder
		var spans []string
		start := 0
		eachSpan(text, func(from, to int) {
			out.WriteString(text[start:from] + "\x00" + strconv.Itoa(len(spans)) + "\x00")
			spans = append(spans, text[from:to])
			start = to
		})
		return spanRe.ReplaceAllStringFunc(fn(out.String()+text[start:], spans), func(sign string) string {
			if n, err := strconv.Atoi(sign[1 : len(sign)-1]); err == nil && n < len(spans) {
				return spans[n]
			}
			return sign
		})
	}, nil)
}

// eachBlock puts a text together again from what code makes of each line of a code block and
// text of everything between them. Indented text after a list is taken as part of the list.
// With html the blocks of HTML are not part of the text, but go there. The three are called in
// the order of the text, and what they get is together all of it.
func eachBlock(md string, code, text, html func(string) string) string {
	var out, para, raw strings.Builder
	flush := func() {
		if para.Len() > 0 {
			out.WriteString(text(para.String()))
			para.Reset()
		}
		if raw.Len() > 0 {
			out.WriteString(html(raw.String()))
			raw.Reset()
		}
	}
	fence := ""     // the opening run while inside a fenced block
	column := 0     // where the list item begins that the open fence is in
	inTag := false  // inside a block of HTML
	quoted := false // the open fence or HTML is inside a block quote
	fresh := true   // no paragraph is open, so indented text is code
	inList := false
	item := 0              // where the text of the last list item begins
	var tag *regexp.Regexp // ends the open HTML. Without it a blank line does
	for line := range strings.Lines(md) {
		body := line[len(quoteRe.FindString(line)):]
		if fence != "" && quoted && len(body) == len(line) {
			fence = "" // the quote ended, and its code block with it
		}
		if width, rest := indentation(line); fence != "" && !quoted && width < column && strings.TrimSpace(rest) != "" {
			fence = "" // so did the list item
		}
		if fence != "" {
			if !quoted {
				body = line
			}
			if run, rest := fenceRun(body); strings.HasPrefix(run, fence) && strings.TrimSpace(rest) == "" {
				fence = ""
			}
			out.WriteString(code(line))
			continue
		}
		blank := strings.TrimSpace(body) == ""
		if inTag && (quoted && len(body) == len(line) || tag == nil && blank) {
			inTag = false
			flush()
		}
		if inTag {
			raw.WriteString(line)
			if tag != nil && tag.MatchString(line) {
				inTag = false
				flush()
			}
			continue
		}
		if fresh && !inList && !blank && indented.MatchString(body) {
			out.WriteString(code(line))
			continue
		}
		marker := listRe.FindString(body)
		if run, rest := fenceRun(body[len(marker):]); run != "" && (run[0] == '~' || !strings.Contains(rest, "`")) {
			flush()
			fence, quoted, fresh, column = run, len(body) < len(line), true, len(marker)
			if marker == "" && inList {
				width, _ := indentation(body)
				column = min(item, width)
			}
			out.WriteString(code(line))
			continue
		}
		if marker != "" {
			inList, item = true, len(marker)
		} else if fresh && !blank && body[0] != ' ' && body[0] != '\t' {
			inList = false
		}
		if rest := strings.TrimLeft(body[len(marker):], " \t"); html != nil && !blank && rest != "" {
			if end, ok := htmlBlock(strings.TrimRight(rest, "\r\n"), !fresh && marker == ""); ok {
				flush()
				raw.WriteString(line)
				quoted, fresh = len(body) < len(line), true
				if inTag, tag = end == nil || !end.MatchString(rest), end; !inTag {
					flush()
				}
				continue
			}
		}
		// Code spans never cross a paragraph, heading or list item.
		if blockStart.MatchString(body) {
			flush()
		}
		para.WriteString(line)
		if fresh = blank || heading.MatchString(body); fresh {
			flush()
		}
	}
	flush()
	return out.String()
}

var (
	quoteRe    = regexp.MustCompile(`^(?: {0,3}> ?)+`)
	listRe     = regexp.MustCompile(`^(?:[ \t]*(?:[-+*]|[0-9]{1,9}[.)])[ \t]+)+`)
	indented   = regexp.MustCompile(`^(?: {4}| {0,3}\t)`)
	heading    = regexp.MustCompile(`^ {0,3}#{1,6}(?:\s|$)`)
	blockStart = regexp.MustCompile(`^(?: {0,3}#{1,6}(?:\s|$)|[ \t]*(?:[-+*]|[0-9]{1,9}[.)])[ \t]|[ \t]*\|)`)
)

// fenceRun splits line after the backtick or tilde run opening or closing a
// fence. The run is empty if there is none.
func fenceRun(line string) (run, rest string) {
	s := strings.TrimLeft(line, " \t")
	if s == "" || (s[0] != '`' && s[0] != '~') {
		return "", ""
	}
	n := len(s) - len(strings.TrimLeft(s, s[:1]))
	if n < 3 {
		return "", ""
	}
	return s[:n], s[n:]
}

// stripSpans blanks code spans and resolves backslash escapes.
func stripSpans(s string) string {
	var b strings.Builder
	plain := func(s string) {
		for i := 0; i < len(s); i++ {
			if c := s[i]; c != '\\' || i+1 == len(s) || strings.IndexByte(punctuation, s[i+1]) < 0 {
				b.WriteByte(c)
				continue
			}
			i++
			c := s[i]
			if strings.IndexByte("[]()<>!`", c) >= 0 {
				c = 0 // must not be read as markup later
			}
			b.WriteByte(c)
		}
	}
	start := 0
	eachSpan(s, func(from, to int) {
		plain(s[start:from])
		b.WriteByte(' ')
		start = to
	})
	plain(s[start:])
	return b.String()
}

// eachSpan calls found for the code spans of a text, a backtick run closed by a run of equal
// length. An escaped backtick opens none.
func eachSpan(s string, found func(from, to int)) {
	spans := newSpans(s)
	for i := 0; i < len(s); {
		switch {
		case escaped(s, i):
			i += 2
		case s[i] == '`':
			from, closed := i, false
			if i, closed = spans.end(i); closed {
				found(from, i)
			}
		default:
			i++
		}
	}
}

// codeSpans finds the ends of the code spans of a text.
type codeSpans struct {
	text string
	// last is the last run of each length. It tells at once that a run is never closed.
	last map[int]int
}

func newSpans(s string) codeSpans {
	c := codeSpans{s, map[int]int{}}
	for i := 0; i < len(s); i++ {
		if n := c.run(i); n > 0 {
			c.last[n] = i
			i += n
		}
	}
	return c
}

func (c codeSpans) run(i int) int {
	n := 0
	for i+n < len(c.text) && c.text[i+n] == '`' {
		n++
	}
	return n
}

// end returns where the code span ends that begins with the run at i, or where the run
// ends when nothing closes it.
func (c codeSpans) end(i int) (end int, closed bool) {
	n, from := c.run(i), i
	i += n
	if c.last[n] <= from {
		return i, false
	}
	for m := 0; m != n; {
		i += m
		i += strings.IndexByte(c.text[i:], '`')
		m = c.run(i)
	}
	return i + n, true
}

const punctuation = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"

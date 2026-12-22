package refs

import (
	"regexp"
	"strings"
)

// HTML in a text is shown as text, so nothing in it is a heading. The web app
// has the same rules in markdown/blocks.ts.

type htmlKind struct{ start, end *regexp.Regexp }

const htmlBlocks = "address|article|aside|base|basefont|blockquote|body|caption|center|col|colgroup|dd|details|dialog|dir|div|dl|dt|fieldset|figcaption|figure|footer|form|frame|frameset|h[1-6]|head|header|hr|html|iframe|legend|li|link|main|menu|menuitem|nav|noframes|ol|optgroup|option|p|param|search|section|summary|table|tbody|td|tfoot|th|thead|title|tr|track|ul"

var (
	// htmlKinds are the HTML blocks. One without an end goes on to a blank line.
	htmlKinds = []htmlKind{
		{regexp.MustCompile(`(?i)^<(?:script|pre|style|textarea)(?:\s|>|$)`), regexp.MustCompile(`(?i)</(?:script|pre|style|textarea)>`)},
		{regexp.MustCompile(`^<!--`), regexp.MustCompile(`-->`)},
		{regexp.MustCompile(`^<\?`), regexp.MustCompile(`\?>`)},
		{regexp.MustCompile(`^<![A-Za-z]`), regexp.MustCompile(`>`)},
		{regexp.MustCompile(`^<!\[CDATA\[`), regexp.MustCompile(`\]\]>`)},
		{regexp.MustCompile(`(?i)^</?(?:` + htmlBlocks + `)(?:\s|/?>|$)`), nil},
	}
	// loneTag is any other tag alone on a line. It does not end a paragraph.
	loneTag = regexp.MustCompile(`^(?:<[A-Za-z][A-Za-z0-9-]*(?:\s+[A-Za-z_:][\w.:-]*(?:\s*=\s*(?:[^\s"'=<>` + "`" + `]+|'[^']*'|"[^"]*"))?)*\s*/?>|</[A-Za-z][A-Za-z0-9-]*\s*>)\s*$`)

	foldStart = regexp.MustCompile(`^<details(?: open)?>$`)
	foldLabel = regexp.MustCompile(`^<summary>[^<]*</summary>$`)
	foldInner = regexp.MustCompile(`(?i)^ {0,3}</?details[\s>]`)
)

// htmlBlock reports whether an HTML block starts with a line, and what ends it.
func htmlBlock(rest string, inParagraph bool) (end *regexp.Regexp, ok bool) {
	if rest[0] != '<' {
		return nil, false
	}
	for _, kind := range htmlKinds {
		if kind.start.MatchString(rest) {
			return kind.end, true
		}
	}
	return nil, !inParagraph && loneTag.MatchString(rest)
}

// foldEnd returns the line that closes the folded part begun at a line, or 0.
// Only the one form counts that the web app draws as such.
func foldEnd(lines []string, start int) int {
	at := func(i int) string {
		if i >= len(lines) {
			return ""
		}
		return strings.TrimSuffix(lines[i], "\r")
	}
	blank := func(i int) bool { return strings.Trim(at(i), " \t") == "" }
	if !foldStart.MatchString(at(start)) || !foldLabel.MatchString(at(start+1)) || !blank(start+2) {
		return 0
	}
	fence := ""
	for i := start + 3; i < len(lines); i++ {
		line := at(i)
		indent, _ := indentation(line)
		run, tail := fenceRun(line)
		switch {
		case fence != "":
			if indent < 4 && strings.HasPrefix(run, fence) && strings.Trim(tail, " \t") == "" {
				fence = ""
			}
		case line == "</details>":
			if blank(i-1) && blank(i+1) {
				return i
			}
			return 0
		case foldInner.MatchString(line):
			return 0
		case run != "" && indent < 4 && (run[0] == '~' || !strings.Contains(tail, "`")):
			fence = run
		}
	}
	return 0
}

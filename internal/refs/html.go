package refs

import (
	"regexp"
	"slices"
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
	// A list item can be empty.
	if rest == "" || rest[0] != '<' {
		return nil, false
	}
	for _, kind := range htmlKinds {
		if kind.start.MatchString(rest) {
			return kind.end, true
		}
	}
	return nil, !inParagraph && loneTag.MatchString(rest)
}

// startsFold reports whether a folded part can begin at a line, in the one form
// that the web app draws as such. Its content starts three lines below.
func startsFold(lines []string, i int) bool {
	return foldStart.MatchString(lineAt(lines, i)) && foldLabel.MatchString(lineAt(lines, i+1)) && blankAt(lines, i+2)
}

func lineAt(lines []string, i int) string {
	if i < 0 || i >= len(lines) {
		return ""
	}
	return strings.TrimSuffix(lines[i], "\r")
}

func blankAt(lines []string, i int) bool { return strings.Trim(lineAt(lines, i), " \t") == "" }

// foldEnds returns for each line the one that closes a folded part whose content
// goes on there outside of a code block, or 0. It goes up from the last line and
// takes what it knows of those below, so that a text with many beginnings is not
// read again for each of them.
func foldEnds(lines []string) []int {
	type closer struct{ line, length int }
	ends := make([]int, len(lines)+2)
	// closers are the lines that can close a code block of each sign, the nearest
	// one last. One that is no longer than a nearer one is never needed.
	closers := map[byte][]closer{}
	for i := len(lines) - 1; i >= 0; i-- {
		line := lineAt(lines, i)
		indent, _ := indentation(line)
		run, tail := fenceRun(line)
		fence := run != "" && indent < 4
		switch {
		case line == "</details>":
			if blankAt(lines, i-1) && blankAt(lines, i+1) {
				ends[i] = i
			}
		case foldInner.MatchString(line):
		case fence && (run[0] == '~' || !strings.Contains(tail, "`")):
			for _, c := range slices.Backward(closers[run[0]]) {
				if c.length >= len(run) {
					ends[i] = ends[c.line+1]
					break
				}
			}
		default:
			ends[i] = ends[i+1]
		}
		if fence && strings.Trim(tail, " \t") == "" {
			longer := closers[run[0]]
			for len(longer) > 0 && longer[len(longer)-1].length <= len(run) {
				longer = longer[:len(longer)-1]
			}
			closers[run[0]] = append(longer, closer{i, len(run)})
		}
	}
	return ends
}

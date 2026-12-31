package mdtext

import (
	"regexp"
	"strings"
)

// containerPrefixRe matches the quote, list and task markers that may stand in
// front of a code fence inside a block.
var containerPrefixRe = regexp.MustCompile(`^(?:[ \t>]+|(?:[-*+]|[0-9]{1,9}[.)]) |\[[ x]\] )*`)

// TruncateMarkdown is TruncateUTF8 for converted Markdown. A code span that the
// cut leaves open is closed again, or dropped when nothing of it fits, because
// its content would otherwise turn into live Markdown.
func TruncateMarkdown(md string, maxBytes int) (string, bool) {
	cut, truncated := TruncateUTF8(md, maxBytes)
	if !truncated {
		return md, false
	}
	lineStart := strings.LastIndexByte(cut, '\n') + 1
	if inFence(cut[:lineStart]) {
		return cut, true
	}
	// Converters write no code span across lines, so only the last one can be open.
	open, run, _ := scanCodeSpans(cut[lineStart:])
	if open < 0 {
		return cut, true
	}
	open += lineStart
	end := TruncateUTF8Len(cut, min(len(cut), maxBytes-run))
	// Backticks at the end would merge with the closing ones.
	for end > open+run && cut[end-1] == '`' {
		end--
	}
	if end > open+run {
		return cut[:end] + cut[open:open+run], true
	}
	return strings.TrimRight(cut[:open], " \t\n"), true
}

// EndsWithCodeSpan reports whether s ends with the closing backticks of a code
// span. A span that follows at once would merge with them.
func EndsWithCodeSpan(s string) bool {
	if !strings.HasSuffix(s, "`") {
		return false
	}
	_, _, closed := scanCodeSpans(s[strings.LastIndexByte(s, '\n')+1:])
	return closed
}

// scanCodeSpans reads one line as Markdown does. open is the start of the first
// backtick run that nothing closes, or -1, and run is its length. closed says
// that the line ends with a code span.
func scanCodeSpans(line string) (open, run int, closed bool) {
	for i := 0; i < len(line); {
		switch line[i] {
		case '\\':
			i += 2
		case '`':
			n := backtickRun(line[i:])
			end := -1
			for j := i + n; j < len(line); {
				if line[j] != '`' {
					j++
					continue
				}
				m := backtickRun(line[j:])
				j += m
				if m == n {
					end = j
					break
				}
			}
			if end < 0 {
				return i, n, false
			}
			if end == len(line) {
				return -1, 0, true
			}
			i = end
		default:
			i++
		}
	}
	return -1, 0, false
}

// inFence reports whether text ends inside a fenced code block. A fence is
// longer than any backtick run in its block, so the first such line closes it.
func inFence(text string) bool {
	fence := 0
	for line := range strings.SplitSeq(text, "\n") {
		rest := line[len(containerPrefixRe.FindString(line)):]
		n := backtickRun(rest)
		switch {
		case fence == 0 && n >= 3 && !strings.Contains(rest[n:], "`"):
			fence = n
		case fence > 0 && n >= fence && strings.TrimRight(rest[n:], " \t") == "":
			fence = 0
		}
	}
	return fence > 0
}

func backtickRun(s string) int {
	return len(s) - len(strings.TrimLeft(s, "`"))
}

package refs

import (
	"regexp"
	"strings"
)

// A table is no paragraph, so a line of signs below it underlines nothing. The
// web app has the same rules in markdown/blocks.ts.

var dividerRe = regexp.MustCompile(`^\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?$`)

// startsTable reports whether a line and the one below it are the head of a table.
func startsTable(lines []string, head int) bool {
	if head+1 >= len(lines) || !strings.Contains(lines[head], "|") || !strings.Contains(lines[head+1], "|") {
		return false
	}
	indent, divider := indentation(strings.TrimRight(lines[head+1], " \t\r"))
	return indent < 4 && dividerRe.MatchString(divider) && cells(lines[head]) == cells(divider)
}

// cells counts the cells of a row.
func cells(row string) (n int) {
	row = strings.TrimPrefix(strings.TrimSpace(row), "|")
	start := 0
	for i := 0; i < len(row); i++ {
		if strings.HasPrefix(row[i:], `\|`) {
			i++
		} else if row[i] == '|' {
			n, start = n+1, i+1
		}
	}
	if strings.TrimSpace(row[start:]) != "" {
		n++
	}
	return n
}

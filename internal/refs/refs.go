// Package refs finds issue, user and page references in Markdown.
package refs

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Refs holds unique references in order of first appearance.
type Refs struct {
	IssueKeys, UserIDs, PageIDs []string
}

var (
	userRe = regexp.MustCompile(`\[@(?:\\.|[^\[\]\\])*\]\(/u/([A-Za-z0-9_-]+)\)`)
	pageRe = regexp.MustCompile(`\[(?:\\.|\[[^\[\]]*\]|[^\[\]\\])*\]\(/p/([A-Za-z0-9_-]+)\)`)
	// Link targets, autolinks, reference definitions and bare URLs.
	skipRe  = regexp.MustCompile(`\]\((?:[^()\n]|\([^()\n]*\))*\)|<[A-Za-z][A-Za-z0-9+.-]*:[^<>\s]*>|(?m:^ {0,3}\[[^\]\n]+\]:[ \t]*\S+)|(?i:\b(?:[a-z][a-z0-9+.-]*://|www\.|mailto:)[^\s<>\[\]()]*)`)
	issueRe = regexp.MustCompile(`[A-Z][A-Z0-9]{1,9}-[1-9][0-9]*`)
)

// Parse extracts the references of md, ignoring code blocks and code spans.
func Parse(md string) Refs {
	md = stripCode(md)
	var r Refs
	for _, m := range userRe.FindAllStringSubmatch(md, -1) {
		r.UserIDs = appendUnique(r.UserIDs, m[1])
	}
	for _, loc := range pageRe.FindAllStringSubmatchIndex(md, -1) {
		if loc[0] > 0 && md[loc[0]-1] == '!' {
			continue // an image, not a link
		}
		r.PageIDs = appendUnique(r.PageIDs, md[loc[2]:loc[3]])
	}
	prose := skipRe.ReplaceAllString(md, "] ")
	for _, loc := range issueRe.FindAllStringIndex(prose, -1) {
		if boundary(prose, loc[0], loc[1]) {
			r.IssueKeys = appendUnique(r.IssueKeys, prose[loc[0]:loc[1]])
		}
	}
	return r
}

var checkRe = regexp.MustCompile(`^[ \t]*(?:(?:[-+*]|[0-9]{1,9}[.)])[ \t]+)+\[([ xX])\](?:\s|$)`)

// Checklist counts the checkboxes in a text, outside of code.
func Checklist(md string) (total, done int) {
	for line := range strings.Lines(stripCode(md)) {
		if m := checkRe.FindStringSubmatch(unquote(line)); m != nil {
			total++
			if m[1] != " " {
				done++
			}
		}
	}
	return total, done
}

func appendUnique(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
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

// stripCode replaces fenced blocks and code spans with blanks.
func stripCode(md string) string {
	var out, para strings.Builder
	flush := func() {
		out.WriteString(stripSpans(para.String()))
		para.Reset()
	}
	fence := "" // the opening run while inside a fenced block
	for line := range strings.Lines(md) {
		body := unquote(line)
		if fence != "" {
			if run := fenceRun(body); strings.HasPrefix(run, fence) && strings.TrimSpace(body[strings.Index(body, run)+len(run):]) == "" {
				fence = ""
			}
			out.WriteByte('\n')
			continue
		}
		if run := fenceRun(body); run != "" && (run[0] == '~' || !strings.Contains(body[strings.Index(body, run)+len(run):], "`")) {
			flush()
			fence = run
			out.WriteByte('\n')
			continue
		}
		// Code spans never cross a paragraph, heading or list item.
		if blockStart.MatchString(body) {
			flush()
		}
		para.WriteString(line)
		if strings.TrimSpace(body) == "" || heading.MatchString(body) {
			flush()
		}
	}
	flush()
	return out.String()
}

var (
	quoteRe    = regexp.MustCompile(`^(?: {0,3}> ?)+`)
	listRe     = regexp.MustCompile(`^(?:[ \t]*(?:[-+*]|[0-9]{1,9}[.)])[ \t]+)+`)
	heading    = regexp.MustCompile(`^ {0,3}#{1,6}(?:\s|$)`)
	blockStart = regexp.MustCompile(`^(?: {0,3}#{1,6}(?:\s|$)|[ \t]*(?:[-+*]|[0-9]{1,9}[.)])[ \t]|[ \t]*\|)`)
)

// unquote removes block quote markers so that quoted fences are recognised.
func unquote(line string) string {
	return line[len(quoteRe.FindString(line)):]
}

// fenceRun returns the backtick or tilde run opening or closing a fence.
func fenceRun(line string) string {
	s := strings.TrimLeft(line[len(listRe.FindString(line)):], " \t")
	if s == "" || (s[0] != '`' && s[0] != '~') {
		return ""
	}
	n := 1
	for n < len(s) && s[n] == s[0] {
		n++
	}
	if n < 3 {
		return ""
	}
	return s[:n]
}

// stripSpans blanks code spans: a backtick run closed by a run of equal length.
func stripSpans(s string) string {
	var b strings.Builder
	run := func(i int) int {
		n := 0
		for i+n < len(s) && s[i+n] == '`' {
			n++
		}
		return n
	}
	for i := 0; i < len(s); {
		switch {
		case s[i] == '\\' && i+1 < len(s):
			b.WriteString(s[i : i+2])
			i += 2
		case s[i] == '`':
			n := run(i)
			end := -1
			for j := i + n; j < len(s); {
				if s[j] != '`' {
					j++
					continue
				}
				m := run(j)
				if m == n {
					end = j + m
					break
				}
				j += m
			}
			if end < 0 {
				b.WriteString(s[i : i+n])
				i += n
				continue
			}
			b.WriteByte(' ')
			i = end
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

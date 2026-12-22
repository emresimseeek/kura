package refs

import (
	"regexp"
	"strings"
	"unicode"
)

// Heading is a heading outside of code, lists and quotes.
type Heading struct {
	Level int
	// Text is the heading as readers see it, without marks.
	Text string
	// Address is what stands behind # in a link to it.
	Address string
	// First and End are its lines, End not included.
	First, End int
}

// Outline is a text cut into lines, with the headings among them.
type Outline struct {
	Lines    []string
	Headings []Heading
	// fences are the lines that open or close a code block.
	fences map[int]bool
}

var (
	atxRe       = regexp.MustCompile(`^(#{1,6})(?:[ \t]+(.*))?$`)
	atxEnd      = regexp.MustCompile(`(?:^|[ \t]+)#+$`)
	underlineRe = regexp.MustCompile(`^(?:=+|-+)$`)
	ruleRe      = regexp.MustCompile(`^(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$`)
	itemRe      = regexp.MustCompile(`^([-+*]|[0-9]{1,9}[.)])([ \t]+|$)`)
	linkRe      = regexp.MustCompile(`!?\[([^\[\]]*)\]\([^()\s]*(?:[ \t]+[^()]*)?\)`)
	escapeRe    = regexp.MustCompile("\\\\([!-/:-@\\[-`{-~])")
	emphasis    = strings.NewReplacer("*", "", "`", "", "~~", "", "__", "")
)

// NewOutline finds the headings of a Markdown text. It follows the block
// structure only as far as headings need: what belongs to a list or a quote is
// not looked into.
func NewOutline(md string) Outline {
	o := Outline{Lines: strings.Split(md, "\n"), fences: map[int]bool{}}
	used := addresses{}
	add := func(level int, source string, first, end int) {
		o.Headings = append(o.Headings, Heading{level, plain(source), used.of(source), first, end})
	}
	var para []string // the open paragraph outside of lists and quotes
	paraStart := 0
	list := -1    // the column where the text of the open list item starts
	lazy := false // a paragraph in a list or quote is open and goes on without marks
	fence, fenceAt := "", 0
	for i, line := range o.Lines {
		line = strings.TrimRight(line, " \t\r")
		indent, rest := indentation(line)
		blank := rest == ""
		if fence != "" && !blank && indent < fenceAt {
			fence = "" // the list item ended, and its code block with it
		}
		if fence != "" {
			if run, tail := fenceRun(rest); strings.HasPrefix(run, fence) && tail == "" && indent < fenceAt+4 {
				fence, o.fences[i] = "", true
			}
			continue
		}
		if blank {
			para, lazy = nil, false
			continue
		}
		inList := list >= 0 && indent >= list
		if !inList && indent >= 4 {
			// Code after a blank line, otherwise more of the paragraph.
			if para != nil {
				para = append(para, rest)
			}
			continue
		}
		if run, tail := fenceRun(rest); run != "" && (run[0] == '~' || !strings.Contains(tail, "`")) {
			fence, fenceAt, o.fences[i] = run, 0, true
			if inList {
				fenceAt = list
			} else {
				list = -1
			}
			para, lazy = nil, false
			continue
		}
		if inList {
			lazy = true
			continue
		}
		if m := atxRe.FindStringSubmatch(rest); m != nil {
			add(len(m[1]), atxEnd.ReplaceAllString(m[2], ""), i, i+1)
			para, lazy, list = nil, false, -1
			continue
		}
		if para != nil && underlineRe.MatchString(rest) {
			level := 1
			if rest[0] == '-' {
				level = 2
			}
			add(level, strings.Join(para, " "), paraStart, i+1)
			para = nil
			continue
		}
		if ruleRe.MatchString(rest) {
			para, lazy, list = nil, false, -1
			continue
		}
		if rest[0] == '>' {
			para, lazy, list = nil, true, -1
			continue
		}
		// Inside a paragraph, a list starts only with a bullet or 1 and with text.
		if m := itemRe.FindStringSubmatch(rest); m != nil && (para == nil || (len(m[0]) < len(rest) && (len(m[1]) == 1 || m[1][:len(m[1])-1] == "1"))) {
			width, _ := indentation(m[2])
			if width == 0 || width > 4 {
				width = 1
			}
			para, lazy, list = nil, true, indent+len(m[1])+width
			// The item can start with a code block.
			if run, tail := fenceRun(rest[len(m[0]):]); run != "" && (run[0] == '~' || !strings.Contains(tail, "`")) {
				fence, fenceAt, lazy, o.fences[i] = run, list, false, true
			}
			continue
		}
		if lazy {
			continue
		}
		if list = -1; para == nil {
			paraStart = i
		}
		para = append(para, rest)
	}
	return o
}

// indentation returns the width of the space before a line, and the line
// without it.
func indentation(line string) (width int, rest string) {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			width++
		case '\t':
			width += 4 - width%4
		default:
			return width, line[i:]
		}
	}
	return width, ""
}

// plain removes the marks of links, code and emphasis.
func plain(text string) string {
	text = linkRe.ReplaceAllString(text, "$1")
	text = emphasis.Replace(escapeRe.ReplaceAllString(text, "$1"))
	return strings.Join(strings.Fields(text), " ")
}

var (
	fileRe = regexp.MustCompile(`/api/v1/files/[A-Za-z0-9-]+`)
	markRe = regexp.MustCompile(`^(?:(?:[-+*]|[0-9]{1,9}[.)])(?:[ \t]+|$))*(?:\[[ xX]?\](?:[ \t]+|$))?`)
	// These depend on how an editor writes the same text.
	formRe = regexp.MustCompile("[\\s\\\\*_`]+")
)

// Statement is a line in the form in which it is compared with others: without
// list marks, checkboxes, spaces, signs of formatting and the IDs of files. It
// is empty for a line that says nothing, because no letter or digit is left.
func Statement(line string) string {
	line = strings.TrimSpace(line)
	line = fileRe.ReplaceAllString(line[len(markRe.FindString(line)):], "/files")
	if strings.IndexFunc(line, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) < 0 {
		return ""
	}
	return formRe.ReplaceAllString(line, "")
}

// Statements calls yield for the lines from first to end, without headings and
// the marks of code blocks, that say something.
func (o Outline) Statements(first, end int) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		next := 0
		for i := first; i < end; i++ {
			for next < len(o.Headings) && o.Headings[next].End <= i {
				next++
			}
			if o.fences[i] || (next < len(o.Headings) && i >= o.Headings[next].First) {
				continue
			}
			if s := Statement(o.Lines[i]); s != "" && !yield(s) {
				return
			}
		}
	}
}

// ReadHeading takes a heading as somebody names it: by its text, or by its line
// with the marks before it, which also say the level. Without them it is 0.
func ReadHeading(name string) (level int, text string) {
	name = strings.TrimSpace(name)
	if m := atxRe.FindStringSubmatch(name); m != nil && m[2] != "" {
		return len(m[1]), plain(atxEnd.ReplaceAllString(m[2], ""))
	}
	return 0, plain(name)
}

// End returns the line where the section of a heading ends: at the next one that
// is not below it.
func (o Outline) End(heading int) int {
	for _, next := range o.Headings[heading+1:] {
		if next.Level <= o.Headings[heading].Level {
			return next.First
		}
	}
	return len(o.Lines)
}

package refs

import (
	"html"
	"regexp"
	"slices"
	"strings"
)

// Places of links and comments in a Markdown text. They are those of the original, so
// that a target can be changed or a comment cut out while everything else stays as it is.

// Span is a part of a text, as places of bytes.
type Span struct{ From, To int }

// Of returns the part of the text that the span was found in.
func (s Span) Of(md string) string { return md[s.From:s.To] }

type LinkKind int

const (
	WordsLink    LinkKind = iota // [words](target)
	PictureLink                  // ![words](target)
	Definition                   // [words]: target, for links such as [words]
	BracketsLink                 // <target>, without words
)

type Link struct {
	Kind LinkKind
	// Span is all of the link, with its title. Target is without < and >.
	Span
	Words, Target Span
}

// Address returns the target without backslash escapes and character references.
func (l Link) Address(md string) string {
	return escapedRe.ReplaceAllStringFunc(l.Target.Of(md), func(s string) string {
		if s[0] == '\\' {
			return s[1:]
		}
		return html.UnescapeString(s)
	})
}

var (
	escapedRe = regexp.MustCompile("(?i)\\\\[!-/:-@\\[-`{-~]|&(?:#[0-9]{1,7}|#x[0-9a-f]{1,6}|[a-z][a-z0-9]{1,31});")
	// The web app reads a definition in the same way, in blocks.ts. One that begins with ^ is a footnote.
	linkDefinitionRe = regexp.MustCompile(`^ {0,3}\[((?:\\.|[^\[\]\\^])(?:\\.|[^\[\]\\])*)\]:[ \t]*(?:<([^<>]*)>|([^\s<]\S*))` +
		`(?:[ \t]+(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\((?:\\.|[^()\\])*\)))?[ \t]*$`)
	addressRe = regexp.MustCompile(`^<([A-Za-z][A-Za-z0-9+.-]{1,31}:[^\s<>]*)>`)
)

// maxParentheses is how many can be open in a target, as in the web app.
const maxParentheses = 32

// Links returns the links of a text in the order in which they begin, also those in
// comments but not those in code. A picture can be in the words of a link. Bare
// addresses and links such as [words] or [words][name], whose target is in a
// definition, are left out.
func Links(md string) []Link {
	var out []Link
	at := 0
	eachBlock(md, func(line string) string {
		at += len(line)
		return ""
	}, func(text string) string {
		out = append(out, linksIn(text, at)...)
		at += len(text)
		return ""
	}, nil)
	return out
}

// Retarget changes the targets of links. change gets each with its address and returns
// the new target, or false for one that stays. A new target is taken as it is, so its
// spaces and brackets have to be percent-encoded. It then needs no < and > around it, and
// they are dropped, because Parse does not know links with them.
func Retarget(md string, change func(l Link, address string) (string, bool)) string {
	var out strings.Builder
	at := 0
	links := Links(md)
	slices.SortFunc(links, func(a, b Link) int { return a.Target.From - b.Target.From })
	for _, l := range links {
		if target, ok := change(l, l.Address(md)); ok {
			from, to := l.Target.From, l.Target.To
			if l.Kind != BracketsLink && to < len(md) && md[to] == '>' && md[from-1] == '<' && target != "" && !strings.ContainsAny(target, " \t\n()<>\\") {
				from, to = from-1, to+1
			}
			out.WriteString(md[at:from] + target)
			at = to
		}
	}
	return out.String() + md[at:]
}

// linksIn finds the links of a paragraph, heading or list item that begins at a place
// of the whole text.
func linksIn(text string, start int) []Link {
	var out []Link
	found := func(kind LinkKind, whole, words, target Span) {
		for _, s := range []*Span{&whole, &words, &target} {
			s.From, s.To = s.From+start, s.To+start
		}
		out = append(out, Link{kind, whole, words, target})
	}

	// Definitions stand at its beginning, one on each line.
	i := 0
	for line := range strings.Lines(text) {
		from := i + len(quoteRe.FindString(line))
		if i == 0 {
			from += len(listRe.FindString(line[from:]))
		}
		m := linkDefinitionRe.FindStringSubmatchIndex(strings.TrimRight(text[from:i+len(line)], "\r\n"))
		if m == nil {
			break
		}
		target := Span{m[4], m[5]}
		if m[4] < 0 {
			target = Span{m[6], m[7]}
		}
		begin := strings.IndexByte(text[from:], '[')
		found(Definition, Span{from + begin, from + m[1]}, Span{from + m[2], from + m[3]}, Span{from + target.From, from + target.To})
		i += len(line)
	}

	type bracket struct {
		at      int
		picture bool
	}
	var open []bracket
	// There is no link around another one, so the brackets below this number open none.
	closed := 0
	code := newSpans(text)
	titles := ends{}
	for i < len(text) {
		switch c := text[i]; {
		case escaped(text, i):
			i += 2
		case c == '`':
			i, _ = code.end(i)
		case c == '<':
			m := addressRe.FindStringSubmatchIndex(text[i:])
			if m == nil {
				i++
				continue
			}
			found(BracketsLink, Span{i, i + m[1]}, Span{i + 1, i + 1}, Span{i + m[2], i + m[3]})
			i += m[1]
		case c == '!' && strings.HasPrefix(text[i:], "!["):
			open = append(open, bracket{i, true})
			i += 2
		case c == '[':
			open = append(open, bracket{i, false})
			i++
		case c == ']' && len(open) > 0:
			last := len(open) - 1
			from := open[last]
			allowed := from.picture || last >= closed
			open, closed = open[:last], min(closed, last)
			i++
			if !allowed || i == len(text) || text[i] != '(' {
				continue
			}
			target, end, ok := titles.target(text, i+1)
			if !ok {
				continue
			}
			kind, words := WordsLink, Span{from.at + 1, i - 1}
			if from.picture {
				kind, words.From = PictureLink, from.at+2
			} else {
				closed = len(open)
			}
			found(kind, Span{from.at, end}, words, target)
			i = end
		default:
			i++
		}
	}
	slices.SortFunc(out, func(a, b Link) int { return a.From - b.From })
	return out
}

// escaped reports whether a backslash takes the meaning from the sign behind it.
func escaped(s string, i int) bool {
	return s[i] == '\\' && i+1 < len(s) && strings.IndexByte(punctuation, s[i+1]) >= 0
}

// ends holds for a sign from where on a text has no more of it that could end a title,
// so that this is found out once.
type ends map[byte]bool

// target reads the target and the title behind "](". end is behind the ")".
func (none ends) target(s string, i int) (target Span, end int, ok bool) {
	space := func() {
		for i < len(s) && strings.IndexByte(" \t\r\n", s[i]) >= 0 {
			i++
		}
	}
	space()
	if i < len(s) && s[i] == '<' {
		i++
		target.From = i
		for ; i < len(s) && s[i] != '>'; i++ {
			if s[i] == '<' || s[i] == '\n' {
				return target, 0, false
			}
			if escaped(s, i) {
				i++
			}
		}
		target.To = i
		i++
	} else {
		target.From = i
		depth := 0
		for ; i < len(s) && s[i] > ' '; i++ {
			if escaped(s, i) {
				i++
				continue
			}
			if s[i] == '(' {
				depth++
			} else if s[i] == ')' {
				if depth == 0 {
					break
				}
				depth--
			}
			if depth > maxParentheses {
				return target, 0, false
			}
		}
		if depth > 0 {
			return target, 0, false
		}
		target.To = i
	}
	before := i
	space()
	if i > before && i < len(s) && strings.IndexByte(`"'(`, s[i]) >= 0 {
		first, last := s[i], s[i]
		if first == '(' {
			last = ')'
		}
		if none[last] {
			return target, 0, false
		}
		for i++; i < len(s) && s[i] != last; i++ {
			if escaped(s, i) {
				i++
			} else if s[i] == '(' && first == '(' {
				return target, 0, false
			}
		}
		if i >= len(s) {
			none[last] = true
			return target, 0, false
		}
		i++
		space()
	}
	if i >= len(s) || s[i] != ')' {
		return target, 0, false
	}
	return target, i + 1, true
}

// Comments returns the comments in HTML that stand outside of code. One that begins a
// line and has no end goes on to the end of the text or the quote. Whoever forgot the end
// did not want it to be read.
func Comments(md string) []Span {
	var out []Span
	at := 0
	eachBlock(md, func(line string) string {
		at += len(line)
		return ""
	}, func(text string) string {
		code := newSpans(text)
		none := false
		for i := 0; i < len(text); {
			switch {
			case escaped(text, i):
				i += 2
			case text[i] == '`':
				i, _ = code.end(i)
			case !none && strings.HasPrefix(text[i:], "<!--"):
				from, n := i, strings.Index(text[i+4:], "-->")
				if n < 0 {
					none = true
					continue
				}
				i += 4 + n + 3
				out = append(out, Span{at + from, at + i})
			default:
				i++
			}
		}
		at += len(text)
		return ""
	}, func(block string) string {
		for i := 0; ; {
			from := strings.Index(block[i:], "<!--")
			if from < 0 {
				break
			}
			from += i
			i = len(block)
			if n := strings.Index(block[from+4:], "-->"); n >= 0 {
				i = from + 4 + n + 3
			}
			out = append(out, Span{at + from, at + i})
		}
		at += len(block)
		return ""
	})
	return out
}

// WithoutComments cuts the comments out of a text.
func WithoutComments(md string) string {
	var out strings.Builder
	at := 0
	for _, c := range Comments(md) {
		out.WriteString(md[at:c.From])
		at = c.To
	}
	return out.String() + md[at:]
}

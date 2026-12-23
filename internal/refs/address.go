package refs

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The address of a heading is what stands behind # in a link to it. It is that
// of GitHub: small letters, "-" for each space and no other signs. The web app
// has the same rule in outline.ts, and testdata/headings.json holds both to it.

const (
	// literal stands for an underscore that is text and not a mark.
	literal = '\uE000'
	// sign stands for any other sign that is text.
	sign = '\uE001'
)

var (
	targetRe = regexp.MustCompile(`!?\[([^\[\]]*)\]\((?:[^()]|\([^()]*\))*\)`)
	tagRe    = regexp.MustCompile(`</?[A-Za-z][A-Za-z0-9-]*(?:\s[^<>]*)?/?>|<!--.*?-->`)
)

// addresses gives the headings of one text their addresses.
type addresses map[string]int

// of returns the address of the next heading, from its Markdown. One without a
// letter or digit is called "section", and an equal one gets a number.
func (used addresses) of(source string) string {
	var b strings.Builder
	for _, r := range strings.Join(strings.Fields(readable(source)), " ") {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == literal:
			b.WriteByte('_')
		case r == '-' || unicode.In(r, unicode.L, unicode.M, unicode.Nd, unicode.Pc):
			b.WriteRune(unicode.ToLower(r))
		}
	}
	name := b.String()
	if strings.Trim(name, "-") == "" {
		name = "section"
	}
	out := name
	for {
		if _, taken := used[out]; !taken {
			break
		}
		used[name]++
		out = name + "-" + strconv.Itoa(used[name])
	}
	used[out] = 0
	return out
}

// readable returns the text of a line of Markdown without its marks. Signs that
// have no place in an address may be others.
func readable(source string) string {
	source = plainSigns(source)
	// A picture in a link is one in the other. More are not worth the time that a
	// hostile text with thousands of them takes.
	for range 3 {
		source = targetRe.ReplaceAllString(source, "$1")
	}
	return html.UnescapeString(withoutUnderlines(tagRe.ReplaceAllString(source, "")))
}

// plainSigns resolves code and escapes: what stands there is no markup.
func plainSigns(s string) string {
	var b strings.Builder
	plain := func(text string) {
		for _, r := range text {
			switch {
			case r == '_':
				b.WriteRune(literal)
			case r > unicode.MaxASCII || r == '-' || r == ' ' || r == '\t' || unicode.IsLetter(r) || unicode.IsDigit(r):
				b.WriteRune(r)
			default:
				b.WriteRune(sign)
			}
		}
	}
	text := func(text string) {
		for i := 0; i < len(text); i++ {
			switch {
			case text[i] == '\\' && i+1 < len(text) && strings.IndexByte(punctuation, text[i+1]) >= 0:
				i++
				plain(text[i : i+1])
			case text[i] == '`':
				b.WriteRune(sign) // It is never closed.
			default:
				b.WriteByte(text[i])
			}
		}
	}
	start := 0
	eachSpan(s, func(from, to int) {
		text(s[start:from])
		start = to
		code := strings.Trim(s[from:to], "`")
		// One space on both sides only parts the code from its marks.
		if strings.HasPrefix(code, " ") && strings.HasSuffix(code, " ") && strings.TrimSpace(code) != "" {
			code = code[1 : len(code)-1]
		}
		plain(code)
	})
	text(s[start:])
	return b.String()
}

// withoutUnderlines removes the underscores that stand for emphasis: pairs
// around words, never inside of one.
func withoutUnderlines(s string) string {
	type run struct{ start, end int }
	var open, marks []run
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == literal }
	for i := 0; i < len(s); {
		if s[i] != '_' {
			i++
			continue
		}
		r := run{i, i + len(s[i:]) - len(strings.TrimLeft(s[i:], "_"))}
		before, a := utf8.DecodeLastRuneInString(s[:r.start])
		after, z := utf8.DecodeRuneInString(s[r.end:])
		i = r.end
		if last := len(open) - 1; a > 0 && !unicode.IsSpace(before) && !(z > 0 && inWord(after)) && last >= 0 && open[last].end-open[last].start == r.end-r.start {
			marks = append(marks, open[last], r)
			open = open[:last]
		} else if z > 0 && !unicode.IsSpace(after) && !(a > 0 && inWord(before)) {
			open = append(open, r)
		}
	}
	out := []byte(s)
	for _, r := range marks {
		for i := r.start; i < r.end; i++ {
			out[i] = '*' // left out like any other sign
		}
	}
	return string(out)
}

package service

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/refs"
)

// TextChange changes parts of a text instead of sending all of it. All of it
// applies or nothing does.
type TextChange struct {
	Edits   []TextEdit
	Section *TextSection
}

// TextEdit puts New in the place of Old, which must stand in the text once. All
// edits of a change look at the text as it was before.
type TextEdit struct{ Old, New string }

// TextSection is what stands below a heading, smaller headings included. On a
// change the heading itself stays.
type TextSection struct {
	Heading string `json:"heading"`
	Text    string `json:"text"`
}

const (
	maxEdits = 100
	// maxPlaces is how many places of a passage are looked for.
	maxPlaces = 20
	// maxNamed is how many headings a refusal names.
	maxNamed = 10
)

// change returns the new text for a request, or nil when it changes no text.
// whole is the full text that came with it, and name what that is called. title
// is the one above the text.
func (c TextChange) change(old, title, name string, whole *string, revision *int64, current int64) (*string, error) {
	given := 0
	for _, is := range []bool{whole != nil, len(c.Edits) > 0, c.Section != nil} {
		if is {
			given++
		}
	}
	if given > 1 {
		return nil, invalid("Give only one of " + name + ", edits and section")
	}
	if len(c.Edits) == 0 && c.Section == nil {
		return whole, nil
	}
	// Known before the passages are looked for, which others may have changed.
	if revision != nil && *revision != current {
		return nil, errStale
	}
	old, err := body(old)
	if err != nil {
		return nil, err
	}
	var out string
	if c.Section != nil {
		out, err = replaceSection(old, title, *c.Section)
	} else {
		out, err = applyEdits(old, c.Edits)
	}
	return &out, err
}

// applyEdits makes all edits or none.
func applyEdits(text string, edits []TextEdit) (string, error) {
	if len(edits) > maxEdits {
		return "", invalid(fmt.Sprintf("Give at most %d edits", maxEdits))
	}
	type place struct {
		start, end, n int
		new           string
	}
	places := make([]place, len(edits))
	for i, e := range edits {
		n := i + 1
		old, now := strings.ReplaceAll(e.Old, "\r\n", "\n"), strings.ReplaceAll(e.New, "\r\n", "\n")
		switch at := placesOf(text, old); {
		case old == "":
			return "", invalid(fmt.Sprintf("Edit %d has no old passage. Nothing was changed", n))
		case old == now:
			return "", invalid(fmt.Sprintf("The old and the new passage of edit %d are the same. Nothing was changed", n))
		case len(at) == 0:
			return "", invalid(fmt.Sprintf("The old passage of edit %d is not in the text (0 matches). It must be the same to the letter, with marks and line breaks. %s. Nothing was changed", n, nearby(text, old)))
		case len(at) > 1:
			many := fmt.Sprint(len(at))
			if len(at) == maxPlaces {
				many = fmt.Sprintf("at least %d", maxPlaces)
			}
			return "", invalid(fmt.Sprintf("The old passage of edit %d has %s matches, %s. Take more of the text around the one you mean. Nothing was changed", n, many, under(text, at)))
		default:
			places[i] = place{at[0], at[0] + len(old), n, now}
		}
	}
	slices.SortFunc(places, func(a, b place) int { return cmp.Compare(a.start, b.start) })
	var out strings.Builder
	last := 0
	for i, p := range places {
		if i > 0 && p.start < last {
			a, b := places[i-1].n, p.n
			return "", invalid(fmt.Sprintf("Edits %d and %d overlap. Put them together into one. Nothing was changed", min(a, b), max(a, b)))
		}
		out.WriteString(text[last:p.start])
		out.WriteString(p.new)
		last = p.end
	}
	out.WriteString(text[last:])
	return out.String(), nil
}

// placesOf returns where a passage begins, at most maxPlaces times. Places that
// overlap count too, because each of them could be meant.
func placesOf(text, passage string) (at []int) {
	if passage == "" {
		return nil
	}
	for from := 0; len(at) < maxPlaces; {
		i := strings.Index(text[from:], passage)
		if i < 0 {
			break
		}
		at = append(at, from+i)
		from += i + 1
	}
	return at
}

// nearby helps to find a passage that is not in the text: where its first line
// stands that is there, or else which headings there are.
func nearby(text, passage string) string {
	for l := range strings.Lines(passage) {
		if l = strings.TrimSpace(l); refs.Statement(l) == "" || len(l) < 4 {
			continue
		}
		if at := placesOf(text, l); len(at) > 0 {
			return "But " + shortName(l) + " stands " + under(text, at)
		}
	}
	return headingsOf(refs.NewOutline(text), "")
}

// under says below which headings places of the text are.
func under(text string, at []int) string {
	o := refs.NewOutline(text)
	var names []string
	for _, pos := range at {
		row := strings.Count(text[:pos], "\n")
		name := "before the first heading"
		if len(o.Headings) == 0 {
			name = "in a text without headings"
		}
		for _, h := range o.Headings {
			if h.First > row {
				break
			}
			name = "under " + headingLine(h)
		}
		names = append(names, name)
	}
	return someOf(names)
}

func headingLine(h refs.Heading) string {
	return shortName(strings.Repeat("#", h.Level) + " " + h.Text)
}

// shortName puts a piece of a text into a message.
func shortName(value string) string {
	r := []rune(value)
	if len(r) > 80 {
		value = string(r[:80]) + "…"
	}
	return QuoteName(value)
}

// someOf joins names without repeats, and leaves out what is too much to read.
func someOf(names []string) string {
	seen := make(map[string]struct{}, min(len(names), maxNamed))
	out := make([]string, 0, min(len(names), maxNamed)+1)
	more := 0
	for _, n := range names {
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		if len(out) < maxNamed {
			out = append(out, n)
		} else {
			more++
		}
	}
	if more > 0 {
		out = append(out, fmt.Sprintf("%d more", more))
	}
	return strings.Join(out, ", ")
}

// Sections

// sectionsIn lists the headings that begin a section, by their number. The
// title of a text repeated as a heading over all of it begins none: who names
// it would replace the whole text.
func sectionsIn(o refs.Outline, title string) (out []int) {
	for i, h := range o.Headings {
		if h.Text == "" {
			continue
		}
		if i == 0 && typeKey(h.Text) == typeKey(title) && o.End(0) == len(o.Lines) && blankLines(o.Lines[:h.First]) == h.First {
			continue
		}
		out = append(out, i)
	}
	return out
}

func headingsOf(o refs.Outline, title string) string {
	return headingsOfIn(o, sectionsIn(o, title))
}

func headingsOfIn(o refs.Outline, sections []int) string {
	if len(sections) == 0 {
		return "The text has no sections"
	}
	seen := make(map[string]struct{}, min(len(sections), maxNamed))
	out := make([]string, 0, min(len(sections), maxNamed)+1)
	more := 0
	for _, i := range sections {
		name := headingLine(o.Headings[i])
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		if len(out) < maxNamed {
			out = append(out, name)
		} else {
			more++
		}
	}
	if more > 0 {
		out = append(out, fmt.Sprintf("%d more", more))
	}
	return "The headings are " + strings.Join(out, ", ")
}

// parentsFor returns, for each strictly increasing index in targets, the
// nearest preceding heading index with a lower level, or -1 when there is none.
func parentsFor(headings []refs.Heading, targets []int) []int {
	out := make([]int, len(targets))
	var stack [7]int
	for l := range stack {
		stack[l] = -1
	}
	next := 0
	for i, h := range headings {
		if next == len(targets) {
			break
		}
		if i == targets[next] {
			parent := -1
			for l := h.Level - 1; l >= 1; l-- {
				if stack[l] >= 0 {
					parent = stack[l]
					break
				}
			}
			out[next] = parent
			next++
		}
		stack[h.Level] = i
		for l := h.Level + 1; l < len(stack); l++ {
			stack[l] = -1
		}
	}
	return out
}

func headingUnique(o refs.Outline, sections []int, level int, text string) bool {
	matches := 0
	for _, i := range sections {
		h := o.Headings[i]
		if h.Level == level && h.Text == text {
			matches++
			if matches > 1 {
				return false
			}
		}
	}
	return matches == 1
}

// findSection returns the number of the one heading that name means: its text,
// or its address, which tells equal headings apart. With a # before it a name is
// an address first. Without one it is a text first, because the address of the
// first of several is often the text of all.
func findSection(o refs.Outline, title, name string) (int, error) {
	return findSectionIn(o, sectionsIn(o, title), title, name)
}

func findSectionIn(o refs.Outline, sections []int, title, name string) (int, error) {
	level, text := refs.ReadHeading(name)
	if text == "" {
		return 0, invalid("Give the heading of the section")
	}
	wantKey := typeKey(text)
	var same, alike []int
	for _, i := range sections {
		h := o.Headings[i]
		if level != 0 && h.Level != level {
			continue
		}
		if h.Text == text {
			same = append(same, i)
		} else if len(same) == 0 && typeKey(h.Text) == wantKey {
			alike = append(alike, i)
		}
	}
	if len(same) == 0 {
		same = alike
	}
	address, marked := strings.CutPrefix(strings.TrimSpace(name), "#")
	if level == 0 && (marked || len(same) == 0) {
		for _, i := range sections {
			if o.Headings[i].Address == address {
				return i, nil
			}
		}
	}
	switch len(same) {
	case 0:
		message := "No section has the heading " + shortName(name) + " (0 matches). "
		if wantKey == typeKey(title) {
			message += "The title is not a section. "
		}
		return 0, invalid(message + headingsOfIn(o, sections))
	case 1:
		return same[0], nil
	}
	shown := same[:min(len(same), maxNamed)]
	parents := parentsFor(o.Headings, shown)
	places := make([]string, len(shown), len(shown)+1)
	for n, i := range shown {
		h := o.Headings[i]
		place := fmt.Sprintf("%s in line %d", headingLine(h), h.First+1)
		if p := parents[n]; p >= 0 {
			place += " under " + headingLine(o.Headings[p])
		}
		places[n] = place + " as #" + h.Address
	}
	if more := len(same) - len(shown); more > 0 {
		places = append(places, fmt.Sprintf("%d more", more))
	}
	return 0, invalid(fmt.Sprintf("%d sections have the heading %s: %s. Name the one you mean by its address, such as #%s", len(same), shortName(name), strings.Join(places, ", "), o.Headings[same[len(same)-1]].Address))
}

// blankLines counts the lines without text at the start.
func blankLines(lines []string) int {
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			return i
		}
	}
	return len(lines)
}

// trimLines leaves out the lines without text at the start and end. It returns
// how many there were at the end.
func trimLines(lines []string) (inner []string, after int) {
	inner = lines[blankLines(lines):]
	for len(inner) > 0 && strings.TrimSpace(inner[len(inner)-1]) == "" {
		inner = inner[:len(inner)-1]
		after++
	}
	return inner, after
}

func readSection(text, title, heading string) (TextSection, error) {
	o := refs.NewOutline(strings.ReplaceAll(text, "\r\n", "\n"))
	sections := sectionsIn(o, title)
	i, err := findSectionIn(o, sections, title, heading)
	if err != nil {
		return TextSection{}, err
	}
	h := o.Headings[i]
	inner, _ := trimLines(o.Lines[h.End:o.End(i)])
	name := strings.Repeat("#", h.Level) + " " + h.Text
	if level, text := refs.ReadHeading(name); level != h.Level || text != h.Text || !headingUnique(o, sections, level, text) {
		// One of several with this text, or changed when re-read. What is read can be given back to write it.
		name = "#" + h.Address
	}
	return TextSection{name, strings.Join(inner, "\n")}, nil
}

func replaceSection(text, title string, in TextSection) (string, error) {
	o := refs.NewOutline(text)
	i, err := findSection(o, title, in.Heading)
	if err != nil {
		return "", err
	}
	h, end := o.Headings[i], o.End(i)
	fresh := refs.NewOutline(strings.ReplaceAll(in.Text, "\r\n", "\n"))
	if len(fresh.Headings) > 0 {
		// Many send the heading along, which would then stand there twice.
		first := fresh.Headings[0]
		if first.Level == h.Level && typeKey(first.Text) == typeKey(h.Text) && blankLines(fresh.Lines) == first.First {
			fresh = refs.NewOutline(strings.Join(fresh.Lines[first.End:], "\n"))
		}
	}
	for _, below := range fresh.Headings {
		if below.Level <= h.Level && below.Fold == 0 {
			return "", invalid(fmt.Sprintf("The new text has the heading %s, which would end the section %s. Use smaller headings in it, or edits to add another section. Nothing was changed", headingLine(below), headingLine(h)))
		}
	}
	was, after := trimLines(o.Lines[h.End:end])
	now, _ := trimLines(fresh.Lines)
	if slices.Equal(was, now) {
		return text, nil
	}
	// The space around the old text stays, but what follows must stay apart.
	before := len(o.Lines[h.End:end]) - len(was) - after
	if len(was) == 0 {
		before, after = 1, min(blankLines(o.Lines[h.End:end]), 1)
	}
	if end < len(o.Lines) {
		after = max(after, 1)
	}
	lines := slices.Clone(o.Lines[:h.End])
	if len(now) > 0 {
		lines = append(append(lines, make([]string, before)...), now...)
	}
	lines = append(lines, make([]string, after)...)
	next := len(lines)
	lines = append(lines, o.Lines[end:]...)
	out := strings.Join(lines, "\n")
	if end < len(o.Lines) {
		check := refs.NewOutline(out)
		at := slices.IndexFunc(check.Headings, func(now refs.Heading) bool { return now.First == h.First })
		if at < 0 || check.End(at) != next {
			return "", invalid("The new text leaves a code block open or has HTML that would change what comes after the section. Nothing was changed")
		}
	}
	return out, nil
}

// Section returns one section of the text of a page.
func (p PageDetail) Section(heading string) (TextSection, error) {
	if p.Kind == pageKindHTML {
		return HTMLSection(p.Body, heading)
	}
	return readSection(p.Body, p.Title, heading)
}

// Outline lists the headings of a page with the marks of their level.
func (p PageDetail) Outline() []string {
	if p.Kind == pageKindHTML {
		return HTMLOutline(p.Body)
	}
	o := refs.NewOutline(p.Body)
	out := []string{}
	for _, i := range sectionsIn(o, p.Title) {
		out = append(out, strings.Repeat("#", o.Headings[i].Level)+" "+o.Headings[i].Text)
	}
	return out
}

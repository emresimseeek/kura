package service

import (
	"html"
	"math/bits"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

// TextPart is a piece of a text. Match says that it is a word that was found.
// Parts instead of markup, because the text itself may hold any markup.
type TextPart struct {
	Text  string `json:"text"`
	Match bool   `json:"match,omitempty"`
}

// maxPassage is the length of a passage in characters.
const maxPassage = 160

// foundWord is a word of a text, by its bytes, with the words of the search
// that it starts with, one bit for each.
type foundWord struct {
	start, end int
	words      uint
}

type searchGroup []store.SearchTerm

func prefixGroups(words []string) []searchGroup {
	groups := make([]searchGroup, len(words))
	for i, w := range words {
		groups[i] = searchGroup{{Word: w, Prefix: true}}
	}
	return groups
}

// findWords finds the words of text that start with one of words, by the same
// rules as the index.
func findWords(text string, words []string) []foundWord {
	return findGroups(text, prefixGroups(words))
}

// findGroups finds the words of text that match any group of exact or prefix
// terms, setting one bit per matched group index.
func findGroups(text string, groups []searchGroup) []foundWord {
	var out []foundWord
	store.EachWord(text, func(word []byte, start, end int) {
		var of uint
		for i, g := range groups {
			for _, t := range g {
				if t.Prefix {
					if len(t.Word) <= len(word) && string(word[:len(t.Word)]) == t.Word {
						of |= 1 << i
						break
					}
				} else if string(word) == t.Word {
					of |= 1 << i
					break
				}
			}
		}
		if of != 0 {
			out = append(out, foundWord{start, end, of})
		}
	})
	return out
}

// distinct counts the words of the search in found.
func distinct(found []foundWord) int {
	var all uint
	for _, f := range found {
		all |= f.words
	}
	return bits.OnesCount(all)
}

// markWords returns text[start:end] in parts, with "…" where a sentence was cut.
func markWords(text string, start, end int, found []foundWord) []TextPart {
	var out []TextPart
	at := start
	for _, f := range found {
		from, to := max(f.start, at), min(f.end, end)
		if from >= to {
			continue
		}
		if from > at {
			out = append(out, TextPart{Text: text[at:from]})
		}
		out = append(out, TextPart{Text: text[from:to], Match: true})
		at = to
	}
	if at < end {
		out = append(out, TextPart{Text: text[at:end]})
	}
	return out
}

// passage returns the sentence of a Markdown text that has the most words of
// the search, the first one of several. It returns nil below least words.
func passage(text string, words []string, least int) []TextPart {
	return passageGroups(text, prefixGroups(words), least)
}

func passageGroups(text string, groups []searchGroup, least int) []TextPart {
	var out []TextPart
	most := least - 1
	eachBlock(text, func(block string, code bool) bool {
		if distinct(findGroups(block, groups)) <= most {
			return true
		}
		shown := plain(block, code)
		found := findGroups(shown, groups)
		if len(found) == 0 {
			// It stands in what is not shown, such as the address of a link.
			shown = oneLine(block)
			found = findGroups(shown, groups)
		}
		first, last, n := densest(found)
		if n <= most {
			return true
		}
		most = n
		out = sentence(shown, first, last, found)
		return most < len(groups)
	})
	return out
}

// densest finds the shortest stretch with the most words of the search that
// fits into a passage, and how many these are.
func densest(found []foundWord) (start, end, most int) {
	for i, first := range found {
		var all uint
		to := first.end
		for _, f := range found[i:] {
			if all != 0 && f.end-first.start > maxPassage {
				break
			}
			if all|f.words != all {
				all |= f.words
				to = f.end
			}
		}
		n := bits.OnesCount(all)
		if n > most || n == most && n > 1 && to-first.start < end-start {
			start, end, most = first.start, to, n
		}
	}
	return start, end, most
}

// sentence returns the sentences around text[start:end]. Where they are too
// long it cuts them between words.
func sentence(text string, start, end int, found []foundWord) []TextPart {
	from, to := 0, len(text)
	for i := range len(text) {
		if text[i] != ' ' || !endsSentence(text[:i], text[i+1:]) {
			continue
		}
		if i < start {
			from = i + 1
		} else if i >= end {
			to = i
			break
		}
	}
	left, right := from, to
	if utf8.RuneCountInString(text[from:to]) > maxPassage {
		end = min(end, start+firstRunes(text[start:end], maxPassage))
		room := maxPassage - utf8.RuneCountInString(text[start:end])
		before, after := utf8.RuneCountInString(text[from:start]), utf8.RuneCountInString(text[end:to])
		before = min(before, max(room/3, room-after))
		after = min(after, room-before)
		left = from + firstRunes(text[from:start], utf8.RuneCountInString(text[from:start])-before)
		right = end + firstRunes(text[end:to], after)
		if left > from && text[left-1] != ' ' {
			left += strings.IndexByte(text[left:start], ' ') + 1
		}
		if right < to && text[right] != ' ' {
			if i := strings.LastIndexByte(text[end:right], ' '); i >= 0 {
				right = end + i
			}
		}
	}
	parts := markWords(text, left, right, found)
	if left > from {
		parts = append([]TextPart{{Text: "…"}}, parts...)
		if len(parts) > 1 && !parts[1].Match {
			parts[1].Text = "…" + parts[1].Text
			parts = parts[1:]
		}
	}
	if right < to {
		if last := &parts[len(parts)-1]; !last.Match {
			last.Text += "…"
		} else {
			parts = append(parts, TextPart{Text: "…"})
		}
	}
	return parts
}

// endsSentence tells whether a sentence ends between two words.
func endsSentence(before, after string) bool {
	before = strings.TrimRight(before, `"')]»”’`)
	if !strings.HasSuffix(before, ".") && !strings.HasSuffix(before, "!") && !strings.HasSuffix(before, "?") && !strings.HasSuffix(before, "…") {
		return false
	}
	next, _ := utf8.DecodeRuneInString(after)
	return !unicode.IsLower(next)
}

// firstRunes returns how many bytes the first n characters of s have.
func firstRunes(s string, n int) int {
	for i := range s {
		if n <= 0 {
			return i
		}
		n--
	}
	return len(s)
}

// eachBlock calls yield with each paragraph, heading, list item, table row and
// line of code in a Markdown text until it returns false.
func eachBlock(text string, yield func(block string, code bool) bool) {
	// Where the paragraph began that is being read, or -1, and what closes the code.
	start, fence := -1, ""
	flush := func(end int) bool {
		if start < 0 {
			return true
		}
		block := text[start:end]
		start = -1
		return yield(block, false)
	}
	for pos := 0; pos < len(text); {
		end := len(text)
		if i := strings.IndexByte(text[pos:], '\n'); i >= 0 {
			end = pos + i
		}
		line := text[pos:end]
		run, rest := fenceOf(line)
		switch {
		case fence != "":
			if strings.HasPrefix(run, fence) && strings.TrimSpace(rest) == "" {
				fence = ""
			} else if !yield(line, true) {
				return
			}
		case run != "" || strings.TrimSpace(line) == "":
			if !flush(pos) {
				return
			}
			fence = run
		default:
			own, begins := blockStart(line)
			if begins && !flush(pos) {
				return
			}
			if start < 0 {
				start = pos
			}
			if own && !flush(end) {
				return
			}
		}
		pos = end + 1
	}
	flush(len(text))
}

// fenceOf splits a line after the signs that open or close a block of code.
func fenceOf(line string) (run, rest string) {
	line = strings.TrimLeft(line, " \t>")
	for _, sign := range []string{"`", "~"} {
		rest := strings.TrimLeft(line, sign)
		if n := len(line) - len(rest); n >= 3 && !strings.Contains(rest, "`") {
			return line[:n], rest
		}
	}
	return "", line
}

// blockStart tells whether a line begins a block, and whether it is one alone.
func blockStart(line string) (own, begins bool) {
	line = strings.TrimLeft(line, " \t")
	switch line[0] {
	case '#', '|', '>':
		return true, true
	}
	return false, listItem.MatchString(line)
}

var (
	listItem = regexp.MustCompile(`^(?:[-+*]|[0-9]{1,9}[.)])[ \t]`)
	// blockSigns are those of quotes, headings, list items and checkboxes.
	blockSigns = regexp.MustCompile(`^(?:(?:>|#{1,6} |[-+*] |[0-9]{1,9}[.)] ) *)+(?:\[[ xX]\] )?`)
	// inlineSigns are code, links and pictures, emphasis, folded parts, and signs that are meant as such.
	inlineSigns = regexp.MustCompile("``(.+?)``|`([^`]+)`" +
		`|!?\[((?:\[[^\[\]]*\]|[^\[\]])*)\]\((?:[^()\s]|\([^()\s]*\))*(?: "[^"]*")?\)` +
		`|\*\*|~~|</?(?:u|summary|details)>|<details open>|\*([^\s*](?:[^*]*[^\s*])?)\*` +
		"|\\\\([!-/:-@\\[-`{-~])")
)

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// plain returns a block as it reads, in one line and without the signs of
// Markdown. In code every sign counts.
func plain(block string, code bool) string {
	text := oneLine(block)
	if code {
		return text
	}
	text = text[len(blockSigns.FindString(text)):]
	if row, ok := strings.CutPrefix(text, "|"); ok {
		text = strings.TrimSuffix(row, "|")
	}
	return oneLine(withoutSigns(text))
}

func withoutSigns(text string) string {
	var b strings.Builder
	at := 0
	for _, m := range inlineSigns.FindAllStringSubmatchIndex(text, -1) {
		b.WriteString(html.UnescapeString(text[at:m[0]]))
		at = m[1]
		for group := 1; group <= 5; group++ {
			from, to := m[2*group], m[2*group+1]
			switch {
			case from < 0:
			case group == 3 || group == 4: // the words of a link, or emphasis
				b.WriteString(withoutSigns(text[from:to]))
			default:
				b.WriteString(text[from:to])
			}
		}
	}
	return b.String() + html.UnescapeString(text[at:])
}

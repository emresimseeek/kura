package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/refs"
)

// The rules for issues of a repository. Like gitrules.go, nothing here reads a database
// or a network.

// Which ones

func (in GitIssueChoice) check() error {
	if !oneOf(in.State, "none", "open", "all") {
		return invalid("state is none, open or all")
	}
	if len(in.Labels) > 100 || len(in.MakeLabels) > 100 {
		return invalid("Name at most 100 labels")
	}
	return nil
}

// has tells whether an issue from before is one of the chosen.
func (in GitIssueChoice) has(i github.Issue) bool {
	switch {
	case !oneOf(in.State, "open", "all"), in.State == "open" && i.State != github.Open:
		return false
	case in.Since != nil && unixMilli(i.CreatedAt) < *in.Since:
		return false
	}
	return len(in.Labels) == 0 || slices.ContainsFunc(in.Labels, func(name string) bool { return hasName(i.Labels, name) })
}

// Names of labels at GitHub differ in more than upper and lower case.
func hasName(names []string, name string) bool {
	return slices.ContainsFunc(names, func(other string) bool { return strings.EqualFold(other, name) })
}

// Which side wins

// textDue tells which parts of the text at GitHub belong into the issue. A text of
// somebody without write rights waits for a person, and one that was changed here stays.
func (gi *gitIssue) textDue() (title, body bool) {
	if !gi.differs() || gi.Outside {
		return false, false
	}
	return gi.TitleFrom == "github", gi.TextFrom == "github"
}

// differs tells whether GitHub has a title or text that nobody decided about.
func (gi *gitIssue) differs() bool {
	return gi.AcceptedRevision == nil || gi.Revision > *gi.AcceptedRevision
}

// labelChange is what was added and removed at GitHub since the last look. What people do
// with the labels here is not in it, and so it stays.
func labelChange(before, now []string) (added, removed []string) {
	for _, name := range now {
		if !hasName(before, name) {
			added = append(added, name)
		}
	}
	for _, name := range before {
		if !hasName(now, name) {
			removed = append(removed, name)
		}
	}
	return added, removed
}

// Texts

const maxTitle = 300

// gitTitle is a title as it is stored: one line that is not empty.
func gitTitle(title string) string {
	return firstNonEmpty(strings.TrimSpace(gitLine(strings.Join(strings.Fields(title), " "), maxTitle)), "(no title)")
}

// gitText is a text as it is stored. One that is longer than Kura allows is cut, and
// says where the rest is.
func gitText(text, address string) string {
	text = strings.ReplaceAll(strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", ""), "\r\n", "\n")
	// Names of issues here can be longer than their numbers there.
	const room = maxBody / 2
	if len(text) <= room {
		return text
	}
	end := room
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "\n\n[…](" + address + ")\n"
}

func digestOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

var (
	// verbatimRe are the parts of a text in which a number is no name of an issue: links,
	// tags, definitions of links and addresses.
	verbatimRe = regexp.MustCompile(`!?\[[^\[\]]*\]\((?:[^()\n]|\([^()\n]*\))*\)|</?[A-Za-z][^<>]*>|(?m:^ {0,3}\[[^\]\n]+\]:[ \t]*\S+)|(?i:\b(?:[a-z][a-z0-9+.-]*://|www\.)[^\s<>]*)`)
	numberRe   = regexp.MustCompile(`([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+)?#([1-9][0-9]{0,9})\b`)
	// ownPathRe is where the address of a link, a picture or the definition of a link begins
	// with a slash, in all the ways that Markdown has to write one.
	ownPathRe = regexp.MustCompile(`(\]\(\s*<?|(?m:^(?:[ \t>*+0-9.)-]|\[[ xX]\][ \t])*\[(?:[^\[\]\\\n]|\\.)+\]:[ \t]*<?))(?:\\?/|&#0*47;|&#[xX]0*2[fF];|&sol;)`)
	fenceRe   = regexp.MustCompile("^[ \t>]*(?:(?:[-+*]|[0-9]{1,9}[.)])[ \t]+)*(`{3,}|~{3,})(.*)$")
)

// namedNumbers lists the issues of the repository that a text names as #12.
func namedNumbers(text, repo string) (out []int64) {
	rewriteNumbers(text, func(name string, number int64) string {
		if name == "" || strings.EqualFold(name, repo) {
			out = append(out, number)
		}
		return ""
	})
	slices.Sort(out)
	return slices.Compact(out)
}

// textHere makes a text of GitHub one that means the same here: #12 becomes the key of
// the issue if it is here, and an address there otherwise. A link that has no server
// leads to GitHub, so that nobody can write one that looks like a person, a page or a
// file of Kura.
func textHere(text, repo string, keys map[int64]string) string {
	text = rewriteNumbers(text, func(name string, number int64) string {
		at := firstNonEmpty(name, repo)
		if key := keys[number]; key != "" && strings.EqualFold(at, repo) {
			return key
		}
		return fmt.Sprintf("[%s#%d](%s)", name, number, github.IssueURL(at, number))
	})
	text = ownPathRe.ReplaceAllString(text, "${1}"+github.Web+"/")
	text = strings.ReplaceAll(text, filesPath, "/files/")
	if found := refs.Parse(text); len(found.UserIDs)+len(found.PageIDs) > 0 {
		// Somebody wrote it so that it still means one. No link is worth that.
		text = strings.ReplaceAll(text, "](", "] (")
	}
	return text
}

// rewriteNumbers replaces every #12 outside of code, links and addresses.
func rewriteNumbers(text string, change func(repo string, number int64) string) string {
	var out, part strings.Builder
	flush := func() {
		out.WriteString(numbersInPart(part.String(), change))
		part.Reset()
	}
	fence := ""
	for line := range strings.Lines(text) {
		bare := strings.TrimRight(line, "\n")
		m := fenceRe.FindStringSubmatch(bare)
		switch {
		case fence != "":
			out.WriteString(line)
			if m != nil && strings.HasPrefix(m[1], fence) && strings.TrimSpace(m[2]) == "" {
				fence = ""
			}
		case m != nil && (m[1][0] == '~' || !strings.Contains(m[2], "`")):
			flush()
			out.WriteString(line)
			fence = m[1]
		default:
			part.WriteString(line)
			if strings.TrimSpace(bare) == "" {
				flush()
			}
		}
	}
	flush()
	return out.String()
}

// numbersInPart does it for one paragraph, in which code can go over several lines.
func numbersInPart(text string, change func(repo string, number int64) string) string {
	if !strings.Contains(text, "#") {
		return text
	}
	// The mask has the same length, with nothing to find where nothing may be changed.
	mask := []byte(text)
	hide := func(from, to int) {
		for i := from; i < to; i++ {
			mask[i] = 'x'
		}
	}
	for i := 0; i < len(text); {
		switch {
		case text[i] == '\\' && i+1 < len(text):
			i += 2
		case text[i] == '`':
			run := len(text[i:]) - len(strings.TrimLeft(text[i:], "`"))
			end := closingRun(text, i+run, run)
			if end < 0 {
				i += run
				continue
			}
			hide(i, end)
			i = end
		default:
			i++
		}
	}
	for _, at := range verbatimRe.FindAllIndex(mask, -1) {
		hide(at[0], at[1])
	}
	var out strings.Builder
	done := 0
	for _, at := range numberRe.FindAllSubmatchIndex(mask, -1) {
		if at[0] > 0 {
			before, _ := utf8.DecodeLastRuneInString(text[:at[0]])
			if mask[at[0]-1] == 'x' || strings.ContainsRune(`\/&#@-_.`, before) || unicode.IsLetter(before) || unicode.IsDigit(before) {
				continue
			}
		}
		name := ""
		if at[2] >= 0 {
			name = text[at[2]:at[3]]
		}
		number, err := strconv.ParseInt(text[at[4]:at[5]], 10, 64)
		if err != nil {
			continue
		}
		out.WriteString(text[done:at[0]])
		out.WriteString(change(name, number))
		done = at[1]
	}
	return out.String() + text[done:]
}

// closingRun returns where the run of exactly n backticks after from ends, or -1.
func closingRun(text string, from, n int) int {
	for i := from; i < len(text); {
		if text[i] != '`' {
			i++
			continue
		}
		run := len(text[i:]) - len(strings.TrimLeft(text[i:], "`"))
		i += run
		if run == n {
			return i
		}
	}
	return -1
}

// Colors

// labelColor is the color of Kura that is closest to one of GitHub with six digits.
func labelColor(hex string) string {
	n, err := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	if err != nil || n > 0xffffff {
		return "gray"
	}
	r, g, b := float64(n>>16)/255, float64(n>>8&255)/255, float64(n&255)/255
	high, low := max(r, g, b), min(r, g, b)
	if high-low < 0.12 {
		return "gray"
	}
	var hue float64
	switch high {
	case r:
		hue = math.Mod((g-b)/(high-low)+6, 6)
	case g:
		hue = (b-r)/(high-low) + 2
	default:
		hue = (r-g)/(high-low) + 4
	}
	hue *= 60
	for _, c := range []struct {
		until float64
		name  string
	}{{12, "red"}, {36, "orange"}, {65, "amber"}, {155, "green"}, {190, "teal"}, {225, "blue"}, {250, "indigo"}, {290, "purple"}, {340, "pink"}} {
		if hue < c.until {
			return c.name
		}
	}
	return "red"
}

// When

// listDue tells whether the complete list of issues has to be read, which finds what is
// gone and what changes without a date.
func (p ProjectRepo) listDue(now time.Time) bool {
	return p.IssuesPast == "waiting" || p.IssuesListedAt == nil || now.Sub(time.UnixMilli(*p.IssuesListedAt)) >= gitListTime
}

// closedLate tells whether an issue was closed so shortly before a round that the code
// which finished it may not be known yet.
func closedLate(at *int64, start time.Time) bool {
	return at != nil && isFresh(time.UnixMilli(*at), start)
}

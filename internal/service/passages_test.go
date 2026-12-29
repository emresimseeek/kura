package service

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/refs"
)

// says checks that a refusal has the code and every part of the message.
func says(t *testing.T, err error, code string, parts ...string) {
	t.Helper()
	if codeOf(err) != code {
		t.Fatalf("got %v, want the code %q", err, code)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("%q does not say %q", err, p)
		}
	}
}

func TestEdits(t *testing.T) {
	const text = "Intro\n\n## Setup\n\nRun it.\n\n## Use\n\nRun it.\nThen stop.\n"
	for _, tc := range []struct {
		name, text string
		edits      []TextEdit
		want       string
		refusal    []string
	}{
		{"one", text, []TextEdit{{"Then stop.", "Then go on."}}, strings.Replace(text, "Then stop.", "Then go on.", 1), nil},
		{"several, in any order", "a b c", []TextEdit{{"c", "3"}, {"a", "1"}}, "1 b 3", nil},
		{"side by side", "abcd", []TextEdit{{"ab", "1"}, {"cd", "2"}}, "12", nil},
		{"all look at the old text", "a b", []TextEdit{{"a", "b"}, {"b", "a"}}, "b a", nil},
		{"take away", "a b", []TextEdit{{" b", ""}}, "a", nil},
		{"over lines", text, []TextEdit{{"## Use\n\nRun it.", "## Use\n\nCall it."}}, strings.Replace(text, "## Use\n\nRun", "## Use\n\nCall", 1), nil},
		{"Windows line ends in the edit", "a\nb\nc", []TextEdit{{"a\r\nb", "x\r\ny"}}, "x\ny\nc", nil},
		{"in a code block", "```\n# no heading\n```", []TextEdit{{"# no", "# still no"}}, "```\n# still no heading\n```", nil},

		{"nothing found", text, []TextEdit{{"Start it.", "x"}}, "", []string{"edit 1", "0 matches", `"## Setup"`, `"## Use"`}},
		{"almost found", text, []TextEdit{{"Then stop.\nNow.", "x"}}, "", []string{"0 matches", `But "Then stop." stands under "## Use"`}},
		{"nothing found in a plain text", "a", []TextEdit{{"b", "x"}}, "", []string{"0 matches", "no sections"}},
		{"several found", text, []TextEdit{{"Run it.", "x"}}, "", []string{"2 matches", `under "## Setup", under "## Use"`}},
		{"found before the headings", "a\n\n# A\n\na", []TextEdit{{"a", "x"}}, "", []string{"2 matches", `before the first heading, under "# A"`}},
		{"places that overlap are several", "aaa", []TextEdit{{"aa", "x"}}, "", []string{"2 matches"}},
		{"very many found", strings.Repeat("a", 1000), []TextEdit{{"a", "x"}}, "", []string{"at least 20 matches"}},
		{"overlap", "a b c", []TextEdit{{"b c", "x"}, {"a b", "y"}}, "", []string{"Edits 1 and 2 overlap"}},
		{"one bad edit stops all", "a b c", []TextEdit{{"a", "x"}, {"z", "y"}}, "", []string{"edit 2", "Nothing was changed"}},
		{"no old passage", "a", []TextEdit{{"", "x"}}, "", []string{"no old passage"}},
		{"no change", "a", []TextEdit{{"a", "a"}}, "", []string{"are the same"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := applyEdits(tc.text, tc.edits)
			if tc.refusal != nil {
				says(t, err, "invalid", tc.refusal...)
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("got %q %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestReplaceSection(t *testing.T) {
	const folded = "# First\n\n<details>\n<summary>More</summary>\n\n# Inside\n\nOld.\n\n</details>\n\nAfter it.\n\n# Last\n\nEnd.\n"
	const text = "Intro\n\n## Setup\n\nOld.\n\n### Linux\n\napt\n\n## Use\n\nRun it.\n"
	for _, tc := range []struct {
		name, text, heading, new, want string
		refusal                        []string
	}{
		{"with the smaller headings", text, "Setup", "New.", "Intro\n\n## Setup\n\nNew.\n\n## Use\n\nRun it.\n", nil},
		{"a smaller one", text, "Linux", "dnf\n", strings.Replace(text, "apt", "dnf", 1), nil},
		{"the last", text, "use", "\nStop it.\n\n", strings.Replace(text, "Run it.", "Stop it.", 1), nil},
		{"the last without a line end", "## A\n\nold", "A", "new", "## A\n\nnew", nil},
		{"with marks and case", text, "## SETUP", "New.\n\n### Mac\n\nbrew", "Intro\n\n## Setup\n\nNew.\n\n### Mac\n\nbrew\n\n## Use\n\nRun it.\n", nil},
		{"the heading sent along", text, "Use", "## Use\n\nStop it.", strings.Replace(text, "Run it.", "Stop it.", 1), nil},
		{"the same text", "## A\ntext\n## B", "A", "text", "## A\ntext\n## B", nil},
		{"empty before", "## A\n## B\n", "A", "text", "## A\n\ntext\n\n## B\n", nil},
		{"empty after", "## A\n\ntext\n\n## B\n", "A", "", "## A\n\n## B\n", nil},
		{"kept apart from an underlined heading", "## A\n\nB\n---\nb", "A", "x", "## A\n\nx\n\nB\n---\nb", nil},
		{"an underlined heading", "A\n===\n\nold\n\nB\n===\n", "A", "new", "A\n===\n\nnew\n\nB\n===\n", nil},
		{"code stays code", "## A\n\n```\n## B\n```\n\n## C\n", "A", "new", "## A\n\nnew\n\n## C\n", nil},
		{"indented code first", "## A\n\nold\n", "A", "    code", "## A\n\n    code\n", nil},
		{"Windows line ends in the text", "## A\n\nold\n\n## B\n", "A", "x\r\ny\r\n", "## A\n\nx\ny\n\n## B\n", nil},
		{"the exact name goes first", "## C\n\nc\n\n## C++\n\nold\n", "C++", "new", "## C\n\nc\n\n## C++\n\nnew\n", nil},
		{"the level decides", "# A\n\na\n\n## A\n\nold\n", "## A", "new", "# A\n\na\n\n## A\n\nnew\n", nil},

		{"nothing found", text, "Usage", "x", "", []string{"0 matches", `"## Setup", "### Linux", "## Use"`}},
		{"the wrong level", text, "# Use", "x", "", []string{"0 matches"}},
		{"no name", text, " ", "x", "", []string{"Give the heading"}},
		{"in a code block", "```\n## A\n```\n", "A", "x", "", []string{"0 matches", "no sections"}},
		{"in a list", "- ## A\n", "A", "x", "", []string{"0 matches"}},
		{"the title", "# Page\n\nIntro\n\n## Use\n", "Page", "x", "", []string{"0 matches", "title is not a section", `"## Use"`}},
		{"the title that is not in the text", text, "Page", "x", "", []string{"title is not a section"}},
		{"equal headings", "## 1.1\n\n### Fixed\n\na\n\n## 1.0\n\n### Fixed\n\nb\n", "Fixed", "x", "",
			[]string{"2 sections", `"### Fixed" in line 3 under "## 1.1" as #fixed,`, `"### Fixed" in line 9 under "## 1.0" as #fixed-1.`, "by its address"}},
		{"equal headings after higher level", "## A\n# B\n### C\n## D\n### C\n", "C", "x", "",
			[]string{`"### C" in line 3 under "# B" as #c,`, `"### C" in line 5 under "## D" as #c-1.`}},
		{"equal headings of two levels", "## A\n\n### A\n", "A", "x", "", []string{"2 sections", "#a-1"}},
		{"one of equal headings by its address", "## A\n\na\n\n## A\n\nold\n", "a-1", "new", "## A\n\na\n\n## A\n\nnew\n", nil},
		{"the first of them", "## A\n\nold\n\n## A\n\na\n", "#a", "new", "## A\n\nnew\n\n## A\n\na\n", nil},
		{"the first of them without the sign", "## A\n\n## A\n", "a", "x", "", []string{"2 sections"}},
		{"a text goes before an address", "## A\n\n## A\n\na\n\n## A 1\n\nold\n", "a 1", "new", "## A\n\n## A\n\na\n\n## A 1\n\nnew\n", nil},
		{"in a folded part", folded, "Inside", "New.", strings.Replace(folded, "Old.", "New.", 1), nil},
		{"with headings of a folded part below it", folded, "First", "New.", "# First\n\nNew.\n\n# Last\n\nEnd.\n", nil},
		{"a folded part with larger headings", folded, "Last", "<details>\n<summary>b</summary>\n\n# Large\n\n</details>",
			strings.Replace(folded, "End.", "<details>\n<summary>b</summary>\n\n# Large\n\n</details>", 1), nil},
		{"the end of the folded part around it", folded, "Inside", "New.\n\n</details>\n\nMore", "", []string{"HTML that would change"}},
		{"an open comment", folded, "First", "<!-- New.", "", []string{"HTML that would change"}},
		{"a heading that ends the section", text, "Setup", "New.\n\n## More", "", []string{`"## More"`, `"## Setup"`}},
		{"an open code block", text, "Setup", "```\ncode", "", []string{"code block open"}},
		{"an open code block at the end", text, "Use", "```\ncode", strings.Replace(text, "Run it.", "```\ncode", 1), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := replaceSection(tc.text, "Page", TextSection{tc.heading, tc.new})
			if tc.refusal != nil {
				says(t, err, "invalid", tc.refusal...)
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q %v, want %q", got, err, tc.want)
			}
			// What was written is what is read, and writing it again changes nothing.
			read, err := readSection(got, "Page", tc.heading)
			if err != nil {
				t.Fatal(err)
			}
			if again, err := replaceSection(got, "Page", read); err != nil || again != got {
				t.Errorf("again: got %q %v, want %q", again, err, got)
			}
		})
	}
}

func TestReadSection(t *testing.T) {
	got, err := readSection("# Page\r\n\r\n## `Setup` it\r\n\r\nOne\r\n\r\n### Two\r\n\r\n## Use\r\n", "Page", "setup it")
	if want := (TextSection{"## Setup it", "One\n\n### Two"}); err != nil || got != want {
		t.Errorf("got %+v %v, want %+v", got, err, want)
	}
	for _, tc := range []struct {
		body string
		want []string
	}{
		{"# Page\n\nIntro\n\n## A\n\n```\n## No\n```\n\n### B\n", []string{"## A", "### B"}},
		{"# Page\n\n# A\n", []string{"# Page", "# A"}},
		{"Intro", nil},
	} {
		p := PageDetail{Page: Page{PageNode: PageNode{Title: "Page"}, Body: tc.body}}
		if got := p.Outline(); !slices.Equal(got, tc.want) {
			t.Errorf("the outline of %q is %q, want %q", tc.body, got, tc.want)
		}
	}
	// Every name in an outline can be given back.
	o := refs.NewOutline("## C\n## C#\n### *Go* #\n## [Link](/x) `code`\n## Ünïcode İ\n")
	for i, h := range o.Headings {
		name := strings.Repeat("#", h.Level) + " " + h.Text
		if got, err := findSection(o, "", name); err != nil || got != i {
			t.Errorf("%q finds section %d %v, want %d", name, got, err, i)
		}
	}

	// Pages near the 500,000-byte limit with very many headings stay fast.
	t.Run("many headings", func(t *testing.T) {
		dupCount := maxBody / len("# a\n")
		dups := strings.Repeat("# a\n", dupCount)

		start := time.Now()
		_, err := readSection(dups, "Page", "a")
		dupElapsed := time.Since(start)
		says(t, err, "invalid",
			fmt.Sprintf("%d sections", dupCount),
			"as #a-9",
			fmt.Sprintf("%d more", dupCount-maxNamed),
			fmt.Sprintf("such as #a-%d", dupCount-1),
		)
		if got := strings.Count(err.Error(), " in line "); got != maxNamed {
			t.Errorf("duplicate refusal listed %d places, want %d: %v", got, maxNamed, err)
		}
		if strings.Contains(err.Error(), "as #a-10,") {
			t.Errorf("duplicate refusal listed more than %d places: %v", maxNamed, err)
		}

		start = time.Now()
		got, err := readSection(dups, "Page", "#a")
		addrElapsed := time.Since(start)
		if err != nil || got != (TextSection{"#a", ""}) {
			t.Errorf("readSection(dups, #a) = %+v %v", got, err)
		}

		var distinctBuf strings.Builder
		distinctBuf.Grow(maxBody)
		distinctCount := 0
		for i := 0; ; i++ {
			entry := "# h" + strconv.Itoa(i) + "\n"
			if distinctBuf.Len()+len(entry) > maxBody {
				break
			}
			distinctBuf.WriteString(entry)
			distinctCount++
		}
		distinct := distinctBuf.String()

		start = time.Now()
		_, err = readSection(distinct, "Page", "Missing")
		missElapsed := time.Since(start)
		says(t, err, "invalid",
			"0 matches",
			`"# h0"`,
			`"# h9"`,
			fmt.Sprintf("%d more", distinctCount-maxNamed),
		)
		if strings.Contains(err.Error(), `"# h10"`) {
			t.Errorf("missing refusal listed more than %d headings: %v", maxNamed, err)
		}
		t.Logf("many headings (%d dup, %d distinct): dup=%s addr=%s miss=%s", dupCount, distinctCount, dupElapsed, addrElapsed, missElapsed)
	})
}

func TestTextChange(t *testing.T) {
	edit, section := []TextEdit{{"a", "b"}}, &TextSection{"A", "b"}
	for _, c := range []struct {
		change TextChange
		whole  *string
	}{{TextChange{edit, section}, nil}, {TextChange{edit, nil}, ptr("x")}, {TextChange{nil, section}, ptr("x")}} {
		_, err := c.change.change("a", "", "body", c.whole, nil, 1)
		says(t, err, "invalid", "only one of body, edits and section")
	}
	if got, err := (TextChange{}).change("a", "", "body", nil, ptr(int64(1)), 2); got != nil || err != nil {
		t.Errorf("no change of the text gave %v %v", got, err)
	}
	// Somebody else took the passage away: that is said, not that it is missing.
	_, err := TextChange{Edits: edit}.change("c", "", "body", nil, ptr(int64(1)), 2)
	says(t, err, "stale")
	got, err := TextChange{Edits: []TextEdit{{"a\nb", "c"}}}.change("a\r\nb\r\nd", "", "body", nil, ptr(int64(2)), 2)
	if err != nil || *got != "c\nd" {
		t.Errorf("Windows line ends: got %v %v", got, err)
	}
}

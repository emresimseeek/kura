package service

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

// shown writes parts with the found words in [].
func shown(parts []TextPart) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Match {
			b.WriteString("[" + p.Text + "]")
		} else {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func TestPassage(t *testing.T) {
	for _, tc := range []struct{ name, text, search, want string }{
		{"the sentence, not the paragraph", "It is late. The lamp is broken! Who mends it?", "lamp", "The [lamp] is broken!"},
		{"the start of a word finds all of it", "The lamps are here.", "LAM", "The [lamps] are here."},
		{"Turkish letters", "Bugün IŞIKLI tabela, İstanbul ve ılık çay.", "isikli istanbul ILIK cay", "Bugün [IŞIKLI] tabela, [İstanbul] ve [ılık] [çay]."},
		{"typed with Turkish letters", "The Istanbul office.", "İSTANBUL", "The [Istanbul] office."},
		{"accents of their own", "A cafe\u0301 there.", "café", "A [cafe\u0301] there."},
		{"the sentence with most of the words", "A lamp. A red lamp.", "red lamp", "A [red] [lamp]."},
		{"words in two sentences", "The lamp fell. It was red.", "lamp red", "The [lamp] fell. It was [red]."},
		{"a line that goes on", "Then the\nlamp fell.\n\nEnd.", "lamp", "Then the [lamp] fell."},
		{"an item of a list", "Buy:\n- [ ] a red **lamp**\n- tea", "lamp", "a red [lamp]"},
		{"a heading", "# Lamps\nThey shine.", "lamp", "[Lamps]"},
		{"a row of a table", "| Lamp | 3 |\n|---|---|\n| Tea | 4 |", "tea", "[Tea] | 4"},
		{"a link and its words", "See [the *lamp*](https://example.com/x) `a*b*c` &amp; more.", "lamp", "See the [lamp] a*b*c & more."},
		{"only in an address", "See [this](https://example.com/lamp).", "lamp", "See [this](https://example.com/[lamp])."},
		{"code keeps its signs", "Do:\n\n```go\n**lamp := on()\n// off\n```\n\nEnd", "lamp", "**[lamp] := on()"},
		{"HTML stays text", "<img src=x onerror=alert(1)> lamp", "lamp", "<img src=x onerror=alert(1)> [lamp]"},
		{"the label of a folded part", "<details open>\n<summary>Red lamp</summary>\n\nTea\n\n</details>", "lamp", "Red [lamp]"},
		{"nothing there", "Tea.", "lamp", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shown(passage(tc.text, store.SearchWords(tc.search), 1)); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestLongPassage(t *testing.T) {
	long := strings.Repeat("çok uzun ", 100)
	for name, text := range map[string]string{
		"at the start":  "lamp " + long,
		"in the middle": long + "lamp " + long,
		"at the end":    long + "lamp",
		"one long word": "lamp" + strings.Repeat("ş", 1000),
		"no spaces":     strings.Repeat("ş-", 500) + "lamp" + strings.Repeat("-ş", 500),
	} {
		got := shown(passage(text, []string{"lamp"}, 1))
		if n := utf8.RuneCountInString(got); n < 100 || n > maxPassage+4 || !utf8.ValidString(got) {
			t.Errorf("%s: %d characters: %q", name, n, got)
		}
		if !strings.Contains(got, "[lamp") || !strings.Contains(got, "…") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestSearchShowsWhereItFound(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.issue("Işık açılmıyor", IssueInput{Description: ptr("Nothing here.")})
		described := e.issue("Kitchen", IssueInput{Description: ptr("Tea first. Then the ışık goes out.")})
		if _, err := e.AddComment(ctx, e.owner, described.ID, "", "A new ışık came.", ""); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, h := range must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "ISIK"}))(t) {
			got[h.Kind+" "+h.Title] = shown(h.TitleParts) + "|" + shown(h.Passage)
		}
		for hit, want := range map[string]string{
			"issue Işık açılmıyor": "[Işık] açılmıyor|",
			"issue Kitchen":        "|A new [ışık] came.",
		} {
			if got[hit] != want {
				t.Errorf("%s: got %q, want %q", hit, got[hit], want)
			}
		}
		if _, dup := got["comment Kitchen"]; dup {
			t.Errorf("comment was not folded into its issue: %v", got)
		}
		comments := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "ISIK", Kind: "comment"}))(t)
		if len(comments) != 1 || comments[0].Kind != "comment" || shown(comments[0].TitleParts) != "" || shown(comments[0].Passage) != "A new [ışık] came." {
			t.Errorf("kind=comment: got %+v", comments)
		}
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: described.Key}))(t); len(hits) == 0 || hits[0].ID != described.ID || hits[0].Passage != nil {
			t.Errorf("by key: %+v", hits)
		}
	})
}

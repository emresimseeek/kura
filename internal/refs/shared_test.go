package refs

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// shared reads a table that the tests of the web app read as well.
func shared[T any](t *testing.T, name string) (out []T) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAddresses(t *testing.T) {
	type example struct {
		Name, Markdown string
		Headings       []string
	}
	for _, tt := range shared[example](t, "headings.json") {
		t.Run(tt.Name, func(t *testing.T) {
			got := []string{}
			for _, h := range NewOutline(tt.Markdown).Headings {
				got = append(got, fmt.Sprintf("%d %s", h.Level, h.Address))
			}
			if !slices.Equal(got, tt.Headings) {
				t.Errorf("%q\n got %q\nwant %q", tt.Markdown, got, tt.Headings)
			}
		})
	}
}

// Every level of links in each other was once a pass over the whole text, which
// took hours for a page of the largest size.
func TestAddressOfManyNestedLinks(t *testing.T) {
	const levels = 80_000
	hostile := strings.Repeat("[", levels) + "a" + strings.Repeat("](b)", levels)
	o := NewOutline("# " + hostile + "\n\n# [![Plan](/a)](/b)")
	if len(o.Headings) != 2 || o.Headings[1].Address != "plan" {
		t.Errorf("%d headings, want 2 and the last with the address plan", len(o.Headings))
	}
}

// Every beginning of a folded part was once a pass over the rest of the text.
func TestOutlineOfManyFoldedParts(t *testing.T) {
	hostile := strings.Repeat("<details>\n<summary></summary>\n\n<!--\n```x\n-->\n", 200_000)
	if o := NewOutline(hostile + "\n# Last"); len(o.Headings) != 1 || o.Headings[0].Fold != 0 {
		t.Errorf("the headings are %+v, want only the last, in no folded part", o.Headings)
	}
}

func TestOnlyBoxesDiffer(t *testing.T) {
	type example struct {
		Name, Before, After string
		Only                bool
	}
	for _, tt := range shared[example](t, "ticks.json") {
		t.Run(tt.Name, func(t *testing.T) {
			if got := OnlyBoxesDiffer(tt.Before, tt.After); got != tt.Only {
				t.Errorf("got %t for\n%s\n---\n%s", got, tt.Before, tt.After)
			}
			if got := OnlyBoxesDiffer(tt.After, tt.Before); got != tt.Only {
				t.Errorf("got %t the other way round", got)
			}
		})
	}
}

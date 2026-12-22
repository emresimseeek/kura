package refs

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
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

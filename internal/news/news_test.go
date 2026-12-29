package news

import (
	"strings"
	"testing"
	"time"
)

func TestEmbeddedNewsValid(t *testing.T) {
	list := All()
	if len(list) == 0 {
		t.Fatal("news.json is empty")
	}
	seen := map[string]bool{}
	for i, e := range list {
		if _, ok := IsVersion(e.Version); !ok {
			t.Errorf("entry %d has invalid version %q", i, e.Version)
		}
		if seen[e.Version] {
			t.Errorf("duplicate version %q", e.Version)
		}
		seen[e.Version] = true
		if i > 0 {
			c, ok := Compare(list[i-1].Version, e.Version)
			if !ok || c <= 0 {
				t.Errorf("entries not sorted newest first: %s before %s", list[i-1].Version, e.Version)
			}
		}
		if _, err := time.Parse(time.DateOnly, e.Date); err != nil {
			t.Errorf("%s: invalid date %q", e.Version, e.Date)
		}
		if strings.TrimSpace(e.Title.EN) == "" || strings.TrimSpace(e.Title.TR) == "" {
			t.Errorf("%s: title must be present in en and tr", e.Version)
		}
		if n := len(e.Lines.EN); n < 1 || n > 12 {
			t.Errorf("%s: expected 1-12 en lines, got %d", e.Version, n)
		}
		if n := len(e.Lines.TR); n < 1 || n > 12 {
			t.Errorf("%s: expected 1-12 tr lines, got %d", e.Version, n)
		}
		if len(e.Lines.EN) != len(e.Lines.TR) {
			t.Errorf("%s: en (%d) and tr (%d) line counts differ", e.Version, len(e.Lines.EN), len(e.Lines.TR))
		}
		for _, missedMore := range []bool{false, true} {
			msg := FormatAgentNotice(e, missedMore)
			if len(e.Agents) > 0 && msg == "" {
				t.Errorf("%s: empty agent notice", e.Version)
			}
			if len(msg) > MaxAgentNoticeBytes {
				t.Errorf("%s: agent notice exceeds %d bytes (%d): %q", e.Version, MaxAgentNoticeBytes, len(msg), msg)
			}
		}
	}
}

func TestUpToAndLatestWithAgents(t *testing.T) {
	list := UpTo("2.4.1")
	if len(list) == 0 || list[0].Version != "2.4.1" {
		t.Fatalf("UpTo(2.4.1) first entry = %+v, want 2.4.1", list)
	}
	if _, _, ok := LatestWithAgents("test", ""); ok {
		t.Fatal("non-version build must not emit an agent notice")
	}
	for _, pseudo := range []string{
		"v0.0.0-20261229130237-21040e0e26f3",
		"v0.0.0-20261229130237-21040e0e26f3+dirty",
	} {
		if _, ok := IsVersion(pseudo); ok {
			t.Fatalf("pseudo-version %q must not be treated as a release tag", pseudo)
		}
		if got, want := len(UpTo(pseudo)), len(All()); got != want {
			t.Fatalf("UpTo(%q) returned %d entries, want %d", pseudo, got, want)
		}
		if LatestVersion(pseudo) != "" {
			t.Fatalf("LatestVersion(%q) must be empty", pseudo)
		}
		if _, _, ok := LatestWithAgents(pseudo, ""); ok {
			t.Fatalf("LatestWithAgents(%q) must not emit an agent notice", pseudo)
		}
	}
	if _, ok := IsVersion("0.0.0-rc.1"); !ok {
		t.Fatal("pre-release tag 0.0.0-rc.1 must still count as a version")
	}
	e, missed, ok := LatestWithAgents("2.4.2", "2.3.0")
	if !ok || e.Version != "2.4.2" || !missed {
		t.Fatalf("LatestWithAgents(2.4.2, 2.3.0) = (%s, %t, %t), want (2.4.2, true, true)", e.Version, missed, ok)
	}
	if _, _, ok := LatestWithAgents("2.4.2", "2.4.2"); ok {
		t.Fatal("same version must not emit an agent notice")
	}
	if _, _, ok := LatestWithAgents("2.4.2", "2.5.0"); ok {
		t.Fatal("older installed version than prev must not emit an agent notice")
	}
}

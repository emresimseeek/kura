package mcp

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// large has more of everything than an answer can hold.
func large() taskDetail {
	long := strings.Repeat("Çok \"uzun\"\n", 5000)
	t := taskDetail{task: task{Title: strings.Repeat("t", 300)}, Description: long, Fields: map[string]any{"Notes": long, "Size": "S"},
		Handover: &handover{By: "Ada", At: "now", Done: long, NotDone: "Little", Where: long, WatchOut: long},
		Question: &question{State: "answered", At: "now", Question: long, Answer: "Little"},
		Plan:     &plan{State: "sent_back", At: "now", Plan: long, Answer: "Little"}}
	for i := range 60 {
		id := fmt.Sprint(i)
		t.Children = append(t.Children, task{ID: id, Title: "Child"})
		t.Relations = append(t.Relations, relation{ID: id, Task: task{Title: "Related"}})
		t.Blockers = append(t.Blockers, blocker{relation{ID: id}, long})
		t.Comments = append(t.Comments, comment{ID: id, Body: long[:20+i%2*20_000]})
		t.Pages = append(t.Pages, pageRef{ID: id, Title: "Page", Body: long})
		t.URLs = append(t.URLs, taskLink{ID: id, URL: "https://example.com"})
		t.Files = append(t.Files, file{Title: id, URL: "https://example.com"})
		t.Code = append(t.Code, change{From: fromGitHub, Title: strings.Repeat("Faster lists ", 12), URL: "https://example.com"})
	}
	return t
}

func TestBriefFits(t *testing.T) {
	for _, wanted := range [][]string{{"handover", "comments", "blockers", "pages", "code"}, {"handover"}, {"comments"}, {"blockers"}, {"pages"}, {"code"}} {
		out := large()
		out.fit(maxBrief, wanted)
		if size := jsonSize(out); size > maxBrief || size < maxBrief/2 {
			t.Errorf("%v: %d bytes", wanted, size)
		}
		if len(out.Cut) != 13 || !strings.Contains(strings.Join(out.Cut, "\n"), "list_task_comments has all") {
			t.Errorf("%v: %d notes on what was cut: %q", wanted, len(out.Cut), out.Cut)
		}
		// Nobody is sent back to the call that was just made.
		if alone := len(wanted) == 1 && wanted[0] == "code"; strings.Contains(strings.Join(out.Cut, "\n"), "include code alone") == alone {
			t.Errorf("%v: %q", wanted, out.Cut)
		}
		if !utf8.ValidString(out.Description) || !strings.HasSuffix(out.Description, "…") {
			t.Errorf("%v: the description ends with %q", wanted, out.Description[max(0, len(out.Description)-10):])
		}
		if last := out.Comments; len(last) == 0 || last[len(last)-1].ID != "59" || !slices.IsSortedFunc(last, func(a, b comment) int { return strings.Compare(a.ID, b.ID) }) {
			t.Errorf("%v: the comments are not the newest, in their order: %d", wanted, len(last))
		}
		if h := out.Handover; h.NotDone != "Little" || h.Done == "" || h.Where == "" {
			t.Errorf("%v: the handover note is %+v", wanted, h)
		}
		if x := out.Question; x.Answer != "Little" || x.Question == "" {
			t.Errorf("%v: the question is %+v", wanted, x)
		}
		if x := out.Plan; x.Answer != "Little" || x.Plan == "" {
			t.Errorf("%v: the plan is %+v", wanted, x)
		}
	}
	small := taskDetail{Description: "Short", Handover: &handover{Done: "All"}, Comments: []comment{{Body: "Good"}}}
	if small.fit(maxBrief, []string{"handover"}); small.Cut != nil || small.Description != "Short" || len(small.Comments) != 1 {
		t.Errorf("a small task was cut: %+v", small)
	}
}

func TestBriefHandovers(t *testing.T) {
	long := strings.Repeat("Çok uzun not ", 200)
	t1 := taskDetail{task: task{Key: "NOVA-1", Title: "Work"}, HandoverCount: 12}
	for i := range 12 {
		// Newest first.
		t1.Handovers = append(t1.Handovers, handover{By: "Ada", At: fmt.Sprintf("t%02d", 11-i), Done: fmt.Sprintf("n%02d %s", 11-i, long)})
	}
	t1.fit(maxBrief, []string{"handovers"})
	if size := jsonSize(t1); size > maxBrief || size < maxBrief/2 {
		t.Errorf("handovers size = %d bytes", size)
	}
	if len(t1.Handovers) == 0 || len(t1.Handovers) >= 12 || !strings.HasPrefix(t1.Handovers[0].Done, "n11 ") {
		t.Fatalf("unexpected kept handovers: len=%d first=%+v", len(t1.Handovers), t1.Handovers)
	}
	for i := 1; i < len(t1.Handovers); i++ {
		if t1.Handovers[i-1].At <= t1.Handovers[i].At {
			t.Errorf("handovers not newest first: %s before %s", t1.Handovers[i-1].At, t1.Handovers[i].At)
		}
	}
	notes := strings.Join(t1.Cut, "\n")
	want := fmt.Sprintf("handovers: the newest %d of 12, long ones only begin here. GET /api/v1/issues/NOVA-1/handovers has all", len(t1.Handovers))
	if !strings.Contains(notes, want) || strings.Contains(notes, "include handovers alone") {
		t.Errorf("cut = %q, want %q", notes, want)
	}
	if t1.HandoverCount != 12 {
		t.Errorf("handover_count = %d, want 12", t1.HandoverCount)
	}
}

func TestShare(t *testing.T) {
	for _, tc := range []struct {
		room  int
		needs []int
		want  string
	}{{100, []int{10, 500, 20, 500}, "[10 35 20 35]"}, {100, []int{10, 20}, "[10 20]"}, {-5, []int{10, 0}, "[0 0]"}, {9, nil, "[]"}} {
		if got := fmt.Sprint(share(tc.room, tc.needs)); got != tc.want {
			t.Errorf("share(%d, %v) = %s, want %s", tc.room, tc.needs, got, tc.want)
		}
	}
}

func TestCutText(t *testing.T) {
	for _, tc := range []struct {
		text string
		size int
		want string
	}{{"short", 5, "short"}, {"one two three", 11, "one two…"}, {"averyveryverylongword", 10, "averyve…"}, {"çççç", 7, "çç…"}, {"a\n\n\n\nb", 6, "a…"}, {"long", 2, "…"}} {
		if got := cutText(tc.text, tc.size); got != tc.want {
			t.Errorf("cutText(%q, %d) = %q, want %q", tc.text, tc.size, got, tc.want)
		}
	}
}

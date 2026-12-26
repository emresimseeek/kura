package mcp

import (
	"fmt"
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
		notes := strings.Join(out.Cut, "\n")
		if len(out.Cut) != 13 || !strings.Contains(notes, "list_task_comments has all") {
			t.Errorf("%v: %d notes on what was cut: %q", wanted, len(out.Cut), out.Cut)
		}
		// Nobody is sent back to the call that was just made.
		if alone := len(wanted) == 1 && wanted[0] == "code"; strings.Contains(notes, "include code alone") == alone {
			t.Errorf("%v: %q", wanted, out.Cut)
		}
		if !utf8.ValidString(out.Description) || !strings.HasSuffix(out.Description, "…") {
			t.Errorf("%v: the description ends with %q", wanted, out.Description[max(0, len(out.Description)-10):])
		}
		if len(out.Comments) != 0 || len(out.Blockers) != 0 || len(out.Pages) != 0 || len(out.Code) != 0 {
			t.Errorf("%v: supporting parts were not shortened first: comments=%d blockers=%d pages=%d code=%d", wanted, len(out.Comments), len(out.Blockers), len(out.Pages), len(out.Code))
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

func TestBriefShortensOpenQuestions(t *testing.T) {
	d := taskDetail{task: task{Key: "NOVA-1", Title: "Many questions"}, Description: strings.Repeat("Whole. ", 700)}
	for i := range 12 {
		d.OpenQuestions = append(d.OpenQuestions, question{ID: "q" + string(rune('a'+i)), State: "open", Question: strings.Repeat("Why? ", 190)})
	}
	want := d.Description
	d.fit(maxBrief, included)
	if size := jsonSize(d); size > maxBrief {
		t.Errorf("%d bytes, want at most %d", size, maxBrief)
	}
	if d.Description != want {
		t.Error("the description was shortened before the open questions")
	}
	if n := len(d.OpenQuestions); n == 0 || n == 12 || !strings.Contains(strings.Join(d.Cut, "\n"), "open_questions: ") {
		t.Errorf("%d open questions, cut %q", n, d.Cut)
	}
}

func TestBriefKeepsCore(t *testing.T) {
	makeTask := func(desc string) taskDetail {
		long := strings.Repeat("Çok \"uzun\"\n", 2000)
		d := taskDetail{
			task:        task{Key: "NOVA-1", Title: "Feature with long description"},
			Description: desc,
			Fields:      map[string]any{"Notes": long, "Size": "S"},
			Handover:    &handover{By: "Ada", At: "now", Done: "Built part 1", NotDone: "Tests", Where: "branch x"},
			Question:    &question{State: "open", By: "Ada", At: "now", Question: "Keep old API?", Explanation: "Callers may rely on it."},
			Plan:        &plan{State: "approved", By: "Ada", At: "now", Plan: "Step 1\nStep 2", Answer: "Go ahead"},
		}
		for i := range 60 {
			id := fmt.Sprint(i)
			d.Children = append(d.Children, task{Key: "NOVA-" + id, Title: "Child"})
			d.Relations = append(d.Relations, relation{ID: id, Task: task{Key: "NOVA-" + id, Title: "Related"}})
			d.Blockers = append(d.Blockers, blocker{relation{ID: id, Task: task{Key: "NOVA-" + id}}, long})
			d.Comments = append(d.Comments, comment{ID: id, Body: long[:200+i%2*2000]})
			d.Pages = append(d.Pages, pageRef{ID: id, Title: "Page", Body: long})
			d.URLs = append(d.URLs, taskLink{ID: id, URL: "https://example.com"})
			d.Files = append(d.Files, file{Title: id, URL: "https://example.com"})
			d.Code = append(d.Code, change{From: fromGitHub, Title: strings.Repeat("Faster lists ", 12), URL: "https://example.com"})
		}
		return d
	}

	desc6k := strings.Repeat("Requirement line with details. ", 210) + "ACCEPTANCE_END"
	if utf8.RuneCountInString(desc6k) < 6000 {
		t.Fatalf("desc too short: %d", utf8.RuneCountInString(desc6k))
	}
	for _, wanted := range [][]string{{"handover", "comments", "blockers", "pages", "code"}, {"comments"}, {"blockers"}, {"pages"}} {
		out := makeTask(desc6k)
		out.fit(maxBrief, wanted)
		if size := jsonSize(out); size > maxBrief {
			t.Errorf("%v: %d bytes > %d", wanted, size, maxBrief)
		}
		if out.Description != desc6k {
			t.Errorf("%v: description was cut to %d of %d runes", wanted, utf8.RuneCountInString(out.Description), utf8.RuneCountInString(desc6k))
		}
		if out.Handover == nil || out.Handover.NotDone != "Tests" || out.Question == nil || out.Question.Question != "Keep old API?" || out.Plan == nil || out.Plan.Plan != "Step 1\nStep 2" {
			t.Errorf("%v: core parts lost: h=%+v q=%+v p=%+v", wanted, out.Handover, out.Question, out.Plan)
		}
		notes := strings.Join(out.Cut, "\n")
		for _, forbidden := range []string{"description:", "handover:", "question:", "plan:"} {
			if strings.Contains(notes, forbidden) {
				t.Errorf("%v: unexpected cut note %q in %q", wanted, forbidden, notes)
			}
		}
		for _, want := range []string{"blockers:", "comments:", "pages:"} {
			if !strings.Contains(notes, want) {
				t.Errorf("%v: missing cut note %q in %q", wanted, want, notes)
			}
		}
	}

	desc14k := strings.Repeat("Long spec line with unicode çğıöşü. ", 420)
	if len(desc14k) <= maxBrief {
		t.Fatalf("desc not over limit: %d", len(desc14k))
	}
	out := makeTask(desc14k)
	out.fit(maxBrief, included)
	if size := jsonSize(out); size > maxBrief {
		t.Errorf("14k desc: %d bytes > %d", size, maxBrief)
	}
	if !utf8.ValidString(out.Description) || len(out.Description) >= len(desc14k) || !strings.HasSuffix(out.Description, "…") {
		t.Errorf("14k desc not shortened cleanly: len=%d", len(out.Description))
	}
	if out.Handover == nil || out.Handover.NotDone != "Tests" || out.Question == nil || out.Question.Question != "Keep old API?" || out.Plan == nil || out.Plan.Plan != "Step 1\nStep 2" {
		t.Errorf("14k desc lost core parts: h=%+v q=%+v p=%+v", out.Handover, out.Question, out.Plan)
	}
	if len(out.Blockers) != 0 || len(out.Comments) != 0 || len(out.Pages) != 0 {
		t.Errorf("14k desc kept supporting parts: blockers=%d comments=%d pages=%d", len(out.Blockers), len(out.Comments), len(out.Pages))
	}
	if notes := strings.Join(out.Cut, "\n"); !strings.Contains(notes, "description:") {
		t.Errorf("14k desc missing description cut note: %q", notes)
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

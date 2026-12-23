package service

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUsual(t *testing.T) {
	for _, tc := range []struct {
		all  []int64
		want int64 // 0 is too few to tell
	}{
		{nil, 0}, {[]int64{1, 2, 3, 4}, 0}, {[]int64{9000, 3, 1, 5, 4}, 4}, {[]int64{6, 1, 2, 4, 5, 3}, 3},
	} {
		if got := usual(tc.all); (got == nil) != (tc.want == 0) || got != nil && *got != tc.want {
			t.Errorf("%v: %v, want %d", tc.all, got, tc.want)
		}
	}
}

// In these zones the clocks go forward at midnight, so the hour after it is missing on one day.
func TestWeekOf(t *testing.T) {
	for _, tc := range []struct {
		zone, now string
		first     time.Weekday
		want      string
	}{
		{"America/Santiago", "2026-09-06T04:30:00Z", time.Sunday, "2026-09-06"},
		{"America/Santiago", "2026-09-08T03:30:00Z", time.Sunday, "2026-09-06"},
		{"America/Havana", "2027-03-16T04:30:00Z", time.Sunday, "2027-03-14"},
		{"Europe/Istanbul", "2027-03-14T20:59:59Z", time.Monday, "2027-03-08"},
		{"Europe/Istanbul", "2027-03-14T21:00:00Z", time.Monday, "2027-03-15"},
		{"UTC", "2027-01-01T00:00:00Z", time.Saturday, "2026-12-26"},
	} {
		week := weekOf(moment(t, tc.now).In(location(tc.zone)), tc.first)
		if got := week.Format(time.DateOnly); got != tc.want {
			t.Errorf("%s in %s: the week begins on %s, want %s", tc.now, tc.zone, got, tc.want)
		}
		for n := range 60 {
			if day := week.AddDate(0, 0, -7*n); day.Weekday() != tc.first {
				t.Errorf("%s in %s: %d weeks before is a %s", tc.now, tc.zone, n, day.Weekday())
			}
		}
	}
}

// history builds the steps of an issue. A status is written "project/name category", and
// one that was deleted "project/gone".
type history []progressStep

func (h history) created(at int64, via string) history {
	return append(h, progressStep{ID: fmt.Sprintf("%05d", at), Kind: "issue.created", Via: via, At: at * 1000})
}

func (h history) step(at int64, before, after string) history {
	st := progressStep{ID: fmt.Sprintf("%05d", at), Kind: "issue.updated", Field: "status_id", At: at * 1000}
	status := func(text string) (id, category, project string) {
		id, category, _ = strings.Cut(text, " ")
		if category != "" {
			project, _, _ = strings.Cut(id, "/")
		}
		return id, category, project
	}
	st.OldValue, st.Old, st.OldProject = status(before)
	st.NewValue, st.New, st.NewProject = status(after)
	return append(h, st)
}

func (h history) moved(at int64, from, to string) history {
	return append(h, progressStep{ID: fmt.Sprintf("%05d", at), Kind: "issue.updated", Field: "project_id", OldValue: from, NewValue: to, At: at * 1000})
}

const (
	backlog, todo = "p/backlog backlog", "p/todo todo"
	doing, review = "p/doing in_progress", "p/review in_progress"
	finished      = "p/done done"
	away, awayEnd = "x/doing in_progress", "x/done done"
)

func TestWaited(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps history
		want  string
		whole bool
	}{
		{"the usual way", history{}.created(0, "web").step(10, backlog, todo).step(13, todo, doing).step(18, doing, finished), "p/doing 5, p/todo 3", true},
		{"twice in one status, and reopened", history{}.created(0, "web").step(1, todo, doing).step(3, doing, review).step(4, review, doing).step(8, doing, finished).
			step(50, finished, doing).step(52, doing, finished), "p/doing 8, p/review 1, p/todo 1", true},
		{"done at once", history{}.created(0, "web").step(7, todo, finished), "p/todo 7", true},
		{"deleted statuses", history{}.created(0, "web").step(2, "p/gone", doing).step(5, doing, "p/other").step(9, "p/other", finished), " 6, p/doing 3", true},
		{"imported", history{}.created(0, "import").step(4, todo, doing).step(9, doing, finished), "p/doing 5", false},
		{"imported, and back in its first status", history{}.created(0, "import").step(4, todo, doing).step(9, doing, todo).step(11, todo, finished), "p/doing 5", false},
		{"from the backlog of another project", history{}.created(0, "web").moved(6, "x", "p").step(9, backlog, doing).step(12, doing, finished), "p/doing 3", true},
		{"from work in another project", history{}.created(0, "web").step(2, "x/todo todo", away).moved(6, "x", "p").step(9, doing, finished), "p/doing 3", false},
		{"with a status that means something else here", history{}.created(0, "web").moved(6, "x", "p").step(6, "x/ideas backlog", todo).step(9, todo, finished), "p/todo 3", true},
		{"there and back", history{}.created(0, "web").step(2, todo, doing).moved(5, "p", "x").step(9, away, awayEnd).moved(20, "x", "p").step(30, finished, doing).step(33, doing, finished), "p/doing 3, p/todo 2", false},
		{"nothing is known", nil, "", true},
	} {
		got, whole := waited(tc.steps, "p")
		var text []string
		for _, id := range slices.Sorted(maps.Keys(got)) {
			text = append(text, fmt.Sprint(id, " ", got[id]))
		}
		if s := strings.Join(text, ", "); s != tc.want || whole != tc.whole {
			t.Errorf("%s: %q (whole: %v), want %q (%v)", tc.name, s, whole, tc.want, tc.whole)
		}
	}
}

func TestFlowReport(t *testing.T) {
	zone := location("Europe/Istanbul")
	at := func(text string) int64 { return moment(t, text).UnixMilli() }
	r := flowReport{project: "p", zone: zone, weeks: []string{"2027-03-01", "2027-03-08"}, progress: progress{steps: map[string][]progressStep{}}}
	// add finishes an issue that took some seconds, 0 for one of which nobody knows.
	add := func(resolved, due string, seconds int64) {
		id := fmt.Sprint(len(r.issues))
		r.issues = append(r.issues, finishedIssue{ID: id, ResolvedAt: at(resolved), DueDate: optional(due)})
		end := at(resolved) / 1000
		h := history{}.created(end-seconds, "import").step(end, todo, finished)
		if seconds > 0 {
			h = history{}.created(end-seconds, "web").step(end, doing, finished)
		}
		r.progress.steps[id] = h
	}
	// The week begins at 21:00 in UTC on the day before.
	add("2027-03-07T21:00:00Z", "2027-03-08", 50)
	add("2027-03-07T20:59:59Z", "2027-03-06", 10)
	for n := range int64(4) {
		add("2027-03-03T12:00:00Z", "", 20+n)
	}
	add("2027-03-02T12:00:00Z", "", 0)
	r.created = []int64{at("2027-02-28T21:00:00Z"), at("2027-03-09T00:00:00Z"), at("2027-03-10T00:00:00Z")}
	got := r.flow([]Status{{ID: "p/todo", Name: "Todo"}, {ID: "p/doing", Name: "Doing"}})
	if got.From != "2027-03-01" || got.Finished != 7 || got.Seconds == nil || *got.Seconds != 21 || got.Due != (FlowDue{1, 2}) || got.Unknown != 1 {
		t.Errorf("the report is %+v", got)
	}
	first, last := got.Weeks[0], got.Weeks[1]
	if first.Finished != 6 || first.Created != 1 || first.IsOpen || first.Seconds == nil || *first.Seconds != 21 {
		t.Errorf("the first week is %+v", first)
	}
	if last.Finished != 1 || last.Created != 2 || !last.IsOpen || last.Seconds != nil {
		t.Errorf("the present week is %+v", last)
	}
	if len(got.Statuses) != 1 || deref(got.Statuses[0].ID) != "p/doing" || got.Statuses[0].Issues != 6 || got.Statuses[0].Name != "Doing" {
		t.Errorf("the statuses are %+v", got.Statuses)
	}
}

// A report that cannot read everything tells of whole weeks, or of whole days.
func TestFlowLimit(t *testing.T) {
	for _, tc := range []struct {
		days  []string // on which issues were finished, the last one first
		weeks string
		left  int
	}{
		{[]string{"2027-03-16", "2027-03-15", "2027-03-02"}, "2027-03-01 2027-03-08 2027-03-15", 3},
		{[]string{"2027-03-16", "2027-03-15", "2027-03-09", "2027-03-02"}, "2027-03-08 2027-03-15", 3},
		{[]string{"2027-03-16", "2027-03-15", "2027-03-09", "2027-03-08"}, "2027-03-15", 2},
		{[]string{"2027-03-18", "2027-03-17", "2027-03-17", "2027-03-17"}, "2027-03-18", 1},
		{[]string{"2027-03-18", "2027-03-18", "2027-03-18", "2027-03-18"}, "2027-03-18", 3},
	} {
		r := flowReport{zone: time.UTC, weeks: []string{"2027-03-01", "2027-03-08", "2027-03-15"}}
		for _, day := range tc.days {
			r.issues = append(r.issues, finishedIssue{ResolvedAt: moment(t, day+"T12:00:00Z").UnixMilli()})
		}
		r.limit(3)
		if got := strings.Join(r.weeks, " "); got != tc.weeks || len(r.issues) != tc.left {
			t.Errorf("%v: weeks %s with %d issues, want %s with %d", tc.days, got, len(r.issues), tc.weeks, tc.left)
		}
	}
}

// The report counts what the issues show one by one.
func TestFlow(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		// A Monday, when it is still Sunday in New York and Sunday begins the week.
		e.at("2027-03-15T02:00:00Z")
		e.sql(`UPDATE users SET time_zone = 'America/New_York', week_start = 'sunday' WHERE id = ?`, e.owner.UserID)
		progress, done := ptr(e.p.status("In Progress")), ptr(e.p.status("Done"))
		var want []int64
		work := func(title, kind string, hours int64) IssueDetail {
			is := e.issue(title, IssueInput{TypeID: ptr(e.p.kind(kind))})
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: progress}))(t)
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: done}))(t)
			end := moment(t, "2027-03-10T12:00:00Z").UnixMilli()
			e.sql(`UPDATE events SET created_at = ? WHERE issue_id = ? AND new_value = ?`, end-hours*3_600_000, is.ID, *progress)
			e.sql(`UPDATE events SET created_at = ? WHERE issue_id = ? AND new_value = ?`, end, is.ID, *done)
			e.sql(`UPDATE issues SET resolved_at = ?, created_at = ? WHERE id = ?`, end, end-100*3_600_000, is.ID)
			return is
		}
		var last IssueDetail
		for n := range int64(6) {
			last = work(fmt.Sprint("Work ", n), "Task", n+1)
			want = append(want, *e.load(last.ID).SecondsTaken)
		}
		must(e.UpdateIssue(ctx, e.owner, last.ID, IssueInput{Archived: ptr(true)}))(t)
		work("Epic", "Epic", 90)
		gone := work("Gone", "Task", 90)
		e.ok(e.DeleteIssue(ctx, e.owner, gone.ID, false))
		early := work("Early", "Task", 90)
		e.sql(`UPDATE issues SET resolved_at = ? WHERE id = ?`, moment(t, "2026-12-27T04:59:59Z").UnixMilli(), early.ID)

		got := must(e.Flow(ctx, e.owner, e.p.ID))(t)
		if len(got.Weeks) != flowWeeks || got.From != "2026-12-27" || got.Weeks[11].Start != "2027-03-14" || !got.Weeks[11].IsOpen {
			t.Errorf("the weeks are %+v", got.Weeks)
		}
		if got.Finished != 6 || got.Unknown != 0 || got.Seconds == nil || *got.Seconds != *usual(want) || got.Weeks[10].Finished != 6 || *got.Weeks[10].Seconds != *usual(want) {
			t.Errorf("the report is %+v, the issues took %v", got, want)
		}
		i := slices.IndexFunc(got.Statuses, func(st FlowStatus) bool { return deref(st.ID) == *progress })
		if i < 0 || got.Statuses[i].Issues != 6 || got.Statuses[i].Seconds != *usual(want) {
			t.Errorf("the statuses are %+v", got.Statuses)
		}
		times := must(e.UsualTimes(ctx, e.owner, e.p.ID))(t)
		if len(times) != 1 || times[0] != (UsualTime{e.p.kind("Task"), *usual(want), 6}) {
			t.Errorf("usually it takes %+v", times)
		}
		for _, p := range must(e.Projects(ctx, e.owner, e.ws.ID, false))(t) {
			if p.ID == e.p.ID && p.FinishedRecently != 6 {
				t.Errorf("%d finished recently, want 6", p.FinishedRecently)
			}
		}
		// Nobody can tell any more whether In Progress meant work at that time.
		must(e.UpdateStatus(ctx, e.owner, e.p.status("In Review"), StatusInput{Category: ptr("todo")}))(t)
		if got := must(e.Flow(ctx, e.owner, e.p.ID))(t); got.Seconds != nil || got.Unknown != 6 {
			t.Errorf("after a change of the categories: %+v", got)
		}
	})
}

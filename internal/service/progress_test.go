package service

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// moment is a fixed time, written in UTC.
func moment(t *testing.T, text string) time.Time {
	t.Helper()
	return must(time.Parse(time.RFC3339, text))(t)
}

func same(a, b *int64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func TestDayIn(t *testing.T) {
	for _, tc := range []struct{ now, zone, want string }{
		{"2027-03-01T20:59:59Z", "Europe/Istanbul", "2027-03-01"},
		{"2027-03-01T21:00:00Z", "Europe/Istanbul", "2027-03-02"},
		{"2027-03-01T21:00:00Z", "UTC", "2027-03-01"},
		{"2027-01-01T04:59:59Z", "America/New_York", "2026-12-31"},
		{"2027-12-31T10:00:00Z", "Pacific/Kiritimati", "2028-01-01"},
		{"2027-03-01T21:00:00Z", "Nowhere/Unknown", "2027-03-01"},
	} {
		if got := dayIn(moment(t, tc.now), tc.zone); got != tc.want {
			t.Errorf("%s in %s is %s, want %s", tc.now, tc.zone, got, tc.want)
		}
	}
}

func TestEnter(t *testing.T) {
	const today, now = "2027-03-02", int64(5000)
	for _, tc := range []struct {
		name, was, category, start string
		resolved                   *int64
		wantStart                  string
		wantResolved               *int64
		began                      bool
	}{
		{"begins", "todo", inProgress, "", nil, today, nil, true},
		{"new and begun", "", inProgress, "", nil, today, nil, true},
		{"planned before", "todo", inProgress, "2027-02-01", nil, "2027-02-01", nil, false},
		{"planned for later", "todo", inProgress, "2027-04-01", nil, "2027-04-01", nil, false},
		{"goes on", inProgress, inProgress, "", nil, "", nil, false},
		{"back to the plan", inProgress, "todo", "2027-02-01", nil, "2027-02-01", nil, false},
		{"done at once", "todo", "done", "", nil, "", ptr(now), false},
		{"still done", "done", "done", "", ptr(int64(1)), "", ptr(int64(1)), false},
		{"opened again", "done", inProgress, "", ptr(int64(1)), today, nil, true},
	} {
		is := Issue{StartDate: optional(tc.start), ResolvedAt: tc.resolved}
		is.enter(tc.was, tc.category, today, now)
		if deref(is.StartDate) != tc.wantStart || is.Started != tc.began || !same(is.ResolvedAt, tc.wantResolved) {
			t.Errorf("%s: start %q, began %v, resolved %v", tc.name, deref(is.StartDate), is.Started, is.ResolvedAt)
		}
	}
}

func TestBeganAt(t *testing.T) {
	created := func(at int64) progressStep { return progressStep{Kind: "issue.created", Via: "web", At: at} }
	step := func(at int64, before, after string) progressStep {
		return progressStep{Kind: "issue.updated", Field: "status_id", Old: before, New: after, At: at}
	}
	moved := func(at int64) progressStep { return progressStep{Kind: "issue.updated", Field: "project_id", At: at} }
	imported := progressStep{Kind: "issue.created", Via: "import", At: 1}
	for _, tc := range []struct {
		name  string
		steps []progressStep
		want  int64 // 0 is not known
	}{
		{"the usual way", []progressStep{created(1), step(2, "todo", inProgress), step(3, inProgress, "done")}, 2},
		{"the first of several times", []progressStep{created(1), step(2, "todo", inProgress), step(3, inProgress, "todo"), step(4, "todo", inProgress)}, 2},
		{"created in progress", []progressStep{created(1), step(5, inProgress, "done")}, 1},
		{"done at once", []progressStep{created(1), step(5, "todo", "done")}, 0},
		{"no history", nil, 0},
		{"imported in progress", []progressStep{imported, step(5, inProgress, "done")}, 0},
		{"imported as planned", []progressStep{imported, step(5, "todo", inProgress), step(6, inProgress, "done")}, 5},
		{"through a status that is gone", []progressStep{created(1), step(2, "todo", ""), step(3, "", inProgress)}, 0},
		{"from a status that is gone", []progressStep{created(1), step(3, "", inProgress)}, 0},
		{"gone later", []progressStep{created(1), step(2, "todo", inProgress), step(3, inProgress, ""), step(4, "", "done")}, 2},
		{"begun by moving to another project", []progressStep{created(1), step(2, "backlog", "todo"), moved(4), step(5, inProgress, "done")}, 4},
		{"begun after it was moved, and perhaps before", []progressStep{created(1), moved(4), step(5, "todo", inProgress), step(6, inProgress, "done")}, 0},
		{"unclear before it was moved", []progressStep{created(1), moved(4), step(5, inProgress, "done")}, 0},
	} {
		got := beganAt(tc.steps)
		want := &tc.want
		if tc.want == 0 {
			want = nil
		}
		if !same(got, want) {
			t.Errorf("%s: %v, want %d", tc.name, got, tc.want)
		}
	}
}

// at sets the clock of the server.
func (e *env) at(text string) { e.clock = func() time.Time { return moment(e.t, text) } }

// However an issue comes into progress, it has a start date then.
func TestStartDateOfBegunWork(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		// In Istanbul the next day has begun already.
		e.at("2027-03-01T22:30:00Z")
		const today = "2027-03-02"
		e.sql(`UPDATE users SET time_zone = 'Europe/Istanbul' WHERE id = ?`, e.owner.UserID)
		todo, progress := e.p.status("Todo"), ptr(e.p.status("In Progress"))
		bot := e.agent(e.owner, "Bot")
		started := func(what, id string) {
			t.Helper()
			if got := deref(e.load(id).StartDate); got != today {
				t.Errorf("%s: starts %q, want %s", what, got, today)
			}
			h := must(e.History(ctx, e.owner, id, "", "", 50))(t)
			i := slices.IndexFunc(h, func(ev Event) bool { return ev.Field == "start_date" })
			if i < 0 || h[i].Via != "system" || h[i].ActorID != nil || deref(h[i].NewValue) != today {
				t.Errorf("%s: the history does not say that the system did it", what)
			}
		}

		is := e.issue("Update", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: progress}))(t)
		started("update", is.ID)
		is = e.issue("Agent", IssueInput{})
		must(e.MoveIssue(ctx, bot, is.ID, MoveInput{StatusID: progress}))(t)
		started("an agent, by the clock of its owner", is.ID)
		is = e.issue("Bulk", IssueInput{})
		if res := must(e.BulkIssues(ctx, e.owner, BulkInput{IDs: []string{is.ID}, Change: &IssueInput{StatusID: progress}}))(t); res.Changed != 1 {
			t.Errorf("the bulk change: %+v", res)
		}
		started("bulk", is.ID)
		is = e.issue("New", IssueInput{StatusID: progress})
		started("new", is.ID)
		e.sql(`UPDATE issues SET start_date = NULL WHERE id = ?`, is.ID)
		started("copy", must(e.DuplicateIssue(ctx, e.owner, is.ID, nil))(t).ID)

		planned := e.issue("Planned", IssueInput{StartDate: ptr("2027-01-05")})
		must(e.UpdateIssue(ctx, e.owner, planned.ID, IssueInput{StatusID: progress}))(t)
		must(e.UpdateIssue(ctx, e.owner, planned.ID, IssueInput{StatusID: &todo}))(t)
		if got := deref(e.load(planned.ID).StartDate); got != "2027-01-05" {
			t.Errorf("the planned start became %q", got)
		}

		// The other project has a status of its own for it, and in the end Todo counts as work.
		other := e.project("Other", "OTH")
		is = e.issue("Transfer", IssueInput{})
		must(e.TransferIssue(ctx, e.owner, is.ID, TransferInput{ProjectID: other.ID, StatusID: ptr(other.status("In Progress"))}))(t)
		started("transfer", is.ID)
		is = e.issue("Category", IssueInput{})
		must(e.UpdateStatus(ctx, e.owner, todo, StatusInput{Category: ptr(inProgress)}))(t)
		started("another category", is.ID)
	})
}

// Whoever uses a key says when the work is due, also for issues from before.
func TestKeysGiveDueDates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T12:00:00Z")
		progress := ptr(e.p.status("In Progress"))
		old, bulk, person, free := e.issue("Old", IssueInput{}), e.issue("Bulk", IssueInput{}), e.issue("Person", IssueInput{}), e.issue("Free", IssueInput{})
		part := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Part"), TypeID: ptr(e.p.kind("Subtask")), ParentID: &old.ID}))(t)
		bot := e.agent(e.owner, "Bot")
		must(e.MoveIssue(ctx, bot, free.ID, MoveInput{StatusID: progress}))(t)
		e.aged()
		must(e.RequireDates(ctx, e.owner, e.p.ID, true))(t)

		err := skip(e.UpdateIssue(ctx, bot, old.ID, IssueInput{StatusID: progress}))
		e.lacks(err, "due_date")
		if !strings.Contains(err.Error(), "Give due_date in the same call") {
			t.Errorf("%q does not say what to do", err)
		}
		if is := e.load(old.ID); is.StartDate != nil || is.StatusID == *progress {
			t.Error("a refused change left something behind")
		}
		must(e.UpdateIssue(ctx, bot, old.ID, IssueInput{Title: ptr("Old, but clear")}))(t)
		must(e.UpdateIssue(ctx, bot, old.ID, IssueInput{StatusID: progress, DueDate: ptr("2027-03-03")}))(t)
		if is := e.load(old.ID); deref(is.StartDate) != "2027-03-01" || deref(is.DueDate) != "2027-03-03" {
			t.Errorf("starts %v, due %v", is.StartDate, is.DueDate)
		}
		// What it gave it cannot take away again, not even by way of a subtask.
		e.lacks(skip(e.UpdateIssue(ctx, bot, old.ID, IssueInput{DueDate: ptr("")})), "due_date")
		must(e.UpdateIssue(ctx, bot, part.ID, IssueInput{StatusID: progress}))(t)
		e.lacks(skip(e.UpdateIssue(ctx, bot, part.ID, IssueInput{TypeID: ptr(e.p.kind("Task")), ParentID: ptr("")})), "due_date")
		// Work that went on without a date before is not held back.
		must(e.UpdateIssue(ctx, bot, free.ID, IssueInput{Title: ptr("Free, and clear")}))(t)
		e.refused(skip(e.UpdateIssue(ctx, bot, bulk.ID, IssueInput{StatusID: progress, DueDate: ptr("2027-02-28")})), "invalid")
		rows := must(e.Import(ctx, bot, e.ws.ID, ImportInput{ProjectID: e.p.ID, Data: []byte("title,status\nBegun,In Progress\nPlanned,Todo\n")}))(t)
		if rows.Created != 1 || len(rows.Failed) != 1 || rows.Failed[0].Row != 2 {
			t.Errorf("the import: %+v", rows)
		}
		res := must(e.BulkIssues(ctx, bot, BulkInput{IDs: []string{bulk.ID}, Change: &IssueInput{StatusID: progress}}))(t)
		if len(res.Failed) != 1 || res.Failed[0].Code != "standard_unmet" {
			t.Errorf("the bulk change: %+v", res)
		}
		// The browser asks people afterwards.
		must(e.MoveIssue(ctx, e.owner, person.ID, MoveInput{StatusID: progress}))(t)

		// Without a backlog the copy of undated work starts where new issues do.
		e.ok(e.DeleteStatus(ctx, e.owner, e.p.status("Backlog"), e.p.status("Todo")))
		twin := must(e.DuplicateIssue(ctx, bot, person.ID, nil))(t)
		if twin.StatusID != e.p.status("Todo") {
			t.Errorf("the copy is in %s", twin.StatusID)
		}
	})
}

func TestSecondsTaken(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		progress, done := ptr(e.p.status("In Progress")), ptr(e.p.status("Done"))
		is := e.issue("Work", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: progress}))(t)
		if got := e.load(is.ID).SecondsTaken; got != nil {
			t.Errorf("open work took %d", *got)
		}
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: done}))(t)
		begun, ended := moment(t, "2027-03-01T22:00:00Z").UnixMilli(), moment(t, "2027-03-03T02:00:00Z").UnixMilli()
		e.sql(`UPDATE events SET created_at = ? WHERE issue_id = ? AND new_value = ?`, begun, is.ID, *progress)
		e.sql(`UPDATE issues SET resolved_at = ? WHERE id = ?`, ended, is.ID)
		if got := e.load(is.ID).SecondsTaken; got == nil || *got != 28*3600 {
			t.Errorf("it took %v seconds, want 28 hours", got)
		}
		if got := e.issue("At once", IssueInput{StatusID: done}).SecondsTaken; got != nil {
			t.Errorf("what was never in progress took %d", *got)
		}
		// Nobody can tell any more whether In Progress meant work at that time.
		must(e.UpdateStatus(ctx, e.owner, e.p.status("In Review"), StatusInput{Category: ptr("todo")}))(t)
		if got := e.load(is.ID).SecondsTaken; got != nil {
			t.Errorf("after a change of the categories it took %d", *got)
		}
	})
}

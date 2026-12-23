package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// does runs a request of a and returns what the header of its answer would say.
func (e *env) does(fn func(ctx context.Context) error) string {
	e.t.Helper()
	ctx := WithAction(e.t.Context())
	e.ok(fn(ctx))
	return ActionID(ctx)
}

func (e *env) changes(a Actor, id string, in IssueInput) string {
	e.t.Helper()
	return e.does(func(ctx context.Context) error { return skip(e.UpdateIssue(ctx, a, id, in)) })
}

// undone takes actions back and writes the answer as text: "NOVA-1: priority; NOVA-2: status_id changed".
func (e *env) undone(a Actor, actions ...string) string {
	e.t.Helper()
	ctx := WithAction(e.t.Context())
	got := must(e.Undo(ctx, a, UndoInput{ActionIDs: actions}))(e.t)
	if id := ActionID(ctx); id != "" {
		e.t.Error("taking back can be taken back")
	}
	return summary(got.Changed, got.Skipped)
}

func summary(changed []UndoneIssue, skipped []UndoSkipped) string {
	var out []string
	for _, c := range changed {
		out = append(out, c.Key+": "+strings.Join(c.Fields, " "))
	}
	for _, s := range skipped {
		out = append(out, s.Key+": "+s.Field+" "+s.Reason)
	}
	return strings.Join(out, "; ")
}

func (e *env) same(what, got, want string) {
	e.t.Helper()
	if got != want {
		e.t.Errorf("%s: got %q, want %q", what, got, want)
	}
}

func TestUndo(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		todo, doing, done := e.p.status("Todo"), e.p.status("In Progress"), e.p.status("Done")
		mia := e.join("Mia Member", "member")
		one := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("one")}))(t).ID
		two := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("two")}))(t).ID
		three := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("three")}))(t).ID
		sprint := must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr("One")}))(t).ID

		// Everything at once, with the start date that Kura set and a label by somebody else.
		is := e.issue("One", IssueInput{StatusID: &todo, LabelIDs: &[]string{one}})
		id := e.changes(e.owner, is.ID, IssueInput{StatusID: &doing, Priority: ptr("high"), AssigneeID: &mia.UserID, SprintID: &sprint,
			DueDate: ptr("2099-01-31"), LabelIDs: &[]string{two}, Archived: ptr(true)})
		if got := e.load(is.ID); got.StartDate == nil {
			t.Fatal("the start date was not set")
		}
		must(e.UpdateIssue(ctx, mia, is.ID, IssueInput{AddLabels: &[]string{three}}))(t)
		e.same("all", e.undone(e.owner, id), is.Key+": status_id priority assignee_id sprint_id start_date due_date label_ids archived_at")
		got := e.load(is.ID)
		labels := []string{one, three}
		slices.Sort(labels)
		if got.StatusID != todo || got.Priority != "none" || got.AssigneeID != nil || got.SprintID != nil || got.StartDate != nil || got.DueDate != nil ||
			got.ArchivedAt != nil || !slices.Equal(got.LabelIDs, labels) {
			t.Errorf("taken back it is %+v", got.Issue)
		}
		var again []string
		for _, field := range undoFields {
			again = append(again, is.Key+": "+field+" changed")
		}
		e.same("again", e.undone(e.owner, id), strings.Join(again, "; "))

		// Somebody changed one field since, also when it has the same value again.
		id = e.changes(e.owner, is.ID, IssueInput{StatusID: &doing, Priority: ptr("high")})
		must(e.UpdateIssue(ctx, mia, is.ID, IssueInput{StatusID: &done}))(t)
		must(e.UpdateIssue(ctx, mia, is.ID, IssueInput{StatusID: &doing}))(t)
		out := must(e.Undo(ctx, e.owner, UndoInput{ActionIDs: []string{id}}))(t)
		e.same("one field", summary(out.Changed, out.Skipped), is.Key+": priority; "+is.Key+": status_id changed")
		if by := deref(out.Skipped[0].By); by != mia.UserID {
			t.Errorf("changed by %q", by)
		}
		if got := e.load(is.ID); got.StartDate == nil || got.StatusID != doing {
			t.Error("the start date of work that goes on is gone")
		}
	})
}

func TestUndoIsForOneself(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia := e.join("Mia Member", "member")
		is := e.issue("One", IssueInput{})
		id := e.changes(mia, is.ID, IssueInput{Priority: ptr("high")})
		for _, a := range []Actor{e.key(mia, "", nil), e.agent(mia, "Bot")} {
			e.refused(skip(e.Undo(ctx, a, UndoInput{ActionIDs: []string{id}})), "session_required")
		}
		e.same("by somebody else", e.undone(e.owner, id, "unknown"), "")

		e.clock = func() time.Time { return time.Now().Add(undoTime + time.Minute) }
		e.same("too late", e.undone(mia, id), "")
		e.clock = time.Now

		e.sql(`UPDATE workspace_members SET role = 'viewer' WHERE user_id = ?`, mia.UserID)
		e.same("a viewer", e.undone(mia, id), is.Key+": priority no_access")
		e.sql(`DELETE FROM workspace_members WHERE user_id = ?`, mia.UserID)
		e.same("somebody who left", e.undone(mia, id), ": priority no_access")
		if got := e.load(is.ID); got.Priority != "high" {
			t.Errorf("the priority is %s", got.Priority)
		}
	})
}

func TestUndoSkips(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		todo, doing, done := e.p.status("Todo"), e.p.status("In Progress"), e.p.status("Done")

		// The next one of a series is there, also when the rule came with the same change.
		for _, in := range []IssueInput{{}, {Recurrence: ptr("1w")}} {
			is := e.issue("Weekly", IssueInput{StatusID: &todo, Recurrence: map[bool]*string{true: ptr("1w")}[in.Recurrence == nil]})
			in.StatusID, in.Priority = &done, ptr("low")
			id := e.changes(e.owner, is.ID, in)
			e.same("a series", e.undone(e.owner, id), is.Key+": priority; "+is.Key+": status_id repeated")
		}
		// Finished again by an undo, it makes no copy and keeps its rule.
		is := e.issue("Again", IssueInput{StatusID: &done})
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Recurrence: ptr("1w")}))(t)
		id := e.changes(e.owner, is.ID, IssueInput{StatusID: &todo})
		before := e.count(`SELECT COUNT(*) FROM issues`)
		e.same("reopened", e.undone(e.owner, id), is.Key+": status_id")
		if got := e.load(is.ID); got.ResolvedAt == nil || deref(got.Recurrence) != "1w" || e.count(`SELECT COUNT(*) FROM issues`) != before {
			t.Errorf("finished again it is %+v", got.Issue)
		}

		// An agent has begun.
		bot := e.agent(e.owner, "Bot")
		is = e.issue("For an agent", IssueInput{StatusID: &todo})
		id = e.changes(e.owner, is.ID, IssueInput{AssigneeID: &bot.UserID, Priority: ptr("high")})
		must(e.AddComment(ctx, bot, is.ID, "", "I start", ""))(t)
		e.same("begun", e.undone(e.owner, id), is.Key+": priority; "+is.Key+": assignee_id begun")

		// What it was is gone.
		extra := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Extra"), Category: ptr("todo")}))(t).ID
		sprint := must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr("One"), StartDate: ptr(day(0)), EndDate: ptr(day(7))}))(t).ID
		label := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("one")}))(t).ID
		kept := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("two")}))(t).ID
		gus := e.join("Gus Gone", "member")
		is = e.issue("Old places", IssueInput{StatusID: &extra, SprintID: &sprint, AssigneeID: &gus.UserID, LabelIDs: &[]string{label, kept}})
		id = e.changes(e.owner, is.ID, IssueInput{StatusID: &doing, SprintID: ptr(""), AssigneeID: ptr(""), LabelIDs: &[]string{}})
		e.ok(e.DeleteStatus(ctx, e.owner, extra, todo))
		must(e.StartSprint(ctx, e.owner, sprint, nil, nil))(t)
		must(e.CloseSprint(ctx, e.owner, sprint, ""))(t)
		e.sql(`DELETE FROM workspace_members WHERE user_id = ?`, gus.UserID)
		e.sql(`DELETE FROM labels WHERE id = ?`, label)
		k := is.Key + ": "
		e.same("gone", e.undone(e.owner, id), k+"label_ids; "+k+"status_id gone; "+k+"assignee_id gone; "+k+"sprint_id gone; "+k+"label_ids gone")
		if got := e.load(is.ID); got.StartDate == nil || !slices.Equal(got.LabelIDs, []string{kept}) {
			t.Errorf("with old places gone it is %+v", got.Issue)
		}

		is = e.issue("Trash", IssueInput{})
		id = e.changes(e.owner, is.ID, IssueInput{Priority: ptr("high")})
		e.ok(e.DeleteIssue(ctx, e.owner, is.ID, false))
		e.same("in the trash", e.undone(e.owner, id), is.Key+": priority gone")

		// A date that would contradict the other one now.
		is = e.issue("Dates", IssueInput{DueDate: ptr("2099-01-10")})
		id = e.changes(e.owner, is.ID, IssueInput{DueDate: ptr("2099-01-20")})
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StartDate: ptr("2099-01-15")}))(t)
		e.same("dates", e.undone(e.owner, id), is.Key+": due_date changed")
	})
}

// The rules were met when the issue was like that.
func TestUndoAsksNoRules(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		todo, doing, done := e.p.status("Todo"), e.p.status("In Progress"), e.p.status("Done")
		is, box := e.issue("One", IssueInput{StatusID: &done}), e.issue("Two", IssueInput{StatusID: &doing})
		first := e.changes(e.owner, is.ID, IssueInput{StatusID: &todo})
		second := e.changes(e.owner, box.ID, IssueInput{StatusID: &todo, DueDate: ptr("2099-01-10")})
		must(e.SetTransitions(ctx, e.owner, e.p.ID, []TransitionInput{{ToStatusID: todo}}))(t)
		e.standards(true)
		e.asks(e.p, DoneChecked)
		e.same("both", e.undone(e.owner, first, second), is.Key+": status_id; "+box.Key+": status_id due_date")
	})
}

// A series that ended because the issue is a duplicate goes on when that is taken back.
func TestUndoDuplicate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, todo := t.Context(), e.p.status("Todo")
		one, two := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{StatusID: &todo, Recurrence: ptr("1w")})
		id := e.does(func(ctx context.Context) error {
			return skip(e.CloseDuplicate(ctx, e.owner, two.ID, "duplicates", one.ID))
		})
		e.same("a duplicate", e.undone(e.owner, id), two.Key+": status_id")
		if got := e.load(two.ID); got.ResolvedAt != nil || got.StatusID != todo || deref(got.Recurrence) != "1w" {
			t.Errorf("taken back it is %+v", got.Issue)
		}

		// Opened by mistake, it is the duplicate again that it was.
		three := e.issue("Three", IssueInput{})
		must(e.CloseDuplicate(ctx, e.owner, three.ID, "duplicates", one.ID))(t)
		id = e.changes(e.owner, three.ID, IssueInput{StatusID: &todo})
		e.same("opened", e.undone(e.owner, id), three.Key+": status_id")
		four := e.issue("Four", IssueInput{})
		must(e.CloseDuplicate(ctx, e.owner, one.ID, "duplicates", four.ID))(t)
		e.refused(skip(e.CloseDuplicate(ctx, e.owner, four.ID, "duplicates", three.ID)), "duplicate_circle")
	})
}

func TestUndoMany(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		todo, done := e.p.status("Todo"), e.p.status("Done")
		mia := e.join("Mia Member", "member")
		var ids, actions []string
		for i := range 6 {
			ids = append(ids, e.issue(fmt.Sprint("Issue ", i), IssueInput{StatusID: &todo}).ID)
		}
		// The web app sends a large selection in parts.
		for part := range slices.Chunk(ids, 3) {
			actions = append(actions, e.does(func(ctx context.Context) error {
				return skip(e.BulkIssues(ctx, e.owner, BulkInput{IDs: part, Change: &IssueInput{StatusID: &done}}))
			}))
		}
		must(e.UpdateIssue(ctx, mia, ids[4], IssueInput{StatusID: ptr(e.p.status("In Review"))}))(t)
		got := must(e.Undo(ctx, e.owner, UndoInput{ActionIDs: actions}))(t)
		if len(got.Changed) != 5 || len(got.Skipped) != 1 || got.Skipped[0].ID != ids[4] || deref(got.Skipped[0].By) != mia.UserID {
			t.Errorf("of six changed back: %+v", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM issues WHERE status_id = ?`, todo); n != 5 {
			t.Errorf("%d are in Todo again", n)
		}
	})
}

// What goes back, without a database. The last change of a field comes last.
func TestNewUndo(t *testing.T) {
	event := func(field, before, after, action, actor string) Event {
		return Event{ID: store.NewID(), Field: field, OldValue: optional(before), NewValue: optional(after), ActionID: optional(action), ActorID: optional(actor), CreatedAt: 1000}
	}
	at := func(ms int64) *int64 { return &ms }
	for _, tt := range []struct {
		what   string
		is     Issue
		events []Event
		want   string
	}{
		{"twice in one request", Issue{StatusID: "c"}, []Event{event("status_id", "a", "b", "x", ""), event("status_id", "b", "c", "x", "me")}, "status_id=a"},
		{"there and back in one request", Issue{StatusID: "a"}, []Event{event("status_id", "a", "b", "x", "me"), event("status_id", "b", "a", "x", "me")}, ""},
		{"with somebody between", Issue{StatusID: "d"}, []Event{event("status_id", "a", "b", "x", "me"), event("status_id", "b", "c", "", "mia"), event("status_id", "c", "d", "x", "me")}, "status_id=c"},
		{"somebody after", Issue{StatusID: "c"}, []Event{event("status_id", "a", "b", "x", "me"), event("status_id", "b", "c", "", "mia")}, "status_id changed mia"},
		{"changed without a trace", Issue{StatusID: "c"}, []Event{event("status_id", "a", "b", "x", "me")}, "status_id changed "},
		{"an agent that had it before", Issue{StatusID: "b", ClaimedAt: at(999)}, []Event{event("status_id", "a", "b", "x", "me")}, "status_id=a"},
		{"an agent that began since", Issue{StatusID: "b", ClaimedAt: at(1000)}, []Event{event("status_id", "a", "b", "x", "me")}, "status_id begun "},
		{"labels one by one", Issue{LabelIDs: []string{"new", "other"}},
			[]Event{event("label_ids", "old", "new", "x", "me"), event("label_ids", "new", "new,other", "", "mia")}, "+old -new"},
		{"a label that somebody touched", Issue{LabelIDs: []string{"new", "old"}},
			[]Event{event("label_ids", "old", "new", "x", "me"), event("label_ids", "new", "new,old", "", "mia")}, "-new label_ids changed mia"},
		{"a label that is deleted", Issue{LabelIDs: []string{}}, []Event{event("label_ids", "", "new", "x", "me")}, ""},
		{"both dates against each other", Issue{StartDate: ptr("2030-01-05"), DueDate: ptr("2030-01-09")},
			[]Event{event("start_date", "2030-01-10", "2030-01-05", "x", "me"), event("due_date", "2030-01-20", "2030-01-09", "", "mia")}, "start_date changed mia"},
	} {
		u := newUndo(tt.is, tt.events, []string{"x"}, false)
		u.settleDates()
		var got []string
		for _, field := range undoFields {
			if value, ok := u.back[field]; ok {
				got = append(got, field+"="+value)
			}
		}
		for _, id := range u.add {
			got = append(got, "+"+id)
		}
		for _, id := range u.drop {
			got = append(got, "-"+id)
		}
		for _, s := range u.skipped {
			got = append(got, s.Field+" "+s.Reason+" "+deref(s.By))
		}
		if text := strings.Join(got, " "); text != tt.want {
			t.Errorf("%s: got %q, want %q", tt.what, text, tt.want)
		}
	}
}

// What the history of the fields does not say, but what the issue was like all the same.
func TestUndoBringsBackTheAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		todo, done := e.p.status("Todo"), e.p.status("Done")
		mia, bot := e.join("Mia Member", "member"), e.agent(e.owner, "Bot")
		own, _ := e.hook(nowhere, "", bot.UserID, "agent.assigned", "agent.stopped")
		writes := func(id string) error { return skip(e.AddComment(ctx, bot, id, "", "I go on", "")) }

		is := e.issue("Stopped", IssueInput{StatusID: &todo})
		must(e.ClaimIssue(ctx, bot, is.ID, ClaimInput{}))(t)
		e.stop(is.Issue, e.owner)
		// More than once, and with both at the same time.
		for _, in := range []IssueInput{{StatusID: &done}, {AssigneeID: ptr("")}, {StatusID: &done}, {StatusID: &done, AssigneeID: &mia.UserID}} {
			id := e.changes(mia, is.ID, in)
			if got := e.state(is.ID); got != "" {
				t.Fatalf("changed, the agent is %s", got)
			}
			e.queued(own)
			e.undone(mia, id)
			if got := e.load(is.ID); deref(got.AgentState) != agentStopped || deref(got.AssigneeID) != bot.UserID || got.Stop == nil || deref(got.Stop.By) != mia.UserID {
				t.Errorf("taken back it is %+v, stopped %+v", got.Issue, got.Stop)
			}
			e.refused(writes(is.ID), "stopped")
			if got := kinds(e.queued(own)); strings.Contains(got, "agent.assigned") {
				t.Errorf("the stopped agent hears %q", got)
			}
		}
		// One that was started again before is not stopped by it.
		must(e.ResendAgent(ctx, mia, is.ID))(t)
		e.undone(mia, e.changes(mia, is.ID, IssueInput{StatusID: &done}))
		e.ok(writes(is.ID))
		// A stop that came after a change of another field stays as it is.
		id := e.changes(mia, is.ID, IssueInput{Priority: ptr("high")})
		e.stop(is.Issue, e.owner)
		e.undone(mia, id)
		if got := e.load(is.ID); got.Stop == nil || deref(got.Stop.By) != e.owner.UserID {
			t.Errorf("after another field the stop is %+v", got.Stop)
		}

		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentApproval: ptr(true)}))(t)
		asked := must(e.CreateIssue(ctx, mia, e.p.ID, IssueInput{Title: ptr("Ask first"), AssigneeID: &bot.UserID}))(t)
		for range 2 {
			e.undone(e.owner, e.changes(e.owner, asked.ID, IssueInput{StatusID: &done}))
			if got := e.state(asked.ID); got != agentNeedsApproval {
				t.Errorf("taken back the agent is %q", got)
			}
			e.refused(skip(e.ClaimIssue(ctx, bot, asked.ID, ClaimInput{})), "approval_needed")
		}
		must(e.ApproveAgent(ctx, e.owner, asked.ID))(t)
		e.undone(e.owner, e.changes(e.owner, asked.ID, IssueInput{StatusID: &done}))
		must(e.ClaimIssue(ctx, bot, asked.ID, ClaimInput{}))(t)
	})
}

func TestUndoBringsBackTheTimes(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		todo, done := e.p.status("Todo"), e.p.status("Done")

		// A series for the last day of the month goes on so.
		series := e.issue("Monthly", IssueInput{DueDate: ptr("2099-01-31"), Recurrence: ptr("1m")})
		next := func(is IssueDetail) IssueDetail {
			t.Helper()
			must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &done}))(t)
			var id string
			e.ok(e.DB.Q().Get(ctx, &id, `SELECT id FROM issues WHERE title = 'Monthly' AND resolved_at IS NULL`))
			return e.load(id)
		}
		short := next(series)
		e.same("a short month", deref(short.DueDate), "2099-02-28")
		e.same("another day", e.undone(e.owner, e.changes(e.owner, short.ID, IssueInput{DueDate: ptr("2099-02-20")})), short.Key+": due_date")
		original := e.issue("Original", IssueInput{})
		id := e.does(func(ctx context.Context) error {
			return skip(e.CloseDuplicate(ctx, e.owner, short.ID, "duplicates", original.ID))
		})
		e.same("a duplicate", e.undone(e.owner, id), short.Key+": status_id")
		long := next(short)
		e.same("the month after", deref(long.DueDate), "2099-03-31")
		// For good it is another day, and a rule alone cannot be taken back.
		april := next(long)
		must(e.UpdateIssue(ctx, e.owner, april.ID, IssueInput{DueDate: ptr("2099-04-29")}))(t)
		if got := next(april); deref(got.DueDate) != "2099-05-29" {
			t.Errorf("moved for good it goes on at %s", deref(got.DueDate))
		}
		other := e.issue("Other", IssueInput{DueDate: ptr("2099-02-28"), Recurrence: ptr("1m")})
		e.sql(`UPDATE issues SET recurrence_day = 31 WHERE id = ?`, other.ID)
		e.same("a rule", e.changes(e.owner, other.ID, IssueInput{Recurrence: ptr("2m")}), "")

		// Opened by mistake, it was finished when it was, and is in the release that it was in.
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ReleaseAuto: ptr(true)}))(t)
		before := e.issue("Before", IssueInput{StatusID: &done})
		first := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.0")}))(t).ID
		within := e.issue("Within", IssueInput{StatusID: &done})
		earlier := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.9"), ReleaseDate: ptr("2099-01-01")}))(t).ID
		for _, tt := range []struct {
			is   IssueDetail
			want []string
		}{{before, []string{}}, {within, []string{first}}} {
			e.sql(`UPDATE issues SET resolved_at = 1900000000000 WHERE id = ?`, tt.is.ID)
			for range 2 {
				id := e.changes(e.owner, tt.is.ID, IssueInput{StatusID: &todo})
				if got := e.load(tt.is.ID); len(got.ReleaseIDs) != 0 {
					t.Errorf("%s is open and in %v", tt.is.Title, got.ReleaseIDs)
				}
				e.undone(e.owner, id)
				if got := e.load(tt.is.ID); got.ResolvedAt == nil || *got.ResolvedAt != 1900000000000 || !slices.Equal(got.ReleaseIDs, tt.want) {
					t.Errorf("%s was finished at %v and is in %v, want %v", tt.is.Title, got.ResolvedAt, got.ReleaseIDs, tt.want)
				}
			}
			// It joined by itself, so it leaves by itself.
			must(e.UpdateIssue(ctx, e.owner, tt.is.ID, IssueInput{StatusID: &todo}))(t)
			if got := e.load(tt.is.ID); len(got.ReleaseIDs) != 0 {
				t.Errorf("%s is open for good and in %v", tt.is.Title, got.ReleaseIDs)
			}
		}
		must(e.UpdateIssue(ctx, e.owner, before.ID, IssueInput{StatusID: &done}))(t)
		if got := e.load(before.ID); !slices.Equal(got.ReleaseIDs, []string{earlier}) {
			t.Errorf("finished anew it is in %v", got.ReleaseIDs)
		}
	})
}

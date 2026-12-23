package service

import (
	"slices"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// told lists who was told that the children of an issue are finished, with the reason.
func (e *env) told(id string) []string {
	e.t.Helper()
	var out []string
	e.ok(e.DB.Q().Select(e.t.Context(), &out, `SELECT u.name || ':' || COALESCE(ev.new_value, '') FROM notifications n JOIN events ev ON ev.id = n.event_id
		JOIN users u ON u.id = n.user_id WHERE ev.issue_id = ? AND ev.kind = 'issue.children_done' ORDER BY ev.id, u.name`, id))
	return out
}

func TestLastChild(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		done, todo := e.p.status("Done"), e.p.status("Todo")
		epic, task := e.p.kind("Epic"), e.p.kind("Task")
		mia, bot := e.join("Mia Member", "member"), e.agent(e.owner, "Bot")
		under := func(parent IssueDetail, title string, in IssueInput) IssueDetail {
			t.Helper()
			in.ParentID, in.TypeID = &parent.ID, &task
			return e.issue(title, in)
		}
		finish := func(is IssueDetail) string { t.Helper(); return e.changes(e.owner, is.ID, IssueInput{StatusID: &done}) }
		set := func(choice string) {
			t.Helper()
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ParentDone: &choice}))(t)
		}
		is := func(what string, parent IssueDetail, finished bool, told ...string) {
			t.Helper()
			if got := e.load(parent.ID); (got.ResolvedAt != nil) != finished || !slices.Equal(e.told(parent.ID), told) {
				t.Errorf("%s: finished %v, told %q; want %v, %q", what, got.ResolvedAt != nil, e.told(parent.ID), finished, told)
			}
		}

		off := e.issue("Off", IssueInput{TypeID: &epic})
		finish(under(off, "Child", IssueInput{}))
		is("off", off, false)

		set(parentTell)
		mias, bots := e.issue("Mia's", IssueInput{TypeID: &epic, AssigneeID: &mia.UserID}), e.issue("The bot's", IssueInput{TypeID: &epic, AssigneeID: &bot.UserID})
		first, second, trashed := under(mias, "First", IssueInput{}), under(mias, "Second", IssueInput{}), under(mias, "Trashed", IssueInput{})
		e.ok(e.DeleteIssue(ctx, e.owner, trashed.ID, false))
		finish(second)
		is("one is open", mias, false)
		finish(first)
		is("both, in the other order", mias, false, "Mia Member:")
		finish(under(bots, "Child", IssueInput{}))
		is("an agent has it", bots, false, "Olga Owner:")

		// The child was one of so many that moved at once that these are told together.
		merged := e.issue("Merged", IssueInput{TypeID: &epic, AssigneeID: &mia.UserID})
		child := under(merged, "Child", IssueInput{}).Issue
		kura := systemActor
		kura.Quiet = true
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.changeIssue(ctx, q, kura, projectAccess{Project: e.p.Project, Level: canWrite}, &child, IssueInput{StatusID: &done})
		}))
		is("with many others", merged, false, "Mia Member:")

		// Up level by level, with Kura as the one who did it.
		set(parentFinish)
		top := e.issue("Top", IssueInput{TypeID: &epic})
		story := under(top, "Story", IssueInput{})
		sub := e.issue("Sub", IssueInput{ParentID: &story.ID, TypeID: ptr(e.p.kind("Subtask"))})
		action := finish(sub)
		is("the parent", story, true)
		is("its parent", top, true)
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND field = 'status_id' AND actor_id IS NULL AND via = 'system'`, top.ID); n != 1 {
			t.Errorf("the history names Kura %d times", n)
		}
		// All of it goes back, but for the one that somebody touched.
		must(e.UpdateIssue(ctx, mia, top.ID, IssueInput{StatusID: &todo}))(t)
		must(e.UpdateIssue(ctx, mia, top.ID, IssueInput{StatusID: &done}))(t)
		e.same("taken back", e.undone(e.owner, action), sub.Key+": status_id; "+story.Key+": status_id; "+top.Key+": status_id changed")
		is("after that", story, false)

		// The next one of a series is an open child.
		series := e.issue("Series", IssueInput{TypeID: &epic})
		finish(under(series, "Weekly", IssueInput{Recurrence: ptr("1w")}))
		is("a series", series, false)

		// The work of a duplicate goes on in the parent itself.
		original := e.issue("Original", IssueInput{TypeID: &epic})
		must(e.CloseDuplicate(ctx, e.owner, under(original, "The same", IssueInput{}).ID, "duplicates", original.ID))(t)
		is("a duplicate of the parent", original, false, "Olga Owner:")

		// What is against it is said instead, and holds back no child.
		busy := e.issue("Busy", IssueInput{TypeID: &epic, AssigneeID: &bot.UserID})
		must(e.AddComment(ctx, bot, busy.ID, "", "On it", ""))(t)
		finish(under(busy, "Child", IssueInput{}))
		is("an agent works on it", busy, false, "Olga Owner:held")
		strict := e.issue("Strict", IssueInput{TypeID: &epic})
		last := under(strict, "Child", IssueInput{})
		e.standards(true)
		must(e.SetProjectStandard(ctx, e.owner, e.p.ID, epic, StandardInput{Done: &[]string{DoneChecked}, NewOnly: ptr(false)}))(t)
		e.asks(e.p)
		finish(last)
		is("a rule before done", strict, false, "Olga Owner:done_unmet")
		if got := e.load(last.ID); got.ResolvedAt == nil {
			t.Error("the child was held back")
		}
	})
}

// The last child is no way for an agent around a stop or a plan.
func TestLastChildOfAgent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		done, sub := e.p.status("Done"), e.p.kind("Subtask")
		bot, other := e.agent(e.owner, "Bot"), e.agent(e.owner, "Other")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ParentDone: ptr(parentFinish)}))(t)
		under := func(a Actor, parent IssueDetail) IssueDetail {
			t.Helper()
			return must(e.CreateIssue(ctx, a, e.p.ID, IssueInput{Title: ptr("Child"), ParentID: &parent.ID, TypeID: &sub}))(t)
		}
		finish := func(a Actor, is IssueDetail) {
			t.Helper()
			must(e.UpdateIssue(ctx, a, is.ID, IssueInput{StatusID: &done}))(t)
		}
		open := func(what string, parent IssueDetail, reason string) {
			t.Helper()
			if got := e.load(parent.ID); got.ResolvedAt != nil || !slices.Equal(e.told(parent.ID), []string{"Olga Owner:" + reason}) {
				t.Errorf("%s: finished %v, told %q", what, got.ResolvedAt != nil, e.told(parent.ID))
			}
		}
		for _, a := range []Actor{bot, other, e.key(e.owner, "", nil), e.owner} {
			stopped := e.issue("Stopped", IssueInput{})
			must(e.ClaimIssue(ctx, bot, stopped.ID, ClaimInput{}))(t)
			e.stop(stopped.Issue, e.owner)
			finish(a, under(a, stopped))
			if open("stopped", stopped, "stopped"); e.state(stopped.ID) != agentStopped {
				t.Errorf("after the last child of %s the agent is %s", a.Name, e.state(stopped.ID))
			}
		}

		epic, task := e.p.kind("Epic"), e.p.kind("Task")
		e.planFirst(task, true)
		planned := e.issue("Planned", IssueInput{})
		finish(bot, under(bot, planned))
		open("without a plan", planned, "plan_needed")
		// Also one level further up, where Kura finishes the one between.
		e.planFirst(task, false)
		e.planFirst(epic, true)
		top := e.issue("Top", IssueInput{TypeID: &epic})
		story := e.issue("Story", IssueInput{TypeID: &task, ParentID: &top.ID})
		finish(bot, under(bot, story))
		if e.load(story.ID).ResolvedAt == nil {
			t.Error("the one between is open")
		}
		open("two levels up", top, "plan_needed")
		// A person needs none.
		alone := e.issue("Alone", IssueInput{TypeID: &epic})
		finish(e.owner, e.issue("Child", IssueInput{TypeID: &task, ParentID: &alone.ID}))
		if e.load(alone.ID).ResolvedAt == nil {
			t.Error("the last child of a person did not finish the parent")
		}
	})
}

func TestArchiveFinished(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		done, epic, task := e.p.status("Done"), e.p.kind("Epic"), e.p.kind("Task")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ArchiveAfter: ptr(int64(7))}))(t)
		sprint := must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr("One")}))(t).ID
		must(e.StartSprint(ctx, e.owner, sprint, ptr(day(0)), ptr(day(7))))(t)
		release := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.0")}))(t).ID

		old, fresh := e.issue("Old", IssueInput{StatusID: &done}), e.issue("Fresh", IssueInput{StatusID: &done})
		e.issue("Open", IssueInput{})
		e.issue("In the sprint", IssueInput{StatusID: &done, SprintID: &sprint})
		e.issue("In a release", IssueInput{StatusID: &done, ReleaseIDs: &[]string{release}})
		parent := e.issue("Parent", IssueInput{StatusID: &done, TypeID: &epic})
		e.issue("Open child", IssueInput{ParentID: &parent.ID, TypeID: &task})
		other := e.project("Atlas", "ATL")
		must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Elsewhere"), StatusID: ptr(other.status("Done"))}))(t)

		const at = int64(1_900_000_000_000)
		now := time.UnixMilli(at).Add(7 * 24 * time.Hour)
		e.sql(`UPDATE issues SET resolved_at = ? WHERE resolved_at IS NOT NULL`, at)
		e.sql(`UPDATE issues SET resolved_at = ? WHERE id = ?`, at+1, fresh.ID)
		e.clock = func() time.Time { return now }
		if got := must(e.CountRipe(ctx, e.owner, e.p.ID, 7))(t); got.Count != 1 {
			t.Errorf("%d would be archived", got.Count)
		}
		notices := e.count(`SELECT COUNT(*) FROM notifications`)
		for _, tt := range []struct {
			what string
			now  time.Time
			want int
		}{{"a moment before", now.Add(-time.Millisecond), 0}, {"on time", now, 1}, {"again", now, 1}, {"a moment later", now.Add(time.Millisecond), 2}} {
			e.ok(e.ArchiveFinished(ctx, tt.now))
			if n := e.count(`SELECT COUNT(*) FROM events WHERE field = 'archived_at' AND actor_id IS NULL AND via = 'system'`); n != tt.want {
				t.Errorf("%s: %d archived, want %d", tt.what, n, tt.want)
			}
		}
		if e.load(old.ID).ArchivedAt == nil || e.load(parent.ID).ArchivedAt != nil {
			t.Error("the wrong ones are archived")
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications`); n != notices {
			t.Error("somebody was told")
		}

		// Somebody wants to see it, until it is finished anew.
		archived := func() bool { t.Helper(); return e.load(old.ID).ArchivedAt != nil }
		must(e.UpdateIssue(ctx, e.owner, old.ID, IssueInput{Archived: ptr(false)}))(t)
		e.sql(`UPDATE events SET created_at = ? WHERE issue_id = ? AND field = 'archived_at' AND new_value IS NULL`, at+2, old.ID)
		e.ok(e.ArchiveFinished(ctx, now.Add(time.Hour)))
		if got := must(e.CountRipe(ctx, e.owner, e.p.ID, 7))(t); archived() || got.Count != 0 {
			t.Errorf("taken out of the archive it is back there: %v, %d more to come", archived(), got.Count)
		}
		e.sql(`UPDATE issues SET resolved_at = ? WHERE id = ?`, at+3, old.ID)
		if e.ok(e.ArchiveFinished(ctx, now.Add(time.Hour))); !archived() {
			t.Error("finished anew it stays out of the archive")
		}
	})
}

func TestStartSprints(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.sql(`UPDATE users SET time_zone = 'Asia/Tokyo' WHERE id = ?`, e.owner.UserID)
		sprint := func(name, from, to string) string {
			t.Helper()
			return must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: &name, StartDate: &from, EndDate: &to}))(t).ID
		}
		first, second := sprint("First", "2030-03-01", "2030-03-07"), sprint("Second", "2030-03-08", "2030-03-14")
		open := e.issue("Open", IssueInput{SprintID: &first})
		finished := e.issue("Finished", IssueInput{SprintID: &first, StatusID: ptr(e.p.status("Done"))})
		run := func(at string) string {
			t.Helper()
			e.ok(e.StartSprints(ctx, moment(t, at)))
			var active []string
			e.ok(e.DB.Q().Select(ctx, &active, `SELECT name FROM sprints WHERE project_id = ? AND state = 'active'`, e.p.ID))
			if len(active) == 0 {
				return ""
			}
			return active[0]
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{SprintsEnabled: ptr(true)}))(t)
		e.same("switched off", run("2030-03-01T12:00:00Z"), "")
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{SprintsAuto: ptr(true)}))(t)
		// The day begins at 15:00 in UTC for the one who turned it on.
		e.same("the evening before", run("2030-02-28T14:59:59Z"), "")
		e.same("on the first day", run("2030-02-28T15:00:00Z"), "First")
		e.same("on its last day", run("2030-03-07T14:59:59Z"), "First")
		e.same("on the next first day", run("2030-03-07T15:00:00Z"), "Second")
		if got := e.load(open.ID); deref(got.SprintID) != second {
			t.Errorf("the open issue is in %q", deref(got.SprintID))
		}
		if got := e.load(finished.ID); deref(got.SprintID) != first {
			t.Errorf("the finished issue is in %q", deref(got.SprintID))
		}
		e.same("long after, without another one", run("2030-06-01T00:00:00Z"), "Second")
	})
}

// Which sprint begins on which day, and which one ends for it.
func TestNextSprint(t *testing.T) {
	sprint := func(state, id, from, to string) Sprint {
		return Sprint{ID: id, State: state, StartDate: optional(from), EndDate: optional(to)}
	}
	a, b, c := sprint("planned", "a", "2030-03-01", "2030-03-07"), sprint("planned", "b", "2030-03-08", "2030-03-14"), sprint("planned", "c", "2030-03-05", "2030-03-20")
	running := sprint("active", "r", "2030-02-20", "2030-03-01")
	for _, tt := range []struct {
		what, today string
		sprints     []Sprint
		want        string
	}{
		{"before the first day", "2030-02-28", []Sprint{a, b}, " "},
		{"on the first day", "2030-03-01", []Sprint{b, a}, " a"},
		{"after a week in which the server was off", "2030-03-09", []Sprint{a, b}, " b"},
		{"all are over", "2030-04-01", []Sprint{a, b}, " "},
		{"the earliest of two", "2030-03-09", []Sprint{b, c}, " c"},
		{"one goes on, on its last day", "2030-03-01", []Sprint{a, running}, " "},
		{"one is over", "2030-03-02", []Sprint{a, running}, "r a"},
		{"one is over and nothing follows", "2030-03-15", []Sprint{a, b, running}, " "},
		{"without a last day", "2030-03-02", []Sprint{sprint("planned", "x", "2030-03-01", "")}, " "},
		{"closed", "2030-03-02", []Sprint{sprint("closed", "x", "2030-03-01", "2030-03-07")}, " "},
	} {
		over, next := nextSprint(tt.sprints, tt.today)
		got := ""
		if over != nil {
			got = over.ID
		}
		got += " "
		if next != nil {
			got += next.ID
		}
		if got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.what, got, tt.want)
		}
	}
}

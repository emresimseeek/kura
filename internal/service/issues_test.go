package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func TestRevisions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("One", IssueInput{})
		is = must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Title: ptr("Two"), Revision: ptr(int64(1))}))(t)
		if is.Revision != 2 {
			t.Fatalf("revision %d", is.Revision)
		}
		e.refused(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("Late"), Revision: ptr(int64(1))})), "stale")
		// Other fields do not count as text, whatever revision they come with.
		is = must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("high"), Title: ptr("Two"), Revision: ptr(int64(1))}))(t)
		if is.Revision != 2 || is.Priority != "high" || is.Description != "" {
			t.Errorf("after a change of the priority: %+v", is.Issue)
		}
		n := race(8, func() error {
			return skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr(store.NewID()), Revision: ptr(int64(2))}))
		})
		if n != 1 {
			t.Errorf("%d of 8 writers saved on the same revision", n)
		}

		p := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Page"}))(t)
		n = race(8, func() error {
			return skip(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Body: ptr(store.NewID()), Revision: ptr(int64(1))}))
		})
		if n != 1 {
			t.Errorf("%d of 8 writers saved the page on the same revision", n)
		}
		e.refused(skip(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Title: ptr("Late"), Revision: ptr(int64(1))})), "stale")
		if got := must(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Icon: ptr("star"), Revision: ptr(int64(1))}))(t); got.Revision != 2 {
			t.Errorf("an icon made revision %d", got.Revision)
		}

		// Changes of a part are versions like any other, and need no revision.
		p = must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Parts", Body: ptr("## A\n\none\n\n## B\n\ntwo\n")}))(t)
		must(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Parts: TextChange{Edits: []TextEdit{{"one", "1"}}}}))(t)
		e.refused(skip(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Title: ptr("Not this"), Parts: TextChange{Edits: []TextEdit{{"two", "2"}, {"one", "1"}}}})), "invalid")
		e.refused(skip(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Parts: TextChange{Section: &TextSection{"B", "2"}}, Revision: ptr(int64(1))})), "stale")
		got := must(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Parts: TextChange{Section: &TextSection{"B", "2"}}, Revision: ptr(int64(2))}))(t)
		if got.Title != "Parts" || got.Body != "## A\n\n1\n\n## B\n\n2\n" || len(must(e.PageRevisions(ctx, e.owner, p.ID))(t)) != 3 {
			t.Errorf("after changes of parts: %+v", got.Page)
		}
		is = must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("- [ ] one")}))(t)
		is = must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Parts: TextChange{Edits: []TextEdit{{"[ ]", "[x]"}}}, Revision: &is.Revision}))(t)
		if is.Description != "- [x] one" || is.ChecklistDone != 1 {
			t.Errorf("after an edit of the description: %+v", is)
		}
	})
}

// order lists the titles of a project by rank.
func (e *env) order() string {
	e.t.Helper()
	var out []string
	for _, is := range must(e.Issues(e.t.Context(), e.owner, e.ws.ID, IssueFilter{ProjectID: []string{e.p.ID}}))(e.t).Items {
		out = append(out, is.Title)
	}
	return strings.Join(out, " ")
}

func TestOrder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		ids := map[string]string{}
		for _, name := range []string{"a", "b", "c", "d"} {
			ids[name] = e.issue(name, IssueInput{}).ID
		}
		for _, step := range []struct {
			move string
			in   MoveInput
			want string
		}{
			{"d", MoveInput{AfterID: ptr("")}, "d a b c"},
			{"a", MoveInput{AfterID: ptr(ids["c"])}, "d b c a"},
			{"b", MoveInput{AfterID: ptr(ids["b"])}, "d b c a"},
			{"d", MoveInput{AfterID: ptr("NOVA-2")}, "b d c a"},
			{"c", MoveInput{StatusID: ptr(e.p.status("Done"))}, "b d c a"},
			{"a", MoveInput{AfterID: ptr("0190-gone"), StatusID: ptr(e.p.status("In Progress"))}, "b d c a"},
		} {
			must(e.MoveIssue(ctx, e.owner, ids[step.move], step.in))(t)
			if got := e.order(); got != step.want {
				t.Fatalf("after moving %s: %s, want %s", step.move, got, step.want)
			}
		}
		if e.load(ids["a"]).StatusID != e.p.status("In Progress") {
			t.Error("a neighbour that is gone stopped the change of status")
		}
	})
}

func TestParallelWork(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		const people, rounds = 8, 6
		first := e.issue("first", IssueInput{})
		var all sync.WaitGroup
		fail := func(what string, err error) {
			if err != nil {
				t.Errorf("%s: %v", what, err)
			}
		}
		for p := range people {
			all.Go(func() {
				for r := range rounds {
					is, err := e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr(fmt.Sprintf("%d-%d", p, r)), Description: ptr("After " + first.Key)})
					if fail("create", err); err != nil {
						return
					}
					_, err = e.MoveIssue(ctx, e.owner, is.ID, MoveInput{AfterID: &first.ID, StatusID: ptr(e.p.status("In Progress"))})
					fail("move", err)
					_, err = e.UpdateIssue(ctx, e.owner, first.ID, IssueInput{ParentID: ptr(""), Description: ptr("See " + is.Key)})
					fail("update", err)
					_, err = e.AddComment(ctx, e.owner, first.ID, "", "Hello", "")
					fail("comment", err)
				}
			})
		}
		all.Wait()
		list := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{}))(t).Items
		numbers, ranks := map[int64]bool{}, map[string]bool{}
		for _, is := range list {
			numbers[is.Number], ranks[is.Rank] = true, true
		}
		if want := people*rounds + 1; len(list) != want || len(numbers) != want || !numbers[int64(want)] {
			t.Errorf("%d issues with %d numbers, want %d without gaps", len(list), len(numbers), want)
		}
		// Two issues with one rank could not be put between each other.
		if len(ranks) != len(list) {
			t.Errorf("%d issues share %d ranks", len(list), len(ranks))
		}
		if list[0].ID != first.ID {
			t.Error("an issue came before the one it was put after")
		}
	})
}

func TestTransitions(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		todo, progress, done := e.p.status("Todo"), e.p.status("In Progress"), e.p.status("Done")
		must(e.SetTransitions(ctx, e.owner, e.p.ID, []TransitionInput{{FromStatusID: todo, ToStatusID: progress}, {ToStatusID: done, MinRole: "admin"}}))(t)
		member := e.join("Mia Member", "member")
		is := e.issue("One", IssueInput{})
		place := is.Rank
		e.refused(skip(e.MoveIssue(ctx, member, is.ID, MoveInput{StatusID: &done, AfterID: ptr("")})), "transition")
		res := must(e.BulkIssues(ctx, member, BulkInput{IDs: []string{is.ID}, Change: &IssueInput{StatusID: &done}}))(t)
		if res.Changed != 0 || res.Failed[0].Code != "transition" {
			t.Errorf("bulk answered %+v", res)
		}
		must(e.MoveIssue(ctx, member, is.ID, MoveInput{StatusID: &progress}))(t)
		e.refused(skip(e.UpdateIssue(ctx, member, is.ID, IssueInput{StatusID: &todo})), "transition")
		e.refused(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &todo})), "transition")
		if now := must(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: &done}))(t); now.Rank != place || now.ResolvedAt == nil {
			t.Error("the issue is not resolved in its old place")
		}
	})
}

func TestOneActiveSprint(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		var sprints []string
		for i := range 6 {
			sp := must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr(fmt.Sprint("Sprint ", i)), StartDate: ptr(day(0)), EndDate: ptr(day(13))}))(t)
			sprints = append(sprints, sp.ID)
		}
		var mu sync.Mutex
		next := 0
		won := race(len(sprints), func() error {
			mu.Lock()
			id := sprints[next]
			next++
			mu.Unlock()
			_, err := e.StartSprint(ctx, e.owner, id, nil, nil)
			if err != nil && codeOf(err) != "exists" {
				t.Errorf("starting answered %v", err)
			}
			return err
		})
		if won != 1 {
			t.Fatalf("%d sprints were started", won)
		}
		list := must(e.Sprints(ctx, e.owner, e.p.ID))(t)
		active := list[slices.IndexFunc(list, func(sp Sprint) bool { return sp.State == "active" })].ID
		planned := list[slices.IndexFunc(list, func(sp Sprint) bool { return sp.State == "planned" })].ID
		e.refused(skip(e.StartSprint(ctx, e.owner, active, nil, nil)), "wrong_state")
		e.refused(skip(e.CloseSprint(ctx, e.owner, planned, "")), "wrong_state")
		e.refused(skip(e.CloseSprint(ctx, e.owner, active, active)), "invalid")

		open := e.issue("Open", IssueInput{SprintID: &active, Estimate: ptr(3.0)})
		done := e.issue("Done", IssueInput{SprintID: &active, Estimate: ptr(2.0)})
		must(e.MoveIssue(ctx, e.owner, done.ID, MoveInput{StatusID: ptr(e.p.status("Done"))}))(t)
		// The reports go by time: the start was before the issues, and the close comes after them.
		e.sql(`UPDATE sprints SET started_at = started_at - 2000 WHERE id = ?`, active)
		e.sql(`UPDATE issues SET created_at = created_at - 1000`)
		e.sql(`UPDATE events SET created_at = created_at - 1000`)
		closed := must(e.CloseSprint(ctx, e.owner, active, planned))(t)
		if closed.State != "closed" || closed.IssueCount != 1 || closed.DonePoints != 2 {
			t.Errorf("closed: %+v", closed)
		}
		if got := e.load(open.ID); deref(got.SprintID) != planned || got.StatusID != open.StatusID {
			t.Error("the open issue did not carry over")
		}
		e.refused(skip(e.UpdateSprint(ctx, e.owner, active, SprintInput{Name: ptr("x")})), "wrong_state")
		e.refused(skip(e.UpdateIssue(ctx, e.owner, open.ID, IssueInput{SprintID: &active})), "invalid")
		must(e.StartSprint(ctx, e.owner, planned, nil, nil))(t)
		// Without an estimate at its start, a sprint is counted in issues.
		if v := must(e.Velocity(ctx, e.owner, e.p.ID))(t); len(v) != 1 || v[0].Completed != 1 {
			t.Errorf("velocity: %+v", v)
		}
		if b := must(e.Burndown(ctx, e.owner, planned))(t); b.Unit != "points" || b.Total != 3 || len(b.Days) != 14 {
			t.Errorf("burndown: %+v", b)
		}
		// Another project has a sprint of its own.
		other := e.project("Atlas", "ATL")
		sp := must(e.CreateSprint(ctx, e.owner, other.ID, SprintInput{Name: ptr("x"), StartDate: ptr(day(-4)), EndDate: ptr(day(4))}))(t)
		must(e.StartSprint(ctx, e.owner, sp.ID, nil, nil))(t)
		// It is always a later day in the first of these two places.
		var reached []string
		for _, name := range []string{"Pacific/Kiritimati", "Pacific/Pago_Pago"} {
			e.sql(`UPDATE users SET time_zone = ? WHERE id = ?`, name, e.owner.UserID)
			last := ""
			for _, d := range must(e.Burndown(ctx, e.owner, sp.ID))(t).Days {
				if d.Remaining != nil {
					last = d.Date
				}
			}
			reached = append(reached, last)
		}
		if reached[0] <= reached[1] {
			t.Errorf("the burndown reaches %v", reached)
		}
	})
}

func TestRecurring(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		label := must(e.Labels(ctx, e.owner, e.ws.ID))(t)[0].ID
		field := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Area"), Type: ptr("text")}))(t)
		bot := e.agent(e.owner, "Bot")
		is := e.issue("Water the plants", IssueInput{Description: ptr("All of them"), Recurrence: ptr("1w"), StartDate: ptr(day(-3)), DueDate: ptr(day(-1)),
			LabelIDs: &[]string{label}, Fields: map[string]any{field.ID: "Office"}, AssigneeID: &bot.UserID, Estimate: ptr(1.5), Priority: ptr("low")})
		done := ptr(e.p.status("Done"))
		if n := race(5, func() error { return skip(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: done})) }); n == 0 {
			t.Fatal("no move succeeded")
		}
		list := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{}))(t).Items
		if len(list) != 2 {
			t.Fatalf("%d issues after finishing, want 2", len(list))
		}
		old, next := e.load(list[0].ID), e.load(list[1].ID)
		if old.Recurrence != nil || deref(next.Recurrence) != "1w" {
			t.Error("the rule did not move on")
		}
		if deref(next.DueDate) != day(6) || deref(next.StartDate) != day(4) {
			t.Errorf("next is from %s to %s", deref(next.StartDate), deref(next.DueDate))
		}
		if next.StatusID != e.p.status("Todo") || next.ResolvedAt != nil || next.Description != "All of them" || next.Priority != "low" || *next.Estimate != 1.5 ||
			!slices.Equal(next.LabelIDs, []string{label}) || next.Fields[field.ID] != "Office" || deref(next.AssigneeID) != bot.UserID {
			t.Errorf("the copy differs: %+v", next)
		}
		if next.AgentState != nil {
			t.Error("the copy started an agent")
		}
		// Reopening and finishing the old one makes nothing new.
		must(e.MoveIssue(ctx, e.owner, old.ID, MoveInput{StatusID: ptr(e.p.status("Todo"))}))(t)
		must(e.MoveIssue(ctx, e.owner, old.ID, MoveInput{StatusID: done}))(t)
		// Neither does a rule that ends in the same request.
		must(e.UpdateIssue(ctx, e.owner, next.ID, IssueInput{StatusID: done, Recurrence: ptr("")}))(t)
		if got := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{}))(t); got.Total != 2 {
			t.Errorf("%d issues, want 2", got.Total)
		}
		e.refused(skip(e.UpdateIssue(ctx, e.owner, next.ID, IssueInput{Recurrence: ptr("0d")})), "invalid")
	})
}

// Without a date the next one counts from today, where the person lives.
func TestRecurringCountsFromToday(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T22:30:00Z")
		e.sql(`UPDATE users SET time_zone = 'Europe/Istanbul' WHERE id = ?`, e.owner.UserID)
		is := e.issue("Water the plants", IssueInput{Recurrence: ptr("1d")})
		must(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: ptr(e.p.status("Done"))}))(t)
		next := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{Category: []string{"todo"}}))(t).Items
		if len(next) != 1 || deref(next[0].DueDate) != "2027-03-03" {
			t.Errorf("next: %+v", next)
		}
	})
}

func TestTrash(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		sub := ptr(e.p.kind("Subtask"))
		epic := e.issue("Epic", IssueInput{TypeID: ptr(e.p.kind("Epic"))})
		task := e.issue("Task", IssueInput{ParentID: &epic.ID})
		part := e.issue("Part", IssueInput{TypeID: sub, ParentID: &task.ID})
		earlier := e.issue("Earlier", IssueInput{TypeID: sub, ParentID: &task.ID})
		must(e.StartTimer(ctx, e.owner, part.ID, ""))(t)
		e.ok(e.DeleteIssue(ctx, e.owner, earlier.ID, false))
		e.sql(`UPDATE issues SET deleted_at = deleted_at - 1000 WHERE id = ?`, earlier.ID)
		e.ok(e.DeleteIssue(ctx, e.owner, task.ID, false))
		if timer := must(e.Timer(ctx, e.owner))(t); timer != nil {
			t.Error("a timer runs on in the trash")
		}
		e.refused(skip(e.UpdateIssue(ctx, e.owner, part.ID, IssueInput{Title: ptr("x")})), "deleted")
		e.refused(skip(e.RestoreIssue(ctx, e.owner, part.ID)), "parent_deleted")
		e.refused(e.DeleteIssue(ctx, e.owner, epic.ID, true), "not_deleted")
		must(e.RestoreIssue(ctx, e.owner, task.ID))(t)
		if e.load(part.ID).DeletedAt != nil || e.load(earlier.ID).DeletedAt == nil {
			t.Error("restoring did not bring back exactly what went together")
		}
		e.ok(e.DeleteIssue(ctx, e.owner, epic.ID, false))
		if got := e.load(task.ID); got.ParentID != nil || got.DeletedAt != nil {
			t.Error("the child of an epic did not stay without a parent")
		}
		must(e.RestoreIssue(ctx, e.owner, epic.ID))(t)
		if got := e.load(task.ID); deref(got.ParentID) != epic.ID {
			t.Error("the child did not get its epic back")
		}
		// The trash has one entry for what went together, and restoring brings all back.
		trash := func(want ...string) {
			t.Helper()
			list := must(e.Trash(ctx, e.owner, e.ws.ID))(t)
			var got []string
			for _, is := range list.Issues {
				got = append(got, fmt.Sprint(is.Title, " ", is.Count))
			}
			for _, p := range list.Pages {
				got = append(got, fmt.Sprint(p.Title, " ", p.Count))
			}
			if !slices.Equal(got, want) {
				t.Errorf("the trash has %q, want %q", got, want)
			}
		}
		trash("Earlier 1")
		out := must(e.BulkIssues(ctx, e.owner, BulkInput{IDs: []string{part.ID, task.ID, epic.ID}, Action: "delete"}))(t)
		if out.Changed != 3 {
			t.Errorf("%d issues were deleted: %+v", out.Changed, out.Failed)
		}
		// The epic and the task went on their own, even at the same time.
		e.sql(`UPDATE issues SET deleted_at = ? WHERE id IN (?, ?, ?)`, store.Now()+1000, part.ID, task.ID, epic.ID)
		trash("Epic 1", "Task 2", "Earlier 1")
		must(e.RestoreIssue(ctx, e.owner, task.ID))(t)
		must(e.RestoreIssue(ctx, e.owner, epic.ID))(t)
		if e.load(part.ID).DeletedAt != nil {
			t.Error("the subtask did not come back")
		}
		e.sql(`DELETE FROM issues WHERE id = ?`, earlier.ID)

		page := func(title, parent string) string {
			t.Helper()
			return must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: title, ParentID: optional(parent)}))(t).ID
		}
		top := page("Top", "")
		middle := page("Middle", top)
		below, gone := page("Below", middle), page("Gone", middle)
		e.ok(e.DeletePage(ctx, e.owner, gone, false))
		e.sql(`UPDATE pages SET deleted_at = deleted_at - 1000 WHERE id = ?`, gone)
		e.ok(e.DeletePage(ctx, e.owner, top, false))
		trash("Top 3", "Gone 1")
		must(e.RestorePage(ctx, e.owner, top, nil))(t)
		trash("Gone 1")
		if got := must(e.Page(ctx, e.owner, below))(t); deref(got.ParentID) != middle || got.DeletedAt != nil {
			t.Error("the lowest page did not come back to its place")
		}
		// Who cannot see a draft gets what is below it.
		must(e.UpdatePage(ctx, e.owner, top, PageInput{State: ptr("draft")}))(t)
		e.ok(e.DeletePage(ctx, e.owner, top, false))
		vera := e.join("Vera Viewer", "viewer")
		if list := must(e.Trash(ctx, vera, e.ws.ID))(t); len(list.Pages) != 2 || list.Pages[0].ID != middle || list.Pages[0].Count != 2 {
			t.Errorf("the viewer sees %+v", list.Pages)
		}

		// Nothing can be below itself.
		other := e.issue("Other", IssueInput{ParentID: &task.ID})
		e.refused(skip(e.UpdateIssue(ctx, e.owner, task.ID, IssueInput{ParentID: &other.ID})), "invalid")
		e.refused(skip(e.UpdateIssue(ctx, e.owner, task.ID, IssueInput{TypeID: sub})), "invalid")
	})
}

func TestKeysKeepWorking(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := e.project("Atlas", "ATL")
		is := e.issue("One", IssueInput{})
		must(e.TransferIssue(ctx, e.owner, is.ID, TransferInput{ProjectID: other.ID}))(t)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Key: ptr("NEW")}))(t)
		for _, key := range []string{"NOVA-1", "NEW-1", "ATL-1", "atl-1"} {
			if got := e.load(key); got.ID != is.ID || got.Key != "ATL-1" {
				t.Errorf("%s is %s", key, got.Key)
			}
		}
		if got := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{Key: []string{"NOVA-1", "x"}}))(t); len(got.Items) != 1 {
			t.Errorf("the list finds %d by the old key", len(got.Items))
		}
		// The same key in a second workspace is ambiguous until one is named.
		ws := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Second")}))(t)
		p := must(e.CreateProject(ctx, e.owner, ws.ID, ProjectInput{Name: ptr("Atlas"), Key: ptr("ATL")}))(t)
		must(e.CreateIssue(ctx, e.owner, p.ID, IssueInput{Title: ptr("Two")}))(t)
		e.refused(skip(e.Issue(ctx, e.owner, "ATL-1")), "ambiguous")
		a := e.owner
		a.WorkspaceID = ws.ID
		if got := must(e.Issue(ctx, a, "ATL-1"))(t); got.Title != "Two" {
			t.Errorf("found %s", got.Title)
		}
	})
}

// Every filter runs on both databases and finds what it should.
func TestIssueFilters(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		label := must(e.Labels(ctx, e.owner, e.ws.ID))(t)[0].ID
		field := func(name, kind string, options ...string) string {
			return must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: &name, Type: &kind, Options: &options}))(t).ID
		}
		text, number, many := field("Text", "text"), field("Number", "number"), field("Many", "multi_select", "a,b", "c")
		rel := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1")}))(t)
		one := e.issue("Işık açılmıyor", IssueInput{Priority: ptr("urgent"), DueDate: ptr("2026-05-02"), StartDate: ptr("2026-05-01"), LabelIDs: &[]string{label},
			AssigneeID: &e.owner.UserID, ReleaseIDs: &[]string{rel.ID}, StatusID: ptr(e.p.status("Done")),
			Fields: map[string]any{text: "50% \"off\"", number: 2.5, many: []any{"a,b", "c"}}})
		two := e.issue("Zebra", IssueInput{ParentID: nil, Priority: ptr("low"), Fields: map[string]any{number: 10.0}})
		e.issue("Child", IssueInput{TypeID: ptr(e.p.kind("Subtask")), ParentID: &two.ID})
		must(e.LinkIssue(ctx, e.owner, two.ID, "blocks", "NOVA-3"))(t)
		must(e.LinkIssue(ctx, e.owner, one.ID, "blocks", two.ID))(t)
		e.sql(`UPDATE issues SET created_at = number, updated_at = number + 10`)
		e.sql(`UPDATE issues SET agent_state = 'quiet' WHERE number = 3`)
		for i, x := range []struct {
			in   IssueFilter
			want string
		}{
			{IssueFilter{Q: "isik ACIL"}, "1"},
			{IssueFilter{Q: "nova-2"}, "2"},
			{IssueFilter{Q: "!!"}, ""},
			{IssueFilter{StatusID: []string{e.p.status("Done")}}, "1"},
			{IssueFilter{StatusID: []string{"!" + e.p.status("Done")}}, "2 3"},
			{IssueFilter{Category: []string{"!done"}}, "2 3"},
			{IssueFilter{TypeID: []string{e.p.kind("Subtask")}}, "3"},
			{IssueFilter{Priority: []string{"low", "urgent"}}, "1 2"},
			{IssueFilter{AssigneeID: []string{"me"}}, "1"},
			{IssueFilter{AssigneeID: []string{"none"}}, "2 3"},
			{IssueFilter{AssigneeID: []string{"!me"}}, "2 3"},
			{IssueFilter{LabelID: []string{label}}, "1"},
			{IssueFilter{LabelID: []string{"!" + label}}, "2 3"},
			{IssueFilter{SprintID: []string{"none"}}, "1 2 3"},
			{IssueFilter{SprintID: []string{"active", "none"}}, "1 2 3"},
			{IssueFilter{ParentID: []string{"none"}}, "1 2"},
			{IssueFilter{ParentID: []string{two.ID}}, "3"},
			{IssueFilter{ReleaseID: []string{rel.ID}}, "1"},
			{IssueFilter{DueFrom: "2026-05-02", DueTo: "2026-05-02"}, "1"},
			{IssueFilter{DueDate: "none"}, "2 3"},
			{IssueFilter{StartDate: "any"}, "1"},
			{IssueFilter{UpdatedSince: 1}, "1 2 3"},
			{IssueFilter{Fields: map[string]string{text: "0% \"OFF"}}, "1"},
			{IssueFilter{Fields: map[string]string{text: "5_%"}}, ""},
			{IssueFilter{Fields: map[string]string{number: "2.5,10"}}, "1 2"},
			{IssueFilter{FieldFrom: map[string]string{number: "3"}}, "2"},
			{IssueFilter{FieldTo: map[string]string{number: "9"}}, "1"},
			{IssueFilter{Fields: map[string]string{many: `a\,b`}}, "1"},
			{IssueFilter{Fields: map[string]string{many: "!c"}}, "2 3"},
			{IssueFilter{FieldEmpty: map[string]string{number: "true"}}, "3"},
			{IssueFilter{Standard: "complete"}, "1 2 3"},
			{IssueFilter{Ready: true}, "2"},
			{IssueFilter{Blocked: "true"}, "3"},
			{IssueFilter{Blocked: "false"}, "1 2"},
			{IssueFilter{AgentState: []string{"quiet", "waiting"}}, "3"},
			{IssueFilter{AgentState: []string{"!quiet"}}, "1 2"},
			{IssueFilter{AgentState: []string{"none"}}, "1 2"},
			{IssueFilter{Sort: "title"}, "3 1 2"},
			{IssueFilter{Sort: "rank", Order: "desc", Limit: 1, Offset: 1}, "2"},
		} {
			got, err := e.Issues(ctx, e.owner, e.ws.ID, x.in)
			if err != nil {
				t.Errorf("filter %d: %v", i, err)
				continue
			}
			var numbers []string
			for _, is := range got.Items {
				numbers = append(numbers, fmt.Sprint(is.Number))
			}
			if s := strings.Join(numbers, " "); s != x.want {
				t.Errorf("filter %d found %q, want %q", i, s, x.want)
			}
			if x.in.Limit > 0 && got.Total != 3 {
				t.Errorf("filter %d: total %d", i, got.Total)
			}
		}
		if got := e.load(one.ID); got.Fields[number] != 2.5 || got.Fields[text] != "50% \"off\"" {
			t.Errorf("fields came back as %v", got.Fields)
		}
	})
}

// TestIssueFilterAllFields covers multi-value, negation, every custom field kind,
// empty checks, invalid enum values, and fields belonging to another project.
func TestIssueFilterAllFields(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		hidden := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Hidden"), Key: ptr("HID"), Visibility: ptr("private")}))(t)
		field := func(projectID, name, kind string, options ...string) string {
			return must(e.CreateField(ctx, e.owner, projectID, FieldInput{Name: &name, Type: &kind, Options: &options}))(t).ID
		}
		text := field(e.p.ID, "Text", "text")
		link := field(e.p.ID, "URL", "url")
		num := field(e.p.ID, "Number", "number")
		day := field(e.p.ID, "Date", "date")
		check := field(e.p.ID, "Check", "checkbox")
		single := field(e.p.ID, "Select", "select", "alpha", "beta")
		multi := field(e.p.ID, "Multi", "multi_select", "a,b", "c")
		user := field(e.p.ID, "User", "user")
		otherField := field(other.ID, "OtherField", "text")
		hiddenField := field(hidden.ID, "HiddenField", "text")
		viewer := e.join("Viewer One", "viewer")

		e.issue("First", IssueInput{Priority: ptr("high"), StatusID: ptr(e.p.status("In Progress")), Fields: map[string]any{
			text: "Hello world", link: "https://example.com/docs", num: 5.0, day: "2026-06-10",
			check: true, single: "alpha", multi: []any{"a,b", "c"}, user: e.owner.UserID,
		}})
		e.issue("Second", IssueInput{Priority: ptr("low"), StatusID: ptr(e.p.status("Todo")), Fields: map[string]any{
			text: "Goodbye", link: "https://other.test", num: 12.0, day: "2026-06-20",
			check: false, single: "beta", multi: []any{"c"}, user: viewer.UserID,
		}})
		e.issue("Third", IssueInput{Priority: ptr("urgent"), StatusID: ptr(e.p.status("Done"))})
		must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Other"), Fields: map[string]any{otherField: "yes"}}))(t)
		must(e.CreateIssue(ctx, e.owner, hidden.ID, IssueInput{Title: ptr("Hidden"), Fields: map[string]any{hiddenField: "secret"}}))(t)

		for i, tc := range []struct {
			actor Actor
			in    IssueFilter
			want  string
		}{
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Priority: []string{"!low", "urgent"}}, "1"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Category: []string{"in_progress", "done"}}, "1 3"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{text: "!hello"}}, "2 3"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{link: "EXAMPLE.COM"}}, "1"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, FieldTo: map[string]string{num: "5"}}, "1"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{day: "2026-06-10"}}, "1"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, FieldFrom: map[string]string{day: "2026-06-15"}}, "2"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, FieldTo: map[string]string{day: "2026-06-10"}}, "1"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{check: "true"}}, "1"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{check: "false"}}, "2 3"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{single: "alpha"}}, "1"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{single: "!alpha"}}, "2 3"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{user: "me"}}, "1"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{user: "!me"}}, "2 3"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{user: e.owner.UserID + "," + viewer.UserID}}, "1 2"},
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, FieldEmpty: map[string]string{text: "false"}}, "1 2"},
			// A field from another project matches nothing inside e.p (visible or hidden).
			{e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Fields: map[string]string{otherField: "yes"}}, ""},
			{viewer, IssueFilter{Fields: map[string]string{hiddenField: "secret"}}, ""},
		} {
			got, err := e.Issues(ctx, tc.actor, e.ws.ID, tc.in)
			if err != nil {
				t.Errorf("case %d: %v", i, err)
				continue
			}
			var numbers []string
			for _, is := range got.Items {
				numbers = append(numbers, fmt.Sprint(is.Number))
			}
			if s := strings.Join(numbers, " "); s != tc.want {
				t.Errorf("case %d found %q, want %q", i, s, tc.want)
			}
		}
		for _, bad := range []IssueFilter{
			{Category: []string{"nope"}},
			{Priority: []string{"critical"}},
			{AgentState: []string{"sleeping"}},
			{FieldEmpty: map[string]string{text: "maybe"}},
		} {
			if _, err := e.Issues(ctx, e.owner, e.ws.ID, bad); err == nil {
				t.Errorf("expected error for %+v", bad)
			}
		}
	})
}

// A request that is given up leaves nothing behind.
func TestCancelled(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := skip(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("x")})); err == nil {
			t.Error("a cancelled request succeeded")
		}
		if e.order() != "" {
			t.Error("a cancelled request left an issue")
		}
	})
}

func TestActivitySince(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("ActBox", worksForMembers)
		top := f.bot
		must(e.SetAgentSetup(ctx, e.owner, top.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, AtOnce: 2, Enabled: true,
		}))(t)
		worker := e.runnerAgent(e.owner, "ActWorker")
		must(e.SetAgentSetup(ctx, e.owner, worker.UserID, AgentSetupInput{
			RunnerID: &f.runner.ID, Program: "codex", WorksFor: worksForMembers, Enabled: true,
		}))(t)
		nTop := must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Top", AgentID: top.UserID}))(t)
		must(e.CreateTeamNode(ctx, e.owner, e.p.ID, TeamNodeInput{Role: "Worker", AgentID: worker.UserID, ParentID: &nTop.ID}))(t)
		topKey, _ := activeJobActor(t, e, f, top, e.p.ID)

		quiet := e.issue("Quiet", IssueInput{})
		edited := e.issue("Edited", IssueInput{})
		commented := e.issue("Commented", IssueInput{})
		commentEdited := e.issue("CommentEdited", IssueInput{})
		messaged := e.issue("Messaged", IssueInput{StatusID: ptr(e.p.status("Todo"))})
		timed := e.issue("Timed", IssueInput{})
		archived := e.issue("Archived", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, archived.ID, IssueInput{Archived: ptr(true)}))(t)

		oldCm := must(e.AddComment(ctx, e.owner, commentEdited.ID, "", "Before", ""))(t)
		pg := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Notes"}))(t)
		other := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("OtherAct"), Key: ptr("OAC")}))(t)
		otherIs := must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Other")}))(t)
		limited := e.join("LimAct", "member")
		e.sql(`UPDATE workspace_members SET limited = TRUE WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, limited.UserID)
		e.sql(`INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member')`, e.p.ID, limited.UserID)

		cutoff := store.Now() - 60_000
		past := cutoff - 10_000
		e.sql(`UPDATE issues SET created_at = ?, updated_at = ?`, past, past)
		e.sql(`UPDATE events SET created_at = ?`, past)
		e.sql(`UPDATE comments SET created_at = ?`, past)

		// Bump only updated_at (no new event).
		e.sql(`UPDATE issues SET updated_at = ? WHERE id = ?`, cutoff, edited.ID)
		// Comment added after cutoff (does not bump issues.updated_at).
		must(e.AddComment(ctx, e.owner, commented.ID, "", "Fresh comment", ""))(t)
		// Existing comment edited after cutoff.
		must(e.UpdateComment(ctx, e.owner, oldCm.ID, CommentInput{Body: ptr("After")}))(t)
		// Agent message after cutoff (does not bump issues.updated_at).
		must(e.MessageAgent(ctx, topKey, MessageAgentInput{To: worker.UserID, Task: messaged.ID, Text: "Please check"}))(t)
		// Comment on archived issue and other project.
		must(e.AddComment(ctx, e.owner, archived.ID, "", "Archived note", ""))(t)
		must(e.AddComment(ctx, e.owner, otherIs.ID, "", "Other note", ""))(t)
		// Time entry and page comment do not match issues.
		must(e.AddTime(ctx, e.owner, timed.ID, TimeInput{Seconds: ptr(int64(60))}))(t)
		must(e.AddComment(ctx, e.owner, "", pg.ID, "Page note", ""))(t)

		keys := func(a Actor, in IssueFilter) string {
			t.Helper()
			got := must(e.Issues(ctx, a, e.ws.ID, in))(t)
			var out []string
			for _, is := range got.Items {
				out = append(out, is.Key)
			}
			slices.Sort(out)
			return strings.Join(out, " ")
		}
		want := func(ids ...string) string {
			slices.Sort(ids)
			return strings.Join(ids, " ")
		}

		// updated_since still matches only issues.updated_at.
		if got, exp := keys(e.owner, IssueFilter{ProjectID: []string{e.p.ID}, UpdatedSince: cutoff}), want(edited.Key); got != exp {
			t.Errorf("updated_since = %q, want %q", got, exp)
		}
		// activity_since finds edited, commented, comment-edited, and messaged, excluding quiet, timed, archived, and other project.
		expMain := want(edited.Key, commented.Key, commentEdited.Key, messaged.Key)
		if got := keys(e.owner, IssueFilter{ProjectID: []string{e.p.ID}, ActivitySince: cutoff}); got != expMain {
			t.Errorf("activity_since(project) = %q, want %q", got, expMain)
		}
		// Whole workspace includes the other project for owner, but not for a member limited to e.p.
		if got, exp := keys(e.owner, IssueFilter{ActivitySince: cutoff}), want(edited.Key, commented.Key, commentEdited.Key, messaged.Key, otherIs.Key); got != exp {
			t.Errorf("activity_since(workspace) = %q, want %q", got, exp)
		}
		if got := keys(limited, IssueFilter{ActivitySince: cutoff}); got != expMain {
			t.Errorf("activity_since(limited) = %q, want %q", got, expMain)
		}
		// Negated project filter excludes other project cleanly.
		if got := keys(e.owner, IssueFilter{ProjectID: []string{"!" + other.ID}, ActivitySince: cutoff}); got != expMain {
			t.Errorf("activity_since(!other) = %q, want %q", got, expMain)
		}
		// archived=true finds the archived issue with a fresh comment.
		if got, exp := keys(e.owner, IssueFilter{ProjectID: []string{e.p.ID}, Archived: true, ActivitySince: cutoff}), want(archived.Key); got != exp {
			t.Errorf("activity_since(archived) = %q, want %q", got, exp)
		}
		// Sanity: quiet and timed never matched.
		if got := keys(e.owner, IssueFilter{ProjectID: []string{e.p.ID}, ActivitySince: cutoff}); strings.Contains(got, quiet.Key) || strings.Contains(got, timed.Key) {
			t.Errorf("unexpected quiet/timed in %q", got)
		}
	})
}

func checkActivitySincePlan(t *testing.T, label, plan string, generic bool) {
	t.Helper()
	t.Logf("%s plan:\n%s", label, plan)
	for _, idx := range []string{"issues_project_updated", "events_project_issue_created"} {
		if !strings.Contains(plan, idx) {
			t.Errorf("%s plan does not use %s:\n%s", label, idx, plan)
		}
	}
	if strings.Contains(plan, "Seq Scan on events") || strings.Contains(plan, "SCAN ev") ||
		strings.Contains(plan, "Seq Scan on issues i2") || strings.Contains(plan, "SCAN i2") {
		t.Errorf("%s plan sequentially scans events or i2:\n%s", label, plan)
	}
	if !generic && (strings.Contains(plan, "Seq Scan on issues i") || strings.Contains(plan, "SCAN i\n") || strings.Contains(plan, "SCAN i ")) {
		t.Errorf("%s plan sequentially scans issues i:\n%s", label, plan)
	}
}

func TestActivitySinceHasAnIndex(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		seed := e.issue("Seed", IssueInput{})
		const (
			oldTime = int64(1_000)
			cutoff  = int64(1_000_000)
		)
		e.sql(`UPDATE issues SET created_at = ?, updated_at = ? WHERE id = ?`, oldTime, oldTime, seed.ID)
		e.sql(`UPDATE events SET created_at = ?`, oldTime)
		if e.DB.Dialect == store.Postgres {
			e.sql(`INSERT INTO issues (id, project_id, number, title, status_id, type_id, rank, created_at, updated_at)
				SELECT 'ai' || n, project_id, 1000 + n, 'Old', status_id, type_id, rank, CAST(? AS BIGINT), CASE WHEN n <= 2 THEN CAST(? AS BIGINT) ELSE CAST(? AS BIGINT) END
				FROM generate_series(1, 2000) n, issues WHERE id = ?`, oldTime, cutoff, oldTime, seed.ID)
			e.sql(`INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, created_at)
				SELECT 'ae' || n, ?, ?, 'ai' || ((n - 1) % 2000 + 1), 'web', 'comment.created', CASE WHEN n <= 2 THEN CAST(? AS BIGINT) ELSE CAST(? AS BIGINT) END
				FROM generate_series(1, 12500) n`, e.ws.ID, e.p.ID, cutoff, oldTime)
			// Vacuum so PostgreSQL's visibility map reflects production index-only scans.
			e.sql(`VACUUM ANALYZE issues`)
			e.sql(`VACUUM ANALYZE events`)
		} else {
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				for n := 1; n <= 500; n++ {
					upd := oldTime
					if n <= 2 {
						upd = cutoff
					}
					if err := q.Exec(ctx, `INSERT INTO issues (id, project_id, number, title, status_id, type_id, rank, created_at, updated_at)
						SELECT ?, project_id, ?, 'Old', status_id, type_id, rank, ?, ? FROM issues WHERE id = ?`,
						fmt.Sprintf("ai%d", n), 1000+n, oldTime, upd, seed.ID); err != nil {
						return err
					}
				}
				for n := 1; n <= 5000; n++ {
					at := oldTime
					if n <= 2 {
						at = cutoff
					}
					if err := q.Exec(ctx, `INSERT INTO events (id, workspace_id, project_id, issue_id, via, kind, created_at)
						VALUES (?, ?, ?, ?, 'web', 'comment.created', ?)`,
						fmt.Sprintf("ae%d", n), e.ws.ID, e.p.ID, fmt.Sprintf("ai%d", (n-1)%500+1), at); err != nil {
						return err
					}
				}
				return nil
			}))
			e.sql(`ANALYZE`)
		}
		f, err := (IssueFilter{ProjectID: []string{e.p.ID}, ActivitySince: cutoff}).where(ctx, e.DB.Q(), e.owner, []string{e.p.ID})
		e.ok(err)
		query := `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id WHERE ` + f.String() + ` ORDER BY p.rank, p.id, i.rank, i.id LIMIT 50`
		checkActivitySincePlan(t, "custom", explainPlan(t, e, query, f.args...), false)
		if e.DB.Dialect == store.Postgres {
			checkActivitySincePlan(t, "generic", explainGenericPlan(t, e, query), true)
		}
	})
}

func TestBlockedFollowsMergedPRs(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := e.clock().UnixMilli()
		otherProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Hidden"), Key: ptr("HID"), Visibility: ptr("private")}))(t)
		limited := e.join("Lara Limited", "member", e.p.ID)
		agent := e.agent(e.owner, "Bot")

		// Two repositories: repo1 follows default_branch "main"; repo2 overrides branch to "release".
		e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, default_branch, branch, next_read_at, created_at) VALUES (?, ?, 1, 'org/one', 'main', NULL, 0, ?)`, "r1", e.ws.ID, now)
		e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, default_branch, branch, next_read_at, created_at) VALUES (?, ?, 2, 'org/two', 'main', 'release', 0, ?)`, "r2", e.ws.ID, now)

		nextPR := int64(0)
		addPR := func(repoID, branch, base, state string, fork bool) (string, int64) {
			nextPR++
			id := fmt.Sprintf("gc-%d", nextPR)
			e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, branch, base, state, fork, changed_at, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, repoID, nextPR, "PR", fmt.Sprintf("https://example.test/%d", nextPR), branch, base, state, fork, now, now)
			return id, nextPR
		}
		linkChange := func(changeID, issueID string, moves, removed bool) {
			e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at)
				VALUES (?, ?, 'hand', ?, ?, ?)`, changeID, issueID, moves, removed, now)
		}
		addAgentPull := func(repoID string, prNum int64, issueID, branch string) {
			e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, created_at)
				VALUES (?, ?, ?, ?, ?)`, repoID, prNum, issueID, branch, now)
		}

		// Each case creates an unresolved blocker and a target issue blocked by it, then asserts
		// agreement across blockerPRsMerged, openBlockersWithMeta, Issue, Issues, Blocked filter, and Ready filter.
		assertBlocked := func(name string, a Actor, target Issue, want bool) {
			t.Helper()
			if got := must(e.Issue(ctx, a, target.ID))(t).Blocked; got != want {
				t.Errorf("%s: Issue.Blocked = %v, want %v", name, got, want)
			}
			list := must(e.Issues(ctx, a, e.ws.ID, IssueFilter{ProjectID: []string{e.p.ID}}))(t).Items
			idx := slices.IndexFunc(list, func(it Issue) bool { return it.ID == target.ID })
			if idx < 0 || list[idx].Blocked != want {
				t.Errorf("%s: Issues item blocked = %v, want %v", name, idx >= 0 && list[idx].Blocked, want)
			}
			inTrue := slices.ContainsFunc(must(e.Issues(ctx, a, e.ws.ID, IssueFilter{ProjectID: []string{e.p.ID}, Blocked: "true"}))(t).Items, func(it Issue) bool { return it.ID == target.ID })
			if inTrue != want {
				t.Errorf("%s: Blocked=true contains=%v, want %v", name, inTrue, want)
			}
			inFalse := slices.ContainsFunc(must(e.Issues(ctx, a, e.ws.ID, IssueFilter{ProjectID: []string{e.p.ID}, Blocked: "false"}))(t).Items, func(it Issue) bool { return it.ID == target.ID })
			if inFalse == want {
				t.Errorf("%s: Blocked=false contains=%v, want %v", name, inFalse, !want)
			}
			inReady := slices.ContainsFunc(must(e.Issues(ctx, a, e.ws.ID, IssueFilter{ProjectID: []string{e.p.ID}, Ready: true}))(t).Items, func(it Issue) bool { return it.ID == target.ID })
			if inReady == want {
				t.Errorf("%s: Ready=true contains=%v, want %v", name, inReady, !want)
			}
		}

		checkPair := func(name string, setup func(blocker Issue), wantBlocked bool) {
			t.Helper()
			blocker := e.issue("Blocker "+name, IssueInput{AssigneeID: &e.owner.UserID})
			target := e.issue("Target "+name, IssueInput{})
			must(e.LinkIssue(ctx, e.owner, blocker.ID, "blocks", target.ID))(t)
			if setup != nil {
				setup(blocker.Issue)
			}
			merged, err := blockerPRsMerged(ctx, e.DB.Q(), blocker.ID)
			e.ok(err)
			if merged == wantBlocked {
				t.Errorf("%s: blockerPRsMerged = %v, want %v", name, merged, !wantBlocked)
			}
			open, err := openBlockersWithMeta(ctx, e.DB.Q(), target.ID, 0)
			e.ok(err)
			if (len(open) > 0) != wantBlocked {
				t.Errorf("%s: len(openBlockersWithMeta) = %d, want blocked=%v", name, len(open), wantBlocked)
			}
			assertBlocked(name, e.owner, target.Issue, wantBlocked)
		}

		checkPair("no PR", nil, true)
		checkPair("closed PR only", func(b Issue) {
			c, _ := addPR("r1", "f-closed", "main", "closed", false)
			linkChange(c, b.ID, true, false)
		}, true)
		checkPair("open PR", func(b Issue) {
			c, _ := addPR("r1", "f-open", "main", "open", false)
			linkChange(c, b.ID, true, false)
		}, true)
		checkPair("draft PR", func(b Issue) {
			c, _ := addPR("r1", "f-draft", "main", "draft", false)
			linkChange(c, b.ID, true, false)
		}, true)
		checkPair("mention-only merged PR", func(b Issue) {
			c, _ := addPR("r1", "f-mention", "main", "merged", false)
			linkChange(c, b.ID, false, false)
		}, true)
		checkPair("removed moving merged PR", func(b Issue) {
			c, _ := addPR("r1", "f-rem", "main", "merged", false)
			linkChange(c, b.ID, true, true)
		}, true)
		checkPair("agent_pulls merged PR without git_change_issues", func(b Issue) {
			_, n := addPR("r1", "f-ap", "main", "merged", false)
			addAgentPull("r1", n, b.ID, "f-ap")
		}, false)
		checkPair("agent_pulls merged PR with non-moving git_change_issues", func(b Issue) {
			c, n := addPR("r1", "f-ap-nm", "main", "merged", false)
			addAgentPull("r1", n, b.ID, "f-ap-nm")
			linkChange(c, b.ID, false, false)
		}, false)
		checkPair("agent_pulls merged PR marked removed", func(b Issue) {
			c, n := addPR("r1", "f-ap-rem", "main", "merged", false)
			addAgentPull("r1", n, b.ID, "f-ap-rem")
			linkChange(c, b.ID, false, true)
		}, true)
		checkPair("merged into default branch", func(b Issue) {
			c, _ := addPR("r1", "f-main", "main", "merged", false)
			linkChange(c, b.ID, true, false)
		}, false)
		checkPair("merged with empty base", func(b Issue) {
			c, _ := addPR("r1", "f-empty", "", "merged", false)
			linkChange(c, b.ID, true, false)
		}, false)
		checkPair("merged into tracked repo branch override", func(b Issue) {
			c, _ := addPR("r2", "f-rel", "release", "merged", false)
			linkChange(c, b.ID, true, false)
		}, false)
		checkPair("merged into default_branch instead of tracked repo branch", func(b Issue) {
			c, _ := addPR("r2", "f-wrong-base", "main", "merged", false)
			linkChange(c, b.ID, true, false)
		}, true)
		checkPair("merged plus closed PR", func(b Issue) {
			c1, _ := addPR("r1", "f-mc1", "main", "merged", false)
			c2, _ := addPR("r1", "f-mc2", "main", "closed", false)
			linkChange(c1, b.ID, true, false)
			linkChange(c2, b.ID, true, false)
		}, false)
		checkPair("merged plus open PR in another repo", func(b Issue) {
			c1, _ := addPR("r1", "f-mo1", "main", "merged", false)
			c2, _ := addPR("r2", "f-mo2", "release", "open", false)
			linkChange(c1, b.ID, true, false)
			linkChange(c2, b.ID, true, false)
		}, true)
		checkPair("stacked merged onto open PR", func(b Issue) {
			addPR("r1", "base-open", "main", "open", false)
			c, _ := addPR("r1", "top-open", "base-open", "merged", false)
			linkChange(c, b.ID, true, false)
		}, true)
		checkPair("stacked merged onto closed PR", func(b Issue) {
			addPR("r1", "base-closed", "main", "closed", false)
			c, _ := addPR("r1", "top-closed", "base-closed", "merged", false)
			linkChange(c, b.ID, true, false)
		}, true)
		checkPair("stacked merged onto missing base PR", func(b Issue) {
			c, _ := addPR("r1", "top-miss", "base-missing", "merged", false)
			linkChange(c, b.ID, true, false)
		}, true)
		checkPair("stacked merged onto merged base ignoring newer fork PR", func(b Issue) {
			addPR("r1", "base-merged", "main", "merged", false)
			addPR("r1", "base-merged", "main", "open", true)
			c, _ := addPR("r1", "top-merged", "base-merged", "merged", false)
			linkChange(c, b.ID, true, false)
		}, false)
		checkPair("stacked merged onto merged base shadowed by newer open PR", func(b Issue) {
			addPR("r1", "base-shadow", "main", "merged", false)
			addPR("r1", "base-shadow", "main", "open", false)
			c, _ := addPR("r1", "top-shadow", "base-shadow", "merged", false)
			linkChange(c, b.ID, true, false)
		}, true)
		checkPair("stacked chain of 5 PRs reaches default branch", func(b Issue) {
			addPR("r1", "d5-1", "main", "merged", false)
			addPR("r1", "d5-2", "d5-1", "merged", false)
			addPR("r1", "d5-3", "d5-2", "merged", false)
			addPR("r1", "d5-4", "d5-3", "merged", false)
			c, _ := addPR("r1", "d5-5", "d5-4", "merged", false)
			linkChange(c, b.ID, true, false)
		}, false)
		checkPair("stacked chain of 6 PRs exceeds hop limit", func(b Issue) {
			addPR("r1", "d6-1", "main", "merged", false)
			addPR("r1", "d6-2", "d6-1", "merged", false)
			addPR("r1", "d6-3", "d6-2", "merged", false)
			addPR("r1", "d6-4", "d6-3", "merged", false)
			addPR("r1", "d6-5", "d6-4", "merged", false)
			c, _ := addPR("r1", "d6-6", "d6-5", "merged", false)
			linkChange(c, b.ID, true, false)
		}, true)
		checkPair("cycle of merged PRs terminates as holding", func(b Issue) {
			addPR("r1", "cyc-a", "cyc-b", "merged", false)
			c, _ := addPR("r1", "cyc-b", "cyc-a", "merged", false)
			linkChange(c, b.ID, true, false)
		}, true)

		// Unreadable holding blocker + readable merged blocker => blocked is false for limited reader, true for owner.
		hiddenBlocker := must(e.CreateIssue(ctx, e.owner, otherProj.ID, IssueInput{Title: ptr("Hidden blocker")}))(t)
		visMerged := e.issue("Visible merged blocker", IssueInput{AssigneeID: &e.owner.UserID})
		cVis, _ := addPR("r1", "vis-merged", "main", "merged", false)
		linkChange(cVis, visMerged.ID, true, false)
		mixed := e.issue("Mixed blockers", IssueInput{})
		must(e.LinkIssue(ctx, e.owner, hiddenBlocker.ID, "blocks", mixed.ID))(t)
		must(e.LinkIssue(ctx, e.owner, visMerged.ID, "blocks", mixed.ID))(t)
		assertBlocked("mixed owner", e.owner, mixed.Issue, true)
		assertBlocked("mixed limited", limited, mixed.Issue, false)

		// ClaimNext skips a PR-less blocker target and picks one once its blocker PR merges.
		claimProj := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Claim"), Key: ptr("CLM")}))(t)
		bClaim := must(e.CreateIssue(ctx, e.owner, claimProj.ID, IssueInput{Title: ptr("Claim blocker"), AssigneeID: &e.owner.UserID}))(t)
		tClaim := must(e.CreateIssue(ctx, e.owner, claimProj.ID, IssueInput{Title: ptr("Claim target")}))(t)
		must(e.LinkIssue(ctx, e.owner, bClaim.ID, "blocks", tClaim.ID))(t)
		e.refused(skip(e.ClaimNext(ctx, agent, claimProj.ID, ClaimInput{})), "none_ready")
		cClaim, _ := addPR("r1", "claim-pr", "main", "merged", false)
		linkChange(cClaim, bClaim.ID, true, false)
		claimed := must(e.ClaimNext(ctx, agent, claimProj.ID, ClaimInput{}))(t)
		if claimed.Issue.ID != tClaim.ID {
			t.Fatalf("ClaimNext picked %s, want %s", claimed.Issue.Key, tClaim.Key)
		}
	})
}

func checkBlockedPlan(t *testing.T, label, plan string) {
	t.Helper()
	t.Logf("%s plan:\n%s", label, plan)
	for _, bad := range []string{
		"Seq Scan on git_changes",
		"Seq Scan on git_change_issues",
		"Seq Scan on agent_pulls",
		"SCAN gc", "SCAN gp", "SCAN gl", "SCAN ci", "SCAN ap", "SCAN b",
	} {
		if strings.Contains(plan, bad) {
			t.Errorf("%s plan contains %q:\n%s", label, bad, plan)
		}
	}
	if !strings.Contains(plan, "git_changes_branch") {
		t.Errorf("%s plan does not use git_changes_branch:\n%s", label, plan)
	}
}

func TestBlockedQueryHasAnIndex(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := e.clock().UnixMilli()
		seed := e.issue("Seed", IssueInput{})
		e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, default_branch, next_read_at, created_at)
			VALUES ('br1', ?, 99, 'org/bench', 'main', 0, ?)`, e.ws.ID, now)

		if e.DB.Dialect == store.Postgres {
			e.sql(`INSERT INTO issues (id, project_id, number, title, status_id, type_id, rank, created_at, updated_at)
				SELECT 'bi' || n, project_id, 2000 + n, 'Issue', status_id, type_id, rank, created_at, updated_at
				FROM generate_series(1, 500) n, issues WHERE id = ?`, seed.ID)
			e.sql(`INSERT INTO issue_links (id, source_id, target_id, kind, created_at)
				SELECT 'bl' || n, 'bi' || (n + 1), 'bi' || n, 'blocks', ?
				FROM generate_series(1, 250) n`, now)
			e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, branch, base, state, fork, changed_at, created_at)
				SELECT 'bg' || n, 'br1', n, 'PR', 'https://example.test/' || n, 'br-' || n,
					CASE WHEN n % 5 = 0 THEN 'br-' || (n - 1) ELSE 'main' END,
					CASE WHEN n % 7 = 0 THEN 'open' WHEN n % 11 = 0 THEN 'closed' ELSE 'merged' END,
					FALSE, ?, ?
				FROM generate_series(1, 2000) n`, now, now)
			e.sql(`INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at)
				SELECT 'bg' || n, 'bi' || ((n - 1) % 500 + 1), 'hand', TRUE, FALSE, ?
				FROM generate_series(1, 1000) n`, now)
			e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, created_at)
				SELECT 'br1', 1000 + n, 'bi' || ((n - 1) % 500 + 1), 'br-' || (1000 + n), ?
				FROM generate_series(1, 500) n`, now)
			e.sql(`VACUUM ANALYZE issues`)
			e.sql(`VACUUM ANALYZE issue_links`)
			e.sql(`VACUUM ANALYZE git_changes`)
			e.sql(`VACUUM ANALYZE git_change_issues`)
			e.sql(`VACUUM ANALYZE agent_pulls`)
		} else {
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				for n := 1; n <= 300; n++ {
					if err := q.Exec(ctx, `INSERT INTO issues (id, project_id, number, title, status_id, type_id, rank, created_at, updated_at)
						SELECT ?, project_id, ?, 'Issue', status_id, type_id, rank, created_at, updated_at FROM issues WHERE id = ?`,
						fmt.Sprintf("bi%d", n), 2000+n, seed.ID); err != nil {
						return err
					}
				}
				for n := 1; n <= 150; n++ {
					if err := q.Exec(ctx, `INSERT INTO issue_links (id, source_id, target_id, kind, created_at) VALUES (?, ?, ?, 'blocks', ?)`,
						fmt.Sprintf("bl%d", n), fmt.Sprintf("bi%d", n+1), fmt.Sprintf("bi%d", n), now); err != nil {
						return err
					}
				}
				for n := 1; n <= 1000; n++ {
					base, state := "main", "merged"
					if n%5 == 0 {
						base = fmt.Sprintf("br-%d", n-1)
					}
					if n%7 == 0 {
						state = "open"
					} else if n%11 == 0 {
						state = "closed"
					}
					if err := q.Exec(ctx, `INSERT INTO git_changes (id, repo_id, number, title, url, branch, base, state, fork, changed_at, created_at)
						VALUES (?, 'br1', ?, 'PR', 'https://example.test/pr', ?, ?, ?, FALSE, ?, ?)`,
						fmt.Sprintf("bg%d", n), n, fmt.Sprintf("br-%d", n), base, state, now, now); err != nil {
						return err
					}
				}
				for n := 1; n <= 600; n++ {
					if err := q.Exec(ctx, `INSERT INTO git_change_issues (change_id, issue_id, found_in, moves, removed, created_at)
						VALUES (?, ?, 'hand', TRUE, FALSE, ?)`,
						fmt.Sprintf("bg%d", n), fmt.Sprintf("bi%d", (n-1)%300+1), now); err != nil {
						return err
					}
				}
				for n := 1; n <= 300; n++ {
					if err := q.Exec(ctx, `INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, created_at)
						VALUES ('br1', ?, ?, ?, ?)`,
						600+n, fmt.Sprintf("bi%d", (n-1)%300+1), fmt.Sprintf("br-%d", 600+n), now); err != nil {
						return err
					}
				}
				return nil
			}))
			e.sql(`ANALYZE`)
		}

		// checkBlocked query for a list page of issues with unresolved blockers.
		ids := make([]string, 50)
		for i := range ids {
			ids[i] = fmt.Sprintf("bi%d", i+1)
		}
		cf := filter{args: []any{e.owner.UserID}}
		cf.in("l.target_id", ids)
		cf.add("l.kind = 'blocks' AND i.resolved_at IS NULL AND i.deleted_at IS NULL AND " + holdingBlockerSQL("i.id"))
		cf.add(levelSQL + " > 0")
		checkQuery := `SELECT DISTINCT l.target_id FROM issue_links l JOIN issues i ON i.id = l.source_id
			JOIN projects p ON p.id = i.project_id ` + projectJoins + ` WHERE ` + cf.String()
		checkBlockedPlan(t, "checkBlocked custom", explainPlan(t, e, checkQuery, cf.args...))
		if e.DB.Dialect == store.Postgres {
			checkBlockedPlan(t, "checkBlocked generic", explainGenericPlan(t, e, checkQuery))
		}

		// Blocked=true / Blocked=false filter count queries.
		for _, want := range []string{"true", "false"} {
			f, err := (IssueFilter{ProjectID: []string{e.p.ID}, Blocked: want}).where(ctx, e.DB.Q(), e.owner, []string{e.p.ID})
			e.ok(err)
			q := `SELECT COUNT(*) FROM issues i JOIN projects p ON p.id = i.project_id WHERE ` + f.String()
			checkBlockedPlan(t, "blocked="+want+" custom", explainPlan(t, e, q, f.args...))
			if e.DB.Dialect == store.Postgres {
				checkBlockedPlan(t, "blocked="+want+" generic", explainGenericPlan(t, e, q))
			}
		}
	})
}

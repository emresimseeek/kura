package service

import (
	"slices"
	"strings"
	"testing"
)

func TestReleaseJoinsByItself(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		done, todo := ptr(e.p.status("Done")), ptr(e.p.status("Todo"))
		release := func(name, date string) Release {
			t.Helper()
			return must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: &name, ReleaseDate: &date}))(t)
		}
		undated, late, soon := release("Someday", ""), release("Late", day(20)), release("Soon", day(5))
		in := func(what string, is IssueDetail, want ...string) {
			t.Helper()
			slices.Sort(want)
			if got := e.load(is.ID).ReleaseIDs; !slices.Equal(got, want) {
				t.Errorf("%s: in %v, want %v", what, got, want)
			}
		}
		before := e.issue("Before", IssueInput{StatusID: done})
		in("switched off", before)
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ReleaseAuto: ptr(true)}))(t)
		in("done before", before)

		// Every way to finish an issue.
		edited, moved, bulk, all := e.issue("Edited", IssueInput{}), e.issue("Moved", IssueInput{}), e.issue("Bulk", IssueInput{}), e.issue("All", IssueInput{StatusID: ptr(e.p.status("In Review"))})
		must(e.UpdateIssue(ctx, e.owner, edited.ID, IssueInput{StatusID: done}))(t)
		must(e.MoveIssue(ctx, e.owner, moved.ID, MoveInput{StatusID: done, AfterID: ptr("")}))(t)
		must(e.BulkIssues(ctx, e.owner, BulkInput{IDs: []string{bulk.ID}, Change: &IssueInput{StatusID: done}}))(t)
		must(e.MoveAll(ctx, e.owner, e.p.ID, MoveAll{FromStatusID: e.p.status("In Review"), ToStatusID: *done}))(t)
		created := e.issue("Created", IssueInput{StatusID: done})
		extra := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Extra"), Category: ptr("todo")}))(t)
		refiled := e.issue("Refiled", IssueInput{StatusID: &extra.ID})
		e.ok(e.DeleteStatus(ctx, e.owner, extra.ID, *done))
		for _, is := range []IssueDetail{edited, moved, bulk, all, created, refiled} {
			in(is.Title, is, soon.ID)
		}
		if h := must(e.History(ctx, e.owner, edited.ID, "", "", 50))(t); !slices.ContainsFunc(h, func(ev Event) bool {
			return ev.Field == "release_ids" && deref(ev.NewValue) == soon.ID
		}) {
			t.Error("the history does not tell about the release")
		}

		// A choice stays, and a chosen issue does not join another one.
		chosen := e.issue("Chosen", IssueInput{ReleaseIDs: &[]string{late.ID}})
		must(e.UpdateIssue(ctx, e.owner, chosen.ID, IssueInput{StatusID: done}))(t)
		in("chosen", chosen, late.ID)
		must(e.UpdateIssue(ctx, e.owner, chosen.ID, IssueInput{StatusID: todo}))(t)
		in("chosen and reopened", chosen, late.ID)
		must(e.UpdateIssue(ctx, e.owner, edited.ID, IssueInput{ReleaseIDs: &[]string{soon.ID, undated.ID}}))(t)
		must(e.UpdateIssue(ctx, e.owner, edited.ID, IssueInput{StatusID: todo}))(t)
		in("joined, chosen and reopened", edited, undated.ID)
		must(e.UpdateIssue(ctx, e.owner, moved.ID, IssueInput{StatusID: todo}))(t)
		in("reopened", moved)

		// What is released stays as it is.
		must(e.ShipRelease(ctx, e.owner, soon.ID, ""))(t)
		must(e.UpdateIssue(ctx, e.owner, bulk.ID, IssueInput{StatusID: todo}))(t)
		in("reopened after the release", bulk, soon.ID)
		must(e.UpdateIssue(ctx, e.owner, moved.ID, IssueInput{StatusID: done}))(t)
		in("done after the release", moved, late.ID)

		// Another project has its own releases and its own choice.
		other := e.project("Atlas", "ATL")
		must(e.TransferIssue(ctx, e.owner, moved.ID, TransferInput{ProjectID: other.ID}))(t)
		in("moved to another project", moved)
	})
}

func TestCreateFilledRelease(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		done := ptr(e.p.status("Done"))
		first, second := e.issue("Done one", IssueInput{StatusID: done}), e.issue("Done two", IssueInput{StatusID: done})
		third := e.issue("Done but left out", IssueInput{StatusID: done})
		open := e.issue("Not yet", IssueInput{})
		create := func(name string, issues ReleaseIssuesInput) (ChangedRelease, error) {
			return e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{ReleaseInput{Name: &name}, issues})
		}
		if r := must(create("1.0", ReleaseIssuesInput{Add: []string{first.Key, open.Key, "NONE-1"}}))(t); r.IssueCount != 2 || r.DoneCount != 1 || !slices.Equal(r.Skipped, []string{"NONE-1"}) {
			t.Errorf("chosen issues: %+v", r)
		}
		if r := must(create("1.1", ReleaseIssuesInput{Remove: []string{third.ID}, AddDone: true}))(t); r.IssueCount != 1 || !slices.Equal(e.load(second.ID).ReleaseIDs, []string{r.ID}) {
			t.Errorf("finished issues in no release: %+v", r)
		}
		if in := e.load(third.ID).ReleaseIDs; len(in) != 0 {
			t.Errorf("the one left out is in %v", in)
		}
		// One that is out at once has notes from its issues.
		out := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{ReleaseInput{Name: ptr("0.9"), State: ptr("released")}, ReleaseIssuesInput{Add: []string{third.ID}, AddDone: true}}))(t)
		if out.State != "released" || out.ReleasedAt == nil || !strings.Contains(out.Notes, "Done but left out") {
			t.Errorf("released at once: %+v", out)
		}
		must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{ReleaseInput{Name: ptr("0.8"), State: ptr("released"), Notes: ptr("Own words")}, ReleaseIssuesInput{Add: []string{third.ID}}}))(t)
		if e.count(`SELECT COUNT(*) FROM releases WHERE name = '0.8' AND notes = 'Own words' AND state = 'released'`) != 1 {
			t.Error("the notes of the caller are lost")
		}
		// All or nothing.
		if _, err := create("1.2", ReleaseIssuesInput{Add: make([]string, maxReleaseIssues+1)}); err == nil {
			t.Error("too many issues were taken")
		}
		if all := must(e.Releases(ctx, e.owner, e.p.ID))(t); len(all) != 4 {
			t.Errorf("%d releases", len(all))
		}
	})
}

func TestShipRelease(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		done := ptr(e.p.status("Done"))
		first := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.0")}))(t)
		next := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.1")}))(t)
		bug := e.issue("Crash at start", IssueInput{TypeID: ptr(e.p.kind("Bug")), StatusID: done})
		task := e.issue("Faster lists", IssueInput{StatusID: done})
		open := e.issue("Not yet", IssueInput{})
		out := must(e.SetReleaseIssues(ctx, e.owner, first.ID, ReleaseIssuesInput{Add: []string{open.Key, "NOVA-999", "ATL-1"}, AddDone: true}))(t)
		if out.IssueCount != 3 || out.DoneCount != 2 || !slices.Equal(out.Skipped, []string{"NOVA-999", "ATL-1"}) {
			t.Errorf("added: %+v", out)
		}
		notes := "## Task\n\n- " + task.Key + " Faster lists\n\n## Bug\n\n- " + bug.Key + " Crash at start"
		if got := must(e.ReleaseNotes(ctx, e.owner, first.ID))(t); got != notes {
			t.Errorf("notes %q", got)
		}
		e.refused(skip(e.ShipRelease(ctx, e.owner, first.ID, first.ID)), "invalid")
		e.refused(skip(e.ShipRelease(ctx, e.owner, first.ID, "nothing")), "invalid")
		shipped := must(e.ShipRelease(ctx, e.owner, first.ID, next.ID))(t)
		if shipped.State != "released" || shipped.ReleasedAt == nil || shipped.ReleaseDate == nil || shipped.Notes != notes || shipped.IssueCount != 2 {
			t.Errorf("released: %+v", shipped)
		}
		if got := e.load(open.ID).ReleaseIDs; !slices.Equal(got, []string{next.ID}) {
			t.Errorf("the open issue is in %v", got)
		}
		e.refused(skip(e.ShipRelease(ctx, e.owner, first.ID, "")), "wrong_state")
		e.refused(skip(e.SetReleaseIssues(ctx, e.owner, first.ID, ReleaseIssuesInput{AddDone: true})), "wrong_state")
		must(e.ShipRelease(ctx, e.owner, next.ID, "none"))(t)
		if got := e.load(open.ID).ReleaseIDs; len(got) != 0 {
			t.Errorf("the open issue is in %v", got)
		}
	})
}

func TestPublishRelease(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := e.project("Atlas", "ATL")
		hidden := must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Hidden")}))(t)
		one, two := e.issue("One", IssueInput{}), e.issue("Two", IssueInput{StatusID: ptr(e.p.status("Done"))})
		build := e.key(e.owner, "", []string{"read", "write"}, e.p.ID)
		all, _ := e.hook(nowhere, "", "", "release.released")

		// Two builds at the same time make one release.
		in := PublishInput{Name: "2.0", IssueKeys: []string{one.Key, hidden.Key, hidden.ID}, IncludeDone: true}
		if n := race(4, func() error { return skip(e.PublishRelease(ctx, build, e.p.ID, in)) }); n != 4 {
			t.Errorf("%d of 4 succeeded", n)
		}
		list := must(e.Releases(ctx, e.owner, e.p.ID))(t)
		if len(list) != 1 || list[0].State != "released" || list[0].IssueCount != 2 || !strings.Contains(list[0].Notes, two.Key) {
			t.Fatalf("releases: %+v", list)
		}
		if got := e.queued(all); len(got) != 1 || deref(got[0].ReleaseID) != list[0].ID {
			t.Errorf("webhooks: %+v", got)
		}
		again := must(e.PublishRelease(ctx, build, e.p.ID, PublishInput{Name: "2.0", Notes: ptr("New"), IncludeDone: true}))(t)
		if again.Published || toJSON(again.Release) != toJSON(list[0]) {
			t.Errorf("published again: %+v", again)
		}

		// A planned one keeps what it has.
		planned := must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("2.1"), Notes: ptr("By hand"), ReleaseDate: ptr("2030-01-01")}))(t)
		if out := must(e.PublishRelease(ctx, build, e.p.ID, PublishInput{Name: " 2.1 ", IssueKeys: []string{hidden.Key}}))(t); out.ID != planned.ID || !out.Published ||
			out.Notes != "By hand" || deref(out.ReleaseDate) != "2030-01-01" || !slices.Equal(out.Skipped, []string{hidden.Key}) {
			t.Errorf("published: %+v", out)
		}
		must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("Dropped"), State: ptr("archived")}))(t)
		e.refused(skip(e.PublishRelease(ctx, build, e.p.ID, PublishInput{Name: "Dropped"})), "wrong_state")
		e.refused(skip(e.PublishRelease(ctx, build, other.ID, in)), "not_found")
		e.refused(skip(e.PublishRelease(ctx, e.key(e.owner, "", []string{"read"}), e.p.ID, in)), "forbidden")
	})
}

func TestReleaseSettingTravels(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{ReleaseAuto: ptr(true)}))(t)
		must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("1.0")}))(t)
		e.issue("Done in no release", IssueInput{StatusID: ptr(e.p.status("Done")), ReleaseIDs: &[]string{}})
		e.sql(`DELETE FROM issue_releases`)
		res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Data: []byte(e.export(e.p.ID)), Key: "COPY"}))(t)
		if !must(e.Project(ctx, e.owner, res.ProjectID))(t).ReleaseAuto {
			t.Error("the setting was lost")
		}
		if n := e.count(`SELECT COUNT(*) FROM issue_releases`); n != 0 {
			t.Error("an imported issue joined a release")
		}
	})
}

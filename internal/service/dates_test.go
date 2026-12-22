package service

import (
	"slices"
	"testing"
)

func names(gaps StandardGaps) (out []string) {
	for _, g := range gaps {
		out = append(out, g.Name)
	}
	return out
}

// Each part of a rule has a time of its own, and the earliest one counts for a
// field that is asked for twice.
func TestDatesRule(t *testing.T) {
	sections := []StandardSection{{Heading: "Why", Required: true}}
	both := []string{"start_date", "due_date"}
	for _, c := range []struct {
		name    string
		st      ProjectStandard
		created int64
		want    []string
	}{
		{"nobody asks", ProjectStandard{}, 9, nil},
		{"before the workspace asks", ProjectStandard{DatesFrom: ptr(int64(5))}, 4, nil},
		{"from the moment on", ProjectStandard{DatesFrom: ptr(int64(5))}, 5, both},
		{"the standard is older", ProjectStandard{Standard: Standard{Body: "## Why\n", Sections: sections}, DatesFrom: ptr(int64(5))}, 4, []string{"Why"}},
		{"both hold", ProjectStandard{Standard: Standard{Body: "## Why\n", Sections: sections, Fields: []string{"due_date"}}, DatesFrom: ptr(int64(5))}, 6, []string{"Why", "due_date", "start_date"}},
		{"the project asked first", ProjectStandard{Standard: Standard{Fields: both, AsksFrom: ptr(int64(2))}, DatesFrom: ptr(int64(5))}, 3, both},
		{"the workspace asked first", ProjectStandard{Standard: Standard{Fields: append([]string{"priority"}, both...), AsksFrom: ptr(int64(7))}, DatesFrom: ptr(int64(5))}, 6, both},
	} {
		r := newRule(c.st, nil)
		if got := names(r.issue(&Issue{CreatedAt: c.created, Priority: "none"})); !slices.Equal(got, c.want) {
			t.Errorf("%s: missing %v, want %v", c.name, got, c.want)
		}
		// Whether it asks at all does not depend on the issue.
		if asks := r.asks("due_date"); asks != (c.st.DatesFrom != nil) {
			t.Errorf("%s: asks for a due date is %t", c.name, asks)
		}
	}
}

// Without standards only the dates are left of what a type has.
func TestHolding(t *testing.T) {
	st := ProjectStandard{Standard: Standard{Body: "## Why\n", Sections: []StandardSection{{Heading: "Why", Required: true}}, Fields: []string{"priority"}}, DatesFrom: ptr(int64(5))}
	off := st.Holding(false)
	if off.Sections[0].Required || !slices.Equal(off.Fields, dateFields) || toJSON(off.AsksFrom) != "5" {
		t.Errorf("off: %+v", off)
	}
	on := st.Holding(true)
	if !on.Sections[0].Required || !slices.Equal(on.Fields, []string{"priority", "start_date", "due_date"}) || on.AsksFrom != nil || toJSON(on.DatesFrom) != "5" {
		t.Errorf("on: %+v", on)
	}
	if !st.Sections[0].Required || len(st.Fields) != 1 {
		t.Errorf("the original changed: %+v", st)
	}
	st.DatesFrom = nil
	if none := st.Holding(false); len(none.Fields) != 0 || none.AsksFrom != nil {
		t.Errorf("nobody asks: %+v", none)
	}
}

// askDates turns the switch of the workspace. The time from which it holds is
// set to from, so that no test depends on the clock.
func (e *env) askDates(on bool, from int64) {
	e.t.Helper()
	before := must(e.workspace(e.t.Context(), e.DB.Q(), e.owner, e.ws.ID, canRead))(e.t).DatesFrom
	w := must(e.UpdateWorkspace(e.t.Context(), e.owner, e.ws.ID, WorkspaceInput{DatesRequired: &on}))(e.t)
	if (w.DatesFrom != nil) != on || (on && before != nil && *w.DatesFrom != *before) {
		e.t.Fatalf("dates are required from %s, before from %s", toJSON(w.DatesFrom), toJSON(before))
	}
	if on {
		e.sql(`UPDATE workspaces SET dates_from = ? WHERE id = ?`, from, e.ws.ID)
	}
}

func (e *env) createdAt(id string, at int64) {
	e.t.Helper()
	e.sql(`UPDATE issues SET created_at = ? WHERE id = ?`, at, id)
}

func (e *env) issueIn(projectID, title string) IssueDetail {
	e.t.Helper()
	return must(e.CreateIssue(e.t.Context(), e.owner, projectID, IssueInput{Title: &title}))(e.t)
}

func TestWorkspaceDates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, on, off := t.Context(), true, false
		old := e.issue("Old", IssueInput{StatusID: ptr(e.p.status("In Progress"))})
		waits := e.issue("Waits", IssueInput{})
		// From before a start was set by itself.
		e.sql(`UPDATE issues SET start_date = NULL WHERE id = ?`, old.ID)
		e.createdAt(old.ID, 500)
		e.createdAt(waits.ID, 500)
		e.refused(skip(e.UpdateWorkspace(ctx, e.key(e.owner, "", nil), e.ws.ID, WorkspaceInput{DatesRequired: &on})), "session_required")
		e.refused(skip(e.UpdateWorkspace(ctx, e.join("Max", "member"), e.ws.ID, WorkspaceInput{DatesRequired: &on})), "forbidden")
		own := e.project("Own", "OWN")
		must(e.RequireDates(ctx, e.owner, own.ID, true))(t)

		e.askDates(true, 1000)
		p := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if p.StandardsEnabled || toJSON(p.DatesFrom) != "1000" {
			t.Errorf("standards are %t, dates hold from %s", p.StandardsEnabled, toJSON(p.DatesFrom))
		}
		// A new project follows, and only the dates are asked for: the standards of
		// the workspace require sections, which stay out.
		for _, id := range []string{p.ID, e.project("Later", "LATER").ID} {
			p := must(e.Project(ctx, e.owner, id))(t)
			if len(p.RequiredFields) != 4 || !slices.Equal(p.RequiredFields[p.kind("Bug")], dateFields) || p.RequiredFields[p.kind("Subtask")] != nil {
				t.Errorf("%s requires %v", p.Key, p.RequiredFields)
			}
		}
		is := e.issue("New", IssueInput{TypeID: ptr(p.kind("Bug"))})
		e.gaps(is.StandardMissing, "start_date", "due_date")
		if is.StatusID != p.status("Backlog") {
			t.Error("a new issue without dates does not wait in the backlog")
		}
		e.lacks(skip(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: ptr(p.status("Todo"))})), "start_date", "due_date")
		e.gaps(e.load(old.ID).StandardMissing)
		must(e.MoveIssue(ctx, e.owner, old.ID, MoveInput{StatusID: ptr(p.status("Done"))}))(t)
		e.gaps(must(e.CreateIssue(ctx, e.owner, p.ID, IssueInput{Title: ptr("Part"), TypeID: ptr(p.kind("Subtask")), ParentID: &old.ID}))(t).StandardMissing)

		// A key says when old work is due before it begins, as with the switch of a
		// project. People do not have to.
		key, begin := e.key(e.owner, "", nil), MoveInput{StatusID: ptr(p.status("In Progress"))}
		e.lacks(skip(e.MoveIssue(ctx, key, waits.ID, begin)), "due_date")
		must(e.MoveIssue(ctx, e.owner, waits.ID, begin))(t)

		// Copies and rows of a file are new.
		e.gaps(must(e.DuplicateIssue(ctx, e.owner, old.ID, nil))(t).StandardMissing, "start_date", "due_date")
		rows := []byte("title,start_date,due_date\nWithout,,\nWith,2031-01-01,2031-01-02\n")
		if res := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{ProjectID: p.ID, Data: rows}))(t); res.Created != 2 || res.Incomplete != 1 {
			t.Errorf("imported %+v", res)
		}
		daily := e.issue("Daily", IssueInput{StartDate: ptr("2031-05-31"), DueDate: ptr("2031-05-31"), Recurrence: ptr("1d")})
		e.sql(`UPDATE issues SET start_date = NULL, created_at = 500 WHERE id = ?`, daily.ID)
		must(e.MoveIssue(ctx, e.owner, daily.ID, MoveInput{StatusID: ptr(p.status("Done"))}))(t)
		if n := e.count(`SELECT COUNT(*) FROM issues WHERE title = 'Daily' AND start_date = '2031-06-01' AND due_date = '2031-06-01'`); n != 1 {
			t.Errorf("%d next issues have both dates", n)
		}

		// Off again: the marks go, except where the project asks by itself.
		mine := e.issueIn(own.ID, "Mine")
		e.askDates(false, 0)
		if n := e.count(`SELECT COUNT(*) FROM issues WHERE project_id = ? AND standard_missing IS NOT NULL`, p.ID); n != 0 {
			t.Errorf("%d marks are left", n)
		}
		e.gaps(e.load(mine.ID).StandardMissing, "start_date", "due_date")
		e.gaps(e.issueIn(own.ID, "Mine too").StandardMissing, "start_date", "due_date")

		// And on: what was made in between is not new, and no older time comes back.
		e.createdAt(is.ID, 1500)
		must(e.UpdateWorkspace(ctx, e.owner, e.ws.ID, WorkspaceInput{DatesRequired: &on}))(t)
		if n := e.count(`SELECT COUNT(*) FROM workspaces WHERE id = ? AND dates_from > 1500`, e.ws.ID); n != 1 {
			t.Error("the switch holds from an older time")
		}
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(p.status("Todo"))}))(t)

		// Both switches at once take only their own part away.
		must(e.UpdateWorkspace(ctx, e.owner, e.ws.ID, WorkspaceInput{StandardsEnabled: &on}))(t)
		must(e.UpdateWorkspace(ctx, e.owner, e.ws.ID, WorkspaceInput{StandardsEnabled: &off}))(t)
		e.gaps(e.issue("Still", IssueInput{}).StandardMissing, "start_date", "due_date")
	})
}

func TestProjectWithoutDates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		left := e.project("Left", "LEFT")
		e.askDates(true, 1000)
		e.refused(skip(e.RequireDates(ctx, e.join("Max", "member"), left.ID, false)), "forbidden")
		before := e.issueIn(left.ID, "Before")
		must(e.RequireDates(ctx, e.owner, left.ID, false))(t)
		e.gaps(e.load(before.ID).StandardMissing)
		p := must(e.Project(ctx, e.owner, left.ID))(t)
		if p.Dates != "off" || p.DatesFrom != nil || p.StandardsEnabled || len(p.RequiredFields) != 0 {
			t.Errorf("the project is not left out: %s", toJSON(p))
		}

		// What moves to another project meets the rule there.
		is := e.issueIn(left.ID, "Moves")
		e.gaps(is.StandardMissing)
		to := TransferInput{ProjectID: e.p.ID, StatusID: ptr(e.p.status("Todo"))}
		e.lacks(skip(e.TransferIssue(ctx, e.owner, is.ID, to)), "start_date", "due_date")
		to.StatusID = ptr(e.p.status("Backlog"))
		e.gaps(must(e.TransferIssue(ctx, e.owner, is.ID, to))(t).StandardMissing, "start_date", "due_date")
		e.gaps(must(e.TransferIssue(ctx, e.owner, is.ID, TransferInput{ProjectID: left.ID}))(t).StandardMissing)

		// Back in: issues from the time outside are not new.
		e.createdAt(is.ID, 1500)
		must(e.RequireDates(ctx, e.owner, left.ID, true))(t)
		e.gaps(e.load(is.ID).StandardMissing)
		e.gaps(e.issueIn(left.ID, "New").StandardMissing, "start_date", "due_date")
		if n := e.count(`SELECT COUNT(*) FROM projects WHERE id = ? AND dates = 'inherit' AND standards = 'inherit'`, left.ID) +
			e.count(`SELECT COUNT(*) FROM issue_standards WHERE type_id IN (SELECT id FROM issue_types WHERE project_id = ?)`, left.ID); n != 1 {
			t.Error("the project got standards of its own")
		}

		// A project that asked by itself stops with one click too.
		own := e.project("Own", "OWN")
		e.askDates(false, 0)
		must(e.RequireDates(ctx, e.owner, own.ID, true))(t)
		e.askDates(true, 1000)
		must(e.RequireDates(ctx, e.owner, own.ID, false))(t)
		e.gaps(e.issueIn(own.ID, "Free").StandardMissing)
	})
}

// A file of a project says since when it asks for dates. A key cannot bring the
// switch along.
func TestImportedDates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.RequireDates(ctx, e.owner, e.p.ID, true))(t)
		e.sql(`UPDATE projects SET dates_since = 1000 WHERE id = ?`, e.p.ID)
		data := []byte(e.export(e.p.ID))
		for key, want := range map[string]string{"BYME": "1000", "BYKEY": "null"} {
			a := e.owner
			if want == "null" {
				a = e.key(e.owner, "", nil)
			}
			res := must(e.Import(ctx, a, e.ws.ID, ImportInput{Key: key, Data: data}))(t)
			if p := must(e.Project(ctx, e.owner, res.ProjectID))(t); toJSON(p.DatesFrom) != want {
				t.Errorf("%s asks from %s, want %s", key, toJSON(p.DatesFrom), want)
			}
		}
	})
}

// Issues that were made before a project came into the workspace are not new
// there.
func TestMovedProjectDates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.askDates(true, 1000)
		other := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Other")}))(t)
		p := must(e.CreateProject(ctx, e.owner, other.ID, ProjectInput{Name: ptr("Comes"), Key: ptr("COMES")}))(t)
		is := e.issueIn(p.ID, "From there")
		e.createdAt(is.ID, 1500)
		must(e.MoveProject(ctx, e.owner, p.ID, MoveProjectInput{WorkspaceID: e.ws.ID}))(t)
		e.gaps(e.load(is.ID).StandardMissing)
		e.gaps(e.issueIn(p.ID, "New here").StandardMissing, "start_date", "due_date")
	})
}

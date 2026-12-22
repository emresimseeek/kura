package service

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const (
	bugStart = "Crash\n\n## What happens\n\nIt stops.\n\n## What should happen\n\nIt goes on.\n\n"
	bugText  = bugStart + "## Steps to reproduce\n\n1. Open the page\n"
	taskText = "## What to do\n\nWrite it.\n\n## Done when\n\n- [ ] It is written\n"
)

// lacks checks for standard_unmet with exactly these names.
func (e *env) lacks(err error, names ...string) {
	e.t.Helper()
	e.refused(err, "standard_unmet")
	e.gaps(MissingOf(err), names...)
	var typed *Error
	if !errors.As(err, &typed) || typed.Status != 422 {
		e.t.Fatalf("status of %v", err)
	}
}

func (e *env) gaps(got []StandardMissing, names ...string) {
	e.t.Helper()
	var have []string
	for _, g := range got {
		have = append(have, g.Name)
	}
	if !slices.Equal(have, names) {
		e.t.Fatalf("missing %q, want %q", have, names)
	}
}

// With standards off nothing is asked for, whatever the texts look like.
func TestStandardsOff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("Bug", IssueInput{TypeID: ptr(e.p.kind("Bug")), StatusID: ptr(e.p.status("In Progress"))})
		e.gaps(is.StandardMissing)
		if start := e.startingText("Bug"); e.issue("Copied", IssueInput{TypeID: ptr(e.p.kind("Bug")), Description: &start}).Description != start {
			t.Error("a text was dropped although standards are off")
		}
		must(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: ptr(e.p.status("Done"))}))(t)
		bot := e.agent(e.owner, "Bot")
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot.UserID, StatusID: ptr(e.p.status("Todo"))}))(t)
		for _, tmpl := range must(e.Templates(ctx, e.owner, e.ws.ID))(t) {
			p := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: tmpl.Name, TemplateID: &tmpl.ID}))(t)
			if p.State != "published" || p.Body != tmpl.Body || len(p.StandardMissing) != 0 {
				t.Errorf("%s: state %s, missing %v", tmpl.Name, p.State, p.StandardMissing)
			}
		}
		// The counts tell what the switch would mark.
		if n := must(e.WorkspaceIncomplete(ctx, e.owner, e.ws.ID))(t); n.Issues != 2 || n.Pages != 4 || len(n.Projects) != 1 {
			t.Errorf("counted %+v", n)
		}
	})
}

func (e *env) startingText(typeName string) string {
	e.t.Helper()
	for _, st := range must(e.WorkspaceStandards(e.t.Context(), e.owner, e.ws.ID))(e.t) {
		if st.TypeName == typeName {
			return st.Body
		}
	}
	e.t.Fatalf("no standard for %s", typeName)
	return ""
}

// The text that a new issue is offered is no text until someone changes it.
func TestStartingTextIsNoText(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		start, bug := e.startingText("Bug"), ptr(e.p.kind("Bug"))
		is := e.issue("Offered", IssueInput{TypeID: bug, Description: ptr("\n" + start + "\n")})
		if is.Description != "" || is.ChecklistTotal != 0 {
			t.Errorf("saved %q", is.Description)
		}
		if now := must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: &start}))(t); now.Description != "" || now.Revision != is.Revision {
			t.Errorf("a change saved %q as revision %d", now.Description, now.Revision)
		}
		if now := must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr(start + "\nMore")}))(t); now.Description != start+"\nMore" {
			t.Errorf("a written text became %q", now.Description)
		}
		// The text of another type is not what was offered.
		if other := e.issue("Other", IssueInput{TypeID: ptr(e.p.kind("Task")), Description: &start}); other.Description != start {
			t.Errorf("the text of another type became %q", other.Description)
		}
	})
}

// Every way to an incomplete issue outside of the backlog, or to one of an
// agent, is closed.
func TestStandardsOn(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		old := e.issue("Old bug", IssueInput{TypeID: ptr(e.p.kind("Bug")), StatusID: ptr(e.p.status("In Progress"))})
		before := e.load(old.ID)
		e.standards(true)
		bug, backlog, todo, progress, done := ptr(e.p.kind("Bug")), ptr(e.p.status("Backlog")), ptr(e.p.status("Todo")), ptr(e.p.status("In Progress")), ptr(e.p.status("Done"))
		all := []string{"What happens", "What should happen", "Steps to reproduce", "priority"}
		bot := e.agent(e.owner, "Bot")

		// Turning it on marks and changes nothing else.
		marked := e.load(old.ID)
		e.gaps(marked.StandardMissing, all...)
		if marked.StatusID != before.StatusID || marked.UpdatedAt != before.UpdatedAt || marked.Revision != before.Revision {
			t.Error("the switch changed an issue")
		}

		// Creating.
		e.lacks(skip(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("x"), TypeID: bug, StatusID: todo})), all...)
		e.lacks(skip(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("x"), TypeID: bug, StatusID: backlog, AssigneeID: &bot.UserID})), all...)
		is := e.issue("New bug", IssueInput{TypeID: bug})
		if is.StatusID != *backlog {
			t.Error("an incomplete issue without a status did not start in the backlog")
		}
		if ready := e.issue("Complete", IssueInput{TypeID: bug, Description: ptr(bugText), Priority: ptr("high")}); ready.StatusID != *todo || len(ready.StandardMissing) != 0 {
			t.Error("a complete issue did not start as usual")
		}

		// Moving, on the board, by a change, in bulk, all at once and by a key.
		place := e.load(is.ID).Rank
		e.lacks(skip(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: progress, AfterID: ptr("")})), all...)
		if now := e.load(is.ID); now.Rank != place || now.StatusID != *backlog {
			t.Error("a refused move left a trace")
		}
		must(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{AfterID: ptr("")}))(t)
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: done})), all...)
		e.lacks(skip(e.UpdateIssue(ctx, e.key(e.owner, "", nil), is.ID, IssueInput{StatusID: done})), all...)
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &bot.UserID})), all...)
		bulk := must(e.BulkIssues(ctx, e.owner, BulkInput{IDs: []string{is.ID}, Change: &IssueInput{StatusID: todo}}))(t)
		if bulk.Changed != 0 || len(bulk.Failed) != 1 || bulk.Failed[0].Code != "standard_unmet" {
			t.Fatalf("bulk answered %+v", bulk)
		}
		e.gaps(bulk.Failed[0].Missing, all...)
		if moved := must(e.MoveAll(ctx, e.owner, e.p.ID, MoveAll{FromStatusID: *backlog, ToStatusID: *todo}))(t); moved.Changed != 0 || len(moved.Failed) != 1 {
			t.Errorf("move-all answered %+v", moved)
		}

		// One request may bring what is missing and the change at once.
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: progress, Description: ptr(bugText)})), "priority")
		moved := must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: progress, Description: ptr(bugText), Priority: ptr("low"), AssigneeID: &bot.UserID}))(t)
		e.gaps(moved.StandardMissing)

		// Outside of the backlog it cannot become incomplete again.
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Priority: ptr("none")})), "priority")
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr(bugStart)})), "Steps to reproduce")
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{TypeID: ptr(e.p.kind("Task"))})), "What to do", "Done when")
		// Back in the backlog it still belongs to an agent.
		must(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: backlog}))(t)
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("")})), "What happens", "What should happen", "Steps to reproduce")
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: ptr(""), Description: ptr("")}))(t)

		// An old issue can be repaired step by step, and needs all of it to move.
		e.lacks(skip(e.MoveIssue(ctx, e.owner, old.ID, MoveInput{StatusID: done})), all...)
		must(e.UpdateIssue(ctx, e.owner, old.ID, IssueInput{Description: ptr(bugStart)}))(t)
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, old.ID, IssueInput{Description: ptr("")})), all...)
		must(e.UpdateIssue(ctx, e.owner, old.ID, IssueInput{Title: ptr("Old bug, renamed")}))(t)
		must(e.UpdateIssue(ctx, e.owner, old.ID, IssueInput{Description: ptr(bugText), Priority: ptr("low")}))(t)
		must(e.MoveIssue(ctx, e.owner, old.ID, MoveInput{StatusID: done}))(t)

		// Filters and counts.
		incomplete := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{Standard: "incomplete"}))(t)
		if len(incomplete.Items) != 1 || incomplete.Items[0].ID != is.ID {
			t.Errorf("the filter found %d issues", len(incomplete.Items))
		}
		if n := must(e.ProjectIncomplete(ctx, e.owner, e.p.ID))(t); n.Issues != 1 {
			t.Errorf("counted %+v", n)
		}
		e.standards(false)
		if e.count(`SELECT COUNT(*) FROM issues WHERE standard_missing IS NOT NULL`) != 0 {
			t.Error("marks stayed after the switch was turned off")
		}
	})
}

// Ways that take an issue somewhere without a plain change.
func TestStandardsForCopiesAndTransfers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		lax, strict := e.p, e.project("Strict", "STR")
		must(e.UpdateProject(ctx, e.owner, strict.ID, ProjectInput{Standards: ptr("on")}))(t)
		parent := e.issue("Do it", IssueInput{StatusID: ptr(lax.status("In Progress")), Description: ptr(taskText)})
		must(e.CreateIssue(ctx, e.owner, lax.ID, IssueInput{Title: ptr("Part"), TypeID: ptr(lax.kind("Subtask")), ParentID: &parent.ID}))(t)
		bare := e.issue("Bare", IssueInput{StatusID: ptr(lax.status("In Progress"))})

		err := skip(e.TransferIssue(ctx, e.owner, bare.ID, TransferInput{ProjectID: strict.ID}))
		e.lacks(err, "What to do", "Done when")
		if !strings.Contains(err.Error(), bare.Key) {
			t.Errorf("%q does not name the issue", err)
		}
		moved := must(e.TransferIssue(ctx, e.owner, bare.ID, TransferInput{ProjectID: strict.ID, StatusID: ptr(strict.status("Backlog"))}))(t)
		e.gaps(moved.StandardMissing, "What to do", "Done when")
		must(e.TransferIssue(ctx, e.owner, parent.ID, TransferInput{ProjectID: strict.ID}))(t)
		if d := e.load(parent.ID); len(d.Children) != 1 || d.StatusID != strict.status("In Progress") {
			t.Errorf("the transfer lost a subtask or the status")
		}

		// Copies are never refused, but do not carry an agent into incomplete work.
		must(e.UpdateProject(ctx, e.owner, strict.ID, ProjectInput{Standards: ptr("off")}))(t)
		bot := e.agent(e.owner, "Bot")
		must(e.UpdateIssue(ctx, e.owner, bare.ID, IssueInput{StatusID: ptr(strict.status("In Progress")), AssigneeID: &bot.UserID, Recurrence: ptr("1d")}))(t)
		must(e.UpdateProject(ctx, e.owner, strict.ID, ProjectInput{Standards: ptr("on")}))(t)
		c := must(e.DuplicateIssue(ctx, e.owner, bare.ID, nil))(t)
		if c.StatusID != strict.status("Backlog") || c.AssigneeID != nil || c.AgentState != nil {
			t.Errorf("the copy is in %s with assignee %v", c.StatusID, c.AssigneeID)
		}
		e.gaps(c.StandardMissing, "What to do", "Done when")
	})
}

func TestStandardsOfPages(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		sp := e.space(e.p.ID)
		templates := must(e.Templates(ctx, e.owner, e.ws.ID))(t)
		notes := templates[slices.IndexFunc(templates, func(x Template) bool { return x.Name == "Meeting notes" })]
		e.lacks(skip(e.CreatePage(ctx, e.owner, sp, NewPageInput{Title: "Monday", TemplateID: &notes.ID, State: ptr("published")})), "Notes")
		p := must(e.CreatePage(ctx, e.owner, sp, NewPageInput{Title: "Monday", TemplateID: &notes.ID}))(t)
		if p.State != "draft" {
			t.Error("an incomplete page did not start as a draft")
		}
		e.lacks(skip(e.UpdatePage(ctx, e.owner, p.ID, PageInput{State: ptr("published")})), "Notes")
		full := "## Notes\n\nWe agreed.\n"
		must(e.UpdatePage(ctx, e.owner, p.ID, PageInput{State: ptr("published"), Body: &full, Note: ptr("Ready")}))(t)
		e.lacks(skip(e.UpdatePage(ctx, e.owner, p.ID, PageInput{Body: ptr("Nothing")})), "Notes")
		e.lacks(skip(e.RestorePage(ctx, e.owner, p.ID, ptr(int64(1)))), "Notes")
		must(e.UpdatePage(ctx, e.owner, p.ID, PageInput{State: ptr("draft")}))(t)
		must(e.RestorePage(ctx, e.owner, p.ID, ptr(int64(1))))(t)
		// Without its template nothing is asked for.
		e.ok(e.DeleteTemplate(ctx, e.owner, notes.ID))
		if got := must(e.UpdatePage(ctx, e.owner, p.ID, PageInput{State: ptr("published")}))(t); len(got.StandardMissing) != 0 {
			t.Error("a deleted template still asks for something")
		}
	})
}

// A project replaces the standard of the workspace, custom fields count, and
// changes of the standard reach the marks.
func TestOwnStandard(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.standards(true)
		size := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Size"), Type: ptr("select"), Options: &[]string{"S", "L"}}))(t)
		task := e.p.kind("Task")
		own := StandardInput{Body: ptr("## Why\n\nSay why.\n"), Sections: &[]SectionInput{{"Why", true}}, Fields: &[]string{"field:" + size.ID, "label_ids"}}
		is := e.issue("Task", IssueInput{})
		e.gaps(is.StandardMissing, "What to do", "Done when")
		must(e.SetProjectStandard(ctx, e.owner, e.p.ID, task, own))(t)
		e.gaps(e.load(is.ID).StandardMissing, "Why", "field:"+size.ID, "label_ids")
		// Repeating the guidance, or only its formatting, is not an answer.
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("## why?\n\n- **Say why.**\n")}))(t)
		e.gaps(e.load(is.ID).StandardMissing, "Why", "field:"+size.ID, "label_ids")
		label := must(e.Labels(ctx, e.owner, e.ws.ID))(t)[0].ID
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Description: ptr("### WHY\n\nBecause.\n"), Fields: map[string]any{size.ID: "S"},
			LabelIDs: &[]string{label}, StatusID: ptr(e.p.status("Todo"))}))(t)
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{Fields: map[string]any{size.ID: ""}})), "field:"+size.ID)
		e.lacks(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{DropLabels: &[]string{label}})), "label_ids")
		// What follows from other changes is only marked.
		e.ok(e.DeleteLabel(ctx, e.owner, label))
		e.gaps(e.load(is.ID).StandardMissing, "label_ids")
		e.ok(e.DeleteField(ctx, e.owner, size.ID))
		e.gaps(e.load(is.ID).StandardMissing, "label_ids")
		e.ok(e.DeleteProjectStandard(ctx, e.owner, e.p.ID, task))
		e.gaps(e.load(is.ID).StandardMissing, "What to do", "Done when")
		must(e.UpdateType(ctx, e.owner, task, TypeInput{Name: ptr("Work")}))(t)
		e.gaps(e.load(is.ID).StandardMissing)

		// Someone who only writes cannot loosen a standard through a template.
		member := e.join("Mia Member", "member")
		strict := must(e.CreateTemplate(ctx, e.owner, e.ws.ID, TemplateInput{Name: ptr("Report"), Body: ptr("## Result\n"), Sections: &[]SectionInput{{"Result", true}}}))(t)
		e.refused(skip(e.UpdateTemplate(ctx, member, strict.ID, TemplateInput{Sections: &[]SectionInput{}}, nil)), "forbidden")
		e.refused(e.DeleteTemplate(ctx, member, strict.ID), "forbidden")
		e.refused(skip(e.CreateTemplate(ctx, member, e.ws.ID, TemplateInput{Name: ptr("Mine"), Body: ptr("## A\n"), Sections: &[]SectionInput{{"A", true}}})), "forbidden")
	})
}

// aged makes all issues older than anything that is decided from now on.
func (e *env) aged() {
	e.t.Helper()
	e.sql(`UPDATE issues SET created_at = created_at - 60000`)
}

// A standard for new issues never marks or holds back those from before, also
// not those that were made while standards were off.
func TestStandardForNewIssues(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		task, todo := e.p.kind("Task"), ptr(e.p.status("Todo"))
		old := e.issue("Old", IssueInput{})
		e.aged()
		e.standards(true)
		if all := must(e.SetProjectStandard(ctx, e.owner, e.p.ID, e.p.kind("Bug"), StandardInput{Fields: &[]string{"priority"}}))(t); all.AsksFrom != nil {
			t.Errorf("a standard that says nothing about it holds since %d", *all.AsksFrom)
		}
		dates := StandardInput{Fields: &[]string{"start_date", "due_date"}, NewOnly: ptr(true)}
		first := must(e.SetProjectStandard(ctx, e.owner, e.p.ID, task, dates))(t)
		if first.AsksFrom == nil || first.Body != "" || len(first.Sections) != 0 {
			t.Fatalf("the standard is %+v", first)
		}

		e.gaps(e.load(old.ID).StandardMissing)
		must(e.MoveIssue(ctx, e.owner, old.ID, MoveInput{StatusID: ptr(e.p.status("Done"))}))(t)
		is := e.issue("New", IssueInput{})
		e.gaps(is.StandardMissing, "start_date", "due_date")
		e.lacks(skip(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: todo})), "start_date", "due_date")
		e.refused(skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StartDate: ptr(day(2)), DueDate: ptr(day(1))})), "invalid")
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StartDate: ptr(day(1)), DueDate: ptr(day(2)), StatusID: todo}))(t)
		if n := must(e.ProjectIncomplete(ctx, e.owner, e.p.ID))(t); n.Issues != 0 {
			t.Errorf("counted %+v", n)
		}

		// The time stays until the standard asks for more.
		e.sql(`UPDATE projects SET standards_from = standards_from - 1000`)
		e.sql(`UPDATE issue_standards SET asks_from = asks_from - 1000 WHERE type_id = ?`, task)
		same := must(e.SetProjectStandard(ctx, e.owner, e.p.ID, task, StandardInput{Fields: &[]string{"due_date", "start_date"}}))(t)
		if same.AsksFrom == nil || *same.AsksFrom != *first.AsksFrom-1000 {
			t.Errorf("the time moved from %d to %s", *first.AsksFrom-1000, toJSON(same.AsksFrom))
		}
		more := must(e.SetProjectStandard(ctx, e.owner, e.p.ID, task, StandardInput{Fields: &[]string{"due_date", "start_date", "priority"}}))(t)
		if more.AsksFrom == nil || *more.AsksFrom < *first.AsksFrom {
			t.Errorf("a standard that asks for more holds since %v", more.AsksFrom)
		}

		// Off and on again.
		e.standards(false)
		between := e.issue("Between", IssueInput{})
		e.aged()
		e.sql(`UPDATE issue_standards SET asks_from = asks_from - 120000 WHERE type_id = ?`, task)
		if n := must(e.ProjectIncomplete(ctx, e.owner, e.p.ID))(t); n.Issues != 0 {
			t.Errorf("turning it on would mark %d issues", n.Issues)
		}
		e.standards(true)
		e.gaps(e.load(between.ID).StandardMissing)

		must(e.SetProjectStandard(ctx, e.owner, e.p.ID, task, StandardInput{Fields: &[]string{"due_date"}, NewOnly: ptr(false)}))(t)
		e.gaps(e.load(between.ID).StandardMissing, "due_date")
	})
}

func TestRequireDates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		task := e.p.kind("Task")
		old := e.issue("Old", IssueInput{StatusID: ptr(e.p.status("In Progress"))})
		daily := e.issue("Daily", IssueInput{DueDate: ptr("2031-05-31"), Recurrence: ptr("1d")})
		e.aged()
		e.refused(skip(e.RequireDates(ctx, e.key(e.owner, "", nil), e.p.ID, true)), "session_required")
		must(e.RequireDates(ctx, e.owner, e.p.ID, true))(t)

		p := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if p.StandardsEnabled || p.Dates != "on" || !slices.Equal(p.RequiredFields[task], []string{"start_date", "due_date"}) || p.RequiredFields[p.kind("Subtask")] != nil {
			t.Fatalf("required are %v", p.RequiredFields)
		}
		// The text of the workspace stays the suggestion that it was.
		for _, st := range must(e.ProjectStandards(ctx, e.owner, e.p.ID))(t) {
			if st.TypeID == task && (deref(st.Source) != "workspace" || st.Body == "" || len(st.Sections) == 0 || len(st.Holding(false).Sections) != len(st.Sections)) {
				t.Errorf("the standard of the workspace is gone: %+v", st)
			}
		}
		// Only dates are asked for, not what the standards of the workspace say.
		e.gaps(e.load(old.ID).StandardMissing)
		for _, kind := range []string{"Epic", "Story", "Bug"} {
			e.gaps(e.issue(kind, IssueInput{TypeID: ptr(p.kind(kind))}).StandardMissing, "start_date", "due_date")
		}
		ready := e.issue("Ready", IssueInput{StartDate: ptr(day(0)), DueDate: ptr(day(6))})
		if ready.StatusID != p.status("Todo") {
			t.Error("an issue with dates did not start as usual")
		}
		e.gaps(must(e.CreateIssue(ctx, e.owner, p.ID, IssueInput{Title: ptr("Part"), TypeID: ptr(p.kind("Subtask")), ParentID: &ready.ID}))(t).StandardMissing)

		// A copy is a new issue. One that repeats by itself gets both dates.
		c := must(e.DuplicateIssue(ctx, e.owner, old.ID, nil))(t)
		e.gaps(c.StandardMissing, "due_date")
		must(e.MoveIssue(ctx, e.owner, daily.ID, MoveInput{StatusID: ptr(p.status("Done"))}))(t)
		next := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{Q: "Daily"}))(t).Items
		next = slices.DeleteFunc(next, func(is Issue) bool { return is.ID == daily.ID })
		if len(next) != 1 || deref(next[0].StartDate) != "2031-06-01" || deref(next[0].DueDate) != "2031-06-01" || next[0].StatusID != p.status("Todo") {
			t.Errorf("the next one is %+v", next)
		}

		must(e.RequireDates(ctx, e.owner, e.p.ID, false))(t)
		e.gaps(e.load(c.ID).StandardMissing)
	})
}

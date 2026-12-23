package service

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestWithoutFiles(t *testing.T) {
	const file = filesPath + "0198-a"
	for md, want := range map[string]string{
		"See ![The error](" + file + ") here":                "See The error here",
		"![a [b] c](https://e.org/x_(1).png \"Title\")":      "a [b] c",
		"![](" + file + ")":                                  "",
		"[![Build](https://e.org/b.svg)](https://e.org/b)":   "[Build](https://e.org/b)",
		"[![a](" + file + ")](" + file + ") b":               "a b",
		"[![a [b] c](" + file + ")](" + file + ")":           "a [b] c",
		"[![a \\] b](" + file + ")](https://e.org)":          "[a \\] b](https://e.org)",
		"[`a.log`](" + file + ") `[a](" + file + ")`":        "`a.log` `[a](" + file + ")`",
		"![a](" + file + " (b)) ![c](" + file + " \"\\\"\")": "a c",
		"[report.pdf](" + file + ") and [x](https://e.org)":  "report.pdf and [x](https://e.org)",
		"`![a](b)`\n```\n![a](b)\n```\n![c](<d e>)":          "`![a](b)`\n```\n![a](b)\n```\nc",
		"\\![a](https://e.org) [NOVA-1] ![open](":            "\\![a](https://e.org) [NOVA-1] ![open](",
	} {
		if got := withoutFiles(md); got != want {
			t.Errorf("%q became %q, want %q", md, got, want)
		}
	}
}

// What a template points at can change its level or be gone, and each issue still has a type
// that fits its place.
func TestTemplateKind(t *testing.T) {
	kind := func(id, level string) IssueType { return IssueType{ID: id, Level: level} }
	parts := templateParts{types: []IssueType{kind("e", "epic"), kind("t", "standard"), kind("s", "subtask")}}
	for _, tt := range []struct {
		id, level    string
		below, above bool
		want         string
		found        bool
	}{
		{"t", "standard", false, false, "t", true},
		{"gone", "epic", false, true, "e", false},
		{"gone", "subtask", true, false, "s", false},
		{"e", "standard", true, false, "t", false},
		{"s", "standard", true, true, "t", false},
		{"gone", "epic", true, false, "t", false},
	} {
		if id, found := parts.kind(templateType{templateRef{ID: tt.id}, tt.level}, tt.below, tt.above); id != tt.want || found != tt.found {
			t.Errorf("%+v gives %s, %t", tt, id, found)
		}
	}
}

func templateNames(templates []IssueTemplate) string {
	var names []string
	for _, x := range templates {
		names = append(names, x.Name)
	}
	return strings.Join(names, ", ")
}

func TestIssueTemplates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia, gus := e.join("Mia Member", "member"), e.join("Gus Gone", "member")
		bug := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("bug")}))(t)
		old := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("old")}))(t)
		area := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Area"), Type: ptr("select"), Options: &[]string{"Web", "App"}}))(t)
		chore := must(e.CreateType(ctx, e.owner, e.p.ID, TypeInput{Name: ptr("Chore"), Level: ptr("standard")}))(t)

		top := e.issue("Release", IssueInput{TypeID: ptr(e.p.kind("Epic")), Description: ptr("For [@Mia](/u/" + mia.UserID + ")"), Priority: ptr("high"),
			LabelIDs: &[]string{bug.ID, old.ID}, DueDate: ptr("2030-01-01"), Estimate: ptr(3.0), Fields: map[string]any{area.ID: "Web"}})
		first := e.issue("Test it", IssueInput{ParentID: &top.ID, Description: ptr("- [ ] Sign in ![Form](https://e.org/a.png)"), TypeID: &chore.ID, AssigneeID: &mia.UserID, StatusID: ptr(e.p.status("Done"))})
		e.issue("On a phone", IssueInput{ParentID: &first.ID, TypeID: ptr(e.p.kind("Subtask")), AssigneeID: &mia.UserID})
		e.issue("Tell people", IssueInput{ParentID: &top.ID, AssigneeID: &gus.UserID})
		gone := e.issue("In the trash", IssueInput{ParentID: &top.ID})
		e.ok(e.DeleteIssue(ctx, e.owner, gone.ID, false))

		saved := must(e.SaveIssueTemplate(ctx, mia, top.Key, " New  release "))(t)
		if fmt.Sprint(saved.SubIssues) != "[Test it On a phone Tell people]" || len(saved.LeftOut) != 0 || saved.Title != "Release" || saved.Priority != "high" ||
			saved.TypeID != e.p.kind("Epic") || len(saved.LabelIDs) != 2 || *saved.Estimate != 3 || saved.Fields[area.ID] != "Web" {
			t.Fatalf("saved %+v", saved)
		}
		if list := must(e.IssueTemplates(ctx, mia, e.p.ID))(t); len(list) != 1 || toJSON(list[0]) != toJSON(saved) {
			t.Fatalf("the list has %+v", list)
		}

		// Everything it has comes back, once, and starts anew.
		before := e.count(`SELECT COUNT(*) FROM notifications WHERE user_id = ?`, mia.UserID)
		made := must(e.CreateIssueFrom(ctx, e.owner, e.p.ID, NewIssueInput{Template: saved.ID}))(t)
		if made.Title != "Release" || made.DueDate != nil || made.StatusID != e.p.status("Todo") || len(made.LabelIDs) != 2 || made.Fields[area.ID] != "Web" ||
			len(made.SubIssues) != 3 || len(made.LeftOut) != 0 || len(made.Children) != 2 {
			t.Fatalf("made %+v", made)
		}
		below := e.load(made.SubIssues[1].ID)
		if *below.ParentID != made.SubIssues[0].ID || below.StatusID != e.p.status("Todo") || *below.AssigneeID != mia.UserID {
			t.Errorf("the subtask is %+v", below)
		}
		for i, want := range []string{"- [ ] Sign in Form", "", ""} {
			if got := e.load(made.SubIssues[i].ID).Description; got != want {
				t.Errorf("%s says %q, want %q", made.SubIssues[i].Title, got, want)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications WHERE user_id = ?`, mia.UserID) - before; n != 1 {
			t.Errorf("Mia hears of it %d times", n)
		}

		// What is given wins, also when it is empty. What is gone is named.
		e.ok(e.DeleteLabel(ctx, e.owner, old.ID))
		must(e.UpdateField(ctx, e.owner, area.ID, FieldInput{Hidden: &[]string{"Web"}}))(t)
		e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, gus.UserID))
		e.ok(e.DeleteType(ctx, e.owner, chore.ID, e.p.kind("Task")))
		if got := toJSON(must(e.IssueTemplates(ctx, mia, e.p.ID))(t)[0].LeftOut); got != `[{"field":"label","name":"old"},{"field":"field","name":"Area"},{"field":"type","name":"Chore"},{"field":"assignee","name":"Gus Gone"}]` {
			t.Errorf("left out: %s", got)
		}
		made = must(e.CreateIssueFrom(ctx, e.owner, e.p.ID, NewIssueInput{Template: "NEW RELEASE", IssueInput: IssueInput{
			Title: ptr("Release 2"), Description: ptr(""), LabelIDs: &[]string{}, Estimate: ptr(0.0), Fields: map[string]any{area.ID: "App"}}}))(t)
		if got := toJSON(made.LeftOut); got != `[{"field":"type","name":"Chore"},{"field":"assignee","name":"Gus Gone"}]` {
			t.Errorf("left out: %s", got)
		}
		if made.Title != "Release 2" || made.Description != "" || len(made.LabelIDs) != 0 || made.Estimate != nil || made.Fields[area.ID] != "App" || made.Priority != "high" {
			t.Errorf("made %+v", made)
		}
		// The name of a person does not outlive the account.
		e.ok(e.AdminDeleteUser(ctx, e.admin(), gus.UserID))
		if got := toJSON(must(e.IssueTemplates(ctx, mia, e.p.ID))(t)[0].LeftOut); !strings.HasSuffix(got, `,{"field":"assignee","name":""}]`) {
			t.Errorf("without the account: %s", got)
		}
		if raw := e.oneText(`SELECT fields || children FROM issue_templates`); strings.Contains(raw, "Gus") || strings.Contains(e.export(e.p.ID), "Gus") {
			t.Errorf("the template still names a deleted account: %s", raw)
		}
		made = must(e.CreateIssueFrom(ctx, e.owner, e.p.ID, NewIssueInput{Template: saved.ID, IssueInput: IssueInput{DropLabels: &[]string{bug.ID}}}))(t)
		if len(made.LabelIDs) != 0 {
			t.Errorf("labels are %v", made.LabelIDs)
		}

		// The default stands alone, and there is one.
		e.refused(skip(e.UpdateIssueTemplate(ctx, e.owner, saved.ID, IssueTemplateInput{IsDefault: ptr(true)})), "invalid")
		task := must(e.SaveIssueTemplate(ctx, mia, first.ID, "Two"))(t)
		e.ok(e.DeleteIssue(ctx, e.owner, below.ID, false))
		single := must(e.SaveIssueTemplate(ctx, mia, e.issue("Alone", IssueInput{}).ID, "One"))(t)
		other := must(e.SaveIssueTemplate(ctx, mia, e.issue("Other", IssueInput{}).ID, "Other"))(t)
		must(e.UpdateIssueTemplate(ctx, e.owner, single.ID, IssueTemplateInput{IsDefault: ptr(true)}))(t)
		must(e.UpdateIssueTemplate(ctx, e.owner, other.ID, IssueTemplateInput{IsDefault: ptr(true)}))(t)
		if n := e.count(`SELECT COUNT(*) FROM issue_templates WHERE is_default`); n != 1 {
			t.Errorf("%d defaults", n)
		}
		e.refused(skip(e.SaveIssueTemplate(ctx, mia, top.ID, "other")), "invalid")
		if again := must(e.SaveIssueTemplate(ctx, mia, e.issue("Again", IssueInput{}).ID, "OTHER"))(t); again.ID != other.ID || !again.IsDefault || again.Name != "OTHER" || again.Title != "Again" {
			t.Errorf("replaced by %+v", again)
		}
		e.refused(skip(e.UpdateIssueTemplate(ctx, mia, task.ID, IssueTemplateInput{Name: ptr("one")})), "exists")
		if plain := must(e.CreateIssueFrom(ctx, mia, e.p.ID, NewIssueInput{IssueInput: IssueInput{Title: ptr("Plain")}}))(t); plain.Title != "Plain" || plain.SubIssues == nil || plain.LeftOut == nil {
			t.Errorf("without a template: %+v", plain)
		}
		e.ok(e.DeleteIssueTemplate(ctx, mia, task.ID))
		if got := templateNames(must(e.IssueTemplates(ctx, mia, e.p.ID))(t)); got != "New release, One, OTHER" {
			t.Errorf("the templates are %s", got)
		}
		e.refused(skip(e.CreateIssueFrom(ctx, mia, e.p.ID, NewIssueInput{Template: task.ID})), "invalid")
		elsewhere := e.project("Atlas", "ATL")
		e.refused(skip(e.CreateIssueFrom(ctx, mia, elsewhere.ID, NewIssueInput{Template: saved.ID})), "invalid")
	})
}

// All of them or none, and the standard of the project holds.
func TestIssueTemplateAndStandards(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		top := e.issue("Release", IssueInput{Description: ptr("Go")})
		for i := range maxPlanIssues {
			e.issue(fmt.Sprintf("Step %d", i+1), IssueInput{ParentID: &top.ID, AssigneeID: &bot.UserID})
		}
		saved := must(e.SaveIssueTemplate(ctx, e.owner, top.ID, "Release"))(t)
		if len(saved.SubIssues) != maxPlanIssues || saved.SubIssues[0] != "Step 1" || saved.SubIssues[maxPlanIssues-1] != fmt.Sprintf("Step %d", maxPlanIssues) {
			t.Fatalf("the template has %v", saved.SubIssues)
		}
		must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Area"), Type: ptr("text"), Required: ptr(true)}))(t)
		must(e.RequireDates(ctx, e.owner, e.p.ID, true))(t)

		// The form shows what the topmost one lacks. The rest waits in the backlog.
		before := e.everything()
		e.refused(skip(e.CreateIssueFrom(ctx, e.owner, e.p.ID, NewIssueInput{Template: saved.ID})), "invalid")
		area := e.oneText(`SELECT id FROM custom_fields`)
		full := NewIssueInput{Template: saved.ID, IssueInput: IssueInput{Fields: map[string]any{area: "Web"}, StatusID: ptr(e.p.status("Todo"))}}
		e.refused(skip(e.CreateIssueFrom(ctx, e.owner, e.p.ID, full)), "standard_unmet")
		full.StartDate, full.DueDate = ptr("2030-01-01"), ptr("2030-01-02")
		// Nothing but a title of 301 characters stands in the way of the 30th.
		raw := e.oneText(`SELECT children FROM issue_templates`)
		e.sql(`UPDATE issue_templates SET children = ?`, strings.Replace(raw, `"Step 30"`, `"`+strings.Repeat("x", 301)+`"`, 1))
		err := skip(e.CreateIssueFrom(ctx, e.owner, e.p.ID, full))
		if e.refused(err, "invalid"); err.Error() != "Nothing was created.\nSub-issue 30 of the template (\""+strings.Repeat("x", 59)+"…\"): Title is too long" {
			t.Errorf("refused with %q", err)
		}
		// The type of the topmost one is wrong, and not the issues below it.
		below := full
		below.TypeID, below.ParentID = ptr(e.p.kind("Subtask")), &top.ID
		err = skip(e.CreateIssueFrom(ctx, e.owner, e.p.ID, below))
		if e.refused(err, "invalid"); err.Error() != "The template has sub-issues, which a subtask cannot have. Choose another type" {
			t.Errorf("a subtask with sub-issues is refused with %q", err)
		}
		if after := e.everything(); after != before {
			t.Errorf("a refused template left %s, before it was %s", after, before)
		}
		e.sql(`UPDATE issue_templates SET children = ?`, raw)

		made := must(e.CreateIssueFrom(ctx, e.owner, e.p.ID, full))(t)
		if made.StatusID != e.p.status("Todo") || len(made.SubIssues) != maxPlanIssues {
			t.Fatalf("made %+v", made)
		}
		for _, c := range made.Children {
			if c.StatusID != e.p.status("Backlog") || c.AssigneeID != nil || len(c.StandardMissing) != 2 {
				t.Fatalf("the sub-issue is %+v", c)
			}
		}

		e.issue("One more", IssueInput{ParentID: &top.ID, StartDate: ptr("2030-01-01"), DueDate: ptr("2030-01-01"), Fields: map[string]any{area: "x"}})
		e.refused(skip(e.SaveIssueTemplate(ctx, e.owner, top.ID, "Too much")), "invalid")
	})
}

// Every form for a new issue loads all templates, so their texts have one limit together.
func TestIssueTemplatesHaveOneLimitForTheirTexts(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("Long", IssueInput{Description: ptr(strings.Repeat("x", 300_000))})
		e.issue("Below", IssueInput{ParentID: &is.ID, Description: ptr(strings.Repeat("x", 300_000))})
		short := e.issue("Short", IssueInput{})
		must(e.SaveIssueTemplate(ctx, e.owner, is.ID, "One"))(t)
		must(e.SaveIssueTemplate(ctx, e.owner, is.ID, "one"))(t)
		e.refused(skip(e.SaveIssueTemplate(ctx, e.owner, is.ID, "Two")), "invalid")
		must(e.SaveIssueTemplate(ctx, e.owner, short.ID, "Two"))(t)
		if got := templateNames(must(e.IssueTemplates(ctx, e.owner, e.p.ID))(t)); got != "one, Two" {
			t.Errorf("the templates are %s", got)
		}
	})
}

// A stranger's words stay a stranger's words.
func TestIssueTemplateFromOutside(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		bot := e.agent(e.owner, "Bot")
		is := e.issue("From a stranger", IssueInput{})
		e.issue("Below", IssueInput{ParentID: &is.ID})
		e.sql(`UPDATE issues SET outside = TRUE WHERE id = ?`, is.ID)
		must(e.SaveIssueTemplate(ctx, bot, is.ID, "Mine"))(t)
		made := must(e.CreateIssueFrom(ctx, bot, e.p.ID, NewIssueInput{Template: "mine"}))(t)
		if !made.Outside || e.load(made.SubIssues[0].ID).Outside {
			t.Errorf("outside: %t, below it %t", made.Outside, e.load(made.SubIssues[0].ID).Outside)
		}
		e.refused(skip(e.UpdateIssue(ctx, bot, made.ID, IssueInput{StatusID: ptr(e.p.status("In Progress"))})), "approval_needed")
	})
}

func TestIssueTemplatesMoveWithTheirLabels(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		label := must(e.CreateLabel(ctx, e.owner, e.ws.ID, LabelInput{Name: ptr("bug")}))(t)
		is := e.issue("Bug", IssueInput{LabelIDs: &[]string{label.ID}})
		must(e.SaveIssueTemplate(ctx, e.owner, is.ID, "Bug"))(t)
		e.ok(e.DeleteIssue(ctx, e.owner, is.ID, false))
		e.ok(e.DeleteIssue(ctx, e.owner, is.ID, true))
		other := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Elsewhere")}))(t)
		must(e.MoveProject(ctx, e.owner, e.p.ID, MoveProjectInput{WorkspaceID: other.ID}))(t)
		labels := must(e.Labels(ctx, e.owner, other.ID))(t)
		i := slices.IndexFunc(labels, func(l Label) bool { return l.Name == "bug" })
		if got := must(e.IssueTemplates(ctx, e.owner, e.p.ID))(t)[0]; i < 0 || len(got.LeftOut) != 0 || !slices.Equal(got.LabelIDs, []string{labels[i].ID}) {
			t.Errorf("after the move: %+v", got)
		}
	})
}

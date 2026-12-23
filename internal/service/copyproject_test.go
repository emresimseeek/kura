package service

import (
	"slices"
	"strings"
	"testing"
)

// Everything that the copy points at is its own.
func TestCopyProject(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia, gus := e.join("Mia Member", "member"), e.join("Gus Guest", "member")
		src := e.p
		upload := e.upload(e.owner, "a picture")
		picture := "## Steps\n\n![Shot](" + filesPath + upload.ID + ")"
		must(e.UpdateProject(ctx, e.owner, src.ID, ProjectInput{SprintsEnabled: ptr(true), SprintsAuto: ptr(true), AgentApproval: ptr(true), ReleaseAuto: ptr(true),
			QuietMinutes: ptr(int64(30)), TakeBack: ptr(true), ParentDone: ptr("tell"), ArchiveAfter: ptr(int64(14)), Standards: ptr("on"), AgentText: ptr("Be kind"),
			Description: ptr("The old one")}))(t)
		must(e.SetTransitions(ctx, e.owner, src.ID, []TransitionInput{{ToStatusID: src.status("Done"), FromStatusID: src.status("In Review"), MinRole: "admin"},
			{ToStatusID: src.status("Todo")}}))(t)
		extra := must(e.CreateStatus(ctx, e.owner, src.ID, StatusInput{Name: ptr("Waits"), Category: ptr("in_progress"), WaitsForPerson: ptr(true)}))(t)
		area := must(e.CreateField(ctx, e.owner, src.ID, FieldInput{Name: ptr("Area"), Type: ptr("select"), Options: &[]string{"Web", "App"}, DefaultValue: "Web"}))(t)
		must(e.CreateField(ctx, e.owner, src.ID, FieldInput{Name: ptr("Tester"), Type: ptr("user"), DefaultValue: gus.UserID}))(t)
		task := src.kind("Task")
		must(e.UpdateType(ctx, e.owner, task, TypeInput{PlanFirst: ptr(true)}))(t)
		e.sql(`UPDATE issue_types SET plan_first_at = 1 WHERE id = ?`, task)
		must(e.SetProjectStandard(ctx, e.owner, src.ID, task, StandardInput{Body: &picture, Sections: &[]SectionInput{{"Steps", true}},
			Fields: &[]string{"priority", "field:" + area.ID}, Done: &[]string{"boxes"}, NewOnly: ptr(true)}))(t)
		e.sql(`UPDATE issue_standards SET asks_from = 1 WHERE type_id = ?`, task)
		must(e.RequireDates(ctx, e.owner, src.ID, true))(t)
		e.sql(`UPDATE projects SET dates_since = 1 WHERE id = ?`, src.ID)
		text := "## Why\n\n![Shot](" + filesPath + e.upload(e.owner, "another").ID + ")"
		must(e.CreateTemplate(ctx, e.owner, e.ws.ID, TemplateInput{Name: ptr("Plan"), Body: &text, ProjectID: &src.ID}))(t)
		is := e.issue("Usual", IssueInput{TypeID: &task, Priority: ptr("low"), Description: ptr("## Steps\n\nGo"), StartDate: ptr("2030-01-01"), DueDate: ptr("2030-01-01"),
			Fields: map[string]any{area.ID: "App"}})
		below := e.issue("Below", IssueInput{TypeID: ptr(src.kind("Subtask")), ParentID: &is.ID})
		must(e.SaveIssueTemplate(ctx, e.owner, below.ID, "Small"))(t)
		must(e.SaveIssueTemplate(ctx, e.owner, is.ID, "Whole"))(t)

		got := must(e.CreateProjectFrom(ctx, mia, e.ws.ID, NewProjectInput{ProjectInput: ProjectInput{Name: ptr("Copy"), ReleaseAuto: ptr(false)}, CopyFrom: src.ID}))(t)
		if !got.SprintsEnabled || !got.SprintsAuto || *got.SprintsAutoBy != mia.UserID || !got.AgentApproval || got.ReleaseAuto || got.AgentQuietMinutes != 30 || !got.AgentTakeBack ||
			got.ParentDone != "tell" || got.ArchiveAfterDays != 14 || got.Standards != "on" || got.AgentText != "Be kind" || got.Description != "" || got.Dates != "on" {
			t.Errorf("the switches are %+v", got)
		}
		if got.DatesFrom == nil || *got.DatesFrom < got.CreatedAt {
			t.Errorf("dates are asked from %v", got.DatesFrom)
		}
		if len(got.Members) != 1 || got.Members[0].UserID != mia.UserID || got.Access != "manage" {
			t.Errorf("the members are %+v", got.Members)
		}
		if waits := got.status("Waits"); waits == extra.ID || len(got.Statuses) != 6 || got.Statuses[4].Name != "Waits" {
			t.Errorf("the statuses are %+v", got.Statuses)
		}
		moves := []string{}
		for _, m := range got.Transitions {
			move := m.MinRole
			for _, st := range got.Statuses {
				if st.ID == deref(m.FromStatusID) {
					move += " from " + st.Name
				}
				if st.ID == m.ToStatusID {
					move += " to " + st.Name
				}
			}
			moves = append(moves, move)
		}
		if slices.Sort(moves); strings.Join(moves, ", ") != "admin from In Review to Done, member to Todo" {
			t.Errorf("the transitions are %s", moves)
		}
		field, standards := got.Fields[0], must(e.ProjectStandards(ctx, mia, got.ID))(t)
		i := slices.IndexFunc(standards, func(st ProjectStandard) bool { return st.TypeID == got.kind("Task") })
		if field.ID == area.ID || field.DefaultValue != "Web" || got.Fields[1].DefaultValue != gus.UserID || i < 0 ||
			!slices.Contains(standards[i].Fields, "field:"+field.ID) || deref(standards[i].Source) != "project" || *standards[i].AsksFrom < got.CreatedAt || standards[i].Done[0] != "boxes" {
			t.Errorf("the fields are %+v, the standards %+v", got.Fields, standards)
		}
		if j := slices.IndexFunc(got.Types, func(k IssueType) bool { return k.Name == "Task" }); *got.Types[j].PlanFirstAt < got.CreatedAt {
			t.Errorf("a plan is asked from %d", *got.Types[j].PlanFirstAt)
		}
		files := fileIDs(standards[i].Body)
		for _, x := range must(e.Templates(ctx, mia, e.ws.ID))(t) {
			if deref(x.ProjectID) == got.ID {
				files = append(files, fileIDs(x.Body)...)
			}
		}
		if len(files) != 2 || e.count(`SELECT COUNT(*) FROM files WHERE id IN (?, ?) AND (template_id IS NOT NULL OR standard_id IS NOT NULL)`, files[0], files[1]) != 2 || slices.Contains(files, upload.ID) {
			t.Errorf("the files are %v", files)
		}
		templates := must(e.IssueTemplates(ctx, mia, got.ID))(t)
		if templateNames(templates) != "Small, Whole" || templates[0].TypeID != got.kind("Subtask") || templates[1].TypeID != got.kind("Task") ||
			templates[1].Fields[field.ID] != "App" || len(templates[1].LeftOut) != 0 || len(templates[1].SubIssues) != 1 {
			t.Errorf("the issue templates are %+v", templates)
		}
		if raw := e.oneText(`SELECT fields || children FROM issue_templates WHERE project_id = ? AND name = 'Whole'`, got.ID); strings.Contains(raw, src.kind("Subtask")) {
			t.Errorf("a sub-issue still has the old type: %s", raw)
		}

		// The two go their own ways, and the old one can go.
		e.ok(e.DeleteProject(ctx, e.owner, src.ID))
		if e.read(mia, files[0]) != "a picture" {
			t.Error("the file of the standard is gone")
		}
		must(e.CreateIssueFrom(ctx, mia, got.ID, NewIssueInput{Template: "Whole", IssueInput: IssueInput{StartDate: ptr("2030-01-01"), DueDate: ptr("2030-01-01")}}))(t)
	})
}

func TestCopyProjectNeedsToSeeIt(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		mia := e.join("Mia Member", "member")
		private := e.project("Vault", "VLT")
		must(e.CreateField(ctx, e.owner, private.ID, FieldInput{Name: ptr("Owner"), Type: ptr("user"), DefaultValue: mia.UserID, Required: ptr(false)}))(t)
		must(e.UpdateProject(ctx, e.owner, private.ID, ProjectInput{Visibility: ptr("private")}))(t)
		copyOf := func(a Actor, workspaceID, id string, in ProjectInput) (ProjectDetail, error) {
			in.Name = ptr("Copy")
			return e.CreateProjectFrom(ctx, a, workspaceID, NewProjectInput{ProjectInput: in, CopyFrom: id})
		}
		e.refused(skip(copyOf(mia, e.ws.ID, private.ID, ProjectInput{})), "not_found")
		e.refused(skip(copyOf(e.key(e.owner, "", nil), e.ws.ID, private.ID, ProjectInput{})), "session_required")
		other := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Elsewhere")}))(t)
		e.refused(skip(copyOf(e.owner, other.ID, private.ID, ProjectInput{})), "not_found")

		got := must(copyOf(e.owner, e.ws.ID, private.ID, ProjectInput{}))(t)
		if got.Visibility != "private" || got.Fields[0].DefaultValue != nil {
			t.Errorf("the copy is %s, and its field starts with %v", got.Visibility, got.Fields[0].DefaultValue)
		}
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("public")}))(t)
		if got := must(copyOf(mia, e.ws.ID, e.p.ID, ProjectInput{}))(t); got.Visibility != "workspace" {
			t.Errorf("the copy of a public project is %s", got.Visibility)
		}
	})
}

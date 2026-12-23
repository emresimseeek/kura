package service

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
)

type operation struct {
	name string
	need level
	// deletes needs the scope delete as well.
	deletes bool
	// person is refused for every key.
	person bool
	run    func(ctx context.Context, a Actor) error
}

func skip[T any](_ T, err error) error { return err }

// fixture has one of everything in a project.
type fixture struct {
	issue, other, trashed          IssueDetail
	page                           PageDetail
	comment                        Comment
	sprint, next                   Sprint
	release                        Release
	link                           IssueLink
	url                            IssueURL
	entry                          TimeEntry
	field                          CustomField
	filter                         SavedFilter
	template                       Template
	issueTemplate                  IssueTemplate
	file                           File
	extraStatus                    Status
	extraType                      IssueType
	inProgress, todo, taskType, sp string
}

func (e *env) fixture() fixture {
	t, ctx := e.t, e.t.Context()
	var f fixture
	f.todo, f.inProgress, f.taskType, f.sp = e.p.status("Todo"), e.p.status("In Progress"), e.p.kind("Task"), e.space(e.p.ID)
	f.issue, f.other, f.trashed = e.issue("Secret plan", IssueInput{}), e.issue("Another", IssueInput{}), e.issue("Gone", IssueInput{})
	e.ok(e.DeleteIssue(ctx, e.owner, f.trashed.ID, false))
	f.page = must(e.CreatePage(ctx, e.owner, f.sp, NewPageInput{Title: "Secret page"}))(t)
	f.comment = must(e.AddComment(ctx, e.owner, f.issue.ID, "", "Secret words", ""))(t)
	f.sprint = must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr("One"), StartDate: ptr(day(0)), EndDate: ptr(day(7))}))(t)
	f.next = must(e.CreateSprint(ctx, e.owner, e.p.ID, SprintInput{Name: ptr("Two")}))(t)
	f.release = must(e.CreateRelease(ctx, e.owner, e.p.ID, ReleaseInput{Name: ptr("v1")}))(t)
	f.link = must(e.LinkIssue(ctx, e.owner, f.issue.ID, "relates", f.other.ID))(t)
	f.url = must(e.AddIssueURL(ctx, e.owner, f.issue.ID, IssueURLInput{URL: "https://example.com"}))(t)
	f.entry = must(e.AddTime(ctx, e.owner, f.issue.ID, TimeInput{Seconds: ptr(int64(60))}))(t)
	f.field = must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Area"), Type: ptr("text")}))(t)
	f.filter = must(e.CreateFilter(ctx, e.owner, e.ws.ID, FilterInput{Name: ptr("Mine"), ProjectID: &e.p.ID, Query: &map[string]string{}, IsShared: ptr(true)}))(t)
	f.template = must(e.CreateTemplate(ctx, e.owner, e.ws.ID, TemplateInput{Name: ptr("Plan"), Body: ptr("## Plan"), ProjectID: &e.p.ID}))(t)
	f.issueTemplate = must(e.SaveIssueTemplate(ctx, e.owner, f.other.ID, "Usual"))(t)
	f.file = must(e.AddFile(ctx, e.owner, f.issue.ID, "", "a.txt", strings.NewReader("secret")))(t)
	f.extraStatus = must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Extra"), Category: ptr("todo")}))(t)
	f.extraType = must(e.CreateType(ctx, e.owner, e.p.ID, TypeInput{Name: ptr("Chore"), Level: ptr("standard")}))(t)
	return f
}

// operations of a project, in an order in which one person can run them all.
func (e *env) operations(f fixture, elsewhere ProjectDetail) []operation {
	s, id, i, pg := e.Service, e.p.ID, f.issue.ID, f.page.ID
	read := func(name string, run func(ctx context.Context, a Actor) error) operation {
		return operation{name: name, need: canRead, run: run}
	}
	write := func(name string, run func(ctx context.Context, a Actor) error) operation {
		return operation{name: name, need: canWrite, run: run}
	}
	remove := func(name string, run func(ctx context.Context, a Actor) error) operation {
		return operation{name: name, need: canWrite, deletes: true, run: run}
	}
	confirm := func(name string, run func(ctx context.Context, a Actor) error) operation {
		return operation{name: name, need: canWrite, person: true, run: run}
	}
	manage := func(name string, run func(ctx context.Context, a Actor) error) operation {
		return operation{name: name, need: canManage, person: true, run: run}
	}
	own := func(name string, run func(ctx context.Context, a Actor) error) operation {
		return operation{name: name, need: canRead, person: true, run: run}
	}
	return []operation{
		read("Project", func(ctx context.Context, a Actor) error { return skip(s.Project(ctx, a, id)) }),
		read("Issue", func(ctx context.Context, a Actor) error { return skip(s.Issue(ctx, a, i)) }),
		read("Issue by key", func(ctx context.Context, a Actor) error { return skip(s.Issue(ctx, a, f.issue.Key)) }),
		read("Issues", func(ctx context.Context, a Actor) error {
			return skip(s.Issues(ctx, a, e.ws.ID, IssueFilter{ProjectID: []string{id}}))
		}),
		read("Activity", func(ctx context.Context, a Actor) error {
			return skip(s.Activity(ctx, a, e.ws.ID, ActivityQuery{ProjectID: id}))
		}),
		read("Comments", func(ctx context.Context, a Actor) error { return skip(s.Comments(ctx, a, i, "")) }),
		read("History", func(ctx context.Context, a Actor) error { return skip(s.History(ctx, a, i, "", "", 0)) }),
		read("OpenFile", func(ctx context.Context, a Actor) error {
			_, c, err := s.OpenFile(ctx, a, f.file.ID)
			if err == nil {
				c.Close()
			}
			return err
		}),
		read("IssueURLs", func(ctx context.Context, a Actor) error { return skip(s.IssueURLs(ctx, a, i)) }),
		read("Handovers", func(ctx context.Context, a Actor) error { return skip(s.Handovers(ctx, a, i)) }),
		read("Around", func(ctx context.Context, a Actor) error {
			_, _, err := s.Around(ctx, a, i, 100)
			return err
		}),
		read("TimeEntries", func(ctx context.Context, a Actor) error { return skip(s.TimeEntries(ctx, a, i)) }),
		read("CountRipe", func(ctx context.Context, a Actor) error { return skip(s.CountRipe(ctx, a, id, 7)) }),
		read("ProjectLinks", func(ctx context.Context, a Actor) error { return skip(s.ProjectLinks(ctx, a, id)) }),
		read("Sprints", func(ctx context.Context, a Actor) error { return skip(s.Sprints(ctx, a, id)) }),
		read("Burndown", func(ctx context.Context, a Actor) error { return ignore409(skip(s.Burndown(ctx, a, f.sprint.ID))) }),
		read("Velocity", func(ctx context.Context, a Actor) error { return skip(s.Velocity(ctx, a, id)) }),
		read("Flow", func(ctx context.Context, a Actor) error { return skip(s.Flow(ctx, a, id)) }),
		read("UsualTimes", func(ctx context.Context, a Actor) error { return skip(s.UsualTimes(ctx, a, id)) }),
		own("SetReminder", func(ctx context.Context, a Actor) error {
			return skip(s.SetReminder(ctx, a, i, "", ReminderInput{Date: day(30), Time: "09:00"}))
		}),
		own("SetReminder for a page", func(ctx context.Context, a Actor) error {
			return skip(s.SetReminder(ctx, a, "", pg, ReminderInput{Date: day(30), Time: "09:00"}))
		}),
		own("DropReminder", func(ctx context.Context, a Actor) error { return s.DropReminder(ctx, a, i, "") }),
		read("Releases", func(ctx context.Context, a Actor) error { return skip(s.Releases(ctx, a, id)) }),
		read("Release", func(ctx context.Context, a Actor) error { return skip(s.Release(ctx, a, f.release.ID)) }),
		read("ReleaseNotes", func(ctx context.Context, a Actor) error { return skip(s.ReleaseNotes(ctx, a, f.release.ID)) }),
		read("ProjectStandards", func(ctx context.Context, a Actor) error { return skip(s.ProjectStandards(ctx, a, id)) }),
		read("IssueTemplates", func(ctx context.Context, a Actor) error { return skip(s.IssueTemplates(ctx, a, id)) }),
		read("Pages", func(ctx context.Context, a Actor) error { return skip(s.Pages(ctx, a, f.sp, false)) }),
		read("Page", func(ctx context.Context, a Actor) error { return skip(s.Page(ctx, a, pg)) }),
		read("PageRevisions", func(ctx context.Context, a Actor) error { return skip(s.PageRevisions(ctx, a, pg)) }),
		read("PageRevision", func(ctx context.Context, a Actor) error { return skip(s.PageRevision(ctx, a, pg, 1)) }),
		read("ExportProject", func(ctx context.Context, a Actor) error { return written(s.ExportProject(ctx, a, id, "json")) }),
		read("ExportProject csv", func(ctx context.Context, a Actor) error { return written(s.ExportProject(ctx, a, id, "csv")) }),
		read("ExportSpace", func(ctx context.Context, a Actor) error { return written(s.ExportSpace(ctx, a, f.sp)) }),
		read("Search", func(ctx context.Context, a Actor) error {
			return skip(s.Search(ctx, a, e.ws.ID, SearchInput{Q: "secret", ProjectID: id}))
		}),

		write("CreateIssue", func(ctx context.Context, a Actor) error {
			return skip(s.CreateIssue(ctx, a, id, IssueInput{Title: ptr("New")}))
		}),
		write("CreateIssuePlan", func(ctx context.Context, a Actor) error {
			return skip(s.CreateIssuePlan(ctx, a, id, IssuePlanInput{Issue: IssueInput{Title: ptr("Whole")}, Plan: []PlannedIssue{{IssueInput: IssueInput{Title: ptr("Part")}}}}))
		}),
		write("CreateIssueFrom", func(ctx context.Context, a Actor) error {
			return skip(s.CreateIssueFrom(ctx, a, id, NewIssueInput{Template: f.issueTemplate.ID}))
		}),
		write("SaveIssueTemplate", func(ctx context.Context, a Actor) error {
			return skip(s.SaveIssueTemplate(ctx, a, i, "Another"))
		}),
		write("UpdateIssueTemplate", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateIssueTemplate(ctx, a, f.issueTemplate.ID, IssueTemplateInput{Name: ptr("Renamed")}))
		}),
		manage("UpdateIssueTemplate default", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateIssueTemplate(ctx, a, f.issueTemplate.ID, IssueTemplateInput{IsDefault: ptr(true)}))
		}),
		remove("DeleteIssueTemplate", func(ctx context.Context, a Actor) error {
			return s.DeleteIssueTemplate(ctx, a, f.issueTemplate.ID)
		}),
		write("UpdateIssue", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateIssue(ctx, a, i, IssueInput{Title: ptr("Changed")}))
		}),
		write("MoveIssue", func(ctx context.Context, a Actor) error {
			return skip(s.MoveIssue(ctx, a, i, MoveInput{StatusID: &f.inProgress, AfterID: ptr("")}))
		}),
		write("ClaimIssue", func(ctx context.Context, a Actor) error {
			return ignore409(skip(s.ClaimIssue(ctx, a, i, ClaimInput{})))
		}),
		write("ClaimNext", func(ctx context.Context, a Actor) error {
			return ignore409(skip(s.ClaimNext(ctx, a, id, ClaimInput{})))
		}),
		write("AskQuestion", func(ctx context.Context, a Actor) error {
			err := skip(s.AskQuestion(ctx, a, i, QuestionInput{Body: "Which?", Options: twoWays}))
			if err != nil && strings.HasPrefix(err.Error(), "Only agents") {
				err = nil
			}
			return ignore409(err)
		}),
		write("TakeBackAgent", func(ctx context.Context, a Actor) error { return ignore409(skip(s.TakeBackAgent(ctx, a, i))) }),
		write("DuplicateIssue", func(ctx context.Context, a Actor) error { return skip(s.DuplicateIssue(ctx, a, i, nil)) }),
		write("RestoreIssue", func(ctx context.Context, a Actor) error { return skip(s.RestoreIssue(ctx, a, f.trashed.ID)) }),
		write("ArchiveDone", func(ctx context.Context, a Actor) error { return skip(s.ArchiveDone(ctx, a, id, ArchiveDone{})) }),
		write("MoveAll", func(ctx context.Context, a Actor) error {
			return skip(s.MoveAll(ctx, a, id, MoveAll{FromStatusID: f.inProgress, ToStatusID: f.todo}))
		}),
		write("LinkIssue", func(ctx context.Context, a Actor) error {
			return skip(s.LinkIssue(ctx, a, i, "blocks", f.other.ID))
		}),
		write("AddIssueURL", func(ctx context.Context, a Actor) error {
			return skip(s.AddIssueURL(ctx, a, i, IssueURLInput{URL: "https://example.org"}))
		}),
		write("UpdateIssueURL", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateIssueURL(ctx, a, f.url.ID, IssueURLChange{Title: ptr("Docs")}))
		}),
		write("AddTime", func(ctx context.Context, a Actor) error {
			return skip(s.AddTime(ctx, a, i, TimeInput{Seconds: ptr(int64(5))}))
		}),
		write("StartTimer", func(ctx context.Context, a Actor) error { return skip(s.StartTimer(ctx, a, i, "")) }),
		write("AddComment", func(ctx context.Context, a Actor) error { return skip(s.AddComment(ctx, a, i, "", "Hello", "")) }),
		write("AddComment on a page", func(ctx context.Context, a Actor) error { return skip(s.AddComment(ctx, a, "", pg, "Hello", "")) }),
		write("AddFile", func(ctx context.Context, a Actor) error {
			return skip(s.AddFile(ctx, a, i, "", "b.txt", strings.NewReader("b")))
		}),
		write("CreateSprint", func(ctx context.Context, a Actor) error {
			return skip(s.CreateSprint(ctx, a, id, SprintInput{Name: ptr("Three")}))
		}),
		write("UpdateSprint", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateSprint(ctx, a, f.sprint.ID, SprintInput{Goal: ptr("Ship")}))
		}),
		write("StartSprint", func(ctx context.Context, a Actor) error { return skip(s.StartSprint(ctx, a, f.sprint.ID, nil, nil)) }),
		write("CloseSprint", func(ctx context.Context, a Actor) error { return skip(s.CloseSprint(ctx, a, f.sprint.ID, f.next.ID)) }),
		write("CreateRelease", func(ctx context.Context, a Actor) error {
			return skip(s.CreateRelease(ctx, a, id, ReleaseInput{Name: ptr("v2")}))
		}),
		write("UpdateRelease", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateRelease(ctx, a, f.release.ID, ReleaseInput{State: ptr("released")}))
		}),
		write("SetReleaseIssues", func(ctx context.Context, a Actor) error {
			return skip(s.SetReleaseIssues(ctx, a, f.release.ID, ReleaseIssuesInput{Add: []string{i}}))
		}),
		write("ShipRelease", func(ctx context.Context, a Actor) error {
			return ignore409(skip(s.ShipRelease(ctx, a, f.release.ID, "")))
		}),
		write("PublishRelease", func(ctx context.Context, a Actor) error {
			return skip(s.PublishRelease(ctx, a, id, PublishInput{Name: "v3"}))
		}),
		write("CreatePage", func(ctx context.Context, a Actor) error {
			return skip(s.CreatePage(ctx, a, f.sp, NewPageInput{Title: "New"}))
		}),
		write("UpdatePage", func(ctx context.Context, a Actor) error {
			return skip(s.UpdatePage(ctx, a, pg, PageInput{Body: ptr("Text"), Note: ptr("Second")}))
		}),
		confirm("ConfirmPage", func(ctx context.Context, a Actor) error {
			p, err := s.Page(ctx, a, pg)
			if err != nil {
				return err
			}
			return skip(s.ConfirmPage(ctx, a, pg, p.Revision))
		}),
		confirm("UnconfirmPage", func(ctx context.Context, a Actor) error { return s.UnconfirmPage(ctx, a, pg) }),
		write("MovePage", func(ctx context.Context, a Actor) error {
			return skip(s.MovePage(ctx, a, pg, MovePageInput{AfterID: ptr("")}))
		}),
		write("RestorePage", func(ctx context.Context, a Actor) error { return skip(s.RestorePage(ctx, a, pg, ptr(int64(1)))) }),
		write("LinkPageIssue", func(ctx context.Context, a Actor) error { return s.LinkPageIssue(ctx, a, pg, i) }),
		write("UnlinkPageIssue", func(ctx context.Context, a Actor) error { return s.UnlinkPageIssue(ctx, a, pg, i) }),
		write("CreateTemplate", func(ctx context.Context, a Actor) error {
			return skip(s.CreateTemplate(ctx, a, e.ws.ID, TemplateInput{Name: ptr("Note"), Body: ptr("Text"), ProjectID: &id}))
		}),
		write("UpdateTemplate", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateTemplate(ctx, a, f.template.ID, TemplateInput{Name: ptr("Plans")}, nil))
		}),
		write("CreateFilter shared", func(ctx context.Context, a Actor) error {
			return skip(s.CreateFilter(ctx, a, e.ws.ID, FilterInput{Name: ptr("All"), ProjectID: &id, Query: &map[string]string{}, IsShared: ptr(true)}))
		}),
		write("TransferIssue", func(ctx context.Context, a Actor) error {
			return skip(s.TransferIssue(ctx, a, f.other.ID, TransferInput{ProjectID: elsewhere.ID}))
		}),

		remove("DeleteIssueURL", func(ctx context.Context, a Actor) error { return s.DeleteIssueURL(ctx, a, f.url.ID) }),
		remove("UnlinkIssues", func(ctx context.Context, a Actor) error { return s.UnlinkIssues(ctx, a, f.link.ID) }),
		remove("DeleteFile", func(ctx context.Context, a Actor) error { return s.DeleteFile(ctx, a, f.file.ID) }),
		remove("DeleteSprint", func(ctx context.Context, a Actor) error { return s.DeleteSprint(ctx, a, f.next.ID) }),
		remove("DeleteRelease", func(ctx context.Context, a Actor) error { return s.DeleteRelease(ctx, a, f.release.ID) }),
		remove("DeleteTemplate", func(ctx context.Context, a Actor) error { return s.DeleteTemplate(ctx, a, f.template.ID) }),
		remove("DeletePage", func(ctx context.Context, a Actor) error { return s.DeletePage(ctx, a, pg, false) }),
		remove("DeleteIssue", func(ctx context.Context, a Actor) error { return s.DeleteIssue(ctx, a, i, false) }),

		manage("DeletePage permanently", func(ctx context.Context, a Actor) error { return s.DeletePage(ctx, a, pg, true) }),
		manage("DeleteIssue permanently", func(ctx context.Context, a Actor) error { return s.DeleteIssue(ctx, a, i, true) }),
		manage("UpdateProject", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateProject(ctx, a, id, ProjectInput{Visibility: ptr("private")}))
		}),
		manage("SetProjectMember", func(ctx context.Context, a Actor) error {
			return skip(s.SetProjectMember(ctx, a, id, e.owner.UserID, "lead"))
		}),
		manage("RemoveProjectMember", func(ctx context.Context, a Actor) error { return s.RemoveProjectMember(ctx, a, id, e.owner.UserID) }),
		manage("CreateStatus", func(ctx context.Context, a Actor) error {
			return skip(s.CreateStatus(ctx, a, id, StatusInput{Name: ptr("Testing"), Category: ptr("in_progress")}))
		}),
		manage("UpdateStatus", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateStatus(ctx, a, f.todo, StatusInput{Name: ptr("Ready")}))
		}),
		manage("DeleteStatus", func(ctx context.Context, a Actor) error { return s.DeleteStatus(ctx, a, f.extraStatus.ID, "") }),
		manage("CreateType", func(ctx context.Context, a Actor) error {
			return skip(s.CreateType(ctx, a, id, TypeInput{Name: ptr("Idea"), Level: ptr("standard")}))
		}),
		manage("UpdateType", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateType(ctx, a, f.taskType, TypeInput{Name: ptr("Work")}))
		}),
		manage("DeleteType", func(ctx context.Context, a Actor) error { return s.DeleteType(ctx, a, f.extraType.ID, "") }),
		manage("SetTransitions", func(ctx context.Context, a Actor) error {
			return skip(s.SetTransitions(ctx, a, id, []TransitionInput{{ToStatusID: f.todo}}))
		}),
		manage("CreateField", func(ctx context.Context, a Actor) error {
			return skip(s.CreateField(ctx, a, id, FieldInput{Name: ptr("Size"), Type: ptr("number")}))
		}),
		manage("UpdateField", func(ctx context.Context, a Actor) error {
			return skip(s.UpdateField(ctx, a, f.field.ID, FieldInput{Name: ptr("Part")}))
		}),
		manage("DeleteField", func(ctx context.Context, a Actor) error { return s.DeleteField(ctx, a, f.field.ID) }),
		manage("ProjectIncomplete", func(ctx context.Context, a Actor) error { return skip(s.ProjectIncomplete(ctx, a, id)) }),
		manage("SetProjectStandard", func(ctx context.Context, a Actor) error {
			return skip(s.SetProjectStandard(ctx, a, id, f.taskType, StandardInput{Fields: &[]string{"priority"}}))
		}),
		manage("DeleteProjectStandard", func(ctx context.Context, a Actor) error { return s.DeleteProjectStandard(ctx, a, id, f.taskType) }),
		manage("DeleteProject", func(ctx context.Context, a Actor) error { return s.DeleteProject(ctx, a, id) }),
	}
}

// ignore409 is for reports of a sprint that has not started, and for a release that
// is out already.
func ignore409(err error) error {
	if status, _, _ := StatusOf(err); status == 409 {
		return nil
	}
	return err
}

func written(d Download, err error) error {
	if err != nil {
		return err
	}
	return d.Write(io.Discard)
}

func TestAccessToProject(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		elsewhere := e.project("Atlas", "ATL")
		f := e.fixture()
		ops := e.operations(f, elsewhere)

		stranger := e.person("Otto Outsider")
		must(e.CreateWorkspace(ctx, stranger, WorkspaceInput{Name: ptr("Elsewhere")}))(e.t)
		member := e.join("Mia Member", "member")
		viewer := e.join("Vera Viewer", "viewer")
		demoted := e.join("Dora Demoted", "member")
		agentOfDemoted := e.agent(demoted, "Demoted bot")
		e.sql(`UPDATE workspace_members SET role = 'viewer' WHERE user_id = ?`, demoted.UserID)
		gone := e.join("Gus Gone", "member")
		agentOfGone := e.agent(gone, "Gone bot")
		e.sql(`DELETE FROM workspace_members WHERE user_id = ?`, gone.UserID)

		all := []string{"read", "write", "delete"}
		for _, who := range []struct {
			name  string
			actor Actor
			level level
			// inside is false for people outside of the workspace.
			inside bool
		}{
			{"nobody", Actor{}, none, false},
			{"outsider", stranger, none, false},
			{"viewer", viewer, canRead, true},
			{"member", member, canWrite, true},
			{"limited to another project", e.join("Lara Limited", "member", elsewhere.ID), none, true},
			{"limited viewer of this project", e.join("Leo Limited", "viewer", e.p.ID), canRead, true},
			{"key of the owner that reads", e.key(e.owner, "", []string{"read"}), canRead, true},
			{"key of the owner for another project", e.key(e.owner, "", all, elsewhere.ID), none, true},
			{"key of a viewer", e.key(viewer, "", all), canRead, true},
			{"agent of someone who became a viewer", agentOfDemoted, canRead, true},
			{"agent of someone who left", agentOfGone, none, false},
			{"key of the owner that writes", e.key(e.owner, "", []string{"read", "write"}), canManage, true},
		} {
			for _, op := range ops {
				want := ""
				switch {
				case who.actor.UserID == "":
					want = "unauthenticated"
				case who.level == none:
					want = "not_found"
				case who.level < op.need, op.deletes && !who.actor.allows(ScopeDelete):
					want = "forbidden"
				case op.person && who.actor.KeyID != "":
					want = "session_required"
				}
				if want == "" {
					// Reading changes nothing. The rest is tried below, once.
					if op.need == canRead {
						if err := op.run(ctx, who.actor); err != nil {
							e.t.Errorf("%s: %s failed: %v", who.name, op.name, err)
						}
					}
					continue
				}
				if got := codeOf(op.run(ctx, who.actor)); got != want {
					e.t.Errorf("%s: %s answered %q, want %q", who.name, op.name, got, want)
				}
			}
		}
		for _, op := range ops {
			if err := op.run(ctx, e.owner); err != nil {
				e.t.Errorf("owner: %s failed: %v", op.name, err)
			}
		}
	})
}

// What somebody cannot see must not show up in lists either.
func TestListsHideOtherProjects(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.fixture()
		visible := e.project("Atlas", "ATL")
		private := e.project("Vault", "VLT")
		must(e.UpdateProject(ctx, e.owner, private.ID, ProjectInput{Visibility: ptr("private")}))(e.t)
		hidden := must(e.CreateIssue(ctx, e.owner, private.ID, IssueInput{Title: ptr("Secret vault")}))(e.t)
		seen := must(e.CreateIssue(ctx, e.owner, visible.ID, IssueInput{Title: ptr("Secret but shown"), Description: ptr("After " + f.issue.Key)}))(e.t)
		must(e.LinkIssue(ctx, e.owner, f.issue.ID, "blocks", seen.ID))(e.t)
		shared := must(e.CreatePage(ctx, e.owner, e.space(""), NewPageInput{Title: "Secret of everybody"}))(e.t)
		must(e.CreateFilter(ctx, e.owner, e.ws.ID, FilterInput{Name: ptr("Wide"), Query: &map[string]string{}, IsShared: ptr(true)}))(e.t)

		member := e.join("Mia Member", "member")
		if is := must(e.Issues(ctx, member, e.ws.ID, IssueFilter{Q: "secret"}))(e.t); len(is.Items) != 2 || is.Total != 2 {
			e.t.Errorf("a member finds %d issues, want 2", len(is.Items))
		}
		e.refused(skip(e.Issue(ctx, member, hidden.ID)), "not_found")
		e.refused(skip(e.Issue(ctx, member, hidden.Key)), "not_found")

		for name, a := range map[string]Actor{
			"limited member": e.join("Lara Limited", "member", visible.ID),
			"limited key":    e.key(e.owner, "", nil, visible.ID),
		} {
			if got := must(e.Projects(ctx, a, e.ws.ID, true))(e.t); len(got) != 1 || got[0].ID != visible.ID {
				e.t.Errorf("%s sees %d projects", name, len(got))
			}
			if got := must(e.Issues(ctx, a, e.ws.ID, IssueFilter{}))(e.t); len(got.Items) != 1 || got.Items[0].ID != seen.ID || got.Items[0].Blocked {
				e.t.Errorf("%s sees issues %+v", name, got)
			}
			if d := must(e.Issue(ctx, a, seen.ID))(e.t); len(d.Links) != 0 || d.Blocked {
				e.t.Errorf("%s sees the link to a hidden issue", name)
			}
			if got := must(e.Search(ctx, a, e.ws.ID, SearchInput{Q: "secret"}))(e.t); len(got) != 1 || got[0].ID != seen.ID {
				e.t.Errorf("%s finds %+v", name, got)
			}
			if got := must(e.Activity(ctx, a, e.ws.ID, ActivityQuery{}))(e.t); slices.ContainsFunc(got, func(x Activity) bool { return x.Title != seen.Title }) {
				e.t.Errorf("%s sees activity elsewhere", name)
			}
			if got := must(e.Spaces(ctx, a, e.ws.ID))(e.t); len(got) != 1 {
				e.t.Errorf("%s sees %d wikis", name, len(got))
			}
			if got := must(e.Filters(ctx, a, e.ws.ID))(e.t); len(got) != 0 {
				e.t.Errorf("%s sees %d filters", name, len(got))
			}
			if got := must(e.Templates(ctx, a, e.ws.ID))(e.t); len(got) != 0 {
				e.t.Errorf("%s sees %d templates", name, len(got))
			}
			if got := must(e.Trash(ctx, a, e.ws.ID))(e.t); len(got.Issues) != 0 {
				e.t.Errorf("%s sees the trash of other projects", name)
			}
			e.refused(skip(e.Page(ctx, a, shared.ID)), "not_found")
			e.refused(skip(e.CreatePage(ctx, a, e.space(""), NewPageInput{Title: "No"})), "not_found")
			e.refused(skip(e.CreateProject(ctx, a, e.ws.ID, ProjectInput{Name: ptr("No")})), "forbidden")
			e.refused(skip(e.CreateLabel(ctx, a, e.ws.ID, LabelInput{Name: ptr("No")})), "forbidden")
			for _, m := range must(e.Members(ctx, a, e.ws.ID))(e.t) {
				if m.User.ID != a.UserID && (m.User.Email != nil || m.Limited || len(m.ProjectIDs) > 0) {
					e.t.Errorf("%s sees the address or the limits of someone else", name)
				}
			}
			// The ways around: a parent, a link, a transfer or a page elsewhere.
			e.refused(skip(e.LinkIssue(ctx, a, seen.ID, "relates", f.issue.ID)), "not_found")
			e.refused(skip(e.UpdateIssue(ctx, a, seen.ID, IssueInput{ParentID: &f.issue.ID})), "invalid")
			e.refused(skip(e.TransferIssue(ctx, a, seen.ID, TransferInput{ProjectID: e.p.ID})), "not_found")
			e.refused(skip(e.CreateIssue(ctx, a, visible.ID, IssueInput{Title: ptr("x"), PageID: &f.page.ID})), "not_found")
			res := must(e.BulkIssues(ctx, a, BulkInput{IDs: []string{f.issue.ID, hidden.ID}, Change: &IssueInput{Priority: ptr("high")}}))(e.t)
			if res.Changed != 0 || len(res.Failed) != 2 || res.Failed[0].Code != "not_found" {
				e.t.Errorf("%s: bulk answered %+v", name, res)
			}
		}
	})
}

// Drafts exist only for those who can write.
func TestDraftsAreHidden(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, sp := t.Context(), e.space(e.p.ID)
		draft := must(e.CreatePage(ctx, e.owner, sp, NewPageInput{Title: "Draft", Body: ptr("unfinished words"), State: ptr("draft")}))(e.t)
		file := must(e.AddFile(ctx, e.owner, "", draft.ID, "a.txt", strings.NewReader("x")))(e.t)
		viewer, member := e.join("Vera Viewer", "viewer"), e.join("Mia Member", "member")
		must(e.Page(ctx, member, draft.ID))(e.t)
		e.refused(skip(e.Page(ctx, viewer, draft.ID)), "not_found")
		_, _, err := e.OpenFile(ctx, viewer, file.ID)
		e.refused(err, "not_found")
		if got := must(e.Pages(ctx, viewer, sp, true))(e.t); len(got) != 0 {
			e.t.Error("a viewer sees a draft in the tree")
		}
		if got := must(e.Search(ctx, viewer, e.ws.ID, SearchInput{Q: "unfinished"}))(e.t); len(got) != 0 {
			e.t.Error("a viewer finds a draft")
		}
		if got := must(e.Search(ctx, member, e.ws.ID, SearchInput{Q: "unfinished"}))(e.t); len(got) != 1 {
			e.t.Error("a member does not find the draft")
		}
	})
}

func TestWorkspaceRoles(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		admin, member := e.join("Ada Admin", "admin"), e.join("Mia Member", "member")
		id := e.ws.ID
		e.refused(skip(e.UpdateWorkspace(ctx, member, id, WorkspaceInput{Name: ptr("Mine")})), "forbidden")
		_, _, err := e.Invite(ctx, member, id, InvitationInput{Email: "x@example.com", Role: "viewer"})
		e.refused(err, "forbidden")
		e.refused(skip(e.UpdateMember(ctx, member, id, member.UserID, MemberInput{Role: ptr("admin")})), "forbidden")
		e.refused(skip(e.UpdateMember(ctx, admin, id, admin.UserID, MemberInput{Role: ptr("owner")})), "forbidden")
		e.refused(skip(e.UpdateMember(ctx, admin, id, e.owner.UserID, MemberInput{Role: ptr("viewer")})), "forbidden")
		e.refused(e.RemoveMember(ctx, admin, id, e.owner.UserID), "forbidden")
		e.refused(e.DeleteWorkspace(ctx, admin, id), "forbidden")
		e.refused(skip(e.UpdateMember(ctx, e.owner, id, e.owner.UserID, MemberInput{Role: ptr("member")})), "last_owner")
		e.refused(e.RemoveMember(ctx, e.owner, id, e.owner.UserID), "last_owner")
		e.refused(skip(e.CreateStandard(ctx, member, id, WorkspaceStandardInput{TypeName: ptr("Idea")})), "forbidden")
		e.refused(skip(e.WorkspaceIncomplete(ctx, member, id)), "forbidden")

		// A key never manages, whoever it belongs to.
		key := e.key(e.owner, "", []string{"read", "write", "delete"})
		e.refused(skip(e.UpdateWorkspace(ctx, key, id, WorkspaceInput{Name: ptr("Mine")})), "session_required")
		e.refused(skip(e.Webhooks(ctx, key)), "session_required")
		_, _, err = e.CreateAPIKey(ctx, key, APIKeyInput{Name: "More"})
		e.refused(err, "session_required")
		e.refused(skip(e.Overview(ctx, member)), "forbidden")

		// Leaving takes the agents along.
		bot := e.agent(member, "Bot")
		must(e.Projects(ctx, bot, id, false))(e.t)
		e.ok(e.RemoveMember(ctx, member, id, member.UserID))
		e.refused(skip(e.Projects(ctx, bot, id, false)), "not_found")
		if n := e.count(`SELECT COUNT(*) FROM workspace_members WHERE user_id = ?`, bot.UserID); n != 0 {
			e.t.Error("the agent of a former member is still a member")
		}
	})
}

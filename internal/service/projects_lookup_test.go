package service

import (
	"testing"
)

func TestFindProjectRefusalsAndMatches(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		ws2 := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Second"), Slug: ptr("second")}))(t)
		dup1 := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Shared"), Key: ptr("SH1")}))(t)
		dup2 := must(e.CreateProject(ctx, e.owner, ws2.ID, ProjectInput{Name: ptr("Shared"), Key: ptr("SH2")}))(t)
		secret := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Secret"), Key: ptr("SEC"), Visibility: ptr("private")}))(t)
		uni := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Över"), Key: ptr("OVR")}))(t)
		namedByID := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr(dup2.ID), Key: ptr("BID")}))(t)
		member := e.join("Member", "member")
		limited := e.key(e.owner, "", []string{ScopeRead}, e.p.ID)

		// Lookup by ID, key (trimmed/lowercase), name (trimmed/mixed case), Unicode name.
		if got := must(e.FindProject(ctx, e.owner, []string{e.ws.ID}, dup1.ID))(t); got.ID != dup1.ID {
			t.Errorf("by ID: got %s, want %s", got.ID, dup1.ID)
		}
		if got := must(e.FindProject(ctx, e.owner, []string{e.ws.ID}, " sh1 "))(t); got.ID != dup1.ID {
			t.Errorf("by key: got %s, want %s", got.ID, dup1.ID)
		}
		if got := must(e.FindProject(ctx, e.owner, []string{e.ws.ID}, " över "))(t); got.ID != uni.ID {
			t.Errorf("by unicode name: got %s, want %s", got.ID, uni.ID)
		}
		// Exact ID wins over a project whose name equals that ID.
		if got := must(e.FindProject(ctx, e.owner, []string{e.ws.ID, ws2.ID}, dup2.ID))(t); got.ID != dup2.ID || got.ID == namedByID.ID {
			t.Errorf("exact ID did not win: got %s, want %s", got.ID, dup2.ID)
		}
		// Ambiguous name across workspaces preserves workspace order.
		_, err := e.FindProject(ctx, e.owner, []string{e.ws.ID, ws2.ID}, "shared")
		if want := "Several match the project \"shared\". Use an ID: " + dup1.ID + ", " + dup2.ID; err == nil || err.Error() != want {
			t.Errorf("ambiguous: got %v, want %q", err, want)
		}
		// Unreadable private project gives the same refusal as unknown and never leaks SEC.
		_, privErr := e.FindProject(ctx, member, []string{e.ws.ID}, secret.Key)
		_, missErr := e.FindProject(ctx, member, []string{e.ws.ID}, "NOPE")
		if privErr == nil || missErr == nil || privErr.Error() != "There is no project \"SEC\". Available: \""+e.p.Key+"\", \""+dup1.Key+"\", \""+uni.Key+"\", \""+namedByID.Key+"\"" {
			t.Errorf("private refusal: got %v", privErr)
		}
		// Limited key sees only its project in available list.
		_, limErr := e.FindProject(ctx, limited, []string{e.ws.ID}, dup1.Key)
		if want := "There is no project \"SH1\". Available: \"" + e.p.Key + "\""; limErr == nil || limErr.Error() != want {
			t.Errorf("limited refusal: got %v, want %q", limErr, want)
		}
		// Empty workspaces list.
		_, emptyErr := e.FindProject(ctx, e.owner, nil, "NOVA")
		if want := "There is no project \"NOVA\". Available: none"; emptyErr == nil || emptyErr.Error() != want {
			t.Errorf("empty workspaces: got %v, want %q", emptyErr, want)
		}
		// Empty ref.
		_, blankErr := e.FindProject(ctx, e.owner, []string{e.ws.ID}, "")
		if want := "Say which project"; blankErr == nil || blankErr.Error() != want {
			t.Errorf("empty ref: got %v, want %q", blankErr, want)
		}
	})
}

func TestProjectCountsStayScoped(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := e.project("Other", "OTH")
		due := day(3)
		done := e.p.status("Done")
		otherDone := other.status("Done")
		e.issue("Open", IssueInput{DueDate: &due})
		finished := e.issue("Done", IssueInput{StatusID: &done})
		must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Other open")}))(t)
		must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Other done"), StatusID: &otherDone}))(t)
		must(e.UpdateIssue(ctx, e.owner, finished.ID, IssueInput{Archived: ptr(true)}))(t)

		single := must(e.Project(ctx, e.owner, e.p.ID))(t)
		if single.IssueCount != 1 || single.DoneCount != 0 || single.FinishedRecently != 1 || deref(single.NextDueDate) != due {
			t.Errorf("single counts: %+v", single.Project)
		}
		list := must(e.Projects(ctx, e.owner, e.ws.ID, false))(t)
		if len(list) != 2 {
			t.Fatalf("got %d projects, want 2", len(list))
		}
		if list[0].ID != e.p.ID || list[0].IssueCount != 1 || list[0].DoneCount != 0 || list[0].FinishedRecently != 1 || deref(list[0].NextDueDate) != due {
			t.Errorf("list[0] counts: %+v", list[0])
		}
		if list[1].ID != other.ID || list[1].IssueCount != 2 || list[1].DoneCount != 1 || list[1].FinishedRecently != 1 {
			t.Errorf("list[1] counts: %+v", list[1])
		}
		summary := must(e.ProjectSummary(ctx, e.owner, e.p.ID))(t)
		if summary.IssueCount != 0 || summary.DoneCount != 0 || summary.FinishedRecently != 0 || len(summary.Statuses) == 0 || len(summary.Types) == 0 {
			t.Errorf("summary unexpectedly counted or dropped workflow: %+v", summary)
		}
	})
}

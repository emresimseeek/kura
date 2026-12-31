package service

import (
	"testing"
	"time"
)

// The public board counts the children of the issues it returns, also those that are on another
// page of the list, and names only public parents.
func TestPublicIssuesCountTheirChildren(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("public")}))(t)
		parent := e.issue("Parent", IssueInput{})
		child := func(title string, in IssueInput) Issue {
			in.ParentID, in.TypeID = &parent.ID, ptr(e.p.kind("Subtask"))
			return e.issue(title, in).Issue
		}
		open := child("Open", IssueInput{})
		child("Done", IssueInput{StatusID: ptr(e.p.status("Done"))})
		archived := child("Archived", IssueInput{})
		must(e.UpdateIssue(ctx, e.owner, archived.ID, IssueInput{Archived: ptr(true)}))(t)

		list := must(e.PublicIssues(ctx, "198.51.100.1", e.p.ID, 1, 0))(t)
		if len(list.Items) != 1 || list.Total != 3 || list.Items[0].ChildCount != 2 || list.Items[0].ChildDoneCount != 1 {
			t.Errorf("first page: %s", toJSON(list))
		}
		one := must(e.PublicIssue(ctx, "198.51.100.1", e.p.ID, open.ID))(t)
		if one.ParentID == nil || *one.ParentID != parent.ID || one.ChildCount != 0 {
			t.Errorf("child: %s", toJSON(one))
		}
		must(e.UpdateIssue(ctx, e.owner, parent.ID, IssueInput{Archived: ptr(true)}))(t)
		if one = must(e.PublicIssue(ctx, "198.51.100.1", e.p.ID, open.ID))(t); one.ParentID != nil {
			t.Errorf("child of an archived issue names %s", *one.ParentID)
		}
	})
}

func TestPublicBoardHasTheReadLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		e.clock = func() time.Time { return now }
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{Visibility: ptr("public")}))(t)
		is := e.issue("Work", IssueInput{})
		const visitor = "198.51.100.1"
		for range maxPublicReadsPerMinute {
			must(e.PublicProject(ctx, visitor, e.p.ID))(t)
		}
		e.refused(skip(e.PublicProject(ctx, visitor, e.p.ID)), "rate_limited")
		e.refused(skip(e.PublicIssues(ctx, visitor, e.p.ID, 0, 0)), "rate_limited")
		e.refused(skip(e.PublicIssue(ctx, visitor, e.p.ID, is.ID)), "rate_limited")
		must(e.PublicIssues(ctx, "198.51.100.2", e.p.ID, 0, 0))(t)
		now = now.Add(time.Minute)
		must(e.PublicIssue(ctx, visitor, e.p.ID, is.ID))(t)
	})
}

package service

import (
	"testing"
	"time"
)

func TestNotificationsCountMatchesItems(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		member := e.join("Mina Member", "member")
		viewer := e.join("Vic Viewer", "viewer")
		is := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Check unread")}))(t)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{AssigneeID: &member.UserID}))(t)
		must(e.AddComment(ctx, e.owner, is.ID, "", "Hello <@"+member.UserID+">", ""))(t)

		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Draft", Body: ptr("Note")}))(t)
		must(e.AddComment(ctx, e.owner, "", page.ID, "Hi <@"+viewer.UserID+">", ""))(t)

		for _, who := range []Actor{member, viewer} {
			list := must(e.Notifications(ctx, who, NotificationQuery{Unread: true, Limit: 200}))(t)
			if list.Unread != len(list.Items) {
				t.Fatalf("user %s unread=%d, items=%d", who.Name, list.Unread, len(list.Items))
			}
		}

		// A key limited to another project must not count notifications from e.p.
		other := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Key: ptr("OTH"), Name: ptr("Other")}))(t)
		_, token, err := e.CreateAPIKey(ctx, member, APIKeyInput{Name: "Limited", Scopes: []string{ScopeRead}, ProjectIDs: []string{other.ID}})
		must(token, err)(t)
		limited := must(e.KeyActor(ctx, token, "api", ""))(t)
		limList := must(e.Notifications(ctx, limited, NotificationQuery{Unread: true, Limit: 200}))(t)
		if limList.Unread != 0 || len(limList.Items) != 0 {
			t.Fatalf("limited key saw unread=%d items=%d, want 0", limList.Unread, len(limList.Items))
		}
	})
}

func TestNeedsYouCandidates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		empty := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		if empty.Total != 0 {
			t.Fatalf("empty NeedsYou = %d, want 0", empty.Total)
		}
		is := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Waiting")}))(t)
		review := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Review"), Category: ptr("in_progress"), WaitsForPerson: ptr(true)}))(t)
		must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &review.ID}))(t)

		got := must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t)
		if got.Total != 1 || len(got.Items) != 1 || got.Items[0].Issue.ID != is.ID || got.Items[0].Reason != "status" {
			t.Fatalf("NeedsYou = %+v, want issue %s with reason status", got, is.ID)
		}
	})
}

func TestReportActorsAndPersonFilter(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		member := e.join("Mina Member", "member")
		created := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("New item")}))(t)
		review := must(e.CreateStatus(ctx, e.owner, e.p.ID, StatusInput{Name: ptr("Review"), Category: ptr("in_progress"), WaitsForPerson: ptr(true)}))(t)
		moved := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Review item")}))(t)
		must(e.UpdateIssue(ctx, member, moved.ID, IssueInput{StatusID: &review.ID}))(t)
		done := must(e.CreateIssue(ctx, e.owner, e.p.ID, IssueInput{Title: ptr("Done item")}))(t)
		doneStatus := e.p.status("Done")
		must(e.UpdateIssue(ctx, member, done.ID, IssueInput{StatusID: &doneStatus}))(t)

		rep := must(e.Report(ctx, e.owner, e.ws.ID, ReportQuery{Since: e.clock().Add(-time.Hour).UnixMilli()}))(t)
		if len(rep.Projects) != 1 {
			t.Fatalf("report projects = %d, want 1", len(rep.Projects))
		}
		p := rep.Projects[0]
		if len(p.Groups.New) != 1 || p.Groups.New[0].ID != created.ID || deref(p.Groups.New[0].By) != e.owner.UserID {
			t.Fatalf("unexpected new group: %+v", p.Groups.New)
		}
		if len(p.Groups.Review) != 1 || p.Groups.Review[0].ID != moved.ID || deref(p.Groups.Review[0].By) != member.UserID {
			t.Fatalf("unexpected review group: %+v", p.Groups.Review)
		}
		if len(p.Groups.Finished) != 1 || p.Groups.Finished[0].ID != done.ID || deref(p.Groups.Finished[0].By) != member.UserID {
			t.Fatalf("unexpected finished group: %+v", p.Groups.Finished)
		}

		byMember := must(e.Report(ctx, e.owner, e.ws.ID, ReportQuery{Since: e.clock().Add(-time.Hour).UnixMilli(), PersonID: member.UserID}))(t)
		if len(byMember.Projects) != 1 || byMember.Projects[0].Counts.Finished != 1 || byMember.Projects[0].Groups.Finished[0].ID != done.ID {
			t.Fatalf("unexpected person-filtered report: %+v", byMember.Projects)
		}
	})
}

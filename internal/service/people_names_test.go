package service

import (
	"testing"
)

func TestPeopleNamesMatchesPeople(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		secret := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Secret"), Key: ptr("SEC"), Visibility: ptr("private")}))(t)
		otherWS := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Other"), Slug: ptr("other")}))(t)
		otherProj := must(e.CreateProject(ctx, e.owner, otherWS.ID, ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)

		member := e.join("Member", "member")
		guest := e.join("Guest", "viewer")
		limitedMem := e.join("Limited", "member", e.p.ID)
		privateOnly := e.join("PrivOnly", "member", secret.ID)

		stranger := e.person("Stranger")
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, otherWS.ID, stranger.UserID)
		must(e.CreateIssue(ctx, stranger, otherProj.ID, IssueInput{Title: ptr("Elsewhere")}))(t)

		limitedKey := e.key(e.owner, "", []string{ScopeRead}, e.p.ID)
		agent := e.agent(e.owner, "Bot")

		// Former members across all visibility sources.
		fAssignee := e.join("FormerAssignee", "member")
		fReporter := e.join("FormerReporter", "member")
		fIssueComment := e.join("FormerIssueComment", "member")
		fTime := e.join("FormerTime", "member")
		fField := e.join("FormerField", "member")
		fPageComment := e.join("FormerPageComment", "member")
		fPageRev := e.join("FormerPageRev", "member")
		fEvent := e.join("FormerEvent", "member")
		fPrivate := e.join("FormerPrivate", "member", secret.ID)
		fShared := e.join("FormerShared", "member")

		userField := must(e.CreateField(ctx, e.owner, e.p.ID, FieldInput{Name: ptr("Reviewer"), Type: ptr("user")}))(t)
		e.issue("Assigned", IssueInput{AssigneeID: &fAssignee.UserID, Fields: map[string]any{userField.ID: fField.UserID}})
		repIssue := must(e.CreateIssue(ctx, fReporter, e.p.ID, IssueInput{Title: ptr("Reported")}))(t)
		must(e.AddComment(ctx, fIssueComment, repIssue.ID, "", "hi", ""))(t)
		must(e.AddTime(ctx, fTime, repIssue.ID, TimeInput{Seconds: ptr(int64(60))}))(t)
		pubSpace := e.space(e.p.ID)
		pubPage := must(e.CreatePage(ctx, fPageRev, pubSpace, NewPageInput{Title: "Pub"}))(t)
		must(e.AddComment(ctx, fPageComment, "", pubPage.ID, "note", ""))(t)
		must(e.UpdateIssue(ctx, fEvent, repIssue.ID, IssueInput{Title: ptr("Reported updated")}))(t)

		must(e.CreateIssue(ctx, fPrivate, secret.ID, IssueInput{Title: ptr("Hidden")}))(t)

		var sharedSpace string
		for _, sp := range must(e.Spaces(ctx, e.owner, e.ws.ID))(t) {
			if sp.ProjectID == nil {
				sharedSpace = sp.ID
			}
		}
		must(e.CreatePage(ctx, fShared, sharedSpace, NewPageInput{Title: "Shared"}))(t)

		for _, u := range []Actor{fAssignee, fReporter, fIssueComment, fTime, fField, fPageComment, fPageRev, fEvent, fPrivate, fShared} {
			e.ok(e.RemoveMember(ctx, e.owner, e.ws.ID, u.UserID))
		}
		// Keep fAssignee assigned after removal (dropMember unassigns open issues).
		assignedIssue := must(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{Q: "Assigned"}))(t).Items[0].ID
		e.sql(`UPDATE issues SET assignee_id = ? WHERE id = ?`, fAssignee.UserID, assignedIssue)
		// Isolate each former member to its own source so every branch in personSources is exercised.
		for _, u := range []Actor{fAssignee, fReporter, fIssueComment, fTime, fField, fPageComment, fPageRev, fPrivate, fShared} {
			e.sql(`UPDATE events SET actor_id = NULL WHERE actor_id = ?`, u.UserID)
		}

		if _, err := e.PeopleNames(ctx, stranger, e.ws.ID, []string{e.owner.UserID}); err == nil {
			t.Errorf("stranger should be refused")
		}
		if empty := must(e.PeopleNames(ctx, e.owner, e.ws.ID, nil))(t); len(empty) != 0 {
			t.Errorf("empty IDs returned %v", empty)
		}

		callers := []struct {
			name  string
			actor Actor
		}{
			{"owner", e.owner},
			{"member", member},
			{"guest", guest},
			{"limited_member", limitedMem},
			{"limited_key", limitedKey},
			{"agent", agent},
		}
		persons := []struct {
			name string
			id   string
		}{
			{"owner", e.owner.UserID},
			{"member", member.UserID},
			{"guest", guest.UserID},
			{"limited_member", limitedMem.UserID},
			{"private_only", privateOnly.UserID},
			{"agent", agent.UserID},
			{"stranger", stranger.UserID},
			{"former_assignee", fAssignee.UserID},
			{"former_reporter", fReporter.UserID},
			{"former_issue_comment", fIssueComment.UserID},
			{"former_time", fTime.UserID},
			{"former_field", fField.UserID},
			{"former_page_comment", fPageComment.UserID},
			{"former_page_rev", fPageRev.UserID},
			{"former_event", fEvent.UserID},
			{"former_private", fPrivate.UserID},
			{"former_shared", fShared.UserID},
		}
		allIDs := make([]string, len(persons))
		for i, p := range persons {
			allIDs[i] = p.id
		}

		for _, caller := range callers {
			full := must(e.People(ctx, caller.actor, e.ws.ID))(t)
			want := make(map[string]string, len(full))
			for _, p := range full {
				want[p.ID] = p.Name
			}
			batch := must(e.PeopleNames(ctx, caller.actor, e.ws.ID, allIDs))(t)
			for _, p := range persons {
				single := must(e.PeopleNames(ctx, caller.actor, e.ws.ID, []string{p.id}))(t)
				if batch[p.id] != want[p.id] || single[p.id] != want[p.id] {
					t.Errorf("caller %s person %s: want %q, batch %q, single %q", caller.name, p.name, want[p.id], batch[p.id], single[p.id])
				}
			}
		}
	})
}

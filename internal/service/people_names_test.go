package service

import (
	"testing"

	"github.com/emresimseeek/kura/internal/store"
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
				want[p.ID] = p.DisplayName()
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

func TestAgentOwnerNames(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		admin := e.owner
		admin.IsAdmin = true
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, admin.UserID)
		nora := e.join("Nora Reed", "admin")
		ada := e.join("Ada Stone", "member")
		botNora := e.runnerAgent(nora, "Claude Code")
		botAda := e.agent(ada, "Claude Code")

		// Program name below an agent inherits its agent's owner.
		subID := store.NewID()
		e.sql(`INSERT INTO users (id, kind, owner_id, program_of, name, created_at, updated_at) VALUES (?, 'agent', ?, ?, 'Codex', 1, 1)`, subID, nora.UserID, botNora.UserID)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', 1)`, e.ws.ID, subID)

		// Missing owner name leaves an agent name bare.
		if got := PersonName("agent", "Orphan Bot", nil); got != "Orphan Bot" {
			t.Errorf("PersonName without owner = %q, want %q", got, "Orphan Bot")
		}

		checkNames := func(noraName, adaName string) {
			t.Helper()
			names := must(e.PeopleNames(ctx, e.owner, e.ws.ID, []string{nora.UserID, botNora.UserID, botAda.UserID, subID}))(t)
			cases := []struct {
				id, want string
			}{
				{nora.UserID, noraName},
				{botNora.UserID, "Claude Code · " + noraName},
				{botAda.UserID, "Claude Code · " + adaName},
				{subID, "Codex · " + noraName},
			}
			for _, tc := range cases {
				if names[tc.id] != tc.want {
					t.Errorf("PeopleNames[%s] = %q, want %q", tc.id, names[tc.id], tc.want)
				}
			}

			people := must(e.People(ctx, e.owner, e.ws.ID))(t)
			byID := make(map[string]Person, len(people))
			for _, p := range people {
				byID[p.ID] = p
			}
			if byID[nora.UserID].OwnerName != nil {
				t.Errorf("human owner_name = %v, want nil", *byID[nora.UserID].OwnerName)
			}
			if got := deref(byID[botNora.UserID].OwnerName); got != noraName {
				t.Errorf("botNora owner_name = %q, want %q", got, noraName)
			}
			if got := deref(byID[botAda.UserID].OwnerName); got != adaName {
				t.Errorf("botAda owner_name = %q, want %q", got, adaName)
			}
			if got := deref(byID[subID].OwnerName); got != noraName {
				t.Errorf("sub owner_name = %q, want %q", got, noraName)
			}

			members := must(e.Members(ctx, e.owner, e.ws.ID))(t)
			mByID := make(map[string]MemberUser, len(members))
			for _, m := range members {
				mByID[m.User.ID] = m.User
			}
			if got := deref(mByID[botNora.UserID].OwnerName); got != noraName {
				t.Errorf("member botNora owner_name = %q, want %q", got, noraName)
			}
			if got := deref(mByID[subID].OwnerName); got != noraName {
				t.Errorf("member sub owner_name = %q, want %q", got, noraName)
			}
			if mByID[nora.UserID].OwnerName != nil {
				t.Errorf("member human owner_name = %v, want nil", *mByID[nora.UserID].OwnerName)
			}

			admins := must(e.AdminUsers(ctx, admin, ""))(t)
			for _, u := range admins {
				if u.ID == botNora.UserID && deref(u.OwnerName) != noraName {
					t.Errorf("AdminUsers botNora owner_name = %q, want %q", deref(u.OwnerName), noraName)
				}
				if u.ID == nora.UserID && u.OwnerName != nil {
					t.Errorf("AdminUsers human owner_name = %v, want nil", *u.OwnerName)
				}
			}

			// Notification actor carries owner_name.
			is := must(e.CreateIssue(ctx, nora, e.p.ID, IssueInput{Title: ptr("Ping")}))(t)
			must(e.AddComment(ctx, botAda, is.ID, "", "Hello from "+noraName, ""))(t)
			notifs := must(e.Notifications(ctx, nora, NotificationQuery{Limit: 10}))(t)
			found := false
			for _, n := range notifs.Items {
				if n.Actor != nil && n.Actor.ID == botAda.UserID {
					found = true
					if got := deref(n.Actor.OwnerName); got != adaName {
						t.Errorf("notification actor owner_name = %q, want %q", got, adaName)
					}
				}
			}
			if !found {
				t.Errorf("missing notification from botAda")
			}

			// UpdateAgent returns owner_name on User.
			updated := must(e.UpdateAgent(ctx, nora, botNora.UserID, AgentInput{Name: ptr("Claude Code")}))(t)
			if got := deref(updated.OwnerName); got != noraName {
				t.Errorf("UpdateAgent owner_name = %q, want %q", got, noraName)
			}
		}

		checkNames("Nora Reed", "Ada Stone")

		// Rename owner and confirm every read reflects the new owner name immediately.
		e.ok(skip(e.AdminUpdateUser(ctx, admin, nora.UserID, AdminUserInput{Name: ptr("Nora Renamed")})))
		checkNames("Nora Renamed", "Ada Stone")

		// TeamNode and ProjectTalk format agent_name with owner.
		node := must(e.CreateTeamNode(ctx, nora, e.p.ID, TeamNodeInput{Role: "Lead", AgentID: botNora.UserID}))(t)
		if node.AgentName != "Claude Code · Nora Renamed" {
			t.Errorf("TeamNode agent_name = %q", node.AgentName)
		}
		talkID := store.NewID()
		e.sql(`INSERT INTO project_talks (id, project_id, agent_id, created_at, updated_at) VALUES (?, ?, ?, 1, 1)`, talkID, e.p.ID, botNora.UserID)
		talk := must(e.ProjectTalk(ctx, nora, e.p.ID, botNora.UserID))(t)
		if talk.AgentName != "Claude Code · Nora Renamed" {
			t.Errorf("ProjectTalk agent_name = %q", talk.AgentName)
		}
	})
}

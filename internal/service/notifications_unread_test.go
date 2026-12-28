package service

import (
	"maps"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestNotificationsUnreadByWorkspace(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T10:00:00Z")
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		admin := e.owner
		admin.IsAdmin = true

		mia := e.join("Mia Member", "member")
		otherWS := must(e.CreateWorkspace(ctx, admin, WorkspaceInput{Name: ptr("North")}))(t)
		otherProj := must(e.CreateProject(ctx, admin, otherWS.ID, ProjectInput{Name: ptr("North App"), Key: ptr("NTH")}))(t)
		// Add Mia directly as member of North.
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', ?)`, otherWS.ID, mia.UserID, store.Now())

		// Issue notifications: 1 in e.ws (e.p) and 2 in otherWS (otherProj) for both admin and Mia.
		i1 := e.issue("In first workspace", IssueInput{})
		must(e.AddComment(ctx, mia, i1.ID, "", "Ping <@"+admin.UserID+">", ""))(t)
		must(e.AddComment(ctx, admin, i1.ID, "", "Ping <@"+mia.UserID+">", ""))(t)

		i2 := must(e.CreateIssue(ctx, admin, otherProj.ID, IssueInput{Title: ptr("North one")}))(t)
		i3 := must(e.CreateIssue(ctx, admin, otherProj.ID, IssueInput{Title: ptr("North two")}))(t)
		must(e.AddComment(ctx, mia, i2.ID, "", "Ping <@"+admin.UserID+">", ""))(t)
		must(e.AddComment(ctx, mia, i3.ID, "", "Ping <@"+admin.UserID+">", ""))(t)
		must(e.AddComment(ctx, admin, i2.ID, "", "Ping <@"+mia.UserID+">", ""))(t)

		// Private project in e.ws that Mia cannot see.
		secret := must(e.CreateProject(ctx, admin, e.ws.ID, ProjectInput{Name: ptr("Secret"), Key: ptr("SEC"), Visibility: ptr("private")}))(t)
		secIssue := must(e.CreateIssue(ctx, admin, secret.ID, IssueInput{Title: ptr("Hidden")}))(t)
		// Add a direct notification and reminder for Mia on the private project she cannot read.
		ev := issueEvent(secret.Project, secIssue.ID, "comment.created")
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			stored, err := insertEvent(ctx, q, admin, ev)
			if err != nil {
				return err
			}
			return q.Insert(ctx, "notifications", "id, user_id, event_id, created_at", store.NewID(), mia.UserID, stored.ID, store.Now())
		}))
		e.sql(`INSERT INTO reminders (id, user_id, issue_id, note, remind_at, told_at, created_at) VALUES (?, ?, ?, 'hidden', ?, ?, ?)`,
			store.NewID(), mia.UserID, secIssue.ID, store.Now()-1000, store.Now()-500, store.Now()-2000)

		// One reminder in e.ws for Mia, and one reminder in otherWS for admin.
		miaRem := e.remind(mia, i1.ID, "2027-03-02", "First reminder")
		adminRem := e.remind(admin, i2.ID, "2027-03-02", "North reminder")
		e.ok(e.TellReminders(ctx, time.UnixMilli(max(miaRem.RemindAt, adminRem.RemindAt)).Add(time.Minute)))

		// System notices: one install notice and one runner notice for admin; one install and one runner notice for Mia.
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			if err := e.addNotice(ctx, q, admin.UserID, noticeBackupFailed, map[string]any{"place": "disk", "name": "/backups", "problem": "failed"}); err != nil {
				return err
			}
			if err := e.addNotice(ctx, q, admin.UserID, noticeRunnerDiskLow, map[string]any{"runner": "box"}); err != nil {
				return err
			}
			if err := e.addNotice(ctx, q, mia.UserID, noticeBackupFailed, map[string]any{"place": "disk", "name": "/backups", "problem": "failed"}); err != nil {
				return err
			}
			return e.addNotice(ctx, q, mia.UserID, noticeRunnerDiskLow, map[string]any{"runner": "mia-box"})
		}))

		check := func(name string, got NotificationList, wantUnread, wantSys int, wantByWS map[string]int) {
			t.Helper()
			if got.Unread != wantUnread || got.UnreadSystem != wantSys || !maps.Equal(got.UnreadByWorkspace, wantByWS) {
				t.Errorf("%s: unread=%d system=%d byWS=%v, want unread=%d system=%d byWS=%v",
					name, got.Unread, got.UnreadSystem, got.UnreadByWorkspace, wantUnread, wantSys, wantByWS)
			}
		}

		// Admin sees both workspaces (1 in e.ws, 2+1 reminder in otherWS) and both system notices.
		adminAll := must(e.Notifications(ctx, admin, NotificationQuery{}))(t)
		check("admin all", adminAll, 6, 2, map[string]int{e.ws.ID: 1, otherWS.ID: 3})

		// Filtering by workspace_id without include_system preserves existing behavior: excludes system notices.
		adminWSOnly := must(e.Notifications(ctx, admin, NotificationQuery{WorkspaceID: e.ws.ID}))(t)
		check("admin ws only", adminWSOnly, 1, 2, map[string]int{e.ws.ID: 1, otherWS.ID: 3})
		for _, item := range adminWSOnly.Items {
			if item.Details != nil {
				t.Errorf("admin ws only unexpectedly listed system notice %+v", item)
			}
		}

		// With include_system=true, system notices are counted and listed in whichever workspace is open.
		adminWSWithSys := must(e.Notifications(ctx, admin, NotificationQuery{WorkspaceID: e.ws.ID, IncludeSystem: true}))(t)
		check("admin ws with system", adminWSWithSys, 3, 2, map[string]int{e.ws.ID: 1, otherWS.ID: 3})
		if len(adminWSWithSys.Items) != 3 {
			t.Errorf("admin ws with system items = %d, want 3", len(adminWSWithSys.Items))
		}
		adminOtherWithSys := must(e.Notifications(ctx, admin, NotificationQuery{WorkspaceID: otherWS.ID, IncludeSystem: true}))(t)
		check("admin other with system", adminOtherWithSys, 5, 2, map[string]int{e.ws.ID: 1, otherWS.ID: 3})
		if len(adminOtherWithSys.Items) != 5 {
			t.Errorf("admin other with system items = %d, want 5", len(adminOtherWithSys.Items))
		}

		// Non-admin Mia sees only runner.* system notice (1), no private project notification or reminder.
		miaAll := must(e.Notifications(ctx, mia, NotificationQuery{}))(t)
		check("mia all", miaAll, 4, 1, map[string]int{e.ws.ID: 2, otherWS.ID: 1})

		// Unscoped API key of admin gets no system notices and no private reminders.
		adminKey := e.key(admin, "", nil)
		check("admin key", must(e.Notifications(ctx, adminKey, NotificationQuery{}))(t), 3, 0, map[string]int{e.ws.ID: 1, otherWS.ID: 2})

		// Limited API key scoped to e.p gets only e.p notifications.
		limitedKey := e.key(admin, "", []string{ScopeRead}, e.p.ID)
		check("limited key", must(e.Notifications(ctx, limitedKey, NotificationQuery{}))(t), 1, 0, map[string]int{e.ws.ID: 1})
		check("limited key other ws", must(e.Notifications(ctx, limitedKey, NotificationQuery{WorkspaceID: otherWS.ID, IncludeSystem: true}))(t), 0, 0, map[string]int{e.ws.ID: 1})

		// Leaving otherWS drops all counts from it (notifications and reminders).
		e.sql(`DELETE FROM workspace_members WHERE workspace_id = ? AND user_id = ?`, otherWS.ID, mia.UserID)
		check("mia after leaving north", must(e.Notifications(ctx, mia, NotificationQuery{}))(t), 3, 1, map[string]int{e.ws.ID: 2})
	})
}

func TestNotificationsUnreadReleaseTag(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T10:00:00Z")
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		admin := e.owner
		admin.IsAdmin = true

		mia := e.join("Mia Member", "member")
		otherWS := must(e.CreateWorkspace(ctx, admin, WorkspaceInput{Name: ptr("North")}))(t)
		otherProj := must(e.CreateProject(ctx, admin, otherWS.ID, ProjectInput{Name: ptr("North App"), Key: ptr("NTH")}))(t)
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, 'member', ?)`, otherWS.ID, mia.UserID, store.Now())
		secret := must(e.CreateProject(ctx, admin, e.ws.ID, ProjectInput{Name: ptr("Secret"), Key: ptr("SEC"), Visibility: ptr("private")}))(t)

		addReleaseTag := func(p Project, userID, kind string) string {
			t.Helper()
			val := "v1.0.0"
			ev := releaseTagEvent(p, store.NewID(), kind).changed("tag", &val, nil)
			var notifID string
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				stored, err := insertEvent(ctx, q, admin, ev)
				if err != nil {
					return err
				}
				notifID = store.NewID()
				return q.Insert(ctx, "notifications", "id, user_id, event_id, created_at", notifID, userID, stored.ID, store.Now())
			}))
			return notifID
		}
		check := func(name string, got NotificationList, wantUnread, wantItems int, wantByWS map[string]int) {
			t.Helper()
			if got.Unread != wantUnread || len(got.Items) != wantItems || !maps.Equal(got.UnreadByWorkspace, wantByWS) {
				var kinds []string
				for _, it := range got.Items {
					kinds = append(kinds, it.Event.Kind)
				}
				t.Errorf("%s: unread=%d items=%d (%v) byWS=%v, want unread=%d items=%d byWS=%v",
					name, got.Unread, len(got.Items), kinds, got.UnreadByWorkspace, wantUnread, wantItems, wantByWS)
			}
		}

		// Only an unread release.tag_refused notice.
		firstID := addReleaseTag(e.p.Project, mia.UserID, "release.tag_refused")
		check("only release.tag_refused", must(e.Notifications(ctx, mia, NotificationQuery{}))(t), 1, 1, map[string]int{e.ws.ID: 1})

		// An unread release.tag_refused notice in a private project Mia cannot read is neither listed nor counted.
		addReleaseTag(secret.Project, mia.UserID, "release.tag_refused")
		check("with inaccessible private release notice", must(e.Notifications(ctx, mia, NotificationQuery{}))(t), 1, 1, map[string]int{e.ws.ID: 1})

		// After reading the visible notice, unread drops to 0.
		e.ok(e.MarkNotifications(ctx, mia, []string{firstID}, false, true))
		check("after reading unread filter", must(e.Notifications(ctx, mia, NotificationQuery{Unread: true}))(t), 0, 0, map[string]int{})
		afterRead := must(e.Notifications(ctx, mia, NotificationQuery{}))(t)
		check("after reading all", afterRead, 0, 1, map[string]int{})
		if len(afterRead.Items) == 1 && afterRead.Items[0].ReadAt == nil {
			t.Errorf("after reading: expected ReadAt to be set on %s", firstID)
		}

		// All six release.tag_* kinds across two workspaces alongside a regular issue notification.
		for _, kind := range []string{
			"release.tag_announced",
			"release.tag_stopped",
			"release.tag_cancelled",
			"release.tag_workflow_blocked",
		} {
			addReleaseTag(e.p.Project, mia.UserID, kind)
		}
		for _, kind := range []string{
			"release.tag_run_failed",
			"release.tag_refused",
		} {
			addReleaseTag(otherProj.Project, mia.UserID, kind)
		}
		i1 := e.issue("Beside release notices", IssueInput{})
		must(e.AddComment(ctx, admin, i1.ID, "", "Ping [@Mia](/u/"+mia.UserID+")", ""))(t)

		check("mixed unread", must(e.Notifications(ctx, mia, NotificationQuery{Unread: true}))(t), 7, 7, map[string]int{e.ws.ID: 5, otherWS.ID: 2})
		check("filtered to first workspace", must(e.Notifications(ctx, mia, NotificationQuery{Unread: true, WorkspaceID: e.ws.ID}))(t), 5, 5, map[string]int{e.ws.ID: 5, otherWS.ID: 2})
		check("filtered to north workspace", must(e.Notifications(ctx, mia, NotificationQuery{Unread: true, WorkspaceID: otherWS.ID}))(t), 2, 2, map[string]int{e.ws.ID: 5, otherWS.ID: 2})

		// A limited API key scoped to e.p counts only e.p notices.
		limitedKey := e.key(mia, "", []string{ScopeRead}, e.p.ID)
		check("limited key", must(e.Notifications(ctx, limitedKey, NotificationQuery{Unread: true}))(t), 5, 5, map[string]int{e.ws.ID: 5})
	})
}

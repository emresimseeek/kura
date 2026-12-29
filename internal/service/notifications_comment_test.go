package service

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

func TestNotificationCommentExcerptsAndState(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T10:00:00Z")
		alice := e.join("Alice", "member")
		bob := e.join("Bob", "member")
		aliceProg := e.agent(alice, "AliceProg")
		bobProg := e.agent(bob, "BobProg")
		bobKey := e.key(bob, bobProg.UserID, nil)

		is := e.issue("Inbox comment state", IssueInput{AssigneeID: &bob.UserID})

		// Long comment with multi-byte UTF-8 characters (Turkish letters) is trimmed to 200 runes + "…".
		longBody := "  " + strings.Repeat("ğüşöçıİ", 40) + " tail  "
		cmLong := must(e.AddComment(ctx, alice, is.ID, "", longBody, ""))(t)

		// Mention in a comment vs mention in an issue description.
		cmMention := must(e.AddComment(ctx, alice, is.ID, "", "Look here [@Bob](/u/"+bob.UserID+") please", ""))(t)
		descIssue := e.issue("Desc mention", IssueInput{Description: ptr("Hi [@Bob](/u/" + bob.UserID + ")")})

		// Direct agent message to BobProg.
		msgRes := must(e.MessageAgent(ctx, aliceProg, MessageAgentInput{To: bobProg.UserID, Task: is.ID, Text: "Please check this branch"}))(t)

		bobInbox := must(e.Notifications(ctx, bob, NotificationQuery{Limit: 20}))(t)
		findByEvent := func(list NotificationList, kind, commentID string) *Notification {
			for i := range list.Items {
				it := &list.Items[i]
				if it.Event.Kind == kind && (commentID == "" || deref(it.CommentID) == commentID) {
					return it
				}
			}
			return nil
		}

		longNotice := findByEvent(bobInbox, "comment.created", cmLong.ID)
		if longNotice == nil || longNotice.CommentDeleted || longNotice.CommentEditedAt != nil {
			t.Fatalf("unexpected long comment notice: %+v", longNotice)
		}
		gotExcerpt := deref(longNotice.CommentBody)
		if !utf8.ValidString(gotExcerpt) || utf8.RuneCountInString(gotExcerpt) != maxNotificationCommentRunes || !strings.HasSuffix(gotExcerpt, "…") {
			t.Fatalf("excerpt = %q (runes=%d valid=%v), want 200 runes ending with …", gotExcerpt, utf8.RuneCountInString(gotExcerpt), utf8.ValidString(gotExcerpt))
		}

		mentionNotice := findByEvent(bobInbox, "mentioned", cmMention.ID)
		if mentionNotice == nil || !strings.Contains(deref(mentionNotice.CommentBody), "Look here") {
			t.Fatalf("unexpected mention notice: %+v", mentionNotice)
		}
		descMentionFound := false
		for _, it := range bobInbox.Items {
			if it.Event.Kind == "mentioned" && deref(it.Event.IssueID) == descIssue.ID {
				descMentionFound = true
				if it.CommentID != nil || it.CommentBody != nil || it.CommentDeleted {
					t.Fatalf("description mention unexpectedly carried comment data: %+v", it)
				}
			}
		}
		if !descMentionFound {
			t.Fatalf("missing description mention notification")
		}

		msgInbox := must(e.Notifications(ctx, bobKey, NotificationQuery{Kind: []string{"agent.messaged"}}))(t)
		if len(msgInbox.Items) != 1 || deref(msgInbox.Items[0].CommentID) != msgRes.Comment.ID || deref(msgInbox.Items[0].CommentBody) != "Please check this branch" {
			t.Fatalf("unexpected agent.messaged inbox: %+v", msgInbox.Items)
		}

		// Legacy rows with NULL notifications.comment_id still resolve comment.created from events.new_value and mentioned from topic.
		e.sql(`UPDATE notifications SET comment_id = NULL WHERE event_id IN (SELECT id FROM events WHERE kind IN ('comment.created', 'mentioned'))`)
		legacyInbox := must(e.Notifications(ctx, bob, NotificationQuery{Limit: 20}))(t)
		if n := findByEvent(legacyInbox, "comment.created", cmLong.ID); n == nil || deref(n.CommentBody) != gotExcerpt {
			t.Fatalf("legacy comment.created did not resolve: %+v", n)
		}
		if n := findByEvent(legacyInbox, "mentioned", cmMention.ID); n == nil || !strings.Contains(deref(n.CommentBody), "Look here") {
			t.Fatalf("legacy mentioned did not resolve from topic: %+v", n)
		}

		// Editing a comment updates CommentBody and sets CommentEditedAt.
		e.at("2027-03-01T10:05:00Z")
		must(e.UpdateComment(ctx, alice, cmMention.ID, CommentInput{Body: ptr("Updated text [@Bob](/u/" + bob.UserID + ")")}))(t)
		afterEdit := must(e.Notifications(ctx, bob, NotificationQuery{Limit: 20}))(t)
		edited := findByEvent(afterEdit, "mentioned", cmMention.ID)
		if edited == nil || edited.CommentDeleted || !strings.Contains(deref(edited.CommentBody), "Updated text") || edited.CommentEditedAt == nil {
			t.Fatalf("edited mention notice unexpected: %+v", edited)
		}

		// Deleting a comment with no replies (hard delete) marks comment_deleted=true with no body.
		e.ok(e.DeleteComment(ctx, alice, cmMention.ID))
		afterHardDel := must(e.Notifications(ctx, bob, NotificationQuery{Limit: 20}))(t)
		hardDel := findByEvent(afterHardDel, "mentioned", cmMention.ID)
		if hardDel == nil || !hardDel.CommentDeleted || hardDel.CommentBody != nil || hardDel.CommentEditedAt != nil {
			t.Fatalf("hard-deleted comment notice unexpected: %+v", hardDel)
		}

		// Deleting a comment with a reply (soft delete: author_id=NULL, body='') also marks comment_deleted=true.
		must(e.AddComment(ctx, bob, is.ID, "", "reply", cmLong.ID))(t)
		e.ok(e.DeleteComment(ctx, alice, cmLong.ID))
		afterSoftDel := must(e.Notifications(ctx, bob, NotificationQuery{Limit: 20}))(t)
		softDel := findByEvent(afterSoftDel, "comment.created", cmLong.ID)
		if softDel == nil || !softDel.CommentDeleted || softDel.CommentBody != nil || softDel.CommentEditedAt != nil {
			t.Fatalf("soft-deleted comment notice unexpected: %+v", softDel)
		}

		// Access is checked at read time: moving the issue to a private project hides both entry and message text.
		secret := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Private"), Key: ptr("PRV"), Visibility: ptr("private")}))(t)
		must(e.TransferIssue(ctx, e.owner, is.ID, TransferInput{ProjectID: secret.ID}))(t)
		afterMove := must(e.Notifications(ctx, bobKey, NotificationQuery{Kind: []string{"agent.messaged"}}))(t)
		if len(afterMove.Items) != 0 {
			t.Fatalf("bobKey still saw moved private issue message: %+v", afterMove.Items)
		}
		if bobAfter := must(e.Notifications(ctx, bob, NotificationQuery{ProjectID: secret.ID}))(t); len(bobAfter.Items) != 0 || bobAfter.Unread != 0 {
			t.Fatalf("bob saw private project notifications: %+v", bobAfter)
		}
		// Bob can no longer see any comment text from the moved issue even without project filter.
		for _, it := range must(e.Notifications(ctx, bob, NotificationQuery{Limit: 20}))(t).Items {
			if deref(it.Event.IssueID) == is.ID {
				t.Fatalf("bob leaked notification from moved private issue: %+v", it)
			}
		}
	})
}

func TestNotificationProjectFilterAndUnread(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T10:00:00Z")
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		admin := e.owner
		admin.IsAdmin = true
		mia := e.join("Mia", "member")
		projB := must(e.CreateProject(ctx, admin, e.ws.ID, ProjectInput{Name: ptr("Project B"), Key: ptr("PRB")}))(t)
		secret := must(e.CreateProject(ctx, admin, e.ws.ID, ProjectInput{Name: ptr("Secret"), Key: ptr("SEC"), Visibility: ptr("private")}))(t)

		iA := e.issue("In A", IssueInput{})
		iB := must(e.CreateIssue(ctx, admin, projB.ID, IssueInput{Title: ptr("In B")}))(t)
		iS := must(e.CreateIssue(ctx, admin, secret.ID, IssueInput{Title: ptr("In Secret")}))(t)
		must(e.AddComment(ctx, admin, iA.ID, "", "Ping [@Mia](/u/"+mia.UserID+") in A", ""))(t)
		must(e.AddComment(ctx, admin, iB.ID, "", "Ping [@Mia](/u/"+mia.UserID+") in B", ""))(t)
		must(e.AddComment(ctx, admin, iS.ID, "", "Secret text", ""))(t)

		// Add a reminder in A and a system notice for Mia.
		remA := e.remind(mia, iA.ID, "2027-03-02", "Check A")
		e.ok(e.TellReminders(ctx, time.UnixMilli(remA.RemindAt).Add(time.Minute)))
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.addNotice(ctx, q, mia.UserID, noticeRunnerDiskLow, map[string]any{"runner": "box"})
		}))

		// Without project_id: A (mention + reminder) + B (mention) + system notice = 4 unread.
		all := must(e.Notifications(ctx, mia, NotificationQuery{}))(t)
		if all.Unread != 4 || all.UnreadSystem != 1 || all.UnreadByWorkspace[e.ws.ID] != 3 {
			t.Fatalf("all = unread:%d sys:%d byWS:%v, want 4/1/3", all.Unread, all.UnreadSystem, all.UnreadByWorkspace)
		}

		// With project_id=e.p.ID (even with include_system=true): excludes B and system notice; unread=2 (mention + reminder).
		onlyA := must(e.Notifications(ctx, mia, NotificationQuery{ProjectID: e.p.ID, IncludeSystem: true}))(t)
		if onlyA.Unread != 2 || len(onlyA.Items) != 2 || onlyA.UnreadSystem != 1 || onlyA.UnreadByWorkspace[e.ws.ID] != 3 {
			t.Fatalf("onlyA = unread:%d items:%d sys:%d byWS:%v, want 2/2/1/3", onlyA.Unread, len(onlyA.Items), onlyA.UnreadSystem, onlyA.UnreadByWorkspace)
		}
		for _, it := range onlyA.Items {
			if it.Details != nil || deref(it.Event.IssueID) != iA.ID {
				t.Fatalf("onlyA leaked unexpected item: %+v", it)
			}
		}

		// With project_id=projB.ID: only B's mention (unread=1).
		onlyB := must(e.Notifications(ctx, mia, NotificationQuery{ProjectID: projB.ID}))(t)
		if onlyB.Unread != 1 || len(onlyB.Items) != 1 || deref(onlyB.Items[0].Event.IssueID) != iB.ID {
			t.Fatalf("onlyB = %+v", onlyB)
		}

		// Private or unknown project_id returns empty and 0 unread.
		for _, pid := range []string{secret.ID, "missing-project"} {
			got := must(e.Notifications(ctx, mia, NotificationQuery{ProjectID: pid}))(t)
			if got.Unread != 0 || len(got.Items) != 0 {
				t.Fatalf("project_id=%q got %+v, want empty", pid, got)
			}
		}

		// Limited API key scoped only to e.p gets empty/0 when asking for projB.
		limited := e.key(mia, "", []string{ScopeRead}, e.p.ID)
		if got := must(e.Notifications(ctx, limited, NotificationQuery{ProjectID: projB.ID}))(t); got.Unread != 0 || len(got.Items) != 0 {
			t.Fatalf("limited key saw projB: %+v", got)
		}
	})
}

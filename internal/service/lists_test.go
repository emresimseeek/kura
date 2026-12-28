package service

import (
	"fmt"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func TestListPaginationEdges(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		const word = "zephyrmarker"
		issue := e.issue(word+" first", IssueInput{})
		second := e.issue(word+" second", IssueInput{})
		third := e.issue(word+" third", IssueInput{})
		page := must(e.CreatePage(ctx, e.owner, e.p.SpaceID, NewPageInput{Title: "Page"}))(t)

		// SearchPage: limit and limit+1 without and with exact key match.
		exact := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word}, 3, 0))(t)
		if len(exact.Items) != 3 || exact.HasMore || exact.Total != 3 {
			t.Fatalf("search 3 of 3: len=%d more=%v total=%d", len(exact.Items), exact.HasMore, exact.Total)
		}
		cut := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word}, 2, 0))(t)
		if len(cut.Items) != 2 || !cut.HasMore || cut.Total != 3 {
			t.Fatalf("search 2 of 3: len=%d more=%v total=%d", len(cut.Items), cut.HasMore, cut.Total)
		}
		tail := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word}, 2, 2))(t)
		if len(tail.Items) != 1 || tail.HasMore || tail.Total != 3 {
			t.Fatalf("search tail offset 2: len=%d more=%v total=%d", len(tail.Items), tail.HasMore, tail.Total)
		}

		// With exact key match as slot 0.
		keyIssue := e.issue(issue.Key+" echo", IssueInput{})
		must(e.AddComment(ctx, e.owner, second.ID, "", "mentions "+issue.Key, ""))(t)
		_ = keyIssue
		_ = third
		keyFull := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: issue.Key}, 3, 0))(t)
		if len(keyFull.Items) != 3 || keyFull.HasMore || keyFull.Total != 3 || keyFull.Items[0].ID != issue.ID {
			t.Fatalf("key search 3 of 3: len=%d more=%v total=%d first=%v", len(keyFull.Items), keyFull.HasMore, keyFull.Total, keyFull.Items)
		}
		keyCut := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: issue.Key}, 2, 0))(t)
		if len(keyCut.Items) != 2 || !keyCut.HasMore || keyCut.Total != 3 || keyCut.Items[0].ID != issue.ID {
			t.Fatalf("key search 2 of 3: len=%d more=%v total=%d", len(keyCut.Items), keyCut.HasMore, keyCut.Total)
		}
		keyNext := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: issue.Key}, 2, 2))(t)
		if len(keyNext.Items) != 1 || keyNext.HasMore || keyNext.Total != 3 {
			t.Fatalf("key search tail offset 2: len=%d more=%v total=%d", len(keyNext.Items), keyNext.HasMore, keyNext.Total)
		}

		// CommentsPage on issue and page at limit and limit+1.
		for i := range 3 {
			must(e.AddComment(ctx, e.owner, issue.ID, "", fmt.Sprintf("c%d", i), ""))(t)
			must(e.AddComment(ctx, e.owner, "", page.ID, fmt.Sprintf("p%d", i), ""))(t)
		}
		for _, target := range []struct {
			name, issueID, pageID string
		}{{"issue", issue.ID, ""}, {"page", "", page.ID}} {
			full := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 3, 0, CommentFilter{}))(t)
			if len(full.Items) != 3 || full.Total != 3 {
				t.Fatalf("%s comments 3/3: len=%d total=%d", target.name, len(full.Items), full.Total)
			}
			part := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 2, 0, CommentFilter{}))(t)
			if len(part.Items) != 2 || part.Total != 3 {
				t.Fatalf("%s comments 2/3: len=%d total=%d", target.name, len(part.Items), part.Total)
			}
			rest := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 2, 2, CommentFilter{}))(t)
			if len(rest.Items) != 1 || rest.Total != 3 {
				t.Fatalf("%s comments tail: len=%d total=%d", target.name, len(rest.Items), rest.Total)
			}
		}

		// HistoryPage on issue and page at exact limit and limit+1.
		histAll, more, err := e.HistoryPage(ctx, e.owner, issue.ID, "", "", 200)
		e.ok(err)
		if more || len(histAll) < 2 {
			t.Fatalf("history all: len=%d more=%v", len(histAll), more)
		}
		exactHist, more, err := e.HistoryPage(ctx, e.owner, issue.ID, "", "", len(histAll))
		e.ok(err)
		if len(exactHist) != len(histAll) || more {
			t.Fatalf("history exact edge: len=%d more=%v", len(exactHist), more)
		}
		cutHist, more, err := e.HistoryPage(ctx, e.owner, issue.ID, "", "", len(histAll)-1)
		e.ok(err)
		if len(cutHist) != len(histAll)-1 || !more {
			t.Fatalf("history cut edge: len=%d more=%v", len(cutHist), more)
		}

		// ActivityPage on project and workspace at exact limit and limit+1.
		actAll, more, err := e.ActivityPage(ctx, e.owner, e.ws.ID, ActivityQuery{ProjectID: e.p.ID, Limit: 200})
		e.ok(err)
		if more || len(actAll) < 2 {
			t.Fatalf("activity all: len=%d more=%v", len(actAll), more)
		}
		exactAct, more, err := e.ActivityPage(ctx, e.owner, e.ws.ID, ActivityQuery{ProjectID: e.p.ID, Limit: len(actAll)})
		e.ok(err)
		if len(exactAct) != len(actAll) || more {
			t.Fatalf("activity exact edge: len=%d more=%v", len(exactAct), more)
		}
		cutAct, more, err := e.ActivityPage(ctx, e.owner, e.ws.ID, ActivityQuery{ProjectID: e.p.ID, Limit: len(actAll) - 1})
		e.ok(err)
		if len(cutAct) != len(actAll)-1 || !more {
			t.Fatalf("activity cut edge: len=%d more=%v", len(cutAct), more)
		}

		// Notifications at exact limit and limit+1 (including system notices boundary).
		admin := e.owner
		admin.IsAdmin = true
		peer := e.join("Peer One", "member")
		for i := range 2 {
			must(e.AddComment(ctx, peer, issue.ID, "", fmt.Sprintf("ping %d", i), ""))(t)
		}
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.addNotice(ctx, q, admin.UserID, noticeBackupFailed, map[string]any{"name": "nightly"})
		}))
		// With kind filter (2 notifications, no notices).
		nExact := must(e.Notifications(ctx, admin, NotificationQuery{Kind: []string{"commented"}, Limit: 2}))(t)
		if len(nExact.Items) != 2 || nExact.More {
			t.Fatalf("notifications kind 2/2: len=%d more=%v", len(nExact.Items), nExact.More)
		}
		nCut := must(e.Notifications(ctx, admin, NotificationQuery{Kind: []string{"commented"}, Limit: 1}))(t)
		if len(nCut.Items) != 1 || !nCut.More {
			t.Fatalf("notifications kind 1/2: len=%d more=%v", len(nCut.Items), nCut.More)
		}
		// Without kind filter (2 notifications + 1 notice = 3 items).
		allExact := must(e.Notifications(ctx, admin, NotificationQuery{Limit: 3}))(t)
		if len(allExact.Items) != 3 || allExact.More {
			t.Fatalf("notifications all 3/3: len=%d more=%v", len(allExact.Items), allExact.More)
		}
		allCut := must(e.Notifications(ctx, admin, NotificationQuery{Limit: 2}))(t)
		if len(allCut.Items) != 2 || !allCut.More {
			t.Fatalf("notifications all 2/3: len=%d more=%v", len(allCut.Items), allCut.More)
		}
	})
}

func TestAgentMarksNotificationsRead(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		other := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Other"), Key: ptr("OTH")}))(t)
		botA := must(e.CreateAgent(ctx, e.owner, e.ws.ID, "Bot A"))(t).User
		botB := must(e.CreateAgent(ctx, e.owner, e.ws.ID, "Bot B"))(t).User

		tokenA, _ := e.newKey(botA.ID, ScopeRead, ScopeWrite)
		readOnlyToken, _ := e.newKey(botA.ID, ScopeRead)
		_, limitedToken, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{UserID: botA.ID, Name: "Limited", Scopes: []string{ScopeRead, ScopeWrite}, ProjectIDs: []string{e.p.ID}})
		e.ok(err)
		_, ownerWriteToken, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "OwnerWrite", Scopes: []string{ScopeRead, ScopeWrite}})
		e.ok(err)
		_, ownerReadToken, err := e.CreateAPIKey(ctx, e.owner, APIKeyInput{Name: "OwnerRead", Scopes: []string{ScopeRead}})
		e.ok(err)

		actorA := e.as(tokenA, "claude-code")
		actorACodex := e.as(tokenA, "codex-mcp-client")
		actorARead := must(e.KeyActor(ctx, readOnlyToken, "mcp", ""))(t)
		actorALimited := must(e.KeyActor(ctx, limitedToken, "mcp", ""))(t)
		actorALimited.UserID = actorA.UserID
		actorALimited.Kind = actorA.Kind
		actorOwnerWrite := must(e.KeyActor(ctx, ownerWriteToken, "mcp", ""))(t)
		actorOwnerRead := must(e.KeyActor(ctx, ownerReadToken, "mcp", ""))(t)

		// Create notifications for botA (claude-code), botA's codex name, botA hidden project, botB, and owner.
		e.issue("A1", IssueInput{AssigneeID: &actorA.UserID})
		e.issue("A2", IssueInput{AssigneeID: &actorA.UserID})
		e.issue("ACodex", IssueInput{AssigneeID: &actorACodex.UserID})
		e.issue("B1", IssueInput{AssigneeID: &botB.ID})
		must(e.CreateIssue(ctx, e.owner, other.ID, IssueInput{Title: ptr("Hidden"), AssigneeID: &actorA.UserID}))(t)
		peer := e.join("Peer One", "member")
		must(e.CreateIssue(ctx, peer, e.p.ID, IssueInput{Title: ptr("ForOwner"), AssigneeID: &e.owner.UserID}))(t)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			return e.addNotice(ctx, q, e.owner.UserID, noticeBackupFailed, map[string]any{"name": "nightly"})
		}))

		aNews := must(e.Notifications(ctx, actorA, NotificationQuery{Unread: true}))(t)
		codexNews := must(e.Notifications(ctx, actorACodex, NotificationQuery{Unread: true}))(t)
		bNews := must(e.Notifications(ctx, Actor{UserID: botB.ID, Kind: "agent", Via: "web"}, NotificationQuery{Unread: true}))(t)
		ownerNews := must(e.Notifications(ctx, e.owner, NotificationQuery{Unread: true}))(t)
		var hiddenID string
		for _, n := range aNews.Items {
			if n.Title == "Hidden" {
				hiddenID = n.ID
			}
		}
		if hiddenID == "" || len(codexNews.Items) != 1 || len(bNews.Items) != 1 || len(ownerNews.Items) < 1 {
			t.Fatalf("unexpected fixture counts: a=%d codex=%d b=%d owner=%d", len(aNews.Items), len(codexNews.Items), len(bNews.Items), len(ownerNews.Items))
		}

		// Refusals for wrong scopes and callers.
		e.refused(e.MarkNotifications(ctx, actorARead, nil, true, true), "forbidden")
		e.refused(e.MarkNotifications(ctx, actorOwnerRead, nil, true, true), "forbidden")
		e.refused(e.MarkNotifications(ctx, actorOwnerWrite, nil, true, true), "session_required")
		e.refused(e.DeleteNotifications(ctx, actorA, nil, false, true), "session_required")
		paused := actorA
		paused.paused = true
		e.refused(e.MarkNotifications(ctx, paused, nil, true, true), "stopped")

		// Limited key cannot mark hidden project's notification read (by id or all).
		e.ok(e.MarkNotifications(ctx, actorALimited, []string{hiddenID}, false, true))
		e.ok(e.MarkNotifications(ctx, actorALimited, nil, true, true))
		stillUnread := must(e.Notifications(ctx, actorA, NotificationQuery{Unread: true}))(t)
		if stillUnread.Unread != 1 || stillUnread.Items[0].ID != hiddenID {
			t.Fatalf("limited key marked hidden notification read: %+v", stillUnread)
		}

		// Passing foreign IDs (codex sibling name, botB, owner) leaves all of them unread.
		e.ok(e.MarkNotifications(ctx, actorA, []string{codexNews.Items[0].ID, bNews.Items[0].ID, ownerNews.Items[0].ID}, false, true))
		e.ok(e.MarkNotifications(ctx, actorA, nil, true, true))
		if n := must(e.Notifications(ctx, actorACodex, NotificationQuery{Unread: true}))(t).Unread; n != 1 {
			t.Fatalf("codex sibling unread=%d, want 1", n)
		}
		if n := must(e.Notifications(ctx, Actor{UserID: botB.ID, Kind: "agent", Via: "web"}, NotificationQuery{Unread: true}))(t).Unread; n != 1 {
			t.Fatalf("botB unread=%d, want 1", n)
		}
		if n := must(e.Notifications(ctx, e.owner, NotificationQuery{Unread: true}))(t).Unread; n != ownerNews.Unread {
			t.Fatalf("owner unread=%d, want %d", n, ownerNews.Unread)
		}
		if n := must(e.Notifications(ctx, actorA, NotificationQuery{Unread: true}))(t).Unread; n != 0 {
			t.Fatalf("botA unread=%d, want 0", n)
		}
	})
}

func TestCommentsOrderAndSince(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		issue := e.issue("Threaded", IssueInput{})
		page := must(e.CreatePage(ctx, e.owner, e.p.SpaceID, NewPageInput{Title: "Threaded Page"}))(t)

		for _, target := range []struct {
			name, issueID, pageID string
		}{{"issue", issue.ID, ""}, {"page", "", page.ID}} {
			ids := make([]string, 5)
			for i := range 5 {
				cm := must(e.AddComment(ctx, e.owner, target.issueID, target.pageID, fmt.Sprintf("m%d", i), ""))(t)
				ids[i] = cm.ID
			}
			// Give comments 0 and 1 time 1000, comments 2 and 3 time 2000 (tie), comment 4 time 3000.
			times := []int64{1000, 1000, 2000, 2000, 3000}
			for i, id := range ids {
				e.sql(`UPDATE comments SET created_at = ? WHERE id = ?`, times[i], id)
			}

			asc := must(e.CommentsFiltered(ctx, e.owner, target.issueID, target.pageID, CommentFilter{Order: "asc"}))(t)
			desc := must(e.CommentsFiltered(ctx, e.owner, target.issueID, target.pageID, CommentFilter{Order: "desc"}))(t)
			if len(asc) != 5 || len(desc) != 5 {
				t.Fatalf("%s len asc=%d desc=%d", target.name, len(asc), len(desc))
			}
			// desc must be the exact reverse of asc, including tied created_at rows.
			for i := range 5 {
				if asc[i].ID != desc[4-i].ID {
					t.Fatalf("%s desc[%d]=%s != asc[%d]=%s", target.name, i, desc[i].ID, 4-i, asc[4-i].ID)
				}
			}

			// Walk both orders page by page with limit 2; each comment appears exactly once.
			for _, order := range []string{"asc", "desc"} {
				want := asc
				if order == "desc" {
					want = desc
				}
				var seen []string
				for offset := 0; ; {
					pg := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 2, offset, CommentFilter{Order: order}))(t)
					if pg.Total != 5 {
						t.Fatalf("%s %s offset=%d total=%d, want 5", target.name, order, offset, pg.Total)
					}
					for _, cm := range pg.Items {
						seen = append(seen, cm.ID)
					}
					offset += len(pg.Items)
					if offset >= pg.Total || len(pg.Items) == 0 {
						break
					}
				}
				if len(seen) != 5 {
					t.Fatalf("%s %s saw %d comments, want 5", target.name, order, len(seen))
				}
				for i := range 5 {
					if seen[i] != want[i].ID {
						t.Fatalf("%s %s seen[%d]=%s != want=%s", target.name, order, i, seen[i], want[i].ID)
					}
				}
			}

			// since filters inclusively and total counts only matching comments (even past end).
			s1 := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 2, 0, CommentFilter{Order: "desc", Since: 2000}))(t)
			if s1.Total != 3 || len(s1.Items) != 2 || s1.Items[0].ID != desc[0].ID || s1.Items[1].ID != desc[1].ID {
				t.Fatalf("%s since page 0: total=%d len=%d", target.name, s1.Total, len(s1.Items))
			}
			s2 := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 2, 2, CommentFilter{Order: "desc", Since: 2000}))(t)
			if s2.Total != 3 || len(s2.Items) != 1 || s2.Items[0].ID != desc[2].ID {
				t.Fatalf("%s since page 2: total=%d len=%d", target.name, s2.Total, len(s2.Items))
			}
			sPast := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 2, 5, CommentFilter{Order: "desc", Since: 2000}))(t)
			if sPast.Total != 3 || len(sPast.Items) != 0 {
				t.Fatalf("%s since past end: total=%d len=%d", target.name, sPast.Total, len(sPast.Items))
			}

			// Invalid order is refused naming asc and desc.
			_, err := e.CommentsFiltered(ctx, e.owner, target.issueID, target.pageID, CommentFilter{Order: "sideways"})
			e.refused(err, "invalid")
			if err == nil || err.Error() != "order must be asc or desc" {
				t.Fatalf("%s invalid order err = %v", target.name, err)
			}
			_, err = e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 10, 0, CommentFilter{Order: "sideways"})
			e.refused(err, "invalid")
		}
	})
}

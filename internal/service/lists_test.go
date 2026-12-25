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
		if len(exact.Items) != 3 || exact.HasMore {
			t.Fatalf("search 3 of 3: len=%d more=%v", len(exact.Items), exact.HasMore)
		}
		cut := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word}, 2, 0))(t)
		if len(cut.Items) != 2 || !cut.HasMore {
			t.Fatalf("search 2 of 3: len=%d more=%v", len(cut.Items), cut.HasMore)
		}
		tail := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word}, 2, 2))(t)
		if len(tail.Items) != 1 || tail.HasMore {
			t.Fatalf("search tail offset 2: len=%d more=%v", len(tail.Items), tail.HasMore)
		}

		// With exact key match as slot 0.
		keyIssue := e.issue(issue.Key+" echo", IssueInput{})
		must(e.AddComment(ctx, e.owner, second.ID, "", "mentions "+issue.Key, ""))(t)
		_ = keyIssue
		_ = third
		keyFull := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: issue.Key}, 3, 0))(t)
		if len(keyFull.Items) != 3 || keyFull.HasMore || keyFull.Items[0].ID != issue.ID {
			t.Fatalf("key search 3 of 3: len=%d more=%v first=%v", len(keyFull.Items), keyFull.HasMore, keyFull.Items)
		}
		keyCut := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: issue.Key}, 2, 0))(t)
		if len(keyCut.Items) != 2 || !keyCut.HasMore || keyCut.Items[0].ID != issue.ID {
			t.Fatalf("key search 2 of 3: len=%d more=%v", len(keyCut.Items), keyCut.HasMore)
		}
		keyNext := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: issue.Key}, 2, 2))(t)
		if len(keyNext.Items) != 1 || keyNext.HasMore {
			t.Fatalf("key search tail offset 2: len=%d more=%v", len(keyNext.Items), keyNext.HasMore)
		}

		// CommentsPage on issue and page at limit and limit+1.
		for i := range 3 {
			must(e.AddComment(ctx, e.owner, issue.ID, "", fmt.Sprintf("c%d", i), ""))(t)
			must(e.AddComment(ctx, e.owner, "", page.ID, fmt.Sprintf("p%d", i), ""))(t)
		}
		for _, target := range []struct {
			name, issueID, pageID string
		}{{"issue", issue.ID, ""}, {"page", "", page.ID}} {
			full := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 3, 0))(t)
			if len(full.Items) != 3 || full.Total != 3 {
				t.Fatalf("%s comments 3/3: len=%d total=%d", target.name, len(full.Items), full.Total)
			}
			part := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 2, 0))(t)
			if len(part.Items) != 2 || part.Total != 3 {
				t.Fatalf("%s comments 2/3: len=%d total=%d", target.name, len(part.Items), part.Total)
			}
			rest := must(e.CommentsPage(ctx, e.owner, target.issueID, target.pageID, 2, 2))(t)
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

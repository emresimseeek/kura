package service

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func bulkInsertSearchIssues(t *testing.T, e *env, projectID, typeID, statusID string, idPrefix string, count int, startNum int64, startTime int64, titleFn, bodyFn func(i int) string, resolved bool) {
	t.Helper()
	ctx := t.Context()
	const batch = 400
	e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
		for from := 0; from < count; from += batch {
			to := min(from+batch, count)
			var ib, sb strings.Builder
			ib.WriteString(`INSERT INTO issues (id, project_id, number, type_id, status_id, title, description, priority, rank, revision, resolved_at, created_at, updated_at) VALUES `)
			sb.WriteString(`INSERT INTO search_documents (kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at) VALUES `)
			iArgs := make([]any, 0, (to-from)*13)
			sArgs := make([]any, 0, (to-from)*9)
			for i := from; i < to; i++ {
				if i > from {
					ib.WriteByte(',')
					sb.WriteByte(',')
				}
				id := fmt.Sprintf("%s-%05d", idPrefix, i)
				title := titleFn(i)
				body := bodyFn(i)
				ts := startTime + int64(i)
				var resolvedAt any
				if resolved {
					resolvedAt = ts
				}
				ib.WriteString(`(?,?,?,?,?,?,?,?,?,?,?,?,?)`)
				iArgs = append(iArgs, id, projectID, startNum+int64(i), typeID, statusID, title, body, "none", fmt.Sprintf("z%05d", i), 1, resolvedAt, ts, ts)
				sb.WriteString(`(?,?,?,?,?,?,?,?,?)`)
				sArgs = append(sArgs, "issue", id, e.ws.ID, projectID, id, nil, store.Normalize(title), store.Normalize(body), ts)
			}
			if err := q.Exec(ctx, ib.String(), iArgs...); err != nil {
				return err
			}
			if err := q.Exec(ctx, sb.String(), sArgs...); err != nil {
				return err
			}
		}
		return nil
	}))
}

func TestSearchFoldsCommentsAndDeduplicates(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		const word = "orchardmark"
		space := e.space(e.p.ID)

		// Issue matching in title, description, and two comments -> single issue hit, issue wins over comments.
		titled := e.issue("Top "+word, IssueInput{Description: ptr("Issue body mentions " + word + ".")})
		must(e.AddComment(ctx, e.owner, titled.ID, "", "Old comment "+word, ""))(t)
		must(e.AddComment(ctx, e.owner, titled.ID, "", "New comment "+word, ""))(t)

		// Issue matching in description (older) and comment (newer), not title -> single issue hit with comment passage.
		descAndComment := e.issue("Plain topic", IssueInput{Description: ptr("Description mentions " + word + ".")})
		e.sql(`UPDATE issues SET updated_at = 100 WHERE id = ?`, descAndComment.ID)
		e.sql(`UPDATE search_documents SET sort_at = 100 WHERE kind = 'issue' AND id = ?`, descAndComment.ID)
		cNew := must(e.AddComment(ctx, e.owner, descAndComment.ID, "", "Comment wins "+word+".", ""))(t)
		e.sql(`UPDATE comments SET created_at = 500 WHERE id = ?`, cNew.ID)
		e.sql(`UPDATE search_documents SET sort_at = 500 WHERE kind = 'comment' AND id = ?`, cNew.ID)

		// Issue matching only in two comments -> single issue hit with newer comment passage.
		commentOnly := e.issue("Silent issue", IssueInput{})
		cOld := must(e.AddComment(ctx, e.owner, commentOnly.ID, "", "First "+word+" note.", ""))(t)
		cLatest := must(e.AddComment(ctx, e.owner, commentOnly.ID, "", "Latest "+word+" note.", ""))(t)
		e.sql(`UPDATE comments SET created_at = 200 WHERE id = ?`, cOld.ID)
		e.sql(`UPDATE search_documents SET sort_at = 200 WHERE kind = 'comment' AND id = ?`, cOld.ID)
		e.sql(`UPDATE comments SET created_at = 600 WHERE id = ?`, cLatest.ID)
		e.sql(`UPDATE search_documents SET sort_at = 600 WHERE kind = 'comment' AND id = ?`, cLatest.ID)

		// Page matching only in two comments -> single page hit with newer comment passage and page state.
		commentPage := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Quiet page", Body: ptr("Nothing.")}))(t)
		pcOld := must(e.AddComment(ctx, e.owner, "", commentPage.ID, "Older page "+word+".", ""))(t)
		pcNew := must(e.AddComment(ctx, e.owner, "", commentPage.ID, "Newer page "+word+".", ""))(t)
		e.sql(`UPDATE comments SET created_at = 300 WHERE id = ?`, pcOld.ID)
		e.sql(`UPDATE search_documents SET sort_at = 300 WHERE kind = 'comment' AND id = ?`, pcOld.ID)
		e.sql(`UPDATE comments SET created_at = 700 WHERE id = ?`, pcNew.ID)
		e.sql(`UPDATE search_documents SET sort_at = 700 WHERE kind = 'comment' AND id = ?`, pcNew.ID)

		// Full search returns each issue and page once.
		all := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word}, 50, 0))(t)
		if len(all.Items) != 4 || all.Total != 4 || all.TotalMore || all.HasMore {
			t.Fatalf("folded search: len=%d total=%d more=%v totalMore=%v items=%+v", len(all.Items), all.Total, all.HasMore, all.TotalMore, all.Items)
		}
		byID := map[string]SearchHit{}
		for _, h := range all.Items {
			if _, dup := byID[h.Kind+":"+h.ID]; dup {
				t.Fatalf("duplicate hit %s:%s", h.Kind, h.ID)
			}
			byID[h.Kind+":"+h.ID] = h
		}
		if h := byID["issue:"+titled.ID]; h.ID != titled.ID || h.MatchKind != "issue" || !strings.Contains(shown(h.Passage), "Issue body mentions") || shown(h.TitleParts) != "Top ["+word+"]" {
			t.Errorf("titled issue hit = %+v", h)
		}
		if h := byID["issue:"+descAndComment.ID]; h.Kind != "issue" || deref(h.IssueID) != descAndComment.ID || !strings.Contains(shown(h.Passage), "Comment wins") {
			t.Errorf("descAndComment hit = %+v", h)
		}
		if h := byID["issue:"+commentOnly.ID]; h.Kind != "issue" || h.Key != commentOnly.Key || !strings.Contains(shown(h.Passage), "Latest") {
			t.Errorf("commentOnly hit = %+v", h)
		}
		if h := byID["page:"+commentPage.ID]; h.Kind != "page" || h.State != "published" || !strings.Contains(shown(h.Passage), "Newer page") {
			t.Errorf("commentPage hit = %+v", h)
		}

		// kind=issue and kind=page include items matched via their comments.
		onlyIssues := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word, Kind: "issue"}, 50, 0))(t)
		if len(onlyIssues.Items) != 3 || onlyIssues.Total != 3 {
			t.Fatalf("kind=issue: len=%d total=%d items=%+v", len(onlyIssues.Items), onlyIssues.Total, onlyIssues.Items)
		}
		onlyPages := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word, Kind: "page"}, 50, 0))(t)
		if len(onlyPages.Items) != 1 || onlyPages.Total != 1 || onlyPages.Items[0].ID != commentPage.ID {
			t.Fatalf("kind=page: %+v", onlyPages)
		}

		// kind=comment keeps comments, at most one per issue or page (newest wins).
		onlyComments := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word, Kind: "comment"}, 50, 0))(t)
		if len(onlyComments.Items) != 4 || onlyComments.Total != 4 {
			t.Fatalf("kind=comment: len=%d total=%d items=%+v", len(onlyComments.Items), onlyComments.Total, onlyComments.Items)
		}
		targets := map[string]bool{}
		for _, h := range onlyComments.Items {
			if h.Kind != "comment" || h.TitleParts != nil {
				t.Errorf("bad comment hit: %+v", h)
			}
			tgt := deref(h.IssueID) + "|" + deref(h.PageID)
			if targets[tgt] {
				t.Fatalf("more than one comment returned for target %s", tgt)
			}
			targets[tgt] = true
			if deref(h.IssueID) == commentOnly.ID && h.ID != cLatest.ID {
				t.Errorf("expected latest comment %s for commentOnly, got %s", cLatest.ID, h.ID)
			}
			if deref(h.PageID) == commentPage.ID && h.ID != pcNew.ID {
				t.Errorf("expected newest comment %s for commentPage, got %s", pcNew.ID, h.ID)
			}
		}

		// Paging across folded results never skips or repeats an item.
		var paged []SearchHit
		for offset := 0; ; offset += 2 {
			pg := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: word}, 2, offset))(t)
			if pg.Total != 4 {
				t.Fatalf("offset %d: total=%d want 4", offset, pg.Total)
			}
			paged = append(paged, pg.Items...)
			if !pg.HasMore {
				break
			}
		}
		if len(paged) != len(all.Items) {
			t.Fatalf("paged len=%d want %d", len(paged), len(all.Items))
		}
		for i := range all.Items {
			if paged[i].Kind != all.Items[i].Kind || paged[i].ID != all.Items[i].ID {
				t.Fatalf("slot %d mismatch: got %s:%s want %s:%s", i, paged[i].Kind, paged[i].ID, all.Items[i].Kind, all.Items[i].ID)
			}
		}
	})
}

func TestSearchOrderTitleOpenNewerReplaced(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		space := e.space(e.p.ID)
		done := e.p.status("Done")
		todo := e.p.status("Todo")

		setTime := func(table, kind, id string, ts int64) {
			e.sql("UPDATE "+table+" SET updated_at = ? WHERE id = ?", ts, id)
			e.sql("UPDATE search_documents SET sort_at = ? WHERE kind = ? AND id = ?", ts, kind, id)
		}
		makeIssue := func(title, desc, status string, ts int64) IssueDetail {
			is := e.issue(title, IssueInput{Description: ptr(desc), StatusID: ptr(status)})
			setTime("issues", "issue", is.ID, ts)
			return is
		}

		// Single-word ordering: title before text, open before finished, newer before older, replaced pages last.
		const word = "solstice"
		openTitleOld := makeIssue("Old "+word, "", todo, 100)
		openTitleNew := makeIssue("New "+word, "", todo, 200)
		doneTitleNewest := makeIssue("Done "+word, "", done, 900)
		openBodyOld := makeIssue("Alpha", "mentions "+word, todo, 300)
		openBodyNew := makeIssue("Beta", "mentions "+word, todo, 400)
		doneBodyNewest := makeIssue("Gamma", "mentions "+word, done, 950)
		current := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Current guide"}))(t)
		replacedTitle := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Replaced " + word}))(t)
		must(e.UpdatePage(ctx, e.owner, replacedTitle.ID, PageInput{ReplacedBy: &current.ID}))(t)
		setTime("pages", "page", replacedTitle.ID, 1000)
		replacedByComment := must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: "Replaced quiet"}))(t)
		must(e.UpdatePage(ctx, e.owner, replacedByComment.ID, PageInput{ReplacedBy: &current.ID}))(t)
		rpc := must(e.AddComment(ctx, e.owner, "", replacedByComment.ID, "note with "+word, ""))(t)
		e.sql(`UPDATE comments SET created_at = 1100 WHERE id = ?`, rpc.ID)
		e.sql(`UPDATE search_documents SET sort_at = 1100 WHERE kind = 'comment' AND id = ?`, rpc.ID)

		hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: word}))(t)
		gotIDs := make([]string, len(hits))
		for i, h := range hits {
			gotIDs[i] = h.ID
		}
		want := []string{
			openTitleNew.ID,
			openTitleOld.ID,
			doneTitleNewest.ID,
			openBodyNew.ID,
			openBodyOld.ID,
			doneBodyNewest.ID,
			replacedTitle.ID,
			replacedByComment.ID,
		}
		if !slices.Equal(gotIDs, want) {
			t.Fatalf("order for %q:\ngot  %v\nwant %v", word, gotIDs, want)
		}

		// Multi-word ordering: all query words in title before partial title match before text-only.
		doneBoth := makeIssue("Amber quill", "", done, 100)
		openOne := makeIssue("Amber note", "mentions quill", todo, 200)
		openBody := makeIssue("Other note", "mentions amber quill", todo, 900)
		multi := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "amber quill"}))(t)
		multiIDs := make([]string, len(multi))
		for i, h := range multi {
			multiIDs[i] = h.ID
		}
		wantMulti := []string{doneBoth.ID, openOne.ID, openBody.ID}
		if !slices.Equal(multiIDs, wantMulti) {
			t.Fatalf("multi-word order:\ngot  %v\nwant %v", multiIDs, wantMulti)
		}
	})
}

func TestSearchManyMatchesWalkTitlesAndTotalCap(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		secret := e.project("Secret", "SEC")
		limited := e.join("Lina Limited", "member", e.p.ID)
		taskType := e.p.kind("Task")
		todo := e.p.status("Todo")
		done := e.p.status("Done")
		secretType := secret.kind("Task")
		secretTodo := secret.status("Todo")

		// Part 1: exact 1000 vs 1001 boundary (Way 1), with comments on existing issues not inflating total.
		bulkInsertSearchIssues(t, e, e.p.ID, taskType, todo, "cap", 1000, 1000, 1000,
			func(i int) string { return fmt.Sprintf("Item %d", i) },
			func(int) string { return "capword" }, false)
		// Add 50 matching comments on the first 50 cap issues (1050 docs, still 1000 distinct issues).
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			for i := range 50 {
				cid := fmt.Sprintf("capcm-%03d", i)
				iid := fmt.Sprintf("cap-%05d", i)
				if err := q.Insert(ctx, "comments", "id, issue_id, author_id, body, created_at", cid, iid, e.owner.UserID, "capword extra", 2000+int64(i)); err != nil {
					return err
				}
				if err := q.Insert(ctx, "search_documents", "kind, id, workspace_id, project_id, issue_id, page_id, title, body, sort_at",
					"comment", cid, e.ws.ID, e.p.ID, iid, nil, "", "capword extra", 2000+int64(i)); err != nil {
					return err
				}
			}
			return nil
		}))
		// Add 1 unreadable private issue and 1 unreadable draft matching capword.
		must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{Title: ptr("Private capword")}))(t)
		must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Draft capword", State: ptr("draft")}))(t)
		viewer := e.join("Vera Viewer", "viewer", e.p.ID)

		capLimited := must(e.SearchPage(ctx, viewer, e.ws.ID, SearchInput{Q: "capword"}, 10, 0))(t)
		if capLimited.Total != 1000 || capLimited.TotalMore || capLimited.TotalText() != "1000" || !capLimited.HasMore {
			t.Fatalf("1000 boundary (viewer): total=%d more=%v totalMore=%v text=%q", capLimited.Total, capLimited.HasMore, capLimited.TotalMore, capLimited.TotalText())
		}
		capOwner := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "capword"}, 10, 0))(t)
		if capOwner.Total != 1000 || !capOwner.TotalMore || capOwner.TotalText() != "1000+" || !capOwner.HasMore {
			t.Fatalf("1001+ boundary (owner): total=%d more=%v totalMore=%v text=%q", capOwner.Total, capOwner.HasMore, capOwner.TotalMore, capOwner.TotalText())
		}
		// In Way 1, paging past 1000 still yields the remaining items.
		pastThousand := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "capword"}, 10, 1000))(t)
		if len(pastThousand.Items) != 2 || pastThousand.HasMore || !pastThousand.TotalMore {
			t.Fatalf("Way 1 offset=1000: len=%d hasMore=%v totalMore=%v", len(pastThousand.Items), pastThousand.HasMore, pastThousand.TotalMore)
		}

		// Part 2: >5,000 matches (Way 2). Old issue with title match must not be lost.
		oldTitled := e.issue("Beaconz legacy guide", IssueInput{StatusID: ptr(todo)})
		e.sql(`UPDATE issues SET updated_at = 1 WHERE id = ?`, oldTitled.ID)
		e.sql(`UPDATE search_documents SET sort_at = 1 WHERE kind = 'issue' AND id = ?`, oldTitled.ID)
		oldMultiTitled := e.issue("Sparkz handbook", IssueInput{Description: ptr("covers driftz"), StatusID: ptr(todo)})
		e.sql(`UPDATE issues SET updated_at = 1 WHERE id = ?`, oldMultiTitled.ID)
		e.sql(`UPDATE search_documents SET sort_at = 1 WHERE kind = 'issue' AND id = ?`, oldMultiTitled.ID)

		bulkInsertSearchIssues(t, e, e.p.ID, taskType, todo, "walk", 5010, 10000, 1000,
			func(i int) string { return "Routine " + strconv.Itoa(i) },
			func(int) string { return "beaconz sparkz driftz" }, false)

		first := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "beaconz"}, 200, 0))(t)
		if len(first.Items) != 200 || first.Items[0].ID != oldTitled.ID || first.Total != 1000 || !first.TotalMore || !first.HasMore {
			t.Fatalf("Way 2 page 1: len=%d first=%s (want %s) total=%d totalMore=%v hasMore=%v",
				len(first.Items), first.Items[0].ID, oldTitled.ID, first.Total, first.TotalMore, first.HasMore)
		}
		second := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "beaconz"}, 200, 200))(t)
		if len(second.Items) != 1 || second.HasMore || second.Total != 1000 || !second.TotalMore {
			t.Fatalf("Way 2 page 2 (end of candidates): len=%d hasMore=%v total=%d totalMore=%v",
				len(second.Items), second.HasMore, second.Total, second.TotalMore)
		}
		seen := map[string]bool{}
		for _, h := range append(slices.Clone(first.Items), second.Items...) {
			if seen[h.ID] {
				t.Fatalf("duplicate hit %s across Way 2 pages", h.ID)
			}
			seen[h.ID] = true
		}
		beyond := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "beaconz"}, 50, 500))(t)
		if len(beyond.Items) != 0 || beyond.HasMore || beyond.Total != 1000 || !beyond.TotalMore {
			t.Fatalf("Way 2 past end: len=%d hasMore=%v total=%d totalMore=%v", len(beyond.Items), beyond.HasMore, beyond.Total, beyond.TotalMore)
		}

		// Two-word query in Way 2 still finds old issue whose title holds one of the words.
		multi := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "sparkz driftz"}, 10, 0))(t)
		if len(multi.Items) == 0 || multi.Items[0].ID != oldMultiTitled.ID || !multi.TotalMore {
			t.Fatalf("Way 2 multi-word: first=%+v totalMore=%v", multi.Items, multi.TotalMore)
		}

		// Part 3: Rights are checked inside the walk before stopping at 200, and total counts only readable items.
		narrowOpen := e.issue("Old open", IssueInput{Description: ptr("narrowz"), StatusID: ptr(todo)})
		e.sql(`UPDATE issues SET updated_at = 1 WHERE id = ?`, narrowOpen.ID)
		e.sql(`UPDATE search_documents SET sort_at = 1 WHERE kind = 'issue' AND id = ?`, narrowOpen.ID)
		narrowDone := e.issue("Newer done", IssueInput{Description: ptr("narrowz"), StatusID: ptr(done)})
		e.sql(`UPDATE issues SET updated_at = 2 WHERE id = ?`, narrowDone.ID)
		e.sql(`UPDATE search_documents SET sort_at = 2 WHERE kind = 'issue' AND id = ?`, narrowDone.ID)
		bulkInsertSearchIssues(t, e, secret.ID, secretType, secretTodo, "sec", 5010, 20000, 1000,
			func(i int) string { return "Narrowz hidden " + strconv.Itoa(i) },
			func(int) string { return "narrowz" }, false)

		narrow := must(e.SearchPage(ctx, limited, e.ws.ID, SearchInput{Q: "narrowz"}, 50, 0))(t)
		if len(narrow.Items) != 2 || narrow.Items[0].ID != narrowOpen.ID || narrow.Items[1].ID != narrowDone.ID ||
			narrow.Total != 2 || narrow.TotalMore || narrow.HasMore {
			t.Fatalf("limited Way 2 walk: len=%d items=%+v total=%d totalMore=%v hasMore=%v",
				len(narrow.Items), narrow.Items, narrow.Total, narrow.TotalMore, narrow.HasMore)
		}
	})
}

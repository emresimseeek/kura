package service

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func TestSearchTolerantEndingsTyposAndOrder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		todo := e.p.status("Todo")
		done := e.p.status("Done")

		// 1. Word endings: surumleri finds surumler before surum before suru,
		// and highlights the exact word found (never surumsuz).
		exactDoc := e.issue("Old note", IssueInput{Description: ptr("Exact surumleri mention."), StatusID: ptr(done)})
		e.sql(`UPDATE issues SET updated_at = 10 WHERE id = ?`, exactDoc.ID)
		e.sql(`UPDATE search_documents SET sort_at = 10 WHERE kind = 'issue' AND id = ?`, exactDoc.ID)
		pLong := e.issue("Surumler guide", IssueInput{Description: ptr("Details with surumler."), StatusID: ptr(todo)})
		pMid := e.issue("Release note", IssueInput{Description: ptr("Contains surum and surumsuz."), StatusID: ptr(todo)})
		pShort := e.issue("Suru topic", IssueInput{Description: ptr("Short prefix suru."), StatusID: ptr(todo)})
		pOther := e.issue("Other topic", IssueInput{Description: ptr("Only surumsuz here."), StatusID: ptr(todo)})
		pTypo := e.issue("Typo topic", IssueInput{Description: ptr("Contains surumlari here."), StatusID: ptr(todo)})

		got := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "sürümleri"}, 50, 0))(t)
		gotIDs := make([]string, len(got.Items))
		for i, h := range got.Items {
			gotIDs[i] = h.ID
		}
		wantIDs := []string{exactDoc.ID, pLong.ID, pMid.ID, pShort.ID, pTypo.ID}
		if !slices.Equal(gotIDs, wantIDs) || got.Total != len(wantIDs) || got.TotalMore || got.HasMore {
			t.Fatalf("surumleri order:\ngot  %v (total=%d more=%v)\nwant %v", gotIDs, got.Total, got.HasMore, wantIDs)
		}
		if slices.Contains(gotIDs, pOther.ID) {
			t.Fatalf("surumsuz should not match surumleri: %v", gotIDs)
		}
		if p := shown(got.Items[2].Passage); p != "Contains [surum] and surumsuz." {
			t.Errorf("surum passage = %q, want %q", p, "Contains [surum] and surumsuz.")
		}
		if p := shown(got.Items[4].Passage); p != "Contains [surumlari] here." {
			t.Errorf("typo passage = %q, want %q", p, "Contains [surumlari] here.")
		}

		// Paging across the exact/tolerant boundary never duplicates or skips items.
		var paged []string
		for offset := 0; ; offset += 2 {
			pg := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "surumleri"}, 2, offset))(t)
			if pg.Total != len(wantIDs) {
				t.Fatalf("offset %d: total=%d want %d", offset, pg.Total, len(wantIDs))
			}
			for _, h := range pg.Items {
				paged = append(paged, h.ID)
			}
			if !pg.HasMore {
				break
			}
		}
		if !slices.Equal(paged, wantIDs) {
			t.Fatalf("paged surumleri = %v, want %v", paged, wantIDs)
		}

		// 2. Edit distance: 1 for 4..7 letters, 2 for 8+ letters (distance 1 before 2).
		lamp := e.issue("Hallway", IssueInput{Description: ptr("The lantern glows softly.")})
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "lantrn"}))(t); len(hits) != 1 || hits[0].ID != lamp.ID || shown(hits[0].Passage) != "The [lantern] glows softly." {
			t.Fatalf("lantrn typo: %+v", hits)
		}
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "lanxexn"}))(t); len(hits) != 0 {
			t.Fatalf("2-edit typo on 7-letter word should not match: %+v", hits)
		}
		d1 := e.issue("One edit", IssueInput{Description: ptr("Value is kalemlikx today."), StatusID: ptr(done)})
		d2 := e.issue("Two edits", IssueInput{Description: ptr("Value is kaxemlxk today."), StatusID: ptr(todo)})
		e.sql(`UPDATE issues SET updated_at = 1 WHERE id = ?`, d1.ID)
		e.sql(`UPDATE search_documents SET sort_at = 1 WHERE kind = 'issue' AND id = ?`, d1.ID)
		e.sql(`UPDATE issues SET updated_at = 999999 WHERE id = ?`, d2.ID)
		e.sql(`UPDATE search_documents SET sort_at = 999999 WHERE kind = 'issue' AND id = ?`, d2.ID)
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "kalemlik"}))(t); len(hits) != 2 || hits[0].ID != d1.ID || hits[1].ID != d2.ID {
			t.Fatalf("distance 1 must precede distance 2: %+v", hits)
		}

		// 3. Short words (<4 letters) and words with digits stay exact.
		e.issue("Short word", IssueInput{Description: ptr("Tag is qzx here.")})
		e.issue("Version tag", IssueInput{Description: ptr("Shipped v2400 build.")})
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "qzy"}))(t); len(hits) != 0 {
			t.Fatalf("short word matched fuzzily: %+v", hits)
		}
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "v2401"}))(t); len(hits) != 0 {
			t.Fatalf("digit word matched fuzzily: %+v", hits)
		}

		// 4. Multi-word prefix longest-first and OR fallback with more words matched first.
		mpLong := e.issue("Note A", IssueInput{Description: ptr("belgeler tamamlandi.")})
		mpShort := e.issue("Note B", IssueInput{Description: ptr("belge tamamlandi.")})
		mpHits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "belgeleri tamamlandi"}))(t)
		if len(mpHits) != 2 || mpHits[0].ID != mpLong.ID || mpHits[1].ID != mpShort.ID {
			t.Fatalf("multi-word prefix order: %+v (want %s before %s)", mpHits, mpLong.ID, mpShort.ID)
		}

		orTwo := e.issue("Two words", IssueInput{Description: ptr("alphaq betaq")})
		orOne := e.issue("One word", IssueInput{Description: ptr("alphaq only")})
		orHits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "alphaq betaq gammaq"}))(t)
		if len(orHits) != 2 || orHits[0].ID != orTwo.ID || orHits[1].ID != orOne.ID {
			t.Fatalf("OR fallback order: %+v (want %s before %s)", orHits, orTwo.ID, orOne.ID)
		}

		// 5. Exactly 10 exact results do NOT append tolerant results; 9 DO.
		e.issue("Typo ten", IssueInput{Description: ptr("Contains tenwordz.")})
		for i := range 9 {
			e.issue(fmt.Sprintf("Exact %d", i), IssueInput{Description: ptr("Contains tenwords.")})
		}
		nine := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "tenwords"}, 50, 0))(t)
		if nine.Total != 10 || len(nine.Items) != 10 {
			t.Fatalf("9 exact should include 1 tolerant: total=%d len=%d", nine.Total, len(nine.Items))
		}
		e.issue("Exact 9", IssueInput{Description: ptr("Contains tenwords.")})
		ten := must(e.SearchPage(ctx, e.owner, e.ws.ID, SearchInput{Q: "tenwords"}, 50, 0))(t)
		if ten.Total != 10 || len(ten.Items) != 10 {
			t.Fatalf("10 exact must not include tolerant: total=%d len=%d", ten.Total, len(ten.Items))
		}
		for _, h := range ten.Items {
			if h.Title == "Typo ten" {
				t.Fatalf("tolerant result appeared when 10 exact results matched: %+v", ten.Items)
			}
		}
	})
}

func TestSearchTolerantPrivacy(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		secret := e.project("Secret", "SEC")
		limited := e.join("Lina Limited", "member", e.p.ID)
		viewer := e.join("Vera Viewer", "viewer", e.p.ID)

		// Word only in private project or draft page must never show in results, total, or marks.
		must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{Title: ptr("Vaultword"), Description: ptr("Private vaultword detail.")}))(t)
		must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Draftword", Body: ptr("Draft secret draftword."), State: ptr("draft")}))(t)

		if res := must(e.SearchPage(ctx, limited, e.ws.ID, SearchInput{Q: "vaultwore"}, 50, 0))(t); res.Total != 0 || len(res.Items) != 0 {
			t.Fatalf("private word leaked to limited member: %+v", res)
		}
		if res := must(e.SearchPage(ctx, viewer, e.ws.ID, SearchInput{Q: "draftwore"}, 50, 0))(t); res.Total != 0 || len(res.Items) != 0 {
			t.Fatalf("draft word leaked to viewer: %+v", res)
		}

		// 100 private distance-1 neighbors (alphabetically earlier, spanning > fuzzyBatchSize=64)
		// must not push out a readable distance-1 neighbor or a readable distance-2 neighbor.
		var neighbors []string
		for pos := 0; pos < 5 && len(neighbors) < 100; pos++ {
			for ch := byte('a'); ch <= 'z' && len(neighbors) < 100; ch++ {
				if ch == "ztargetx"[pos] {
					continue
				}
				b := []byte("ztargetx")
				b[pos] = ch
				neighbors = append(neighbors, string(b))
			}
		}
		must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{
			Title:       ptr("Private crowd"),
			Description: ptr(strings.Join(neighbors, " ")),
		}))(t)

		// Readable distance-1 word at the last position (alphabetically after all 100 private neighbors).
		readableD1 := e.issue("Readable d1", IssueInput{Description: ptr("Contains ztargetz here.")})
		// Readable distance-2 word when only distance-2 matches exist in readable projects.
		readableD2 := e.issue("Readable d2", IssueInput{Description: ptr("Contains ztargerq here.")})

		res := must(e.SearchPage(ctx, limited, e.ws.ID, SearchInput{Q: "ztargetx"}, 50, 0))(t)
		if res.Total != 2 || len(res.Items) != 2 || res.Items[0].ID != readableD1.ID || res.Items[1].ID != readableD2.ID {
			t.Fatalf("private neighbors pushed out readable matches: total=%d items=%+v", res.Total, res.Items)
		}
		if shown(res.Items[0].Passage) != "Contains [ztargetz] here." || shown(res.Items[1].Passage) != "Contains [ztargerq] here." {
			t.Errorf("unexpected passages: %q, %q", shown(res.Items[0].Passage), shown(res.Items[1].Passage))
		}
	})
}

func TestSearchWordsBackfillAndImport(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		taskType := e.p.kind("Task")
		todo := e.p.status("Todo")
		longWord := strings.Repeat("x", 45)

		// Insert 3 search_documents directly via SQL (simulating pre-0046 rows without IndexDoc).
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			for i, doc := range []struct{ id, title, body string }{
				{"bf-1", "Alphaone", "short abcd v2400"},
				{"bf-2", "Betatwo", "middle " + longWord},
				{"bf-3", "Gammathree", "final backfilled"},
			} {
				if err := q.Insert(ctx, "issues", "id, project_id, number, type_id, status_id, title, description, priority, rank, revision, created_at, updated_at",
					doc.id, e.p.ID, 500+i, taskType, todo, doc.title, doc.body, "none", fmt.Sprintf("za%d", i+1), 1, 100+i, 100+i); err != nil {
					return err
				}
				if err := q.Insert(ctx, "search_documents", "kind, id, workspace_id, project_id, issue_id, page_id, title, body",
					"issue", doc.id, e.ws.ID, e.p.ID, doc.id, nil, store.Normalize(doc.title), store.Normalize(doc.body)); err != nil {
					return err
				}
			}
			return nil
		}))

		// Before backfill, typo does not find pre-0046 word ("backfiled" is edit distance 1, not a prefix).
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "backfiled"}))(t); len(hits) != 0 {
			t.Fatalf("unexpected hit before backfill: %+v", hits)
		}

		// Run backfill with small batch size (2) to verify multi-batch cursor traversal.
		e.ok(e.backfillSearchWordsBatch(ctx, 2))
		var state string
		e.ok(e.DB.Q().Get(ctx, &state, `SELECT value FROM settings WHERE key = ?`, searchWordsBackfillKey))
		if state != searchWordsBackfillDone {
			t.Fatalf("backfill state = %q, want %q", state, searchWordsBackfillDone)
		}
		for word, want := range map[string]int{
			"backfilled": 1,
			"abcd":       1,
			"v2400":      0,
			longWord:     0,
		} {
			var n int
			e.ok(e.DB.Q().Get(ctx, &n, `SELECT COUNT(*) FROM search_words WHERE word = ?`, word))
			if n != want {
				t.Errorf("search_words count(%q) = %d, want %d", word, n, want)
			}
		}
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "backfiled"}))(t); len(hits) != 1 || hits[0].ID != "bf-3" {
			t.Fatalf("typo after backfill = %+v, want [bf-3]", hits)
		}

		// Reset cursor mid-way and confirm resuming finishes cleanly.
		e.sql(`DELETE FROM search_words WHERE word = 'gammathree'`)
		e.DB.ResetSearchWords()
		e.sql(`UPDATE settings SET value = ? WHERE key = ?`, "issue\nbf-2", searchWordsBackfillKey)
		e.ok(e.backfillSearchWordsBatch(ctx, 1))
		if hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: "gammather"}))(t); len(hits) != 1 || hits[0].ID != "bf-3" {
			t.Fatalf("typo after resumed backfill = %+v, want [bf-3]", hits)
		}

		// Project export -> import populates search_words for issues, pages, and comments.
		impSrc := e.project("ImpSrc", "SRC")
		iss := must(e.CreateIssue(ctx, e.owner, impSrc.ID, IssueInput{Title: ptr("Exportedissue"), Description: ptr("Imported issue body.")}))(t)
		must(e.AddComment(ctx, e.owner, iss.ID, "", "Exportedcomment text.", ""))(t)
		must(e.CreatePage(ctx, e.owner, e.space(impSrc.ID), NewPageInput{Title: "Exportedpage", Body: ptr("Page text.")}))(t)
		dl := must(e.ExportProject(ctx, e.owner, impSrc.ID, "json"))(t)
		var buf bytes.Buffer
		e.ok(dl.Write(&buf))

		// Wipe words and recreate only in the imported project by clearing search_words before import.
		e.sql(`DELETE FROM search_words`)
		e.DB.ResetSearchWords()
		imp := must(e.Import(ctx, e.owner, e.ws.ID, ImportInput{Key: "IMP", Data: buf.Bytes()}))(t)
		for _, typo := range []string{"exportedisue", "exportedcoment", "exportedpge"} {
			hits := must(e.Search(ctx, e.owner, e.ws.ID, SearchInput{Q: typo, ProjectID: imp.ProjectID}))(t)
			if len(hits) != 1 {
				t.Errorf("imported search %q got %d hits (%+v), want 1", typo, len(hits), hits)
			}
		}
	})
}

func TestSearchSixWordsManyNeighborsBoundedBatches(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		secret := e.project("Secret", "SEC")
		limited := e.join("Lina Limited", "member", e.p.ID)

		bases := []string{
			"brackwra", "creckwra", "dreckwra", "fleckwra",
			"gleckwra", "greckwra", "pleckwra", "preckwra",
			"steckwra", "treckwra", "brickwra", "crickwra",
		}
		makeNeighbors := func(base string, count int) []string {
			out := make([]string, 0, count)
			for pos := 0; pos < len(base) && len(out) < count; pos++ {
				for ch := byte('a'); ch <= 'z' && len(out) < count; ch++ {
					if ch == base[pos] {
						continue
					}
					b := []byte(base)
					b[pos] = ch
					out = append(out, string(b))
				}
			}
			return out
		}
		// One readable document matches the last neighbor of each word.
		var targetWords []string
		for _, base := range bases {
			n := makeNeighbors(base, 5)
			targetWords = append(targetWords, n[len(n)-1])
		}
		target := e.issue("Twelve target", IssueInput{Description: ptr(strings.Join(targetWords, " "))})

		addCrowd := func(perWord int) {
			var words []string
			for _, base := range bases {
				words = append(words, makeNeighbors(base, perWord)...)
			}
			must(e.CreateIssue(ctx, e.owner, secret.ID, IssueInput{
				Title:       ptr(fmt.Sprintf("Crowd %d", perWord)),
				Description: ptr(strings.Join(words, " ")),
			}))(t)
		}
		query := strings.Join(bases[:maxFuzzyWords], " ")
		runCounted := func() (SearchList, int) {
			batches := 0
			c := context.WithValue(ctx, searchBatchCounterKey{}, &batches)
			res := must(e.SearchPage(c, limited, e.ws.ID, SearchInput{Q: query}, 50, 0))(t)
			return res, batches
		}

		addCrowd(5)
		smallRes, smallBatches := runCounted()
		if smallBatches > 4 || len(smallRes.Items) != 1 || smallRes.Items[0].ID != target.ID {
			t.Fatalf("small crowd: batches=%d items=%+v (want <=4 and only %s)", smallBatches, smallRes.Items, target.ID)
		}

		// Growing from 5 to 60 neighbors per word (360 terms across 6 groups) must
		// not increase the number of query batches.
		addCrowd(60)
		bigRes, bigBatches := runCounted()
		if bigBatches != smallBatches {
			t.Fatalf("batch count grew with candidate count: small=%d big=%d", smallBatches, bigBatches)
		}
		if len(bigRes.Items) != 1 || bigRes.Items[0].ID != target.ID {
			t.Fatalf("big crowd lost target %s: %+v", target.ID, bigRes.Items)
		}

		// A longer question has no variants of its words, but one wrong word in it
		// still finds the text with all the others.
		query = strings.Join(append(slices.Clone(targetWords[:11]), bases[11]), " ")
		if longRes, _ := runCounted(); len(longRes.Items) != 1 || longRes.Items[0].ID != target.ID {
			t.Fatalf("long question with one wrong word: %+v", longRes.Items)
		}
	})
}

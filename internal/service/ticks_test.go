package service

import (
	"slices"
	"testing"
)

// Ticks that follow each other are one version of a page, and every one of them
// has a number of its own.
func TestTicksOfAPageAreOneVersion(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T09:00:00Z")
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Opening", Body: ptr("- [ ] Lights\n- [ ] Door\n")}))(t)
		save := func(a Actor, body string, revision int64, note string) int64 {
			t.Helper()
			return must(e.UpdatePage(ctx, a, page.ID, PageInput{Body: &body, Revision: &revision, Note: &note}))(t).Revision
		}
		versions := func(want ...int64) {
			t.Helper()
			got := []int64{}
			for _, r := range must(e.PageRevisions(ctx, e.owner, page.ID))(t) {
				got = append(got, r.Revision)
			}
			if !slices.Equal(got, want) {
				t.Errorf("versions %v, want %v", got, want)
			}
		}
		const none, first, both = "- [ ] Lights\n- [ ] Door\n", "- [x] Lights\n- [ ] Door\n", "- [x] Lights\n- [x] Door\n"

		save(e.owner, first, 1, "")
		versions(2, 1)
		save(e.owner, both, 2, "")
		versions(3, 1)
		e.refused(skip(e.UpdatePage(ctx, e.owner, page.ID, PageInput{Body: ptr(none), Revision: ptr(int64(2))})), "stale")
		// Taken back and done again, it is still one version.
		save(e.owner, none, 3, "")
		save(e.owner, first, 4, "")
		versions(5, 1)

		member := e.join("Mia Member", "member")
		save(member, both, 5, "")
		versions(6, 5, 1)
		save(member, first, 6, "On purpose")
		versions(7, 6, 5, 1)
		save(member, both, 7, "")
		versions(8, 7, 6, 5, 1)

		words := both + "- [ ] Till\n"
		save(member, words, 8, "")
		versions(9, 8, 7, 6, 5, 1)
		save(member, both+"- [x] Till\n", 9, "")
		versions(10, 9, 8, 7, 6, 5, 1)
		e.at("2027-03-01T09:11:00Z")
		save(member, words, 10, "")
		versions(11, 10, 9, 8, 7, 6, 5, 1)
	})
}

// A page that somebody confirmed stays so when boxes are ticked, and not when words change.
func TestTicksKeepAPageConfirmed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Opening", Body: ptr("- [ ] Lights\n")}))(t)
		e.sql(`UPDATE pages SET confirmed_at = 1, confirmed_by = ?, confirmed_revision = 1 WHERE id = ?`, e.owner.UserID, page.ID)
		for _, step := range []struct {
			body                string
			revision, confirmed int64
		}{
			{"- [x] Lights\n", 2, 2},
			{"- [ ] Lights\n", 3, 3},
			{"- [ ] Lights and door\n", 4, 3},
			{"- [x] Lights and door\n", 5, 3},
		} {
			got := must(e.UpdatePage(ctx, e.owner, page.ID, PageInput{Body: &step.body}))(t)
			if got.Revision != step.revision || *got.ConfirmedRevision != step.confirmed {
				t.Errorf("%q: version %d, confirmed %d", step.body, got.Revision, *got.ConfirmedRevision)
			}
			if n := e.count(`SELECT COUNT(*) FROM page_revisions WHERE page_id = ? AND revision = ?`, page.ID, step.confirmed); n != 1 {
				t.Errorf("%q: the confirmed version is gone", step.body)
			}
		}
	})
}

func TestTicksOfAnIssueAreOneEntry(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		is := e.issue("Open the shop", IssueInput{Description: ptr("- [ ] Lights\n- [ ] Door")})
		entries := func(want int) {
			t.Helper()
			if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND field = 'description'`, is.ID); n != want {
				t.Errorf("%d entries about the description, want %d", n, want)
			}
		}
		save := func(a Actor, text string) IssueDetail {
			t.Helper()
			return must(e.UpdateIssue(ctx, a, is.ID, IssueInput{Description: &text}))(t)
		}
		save(e.owner, "- [x] Lights\n- [ ] Door")
		entries(1)
		if got := save(e.owner, "- [x] Lights\n- [x] Door"); got.Revision != 3 || got.ChecklistDone != 2 {
			t.Errorf("revision %d with %d done, want 3 with 2", got.Revision, got.ChecklistDone)
		}
		entries(1)
		save(e.owner, "- [x] Lights\n- [x] Doors")
		entries(2)
		member := e.join("Mia Member", "member")
		save(member, "- [ ] Lights\n- [x] Doors")
		entries(3)
		// What a program does with a key of the same person is told apart.
		save(e.key(member, "", nil), "- [ ] Lights\n- [ ] Doors")
		entries(4)
		save(member, "- [ ] Lights\n- [x] Doors")
		entries(5)
		// Something else that changed with it has its entry.
		must(e.UpdateIssue(ctx, member, is.ID, IssueInput{Title: ptr("Open it"), Description: ptr("- [x] Lights\n- [x] Doors")}))(t)
		entries(5)
		if n := e.count(`SELECT COUNT(*) FROM events WHERE issue_id = ? AND field = 'title'`, is.ID); n != 1 {
			t.Errorf("%d entries about the title, want 1", n)
		}
		e.hook("http://127.0.0.1:1/", "", "", "issue.updated")
		save(member, "- [ ] Lights\n- [x] Doors")
		entries(6)
	})
}

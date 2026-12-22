package service

import (
	"testing"
)

// TestImportCredits covers whose name the work in an imported file gets.
func TestImportCredits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		vic, mia := e.join("Vic Victim", "admin"), e.join("Mia Member", "member")
		is := must(e.CreateIssue(ctx, vic, e.p.ID, IssueInput{Title: ptr("Of Vic")}))(t)
		must(e.AddComment(ctx, vic, is.ID, "", "I agree to pay", ""))(t)
		must(e.AddComment(ctx, mia, is.ID, "", "Of Mia", ""))(t)
		must(e.AddTime(ctx, vic, is.ID, TimeInput{Seconds: ptr(int64(3600))}))(t)
		must(e.AddIssueURL(ctx, vic, is.ID, IssueURLInput{URL: "https://example.com"}))(t)
		must(e.LinkIssue(ctx, vic, is.ID, "blocks", e.issue("Other", IssueInput{}).ID))(t)
		page := must(e.CreatePage(ctx, vic, e.space(e.p.ID), NewPageInput{Title: "Page", Body: ptr("One")}))(t)
		must(e.UpdatePage(ctx, vic, page.ID, PageInput{Body: ptr("Two"), Note: ptr("Second")}))(t)

		const mark = "Vic Victim"
		// rows counts the work in a project that belongs to somebody, or has a name.
		rows := func(projectID, column, value string) map[string]int {
			issues, pages := ` WHERE issue_id IN (SELECT id FROM issues WHERE project_id = ?) AND `,
				`(SELECT pg.id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.project_id = ?) AND `
			out := map[string]int{}
			for name, x := range map[string]struct{ from, person string }{
				"issues":    {"issues WHERE project_id = ? AND ", "reporter_id"},
				"comments":  {"comments" + issues, "author_id"},
				"time":      {"time_entries" + issues, "user_id"},
				"revisions": {"page_revisions WHERE page_id IN " + pages, "author_id"},
				"links":     {"issue_links WHERE source_id IN (SELECT id FROM issues WHERE project_id = ?) AND ", "created_by"},
				"urls":      {"issue_urls" + issues, "created_by"},
				"pages":     {"pages WHERE id IN " + pages, "updated_by"},
			} {
				c := column
				if c == "person" {
					c = x.person
				} else if name == "links" || name == "urls" || name == "pages" {
					continue // These keep no name.
				}
				if n := e.count(`SELECT COUNT(*) FROM `+x.from+c+` = ?`, projectID, value); n > 0 {
					out[name] = n
				}
			}
			return out
		}
		equal := func(what string, got, want map[string]int) {
			t.Helper()
			if len(got) != len(want) {
				t.Errorf("%s: %v, want %v", what, got, want)
			}
			for k, n := range want {
				if got[k] != n {
					t.Errorf("%s: %v, want %v", what, got, want)
					return
				}
			}
		}
		everything := map[string]int{"issues": 1, "comments": 1, "time": 1, "revisions": 2, "links": 1, "urls": 1, "pages": 1}
		named := map[string]int{"issues": 1, "comments": 1, "time": 1, "revisions": 2}
		none := map[string]int{}
		equal("the original", rows(e.p.ID, "person", vic.UserID), everything)

		file := []byte(e.export(e.p.ID))
		imported := func(a Actor, key string) ImportResult {
			t.Helper()
			return must(e.Import(ctx, a, e.ws.ID, ImportInput{Data: file, Key: key}))(t)
		}
		// Neither a member nor a key can put words into somebody's mouth, not even
		// the key of a manager.
		for key, a := range map[string]Actor{"SESS": mia, "MKEY": e.key(mia, "", nil), "OKEY": e.key(e.owner, "", nil), "AGENT": e.agent(e.owner, "Bot")} {
			res := imported(a, key)
			equal(key+" credited", rows(res.ProjectID, "person", vic.UserID), none)
			equal(key+" named", rows(res.ProjectID, "imported_name", mark), named)
			if len(res.Failed) != 1 {
				t.Errorf("%s: %+v", key, res.Failed)
			}
			if own := rows(res.ProjectID, "person", mia.UserID)["comments"]; (own == 1) != (a.UserID == mia.UserID) {
				t.Errorf("%s: %d comments of Mia", key, own)
			}
		}

		// What people and agents get to see says so.
		res := imported(mia, "SHOWN")
		shown := must(e.Issue(ctx, vic, "SHOWN-1"))(t)
		if shown.ReporterID != nil || deref(shown.ImportedName) != mark {
			t.Errorf("reporter: %v %v", shown.ReporterID, shown.ImportedName)
		}
		if c := must(e.Comments(ctx, vic, shown.ID, ""))(t)[0]; c.AuthorID != nil || deref(c.Imported) != mark {
			t.Errorf("comment: %+v", c)
		}
		if x := must(e.TimeEntries(ctx, vic, shown.ID))(t)[0]; x.UserID != nil || deref(x.Imported) != mark {
			t.Errorf("time: %+v", x)
		}
		copied := must(e.Pages(ctx, vic, e.space(res.ProjectID), false))(t)[0]
		if p := must(e.Page(ctx, vic, copied.ID))(t); p.UpdatedBy != nil || deref(p.Imported) != mark {
			t.Errorf("page: %+v", p)
		}
		if r := must(e.PageRevisions(ctx, vic, copied.ID))(t)[0]; r.AuthorID != nil || deref(r.Imported) != mark {
			t.Errorf("revision: %+v", r)
		}
		if h := must(e.History(ctx, vic, shown.ID, "", "", 50))(t); len(h) != 1 || deref(h[0].ActorID) != mia.UserID || h[0].Via != "import" {
			t.Errorf("history: %+v", h)
		}

		// Whoever manages the workspace moves everything, and names that were text
		// stay text.
		all := imported(e.owner, "FULL")
		equal("a manager credits", rows(all.ProjectID, "person", vic.UserID), everything)
		if len(all.Failed) != 0 || e.count(`SELECT COUNT(*) FROM comments WHERE imported_name IS NOT NULL AND issue_id IN (SELECT id FROM issues WHERE project_id = ?)`, all.ProjectID) != 0 {
			t.Errorf("a manager: %+v", all.Failed)
		}
		file = []byte(e.export(res.ProjectID))
		again := imported(e.owner, "AGAIN")
		equal("a second import", rows(again.ProjectID, "imported_name", mark), named)
		equal("a second import credits", rows(again.ProjectID, "person", vic.UserID), none)

		// A deleted comment with replies keeps no name.
		first := must(e.Comments(ctx, e.owner, shown.ID, ""))(t)[0]
		must(e.AddComment(ctx, mia, shown.ID, "", "A reply", first.ID))(t)
		e.ok(e.DeleteComment(ctx, e.owner, first.ID))
		if c := must(e.Comments(ctx, vic, shown.ID, ""))(t)[0]; c.Imported != nil || c.Body != "" {
			t.Errorf("a deleted comment: %+v", c)
		}
	})
}

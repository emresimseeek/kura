package service

import (
	"slices"
	"testing"
	"time"
)

// Only a person confirms, and only the version that they have read.
func TestConfirmPage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.at("2027-03-01T09:00:00Z")
		page := must(e.CreatePage(ctx, e.owner, e.space(e.p.ID), NewPageInput{Title: "Release", Body: ptr("Tag it")}))(t)
		member, viewer := e.join("Mia Member", "member"), e.join("Vera Viewer", "viewer")
		e.sql(`INSERT INTO watchers (id, user_id, page_id, created_at) VALUES ('w', ?, ?, 1)`, viewer.UserID, page.ID)
		all := []string{"read", "write", "delete"}
		for name, key := range map[string]Actor{
			"a key of the owner":          e.key(e.owner, "", all),
			"a key limited to a project":  e.key(e.owner, "", all, e.p.ID),
			"an agent":                    e.agent(e.owner, "Bot"),
			"an agent of another person":  e.agent(member, "Other bot"),
			"a key that writes, no trash": e.key(member, "", []string{"read", "write"}),
		} {
			if got := codeOf(skip(e.ConfirmPage(ctx, key, page.ID, 1))); got != "session_required" {
				t.Errorf("%s confirms: %q", name, got)
			}
			if got := codeOf(e.UnconfirmPage(ctx, key, page.ID)); got != "session_required" {
				t.Errorf("%s takes it back: %q", name, got)
			}
		}
		e.refused(skip(e.ConfirmPage(ctx, e.key(e.owner, "", []string{"read"}), page.ID, 1)), "forbidden")
		e.refused(skip(e.ConfirmPage(ctx, viewer, page.ID, 1)), "forbidden")

		must(e.UpdatePage(ctx, e.owner, page.ID, PageInput{Body: ptr("Tag it twice")}))(t)
		e.refused(skip(e.ConfirmPage(ctx, member, page.ID, 1)), "stale")
		// It has no place among the versions, and the text was not edited by it.
		got := must(e.ConfirmPage(ctx, member, page.ID, 2))(t)
		want := Confirmation{By: &member.UserID, At: e.clock().UnixMilli(), Revision: 2}
		if c := got.Confirmed; c == nil || *c.By != *want.By || c.At != want.At || c.Revision != 2 || c.Changed || deref(got.UpdatedBy) != e.owner.UserID {
			t.Errorf("confirmed %+v, edited by %s", got.Confirmed, deref(got.UpdatedBy))
		}
		if n := len(must(e.PageRevisions(ctx, viewer, page.ID))(t)); n != 2 {
			t.Errorf("%d versions, want 2", n)
		}

		must(e.UpdatePage(ctx, e.owner, page.ID, PageInput{Icon: ptr("rocket")}))(t)
		if c := must(e.Page(ctx, viewer, page.ID))(t).Confirmed; c == nil || c.Changed {
			t.Errorf("a new icon counts as a change: %+v", c)
		}
		must(e.UpdatePage(ctx, e.owner, page.ID, PageInput{Title: ptr("Releases")}))(t)
		for _, p := range must(e.Pages(ctx, viewer, page.SpaceID, false))(t) {
			if p.ID == page.ID && (p.Confirmed == nil || !p.Confirmed.Changed || p.Confirmed.Revision != 2) {
				t.Errorf("a new title does not count: %+v", p.Confirmed)
			}
		}

		e.ok(e.UnconfirmPage(ctx, e.owner, page.ID))
		e.ok(e.UnconfirmPage(ctx, e.owner, page.ID))
		if c := must(e.Page(ctx, viewer, page.ID))(t).Confirmed; c != nil {
			t.Errorf("still confirmed: %+v", c)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE page_id = ? AND field = 'confirmed'`, page.ID); n != 2 {
			t.Errorf("%d entries in the history, want 2", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM notifications WHERE user_id = ?`, viewer.UserID); n != 0 {
			t.Errorf("a watcher was notified %d times", n)
		}
	})
}

// A page leads to one that its reader can open, or says only that there is one.
func TestReplacePage(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		vault := e.project("Vault", "VLT")
		must(e.UpdateProject(ctx, e.owner, vault.ID, ProjectInput{Visibility: ptr("private")}))(t)
		create := func(space, title string, state *string) string {
			t.Helper()
			return must(e.CreatePage(ctx, e.owner, space, NewPageInput{Title: title, State: state}))(t).ID
		}
		here := e.space(e.p.ID)
		old, next, last := create(here, "Release one", nil), create(here, "Release two", nil), create(here, "Release three", nil)
		draft, secret := create(here, "Release draft", ptr("draft")), create(e.space(vault.ID), "Release secret", nil)
		member := e.join("Mia Member", "member")
		far := must(e.CreateWorkspace(ctx, member, WorkspaceInput{Name: ptr("Elsewhere")}))(t)
		var farSpace string
		e.ok(e.DB.Q().Get(ctx, &farSpace, `SELECT id FROM spaces WHERE workspace_id = ? AND project_id IS NULL`, far.ID))
		foreign := must(e.CreatePage(ctx, member, farSpace, NewPageInput{Title: "Release abroad"}))(t).ID
		trashed := create(here, "Release gone", nil)
		e.ok(e.DeletePage(ctx, e.owner, trashed, false))

		replace := func(a Actor, id, by string) error {
			return skip(e.UpdatePage(ctx, a, id, PageInput{ReplacedBy: &by}))
		}
		for name, by := range map[string]string{"itself": old, "a draft": draft, "one in the trash": trashed, "one that cannot be read": secret,
			"one of another workspace": foreign, "none that exists": "nothing"} {
			if got := codeOf(replace(member, old, by)); got != "invalid" {
				t.Errorf("replaced by %s: %q", name, got)
			}
		}
		e.ok(replace(e.agent(member, "Bot"), old, next))
		e.ok(replace(member, next, last))
		e.refused(replace(member, last, old), "invalid")
		e.refused(replace(member, next, old), "invalid")

		is := func(a Actor, id string) string {
			t.Helper()
			r := must(e.Page(ctx, a, id))(t).ReplacedBy
			switch {
			case r == nil:
				return ""
			case r.ID == nil && r.Title == nil:
				return "hidden"
			}
			return *r.Title
		}
		// A chain shows only its next page.
		if got := is(member, old); got != "Release two" {
			t.Errorf("replaced by %q", got)
		}
		hits := func(a Actor) (titles []string) {
			t.Helper()
			for _, h := range must(e.Search(ctx, a, e.ws.ID, SearchInput{Q: "release", Kind: "page"}))(t) {
				if h.ReplacedBy != nil {
					h.Title += " (replaced)"
				}
				titles = append(titles, h.Title)
			}
			return titles
		}
		if got := hits(member); len(got) != 4 || !slices.Contains(got[:2], "Release three") ||
			!slices.Contains(got[2:], "Release one (replaced)") || !slices.Contains(got[2:], "Release two (replaced)") {
			t.Errorf("found %q", got)
		}

		// Whoever looks for the page to read instead must see which ones are drafts.
		for _, h := range must(e.Search(ctx, member, e.ws.ID, SearchInput{Q: "release", Kind: "page"}))(t) {
			if want := map[bool]string{true: "draft", false: "published"}[h.ID == draft]; h.State != want {
				t.Errorf("%q is found as %q, want %q", h.Title, h.State, want)
			}
		}

		e.ok(e.DeletePage(ctx, e.owner, next, false))
		if got := is(member, old); got != "" {
			t.Errorf("replaced by %q, which is in the trash", got)
		}
		must(e.RestorePage(ctx, e.owner, next, nil))(t)
		if got := is(member, old); got != "Release two" {
			t.Errorf("replaced by %q after it was restored", got)
		}

		e.ok(replace(e.owner, old, secret))
		if mine, theirs := is(e.owner, old), is(member, old); mine != "Release secret" || theirs != "hidden" {
			t.Errorf("the owner reads %q, the member %q", mine, theirs)
		}
		if n := e.count(`SELECT COUNT(*) FROM events WHERE field = 'replaced_by' AND (old_value LIKE '%-%' OR new_value LIKE '%-%')`); n != 0 {
			t.Error("the history names a page that not everybody can read")
		}
		// Whoever cannot read the other page can still say that this one holds.
		e.ok(replace(member, old, ""))
		if got := is(e.owner, old); got != "" {
			t.Errorf("replaced by %q", got)
		}

		e.ok(replace(e.owner, old, secret))
		home := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Second")}))(t)
		must(e.MoveProject(ctx, e.owner, e.p.ID, MoveProjectInput{WorkspaceID: home.ID}))(t)
		if n := e.count(`SELECT COUNT(*) FROM pages WHERE id = ? AND replaced_by IS NULL`, old); n != 1 {
			t.Error("a page is replaced by one of another workspace")
		}
		if got := is(e.owner, next); got != "Release three" {
			t.Errorf("two pages that moved together: %q", got)
		}

		e.ok(e.DeletePage(ctx, e.owner, last, false))
		e.ok(e.DeletePage(ctx, e.owner, last, true))
		if n := e.count(`SELECT COUNT(*) FROM pages WHERE id = ? AND replaced_by IS NULL`, next); n != 1 {
			t.Error("the mark stays after the other page is gone for good")
		}
	})
}

// Days belong to the caller and include both ends, whatever the zone of the server is.
func TestFilterByMomentsAndReporter(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.sql(`UPDATE users SET time_zone = 'Europe/Istanbul' WHERE id = ?`, e.owner.UserID)
		member := e.join("Mia Member", "member")
		for _, is := range []struct {
			title, created, finished string
			by                       *string
		}{
			{"before", "2027-03-01T20:59:59Z", "", &e.owner.UserID},
			{"first", "2027-03-01T21:00:00Z", "2027-03-05T20:59:59Z", &member.UserID},
			{"last", "2027-03-03T20:59:59Z", "2027-03-05T21:00:00Z", nil},
			{"after", "2027-03-03T21:00:00Z", "", &member.UserID},
		} {
			made := e.issue(is.title, IssueInput{})
			moment := func(at string) *int64 {
				if at == "" {
					return nil
				}
				ms := must(time.Parse(time.RFC3339, at))(t).UnixMilli()
				return &ms
			}
			e.sql(`UPDATE issues SET created_at = ?, resolved_at = ?, reporter_id = ? WHERE id = ?`, moment(is.created), moment(is.finished), is.by, made.ID)
		}
		for name, c := range map[string]struct {
			in   IssueFilter
			want []string
		}{
			"created in days":   {IssueFilter{CreatedFrom: "2027-03-02", CreatedTo: "2027-03-03"}, []string{"first", "last"}},
			"created since":     {IssueFilter{CreatedFrom: "2027-03-04"}, []string{"after"}},
			"finished on a day": {IssueFilter{FinishedFrom: "2027-03-05", FinishedTo: "2027-03-05"}, []string{"first"}},
			"finished until":    {IssueFilter{FinishedTo: "2027-03-06"}, []string{"first", "last"}},
			"by me":             {IssueFilter{ReporterID: []string{"me"}}, []string{"before"}},
			"by nobody":         {IssueFilter{ReporterID: []string{"none"}}, []string{"last"}},
			"by others":         {IssueFilter{ReporterID: []string{"!me"}}, []string{"after", "first", "last"}},
			"by one or nobody":  {IssueFilter{ReporterID: []string{member.UserID, "none"}}, []string{"after", "first", "last"}},
		} {
			titles := []string{}
			for _, is := range must(e.Issues(ctx, e.owner, e.ws.ID, c.in))(t).Items {
				titles = append(titles, is.Title)
			}
			slices.Sort(titles)
			if !slices.Equal(titles, c.want) {
				t.Errorf("%s: %q, want %q", name, titles, c.want)
			}
		}
		e.refused(skip(e.Issues(ctx, e.owner, e.ws.ID, IssueFilter{FinishedTo: "tomorrow"})), "invalid")
	})
}

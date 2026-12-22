package service

import (
	"strings"
	"testing"
)

func (e *env) filter(name string, query map[string]string, in FilterInput) SavedFilter {
	e.t.Helper()
	in.Name, in.Query = &name, &query
	return must(e.CreateFilter(e.t.Context(), e.owner, e.ws.ID, in))(e.t)
}

func (e *env) pins(a Actor) string {
	e.t.Helper()
	var names []string
	for _, f := range must(e.PinnedFilters(e.t.Context(), a, e.ws.ID))(e.t) {
		names = append(names, f.Name)
	}
	return strings.Join(names, " ")
}

func TestPinnedFilters(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, shared := t.Context(), FilterInput{IsShared: ptr(true)}
		atlas := e.project("Atlas", "ATL")
		e.issue("Open", IssueInput{Priority: ptr("high")})
		e.issue("Finished", IssueInput{Priority: ptr("high"), StatusID: ptr(e.p.status("Done"))})
		must(e.CreateIssue(ctx, e.owner, atlas.ID, IssueInput{Title: ptr("Elsewhere"), Priority: ptr("high")}))(t)

		for _, x := range []struct {
			query map[string]string
			in    FilterInput
			want  int
		}{
			{map[string]string{"priority": "high"}, shared, 2},
			{map[string]string{"priority": "high"}, FilterInput{ProjectID: &e.p.ID}, 1},
			{map[string]string{"priority": "high", "project_id": atlas.ID, "view": "list"}, shared, 1},
			{map[string]string{"category": "done"}, shared, 1},
			{map[string]string{"status_id": e.p.status("Done")}, FilterInput{ProjectID: &e.p.ID}, 1},
			{map[string]string{"due_from": "no day"}, shared, -1},
		} {
			f := e.filter("Counted", x.query, x.in)
			e.ok(e.PinFilter(ctx, e.owner, f.ID, PinInput{}))
			got := must(e.PinnedFilters(ctx, e.owner, e.ws.ID))(t)
			if n := got[0].Count; len(got) != 1 || (n == nil) != (x.want < 0) || (n != nil && *n != x.want) {
				t.Errorf("%v finds %+v, want %d", x.query, got, x.want)
			}
			e.ok(e.UnpinFilter(ctx, e.owner, f.ID))
		}

		// The order is that of the person, and a pin concerns nobody else.
		a, b, c := e.filter("a", nil, shared), e.filter("b", nil, shared), e.filter("c", nil, FilterInput{ProjectID: &atlas.ID, IsShared: ptr(true)})
		for _, f := range []SavedFilter{a, b, c, a} {
			e.ok(e.PinFilter(ctx, e.owner, f.ID, PinInput{}))
		}
		e.ok(e.PinFilter(ctx, e.owner, c.ID, PinInput{AfterID: ptr("")}))
		e.ok(e.PinFilter(ctx, e.owner, a.ID, PinInput{AfterID: &b.ID}))
		member := e.join("Mia Member", "viewer")
		e.ok(e.PinFilter(ctx, member, b.ID, PinInput{}))
		e.refused(e.PinFilter(ctx, member, a.ID, PinInput{AfterID: &c.ID}), "not_found")
		if mine, theirs := e.pins(e.owner), e.pins(member); mine != "c b a" || theirs != "b" {
			t.Errorf("the owner has %q, the member %q", mine, theirs)
		}

		// What cannot be seen is not listed: another project, private again, archived.
		if got := e.pins(e.key(e.owner, "", nil, atlas.ID)); got != "c" {
			t.Errorf("a limited key sees %q", got)
		}
		must(e.UpdateFilter(ctx, e.owner, b.ID, FilterInput{IsShared: ptr(false)}))(t)
		if got := e.pins(member); got != "" {
			t.Errorf("the member still has %q", got)
		}
		e.refused(e.PinFilter(ctx, member, b.ID, PinInput{}), "not_found")
		must(e.UpdateProject(ctx, e.owner, atlas.ID, ProjectInput{Archived: ptr(true)}))(t)
		if got := e.pins(e.owner); got != "b a" {
			t.Errorf("with an archived project: %q", got)
		}

		for range maxPinned - 2 {
			e.ok(e.PinFilter(ctx, e.owner, e.filter("more", nil, FilterInput{}).ID, PinInput{}))
		}
		e.refused(e.PinFilter(ctx, e.owner, e.filter("one too many", nil, FilterInput{}).ID, PinInput{}), "invalid")
		e.ok(e.PinFilter(ctx, e.owner, a.ID, PinInput{AfterID: ptr("")}))
	})
}

package service

import (
	"context"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
)

// Who can read a wiki page without an account. A wiki has a switch for all of it
// (space_public_wiki), and a page has one for itself, with or without the pages
// below it (page_public). visitorsRead is the only place that puts them together:
// every public route, the filter of links and the marks for members ask it.

// asIf is what a preview takes for granted although nobody has switched it on.
// The zero value is what holds.
type asIf struct {
	wiki     string // The space that counts as public as a whole.
	page     string // The page that counts as switched on.
	children bool   // Whether the pages below that page count with it.
}

// chainRow is one step from the page leaf up to the top of its wiki.
type chainRow struct {
	Leaf     string  `db:"leaf"`
	ID       string  `db:"id"`
	ParentID *string `db:"parent_id"`
}

// pageChains gives each of ids and the pages above it in its wiki. A page in the
// trash above one ends its chain: nothing higher up counts through it.
func pageChains(ctx context.Context, q *store.Q, ids []string) ([]chainRow, error) {
	var out []chainRow
	for chunk := range slices.Chunk(ids, maxInQuery) {
		var rows []chainRow
		// UNION leaves out what is there already, so this ends in a circle too.
		if err := q.SelectIn(ctx, &rows, `WITH RECURSIVE chain (leaf, id, parent_id, space_id) AS (
				SELECT id, id, parent_id, space_id FROM pages WHERE id IN (?)
				UNION SELECT c.leaf, pg.id, pg.parent_id, pg.space_id FROM chain c
					JOIN pages pg ON pg.id = c.parent_id AND pg.space_id = c.space_id WHERE pg.deleted_at IS NULL)
			SELECT leaf, id, parent_id FROM chain`, chunk); err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

// pageSwitches gives the pages of some wikis that are switched on, and whether
// the pages below each count with it.
func pageSwitches(ctx context.Context, q *store.Q, spaceIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	for chunk := range slices.Chunk(spaceIDs, maxInQuery) {
		var rows []struct {
			PageID       string `db:"page_id"`
			WithChildren bool   `db:"with_children"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT pp.page_id, pp.with_children FROM page_public pp
			JOIN pages pg ON pg.id = pp.page_id WHERE pg.space_id IN (?)`, chunk); err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.PageID] = r.WithChildren
		}
	}
	return out, nil
}

// visitorsRead gives those of ids that people without an account can read. Such a
// page is published, neither archived nor in the trash, its project is not
// archived, and its wiki is public, or it is switched on, or a page above it in the
// same wiki is switched on with the pages below. It asks a few questions for all of
// ids together, never one for each.
func visitorsRead(ctx context.Context, q *store.Q, ids []string, as asIf) (map[string]visitorPublicWikiPage, error) {
	out := map[string]visitorPublicWikiPage{}
	waiting := map[string]visitorPublicWikiPage{} // Readable only if a switch of a page covers them.
	spaces := []string{}
	for chunk := range slices.Chunk(compactStrings(slices.Clone(ids)), maxInQuery) {
		var rows []struct {
			visitorPublicWikiPage
			Whole bool `db:"whole"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT pg.id, pg.space_id, sp.workspace_id, sp.project_id, p.key AS project_key, w.slug,
				COALESCE(spw.enabled, FALSE) AS whole
			FROM pages pg
			JOIN spaces sp ON sp.id = pg.space_id
			JOIN workspaces w ON w.id = sp.workspace_id
			LEFT JOIN space_public_wiki spw ON spw.space_id = sp.id
			LEFT JOIN projects p ON p.id = sp.project_id
			WHERE (p.id IS NULL OR p.archived_at IS NULL)
			  AND pg.state = 'published' AND pg.archived_at IS NULL AND pg.deleted_at IS NULL
			  AND pg.id IN (?)`, chunk); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.Whole || r.SpaceID == as.wiki {
				out[r.ID] = r.visitorPublicWikiPage
				continue
			}
			waiting[r.ID] = r.visitorPublicWikiPage
			spaces = append(spaces, r.SpaceID)
		}
	}
	if len(waiting) == 0 {
		return out, nil
	}
	on, err := pageSwitches(ctx, q, compactStrings(spaces))
	if err != nil {
		return nil, err
	}
	if as.page != "" {
		on[as.page] = as.children
	}
	if len(on) == 0 {
		return out, nil
	}
	asked := make([]string, 0, len(waiting))
	for id := range waiting {
		asked = append(asked, id)
	}
	slices.Sort(asked)
	chains, err := pageChains(ctx, q, asked)
	if err != nil {
		return nil, err
	}
	for id := range coveredBy(chains, on) {
		out[id] = waiting[id]
	}
	return out, nil
}

// coveredBy gives the pages that a switch of on includes: their own, or one above
// with the pages below.
func coveredBy(chains []chainRow, on map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, c := range chains {
		if children, ok := on[c.ID]; ok && (children || c.ID == c.Leaf) {
			out[c.Leaf] = true
		}
	}
	return out
}

// Moving an existing page to where people without an account read it publishes
// it, so only a signed-in person does that, as with the switches.
var errPublicMove = fail(403, "session_required", "The new place can be read without sign-in. A signed-in person has to move the page there")

// openedPage is a page that a move made readable without an account.
type openedPage struct {
	ID    string `db:"id" json:"id"`
	Title string `db:"title" json:"title"`
}

// openedByMove says what a move of the page id, with ids from it downwards, to below
// parent in to opens to people without an account: whether any of them comes under a
// public switch that did not cover it, whatever its state, and which can be read at once.
func openedByMove(ctx context.Context, q *store.Q, from, to Space, parent *string, id string, ids []string) (opened bool, readable []openedPage, err error) {
	if from.PublicWiki {
		return false, nil, nil
	}
	public := to.PublicWiki
	if !public && parent != nil {
		on, err := pageSwitches(ctx, q, []string{to.ID})
		if err != nil {
			return false, nil, err
		}
		chain, err := pageChains(ctx, q, []string{*parent})
		if err != nil {
			return false, nil, err
		}
		public = slices.ContainsFunc(chain, func(c chainRow) bool { return on[c.ID] })
	}
	if !public {
		return false, nil, nil
	}
	on, err := pageSwitches(ctx, q, []string{from.ID})
	if err != nil {
		return false, nil, err
	}
	chains, err := pageChains(ctx, q, ids)
	if err != nil {
		return false, nil, err
	}
	covered := coveredBy(chains, on)
	// No switch of a page reaches past one in the trash, neither here nor there. That of a
	// whole wiki does.
	reached := map[string]bool{}
	for _, c := range chains {
		if to.PublicWiki || c.ID == id {
			reached[c.Leaf] = true
		}
	}
	private := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return covered[id] || !reached[id] })
	for chunk := range slices.Chunk(private, maxInQuery) {
		var rows []openedPage
		if err := q.SelectIn(ctx, &rows, `SELECT id, title FROM pages
			WHERE state = 'published' AND archived_at IS NULL AND deleted_at IS NULL AND id IN (?) ORDER BY id`, chunk); err != nil {
			return false, nil, err
		}
		readable = append(readable, rows...)
	}
	return len(private) > 0, readable, nil
}

// PagePublicInput is the public switch of one page.
type PagePublicInput struct {
	Public       bool `json:"public" doc:"Whether people without an account can read this page"`
	WithChildren bool `json:"with_children,omitempty" doc:"Whether the pages below it, also later ones, can be read with it"`
}

// PageSwitch is the public switch of a page that is on.
type PageSwitch struct {
	WithChildren bool `json:"with_children"`
}

// PageAbove names the page whose switch covers another one. Both are null when
// the caller cannot read it.
type PageAbove struct {
	ID    *string `json:"id"`
	Title *string `json:"title"`
}

// PageVisitors says whether people without an account can read a page, and why.
type PageVisitors struct {
	Readable bool        `json:"readable" doc:"People without an account can read it now"`
	Wiki     bool        `json:"wiki" doc:"The whole wiki is public"`
	Own      *PageSwitch `json:"own" doc:"The switch of this page. Null while it is off"`
	Above    *PageAbove  `json:"above" doc:"The nearest page above whose switch includes this one. Null without one"`
}

// pageVisitors fills PageVisitors for a member who reads the page.
func (s *Service) pageVisitors(ctx context.Context, q *store.Q, a Actor, sp Space, p Page) (PageVisitors, error) {
	out := PageVisitors{Wiki: sp.PublicWiki}
	on, err := pageSwitches(ctx, q, []string{sp.ID})
	if err != nil || (len(on) == 0 && !sp.PublicWiki) {
		return out, err
	}
	readable, err := visitorsRead(ctx, q, []string{p.ID}, asIf{})
	if err != nil {
		return out, err
	}
	_, out.Readable = readable[p.ID]
	if children, ok := on[p.ID]; ok {
		out.Own = &PageSwitch{WithChildren: children}
	}
	if len(on) == 0 || p.DeletedAt != nil {
		return out, nil
	}
	chain, err := pageChains(ctx, q, []string{p.ID})
	if err != nil {
		return out, err
	}
	parents := map[string]*string{}
	for _, c := range chain {
		parents[c.ID] = c.ParentID
	}
	// Each page is taken out once seen, so that a circle ends the walk.
	for next := p.ParentID; next != nil; {
		id := *next
		parent, ok := parents[id]
		if !ok {
			break
		}
		delete(parents, id)
		if on[id] {
			out.Above, err = s.pageAbove(ctx, q, a, sp, id)
			return out, err
		}
		next = parent
	}
	return out, nil
}

// pageAbove names a page only to who can read it.
func (s *Service) pageAbove(ctx context.Context, q *store.Q, a Actor, sp Space, id string) (*PageAbove, error) {
	var row struct {
		Title     string `db:"title"`
		State     string `db:"state"`
		DeletedAt *int64 `db:"deleted_at"`
	}
	if err := q.Get(ctx, &row, `SELECT title, state, deleted_at FROM pages WHERE id = ?`, id); err != nil {
		return nil, orNotFound(err)
	}
	// A page in the trash includes nothing.
	if row.DeletedAt != nil {
		return nil, nil
	}
	if row.State == "draft" && sp.access < canWrite {
		return &PageAbove{}, nil
	}
	if a.outsideConfined() {
		allowed, _, err := s.outsideAllowedPages(ctx, q, a)
		if err != nil {
			return nil, err
		}
		if !allowed[id] {
			return &PageAbove{}, nil
		}
	}
	return &PageAbove{ID: &id, Title: &row.Title}, nil
}

// markReadByVisitors fills what the pages of one wiki say about visitors.
func markReadByVisitors(ctx context.Context, q *store.Q, sp Space, pages []PageNode) error {
	on, err := pageSwitches(ctx, q, []string{sp.ID})
	if err != nil || (len(on) == 0 && !sp.PublicWiki) {
		return err
	}
	ids := make([]string, len(pages))
	at := make(map[string]int, len(pages))
	for i := range pages {
		ids[i] = pages[i].ID
		at[pages[i].ID] = i
	}
	readable, err := visitorsRead(ctx, q, ids, asIf{})
	if err != nil {
		return err
	}
	for i := range pages {
		_, pages[i].IsPublic = readable[pages[i].ID]
	}
	if len(on) == 0 {
		return nil
	}
	chains, err := pageChains(ctx, q, ids)
	if err != nil {
		return err
	}
	for id := range coveredBy(chains, on) {
		pages[at[id]].PublicBySwitch = pages[at[id]].IsPublic
	}
	for _, c := range chains {
		if on[c.ID] {
			pages[at[c.Leaf]].PublicBelow = true
		}
	}
	return nil
}

// SetPagePublic turns the public switch of one page on or off. Only a signed-in
// person who manages the wiki does it, as with the switch of the whole wiki.
func (s *Service) SetPagePublic(ctx context.Context, a Actor, id string, in PagePublicInput) (PageDetail, error) {
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		// The lock keeps the page from going to the trash in the meantime.
		p, sp, err := s.lockPage(ctx, q, a, id, canManage)
		if err == nil {
			err = maySwitchPublic(a)
		}
		if err != nil {
			return err
		}
		if p.DeletedAt != nil {
			return errPageDeleted
		}
		var was []bool
		if err := q.Select(ctx, &was, `SELECT with_children FROM page_public WHERE page_id = ?`, id); err != nil {
			return err
		}
		on := len(was) > 0
		if on == in.Public && (!on || was[0] == in.WithChildren) {
			return nil
		}
		if in.Public {
			err = q.Exec(ctx, `INSERT INTO page_public (page_id, with_children, updated_at) VALUES (?, ?, ?)
				ON CONFLICT (page_id) DO UPDATE SET with_children = excluded.with_children, updated_at = excluded.updated_at`,
				id, in.WithChildren, s.clock().UnixMilli())
		} else {
			err = q.Exec(ctx, `DELETE FROM page_public WHERE page_id = ?`, id)
		}
		if err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "page.public", "page", id, map[string]any{"from": on, "to": in.Public, "with_children": in.Public && in.WithChildren}); err != nil {
			return err
		}
		// Those who read the wiki see on its pages whether everybody can.
		return s.announce(ctx, q, a, Event{WorkspaceID: sp.WorkspaceID, ProjectID: sp.ProjectID, Kind: "space.updated"})
	})
	if err != nil {
		return PageDetail{}, err
	}
	return s.Page(ctx, a, id)
}

// forgetPageSwitches ends the public switch of pages that leave where somebody
// decided it, so that they never come back public by surprise.
func forgetPageSwitches(ctx context.Context, q *store.Q, ids []string) error {
	var f filter
	f.in("page_id", ids)
	return q.Exec(ctx, `DELETE FROM page_public WHERE `+f.String(), f.args...)
}

package service

import (
	"context"
	"errors"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
)

// What people say about a page: that they read it and it is right, or that another page
// took its place. docs/api.md, "Wiki", has the rules.

// Confirmation says who called a page right.
type Confirmation struct {
	By       *string `json:"by" doc:"Null when the account is gone"`
	At       int64   `json:"at"`
	Revision int64   `json:"revision" doc:"The version that was read"`
	Changed  bool    `json:"changed" doc:"Whether the title or text changed since. Ticked boxes do not count"`
}

// Replacement is the page to read instead. Both are null when the caller cannot read it.
type Replacement struct {
	ID    *string `json:"id"`
	Title *string `json:"title"`
}

// pageStates fills what nodes say about being confirmed and replaced, for the eyes of the
// caller. Every answer with pages goes through it.
func (s *Service) pageStates(ctx context.Context, q *store.Q, a Actor, nodes ...*PageNode) error {
	var next []string
	for _, n := range nodes {
		n.Confirmed, n.ReplacedBy = nil, nil
		n.SkillApproved = n.SkillLine != nil && n.SkillApprovedRevision != nil && *n.SkillApprovedRevision == n.Revision
		if n.ConfirmedAt != nil && n.ConfirmedRevision != nil {
			n.Confirmed = &Confirmation{By: n.ConfirmedBy, At: *n.ConfirmedAt, Revision: *n.ConfirmedRevision, Changed: n.Revision > *n.ConfirmedRevision}
		}
		if n.ReplacedByID != nil && !slices.Contains(next, *n.ReplacedByID) {
			next = append(next, *n.ReplacedByID)
		}
	}
	if len(next) == 0 {
		return nil
	}
	// A page in the trash is no place to go to. It counts again when it comes back.
	var there []string
	if err := q.SelectIn(ctx, &there, `SELECT id FROM pages WHERE deleted_at IS NULL AND brain_agent_id IS NULL AND id IN (?)`, next); err != nil {
		return err
	}
	f := filter{args: []any{a.UserID}}
	f.in("pg.id", next)
	f.add(pageVisible)
	if a.limited() {
		f.in("sp.project_id", a.Projects)
	}
	var readable []struct {
		ID    string `db:"id"`
		Title string `db:"title"`
	}
	if err := q.Select(ctx, &readable, `SELECT pg.id, pg.title FROM pages pg `+pageJoins+` WHERE `+f.String(), f.args...); err != nil {
		return err
	}
	found := map[string]Replacement{}
	for _, id := range there {
		found[id] = Replacement{}
	}
	for _, r := range readable {
		if _, ok := found[r.ID]; ok {
			found[r.ID] = Replacement{ID: &r.ID, Title: &r.Title}
		}
	}
	for _, n := range nodes {
		if r, ok := found[deref(n.ReplacedByID)]; ok {
			n.ReplacedBy = &r
		}
	}
	return nil
}

func nodesOf(pages []PageNode) []*PageNode {
	out := make([]*PageNode, len(pages))
	for i := range pages {
		out[i] = &pages[i]
	}
	return out
}

// replacedSQL is true for a page pg that another one replaces, as pageStates shows it.
const replacedSQL = `EXISTS (SELECT 1 FROM pages r WHERE r.id = pg.replaced_by AND r.deleted_at IS NULL)`

var (
	errPageChanged = fail(409, "stale", "The page has changed. Read it again")
	errNoReplacer  = invalid("Only a published page of the same workspace that you can read can replace this one")
	errReplaces    = invalid("This page already replaces that one")
)

// ownPage loads a page for what only somebody who is signed in may say about it. A key
// learns first whether there is such a page for it.
func (s *Service) ownPage(ctx context.Context, q *store.Q, a Actor, id string) (Page, Space, error) {
	p, sp, err := s.page(ctx, q, a, id, canWrite)
	if err == nil {
		err = a.Person()
	}
	return p, sp, err
}

// ConfirmPage says that the version is right. It is refused when it is not the present one.
func (s *Service) ConfirmPage(ctx context.Context, a Actor, id string, revision int64) (PageDetail, error) {
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		p, sp, err := s.ownPage(ctx, q, a, id)
		if err != nil {
			return err
		}
		if revision != p.Revision {
			return errPageChanged
		}
		if err := q.Exec(ctx, `UPDATE pages SET confirmed_at = ?, confirmed_by = ?, confirmed_revision = ? WHERE id = ?`,
			s.clock().UnixMilli(), a.UserID, revision, id); err != nil {
			return err
		}
		return s.record(ctx, q, a, pageEvent(sp, id, "page.updated").changed("confirmed", millis(p.ConfirmedRevision), millis(&revision)))
	})
	if err != nil {
		return PageDetail{}, err
	}
	return s.Page(ctx, a, id)
}

// UnconfirmPage takes the confirmation back, whoever gave it.
func (s *Service) UnconfirmPage(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		p, sp, err := s.ownPage(ctx, q, a, id)
		if err != nil || p.ConfirmedAt == nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE pages SET confirmed_at = NULL, confirmed_by = NULL, confirmed_revision = NULL WHERE id = ?`, id); err != nil {
			return err
		}
		return s.record(ctx, q, a, pageEvent(sp, id, "page.updated").changed("confirmed", millis(p.ConfirmedRevision), nil))
	})
}

// spaceOfReplacer finds the space to lock along with that of a page before another
// page can replace it. What is wrong with the other one is said by replacePage.
func spaceOfReplacer(ctx context.Context, q *store.Q, id, by string) (spaces []string, err error) {
	return spaces, q.Select(ctx, &spaces, `SELECT n.space_id FROM pages n JOIN spaces ns ON ns.id = n.space_id
		JOIN pages pg ON pg.id = ? JOIN spaces sp ON sp.id = pg.space_id WHERE n.id = ? AND ns.workspace_id = sp.workspace_id`, id, by)
}

// replacePage names the page to read instead of p, or none when by is empty. It says
// whether that is a change.
func (s *Service) replacePage(ctx context.Context, q *store.Q, a Actor, sp Space, p Page, by string) (bool, error) {
	if by == deref(p.ReplacedByID) {
		return false, nil
	}
	if by != "" {
		n, at, err := s.page(ctx, q, a, by, canRead)
		if errors.Is(err, errNotFound) || errors.Is(err, errForbidden) {
			return false, errNoReplacer
		}
		if err != nil {
			return false, err
		}
		if n.ID == p.ID || n.DeletedAt != nil || n.State != "published" || at.WorkspaceID != sp.WorkspaceID {
			return false, errNoReplacer
		}
		// UNION leaves out what is there already, so this ends in a circle too.
		var circle bool
		if err := q.Get(ctx, &circle, `WITH RECURSIVE later (id) AS (SELECT replaced_by FROM pages WHERE id = ?
			UNION SELECT pg.replaced_by FROM pages pg JOIN later l ON pg.id = l.id)
			SELECT EXISTS (SELECT 1 FROM later WHERE id = ?)`, by, p.ID); err != nil {
			return false, err
		}
		if circle {
			return false, errReplaces
		}
	}
	return true, q.Exec(ctx, `UPDATE pages SET replaced_by = ? WHERE id = ?`, optional(by), p.ID)
}

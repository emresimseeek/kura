package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

type Space struct {
	ID          string  `db:"id" json:"id"`
	WorkspaceID string  `db:"workspace_id" json:"workspace_id"`
	ProjectID   *string `db:"project_id" json:"project_id"`
	Name        string  `db:"name" json:"name"`
	CreatedAt   int64   `db:"created_at" json:"-"`
	UpdatedAt   int64   `db:"updated_at" json:"-"`
}

type PageNode struct {
	ID         string  `db:"id" json:"id"`
	SpaceID    string  `db:"space_id" json:"space_id"`
	ParentID   *string `db:"parent_id" json:"parent_id"`
	Title      string  `db:"title" json:"title"`
	Icon       string  `db:"icon" json:"icon"`
	State      string  `db:"state" json:"state" enum:"draft,published"`
	Rank       string  `db:"rank" json:"rank"`
	ArchivedAt *int64  `db:"archived_at" json:"archived_at"`
	UpdatedAt  int64   `db:"updated_at" json:"updated_at"`
}

// Page is a row of pages. The full answer of the API builds on it.
type Page struct {
	PageNode
	Body      string  `db:"body" json:"body"`
	Revision  int64   `db:"revision" json:"revision"`
	CreatedBy *string `db:"created_by" json:"created_by"`
	UpdatedBy *string `db:"updated_by" json:"updated_by"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
	DeletedAt *int64  `db:"deleted_at" json:"deleted_at"`
}

// PageRef names a page that is linked to an issue.
type PageRef struct {
	ID      string `db:"id" json:"id"`
	Title   string `db:"title" json:"title"`
	SpaceID string `db:"space_id" json:"space_id"`
	Origin  string `db:"origin" json:"origin" enum:"mention,manual,created_from"`
}

// space loads a space and checks access. The shared space of a workspace is
// out of reach for members and keys that are limited to projects.
func (s *Service) space(ctx context.Context, q *store.Q, a Actor, id string, need level) (Space, error) {
	var sp Space
	err := q.Get(ctx, &sp, `SELECT * FROM spaces WHERE id = ?`, id)
	if err != nil {
		return Space{}, orNotFound(err)
	}
	if sp.ProjectID != nil {
		_, err = s.project(ctx, q, a, *sp.ProjectID, need)
	} else {
		var limited bool
		if limited, err = s.limitedIn(ctx, q, a, sp.WorkspaceID); err == nil && limited {
			err = errNotFound
		}
		if err == nil {
			_, err = s.workspaceRole(ctx, q, a, sp.WorkspaceID, need)
		}
	}
	if err != nil {
		return Space{}, err
	}
	return sp, nil
}

// anyPage loads a page, also from the trash. A draft does not exist for people
// who cannot edit the wiki.
func (s *Service) anyPage(ctx context.Context, q *store.Q, a Actor, id string, need level) (Page, Space, error) {
	var spaceID string
	if err := q.Get(ctx, &spaceID, `SELECT space_id FROM pages WHERE id = ?`, id); err != nil {
		return Page{}, Space{}, orNotFound(err)
	}
	sp, err := s.space(ctx, q, a, spaceID, need)
	if err != nil {
		return Page{}, Space{}, err
	}
	if need > canRead {
		if err := q.Lock(ctx, "pages", id); err != nil {
			return Page{}, Space{}, err
		}
	}
	var p Page
	if err := q.Get(ctx, &p, `SELECT * FROM pages WHERE id = ?`, id); err != nil {
		return Page{}, Space{}, orNotFound(err)
	}
	if p.State == "draft" && need < canWrite {
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM pages pg `+pageJoins+` WHERE pg.id = ? AND `+pageVisible, a.UserID, id); err != nil {
			return Page{}, Space{}, err
		}
		if n == 0 {
			return Page{}, Space{}, errNotFound
		}
	}
	return p, sp, nil
}

// page loads a page and checks access. With canWrite the row is locked until
// the transaction ends, and pages in the trash are refused.
func (s *Service) page(ctx context.Context, q *store.Q, a Actor, id string, need level) (Page, Space, error) {
	p, sp, err := s.anyPage(ctx, q, a, id, need)
	if err == nil && need > canRead && p.DeletedAt != nil {
		err = fail(409, "deleted", "The page is in the trash. Restore it first")
	}
	return p, sp, err
}

// pageJoins and pageVisible limit pages pg to those a user can read, which
// leaves out drafts of a wiki they cannot edit. The joins take the user ID.
// Limited keys also need f.in("sp.project_id", a.Projects).
const (
	pageJoins = `JOIN spaces sp ON sp.id = pg.space_id
		JOIN workspace_members wm ON wm.workspace_id = sp.workspace_id AND wm.user_id = ?
		LEFT JOIN projects p ON p.id = sp.project_id
		LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id`
	pageVisible = levelSQL + ` >= CASE WHEN pg.state = 'draft' THEN 2 ELSE 1 END`
)

// issuePages lists the pages linked to an issue that the caller can read.
func (s *Service) issuePages(ctx context.Context, q *store.Q, a Actor, issueID string) ([]PageRef, error) {
	f := filter{args: []any{a.UserID}}
	f.add("pi.issue_id = ?", issueID)
	f.add("pg.deleted_at IS NULL")
	f.add(pageVisible)
	if a.limited() {
		f.in("sp.project_id", a.Projects)
	}
	var out []PageRef
	err := q.Select(ctx, &out, `SELECT pg.id, pg.title, pg.space_id, pi.origin FROM page_issues pi JOIN pages pg ON pg.id = pi.page_id `+pageJoins+
		` WHERE `+f.String()+` ORDER BY pg.title, pg.id`, f.args...)
	return orEmpty(out), err
}

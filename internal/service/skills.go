package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	brainMaxPromptSkills = 30
	brainMaxSkillLine    = 200
)

// SkillInput marks or updates a wiki page as a skill.
type SkillInput struct {
	Line string `json:"line" doc:"One line saying when an agent should open this page"`
}

// SkillPage describes a wiki page marked as a skill.
type SkillPage struct {
	PageID           string  `db:"id" json:"page_id"`
	SpaceID          string  `db:"space_id" json:"space_id"`
	ProjectID        *string `db:"project_id" json:"project_id"`
	Title            string  `db:"title" json:"title"`
	Line             string  `db:"skill_line" json:"line"`
	Revision         int64   `db:"revision" json:"revision"`
	ApprovedRevision *int64  `db:"skill_approved_revision" json:"approved_revision"`
	Approved         bool    `db:"-" json:"approved"`
	NeedsApproval    bool    `db:"-" json:"needs_approval"`
	UpdatedAt        int64   `db:"updated_at" json:"updated_at"`
}

// keepsSkillApproval reports whether a change by a leaves the approval of a skill standing:
// one of a person of the workspace, not one of an agent or an import.
func keepsSkillApproval(ctx context.Context, q *store.Q, a Actor, workspaceID string) (bool, error) {
	if a.Kind != "human" || a.Via == "import" || a.UserID == "" {
		return false, nil
	}
	var member bool
	err := q.Get(ctx, &member, `SELECT EXISTS (SELECT 1 FROM workspace_members WHERE workspace_id = ? AND user_id = ?)`, workspaceID, a.UserID)
	return member, err
}

// endSkillApprovals takes the approval from the skills among the pages, after a change of
// what an agent reads there or of which jobs are told of them. A new text needs no call: the
// approval holds for one revision.
func endSkillApprovals(ctx context.Context, q *store.Q, a Actor, workspaceID string, pageIDs ...string) error {
	if len(pageIDs) == 0 {
		return nil
	}
	if keeps, err := keepsSkillApproval(ctx, q, a, workspaceID); err != nil || keeps {
		return err
	}
	return dropSkillApprovals(ctx, q, pageIDs...)
}

// dropSkillApprovals takes the approval from the skills among the pages, whoever made the change.
func dropSkillApprovals(ctx context.Context, q *store.Q, pageIDs ...string) error {
	var f filter
	f.in("id", pageIDs)
	return q.Exec(ctx, `UPDATE pages SET skill_approved_revision = NULL WHERE skill_line IS NOT NULL AND `+f.String(), f.args...)
}

func (sk *SkillPage) fill() {
	sk.Approved = sk.ApprovedRevision != nil && *sk.ApprovedRevision == sk.Revision
	sk.NeedsApproval = !sk.Approved
}

// SetPageSkill marks a published wiki page as a skill with a one-line trigger.
// Only managers (browser session) may mark or update a skill, and doing so approves
// the current revision.
func (s *Service) SetPageSkill(ctx context.Context, a Actor, pageID string, in SkillInput) (SkillPage, error) {
	var out SkillPage
	if err := a.Person(); err != nil {
		return out, err
	}
	trigger, err := line("Skill line", in.Line, 1, brainMaxSkillLine)
	if err != nil {
		return out, err
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		p, sp, err := s.lockPage(ctx, q, a, pageID, canManage)
		if err != nil {
			return err
		}
		if p.DeletedAt != nil {
			return errPageDeleted
		}
		if p.Kind == pageKindHTML {
			return invalid("HTML pages cannot be marked as skills")
		}
		if p.ArchivedAt != nil {
			return fail(409, "archived", "Restore the page from the archive before marking it as a skill")
		}
		if p.State != "published" {
			return invalid("Only published wiki pages can be marked as skills")
		}
		rev := p.Revision
		if err := q.Exec(ctx, `UPDATE pages SET skill_line = ?, skill_approved_revision = ? WHERE id = ?`, trigger, rev, p.ID); err != nil {
			return err
		}
		out = SkillPage{
			PageID: p.ID, SpaceID: p.SpaceID, ProjectID: sp.ProjectID,
			Title: p.Title, Line: trigger, Revision: p.Revision,
			ApprovedRevision: &rev, UpdatedAt: p.UpdatedAt,
		}
		out.fill()
		return s.audit(ctx, q, a, "page.skill_set", "page", p.ID, map[string]any{"title": p.Title})
	})
	return out, err
}

// ClearPageSkill removes the skill marker from a wiki page. Only managers may do this.
func (s *Service) ClearPageSkill(ctx context.Context, a Actor, pageID string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		p, _, err := s.lockPage(ctx, q, a, pageID, canManage)
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE pages SET skill_line = NULL, skill_approved_revision = NULL WHERE id = ?`, p.ID); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "page.skill_cleared", "page", p.ID, map[string]any{"title": p.Title})
	})
}

// ApprovePageSkill approves the current revision of a skill page so jobs list it again.
// Only managers may approve a skill.
func (s *Service) ApprovePageSkill(ctx context.Context, a Actor, pageID string) (SkillPage, error) {
	var out SkillPage
	if err := a.Person(); err != nil {
		return out, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		p, sp, err := s.lockPage(ctx, q, a, pageID, canManage)
		if err != nil {
			return err
		}
		if p.DeletedAt != nil {
			return errPageDeleted
		}
		if p.Kind == pageKindHTML {
			return invalid("HTML pages cannot be marked as skills")
		}
		if p.SkillLine == nil || *p.SkillLine == "" {
			return fail(409, "wrong_state", "This page is not marked as a skill")
		}
		if p.State != "published" {
			return invalid("Only published wiki pages can be approved as skills")
		}
		rev := p.Revision
		if err := q.Exec(ctx, `UPDATE pages SET skill_approved_revision = ? WHERE id = ?`, rev, p.ID); err != nil {
			return err
		}
		out = SkillPage{
			PageID: p.ID, SpaceID: p.SpaceID, ProjectID: sp.ProjectID,
			Title: p.Title, Line: *p.SkillLine, Revision: p.Revision,
			ApprovedRevision: &rev, UpdatedAt: p.UpdatedAt,
		}
		out.fill()
		return s.audit(ctx, q, a, "page.skill_approved", "page", p.ID, map[string]any{"title": p.Title, "revision": rev})
	})
	return out, err
}

// ProjectSkills lists wiki pages marked as skills in a project's wiki (and the shared
// workspace wiki when the caller is not limited to projects).
func (s *Service) ProjectSkills(ctx context.Context, a Actor, projectID string) ([]SkillPage, error) {
	q := s.DB.Q()
	acc, err := s.anyProject(ctx, q, a, projectID, canRead)
	if err != nil {
		return nil, err
	}
	limited, err := s.limitedIn(ctx, q, a, acc.Project.WorkspaceID)
	if err != nil {
		return nil, err
	}
	f := filter{}
	f.add("pg.deleted_at IS NULL")
	f.add("pg.archived_at IS NULL")
	f.add("pg.state = 'published'")
	f.add("pg.skill_line IS NOT NULL AND pg.skill_line <> ''")
	f.add("NOT EXISTS (SELECT 1 FROM html_pages hp WHERE hp.page_id = pg.id)")
	if limited {
		f.add("sp.project_id = ?", projectID)
	} else {
		f.add("(sp.project_id = ? OR (sp.workspace_id = ? AND sp.project_id IS NULL))", projectID, acc.Project.WorkspaceID)
	}
	if err := s.outsidePageFilter(ctx, q, a, &f, "pg.id"); err != nil {
		return nil, err
	}
	out := []SkillPage{}
	if err := q.Select(ctx, &out, `SELECT pg.id, pg.space_id, sp.project_id, pg.title, pg.skill_line, pg.revision, pg.skill_approved_revision, pg.updated_at
		FROM pages pg JOIN spaces sp ON sp.id = pg.space_id
		WHERE `+f.String()+` ORDER BY LOWER(pg.title), pg.id`, f.args...); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].fill()
	}
	return out, nil
}

func promptSkillsForAgent(ctx context.Context, q *store.Q, agentID string, p Project) (string, error) {
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM users u
		JOIN workspace_members wm ON wm.workspace_id = ? AND wm.user_id IN (u.id, u.owner_id)
		WHERE u.id = ? AND wm.limited`, p.WorkspaceID, agentID); err != nil {
		return "", err
	}
	return promptSkillsBlock(ctx, q, p, n > 0)
}

func promptSkillsBlock(ctx context.Context, q *store.Q, p Project, limited bool) (string, error) {
	f := filter{}
	f.add("pg.deleted_at IS NULL")
	f.add("pg.archived_at IS NULL")
	f.add("pg.state = 'published'")
	f.add("pg.skill_line IS NOT NULL AND pg.skill_line <> ''")
	f.add("pg.skill_approved_revision IS NOT NULL AND pg.skill_approved_revision = pg.revision")
	// Its readers are sent on to another page.
	f.add("pg.replaced_by IS NULL")
	f.add("NOT EXISTS (SELECT 1 FROM html_pages hp WHERE hp.page_id = pg.id)")
	if limited {
		f.add("sp.project_id = ?", p.ID)
	} else {
		f.add("(sp.project_id = ? OR (sp.workspace_id = ? AND sp.project_id IS NULL))", p.ID, p.WorkspaceID)
	}
	var rows []struct {
		ID    string `db:"id"`
		Title string `db:"title"`
		Line  string `db:"skill_line"`
	}
	if err := q.Select(ctx, &rows, `SELECT pg.id, pg.title, pg.skill_line
		FROM pages pg JOIN spaces sp ON sp.id = pg.space_id
		WHERE `+f.String()+` ORDER BY LOWER(pg.title), pg.id LIMIT ?`, append(f.args, brainMaxPromptSkills+1)...); err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", nil
	}
	more := len(rows) > brainMaxPromptSkills
	if more {
		rows = rows[:brainMaxPromptSkills]
	}
	var b strings.Builder
	b.WriteString("Skills (open a page with get_page when it applies):\n")
	for _, r := range rows {
		title, _ := line("Title", r.Title, 0, 120)
		trigger, _ := line("Skill line", r.Line, 0, brainMaxSkillLine)
		fmt.Fprintf(&b, "- %s %s: %s\n", r.ID, title, trigger)
	}
	if more {
		b.WriteString("More skills exist; call search to find them.")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

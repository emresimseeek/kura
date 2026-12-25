package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/emresimseeek/kura/internal/leak"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	waitCauseLeak = "leak"
	waitCauseRepo = "repo"
)

// ProjectLeakAllow is one repository-relative path or glob pattern exempt from
// the runner secret, sensitive-file, and size guard for a project.
type ProjectLeakAllow struct {
	ID        string  `db:"id" json:"id"`
	ProjectID string  `db:"project_id" json:"project_id"`
	Pattern   string  `db:"pattern" json:"pattern"`
	CreatedBy *string `db:"created_by" json:"created_by"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
}

// ProjectLeakAllowInput adds one allowlist pattern to a project.
type ProjectLeakAllowInput struct {
	Pattern string `json:"pattern"`
}

// ListProjectLeakAllows returns the secret-guard allowlist patterns of a project.
func (s *Service) ListProjectLeakAllows(ctx context.Context, a Actor, projectID string) ([]ProjectLeakAllow, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canManage); err != nil {
		return nil, err
	}
	out := []ProjectLeakAllow{}
	err := q.Select(ctx, &out, `SELECT id, project_id, pattern, created_by, created_at FROM project_leak_allows WHERE project_id = ? ORDER BY pattern, id`, projectID)
	return out, err
}

// AddProjectLeakAllow allows a path or glob pattern through the runner secret guard for a project.
// Requires manage rights in a browser session.
func (s *Service) AddProjectLeakAllow(ctx context.Context, a Actor, projectID string, in ProjectLeakAllowInput) (ProjectLeakAllow, error) {
	var out ProjectLeakAllow
	if err := a.Person(); err != nil {
		return out, err
	}
	pat := strings.TrimSpace(strings.ReplaceAll(in.Pattern, "\\", "/"))
	if err := leak.CheckPattern(pat); err != nil {
		return out, invalid(err.Error())
	}
	now := s.clock().UnixMilli()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		if _, err := s.project(ctx, q, a, projectID, canManage); err != nil {
			return err
		}
		var count int64
		if err := q.Get(ctx, &count, `SELECT COUNT(*) FROM project_leak_allows WHERE project_id = ?`, projectID); err != nil {
			return err
		}
		if count >= leak.MaxAllowPatterns {
			return fail(http.StatusConflict, "limit_reached", "At most 100 secret-guard allowlist entries per project")
		}
		id := store.NewID()
		if err := q.Insert(ctx, "project_leak_allows", "id, project_id, pattern, created_by, created_at",
			id, projectID, pat, optional(a.UserID), now); err != nil {
			return orConflict(err, "This pattern is already allowed for this project")
		}
		out = ProjectLeakAllow{
			ID:        id,
			ProjectID: projectID,
			Pattern:   pat,
			CreatedBy: optional(a.UserID),
			CreatedAt: now,
		}
		return s.audit(ctx, q, a, "project_leak_allow.added", "project", projectID, map[string]any{"pattern": pat})
	})
	return out, err
}

// DeleteProjectLeakAllow removes one allowlist pattern from a project.
// Requires manage rights in a browser session.
func (s *Service) DeleteProjectLeakAllow(ctx context.Context, a Actor, projectID, allowID string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		if _, err := s.project(ctx, q, a, projectID, canManage); err != nil {
			return err
		}
		var pat string
		if err := q.Get(ctx, &pat, `SELECT pattern FROM project_leak_allows WHERE id = ? AND project_id = ?`, allowID, projectID); err != nil {
			return orNotFound(err)
		}
		if err := q.Exec(ctx, `DELETE FROM project_leak_allows WHERE id = ? AND project_id = ?`, allowID, projectID); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "project_leak_allow.deleted", "project", projectID, map[string]any{"pattern": pat})
	})
}

func handoffLeakAllows(ctx context.Context, q *store.Q, projectID string) ([]string, error) {
	var out []string
	if err := q.Select(ctx, &out, `SELECT pattern FROM project_leak_allows WHERE project_id = ? ORDER BY pattern, id`, projectID); err != nil {
		return nil, err
	}
	return out, nil
}

package service

import (
	"context"
	"net/http"
	"strings"
	"unicode"

	"github.com/emresimseeek/kura/internal/store"
)

const maxProjectRepoAddresses = 50

// ProjectRepoAddress links a repository address (owner/name or URL on any host)
// to a project for wake-hook matching without requiring a GitHub connection.
type ProjectRepoAddress struct {
	ID        string  `db:"id" json:"id"`
	ProjectID string  `db:"project_id" json:"project_id"`
	Address   string  `db:"address" json:"address"`
	CreatedBy *string `db:"created_by" json:"created_by"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
}

// ProjectRepoAddressInput adds one repository address to a project.
type ProjectRepoAddressInput struct {
	Address string `json:"address"`
}

func parseProjectRepoAddress(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", invalid("Enter a repository address such as owner/name or a URL")
	}
	if len(trimmed) > wakeMaxRepoLen {
		return "", invalid("The repository address is too long")
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", invalid("Enter a repository address such as owner/name or a URL")
		}
	}
	norm := normalizeWakeRepo(trimmed)
	if norm == "" {
		return "", invalid("Enter a repository address such as owner/name or a URL")
	}
	return norm, nil
}

// ListProjectRepoAddresses returns the configured repository addresses of a project.
func (s *Service) ListProjectRepoAddresses(ctx context.Context, a Actor, projectID string) ([]ProjectRepoAddress, error) {
	q := s.DB.Q()
	if _, err := s.anyProject(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	out := []ProjectRepoAddress{}
	err := q.Select(ctx, &out, `SELECT id, project_id, address, created_by, created_at
		FROM project_repo_addresses WHERE project_id = ? ORDER BY address, id`, projectID)
	return out, err
}

// AddProjectRepoAddress adds a normalized repository address to a project.
// Requires manage rights (API keys need manage level and write scope).
// Credentials in URLs are stripped before storage or logging.
func (s *Service) AddProjectRepoAddress(ctx context.Context, a Actor, projectID string, in ProjectRepoAddressInput) (ProjectRepoAddress, error) {
	var out ProjectRepoAddress
	now := s.clock().UnixMilli()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		need := canManage
		if a.KeyID != "" {
			need = canWrite
		}
		acc, err := s.project(ctx, q, a, projectID, need)
		if err != nil {
			return err
		}
		if acc.Level < canManage {
			return errForbidden
		}
		addr, err := parseProjectRepoAddress(in.Address)
		if err != nil {
			return err
		}
		var count int64
		if err := q.Get(ctx, &count, `SELECT COUNT(*) FROM project_repo_addresses WHERE project_id = ?`, projectID); err != nil {
			return err
		}
		if count >= maxProjectRepoAddresses {
			return fail(http.StatusConflict, "limit_reached", "At most 50 repository addresses per project")
		}
		id := store.NewID()
		if err := q.Insert(ctx, "project_repo_addresses", "id, project_id, address, created_by, created_at",
			id, projectID, addr, optional(a.UserID), now); err != nil {
			return orConflict(err, "This repository address is already listed for this project")
		}
		out = ProjectRepoAddress{
			ID:        id,
			ProjectID: projectID,
			Address:   addr,
			CreatedBy: optional(a.UserID),
			CreatedAt: now,
		}
		q.AfterCommit(func() {
			s.wake.signalAll()
		})
		return s.audit(ctx, q, a, "project_repo_address.added", "project", projectID, map[string]any{"address": addr})
	})
	return out, err
}

// DeleteProjectRepoAddress removes a configured repository address from a project.
// Requires manage rights (API keys need manage level, write scope, and delete scope).
func (s *Service) DeleteProjectRepoAddress(ctx context.Context, a Actor, projectID, addressID string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		need := canManage
		if a.KeyID != "" {
			need = canWrite
		}
		acc, err := s.project(ctx, q, a, projectID, need)
		if err != nil {
			return err
		}
		if acc.Level < canManage {
			return errForbidden
		}
		if err := a.mayDelete(); err != nil {
			return err
		}
		var addr string
		if err := q.Get(ctx, &addr, `SELECT address FROM project_repo_addresses WHERE id = ? AND project_id = ?`, addressID, projectID); err != nil {
			return orNotFound(err)
		}
		if err := q.Exec(ctx, `DELETE FROM project_repo_addresses WHERE id = ? AND project_id = ?`, addressID, projectID); err != nil {
			return err
		}
		q.AfterCommit(func() {
			s.wake.signalAll()
		})
		return s.audit(ctx, q, a, "project_repo_address.deleted", "project", projectID, map[string]any{"address": addr})
	})
}

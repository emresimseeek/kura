package service

import (
	"context"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	ScopeRead   = "read"
	ScopeWrite  = "write"
	ScopeDelete = "delete"
)

// Actor is who makes a request and how.
type Actor struct {
	UserID  string
	Name    string
	Kind    string
	IsAdmin bool
	// Via is web, api, mcp, import or system.
	Via string
	IP  string
	// Set for API keys only.
	KeyID  string
	Scopes []string
	// Limited keys work only on Projects, which can be empty.
	Limited  bool
	Projects []string
	// Set for browser sessions only.
	SessionID string
}

func (a Actor) allows(scope string) bool {
	return a.KeyID == "" || slices.Contains(a.Scopes, scope)
}

// limited reports whether the key works only on chosen projects.
func (a Actor) limited() bool { return a.KeyID != "" && a.Limited }

func (a Actor) reaches(projectID string) bool {
	return !a.limited() || slices.Contains(a.Projects, projectID)
}

// person rejects API keys, for account and administration actions.
func (a Actor) person() error {
	if a.UserID == "" {
		return errSignIn
	}
	if a.KeyID != "" {
		return fail(403, "session_required", "This needs a signed-in person, not an API key")
	}
	return nil
}

type level int

const (
	none level = iota
	canRead
	canWrite
	canManage
)

func (l level) String() string { return [...]string{"none", "read", "write", "manage"}[l] }

func workspaceLevel(role string) level {
	switch role {
	case "owner", "admin":
		return canManage
	case "member":
		return canWrite
	case "viewer":
		return canRead
	}
	return none
}

func scopeFor(need level) string {
	if need == canRead {
		return ScopeRead
	}
	return ScopeWrite
}

// workspaceRole returns the caller's role after checking the needed level.
func (s *Service) workspaceRole(ctx context.Context, q *store.Q, a Actor, workspaceID string, need level) (string, error) {
	if a.UserID == "" {
		return "", errSignIn
	}
	var role string
	err := q.Get(ctx, &role, `SELECT role FROM workspace_members WHERE workspace_id = ? AND user_id = ?`, workspaceID, a.UserID)
	if err != nil {
		return "", orNotFound(err)
	}
	if workspaceLevel(role) < need || !a.allows(scopeFor(need)) || (need > canRead && a.limited()) {
		return "", errForbidden
	}
	if need == canManage && a.KeyID != "" {
		return "", errForbidden
	}
	return role, nil
}

type projectAccess struct {
	Project Project
	Level   level
	// WorkspaceRole is the caller's role in the project's workspace.
	WorkspaceRole string
}

const levelSQL = `CASE
	WHEN wm.role IN ('owner', 'admin') THEN 3
	WHEN pm.role = 'lead' AND wm.role <> 'viewer' THEN 3
	WHEN p.visibility = 'private' AND pm.role IS NULL THEN 0
	WHEN pm.role = 'viewer' OR wm.role = 'viewer' THEN 1
	ELSE 2 END`

const projectJoins = `JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = ?
	LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id`

// project loads a project and checks access. Projects the caller cannot see
// are reported as missing.
func (s *Service) project(ctx context.Context, q *store.Q, a Actor, projectID string, need level) (projectAccess, error) {
	if a.UserID == "" {
		return projectAccess{}, errSignIn
	}
	var row struct {
		Project
		AccessLevel int    `db:"access_level"`
		WsRole      string `db:"ws_role"`
	}
	err := q.Get(ctx, &row, `SELECT p.*, `+levelSQL+` AS access_level, wm.role AS ws_role FROM projects p `+projectJoins+` WHERE p.id = ?`, a.UserID, projectID)
	if err != nil {
		return projectAccess{}, orNotFound(err)
	}
	got := level(row.AccessLevel)
	if got == none || !a.reaches(projectID) {
		return projectAccess{}, errNotFound
	}
	if got < need || !a.allows(scopeFor(need)) || (need == canManage && a.KeyID != "") {
		return projectAccess{}, errForbidden
	}
	if need == canWrite && row.ArchivedAt != nil {
		return projectAccess{}, fail(409, "archived", "The project is archived")
	}
	return projectAccess{Project: row.Project, Level: got, WorkspaceRole: row.WsRole}, nil
}

// visibleProjects lists the IDs of projects the caller can read.
func (s *Service) visibleProjects(ctx context.Context, q *store.Q, a Actor, workspaceID string) ([]string, error) {
	if a.UserID == "" {
		return nil, errSignIn
	}
	if !a.allows(ScopeRead) {
		return nil, errForbidden
	}
	var ids []string
	err := q.Select(ctx, &ids, `SELECT p.id FROM projects p `+projectJoins+` WHERE p.workspace_id = ? AND `+levelSQL+` > 0`, a.UserID, workspaceID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ids, func(id string) bool { return !a.reaches(id) }), nil
}

// audience returns the users who may see a project, or the whole workspace
// when projectID is empty.
func (s *Service) audience(ctx context.Context, q *store.Q, workspaceID, projectID string) (map[string]bool, error) {
	var ids []string
	var err error
	if projectID == "" {
		err = q.Select(ctx, &ids, `SELECT user_id FROM workspace_members WHERE workspace_id = ?`, workspaceID)
	} else {
		err = q.Select(ctx, &ids, `SELECT wm.user_id FROM projects p JOIN workspace_members wm ON wm.workspace_id = p.workspace_id
			LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id
			WHERE p.id = ? AND `+levelSQL+` > 0`, projectID)
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

// container is where a comment, file, label or watcher belongs.
type container struct {
	WorkspaceID string
	ProjectID   string
	IssueID     *string
	PageID      *string
	Title       string
}

// target resolves an issue or page and checks access to it.
func (s *Service) target(ctx context.Context, q *store.Q, a Actor, issueID, pageID string, need level) (container, error) {
	switch {
	case issueID != "" && pageID == "":
		is, acc, err := s.issue(ctx, q, a, issueID, need)
		if err != nil {
			return container{}, err
		}
		return container{acc.Project.WorkspaceID, is.ProjectID, &is.ID, nil, is.Title}, nil
	case pageID != "" && issueID == "":
		p, sp, err := s.page(ctx, q, a, pageID, need)
		if err != nil {
			return container{}, err
		}
		return container{sp.WorkspaceID, deref(sp.ProjectID), nil, &p.ID, p.Title}, nil
	}
	return container{}, invalid("Give either an issue or a page")
}

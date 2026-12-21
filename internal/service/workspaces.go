package service

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

type Workspace struct {
	ID          string  `db:"id" json:"id"`
	Slug        string  `db:"slug" json:"slug"`
	Name        string  `db:"name" json:"name"`
	Description string  `db:"description" json:"description"`
	LogoFileID  *string `db:"logo_file_id" json:"-"`
	Role        string  `db:"role" json:"role" enum:"owner,admin,member,viewer"`
	CreatedAt   int64   `db:"created_at" json:"created_at"`
	UpdatedAt   int64   `db:"updated_at" json:"updated_at"`
}

type Member struct {
	User       User     `db:"user" json:"user"`
	Role       string   `db:"role" json:"role" enum:"owner,admin,member,viewer"`
	Limited    bool     `db:"limited" json:"limited"`
	ProjectIDs []string `db:"-" json:"project_ids"`
	JoinedAt   int64    `db:"joined_at" json:"joined_at"`
}

type Invitation struct {
	ID          string   `db:"id" json:"id"`
	WorkspaceID string   `db:"workspace_id" json:"-"`
	Email       string   `db:"email" json:"email"`
	Role        string   `db:"role" json:"role" enum:"admin,member,viewer"`
	Limited     bool     `db:"-" json:"limited"`
	ProjectIDs  []string `db:"-" json:"project_ids"`
	ProjectsRaw *string  `db:"project_ids" json:"-"`
	TokenHash   string   `db:"token_hash" json:"-"`
	InvitedBy   *string  `db:"invited_by" json:"invited_by"`
	ExpiresAt   int64    `db:"expires_at" json:"expires_at"`
	AcceptedAt  *int64   `db:"accepted_at" json:"-"`
	CreatedAt   int64    `db:"created_at" json:"created_at"`
}

const invitationLifetime = 14 * 24 * time.Hour

// slugify makes a URL part from a name.
func slugify(name string) string {
	slug := strings.ReplaceAll(store.Normalize(name), " ", "-")
	slug = strings.Map(func(r rune) rune {
		if r == '-' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, slug)
	return strings.Trim(slug[:min(len(slug), 40)], "-")
}

// unique returns base, or base with a number, whichever taken does not report.
func unique(base string, taken []string) string {
	used := make(map[string]bool, len(taken))
	for _, t := range taken {
		used[t] = true
	}
	name := base
	for n := 2; used[name]; n++ {
		name = base + strconv.Itoa(n)
	}
	return name
}

var defaultLabels = [][2]string{{"Design", "purple"}, {"Frontend", "blue"}, {"Backend", "green"}, {"Documentation", "teal"}, {"Security", "red"}}

func createWorkspace(ctx context.Context, q *store.Q, ownerID, name string) (Workspace, error) {
	now := store.Now()
	w := Workspace{ID: store.NewID(), Role: "owner", CreatedAt: now, UpdatedAt: now}
	var err error
	if w.Name, err = text("Workspace name", name, 1, 80); err != nil {
		return w, err
	}
	base := firstNonEmpty(slugify(w.Name), "workspace")
	var taken []string
	if err := q.Select(ctx, &taken, `SELECT slug FROM workspaces WHERE slug LIKE ?`, base+"%"); err != nil {
		return w, err
	}
	w.Slug = unique(base, taken)
	if err := q.Insert(ctx, "workspaces", "id, slug, name, created_at, updated_at", w.ID, w.Slug, w.Name, now, now); err != nil {
		return w, orConflict(err, "This address is already in use")
	}
	if err := q.Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", w.ID, ownerID, w.Role, now); err != nil {
		return w, err
	}
	if err := q.Insert(ctx, "spaces", "id, workspace_id, name, created_at, updated_at", store.NewID(), w.ID, w.Name, now, now); err != nil {
		return w, err
	}
	for _, l := range defaultLabels {
		if err := q.Insert(ctx, "labels", "id, workspace_id, name, color", store.NewID(), w.ID, l[0], l[1]); err != nil {
			return w, err
		}
	}
	rank := ""
	for _, t := range defaultTemplates {
		if rank, err = store.RankBetween(rank, ""); err != nil {
			return w, err
		}
		if err := q.Insert(ctx, "page_templates", "id, workspace_id, name, icon, body, rank, created_by, created_at, updated_at",
			store.NewID(), w.ID, t.name, t.icon, t.body, rank, ownerID, now, now); err != nil {
			return w, err
		}
	}
	return w, nil
}

// WorkspaceInput creates or changes a workspace.
type WorkspaceInput struct {
	Name        *string `json:"name,omitempty"`
	Slug        *string `json:"slug,omitempty"`
	Description *string `json:"description,omitempty"`
}

func (in WorkspaceInput) apply(w *Workspace) (err error) {
	if in.Name != nil {
		if w.Name, err = text("Workspace name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Slug != nil {
		if *in.Slug == "" || slugify(*in.Slug) != *in.Slug {
			return invalid("The address may contain only lowercase letters, digits and dashes")
		}
		w.Slug = *in.Slug
	}
	if in.Description != nil {
		w.Description, err = text("Description", *in.Description, 0, 2000)
	}
	return err
}

func saveWorkspace(ctx context.Context, q *store.Q, w *Workspace) error {
	w.UpdatedAt = store.Now()
	return orConflict(q.Exec(ctx, `UPDATE workspaces SET name = ?, slug = ?, description = ?, updated_at = ? WHERE id = ?`,
		w.Name, w.Slug, w.Description, w.UpdatedAt, w.ID), "This address is already in use")
}

func (s *Service) CreateWorkspace(ctx context.Context, a Actor, in WorkspaceInput) (Workspace, error) {
	if err := a.Person(); err != nil {
		return Workspace{}, err
	}
	var w Workspace
	err := s.DB.Tx(ctx, func(q *store.Q) (err error) {
		if w, err = createWorkspace(ctx, q, a.UserID, deref(in.Name)); err != nil {
			return err
		}
		if in.Slug != nil && *in.Slug == "" {
			in.Slug = nil
		}
		if err := in.apply(&w); err != nil {
			return err
		}
		if err := saveWorkspace(ctx, q, &w); err != nil {
			return err
		}
		return s.record(ctx, q, a, Event{WorkspaceID: w.ID, Kind: "workspace.created"})
	})
	return w, err
}

const workspaceSQL = `SELECT w.*, wm.role FROM workspaces w JOIN workspace_members wm ON wm.workspace_id = w.id WHERE wm.user_id = ?`

func (s *Service) Workspaces(ctx context.Context, a Actor) ([]Workspace, error) {
	if a.UserID == "" {
		return nil, errSignIn
	}
	f := filter{args: []any{a.UserID}}
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	query := workspaceSQL
	if a.limited() {
		query += ` AND w.id IN (SELECT p.workspace_id FROM projects p WHERE ` + f.String() + `)`
	}
	var out []Workspace
	err := s.DB.Q().Select(ctx, &out, query+` ORDER BY w.name, w.id`, f.args...)
	return orEmpty(out), err
}

// workspace loads a workspace and checks access to it.
func (s *Service) workspace(ctx context.Context, q *store.Q, a Actor, id string, need level) (Workspace, error) {
	var w Workspace
	if _, err := s.workspaceRole(ctx, q, a, id, need); err != nil {
		return w, err
	}
	err := q.Get(ctx, &w, workspaceSQL+` AND w.id = ?`, a.UserID, id)
	return w, err
}

func (s *Service) UpdateWorkspace(ctx context.Context, a Actor, id string, in WorkspaceInput) (Workspace, error) {
	var w Workspace
	err := s.DB.Tx(ctx, func(q *store.Q) (err error) {
		if w, err = s.workspace(ctx, q, a, id, canManage); err != nil {
			return err
		}
		if err := in.apply(&w); err != nil {
			return err
		}
		if err := saveWorkspace(ctx, q, &w); err != nil {
			return err
		}
		return s.record(ctx, q, a, Event{WorkspaceID: id, Kind: "workspace.updated"})
	})
	return w, err
}

func (s *Service) DeleteWorkspace(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		w, err := s.workspace(ctx, q, a, id, canManage)
		if err != nil {
			return err
		}
		if w.Role != "owner" {
			return errForbidden
		}
		// Announced before the delete, while the members are still known.
		if err := s.announce(ctx, q, a, Event{WorkspaceID: id, Kind: "workspace.deleted"}); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM workspaces WHERE id = ?`, id); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "workspace.deleted", "workspace", id, map[string]any{"name": w.Name})
	})
}

// Members and agents

const memberSQL = `SELECT u.id AS "user.id", u.kind AS "user.kind", u.owner_id AS "user.owner_id", u.email AS "user.email", u.name AS "user.name",
	u.avatar_file_id AS "user.avatar_file_id", u.locale AS "user.locale", u.time_zone AS "user.time_zone", u.is_admin AS "user.is_admin", u.disabled_at AS "user.disabled_at",
	u.created_at AS "user.created_at", u.updated_at AS "user.updated_at", wm.role, wm.limited, wm.joined_at
	FROM workspace_members wm JOIN users u ON u.id = wm.user_id WHERE wm.workspace_id = ?`

func (s *Service) Members(ctx context.Context, a Actor, workspaceID string) ([]Member, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	var out []Member
	err := q.Select(ctx, &out, memberSQL+` ORDER BY u.name, u.id`, workspaceID)
	return orEmpty(out), err
}

// memberForChange loads a member that the caller wants to change or remove and
// checks the rules about owners. Only owners may touch owners, and one must
// always remain.
func (s *Service) memberForChange(ctx context.Context, q *store.Q, workspaceID, callerRole, userID, newRole string) (Member, error) {
	var m Member
	if err := q.Lock(ctx, "workspaces", workspaceID); err != nil {
		return m, err
	}
	if err := q.Get(ctx, &m, memberSQL+` AND u.id = ?`, workspaceID, userID); err != nil {
		return m, orNotFound(err)
	}
	if (m.Role == "owner" || newRole == "owner") && callerRole != "owner" {
		return m, fail(403, "forbidden", "Only an owner can change owners")
	}
	if m.Role == "owner" && newRole != "owner" {
		var owners int
		if err := q.Get(ctx, &owners, `SELECT COUNT(*) FROM workspace_members WHERE workspace_id = ? AND role = 'owner'`, workspaceID); err != nil {
			return m, err
		}
		if owners < 2 {
			return m, fail(409, "last_owner", "A workspace needs at least one owner")
		}
	}
	return m, nil
}

func (s *Service) SetMemberRole(ctx context.Context, a Actor, workspaceID, userID, role string) (Member, error) {
	var m Member
	if !oneOf(role, "owner", "admin", "member", "viewer") {
		return m, invalid("Unknown role")
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		caller, err := s.workspaceRole(ctx, q, a, workspaceID, canManage)
		if err != nil {
			return err
		}
		if m, err = s.memberForChange(ctx, q, workspaceID, caller, userID, role); err != nil {
			return err
		}
		if m.User.Kind == "agent" && workspaceLevel(role) == canManage {
			return invalid("An agent can be a member or a viewer")
		}
		before := m.Role
		if err := q.Exec(ctx, `UPDATE workspace_members SET role = ? WHERE workspace_id = ? AND user_id = ?`, role, workspaceID, userID); err != nil {
			return err
		}
		// Agents must not keep rights that their owner has lost.
		if role == "viewer" {
			if err := q.Exec(ctx, `UPDATE workspace_members SET role = 'viewer' WHERE workspace_id = ? AND user_id IN (SELECT id FROM users WHERE owner_id = ?)`, workspaceID, userID); err != nil {
				return err
			}
		}
		m.Role = role
		if err := s.audit(ctx, q, a, "member.role", "user", userID, map[string]any{"workspace_id": workspaceID, "from": before, "to": role}); err != nil {
			return err
		}
		return s.record(ctx, q, a, Event{WorkspaceID: workspaceID, Kind: "member.updated"}.changed("role", &before, &role))
	})
	return m, err
}

// RemoveMember removes someone and the agents they own. Anyone may leave, and
// an agent may be removed by its owner.
func (s *Service) RemoveMember(ctx context.Context, a Actor, workspaceID, userID string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := a.Person(); err != nil {
			return err
		}
		caller, err := s.workspaceRole(ctx, q, a, workspaceID, canRead)
		if err != nil {
			return err
		}
		if m, err := s.memberForChange(ctx, q, workspaceID, caller, userID, ""); err != nil {
			return err
		} else if userID != a.UserID && deref(m.User.OwnerID) != a.UserID && workspaceLevel(caller) < canManage {
			return errForbidden
		}
		var gone []string
		if err := q.Select(ctx, &gone, `SELECT user_id FROM workspace_members WHERE workspace_id = ? AND user_id IN (SELECT id FROM users WHERE id = ? OR owner_id = ?)`,
			workspaceID, userID, userID); err != nil {
			return err
		}
		for _, id := range gone {
			for _, query := range []string{
				`DELETE FROM project_members WHERE user_id = ? AND project_id IN (SELECT id FROM projects WHERE workspace_id = ?)`,
				`DELETE FROM watchers WHERE user_id = ? AND issue_id IN (SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id WHERE p.workspace_id = ?)`,
				`DELETE FROM watchers WHERE user_id = ? AND page_id IN (SELECT pg.id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE sp.workspace_id = ?)`,
				`DELETE FROM workspace_members WHERE user_id = ? AND workspace_id = ?`,
			} {
				if err := q.Exec(ctx, query, id, workspaceID); err != nil {
					return err
				}
			}
			q.AfterCommit(func() { s.Live.Disconnect(id) })
		}
		if err := s.audit(ctx, q, a, "member.removed", "user", userID, map[string]any{"workspace_id": workspaceID}); err != nil {
			return err
		}
		return s.record(ctx, q, a, Event{WorkspaceID: workspaceID, Kind: "member.deleted", OldValue: &userID})
	})
}

// CreateAgent adds an agent that belongs to the caller.
func (s *Service) CreateAgent(ctx context.Context, a Actor, workspaceID, name string) (Member, error) {
	var m Member
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := a.Person(); err != nil {
			return err
		}
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite); err != nil {
			return err
		}
		name, err := text("Name", name, 1, 80)
		if err != nil {
			return err
		}
		id, now := store.NewID(), store.Now()
		if err := q.Insert(ctx, "users", "id, kind, owner_id, name, created_at, updated_at", id, "agent", a.UserID, name, now, now); err != nil {
			return err
		}
		if err := q.Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", workspaceID, id, "member", now); err != nil {
			return err
		}
		if err := q.Get(ctx, &m, memberSQL+` AND u.id = ?`, workspaceID, id); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "agent.created", "user", id, map[string]any{"workspace_id": workspaceID, "name": name}); err != nil {
			return err
		}
		return s.record(ctx, q, a, Event{WorkspaceID: workspaceID, Kind: "member.created", NewValue: &id})
	})
	return m, err
}

func (s *Service) RenameAgent(ctx context.Context, a Actor, id, name string) (User, error) {
	var u User
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.managedUser(ctx, q, a, id); err != nil {
			return err
		}
		if id == "" || id == a.UserID {
			return errNotFound
		}
		name, err := text("Name", name, 1, 80)
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE users SET name = ?, updated_at = ? WHERE id = ?`, name, store.Now(), id); err != nil {
			return err
		}
		return q.Get(ctx, &u, `SELECT * FROM users WHERE id = ?`, id)
	})
	return u, err
}

// Invitations

func (s *Service) Invitations(ctx context.Context, a Actor, workspaceID string) ([]Invitation, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canManage); err != nil {
		return nil, err
	}
	var out []Invitation
	err := q.Select(ctx, &out, `SELECT * FROM invitations WHERE workspace_id = ? AND accepted_at IS NULL AND expires_at > ? ORDER BY id DESC`, workspaceID, store.Now())
	return orEmpty(out), err
}

// Invite returns the invitation and its link. The link is not stored, so it can
// be shown only once. A new invitation replaces an open one for the same address.
func (s *Service) Invite(ctx context.Context, a Actor, workspaceID, email, role string) (Invitation, string, error) {
	now := store.Now()
	inv := Invitation{ID: store.NewID(), WorkspaceID: workspaceID, Role: role, InvitedBy: &a.UserID, ExpiresAt: now + invitationLifetime.Milliseconds(), CreatedAt: now}
	token := randomToken("")
	link := s.Cfg.BaseURL + "/invite/" + url.PathEscape(token)
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		w, err := s.workspace(ctx, q, a, workspaceID, canManage)
		if err != nil {
			return err
		}
		if !oneOf(role, "admin", "member", "viewer") {
			return invalid("Unknown role")
		}
		if inv.Email, err = normalEmail(email); err != nil {
			return err
		}
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM workspace_members wm JOIN users u ON u.id = wm.user_id WHERE wm.workspace_id = ? AND u.email = ?`, workspaceID, inv.Email); err != nil {
			return err
		}
		if n > 0 {
			return fail(409, "exists", "This person is already a member")
		}
		if err := q.Exec(ctx, `DELETE FROM invitations WHERE workspace_id = ? AND email = ? AND accepted_at IS NULL`, workspaceID, inv.Email); err != nil {
			return err
		}
		if err := q.Insert(ctx, "invitations", "id, workspace_id, email, role, token_hash, invited_by, expires_at, created_at",
			inv.ID, workspaceID, inv.Email, role, hashToken(token), a.UserID, inv.ExpiresAt, now); err != nil {
			return err
		}
		if s.Cfg.SMTPURL != "" {
			if err := s.enqueue(ctx, q, "mail", Mail{To: inv.Email, Subject: a.Name + " invited you to " + w.Name,
				Text: "Open this link to join " + w.Name + " on Kura:\n\n" + link + "\n\nIt works for two weeks.\n"}); err != nil {
				return err
			}
		}
		return s.audit(ctx, q, a, "invitation.created", "invitation", inv.ID, map[string]any{"workspace_id": workspaceID, "email": inv.Email, "role": role})
	})
	return inv, link, err
}

func (s *Service) DeleteInvitation(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var workspaceID string
		if err := q.Get(ctx, &workspaceID, `SELECT workspace_id FROM invitations WHERE id = ? AND accepted_at IS NULL`, id); err != nil {
			return orNotFound(err)
		}
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canManage); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM invitations WHERE id = ?`, id)
	})
}

// openInvitation finds an invitation that can still be accepted.
func openInvitation(ctx context.Context, q *store.Q, token string) (Invitation, error) {
	var inv Invitation
	err := q.Get(ctx, &inv, `SELECT * FROM invitations WHERE token_hash = ? AND accepted_at IS NULL AND expires_at > ?`, hashToken(token), store.Now())
	if store.NotFound(err) {
		return inv, fail(410, "expired", "This invitation has expired or was already used. Ask for a new one")
	}
	return inv, err
}

type InvitationInfo struct {
	WorkspaceName string `db:"workspace_name" json:"workspace_name"`
	Email         string `db:"email" json:"email"`
	Role          string `db:"role" json:"role" enum:"admin,member,viewer"`
	HasAccount    bool   `db:"has_account" json:"has_account"`
}

// InvitationInfo shows an invitation to whoever holds its link.
func (s *Service) InvitationInfo(ctx context.Context, token string) (InvitationInfo, error) {
	q := s.DB.Q()
	inv, err := openInvitation(ctx, q, token)
	if err != nil {
		return InvitationInfo{}, err
	}
	out := InvitationInfo{Email: inv.Email, Role: inv.Role}
	err = q.Get(ctx, &out, `SELECT name AS workspace_name, EXISTS (SELECT 1 FROM users WHERE email = ?) AS has_account FROM workspaces WHERE id = ?`, inv.Email, inv.WorkspaceID)
	return out, err
}

func (s *Service) AcceptInvitation(ctx context.Context, a Actor, token string) (Workspace, error) {
	var w Workspace
	if err := a.Person(); err != nil {
		return w, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		inv, err := openInvitation(ctx, q, token)
		if err != nil {
			return err
		}
		var email string
		if err := q.Get(ctx, &email, `SELECT email FROM users WHERE id = ?`, a.UserID); err != nil {
			return err
		}
		if !strings.EqualFold(email, inv.Email) {
			return fail(403, "wrong_email", "The invitation was sent to another email address")
		}
		if err := s.joinWorkspace(ctx, q, inv, a.UserID); err != nil {
			return err
		}
		return q.Get(ctx, &w, workspaceSQL+` AND w.id = ?`, a.UserID, inv.WorkspaceID)
	})
	return w, err
}

// joinWorkspace uses up an invitation.
func (s *Service) joinWorkspace(ctx context.Context, q *store.Q, inv Invitation, userID string) error {
	n, err := q.ExecN(ctx, `UPDATE invitations SET accepted_at = ? WHERE id = ? AND accepted_at IS NULL`, store.Now(), inv.ID)
	if err != nil {
		return err
	}
	if n == 0 {
		return fail(410, "expired", "This invitation has expired or was already used. Ask for a new one")
	}
	if err := q.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		inv.WorkspaceID, userID, inv.Role, store.Now()); err != nil {
		return err
	}
	return s.record(ctx, q, Actor{UserID: userID, Via: "web"}, Event{WorkspaceID: inv.WorkspaceID, Kind: "member.created", NewValue: &userID})
}

var defaultTemplates = []struct{ name, icon, body string }{
	{"Spec", "file-text", `## Problem

What is wrong or missing today, and for whom?

## Goals

- 

## Not included

- 

## Solution

How it works, from the point of view of the person using it.

## Open questions

| Question | Owner | Answer |
| --- | --- | --- |
|  |  |  |

## Done when

- [ ] 
`},
	{"Decision", "scale", `**Status:** proposed

**Date:** 

**Decided by:** 

## Context

What forces us to decide, and what limits the choice?

## Options

### Option 1

- For: 
- Against: 

### Option 2

- For: 
- Against: 

## Decision

We will ...

## Consequences

What becomes easier, what becomes harder, and when to look at this again.
`},
	{"Runbook", "wrench", `## When to use this

The alert, symptom or request that brings you here.

## Before you start

- Access needed: 
- Who to tell: 

## Steps

1. 
2. 
3. 

## Check that it worked

- [ ] 

## Undo

How to go back if a step fails.

## Who to ask

Name the people who know this system.
`},
	{"Meeting notes", "users", `**Date:** 

**People:** 

## Agenda

1. 

## Notes

- 

## Decisions

- 

## Actions

- [ ] Task, owner, date
`},
}

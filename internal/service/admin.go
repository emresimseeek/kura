package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/store"
)

// admin rejects everyone but administrators in a browser session.
func (a Actor) admin() error {
	if err := a.Person(); err != nil {
		return err
	}
	if !a.IsAdmin {
		return errForbidden
	}
	return nil
}

// adminTx runs a change that only administrators can make.
func (s *Service) adminTx(ctx context.Context, a Actor, fn func(q *store.Q) error) error {
	if err := a.admin(); err != nil {
		return err
	}
	return s.DB.Tx(ctx, fn)
}

type Overview struct {
	Users      int   `db:"users" json:"users"`
	Agents     int   `db:"agents" json:"agents"`
	Workspaces int   `db:"workspaces" json:"workspaces"`
	Projects   int   `db:"projects" json:"projects"`
	Issues     int   `db:"issues" json:"issues"`
	Pages      int   `db:"pages" json:"pages"`
	FilesBytes int64 `db:"files_bytes" json:"files_bytes"`
}

// Files with the same content are stored once.
const filesBytes = `(SELECT CAST(COALESCE(SUM(b.size), 0) AS BIGINT) FROM (SELECT MAX(size) AS size FROM files GROUP BY sha256) b)`

func (s *Service) Overview(ctx context.Context, a Actor) (Overview, error) {
	var out Overview
	if err := a.admin(); err != nil {
		return out, err
	}
	err := s.DB.Q().Get(ctx, &out, `SELECT (SELECT COUNT(*) FROM users WHERE kind = 'human') AS users, (SELECT COUNT(*) FROM users u WHERE u.kind = 'agent' AND `+isUsed+`) AS agents,
		(SELECT COUNT(*) FROM workspaces) AS workspaces, (SELECT COUNT(*) FROM projects) AS projects,
		(SELECT COUNT(*) FROM issues WHERE deleted_at IS NULL) AS issues, (SELECT COUNT(*) FROM pages WHERE deleted_at IS NULL) AS pages,
		`+filesBytes+` AS files_bytes`)
	return out, err
}

// Users

type AdminUser struct {
	User
	LastSeenAt    *int64   `db:"last_seen_at" json:"last_seen_at"`
	HasPassword   bool     `db:"has_password" json:"has_password"`
	TwoFactor     bool     `db:"two_factor" json:"two_factor"`
	Providers     []string `db:"-" json:"providers"`
	EmailVerified bool     `db:"-" json:"email_verified"`
}

func (s *Service) adminUsers(ctx context.Context, q *store.Q, where string, args ...any) ([]AdminUser, error) {
	var rows []struct {
		AdminUser
		OwnerName *string `db:"owner_name"`
	}
	if err := q.Select(ctx, &rows, `SELECT u.*, CASE WHEN u.kind = 'agent' THEN o.name END AS owner_name,
		COALESCE((SELECT MAX(last_seen_at) FROM sessions WHERE user_id = u.id), (SELECT MAX(last_used_at) FROM api_keys WHERE user_id = u.id)) AS last_seen_at,
		EXISTS (SELECT 1 FROM passwords WHERE user_id = u.id) AS has_password,
		EXISTS (SELECT 1 FROM two_factor WHERE user_id = u.id AND confirmed_at IS NOT NULL) AS two_factor
		FROM users u LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users o ON u.kind = 'agent' AND o.id = COALESCE(u.owner_id, m.owner_id)
		WHERE `+where+` ORDER BY LOWER(u.name), u.id`, args...); err != nil {
		return nil, err
	}
	out := make([]AdminUser, len(rows))
	for i := range rows {
		out[i] = rows[i].AdminUser
		out[i].OwnerName = rows[i].OwnerName
	}
	id := ""
	if len(out) == 1 {
		id = out[0].ID
	}
	linked, err := s.providersOf(ctx, q, id)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].EmailVerified, out[i].Providers = out[i].VerifiedAt != nil, orEmpty(linked[out[i].ID])
	}
	return orEmpty(out), nil
}

func (s *Service) adminUser(ctx context.Context, q *store.Q, id string) (AdminUser, error) {
	users, err := s.adminUsers(ctx, q, "u.id = ?", id)
	if err != nil {
		return AdminUser{}, err
	}
	if len(users) == 0 {
		return AdminUser{}, errNotFound
	}
	return users[0], nil
}

// isUsed leaves out the names that no program uses any more, after a merge for example.
// They are only there for the history.
const isUsed = `(u.program_of IS NULL OR EXISTS (SELECT 1 FROM agent_programs ap WHERE ap.user_id = u.id))`

// AdminUsers lists people and agents whose name or email contains search.
func (s *Service) AdminUsers(ctx context.Context, a Actor, search string) ([]AdminUser, error) {
	if err := a.admin(); err != nil {
		return nil, err
	}
	users, err := s.adminUsers(ctx, s.DB.Q(), isUsed)
	name, email := store.Normalize(search), strings.ToLower(strings.TrimSpace(search))
	if err != nil || email == "" {
		return users, err
	}
	return slices.DeleteFunc(users, func(u AdminUser) bool {
		return !strings.Contains(deref(u.Email), email) && (name == "" || !strings.Contains(store.Normalize(u.Name), name))
	}), nil
}

type AdminUserInput struct {
	Name          *string `json:"name,omitempty"`
	Email         *string `json:"email,omitempty"`
	IsAdmin       *bool   `json:"is_admin,omitempty"`
	Disabled      *bool   `json:"disabled,omitempty"`
	EmailVerified *bool   `json:"email_verified,omitempty"`
	AvatarFileID  *string `json:"avatar_file_id,omitempty" doc:"Can only be cleared"`
}

func (s *Service) AdminUpdateUser(ctx context.Context, a Actor, id string, in AdminUserInput) (AdminUser, error) {
	var out AdminUser
	err := s.adminTx(ctx, a, func(q *store.Q) error {
		if err := lockAdmins(ctx, q); err != nil {
			return err
		}
		u, err := lockUser(ctx, q, id)
		if err != nil {
			return err
		}
		before := u
		if u.Kind == "agent" && (in.Email != nil || in.IsAdmin != nil || in.EmailVerified != nil) {
			return invalid("An agent has no email address and cannot be an administrator")
		}
		if in.Disabled != nil {
			if err := notAName(ctx, q, id, anything); err != nil {
				return err
			}
		}
		if in.Name != nil {
			if u.Name, err = line("Name", *in.Name, 1, 80); err != nil {
				return err
			}
		}
		if in.AvatarFileID != nil {
			if *in.AvatarFileID != "" {
				return invalid("The picture of someone else can only be removed")
			}
			u.AvatarFileID = nil
		}
		if in.IsAdmin != nil {
			u.IsAdmin = *in.IsAdmin
		}
		if in.Disabled != nil && *in.Disabled != (u.DisabledAt != nil) {
			u.DisabledAt = nil
			if *in.Disabled {
				now := store.Now()
				u.DisabledAt = &now
			}
		}
		if before.IsAdmin && before.DisabledAt == nil && (!u.IsAdmin || u.DisabledAt != nil) {
			if err := needOtherAdmin(ctx, q, id); err != nil {
				return err
			}
		}
		if in.Email != nil {
			email, err := normalEmail(*in.Email)
			if err != nil {
				return err
			}
			if email != deref(u.Email) {
				if err := s.setEmail(ctx, q, a, u, email, nil); err != nil {
					return err
				}
				u.Email, u.VerifiedAt = &email, nil
			}
		}
		if in.EmailVerified != nil && *in.EmailVerified != (u.VerifiedAt != nil) {
			u.VerifiedAt = nil
			if *in.EmailVerified {
				now := store.Now()
				u.VerifiedAt = &now
			}
		}
		if err := q.Exec(ctx, `UPDATE users SET name = ?, avatar_file_id = ?, is_admin = ?, disabled_at = ?, email_verified_at = ?, updated_at = ? WHERE id = ?`,
			u.Name, u.AvatarFileID, u.IsAdmin, u.DisabledAt, u.VerifiedAt, store.Now(), id); err != nil {
			return err
		}
		if u.DisabledAt != nil && before.DisabledAt == nil {
			if err := s.endSessions(ctx, q, id, "", ""); err != nil {
				return err
			}
			if err := q.Exec(ctx, `DELETE FROM password_resets WHERE user_id = ?`, id); err != nil {
				return err
			}
			if err := s.stopJobsOfUser(ctx, q, a, id, jobCanceled, "Account was disabled"); err != nil {
				return err
			}
		}
		if err := s.audit(ctx, q, a, "user.updated", "user", id, map[string]any{"is_admin": u.IsAdmin, "disabled": u.DisabledAt != nil,
			"email_verified": u.VerifiedAt != nil, "name": u.Name}); err != nil {
			return err
		}
		out, err = s.adminUser(ctx, q, id)
		return err
	})
	return out, err
}

type NewAdminUser struct {
	User AdminUser `json:"user"`
	URL  string    `json:"url" doc:"A link to choose a password. Shown only once"`
}

const handedLinkLifetime = 24 * time.Hour

func (s *Service) AdminCreateUser(ctx context.Context, a Actor, name, email string, isAdmin bool) (NewAdminUser, error) {
	var out NewAdminUser
	err := s.adminTx(ctx, a, func(q *store.Q) error {
		u, err := createUser(ctx, q, newUser{Name: name, Email: email, Admin: isAdmin, SeenVersion: s.newsVersion()})
		if err != nil {
			return err
		}
		if err := s.mailVerification(ctx, q, u, deref(u.Email)); err != nil {
			return err
		}
		if out.URL, err = s.resetLink(ctx, q, u.ID, handedReset, handedLinkLifetime); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "user.created", "user", u.ID, map[string]any{"email": u.Email, "is_admin": isAdmin}); err != nil {
			return err
		}
		out.User, err = s.adminUser(ctx, q, u.ID)
		return err
	})
	return out, err
}

func (s *Service) AdminDeleteUser(ctx context.Context, a Actor, id string) error {
	return s.adminTx(ctx, a, func(q *store.Q) error { return s.removeUser(ctx, q, a, id) })
}

// AdminResetPassword returns a link to hand over.
func (s *Service) AdminResetPassword(ctx context.Context, a Actor, id string) (string, error) {
	var link string
	err := s.adminTx(ctx, a, func(q *store.Q) error {
		u, err := lockUser(ctx, q, id)
		if err != nil {
			return err
		}
		if u.Kind == "agent" {
			return invalid("An agent has no password")
		}
		if u.DisabledAt != nil {
			return fail(403, "disabled", "This account is disabled")
		}
		if link, err = s.resetLink(ctx, q, id, handedReset, handedLinkLifetime); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "user.reset_link", "user", id, nil)
	})
	return link, err
}

func (s *Service) AdminSessions(ctx context.Context, a Actor, userID string) ([]Session, error) {
	if err := a.admin(); err != nil {
		return nil, err
	}
	q := s.DB.Q()
	if _, err := s.adminUser(ctx, q, userID); err != nil {
		return nil, err
	}
	return sessionsOf(ctx, q, userID, a.SessionID)
}

// AdminEndSessions ends one session of someone, or all when sessionID is empty.
func (s *Service) AdminEndSessions(ctx context.Context, a Actor, userID, sessionID string) error {
	return s.adminTx(ctx, a, func(q *store.Q) error {
		if _, err := lockUser(ctx, q, userID); err != nil {
			return err
		}
		if err := s.endSessions(ctx, q, userID, sessionID, ""); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "user.sessions_ended", "user", userID, map[string]any{"all": sessionID == ""})
	})
}

func (s *Service) AdminAPIKeys(ctx context.Context, a Actor, userID string) ([]APIKey, error) {
	if err := a.admin(); err != nil {
		return nil, err
	}
	q := s.DB.Q()
	if _, err := s.adminUser(ctx, q, userID); err != nil {
		return nil, err
	}
	return keysOf(ctx, q, userID)
}

func (s *Service) AdminRevokeAPIKey(ctx context.Context, a Actor, userID, keyID string) error {
	return s.adminTx(ctx, a, func(q *store.Q) error {
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM api_keys WHERE id = ? AND user_id = ? AND revoked_at IS NULL AND NOT hidden`, keyID, userID); err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return s.revokeKey(ctx, q, a, keyID)
	})
}

// Workspaces

type AdminWorkspace struct {
	ID        string   `db:"id" json:"id"`
	Name      string   `db:"name" json:"name"`
	Slug      string   `db:"slug" json:"slug"`
	Members   int      `db:"members" json:"members"`
	Projects  int      `db:"projects" json:"projects"`
	Owners    []Person `db:"-" json:"owners"`
	CreatedAt int64    `db:"created_at" json:"created_at"`
}

func (s *Service) AdminWorkspaces(ctx context.Context, a Actor) ([]AdminWorkspace, error) {
	if err := a.admin(); err != nil {
		return nil, err
	}
	q := s.DB.Q()
	var out []AdminWorkspace
	if err := q.Select(ctx, &out, `SELECT w.id, w.name, w.slug, w.created_at, (SELECT COUNT(*) FROM workspace_members WHERE workspace_id = w.id) AS members,
		(SELECT COUNT(*) FROM projects WHERE workspace_id = w.id) AS projects FROM workspaces w ORDER BY LOWER(w.name), w.id`); err != nil {
		return nil, err
	}
	var owners []struct {
		User
		OwnerName   *string `db:"owner_name"`
		WorkspaceID string  `db:"workspace_id"`
	}
	if err := q.Select(ctx, &owners, `SELECT u.*, CASE WHEN u.kind = 'agent' THEN o.name END AS owner_name, wm.workspace_id
		FROM workspace_members wm JOIN users u ON u.id = wm.user_id
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users o ON u.kind = 'agent' AND o.id = COALESCE(u.owner_id, m.owner_id)
		WHERE wm.role = 'owner' ORDER BY LOWER(u.name), u.id`); err != nil {
		return nil, err
	}
	of := map[string][]Person{}
	for _, o := range owners {
		of[o.WorkspaceID] = append(of[o.WorkspaceID], Person{ID: o.ID, Kind: o.Kind, Name: o.Name, OwnerName: o.OwnerName, AvatarFileID: o.AvatarFileID, Program: o.Program})
	}
	for i := range out {
		out[i].Owners = orEmpty(of[out[i].ID])
	}
	return orEmpty(out), nil
}

type ProjectName struct {
	ID   string `db:"id" json:"id"`
	Key  string `db:"key" json:"key"`
	Name string `db:"name" json:"name"`
}

type AdminWorkspaceDetail struct {
	ID       string        `db:"id" json:"id"`
	Name     string        `db:"name" json:"name"`
	Slug     string        `db:"slug" json:"slug"`
	Members  []Member      `db:"-" json:"members"`
	Projects []ProjectName `db:"-" json:"projects"`
}

func (s *Service) AdminWorkspace(ctx context.Context, a Actor, id string) (AdminWorkspaceDetail, error) {
	var out AdminWorkspaceDetail
	if err := a.admin(); err != nil {
		return out, err
	}
	q := s.DB.Q()
	if err := q.Get(ctx, &out, `SELECT id, name, slug FROM workspaces WHERE id = ?`, id); err != nil {
		return out, orNotFound(err)
	}
	var err error
	if out.Members, err = loadMembers(ctx, q, id, ""); err != nil {
		return out, err
	}
	err = q.Select(ctx, &out.Projects, `SELECT id, key, name FROM projects WHERE workspace_id = ? ORDER BY rank, id`, id)
	out.Projects = orEmpty(out.Projects)
	return out, err
}

func workspaceExists(ctx context.Context, q *store.Q, id string) error {
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM workspaces WHERE id = ?`, id); err != nil {
		return err
	}
	if n == 0 {
		return errNotFound
	}
	return nil
}

func (s *Service) AdminDeleteWorkspace(ctx context.Context, a Actor, id string) error {
	return s.adminTx(ctx, a, func(q *store.Q) error {
		if err := workspaceExists(ctx, q, id); err != nil {
			return err
		}
		return s.eraseWorkspace(ctx, q, a, id)
	})
}

// AdminSetMember adds someone to a workspace or changes their role.
func (s *Service) AdminSetMember(ctx context.Context, a Actor, workspaceID, userID, role string) (Member, error) {
	var m Member
	if !oneOf(role, "owner", "admin", "member", "viewer") {
		return m, invalid("Unknown role")
	}
	err := s.adminTx(ctx, a, func(q *store.Q) error {
		if err := q.Lock(ctx, "workspaces", workspaceID); err != nil {
			return err
		}
		if err := workspaceExists(ctx, q, workspaceID); err != nil {
			return err
		}
		u, err := lockUser(ctx, q, userID)
		if err != nil {
			return err
		}
		if u.Kind == "agent" && workspaceLevel(role) == canManage {
			return invalid("An agent can be a member or a viewer")
		}
		if err := notAName(ctx, q, userID, itsRole); err != nil {
			return err
		}
		details := map[string]any{"workspace_id": workspaceID, "to": role}
		e := Event{WorkspaceID: workspaceID, Kind: "member.created", NewValue: &userID}
		before, err := loadMember(ctx, q, workspaceID, userID)
		if err != nil && err != errNotFound {
			return err
		}
		if err == nil {
			if before.Role == role {
				m = before
				return nil
			}
			if _, err := s.memberForChange(ctx, q, workspaceID, "owner", userID, role); err != nil {
				return err
			}
			// Only members and viewers can be limited to projects.
			limited := before.Limited && workspaceLevel(role) < canManage
			if err := q.Exec(ctx, `UPDATE workspace_members SET role = ?, limited = ? WHERE workspace_id = ? AND user_id = ?`, role, limited, workspaceID, userID); err != nil {
				return err
			}
			if err := namesFollow(ctx, q, workspaceID, userID); err != nil {
				return err
			}
			details["from"] = before.Role
			e = Event{WorkspaceID: workspaceID, Kind: "member.updated"}.changed("role", &before.Role, &role)
			q.AfterCommit(func() { s.Live.Disconnect(userID) })
		} else if err := q.Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", workspaceID, userID, role, store.Now()); err != nil {
			return err
		} else if err := namesJoin(ctx, q, workspaceID, userID); err != nil {
			return err
		}
		if m, err = loadMember(ctx, q, workspaceID, userID); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "member.role", "user", userID, details); err != nil {
			return err
		}
		return s.record(ctx, q, a, e)
	})
	return m, err
}

func (s *Service) AdminRemoveMember(ctx context.Context, a Actor, workspaceID, userID string) error {
	return s.adminTx(ctx, a, func(q *store.Q) error {
		if err := lockName(ctx, q, userID); err != nil {
			return err
		}
		if _, err := s.memberForChange(ctx, q, workspaceID, "owner", userID, ""); err != nil {
			return err
		}
		return s.dropMember(ctx, q, a, workspaceID, userID)
	})
}

// Audit log

type AuditEntry struct {
	ID         string          `db:"id" json:"id"`
	ActorID    *string         `db:"actor_id" json:"actor_id"`
	ActorName  string          `db:"actor_name" json:"actor_name"`
	Action     string          `db:"action" json:"action"`
	TargetType string          `db:"target_type" json:"target_type"`
	TargetID   string          `db:"target_id" json:"target_id"`
	TargetName string          `db:"target_name" json:"target_name"`
	DetailsRaw string          `db:"details" json:"-"`
	Details    json.RawMessage `db:"-" json:"details"`
	IP         string          `db:"ip" json:"ip"`
	CreatedAt  int64           `db:"created_at" json:"created_at"`
}

type AuditQuery struct {
	Before     string `query:"before" doc:"The ID of the last item received"`
	Limit      int    `query:"limit" minimum:"0" maximum:"200" doc:"50 when not given"`
	Action     string `query:"action" doc:"An action such as user.deleted, or a group such as user"`
	ActorID    string `query:"actor_id"`
	TargetType string `query:"target_type"`
	TargetID   string `query:"target_id"`
}

func (s *Service) AuditLog(ctx context.Context, a Actor, in AuditQuery) ([]AuditEntry, error) {
	if err := a.admin(); err != nil {
		return nil, err
	}
	var f filter
	if in.Action != "" {
		group := in.Action + "."
		f.add("action = ? OR SUBSTR(action, 1, ?) = ?", in.Action, utf8.RuneCountInString(group), group)
	}
	for _, x := range [][2]string{{"actor_id", in.ActorID}, {"target_type", in.TargetType}, {"target_id", in.TargetID}} {
		if x[1] != "" {
			f.add(x[0]+" = ?", x[1])
		}
	}
	var out []AuditEntry
	where := f.page(in.Before, in.Limit)
	err := s.DB.Q().Select(ctx, &out, `SELECT * FROM audit_log WHERE `+where, f.args...)
	for i := range out {
		out[i].Details = json.RawMessage(out[i].DetailsRaw)
	}
	return orEmpty(out), err
}

// Settings

func (s *Service) AdminSettings(ctx context.Context, a Actor) (Settings, error) {
	if err := a.admin(); err != nil {
		return Settings{}, err
	}
	return s.settings(ctx, s.DB.Q())
}

type SettingsInput struct {
	Name                     *string   `json:"name,omitempty"`
	Registration             *string   `json:"registration,omitempty" enum:"closed,open"`
	Google                   *bool     `json:"google,omitempty"`
	GoogleDomains            *[]string `json:"google_domains,omitempty" doc:"Google Workspace domains allowed to join without an invitation"`
	GitHub                   *bool     `json:"github,omitempty"`
	WorkspaceCreation        *string   `json:"workspace_creation,omitempty" enum:"everyone,admins"`
	RequireEmailVerification *bool     `json:"require_email_verification,omitempty"`
	OIDC                     *bool     `json:"oidc,omitempty"`
	OIDCJoin                 *bool     `json:"oidc_join,omitempty"`
	VersionCheck             *bool     `json:"version_check,omitempty"`
	JobStepsDays             *int      `json:"job_steps_days,omitempty" minimum:"1" maximum:"3650"`
	AutoUpdateMode           *string   `json:"auto_update_mode,omitempty" enum:"off,minor,major"`
	AutoUpdateWaitHours      *int      `json:"auto_update_wait_hours,omitempty" minimum:"0" maximum:"720"`
	AutoUpdateQuietStart     *string   `json:"auto_update_quiet_start,omitempty"`
	AutoUpdateQuietEnd       *string   `json:"auto_update_quiet_end,omitempty"`
	AutoUpdateQuietTZ        *string   `json:"auto_update_quiet_tz,omitempty"`
	AutoUpdatePaused         *bool     `json:"auto_update_paused,omitempty"`
	ReportsProjectID         *string   `json:"reports_project_id,omitempty"`
}

func (s *Service) SetSettings(ctx context.Context, a Actor, in SettingsInput) (Settings, error) {
	var googleDomains []string
	if in.GoogleDomains != nil {
		var err error
		if googleDomains, err = normalizeGoogleDomains(*in.GoogleDomains); err != nil {
			return Settings{}, err
		}
	}
	var out Settings
	for range 5 {
		err := s.adminTx(ctx, a, func(q *store.Q) error {
			if in.GoogleDomains != nil {
				if err := q.LockAuthProviders(ctx); err != nil {
					return err
				}
			}
			values := map[string]any{}
			if in.Name != nil {
				name, err := line("Name", *in.Name, 0, 80)
				if err != nil {
					return err
				}
				values["name"] = strings.Join(strings.Fields(name), " ")
			}
			if in.Registration != nil {
				if !oneOf(*in.Registration, "closed", "open") {
					return invalid("Registration is closed or open")
				}
				values["registration"] = *in.Registration
			}
			if in.WorkspaceCreation != nil {
				if !oneOf(*in.WorkspaceCreation, "everyone", "admins") {
					return invalid("Workspaces are created by everyone or by admins")
				}
				values["workspace_creation"] = *in.WorkspaceCreation
			}
			ssoVals, err := s.loadSSOValues(ctx, q, allSSOSettingKeys)
			if err != nil {
				return err
			}
			sso := s.resolveSSO(ssoVals)
			for _, p := range []struct {
				key        string
				value      *bool
				configured bool
			}{{googleProvider, in.Google, sso.google.configured}, {githubProvider, in.GitHub, sso.github.configured},
				{ownProvider, in.OIDC, sso.oidc.configured}, {"oidc_join", in.OIDCJoin, sso.oidc.configured}} {
				if p.value == nil {
					continue
				}
				if *p.value && !p.configured && strings.HasPrefix(p.key, ownProvider) {
					return invalid("Configure OpenID Connect first before turning it on")
				}
				if *p.value && !p.configured {
					return invalid("Configure " + p.key + " first before turning it on")
				}
				// Off without being configured would stay off when it is set up later.
				if p.configured {
					values[p.key] = *p.value
				}
			}
			if in.GoogleDomains != nil {
				if len(googleDomains) > 0 && !sso.google.configured {
					return invalid("Configure Google first before allowing domains")
				}
				values[settingAuthGoogleDomains] = toJSON(googleDomains)
			}
			if in.RequireEmailVerification != nil {
				if *in.RequireEmailVerification && s.Cfg.SMTPURL == "" {
					return fail(409, "no_email", "This server does not send email")
				}
				values["require_email_verification"] = *in.RequireEmailVerification
			}
			if in.VersionCheck != nil {
				values["version_check"] = *in.VersionCheck
			}
			if in.JobStepsDays != nil {
				if *in.JobStepsDays < 1 || *in.JobStepsDays > 3650 {
					return invalid("job_steps_days must be between 1 and 3650")
				}
				values["job_steps_days"] = strconv.Itoa(*in.JobStepsDays)
			}
			cur, err := s.settings(ctx, q)
			if err != nil {
				return err
			}
			if in.AutoUpdateMode != nil {
				if !oneOf(*in.AutoUpdateMode, "off", "minor", "major") {
					return invalid("auto_update_mode must be off, minor or major")
				}
				values["auto_update_mode"] = *in.AutoUpdateMode
			}
			if in.AutoUpdateWaitHours != nil {
				if *in.AutoUpdateWaitHours < 0 || *in.AutoUpdateWaitHours > maxAutoUpdateWaitHours {
					return invalid("auto_update_wait_hours must be between 0 and 720")
				}
				values["auto_update_wait_hours"] = strconv.Itoa(*in.AutoUpdateWaitHours)
			}
			if in.AutoUpdateQuietStart != nil || in.AutoUpdateQuietEnd != nil || in.AutoUpdateQuietTZ != nil {
				qStart, qEnd, qTZ := cur.AutoUpdateQuietStart, cur.AutoUpdateQuietEnd, cur.AutoUpdateQuietTZ
				if in.AutoUpdateQuietStart != nil {
					qStart = strings.TrimSpace(*in.AutoUpdateQuietStart)
				}
				if in.AutoUpdateQuietEnd != nil {
					qEnd = strings.TrimSpace(*in.AutoUpdateQuietEnd)
				}
				if in.AutoUpdateQuietTZ != nil {
					qTZ = strings.TrimSpace(*in.AutoUpdateQuietTZ)
					if qTZ == "" {
						qTZ = "UTC"
					}
				}
				if err := validateAutoUpdateQuietWindow(qStart, qEnd, qTZ); err != nil {
					return err
				}
				if in.AutoUpdateQuietStart != nil {
					values["auto_update_quiet_start"] = qStart
				}
				if in.AutoUpdateQuietEnd != nil {
					values["auto_update_quiet_end"] = qEnd
				}
				if in.AutoUpdateQuietTZ != nil {
					values["auto_update_quiet_tz"] = qTZ
				}
			}
			if in.AutoUpdatePaused != nil {
				values["auto_update_paused"] = *in.AutoUpdatePaused
			}
			if in.ReportsProjectID != nil {
				pid := strings.TrimSpace(*in.ReportsProjectID)
				if pid == "" {
					values[settingReportsProjectID] = ""
					values[settingReportsSetBy] = ""
				} else {
					var p Project
					if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, pid); err != nil {
						return orNotFound(err)
					}
					if p.ArchivedAt != nil {
						return fail(409, "archived", "The project is archived")
					}
					lvl, err := actorProjectLevel(ctx, q, a.UserID, p.ID)
					if err != nil {
						return err
					}
					if lvl < canWrite {
						return fail(403, "forbidden", "You need write access to the receiving project")
					}
					values[settingReportsProjectID] = p.ID
					values[settingReportsSetBy] = a.UserID
				}
			}
			for key, value := range values {
				raw, ok := value.(string)
				if !ok {
					raw = strconv.FormatBool(value.(bool))
				}
				if err := saveSetting(ctx, q, key, raw); err != nil {
					return err
				}
			}
			enabledNow := (in.AutoUpdateMode != nil && cur.AutoUpdateMode == "off" && *in.AutoUpdateMode != "off") ||
				(in.AutoUpdatePaused != nil && cur.AutoUpdatePaused && !*in.AutoUpdatePaused)
			if enabledNow {
				ok, err := updateAutoUpdateStateTx(ctx, q, func(_ *store.Q, st *autoUpdateState) error {
					st.EnabledAt = s.clock().UnixMilli()
					return nil
				})
				if err != nil {
					return err
				}
				if !ok {
					return errAutoUpdateStateRetry
				}
			}
			if len(values) > 0 {
				auditValues := maps.Clone(values)
				if in.GoogleDomains != nil {
					auditValues["google_domains"] = googleDomains
					delete(auditValues, settingAuthGoogleDomains)
				}
				if err := s.audit(ctx, q, a, "settings.updated", "settings", "", auditValues); err != nil {
					return err
				}
			}
			out, err = s.settings(ctx, q)
			return err
		})
		if errors.Is(err, errAutoUpdateStateRetry) {
			continue
		}
		return out, err
	}
	return out, errStale
}

// SendTestEmail sends a message to the caller and reports what went wrong.
func (s *Service) SendTestEmail(ctx context.Context, a Actor) error {
	if err := a.admin(); err != nil {
		return err
	}
	if s.Cfg.SMTPURL == "" {
		return fail(409, "no_email", "This server does not send email. Set KURA_SMTP_URL first")
	}
	q := s.DB.Q()
	set, err := s.settings(ctx, q)
	if err != nil {
		return err
	}
	var u User
	if err := q.Get(ctx, &u, `SELECT * FROM users WHERE id = ?`, a.UserID); err != nil {
		return err
	}
	if err := s.sendMail(ctx, linkMail(set.title(), "test", deref(u.Email), u.Locale, s.Cfg.BaseURL+"/settings/admin/system")); err != nil {
		return fail(502, "mail_failed", "The message could not be sent: "+err.Error())
	}
	return nil
}

// System

type Database struct {
	OK         bool    `json:"ok"`
	Engine     string  `json:"engine"`
	Version    string  `json:"version"`
	Migrations int     `json:"migrations"`
	SizeBytes  int64   `json:"size_bytes"`
	LatencyMS  float64 `json:"latency_ms"`
}

type Storage struct {
	OK bool `json:"ok"`
	// Backend and Bucket tell where files are kept. Bucket is empty on disk.
	Backend      string `json:"backend" enum:"disk,s3"`
	Bucket       string `json:"bucket"`
	FilesBytes   int64  `json:"files_bytes"`
	FreeBytes    int64  `json:"free_bytes"`
	LastBackupAt *int64 `json:"last_backup_at"`
	// Backups has one entry for each place of the nightly backups.
	Backups []BackupPlace `json:"backups"`
}

type Backlog struct {
	Waiting int `db:"waiting" json:"waiting"`
	Failed  int `db:"failed" json:"failed"`
}

type System struct {
	CheckedAt       int64    `json:"checked_at"`
	Version         string   `json:"version"`
	GoVersion       string   `json:"go_version"`
	UptimeSeconds   int64    `json:"uptime_seconds"`
	MemoryBytes     uint64   `json:"memory_bytes"`
	LiveConnections int      `json:"live_connections"`
	Database        Database `json:"database"`
	Storage         Storage  `json:"storage"`
	Jobs            Backlog  `json:"jobs"`
	Webhooks        Backlog  `json:"webhooks"`
	Email           struct {
		Configured bool `json:"configured"`
	} `json:"email"`
	SignIn struct {
		Password     bool   `json:"password"`
		Google       bool   `json:"google"`
		GitHub       bool   `json:"github"`
		OIDC         bool   `json:"oidc"`
		Registration string `json:"registration" enum:"closed,open"`
	} `json:"sign_in"`
	Update     Update           `json:"update"`
	AutoUpdate AutoUpdateStatus `json:"auto_update"`
}

// System shows the state of the installation. A part that does not work is
// reported as not ok instead of failing the whole answer.
func (s *Service) System(ctx context.Context, a Actor) (System, error) {
	if err := a.admin(); err != nil {
		return System{}, err
	}
	out := System{CheckedAt: store.Now(), Version: s.Version, GoVersion: runtime.Version(), UptimeSeconds: int64(time.Since(s.Started).Seconds()),
		LiveConnections: s.Live.Count()}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	out.MemoryBytes = mem.Sys - mem.HeapReleased

	start := time.Now()
	pinged := s.DB.Ping(ctx)
	latency := time.Since(start)
	info, err := s.DB.Info(ctx)
	if pinged != nil || err != nil {
		s.Log.Error("database check failed", "ping", pinged, "err", err)
	}
	out.Database = Database{OK: pinged == nil && err == nil, Engine: string(s.DB.Dialect), Version: info.Version, Migrations: info.Migrations,
		SizeBytes: info.SizeBytes, LatencyMS: float64(latency.Microseconds()) / 1000}

	q := s.DB.Q()
	set, err := s.settings(ctx, q)
	if err != nil {
		return out, err
	}
	out.Email.Configured = s.Cfg.SMTPURL != ""
	out.SignIn.Password, out.SignIn.Google, out.SignIn.GitHub, out.SignIn.Registration = true, set.Google, set.GitHub, set.Registration
	out.SignIn.OIDC = set.OIDC
	if out.Update, err = s.update(ctx, q, set); err != nil {
		return out, err
	}
	if out.AutoUpdate, err = s.autoUpdateStatus(ctx, q); err != nil {
		return out, err
	}

	if err := q.Get(ctx, &out.Storage.FilesBytes, `SELECT `+filesBytes); err != nil {
		return out, err
	}
	backup, err := setting(ctx, q, "last_backup_at", "")
	if err != nil {
		return out, err
	}
	if at, err := strconv.ParseInt(backup, 10, 64); err == nil {
		out.Storage.LastBackupAt = &at
	}
	if out.Storage.Backups, err = s.backupPlaces(ctx); err != nil {
		return out, err
	}
	out.Storage.OK, out.Storage.Backend, out.Storage.Bucket = writable(s.Cfg.DataDir) == nil, "disk", s.Cfg.S3.Bucket
	if s.Cfg.S3.Enabled() {
		out.Storage.Backend = "s3"
	}
	if err := s.CheckFiles(ctx, 10*time.Second); err != nil {
		s.Log.Error("file storage check failed", "err", err)
		out.Storage.OK = false
	}
	if free, err := s.Files.FreeBytes(); err != nil {
		out.Storage.OK = false
	} else {
		out.Storage.FreeBytes = int64(free)
	}

	// Mails about notifications that are planned for later are no backlog.
	if err := q.Get(ctx, &out.Jobs, `SELECT (SELECT COUNT(*) FROM jobs WHERE attempts < ? AND (kind <> 'notifications' OR attempts > 0 OR run_at <= ?)) AS waiting,
		(SELECT COUNT(*) FROM jobs WHERE attempts >= ?) AS failed`, maxAttempts, store.Now(), maxAttempts); err != nil {
		return out, err
	}
	err = q.Get(ctx, &out.Webhooks, `SELECT (SELECT COUNT(*) FROM webhook_deliveries WHERE state = 'pending') AS waiting,
		(SELECT COUNT(*) FROM webhook_deliveries WHERE state = 'failed') AS failed`)
	return out, err
}

// CheckFiles reports why files cannot be stored and read, or nil when they can.
func (s *Service) CheckFiles(ctx context.Context, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return s.Files.Check(ctx)
}

// tempInUse is how long a temporary file can belong to an upload that another
// server is receiving. Sweep removes what is older later.
const tempInUse = time.Hour

// RemoveTempFiles removes what a crash left in the data folder. On PostgreSQL
// the server that this one replaces can still be writing there.
func (s *Service) RemoveTempFiles() {
	var keep time.Duration
	if s.DB.Dialect == store.Postgres {
		keep = tempInUse
	}
	s.Files.RemoveTemp(keep)
}

func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".check-*")
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(f.Name())
}

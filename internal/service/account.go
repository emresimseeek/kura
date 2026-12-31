package service

import (
	"context"
	"fmt"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
)

// Settings are what administrators change while the server runs.
type Settings struct {
	Name                     string   `json:"name"`
	Registration             string   `json:"registration" enum:"closed,open"`
	Google                   bool     `json:"google"`
	GoogleDomains            []string `json:"google_domains" doc:"Google Workspace domains allowed to join without an invitation"`
	GitHub                   bool     `json:"github"`
	WorkspaceCreation        string   `json:"workspace_creation" enum:"everyone,admins"`
	RequireEmailVerification bool     `json:"require_email_verification"`
	OIDC                     bool     `json:"oidc"`
	OIDCJoin                 bool     `json:"oidc_join" doc:"New people may join through the OpenID Connect server"`
	VersionCheck             bool     `json:"version_check"`
	JobStepsDays             int      `json:"job_steps_days" doc:"Days to keep runner job step logs"`
	AutoUpdateMode           string   `json:"auto_update_mode" enum:"off,minor,major"`
	AutoUpdateWaitHours      int      `json:"auto_update_wait_hours"`
	AutoUpdateQuietStart     string   `json:"auto_update_quiet_start"`
	AutoUpdateQuietEnd       string   `json:"auto_update_quiet_end"`
	AutoUpdateQuietTZ        string   `json:"auto_update_quiet_tz"`
	AutoUpdatePaused         bool     `json:"auto_update_paused"`
	ReportsProjectID         string   `json:"reports_project_id"`
	ReportsEnabled           bool     `json:"reports_enabled"`
	ReportsReason            string   `json:"reports_reason"`
}

// title is the name of the installation in mails.
func (set Settings) title() string { return firstNonEmpty(set.Name, "Kura") }

func (s *Service) settings(ctx context.Context, q *store.Q) (Settings, error) {
	v, err := s.loadSettingsValues(ctx, q)
	if err != nil {
		return Settings{}, err
	}
	sso := s.resolveSSO(v)
	stepsDays := defaultJobStepsDays
	if raw := v["job_steps_days"]; raw != "" {
		var n int
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n >= 1 {
			stepsDays = n
		}
	}
	waitHours := defaultAutoUpdateWaitHours
	if raw := v["auto_update_wait_hours"]; raw != "" {
		var n int
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n >= 0 && n <= maxAutoUpdateWaitHours {
			waitHours = n
		}
	}
	autoMode := firstNonEmpty(v["auto_update_mode"], "off")
	if !oneOf(autoMode, "off", "minor", "major") {
		autoMode = "off"
	}
	reports, err := s.reportTarget(ctx, q)
	if err != nil {
		return Settings{}, err
	}
	googleDomains := []string{}
	if sso.google.configured {
		googleDomains = parseGoogleDomains(v[settingAuthGoogleDomains])
	}
	return Settings{
		Name:                     v["name"],
		Registration:             firstNonEmpty(v["registration"], "closed"),
		Google:                   sso.google.configured && v[googleProvider] != "false",
		GoogleDomains:            googleDomains,
		GitHub:                   sso.github.configured && v[githubProvider] != "false",
		WorkspaceCreation:        firstNonEmpty(v["workspace_creation"], "everyone"),
		RequireEmailVerification: v["require_email_verification"] == "true",
		OIDC:                     sso.oidc.configured && v[ownProvider] != "false",
		OIDCJoin:                 sso.oidc.configured && v["oidc_join"] == "true",
		VersionCheck:             v["version_check"] != "false",
		JobStepsDays:             stepsDays,
		AutoUpdateMode:           autoMode,
		AutoUpdateWaitHours:      waitHours,
		AutoUpdateQuietStart:     v["auto_update_quiet_start"],
		AutoUpdateQuietEnd:       v["auto_update_quiet_end"],
		AutoUpdateQuietTZ:        firstNonEmpty(v["auto_update_quiet_tz"], "UTC"),
		AutoUpdatePaused:         v["auto_update_paused"] == "true",
		ReportsProjectID:         reports.ProjectID,
		ReportsEnabled:           reports.Enabled,
		ReportsReason:            reports.Reason,
	}, nil
}

// setting reads one value.
func setting(ctx context.Context, q *store.Q, key, fallback string) (string, error) {
	var v string
	err := q.Get(ctx, &v, `SELECT value FROM settings WHERE key = ?`, key)
	if store.NotFound(err) {
		return fallback, nil
	}
	return v, err
}

func saveSetting(ctx context.Context, q *store.Q, key, value string) error {
	return q.Exec(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
}

type Instance struct {
	NeedsSetup        bool     `json:"needs_setup"`
	Name              string   `json:"name"`
	Registration      string   `json:"registration" enum:"closed,open"`
	WorkspaceCreation string   `json:"workspace_creation" enum:"everyone,admins"`
	Providers         []string `json:"providers"`
	OIDCName          string   `json:"oidc_name" doc:"What the provider oidc is called, also while it is off. Empty when it has no name of its own or none is set up"`
	Email             bool     `json:"email"`
	MaxUploadBytes    int64    `json:"max_upload_bytes"`
	Version           string   `json:"version"`
	ReportsEnabled    bool     `json:"reports_enabled"`
	// Build names the web app that the server has. Only package api knows it.
	Build string `json:"build"`
}

// Instance tells the sign-in page what is possible. It needs no account.
func (s *Service) Instance(ctx context.Context) (Instance, error) {
	q := s.DB.Q()
	set, err := s.settings(ctx, q)
	if err != nil {
		return Instance{}, err
	}
	out := Instance{Name: set.Name, Registration: set.Registration, WorkspaceCreation: set.WorkspaceCreation, Providers: []string{},
		Email: s.Cfg.SMTPURL != "", MaxUploadBytes: s.Cfg.MaxUploadBytes, Version: s.Version, ReportsEnabled: set.ReportsEnabled}
	if set.Google {
		out.Providers = append(out.Providers, googleProvider)
	}
	if set.GitHub {
		out.Providers = append(out.Providers, githubProvider)
	}
	if set.OIDC {
		out.Providers = append(out.Providers, ownProvider)
	}
	oidcCfg, err := s.activeOIDC(ctx, q)
	if err != nil {
		return Instance{}, err
	}
	if oidcCfg.configured {
		out.OIDCName = oidcCfg.Name
	}
	out.NeedsSetup, err = s.NeedsSetup(ctx)
	return out, err
}

type RegisterInput struct{ Name, Email, Password, Invite, TimeZone string }

// Register creates an account when registration is open, or with an invitation
// to the same address, which is then used up.
func (s *Service) Register(ctx context.Context, in RegisterInput, ip, agent string) (User, string, error) {
	var u User
	if err := validPassword(in.Password); err != nil {
		return u, "", err
	}
	email, err := normalEmail(in.Email)
	if err != nil {
		return u, "", err
	}
	if _, err := s.limits.take(limit{"register:" + addressKey(ip), 20}); err != nil {
		return u, "", err
	}
	allowed := func(q *store.Q) (inv Invitation, err error) {
		if in.Invite == "" {
			set, err := s.settings(ctx, q)
			if err == nil && set.Registration != "open" {
				err = fail(403, "registration_closed", "Registration is closed. Ask for an invitation")
			}
			return inv, err
		}
		inv, err = openInvitation(ctx, q, in.Invite)
		if err == nil && inv.Email != email {
			err = fail(403, "wrong_email", "The invitation was sent to another email address")
		}
		return inv, err
	}
	// Hashing is slow, so check first and again when it counts.
	if _, err := allowed(s.DB.Q()); err != nil {
		return u, "", err
	}
	hash := s.hashPassword(in.Password)
	var token string
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		inv, err := allowed(q)
		if err != nil {
			return err
		}
		if u, err = createUser(ctx, q, newUser{Name: in.Name, Email: email, Hash: hash, TimeZone: in.TimeZone, SeenVersion: s.newsVersion()}); err != nil {
			return err
		}
		if in.Invite != "" {
			if err := s.joinWorkspace(ctx, q, inv, u.ID); err != nil {
				return err
			}
		}
		if token, err = s.signIn(ctx, q, u, ip, agent); err != nil || token == "" {
			return err
		}
		return s.mailVerification(ctx, q, u, email)
	})
	if err == nil && token == "" {
		err = errUnverified
	}
	return u, token, err
}

// Email addresses

// pendingEmail is the new address of u that waits for its link to be opened.
func pendingEmail(ctx context.Context, q *store.Q, u User) (*string, error) {
	var out []string
	err := q.Select(ctx, &out, `SELECT email FROM email_verifications WHERE user_id = ? AND email <> ? AND expires_at > ? ORDER BY expires_at DESC LIMIT 1`,
		u.ID, deref(u.Email), store.Now())
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

// requestEmail changes the address of u, or first mails a link to the new one
// when the server can. Asking for the current address drops a pending change.
func (s *Service) requestEmail(ctx context.Context, q *store.Q, a Actor, u User, email string) error {
	if err := q.Exec(ctx, `DELETE FROM email_verifications WHERE user_id = ? AND email <> ?`, u.ID, deref(u.Email)); err != nil {
		return err
	}
	if email == deref(u.Email) {
		return nil
	}
	// Counts before the lookup, whose answer says who has an account.
	if _, err := s.limits.take(limit{"email:" + u.ID, 4}); err != nil {
		return err
	}
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM users WHERE email = ?`, email); err != nil {
		return err
	}
	if n > 0 {
		return errEmailTaken
	}
	if s.Cfg.SMTPURL == "" {
		return s.setEmail(ctx, q, a, u, email, nil)
	}
	return s.mailVerification(ctx, q, u, email)
}

var errEmailTaken = fail(409, "exists", "An account with this email already exists")

// setEmail also withdraws links that were sent to the old address.
func (s *Service) setEmail(ctx context.Context, q *store.Q, a Actor, u User, email string, verifiedAt *int64) error {
	if err := q.Exec(ctx, `UPDATE users SET email = ?, email_verified_at = ?, updated_at = ? WHERE id = ?`, email, verifiedAt, store.Now(), u.ID); err != nil {
		return orConflict(err, "An account with this email already exists")
	}
	for _, table := range []string{"password_resets", "email_verifications"} {
		if err := q.Exec(ctx, "DELETE FROM "+table+" WHERE user_id = ?", u.ID); err != nil {
			return err
		}
	}
	return s.audit(ctx, q, a, "user.email", "user", u.ID, map[string]any{"from": deref(u.Email), "to": email})
}

// VerifyEmail uses up a mailed link. It needs no session.
func (s *Service) VerifyEmail(ctx context.Context, token, ip string) error {
	expired := fail(410, "expired", "This link has expired or was already used. Ask for a new one")
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var row struct {
			UserID string `db:"user_id"`
			Email  string `db:"email"`
		}
		err := q.Get(ctx, &row, `SELECT v.user_id, v.email FROM email_verifications v JOIN users u ON u.id = v.user_id
			WHERE v.token_hash = ? AND v.expires_at > ? AND u.disabled_at IS NULL`, hashToken(token), store.Now())
		if store.NotFound(err) {
			return expired
		}
		if err != nil {
			return err
		}
		u, err := lockUser(ctx, q, row.UserID)
		if err != nil {
			return err
		}
		if n, err := q.ExecN(ctx, `DELETE FROM email_verifications WHERE token_hash = ?`, hashToken(token)); err != nil {
			return err
		} else if n == 0 {
			return expired
		}
		now := store.Now()
		if row.Email != deref(u.Email) {
			return s.setEmail(ctx, q, Actor{UserID: u.ID, Name: u.Name, Via: "web", IP: ip}, u, row.Email, &now)
		}
		return q.Exec(ctx, `UPDATE users SET email_verified_at = COALESCE(email_verified_at, ?) WHERE id = ?`, now, u.ID)
	})
}

// ResendVerification sends the link for the pending or the unverified address
// again.
func (s *Service) ResendVerification(ctx context.Context, a Actor) error {
	if err := a.Person(); err != nil {
		return err
	}
	if s.Cfg.SMTPURL == "" {
		return fail(409, "no_email", "This server does not send email")
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		u, err := lockUser(ctx, q, a.UserID)
		if err != nil {
			return err
		}
		pending, err := pendingEmail(ctx, q, u)
		if err != nil {
			return err
		}
		if pending != nil {
			return s.mailVerification(ctx, q, u, *pending)
		}
		if u.VerifiedAt != nil {
			return nil
		}
		return s.mailVerification(ctx, q, u, deref(u.Email))
	})
}

// Deleting an account

func (s *Service) DeleteMe(ctx context.Context, a Actor, password string) error {
	if err := a.Person(); err != nil {
		return err
	}
	if err := s.confirmPassword(ctx, a, password); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error { return s.removeUser(ctx, q, a, a.UserID) })
}

// lockAdmins makes changes to administrators wait for each other, so that two
// of them cannot remove each other at the same time. Call it before locking
// one account.
func lockAdmins(ctx context.Context, q *store.Q) error {
	return q.Exec(ctx, `UPDATE users SET is_admin = is_admin WHERE is_admin`)
}

func needOtherAdmin(ctx context.Context, q *store.Q, id string) error {
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM users WHERE is_admin AND disabled_at IS NULL AND id <> ?`, id); err != nil {
		return err
	}
	if n == 0 {
		return fail(409, "last_admin", "This is the only administrator. Make someone else one first")
	}
	return nil
}

// removeUser deletes an account and the agents it owns, or an agent with the names below it.
// What they wrote stays, without a name.
func (s *Service) removeUser(ctx context.Context, q *store.Q, a Actor, id string) error {
	// All workspaces in which something changes come first, in the order of lockProject.
	agent, err := mainAgent(ctx, q, id)
	if err != nil {
		return err
	}
	if agent != id {
		return s.removeName(ctx, q, a, id, agent)
	}
	const leaving = `IN (SELECT id FROM users WHERE ? IN (id, owner_id, program_of))`
	var workspaces []string
	if err := q.Select(ctx, &workspaces, `SELECT workspace_id FROM workspace_members WHERE user_id `+leaving+`
		UNION SELECT p.workspace_id FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.assignee_id `+leaving+` OR i.reporter_id `+leaving,
		id, id, id); err != nil {
		return err
	}
	slices.Sort(workspaces)
	for _, w := range workspaces {
		if err := q.Lock(ctx, "workspaces", w); err != nil {
			return err
		}
	}
	if err := lockAdmins(ctx, q); err != nil {
		return err
	}
	u, err := lockUser(ctx, q, id)
	if err != nil {
		return err
	}
	if u.IsAdmin && u.DisabledAt == nil {
		if err := needOtherAdmin(ctx, q, id); err != nil {
			return err
		}
	}
	var owned []string
	if err := q.Select(ctx, &owned, `SELECT workspace_id FROM workspace_members WHERE user_id = ? AND role = 'owner' ORDER BY workspace_id`, id); err != nil {
		return err
	}
	for _, w := range owned {
		var others int
		if err := q.Get(ctx, &others, `SELECT COUNT(*) FROM workspace_members WHERE workspace_id = ? AND role = 'owner' AND user_id <> ?`, w, id); err != nil {
			return err
		}
		if others == 0 {
			return fail(409, "last_owner", "This is the only owner of a workspace. Make someone else an owner or delete the workspace first")
		}
	}
	if err := s.audit(ctx, q, a, "user.deleted", "user", id, map[string]any{"kind": u.Kind, "email": u.Email}); err != nil {
		return err
	}
	if err := s.stopJobsOfUser(ctx, q, a, id, jobCanceled, "Account was deleted"); err != nil {
		return err
	}
	if u.Kind == "agent" {
		if err := s.stopJobsOfAgent(ctx, q, a, id, jobCanceled, "Agent was deleted"); err != nil {
			return err
		}
	}
	var gone []struct {
		WorkspaceID string `db:"workspace_id"`
		UserID      string `db:"user_id"`
	}
	if err := q.Select(ctx, &gone, `SELECT workspace_id, user_id FROM workspace_members WHERE user_id `+leaving+`
		ORDER BY workspace_id, user_id`, id); err != nil {
		return err
	}
	for _, m := range gone {
		if err := s.record(ctx, q, a, Event{WorkspaceID: m.WorkspaceID, Kind: "member.deleted", OldValue: &m.UserID}); err != nil {
			return err
		}
	}
	now := store.Now()
	if err := q.Exec(ctx, stopTimers+`user_id `+leaving, now, now, id); err != nil {
		return err
	}
	if err := s.giveBack(ctx, q, a, "i.assignee_id "+leaving, id); err != nil {
		return err
	}
	var assigned []string
	if err := q.Select(ctx, &assigned, `SELECT id FROM issues WHERE assignee_id `+leaving, id); err != nil {
		return err
	}
	q.AfterCommit(func() { s.Live.Disconnect(id) })
	if err := removeAgentFromTeams(ctx, q, "n.agent_id "+leaving, id); err != nil {
		return err
	}
	affectedConvs, err := agentConversationIssuesOfUsers(ctx, q, id)
	if err != nil {
		return err
	}
	if err := q.Exec(ctx, `DELETE FROM users WHERE ? IN (id, program_of)`, id); err != nil {
		return err
	}
	for _, issueID := range affectedConvs {
		if err := rebuildIssueAgentConversations(ctx, q, issueID); err != nil {
			return err
		}
	}
	return markIssueIDs(ctx, q, assigned)
}

// removeName takes the name of a program away from its agent, as which the program works
// from now on. The account stays without a workspace, because the history tells by it whose
// work something was.
func (s *Service) removeName(ctx context.Context, q *store.Q, a Actor, id, agent string) error {
	if _, err := lockAgent(ctx, q, agent); err != nil {
		return err
	}
	var used bool
	if err := q.Get(ctx, &used, `SELECT EXISTS (SELECT 1 FROM agent_programs WHERE user_id = ?)`, id); err != nil {
		return err
	}
	if !used {
		return errNotFound
	}
	if err := s.audit(ctx, q, a, "user.deleted", "user", id, map[string]any{"kind": "agent", "program_of": agent}); err != nil {
		return err
	}
	return s.retireName(ctx, q, a, id, agent)
}

// Invitations to the caller

type OwnInvitation struct {
	ID            string `db:"id" json:"id"`
	WorkspaceName string `db:"workspace_name" json:"workspace_name"`
	Role          string `db:"role" json:"role" enum:"admin,member,viewer"`
	InvitedByName string `db:"invited_by_name" json:"invited_by_name"`
	ExpiresAt     int64  `db:"expires_at" json:"expires_at"`
}

// Without a verified address these would show invitations meant for others.
const ownInvitations = `FROM invitations i JOIN users me ON me.email = i.email AND me.email_verified_at IS NOT NULL
	JOIN workspaces w ON w.id = i.workspace_id LEFT JOIN users u ON u.id = i.invited_by
	WHERE me.id = ? AND i.accepted_at IS NULL AND i.expires_at > ?`

func (s *Service) OwnInvitations(ctx context.Context, a Actor) ([]OwnInvitation, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	var out []OwnInvitation
	err := s.DB.Q().Select(ctx, &out, `SELECT i.id, w.name AS workspace_name, i.role, COALESCE(u.name, '') AS invited_by_name, i.expires_at `+
		ownInvitations+` ORDER BY i.id DESC`, a.UserID, store.Now())
	return orEmpty(out), err
}

func ownInvitation(ctx context.Context, q *store.Q, a Actor, id string) (Invitation, error) {
	var inv Invitation
	if err := a.Person(); err != nil {
		return inv, err
	}
	err := q.Get(ctx, &inv, `SELECT i.* `+ownInvitations+` AND i.id = ?`, a.UserID, store.Now(), id)
	return inv, orNotFound(err)
}

func (s *Service) AcceptOwnInvitation(ctx context.Context, a Actor, id string) (Workspace, error) {
	var w Workspace
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		inv, err := ownInvitation(ctx, q, a, id)
		if err != nil {
			return err
		}
		if err := s.joinWorkspace(ctx, q, inv, a.UserID); err != nil {
			return err
		}
		return q.Get(ctx, &w, workspaceSQL+` AND w.id = ?`, a.UserID, inv.WorkspaceID)
	})
	return w, err
}

func (s *Service) DeclineInvitation(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := ownInvitation(ctx, q, a, id); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM invitations WHERE id = ? AND accepted_at IS NULL`, id)
	})
}

// Notification settings

var notificationKinds = []string{"assigned", "mentioned", "commented", "status", "due"}

type NotificationSettings struct {
	Email              bool               `db:"email" json:"email"`
	KindsRaw           string             `db:"kinds" json:"-"`
	Kinds              []string           `db:"-" json:"kinds" enum:"assigned,mentioned,commented,status,due"`
	DueReminderMinutes int64              `db:"due_reminder_minutes" json:"due_reminder_minutes"`
	Workspaces         []NotificationRule `db:"-" json:"workspaces"`
}

// NotificationRule replaces the personal settings in one workspace.
type NotificationRule struct {
	WorkspaceID string    `db:"workspace_id" json:"workspace_id"`
	Enabled     bool      `db:"enabled" json:"enabled"`
	Email       bool      `db:"email" json:"email"`
	ProjectsRaw *string   `db:"project_ids" json:"-"`
	ProjectIDs  *[]string `db:"-" json:"project_ids" nullable:"true" doc:"null means all projects"`
}

const defaultDueReminder = 24 * 60

func (s *Service) NotificationSettings(ctx context.Context, a Actor) (NotificationSettings, error) {
	out := NotificationSettings{Kinds: notificationKinds, DueReminderMinutes: defaultDueReminder}
	if err := a.Person(); err != nil {
		return out, err
	}
	q := s.DB.Q()
	err := q.Get(ctx, &out, `SELECT email, kinds, due_reminder_minutes FROM notification_settings WHERE user_id = ?`, a.UserID)
	if err != nil && !store.NotFound(err) {
		return out, err
	}
	if err == nil {
		out.Kinds = orEmpty(fromJSON[[]string](out.KindsRaw))
	}
	err = q.Select(ctx, &out.Workspaces, `SELECT r.workspace_id, r.enabled, r.email, r.project_ids FROM notification_rules r
		JOIN workspace_members wm ON wm.workspace_id = r.workspace_id AND wm.user_id = r.user_id WHERE r.user_id = ? ORDER BY r.workspace_id`, a.UserID)
	for i, r := range out.Workspaces {
		if r.ProjectsRaw != nil {
			ids := orEmpty(fromJSON[[]string](*r.ProjectsRaw))
			out.Workspaces[i].ProjectIDs = &ids
		}
	}
	out.Workspaces = orEmpty(out.Workspaces)
	return out, err
}

type NotificationSettingsInput struct {
	Email              *bool     `json:"email,omitempty"`
	Kinds              *[]string `json:"kinds,omitempty" enum:"assigned,mentioned,commented,status,due"`
	DueReminderMinutes *int64    `json:"due_reminder_minutes,omitempty" minimum:"5" maximum:"43200"`
}

func (s *Service) SetNotificationSettings(ctx context.Context, a Actor, in NotificationSettingsInput) (NotificationSettings, error) {
	out, err := s.NotificationSettings(ctx, a)
	if err != nil {
		return out, err
	}
	if in.Email != nil {
		out.Email = *in.Email
	}
	if in.Kinds != nil {
		out.Kinds = slices.DeleteFunc(slices.Clone(notificationKinds), func(k string) bool { return !slices.Contains(*in.Kinds, k) })
	}
	if in.DueReminderMinutes != nil {
		if out.DueReminderMinutes = *in.DueReminderMinutes; out.DueReminderMinutes < 5 || out.DueReminderMinutes > 43200 {
			return out, invalid("Reminders come 5 minutes to 30 days before")
		}
	}
	return out, s.DB.Q().Exec(ctx, `INSERT INTO notification_settings (user_id, email, kinds, due_reminder_minutes) VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET email = excluded.email, kinds = excluded.kinds, due_reminder_minutes = excluded.due_reminder_minutes`,
		a.UserID, out.Email, toJSON(out.Kinds), out.DueReminderMinutes)
}

type NotificationRuleInput struct {
	Enabled    bool     `json:"enabled"`
	Email      bool     `json:"email"`
	ProjectIDs []string `json:"project_ids,omitempty" nullable:"true" doc:"null means all projects"`
}

func (s *Service) SetNotificationRule(ctx context.Context, a Actor, workspaceID string, in NotificationRuleInput) (NotificationRule, error) {
	out := NotificationRule{WorkspaceID: workspaceID, Enabled: in.Enabled, Email: in.Email}
	if err := a.Person(); err != nil {
		return out, err
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
			return err
		}
		if in.ProjectIDs != nil {
			visible, err := s.visibleProjects(ctx, q, a, workspaceID)
			if err != nil {
				return err
			}
			slices.Sort(in.ProjectIDs)
			ids := slices.Compact(in.ProjectIDs)
			for _, id := range ids {
				if !slices.Contains(visible, id) {
					return errNotFound
				}
			}
			raw := toJSON(ids)
			out.ProjectIDs, out.ProjectsRaw = &ids, &raw
		}
		return q.Exec(ctx, `INSERT INTO notification_rules (user_id, workspace_id, enabled, email, project_ids) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (user_id, workspace_id) DO UPDATE SET enabled = excluded.enabled, email = excluded.email, project_ids = excluded.project_ids`,
			a.UserID, workspaceID, out.Enabled, out.Email, out.ProjectsRaw)
	})
	return out, err
}

func (s *Service) DeleteNotificationRule(ctx context.Context, a Actor, workspaceID string) error {
	if err := a.Person(); err != nil {
		return err
	}
	return s.DB.Q().Exec(ctx, `DELETE FROM notification_rules WHERE user_id = ? AND workspace_id = ?`, a.UserID, workspaceID)
}

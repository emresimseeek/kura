package service

import (
	"context"
	"slices"
	"strings"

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
	// Program is what the program that calls says about itself.
	Program string
	// Set for API keys only.
	KeyID  string
	Scopes []string
	// Limited keys work only on Projects, which can be empty.
	Limited  bool
	Projects []string
	// Set for browser sessions only.
	SessionID string
	// WorkspaceID settles which issue a key such as NOVA-12 means when several
	// workspaces have one. Empty looks in all of them.
	WorkspaceID string
	// Zone is where Kura works for somebody, who has none of their own here.
	Zone string
	// Quiet is for one change of many issues, see Event.Quiet.
	Quiet bool
	// paused says that the owner of the agent has stopped all its work.
	paused bool
	// AgentID and AgentName are the agent that a key belongs to. UserID is that agent too,
	// or the name below it that the program works under, see Sign. What an agent may do
	// goes by the key and AgentID.
	AgentID, AgentName string
	// ownNames says that the key lets programs work under their own names, and signatures
	// are those that have worked with this agent.
	ownNames   bool
	agentType  string
	program    *string
	signatures []signature
	// handsOver is set for a call that leaves nothing but a handover note, which a
	// stopped agent may still do.
	handsOver bool
	// Set for active runner job keys only.
	JobID        string
	JobProjectID string
	JobIssueID   string
	JobOutside   bool
	// forAgent is set where Kura acts because of what an agent did. What a plan or a stop
	// keeps from the agent, Kura does not do in its place then.
	forAgent bool
	// rule is set where an automation acts with the rights of whoever wrote it.
	rule *ruleRun
	// led is the job that made Kura act, where Kura does something because of it.
	led string
	// ledOutside is set where a confined job's change elsewhere made Kura act. It confines
	// no change of Kura's own, only what rules do because of it.
	ledOutside bool
}

// leader is the job behind a change: the one that made it, or the one that led Kura to it.
func (a Actor) leader() string { return firstNonEmpty(a.JobID, a.led) }

// byProgram reports whether no person is at work: with an API key, or by an automation.
// What a project asks of finished work holds for both.
func (a Actor) byProgram() bool { return a.KeyID != "" || a.rule != nil }

func (a Actor) allows(scope string) bool {
	if a.rule != nil && scope == ScopeDelete {
		return false
	}
	return a.KeyID == "" || slices.Contains(a.Scopes, scope)
}

// mayDelete fails for keys without the scope delete. Every deletion needs it,
// except unwatching and taking an issue off a page.
func (a Actor) mayDelete() error {
	if !a.allows(ScopeDelete) {
		return fail(403, "forbidden", "This API key may not delete")
	}
	return nil
}

// limited reports whether the key works only on chosen projects. People can be
// limited too, in one workspace: see limitedIn.
func (a Actor) limited() bool { return a.KeyID != "" && a.Limited }

func (a Actor) reaches(projectID string) bool {
	return !a.limited() || slices.Contains(a.Projects, projectID)
}

var errSession = fail(403, "session_required", "This needs a signed-in person, not an API key")

// Person rejects API keys, for account and administration actions.
func (a Actor) Person() error {
	if a.UserID == "" {
		return errSignIn
	}
	if a.byProgram() {
		return errSession
	}
	return nil
}

// StillSignedIn fails once the session of a long connection has expired or was
// ended, or its account was disabled or deleted. It does not count as a use of
// the session.
func (s *Service) StillSignedIn(ctx context.Context, a Actor) error {
	return stillSignedIn(ctx, s.DB.Q(), a)
}

func stillSignedIn(ctx context.Context, q *store.Q, a Actor) error {
	var valid bool
	if err := q.Get(ctx, &valid, `SELECT EXISTS (SELECT 1 FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = ? AND s.expires_at > ? AND u.disabled_at IS NULL)`, a.SessionID, store.Now()); err != nil {
		return err
	}
	if !valid {
		return errSignIn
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

// permits checks a level the caller has against the one that is needed. What
// needs manage is not possible with an API key.
func (a Actor) permits(got, need level) error {
	if got < need || !a.allows(scopeFor(need)) {
		return errForbidden
	}
	if need == canManage && a.byProgram() {
		return errSession
	}
	if need > canRead && a.paused && !a.handsOver {
		return errPaused
	}
	return nil
}

// mayKeep checks that the caller may write things of its own, such as what it watches,
// where reading is enough otherwise.
func (a Actor) mayKeep() error { return a.permits(canWrite, canWrite) }

// usable is the level that the caller can use with the key at hand.
func (a Actor) usable(got level) level {
	if a.KeyID == "" {
		return got
	}
	if !a.allows(ScopeWrite) || a.paused {
		return min(got, canRead)
	}
	return min(got, canWrite)
}

type membership struct {
	Role    string `db:"role"`
	Limited bool   `db:"limited"`
}

// membership is the caller's place in a workspace. For an agent it is the lower
// one of its own and its owner's, and a name below an agent has that of the agent. A
// limited key makes it limited as well.
func (s *Service) membership(ctx context.Context, q *store.Q, a Actor, workspaceID string) (membership, error) {
	if a.UserID == "" {
		return membership{}, errSignIn
	}
	var rows []struct {
		membership
		HasOwner    bool `db:"has_owner"`
		OwnerMember bool `db:"owner_member"`
	}
	if err := q.Select(ctx, &rows, `SELECT wm.role, wm.limited, u.owner_id IS NOT NULL AS has_owner, wm.user_id <> COALESCE(u.program_of, u.id) AS owner_member
		FROM users u JOIN workspace_members me ON me.user_id = u.id
		JOIN workspace_members wm ON wm.workspace_id = me.workspace_id AND (wm.user_id = COALESCE(u.program_of, u.id) OR wm.user_id = u.owner_id)
		WHERE u.id = ? AND me.workspace_id = ?`, a.UserID, workspaceID); err != nil {
		return membership{}, err
	}
	var own, owner *membership
	var agent bool
	for i, r := range rows {
		if r.OwnerMember {
			owner = &rows[i].membership
		} else {
			own, agent = &rows[i].membership, r.HasOwner
		}
	}
	if own == nil || (agent && owner == nil) {
		return membership{}, errNotFound
	}
	m := *own
	if agent {
		if workspaceLevel(owner.Role) < workspaceLevel(m.Role) {
			m.Role = owner.Role
		}
		m.Limited = m.Limited || owner.Limited
	}
	m.Limited = m.Limited || a.limited()
	looksAt(ctx, workspaceID, "", "", "")
	return m, nil
}

// limitedIn reports whether the caller sees only some projects of the
// workspace, because of their membership, their key or, for an agent, its owner.
// The shared wiki, workspace templates and filters without a project do not
// exist for them.
func (s *Service) limitedIn(ctx context.Context, q *store.Q, a Actor, workspaceID string) (bool, error) {
	m, err := s.membership(ctx, q, a, workspaceID)
	return m.Limited, err
}

// workspaceRole returns the caller's role after checking the needed level.
// Limited callers can only read a workspace; what they write belongs to a project.
func (s *Service) workspaceRole(ctx context.Context, q *store.Q, a Actor, workspaceID string, need level) (string, error) {
	m, err := s.membership(ctx, q, a, workspaceID)
	if err != nil {
		return "", err
	}
	if m.Limited && need > canRead {
		return "", errForbidden
	}
	return m.Role, a.permits(workspaceLevel(m.Role), need)
}

// writesSomewhere checks that the caller can write in the workspace or in one
// of its projects, for things that find their place later, such as an upload.
func (s *Service) writesSomewhere(ctx context.Context, q *store.Q, a Actor, workspaceID string) error {
	m, err := s.membership(ctx, q, a, workspaceID)
	if err != nil {
		return err
	}
	if !m.Limited {
		return a.permits(workspaceLevel(m.Role), canWrite)
	}
	f := filter{args: []any{a.UserID}}
	f.add("p.workspace_id = ?", workspaceID)
	f.add(levelSQL + " >= 2")
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM projects p `+projectJoins+` WHERE `+f.String(), f.args...); err != nil {
		return err
	}
	if n == 0 {
		return errForbidden
	}
	return a.permits(canWrite, canWrite)
}

// seesEmails reports whether the caller sees the addresses of other people:
// viewers and limited callers do not.
func (m membership) seesEmails() bool { return !m.Limited && workspaceLevel(m.Role) > canRead }

// hideEmail removes the address of someone else unless the caller may see it.
func (m membership) hideEmail(a Actor, u *MemberUser) {
	if u.ID != a.UserID && !m.seesEmails() {
		u.Email = nil
	}
}

type projectAccess struct {
	Project Project
	// Level is what the person or agent may do, whatever key they use.
	Level level
	// WorkspaceRole is the caller's role in the project's workspace.
	WorkspaceRole string
}

// levelSQL is the level of member wm in project p, from 0 to 3. For an agent it
// is the lower one of its own and its owner's, and a name below an agent has nothing of its
// own but that it is there. Where p is null, as for pages of
// the shared wiki, it is the level there, which is 0 for limited members.
const levelSQL = `(SELECT MIN(CASE
	WHEN lm.user_id IS NULL THEN 0
	WHEN lm.role IN ('owner', 'admin') THEN 3
	WHEN lp.role IS NULL AND (lm.limited OR p.visibility = 'private') THEN 0
	WHEN lm.role = 'viewer' OR lp.role = 'viewer' THEN 1
	WHEN lp.role = 'lead' THEN 3
	ELSE 2 END)
	FROM users la JOIN users lu ON lu.id IN (COALESCE(la.program_of, la.id), la.owner_id)
	LEFT JOIN workspace_members lm ON lm.workspace_id = wm.workspace_id AND lm.user_id = lu.id
	LEFT JOIN project_members lp ON lp.project_id = p.id AND lp.user_id = lu.id
	WHERE la.id = wm.user_id)`

const projectJoins = `JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = ?
	LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = wm.user_id`

// anyProject loads a project and checks access, also when it is archived.
// Projects the caller cannot see are reported as missing.
func (s *Service) anyProject(ctx context.Context, q *store.Q, a Actor, projectID string, need level) (projectAccess, error) {
	if a.UserID == "" {
		return projectAccess{}, errSignIn
	}
	var row struct {
		Project
		AccessLevel int    `db:"access_level"`
		WsRole      string `db:"ws_role"`
		LeadWatch   bool   `db:"agents_lead_watch"`
		RelWho      string `db:"agents_release"`
		RelMin      int64  `db:"agents_release_minutes"`
		PubRelNotes bool   `db:"public_release_notes"`
	}
	err := q.Get(ctx, &row, `SELECT p.*, `+levelSQL+` AS access_level, wm.role AS ws_role,
			COALESCE(plw.enabled, TRUE) AS agents_lead_watch,
			COALESCE(prs.who, 'person') AS agents_release,
			COALESCE(prs.wait_minutes, 30) AS agents_release_minutes,
			COALESCE(pprn.enabled, FALSE) AS public_release_notes
		FROM projects p `+projectJoins+`
		LEFT JOIN project_lead_watch plw ON plw.project_id = p.id
		LEFT JOIN project_release_settings prs ON prs.project_id = p.id
		LEFT JOIN project_public_release_notes pprn ON pprn.project_id = p.id
		WHERE p.id = ?`, a.UserID, projectID)
	if err != nil {
		return projectAccess{}, orNotFound(err)
	}
	got := level(row.AccessLevel)
	if got == none || !a.reaches(projectID) {
		return projectAccess{}, errNotFound
	}
	looksAt(ctx, row.WorkspaceID, projectID, "", "")
	if err := a.permits(got, need); err != nil {
		return projectAccess{}, err
	}
	row.AgentsLeadWatch = row.LeadWatch
	row.AgentsRelease, row.AgentsReleaseMinutes = row.RelWho, row.RelMin
	row.PublicReleaseNotes = row.PubRelNotes
	return projectAccess{Project: row.Project, Level: got, WorkspaceRole: row.WsRole}, nil
}

// project is anyProject for work inside a project: an archived one can only be
// read.
func (s *Service) project(ctx context.Context, q *store.Q, a Actor, projectID string, need level) (projectAccess, error) {
	acc, err := s.anyProject(ctx, q, a, projectID, need)
	if err == nil && need > canRead && acc.Project.ArchivedAt != nil {
		return projectAccess{}, fail(409, "archived", "The project is archived")
	}
	return acc, err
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
	if projectID == "" {
		return userSet(ctx, q, `SELECT user_id FROM workspace_members WHERE workspace_id = ?`, workspaceID)
	}
	return userSet(ctx, q, `SELECT wm.user_id FROM projects p JOIN workspace_members wm ON wm.workspace_id = p.workspace_id
		WHERE p.id = ? AND `+levelSQL+` > 0`, projectID)
}

// readers returns the users who may learn about an event.
func (s *Service) readers(ctx context.Context, q *store.Q, e Event) (map[string]bool, error) {
	if isStandaloneQuestionEvent(e) {
		return s.standaloneQuestionAudience(ctx, q, deref(e.NewValue))
	}
	if e.PageID != nil {
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM pages WHERE id = ?`, *e.PageID); err != nil {
			return nil, err
		}
		if n > 0 {
			return userSet(ctx, q, `SELECT wm.user_id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id
				JOIN workspace_members wm ON wm.workspace_id = sp.workspace_id LEFT JOIN projects p ON p.id = sp.project_id
				WHERE pg.id = ? AND (`+pageVisible+`)`, *e.PageID)
		}
	}
	if e.ProjectID != nil {
		return s.audience(ctx, q, e.WorkspaceID, *e.ProjectID)
	}
	if subject, _, _ := strings.Cut(e.Kind, "."); subject == "workspace" || subject == "label" {
		return s.audience(ctx, q, e.WorkspaceID, "")
	}
	return userSet(ctx, q, `SELECT user_id FROM workspace_members WHERE workspace_id = ? AND NOT limited`, e.WorkspaceID)
}

func userSet(ctx context.Context, q *store.Q, query string, args ...any) (map[string]bool, error) {
	var ids []string
	err := q.Select(ctx, &ids, query, args...)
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

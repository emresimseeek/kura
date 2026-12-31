package service

import (
	"cmp"
	"context"
	"maps"
	"net/url"
	"slices"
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
	// StandardsEnabled holds for projects that do not choose themselves.
	StandardsEnabled bool `db:"standards_enabled" json:"standards_enabled"`
	// DatesFrom holds for every project that is not left out.
	DatesFrom *int64 `db:"dates_from" json:"dates_from" doc:"Since when new issues need a start and a due date in every project. Null when they do not"`
	Role      string `db:"role" json:"role" enum:"owner,admin,member,viewer"`
	CreatedAt int64  `db:"created_at" json:"created_at"`
	UpdatedAt int64  `db:"updated_at" json:"updated_at"`
}

// MemberUser is what members of a workspace see of each other's accounts. Who
// administers the server, and the language and time zone of a person, are not
// theirs to know.
type MemberUser struct {
	ID           string  `db:"id" json:"id"`
	Kind         string  `db:"kind" json:"kind"`
	OwnerID      *string `db:"owner_id" json:"owner_id"`
	ProgramOf    *string `db:"program_of" json:"program_of" doc:"The agent whose key a program uses that works under this name. null for others"`
	Program      *string `db:"program" json:"program" doc:"The program of an agent, such as claude code. null for people and unknown"`
	AgentType    *string `db:"agent_type" json:"agent_type" enum:"runner,program" doc:"runner works on a runner, program connects with a key. null for people"`
	Email        *string `db:"email" json:"email"`
	Name         string  `db:"name" json:"name"`
	OwnerName    *string `db:"owner_name" json:"owner_name" doc:"Name of the owner of an agent. null for people and when missing"`
	AvatarFileID *string `db:"avatar_file_id" json:"avatar_file_id"`
	// DisabledAt keeps such accounts out of the lists to choose people from.
	DisabledAt *int64 `db:"disabled_at" json:"disabled_at"`
	PausedAt   *int64 `db:"paused_at" json:"paused_at" doc:"Since when the owner of an agent has stopped all its work"`
	CreatedAt  int64  `db:"created_at" json:"created_at"`
	UpdatedAt  int64  `db:"updated_at" json:"updated_at"`
	// Programs are what the programs call themselves that work with this account.
	Programs []string `db:"-" json:"programs"`
	// SuggestedName is offered once, and only while the agent has a name like "Agent".
	SuggestedName *string `db:"-" json:"suggested_name" doc:"The name of the first program of an agent, when nobody has given the agent a name of its own yet"`
}

// MemberRunner summarizes a runner agent without exposing its runner, issue, or talk.
type MemberRunner struct {
	Program string `json:"program,omitempty"`
	Model   string `json:"model,omitempty"`
	State   string `json:"state,omitempty" enum:"free,working,paused"`
}

type Member struct {
	User        MemberUser     `db:"user" json:"user"`
	Role        string         `db:"role" json:"role" enum:"owner,admin,member,viewer"`
	Limited     bool           `db:"limited" json:"limited"`
	ProjectIDs  []string       `db:"-" json:"project_ids"`
	JoinedAt    int64          `db:"joined_at" json:"joined_at"`
	Connections []ProgramReach `db:"-" json:"connections,omitempty"`
	Runner      *MemberRunner  `db:"-" json:"runner,omitempty"`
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
	return newUniqueSlugs(taken).add(base)
}

// uniqueSlugs does that for many in a row. It remembers where the numbers of a base
// go on, so that many alike bases cost one pass together and not one pass each.
type uniqueSlugs struct {
	used map[string]bool
	next map[string]int
}

func newUniqueSlugs(taken []string) *uniqueSlugs {
	u := &uniqueSlugs{used: make(map[string]bool, len(taken)), next: map[string]int{}}
	for _, t := range taken {
		u.used[t] = true
	}
	return u
}

// add returns base, or base with the lowest free number, and takes it.
func (u *uniqueSlugs) add(base string) string {
	name := base
	if u.used[name] {
		n := max(2, u.next[base])
		for u.used[base+strconv.Itoa(n)] {
			n++
		}
		name, u.next[base] = base+strconv.Itoa(n), n+1
	}
	u.used[name] = true
	return name
}

var defaultLabels = [][2]string{{"Design", "pink"}, {"Frontend", "blue"}, {"Backend", "green"}, {"Documentation", "teal"}, {"Security", "red"}}

func createWorkspace(ctx context.Context, q *store.Q, ownerID, name string) (Workspace, error) {
	now := store.Now()
	w := Workspace{ID: store.NewID(), Role: "owner", CreatedAt: now, UpdatedAt: now}
	var err error
	if w.Name, err = line("Workspace name", name, 1, 80); err != nil {
		return w, err
	}
	// Leaves room for a number within the 40 characters of a slug.
	base := slugify(w.Name)
	base = firstNonEmpty(strings.Trim(base[:min(len(base), 36)], "-"), "workspace")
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
		if err := q.Insert(ctx, "page_templates", "id, workspace_id, name, icon, body, required_sections, rank, created_by, created_at, updated_at",
			store.NewID(), w.ID, t.name, t.icon, t.body, toJSON(t.sections), rank, ownerID, now, now); err != nil {
			return w, err
		}
	}
	return w, addDefaultStandards(ctx, q, w.ID)
}

// WorkspaceInput creates or changes a workspace.
type WorkspaceInput struct {
	Name        *string `json:"name,omitempty"`
	Slug        *string `json:"slug,omitempty"`
	Description *string `json:"description,omitempty"`

	StandardsEnabled *bool `json:"standards_enabled,omitempty"`
	DatesRequired    *bool `json:"dates_required,omitempty" doc:"Whether issues created from now on need a start and a due date in every project. Read it as dates_from"`
}

func (in WorkspaceInput) apply(w *Workspace) (err error) {
	if in.Name != nil {
		if w.Name, err = line("Workspace name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Slug != nil {
		if *in.Slug == "" || slugify(*in.Slug) != *in.Slug {
			return invalid("The address may contain only lowercase letters, digits and dashes")
		}
		w.Slug = *in.Slug
	}
	if in.StandardsEnabled != nil {
		w.StandardsEnabled = *in.StandardsEnabled
	}
	if in.DatesRequired != nil && *in.DatesRequired != (w.DatesFrom != nil) {
		w.DatesFrom = nil
		if *in.DatesRequired {
			now := store.Now()
			w.DatesFrom = &now
		}
	}
	if in.Description != nil {
		w.Description, err = text("Description", *in.Description, 0, 2000)
	}
	return err
}

func saveWorkspace(ctx context.Context, q *store.Q, w *Workspace) error {
	w.UpdatedAt = store.Now()
	return orConflict(q.Exec(ctx, `UPDATE workspaces SET name = ?, slug = ?, description = ?, standards_enabled = ?, dates_from = ?, updated_at = ? WHERE id = ?`,
		w.Name, w.Slug, w.Description, w.StandardsEnabled, w.DatesFrom, w.UpdatedAt, w.ID), "This address is already in use")
}

func (s *Service) CreateWorkspace(ctx context.Context, a Actor, in WorkspaceInput) (Workspace, error) {
	if err := a.Person(); err != nil {
		return Workspace{}, err
	}
	var w Workspace
	err := s.DB.Tx(ctx, func(q *store.Q) (err error) {
		if who, err := setting(ctx, q, "workspace_creation", "everyone"); err != nil {
			return err
		} else if who == "admins" && !a.IsAdmin {
			return fail(403, "forbidden", "Only administrators can create workspaces on this server")
		}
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

// workspaceSQL lists the workspaces of a user. An agent has at most the role of
// its owner, and no access without them.
const workspaceSQL = `SELECT w.*, CASE WHEN om.role = 'viewer' THEN om.role ELSE wm.role END AS role
	FROM workspaces w JOIN workspace_members me ON me.workspace_id = w.id JOIN users wu ON wu.id = me.user_id
	JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = COALESCE(wu.program_of, wu.id)
	LEFT JOIN workspace_members om ON om.workspace_id = w.id AND om.user_id = wu.owner_id
	WHERE me.user_id = ? AND (wu.owner_id IS NULL OR om.user_id IS NOT NULL)`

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
	err := s.DB.Q().Select(ctx, &out, query+` ORDER BY LOWER(w.name), w.id`, f.args...)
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
	if a.outsideConfined() {
		return Workspace{}, errOutsideScope
	}
	var w Workspace
	err := s.DB.Tx(ctx, func(q *store.Q) (err error) {
		if err := q.Lock(ctx, "workspaces", id); err != nil {
			return err
		}
		if w, err = s.workspace(ctx, q, a, id, canManage); err != nil {
			return err
		}
		before := w
		if err := in.apply(&w); err != nil {
			return err
		}
		e := Event{WorkspaceID: id, Kind: "workspace.updated"}
		var events changes
		events.add(e, "name", before.Name, w.Name)
		events.add(e, "slug", before.Slug, w.Slug)
		events.addText(e, "description", before.Description, w.Description)
		events.add(e, "standards_enabled", strconv.FormatBool(before.StandardsEnabled), strconv.FormatBool(w.StandardsEnabled))
		events.add(e, "dates_required", strconv.FormatBool(before.DatesFrom != nil), strconv.FormatBool(w.DatesFrom != nil))
		if len(events) == 0 {
			return nil
		}
		if err := saveWorkspace(ctx, q, &w); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE spaces SET name = ?, updated_at = ? WHERE workspace_id = ? AND project_id IS NULL`, w.Name, w.UpdatedAt, id); err != nil {
			return err
		}
		if w.StandardsEnabled != before.StandardsEnabled {
			if w.StandardsEnabled {
				if err := beginStandards(ctx, q, "workspace_id = ? AND standards = 'inherit'", id); err != nil {
					return err
				}
			}
			if err := markWorkspace(ctx, q, id); err != nil {
				return err
			}
		}
		if before.DatesFrom != nil && w.DatesFrom == nil {
			// Turning it on marks nothing, because no issue is new yet.
			if err := markIssues(ctx, q, "i.standard_missing IS NOT NULL AND i.project_id IN (SELECT id FROM projects WHERE workspace_id = ?)", id); err != nil {
				return err
			}
		}
		return s.record(ctx, q, a, events...)
	})
	return w, err
}

func (s *Service) DeleteWorkspace(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		w, err := s.workspace(ctx, q, a, id, canManage)
		if err != nil {
			return err
		}
		if w.Role != "owner" {
			return errForbidden
		}
		return s.eraseWorkspace(ctx, q, a, id)
	})
}

func (s *Service) eraseWorkspace(ctx context.Context, q *store.Q, a Actor, id string) error {
	if err := q.Lock(ctx, "workspaces", id); err != nil {
		return err
	}
	// Announced before the delete, while the members are still known.
	if err := s.announce(ctx, q, a, Event{WorkspaceID: id, Kind: "workspace.deleted"}); err != nil {
		return err
	}
	if err := s.audit(ctx, q, a, "workspace.deleted", "workspace", id, nil); err != nil {
		return err
	}
	return q.Exec(ctx, `DELETE FROM workspaces WHERE id = ?`, id)
}

// Members and agents

// memberSQL shows a name below an agent as stopped or disabled when the agent is.
const memberSQL = `SELECT u.id AS "user.id", u.kind AS "user.kind", u.owner_id AS "user.owner_id", u.program_of AS "user.program_of", u.program AS "user.program", u.agent_type AS "user.agent_type", u.email AS "user.email", u.name AS "user.name",
	CASE WHEN u.kind = 'agent' THEN o.name END AS "user.owner_name",
	u.avatar_file_id AS "user.avatar_file_id", m.disabled_at AS "user.disabled_at", m.agent_paused_at AS "user.paused_at",
	u.created_at AS "user.created_at", u.updated_at AS "user.updated_at", wm.role, wm.limited, wm.joined_at
	FROM workspace_members wm JOIN users u ON u.id = wm.user_id JOIN users m ON m.id = COALESCE(u.program_of, u.id)
	LEFT JOIN users o ON u.kind = 'agent' AND o.id = COALESCE(u.owner_id, m.owner_id) WHERE wm.workspace_id = ?`

// loadMembers lists the members of a workspace, or one of them, with the
// projects that limited ones are limited to. It does not check access.
func loadMembers(ctx context.Context, q *store.Q, workspaceID, userID string) ([]Member, error) {
	query, args := memberSQL, []any{workspaceID}
	if userID != "" {
		query, args = query+` AND u.id = ?`, append(args, userID)
	}
	out := []Member{}
	if err := q.Select(ctx, &out, query+` ORDER BY LOWER(u.name), u.id`, args...); err != nil {
		return nil, err
	}
	var rows []struct {
		UserID    string `db:"user_id"`
		ProjectID string `db:"project_id"`
	}
	if err := q.Select(ctx, &rows, `SELECT pm.user_id, pm.project_id FROM project_members pm JOIN projects p ON p.id = pm.project_id
		JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = pm.user_id
		WHERE p.workspace_id = ? AND wm.limited ORDER BY p.rank, p.id`, workspaceID); err != nil {
		return nil, err
	}
	projects := map[string][]string{}
	for _, r := range rows {
		projects[r.UserID] = append(projects[r.UserID], r.ProjectID)
	}
	for i := range out {
		u := out[i].User
		out[i].ProjectIDs = orEmpty(projects[firstNonEmpty(deref(u.ProgramOf), u.ID)])
	}
	return out, loadPrograms(ctx, q, workspaceID, out)
}

func loadMember(ctx context.Context, q *store.Q, workspaceID, userID string) (Member, error) {
	found, err := loadMembers(ctx, q, workspaceID, userID)
	if err != nil {
		return Member{}, err
	}
	if len(found) == 0 {
		return Member{}, errNotFound
	}
	return found[0], nil
}

// Members lists the members of a workspace. Limited callers get the people of
// their projects.
func (s *Service) Members(ctx context.Context, a Actor, workspaceID string) ([]Member, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	me, err := s.membership(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	out, err := loadMembers(ctx, q, workspaceID, "")
	if err != nil {
		return nil, err
	}
	if me.Limited {
		known, err := s.colleagues(ctx, q, a, workspaceID)
		if err != nil {
			return nil, err
		}
		out = slices.DeleteFunc(out, func(m Member) bool { return !known[m.User.ID] })
	}
	for i := range out {
		me.hideEmail(a, &out[i].User)
		if out[i].User.ID != a.UserID && (me.Limited || workspaceLevel(me.Role) < canManage) {
			out[i].Limited, out[i].ProjectIDs = false, []string{}
		}
	}
	if err := s.attachMemberReach(ctx, q, workspaceID, out); err != nil {
		return nil, err
	}
	return out, nil
}

// attachMemberReach fills Connections for agents with valid connections reaching workspaceID
// and Runner for runner agents, using one query per table across all visible members.
func (s *Service) attachMemberReach(ctx context.Context, q *store.Q, workspaceID string, members []Member) error {
	var agentIDs, runnerIDs []string
	for i := range members {
		u := members[i].User
		if u.Kind != "agent" || u.ProgramOf != nil {
			continue
		}
		agentIDs = append(agentIDs, u.ID)
		if deref(u.AgentType) == agentRunner {
			runnerIDs = append(runnerIDs, u.ID)
		}
	}
	if len(agentIDs) == 0 {
		return nil
	}
	reachByUser, err := s.connectionReach(ctx, q, agentIDs, workspaceID, "", nil, s.clock().UnixMilli())
	if err != nil {
		return err
	}
	type setupRow struct {
		AgentID  string  `db:"agent_id"`
		Program  string  `db:"program"`
		Model    string  `db:"model"`
		RunnerID *string `db:"runner_id"`
		Enabled  bool    `db:"enabled"`
	}
	setups := map[string]setupRow{}
	working := map[string]bool{}
	if len(runnerIDs) > 0 {
		uniqRunners := uniqueNonEmpty(runnerIDs)
		for chunk := range slices.Chunk(uniqRunners, 500) {
			var rows []setupRow
			if err := q.SelectIn(ctx, &rows, `SELECT agent_id, program, model, runner_id, enabled FROM agent_setups WHERE agent_id IN (?)`, chunk); err != nil {
				return err
			}
			for _, r := range rows {
				setups[r.AgentID] = r
			}
		}
		for chunk := range slices.Chunk(uniqRunners, 500) {
			var busy []string
			if err := q.SelectIn(ctx, &busy, `SELECT DISTINCT j.agent_id FROM agent_jobs j
				JOIN projects p ON p.id = j.project_id
				WHERE p.workspace_id = ? AND j.state = 'running' AND j.agent_id IN (?)`, workspaceID, chunk); err != nil {
				return err
			}
			for _, id := range busy {
				working[id] = true
			}
		}
	}
	for i := range members {
		u := members[i].User
		if u.Kind != "agent" || u.ProgramOf != nil {
			continue
		}
		if conns := reachByUser[u.ID]; len(conns) > 0 {
			members[i].Connections = conns
		}
		if deref(u.AgentType) == agentRunner {
			st, hasSetup := setups[u.ID]
			state := ""
			switch {
			case u.DisabledAt != nil:
			case u.PausedAt != nil:
				state = "paused"
			case working[u.ID]:
				state = "working"
			case !hasSetup || st.RunnerID == nil || !st.Enabled:
			default:
				state = "free"
			}
			prog := cmp.Or(st.Program, deref(u.Program))
			if prog != "" || st.Model != "" || state != "" {
				members[i].Runner = &MemberRunner{
					Program: prog,
					Model:   st.Model,
					State:   state,
				}
			}
		}
	}
	return nil
}

// colleagues are the caller and everyone with access to a project the caller
// can see.
func (s *Service) colleagues(ctx context.Context, q *store.Q, a Actor, workspaceID string) (map[string]bool, error) {
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	var f filter
	f.in("p.id", visible)
	out, err := userSet(ctx, q, `SELECT DISTINCT wm.user_id FROM projects p JOIN workspace_members wm ON wm.workspace_id = p.workspace_id
		WHERE `+f.String()+` AND `+levelSQL+` > 0`, f.args...)
	out[a.UserID] = true
	return out, err
}

var personSources = []struct {
	project, col, query string
	// shared sources also cover the wiki of the workspace.
	shared bool
}{
	{"i.project_id", "i.assignee_id", `SELECT DISTINCT i.assignee_id FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.assignee_id IS NOT NULL AND p.workspace_id = ? AND `, false},
	{"i.project_id", "i.reporter_id", `SELECT DISTINCT i.reporter_id FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.reporter_id IS NOT NULL AND p.workspace_id = ? AND `, false},
	{"i.project_id", "c.author_id", `SELECT DISTINCT c.author_id FROM comments c JOIN issues i ON i.id = c.issue_id JOIN projects p ON p.id = i.project_id
		WHERE c.author_id IS NOT NULL AND p.workspace_id = ? AND `, false},
	{"sp.project_id", "c.author_id", `SELECT DISTINCT c.author_id FROM comments c JOIN pages pg ON pg.id = c.page_id JOIN spaces sp ON sp.id = pg.space_id
		WHERE c.author_id IS NOT NULL AND sp.workspace_id = ? AND `, true},
	{"i.project_id", "t.user_id", `SELECT DISTINCT t.user_id FROM time_entries t JOIN issues i ON i.id = t.issue_id JOIN projects p ON p.id = i.project_id
		WHERE t.user_id IS NOT NULL AND p.workspace_id = ? AND `, false},
	{"f.project_id", `REPLACE(v.value, '"', '')`, `SELECT DISTINCT REPLACE(v.value, '"', '') FROM custom_field_values v JOIN custom_fields f ON f.id = v.field_id
		JOIN projects p ON p.id = f.project_id WHERE f.type = 'user' AND p.workspace_id = ? AND `, false},
	{"sp.project_id", "pr.author_id", `SELECT DISTINCT pr.author_id FROM page_revisions pr JOIN pages pg ON pg.id = pr.page_id JOIN spaces sp ON sp.id = pg.space_id
		WHERE pr.author_id IS NOT NULL AND sp.workspace_id = ? AND `, true},
	{"e.project_id", "e.actor_id", `SELECT DISTINCT e.actor_id FROM events e WHERE e.actor_id IS NOT NULL AND e.workspace_id = ? AND `, true},
}

// People lists the members and everyone else whose name appears in what the
// caller can read, so that former members can be shown too.
func (s *Service) People(ctx context.Context, a Actor, workspaceID string) ([]Person, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	limited, err := s.limitedIn(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	var ids map[string]bool
	if limited {
		ids, err = s.colleagues(ctx, q, a, workspaceID)
	} else {
		ids, err = s.audience(ctx, q, workspaceID, "")
	}
	if err != nil {
		return nil, err
	}
	for _, from := range personSources {
		var f filter
		f.in(from.project, visible)
		where := f.String()
		if from.shared && !limited {
			where = "(" + where + " OR " + from.project + " IS NULL)"
		}
		found, err := userSet(ctx, q, from.query+where, append([]any{workspaceID}, f.args...)...)
		if err != nil {
			return nil, err
		}
		maps.Copy(ids, found)
	}
	var rows []struct {
		ID           string  `db:"id"`
		Kind         string  `db:"kind"`
		Name         string  `db:"name"`
		OwnerName    *string `db:"owner_name"`
		AvatarFileID *string `db:"avatar_file_id"`
		Program      *string `db:"program"`
		AgentType    *string `db:"agent_type"`
	}
	var f filter
	f.in("u.id", slices.Sorted(maps.Keys(ids)))
	if err := q.Select(ctx, &rows, `SELECT u.id, u.kind, u.name, CASE WHEN u.kind = 'agent' THEN o.name END AS owner_name, u.avatar_file_id, u.program, u.agent_type
		FROM users u LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users o ON u.kind = 'agent' AND o.id = COALESCE(u.owner_id, m.owner_id)
		WHERE `+f.String()+` ORDER BY LOWER(u.name), u.id`, f.args...); err != nil {
		return nil, err
	}
	out := make([]Person, len(rows))
	for i, r := range rows {
		out[i] = Person(r)
	}
	return out, nil
}

// PeopleNames returns the names for the requested user IDs that the caller may
// see in the workspace, applying the same rules as People.
func (s *Service) PeopleNames(ctx context.Context, a Actor, workspaceID string, userIDs []string) (map[string]string, error) {
	return s.peopleNames(ctx, s.DB.Q(), a, workspaceID, userIDs)
}

func (s *Service) peopleNames(ctx context.Context, q *store.Q, a Actor, workspaceID string, userIDs []string) (map[string]string, error) {
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	remaining := map[string]bool{}
	for _, id := range userIDs {
		if id != "" {
			remaining[id] = true
		}
	}
	out := map[string]string{}
	if len(remaining) == 0 {
		return out, nil
	}
	limited, err := s.limitedIn(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	move := func(found map[string]bool) {
		for id := range found {
			allowed[id] = true
			delete(remaining, id)
		}
	}
	if limited {
		if remaining[a.UserID] {
			allowed[a.UserID] = true
			delete(remaining, a.UserID)
		}
		if len(remaining) > 0 && len(visible) > 0 {
			var pf, uf filter
			pf.in("p.id", visible)
			uf.in("wm.user_id", slices.Sorted(maps.Keys(remaining)))
			args := append(slices.Clone(pf.args), uf.args...)
			found, err := userSet(ctx, q, `SELECT DISTINCT wm.user_id FROM projects p JOIN workspace_members wm ON wm.workspace_id = p.workspace_id
				WHERE `+pf.String()+` AND `+uf.String()+` AND `+levelSQL+` > 0`, args...)
			if err != nil {
				return nil, err
			}
			move(found)
		}
	} else {
		var uf filter
		uf.in("user_id", slices.Sorted(maps.Keys(remaining)))
		found, err := userSet(ctx, q, `SELECT user_id FROM workspace_members WHERE workspace_id = ? AND `+uf.String(), append([]any{workspaceID}, uf.args...)...)
		if err != nil {
			return nil, err
		}
		move(found)
	}
	for _, from := range personSources {
		if len(remaining) == 0 {
			break
		}
		if len(visible) == 0 && !(from.shared && !limited) {
			continue
		}
		var pf, uf filter
		pf.in(from.project, visible)
		where := pf.String()
		if from.shared && !limited {
			where = "(" + where + " OR " + from.project + " IS NULL)"
		}
		uf.in(from.col, slices.Sorted(maps.Keys(remaining)))
		args := append(append([]any{workspaceID}, pf.args...), uf.args...)
		found, err := userSet(ctx, q, from.query+where+` AND `+uf.String(), args...)
		if err != nil {
			return nil, err
		}
		move(found)
	}
	if len(allowed) == 0 {
		return out, nil
	}
	var rows []struct {
		ID        string  `db:"id"`
		Kind      string  `db:"kind"`
		Name      string  `db:"name"`
		OwnerName *string `db:"owner_name"`
	}
	var f filter
	f.in("u.id", slices.Sorted(maps.Keys(allowed)))
	if err := q.Select(ctx, &rows, `SELECT u.id, u.kind, u.name, CASE WHEN u.kind = 'agent' THEN o.name END AS owner_name
		FROM users u LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users o ON u.kind = 'agent' AND o.id = COALESCE(u.owner_id, m.owner_id)
		WHERE `+f.String(), f.args...); err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = PersonName(r.Kind, r.Name, r.OwnerName)
	}
	return out, nil
}

// memberForChange loads a member that the caller wants to change or remove and
// checks the rules about owners. Only owners may touch owners, and one must
// always remain.
func (s *Service) memberForChange(ctx context.Context, q *store.Q, workspaceID, callerRole, userID, newRole string) (Member, error) {
	if err := q.Lock(ctx, "workspaces", workspaceID); err != nil {
		return Member{}, err
	}
	m, err := loadMember(ctx, q, workspaceID, userID)
	if err != nil {
		return m, err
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

type MemberInput struct {
	Role       *string   `json:"role,omitempty" enum:"owner,admin,member,viewer"`
	Limited    *bool     `json:"limited,omitempty" doc:"Only for members and viewers"`
	ProjectIDs *[]string `json:"project_ids,omitempty" doc:"The projects of a limited member"`
}

// UpdateMember changes a role or limits someone to projects. The owner of an
// agent can change its role too.
func (s *Service) UpdateMember(ctx context.Context, a Actor, workspaceID, userID string, in MemberInput) (Member, error) {
	var m Member
	if in.Role != nil && !oneOf(*in.Role, "owner", "admin", "member", "viewer") {
		return m, invalid("Unknown role")
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := a.Person(); err != nil {
			return err
		}
		caller, err := s.workspaceRole(ctx, q, a, workspaceID, canRead)
		if err != nil {
			return err
		}
		if err := q.Lock(ctx, "workspaces", workspaceID); err != nil {
			return err
		}
		before, err := loadMember(ctx, q, workspaceID, userID)
		if err != nil {
			return err
		}
		if err := notAName(ctx, q, userID, itsRole); err != nil {
			return err
		}
		mine := before.User.Kind == "agent" && deref(before.User.OwnerID) == a.UserID
		if workspaceLevel(caller) < canManage && (!mine || in.Limited != nil || in.ProjectIDs != nil) {
			return errForbidden
		}
		role := firstNonEmpty(deref(in.Role), before.Role)
		if role != before.Role {
			if _, err := s.memberForChange(ctx, q, workspaceID, caller, userID, role); err != nil {
				return err
			}
		}
		if before.User.Kind == "agent" && workspaceLevel(role) == canManage {
			return invalid("An agent can be a member or a viewer")
		}
		canLimit := oneOf(role, "member", "viewer")
		limited := before.Limited && canLimit
		if in.Limited != nil {
			limited = *in.Limited
		}
		if limited && !canLimit {
			return invalid("Only members and viewers can be limited to projects")
		}
		if in.ProjectIDs != nil && len(*in.ProjectIDs) > 0 && !limited {
			return invalid("Projects can be chosen only for limited members")
		}
		if err := q.Exec(ctx, `UPDATE workspace_members SET role = ?, limited = ? WHERE workspace_id = ? AND user_id = ?`, role, limited, workspaceID, userID); err != nil {
			return err
		}
		if err := namesFollow(ctx, q, workspaceID, userID); err != nil {
			return err
		}
		if limited && in.ProjectIDs != nil {
			if err := setMemberProjects(ctx, q, workspaceID, userID, *in.ProjectIDs); err != nil {
				return err
			}
		}
		if m, err = loadMember(ctx, q, workspaceID, userID); err != nil {
			return err
		}
		e := Event{WorkspaceID: workspaceID, Kind: "member.updated"}
		var events changes
		events.add(e, "role", before.Role, role)
		events.add(e, "limited", strconv.FormatBool(before.Limited), strconv.FormatBool(limited))
		events.add(e, "project_ids", strings.Join(before.ProjectIDs, ","), strings.Join(m.ProjectIDs, ","))
		if len(events) == 0 {
			return nil
		}
		if role != before.Role {
			if err := s.audit(ctx, q, a, "member.role", "user", userID, map[string]any{"workspace_id": workspaceID, "from": before.Role, "to": role}); err != nil {
				return err
			}
		}
		if limited != before.Limited || !slices.Equal(before.ProjectIDs, m.ProjectIDs) {
			if err := s.audit(ctx, q, a, "member.projects", "user", userID,
				map[string]any{"workspace_id": workspaceID, "limited": limited, "project_ids": m.ProjectIDs}); err != nil {
				return err
			}
		}
		// Their browser connects again and loads what they can see now.
		q.AfterCommit(func() { s.Live.Disconnect(userID) })
		if err := s.cancelInaccessibleJobs(ctx, q, a, "j.project_id IN (SELECT id FROM projects WHERE workspace_id = ?)", workspaceID); err != nil {
			return err
		}
		if err := removeInaccessibleTeamNodes(ctx, q, "n.project_id IN (SELECT id FROM projects WHERE workspace_id = ?)", workspaceID); err != nil {
			return err
		}
		return s.record(ctx, q, a, events...)
	})
	return m, err
}

// setMemberProjects gives a limited member exactly these projects. Roles they
// already have stay; the workspace role still keeps a viewer from writing.
func setMemberProjects(ctx context.Context, q *store.Q, workspaceID, userID string, projectIDs []string) error {
	if err := checkProjects(ctx, q, workspaceID, projectIDs); err != nil {
		return err
	}
	f := filter{args: []any{userID, workspaceID}}
	f.in("project_id", projectIDs)
	if err := q.Exec(ctx, `DELETE FROM project_members WHERE user_id = ? AND project_id IN (SELECT id FROM projects WHERE workspace_id = ?)
		AND NOT `+f.String(), f.args...); err != nil {
		return err
	}
	for _, id := range projectIDs {
		if err := q.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, 'member') ON CONFLICT DO NOTHING`, id, userID); err != nil {
			return err
		}
	}
	return nil
}

func checkProjects(ctx context.Context, q *store.Q, workspaceID string, projectIDs []string) error {
	var known []string
	if err := q.Select(ctx, &known, `SELECT id FROM projects WHERE workspace_id = ?`, workspaceID); err != nil {
		return err
	}
	for _, id := range projectIDs {
		if !slices.Contains(known, id) {
			return invalid("A project is not in this workspace")
		}
	}
	return nil
}

// RemoveMember removes someone and the agents they own, and an agent with its names. Anyone
// may leave, and an agent may be removed by its owner.
func (s *Service) RemoveMember(ctx context.Context, a Actor, workspaceID, userID string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := a.Person(); err != nil {
			return err
		}
		caller, err := s.workspaceRole(ctx, q, a, workspaceID, canRead)
		if err != nil {
			return err
		}
		if err := lockName(ctx, q, userID); err != nil {
			return err
		}
		if m, err := s.memberForChange(ctx, q, workspaceID, caller, userID, ""); err != nil {
			return err
		} else if userID != a.UserID && deref(m.User.OwnerID) != a.UserID && workspaceLevel(caller) < canManage {
			return errForbidden
		}
		return s.dropMember(ctx, q, a, workspaceID, userID)
	})
}

// dropMember takes someone and their agents out of a workspace that is locked
// already. What the agents had not finished is free again.
func (s *Service) dropMember(ctx context.Context, q *store.Q, a Actor, workspaceID, userID string) error {
	var gone []string
	if err := q.Select(ctx, &gone, `SELECT user_id FROM workspace_members WHERE workspace_id = ? AND user_id IN (SELECT id FROM users WHERE ? IN (id, owner_id, program_of))`,
		workspaceID, userID); err != nil {
		return err
	}
	for _, id := range gone {
		if err := s.leave(ctx, q, workspaceID, id); err != nil {
			return err
		}
	}
	// After all of them left, so that none of them is told.
	for _, id := range gone {
		if err := s.stopJobsOfAgentInWorkspace(ctx, q, a, id, workspaceID, jobCanceled, "Member was removed from the workspace"); err != nil {
			return err
		}
		if err := s.giveBack(ctx, q, a, "i.assignee_id = ? AND p.workspace_id = ?", id, workspaceID); err != nil {
			return err
		}
	}
	if err := s.audit(ctx, q, a, "member.removed", "user", userID, map[string]any{"workspace_id": workspaceID}); err != nil {
		return err
	}
	if err := s.record(ctx, q, a, Event{WorkspaceID: workspaceID, Kind: "member.deleted", OldValue: &userID}); err != nil {
		return err
	}
	agent, err := mainAgent(ctx, q, userID)
	if err != nil || agent == userID {
		return err
	}
	// The program works as the agent itself from now on, everywhere.
	return s.retireName(ctx, q, a, userID, agent)
}

// leave takes one account out of a workspace that is locked already.
func (s *Service) leave(ctx context.Context, q *store.Q, workspaceID, id string) error {
	now := store.Now()
	// Nobody could stop these any more.
	if err := q.Exec(ctx, stopTimers+`user_id = ? AND issue_id IN (SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id WHERE p.workspace_id = ?)`,
		now, now, id, workspaceID); err != nil {
		return err
	}
	if err := removeAgentFromTeams(ctx, q, `n.agent_id = ? AND n.project_id IN (SELECT id FROM projects WHERE workspace_id = ?)`, id, workspaceID); err != nil {
		return err
	}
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
	return nil
}

// What an agent is: one that works on a runner, or a program that connects with a key.
const (
	agentRunner  = "runner"
	agentProgram = "program"
)

// CreateAgentInput describes a new agent.
type CreateAgentInput struct {
	Name    string  `json:"name"`
	Program *string `json:"program,omitempty" doc:"Known program ID such as claude code"`
	Type    string  `json:"agent_type,omitempty" enum:"runner,program" doc:"runner for an agent that works on a runner, program (default) for one that connects with a key"`
}

func validateProgram(v *string) (*string, error) {
	if v == nil {
		return nil, nil
	}
	p := strings.ToLower(strings.TrimSpace(*v))
	if p == "" {
		return nil, nil
	}
	if !isKnownProgram(p) {
		return nil, invalid("Unknown program")
	}
	return &p, nil
}

// CreateAgent adds an agent that belongs to the caller.
func (s *Service) CreateAgent(ctx context.Context, a Actor, workspaceID, name string) (Member, error) {
	return s.CreateAgentWith(ctx, a, workspaceID, CreateAgentInput{Name: name})
}

// CreateAgentWith adds an agent that belongs to the caller, optionally linked to a known program.
func (s *Service) CreateAgentWith(ctx context.Context, a Actor, workspaceID string, in CreateAgentInput) (Member, error) {
	var m Member
	agentType := cmp.Or(in.Type, agentProgram)
	if !oneOf(agentType, agentRunner, agentProgram) {
		return m, invalid("agent_type must be runner or program")
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := a.Person(); err != nil {
			return err
		}
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite); err != nil {
			return err
		}
		program, err := validateProgram(in.Program)
		if err != nil {
			return err
		}
		name := in.Name
		if strings.TrimSpace(name) == "" && program != nil {
			name = knownProgramLabel(*program)
		}
		name, err = line("Name", name, 1, 80)
		if err != nil {
			return err
		}
		id, now := store.NewID(), store.Now()
		if err := q.Insert(ctx, "users", "id, kind, agent_type, owner_id, program, name, created_at, updated_at", id, "agent", agentType, a.UserID, program, name, now, now); err != nil {
			return err
		}
		if agentType == agentRunner {
			if err := s.markNewsTold(ctx, q, newsScopeAgent, id, now); err != nil {
				return err
			}
		}
		if err := q.Insert(ctx, "workspace_members", "workspace_id, user_id, role, joined_at", workspaceID, id, "member", now); err != nil {
			return err
		}
		if m, err = loadMember(ctx, q, workspaceID, id); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "agent.created", "user", id, map[string]any{"workspace_id": workspaceID, "name": name}); err != nil {
			return err
		}
		return s.record(ctx, q, a, Event{WorkspaceID: workspaceID, Kind: "member.created", NewValue: &id})
	})
	return m, err
}

// AgentInput changes an agent. At least one field is needed.
type AgentInput struct {
	Name     *string `json:"name,omitempty"`
	Program  *string `json:"program,omitempty" doc:"Known program ID such as claude code, or empty string to clear"`
	KeepName bool    `json:"keep_name,omitempty" doc:"Declines suggested_name, which is not offered again"`
}

// UpdateAgent renames an agent or the name below it of a program, changes its program, or
// keeps the name that it has. Renaming or keeping the name ends any offer for one.
func (s *Service) UpdateAgent(ctx context.Context, a Actor, id string, in AgentInput) (User, error) {
	var u User
	if a.outsideConfined() {
		return u, errOutsideScope
	}
	if in.Name == nil && in.Program == nil && !in.KeepName {
		return u, invalid("Name or program is required")
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.managedUser(ctx, q, a, id); err != nil {
			return err
		}
		if id == "" || id == a.UserID {
			return errNotFound
		}
		var before struct {
			Name    string  `db:"name"`
			Program *string `db:"program"`
		}
		if err := q.Get(ctx, &before, `SELECT name, program FROM users WHERE id = ?`, id); err != nil {
			return err
		}
		if in.Name != nil || in.KeepName {
			if err := q.Exec(ctx, `UPDATE agent_programs SET name_declined = TRUE WHERE agent_id = ? AND user_id = ?`, id, id); err != nil {
				return err
			}
		}
		name := before.Name
		if in.Name != nil {
			var err error
			if name, err = line("Name", *in.Name, 1, 80); err != nil {
				return err
			}
		}
		program := before.Program
		if in.Program != nil {
			var err error
			if program, err = validateProgram(in.Program); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `UPDATE users SET name = ?, program = ?, updated_at = ? WHERE id = ?`, name, program, store.Now(), id); err != nil {
			return err
		}
		if err := q.Get(ctx, &u, `SELECT * FROM users WHERE id = ?`, id); err != nil {
			return err
		}
		if u.Kind == "agent" && u.OwnerID != nil {
			var owner string
			if err := q.Get(ctx, &owner, `SELECT name FROM users WHERE id = ?`, *u.OwnerID); err == nil {
				u.OwnerName = &owner
			} else if !store.NotFound(err) {
				return err
			}
		}
		var workspaces []string
		if err := q.Select(ctx, &workspaces, `SELECT workspace_id FROM workspace_members WHERE user_id = ?`, id); err != nil {
			return err
		}
		var events changes
		for _, w := range workspaces {
			events.add(Event{WorkspaceID: w, Kind: "member.updated"}, "name", before.Name, name)
			events.add(Event{WorkspaceID: w, Kind: "member.updated"}, "program", deref(before.Program), deref(program))
		}
		return s.record(ctx, q, a, events...)
	})
	return u, err
}

// Invitations

func (inv *Invitation) decode() {
	inv.Limited, inv.ProjectIDs = inv.ProjectsRaw != nil, []string{}
	if inv.Limited {
		inv.ProjectIDs = orEmpty(fromJSON[[]string](*inv.ProjectsRaw))
	}
}

const openInvitations = `accepted_at IS NULL AND expires_at > ?`

func (s *Service) Invitations(ctx context.Context, a Actor, workspaceID string) ([]Invitation, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canManage); err != nil {
		return nil, err
	}
	var out []Invitation
	// Expired ones stay in the list, so they can be renewed.
	err := q.Select(ctx, &out, `SELECT * FROM invitations WHERE workspace_id = ? AND accepted_at IS NULL ORDER BY id DESC`, workspaceID)
	for i := range out {
		out[i].decode()
	}
	return orEmpty(out), err
}

type InvitationInput struct {
	Email      string    `json:"email"`
	Role       string    `json:"role" enum:"admin,member,viewer"`
	ProjectIDs *[]string `json:"project_ids,omitempty" doc:"Limits the person to these projects"`
}

// invitationLink replaces the token of an invitation. The link is not stored,
// so it can be shown only once. It is mailed when the server sends email.
func (s *Service) invitationLink(ctx context.Context, q *store.Q, a Actor, w Workspace, inv *Invitation) (string, error) {
	// The mail holds names that anybody can choose, and the link says whether
	// the address has an account. Administrators know all accounts anyway.
	to, by := "invite-to:"+mailbox(inv.Email), "invite:"+a.UserID
	limits := []limit{{to, 5}}
	if !a.IsAdmin {
		limits = append(limits, limit{by, 50})
	}
	if _, err := s.limits.take(limits...); err != nil {
		return "", err
	}
	if !a.IsAdmin {
		if _, err := s.daily.take(limit{to, 15}, limit{by, 200}); err != nil {
			return "", fail(429, "rate_limited", "Too many invitations today. Try again tomorrow")
		}
	}
	token := randomToken("")
	inv.TokenHash, inv.ExpiresAt = hashToken(token), store.Now()+invitationLifetime.Milliseconds()
	if err := q.Exec(ctx, `UPDATE invitations SET token_hash = ?, expires_at = ? WHERE id = ?`, inv.TokenHash, inv.ExpiresAt, inv.ID); err != nil {
		return "", err
	}
	link := s.Cfg.BaseURL + "/invite/" + url.PathEscape(token)
	if s.Cfg.SMTPURL == "" {
		return link, nil
	}
	name, err := setting(ctx, q, "name", "")
	if err != nil {
		return "", err
	}
	name = firstNonEmpty(name, "Kura")
	var locales []string
	if err := q.Select(ctx, &locales, `SELECT locale FROM users WHERE email = ? OR id = ? ORDER BY CASE WHEN email = ? THEN 0 ELSE 1 END`,
		inv.Email, a.UserID, inv.Email); err != nil {
		return "", err
	}
	locale := ""
	if len(locales) > 0 {
		locale = locales[0]
	}
	return link, s.enqueue(ctx, q, "mail", invitationMail(name, inv.Email, locale, a.Name, w.Name, link, inv.ExpiresAt))
}

// Invite returns the invitation and its link. A new invitation replaces an open
// one for the same address.
func (s *Service) Invite(ctx context.Context, a Actor, workspaceID string, in InvitationInput) (Invitation, string, error) {
	if a.outsideConfined() {
		return Invitation{}, "", errOutsideScope
	}
	inv := Invitation{ID: store.NewID(), WorkspaceID: workspaceID, Role: in.Role, InvitedBy: &a.UserID, CreatedAt: store.Now()}
	var link string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		w, err := s.workspace(ctx, q, a, workspaceID, canManage)
		if err != nil {
			return err
		}
		if !oneOf(in.Role, "admin", "member", "viewer") {
			return invalid("Unknown role")
		}
		if inv.Email, err = normalEmail(in.Email); err != nil {
			return err
		}
		if in.ProjectIDs != nil {
			if in.Role == "admin" {
				return invalid("Only members and viewers can be limited to projects")
			}
			if len(*in.ProjectIDs) == 0 {
				return invalid("Choose at least one project")
			}
			if err := checkProjects(ctx, q, workspaceID, *in.ProjectIDs); err != nil {
				return err
			}
			inv.ProjectsRaw = optional(toJSON(*in.ProjectIDs))
		}
		inv.decode()
		if err := q.Lock(ctx, "workspaces", workspaceID); err != nil {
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
		if err := q.Insert(ctx, "invitations", "id, workspace_id, email, role, project_ids, token_hash, invited_by, expires_at, created_at",
			inv.ID, workspaceID, inv.Email, inv.Role, inv.ProjectsRaw, inv.ID, a.UserID, 0, inv.CreatedAt); err != nil {
			return err
		}
		if link, err = s.invitationLink(ctx, q, a, w, &inv); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "invitation.created", "invitation", inv.ID,
			map[string]any{"workspace_id": workspaceID, "email": inv.Email, "role": inv.Role, "project_ids": inv.ProjectIDs})
	})
	return inv, link, err
}

// managedInvitation loads an invitation that was not accepted yet, for people
// who manage its workspace.
func (s *Service) managedInvitation(ctx context.Context, q *store.Q, a Actor, id string) (Invitation, Workspace, error) {
	var inv Invitation
	if err := q.Get(ctx, &inv, `SELECT * FROM invitations WHERE id = ? AND accepted_at IS NULL`, id); err != nil {
		return inv, Workspace{}, orNotFound(err)
	}
	inv.decode()
	w, err := s.workspace(ctx, q, a, inv.WorkspaceID, canManage)
	return inv, w, err
}

// RenewInvitation makes a new link that lasts as long as a new invitation. The
// old one stops working.
func (s *Service) RenewInvitation(ctx context.Context, a Actor, id string) (Invitation, string, error) {
	if a.outsideConfined() {
		return Invitation{}, "", errOutsideScope
	}
	var inv Invitation
	var link string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var w Workspace
		var err error
		if inv, w, err = s.managedInvitation(ctx, q, a, id); err != nil {
			return err
		}
		if link, err = s.invitationLink(ctx, q, a, w, &inv); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "invitation.renewed", "invitation", id, map[string]any{"workspace_id": w.ID, "email": inv.Email})
	})
	return inv, link, err
}

func (s *Service) DeleteInvitation(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		inv, w, err := s.managedInvitation(ctx, q, a, id)
		if err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "invitation.deleted", "invitation", id, map[string]any{"workspace_id": w.ID, "email": inv.Email}); err != nil {
			return err
		}
		return q.Exec(ctx, `DELETE FROM invitations WHERE id = ?`, id)
	})
}

var errInvitationGone = fail(410, "expired", "This invitation has expired or was already used. Ask for a new one")

// openInvitation finds an invitation that can still be accepted.
func openInvitation(ctx context.Context, q *store.Q, token string) (Invitation, error) {
	var inv Invitation
	err := q.Get(ctx, &inv, `SELECT * FROM invitations WHERE token_hash = ? AND `+openInvitations, hashToken(token), store.Now())
	if store.NotFound(err) {
		return inv, errInvitationGone
	}
	inv.decode()
	return inv, err
}

type InvitationInfo struct {
	WorkspaceName string `db:"workspace_name" json:"workspace_name"`
	Email         string `db:"email" json:"email"`
	Role          string `db:"role" json:"role" enum:"admin,member,viewer"`
	HasAccount    bool   `db:"has_account" json:"has_account"`
	InvitedByName string `db:"invited_by_name" json:"invited_by_name"`
	ExpiresAt     int64  `db:"expires_at" json:"expires_at"`
}

// InvitationInfo shows an invitation to whoever holds its link.
func (s *Service) InvitationInfo(ctx context.Context, token string) (InvitationInfo, error) {
	q := s.DB.Q()
	inv, err := openInvitation(ctx, q, token)
	if err != nil {
		return InvitationInfo{}, err
	}
	var out InvitationInfo
	err = q.Get(ctx, &out, `SELECT w.name AS workspace_name, inv.email, inv.role, EXISTS (SELECT 1 FROM users u WHERE u.email = inv.email) AS has_account,
		COALESCE(b.name, '') AS invited_by_name, inv.expires_at
		FROM invitations inv JOIN workspaces w ON w.id = inv.workspace_id LEFT JOIN users b ON b.id = inv.invited_by WHERE inv.id = ?`, inv.ID)
	if store.NotFound(err) {
		err = errInvitationGone
	}
	return out, err
}

// AcceptInvitation joins with a link. The account needs the invited address.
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
		if email != inv.Email {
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
		return errInvitationGone
	}
	inv.decode()
	n, err = q.ExecN(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, limited, joined_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		inv.WorkspaceID, userID, inv.Role, inv.Limited, store.Now())
	if err != nil || n == 0 {
		return err // Already a member: their role stays as it is.
	}
	for _, id := range inv.ProjectIDs {
		// A project that was deleted or moved in the meantime is left out.
		if err := q.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role) SELECT id, CAST(? AS TEXT), 'member' FROM projects
			WHERE id = ? AND workspace_id = ? ON CONFLICT DO NOTHING`, userID, id, inv.WorkspaceID); err != nil {
			return err
		}
	}
	a := Actor{UserID: userID, Via: "web"}
	if err := s.audit(ctx, q, a, "member.joined", "user", userID, map[string]any{"workspace_id": inv.WorkspaceID, "role": inv.Role}); err != nil {
		return err
	}
	return s.record(ctx, q, a, Event{WorkspaceID: inv.WorkspaceID, Kind: "member.created", NewValue: &userID})
}

var defaultTemplates = []struct {
	name, icon string
	// sections are required once standards are on.
	sections []string
	body     string
}{
	{"Spec", "file-text", []string{"Problem", "Goals", "Solution", "Done when"}, `## Problem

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
	{"Decision", "scale", []string{"Context", "Decision", "Consequences"}, `**Date:** 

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
	{"Runbook", "wrench", []string{"When to use this", "Steps", "Check that it worked"}, `## When to use this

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
	{"Meeting notes", "users", []string{"Notes"}, `**Date:** 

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

package service

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

type Project struct {
	ID              string `db:"id" json:"id"`
	WorkspaceID     string `db:"workspace_id" json:"workspace_id"`
	Key             string `db:"key" json:"key"`
	Name            string `db:"name" json:"name"`
	Description     string `db:"description" json:"description"`
	Icon            string `db:"icon" json:"icon"`
	Visibility      string `db:"visibility" json:"visibility" enum:"workspace,private,public"`
	NextIssueNumber int64  `db:"next_issue_number" json:"-"`
	SprintsEnabled  bool   `db:"sprints_enabled" json:"sprints_enabled"`
	AgentApproval   bool   `db:"agent_approval" json:"agent_approval"`
	Rank            string `db:"rank" json:"rank"`
	ArchivedAt      *int64 `db:"archived_at" json:"archived_at"`
	CreatedAt       int64  `db:"created_at" json:"created_at"`
	UpdatedAt       int64  `db:"updated_at" json:"updated_at"`
	Access          string `db:"-" json:"access" enum:"read,write,manage"`
	IssueCount      int    `db:"issue_count" json:"issue_count"`
	DoneCount       int    `db:"done_count" json:"done_count"`
}

type ProjectDetail struct {
	Project
	Statuses    []Status        `json:"statuses"`
	Types       []IssueType     `json:"types"`
	Transitions []Transition    `json:"transitions"`
	Fields      []CustomField   `json:"fields"`
	Members     []ProjectMember `json:"members"`
	SpaceID     string          `json:"space_id"`
}

type Status struct {
	ID        string `db:"id" json:"id"`
	ProjectID string `db:"project_id" json:"project_id"`
	Name      string `db:"name" json:"name"`
	Slug      string `db:"slug" json:"slug"`
	Category  string `db:"category" json:"category" enum:"backlog,todo,in_progress,done"`
	Color     string `db:"color" json:"color"`
	Icon      string `db:"icon" json:"icon"`
	Rank      string `db:"rank" json:"rank"`
}

type IssueType struct {
	ID        string `db:"id" json:"id"`
	ProjectID string `db:"project_id" json:"project_id"`
	Name      string `db:"name" json:"name"`
	Icon      string `db:"icon" json:"icon"`
	Level     string `db:"level" json:"level" enum:"epic,standard,subtask"`
	Rank      string `db:"rank" json:"rank"`
}

type Transition struct {
	ID           string  `db:"id" json:"id"`
	ProjectID    string  `db:"project_id" json:"-"`
	FromStatusID *string `db:"from_status_id" json:"from_status_id"`
	ToStatusID   string  `db:"to_status_id" json:"to_status_id"`
	MinRole      string  `db:"min_role" json:"min_role" enum:"member,admin"`
}

type CustomField struct {
	ID           string   `db:"id" json:"id"`
	ProjectID    string   `db:"project_id" json:"project_id"`
	Name         string   `db:"name" json:"name"`
	Type         string   `db:"type" json:"type" enum:"text,number,date,checkbox,select,multi_select,user,url"`
	OptionsRaw   string   `db:"options" json:"-"`
	Options      []string `db:"-" json:"options"`
	HiddenRaw    string   `db:"hidden_options" json:"-"`
	Hidden       []string `db:"-" json:"hidden_options"`
	DefaultRaw   *string  `db:"default_value" json:"-"`
	DefaultValue any      `db:"-" json:"default_value"`
	Required     bool     `db:"required" json:"required"`
	Rank         string   `db:"rank" json:"rank"`
}

type ProjectMember struct {
	UserID string `db:"user_id" json:"user_id"`
	Role   string `db:"role" json:"role" enum:"lead,member,viewer"`
}

// Projects

func (s *Service) Projects(ctx context.Context, a Actor, workspaceID string, archived bool) ([]Project, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	f := filter{args: []any{a.UserID}}
	f.add("p.workspace_id = ?", workspaceID)
	f.add(levelSQL + " > 0")
	if !archived {
		f.add("p.archived_at IS NULL")
	}
	if a.limited() {
		f.in("p.id", a.Projects)
	}
	var rows []struct {
		Project
		AccessLevel int `db:"access_level"`
	}
	err := q.Select(ctx, &rows, `SELECT p.*, `+levelSQL+` AS access_level, COALESCE(c.total, 0) AS issue_count, COALESCE(c.done, 0) AS done_count
		FROM projects p `+projectJoins+`
		LEFT JOIN (SELECT project_id, COUNT(*) AS total, COUNT(resolved_at) AS done FROM issues
			WHERE deleted_at IS NULL AND archived_at IS NULL GROUP BY project_id) c ON c.project_id = p.id
		WHERE `+f.String()+` ORDER BY p.rank, p.id`, f.args...)
	out := make([]Project, len(rows))
	for i, r := range rows {
		r.Access = level(r.AccessLevel).String()
		out[i] = r.Project
	}
	return out, err
}

func (s *Service) Project(ctx context.Context, a Actor, id string) (ProjectDetail, error) {
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, id, canRead)
	if err != nil {
		return ProjectDetail{}, err
	}
	d := ProjectDetail{Project: acc.Project, Statuses: []Status{}, Types: []IssueType{}, Transitions: []Transition{}, Members: []ProjectMember{}}
	d.Access = acc.Level.String()
	if d.Fields, err = projectFields(ctx, q, id); err != nil {
		return d, err
	}
	for _, l := range []struct {
		dest  any
		query string
	}{
		{&d.Statuses, `SELECT * FROM statuses WHERE project_id = ? ORDER BY rank, id`},
		{&d.Types, `SELECT * FROM issue_types WHERE project_id = ? ORDER BY rank, id`},
		{&d.Transitions, `SELECT * FROM status_transitions WHERE project_id = ? ORDER BY id`},
		{&d.Members, `SELECT user_id, role FROM project_members WHERE project_id = ? ORDER BY user_id`},
	} {
		if err := q.Select(ctx, l.dest, l.query, id); err != nil {
			return d, err
		}
	}
	if err := q.Get(ctx, &d.SpaceID, `SELECT id FROM spaces WHERE project_id = ?`, id); err != nil {
		return d, err
	}
	err = q.Get(ctx, &d, `SELECT COUNT(*) AS issue_count, COUNT(resolved_at) AS done_count FROM issues
		WHERE project_id = ? AND deleted_at IS NULL AND archived_at IS NULL`, id)
	return d, err
}

// ProjectInput creates or changes a project.
type ProjectInput struct {
	Name           *string `json:"name,omitempty"`
	Key            *string `json:"key,omitempty"`
	Description    *string `json:"description,omitempty"`
	Icon           *string `json:"icon,omitempty"`
	Visibility     *string `json:"visibility,omitempty" enum:"workspace,private,public"`
	SprintsEnabled *bool   `json:"sprints_enabled,omitempty"`
	AgentApproval  *bool   `json:"agent_approval,omitempty"`
	Archived       *bool   `json:"archived,omitempty"`
	AfterID        *string `json:"after_id,omitempty"`
}

var keyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)

func (in ProjectInput) apply(p *Project) (err error) {
	if in.Name != nil {
		if p.Name, err = text("Project name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Key != nil {
		if p.Key = strings.ToUpper(strings.TrimSpace(*in.Key)); !keyRe.MatchString(p.Key) {
			return invalid("The key must be 2 to 10 letters and digits and start with a letter")
		}
	}
	if in.Description != nil {
		if p.Description, err = text("Description", *in.Description, 0, 5000); err != nil {
			return err
		}
	}
	if in.Icon != nil {
		if p.Icon, err = text("Icon", *in.Icon, 0, 40); err != nil {
			return err
		}
	}
	if in.Visibility != nil {
		if !oneOf(*in.Visibility, "workspace", "private", "public") {
			return invalid("Unknown visibility")
		}
		p.Visibility = *in.Visibility
	}
	if in.SprintsEnabled != nil {
		p.SprintsEnabled = *in.SprintsEnabled
	}
	if in.AgentApproval != nil {
		p.AgentApproval = *in.AgentApproval
	}
	if in.Archived != nil && *in.Archived != (p.ArchivedAt != nil) {
		p.ArchivedAt = nil
		if *in.Archived {
			now := store.Now()
			p.ArchivedAt = &now
		}
	}
	return nil
}

// suggestKey makes a key from initials, or from the start of a single word.
func suggestKey(name string) string {
	words := strings.FieldsFunc(strings.ToUpper(store.Normalize(name)), func(r rune) bool { return (r < 'A' || r > 'Z') && (r < '0' || r > '9') })
	var key string
	if len(words) == 1 {
		key = words[0][:min(3, len(words[0]))]
	} else {
		for _, w := range words[:min(4, len(words))] {
			key += w[:1]
		}
	}
	if !keyRe.MatchString(key) {
		return "PRJ"
	}
	return key
}

const keyTaken = "Another project uses or used this key"

// claimKey fails when another project in the workspace has, or had, the key.
func claimKey(ctx context.Context, q *store.Q, p Project) error {
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM project_keys WHERE workspace_id = ? AND key = ? AND project_id <> ?`, p.WorkspaceID, p.Key, p.ID); err != nil {
		return err
	}
	if n > 0 {
		return fail(409, "exists", keyTaken)
	}
	return nil
}

var defaultStatuses = []Status{
	{Name: "Backlog", Slug: "backlog", Category: "backlog", Color: "gray", Icon: "circle-dashed"},
	{Name: "Todo", Slug: "todo", Category: "todo", Color: "blue", Icon: "circle"},
	{Name: "In Progress", Slug: "in-progress", Category: "in_progress", Color: "amber", Icon: "circle-dot"},
	{Name: "In Review", Slug: "in-review", Category: "in_progress", Color: "purple", Icon: "circle-ellipsis"},
	{Name: "Done", Slug: "done", Category: "done", Color: "green", Icon: "circle-check"},
}

// The first standard type is the default for new issues.
var defaultTypes = []IssueType{
	{Name: "Epic", Icon: "zap", Level: "epic"},
	{Name: "Task", Icon: "square-check", Level: "standard"},
	{Name: "Story", Icon: "bookmark", Level: "standard"},
	{Name: "Bug", Icon: "bug", Level: "standard"},
	{Name: "Subtask", Icon: "list-tree", Level: "subtask"},
}

func (s *Service) CreateProject(ctx context.Context, a Actor, workspaceID string, in ProjectInput) (ProjectDetail, error) {
	now := store.Now()
	p := Project{ID: store.NewID(), WorkspaceID: workspaceID, Visibility: "workspace", CreatedAt: now, UpdatedAt: now}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite); err != nil {
			return err
		}
		if in.Name == nil {
			return invalid("Project name is required")
		}
		if in.Key != nil && *in.Key == "" {
			in.Key = nil
		}
		if err := in.apply(&p); err != nil {
			return err
		}
		if in.Key == nil {
			var taken []string
			if err := q.Select(ctx, &taken, `SELECT key FROM projects WHERE workspace_id = ? UNION SELECT key FROM project_keys WHERE workspace_id = ?`, workspaceID, workspaceID); err != nil {
				return err
			}
			p.Key = unique(suggestKey(p.Name), taken)
		}
		if err := claimKey(ctx, q, p); err != nil {
			return err
		}
		var err error
		if p.Rank, err = nextRank(ctx, q, "projects", "workspace_id = ?", workspaceID); err != nil {
			return err
		}
		if err := q.Insert(ctx, "projects", "id, workspace_id, key, name, description, icon, visibility, sprints_enabled, agent_approval, rank, archived_at, created_at, updated_at",
			p.ID, p.WorkspaceID, p.Key, p.Name, p.Description, p.Icon, p.Visibility, p.SprintsEnabled, p.AgentApproval, p.Rank, p.ArchivedAt, now, now); err != nil {
			return orConflict(err, keyTaken)
		}
		if err := q.Insert(ctx, "spaces", "id, workspace_id, project_id, name, created_at, updated_at", store.NewID(), workspaceID, p.ID, p.Name, now, now); err != nil {
			return err
		}
		if err := q.Insert(ctx, "project_members", "project_id, user_id, role", p.ID, a.UserID, "lead"); err != nil {
			return err
		}
		rank := ""
		for _, st := range defaultStatuses {
			if rank, err = store.RankBetween(rank, ""); err != nil {
				return err
			}
			if err := q.Insert(ctx, "statuses", statusColumns, store.NewID(), p.ID, st.Name, st.Slug, st.Category, st.Color, st.Icon, rank); err != nil {
				return err
			}
		}
		rank = ""
		for _, t := range defaultTypes {
			if rank, err = store.RankBetween(rank, ""); err != nil {
				return err
			}
			if err := q.Insert(ctx, "issue_types", typeColumns, store.NewID(), p.ID, t.Name, t.Icon, t.Level, rank); err != nil {
				return err
			}
		}
		return s.record(ctx, q, a, projectEvent(p, "project.created"))
	})
	if err != nil {
		return ProjectDetail{}, err
	}
	return s.Project(ctx, a, p.ID)
}

func (s *Service) UpdateProject(ctx context.Context, a Actor, id string, in ProjectInput) (ProjectDetail, error) {
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		// Locked before it is read, because the update writes every column.
		if err := q.Lock(ctx, "projects", id); err != nil {
			return err
		}
		acc, err := s.anyProject(ctx, q, a, id, canManage)
		if err != nil {
			return err
		}
		p := acc.Project
		if p.ArchivedAt != nil && (in.Archived == nil || *in.Archived) {
			return fail(409, "archived", "The project is archived")
		}
		if err := in.apply(&p); err != nil {
			return err
		}
		if in.AfterID != nil {
			if p.Rank, err = rankAfter(ctx, q, "projects", id, *in.AfterID, "workspace_id = ?", p.WorkspaceID); err != nil {
				return err
			}
		}
		if p.Key != acc.Project.Key {
			if err := claimKey(ctx, q, p); err != nil {
				return err
			}
			if err := q.Exec(ctx, `DELETE FROM project_keys WHERE workspace_id = ? AND key = ?`, p.WorkspaceID, p.Key); err != nil {
				return err
			}
			if err := q.Insert(ctx, "project_keys", "workspace_id, key, project_id", p.WorkspaceID, acc.Project.Key, id); err != nil {
				return err
			}
		}
		now := store.Now()
		if err := q.Exec(ctx, `UPDATE projects SET key = ?, name = ?, description = ?, icon = ?, visibility = ?, sprints_enabled = ?, agent_approval = ?,
			rank = ?, archived_at = ?, updated_at = ? WHERE id = ?`,
			p.Key, p.Name, p.Description, p.Icon, p.Visibility, p.SprintsEnabled, p.AgentApproval, p.Rank, p.ArchivedAt, now, id); err != nil {
			return orConflict(err, keyTaken)
		}
		if err := q.Exec(ctx, `UPDATE spaces SET name = ?, updated_at = ? WHERE project_id = ? AND name <> ?`, p.Name, now, id, p.Name); err != nil {
			return err
		}
		if p.Visibility != acc.Project.Visibility {
			if err := s.audit(ctx, q, a, "project.visibility", "project", id, map[string]any{"from": acc.Project.Visibility, "to": p.Visibility}); err != nil {
				return err
			}
		}
		return s.record(ctx, q, a, projectEvent(p, "project.updated"))
	})
	if err != nil {
		return ProjectDetail{}, err
	}
	return s.Project(ctx, a, id)
}

func (s *Service) DeleteProject(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.anyProject(ctx, q, a, id, canManage)
		if err != nil {
			return err
		}
		// Announced before the delete, while the audience is still known.
		if err := s.announce(ctx, q, a, projectEvent(acc.Project, "project.deleted")); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM projects WHERE id = ?`, id); err != nil {
			return err
		}
		return s.audit(ctx, q, a, "project.deleted", "project", id, map[string]any{"key": acc.Project.Key, "name": acc.Project.Name})
	})
}

// changeProject runs fn for a project the caller manages and records the event
// fn returns.
func (s *Service) changeProject(ctx context.Context, a Actor, id string, fn func(q *store.Q, p Project) (Event, error)) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, id, canManage)
		if err != nil {
			return err
		}
		if err := q.Lock(ctx, "projects", id); err != nil {
			return err
		}
		e, err := fn(q, acc.Project)
		if err != nil {
			return err
		}
		return s.record(ctx, q, a, e)
	})
}

func (s *Service) SetProjectMember(ctx context.Context, a Actor, id, userID, role string) (ProjectMember, error) {
	err := s.changeProject(ctx, a, id, func(q *store.Q, p Project) (Event, error) {
		e := projectEvent(p, "project.updated").changed("members", nil, &userID)
		if !oneOf(role, "lead", "member", "viewer") {
			return e, invalid("Unknown role")
		}
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM workspace_members WHERE workspace_id = ? AND user_id = ?`, p.WorkspaceID, userID); err != nil {
			return e, err
		}
		if n == 0 {
			return e, errNotFound
		}
		return e, q.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role) VALUES (?, ?, ?)
			ON CONFLICT (project_id, user_id) DO UPDATE SET role = excluded.role`, id, userID, role)
	})
	return ProjectMember{UserID: userID, Role: role}, err
}

func (s *Service) RemoveProjectMember(ctx context.Context, a Actor, id, userID string) error {
	return s.changeProject(ctx, a, id, func(q *store.Q, p Project) (Event, error) {
		return projectEvent(p, "project.updated").changed("members", &userID, nil),
			q.Exec(ctx, `DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, id, userID)
	})
}

// projectOf finds the project of a status, type or other part of a project.
// The caller must still check access to it.
func projectOf(ctx context.Context, q *store.Q, table, id string) (string, error) {
	var projectID string
	err := q.Get(ctx, &projectID, "SELECT project_id FROM "+table+" WHERE id = ?", id)
	return projectID, orNotFound(err)
}

// Statuses

const statusColumns = "id, project_id, name, slug, category, color, icon, rank"

type StatusInput struct {
	Name     *string `json:"name,omitempty"`
	Category *string `json:"category,omitempty" enum:"backlog,todo,in_progress,done"`
	Color    *string `json:"color,omitempty"`
	Icon     *string `json:"icon,omitempty"`
	AfterID  *string `json:"after_id,omitempty"`
}

func (in StatusInput) apply(st *Status) (err error) {
	if in.Name != nil {
		if st.Name, err = text("Status name", *in.Name, 1, 40); err != nil {
			return err
		}
	}
	if in.Category != nil {
		if !oneOf(*in.Category, "backlog", "todo", "in_progress", "done") {
			return invalid("Unknown category")
		}
		st.Category = *in.Category
	}
	if in.Color != nil {
		if st.Color, err = text("Color", *in.Color, 0, 20); err != nil {
			return err
		}
	}
	if in.Icon != nil {
		st.Icon, err = text("Icon", *in.Icon, 0, 40)
	}
	return err
}

func statusSlug(ctx context.Context, q *store.Q, st Status) (string, error) {
	var taken []string
	err := q.Select(ctx, &taken, `SELECT slug FROM statuses WHERE project_id = ? AND id <> ?`, st.ProjectID, st.ID)
	return unique(firstNonEmpty(slugify(st.Name), "status"), taken), err
}

func (s *Service) CreateStatus(ctx context.Context, a Actor, projectID string, in StatusInput) (Status, error) {
	st := Status{ID: store.NewID(), ProjectID: projectID, Category: "todo"}
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		if in.Name == nil {
			return e, invalid("Status name is required")
		}
		if err := in.apply(&st); err != nil {
			return e, err
		}
		if st.Slug, err = statusSlug(ctx, q, st); err != nil {
			return e, err
		}
		if in.AfterID == nil {
			// Next to its own kind, so Done stays the last column.
			var after []string
			if err := q.Select(ctx, &after, `SELECT id FROM statuses WHERE project_id = ? AND category = ? ORDER BY rank DESC LIMIT 1`, projectID, st.Category); err != nil {
				return e, err
			}
			if len(after) > 0 {
				in.AfterID = &after[0]
			}
		}
		if in.AfterID == nil {
			st.Rank, err = nextRank(ctx, q, "statuses", "project_id = ?", projectID)
		} else {
			st.Rank, err = rankAfter(ctx, q, "statuses", st.ID, *in.AfterID, "project_id = ?", projectID)
		}
		if err != nil {
			return e, err
		}
		return projectEvent(p, "status.created").changed("", nil, &st.Name),
			q.Insert(ctx, "statuses", statusColumns, st.ID, st.ProjectID, st.Name, st.Slug, st.Category, st.Color, st.Icon, st.Rank)
	})
	return st, err
}

func (s *Service) UpdateStatus(ctx context.Context, a Actor, id string, in StatusInput) (Status, error) {
	var st Status
	projectID, err := projectOf(ctx, s.DB.Q(), "statuses", id)
	if err != nil {
		return st, err
	}
	err = s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		if err := q.Get(ctx, &st, `SELECT * FROM statuses WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		before := st
		if err := in.apply(&st); err != nil {
			return e, err
		}
		if st.Name != before.Name {
			if st.Slug, err = statusSlug(ctx, q, st); err != nil {
				return e, err
			}
		}
		if in.AfterID != nil {
			if st.Rank, err = rankAfter(ctx, q, "statuses", id, *in.AfterID, "project_id = ?", projectID); err != nil {
				return e, err
			}
		}
		if err := q.Exec(ctx, `UPDATE statuses SET name = ?, slug = ?, category = ?, color = ?, icon = ?, rank = ? WHERE id = ?`,
			st.Name, st.Slug, st.Category, st.Color, st.Icon, st.Rank, id); err != nil {
			return e, err
		}
		if st.Category != before.Category {
			if err := openAndDone(ctx, q, projectID); err != nil {
				return e, err
			}
			if err := s.refileIssues(ctx, q, a, p, id, st); err != nil {
				return e, err
			}
		}
		return projectEvent(p, "status.updated").changed("", &before.Name, &st.Name), nil
	})
	return st, err
}

// openAndDone keeps a project usable: issues need somewhere to start and to end.
func openAndDone(ctx context.Context, q *store.Q, projectID string) error {
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(DISTINCT CASE WHEN category = 'done' THEN 1 ELSE 0 END) FROM statuses WHERE project_id = ?`, projectID)
	if err == nil && n < 2 {
		return fail(409, "needed", "A project needs at least one open status and one done status")
	}
	return err
}

// refileIssues puts every issue with status from into status to and brings
// resolved_at in line with the category.
func (s *Service) refileIssues(ctx context.Context, q *store.Q, a Actor, p Project, from string, to Status) error {
	var issues []struct {
		ID         string `db:"id"`
		ResolvedAt *int64 `db:"resolved_at"`
	}
	if err := q.Select(ctx, &issues, `SELECT id, resolved_at FROM issues WHERE project_id = ? AND status_id = ?`, p.ID, from); err != nil {
		return err
	}
	now := store.Now()
	var resolved any = now
	if to.Category != "done" {
		resolved = nil
	}
	if err := q.Exec(ctx, `UPDATE issues SET status_id = ?, resolved_at = CASE WHEN resolved_at IS NOT NULL AND ? = 'done' THEN resolved_at ELSE ? END,
		revision = revision + 1, updated_at = ? WHERE project_id = ? AND status_id = ?`, to.ID, to.Category, resolved, now, p.ID, from); err != nil {
		return err
	}
	var events []Event
	for _, is := range issues {
		if from != to.ID {
			e := issueEvent(p, is.ID, "issue.updated").changed("status_id", &from, &to.ID)
			e.Quiet = true
			events = append(events, e)
		}
		if kind := resolution(is.ResolvedAt != nil, to.Category == "done"); kind != "" {
			events = append(events, issueEvent(p, is.ID, kind))
		}
	}
	return s.record(ctx, q, a, events...)
}

// resolution names the event for a change between open and done.
func resolution(before, after bool) string {
	switch {
	case !before && after:
		return "issue.resolved"
	case before && !after:
		return "issue.reopened"
	}
	return ""
}

func needReplacement(what string) error {
	return fail(409, "in_use", "Issues still use this "+what+". Choose a replacement")
}

// DeleteStatus removes a status. Its issues go to moveTo, which is required
// when there are any.
func (s *Service) DeleteStatus(ctx context.Context, a Actor, id, moveTo string) error {
	projectID, err := projectOf(ctx, s.DB.Q(), "statuses", id)
	if err != nil {
		return err
	}
	return s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		var st, to Status
		if err := q.Get(ctx, &st, `SELECT * FROM statuses WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		if moveTo != "" {
			err := q.Get(ctx, &to, `SELECT * FROM statuses WHERE id = ? AND project_id = ? AND id <> ?`, moveTo, projectID, id)
			if store.NotFound(err) {
				return e, invalid("The replacement must be another status of this project")
			}
			if err != nil {
				return e, err
			}
			if err := s.refileIssues(ctx, q, a, p, id, to); err != nil {
				return e, err
			}
		}
		var used int
		if err := q.Get(ctx, &used, `SELECT COUNT(*) FROM issues WHERE status_id = ?`, id); err != nil {
			return e, err
		}
		if used > 0 {
			return e, needReplacement("status")
		}
		if err := q.Exec(ctx, `DELETE FROM statuses WHERE id = ?`, id); err != nil {
			return e, err
		}
		return projectEvent(p, "status.deleted").changed("", &st.Name, nil), openAndDone(ctx, q, projectID)
	})
}

// Issue types

const typeColumns = "id, project_id, name, icon, level, rank"

type TypeInput struct {
	Name    *string `json:"name,omitempty"`
	Icon    *string `json:"icon,omitempty"`
	Level   *string `json:"level,omitempty" enum:"epic,standard,subtask"`
	AfterID *string `json:"after_id,omitempty"`
}

func (in TypeInput) apply(t *IssueType) (err error) {
	if in.Name != nil {
		if t.Name, err = text("Type name", *in.Name, 1, 40); err != nil {
			return err
		}
	}
	if in.Level != nil {
		if !oneOf(*in.Level, "epic", "standard", "subtask") {
			return invalid("Unknown level")
		}
		t.Level = *in.Level
	}
	if in.Icon != nil {
		t.Icon, err = text("Icon", *in.Icon, 0, 40)
	}
	return err
}

const typeTaken = "This project already has a type with this name"

func (s *Service) CreateType(ctx context.Context, a Actor, projectID string, in TypeInput) (IssueType, error) {
	t := IssueType{ID: store.NewID(), ProjectID: projectID, Level: "standard"}
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		if in.Name == nil {
			return e, invalid("Type name is required")
		}
		if err := in.apply(&t); err != nil {
			return e, err
		}
		if in.AfterID == nil {
			t.Rank, err = nextRank(ctx, q, "issue_types", "project_id = ?", projectID)
		} else {
			t.Rank, err = rankAfter(ctx, q, "issue_types", t.ID, *in.AfterID, "project_id = ?", projectID)
		}
		if err != nil {
			return e, err
		}
		return projectEvent(p, "type.created").changed("", nil, &t.Name),
			orConflict(q.Insert(ctx, "issue_types", typeColumns, t.ID, projectID, t.Name, t.Icon, t.Level, t.Rank), typeTaken)
	})
	return t, err
}

func (s *Service) UpdateType(ctx context.Context, a Actor, id string, in TypeInput) (IssueType, error) {
	var t IssueType
	projectID, err := projectOf(ctx, s.DB.Q(), "issue_types", id)
	if err != nil {
		return t, err
	}
	err = s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		if err := q.Get(ctx, &t, `SELECT * FROM issue_types WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		before := t
		if err := in.apply(&t); err != nil {
			return e, err
		}
		if in.AfterID != nil {
			if t.Rank, err = rankAfter(ctx, q, "issue_types", id, *in.AfterID, "project_id = ?", projectID); err != nil {
				return e, err
			}
		}
		if t.Level != before.Level {
			// Existing issues could break the parent rules of the new level.
			var used int
			if err := q.Get(ctx, &used, `SELECT COUNT(*) FROM issues WHERE type_id = ?`, id); err != nil {
				return e, err
			}
			if used > 0 {
				return e, fail(409, "in_use", "The level cannot change while issues use this type")
			}
		}
		if err := q.Exec(ctx, `UPDATE issue_types SET name = ?, icon = ?, level = ?, rank = ? WHERE id = ?`, t.Name, t.Icon, t.Level, t.Rank, id); err != nil {
			return e, orConflict(err, typeTaken)
		}
		return projectEvent(p, "type.updated").changed("", &before.Name, &t.Name), hasStandardType(ctx, q, projectID)
	})
	return t, err
}

func hasStandardType(ctx context.Context, q *store.Q, projectID string) error {
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(*) FROM issue_types WHERE project_id = ? AND level = 'standard'`, projectID)
	if err == nil && n == 0 {
		return fail(409, "needed", "A project needs at least one standard type")
	}
	return err
}

// DeleteType removes a type. Its issues get moveTo, a type of the same level,
// which is required when there are any.
func (s *Service) DeleteType(ctx context.Context, a Actor, id, moveTo string) error {
	projectID, err := projectOf(ctx, s.DB.Q(), "issue_types", id)
	if err != nil {
		return err
	}
	return s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		var t IssueType
		if err := q.Get(ctx, &t, `SELECT * FROM issue_types WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		if moveTo != "" {
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM issue_types WHERE id = ? AND project_id = ? AND level = ? AND id <> ?`, moveTo, projectID, t.Level, id); err != nil {
				return e, err
			}
			if n == 0 {
				return e, invalid("The replacement must be another type of the same level in this project")
			}
			var issues []string
			if err := q.Select(ctx, &issues, `SELECT id FROM issues WHERE type_id = ?`, id); err != nil {
				return e, err
			}
			if err := q.Exec(ctx, `UPDATE issues SET type_id = ?, revision = revision + 1, updated_at = ? WHERE type_id = ?`, moveTo, store.Now(), id); err != nil {
				return e, err
			}
			events := make([]Event, len(issues))
			for i, issueID := range issues {
				events[i] = issueEvent(p, issueID, "issue.updated").changed("type_id", &id, &moveTo)
			}
			if err := s.record(ctx, q, a, events...); err != nil {
				return e, err
			}
		}
		var used int
		if err := q.Get(ctx, &used, `SELECT COUNT(*) FROM issues WHERE type_id = ?`, id); err != nil {
			return e, err
		}
		if used > 0 {
			return e, needReplacement("type")
		}
		if err := q.Exec(ctx, `DELETE FROM issue_types WHERE id = ?`, id); err != nil {
			return e, err
		}
		return projectEvent(p, "type.deleted").changed("", &t.Name, nil), hasStandardType(ctx, q, projectID)
	})
}

// Transitions

type TransitionInput struct {
	FromStatusID string `json:"from_status_id,omitempty" doc:"Empty means any status"`
	ToStatusID   string `json:"to_status_id"`
	MinRole      string `json:"min_role,omitempty" enum:"member,admin"`
}

// SetTransitions replaces the transition rules. An empty list allows every move.
func (s *Service) SetTransitions(ctx context.Context, a Actor, projectID string, in []TransitionInput) ([]Transition, error) {
	out := []Transition{}
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		var statuses []string
		if err := q.Select(ctx, &statuses, `SELECT id FROM statuses WHERE project_id = ?`, projectID); err != nil {
			return e, err
		}
		if err := q.Exec(ctx, `DELETE FROM status_transitions WHERE project_id = ?`, projectID); err != nil {
			return e, err
		}
		seen := map[[2]string]bool{}
		for _, t := range in {
			if t.MinRole == "" {
				t.MinRole = "member"
			}
			if !slices.Contains(statuses, t.ToStatusID) || (t.FromStatusID != "" && !slices.Contains(statuses, t.FromStatusID)) {
				return e, invalid("A transition uses a status that is not in this project")
			}
			if !oneOf(t.MinRole, "member", "admin") {
				return e, invalid("Unknown role")
			}
			move := [2]string{t.FromStatusID, t.ToStatusID}
			if seen[move] {
				return e, invalid("The same transition is listed twice")
			}
			seen[move] = true
			row := Transition{ID: store.NewID(), ProjectID: projectID, FromStatusID: optional(t.FromStatusID), ToStatusID: t.ToStatusID, MinRole: t.MinRole}
			if err := q.Insert(ctx, "status_transitions", "id, project_id, from_status_id, to_status_id, min_role",
				row.ID, projectID, row.FromStatusID, row.ToStatusID, row.MinRole); err != nil {
				return e, err
			}
			out = append(out, row)
		}
		return projectEvent(p, "project.updated").changed("transitions", nil, nil), nil
	})
	return out, err
}

// checkTransition fails when the project's rules do not allow the move.
func checkTransition(ctx context.Context, q *store.Q, acc projectAccess, from, to string) error {
	var rules []Transition
	if err := q.Select(ctx, &rules, `SELECT * FROM status_transitions WHERE project_id = ?`, acc.Project.ID); err != nil {
		return err
	}
	for _, r := range rules {
		if r.ToStatusID == to && (r.FromStatusID == nil || *r.FromStatusID == from) && (r.MinRole == "member" || acc.Level >= canManage) {
			return nil
		}
	}
	if len(rules) == 0 {
		return nil
	}
	return fail(409, "transition", "The project's rules do not allow this status change")
}

// Custom fields

type FieldInput struct {
	Name         *string   `json:"name,omitempty"`
	Type         *string   `json:"type,omitempty" enum:"text,number,date,checkbox,select,multi_select,user,url"`
	Options      *[]string `json:"options,omitempty"`
	DefaultValue any       `json:"default_value,omitempty" doc:"An empty text clears the default"`
	Required     *bool     `json:"required,omitempty"`
	AfterID      *string   `json:"after_id,omitempty"`
}

func projectFields(ctx context.Context, q *store.Q, projectID string) ([]CustomField, error) {
	var out []CustomField
	err := q.Select(ctx, &out, `SELECT * FROM custom_fields WHERE project_id = ? ORDER BY rank, id`, projectID)
	for i := range out {
		out[i].decode()
	}
	return orEmpty(out), err
}

func (f *CustomField) decode() {
	f.Options = orEmpty(fromJSON[[]string](f.OptionsRaw))
	f.Hidden = orEmpty(fromJSON[[]string](f.HiddenRaw))
	f.DefaultValue = nil
	if f.DefaultRaw != nil {
		f.DefaultValue = fromJSON[any](*f.DefaultRaw)
	}
}

func (in FieldInput) apply(f *CustomField) (err error) {
	if in.Name != nil {
		if f.Name, err = text("Field name", *in.Name, 1, 60); err != nil {
			return err
		}
	}
	if in.Options != nil {
		f.Options = []string{}
		for _, o := range *in.Options {
			if o, err = text("Option", o, 1, 100); err != nil {
				return err
			}
			if slices.Contains(f.Options, o) {
				return invalid("The option " + o + " is listed twice")
			}
			f.Options = append(f.Options, o)
		}
	}
	if choice := f.Type == "select" || f.Type == "multi_select"; choice != (len(f.Options) > 0) {
		if choice {
			return invalid("Add at least one option")
		}
		return invalid("Only select fields have options")
	}
	f.OptionsRaw = toJSON(f.Options)
	if in.DefaultValue != nil {
		f.DefaultRaw = nil
		if !isEmptyValue(in.DefaultValue) {
			f.DefaultRaw = optional(toJSON(in.DefaultValue))
		}
	}
	if in.Required != nil {
		f.Required = *in.Required
	}
	f.decode()
	if f.DefaultRaw != nil {
		return f.check(f.DefaultValue)
	}
	return nil
}

func isEmptyValue(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	}
	return false
}

// check validates a decoded JSON value against the field's type. Whether a user
// exists is checked where values are stored.
func (f *CustomField) check(v any) error {
	ok := false
	str, isText := v.(string)
	switch f.Type {
	case "text":
		ok = isText && len(str) <= 5000
	case "number":
		_, ok = v.(float64)
	case "checkbox":
		_, ok = v.(bool)
	case "date":
		ok = isText && date(f.Name, str) == nil
	case "select":
		ok = isText && slices.Contains(f.Options, str)
	case "multi_select":
		var list []any
		list, ok = v.([]any)
		for _, item := range list {
			o, isText := item.(string)
			ok = ok && isText && slices.Contains(f.Options, o)
		}
	case "user":
		ok = isText
	case "url":
		u, err := url.Parse(str)
		ok = isText && err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(str) <= 2000
	}
	if !ok {
		return invalid(f.Name + " has a value that does not fit its type")
	}
	return nil
}

const fieldTaken = "This project already has a field with this name"

func (s *Service) CreateField(ctx context.Context, a Actor, projectID string, in FieldInput) (CustomField, error) {
	f := CustomField{ID: store.NewID(), ProjectID: projectID, Type: deref(in.Type)}
	err := s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		if in.Name == nil {
			return e, invalid("Field name is required")
		}
		if !oneOf(f.Type, "text", "number", "date", "checkbox", "select", "multi_select", "user", "url") {
			return e, invalid("Unknown field type")
		}
		if err := in.apply(&f); err != nil {
			return e, err
		}
		if in.AfterID == nil {
			f.Rank, err = nextRank(ctx, q, "custom_fields", "project_id = ?", projectID)
		} else {
			f.Rank, err = rankAfter(ctx, q, "custom_fields", f.ID, *in.AfterID, "project_id = ?", projectID)
		}
		if err != nil {
			return e, err
		}
		return projectEvent(p, "field.created").changed("", nil, &f.Name),
			orConflict(q.Insert(ctx, "custom_fields", "id, project_id, name, type, options, default_value, required, rank",
				f.ID, projectID, f.Name, f.Type, f.OptionsRaw, f.DefaultRaw, f.Required, f.Rank), fieldTaken)
	})
	return f, err
}

func (s *Service) UpdateField(ctx context.Context, a Actor, id string, in FieldInput) (CustomField, error) {
	var f CustomField
	projectID, err := projectOf(ctx, s.DB.Q(), "custom_fields", id)
	if err != nil {
		return f, err
	}
	err = s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		if err := q.Get(ctx, &f, `SELECT * FROM custom_fields WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		f.decode()
		before := f
		if in.Type != nil && *in.Type != f.Type {
			return e, invalid("The type of a field cannot change. Create a new field")
		}
		if err := in.apply(&f); err != nil {
			return e, err
		}
		if err := optionsInUse(ctx, q, before, f); err != nil {
			return e, err
		}
		if in.AfterID != nil {
			if f.Rank, err = rankAfter(ctx, q, "custom_fields", id, *in.AfterID, "project_id = ?", projectID); err != nil {
				return e, err
			}
		}
		return projectEvent(p, "field.updated").changed("", &before.Name, &f.Name),
			orConflict(q.Exec(ctx, `UPDATE custom_fields SET name = ?, options = ?, default_value = ?, required = ?, rank = ? WHERE id = ?`,
				f.Name, f.OptionsRaw, f.DefaultRaw, f.Required, f.Rank, id), fieldTaken)
	})
	return f, err
}

// optionsInUse fails when an option was removed that issues still have.
func optionsInUse(ctx context.Context, q *store.Q, before, after CustomField) error {
	removed := slices.DeleteFunc(slices.Clone(before.Options), func(o string) bool { return slices.Contains(after.Options, o) })
	if len(removed) == 0 {
		return nil
	}
	var values []string
	if err := q.Select(ctx, &values, `SELECT DISTINCT value FROM custom_field_values WHERE field_id = ?`, after.ID); err != nil {
		return err
	}
	for _, raw := range values {
		chosen := []any{fromJSON[any](raw)}
		if list, ok := chosen[0].([]any); ok {
			chosen = list
		}
		for _, o := range removed {
			if slices.Contains(chosen, any(o)) {
				return fail(409, "in_use", "Issues still use the option "+o)
			}
		}
	}
	return nil
}

func (s *Service) DeleteField(ctx context.Context, a Actor, id string) error {
	projectID, err := projectOf(ctx, s.DB.Q(), "custom_fields", id)
	if err != nil {
		return err
	}
	return s.changeProject(ctx, a, projectID, func(q *store.Q, p Project) (e Event, err error) {
		var name string
		if err := q.Get(ctx, &name, `SELECT name FROM custom_fields WHERE id = ?`, id); err != nil {
			return e, orNotFound(err)
		}
		return projectEvent(p, "field.deleted").changed("", &name, nil), q.Exec(ctx, `DELETE FROM custom_fields WHERE id = ?`, id)
	})
}

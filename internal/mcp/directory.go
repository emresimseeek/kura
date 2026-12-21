package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

type project struct {
	ID             string `json:"id"`
	Key            string `json:"key"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	WorkspaceID    string `json:"workspace_id"`
	Access         string `json:"access"`
	SprintsEnabled bool   `json:"sprints_enabled"`
	Standards      bool   `json:"standards_enabled"`
	IssueCount     int    `json:"task_count"`
	DoneCount      int    `json:"done_count"`
	ArchivedAt     string `json:"archived_at,omitempty"`
}

func projectView(p service.Project) project {
	return project{p.ID, p.Key, p.Name, p.Description, p.WorkspaceID, p.Access, p.SprintsEnabled, p.StandardsEnabled, p.IssueCount, p.DoneCount, atPtr(p.ArchivedAt)}
}

type named struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category,omitempty"`
	Level    string `json:"level,omitempty"`
	Type     string `json:"type,omitempty"`
	Role     string `json:"role,omitempty"`
	Options  any    `json:"options,omitempty"`
}

type projectDetail struct {
	project
	Statuses []named  `json:"statuses"`
	Types    []named  `json:"types"`
	Fields   []named  `json:"custom_fields,omitempty"`
	Members  []named  `json:"members,omitempty"`
	Sprints  []sprint `json:"sprints,omitempty"`
	SpaceID  string   `json:"wiki_space_id"`
}

func (c *call) projectDetail(ctx context.Context, d service.ProjectDetail) (any, error) {
	out := projectDetail{project: projectView(d.Project), Statuses: []named{}, Types: []named{}, SpaceID: d.SpaceID}
	for _, s := range d.Statuses {
		out.Statuses = append(out.Statuses, named{ID: s.ID, Name: s.Name, Category: s.Category})
	}
	for _, t := range d.Types {
		out.Types = append(out.Types, named{ID: t.ID, Name: t.Name, Level: t.Level})
	}
	for _, f := range d.Fields {
		v := named{ID: f.ID, Name: f.Name, Type: f.Type}
		if len(f.Options) > 0 {
			v.Options = f.Options
		}
		out.Fields = append(out.Fields, v)
	}
	if len(d.Members) > 0 {
		people, err := c.people(ctx, d.WorkspaceID)
		if err != nil {
			return nil, err
		}
		for _, m := range d.Members {
			out.Members = append(out.Members, named{ID: m.UserID, Name: people[m.UserID], Role: m.Role})
		}
	}
	sprints, err := c.sprints(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	for _, s := range sprints {
		if s.State != "closed" {
			out.Sprints = append(out.Sprints, sprintView(s))
		}
	}
	return out, nil
}

type workspace struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
	Role string `json:"role"`
}

func (c *call) workspaceViews(ctx context.Context) ([]workspace, error) {
	all, err := c.workspaces(ctx)
	out := []workspace{}
	for _, w := range all {
		out = append(out, workspace{w.ID, w.Slug, w.Name, w.Role})
	}
	return out, err
}

type inWorkspace struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace name or ID; needed when there are several"`
}

func (t *toolset) directory() {
	add(t, "whoami", reads, "Who the API key acts as, what it may do, and the workspaces it reaches.",
		func(ctx context.Context, c *call, _ struct{}) (any, error) {
			me, err := c.s.Me(ctx, c.a)
			if err != nil {
				return nil, err
			}
			spaces, err := c.workspaceViews(ctx)
			if err != nil {
				return nil, err
			}
			out := map[string]any{"id": me.ID, "name": me.Name, "kind": me.Kind, "email": me.Email, "scopes": c.a.Scopes, "workspaces": spaces}
			if c.a.Limited {
				out["limited_to_project_ids"] = c.a.Projects
			}
			return out, nil
		})
	add(t, "list_workspaces", reads, "List the workspaces you can reach.",
		func(ctx context.Context, c *call, _ struct{}) (any, error) {
			spaces, err := c.workspaceViews(ctx)
			return map[string]any{"workspaces": spaces}, err
		})
	add(t, "list_workspace_members", reads, "List people and agents of a workspace, for example to find an assignee.",
		func(ctx context.Context, c *call, in inWorkspace) (any, error) {
			w, err := c.workspace(ctx, in.Workspace)
			if err != nil {
				return nil, err
			}
			members, err := c.s.Members(ctx, c.a, w.ID)
			if err != nil {
				return nil, err
			}
			type member struct {
				UserID string `json:"user_id"`
				Name   string `json:"name"`
				Kind   string `json:"kind"`
				Email  string `json:"email,omitempty"`
				Role   string `json:"role"`
			}
			out := []member{}
			for _, m := range members {
				out = append(out, member{m.User.ID, m.User.Name, m.User.Kind, deref(m.User.Email), m.Role})
			}
			return map[string]any{"members": out}, nil
		})

	type list struct {
		Workspace string `json:"workspace,omitempty" jsonschema:"workspace name or ID; all workspaces when not given"`
		Archived  bool   `json:"include_archived,omitempty"`
	}
	add(t, "list_projects", reads, "List projects with their keys and task counts.",
		func(ctx context.Context, c *call, in list) (any, error) {
			all, err := c.allProjects(ctx, in.Workspace)
			if err != nil {
				return nil, err
			}
			out := []project{}
			for _, p := range all {
				if in.Archived || p.ArchivedAt == nil {
					out = append(out, projectView(p))
				}
			}
			return map[string]any{"projects": out}, nil
		})
	type get struct {
		Project   string `json:"project" jsonschema:"project key, name or ID"`
		Workspace string `json:"workspace,omitempty"`
	}
	add(t, "get_project", reads, "Read a project's statuses, issue types, custom fields, members and open sprints.",
		func(ctx context.Context, c *call, in get) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			d, err := c.s.Project(ctx, c.a, p.ID)
			if err != nil {
				return nil, err
			}
			return c.projectDetail(ctx, d)
		})
	type create struct {
		inWorkspace
		Name        string  `json:"name"`
		Key         *string `json:"key,omitempty" jsonschema:"2 to 10 letters and digits; made from the name when not given"`
		Description *string `json:"description,omitempty"`
		Icon        *string `json:"icon,omitempty" jsonschema:"Lucide icon name"`
	}
	add(t, "create_project", adds, "Create a project in a workspace.",
		func(ctx context.Context, c *call, in create) (any, error) {
			w, err := c.workspace(ctx, in.Workspace)
			if err != nil {
				return nil, err
			}
			d, err := c.s.CreateProject(ctx, c.a, w.ID, service.ProjectInput{Name: &in.Name, Key: in.Key, Description: in.Description, Icon: in.Icon})
			if err != nil {
				return nil, err
			}
			return c.projectDetail(ctx, d)
		})
	type edit struct {
		Project     string  `json:"project" jsonschema:"project key, name or ID"`
		Workspace   string  `json:"workspace,omitempty"`
		Name        *string `json:"name,omitempty"`
		Description *string `json:"description,omitempty"`
		Icon        *string `json:"icon,omitempty" jsonschema:"Lucide icon name"`
	}
	add(t, "update_project", changes, "Change the name, description or icon of a project you manage.",
		func(ctx context.Context, c *call, in edit) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			d, err := c.s.UpdateProject(ctx, c.a, p.ID, service.ProjectInput{Name: in.Name, Description: in.Description, Icon: in.Icon})
			if err != nil {
				return nil, err
			}
			return projectView(d.Project), nil
		})

	add(t, "list_workspace_labels", reads, "List the labels of a workspace.",
		func(ctx context.Context, c *call, in inWorkspace) (any, error) {
			w, err := c.workspace(ctx, in.Workspace)
			if err != nil {
				return nil, err
			}
			labels, err := c.labels(ctx, w.ID)
			return map[string]any{"labels": labels}, err
		})
	type label struct {
		inWorkspace
		Name  string  `json:"name"`
		Color *string `json:"color,omitempty" jsonschema:"gray, red, orange, amber, green, teal, blue, indigo, purple or pink"`
	}
	add(t, "create_label", adds, "Create a label in a workspace.",
		func(ctx context.Context, c *call, in label) (any, error) {
			w, err := c.workspace(ctx, in.Workspace)
			if err != nil {
				return nil, err
			}
			return c.s.CreateLabel(ctx, c.a, w.ID, service.LabelInput{Name: &in.Name, Color: in.Color})
		})
	type dropLabel struct {
		inWorkspace
		Label string `json:"label" jsonschema:"label name or ID"`
	}
	add(t, "delete_label", deletes, "Delete a label from a workspace you manage, and so from every task and page. To take it off one task use detach_label_from_task.",
		func(ctx context.Context, c *call, in dropLabel) (any, error) {
			w, err := c.workspace(ctx, in.Workspace)
			if err != nil {
				return nil, err
			}
			ids, err := c.labelIDs(ctx, w.ID, []string{in.Label})
			if err != nil {
				return nil, err
			}
			return done, c.s.DeleteLabel(ctx, c.a, ids[0])
		})
}

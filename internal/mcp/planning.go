package mcp

import (
	"context"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

type sprint struct {
	ID         string  `json:"id"`
	ProjectID  string  `json:"project_id"`
	Name       string  `json:"name"`
	Goal       string  `json:"goal,omitempty"`
	State      string  `json:"state"`
	StartDate  string  `json:"start_date,omitempty"`
	EndDate    string  `json:"end_date,omitempty"`
	ClosedAt   string  `json:"closed_at,omitempty"`
	TaskCount  int     `json:"task_count"`
	DoneCount  int     `json:"done_count"`
	Points     float64 `json:"points"`
	DonePoints float64 `json:"done_points"`
}

func sprintView(s service.Sprint) sprint {
	return sprint{s.ID, s.ProjectID, s.Name, s.Goal, s.State, deref(s.StartDate), deref(s.EndDate), atPtr(s.ClosedAt),
		s.IssueCount, s.DoneCount, s.Points, s.DonePoints}
}

type inProject struct {
	Project   string `json:"project" jsonschema:"project key, name or ID"`
	Workspace string `json:"workspace,omitempty"`
}

type sprintRef struct {
	Sprint    string `json:"sprint" jsonschema:"sprint ID, or with a project its name or active"`
	Project   string `json:"project,omitempty" jsonschema:"project key, name or ID; needed for a name"`
	Workspace string `json:"workspace,omitempty"`
}

// sprintOf finds a sprint by ID anywhere, or by name in the given project.
func (c *call) sprintOf(ctx context.Context, ref sprintRef) (service.Sprint, error) {
	if ref.Project != "" {
		p, err := c.project(ctx, ref.Project, ref.Workspace)
		if err != nil {
			return service.Sprint{}, err
		}
		return c.sprint(ctx, p.ID, ref.Sprint)
	}
	projects, err := c.allProjects(ctx, ref.Workspace)
	if err != nil {
		return service.Sprint{}, err
	}
	for _, p := range projects {
		sprints, err := c.sprints(ctx, p.ID)
		if err != nil {
			return service.Sprint{}, err
		}
		for _, s := range sprints {
			if s.ID == ref.Sprint {
				return s, nil
			}
		}
	}
	return service.Sprint{}, refuse("No sprint has this ID. To use a name, give the project too")
}

func (t *toolset) planning() {
	add(t, "list_sprints", reads, "List the sprints of a project with their progress.",
		func(ctx context.Context, c *call, in inProject) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			sprints, err := c.sprints(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			out := []sprint{}
			for _, s := range sprints {
				out = append(out, sprintView(s))
			}
			return map[string]any{"sprints": out, "sprints_enabled": p.SprintsEnabled}, nil
		})
	type create struct {
		inProject
		Name      string  `json:"name"`
		Goal      *string `json:"goal,omitempty"`
		StartDate *string `json:"start_date,omitempty" jsonschema:"date as YYYY-MM-DD"`
		EndDate   *string `json:"end_date,omitempty" jsonschema:"date as YYYY-MM-DD"`
	}
	add(t, "create_sprint", adds, "Plan a new sprint in a project.",
		func(ctx context.Context, c *call, in create) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			s, err := c.s.CreateSprint(ctx, c.a, p.ID, service.SprintInput{Name: &in.Name, Goal: in.Goal, StartDate: in.StartDate, EndDate: in.EndDate})
			if err != nil {
				return nil, err
			}
			return sprintView(s), nil
		})
	type start struct {
		sprintRef
		StartDate *string `json:"start_date,omitempty" jsonschema:"date as YYYY-MM-DD; keeps the planned one"`
		EndDate   *string `json:"end_date,omitempty" jsonschema:"date as YYYY-MM-DD; keeps the planned one"`
	}
	add(t, "start_sprint", changes, "Make a planned sprint the active one.",
		func(ctx context.Context, c *call, in start) (any, error) {
			s, err := c.sprintOf(ctx, in.sprintRef)
			if err != nil {
				return nil, err
			}
			if s, err = c.s.StartSprint(ctx, c.a, s.ID, in.StartDate, in.EndDate); err != nil {
				return nil, err
			}
			return sprintView(s), nil
		})
	type end struct {
		sprintRef
		MoveOpenTo string `json:"move_open_to,omitempty" jsonschema:"planned sprint (name or ID) for unfinished tasks; absent takes them out of sprints"`
	}
	add(t, "close_sprint", changes, "End the active sprint and carry unfinished tasks over.",
		func(ctx context.Context, c *call, in end) (any, error) {
			s, err := c.sprintOf(ctx, in.sprintRef)
			if err != nil {
				return nil, err
			}
			to := ""
			if in.MoveOpenTo != "" && !strings.EqualFold(in.MoveOpenTo, "none") {
				if to, err = c.sprintID(ctx, s.ProjectID, in.MoveOpenTo); err != nil {
					return nil, err
				}
			}
			if s, err = c.s.CloseSprint(ctx, c.a, s.ID, to); err != nil {
				return nil, err
			}
			return sprintView(s), nil
		})
}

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
	Project   string `json:"project" jsonschema:"key, name or ID"`
	Workspace string `json:"workspace,omitempty"`
}

type sprintRef struct {
	Sprint    string `json:"sprint" jsonschema:"ID, or with project its name or active"`
	Project   string `json:"project,omitempty" jsonschema:"needed for a name"`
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
	add(t, "list_sprints", reads, "Sprints of a project with dates, goal and progress.",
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
		StartDate *string `json:"start_date,omitempty" jsonschema:"YYYY-MM-DD"`
		EndDate   *string `json:"end_date,omitempty" jsonschema:"YYYY-MM-DD"`
	}
	add(t, "create_sprint", adds, "Plan a sprint in a project that works in sprints, then put tasks into it with update_tasks.",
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
	type change struct {
		sprintRef
		Name      *string `json:"name,omitempty"`
		Goal      *string `json:"goal,omitempty"`
		StartDate *string `json:"start_date,omitempty"`
		EndDate   *string `json:"end_date,omitempty"`
	}
	add(t, "update_sprint", changes, "Change the name, goal or dates of a planned or active sprint.",
		func(ctx context.Context, c *call, in change) (any, error) {
			s, err := c.sprintOf(ctx, in.sprintRef)
			if err != nil {
				return nil, err
			}
			if s, err = c.s.UpdateSprint(ctx, c.a, s.ID, service.SprintInput{Name: in.Name, Goal: in.Goal, StartDate: in.StartDate, EndDate: in.EndDate}); err != nil {
				return nil, err
			}
			return sprintView(s), nil
		})
	type start struct {
		sprintRef
		StartDate *string `json:"start_date,omitempty" jsonschema:"YYYY-MM-DD; keeps the planned one"`
		EndDate   *string `json:"end_date,omitempty" jsonschema:"YYYY-MM-DD; keeps the planned one"`
	}
	add(t, "start_sprint", changes, "Start a planned sprint when the team begins it. A project has one active sprint.",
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
		MoveOpenTo string `json:"move_open_to,omitempty" jsonschema:"planned sprint for unfinished tasks; absent takes them out of sprints"`
	}
	add(t, "close_sprint", changes, "End the active sprint and say where its unfinished tasks go.",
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
	type report struct {
		inProject
		Sprint string `json:"sprint,omitempty" jsonschema:"name, ID or active"`
	}
	add(t, "get_sprint_report", reads, "How sprints go. With sprint: its burndown, the open work at the end of each day against the ideal. Without: what the last ten closed sprints planned and finished, to judge how much fits into the next one.",
		func(ctx context.Context, c *call, in report) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			if in.Sprint == "" {
				velocity, err := c.s.Velocity(ctx, c.a, p.ID)
				return map[string]any{"velocity": velocity}, err
			}
			s, err := c.sprint(ctx, p.ID, in.Sprint)
			if err != nil {
				return nil, err
			}
			burndown, err := c.s.Burndown(ctx, c.a, s.ID)
			return map[string]any{"sprint": sprintView(s), "burndown": burndown}, err
		})
}

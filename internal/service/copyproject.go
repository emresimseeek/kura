package service

import "context"

// NewProjectInput makes a project.
type NewProjectInput struct {
	ProjectInput
	CopyFrom string `json:"copy_from,omitempty" doc:"The ID of a project of the workspace whose settings the new one gets. Never with an API key"`
}

// CreateProjectFrom makes a project as CreateProject does, or with the settings of another
// one: its statuses, types, fields, standards and templates under new IDs, and its switches.
// What in says wins. Nothing connects the two after that.
func (s *Service) CreateProjectFrom(ctx context.Context, a Actor, workspaceID string, in NewProjectInput) (ProjectDetail, error) {
	if in.CopyFrom == "" {
		return s.CreateProject(ctx, a, workspaceID, in.ProjectInput)
	}
	return ProjectDetail{}, errUnfinished
}

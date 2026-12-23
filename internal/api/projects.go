package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

// deletePath is for things whose issues move to a replacement.
type deletePath struct {
	ID     string `path:"id"`
	MoveTo string `query:"move_to"`
}

func registerProjects(r *router) {
	route(r, "GET", "/workspaces/{id}/projects", "List projects", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Archived bool `query:"archived" doc:"Include archived projects"`
	}) ([]service.Project, error) {
		return r.s.Projects(ctx, a, in.ID, in.Archived)
	})
	route(r, "POST", "/workspaces/{id}/projects", "Create a project", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.NewProjectInput
	}) (service.ProjectDetail, error) {
		return r.s.CreateProjectFrom(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/projects/{id}", "Get a project", func(ctx context.Context, a service.Actor, in *IDPath) (service.ProjectDetail, error) {
		return r.s.Project(ctx, a, in.ID)
	})
	route(r, "PATCH", "/projects/{id}", "Update a project", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ProjectInput
	}) (service.ProjectDetail, error) {
		return r.s.UpdateProject(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/projects/{id}", "Delete a project", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteProject(ctx, a, in.ID)
	})
	route(r, "POST", "/projects/{id}/move", "Move a project", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.MoveProjectInput
	}) (service.MovedProject, error) {
		return r.s.MoveProject(ctx, a, in.ID, in.Body)
	})
	route(r, "PUT", "/projects/{id}/members/{user_id}", "Set a project member", func(ctx context.Context, a service.Actor, in *struct {
		MemberPath
		Body struct {
			Role string `json:"role" enum:"lead,member,viewer"`
		}
	}) (service.ProjectMember, error) {
		return r.s.SetProjectMember(ctx, a, in.ID, in.UserID, in.Body.Role)
	})
	action(r, "DELETE", "/projects/{id}/members/{user_id}", "Remove a project member", func(ctx context.Context, a service.Actor, in *MemberPath) error {
		return r.s.RemoveProjectMember(ctx, a, in.ID, in.UserID)
	})

	type statusBody struct {
		IDPath
		Body service.StatusInput
	}
	route(r, "POST", "/projects/{id}/statuses", "Create a status", func(ctx context.Context, a service.Actor, in *statusBody) (service.Status, error) {
		return r.s.CreateStatus(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/statuses/{id}", "Update a status", func(ctx context.Context, a service.Actor, in *statusBody) (service.Status, error) {
		return r.s.UpdateStatus(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/statuses/{id}", "Delete a status", func(ctx context.Context, a service.Actor, in *deletePath) error {
		return r.s.DeleteStatus(ctx, a, in.ID, in.MoveTo)
	})

	type typeBody struct {
		IDPath
		Body service.TypeInput
	}
	route(r, "POST", "/projects/{id}/types", "Create an issue type", func(ctx context.Context, a service.Actor, in *typeBody) (service.IssueType, error) {
		return r.s.CreateType(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/types/{id}", "Update an issue type", func(ctx context.Context, a service.Actor, in *typeBody) (service.IssueType, error) {
		return r.s.UpdateType(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/types/{id}", "Delete an issue type", func(ctx context.Context, a service.Actor, in *deletePath) error {
		return r.s.DeleteType(ctx, a, in.ID, in.MoveTo)
	})
	route(r, "PUT", "/projects/{id}/transitions", "Set transitions", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body []service.TransitionInput
	}) ([]service.Transition, error) {
		return r.s.SetTransitions(ctx, a, in.ID, in.Body)
	})

	type fieldBody struct {
		IDPath
		Body service.FieldInput
	}
	route(r, "POST", "/projects/{id}/fields", "Create a custom field", func(ctx context.Context, a service.Actor, in *fieldBody) (service.CustomField, error) {
		return r.s.CreateField(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/fields/{id}", "Update a custom field", func(ctx context.Context, a service.Actor, in *fieldBody) (service.CustomField, error) {
		return r.s.UpdateField(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/fields/{id}", "Delete a custom field", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteField(ctx, a, in.ID)
	})
}

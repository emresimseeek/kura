package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

type TypePath struct {
	ID     string `path:"id"`
	TypeID string `path:"type_id"`
}

func registerStandards(r *router) {
	route(r, "GET", "/workspaces/{id}/standards", "List workspace standards", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.WorkspaceStandard, error) {
		return r.s.WorkspaceStandards(ctx, a, in.ID)
	})
	route(r, "POST", "/workspaces/{id}/standards", "Create a workspace standard", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.WorkspaceStandardInput
	}) (service.WorkspaceStandard, error) {
		return r.s.CreateStandard(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/workspaces/{id}/standards/incomplete", "Count what is incomplete in a workspace", func(ctx context.Context, a service.Actor, in *IDPath) (service.WorkspaceIncomplete, error) {
		return r.s.WorkspaceIncomplete(ctx, a, in.ID)
	})
	route(r, "PATCH", "/standards/{id}", "Update a workspace standard", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.WorkspaceStandardInput
	}) (service.WorkspaceStandard, error) {
		return r.s.UpdateStandard(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/standards/{id}", "Delete a workspace standard", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteStandard(ctx, a, in.ID)
	})

	route(r, "GET", "/projects/{id}/standards", "List project standards", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ProjectStandard, error) {
		return r.s.ProjectStandards(ctx, a, in.ID)
	})
	route(r, "GET", "/projects/{id}/standards/incomplete", "Count what is incomplete in a project", func(ctx context.Context, a service.Actor, in *IDPath) (service.IncompleteCount, error) {
		return r.s.ProjectIncomplete(ctx, a, in.ID)
	})
	route(r, "PUT", "/projects/{id}/standards/{type_id}", "Set a project standard", func(ctx context.Context, a service.Actor, in *struct {
		TypePath
		Body service.StandardInput
	}) (service.ProjectStandard, error) {
		return r.s.SetProjectStandard(ctx, a, in.ID, in.TypeID, in.Body)
	})
	action(r, "DELETE", "/projects/{id}/standards/{type_id}", "Remove a project standard", func(ctx context.Context, a service.Actor, in *TypePath) error {
		return r.s.DeleteProjectStandard(ctx, a, in.ID, in.TypeID)
	})
}

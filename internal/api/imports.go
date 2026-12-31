package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

type importNotesQuery struct {
	IDPath
	Reason string `query:"reason"`
	Limit  int    `query:"limit"`
	Before string `query:"before"`
}

func registerImports(r *router) {
	route(r, "POST", "/workspaces/{id}/import-connections", "Connect an external import source", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ImportConnectionInput
	}) (service.ImportConnection, error) {
		return r.s.ConnectImport(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/import-connections/{id}/projects", "List projects from an import source", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ImportSourceProject, error) {
		return r.s.ImportSourceProjects(ctx, a, in.ID)
	})
	route(r, "POST", "/import-connections/{id}/check", "Start a dry run for an import", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ImportCheckInput
	}) (service.ImportRun, error) {
		return r.s.StartImportCheck(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/imports/{id}", "Get an import run or dry-run result", func(ctx context.Context, a service.Actor, in *IDPath) (service.ImportRun, error) {
		return r.s.ImportRunView(ctx, a, in.ID)
	})
	route(r, "PATCH", "/imports/{id}/mapping", "Update mapping choices on a dry run", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.JiraMappingInput
	}) (service.ImportRun, error) {
		return r.s.UpdateImportMapping(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/imports/{id}/notes", "List notes from an import run", func(ctx context.Context, a service.Actor, in *importNotesQuery) ([]service.ImportNote, error) {
		return r.s.ImportNotes(ctx, a, in.ID, in.Reason, in.Limit, in.Before)
	})
}

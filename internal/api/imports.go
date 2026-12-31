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
	route(r, "GET", "/workspaces/{id}/import-connections", "List external import connections", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ImportConnection, error) {
		return r.s.ImportConnectionViews(ctx, a, in.ID)
	})
	route(r, "POST", "/workspaces/{id}/import-connections", "Connect an external import source", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ImportConnectionInput
	}) (service.ImportConnection, error) {
		return r.s.ConnectImport(ctx, a, in.ID, in.Body)
	})
	route(r, "GET", "/import-connections/{id}", "Get an import connection without its token", func(ctx context.Context, a service.Actor, in *IDPath) (service.ImportConnection, error) {
		return r.s.ImportConnection(ctx, a, in.ID)
	})
	route(r, "PUT", "/import-connections/{id}/token", "Replace the token of an import connection", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			Token string `json:"token"`
		}
	}) (service.ImportConnection, error) {
		return r.s.UpdateImportConnectionToken(ctx, a, in.ID, in.Body.Token)
	})
	action(r, "DELETE", "/import-connections/{id}", "Delete an import connection and its token", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteImportConnection(ctx, a, in.ID)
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
	route(r, "GET", "/workspaces/{id}/imports", "List import runs and dry runs in a workspace", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ImportRun, error) {
		return r.s.ImportRunViews(ctx, a, in.ID)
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
	route(r, "POST", "/imports/{id}/start", "Start a Jira import from a finished dry run or rerun a finished import", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.JiraStartInput
	}) (service.ImportRun, error) {
		return r.s.StartImport(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/imports/{id}/stop", "Stop a running or waiting import", func(ctx context.Context, a service.Actor, in *IDPath) (service.ImportRun, error) {
		return r.s.StopImportRun(ctx, a, in.ID)
	})
	route(r, "POST", "/imports/{id}/resume", "Resume a stopped or failed import", func(ctx context.Context, a service.Actor, in *IDPath) (service.ImportRun, error) {
		return r.s.ResumeImportRun(ctx, a, in.ID)
	})
	action(r, "DELETE", "/imports/{id}", "Delete an import run and its notes", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteImport(ctx, a, in.ID)
	})
	route(r, "GET", "/imports/{id}/report", "Get the comparison report for an import run", func(ctx context.Context, a service.Actor, in *IDPath) (service.JiraImportReport, error) {
		return r.s.ImportReportView(ctx, a, in.ID)
	})
}

package api

import (
	"context"
	"net/http"

	"github.com/emresimseeek/kura/internal/service"
)

type ProjectEnvPath struct {
	ID   string `path:"id"`
	Name string `path:"name"`
}

func registerBuilds(r *router) {
	route(r, "GET", "/projects/{id}/env", "List project dummy environment variables", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ProjectEnvVar, error) {
		return r.s.ListProjectEnv(ctx, a, in.ID)
	})
	route(r, "PUT", "/projects/{id}/env/{name}", "Set a project dummy environment variable", func(ctx context.Context, a service.Actor, in *struct {
		ProjectEnvPath
		Body service.ProjectEnvInput
	}) (service.ProjectEnvVar, error) {
		return r.s.SetProjectEnv(ctx, a, in.ID, in.Name, in.Body)
	})
	action(r, "DELETE", "/projects/{id}/env/{name}", "Delete a project dummy environment variable", func(ctx context.Context, a service.Actor, in *ProjectEnvPath) error {
		return r.s.DeleteProjectEnv(ctx, a, in.ID, in.Name)
	})

	route(r, "GET", "/runners/{id}/builds", "List builds on a runner", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.AgentBuild, error) {
		return r.s.RunnerBuilds(ctx, a, in.ID)
	})
	route(r, "GET", "/projects/{id}/builds", "List builds in a project", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.AgentBuild, error) {
		return r.s.ProjectBuilds(ctx, a, in.ID)
	})
	route(r, "PUT", "/projects/{id}/builds/order", "Reorder waiting builds in a project", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.OrderBuildsInput
	}) ([]string, error) {
		return r.s.OrderProjectBuilds(ctx, a, in.ID, in.Body.TaskIDs)
	})

	runnerRoute(r, http.MethodPost, "/runner/builds", "Report build states from a runner", maxJSON, func(ctx context.Context, ra service.RunnerActor, in *struct{ Body service.RunnerBuildsInput }) (struct{}, error) {
		return struct{}{}, r.s.RecordRunnerBuilds(ctx, ra, in.Body)
	})
}

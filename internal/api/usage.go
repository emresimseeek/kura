package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/emresimseeek/kura/internal/service"
)

// maxUsage is room for 50 runs with some models each.
const maxUsage = 64 << 10

func registerUsage(r *router) {
	op := operation("PUT", "/usage", "Report the tokens of runs (deprecated)")
	op.Deprecated = true
	op.Description = "Deprecated; removed in 3.0. Accepts the previous token report body, checks the agent key, stores nothing, and answers {saved: 0, refused: []}."
	op.MaxBodyBytes = maxUsage
	huma.Register(r.API, op, func(ctx context.Context, in *struct{ Body service.UsageInput }) (*reply[service.UsageSaved], error) {
		out, err := r.s.SaveUsage(ctx, ActorOf(ctx), in.Body)
		if err != nil {
			return nil, r.failure(err)
		}
		return &reply[service.UsageSaved]{out}, nil
	})
	route(r, "GET", "/projects/{id}/usage", "Report the tokens of a project", func(ctx context.Context, a service.Actor, in *IDPath) (service.UsageReport, error) {
		return r.s.ProjectUsage(ctx, a, in.ID)
	})
	route(r, "GET", "/projects/{id}/usage/pulls", "Report the tokens per merged pull request", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.PullUsageQuery
	}) (service.PullUsageReport, error) {
		return r.s.ProjectPullUsage(ctx, a, in.ID, in.PullUsageQuery)
	})
	route(r, "GET", "/workspaces/{id}/usage", "Report the tokens of a workspace", func(ctx context.Context, a service.Actor, in *IDPath) (service.UsageReport, error) {
		return r.s.WorkspaceUsage(ctx, a, in.ID)
	})
}

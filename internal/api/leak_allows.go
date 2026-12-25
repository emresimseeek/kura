package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

type leakAllowPath struct {
	ID      string `path:"id"`
	AllowID string `path:"allowId"`
}

func registerLeakAllows(r *router) {
	route(r, "GET", "/projects/{id}/leak-allows", "List secret-guard allowlist patterns", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ProjectLeakAllow, error) {
		return r.s.ListProjectLeakAllows(ctx, a, in.ID)
	})
	route(r, "POST", "/projects/{id}/leak-allows", "Add a secret-guard allowlist pattern", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.ProjectLeakAllowInput
	}) (service.ProjectLeakAllow, error) {
		return r.s.AddProjectLeakAllow(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/projects/{id}/leak-allows/{allowId}", "Delete a secret-guard allowlist pattern", func(ctx context.Context, a service.Actor, in *leakAllowPath) error {
		return r.s.DeleteProjectLeakAllow(ctx, a, in.ID, in.AllowID)
	})
}

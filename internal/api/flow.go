package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func registerFlow(r *router) {
	route(r, "GET", "/projects/{id}/flow", "Report how work flows", func(ctx context.Context, a service.Actor, in *IDPath) (service.Flow, error) {
		return r.s.Flow(ctx, a, in.ID)
	})
}

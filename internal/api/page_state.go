package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func registerPageState(r *router) {
	route(r, "PUT", "/pages/{id}/confirmation", "Confirm a page", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body struct {
			Revision int64 `json:"revision" doc:"The version that you read. Refused with 409 when it is not the present one"`
		}
	}) (service.PageDetail, error) {
		return r.s.ConfirmPage(ctx, a, in.ID, in.Body.Revision)
	})
	action(r, "DELETE", "/pages/{id}/confirmation", "Take the confirmation of a page back", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.UnconfirmPage(ctx, a, in.ID)
	})
}

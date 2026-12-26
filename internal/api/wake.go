package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/emresimseeek/kura/internal/service"
)

const maxWakeBody = 64 << 10

func registerWake(r *router) {
	route(r, http.MethodGet, "/me/api-keys/{id}/wake-key", "Get wake key status", func(ctx context.Context, a service.Actor, in *IDPath) (service.WakeKeyStatus, error) {
		return r.s.WakeKeyStatus(ctx, a, in.ID)
	})
	route(r, http.MethodPost, "/me/api-keys/{id}/wake-key", "Create or replace a wake key", func(ctx context.Context, a service.Actor, in *IDPath) (service.WakeKeyCreated, error) {
		return r.s.CreateWakeKey(ctx, a, in.ID)
	})
	action(r, http.MethodDelete, "/me/api-keys/{id}/wake-key", "Delete a wake key", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteWakeKey(ctx, a, in.ID)
	})

	op := operation(http.MethodPost, "/wake/poll", "Poll for waiting items")
	op.MaxBodyBytes = maxWakeBody
	huma.Register(r.API, op, func(ctx context.Context, in *struct{ Body service.WakePollInput }) (*reply[service.WakePollOutput], error) {
		out, err := r.s.PollWake(ctx, WakeOf(ctx), in.Body)
		if err != nil {
			return nil, r.failure(err)
		}
		return &reply[service.WakePollOutput]{out}, nil
	})

	wroteOp := operation(http.MethodPost, "/wake/wrote", "Note conversation session")
	wroteOp.DefaultStatus = http.StatusNoContent
	wroteOp.MaxBodyBytes = maxWakeBody
	huma.Register(r.API, wroteOp, func(ctx context.Context, in *struct{ Body service.WakeWroteInput }) (*struct{}, error) {
		return nil, r.failure(r.s.NoteWakeWrote(ctx, WakeOf(ctx), in.Body))
	})
}

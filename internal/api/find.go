package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/emresimseeek/kura/internal/service"
)

func registerFind(r *router) {
	type searchReply struct {
		Total string `header:"X-Total-Count" doc:"Number of matching results, or \"1000+\" when more than 1000 match"`
		Body  []service.SearchHit
	}
	huma.Register(r.API, operation("GET", "/workspaces/{id}/search", "Search"), func(ctx context.Context, in *struct {
		IDPath
		service.SearchInput
	}) (*searchReply, error) {
		list, err := r.s.SearchPage(ctx, ActorOf(ctx), in.ID, in.SearchInput, 0, 0)
		if err != nil {
			return nil, r.failure(err)
		}
		tellAction(ctx)
		return &searchReply{Total: list.TotalText(), Body: list.Items}, nil
	})
	route(r, "GET", "/me/notifications", "List notifications", func(ctx context.Context, a service.Actor, in *struct {
		service.NotificationQuery
	}) (service.NotificationList, error) {
		return r.s.Notifications(ctx, a, in.NotificationQuery)
	})
	action(r, "POST", "/me/notifications/read", "Mark notifications", func(ctx context.Context, a service.Actor, in *struct {
		Body struct {
			IDs  []string `json:"ids,omitempty"`
			All  bool     `json:"all,omitempty"`
			Read *bool    `json:"read,omitempty" doc:"false marks as unread"`
		}
	}) error {
		return r.s.MarkNotifications(ctx, a, in.Body.IDs, in.Body.All, in.Body.Read == nil || *in.Body.Read)
	})
	action(r, "DELETE", "/me/notifications", "Delete notifications", func(ctx context.Context, a service.Actor, in *struct {
		IDs  []string `query:"ids"`
		Read bool     `query:"read" doc:"Those already read"`
		All  bool     `query:"all"`
	}) error {
		return r.s.DeleteNotifications(ctx, a, in.IDs, in.Read, in.All)
	})
	route(r, "GET", "/workspaces/{id}/trash", "List the trash", func(ctx context.Context, a service.Actor, in *IDPath) (service.Trash, error) {
		return r.s.Trash(ctx, a, in.ID)
	})
}

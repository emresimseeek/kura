package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func registerConversations(r *router) {
	route(r, "GET", "/workspaces/{id}/conversations", "List conversations", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.ConversationQuery
	}) (service.ConversationList, error) {
		return r.s.Conversations(ctx, a, in.ID, in.ConversationQuery)
	})
	route(r, "GET", "/conversations/{id}", "List messages in an agent conversation", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Before string `query:"before"`
		Limit  int    `query:"limit" minimum:"1" maximum:"100" default:"50"`
	}) (service.ConversationMessagesPage, error) {
		return r.s.ConversationMessages(ctx, a, in.ID, in.Before, in.Limit)
	})
}

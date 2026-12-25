package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

type MemberPath struct {
	ID     string `path:"id"`
	UserID string `path:"user_id"`
}

type nameBody struct {
	ID   string `path:"id"`
	Body struct {
		Name string `json:"name"`
	}
}

func registerWorkspaces(r *router) {
	route(r, "GET", "/workspaces", "List workspaces", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.Workspace, error) {
		return r.s.Workspaces(ctx, a)
	})
	route(r, "POST", "/workspaces", "Create a workspace", func(ctx context.Context, a service.Actor, in *struct{ Body service.WorkspaceInput }) (service.Workspace, error) {
		return r.s.CreateWorkspace(ctx, a, in.Body)
	})
	route(r, "PATCH", "/workspaces/{id}", "Update a workspace", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.WorkspaceInput
	}) (service.Workspace, error) {
		return r.s.UpdateWorkspace(ctx, a, in.ID, in.Body)
	})
	action(r, "DELETE", "/workspaces/{id}", "Delete a workspace", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteWorkspace(ctx, a, in.ID)
	})

	route(r, "GET", "/workspaces/{id}/members", "List members", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Member, error) {
		return r.s.Members(ctx, a, in.ID)
	})
	route(r, "GET", "/workspaces/{id}/agents", "List runner agents", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.WorkspaceAgent, error) {
		return r.s.WorkspaceAgents(ctx, a, in.ID)
	})
	route(r, "GET", "/workspaces/{id}/connections", "List connected programs", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Connection, error) {
		return r.s.WorkspaceConnections(ctx, a, in.ID)
	})
	route(r, "PATCH", "/workspaces/{id}/members/{user_id}", "Update a member", func(ctx context.Context, a service.Actor, in *struct {
		MemberPath
		Body service.MemberInput
	}) (service.Member, error) {
		return r.s.UpdateMember(ctx, a, in.ID, in.UserID, in.Body)
	})
	action(r, "DELETE", "/workspaces/{id}/members/{user_id}", "Remove a member", func(ctx context.Context, a service.Actor, in *MemberPath) error {
		return r.s.RemoveMember(ctx, a, in.ID, in.UserID)
	})
	route(r, "GET", "/workspaces/{id}/people", "List people", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Person, error) {
		return r.s.People(ctx, a, in.ID)
	})
	route(r, "GET", "/workspaces/{id}/activity", "List activity", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		service.ActivityQuery
	}) ([]service.Activity, error) {
		return r.s.Activity(ctx, a, in.ID, in.ActivityQuery)
	})
	route(r, "GET", "/workspaces/{id}/home", "Show the start page", func(ctx context.Context, a service.Actor, in *IDPath) (service.Home, error) {
		return r.s.Home(ctx, a, in.ID)
	})
	route(r, "GET", "/workspaces/{id}/needs-you", "List what waits for you", func(ctx context.Context, a service.Actor, in *IDPath) (service.NeedsYou, error) {
		return r.s.NeedsYou(ctx, a, in.ID)
	})
	route(r, "POST", "/workspaces/{id}/agents", "Create an agent", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.CreateAgentInput
	}) (service.Member, error) {
		return r.s.CreateAgentWith(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/agents/{id}", "Change the name or program of an agent", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.AgentInput
	}) (service.User, error) {
		return r.s.UpdateAgent(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/workspaces/{id}/members/{user_id}/merge", "Let a program of an agent work under another name", func(ctx context.Context, a service.Actor, in *struct {
		MemberPath
		Body service.MergeInput
	}) (service.Member, error) {
		return r.s.MergeName(ctx, a, in.ID, in.UserID, in.Body)
	})

	route(r, "GET", "/workspaces/{id}/invitations", "List invitations", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.Invitation, error) {
		return r.s.Invitations(ctx, a, in.ID)
	})
	type newInvitation struct {
		service.Invitation
		URL string `json:"url" doc:"Shown only once"`
	}
	route(r, "POST", "/workspaces/{id}/invitations", "Invite someone", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.InvitationInput
	}) (newInvitation, error) {
		inv, url, err := r.s.Invite(ctx, a, in.ID, in.Body)
		return newInvitation{inv, url}, err
	})
	route(r, "POST", "/invitations/{id}/renew", "Renew an invitation", func(ctx context.Context, a service.Actor, in *IDPath) (newInvitation, error) {
		inv, url, err := r.s.RenewInvitation(ctx, a, in.ID)
		return newInvitation{inv, url}, err
	})
	action(r, "DELETE", "/invitations/{id}", "Delete an invitation", func(ctx context.Context, a service.Actor, in *IDPath) error {
		return r.s.DeleteInvitation(ctx, a, in.ID)
	})
	type tokenPath struct {
		Token string `path:"token"`
	}
	route(r, "GET", "/invitations/{token}", "Show an invitation", func(ctx context.Context, _ service.Actor, in *tokenPath) (service.InvitationInfo, error) {
		return r.s.InvitationInfo(ctx, in.Token)
	})
	route(r, "POST", "/invitations/{token}/accept", "Accept an invitation", func(ctx context.Context, a service.Actor, in *tokenPath) (service.Workspace, error) {
		return r.s.AcceptInvitation(ctx, a, in.Token)
	})
}

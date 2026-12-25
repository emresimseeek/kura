package api

import (
	"context"
	"net/http"

	"github.com/emresimseeek/kura/internal/service"
)

// These paths are exported because the router skips embedded types that are not.

type ProjectNodePath struct {
	ID     string `path:"id"`
	NodeID string `path:"node_id"`
}

type ProjectAgentPath struct {
	ID      string `path:"id"`
	AgentID string `path:"agent_id"`
}

type ProjectProposalPath struct {
	ID         string `path:"id"`
	ProposalID string `path:"proposal_id"`
}

type ProjectWorkPath struct {
	ID     string `path:"id"`
	WorkID string `path:"work_id"`
}

func registerTeam(r *router) {
	// Team tree.
	route(r, "GET", "/projects/{id}/teams", "List teams in a project", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ProjectTeamSummary, error) {
		return r.s.ProjectTeams(ctx, a, in.ID)
	})
	route(r, "GET", "/projects/{id}/team", "List team nodes", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Of string `query:"of" doc:"User ID of the team owner (default: caller, or owner of calling agent)"`
	}) ([]service.TeamNode, error) {
		return r.s.TeamNodes(ctx, a, in.ID, in.Of)
	})
	route(r, "GET", "/projects/{id}/team/status", "Get fresh team status", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Since int64 `query:"since" doc:"Optional Unix ms timestamp for finished work (default last 24h)"`
	}) (service.TeamStatusResult, error) {
		return r.s.TeamStatusSince(ctx, a, in.ID, in.Since)
	})
	route(r, "POST", "/projects/{id}/team", "Create a team node", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.TeamNodeInput
	}) (service.TeamNode, error) {
		return r.s.CreateTeamNode(ctx, a, in.ID, in.Body)
	})
	route(r, "POST", "/projects/{id}/team/agents", "Create and place a runner agent in one step", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.QuickTeamAgentInput
	}) (service.QuickTeamAgentResult, error) {
		return r.s.CreateQuickTeamAgent(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/projects/{id}/team/{node_id}", "Update a team node", func(ctx context.Context, a service.Actor, in *struct {
		ProjectNodePath
		Body service.TeamNodePatch
	}) (service.TeamNode, error) {
		return r.s.UpdateTeamNode(ctx, a, in.ID, in.NodeID, in.Body)
	})
	action(r, "DELETE", "/projects/{id}/team/{node_id}", "Delete a team node", func(ctx context.Context, a service.Actor, in *ProjectNodePath) error {
		return r.s.DeleteTeamNode(ctx, a, in.ID, in.NodeID)
	})

	route(r, "POST", "/issues/{issue}/agent-messages", "Send an agent-to-agent message on an issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body struct {
			To    string `json:"to" doc:"Receiver agent name or ID"`
			Text  string `json:"text" doc:"Message text (up to 4,000 characters)"`
			Waits bool   `json:"waits,omitempty" doc:"Whether sender waits for a reply"`
		}
	}) (service.MessageAgentResult, error) {
		if a.UserID == "" {
			return service.MessageAgentResult{}, &service.Error{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "Sign in first"}
		}
		return r.s.MessageAgent(ctx, a, service.MessageAgentInput{To: in.Body.To, Task: in.Issue, Text: in.Body.Text, Waits: in.Body.Waits})
	})

	// Project talks (direct chat with an agent without an issue).
	route(r, "GET", "/projects/{id}/talks", "List project talks", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.ProjectTalk, error) {
		return r.s.ProjectTalks(ctx, a, in.ID)
	})
	route(r, "GET", "/projects/{id}/talks/{agent_id}", "Get a project talk", func(ctx context.Context, a service.Actor, in *ProjectAgentPath) (service.ProjectTalk, error) {
		return r.s.ProjectTalk(ctx, a, in.ID, in.AgentID)
	})
	route(r, "GET", "/projects/{id}/talks/{agent_id}/jobs", "List jobs of a talk", func(ctx context.Context, a service.Actor, in *ProjectAgentPath) ([]service.AgentJob, error) {
		return r.s.TalkJobs(ctx, a, in.ID, in.AgentID)
	})
	route(r, "GET", "/projects/{id}/talks/{agent_id}/messages", "List messages of a talk", func(ctx context.Context, a service.Actor, in *struct {
		ProjectAgentPath
		HistoryQuery
	}) ([]service.TalkMessage, error) {
		return r.s.TalkMessages(ctx, a, in.ID, in.AgentID, in.Before, in.Limit)
	})
	route(r, "POST", "/projects/{id}/talks/{agent_id}/messages", "Post a message to a talk", func(ctx context.Context, a service.Actor, in *struct {
		ProjectAgentPath
		Body service.JobMessageInput
	}) (service.AgentJob, error) {
		return r.s.PostTalkMessage(ctx, a, in.ID, in.AgentID, in.Body.Body)
	})
	action(r, "POST", "/projects/{id}/talks/{agent_id}/read", "Mark a project talk as read", func(ctx context.Context, a service.Actor, in *ProjectAgentPath) error {
		return r.s.MarkTalkRead(ctx, a, in.ID, in.AgentID)
	})

	// Agent proposals.
	route(r, "GET", "/projects/{id}/proposals", "List agent proposals", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		State string `query:"state" doc:"Optional filter: open, accepted, refused"`
	}) ([]service.AgentProposal, error) {
		return r.s.AgentProposals(ctx, a, in.ID, in.State)
	})
	route(r, "POST", "/projects/{id}/proposals/{proposal_id}/accept", "Accept an agent proposal", func(ctx context.Context, a service.Actor, in *struct {
		ProjectProposalPath
		Body service.AcceptProposalInput
	}) (service.AcceptedProposal, error) {
		return r.s.AcceptAgentProposal(ctx, a, in.ID, in.ProposalID, in.Body)
	})
	route(r, "POST", "/projects/{id}/proposals/{proposal_id}/refuse", "Refuse an agent proposal", func(ctx context.Context, a service.Actor, in *ProjectProposalPath) (service.AgentProposal, error) {
		return r.s.RefuseAgentProposal(ctx, a, in.ID, in.ProposalID)
	})

	// Planned work.
	route(r, "GET", "/projects/{id}/planned-work", "List planned work", func(ctx context.Context, a service.Actor, in *IDPath) ([]service.PlannedWork, error) {
		return r.s.PlannedWorks(ctx, a, in.ID)
	})
	route(r, "POST", "/projects/{id}/planned-work", "Create planned work", func(ctx context.Context, a service.Actor, in *struct {
		IDPath
		Body service.PlannedWorkInput
	}) (service.PlannedWork, error) {
		return r.s.CreatePlannedWork(ctx, a, in.ID, in.Body)
	})
	route(r, "PATCH", "/projects/{id}/planned-work/{work_id}", "Update planned work", func(ctx context.Context, a service.Actor, in *struct {
		ProjectWorkPath
		Body service.PlannedWorkPatch
	}) (service.PlannedWork, error) {
		return r.s.UpdatePlannedWork(ctx, a, in.ID, in.WorkID, in.Body)
	})
	action(r, "DELETE", "/projects/{id}/planned-work/{work_id}", "Delete planned work", func(ctx context.Context, a service.Actor, in *ProjectWorkPath) error {
		return r.s.DeletePlannedWork(ctx, a, in.ID, in.WorkID)
	})
}

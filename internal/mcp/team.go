package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func (t *toolset) team() {
	add(t, "team_status", reads, "Read the fresh state of a project's team: each member's name, role, purpose, duty, program, model, state (free, works on KEY, paused, runner away) and waiting count.", func(ctx context.Context, c *call, in struct {
		Project   string `json:"project" jsonschema:"Project ID, key or name"`
		Workspace string `json:"workspace,omitempty" jsonschema:"Workspace ID or name if the project key exists in several"`
	}) (any, error) {
		p, err := c.project(ctx, in.Project, in.Workspace)
		if err != nil {
			return nil, err
		}
		return c.s.TeamStatus(ctx, c.a, p.ID)
	})
	add(t, "propose_agent", adds, "Propose adding a new agent to a project's team tree. Only the top agent of the project team may call this, with at most 5 open proposals per project. Nothing runs until a manager accepts the proposal.", func(ctx context.Context, c *call, in struct {
		Project      string `json:"project" jsonschema:"Project ID, key or name"`
		Workspace    string `json:"workspace,omitempty" jsonschema:"Workspace ID or name if the project key exists in several"`
		Role         string `json:"role" jsonschema:"Role name for the new team node"`
		Program      string `json:"program" jsonschema:"claude code, codex, antigravity or opencode"`
		Model        string `json:"model,omitempty" jsonschema:"Optional model name"`
		Effort       string `json:"effort,omitempty" jsonschema:"Optional reasoning effort"`
		Instructions string `json:"instructions,omitempty" jsonschema:"Optional instructions for the agent (up to 20,000 characters)"`
		Reason       string `json:"reason,omitempty" jsonschema:"Why this role is needed"`
	}) (any, error) {
		p, err := c.project(ctx, in.Project, in.Workspace)
		if err != nil {
			return nil, err
		}
		return c.s.ProposeAgent(ctx, c.a, p.ID, service.AgentProposalInput{
			Project:      in.Project,
			Role:         in.Role,
			Program:      in.Program,
			Model:        in.Model,
			Effort:       in.Effort,
			Instructions: in.Instructions,
			Reason:       in.Reason,
		})
	})
}

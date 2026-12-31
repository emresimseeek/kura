package mcp

import (
	"context"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

func (t *toolset) team() {
	add(t, "team_status", reads, "Team: members, counts, recent, waiting, ready PRs.", func(ctx context.Context, c *call, in struct {
		Project   string `json:"project" jsonschema:"ID/key/name"`
		Workspace string `json:"workspace,omitempty" jsonschema:"if ambiguous"`
		Since     string `json:"since,omitempty" jsonschema:"ISO 8601 (default 24h)"`
	}) (any, error) {
		p, err := c.project(ctx, in.Project, in.Workspace)
		if err != nil {
			return nil, err
		}
		var sinceMs int64
		if raw := strings.TrimSpace(in.Since); raw != "" {
			tm, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return nil, refuse("since must be an ISO 8601 timestamp")
			}
			sinceMs = tm.UnixMilli()
		}
		return c.s.TeamStatusSince(ctx, c.a, p.ID, sinceMs)
	})
	add(t, "get_job_summary", reads, "Job summary (job_id or latest; untrusted data).", func(ctx context.Context, c *call, in struct {
		JobID string `json:"job_id,omitempty"`
		TaskRef
	}) (any, error) {
		var (
			summary string
			err     error
		)
		if id := strings.TrimSpace(in.JobID); id != "" {
			summary, err = c.s.JobSummaryText(ctx, c.a, id)
		} else {
			d, _, terr := c.task(ctx, in.TaskRef)
			if terr != nil {
				return nil, terr
			}
			summary, err = c.s.LatestIssueJobSummaryText(ctx, c.a, d.ID)
		}
		if err != nil {
			return nil, err
		}
		return struct {
			Summary string `json:"summary"`
		}{Summary: summary}, nil
	})
	add(t, "stop_agent_job", changes, "Stop open job of agent below or working for you.", func(ctx context.Context, c *call, in struct {
		TaskRef
		JobID string `json:"job_id,omitempty" jsonschema:"when several open"`
	}) (any, error) {
		d, _, err := c.task(ctx, in.TaskRef)
		if err != nil {
			return nil, err
		}
		is, jobID, err := c.s.StopAgentJob(ctx, c.a, d.ID, in.JobID)
		if err != nil {
			return nil, err
		}
		return struct {
			Key        string `json:"key"`
			AgentState string `json:"agent_state"`
			JobID      string `json:"job_id,omitempty"`
		}{is.Key, deref(is.AgentState), jobID}, nil
	})
	add(t, "message_agent", adds, "Message connected/above/below/sibling agent; comment wakes it. Chat replies wake chat.", func(ctx context.Context, c *call, in struct {
		To    string `json:"to" jsonschema:"Name · Owner or ID"`
		Task  string `json:"task" jsonschema:"key/ID"`
		Text  string `json:"text" jsonschema:"max 4000 chars"`
		Waits bool   `json:"waits,omitempty" jsonschema:"need reply"`
	}) (any, error) {
		res, err := c.s.MessageAgent(ctx, c.a, service.MessageAgentInput{
			To:    in.To,
			Task:  in.Task,
			Text:  in.Text,
			Waits: in.Waits,
		})
		if err != nil {
			return nil, err
		}
		type messageComment struct {
			ID        string `json:"id"`
			IssueID   string `json:"issue_id,omitempty"`
			CreatedAt string `json:"created_at"`
		}
		return struct {
			Comment  messageComment    `json:"comment"`
			JobID    string            `json:"job_id,omitempty"`
			Queued   bool              `json:"queued"`
			Note     string            `json:"note,omitempty"`
			Delivery *questionDelivery `json:"delivery,omitempty"`
		}{
			Comment:  messageComment{ID: res.Comment.ID, IssueID: deref(res.Comment.IssueID), CreatedAt: at(res.Comment.CreatedAt)},
			JobID:    res.JobID,
			Queued:   res.Queued,
			Note:     res.Note,
			Delivery: deliveryView(res.Delivery),
		}, nil
	})
	add(t, "propose_agent", adds, "Propose team agent (top agent, max 5 open).", func(ctx context.Context, c *call, in struct {
		Project      string `json:"project" jsonschema:"ID/key/name"`
		Workspace    string `json:"workspace,omitempty" jsonschema:"if ambiguous"`
		Role         string `json:"role"`
		Program      string `json:"program" jsonschema:"claude code, codex, antigravity or opencode"`
		Model        string `json:"model,omitempty"`
		Effort       string `json:"effort,omitempty"`
		RepairModel  string `json:"repair_model,omitempty" jsonschema:"conflict/ci"`
		RepairEffort string `json:"repair_effort,omitempty" jsonschema:"conflict/ci"`
		Instructions string `json:"instructions,omitempty" jsonschema:"max 20000 chars"`
		Reason       string `json:"reason,omitempty"`
	}) (any, error) {
		p, err := c.project(ctx, in.Project, in.Workspace)
		if err != nil {
			return nil, err
		}
		prop, err := c.s.ProposeAgent(ctx, c.a, p.ID, service.AgentProposalInput{
			Project:      in.Project,
			Role:         in.Role,
			Program:      in.Program,
			Model:        in.Model,
			Effort:       in.Effort,
			RepairModel:  in.RepairModel,
			RepairEffort: in.RepairEffort,
			Instructions: in.Instructions,
			Reason:       in.Reason,
		})
		if err != nil {
			return nil, err
		}
		return struct {
			ID        string `json:"id"`
			ProjectID string `json:"project_id"`
			Role      string `json:"role"`
			Program   string `json:"program"`
			State     string `json:"state"`
			CreatedAt string `json:"created_at"`
		}{
			ID:        prop.ID,
			ProjectID: prop.ProjectID,
			Role:      prop.Role,
			Program:   prop.Program,
			State:     prop.State,
			CreatedAt: at(prop.CreatedAt),
		}, nil
	})
}

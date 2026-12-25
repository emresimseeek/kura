package mcp

import (
	"cmp"
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

// claimed is a task that the caller took.
type claimed struct {
	// Run comes first here, and not in Task, see ownRun.
	Run         *service.OwnRun `json:"run,omitempty"`
	Rules       *rules          `json:"for_agents,omitempty"`
	Held        *held           `json:"already_held,omitempty"`
	LinkingCode string          `json:"linking_code,omitempty"`
	Task        any             `json:"task"`
}

type held struct {
	Since   string `json:"since,omitempty"`
	Key     string `json:"key,omitempty"`
	ThisKey bool   `json:"this_key"`
	SeenAt  string `json:"last_seen_at,omitempty"`
	Note    string `json:"note"`
}

func heldView(h *service.Held) *held {
	if h == nil {
		return nil
	}
	return &held{Since: atPtr(h.Since), Key: deref(h.Key), ThisKey: h.ThisKey, SeenAt: atPtr(h.SeenAt),
		Note: "Your account had this task already, and another session of it may be working on it now. Go on only if you know that it was you or that the other one has ended."}
}

// nameOf is the name of a member, also of one who has left.
func (c *call) nameOf(ctx context.Context, workspaceID, userID string) (string, error) {
	people, err := c.peopleFor(ctx, workspaceID, userID)
	return cmp.Or(people[userID], "A former member"), err
}

func (t *toolset) claiming() {
	type claim struct {
		TaskID    string  `json:"task_id,omitempty" jsonschema:"without it the next ready task of project"`
		Project   string  `json:"project,omitempty"`
		Workspace string  `json:"workspace,omitempty"`
		DueDate   *string `json:"due_date,omitempty" jsonschema:"for a task without one"`
	}
	add(t, "claim_task", changes, "Take a task and start it in one step. You become its assignee, and nobody else gets it. already_held: your account had it before.",
		func(ctx context.Context, c *call, in claim) (any, error) {
			var got service.Claim
			with := service.ClaimInput{DueDate: in.DueDate}
			switch {
			case in.TaskID != "":
				d, _, err := c.task(ctx, TaskRef{in.TaskID, in.Workspace})
				if err != nil {
					return nil, err
				}
				if got, err = c.s.ClaimIssue(ctx, c.a, d.ID, with); err != nil {
					return nil, err
				}
			case in.Project != "":
				p, err := c.project(ctx, in.Project, in.Workspace)
				if err != nil {
					return nil, err
				}
				if got, err = c.s.ClaimNext(ctx, c.a, p.ID, with); err != nil {
					return nil, err
				}
			default:
				return nil, refuse("Give task_id, or project for its next ready task")
			}
			p, err := c.fullProject(ctx, got.Issue.ProjectID)
			if err != nil {
				return nil, err
			}
			linking, err := c.linkingCode(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			task, err := c.detail(ctx, got.Issue, included)
			run := task.Run
			task.Run = nil
			return claimed{run, rulesOf(p.AgentText), heldView(got.AlreadyHeld), linking, task}, err
		})
}

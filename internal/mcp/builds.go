package mcp

import (
	"context"
)

func (t *toolset) builds() {
	add(t, "order_builds", changes, "Reorder waiting builds (top agent only).", func(ctx context.Context, c *call, in struct {
		Project   string   `json:"project" jsonschema:"ID/key/name"`
		Workspace string   `json:"workspace,omitempty" jsonschema:"if ambiguous"`
		TaskIDs   []string `json:"task_ids" jsonschema:"keys/IDs, first builds first"`
	}) (any, error) {
		p, err := c.project(ctx, in.Project, in.Workspace)
		if err != nil {
			return nil, err
		}
		ordered, err := c.s.OrderBuilds(ctx, c.a, p.ID, in.TaskIDs)
		if err != nil {
			return nil, err
		}
		return map[string]any{"project": p.Key, "task_ids": ordered}, nil
	})
}

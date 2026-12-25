package mcp

import (
	"context"
)

func (t *toolset) builds() {
	add(t, "order_builds", changes, "Reorder waiting builds for issues in one project. Only the top agent of the project team may call this. Between projects, builds run by age.", func(ctx context.Context, c *call, in struct {
		Project   string   `json:"project" jsonschema:"Project ID, key or name"`
		Workspace string   `json:"workspace,omitempty" jsonschema:"Workspace ID or name if the project key exists in several"`
		TaskIDs   []string `json:"task_ids" jsonschema:"Ordered list of issue IDs or keys in this project"`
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

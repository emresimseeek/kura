package mcp

import "context"

// pulls registers merge_pull_request for active job keys. Service enforces that
// only the project's top team agent may call it, never the author agent itself.
func (t *toolset) pulls() {
	type mergeIn struct {
		TaskID string `json:"task_id" jsonschema:"task key or ID"`
	}
	add(t, "merge_pull_request", changes, "Merge the task's open PR (top agent only, agents_merge=top_agent and agents_rights=full).",
		func(ctx context.Context, c *call, in mergeIn) (any, error) {
			return c.s.MergeIssuePullRequest(ctx, c.a, in.TaskID)
		})
}

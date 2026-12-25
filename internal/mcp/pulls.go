package mcp

import "context"

// pulls registers merge_pull_request for active job keys. Service enforces that
// only the project's top team agent may call it, never the author agent itself.
func (t *toolset) pulls() {
	type mergeIn struct {
		TaskID string `json:"task_id" jsonschema:"key or ID of the task whose pull request to merge"`
	}
	add(t, "merge_pull_request", changes, "Merge the open pull request for this task when the project uses agents_merge=top_agent and agents_rights=full. Only the active job key of the top team agent (never the author agent) may call it, and all auto-merge safety checks must hold.",
		func(ctx context.Context, c *call, in mergeIn) (any, error) {
			return c.s.MergeIssuePullRequest(ctx, c.a, in.TaskID)
		})
}

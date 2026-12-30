package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

// pulls registers merge_pull_request for active job keys. Service enforces that
// only the project's top team agent may call it, never the author agent itself.
func (t *toolset) pulls() {
	type mergeIn struct {
		TaskID         string `json:"task_id" jsonschema:"task key or ID"`
		WaitForRelease string `json:"wait_for_release,omitempty" jsonschema:"planned release"`
		HoldReason     string `json:"hold_reason,omitempty" jsonschema:"hold reason"`
	}
	add(t, "merge_pull_request", changes, "Merge task PR (top agent, top_agent/full). Set wait_for_release or hold_reason to hold instead.",
		func(ctx context.Context, c *call, in mergeIn) (any, error) {
			if in.WaitForRelease != "" || in.HoldReason != "" {
				return c.s.HoldIssuePullRequest(ctx, c.a, in.TaskID, service.HoldMergeInput{
					WaitForRelease: in.WaitForRelease,
					HoldReason:     in.HoldReason,
				})
			}
			return c.s.MergeIssuePullRequest(ctx, c.a, in.TaskID)
		})
}

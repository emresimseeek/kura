package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

// review registers review_task for active review job keys.
func (t *toolset) review() {
	type reviewIn struct {
		TaskID   string                  `json:"task_id" jsonschema:"key/ID"`
		Verdict  string                  `json:"verdict" jsonschema:"ok/changes"`
		Findings []service.ReviewFinding `json:"findings,omitempty" jsonschema:"{where,problem} max 20"`
	}
	add(t, "review_task", changes, "Record the review verdict for the active review job. Only an active job key with reason review for this issue may call it.",
		func(ctx context.Context, c *call, in reviewIn) (any, error) {
			return c.s.ReviewIssue(ctx, c.a, in.TaskID, service.ReviewInput{
				Verdict:  in.Verdict,
				Findings: in.Findings,
			})
		})
}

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
		Findings []service.ReviewFinding `json:"findings,omitempty" jsonschema:"{where,problem,proof?:{test,output}} max 20"`
	}
	add(t, "review_task", changes, "Record the review verdict for the active review job. Only an active job key with reason review for this issue may call it.",
		func(ctx context.Context, c *call, in reviewIn) (any, error) {
			r, err := c.s.ReviewIssue(ctx, c.a, in.TaskID, service.ReviewInput{
				Verdict:  in.Verdict,
				Findings: in.Findings,
			})
			if err != nil {
				return nil, err
			}
			return struct {
				ID        string `json:"id"`
				IssueID   string `json:"issue_id"`
				HeadSHA   string `json:"head_sha"`
				Verdict   string `json:"verdict"`
				CommentID string `json:"comment_id,omitempty"`
				Stale     bool   `json:"stale"`
				Rounds    int64  `json:"rounds"`
				MaxRounds int64  `json:"max_rounds"`
				CreatedAt string `json:"created_at"`
			}{
				ID:        r.ID,
				IssueID:   r.IssueID,
				HeadSHA:   r.HeadSHA,
				Verdict:   r.Verdict,
				CommentID: deref(r.CommentID),
				Stale:     r.Stale,
				Rounds:    r.Rounds,
				MaxRounds: r.MaxRounds,
				CreatedAt: at(r.CreatedAt),
			}, nil
		})
}

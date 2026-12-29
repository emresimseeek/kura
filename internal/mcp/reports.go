package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func (t *toolset) reports() {
	type in struct {
		Kind       string `json:"kind,omitempty" jsonschema:"missing|broken"`
		Title      string `json:"title,omitempty"`
		Body       string `json:"body,omitempty"`
		Number     int64  `json:"number,omitempty" jsonschema:"for answer"`
		Answer     string `json:"answer,omitempty"`
		QuestionID string `json:"question_id,omitempty"`
	}
	add(t, "report_to_kura", adds, "Report, list own (empty), or answer (number+answer).",
		func(ctx context.Context, c *call, arg in) (any, error) {
			if arg.Number > 0 || arg.Answer != "" {
				return c.s.AnswerReport(ctx, c.a, arg.Number, arg.Answer, arg.QuestionID)
			}
			if arg.Kind == "" && arg.Title == "" && arg.Body == "" {
				items, err := c.s.ListReports(ctx, c.a)
				if err != nil {
					return nil, err
				}
				return map[string]any{"reports": items}, nil
			}
			return c.s.CreateReport(ctx, c.a, service.ReportInput{
				Kind:  arg.Kind,
				Title: arg.Title,
				Body:  arg.Body,
			})
		})
}

func (t *toolset) reportDecline() {
	type in struct {
		TaskID string `json:"task_id,omitempty" jsonschema:"key/ID"`
		Kind   string `json:"kind" jsonschema:"declined|exists"`
		Reason string `json:"reason" jsonschema:"1-500 chars"`
	}
	add(t, "decline_report", changes, "Decline the active job's report issue with a reason (assignee job only).",
		func(ctx context.Context, c *call, arg in) (any, error) {
			r, err := c.s.DeclineReport(ctx, c.a, arg.TaskID, service.DeclineReportInput{
				Kind:   arg.Kind,
				Reason: arg.Reason,
			})
			if err != nil {
				return nil, err
			}
			return struct {
				Key    string `json:"key"`
				Status string `json:"status"`
				Kind   string `json:"kind"`
				PageID string `json:"page_id"`
			}{Key: r.Key, Status: r.Status, Kind: r.Kind, PageID: r.PageID}, nil
		})
}

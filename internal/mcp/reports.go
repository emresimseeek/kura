package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func (t *toolset) reports() {
	type in struct {
		Kind  string `json:"kind,omitempty" jsonschema:"missing|broken"`
		Title string `json:"title,omitempty"`
		Body  string `json:"body,omitempty"`
	}
	add(t, "report_to_kura", adds, "Report bug/wish, or omit kind to list yours.",
		func(ctx context.Context, c *call, arg in) (any, error) {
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

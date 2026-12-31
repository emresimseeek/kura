package mcp

import (
	"context"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

type pullUsageView struct {
	Since            string                   `json:"since"`
	Until            string                   `json:"until"`
	ValidFrom        string                   `json:"valid_from"`
	ValidFromVersion string                   `json:"valid_from_version"`
	OlderJobs        int                      `json:"older_jobs,omitempty"`
	MergedPulls      int                      `json:"merged_pulls"`
	Pulls            []service.PullUsageModel `json:"pulls"`
	Standalone       []service.PullUsageModel `json:"standalone,omitempty"`
	OtherIssues      []service.PullUsageModel `json:"other_issues,omitempty"`
}

// untilWhen reads a time, or a date as the start of the next day where the caller lives.
func (c *call) untilWhen(ctx context.Context, value string) (int64, error) {
	if day, err := time.Parse(time.DateOnly, value); err == nil {
		return c.s.DayStart(ctx, c.a, day.AddDate(0, 0, 1).Format(time.DateOnly))
	}
	ms, err := when("until", value)
	if err != nil {
		return 0, refuse("until must be a date like 2026-01-31 or a time like 2026-01-31T14:00:00Z")
	}
	return ms, nil
}

func (t *toolset) usage() {
	type args struct {
		inProject
		Since string `json:"since,omitempty" jsonschema:"date/ISO (default 7d)"`
		Until string `json:"until,omitempty" jsonschema:"date/ISO (default now)"`
	}
	add(t, "get_usage_report", reads, "Tokens per merged PR by model and job kind.", func(ctx context.Context, c *call, in args) (any, error) {
		p, err := c.project(ctx, in.Project, in.Workspace)
		if err != nil {
			return nil, err
		}
		var q service.PullUsageQuery
		if in.Since != "" {
			if q.Since, err = c.sinceWhen(ctx, in.Since); err != nil {
				return nil, err
			}
		}
		if in.Until != "" {
			if q.Until, err = c.untilWhen(ctx, in.Until); err != nil {
				return nil, err
			}
		}
		r, err := c.s.ProjectPullUsage(ctx, c.a, p.ID, q)
		if err != nil {
			return nil, err
		}
		return pullUsageView{
			Since:            at(r.Since),
			Until:            at(r.Until),
			ValidFrom:        r.ValidFrom,
			ValidFromVersion: r.ValidFromVersion,
			OlderJobs:        r.OlderJobs,
			MergedPulls:      r.MergedPulls,
			Pulls:            r.Pulls,
			Standalone:       r.Standalone,
			OtherIssues:      r.OtherIssues,
		}, nil
	})
}

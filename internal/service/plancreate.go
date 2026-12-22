package service

import "context"

// Many issues in one call. docs/api.md, "Issues", has the rules.

// maxPlanIssues is how many entries a call can have besides its main issue.
const maxPlanIssues = 50

// PlannedIssue is one more issue of a call. ParentID stays empty: Parent takes its place.
type PlannedIssue struct {
	IssueInput
	Ref       string   `json:"ref,omitempty" doc:"A name for this entry, only in this call"`
	Parent    *string  `json:"parent,omitempty" doc:"The ref of an entry above, an ID or a key. The main issue when not given, and none for no parent"`
	BlockedBy []string `json:"blocked_by,omitempty" doc:"Refs in any order, IDs or keys"`
}

type IssuePlanInput struct {
	Issue IssueInput     `json:"issue" doc:"The main issue"`
	Plan  []PlannedIssue `json:"plan" minItems:"1" maxItems:"50"`
}

// IssuePlan is what a call made, the main issue first.
type IssuePlan struct {
	AlreadyCreated bool        `json:"already_created" doc:"Whether an earlier call with the same content made them"`
	Issues         []PlanIssue `json:"issues"`
}

type PlanIssue struct {
	Ref             string       `json:"ref"`
	ID              string       `json:"id"`
	Key             string       `json:"key"`
	Title           string       `json:"title"`
	StatusID        string       `json:"status_id"`
	StandardMissing StandardGaps `json:"standard_missing"`
}

// CreateIssuePlan makes an issue and more that belong to it, all of them or none.
func (s *Service) CreateIssuePlan(ctx context.Context, a Actor, projectID string, in IssuePlanInput) (IssuePlan, error) {
	if _, err := s.project(ctx, s.DB.Q(), a, projectID, canWrite); err != nil {
		return IssuePlan{}, err
	}
	return IssuePlan{}, errUnfinished
}

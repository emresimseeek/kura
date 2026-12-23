package service

import "context"

// Templates for issues. An issue is saved as one, together with what stands below it, and
// new issues are made from it. Nothing connects the two after that.
// docs/api.md, "Issue templates", has the rules.

// maxTemplates is how many issue templates a project can have.
const maxTemplates = 50

// IssueTemplate is a template as a form needs it. What it had and cannot be used any more
// is named in LeftOut.
type IssueTemplate struct {
	ID          string         `json:"id"`
	ProjectID   string         `json:"project_id"`
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	TypeID      string         `json:"type_id"`
	Priority    string         `json:"priority" enum:"none,low,medium,high,urgent"`
	AssigneeID  *string        `json:"assignee_id"`
	Estimate    *float64       `json:"estimate"`
	LabelIDs    []string       `json:"label_ids"`
	Fields      map[string]any `json:"fields" doc:"Values by custom field ID"`
	SubIssues   []string       `json:"sub_issues" doc:"The titles of all issues below it, in their order"`
	LeftOut     []LeftOut      `json:"left_out"`
	IsDefault   bool           `json:"is_default" doc:"The form of the web app starts with it"`
	CreatedBy   *string        `json:"created_by"`
	CreatedAt   int64          `json:"created_at"`
	UpdatedAt   int64          `json:"updated_at"`
}

// LeftOut is something of a template that is gone or no longer allowed.
type LeftOut struct {
	Field string `json:"field" enum:"type,assignee,label,field"`
	Name  string `json:"name" doc:"What it was called when the template was saved"`
}

type IssueTemplateInput struct {
	Name      *string `json:"name,omitempty" doc:"Up to 80 characters, unique in the project"`
	IsDefault *bool   `json:"is_default,omitempty" doc:"Not for a template with sub-issues. The one before is no longer the default"`
}

// NewIssueInput makes an issue, and with a template also those below it.
type NewIssueInput struct {
	IssueInput
	Template string `json:"template,omitempty" doc:"The ID or name of an issue template of the project. What is given beside it wins, also when it is empty"`
}

// NewIssue is the issue that was made.
type NewIssue struct {
	IssueDetail
	SubIssues []SubIssue `json:"sub_issues" doc:"Those that came from the template, in its order"`
	LeftOut   []LeftOut  `json:"left_out"`
}

type SubIssue struct {
	ID       string `json:"id"`
	Key      string `json:"key"`
	Title    string `json:"title"`
	StatusID string `json:"status_id"`
}

// IssueTemplates lists those of a project by rank.
func (s *Service) IssueTemplates(ctx context.Context, a Actor, projectID string) ([]IssueTemplate, error) {
	return nil, errUnfinished
}

// SaveIssueTemplate makes a template from an issue and what stands below it. One with the
// same name is replaced, and keeps its ID and its place.
func (s *Service) SaveIssueTemplate(ctx context.Context, a Actor, ref, name string) (IssueTemplate, error) {
	return IssueTemplate{}, errUnfinished
}

// UpdateIssueTemplate renames a template or makes it the default, which needs manage.
func (s *Service) UpdateIssueTemplate(ctx context.Context, a Actor, id string, in IssueTemplateInput) (IssueTemplate, error) {
	return IssueTemplate{}, errUnfinished
}

func (s *Service) DeleteIssueTemplate(ctx context.Context, a Actor, id string) error {
	return errUnfinished
}

// CreateIssueFrom makes an issue as CreateIssue does, and with a template also what stands
// below it: all of them or none. createPlan makes them, with an empty hash.
func (s *Service) CreateIssueFrom(ctx context.Context, a Actor, projectID string, in NewIssueInput) (NewIssue, error) {
	if in.Template != "" {
		return NewIssue{}, errUnfinished
	}
	d, err := s.CreateIssue(ctx, a, projectID, in.IssueInput)
	return NewIssue{IssueDetail: d, SubIssues: []SubIssue{}, LeftOut: []LeftOut{}}, err
}

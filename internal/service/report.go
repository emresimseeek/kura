package service

import "context"

// What happened while somebody was away. docs/api.md, "Workspaces", has the rules.

type ReportQuery struct {
	Since     int64  `query:"since" doc:"A time at most 31 days ago. When not given, since the last visit, and with an API key the last 24 hours"`
	ProjectID string `query:"project_id"`
	PersonID  string `query:"person_id" doc:"Who has an issue, or who finished it"`
}

// Report is what happened in a workspace from one time to another.
type Report struct {
	Since    int64           `json:"since"`
	Until    int64           `json:"until"`
	Projects []ReportProject `json:"projects" doc:"Without those in which nothing happened"`
}

type ReportProject struct {
	ProjectID string          `json:"project_id"`
	Released  []ReportRelease `json:"released"`
	Groups    ReportGroups    `json:"groups"`
	// Counts are whole, also when the groups hold only the first of theirs.
	Counts ReportCounts `json:"counts"`
}

type ReportRelease struct {
	ID         string `db:"id" json:"id"`
	Name       string `db:"name" json:"name"`
	ReleasedAt int64  `db:"released_at" json:"released_at"`
}

// ReportGroups has every issue once, in the first group that fits.
type ReportGroups struct {
	Review   []ReportItem `json:"review" doc:"Came into a status that waits for a person"`
	Stuck    []ReportItem `json:"stuck" doc:"Their agent cannot go on, since whenever"`
	Finished []ReportItem `json:"finished"`
	New      []ReportItem `json:"new"`
}

type ReportCounts struct {
	Review   int `json:"review"`
	Stuck    int `json:"stuck"`
	Finished int `json:"finished"`
	New      int `json:"new"`
}

type ReportItem struct {
	ID         string  `json:"id"`
	Key        string  `json:"key"`
	Title      string  `json:"title"`
	StatusID   string  `json:"status_id"`
	AssigneeID *string `json:"assignee_id"`
	// Reason is why an issue is stuck, and empty in the other groups.
	Reason string `json:"reason" enum:",question,plan,not_started,quiet,stopped,approval"`
	// By is who brought it into its group. Null when Kura or nobody did.
	By      *string        `json:"by"`
	At      int64          `json:"at"`
	Comment *ReportComment `json:"comment" doc:"The last one"`
	// GitHub tells that the title is from there.
	GitHub bool `json:"github" doc:"Whether the issue is from GitHub, so that its title can be by a stranger"`
}

type ReportComment struct {
	AuthorID  *string `json:"author_id"`
	Text      string  `json:"text" doc:"Its beginning, in one line"`
	CreatedAt int64   `json:"created_at"`
	// GitHub tells that the text is from there.
	GitHub bool `json:"github"`
}

// Report says what happened in the projects that the caller can read.
func (s *Service) Report(ctx context.Context, a Actor, workspaceID string, in ReportQuery) (Report, error) {
	if _, err := s.workspaceRole(ctx, s.DB.Q(), a, workspaceID, canRead); err != nil {
		return Report{}, err
	}
	return Report{}, errUnfinished
}

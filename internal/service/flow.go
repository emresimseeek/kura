package service

import "context"

// How work flows through a project: how much is finished, how long it takes and where it
// waits. Never about a person. docs/api.md, "Planning", has the rules.

// Flow is the report of the last 12 weeks. Times are medians in seconds, null when fewer
// than 5 issues tell them.
type Flow struct {
	From     string       `json:"from" doc:"The first day, YYYY-MM-DD. Later than 12 weeks ago when there were too many issues to read"`
	Weeks    []FlowWeek   `json:"weeks"`
	Finished int          `json:"finished"`
	Seconds  *int64       `json:"seconds" doc:"From the start to done"`
	Due      FlowDue      `json:"due"`
	Statuses []FlowStatus `json:"statuses" doc:"Where finished issues waited, the longest first"`
	Unknown  int          `json:"unknown" doc:"Finished issues that no time counts, because their history does not tell it"`
}

type FlowWeek struct {
	Start    string `json:"start" doc:"Its first day, YYYY-MM-DD"`
	Finished int    `json:"finished"`
	Created  int    `json:"created"`
	Seconds  *int64 `json:"seconds"`
	IsOpen   bool   `json:"is_open" doc:"The present week, which is not over"`
}

type FlowDue struct {
	Kept  int `json:"kept"`
	Total int `json:"total" doc:"Finished issues that have a due date"`
}

type FlowStatus struct {
	ID      *string `json:"id" doc:"Null for the statuses that were deleted, all together"`
	Name    string  `json:"name"`
	Seconds int64   `json:"seconds"`
	Issues  int     `json:"issues"`
}

// Flow reports on a project. Weeks begin on the first day of the week of the caller, and
// days in their time zone.
func (s *Service) Flow(ctx context.Context, a Actor, projectID string) (Flow, error) {
	return Flow{}, errUnfinished
}

// UsualTime is how long issues of a type usually take.
type UsualTime struct {
	TypeID  string
	Seconds int64
	Issues  int
}

// UsualTimes tells it for each type with at least 5 issues among the last 200 that were
// finished in 12 weeks. Agents get it with the project, so that they can set honest dates.
func (s *Service) UsualTimes(ctx context.Context, a Actor, projectID string) ([]UsualTime, error) {
	return nil, errUnfinished
}

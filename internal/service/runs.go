package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

// The runs of agents: each time that one worked on an issue. Kura makes them from what
// it sees. Only the line and the address are the words of a program.
// docs/api.md, "Issues", has the rules.

// How a run ended.
const (
	runDone      = "done"
	runReview    = "review"
	runGivenBack = "given_back"
	runTakenBack = "taken_back"
	runStopped   = "stopped"
	// runReplaced is one whose issue another session or agent took over.
	runReplaced = "replaced"
)

// AgentRun is one time that an agent worked on an issue. At most one of an issue is open.
type AgentRun struct {
	ID         string  `db:"id" json:"id"`
	IssueID    string  `db:"issue_id" json:"issue_id"`
	AgentID    *string `db:"agent_id" json:"agent_id"`
	APIKeyID   *string `db:"api_key_id" json:"-"`
	Program    string  `db:"program" json:"program" doc:"What the program calls itself. Empty when it does not say"`
	StartedAt  int64   `db:"started_at" json:"started_at"`
	LastSeenAt *int64  `db:"last_seen_at" json:"last_seen_at"`
	EndedAt    *int64  `db:"ended_at" json:"ended_at"`
	Result     *string `db:"result" json:"result" enum:"done,review,given_back,taken_back,stopped,replaced" doc:"null while it goes on"`
	// Line is what the agent said last about what it does, in its own words.
	Line   string `db:"line" json:"line"`
	LineAt *int64 `db:"line_at" json:"line_at"`
	URL    string `db:"url" json:"url" doc:"The session, when the program gave its address"`
}

const runColumns = "id, issue_id, agent_id, api_key_id, program, started_at, last_seen_at, ended_at, result, line, line_at, url"

// RunInput is what the program of an agent says about the open run. Absent fields stay
// as they are, and "" clears one.
type RunInput struct {
	Line *string `json:"line,omitempty" doc:"What the agent is doing now, in one line of up to 200 characters"`
	URL  *string `json:"url,omitempty" doc:"The address of its session. https only"`
}

// followRun brings the runs of an issue in line with what it is now. It is called after
// every change of the state of its agent, its assignee or its status, with whoever made
// that, and it is the only one that opens and ends runs. A run begins when the agent of
// the issue does something, and never with what somebody else does.
func followRun(ctx context.Context, q *store.Q, a Actor, is Issue) error {
	return nil
}

// followRuns does the same after a change of many issues at once.
func followRuns(ctx context.Context, q *store.Q, a Actor, where string, args ...any) error {
	return nil
}

// openRun is the run that goes on, or nil.
func openRun(ctx context.Context, q *store.Q, issueID string) (*AgentRun, error) {
	runs, err := selectRuns(ctx, q, `WHERE issue_id = ? AND ended_at IS NULL`, issueID)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	return &runs[0], nil
}

// selectRuns runs rest after "FROM agent_runs". It does not check access.
func selectRuns(ctx context.Context, q *store.Q, rest string, args ...any) ([]AgentRun, error) {
	out := []AgentRun{}
	return out, q.Select(ctx, &out, `SELECT `+runColumns+` FROM agent_runs `+rest, args...)
}

// Runs lists the newest runs of an issue.
func (s *Service) Runs(ctx context.Context, a Actor, ref string) ([]AgentRun, error) {
	q := s.DB.Q()
	is, _, err := s.issue(ctx, q, a, ref, canRead)
	if err != nil {
		return nil, err
	}
	return selectRuns(ctx, q, `WHERE issue_id = ? ORDER BY id DESC LIMIT 50`, is.ID)
}

// UpdateRun lets the agent that has an issue say what it does now, and its program where
// the session is. That is no change of the issue and tells nobody.
func (s *Service) UpdateRun(ctx context.Context, a Actor, ref string, in RunInput) (AgentRun, error) {
	if _, _, err := s.issue(ctx, s.DB.Q(), a, ref, canWrite); err != nil {
		return AgentRun{}, err
	}
	return AgentRun{}, errUnfinished
}

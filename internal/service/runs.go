package service

import (
	"context"
	"net/http"
	"net/url"
	"strings"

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
	// FromJob marks a run started by a runner job's ephemeral key, so the UI does not duplicate the job row.
	FromJob bool `db:"from_job" json:"from_job" doc:"True when this run belongs to a runner job"`
	// Usage is only in the list of runs.
	Usage *RunUsage `db:"-" json:"usage" doc:"What it used, when its program told that"`
}

const runColumns = "id, issue_id, agent_id, api_key_id, program, started_at, last_seen_at, ended_at, result, line, line_at, url, " +
	"(EXISTS (SELECT 1 FROM api_keys k WHERE k.id = agent_runs.api_key_id AND k.hidden) OR (agent_runs.api_key_id IS NOT NULL AND EXISTS (SELECT 1 FROM agent_jobs j WHERE j.key_id = agent_runs.api_key_id))) AS from_job"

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
	run, err := openRun(ctx, q, is.ID)
	if err != nil {
		return err
	}
	itself := a.Kind == "agent" && a.UserID == deref(is.AssigneeID) && is.ClaimedAt != nil
	if run == nil && (!itself || is.ResolvedAt != nil) {
		return nil
	}
	var now runView
	if err := q.Get(ctx, &now, `SELECT st.waits_for_person AS waits, EXISTS (SELECT 1 FROM users WHERE id = ? AND kind = 'agent') AS agent
		FROM statuses st WHERE st.id = ?`, is.AssigneeID, is.StatusID); err != nil {
		return err
	}
	at := store.Now()
	if run != nil {
		if result := run.result(is, now, a); result != "" {
			if err := q.Exec(ctx, `UPDATE agent_runs SET ended_at = ?, result = ? WHERE id = ?`, at, result, run.ID); err != nil {
				return err
			}
			run = nil
		}
	}
	switch {
	case run != nil && itself && is.AgentSeenAt != nil:
		return seeRun(ctx, q, is.ID, a.UserID, *is.AgentSeenAt)
	case run != nil || !itself || is.ResolvedAt != nil || now.Waits:
		return nil
	}
	// The clock can have been set back since the agent took the issue.
	return q.Insert(ctx, "agent_runs", "id, issue_id, agent_id, api_key_id, program, started_at, last_seen_at",
		store.NewID(), is.ID, a.UserID, is.ClaimedKeyID, clientName(a.Program), max(at, *is.ClaimedAt), is.AgentSeenAt)
}

// runView is what decides about a run and is not on the issue itself.
type runView struct {
	// Waits says that the status waits for a person, and Agent that an agent has the issue.
	Waits bool `db:"waits"`
	Agent bool `db:"agent"`
}

// result is how an open run ends now that its issue is as it is, through what a did, or
// empty when it goes on.
func (r AgentRun) result(is Issue, now runView, a Actor) string {
	same := r.AgentID != nil && deref(r.AgentID) == deref(is.AssigneeID)
	switch {
	case is.ResolvedAt != nil:
		return runDone
	case same && deref(is.AgentState) == agentStopped:
		return runStopped
	case now.Waits:
		return runReview
	// Another session that takes the issue over does so later, or with another key.
	case same && is.ClaimedAt != nil && *is.ClaimedAt <= r.StartedAt && deref(is.ClaimedKeyID) == deref(r.APIKeyID):
		return ""
	case !same && r.AgentID != nil && a.UserID == *r.AgentID:
		return runGivenBack
	case now.Agent:
		return runReplaced
	}
	return runTakenBack
}

// seeRun notes a sign of life of the agent that works on an issue.
func seeRun(ctx context.Context, q *store.Q, issueID, agentID string, at int64) error {
	return q.Exec(ctx, `UPDATE agent_runs SET last_seen_at = ? WHERE issue_id = ? AND agent_id = ? AND ended_at IS NULL AND (last_seen_at IS NULL OR last_seen_at < ?)`,
		at, issueID, agentID, at)
}

// followRuns does the same after a change of many issues at once.
func followRuns(ctx context.Context, q *store.Q, a Actor, where string, args ...any) error {
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT id FROM issues WHERE id IN (SELECT issue_id FROM agent_runs WHERE ended_at IS NULL) AND `+where+` ORDER BY id`, args...); err != nil {
		return err
	}
	for _, id := range ids {
		is, err := loadIssue(ctx, q, id)
		if err != nil {
			return err
		}
		if err := followRun(ctx, q, a, is); err != nil {
			return err
		}
	}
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
	runs, err := selectRuns(ctx, q, `WHERE issue_id = ? ORDER BY id DESC LIMIT 50`, is.ID)
	if err != nil {
		return nil, err
	}
	return runs, withUsage(ctx, q, runs)
}

// UpdateRun lets the agent that has an issue say what it does now, and its program where
// the session is. That is no change of the issue and tells nobody.
func (s *Service) UpdateRun(ctx context.Context, a Actor, ref string, in RunInput) (AgentRun, error) {
	var run AgentRun
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		// A hook of a program calls here, which knows the key and not the name.
		if own, err := a.owns(ctx, q, is.AssigneeID); err != nil {
			return err
		} else if own && a.Via == "api" {
			a.UserID = *is.AssigneeID
		}
		switch {
		case a.Kind != "agent":
			return fail(http.StatusForbidden, "forbidden", "Only the agent that has the issue can say what it does")
		case is.AssigneeID == nil:
			return fail(http.StatusConflict, "wrong_state", "Only the agent that has the issue can say what it does. Claim it first")
		case *is.AssigneeID != a.UserID:
			return is.heldByOther(ctx, q)
		case deref(is.AgentState) == agentNeedsApproval:
			return fail(http.StatusConflict, "approval_needed", "The agent cannot start on this issue before its owner approves")
		case is.ResolvedAt != nil:
			return fail(http.StatusConflict, "wrong_state", "The issue is done")
		}
		if err := agentAlive(ctx, q, a, &is); err != nil {
			return err
		}
		open, err := openRun(ctx, q, is.ID)
		if err != nil {
			return err
		}
		if open == nil {
			return fail(http.StatusConflict, "wrong_state", "The issue waits for a person, so no work goes on")
		}
		if run = *open; in.URL != nil {
			if run.URL, err = sessionURL(*in.URL); err != nil {
				return err
			}
		}
		if in.Line != nil {
			if run.Line, err = line("What the agent does", *in.Line, 0, maxRunLine); err != nil {
				return err
			}
			if run.LineAt = nil; run.Line != "" {
				run.LineAt = new(store.Now())
			}
		}
		if err := q.Exec(ctx, `UPDATE agent_runs SET line = ?, line_at = ?, url = ? WHERE id = ?`, run.Line, run.LineAt, run.URL, run.ID); err != nil {
			return err
		}
		return s.announce(ctx, q, a, issueEvent(acc.Project, is.ID, "issue.updated"))
	})
	return run, err
}

const maxRunLine = 200

// sessionURL checks the address of a session, which people open and the server never does.
func sessionURL(value string) (string, error) {
	if value = strings.TrimSpace(value); value == "" {
		return "", nil
	}
	at, err := url.Parse(value)
	if err != nil || at.Scheme != "https" || at.Host == "" || at.User != nil || len(value) > 2000 {
		return "", invalid("The address of the session must start with https://")
	}
	return at.String(), nil
}

package service

import (
	"context"
	"net/http"
	"reflect"

	"github.com/emresimseeek/kura/internal/store"
)

// Stopping an agent, on one issue or everywhere. Kura refuses what it writes then. It
// cannot end the program. docs/api.md, "Issues", has the rules.

// AgentStop says who stopped the agent of an issue.
type AgentStop struct {
	By *string `json:"by" doc:"null when that is not known"`
	At int64   `json:"at"`
	// Handover tells whether the agent left a note since then.
	Handover bool `json:"handover" doc:"Whether the agent has left a handover note since then"`
}

// AgentPause is what became of an agent and its issues when all its work was stopped,
// or when it was allowed to work again.
type AgentPause struct {
	ID       string `json:"id"`
	PausedAt *int64 `json:"paused_at" doc:"null when the agent may work"`
	Issues   int    `json:"issues" doc:"How many issues were stopped or started again"`
}

// StopAgent stops the agent on one issue. It keeps the issue.
func (s *Service) StopAgent(ctx context.Context, a Actor, ref string) (Issue, error) {
	if err := a.Person(); err != nil {
		return Issue{}, err
	}
	if _, _, err := s.issue(ctx, s.DB.Q(), a, ref, canWrite); err != nil {
		return Issue{}, err
	}
	return Issue{}, errUnfinished
}

// PauseAgent stops all work of an agent, in every workspace. Only its owner may do that.
func (s *Service) PauseAgent(ctx context.Context, a Actor, id string) (AgentPause, error) {
	return AgentPause{ID: id}, s.ownAgent(ctx, s.DB.Q(), a, id, errUnfinished)
}

// ResumeAgent lets an agent work again, and with startIssues also starts it on the
// issues on which it is stopped.
func (s *Service) ResumeAgent(ctx context.Context, a Actor, id string, startIssues bool) (AgentPause, error) {
	return AgentPause{ID: id}, s.ownAgent(ctx, s.DB.Q(), a, id, errUnfinished)
}

// ownAgent fails unless the caller owns the agent, and otherwise returns then.
func (s *Service) ownAgent(ctx context.Context, q *store.Q, a Actor, id string, then error) error {
	if _, err := s.managedUser(ctx, q, a, id); err != nil {
		return err
	}
	if id == "" || id == a.UserID {
		return errNotFound
	}
	return then
}

// stopOf is who stopped the agent of an issue, or nil when nobody did.
func stopOf(ctx context.Context, q *store.Q, is Issue) (*AgentStop, error) {
	if deref(is.AgentState) != agentStopped {
		return nil, nil
	}
	out := AgentStop{}
	if is.AgentStateAt != nil {
		out.At = *is.AgentStateAt
	}
	if err := q.Get(ctx, &out.By, `SELECT MAX(actor_id) FROM events WHERE id = (SELECT MAX(id) FROM events WHERE issue_id = ? AND kind = 'agent.stopped')`, is.ID); err != nil {
		return nil, err
	}
	err := q.Get(ctx, &out.Handover, `SELECT EXISTS (SELECT 1 FROM handovers WHERE issue_id = ? AND author_id = ? AND created_at >= ?)`, is.ID, is.AssigneeID, out.At)
	return &out, err
}

const codeStopped = "stopped"

// errPaused refuses an agent whose owner has stopped all its work.
var errPaused = fail(http.StatusConflict, codeStopped, "The owner of this agent has stopped all its work. Do not go on")

// heldBack refuses the agent of a stopped issue. All that it may do is leave a handover
// note, also while all its work is stopped.
func (is Issue) heldBack(ctx context.Context, q *store.Q, a Actor) error {
	if a.Kind != "agent" {
		return nil
	}
	mine := deref(is.AgentState) == agentStopped && deref(is.AssigneeID) == a.UserID
	switch {
	case mine && !a.handsOver:
		stop, err := stopOf(ctx, q, is)
		if err != nil {
			return err
		}
		name, err := targetName(ctx, q, "user", deref(stop.By))
		if err != nil {
			return err
		}
		return fail(http.StatusConflict, codeStopped, firstNonEmpty(name, "Somebody")+" stopped the work on "+is.Key+". Do not go on")
	case a.paused && !mine:
		// Only a note comes this far, and it belongs to work that was stopped.
		return errPaused
	}
	return nil
}

// goesOn checks that a may end the stop of an issue, which is for people. What Kura does
// for merged code goes on all the same.
func (is Issue) goesOn(a Actor) error {
	if deref(is.AgentState) != agentStopped || a.UserID == "" || a.KeyID == "" && a.Kind != "agent" {
		return nil
	}
	return fail(http.StatusConflict, codeStopped, "The work on "+is.Key+" was stopped. Only a person can let it go on, in the web app")
}

// onlyHandover reports whether in changes nothing and leaves a handover note.
func (in IssueInput) onlyHandover() bool {
	note := in.Handover != nil
	in.Handover = nil
	return note && reflect.ValueOf(in).IsZero()
}

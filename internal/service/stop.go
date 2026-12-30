package service

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"strings"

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
	is, _, err := s.StopAgentJob(ctx, a, ref, "")
	return is, err
}

// StopAgentJob stops the agent on an issue, or an open job on it even when the issue is
// finished or assigned to someone else. When jobID is set, only that job is stopped if it
// belongs to the issue and the caller may stop it.
func (s *Service) StopAgentJob(ctx context.Context, a Actor, ref, jobID string) (Issue, string, error) {
	var (
		is        Issue
		stoppedID string
	)
	jobID = strings.TrimSpace(jobID)
	if a.Kind != "agent" {
		if err := a.Person(); err != nil {
			return is, "", err
		}
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var acc projectAccess
		var err error
		if is, acc, err = s.issue(ctx, q, a, ref, canWrite); err != nil {
			return err
		}
		if jobID != "" {
			stoppedID, err = s.stopChosenIssueJob(ctx, q, a, acc.Project, &is, jobID)
			if err != nil {
				return err
			}
			is, err = s.shownIssue(ctx, q, a, is.ID)
			return err
		}
		agent, err := isAgent(ctx, q, is.AssigneeID)
		if err != nil {
			return err
		}
		if agent && is.ResolvedAt == nil && !oneOf(deref(is.AgentState), agentNeedsApproval, agentStopped) {
			if a.Kind == "agent" {
				ok, err := mayStopAgentJob(ctx, q, a, acc.Project.ID, deref(is.AssigneeID), &is)
				if err != nil {
					return err
				}
				if !ok {
					return errForbidden
				}
			}
			if a.Kind == "human" {
				if err := markIssueMergeWakesStoppedByPerson(ctx, q, is.ID, deref(is.AssigneeID), s.clock().UnixMilli()); err != nil {
					return err
				}
			}
			if err := s.stopWork(ctx, q, a, acc.Project, &is, false); err != nil {
				return err
			}
			is, err = s.shownIssue(ctx, q, a, is.ID)
			return err
		}
		stoppedID, err = s.stopOpenIssueJob(ctx, q, a, acc.Project, &is, agent)
		if err != nil {
			return err
		}
		is, err = s.shownIssue(ctx, q, a, is.ID)
		return err
	})
	if err == nil {
		_ = s.deliverPendingTalkNotices(ctx, s.clock())
	}
	return is, stoppedID, err
}

func (s *Service) stopChosenIssueJob(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, jobID string) (string, error) {
	j, err := s.lockIssueJob(ctx, q, is.ID, jobID)
	if err != nil {
		return "", err
	}
	if a.Kind == "agent" {
		ok, err := mayStopAgentJob(ctx, q, a, p.ID, deref(j.AgentID), is)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errForbidden
		}
	}
	if err := s.stopLockedJob(ctx, q, a, p, is, "", j); err != nil {
		return "", err
	}
	return j.ID, nil
}

func (s *Service) stopOpenIssueJob(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, assignedAgent bool) (string, error) {
	var open []struct {
		ID        string  `db:"id"`
		AgentID   *string `db:"agent_id"`
		AgentName string  `db:"agent_name"`
		OwnerName *string `db:"owner_name"`
		State     string  `db:"state"`
		Reason    string  `db:"reason"`
	}
	err := q.Select(ctx, &open, `SELECT j.id, j.agent_id, COALESCE(u.name, '') AS agent_name, ow.name AS owner_name, j.state, j.reason
		FROM agent_jobs j
		LEFT JOIN users u ON u.id = j.agent_id
		LEFT JOIN users ow ON ow.id = u.owner_id
		WHERE j.issue_id = ? AND j.talk_id IS NULL AND j.state IN ('queued', 'running', 'waiting')
		ORDER BY j.id`, is.ID)
	if err != nil {
		return "", err
	}
	if len(open) == 0 {
		switch {
		case !assignedAgent || is.ResolvedAt != nil:
			return "", fail(http.StatusConflict, "wrong_state", "No agent works on this issue")
		case deref(is.AgentState) == agentNeedsApproval:
			return "", fail(http.StatusConflict, "wrong_state", "The agent has not begun, because its owner has yet to approve")
		default:
			return "", fail(http.StatusConflict, "wrong_state", "The agent is stopped on this issue already")
		}
	}
	stoppable := open[:0]
	for _, row := range open {
		if a.Kind != "agent" {
			stoppable = append(stoppable, row)
			continue
		}
		ok, err := mayStopAgentJob(ctx, q, a, p.ID, deref(row.AgentID), is)
		if err != nil {
			return "", err
		}
		if ok {
			stoppable = append(stoppable, row)
		}
	}
	if len(stoppable) == 0 {
		return "", errForbidden
	}
	if len(stoppable) > 1 {
		parts := make([]string, len(stoppable))
		for i, row := range stoppable {
			label := "deleted agent"
			if row.AgentID != nil {
				label = QuoteName(PersonName("agent", row.AgentName, row.OwnerName))
			}
			parts[i] = row.ID + " (" + label + ", " + row.State + ", " + row.Reason + ")"
		}
		return "", fail(http.StatusConflict, "ambiguous", "Several open jobs on "+is.Key+". Pass job_id to stop_agent_job (or call POST /jobs/{id}/stop): "+strings.Join(parts, ", "))
	}
	return s.stopChosenIssueJob(ctx, q, a, p, is, stoppable[0].ID)
}

// stopWork stops the agent that is assigned to an issue. With paused that follows from
// the stop of all its work, before it could begin, so no person did it just now.
func (s *Service) stopWork(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, paused bool) error {
	return s.stopWorkWithDetail(ctx, q, a, p, is, paused, "Stopped")
}

func (s *Service) stopWorkWithDetail(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, paused bool, detail string) error {
	if err := dropWakes(ctx, q, is.ID); err != nil {
		return err
	}
	if err := clearAgentReviewWake(ctx, q, is.ID); err != nil {
		return err
	}
	// Comments and mentions are reasons to start as well.
	if err := q.Exec(ctx, `DELETE FROM webhook_deliveries WHERE state = 'pending' AND webhook_id IN (SELECT id FROM webhooks WHERE agent_id IN `+oneAgent+`)
		AND event_id IN (SELECT id FROM events WHERE issue_id = ?)`, is.AssigneeID, is.ID); err != nil {
		return err
	}
	is.AgentState = optional(agentStopped)
	if err := s.releaseAgent(ctx, q, a, is, closedAgentStopped); err != nil {
		return err
	}
	if err := s.stopJobsOfIssue(ctx, q, a, is.ID, deref(is.AssigneeID), jobStopped, detail); err != nil {
		return err
	}
	e := issueEvent(p, is.ID, "agent.stopped").changed("", nil, is.AssigneeID)
	e.BySystem = paused
	return s.record(ctx, q, a, e)
}

// isPaused reports whether all work of an agent is stopped, which holds for all of its
// names. Until the transaction ends that stays so, and PauseAgent, which waits, finds what
// was assigned in it.
func isPaused(ctx context.Context, q *store.Q, userID string) (paused bool, err error) {
	agentID, err := mainAgent(ctx, q, userID)
	if err != nil {
		return false, err
	}
	if err := q.Share(ctx, "users", agentID); err != nil {
		return false, err
	}
	err = q.Get(ctx, &paused, `SELECT agent_paused_at IS NOT NULL FROM users WHERE id = ?`, agentID)
	return paused, err
}

// PauseAgent stops all work of an agent under all of its names, in every workspace. Only its
// owner may do that. Once more it stops what it had missed.
func (s *Service) PauseAgent(ctx context.Context, a Actor, id string) (AgentPause, error) {
	out, err := s.setPaused(ctx, a, id, true)
	if err != nil {
		return out, err
	}
	// From here on nothing new comes along, so each issue can have a transaction of its own.
	out.Issues, err = s.stopAll(ctx, a, id)
	if err == nil {
		if dErr := s.deliverPendingTalkNotices(ctx, s.clock()); dErr != nil {
			s.Log.Warn("failed to deliver talk no-answer notice", "err", dErr)
		}
	}
	return out, err
}

// stopAll stops an agent on each open issue that it has, as long as it is paused, and
// counts them.
func (s *Service) stopAll(ctx context.Context, a Actor, id string) (n int, err error) {
	working := filter{}
	working.add("i.assignee_id IN "+oneAgent+" AND i.resolved_at IS NULL AND COALESCE(i.agent_state, '') NOT IN ('needs_approval', 'stopped')", id)
	_, err = s.eachMatching(ctx, working, func(q *store.Q, p Project, is *Issue) error {
		// Its owner can have let it work again meanwhile.
		if paused, err := isPaused(ctx, q, id); err != nil || !paused {
			return err
		}
		q.AfterCommit(func() { n++ })
		return s.stopWork(ctx, q, a, p, is, false)
	})
	return n, err
}

// ResumeAgent lets an agent work again, and with startIssues also starts it on the
// issues on which it is stopped. One that cannot be started, such as for the standard of
// its project, stays as it is.
func (s *Service) ResumeAgent(ctx context.Context, a Actor, id string, startIssues bool) (AgentPause, error) {
	out, err := s.setPaused(ctx, a, id, false)
	if err != nil || !startIssues {
		return out, err
	}
	var ids []string
	if err := s.DB.Q().Select(ctx, &ids, `SELECT id FROM issues WHERE assignee_id IN `+oneAgent+` AND agent_state = 'stopped' AND archived_at IS NULL AND deleted_at IS NULL ORDER BY id`, id); err != nil {
		return out, err
	}
	for _, issueID := range ids {
		_, err := s.startAgent(ctx, a, issueID, func(q *store.Q, is Issue) error {
			mine, err := sameAgent(ctx, q, deref(is.AssigneeID), id)
			if err == nil && (!mine || deref(is.AgentState) != agentStopped) {
				err = errNotFound
			}
			return err
		})
		if status, _, _ := StatusOf(err); err != nil && status >= http.StatusInternalServerError {
			return out, err
		} else if err == nil {
			out.Issues++
		}
	}
	return out, nil
}

func (s *Service) setPaused(ctx context.Context, a Actor, id string, paused bool) (AgentPause, error) {
	out := AgentPause{ID: id}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.managedUser(ctx, q, a, id); err != nil {
			return err
		}
		if id == "" || id == a.UserID {
			return errNotFound
		}
		if err := notAName(ctx, q, id, anything); err != nil {
			return err
		}
		now := store.Now()
		set, args := `agent_paused_at = NULL`, []any{now, id}
		if paused {
			set, args = `agent_paused_at = COALESCE(agent_paused_at, ?)`, []any{now, now, id}
		}
		if err := q.Exec(ctx, `UPDATE users SET `+set+`, updated_at = ? WHERE id = ?`, args...); err != nil {
			return err
		}
		if err := q.Get(ctx, &out.PausedAt, `SELECT agent_paused_at FROM users WHERE id = ?`, id); err != nil {
			return err
		}
		if paused {
			// Also what named it on a page or on an issue that somebody else has.
			if err := q.Exec(ctx, `DELETE FROM webhook_deliveries WHERE state = 'pending' AND webhook_id IN (SELECT id FROM webhooks WHERE agent_id IN `+oneAgent+`)
				AND event_id IN (SELECT id FROM events WHERE kind <> 'agent.stopped')`, id); err != nil {
				return err
			}
			if err := s.stopJobsOfAgent(ctx, q, a, id, jobStopped, "The agent was paused"); err != nil {
				return err
			}
		}
		var workspaces []string
		if err := q.Select(ctx, &workspaces, `SELECT workspace_id FROM workspace_members WHERE user_id = ? ORDER BY workspace_id`, id); err != nil {
			return err
		}
		for _, w := range workspaces {
			if err := s.announce(ctx, q, a, Event{WorkspaceID: w, Kind: "member.updated"}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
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
	// Kura stops what is given to an agent whose owner had stopped it before.
	if err := q.Get(ctx, &out.By, `SELECT MAX(CASE WHEN via = 'system' THEN (SELECT owner_id FROM users WHERE id = ?) ELSE actor_id END)
		FROM events WHERE id = (SELECT MAX(id) FROM events WHERE issue_id = ? AND kind = 'agent.stopped')`, is.AssigneeID, is.ID); err != nil {
		return nil, err
	}
	err := q.Get(ctx, &out.Handover, `SELECT EXISTS (SELECT 1 FROM handovers WHERE issue_id = ? AND author_id IN `+oneAgent+` AND created_at >= ?)`, is.ID, is.AssigneeID, out.At)
	return &out, err
}

const codeStopped = "stopped"

// errStillPaused refuses to start an agent on one issue while all its work is stopped.
var errStillPaused = fail(http.StatusConflict, "agent_paused", "The owner of this agent has stopped all its work, and has to let it work again first")

// errPaused refuses an agent whose owner has stopped all its work.
var errPaused = fail(http.StatusConflict, codeStopped, "The owner of this agent has stopped all its work. Do not go on")

// heldBack refuses the agent of a stopped issue. All that it may do is leave a handover
// note, also while all its work is stopped. A stop holds for all names of an agent, or
// another program with the same key would go on.
func (is Issue) heldBack(ctx context.Context, q *store.Q, a Actor) error {
	if a.Kind != "agent" {
		return nil
	}
	mine := deref(is.AgentState) == agentStopped
	if mine {
		var err error
		if mine, err = a.owns(ctx, q, is.AssigneeID); err != nil {
			return err
		}
	}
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
		who := "Somebody"
		if name != "" {
			who = QuoteName(name)
		}
		return fail(http.StatusConflict, codeStopped, who+" stopped the work on "+is.Key+". Do not go on")
	case a.paused && !mine:
		// Only a note comes this far, and it belongs to work that was stopped.
		return errPaused
	}
	return nil
}

// heldBackOn does the same for many issues that somebody changes at once.
func heldBackOn(ctx context.Context, q *store.Q, a Actor, ids []string) error {
	if a.Kind != "agent" {
		return nil
	}
	var stopped []string
	if err := q.Select(ctx, &stopped, `SELECT id FROM issues WHERE assignee_id IN `+oneAgent+` AND agent_state = 'stopped' ORDER BY id`, a.UserID); err != nil {
		return err
	}
	for _, id := range stopped {
		if !slices.Contains(ids, id) {
			continue
		}
		is, err := loadIssue(ctx, q, id)
		if err != nil {
			return err
		}
		return is.heldBack(ctx, q, a)
	}
	return nil
}

// goesOn checks that a may end the stop of an issue. The stop of a person is ended by people
// only. What an agent stopped goes on with any agent that may stop it as well. What Kura does
// for merged code goes on all the same. The code is not that of heldBack, because nobody
// stopped a.
func (is Issue) goesOn(ctx context.Context, q *store.Q, a Actor) error {
	if deref(is.AgentState) != agentStopped || !a.forAgent && (a.UserID == "" || !a.byProgram() && a.Kind != "agent") {
		return nil
	}
	if a.Kind == "agent" && !a.forAgent {
		var byAgent bool
		if err := q.Get(ctx, &byAgent, `SELECT EXISTS (SELECT 1 FROM events e JOIN users u ON u.id = e.actor_id
			WHERE e.id = (SELECT MAX(id) FROM events WHERE issue_id = ? AND kind = 'agent.stopped') AND e.via <> 'system' AND u.kind = 'agent')`, is.ID); err != nil {
			return err
		}
		if byAgent {
			if ok, err := mayStopAgentJob(ctx, q, a, is.ProjectID, deref(is.AssigneeID), &is); err != nil || ok {
				return err
			}
			return fail(http.StatusConflict, "held", "The work on "+is.Key+" was stopped. Only a person, or an agent that may stop it, can let it go on")
		}
	}
	return fail(http.StatusConflict, "held", "The work on "+is.Key+" was stopped. Only a person can let it go on, in the web app")
}

// onlyHandover reports whether in changes nothing and leaves a handover note.
func (in IssueInput) onlyHandover() bool {
	note := in.Handover != nil
	in.Handover = nil
	return note && reflect.ValueOf(in).IsZero()
}

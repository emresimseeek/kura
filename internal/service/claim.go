package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// Taking an issue, and noticing when the agent that has it falls silent.
// docs/api.md, "Issues", has the rules.

// signEvery is how often a sign of life is written for one issue.
const signEvery = time.Minute

// Claim is an issue that somebody took to work on it.
type Claim struct {
	Issue IssueDetail `json:"issue"`
	// AlreadyHeld is set when the caller's own account had the issue before.
	AlreadyHeld *Held `json:"already_held" doc:"Set when the account had the issue already. Several sessions can share one account, so another one may be working on it"`
}

// Held says how an account came to hold an issue.
type Held struct {
	Since   *int64  `json:"since"`
	Key     *string `json:"key" doc:"The name of the API key that took it"`
	ThisKey bool    `json:"this_key" doc:"Whether that is the key of this request"`
	SeenAt  *int64  `json:"seen_at" doc:"The last sign of life of the agent"`
}

// ClaimInput is what a claim sets besides.
type ClaimInput struct {
	DueDate *string `json:"due_date,omitempty" doc:"For an issue without one, because a project can ask for it before work begins"`
}

// begunBy reports whether a, the assignee, has begun with an issue and not only
// been given it.
func (is Issue) begunBy(a Actor, category string) bool {
	switch deref(is.AgentState) {
	case agentWorking, agentWaiting, agentQuiet:
		return true
	case "":
		// People have no state. Agents get one with their first call.
		return a.Kind != "agent" && category == "in_progress"
	}
	return false
}

// heldSince is when the agent took the issue, or else when it was assigned.
func (is Issue) heldSince(ctx context.Context, q *store.Q) (*int64, error) {
	if is.ClaimedAt != nil {
		return is.ClaimedAt, nil
	}
	var at *int64
	err := q.Get(ctx, &at, `SELECT MAX(created_at) FROM events WHERE issue_id = ? AND field = 'assignee_id' AND new_value = ?`, is.ID, is.AssigneeID)
	return at, err
}

// ClaimIssue gives an issue to the caller and starts it, in one transaction. Of
// two calls at once only one succeeds.
func (s *Service) ClaimIssue(ctx context.Context, a Actor, ref string, in ClaimInput) (Claim, error) {
	id, held, err := s.claim(ctx, a, ref, in, false)
	if err != nil {
		return Claim{}, err
	}
	d, err := s.Issue(ctx, a, id)
	return Claim{d, held}, err
}

// maxClaims is how many issues ClaimNext tries, while others are faster or
// rules refuse the change.
const maxClaims = 50

// ClaimNext takes the issue of a project that is ready and comes first: by
// priority, then due date, then place. When only its due date stands in the way,
// the caller hears that at once instead of getting less urgent work.
func (s *Service) ClaimNext(ctx context.Context, a Actor, projectID string, in ClaimInput) (Claim, error) {
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, projectID, canWrite)
	if err != nil {
		return Claim{}, err
	}
	if a.Kind == "agent" && acc.Project.AgentApproval {
		return Claim{}, errApproval
	}
	if deref(in.DueDate) != "" {
		if err := date("Due date", *in.DueDate); err != nil {
			return Claim{}, err
		}
	}
	visible, err := s.visibleProjects(ctx, q, a, acc.Project.WorkspaceID)
	if err != nil {
		return Claim{}, err
	}
	var refused error
	var tried []string
	for len(tried) < maxClaims {
		var f filter
		f.add("i.project_id = ?", projectID)
		f.ready(visible)
		if a.Kind == "agent" {
			f.add(notOutside)
		}
		if err := s.outsideIssueFilter(ctx, q, a, &f, "i.id"); err != nil {
			return Claim{}, err
		}
		if len(tried) > 0 {
			var again filter
			again.in("i.id", tried)
			f.add("NOT "+again.String(), again.args...)
		}
		var next struct {
			ID     string `db:"id"`
			Number int64  `db:"number"`
		}
		err := q.Get(ctx, &next, `SELECT i.id, i.number FROM issues i WHERE `+f.String()+` ORDER BY `+urgency+` DESC,
			CASE WHEN i.due_date IS NULL THEN 1 ELSE 0 END, i.due_date, i.rank, i.id LIMIT 1`, f.args...)
		if store.NotFound(err) {
			break
		}
		if err != nil {
			return Claim{}, err
		}
		tried = append(tried, next.ID)
		_, _, err = s.claim(ctx, a, next.ID, in, true)
		if err == nil {
			d, err := s.Issue(ctx, a, next.ID)
			return Claim{Issue: d}, err
		}
		status, code, message := StatusOf(err)
		// Nothing but the date of the request can be invalid in a claim.
		if onlyDue(err) || (code == "invalid" && deref(in.DueDate) != "") {
			return Claim{}, &Error{Status: status, Code: code, Message: issueKey(acc.Project.Key, next.Number) + ": " + message, Missing: MissingOf(err)}
		}
		if status != http.StatusConflict && status != http.StatusUnprocessableEntity && !errors.Is(err, errNotFound) {
			return Claim{}, err
		}
		if !errors.Is(err, errTaken) && !errors.Is(err, errNotFound) && refused == nil {
			refused = err
		}
	}
	if refused != nil {
		return Claim{}, refused
	}
	return Claim{}, fail(http.StatusConflict, "none_ready", "No issue of this project is ready: planned, not blocked, complete and without an assignee")
}

var (
	errApproval = fail(http.StatusConflict, "approval_needed",
		"In this project a person approves before an agent starts. Assign the issue to yourself, and take it when it is approved")
	errOutside = fail(http.StatusConflict, "approval_needed",
		"Somebody without write rights at GitHub wrote this issue. A person has to assign it to an agent, or approve that the agent takes it")
	// errTaken stays inside ClaimNext, which goes on with another issue.
	errTaken = fail(http.StatusConflict, "held", "Somebody else has this issue")
)

// claim takes one issue. With next it has to be ready still.
func (s *Service) claim(ctx context.Context, a Actor, ref string, with ClaimInput, next bool) (id string, held *Held, err error) {
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		// The issue is locked and read again here, so what follows still holds
		// when it is changed.
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		id = is.ID
		if a, err = a.signsStill(ctx, q); err != nil {
			return err
		}
		if next {
			visible, err := s.visibleProjects(ctx, q, a, acc.Project.WorkspaceID)
			if err != nil {
				return err
			}
			f := filter{}
			f.add("i.id = ?", is.ID)
			f.ready(visible)
			var ready bool
			if err := q.Get(ctx, &ready, `SELECT EXISTS (SELECT 1 FROM issues i WHERE `+f.String()+`)`, f.args...); err != nil {
				return err
			}
			if !ready {
				return errTaken
			}
		}
		switch {
		case is.ResolvedAt != nil:
			return fail(http.StatusConflict, "wrong_state", "The issue is done")
		case is.ArchivedAt != nil:
			return fail(http.StatusConflict, "wrong_state", "The issue is archived. Take it out of the archive first")
		}
		category, err := statusCategory(ctx, q, is.StatusID)
		if err != nil {
			return err
		}
		mine := deref(is.AssigneeID) == a.UserID
		if is.AssigneeID != nil && !mine {
			return is.heldByOther(ctx, q)
		}
		if a.Kind == "agent" && !mine {
			if outside, err := fromOutside(ctx, q, is.ID); err != nil {
				return err
			} else if outside {
				return errOutside
			}
		}
		if a.Kind == "agent" && (deref(is.AgentState) == agentNeedsApproval || (!mine && acc.Project.AgentApproval)) {
			return errApproval
		}
		in := IssueInput{AssigneeID: &a.UserID}
		if is.DueDate == nil {
			in.DueDate = with.DueDate
		}
		if category != inProgress {
			status, err := firstStatus(ctx, q, acc, is.StatusID, inProgress)
			if err != nil {
				return err
			}
			in.StatusID = optional(status)
		}
		if mine && is.begunBy(a, category) {
			quiet := deref(is.AgentState) == agentQuiet
			if held, err = is.heldBefore(ctx, q, a); err != nil {
				return err
			}
			// An agent can have worked on it, or written a comment, without starting it.
			if in.DueDate != nil || in.StatusID != nil {
				if err := s.changeIssue(ctx, q, a, acc, &is, in); err != nil {
					return err
				}
			}
			if !quiet {
				return nil
			}
			// Whoever had it is gone, so this session takes its place.
			is.ClaimedAt, is.ClaimedKeyID = nil, nil
			if err := q.Exec(ctx, `DELETE FROM wake_issue_holders WHERE issue_id = ?`, is.ID); err != nil {
				return err
			}
			if err := agentAlive(ctx, q, a, &is); err != nil {
				return err
			}
			return s.announce(ctx, q, a, issueEvent(acc.Project, is.ID, "issue.updated"))
		}
		return s.changeIssue(ctx, q, a, acc, &is, in)
	})
	return id, held, err
}

// firstStatus is the first status of a category that the rules allow, or empty
// where the project has none.
func firstStatus(ctx context.Context, q *store.Q, acc projectAccess, from, category string) (string, error) {
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT id FROM statuses WHERE project_id = ? AND category = ? ORDER BY rank, id`, acc.Project.ID, category); err != nil {
		return "", err
	}
	var refused error
	for _, id := range ids {
		if refused = checkTransition(ctx, q, acc, from, id); refused == nil {
			return id, nil
		}
	}
	return "", refused
}

func (is Issue) heldByOther(ctx context.Context, q *store.Q) error {
	since, err := is.heldSince(ctx, q)
	if err != nil {
		return err
	}
	name, err := targetName(ctx, q, "user", *is.AssigneeID)
	if err != nil {
		return err
	}
	text := QuoteName(name) + " has this issue"
	if since != nil {
		text += " since " + time.UnixMilli(*since).UTC().Format(time.RFC3339)
	}
	if deref(is.AgentState) == agentQuiet && is.AgentSeenAt != nil {
		text += " and was last heard of at " + time.UnixMilli(*is.AgentSeenAt).UTC().Format(time.RFC3339)
	}
	return fail(http.StatusConflict, "held", text)
}

func (is Issue) heldBefore(ctx context.Context, q *store.Q, a Actor) (*Held, error) {
	since, err := is.heldSince(ctx, q)
	if err != nil {
		return nil, err
	}
	held := &Held{Since: since, SeenAt: is.AgentSeenAt, ThisKey: a.KeyID != "" && deref(is.ClaimedKeyID) == a.KeyID}
	if is.ClaimedKeyID != nil {
		// The key can be gone.
		name, err := targetName(ctx, q, "api_key", *is.ClaimedKeyID)
		if err != nil {
			return nil, err
		}
		held.Key = optional(name)
	}
	return held, nil
}

// Taking back

// TakeBackAgent takes an issue away from an agent, so that anybody can start it.
func (s *Service) TakeBackAgent(ctx context.Context, a Actor, ref string) (Issue, error) {
	var is Issue
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var acc projectAccess
		var err error
		if is, acc, err = s.issue(ctx, q, a, ref, canWrite); err != nil {
			return err
		}
		if is.AssigneeID == nil || is.AgentState == nil {
			return fail(http.StatusConflict, "wrong_state", "No agent has this issue")
		}
		if err := is.goesOn(ctx, q, a); err != nil {
			return err
		}
		if err := s.takeBack(ctx, q, a, acc.Project, &is, nil); err != nil {
			return err
		}
		is, err = s.shownIssue(ctx, q, a, is.ID)
		return err
	})
	return is, err
}

// takeBack ends the work of an agent on an issue. One in progress goes back to
// where new issues start. That undoes the start, so the rules for changes of
// status and the standard do not stand in the way. why goes before the changes in
// the history.
func (s *Service) takeBack(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, why []Event) error {
	before := *is
	category, err := statusCategory(ctx, q, is.StatusID)
	if err != nil {
		return err
	}
	if category == "in_progress" {
		if is.StatusID, err = openStatus(ctx, q, p.ID); err != nil {
			return err
		}
	}
	is.AssigneeID = nil
	gaps, err := issueGaps(ctx, q, is)
	if err != nil {
		return err
	}
	is.UpdatedAt = store.Now()
	if err := q.Exec(ctx, `UPDATE issues SET status_id = ?, assignee_id = NULL, standard_missing = ?, updated_at = ? WHERE id = ?`,
		is.StatusID, gaps, is.UpdatedAt, is.ID); err != nil {
		return err
	}
	if err := dropWakes(ctx, q, is.ID); err != nil {
		return err
	}
	if err := s.setAgentState(ctx, q, a, is, ""); err != nil {
		return err
	}
	events := issueChanges(p, before, *is)
	if err := afterReview(ctx, q, before, events); err != nil {
		return err
	}
	return s.record(ctx, q, a, append(why, events...)...)
}

// giveBack takes the issues that match where from agents that leave, whether they
// had begun or not, also those in the archive and the trash. It is given conditions on
// issues i and projects p. The workspaces must be locked.
func (s *Service) giveBack(ctx context.Context, q *store.Q, a Actor, where string, args ...any) error {
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id JOIN users u ON u.id = i.assignee_id
		WHERE u.kind = 'agent' AND i.resolved_at IS NULL AND `+where+` ORDER BY i.id`, args...); err != nil {
		return err
	}
	for _, id := range ids {
		p, err := projectWith(ctx, q, id)
		if err != nil {
			return err
		}
		is, err := loadIssue(ctx, q, id)
		if err != nil {
			return err
		}
		if err := s.takeBack(ctx, q, a, p, &is, []Event{issueEvent(p, id, "agent.removed").changed("", is.AssigneeID, nil)}); err != nil {
			return err
		}
	}
	return nil
}

// dropWakes forgets requests to start that are still being sent.
func dropWakes(ctx context.Context, q *store.Q, issueID string) error {
	return q.Exec(ctx, `DELETE FROM webhook_deliveries WHERE state = 'pending' AND event_id IN
		(SELECT id FROM events WHERE issue_id = ? AND kind IN ('agent.assigned', 'agent.answered'))`, issueID)
}

// closeQuestions ends the open questions of the issues that match where, which
// nobody waits for any more. When reason is closedIssueFinished all open questions
// on those issues close; otherwise only questions holding the issue close.
func closeQuestions(ctx context.Context, q *store.Q, reason, where string, args ...any) error {
	holdSQL := ""
	if reason != closedIssueFinished {
		holdSQL = " AND holds"
	}
	return q.Exec(ctx, `UPDATE questions SET state = 'closed', waits_for_asker = FALSE, closed_reason = ?, closed_at = ? WHERE state = 'open'`+holdSQL+` AND issue_id IN (SELECT id FROM issues WHERE `+where+`)`,
		append([]any{reason, store.Now()}, args...)...)
}

// Signs of life

// agentAlive writes that the assigned agent did something with an issue. It
// works from now on, unless it waits for an answer.
func agentAlive(ctx context.Context, q *store.Q, a Actor, is *Issue) error {
	now, state := store.Now(), deref(is.AgentState)
	next := agentWorking
	if state == agentWaiting {
		next = state
	}
	if state == next && is.ClaimedAt != nil && is.AgentSeenAt != nil && now-*is.AgentSeenAt < signEvery.Milliseconds() {
		// A person can have sent it back since.
		return followRun(ctx, q, a, *is)
	}
	if is.ClaimedAt == nil {
		is.ClaimedAt, is.ClaimedKeyID = &now, optional(a.KeyID)
		if state == next && is.AgentStateAt != nil {
			// It has worked on this since before claims were written down.
			is.ClaimedAt = is.AgentStateAt
		}
	}
	if state != next {
		is.AgentState, is.AgentStateAt = &next, &now
	}
	is.AgentSeenAt = &now
	if err := q.Exec(ctx, `UPDATE issues SET agent_state = ?, agent_state_at = ?, agent_seen_at = ?, claimed_at = ?, claimed_key_id = ? WHERE id = ?`,
		is.AgentState, is.AgentStateAt, is.AgentSeenAt, is.ClaimedAt, is.ClaimedKeyID, is.ID); err != nil {
		return err
	}
	return followRun(ctx, q, a, *is)
}

// sign is an agent and an issue that it did something with.
type sign struct{ agentID, issueID string }

// signLog holds signs of life from calls, reading included, until they are
// written in the background.
type signLog struct {
	// waiting keeps a sign until it is written, so that whoever flushes them at the
	// same time, or after a failure, does not miss it.
	waiting map[sign]int64
	// last is when a sign was noted the last time, so that not every call writes.
	last map[sign]int64
}

// note must be called with the lock of the call log.
func (l *signLog) note(x sign, at int64) {
	if last, ok := l.last[x]; ok && at-last < signEvery.Milliseconds() {
		return
	}
	if l.last == nil {
		l.last = map[sign]int64{}
	}
	if l.waiting == nil {
		l.waiting = map[sign]int64{}
	}
	maps.DeleteFunc(l.last, func(_ sign, last int64) bool { return at-last >= signEvery.Milliseconds() })
	l.last[x], l.waiting[x] = at, at
}

// flushSigns writes the signs of life that wait. Those of agents that do not
// have the issue change nothing.
func (s *Service) flushSigns(ctx context.Context) error {
	signs := &s.calls.signs
	s.calls.mu.Lock()
	waiting := maps.Clone(signs.waiting)
	s.calls.mu.Unlock()
	for _, x := range slices.SortedFunc(maps.Keys(waiting), func(a, b sign) int { return strings.Compare(a.issueID+a.agentID, b.issueID+b.agentID) }) {
		if err := s.writeSign(ctx, x, waiting[x]); err != nil {
			return err
		}
		s.calls.mu.Lock()
		if signs.waiting[x] == waiting[x] {
			delete(signs.waiting, x)
		}
		s.calls.mu.Unlock()
	}
	return nil
}

func (s *Service) writeSign(ctx context.Context, x sign, at int64) error {
	if err := s.DB.Q().Exec(ctx, `UPDATE issues SET agent_seen_at = ? WHERE id = ? AND assignee_id = ? AND agent_state IN ('working', 'waiting')
		AND (agent_seen_at IS NULL OR agent_seen_at < ?)`, at, x.issueID, x.agentID, at); err != nil {
		return err
	}
	if err := seeRun(ctx, s.DB.Q(), x.issueID, x.agentID, at); err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		n, err := q.ExecN(ctx, `UPDATE issues SET agent_state = 'working', agent_state_at = ?, agent_seen_at = ? WHERE id = ? AND assignee_id = ? AND agent_state = 'quiet'`,
			at, at, x.issueID, x.agentID)
		if err != nil || n == 0 {
			return err
		}
		p, err := projectWith(ctx, q, x.issueID)
		if err != nil {
			return err
		}
		return s.announce(ctx, q, systemActor, issueEvent(p, x.issueID, "issue.updated"))
	})
}

// projectWith loads the project of an issue without checking access.
func projectWith(ctx context.Context, q *store.Q, issueID string) (p Project, err error) {
	err = q.Get(ctx, &p, `SELECT p.* FROM projects p JOIN issues i ON i.project_id = p.id WHERE i.id = ?`, issueID)
	return p, err
}

// Quiet agents

// activeElsewhere reports whether the issue's agent made a non-usage call
// through any of its keys in the same workspace within times times the project's
// quiet minutes.
func activeElsewhere(times, now int64) (string, []any) {
	// api_key_calls is indexed on (api_key_id, id). Bound id by times the largest
	// quiet window, using min with store.Now() so tests that move s.clock forward
	// still see recent calls.
	minID := store.IDAt(min(now, store.Now()) - times*slices.Max(agentQuietTimes)*time.Minute.Milliseconds())
	return `EXISTS (SELECT 1 FROM users u
		JOIN api_keys k ON k.user_id = COALESCE(u.program_of, u.id)
		JOIN api_key_calls c ON c.api_key_id = k.id
		WHERE u.id = i.assignee_id AND c.id >= ? AND c.workspace_id = p.workspace_id
		AND c.action <> '` + reportsUsage + `' AND c.created_at + p.agent_quiet_minutes * ? > ?)`,
		[]any{minID, times * time.Minute.Milliseconds(), now}
}

// silent finds issues whose agent is in state and gave no sign of life for times
// the minutes that its project allows. An unknown one is not counted. When
// elsewhere is false, the agent must have made no workspace call within
// callTimes the project's minutes; when true, it must have made one within that
// window. While it waited for an answer, or the issue for a person, it had
// nothing to say, so the time starts again after that: also when the status is
// gone or belongs to the project that the issue came from, or when somebody took
// its mark away.
func silent(state string, times, callTimes, now int64, elsewhere bool) filter {
	var f filter
	f.add("i.agent_state = ? AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL AND p.archived_at IS NULL", state)
	f.add("p.agent_quiet_minutes > 0 AND i.agent_seen_at IS NOT NULL AND i.agent_seen_at + p.agent_quiet_minutes * ? <= ?", times*time.Minute.Milliseconds(), now)
	f.add("NOT EXISTS (SELECT 1 FROM questions x WHERE x.issue_id = i.id AND x.holds AND x.closed_at + p.agent_quiet_minutes * ? > ?)", times*time.Minute.Milliseconds(), now)
	f.add("NOT EXISTS (SELECT 1 FROM statuses st WHERE st.id = i.status_id AND st.waits_for_person)")
	f.add(`NOT EXISTS (SELECT 1 FROM events ev LEFT JOIN statuses st ON st.id = ev.old_value
		WHERE ev.issue_id = i.id AND ev.field IN ('status_id', 'project_id') AND (st.id IS NULL OR st.waits_for_person)
		AND ev.created_at + p.agent_quiet_minutes * ? > ?)`, times*time.Minute.Milliseconds(), now)
	f.add(`NOT EXISTS (SELECT 1 FROM events ev WHERE ev.workspace_id = p.workspace_id AND ev.project_id = p.id AND ev.issue_id IS NULL
		AND ev.field = 'waits_for_person' AND ev.new_value = 'false' AND ev.created_at + p.agent_quiet_minutes * ? > ?)`, times*time.Minute.Milliseconds(), now)
	if state == agentWorking {
		f.add(`NOT EXISTS (SELECT 1 FROM agent_jobs j WHERE j.issue_id = i.id AND j.state IN ('queued', 'waiting'))`)
		f.add(`NOT EXISTS (SELECT 1 FROM agent_jobs j JOIN runners r ON r.id = j.runner_id WHERE j.issue_id = i.id AND j.state = 'running' AND r.last_seen_at >= ?)`, now-runnerMissingAfter.Milliseconds())
	} else {
		f.add(`NOT EXISTS (SELECT 1 FROM agent_jobs j WHERE j.issue_id = i.id AND j.state IN ('queued', 'running', 'waiting'))`)
	}
	cond, args := activeElsewhere(callTimes, now)
	if elsewhere {
		f.add(cond, args...)
	} else {
		f.add("NOT "+cond, args...)
	}
	return f
}

const (
	quietLeftBehindMultiplier    = 4
	takeBackLeftBehindMultiplier = 8
)

// MarkQuietAgents shows issues whose agent has fallen silent by the given time
// and tells the people responsible once per agent and project. While an agent is
// active elsewhere in the workspace, its untouched issues turn quiet later
// without a notification; if the agent later falls silent everywhere, those
// issues are included and told too. Where the project wants that, it takes them
// back later.
func (s *Service) MarkQuietAgents(ctx context.Context, now time.Time) error {
	// Calls and signs made just now may still be waiting in memory.
	if err := s.FlushCalls(ctx); err != nil {
		return err
	}
	nowMs := now.UnixMilli()
	mark := func(q *store.Q, p Project, is *Issue, notify bool) error {
		is.AgentState = optional(agentQuiet)
		if err := q.Exec(ctx, `UPDATE issues SET agent_state = ?, agent_state_at = ? WHERE id = ?`, is.AgentState, nowMs, is.ID); err != nil {
			return err
		}
		field := ""
		if !notify {
			field = "left_behind"
		}
		if err := s.record(ctx, q, systemActor, issueEvent(p, is.ID, "agent.quiet").changed(field, nil, is.AssigneeID)); err != nil {
			return err
		}
		if !notify || is.AssigneeID == nil {
			return nil
		}
		return s.notifyQuietAgent(ctx, q, p, is, nowMs)
	}
	if err := s.eachSilent(ctx, silent(agentWorking, 1, 1, nowMs, false), func(q *store.Q, p Project, is *Issue) error {
		return mark(q, p, is, true)
	}); err != nil {
		return err
	}
	// Issues that turned quiet while the agent worked elsewhere were not notified
	// yet. Once the agent falls silent everywhere, tell them (once) and clear the
	// marker so a deleted notice does not reappear.
	leftBehindQuiet := silent(agentQuiet, 1, 1, nowMs, false)
	leftBehindQuiet.add(`(SELECT ev.field FROM events ev WHERE ev.issue_id = i.id AND ev.kind = 'agent.quiet' ORDER BY ev.id DESC LIMIT 1) = 'left_behind'`)
	if err := s.eachSilent(ctx, leftBehindQuiet, func(q *store.Q, p Project, is *Issue) error {
		if is.AssigneeID == nil {
			return nil
		}
		if err := q.Exec(ctx, `UPDATE events SET field = '' WHERE id = (SELECT id FROM events WHERE issue_id = ? AND kind = 'agent.quiet' ORDER BY id DESC LIMIT 1) AND field = 'left_behind'`, is.ID); err != nil {
			return err
		}
		return s.notifyQuietAgent(ctx, q, p, is, nowMs)
	}); err != nil {
		return err
	}
	if err := s.eachSilent(ctx, silent(agentWorking, quietLeftBehindMultiplier, 1, nowMs, true), func(q *store.Q, p Project, is *Issue) error {
		return mark(q, p, is, false)
	}); err != nil {
		return err
	}
	takeBack := func(times int64, elsewhere bool) error {
		gone := silent(agentQuiet, times, 2, nowMs, elsewhere)
		gone.add("p.agent_take_back")
		// After a time in which the server was off the agent first gets a chance to call.
		gone.add("i.agent_state_at + p.agent_quiet_minutes * ? <= ?", time.Minute.Milliseconds(), nowMs)
		return s.eachSilent(ctx, gone, func(q *store.Q, p Project, is *Issue) error { return s.takeBack(ctx, q, systemActor, p, is, nil) })
	}
	if err := takeBack(2, false); err != nil {
		return err
	}
	return takeBack(takeBackLeftBehindMultiplier, true)
}

// lastAgentSign returns the newest sign of life of agentID in workspaceID: the
// later of its keys' last non-usage call and its issues' last agent_seen_at.
func lastAgentSign(ctx context.Context, q *store.Q, workspaceID, agentID string, now int64) (int64, error) {
	var lastCall, lastSeen *int64
	minID := store.IDAt(min(now, store.Now()) - keepCalls.Milliseconds())
	if err := q.Get(ctx, &lastCall, `SELECT MAX(c.created_at) FROM users u
		JOIN api_keys k ON k.user_id = COALESCE(u.program_of, u.id)
		JOIN api_key_calls c ON c.api_key_id = k.id
		WHERE u.id = ? AND c.id >= ? AND c.workspace_id = ? AND c.action <> '`+reportsUsage+`'`,
		agentID, minID, workspaceID); err != nil {
		return 0, err
	}
	if err := q.Get(ctx, &lastSeen, `SELECT MAX(i.agent_seen_at) FROM issues i
		JOIN projects pr ON pr.id = i.project_id
		WHERE pr.workspace_id = ? AND i.assignee_id = ?`, workspaceID, agentID); err != nil {
		return 0, err
	}
	var callAt, seenAt int64
	if lastCall != nil {
		callAt = *lastCall
	}
	if lastSeen != nil {
		seenAt = *lastSeen
	}
	return max(callAt, seenAt), nil
}

// notifyQuietAgent adds or updates the single inbox entry for each person
// responsible for is, keyed by project, agent and the agent's last sign of life.
func (s *Service) notifyQuietAgent(ctx context.Context, q *store.Q, p Project, is *Issue, nowMs int64) error {
	agentID := *is.AssigneeID
	audience, err := s.audience(ctx, q, p.WorkspaceID, p.ID)
	if err != nil {
		return err
	}
	receivers, err := responsibleFor(ctx, q, is.ID, audience)
	if err != nil || len(receivers) == 0 {
		return err
	}
	lastSign, err := lastAgentSign(ctx, q, p.WorkspaceID, agentID, nowMs)
	if err != nil {
		return err
	}
	counts, err := quietCountsFor(ctx, q, p.ID, agentID, audience)
	if err != nil {
		return err
	}
	people, err := recipients(ctx, q, p.WorkspaceID, receivers)
	if err != nil {
		return err
	}
	prefix := "agent.quiet:" + p.ID + ":" + agentID + ":"
	topic := prefix + strconv.FormatInt(lastSign, 10)
	forUpdate := ""
	if q.Dialect == store.Postgres {
		forUpdate = " FOR UPDATE OF n"
	}
	notified, added := map[string]bool{}, []string{}
	for _, person := range people {
		if !person.wants("assigned", p.ID) {
			continue
		}
		count := max(1, counts[person.ID])
		countText := strconv.Itoa(count)
		var existing struct {
			ID      string `db:"id"`
			EventID string `db:"event_id"`
			Topic   string `db:"topic"`
			ReadAt  *int64 `db:"read_at"`
			Count   string `db:"old_value"`
		}
		// Match by project and agent prefix and keep the stored high-water sign-of-life
		// time, so finishing, reassigning or taking back the newest issue during a
		// silence does not split the notice into a second entry.
		err := q.Get(ctx, &existing, `SELECT n.id, n.event_id, n.topic, n.read_at, COALESCE(e.old_value, '') AS old_value
			FROM notifications n JOIN events e ON e.id = n.event_id
			WHERE n.user_id = ? AND SUBSTR(n.topic, 1, ?) = ?
			ORDER BY n.id DESC LIMIT 1`+forUpdate, person.ID, len(prefix), prefix)
		if err == nil {
			if raw, ok := strings.CutPrefix(existing.Topic, prefix); ok {
				if prevSign, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && lastSign <= prevSign {
					if existing.Count == countText {
						continue
					}
					if err := q.Exec(ctx, `UPDATE events SET old_value = ? WHERE id = ?`, countText, existing.EventID); err != nil {
						return err
					}
					if existing.ReadAt == nil {
						if err := q.Exec(ctx, `UPDATE notifications SET id = ?, created_at = ? WHERE id = ?`, store.NewID(), store.Now(), existing.ID); err != nil {
							return err
						}
					}
					notified[person.ID] = true
					continue
				}
			}
		} else if !store.NotFound(err) {
			return err
		}
		e := projectEvent(p, "agent.quiet").changed("", &countText, &agentID)
		if e, err = insertEvent(ctx, q, systemActor, e); err != nil {
			return err
		}
		mail := !noMailEvent(e) && person.ByEmail && person.Address != nil && s.Cfg.SMTPURL != ""
		if mail {
			if err := s.planMail(ctx, q, person.ID, e.subject()); err != nil {
				return err
			}
		}
		if err := q.Insert(ctx, "notifications", "id, user_id, event_id, topic, mail_waits, created_at", store.NewID(), person.ID, e.ID, topic, mail, e.CreatedAt); err != nil {
			return err
		}
		notified[person.ID] = true
		added = append(added, person.ID)
	}
	if len(added) > 0 {
		if err := s.mailArrivedForUsers(ctx, q, added...); err != nil {
			return err
		}
	}
	if len(notified) > 0 {
		m := projectEvent(p, "notification").message()
		s.publish(q, m, notified)
	}
	return nil
}

// quietCountsFor counts currently quiet open issues of agentID in projectID for
// each responsible person, following responsibleFor.
func quietCountsFor(ctx context.Context, q *store.Q, projectID, agentID string, audience map[string]bool) (map[string]int, error) {
	var rows []struct {
		Reporter string `db:"reporter"`
	}
	if err := q.Select(ctx, &rows, `SELECT COALESCE(u.id, '') AS reporter
		FROM issues i
		LEFT JOIN users u ON u.id = i.reporter_id AND u.kind = 'human' AND u.disabled_at IS NULL
		WHERE i.project_id = ? AND i.assignee_id = ? AND i.agent_state = ?
		AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM statuses st WHERE st.id = i.status_id AND st.waits_for_person)`,
		projectID, agentID, agentQuiet); err != nil {
		return nil, err
	}
	counts := map[string]int{}
	var managers []string
	managersLoaded := false
	for _, r := range rows {
		if r.Reporter != "" && audience[r.Reporter] {
			counts[r.Reporter]++
			continue
		}
		if !managersLoaded {
			if err := q.Select(ctx, &managers, `SELECT wm.user_id FROM projects p
				JOIN workspace_members wm ON wm.workspace_id = p.workspace_id JOIN users u ON u.id = wm.user_id
				WHERE p.id = ? AND u.kind = 'human' AND u.disabled_at IS NULL AND `+levelSQL+` = ? ORDER BY wm.user_id`, projectID, int(canManage)); err != nil {
				return nil, err
			}
			managersLoaded = true
		}
		for _, id := range managers {
			counts[id]++
		}
	}
	return counts, nil
}

// eachSilent runs fn for every issue that matches f, each in its own transaction
// and only if it still matches there.
func (s *Service) eachSilent(ctx context.Context, f filter, fn func(q *store.Q, p Project, is *Issue) error) error {
	_, err := s.eachMatching(ctx, f, fn)
	return err
}

// eachMatching does that for any conditions on issues i and projects p, and counts them.
func (s *Service) eachMatching(ctx context.Context, f filter, fn func(q *store.Q, p Project, is *Issue) error) (n int, err error) {
	const from = `FROM issues i JOIN projects p ON p.id = i.project_id WHERE `
	var ids []string
	if err := s.DB.Q().Select(ctx, &ids, `SELECT i.id `+from+f.String()+` ORDER BY i.id`, f.args...); err != nil {
		return 0, err
	}
	for _, id := range ids {
		done := false
		err := s.DB.Tx(ctx, func(q *store.Q) error {
			p, err := projectWith(ctx, q, id)
			if err != nil {
				return ignoreGone(err)
			}
			if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
				return err
			}
			if err := q.Lock(ctx, "issues", id); err != nil {
				return err
			}
			var still bool
			if err := q.Get(ctx, &still, `SELECT EXISTS (SELECT 1 `+from+f.String()+` AND i.id = ? AND i.project_id = ?)`,
				append(slices.Clone(f.args), id, p.ID)...); err != nil || !still {
				return err
			}
			is, err := loadIssue(ctx, q, id)
			if err != nil {
				return err
			}
			done = true
			return fn(q, p, &is)
		})
		if err != nil {
			return n, fmt.Errorf("issue %s: %w", id, err)
		}
		if done {
			n++
		}
	}
	return n, nil
}

// ignoreGone is for work on something that may have been deleted meanwhile.
func ignoreGone(err error) error {
	if store.NotFound(err) {
		return nil
	}
	return err
}

// responsibleFor returns who hears that an agent is quiet or asks: the reporter, or
// without a person there everybody who manages the project.
func responsibleFor(ctx context.Context, q *store.Q, issueID string, audience map[string]bool) ([]string, error) {
	var reporter []string
	if err := q.Select(ctx, &reporter, `SELECT u.id FROM issues i JOIN users u ON u.id = i.reporter_id
		WHERE i.id = ? AND u.kind = 'human' AND u.disabled_at IS NULL`, issueID); err != nil {
		return nil, err
	}
	if len(reporter) > 0 && audience[reporter[0]] {
		return reporter, nil
	}
	var managers []string
	err := q.Select(ctx, &managers, `SELECT wm.user_id FROM issues i JOIN projects p ON p.id = i.project_id
		JOIN workspace_members wm ON wm.workspace_id = p.workspace_id JOIN users u ON u.id = wm.user_id
		WHERE i.id = ? AND u.kind = 'human' AND u.disabled_at IS NULL AND `+levelSQL+` = ? ORDER BY wm.user_id`, issueID, int(canManage))
	return managers, err
}

// assignedBy returns the name of whoever assigned is to the calling agent when
// that is neither the agent's owner nor itself.
func assignedBy(ctx context.Context, q *store.Q, a Actor, is Issue) (string, error) {
	if a.Kind != "agent" || is.AssigneeID == nil {
		return "", nil
	}
	if own, err := a.owns(ctx, q, is.AssigneeID); err != nil || !own {
		return "", err
	}
	var actorID *string
	err := q.Get(ctx, &actorID, `SELECT actor_id FROM events
		WHERE issue_id = ? AND new_value = ? AND (field = 'assignee_id' OR kind IN ('agent.assigned', 'agent.approval_needed'))
		ORDER BY id DESC LIMIT 1`, is.ID, *is.AssigneeID)
	if store.NotFound(err) || (err == nil && actorID == nil) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if self, err := a.owns(ctx, q, actorID); err != nil || self {
		return "", err
	}
	var ownerID *string
	err = q.Get(ctx, &ownerID, `SELECT owner_id FROM users WHERE id = ?`, firstNonEmpty(a.AgentID, a.UserID))
	if store.NotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if ownerID != nil && *ownerID == *actorID {
		return "", nil
	}
	return targetName(ctx, q, "user", *actorID)
}

package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	inputKindTalkAgentAnswer = "talk_answer"
	inputKindTalkNoAnswer    = "talk_no_answer"
	talkAnswerGroupKey       = "talk_answer"

	talkAnswerGatherWindow = 10 * time.Second
	talkAnswerMaxGather    = 30 * time.Second
	talkWaitMaxDuration    = 15 * time.Minute
	talkLateAnswerMaxAge   = 24 * time.Hour

	talkNoAnswerPaused     = "paused"
	talkNoAnswerNoRunner   = "no_runner"
	talkNoAnswerRunnerAway = "runner_away"
	talkNoAnswerJobEnded   = "job_ended"
	talkNoAnswerTimeout    = "timeout"
)

// TalkWaiter is an agent a project talk is still waiting to hear back from.
type TalkWaiter struct {
	ID        string  `db:"id" json:"id"`
	TalkID    string  `db:"talk_id" json:"-"`
	AgentID   string  `db:"agent_id" json:"agent_id"`
	AgentKind string  `db:"agent_kind" json:"-"`
	AgentName string  `db:"agent_name" json:"agent_name"`
	OwnerName *string `db:"owner_name" json:"-"`
	IssueID   string  `db:"issue_id" json:"issue_id"`
	IssueKey  string  `db:"issue_key" json:"issue_key"`
	Since     int64   `db:"since" json:"since"`
}

type talkInputMeta struct {
	IssueID   string `json:"issue_id,omitempty"`
	IssueKey  string `json:"issue_key,omitempty"`
	ReleaseID string `json:"release_id,omitempty"`
	WaiterID  string `json:"waiter_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Late      bool   `json:"late,omitempty"`
}

const talkWaiterSelect = `SELECT w.id, w.talk_id, w.asked_agent_id AS agent_id,
	u.kind AS agent_kind, u.name AS agent_name,
	CASE WHEN u.kind = 'agent' THEN ow.name END AS owner_name,
	w.issue_id, p.key || '-' || i.number AS issue_key, w.created_at AS since
	FROM talk_waiters w
	JOIN users u ON u.id = w.asked_agent_id
	LEFT JOIN users m ON m.id = u.program_of
	LEFT JOIN users ow ON u.kind = 'agent' AND ow.id = COALESCE(u.owner_id, m.owner_id)
	JOIN issues i ON i.id = w.issue_id
	JOIN projects p ON p.id = i.project_id `

func loadTalkWaiters(ctx context.Context, q *store.Q, talkID string) ([]TalkWaiter, error) {
	out := []TalkWaiter{}
	if talkID == "" {
		return out, nil
	}
	if err := q.Select(ctx, &out, talkWaiterSelect+`WHERE w.talk_id = ? AND w.state = 'waiting' ORDER BY w.created_at ASC, w.id ASC`, talkID); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].AgentName = PersonName(out[i].AgentKind, out[i].AgentName, out[i].OwnerName)
	}
	return out, nil
}

func loadTalkWaitersMap(ctx context.Context, q *store.Q, talkIDs []string) (map[string][]TalkWaiter, error) {
	out := make(map[string][]TalkWaiter, len(talkIDs))
	if len(talkIDs) == 0 {
		return out, nil
	}
	var f filter
	f.in("w.talk_id", talkIDs)
	f.add("w.state = 'waiting'")
	var rows []TalkWaiter
	if err := q.Select(ctx, &rows, talkWaiterSelect+`WHERE `+f.String()+` ORDER BY w.created_at ASC, w.id ASC`, f.args...); err != nil {
		return nil, err
	}
	for _, r := range rows {
		r.AgentName = PersonName(r.AgentKind, r.AgentName, r.OwnerName)
		out[r.TalkID] = append(out[r.TalkID], r)
	}
	return out, nil
}

func talkNoAnswerReasonText(reason string) string {
	switch reason {
	case talkNoAnswerPaused:
		return "agent is paused"
	case talkNoAnswerNoRunner:
		return "agent has no active runner"
	case talkNoAnswerRunnerAway:
		return "runner is away"
	case talkNoAnswerJobEnded:
		return "job ended without writing back"
	case talkNoAnswerTimeout:
		return "waiting time ran out"
	default:
		return "no answer"
	}
}

func formatTalkNoAnswerText(agentName, issueKey, reason string) string {
	name := singleLineFold(agentName, 80)
	if name == "" {
		name = "The asked agent"
	}
	issue := singleLineFold(issueKey, 40)
	if issue != "" {
		return fmt.Sprintf("No answer from %s on %s: %s.", name, issue, talkNoAnswerReasonText(reason))
	}
	return fmt.Sprintf("No answer from %s: %s.", name, talkNoAnswerReasonText(reason))
}

func runnerAwayForTalkWait(pausedAt, lastSeenAt *int64, targetRunning bool, nowMs int64) bool {
	if lastSeenAt == nil {
		return true
	}
	if !targetRunning && pausedAt != nil {
		return true
	}
	window := runnerOnlineWindow
	if targetRunning {
		window = runnerMissingAfter
	}
	return nowMs-*lastSeenAt > window.Milliseconds()
}

func (s *Service) publishTalkChanged(ctx context.Context, q *store.Q, projectID, talkID string) error {
	if projectID == "" || talkID == "" {
		return nil
	}
	var wsID string
	if err := q.Get(ctx, &wsID, `SELECT workspace_id FROM projects WHERE id = ?`, projectID); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	audience, err := s.talkAudience(ctx, q, wsID, projectID, talkID)
	if err != nil {
		return err
	}
	s.publish(q, live.Message{Kind: "talk.changed", WorkspaceID: wsID, ProjectID: projectID, TalkID: talkID}, audience)
	return nil
}

func (s *Service) recordTalkWaiter(ctx context.Context, q *store.Q, talkID, projectID, issueID, askerAgentID, askedAgentID, commentID string, targetJobID, questionInputID *string, noAnswerReason string, now int64) (waiterID string, closedNoAnswer bool, err error) {
	deadline := now + talkWaitMaxDuration.Milliseconds()
	var existingID string
	err = q.Get(ctx, &existingID, `SELECT id FROM talk_waiters WHERE talk_id = ? AND issue_id = ? AND asked_agent_id = ? AND state = 'waiting'`,
		talkID, issueID, askedAgentID)
	if err != nil && !store.NotFound(err) {
		return "", false, err
	}
	if store.NotFound(err) {
		waiterID = store.NewID()
		state := "waiting"
		var closedAt *int64
		if noAnswerReason != "" {
			state = "no_answer"
			closedAt = &now
			closedNoAnswer = true
		}
		if err := q.Insert(ctx, "talk_waiters",
			"id, talk_id, project_id, issue_id, asker_agent_id, asked_agent_id, target_job_id, question_input_id, comment_id, state, reason, created_at, closed_at, deadline_at",
			waiterID, talkID, projectID, issueID, askerAgentID, askedAgentID, targetJobID, questionInputID, optional(commentID), state, noAnswerReason, now, closedAt, deadline); err != nil {
			return "", false, err
		}
	} else {
		waiterID = existingID
		if noAnswerReason != "" {
			if err := q.Exec(ctx, `UPDATE talk_waiters SET target_job_id = ?, question_input_id = ?, comment_id = ?, state = 'no_answer', reason = ?, closed_at = ?, notice_sent_at = NULL WHERE id = ?`,
				targetJobID, questionInputID, optional(commentID), noAnswerReason, now, waiterID); err != nil {
				return "", false, err
			}
			closedNoAnswer = true
		} else {
			if err := q.Exec(ctx, `UPDATE talk_waiters SET target_job_id = ?, question_input_id = ?, comment_id = ?, deadline_at = ? WHERE id = ?`,
				targetJobID, questionInputID, optional(commentID), deadline, waiterID); err != nil {
				return "", false, err
			}
		}
	}
	if err := s.publishTalkChanged(ctx, q, projectID, talkID); err != nil {
		return "", false, err
	}
	return waiterID, closedNoAnswer, nil
}

// matchTalkWaiterForReply checks whether a message from askedAgentID to askerAgentID
// on issueID answers a question previously asked from a project talk (including
// follow-up messages from the same target job, or a recent late reply after no_answer).
// It matches only when askedAgentID is not writing from its own talk and askerAgentID's
// latest message to askedAgentID on issueID came from that talk.
func matchTalkWaiterForReply(ctx context.Context, q *store.Q, issueID, askedAgentID, askerAgentID, senderJobID, senderTalkID string, now int64) (talkID, waiterID string, late, matched bool, err error) {
	if senderTalkID != "" {
		return "", "", false, false, nil
	}
	var latestMsg struct {
		ID     string  `db:"id"`
		TalkID *string `db:"talk_id"`
	}
	err = q.Get(ctx, &latestMsg, `SELECT c.id, j.talk_id
		FROM comments c
		LEFT JOIN agent_jobs j ON j.id = c.job_id
		WHERE c.issue_id = ? AND c.agent_message = TRUE AND c.author_id = ? AND c.to_agent_id = ?
		ORDER BY c.created_at DESC, c.id DESC LIMIT 1`,
		issueID, askerAgentID, askedAgentID)
	if store.NotFound(err) {
		return "", "", false, false, nil
	}
	if err != nil {
		return "", "", false, false, err
	}
	if latestMsg.TalkID == nil || *latestMsg.TalkID == "" {
		return "", "", false, false, nil
	}

	var row struct {
		ID          string  `db:"id"`
		TalkID      string  `db:"talk_id"`
		TargetJobID *string `db:"target_job_id"`
		State       string  `db:"state"`
		Reason      string  `db:"reason"`
		CreatedAt   int64   `db:"created_at"`
		ClosedAt    *int64  `db:"closed_at"`
	}
	err = q.Get(ctx, &row, `SELECT id, talk_id, target_job_id, state, reason, created_at, closed_at
		FROM talk_waiters
		WHERE talk_id = ? AND issue_id = ? AND asked_agent_id = ? AND asker_agent_id = ? AND comment_id = ?
		ORDER BY created_at DESC, id DESC LIMIT 1`,
		*latestMsg.TalkID, issueID, askedAgentID, askerAgentID, latestMsg.ID)
	if store.NotFound(err) {
		return "", "", false, false, nil
	}
	if err != nil {
		return "", "", false, false, err
	}

	sameTargetJob := senderJobID != "" && row.TargetJobID != nil && *row.TargetJobID == senderJobID
	switch row.State {
	case "waiting":
		n, err := q.ExecN(ctx, `UPDATE talk_waiters SET state = 'answered', closed_at = ? WHERE id = ? AND state = 'waiting'`, now, row.ID)
		if err != nil {
			return "", "", false, false, err
		}
		if n == 0 {
			if !sameTargetJob {
				return "", "", false, false, nil
			}
			var cur struct {
				State  string `db:"state"`
				Reason string `db:"reason"`
			}
			if err := q.Get(ctx, &cur, `SELECT state, reason FROM talk_waiters WHERE id = ?`, row.ID); err != nil {
				return "", "", false, false, err
			}
			if cur.State == "no_answer" {
				if _, err := q.ExecN(ctx, `UPDATE talk_waiters SET state = 'answered', closed_at = ? WHERE id = ? AND state = 'no_answer'`, now, row.ID); err != nil {
					return "", "", false, false, err
				}
				return row.TalkID, row.ID, true, true, nil
			}
			return row.TalkID, row.ID, cur.Reason != "", true, nil
		}
		return row.TalkID, row.ID, false, true, nil
	case "answered":
		if !sameTargetJob {
			return "", "", false, false, nil
		}
		return row.TalkID, row.ID, row.Reason != "", true, nil
	case "no_answer":
		closedAt := row.CreatedAt
		if row.ClosedAt != nil {
			closedAt = *row.ClosedAt
		}
		if !sameTargetJob && now-closedAt > talkLateAnswerMaxAge.Milliseconds() {
			return "", "", false, false, nil
		}
		n, err := q.ExecN(ctx, `UPDATE talk_waiters SET state = 'answered', closed_at = ? WHERE id = ? AND state = 'no_answer'`, now, row.ID)
		if err != nil {
			return "", "", false, false, err
		}
		if n == 0 {
			if !sameTargetJob {
				return "", "", false, false, nil
			}
			return row.TalkID, row.ID, true, true, nil
		}
		return row.TalkID, row.ID, true, true, nil
	default:
		return "", "", false, false, nil
	}
}

func talkHasPendingWaitersOrNotices(ctx context.Context, q *store.Q, talkID string) (bool, error) {
	var pending bool
	err := q.Get(ctx, &pending, `SELECT EXISTS (SELECT 1 FROM talk_waiters
		WHERE talk_id = ? AND (state = 'waiting' OR (state = 'no_answer' AND notice_sent_at IS NULL)))`, talkID)
	return pending, err
}

// deliverTalkInput appends a talk_answer or talk_no_answer input to the asking talk,
// gathering close arrivals into one turn and marking/confining the target turn when
// the input comes from a job that saw outside text or was confined.
// Caller must not hold runners or issues FOR NO KEY UPDATE locks (uses workspaces -> project_talks -> runners -> agent_jobs).
func (s *Service) deliverTalkInput(ctx context.Context, q *store.Q, talkID, projectID, authorAgentID, kind, body string, outside, outsideJob bool, meta talkInputMeta, now int64, batchMode bool) (jobID string, queued bool, note string, err error) {
	var p Project
	if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, projectID); store.NotFound(err) {
		return "", false, "Comment saved; project no longer exists", nil
	} else if err != nil {
		return "", false, "", err
	}
	if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
		return "", false, "", err
	}
	if err := q.Lock(ctx, "project_talks", talkID); err != nil {
		return "", false, "", err
	}
	var talk struct {
		ID      string `db:"id"`
		AgentID string `db:"agent_id"`
	}
	if err := q.Get(ctx, &talk, `SELECT id, agent_id FROM project_talks WHERE id = ?`, talkID); store.NotFound(err) {
		return "", false, "Comment saved; asking chat no longer exists", nil
	} else if err != nil {
		return "", false, "", err
	}

	var open []AgentJob
	if err := q.Select(ctx, &open, jobSelect+`WHERE j.talk_id = ? AND j.agent_id = ? AND j.state IN ('queued', 'running', 'waiting') LIMIT 1`, talkID, talk.AgentID); err != nil {
		return "", false, "", err
	}

	metaJSON := toJSON(meta)
	var target AgentJob
	var hasTarget bool
	var cannotStartNote string

	if len(open) > 0 {
		target = open[0]
		if target.RunnerID != nil {
			if err := q.Share(ctx, "runners", *target.RunnerID); err != nil {
				return "", false, "", err
			}
		}
		if err := q.Lock(ctx, "agent_jobs", target.ID); err != nil {
			return "", false, "", err
		}
		if target, err = loadJob(ctx, q, target.ID); err != nil {
			return "", false, "", err
		}
		if oneOf(target.State, jobQueued, jobRunning, jobWaiting) {
			hasTarget = true
		}
	}

	if !hasTarget {
		setup, err := loadSetup(ctx, q, talk.AgentID)
		owner, ownerErr := agentOwner(ctx, q, talk.AgentID)
		switch {
		case store.NotFound(err) || ownerErr != nil || owner == "":
			cannotStartNote = "chat agent has no active runner setup"
		case err != nil:
			return "", false, "", err
		default:
			if cErr := s.checkCanStartTalk(ctx, q, setup, owner, p); cErr != nil {
				cannotStartNote = strings.ToLower(cErr.Error())
			} else {
				newID := store.NewID()
				if err := q.Insert(ctx, "agent_jobs",
					"id, agent_id, issue_id, talk_id, project_id, runner_id, program, reason, state, attempt, detail, brain_outside, outside_issue, created_at",
					newID, talk.AgentID, nil, talkID, projectID, setup.RunnerID, setup.Program, kind, jobQueued, 0, "", outside, outsideJob, now); err != nil {
					if store.Conflict(err) {
						if err2 := q.Select(ctx, &open, jobSelect+`WHERE j.talk_id = ? AND j.agent_id = ? AND j.state IN ('queued', 'running', 'waiting') LIMIT 1`, talkID, talk.AgentID); err2 != nil {
							return "", false, "", err2
						}
						if len(open) > 0 {
							target = open[0]
							if target.RunnerID != nil {
								if err := q.Share(ctx, "runners", *target.RunnerID); err != nil {
									return "", false, "", err
								}
							}
							if err := q.Lock(ctx, "agent_jobs", target.ID); err != nil {
								return "", false, "", err
							}
							if target, err = loadJob(ctx, q, target.ID); err != nil {
								return "", false, "", err
							}
							hasTarget = oneOf(target.State, jobQueued, jobRunning, jobWaiting)
						}
						if !hasTarget {
							cannotStartNote = "another talk job opened simultaneously"
						}
					} else {
						return "", false, "", err
					}
				} else {
					if err := q.Exec(ctx, `UPDATE agent_job_inputs SET job_id = ? WHERE job_id IN (SELECT id FROM agent_jobs WHERE talk_id = ? AND id <> ?) AND delivered_at IS NULL`,
						newID, talkID, newID); err != nil {
						return "", false, "", err
					}
					if target, err = loadJob(ctx, q, newID); err != nil {
						return "", false, "", err
					}
					hasTarget = true
				}
			}
		}
	}

	if !hasTarget {
		// Keep the message visible in TalkMessages and undelivered for the next talk turn.
		var latestID string
		if err := q.Get(ctx, &latestID, `SELECT id FROM agent_jobs WHERE talk_id = ? ORDER BY id DESC LIMIT 1`, talkID); err != nil && !store.NotFound(err) {
			return "", false, "", err
		}
		if latestID != "" {
			if err := q.Insert(ctx, "agent_job_inputs",
				"id, job_id, kind, body, author_id, outside, outside_job, group_key, meta, created_at",
				store.NewID(), latestID, kind, body, optional(authorAgentID), outside, outsideJob, talkAnswerGroupKey, metaJSON, now); err != nil {
				return "", false, "", err
			}
		}
		if err := q.Exec(ctx, `UPDATE project_talks SET updated_at = ? WHERE id = ?`, now, talkID); err != nil {
			return "", false, "", err
		}
		if err := s.publishTalkChanged(ctx, q, projectID, talkID); err != nil {
			return "", false, "", err
		}
		return "", false, "Comment saved; reply recorded for the asking chat (" + cannotStartNote + ")", nil
	}

	pendingWaiters, err := talkHasPendingWaitersOrNotices(ctx, q, talkID)
	if err != nil {
		return "", false, "", err
	}
	talkRunning := target.State == jobRunning || (target.State == jobQueued && target.HandedAt != nil)
	var availableAt *int64
	if !batchMode && !pendingWaiters && !talkRunning {
		if target.State == jobQueued && target.HandedAt == nil {
			if err := q.Exec(ctx, `UPDATE agent_job_inputs SET available_at = NULL WHERE job_id = ? AND group_key = ? AND delivered_at IS NULL`,
				target.ID, talkAnswerGroupKey); err != nil {
				return "", false, "", err
			}
			if target.NotBefore != nil {
				if err := q.Exec(ctx, `UPDATE agent_jobs SET not_before = NULL WHERE id = ?`, target.ID); err != nil {
					return "", false, "", err
				}
			}
		}
	} else {
		var firstAt *int64
		if err := q.Get(ctx, &firstAt, `SELECT MIN(created_at) FROM agent_job_inputs WHERE job_id = ? AND group_key = ? AND delivered_at IS NULL`,
			target.ID, talkAnswerGroupKey); err != nil {
			return "", false, "", err
		}
		base := now
		if firstAt != nil && *firstAt < base {
			base = *firstAt
		}
		at := min(now+talkAnswerGatherWindow.Milliseconds(), base+talkAnswerMaxGather.Milliseconds())
		availableAt = &at
		if err := q.Exec(ctx, `UPDATE agent_job_inputs SET available_at = ? WHERE job_id = ? AND group_key = ? AND delivered_at IS NULL`,
			at, target.ID, talkAnswerGroupKey); err != nil {
			return "", false, "", err
		}
		if target.State == jobQueued && target.HandedAt == nil {
			var hasHumanMsg bool
			if err := q.Get(ctx, &hasHumanMsg, `SELECT EXISTS (SELECT 1 FROM agent_job_inputs WHERE job_id = ? AND kind = 'message' AND delivered_at IS NULL)`, target.ID); err != nil {
				return "", false, "", err
			}
			if !hasHumanMsg {
				if err := q.Exec(ctx, `UPDATE agent_jobs SET not_before = ? WHERE id = ?`, at, target.ID); err != nil {
					return "", false, "", err
				}
			}
		}
	}

	if err := q.Insert(ctx, "agent_job_inputs",
		"id, job_id, kind, body, author_id, outside, outside_job, group_key, available_at, meta, created_at",
		store.NewID(), target.ID, kind, body, optional(authorAgentID), outside, outsideJob, talkAnswerGroupKey, availableAt, metaJSON, now); err != nil {
		return "", false, "", err
	}
	if outside || outsideJob {
		// A turn that already runs in the home of the project is not confined now: it does not get
		// the text of a confined job, and the next turn does.
		confine := outsideJob
		if confine && talkRunning {
			held, err := runnerHasOwnHomes(ctx, q, target.RunnerID)
			if err != nil {
				return "", false, "", err
			}
			confine = !held
		}
		if err := q.Exec(ctx, `UPDATE agent_jobs SET brain_outside = (brain_outside OR ?), outside_issue = (outside_issue OR ?) WHERE id = ?`,
			outside, confine, target.ID); err != nil {
			return "", false, "", err
		}
	}
	if err := q.Exec(ctx, `UPDATE project_talks SET updated_at = ? WHERE id = ?`, now, talkID); err != nil {
		return "", false, "", err
	}
	if err := s.publishJobTarget(ctx, q, target.ID, nil, &talkID, projectID, "job.changed", nil); err != nil {
		return "", false, "", err
	}
	if err := s.publishTalkChanged(ctx, q, projectID, talkID); err != nil {
		return "", false, "", err
	}
	if target.State != jobWaiting && !isWaitDetailText(target.Detail) {
		s.wakeRunners(q, deref(target.RunnerID))
	}
	return target.ID, true, "Comment saved; reply delivered to the asking chat", nil
}

func moveTalkWaiters(ctx context.Context, q *store.Q, fromJobID, toJobID string) error {
	if fromJobID == "" || toJobID == "" || fromJobID == toJobID {
		return nil
	}
	return q.Exec(ctx, `UPDATE talk_waiters SET target_job_id = ?
		WHERE target_job_id = ? AND state = 'waiting' AND question_input_id IS NOT NULL
			AND EXISTS (SELECT 1 FROM agent_job_inputs inp WHERE inp.id = talk_waiters.question_input_id AND inp.job_id = ?)`,
		toJobID, fromJobID, toJobID)
}

func (s *Service) closeTalkWaitersForEndedJob(ctx context.Context, q *store.Q, jobID string, now int64) ([]string, error) {
	if jobID == "" {
		return nil, nil
	}
	var rows []struct {
		ID         string `db:"id"`
		TalkID     string `db:"talk_id"`
		ProjectID  string `db:"project_id"`
		PausedAt   *int64 `db:"agent_paused_at"`
		DisabledAt *int64 `db:"agent_disabled_at"`
		OwnerDisAt *int64 `db:"owner_disabled_at"`
	}
	if err := q.Select(ctx, &rows, `SELECT w.id, w.talk_id, w.project_id,
		u.agent_paused_at, u.disabled_at AS agent_disabled_at, o.disabled_at AS owner_disabled_at
		FROM talk_waiters w
		JOIN users u ON u.id = w.asked_agent_id
		LEFT JOIN users o ON o.id = u.owner_id
		WHERE w.target_job_id = ? AND w.state = 'waiting'
		ORDER BY w.id`, jobID); err != nil || len(rows) == 0 {
		return nil, err
	}
	var closed []string
	seenTalks := map[string]string{}
	for _, r := range rows {
		reason := talkNoAnswerJobEnded
		if r.PausedAt != nil || r.DisabledAt != nil || r.OwnerDisAt != nil {
			reason = talkNoAnswerPaused
		}
		n, err := q.ExecN(ctx, `UPDATE talk_waiters SET state = 'no_answer', reason = ?, closed_at = ?, notice_sent_at = NULL WHERE id = ? AND state = 'waiting'`,
			reason, now, r.ID)
		if err != nil {
			return closed, err
		}
		if n > 0 {
			closed = append(closed, r.ID)
			seenTalks[r.TalkID] = r.ProjectID
		}
	}
	for talkID, projectID := range seenTalks {
		if err := s.publishTalkChanged(ctx, q, projectID, talkID); err != nil {
			return closed, err
		}
	}
	return closed, nil
}

func (s *Service) deliverTalkNoAnswers(ctx context.Context, waiterIDs []string, now int64) error {
	if len(waiterIDs) == 0 {
		return nil
	}
	type pendingRow struct {
		ID           string  `db:"id"`
		TalkID       string  `db:"talk_id"`
		ProjectID    string  `db:"project_id"`
		IssueID      string  `db:"issue_id"`
		IssueKey     string  `db:"issue_key"`
		AskedAgentID string  `db:"asked_agent_id"`
		AgentKind    string  `db:"agent_kind"`
		AgentName    string  `db:"agent_name"`
		OwnerName    *string `db:"owner_name"`
		Reason       string  `db:"reason"`
	}
	var f filter
	f.in("w.id", waiterIDs)
	f.add("w.state = 'no_answer' AND w.notice_sent_at IS NULL")
	var rows []pendingRow
	if err := s.DB.Q().Select(ctx, &rows, `SELECT w.id, w.talk_id, w.project_id, w.issue_id,
		p.key || '-' || i.number AS issue_key, w.asked_agent_id,
		u.kind AS agent_kind, u.name AS agent_name,
		CASE WHEN u.kind = 'agent' THEN ow.name END AS owner_name, w.reason
		FROM talk_waiters w
		JOIN issues i ON i.id = w.issue_id
		JOIN projects p ON p.id = i.project_id
		JOIN users u ON u.id = w.asked_agent_id
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users ow ON u.kind = 'agent' AND ow.id = COALESCE(u.owner_id, m.owner_id)
		WHERE `+f.String()+` ORDER BY w.talk_id, w.created_at, w.id`, f.args...); err != nil || len(rows) == 0 {
		return err
	}
	byTalk := map[string][]pendingRow{}
	var talkOrder []string
	for _, r := range rows {
		if _, ok := byTalk[r.TalkID]; !ok {
			talkOrder = append(talkOrder, r.TalkID)
		}
		byTalk[r.TalkID] = append(byTalk[r.TalkID], r)
	}
	slices.Sort(talkOrder)
	for _, talkID := range talkOrder {
		list := byTalk[talkID]
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			for i, r := range list {
				n, err := q.ExecN(ctx, `UPDATE talk_waiters SET notice_sent_at = ? WHERE id = ? AND state = 'no_answer' AND notice_sent_at IS NULL`, now, r.ID)
				if err != nil {
					return err
				}
				if n == 0 {
					continue
				}
				name := PersonName(r.AgentKind, r.AgentName, r.OwnerName)
				body := formatTalkNoAnswerText(name, r.IssueKey, r.Reason)
				meta := talkInputMeta{IssueID: r.IssueID, IssueKey: r.IssueKey, WaiterID: r.ID, Reason: r.Reason}
				batchMode := i < len(list)-1
				if _, _, _, err := s.deliverTalkInput(ctx, q, r.TalkID, r.ProjectID, r.AskedAgentID, inputKindTalkNoAnswer, body, false, false, meta, now, batchMode); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) deliverPendingTalkNotices(ctx context.Context, now time.Time) error {
	var ids []string
	if err := s.DB.Q().Select(ctx, &ids, `SELECT id FROM talk_waiters WHERE state = 'no_answer' AND notice_sent_at IS NULL ORDER BY created_at, id LIMIT 200`); err != nil || len(ids) == 0 {
		return err
	}
	return s.deliverTalkNoAnswers(ctx, ids, now.UnixMilli())
}

// SweepTalkWaiters closes open talk waiters whose asked agent is paused, has no
// active runner, whose runner is away, whose target job ended without writing back,
// or whose fixed wait deadline passed, then delivers one notice per waiter to its chat.
func (s *Service) SweepTalkWaiters(ctx context.Context, now time.Time) error {
	nowMs := now.UnixMilli()
	var rows []struct {
		ID           string  `db:"id"`
		TalkID       string  `db:"talk_id"`
		ProjectID    string  `db:"project_id"`
		AskedAgentID string  `db:"asked_agent_id"`
		DeadlineAt   int64   `db:"deadline_at"`
		TargetState  *string `db:"target_state"`
		PausedAt     *int64  `db:"agent_paused_at"`
		DisabledAt   *int64  `db:"agent_disabled_at"`
		OwnerID      *string `db:"owner_id"`
		OwnerDisAt   *int64  `db:"owner_disabled_at"`
		SetupEnabled *bool   `db:"setup_enabled"`
		RunnerID     *string `db:"runner_id"`
		RunnerOwner  *string `db:"runner_owner"`
		RunnerPaused *int64  `db:"runner_paused_at"`
		RunnerSeenAt *int64  `db:"runner_last_seen_at"`
		AgentsRun    bool    `db:"agents_run"`
		ProjArchived *int64  `db:"proj_archived_at"`
		IssueRes     *int64  `db:"issue_resolved_at"`
		IssueArch    *int64  `db:"issue_archived_at"`
		IssueDel     *int64  `db:"issue_deleted_at"`
	}
	if err := s.DB.Q().Select(ctx, &rows, `SELECT w.id, w.talk_id, w.project_id, w.asked_agent_id, w.deadline_at,
		j.state AS target_state,
		u.agent_paused_at, u.disabled_at AS agent_disabled_at, u.owner_id,
		o.disabled_at AS owner_disabled_at,
		st.enabled AS setup_enabled, st.runner_id,
		r.user_id AS runner_owner, r.paused_at AS runner_paused_at, r.last_seen_at AS runner_last_seen_at,
		p.agents_run, p.archived_at AS proj_archived_at,
		i.resolved_at AS issue_resolved_at, i.archived_at AS issue_archived_at, i.deleted_at AS issue_deleted_at
		FROM talk_waiters w
		JOIN projects p ON p.id = w.project_id
		JOIN issues i ON i.id = w.issue_id
		JOIN users u ON u.id = w.asked_agent_id
		LEFT JOIN users o ON o.id = u.owner_id
		LEFT JOIN agent_setups st ON st.agent_id = w.asked_agent_id
		LEFT JOIN runners r ON r.id = st.runner_id
		LEFT JOIN agent_jobs j ON j.id = w.target_job_id
		WHERE w.state = 'waiting'
		ORDER BY w.created_at, w.id`); err != nil {
		return err
	}
	for _, r := range rows {
		var reason string
		targetEnded := r.TargetState != nil && oneOf(*r.TargetState, jobDone, jobFailed, jobStopped, jobCanceled)
		targetRunning := r.TargetState != nil && *r.TargetState == jobRunning
		switch {
		case r.PausedAt != nil || r.DisabledAt != nil || r.OwnerDisAt != nil:
			reason = talkNoAnswerPaused
		case !r.AgentsRun || r.ProjArchived != nil || r.SetupEnabled == nil || !*r.SetupEnabled || r.RunnerID == nil || r.RunnerOwner == nil || r.OwnerID == nil || *r.RunnerOwner != *r.OwnerID:
			reason = talkNoAnswerNoRunner
		case targetEnded:
			reason = talkNoAnswerJobEnded
		case (r.IssueRes != nil || r.IssueArch != nil || r.IssueDel != nil) && !targetRunning:
			reason = talkNoAnswerJobEnded
		case runnerAwayForTalkWait(r.RunnerPaused, r.RunnerSeenAt, targetRunning, nowMs):
			reason = talkNoAnswerRunnerAway
		case r.DeadlineAt <= nowMs:
			reason = talkNoAnswerTimeout
		default:
			lvl, err := agentProjectLevel(ctx, s.DB.Q(), r.AskedAgentID, r.ProjectID)
			if err != nil {
				return err
			}
			if lvl < canWrite {
				reason = talkNoAnswerNoRunner
			}
		}
		if reason == "" {
			continue
		}
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			n, err := q.ExecN(ctx, `UPDATE talk_waiters SET state = 'no_answer', reason = ?, closed_at = ?, notice_sent_at = NULL WHERE id = ? AND state = 'waiting'`,
				reason, nowMs, r.ID)
			if err != nil || n == 0 {
				return err
			}
			return s.publishTalkChanged(ctx, q, r.ProjectID, r.TalkID)
		}); err != nil {
			return err
		}
	}
	return s.deliverPendingTalkNotices(ctx, now)
}

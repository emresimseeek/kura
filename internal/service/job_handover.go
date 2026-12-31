package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	jobCanceledReassignedDetail = "Given to somebody else"
	inputKindMessageUndelivered = "message_undelivered"
)

var errRetryUndelivered = errors.New("retry undelivered agent message notice")

type undeliveredAgentMsg struct {
	InputID     string
	IssueID     string
	OldAgentID  string
	NewAgentID  string
	SenderID    string
	FromIssueID string
	FromIssue   string
	Reason      string
}

// movableHandoverInputKinds lists unread agent_job_inputs kinds transferred to the
// next assignee's job on handover. Messages from people and agents always go along,
// and PR comments are deduplicated in agent_pr_events and not stored in comments.
// Session-bound notices (ci, conflict, default_moved, review_changes, comment,
// mentioned, answered, assigned, child_*, overlap, issue_*, message_limit) stay on
// the canceled job; comments, review findings, and current CI/sub-issue state are
// read fresh by the new agent.
var movableHandoverInputKinds = []string{"message", "agent_message", jobReasonPRComment}

// lostIssueByHandover reports whether agentID (or an alias) was reassigned away
// from issueID at or after jobID was created.
func lostIssueByHandover(ctx context.Context, q *store.Q, issueID, agentID, jobID string) (bool, error) {
	var olds []string
	if err := q.Select(ctx, &olds, `SELECT old_value FROM events
		WHERE issue_id = ? AND kind = 'issue.updated' AND field = 'assignee_id'
			AND old_value IS NOT NULL AND old_value <> '' AND id > ?`, issueID, jobID); err != nil {
		return false, err
	}
	for _, old := range olds {
		same, err := sameAgent(ctx, q, old, agentID)
		if err != nil {
			return false, err
		}
		if same {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) waitingTalkWaitersOfJobs(ctx context.Context, q *store.Q, jobIDs []string) ([]string, error) {
	if len(jobIDs) == 0 {
		return nil, nil
	}
	var f filter
	f.in("target_job_id", jobIDs)
	f.add("state = 'waiting'")
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT id FROM talk_waiters WHERE `+f.String()+` ORDER BY id`, f.args...); err != nil {
		return nil, err
	}
	return ids, nil
}

func (s *Service) deliverClosedTalkWaitersAfterCommit(ctx context.Context, q *store.Q, waiterIDs []string) {
	if len(waiterIDs) == 0 {
		return
	}
	now := s.clock().UnixMilli()
	ids := slices.Clone(waiterIDs)
	q.AfterCommit(func() {
		if dErr := s.deliverTalkNoAnswers(ctx, ids, now); dErr != nil {
			s.Log.Warn("failed to deliver talk no-answer notice", "err", dErr)
		}
	})
}

func (s *Service) lockJobRunners(ctx context.Context, q *store.Q, jobs []AgentJob) error {
	var runnerIDs []string
	for _, j := range jobs {
		if j.RunnerID != nil && *j.RunnerID != "" {
			runnerIDs = append(runnerIDs, *j.RunnerID)
		}
	}
	if len(runnerIDs) == 0 {
		return nil
	}
	slices.Sort(runnerIDs)
	runnerIDs = slices.Compact(runnerIDs)
	for _, rid := range runnerIDs {
		if err := q.Share(ctx, "runners", rid); err != nil {
			return err
		}
	}
	return nil
}

// cancelReassignedJobs ends waiting and queued, unhanded non-review/non-merge jobs on is that
// belonged to prevAssignee (the agent that actually lost the issue in this handover)
// and no longer match is.AssigneeID. Closed talk waiters are notified after commit.
func (s *Service) cancelReassignedJobs(ctx context.Context, q *store.Q, a Actor, is *Issue, prevAssignee *string) ([]string, error) {
	if prevAssignee == nil || *prevAssignee == "" {
		return nil, nil
	}
	var jobs []AgentJob
	if err := q.Select(ctx, &jobs, jobSelect+`WHERE j.issue_id = ? AND j.talk_id IS NULL AND j.reason NOT IN (?, ?) AND ((j.state = 'queued' AND j.handed_at IS NULL) OR j.state = 'waiting') ORDER BY j.id`, is.ID, jobReasonReview, jobReasonMerge); err != nil {
		return nil, err
	}
	var toCancel []AgentJob
	for _, j := range jobs {
		if j.AgentID == nil {
			continue
		}
		if is.AssigneeID != nil {
			same, err := sameAgent(ctx, q, *is.AssigneeID, *j.AgentID)
			if err != nil {
				return nil, err
			}
			if same {
				continue
			}
		}
		belongs, err := sameAgent(ctx, q, *prevAssignee, *j.AgentID)
		if err != nil {
			return nil, err
		}
		if belongs {
			toCancel = append(toCancel, j)
		}
	}
	if len(toCancel) == 0 {
		return nil, nil
	}
	if err := s.lockJobRunners(ctx, q, toCancel); err != nil {
		return nil, err
	}
	var canceledIDs []string
	var waiterIDs []string
	for _, cand := range toCancel {
		if err := q.Lock(ctx, "agent_jobs", cand.ID); err != nil {
			return nil, err
		}
		j, err := loadJob(ctx, q, cand.ID)
		if store.NotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if j.TalkID != nil || oneOf(j.Reason, jobReasonReview, jobReasonMerge) || !((j.State == jobQueued && j.HandedAt == nil) || j.State == jobWaiting) {
			continue
		}
		wids, err := s.waitingTalkWaitersOfJobs(ctx, q, []string{j.ID})
		if err != nil {
			return nil, err
		}
		waiterIDs = append(waiterIDs, wids...)
		if err := s.endJobRow(ctx, q, a, j, jobCanceled, jobCanceledReassignedDetail, true); err != nil {
			return nil, err
		}
		canceledIDs = append(canceledIDs, j.ID)
	}
	s.deliverClosedTalkWaitersAfterCommit(ctx, q, waiterIDs)
	return canceledIDs, nil
}

// stopReassignedIssueJobs stops open jobs of an issue for setAgentState. When the
// issue is not resolved, review/merge jobs and talks stay alive; talk waiters on stopped
// jobs receive no-answer notices after commit.
func (s *Service) stopReassignedIssueJobs(ctx context.Context, q *store.Q, a Actor, is *Issue, jobState, detail string) error {
	if is.ResolvedAt != nil {
		return s.stopJobsOfIssue(ctx, q, a, is.ID, "", jobState, detail)
	}
	skip := func(j AgentJob) bool {
		return jobState != jobStopped && isOwnActiveJob(a, j)
	}
	var jobs []AgentJob
	if err := q.Select(ctx, &jobs, jobSelect+`WHERE j.state IN ('queued', 'running', 'waiting') AND j.issue_id = ? AND j.talk_id IS NULL AND j.reason NOT IN (?, ?) ORDER BY j.id`, is.ID, jobReasonReview, jobReasonMerge); err != nil {
		return err
	}
	var stopIDs []string
	for _, j := range jobs {
		if j.State == jobWaiting && jobState == jobWaiting {
			continue
		}
		if skip(j) {
			continue
		}
		stopIDs = append(stopIDs, j.ID)
	}
	if len(stopIDs) == 0 {
		return nil
	}
	waiterIDs, err := s.waitingTalkWaitersOfJobs(ctx, q, stopIDs)
	if err != nil {
		return err
	}
	if err := s.stopJobsWhereSkip(ctx, q, a, jobState, detail, skip, `j.issue_id = ? AND j.talk_id IS NULL AND j.reason NOT IN (?, ?)`, is.ID, jobReasonReview, jobReasonMerge); err != nil {
		return err
	}
	s.deliverClosedTalkWaitersAfterCommit(ctx, q, waiterIDs)
	return nil
}

// handoverAndAssign cancels waiting jobs of prevAssignee, runs assignAgent, moves unread
// messages to the new agent's open non-review/non-merge job, posts unread messages from
// people and pull-request comments onto the issue when handing over to a person or nobody,
// and notifies the sender when an unread agent_message cannot be delivered to any job.
func (s *Service) handoverAndAssign(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, prevAssignee *string) error {
	if is.AssigneeID == nil || is.ResolvedAt != nil {
		if is.ResolvedAt == nil {
			canceledIDs, err := s.cancelReassignedJobs(ctx, q, a, is, prevAssignee)
			if err != nil {
				return err
			}
			if len(canceledIDs) > 0 {
				if err := s.postUnreceivedInputsToIssue(ctx, q, p, *is, canceledIDs); err != nil {
					return err
				}
				notices, err := s.claimUndeliveredAgentMessages(ctx, q, p, *is, canceledIDs)
				if err != nil {
					return err
				}
				s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
			}
		}
		if err := s.assignAgent(ctx, q, a, p, is); err != nil {
			return err
		}
		if is.ResolvedAt != nil {
			return s.stopJobsOfIssue(ctx, q, a, is.ID, "", jobCanceled, jobCanceledResolvedDetail)
		}
		return nil
	}
	var kind string
	if err := q.Get(ctx, &kind, `SELECT kind FROM users WHERE id = ?`, *is.AssigneeID); err != nil {
		return err
	}
	if kind != "agent" {
		canceledIDs, err := s.cancelReassignedJobs(ctx, q, a, is, prevAssignee)
		if err != nil {
			return err
		}
		if len(canceledIDs) > 0 {
			if err := s.postUnreceivedInputsToIssue(ctx, q, p, *is, canceledIDs); err != nil {
				return err
			}
			notices, err := s.claimUndeliveredAgentMessages(ctx, q, p, *is, canceledIDs)
			if err != nil {
				return err
			}
			s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
		}
		return s.assignAgent(ctx, q, a, p, is)
	}
	canceledIDs, err := s.cancelReassignedJobs(ctx, q, a, is, prevAssignee)
	if err != nil {
		return err
	}
	if err := s.assignAgent(ctx, q, a, p, is); err != nil {
		return err
	}
	if len(canceledIDs) == 0 || oneOf(deref(is.AgentState), agentNeedsApproval, agentStopped) {
		return nil
	}
	issueCopy := *is
	fromIDs := slices.Clone(canceledIDs)
	return q.BeforeCommit(func() error {
		moved, err := s.moveReassignedInputs(ctx, q, p, &issueCopy, fromIDs)
		if err != nil || moved {
			return err
		}
		curIssue, err := loadIssue(ctx, q, issueCopy.ID)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if curIssue.ResolvedAt != nil || oneOf(deref(curIssue.AgentState), agentNeedsApproval, agentStopped) {
			return nil
		}
		notices, err := s.claimUndeliveredAgentMessages(ctx, q, p, curIssue, fromIDs)
		if err != nil {
			return err
		}
		s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
		return nil
	})
}

func (s *Service) deliverUnreceivedInputsAfterHandover(ctx context.Context, q *store.Q, p Project, is Issue, fromJobIDs []string) error {
	if len(fromJobIDs) == 0 || is.ResolvedAt != nil {
		return nil
	}
	if is.AssigneeID != nil {
		var kind string
		if err := q.Get(ctx, &kind, `SELECT kind FROM users WHERE id = ?`, *is.AssigneeID); err != nil {
			return err
		}
		if kind == "agent" {
			moved, err := s.moveReassignedInputs(ctx, q, p, &is, fromJobIDs)
			if err != nil || moved || oneOf(deref(is.AgentState), agentNeedsApproval, agentStopped) {
				return err
			}
			notices, err := s.claimUndeliveredAgentMessages(ctx, q, p, is, fromJobIDs)
			if err != nil {
				return err
			}
			s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
			return nil
		}
	}
	if err := s.postUnreceivedInputsToIssue(ctx, q, p, is, fromJobIDs); err != nil {
		return err
	}
	notices, err := s.claimUndeliveredAgentMessages(ctx, q, p, is, fromJobIDs)
	if err != nil {
		return err
	}
	s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
	return nil
}

type endedInputJob struct {
	ID      string  `db:"id"`
	AgentID *string `db:"agent_id"`
}

// endedJobsWithUnreadInputs returns ended non-talk jobs on issueID that still hold
// unread inputs of the given kinds. When skipResolvedCanceled is true, jobs canceled
// with jobCanceledResolvedDetail are skipped so an active job awaiting its runner's
// late acknowledgement and end report is not claimed early.
func endedJobsWithUnreadInputs(ctx context.Context, q *store.Q, issueID string, includeReviewMerge, skipResolvedCanceled bool, kinds []string) ([]endedInputJob, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	var f filter
	f.add("j.issue_id = ? AND j.talk_id IS NULL", issueID)
	if !includeReviewMerge {
		f.add("j.reason NOT IN (?, ?)", jobReasonReview, jobReasonMerge)
	}
	f.add("j.state IN ('canceled', 'done', 'failed', 'stopped')")
	if skipResolvedCanceled {
		f.add("NOT (j.state = 'canceled' AND j.detail = ?)", jobCanceledResolvedDetail)
	}
	var sub filter
	sub.in("i.kind", kinds)
	f.add("EXISTS (SELECT 1 FROM agent_job_inputs i WHERE i.job_id = j.id AND i.delivered_at IS NULL AND "+sub.String()+")", sub.args...)
	var out []endedInputJob
	if err := q.Select(ctx, &out, `SELECT j.id, j.agent_id FROM agent_jobs j WHERE `+f.String()+` ORDER BY j.id`, f.args...); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) loadResolvedIssueAndProject(ctx context.Context, q *store.Q, issueID string) (Issue, Project, bool, error) {
	is, err := loadIssue(ctx, q, issueID)
	if store.NotFound(err) {
		return Issue{}, Project{}, false, nil
	}
	if err != nil {
		return Issue{}, Project{}, false, err
	}
	if is.ResolvedAt == nil {
		return Issue{}, Project{}, false, nil
	}
	var p Project
	if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
		return Issue{}, Project{}, false, nil
	} else if err != nil {
		return Issue{}, Project{}, false, err
	}
	return is, p, true, nil
}

func (s *Service) claimResolvedJobUndeliveredAgentMessages(ctx context.Context, q *store.Q, jobID string, is Issue) error {
	var p Project
	if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); err != nil {
		if store.NotFound(err) {
			return nil
		}
		return err
	}
	notices, err := s.claimUndeliveredAgentMessagesWithReason(ctx, q, p, is, []string{jobID}, "issue_resolved")
	if err != nil {
		return err
	}
	s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
	return nil
}

func (s *Service) claimIfIssueResolved(ctx context.Context, q *store.Q, j AgentJob) error {
	if j.IssueID == nil || j.TalkID != nil {
		return nil
	}
	is, err := loadIssue(ctx, q, *j.IssueID)
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if is.ResolvedAt == nil {
		return nil
	}
	return s.claimResolvedJobUndeliveredAgentMessages(ctx, q, j.ID, is)
}

func (s *Service) claimCanceledResolvedJobMessages(ctx context.Context, q *store.Q, j AgentJob) error {
	if j.IssueID == nil || j.TalkID != nil {
		return nil
	}
	is, err := loadIssue(ctx, q, *j.IssueID)
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.claimResolvedJobUndeliveredAgentMessages(ctx, q, j.ID, is)
}

func (s *Service) cancelIfResolvedAfterRequeue(ctx context.Context, q *store.Q, jobID string) error {
	j, err := loadJob(ctx, q, jobID)
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if j.IssueID == nil || j.TalkID != nil || !oneOf(j.State, jobQueued, jobWaiting) {
		return nil
	}
	is, p, okRes, err := s.loadResolvedIssueAndProject(ctx, q, *j.IssueID)
	if err != nil || !okRes {
		return err
	}
	if err := s.endJobRow(ctx, q, systemActor, j, jobCanceled, jobCanceledResolvedDetail, true); err != nil {
		return err
	}
	notices, err := s.claimUndeliveredAgentMessagesWithReason(ctx, q, p, is, []string{j.ID}, "issue_resolved")
	if err != nil {
		return err
	}
	s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
	return nil
}

func (s *Service) allowLateResolvedInputAck(ctx context.Context, q *store.Q, j AgentJob) (bool, error) {
	if j.IssueID == nil || j.TalkID != nil {
		return false, nil
	}
	if j.State == jobCanceled && j.Detail == jobCanceledResolvedDetail {
		return true, nil
	}
	if j.State == jobStopped {
		is, err := loadIssue(ctx, q, *j.IssueID)
		if store.NotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return is.ResolvedAt != nil, nil
	}
	return false, nil
}

func (s *Service) stopResolvedIssueJobs(ctx context.Context, q *store.Q, a Actor, issueID string, skip func(AgentJob) bool) error {
	stoppedJobs, err := s.stopJobsWhereSkipCauseJobs(ctx, q, a, jobCanceled, jobCanceledResolvedDetail, "", skip, `j.issue_id = ?`, issueID)
	if err != nil {
		return err
	}
	is, p, okRes, err := s.loadResolvedIssueAndProject(ctx, q, issueID)
	if err != nil || !okRes {
		return err
	}
	var claimIDs []string
	seen := map[string]bool{}
	for _, j := range stoppedJobs {
		// Active or handed-out jobs may already have delivered inputs the runner has not
		// acknowledged yet; decide when RunnerEnd arrives (or the fallback sweep expires).
		if j.State == jobRunning || (j.State == jobQueued && j.HandedAt != nil) {
			continue
		}
		claimIDs = append(claimIDs, j.ID)
		seen[j.ID] = true
	}
	ended, err := endedJobsWithUnreadInputs(ctx, q, issueID, true, true, []string{"agent_message"})
	if err != nil {
		return err
	}
	for _, ej := range ended {
		if !seen[ej.ID] {
			claimIDs = append(claimIDs, ej.ID)
			seen[ej.ID] = true
		}
	}
	if len(claimIDs) == 0 {
		return nil
	}
	notices, err := s.claimUndeliveredAgentMessagesWithReason(ctx, q, p, is, claimIDs, "issue_resolved")
	if err != nil {
		return err
	}
	s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
	return nil
}

// SweepResolvedUndeliveredAgentMessages claims unread agent_message inputs left on
// ended jobs of resolved issues (or jobs canceled because their issue was resolved)
// whose runner never reported end within runnerMissingAfter (or whose runner no
// longer exists), and delivers their issue_resolved notices.
func (s *Service) SweepResolvedUndeliveredAgentMessages(ctx context.Context, now time.Time) error {
	nowMs := now.UnixMilli()
	var cands []struct {
		ID           string  `db:"id"`
		IssueID      string  `db:"issue_id"`
		ProjectID    string  `db:"project_id"`
		RunnerID     *string `db:"runner_id"`
		EndedAt      *int64  `db:"ended_at"`
		RunnerExists bool    `db:"runner_exists"`
	}
	if err := s.DB.Q().Select(ctx, &cands, `SELECT j.id, j.issue_id, j.project_id, j.runner_id, j.ended_at,
		CASE WHEN r.id IS NULL THEN FALSE ELSE TRUE END AS runner_exists
		FROM agent_jobs j
		JOIN issues iss ON iss.id = j.issue_id
		LEFT JOIN runners r ON r.id = j.runner_id
		WHERE j.state IN ('canceled', 'done', 'failed', 'stopped')
			AND j.talk_id IS NULL AND j.issue_id IS NOT NULL
			AND (iss.resolved_at IS NOT NULL OR (j.state = 'canceled' AND j.detail = ?))
			AND EXISTS (SELECT 1 FROM agent_job_inputs i WHERE i.job_id = j.id AND i.delivered_at IS NULL AND i.kind = 'agent_message')
		ORDER BY j.id`, jobCanceledResolvedDetail); err != nil {
		return err
	}
	graceMs := runnerMissingAfter.Milliseconds()
	for _, c := range cands {
		if c.RunnerExists && c.EndedAt != nil && nowMs-*c.EndedAt < graceMs {
			continue
		}
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			var wsID string
			if err := q.Get(ctx, &wsID, `SELECT workspace_id FROM projects WHERE id = ?`, c.ProjectID); store.NotFound(err) {
				return nil
			} else if err != nil {
				return err
			}
			if err := q.Share(ctx, "workspaces", wsID); err != nil {
				return err
			}
			if err := q.Lock(ctx, "issues", c.IssueID); err != nil {
				return err
			}
			if c.RunnerID != nil && *c.RunnerID != "" {
				if err := q.Share(ctx, "runners", *c.RunnerID); err != nil {
					return err
				}
			}
			if err := q.Lock(ctx, "agent_jobs", c.ID); err != nil {
				return err
			}
			j, err := loadJob(ctx, q, c.ID)
			if store.NotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if !oneOf(j.State, jobCanceled, jobDone, jobFailed, jobStopped) || j.TalkID != nil || j.IssueID == nil {
				return nil
			}
			var runnerExists bool
			if j.RunnerID != nil && *j.RunnerID != "" {
				if err := q.Get(ctx, &runnerExists, `SELECT EXISTS (SELECT 1 FROM runners WHERE id = ?)`, *j.RunnerID); err != nil {
					return err
				}
			}
			if runnerExists && j.EndedAt != nil && nowMs-*j.EndedAt < graceMs {
				return nil
			}
			if j.State == jobCanceled && j.Detail == jobCanceledResolvedDetail {
				return s.claimCanceledResolvedJobMessages(ctx, q, j)
			}
			return s.claimIfIssueResolved(ctx, q, j)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) resolveUndeliveredReason(ctx context.Context, q *store.Q, is Issue) (reason, newAgentID string, err error) {
	if is.ResolvedAt != nil {
		return "issue_resolved", "", nil
	}
	if is.AssigneeID == nil {
		return "unassigned", "", nil
	}
	var kind string
	if err := q.Get(ctx, &kind, `SELECT kind FROM users WHERE id = ?`, *is.AssigneeID); err != nil {
		return "", "", err
	}
	if kind != "agent" {
		return "reassigned_person", *is.AssigneeID, nil
	}
	newMain, err := mainAgent(ctx, q, *is.AssigneeID)
	if err != nil {
		return "", "", err
	}
	var openReason string
	err = q.Get(ctx, &openReason, `SELECT reason FROM agent_jobs WHERE agent_id = ? AND issue_id = ? AND talk_id IS NULL AND state IN ('queued', 'running', 'waiting') LIMIT 1`, newMain, is.ID)
	if err != nil && !store.NotFound(err) {
		return "", "", err
	}
	switch openReason {
	case jobReasonReview:
		return "reassigned_review", newMain, nil
	case jobReasonMerge:
		return "reassigned_merge", newMain, nil
	default:
		return "reassigned_no_job", newMain, nil
	}
}

// claimUndeliveredAgentMessages atomically marks unread agent_message inputs on fromJobIDs
// as handled so they are neither delivered later to another job nor reported twice, and
// returns notices for non-talk senders whose message could not be moved.
func (s *Service) claimUndeliveredAgentMessages(ctx context.Context, q *store.Q, p Project, is Issue, fromJobIDs []string) ([]undeliveredAgentMsg, error) {
	return s.claimUndeliveredAgentMessagesWithReason(ctx, q, p, is, fromJobIDs, "")
}

func (s *Service) claimUndeliveredAgentMessagesWithReason(ctx context.Context, q *store.Q, p Project, is Issue, fromJobIDs []string, forcedReason string) ([]undeliveredAgentMsg, error) {
	if len(fromJobIDs) == 0 {
		return nil, nil
	}
	var f filter
	f.in("i.job_id", fromJobIDs)
	f.add("i.delivered_at IS NULL")
	f.add("i.kind = 'agent_message'")
	var rows []struct {
		ID         string  `db:"id"`
		OldAgentID string  `db:"old_agent_id"`
		AuthorID   *string `db:"author_id"`
		Meta       string  `db:"meta"`
	}
	if err := q.Select(ctx, &rows, `SELECT i.id, COALESCE(j.agent_id, '') AS old_agent_id, i.author_id, i.meta
		FROM agent_job_inputs i JOIN agent_jobs j ON j.id = i.job_id
		WHERE `+f.String()+` ORDER BY i.id`, f.args...); err != nil || len(rows) == 0 {
		return nil, err
	}
	reason, newAgentID := forcedReason, ""
	if reason == "" {
		var err error
		reason, newAgentID, err = s.resolveUndeliveredReason(ctx, q, is)
		if err != nil {
			return nil, err
		}
	}
	now := s.clock().UnixMilli()
	var notices []undeliveredAgentMsg
	for _, r := range rows {
		n, err := q.ExecN(ctx, `UPDATE agent_job_inputs SET delivered_at = ? WHERE id = ? AND delivered_at IS NULL`, now, r.ID)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		meta := fromJSON[agentMessageMeta](r.Meta)
		if meta.FromTalk {
			continue
		}
		var hasTalkWaiter bool
		if err := q.Get(ctx, &hasTalkWaiter, `SELECT EXISTS (SELECT 1 FROM talk_waiters WHERE question_input_id = ?)`, r.ID); err != nil {
			return nil, err
		}
		if hasTalkWaiter || r.AuthorID == nil || *r.AuthorID == "" {
			continue
		}
		notices = append(notices, undeliveredAgentMsg{
			InputID:     r.ID,
			IssueID:     is.ID,
			OldAgentID:  r.OldAgentID,
			NewAgentID:  newAgentID,
			SenderID:    *r.AuthorID,
			FromIssueID: meta.FromIssueID,
			FromIssue:   meta.FromIssue,
			Reason:      reason,
		})
	}
	return notices, nil
}

func (s *Service) deliverUndeliveredAgentMessagesAfterCommit(ctx context.Context, q *store.Q, notices []undeliveredAgentMsg) {
	if len(notices) == 0 {
		return
	}
	items := slices.Clone(notices)
	q.AfterCommit(func() {
		if err := s.deliverUndeliveredAgentMessages(ctx, items); err != nil {
			s.Log.Warn("failed to deliver undelivered agent message notice", "err", err)
		}
	})
}

func (s *Service) deliverUndeliveredAgentMessages(ctx context.Context, notices []undeliveredAgentMsg) error {
	var firstErr error
	for _, n := range notices {
		err := s.deliverOneUndeliveredAgentMessage(ctx, n)
		if errors.Is(err, errRetryUndelivered) {
			err = s.deliverOneUndeliveredAgentMessage(ctx, n)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func loadDisplayName(ctx context.Context, q *store.Q, userID string) string {
	if userID == "" {
		return ""
	}
	var row struct {
		Kind      string  `db:"kind"`
		Name      string  `db:"name"`
		OwnerName *string `db:"owner_name"`
	}
	if err := q.Get(ctx, &row, `SELECT u.kind, u.name, CASE WHEN u.kind = 'agent' THEN ow.name END AS owner_name
		FROM users u
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users ow ON u.kind = 'agent' AND ow.id = COALESCE(u.owner_id, m.owner_id)
		WHERE u.id = ?`, userID); err != nil {
		return ""
	}
	return PersonName(row.Kind, row.Name, row.OwnerName)
}

func formatUndeliveredAgentMessage(issueKey, oldName, newName, reason string) string {
	key := singleLineFold(issueKey, 40)
	oldLabel := singleLineFold(oldName, 80)
	if oldLabel == "" {
		oldLabel = "the previous assignee"
	}
	newLabel := singleLineFold(newName, 80)
	if newLabel == "" {
		newLabel = "another assignee"
	}
	switch reason {
	case "issue_resolved":
		return fmt.Sprintf("Your message to %s on %s was not delivered: %s was resolved before it was read. The comment remains on %s.", oldLabel, key, key, key)
	case "reassigned_review":
		return fmt.Sprintf("Your message to %s on %s was not delivered: %s was reassigned to %s, whose open review job cannot take handed-over messages. The comment remains on %s; send it again if needed.", oldLabel, key, key, newLabel, key)
	case "reassigned_merge":
		return fmt.Sprintf("Your message to %s on %s was not delivered: %s was reassigned to %s, whose open merge job cannot take handed-over messages. The comment remains on %s; send it again if needed.", oldLabel, key, key, newLabel, key)
	case "reassigned_no_job":
		return fmt.Sprintf("Your message to %s on %s was not delivered: %s was reassigned to %s, who has no open job to take it. The comment remains on %s; send it again if needed.", oldLabel, key, key, newLabel, key)
	case "reassigned_person":
		return fmt.Sprintf("Your message to %s on %s was not delivered: %s was reassigned to %s. The comment remains on %s.", oldLabel, key, key, newLabel, key)
	default:
		return fmt.Sprintf("Your message to %s on %s was not delivered: %s was unassigned. The comment remains on %s.", oldLabel, key, key, key)
	}
}

func resolveSenderIssueID(ctx context.Context, q *store.Q, workspaceID, targetIssueID, fromIssueID, fromIssue string) string {
	if fromIssueID != "" {
		return fromIssueID
	}
	if fromIssue != "" {
		if idx := strings.LastIndexByte(fromIssue, '-'); idx > 0 {
			projKey := fromIssue[:idx]
			if num, err := strconv.ParseInt(fromIssue[idx+1:], 10, 64); err == nil && num > 0 {
				var resolved string
				if err := q.Get(ctx, &resolved, `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id
					WHERE p.workspace_id = ? AND p.key = ? AND i.number = ? AND i.deleted_at IS NULL`,
					workspaceID, projKey, num); err == nil && resolved != "" {
					return resolved
				}
			}
		}
		return ""
	}
	return targetIssueID
}

func (s *Service) deliverOneUndeliveredAgentMessage(ctx context.Context, n undeliveredAgentMsg) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var sender struct {
			ID         string `db:"id"`
			Kind       string `db:"kind"`
			AgentType  string `db:"agent_type"`
			DisabledAt *int64 `db:"disabled_at"`
		}
		if err := q.Get(ctx, &sender, `SELECT id, kind, agent_type, disabled_at FROM users WHERE id = ?`, n.SenderID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if sender.Kind != "agent" || sender.DisabledAt != nil {
			return nil
		}
		senderMain, err := mainAgent(ctx, q, sender.ID)
		if err != nil {
			return err
		}
		is, err := loadIssue(ctx, q, n.IssueID)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var p Project
		if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if lvl, err := agentProjectLevel(ctx, q, senderMain, p.ID); err != nil {
			return err
		} else if lvl < canRead {
			return nil
		}
		issueKey := fmt.Sprintf("%s-%d", p.Key, is.Number)
		body := formatUndeliveredAgentMessage(issueKey, loadDisplayName(ctx, q, n.OldAgentID), loadDisplayName(ctx, q, n.NewAgentID), n.Reason)
		groupKey := "undelivered:" + n.InputID
		now := s.clock().UnixMilli()

		recordNotice := func(tellSender bool) error {
			ev := issueEvent(p, is.ID, "agent.message_undelivered").changed(n.Reason, optional(n.OldAgentID), optional(senderMain))
			ev.Ref = n.InputID
			if tellSender {
				ev.Tell = []string{senderMain}
			} else {
				ev.Quiet = true
			}
			return s.record(ctx, q, systemActor, ev)
		}

		if sender.AgentType == agentProgram {
			return recordNotice(true)
		}

		senderIssueID := resolveSenderIssueID(ctx, q, p.WorkspaceID, is.ID, n.FromIssueID, n.FromIssue)
		if senderIssueID != "" {
			if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
				return err
			}
			if err := q.Lock(ctx, "issues", senderIssueID); err != nil {
				return err
			}
			senderIssue, sErr := loadIssue(ctx, q, senderIssueID)
			if sErr != nil && !store.NotFound(sErr) {
				return sErr
			}
			if sErr == nil {
				var senderProj Project
				if err := q.Get(ctx, &senderProj, `SELECT * FROM projects WHERE id = ?`, senderIssue.ProjectID); err != nil && !store.NotFound(err) {
					return err
				} else if err == nil {
					var open []AgentJob
					if err := q.Select(ctx, &open, jobSelect+`WHERE j.agent_id = ? AND j.issue_id = ? AND j.talk_id IS NULL AND j.state IN ('queued', 'running', 'waiting') LIMIT 1`, senderMain, senderIssue.ID); err != nil {
						return err
					}
					if len(open) > 0 {
						target := open[0]
						if err := s.lockJobRunners(ctx, q, []AgentJob{target}); err != nil {
							return err
						}
						if err := q.Lock(ctx, "agent_jobs", target.ID); err != nil {
							return err
						}
						target, err = loadJob(ctx, q, target.ID)
						if err != nil && !store.NotFound(err) {
							return err
						}
						if err == nil && oneOf(target.State, jobQueued, jobRunning, jobWaiting) {
							if err := q.Insert(ctx, "agent_job_inputs", "id, job_id, kind, body, group_key, created_at",
								store.NewID(), target.ID, inputKindMessageUndelivered, body, groupKey, now); err != nil {
								return err
							}
							if err := s.publishJobTarget(ctx, q, target.ID, target.IssueID, nil, senderProj.ID, "job.changed", nil); err != nil {
								return err
							}
							if target.State == jobQueued && target.HandedAt == nil && target.Detail == waitBlocker {
								if err := s.refreshJobWait(ctx, q, senderIssue.ID); err != nil {
									return err
								}
							} else if target.State != jobWaiting && !isWaitDetailText(target.Detail) {
								s.wakeRunners(q, deref(target.RunnerID))
							}
							return recordNotice(false)
						}
					}

					sameAssignee := false
					if senderIssue.AssigneeID != nil {
						if sameAssignee, err = sameAgent(ctx, q, *senderIssue.AssigneeID, senderMain); err != nil {
							return err
						}
					}
					if sameAssignee && senderIssue.ResolvedAt == nil && senderIssue.ArchivedAt == nil && senderIssue.DeletedAt == nil &&
						!oneOf(deref(senderIssue.AgentState), agentStopped, agentNeedsApproval) && senderProj.ArchivedAt == nil {
						setup, owner, okSetup, err := hasRunnerSetup(ctx, q, senderMain, senderProj)
						if err != nil {
							return err
						}
						paused, err := isPaused(ctx, q, senderMain)
						if err != nil {
							return err
						}
						if okSetup && setup.RunnerID != nil && !paused {
							var runnerOwner string
							rErr := q.Get(ctx, &runnerOwner, `SELECT user_id FROM runners WHERE id = ?`, *setup.RunnerID)
							if rErr != nil && !store.NotFound(rErr) {
								return rErr
							}
							lvl, err := agentProjectLevel(ctx, q, senderMain, senderProj.ID)
							if err != nil {
								return err
							}
							if rErr == nil && runnerOwner == owner && lvl >= canWrite {
								senderOutside, err := issueFromOutsideSource(ctx, q, senderIssue.ID)
								if err != nil {
									return err
								}
								jobID := store.NewID()
								waitDetail, err := jobWaitReasonFor(ctx, q, jobID, senderIssue.ID, senderIssue.StatusID, senderMain, inputKindMessageUndelivered, false)
								if err != nil {
									return err
								}
								if err := q.Insert(ctx, "agent_jobs",
									"id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, outside_issue, created_at",
									jobID, senderMain, senderIssue.ID, senderProj.ID, setup.RunnerID, setup.Program, inputKindMessageUndelivered, jobQueued, 0, waitDetail, senderOutside, now); err != nil {
									if store.Conflict(err) {
										return errRetryUndelivered
									}
									return err
								}
								if err := q.Insert(ctx, "agent_job_inputs", "id, job_id, kind, body, group_key, created_at",
									store.NewID(), jobID, inputKindMessageUndelivered, body, groupKey, now); err != nil {
									return err
								}
								if err := s.publishJobTarget(ctx, q, jobID, &senderIssue.ID, nil, senderProj.ID, "job.changed", nil); err != nil {
									return err
								}
								if waitDetail == "" {
									s.wakeRunners(q, deref(setup.RunnerID))
								}
								return recordNotice(false)
							}
						}
					}
				}
			}
		}

		return recordNotice(true)
	})
}

// postUnreceivedInputsToIssue posts unread messages sent to a job and unread pull-request
// comments as comments on the issue when no agent receives them, marking them delivered so
// they are never posted twice or re-delivered later.
func (s *Service) postUnreceivedInputsToIssue(ctx context.Context, q *store.Q, p Project, is Issue, fromJobIDs []string) error {
	if len(fromJobIDs) == 0 {
		return nil
	}
	var f filter
	f.in("job_id", fromJobIDs)
	f.add("delivered_at IS NULL")
	f.in("kind", []string{"message", jobReasonPRComment})
	var rows []struct {
		ID       string  `db:"id"`
		Kind     string  `db:"kind"`
		AuthorID *string `db:"author_id"`
		Body     string  `db:"body"`
	}
	if err := q.Select(ctx, &rows, `SELECT id, kind, author_id, body FROM agent_job_inputs WHERE `+f.String()+` ORDER BY id`, f.args...); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	now := s.clock().UnixMilli()
	c := container{WorkspaceID: p.WorkspaceID, ProjectID: p.ID, IssueID: &is.ID}
	for _, r := range rows {
		n, err := q.ExecN(ctx, `UPDATE agent_job_inputs SET delivered_at = ? WHERE id = ? AND delivered_at IS NULL`, now, r.ID)
		if err != nil {
			return err
		}
		if n == 0 || strings.TrimSpace(r.Body) == "" {
			continue
		}
		prefix := "Unread message to the previous job:\n\n"
		if r.Kind == jobReasonPRComment {
			prefix = "Unread pull request comment:\n\n"
		}
		cm := Comment{ID: store.NewID(), IssueID: &is.ID, AuthorID: r.AuthorID, CreatedAt: now, Body: prefix + r.Body}
		if err := q.Insert(ctx, "comments", "id, issue_id, page_id, parent_id, author_id, job_id, body, created_at",
			cm.ID, cm.IssueID, nil, nil, cm.AuthorID, nil, cm.Body, cm.CreatedAt); err != nil {
			return err
		}
		if err := s.commentSaved(ctx, q, systemActor, c, cm, ""); err != nil {
			return err
		}
		e := c.event("comment.created").changed("", nil, &cm.ID)
		e.Ref = cm.ID
		if err := s.record(ctx, q, systemActor, e); err != nil {
			return err
		}
	}
	return nil
}

// sweepHandoverInputsToJob moves unread movable inputs left on canceled or ended
// non-review jobs of previous assignees to target before target starts running.
func (s *Service) sweepHandoverInputsToJob(ctx context.Context, q *store.Q, p Project, is *Issue, target AgentJob) (bool, error) {
	if target.TalkID != nil || target.IssueID == nil || target.AgentID == nil || oneOf(target.Reason, jobReasonReview, jobReasonMerge) || is.AssigneeID == nil {
		return false, nil
	}
	same, err := sameAgent(ctx, q, *is.AssigneeID, *target.AgentID)
	if err != nil || !same {
		return false, err
	}
	cands, err := endedJobsWithUnreadInputs(ctx, q, is.ID, false, false, movableHandoverInputKinds)
	if err != nil {
		return false, err
	}
	var fromIDs []string
	for _, c := range cands {
		if c.AgentID == nil || *c.AgentID == "" {
			continue
		}
		isTarget, err := sameAgent(ctx, q, *c.AgentID, *target.AgentID)
		if err != nil {
			return false, err
		}
		if isTarget {
			continue
		}
		lost, err := lostIssueByHandover(ctx, q, is.ID, *c.AgentID, c.ID)
		if err != nil {
			return false, err
		}
		if lost {
			fromIDs = append(fromIDs, c.ID)
		}
	}
	if len(fromIDs) == 0 {
		return false, nil
	}
	return s.moveReassignedInputs(ctx, q, p, is, fromIDs)
}

// moveReassignedInputs transfers unread movable inputs from canceled or ended old-agent jobs
// to the new assignee's open non-review job, keeping id (order), author_id, outside,
// outside_job, meta, group_key, available_at, and created_at intact.
func (s *Service) moveReassignedInputs(ctx context.Context, q *store.Q, p Project, is *Issue, fromJobIDs []string) (bool, error) {
	if len(fromJobIDs) == 0 || is.AssigneeID == nil {
		return false, nil
	}
	newMain, err := mainAgent(ctx, q, *is.AssigneeID)
	if err != nil {
		return false, err
	}
	var targets []AgentJob
	if err := q.Select(ctx, &targets, jobSelect+`WHERE j.agent_id = ? AND j.issue_id = ? AND j.talk_id IS NULL AND j.reason NOT IN (?, ?) AND j.state IN ('queued', 'running', 'waiting') LIMIT 1`, newMain, is.ID, jobReasonReview, jobReasonMerge); err != nil {
		return false, err
	}
	if len(targets) == 0 {
		return false, nil
	}
	target := targets[0]
	if err := s.lockJobRunners(ctx, q, []AgentJob{target}); err != nil {
		return false, err
	}
	if err := q.Lock(ctx, "agent_jobs", target.ID); err != nil {
		return false, err
	}
	var f filter
	f.in("job_id", fromJobIDs)
	f.add("delivered_at IS NULL")
	f.in("kind", movableHandoverInputKinds)
	var rows []struct {
		ID         string `db:"id"`
		Outside    bool   `db:"outside"`
		OutsideJob bool   `db:"outside_job"`
	}
	if err := q.Select(ctx, &rows, `SELECT id, outside, outside_job FROM agent_job_inputs WHERE `+f.String()+` ORDER BY id`, f.args...); err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, nil
	}
	inputIDs := make([]string, len(rows))
	var anyOutside, anyOutsideJob bool
	for i, r := range rows {
		inputIDs[i] = r.ID
		anyOutside = anyOutside || r.Outside
		anyOutsideJob = anyOutsideJob || r.OutsideJob
	}
	var uf filter
	uf.in("id", inputIDs)
	uf.add("delivered_at IS NULL")
	if err := q.Exec(ctx, `UPDATE agent_job_inputs SET job_id = ? WHERE `+uf.String(), append([]any{target.ID}, uf.args...)...); err != nil {
		return false, err
	}
	if anyOutside || anyOutsideJob {
		// Do not set outside_issue on a target already handed out or running:
		// undeliveredInputs holds outside_job inputs on !outside_issue jobs so a
		// job handed the full values never sees them, and the follow-up takes them over.
		setOutside := anyOutsideJob && target.State != jobRunning && target.HandedAt == nil
		if err := q.Exec(ctx, `UPDATE agent_jobs SET outside_issue = (outside_issue OR ?), brain_outside = (brain_outside OR ?) WHERE id = ?`,
			setOutside, anyOutside || anyOutsideJob, target.ID); err != nil {
			return false, err
		}
	}
	if err := s.publishJobTarget(ctx, q, target.ID, target.IssueID, nil, p.ID, "job.changed", nil); err != nil {
		return false, err
	}
	if target.State != jobWaiting && !isWaitDetailText(target.Detail) {
		s.wakeRunners(q, deref(target.RunnerID))
	}
	return true, nil
}

// cancelIfReassignedAtHandoff re-checks assignment under lock before a runner starts
// a queued job so an agent that lost the issue by handover never starts again,
// regardless of whether the job reason changed (resume, limit, retry, message).
// Review jobs and jobs of agents that were never assigned the issue keep running.
func (s *Service) cancelIfReassignedAtHandoff(ctx context.Context, q *store.Q, p Project, is Issue, j AgentJob) (bool, error) {
	if j.TalkID != nil || j.IssueID == nil || j.AgentID == nil || oneOf(j.Reason, jobReasonReview, jobReasonMerge) {
		return false, nil
	}
	if is.AssigneeID != nil {
		same, err := sameAgent(ctx, q, *is.AssigneeID, *j.AgentID)
		if err != nil {
			return false, err
		}
		if same {
			return false, nil
		}
	}
	lost, err := lostIssueByHandover(ctx, q, is.ID, *j.AgentID, j.ID)
	if err != nil || !lost {
		return false, err
	}
	waiterIDs, err := s.waitingTalkWaitersOfJobs(ctx, q, []string{j.ID})
	if err != nil {
		return false, err
	}
	if err := s.endJobRow(ctx, q, systemActor, j, jobCanceled, jobCanceledReassignedDetail, true); err != nil {
		return false, err
	}
	if err := s.deliverUnreceivedInputsAfterHandover(ctx, q, p, is, []string{j.ID}); err != nil {
		return false, err
	}
	s.deliverClosedTalkWaitersAfterCommit(ctx, q, waiterIDs)
	return true, nil
}

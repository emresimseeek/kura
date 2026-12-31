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
	jobCanceledNoHolderDetail   = "Agent no longer holds this issue"
	inputKindMessageUndelivered = "message_undelivered"
	undeliveredNoticeTimeout    = 30 * time.Second
	// A handover leaves the issue open and the sender may have to send the message again,
	// so what was sent to the canceled job is settled soon after a runner would have answered.
	undeliveredSentGrace     = 2 * time.Minute
	maxUndeliveredSweepBatch = 200
)

// resolvedReportGrace is how long a runner has to report on a job of a resolved issue.
// Nobody waits to act there, so it keeps the time after which a runner counts as missing,
// and a report that comes after an outage still counts.
const resolvedReportGrace = runnerMissingAfter

// unreportedMessageMaxAge is how long after its job ended, or its issue was resolved if
// that was later, the sweep still takes up a message that no runner reported. A report that has not come within a day will not come,
// and what lay unread for longer, such as from before an upgrade, is history: telling the
// sender now would only start jobs.
const unreportedMessageMaxAge = 24 * time.Hour

// reasonIssueResolved says that the issue was resolved before the message was read.
const reasonIssueResolved = "issue_resolved"

var errRetryUndelivered = errors.New("retry undelivered agent message notice")

type undeliveredAgentMsg struct {
	InputID     string  `db:"input_id"`
	IssueID     string  `db:"issue_id"`
	OldAgentID  *string `db:"old_agent_id"`
	NewAgentID  *string `db:"new_agent_id"`
	SenderID    string  `db:"sender_id"`
	FromIssueID string  `db:"from_issue_id"`
	FromIssue   string  `db:"from_issue"`
	Reason      string  `db:"reason"`
}

func mergeUniqueIDs(a, b []string) []string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make([]string, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	slices.Sort(out)
	return slices.Compact(out)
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
// jobs receive no-answer notices after commit, and unsent unread agent_message inputs on
// jobs canceled with jobCanceledNoHolderDetail are claimed for sender notice.
func (s *Service) stopReassignedIssueJobs(ctx context.Context, q *store.Q, a Actor, is *Issue, jobState, detail string) error {
	return s.stopIssueJobsWithNotice(ctx, q, a, is, "", jobState, detail)
}

func (s *Service) stopIssueJobsWithNotice(ctx context.Context, q *store.Q, a Actor, is *Issue, onlyAgentID, jobState, detail string) error {
	if onlyAgentID == "" && is.ResolvedAt != nil {
		return s.stopJobsOfIssue(ctx, q, a, is.ID, "", jobState, detail)
	}
	skip := func(j AgentJob) bool {
		return jobState != jobStopped && isOwnActiveJob(a, j)
	}
	where := `j.issue_id = ? AND j.talk_id IS NULL AND j.reason NOT IN (?, ?)`
	args := []any{is.ID, jobReasonReview, jobReasonMerge}
	if onlyAgentID != "" {
		main, err := mainAgent(ctx, q, onlyAgentID)
		if err != nil {
			return err
		}
		where += ` AND j.agent_id = ?`
		args = append(args, main)
	}
	var jobs []AgentJob
	if err := q.Select(ctx, &jobs, jobSelect+`WHERE j.state IN ('queued', 'running', 'waiting') AND `+where+` ORDER BY j.id`, args...); err != nil {
		return err
	}
	var stopIDs, activeIDs, inactiveIDs []string
	for _, j := range jobs {
		if j.State == jobWaiting && jobState == jobWaiting {
			continue
		}
		if skip(j) {
			continue
		}
		stopIDs = append(stopIDs, j.ID)
		if j.State == jobRunning || (j.State == jobQueued && j.HandedAt != nil) {
			activeIDs = append(activeIDs, j.ID)
		} else {
			inactiveIDs = append(inactiveIDs, j.ID)
		}
	}
	if len(stopIDs) == 0 {
		return nil
	}
	waiterIDs, err := s.waitingTalkWaitersOfJobs(ctx, q, stopIDs)
	if err != nil {
		return err
	}
	if err := s.stopJobsWhereSkip(ctx, q, a, jobState, detail, skip, where, args...); err != nil {
		return err
	}
	if is.ResolvedAt == nil && jobState == jobCanceled && detail == jobCanceledNoHolderDetail {
		inactiveNotices, err := s.claimUndeliveredAgentMessages(ctx, q, *is, inactiveIDs, false)
		if err != nil {
			return err
		}
		activeNotices, err := s.claimUndeliveredAgentMessages(ctx, q, *is, activeIDs, true)
		if err != nil {
			return err
		}
		s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, append(inactiveNotices, activeNotices...))
	}
	s.deliverClosedTalkWaitersAfterCommit(ctx, q, waiterIDs)
	return nil
}

// handoverAndAssign cancels waiting jobs of prevAssignee, runs assignAgent, moves unread
// messages (including those held on earlier assignees' ended jobs) to the new agent's
// open non-review/non-merge job, posts unread messages from people and pull-request
// comments onto the issue when handing over to a person or nobody, and notifies the
// sender when an unread agent_message cannot be delivered to any job.
func (s *Service) handoverAndAssign(ctx context.Context, q *store.Q, a Actor, p Project, is *Issue, prevAssignee *string) error {
	handoverToNonAgent := func() error {
		if is.ResolvedAt == nil {
			canceledIDs, err := s.cancelReassignedJobs(ctx, q, a, is, prevAssignee)
			if err != nil {
				return err
			}
			earlierIDs, err := earlierHandoverJobIDs(ctx, q, is.ID, nil, "")
			if err != nil {
				return err
			}
			fromIDs := mergeUniqueIDs(canceledIDs, earlierIDs)
			if len(fromIDs) > 0 {
				if err := s.postUnreceivedInputsToIssue(ctx, q, p, *is, fromIDs); err != nil {
					return err
				}
				notices, err := s.claimUndeliveredAgentMessages(ctx, q, *is, fromIDs, false)
				if err != nil {
					return err
				}
				s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
			}
		}
		hadState := deref(is.AgentState) != ""
		if err := s.assignAgent(ctx, q, a, p, is); err != nil {
			return err
		}
		if is.ResolvedAt != nil {
			return s.stopJobsOfIssue(ctx, q, a, is.ID, "", jobCanceled, jobCanceledResolvedDetail)
		}
		if !hadState && prevAssignee != nil && *prevAssignee != "" {
			return s.stopIssueJobsWithNotice(ctx, q, a, is, *prevAssignee, jobCanceled, jobCanceledNoHolderDetail)
		}
		return nil
	}
	if is.AssigneeID == nil || is.ResolvedAt != nil {
		return handoverToNonAgent()
	}
	var kind string
	if err := q.Get(ctx, &kind, `SELECT kind FROM users WHERE id = ?`, *is.AssigneeID); err != nil {
		return err
	}
	if kind != "agent" {
		return handoverToNonAgent()
	}
	canceledIDs, err := s.cancelReassignedJobs(ctx, q, a, is, prevAssignee)
	if err != nil {
		return err
	}
	earlierIDs, err := earlierHandoverJobIDs(ctx, q, is.ID, is.AssigneeID, "")
	if err != nil {
		return err
	}
	fromIDs := mergeUniqueIDs(canceledIDs, earlierIDs)
	if err := s.assignAgent(ctx, q, a, p, is); err != nil {
		return err
	}
	if len(fromIDs) == 0 || oneOf(deref(is.AgentState), agentNeedsApproval, agentStopped) {
		return nil
	}
	issueCopy := *is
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
		notices, err := s.claimUndeliveredAgentMessages(ctx, q, curIssue, fromIDs, false)
		if err != nil {
			return err
		}
		s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
		return nil
	})
}

// handleEarlierHandoverAfterStart runs in BeforeCommit after ApproveAgent or ResendAgent
// so unread inputs left on earlier assignees' ended jobs either move to the newly queued
// job or notify the sender if no job started (for example with wakes.assigned off).
func (s *Service) handleEarlierHandoverAfterStart(ctx context.Context, q *store.Q, p Project, is Issue) error {
	return q.BeforeCommit(func() error {
		curIssue, err := loadIssue(ctx, q, is.ID)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if curIssue.ResolvedAt != nil || curIssue.AssigneeID == nil || oneOf(deref(curIssue.AgentState), agentNeedsApproval, agentStopped) {
			return nil
		}
		fromIDs, err := earlierHandoverJobIDs(ctx, q, curIssue.ID, curIssue.AssigneeID, "")
		if err != nil || len(fromIDs) == 0 {
			return err
		}
		moved, err := s.moveReassignedInputs(ctx, q, p, &curIssue, fromIDs)
		if err != nil || moved {
			return err
		}
		notices, err := s.claimUndeliveredAgentMessages(ctx, q, curIssue, fromIDs, false)
		if err != nil {
			return err
		}
		s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
		return nil
	})
}

// canceledByHandover reports whether j was canceled because its agent no longer holds
// the issue, while its runner may still report what the program has read.
func canceledByHandover(j AgentJob) bool {
	return j.State == jobCanceled && oneOf(j.Detail, jobCanceledReassignedDetail, jobCanceledNoHolderDetail) &&
		j.IssueID != nil && j.TalkID == nil && !oneOf(j.Reason, jobReasonReview, jobReasonMerge)
}

// deliverIfLostByHandover handles unread inputs on an ended or canceled non-review/non-merge
// job whose agent is no longer the issue's assignee (without depending on jobAccessOK).
func (s *Service) deliverIfLostByHandover(ctx context.Context, q *store.Q, ended AgentJob, allowNoHolder bool) (bool, error) {
	if ended.AgentID == nil || ended.IssueID == nil || ended.TalkID != nil || oneOf(ended.Reason, jobReasonReview, jobReasonMerge) {
		return false, nil
	}
	is, err := loadIssue(ctx, q, *ended.IssueID)
	if store.NotFound(err) {
		return false, nil
	}
	if err != nil || is.DeletedAt != nil || is.ResolvedAt != nil {
		return false, err
	}
	isCurrentAssignee := false
	if is.AssigneeID != nil {
		if isCurrentAssignee, err = sameAgent(ctx, q, *is.AssigneeID, *ended.AgentID); err != nil {
			return false, err
		}
	}
	if isCurrentAssignee {
		return false, nil
	}
	if !allowNoHolder {
		lost, err := lostIssueByHandover(ctx, q, is.ID, *ended.AgentID, ended.ID)
		if err != nil || !lost {
			return false, err
		}
	}
	var p Project
	if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, s.deliverUnreceivedInputsAfterHandover(ctx, q, p, is, []string{ended.ID})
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
			notices, err := s.claimUndeliveredAgentMessages(ctx, q, is, fromJobIDs, false)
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
	notices, err := s.claimUndeliveredAgentMessages(ctx, q, is, fromJobIDs, false)
	if err != nil {
		return err
	}
	s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, notices)
	return nil
}

type endedInputJob struct {
	ID      string  `db:"id"`
	AgentID *string `db:"agent_id"`
	State   string  `db:"state"`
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
	if err := q.Select(ctx, &out, `SELECT j.id, j.agent_id, j.state FROM agent_jobs j WHERE `+f.String()+` ORDER BY j.id`, f.args...); err != nil {
		return nil, err
	}
	return out, nil
}

func loadResolvedIssue(ctx context.Context, q *store.Q, issueID string) (Issue, bool, error) {
	is, err := loadIssue(ctx, q, issueID)
	if store.NotFound(err) {
		return Issue{}, false, nil
	}
	if err != nil {
		return Issue{}, false, err
	}
	return is, is.ResolvedAt != nil, nil
}

func (s *Service) claimResolvedJobUndeliveredAgentMessages(ctx context.Context, q *store.Q, jobID string, is Issue) error {
	if err := s.tellUnreadComments(ctx, q, is, jobID); err != nil {
		return err
	}
	notices, err := s.claimUndeliveredAgentMessagesAs(ctx, q, is, []string{jobID}, false, reasonIssueResolved)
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
	is, resolved, err := loadResolvedIssue(ctx, q, *j.IssueID)
	if err != nil || !resolved {
		return err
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
	is, resolved, err := loadResolvedIssue(ctx, q, *j.IssueID)
	if err != nil || !resolved {
		return err
	}
	if err := s.endJobRow(ctx, q, systemActor, j, jobCanceled, jobCanceledResolvedDetail, true); err != nil {
		return err
	}
	return s.claimResolvedJobUndeliveredAgentMessages(ctx, q, j.ID, is)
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
	is, resolved, err := loadResolvedIssue(ctx, q, issueID)
	if err != nil || !resolved {
		return err
	}
	var claimIDs, unreportedIDs []string
	for _, j := range stoppedJobs {
		// Active or handed-out jobs may already have delivered inputs the runner has not
		// acknowledged yet; decide when RunnerEnd arrives (or the fallback sweep expires).
		if j.State == jobRunning || (j.State == jobQueued && j.HandedAt != nil) {
			continue
		}
		claimIDs = append(claimIDs, j.ID)
	}
	ended, err := endedJobsWithUnreadInputs(ctx, q, issueID, true, true, []string{"agent_message"})
	if err != nil {
		return err
	}
	// The jobs stopped just now are not among them: they are canceled as resolved.
	for _, ej := range ended {
		// The runner of a job that was canceled or stopped may not have reported yet, and
		// what it was sent may have been read.
		if ej.State == jobCanceled || ej.State == jobStopped {
			unreportedIDs = append(unreportedIDs, ej.ID)
		} else {
			claimIDs = append(claimIDs, ej.ID)
		}
	}
	notices, err := s.claimUndeliveredAgentMessagesAs(ctx, q, is, claimIDs, false, reasonIssueResolved)
	if err != nil {
		return err
	}
	unsent, err := s.claimUndeliveredAgentMessagesAs(ctx, q, is, unreportedIDs, true, reasonIssueResolved)
	if err != nil {
		return err
	}
	s.deliverUndeliveredAgentMessagesAfterCommit(ctx, q, append(notices, unsent...))
	return s.tellUnreadCommentsOf(ctx, q, is, a.UserID, "")
}

// claimUnreportedResolvedMessages claims unread agent_message inputs and unread comments left
// on ended jobs of resolved issues (or jobs canceled because their issue was resolved) whose
// runner never reported within resolvedReportGrace, or no longer exists. It looks from the
// unread inputs and the jobs made for a comment that nobody looked at, which are few, not from
// all ended jobs.
func (s *Service) claimUnreportedResolvedMessages(ctx context.Context, now time.Time) error {
	var cands []struct {
		ID        string  `db:"id"`
		IssueID   string  `db:"issue_id"`
		ProjectID string  `db:"project_id"`
		RunnerID  *string `db:"runner_id"`
	}
	// What was sent on a job that ended long before the resolve is news to its sender only
	// now, so the day counts from whichever came later. What lay on resolved issues before
	// an upgrade was marked handled by the migration.
	oldest := s.clock().Add(-unreportedMessageMaxAge).UnixMilli()
	// Each part of the UNION has its partial index, whose condition it repeats word for word.
	// CROSS JOIN makes SQLite start there; PostgreSQL chooses by cost.
	if err := s.DB.Q().Select(ctx, &cands, `SELECT j.id, j.issue_id, j.project_id, j.runner_id
		FROM (SELECT job_id FROM agent_job_inputs WHERE delivered_at IS NULL AND kind = 'agent_message' AND sent_at IS NOT NULL
			UNION SELECT job_id FROM agent_job_inputs WHERE delivered_at IS NULL AND kind = 'agent_message' AND sent_at IS NULL
			UNION SELECT job_id FROM agent_job_inputs WHERE delivered_at IS NULL AND kind IN ('comment', 'mentioned')
			UNION SELECT id FROM agent_jobs WHERE comment_settled_at IS NULL AND first_started_at IS NULL AND started_by IS NOT NULL
				AND reason IN ('comment', 'mentioned')) u
		CROSS JOIN agent_jobs j
		CROSS JOIN issues iss
		LEFT JOIN runners r ON r.id = j.runner_id
		WHERE j.id = u.job_id AND iss.id = j.issue_id
			AND j.state IN ('canceled', 'done', 'failed', 'stopped')
			AND j.talk_id IS NULL
			AND (iss.resolved_at IS NOT NULL OR (j.state = 'canceled' AND j.detail = ?))
			AND (j.ended_at >= ? OR iss.resolved_at >= ?)
			AND (r.id IS NULL OR j.ended_at <= ?)
		ORDER BY j.id LIMIT ?`, jobCanceledResolvedDetail,
		oldest, oldest, now.Add(-resolvedReportGrace).UnixMilli(), maxUndeliveredSweepBatch); err != nil {
		return err
	}
	var firstErr error
	for _, c := range cands {
		err := s.DB.Tx(ctx, func(q *store.Q) error {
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
			if !oneOf(j.State, jobCanceled, jobDone, jobFailed, jobStopped) {
				return nil
			}
			if j.State == jobCanceled && j.Detail == jobCanceledResolvedDetail {
				return s.claimCanceledResolvedJobMessages(ctx, q, j)
			}
			return s.claimIfIssueResolved(ctx, q, j)
		})
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) resolveUndeliveredReason(ctx context.Context, q *store.Q, is Issue) (reason, newAgentID string, err error) {
	if is.ResolvedAt != nil {
		return reasonIssueResolved, "", nil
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
// persists owed notices in undelivered_agent_message_notices within the same transaction.
// When skipSent is true, inputs already returned to a runner (sent_at IS NOT NULL) are left
// for its acknowledgement or /end report.
func (s *Service) claimUndeliveredAgentMessages(ctx context.Context, q *store.Q, is Issue, fromJobIDs []string, skipSent bool) ([]string, error) {
	return s.claimUndeliveredAgentMessagesAs(ctx, q, is, fromJobIDs, skipSent, "")
}

// claimUndeliveredAgentMessagesAs is claimUndeliveredAgentMessages with a reason that
// stands for the one read from the issue as it is now; an empty one reads it.
func (s *Service) claimUndeliveredAgentMessagesAs(ctx context.Context, q *store.Q, is Issue, fromJobIDs []string, skipSent bool, reason string) ([]string, error) {
	if len(fromJobIDs) == 0 {
		return nil, nil
	}
	var f filter
	f.in("i.job_id", fromJobIDs)
	f.add("i.delivered_at IS NULL")
	if skipSent {
		f.add("i.sent_at IS NULL")
	}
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
	var newAgentID string
	if reason == "" {
		var err error
		reason, newAgentID, err = s.resolveUndeliveredReason(ctx, q, is)
		if err != nil {
			return nil, err
		}
	}
	now := s.clock().UnixMilli()
	var inputIDs []string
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
		if err := q.Exec(ctx, `INSERT INTO undelivered_agent_message_notices (input_id, issue_id, old_agent_id, new_agent_id, sender_id, from_issue_id, from_issue, reason, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (input_id) DO NOTHING`,
			r.ID, is.ID, optional(r.OldAgentID), optional(newAgentID), *r.AuthorID, meta.FromIssueID, meta.FromIssue, reason, now); err != nil {
			return nil, err
		}
		inputIDs = append(inputIDs, r.ID)
	}
	return inputIDs, nil
}

func (s *Service) deliverUndeliveredAgentMessagesAfterCommit(ctx context.Context, q *store.Q, inputIDs []string) {
	if len(inputIDs) == 0 {
		return
	}
	ids := slices.Clone(inputIDs)
	baseCtx := context.WithoutCancel(ctx)
	q.AfterCommit(func() {
		dCtx, cancel := context.WithTimeout(baseCtx, undeliveredNoticeTimeout)
		defer cancel()
		if err := s.deliverUndeliveredAgentMessages(dCtx, ids); err != nil {
			s.Log.Warn("failed to deliver undelivered agent message notice", "err", err)
		}
	})
}

// SweepUndeliveredAgentMessages is the one catch-up for agent messages, each exactly once:
// it delivers every owed notice left unsent after a disconnect, crash, or transient database
// error, and claims what no runner reported: on resolved issues after resolvedReportGrace,
// and what was sent to a job canceled by a handover after undeliveredSentGrace.
func (s *Service) SweepUndeliveredAgentMessages(ctx context.Context, now time.Time) error {
	resolvedErr := s.claimUnreportedResolvedMessages(ctx, now)
	var ids []string
	if err := s.DB.Q().Select(ctx, &ids, `SELECT input_id FROM undelivered_agent_message_notices
		WHERE delivered_at IS NULL ORDER BY created_at, input_id LIMIT ?`, maxUndeliveredSweepBatch); err != nil {
		return errors.Join(resolvedErr, err)
	}
	deliverErr := s.deliverUndeliveredAgentMessages(ctx, ids)
	return errors.Join(resolvedErr, deliverErr, s.sweepCanceledSentAgentMessages(ctx, now))
}

func (s *Service) sweepCanceledSentAgentMessages(ctx context.Context, now time.Time) error {
	cutoff := now.Add(-undeliveredSentGrace).UnixMilli()
	var jobIDs []string
	if err := s.DB.Q().Select(ctx, &jobIDs, `SELECT j.id
		FROM agent_job_inputs inp
		JOIN agent_jobs j ON j.id = inp.job_id
		JOIN issues iss ON iss.id = j.issue_id
		LEFT JOIN users au ON au.id = iss.assignee_id
		LEFT JOIN users ju ON ju.id = j.agent_id
		WHERE inp.delivered_at IS NULL
			AND inp.sent_at IS NOT NULL
			AND inp.kind = 'agent_message'
			AND j.state = 'canceled'
			AND j.detail IN (?, ?)
			AND j.agent_id IS NOT NULL
			AND j.issue_id IS NOT NULL
			AND j.talk_id IS NULL
			AND j.reason NOT IN (?, ?)
			AND j.ended_at IS NOT NULL
			AND j.ended_at <= ?
			AND iss.deleted_at IS NULL
			AND iss.resolved_at IS NULL
			AND (iss.assignee_id IS NULL OR COALESCE(au.program_of, au.id) <> COALESCE(ju.program_of, ju.id))
			AND COALESCE(iss.agent_state, '') NOT IN (?, ?)
		GROUP BY j.id, j.ended_at
		ORDER BY j.ended_at, j.id
		LIMIT ?`,
		jobCanceledNoHolderDetail, jobCanceledReassignedDetail,
		jobReasonReview, jobReasonMerge,
		cutoff,
		agentNeedsApproval, agentStopped,
		maxUndeliveredSweepBatch); err != nil || len(jobIDs) == 0 {
		return err
	}
	var firstErr error
	for _, jobID := range jobIDs {
		err := s.DB.Tx(ctx, func(q *store.Q) error {
			var ref struct {
				IssueID   *string `db:"issue_id"`
				ProjectID string  `db:"project_id"`
				RunnerID  *string `db:"runner_id"`
			}
			if err := q.Get(ctx, &ref, `SELECT issue_id, project_id, runner_id FROM agent_jobs WHERE id = ?`, jobID); store.NotFound(err) {
				return nil
			} else if err != nil {
				return err
			}
			if ref.IssueID == nil {
				return nil
			}
			var wsID string
			if err := q.Get(ctx, &wsID, `SELECT workspace_id FROM projects WHERE id = ?`, ref.ProjectID); store.NotFound(err) {
				return nil
			} else if err != nil {
				return err
			}
			if err := q.Share(ctx, "workspaces", wsID); err != nil {
				return err
			}
			if err := q.Lock(ctx, "issues", *ref.IssueID); err != nil {
				return err
			}
			if ref.RunnerID != nil && *ref.RunnerID != "" {
				if err := q.Share(ctx, "runners", *ref.RunnerID); err != nil {
					return err
				}
			}
			if err := q.Lock(ctx, "agent_jobs", jobID); err != nil {
				return err
			}
			j, err := loadJob(ctx, q, jobID)
			if store.NotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if j.State != jobCanceled || !oneOf(j.Detail, jobCanceledNoHolderDetail, jobCanceledReassignedDetail) ||
				j.AgentID == nil || j.IssueID == nil || j.TalkID != nil || oneOf(j.Reason, jobReasonReview, jobReasonMerge) ||
				j.EndedAt == nil || *j.EndedAt > cutoff {
				return nil
			}
			var stillUnread bool
			if err := q.Get(ctx, &stillUnread, `SELECT EXISTS (SELECT 1 FROM agent_job_inputs
				WHERE job_id = ? AND delivered_at IS NULL AND sent_at IS NOT NULL AND kind = 'agent_message')`, j.ID); err != nil || !stillUnread {
				return err
			}
			_, err = s.deliverIfLostByHandover(ctx, q, j, true)
			return err
		})
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) deliverUndeliveredAgentMessages(ctx context.Context, inputIDs []string) error {
	var firstErr error
	for _, id := range inputIDs {
		err := s.deliverOneUndeliveredAgentMessage(ctx, id)
		if errors.Is(err, errRetryUndelivered) {
			err = s.deliverOneUndeliveredAgentMessage(ctx, id)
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
	case reasonIssueResolved:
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

func (s *Service) deliverOneUndeliveredAgentMessage(ctx context.Context, inputID string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var n undeliveredAgentMsg
		if err := q.Get(ctx, &n, `SELECT input_id, issue_id, old_agent_id, new_agent_id, sender_id, from_issue_id, from_issue, reason
			FROM undelivered_agent_message_notices WHERE input_id = ? AND delivered_at IS NULL`, inputID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		claimNotice := func() (bool, error) {
			updated, err := q.ExecN(ctx, `UPDATE undelivered_agent_message_notices SET delivered_at = ? WHERE input_id = ? AND delivered_at IS NULL`, now, n.InputID)
			return updated > 0, err
		}
		var sender struct {
			ID         string `db:"id"`
			Kind       string `db:"kind"`
			AgentType  string `db:"agent_type"`
			DisabledAt *int64 `db:"disabled_at"`
		}
		if err := q.Get(ctx, &sender, `SELECT id, kind, agent_type, disabled_at FROM users WHERE id = ?`, n.SenderID); store.NotFound(err) {
			_, cErr := claimNotice()
			return cErr
		} else if err != nil {
			return err
		}
		if sender.Kind != "agent" || sender.DisabledAt != nil {
			_, cErr := claimNotice()
			return cErr
		}
		senderMain, err := mainAgent(ctx, q, sender.ID)
		if err != nil {
			return err
		}
		is, err := loadIssue(ctx, q, n.IssueID)
		if store.NotFound(err) {
			_, cErr := claimNotice()
			return cErr
		}
		if err != nil {
			return err
		}
		var p Project
		if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
			_, cErr := claimNotice()
			return cErr
		} else if err != nil {
			return err
		}
		if lvl, err := agentProjectLevel(ctx, q, senderMain, p.ID); err != nil {
			return err
		} else if lvl < canRead {
			_, cErr := claimNotice()
			return cErr
		}
		issueKey := fmt.Sprintf("%s-%d", p.Key, is.Number)
		body := formatUndeliveredAgentMessage(issueKey, loadDisplayName(ctx, q, deref(n.OldAgentID)), loadDisplayName(ctx, q, deref(n.NewAgentID)), n.Reason)
		groupKey := "undelivered:" + n.InputID

		recordNotice := func(tellSender bool) error {
			ev := issueEvent(p, is.ID, "agent.message_undelivered").changed(n.Reason, n.OldAgentID, optional(senderMain))
			ev.Ref = n.InputID
			if tellSender {
				ev.Tell = []string{senderMain}
			} else {
				ev.Quiet = true
			}
			return s.record(ctx, q, systemActor, ev)
		}

		if sender.AgentType == agentProgram {
			ok, err := claimNotice()
			if err != nil || !ok {
				return err
			}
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
				} else if err == nil && senderProj.WorkspaceID == p.WorkspaceID {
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
							ok, err := claimNotice()
							if err != nil || !ok {
								return err
							}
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
								ok, err := claimNotice()
								if err != nil || !ok {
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

		ok, err := claimNotice()
		if err != nil || !ok {
			return err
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

// earlierHandoverJobIDs returns canceled or ended non-review/non-merge jobs of earlier
// assignees of issueID that still hold unread movable inputs.
func earlierHandoverJobIDs(ctx context.Context, q *store.Q, issueID string, excludeAgentID *string, excludeJobID string) ([]string, error) {
	cands, err := endedJobsWithUnreadInputs(ctx, q, issueID, false, false, movableHandoverInputKinds)
	if err != nil {
		return nil, err
	}
	var fromIDs []string
	for _, c := range cands {
		if c.ID == excludeJobID || c.AgentID == nil || *c.AgentID == "" {
			continue
		}
		if excludeAgentID != nil && *excludeAgentID != "" {
			isTarget, err := sameAgent(ctx, q, *c.AgentID, *excludeAgentID)
			if err != nil {
				return nil, err
			}
			if isTarget {
				continue
			}
		}
		lost, err := lostIssueByHandover(ctx, q, issueID, *c.AgentID, c.ID)
		if err != nil {
			return nil, err
		}
		if lost {
			fromIDs = append(fromIDs, c.ID)
		}
	}
	return fromIDs, nil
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
	fromIDs, err := earlierHandoverJobIDs(ctx, q, is.ID, target.AgentID, target.ID)
	if err != nil || len(fromIDs) == 0 {
		return false, err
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

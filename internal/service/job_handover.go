package service

import (
	"context"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

const jobCanceledReassignedDetail = "Given to somebody else"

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

// handoverAndAssign cancels waiting jobs of prevAssignee, runs assignAgent, and either
// moves unread messages to the new agent's open job or posts unread messages from people
// and pull-request comments onto the issue when handing over to a person or nobody.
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
			}
		}
		return s.assignAgent(ctx, q, a, p, is)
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
		_, err := s.moveReassignedInputs(ctx, q, p, &issueCopy, fromIDs)
		return err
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
			_, err := s.moveReassignedInputs(ctx, q, p, &is, fromJobIDs)
			return err
		}
	}
	return s.postUnreceivedInputsToIssue(ctx, q, p, is, fromJobIDs)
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
	var cands []struct {
		ID      string `db:"id"`
		AgentID string `db:"agent_id"`
	}
	if err := q.Select(ctx, &cands, `SELECT j.id, j.agent_id FROM agent_jobs j
		WHERE j.issue_id = ? AND j.talk_id IS NULL AND j.reason NOT IN (?, ?) AND j.id <> ? AND j.agent_id IS NOT NULL
			AND j.state IN ('canceled', 'done', 'failed', 'stopped')
			AND EXISTS (SELECT 1 FROM agent_job_inputs i WHERE i.job_id = j.id AND i.delivered_at IS NULL AND i.kind IN ('message', 'agent_message', 'pr_comment'))
		ORDER BY j.id`, is.ID, jobReasonReview, jobReasonMerge, target.ID); err != nil {
		return false, err
	}
	var fromIDs []string
	for _, c := range cands {
		isTarget, err := sameAgent(ctx, q, c.AgentID, *target.AgentID)
		if err != nil {
			return false, err
		}
		if isTarget {
			continue
		}
		lost, err := lostIssueByHandover(ctx, q, is.ID, c.AgentID, c.ID)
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

package service

import (
	"context"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	// reviewRetryNote is in the prompt of the second review of a commit. A job that carries it is never
	// followed by a third one.
	reviewRetryNote = "The previous review of this commit ended without a verdict, and no further one follows this one. Call review_task with ok or changes before you stop. If you cannot judge it, say why in a comment: the team lead or a project manager then hears of this commit."
	reviewNoVerdict = "no_verdict"
	// owedAnswerMessage is what the history and the review note say while a review waits for a question.
	owedAnswerMessage = "The review of this commit ended without a verdict; it starts again once the open question is answered, withdrawn or closed"
)

// followReviewWithoutVerdict follows a review job that ended as done without a verdict on a commit that is
// still the head of an open pull request. The first such end of a commit starts the review once more, after
// an open question is closed if one is in the way. After that the lead of the author, or else the project
// managers, hear of it.
func (s *Service) followReviewWithoutVerdict(ctx context.Context, q *store.Q, j AgentJob, detail string) error {
	if j.Reason != jobReasonReview || j.IssueID == nil || j.AgentID == nil || j.TalkID != nil || j.HeadSHA == "" {
		return nil
	}
	is, err := loadIssue(ctx, q, *j.IssueID)
	if store.NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil || oneOf(deref(is.AgentState), agentStopped, agentNeedsApproval) {
		return nil
	}
	var p Project
	if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if p.ArchivedAt != nil || !p.AgentsRun || p.AgentsReviewerID == nil || *p.AgentsReviewerID == "" {
		return nil
	}
	// The reviewer may have been changed while the job ran: the new one takes the second review.
	reviewerMain, err := mainAgent(ctx, q, *p.AgentsReviewerID)
	if err != nil {
		return err
	}
	curSt, err := loadStatus(ctx, q, p.ID, is.StatusID)
	if err != nil || !isReviewStatus(curSt) {
		return err
	}
	since, err := reviewResetAt(ctx, q, is.ID)
	if err != nil {
		return err
	}
	var judged bool
	if err := q.Get(ctx, &judged, `SELECT EXISTS (SELECT 1 FROM issue_reviews
		WHERE issue_id = ? AND (job_id = ? OR (head_sha = ? AND created_at >= ?)))`, is.ID, j.ID, j.HeadSHA, since); err != nil || judged {
		return err
	}
	var pulls []struct {
		RepoID string  `db:"repo_id"`
		Number int64   `db:"number"`
		Head   *string `db:"head"`
		Branch *string `db:"branch"`
	}
	if err := q.Select(ctx, &pulls, `SELECT gc.repo_id, gc.number, gc.head, gc.branch
		FROM git_change_issues ci JOIN git_changes gc ON gc.id = ci.change_id
		WHERE ci.issue_id = ? AND NOT ci.removed AND NOT gc.fork AND gc.number IS NOT NULL AND gc.state IN ('open', 'draft')
		ORDER BY gc.changed_at DESC, gc.id DESC`, is.ID); err != nil || len(pulls) == 0 {
		return err
	}
	at := -1
	for i := range pulls {
		if deref(pulls[i].Head) == j.HeadSHA {
			at = i
			break
		}
	}
	if at < 0 {
		// The commit moved on while the reviewer ran: green checks on the new one start its review.
		return s.askGitRepo(ctx, q, pulls[0].RepoID, false)
	}
	pr := pulls[at]
	authorMain, worked, err := authorOfIssueWork(ctx, q, is, j.HeadSHA)
	if err != nil {
		return err
	}
	rounds, err := reviewRoundsSince(ctx, q, is.ID)
	if err != nil {
		return err
	}
	if rounds >= p.AgentsReviewRounds {
		return s.waitForReviewPerson(ctx, q, p, is, authorMain, reviewLimitMessage(rounds, p.AgentsReviewRounds))
	}
	// The count catches a second review that was owed first and so does not carry the note. A restart by a
	// person does not reset it: a commit is reviewed twice without a verdict at most before somebody hears.
	var silentBefore bool
	if err := q.Get(ctx, &silentBefore, `SELECT EXISTS (SELECT 1 FROM agent_jobs r
		WHERE r.issue_id = ? AND r.id <> ? AND r.reason = ? AND r.state = 'done' AND r.head_sha = ?
			AND NOT EXISTS (SELECT 1 FROM issue_reviews ir WHERE ir.job_id = r.id))`,
		is.ID, j.ID, jobReasonReview, j.HeadSHA); err != nil {
		return err
	}
	own := reviewerMain == authorMain || slices.Contains(worked, reviewerMain)
	questionOpen, err := questionHoldsReview(ctx, q, is.ID, reviewerMain, j.ID)
	if err != nil {
		return err
	}
	if !own && !silentBefore && !strings.Contains(j.PromptExtra, reviewRetryNote) {
		if questionOpen {
			return s.oweReview(ctx, q, p, is, reviewerMain, "", owedAnswerMessage)
		}
		jobID, _, err := s.startAgentReview(ctx, q, p, is, authorMain, reviewerMain, pr.RepoID, pr.Number, j.HeadSHA, deref(pr.Branch),
			"The reviewer agent cannot start with current permissions; a manager needs to review it", "Ready for review", "")
		if err != nil || jobID == "" {
			return err
		}
		return q.Exec(ctx, `UPDATE agent_jobs SET prompt_extra = ? WHERE id = ?`, reviewRetryNote, jobID)
	}

	subCause, msg := reviewNoVerdict, "The review ended twice without a verdict, so no further one starts for this commit"
	if own {
		subCause, msg = "authored", "The configured reviewer authored this work; a manager needs to review it"
	} else {
		if questionOpen {
			msg += ". A question on the issue is still open"
		}
		if detail != "" && detail != emptyDoneDetailText {
			msg += ". The last run said: " + cutRunes(detail, 100)
		}
	}
	stuck := authorMain
	if stuck == "" && is.AssigneeID != nil {
		if stuck, err = mainAgent(ctx, q, *is.AssigneeID); err != nil {
			return err
		}
	}
	causeKey, err := reviewUnavailableCauseKey(ctx, q, is.ID, pr.RepoID, pr.Number, j.HeadSHA, subCause)
	if err != nil {
		return err
	}
	// Nothing owed for this commit starts once somebody has heard.
	if err := clearAgentReviewWake(ctx, q, is.ID); err != nil {
		return err
	}
	// The lead hears of it also when the lead is the reviewer: it can still decide what happens next.
	deferred, err := s.deferStuckToLead(ctx, q, p, is, stuck, stuckCauseReviewUnavailable, causeKey, j.ID, subCause, msg)
	if err != nil {
		return err
	}
	if deferred {
		return s.recordReviewNeeded(ctx, q, p, is.ID, nil, msg)
	}
	managers, err := projectManagers(ctx, q, p.WorkspaceID, p.ID)
	if err != nil {
		return err
	}
	return s.notifyReviewNeeded(ctx, q, p, is.ID, managers, msg)
}

// questionHoldsReview reports whether a question stands in the way of another review: one that holds the
// issue, or one that the reviewer asked in or after the job that gave no verdict.
func questionHoldsReview(ctx context.Context, q *store.Q, issueID, reviewerMain, silentJobID string) (bool, error) {
	var open bool
	err := q.Get(ctx, &open, `SELECT EXISTS (SELECT 1 FROM questions WHERE issue_id = ? AND state = 'open'
		AND (holds OR (id > ? AND asked_by IN (SELECT id FROM users WHERE id = ? OR program_of = ?))))`,
		issueID, silentJobID, reviewerMain, reviewerMain)
	return open, err
}

// owedReviewWaits reports whether an owed review follows one of the commit that gave no verdict and still
// waits for a question. Reviews owed for another reason start as soon as the reviewer is free.
func owedReviewWaits(ctx context.Context, q *store.Q, issueID, reviewerMain, headSHA string) (bool, error) {
	var silentJobID string
	err := q.Get(ctx, &silentJobID, `SELECT r.id FROM agent_jobs r
		WHERE r.issue_id = ? AND r.reason = ? AND r.state = 'done' AND r.head_sha = ?
			AND NOT EXISTS (SELECT 1 FROM issue_reviews ir WHERE ir.job_id = r.id)
		ORDER BY r.id DESC LIMIT 1`, issueID, jobReasonReview, headSHA)
	if store.NotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return questionHoldsReview(ctx, q, issueID, reviewerMain, silentJobID)
}

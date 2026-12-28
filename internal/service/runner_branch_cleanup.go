package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	maxBranchDeleteTries    int64 = 5
	maxBranchDeletePerRound       = 50
	branchDeleteRetryBase         = 5 * time.Minute
)

func branchDeleteBackoff(tries int64) time.Duration {
	if tries <= 0 {
		return branchDeleteRetryBase
	}
	return min(branchDeleteRetryBase<<min(tries-1, 4), time.Hour)
}

func isRefMissing(err error) bool {
	if github.KindOf(err) == github.Gone {
		return true
	}
	var ge *github.Error
	return errors.As(err, &ge) && ge.Status == http.StatusUnprocessableEntity &&
		strings.Contains(strings.ToLower(ge.Message), "reference does not exist")
}

func (s *Service) askGitReposForIssue(ctx context.Context, q *store.Q, issueID string) error {
	var repoIDs []string
	if err := q.Select(ctx, &repoIDs, `SELECT DISTINCT repo_id FROM agent_jobs
		WHERE issue_id = ? AND repo_id IS NOT NULL AND branch <> '' AND branch_deleted_at IS NULL`, issueID); err != nil {
		return err
	}
	for _, repoID := range repoIDs {
		if err := s.askGitRepo(ctx, q, repoID, false); err != nil {
			return err
		}
	}
	return nil
}

type branchCleanupCandidate struct {
	IssueID string `db:"issue_id"`
	Branch  string `db:"branch"`
}

// deleteEndedBranches removes GitHub branches created by Kura once their pull
// request is merged or closed (or the issue is finished or in the trash with no
// pull request), provided no open job or stacked pull request still depends on
// them and GitHub's head still matches the last commit Kura pushed.
func (s *Service) deleteEndedBranches(ctx context.Context, v *gitVisit) error {
	if v.repo.AccountID == nil {
		return nil
	}
	defBranch := v.repo.branch()
	var cands []branchCleanupCandidate
	if err := s.DB.Q().Select(ctx, &cands, `SELECT DISTINCT j.issue_id, j.branch
		FROM agent_jobs j
		JOIN issues i ON i.id = j.issue_id
		WHERE j.repo_id = ? AND j.issue_id IS NOT NULL AND j.branch <> ''
			AND j.branch <> ? AND j.branch <> ?
			AND NOT EXISTS (
				SELECT 1 FROM agent_jobs d
				WHERE d.repo_id = j.repo_id AND d.issue_id = j.issue_id AND d.branch = j.branch
					AND d.branch_deleted_at IS NOT NULL
			)
			-- Those given up would else take the places of the ones that follow.
			AND (
				SELECT l.branch_delete_tries FROM agent_jobs l
				WHERE l.repo_id = j.repo_id AND l.issue_id = j.issue_id AND l.branch = j.branch
				ORDER BY l.id DESC LIMIT 1
			) < ?
			AND (
				j.pushed_head_sha <> ''
				OR EXISTS (
					SELECT 1 FROM agent_job_pushes ajp
					JOIN git_changes gc ON gc.repo_id = ajp.repo_id AND gc.number = ajp.pr_number
					WHERE ajp.repo_id = j.repo_id AND ajp.issue_id = j.issue_id
						AND NOT gc.fork AND gc.branch = j.branch
				)
				OR EXISTS (
					SELECT 1 FROM runner_worktree_actions wa, projects p
					WHERE p.id = i.project_id
						AND wa.action = 'push' AND wa.state = 'done'
						AND wa.runner_id = j.runner_id
						AND wa.branch = j.branch AND wa.head_sha <> ''
						AND (
							LOWER(p.key || '-' || i.number) = LOWER(wa.issue_key)
							OR EXISTS (SELECT 1 FROM project_keys pk WHERE pk.project_id = p.id AND LOWER(pk.key || '-' || i.number) = LOWER(wa.issue_key))
						)
				)
			)
			AND NOT EXISTS (
				SELECT 1 FROM agent_jobs active
				WHERE (active.repo_id IS NULL OR active.repo_id = j.repo_id)
					AND active.branch = j.branch
					AND active.state IN ('queued', 'waiting', 'running')
			)
			AND NOT EXISTS (
				SELECT 1 FROM git_changes base_gc
				WHERE base_gc.repo_id = j.repo_id
					AND base_gc.state IN ('open', 'draft') AND base_gc.base = j.branch
			)
			AND NOT EXISTS (
				SELECT 1 FROM agent_pulls base_ap
				JOIN git_changes base_gc ON base_gc.repo_id = base_ap.repo_id AND base_gc.number = base_ap.pr_number
				WHERE base_ap.repo_id = j.repo_id AND base_ap.base_branch = j.branch
					AND base_gc.state IN ('open', 'draft')
			)
			AND NOT EXISTS (
				SELECT 1 FROM agent_jobs base_j
				WHERE (base_j.repo_id IS NULL OR base_j.repo_id = j.repo_id)
					AND base_j.base_branch = j.branch
					AND base_j.state IN ('queued', 'waiting', 'running')
			)
			AND (
				(
					EXISTS (
						SELECT 1 FROM git_changes pg
						WHERE pg.repo_id = j.repo_id AND NOT pg.fork AND pg.branch = j.branch
					)
					AND NOT EXISTS (
						SELECT 1 FROM git_changes pg
						WHERE pg.repo_id = j.repo_id AND NOT pg.fork AND pg.branch = j.branch
							AND pg.state NOT IN ('merged', 'closed')
					)
				)
				OR (
					(i.resolved_at IS NOT NULL OR i.deleted_at IS NOT NULL)
					AND NOT EXISTS (
						SELECT 1 FROM git_changes pg
						WHERE pg.repo_id = j.repo_id AND NOT pg.fork AND pg.branch = j.branch
					)
				)
			)
		ORDER BY j.issue_id, j.branch
		LIMIT ?`, v.repo.ID, defBranch, v.repo.DefaultBranch, maxBranchDeleteTries, maxBranchDeletePerRound); err != nil || len(cands) == 0 {
		return err
	}

	now := s.clock().UnixMilli()
	var delClient *github.Client
	var tokenErr error
	tokenTried := false

	for _, cand := range cands {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var state struct {
			Tries  int64  `db:"branch_delete_tries"`
			NextAt *int64 `db:"branch_delete_next_at"`
		}
		if err := s.DB.Q().Get(ctx, &state, `SELECT branch_delete_tries, branch_delete_next_at
			FROM agent_jobs
			WHERE repo_id = ? AND issue_id = ? AND branch = ?
			ORDER BY id DESC LIMIT 1`, v.repo.ID, cand.IssueID, cand.Branch); err != nil {
			return err
		}
		if state.NextAt != nil && *state.NextAt > now {
			v.wakeAt(*state.NextAt)
			continue
		}

		lastPushed, allMerged, err := s.lastPushedBranchCommit(ctx, v.repo.ID, cand.IssueID, cand.Branch)
		if err != nil {
			s.Log.Warn("looking up last pushed commit for branch cleanup failed", "repo", v.repo.Name, "branch", cand.Branch, "err", err)
			continue
		}
		if lastPushed == "" {
			continue
		}

		remoteHead, _, err := v.client.Head(ctx, v.repo.Name, cand.Branch, "")
		if isRefMissing(err) {
			if err := s.markBranchDeleted(ctx, v, cand.IssueID, cand.Branch, "", false, now); err != nil {
				s.Log.Warn("saving already-deleted branch state failed", "repo", v.repo.Name, "branch", cand.Branch, "err", err)
			}
			continue
		}
		if err != nil {
			s.recordBranchDeleteRetry(ctx, v, cand.IssueID, cand.Branch, state.Tries, now, err)
			continue
		}
		if !strings.EqualFold(remoteHead, lastPushed) {
			// Somebody else pushed to this branch after Kura; leave it untouched.
			if err := s.stopBranchDelete(ctx, v.repo.ID, cand.IssueID, cand.Branch); err != nil {
				s.Log.Warn("recording skipped branch deletion failed", "repo", v.repo.Name, "branch", cand.Branch, "err", err)
			}
			continue
		}

		openPR, err := v.client.FindOpenPull(ctx, v.repo.Name, cand.Branch, "")
		if err != nil {
			s.recordBranchDeleteRetry(ctx, v, cand.IssueID, cand.Branch, state.Tries, now, err)
			continue
		}
		if openPR != nil {
			continue
		}

		commitsLost := false
		if !allMerged {
			cmp, err := v.client.CompareCommits(ctx, v.repo.Name, defBranch, lastPushed)
			if err != nil {
				s.recordBranchDeleteRetry(ctx, v, cand.IssueID, cand.Branch, state.Tries, now, err)
				continue
			}
			commitsLost = cmp.AheadBy > 0 || oneOf(cmp.Status, "ahead", "diverged")
		}

		if !tokenTried {
			tokenTried = true
			tok, err := s.mintRepoToken(ctx, v.repo, map[string]string{"contents": "write"})
			if err != nil {
				tokenErr = err
			} else {
				delClient = s.github().Token(tok)
			}
		}
		if tokenErr != nil {
			s.recordBranchDeleteRetry(ctx, v, cand.IssueID, cand.Branch, state.Tries, now, tokenErr)
			continue
		}

		err = delClient.DeleteBranch(ctx, v.repo.Name, cand.Branch)
		missing := isRefMissing(err)
		if err != nil && !missing {
			s.recordBranchDeleteRetry(ctx, v, cand.IssueID, cand.Branch, state.Tries, now, err)
			continue
		}
		if err := s.markBranchDeleted(ctx, v, cand.IssueID, cand.Branch, lastPushed, commitsLost && !missing, now); err != nil {
			s.Log.Warn("recording deleted branch failed", "repo", v.repo.Name, "branch", cand.Branch, "err", err)
		}
	}
	return nil
}

func (s *Service) lastPushedBranchCommit(ctx context.Context, repoID, issueID, branch string) (sha string, allMerged bool, err error) {
	q := s.DB.Q()
	var prs []struct {
		Number int64  `db:"number"`
		State  string `db:"state"`
	}
	if err := q.Select(ctx, &prs, `SELECT number, state FROM git_changes
		WHERE repo_id = ? AND NOT fork AND branch = ?`, repoID, branch); err != nil {
		return "", false, err
	}
	if len(prs) > 0 {
		allMerged = true
		for _, pr := range prs {
			if pr.State != github.Merged {
				allMerged = false
				break
			}
		}
	}

	var pushes []struct {
		HeadSHA   string  `db:"head_sha"`
		JobID     *string `db:"job_id"`
		CreatedAt int64   `db:"created_at"`
		PullHead  string  `db:"pull_head"`
	}
	if err := q.Select(ctx, &pushes, `SELECT ajp.head_sha, ajp.job_id, ajp.created_at, COALESCE(ap.head_sha, '') AS pull_head
		FROM agent_job_pushes ajp
		JOIN git_changes gc ON gc.repo_id = ajp.repo_id AND gc.number = ajp.pr_number
		LEFT JOIN agent_pulls ap ON ap.repo_id = ajp.repo_id AND ap.pr_number = ajp.pr_number
		WHERE ajp.repo_id = ? AND ajp.issue_id = ? AND NOT gc.fork AND gc.branch = ?
		ORDER BY ajp.created_at DESC, COALESCE(ajp.job_id, '') DESC, ajp.head_sha DESC`,
		repoID, issueID, branch); err != nil {
		return "", false, err
	}
	var pushSHA, pushJobID string
	var pushAt int64
	if len(pushes) > 0 {
		pushAt = pushes[0].CreatedAt
		pushSHA = pushes[0].HeadSHA
		pushJobID = deref(pushes[0].JobID)
		for _, p := range pushes {
			if p.CreatedAt != pushAt {
				break
			}
			// Prefer agent_pulls.head_sha when a push and a follow merge share the same timestamp.
			if p.PullHead != "" && strings.EqualFold(p.HeadSHA, p.PullHead) {
				pushSHA = p.HeadSHA
				pushJobID = deref(p.JobID)
				break
			}
		}
	}

	var job struct {
		ID            string `db:"id"`
		PushedHeadSHA string `db:"pushed_head_sha"`
		At            int64  `db:"at"`
	}
	jErr := q.Get(ctx, &job, `SELECT id, pushed_head_sha, COALESCE(ended_at, started_at, created_at) AS at
		FROM agent_jobs
		WHERE repo_id = ? AND issue_id = ? AND branch = ? AND pushed_head_sha <> ''
		ORDER BY id DESC LIMIT 1`, repoID, issueID, branch)
	if jErr != nil && !store.NotFound(jErr) {
		return "", false, jErr
	}
	jobSHA := ""
	if jErr == nil {
		jobSHA = job.PushedHeadSHA
	}

	var wt struct {
		ID        string `db:"id"`
		HeadSHA   string `db:"head_sha"`
		UpdatedAt int64  `db:"updated_at"`
	}
	wErr := q.Get(ctx, &wt, `SELECT wa.id, wa.head_sha, wa.updated_at
		FROM runner_worktree_actions wa
		JOIN issues i ON i.id = ?
		JOIN projects p ON p.id = i.project_id
		WHERE wa.action = 'push' AND wa.state = 'done'
			AND wa.branch <> '' AND wa.branch = ?
			AND wa.head_sha <> ''
			AND (
				LOWER(p.key || '-' || i.number) = LOWER(wa.issue_key)
				OR EXISTS (SELECT 1 FROM project_keys pk WHERE pk.project_id = p.id AND LOWER(pk.key || '-' || i.number) = LOWER(wa.issue_key))
			)
			AND EXISTS (
				SELECT 1 FROM agent_jobs j
				WHERE j.issue_id = i.id AND j.runner_id = wa.runner_id
					AND (j.repo_id IS NULL OR j.repo_id = ?)
					AND j.branch = wa.branch
			)
		ORDER BY wa.updated_at DESC, wa.id DESC LIMIT 1`, issueID, branch, repoID)
	if wErr != nil && !store.NotFound(wErr) {
		return "", false, wErr
	}
	wtSHA := ""
	if wErr == nil {
		wtSHA = wt.HeadSHA
	}

	bestSHA, bestID, bestAt := pushSHA, pushJobID, pushAt
	take := func(sha, id string, at int64) {
		if sha == "" {
			return
		}
		if bestSHA == "" || at > bestAt || (at == bestAt && bestID != "" && id > bestID) {
			bestSHA, bestID, bestAt = sha, id, at
		}
	}
	take(jobSHA, job.ID, job.At)
	take(wtSHA, wt.ID, wt.UpdatedAt)
	return bestSHA, allMerged, nil
}

func (s *Service) stopBranchDelete(ctx context.Context, repoID, issueID, branch string) error {
	return s.DB.Q().Exec(ctx, `UPDATE agent_jobs SET branch_delete_tries = ?, branch_delete_next_at = NULL
		WHERE repo_id = ? AND issue_id = ? AND branch = ? AND branch_deleted_at IS NULL`,
		maxBranchDeleteTries, repoID, issueID, branch)
}

func (s *Service) recordBranchDeleteRetry(ctx context.Context, v *gitVisit, issueID, branch string, prevTries, now int64, cause error) {
	tries := prevTries + 1
	if tries >= maxBranchDeleteTries {
		if err := s.DB.Q().Exec(ctx, `UPDATE agent_jobs SET branch_delete_tries = ?, branch_delete_next_at = NULL
			WHERE repo_id = ? AND issue_id = ? AND branch = ? AND branch_deleted_at IS NULL`,
			tries, v.repo.ID, issueID, branch); err != nil {
			s.Log.Warn("saving stopped branch deletion state failed", "repo", v.repo.Name, "branch", branch, "err", err)
		}
		s.Log.Warn("stopped trying to delete branch at GitHub after repeated failures", "repo", v.repo.Name, "branch", branch, "tries", tries, "err", cause)
		return
	}
	nextAt := now + branchDeleteBackoff(tries).Milliseconds()
	if err := s.DB.Q().Exec(ctx, `UPDATE agent_jobs SET branch_delete_tries = ?, branch_delete_next_at = ?
		WHERE repo_id = ? AND issue_id = ? AND branch = ? AND branch_deleted_at IS NULL`,
		tries, nextAt, v.repo.ID, issueID, branch); err != nil {
		s.Log.Warn("saving branch deletion retry failed", "repo", v.repo.Name, "branch", branch, "err", err)
		return
	}
	v.wakeAt(nextAt)
}

func (s *Service) markBranchDeleted(ctx context.Context, v *gitVisit, issueID, branch, lastSHA string, commitsLost bool, now int64) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Share(ctx, "workspaces", v.repo.WorkspaceID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "issues", issueID); err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `UPDATE agent_jobs SET branch_deleted_at = ?, branch_delete_next_at = NULL
			WHERE repo_id = ? AND issue_id = ? AND branch = ? AND branch_deleted_at IS NULL`,
			now, v.repo.ID, issueID, branch)
		if err != nil || n == 0 || !commitsLost || lastSHA == "" {
			return err
		}
		is, err := loadIssue(ctx, q, issueID)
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
		return s.record(ctx, q, systemActor, issueEvent(p, is.ID, "issue.branch_deleted").changed("branch", optional(branch), optional(lastSHA)))
	})
}

package service

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	worktreeActionLife   = time.Hour
	worktreeActionResend = 2 * time.Minute
)

// RunnerWorktreeAction records a confirmed owner action on an unpushed worktree.
type RunnerWorktreeAction struct {
	ID          string  `db:"id" json:"id"`
	RunnerID    string  `db:"runner_id" json:"runner_id"`
	IssueKey    string  `db:"issue_key" json:"issue_key"`
	Branch      string  `db:"branch" json:"branch"`
	Commits     int     `db:"commits" json:"commits"`
	Action      string  `db:"action" json:"action" enum:"discard,push"`
	State       string  `db:"state" json:"state" enum:"queued,sent,done,failed"`
	Detail      string  `db:"detail" json:"detail"`
	RequestedBy *string `db:"requested_by" json:"requested_by"`
	CreatedAt   int64   `db:"created_at" json:"created_at"`
	UpdatedAt   int64   `db:"updated_at" json:"updated_at"`
}

// RunnerWorktreeActionRef is delivered to the runner inside /runner/poll.
type RunnerWorktreeActionRef struct {
	ID       string `db:"id" json:"id"`
	IssueKey string `db:"issue_key" json:"issue_key"`
	Branch   string `db:"branch" json:"branch,omitempty"`
	Commits  int    `db:"commits" json:"commits,omitempty"`
	Action   string `db:"action" json:"action"`
}

// DiscardWorktreeInput confirms irreversible deletion of an unpushed worktree.
type DiscardWorktreeInput struct {
	ConfirmIssueKey string `json:"confirm_issue_key"`
	ConfirmCommits  int    `json:"confirm_commits"`
	Branch          string `json:"branch,omitempty" doc:"Branch of the worktree. Needed when the issue has more than one"`
}

// PushWorktreeInput names the worktree to push.
type PushWorktreeInput struct {
	Branch string `json:"branch,omitempty" doc:"Branch of the worktree. Needed when the issue has more than one"`
}

// RunnerWorktreeActionResultInput is posted by the runner when an action finishes.
type RunnerWorktreeActionResultInput struct {
	OK      bool   `json:"ok"`
	Detail  string `json:"detail,omitempty"`
	HeadSHA string `json:"head_sha,omitempty"`
}

// ListRunnerWorktreeActions returns recent worktree actions for a runner owned by a.
func (s *Service) ListRunnerWorktreeActions(ctx context.Context, a Actor, runnerID string) ([]RunnerWorktreeAction, error) {
	if a.UserID == "" {
		return nil, errSignIn
	}
	q := s.DB.Q()
	var owner string
	if err := q.Get(ctx, &owner, `SELECT user_id FROM runners WHERE id = ?`, runnerID); store.NotFound(err) || (err == nil && owner != a.UserID) {
		return nil, errNotFound
	} else if err != nil {
		return nil, err
	}
	out := []RunnerWorktreeAction{}
	err := q.Select(ctx, &out, `SELECT id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at
		FROM runner_worktree_actions WHERE runner_id = ? ORDER BY id DESC LIMIT 50`, runnerID)
	return out, err
}

func (s *Service) findRunnerUnpushed(ctx context.Context, q *store.Q, ownerID, runnerID, issueKey, branch string) (Runner, UnpushedWorktree, error) {
	r, err := s.loadRunner(ctx, q, runnerID)
	if err != nil {
		return r, UnpushedWorktree{}, err
	}
	if r.UserID != ownerID {
		return r, UnpushedWorktree{}, errNotFound
	}
	var found []UnpushedWorktree
	for _, u := range r.UnpushedWorktrees {
		if strings.EqualFold(u.IssueKey, issueKey) && (branch == "" || u.Branch == branch) {
			found = append(found, u)
		}
	}
	switch len(found) {
	case 0:
		return r, UnpushedWorktree{}, errNotFound
	case 1:
		return r, found[0], nil
	default:
		return r, UnpushedWorktree{}, invalid("This issue has more than one worktree; name the branch")
	}
}

func (s *Service) checkIssueNotRunningOnRunner(ctx context.Context, q *store.Q, runnerID, key string) error {
	var active int
	if err := q.Get(ctx, &active, `SELECT COUNT(*) FROM agent_jobs j
		JOIN issues i ON i.id = j.issue_id
		JOIN projects p ON p.id = i.project_id
		WHERE j.runner_id = ?
			AND (j.state = 'running' OR (j.state = 'queued' AND j.handed_at IS NOT NULL))
			AND (LOWER(p.key || '-' || i.number) = LOWER(?)
				OR EXISTS (SELECT 1 FROM project_keys pk WHERE pk.project_id = p.id AND LOWER(pk.key || '-' || i.number) = LOWER(?)))`,
		runnerID, key, key); err != nil {
		return err
	}
	if active > 0 {
		return fail(http.StatusConflict, "wrong_state", "A job for this issue is currently running on this runner")
	}
	return nil
}

// DiscardRunnerWorktree queues removal of an unpushed worktree after explicit confirmation.
func (s *Service) DiscardRunnerWorktree(ctx context.Context, a Actor, runnerID, issueKey string, in DiscardWorktreeInput) (RunnerWorktreeAction, error) {
	var out RunnerWorktreeAction
	if err := a.Person(); err != nil {
		return out, err
	}
	issueKey = strings.TrimSpace(issueKey)
	if issueKey == "" {
		return out, invalid("Issue key is required")
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "runners", runnerID); err != nil {
			return err
		}
		_, entry, err := s.findRunnerUnpushed(ctx, q, a.UserID, runnerID, issueKey, in.Branch)
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(in.ConfirmIssueKey), entry.IssueKey) || in.ConfirmCommits != entry.Commits {
			return invalid("Confirmation must match the issue key and number of unpushed commits")
		}
		if err := s.checkIssueNotRunningOnRunner(ctx, q, runnerID, entry.IssueKey); err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		id := store.NewID()
		if err := q.Insert(ctx, "runner_worktree_actions", "id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at",
			id, runnerID, entry.IssueKey, entry.Branch, entry.Commits, "discard", "queued", "", a.UserID, now, now); err != nil {
			return err
		}
		out = RunnerWorktreeAction{
			ID: id, RunnerID: runnerID, IssueKey: entry.IssueKey, Branch: entry.Branch, Commits: entry.Commits, Action: "discard",
			State: "queued", RequestedBy: &a.UserID, CreatedAt: now, UpdatedAt: now,
		}
		s.wakeRunners(q, runnerID)
		return s.audit(ctx, q, a, "runner.worktree_discard", "runner", runnerID, map[string]any{"issue_key": entry.IssueKey, "commits": entry.Commits})
	})
	return out, err
}

// PushRunnerWorktree queues pushing committed local work when project rights allow it.
func (s *Service) PushRunnerWorktree(ctx context.Context, a Actor, runnerID, issueKey string, in PushWorktreeInput) (RunnerWorktreeAction, error) {
	var out RunnerWorktreeAction
	if err := a.Person(); err != nil {
		return out, err
	}
	issueKey = strings.TrimSpace(issueKey)
	if issueKey == "" {
		return out, invalid("Issue key is required")
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		_, acc, err := s.issue(ctx, q, a, issueKey, canWrite)
		if err != nil {
			return err
		}
		if acc.Project.AgentsRights == rightsLocal {
			return fail(http.StatusForbidden, "forbidden", "This project only allows local changes; pushing is disabled")
		}
		if err := q.Lock(ctx, "runners", runnerID); err != nil {
			return err
		}
		_, entry, err := s.findRunnerUnpushed(ctx, q, a.UserID, runnerID, issueKey, in.Branch)
		if err != nil {
			return err
		}
		if err := s.checkIssueNotRunningOnRunner(ctx, q, runnerID, entry.IssueKey); err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		id := store.NewID()
		if err := q.Insert(ctx, "runner_worktree_actions", "id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at",
			id, runnerID, entry.IssueKey, entry.Branch, entry.Commits, "push", "queued", "", a.UserID, now, now); err != nil {
			return err
		}
		out = RunnerWorktreeAction{
			ID: id, RunnerID: runnerID, IssueKey: entry.IssueKey, Branch: entry.Branch, Commits: entry.Commits, Action: "push",
			State: "queued", RequestedBy: &a.UserID, CreatedAt: now, UpdatedAt: now,
		}
		s.wakeRunners(q, runnerID)
		return s.audit(ctx, q, a, "runner.worktree_push", "runner", runnerID, map[string]any{"issue_key": entry.IssueKey, "commits": entry.Commits})
	})
	return out, err
}

func issueHasDrainJob(ctx context.Context, q *store.Q, runnerID, drainInstance, issueKey, branch string) (bool, error) {
	if drainInstance == "" {
		return false, nil
	}
	var busy bool
	err := q.Get(ctx, &busy, `SELECT EXISTS (
		SELECT 1 FROM agent_jobs j
		LEFT JOIN issues i ON i.id = j.issue_id
		LEFT JOIN projects p ON p.id = i.project_id
		WHERE j.runner_id = ? AND j.instance = ?
			AND (
				(? <> '' AND j.branch = ?)
				OR (? <> '' AND i.id IS NOT NULL AND (
					LOWER(p.key || '-' || i.number) = LOWER(?)
					OR EXISTS (SELECT 1 FROM project_keys pk WHERE pk.project_id = p.id AND LOWER(pk.key || '-' || i.number) = LOWER(?))
				))
			)
	)`, runnerID, drainInstance, branch, branch, issueKey, issueKey, issueKey)
	return busy, err
}

func releaseHeldWorktreeActions(ctx context.Context, q *store.Q, runnerID string, j AgentJob, now int64) error {
	if j.IssueID == nil && j.Branch == "" {
		return nil
	}
	if j.IssueID == nil {
		return q.Exec(ctx, `UPDATE runner_worktree_actions SET drain_held_at = ?
			WHERE runner_id = ? AND state IN ('queued', 'sent') AND branch = ?
				AND created_at <= ? AND (drain_held_at IS NULL OR drain_held_at < ?)`,
			now, runnerID, j.Branch, now, now)
	}
	return q.Exec(ctx, `UPDATE runner_worktree_actions SET drain_held_at = ?
		WHERE runner_id = ? AND state IN ('queued', 'sent')
			AND created_at <= ? AND (drain_held_at IS NULL OR drain_held_at < ?)
			AND ((? <> '' AND branch = ?)
				OR EXISTS (
					SELECT 1 FROM issues i
					JOIN projects p ON p.id = i.project_id
					WHERE i.id = ? AND (
						LOWER(p.key || '-' || i.number) = LOWER(runner_worktree_actions.issue_key)
						OR EXISTS (SELECT 1 FROM project_keys pk WHERE pk.project_id = p.id AND LOWER(pk.key || '-' || i.number) = LOWER(runner_worktree_actions.issue_key))
					)
				))`,
		now, runnerID, now, now, j.Branch, j.Branch, *j.IssueID)
}

func releaseHeldActionsForJob(ctx context.Context, q *store.Q, runnerID string, j AgentJob, now int64) error {
	if runnerID == "" {
		return nil
	}
	if err := releaseHeldWorktreeActions(ctx, q, runnerID, j, now); err != nil {
		return err
	}
	return releaseHeldGitActions(ctx, q, runnerID, j, now)
}

// claimWorktreeActions hands out waiting actions, and again those that nothing was heard of.
// An action that no runner took within an hour ends, so that it does not surprise anybody later.
// Actions on a copy held by a job of the finishing process wait without expiring, and get a fresh
// hour once that job ends.
func claimWorktreeActions(ctx context.Context, q *store.Q, runnerID, drainInstance string, now int64) ([]RunnerWorktreeActionRef, error) {
	var open bool
	if err := q.Get(ctx, &open, `SELECT EXISTS (SELECT 1 FROM runner_worktree_actions WHERE runner_id = ? AND state IN ('queued', 'sent'))`, runnerID); err != nil || !open {
		return nil, err
	}
	var expired []struct {
		ID       string `db:"id"`
		IssueKey string `db:"issue_key"`
		Branch   string `db:"branch"`
	}
	if err := q.Select(ctx, &expired, `SELECT id, issue_key, branch FROM runner_worktree_actions
		WHERE runner_id = ? AND state IN ('queued', 'sent') AND COALESCE(drain_held_at, created_at) < ? ORDER BY id`,
		runnerID, now-worktreeActionLife.Milliseconds()); err != nil {
		return nil, err
	}
	for _, row := range expired {
		busy, err := issueHasDrainJob(ctx, q, runnerID, drainInstance, row.IssueKey, row.Branch)
		if err != nil {
			return nil, err
		}
		if busy {
			if err := q.Exec(ctx, `UPDATE runner_worktree_actions SET drain_held_at = ?
				WHERE id = ? AND (drain_held_at IS NULL OR drain_held_at < ?)`, now, row.ID, now); err != nil {
				return nil, err
			}
			continue
		}
		if err := q.Exec(ctx, `UPDATE runner_worktree_actions SET state = 'failed', detail = 'The runner did not answer in time', updated_at = ?
			WHERE id = ? AND state IN ('queued', 'sent')`, now, row.ID); err != nil {
			return nil, err
		}
	}
	var rows []RunnerWorktreeActionRef
	if err := q.Select(ctx, &rows, `SELECT id, issue_key, branch, commits, action FROM runner_worktree_actions
		WHERE runner_id = ? AND (state = 'queued' OR (state = 'sent' AND updated_at < ?)) ORDER BY id LIMIT 20`,
		runnerID, now-worktreeActionResend.Milliseconds()); err != nil {
		return nil, err
	}
	out := make([]RunnerWorktreeActionRef, 0, len(rows))
	for _, row := range rows {
		busy, err := issueHasDrainJob(ctx, q, runnerID, drainInstance, row.IssueKey, row.Branch)
		if err != nil {
			return nil, err
		}
		if busy {
			if err := q.Exec(ctx, `UPDATE runner_worktree_actions SET drain_held_at = ?
				WHERE id = ? AND (drain_held_at IS NULL OR drain_held_at < ?)`, now, row.ID, now); err != nil {
				return nil, err
			}
			continue
		}
		if err := markWorktreeActionRelayed(ctx, q, row.ID); err != nil {
			return nil, err
		}
		if err := q.Exec(ctx, `UPDATE runner_worktree_actions SET state = 'sent', updated_at = ? WHERE id = ?`, now, row.ID); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// RunnerWorktreeGitTokenInput is posted to /runner/worktrees/{id}/git.
type RunnerWorktreeGitTokenInput struct {
	// ThroughServer says that the runner pushes through the server.
	ThroughServer bool `json:"through_server,omitempty"`
	// Repo is the repository of the worktree, as owner/name. It is needed with ThroughServer.
	Repo string `json:"repo,omitempty"`
}

// worktreeRepo names the repository of a worktree, by name or by ID. Without either it is
// that of the newest job of the issue.
type worktreeRepo struct{ name, id string }

var errWorktreeRepo = fail(http.StatusConflict, "repo_mismatch",
	"The worktree belongs to a repository where this issue has no such branch; nothing was pushed")

// RunnerWorktreeGitToken answers a runner that is about to push for a queued/sent push
// action: where to push, or for work of an older server a token that can write.
func (s *Service) RunnerWorktreeGitToken(ctx context.Context, ra RunnerActor, actionID string, in RunnerWorktreeGitTokenInput) (RunnerGitTokenOutput, error) {
	if in.ThroughServer && in.Repo == "" {
		return RunnerGitTokenOutput{}, invalid("repo must name the repository of the worktree")
	}
	// A token that writes is for the repository of the newest job, and GitHub refuses it
	// for the push of a worktree of another one.
	var of worktreeRepo
	if in.ThroughServer {
		of.name = in.Repo
	}
	target, _, err := s.worktreeGit(ctx, ra, actionID, of)
	if err != nil {
		return RunnerGitTokenOutput{}, err
	}
	work := PushWork{Kind: PushWorktree, ID: actionID}
	if in.ThroughServer {
		work.Repo = target.RepoID
		out, err := s.pushThroughServer(ctx, ra, work, target)
		// The runner compares it with its worktree before it pushes.
		out.Repo = target.RepoName
		return out, err
	}
	if err := s.mayHoldWriteToken(ctx, work); err != nil {
		return RunnerGitTokenOutput{}, err
	}
	tok, err := s.targetToken(ctx, target, "write")
	if err != nil {
		return RunnerGitTokenOutput{}, err
	}
	return RunnerGitTokenOutput{Token: tok.Token, ExpiresAt: tok.ExpiresAt.UnixMilli()}, nil
}

// worktreeGit checks that the worktree action may push now, and returns the repository
// of the worktree and its branch.
func (s *Service) worktreeGit(ctx context.Context, ra RunnerActor, actionID string, of worktreeRepo) (jobGitTarget, string, error) {
	var (
		target jobGitTarget
		branch string
	)
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var act RunnerWorktreeAction
		if err := q.Get(ctx, &act, `SELECT id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at
			FROM runner_worktree_actions WHERE id = ? AND runner_id = ?`, actionID, ra.RunnerID); err != nil {
			return orNotFound(err)
		}
		if act.Action != "push" || !oneOf(act.State, "queued", "sent") {
			return fail(http.StatusConflict, "wrong_state", "This worktree action cannot request a push token")
		}
		owner := Actor{UserID: ra.UserID, Kind: "human"}
		is, acc, err := s.issue(ctx, q, owner, act.IssueKey, canWrite)
		if err != nil {
			return err
		}
		if acc.Project.AgentsRights == rightsLocal {
			return fail(http.StatusForbidden, "forbidden", "This project only allows local changes; pushing is disabled")
		}
		var job AgentJob
		if of == (worktreeRepo{}) {
			err = q.Get(ctx, &job, jobSelect+`WHERE j.issue_id = ? AND j.repo_id IS NOT NULL ORDER BY j.id DESC LIMIT 1`, is.ID)
			if err != nil && !store.NotFound(err) {
				return err
			}
		} else {
			// Only a repository in which the issue has had this branch: the commits of one
			// worktree must not land in another repository.
			var repoID string
			err = q.Get(ctx, &repoID, `SELECT gr.id FROM git_repos gr
				JOIN project_repos pr ON pr.repo_id = gr.id AND pr.project_id = ? AND pr.enabled
				WHERE (gr.id = ? OR LOWER(gr.name) = LOWER(?))
					AND (EXISTS (SELECT 1 FROM agent_jobs j WHERE j.issue_id = ? AND j.repo_id = gr.id AND j.branch = ?)
						OR EXISTS (SELECT 1 FROM agent_pulls ap WHERE ap.issue_id = ? AND ap.repo_id = gr.id AND ap.branch = ?))
				LIMIT 1`, acc.Project.ID, of.id, of.name, is.ID, act.Branch, is.ID, act.Branch)
			if store.NotFound(err) {
				return errWorktreeRepo
			}
			if err != nil {
				return err
			}
			job.RepoID, job.Branch = &repoID, act.Branch
		}
		target, _, err = s.loadJobGitTarget(ctx, q, acc.Project, job, is)
		if err != nil {
			return err
		}
		if ok, vErr := isValidIssueBranch(ctx, q, is.ID, target.RepoID, target.DefaultBranch, act.Branch); vErr != nil {
			return vErr
		} else if !ok {
			return fail(http.StatusConflict, "wrong_state", "The branch does not match the branch Kura keeps for this issue")
		}
		branch = act.Branch
		return nil
	})
	if err != nil {
		return jobGitTarget{}, "", err
	}
	return target, branch, nil
}

// RunnerWorktreeActionResult records completion of a runner worktree discard or push action.
func (s *Service) RunnerWorktreeActionResult(ctx context.Context, ra RunnerActor, actionID string, in RunnerWorktreeActionResultInput) error {
	detail, _ := line("Detail", in.Detail, 0, 240)
	headSHA := strings.ToLower(strings.TrimSpace(in.HeadSHA))
	if headSHA != "" && !github.CommitID.MatchString(headSHA) {
		return invalid("head_sha must be a commit SHA")
	}
	var failedReport *SelfError
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "runners", ra.RunnerID); err != nil {
			return err
		}
		var act RunnerWorktreeAction
		if err := q.Get(ctx, &act, `SELECT id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at
			FROM runner_worktree_actions WHERE id = ? AND runner_id = ?`, actionID, ra.RunnerID); err != nil {
			return orNotFound(err)
		}
		if oneOf(act.State, "done", "failed") {
			return nil
		}
		nextState := "failed"
		if in.OK {
			nextState = "done"
		}
		now := s.clock().UnixMilli()
		savedHead := ""
		if in.OK && act.Action == "push" {
			savedHead = headSHA
		}
		if err := q.Exec(ctx, `UPDATE runner_worktree_actions SET state = ?, detail = ?, head_sha = ?, updated_at = ? WHERE id = ?`,
			nextState, detail, savedHead, now, act.ID); err != nil {
			return err
		}
		if !in.OK {
			if isExpectedRunnerWorktreeRefusal(detail) {
				return nil
			}
			var rv string
			_ = q.Get(ctx, &rv, `SELECT version FROM runners WHERE id = ?`, ra.RunnerID)
			failedReport = &SelfError{
				Source:        "runner",
				Title:         "Runner worktree " + act.Action + " failed",
				Detail:        classifyRunnerWorktreeDetail(detail),
				RunnerVersion: rv,
				At:            time.UnixMilli(now),
			}
			return nil
		}
		if in.OK {
			var raw string
			if err := q.Get(ctx, &raw, `SELECT unpushed_worktrees FROM runners WHERE id = ?`, ra.RunnerID); err != nil {
				return err
			}
			items := fromJSON[[]UnpushedWorktree](raw)
			kept := make([]UnpushedWorktree, 0, len(items))
			for _, u := range items {
				if !strings.EqualFold(u.IssueKey, act.IssueKey) || u.Branch != act.Branch {
					kept = append(kept, u)
				}
			}
			if err := q.Exec(ctx, `UPDATE runners SET unpushed_worktrees = ? WHERE id = ?`, toJSON(kept), ra.RunnerID); err != nil {
				return err
			}
			if err := q.Exec(ctx, `UPDATE agent_jobs SET unpushed_commits = NULL, unpushed_files = '[]', unpushed_files_more = 0 WHERE runner_id = ? AND branch = ? AND (unpushed_commits IS NOT NULL OR unpushed_files <> '[]' OR unpushed_files_more <> 0)`, ra.RunnerID, act.Branch); err != nil {
				return err
			}
			if headSHA != "" && act.Action == "push" {
				var latestJobID string
				if err := q.Get(ctx, &latestJobID, `SELECT id FROM agent_jobs WHERE runner_id = ? AND branch = ? AND issue_id IS NOT NULL AND reason NOT IN (?, ?) ORDER BY id DESC LIMIT 1`, ra.RunnerID, act.Branch, jobReasonReview, jobReasonMerge); err == nil && latestJobID != "" {
					if err := q.Exec(ctx, `UPDATE agent_jobs SET head_sha = ? WHERE id = ?`, headSHA, latestJobID); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if failedReport != nil {
		s.recordSelfErrorSafely(ctx, *failedReport)
	}
	return nil
}

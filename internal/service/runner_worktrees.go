package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

// RunnerWorktreeAction records a confirmed owner action on an unpushed worktree.
type RunnerWorktreeAction struct {
	ID          string  `db:"id" json:"id"`
	RunnerID    string  `db:"runner_id" json:"runner_id"`
	IssueKey    string  `db:"issue_key" json:"issue_key"`
	Action      string  `db:"action" json:"action" enum:"discard,push"`
	State       string  `db:"state" json:"state" enum:"queued,sent,done,failed"`
	Detail      string  `db:"detail" json:"detail"`
	RequestedBy *string `db:"requested_by" json:"requested_by"`
	CreatedAt   int64   `db:"created_at" json:"created_at"`
	UpdatedAt   int64   `db:"updated_at" json:"updated_at"`
}

// RunnerWorktreeActionRef is delivered to the runner inside /runner/poll.
type RunnerWorktreeActionRef struct {
	ID       string `json:"id"`
	IssueKey string `json:"issue_key"`
	Action   string `json:"action"`
}

// DiscardWorktreeInput confirms irreversible deletion of an unpushed worktree.
type DiscardWorktreeInput struct {
	ConfirmIssueKey string `json:"confirm_issue_key"`
	ConfirmCommits  int    `json:"confirm_commits"`
}

// RunnerWorktreeActionResultInput is posted by the runner when an action finishes.
type RunnerWorktreeActionResultInput struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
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
	err := q.Select(ctx, &out, `SELECT id, runner_id, issue_key, action, state, detail, requested_by, created_at, updated_at
		FROM runner_worktree_actions WHERE runner_id = ? ORDER BY id DESC LIMIT 50`, runnerID)
	return out, err
}

func (s *Service) findRunnerUnpushed(ctx context.Context, q *store.Q, ownerID, runnerID, issueKey string) (Runner, UnpushedWorktree, error) {
	r, err := s.loadRunner(ctx, q, runnerID)
	if err != nil {
		return r, UnpushedWorktree{}, err
	}
	if r.UserID != ownerID {
		return r, UnpushedWorktree{}, errNotFound
	}
	for _, u := range r.UnpushedWorktrees {
		if strings.EqualFold(u.IssueKey, issueKey) {
			return r, u, nil
		}
	}
	return r, UnpushedWorktree{}, errNotFound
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
		_, entry, err := s.findRunnerUnpushed(ctx, q, a.UserID, runnerID, issueKey)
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
		if err := q.Insert(ctx, "runner_worktree_actions", "id, runner_id, issue_key, action, state, detail, requested_by, created_at, updated_at",
			id, runnerID, entry.IssueKey, "discard", "queued", "", a.UserID, now, now); err != nil {
			return err
		}
		out = RunnerWorktreeAction{
			ID: id, RunnerID: runnerID, IssueKey: entry.IssueKey, Action: "discard",
			State: "queued", RequestedBy: &a.UserID, CreatedAt: now, UpdatedAt: now,
		}
		s.wakeRunners(q, runnerID)
		return s.audit(ctx, q, a, "runner.worktree_discard", "runner", runnerID, map[string]any{"issue_key": entry.IssueKey, "commits": entry.Commits})
	})
	return out, err
}

// PushRunnerWorktree queues pushing committed local work when project rights allow it.
func (s *Service) PushRunnerWorktree(ctx context.Context, a Actor, runnerID, issueKey string) (RunnerWorktreeAction, error) {
	var out RunnerWorktreeAction
	if err := a.Person(); err != nil {
		return out, err
	}
	issueKey = strings.TrimSpace(issueKey)
	if issueKey == "" {
		return out, invalid("Issue key is required")
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, acc, err := s.issue(ctx, q, a, issueKey, canWrite)
		if err != nil {
			return err
		}
		if acc.Project.AgentsRights == rightsLocal {
			return fail(http.StatusForbidden, "forbidden", "This project only allows local changes; pushing is disabled")
		}
		if err := q.Lock(ctx, "runners", runnerID); err != nil {
			return err
		}
		_, entry, err := s.findRunnerUnpushed(ctx, q, a.UserID, runnerID, issueKey)
		if err != nil {
			return err
		}
		if err := s.checkIssueNotRunningOnRunner(ctx, q, runnerID, entry.IssueKey); err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		id := store.NewID()
		if err := q.Insert(ctx, "runner_worktree_actions", "id, runner_id, issue_key, action, state, detail, requested_by, created_at, updated_at",
			id, runnerID, entry.IssueKey, "push", "queued", "", a.UserID, now, now); err != nil {
			return err
		}
		out = RunnerWorktreeAction{
			ID: id, RunnerID: runnerID, IssueKey: entry.IssueKey, Action: "push",
			State: "queued", RequestedBy: &a.UserID, CreatedAt: now, UpdatedAt: now,
		}
		_ = is
		s.wakeRunners(q, runnerID)
		return s.audit(ctx, q, a, "runner.worktree_push", "runner", runnerID, map[string]any{"issue_key": entry.IssueKey, "commits": entry.Commits})
	})
	return out, err
}

func claimQueuedWorktreeActions(ctx context.Context, q *store.Q, runnerID string, now int64) ([]RunnerWorktreeActionRef, error) {
	var rows []RunnerWorktreeActionRef
	if err := q.Select(ctx, &rows, `SELECT id, issue_key, action FROM runner_worktree_actions WHERE runner_id = ? AND state = 'queued' ORDER BY id LIMIT 20`, runnerID); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := q.Exec(ctx, `UPDATE runner_worktree_actions SET state = 'sent', updated_at = ? WHERE id = ? AND state = 'queued'`, now, row.ID); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// RunnerWorktreeGitToken mints a short-lived push token for a queued/sent push action.
func (s *Service) RunnerWorktreeGitToken(ctx context.Context, ra RunnerActor, actionID string) (RunnerGitTokenOutput, error) {
	var (
		target jobGitTarget
		out    RunnerGitTokenOutput
	)
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var act RunnerWorktreeAction
		if err := q.Get(ctx, &act, `SELECT id, runner_id, issue_key, action, state, detail, requested_by, created_at, updated_at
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
		var latestJob AgentJob
		err = q.Get(ctx, &latestJob, jobSelect+`WHERE j.issue_id = ? AND j.repo_id IS NOT NULL ORDER BY j.id DESC LIMIT 1`, is.ID)
		if err != nil && !store.NotFound(err) {
			return err
		}
		target, _, err = s.loadJobGitTarget(ctx, q, acc.Project, latestJob, is)
		return err
	})
	if err != nil {
		return out, err
	}
	perms := map[string]string{"contents": "write"}
	if missing := filterMissingPerms(target.MissingPerms, perms); len(missing) > 0 {
		return out, errMissingPermissions(missing, target.PermissionsURL)
	}
	app, err := s.gitApp(ctx, target.AccountID)
	if err != nil {
		return out, gitProblem(err)
	}
	tok, err := app.RepoToken(ctx, *target.InstallationID, target.ExternalID, perms)
	if err != nil {
		return out, s.asked(ctx, target.AccountID, err)
	}
	return RunnerGitTokenOutput{Token: tok.Token, ExpiresAt: tok.ExpiresAt.UnixMilli()}, nil
}

// RunnerWorktreeActionResult records completion of a runner worktree discard or push action.
func (s *Service) RunnerWorktreeActionResult(ctx context.Context, ra RunnerActor, actionID string, in RunnerWorktreeActionResultInput) error {
	detail, _ := line("Detail", in.Detail, 0, 240)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "runners", ra.RunnerID); err != nil {
			return err
		}
		var act RunnerWorktreeAction
		if err := q.Get(ctx, &act, `SELECT id, runner_id, issue_key, action, state, detail, requested_by, created_at, updated_at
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
		if err := q.Exec(ctx, `UPDATE runner_worktree_actions SET state = ?, detail = ?, updated_at = ? WHERE id = ?`,
			nextState, detail, now, act.ID); err != nil {
			return err
		}
		if in.OK {
			var raw string
			if err := q.Get(ctx, &raw, `SELECT unpushed_worktrees FROM runners WHERE id = ?`, ra.RunnerID); err != nil {
				return err
			}
			items := fromJSON[[]UnpushedWorktree](raw)
			kept := make([]UnpushedWorktree, 0, len(items))
			for _, u := range items {
				if !strings.EqualFold(u.IssueKey, act.IssueKey) {
					kept = append(kept, u)
				}
			}
			if err := q.Exec(ctx, `UPDATE runners SET unpushed_worktrees = ? WHERE id = ?`, toJSON(kept), ra.RunnerID); err != nil {
				return err
			}
		}
		return nil
	})
}

package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	maxStackDepth = 3
	maxStackTries = 3
)

type stackBase struct {
	RepoID   string
	PRNumber int64
	Branch   string
	HeadSHA  string
	IssueID  string
}

// stackBlockerFor returns the blocker PR base when issueID lives in a project with
// agents_stack enabled, has exactly one open blocker within maxStackDepth steps,
// and that blocker's pull request is open with green checks in the repository where the
// work on issueID happens too.
func stackBlockerFor(ctx context.Context, q *store.Q, issueID string) (*stackBase, bool, string, error) {
	var blockers []string
	if err := q.Select(ctx, &blockers, `SELECT l.source_id FROM issue_links l JOIN issues b ON b.id = l.source_id
		WHERE l.target_id = ? AND l.kind = 'blocks' AND b.resolved_at IS NULL AND b.deleted_at IS NULL
		LIMIT 2`, issueID); err != nil {
		return nil, false, "", err
	}
	if len(blockers) == 0 {
		return nil, true, "", nil
	}
	if len(blockers) > 1 {
		return nil, false, waitBlocker, nil
	}
	var enabled bool
	if err := q.Get(ctx, &enabled, `SELECT p.agents_stack FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.id = ?`, issueID); store.NotFound(err) {
		return nil, false, waitBlocker, nil
	} else if err != nil {
		return nil, false, "", err
	}
	if !enabled {
		return nil, false, waitBlocker, nil
	}

	// Enforce maxStackDepth (3 total steps: root -> step2 -> step3).
	depth := 1
	cur := blockers[0]
	seen := map[string]bool{issueID: true}
	for {
		if seen[cur] || depth >= maxStackDepth {
			return nil, false, waitBlocker, nil
		}
		seen[cur] = true
		var next []string
		if err := q.Select(ctx, &next, `SELECT l.source_id FROM issue_links l JOIN issues b ON b.id = l.source_id
			WHERE l.target_id = ? AND l.kind = 'blocks' AND b.resolved_at IS NULL AND b.deleted_at IS NULL
			LIMIT 2`, cur); err != nil {
			return nil, false, "", err
		}
		if len(next) == 0 {
			break
		}
		if len(next) > 1 {
			return nil, false, waitBlocker, nil
		}
		depth++
		cur = next[0]
	}

	var row struct {
		RepoID   string `db:"repo_id"`
		PRNumber int64  `db:"pr_number"`
		Branch   string `db:"branch"`
		HeadSHA  string `db:"head_sha"`
		IssueID  string `db:"issue_id"`
		DefBr    string `db:"default_branch"`
		RepoBr   string `db:"repo_branch"`
	}
	err := q.Get(ctx, &row, `SELECT ap.repo_id, ap.pr_number, ap.branch, COALESCE(gc.head, ap.head_sha) AS head_sha, ap.issue_id,
		gr.default_branch, COALESCE(gr.branch, '') AS repo_branch
		FROM agent_pulls ap
		JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
		JOIN git_repos gr ON gr.id = ap.repo_id
		JOIN issues mine ON mine.id = ?
		JOIN project_repos pr ON pr.project_id = mine.project_id AND pr.repo_id = ap.repo_id AND pr.enabled
		WHERE ap.issue_id = ? AND NOT mine.repo_none
			AND (mine.repo_id = ap.repo_id OR mine.repo_id IS NULL
				AND (SELECT COUNT(*) FROM project_repos o WHERE o.project_id = mine.project_id AND o.enabled) = 1)
			AND gc.state IN ('open', 'draft') AND NOT gc.fork
			AND gc.build_state = 'passed' AND COALESCE(gc.head, ap.head_sha) <> ''
		ORDER BY gc.changed_at DESC, ap.pr_number DESC LIMIT 1`, issueID, blockers[0])
	if store.NotFound(err) {
		return nil, false, waitBlocker, nil
	}
	if err != nil {
		return nil, false, "", err
	}
	defBr := firstNonEmpty(row.RepoBr, row.DefBr)
	if row.Branch == "" || row.Branch == defBr {
		return nil, false, waitBlocker, nil
	}
	return &stackBase{
		RepoID:   row.RepoID,
		PRNumber: row.PRNumber,
		Branch:   row.Branch,
		HeadSHA:  row.HeadSHA,
		IssueID:  row.IssueID,
	}, true, "", nil
}

// pullBase is what a pull request of an agent stands on. Number is nil when that is the default branch.
type pullBase struct {
	Branch string `db:"base_branch"`
	Number *int64 `db:"base_pr_number"`
	Head   string `db:"base_head_sha"`
}

// openPullBase returns the base of the newest open pull request of branch, and whether there is one.
func openPullBase(ctx context.Context, q *store.Q, repoID, issueID, branch string) (base pullBase, open bool, err error) {
	if branch == "" {
		return base, false, nil
	}
	err = q.Get(ctx, &base, `SELECT ap.base_branch, ap.base_pr_number, ap.base_head_sha FROM agent_pulls ap
		JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
		WHERE ap.repo_id = ? AND ap.issue_id = ? AND ap.branch = ? AND gc.state IN ('open', 'draft')
		ORDER BY ap.pr_number DESC LIMIT 1`, repoID, issueID, branch)
	if store.NotFound(err) {
		return base, false, nil
	}
	return base, err == nil, err
}

// queueStackAction queues a program-free follow or retarget action on a stacked PR.
func (s *Service) queueStackAction(ctx context.Context, q *store.Q, p Project, is Issue, repo gitRepo, prNumber int64, branch, kind, targetBranch, expectedHead, targetSHA, oldBaseSHA, agentID string, immediate bool) (bool, error) {
	if !p.AgentsRun || p.ArchivedAt != nil || p.AgentsRights == rightsLocal {
		return false, nil
	}
	if is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil || oneOf(deref(is.AgentState), agentStopped, agentNeedsApproval) {
		return false, nil
	}
	if expectedHead == "" || agentID == "" {
		return false, nil
	}
	var pushed bool
	if err := q.Get(ctx, &pushed, `SELECT EXISTS (SELECT 1 FROM agent_job_pushes
		WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND issue_id = ? AND agent_id = ?)`,
		repo.ID, prNumber, expectedHead, is.ID, agentID); err != nil || !pushed {
		return false, err
	}
	setup, agName, ok, err := gitActionAgent(ctx, q, p.ID, agentID)
	if err != nil || !ok {
		return false, err
	}
	// Nobody else moves a stacked pull request, so a passing fault gets a few more tries.
	if n, err := gitActionFailed(ctx, q, *setup.RunnerID, repo.ID, prNumber, kind, expectedHead, targetSHA); err != nil || n >= maxStackTries {
		return false, err
	}
	authorName := firstNonEmpty(strings.TrimSpace(setup.GitName), agName)
	authorEmail := strings.TrimSpace(setup.GitEmail)
	if authorEmail == "" {
		if botEmail, bErr := repoBotEmail(ctx, q, repo.ID); bErr == nil && botEmail != "" {
			authorEmail = botEmail
		}
	}
	now := s.clock().UnixMilli()
	notBefore := now
	if !immediate {
		notBefore = now + followDebounce.Milliseconds()
	}
	// On its way, or in conflict, which the agent has been told.
	var inflight bool
	if err := q.Get(ctx, &inflight, `SELECT EXISTS (SELECT 1 FROM runner_git_actions
		WHERE repo_id = ? AND pr_number = ? AND kind = ? AND expected_head = ? AND target_sha = ?
			AND (state = 'sent' OR state = 'done' AND detail = 'conflict'))`,
		repo.ID, prNumber, kind, expectedHead, targetSHA); err != nil {
		return false, err
	}
	if inflight {
		return true, nil
	}
	var queued gitActionRow
	err = q.Get(ctx, &queued, `SELECT * FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND kind = ? AND state = 'queued' LIMIT 1`,
		repo.ID, prNumber, kind)
	if err == nil {
		if err := q.Exec(ctx, `UPDATE runner_git_actions SET target_branch = ?, expected_head = ?, target_sha = ?, old_base_sha = ?,
			author_name = ?, author_email = ?, not_before = ?, updated_at = ? WHERE id = ?`,
			targetBranch, expectedHead, targetSHA, oldBaseSHA, authorName, authorEmail, min(notBefore, queued.NotBefore), now, queued.ID); err != nil {
			return false, err
		}
		if immediate {
			s.wakeRunners(q, queued.RunnerID)
		}
		return true, nil
	}
	if !store.NotFound(err) {
		return false, err
	}
	id := store.NewID()
	if err := q.Insert(ctx, "runner_git_actions",
		"id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, old_base_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at",
		id, *setup.RunnerID, repo.ID, p.ID, is.ID, agentID, prNumber, kind, branch, targetBranch, expectedHead, targetSHA, oldBaseSHA, kind, authorName, authorEmail, "queued", "", notBefore, now, now); err != nil {
		if store.Conflict(err) {
			return false, nil
		}
		return false, err
	}
	if immediate {
		s.wakeRunners(q, *setup.RunnerID)
	}
	return true, nil
}

// pullLanded follows a merged pull request over the branches that it was merged into and tells
// whether it has come to the default branch.
func pullLanded(ctx context.Context, q *store.Q, repoID string, prNumber int64, defaultBranch string) (bool, error) {
	var at struct {
		State string `db:"state"`
		Base  string `db:"base"`
	}
	err := q.Get(ctx, &at, `SELECT state, COALESCE(base, '') AS base FROM git_changes WHERE repo_id = ? AND number = ?`, repoID, prNumber)
	for range maxStackDepth + 2 {
		if store.NotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if at.State != github.Merged {
			return false, nil
		}
		if at.Base == defaultBranch || at.Base == "" {
			return true, nil
		}
		branch := at.Base
		err = q.Get(ctx, &at, `SELECT state, COALESCE(base, '') AS base FROM git_changes
			WHERE repo_id = ? AND branch = ? AND number > 0 AND NOT fork ORDER BY number DESC LIMIT 1`, repoID, branch)
	}
	return false, nil
}

// handleStackTransitions updates stacked pull requests when the lower PR moves,
// merges (including squash or rebase merge), or closes without merging.
func (s *Service) handleStackTransitions(ctx context.Context, v *gitVisit) error {
	var rows []struct {
		PRNumber     int64  `db:"pr_number"`
		IssueID      string `db:"issue_id"`
		Branch       string `db:"branch"`
		HeadSHA      string `db:"head_sha"`
		BaseBranch   string `db:"base_branch"`
		BasePRNumber int64  `db:"base_pr_number"`
		BaseHeadSHA  string `db:"base_head_sha"`
		UpperState   string `db:"upper_state"`
		LowerState   string `db:"lower_state"`
		LowerHead    string `db:"lower_head"`
		LowerBranch  string `db:"lower_branch"`
		AgentID      string `db:"agent_id"`
	}
	if err := s.DB.Q().Select(ctx, &rows, `SELECT ap.pr_number, ap.issue_id, ap.branch, COALESCE(ug.head, ap.head_sha) AS head_sha,
		ap.base_branch, ap.base_pr_number, ap.base_head_sha, ug.state AS upper_state,
		COALESCE(lg.state, '') AS lower_state, COALESCE(lg.head, '') AS lower_head, COALESCE(lg.branch, ap.base_branch) AS lower_branch,
		COALESCE((SELECT ajp.agent_id FROM agent_job_pushes ajp WHERE ajp.repo_id = ap.repo_id AND ajp.pr_number = ap.pr_number AND ajp.head_sha = COALESCE(ug.head, ap.head_sha) LIMIT 1), '') AS agent_id
		FROM agent_pulls ap
		JOIN git_changes ug ON ug.repo_id = ap.repo_id AND ug.number = ap.pr_number
		LEFT JOIN git_changes lg ON lg.repo_id = ap.repo_id AND lg.number = ap.base_pr_number
		WHERE ap.repo_id = ? AND ap.base_pr_number IS NOT NULL AND ug.state IN ('open', 'draft')
		ORDER BY ap.pr_number`, v.repo.ID); err != nil || len(rows) == 0 {
		return err
	}

	var defaultHead string
	for _, r := range rows {
		if r.LowerState == github.Merged && defaultHead == "" {
			defaultHead, _, _ = v.client.Head(ctx, v.repo.Name, v.repo.branch(), "")
		}
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Share(ctx, "workspaces", v.repo.WorkspaceID); err != nil {
				return err
			}
			if err := q.Lock(ctx, "issues", r.IssueID); err != nil {
				return err
			}
			is, err := loadIssue(ctx, q, r.IssueID)
			if store.NotFound(err) {
				return nil
			} else if err != nil {
				return err
			}
			var p Project
			if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
				return nil
			} else if err != nil {
				return err
			}
			switch r.LowerState {
			case github.Merged:
				if defaultHead == "" || r.AgentID == "" {
					return nil
				}
				// A person can merge the lower one into the branch below it. Its commits are in the
				// default branch only when that one is merged too.
				if landed, err := pullLanded(ctx, q, v.repo.ID, r.BasePRNumber, v.repo.branch()); err != nil || !landed {
					return err
				}
				_, err = s.queueStackAction(ctx, q, p, is, v.repo, r.PRNumber, r.Branch, "retarget", v.repo.branch(), r.HeadSHA, defaultHead, r.BaseHeadSHA, r.AgentID, true)
				return err

			case github.Closed:
				if is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil {
					return nil
				}
				var already bool
				if err := q.Get(ctx, &already, `SELECT EXISTS (SELECT 1 FROM events WHERE issue_id = ? AND kind = 'issue.stack_base_closed')`, is.ID); err != nil || already {
					return err
				}
				detail := fmt.Sprintf("Blocker pull request #%d was closed without merging", r.BasePRNumber)
				if err := s.stopJobsOfIssue(ctx, q, systemActor, is.ID, "", jobStopped, detail); err != nil {
					return err
				}
				now := s.clock().UnixMilli()
				if err := q.Exec(ctx, `UPDATE issues SET agent_state = ?, agent_state_at = ?, updated_at = ? WHERE id = ?`,
					agentWaiting, now, now, is.ID); err != nil {
					return err
				}
				managers, err := projectManagers(ctx, q, p.WorkspaceID, p.ID)
				if err != nil {
					return err
				}
				e := issueEvent(p, is.ID, "issue.stack_base_closed").changed("base", optional(fmt.Sprintf("#%d", r.BasePRNumber)), optional(detail))
				e.Tell = managers
				if err := s.record(ctx, q, systemActor, e); err != nil {
					return err
				}
				return s.notifyParentTeamAgent(ctx, q, p, is, "child_failed", detail)

			case github.Open, github.Draft:
				if r.LowerHead != "" && r.LowerHead != r.BaseHeadSHA && r.AgentID != "" {
					_, err = s.queueStackAction(ctx, q, p, is, v.repo, r.PRNumber, r.Branch, "follow", r.LowerBranch, r.HeadSHA, r.LowerHead, r.BaseHeadSHA, r.AgentID, false)
					return err
				}
			}
			return nil
		}); err != nil {
			s.Log.Warn("handling stacked pull request transition failed", "repo", v.repo.Name, "pr", r.PRNumber, "err", err)
		}
	}
	return nil
}

// retargetGitHubPullBase points a stacked pull request at the default branch. It counts as
// stacked, which keeps it from being merged, until GitHub has done so. The next visit tries again.
func (s *Service) retargetGitHubPullBase(ctx context.Context, repo gitRepo, prNumber int64, defaultBranch string) {
	tok, err := s.mintRepoToken(ctx, repo, map[string]string{"pull_requests": "write"})
	if err != nil {
		s.Log.Warn("minting token to retarget stacked PR base failed", "repo", repo.Name, "pr", prNumber, "err", err)
		return
	}
	if _, err := s.github().Token(tok).UpdatePullBase(ctx, repo.Name, prNumber, defaultBranch); err != nil {
		s.Log.Warn("updating stacked PR base on GitHub failed", "repo", repo.Name, "pr", prNumber, "err", err)
		return
	}
	if err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Exec(ctx, `UPDATE git_changes SET base = ? WHERE repo_id = ? AND number = ?`, defaultBranch, repo.ID, prNumber); err != nil {
			return err
		}
		return q.Exec(ctx, `UPDATE agent_pulls SET base_branch = '', base_pr_number = NULL, base_head_sha = '' WHERE repo_id = ? AND pr_number = ?`,
			repo.ID, prNumber)
	}); err != nil {
		s.Log.Warn("saving the new base of a stacked PR failed", "repo", repo.Name, "pr", prNumber, "err", err)
	}
}

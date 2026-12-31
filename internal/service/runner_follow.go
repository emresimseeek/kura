package service

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	followNever        = "never"
	followNeeded       = "needed"
	followAlways       = "always"
	followDebounce     = 30 * time.Second
	followMaxWait      = 90 * time.Second
	gitActionLife      = time.Hour
	gitActionResend    = 2 * time.Minute
	maxGitActionDefers = 3
)

// RunnerGitActionRef is a lightweight program-free git action delivered via /runner/poll.
type RunnerGitActionRef struct {
	ID            string             `json:"id"`
	Kind          string             `json:"kind"`
	IssueID       string             `json:"issue_id"`
	IssueKey      string             `json:"issue_key"`
	FormerKeys    []string           `json:"former_keys,omitempty"`
	RepoName      string             `json:"repo_name"`
	Private       *bool              `json:"private,omitempty"`
	CloneURL      string             `json:"clone_url"`
	Branch        string             `json:"branch"`
	DefaultBranch string             `json:"default_branch"`
	TargetBranch  string             `json:"target_branch"`
	ExpectedHead  string             `json:"expected_head"`
	TargetSHA     string             `json:"target_sha"`
	OldBaseSHA    string             `json:"old_base_sha,omitempty"`
	SquashBases   []RunnerSquashBase `json:"squash_bases,omitempty"`
	AuthorName    string             `json:"author_name"`
	AuthorEmail   string             `json:"author_email"`
}

// RunnerGitActionTokenInput is posted to /runner/git-actions/{id}/git.
type RunnerGitActionTokenInput struct {
	For string `json:"for" enum:"read,push"`
	// ThroughServer says that the runner pushes through the server.
	ThroughServer bool `json:"through_server,omitempty"`
}

// RunnerGitActionResultInput is posted to /runner/git-actions/{id}/result.
type RunnerGitActionResultInput struct {
	Status        string   `json:"status" enum:"merged,up_to_date,conflict,remote_moved,missing,deferred,failed"`
	HeadOID       string   `json:"head_oid,omitempty"`
	TargetOID     string   `json:"target_oid,omitempty"`
	ConflictFiles []string `json:"conflict_files,omitempty"`
	Detail        string   `json:"detail,omitempty"`
}

type gitActionRow struct {
	ID           string  `db:"id"`
	RunnerID     string  `db:"runner_id"`
	RepoID       string  `db:"repo_id"`
	ProjectID    string  `db:"project_id"`
	IssueID      string  `db:"issue_id"`
	AgentID      *string `db:"agent_id"`
	PRNumber     int64   `db:"pr_number"`
	Kind         string  `db:"kind"`
	Branch       string  `db:"branch"`
	TargetBranch string  `db:"target_branch"`
	ExpectedHead string  `db:"expected_head"`
	TargetSHA    string  `db:"target_sha"`
	OldBaseSHA   string  `db:"old_base_sha"`
	Reason       string  `db:"reason"`
	AuthorName   string  `db:"author_name"`
	AuthorEmail  string  `db:"author_email"`
	State        string  `db:"state"`
	Detail       string  `db:"detail"`
	NotBefore    int64   `db:"not_before"`
	CreatedAt    int64   `db:"created_at"`
	UpdatedAt    int64   `db:"updated_at"`
}

// defaultBranchChecks reads the head commit of defaultBranch and returns the set of
// lower-cased check run names that are currently failing there.
func (s *Service) defaultBranchChecks(ctx context.Context, v *gitVisit, defaultBranch string) (head string, failed map[string]bool, ok bool) {
	head, _, err := v.client.Head(ctx, v.repo.Name, defaultBranch, "")
	if err != nil || head == "" {
		return "", nil, false
	}
	failed = map[string]bool{}
	suites, err := v.client.CheckSuites(ctx, v.repo.Name, head)
	if err != nil {
		return head, failed, false
	}
	for _, suite := range suites {
		if suite.HeadSHA != "" && suite.HeadSHA != head {
			continue
		}
		if suite.LatestCheckRunsCount == 0 || suite.Status != "completed" || !isFailureConclusion(suite.Conclusion) {
			continue
		}
		runs, rErr := v.client.CheckRuns(ctx, v.repo.Name, suite.ID)
		if rErr != nil {
			continue
		}
		for _, cr := range runs {
			if cr.Status == "completed" && isFailureConclusion(cr.Conclusion) {
				name := strings.ToLower(cleanCheckName(cr.Name))
				if name != "" {
					failed[name] = true
				}
			}
		}
	}
	return head, failed, true
}

// partitionSuiteFailures separates failing check run names in suiteID into those
// that are also failing on the default branch head and whether any failure is PR-only.
func (s *Service) partitionSuiteFailures(ctx context.Context, v *gitVisit, suiteID int64, defaultFailed map[string]bool) (sameNames []string, hasPROnly bool) {
	if len(defaultFailed) == 0 {
		return nil, true
	}
	runs, err := v.client.CheckRuns(ctx, v.repo.Name, suiteID)
	if err != nil || len(runs) == 0 {
		return nil, true
	}
	sawFailed := false
	for _, cr := range runs {
		if cr.Status != "completed" || !isFailureConclusion(cr.Conclusion) {
			continue
		}
		sawFailed = true
		clean := cleanCheckName(cr.Name)
		if defaultFailed[strings.ToLower(clean)] {
			if !slices.Contains(sameNames, clean) {
				sameNames = append(sameNames, clean)
			}
		} else {
			hasPROnly = true
		}
	}
	if !sawFailed {
		return nil, true
	}
	slices.Sort(sameNames)
	return sameNames, hasPROnly
}

func (s *Service) checkPullBehind(ctx context.Context, client *github.Client, repoName, targetSHA, prHead string) (behind bool, ok bool, err error) {
	if targetSHA == "" || prHead == "" || targetSHA == prHead {
		return false, targetSHA == prHead, nil
	}
	cmp, err := client.CompareCommits(ctx, repoName, targetSHA, prHead)
	if err != nil {
		return false, false, err
	}
	if cmp.BehindBy > 0 || cmp.Status == "behind" || cmp.Status == "diverged" {
		return true, true, nil
	}
	return false, true, nil
}

// lacksRunnerWork tells whether a runner is a released version before 2.2. It leaves out what it
// does not know: git actions, the list of hosts for builds and the branch that a job is stacked on.
// Builds without a plain version, such as dev, count as new.
func lacksRunnerWork(name string) bool {
	v, ok := parseVersion(name)
	return ok && len(v.pre) == 0 && slices.Compare(v.numbers, []int64{2, 2}) < 0
}

// lacksNeutralBranch tells whether a runner is a released version before 2.3, which
// rejects neutral branch names (kura/<id tail>) in public repositories.
func lacksNeutralBranch(name string) bool {
	v, ok := parseVersion(name)
	return ok && len(v.pre) == 0 && slices.Compare(v.numbers, []int64{2, 3}) < 0
}

// lacksReviewCommit tells whether a runner is a released version before
// reviewCommitRunnerVersion, which ignores review_head_sha and would check out
// the wrong branch for a pull request Kura did not create.
func lacksReviewCommit(name string) bool {
	v, ok := parseVersion(name)
	need, needOK := parseVersion(reviewCommitRunnerVersion)
	return ok && needOK && len(v.pre) == 0 && v.compare(need) < 0
}

// lacksServerPush tells whether a runner is a released version before
// serverPushRunnerVersion, which cannot push through the server.
func lacksServerPush(name string) bool {
	v, ok := parseVersion(name)
	need, needOK := parseVersion(serverPushRunnerVersion)
	return ok && needOK && len(v.pre) == 0 && v.compare(need) < 0
}

// pushRunnerOverdue tells whether a job has waited longer for the update of its runner
// than an update takes by itself. A job whose runner has just changed has no time yet.
func pushRunnerOverdue(detail string, since *int64, nowMs int64) bool {
	return detail == waitPushRunner && since != nil && nowMs-*since > pushRunnerPatience.Milliseconds()
}

// lacksOwnHomes tells whether a runner is a released version before ownHomeRunnerVersion,
// which ignores own_home and gives every job of a project the same home.
func lacksOwnHomes(name string) bool {
	v, ok := parseVersion(name)
	need, needOK := parseVersion(ownHomeRunnerVersion)
	return ok && needOK && len(v.pre) == 0 && v.compare(need) < 0
}

// runnerHasOwnHomes is lacksOwnHomes, the other way round, for the runner of a job.
func runnerHasOwnHomes(ctx context.Context, q *store.Q, runnerID *string) (bool, error) {
	if runnerID == nil {
		return false, nil
	}
	var version string
	if err := q.Get(ctx, &version, `SELECT version FROM runners WHERE id = ?`, *runnerID); err != nil {
		if store.NotFound(err) {
			return false, nil
		}
		return false, err
	}
	return !lacksOwnHomes(version), nil
}

// oldRunnerWait says why a job cannot run on a runner before 2.2, or nothing when it can.
func oldRunnerWait(ctx context.Context, q *store.Q, p Project, j AgentJob) (string, error) {
	readOnly, err := jobIsReadOnly(ctx, q, j)
	if err != nil || readOnly {
		return "", err
	}
	if p.AgentsBuild {
		if p.BuildNetList {
			return waitOldRunner, nil
		}
		if j.IssueID != nil {
			outside, err := jobIsOutsideIssue(ctx, q, j)
			if err != nil {
				return "", err
			}
			if outside {
				return waitOldRunner, nil
			}
		}
	}
	if j.IssueID == nil {
		return "", nil
	}
	if j.BaseBranch != "" {
		return waitOldRunner, nil
	}
	if skip, err := jobSkipsStackBase(ctx, q, j.ID, j.Reason, j.IgnoresBlockers); err != nil || skip {
		return "", err
	}
	if base, _, _, err := stackBlockerFor(ctx, q, *j.IssueID); err != nil || base == nil {
		return "", err
	}
	return waitOldRunner, nil
}

// gitActionAgent returns the setup and name of an agent whose runner may change its pull
// requests right now: the rules of a job hold, although no job runs.
func gitActionAgent(ctx context.Context, q *store.Q, projectID, agentID string) (setup AgentSetup, name string, ok bool, err error) {
	setup, err = loadSetup(ctx, q, agentID)
	if store.NotFound(err) || (err == nil && (!setup.Enabled || setup.RunnerID == nil)) {
		return setup, "", false, nil
	}
	if err != nil {
		return setup, "", false, err
	}
	var row struct {
		Name    string `db:"name"`
		Version string `db:"version"`
	}
	err = q.Get(ctx, &row, `SELECT ag.name, r.version FROM runners r JOIN users u ON u.id = r.user_id JOIN users ag ON ag.id = ? AND ag.owner_id = r.user_id
		WHERE r.id = ? AND u.disabled_at IS NULL AND ag.disabled_at IS NULL AND ag.agent_paused_at IS NULL`, agentID, *setup.RunnerID)
	if store.NotFound(err) {
		return setup, "", false, nil
	}
	if err != nil || lacksRunnerWork(row.Version) {
		return setup, "", false, err
	}
	lvl, err := agentProjectLevel(ctx, q, agentID, projectID)
	return setup, row.Name, err == nil && lvl >= canWrite, err
}

// gitActionFailed counts how often the runner failed at the same action for the same commits.
func gitActionFailed(ctx context.Context, q *store.Q, runnerID, repoID string, prNumber int64, kind, expectedHead, targetSHA string) (n int, err error) {
	err = q.Get(ctx, &n, `SELECT COUNT(*) FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND kind = ?
		AND expected_head = ? AND target_sha = ? AND runner_id = ? AND state = 'failed'`, repoID, prNumber, kind, expectedHead, targetSHA, runnerID)
	return n, err
}

// gitActionDefers counts how often the runner deferred the same action for the same commits.
func gitActionDefers(ctx context.Context, q *store.Q, runnerID, repoID string, prNumber int64, kind, expectedHead, targetSHA string) (n int, err error) {
	err = q.Get(ctx, &n, `SELECT COUNT(*) FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND kind = ?
		AND expected_head = ? AND target_sha = ? AND runner_id = ? AND state = 'canceled'
		AND detail NOT IN ('covered by merge', 'retargeted to default branch', 'already up to date')`,
		repoID, prNumber, kind, expectedHead, targetSHA, runnerID)
	return n, err
}

// queueFollowAction queues or coalesces a program-free follow merge on the agent's runner.
// Rapid moves of targetSHA coalesce into one queued row using the service clock.
func (s *Service) queueFollowAction(ctx context.Context, q *store.Q, p Project, is Issue, repo gitRepo, prNumber int64, branch, targetBranch, expectedHead, targetSHA, agentID, reason string, immediate bool) (bool, error) {
	queued, _, err := s.queueFollowActionWithReason(ctx, q, p, is, repo, prNumber, branch, targetBranch, expectedHead, targetSHA, agentID, reason, immediate)
	return queued, err
}

// queueFollowActionWithReason matches queueFollowAction and reports why nothing was queued.
func (s *Service) queueFollowActionWithReason(ctx context.Context, q *store.Q, p Project, is Issue, repo gitRepo, prNumber int64, branch, targetBranch, expectedHead, targetSHA, agentID, reason string, immediate bool) (bool, string, error) {
	_, queued, why, err := s.queueFollowActionWithID(ctx, q, p, is, repo, prNumber, branch, targetBranch, expectedHead, targetSHA, agentID, reason, immediate)
	return queued, why, err
}

// queueFollowActionWithID matches queueFollowActionWithReason and returns the active action ID when queued.
func (s *Service) queueFollowActionWithID(ctx context.Context, q *store.Q, p Project, is Issue, repo gitRepo, prNumber int64, branch, targetBranch, expectedHead, targetSHA, agentID, reason string, immediate bool) (string, bool, string, error) {
	if !p.AgentsRun || p.ArchivedAt != nil || p.AgentsRights == rightsLocal {
		return "", false, "automated git updates are disabled for this project", nil
	}
	if is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil || oneOf(deref(is.AgentState), agentStopped, agentNeedsApproval) {
		return "", false, "the issue is closed, archived, stopped, or waiting for approval", nil
	}
	if expectedHead == "" || targetSHA == "" || agentID == "" {
		return "", false, "no agent is recorded for this head commit", nil
	}
	// Never follow on a branch whose head was pushed by a person after the agent.
	var pushed bool
	if err := q.Get(ctx, &pushed, `SELECT EXISTS (SELECT 1 FROM agent_job_pushes
		WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND issue_id = ? AND agent_id = ?)`,
		repo.ID, prNumber, expectedHead, is.ID, agentID); err != nil {
		return "", false, "", err
	}
	if !pushed {
		return "", false, "this head commit was not pushed by the agent", nil
	}
	setup, agName, ok, err := gitActionAgent(ctx, q, p.ID, agentID)
	if err != nil {
		return "", false, "", err
	}
	if !ok {
		return "", false, "the agent's runner is unavailable or cannot update this pull request", nil
	}
	// What failed for these commits fails again: the agent hears of its red checks instead.
	if n, err := gitActionFailed(ctx, q, *setup.RunnerID, repo.ID, prNumber, "follow", expectedHead, targetSHA); err != nil {
		return "", false, "", err
	} else if n > 0 {
		return "", false, "a previous update merge for these commits failed; update the branch manually or push a new commit", nil
	}
	if n, err := gitActionDefers(ctx, q, *setup.RunnerID, repo.ID, prNumber, "follow", expectedHead, targetSHA); err != nil {
		return "", false, "", err
	} else if n >= maxGitActionDefers {
		return "", false, "the update merge was deferred too many times for these commits; wait for active work to finish or update the branch manually", nil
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

	if err := q.Share(ctx, "runners", *setup.RunnerID); err != nil {
		return "", false, "", err
	}

	// Do not duplicate an in-flight action for the same head and target.
	var inflightID string
	if err := q.Get(ctx, &inflightID, `SELECT id FROM runner_git_actions
		WHERE repo_id = ? AND pr_number = ? AND kind = 'follow' AND state = 'sent' AND expected_head = ? AND target_sha = ? LIMIT 1`,
		repo.ID, prNumber, expectedHead, targetSHA); err == nil {
		if reason == "before_merge" {
			if err := q.Exec(ctx, `UPDATE runner_git_actions SET reason = 'before_merge' WHERE id = ? AND reason <> 'before_merge'`, inflightID); err != nil {
				return "", false, "", err
			}
		}
		return inflightID, true, "", nil
	} else if !store.NotFound(err) {
		return "", false, "", err
	}

	var queued gitActionRow
	err = q.Get(ctx, &queued, `SELECT * FROM runner_git_actions WHERE repo_id = ? AND pr_number = ? AND kind = 'follow' AND state = 'queued' LIMIT 1`,
		repo.ID, prNumber)
	if err == nil {
		nextNB := queued.NotBefore
		if immediate {
			nextNB = now
		} else {
			maxNB := queued.CreatedAt + followMaxWait.Milliseconds()
			cand := min(now+followDebounce.Milliseconds(), maxNB)
			if cand > nextNB {
				nextNB = cand
			}
		}
		if err := q.Exec(ctx, `UPDATE runner_git_actions SET target_branch = ?, expected_head = ?, target_sha = ?, reason = ?,
			author_name = ?, author_email = ?, not_before = ?, updated_at = ? WHERE id = ?`,
			targetBranch, expectedHead, targetSHA, reason, authorName, authorEmail, nextNB, now, queued.ID); err != nil {
			return "", false, "", err
		}
		if immediate {
			s.wakeRunners(q, queued.RunnerID)
		}
		return queued.ID, true, "", nil
	}
	if !store.NotFound(err) {
		return "", false, "", err
	}

	id := store.NewID()
	if err := q.Insert(ctx, "runner_git_actions",
		"id, runner_id, repo_id, project_id, issue_id, agent_id, pr_number, kind, branch, target_branch, expected_head, target_sha, reason, author_name, author_email, state, detail, not_before, created_at, updated_at",
		id, *setup.RunnerID, repo.ID, p.ID, is.ID, agentID, prNumber, "follow", branch, targetBranch, expectedHead, targetSHA, reason, authorName, authorEmail, "queued", "", notBefore, now, now); err != nil {
		if store.Conflict(err) {
			var sameID string
			if sErr := q.Get(ctx, &sameID, `SELECT id FROM runner_git_actions
				WHERE repo_id = ? AND pr_number = ? AND kind = 'follow' AND state = 'queued' AND expected_head = ? AND target_sha = ? LIMIT 1`,
				repo.ID, prNumber, expectedHead, targetSHA); sErr == nil {
				return sameID, true, "", nil
			}
			return "", false, "another update merge is already queued for this pull request", nil
		}
		return "", false, "", err
	}
	if immediate {
		s.wakeRunners(q, *setup.RunnerID)
	}
	return id, true, "", nil
}

func (s *Service) requeueDeferredGitAction(ctx context.Context, q *store.Q, act gitActionRow, immediate bool) (bool, error) {
	if act.AgentID == nil || *act.AgentID == "" || act.ExpectedHead == "" {
		return false, nil
	}
	var hasActiveJob bool
	if err := q.Get(ctx, &hasActiveJob, `SELECT EXISTS (SELECT 1 FROM agent_jobs
		WHERE issue_id = ? AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL)))`, act.IssueID); err != nil || hasActiveJob {
		return false, err
	}
	var prState struct {
		State string `db:"state"`
		Fork  bool   `db:"fork"`
		Head  string `db:"head"`
	}
	if err := q.Get(ctx, &prState, `SELECT state, fork, COALESCE(head, '') AS head FROM git_changes WHERE repo_id = ? AND number = ?`, act.RepoID, act.PRNumber); store.NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if prState.Fork || !oneOf(prState.State, github.Open, github.Draft) || prState.Head != act.ExpectedHead {
		return false, nil
	}
	var already bool
	if err := q.Get(ctx, &already, `SELECT EXISTS (SELECT 1 FROM runner_git_actions n
		WHERE n.repo_id = ? AND n.pr_number = ? AND n.kind = ?
			AND (n.state IN ('queued', 'sent')
				OR (n.expected_head = ? AND n.target_sha = ? AND n.state IN ('done', 'failed'))))`,
		act.RepoID, act.PRNumber, act.Kind, act.ExpectedHead, act.TargetSHA); err != nil || already {
		return false, err
	}
	var p Project
	if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, act.ProjectID); store.NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	is, err := loadIssue(ctx, q, act.IssueID)
	if store.NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var repo gitRepo
	if err := q.Get(ctx, &repo, `SELECT * FROM git_repos WHERE id = ?`, act.RepoID); store.NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if act.Kind == "follow" && act.TargetBranch == repo.branch() {
		if p.AgentsFollow == followNever {
			return false, nil
		}
		if act.Reason == "before_merge" {
			activePR, active, err := s.activeBeforeMergePull(ctx, q, act.RepoID, act.TargetBranch, nil, s.clock().UnixMilli())
			if err != nil || (active && activePR != act.PRNumber) {
				return false, err
			}
		}
		queued, _, err := s.queueFollowActionWithReason(ctx, q, p, is, repo, act.PRNumber, act.Branch, act.TargetBranch, act.ExpectedHead, act.TargetSHA, *act.AgentID, act.Reason, immediate)
		return queued, err
	}
	if !p.AgentsStack {
		return false, nil
	}
	return s.queueStackAction(ctx, q, p, is, repo, act.PRNumber, act.Branch, act.Kind, act.TargetBranch, act.ExpectedHead, act.TargetSHA, act.OldBaseSHA, *act.AgentID, immediate)
}

func (s *Service) requeueDeferredGitActions(ctx context.Context, q *store.Q, ended AgentJob, pushedHeadSHA string) error {
	if ended.IssueID == nil || ended.TalkID != nil {
		return nil
	}
	var hasActiveJob bool
	if err := q.Get(ctx, &hasActiveJob, `SELECT EXISTS (SELECT 1 FROM agent_jobs
		WHERE issue_id = ? AND id <> ? AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL)))`, *ended.IssueID, ended.ID); err != nil || hasActiveJob {
		return err
	}
	if oneOf(ended.Reason, jobReasonReview, jobReasonMerge) {
		pushedHeadSHA = ""
	}
	var rows []gitActionRow
	if err := q.Select(ctx, &rows, `SELECT a.* FROM runner_git_actions a
		WHERE a.issue_id = ? AND a.state = 'canceled'
			AND a.detail NOT IN ('covered by merge', 'retargeted to default branch', 'already up to date')
			AND NOT EXISTS (SELECT 1 FROM runner_git_actions n
				WHERE n.repo_id = a.repo_id AND n.pr_number = a.pr_number AND n.kind = a.kind
					AND (n.state IN ('queued', 'sent')
						OR (n.expected_head = a.expected_head AND n.target_sha = a.target_sha AND n.state IN ('done', 'failed'))))
		ORDER BY a.updated_at DESC, a.id DESC`, *ended.IssueID); err != nil || len(rows) == 0 {
		return err
	}
	seen := map[string]bool{}
	for _, act := range rows {
		key := fmt.Sprintf("%s:%d:%s", act.RepoID, act.PRNumber, act.Kind)
		if seen[key] {
			continue
		}
		seen[key] = true
		if pushedHeadSHA != "" && pushedHeadSHA != act.ExpectedHead {
			continue
		}
		if _, err := s.requeueDeferredGitAction(ctx, q, act, true); err != nil {
			return err
		}
	}
	return nil
}

// queueActiveJobSyncInput delivers a conflict or default-branch-moved input to an open job
// so the runner fetches and offers the merge at the safe boundary between two turns.
func (s *Service) queueActiveJobSyncInput(ctx context.Context, q *store.Q, j AgentJob, kind, targetBranch, targetSHA string, conflict bool) error {
	groupKey := kind + ":" + targetSHA
	var exists bool
	if err := q.Get(ctx, &exists, `SELECT EXISTS (SELECT 1 FROM agent_job_inputs
		WHERE job_id = ? AND kind = ? AND group_key = ?)`, j.ID, kind, groupKey); err != nil || exists {
		return err
	}
	now := s.clock().UnixMilli()
	body := fmt.Sprintf("Branch %s moved to %s while you were working. The runner will merge it into your worktree before your next turn.", targetBranch, shortSHA(targetSHA))
	if conflict {
		body = fmt.Sprintf("Branch %s moved to %s and has a conflict with your pull request. The runner will attempt the merge into your worktree before your next turn; resolve any conflicts carefully without losing the other changes.", targetBranch, shortSHA(targetSHA))
	}
	if err := q.Exec(ctx, `UPDATE agent_jobs SET merge_default = TRUE WHERE id = ?`, j.ID); err != nil {
		return err
	}
	if err := q.Insert(ctx, "agent_job_inputs", "id, job_id, kind, group_key, body, created_at",
		store.NewID(), j.ID, kind, groupKey, body, now); err != nil {
		return err
	}
	if err := s.publishJob(ctx, q, j.ID, deref(j.IssueID), j.ProjectID, "job.changed", nil); err != nil {
		return err
	}
	s.wakeRunners(q, deref(j.RunnerID))
	return nil
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func gitActionHasDrainJob(ctx context.Context, q *store.Q, runnerID, drainInstance, issueID, branch string) (bool, error) {
	if drainInstance == "" {
		return false, nil
	}
	var busy bool
	err := q.Get(ctx, &busy, `SELECT EXISTS (
		SELECT 1 FROM agent_jobs j
		WHERE j.runner_id = ? AND j.instance = ?
			AND (j.issue_id = ? OR (? <> '' AND j.branch = ?))
	)`, runnerID, drainInstance, issueID, branch, branch)
	return busy, err
}

// laterHold keeps the newest time, also when two processes of the runner ask at once.
const laterHold = ` ON CONFLICT (action_id) DO UPDATE SET held_at = excluded.held_at WHERE runner_git_action_holds.held_at < excluded.held_at`

func holdGitAction(ctx context.Context, q *store.Q, id string, now int64) error {
	return q.Exec(ctx, `INSERT INTO runner_git_action_holds (action_id, held_at) VALUES (?, ?)`+laterHold, id, now)
}

func releaseHeldGitActions(ctx context.Context, q *store.Q, runnerID string, j AgentJob, now int64) error {
	if j.IssueID == nil && j.Branch == "" {
		return nil
	}
	const open = `INSERT INTO runner_git_action_holds (action_id, held_at)
		SELECT id, CAST(? AS BIGINT) FROM runner_git_actions
		WHERE runner_id = ? AND state IN ('queued', 'sent') AND created_at <= ?`
	if j.IssueID == nil {
		return q.Exec(ctx, open+` AND branch = ?`+laterHold, now, runnerID, now, j.Branch)
	}
	return q.Exec(ctx, open+` AND (issue_id = ? OR (? <> '' AND branch = ?))`+laterHold,
		now, runnerID, now, *j.IssueID, j.Branch, j.Branch)
}

func claimGitActions(ctx context.Context, q *store.Q, runnerID, drainInstance string, now int64) ([]RunnerGitActionRef, error) {
	var open bool
	if err := q.Get(ctx, &open, `SELECT EXISTS (SELECT 1 FROM runner_git_actions WHERE runner_id = ? AND state IN ('queued', 'sent'))`, runnerID); err != nil || !open {
		return nil, err
	}
	var expired []struct {
		ID      string `db:"id"`
		IssueID string `db:"issue_id"`
		Branch  string `db:"branch"`
	}
	if err := q.Select(ctx, &expired, `SELECT a.id, a.issue_id, a.branch FROM runner_git_actions a
		LEFT JOIN runner_git_action_holds h ON h.action_id = a.id
		WHERE a.runner_id = ? AND a.state IN ('queued', 'sent') AND COALESCE(h.held_at, a.created_at) < ? ORDER BY a.id`,
		runnerID, now-gitActionLife.Milliseconds()); err != nil {
		return nil, err
	}
	for _, r := range expired {
		busy, err := gitActionHasDrainJob(ctx, q, runnerID, drainInstance, r.IssueID, r.Branch)
		if err != nil {
			return nil, err
		}
		if busy {
			if err := holdGitAction(ctx, q, r.ID, now); err != nil {
				return nil, err
			}
			continue
		}
		if err := q.Exec(ctx, `UPDATE runner_git_actions SET state = 'failed', detail = 'The runner did not answer in time', updated_at = ?
			WHERE id = ? AND state IN ('queued', 'sent')`, now, r.ID); err != nil {
			return nil, err
		}
	}
	var runnerVersion string
	if err := q.Get(ctx, &runnerVersion, `SELECT version FROM runners WHERE id = ?`, runnerID); err != nil {
		return nil, err
	}
	oldNeutral := lacksNeutralBranch(runnerVersion)
	oldPush := lacksServerPush(runnerVersion)
	var rows []struct {
		ID            string `db:"id"`
		State         string `db:"state"`
		Kind          string `db:"kind"`
		RepoID        string `db:"repo_id"`
		BasePRNumber  *int64 `db:"base_pr_number"`
		IssueID       string `db:"issue_id"`
		ProjectID     string `db:"project_id"`
		IssueNumber   int64  `db:"issue_number"`
		ProjectKey    string `db:"project_key"`
		RepoName      string `db:"repo_name"`
		Private       bool   `db:"private"`
		Branch        string `db:"branch"`
		DefaultBranch string `db:"default_branch"`
		RepoBranch    string `db:"repo_branch"`
		TargetBranch  string `db:"target_branch"`
		ExpectedHead  string `db:"expected_head"`
		TargetSHA     string `db:"target_sha"`
		OldBaseSHA    string `db:"old_base_sha"`
		AuthorName    string `db:"author_name"`
		AuthorEmail   string `db:"author_email"`
	}
	if err := q.Select(ctx, &rows, `SELECT a.id, a.state, a.kind, a.repo_id, ap.base_pr_number, a.issue_id, a.project_id, i.number AS issue_number, p.key AS project_key,
		gr.name AS repo_name, gr.private, a.branch, gr.default_branch, COALESCE(gr.branch, '') AS repo_branch,
		a.target_branch, a.expected_head, a.target_sha, a.old_base_sha, a.author_name, a.author_email
		FROM runner_git_actions a
		JOIN issues i ON i.id = a.issue_id
		JOIN projects p ON p.id = a.project_id
		JOIN git_repos gr ON gr.id = a.repo_id
		LEFT JOIN agent_pulls ap ON ap.repo_id = a.repo_id AND ap.pr_number = a.pr_number
		WHERE a.runner_id = ? AND ((a.state = 'queued' AND a.not_before <= ?) OR (a.state = 'sent' AND a.updated_at < ?))
		ORDER BY a.not_before, a.id LIMIT 10`,
		runnerID, now, now-gitActionResend.Milliseconds()); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make([]RunnerGitActionRef, 0, len(rows))
	for _, r := range rows {
		if oldNeutral && matchesNeutralBranch(r.Branch, r.IssueID) {
			continue
		}
		// One that was never sent waits for a runner that can push. It expires like any
		// action that a runner does not take.
		if oldPush && r.State == "queued" {
			continue
		}
		busy, err := gitActionHasDrainJob(ctx, q, runnerID, drainInstance, r.IssueID, r.Branch)
		if err != nil {
			return nil, err
		}
		if busy {
			if err := holdGitAction(ctx, q, r.ID, now); err != nil {
				return nil, err
			}
			continue
		}
		formerKeys, err := projectFormerKeys(ctx, q, r.ProjectID)
		if err != nil {
			return nil, err
		}
		if err := markGitActionRelayed(ctx, q, r.ID); err != nil {
			return nil, err
		}
		if err := q.Exec(ctx, `UPDATE runner_git_actions SET state = 'sent', updated_at = ? WHERE id = ?`, now, r.ID); err != nil {
			return nil, err
		}
		defBranch := firstNonEmpty(r.RepoBranch, r.DefaultBranch)
		var squashBases []RunnerSquashBase
		if r.Kind == "retarget" || (r.Kind == "follow" && r.TargetBranch == defBranch) {
			var preferPR int64
			if r.BasePRNumber != nil {
				preferPR = *r.BasePRNumber
			}
			squashBases, err = loadSquashBaseCandidates(ctx, q, r.RepoID, preferPR)
			if err != nil {
				return nil, err
			}
		}
		oldBaseSHA := r.OldBaseSHA
		if r.Kind == "retarget" {
			oldBaseSHA = ""
		}
		out = append(out, RunnerGitActionRef{
			ID:            r.ID,
			Kind:          r.Kind,
			IssueID:       r.IssueID,
			IssueKey:      issueKey(r.ProjectKey, r.IssueNumber),
			FormerKeys:    formerKeys,
			RepoName:      r.RepoName,
			Private:       new(r.Private),
			CloneURL:      github.RepoURL(r.RepoName) + ".git",
			Branch:        r.Branch,
			DefaultBranch: defBranch,
			TargetBranch:  r.TargetBranch,
			ExpectedHead:  r.ExpectedHead,
			TargetSHA:     r.TargetSHA,
			OldBaseSHA:    oldBaseSHA,
			SquashBases:   squashBases,
			AuthorName:    r.AuthorName,
			AuthorEmail:   r.AuthorEmail,
		})
	}
	return out, nil
}

func earliestGitActionWake(ctx context.Context, q *store.Q, runnerID string, now int64) (int64, error) {
	var earliest *int64
	err := q.Get(ctx, &earliest, `SELECT MIN(not_before) FROM runner_git_actions WHERE runner_id = ? AND state = 'queued' AND not_before > ?`, runnerID, now)
	if err != nil || earliest == nil {
		return 0, err
	}
	return *earliest, nil
}

// RunnerGitActionToken mints a short-lived single-repo token for a queued/sent git action.
func (s *Service) RunnerGitActionToken(ctx context.Context, ra RunnerActor, actionID string, in RunnerGitActionTokenInput) (RunnerGitTokenOutput, error) {
	if !oneOf(in.For, "read", "push") {
		return RunnerGitTokenOutput{}, invalid("for must be read or push")
	}
	target, _, err := s.gitActionGit(ctx, ra, actionID)
	if err != nil {
		return RunnerGitTokenOutput{}, err
	}
	level := "read"
	if in.For == "push" {
		work := PushWork{Kind: PushGitAction, ID: actionID}
		if in.ThroughServer {
			return s.pushThroughServer(ctx, ra, work, target)
		}
		if err := s.mayHoldWriteToken(ctx, work); err != nil {
			return RunnerGitTokenOutput{}, err
		}
		level = "write"
	}
	tok, err := s.targetToken(ctx, target, level)
	if err != nil {
		return RunnerGitTokenOutput{}, err
	}
	return RunnerGitTokenOutput{Token: tok.Token, ExpiresAt: tok.ExpiresAt.UnixMilli()}, nil
}

// gitActionGit checks that the git action may use its repository now, and returns the
// repository and the branch of the action.
func (s *Service) gitActionGit(ctx context.Context, ra RunnerActor, actionID string) (jobGitTarget, string, error) {
	var (
		target jobGitTarget
		branch string
	)
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var act gitActionRow
		if err := q.Get(ctx, &act, `SELECT * FROM runner_git_actions WHERE id = ? AND runner_id = ?`, actionID, ra.RunnerID); err != nil {
			return orNotFound(err)
		}
		if !oneOf(act.State, "queued", "sent") {
			return fail(http.StatusConflict, "wrong_state", "This git action is no longer active")
		}
		var p Project
		if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, act.ProjectID); err != nil {
			return orNotFound(err)
		}
		if !p.AgentsRun || p.ArchivedAt != nil || p.AgentsRights == rightsLocal {
			return fail(http.StatusForbidden, "forbidden", "Automated git writes are disabled for this project")
		}
		if setup, _, ok, err := gitActionAgent(ctx, q, p.ID, deref(act.AgentID)); err != nil {
			return err
		} else if !ok || deref(setup.RunnerID) != ra.RunnerID {
			return fail(http.StatusForbidden, "forbidden", "The agent may not change this pull request now")
		}
		is, err := loadIssue(ctx, q, act.IssueID)
		if err != nil {
			return orNotFound(err)
		}
		if is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil || oneOf(deref(is.AgentState), agentStopped, agentNeedsApproval) {
			return fail(http.StatusConflict, "wrong_state", "The issue is not open for automated updates")
		}
		var prState struct {
			State string `db:"state"`
			Fork  bool   `db:"fork"`
			Head  string `db:"head"`
		}
		if err := q.Get(ctx, &prState, `SELECT state, fork, COALESCE(head, '') AS head FROM git_changes WHERE repo_id = ? AND number = ?`, act.RepoID, act.PRNumber); store.NotFound(err) {
			return fail(http.StatusConflict, "wrong_state", "The pull request was not found")
		} else if err != nil {
			return err
		}
		if prState.Fork || !oneOf(prState.State, github.Open, github.Draft) {
			return fail(http.StatusConflict, "wrong_state", "The pull request is closed or from a fork")
		}
		if act.ExpectedHead != "" && prState.Head != "" && prState.Head != act.ExpectedHead {
			return fail(http.StatusConflict, "wrong_state", "The pull request moved since this action was queued")
		}
		var pushed bool
		if err := q.Get(ctx, &pushed, `SELECT EXISTS (SELECT 1 FROM agent_job_pushes
			WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND issue_id = ?)`,
			act.RepoID, act.PRNumber, act.ExpectedHead, act.IssueID); err != nil {
			return err
		}
		if !pushed {
			return fail(http.StatusConflict, "wrong_state", "The pull request head was not pushed by an agent")
		}
		fakeJob := AgentJob{RepoID: &act.RepoID, Branch: act.Branch}
		target, _, err = s.loadJobGitTarget(ctx, q, p, fakeJob, is)
		if err != nil {
			return err
		}
		if ok, vErr := isValidIssueBranch(ctx, q, act.IssueID, act.RepoID, target.DefaultBranch, act.Branch); vErr != nil {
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

// RunnerGitActionResult records the outcome of a runner-side follow merge.
func (s *Service) RunnerGitActionResult(ctx context.Context, ra RunnerActor, actionID string, in RunnerGitActionResultInput) error {
	if !oneOf(in.Status, "merged", "up_to_date", "conflict", "remote_moved", "missing", "deferred", "failed") {
		return invalid("Unknown git action status")
	}
	headOID := strings.ToLower(strings.TrimSpace(in.HeadOID))
	if headOID != "" && !github.CommitID.MatchString(headOID) {
		return invalid("head_oid must be a commit SHA")
	}
	targetOID := strings.ToLower(strings.TrimSpace(in.TargetOID))
	if targetOID != "" && !github.CommitID.MatchString(targetOID) {
		return invalid("target_oid must be a commit SHA")
	}
	detail, _ := line("Detail", in.Detail, 0, 300)
	now := s.clock().UnixMilli()

	var retargetRepo gitRepo
	var retargetPR int64
	var retargetBase string
	var failedReport *SelfError
	var requeueAfter *gitActionRow
	// containsTarget notes that the branch holds everything of its target now, by this merge
	// or by one that an agent made.
	containsTarget := func(q *store.Q, act gitActionRow) error {
		if act.Kind == "retarget" {
			retargetPR, retargetBase = act.PRNumber, act.TargetBranch
			return q.Get(ctx, &retargetRepo, `SELECT * FROM git_repos WHERE id = ?`, act.RepoID)
		}
		if targetOID == "" {
			return nil
		}
		return q.Exec(ctx, `UPDATE agent_pulls SET base_head_sha = ? WHERE repo_id = ? AND pr_number = ? AND base_pr_number IS NOT NULL AND base_branch = ?`,
			targetOID, act.RepoID, act.PRNumber, act.TargetBranch)
	}
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var act gitActionRow
		if err := q.Get(ctx, &act, `SELECT * FROM runner_git_actions WHERE id = ? AND runner_id = ?`, actionID, ra.RunnerID); err != nil {
			return orNotFound(err)
		}
		if oneOf(act.State, "done", "failed", "canceled") {
			return nil
		}
		var wsID string
		if err := q.Get(ctx, &wsID, `SELECT workspace_id FROM projects WHERE id = ?`, act.ProjectID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if err := q.Share(ctx, "workspaces", wsID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "issues", act.IssueID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "runners", ra.RunnerID); err != nil {
			return err
		}
		if err := q.Get(ctx, &act, `SELECT * FROM runner_git_actions WHERE id = ? AND runner_id = ?`, actionID, ra.RunnerID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if oneOf(act.State, "done", "failed", "canceled") {
			return nil
		}

		nextState := "done"
		switch in.Status {
		case "failed", "remote_moved", "missing":
			nextState = "failed"
		case "deferred":
			nextState = "canceled"
			if oneOf(detail, "covered by merge", "retargeted to default branch", "already up to date") {
				detail = "deferred: " + detail
			}
		}
		rawDetail := detail
		if detail == "" {
			detail = in.Status
		}
		if err := q.Exec(ctx, `UPDATE runner_git_actions SET state = ?, detail = ?, updated_at = ? WHERE id = ?`,
			nextState, detail, now, act.ID); err != nil {
			return err
		}
		if in.Status == "failed" {
			isSelfErr, err := isSelfErrorIssue(ctx, q, act.IssueID)
			if err != nil {
				return err
			}
			if !isSelfErr && !isExpectedRunnerGitActionRefusal(rawDetail) {
				var rv string
				_ = q.Get(ctx, &rv, `SELECT version FROM runners WHERE id = ?`, ra.RunnerID)
				failedReport = &SelfError{
					Source:        "runner",
					Title:         "Runner git " + act.Kind + " action failed",
					Detail:        classifyRunnerGitActionDetail(rawDetail),
					RunnerVersion: rv,
					At:            time.UnixMilli(now),
				}
			}
		}

		var p Project
		if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, act.ProjectID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		is, err := loadIssue(ctx, q, act.IssueID)
		if store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}

		switch in.Status {
		case "merged":
			if headOID == "" {
				return nil
			}
			if err := q.Exec(ctx, `INSERT INTO agent_job_pushes (issue_id, repo_id, pr_number, head_sha, agent_id, created_at)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (repo_id, pr_number, head_sha) DO NOTHING`,
				act.IssueID, act.RepoID, act.PRNumber, headOID, act.AgentID, now); err != nil {
				return err
			}
			if err := q.Exec(ctx, `UPDATE git_changes SET head = ?, changed_at = CASE WHEN changed_at < ? THEN ? ELSE changed_at END
				WHERE repo_id = ? AND number = ?`, headOID, now, now, act.RepoID, act.PRNumber); err != nil {
				return err
			}
			if err := q.Exec(ctx, `UPDATE agent_pulls SET head_sha = ?, head_seen_at = ?, default_red_checks = '', default_red_head = '', default_red_base = ''
				WHERE repo_id = ? AND pr_number = ?`, headOID, now, act.RepoID, act.PRNumber); err != nil {
				return err
			}
			if err := q.Exec(ctx, `UPDATE runner_git_actions SET state = 'canceled', detail = 'covered by merge', updated_at = ?
				WHERE repo_id = ? AND pr_number = ? AND kind = ? AND state = 'queued' AND target_sha = ?`,
				now, act.RepoID, act.PRNumber, act.Kind, firstNonEmpty(targetOID, act.TargetSHA)); err != nil {
				return err
			}
			if act.Kind == "retarget" {
				if err := q.Exec(ctx, `UPDATE runner_git_actions SET state = 'canceled', detail = 'retargeted to default branch', updated_at = ?
					WHERE repo_id = ? AND pr_number = ? AND kind = 'follow' AND state = 'queued'`,
					now, act.RepoID, act.PRNumber); err != nil {
					return err
				}
			}
			if err := containsTarget(q, act); err != nil {
				return err
			}
			if err := s.record(ctx, q, systemActor, issueEvent(p, is.ID, "issue.pull_followed").changed("head", optional(act.ExpectedHead), optional(headOID))); err != nil {
				return err
			}
			return s.askGitRepo(ctx, q, act.RepoID, false)

		case "up_to_date":
			if err := containsTarget(q, act); err != nil {
				return err
			}
			if targetOID != "" {
				return q.Exec(ctx, `UPDATE runner_git_actions SET state = 'canceled', detail = 'already up to date', updated_at = ?
					WHERE repo_id = ? AND pr_number = ? AND kind = 'follow' AND state = 'queued' AND target_sha = ?`,
					now, act.RepoID, act.PRNumber, targetOID)
			}
			return nil

		case "conflict":
			if act.AgentID != nil && *act.AgentID != "" {
				files := make([]string, 0, min(len(in.ConflictFiles), 40))
				for _, f := range in.ConflictFiles {
					cf, _ := line("File", cutRunes(f, 200), 0, 200)
					if cf != "" {
						files = append(files, cf)
					}
					if len(files) == 40 {
						break
					}
				}
				msg := fmt.Sprintf("Merging %s into %s produced conflicts", act.TargetBranch, act.Branch)
				if len(files) > 0 {
					msg += " in: " + strings.Join(files, ", ")
				}
				msg += ". Resolve the conflicts carefully without losing the other changes."
				if err := s.wakeAgentForPRIssue(ctx, q, p, is, act.RepoID, act.PRNumber, firstNonEmpty(headOID, act.ExpectedHead), act.Branch, *act.AgentID, "conflict", firstNonEmpty(targetOID, act.TargetSHA), msg, true); err != nil {
					return err
				}
			}
			if act.Reason == "before_merge" {
				return s.askGitRepo(ctx, q, act.RepoID, false)
			}
			return nil

		case "failed", "remote_moved", "missing":
			if act.Reason == "before_merge" {
				return s.askGitRepo(ctx, q, act.RepoID, false)
			}
			return nil

		case "deferred":
			var hasActiveJob bool
			if err := q.Get(ctx, &hasActiveJob, `SELECT EXISTS (SELECT 1 FROM agent_jobs
				WHERE issue_id = ? AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL)))`, act.IssueID); err != nil {
				return err
			}
			if !hasActiveJob {
				requeueAct := act
				requeueAfter = &requeueAct
			} else if act.Reason == "before_merge" {
				return s.askGitRepo(ctx, q, act.RepoID, false)
			}
			return nil
		}
		return nil
	})
	if err != nil {
		return err
	}
	if requeueAfter != nil {
		if rErr := s.DB.Tx(ctx, func(q *store.Q) error {
			var wsID string
			if err := q.Get(ctx, &wsID, `SELECT workspace_id FROM projects WHERE id = ?`, requeueAfter.ProjectID); store.NotFound(err) {
				return nil
			} else if err != nil {
				return err
			}
			if err := q.Share(ctx, "workspaces", wsID); err != nil {
				return err
			}
			if err := q.Lock(ctx, "issues", requeueAfter.IssueID); err != nil {
				return err
			}
			queued, err := s.requeueDeferredGitAction(ctx, q, *requeueAfter, false)
			if err != nil {
				return err
			}
			if !queued && requeueAfter.Reason == "before_merge" {
				return s.askGitRepo(ctx, q, requeueAfter.RepoID, false)
			}
			return nil
		}); rErr != nil {
			s.Log.Warn("requeuing deferred git action failed", "action", actionID, "err", rErr)
		}
	}
	if retargetPR > 0 {
		s.retargetGitHubPullBase(ctx, retargetRepo, retargetPR, retargetBase)
	}
	if failedReport != nil {
		s.recordSelfErrorSafely(ctx, *failedReport)
	}
	return nil
}

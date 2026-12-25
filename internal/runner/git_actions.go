package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func (r *Runner) handleGitActions(ctx context.Context, actions []GitAction) {
	for _, act := range actions {
		go r.runGitAction(ctx, act)
	}
}

func (r *Runner) findActiveJobForIssue(issueID, issueKey string) *runningJob {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rj := range r.active {
		if issueID != "" && rj.job.Issue.ID == issueID {
			return rj
		}
		if issueID == "" && issueKey != "" && strings.EqualFold(rj.job.Issue.Key, issueKey) {
			return rj
		}
	}
	return nil
}

func (r *Runner) runGitAction(ctx context.Context, act GitAction) {
	if _, busy := r.gitActions.LoadOrStore(act.ID, true); busy {
		return
	}
	defer r.gitActions.Delete(act.ID)

	red := newRedactor(r.cfg.Token)
	defer red.Clear()
	report := func(res GitActionResult) {
		res.Detail = red.Scrub(singleLine(res.Detail, 300))
		_ = r.client.ReportGitAction(ctx, act.ID, res)
		r.wakePoll()
	}

	if act.Kind != "follow" && act.Kind != "retarget" {
		report(GitActionResult{Status: "failed", TargetOID: act.TargetSHA, Detail: "unknown git action"})
		return
	}
	if err := repo.ValidateRepoName(act.RepoName); err != nil {
		report(GitActionResult{Status: "failed", TargetOID: act.TargetSHA, Detail: err.Error()})
		return
	}
	if _, _, err := repo.ValidateCloneURL(act.CloneURL); err != nil {
		report(GitActionResult{Status: "failed", TargetOID: act.TargetSHA, Detail: err.Error()})
		return
	}
	if err := repo.ValidateJobBranchAny(act.Branch, act.IssueKey, act.DefaultBranch, act.FormerKeys); err != nil {
		report(GitActionResult{Status: "failed", TargetOID: act.TargetSHA, Detail: err.Error()})
		return
	}

	if rj := r.findActiveJobForIssue(act.IssueID, act.IssueKey); rj != nil {
		rj.requestTargetSync(act.TargetBranch, act.TargetSHA)
		report(GitActionResult{Status: "deferred", TargetOID: act.TargetSHA, Detail: "active job will merge between turns"})
		return
	}

	issueLock := "issue:" + act.IssueID
	if act.IssueID == "" {
		issueLock = "key:" + act.IssueKey
	}
	if !r.tryReserveIssueOnly(issueLock, "git-action:"+act.ID) {
		if rj := r.findActiveJobForIssue(act.IssueID, act.IssueKey); rj != nil {
			rj.requestTargetSync(act.TargetBranch, act.TargetSHA)
		}
		report(GitActionResult{Status: "deferred", TargetOID: act.TargetSHA, Detail: "issue is busy"})
		return
	}
	defer r.releaseIssue(issueLock, "git-action:"+act.ID)

	readTok, err := r.client.GitActionToken(ctx, act.ID, "read")
	if err != nil {
		report(GitActionResult{Status: "failed", TargetOID: act.TargetSHA, Detail: err.Error()})
		return
	}
	if err := repo.ValidateToken(readTok.Token); err != nil {
		report(GitActionResult{Status: "failed", TargetOID: act.TargetSHA, Detail: "invalid read token"})
		return
	}
	red.Add(readTok.Token)

	var res repo.FollowResult
	if act.Kind == "retarget" {
		res, err = r.repo.RetargetOntoDefault(ctx, repo.RetargetRequest{
			RepoName:      act.RepoName,
			CloneURL:      act.CloneURL,
			DefaultBranch: act.DefaultBranch,
			Branch:        act.Branch,
			IssueKey:      act.IssueKey,
			FormerKeys:    act.FormerKeys,
			ExpectedHead:  act.ExpectedHead,
			OldBaseSHA:    act.OldBaseSHA,
			AuthorName:    act.AuthorName,
			AuthorEmail:   act.AuthorEmail,
			ReadToken:     readTok.Token,
			GetPushToken: func(pctx context.Context) (string, error) {
				tok, pErr := r.client.GitActionToken(pctx, act.ID, "push")
				if pErr != nil {
					return "", pErr
				}
				red.Add(tok.Token)
				return tok.Token, nil
			},
		})
	} else {
		res, err = r.repo.FollowMerge(ctx, repo.FollowRequest{
			RepoName:      act.RepoName,
			CloneURL:      act.CloneURL,
			DefaultBranch: act.DefaultBranch,
			TargetBranch:  act.TargetBranch,
			Branch:        act.Branch,
			IssueKey:      act.IssueKey,
			FormerKeys:    act.FormerKeys,
			ExpectedHead:  act.ExpectedHead,
			AuthorName:    act.AuthorName,
			AuthorEmail:   act.AuthorEmail,
			ReadToken:     readTok.Token,
			GetPushToken: func(pctx context.Context) (string, error) {
				tok, pErr := r.client.GitActionToken(pctx, act.ID, "push")
				if pErr != nil {
					return "", pErr
				}
				red.Add(tok.Token)
				return tok.Token, nil
			},
		})
	}
	if err != nil {
		report(GitActionResult{Status: "failed", TargetOID: act.TargetSHA, Detail: err.Error()})
		return
	}
	report(GitActionResult{
		Status:        res.Status,
		HeadOID:       res.HeadOID,
		TargetOID:     res.TargetOID,
		ConflictFiles: res.ConflictFiles,
		Detail:        res.Detail,
	})
}

func (r *Runner) tryReserveIssueOnly(issueKey, holder string) bool {
	r.wtMu.Lock()
	defer r.wtMu.Unlock()
	if cur, busy := r.inUseIssues[issueKey]; busy && cur != holder {
		return false
	}
	if _, cleaning := r.cleaningIssues[issueKey]; cleaning {
		return false
	}
	r.inUseIssues[issueKey] = holder
	return true
}

func (j *runningJob) requestTargetSync(targetBranch, targetSHA string) {
	if j.job.Repo == nil || j.isReview() {
		return
	}
	j.stateMu.Lock()
	j.pendingSyncNeeded = true
	if targetBranch != "" {
		j.pendingSyncBranch = targetBranch
	}
	if targetSHA != "" {
		j.pendingSyncSHA = targetSHA
	}
	j.stateMu.Unlock()
	select {
	case j.inboxCh <- struct{}{}:
	default:
	}
}

func (j *runningJob) hasPendingTargetSync() bool {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	return j.pendingSyncNeeded || len(j.pendingSyncInputs) > 0
}

func (j *runningJob) takePendingSync() (targetBranch string, items []InputItem, needed bool) {
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	needed = j.pendingSyncNeeded || len(j.pendingSyncInputs) > 0
	if !needed {
		return "", nil, false
	}
	targetBranch = j.pendingSyncBranch
	if targetBranch == "" && j.job.Repo != nil {
		targetBranch = j.job.Repo.DefaultBranch
	}
	items = j.pendingSyncInputs
	j.pendingSyncInputs = nil
	j.pendingSyncNeeded = false
	j.pendingSyncBranch = ""
	j.pendingSyncSHA = ""
	return targetBranch, items, true
}

// syncTargetBetweenTurns fetches the updated target branch (and job branch) and
// offers the merge inside the worktree at a safe point between two turns.
// Returns didContinue=true when a conflict turn was sent to the active session.
func (j *runningJob) syncTargetBetweenTurns(session program.Session, isFinal bool) (bool, error) {
	targetBranch, items, needed := j.takePendingSync()
	if !needed || j.job.Repo == nil {
		return false, nil
	}
	ackAll := func() {
		for _, it := range items {
			j.markInputSent(it.ID)
			j.markInputDelivered(it.ID)
		}
	}
	wtKey := j.worktreeKey()
	if _, open := j.runner.worktreeConflicts(wtKey); len(open) > 0 {
		// Existing unresolved conflicts already wait for the agent to finish them first.
		ackAll()
		return false, nil
	}

	readTok, err := j.getGitTokenWithRetry("read")
	if err != nil {
		j.recordStep(StepStatus, "Sync skipped", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		ackAll()
		if isFinal && j.job.Project.Rights != RightsLocal {
			return false, j.pushAndPR(true)
		}
		return false, nil
	}
	j.redactor.Add(readTok)

	targetOID, remoteBranchOID, err := j.runner.repo.FetchTargetAndBranch(
		j.ctx,
		j.job.Repo.Name,
		j.job.Repo.CloneURL,
		j.job.Repo.DefaultBranch,
		targetBranch,
		j.job.Repo.Branch,
		j.job.Issue.Key,
		j.job.Issue.FormerKeys,
		readTok,
	)
	if err != nil {
		j.recordStep(StepStatus, "Sync skipped", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		ackAll()
		if isFinal && j.job.Project.Rights != RightsLocal {
			return false, j.pushAndPR(true)
		}
		return false, nil
	}

	if remoteBranchOID != "" {
		if err := j.integrateTarget(remoteBranchOID, j.job.Repo.Branch, true); err != nil {
			ackAll()
			return false, err
		}
	}
	if _, open := j.runner.worktreeConflicts(wtKey); len(open) == 0 && targetOID != "" {
		if err := j.integrateTarget(targetOID, targetBranch, false); err != nil {
			ackAll()
			return false, err
		}
	}

	_, conflicts := j.runner.worktreeConflicts(wtKey)
	if len(conflicts) > 0 {
		if j.conflictTurns < maxConflictTurns {
			if reason, _ := j.stopInfo(); reason == stopNone && j.currentDeadline().Sub(j.runner.now()) >= 30*time.Second {
				prompt := conflictTurnPrompt(j.job.Issue.Key, targetBranch, conflicts)
				sendCtx, sendCancel := context.WithTimeout(j.ctx, 15*time.Second)
				now, sendErr := session.Send(sendCtx, prompt)
				sendCancel()
				if sendErr == nil {
					j.conflictTurns++
					for _, it := range items {
						j.markInputSent(it.ID)
						if now {
							j.markInputDelivered(it.ID)
						} else {
							j.stateMu.Lock()
							j.queuedInputs = append(j.queuedInputs, queuedInput{id: it.ID, text: prompt})
							j.stateMu.Unlock()
						}
					}
					j.recordStep(StepStatus, "Conflict turn started", strings.Join(conflicts, ", "), j.runner.now(), 0)
					return true, nil
				}
			}
		}
		ackAll()
		return false, fmt.Errorf("%w: %s", repo.ErrConflicts, strings.Join(conflicts, ", "))
	}

	ackAll()
	if j.job.Project.Rights != RightsLocal {
		err := j.pushAndPR(isFinal)
		if errors.Is(err, repo.ErrRemoteMoved) && isFinal {
			return false, j.integrateAndRetryPush()
		}
		return false, err
	}
	return false, nil
}

func (j *runningJob) reportChangedPaths() {
	if j.job.Repo == nil || j.isReview() {
		return
	}
	j.stateMu.Lock()
	baseOID := j.state.BaseOID
	j.stateMu.Unlock()
	ctx, cancel := context.WithTimeout(j.ctx, 5*time.Second)
	defer cancel()
	paths, err := j.runner.repo.ChangedPaths(ctx, j.job.Repo.Name, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch, baseOID, j.job.Issue.FormerKeys)
	if err != nil {
		return
	}
	if err := j.runner.client.ReportPaths(ctx, j.job.ID, PathsRequest{Attempt: j.job.Attempt, Paths: paths}); err != nil {
		_ = j.handleAPIError(err)
	}
}

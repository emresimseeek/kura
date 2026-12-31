package runner

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func (r *Runner) handleGitActions(ctx context.Context, actions []GitAction) {
	for _, act := range actions {
		r.auxOps.Add(1)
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
	defer r.finishAuxOp()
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
	if err := repo.ValidateJobBranchFor(act.Branch, act.IssueID, act.IssueKey, act.DefaultBranch, act.FormerKeys); err != nil {
		report(GitActionResult{Status: "failed", TargetOID: act.TargetSHA, Detail: err.Error()})
		return
	}

	readOnlyJobID := ""
	if rj := r.findActiveJobForIssue(act.IssueID, act.IssueKey); rj != nil {
		if rj.isReadOnly() || rj.job.Reason == "merge" {
			readOnlyJobID = rj.job.ID
		} else if rj.job.Repo != nil {
			rj.noteSyncSquashBases(act.TargetBranch, act.SquashBases)
			rj.requestTargetSync(act.TargetBranch, act.TargetSHA)
			report(GitActionResult{Status: "deferred", TargetOID: act.TargetSHA, Detail: "active job will merge between turns"})
			return
		}
	}

	issueLock := "issue:" + act.IssueID
	if act.IssueID == "" {
		issueLock = "key:" + act.IssueKey
	}
	if !r.tryReserveGitAction(issueLock, "git-action:"+act.ID, readOnlyJobID) {
		if rj := r.findActiveJobForIssue(act.IssueID, act.IssueKey); rj != nil && !rj.isReadOnly() && rj.job.Reason != "merge" && rj.job.Repo != nil {
			rj.noteSyncSquashBases(act.TargetBranch, act.SquashBases)
			rj.requestTargetSync(act.TargetBranch, act.TargetSHA)
			report(GitActionResult{Status: "deferred", TargetOID: act.TargetSHA, Detail: "active job will merge between turns"})
			return
		}
		report(GitActionResult{Status: "deferred", TargetOID: act.TargetSHA, Detail: "issue is busy"})
		return
	}
	defer r.releaseGitAction(issueLock, "git-action:"+act.ID)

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

	res, err := r.repo.FollowMerge(ctx, repo.FollowRequest{
		RepoName:      act.RepoName,
		CloneURL:      act.CloneURL,
		DefaultBranch: act.DefaultBranch,
		TargetBranch:  act.TargetBranch,
		Branch:        act.Branch,
		IssueID:       act.IssueID,
		IssueKey:      act.IssueKey,
		FormerKeys:    act.FormerKeys,
		Public:        !act.isPrivate(),
		ExpectedHead:  act.ExpectedHead,
		SquashBases:   act.SquashBases,
		AuthorName:    act.AuthorName,
		AuthorEmail:   act.AuthorEmail,
		ReadToken:     readTok.Token,
		GetPushAccess: func(pctx context.Context) (repo.PushAccess, error) {
			tok, pErr := r.client.GitActionToken(pctx, act.ID, "push")
			if pErr != nil {
				return repo.PushAccess{}, pErr
			}
			red.Add(tok.Token)
			access, pErr := r.client.pushAccess(tok)
			access.Again = r.pushPauses()
			red.Add(access.Token)
			return access, pErr
		},
	})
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
	if cur, busy := r.inUseIssues[issueKey]; busy && cur != holder {
		r.wtMu.Unlock()
		return false
	}
	if cur, busy := r.inUseGitActions[issueKey]; busy && cur != holder {
		r.wtMu.Unlock()
		return false
	}
	if _, cleaning := r.cleaningIssues[issueKey]; cleaning {
		r.wtMu.Unlock()
		return false
	}
	r.inUseIssues[issueKey] = holder
	r.wtMu.Unlock()

	fl, ok, err := repo.AcquireOwnerLock(ownerTableLockPath(r.stateDir), issueLockPath(r.stateDir, issueKey), false)
	if err != nil || !ok {
		r.releaseInMemoryJob(issueKey, "", holder)
		return false
	}
	r.ownerMu.Lock()
	r.ownedIssues[issueKey] = fl
	r.ownerMu.Unlock()
	return true
}

func (r *Runner) tryReserveGitAction(issueKey, holder, readOnlyJobID string) bool {
	r.wtMu.Lock()
	if cur, busy := r.inUseGitActions[issueKey]; busy && cur != holder {
		r.wtMu.Unlock()
		return false
	}
	if _, cleaning := r.cleaningIssues[issueKey]; cleaning {
		r.wtMu.Unlock()
		return false
	}
	cur := r.inUseIssues[issueKey]
	if cur != "" && cur != holder {
		if readOnlyJobID != "" && cur == readOnlyJobID {
			// FollowMerge never touches worktrees or refs/heads/<branch>, so it may run beside a read-only job.
			r.inUseGitActions[issueKey] = holder
			r.wtMu.Unlock()
			return true
		}
		r.wtMu.Unlock()
		return false
	}
	r.inUseIssues[issueKey] = holder
	r.inUseGitActions[issueKey] = holder
	r.wtMu.Unlock()

	fl, ok, err := repo.AcquireOwnerLock(ownerTableLockPath(r.stateDir), issueLockPath(r.stateDir, issueKey), false)
	if err != nil || !ok {
		r.wtMu.Lock()
		if r.inUseGitActions[issueKey] == holder {
			delete(r.inUseGitActions, issueKey)
		}
		if r.inUseIssues[issueKey] == holder {
			delete(r.inUseIssues, issueKey)
		}
		r.wtMu.Unlock()
		return false
	}
	r.ownerMu.Lock()
	r.ownedIssues[issueKey] = fl
	r.ownerMu.Unlock()
	return true
}

func (r *Runner) releaseGitAction(issueKey, holder string) {
	var issueLock *repo.FileLock
	r.wtMu.Lock()
	if r.inUseGitActions[issueKey] == holder {
		delete(r.inUseGitActions, issueKey)
	}
	releaseIssue := r.inUseIssues[issueKey] == holder
	if releaseIssue {
		delete(r.inUseIssues, issueKey)
	}
	r.wtMu.Unlock()
	if releaseIssue {
		r.ownerMu.Lock()
		issueLock = r.ownedIssues[issueKey]
		delete(r.ownedIssues, issueKey)
		r.ownerMu.Unlock()
		if issueLock != nil {
			repo.ReleaseOwnerLock(ownerTableLockPath(r.stateDir), issueLock)
		}
	}
}

func (j *runningJob) requestTargetSync(targetBranch, targetSHA string) {
	if j.job.Repo == nil || j.isReadOnly() || j.job.Reason == "merge" {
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

func (j *runningJob) noteSyncSquashBases(targetBranch string, bases []repo.SquashBase) {
	if j.job.Repo == nil || len(bases) == 0 || targetBranch != j.job.Repo.DefaultBranch {
		return
	}
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	seen := make(map[string]bool, len(j.syncSquashBases))
	for _, b := range j.syncSquashBases {
		seen[strings.ToLower(b.HeadSHA)+":"+strings.ToLower(b.SquashSHA)] = true
	}
	for _, b := range bases {
		key := strings.ToLower(b.HeadSHA) + ":" + strings.ToLower(b.SquashSHA)
		if seen[key] {
			continue
		}
		seen[key] = true
		j.syncSquashBases = append(j.syncSquashBases, b)
	}
}

func (j *runningJob) squashBasesFor(label string, isRemoteJobBranch bool) []repo.SquashBase {
	if j.job.Repo == nil || isRemoteJobBranch || label != j.job.Repo.DefaultBranch {
		return nil
	}
	j.stateMu.Lock()
	defer j.stateMu.Unlock()
	if len(j.syncSquashBases) == 0 {
		return j.job.Repo.SquashBases
	}
	out := make([]repo.SquashBase, 0, len(j.job.Repo.SquashBases)+len(j.syncSquashBases))
	seen := make(map[string]bool, len(j.job.Repo.SquashBases)+len(j.syncSquashBases))
	for _, b := range j.job.Repo.SquashBases {
		key := strings.ToLower(b.HeadSHA) + ":" + strings.ToLower(b.SquashSHA)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, b)
	}
	for _, b := range j.syncSquashBases {
		key := strings.ToLower(b.HeadSHA) + ":" + strings.ToLower(b.SquashSHA)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, b)
	}
	return out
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
// Returns didContinue=true when a conflict turn was sent to the active session,
// and sentNow reports whether Session.Send delivered it immediately.
func (j *runningJob) syncTargetBetweenTurns(session program.Session, isFinal bool) (bool, bool, error) {
	if j.job.Repo == nil {
		return false, false, nil
	}
	wtKey := j.worktreeKey()
	if _, open := j.runner.worktreeConflicts(wtKey); len(open) > 0 {
		// Existing unresolved conflicts wait for the agent to finish them first;
		// keep the pending sync so it runs once the conflict is committed.
		return false, false, nil
	}
	targetBranch, items, needed := j.takePendingSync()
	if !needed {
		return false, false, nil
	}
	ackAll := func() {
		for _, it := range items {
			j.markInputSent(it.ID)
			j.markInputDelivered(it.ID)
		}
	}

	readTok, err := j.getGitTokenWithRetry("read")
	if err != nil {
		j.recordStep(StepStatus, "Sync skipped", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		ackAll()
		if isFinal && j.job.Project.Rights != RightsLocal {
			return false, false, j.pushWithRetries(true)
		}
		return false, false, nil
	}
	j.redactor.Add(readTok)

	targetOID, remoteBranchOID, err := j.runner.repo.FetchTargetAndBranchFor(
		j.ctx,
		j.job.Repo.Name,
		j.job.Repo.CloneURL,
		j.job.Repo.DefaultBranch,
		targetBranch,
		j.job.Repo.Branch,
		j.job.Issue.ID,
		j.job.Issue.Key,
		j.job.Issue.FormerKeys,
		readTok,
	)
	if err != nil {
		j.recordStep(StepStatus, "Sync skipped", j.redactor.Scrub(err.Error()), j.runner.now(), 0)
		ackAll()
		if isFinal && j.job.Project.Rights != RightsLocal {
			return false, false, j.pushWithRetries(true)
		}
		return false, false, nil
	}

	if remoteBranchOID != "" {
		if err := j.integrateTarget(remoteBranchOID, j.job.Repo.Branch, true); err != nil {
			ackAll()
			return false, false, err
		}
	}
	if _, open := j.runner.worktreeConflicts(wtKey); len(open) == 0 && targetOID != "" {
		if err := j.integrateTarget(targetOID, targetBranch, false); err != nil {
			ackAll()
			return false, false, err
		}
	}

	_, conflicts := j.runner.worktreeConflicts(wtKey)
	if len(conflicts) > 0 {
		if j.conflictTurns < maxConflictTurns {
			if reason, _ := j.stopInfo(); reason == stopNone && j.currentDeadline().Sub(j.runner.now()) >= 30*time.Second {
				branch, defaultBranch := j.conflictBranchFallback(wtKey)
				prompt := conflictTurnPrompt(j.job.Issue.Key, branch, defaultBranch, conflicts)
				sendCtx, sendCancel := context.WithTimeout(j.ctx, 15*time.Second)
				now, sendErr := session.Send(sendCtx, prompt)
				sendCancel()
				if sendErr == nil {
					j.conflictTurns++
					ids := make([]string, 0, len(items))
					for _, it := range items {
						ids = append(ids, it.ID)
						j.markInputSent(it.ID)
						if now {
							j.markInputDelivered(it.ID)
						}
					}
					if !now && len(ids) > 0 {
						// The program reads the text once, for all of them together.
						j.stateMu.Lock()
						j.queuedInputs = append(j.queuedInputs, queuedInput{ids: ids, text: prompt})
						j.stateMu.Unlock()
					}
					j.recordStep(StepStatus, "Conflict turn started", strings.Join(conflicts, ", "), j.runner.now(), 0)
					return true, now, nil
				}
			}
		}
		ackAll()
		return false, false, fmt.Errorf("%w: %s", repo.ErrConflicts, strings.Join(conflicts, ", "))
	}

	ackAll()
	if j.job.Project.Rights != RightsLocal {
		return false, false, j.pushWithRetries(isFinal)
	}
	return false, false, nil
}

func (j *runningJob) reportChangedPaths() {
	if j.job.Repo == nil || j.isReadOnly() {
		return
	}
	j.stateMu.Lock()
	baseOID := j.state.BaseOID
	commits := j.agentCommitCountLocked()
	j.stateMu.Unlock()
	ctx, cancel := context.WithTimeout(j.ctx, 5*time.Second)
	defer cancel()
	paths, err := j.runner.repo.ChangedPathsFor(ctx, j.job.Repo.Name, j.job.Issue.ID, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch, baseOID, j.job.Issue.FormerKeys)
	if err != nil {
		return
	}
	req := PathsRequest{Attempt: j.job.Attempt, Paths: paths, CommitsCount: &commits}
	if stats, sErr := j.runner.repo.DiffStatsFor(ctx, j.job.Repo.Name, j.job.Issue.ID, j.job.Issue.Key, j.job.Repo.Branch, j.job.Repo.DefaultBranch, baseOID, j.job.Issue.FormerKeys); sErr == nil {
		req.FilesChanged = &stats.FilesChanged
		req.LinesAdded = &stats.LinesAdded
		req.LinesRemoved = &stats.LinesRemoved
	}
	if err := j.runner.client.ReportPaths(ctx, j.job.ID, req); err != nil {
		_ = j.handleAPIError(err)
	}
}

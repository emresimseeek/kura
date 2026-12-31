package runner

import (
	"context"
	"errors"
	"strings"

	"github.com/emresimseeek/kura/internal/runner/repo"
)

func (r *Runner) isWorktreeRunning(wtKey string, rec worktreeRecord) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rj := range r.active {
		if rj.wtKey != "" && rj.wtKey == wtKey {
			return true
		}
		if rec.Displaced {
			continue
		}
		if rec.IssueID != "" && rj.job.Issue.ID != "" {
			if rj.job.Issue.ID == rec.IssueID {
				return true
			}
			continue
		}
		if rec.IssueKey != "" && strings.EqualFold(rj.job.Issue.Key, rec.IssueKey) {
			return true
		}
		if idx := strings.LastIndexByte(rj.job.Issue.Key, '-'); idx > 0 {
			num := rj.job.Issue.Key[idx+1:]
			for _, fk := range rj.job.Issue.FormerKeys {
				if strings.EqualFold(fk+"-"+num, rec.IssueKey) {
					return true
				}
			}
		}
	}
	return false
}

func (r *Runner) findWorktreeRecord(issueKey, branch string) (string, worktreeRecord, bool, bool) {
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		wtMap = make(map[string]worktreeRecord, len(r.worktrees))
		for k, v := range r.worktrees {
			wtMap[k] = v
		}
		r.wtMu.Unlock()
	}
	var (
		foundKey string
		foundRec worktreeRecord
		count    int
	)
	for k, rec := range wtMap {
		if rec.isReview() {
			continue
		}
		// An issue has a second worktree after a fresh start; only the branch tells them apart.
		if strings.EqualFold(rec.IssueKey, issueKey) && rec.Branch == branch {
			foundKey = k
			foundRec = rec
			count++
		}
	}
	if count > 1 {
		return "", worktreeRecord{}, false, true
	}
	return foundKey, foundRec, count == 1, false
}

func (r *Runner) hasOtherWorktreeForBranch(excludeKey, repoName, branch string) bool {
	if repoName == "" || branch == "" {
		return false
	}
	wtMap, err := r.readWorktrees()
	if err != nil {
		r.wtMu.Lock()
		wtMap = make(map[string]worktreeRecord, len(r.worktrees))
		for k, v := range r.worktrees {
			wtMap[k] = v
		}
		r.wtMu.Unlock()
	}
	for k, rec := range wtMap {
		if k == excludeKey || rec.isReview() {
			continue
		}
		if strings.EqualFold(rec.RepoName, repoName) && rec.Branch == branch {
			return true
		}
	}
	return false
}

func (r *Runner) handleWorktreeActions(ctx context.Context, actions []WorktreeAction) {
	for _, act := range actions {
		r.auxOps.Add(1)
		go r.runWorktreeAction(ctx, act)
	}
}

// otherRepoDetail is reported for a worktree that would be pushed to another repository.
const otherRepoDetail = "The worktree belongs to another repository than the push would go to"

func (r *Runner) runWorktreeAction(ctx context.Context, act WorktreeAction) {
	defer r.finishAuxOp()
	reportWith := func(ok bool, detail, headSHA string) {
		detail = r.scrubRunnerToken(singleLine(detail, 240))
		_ = r.client.ReportWorktreeAction(ctx, act.ID, WorktreeActionResult{OK: ok, Detail: detail, HeadSHA: headSHA})
		r.wakePoll()
	}
	report := func(ok bool, detail string) { reportWith(ok, detail, "") }
	// The server sends an action again when it hears nothing about it.
	if _, busy := r.worktreeActions.LoadOrStore(act.ID, true); busy {
		return
	}
	defer r.worktreeActions.Delete(act.ID)
	key, rec, found, ambiguous := r.findWorktreeRecord(act.IssueKey, act.Branch)
	if ambiguous {
		report(false, "More than one worktree matches this issue key and branch")
		return
	}
	if !found {
		report(false, "Worktree not found on this runner")
		return
	}
	if r.isWorktreeRunning(key, rec) {
		report(false, "A job for this issue is running")
		return
	}
	done, ok := r.tryBeginCleanFor(rec.lockKey(), key)
	if !ok {
		report(false, "Worktree cleanup is already running")
		return
	}
	defer r.endClean(key, done)

	if r.isWorktreeRunning(key, rec) {
		report(false, "A job for this issue is running")
		return
	}

	switch act.Action {
	case "discard":
		if rec.Displaced && (rec.RepoName == "" || rec.Branch == "") {
			if act.Commits > 0 {
				report(false, "The worktree record is incomplete; confirm zero commits to discard")
				return
			}
			if _, err := r.repo.RemoveWorktreeDir(rec.storageKey()); err != nil {
				report(false, err.Error())
				return
			}
		} else {
			if n := r.repo.CountUnpushedCommitsFor(ctx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys); n > act.Commits {
				report(false, "The worktree has more unpushed commits than were confirmed")
				return
			}
			var err error
			if r.hasOtherWorktreeForBranch(key, rec.RepoName, rec.Branch) {
				_, err = r.repo.ForceRemoveWorktreeKeepRefFor(ctx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.storageKey(), rec.Branch, rec.DefaultBranch, rec.FormerKeys)
			} else {
				_, err = r.repo.ForceRemoveWorktreeAtFor(ctx, rec.RepoName, rec.IssueID, rec.IssueKey, rec.storageKey(), rec.Branch, rec.DefaultBranch, rec.FormerKeys)
			}
			if err != nil {
				report(false, err.Error())
				return
			}
		}
		r.builds.removeWorkCopy(ctx, key)
		_ = r.updateWorktrees(func(list map[string]worktreeRecord) bool {
			if _, ok := list[key]; !ok {
				return false
			}
			delete(list, key)
			return true
		})
		r.dropOwnHome(ctx, rec.IssueID)
		r.refreshDiskUsed(true)
		report(true, "Worktree removed")

	case "push":
		if rec.UnpushedReason == "missing worktree record" || rec.RepoName == "" || rec.Branch == "" {
			report(false, "Worktree record is missing or incomplete; only discard is possible")
			return
		}
		if rec.UnpushedReason == "uncommitted changes" {
			report(false, "Uncommitted changes remain in this worktree; only committed work can be pushed")
			return
		}
		tok, err := r.client.WorktreeGitToken(ctx, act.ID, rec.RepoName)
		if ae, ok := errors.AsType[*APIError](err); ok && ae.Code == "repo_mismatch" {
			report(false, otherRepoDetail)
			return
		}
		if err != nil {
			report(false, err.Error())
			return
		}
		if err := repo.ValidateToken(tok.Token); err != nil {
			report(false, "Invalid push token")
			return
		}
		through, err := r.client.pushAccess(tok)
		if err != nil {
			report(false, err.Error())
			return
		}
		// The commits of one repository must not land in another. An older server names
		// none: it gives a token that GitHub refuses for another repository.
		if through.URL != "" && !strings.EqualFold(tok.Repo, rec.RepoName) {
			report(false, otherRepoDetail)
			return
		}
		through.Again = r.pushPauses()
		cloneURL := "https://github.com/" + rec.RepoName + ".git"
		if r.worktreeCloneURL != nil {
			cloneURL = r.worktreeCloneURL(rec.RepoName)
		}
		res, err := r.repo.Push(ctx, repo.PushRequest{
			RepoName:          rec.RepoName,
			CloneURL:          cloneURL,
			DefaultBranch:     rec.DefaultBranch,
			Branch:            rec.Branch,
			IssueID:           rec.IssueID,
			IssueKey:          rec.IssueKey,
			FormerKeys:        rec.FormerKeys,
			BaseOID:           rec.BaseOID,
			ExpectedRemoteOID: rec.RemoteOID,
			PushToken:         tok.Token,
			Through:           through,
		})
		if err != nil {
			report(false, strings.ReplaceAll(err.Error(), tok.Token, "[redacted]"))
			return
		}
		_ = r.updateWorktrees(func(list map[string]worktreeRecord) bool {
			cur, exists := list[key]
			if !exists {
				return false
			}
			cur.RemoteOID = res.HeadOID
			cur.PushedHeadSHA = res.HeadOID
			cur.UnpushedReason = ""
			cur.UnpushedBytes = 0
			cur.UnpushedCommits = 0
			list[key] = cur
			return true
		})
		reportWith(true, "Pushed "+rec.Branch+" ("+shortOID(res.HeadOID)+")", res.HeadOID)

	default:
		report(false, "Unknown worktree action")
	}
}

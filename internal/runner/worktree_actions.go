package runner

import (
	"context"
	"strings"

	"github.com/emresimseeek/kura/internal/runner/repo"
)

func (r *Runner) isIssueKeyRunning(issueKey string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rj := range r.active {
		if strings.EqualFold(rj.job.Issue.Key, issueKey) {
			return true
		}
		if idx := strings.LastIndexByte(rj.job.Issue.Key, '-'); idx > 0 {
			num := rj.job.Issue.Key[idx+1:]
			for _, fk := range rj.job.Issue.FormerKeys {
				if strings.EqualFold(fk+"-"+num, issueKey) {
					return true
				}
			}
		}
	}
	return false
}

func (r *Runner) findWorktreeRecord(issueKey, branch string) (string, worktreeRecord, bool) {
	r.wtMu.Lock()
	defer r.wtMu.Unlock()
	for k, rec := range r.worktrees {
		if rec.WorktreeKey != "" && rec.IssueKey != "" && rec.WorktreeKey == rec.IssueKey+"-review" {
			continue
		}
		// An issue has a second worktree after a fresh start; only the branch tells them apart.
		if strings.EqualFold(rec.IssueKey, issueKey) && rec.Branch == branch {
			return k, rec, true
		}
	}
	return "", worktreeRecord{}, false
}

func (r *Runner) handleWorktreeActions(ctx context.Context, actions []WorktreeAction) {
	for _, act := range actions {
		go r.runWorktreeAction(ctx, act)
	}
}

func (r *Runner) runWorktreeAction(ctx context.Context, act WorktreeAction) {
	report := func(ok bool, detail string) {
		detail = r.scrubRunnerToken(singleLine(detail, 240))
		_ = r.client.ReportWorktreeAction(ctx, act.ID, WorktreeActionResult{OK: ok, Detail: detail})
		r.wakePoll()
	}
	// The server sends an action again when it hears nothing about it.
	if _, busy := r.worktreeActions.LoadOrStore(act.ID, true); busy {
		return
	}
	defer r.worktreeActions.Delete(act.ID)
	if r.isIssueKeyRunning(act.IssueKey) {
		report(false, "A job for this issue is running")
		return
	}
	key, rec, found := r.findWorktreeRecord(act.IssueKey, act.Branch)
	if !found {
		report(false, "Worktree not found on this runner")
		return
	}
	done, ok := r.tryBeginClean(key)
	if !ok {
		report(false, "Worktree cleanup is already running")
		return
	}
	defer r.endClean(key, done)

	if r.isIssueKeyRunning(act.IssueKey) {
		report(false, "A job for this issue is running")
		return
	}

	switch act.Action {
	case "discard":
		if n := r.repo.CountUnpushedCommits(ctx, rec.RepoName, rec.IssueKey, rec.Branch, rec.DefaultBranch, rec.BaseOID, rec.RemoteOID, rec.FormerKeys); n > act.Commits {
			report(false, "The worktree has more unpushed commits than were confirmed")
			return
		}
		if _, err := r.repo.ForceRemoveWorktreeAt(ctx, rec.RepoName, rec.IssueKey, rec.storageKey(), rec.Branch, rec.DefaultBranch, rec.FormerKeys); err != nil {
			report(false, err.Error())
			return
		}
		r.builds.removeWorkCopy(ctx, key)
		r.wtMu.Lock()
		delete(r.worktrees, key)
		_ = saveWorktrees(r.stateDir, r.worktrees)
		r.wtMu.Unlock()
		r.refreshDiskUsed(true)
		report(true, "Worktree removed")

	case "push":
		if rec.UnpushedReason == "uncommitted changes" {
			report(false, "Uncommitted changes remain in this worktree; only committed work can be pushed")
			return
		}
		tok, err := r.client.WorktreeGitToken(ctx, act.ID)
		if err != nil {
			report(false, err.Error())
			return
		}
		if err := repo.ValidateToken(tok.Token); err != nil {
			report(false, "Invalid push token")
			return
		}
		cloneURL := "https://github.com/" + rec.RepoName + ".git"
		res, err := r.repo.Push(ctx, repo.PushRequest{
			RepoName:          rec.RepoName,
			CloneURL:          cloneURL,
			DefaultBranch:     rec.DefaultBranch,
			Branch:            rec.Branch,
			IssueKey:          rec.IssueKey,
			FormerKeys:        rec.FormerKeys,
			BaseOID:           rec.BaseOID,
			ExpectedRemoteOID: rec.RemoteOID,
			PushToken:         tok.Token,
		})
		if err != nil {
			report(false, strings.ReplaceAll(err.Error(), tok.Token, "[redacted]"))
			return
		}
		r.wtMu.Lock()
		if cur, exists := r.worktrees[key]; exists {
			cur.RemoteOID = res.HeadOID
			cur.UnpushedReason = ""
			cur.UnpushedBytes = 0
			cur.UnpushedCommits = 0
			r.worktrees[key] = cur
			_ = saveWorktrees(r.stateDir, r.worktrees)
		}
		r.wtMu.Unlock()
		report(true, "Pushed "+rec.Branch+" ("+shortOID(res.HeadOID)+")")

	default:
		report(false, "Unknown worktree action")
	}
}

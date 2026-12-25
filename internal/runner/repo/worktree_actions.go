package repo

import (
	"context"
	"os"
	"strconv"
	"strings"
)

// CountUnpushedCommits returns the number of commits on refs/heads/<branch>
// that are not reachable from remoteOID (or baseOID when remoteOID is empty).
func (m *Manager) CountUnpushedCommits(ctx context.Context, repoName, issueKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) int {
	if err := ValidateJobBranchAny(branch, issueKey, defaultBranch, formerKeys); err != nil {
		return 0
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return 0
	}
	base := remoteOID
	if base == "" {
		base = baseOID
	}
	if !isHexOID(base) {
		return 0
	}
	unlock := m.lockRepo(repoName)
	defer unlock()
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return 0
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return 0
	}
	headOID, ok, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch)
	if err != nil || !ok || headOID == base {
		return 0
	}
	out, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "rev-list", "--count", base+".."+headOID)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// ForceRemoveWorktreeAt removes a worktree directory even when it has unpushed
// commits or uncommitted changes, and deletes refs/heads/<branch> in repos/<name>.git.
// Callers must only invoke this after explicit human confirmation.
func (m *Manager) ForceRemoveWorktreeAt(ctx context.Context, repoName, issueKey, worktreeKey, branch, defaultBranch string, formerKeys []string) (int64, error) {
	if err := ValidateJobBranchAny(branch, issueKey, defaultBranch, formerKeys); err != nil {
		return 0, err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return 0, err
	}
	if worktreeKey == "" {
		worktreeKey = issueKey
	}
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return 0, err
	}
	var freed int64
	exists, err := pathExistsNoFollow(wtPath)
	if err != nil {
		return 0, err
	}
	if exists {
		freed, _ = DirSize(wtPath)
		if err := os.RemoveAll(wtPath); err != nil {
			return 0, err
		}
	}
	unlock := m.lockRepo(repoName)
	defer unlock()
	m.removeSnapshotIndex(repoName, worktreeKey)
	if existsRepo, _ := pathExistsNoFollow(repoPath); existsRepo {
		_, _, _ = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", "-d", "refs/heads/"+branch)
	}
	return freed, nil
}

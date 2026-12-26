package repo

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
)

// CountUnpushedCommits returns the number of commits on refs/heads/<branch>
// that are not reachable from remoteOID (or baseOID when remoteOID is empty).
func (m *Manager) CountUnpushedCommits(ctx context.Context, repoName, issueKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) int {
	return m.CountUnpushedCommitsFor(ctx, repoName, "", issueKey, branch, defaultBranch, baseOID, remoteOID, formerKeys)
}

// CountUnpushedCommitsFor returns the number of unpushed commits accepting neutral or key-based issue branches.
func (m *Manager) CountUnpushedCommitsFor(ctx context.Context, repoName, issueID, issueKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) int {
	if err := ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch, formerKeys); err != nil {
		return 0
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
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
	return m.countUnpushedCommitsLocked(ctx, repoPath, issueKey, branch, defaultBranch, baseOID, remoteOID, formerKeys)
}

func (m *Manager) countUnpushedCommitsLocked(ctx context.Context, repoPath, issueKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) int {
	base := remoteOID
	if base == "" {
		base = baseOID
	}
	if !isHexOID(base) {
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
	return m.ForceRemoveWorktreeAtFor(ctx, repoName, "", issueKey, worktreeKey, branch, defaultBranch, formerKeys)
}

// ForceRemoveWorktreeAtFor removes a worktree directory accepting neutral or key-based issue branches.
func (m *Manager) ForceRemoveWorktreeAtFor(ctx context.Context, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch string, formerKeys []string) (int64, error) {
	return m.forceRemoveWorktree(ctx, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch, formerKeys, false)
}

// ForceRemoveWorktreeKeepRef removes a worktree directory and its metadata while
// leaving refs/heads/<branch> intact (used when another worktree still tracks it).
func (m *Manager) ForceRemoveWorktreeKeepRef(ctx context.Context, repoName, issueKey, worktreeKey, branch, defaultBranch string, formerKeys []string) (int64, error) {
	return m.ForceRemoveWorktreeKeepRefFor(ctx, repoName, "", issueKey, worktreeKey, branch, defaultBranch, formerKeys)
}

// ForceRemoveWorktreeKeepRefFor removes a worktree directory while keeping refs/heads/<branch>, accepting neutral branches.
func (m *Manager) ForceRemoveWorktreeKeepRefFor(ctx context.Context, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch string, formerKeys []string) (int64, error) {
	return m.forceRemoveWorktree(ctx, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch, formerKeys, true)
}

// RemoveWorktreeDir removes a worktree directory and its metadata without touching
// any bare repository ref (used for displaced folders whose record is missing).
func (m *Manager) RemoveWorktreeDir(worktreeKey string) (int64, error) {
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return 0, err
	}
	unlockWT := m.lockWorktree(worktreeKey)
	defer unlockWT()
	freed, err := m.removeWorktreeInRoot(worktreeKey, wtPath)
	if err != nil {
		return 0, err
	}
	m.removeWorktreeMeta(worktreeKey)
	return freed, nil
}

func (m *Manager) forceRemoveWorktree(ctx context.Context, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch string, formerKeys []string, keepRef bool) (int64, error) {
	if err := ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch, formerKeys); err != nil {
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
	unlockWT := m.lockWorktree(worktreeKey)
	defer unlockWT()
	freed, err := m.removeWorktreeInRoot(worktreeKey, wtPath)
	if err != nil {
		return 0, err
	}
	m.removeWorktreeMeta(worktreeKey)
	unlock := m.lockRepo(repoName)
	defer unlock()
	m.removeSnapshotIndex(repoName, worktreeKey)
	if !keepRef {
		if existsRepo, _ := pathExistsNoFollow(repoPath); existsRepo {
			if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err == nil {
				if err := m.sanitizeBareRepo(repoPath); err == nil {
					_, _, _ = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", "-d", "refs/heads/"+branch)
				}
			}
		}
	}
	return freed, nil
}

func (m *Manager) removeWorktreeInRoot(worktreeKey, wtPath string) (int64, error) {
	workRoot, err := os.OpenRoot(m.WorkDir)
	if err != nil {
		return 0, err
	}
	defer workRoot.Close()
	st, err := workRoot.Lstat(worktreeKey)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var freed int64
	if st.Mode()&os.ModeSymlink == 0 && st.IsDir() {
		freed, _ = DirSize(wtPath)
	}
	if err := removeTreeNoFollow(workRoot, worktreeKey); err != nil {
		return 0, err
	}
	return freed, nil
}

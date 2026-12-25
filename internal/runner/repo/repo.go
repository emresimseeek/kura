// Package repo manages bare repository clones, isolated per-issue working copies,
// runner-side commits, and isolated token-bearing fetch/push operations for kura runner.
package repo

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

var (
	// ErrRemoteMoved means the remote branch changed in a way that cannot be safely fast-forwarded.
	ErrRemoteMoved = errors.New("remote branch moved")
	// ErrTamperedWorktree means repository or worktree metadata was altered unsafely.
	ErrTamperedWorktree = errors.New("repository or worktree metadata was altered")
	// ErrPushRejected means the remote rejected the push.
	ErrPushRejected = errors.New("push rejected")
	// ErrConflicts means a merge left unresolved conflicts in the working copy.
	ErrConflicts = errors.New("merge conflicts")
	// ErrRemoteUnreachable means the remote git server could not be reached.
	ErrRemoteUnreachable = errors.New("remote unreachable")

	emailRe = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`)
	// Domains of agent program makers blocked from runner-picked commit messages.
	makerDomains = []string{
		"anthropic.com",
		"claude.ai",
		"claude.com",
		"openai.com",
		"chatgpt.com",
		"opencode.ai",
		"antigravity.google",
		"deepmind.google",
	}
	trailerPrefixes = []string{
		"co-authored-by:",
		"signed-off-by:",
		"generated with",
		"made-by:",
		"assisted-by:",
		"reviewed-by:",
	}
)

// CheckGitVersion verifies that git 2.38 or newer is installed (required for merge-tree --write-tree).
func (m *Manager) CheckGitVersion(ctx context.Context) error {
	out, _, err := m.gitRun(ctx, gitOpts{emptyHome: m.emptyHome}, "--version")
	if err != nil {
		return err
	}
	return checkGitVersionString(out)
}

func checkGitVersionString(out string) error {
	fields := strings.Fields(out)
	for i := 0; i < len(fields); i++ {
		if fields[i] == "version" && i+1 < len(fields) {
			parts := strings.Split(fields[i+1], ".")
			if len(parts) >= 2 {
				maj, err1 := strconv.Atoi(parts[0])
				minStr := parts[1]
				for j := 0; j < len(minStr); j++ {
					if minStr[j] < '0' || minStr[j] > '9' {
						minStr = minStr[:j]
						break
					}
				}
				minV, err2 := strconv.Atoi(minStr)
				if err1 == nil && err2 == nil {
					if maj > 2 || (maj == 2 && minV >= 38) {
						return nil
					}
					return fmt.Errorf("git 2.38 or newer is required for merge-tree --write-tree, found %s", fields[i+1])
				}
			}
		}
	}
	return fmt.Errorf("cannot determine git version from %q", strings.TrimSpace(out))
}

// Manager owns repos/, work/, and sync/ inside a runner directory.
type Manager struct {
	ReposDir  string
	WorkDir   string
	SyncDir   string
	emptyHome string
	gitPath   string

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewManager creates the runner git directories and returns a Manager.
func NewManager(reposDir, workDir, syncDir string) (*Manager, error) {
	emptyHome := filepath.Join(syncDir, ".empty-home")
	for _, d := range []string{reposDir, workDir, syncDir, emptyHome} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	return &Manager{
		ReposDir:  reposDir,
		WorkDir:   workDir,
		SyncDir:   syncDir,
		emptyHome: emptyHome,
		locks:     make(map[string]*sync.Mutex),
	}, nil
}

func (m *Manager) lockRepo(name string) func() {
	m.mu.Lock()
	rm, ok := m.locks[name]
	if !ok {
		rm = &sync.Mutex{}
		m.locks[name] = rm
	}
	m.mu.Unlock()
	rm.Lock()
	return rm.Unlock
}

func (m *Manager) tryLockRepo(name string) (func(), bool) {
	m.mu.Lock()
	rm, ok := m.locks[name]
	if !ok {
		rm = &sync.Mutex{}
		m.locks[name] = rm
	}
	m.mu.Unlock()
	if !rm.TryLock() {
		return nil, false
	}
	return rm.Unlock, true
}

// ListBareRepos returns validated repository names stored under ReposDir.
func (m *Manager) ListBareRepos() ([]string, error) {
	var out []string
	err := filepath.WalkDir(m.ReposDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if p == m.ReposDir {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".git") {
			rel, rErr := filepath.Rel(m.ReposDir, p)
			if rErr == nil {
				name := strings.TrimSuffix(filepath.ToSlash(rel), ".git")
				if ValidateRepoName(name) == nil {
					out = append(out, name)
				}
			}
			return fs.SkipDir
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

func (m *Manager) verifyNoWorktreeLinksToBare() error {
	entries, err := os.ReadDir(m.WorkDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		wtGit := filepath.Join(m.WorkDir, e.Name(), ".git")
		for _, alt := range []string{"objects/info/alternates", "objects/info/http-alternates"} {
			if _, err := os.Lstat(filepath.Join(wtGit, filepath.FromSlash(alt))); err == nil {
				return fmt.Errorf("%w: worktree %s has %s", ErrTamperedWorktree, e.Name(), alt)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// GCBareRepo packs and prunes loose objects older than 2 weeks inside a bare
// repository using the same lock as fetches. Returns ran=false when the repo is
// busy or missing.
func (m *Manager) GCBareRepo(ctx context.Context, repoName string) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return false, err
	}
	unlock, ok := m.tryLockRepo(repoName)
	if !ok {
		return false, nil
	}
	defer unlock()

	exists, err := pathExistsNoFollow(repoPath)
	if err != nil || !exists {
		return false, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return false, err
	}
	// Confirm worktrees remain standalone clones before pruning bare objects.
	if err := m.verifyNoWorktreeLinksToBare(); err != nil {
		return false, err
	}
	if _, _, err := m.gitRun(ctx, gitOpts{
		gitDir:      repoPath,
		emptyHome:   m.emptyHome,
		timeout:     gcGitTimeout,
		lowPriority: true,
	}, "gc", "--prune=2.weeks.ago"); err != nil {
		return false, err
	}
	return true, nil
}

func (m *Manager) repoPath(name string) (string, error) {
	if err := ValidateRepoName(name); err != nil {
		return "", err
	}
	p := filepath.Join(m.ReposDir, filepath.FromSlash(name)+".git")
	if !isWithin(m.ReposDir, p) {
		return "", fmt.Errorf("%w: repository path escapes repos dir", ErrInvalidName)
	}
	return p, nil
}

// WorktreePath returns the validated directory path for an issue key.
func (m *Manager) WorktreePath(issueKey string) (string, error) {
	if err := ValidateIssueKey(issueKey); err != nil {
		return "", err
	}
	p := filepath.Join(m.WorkDir, issueKey)
	if !isDirectChild(m.WorkDir, p) {
		return "", fmt.Errorf("%w: worktree path escapes work dir", ErrInvalidName)
	}
	return p, nil
}

// PrepareRequest describes how to prepare or reopen an issue working copy.
type PrepareRequest struct {
	RepoName      string
	CloneURL      string
	DefaultBranch string
	Branch        string
	IssueKey      string
	WorktreeKey   string
	FormerKeys    []string
	ReadOnly      bool
	ReadToken     string
}

// PrepareResult reports the prepared working copy and its baseline commit IDs.
type PrepareResult struct {
	WorktreeDir string
	DefaultOID  string
	// RemoteOID is non-empty when the job branch already existed on the remote.
	RemoteOID string
	// BaseOID is the commit the branch started from (RemoteOID if remote existed, else DefaultOID).
	BaseOID string
	// FastForwardDefault is true when a reused branch has no remote branch and no commits
	// beyond an older default branch commit, so the caller should fast-forward it.
	FastForwardDefault bool
	Reused             bool
}

// Prepare syncs the runner's bare repository safely and creates or validates work/<issueKey>.
// The agent's working copy is a standalone clone with no link or remote back to the runner's
// repository, so the agent can read git status/diff/log while the runner never trusts its .git.
func (m *Manager) Prepare(ctx context.Context, req PrepareRequest) (PrepareResult, error) {
	var res PrepareResult
	if err := ValidateJobBranchAny(req.Branch, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	u, allowHTTP, err := ValidateCloneURL(req.CloneURL)
	if err != nil {
		return res, err
	}
	if err := ValidateToken(req.ReadToken); err != nil {
		return res, err
	}
	repoPath, err := m.repoPath(req.RepoName)
	if err != nil {
		return res, err
	}
	wtKey := req.IssueKey
	if req.WorktreeKey != "" {
		wtKey = req.WorktreeKey
	}
	wtPath, err := m.WorktreePath(wtKey)
	if err != nil {
		return res, err
	}

	unlock := m.lockRepo(req.RepoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return res, err
	}
	wtExists, err := pathExistsNoFollow(wtPath)
	if err != nil {
		return res, err
	}
	if wtExists && req.ReadOnly {
		if err := os.RemoveAll(wtPath); err != nil {
			return res, err
		}
		wtExists = false
	}
	if wtExists {
		if err := validateWorkDir(wtPath); err != nil {
			return res, err
		}
	}

	defaultOID, remoteOID, err := m.syncBare(ctx, repoPath, u, allowHTTP, req.ReadToken, req.DefaultBranch, req.Branch)
	if err != nil {
		return res, err
	}
	res.WorktreeDir = wtPath
	res.DefaultOID = defaultOID
	res.RemoteOID = remoteOID
	if remoteOID != "" {
		res.BaseOID = remoteOID
	} else {
		res.BaseOID = defaultOID
	}

	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return res, err
	}

	// Ensure refs/heads/<branch> exists in the runner's bare repository.
	// When reusing an existing work directory, do not move refs/heads/<branch> here;
	// the caller runs Integrate so the branch and working files move together safely.
	localBranchRef := "refs/heads/" + req.Branch
	localOID, hasLocal, err := m.revParseCommit(ctx, repoPath, localBranchRef)
	if err != nil {
		return res, err
	}
	remoteRef := "refs/remotes/origin/" + req.Branch
	defaultRef := "refs/remotes/origin/" + req.DefaultBranch

	if wtExists {
		if !hasLocal {
			switch {
			case remoteOID != "":
				remoteBranchOID, ok, err := m.revParseCommit(ctx, repoPath, remoteRef)
				if err != nil || !ok {
					return res, fmt.Errorf("missing fetched remote branch %s", req.Branch)
				}
				if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, remoteBranchOID); err != nil {
					return res, err
				}
			default:
				defOID, ok, err := m.revParseCommit(ctx, repoPath, defaultRef)
				if err != nil || !ok {
					return res, fmt.Errorf("missing fetched default branch %s", req.DefaultBranch)
				}
				if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, defOID); err != nil {
					return res, err
				}
			}
		} else if remoteOID == "" {
			if defOID, ok, err := m.revParseCommit(ctx, repoPath, defaultRef); err == nil && ok && localOID != defOID {
				if anc, err := m.isAncestor(ctx, repoPath, localOID, defOID); err == nil && anc {
					res.FastForwardDefault = true
				}
			}
		}
		m.refreshWorktreeDefaultRef(ctx, repoPath, wtPath, req.DefaultBranch)
		res.Reused = true
		return res, nil
	}

	switch {
	case hasLocal && remoteOID != "":
		switch {
		case localOID == remoteOID:
		case func() bool { ok, _ := m.isAncestor(ctx, repoPath, localOID, remoteOID); return ok }():
			if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, remoteOID, localOID); err != nil {
				return res, err
			}
		case func() bool { ok, _ := m.isAncestor(ctx, repoPath, remoteOID, localOID); return ok }():
			// Local branch has unpushed commits on top of the remote branch; keep it.
		default:
			return res, fmt.Errorf("%w: local and remote %s have diverged", ErrRemoteMoved, req.Branch)
		}
	case hasLocal && remoteOID == "":
		// A branch with no own commits starts on the newest default branch commit.
		if defOID, ok, err := m.revParseCommit(ctx, repoPath, defaultRef); err == nil && ok && localOID != defOID {
			if anc, err := m.isAncestor(ctx, repoPath, localOID, defOID); err == nil && anc {
				if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, defOID, localOID); err != nil {
					return res, err
				}
				res.BaseOID = defOID
			}
		}
	case !hasLocal && remoteOID != "":
		remoteBranchOID, ok, err := m.revParseCommit(ctx, repoPath, remoteRef)
		if err != nil || !ok {
			return res, fmt.Errorf("missing fetched remote branch %s", req.Branch)
		}
		if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, remoteBranchOID); err != nil {
			return res, err
		}
	case !hasLocal:
		defOID, ok, err := m.revParseCommit(ctx, repoPath, defaultRef)
		if err != nil || !ok {
			return res, fmt.Errorf("missing fetched default branch %s", req.DefaultBranch)
		}
		if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, defOID); err != nil {
			return res, err
		}
	}

	// Create a standalone copy with no hardlinks and no common git folder with repos/<name>.git.
	if _, _, err := m.gitRun(ctx, gitOpts{
		allowFile: true,
		emptyHome: m.emptyHome,
	}, "clone", "--no-hardlinks", "--no-tags", "--no-recurse-submodules", "--single-branch", "--branch", req.Branch, "--", repoPath, wtPath); err != nil {
		_ = os.RemoveAll(wtPath)
		return res, err
	}
	// Provide the default branch locally in every worktree so git diff <default>...HEAD works offline.
	m.refreshWorktreeDefaultRef(ctx, repoPath, wtPath, req.DefaultBranch)
	// Strip the local remote reference so the agent's copy points nowhere.
	wtGitDir := filepath.Join(wtPath, ".git")
	_, _, _ = m.gitRun(ctx, gitOpts{gitDir: wtGitDir, emptyHome: m.emptyHome}, "remote", "remove", "origin")
	return res, nil
}

// refreshWorktreeDefaultRef refreshes refs/heads/<defaultBranch> inside wtPath from
// the runner's bare repository so offline diffs against the default branch stay current.
func (m *Manager) refreshWorktreeDefaultRef(ctx context.Context, repoPath, wtPath, defaultBranch string) {
	wtGitDir := filepath.Join(wtPath, ".git")
	_, _, _ = m.gitRun(ctx, gitOpts{
		gitDir:    wtGitDir,
		allowFile: true,
		emptyHome: m.emptyHome,
	}, "fetch", "--no-tags", "--", repoPath, "+refs/remotes/origin/"+defaultBranch+":refs/heads/"+defaultBranch)
}

// ReopenExisting validates an existing work directory on restart when the remote is unreachable.
func (m *Manager) ReopenExisting(ctx context.Context, repoName, issueKey, branch, defaultBranch string) (string, error) {
	return m.ReopenExistingAt(ctx, repoName, issueKey, issueKey, branch, defaultBranch)
}

// ReopenExistingAt validates an existing work directory at worktreeKey when the remote is unreachable.
func (m *Manager) ReopenExistingAt(ctx context.Context, repoName, issueKey, worktreeKey, branch, defaultBranch string) (string, error) {
	return m.ReopenExistingAny(ctx, repoName, issueKey, worktreeKey, branch, defaultBranch, nil)
}

// ReopenExistingAny validates an existing work directory accepting former project keys.
func (m *Manager) ReopenExistingAny(ctx context.Context, repoName, issueKey, worktreeKey, branch, defaultBranch string, formerKeys []string) (string, error) {
	if err := ValidateJobBranchAny(branch, issueKey, defaultBranch, formerKeys); err != nil {
		return "", err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return "", err
	}
	if worktreeKey == "" {
		worktreeKey = issueKey
	}
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return "", err
	}
	unlock := m.lockRepo(repoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return "", err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return "", err
	}
	if err := validateWorkDir(wtPath); err != nil {
		return "", err
	}
	if _, ok, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch); err != nil || !ok {
		return "", fmt.Errorf("local branch %s is missing", branch)
	}
	return wtPath, nil
}

// CommitRequest describes committing non-ignored changes from work/<issueKey> onto
// refs/heads/<branch> using only the runner's bare repository and a private index.
type CommitRequest struct {
	RepoName          string
	DefaultBranch     string
	Branch            string
	IssueKey          string
	WorktreeKey       string
	FormerKeys        []string
	Message           string
	AuthorName        string
	AuthorEmail       string
	MergeSecondParent string
	ConflictFiles     []string
	LeakAllow         []string
}

// CommitResult reports whether a new commit was created.
type CommitResult struct {
	Committed       bool
	HeadOID         string
	UnresolvedFiles []string
}

// ResetRequest describes restoring work/<issueKey> to refs/heads/<branch>.
type ResetRequest struct {
	RepoName      string
	DefaultBranch string
	Branch        string
	IssueKey      string
	WorktreeKey   string
	FormerKeys    []string
}

// ResetResult reports whether any working-tree changes were discarded.
type ResetResult struct {
	Changed bool
	Files   []string
}

// IntegrateRequest describes integrating target commit X into refs/heads/<branch>
// and work/<issueKey> while no program is running.
type IntegrateRequest struct {
	RepoName          string
	DefaultBranch     string
	Branch            string
	IssueKey          string
	WorktreeKey       string
	FormerKeys        []string
	TargetOID         string
	CommitMessage     string
	MergeMessage      string
	AuthorName        string
	AuthorEmail       string
	MergeSecondParent string
	ConflictFiles     []string
	LeakAllow         []string
}

// IntegrateResult reports the outcome of integrating a commit into the branch and worktree.
type IntegrateResult struct {
	HeadOID           string
	Changed           bool
	Merged            bool
	ResolvedConflicts bool
	Conflicts         bool
	SecondParent      string
	ConflictFiles     []string
}

// FetchRemoteBranch fetches refs/heads/<branch> (if present) into repos/<name>.git
// via an isolated bare directory and returns its remote commit ID.
func (m *Manager) FetchRemoteBranch(ctx context.Context, repoName, cloneURL, defaultBranch, branch, issueKey, token string) (string, bool, error) {
	return m.FetchRemoteBranchAny(ctx, repoName, cloneURL, defaultBranch, branch, issueKey, nil, token)
}

// FetchRemoteBranchAny fetches refs/heads/<branch> accepting former project keys.
func (m *Manager) FetchRemoteBranchAny(ctx context.Context, repoName, cloneURL, defaultBranch, branch, issueKey string, formerKeys []string, token string) (string, bool, error) {
	if err := ValidateJobBranchAny(branch, issueKey, defaultBranch, formerKeys); err != nil {
		return "", false, err
	}
	u, allowHTTP, err := ValidateCloneURL(cloneURL)
	if err != nil {
		return "", false, err
	}
	if err := ValidateToken(token); err != nil {
		return "", false, err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return "", false, err
	}
	unlock := m.lockRepo(repoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return "", false, err
	}
	_, remoteOID, err := m.syncBare(ctx, repoPath, u, allowHTTP, token, defaultBranch, branch)
	if err != nil {
		return "", false, err
	}
	return remoteOID, remoteOID != "", nil
}

// CommitTurn snapshots all non-ignored files from work/<issueKey> as a single commit
// on top of refs/heads/<branch> in repos/<name>.git, ignoring any .git directory inside
// the working copy. Returns Committed=false when nothing changed.
func (m *Manager) CommitTurn(ctx context.Context, req CommitRequest) (CommitResult, error) {
	var res CommitResult
	if err := ValidateJobBranchAny(req.Branch, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	repoPath, err := m.repoPath(req.RepoName)
	if err != nil {
		return res, err
	}
	wtKey := req.IssueKey
	if req.WorktreeKey != "" {
		wtKey = req.WorktreeKey
	}
	wtPath, err := m.WorktreePath(wtKey)
	if err != nil {
		return res, err
	}

	unlock := m.lockRepo(req.RepoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return res, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return res, err
	}
	if err := validateWorkDir(wtPath); err != nil {
		return res, err
	}
	return m.commitTurnLocked(ctx, repoPath, wtPath, req)
}

func (m *Manager) commitTurnLocked(ctx context.Context, repoPath, wtPath string, req CommitRequest) (CommitResult, error) {
	var res CommitResult
	if len(req.ConflictFiles) > 0 {
		var remaining []string
		for _, rel := range req.ConflictFiles {
			has, err := hasConflictMarkers(wtPath, rel)
			if err != nil {
				return res, err
			}
			if has {
				remaining = append(remaining, rel)
			}
		}
		if len(remaining) > 0 {
			res.UnresolvedFiles = remaining
			return res, fmt.Errorf("%w: %s", ErrConflicts, strings.Join(remaining, ", "))
		}
	}

	branchRef := "refs/heads/" + req.Branch
	parentOID, ok, err := m.revParseCommit(ctx, repoPath, branchRef)
	if err != nil {
		return res, err
	}
	if !ok {
		return res, fmt.Errorf("branch %s has no commit", req.Branch)
	}
	parentTree, err := m.revParseTree(ctx, repoPath, parentOID)
	if err != nil {
		return res, err
	}

	idxFile, err := m.newTempIndex()
	if err != nil {
		return res, err
	}
	defer os.Remove(idxFile)

	baseOpts := gitOpts{
		gitDir:    repoPath,
		workTree:  wtPath,
		indexFile: idxFile,
		dir:       wtPath,
		emptyHome: m.emptyHome,
	}
	if _, _, err := m.gitRun(ctx, baseOpts, "read-tree", parentOID); err != nil {
		return res, err
	}
	if _, _, err := m.gitRun(ctx, baseOpts, "add", "--all", "--", "."); err != nil {
		return res, err
	}
	treeOut, _, err := m.gitRun(ctx, baseOpts, "write-tree")
	if err != nil {
		return res, err
	}
	newTree := strings.TrimSpace(treeOut)
	if !isHexOID(newTree) {
		return res, fmt.Errorf("unexpected tree id")
	}
	if newTree == parentTree && req.MergeSecondParent == "" {
		res.HeadOID = parentOID
		return res, nil
	}
	if err := m.checkTreeLeaks(ctx, repoPath, parentTree, newTree, req.MergeSecondParent, req.LeakAllow); err != nil {
		return res, err
	}

	msg := strings.TrimSpace(stripTrailers(req.Message))
	if msg == "" {
		msg = req.IssueKey
	}
	name := cleanGitIdent(req.AuthorName)
	if name == "" {
		name = "Kura Agent"
	}
	email := cleanGitIdent(req.AuthorEmail)
	if email == "" {
		email = "noreply@kura.invalid"
	}
	commitArgs := []string{"commit-tree", newTree, "-p", parentOID}
	if req.MergeSecondParent != "" {
		if !isHexOID(req.MergeSecondParent) {
			return res, fmt.Errorf("invalid second parent commit id")
		}
		commitArgs = append(commitArgs, "-p", req.MergeSecondParent)
	}
	commitArgs = append(commitArgs, "-F", "-")
	commitOut, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
		stdin:     msg + "\n",
		extraEnv: []string{
			"GIT_AUTHOR_NAME=" + name,
			"GIT_AUTHOR_EMAIL=" + email,
			"GIT_COMMITTER_NAME=" + name,
			"GIT_COMMITTER_EMAIL=" + email,
		},
	}, commitArgs...)
	if err != nil {
		return res, err
	}
	commitOID := strings.TrimSpace(commitOut)
	if !isHexOID(commitOID) {
		return res, fmt.Errorf("unexpected commit id")
	}
	if _, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "update-ref", branchRef, commitOID, parentOID); err != nil {
		return res, err
	}
	res.Committed = true
	res.HeadOID = commitOID
	return res, nil
}

// ResetWorktree restores all tracked files and removes all non-ignored untracked
// files in work/<issueKey> to match refs/heads/<branch> in repos/<name>.git.
// Ignored files survive, and symlink parents are never traversed.
func (m *Manager) ResetWorktree(ctx context.Context, req ResetRequest) (ResetResult, error) {
	var res ResetResult
	if err := ValidateJobBranchAny(req.Branch, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	repoPath, err := m.repoPath(req.RepoName)
	if err != nil {
		return res, err
	}
	wtKey := req.IssueKey
	if req.WorktreeKey != "" {
		wtKey = req.WorktreeKey
	}
	wtPath, err := m.WorktreePath(wtKey)
	if err != nil {
		return res, err
	}

	unlock := m.lockRepo(req.RepoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return res, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return res, err
	}
	if err := validateWorkDir(wtPath); err != nil {
		return res, err
	}

	branchRef := "refs/heads/" + req.Branch
	headOID, ok, err := m.revParseCommit(ctx, repoPath, branchRef)
	if err != nil {
		return res, err
	}
	if !ok {
		return res, fmt.Errorf("branch %s has no commit", req.Branch)
	}

	idxFile, err := m.newTempIndex()
	if err != nil {
		return res, err
	}
	defer os.Remove(idxFile)

	baseOpts := gitOpts{
		gitDir:    repoPath,
		workTree:  wtPath,
		indexFile: idxFile,
		dir:       wtPath,
		emptyHome: m.emptyHome,
	}
	if _, _, err := m.gitRun(ctx, baseOpts, "read-tree", headOID); err != nil {
		return res, err
	}
	// Refresh stat info on the temporary index so unchanged files are not reported by diff-index.
	_, _, _ = m.gitRun(ctx, baseOpts, "update-index", "-q", "--refresh")

	untrackedRaw, errStr, _, err := m.gitRunBytes(ctx, baseOpts, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return res, fmt.Errorf("git ls-files: %w: %s", err, strings.TrimSpace(errStr))
	}
	var removes []string
	for _, tok := range bytes.Split(untrackedRaw, []byte{0}) {
		if len(tok) == 0 {
			continue
		}
		rel := string(tok)
		if strings.HasSuffix(rel, "/") {
			return res, fmt.Errorf("%w: unexpected untracked directory %q", ErrTamperedWorktree, rel)
		}
		if !isSafeRelTreePath(rel) {
			continue
		}
		removes = append(removes, rel)
	}

	diffRaw, errStr, _, err := m.gitRunBytes(ctx, baseOpts, "diff-index", "--name-status", "--no-renames", "-z", headOID)
	if err != nil {
		return res, fmt.Errorf("git diff-index: %w: %s", err, strings.TrimSpace(errStr))
	}
	var restores []string
	tokens := bytes.Split(diffRaw, []byte{0})
	for i := 0; i+1 < len(tokens); i += 2 {
		status := string(tokens[i])
		if status == "" {
			break
		}
		rel := string(tokens[i+1])
		if !isSafeRelTreePath(rel) {
			return res, fmt.Errorf("%w: unsafe path %q in worktree diff", ErrTamperedWorktree, rel)
		}
		restores = append(restores, rel)
	}

	if len(removes) == 0 && len(restores) == 0 {
		return res, nil
	}

	// Remove untracked files/symlinks first so a conflicting file or symlink cannot block restores.
	seen := make(map[string]bool, len(removes)+len(restores))
	for _, rel := range removes {
		if err := ensureNoSymlinkParents(wtPath, rel); err != nil {
			return res, err
		}
		dest := filepath.Join(wtPath, filepath.FromSlash(rel))
		if err := os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, err
		}
		pruneEmptyParents(wtPath, filepath.Dir(dest))
		if !seen[rel] {
			seen[rel] = true
			res.Files = append(res.Files, rel)
		}
	}

	if len(restores) > 0 {
		entries, err := m.readTreeEntries(ctx, repoPath, headOID)
		if err != nil {
			return res, err
		}
		var targets []blobTarget
		for _, rel := range restores {
			if err := ensureNoSymlinkParents(wtPath, rel); err != nil {
				return res, err
			}
			e, ok := entries[rel]
			if !ok || e.mode == "160000" {
				continue
			}
			targets = append(targets, blobTarget{
				oid:  e.oid,
				mode: e.mode,
				dest: filepath.Join(wtPath, filepath.FromSlash(rel)),
			})
			if !seen[rel] {
				seen[rel] = true
				res.Files = append(res.Files, rel)
			}
		}
		if err := m.streamBlobsToFiles(ctx, repoPath, wtPath, targets); err != nil {
			return res, err
		}
	}

	sort.Strings(res.Files)
	res.Changed = len(res.Files) > 0
	return res, nil
}

// Integrate brings req.TargetOID into refs/heads/<branch> and updates work/<issueKey>
// while no program runs, using only the runner's bare repository and a private index.
// Ignored files survive, and symlinks never lead writes outside work/<issueKey>.
func (m *Manager) Integrate(ctx context.Context, req IntegrateRequest) (IntegrateResult, error) {
	var res IntegrateResult
	if err := ValidateJobBranchAny(req.Branch, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	if !isHexOID(req.TargetOID) {
		return res, fmt.Errorf("invalid target commit id")
	}
	repoPath, err := m.repoPath(req.RepoName)
	if err != nil {
		return res, err
	}
	wtKey := req.IssueKey
	if req.WorktreeKey != "" {
		wtKey = req.WorktreeKey
	}
	wtPath, err := m.WorktreePath(wtKey)
	if err != nil {
		return res, err
	}

	unlock := m.lockRepo(req.RepoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return res, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return res, err
	}
	if err := validateWorkDir(wtPath); err != nil {
		return res, err
	}

	if _, ok, err := m.revParseCommit(ctx, repoPath, req.TargetOID); err != nil || !ok {
		return res, fmt.Errorf("target commit %s not found", req.TargetOID)
	}

	// Commit any uncommitted edits left in the working copy before integrating.
	comRes, err := m.commitTurnLocked(ctx, repoPath, wtPath, CommitRequest{
		RepoName:          req.RepoName,
		DefaultBranch:     req.DefaultBranch,
		Branch:            req.Branch,
		IssueKey:          req.IssueKey,
		Message:           req.CommitMessage,
		AuthorName:        req.AuthorName,
		AuthorEmail:       req.AuthorEmail,
		MergeSecondParent: req.MergeSecondParent,
		ConflictFiles:     req.ConflictFiles,
		LeakAllow:         req.LeakAllow,
	})
	if err != nil {
		return res, err
	}

	branchRef := "refs/heads/" + req.Branch
	localOID := comRes.HeadOID
	res.HeadOID = localOID
	res.ResolvedConflicts = comRes.Committed && len(req.ConflictFiles) > 0
	if localOID == req.TargetOID {
		return res, nil
	}
	targetInLocal, err := m.isAncestor(ctx, repoPath, req.TargetOID, localOID)
	if err != nil {
		return res, err
	}
	if targetInLocal {
		return res, nil
	}
	localInTarget, err := m.isAncestor(ctx, repoPath, localOID, req.TargetOID)
	if err != nil {
		return res, err
	}
	if localInTarget {
		if err := m.materializeTreeDiff(ctx, repoPath, wtPath, localOID, req.TargetOID); err != nil {
			return res, err
		}
		if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", branchRef, req.TargetOID, localOID); err != nil {
			return res, err
		}
		res.HeadOID = req.TargetOID
		res.Changed = true
		return res, nil
	}

	// Diverged: perform a three-way merge in memory/objects using git merge-tree --write-tree.
	raw, errStr, code, err := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "merge-tree", "--write-tree", "--name-only", "-z", "--", localOID, req.TargetOID)
	if code == 0 && err == nil {
		treeOID, _, _ := parseMergeTreeOutput(raw)
		if !isHexOID(treeOID) {
			return res, fmt.Errorf("unexpected merge-tree result")
		}
		msg := strings.TrimSpace(stripTrailers(req.MergeMessage))
		if msg == "" {
			msg = req.IssueKey + " merge"
		}
		name := cleanGitIdent(req.AuthorName)
		if name == "" {
			name = "Kura Agent"
		}
		email := cleanGitIdent(req.AuthorEmail)
		if email == "" {
			email = "noreply@kura.invalid"
		}
		mergeOut, _, err := m.gitRun(ctx, gitOpts{
			gitDir:    repoPath,
			emptyHome: m.emptyHome,
			stdin:     msg + "\n",
			extraEnv: []string{
				"GIT_AUTHOR_NAME=" + name,
				"GIT_AUTHOR_EMAIL=" + email,
				"GIT_COMMITTER_NAME=" + name,
				"GIT_COMMITTER_EMAIL=" + email,
			},
		}, "commit-tree", treeOID, "-p", localOID, "-p", req.TargetOID, "-F", "-")
		if err != nil {
			return res, err
		}
		mergeOID := strings.TrimSpace(mergeOut)
		if !isHexOID(mergeOID) {
			return res, fmt.Errorf("unexpected merge commit id")
		}
		if err := m.materializeTreeDiff(ctx, repoPath, wtPath, localOID, treeOID); err != nil {
			return res, err
		}
		if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", branchRef, mergeOID, localOID); err != nil {
			return res, err
		}
		res.HeadOID = mergeOID
		res.Changed = true
		res.Merged = true
		return res, nil
	}
	if code == 1 {
		treeOID, files, _ := parseMergeTreeOutput(raw)
		if !isHexOID(treeOID) {
			return res, fmt.Errorf("unexpected merge-tree conflict result")
		}
		if err := m.materializeTreeDiff(ctx, repoPath, wtPath, localOID, treeOID); err != nil {
			return res, err
		}
		res.HeadOID = localOID
		res.Changed = true
		res.Conflicts = true
		res.SecondParent = req.TargetOID
		res.ConflictFiles = files
		return res, nil
	}
	return res, fmt.Errorf("git merge-tree: %w: %s", err, strings.TrimSpace(errStr))
}

func parseMergeTreeOutput(raw []byte) (string, []string, string) {
	parts := bytes.Split(raw, []byte{0})
	if len(parts) == 0 {
		return "", nil, ""
	}
	treeOID := strings.TrimSpace(string(parts[0]))
	seen := make(map[string]bool)
	var files []string
	msgStart := len(parts)
	for i := 1; i < len(parts); i++ {
		if len(parts[i]) == 0 {
			msgStart = i + 1
			break
		}
		f := string(parts[i])
		if !seen[f] {
			seen[f] = true
			files = append(files, f)
		}
	}
	sort.Strings(files)
	var msg string
	if msgStart < len(parts) {
		msg = string(bytes.Join(parts[msgStart:], []byte("\n")))
	}
	return treeOID, files, msg
}

type treeEntry struct {
	mode string
	oid  string
}

func (m *Manager) materializeTreeDiff(ctx context.Context, repoPath, wtPath, oldOID, newTreeish string) error {
	raw, errStr, _, err := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "diff-tree", "-r", "--name-status", "--no-renames", "-z", oldOID, newTreeish)
	if err != nil {
		return fmt.Errorf("git diff-tree: %w: %s", err, strings.TrimSpace(errStr))
	}
	if len(raw) == 0 {
		return nil
	}
	tokens := bytes.Split(raw, []byte{0})
	var deletes []string
	var updates []string
	for i := 0; i+1 < len(tokens); i += 2 {
		status := string(tokens[i])
		if status == "" {
			break
		}
		rel := string(tokens[i+1])
		if !isSafeRelTreePath(rel) {
			return fmt.Errorf("%w: unsafe path %q in tree diff", ErrTamperedWorktree, rel)
		}
		if err := ensureNoSymlinkParents(wtPath, rel); err != nil {
			return err
		}
		if status == "D" {
			deletes = append(deletes, rel)
		} else {
			updates = append(updates, rel)
		}
	}

	var targets []blobTarget
	if len(updates) > 0 {
		entries, err := m.readTreeEntries(ctx, repoPath, newTreeish)
		if err != nil {
			return err
		}
		for _, rel := range updates {
			e, ok := entries[rel]
			if !ok || e.mode == "160000" {
				continue
			}
			targets = append(targets, blobTarget{
				oid:  e.oid,
				mode: e.mode,
				dest: filepath.Join(wtPath, filepath.FromSlash(rel)),
			})
		}
	}

	for _, rel := range deletes {
		dest := filepath.Join(wtPath, filepath.FromSlash(rel))
		if err := os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		pruneEmptyParents(wtPath, filepath.Dir(dest))
	}

	if err := m.streamBlobsToFiles(ctx, repoPath, wtPath, targets); err != nil {
		return err
	}
	return nil
}

func (m *Manager) readTreeEntries(ctx context.Context, repoPath, treeish string) (map[string]treeEntry, error) {
	raw, errStr, _, err := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "ls-tree", "-r", "-z", treeish)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree: %w: %s", err, strings.TrimSpace(errStr))
	}
	out := make(map[string]treeEntry)
	for _, rec := range bytes.Split(raw, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, path, ok := bytes.Cut(rec, []byte("\t"))
		if !ok {
			continue
		}
		fields := strings.Fields(string(meta))
		if len(fields) < 3 {
			continue
		}
		out[string(path)] = treeEntry{mode: fields[0], oid: fields[2]}
	}
	return out, nil
}

func isSafeRelTreePath(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") || strings.ContainsRune(rel, '\\') || strings.ContainsRune(rel, 0) {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		if isDotGitSegment(seg) {
			return false
		}
	}
	return true
}

// isDotGitSegment matches Git's verify_path, is_hfs_dotgit, and is_ntfs_dotgit checks
// so spoofed .git segments cannot be written at any depth in the working tree.
func isDotGitSegment(seg string) bool {
	if strings.EqualFold(seg, ".git") {
		return true
	}
	if isHFSDotGit(seg) || isNTFSDotGit(seg) {
		return true
	}
	return false
}

func isHFSDotGit(seg string) bool {
	var b strings.Builder
	b.Grow(len(seg))
	for _, r := range seg {
		if isHFSIgnorable(r) {
			continue
		}
		b.WriteRune(r)
	}
	stripped := strings.TrimRight(b.String(), ". ")
	if strings.EqualFold(stripped, ".git") {
		return true
	}
	return isNTFSDotGit(stripped)
}

func isHFSIgnorable(r rune) bool {
	switch {
	case r == 0x00AD, r == 0x034F, r == 0x061C, r == 0x115F, r == 0x1160,
		r == 0x17B4, r == 0x17B5, r == 0x180E, r == 0x3164, r == 0xFEFF, r == 0xFFA0:
		return true
	case r >= 0x200C && r <= 0x200F,
		r >= 0x202A && r <= 0x202E,
		r >= 0x2060 && r <= 0x206F,
		r >= 0xFE00 && r <= 0xFE0F,
		r >= 0x1D173 && r <= 0x1D17A,
		r >= 0xE0100 && r <= 0xE01EF:
		return true
	default:
		return unicode.Is(unicode.Cf, r)
	}
}

func isNTFSDotGit(seg string) bool {
	if idx := strings.IndexByte(seg, ':'); idx >= 0 {
		seg = seg[:idx]
	}
	seg = strings.TrimRight(seg, ". ")
	if strings.EqualFold(seg, ".git") {
		return true
	}
	low := strings.ToLower(seg)
	if strings.HasPrefix(low, "git~") {
		rest := low[len("git~"):]
		if dot := strings.IndexByte(rest, '.'); dot >= 0 {
			rest = rest[:dot]
		}
		if len(rest) > 0 {
			allDigits := true
			for i := 0; i < len(rest); i++ {
				if rest[i] < '0' || rest[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return true
			}
		}
	}
	return false
}

func ensureNoSymlinkParents(wtPath, rel string) error {
	parts := strings.Split(rel, "/")
	cur := wtPath
	for _, seg := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, seg)
		st, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink parent %s blocks write", ErrTamperedWorktree, seg)
		}
	}
	return nil
}

func ensureDirNoSymlink(wtPath, dir string) error {
	rel, err := filepath.Rel(wtPath, dir)
	if err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: directory escapes worktree", ErrTamperedWorktree)
	}
	cur := wtPath
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		st, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink directory %s blocks write", ErrTamperedWorktree, seg)
		}
		if !st.IsDir() {
			if err := os.Remove(cur); err != nil {
				return err
			}
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
		}
	}
	return nil
}

func pruneEmptyParents(root, dir string) {
	for dir != root && isWithin(root, dir) {
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func hasConflictMarkers(wtPath, rel string) (bool, error) {
	if !isSafeRelTreePath(rel) {
		return false, fmt.Errorf("%w: unsafe conflict path %q", ErrTamperedWorktree, rel)
	}
	if err := ensureNoSymlinkParents(wtPath, rel); err != nil {
		return false, err
	}
	full := filepath.Join(wtPath, filepath.FromSlash(rel))
	st, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		// Deleted during conflict resolution.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return false, nil
	}
	f, err := os.Open(full)
	if err != nil {
		return false, err
	}
	defer f.Close()
	// Use ReadSlice with a fixed buffer so lines longer than 1 MiB never fail.
	r := bufio.NewReaderSize(f, 16<<10)
	startOfLine := true
	for {
		chunk, err := r.ReadSlice('\n')
		if startOfLine && len(chunk) > 0 {
			if bytes.HasPrefix(chunk, []byte("<<<<<<< ")) || bytes.HasPrefix(chunk, []byte(">>>>>>> ")) {
				return true, nil
			}
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			startOfLine = false
		case err == nil:
			startOfLine = true
		case errors.Is(err, io.EOF):
			return false, nil
		default:
			return false, err
		}
	}
}

// FormatCommitMessage extracts the last line beginning with "Commit: " from answer,
// strips authorship/tool trailers and rejects email addresses or agent-maker links,
// falling back to "<KEY> <title>".
func FormatCommitMessage(answer, issueKey, issueTitle string) string {
	var picked string
	for _, raw := range strings.Split(answer, "\n") {
		line := strings.TrimRight(raw, "\r")
		if strings.HasPrefix(line, "Commit: ") {
			msg := strings.TrimSpace(strings.TrimPrefix(line, "Commit: "))
			msg = stripInlineTrailers(msg)
			if msg != "" && !isTrailerLine(msg) && !hasEmailOrMakerLink(msg) {
				picked = msg
			}
		}
	}
	if picked != "" {
		return clampLine(picked, 512)
	}
	return clampLine(strings.TrimSpace(issueKey+" "+issueTitle), 256)
}

func stripTrailers(msg string) string {
	var kept []string
	for _, raw := range strings.Split(msg, "\n") {
		line := strings.TrimRight(raw, "\r")
		if isTrailerLine(line) {
			continue
		}
		line = stripInlineTrailers(line)
		if line != "" && !hasEmailOrMakerLink(line) {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func stripLeadingDecor(s string) string {
	return strings.TrimLeftFunc(s, func(r rune) bool {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			return true
		}
		if (r >= 0xFE00 && r <= 0xFE0F) || r == 0x200D || (r >= 0x1F3FB && r <= 0x1F3FF) {
			return true
		}
		return false
	})
}

func isTrailerLine(line string) bool {
	low := strings.ToLower(stripLeadingDecor(line))
	return slices.ContainsFunc(trailerPrefixes, func(p string) bool {
		return strings.HasPrefix(low, p)
	})
}

func stripInlineTrailers(s string) string {
	low := strings.ToLower(s)
	cut := len(s)
	for _, p := range trailerPrefixes {
		if idx := strings.Index(low, p); idx >= 0 && idx < cut {
			cut = idx
		}
	}
	if cut == len(s) {
		return s
	}
	return strings.TrimRightFunc(s[:cut], func(r rune) bool {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			return true
		}
		return (r >= 0xFE00 && r <= 0xFE0F) || r == 0x200D || (r >= 0x1F3FB && r <= 0x1F3FF)
	})
}

func hasEmailOrMakerLink(s string) bool {
	if emailRe.MatchString(s) {
		return true
	}
	low := strings.ToLower(s)
	for _, dom := range makerDomains {
		if strings.Contains(low, dom) {
			return true
		}
	}
	return false
}

func cleanGitIdent(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '<' || r == '>' {
			continue
		}
		b.WriteRune(r)
	}
	return clampLine(strings.TrimSpace(b.String()), 128)
}

func clampLine(s string, maxBytes int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
			space = b.Len() > 0
			continue
		}
		if space {
			if b.Len()+1 > maxBytes {
				break
			}
			b.WriteByte(' ')
			space = false
		}
		if b.Len()+len(string(r)) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// syncBare fetches defaultBranch and (if present) jobBranch into a fresh bare
// directory with a token, then moves or fetches objects into repos/<name>.git
// without any token in the environment.
func (m *Manager) syncBare(ctx context.Context, repoPath string, u *url.URL, allowHTTP bool, token, defaultBranch, jobBranch string) (string, string, error) {
	exists, err := pathExistsNoFollow(repoPath)
	if err != nil {
		return "", "", err
	}
	objFmt := "sha1"
	var prevDefaultOID, prevJobOID string
	if exists {
		if err := m.sanitizeBareRepo(repoPath); err != nil {
			return "", "", err
		}
		objFmt = detectObjectFormat(filepath.Join(repoPath, "config"))
		prevDefaultOID, _, err = m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+defaultBranch)
		if err != nil {
			return "", "", err
		}
		prevJobOID, _, err = m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+jobBranch)
		if err != nil {
			return "", "", err
		}
	}

	syncDir, err := m.newBareTemp("fetch-", objFmt)
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(syncDir)

	if exists {
		// Borrow objects read-only so incremental fetches download only deltas,
		// while never running token-bearing git inside repos/<name>.git.
		altFile := filepath.Join(syncDir, "objects", "info", "alternates")
		if err := os.MkdirAll(filepath.Dir(altFile), 0o700); err != nil {
			return "", "", err
		}
		if err := os.WriteFile(altFile, []byte(filepath.Join(repoPath, "objects")+"\n"), 0o600); err != nil {
			return "", "", err
		}
		if prevDefaultOID != "" {
			_, _, _ = m.gitRun(ctx, gitOpts{gitDir: syncDir, emptyHome: m.emptyHome}, "update-ref", "refs/remotes/origin/"+defaultBranch, prevDefaultOID)
		}
		if prevJobOID != "" {
			_, _, _ = m.gitRun(ctx, gitOpts{gitDir: syncDir, emptyHome: m.emptyHome}, "update-ref", "refs/remotes/origin/"+jobBranch, prevJobOID)
		}
	}

	defaultRef := "refs/heads/" + defaultBranch
	jobRef := "refs/heads/" + jobBranch
	heads, err := m.lsRemoteHeads(ctx, syncDir, u, allowHTTP, token, defaultRef, jobRef)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrRemoteUnreachable, err)
	}
	remoteDefaultOID, ok := heads[defaultRef]
	if !ok {
		return "", "", fmt.Errorf("default branch %q not found on remote", defaultBranch)
	}
	remoteJobOID := heads[jobRef]

	fetchArgs := []string{
		"fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=",
		"--", u.String(),
		"+" + defaultRef + ":refs/remotes/origin/" + defaultBranch,
	}
	if remoteJobOID != "" {
		fetchArgs = append(fetchArgs, "+"+jobRef+":refs/remotes/origin/"+jobBranch)
	}
	if _, _, err := m.gitRun(ctx, gitOpts{
		gitDir:     syncDir,
		allowHTTPS: true,
		allowHTTP:  allowHTTP,
		credURL:    u,
		token:      token,
		timeout:    networkGitTimeout,
		emptyHome:  m.emptyHome,
	}, fetchArgs...); err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrRemoteUnreachable, err)
	}

	if !exists {
		if err := os.MkdirAll(filepath.Dir(repoPath), 0o700); err != nil {
			return "", "", err
		}
		if err := m.checkNoSymlinkChain(m.ReposDir, filepath.Dir(repoPath)); err != nil {
			return "", "", err
		}
		if err := os.Rename(syncDir, repoPath); err != nil {
			return "", "", err
		}
		if err := m.writeBareConfig(repoPath, objFmt); err != nil {
			return "", "", err
		}
		return remoteDefaultOID, remoteJobOID, nil
	}

	localFetchArgs := []string{
		"fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=",
		"--upload-pack=git-upload-pack",
		"--", syncDir,
		"+refs/remotes/origin/" + defaultBranch + ":refs/remotes/origin/" + defaultBranch,
	}
	if remoteJobOID != "" {
		localFetchArgs = append(localFetchArgs, "+refs/remotes/origin/"+jobBranch+":refs/remotes/origin/"+jobBranch)
	}
	if _, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    repoPath,
		allowFile: true,
		emptyHome: m.emptyHome,
	}, localFetchArgs...); err != nil {
		return "", "", err
	}
	return remoteDefaultOID, remoteJobOID, nil
}

// BranchHead returns the commit ID of refs/heads/<branch> from the runner's bare repository.
// The agent's working copy .git directory is never read.
func (m *Manager) BranchHead(ctx context.Context, repoName, issueKey, branch, defaultBranch string) (string, error) {
	return m.BranchHeadAny(ctx, repoName, issueKey, branch, defaultBranch, nil)
}

// BranchHeadAny returns the commit ID of refs/heads/<branch> accepting former project keys.
func (m *Manager) BranchHeadAny(ctx context.Context, repoName, issueKey, branch, defaultBranch string, formerKeys []string) (string, error) {
	if err := ValidateJobBranchAny(branch, issueKey, defaultBranch, formerKeys); err != nil {
		return "", err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return "", err
	}
	unlock := m.lockRepo(repoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return "", err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return "", err
	}
	oid, ok, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("branch %s has no commit", branch)
	}
	return oid, nil
}

// PushRequest describes pushing only the job branch from an isolated bare repository.
type PushRequest struct {
	RepoName      string
	CloneURL      string
	DefaultBranch string
	Branch        string
	IssueKey      string
	FormerKeys    []string
	// BaseOID is the commit the job started from when no remote branch existed.
	BaseOID string
	// ExpectedRemoteOID is the last known remote commit ID ("" if branch did not exist on remote).
	ExpectedRemoteOID string
	PushToken         string
}

// PushResult reports the outcome of a push attempt.
type PushResult struct {
	Pushed          bool
	AlreadyOnRemote bool
	HeadOID         string
	RemoteOID       string
}

// Push fetches only refs/heads/<branch> from repos/<name>.git into a fresh bare repository
// without any token, verifies the remote branch was not moved by someone else, and pushes
// only refs/heads/<branch> without rewriting history.
func (m *Manager) Push(ctx context.Context, req PushRequest) (PushResult, error) {
	var res PushResult
	if err := ValidateJobBranchAny(req.Branch, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	u, allowHTTP, err := ValidateCloneURL(req.CloneURL)
	if err != nil {
		return res, err
	}
	if err := ValidateToken(req.PushToken); err != nil {
		return res, err
	}
	repoPath, err := m.repoPath(req.RepoName)
	if err != nil {
		return res, err
	}

	// Stage 1: fetch the job branch from the runner's bare repo into an isolated bare repo with NO token.
	unlock := m.lockRepo(req.RepoName)
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		unlock()
		return res, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		unlock()
		return res, err
	}
	objFmt := detectObjectFormat(filepath.Join(repoPath, "config"))
	pushDir, err := m.newBareTemp("push-", objFmt)
	if err != nil {
		unlock()
		return res, err
	}
	defer os.RemoveAll(pushDir)

	localOID, err := m.fetchLocalBranch(ctx, pushDir, repoPath, req.Branch)
	unlock()
	if err != nil {
		return res, err
	}
	res.HeadOID = localOID

	// Nothing new compared to the known baseline.
	if req.ExpectedRemoteOID != "" && localOID == req.ExpectedRemoteOID {
		res.RemoteOID = req.ExpectedRemoteOID
		return res, nil
	}
	if req.ExpectedRemoteOID == "" && req.BaseOID != "" && localOID == req.BaseOID {
		return res, nil
	}

	// Stage 2: talk to the remote ONLY from pushDir with a fresh config and scoped credential helper.
	ref := "refs/heads/" + req.Branch
	remoteOID, remoteExists, err := m.lsRemoteHead(ctx, pushDir, u, allowHTTP, req.PushToken, ref)
	if err != nil {
		return res, err
	}
	if remoteExists && remoteOID == localOID {
		// Recovery after a crash between push and state save.
		res.AlreadyOnRemote = true
		res.RemoteOID = remoteOID
		return res, nil
	}
	if req.ExpectedRemoteOID != "" {
		if !remoteExists || remoteOID != req.ExpectedRemoteOID {
			return res, fmt.Errorf("%w: remote %s changed since job start", ErrRemoteMoved, req.Branch)
		}
	} else if remoteExists {
		return res, fmt.Errorf("%w: remote %s already exists", ErrRemoteMoved, req.Branch)
	}

	if remoteExists {
		if _, _, err := m.gitRun(ctx, gitOpts{
			gitDir:     pushDir,
			allowHTTPS: true,
			allowHTTP:  allowHTTP,
			credURL:    u,
			token:      req.PushToken,
			timeout:    networkGitTimeout,
			emptyHome:  m.emptyHome,
		}, "fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=", "--", u.String(), "+"+ref+":refs/remotes/origin/"+req.Branch); err != nil {
			return res, err
		}
		ok, err := m.isAncestor(ctx, pushDir, remoteOID, localOID)
		if err != nil {
			return res, err
		}
		if !ok {
			return res, fmt.Errorf("%w: local %s is not a fast-forward of remote", ErrRemoteMoved, req.Branch)
		}
	}

	leaseArg := "--force-with-lease=" + ref + ":" + remoteOID
	out, errOut, err := m.gitRun(ctx, gitOpts{
		gitDir:     pushDir,
		allowHTTPS: true,
		allowHTTP:  allowHTTP,
		credURL:    u,
		token:      req.PushToken,
		timeout:    networkGitTimeout,
		emptyHome:  m.emptyHome,
	}, "push", "--no-verify", "--no-recurse-submodules", "--porcelain", leaseArg, "--", u.String(), ref+":"+ref)
	if err != nil {
		if ctx.Err() != nil {
			return res, err
		}
		msg := strings.ToLower(errOut + " " + out)
		if strings.Contains(msg, "stale info") || strings.Contains(msg, "non-fast-forward") || strings.Contains(msg, "fetch first") {
			return res, fmt.Errorf("%w: %v", ErrRemoteMoved, err)
		}
		return res, fmt.Errorf("%w: %v", ErrPushRejected, err)
	}
	res.Pushed = true
	res.RemoteOID = localOID
	return res, nil
}

func (m *Manager) fetchLocalBranch(ctx context.Context, destBareDir, srcBareDir, branch string) (string, error) {
	ref := "refs/heads/" + branch
	if _, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    destBareDir,
		allowFile: true,
		emptyHome: m.emptyHome,
	}, "fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=",
		"--upload-pack=git-upload-pack",
		"--", srcBareDir, ref+":"+ref); err != nil {
		return "", err
	}
	oid, ok, err := m.revParseCommit(ctx, destBareDir, ref)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("branch %s has no commit", branch)
	}
	return oid, nil
}

// CheckUnpushed reports whether work/<issueKey> has uncommitted files against
// refs/heads/<branch>, tampered metadata, or commits not known to be pushed.
func (m *Manager) CheckUnpushed(ctx context.Context, repoName, issueKey, branch, defaultBranch, baseOID, remoteOID string) (bool, string, error) {
	return m.CheckUnpushedAt(ctx, repoName, issueKey, issueKey, branch, defaultBranch, baseOID, remoteOID, nil)
}

// CheckUnpushedAt inspects work/<worktreeKey> accepting former project keys.
func (m *Manager) CheckUnpushedAt(ctx context.Context, repoName, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) (bool, string, error) {
	if err := ValidateJobBranchAny(branch, issueKey, defaultBranch, formerKeys); err != nil {
		return true, "invalid branch metadata", err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return true, "invalid repo metadata", err
	}
	if worktreeKey == "" {
		worktreeKey = issueKey
	}
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return true, "invalid worktree metadata", err
	}
	exists, err := pathExistsNoFollow(wtPath)
	if err != nil {
		return true, "cannot inspect worktree", err
	}
	if !exists {
		return false, "", nil
	}

	unlock := m.lockRepo(repoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return true, "repository path tampered", err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return true, "repository metadata tampered", err
	}
	if err := validateWorkDir(wtPath); err != nil {
		return true, "worktree metadata tampered", err
	}

	headOID, ok, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch)
	if err != nil {
		return true, "cannot read branch", err
	}
	if !ok {
		return true, "missing branch commit", nil
	}
	headTree, err := m.revParseTree(ctx, repoPath, headOID)
	if err != nil {
		return true, "cannot read branch tree", err
	}

	idxFile, err := m.newTempIndex()
	if err != nil {
		return true, "cannot create temp index", err
	}
	defer os.Remove(idxFile)

	baseOpts := gitOpts{
		gitDir:    repoPath,
		workTree:  wtPath,
		indexFile: idxFile,
		dir:       wtPath,
		emptyHome: m.emptyHome,
	}
	if _, _, err := m.gitRun(ctx, baseOpts, "read-tree", headOID); err != nil {
		return true, "cannot read tree", err
	}
	if _, _, err := m.gitRun(ctx, baseOpts, "add", "--all", "--", "."); err != nil {
		return true, "cannot scan worktree", err
	}
	treeOut, _, err := m.gitRun(ctx, baseOpts, "write-tree")
	if err != nil {
		return true, "cannot write temp tree", err
	}
	if strings.TrimSpace(treeOut) != headTree {
		return true, "uncommitted changes", nil
	}

	if remoteOID != "" {
		if headOID == remoteOID {
			return false, "", nil
		}
		anc, err := m.isAncestor(ctx, repoPath, headOID, remoteOID)
		if err != nil || !anc {
			return true, "unpushed commits", nil
		}
		return false, "", nil
	}
	if baseOID != "" && headOID != baseOID {
		return true, "unpushed commits", nil
	}
	return false, "", nil
}

// RemoveReadOnlyWorktree removes a disposable review working copy without
// touching the author's branch ref in repos/<name>.git.
func (m *Manager) RemoveReadOnlyWorktree(ctx context.Context, worktreeKey string) (bool, int64, string, error) {
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return false, 0, "invalid worktree", err
	}
	exists, err := pathExistsNoFollow(wtPath)
	if err != nil {
		return false, 0, "cannot inspect worktree", err
	}
	var freed int64
	if exists {
		freed, _ = DirSize(wtPath)
		if err := os.RemoveAll(wtPath); err != nil {
			return false, 0, "worktree remove failed", err
		}
	}
	_ = ctx
	return true, freed, "", nil
}

// RemoveWorktree removes a clean finished working copy, deletes its local branch ref,
// and returns the number of regular-file bytes freed.
func (m *Manager) RemoveWorktree(ctx context.Context, repoName, issueKey, branch, defaultBranch, baseOID, remoteOID string) (bool, int64, string, error) {
	return m.RemoveWorktreeAt(ctx, repoName, issueKey, issueKey, branch, defaultBranch, baseOID, remoteOID, nil)
}

// RemoveWorktreeAt removes a clean finished working copy at work/<worktreeKey>.
func (m *Manager) RemoveWorktreeAt(ctx context.Context, repoName, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) (bool, int64, string, error) {
	if worktreeKey == "" {
		worktreeKey = issueKey
	}
	unpushed, reason, err := m.CheckUnpushedAt(ctx, repoName, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID, formerKeys)
	if err != nil {
		return false, 0, reason, err
	}
	if unpushed {
		return false, 0, reason, nil
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return false, 0, "invalid repo", err
	}
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return false, 0, "invalid worktree", err
	}
	var freed int64
	exists, err := pathExistsNoFollow(wtPath)
	if err != nil {
		return false, 0, "cannot inspect worktree", err
	}
	if exists {
		freed, _ = DirSize(wtPath)
		if err := os.RemoveAll(wtPath); err != nil {
			return false, 0, "worktree remove failed", err
		}
	}
	unlock := m.lockRepo(repoName)
	defer unlock()
	m.removeSnapshotIndex(repoName, worktreeKey)
	if existsRepo, _ := pathExistsNoFollow(repoPath); existsRepo {
		_, _, _ = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", "-d", "refs/heads/"+branch)
	}
	return true, freed, "", nil
}

// DirSize returns total regular-file bytes beneath root, skipping symlinks.
func DirSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

func (m *Manager) revParseTree(ctx context.Context, gitDir, commitOID string) (string, error) {
	out, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    gitDir,
		emptyHome: m.emptyHome,
	}, "rev-parse", "--verify", commitOID+"^{tree}")
	if err != nil {
		return "", err
	}
	oid := strings.TrimSpace(out)
	if !isHexOID(oid) {
		return "", fmt.Errorf("unexpected tree id for %s", commitOID)
	}
	return oid, nil
}

func (m *Manager) newTempIndex() (string, error) {
	// Return a unique non-existent path inside SyncDir; git read-tree creates it.
	f, err := os.CreateTemp(m.SyncDir, "idx-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return name, nil
}

func (m *Manager) newBareTemp(prefix, objFmt string) (string, error) {
	dir, err := os.MkdirTemp(m.SyncDir, prefix+"*")
	if err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	args := []string{"init", "--bare", "--template="}
	if objFmt == "sha256" {
		args = append(args, "--object-format=sha256")
	}
	args = append(args, dir)
	if _, _, err := m.gitRun(context.Background(), gitOpts{emptyHome: m.emptyHome}, args...); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if err := m.writeBareConfig(dir, objFmt); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func (m *Manager) writeBareConfig(repoPath, objFmt string) error {
	var b strings.Builder
	b.WriteString("[core]\n")
	if objFmt == "sha256" {
		b.WriteString("\trepositoryformatversion = 1\n")
	} else {
		b.WriteString("\trepositoryformatversion = 0\n")
	}
	b.WriteString("\tfilemode = true\n\tbare = true\n\tlogallrefupdates = false\n\thooksPath = ")
	b.WriteString(nullDevice)
	b.WriteString("\n\tfsmonitor = false\n")
	if objFmt == "sha256" {
		b.WriteString("[extensions]\n\tobjectformat = sha256\n")
	}
	return writeFileAtomic(filepath.Join(repoPath, "config"), []byte(b.String()), 0o600)
}

func (m *Manager) sanitizeBareRepo(repoPath string) error {
	info, err := os.Lstat(repoPath)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: repo dir is not a real directory", ErrTamperedWorktree)
	}
	for _, sub := range []string{"objects", "objects/info", "refs", "hooks", "refs/replace", "config.worktree"} {
		p := filepath.Join(repoPath, filepath.FromSlash(sub))
		st, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s is a symlink", ErrTamperedWorktree, sub)
		}
		if sub == "config.worktree" {
			return fmt.Errorf("%w: unexpected config.worktree", ErrTamperedWorktree)
		}
		if sub == "refs/replace" {
			entries, err := os.ReadDir(p)
			if err != nil {
				return err
			}
			if len(entries) > 0 {
				return fmt.Errorf("%w: replace refs present", ErrTamperedWorktree)
			}
		}
	}
	for _, alt := range []string{"objects/info/alternates", "objects/info/http-alternates"} {
		if _, err := os.Lstat(filepath.Join(repoPath, filepath.FromSlash(alt))); err == nil {
			return fmt.Errorf("%w: %s is present", ErrTamperedWorktree, alt)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	objFmt := detectObjectFormat(filepath.Join(repoPath, "config"))
	return m.writeBareConfig(repoPath, objFmt)
}

func validateWorkDir(wtPath string) error {
	info, err := os.Lstat(wtPath)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: worktree is not a real directory", ErrTamperedWorktree)
	}
	return nil
}

func (m *Manager) checkNoSymlinkChain(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return err
	}
	cur := base
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		st, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink in path %s", ErrTamperedWorktree, seg)
		}
	}
	return nil
}

func pathExistsNoFollow(p string) (bool, error) {
	_, err := os.Lstat(p)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func detectObjectFormat(configPath string) string {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return "sha1"
	}
	inExt := false
	for _, line := range strings.Split(string(raw), "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
			inExt = strings.EqualFold(strings.TrimSpace(s[1:len(s)-1]), "extensions")
			continue
		}
		if inExt {
			k, v, ok := strings.Cut(s, "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "objectformat") && strings.EqualFold(strings.TrimSpace(v), "sha256") {
				return "sha256"
			}
		}
	}
	return "sha1"
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// Package repo manages bare repository clones, isolated per-issue working copies,
// runner-side commits, and isolated token-bearing fetch/push operations for kura runner.
package repo

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/emresimseeek/kura/internal/refs"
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
	// ErrBranchDisappeared means the job branch existed on ls-remote but was removed before fetch completed.
	ErrBranchDisappeared = errors.New("remote branch disappeared before fetch")
	// ErrReviewHeadUnavailable means the pinned commit of a review pull request could not be fetched.
	ErrReviewHeadUnavailable = errors.New("could not fetch review commit")

	emailRe       = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`)
	urlUserinfoRe = regexp.MustCompile(`(?i)(https?://)[^\s/]+@`)
	packFileName  = regexp.MustCompile(`^pack-[0-9a-f]{40}([0-9a-f]{24})?\.(pack|idx|rev)$`)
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
	return checkGitVersionMin(out, 2, 38)
}

func checkGitVersionMin(out string, wantMaj, wantMin int) error {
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
					if maj > wantMaj || (maj == wantMaj && minV >= wantMin) {
						return nil
					}
					return fmt.Errorf("git %d.%d or newer is required for merge-tree --write-tree, found %s", wantMaj, wantMin, fields[i+1])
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
	stateDir  string
	instance  string
	emptyHome string
	gitPath   string

	mu      sync.Mutex
	locks   map[string]*sync.Mutex
	wtLocks map[string]*sync.Mutex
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
		wtLocks:   make(map[string]*sync.Mutex),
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
	var fl *FileLock
	if ld := m.locksDir(); ld != "" {
		if locked, err := LockFile(filepath.Join(ld, "repo-op-"+lockStripe(name)+".lock")); err == nil {
			fl = locked
		}
	}
	return func() {
		fl.Unlock()
		rm.Unlock()
	}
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
	var fl *FileLock
	if ld := m.locksDir(); ld != "" {
		locked, ok, err := TryLockFile(filepath.Join(ld, "repo-op-"+lockStripe(name)+".lock"))
		if err != nil || !ok {
			rm.Unlock()
			return nil, false
		}
		fl = locked
	}
	return func() {
		fl.Unlock()
		rm.Unlock()
	}, true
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
	workRoot, err := os.OpenRoot(m.WorkDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer workRoot.Close()
	dir, err := workRoot.Open(".")
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !isRealDirEntry(e) {
			continue
		}
		wtRoot, err := openRegularDirRoot(workRoot, e.Name())
		if err != nil {
			continue
		}
		gitRoot, err := openRegularDirRoot(wtRoot, ".git")
		if err != nil {
			_ = wtRoot.Close()
			continue
		}
		for _, alt := range []string{"objects/info/alternates", "objects/info/http-alternates"} {
			if _, err := gitRoot.Lstat(alt); err == nil {
				_ = gitRoot.Close()
				_ = wtRoot.Close()
				return fmt.Errorf("%w: worktree %s has %s", ErrTamperedWorktree, e.Name(), alt)
			} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, fs.ErrPermission) {
				_ = gitRoot.Close()
				_ = wtRoot.Close()
				return err
			}
		}
		_ = gitRoot.Close()
		_ = wtRoot.Close()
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
	RepoName        string
	RepoID          string
	CloneURL        string
	DefaultBranch   string
	BaseBranch      string
	Branch          string
	ReviewBranch    string
	ReviewPRNumber  int64
	ReviewHeadSHA   string
	IssueID         string
	IssueKey        string
	WorktreeKey     string
	FormerKeys      []string
	ReadOnly        bool
	ReadToken       string
	ExpectNewBranch bool
}

// PrepareResult reports the prepared working copy and its baseline commit IDs.
type PrepareResult struct {
	WorktreeDir string
	WorktreeKey string
	DefaultOID  string
	// TargetOID and TargetBranch are what the pull request goes into: the default branch, or
	// the branch of the pull request below it.
	TargetOID    string
	TargetBranch string
	// RemoteOID is non-empty when the job branch already existed on the remote.
	RemoteOID string
	// BaseOID is the commit the branch started from (RemoteOID if remote existed, else DefaultOID).
	BaseOID string
	// FastForwardDefault is true when a reused branch has no remote branch and no commits
	// beyond an older default branch commit, so the caller should fast-forward it.
	FastForwardDefault bool
	// RemoteBranchDisappeared is true when ls-remote saw the job branch but it was
	// deleted before fetch completed, so syncBare re-listed once and fetched only the target branch.
	RemoteBranchDisappeared bool
	Reused                  bool
	// Replaced is true when an existing folder was removed or moved aside before cloning again.
	Replaced  bool
	Displaced *DisplacedWorktree
}

// Prepare syncs the runner's bare repository safely and creates or validates work/<wtKey>.
// The agent's working copy is a standalone clone with no link or remote back to the runner's
// repository, so the agent can read git status/diff/log while the runner never trusts its .git.
// An existing folder whose record in state/worktree-meta/ is missing or names another
// repository, issue, or branch is never reused: unpushed work is moved aside and reported,
// otherwise the folder is removed and cloned again.
func (m *Manager) Prepare(ctx context.Context, req PrepareRequest) (PrepareResult, error) {
	var res PrepareResult
	if err := ValidateJobBranchFor(req.Branch, req.IssueID, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	if req.ReviewHeadSHA == "" {
		if req.ReviewBranch != "" || req.ReviewPRNumber != 0 {
			return res, fmt.Errorf("%w: review branch or pull request requires review commit", ErrInvalidName)
		}
	} else {
		if !req.ReadOnly {
			return res, fmt.Errorf("%w: review commit is only allowed for read-only jobs", ErrInvalidName)
		}
		if !isHexOID(req.ReviewHeadSHA) {
			return res, fmt.Errorf("%w: invalid review commit %q", ErrInvalidName, req.ReviewHeadSHA)
		}
		if req.ReviewBranch != "" {
			if err := ValidateBranchName(req.ReviewBranch); err != nil {
				return res, err
			}
		}
		if req.ReviewPRNumber < 0 {
			return res, fmt.Errorf("%w: invalid review pull request number %d", ErrInvalidName, req.ReviewPRNumber)
		}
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
	wtKey := req.WorktreeKey
	if wtKey == "" {
		wtKey = WorktreeKey(req.IssueKey, req.IssueID, req.Branch, req.FormerKeys, req.ReadOnly)
	}
	wtPath, err := m.WorktreePath(wtKey)
	if err != nil {
		return res, err
	}
	repoID := normalizeRepoID(req.RepoID, req.RepoName)
	res.WorktreeKey = wtKey

	unlockWT := m.lockWorktree(wtKey)
	defer unlockWT()

	workRoot, err := os.OpenRoot(m.WorkDir)
	if err != nil {
		return res, err
	}
	defer workRoot.Close()

	var (
		wtExists       bool
		prevDefaultOID string
		existingMeta   WorktreeMeta
	)
	if st, err := workRoot.Lstat(wtKey); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return res, fmt.Errorf("%w: worktree is not a real directory", ErrTamperedWorktree)
		}
		wtExists = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return res, err
	}

	if wtExists {
		meta, hasMeta, metaErr := m.loadWorktreeMeta(wtKey)
		switch {
		case req.ReadOnly && (metaErr != nil || !hasMeta || meta.ReadOnly):
			if err := removeTreeNoFollow(workRoot, wtKey); err != nil {
				return res, err
			}
			m.removeWorktreeMeta(wtKey)
			wtExists = false
			res.Replaced = true
		case metaErr != nil || !hasMeta || !metaMatches(meta, req.IssueID, repoID, req.RepoName, req.Branch, req.ReadOnly):
			disp, err := m.handleMismatchedWorktree(ctx, workRoot, wtKey, req, meta, hasMeta && metaErr == nil)
			if err != nil {
				return res, err
			}
			res.Displaced = disp
			res.Replaced = true
			wtExists = false
		default:
			existingMeta = meta
			prevDefaultOID = meta.DefaultOID
		}
	}

	unlock := m.lockRepo(req.RepoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return res, err
	}

	if req.ReviewHeadSHA != "" {
		defaultOID, err := m.syncBareReview(ctx, repoPath, u, allowHTTP, req.ReadToken, req.RepoName, req.DefaultBranch, req.ReviewBranch, req.ReviewPRNumber, req.ReviewHeadSHA, wtKey)
		if err != nil {
			return res, err
		}
		res.WorktreeDir = wtPath
		res.DefaultOID = defaultOID
		res.TargetOID, res.TargetBranch = defaultOID, req.DefaultBranch
		res.RemoteOID = req.ReviewHeadSHA
		res.BaseOID = req.ReviewHeadSHA
		if err := m.sanitizeBareRepo(repoPath); err != nil {
			return res, err
		}
		var randBuf [8]byte
		if _, err := rand.Read(randBuf[:]); err != nil {
			return res, err
		}
		tempBranch := "kura-review-tmp-" + hex.EncodeToString(randBuf[:])
		tempRef := "refs/heads/" + tempBranch
		if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", tempRef, req.ReviewHeadSHA, ""); err != nil {
			return res, err
		}
		defer func() {
			_, _, _ = m.gitRun(context.WithoutCancel(ctx), gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", "-d", tempRef)
		}()
		// Create a standalone copy over the regular git transport so only objects
		// reachable from tempBranch are copied, with no hardlinks or alternates.
		if _, _, err := m.gitRun(ctx, gitOpts{
			allowFile: true,
			emptyHome: m.emptyHome,
		}, "clone", "--no-local", "--no-tags", "--no-recurse-submodules", "--single-branch", "--branch", tempBranch, "--upload-pack=git-upload-pack", "--", repoPath, wtPath); err != nil {
			_ = removeTreeNoFollow(workRoot, wtKey)
			return res, err
		}
		m.stripOriginFromWorktree(wtKey)
		if err := m.detachWorktreeHead(wtKey, tempBranch, req.ReviewHeadSHA); err != nil {
			_ = removeTreeNoFollow(workRoot, wtKey)
			return res, err
		}
		writtenDefOID := m.refreshWorktreeDefaultRef(ctx, repoPath, wtKey, req.DefaultBranch, res.DefaultOID, req.ReviewHeadSHA)
		meta := WorktreeMeta{
			IssueID:       req.IssueID,
			IssueKey:      req.IssueKey,
			FormerKeys:    slices.Clone(req.FormerKeys),
			RepoID:        repoID,
			RepoName:      req.RepoName,
			Branch:        req.Branch,
			DefaultBranch: req.DefaultBranch,
			DefaultOID:    writtenDefOID,
			BaseOID:       res.BaseOID,
			RemoteOID:     res.RemoteOID,
			HeadOID:       req.ReviewHeadSHA,
			ReadOnly:      true,
		}
		if err := m.saveWorktreeMeta(wtKey, meta); err != nil {
			_ = removeTreeNoFollow(workRoot, wtKey)
			return res, err
		}
		return res, nil
	}

	defaultOID, remoteOID, disappeared, err := m.syncBareStatus(ctx, repoPath, u, allowHTTP, req.ReadToken, req.DefaultBranch, req.Branch)
	if err != nil {
		return res, err
	}
	res.RemoteBranchDisappeared = disappeared
	startBranch := req.DefaultBranch
	startOID := defaultOID
	if req.BaseBranch != "" && req.BaseBranch != req.DefaultBranch && ValidateBranchName(req.BaseBranch) == nil {
		if baseOID, _, baseDisappeared, bErr := m.syncBareStatus(ctx, repoPath, u, allowHTTP, req.ReadToken, req.BaseBranch, req.Branch); bErr == nil && baseOID != "" {
			startBranch = req.BaseBranch
			startOID = baseOID
			if baseDisappeared {
				remoteOID = ""
				res.RemoteBranchDisappeared = true
			}
		}
	}
	if req.ReadOnly && res.RemoteBranchDisappeared {
		return res, fmt.Errorf("%w: %s", ErrBranchDisappeared, req.Branch)
	}
	res.WorktreeDir = wtPath
	res.DefaultOID = defaultOID
	res.TargetOID, res.TargetBranch = startOID, startBranch
	res.RemoteOID = remoteOID
	if remoteOID != "" {
		res.BaseOID = remoteOID
	} else {
		res.BaseOID = startOID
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
	defaultRef := "refs/remotes/origin/" + startBranch

	// Never take over a branch that already exists on the remote when the server expects a new branch.
	if req.ExpectNewBranch && remoteOID != "" {
		ownedLocally := hasLocal && (localOID == remoteOID || func() bool { ok, _ := m.isAncestor(ctx, repoPath, remoteOID, localOID); return ok }())
		if !ownedLocally {
			return res, fmt.Errorf("%w: remote branch %s already exists and does not belong to this issue", ErrRemoteMoved, req.Branch)
		}
	}

	if wtExists {
		if !hasLocal {
			held, err := m.worktreeHead(ctx, repoPath, wtKey)
			if err != nil {
				return res, err
			}
			switch {
			case held != "":
				if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, held); err != nil {
					return res, err
				}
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
				} else if err == nil && !req.ReadOnly && hasLocal && existingMeta.RemoteOID == "" && existingMeta.BaseOID != "" && localOID == existingMeta.BaseOID {
					// Clean copy still at its recorded base with no remote (e.g. stacked blocker was squash-merged):
					// move it to the new start instead of carrying the old base's commits forward.
					if clean, cErr := m.worktreeCleanLocked(ctx, repoPath, wtKey, wtPath, localOID); cErr == nil && clean {
						if err := removeTreeNoFollow(workRoot, wtKey); err != nil {
							return res, err
						}
						if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, defOID, localOID); err != nil {
							return res, err
						}
						localOID = defOID
						res.BaseOID = defOID
						wtExists = false
					}
				}
			}
		}
		if wtExists {
			writtenDefOID := m.refreshWorktreeDefaultRef(ctx, repoPath, wtKey, req.DefaultBranch, res.DefaultOID, prevDefaultOID)
			writtenTargetOID := ""
			if res.TargetBranch != "" && res.TargetBranch != req.DefaultBranch && res.TargetBranch != req.Branch {
				prevTargetOID := writtenDefOID
				if existingMeta.TargetBranch == res.TargetBranch && existingMeta.TargetOID != "" {
					prevTargetOID = existingMeta.TargetOID
				}
				writtenTargetOID = m.refreshWorktreeDefaultRef(ctx, repoPath, wtKey, res.TargetBranch, res.TargetOID, prevTargetOID)
			}
			existingMeta.IssueKey = req.IssueKey
			existingMeta.FormerKeys = slices.Clone(req.FormerKeys)
			existingMeta.RepoID = repoID
			existingMeta.RepoName = req.RepoName
			existingMeta.DefaultBranch = req.DefaultBranch
			if writtenDefOID != "" {
				existingMeta.DefaultOID = writtenDefOID
			}
			if res.TargetBranch != "" && res.TargetBranch != req.DefaultBranch && res.TargetBranch != req.Branch {
				existingMeta.TargetBranch = res.TargetBranch
				if writtenTargetOID != "" {
					existingMeta.TargetOID = writtenTargetOID
				}
			} else {
				existingMeta.TargetBranch = ""
				existingMeta.TargetOID = ""
			}
			if existingMeta.BaseOID == "" {
				existingMeta.BaseOID = res.BaseOID
			}
			if remoteOID != "" {
				existingMeta.RemoteOID = remoteOID
			}
			if err := m.saveWorktreeMeta(wtKey, existingMeta); err != nil {
				return res, err
			}
			res.Reused = true
			return res, nil
		}
	}

	cloneTipOID := localOID
	switch {
	case hasLocal && remoteOID != "":
		switch {
		case localOID == remoteOID:
		case func() bool { ok, _ := m.isAncestor(ctx, repoPath, localOID, remoteOID); return ok }():
			if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, remoteOID, localOID); err != nil {
				return res, err
			}
			cloneTipOID = remoteOID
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
				cloneTipOID = defOID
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
		cloneTipOID = remoteBranchOID
	case !hasLocal:
		defOID, ok, err := m.revParseCommit(ctx, repoPath, defaultRef)
		if err != nil || !ok {
			return res, fmt.Errorf("missing fetched default branch %s", req.DefaultBranch)
		}
		if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, defOID); err != nil {
			return res, err
		}
		cloneTipOID = defOID
	}

	// Create a standalone copy over the regular git transport so only objects
	// reachable from req.Branch are copied, with no hardlinks or alternates.
	if _, _, err := m.gitRun(ctx, gitOpts{
		allowFile: true,
		emptyHome: m.emptyHome,
	}, "clone", "--no-local", "--no-tags", "--no-recurse-submodules", "--single-branch", "--branch", req.Branch, "--upload-pack=git-upload-pack", "--", repoPath, wtPath); err != nil {
		_ = removeTreeNoFollow(workRoot, wtKey)
		return res, err
	}
	if req.ReadOnly && hasLocal && cloneTipOID != localOID {
		// The branch belongs to the copy of the author, which still holds the files of localOID.
		if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localBranchRef, localOID, cloneTipOID); err != nil {
			_ = removeTreeNoFollow(workRoot, wtKey)
			return res, err
		}
	}
	// Strip the local remote reference and refresh the default branch without running git in wtPath/.git.
	m.stripOriginFromWorktree(wtKey)
	writtenDefOID := m.refreshWorktreeDefaultRef(ctx, repoPath, wtKey, req.DefaultBranch, res.DefaultOID, cloneTipOID)
	targetBranch, writtenTargetOID := "", ""
	if res.TargetBranch != "" && res.TargetBranch != req.DefaultBranch && res.TargetBranch != req.Branch {
		targetBranch = res.TargetBranch
		writtenTargetOID = m.refreshWorktreeDefaultRef(ctx, repoPath, wtKey, res.TargetBranch, res.TargetOID, cloneTipOID)
	}
	meta := WorktreeMeta{
		IssueID:       req.IssueID,
		IssueKey:      req.IssueKey,
		FormerKeys:    slices.Clone(req.FormerKeys),
		RepoID:        repoID,
		RepoName:      req.RepoName,
		Branch:        req.Branch,
		DefaultBranch: req.DefaultBranch,
		DefaultOID:    writtenDefOID,
		TargetBranch:  targetBranch,
		TargetOID:     writtenTargetOID,
		BaseOID:       res.BaseOID,
		RemoteOID:     res.RemoteOID,
		HeadOID:       cloneTipOID,
		ReadOnly:      req.ReadOnly,
	}
	if err := m.saveWorktreeMeta(wtKey, meta); err != nil {
		_ = removeTreeNoFollow(workRoot, wtKey)
		return res, err
	}
	return res, nil
}

// handleMismatchedWorktree removes a clean folder or moves an unpushed or
// unrecorded folder aside so Prepare never reuses a copy of another repo or issue.
func (m *Manager) handleMismatchedWorktree(ctx context.Context, workRoot *os.Root, wtKey string, req PrepareRequest, meta WorktreeMeta, hasValidMeta bool) (*DisplacedWorktree, error) {
	var (
		unpushed    bool
		reason      string
		commits     int
		metaMissing bool
	)
	if !hasValidMeta || meta.RepoName == "" || meta.Branch == "" || meta.DefaultBranch == "" {
		unpushed = true
		reason = "missing worktree record"
		metaMissing = true
	} else {
		oldRepoPath, err := m.repoPath(meta.RepoName)
		if err != nil {
			unpushed = true
			reason = "invalid worktree repository"
		} else {
			unlockOld := m.lockRepo(meta.RepoName)
			existsRepo, _ := pathExistsNoFollow(oldRepoPath)
			if !existsRepo {
				unpushed = true
				reason = "missing repository"
			} else {
				unpushed, reason, _ = m.checkUnpushedLocked(ctx, oldRepoPath, meta.RepoName, meta.IssueKey, wtKey, meta.Branch, meta.DefaultBranch, meta.BaseOID, meta.RemoteOID, meta.FormerKeys)
				if unpushed {
					commits = m.countUnpushedCommitsLocked(ctx, oldRepoPath, meta.IssueKey, meta.Branch, meta.DefaultBranch, meta.BaseOID, meta.RemoteOID, meta.FormerKeys)
				}
			}
			unlockOld()
		}
	}

	if !unpushed {
		if err := removeTreeNoFollow(workRoot, wtKey); err != nil {
			return nil, err
		}
		m.removeWorktreeMeta(wtKey)
		if meta.RepoName != "" {
			m.RemoveSnapshotIndex(meta.RepoName, wtKey)
		}
		return nil, nil
	}

	asideKey, err := displacedWorktreeKey(workRoot, wtKey)
	if err != nil {
		return nil, err
	}
	if err := workRoot.Rename(wtKey, asideKey); err != nil {
		return nil, err
	}
	m.removeWorktreeMeta(wtKey)
	if meta.RepoName != "" {
		m.RemoveSnapshotIndex(meta.RepoName, wtKey)
	}
	asideSize, _ := DirSize(filepath.Join(m.WorkDir, asideKey))
	dispMeta := meta
	if metaMissing {
		dispMeta = WorktreeMeta{
			IssueID:  req.IssueID,
			IssueKey: req.IssueKey,
		}
	}
	dispMeta.Displaced = true
	dispMeta.UnpushedReason = reason
	if err := m.saveWorktreeMeta(asideKey, dispMeta); err != nil {
		return nil, err
	}
	disp := &DisplacedWorktree{
		WorktreeKey:   asideKey,
		IssueID:       dispMeta.IssueID,
		IssueKey:      dispMeta.IssueKey,
		FormerKeys:    slices.Clone(dispMeta.FormerKeys),
		RepoID:        dispMeta.RepoID,
		RepoName:      dispMeta.RepoName,
		Branch:        dispMeta.Branch,
		DefaultBranch: dispMeta.DefaultBranch,
		BaseOID:       dispMeta.BaseOID,
		RemoteOID:     dispMeta.RemoteOID,
		ReadOnly:      dispMeta.ReadOnly,
		Reason:        reason,
		Bytes:         asideSize,
		Commits:       commits,
		FinishedAt:    dispMeta.FinishedAt,
		MetaMissing:   metaMissing,
	}
	return disp, nil
}

// stripOriginFromWorktree removes the origin remote, refs/remotes, and FETCH_HEAD
// through os.Root without ever executing git with wtPath/.git as its git dir.
func (m *Manager) stripOriginFromWorktree(wtKey string) {
	wtRoot, err := m.openWorktreeRoot(wtKey)
	if err != nil {
		return
	}
	defer wtRoot.Close()
	gitRoot, err := openRegularDirRoot(wtRoot, ".git")
	if err != nil {
		return
	}
	defer gitRoot.Close()

	if raw, err := readFileNoFollowInRoot(gitRoot, "config", 1<<20); err == nil {
		cleaned := stripOriginFromGitConfig(string(raw))
		_ = writeFileAtomicInRoot(gitRoot, "config", []byte(cleaned), 0o644)
	}
	_ = removeTreeNoFollow(gitRoot, "refs/remotes")
	if raw, err := readFileNoFollowInRoot(gitRoot, "packed-refs", 4<<20); err == nil {
		var kept []string
		for _, line := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && strings.HasPrefix(fields[1], "refs/remotes/") {
				continue
			}
			kept = append(kept, line)
		}
		_ = writeFileAtomicInRoot(gitRoot, "packed-refs", []byte(strings.Join(kept, "\n")), 0o644)
	}
	_ = gitRoot.Remove("FETCH_HEAD")
}

func stripOriginFromGitConfig(cfg string) string {
	var out []string
	inOrigin := false
	inBranch := false
	for _, line := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			hdr := strings.ToLower(strings.TrimSpace(trim[1 : len(trim)-1]))
			inOrigin = hdr == `remote "origin"`
			inBranch = strings.HasPrefix(hdr, `branch `)
			if inOrigin {
				continue
			}
			out = append(out, line)
			continue
		}
		if inOrigin {
			continue
		}
		if inBranch {
			k, _, ok := strings.Cut(trim, "=")
			if ok {
				kl := strings.ToLower(strings.TrimSpace(k))
				if kl == "remote" || kl == "merge" {
					continue
				}
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// detachWorktreeHead points a freshly cloned review worktree's HEAD directly at
// oid and removes the temporary clone branch through os.Root without running git
// with the worktree's .git directory.
func (m *Manager) detachWorktreeHead(wtKey, tempBranch, oid string) error {
	wtRoot, err := m.openWorktreeRoot(wtKey)
	if err != nil {
		return err
	}
	defer wtRoot.Close()
	gitRoot, err := openRegularDirRoot(wtRoot, ".git")
	if err != nil {
		return err
	}
	defer gitRoot.Close()
	if err := writeFileAtomicInRoot(gitRoot, "HEAD", []byte(oid+"\n"), 0o644); err != nil {
		return err
	}
	tempRef := "refs/heads/" + tempBranch
	_ = gitRoot.Remove(tempRef)
	_ = gitRoot.Remove("logs/" + tempRef)
	if raw, err := readFileNoFollowInRoot(gitRoot, "config", 1<<20); err == nil {
		cleaned := stripTempBranchFromGitConfig(string(raw), tempBranch)
		_ = writeFileAtomicInRoot(gitRoot, "config", []byte(cleaned), 0o644)
	}
	if raw, err := readFileNoFollowInRoot(gitRoot, "packed-refs", 4<<20); err == nil {
		var kept []string
		for _, line := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[1] == tempRef {
				continue
			}
			kept = append(kept, line)
		}
		_ = writeFileAtomicInRoot(gitRoot, "packed-refs", []byte(strings.Join(kept, "\n")), 0o644)
	}
	return nil
}

func stripTempBranchFromGitConfig(cfg, branch string) string {
	target := strings.ToLower(`branch "` + branch + `"`)
	var out []string
	skip := false
	for _, line := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			hdr := strings.ToLower(strings.TrimSpace(trim[1 : len(trim)-1]))
			skip = hdr == target
			if skip {
				continue
			}
			out = append(out, line)
			continue
		}
		if skip {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// refreshWorktreeDefaultRef packs objects needed for defOID from the runner's bare
// repository, copies the pack and idx into wtKey/.git/objects/pack through os.Root,
// and writes refs/heads/<defaultBranch> atomically. Git is never invoked with the
// agent's .git directory.
func (m *Manager) refreshWorktreeDefaultRef(ctx context.Context, repoPath, wtKey, defaultBranch, defOID, prevOID string) string {
	if ValidateBranchName(defaultBranch) != nil || !isHexOID(defOID) {
		return prevOID
	}
	wtRoot, err := m.openWorktreeRoot(wtKey)
	if err != nil {
		return prevOID
	}
	defer wtRoot.Close()
	gitRoot, err := openRegularDirRoot(wtRoot, ".git")
	if err != nil {
		return prevOID
	}
	defer gitRoot.Close()

	if err := ensureRealDirsNoRemove(gitRoot, "objects/pack"); err != nil {
		return prevOID
	}
	refRel := "refs/heads/" + defaultBranch
	if err := ensureRealDirsNoRemove(gitRoot, path.Dir(refRel)); err != nil {
		return prevOID
	}

	if defOID != prevOID {
		tmpDir, err := m.tempDir()
		if err != nil {
			return prevOID
		}
		packTmp, err := os.MkdirTemp(tmpDir, "pack-*")
		if err != nil {
			return prevOID
		}
		defer os.RemoveAll(packTmp)

		var revs strings.Builder
		revs.WriteString(defOID)
		revs.WriteByte('\n')
		if isHexOID(prevOID) {
			if _, ok, err := m.revParseCommit(ctx, repoPath, prevOID); err == nil && ok {
				revs.WriteByte('^')
				revs.WriteString(prevOID)
				revs.WriteByte('\n')
			}
		}
		if _, _, err := m.gitRun(ctx, gitOpts{
			gitDir:    repoPath,
			emptyHome: m.emptyHome,
			stdin:     revs.String(),
		}, "pack-objects", "-q", "--non-empty", "--revs", filepath.Join(packTmp, "pack")); err != nil {
			return prevOID
		}
		entries, err := os.ReadDir(packTmp)
		if err != nil {
			return prevOID
		}
		// Copy .pack before .rev and .idx so git never sees an index without its pack.
		extOrder := func(name string) int {
			switch {
			case strings.HasSuffix(name, ".pack"):
				return 0
			case strings.HasSuffix(name, ".rev"):
				return 1
			default:
				return 2
			}
		}
		var files []string
		for _, e := range entries {
			if e.Type().IsRegular() && packFileName.MatchString(e.Name()) {
				files = append(files, e.Name())
			}
		}
		sort.Slice(files, func(i, j int) bool {
			oi, oj := extOrder(files[i]), extOrder(files[j])
			if oi != oj {
				return oi < oj
			}
			return files[i] < files[j]
		})
		for _, name := range files {
			dstRel := "objects/pack/" + name
			if st, err := gitRoot.Lstat(dstRel); err == nil {
				if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
					return prevOID
				}
				continue
			} else if !errors.Is(err, os.ErrNotExist) {
				return prevOID
			}
			if err := copyFileAtomicInRoot(gitRoot, filepath.Join(packTmp, name), dstRel, 0o644); err != nil {
				return prevOID
			}
		}
	}

	if err := writeFileAtomicInRoot(gitRoot, refRel, []byte(defOID+"\n"), 0o644); err != nil {
		return prevOID
	}
	return defOID
}

func ensureRealDirsNoRemove(root *os.Root, dirRel string) error {
	dirRel = strings.Trim(dirRel, "/")
	if dirRel == "" || dirRel == "." {
		return nil
	}
	cur := ""
	for _, seg := range strings.Split(dirRel, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return fmt.Errorf("%w: directory escapes root", ErrTamperedWorktree)
		}
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		st, err := root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if err := root.Mkdir(cur, 0o755); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return fmt.Errorf("%w: %s is not a real directory", ErrTamperedWorktree, cur)
		}
	}
	return nil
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
	return m.ReopenExistingFor(ctx, repoName, "", "", issueKey, worktreeKey, branch, defaultBranch, formerKeys)
}

// ReopenExistingFor validates an existing work directory against its stored identity
// record when the remote is unreachable.
func (m *Manager) ReopenExistingFor(ctx context.Context, repoName, repoID, issueID, issueKey, worktreeKey, branch, defaultBranch string, formerKeys []string) (string, error) {
	if err := ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch, formerKeys); err != nil {
		return "", err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return "", err
	}
	if worktreeKey == "" {
		worktreeKey = WorktreeKey(issueKey, issueID, branch, formerKeys, false)
	}
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return "", err
	}
	unlockWT := m.lockWorktree(worktreeKey)
	defer unlockWT()
	unlock := m.lockRepo(repoName)
	defer unlock()

	if err := m.checkWorktreeMetaMatches(worktreeKey, issueID, normalizeRepoID(repoID, repoName), repoName, branch); err != nil {
		return "", err
	}
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return "", err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return "", err
	}
	wtRoot, err := m.openWorktreeRoot(worktreeKey)
	if err != nil {
		return "", err
	}
	_ = wtRoot.Close()
	if _, ok, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch); err != nil || !ok {
		return "", fmt.Errorf("local branch %s is missing", branch)
	}
	return wtPath, nil
}

// CommitRequest describes committing non-ignored changes from work/<issueKey> onto
// refs/heads/<branch> using only the runner's bare repository and a private index.
type CommitRequest struct {
	RepoName          string
	RepoID            string
	DefaultBranch     string
	Branch            string
	IssueID           string
	IssueKey          string
	WorktreeKey       string
	FormerKeys        []string
	Message           string
	Coauthor          string
	AuthorName        string
	AuthorEmail       string
	MergeSecondParent string
	ConflictFiles     []string
	ConflictState     map[string]string
	ConflictRenames   map[string][]string
	ConflictAsked     []string
	LeakAllow         []string
	Public            bool
}

// ConflictError reports unresolved merge conflicts, separating files with
// conflict markers from unchanged conflict files without markers.
type ConflictError struct {
	Files         []string
	MarkerFiles   []string
	UnmarkedFiles []string
}

func (e *ConflictError) Error() string {
	return ErrConflicts.Error() + ": " + strings.Join(e.Files, ", ")
}

func (e *ConflictError) Unwrap() error { return ErrConflicts }

// CommitResult reports whether a new commit was created.
type CommitResult struct {
	Committed         bool
	HeadOID           string
	UnresolvedFiles   []string
	UnmarkedFiles     []string
	KeptConflictFiles []string
}

// ResetRequest describes restoring work/<wtKey> to refs/heads/<branch>.
type ResetRequest struct {
	RepoName      string
	RepoID        string
	DefaultBranch string
	BaseBranch    string
	Branch        string
	IssueID       string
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
// and work/<wtKey> while no program is running.
type IntegrateRequest struct {
	RepoName          string
	RepoID            string
	DefaultBranch     string
	Branch            string
	IssueID           string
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
	ConflictState     map[string]string
	ConflictRenames   map[string][]string
	ConflictAsked     []string
	LeakAllow         []string
	Public            bool
	SquashBases       []SquashBase
}

// IntegrateResult reports the outcome of integrating a commit into the branch and worktree.
type IntegrateResult struct {
	HeadOID           string
	CommittedOID      string
	Changed           bool
	Merged            bool
	ResolvedConflicts bool
	Conflicts         bool
	SecondParent      string
	ConflictFiles     []string
	ConflictState     map[string]string
	ConflictRenames   map[string][]string
	KeptConflictFiles []string
	MergeBaseOID      string
	MergeBasePR       int64
}

// FetchRemoteBranch fetches refs/heads/<branch> (if present) into repos/<name>.git
// via an isolated bare directory and returns its remote commit ID.
func (m *Manager) FetchRemoteBranch(ctx context.Context, repoName, cloneURL, defaultBranch, branch, issueKey, token string) (string, bool, error) {
	return m.FetchRemoteBranchFor(ctx, repoName, cloneURL, defaultBranch, branch, "", issueKey, nil, token)
}

// FetchRemoteBranchAny fetches refs/heads/<branch> accepting former project keys.
func (m *Manager) FetchRemoteBranchAny(ctx context.Context, repoName, cloneURL, defaultBranch, branch, issueKey string, formerKeys []string, token string) (string, bool, error) {
	return m.FetchRemoteBranchFor(ctx, repoName, cloneURL, defaultBranch, branch, "", issueKey, formerKeys, token)
}

// FetchRemoteBranchFor fetches refs/heads/<branch> accepting neutral or key-based issue branches.
func (m *Manager) FetchRemoteBranchFor(ctx context.Context, repoName, cloneURL, defaultBranch, branch, issueID, issueKey string, formerKeys []string, token string) (string, bool, error) {
	if err := ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch, formerKeys); err != nil {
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
	if err := ValidateJobBranchFor(req.Branch, req.IssueID, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	repoPath, err := m.repoPath(req.RepoName)
	if err != nil {
		return res, err
	}
	wtKey := req.WorktreeKey
	if wtKey == "" {
		wtKey = WorktreeKey(req.IssueKey, req.IssueID, req.Branch, req.FormerKeys, false)
	}
	wtPath, err := m.WorktreePath(wtKey)
	if err != nil {
		return res, err
	}

	unlock := m.lockRepo(req.RepoName)
	defer unlock()

	if err := m.checkWorktreeMetaMatches(wtKey, req.IssueID, normalizeRepoID(req.RepoID, req.RepoName), req.RepoName, req.Branch); err != nil {
		return res, err
	}
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return res, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return res, err
	}
	wtRoot, err := m.openWorktreeRoot(wtKey)
	if err != nil {
		return res, err
	}
	defer wtRoot.Close()
	return m.commitTurnLocked(ctx, repoPath, wtKey, wtPath, wtRoot, req)
}

func (m *Manager) commitTurnLocked(ctx context.Context, repoPath, wtKey, wtPath string, wtRoot *os.Root, req CommitRequest) (CommitResult, error) {
	var res CommitResult
	var kept []string
	if len(req.ConflictFiles) > 0 {
		inConflict := make(map[string]bool, len(req.ConflictFiles))
		hasMarker := make(map[string]bool, len(req.ConflictFiles))
		curFP := make(map[string]string, len(req.ConflictFiles))
		for _, rel := range req.ConflictFiles {
			if inConflict[rel] {
				continue
			}
			inConflict[rel] = true
			has, fp, err := inspectConflictFile(wtRoot, rel)
			if err != nil {
				return res, err
			}
			hasMarker[rel] = has
			curFP[rel] = fp
		}

		remainingSet := make(map[string]bool)
		var remaining, remainingMarkers, remainingUnmarked []string
		// First pass: check conflict markers and unchanged non-missing paths.
		for _, rel := range req.ConflictFiles {
			if remainingSet[rel] {
				continue
			}
			if hasMarker[rel] {
				remainingSet[rel] = true
				remaining = append(remaining, rel)
				remainingMarkers = append(remainingMarkers, rel)
				continue
			}
			if want, ok := req.ConflictState[rel]; ok && want != "" && want != conflictStateMissing && curFP[rel] == want {
				if slices.Contains(req.ConflictAsked, rel) {
					if !slices.Contains(kept, rel) {
						kept = append(kept, rel)
					}
				} else {
					remainingSet[rel] = true
					remaining = append(remaining, rel)
					remainingUnmarked = append(remainingUnmarked, rel)
				}
			}
		}
		// Second pass: handle absent paths (such as the old path of a rename/rename
		// conflict). Never report an absent path as a kept file, and do not ask about
		// it when its related renamed paths changed or already cover the question.
		for _, rel := range req.ConflictFiles {
			if remainingSet[rel] || hasMarker[rel] {
				continue
			}
			want, ok := req.ConflictState[rel]
			if !ok || want != conflictStateMissing || curFP[rel] != conflictStateMissing {
				continue
			}
			if related := req.ConflictRenames[rel]; len(related) > 0 {
				if renameRelatedChanged(related, inConflict, req.ConflictState, hasMarker, curFP) {
					continue
				}
				if renameRelatedCovered(related, inConflict, remainingSet, req.ConflictAsked) {
					continue
				}
			}
			if !slices.Contains(req.ConflictAsked, rel) {
				remainingSet[rel] = true
				remaining = append(remaining, rel)
				remainingUnmarked = append(remainingUnmarked, rel)
			}
		}
		if len(remaining) > 0 {
			slices.Sort(remaining)
			slices.Sort(remainingUnmarked)
			res.UnresolvedFiles = remaining
			res.UnmarkedFiles = remainingUnmarked
			return res, &ConflictError{
				Files:         remaining,
				MarkerFiles:   remainingMarkers,
				UnmarkedFiles: remainingUnmarked,
			}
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
	if parentOID, err = m.alignBranchWithWorktree(ctx, repoPath, wtKey, req.Branch, parentOID); err != nil {
		return res, err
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
		return res, m.noteWorktreeHead(wtKey, parentOID)
	}
	if err := m.checkTreeLeaks(ctx, repoPath, parentTree, newTree, req.MergeSecondParent, req.LeakAllow); err != nil {
		return res, err
	}

	msg := strings.TrimSpace(stripTrailers(refs.StripRunnerPathsWith(req.Message, []string{wtPath}, []string{filepath.Dir(m.WorkDir)})))
	if req.Public {
		msg = strings.TrimSpace(StripProjectKeys(msg, req.IssueKey, req.FormerKeys))
	}
	if msg == "" {
		if req.Public {
			msg = NeutralCommitMessage
		} else {
			msg = req.IssueKey
		}
	}
	if len(kept) > 0 {
		msg += "\n\nKept unchanged conflict files: " + formatConflictPathList(kept)
	}
	if coauthor := cleanCoauthorLine(req.Coauthor); coauthor != "" && req.MergeSecondParent == "" {
		msg += "\n\n" + coauthor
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
	res.KeptConflictFiles = kept
	return res, m.noteWorktreeHead(wtKey, commitOID)
}

// maxNearestCommits limits how far back nearestCommit looks.
const maxNearestCommits = 200

// nearestCommit returns the commit of the branch whose files differ least from those of the copy, and
// the newest of several. Runners before 2.5.4 did not write down which commit a copy holds.
func (m *Manager) nearestCommit(ctx context.Context, repoPath, wtKey, branchOID string) (string, error) {
	wtPath := filepath.Join(m.WorkDir, wtKey)
	idxFile, err := m.newTempIndex()
	if err != nil {
		return "", err
	}
	defer os.Remove(idxFile)
	opts := gitOpts{gitDir: repoPath, workTree: wtPath, indexFile: idxFile, dir: wtPath, emptyHome: m.emptyHome}
	if _, _, err := m.gitRun(ctx, opts, "read-tree", branchOID); err != nil {
		return "", err
	}
	if _, _, err := m.gitRun(ctx, opts, "add", "--all", "--", "."); err != nil {
		return "", err
	}
	tree, _, err := m.gitRun(ctx, opts, "write-tree")
	if err != nil {
		return "", err
	}
	bare := gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}
	commits, _, err := m.gitRun(ctx, bare, "rev-list", "--topo-order", "-n", strconv.Itoa(maxNearestCommits), branchOID)
	if err != nil {
		return "", err
	}
	nearest, fewest := branchOID, -1
	for _, oid := range strings.Fields(commits) {
		names, _, err := m.gitRun(ctx, bare, "diff-tree", "-r", "--name-only", oid, strings.TrimSpace(tree))
		if err != nil {
			return "", err
		}
		if n := strings.Count(names, "\n"); fewest < 0 || n < fewest {
			nearest, fewest = oid, n
		}
		if fewest == 0 {
			break
		}
	}
	return nearest, nil
}

// alignBranchWithWorktree puts the branch back to the commit whose files the copy holds, when the
// branch went ahead without it, and returns where the branch is. A commit on top of the newer one
// would take back everything that came between, because the old files look like edits. Nothing is
// lost: the newer commits are at the remote, and Integrate brings them with their files.
func (m *Manager) alignBranchWithWorktree(ctx context.Context, repoPath, wtKey, branch, branchOID string) (string, error) {
	held, err := m.worktreeHead(ctx, repoPath, wtKey)
	if err == nil && held == "" {
		held, err = m.nearestCommit(ctx, repoPath, wtKey, branchOID)
	}
	if err != nil || held == branchOID {
		return branchOID, err
	}
	if behind, err := m.isAncestor(ctx, repoPath, held, branchOID); err != nil || !behind {
		return branchOID, err
	}
	remoteOID, ok, err := m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+branch)
	if err != nil {
		return branchOID, err
	}
	safe := false
	if ok {
		if safe, err = m.isAncestor(ctx, repoPath, branchOID, remoteOID); err != nil {
			return branchOID, err
		}
	}
	if !safe {
		return branchOID, fmt.Errorf("branch %s is ahead of its work directory (%s) with commits that are not at the remote", branch, held)
	}
	if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", "refs/heads/"+branch, held, branchOID); err != nil {
		return branchOID, err
	}
	return held, nil
}

// ResetWorktree restores all tracked files and removes all non-ignored untracked
// files in work/<issueKey> to match refs/heads/<branch> in repos/<name>.git.
// Ignored files survive, and symlink parents are never traversed.
func (m *Manager) ResetWorktree(ctx context.Context, req ResetRequest) (ResetResult, error) {
	var res ResetResult
	if err := ValidateJobBranchFor(req.Branch, req.IssueID, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	repoPath, err := m.repoPath(req.RepoName)
	if err != nil {
		return res, err
	}
	wtKey := req.WorktreeKey
	if wtKey == "" {
		wtKey = WorktreeKey(req.IssueKey, req.IssueID, req.Branch, req.FormerKeys, false)
	}
	wtPath, err := m.WorktreePath(wtKey)
	if err != nil {
		return res, err
	}

	unlock := m.lockRepo(req.RepoName)
	defer unlock()

	if err := m.checkWorktreeMetaMatches(wtKey, req.IssueID, normalizeRepoID(req.RepoID, req.RepoName), req.RepoName, req.Branch); err != nil {
		return res, err
	}
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return res, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return res, err
	}
	wtRoot, err := m.openWorktreeRoot(wtKey)
	if err != nil {
		return res, err
	}
	defer wtRoot.Close()

	headOID, err := m.worktreeHead(ctx, repoPath, wtKey)
	if err != nil {
		return res, err
	}
	if headOID == "" {
		branchRef := "refs/heads/" + req.Branch
		var ok bool
		headOID, ok, err = m.revParseCommit(ctx, repoPath, branchRef)
		if err != nil {
			return res, err
		}
		if !ok {
			return res, fmt.Errorf("branch %s has no commit", req.Branch)
		}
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
		if err := ensureNoSymlinkParentsRoot(wtRoot, rel); err != nil {
			return res, err
		}
		if err := removeInRoot(wtRoot, rel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, err
		}
		pruneEmptyParentsRoot(wtRoot, path.Dir(rel))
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
			if err := ensureNoSymlinkParentsRoot(wtRoot, rel); err != nil {
				return res, err
			}
			e, ok := entries[rel]
			if !ok || e.mode == "160000" {
				continue
			}
			targets = append(targets, blobTarget{
				oid:  e.oid,
				mode: e.mode,
				rel:  rel,
			})
			if !seen[rel] {
				seen[rel] = true
				res.Files = append(res.Files, rel)
			}
		}
		if err := m.streamBlobsToFiles(ctx, repoPath, wtRoot, targets); err != nil {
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
	if err := ValidateJobBranchFor(req.Branch, req.IssueID, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	if !isHexOID(req.TargetOID) {
		return res, fmt.Errorf("invalid target commit id")
	}
	repoPath, err := m.repoPath(req.RepoName)
	if err != nil {
		return res, err
	}
	wtKey := req.WorktreeKey
	if wtKey == "" {
		wtKey = WorktreeKey(req.IssueKey, req.IssueID, req.Branch, req.FormerKeys, false)
	}
	wtPath, err := m.WorktreePath(wtKey)
	if err != nil {
		return res, err
	}

	unlock := m.lockRepo(req.RepoName)
	defer unlock()

	if err := m.checkWorktreeMetaMatches(wtKey, req.IssueID, normalizeRepoID(req.RepoID, req.RepoName), req.RepoName, req.Branch); err != nil {
		return res, err
	}
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return res, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return res, err
	}
	wtRoot, err := m.openWorktreeRoot(wtKey)
	if err != nil {
		return res, err
	}
	defer wtRoot.Close()

	if _, ok, err := m.revParseCommit(ctx, repoPath, req.TargetOID); err != nil || !ok {
		return res, fmt.Errorf("target commit %s not found", req.TargetOID)
	}

	// Commit any uncommitted edits left in the working copy before integrating.
	comRes, err := m.commitTurnLocked(ctx, repoPath, wtKey, wtPath, wtRoot, CommitRequest{
		RepoName:          req.RepoName,
		RepoID:            req.RepoID,
		DefaultBranch:     req.DefaultBranch,
		Branch:            req.Branch,
		IssueID:           req.IssueID,
		IssueKey:          req.IssueKey,
		WorktreeKey:       wtKey,
		FormerKeys:        req.FormerKeys,
		Message:           req.CommitMessage,
		AuthorName:        req.AuthorName,
		AuthorEmail:       req.AuthorEmail,
		MergeSecondParent: req.MergeSecondParent,
		ConflictFiles:     req.ConflictFiles,
		ConflictState:     req.ConflictState,
		ConflictRenames:   req.ConflictRenames,
		ConflictAsked:     req.ConflictAsked,
		LeakAllow:         req.LeakAllow,
		Public:            req.Public,
	})
	if err != nil {
		return res, err
	}

	branchRef := "refs/heads/" + req.Branch
	localOID := comRes.HeadOID
	res.HeadOID = localOID
	if comRes.Committed {
		res.CommittedOID = comRes.HeadOID
	}
	res.ResolvedConflicts = comRes.Committed && len(req.ConflictFiles) > 0
	if comRes.Committed && len(comRes.KeptConflictFiles) > 0 {
		res.KeptConflictFiles = comRes.KeptConflictFiles
	}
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
		if err := m.materializeTreeDiff(ctx, repoPath, wtRoot, localOID, req.TargetOID); err != nil {
			return res, err
		}
		if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", branchRef, req.TargetOID, localOID); err != nil {
			return res, err
		}
		res.HeadOID = req.TargetOID
		res.Changed = true
		return res, m.noteWorktreeHead(wtKey, req.TargetOID)
	}

	// Diverged: perform a three-way merge in memory/objects using git merge-tree --write-tree.
	raw, errStr, code, usedBase, err := m.mergeTreeWithFallback(ctx, repoPath, localOID, req.TargetOID, req.SquashBases)
	if code == 0 && err == nil {
		treeOID, _, _ := parseMergeTreeOutput(raw)
		if !isHexOID(treeOID) {
			return res, fmt.Errorf("unexpected merge-tree result")
		}
		msg := strings.TrimSpace(stripTrailers(req.MergeMessage))
		if req.Public {
			msg = strings.TrimSpace(StripProjectKeys(msg, req.IssueKey, req.FormerKeys))
		}
		if msg == "" {
			if req.Public {
				msg = NeutralMergeMessage
			} else {
				msg = req.IssueKey + " merge"
			}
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
		if err := m.materializeTreeDiff(ctx, repoPath, wtRoot, localOID, treeOID); err != nil {
			return res, err
		}
		if _, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", branchRef, mergeOID, localOID); err != nil {
			return res, err
		}
		res.HeadOID = mergeOID
		res.Changed = true
		res.Merged = true
		res.MergeBaseOID = usedBase.HeadSHA
		res.MergeBasePR = usedBase.PRNumber
		return res, m.noteWorktreeHead(wtKey, mergeOID)
	}
	if code == 1 {
		treeOID, files, _ := parseMergeTreeOutput(raw)
		if !isHexOID(treeOID) {
			return res, fmt.Errorf("unexpected merge-tree conflict result")
		}
		if err := m.materializeTreeDiff(ctx, repoPath, wtRoot, localOID, treeOID); err != nil {
			return res, err
		}
		conflictRenames := parseMergeTreeRenames(raw, files)
		conflictState, snapErr := snapshotUnmarkedConflicts(wtRoot, files)
		res.HeadOID = localOID
		res.Changed = true
		res.Conflicts = true
		res.SecondParent = req.TargetOID
		res.ConflictFiles = files
		res.ConflictState = conflictState
		res.ConflictRenames = conflictRenames
		res.MergeBaseOID = usedBase.HeadSHA
		res.MergeBasePR = usedBase.PRNumber
		if snapErr != nil {
			return res, snapErr
		}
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

func (m *Manager) materializeTreeDiff(ctx context.Context, repoPath string, wtRoot *os.Root, oldOID, newTreeish string) error {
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
		if err := ensureNoSymlinkParentsRoot(wtRoot, rel); err != nil {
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
				rel:  rel,
			})
		}
	}

	for _, rel := range deletes {
		if err := removeInRoot(wtRoot, rel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		pruneEmptyParentsRoot(wtRoot, path.Dir(rel))
	}

	if err := m.streamBlobsToFiles(ctx, repoPath, wtRoot, targets); err != nil {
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

const (
	conflictStateMissing        = "missing"
	maxKeptConflictMessageFiles = 20
)

func formatConflictPathList(files []string) string {
	limit := min(len(files), maxKeptConflictMessageFiles)
	shown := make([]string, 0, limit)
	for _, f := range files[:limit] {
		clean := strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == '\t' {
				return ' '
			}
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, f)
		shown = append(shown, clean)
	}
	list := strings.Join(shown, ", ")
	if extra := len(files) - limit; extra > 0 {
		return fmt.Sprintf("%s, and %d more", list, extra)
	}
	return list
}

func parseMergeTreeRenames(raw []byte, files []string) map[string][]string {
	parts := bytes.Split(raw, []byte{0})
	msgStart := len(parts)
	for i := 1; i < len(parts); i++ {
		if len(parts[i]) == 0 {
			msgStart = i + 1
			break
		}
	}
	inFiles := make(map[string]bool, len(files))
	for _, f := range files {
		inFiles[f] = true
	}
	type renameTriple struct {
		old string
		p1  string
		p2  string
	}
	var triples []renameTriple
	movedByFD := make(map[string][]string)
	for i := msgStart; i < len(parts); {
		if len(parts[i]) == 0 {
			break
		}
		n, err := strconv.Atoi(string(parts[i]))
		if err != nil || n < 0 {
			break
		}
		i++
		if i+n+1 >= len(parts) {
			break
		}
		recPaths := parts[i : i+n]
		conflictType := string(parts[i+n])
		i += n + 2
		switch conflictType {
		case "CONFLICT (rename/rename)":
			if n != 3 {
				continue
			}
			oldPath := string(recPaths[0])
			p1 := string(recPaths[1])
			p2 := string(recPaths[2])
			if inFiles[oldPath] && isSafeRelTreePath(oldPath) && isSafeRelTreePath(p1) && isSafeRelTreePath(p2) {
				triples = append(triples, renameTriple{old: oldPath, p1: p1, p2: p2})
			}
		case "CONFLICT (file/directory)":
			if n != 2 {
				continue
			}
			moved := string(recPaths[0])
			orig := string(recPaths[1])
			if inFiles[moved] && isSafeRelTreePath(moved) && isSafeRelTreePath(orig) && !slices.Contains(movedByFD[orig], moved) {
				movedByFD[orig] = append(movedByFD[orig], moved)
			}
		}
	}
	if len(triples) == 0 {
		return nil
	}
	var renames map[string][]string
	for _, tr := range triples {
		for _, target := range []string{tr.p1, tr.p2} {
			var resolved []string
			if moved := movedByFD[target]; len(moved) > 0 {
				resolved = moved
			} else if inFiles[target] {
				resolved = []string{target}
			}
			for _, r := range resolved {
				if r == tr.old {
					continue
				}
				if renames == nil {
					renames = make(map[string][]string)
				}
				if !slices.Contains(renames[tr.old], r) {
					renames[tr.old] = append(renames[tr.old], r)
				}
			}
		}
	}
	for old := range renames {
		sort.Strings(renames[old])
	}
	return renames
}

func renameRelatedChanged(related []string, inConflict map[string]bool, conflictState map[string]string, hasMarker map[string]bool, curFP map[string]string) bool {
	for _, r := range related {
		if hasMarker[r] {
			continue
		}
		if wantR, ok := conflictState[r]; ok && wantR != "" {
			if fpR, inspected := curFP[r]; inspected && fpR != wantR {
				return true
			}
		} else if inConflict[r] {
			// r originally had conflict markers (so not in conflictState) and no longer has them.
			return true
		}
	}
	return false
}

func renameRelatedCovered(related []string, inConflict, remaining map[string]bool, asked []string) bool {
	hasAny := false
	for _, r := range related {
		if !inConflict[r] {
			continue
		}
		hasAny = true
		if !remaining[r] && !slices.Contains(asked, r) {
			return false
		}
	}
	return hasAny
}

func snapshotUnmarkedConflicts(wtRoot *os.Root, files []string) (map[string]string, error) {
	var state map[string]string
	var firstErr error
	for _, rel := range files {
		has, fp, err := inspectConflictFile(wtRoot, rel)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if has {
			continue
		}
		if state == nil {
			state = make(map[string]string)
		}
		state[rel] = fp
	}
	return state, firstErr
}

func dirConflictFingerprint(wtRoot *os.Root, rel string) (bool, string, error) {
	f, err := wtRoot.OpenFile(rel, os.O_RDONLY|openNoFollow, 0)
	if err != nil {
		if isMissingPathError(err) {
			return false, conflictStateMissing, nil
		}
		return false, "", err
	}
	defer f.Close()
	fst, err := f.Stat()
	if err != nil {
		return false, "", err
	}
	if !fst.IsDir() {
		return false, fmt.Sprintf("other:%d", fst.Mode().Type()), nil
	}
	entries, err := f.ReadDir(-1)
	if err != nil {
		return false, "", err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})
	h := sha256.New()
	for _, e := range entries {
		_, _ = fmt.Fprintf(h, "%s:%x\n", e.Name(), uint32(e.Type()))
	}
	return false, fmt.Sprintf("dir:%x", h.Sum(nil)), nil
}

func hasConflictMarkers(wtRoot *os.Root, rel string) (bool, error) {
	has, _, err := inspectConflictFile(wtRoot, rel)
	return has, err
}

func inspectConflictFile(wtRoot *os.Root, rel string) (bool, string, error) {
	if !isSafeRelTreePath(rel) {
		return false, "", fmt.Errorf("%w: unsafe conflict path %q", ErrTamperedWorktree, rel)
	}
	if err := ensureNoSymlinkParentsRoot(wtRoot, rel); err != nil {
		if isMissingPathError(err) {
			return false, conflictStateMissing, nil
		}
		return false, "", err
	}
	st, err := wtRoot.Lstat(rel)
	if isMissingPathError(err) {
		return false, conflictStateMissing, nil
	}
	if err != nil {
		return false, "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		target, err := wtRoot.Readlink(rel)
		if err != nil {
			if isMissingPathError(err) {
				return false, conflictStateMissing, nil
			}
			return false, "", err
		}
		sum := sha256.Sum256([]byte(target))
		return false, fmt.Sprintf("symlink:%x", sum), nil
	}
	if st.IsDir() {
		return dirConflictFingerprint(wtRoot, rel)
	}
	if !st.Mode().IsRegular() {
		return false, fmt.Sprintf("other:%d", st.Mode().Type()), nil
	}
	f, err := wtRoot.OpenFile(rel, os.O_RDONLY|openNoFollow, 0)
	if err != nil {
		if isMissingPathError(err) {
			return false, conflictStateMissing, nil
		}
		return false, "", err
	}
	defer f.Close()
	fst, err := f.Stat()
	if err != nil {
		return false, "", err
	}
	if !fst.Mode().IsRegular() {
		return false, fmt.Sprintf("other:%d", fst.Mode().Type()), nil
	}
	// Use ReadSlice with a fixed buffer so lines longer than 1 MiB never fail,
	// and hash every byte in the same pass to fingerprint unmarked conflicts.
	h := sha256.New()
	r := bufio.NewReaderSize(f, 16<<10)
	startOfLine := true
	for {
		chunk, err := r.ReadSlice('\n')
		if len(chunk) > 0 {
			if startOfLine && (bytes.HasPrefix(chunk, []byte("<<<<<<< ")) || bytes.HasPrefix(chunk, []byte(">>>>>>> "))) {
				return true, "", nil
			}
			_, _ = h.Write(chunk)
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			startOfLine = false
		case err == nil:
			startOfLine = true
		case errors.Is(err, io.EOF):
			execBit := 0
			if fst.Mode().Perm()&0o100 != 0 {
				execBit = 1
			}
			return false, fmt.Sprintf("file:%d:%x", execBit, h.Sum(nil)), nil
		default:
			return false, "", err
		}
	}
}

// FormatCommitMessage extracts the last line beginning with "Commit: " from answer,
// rewrites runner paths, strips authorship/tool trailers, and rejects email addresses
// or agent-maker links, falling back to the title of the issue.
func FormatCommitMessage(answer, issueKey, issueTitle string) string {
	return FormatCommitMessageIn(answer, issueKey, issueTitle, nil, nil)
}

// ProgramCoauthor returns the officially documented Co-authored-by trailer line
// for prog, or "" when the program has none documented in its current official
// documentation or source.
func ProgramCoauthor(prog string) string {
	switch strings.ToLower(strings.TrimSpace(prog)) {
	case "claude code":
		return "Co-authored-by: Claude Code <noreply@anthropic.com>"
	case "codex":
		return "Co-authored-by: Codex <noreply@openai.com>"
	default:
		// Antigravity and OpenCode do not document a co-author trailer in their
		// current official docs or source (OpenCode removed its early bash.txt
		// trailer by v1.0.0).
		return ""
	}
}

func cleanCoauthorLine(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	line := strings.TrimSpace(b.String())
	if !strings.HasPrefix(line, "Co-authored-by: ") || !strings.Contains(line, "<") || !strings.Contains(line, ">") {
		return ""
	}
	return line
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

// CleanPRTitle applies path stripping and commit-message cleaning rules to a pull request title,
// falling back to issueKey when the cleaned title is empty or rejected.
func CleanPRTitle(title, issueKey string) string {
	return CleanPRTitleIn(title, issueKey, nil, nil)
}

// CleanPRBody removes runner paths, "Commit:" lines, PR block markers, authorship/tool trailers,
// emails, and agent-maker links while keeping Markdown indentation and blank lines.
func CleanPRBody(msg string) string {
	return CleanPRBodyIn(msg, nil, nil)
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
	defOID, jobOID, _, err := m.syncBareStatus(ctx, repoPath, u, allowHTTP, token, defaultBranch, jobBranch)
	return defOID, jobOID, err
}

func (m *Manager) syncBareStatus(ctx context.Context, repoPath string, u *url.URL, allowHTTP bool, token, defaultBranch, jobBranch string) (string, string, bool, error) {
	exists, err := pathExistsNoFollow(repoPath)
	if err != nil {
		return "", "", false, err
	}
	objFmt := "sha1"
	var prevDefaultOID, prevJobOID string
	if exists {
		if err := m.sanitizeBareRepo(repoPath); err != nil {
			return "", "", false, err
		}
		objFmt = detectObjectFormat(filepath.Join(repoPath, "config"))
		prevDefaultOID, _, err = m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+defaultBranch)
		if err != nil {
			return "", "", false, err
		}
		prevJobOID, _, err = m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+jobBranch)
		if err != nil {
			return "", "", false, err
		}
	}

	syncDir, err := m.newBareTemp("fetch-", objFmt)
	if err != nil {
		return "", "", false, err
	}
	defer os.RemoveAll(syncDir)

	if exists {
		// Borrow objects read-only so incremental fetches download only deltas,
		// while never running token-bearing git inside repos/<name>.git.
		syncRoot, err := os.OpenRoot(syncDir)
		if err != nil {
			return "", "", false, err
		}
		if err := syncRoot.MkdirAll("objects/info", 0o700); err != nil {
			_ = syncRoot.Close()
			return "", "", false, err
		}
		err = writeFileAtomicInRoot(syncRoot, "objects/info/alternates", []byte(filepath.Join(repoPath, "objects")+"\n"), 0o600)
		_ = syncRoot.Close()
		if err != nil {
			return "", "", false, err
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
		return "", "", false, fmt.Errorf("%w: %v", ErrRemoteUnreachable, err)
	}
	remoteDefaultOID, ok := heads[defaultRef]
	if !ok {
		return "", "", false, fmt.Errorf("default branch %q not found on remote", defaultBranch)
	}
	remoteJobOID := heads[jobRef]
	disappeared := false

	fetch := func(includeJob bool) (string, error) {
		fetchArgs := []string{
			"fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=",
			"--", u.String(),
			"+" + defaultRef + ":refs/remotes/origin/" + defaultBranch,
		}
		if includeJob {
			fetchArgs = append(fetchArgs, "+"+jobRef+":refs/remotes/origin/"+jobBranch)
		}
		_, errStr, fErr := m.gitRun(ctx, gitOpts{
			gitDir:     syncDir,
			allowHTTPS: true,
			allowHTTP:  allowHTTP,
			credURL:    u,
			token:      token,
			timeout:    networkGitTimeout,
			emptyHome:  m.emptyHome,
		}, fetchArgs...)
		return errStr, fErr
	}
	if errStr, err := fetch(remoteJobOID != ""); err != nil {
		// Re-list once when a branch disappears between ls-remote and fetch (for example after a merge).
		if remoteJobOID != "" && ctx.Err() == nil && isMissingRemoteRef(errStr) {
			heads, lsErr := m.lsRemoteHeads(ctx, syncDir, u, allowHTTP, token, defaultRef, jobRef)
			if lsErr != nil {
				return "", "", false, fmt.Errorf("%w: %v", ErrRemoteUnreachable, lsErr)
			}
			newDefaultOID, hasDefault := heads[defaultRef]
			if !hasDefault {
				return "", "", false, fmt.Errorf("default branch %q not found on remote", defaultBranch)
			}
			if heads[jobRef] != "" {
				return "", "", false, fmt.Errorf("%w: %v", ErrRemoteUnreachable, err)
			}
			remoteDefaultOID = newDefaultOID
			remoteJobOID = ""
			disappeared = true
			if _, retryErr := fetch(false); retryErr != nil {
				return "", "", false, fmt.Errorf("%w: %v", ErrRemoteUnreachable, retryErr)
			}
		} else {
			return "", "", false, fmt.Errorf("%w: %v", ErrRemoteUnreachable, err)
		}
	}

	if !exists {
		if err := os.MkdirAll(filepath.Dir(repoPath), 0o700); err != nil {
			return "", "", false, err
		}
		if err := m.checkNoSymlinkChain(m.ReposDir, filepath.Dir(repoPath)); err != nil {
			return "", "", false, err
		}
		if err := os.Rename(syncDir, repoPath); err != nil {
			return "", "", false, err
		}
		if err := m.writeBareConfig(repoPath, objFmt); err != nil {
			return "", "", false, err
		}
		return remoteDefaultOID, remoteJobOID, disappeared, nil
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
		return "", "", false, err
	}
	return remoteDefaultOID, remoteJobOID, disappeared, nil
}

func isMissingRemoteRef(errStr string) bool {
	return strings.Contains(strings.ToLower(errStr), "couldn't find remote ref")
}

func (m *Manager) syncBareReview(ctx context.Context, repoPath string, u *url.URL, allowHTTP bool, token, repoName, defaultBranch, reviewBranch string, reviewPRNumber int64, reviewHeadSHA, wtKey string) (string, error) {
	exists, err := pathExistsNoFollow(repoPath)
	if err != nil {
		return "", err
	}
	objFmt := "sha1"
	var prevDefaultOID string
	if exists {
		if err := m.sanitizeBareRepo(repoPath); err != nil {
			return "", err
		}
		objFmt = detectObjectFormat(filepath.Join(repoPath, "config"))
		prevDefaultOID, _, err = m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+defaultBranch)
		if err != nil {
			return "", err
		}
	}
	syncDir, err := m.newBareTemp("fetch-", objFmt)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(syncDir)

	if exists {
		syncRoot, err := os.OpenRoot(syncDir)
		if err != nil {
			return "", err
		}
		if err := syncRoot.MkdirAll("objects/info", 0o700); err != nil {
			_ = syncRoot.Close()
			return "", err
		}
		err = writeFileAtomicInRoot(syncRoot, "objects/info/alternates", []byte(filepath.Join(repoPath, "objects")+"\n"), 0o600)
		_ = syncRoot.Close()
		if err != nil {
			return "", err
		}
		if prevDefaultOID != "" {
			_, _, _ = m.gitRun(ctx, gitOpts{gitDir: syncDir, emptyHome: m.emptyHome}, "update-ref", "refs/remotes/origin/"+defaultBranch, prevDefaultOID)
		}
	}

	defaultRef := "refs/heads/" + defaultBranch
	var branchRef, pullRef string
	listRefs := []string{defaultRef}
	if reviewBranch != "" && reviewBranch != defaultBranch && ValidateBranchName(reviewBranch) == nil {
		branchRef = "refs/heads/" + reviewBranch
		listRefs = append(listRefs, branchRef)
	}
	if reviewPRNumber > 0 {
		pullRef = fmt.Sprintf("refs/pull/%d/head", reviewPRNumber)
		listRefs = append(listRefs, pullRef)
	}
	heads, err := m.lsRemoteRefs(ctx, syncDir, u, allowHTTP, token, listRefs...)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrRemoteUnreachable, err)
	}
	remoteDefaultOID, ok := heads[defaultRef]
	if !ok {
		return "", fmt.Errorf("default branch %q not found on remote", defaultBranch)
	}

	const (
		fetchBranchRef = "refs/kura-review-fetch/branch"
		fetchPullRef   = "refs/kura-review-fetch/pull"
		fetchSHARef    = "refs/kura-review-fetch/sha"
	)
	fetchRefs := func(refspecs ...string) (string, error) {
		args := append([]string{
			"fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=",
			"--", u.String(),
		}, refspecs...)
		_, errStr, fErr := m.gitRun(ctx, gitOpts{
			gitDir:     syncDir,
			allowHTTPS: true,
			allowHTTP:  allowHTTP,
			credURL:    u,
			token:      token,
			timeout:    networkGitTimeout,
			emptyHome:  m.emptyHome,
		}, args...)
		return errStr, fErr
	}
	defaultSpec := "+" + defaultRef + ":refs/remotes/origin/" + defaultBranch
	fetchedBranch := false
	if branchRef != "" && heads[branchRef] != "" {
		errStr, fErr := fetchRefs(defaultSpec, "+"+branchRef+":"+fetchBranchRef)
		if fErr == nil {
			fetchedBranch = true
		} else if ctx.Err() == nil && isMissingRemoteRef(errStr) {
			if _, retryErr := fetchRefs(defaultSpec); retryErr != nil {
				return "", fmt.Errorf("%w: %v", ErrRemoteUnreachable, retryErr)
			}
		} else {
			return "", fmt.Errorf("%w: %v", ErrRemoteUnreachable, fErr)
		}
	} else {
		if _, fErr := fetchRefs(defaultSpec); fErr != nil {
			return "", fmt.Errorf("%w: %v", ErrRemoteUnreachable, fErr)
		}
	}

	hasCommitFromRef := func(ref string) bool {
		oid, ok, rErr := m.revParseCommit(ctx, syncDir, ref)
		if rErr != nil || !ok {
			return false
		}
		if oid == reviewHeadSHA {
			return true
		}
		anc, aErr := m.isAncestor(ctx, syncDir, reviewHeadSHA, oid)
		return aErr == nil && anc
	}

	found := fetchedBranch && hasCommitFromRef(fetchBranchRef)
	if !found && pullRef != "" && heads[pullRef] != "" {
		if _, fErr := fetchRefs("+" + pullRef + ":" + fetchPullRef); fErr == nil {
			found = hasCommitFromRef(fetchPullRef)
		} else if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if !found {
		// Fetch a raw commit SHA in an alternate-free bare directory so local
		// objects in repoPath never satisfy a commit missing from the remote.
		shaDir, sErr := m.newBareTemp("fetch-sha-", objFmt)
		if sErr != nil {
			return "", sErr
		}
		defer os.RemoveAll(shaDir)
		_, _, fErr := m.gitRun(ctx, gitOpts{
			gitDir:     shaDir,
			allowHTTPS: true,
			allowHTTP:  allowHTTP,
			credURL:    u,
			token:      token,
			timeout:    networkGitTimeout,
			emptyHome:  m.emptyHome,
		}, "fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=",
			"--", u.String(), reviewHeadSHA+":"+fetchSHARef)
		if fErr == nil {
			if oid, ok, rErr := m.revParseCommit(ctx, shaDir, fetchSHARef); rErr == nil && ok && oid == reviewHeadSHA {
				if _, _, lErr := m.gitRun(ctx, gitOpts{
					gitDir:    syncDir,
					allowFile: true,
					emptyHome: m.emptyHome,
				}, "fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=",
					"--upload-pack=git-upload-pack", "--", shaDir, "+"+fetchSHARef+":"+fetchSHARef); lErr == nil {
					found = true
				}
			}
		} else if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if !found {
		return "", fmt.Errorf("%w: commit %s could not be fetched from %s", ErrReviewHeadUnavailable, reviewHeadSHA[:7], repoName)
	}
	if _, ok, rErr := m.revParseCommit(ctx, syncDir, reviewHeadSHA); rErr != nil || !ok {
		return "", fmt.Errorf("%w: commit %s could not be verified in %s", ErrReviewHeadUnavailable, reviewHeadSHA[:7], repoName)
	}
	reviewRef := "refs/kura-review/" + wtKey
	if _, _, err := m.gitRun(ctx, gitOpts{gitDir: syncDir, emptyHome: m.emptyHome}, "update-ref", reviewRef, reviewHeadSHA); err != nil {
		return "", err
	}
	for _, tmp := range []string{fetchBranchRef, fetchPullRef, fetchSHARef} {
		_, _, _ = m.gitRun(ctx, gitOpts{gitDir: syncDir, emptyHome: m.emptyHome}, "update-ref", "-d", tmp)
	}

	if !exists {
		if err := os.MkdirAll(filepath.Dir(repoPath), 0o700); err != nil {
			return "", err
		}
		if err := m.checkNoSymlinkChain(m.ReposDir, filepath.Dir(repoPath)); err != nil {
			return "", err
		}
		if err := os.Rename(syncDir, repoPath); err != nil {
			return "", err
		}
		if err := m.writeBareConfig(repoPath, objFmt); err != nil {
			return "", err
		}
		return remoteDefaultOID, nil
	}
	if _, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    repoPath,
		allowFile: true,
		emptyHome: m.emptyHome,
	}, "fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=",
		"--upload-pack=git-upload-pack", "--", syncDir,
		"+refs/remotes/origin/"+defaultBranch+":refs/remotes/origin/"+defaultBranch,
		"+"+reviewRef+":"+reviewRef); err != nil {
		return "", err
	}
	return remoteDefaultOID, nil
}

// BranchHead returns the commit ID of refs/heads/<branch> from the runner's bare repository.
// The agent's working copy .git directory is never read.
func (m *Manager) BranchHead(ctx context.Context, repoName, issueKey, branch, defaultBranch string) (string, error) {
	return m.BranchHeadAny(ctx, repoName, issueKey, branch, defaultBranch, nil)
}

// BranchHeadAny returns the commit ID of refs/heads/<branch> accepting former project keys.
func (m *Manager) BranchHeadAny(ctx context.Context, repoName, issueKey, branch, defaultBranch string, formerKeys []string) (string, error) {
	return m.BranchHeadFor(ctx, repoName, "", issueKey, branch, defaultBranch, formerKeys)
}

// BranchHeadFor returns the commit ID of refs/heads/<branch> accepting neutral or key-based issue branches.
func (m *Manager) BranchHeadFor(ctx context.Context, repoName, issueID, issueKey, branch, defaultBranch string, formerKeys []string) (string, error) {
	if err := ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch, formerKeys); err != nil {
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
	BaseBranch    string
	Branch        string
	IssueID       string
	IssueKey      string
	FormerKeys    []string
	// BaseOID is the commit the job started from when no remote branch existed.
	BaseOID string
	// ExpectedRemoteOID is the last known remote commit ID ("" if branch did not exist on remote).
	ExpectedRemoteOID string
	// PushToken opens CloneURL. It only reads when the server passes the push on.
	PushToken string
	// Through is where the commits go when that is not CloneURL.
	Through PushAccess
}

// PushAccess says where a push goes and what opens it.
type PushAccess struct {
	// URL is the address of the server, which passes the push on, or empty for the repository itself.
	URL   string
	Token string
	// Again waits before another try of a push that did not get through to the server,
	// and fails when none is left. Without it there is one try.
	Again func(ctx context.Context) error
}

// target is where a push goes: access when it names an address, else the repository at
// u with token.
func (a PushAccess) target(u *url.URL, allowHTTP bool, token string) (*url.URL, bool, string, error) {
	if a.URL == "" {
		return u, allowHTTP, token, nil
	}
	to, toHTTP, err := ValidateCloneURL(a.URL)
	if err != nil {
		return nil, false, "", err
	}
	return to, toHTTP, a.Token, ValidateToken(a.Token)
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
	if err := ValidateJobBranchFor(req.Branch, req.IssueID, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	u, allowHTTP, err := ValidateCloneURL(req.CloneURL)
	if err != nil {
		return res, err
	}
	if err := ValidateToken(req.PushToken); err != nil {
		return res, err
	}
	to, toHTTP, toToken, err := req.Through.target(u, allowHTTP, req.PushToken)
	if err != nil {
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
	out, errOut, err := m.runPush(ctx, pushDir, to, toHTTP, toToken, req.Through, "push", "--no-verify", "--no-recurse-submodules", "--porcelain", leaseArg, "--", to.String(), ref+":"+ref)
	if err != nil {
		if ctx.Err() != nil {
			return res, err
		}
		reason := scrubPushText(formatPushError(out, errOut, toToken), req.PushToken)
		msg := strings.ToLower(errOut + " " + out)
		if strings.Contains(msg, "stale info") || strings.Contains(msg, "non-fast-forward") || strings.Contains(msg, "fetch first") {
			if reason != "" {
				return res, fmt.Errorf("%w: %s", ErrRemoteMoved, reason)
			}
			return res, fmt.Errorf("%w: %v", ErrRemoteMoved, err)
		}
		if reason == "" {
			reason = scrubPushText(scrubPushText(err.Error(), toToken), req.PushToken)
		}
		wf := m.changedWorkflowFiles(ctx, pushDir, repoPath, req.RepoName, req.DefaultBranch, req.BaseOID, remoteOID, localOID, remoteExists)
		return res, &PushRejectedError{Reason: reason, WorkflowFiles: wf}
	}
	res.Pushed = true
	res.RemoteOID = localOID
	return res, nil
}

const (
	maxPushErrorRunes    = 400
	maxPushWorkflowFiles = 20
)

// PushRejectedError describes a push refused by the remote, including any
// files under .github/workflows changed by the rejected commits.
type PushRejectedError struct {
	Reason        string
	WorkflowFiles []string
}

func (e *PushRejectedError) Error() string {
	if e.Reason != "" {
		return ErrPushRejected.Error() + ": " + e.Reason
	}
	return ErrPushRejected.Error()
}

func (e *PushRejectedError) Unwrap() error { return ErrPushRejected }

func scrubPushText(s, token string) string {
	s = redactSecret(s, token)
	if token != "" {
		if esc := url.QueryEscape(token); esc != token {
			s = redactSecret(s, esc)
		}
	}
	s = urlUserinfoRe.ReplaceAllString(s, "${1}[redacted]@")
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func formatPushError(out, errOut, token string) string {
	var parts []string
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "!") {
			if clean := scrubPushText(line, token); clean != "" {
				parts = append(parts, clean)
			}
		}
	}
	for _, raw := range strings.Split(errOut, "\n") {
		line := strings.TrimSpace(raw)
		if rest, ok := strings.CutPrefix(line, "remote:"); ok && strings.TrimSpace(rest) != "" {
			if clean := scrubPushText(line, token); clean != "" {
				parts = append(parts, clean)
			}
		}
	}
	if len(parts) == 0 {
		fallback := errOut
		if strings.TrimSpace(fallback) == "" {
			fallback = out
		}
		for _, raw := range strings.Split(fallback, "\n") {
			if clean := scrubPushText(raw, token); clean != "" {
				parts = append(parts, clean)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	joined := strings.Join(parts, "; ")
	runes := []rune(joined)
	if len(runes) > maxPushErrorRunes {
		return string(runes[:maxPushErrorRunes-3]) + "..."
	}
	return joined
}

func (m *Manager) changedWorkflowFiles(ctx context.Context, pushDir, repoPath, repoName, defaultBranch, baseOID, remoteOID, localOID string, remoteExists bool) []string {
	var (
		remoteDiff string
		remoteErr  error
	)
	if remoteExists && remoteOID != "" {
		remoteDiff, _, remoteErr = m.gitRun(ctx, gitOpts{gitDir: pushDir, emptyHome: m.emptyHome},
			"diff", "--no-renames", "--name-only", "-z", remoteOID, localOID)
	}
	unlock := m.lockRepo(repoName)
	defer unlock()
	cmpBase := ""
	if defaultBranch != "" {
		if mbOut, _, mbErr := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome},
			"merge-base", "refs/remotes/origin/"+defaultBranch, localOID); mbErr == nil {
			if mb := strings.TrimSpace(mbOut); isHexOID(mb) {
				cmpBase = mb
			}
		}
	}
	if cmpBase == "" && baseOID != "" {
		if _, ok, bErr := m.revParseCommit(ctx, repoPath, baseOID); bErr == nil && ok {
			if anc, aErr := m.isAncestor(ctx, repoPath, baseOID, localOID); aErr == nil && anc {
				cmpBase = baseOID
			}
		}
	}
	var (
		branchDiff string
		branchErr  error
		hasBranch  bool
	)
	if cmpBase != "" {
		branchDiff, _, branchErr = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome},
			"diff", "--no-renames", "--name-only", "-z", cmpBase, localOID)
		hasBranch = branchErr == nil
	} else if !remoteExists || remoteOID == "" {
		branchDiff, _, branchErr = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome},
			"diff-tree", "--root", "--no-commit-id", "--name-only", "-r", "-z", localOID)
		hasBranch = branchErr == nil
	}

	if remoteExists && remoteOID != "" {
		if remoteErr != nil || remoteDiff == "" {
			return nil
		}
		var allowed map[string]bool
		if hasBranch {
			allowed = make(map[string]bool)
			for _, p := range strings.Split(branchDiff, "\x00") {
				if p != "" {
					allowed[p] = true
				}
			}
		}
		return filterWorkflowFiles(remoteDiff, allowed)
	}
	if !hasBranch || branchDiff == "" {
		return nil
	}
	return filterWorkflowFiles(branchDiff, nil)
}

func filterWorkflowFiles(raw string, allowed map[string]bool) []string {
	var files []string
	for _, p := range strings.Split(raw, "\x00") {
		if p != "" && strings.HasPrefix(strings.ToLower(p), ".github/workflows/") {
			if allowed == nil || allowed[p] {
				files = append(files, p)
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	slices.Sort(files)
	files = slices.Compact(files)
	if len(files) > maxPushWorkflowFiles {
		files = files[:maxPushWorkflowFiles]
	}
	return files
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

// UnpushedCommitsReason says that a working copy has commits that reached neither its own branch at
// GitHub nor, by content, the default branch.
const UnpushedCommitsReason = "unpushed commits"

// InvalidBranchReason says that a working copy has a branch that cannot belong to its issue.
const InvalidBranchReason = "invalid branch metadata"

// CheckUnpushed reports whether work/<issueKey> has uncommitted files against
// refs/heads/<branch>, tampered metadata, or commits not known to be pushed.
func (m *Manager) CheckUnpushed(ctx context.Context, repoName, issueKey, branch, defaultBranch, baseOID, remoteOID string) (bool, string, error) {
	return m.CheckUnpushedAt(ctx, repoName, issueKey, issueKey, branch, defaultBranch, baseOID, remoteOID, nil)
}

// CheckUnpushedAt inspects work/<worktreeKey> accepting former project keys.
func (m *Manager) CheckUnpushedAt(ctx context.Context, repoName, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) (bool, string, error) {
	return m.CheckUnpushedFor(ctx, repoName, "", issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID, formerKeys)
}

func (m *Manager) worktreeCleanLocked(ctx context.Context, repoPath, wtKey, wtPath, headOID string) (bool, error) {
	wtRoot, err := m.openWorktreeRoot(wtKey)
	if err != nil {
		return false, err
	}
	_ = wtRoot.Close()
	headTree, err := m.revParseTree(ctx, repoPath, headOID)
	if err != nil {
		return false, err
	}
	idxFile, err := m.newTempIndex()
	if err != nil {
		return false, err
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
		return false, err
	}
	if _, _, err := m.gitRun(ctx, baseOpts, "add", "--all", "--", "."); err != nil {
		return false, err
	}
	treeOut, _, err := m.gitRun(ctx, baseOpts, "write-tree")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(treeOut) == headTree, nil
}

// CheckUnpushedFor inspects work/<worktreeKey> accepting neutral or key-based issue branches.
func (m *Manager) CheckUnpushedFor(ctx context.Context, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) (bool, string, error) {
	if err := ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch, formerKeys); err != nil {
		return true, InvalidBranchReason, err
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
	return m.checkUnpushedLocked(ctx, repoPath, repoName, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID, formerKeys)
}

func (m *Manager) checkUnpushedLocked(ctx context.Context, repoPath, repoName, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) (bool, string, error) {
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return true, "repository path tampered", err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return true, "repository metadata tampered", err
	}
	wtRoot, err := m.openWorktreeRoot(worktreeKey)
	if err != nil {
		return true, "worktree metadata tampered", err
	}
	_ = wtRoot.Close()
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return true, "invalid worktree metadata", err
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
		if err == nil && anc || m.workIsOnDefault(ctx, repoPath, headOID, defaultBranch, remoteOID, baseOID) {
			return false, "", nil
		}
		return true, UnpushedCommitsReason, nil
	}
	if baseOID == "" {
		return true, "unknown remote and base commit", nil
	}
	if headOID != baseOID && !m.workIsOnDefault(ctx, repoPath, headOID, defaultBranch, baseOID) {
		return true, UnpushedCommitsReason, nil
	}
	return false, "", nil
}

// workIsOnDefault reports whether the default branch, as last fetched, already holds everything that
// headOID has on top of the first of known that it descends from: merging it would change no file.
// Someone else may have finished the work under other commits, for example with a squash merge. A
// conflict or any doubt counts as no, because the caller may delete the work on a yes.
func (m *Manager) workIsOnDefault(ctx context.Context, repoPath, headOID, defaultBranch string, known ...string) bool {
	defOID, ok, err := m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+defaultBranch)
	if err != nil || !ok {
		return false
	}
	if anc, err := m.isAncestor(ctx, repoPath, headOID, defOID); err == nil && anc {
		return true
	}
	args := []string{"merge-tree", "--write-tree"}
	for _, oid := range known {
		if !isHexOID(oid) {
			continue
		}
		if anc, err := m.isAncestor(ctx, repoPath, oid, headOID); err == nil && anc {
			args = append(args, "--merge-base="+oid)
			break
		}
	}
	defTree, err := m.revParseTree(ctx, repoPath, defOID)
	if err != nil {
		return false
	}
	out, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, append(args, "--", defOID, headOID)...)
	return err == nil && strings.TrimSpace(out) == defTree
}

// RemoveReadOnlyWorktree removes a disposable review working copy without
// touching the author's branch ref in repos/<name>.git.
func (m *Manager) RemoveReadOnlyWorktree(ctx context.Context, worktreeKey string) (bool, int64, string, error) {
	wtPath, err := m.WorktreePath(worktreeKey)
	if err != nil {
		return false, 0, "invalid worktree", err
	}
	unlockWT := m.lockWorktree(worktreeKey)
	defer unlockWT()
	meta, hasMeta, metaErr := m.loadWorktreeMeta(worktreeKey)
	freed, err := m.removeWorktreeInRoot(worktreeKey, wtPath)
	if err != nil {
		return false, 0, "worktree remove failed", err
	}
	m.removeWorktreeMeta(worktreeKey)
	if hasMeta && metaErr == nil && meta.RepoName != "" && ValidateIssueKey(worktreeKey) == nil {
		if repoPath, rErr := m.repoPath(meta.RepoName); rErr == nil {
			unlock := m.lockRepo(meta.RepoName)
			if existsRepo, _ := pathExistsNoFollow(repoPath); existsRepo {
				if m.checkNoSymlinkChain(m.ReposDir, repoPath) == nil {
					_, _, _ = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", "-d", "refs/kura-review/"+worktreeKey)
				}
			}
			unlock()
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
	return m.RemoveWorktreeAtFor(ctx, repoName, "", issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID, formerKeys)
}

// RemoveWorktreeAtFor removes a clean finished working copy accepting neutral or key-based issue branches.
func (m *Manager) RemoveWorktreeAtFor(ctx context.Context, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) (bool, int64, string, error) {
	return m.removeWorktree(ctx, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID, formerKeys, false)
}

// RemoveWorktreeKeepRef removes a clean finished working copy while keeping refs/heads/<branch>.
func (m *Manager) RemoveWorktreeKeepRef(ctx context.Context, repoName, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) (bool, int64, string, error) {
	return m.RemoveWorktreeKeepRefFor(ctx, repoName, "", issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID, formerKeys)
}

// RemoveWorktreeKeepRefFor removes a clean finished working copy while keeping refs/heads/<branch>, accepting neutral branches.
func (m *Manager) RemoveWorktreeKeepRefFor(ctx context.Context, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) (bool, int64, string, error) {
	return m.removeWorktree(ctx, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID, formerKeys, true)
}

func (m *Manager) removeWorktree(ctx context.Context, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string, keepRef bool) (bool, int64, string, error) {
	if worktreeKey == "" {
		worktreeKey = issueKey
	}
	unpushed, reason, err := m.CheckUnpushedFor(ctx, repoName, issueID, issueKey, worktreeKey, branch, defaultBranch, baseOID, remoteOID, formerKeys)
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
	unlockWT := m.lockWorktree(worktreeKey)
	defer unlockWT()
	freed, err := m.removeWorktreeInRoot(worktreeKey, wtPath)
	if err != nil {
		return false, 0, "worktree remove failed", err
	}
	m.removeWorktreeMeta(worktreeKey)
	unlock := m.lockRepo(repoName)
	defer unlock()
	m.removeSnapshotIndex(repoName, worktreeKey)
	if !keepRef {
		if existsRepo, _ := pathExistsNoFollow(repoPath); existsRepo {
			_, _, _ = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", "-d", "refs/heads/"+branch)
		}
	}
	return true, freed, "", nil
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
	// Return a unique non-existent path inside the process temp dir; git read-tree creates it.
	tmpDir, err := m.tempDir()
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(tmpDir, "idx-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return name, nil
}

func (m *Manager) newBareTemp(prefix, objFmt string) (string, error) {
	tmpDir, err := m.tempDir()
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(tmpDir, prefix+"*")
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
	b.WriteString("\tfilemode = true\n\tbare = true\n\tlogallrefupdates = false\n\tautocrlf = false\n\tlongpaths = true\n\thooksPath = ")
	b.WriteString(nullDevice)
	b.WriteString("\n\tfsmonitor = false\n")
	if objFmt == "sha256" {
		b.WriteString("[extensions]\n\tobjectformat = sha256\n")
	}
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return err
	}
	defer root.Close()
	return writeFileAtomicInRoot(root, "config", []byte(b.String()), 0o600)
}

func (m *Manager) sanitizeBareRepo(repoPath string) error {
	info, err := os.Lstat(repoPath)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: repo dir is not a real directory", ErrTamperedWorktree)
	}
	for _, sub := range []string{"config", "info", "info/attributes", "info/exclude", "objects", "objects/info", "refs", "hooks", "refs/replace", "config.worktree"} {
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

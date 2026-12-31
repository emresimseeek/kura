package repo

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FollowRequest describes a program-free merge of TargetBranch into Branch
// inside the runner's bare repository, pushing only if ExpectedHead still matches
// the remote and git merge-tree succeeds cleanly.
type FollowRequest struct {
	RepoName      string
	CloneURL      string
	DefaultBranch string
	TargetBranch  string
	Branch        string
	IssueID       string
	IssueKey      string
	FormerKeys    []string
	Public        bool
	ExpectedHead  string
	// SquashBases lists pull requests that Kura merged as one squash commit.
	// When a standard merge conflicts, the runner checks the narrow rule and may
	// retry merge-tree with the matching pull request head as --merge-base.
	SquashBases []SquashBase
	AuthorName  string
	AuthorEmail string
	ReadToken   string
	// GetPushAccess is asked when there is something to push.
	GetPushAccess func(ctx context.Context) (PushAccess, error)
}

// FollowResult reports the outcome of a FollowMerge operation.
type FollowResult struct {
	Status        string
	HeadOID       string
	TargetOID     string
	ConflictFiles []string
	Detail        string
	MergeBaseOID  string
	MergeBasePR   int64
}

// FollowMerge fetches TargetBranch and Branch into the bare repository, verifies
// remote head matches ExpectedHead, creates a two-parent merge commit when git
// can merge cleanly, and pushes only refs/heads/<Branch> with --force-with-lease.
// It never rebases, never force-pushes over foreign commits, and never touches
// an active agent worktree.
func (m *Manager) FollowMerge(ctx context.Context, req FollowRequest) (FollowResult, error) {
	var res FollowResult
	if err := ValidateJobBranchFor(req.Branch, req.IssueID, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	targetBranch := req.TargetBranch
	if targetBranch == "" {
		targetBranch = req.DefaultBranch
	}
	if err := ValidateBranchName(targetBranch); err != nil {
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

	unlock := m.lockRepo(req.RepoName)
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		unlock()
		return res, err
	}
	targetOID, remoteOID, err := m.syncBare(ctx, repoPath, u, allowHTTP, req.ReadToken, targetBranch, req.Branch)
	if err != nil {
		unlock()
		return res, err
	}
	res.TargetOID = targetOID
	if remoteOID == "" {
		unlock()
		res.Status = "missing"
		res.Detail = "remote branch was not found"
		return res, nil
	}
	if req.ExpectedHead != "" && remoteOID != req.ExpectedHead {
		unlock()
		res.Status = "remote_moved"
		res.HeadOID = remoteOID
		res.Detail = "remote branch moved since last check"
		return res, nil
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		unlock()
		return res, err
	}
	targetInHead, err := m.isAncestor(ctx, repoPath, targetOID, remoteOID)
	if err != nil {
		unlock()
		return res, err
	}
	if targetInHead {
		unlock()
		res.Status = "up_to_date"
		res.HeadOID = remoteOID
		return res, nil
	}

	raw, errStr, code, usedBase, err := m.mergeTreeWithFallback(ctx, repoPath, remoteOID, targetOID, req.SquashBases)
	if code == 1 {
		_, files, _ := parseMergeTreeOutput(raw)
		unlock()
		res.Status = "conflict"
		res.HeadOID = remoteOID
		res.ConflictFiles = files
		res.MergeBaseOID = usedBase.HeadSHA
		res.MergeBasePR = usedBase.PRNumber
		return res, nil
	}
	if code != 0 || err != nil {
		unlock()
		return res, fmt.Errorf("git merge-tree: %w: %s", err, strings.TrimSpace(errStr))
	}
	treeOID, _, _ := parseMergeTreeOutput(raw)
	if !isHexOID(treeOID) {
		unlock()
		return res, fmt.Errorf("unexpected merge-tree result")
	}

	msg := strings.TrimSpace(stripTrailers(MergeCommitMessage(targetBranch, false, req.IssueKey, req.FormerKeys, req.Public)))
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
	}, "commit-tree", treeOID, "-p", remoteOID, "-p", targetOID, "-F", "-")
	if err != nil {
		unlock()
		return res, err
	}
	mergeOID := strings.TrimSpace(mergeOut)
	if !isHexOID(mergeOID) {
		unlock()
		return res, fmt.Errorf("unexpected merge commit id")
	}

	objFmt := detectObjectFormat(filepath.Join(repoPath, "config"))
	pushDir, err := m.newBareTemp("follow-", objFmt)
	if err != nil {
		unlock()
		return res, err
	}
	defer os.RemoveAll(pushDir)

	if _, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    pushDir,
		allowFile: true,
		emptyHome: m.emptyHome,
	}, "fetch", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--refmap=",
		"--upload-pack=git-upload-pack",
		"--", repoPath, mergeOID+":refs/heads/"+req.Branch); err != nil {
		unlock()
		return res, err
	}
	unlock()

	if req.GetPushAccess == nil {
		return res, fmt.Errorf("push access callback is required")
	}
	access, err := req.GetPushAccess(ctx)
	if err != nil {
		return res, err
	}
	to, toHTTP, toToken, err := access.target(u, allowHTTP, access.Token)
	if err != nil {
		return res, err
	}
	if err := ValidateToken(toToken); err != nil {
		return res, err
	}

	ref := "refs/heads/" + req.Branch
	leaseArg := "--force-with-lease=" + ref + ":" + remoteOID
	out, errOut, err := m.gitRun(ctx, gitOpts{
		gitDir:     pushDir,
		allowHTTPS: true,
		allowHTTP:  toHTTP,
		credURL:    to,
		token:      toToken,
		timeout:    networkGitTimeout,
		emptyHome:  m.emptyHome,
	}, "push", "--no-verify", "--no-recurse-submodules", "--porcelain", leaseArg, "--", to.String(), ref+":"+ref)
	if err != nil {
		if ctx.Err() != nil {
			return res, err
		}
		lower := strings.ToLower(errOut + " " + out)
		if strings.Contains(lower, "stale info") || strings.Contains(lower, "non-fast-forward") || strings.Contains(lower, "fetch first") {
			res.Status = "remote_moved"
			res.HeadOID = remoteOID
			res.Detail = "remote branch moved before push"
			return res, nil
		}
		return res, fmt.Errorf("%w: %v", ErrPushRejected, err)
	}

	// refs/heads/<Branch> stays where it is. A work directory of this issue may still hold the
	// files of the old commit, and the next job would commit them on top of the merge and so
	// take back everything that came with it. Prepare and Integrate move both together.
	unlock = m.lockRepo(req.RepoName)
	_, _, _ = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", "refs/remotes/origin/"+req.Branch, mergeOID)
	unlock()

	res.Status = "merged"
	res.HeadOID = mergeOID
	res.MergeBaseOID = usedBase.HeadSHA
	res.MergeBasePR = usedBase.PRNumber
	if usedBase.HeadSHA != "" {
		res.Detail = "merged" + FormatMergeBaseNote(usedBase.HeadSHA, usedBase.PRNumber)
	}
	return res, nil
}

// FetchTargetAndBranch fetches targetBranch and branch into the runner's bare repository
// and returns both remote commit IDs (targetOID, branchOID).
func (m *Manager) FetchTargetAndBranch(ctx context.Context, repoName, cloneURL, defaultBranch, targetBranch, branch, issueKey string, formerKeys []string, token string) (string, string, error) {
	return m.FetchTargetAndBranchFor(ctx, repoName, cloneURL, defaultBranch, targetBranch, branch, "", issueKey, formerKeys, token)
}

// FetchTargetAndBranchFor fetches targetBranch and branch accepting neutral or key-based issue branches.
func (m *Manager) FetchTargetAndBranchFor(ctx context.Context, repoName, cloneURL, defaultBranch, targetBranch, branch, issueID, issueKey string, formerKeys []string, token string) (string, string, error) {
	if err := ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch, formerKeys); err != nil {
		return "", "", err
	}
	if targetBranch == "" {
		targetBranch = defaultBranch
	}
	if err := ValidateBranchName(targetBranch); err != nil {
		return "", "", err
	}
	u, allowHTTP, err := ValidateCloneURL(cloneURL)
	if err != nil {
		return "", "", err
	}
	if err := ValidateToken(token); err != nil {
		return "", "", err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return "", "", err
	}
	unlock := m.lockRepo(repoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return "", "", err
	}
	return m.syncBare(ctx, repoPath, u, allowHTTP, token, targetBranch, branch)
}

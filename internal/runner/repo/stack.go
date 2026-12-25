package repo

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RetargetRequest moves a stacked branch onto DefaultBranch after the lower pull
// request was merged (via merge commit, squash merge, or rebase merge), using
// OldBaseSHA as --merge-base so only the upper branch's own changes remain.
type RetargetRequest struct {
	RepoName      string
	CloneURL      string
	DefaultBranch string
	Branch        string
	IssueKey      string
	FormerKeys    []string
	ExpectedHead  string
	OldBaseSHA    string
	AuthorName    string
	AuthorEmail   string
	ReadToken     string
	GetPushToken  func(ctx context.Context) (string, error)
}

// RetargetOntoDefault integrates DefaultBranch into Branch without rebasing or
// force-pushing. When OldBaseSHA exists in the repository, git merge-tree uses
// it as --merge-base so squash and rebase merges of the lower pull request do
// not duplicate changes or cause spurious conflicts.
func (m *Manager) RetargetOntoDefault(ctx context.Context, req RetargetRequest) (FollowResult, error) {
	var res FollowResult
	if err := ValidateJobBranchAny(req.Branch, req.IssueKey, req.DefaultBranch, req.FormerKeys); err != nil {
		return res, err
	}
	if err := ValidateBranchName(req.DefaultBranch); err != nil {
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
	defaultOID, remoteOID, err := m.syncBare(ctx, repoPath, u, allowHTTP, req.ReadToken, req.DefaultBranch, req.Branch)
	if err != nil {
		unlock()
		return res, err
	}
	res.TargetOID = defaultOID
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
	defInHead, err := m.isAncestor(ctx, repoPath, defaultOID, remoteOID)
	if err != nil {
		unlock()
		return res, err
	}
	if defInHead {
		unlock()
		res.Status = "up_to_date"
		res.HeadOID = remoteOID
		return res, nil
	}

	mergeArgs := []string{"merge-tree", "--write-tree", "--name-only", "-z"}
	if isHexOID(req.OldBaseSHA) {
		if _, ok, bErr := m.revParseCommit(ctx, repoPath, req.OldBaseSHA); bErr == nil && ok {
			mergeArgs = append(mergeArgs, "--merge-base="+req.OldBaseSHA)
		}
	}
	mergeArgs = append(mergeArgs, "--", remoteOID, defaultOID)
	raw, errStr, code, err := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, mergeArgs...)
	if code == 1 {
		_, files, _ := parseMergeTreeOutput(raw)
		unlock()
		res.Status = "conflict"
		res.HeadOID = remoteOID
		res.ConflictFiles = files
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

	msg := strings.TrimSpace(stripTrailers(req.IssueKey + " retarget " + req.DefaultBranch))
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
	}, "commit-tree", treeOID, "-p", remoteOID, "-p", defaultOID, "-F", "-")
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
	pushDir, err := m.newBareTemp("retarget-", objFmt)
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

	if req.GetPushToken == nil {
		return res, fmt.Errorf("push token callback is required")
	}
	pushToken, err := req.GetPushToken(ctx)
	if err != nil {
		return res, err
	}
	if err := ValidateToken(pushToken); err != nil {
		return res, err
	}

	ref := "refs/heads/" + req.Branch
	leaseArg := "--force-with-lease=" + ref + ":" + remoteOID
	out, errOut, err := m.gitRun(ctx, gitOpts{
		gitDir:     pushDir,
		allowHTTPS: true,
		allowHTTP:  allowHTTP,
		credURL:    u,
		token:      pushToken,
		timeout:    networkGitTimeout,
		emptyHome:  m.emptyHome,
	}, "push", "--no-verify", "--no-recurse-submodules", "--porcelain", leaseArg, "--", u.String(), ref+":"+ref)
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

	unlock = m.lockRepo(req.RepoName)
	localRef := "refs/heads/" + req.Branch
	if localOID, hasLocal, lErr := m.revParseCommit(ctx, repoPath, localRef); lErr == nil {
		if !hasLocal {
			_, _, _ = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localRef, mergeOID)
		} else if localOID == remoteOID {
			_, _, _ = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", localRef, mergeOID, remoteOID)
		}
	}
	_, _, _ = m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "update-ref", "refs/remotes/origin/"+req.Branch, mergeOID)
	unlock()

	res.Status = "merged"
	res.HeadOID = mergeOID
	return res, nil
}

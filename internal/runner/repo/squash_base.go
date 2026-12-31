package repo

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// SquashBase identifies a pull request that Kura merged as one squash commit.
// HeadSHA is the exact pull request head that was squashed; SquashSHA is the
// single squash commit created on the base branch.
type SquashBase struct {
	PRNumber  int64  `json:"pr_number,omitempty"`
	HeadSHA   string `json:"head_sha"`
	SquashSHA string `json:"squash_sha"`
}

// FormatMergeBaseNote formats the short suffix recorded on a job step or git
// action when a squash merge base was used.
func FormatMergeBaseNote(oid string, pr int64) string {
	short := strings.TrimSpace(oid)
	if len(short) > 7 {
		short = short[:7]
	}
	if short == "" {
		return ""
	}
	if pr > 0 {
		return fmt.Sprintf(" (merge base %s from #%d)", short, pr)
	}
	return fmt.Sprintf(" (merge base %s)", short)
}

func (m *Manager) gitSupportsMergeBase(ctx context.Context) (bool, error) {
	out, _, err := m.gitRun(ctx, gitOpts{emptyHome: m.emptyHome}, "--version")
	if err != nil {
		return false, err
	}
	return checkGitVersionMin(out, 2, 40) == nil, nil
}

func (m *Manager) singleNaturalMergeBase(ctx context.Context, repoPath, a, b string) (string, bool, error) {
	out, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "merge-base", "--all", a, b)
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	var bases []string
	for _, line := range strings.Split(out, "\n") {
		oid := strings.ToLower(strings.TrimSpace(line))
		if oid != "" {
			bases = append(bases, oid)
		}
	}
	if len(bases) != 1 || !isHexOID(bases[0]) {
		return "", false, nil
	}
	return bases[0], true, nil
}

func (m *Manager) commitParentCount(ctx context.Context, repoPath, oid string) (int, error) {
	out, _, err := m.gitRun(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "rev-list", "--parents", "-n", "1", oid)
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 || fields[0] != oid {
		return 0, fmt.Errorf("unexpected rev-list output for %s", oid)
	}
	return len(fields) - 1, nil
}

// selectSquashMergeBase picks a pull request final head H to pass as
// --merge-base when merging targetOID into branchOID. It applies the narrow
// rule strictly:
//  1. Kura recorded that the pull request was merged as one squash commit S
//     from exact head H (and S has exactly one parent in git).
//  2. H is an ancestor of branchOID.
//  3. S is in targetOID and not yet in branchOID.
//  4. When several fit, choose the one whose head contains all the others;
//     when none does, return false.
//  5. branchOID and targetOID have exactly one natural merge base N, N is an
//     ancestor of (or equal to) H, and git supports --merge-base (2.40+).
//
// In doubt it returns false so the caller merges as usual.
func (m *Manager) selectSquashMergeBase(ctx context.Context, repoPath, branchOID, targetOID string, candidates []SquashBase) (SquashBase, bool, error) {
	if len(candidates) == 0 || !isHexOID(branchOID) || !isHexOID(targetOID) {
		return SquashBase{}, false, nil
	}
	supports, err := m.gitSupportsMergeBase(ctx)
	if err != nil || !supports {
		return SquashBase{}, false, err
	}
	naturalBaseOID, ok, err := m.singleNaturalMergeBase(ctx, repoPath, branchOID, targetOID)
	if err != nil || !ok {
		return SquashBase{}, false, err
	}

	var matching []SquashBase
	byHead := map[string]int{}
	for _, c := range candidates {
		head := strings.ToLower(strings.TrimSpace(c.HeadSHA))
		squash := strings.ToLower(strings.TrimSpace(c.SquashSHA))
		if !isHexOID(head) || !isHexOID(squash) {
			continue
		}
		headOID, ok, err := m.revParseCommit(ctx, repoPath, head)
		if err != nil || !ok {
			continue
		}
		squashOID, ok, err := m.revParseCommit(ctx, repoPath, squash)
		if err != nil || !ok {
			continue
		}
		parents, err := m.commitParentCount(ctx, repoPath, squashOID)
		if err != nil || parents != 1 {
			continue
		}
		coversNatural, err := m.isAncestor(ctx, repoPath, naturalBaseOID, headOID)
		if err != nil || !coversNatural {
			continue
		}
		held, err := m.isAncestor(ctx, repoPath, headOID, branchOID)
		if err != nil || !held {
			continue
		}
		inTarget, err := m.isAncestor(ctx, repoPath, squashOID, targetOID)
		if err != nil || !inTarget {
			continue
		}
		inBranch, err := m.isAncestor(ctx, repoPath, squashOID, branchOID)
		if err != nil || inBranch {
			continue
		}
		cand := SquashBase{PRNumber: c.PRNumber, HeadSHA: headOID, SquashSHA: squashOID}
		if idx, seen := byHead[headOID]; seen {
			if cand.PRNumber > matching[idx].PRNumber {
				matching[idx] = cand
			}
			continue
		}
		byHead[headOID] = len(matching)
		matching = append(matching, cand)
	}

	if len(matching) == 0 {
		return SquashBase{}, false, nil
	}
	if len(matching) == 1 {
		return matching[0], true, nil
	}
	for i, cand := range matching {
		containsAll := true
		for j, other := range matching {
			if i == j {
				continue
			}
			anc, err := m.isAncestor(ctx, repoPath, other.HeadSHA, cand.HeadSHA)
			if err != nil || !anc {
				containsAll = false
				break
			}
		}
		if containsAll {
			return cand, true, nil
		}
	}
	return SquashBase{}, false, nil
}

// mergeTreeWithFallback runs the standard three-way git merge-tree first. Only
// when that ends in a conflict (exit code 1) and selectSquashMergeBase accepts
// a candidate does it retry with --merge-base=<H>, falling back to the original
// conflict result on any error (including git builds without --merge-base).
func (m *Manager) mergeTreeWithFallback(ctx context.Context, repoPath, localOID, targetOID string, candidates []SquashBase) ([]byte, string, int, SquashBase, error) {
	raw, errStr, code, err := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "merge-tree", "--write-tree", "--name-only", "-z", "--", localOID, targetOID)
	if code != 1 || len(candidates) == 0 {
		return raw, errStr, code, SquashBase{}, err
	}
	cand, ok, selErr := m.selectSquashMergeBase(ctx, repoPath, localOID, targetOID, candidates)
	if selErr != nil || !ok {
		return raw, errStr, code, SquashBase{}, err
	}
	altRaw, altErrStr, altCode, altErr := m.gitRunBytes(ctx, gitOpts{
		gitDir:    repoPath,
		emptyHome: m.emptyHome,
	}, "merge-tree", "--write-tree", "--name-only", "-z", "--merge-base="+cand.HeadSHA, "--", localOID, targetOID)
	if (altCode == 0 && altErr == nil) || altCode == 1 {
		return altRaw, altErrStr, altCode, cand, altErr
	}
	return raw, errStr, code, SquashBase{}, err
}

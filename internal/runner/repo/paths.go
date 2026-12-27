package repo

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// DiffStats summarizes line and file counts between the merge base and job branch head.
type DiffStats struct {
	FilesChanged int64
	LinesAdded   int64
	LinesRemoved int64
}

const (
	MaxReportedPaths = 500
	MaxUnpushedFiles = 10
)

var ignoredLockFiles = map[string]bool{
	"go.sum":            true,
	"package-lock.json": true,
	"pnpm-lock.yaml":    true,
	"yarn.lock":         true,
	"bun.lock":          true,
	"bun.lockb":         true,
	"cargo.lock":        true,
	"gemfile.lock":      true,
	"poetry.lock":       true,
	"uv.lock":           true,
	"composer.lock":     true,
	"pipfile.lock":      true,
	"flake.lock":        true,
	"pubspec.lock":      true,
	"mix.lock":          true,
	"package.resolved":  true,
}

var ignoredGeneratedSuffixes = []string{
	".pb.go",
	".pb.gw.go",
	"_gen.go",
	".gen.go",
	".generated.go",
	".generated.ts",
	".generated.js",
	".g.dart",
	".freezed.dart",
	".min.js",
	".min.css",
	".map",
}

func (m *Manager) branchMergeBase(ctx context.Context, repoName, issueID, issueKey, branch, defaultBranch, baseOID string, formerKeys []string) (repoPath, mergeBase, headOID string, ok bool, err error) {
	if err := ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch, formerKeys); err != nil {
		return "", "", "", false, err
	}
	repoPath, err = m.repoPath(repoName)
	if err != nil {
		return "", "", "", false, err
	}
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return "", "", "", false, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return "", "", "", false, err
	}
	headOID, found, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch)
	if err != nil || !found {
		return "", "", "", false, err
	}
	mergeBase = baseOID
	if defOID, defOK, err := m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+defaultBranch); err == nil && defOK {
		if out, _, mbErr := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "merge-base", defOID, headOID); mbErr == nil {
			if mb := strings.TrimSpace(out); isHexOID(mb) {
				mergeBase = mb
			}
		}
	}
	if !isHexOID(mergeBase) || mergeBase == headOID {
		return repoPath, mergeBase, headOID, false, nil
	}
	return repoPath, mergeBase, headOID, true, nil
}

// DiffStats returns the changed file count and added/removed lines since the job began (baseOID).
// When the default branch came into the branch meanwhile, its changes would count as the job's own;
// the whole branch relative to the merge base is counted then.
func (m *Manager) DiffStats(ctx context.Context, repoName, issueKey, branch, defaultBranch, baseOID string, formerKeys []string) (DiffStats, error) {
	return m.DiffStatsFor(ctx, repoName, "", issueKey, branch, defaultBranch, baseOID, formerKeys)
}

// DiffStatsFor returns the changed file count and added/removed lines accepting neutral or key-based issue branches.
func (m *Manager) DiffStatsFor(ctx context.Context, repoName, issueID, issueKey, branch, defaultBranch, baseOID string, formerKeys []string) (DiffStats, error) {
	unlock := m.lockRepo(repoName)
	defer unlock()
	repoPath, mergeBase, headOID, ok, err := m.branchMergeBase(ctx, repoName, issueID, issueKey, branch, defaultBranch, baseOID, formerKeys)
	if err != nil || !ok {
		return DiffStats{}, err
	}
	from := mergeBase
	if isHexOID(baseOID) && baseOID != mergeBase {
		if own, aErr := m.isAncestor(ctx, repoPath, mergeBase, baseOID); aErr == nil && own {
			if on, aErr := m.isAncestor(ctx, repoPath, baseOID, headOID); aErr == nil && on {
				from = baseOID
			}
		}
	}
	raw, _, _, err := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "diff", "--numstat", "-M", "-z", from, headOID)
	if err != nil {
		return DiffStats{}, err
	}
	return parseNumstatZ(raw), nil
}

func parseNumstatZ(raw []byte) DiffStats {
	var st DiffStats
	for len(raw) > 0 {
		nul := bytes.IndexByte(raw, 0)
		if nul < 0 {
			break
		}
		entry := raw[:nul]
		raw = raw[nul+1:]
		if len(entry) == 0 {
			continue
		}
		fields := bytes.SplitN(entry, []byte{'\t'}, 3)
		if len(fields) < 3 {
			continue
		}
		st.FilesChanged++
		if add, err := strconv.ParseInt(string(fields[0]), 10, 64); err == nil && add > 0 {
			st.LinesAdded += add
		}
		if rem, err := strconv.ParseInt(string(fields[1]), 10, 64); err == nil && rem > 0 {
			st.LinesRemoved += rem
		}
		// Rename/copy records use an empty path field followed by old\0new\0.
		if len(fields[2]) == 0 {
			for range 2 {
				next := bytes.IndexByte(raw, 0)
				if next < 0 {
					return st
				}
				raw = raw[next+1:]
			}
		}
	}
	return st
}

// ChangedPaths returns the sanitized, deduplicated, non-ignored file paths changed
// on branch relative to the merge base with defaultBranch (renames emit both old and new names).
func (m *Manager) ChangedPaths(ctx context.Context, repoName, issueKey, branch, defaultBranch, baseOID string, formerKeys []string) ([]string, error) {
	return m.ChangedPathsFor(ctx, repoName, "", issueKey, branch, defaultBranch, baseOID, formerKeys)
}

// ChangedPathsFor returns the changed file paths accepting neutral or key-based issue branches.
func (m *Manager) ChangedPathsFor(ctx context.Context, repoName, issueID, issueKey, branch, defaultBranch, baseOID string, formerKeys []string) ([]string, error) {
	unlock := m.lockRepo(repoName)
	defer unlock()

	repoPath, mergeBase, headOID, ok, err := m.branchMergeBase(ctx, repoName, issueID, issueKey, branch, defaultBranch, baseOID, formerKeys)
	if err != nil || !ok {
		return nil, err
	}

	raw, _, _, err := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "diff", "--name-status", "-M", "-z", mergeBase, headOID)
	if err != nil {
		return nil, err
	}
	attrs := m.loadGeneratedAttrRules(ctx, repoPath, headOID)
	seen := map[string]bool{}
	var out []string
	add := func(rawPath string) {
		clean := cleanChangedPath(rawPath)
		if clean == "" || seen[clean] || isIgnoredChangedPath(clean, attrs) {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}
	tokens := bytes.Split(raw, []byte{0})
	for i := 0; i < len(tokens); {
		status := string(tokens[i])
		if status == "" {
			break
		}
		i++
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			if i+1 >= len(tokens) {
				break
			}
			oldPath := string(tokens[i])
			newPath := string(tokens[i+1])
			i += 2
			add(oldPath)
			add(newPath)
			continue
		}
		if i >= len(tokens) {
			break
		}
		add(string(tokens[i]))
		i++
	}
	sort.Strings(out)
	if len(out) > MaxReportedPaths {
		out = out[:MaxReportedPaths]
	}
	return out, nil
}

// DiffAgainstDefaultFor returns up to MaxUnpushedFiles sorted paths (plus the count
// omitted) where unpushed work on refs/heads/<branch> changes file content compared to
// refs/remotes/origin/<defaultBranch>. It uses git merge-tree --write-tree (with
// --merge-base on Git 2.40+) so squash or rebase merges, removals of PR-added files or
// lines, and unrelated commits on the default branch are reported accurately. On Git
// 2.38/2.39, where --merge-base is unavailable, it falls back to diffing defaultBranch
// against head and keeping paths modified in unpushedBase..head.
func (m *Manager) DiffAgainstDefaultFor(ctx context.Context, repoName, issueID, issueKey, branch, defaultBranch, baseOID, remoteOID string, formerKeys []string) ([]string, int, error) {
	if err := ValidateJobBranchFor(branch, issueID, issueKey, defaultBranch, formerKeys); err != nil {
		return nil, 0, err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return nil, 0, err
	}
	unlock := m.lockRepo(repoName)
	defer unlock()
	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return nil, 0, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return nil, 0, err
	}
	headOID, headOK, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch)
	if err != nil || !headOK {
		return nil, 0, err
	}
	defOID, defOK, err := m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+defaultBranch)
	if err != nil || !defOK {
		return nil, 0, err
	}

	var unpushedBase string
	for _, cand := range []string{remoteOID, baseOID} {
		if !isHexOID(cand) {
			continue
		}
		if cand == headOID {
			return nil, 0, nil
		}
		if anc, aErr := m.isAncestor(ctx, repoPath, cand, headOID); aErr == nil && anc {
			unpushedBase = cand
			break
		}
	}
	var unpushedSet map[string]bool
	if unpushedBase != "" {
		raw, _, _, dErr := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome},
			"diff", "--name-only", "--no-renames", "-z", unpushedBase, headOID)
		if dErr != nil {
			return nil, 0, dErr
		}
		unpushedSet = map[string]bool{}
		for _, tok := range bytes.Split(raw, []byte{0}) {
			if len(tok) > 0 {
				unpushedSet[string(tok)] = true
			}
		}
		if len(unpushedSet) == 0 {
			return nil, 0, nil
		}
	}

	if anc, aErr := m.isAncestor(ctx, repoPath, headOID, defOID); aErr == nil && anc {
		return nil, 0, nil
	}

	mergeArgs := []string{"merge-tree", "--write-tree", "--name-only", "-z"}
	if unpushedBase != "" {
		mergeArgs = append(mergeArgs, "--merge-base="+unpushedBase)
	}
	mergeArgs = append(mergeArgs, "--", defOID, headOID)
	raw, errStr, code, err := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, mergeArgs...)
	if code != 0 && code != 1 {
		if unpushedBase != "" && isUnknownMergeBaseErr(errStr) {
			return m.diffUnpushedAgainstDefaultFallback(ctx, repoPath, defOID, headOID, unpushedSet)
		}
		return nil, 0, fmt.Errorf("git merge-tree: %w: %s", err, strings.TrimSpace(errStr))
	}
	mergedTreeOID, conflictFiles, _ := parseMergeTreeOutput(raw)
	if !isHexOID(mergedTreeOID) {
		return nil, 0, fmt.Errorf("unexpected merge-tree result")
	}
	defTreeOID, err := m.revParseTree(ctx, repoPath, defOID)
	if err != nil {
		return nil, 0, err
	}

	changed := map[string]bool{}
	for _, f := range conflictFiles {
		changed[f] = true
	}
	if mergedTreeOID != defTreeOID {
		diffRaw, _, _, dErr := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome},
			"diff-tree", "-r", "--name-only", "--no-renames", "-z", defTreeOID, mergedTreeOID)
		if dErr != nil {
			return nil, 0, dErr
		}
		for _, tok := range bytes.Split(diffRaw, []byte{0}) {
			if len(tok) > 0 {
				changed[string(tok)] = true
			}
		}
	}

	files, more := filterAndCapUnpushedFiles(changed, unpushedSet)
	return files, more, nil
}

func isUnknownMergeBaseErr(errStr string) bool {
	low := strings.ToLower(errStr)
	return strings.Contains(low, "merge-base") && (strings.Contains(low, "unknown option") || strings.Contains(low, "unrecognized"))
}

func (m *Manager) diffUnpushedAgainstDefaultFallback(ctx context.Context, repoPath, defOID, headOID string, unpushedSet map[string]bool) ([]string, int, error) {
	diffRaw, _, _, err := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome},
		"diff-tree", "-r", "--no-commit-id", "--name-only", "--no-renames", "-z", defOID, headOID)
	if err != nil {
		return nil, 0, err
	}
	changed := map[string]bool{}
	for _, tok := range bytes.Split(diffRaw, []byte{0}) {
		if len(tok) > 0 {
			changed[string(tok)] = true
		}
	}
	files, more := filterAndCapUnpushedFiles(changed, unpushedSet)
	return files, more, nil
}

func filterAndCapUnpushedFiles(changed, unpushedSet map[string]bool) ([]string, int) {
	seen := map[string]bool{}
	var out []string
	for f := range changed {
		if unpushedSet != nil && !unpushedSet[f] {
			continue
		}
		clean := cleanChangedPath(f)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil, 0
	}
	sort.Strings(out)
	if len(out) > MaxUnpushedFiles {
		return out[:MaxUnpushedFiles], len(out) - MaxUnpushedFiles
	}
	return out, 0
}

type attrRule struct {
	dir     string
	pattern string
	gen     bool
}

func (m *Manager) loadGeneratedAttrRules(ctx context.Context, repoPath, commitOID string) []attrRule {
	raw, _, _, err := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "ls-tree", "-r", "--name-only", "-z", commitOID)
	if err != nil {
		return nil
	}
	var rules []attrRule
	for _, tok := range bytes.Split(raw, []byte{0}) {
		rel := string(tok)
		if rel == "" || (rel != ".gitattributes" && !strings.HasSuffix(rel, "/.gitattributes")) {
			continue
		}
		content, _, err := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "show", commitOID+":"+rel)
		if err != nil {
			continue
		}
		dir := path.Dir(rel)
		if dir == "." {
			dir = ""
		}
		for _, line := range strings.Split(content, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			pat := fields[0]
			for _, attr := range fields[1:] {
				switch attr {
				case "linguist-generated", "linguist-generated=true":
					rules = append(rules, attrRule{dir: dir, pattern: pat, gen: true})
				case "-linguist-generated", "linguist-generated=false", "!linguist-generated":
					rules = append(rules, attrRule{dir: dir, pattern: pat, gen: false})
				}
			}
		}
	}
	return rules
}

func matchAttrRule(rel string, r attrRule) bool {
	target := rel
	if r.dir != "" {
		var ok bool
		target, ok = strings.CutPrefix(rel, r.dir+"/")
		if !ok {
			return false
		}
	}
	pat := strings.TrimPrefix(r.pattern, "/")
	if strings.Contains(pat, "/") {
		ok, _ := path.Match(pat, target)
		return ok
	}
	if ok, _ := path.Match(pat, path.Base(target)); ok {
		return true
	}
	ok, _ := path.Match(pat, target)
	return ok
}

func cleanChangedPath(p string) string {
	p = strings.ToValidUTF8(p, "")
	var b strings.Builder
	b.Grow(len(p))
	for _, r := range p {
		if unicode.IsControl(r) || r == 0x200b || r == 0x200c || r == 0x200d || r == 0x200e || r == 0x200f ||
			(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0xfeff {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return ""
	}
	if len(out) > 300 {
		out = strings.ToValidUTF8(out[:300], "")
	}
	return out
}

func isIgnoredChangedPath(rel string, rules []attrRule) bool {
	base := strings.ToLower(path.Base(rel))
	if ignoredLockFiles[base] {
		return true
	}
	low := strings.ToLower(rel)
	if slices.ContainsFunc(ignoredGeneratedSuffixes, func(sfx string) bool {
		return strings.HasSuffix(low, sfx)
	}) {
		return true
	}
	gen := false
	for _, r := range rules {
		if matchAttrRule(rel, r) {
			gen = r.gen
		}
	}
	return gen
}

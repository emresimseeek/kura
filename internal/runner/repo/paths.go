package repo

import (
	"bytes"
	"context"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode"
)

const MaxReportedPaths = 500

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

// ChangedPaths returns the sanitized, deduplicated, non-ignored file paths changed
// on branch relative to the merge base with defaultBranch (renames emit both old and new names).
func (m *Manager) ChangedPaths(ctx context.Context, repoName, issueKey, branch, defaultBranch, baseOID string, formerKeys []string) ([]string, error) {
	if err := ValidateJobBranchAny(branch, issueKey, defaultBranch, formerKeys); err != nil {
		return nil, err
	}
	repoPath, err := m.repoPath(repoName)
	if err != nil {
		return nil, err
	}
	unlock := m.lockRepo(repoName)
	defer unlock()

	if err := m.checkNoSymlinkChain(m.ReposDir, repoPath); err != nil {
		return nil, err
	}
	if err := m.sanitizeBareRepo(repoPath); err != nil {
		return nil, err
	}
	headOID, ok, err := m.revParseCommit(ctx, repoPath, "refs/heads/"+branch)
	if err != nil || !ok {
		return nil, err
	}
	mergeBase := baseOID
	if defOID, defOK, err := m.revParseCommit(ctx, repoPath, "refs/remotes/origin/"+defaultBranch); err == nil && defOK {
		if out, _, mbErr := m.gitRun(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome}, "merge-base", defOID, headOID); mbErr == nil {
			if mb := strings.TrimSpace(out); isHexOID(mb) {
				mergeBase = mb
			}
		}
	}
	if !isHexOID(mergeBase) || mergeBase == headOID {
		return nil, nil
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

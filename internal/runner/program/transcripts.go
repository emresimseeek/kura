package program

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// isKuraMCPError reports whether an RPC startup error indicates that Kura's own
// MCP server could not be reached.
func isKuraMCPError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "model") && strings.Contains(msg, "not found") {
		return false
	}
	if strings.Contains(msg, "kura") {
		return true
	}
	return strings.Contains(msg, "mcp") && (strings.Contains(msg, "connect") || strings.Contains(msg, "unreachable") || strings.Contains(msg, "failed to start") || strings.Contains(msg, "required"))
}

var safeTranscriptIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// validTranscriptID reports whether id is safe to use as a single path component.
func validTranscriptID(id string) bool {
	return id != "" && id != "." && id != ".." && safeTranscriptIDRe.MatchString(id)
}

// claudeProjectDirNames returns the candidate directory names Claude Code uses
// under <configDir>/projects/ for workDir. Both non-alphanumeric folding and
// separator folding are returned because Claude versions differ on dots/underscores.
func claudeProjectDirNames(workDir string) []string {
	cleaned := filepath.Clean(workDir)
	if cleaned == "" || cleaned == "." {
		return nil
	}
	foldAll := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, cleaned)
	foldSep := strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', ' ', '.':
			return '-'
		default:
			return r
		}
	}, cleaned)
	if foldAll == foldSep {
		return []string{foldAll}
	}
	return []string{foldAll, foldSep}
}

func removeEntryInRoot(root *os.Root, name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return errors.New("unsafe entry name")
	}
	st, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		// Never follow or delete symlinks pointing elsewhere.
		return nil
	}
	return root.RemoveAll(name)
}

// RemoveTranscript removes the saved session transcript files for one finished
// runner job/worktree without ever touching sign-in files or shared databases.
//
// Per-program behavior:
//   - Claude Code: removes <sessionID>.jsonl and <sessionID>/ under
//     <CLAUDE_CONFIG_DIR|~/.claude>/projects/<encoded-workDir>/ (and the runner
//     session mount when present); removes <encoded-workDir> only if empty.
//   - Codex: removes rollout-*-<sessionID>.jsonl(.zst) under
//     <CODEX_HOME|~/.codex>/{sessions,archived_sessions} (and runner session mount).
//     auth.json and shared state_*.sqlite files are never touched.
//   - Antigravity: removes <sessionID> under brain/ and <sessionID>[.*] under
//     conversations/ in ~/.gemini/antigravity-* (and runner session mount).
//   - OpenCode: left untouched because OpenCode v2 stores both sign-in credentials
//     and session transcripts inside the same opencode.db file.
func RemoveTranscript(progName, runnerDir, projectID, workDir, sessionID string) {
	if !validTranscriptID(sessionID) {
		return
	}
	home, _ := os.UserHomeDir()
	slug := ProgramSlug(progName)
	var runnerBase string
	if runnerDir != "" && projectID != "" && slug != "" {
		runnerBase = filepath.Join(runnerDir, "state", "sessions", projectID, slug)
	}

	switch progName {
	case ClaudeCode:
		var dirs []string
		if cd := os.Getenv("CLAUDE_CONFIG_DIR"); filepath.IsAbs(cd) {
			dirs = append(dirs, cd)
		} else if home != "" {
			dirs = append(dirs, filepath.Join(home, ".claude"))
		}
		if runnerBase != "" {
			dirs = append(dirs, runnerBase)
		}
		for _, base := range dirs {
			removeClaudeTranscript(base, workDir, sessionID)
		}

	case Codex:
		var dirs []string
		if cd := os.Getenv("CODEX_HOME"); filepath.IsAbs(cd) {
			dirs = append(dirs, cd)
		} else if home != "" {
			dirs = append(dirs, filepath.Join(home, ".codex"))
		}
		if runnerBase != "" {
			dirs = append(dirs, runnerBase)
		}
		for _, base := range dirs {
			removeCodexTranscript(base, sessionID)
		}

	case Antigravity:
		var dirs []string
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".gemini"))
		}
		if runnerBase != "" {
			dirs = append(dirs, runnerBase)
		}
		for _, base := range dirs {
			removeAntigravityTranscript(base, sessionID)
		}

	case OpenCode:
		// OpenCode v2 keeps credentials and sessions in the same opencode.db file;
		// removing it would log the user out.
		return
	}
}

func removeClaudeTranscript(baseDir, workDir, sessionID string) {
	if baseDir == "" || workDir == "" {
		return
	}
	projRoot, err := os.OpenRoot(filepath.Join(baseDir, "projects"))
	if err != nil {
		return
	}
	defer projRoot.Close()

	// Check both the literal path and symlink-resolved path (e.g. /var -> /private/var on macOS).
	seenNames := map[string]bool{}
	var candidates []string
	for _, wd := range []string{workDir, evalSymlinksOrSelf(workDir)} {
		for _, n := range claudeProjectDirNames(wd) {
			if n != "" && n != "." && n != ".." && !seenNames[n] {
				seenNames[n] = true
				candidates = append(candidates, n)
			}
		}
	}
	for _, dirName := range candidates {
		st, err := projRoot.Lstat(dirName)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		subRoot, err := projRoot.OpenRoot(dirName)
		if err != nil {
			continue
		}
		_ = removeEntryInRoot(subRoot, sessionID+".jsonl")
		_ = removeEntryInRoot(subRoot, sessionID)
		_ = subRoot.Close()
		// Remove the per-worktree directory only when nothing else remains in it.
		_ = projRoot.Remove(dirName)
	}
}

func removeCodexTranscript(baseDir, sessionID string) {
	if baseDir == "" {
		return
	}
	suffixes := []string{"-" + sessionID + ".jsonl", "-" + sessionID + ".jsonl.zst"}
	for _, sub := range []string{"sessions", "archived_sessions"} {
		rootPath := filepath.Join(baseDir, sub)
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			continue
		}
		removeCodexRollouts(root, ".", 0, suffixes)
		_ = root.Close()
	}
}

func removeCodexRollouts(root *os.Root, rel string, depth int, suffixes []string) {
	if depth > 4 {
		return
	}
	dir, err := root.Open(rel)
	if err != nil {
		return
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if name == "" || name == "." || name == ".." {
			continue
		}
		if e.Type()&fs.ModeSymlink != 0 {
			continue
		}
		childRel := name
		if rel != "." {
			childRel = rel + "/" + name
		}
		if e.IsDir() {
			removeCodexRollouts(root, childRel, depth+1, suffixes)
			continue
		}
		if !strings.HasPrefix(name, "rollout-") {
			continue
		}
		for _, suf := range suffixes {
			if strings.HasSuffix(name, suf) {
				_ = root.Remove(childRel)
				break
			}
		}
	}
}

func removeAntigravityTranscript(baseDir, sessionID string) {
	if baseDir == "" {
		return
	}
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return
	}
	defer root.Close()

	for _, subroot := range []string{"antigravity-acp", "antigravity-cli", "antigravity", "antigravity-ide"} {
		st, err := root.Lstat(subroot)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		sub, err := root.OpenRoot(subroot)
		if err != nil {
			continue
		}
		if brain, err := sub.OpenRoot("brain"); err == nil {
			_ = removeEntryInRoot(brain, sessionID)
			_ = brain.Close()
		}
		if convs, err := sub.OpenRoot("conversations"); err == nil {
			if dir, err := convs.Open("."); err == nil {
				entries, _ := dir.ReadDir(-1)
				_ = dir.Close()
				prefix := sessionID + "."
				for _, e := range entries {
					n := e.Name()
					if n == sessionID || strings.HasPrefix(n, prefix) {
						_ = removeEntryInRoot(convs, n)
					}
				}
			}
			_ = convs.Close()
		}
		_ = sub.Close()
	}
}

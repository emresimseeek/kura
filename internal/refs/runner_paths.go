package refs

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	// mdFileLinkRe matches Markdown links (and images) whose target uses file://.
	mdFileLinkRe = regexp.MustCompile(`(?i)!?\[([^\]]*)\]\((<?file://[^)\s>]+>?)\)`)
	// bareFileURLRe matches standalone file:// URLs outside Markdown links.
	bareFileURLRe = regexp.MustCompile(`(?i)\bfile://(?:localhost)?/(?:[^\s"'<>` + "`" + `()\[\]]+)`)
	// lineFragRe parses GitHub/editor line fragments (#L10, #L10-L20, #L10C3, #10).
	lineFragRe = regexp.MustCompile(`^L?([0-9]+)(?:C[0-9]+)?(?:-L?([0-9]+)(?:C[0-9]+)?)?$`)
	// lineColonSuffixRe extracts trailing :10, :10:5, or :10-20 from a filesystem path.
	lineColonSuffixRe = regexp.MustCompile(`^(.*?)(:[0-9]+(?::[0-9]+|-[0-9]+)?)$`)
	// genericWorkPathRe matches runner working copy paths even when the runner dir is unknown.
	genericWorkPathRe = regexp.MustCompile(`(?:^|[\s` + "`" + `(\["'=,;:<])((?:[A-Za-z]:[\\/]|/)(?:[^\s"'<>` + "`" + `()\[\]\\/]+[\\/])*(?:kura[\\/]+runner[\\/]+work|runner[\\/]+work|data[\\/]+runner[\\/]+work)[\\/]+([^\s"'<>` + "`" + `()\[\]\\/]+)(?:[\\/]+([^\s"'<>` + "`" + `()\[\]]*))?)`)
	// genericKeyWorkPathRe matches .../work/<KEY>-<12chars>/... or .../work/talk-<12chars>/....
	genericKeyWorkPathRe = regexp.MustCompile(`(?:^|[\s` + "`" + `(\["'=,;:<])((?:[A-Za-z]:[\\/]|/)(?:[^\s"'<>` + "`" + `()\[\]\\/]+[\\/])*work[\\/]+((?:[A-Z][A-Z0-9]{1,9}-[0-9]+-[A-Za-z0-9]{12}|talk-[A-Za-z0-9]{12})(?:-(?:review|[0-9]+|old-[0-9a-f]+))?)(?:[\\/]+([^\s"'<>` + "`" + `()\[\]]*))?)`)
	// genericRunnerPrivRe matches runner-private paths under /data/runner or .../kura/runner.
	genericRunnerPrivRe = regexp.MustCompile(`(?:^|[\s` + "`" + `(\["'=,;:<])((?:[A-Za-z]:[\\/]|/)(?:[^\s"'<>` + "`" + `()\[\]\\/]+[\\/])*(?:data|kura)[\\/]+runner[\\/]+(?:(?:jobs|state|repos|sync)[\\/]+[^\s"'<>` + "`" + `()\[\]]+|runner\.json))`)
	// fileWorkFolderRe matches /work/<folder>(/<rel>)? inside a file:// URL.
	fileWorkFolderRe = regexp.MustCompile(`(?i)/work/([^/]+)(?:/(.*))?$`)
	// runnerPrivSubdirRe matches runner-private folders below a runner directory.
	runnerPrivSubdirRe = regexp.MustCompile(`^(?:jobs|state|repos|sync)(?:/(.+))?$`)
	// winDriveURLRe matches a leading /C:/... from a file:///C:/... URL.
	winDriveURLRe = regexp.MustCompile(`^/[A-Za-z]:/`)
	// worktreeSegRe matches Kura's runner worktree folder names.
	worktreeSegRe = regexp.MustCompile(`^(?:[A-Z][A-Z0-9]{1,9}-[0-9]+(?:-[A-Za-z0-9]{12})?(?:-(?:review|[0-9]+|old-[0-9a-f]+))?|talk-[A-Za-z0-9]{12})$`)
)

// StripRunnerPaths turns file:// links and runner working-copy paths into
// repository-relative paths and removes runner-private directories.
// Optional workDirs identify exact working-copy root directories to strip.
func StripRunnerPaths(s string, workDirs ...string) string {
	return StripRunnerPathsWith(s, workDirs, nil)
}

// StripRunnerPathsWith is StripRunnerPaths with both exact working-copy roots
// and exact runner root directories.
func StripRunnerPathsWith(s string, workDirs, runnerDirs []string) string {
	if s == "" {
		return s
	}
	normWork := normalizePrefixes(workDirs)
	normRunner := normalizePrefixes(runnerDirs)
	if !mayHaveRunnerPath(s, normWork, normRunner) {
		return s
	}

	// 1. Replace Markdown links (and images) targeting file:// URLs.
	s = mdFileLinkRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := mdFileLinkRe.FindStringSubmatch(m)
		if len(sub) != 3 {
			return m
		}
		return formatMDFileLink(sub[1], sub[2], normWork, normRunner)
	})

	// 2. Replace bare file:// URLs that point at a worktree or runner directory.
	s = bareFileURLRe.ReplaceAllStringFunc(s, func(raw string) string {
		core, tail := splitTrailingPunct(raw)
		if rep, ok := replaceFileURL(core, normWork, normRunner); ok {
			return rep + tail
		}
		return raw
	})

	// 3. Replace bare paths matching explicit workDirs / runnerDirs.
	if len(normWork) > 0 || len(normRunner) > 0 {
		s = replaceExplicitPaths(s, normWork, normRunner)
	}

	// 4. Replace generic runner worktree and runner-private filesystem paths.
	s = replaceRegexPaths(s, genericWorkPathRe, func(sub []string) (string, bool) {
		if len(sub) < 4 {
			return "", false
		}
		folder := sub[2]
		if folder == "" || folder == "." || folder == ".." || folder == "..." {
			return "", false
		}
		rel := normalizeRel(sub[3])
		if rel == "" {
			return ".", true
		}
		return rel, true
	})
	s = replaceRegexPaths(s, genericKeyWorkPathRe, func(sub []string) (string, bool) {
		if len(sub) < 4 {
			return "", false
		}
		rel := normalizeRel(sub[3])
		if rel == "" {
			return ".", true
		}
		return rel, true
	})
	s = replaceRegexPaths(s, genericRunnerPrivRe, func(sub []string) (string, bool) {
		if len(sub) < 2 {
			return "", false
		}
		base := baseOfPath(sub[1])
		if base == "" {
			return "", false
		}
		return base, true
	})

	return s
}

func mayHaveRunnerPath(s string, workDirs, runnerDirs []string) bool {
	low := strings.ToLower(s)
	if strings.Contains(low, "file://") ||
		strings.Contains(low, "/work/") ||
		strings.Contains(low, "\\work\\") ||
		strings.Contains(low, "/runner/") ||
		strings.Contains(low, "\\runner\\") {
		return true
	}
	for _, d := range workDirs {
		if strings.Contains(low, strings.ToLower(d)) || (strings.Contains(s, "\\") && strings.Contains(strings.ToLower(strings.ReplaceAll(s, "\\", "/")), strings.ToLower(d))) {
			return true
		}
	}
	for _, d := range runnerDirs {
		if strings.Contains(low, strings.ToLower(d)) || (strings.Contains(s, "\\") && strings.Contains(strings.ToLower(strings.ReplaceAll(s, "\\", "/")), strings.ToLower(d))) {
			return true
		}
	}
	return false
}

func normalizePrefixes(dirs []string) []string {
	var out []string
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		d = strings.ReplaceAll(d, "\\", "/")
		for strings.HasSuffix(d, "/") && len(d) > 1 {
			d = strings.TrimSuffix(d, "/")
		}
		if d == "" || d == "/" {
			continue
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	// Match longer prefixes first so a worktree dir wins over its parent runner dir.
	slices.SortFunc(out, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	return out
}

func formatMDFileLink(label, rawTarget string, workDirs, runnerDirs []string) string {
	target := strings.TrimSpace(rawTarget)
	target = strings.TrimPrefix(target, "<")
	target = strings.TrimSuffix(target, ">")
	fsPath, lineSuffix := parseFileURL(target)

	trimmed := strings.TrimSpace(label)
	inTicks := len(trimmed) >= 2 && strings.HasPrefix(trimmed, "`") && strings.HasSuffix(trimmed, "`")
	bareLabel := strings.Trim(trimmed, "`")

	if rel, ok := resolveRunnerWorkPath(fsPath, workDirs, runnerDirs, true); ok {
		disp := rel + lineSuffix
		if rel == "." || rel == "" {
			if safeLabel(bareLabel) {
				return cleanLabelText(label, workDirs, runnerDirs)
			}
			return "."
		}
		base := path.Base(rel)
		if bareLabel == "" ||
			bareLabel == base ||
			bareLabel == rel ||
			strings.HasPrefix(bareLabel, base+":") ||
			strings.HasPrefix(bareLabel, rel+":") ||
			strings.HasPrefix(bareLabel, base+"#") ||
			strings.HasPrefix(bareLabel, rel+"#") ||
			!safeLabel(bareLabel) {
			if inTicks {
				return "`" + disp + "`"
			}
			return disp
		}
		return cleanLabelText(label, workDirs, runnerDirs) + " (" + disp + ")"
	}

	if safeLabel(bareLabel) && bareLabel != "" {
		// If the label itself is a plain filename/phrase, drop the dead file:// target.
		return cleanLabelText(label, workDirs, runnerDirs)
	}
	base := baseOfPath(fsPath)
	if base == "" {
		return ""
	}
	if inTicks {
		return "`" + base + lineSuffix + "`"
	}
	return base + lineSuffix
}

func safeLabel(label string) bool {
	if label == "" {
		return false
	}
	low := strings.ToLower(label)
	if strings.Contains(low, "file://") ||
		strings.Contains(low, "/work/") ||
		strings.Contains(low, "\\work\\") ||
		strings.Contains(low, "/data/runner") ||
		strings.Contains(low, "\\data\\runner") ||
		strings.Contains(low, "/kura/runner") ||
		strings.Contains(low, "\\kura\\runner") ||
		strings.HasPrefix(label, "/") ||
		(len(label) >= 3 && label[1] == ':' && (label[2] == '\\' || label[2] == '/')) {
		return false
	}
	return true
}

func cleanLabelText(label string, workDirs, runnerDirs []string) string {
	return strings.TrimSpace(replaceExplicitPaths(label, workDirs, runnerDirs))
}

func replaceFileURL(raw string, workDirs, runnerDirs []string) (string, bool) {
	fsPath, lineSuffix := parseFileURL(raw)
	if fsPath == "" {
		return "", false
	}
	if rel, ok := resolveRunnerWorkPath(fsPath, workDirs, runnerDirs, true); ok {
		return rel + lineSuffix, true
	}
	if isRunnerPrivatePath(fsPath, runnerDirs) {
		base := baseOfPath(fsPath)
		if base == "" {
			return "", false
		}
		return base + lineSuffix, true
	}
	return "", false
}

func parseFileURL(raw string) (fsPath, lineSuffix string) {
	frag := ""
	rest := raw
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		frag = rest[i+1:]
		rest = rest[:i]
	}
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		rest = rest[:i]
	}
	if len(rest) < len("file://") || !strings.EqualFold(rest[:len("file://")], "file://") {
		return "", ""
	}
	rest = rest[len("file://"):]
	if len(rest) >= len("localhost") && strings.EqualFold(rest[:len("localhost")], "localhost") &&
		(len(rest) == len("localhost") || rest[len("localhost")] == '/') {
		rest = rest[len("localhost"):]
	}
	if unesc, err := url.PathUnescape(rest); err == nil {
		rest = unesc
	}
	rest = strings.ReplaceAll(rest, "\\", "/")
	if winDriveURLRe.MatchString(rest) {
		rest = rest[1:]
	}
	if m := lineColonSuffixRe.FindStringSubmatch(rest); len(m) == 3 && !strings.HasSuffix(m[1], ":") && m[1] != "" {
		rest = m[1]
		lineSuffix = m[2]
	}
	if lineSuffix == "" && frag != "" {
		if m := lineFragRe.FindStringSubmatch(frag); len(m) == 3 {
			if m[2] != "" {
				lineSuffix = ":" + m[1] + "-" + m[2]
			} else {
				lineSuffix = ":" + m[1]
			}
		}
	}
	return rest, lineSuffix
}

func resolveRunnerWorkPath(fsPath string, workDirs, runnerDirs []string, allowAnyWorkDir bool) (string, bool) {
	norm := strings.ReplaceAll(fsPath, "\\", "/")
	for _, wd := range workDirs {
		if rel, ok := trimDirPrefix(norm, wd); ok {
			if rel == "" {
				return ".", true
			}
			clean := normalizeRel(rel)
			if clean == "" {
				return "", false
			}
			return clean, true
		}
	}
	for _, rd := range runnerDirs {
		if rel, ok := trimDirPrefix(norm, rd); ok {
			if after, isWork := strings.CutPrefix(rel, "work/"); isWork {
				_, sub, hasSub := strings.Cut(after, "/")
				if !hasSub {
					return ".", true
				}
				clean := normalizeRel(sub)
				if clean == "" {
					return "", false
				}
				return clean, true
			}
		}
	}
	low := strings.ToLower(norm)
	for _, marker := range []string{"/data/runner/work/", "/kura/runner/work/", "/runner/work/"} {
		if idx := strings.Index(low, marker); idx >= 0 {
			after := norm[idx+len(marker):]
			folder, sub, hasSub := strings.Cut(after, "/")
			if folder == "" || folder == "." || folder == ".." || folder == "..." {
				return "", false
			}
			if !hasSub {
				return ".", true
			}
			clean := normalizeRel(sub)
			if clean == "" {
				return "", false
			}
			return clean, true
		}
	}
	if m := fileWorkFolderRe.FindStringSubmatchIndex(norm); m != nil {
		folder := norm[m[2]:m[3]]
		sub := ""
		if m[4] >= 0 {
			sub = norm[m[4]:m[5]]
		}
		if folder != "" && folder != "." && folder != ".." && folder != "..." {
			if allowAnyWorkDir || worktreeSegRe.MatchString(folder) {
				if sub == "" {
					return ".", true
				}
				clean := normalizeRel(sub)
				if clean != "" {
					return clean, true
				}
			}
		}
	}
	return "", false
}

func isRunnerPrivatePath(fsPath string, runnerDirs []string) bool {
	norm := strings.ReplaceAll(fsPath, "\\", "/")
	for _, rd := range runnerDirs {
		if rel, ok := trimDirPrefix(norm, rd); ok {
			if rel == "runner.json" || runnerPrivSubdirRe.MatchString(rel) {
				return true
			}
		}
	}
	low := strings.ToLower(norm)
	for _, marker := range []string{"/data/runner/", "/kura/runner/"} {
		if idx := strings.Index(low, marker); idx >= 0 {
			rel := norm[idx+len(marker):]
			if rel == "runner.json" || runnerPrivSubdirRe.MatchString(rel) {
				return true
			}
		}
	}
	return false
}

func trimDirPrefix(p, dir string) (string, bool) {
	if p == dir {
		return "", true
	}
	if strings.HasPrefix(p, dir+"/") {
		return p[len(dir)+1:], true
	}
	return "", false
}

func normalizeRel(rel string) string {
	rel = strings.ReplaceAll(rel, "\\", "/")
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return ""
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	return cleaned
}

func baseOfPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasSuffix(p, "/") && len(p) > 1 {
		p = strings.TrimSuffix(p, "/")
	}
	b := path.Base(p)
	if b == "." || b == "/" || b == "" {
		return ""
	}
	return b
}

func splitTrailingPunct(raw string) (core, tail string) {
	end := len(raw)
	for end > 0 {
		switch raw[end-1] {
		case '.', ',', ';', '!', '?':
			end--
		case ':':
			end--
		default:
			return raw[:end], raw[end:]
		}
	}
	return "", raw
}

func isPathBoundary(ch byte) bool {
	switch ch {
	case ' ', '\t', '\r', '\n', '`', '(', '[', '"', '\'', '=', ',', ';', '<', ':':
		return true
	default:
		return false
	}
}

func isPathTerminator(ch byte) bool {
	switch ch {
	case ' ', '\t', '\r', '\n', '`', ')', ']', '"', '\'', '>', '<', '(', '[':
		return true
	default:
		return false
	}
}

func replaceExplicitPaths(s string, workDirs, runnerDirs []string) string {
	type prefixEntry struct {
		prefix string
		isWork bool
	}
	entries := make([]prefixEntry, 0, len(workDirs)+len(runnerDirs))
	for _, d := range workDirs {
		entries = append(entries, prefixEntry{prefix: d, isWork: true})
	}
	for _, d := range runnerDirs {
		entries = append(entries, prefixEntry{prefix: d, isWork: false})
	}
	slices.SortFunc(entries, func(a, b prefixEntry) int {
		if len(a.prefix) != len(b.prefix) {
			return len(b.prefix) - len(a.prefix)
		}
		return strings.Compare(a.prefix, b.prefix)
	})

	normS := strings.ReplaceAll(s, "\\", "/")
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	changed := false
	for i < len(s) {
		if i > 0 && !isPathBoundary(s[i-1]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		matched := false
		for _, e := range entries {
			if !strings.HasPrefix(normS[i:], e.prefix) {
				continue
			}
			after := i + len(e.prefix)
			if after < len(s) && normS[after] != '/' && !isPathTerminator(s[after]) && s[after] != '.' && s[after] != ',' && s[after] != ';' && s[after] != ':' && s[after] != '!' && s[after] != '?' {
				continue
			}
			end := after
			for end < len(s) && !isPathTerminator(s[end]) {
				end++
			}
			core, tail := splitTrailingPunct(normS[i:end])
			// Keep colon line suffixes like :12 or :12-34 inside core.
			var lineSuffix string
			if m := lineColonSuffixRe.FindStringSubmatch(core); len(m) == 3 && !strings.HasSuffix(m[1], ":") && m[1] != "" {
				core = m[1]
				lineSuffix = m[2]
			}
			if e.isWork {
				rel, ok := trimDirPrefix(core, e.prefix)
				if !ok {
					continue
				}
				if rel == "" {
					b.WriteString(".")
				} else {
					clean := normalizeRel(rel)
					if clean == "" {
						continue
					}
					b.WriteString(clean)
				}
				b.WriteString(lineSuffix)
				b.WriteString(tail)
				i = end
				matched = true
				changed = true
				break
			}
			rel, ok := trimDirPrefix(core, e.prefix)
			if !ok {
				continue
			}
			if afterWork, isWork := strings.CutPrefix(rel, "work/"); isWork {
				folder, sub, hasSub := strings.Cut(afterWork, "/")
				if folder == "" || folder == "." || folder == ".." || folder == "..." {
					continue
				}
				if !hasSub {
					b.WriteString(".")
				} else {
					clean := normalizeRel(sub)
					if clean == "" {
						continue
					}
					b.WriteString(clean)
				}
				b.WriteString(lineSuffix)
				b.WriteString(tail)
				i = end
				matched = true
				changed = true
				break
			}
			if rel == "runner.json" || runnerPrivSubdirRe.MatchString(rel) {
				base := baseOfPath(core)
				if base == "" {
					continue
				}
				b.WriteString(base)
				b.WriteString(lineSuffix)
				b.WriteString(tail)
				i = end
				matched = true
				changed = true
				break
			}
		}
		if !matched {
			b.WriteByte(s[i])
			i++
		}
	}
	if !changed {
		return s
	}
	return b.String()
}

func replaceRegexPaths(s string, re *regexp.Regexp, format func(sub []string) (string, bool)) string {
	var b strings.Builder
	last := 0
	for _, loc := range re.FindAllStringSubmatchIndex(s, -1) {
		pathStart, pathEnd := loc[2], loc[3]
		core, tail := splitTrailingPunct(s[pathStart:pathEnd])
		sub := re.FindStringSubmatch(s[loc[0]:pathStart] + core)
		if len(sub) < 2 {
			continue
		}
		var lineSuffix string
		if len(sub) > 3 && sub[3] != "" {
			if m := lineColonSuffixRe.FindStringSubmatch(sub[3]); len(m) == 3 && !strings.HasSuffix(m[1], ":") && m[1] != "" {
				sub[3] = m[1]
				lineSuffix = m[2]
			}
		} else if len(sub) == 2 {
			if m := lineColonSuffixRe.FindStringSubmatch(sub[1]); len(m) == 3 && !strings.HasSuffix(m[1], ":") && m[1] != "" {
				sub[1] = m[1]
				lineSuffix = m[2]
			}
		}
		rep, ok := format(sub)
		if !ok {
			continue
		}
		b.WriteString(s[last:pathStart])
		b.WriteString(rep)
		b.WriteString(lineSuffix)
		b.WriteString(tail)
		last = pathEnd
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

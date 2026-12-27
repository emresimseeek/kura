package buildworker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// miseIdiomaticTools enables mise's documented idiomatic version files
	// (such as go.mod, go.work, .go-version, package.json devEngines/packageManager,
	// .nvmrc, .node-version, .python-version, rust-toolchain.toml, etc.).
	// mise reads .tool-versions and mise.toml without this setting, and intentionally
	// ignores compatibility ranges like package.json engines.node.
	miseIdiomaticTools = "bun,deno,dotnet,elixir,erlang,go,java,node,npm,pnpm,python,ruby,rust,swift,yarn,zig"
	miseProbeTimeout   = 10 * time.Second
	maxMiseSubdirs     = 32
	maxMiseWalkDepth   = 16
	maxMiseWalkDirs    = 4096
	maxMiseOutputBytes = 256 << 10
)

var miseConfigFiles = []string{
	"mise.toml",
	".mise.toml",
	"mise.local.toml",
	".mise.local.toml",
	".tool-versions",
	"go.mod",
	"go.work",
	".go-version",
	"package.json",
	".nvmrc",
	".node-version",
	".bun-version",
	".deno-version",
	".python-version",
	".python-versions",
	".ruby-version",
	"Gemfile",
	"rust-toolchain.toml",
	"global.json",
	".java-version",
	".sdkmanrc",
	".exenv-version",
	".swift-version",
	".zig-version",
	".yvmrc",
}

var miseNestedConfigFiles = []string{
	"mise/config.toml",
	"mise/config.local.toml",
	".mise/config.toml",
	".mise/config.local.toml",
	".config/mise.toml",
	".config/mise.local.toml",
	".config/mise/mise.toml",
	".config/mise/config.toml",
	".config/mise/config.local.toml",
}

var miseConfDDirs = []string{
	"mise/conf.d",
	".mise/conf.d",
	".config/mise/conf.d",
}

var miseWalkSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
}

type miseLsEntry struct {
	Version          string `json:"version"`
	RequestedVersion string `json:"requested_version"`
	InstallPath      string `json:"install_path"`
	Installed        bool   `json:"installed"`
}

type miseBinEntry struct {
	tool    string
	toolRef string // "<installDir>/<version>" relative to realInstalls
	path    string
}

type miseToolChoice struct {
	sig      string
	paths    []string
	toolRefs []string
	conflict bool
}

// resolveMiseBinPaths resolves installed mise tool bin directories for buildDir
// (and subdirectories carrying a mise config or idiomatic version file) without
// running any hooks, tasks, env templates, source scripts, plugins, or
// auto-installs from the repository.
//
// It walks the build tree (skipping only .git, node_modules, and symlinks) up
// to bounded depth and directory counts, compares pinned versions (including
// missing and global pins) across root and discovered subdirectories using
// `mise ls --current --json`, and only returns `mise bin-paths` entries for
// tools whose pin is identical everywhere they are configured and installed.
// If the walk hits a bound, a subdirectory cannot be read, or the probe times
// out, it returns nil so nothing is shadowed. Conflicting tools stay off the
// direct PATH so shims handle mise.toml/.tool-versions per directory (conflicting
// idiomatic files such as go.mod or package.json are not read by shims by
// default and still need `mise x` or a mise.toml/.tool-versions), and missing
// pins are never shadowed by another directory's installed version.
//
// The second return value lists "<installDir>/<version>" identifiers for the
// tools returned on PATH so callers can record them as used in disk state.
func (w *Worker) resolveMiseBinPaths(ctx context.Context, projDir, buildDir, tmpDir string) ([]string, []string) {
	miseData := filepath.Join(projDir, ".local", "share", "mise")
	installsDir := filepath.Join(miseData, "installs")
	realInstalls, err := filepath.EvalSymlinks(installsDir)
	if err != nil {
		return nil, nil
	}
	if st, err := os.Stat(realInstalls); err != nil || !st.IsDir() {
		return nil, nil
	}
	miseBin := w.miseBin
	if miseBin == "" {
		miseBin, err = exec.LookPath("mise")
		if err != nil {
			return nil, nil
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, miseProbeTimeout)
	defer cancel()

	// Keep probe cache and state inside the ephemeral per-run temp folder so reading
	// an untrusted repository config cannot leave state or trust entries behind.
	probeCache := filepath.Join(tmpDir, "mise-probe-cache")
	probeState := filepath.Join(tmpDir, "mise-probe-state")
	_ = os.MkdirAll(probeCache, 0o700)
	_ = os.MkdirAll(probeState, 0o700)
	defer func() {
		_ = os.RemoveAll(probeCache)
		_ = os.RemoveAll(probeState)
	}()

	env := []string{
		"HOME=" + projDir,
		"USER=kura",
		"LOGNAME=kura",
		"LANG=C.UTF-8",
		"TERM=xterm",
		"TMPDIR=" + tmpDir,
		"XDG_CONFIG_HOME=" + filepath.Join(projDir, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(projDir, ".local", "share"),
		"XDG_CACHE_HOME=" + probeCache,
		"XDG_STATE_HOME=" + probeState,
		"MISE_DATA_DIR=" + miseData,
		"MISE_CONFIG_DIR=" + filepath.Join(projDir, ".config", "mise"),
		"MISE_CACHE_DIR=" + probeCache,
		"MISE_STATE_DIR=" + probeState,
		// Global-only safe mode: ignores project [settings], [env], hooks, tasks,
		// templates (exec/read_file/get_env), path: tools, postinstall, and plugin installs.
		"MISE_SAFE=1",
		"MISE_NO_HOOKS=1",
		"MISE_NO_ENV=1",
		"MISE_AUTO_INSTALL=0",
		"MISE_YES=0",
		"MISE_DISABLE_UPDATE_WARNING=1",
		// Stop upward config discovery at the parent of buildDir so configs outside
		// the build copy are never loaded (mise does not search the ceiling dir itself).
		"MISE_CEILING_PATHS=" + filepath.Dir(buildDir),
		"MISE_IDIOMATIC_VERSION_FILE_ENABLE_TOOLS=" + miseIdiomaticTools,
		"PATH=/usr/local/bin:/usr/bin:/bin",
	}

	rootLS, ok := w.probeMiseLs(probeCtx, miseBin, projDir, buildDir, tmpDir, env)
	if !ok {
		return nil, nil
	}

	toolOrder := make([]string, 0, len(rootLS))
	choices := make(map[string]*miseToolChoice, len(rootLS))
	resolvedInstalls := make(map[string]bool)

	recordDir := func(dir string, ls map[string][]miseLsEntry) {
		if len(ls) == 0 {
			return
		}
		tools := make([]string, 0, len(ls))
		for tool := range ls {
			tools = append(tools, tool)
		}
		sort.Strings(tools)

		sigs := make(map[string]string, len(tools))
		installTool := make(map[string]string)
		needBinPaths := false
		for _, tool := range tools {
			entries := ls[tool]
			sigs[tool] = miseToolSig(entries, realInstalls)
			for _, e := range entries {
				if !e.Installed {
					continue
				}
				if real := resolveInInstalls(e.InstallPath, realInstalls); real != "" {
					installTool[real] = tool
					if !resolvedInstalls[real] {
						needBinPaths = true
					}
				} else {
					needBinPaths = true
				}
			}
		}

		// Record every pinned tool (installed or missing) before attaching bin paths.
		for _, tool := range tools {
			sig := sigs[tool]
			ch, exists := choices[tool]
			if !exists {
				toolOrder = append(toolOrder, tool)
				choices[tool] = &miseToolChoice{sig: sig}
				continue
			}
			if ch.conflict {
				continue
			}
			if ch.sig != sig {
				ch.conflict = true
				ch.paths = nil
				ch.toolRefs = nil
			}
		}

		if !needBinPaths {
			return
		}
		binEntries, binOK := w.probeMiseBinPaths(probeCtx, miseBin, projDir, dir, tmpDir, realInstalls, installTool, env)
		if !binOK {
			return
		}
		for _, be := range binEntries {
			ch, exists := choices[be.tool]
			if !exists || ch.conflict {
				continue
			}
			ch.paths = appendUniqueString(ch.paths, be.path)
			ch.toolRefs = appendUniqueString(ch.toolRefs, be.toolRef)
		}
		for real := range installTool {
			resolvedInstalls[real] = true
		}
	}

	recordDir(buildDir, rootLS)
	if probeCtx.Err() != nil {
		return nil, nil
	}

	subdirs, ok := findMiseSubdirs(probeCtx, buildDir, maxMiseSubdirs, maxMiseWalkDepth, maxMiseWalkDirs)
	if !ok {
		// Fall back to shims when the tree walk is incomplete or exceeds bounds
		// so uncompared pins are never shadowed.
		return nil, nil
	}
	for _, sub := range subdirs {
		if probeCtx.Err() != nil {
			// Fall back to shims rather than shadowing an unprobed subdirectory's pin.
			return nil, nil
		}
		subLS, ok := w.probeMiseLs(probeCtx, miseBin, projDir, sub, tmpDir, env)
		if !ok {
			// Fall back to shims rather than shadowing an unreadable subdir or hiding a config error.
			return nil, nil
		}
		recordDir(sub, subLS)
		if probeCtx.Err() != nil {
			return nil, nil
		}
	}
	if probeCtx.Err() != nil {
		return nil, nil
	}

	var paths []string
	var toolRefs []string
	seenPath := make(map[string]bool)
	seenRef := make(map[string]bool)
	for _, tool := range toolOrder {
		ch := choices[tool]
		if ch.conflict {
			continue
		}
		for _, p := range ch.paths {
			if p != "" && !seenPath[p] {
				seenPath[p] = true
				paths = append(paths, p)
			}
		}
		for _, ref := range ch.toolRefs {
			if ref != "" && !seenRef[ref] {
				seenRef[ref] = true
				toolRefs = append(toolRefs, ref)
			}
		}
	}
	return paths, toolRefs
}

func miseToolSig(entries []miseLsEntry, realInstalls string) string {
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		var part string
		if e.Installed {
			if real := resolveInInstalls(e.InstallPath, realInstalls); real != "" {
				if rel, err := filepath.Rel(realInstalls, real); err == nil {
					segs := strings.SplitN(rel, string(filepath.Separator), 3)
					if len(segs) >= 2 && segs[0] != "" && segs[1] != "" {
						part = "installed:" + segs[0] + "/" + segs[1]
					}
				}
			}
			if part == "" {
				part = "installed:" + e.Version
			}
		} else {
			part = "missing:" + e.RequestedVersion + ":" + e.Version
		}
		parts = append(parts, part)
	}
	sort.Strings(parts)
	out := parts[:0]
	for _, p := range parts {
		if len(out) == 0 || out[len(out)-1] != p {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\x00")
}

func resolveInInstalls(p, realInstalls string) string {
	if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return ""
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	st, err := os.Stat(real)
	if err != nil || !st.IsDir() {
		return ""
	}
	rel, err := filepath.Rel(realInstalls, real)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return real
}

func (w *Worker) runMise(ctx context.Context, miseBin, projDir, targetDir, tmpDir string, env []string, args ...string) (string, bool) {
	var cmd *exec.Cmd
	if w.unconfined {
		cmd = exec.Command(miseBin, args...)
	} else {
		if w.execHelper == "" {
			return "", false
		}
		helperArgs := append([]string{"build-exec", "--project-dir", projDir, "--tmp-dir", tmpDir, "--", miseBin}, args...)
		cmd = exec.Command(w.execHelper, helperArgs...)
	}
	cmd.Dir = targetDir
	cmd.Env = env
	var stdout cappedBuffer
	stdout.limit = maxMiseOutputBytes
	cmd.Stdout = &stdout
	// Discard stderr so warnings or text from untrusted repository configs never reach the runner.
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	configureProcGroup(cmd)

	w.execMu.RLock()
	err := cmd.Start()
	if err != nil {
		w.execMu.RUnlock()
		return "", false
	}
	pid := cmd.Process.Pid
	w.mu.Lock()
	w.helperPIDs[pid] = true
	w.mu.Unlock()
	w.execMu.RUnlock()

	done := make(chan error, 1)
	go func() {
		waitLeaderExit(pid)
		killProcGroup(pid, true)
		waitErr := cmd.Wait()
		w.mu.Lock()
		delete(w.helperPIDs, pid)
		w.mu.Unlock()
		done <- waitErr
	}()

	select {
	case err = <-done:
	case <-ctx.Done():
		killProcGroup(pid, true)
		err = <-done
	}
	if err != nil || ctx.Err() != nil || stdout.truncated {
		return "", false
	}
	return stdout.String(), true
}

func (w *Worker) probeMiseLs(ctx context.Context, miseBin, projDir, targetDir, tmpDir string, env []string) (map[string][]miseLsEntry, bool) {
	raw, ok := w.runMise(ctx, miseBin, projDir, targetDir, tmpDir, env, "ls", "--current", "--json")
	if !ok {
		return nil, false
	}
	var parsed map[string][]miseLsEntry
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, false
	}
	return parsed, true
}

func (w *Worker) probeMiseBinPaths(ctx context.Context, miseBin, projDir, targetDir, tmpDir, realInstalls string, installTool map[string]string, env []string) ([]miseBinEntry, bool) {
	raw, ok := w.runMise(ctx, miseBin, projDir, targetDir, tmpDir, env, "bin-paths")
	if !ok {
		return nil, false
	}
	return parseMiseBinPaths(raw, realInstalls, installTool), true
}

func parseMiseBinPaths(raw, realInstalls string, installTool map[string]string) []miseBinEntry {
	sep := string(filepath.Separator)
	var out []miseBinEntry
	for _, line := range strings.Split(raw, "\n") {
		p := strings.TrimSuffix(line, "\r")
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			continue
		}
		if strings.ContainsAny(p, ":\x00") {
			continue
		}
		real := resolveInInstalls(p, realInstalls)
		if real == "" {
			continue
		}
		rel, err := filepath.Rel(realInstalls, real)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+sep) {
			continue
		}
		parts := strings.SplitN(rel, sep, 3)
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			continue
		}
		tool := matchInstallTool(real, installTool, sep)
		if tool == "" {
			tool = parts[0]
		}
		out = append(out, miseBinEntry{
			tool:    tool,
			toolRef: parts[0] + "/" + parts[1],
			path:    p,
		})
	}
	return out
}

func matchInstallTool(realBin string, installTool map[string]string, sep string) string {
	bestLen := -1
	bestTool := ""
	for inst, tool := range installTool {
		if realBin == inst || strings.HasPrefix(realBin, inst+sep) {
			if len(inst) > bestLen {
				bestLen = len(inst)
				bestTool = tool
			}
		}
	}
	return bestTool
}

func findMiseSubdirs(ctx context.Context, buildDir string, maxDirs, maxDepth, maxWalkDirs int) ([]string, bool) {
	type walkItem struct {
		dir   string
		depth int
	}
	rootDotConfig := filepath.Join(buildDir, ".config")
	queue := []walkItem{{dir: buildDir, depth: 0}}
	visited := 0
	var found []string

	for len(queue) > 0 {
		if ctx.Err() != nil {
			return nil, false
		}
		cur := queue[0]
		queue = queue[1:]

		entries, err := os.ReadDir(cur.dir)
		if err != nil {
			return nil, false
		}
		if cur.depth > 0 {
			checkNested := cur.dir != rootDotConfig
			hasCfg, cfgOK := hasMiseConfigFile(cur.dir, checkNested)
			if !cfgOK {
				return nil, false
			}
			if hasCfg {
				found = append(found, cur.dir)
				if len(found) > maxDirs {
					return nil, false
				}
			}
		}
		for _, e := range entries {
			name := e.Name()
			if miseWalkSkipDirs[name] {
				continue
			}
			if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
				continue
			}
			if cur.depth >= maxDepth {
				// Cannot prove a deeper directory holds no version file.
				return nil, false
			}
			visited++
			if visited > maxWalkDirs {
				return nil, false
			}
			queue = append(queue, walkItem{dir: filepath.Join(cur.dir, name), depth: cur.depth + 1})
		}
	}
	sort.Strings(found)
	return found, true
}

func hasMiseConfigFile(dir string, checkNested bool) (bool, bool) {
	for _, name := range miseConfigFiles {
		if hasConfigEntry(filepath.Join(dir, name)) {
			return true, true
		}
	}
	if !checkNested {
		return false, true
	}
	for _, rel := range miseNestedConfigFiles {
		if hasConfigEntry(filepath.Join(dir, filepath.FromSlash(rel))) {
			return true, true
		}
	}
	return hasMiseConfD(dir)
}

func hasMiseConfD(dir string) (bool, bool) {
	for _, rel := range miseConfDDirs {
		confDir := filepath.Join(dir, filepath.FromSlash(rel))
		st, err := os.Lstat(confDir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return false, false
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return false, false
		}
		if !st.IsDir() {
			continue
		}
		entries, err := os.ReadDir(confDir)
		if err != nil {
			return false, false
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if strings.HasSuffix(name, ".toml") && !e.IsDir() {
				return true, true
			}
			if e.IsDir() && hasConfigEntry(filepath.Join(confDir, name, "mise.toml")) {
				return true, true
			}
		}
	}
	return false, true
}

func hasConfigEntry(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && (st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0)
}

func appendUniqueString(dst []string, v string) []string {
	if v == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == v {
			return dst
		}
	}
	return append(dst, v)
}

func mergeUniqueStrings(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, v := range b {
		out = appendUniqueString(out, v)
	}
	return out
}

type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.limit > 0 {
		remain := c.limit - c.buf.Len()
		if remain <= 0 {
			if len(p) > 0 {
				c.truncated = true
			}
			return len(p), nil
		}
		if len(p) > remain {
			_, _ = c.buf.Write(p[:remain])
			c.truncated = true
		} else {
			_, _ = c.buf.Write(p)
		}
		return len(p), nil
	}
	_, _ = c.buf.Write(p)
	return len(p), nil
}

func buildPath(misePaths []string, shimsDir string) string {
	parts := make([]string, 0, len(misePaths)+4)
	parts = append(parts, misePaths...)
	parts = append(parts, shimsDir, "/usr/local/bin", "/usr/bin", "/bin")
	return strings.Join(parts, ":")
}

func (c *cappedBuffer) String() string {
	return c.buf.String()
}

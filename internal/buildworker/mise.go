package buildworker

import (
	"bytes"
	"context"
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
	maxMiseOutputBytes = 64 << 10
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
	".mise/config.toml",
	".config/mise.toml",
}

var miseSkipDirs = map[string]bool{
	"node_modules": true,
	"vendor":       true,
	"target":       true,
	"dist":         true,
	"build":        true,
}

type miseBinEntry struct {
	tool    string
	version string
	path    string
}

type miseSubChoice struct {
	version  string
	paths    []string
	conflict bool
}

// resolveMiseBinPaths resolves installed mise tool bin directories for buildDir
// (and unambiguous direct subdirectories) without running any hooks, tasks,
// env templates, source scripts, plugins, or auto-installs from the repository.
func (w *Worker) resolveMiseBinPaths(ctx context.Context, projDir, buildDir, tmpDir string) []string {
	miseData := filepath.Join(projDir, ".local", "share", "mise")
	installsDir := filepath.Join(miseData, "installs")
	realInstalls, err := filepath.EvalSymlinks(installsDir)
	if err != nil {
		return nil
	}
	if st, err := os.Stat(realInstalls); err != nil || !st.IsDir() {
		return nil
	}
	miseBin := w.miseBin
	if miseBin == "" {
		miseBin, err = exec.LookPath("mise")
		if err != nil {
			return nil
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

	rootEntries := w.probeMiseDir(probeCtx, miseBin, projDir, buildDir, tmpDir, realInstalls, env)
	rootTools := make(map[string]bool, len(rootEntries))
	var out []string
	seen := make(map[string]bool, len(rootEntries))
	addPath := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, e := range rootEntries {
		rootTools[e.tool] = true
		addPath(e.path)
	}

	// Probe direct subdirectories that carry a mise or idiomatic version file
	// (for layouts like web/package.json next to a root go.mod). Tools already
	// selected at root win; tools with differing versions across subdirectories
	// are left off root PATH so neither shadows the other.
	subdirs := listMiseSubdirs(buildDir, maxMiseSubdirs)
	subOrder := make([]string, 0)
	subChoices := make(map[string]*miseSubChoice)
	for _, sub := range subdirs {
		if probeCtx.Err() != nil {
			break
		}
		entries := w.probeMiseDir(probeCtx, miseBin, projDir, sub, tmpDir, realInstalls, env)
		for _, e := range entries {
			if rootTools[e.tool] {
				continue
			}
			ch, ok := subChoices[e.tool]
			if !ok {
				subOrder = append(subOrder, e.tool)
				subChoices[e.tool] = &miseSubChoice{version: e.version, paths: []string{e.path}}
				continue
			}
			if ch.conflict {
				continue
			}
			if ch.version != e.version {
				ch.conflict = true
				ch.paths = nil
				continue
			}
			ch.paths = append(ch.paths, e.path)
		}
	}
	for _, tool := range subOrder {
		ch := subChoices[tool]
		if ch.conflict {
			continue
		}
		for _, p := range ch.paths {
			addPath(p)
		}
	}
	return out
}

func (w *Worker) probeMiseDir(ctx context.Context, miseBin, projDir, targetDir, tmpDir, realInstalls string, env []string) []miseBinEntry {
	var cmd *exec.Cmd
	if w.unconfined {
		cmd = exec.Command(miseBin, "bin-paths")
	} else {
		if w.execHelper == "" {
			return nil
		}
		cmd = exec.Command(w.execHelper, "build-exec", "--project-dir", projDir, "--tmp-dir", tmpDir, "--", miseBin, "bin-paths")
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
		return nil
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
	if err != nil {
		return nil
	}
	return parseMiseBinPaths(stdout.String(), realInstalls)
}

func parseMiseBinPaths(raw, realInstalls string) []miseBinEntry {
	var out []miseBinEntry
	for _, line := range strings.Split(raw, "\n") {
		p := strings.TrimSuffix(line, "\r")
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			continue
		}
		if strings.ContainsAny(p, ":\x00") {
			continue
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		st, err := os.Stat(real)
		if err != nil || !st.IsDir() {
			continue
		}
		rel, err := filepath.Rel(realInstalls, real)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		parts := strings.SplitN(rel, string(filepath.Separator), 3)
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			continue
		}
		out = append(out, miseBinEntry{tool: parts[0], version: parts[1], path: p})
	}
	return out
}

func listMiseSubdirs(buildDir string, maxDirs int) []string {
	entries, err := os.ReadDir(buildDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || miseSkipDirs[name] {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		full := filepath.Join(buildDir, name)
		if hasMiseConfigFile(full) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) > maxDirs {
		names = names[:maxDirs]
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = filepath.Join(buildDir, n)
	}
	return out
}

func hasMiseConfigFile(dir string) bool {
	for _, name := range miseConfigFiles {
		st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name)))
		if err == nil && st.Mode()&os.ModeSymlink == 0 && st.Mode().IsRegular() {
			return true
		}
	}
	return false
}

type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.limit > 0 && c.buf.Len() < c.limit {
		remain := c.limit - c.buf.Len()
		if len(p) > remain {
			_, _ = c.buf.Write(p[:remain])
		} else {
			_, _ = c.buf.Write(p)
		}
	}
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

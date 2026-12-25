package program

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type wallContextKey int

const (
	wallRunnerDirKey wallContextKey = iota + 1
	wallProbeKey
)

// WithWallRunnerDir attaches KURA_RUNNER_DIR to ctx so Check can hide it inside bwrap.
func WithWallRunnerDir(ctx context.Context, dir string) context.Context {
	if strings.TrimSpace(dir) == "" {
		return ctx
	}
	return context.WithValue(ctx, wallRunnerDirKey, filepath.Clean(dir))
}

func runnerDirFromContext(ctx context.Context) string {
	if ctx != nil {
		if v, ok := ctx.Value(wallRunnerDirKey).(string); ok && v != "" {
			return v
		}
	}
	if env := strings.TrimSpace(os.Getenv("KURA_RUNNER_DIR")); env != "" && filepath.IsAbs(env) {
		return filepath.Clean(env)
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		cand := filepath.Join(cfgDir, "kura", "runner")
		if _, err := os.Lstat(cand); err == nil {
			return cand
		}
	}
	return ""
}

// WithWallProbe attaches a cached SandboxProbe to ctx so Check reuses one probe.
func WithWallProbe(ctx context.Context, probe SandboxProbe) context.Context {
	return context.WithValue(ctx, wallProbeKey, probe)
}

func probeFromContext(ctx context.Context) (SandboxProbe, bool) {
	if ctx == nil {
		return SandboxProbe{}, false
	}
	p, ok := ctx.Value(wallProbeKey).(SandboxProbe)
	return p, ok && p.Checked
}

var safeSessionIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
var unsafeSessionCharRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// SessionProjectID returns a path-safe project identifier for session isolation.
// It prefers the immutable project ID and falls back to the project key for older servers.
func SessionProjectID(projectID, projectKey string) string {
	id := strings.TrimSpace(projectID)
	if id != "" && id != "." && id != ".." && safeSessionIDRe.MatchString(id) {
		return id
	}
	key := strings.TrimSpace(projectKey)
	if key == "" {
		return ""
	}
	key = strings.Trim(unsafeSessionCharRe.ReplaceAllString(key, "_"), "._-")
	if key == "" {
		return ""
	}
	if len(key) > 120 {
		key = key[:120]
	}
	return "key-" + key
}

// ProgramSlug returns the directory name used under state/sessions/<project>/.
func ProgramSlug(name string) string {
	switch name {
	case ClaudeCode:
		return "claude"
	case Codex:
		return "codex"
	case Antigravity:
		return "antigravity"
	case OpenCode:
		return "opencode"
	default:
		return ""
	}
}

// WallMount describes one bind mount applied inside the outer bubblewrap wall.
type WallMount struct {
	Src      string
	Dst      string
	ReadOnly bool
}

// WallSpec describes the inputs used to build the outer bubblewrap wall for one launch.
type WallSpec struct {
	Program        string
	RunnerDir      string
	ProjectID      string
	WorkDir        string
	JobDir         string
	BareRepoDir    string
	Binary         string
	ReadOnlyFiles  []string
	ReadWriteFiles []string
	Env            []string
	CheckOnly      bool
}

// WallConfig holds the resolved, existing paths fed into the pure BuildWallArgs function.
type WallConfig struct {
	RunnerDirs    []string
	TmpDir        string
	VarTmpDir     string
	CoverVarTmp   bool
	HomeDst       string
	HomeSrc       string // Empty means mount an empty tmpfs at HomeDst (CheckOnly).
	CoverDirs     []string
	CoverFiles    []string
	BindRODirs    []string
	BindROFiles   []string
	BindOwnDirs   []string
	SessionMounts []WallMount
	OwnROMounts   []WallMount
	BindRWDirs    []string
	BindRWFiles   []string
	Chdir         string
	InfoFD        int
	Command       string
	Args          []string
}

// BuildWallArgs builds the bubblewrap argument vector for one sandboxed program launch.
// Root is mounted read-only; only the private home, the job temp dir, the working copy,
// explicitly bound job sockets/files, and the running program's own writable state remain
// writable. BuildWallArgs performs no filesystem calls.
func BuildWallArgs(cfg WallConfig) []string {
	args := []string{
		"--unshare-user",
		"--unshare-pid",
		"--unshare-ipc",
		"--ro-bind", "/", "/",
	}
	if cfg.TmpDir != "" {
		args = append(args, "--bind", cfg.TmpDir, "/tmp")
	} else {
		args = append(args, "--perms", "1777", "--tmpfs", "/tmp")
	}
	if cfg.VarTmpDir != "" {
		args = append(args, "--bind", cfg.VarTmpDir, "/var/tmp")
	} else if cfg.CoverVarTmp {
		args = append(args, "--perms", "1777", "--tmpfs", "/var/tmp")
	}
	if cfg.HomeDst != "" {
		if cfg.HomeSrc != "" {
			args = append(args, "--bind", cfg.HomeSrc, cfg.HomeDst)
		} else {
			args = append(args, "--perms", "0700", "--tmpfs", cfg.HomeDst)
		}
	}
	for _, d := range cfg.RunnerDirs {
		args = append(args, "--tmpfs", d)
	}
	for _, d := range cfg.CoverDirs {
		args = append(args, "--tmpfs", d)
	}
	for _, f := range cfg.CoverFiles {
		args = append(args, "--ro-bind", "/dev/null", f)
	}
	for _, d := range cfg.BindRODirs {
		args = append(args, "--ro-bind", d, d)
	}
	for _, f := range cfg.BindROFiles {
		args = append(args, "--ro-bind", f, f)
	}
	for _, d := range cfg.BindOwnDirs {
		args = append(args, "--bind", d, d)
	}
	for _, m := range cfg.SessionMounts {
		flag := "--bind"
		if m.ReadOnly {
			flag = "--ro-bind"
		}
		args = append(args, flag, m.Src, m.Dst)
	}
	for _, m := range cfg.OwnROMounts {
		args = append(args, "--ro-bind", m.Src, m.Dst)
	}
	for _, d := range cfg.BindRWDirs {
		args = append(args, "--bind", d, d)
	}
	for _, f := range cfg.BindRWFiles {
		args = append(args, "--bind", f, f)
	}
	args = append(args,
		"--dev-bind", "/dev", "/dev",
		"--proc", "/proc",
		"--die-with-parent",
	)
	if cfg.Chdir != "" {
		args = append(args, "--chdir", cfg.Chdir)
	}
	if cfg.InfoFD > 0 {
		args = append(args, "--info-fd", strconv.Itoa(cfg.InfoFD))
	}
	args = append(args, "--", cfg.Command)
	args = append(args, cfg.Args...)
	return args
}

// SecretEntry describes one host credential path to hide from agent programs.
type SecretEntry struct {
	Path  string
	IsDir bool
}

// SecretEntries is the single list of host credential folders and files hidden on bare
// Linux machines (via bubblewrap for paths outside the private home) and in Claude Code
// deny rules (on Linux and macOS).
func SecretEntries(home string, env []string) []SecretEntry {
	home = strings.TrimSpace(home)
	if home == "" || !filepath.IsAbs(home) {
		return nil
	}
	home = filepath.Clean(home)
	xdgCfg := absEnvOrDefault(env, "XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	xdgData := absEnvOrDefault(env, "XDG_DATA_HOME", filepath.Join(home, ".local", "share"))

	out := []SecretEntry{
		{filepath.Join(home, ".ssh"), true},
		{filepath.Join(home, ".gnupg"), true},
		{filepath.Join(home, ".aws"), true},
		{filepath.Join(home, ".azure"), true},
		{filepath.Join(home, ".config", "gcloud"), true},
		{filepath.Join(home, ".config", "gh"), true},
		{filepath.Join(home, ".kube"), true},
		{filepath.Join(home, ".docker"), true},
		{filepath.Join(home, ".netrc"), false},
		{filepath.Join(home, ".git-credentials"), false},
		{filepath.Join(home, ".password-store"), true},
		// Browser profiles (Linux and macOS).
		{filepath.Join(home, ".mozilla"), true},
		{filepath.Join(home, ".config", "google-chrome"), true},
		{filepath.Join(home, ".config", "chromium"), true},
		{filepath.Join(home, ".config", "BraveSoftware"), true},
		{filepath.Join(home, ".config", "microsoft-edge"), true},
		{filepath.Join(home, ".config", "vivaldi"), true},
		{filepath.Join(home, ".config", "opera"), true},
		{filepath.Join(home, "Library", "Application Support", "Google", "Chrome"), true},
		{filepath.Join(home, "Library", "Application Support", "Chromium"), true},
		{filepath.Join(home, "Library", "Application Support", "BraveSoftware"), true},
		{filepath.Join(home, "Library", "Application Support", "Firefox"), true},
		{filepath.Join(home, "Library", "Application Support", "Microsoft Edge"), true},
		{filepath.Join(home, "Library", "Safari"), true},
		// Keyrings (Linux and macOS).
		{filepath.Join(home, ".local", "share", "keyrings"), true},
		{filepath.Join(home, ".gnome2", "keyrings"), true},
		{filepath.Join(home, "Library", "Keychains"), true},
	}
	if xdgCfg != filepath.Join(home, ".config") {
		for _, sub := range []string{"gcloud", "gh", "google-chrome", "chromium", "BraveSoftware", "microsoft-edge", "vivaldi", "opera"} {
			out = append(out, SecretEntry{filepath.Join(xdgCfg, sub), true})
		}
	}
	if xdgData != filepath.Join(home, ".local", "share") {
		out = append(out, SecretEntry{filepath.Join(xdgData, "keyrings"), true})
	}
	return dedupeSecretEntries(out)
}

// ProgramEntries returns the sign-in and config paths belonging to progName.
func ProgramEntries(progName, home string, env []string) []SecretEntry {
	home = strings.TrimSpace(home)
	if home == "" || !filepath.IsAbs(home) {
		return nil
	}
	home = filepath.Clean(home)
	var out []SecretEntry
	switch progName {
	case ClaudeCode:
		if d := envValue(env, "CLAUDE_CONFIG_DIR"); filepath.IsAbs(d) {
			out = append(out, SecretEntry{filepath.Clean(d), true})
		}
		out = append(out,
			SecretEntry{filepath.Join(home, ".claude"), true},
			SecretEntry{filepath.Join(home, ".claude.json"), false},
			SecretEntry{filepath.Join(home, ".claude.json.backup"), false},
		)
	case Codex:
		if d := envValue(env, "CODEX_HOME"); filepath.IsAbs(d) {
			out = append(out, SecretEntry{filepath.Clean(d), true})
		}
		out = append(out, SecretEntry{filepath.Join(home, ".codex"), true})
	case OpenCode:
		xdgData := absEnvOrDefault(env, "XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
		xdgState := absEnvOrDefault(env, "XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
		xdgCfg := absEnvOrDefault(env, "XDG_CONFIG_HOME", filepath.Join(home, ".config"))
		xdgCache := absEnvOrDefault(env, "XDG_CACHE_HOME", filepath.Join(home, ".cache"))
		out = append(out,
			SecretEntry{filepath.Join(xdgData, "opencode"), true},
			SecretEntry{filepath.Join(xdgState, "opencode"), true},
			SecretEntry{filepath.Join(xdgCfg, "opencode"), true},
			SecretEntry{filepath.Join(xdgCache, "opencode"), true},
			SecretEntry{filepath.Join(home, ".local", "share", "opencode"), true},
			SecretEntry{filepath.Join(home, ".local", "state", "opencode"), true},
			SecretEntry{filepath.Join(home, ".config", "opencode"), true},
			SecretEntry{filepath.Join(home, ".cache", "opencode"), true},
			SecretEntry{filepath.Join(home, ".opencode"), true},
		)
		if db := os.Getenv("OPENCODE_DB"); filepath.IsAbs(db) {
			db = filepath.Clean(db)
			out = append(out,
				SecretEntry{db, false},
				SecretEntry{db + "-wal", false},
				SecretEntry{db + "-shm", false},
			)
		}
		if d := os.Getenv("OPENCODE_DATA_DIR"); filepath.IsAbs(d) {
			out = append(out, SecretEntry{filepath.Clean(d), true})
		}
	case Antigravity:
		out = append(out,
			SecretEntry{filepath.Join(home, ".gemini"), true},
			SecretEntry{filepath.Join(home, ".config", "antigravity"), true},
		)
	}
	return dedupeSecretEntries(out)
}

// OtherProgramEntries returns the sign-in and config paths of the three programs other than progName.
func OtherProgramEntries(progName, home string, env []string) []SecretEntry {
	var out []SecretEntry
	for _, p := range []string{ClaudeCode, Codex, OpenCode, Antigravity} {
		if p == progName {
			continue
		}
		out = append(out, ProgramEntries(p, home, env)...)
	}
	return dedupeSecretEntries(out)
}

// PrepareWall resolves symlinks, prepares the private per-project home (or empty tmpfs
// for CheckOnly), isolates session folders and locks executable/config paths read-only,
// and returns the WallConfig, updated env (TMPDIR=/tmp), and optional cleanup hook.
func PrepareWall(spec WallSpec, command string, args []string) (WallConfig, []string, error) {
	cfg, env, _, err := prepareWallWithCleanup(spec, command, args)
	return cfg, env, err
}

func prepareWallWithCleanup(spec WallSpec, command string, args []string) (WallConfig, []string, func(), error) {
	env := slices.Clone(spec.Env)
	home := envValue(env, "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	var cleanups []func()
	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	fail := func(err error) (WallConfig, []string, func(), error) {
		cleanup()
		return WallConfig{}, nil, nil, err
	}

	cfg := WallConfig{
		Command: command,
		Args:    args,
		Chdir:   spec.WorkDir,
	}

	// Track covered roots so we know which paths must be bound back in.
	var coveredRoots []string
	var runnerRoots []string
	if spec.RunnerDir != "" {
		rClean := filepath.Clean(spec.RunnerDir)
		if st, err := os.Lstat(rClean); err == nil {
			realR := evalSymlinksOrSelf(rClean)
			if rst, err := os.Stat(realR); err == nil && rst.IsDir() {
				_ = st
				cfg.RunnerDirs = appendUnique(cfg.RunnerDirs, realR)
				runnerRoots = appendUnique(runnerRoots, realR)
				coveredRoots = appendUnique(coveredRoots, rClean, realR)
			}
		}
	}

	// Isolate /tmp with a per-job directory on disk when JobDir is available,
	// avoiding RAM tmpfs pressure and keeping compiled binaries executable.
	coveredRoots = appendUnique(coveredRoots, "/tmp", evalSymlinksOrSelf("/tmp"))
	if spec.JobDir != "" && !spec.CheckOnly {
		jobTmp := filepath.Join(spec.JobDir, "tmp")
		if err := os.MkdirAll(jobTmp, 0o700); err != nil {
			return fail(fmt.Errorf("create job tmp dir: %w", err))
		}
		_ = os.Chmod(jobTmp, 0o1777)
		cfg.TmpDir = evalSymlinksOrSelf(jobTmp)
	}
	env = mergeEnv(env, []string{"TMPDIR=/tmp"})

	if vtSt, err := os.Lstat("/var/tmp"); err == nil && vtSt.Mode()&os.ModeSymlink == 0 && vtSt.IsDir() {
		coveredRoots = appendUnique(coveredRoots, "/var/tmp", evalSymlinksOrSelf("/var/tmp"))
		if spec.JobDir != "" && !spec.CheckOnly {
			jobVarTmp := filepath.Join(spec.JobDir, "vartmp")
			if err := os.MkdirAll(jobVarTmp, 0o700); err != nil {
				return fail(fmt.Errorf("create job var/tmp dir: %w", err))
			}
			_ = os.Chmod(jobVarTmp, 0o1777)
			cfg.VarTmpDir = evalSymlinksOrSelf(jobVarTmp)
		} else {
			cfg.CoverVarTmp = true
		}
	}

	// Private per-project home (or empty tmpfs home on CheckOnly). HOME keeps its value.
	realHome := ""
	var homeRoots []string
	if home != "" && filepath.IsAbs(home) {
		if r, isDir, ok := resolveExisting(home); ok && isDir && r != "/" {
			realHome = r
			homeRoots = appendUnique(homeRoots, filepath.Clean(home), realHome)
			coveredRoots = appendUnique(coveredRoots, filepath.Clean(home), realHome)
			cfg.HomeDst = realHome
			if !spec.CheckOnly && spec.RunnerDir != "" && spec.ProjectID != "" {
				privHome := filepath.Join(spec.RunnerDir, "state", "sessions", spec.ProjectID, "home")
				if err := os.MkdirAll(privHome, 0o700); err != nil {
					return fail(fmt.Errorf("create private home: %w", err))
				}
				now := time.Now()
				_ = os.Chtimes(privHome, now, now)
				cfg.HomeSrc = evalSymlinksOrSelf(privHome)
			}
		}
	}

	// Writable program config dirs (never locked or hidden by cover lists).
	ownRWDirs := programWritableDirs(spec.Program, home, env)
	var ownRoots []string
	for _, d := range ownRWDirs {
		ownRoots = appendUnique(ownRoots, filepath.Clean(d), evalSymlinksOrSelf(d))
	}
	if spec.Program == ClaudeCode && home != "" {
		cj := filepath.Join(filepath.Clean(home), ".claude.json")
		ownRoots = appendUnique(ownRoots, cj, evalSymlinksOrSelf(cj))
	}

	// Paths that must remain accessible (never covered by secret/other-program rules).
	var keepPaths []string
	for _, p := range []string{spec.WorkDir, spec.BareRepoDir, command} {
		if p != "" {
			keepPaths = appendUnique(keepPaths, filepath.Clean(p), evalSymlinksOrSelf(p))
		}
	}
	for _, f := range spec.ReadOnlyFiles {
		if f != "" {
			keepPaths = appendUnique(keepPaths, filepath.Clean(f), evalSymlinksOrSelf(f))
		}
	}
	for _, f := range spec.ReadWriteFiles {
		if f != "" {
			keepPaths = appendUnique(keepPaths, filepath.Clean(f), evalSymlinksOrSelf(f))
		}
	}

	// With a private home mounted over realHome, only paths outside realHome need covering.
	var toCover []SecretEntry
	toCover = append(toCover, SecretEntries(home, env)...)
	toCover = append(toCover, OtherProgramEntries(spec.Program, home, env)...)
	for _, entry := range toCover {
		realP, isDir, ok := resolveExisting(entry.Path)
		if !ok {
			continue
		}
		if realP == "/" || realP == "" || (realHome != "" && realP == realHome) {
			continue
		}
		if realHome != "" && pathUnderAny(realP, []string{realHome}) {
			continue
		}
		if pathUnderAny(realP, runnerRoots) {
			continue
		}
		if overlapsOwnOrKeep(realP, ownRoots, keepPaths) {
			continue
		}
		if isDir {
			cfg.CoverDirs = appendUnique(cfg.CoverDirs, realP)
		} else {
			cfg.CoverFiles = appendUnique(cfg.CoverFiles, realP)
		}
	}

	// Bind read-only program runtime directories inside realHome (or covered roots).
	if home != "" {
		runtimeDirs := []string{
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".local", "lib"),
			filepath.Join(home, ".local", "share", "kura-runner"),
			filepath.Join(home, ".local", "share", "claude"),
			filepath.Join(home, ".local", "share", "mise"),
		}
		for _, d := range runtimeDirs {
			if realP, isDir, ok := resolveExisting(d); ok && isDir && !pathUnderAny(realP, runnerRoots) && pathUnderAny(realP, coveredRoots) {
				cfg.BindRODirs = appendUnique(cfg.BindRODirs, realP)
			}
		}
	}
	if spec.BareRepoDir != "" {
		if realP, isDir, ok := resolveExisting(spec.BareRepoDir); ok && isDir && pathUnderAny(realP, coveredRoots) {
			cfg.BindRODirs = appendUnique(cfg.BindRODirs, realP)
		}
	}

	// Bind read-only executable binary, symlink target, and single needed read-only job files.
	roFiles := append([]string{command}, spec.ReadOnlyFiles...)
	for _, f := range roFiles {
		if f == "" {
			continue
		}
		if realP, isDir, ok := resolveExisting(f); ok && !isDir && pathUnderAny(realP, coveredRoots) && !pathUnderAny(realP, cfg.BindRODirs) {
			cfg.BindROFiles = appendUnique(cfg.BindROFiles, realP)
		}
		if filepath.IsAbs(f) {
			cf := filepath.Clean(f)
			if st, err := os.Lstat(cf); err == nil && st.Mode()&os.ModeSymlink != 0 {
				parentReal := evalSymlinksOrSelf(filepath.Dir(cf))
				dstLink := filepath.Join(parentReal, filepath.Base(cf))
				if pathUnderAny(parentReal, coveredRoots) && !pathUnderAny(parentReal, cfg.BindRODirs) && !pathUnderAny(parentReal, runnerRoots) {
					cfg.BindROFiles = appendUnique(cfg.BindROFiles, dstLink)
				}
			}
		}
	}

	// Bind the running program's own sign-in/state dir(s) read-write (works for both
	// paths inside HOME and XDG/CLAUDE_CONFIG_DIR/CODEX_HOME outside HOME).
	for _, d := range ownRWDirs {
		realP, isDir, ok := resolveExisting(d)
		if !ok || !isDir || pathUnderAny(realP, runnerRoots) {
			continue
		}
		cfg.BindOwnDirs = appendUnique(cfg.BindOwnDirs, realP)
	}

	// Per-project session transcripts/history inside the shared program folder.
	if !spec.CheckOnly && spec.RunnerDir != "" && spec.ProjectID != "" {
		mounts, err := prepareSessionMounts(spec.Program, spec.RunnerDir, spec.ProjectID, home, env)
		if err != nil {
			return fail(err)
		}
		cfg.SessionMounts = append(cfg.SessionMounts, mounts...)
	}

	// Seed per-project ~/.claude.json from the real file on each start; never write back.
	if spec.Program == ClaudeCode && realHome != "" {
		realCJ := filepath.Join(realHome, ".claude.json")
		if spec.CheckOnly {
			if st, err := os.Stat(realCJ); err == nil && !st.IsDir() {
				tmpDir, err := os.MkdirTemp("", "kura-claude-json-*")
				if err != nil {
					return fail(err)
				}
				cleanups = append(cleanups, func() { _ = os.RemoveAll(tmpDir) })
				dst := filepath.Join(tmpDir, ".claude.json")
				if err := copyFilePrivate(realCJ, dst); err != nil {
					return fail(err)
				}
				cfg.SessionMounts = append(cfg.SessionMounts, WallMount{Src: evalSymlinksOrSelf(dst), Dst: realCJ})
			}
		} else if cfg.HomeSrc != "" {
			if st, err := os.Stat(realCJ); err == nil && !st.IsDir() {
				if err := copyFilePrivate(realCJ, filepath.Join(cfg.HomeSrc, ".claude.json")); err != nil {
					return fail(err)
				}
			}
		}
	}
	// If CLAUDE_CONFIG_DIR holds its own .claude.json, keep a per-project copy too.
	if spec.Program == ClaudeCode {
		if cd := envValue(env, "CLAUDE_CONFIG_DIR"); filepath.IsAbs(cd) {
			realCD := evalSymlinksOrSelf(cd)
			realCfgCJ := filepath.Join(realCD, ".claude.json")
			if st, err := os.Stat(realCfgCJ); err == nil && !st.IsDir() {
				if spec.CheckOnly {
					tmpDir, err := os.MkdirTemp("", "kura-claude-cfgjson-*")
					if err != nil {
						return fail(err)
					}
					cleanups = append(cleanups, func() { _ = os.RemoveAll(tmpDir) })
					dst := filepath.Join(tmpDir, ".claude.json")
					if err := copyFilePrivate(realCfgCJ, dst); err != nil {
						return fail(err)
					}
					cfg.SessionMounts = append(cfg.SessionMounts, WallMount{Src: evalSymlinksOrSelf(dst), Dst: realCfgCJ})
				} else if spec.RunnerDir != "" && spec.ProjectID != "" {
					dst := filepath.Join(spec.RunnerDir, "state", "sessions", spec.ProjectID, "claude", ".claude.json")
					if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
						return fail(err)
					}
					if err := copyFilePrivate(realCfgCJ, dst); err != nil {
						return fail(err)
					}
					cfg.SessionMounts = append(cfg.SessionMounts, WallMount{Src: evalSymlinksOrSelf(dst), Dst: realCfgCJ})
				}
			}
		}
	}

	// Lock executable/config/hook/skill/plugin/rule/instruction paths read-only.
	// Missing paths inside the program's own existing dir are created empty first
	// so an agent cannot create them.
	roMounts, err := prepareOwnROMounts(spec.Program, home, env, realHome, runnerRoots)
	if err != nil {
		return fail(err)
	}
	cfg.OwnROMounts = roMounts

	// Bind back the job's working copy and read-write single files/sockets.
	if spec.WorkDir != "" {
		if realP, isDir, ok := resolveExisting(spec.WorkDir); ok && isDir && pathUnderAny(realP, coveredRoots) {
			cfg.BindRWDirs = appendUnique(cfg.BindRWDirs, realP)
		}
	}
	for _, f := range spec.ReadWriteFiles {
		if f == "" {
			continue
		}
		if realP, isDir, ok := resolveExisting(f); ok && !isDir && pathUnderAny(realP, coveredRoots) {
			cfg.BindRWFiles = appendUnique(cfg.BindRWFiles, realP)
		}
	}

	_ = homeRoots
	return cfg, env, cleanup, nil
}

// programWritableDirs returns the program's own sign-in/state parent directories that
// must stay writable so token refreshes by rename persist on the shared home.
// For OpenCode, ~/.config/opencode and ~/.opencode are intentionally excluded here and
// mounted read-only by prepareOwnROMounts.
func programWritableDirs(progName, home string, env []string) []string {
	var out []string
	switch progName {
	case ClaudeCode:
		if d := envValue(env, "CLAUDE_CONFIG_DIR"); filepath.IsAbs(d) {
			out = appendUnique(out, filepath.Clean(d))
		}
		if home != "" {
			out = appendUnique(out, filepath.Join(filepath.Clean(home), ".claude"))
		}
	case Codex:
		if d := envValue(env, "CODEX_HOME"); filepath.IsAbs(d) {
			out = appendUnique(out, filepath.Clean(d))
		}
		if home != "" {
			out = appendUnique(out, filepath.Join(filepath.Clean(home), ".codex"))
		}
	case OpenCode:
		xdgData := absEnvOrDefault(env, "XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
		xdgState := absEnvOrDefault(env, "XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
		if xdgData != "" {
			out = appendUnique(out, filepath.Join(xdgData, "opencode"))
		}
		if xdgState != "" {
			out = appendUnique(out, filepath.Join(xdgState, "opencode"))
		}
		if home != "" {
			out = appendUnique(out,
				filepath.Join(filepath.Clean(home), ".local", "share", "opencode"),
				filepath.Join(filepath.Clean(home), ".local", "state", "opencode"),
			)
		}
	case Antigravity:
		if home != "" {
			out = appendUnique(out, filepath.Join(filepath.Clean(home), ".gemini"))
		}
	}
	return out
}

// prepareOwnROMounts creates missing executable/config stubs inside the program's own
// existing config directory and returns --ro-bind mounts so an agent cannot modify or
// create config, hooks, plugins, skills, rules, commands, or instruction files.
func prepareOwnROMounts(progName, home string, env []string, realHome string, runnerRoots []string) ([]WallMount, error) {
	var mounts []WallMount
	seen := map[string]bool{}
	addRO := func(p string) {
		rp := evalSymlinksOrSelf(p)
		if rp == "" || rp == "/" || seen[rp] || pathUnderAny(rp, runnerRoots) {
			return
		}
		seen[rp] = true
		mounts = append(mounts, WallMount{Src: rp, Dst: rp, ReadOnly: true})
	}
	ensureROFile := func(path, defaultContent string) error {
		parent := filepath.Dir(path)
		if st, err := os.Stat(parent); err != nil || !st.IsDir() {
			return nil
		}
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			if err := writeFilePrivate(path, []byte(defaultContent)); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if rp, _, ok := resolveExisting(path); ok {
			addRO(rp)
		}
		return nil
	}
	ensureRODir := func(path string) error {
		parent := filepath.Dir(path)
		if st, err := os.Stat(parent); err != nil || !st.IsDir() {
			return nil
		}
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			if err := os.Mkdir(path, 0o700); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if rp, isDir, ok := resolveExisting(path); ok && isDir {
			addRO(rp)
		}
		return nil
	}

	switch progName {
	case ClaudeCode:
		var dirs []string
		if cd := envValue(env, "CLAUDE_CONFIG_DIR"); filepath.IsAbs(cd) {
			dirs = appendUnique(dirs, evalSymlinksOrSelf(cd))
		}
		if realHome != "" {
			dirs = appendUnique(dirs, filepath.Join(realHome, ".claude"))
		}
		for _, cfgDir := range dirs {
			if st, err := os.Stat(cfgDir); err != nil || !st.IsDir() {
				continue
			}
			for _, f := range []struct{ name, content string }{
				{"settings.json", "{}\n"},
				{"settings.local.json", "{}\n"},
				{".mcp.json", "{}\n"},
				{"keybindings.json", "{}\n"},
				{"CLAUDE.md", ""},
				{"CLAUDE.local.md", ""},
			} {
				if err := ensureROFile(filepath.Join(cfgDir, f.name), f.content); err != nil {
					return nil, err
				}
			}
			for _, d := range []string{"skills", "commands", "agents", "plugins", "hooks", "output-styles", "rules"} {
				if err := ensureRODir(filepath.Join(cfgDir, d)); err != nil {
					return nil, err
				}
			}
		}

	case Codex:
		var dirs []string
		if cd := envValue(env, "CODEX_HOME"); filepath.IsAbs(cd) {
			dirs = appendUnique(dirs, evalSymlinksOrSelf(cd))
		}
		if realHome != "" {
			dirs = appendUnique(dirs, filepath.Join(realHome, ".codex"))
		}
		for _, codexDir := range dirs {
			if st, err := os.Stat(codexDir); err != nil || !st.IsDir() {
				continue
			}
			for _, f := range []struct{ name, content string }{
				{"config.toml", ""},
				{"AGENTS.md", ""},
				{"AGENTS.override.md", ""},
				{"hooks.json", "{}\n"},
				{"requirements.toml", ""},
				{"managed_config.toml", ""},
			} {
				if err := ensureROFile(filepath.Join(codexDir, f.name), f.content); err != nil {
					return nil, err
				}
			}
			for _, d := range []string{"rules", "skills", "prompts", "plugins", "managed"} {
				if err := ensureRODir(filepath.Join(codexDir, d)); err != nil {
					return nil, err
				}
			}
		}

	case OpenCode:
		// Whole ~/.config/opencode and ~/.opencode stay read-only. Create them empty
		// when OpenCode's data dir exists so an agent cannot create config or plugins.
		xdgData := absEnvOrDefault(env, "XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
		xdgCfg := absEnvOrDefault(env, "XDG_CONFIG_HOME", filepath.Join(home, ".config"))
		hasData := false
		for _, d := range []string{
			filepath.Join(xdgData, "opencode"),
			filepath.Join(home, ".local", "share", "opencode"),
		} {
			if d != "" {
				if st, err := os.Stat(d); err == nil && st.IsDir() {
					hasData = true
					// Lock opencode's bin subdir read-only if present.
					binSub := filepath.Join(d, "bin")
					if bst, err := os.Stat(binSub); err == nil && bst.IsDir() {
						addRO(binSub)
					}
				}
			}
		}
		var roWhole []string
		if xdgCfg != "" {
			roWhole = appendUnique(roWhole, filepath.Join(xdgCfg, "opencode"))
		}
		if realHome != "" {
			roWhole = appendUnique(roWhole,
				filepath.Join(realHome, ".config", "opencode"),
				filepath.Join(realHome, ".opencode"),
			)
		}
		for _, d := range roWhole {
			// Outside realHome the root is already read-only, so only create missing empty
			// stubs under realHome (where the private home would otherwise let the agent create them).
			if _, err := os.Lstat(d); os.IsNotExist(err) && hasData && realHome != "" && pathUnderAny(d, []string{realHome}) {
				if err := os.MkdirAll(d, 0o700); err != nil {
					return nil, err
				}
			}
			if rp, isDir, ok := resolveExisting(d); ok && isDir {
				addRO(rp)
			}
		}

	case Antigravity:
		if realHome == "" {
			return nil, nil
		}
		gemDir := filepath.Join(realHome, ".gemini")
		if st, err := os.Stat(gemDir); err != nil || !st.IsDir() {
			return nil, nil
		}
		for _, f := range []struct{ name, content string }{
			{"GEMINI.md", ""},
			{"AGENTS.md", ""},
			{"settings.json", "{}\n"},
			{"trustedFolders.json", "{}\n"},
		} {
			if err := ensureROFile(filepath.Join(gemDir, f.name), f.content); err != nil {
				return nil, err
			}
		}
		for _, d := range []string{"skills", "plugins", "extensions", "policies", "hooks", "commands"} {
			if err := ensureRODir(filepath.Join(gemDir, d)); err != nil {
				return nil, err
			}
		}
		cfgDir := filepath.Join(gemDir, "config")
		if err := ensureRODir(cfgDir); err == nil {
			// Ensure mcp_config.json and subdirs inside config/ before locking config/ itself ro.
			if err := ensureROFile(filepath.Join(cfgDir, "mcp_config.json"), "{}\n"); err != nil {
				return nil, err
			}
			for _, d := range []string{"skills", "plugins", "extensions", "policies"} {
				if err := ensureRODir(filepath.Join(cfgDir, d)); err != nil {
					return nil, err
				}
			}
		}
		for _, subroot := range []string{"antigravity-cli", "antigravity-acp", "antigravity", "antigravity-ide"} {
			root := filepath.Join(gemDir, subroot)
			if st, err := os.Stat(root); err != nil || !st.IsDir() {
				continue
			}
			for _, f := range []struct{ name, content string }{
				{"settings.json", "{}\n"},
				{"mcp_config.json", "{}\n"},
				{"trustedFolders.json", "{}\n"},
			} {
				if err := ensureROFile(filepath.Join(root, f.name), f.content); err != nil {
					return nil, err
				}
			}
			for _, d := range []string{"skills", "plugins", "extensions", "policies", "hooks", "updater"} {
				if err := ensureRODir(filepath.Join(root, d)); err != nil {
					return nil, err
				}
			}
		}
	}
	return mounts, nil
}

// prepareSessionMounts sets up <runnerDir>/state/sessions/<projectID>/<progSlug>/...
// and returns the bind mounts overlaying the shared program home paths.
// Sign-in files always stay on the shared home so token refreshes by rename persist.
func prepareSessionMounts(progName, runnerDir, projectID, home string, env []string) ([]WallMount, error) {
	slug := ProgramSlug(progName)
	if slug == "" || runnerDir == "" || projectID == "" {
		return nil, nil
	}
	base := filepath.Join(runnerDir, "state", "sessions", projectID, slug)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, fmt.Errorf("create session dir: %w", err)
	}
	now := time.Now()
	_ = os.Chtimes(base, now, now)

	var mounts []WallMount
	bindDir := func(srcName, dst string, createDst bool) error {
		dstParent := filepath.Dir(dst)
		if st, err := os.Stat(dstParent); err != nil || !st.IsDir() {
			return nil
		}
		if _, err := os.Stat(dst); err != nil {
			if !createDst || !os.IsNotExist(err) {
				return nil
			}
			if mkErr := os.Mkdir(dst, 0o700); mkErr != nil {
				return mkErr
			}
		}
		src := filepath.Join(base, srcName)
		if err := os.MkdirAll(src, 0o700); err != nil {
			return err
		}
		mounts = append(mounts, WallMount{Src: evalSymlinksOrSelf(src), Dst: evalSymlinksOrSelf(dst)})
		return nil
	}
	bindExistingFile := func(srcName, dst string) error {
		st, err := os.Stat(dst)
		if err != nil || st.IsDir() {
			return nil
		}
		src := filepath.Join(base, srcName)
		if err := os.MkdirAll(filepath.Dir(src), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(src, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return err
		}
		_ = f.Close()
		mounts = append(mounts, WallMount{Src: evalSymlinksOrSelf(src), Dst: evalSymlinksOrSelf(dst)})
		return nil
	}

	switch progName {
	case ClaudeCode:
		cfgDir := envValue(env, "CLAUDE_CONFIG_DIR")
		if !filepath.IsAbs(cfgDir) && home != "" {
			cfgDir = filepath.Join(home, ".claude")
		}
		if cfgDir == "" {
			return nil, nil
		}
		if st, err := os.Stat(cfgDir); err != nil || !st.IsDir() {
			return nil, nil
		}
		for _, sub := range []string{"projects", "todos", "file-history", "shell-snapshots", "session-env", "plans", "tasks", "debug", "paste-cache"} {
			if err := bindDir(sub, filepath.Join(cfgDir, sub), true); err != nil {
				return nil, err
			}
		}
		if err := bindDir("ide", filepath.Join(cfgDir, "ide"), false); err != nil {
			return nil, err
		}
		if err := bindExistingFile("history.jsonl", filepath.Join(cfgDir, "history.jsonl")); err != nil {
			return nil, err
		}

	case Codex:
		codexDir := envValue(env, "CODEX_HOME")
		if !filepath.IsAbs(codexDir) && home != "" {
			codexDir = filepath.Join(home, ".codex")
		}
		if codexDir == "" {
			return nil, nil
		}
		if st, err := os.Stat(codexDir); err != nil || !st.IsDir() {
			return nil, nil
		}
		for _, sub := range []string{"sessions", "archived_sessions", "log", "memories", "shell_snapshots"} {
			if err := bindDir(sub, filepath.Join(codexDir, sub), true); err != nil {
				return nil, err
			}
		}
		for _, name := range []string{"history.jsonl", "session_index.jsonl"} {
			if err := bindExistingFile(name, filepath.Join(codexDir, name)); err != nil {
				return nil, err
			}
		}
		if entries, err := os.ReadDir(codexDir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				n := e.Name()
				if isCodexSessionDB(n) {
					if err := bindExistingFile(n, filepath.Join(codexDir, n)); err != nil {
						return nil, err
					}
				}
			}
		}

	case OpenCode:
		// OpenCode v2 stores both credentials and sessions in opencode.db; do NOT replace
		// or copy opencode.db here so sign-in persists without copying credentials.
		xdgData := absEnvOrDefault(env, "XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
		xdgState := absEnvOrDefault(env, "XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
		if xdgData != "" {
			ocData := filepath.Join(xdgData, "opencode")
			if st, err := os.Stat(ocData); err == nil && st.IsDir() {
				for _, sub := range []string{"storage", "log", "repos"} {
					if err := bindDir(filepath.Join("data", sub), filepath.Join(ocData, sub), false); err != nil {
						return nil, err
					}
				}
			}
		}
		if xdgState != "" {
			ocState := filepath.Join(xdgState, "opencode")
			if err := bindDir("state", ocState, false); err != nil {
				return nil, err
			}
		}

	case Antigravity:
		if home == "" {
			return nil, nil
		}
		gemDir := filepath.Join(home, ".gemini")
		if st, err := os.Stat(gemDir); err != nil || !st.IsDir() {
			return nil, nil
		}
		for _, subroot := range []string{"antigravity-acp", "antigravity-cli", "antigravity", "antigravity-ide"} {
			root := filepath.Join(gemDir, subroot)
			if st, err := os.Stat(root); err != nil || !st.IsDir() {
				continue
			}
			for _, sub := range []string{"brain", "conversations"} {
				if err := bindDir(filepath.Join(subroot, sub), filepath.Join(root, sub), true); err != nil {
					return nil, err
				}
			}
			if err := bindExistingFile(filepath.Join(subroot, "history.jsonl"), filepath.Join(root, "history.jsonl")); err != nil {
				return nil, err
			}
		}
	}
	return mounts, nil
}

func isCodexSessionDB(name string) bool {
	for _, prefix := range []string{"state_", "thread_history_", "logs_", "goals_", "memories_", "queue_"} {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		for _, suffix := range []string{".sqlite", ".sqlite-wal", ".sqlite-shm", ".sqlite-journal"} {
			if strings.HasSuffix(name, suffix) {
				return true
			}
		}
	}
	return false
}

func copyFilePrivate(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Chmod(0o600); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// claudeDenyConfig returns sandbox.filesystem.denyRead, sandbox.filesystem.allowRead,
// and permissions.deny Read(...) rules for Claude Code on both Linux and macOS.
// permissions.deny never matches spec.Dir because deny rules override allow rules in Claude Code.
func claudeDenyConfig(spec Spec, home string, env []string, extraAllow []string) (denyRead, allowRead, permDeny []string) {
	addPath := func(dst *[]string, p string) {
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		c := filepath.Clean(p)
		if c == "/" {
			return
		}
		*dst = appendUnique(*dst, c)
		if r := evalSymlinksOrSelf(c); r != "" && r != "/" {
			*dst = appendUnique(*dst, r)
		}
	}
	addPermDeny := func(p string, isDir bool) {
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		c := filepath.Clean(p)
		if c == "/" {
			return
		}
		add := func(x string) {
			if isDir {
				permDeny = appendUnique(permDeny, "Read(/"+x+"/**)")
			} else {
				permDeny = appendUnique(permDeny, "Read(/"+x+")")
			}
		}
		add(c)
		if r := evalSymlinksOrSelf(c); r != "" && r != "/" && r != c {
			add(r)
		}
	}

	var workRoots []string
	if spec.Dir != "" {
		workRoots = appendUnique(workRoots, filepath.Clean(spec.Dir), evalSymlinksOrSelf(spec.Dir))
		addPath(&allowRead, spec.Dir)
	}
	if spec.BareRepoDir != "" {
		addPath(&allowRead, spec.BareRepoDir)
	}
	for _, p := range extraAllow {
		addPath(&allowRead, p)
	}

	if spec.RunnerDir != "" {
		addPath(&denyRead, spec.RunnerDir)
		// For permissions.deny, list runner internals and sibling copies so built-in
		// Read keeps working inside spec.Dir.
		addRunnerDeny := func(rDir string) {
			addPermDeny(filepath.Join(rDir, "runner.json"), false)
			addPermDeny(filepath.Join(rDir, "state"), true)
			addPermDeny(filepath.Join(rDir, "repos"), true)
			addPermDeny(filepath.Join(rDir, "sync"), true)
			jobsDir := filepath.Join(rDir, "jobs")
			if !pathUnderAny(spec.Dir, []string{jobsDir, evalSymlinksOrSelf(jobsDir)}) {
				addPermDeny(jobsDir, true)
			} else if entries, err := os.ReadDir(jobsDir); err == nil {
				for _, e := range entries {
					cand := filepath.Join(jobsDir, e.Name())
					if spec.JobDir != "" && samePath(cand, spec.JobDir) {
						continue
					}
					if overlapsKeep(evalSymlinksOrSelf(cand), workRoots) {
						continue
					}
					addPermDeny(cand, e.IsDir())
				}
			}
			workParent := filepath.Join(rDir, "work")
			if entries, err := os.ReadDir(workParent); err == nil {
				for _, e := range entries {
					cand := filepath.Join(workParent, e.Name())
					if overlapsKeep(evalSymlinksOrSelf(cand), workRoots) {
						continue
					}
					addPermDeny(cand, e.IsDir())
				}
			}
		}
		rClean := filepath.Clean(spec.RunnerDir)
		addRunnerDeny(rClean)
		if realR := evalSymlinksOrSelf(rClean); realR != "" && realR != rClean {
			addRunnerDeny(realR)
		}
	}

	ownEntries := ProgramEntries(ClaudeCode, home, env)
	var ownRoots []string
	for _, e := range ownEntries {
		ownRoots = appendUnique(ownRoots, filepath.Clean(e.Path), evalSymlinksOrSelf(e.Path))
	}
	var allDeny []SecretEntry
	allDeny = append(allDeny, OtherProgramEntries(ClaudeCode, home, env)...)
	allDeny = append(allDeny, SecretEntries(home, env)...)
	for _, e := range allDeny {
		if overlapsOwnOrKeep(evalSymlinksOrSelf(e.Path), ownRoots, workRoots) {
			continue
		}
		addPath(&denyRead, e.Path)
		addPermDeny(e.Path, e.IsDir)
	}
	return denyRead, allowRead, permDeny
}

func resolveExisting(p string) (realPath string, isDir bool, ok bool) {
	if p == "" || !filepath.IsAbs(p) {
		return "", false, false
	}
	c := filepath.Clean(p)
	if _, err := os.Lstat(c); err != nil {
		return "", false, false
	}
	r, err := filepath.EvalSymlinks(c)
	if err != nil {
		return "", false, false
	}
	st, err := os.Stat(r)
	if err != nil {
		return "", false, false
	}
	return r, st.IsDir(), true
}

func evalSymlinksOrSelf(p string) string {
	c := filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(c); err == nil {
		return r
	}
	// Resolve the deepest existing ancestor so symlinked parents (e.g. /home -> /var/home)
	// still canonicalize cleanly for paths that do not exist yet.
	cur := c
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{r}, tail...)
			return filepath.Join(parts...)
		}
	}
	return c
}

func pathUnderAny(p string, roots []string) bool {
	p = filepath.Clean(p)
	for _, root := range roots {
		if root == "" {
			continue
		}
		r := filepath.Clean(root)
		if p == r || (r != "/" && strings.HasPrefix(p, r+string(filepath.Separator))) {
			return true
		}
	}
	return false
}

func samePath(a, b string) bool {
	return evalSymlinksOrSelf(a) == evalSymlinksOrSelf(b)
}

func overlapsKeep(p string, keepRoots []string) bool {
	p = filepath.Clean(p)
	for _, k := range keepRoots {
		if k == "" {
			continue
		}
		kc := filepath.Clean(k)
		if p == kc || strings.HasPrefix(kc, p+string(filepath.Separator)) || strings.HasPrefix(p, kc+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func overlapsOwnOrKeep(p string, ownRoots, keepRoots []string) bool {
	return overlapsKeep(p, ownRoots) || overlapsKeep(p, keepRoots)
}

func absEnvOrDefault(env []string, key, fallback string) string {
	if v := envValue(env, key); filepath.IsAbs(v) {
		return filepath.Clean(v)
	}
	return fallback
}

func envValue(env []string, key string) string {
	prefix := key + "="
	val := ""
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			val = strings.TrimPrefix(kv, prefix)
		}
	}
	return val
}

func appendUnique(dst []string, items ...string) []string {
	for _, it := range items {
		if it != "" && !slices.Contains(dst, it) {
			dst = append(dst, it)
		}
	}
	return dst
}

func dedupeSecretEntries(in []SecretEntry) []SecretEntry {
	seen := make(map[string]bool, len(in))
	out := make([]SecretEntry, 0, len(in))
	for _, e := range in {
		c := filepath.Clean(e.Path)
		if c == "" || c == "/" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, SecretEntry{Path: c, IsDir: e.IsDir})
	}
	return out
}

func wallEnabled() bool {
	return runtime.GOOS == "linux"
}

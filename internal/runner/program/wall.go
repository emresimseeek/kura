package program

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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

	"github.com/emresimseeek/kura/internal/buildproto"
)

type wallContextKey int

const (
	wallRunnerDirKey wallContextKey = iota + 1
	wallProbeKey
)

const maxSeedFileBytes = 64 << 20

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

// nodeVersionManagerMarkers matches install locations in HOME that are hidden inside
// the outer bubblewrap wall on bare Linux machines.
var nodeVersionManagerMarkers = []string{
	"/.nvm/",
	"/.fnm/",
	"/.local/share/fnm/",
	"/.volta/",
	"/.asdf/",
	"/.nodenv/",
	"/.npm-global/",
}

// hiddenNodeManagerHint returns an actionable error message when binPath (or its
// resolved target) sits inside a Node version manager directory under HOME.
func hiddenNodeManagerHint(progName, binPath, home string) string {
	if !wallEnabled() || binPath == "" {
		return ""
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return ""
	}
	homeRoots := []string{filepath.Clean(home), evalSymlinksOrSelf(home)}
	candidates := []string{filepath.Clean(binPath), evalSymlinksOrSelf(binPath)}
	for _, c := range candidates {
		if !pathUnderAny(c, homeRoots) {
			continue
		}
		slash := filepath.ToSlash(c)
		for _, m := range nodeVersionManagerMarkers {
			if strings.Contains(slash, m) {
				return fmt.Sprintf("%s is installed via a Node version manager in HOME (%s) and is not visible inside the sandbox wall; install with kura runner install or system-wide", progName, binPath)
			}
		}
	}
	return ""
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
	RunnerDirs     []string
	TmpDir         string
	VarTmpDir      string
	CoverVarTmp    bool
	HomeDst        string
	HomeSrc        string // Empty means mount an empty tmpfs at HomeDst (CheckOnly).
	CoverDirs      []string
	CoverFiles     []string
	BindRODirs     []string
	BindROFiles    []string
	BindOwnDirs    []string
	SessionMounts  []WallMount
	OwnROMounts    []WallMount
	BindBinRODirs  []string // Mounted after BindOwnDirs so binaries inside own dirs stay read-only.
	BindBinROFiles []string // Mounted after BindOwnDirs so binaries inside own dirs stay read-only.
	BindRWDirs     []string
	BindRWFiles    []string
	Chdir          string
	InfoFD         int
	Command        string
	Args           []string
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
	for _, d := range cfg.BindBinRODirs {
		args = append(args, "--ro-bind", d, d)
	}
	for _, f := range cfg.BindBinROFiles {
		args = append(args, "--ro-bind", f, f)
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
// and returns the WallConfig and updated env (TMPDIR=/tmp).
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
		if _, err := os.Lstat(rClean); err == nil {
			realR := evalSymlinksOrSelf(rClean)
			if rst, err := os.Stat(realR); err == nil && rst.IsDir() {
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
	if home != "" && filepath.IsAbs(home) {
		if r, isDir, ok := resolveExisting(home); ok && isDir && r != "/" {
			realHome = r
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

	// Bind read-only job files (mcp.json, settings.json, instructions.txt, helper binaries).
	for _, f := range spec.ReadOnlyFiles {
		if f == "" {
			continue
		}
		if realP, isDir, ok := resolveExisting(f); ok && !isDir && pathUnderAny(realP, coveredRoots) && !pathUnderAny(realP, cfg.BindRODirs) {
			cfg.BindROFiles = appendUnique(cfg.BindROFiles, realP)
		}
	}

	// Bind the running program's own sign-in/state dir(s) read-write (works for both
	// paths inside HOME and XDG/CLAUDE_CONFIG_DIR/CODEX_HOME outside HOME).
	var realOwnDirs []string
	for _, d := range ownRWDirs {
		realP, isDir, ok := resolveExisting(d)
		if !ok || !isDir || pathUnderAny(realP, runnerRoots) {
			continue
		}
		realOwnDirs = appendUnique(realOwnDirs, realP)
		cfg.BindOwnDirs = appendUnique(cfg.BindOwnDirs, realP)
	}

	// Bind resolved program binary (and its subfolder if inside own writable dir) AFTER
	// BindOwnDirs so it always ends up read-only even when stored inside the program folder.
	if command != "" {
		if realP, isDir, ok := resolveExisting(command); ok && !isDir {
			inOwn := pathUnderAny(realP, realOwnDirs)
			if inOwn {
				parent := filepath.Dir(realP)
				if !slices.Contains(realOwnDirs, parent) && !pathUnderAny(parent, runnerRoots) {
					cfg.BindBinRODirs = appendUnique(cfg.BindBinRODirs, parent)
				}
				cfg.BindBinROFiles = appendUnique(cfg.BindBinROFiles, realP)
			} else if pathUnderAny(realP, coveredRoots) && !pathUnderAny(realP, cfg.BindRODirs) {
				cfg.BindBinROFiles = appendUnique(cfg.BindBinROFiles, realP)
			}
		}
		if filepath.IsAbs(command) {
			cf := filepath.Clean(command)
			if st, err := os.Lstat(cf); err == nil && st.Mode()&os.ModeSymlink != 0 {
				parentReal := evalSymlinksOrSelf(filepath.Dir(cf))
				dstLink := filepath.Join(parentReal, filepath.Base(cf))
				inOwn := pathUnderAny(dstLink, realOwnDirs)
				if inOwn || (pathUnderAny(parentReal, coveredRoots) && !pathUnderAny(parentReal, cfg.BindRODirs) && !pathUnderAny(parentReal, runnerRoots)) {
					cfg.BindBinROFiles = appendUnique(cfg.BindBinROFiles, dstLink)
				}
			}
		}
	}

	// Per-project session transcripts/history inside the shared program folder.
	if !spec.CheckOnly && spec.RunnerDir != "" && spec.ProjectID != "" {
		mounts, err := prepareSessionMounts(spec.Program, spec.RunnerDir, spec.ProjectID, home, env)
		if err != nil {
			return fail(err)
		}
		cfg.SessionMounts = append(cfg.SessionMounts, mounts...)
	}

	// Seed per-project ~/.claude.json via os.OpenRoot without following symlinks; never write back.
	if spec.Program == ClaudeCode && realHome != "" {
		srcRoot, err := os.OpenRoot(realHome)
		if err == nil {
			data, found, readErr := readRegularInRoot(srcRoot, ".claude.json")
			_ = srcRoot.Close()
			if readErr != nil {
				return fail(fmt.Errorf("claude config %s: %w", filepath.Join(realHome, ".claude.json"), readErr))
			}
			if found {
				if spec.CheckOnly {
					tmpDir, err := os.MkdirTemp("", "kura-claude-json-*")
					if err != nil {
						return fail(err)
					}
					cleanups = append(cleanups, func() { _ = os.RemoveAll(tmpDir) })
					dstRoot, err := os.OpenRoot(tmpDir)
					if err != nil {
						return fail(err)
					}
					writeErr := writeAtomicInRoot(dstRoot, ".claude.json", data)
					_ = dstRoot.Close()
					if writeErr != nil {
						return fail(writeErr)
					}
					cfg.SessionMounts = append(cfg.SessionMounts, WallMount{
						Src: filepath.Join(evalSymlinksOrSelf(tmpDir), ".claude.json"),
						Dst: filepath.Join(realHome, ".claude.json"),
					})
				} else if cfg.HomeSrc != "" {
					dstRoot, err := os.OpenRoot(cfg.HomeSrc)
					if err != nil {
						return fail(err)
					}
					writeErr := writeAtomicInRoot(dstRoot, ".claude.json", data)
					_ = dstRoot.Close()
					if writeErr != nil {
						return fail(writeErr)
					}
				}
			}
		}
	}
	// If CLAUDE_CONFIG_DIR holds its own .claude.json, read without following links and copy per project.
	if spec.Program == ClaudeCode {
		if cd := envValue(env, "CLAUDE_CONFIG_DIR"); filepath.IsAbs(cd) {
			if realCD, isDir, ok := resolveExisting(cd); ok && isDir {
				srcRoot, err := os.OpenRoot(realCD)
				if err == nil {
					data, found, readErr := readRegularInRoot(srcRoot, ".claude.json")
					_ = srcRoot.Close()
					if readErr != nil {
						return fail(fmt.Errorf("claude config %s: %w", filepath.Join(realCD, ".claude.json"), readErr))
					}
					if found {
						if spec.CheckOnly {
							tmpDir, err := os.MkdirTemp("", "kura-claude-cfgjson-*")
							if err != nil {
								return fail(err)
							}
							cleanups = append(cleanups, func() { _ = os.RemoveAll(tmpDir) })
							dstRoot, err := os.OpenRoot(tmpDir)
							if err != nil {
								return fail(err)
							}
							writeErr := writeAtomicInRoot(dstRoot, ".claude.json", data)
							_ = dstRoot.Close()
							if writeErr != nil {
								return fail(writeErr)
							}
							cfg.SessionMounts = append(cfg.SessionMounts, WallMount{
								Src: filepath.Join(evalSymlinksOrSelf(tmpDir), ".claude.json"),
								Dst: filepath.Join(realCD, ".claude.json"),
							})
						} else if spec.RunnerDir != "" && spec.ProjectID != "" {
							sessBase := filepath.Join(spec.RunnerDir, "state", "sessions", spec.ProjectID, "claude")
							if err := os.MkdirAll(sessBase, 0o700); err != nil {
								return fail(err)
							}
							dstRoot, err := os.OpenRoot(sessBase)
							if err != nil {
								return fail(err)
							}
							writeErr := writeAtomicInRoot(dstRoot, ".claude.json", data)
							_ = dstRoot.Close()
							if writeErr != nil {
								return fail(writeErr)
							}
							cfg.SessionMounts = append(cfg.SessionMounts, WallMount{
								Src: filepath.Join(evalSymlinksOrSelf(sessBase), ".claude.json"),
								Dst: filepath.Join(realCD, ".claude.json"),
							})
						}
					}
				}
			}
		}
	}

	// Lock executable/config/hook/skill/plugin/rule/instruction paths read-only using os.OpenRoot.
	roMounts, err := prepareOwnROMounts(spec.Program, home, env, realHome, runnerRoots)
	if err != nil {
		return fail(err)
	}
	cfg.OwnROMounts = roMounts

	// An own home shares no folder of the program with other jobs, also none that a list of
	// session folders does not name. Antigravity is left to its list: where its sign-in lies
	// is not known.
	if !spec.CheckOnly && spec.RunnerDir != "" && buildproto.IsOwnHomeID(spec.ProjectID) &&
		(spec.Program == ClaudeCode || spec.Program == Codex) {
		base := filepath.Join(spec.RunnerDir, "state", "sessions", spec.ProjectID, ProgramSlug(spec.Program))
		more, err := ownFolderMounts(base, command, cfg)
		if err != nil {
			return fail(err)
		}
		cfg.SessionMounts = append(cfg.SessionMounts, more...)
	}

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

// openProgramRoot opens dir (allowing dir itself to be a user symlink) as an *os.Root.
func openProgramRoot(dir string) (*os.Root, string, bool, error) {
	realDir, isDir, ok := resolveExisting(dir)
	if !ok || !isDir {
		return nil, "", false, nil
	}
	root, err := os.OpenRoot(realDir)
	if err != nil {
		return nil, "", false, err
	}
	return root, realDir, true, nil
}

// ensureRODirInRoot verifies every component below root is a real directory (never a
// symlink) and creates missing components.
func ensureRODirInRoot(root *os.Root, realBase, rel string) (string, error) {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := ""
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("invalid path %s", filepath.Join(realBase, rel))
		}
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		st, err := root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := root.Mkdir(cur, 0o700); mkErr != nil {
				return "", mkErr
			}
			continue
		}
		if err != nil {
			return "", err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%s is a symlink and must be a real directory", filepath.Join(realBase, filepath.FromSlash(cur)))
		}
		if !st.IsDir() {
			return "", fmt.Errorf("%s is not a real directory", filepath.Join(realBase, filepath.FromSlash(cur)))
		}
	}
	return filepath.Join(realBase, filepath.FromSlash(rel)), nil
}

// ensureROFileInRoot verifies parent components and the target file below root are real
// (never symlinks) and creates missing stub files with O_EXCL (no truncation).
func ensureROFileInRoot(root *os.Root, realBase, rel, defaultContent string) (string, error) {
	slashRel := filepath.ToSlash(rel)
	if idx := strings.LastIndexByte(slashRel, '/'); idx >= 0 {
		if _, err := ensureRODirInRoot(root, realBase, slashRel[:idx]); err != nil {
			return "", err
		}
	}
	st, err := root.Lstat(slashRel)
	if errors.Is(err, os.ErrNotExist) {
		f, crErr := root.OpenFile(slashRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if crErr != nil {
			return "", crErr
		}
		if len(defaultContent) > 0 {
			if _, wErr := f.Write([]byte(defaultContent)); wErr != nil {
				_ = f.Close()
				return "", wErr
			}
		}
		if cErr := f.Close(); cErr != nil {
			return "", cErr
		}
		return filepath.Join(realBase, filepath.FromSlash(slashRel)), nil
	}
	if err != nil {
		return "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s is a symlink and must be a real file", filepath.Join(realBase, filepath.FromSlash(slashRel)))
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s must be a real regular file", filepath.Join(realBase, filepath.FromSlash(slashRel)))
	}
	return filepath.Join(realBase, filepath.FromSlash(slashRel)), nil
}

func checkDirInRoot(root *os.Root, realBase, rel string) (bool, string, error) {
	slashRel := filepath.ToSlash(rel)
	st, err := root.Lstat(slashRel)
	if errors.Is(err, os.ErrNotExist) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return false, "", fmt.Errorf("%s is a symlink and must be a real directory", filepath.Join(realBase, filepath.FromSlash(slashRel)))
	}
	if !st.IsDir() {
		return false, "", fmt.Errorf("%s is not a real directory", filepath.Join(realBase, filepath.FromSlash(slashRel)))
	}
	return true, filepath.Join(realBase, filepath.FromSlash(slashRel)), nil
}

func checkFileInRoot(root *os.Root, realBase, rel string) (bool, string, error) {
	slashRel := filepath.ToSlash(rel)
	st, err := root.Lstat(slashRel)
	if errors.Is(err, os.ErrNotExist) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return false, "", fmt.Errorf("%s is a symlink and must be a real file", filepath.Join(realBase, filepath.FromSlash(slashRel)))
	}
	if !st.Mode().IsRegular() {
		return false, "", fmt.Errorf("%s must be a real regular file", filepath.Join(realBase, filepath.FromSlash(slashRel)))
	}
	return true, filepath.Join(realBase, filepath.FromSlash(slashRel)), nil
}

// prepareOwnROMounts creates missing executable/config stubs inside the program's own
// existing config directory using os.OpenRoot (refusing symlinks below that folder) and
// returns --ro-bind mounts so an agent cannot modify or create config, hooks, plugins,
// skills, rules, commands, workflows, or instruction files.
func prepareOwnROMounts(progName, home string, env []string, realHome string, runnerRoots []string) ([]WallMount, error) {
	var mounts []WallMount
	seen := map[string]bool{}
	addRO := func(p string) {
		if p == "" || p == "/" || seen[p] || pathUnderAny(p, runnerRoots) {
			return
		}
		seen[p] = true
		mounts = append(mounts, WallMount{Src: p, Dst: p, ReadOnly: true})
	}

	switch progName {
	case ClaudeCode:
		var dirs []string
		if cd := envValue(env, "CLAUDE_CONFIG_DIR"); filepath.IsAbs(cd) {
			dirs = appendUnique(dirs, cd)
		}
		if realHome != "" {
			dirs = appendUnique(dirs, filepath.Join(realHome, ".claude"))
		}
		seenRoots := map[string]bool{}
		for _, cfgDir := range dirs {
			root, realDir, ok, err := openProgramRoot(cfgDir)
			if err != nil {
				return nil, err
			}
			if !ok || seenRoots[realDir] {
				if root != nil {
					_ = root.Close()
				}
				continue
			}
			seenRoots[realDir] = true
			for _, f := range []struct{ name, content string }{
				{"settings.json", "{}\n"},
				{"settings.local.json", "{}\n"},
				{".mcp.json", "{}\n"},
				{"keybindings.json", "{}\n"},
				{"remote-settings.json", "{}\n"},
				{"policy-limits.json", "{}\n"},
				{"policy-limits.json.stamp.json", "{}\n"},
				{"CLAUDE.md", ""},
				{"CLAUDE.local.md", ""},
			} {
				p, err := ensureROFileInRoot(root, realDir, f.name, f.content)
				if err != nil {
					_ = root.Close()
					return nil, err
				}
				addRO(p)
			}
			for _, d := range []string{"skills", "commands", "agents", "plugins", "hooks", "output-styles", "rules", "local", "workflows"} {
				p, err := ensureRODirInRoot(root, realDir, d)
				if err != nil {
					_ = root.Close()
					return nil, err
				}
				addRO(p)
			}
			_ = root.Close()
		}

	case Codex:
		var dirs []string
		if cd := envValue(env, "CODEX_HOME"); filepath.IsAbs(cd) {
			dirs = appendUnique(dirs, cd)
		}
		if realHome != "" {
			dirs = appendUnique(dirs, filepath.Join(realHome, ".codex"))
		}
		seenRoots := map[string]bool{}
		for _, codexDir := range dirs {
			root, realDir, ok, err := openProgramRoot(codexDir)
			if err != nil {
				return nil, err
			}
			if !ok || seenRoots[realDir] {
				if root != nil {
					_ = root.Close()
				}
				continue
			}
			seenRoots[realDir] = true
			for _, f := range []struct{ name, content string }{
				{".env", ""},
				{"config.toml", ""},
				{"AGENTS.md", ""},
				{"AGENTS.override.md", ""},
				{"hooks.json", "{}\n"},
				{"requirements.toml", ""},
				{"managed_config.toml", ""},
			} {
				p, err := ensureROFileInRoot(root, realDir, f.name, f.content)
				if err != nil {
					_ = root.Close()
					return nil, err
				}
				addRO(p)
			}
			for _, d := range []string{"rules", "skills", "prompts", "plugins", "managed", "agents", "hooks", "packages", "environments"} {
				p, err := ensureRODirInRoot(root, realDir, d)
				if err != nil {
					_ = root.Close()
					return nil, err
				}
				addRO(p)
			}
			// Lock any *.config.toml profile files inside codexDir (refusing symlinks).
			if dirF, err := root.Open("."); err == nil {
				entries, _ := dirF.ReadDir(-1)
				_ = dirF.Close()
				for _, e := range entries {
					if strings.HasSuffix(e.Name(), ".config.toml") {
						exists, p, err := checkFileInRoot(root, realDir, e.Name())
						if err != nil {
							_ = root.Close()
							return nil, err
						}
						if exists {
							addRO(p)
						}
					}
				}
			}
			_ = root.Close()
		}

	case OpenCode:
		// Whole ~/.config/opencode and ~/.opencode stay read-only. Create them empty
		// when OpenCode's data dir exists so an agent cannot create config or plugins.
		xdgData := absEnvOrDefault(env, "XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
		xdgCfg := absEnvOrDefault(env, "XDG_CONFIG_HOME", filepath.Join(home, ".config"))
		hasData := false
		seenData := map[string]bool{}
		for _, d := range []string{
			filepath.Join(xdgData, "opencode"),
			filepath.Join(home, ".local", "share", "opencode"),
		} {
			if d == "" {
				continue
			}
			root, realDir, ok, err := openProgramRoot(d)
			if err != nil {
				return nil, err
			}
			if !ok || seenData[realDir] {
				if root != nil {
					_ = root.Close()
				}
				continue
			}
			seenData[realDir] = true
			hasData = true
			binPath, err := ensureRODirInRoot(root, realDir, "bin")
			_ = root.Close()
			if err != nil {
				return nil, err
			}
			addRO(binPath)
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
		root, realDir, ok, err := openProgramRoot(filepath.Join(realHome, ".gemini"))
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
		defer root.Close()
		for _, f := range []struct{ name, content string }{
			{"GEMINI.md", ""},
			{"AGENTS.md", ""},
			{"settings.json", "{}\n"},
			{"trustedFolders.json", "{}\n"},
		} {
			p, err := ensureROFileInRoot(root, realDir, f.name, f.content)
			if err != nil {
				return nil, err
			}
			addRO(p)
		}
		for _, d := range []string{"skills", "plugins", "extensions", "policies", "hooks", "commands"} {
			p, err := ensureRODirInRoot(root, realDir, d)
			if err != nil {
				return nil, err
			}
			addRO(p)
		}
		if _, err := ensureRODirInRoot(root, realDir, "config"); err != nil {
			return nil, err
		}
		if p, err := ensureROFileInRoot(root, realDir, "config/mcp_config.json", "{}\n"); err != nil {
			return nil, err
		} else {
			addRO(p)
		}
		for _, d := range []string{"skills", "plugins", "extensions", "policies"} {
			p, err := ensureRODirInRoot(root, realDir, "config/"+d)
			if err != nil {
				return nil, err
			}
			addRO(p)
		}
		// Always create all antigravity-* subroots and their locked stubs when ~/.gemini exists
		// so one project cannot create a sibling subroot that a later job loads.
		for _, subroot := range []string{"antigravity-cli", "antigravity-acp", "antigravity", "antigravity-ide"} {
			if _, err := ensureRODirInRoot(root, realDir, subroot); err != nil {
				return nil, err
			}
			for _, f := range []struct{ name, content string }{
				{"settings.json", "{}\n"},
				{"mcp_config.json", "{}\n"},
				{"trustedFolders.json", "{}\n"},
				{"GEMINI.md", ""},
				{"AGENTS.md", ""},
			} {
				p, err := ensureROFileInRoot(root, realDir, subroot+"/"+f.name, f.content)
				if err != nil {
					return nil, err
				}
				addRO(p)
			}
			for _, d := range []string{"skills", "plugins", "extensions", "policies", "hooks", "commands", "updater"} {
				p, err := ensureRODirInRoot(root, realDir, subroot+"/"+d)
				if err != nil {
					return nil, err
				}
				addRO(p)
			}
		}
	}
	return mounts, nil
}

// codexInitialDBFiles lists the SQLite files Codex 0.180.0 creates on first run so they
// can be isolated per project from the very first start.
var codexInitialDBFiles = []string{
	"goals_1.sqlite", "goals_1.sqlite-wal", "goals_1.sqlite-shm",
	"logs_2.sqlite", "logs_2.sqlite-wal", "logs_2.sqlite-shm",
	"memories_1.sqlite", "memories_1.sqlite-wal", "memories_1.sqlite-shm",
	"queue_1.sqlite", "queue_1.sqlite-wal", "queue_1.sqlite-shm",
	"state_5.sqlite", "state_5.sqlite-wal", "state_5.sqlite-shm",
}

// prepareSessionMounts sets up <runnerDir>/state/sessions/<projectID>/<progSlug>/...
// using os.OpenRoot (refusing symlinks below the program folder) and returns the bind
// mounts overlaying the shared program home paths.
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
	realBase := evalSymlinksOrSelf(base)
	sessRoot, err := os.OpenRoot(realBase)
	if err != nil {
		return nil, err
	}
	defer sessRoot.Close()

	own := buildproto.IsOwnHomeID(projectID)
	var mounts []WallMount
	ensureSrcFile := func(srcRel, defaultContent string) (string, error) {
		slash := filepath.ToSlash(srcRel)
		if idx := strings.LastIndexByte(slash, '/'); idx >= 0 {
			if _, err := ensureRODirInRoot(sessRoot, realBase, slash[:idx]); err != nil {
				return "", err
			}
		}
		return ensureROFileInRoot(sessRoot, realBase, slash, defaultContent)
	}
	bindDir := func(dstRoot *os.Root, realDstBase, srcRel, dstRel string, createDst bool) error {
		var dstPath string
		if createDst {
			p, err := ensureRODirInRoot(dstRoot, realDstBase, dstRel)
			if err != nil {
				return err
			}
			dstPath = p
		} else {
			ok, p, err := checkDirInRoot(dstRoot, realDstBase, dstRel)
			if err != nil || !ok {
				return err
			}
			dstPath = p
		}
		srcPath, err := ensureRODirInRoot(sessRoot, realBase, srcRel)
		if err != nil {
			return err
		}
		mounts = append(mounts, WallMount{Src: srcPath, Dst: dstPath})
		return nil
	}
	bindFile := func(dstRoot *os.Root, realDstBase, srcRel, dstRel string, createDst bool, defaultContent string) error {
		var dstPath string
		if createDst {
			p, err := ensureROFileInRoot(dstRoot, realDstBase, dstRel, "")
			if err != nil {
				return err
			}
			dstPath = p
		} else {
			ok, p, err := checkFileInRoot(dstRoot, realDstBase, dstRel)
			if err != nil || !ok {
				return err
			}
			dstPath = p
		}
		srcPath, err := ensureSrcFile(srcRel, defaultContent)
		if err != nil {
			return err
		}
		mounts = append(mounts, WallMount{Src: srcPath, Dst: dstPath})
		return nil
	}

	switch progName {
	case ClaudeCode:
		cfgDir := envValue(env, "CLAUDE_CONFIG_DIR")
		if !filepath.IsAbs(cfgDir) && home != "" {
			cfgDir = filepath.Join(home, ".claude")
		}
		dstRoot, realDst, ok, err := openProgramRoot(cfgDir)
		if err != nil || !ok {
			if dstRoot != nil {
				_ = dstRoot.Close()
			}
			return nil, err
		}
		defer dstRoot.Close()
		for _, sub := range []string{"projects", "todos", "file-history", "shell-snapshots", "session-env", "plans", "tasks", "debug", "paste-cache", "ide"} {
			if err := bindDir(dstRoot, realDst, sub, sub, true); err != nil {
				return nil, err
			}
		}
		if err := bindFile(dstRoot, realDst, "history.jsonl", "history.jsonl", own, ""); err != nil {
			return nil, err
		}

	case Codex:
		codexDir := envValue(env, "CODEX_HOME")
		if !filepath.IsAbs(codexDir) && home != "" {
			codexDir = filepath.Join(home, ".codex")
		}
		dstRoot, realDst, ok, err := openProgramRoot(codexDir)
		if err != nil || !ok {
			if dstRoot != nil {
				_ = dstRoot.Close()
			}
			return nil, err
		}
		defer dstRoot.Close()
		for _, sub := range []string{"sessions", "archived_sessions", "log", "memories", "shell_snapshots", "tmp"} {
			if err := bindDir(dstRoot, realDst, sub, sub, true); err != nil {
				return nil, err
			}
		}
		if err := bindFile(dstRoot, realDst, "models_cache.json", "models_cache.json", true, "{}\n"); err != nil {
			return nil, err
		}
		for _, name := range []string{"history.jsonl", "session_index.jsonl"} {
			if err := bindFile(dstRoot, realDst, name, name, own, ""); err != nil {
				return nil, err
			}
		}
		seenDB := map[string]bool{}
		initial := codexInitialDBFiles
		if own {
			initial = slices.Concat(initial, codexTurnDBFiles)
		}
		for _, name := range initial {
			seenDB[name] = true
			if err := bindFile(dstRoot, realDst, name, name, true, ""); err != nil {
				return nil, err
			}
		}
		if dirF, err := dstRoot.Open("."); err == nil {
			entries, _ := dirF.ReadDir(-1)
			_ = dirF.Close()
			for _, e := range entries {
				n := e.Name()
				if seenDB[n] || !isCodexSessionDB(n) && !(own && strings.HasPrefix(n, "turn_metadata_")) {
					continue
				}
				if err := bindFile(dstRoot, realDst, n, n, false, ""); err != nil {
					return nil, err
				}
			}
		}

	case OpenCode:
		// OpenCode v2 stores both credentials and sessions in opencode.db; do NOT replace
		// or copy opencode.db here so sign-in persists without copying credentials.
		xdgData := absEnvOrDefault(env, "XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
		xdgState := absEnvOrDefault(env, "XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
		if xdgData != "" {
			dstRoot, realDst, ok, err := openProgramRoot(filepath.Join(xdgData, "opencode"))
			if err != nil {
				return nil, err
			}
			if ok {
				for _, sub := range []string{"storage", "log", "repos"} {
					if err := bindDir(dstRoot, realDst, "data/"+sub, sub, true); err != nil {
						_ = dstRoot.Close()
						return nil, err
					}
				}
				_ = dstRoot.Close()
			}
		}
		if xdgState != "" {
			stateDst := filepath.Join(xdgState, "opencode")
			if _, err := os.Lstat(stateDst); os.IsNotExist(err) {
				if pSt, pErr := os.Stat(xdgState); pErr == nil && pSt.IsDir() {
					if mkErr := os.Mkdir(stateDst, 0o700); mkErr != nil {
						return nil, mkErr
					}
				}
			}
			if rp, isDir, ok := resolveExisting(stateDst); ok && isDir {
				srcPath, err := ensureRODirInRoot(sessRoot, realBase, "state")
				if err != nil {
					return nil, err
				}
				mounts = append(mounts, WallMount{Src: srcPath, Dst: rp})
			}
		}

	case Antigravity:
		if home == "" {
			return nil, nil
		}
		dstRoot, realDst, ok, err := openProgramRoot(filepath.Join(home, ".gemini"))
		if err != nil || !ok {
			if dstRoot != nil {
				_ = dstRoot.Close()
			}
			return nil, err
		}
		defer dstRoot.Close()
		for _, subroot := range []string{"antigravity-acp", "antigravity-cli", "antigravity", "antigravity-ide"} {
			if _, err := ensureRODirInRoot(dstRoot, realDst, subroot); err != nil {
				return nil, err
			}
			for _, sub := range []string{"brain", "conversations"} {
				if err := bindDir(dstRoot, realDst, subroot+"/"+sub, subroot+"/"+sub, true); err != nil {
					return nil, err
				}
			}
			if err := bindFile(dstRoot, realDst, subroot+"/history.jsonl", subroot+"/history.jsonl", own, ""); err != nil {
				return nil, err
			}
			if !own {
				continue
			}
			// What conversations leave behind besides themselves, and what a job loads from here.
			for _, sub := range []string{"implicit", "knowledge", "media_cas", "mcp", "log", "crashes"} {
				if err := bindDir(dstRoot, realDst, subroot+"/"+sub, subroot+"/"+sub, true); err != nil {
					return nil, err
				}
			}
			for _, name := range []string{"conversation_summaries.db", "conversation_summaries.db-wal", "conversation_summaries.db-shm"} {
				if err := bindFile(dstRoot, realDst, subroot+"/"+name, subroot+"/"+name, true, ""); err != nil {
					return nil, err
				}
			}
			// Programs that are run from here stay the installed ones.
			for _, sub := range []string{"bin", "builtin"} {
				ok, p, err := checkDirInRoot(dstRoot, realDst, subroot+"/"+sub)
				if err != nil {
					return nil, err
				}
				if ok {
					mounts = append(mounts, WallMount{Src: p, Dst: p, ReadOnly: true})
				}
			}
		}
	}
	return mounts, nil
}

// codexTurnDBFiles hold what was said about each turn.
var codexTurnDBFiles = []string{"turn_metadata_1.sqlite", "turn_metadata_1.sqlite-wal", "turn_metadata_1.sqlite-shm"}

// ownFolderMounts gives an own home a folder of its own for every folder of the program's
// directories that nothing is mounted on yet. A sign-in is a file at the top of such a directory
// and stays where it is. A folder that holds the program itself stays as well.
func ownFolderMounts(base, command string, cfg WallConfig) ([]WallMount, error) {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, fmt.Errorf("create session dir: %w", err)
	}
	realBase := evalSymlinksOrSelf(base)
	sessRoot, err := os.OpenRoot(realBase)
	if err != nil {
		return nil, err
	}
	defer sessRoot.Close()

	taken := slices.Concat(cfg.SessionMounts, cfg.OwnROMounts)
	var mounts []WallMount
	for _, dir := range cfg.BindOwnDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			dst := filepath.Join(dir, e.Name())
			// A link is not a folder here, so nothing follows it.
			if !e.IsDir() || pathUnderAny(evalSymlinksOrSelf(command), []string{dst}) ||
				slices.ContainsFunc(taken, func(m WallMount) bool { return pathUnderAny(m.Dst, []string{dst}) }) {
				continue
			}
			src, err := ensureRODirInRoot(sessRoot, realBase, "more/"+filepath.Base(dir)+"/"+e.Name())
			if err != nil {
				return nil, err
			}
			mounts = append(mounts, WallMount{Src: src, Dst: dst})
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

func readRegularInRoot(root *os.Root, name string) ([]byte, bool, error) {
	st, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, false, fmt.Errorf("%s is a symlink and must be a real file", name)
	}
	if !st.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s must be a real regular file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	fst, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !fst.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s must be a real regular file", name)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSeedFileBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxSeedFileBytes {
		return nil, false, fmt.Errorf("%s exceeds %d byte limit", name, maxSeedFileBytes)
	}
	return data, true, nil
}

// writeAtomicInRoot writes data to a random O_EXCL temp file inside root and renames
// it to name, refusing to follow symlinks anywhere in root.
func writeAtomicInRoot(root *os.Root, name string, data []byte) error {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	tmpName := ".kura-tmp-" + hex.EncodeToString(raw[:])
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = root.Remove(tmpName)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := root.Rename(tmpName, name); err != nil {
		return err
	}
	ok = true
	return nil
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

var wallEnabled = func() bool {
	return runtime.GOOS == "linux"
}

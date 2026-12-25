package program

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// AuthWatcher may be implemented by a Program so the runner can watch an installed
// signed-out program cheaply without running a full Check (no version check, no
// sandbox probe, no model listing).
//
// Implementations must never open, read, copy, or send sign-in files.
type AuthWatcher interface {
	// AuthStamp returns an opaque fingerprint of sign-in file metadata (presence,
	// mode, size, modification time) without opening any sign-in file.
	AuthStamp() string
	// MayUseKeychain reports whether this program may store credentials outside
	// watched files (for example in the OS keychain).
	MayUseKeychain() bool
	// CheckSignedIn runs only the program's own light sign-in status command.
	CheckSignedIn(ctx context.Context) (bool, error)
}

var (
	_ AuthWatcher = (*ClaudeCLI)(nil)
	_ AuthWatcher = (*CodexCLI)(nil)
	_ AuthWatcher = (*AntigravityCLI)(nil)
	_ AuthWatcher = (*OpenCodeCLI)(nil)
)

const (
	authWatchMaxDepth   = 4
	authWatchMaxEntries = 256
)

var agySkipDirs = map[string]bool{
	"brain":         true,
	"conversations": true,
	"cache":         true,
	"log":           true,
	"tmp":           true,
	"updater":       true,
	"extensions":    true,
	"plugins":       true,
	"skills":        true,
	"node_modules":  true,
}

func authEnvLookup(extra []string, key string) string {
	if v := envValue(extra, key); v != "" {
		return v
	}
	return os.Getenv(key)
}

func authHome(extra []string) string {
	if h := strings.TrimSpace(authEnvLookup(extra, "HOME")); filepath.IsAbs(h) {
		return filepath.Clean(h)
	}
	h, _ := os.UserHomeDir()
	return strings.TrimSpace(h)
}

func hashPathStat(w interface{ Write([]byte) (int, error) }, label, path string) {
	info, err := os.Stat(path)
	if err != nil {
		fmt.Fprintf(w, "%s\x00-\n", label)
		return
	}
	fmt.Fprintf(w, "%s\x00%d\x00%d\x00%d\n", label, info.Mode(), info.Size(), info.ModTime().UnixNano())
}

func hashDirShallow(w interface{ Write([]byte) (int, error) }, rootLabel, root string) {
	info, err := os.Lstat(root)
	if err != nil {
		fmt.Fprintf(w, "%s\x00-\n", rootLabel)
		return
	}
	fmt.Fprintf(w, "%s\x00%d\x00%d\x00%d\n", rootLabel, info.Mode(), info.Size(), info.ModTime().UnixNano())
	if !info.IsDir() {
		return
	}
	seen := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == root {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		depth := strings.Count(rel, string(filepath.Separator)) + 1
		if d.IsDir() {
			if agySkipDirs[d.Name()] || depth > authWatchMaxDepth {
				return filepath.SkipDir
			}
		} else if depth > authWatchMaxDepth {
			return nil
		}
		seen++
		if seen > authWatchMaxEntries {
			return filepath.SkipAll
		}
		fi, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		fmt.Fprintf(w, "%s/%s\x00%d\x00%d\x00%d\n", rootLabel, filepath.ToSlash(rel), fi.Mode(), fi.Size(), fi.ModTime().UnixNano())
		return nil
	})
}

func osKeychainPossible(alwaysOnMac bool) bool {
	if runtime.GOOS == "darwin" {
		return true
	}
	if !alwaysOnMac && runtime.GOOS == "windows" {
		return true
	}
	if !wallEnabled() && os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return true
	}
	return false
}

// AuthStamp hashes metadata of Claude Code's credentials file and config directory
// without opening or reading any file.
func (c *ClaudeCLI) AuthStamp() string {
	var extra []string
	if c != nil {
		extra = c.extraEnv
	}
	home := authHome(extra)
	var dirs []string
	if d := strings.TrimSpace(authEnvLookup(extra, "CLAUDE_CONFIG_DIR")); filepath.IsAbs(d) {
		dirs = appendUnique(dirs, filepath.Clean(d))
	}
	if home != "" {
		dirs = appendUnique(dirs, filepath.Join(home, ".claude"))
	}
	h := sha256.New()
	for i, d := range dirs {
		hashPathStat(h, fmt.Sprintf("claude-dir-%d", i), d)
		hashPathStat(h, fmt.Sprintf("claude-cred-%d", i), filepath.Join(d, ".credentials.json"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// MayUseKeychain reports whether Claude Code may store credentials in the macOS Keychain.
func (c *ClaudeCLI) MayUseKeychain() bool {
	return runtime.GOOS == "darwin"
}

// CheckSignedIn runs `claude auth status --json` without checking version or listing models.
func (c *ClaudeCLI) CheckSignedIn(ctx context.Context) (bool, error) {
	if !platformSupported {
		return false, ErrUnsupported
	}
	path, err := exec.LookPath(c.bin())
	if err != nil {
		return false, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, claudeCheckTimeout)
	defer cancel()
	env := claudeEnv(c.extraEnv, "", nil, nil)
	wall := WallSpec{
		Program:   ClaudeCode,
		RunnerDir: runnerDirFromContext(ctx),
		Binary:    path,
		CheckOnly: true,
	}
	authOut, _, _, authErr := runWallCommand(checkCtx, wall, path, []string{"auth", "status", "--json"}, env, 16<<10)
	if checkCtx.Err() != nil {
		return false, checkCtx.Err()
	}
	var auth struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if json.Unmarshal([]byte(authOut), &auth) == nil && (auth.LoggedIn || (auth.AuthMethod != "" && auth.AuthMethod != "none")) {
		return true, nil
	}
	if authErr != nil && authOut == "" {
		return false, authErr
	}
	return false, nil
}

// AuthStamp hashes metadata of Codex's auth.json and config directory without opening any file.
func (c *CodexCLI) AuthStamp() string {
	var extra []string
	if c != nil {
		extra = c.extraEnv
	}
	home := authHome(extra)
	var dirs []string
	if d := strings.TrimSpace(authEnvLookup(extra, "CODEX_HOME")); filepath.IsAbs(d) {
		dirs = appendUnique(dirs, filepath.Clean(d))
	}
	if home != "" {
		dirs = appendUnique(dirs, filepath.Join(home, ".codex"))
	}
	h := sha256.New()
	for i, d := range dirs {
		hashPathStat(h, fmt.Sprintf("codex-dir-%d", i), d)
		hashPathStat(h, fmt.Sprintf("codex-auth-%d", i), filepath.Join(d, "auth.json"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// MayUseKeychain reports whether Codex may store credentials in an OS keyring.
func (c *CodexCLI) MayUseKeychain() bool {
	return osKeychainPossible(false)
}

// CheckSignedIn runs `codex login status` without checking version or listing models.
func (c *CodexCLI) CheckSignedIn(ctx context.Context) (bool, error) {
	if !platformSupported {
		return false, ErrUnsupported
	}
	path, err := exec.LookPath(c.bin())
	if err != nil {
		return false, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, codexCheckTimeout)
	defer cancel()
	env := codexEnv(c.extraEnv, "", nil, nil)
	wall := WallSpec{
		Program:   Codex,
		RunnerDir: runnerDirFromContext(ctx),
		Binary:    path,
		CheckOnly: true,
	}
	_, _, loginCode, loginErr := runWallCommand(checkCtx, wall, path, []string{"login", "status"}, env, 4<<10)
	if checkCtx.Err() != nil {
		return false, checkCtx.Err()
	}
	return loginErr == nil && loginCode == 0, nil
}

// AuthStamp hashes metadata of Antigravity's config directories (skipping sessions,
// caches, and plugins) without opening any file.
func (a *AntigravityCLI) AuthStamp() string {
	var extra []string
	if a != nil {
		extra = a.extraEnv
	}
	home := authHome(extra)
	h := sha256.New()
	if home != "" {
		hashDirShallow(h, "agy-gemini", filepath.Join(home, ".gemini"))
		hashDirShallow(h, "agy-config", filepath.Join(home, ".config", "antigravity"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// MayUseKeychain reports whether Antigravity may store credentials in an OS keyring.
func (a *AntigravityCLI) MayUseKeychain() bool {
	return osKeychainPossible(false)
}

// CheckSignedIn runs `agy login --status` without checking version or listing models.
func (a *AntigravityCLI) CheckSignedIn(ctx context.Context) (bool, error) {
	if !platformSupported {
		return false, ErrUnsupported
	}
	path, err := exec.LookPath(a.bin())
	if err != nil {
		return false, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, acpCheckTimeout)
	defer cancel()
	env := baseEnv(mergeEnv(a.extraEnv, []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}))
	wall := WallSpec{
		Program:   Antigravity,
		RunnerDir: runnerDirFromContext(ctx),
		Binary:    path,
		CheckOnly: true,
	}
	_, _, loginCode, loginErr := runWallCommand(checkCtx, wall, path, []string{"login", "--status"}, env, 4<<10)
	if checkCtx.Err() != nil {
		return false, checkCtx.Err()
	}
	return loginErr == nil && loginCode == 0, nil
}

// AuthStamp hashes metadata of OpenCode's database and legacy auth.json without opening any file.
func (o *OpenCodeCLI) AuthStamp() string {
	var extra []string
	if o != nil {
		extra = o.extraEnv
	}
	home := authHome(extra)
	xdgData := strings.TrimSpace(authEnvLookup(extra, "XDG_DATA_HOME"))
	if !filepath.IsAbs(xdgData) && home != "" {
		xdgData = filepath.Join(home, ".local", "share")
	}
	var dirs []string
	if d := strings.TrimSpace(authEnvLookup(extra, "OPENCODE_DATA_DIR")); filepath.IsAbs(d) {
		dirs = appendUnique(dirs, filepath.Clean(d))
	}
	if filepath.IsAbs(xdgData) {
		dirs = appendUnique(dirs, filepath.Join(filepath.Clean(xdgData), "opencode"))
	}
	if home != "" {
		dirs = appendUnique(dirs, filepath.Join(home, ".local", "share", "opencode"))
	}
	dbEnv := strings.TrimSpace(authEnvLookup(extra, "OPENCODE_DB"))
	h := sha256.New()
	for i, d := range dirs {
		hashPathStat(h, fmt.Sprintf("oc-dir-%d", i), d)
		for _, name := range []string{"opencode.db", "opencode.db-wal", "opencode.db-shm", "auth.json"} {
			hashPathStat(h, fmt.Sprintf("oc-%d-%s", i, name), filepath.Join(d, name))
		}
		if dbEnv != "" && dbEnv != ":memory:" && !filepath.IsAbs(dbEnv) {
			base := filepath.Join(d, dbEnv)
			for _, suffix := range []string{"", "-wal", "-shm"} {
				hashPathStat(h, fmt.Sprintf("oc-dbenv-%d%s", i, suffix), base+suffix)
			}
		}
	}
	if dbEnv != "" && dbEnv != ":memory:" && filepath.IsAbs(dbEnv) {
		base := filepath.Clean(dbEnv)
		for _, suffix := range []string{"", "-wal", "-shm"} {
			hashPathStat(h, "oc-absdb"+suffix, base+suffix)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// MayUseKeychain reports false because OpenCode stores credentials in its local SQLite database.
func (o *OpenCodeCLI) MayUseKeychain() bool {
	return false
}

// CheckSignedIn runs `opencode auth list --standalone` without checking version or listing models.
func (o *OpenCodeCLI) CheckSignedIn(ctx context.Context) (bool, error) {
	if !platformSupported {
		return false, ErrUnsupported
	}
	path, err := exec.LookPath(o.bin())
	if err != nil {
		return false, nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, acpCheckTimeout)
	defer cancel()
	env := openCodeEnv(o.extraEnv)
	wall := WallSpec{
		Program:   OpenCode,
		RunnerDir: runnerDirFromContext(ctx),
		Binary:    path,
		CheckOnly: true,
	}
	authOut, _, authCode, authErr := runWallCommand(checkCtx, wall, path, []string{"auth", "list", "--standalone"}, env, 16<<10)
	if checkCtx.Err() != nil {
		return false, checkCtx.Err()
	}
	trimmed := strings.TrimSpace(authOut)
	if authErr == nil && authCode == 0 && trimmed != "" && !strings.Contains(strings.ToLower(trimmed), "no authenticated") {
		return true, nil
	}
	return false, nil
}

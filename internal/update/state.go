package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CheckInterval is the minimum gap between automatic update checks.
const CheckInterval = 24 * time.Hour

// State persists local update preferences, rate-limit timestamps, and undo metadata.
// It never holds tokens, keys, or secrets.
type State struct {
	Auto          *bool  `json:"auto,omitempty"`
	LastCheckUnix int64  `json:"last_check_unix,omitempty"`
	PendingNew    string `json:"pending_new,omitempty"`
	PendingOld    string `json:"pending_old,omitempty"`
	SkipVersion   string `json:"skip_version,omitempty"`
	UpdatedTo     string `json:"updated_to,omitempty"`
	UpdatedAtUnix int64  `json:"updated_at_unix,omitempty"`
	LastError     string `json:"last_error,omitempty"`
}

// AutoEnabled reports whether automatic updates are enabled in s (default true).
func (s State) AutoEnabled() bool {
	return s.Auto == nil || *s.Auto
}

// DefaultStateDir returns KURA_UPDATE_STATE_DIR if set, otherwise <user config dir>/kura.
func DefaultStateDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("KURA_UPDATE_STATE_DIR")); env != "" {
		return filepath.Clean(env), nil
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot locate user config directory: %w", err)
	}
	return filepath.Join(cfgDir, "kura"), nil
}

func statePath(dir string) string { return filepath.Join(dir, "update.json") }
func lockPath(dir string) string  { return filepath.Join(dir, "update.lock") }

// LoadState reads update.json from dir, returning a zero State when missing.
func LoadState(dir string) (State, error) {
	p := statePath(dir)
	st, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return State{}, errors.New("update.json is not a regular file")
	}
	if st.Size() > 64<<10 {
		return State{}, errors.New("update.json exceeds size limit")
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return State{}, err
	}
	var out State
	if err := json.Unmarshal(raw, &out); err != nil {
		return State{}, fmt.Errorf("invalid update.json: %w", err)
	}
	return out, nil
}

// SaveState writes update.json atomically with mode 0600 inside dir (0700).
func SaveState(dir string, s State) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	p := statePath(dir)
	if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return errors.New("update.json is a symlink")
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".update-state-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, p); err != nil {
		return err
	}
	ok = true
	return nil
}

// SetAuto persists the user's automatic update preference under the update lock.
func SetAuto(dir string, enabled bool) error {
	if dir == "" {
		var err error
		dir, err = DefaultStateDir()
		if err != nil {
			return err
		}
	}
	f, locked, err := tryLockFile(lockPath(dir))
	if err != nil {
		return err
	}
	if !locked {
		return ErrBusy
	}
	defer unlockFile(f)

	st, err := LoadState(dir)
	if err != nil {
		return err
	}
	st.Auto = &enabled
	return SaveState(dir, st)
}

// ConfirmRunning removes stale backup executables and deletes kura.old once
// the newly installed version has started cleanly. Errors are ignored so hooks
// and commands are never disturbed.
func ConfirmRunning(exePath, runningVer, stateDir string) {
	if stateDir == "" {
		var err error
		stateDir, err = DefaultStateDir()
		if err != nil {
			return
		}
	}
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return
		}
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	// Always sweep leftover Windows rename-aside files from earlier swaps or undos.
	cleanupOldFiles(exePath, false)

	f, locked, err := tryLockFile(lockPath(stateDir))
	if err != nil || !locked {
		return
	}
	defer unlockFile(f)

	st, err := LoadState(stateDir)
	if err != nil || st.PendingNew == "" {
		return
	}
	normRunning := strings.TrimPrefix(strings.TrimSpace(runningVer), "v")
	if normRunning == "" || normRunning != strings.TrimPrefix(strings.TrimSpace(st.PendingNew), "v") {
		return
	}
	if cleanupOldFiles(exePath, true) {
		st.PendingNew = ""
		st.PendingOld = ""
		if strings.TrimPrefix(st.UpdatedTo, "v") == normRunning {
			st.UpdatedTo = ""
		}
		_ = SaveState(stateDir, st)
	}
}

// PendingRestart reports whether update.json records a newer installed version
// than runningVer on disk.
func PendingRestart(stateDir, runningVer string) (string, bool) {
	if IsDevBuild(runningVer) {
		return "", false
	}
	if stateDir == "" {
		var err error
		stateDir, err = DefaultStateDir()
		if err != nil {
			return "", false
		}
	}
	st, err := LoadState(stateDir)
	if err != nil || st.UpdatedTo == "" {
		return "", false
	}
	cur, okCur := ParseVersion(runningVer)
	next, okNext := ParseVersion(st.UpdatedTo)
	if !okCur || !okNext || next.Compare(cur) <= 0 {
		return "", false
	}
	return next.String(), true
}

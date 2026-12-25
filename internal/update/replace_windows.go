//go:build windows

package update

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func randSuffix() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// replaceExecutable moves the running executable aside (Windows allows renaming
// a running .exe in the same directory, but not overwriting it), then places
// stagedPath at targetPath. Leftover previous backups are swept on next start.
func replaceExecutable(stagedPath, targetPath, oldPath string) error {
	if _, err := os.Lstat(oldPath); err == nil {
		if rmErr := os.Remove(oldPath); rmErr != nil {
			// A previous process may still execute oldPath; move it aside for later cleanup.
			aside := oldPath + ".prev-" + randSuffix()
			if mvErr := os.Rename(oldPath, aside); mvErr != nil {
				return fmt.Errorf("move previous backup aside: %w", mvErr)
			}
		}
	}
	if err := os.Rename(targetPath, oldPath); err != nil {
		return fmt.Errorf("move running binary aside: %w", err)
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		_ = os.Rename(oldPath, targetPath)
		return fmt.Errorf("place new binary: %w", err)
	}
	return nil
}

// undoExecutable moves the currently running executable aside for cleanup at the
// next start, then renames oldPath back to targetPath.
func undoExecutable(targetPath, oldPath string) error {
	aside := oldPath + ".undo-" + randSuffix()
	if err := os.Rename(targetPath, aside); err != nil {
		return fmt.Errorf("move current binary aside: %w", err)
	}
	if err := os.Rename(oldPath, targetPath); err != nil {
		_ = os.Rename(aside, targetPath)
		return fmt.Errorf("restore previous binary: %w", err)
	}
	return nil
}

// cleanupOldFiles removes the files that swaps and undos moved aside, once no
// process runs them any more. It leaves the backup targetPath.old alone.
func cleanupOldFiles(targetPath string) {
	dir := filepath.Dir(targetPath)
	base := filepath.Base(targetPath)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, base+".old.prev-") || strings.HasPrefix(name, base+".old.undo-") {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
}

//go:build !windows

package update

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// replaceExecutable saves the current binary to oldPath and atomically renames
// stagedPath onto targetPath with no window where targetPath is missing.
func replaceExecutable(stagedPath, targetPath, oldPath string) error {
	dir := filepath.Dir(targetPath)
	tmpOld := oldPath + fmt.Sprintf(".tmp-%d", os.Getpid())
	_ = os.Remove(tmpOld)
	if err := os.Link(targetPath, tmpOld); err != nil {
		if err := copyFileSynced(targetPath, tmpOld, 0o755); err != nil {
			_ = os.Remove(tmpOld)
			return fmt.Errorf("backup existing binary: %w", err)
		}
	}
	if err := os.Rename(tmpOld, oldPath); err != nil {
		_ = os.Remove(tmpOld)
		return fmt.Errorf("place backup binary: %w", err)
	}
	if err := os.Rename(stagedPath, targetPath); err != nil {
		return fmt.Errorf("replace binary: %w", err)
	}
	syncDir(dir)
	return nil
}

// undoExecutable atomically restores oldPath onto targetPath.
func undoExecutable(targetPath, oldPath string) error {
	if err := os.Rename(oldPath, targetPath); err != nil {
		return fmt.Errorf("restore previous binary: %w", err)
	}
	syncDir(filepath.Dir(targetPath))
	return nil
}

// cleanupOldFiles removes leftover backup files. It removes targetPath.old only
// when removeOld is true, and returns true when targetPath.old is gone.
func cleanupOldFiles(targetPath string, removeOld bool) bool {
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
	if !removeOld {
		return true
	}
	err := os.Remove(targetPath + ".old")
	return err == nil || os.IsNotExist(err)
}

func copyFileSynced(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	if copyErr == nil {
		copyErr = out.Chmod(mode)
	}
	if copyErr == nil {
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

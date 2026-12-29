//go:build windows

package repo

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// DirSize falls back to logical regular-file bytes beneath root on Windows,
// skipping symlinks and continuing past per-entry walk errors so callers
// still receive the readable total alongside the first error encountered.
func DirSize(root string) (int64, error) {
	st, err := os.Lstat(root)
	if err != nil {
		return 0, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return 0, fmt.Errorf("%w: %s is not a real directory", ErrTamperedWorktree, filepath.Base(root))
	}
	var total int64
	var firstErr error
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
			return nil
		}
		total += info.Size()
		return nil
	})
	return total, firstErr
}

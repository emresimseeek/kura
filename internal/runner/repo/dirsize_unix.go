//go:build !windows

package repo

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

type dirSizeFileID struct {
	dev uint64
	ino uint64
}

// DirSize returns allocated disk bytes (st_blocks * 512) beneath root,
// skipping symlinks and counting hard-linked files once. Per-entry walk
// errors are recorded while traversal continues so callers still receive
// the readable total alongside the first error encountered.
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
	seen := map[dirSizeFileID]struct{}{}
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
		if !info.Mode().IsRegular() {
			return nil
		}
		if sys, ok := info.Sys().(*syscall.Stat_t); ok {
			if sys.Nlink > 1 {
				id := dirSizeFileID{dev: uint64(sys.Dev), ino: sys.Ino}
				if _, dup := seen[id]; dup {
					return nil
				}
				seen[id] = struct{}{}
			}
			if sys.Blocks >= 0 {
				total += sys.Blocks * 512
				return nil
			}
		}
		total += info.Size()
		return nil
	})
	return total, firstErr
}

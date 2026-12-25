//go:build !windows

package buildworker

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
)

type fileID struct {
	dev uint64
	ino uint64
}

func statfsBytes(path string) (freeBytes, totalBytes uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize)
	return st.Bavail * bsize, st.Blocks * bsize, nil
}

// dirSizeCtx returns allocated disk bytes (st_blocks * 512) beneath root,
// skipping symlinks and counting hard-linked files once.
func dirSizeCtx(ctx context.Context, root string) int64 {
	var total int64
	seen := map[fileID]struct{}{}
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || d.Type()&os.ModeSymlink != 0 || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			if st.Nlink > 1 {
				id := fileID{dev: uint64(st.Dev), ino: st.Ino}
				if _, dup := seen[id]; dup {
					return nil
				}
				seen[id] = struct{}{}
			}
			if st.Blocks >= 0 {
				total += st.Blocks * 512
				return nil
			}
		}
		total += info.Size()
		return nil
	})
	return total
}

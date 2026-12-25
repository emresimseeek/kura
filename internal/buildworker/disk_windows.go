//go:build windows

package buildworker

import (
	"context"
	"os"
	"path/filepath"
)

func statfsBytes(string) (freeBytes, totalBytes uint64, err error) {
	return 0, 0, nil
}

// dirSizeCtx falls back to logical regular-file sizes on Windows, skipping symlinks.
func dirSizeCtx(ctx context.Context, root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || d.Type()&os.ModeSymlink != 0 || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total
}

package repo

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// RemoveTree removes dir and all descendants without following symlinks.
// It delegates to removeTreeNoFollow so working copies, job folders, and
// per-project session homes share one read-only-safe removal helper.
func RemoveTree(dir string) error {
	clean := filepath.Clean(dir)
	if clean == "" || clean == "." || clean == string(filepath.Separator) {
		return errors.New("refusing to remove empty or root directory")
	}
	parent := filepath.Dir(clean)
	base := filepath.Base(clean)
	root, err := os.OpenRoot(parent)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return removeTreeNoFollow(root, base)
}

var sharingRetryDelays = []time.Duration{
	20 * time.Millisecond,
	40 * time.Millisecond,
	80 * time.Millisecond,
	160 * time.Millisecond,
	320 * time.Millisecond,
}

// removeWithRetry retries delete only on Windows sharing/lock violations,
// with a short bounded backoff. All other errors return immediately.
func removeWithRetry(fn func() error) error {
	err := fn()
	for _, d := range sharingRetryDelays {
		if err == nil || !isSharingError(err) {
			return err
		}
		time.Sleep(d)
		err = fn()
	}
	return err
}

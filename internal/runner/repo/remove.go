package repo

import (
	"errors"
	"os"
	"path/filepath"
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

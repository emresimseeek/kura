package repo

import (
	"errors"
	"os"
	"path/filepath"
)

// RemoveTree removes dir and all descendants without following symlinks.
// Directories are made owner-writable through os.Root before traversal so
// read-only caches (such as Go module caches with mode 0555) are cleaned up.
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
	return removeTreeInRoot(root, base)
}

func removeTreeInRoot(root *os.Root, rel string) error {
	st, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return root.Remove(rel)
	}
	if st.Mode().Perm()&0o700 != 0o700 {
		_ = root.Chmod(rel, st.Mode().Perm()|0o700)
	}
	sub, err := root.OpenRoot(rel)
	if err != nil {
		return err
	}
	f, err := sub.Open(".")
	if err != nil {
		_ = sub.Close()
		return err
	}
	entries, readErr := f.ReadDir(-1)
	_ = f.Close()
	if readErr != nil {
		_ = sub.Close()
		return readErr
	}
	var firstErr error
	for _, e := range entries {
		if err := removeTreeInRoot(sub, e.Name()); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	_ = sub.Close()
	if firstErr != nil {
		return firstErr
	}
	return root.Remove(rel)
}

package repo

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// testBeforeRootWrite is a test-only hook invoked after symlink-parent checks and
// immediately before a write, symlink, or removal executes through os.Root.
var testBeforeRootWrite func(rel string)

func (m *Manager) openWorktreeRoot(worktreeKey string) (*os.Root, error) {
	if _, err := m.WorktreePath(worktreeKey); err != nil {
		return nil, err
	}
	workRoot, err := os.OpenRoot(m.WorkDir)
	if err != nil {
		return nil, err
	}
	defer workRoot.Close()

	st, err := workRoot.Lstat(worktreeKey)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil, fmt.Errorf("%w: worktree is not a real directory", ErrTamperedWorktree)
	}
	return workRoot.OpenRoot(worktreeKey)
}

func randomTempName() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return ".tmp-" + hex.EncodeToString(b[:]), nil
}

func ensureNoSymlinkParentsRoot(root *os.Root, rel string) error {
	parts := strings.Split(rel, "/")
	cur := ""
	for _, seg := range parts[:len(parts)-1] {
		if seg == "" || seg == "." {
			continue
		}
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		st, err := root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink parent %s blocks write", ErrTamperedWorktree, seg)
		}
	}
	return nil
}

func ensureDirNoSymlinkRoot(root *os.Root, dirRel string) error {
	dirRel = strings.Trim(dirRel, "/")
	if dirRel == "" || dirRel == "." {
		return nil
	}
	cur := ""
	for _, seg := range strings.Split(dirRel, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return fmt.Errorf("%w: directory escapes worktree", ErrTamperedWorktree)
		}
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		st, err := root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if err := root.Mkdir(cur, 0o755); err != nil {
				// Re-check in case a symlink appeared before Mkdir.
				st2, lErr := root.Lstat(cur)
				if lErr != nil || st2.Mode()&os.ModeSymlink != 0 || !st2.IsDir() {
					return err
				}
			}
			continue
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink directory %s blocks write", ErrTamperedWorktree, seg)
		}
		if !st.IsDir() {
			if err := root.Remove(cur); err != nil {
				return err
			}
			if err := root.Mkdir(cur, 0o755); err != nil {
				return err
			}
		}
	}
	return nil
}

func pruneEmptyParentsRoot(root *os.Root, dirRel string) {
	dirRel = path.Clean(dirRel)
	for dirRel != "." && dirRel != "/" && dirRel != "" && !strings.HasPrefix(dirRel, "..") {
		if err := root.Remove(dirRel); err != nil {
			return
		}
		dirRel = path.Dir(dirRel)
	}
}

func writeFileAtomicInRoot(root *os.Root, rel string, data []byte, mode os.FileMode) error {
	dirRel := path.Dir(rel)
	tmpName, err := randomTempName()
	if err != nil {
		return err
	}
	tmpRel := tmpName
	if dirRel != "." && dirRel != "" {
		tmpRel = path.Join(dirRel, tmpName)
	}
	if testBeforeRootWrite != nil {
		testBeforeRootWrite(rel)
	}
	tmp, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = root.Remove(tmpRel)
		}
	}()
	// Chmod the open fd so a symlink swap cannot retarget Root.Chmod.
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := root.Rename(tmpRel, rel); err != nil {
		return err
	}
	ok = true
	return nil
}

func writeStreamAtomicInRoot(root *os.Root, rel string, r io.Reader, n int64, mode os.FileMode) error {
	dirRel := path.Dir(rel)
	tmpName, err := randomTempName()
	if err != nil {
		return err
	}
	tmpRel := tmpName
	if dirRel != "." && dirRel != "" {
		tmpRel = path.Join(dirRel, tmpName)
	}
	if testBeforeRootWrite != nil {
		testBeforeRootWrite(rel)
	}
	tmp, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = root.Remove(tmpRel)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := io.CopyN(tmp, r, n); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := root.Rename(tmpRel, rel); err != nil {
		return err
	}
	ok = true
	return nil
}

func copyFileAtomicInRoot(root *os.Root, srcPath, dstRel string, mode os.FileMode) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path.Base(dstRel))
	}
	return writeStreamAtomicInRoot(root, dstRel, src, st.Size(), mode)
}

func removeInRoot(root *os.Root, rel string) error {
	if testBeforeRootWrite != nil {
		testBeforeRootWrite(rel)
	}
	return removeWithRetry(func() error { return root.Remove(rel) })
}

func removeTreeNoFollow(root *os.Root, rel string) error {
	if err := removeWithRetry(func() error { return root.RemoveAll(rel) }); err == nil {
		return nil
	}
	return removeTreeSlow(root, rel)
}

func removeTreeSlow(root *os.Root, rel string) error {
	st, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return removeWithRetry(func() error { return root.Remove(rel) })
	}
	if st.Mode().Perm()&0o700 != 0o700 {
		_ = root.Chmod(rel, st.Mode().Perm()|0o700)
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|openNoFollow, 0)
	if err != nil {
		return err
	}
	// Make the open directory fd writable in case read-only dirs blocked RemoveAll.
	_ = f.Chmod(0o700)
	entries, readErr := f.ReadDir(-1)
	_ = f.Close()
	if readErr != nil {
		return readErr
	}
	var firstErr error
	for _, e := range entries {
		if err := removeTreeSlow(root, path.Join(rel, e.Name())); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := removeWithRetry(func() error { return root.Remove(rel) }); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func readFileNoFollowInRoot(root *os.Root, rel string, maxBytes int64) ([]byte, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|openNoFollow, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path.Base(rel))
	}
	if maxBytes > 0 && st.Size() > maxBytes {
		return nil, fmt.Errorf("%s exceeds size limit", path.Base(rel))
	}
	if maxBytes > 0 {
		data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("%s exceeds size limit", path.Base(rel))
		}
		return data, nil
	}
	return io.ReadAll(f)
}

func openRegularDirRoot(parent *os.Root, name string) (*os.Root, error) {
	st, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil, fmt.Errorf("%w: %s is not a real directory", ErrTamperedWorktree, name)
	}
	return parent.OpenRoot(name)
}

func isRealDirEntry(e fs.DirEntry) bool {
	return e.Type()&os.ModeSymlink == 0 && e.IsDir()
}

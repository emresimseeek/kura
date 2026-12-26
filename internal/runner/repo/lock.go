package repo

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// FileLock holds an advisory OS lock (flock on Unix, LockFileEx on Windows)
// that the kernel releases automatically when the owning process exits or is killed.
type FileLock struct {
	mu   sync.Mutex
	f    *os.File
	path string
}

// Path returns the lock file path.
func (l *FileLock) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Unlock releases the lock and closes the underlying file handle.
func (l *FileLock) Unlock() {
	if l == nil {
		return
	}
	l.mu.Lock()
	f := l.f
	l.f = nil
	l.mu.Unlock()
	if f != nil {
		unlockOSFile(f)
	}
}

// LockKeyHash returns a short, filesystem-safe SHA-256 hex digest for a lock key.
func LockKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

func lockStripe(key string) string {
	sum := sha256.Sum256([]byte(key))
	return fmt.Sprintf("%02x", sum[0]&0x3f)
}

func openLockFile(path string, create bool) (*os.File, error) {
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("lock path %s is not a regular file", filepath.Base(path))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	flags := os.O_RDWR
	if create {
		flags |= os.O_CREATE
	}
	return os.OpenFile(path, flags, 0o600)
}

// LockFile acquires a blocking exclusive lock on path, creating it if absent.
func LockFile(path string) (*FileLock, error) {
	f, err := openLockFile(path, true)
	if err != nil {
		return nil, err
	}
	locked, err := lockOSFile(f, true, false)
	if err != nil || !locked {
		_ = f.Close()
		if err == nil {
			err = errors.New("could not acquire file lock")
		}
		return nil, err
	}
	return &FileLock{f: f, path: path}, nil
}

// LockFileShared acquires a blocking shared lock on path, creating it if absent.
func LockFileShared(path string) (*FileLock, error) {
	f, err := openLockFile(path, true)
	if err != nil {
		return nil, err
	}
	locked, err := lockOSFile(f, false, false)
	if err != nil || !locked {
		_ = f.Close()
		if err == nil {
			err = errors.New("could not acquire shared file lock")
		}
		return nil, err
	}
	return &FileLock{f: f, path: path}, nil
}

// TryLockFile attempts a non-blocking exclusive lock on path, creating it if absent.
func TryLockFile(path string) (*FileLock, bool, error) {
	return tryLockFileMode(path, true, true)
}

// TryLockFileShared attempts a non-blocking shared lock on path, creating it if absent.
func TryLockFileShared(path string) (*FileLock, bool, error) {
	return tryLockFileMode(path, false, true)
}

func tryLockFileMode(path string, exclusive, create bool) (*FileLock, bool, error) {
	f, err := openLockFile(path, create)
	if err != nil {
		if !create && errors.Is(err, os.ErrNotExist) {
			return nil, false, os.ErrNotExist
		}
		return nil, false, err
	}
	locked, err := lockOSFile(f, exclusive, true)
	if err != nil || !locked {
		_ = f.Close()
		return nil, false, err
	}
	return &FileLock{f: f, path: path}, true, nil
}

// AcquireOwnerLock acquires a non-blocking owner lock (exclusive or shared) on lockPath,
// coordinating file creation and removal via the permanent tableLockPath so no opener can
// ever lock an unlinked inode.
func AcquireOwnerLock(tableLockPath, lockPath string, shared bool) (*FileLock, bool, error) {
	tbl, err := LockFile(tableLockPath)
	if err != nil {
		return nil, false, err
	}
	defer tbl.Unlock()

	fl, ok, err := tryLockFileMode(lockPath, !shared, true)
	if err != nil || !ok {
		return nil, false, err
	}
	return fl, true, nil
}

// ReleaseOwnerLock releases fl and removes its lock file if no other holder remains,
// serialized by tableLockPath so dynamic owner lock files do not accumulate or race.
func ReleaseOwnerLock(tableLockPath string, fl *FileLock) {
	if fl == nil {
		return
	}
	lockPath := fl.Path()
	tbl, err := LockFile(tableLockPath)
	if err != nil {
		fl.Unlock()
		return
	}
	defer tbl.Unlock()

	fl.Unlock()
	if lockPath == "" {
		return
	}
	probe, ok, err := tryLockFileMode(lockPath, true, false)
	if err != nil || !ok {
		return
	}
	probe.Unlock()
	_ = os.Remove(lockPath)
}

// WithCleanOwnerLock tries to take exclusive ownership of lockPath under tableLockPath.
// If another holder (shared or exclusive) is alive, it returns busy=true without calling fn.
// Otherwise it runs fn while holding lockPath, then removes lockPath on release.
func WithCleanOwnerLock(tableLockPath, lockPath string, fn func() error) (busy bool, err error) {
	fl, ok, err := AcquireOwnerLock(tableLockPath, lockPath, false)
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil
	}
	defer ReleaseOwnerLock(tableLockPath, fl)
	return false, fn()
}

// WithFileLock runs fn while holding a blocking exclusive lock on path.
func WithFileLock(path string, fn func() error) error {
	fl, err := LockFile(path)
	if err != nil {
		return err
	}
	defer fl.Unlock()
	return fn()
}

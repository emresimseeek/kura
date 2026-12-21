package files

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// placing keeps Sweep from removing a blob that Save has just stored again.
var placing sync.RWMutex

// Sweep removes blobs that were last saved before the given time and for which
// used reports false, and temporary files that a crash left behind.
func (s *Store) Sweep(before time.Time, used func(sha string) (bool, error)) (removed int, err error) {
	err = s.List(func(sha string, modified time.Time, _ int64) error {
		if !modified.Before(before) {
			return nil
		}
		if keep, err := used(sha); err != nil || keep {
			return err
		}
		placing.Lock()
		defer placing.Unlock()
		info, err := os.Stat(s.path(sha))
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.ModTime().Before(before)) {
			return nil
		}
		if err == nil {
			err = os.Remove(s.path(sha))
		}
		if err == nil {
			removed++
		}
		return err
	})
	if err != nil {
		return removed, err
	}
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return removed, nil
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && e.Type().IsRegular() && strings.HasPrefix(e.Name(), "tmp-") && info.ModTime().Before(before) {
			_ = os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
	return removed, err
}

package files

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Sweep removes blobs that were last saved before the given time and for which
// used reports false, and temporary files that a crash left behind.
func (s *Store) Sweep(ctx context.Context, before time.Time, used func(sha string) (bool, error)) (removed int, err error) {
	err = s.List(ctx, func(sha string, modified time.Time, _ int64) error {
		if !modified.Before(before) {
			return nil
		}
		if keep, err := used(sha); err != nil || keep {
			return err
		}
		// Waiting here would also hold up new uploads. What is skipped now is
		// removed next time.
		lock := s.lock(sha)
		if !lock.TryLock() {
			return nil
		}
		defer lock.Unlock()
		modified, _, err := s.storage.stat(ctx, sha)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !modified.Before(before)) {
			return nil
		}
		if err == nil {
			err = s.storage.remove(ctx, sha)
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
		if info, err := e.Info(); err == nil && e.Type().IsRegular() && strings.HasPrefix(e.Name(), tempPrefix) && info.ModTime().Before(before) {
			_ = os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
	return removed, err
}

// RemoveTemp removes temporary files that a crash left behind, and leaves those
// that were written within keep. Call it at startup before requests begin.
func (s *Store) RemoveTemp(keep time.Duration) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), tempPrefix) {
			continue
		}
		if info, err := e.Info(); err != nil || (keep > 0 && time.Since(info.ModTime()) < keep) {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, e.Name()))
	}
}

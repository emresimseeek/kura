package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// disk keeps blobs in a local folder.
type disk struct{ dir string }

type diskFile struct {
	*os.File
	size int64
}

func (f diskFile) Size() int64 { return f.size }

func (d disk) path(sha string) string {
	return filepath.Join(d.dir, filepath.FromSlash(key(sha)))
}

func (d disk) put(_ context.Context, sha string, f *os.File, size int64) error {
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close file: %w", err)
	}
	dst := d.path(sha)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("create folder: %w", err)
	}
	if err := os.Rename(f.Name(), dst); err != nil {
		// Windows refuses to replace a file that is open; the content is the same.
		if info, statErr := os.Stat(dst); statErr != nil || info.Size() != size {
			return fmt.Errorf("store file: %w", err)
		}
		// Counts as saved now, so that Sweep leaves it alone.
		now := time.Now()
		if err := os.Chtimes(dst, now, now); err != nil {
			return fmt.Errorf("renew file: %w", err)
		}
	}
	return nil
}

func (d disk) open(_ context.Context, sha string) (Content, error) {
	f, err := os.Open(d.path(sha))
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return diskFile{f, info.Size()}, nil
}

func (d disk) stat(_ context.Context, sha string) (time.Time, int64, error) {
	info, err := os.Stat(d.path(sha))
	if err != nil {
		return time.Time{}, 0, err
	}
	return info.ModTime(), info.Size(), nil
}

func (d disk) remove(_ context.Context, sha string) error {
	if err := os.Remove(d.path(sha)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (d disk) list(ctx context.Context, fn func(sha string, modified time.Time, size int64) error) error {
	dirs, err := os.ReadDir(d.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, sub := range dirs {
		if !sub.IsDir() || len(sub.Name()) != 2 {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(d.dir, sub.Name()))
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			sha, ok := fromKey(sub.Name() + "/" + e.Name())
			if !ok || !e.Type().IsRegular() {
				continue
			}
			info, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err := fn(sha, info.ModTime(), info.Size()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d disk) check(context.Context) error {
	if err := os.MkdirAll(d.dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(d.dir, tempPrefix+"*")
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

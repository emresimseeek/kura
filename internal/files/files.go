// Package files is a content-addressed blob store on the local filesystem.
package files

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// ErrTooLarge is returned by Save when the input exceeds the limit.
var ErrTooLarge = errors.New("file too large")

// ErrInvalidHash is returned for names that are not 64 lowercase hex characters.
var ErrInvalidHash = errors.New("invalid file hash")

// Blob describes a stored file.
type Blob struct {
	SHA256 string
	Size   int64
	MIME   string
}

// Store keeps blobs under dir/<first two hex characters>/<sha256>.
type Store struct {
	dir string
}

// New returns a store rooted at dir. The folder is created on first use.
func New(dir string) *Store {
	return &Store{dir: dir}
}

// head collects the first 512 bytes written to it for content sniffing.
type head struct{ b []byte }

func (h *head) Write(p []byte) (int, error) {
	if n := 512 - len(h.b); n > 0 {
		h.b = append(h.b, p[:min(n, len(p))]...)
	}
	return len(p), nil
}

// Save streams r into the store. It fails with ErrTooLarge when r holds more
// than limit bytes.
func (s *Store) Save(r io.Reader, limit int64) (Blob, error) {
	if limit < 0 {
		return Blob{}, ErrTooLarge
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return Blob{}, fmt.Errorf("create store: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, "tmp-*")
	if err != nil {
		return Blob{}, fmt.Errorf("create temp file: %w", err)
	}
	// After a successful rename both calls fail harmlessly.
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()

	// One byte past the limit is enough to detect an oversized input.
	max := limit
	if max < math.MaxInt64 {
		max++
	}
	hash := sha256.New()
	sniff := &head{}
	size, err := io.Copy(io.MultiWriter(tmp, hash, sniff), io.LimitReader(r, max))
	if err != nil {
		return Blob{}, fmt.Errorf("write file: %w", err)
	}
	if size > limit {
		return Blob{}, ErrTooLarge
	}
	if err := tmp.Sync(); err != nil {
		return Blob{}, fmt.Errorf("sync file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Blob{}, fmt.Errorf("close file: %w", err)
	}

	blob := Blob{SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size, MIME: http.DetectContentType(sniff.b)}
	dst := s.path(blob.SHA256)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return Blob{}, fmt.Errorf("create folder: %w", err)
	}
	placing.RLock()
	defer placing.RUnlock()
	if err := os.Rename(tmp.Name(), dst); err != nil {
		// Windows refuses to replace a file that is open; the content is the same.
		if info, statErr := os.Stat(dst); statErr != nil || info.Size() != size {
			return Blob{}, fmt.Errorf("store file: %w", err)
		}
		// Counts as saved now, so that Sweep leaves it alone.
		now := time.Now()
		if err := os.Chtimes(dst, now, now); err != nil {
			return Blob{}, fmt.Errorf("renew file: %w", err)
		}
	}
	return blob, nil
}

// Open opens the blob with the given hash for reading.
func (s *Store) Open(sha string) (*os.File, error) {
	if !valid(sha) {
		return nil, ErrInvalidHash
	}
	return os.Open(s.path(sha))
}

// Remove deletes a blob. A missing blob is not an error.
func (s *Store) Remove(sha string) error {
	if !valid(sha) {
		return ErrInvalidHash
	}
	if err := os.Remove(s.path(sha)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// List calls fn for every stored blob and stops at the first error.
func (s *Store) List(fn func(sha string, modified time.Time, size int64) error) error {
	dirs, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() || len(d.Name()) != 2 {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(s.dir, d.Name()))
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if !valid(name) || name[:2] != d.Name() || !e.Type().IsRegular() {
				continue
			}
			info, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err := fn(name, info.ModTime(), info.Size()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) path(sha string) string {
	return filepath.Join(s.dir, sha[:2], sha)
}

func valid(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	for i := range len(sha) {
		if c := sha[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

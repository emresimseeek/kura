// Package files is a content-addressed blob store in a local folder or an
// S3-compatible object storage.
package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrTooLarge is returned by Save when the input exceeds the limit.
var ErrTooLarge = errors.New("file too large")

// ErrInvalidHash is returned for names that are not 64 lowercase hex characters.
var ErrInvalidHash = errors.New("invalid file hash")

// ErrDamaged is returned by SaveAs when the content does not match its hash.
var ErrDamaged = errors.New("the content does not match its hash")

// tempPrefix marks files that are still being received.
const tempPrefix = "tmp-"

// Blob describes a stored file.
type Blob struct {
	SHA256 string
	Size   int64
	MIME   string
}

// Content is an open blob. Reading after Seek does not load what was skipped.
type Content interface {
	io.ReadSeekCloser
	Size() int64
}

// storage keeps blobs under <first two hex characters>/<sha256>. A missing blob
// is reported as fs.ErrNotExist, except by remove, which ignores it.
type storage interface {
	// put makes a complete and verified file visible under its hash. It may
	// close the file.
	put(ctx context.Context, sha string, f *os.File, size int64) error
	open(ctx context.Context, sha string) (Content, error)
	stat(ctx context.Context, sha string) (modified time.Time, size int64, err error)
	remove(ctx context.Context, sha string) error
	list(ctx context.Context, fn func(sha string, modified time.Time, size int64) error) error
	// check fails when files cannot be written and read.
	check(ctx context.Context) error
}

// Store saves and reads blobs. Whatever is received is first written to a
// temporary file in dir, also when the blobs are kept elsewhere.
type Store struct {
	dir     string
	storage storage
	// placing keeps Sweep from removing a blob that Save has just stored again.
	// Each lock covers the hashes with the same first two characters.
	placing [256]sync.RWMutex
}

// New returns a store that keeps blobs in dir. The folder is created on first use.
func New(dir string) *Store {
	return &Store{dir: dir, storage: disk{dir}}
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
func (s *Store) Save(ctx context.Context, r io.Reader, limit int64) (Blob, error) {
	return s.save(ctx, r, limit, "", nil)
}

// SaveChecked is Save, calling check with the received size before the blob is
// stored. If check returns an error the temporary file is removed and nothing
// is stored.
func (s *Store) SaveChecked(ctx context.Context, r io.Reader, limit int64, check func(size int64) error) (Blob, error) {
	return s.save(ctx, r, limit, "", check)
}

// SaveAs streams a blob with a known hash into the store. It fails with
// ErrDamaged, and stores nothing, when r holds something else.
func (s *Store) SaveAs(ctx context.Context, sha string, r io.Reader) (Blob, error) {
	if !valid(sha) {
		return Blob{}, ErrInvalidHash
	}
	return s.save(ctx, r, math.MaxInt64, sha, nil)
}

// Space reports the free and total bytes of the local volume storing blobs.
// ok is false for object storage, where volume space is not known.
func (s *Store) Space() (free, total uint64, ok bool, err error) {
	if _, isDisk := s.storage.(disk); !isDisk {
		return 0, 0, false, nil
	}
	free, total, err = freeSpace(s.dir)
	return free, total, err == nil, err
}

// FreeSpace reports the free and total bytes available to the current user on
// the volume containing dir.
func FreeSpace(dir string) (free, total uint64, err error) { return freeSpace(dir) }

func (s *Store) save(ctx context.Context, r io.Reader, limit int64, want string, check func(size int64) error) (Blob, error) {
	if limit < 0 {
		return Blob{}, ErrTooLarge
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return Blob{}, fmt.Errorf("create store: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, tempPrefix+"*")
	if err != nil {
		return Blob{}, fmt.Errorf("create temp file: %w", err)
	}
	// When put has closed and moved the file both calls fail harmlessly.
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
	blob := Blob{SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size, MIME: http.DetectContentType(sniff.b)}
	if want != "" && blob.SHA256 != want {
		return Blob{}, ErrDamaged
	}
	if check != nil {
		if err := check(size); err != nil {
			return Blob{}, err
		}
	}
	lock := s.lock(blob.SHA256)
	lock.RLock()
	defer lock.RUnlock()
	if err := s.storage.put(ctx, blob.SHA256, tmp, size); err != nil {
		return Blob{}, err
	}
	return blob, nil
}

// Held is a file that is only needed for a while. Closing removes it.
type Held struct {
	*os.File
	Size int64
}

func (h *Held) Close() error {
	return errors.Join(h.File.Close(), os.Remove(h.Name()))
}

// Hold keeps what is received beside the blobs, for what has to be read in any order.
func (s *Store) Hold(r io.Reader) (*Held, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create store: %w", err)
	}
	f, err := os.CreateTemp(s.dir, tempPrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("create temp file: %w", err)
	}
	h := &Held{File: f}
	if h.Size, err = io.Copy(f, r); err != nil {
		_ = h.Close()
		return nil, fmt.Errorf("write file: %w", err)
	}
	return h, nil
}

// HoldWrite runs fn against a temporary file (mode 0600) beside the blobs,
// then rewinds it for reading. Closing the returned Held removes the file.
func (s *Store) HoldWrite(fn func(w io.Writer) error) (*Held, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create store: %w", err)
	}
	f, err := os.CreateTemp(s.dir, tempPrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("create temp file: %w", err)
	}
	h := &Held{File: f}
	if err := fn(f); err != nil {
		_ = h.Close()
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = h.Close()
		return nil, fmt.Errorf("stat temp file: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = h.Close()
		return nil, fmt.Errorf("rewind temp file: %w", err)
	}
	h.Size = info.Size()
	return h, nil
}

// Open opens the blob with the given hash for reading. ctx must stay alive
// until it is closed.
func (s *Store) Open(ctx context.Context, sha string) (Content, error) {
	if !valid(sha) {
		return nil, ErrInvalidHash
	}
	return s.storage.open(ctx, sha)
}

// Remove deletes a blob. A missing blob is not an error.
func (s *Store) Remove(ctx context.Context, sha string) error {
	if !valid(sha) {
		return ErrInvalidHash
	}
	return s.storage.remove(ctx, sha)
}

// List calls fn for every stored blob and stops at the first error.
func (s *Store) List(ctx context.Context, fn func(sha string, modified time.Time, size int64) error) error {
	return s.storage.list(ctx, fn)
}

// Check reports why files cannot be stored and read, or nil when they can.
func (s *Store) Check(ctx context.Context) error {
	return s.storage.check(ctx)
}

func (s *Store) lock(sha string) *sync.RWMutex {
	n, _ := strconv.ParseUint(sha[:2], 16, 8)
	return &s.placing[n]
}

// key is the place of a blob in a storage, with slashes.
func key(sha string) string { return sha[:2] + "/" + sha }

// fromKey is the hash of the blob at a place, or false for anything else.
func fromKey(k string) (string, bool) {
	_, sha, _ := strings.Cut(k, "/")
	return sha, valid(sha) && key(sha) == k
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

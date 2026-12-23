package usage

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

const (
	cacheVersion = 1
	cacheMaxAge  = 30 * 24 * time.Hour
	cacheHeadLen = 4096
)

// userCacheDir is overridden in tests.
var userCacheDir = os.UserCacheDir

// pruneOnce: a session has a file for each helper, and one look at the folder is enough.
var pruneOnce sync.Once

// cachedFile is what is stored per line-based record file. It holds only offsets, prefix
// hashes, numbers, model names and IDs — never conversation text or file paths.
type cachedFile struct {
	Version int             `json:"version"`
	Offset  int64           `json:"offset"`
	HeadLen int64           `json:"head_len"`
	Head    string          `json:"head"`
	State   json.RawMessage `json:"state"`
}

// cachedEvent mirrors event with exported JSON fields for the cache.
type cachedEvent struct {
	At     time.Time          `json:"at"`
	Answer *service.UsageLine `json:"answer,omitempty"`
	Said   *cachedSaid        `json:"said,omitempty"`
}

type cachedSaid struct {
	Runs  []run `json:"runs"`
	Asked bool  `json:"asked,omitempty"`
}

func toEvents(in []cachedEvent) []event {
	out := make([]event, len(in))
	for i, e := range in {
		ev := event{at: e.At, answer: e.Answer}
		if e.Said != nil {
			ev.said = &said{runs: e.Said.Runs, asked: e.Said.Asked}
		}
		out[i] = ev
	}
	return out
}

func (e *event) toCached() cachedEvent {
	out := cachedEvent{At: e.at, Answer: e.answer}
	if e.said != nil {
		out.Said = &cachedSaid{Runs: e.said.runs, Asked: e.said.asked}
	}
	return out
}

// cachePath returns the hashed cache file path for a program and record file, and ensures
// the cache directory exists with mode 0700. Returns "" when no cache directory is usable.
func cachePath(program, path string) string {
	base, err := userCacheDir()
	if err != nil || base == "" {
		return ""
	}
	dir := filepath.Join(base, "kura", "usage")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	_ = os.Chmod(dir, 0o700)
	pruneOnce.Do(func() { pruneCache(dir, time.Now()) })
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	sum := sha256.Sum256([]byte(program + "\x00" + abs))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".json")
}

// pruneCache removes cache files not used for 30 days.
func pruneCache(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-cacheMaxAge)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

// fileHeadHash returns the SHA-256 hex digest of the first n bytes of f.
func fileHeadHash(f *os.File, n int64) (string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	copied, err := io.CopyN(h, f, n)
	if err != nil || copied != n {
		return "", errors.New("short prefix read")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// loadCache restores the cached state if the file is valid and matches the start of f.
// Returns (offset, valid).
func loadCache(cacheFile string, f *os.File, size int64, state any) (int64, bool) {
	if cacheFile == "" {
		return 0, false
	}
	raw, err := os.ReadFile(cacheFile)
	if err != nil {
		return 0, false
	}
	var c cachedFile
	if json.Unmarshal(raw, &c) != nil || c.Version != cacheVersion || c.Offset < 0 || c.Offset > size {
		return 0, false
	}
	if c.HeadLen < 0 || c.HeadLen > cacheHeadLen || c.HeadLen > c.Offset || len(c.State) == 0 {
		return 0, false
	}
	if c.HeadLen > 0 {
		sum, err := fileHeadHash(f, c.HeadLen)
		if err != nil || sum != c.Head {
			return 0, false
		}
	}
	if json.Unmarshal(c.State, state) != nil {
		return 0, false
	}
	return c.Offset, true
}

// saveCache writes state atomically (temp file + rename) with mode 0600.
func saveCache(cacheFile string, f *os.File, offset int64, state any) {
	if cacheFile == "" || offset < 0 {
		return
	}
	headLen := min(offset, int64(cacheHeadLen))
	var head string
	if headLen > 0 {
		sum, err := fileHeadHash(f, headLen)
		if err != nil {
			return
		}
		head = sum
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		return
	}
	data, err := json.Marshal(cachedFile{
		Version: cacheVersion,
		Offset:  offset,
		HeadLen: headLen,
		Head:    head,
		State:   encoded,
	})
	if err != nil {
		return
	}
	dir := filepath.Dir(cacheFile)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpName, cacheFile); err == nil {
		cleanup = false
	}
}

// touchCache refreshes the modification time of an unchanged cache file.
func touchCache(cacheFile string) {
	if cacheFile == "" {
		return
	}
	now := time.Now()
	_ = os.Chtimes(cacheFile, now, now)
}

// readCached opens path, restores state from cache if valid, feeds every complete new line
// to fn, and persists the updated state. It stops early without error when *room runs out or
// ctx is canceled, keeping what was already read so the next call continues from there.
// A partial final line without a newline is left for the next call.
func readCached(ctx context.Context, program, path string, room *int64, state any, reset func(), fn func(line []byte) error) (stopped bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, errNoRecord
	} else if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	cf := cachePath(program, path)
	start, ok := loadCache(cf, f, info.Size(), state)
	if !ok {
		reset()
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return false, err
	}
	pos := start
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		if ctx.Err() != nil {
			stopped = true
			break
		}
		line, err := wholeLine(r, room)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if errors.Is(err, errRoomFull) {
				// If zero progress was made on this file at offset 0, the single line exceeds maxRecord.
				if pos == 0 {
					return false, fmt.Errorf("the record of this session is larger than %d MiB", maxRecord>>20)
				}
				stopped = true
				break
			}
			return false, err
		}
		if len(strings.TrimSpace(string(line[:min(len(line), 8)]))) > 0 {
			if err := fn(line); err != nil {
				return false, err
			}
		}
		pos += int64(len(line))
	}
	if pos > start || !ok {
		saveCache(cf, f, pos, state)
	} else {
		touchCache(cf)
	}
	return stopped, nil
}

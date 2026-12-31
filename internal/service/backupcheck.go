package service

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/mailer"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	checkGood    = "good"
	checkDamaged = "damaged"
	// checkUnchecked is an archive that could not be read or tested.
	checkUnchecked = "unchecked"

	// What a check left out.
	skippedRows = "rows"
	skippedLoad = "load"

	// A storage that stops answering must not hold up the other work for ever.
	checkLimit = 6 * time.Hour
	// Separate limit for loading a dump into a temporary SQLite database.
	defaultCheckLoadLimit = 30 * time.Minute
	// Space kept free on the data volume while unpacking and loading a dump.
	loadReserveBytes = 64 << 20
	// Covers the moment between creating a check folder and taking its lock.
	checkTempOrphanAge = 5 * time.Minute
	// Backups are made every 24 hours.
	backupPatience = 36 * time.Hour

	troubleFailed = "failed"
	troubleLate   = "late"

	noticeBackupFailed = "backup.failed"
	noticeBackupGood   = "backup.good"
)

// BackupCheck is what reading an archive back found.
type BackupCheck struct {
	// Archive is the name of the file that was read.
	Archive   string `json:"archive"`
	CheckedAt int64  `json:"checked_at"`
	State     string `json:"state" enum:"good,damaged,unchecked"`
	// Error says what is wrong, or why the archive could not be checked.
	Error string `json:"error"`
	// Issues and Pages are rows of the database, so the trash counts too.
	Issues int64 `json:"issues"`
	Pages  int64 `json:"pages"`
	Files  int64 `json:"files"`
	// Skipped names what was not checked: rows, when the archive does not say
	// how many there have to be, and load, when a dump was read but not loaded
	// into a database.
	Skipped []string `json:"skipped" enum:"rows,load"`

	// These are only for the command line and internal reuse.
	Kura          string `json:"-"`
	MadeAt        int64  `json:"-"`
	OtherKey      bool   `json:"-"`
	archiveSHA256 string
	loadTimedOut  bool
}

// checkState is stored in the settings, one for each place.
type checkState struct {
	BackupCheck
	// Name tells whether the state is still about the same folder or bucket.
	Name string `json:"name"`
	// LastGood is the newest archive without a fault. It is never deleted.
	LastGood string `json:"last_good,omitempty"`
	// LastGoodLoaded is true once LastGood was proven by loading its database
	// (or checking a SQLite file). False for records written before dumps were
	// loaded.
	LastGoodLoaded bool `json:"last_good_loaded,omitempty"`
	// ArchiveSHA256 is the checksum of Archive, so the same archive on disk and
	// in the bucket is loaded only once.
	ArchiveSHA256 string `json:"archive_sha256,omitempty"`
	// LoadTimedOut is true when loading Archive really ran and hit checkLoadLimit,
	// so the same archive in the bucket is not loaded a second time.
	LoadTimedOut bool `json:"load_timed_out,omitempty"`
}

type dumpTempFile interface {
	io.Reader
	io.Writer
	io.Seeker
	io.Closer
}

type dumpCheckResult struct {
	held       store.Contents
	hasHeld    bool
	skipReason string
	timedOut   bool
}

const diskFullSkipReason = "the dump was not loaded into a database: not enough free disk space"

// damage is a fault of the archive itself. Any other error only means that it
// could not be checked.
type damage struct{ error }

func (d damage) Unwrap() error { return d.error }

func damaged(format string, args ...any) error { return damage{fmt.Errorf(format, args...)} }

// CheckBackup reads an archive to its end and tells whether it can be restored.
func (s *Service) CheckBackup(ctx context.Context, source string) (BackupCheck, error) {
	removeCheckLeftovers(s.Cfg.DataDir)
	f, err := os.Open(source)
	if err != nil {
		return BackupCheck{}, err
	}
	defer f.Close()
	out := s.checkArchive(ctx, filepath.Base(source), func(context.Context) (io.ReadCloser, error) { return f, nil })
	return out, ctx.Err()
}

// CheckBackupInS3 is CheckBackup with an archive in the bucket for backups.
func (s *Service) CheckBackupInS3(ctx context.Context, name string) (BackupCheck, error) {
	if s.Archives == nil {
		return BackupCheck{}, ErrNoBackupBucket
	}
	removeCheckLeftovers(s.Cfg.DataDir)
	f, err := s.openInBucket(ctx, name)
	if err != nil {
		return BackupCheck{}, err
	}
	defer f.Close()
	out := s.checkArchive(ctx, name, func(context.Context) (io.ReadCloser, error) { return f, nil })
	return out, ctx.Err()
}

// source remembers why reading failed. That says nothing about the archive.
type source struct {
	ctx context.Context
	r   io.Reader
	err error
}

func (x *source) Read(p []byte) (int, error) {
	if x.err == nil {
		x.err = x.ctx.Err()
	}
	if x.err != nil {
		return 0, x.err
	}
	n, err := x.r.Read(p)
	if err != nil && err != io.EOF {
		x.err = err
	}
	return n, err
}

// checkArchive reads an archive as a stream and checks its database in a
// locked temporary folder in the data folder.
func (s *Service) checkArchive(ctx context.Context, name string, open func(ctx context.Context) (io.ReadCloser, error)) BackupCheck {
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	out := BackupCheck{Archive: name, State: checkGood, Skipped: []string{}}
	err := func() error {
		f, err := open(ctx)
		if err != nil {
			return err
		}
		defer f.Close()
		in := &source{ctx: ctx, r: f}
		sum := sha256.New()
		hashed := io.TeeReader(in, sum)
		err = s.readBack(ctx, in, hashed, sum, &out)
		if in.err != nil {
			return fmt.Errorf("the archive could not be read: %w", in.err)
		}
		return err
	}()
	out.CheckedAt = store.Now()
	if err != nil {
		out.State, out.Error = checkUnchecked, shorten(err.Error())
		if errors.As(err, new(damage)) {
			out.State = checkDamaged
		}
	}
	return out
}

func (s *Service) readBack(ctx context.Context, in *source, hashed io.Reader, archiveSum interface{ Sum([]byte) []byte }, out *BackupCheck) error {
	zipped, err := gzip.NewReader(hashed)
	if err != nil {
		return damaged("this is not a Kura backup: %w", err)
	}
	t := tar.NewReader(zipped)
	h, err := t.Next()
	if err != nil {
		return damaged("this is not a Kura backup: %w", err)
	}
	var m manifest
	if h.Name != manifestName || json.NewDecoder(io.LimitReader(t, 1<<20)).Decode(&m) != nil || m.Format != backupFormat {
		return damaged("this is not a Kura backup")
	}
	out.Kura, out.MadeAt = m.Kura, m.CreatedAt
	_, err = s.unseal("backup", m.KeyCheck)
	out.OtherKey = err != nil
	engine := store.Dialect(m.Engine)
	if known, err := store.Known(engine, m.Migration); err != nil {
		return err
	} else if m.Version != 1 || !known {
		return fmt.Errorf("the backup comes from Kura %s, which this version does not know", m.Kura)
	}

	// The archive has the database first, but it is tested last: that can take
	// long, and a storage does not wait for ever between two reads.
	work, err := os.MkdirTemp(s.Cfg.DataDir, backupCheckTemp)
	if err != nil {
		return err
	}
	lockFile, locked, err := tryLockFile(filepath.Join(work, "lock"), true)
	if err != nil || !locked {
		_ = os.RemoveAll(work)
		if err != nil {
			return err
		}
		return errors.New("could not lock the temporary check folder")
	}
	defer func() {
		unlockFile(lockFile)
		_ = os.RemoveAll(work)
	}()
	var database, dumpPath string
	var dumpRes dumpCheckResult
	there, broken := map[string]bool{}, 0
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return damaged("the archive is damaged: %w", err)
		}
		switch {
		case (h.Name == sqliteName || h.Name == dumpName) && database != "":
			return damaged("the archive has two databases")
		case h.Name == sqliteName:
			database = filepath.Join(work, sqliteName)
			if err := writeFile(database, func(w io.Writer) error { return copyEntry(w, t) }); err != nil {
				return err
			}
		case h.Name == dumpName:
			database = dumpName
			free, spaceErr := s.freeSpaceForCheck()
			need := dumpNeedBytes(h.Size, true)
			if spaceErr != nil || free < need {
				dumpRes = dumpCheckResult{skipReason: spaceSkipReason(free, need, spaceErr)}
				held, err := store.CheckDump(t, engine, m.Migration)
				if err != nil {
					return damaged("the database in the archive is damaged: %w", err)
				}
				dumpRes.held, dumpRes.hasHeld = held, true
			} else {
				candidate := filepath.Join(work, dumpName)
				var unpacked bool
				dumpRes, unpacked, err = s.unpackDump(t, candidate, engine, m.Migration)
				if err != nil {
					return err
				}
				if unpacked {
					dumpPath = candidate
				}
			}
		case strings.HasPrefix(h.Name, filesPrefix):
			sum := sha256.New()
			if err := copyEntry(sum, t); err != nil {
				return err
			}
			sha := path.Base(h.Name)
			if hex.EncodeToString(sum.Sum(nil)) != sha {
				broken++
			}
			there[sha] = true
			out.Files++
		}
	}
	// The checksum of the archive comes after the last entry.
	if _, err := io.Copy(io.Discard, zipped); err != nil {
		return damaged("the archive is damaged: %w", err)
	}
	// Finish hashing the full raw archive stream (including any trailing bytes).
	_, _ = io.Copy(io.Discard, hashed)
	if in.err != nil {
		return in.err
	}
	out.archiveSHA256 = hex.EncodeToString(archiveSum.Sum(nil))

	var held store.Contents
	switch database {
	case "":
		return damaged("the archive has no database")
	case dumpName:
		if dumpPath != "" {
			dumpRes, err = s.checkDumpFile(ctx, dumpPath, filepath.Join(work, sqliteName), engine, m.Migration)
			if err != nil {
				return err
			}
		}
		out.loadTimedOut = dumpRes.timedOut
		if m.Rows == nil {
			out.Skipped = append(out.Skipped, skippedRows)
		}
		if !dumpRes.hasHeld {
			if broken > 0 {
				return damaged("%d of the %d files in it are damaged", broken, out.Files)
			}
			out.Skipped = slices.Insert(out.Skipped, 0, skippedLoad)
			if dumpRes.skipReason == "" {
				dumpRes.skipReason = "the dump was not loaded into a database"
			}
			return errors.New(dumpRes.skipReason)
		}
		held = dumpRes.held
	default:
		if held, err = store.CheckFile(ctx, database, m.Migration); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return damaged("the database in the archive is damaged: %w", err)
		}
	}
	out.Issues, out.Pages = held.Rows["issues"], held.Rows["pages"]
	for _, table := range slices.Sorted(maps.Keys(m.Rows)) {
		if got := held.Rows[table]; got != m.Rows[table] {
			return damaged("%s has %d rows in the archive instead of %d", table, got, m.Rows[table])
		}
	}
	missing := 0
	for sha := range held.Files {
		if !there[sha] {
			missing++
		}
	}
	switch {
	case missing > 0 && broken > 0:
		return damaged("it lacks %d of the %d files that the database lists, and %d in it are damaged", missing, len(held.Files), broken)
	case missing > 0:
		return damaged("it lacks %d of the %d files that the database lists", missing, len(held.Files))
	case broken > 0:
		return damaged("%d of the %d files in it are damaged", broken, out.Files)
	}
	if dumpRes.skipReason != "" {
		out.Skipped = slices.Insert(out.Skipped, 0, skippedLoad)
		return errors.New(dumpRes.skipReason)
	}
	return nil
}

func (s *Service) openDumpTemp(path string, flag int, perm os.FileMode) (dumpTempFile, error) {
	if s.checkOpenDump != nil {
		return s.checkOpenDump(path, flag, perm)
	}
	return os.OpenFile(path, flag, perm)
}

// unpackDump writes the dump entry to dumpPath. If the disk runs full partway
// through, it checks the full dump stream by chaining the partial file, any
// unwritten chunk, and the remainder of t, then removes dumpPath so the rest
// of the archive can still be checked without retrying the unpack every hour.
func (s *Service) unpackDump(t io.Reader, dumpPath string, engine store.Dialect, version string) (dumpCheckResult, bool, error) {
	f, err := s.openDumpTemp(dumpPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if store.IsDiskFull(err) {
			held, checkErr := store.CheckDump(t, engine, version)
			if checkErr != nil {
				return dumpCheckResult{}, false, damaged("the database in the archive is damaged: %w", checkErr)
			}
			return dumpCheckResult{held: held, hasHeld: true, skipReason: diskFullSkipReason}, false, nil
		}
		return dumpCheckResult{}, false, err
	}
	in := &source{ctx: context.Background(), r: t}
	buf := make([]byte, 32<<10)
	for {
		nr, rerr := in.Read(buf)
		if nr > 0 {
			nw, werr := f.Write(buf[:nr])
			if werr != nil {
				if !store.IsDiskFull(werr) {
					_ = f.Close()
					_ = os.Remove(dumpPath)
					return dumpCheckResult{}, false, werr
				}
				if rerr != nil && !errors.Is(rerr, io.EOF) {
					_ = f.Close()
					_ = os.Remove(dumpPath)
					return dumpCheckResult{}, false, damaged("the archive is damaged: %w", rerr)
				}
				res, err := checkPartialDump(f, dumpPath, buf[nw:nr], t, engine, version)
				return res, false, err
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = f.Close()
			_ = os.Remove(dumpPath)
			return dumpCheckResult{}, false, damaged("the archive is damaged: %w", rerr)
		}
	}
	if err := f.Close(); err != nil {
		if store.IsDiskFull(err) {
			res, checkErr := s.checkUnpackedDumpText(dumpPath, engine, version)
			_ = os.Remove(dumpPath)
			return res, false, checkErr
		}
		_ = os.Remove(dumpPath)
		return dumpCheckResult{}, false, err
	}
	return dumpCheckResult{}, true, nil
}

func checkPartialDump(f dumpTempFile, dumpPath string, unwritten []byte, rest io.Reader, engine store.Dialect, version string) (dumpCheckResult, error) {
	if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
		_ = f.Close()
		_ = os.Remove(dumpPath)
		if err := copyEntry(io.Discard, rest); err != nil {
			return dumpCheckResult{}, err
		}
		return dumpCheckResult{skipReason: diskFullSkipReason}, nil
	}
	local := &source{ctx: context.Background(), r: f}
	held, checkErr := store.CheckDump(io.MultiReader(local, bytes.NewReader(unwritten), rest), engine, version)
	_ = f.Close()
	_ = os.Remove(dumpPath)
	if checkErr != nil {
		if local.err != nil {
			if err := copyEntry(io.Discard, rest); err != nil {
				return dumpCheckResult{}, err
			}
			return dumpCheckResult{skipReason: diskFullSkipReason}, nil
		}
		return dumpCheckResult{}, damaged("the database in the archive is damaged: %w", checkErr)
	}
	return dumpCheckResult{held: held, hasHeld: true, skipReason: diskFullSkipReason}, nil
}

func (s *Service) checkUnpackedDumpText(dumpPath string, engine store.Dialect, version string) (dumpCheckResult, error) {
	res := dumpCheckResult{skipReason: diskFullSkipReason}
	f, err := s.openDumpTemp(dumpPath, os.O_RDONLY, 0)
	if err != nil {
		return res, nil
	}
	defer f.Close()
	held, checkErr := store.CheckDump(f, engine, version)
	if checkErr != nil {
		if store.IsDumpError(checkErr) {
			return dumpCheckResult{}, damaged("the database in the archive is damaged: %w", checkErr)
		}
		return res, nil
	}
	res.held, res.hasHeld = held, true
	return res, nil
}

func (s *Service) checkDumpFile(ctx context.Context, dumpPath, dbPath string, engine store.Dialect, version string) (dumpCheckResult, error) {
	info, err := os.Stat(dumpPath)
	if err != nil {
		return dumpCheckResult{skipReason: fmt.Sprintf("the dump was not loaded into a database: %v", err)}, nil
	}
	var res dumpCheckResult
	free, spaceErr := s.freeSpaceForCheck()
	need := dumpNeedBytes(info.Size(), false)
	if spaceErr != nil || free < need {
		res.skipReason = spaceSkipReason(free, need, spaceErr)
	} else {
		limit := s.loadLimit()
		loadCtx, cancel := context.WithTimeout(ctx, limit)
		held, loadErr := s.loadDumpForCheck(loadCtx, dumpPath, dbPath, engine, version)
		cancel()
		if loadErr == nil {
			return dumpCheckResult{held: held, hasHeld: true}, nil
		}
		if ctx.Err() != nil {
			return dumpCheckResult{}, ctx.Err()
		}
		if store.IsDumpError(loadErr) {
			return dumpCheckResult{}, damaged("the database in the archive is damaged: %w", loadErr)
		}
		switch {
		case errors.Is(loadCtx.Err(), context.DeadlineExceeded) || errors.Is(loadErr, context.DeadlineExceeded):
			res.skipReason = fmt.Sprintf("the dump was not loaded into a database: loading took longer than %s", limit)
			res.timedOut = true
		case store.IsDiskFull(loadErr):
			res.skipReason = diskFullSkipReason
		default:
			res.skipReason = fmt.Sprintf("the dump was not loaded into a database: %v", loadErr)
		}
	}
	// Still validate the dump text so damage wins over an unchecked load.
	f, openErr := s.openDumpTemp(dumpPath, os.O_RDONLY, 0)
	if openErr != nil {
		return res, nil
	}
	defer f.Close()
	held, checkErr := store.CheckDump(f, engine, version)
	if checkErr != nil {
		if store.IsDumpError(checkErr) {
			return dumpCheckResult{}, damaged("the database in the archive is damaged: %w", checkErr)
		}
		return res, nil
	}
	res.held, res.hasHeld = held, true
	return res, nil
}

func (s *Service) loadDumpForCheck(ctx context.Context, dumpPath, dbPath string, engine store.Dialect, version string) (store.Contents, error) {
	if s.checkDumpLoad != nil {
		return s.checkDumpLoad(ctx, dumpPath, dbPath, engine, version)
	}
	f, err := os.Open(dumpPath)
	if err != nil {
		return store.Contents{}, err
	}
	defer f.Close()
	return store.CheckDumpInto(ctx, f, dbPath, engine, version)
}

func (s *Service) freeSpaceForCheck() (uint64, error) {
	if s.checkFreeSpace != nil {
		return s.checkFreeSpace()
	}
	return 0, errors.New("free disk space check is not configured")
}

func (s *Service) loadLimit() time.Duration {
	if s.checkLoadLimit > 0 {
		return s.checkLoadLimit
	}
	return defaultCheckLoadLimit
}

func dumpNeedBytes(size int64, includeDump bool) uint64 {
	if size < 0 {
		size = 0
	}
	mult := uint64(2)
	if includeDump {
		mult = 3
	}
	s := uint64(size)
	if s > (math.MaxUint64-loadReserveBytes)/mult {
		return math.MaxUint64
	}
	return s*mult + loadReserveBytes
}

func spaceSkipReason(free, need uint64, err error) string {
	if err != nil {
		return fmt.Sprintf("the dump was not loaded into a database: could not check free disk space: %v", err)
	}
	return fmt.Sprintf("the dump was not loaded into a database: not enough free disk space (%s free, %s needed)", formatByteSize(free), formatByteSize(need))
}

func formatByteSize(n uint64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// removeCheckLeftovers deletes temporary check folders left behind by a crash.
// Folders still locked by a live check (including kura backup --check) are left alone.
func removeCheckLeftovers(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), backupCheckTemp) || !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		full := filepath.Join(dir, e.Name())
		lockPath := filepath.Join(full, "lock")
		f, locked, err := tryLockFile(lockPath, false)
		if errors.Is(err, os.ErrNotExist) {
			if info, statErr := e.Info(); statErr == nil && time.Since(info.ModTime()) > checkTempOrphanAge {
				_ = os.RemoveAll(full)
			}
			continue
		}
		if err != nil || !locked {
			continue
		}
		unlockFile(f)
		_ = os.RemoveAll(full)
	}
}

// copyEntry copies one entry of an archive. What fails on the side of the
// archive is a damage, unlike a full disk.
func copyEntry(w io.Writer, entry io.Reader) error {
	in := &source{ctx: context.Background(), r: entry}
	_, err := io.Copy(w, in)
	if in.err != nil {
		return damaged("the archive is damaged: %w", in.err)
	}
	return err
}

func (s *Service) checkState(ctx context.Context, place string) (checkState, error) {
	name, state := s.placeName(place), checkState{}
	raw, err := setting(ctx, s.DB.Q(), "backup_check_"+place, "{}")
	if err == nil {
		err = json.Unmarshal([]byte(raw), &state)
	}
	if err != nil || state.Name != name {
		return checkState{Name: name}, err
	}
	return state, nil
}

func wasLoaded(c BackupCheck) bool {
	return c.State == checkGood && !slices.Contains(c.Skipped, skippedLoad)
}

func checkFinished(c BackupCheck) bool {
	return c.State == checkDamaged ||
		wasLoaded(c) ||
		(c.State == checkUnchecked && slices.Contains(c.Skipped, skippedLoad))
}

func reusableCheck(c checkState, archive string) bool {
	if c.Archive != archive || c.ArchiveSHA256 == "" {
		return false
	}
	return c.State == checkDamaged || wasLoaded(c.BackupCheck) || c.LoadTimedOut
}

func (s *Service) matchesArchive(ctx context.Context, open func(ctx context.Context) (io.ReadCloser, error), wantSHA string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	f, err := open(ctx)
	if err != nil {
		return false, err
	}
	defer f.Close()
	in := &source{ctx: ctx, r: f}
	sum := sha256.New()
	if _, err := io.Copy(sum, in); err != nil {
		return false, fmt.Errorf("the archive could not be read: %w", in.err)
	}
	if in.err != nil {
		return false, fmt.Errorf("the archive could not be read: %w", in.err)
	}
	return hex.EncodeToString(sum.Sum(nil)) == wantSHA, nil
}

// checkNightly reads the backup of today back, once unless it stopped for a
// transient read error or was saved before dumps were loaded, and returns the
// newest archive that is known to be good. made tells that the archive is new.
// When reuse holds a completed check from disk for the same archive name and
// its checksum matches, the result is taken over without loading again.
func (s *Service) checkNightly(ctx context.Context, place, archive string, made bool, open func(ctx context.Context) (io.ReadCloser, error), reuse *checkState) (string, error) {
	removeCheckLeftovers(s.Cfg.DataDir)
	state, err := s.checkState(ctx, place)
	if err != nil {
		return "", err
	}
	if !made && state.Archive == archive && checkFinished(state.BackupCheck) {
		return state.LastGood, nil
	}
	// Left behind by a crash.
	removeLeftovers(s.Cfg.DataDir)
	var result BackupCheck
	reused := false
	if reuse != nil && reusableCheck(*reuse, archive) {
		match, readErr := s.matchesArchive(ctx, open, reuse.ArchiveSHA256)
		if readErr != nil {
			if ctx.Err() != nil {
				return state.LastGood, ctx.Err()
			}
			result = BackupCheck{Archive: archive, CheckedAt: store.Now(), State: checkUnchecked, Error: shorten(readErr.Error()), Skipped: []string{}}
			reused = true
		} else if match {
			result = reuse.BackupCheck
			result.CheckedAt = store.Now()
			result.archiveSHA256 = reuse.ArchiveSHA256
			result.loadTimedOut = reuse.LoadTimedOut
			reused = true
		}
	}
	if !reused {
		result = s.checkArchive(ctx, archive, open)
	}
	state.BackupCheck = result
	state.ArchiveSHA256 = result.archiveSHA256
	state.LoadTimedOut = result.loadTimedOut
	// An interrupted check is repeated after the next start.
	if ctx.Err() != nil {
		return state.LastGood, ctx.Err()
	}
	if wasLoaded(state.BackupCheck) {
		state.LastGood = archive
		state.LastGoodLoaded = true
		s.Log.Info("read the nightly backup back", "place", place, "name", archive, "issues", state.Issues, "pages", state.Pages, "files", state.Files, "reused", reused)
	} else {
		if state.State == checkDamaged && state.LastGood == archive {
			state.LastGood = ""
			state.LastGoodLoaded = false
		}
		s.Log.Warn("the nightly backup is not known to be good", "place", place, "name", archive, "state", state.State, "err", state.Error)
	}
	return state.LastGood, saveSetting(ctx, s.DB.Q(), "backup_check_"+place, toJSON(state))
}

// trouble says what is wrong with the backups of a place, if anything. good is
// true only when the newest backup was read back without a fault; in between
// nothing is known yet. started is when the server began to look after them.
func trouble(b backupState, c checkState, now, started time.Time) (problem string, good bool) {
	late := func(at int64) bool {
		since := time.UnixMilli(at)
		if at == 0 {
			since = started
		}
		return now.Sub(since) > backupPatience
	}
	switch {
	case b.Error != "":
		return troubleFailed, false
	case late(b.SuccessAt):
		return troubleLate, false
	case c.State == checkDamaged || c.State == checkUnchecked:
		return c.State, false
	case c.State == checkGood && slices.Contains(c.Skipped, skippedLoad):
		// Written by an older version that could not load dumps yet; wait for
		// this version's turn, but still bound by the age of the check.
		if now.Sub(started) > backupPatience || late(c.CheckedAt) {
			return checkUnchecked, false
		}
		return "", false
	case late(c.CheckedAt):
		return checkUnchecked, false
	}
	return "", b.SuccessAt != 0 && c.State == checkGood && c.Archive == b.Archive
}

// backupAlarm is stored in the settings, one for each place whose trouble the
// administrators know.
type backupAlarm struct {
	Name string `json:"name"`
	At   int64  `json:"at"`
}

// WatchBackups tells the administrators once when something is wrong with the
// nightly backups of a place, and once when they are good again. It has to run
// apart from the backups, so that it also notices one that never ends.
func (s *Service) WatchBackups(ctx context.Context) error {
	places, err := s.backupPlaces(ctx)
	if err != nil || len(places) == 0 {
		return err
	}
	q := s.DB.Q()
	before, err := setting(ctx, q, "backup_alarm", "{}")
	if err != nil {
		return err
	}
	alarms := map[string]backupAlarm{}
	if err := json.Unmarshal([]byte(before), &alarms); err != nil {
		return err
	}
	type news struct {
		kind  string
		place BackupPlace
	}
	var all []news
	for _, p := range places {
		alarm, told := alarms[p.Place]
		if told && alarm.Name != p.Name {
			delete(alarms, p.Place)
			told = false
		}
		switch {
		case p.Problem != "" && !told:
			alarms[p.Place] = backupAlarm{p.Name, store.Now()}
			all = append(all, news{noticeBackupFailed, p})
		case p.good && told:
			delete(alarms, p.Place)
			all = append(all, news{noticeBackupGood, p})
		}
	}
	after := toJSON(alarms)
	if after == before {
		return nil
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		// While one server takes over from another both may be here.
		if err := q.Exec(ctx, `INSERT INTO settings (key, value) VALUES ('backup_alarm', '{}') ON CONFLICT (key) DO NOTHING`); err != nil {
			return err
		}
		if n, err := q.ExecN(ctx, `UPDATE settings SET value = ? WHERE key = 'backup_alarm' AND value = ?`, after, before); err != nil || n == 0 {
			return err
		}
		for _, n := range all {
			details := map[string]any{"place": n.place.Place, "name": n.place.Name}
			if n.kind == noticeBackupFailed {
				details["problem"], details["error"] = n.place.Problem, n.place.reason()
			}
			if err := s.tellAdmins(ctx, q, n.kind, details, func(installation string, u User) Mail {
				return backupMail(installation, *u.Email, u.Locale, s.Cfg.BaseURL+"/settings/admin/system", n.kind, n.place)
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// tellAdmins puts a notice into the inbox of every administrator and mails it to those
// whose address is confirmed.
func (s *Service) tellAdmins(ctx context.Context, q *store.Q, kind string, details map[string]any, mail func(installation string, u User) Mail) error {
	set, err := s.settings(ctx, q)
	if err != nil {
		return err
	}
	var admins []User
	if err := q.Select(ctx, &admins, `SELECT * FROM users WHERE is_admin AND disabled_at IS NULL AND kind = 'human' ORDER BY id`); err != nil {
		return err
	}
	for _, u := range admins {
		if err := s.addNotice(ctx, q, u.ID, kind, details); err != nil {
			return err
		}
		if s.Cfg.SMTPURL == "" || u.Email == nil || u.VerifiedAt == nil {
			continue
		}
		if err := s.enqueue(ctx, q, "mail", mail(set.title(), u)); err != nil {
			return err
		}
	}
	return nil
}

// reason is the message behind the problem. A late backup has none.
func (p BackupPlace) reason() string {
	switch {
	case p.Problem == troubleFailed:
		return p.LastError
	case p.Check != nil && p.Problem == p.Check.State:
		return p.Check.Error
	case p.Check != nil && p.Problem == checkUnchecked && slices.Contains(p.Check.Skipped, skippedLoad):
		return "the dump was not loaded into a database"
	}
	return ""
}

// backupTexts are the subject and the parts of the mails about backups.
var backupTexts = map[string]map[string]string{
	"en": {
		noticeBackupFailed: "The nightly backup of %s needs attention", noticeBackupGood: "The nightly backup of %s is good again",
		placeDisk: "The nightly backup in the folder %s", placeS3: "The nightly backup in the S3 bucket %s",
		"good": " was made and read back without a fault.", troubleFailed: " failed.", troubleLate: " has not been made for more than 36 hours.",
		checkDamaged: " was read back and is damaged or not complete.", checkUnchecked: " could not be checked, so nobody knows whether it can be restored.",
	},
	"tr": {
		noticeBackupFailed: "%s: gecelik backup ilgi bekliyor", noticeBackupGood: "%s: gecelik backup yeniden sağlam",
		placeDisk: "%s klasöründeki gecelik backup", placeS3: "%s S3 bucket'ındaki gecelik backup",
		"good": " alındı ve geri okunduğunda hata çıkmadı.", troubleFailed: " başarısız oldu.", troubleLate: " 36 saatten uzun süredir alınmadı.",
		checkDamaged: " geri okundu; hasarlı ya da eksik çıktı.", checkUnchecked: " kontrol edilemedi, bu yüzden geri yüklenip yüklenemeyeceği bilinmiyor.",
	},
}

func backupMail(installation, to, locale, link, kind string, p BackupPlace) Mail {
	lang := "en"
	if locale == "tr" {
		lang = "tr"
	}
	texts := backupTexts[lang]
	what := "good"
	heading, button := "Backup is good again", "Open the administration"
	if lang == "tr" {
		heading, button = "Backup yeniden sağlam", "Yönetimi aç"
	}
	if kind == noticeBackupFailed {
		what = p.Problem
		heading = "Backup needs attention"
		if lang == "tr" {
			heading = "Backup ilgi bekliyor"
		}
	}
	text := fmt.Sprintf(texts[p.Place], p.Name) + texts[what]
	sentence := fmt.Sprintf(texts[p.Place], unlinked(p.Name)) + texts[what]
	quote := ""
	if reason := p.reason(); reason != "" && kind == noticeBackupFailed {
		text += "\n\n" + reason
		quote = unlinked(reason)
	}
	return Mail{
		To:      to,
		Subject: fmt.Sprintf(texts[kind], installation),
		Text:    text + "\n\n" + link + "\n",
		HTML: &mailer.Content{
			Lang:         lang,
			Installation: installation,
			Heading:      heading,
			Paragraphs:   []string{sentence},
			Quote:        quote,
			ButtonLabel:  button,
			ButtonURL:    link,
		},
	}
}

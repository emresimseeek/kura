package service

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestCheckBackup(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.fill()
		must(e.AddFile(ctx, e.owner, "NOVA-1", "", "notes.txt", strings.NewReader("attached")))(t)
		target := filepath.Join(t.TempDir(), "kura.tar.gz")
		must(e.Backup(ctx, target))(t)
		raw := must(os.ReadFile(target))(t)
		check := func(r io.Reader) BackupCheck {
			t.Helper()
			return e.checkArchive(ctx, "kura.tar.gz", func(context.Context) (io.ReadCloser, error) { return io.NopCloser(r), nil })
		}

		c := must(e.CheckBackup(ctx, target))(t)
		if c.State != checkGood || c.Error != "" || c.OtherKey || int(c.Files) != e.blobs() ||
			int(c.Issues) != e.count(`SELECT COUNT(*) FROM issues`) || int(c.Pages) != e.count(`SELECT COUNT(*) FROM pages`) {
			t.Errorf("a whole backup: %+v", c)
		}
		if len(c.Skipped) != 0 {
			t.Errorf("not checked: %v", c.Skipped)
		}

		flipped := bytes.Clone(raw)
		// In the checksum of the content: some bits of packed data can change without changing the content.
		flipped[len(flipped)-8] ^= 1
		for name, r := range map[string]io.Reader{
			"cut":        bytes.NewReader(raw[:len(raw)-20]),
			"flipped":    bytes.NewReader(flipped),
			"not an one": strings.NewReader("hello"),
		} {
			if c := check(r); c.State != checkDamaged || c.Error == "" {
				t.Errorf("%s: %+v", name, c)
			}
		}
		// A storage that breaks off says nothing about the archive.
		broken := io.MultiReader(bytes.NewReader(raw[:len(raw)/2]), iotest.ErrReader(errors.New("connection reset")))
		if c := check(broken); c.State != checkUnchecked || !strings.Contains(c.Error, "connection reset") {
			t.Errorf("broken off: %+v", c)
		}

		// A file that the database lists and the storage has lost.
		var sha string
		e.ok(e.DB.Q().Get(ctx, &sha, `SELECT MIN(sha256) FROM files`))
		e.ok(filepath.WalkDir(e.Cfg.DataDir, func(path string, _ fs.DirEntry, err error) error {
			if err == nil && filepath.Base(path) == sha {
				return os.Remove(path)
			}
			return err
		}))
		must(e.Backup(ctx, target))(t)
		if c := must(e.CheckBackup(ctx, target))(t); c.State != checkDamaged || !strings.Contains(c.Error, "lacks 1 of") {
			t.Errorf("with a lost file: %+v", c)
		}
		if left, _ := filepath.Glob(filepath.Join(e.Cfg.DataDir, backupCheckTemp+"*")); len(left) > 0 {
			t.Errorf("the checks left %v behind", left)
		}
		if left, _ := filepath.Glob(filepath.Join(e.Cfg.DataDir, backupTemp+"*")); len(left) > 0 {
			t.Errorf("the backups left %v behind", left)
		}
	})
}

func makeDumpArchive(t *testing.T, e *env, path string, mutate func(dump string) string) {
	t.Helper()
	ctx := t.Context()
	version := must(e.DB.Version(ctx))(t)
	var raw bytes.Buffer
	rows := must(e.DB.CountedDump(ctx, &raw))(t)
	dump := raw.String()
	if mutate != nil {
		dump = mutate(dump)
	}
	m := manifest{
		Format: backupFormat, Version: 1, Kura: e.Version, CreatedAt: store.Now(),
		Engine: string(e.DB.Dialect), Migration: version, KeyCheck: e.seal("backup", backupFormat), Rows: rows,
	}
	mBytes, err := json.Marshal(m)
	e.ok(err)
	f, err := os.Create(path)
	e.ok(err)
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	e.ok(tw.WriteHeader(tarHeader(manifestName, int64(len(mBytes)), m.CreatedAt)))
	_, err = tw.Write(mBytes)
	e.ok(err)
	e.ok(tw.WriteHeader(tarHeader(dumpName, int64(len(dump)), m.CreatedAt)))
	_, err = tw.Write([]byte(dump))
	e.ok(err)
	e.ok(e.Files.List(ctx, func(sha string, mod time.Time, _ int64) error {
		blob, err := e.Files.Open(ctx, sha)
		if err != nil {
			return err
		}
		defer blob.Close()
		return addContent(tw, filesPrefix+sha[:2]+"/"+sha, blob, blob.Size(), mod)
	}))
	e.ok(tw.Close())
	e.ok(gz.Close())
}

func TestCheckBackupDumpMissingRef(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.fill()
		target := filepath.Join(t.TempDir(), "broken-ref.tar.gz")
		makeDumpArchive(t, e, target, func(dump string) string {
			head := `{"table":"project_talks"`
			before, talks, ok := strings.Cut(dump, head)
			if !ok {
				t.Fatal("the dump has no chats")
			}
			columns, rows, _ := strings.Cut(talks, "\n")
			_, rest, _ := strings.Cut(rows, "\n{")
			return before + head + columns + "\n{" + rest
		})
		c := must(e.CheckBackup(ctx, target))(t)
		if c.State != checkDamaged {
			t.Fatalf("missing reference check = %+v, want damaged", c)
		}
		if !strings.Contains(c.Error, "agent_jobs") && !strings.Contains(c.Error, "questions") {
			t.Fatalf("missing reference error does not name the table: %q", c.Error)
		}
		if left, _ := filepath.Glob(filepath.Join(e.Cfg.DataDir, backupCheckTemp+"*")); len(left) > 0 {
			t.Errorf("the checks left %v behind", left)
		}
	})
}

func TestBackupCheckNoRoomOrTime(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.BackupDir = t.TempDir()
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		admin := e.owner
		admin.IsAdmin = true
		e.fill()
		archive := "kura-nightly-2026-12-30.tar.gz"
		target := filepath.Join(e.Cfg.BackupDir, archive)
		makeDumpArchive(t, e, target, nil)
		open := func(context.Context) (io.ReadCloser, error) { return os.Open(target) }
		e.ok(e.saveBackupState(ctx, placeDisk, archive, store.Now(), nil))

		// No room: unchecked with skipped load, notice goes out, no hourly reload.
		loads := 0
		e.checkFreeSpace = func() (uint64, error) { return 100, nil }
		e.checkDumpLoad = func(ctx context.Context, dumpPath, dbPath string, engine store.Dialect, version string) (store.Contents, error) {
			loads++
			return store.Contents{}, nil
		}
		must(e.checkNightly(ctx, placeDisk, archive, true, open, nil))(t)
		state := must(e.checkState(ctx, placeDisk))(t)
		if state.State != checkUnchecked || !slices.Equal(state.Skipped, []string{skippedLoad}) || !strings.Contains(state.Error, "not enough free disk space") {
			t.Fatalf("no room state = %+v", state)
		}
		if loads != 0 {
			t.Fatalf("expected 0 loads without room, got %d", loads)
		}
		e.ok(e.WatchBackups(ctx))
		inbox := must(e.Notifications(ctx, admin, NotificationQuery{}))(t).Items
		var failed []Notification
		for _, n := range inbox {
			if n.Event.Kind == noticeBackupFailed {
				failed = append(failed, n)
			}
		}
		if len(failed) != 1 || failed[0].Details["problem"] != checkUnchecked || !strings.Contains(failed[0].Details["error"].(string), "not enough free disk space") {
			t.Fatalf("expected backup.failed unchecked notice, got %+v", failed)
		}
		beforeAt := state.CheckedAt
		must(e.checkNightly(ctx, placeDisk, archive, false, open, nil))(t)
		if after := must(e.checkState(ctx, placeDisk))(t); after.CheckedAt != beforeAt || loads != 0 {
			t.Fatalf("no room check should not retry: before=%d after=%d loads=%d", beforeAt, after.CheckedAt, loads)
		}

		// Damaged archive still reports damaged even without room to load.
		damagedTarget := filepath.Join(e.Cfg.BackupDir, "damaged.tar.gz")
		makeDumpArchive(t, e, damagedTarget, func(dump string) string {
			return strings.Replace(dump, `{"table":"users"`, `{"table":"missing_users"`, 1)
		})
		if c := must(e.CheckBackup(ctx, damagedTarget))(t); c.State != checkDamaged {
			t.Fatalf("damaged without room = %+v, want damaged", c)
		}

		// Timeout: unchecked with skipped load, notice goes out, no hourly reload.
		archive2 := "kura-nightly-2026-12-31.tar.gz"
		target2 := filepath.Join(e.Cfg.BackupDir, archive2)
		makeDumpArchive(t, e, target2, nil)
		open2 := func(context.Context) (io.ReadCloser, error) { return os.Open(target2) }
		e.checkFreeSpace = func() (uint64, error) { return 1 << 40, nil }
		e.checkDumpLoad = func(ctx context.Context, dumpPath, dbPath string, engine store.Dialect, version string) (store.Contents, error) {
			loads++
			return store.Contents{}, context.DeadlineExceeded
		}
		must(e.checkNightly(ctx, placeDisk, archive2, true, open2, nil))(t)
		state = must(e.checkState(ctx, placeDisk))(t)
		if state.State != checkUnchecked || !slices.Equal(state.Skipped, []string{skippedLoad}) || !strings.Contains(state.Error, "took longer than") || loads != 1 {
			t.Fatalf("timeout state = %+v, loads = %d", state, loads)
		}
		beforeAt = state.CheckedAt
		must(e.checkNightly(ctx, placeDisk, archive2, false, open2, nil))(t)
		if after := must(e.checkState(ctx, placeDisk))(t); after.CheckedAt != beforeAt || loads != 1 {
			t.Fatalf("timeout check should not retry: before=%d after=%d loads=%d", beforeAt, after.CheckedAt, loads)
		}

		// A pre-upgrade good record with skipped load is rechecked once.
		e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{
			Name:     e.Cfg.BackupDir,
			LastGood: "kura-nightly-2026-12-29.tar.gz",
			BackupCheck: BackupCheck{
				Archive: archive2, CheckedAt: store.Now(), State: checkGood, Skipped: []string{skippedLoad},
			},
		})))
		e.checkDumpLoad = nil
		good := must(e.checkNightly(ctx, placeDisk, archive2, false, open2, nil))(t)
		state = must(e.checkState(ctx, placeDisk))(t)
		if state.State != checkGood || len(state.Skipped) != 0 || !state.LastGoodLoaded || good != archive2 {
			t.Fatalf("legacy recheck = %+v, good = %q", state, good)
		}

		// Real loader stopped by a very short checkLoadLimit: unchecked, not damaged, folder deleted.
		e.checkLoadLimit = time.Nanosecond
		e.checkDumpLoad = nil
		c := must(e.CheckBackup(ctx, target2))(t)
		if c.State != checkUnchecked || !slices.Equal(c.Skipped, []string{skippedLoad}) || !strings.Contains(c.Error, "took longer than") || !c.loadTimedOut {
			t.Fatalf("real loader timeout = %+v", c)
		}
		if left, _ := filepath.Glob(filepath.Join(e.Cfg.DataDir, backupCheckTemp+"*")); len(left) > 0 {
			t.Fatalf("real loader timeout left %v behind", left)
		}
		e.checkLoadLimit = defaultCheckLoadLimit

		// Disk full during load: unchecked with skipped load, no hourly retry.
		archive3 := "kura-nightly-2027-01-01.tar.gz"
		target3 := filepath.Join(e.Cfg.BackupDir, archive3)
		makeDumpArchive(t, e, target3, nil)
		open3 := func(context.Context) (io.ReadCloser, error) { return os.Open(target3) }
		loads = 0
		e.checkDumpLoad = func(context.Context, string, string, store.Dialect, string) (store.Contents, error) {
			loads++
			return store.Contents{}, syscall.ENOSPC
		}
		must(e.checkNightly(ctx, placeDisk, archive3, true, open3, nil))(t)
		state = must(e.checkState(ctx, placeDisk))(t)
		if state.State != checkUnchecked || !slices.Equal(state.Skipped, []string{skippedLoad}) || !strings.Contains(state.Error, "not enough free disk space") || state.LoadTimedOut || loads != 1 {
			t.Fatalf("load ENOSPC state = %+v, loads = %d", state, loads)
		}
		beforeAt = state.CheckedAt
		must(e.checkNightly(ctx, placeDisk, archive3, false, open3, nil))(t)
		if after := must(e.checkState(ctx, placeDisk))(t); after.CheckedAt != beforeAt || loads != 1 {
			t.Fatalf("load ENOSPC should not retry: before=%d after=%d loads=%d", beforeAt, after.CheckedAt, loads)
		}

		// Local os.Open failure before secondary CheckDump: unchecked, never damaged "has 0 rows".
		e.checkDumpLoad = func(_ context.Context, dumpPath, _ string, _ store.Dialect, _ string) (store.Contents, error) {
			_ = os.Remove(dumpPath)
			return store.Contents{}, errors.New("temp db error")
		}
		if c := must(e.CheckBackup(ctx, target3))(t); c.State != checkUnchecked || !slices.Equal(c.Skipped, []string{skippedLoad}) || !strings.Contains(c.Error, "temp db error") {
			t.Fatalf("missing dump on second read = %+v", c)
		}

		// Local I/O error during secondary CheckDump: unchecked, never damaged.
		e.checkDumpLoad = func(context.Context, string, string, store.Dialect, string) (store.Contents, error) {
			return store.Contents{}, errors.New("temp db error")
		}
		e.checkOpenDump = func(path string, flag int, perm os.FileMode) (dumpTempFile, error) {
			f, err := os.OpenFile(path, flag, perm)
			if err != nil {
				return nil, err
			}
			if flag == os.O_RDONLY {
				return &failAfterReadFile{File: f, limit: 20, err: syscall.EIO}, nil
			}
			return f, nil
		}
		if c := must(e.CheckBackup(ctx, target3))(t); c.State != checkUnchecked || !slices.Equal(c.Skipped, []string{skippedLoad}) || !strings.Contains(c.Error, "temp db error") {
			t.Fatalf("I/O error on second read = %+v", c)
		}

		// Disk full mid-unpack on a valid archive: unchecked with skipped load, no hourly retry, folder cleaned.
		e.checkDumpLoad = nil
		e.checkOpenDump = func(path string, flag int, perm os.FileMode) (dumpTempFile, error) {
			f, err := os.OpenFile(path, flag, perm)
			if err != nil {
				return nil, err
			}
			return &failAfterWriteFile{File: f, limit: 150, err: syscall.ENOSPC}, nil
		}
		archive4 := "kura-nightly-2027-01-02.tar.gz"
		target4 := filepath.Join(e.Cfg.BackupDir, archive4)
		makeDumpArchive(t, e, target4, nil)
		open4 := func(context.Context) (io.ReadCloser, error) { return os.Open(target4) }
		must(e.checkNightly(ctx, placeDisk, archive4, true, open4, nil))(t)
		state = must(e.checkState(ctx, placeDisk))(t)
		if state.State != checkUnchecked || !slices.Equal(state.Skipped, []string{skippedLoad}) || !strings.Contains(state.Error, "not enough free disk space") || state.LoadTimedOut {
			t.Fatalf("unpack ENOSPC state = %+v", state)
		}
		beforeAt = state.CheckedAt
		must(e.checkNightly(ctx, placeDisk, archive4, false, open4, nil))(t)
		if after := must(e.checkState(ctx, placeDisk))(t); after.CheckedAt != beforeAt {
			t.Fatalf("unpack ENOSPC should not retry: before=%d after=%d", beforeAt, after.CheckedAt)
		}
		if left, _ := filepath.Glob(filepath.Join(e.Cfg.DataDir, backupCheckTemp+"*")); len(left) > 0 {
			t.Fatalf("unpack ENOSPC left %v behind", left)
		}

		// Disk full mid-unpack on a damaged archive (fault after split point) still reports damaged.
		badAfterSplit := filepath.Join(e.Cfg.BackupDir, "bad-after-split.tar.gz")
		makeDumpArchive(t, e, badAfterSplit, func(dump string) string {
			i := strings.LastIndex(dump, `{"table":"`)
			return dump[:i] + `{"table":"unknown_tail","columns":["id"]}` + "\n"
		})
		if c := must(e.CheckBackup(ctx, badAfterSplit))(t); c.State != checkDamaged {
			t.Fatalf("unpack ENOSPC on damaged archive = %+v, want damaged", c)
		}
		// Valid dump with corrupted archive trailer still reports damaged after ENOSPC mid-unpack.
		raw4 := must(os.ReadFile(target4))(t)
		raw4[len(raw4)-8] ^= 1
		badTrailer := filepath.Join(e.Cfg.BackupDir, "bad-trailer.tar.gz")
		e.ok(os.WriteFile(badTrailer, raw4, 0o600))
		if c := must(e.CheckBackup(ctx, badTrailer))(t); c.State != checkDamaged {
			t.Fatalf("unpack ENOSPC on bad trailer = %+v, want damaged", c)
		}
		e.checkOpenDump = nil
	})
}

type failAfterWriteFile struct {
	*os.File
	limit   int
	written int
	err     error
}

func (f *failAfterWriteFile) Write(p []byte) (int, error) {
	if f.written >= f.limit {
		return 0, f.err
	}
	if len(p) > f.limit-f.written {
		n, err := f.File.Write(p[:f.limit-f.written])
		f.written += n
		if err != nil {
			return n, err
		}
		return n, f.err
	}
	n, err := f.File.Write(p)
	f.written += n
	return n, err
}

type failAfterReadFile struct {
	*os.File
	limit int
	read  int
	err   error
}

func (f *failAfterReadFile) Read(p []byte) (int, error) {
	if f.read >= f.limit {
		return 0, f.err
	}
	if len(p) > f.limit-f.read {
		p = p[:f.limit-f.read]
	}
	n, err := f.File.Read(p)
	f.read += n
	if f.read >= f.limit && err == nil {
		return n, f.err
	}
	return n, err
}

func TestBackupCheckLastGoodAndReuse(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.BackupDir = t.TempDir()
		e.fill()
		oldArchive := "kura-nightly-2026-12-28.tar.gz"
		provenArchive := "kura-nightly-2026-12-29.tar.gz"
		nextArchive := "kura-nightly-2026-12-30.tar.gz"
		goodPath := filepath.Join(e.Cfg.BackupDir, provenArchive)
		nextPath := filepath.Join(e.Cfg.BackupDir, nextArchive)
		makeDumpArchive(t, e, goodPath, nil)
		makeDumpArchive(t, e, nextPath, func(dump string) string {
			return strings.Replace(dump, `{"table":"users"`, `{"table":"bad_users"`, 1)
		})
		openGood := func(context.Context) (io.ReadCloser, error) { return os.Open(goodPath) }
		openNext := func(context.Context) (io.ReadCloser, error) { return os.Open(nextPath) }

		// Legacy unproven last_good stays while nothing newer is proven.
		e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{
			Name: e.Cfg.BackupDir, LastGood: oldArchive, LastGoodLoaded: false,
		})))
		e.checkFreeSpace = func() (uint64, error) { return 100, nil }
		kept := must(e.checkNightly(ctx, placeDisk, nextArchive, true, openNext, nil))(t)
		if kept != oldArchive {
			t.Fatalf("damaged replaced legacy last_good: got %q, want %q", kept, oldArchive)
		}

		// Loading a good archive once moves last_good and marks it loaded; S3 reuses it by checksum.
		loads := 0
		realLoad := func(ctx context.Context, dumpPath, dbPath string, engine store.Dialect, version string) (store.Contents, error) {
			loads++
			f, err := os.Open(dumpPath)
			if err != nil {
				return store.Contents{}, err
			}
			defer f.Close()
			return store.CheckDumpInto(ctx, f, dbPath, engine, version)
		}
		e.checkFreeSpace = func() (uint64, error) { return 1 << 40, nil }
		e.checkDumpLoad = realLoad
		kept = must(e.checkNightly(ctx, placeDisk, provenArchive, true, openGood, nil))(t)
		diskState := must(e.checkState(ctx, placeDisk))(t)
		if kept != provenArchive || !diskState.LastGoodLoaded || loads != 1 || diskState.ArchiveSHA256 == "" {
			t.Fatalf("disk check = %+v, kept=%q, loads=%d", diskState, kept, loads)
		}
		s3Kept := must(e.checkNightly(ctx, placeS3, provenArchive, true, openGood, &diskState))(t)
		s3State := must(e.checkState(ctx, placeS3))(t)
		if s3Kept != provenArchive || !s3State.LastGoodLoaded || s3State.State != checkGood || loads != 1 {
			t.Fatalf("s3 reuse good = %+v, kept=%q, loads=%d", s3State, s3Kept, loads)
		}

		// Different archive bytes under the same name in S3 must load separately.
		altPath := filepath.Join(e.Cfg.BackupDir, "alt.tar.gz")
		makeDumpArchive(t, e, altPath, func(dump string) string { return dump + "\n" })
		openAlt := func(context.Context) (io.ReadCloser, error) { return os.Open(altPath) }
		must(e.checkNightly(ctx, placeS3, provenArchive, true, openAlt, &diskState))(t)
		if loads != 2 {
			t.Fatalf("different archive in S3 should load again: loads=%d", loads)
		}

		// Damaged result on disk is reused for S3 when checksums match, and keeps S3's proven last_good.
		must(e.checkNightly(ctx, placeDisk, nextArchive, true, openNext, nil))(t)
		diskBad := must(e.checkState(ctx, placeDisk))(t)
		if diskBad.State != checkDamaged || diskBad.LastGood != provenArchive {
			t.Fatalf("disk damaged = %+v", diskBad)
		}
		loadsBefore := loads
		s3BadKept := must(e.checkNightly(ctx, placeS3, nextArchive, true, openNext, &diskBad))(t)
		s3Bad := must(e.checkState(ctx, placeS3))(t)
		if s3Bad.State != checkDamaged || s3BadKept != provenArchive || loads != loadsBefore {
			t.Fatalf("s3 reuse damaged = %+v, kept=%q, loads before=%d after=%d", s3Bad, s3BadKept, loadsBefore, loads)
		}

		// Unchecked result on disk due to missing room is not reused for S3.
		e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{
			Name: e.Cfg.BackupDir, ArchiveSHA256: diskState.ArchiveSHA256,
			BackupCheck: BackupCheck{Archive: provenArchive, CheckedAt: store.Now(), State: checkUnchecked, Skipped: []string{skippedLoad}},
		})))
		diskNoRoom := must(e.checkState(ctx, placeDisk))(t)
		loadsBefore = loads
		must(e.checkNightly(ctx, placeS3, provenArchive, true, openGood, &diskNoRoom))(t)
		if loads != loadsBefore+1 {
			t.Fatalf("s3 should not reuse no-room disk result: loads before=%d after=%d", loadsBefore, loads)
		}

		// Timed-out result on disk IS reused for S3 when the checksum matches (one load a night).
		e.checkDumpLoad = func(context.Context, string, string, store.Dialect, string) (store.Contents, error) {
			loads++
			return store.Contents{}, context.DeadlineExceeded
		}
		timeoutArchive := "kura-nightly-2026-12-31.tar.gz"
		timeoutPath := filepath.Join(e.Cfg.BackupDir, timeoutArchive)
		makeDumpArchive(t, e, timeoutPath, nil)
		openTimeout := func(context.Context) (io.ReadCloser, error) { return os.Open(timeoutPath) }
		loadsBefore = loads
		must(e.checkNightly(ctx, placeDisk, timeoutArchive, true, openTimeout, nil))(t)
		diskTimeout := must(e.checkState(ctx, placeDisk))(t)
		if diskTimeout.State != checkUnchecked || !diskTimeout.LoadTimedOut || loads != loadsBefore+1 {
			t.Fatalf("disk timeout = %+v, loads before=%d after=%d", diskTimeout, loadsBefore, loads)
		}
		s3TimeoutKept := must(e.checkNightly(ctx, placeS3, timeoutArchive, true, openTimeout, &diskTimeout))(t)
		s3Timeout := must(e.checkState(ctx, placeS3))(t)
		if s3Timeout.State != checkUnchecked || !s3Timeout.LoadTimedOut || !slices.Equal(s3Timeout.Skipped, []string{skippedLoad}) || s3TimeoutKept != provenArchive || loads != loadsBefore+1 {
			t.Fatalf("s3 reuse timeout = %+v, kept=%q, loads before=%d after=%d", s3Timeout, s3TimeoutKept, loadsBefore, loads)
		}
		e.checkDumpLoad = realLoad

		// Case 1: pre-upgrade good-with-skipped-load pointing last_good at A; recheck finds A damaged -> clears last_good.
		e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{
			Name: e.Cfg.BackupDir, LastGood: nextArchive, LastGoodLoaded: false,
			BackupCheck: BackupCheck{Archive: nextArchive, CheckedAt: store.Now(), State: checkGood, Skipped: []string{skippedLoad}},
		})))
		if kept := must(e.checkNightly(ctx, placeDisk, nextArchive, false, openNext, nil))(t); kept != "" {
			t.Fatalf("legacy last_good damaged: kept = %q, want empty", kept)
		}
		if st := must(e.checkState(ctx, placeDisk))(t); st.LastGood != "" || st.LastGoodLoaded {
			t.Fatalf("legacy last_good damaged state = %+v, want cleared", st)
		}

		// Case 2: proven archive A replaced under the same name with damaged bytes -> clears last_good and last_good_loaded.
		e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{
			Name: e.Cfg.BackupDir, LastGood: nextArchive, LastGoodLoaded: true,
			BackupCheck: BackupCheck{Archive: nextArchive, CheckedAt: store.Now(), State: checkGood},
		})))
		if kept := must(e.checkNightly(ctx, placeDisk, nextArchive, true, openNext, nil))(t); kept != "" {
			t.Fatalf("replaced proven last_good damaged: kept = %q, want empty", kept)
		}
		if st := must(e.checkState(ctx, placeDisk))(t); st.LastGood != "" || st.LastGoodLoaded {
			t.Fatalf("replaced proven last_good damaged state = %+v, want cleared", st)
		}
	})
}

func TestRemoveCheckLeftovers(t *testing.T) {
	dir := t.TempDir()
	dead := must(os.MkdirTemp(dir, backupCheckTemp))(t)
	e, err := os.OpenFile(filepath.Join(dead, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_ = e.Close()

	live := must(os.MkdirTemp(dir, backupCheckTemp))(t)
	liveLock, locked, err := tryLockFile(filepath.Join(live, "lock"), true)
	if err != nil || !locked {
		t.Fatalf("lock live dir: locked=%v err=%v", locked, err)
	}
	defer unlockFile(liveLock)

	activeBackup := must(os.MkdirTemp(dir, backupTemp))(t)
	oldNoLock := must(os.MkdirTemp(dir, backupCheckTemp))(t)
	oldTime := time.Now().Add(-checkTempOrphanAge - time.Minute)
	if err := os.Chtimes(oldNoLock, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	newNoLock := must(os.MkdirTemp(dir, backupCheckTemp))(t)

	removeCheckLeftovers(dir)
	for path, wantGone := range map[string]bool{
		dead:         true,
		live:         false,
		activeBackup: false,
		oldNoLock:    true,
		newNoLock:    false,
	} {
		_, err := os.Stat(path)
		if wantGone && !os.IsNotExist(err) {
			t.Errorf("%s should be deleted, stat err = %v", filepath.Base(path), err)
		}
		if !wantGone && err != nil {
			t.Errorf("%s should be kept, stat err = %v", filepath.Base(path), err)
		}
	}
}

func TestNightlyBackupSkipsWhenRunning(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.Cfg.BackupDir = t.TempDir()
		e.backupMu.Lock()
		defer e.backupMu.Unlock()
		if err := e.NightlyBackup(t.Context()); err != nil {
			t.Fatalf("concurrent NightlyBackup returned %v", err)
		}
	})
}

func TestBackupTrouble(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	ago := func(hours int) int64 { return now.Add(-time.Duration(hours) * time.Hour).UnixMilli() }
	at := func(hours int) time.Time { return time.UnixMilli(ago(hours)) }
	check := func(state, archive string, hours int) checkState {
		return checkState{BackupCheck: BackupCheck{State: state, Archive: archive, CheckedAt: ago(hours)}}
	}
	for name, x := range map[string]struct {
		b       backupState
		c       checkState
		started time.Time
		problem string
		good    bool
	}{
		"good":                                    {backupState{SuccessAt: ago(9), Archive: "b"}, check(checkGood, "b", 8), at(100), "", true},
		"good without load":                       {backupState{SuccessAt: ago(9), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "b", CheckedAt: ago(8), Skipped: []string{skippedLoad}}}, at(100), checkUnchecked, false},
		"good without load right after update":    {backupState{SuccessAt: ago(9), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "b", CheckedAt: ago(8), Skipped: []string{skippedLoad}}}, at(1), "", false},
		"good without load at 36h":                {backupState{SuccessAt: ago(9), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "b", CheckedAt: ago(8), Skipped: []string{skippedLoad}}}, at(36), "", false},
		"good without load after 36h":             {backupState{SuccessAt: ago(9), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "b", CheckedAt: ago(8), Skipped: []string{skippedLoad}}}, at(37), checkUnchecked, false},
		"good without load old check after start": {backupState{SuccessAt: ago(9), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "b", CheckedAt: ago(37), Skipped: []string{skippedLoad}}}, at(1), checkUnchecked, false},
		"good without load old check at 36h":      {backupState{SuccessAt: ago(9), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "b", CheckedAt: ago(36), Skipped: []string{skippedLoad}}}, at(1), "", false},
		"good without load and rows after start":  {backupState{SuccessAt: ago(9), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "b", CheckedAt: ago(8), Skipped: []string{skippedRows, skippedLoad}}}, at(1), "", false},
		"good without load different archive":     {backupState{SuccessAt: ago(9), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "a", CheckedAt: ago(8), Skipped: []string{skippedLoad}}}, at(1), "", false},
		"not checked after update":                {backupState{SuccessAt: ago(9), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkUnchecked, Archive: "b", CheckedAt: ago(0), Skipped: []string{skippedLoad}}}, at(1), checkUnchecked, false},
		"damaged after update":                    {backupState{SuccessAt: ago(9), Archive: "b"}, check(checkDamaged, "b", 0), at(1), checkDamaged, false},
		"failed after update":                     {backupState{SuccessAt: ago(9), Archive: "b", Error: "full"}, check(checkGood, "b", 0), at(1), troubleFailed, false},
		"late after update":                       {backupState{SuccessAt: ago(37), Archive: "b"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "b", CheckedAt: ago(8), Skipped: []string{skippedLoad}}}, at(1), troubleLate, false},
		"failed with old check after update":      {backupState{SuccessAt: ago(9), Archive: "b", Error: "full"}, checkState{BackupCheck: BackupCheck{State: checkGood, Archive: "b", CheckedAt: ago(8), Skipped: []string{skippedLoad}}}, at(1), troubleFailed, false},
		"failed":                                  {backupState{SuccessAt: ago(9), Archive: "b", Error: "full"}, check(checkGood, "b", 8), at(100), troubleFailed, false},
		"late":                                    {backupState{SuccessAt: ago(37), Archive: "b"}, check(checkGood, "b", 36), at(1), troubleLate, false},
		"just in time":                            {backupState{SuccessAt: ago(36), Archive: "b"}, check(checkGood, "b", 35), at(1), "", true},
		"damaged":                                 {backupState{SuccessAt: ago(9), Archive: "b"}, check(checkDamaged, "b", 8), at(100), checkDamaged, false},
		"not checked":                             {backupState{SuccessAt: ago(9), Archive: "b"}, check(checkUnchecked, "b", 8), at(100), checkUnchecked, false},
		"checked long ago":                        {backupState{SuccessAt: ago(9), Archive: "b"}, check(checkGood, "a", 37), at(100), checkUnchecked, false},
		"being checked":                           {backupState{SuccessAt: ago(1), Archive: "b"}, check(checkGood, "a", 25), at(100), "", false},
		"first one after the update":              {backupState{SuccessAt: ago(9)}, checkState{}, at(1), "", false},
		"never checked":                           {backupState{SuccessAt: ago(9)}, checkState{}, at(37), checkUnchecked, false},
		"set up a moment ago":                     {backupState{}, checkState{}, at(1), "", false},
		"never made":                              {backupState{}, checkState{}, at(37), troubleLate, false},
	} {
		if problem, good := trouble(x.b, x.c, now, x.started); problem != x.problem || good != x.good {
			t.Errorf("%s: got %q and %v", name, problem, good)
		}
	}
}

func TestBackupNotices(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.BackupDir, e.Cfg.SMTPURL = "/backups", "smtp://mail.test"
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		admin, other := e.owner, e.person("Mia Member")
		admin.IsAdmin = true
		inbox := func(a Actor, in NotificationQuery) NotificationList {
			t.Helper()
			return must(e.Notifications(ctx, a, in))(t)
		}
		mails := func() int { return e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'mail'`) }
		// Each state holds for two rounds, and only the first one tells.
		step := func(at int64, failed error, state string, notices, unread, sent int) {
			t.Helper()
			_ = e.saveBackupState(ctx, placeDisk, "a", at, failed)
			e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{Name: "/backups",
				BackupCheck: BackupCheck{Archive: "a", CheckedAt: store.Now(), State: state, Error: "why"}})))
			for range 2 {
				e.ok(e.WatchBackups(ctx))
			}
			if got := inbox(admin, NotificationQuery{}); len(got.Items) != notices || got.Unread != unread || mails() != sent {
				t.Fatalf("%d notices, %d unread and %d mails instead of %d, %d and %d", len(got.Items), got.Unread, mails(), notices, unread, sent)
			}
		}
		step(store.Now(), nil, checkGood, 0, 0, 0)
		step(0, errors.New("disk full"), checkGood, 1, 1, 1)
		// Another fault is no news while the first one is known.
		step(store.Now(), nil, checkDamaged, 1, 1, 1)
		step(store.Now(), nil, checkGood, 2, 2, 2)

		got := inbox(admin, NotificationQuery{}).Items
		if got[0].Event.Kind != noticeBackupGood || got[1].Event.Kind != noticeBackupFailed || got[1].Details["error"] != "disk full" ||
			got[1].Details["problem"] != troubleFailed || got[1].Details["name"] != "/backups" || got[1].Title == "" {
			t.Errorf("the notices are %+v", got)
		}
		if rest := inbox(admin, NotificationQuery{Before: got[0].ID, Limit: 1}).Items; len(rest) != 1 || rest[0].ID != got[1].ID {
			t.Errorf("before the newest are %+v", rest)
		}
		for name, list := range map[string]NotificationList{
			"somebody else":  inbox(other, NotificationQuery{}),
			"a key":          inbox(e.key(admin, "", nil), NotificationQuery{}),
			"no longer such": inbox(e.owner, NotificationQuery{}),
		} {
			if len(list.Items) != 0 || list.Unread != 0 {
				t.Errorf("%s sees %+v", name, list)
			}
		}
		if list := inbox(admin, NotificationQuery{Kind: []string{"assigned"}}); len(list.Items) != 0 {
			t.Errorf("among what was assigned is %+v", list.Items)
		}
		e.ok(e.MarkNotifications(ctx, admin, []string{got[0].ID}, false, true))
		if list := inbox(admin, NotificationQuery{Unread: true}); list.Unread != 1 || len(list.Items) != 1 || list.Items[0].ID != got[1].ID {
			t.Errorf("unread are %+v", list)
		}
		e.ok(e.DeleteNotifications(ctx, other, nil, false, true))
		e.ok(e.DeleteNotifications(ctx, admin, nil, true, false))
		if list := inbox(admin, NotificationQuery{}); len(list.Items) != 1 || list.Items[0].ID != got[1].ID {
			t.Errorf("after deleting the read ones there are %+v", list)
		}
	})
}

func TestBackupNoticesOldCheckGrace(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.Cfg.BackupDir, e.Cfg.SMTPURL = "/backups", "smtp://mail.test"
		e.sql(`UPDATE users SET is_admin = TRUE WHERE id = ?`, e.owner.UserID)
		admin := e.owner
		admin.IsAdmin = true
		now := time.Now()
		saveStates := func(b backupState, c BackupCheck, alarm string) {
			t.Helper()
			b.Name = "/backups"
			e.ok(saveSetting(ctx, e.DB.Q(), "backup_disk", toJSON(b)))
			e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{Name: "/backups", BackupCheck: c})))
			e.ok(saveSetting(ctx, e.DB.Q(), "backup_alarm", alarm))
			e.sql(`DELETE FROM system_notices`)
			e.sql(`DELETE FROM jobs WHERE kind = 'mail'`)
		}
		notices := func() []Notification {
			t.Helper()
			return must(e.Notifications(ctx, admin, NotificationQuery{}))(t).Items
		}
		mails := func() int { return e.count(`SELECT COUNT(*) FROM jobs WHERE kind = 'mail'`) }

		oldCheck := func(hoursAgo time.Duration) BackupCheck {
			return BackupCheck{
				Archive:   "kura-nightly-2026-12-30.tar.gz",
				CheckedAt: now.Add(-hoursAgo).UnixMilli(),
				State:     checkGood,
				Skipped:   []string{skippedLoad},
			}
		}
		goodCheck := BackupCheck{
			Archive:   "kura-nightly-2026-12-30.tar.gz",
			CheckedAt: now.UnixMilli(),
			State:     checkGood,
			Skipped:   []string{},
		}
		recentBackup := backupState{SuccessAt: now.Add(-9 * time.Hour).UnixMilli(), Archive: "kura-nightly-2026-12-30.tar.gz"}

		// Old record right after start: no notice, no mail, still none after the first good check.
		e.Started = now.Add(-time.Hour)
		saveStates(recentBackup, oldCheck(8*time.Hour), "{}")
		e.ok(e.WatchBackups(ctx))
		if places := must(e.backupPlaces(ctx))(t); len(places) != 1 || places[0].Problem != "" || places[0].good {
			t.Fatalf("waiting places = %+v, want empty problem and not good", places)
		}
		if got, m := notices(), mails(); len(got) != 0 || m != 0 {
			t.Fatalf("waiting sent %d notices and %d mails", len(got), m)
		}
		e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{Name: "/backups", BackupCheck: goodCheck})))
		e.ok(e.WatchBackups(ctx))
		if got, m := notices(), mails(); len(got) != 0 || m != 0 {
			t.Fatalf("after good check sent %d notices and %d mails", len(got), m)
		}

		// Old record after 36 hours without a check: one unchecked notice and one mail.
		e.Started = now.Add(-37 * time.Hour)
		saveStates(recentBackup, oldCheck(8*time.Hour), "{}")
		for range 2 {
			e.ok(e.WatchBackups(ctx))
		}
		if got, m := notices(), mails(); len(got) != 1 || m != 1 ||
			got[0].Event.Kind != noticeBackupFailed || got[0].Details["problem"] != checkUnchecked ||
			got[0].Details["error"] != "the dump was not loaded into a database" {
			t.Fatalf("after 36h got %+v and %d mails", got, m)
		}

		// Old check older than 36 hours even after a fresh restart: one unchecked notice and one mail.
		e.Started = now.Add(-time.Hour)
		saveStates(recentBackup, oldCheck(37*time.Hour), "{}")
		e.ok(e.WatchBackups(ctx))
		if got, m := notices(), mails(); len(got) != 1 || m != 1 ||
			got[0].Event.Kind != noticeBackupFailed || got[0].Details["problem"] != checkUnchecked {
			t.Fatalf("old check after restart got %+v and %d mails", got, m)
		}

		// Alarm already set: nothing while waiting, "good again" after the first good check.
		e.Started = now.Add(-time.Hour)
		saveStates(recentBackup, oldCheck(8*time.Hour), toJSON(map[string]backupAlarm{placeDisk: {Name: "/backups", At: now.Add(-2 * time.Hour).UnixMilli()}}))
		e.ok(e.WatchBackups(ctx))
		if got, m := notices(), mails(); len(got) != 0 || m != 0 {
			t.Fatalf("with alarm while waiting sent %d notices and %d mails", len(got), m)
		}
		e.ok(saveSetting(ctx, e.DB.Q(), "backup_check_disk", toJSON(checkState{Name: "/backups", BackupCheck: goodCheck})))
		e.ok(e.WatchBackups(ctx))
		if got, m := notices(), mails(); len(got) != 1 || m != 1 || got[0].Event.Kind != noticeBackupGood {
			t.Fatalf("with alarm after good check got %+v and %d mails", got, m)
		}

		// Real unchecked, damaged, failed, and late right after start are reported at once.
		e.Started = now.Add(-time.Hour)
		for name, tc := range map[string]struct {
			b       backupState
			c       BackupCheck
			problem string
			errText string
		}{
			"unchecked": {
				recentBackup,
				BackupCheck{Archive: recentBackup.Archive, CheckedAt: now.UnixMilli(), State: checkUnchecked, Error: diskFullSkipReason, Skipped: []string{skippedLoad}},
				checkUnchecked,
				diskFullSkipReason,
			},
			"damaged": {
				recentBackup,
				BackupCheck{Archive: recentBackup.Archive, CheckedAt: now.UnixMilli(), State: checkDamaged, Error: "corrupt"},
				checkDamaged,
				"corrupt",
			},
			"failed": {
				backupState{SuccessAt: recentBackup.SuccessAt, Archive: recentBackup.Archive, Error: "disk full"},
				goodCheck,
				troubleFailed,
				"disk full",
			},
			"late": {
				backupState{SuccessAt: now.Add(-37 * time.Hour).UnixMilli(), Archive: recentBackup.Archive},
				oldCheck(8 * time.Hour),
				troubleLate,
				"",
			},
		} {
			saveStates(tc.b, tc.c, "{}")
			e.ok(e.WatchBackups(ctx))
			got, m := notices(), mails()
			if len(got) != 1 || m != 1 || got[0].Event.Kind != noticeBackupFailed ||
				got[0].Details["problem"] != tc.problem || got[0].Details["error"] != tc.errText {
				t.Errorf("%s right after start got %+v and %d mails, want problem=%q error=%q", name, got, m, tc.problem, tc.errText)
			}
		}
	})
}

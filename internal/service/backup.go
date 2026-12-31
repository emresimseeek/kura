package service

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/files"
	"github.com/emresimseeek/kura/internal/store"
)

// A backup is a compressed tar archive with a manifest, the database and the
// files. The database is a SQLite file, or a dump that both databases can load.
const (
	backupFormat = "kura-backup"
	manifestName = "manifest.json"
	sqliteName   = "kura.db"
	dumpName     = "database.jsonl"
	filesPrefix  = "files/"

	backupHour = 3
	// Archives that Kura names itself. Only nightly ones are ever deleted.
	backupStart     = "kura-"
	nightlyStart    = backupStart + "nightly-"
	manualStart     = backupStart + "backup-"
	manualTime      = "2006-01-02-150405"
	backupEnd       = ".tar.gz"
	backupTemp      = ".kura-backup-"
	backupCheckTemp = ".kura-backup-check-"

	placeDisk = "disk"
	placeS3   = "s3"
)

type manifest struct {
	Format    string `json:"format"`
	Version   int    `json:"version"`
	Kura      string `json:"kura"`
	CreatedAt int64  `json:"created_at"`
	Engine    string `json:"engine"`
	Migration string `json:"migration"`
	// KeyCheck can be opened only with the secret key of the installation.
	KeyCheck string `json:"key_check"`
	// Rows of each table when a dump was made, counted by the database.
	Rows map[string]int64 `json:"rows,omitempty"`
}

type BackupResult struct {
	Files int
	Bytes int64
	// Missing files are listed in the database but not stored.
	Missing int
}

// Backup writes the database and all files to one archive, replacing what is at
// target. The server can keep running.
func (s *Service) Backup(ctx context.Context, target string) (BackupResult, error) {
	var out BackupResult
	// Next to the target, so that the last step is a rename on the same disk.
	c, err := s.copyDatabase(ctx, filepath.Dir(target))
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(c.dir)
	archive := filepath.Join(c.dir, "archive")
	if err := writeFile(archive, func(w io.Writer) error { return s.writeArchive(ctx, w, c, &out) }); err != nil {
		return out, fmt.Errorf("write the archive: %w", err)
	}
	info, err := os.Stat(archive)
	if err != nil {
		return out, err
	}
	out.Bytes = info.Size()
	if err := os.Rename(archive, target); err != nil {
		return out, err
	}
	return out, s.saveBackupTime(ctx, c)
}

// ErrNoBackupBucket is returned when no bucket for backups is set up.
var ErrNoBackupBucket = errors.New("set the KURA_BACKUP_S3_ settings of the bucket first")

// BackupToS3 sends one archive to the bucket for backups and returns its name.
// It is kept until somebody deletes it.
func (s *Service) BackupToS3(ctx context.Context) (string, BackupResult, error) {
	if s.Archives == nil {
		return "", BackupResult{}, ErrNoBackupBucket
	}
	name := manualStart + time.Now().Format(manualTime) + backupEnd
	out, err := s.sendArchive(ctx, name)
	if err != nil {
		return "", out, err
	}
	return name, out, s.saveBackupState(ctx, placeS3, name, store.Now(), nil)
}

// sendArchive packs and uploads at the same time, so only the copy of the
// database needs room on the disk.
func (s *Service) sendArchive(ctx context.Context, name string) (BackupResult, error) {
	var out BackupResult
	c, err := s.copyDatabase(ctx, s.Cfg.DataDir)
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(c.dir)
	info, err := os.Stat(filepath.Join(c.dir, c.name))
	if err != nil {
		return out, err
	}
	// Close to the size of an archive that cannot be compressed.
	size := info.Size()
	if err := s.Files.List(ctx, func(_ string, _ time.Time, n int64) error {
		size += n + 1024
		return nil
	}); err != nil {
		return out, err
	}
	r, w := io.Pipe()
	packed := make(chan struct{})
	go func() {
		defer close(packed)
		err := s.writeArchive(ctx, w, c, &out)
		if err != nil {
			err = fmt.Errorf("write the archive: %w", err)
		}
		w.CloseWithError(err)
	}()
	sent, err := s.Archives.Put(ctx, name, r, size)
	// Ends the packing when the upload has failed.
	r.Close()
	<-packed
	if err != nil {
		return out, err
	}
	out.Bytes = sent
	return out, s.saveBackupTime(ctx, c)
}

func (s *Service) saveBackupTime(ctx context.Context, c databaseCopy) error {
	return saveSetting(ctx, s.DB.Q(), "last_backup_at", strconv.FormatInt(c.manifest.CreatedAt, 10))
}

// databaseCopy is a file in a temporary folder, which the caller removes.
type databaseCopy struct {
	dir, name string
	manifest  manifest
}

func (s *Service) copyDatabase(ctx context.Context, parent string) (databaseCopy, error) {
	version, err := s.DB.Version(ctx)
	if err != nil {
		return databaseCopy{}, err
	}
	if version == "" {
		return databaseCopy{}, errors.New("there is no Kura database here, check KURA_DATA_DIR and KURA_DATABASE_URL")
	}
	c := databaseCopy{name: dumpName, manifest: manifest{Format: backupFormat, Version: 1, Kura: s.Version, CreatedAt: store.Now(),
		Engine: string(s.DB.Dialect), Migration: version, KeyCheck: s.seal("backup", backupFormat)}}
	if c.dir, err = os.MkdirTemp(parent, backupTemp); err != nil {
		return c, err
	}
	if s.DB.Dialect == store.SQLite {
		c.name = sqliteName
		err = s.DB.CopyTo(ctx, filepath.Join(c.dir, c.name))
	} else {
		err = writeFile(filepath.Join(c.dir, c.name), func(w io.Writer) (err error) {
			c.manifest.Rows, err = s.DB.CountedDump(ctx, w)
			return err
		})
	}
	if err != nil {
		_ = os.RemoveAll(c.dir)
		return c, fmt.Errorf("copy the database: %w", err)
	}
	return c, nil
}

func (s *Service) writeArchive(ctx context.Context, w io.Writer, c databaseCopy, out *BackupResult) error {
	zipped := gzip.NewWriter(w)
	t := tar.NewWriter(zipped)
	raw, err := json.MarshalIndent(c.manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := t.WriteHeader(tarHeader(manifestName, int64(len(raw)), c.manifest.CreatedAt)); err != nil {
		return err
	}
	if _, err := t.Write(raw); err != nil {
		return err
	}
	if err := addFile(t, c.name, filepath.Join(c.dir, c.name)); err != nil {
		return err
	}
	if err := s.addBlobs(ctx, t, out); err != nil {
		return err
	}
	return errors.Join(t.Close(), zipped.Close())
}

func writeFile(name string, write func(w io.Writer) error) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err = write(f); err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func tarHeader(name string, size, at int64) *tar.Header {
	return &tar.Header{Typeflag: tar.TypeReg, Name: name, Size: size, Mode: 0o600, ModTime: time.UnixMilli(at)}
}

func addFile(t *tar.Writer, name, source string) error {
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	return addContent(t, name, f, info.Size(), info.ModTime())
}

func addContent(t *tar.Writer, name string, r io.Reader, size int64, modified time.Time) error {
	if err := t.WriteHeader(tarHeader(name, size, modified.UnixMilli())); err != nil {
		return err
	}
	_, err := io.Copy(t, r)
	return err
}

func (s *Service) addBlobs(ctx context.Context, t *tar.Writer, out *BackupResult) error {
	var used []string
	if err := s.DB.Q().Select(ctx, &used, `SELECT DISTINCT sha256 FROM files`); err != nil {
		return err
	}
	missing := make(map[string]bool, len(used))
	for _, sha := range used {
		missing[sha] = true
	}
	err := s.Files.List(ctx, func(sha string, modified time.Time, _ int64) error {
		f, err := s.Files.Open(ctx, sha)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer f.Close()
		delete(missing, sha)
		out.Files++
		return addContent(t, filesPrefix+sha[:2]+"/"+sha, f, f.Size(), modified)
	})
	out.Missing = len(missing)
	return err
}

// ErrOtherKey is returned by Restore for an archive of an installation with
// another secret key.
var ErrOtherKey = errors.New("this backup was made with another secret key")

// Restore fills an empty installation from an archive. The engine may differ
// from the one that was backed up. With newKey an archive with another secret
// key is accepted; what cannot be read any more is switched off.
func (s *Service) Restore(ctx context.Context, source string, newKey bool) error {
	return s.restore(ctx, func() (io.ReadCloser, error) { return os.Open(source) }, newKey)
}

// RestoreFromS3 is Restore with an archive in the bucket for backups.
func (s *Service) RestoreFromS3(ctx context.Context, name string, newKey bool) error {
	if s.Archives == nil {
		return ErrNoBackupBucket
	}
	return s.restore(ctx, func() (io.ReadCloser, error) { return s.openInBucket(ctx, name) }, newKey)
}

func (s *Service) openInBucket(ctx context.Context, name string) (io.ReadCloser, error) {
	f, err := s.Archives.Open(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no %s in the bucket, see kura backup --list", name)
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (s *Service) restore(ctx context.Context, open func() (io.ReadCloser, error), newKey bool) error {
	before, err := s.DB.Version(ctx)
	if err != nil {
		return err
	}
	if before != "" {
		if empty, err := s.NeedsSetup(ctx); err != nil {
			return err
		} else if !empty {
			return errors.New("the database already has accounts, use an empty one")
		}
	}
	work, err := os.MkdirTemp(s.Cfg.DataDir, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	m, database, err := s.unpack(ctx, open, work)
	if err != nil {
		return err
	}
	_, err = s.unseal("backup", m.KeyCheck)
	otherKey := err != nil
	if otherKey && !newKey {
		return ErrOtherKey
	}
	if before != "" && before != m.Migration {
		return errors.New("the database was already set up by another version of Kura, use an empty one")
	}
	if err := s.DB.MigrateTo(ctx, m.Migration); err != nil {
		return err
	}
	if err := s.loadDatabase(ctx, database, m, otherKey); err != nil {
		return err
	}
	return s.DB.Migrate(ctx)
}

// unpack checks the whole archive before anything is loaded. Files go to their
// place at once; without the database nobody can see them.
func (s *Service) unpack(ctx context.Context, open func() (io.ReadCloser, error), work string) (m manifest, database string, err error) {
	f, err := open()
	if err != nil {
		return m, "", err
	}
	defer f.Close()
	zipped, err := gzip.NewReader(f)
	if err != nil {
		return m, "", fmt.Errorf("this is not a Kura backup: %w", err)
	}
	t := tar.NewReader(zipped)
	for {
		if err := ctx.Err(); err != nil {
			return m, "", err
		}
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return m, "", fmt.Errorf("read the archive: %w", err)
		}
		if m.Format == "" && h.Name != manifestName {
			return m, "", errors.New("this is not a Kura backup")
		}
		switch {
		case h.Name == manifestName:
			err = json.NewDecoder(io.LimitReader(t, 1<<20)).Decode(&m)
			if err == nil && (m.Format != backupFormat || m.Version != 1) {
				err = errors.New("this version of Kura cannot read the backup")
			}
		case h.Name == sqliteName || h.Name == dumpName:
			database = filepath.Join(work, h.Name)
			err = writeFile(database, func(w io.Writer) error {
				_, err := io.Copy(w, t)
				return err
			})
		case strings.HasPrefix(h.Name, filesPrefix):
			_, err = s.Files.SaveAs(ctx, path.Base(h.Name), t)
			if errors.Is(err, files.ErrDamaged) || errors.Is(err, files.ErrInvalidHash) {
				err = fmt.Errorf("%s is damaged", h.Name)
			}
		}
		if err != nil {
			return m, "", fmt.Errorf("read the archive: %w", err)
		}
	}
	// The checksum of the archive comes after the last entry.
	if _, err := io.Copy(io.Discard, zipped); err != nil {
		return m, "", fmt.Errorf("read the archive: %w", err)
	}
	if database == "" {
		return m, "", errors.New("the archive has no database")
	}
	return m, database, nil
}

func (s *Service) loadDatabase(ctx context.Context, name string, m manifest, otherKey bool) error {
	var in io.Reader
	if filepath.Base(name) == sqliteName {
		db, err := store.OpenFile(ctx, name)
		if err != nil {
			return err
		}
		defer db.Close()
		r, w := io.Pipe()
		// Ends the dump when loading stops early.
		defer r.Close()
		go func() { w.CloseWithError(db.Dump(ctx, w)) }()
		in = r
	} else {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	return s.DB.Load(ctx, in, func(q *store.Q) error {
		statements := []string{
			// Whatever was waiting then has probably been sent since.
			`DELETE FROM jobs`,
			`DELETE FROM notification_mails`,
			`UPDATE webhook_deliveries SET state = 'failed', last_error = 'Not sent before the backup was restored' WHERE state = 'pending'`,
			// Sessions, links and pairing codes from before the backup must not come back.
			`DELETE FROM sessions`,
			`DELETE FROM password_resets`,
			`DELETE FROM email_verifications`,
			`DELETE FROM runner_codes`,
			// How the nightly backups of the old installation went.
			`DELETE FROM settings WHERE key IN ('backup_disk', 'backup_s3', 'backup_check_disk', 'backup_check_s3', 'backup_alarm')`,
		}
		if m.Migration >= "0031_oauth_server" {
			statements = append(statements, `DELETE FROM oauth_codes`, `DELETE FROM oauth_tokens`)
		}
		if m.Migration >= "0040_wake_keys" {
			statements = append(statements, `DELETE FROM wake_sessions`)
		}
		if m.Migration >= "0047_file_tickets" {
			statements = append(statements, `DELETE FROM file_tickets`)
		}
		if m.Migration >= "0052_wake_routing" {
			statements = append(statements, `DELETE FROM wake_conversation_sessions`)
		}
		if m.Migration >= "0063_wake_issue_holders" {
			statements = append(statements, `DELETE FROM wake_issue_holders`)
		}
		if otherKey {
			statements = append(statements, `DELETE FROM recovery_codes`, `DELETE FROM two_factor`, `UPDATE webhooks SET enabled = FALSE`,
				`DELETE FROM settings WHERE key IN ('auth_google_secret', 'auth_github_secret', 'auth_oidc_secret')`)
			if m.Migration >= "0097_imports" {
				statements = append(statements, `UPDATE import_connections SET token = NULL, token_expires_at = NULL`)
			}
		}
		for _, query := range statements {
			if err := q.Exec(ctx, query); err != nil {
				return err
			}
		}
		return saveSetting(ctx, q, "last_backup_at", strconv.FormatInt(m.CreatedAt, 10))
	})
}

// NightlyBackup puts the backup of today into the folder and the bucket when it
// is time and it is not there yet, reads it back, and removes the oldest ones.
// Each place works on its own.
func (s *Service) NightlyBackup(ctx context.Context) error {
	if !s.backupMu.TryLock() {
		return nil
	}
	defer s.backupMu.Unlock()
	dir, now := s.Cfg.BackupDir, time.Now()
	if dir == "" && s.Archives == nil || now.Hour() < backupHour {
		return nil
	}
	if empty, err := s.NeedsSetup(ctx); err != nil || empty {
		return err
	}
	name := nightlyStart + now.Format(time.DateOnly) + backupEnd
	var errs []error
	if dir != "" {
		at, err := s.nightlyToDisk(ctx, dir, name)
		errs = append(errs, s.saveBackupState(ctx, placeDisk, name, at, err))
	}
	if s.Archives != nil {
		at, err := s.nightlyToS3(ctx, name)
		errs = append(errs, s.saveBackupState(ctx, placeS3, name, at, err))
	}
	return errors.Join(errs...)
}

// nightlyToDisk returns when the backup of today was made, or 0 without one.
func (s *Service) nightlyToDisk(ctx context.Context, dir, name string) (int64, error) {
	target, at, made := filepath.Join(dir, name), store.Now(), false
	if info, err := os.Stat(target); err == nil {
		at = info.ModTime().UnixMilli()
	} else {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return 0, err
		}
		done, err := s.Backup(ctx, target)
		if err != nil {
			return 0, err
		}
		s.logNightly("folder", dir, name, done)
		made = true
	}
	good, err := s.checkNightly(ctx, placeDisk, name, made, func(context.Context) (io.ReadCloser, error) { return os.Open(target) }, nil)
	if err != nil {
		return at, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return at, err
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	removeLeftovers(dir)
	return at, pruneNightly(names, s.Cfg.BackupKeep, good, func(old string) error { return os.Remove(filepath.Join(dir, old)) })
}

// nightlyToS3 returns when the backup of today was made, or 0 without one.
func (s *Service) nightlyToS3(ctx context.Context, name string) (int64, error) {
	there, err := s.Archives.List(ctx, nightlyStart)
	if err != nil {
		return 0, err
	}
	at, names := int64(0), []string{name}
	for _, a := range there {
		if a.Name == name {
			at = a.Modified.UnixMilli()
		} else {
			names = append(names, a.Name)
		}
	}
	made := at == 0
	if made {
		// Left behind by a crash. Another upload may be running, so not at once.
		removeLeftovers(s.Cfg.DataDir)
		if err := s.Archives.Abort(ctx, backupStart, time.Now().Add(-3*24*time.Hour), ownArchive); err != nil {
			s.Log.Warn("unfinished uploads of backups were not removed", "err", err)
		}
		done, err := s.sendNightly(ctx, name)
		if err != nil {
			return 0, err
		}
		s.logNightly("bucket", s.Cfg.BackupS3.Bucket, name, done)
		at = store.Now()
	}
	var reuse *checkState
	if s.Cfg.BackupDir != "" {
		if ds, err := s.checkState(ctx, placeDisk); err == nil {
			reuse = &ds
		}
	}
	good, err := s.checkNightly(ctx, placeS3, name, made, func(ctx context.Context) (io.ReadCloser, error) { return s.openInBucket(ctx, name) }, reuse)
	if err != nil {
		return at, err
	}
	return at, pruneNightly(names, s.Cfg.BackupKeep, good, func(old string) error { return s.Archives.Remove(ctx, old) })
}

// sendNightly uploads the archive that is already in the folder, if there is one.
func (s *Service) sendNightly(ctx context.Context, name string) (BackupResult, error) {
	if s.Cfg.BackupDir == "" {
		return s.sendArchive(ctx, name)
	}
	f, err := os.Open(filepath.Join(s.Cfg.BackupDir, name))
	if err != nil {
		return s.sendArchive(ctx, name)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return BackupResult{}, err
	}
	sent, err := s.Archives.Put(ctx, name, f, info.Size())
	return BackupResult{Bytes: sent}, err
}

func (s *Service) logNightly(kind, place, name string, done BackupResult) {
	s.Log.Info("wrote the nightly backup", kind, place, "name", name, "bytes", done.Bytes, "missing_files", done.Missing)
}

// ownArchive tells whether Kura gives this name to a backup.
func ownArchive(name string) bool {
	return nightlyArchive(name) || dated(name, manualStart, manualTime)
}

func nightlyArchive(name string) bool { return dated(name, nightlyStart, time.DateOnly) }

func dated(name, start, layout string) bool {
	date, named := strings.CutPrefix(name, start)
	date, ended := strings.CutSuffix(date, backupEnd)
	t, err := time.Parse(layout, date)
	return named && ended && err == nil && t.Format(layout) == date
}

// pruneNightly removes the oldest nightly backups and nothing else. good is the
// newest one without a fault, which stays in any case.
func pruneNightly(names []string, keep int, good string, remove func(name string) error) error {
	names = slices.DeleteFunc(names, func(name string) bool { return !nightlyArchive(name) })
	// The date in the name makes them sort by age.
	slices.Sort(names)
	for _, name := range names[:max(len(names)-keep, 0)] {
		if name == good {
			continue
		}
		if err := remove(name); err != nil {
			return fmt.Errorf("remove the old backup %s: %w", name, err)
		}
	}
	return nil
}

// removeLeftovers deletes working folders that a crash left behind.
func removeLeftovers(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && strings.HasPrefix(e.Name(), backupTemp) && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// BackupList returns the backups in the bucket, sorted by name.
func (s *Service) BackupList(ctx context.Context) ([]files.Archive, error) {
	if s.Archives == nil {
		return nil, ErrNoBackupBucket
	}
	list, err := s.Archives.List(ctx, backupStart)
	return slices.DeleteFunc(list, func(a files.Archive) bool { return !ownArchive(a.Name) }), err
}

// BackupPlace is a folder or a bucket that receives the nightly backups.
type BackupPlace struct {
	Place string `json:"place" enum:"disk,s3"`
	// Name is the path of the folder or the name of the bucket.
	Name          string `json:"name"`
	LastSuccessAt *int64 `json:"last_success_at"`
	// LastError is empty when the last attempt went well.
	LastError   string `json:"last_error"`
	LastErrorAt *int64 `json:"last_error_at"`
	// Problem is what administrators have to look at, and empty without one. A
	// backup is late after 36 hours.
	Problem string `json:"problem" enum:",failed,late,damaged,unchecked"`
	// Check is what reading the last nightly backup back found, null before the
	// first time.
	Check *BackupCheck `json:"check"`
	good  bool
}

// backupState is stored in the settings, one for each place.
type backupState struct {
	// Name tells whether the state is still about the same folder or bucket.
	Name      string `json:"name"`
	SuccessAt int64  `json:"success_at,omitempty"`
	// Archive is the newest backup.
	Archive string `json:"archive,omitempty"`
	Error   string `json:"error,omitempty"`
	ErrorAt int64  `json:"error_at,omitempty"`
}

func (s *Service) placeName(place string) string {
	if place == placeS3 {
		return s.Cfg.BackupS3.Bucket
	}
	return s.Cfg.BackupDir
}

func (s *Service) backupState(ctx context.Context, place string) (backupState, error) {
	name := s.placeName(place)
	var state backupState
	raw, err := setting(ctx, s.DB.Q(), "backup_"+place, "{}")
	if err == nil {
		err = json.Unmarshal([]byte(raw), &state)
	}
	if err != nil || state.Name != name {
		return backupState{Name: name}, err
	}
	return state, nil
}

// saveBackupState records how an attempt went and returns its error. at is the
// time of the newest backup, or 0 when there is no new one.
func (s *Service) saveBackupState(ctx context.Context, place, archive string, at int64, failed error) error {
	// An interrupted attempt is repeated after the next start.
	if ctx.Err() != nil {
		return failed
	}
	before, err := s.backupState(ctx, place)
	if err != nil {
		return errors.Join(failed, err)
	}
	after := backupState{Name: before.Name, SuccessAt: max(before.SuccessAt, at), Archive: before.Archive}
	if at != 0 {
		after.Archive = archive
	}
	if failed != nil {
		after.Error, after.ErrorAt = failed.Error(), store.Now()
		failed = fmt.Errorf("backup to %s %s: %w", place, after.Name, failed)
	}
	if after == before {
		return nil
	}
	raw, err := json.Marshal(after)
	if err != nil {
		return errors.Join(failed, err)
	}
	return errors.Join(failed, saveSetting(ctx, s.DB.Q(), "backup_"+place, string(raw)))
}

// backupPlaces tells how the nightly backups went. It is empty without any.
func (s *Service) backupPlaces(ctx context.Context) ([]BackupPlace, error) {
	var places []string
	if s.Cfg.BackupDir != "" {
		places = append(places, placeDisk)
	}
	if s.Archives != nil {
		places = append(places, placeS3)
	}
	out := []BackupPlace{}
	for _, place := range places {
		state, err := s.backupState(ctx, place)
		if err != nil {
			return nil, err
		}
		check, err := s.checkState(ctx, place)
		if err != nil {
			return nil, err
		}
		p := BackupPlace{Place: place, Name: state.Name, LastError: state.Error}
		p.Problem, p.good = trouble(state, check, time.Now(), s.Started)
		if check.CheckedAt != 0 {
			p.Check = &check.BackupCheck
		}
		if state.SuccessAt != 0 {
			p.LastSuccessAt = &state.SuccessAt
		}
		if state.ErrorAt != 0 {
			p.LastErrorAt = &state.ErrorAt
		}
		out = append(out, p)
	}
	return out, nil
}

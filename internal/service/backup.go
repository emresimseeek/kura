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
	"math"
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

	backupHour   = 3
	backupPrefix = "kura-nightly-"
	backupSuffix = ".tar.gz"
	backupTemp   = ".kura-backup-"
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
}

type BackupResult struct {
	Files int
	Bytes int64
	// Missing files are listed in the database but not on disk.
	Missing int
}

// Backup writes the database and all files to one archive, replacing what is at
// target. The server can keep running.
func (s *Service) Backup(ctx context.Context, target string) (BackupResult, error) {
	var out BackupResult
	version, err := s.DB.Version(ctx)
	if err != nil {
		return out, err
	}
	if version == "" {
		return out, errors.New("there is no Kura database here, check KURA_DATA_DIR and KURA_DATABASE_URL")
	}
	m := manifest{Format: backupFormat, Version: 1, Kura: s.Version, CreatedAt: store.Now(), Engine: string(s.DB.Dialect), Migration: version,
		KeyCheck: s.seal("backup", backupFormat)}
	// Next to the target, so that the last step is a rename on the same disk.
	work, err := os.MkdirTemp(filepath.Dir(target), backupTemp)
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(work)

	name := dumpName
	if s.DB.Dialect == store.SQLite {
		name = sqliteName
		err = s.DB.CopyTo(ctx, filepath.Join(work, name))
	} else {
		err = writeFile(filepath.Join(work, name), func(w io.Writer) error { return s.DB.Dump(ctx, w) })
	}
	if err != nil {
		return out, fmt.Errorf("copy the database: %w", err)
	}
	archive := filepath.Join(work, "archive")
	err = writeFile(archive, func(w io.Writer) error {
		zipped := gzip.NewWriter(w)
		t := tar.NewWriter(zipped)
		raw, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return err
		}
		if err := t.WriteHeader(tarHeader(manifestName, int64(len(raw)), m.CreatedAt)); err != nil {
			return err
		}
		if _, err := t.Write(raw); err != nil {
			return err
		}
		if err := addFile(t, name, filepath.Join(work, name)); err != nil {
			return err
		}
		if err := s.addBlobs(ctx, t, &out); err != nil {
			return err
		}
		return errors.Join(t.Close(), zipped.Close())
	})
	if err != nil {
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
	return out, saveSetting(ctx, s.DB.Q(), "last_backup_at", strconv.FormatInt(m.CreatedAt, 10))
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
	return addOpen(t, name, f)
}

func addOpen(t *tar.Writer, name string, f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := t.WriteHeader(tarHeader(name, info.Size(), info.ModTime().UnixMilli())); err != nil {
		return err
	}
	_, err = io.Copy(t, f)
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
	disk := files.New(s.filesDir())
	err := disk.List(func(sha string, _ time.Time, _ int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := disk.Open(sha)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer f.Close()
		delete(missing, sha)
		out.Files++
		return addOpen(t, filesPrefix+sha[:2]+"/"+sha, f)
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
	m, database, err := s.unpack(ctx, source, work)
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
func (s *Service) unpack(ctx context.Context, source, work string) (m manifest, database string, err error) {
	f, err := os.Open(source)
	if err != nil {
		return m, "", err
	}
	defer f.Close()
	zipped, err := gzip.NewReader(f)
	if err != nil {
		return m, "", fmt.Errorf("read the archive: %w", err)
	}
	disk := files.New(s.filesDir())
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
			var blob files.Blob
			if blob, err = disk.Save(t, math.MaxInt64); err == nil && blob.SHA256 != path.Base(h.Name) {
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
			`UPDATE webhook_deliveries SET state = 'failed', last_error = 'Not sent before the backup was restored' WHERE state = 'pending'`,
			// Sessions and links that ended after the backup must not come back.
			`DELETE FROM sessions`,
			`DELETE FROM password_resets`,
			`DELETE FROM email_verifications`,
		}
		if otherKey {
			statements = append(statements, `DELETE FROM recovery_codes`, `DELETE FROM two_factor`, `UPDATE webhooks SET enabled = FALSE`)
		}
		for _, query := range statements {
			if err := q.Exec(ctx, query); err != nil {
				return err
			}
		}
		return saveSetting(ctx, q, "last_backup_at", strconv.FormatInt(m.CreatedAt, 10))
	})
}

// NightlyBackup writes the backup of today when it is time and it does not
// exist yet, and removes the oldest ones.
func (s *Service) NightlyBackup(ctx context.Context) error {
	dir, now := s.Cfg.BackupDir, time.Now()
	if dir == "" || now.Hour() < backupHour {
		return nil
	}
	target := filepath.Join(dir, backupPrefix+now.Format(time.DateOnly)+backupSuffix)
	if _, err := os.Stat(target); err == nil {
		return nil
	}
	if empty, err := s.NeedsSetup(ctx); err != nil || empty {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	done, err := s.Backup(ctx, target)
	if err != nil {
		return fmt.Errorf("nightly backup: %w", err)
	}
	s.Log.Info("wrote the nightly backup", "path", target, "bytes", done.Bytes, "files", done.Files, "missing_files", done.Missing)
	return pruneBackups(dir, s.Cfg.BackupKeep)
}

func pruneBackups(dir string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var kept []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, backupPrefix) && strings.HasSuffix(name, backupSuffix) {
			kept = append(kept, name)
		}
		// Left behind by a crash.
		if info, err := e.Info(); err == nil && strings.HasPrefix(name, backupTemp) && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(dir, name))
		}
	}
	// The date in the name makes them sort by age.
	slices.Sort(kept)
	for _, name := range kept[:max(len(kept)-keep, 0)] {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

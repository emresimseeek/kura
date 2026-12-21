package store

import (
	"context"
	"embed"
	"fmt"
	"os"
	"sort"
	"strings"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type migration struct {
	version string
	sql     string
}

// migrationsFor lists the files for one dialect. A file named
// 0002_search.sqlite.sql applies only to SQLite.
func migrationsFor(d Dialect) ([]migration, error) {
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		return nil, err
	}
	bytewise := ""
	if d == Postgres {
		bytewise = `COLLATE "C"`
	}
	var out []migration
	for _, e := range entries {
		parts := strings.Split(strings.TrimSuffix(e.Name(), ".sql"), ".")
		if len(parts) == 2 && parts[1] != string(d) {
			continue
		}
		raw, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, migration{parts[0], strings.ReplaceAll(string(raw), "{bytewise}", bytewise)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// Migrate applies pending migrations. An existing SQLite file is copied first.
func (db *DB) Migrate(ctx context.Context) error { return db.MigrateTo(ctx, "") }

// MigrateTo stops after the given version, unless that is empty.
func (db *DB) MigrateTo(ctx context.Context, last string) error {
	if last != "" {
		if err := db.knownVersion(last); err != nil {
			return err
		}
	}
	err := db.migrating(ctx, func(q *Q) error {
		return q.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at BIGINT NOT NULL)`)
	})
	if err != nil {
		return err
	}
	all, err := migrationsFor(db.Dialect)
	if err != nil {
		return err
	}
	var applied []string
	if err := db.Q().Select(ctx, &applied, `SELECT version FROM schema_migrations`); err != nil {
		return err
	}
	done := map[string]bool{}
	for _, v := range applied {
		done[v] = true
	}
	var pending []migration
	for _, m := range all {
		if !done[m.version] && (last == "" || m.version <= last) {
			pending = append(pending, m)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	if db.Dialect == SQLite && len(applied) > 0 {
		copyPath := fmt.Sprintf("%s.before-%s", db.Path, pending[0].version)
		if _, err := os.Stat(copyPath); os.IsNotExist(err) {
			if err := db.CopyTo(ctx, copyPath); err != nil {
				return fmt.Errorf("backup before migration: %w", err)
			}
		}
	}
	for _, m := range pending {
		err := db.migrating(ctx, func(q *Q) error {
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, m.version); err != nil || n > 0 {
				return err
			}
			// Sent as is: the text may contain ? and has no arguments.
			if _, err := q.x.ExecContext(ctx, m.sql); err != nil {
				return err
			}
			return q.Insert(ctx, "schema_migrations", "version, applied_at", m.version, Now())
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", m.version, err)
		}
	}
	return nil
}

// migrating is Tx for one server at a time, as several may start together.
func (db *DB) migrating(ctx context.Context, fn func(q *Q) error) error {
	return db.Tx(ctx, func(q *Q) error {
		if db.Dialect == Postgres {
			if err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(727372)`); err != nil {
				return err
			}
		}
		return fn(q)
	})
}

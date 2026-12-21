package store

import (
	"context"
	"strings"
)

// Info describes the database for the system page.
type Info struct {
	Version    string
	Migrations int
	SizeBytes  int64
}

func (db *DB) Info(ctx context.Context) (Info, error) {
	var out Info
	version, size := `SELECT sqlite_version()`, `SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`
	if db.Dialect == Postgres {
		version, size = `SHOW server_version`, `SELECT pg_database_size(current_database())`
	}
	q := db.Q()
	if err := q.Get(ctx, &out.Version, version); err != nil {
		return out, err
	}
	// PostgreSQL adds the name of the distribution.
	out.Version, _, _ = strings.Cut(out.Version, " ")
	if err := q.Get(ctx, &out.SizeBytes, size); err != nil {
		return out, err
	}
	return out, q.Get(ctx, &out.Migrations, `SELECT COUNT(*) FROM schema_migrations`)
}

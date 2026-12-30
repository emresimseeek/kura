package store

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// A dump holds every table as JSON lines: one object that names the table and
// its columns, followed by one array for each row. It is the same for both
// databases, so either can load what the other wrote.

type dumpTable struct {
	Table   string   `json:"table"`
	Columns []string `json:"columns"`
}

type table struct {
	name string
	// parent is the column that refers to another row of the same table.
	parent string
	// dropped is a table that is gone, unless the same migrations create it again.
	dropped bool
}

var (
	tableOp   = regexp.MustCompile(`(?ms)^CREATE TABLE (\w+) \((.*?)^\);|^DROP TABLE (?:IF EXISTS )?(\w+);`)
	reference = regexp.MustCompile(`(?m)^\s*(\w+) .*REFERENCES (\w+) `)
)

// tablesUpTo lists the tables that the migrations up to a version leave behind. The
// order in which they are created is also the one in which they can be filled. One that is
// built anew keeps its place, because others may refer to it.
func tablesUpTo(d Dialect, version string) ([]table, error) {
	all, err := migrationsFor(d)
	if err != nil {
		return nil, err
	}
	var out []table
	for _, m := range all {
		if m.version > version {
			break
		}
		for _, found := range tableOp.FindAllStringSubmatch(m.sql, -1) {
			name := found[1] + found[3]
			idx := slices.IndexFunc(out, func(known table) bool { return known.name == name })
			if found[3] != "" {
				if idx >= 0 {
					out[idx].dropped = true
				}
				continue
			}
			t := table{name: name}
			for _, r := range reference.FindAllStringSubmatch(found[2], -1) {
				if r[2] == t.name {
					t.parent = r[1]
				}
			}
			if idx >= 0 {
				out[idx] = t
			} else {
				out = append(out, t)
			}
		}
	}
	return slices.DeleteFunc(out, func(t table) bool { return t.dropped }), nil
}

// Version is the last migration that was applied, and empty for a new database.
func (db *DB) Version(ctx context.Context) (string, error) {
	query := `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`
	if db.Dialect == Postgres {
		query = `SELECT COUNT(*) FROM pg_catalog.pg_tables WHERE schemaname = current_schema() AND tablename = 'schema_migrations'`
	}
	var n int
	if err := db.Q().Get(ctx, &n, query); err != nil || n == 0 {
		return "", err
	}
	var version string
	err := db.Q().Get(ctx, &version, `SELECT COALESCE(MAX(version), '') FROM schema_migrations`)
	return version, err
}

// knownVersion refuses databases and dumps of a newer Kura.
func (db *DB) knownVersion(version string) error {
	known, err := Known(db.Dialect, version)
	if err != nil {
		return err
	}
	if !known {
		return fmt.Errorf("the data has version %q, which this version of Kura does not know", version)
	}
	return nil
}

// columns leaves out generated ones and SQLite's internal search_documents.seq
// so dumps match across both databases.
func (q *Q) columns(ctx context.Context, name string) ([]string, error) {
	query := `SELECT name FROM pragma_table_info(?) ORDER BY cid`
	if q.Dialect == Postgres {
		query = `SELECT column_name FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = ? AND is_generated = 'NEVER' ORDER BY ordinal_position`
	}
	var out []string
	err := q.Select(ctx, &out, query, name)
	if err != nil {
		return nil, err
	}
	if q.Dialect == SQLite && name == "search_documents" {
		out = slices.DeleteFunc(out, func(col string) bool { return col == "seq" })
	}
	return out, nil
}

// Dump writes all rows as they were at one moment.
func (db *DB) Dump(ctx context.Context, w io.Writer) error {
	_, err := db.CountedDump(ctx, w)
	return err
}

// CountedDump is Dump, and tells how many rows each table had at that moment.
// The database counts them itself, so a check of the dump has something to
// compare with.
func (db *DB) CountedDump(ctx context.Context, w io.Writer) (map[string]int64, error) {
	version, err := db.Version(ctx)
	if err != nil {
		return nil, err
	}
	if err := db.knownVersion(version); err != nil {
		return nil, err
	}
	tables, err := tablesUpTo(db.Dialect, version)
	if err != nil {
		return nil, err
	}
	tx, err := db.x.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := &Q{x: tx, Dialect: db.Dialect}
	buffered := bufio.NewWriterSize(w, 1<<16)
	out := json.NewEncoder(buffered)
	out.SetEscapeHTML(false)
	counts := make(map[string]int64, len(tables))
	for _, t := range tables {
		columns, err := q.columns(ctx, t.name)
		if err != nil {
			return nil, err
		}
		var n int64
		if err := q.Get(ctx, &n, "SELECT COUNT(*) FROM "+t.name); err != nil {
			return nil, err
		}
		counts[t.name] = n
		if err := out.Encode(dumpTable{t.name, columns}); err != nil {
			return nil, err
		}
		if err := dumpRows(ctx, q, out, t.name, columns); err != nil {
			return nil, fmt.Errorf("dump %s: %w", t.name, err)
		}
	}
	return counts, buffered.Flush()
}

func dumpRows(ctx context.Context, q *Q, out *json.Encoder, name string, columns []string) error {
	query := "SELECT " + strings.Join(columns, ", ") + " FROM " + name
	// Dump search_documents in last-text-change order so loading into SQLite assigns seq in the same order.
	if name == "search_documents" && slices.Contains(columns, "sort_at") {
		query += " ORDER BY sort_at, kind, id"
	}
	rows, err := q.x.QueryxContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return err
	}
	for rows.Next() {
		row, err := rows.SliceScan()
		if err != nil {
			return err
		}
		for i, v := range row {
			if raw, ok := v.([]byte); ok {
				row[i] = string(raw)
			}
			// SQLite keeps truth values as numbers, which PostgreSQL refuses.
			if n, ok := v.(int64); ok && types[i].DatabaseTypeName() == "BOOLEAN" {
				row[i] = n != 0
			}
		}
		if err := out.Encode(row); err != nil {
			return err
		}
	}
	return rows.Err()
}

// dumpReader remembers the first non-EOF read error from the underlying stream
// so local I/O faults are not misreported as malformed dump content.
type dumpReader struct {
	r   io.Reader
	err error
}

func (d *dumpReader) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && d.err == nil {
		d.err = err
	}
	return n, err
}

// dumpError marks faults in the dump itself, as opposed to local I/O or context errors.
type dumpError struct{ err error }

func (e dumpError) Error() string { return e.err.Error() }
func (e dumpError) Unwrap() error { return e.err }

func badDump(format string, args ...any) error {
	return dumpError{fmt.Errorf(format, args...)}
}

// IsDumpError reports whether err is a fault in the dump content or constraints.
func IsDumpError(err error) bool {
	var d dumpError
	return errors.As(err, &d)
}

// Load replaces all rows of a database whose tables have the version of the
// dump. It loads everything or nothing. then runs in the same transaction.
func (db *DB) Load(ctx context.Context, r io.Reader, then func(q *Q) error) error {
	return db.load(ctx, r, nil, then)
}

func (db *DB) load(ctx context.Context, r io.Reader, requireTables []table, then func(q *Q) error) error {
	version, err := db.Version(ctx)
	if err != nil {
		return err
	}
	tables, err := tablesUpTo(db.Dialect, version)
	if err != nil {
		return err
	}
	src := &dumpReader{r: r}
	in := json.NewDecoder(bufio.NewReaderSize(src, 1<<16))
	in.UseNumber()
	return db.Tx(ctx, func(q *Q) error {
		checkReferences, err := q.deferReferences(ctx)
		if err != nil {
			return err
		}
		// A server that was started once has left a few rows of its own.
		for _, t := range slices.Backward(tables) {
			if err := q.Exec(ctx, "DELETE FROM "+t.name); err != nil {
				return err
			}
		}
		var l *loader
		seen := make(map[string]bool, len(requireTables))
		for {
			var line json.RawMessage
			err := in.Decode(&line)
			if errors.Is(err, io.EOF) {
				if src.err != nil {
					return fmt.Errorf("read dump: %w", src.err)
				}
				break
			}
			if err != nil {
				if src.err != nil {
					return fmt.Errorf("read dump: %w", src.err)
				}
				return badDump("read dump: %w", err)
			}
			if bytes.HasPrefix(bytes.TrimSpace(line), []byte("{")) {
				if err := l.finish(ctx); err != nil {
					return err
				}
				var head dumpTable
				if err := json.Unmarshal(line, &head); err != nil {
					return badDump("read dump: %w", err)
				}
				if requireTables != nil {
					if !slices.ContainsFunc(requireTables, func(t table) bool { return t.name == head.Table }) {
						return badDump("unknown table %q in the dump", head.Table)
					}
					if seen[head.Table] {
						return badDump("%s is twice in the dump", head.Table)
					}
					seen[head.Table] = true
				}
				if l, err = q.newLoader(ctx, tables, head); err != nil {
					return err
				}
				continue
			}
			if l == nil {
				return badDump("this is not a dump")
			}
			row, err := decodeRow(line)
			if err != nil {
				return err
			}
			if err := l.add(ctx, row); err != nil {
				return err
			}
		}
		if err := l.finish(ctx); err != nil {
			return err
		}
		for _, t := range requireTables {
			if !seen[t.name] {
				return badDump("the dump has no table %s", t.name)
			}
		}
		if err := checkReferences(); err != nil {
			return err
		}
		if err := then(q); err != nil {
			return err
		}
		q.AfterCommit(func() { db.ResetSearchWords() })
		if db.Dialect == SQLite {
			return nil
		}
		if slices.ContainsFunc(tables, func(t table) bool { return t.name == "search_words" }) {
			if err := q.Exec(ctx, `SELECT setval(pg_get_serial_sequence('search_words', 'seq'), COALESCE((SELECT MAX(seq) FROM search_words), 0) + 1, false)`); err != nil {
				return err
			}
		}
		// Without statistics about the new rows, PostgreSQL plans badly at first.
		names := make([]string, len(tables))
		for i, t := range tables {
			names[i] = t.name
		}
		return q.Exec(ctx, "ANALYZE "+strings.Join(names, ", "))
	})
}

// deferReferences lets the rest of the transaction insert a row before the one it refers to.
// The order of the tables is not enough: a column that a later migration added can point to
// a table that is filled later, or to a later row of its own table. The function it returns
// checks all references and puts the rules of the database back.
func (q *Q) deferReferences(ctx context.Context) (func() error, error) {
	if q.Dialect == SQLite {
		// Ends with the transaction; checking before commit names the tables.
		return func() error {
			var bad []string
			if err := q.Select(ctx, &bad, `SELECT DISTINCT "table" FROM pragma_foreign_key_check() ORDER BY 1`); err != nil {
				return err
			}
			if len(bad) > 0 {
				return badDump("the dump lacks rows that others refer to: rows refer to missing ones in %s", strings.Join(bad, ", "))
			}
			return nil
		}, q.Exec(ctx, "PRAGMA defer_foreign_keys = ON")
	}
	var strict []struct {
		Table string `db:"tab"`
		Name  string `db:"name"`
	}
	if err := q.Select(ctx, &strict, `SELECT quote_ident(t.relname) AS tab, quote_ident(c.conname) AS name
		FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
		WHERE c.contype = 'f' AND NOT c.condeferrable AND c.connamespace = quote_ident(current_schema())::regnamespace
		ORDER BY 1, 2`); err != nil {
		return nil, err
	}
	alter := func(rule string) error {
		for _, c := range strict {
			if err := q.Exec(ctx, "ALTER TABLE "+c.Table+" ALTER CONSTRAINT "+c.Name+" "+rule); err != nil {
				return err
			}
		}
		return nil
	}
	return func() error {
		if err := q.Exec(ctx, "SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
			if ctx.Err() == nil && !IsDiskFull(err) && Broken(err) {
				return badDump("the dump lacks rows that others refer to: %w", err)
			}
			return err
		}
		return alter("NOT DEFERRABLE")
	}, alter("DEFERRABLE INITIALLY DEFERRED")
}

func decodeRow(line json.RawMessage) ([]any, error) {
	in := json.NewDecoder(strings.NewReader(string(line)))
	in.UseNumber()
	var row []any
	if err := in.Decode(&row); err != nil {
		return nil, badDump("read dump: %w", err)
	}
	for i, v := range row {
		if v, ok := v.(json.Number); ok {
			if n, err := v.Int64(); err == nil {
				row[i] = n
			} else if row[i], err = v.Float64(); err != nil {
				return nil, badDump("read dump: %w", err)
			}
		}
	}
	return row, nil
}

// loader inserts the rows of one table in groups. A row that refers to another
// one of the table waits until that is inserted.
type loader struct {
	q          *Q
	name       string
	columns    []string
	id, parent int
	seen       map[string]bool
	waiting    map[string][][]any
	group      [][]any
}

func (q *Q) newLoader(ctx context.Context, tables []table, head dumpTable) (*loader, error) {
	i := slices.IndexFunc(tables, func(t table) bool { return t.name == head.Table })
	if i < 0 {
		return nil, badDump("unknown table %q in the dump", head.Table)
	}
	// Names become part of a statement, so only known ones are accepted.
	known, err := q.columns(ctx, head.Table)
	if err != nil {
		return nil, err
	}
	seenCols := make(map[string]bool, len(head.Columns))
	for _, c := range head.Columns {
		if !slices.Contains(known, c) {
			return nil, badDump("unknown column %q of %s in the dump", c, head.Table)
		}
		if seenCols[c] {
			return nil, badDump("duplicate column %q of %s in the dump", c, head.Table)
		}
		seenCols[c] = true
	}
	l := &loader{q: q, name: head.Table, columns: head.Columns, parent: -1, seen: map[string]bool{}, waiting: map[string][][]any{}}
	if tables[i].parent != "" {
		l.id, l.parent = slices.Index(head.Columns, "id"), slices.Index(head.Columns, tables[i].parent)
	}
	return l, nil
}

func (l *loader) add(ctx context.Context, row []any) error {
	if len(row) != len(l.columns) {
		return badDump("a row of %s in the dump has %d values instead of %d", l.name, len(row), len(l.columns))
	}
	if l.parent < 0 {
		return l.insert(ctx, row)
	}
	if parent, ok := row[l.parent].(string); ok && !l.seen[parent] {
		l.waiting[parent] = append(l.waiting[parent], row)
		return nil
	}
	ready := [][]any{row}
	for len(ready) > 0 {
		row, ready = ready[0], ready[1:]
		if err := l.insert(ctx, row); err != nil {
			return err
		}
		id, _ := row[l.id].(string)
		l.seen[id] = true
		ready = append(ready, l.waiting[id]...)
		delete(l.waiting, id)
	}
	return nil
}

func (l *loader) insert(ctx context.Context, row []any) error {
	l.group = append(l.group, row)
	// SQLite takes at most 32766 values in one statement.
	if len(l.group) < 100 {
		return nil
	}
	return l.flush(ctx)
}

func (l *loader) flush(ctx context.Context) error {
	if len(l.group) == 0 {
		return nil
	}
	marks := "(" + strings.TrimSuffix(strings.Repeat("?, ", len(l.columns)), ", ") + ")"
	args := make([]any, 0, len(l.group)*len(l.columns))
	for _, row := range l.group {
		args = append(args, row...)
	}
	err := l.q.Exec(ctx, "INSERT INTO "+l.name+" ("+strings.Join(l.columns, ", ")+") VALUES "+
		strings.TrimSuffix(strings.Repeat(marks+", ", len(l.group)), ", "), args...)
	if err != nil {
		if ctx.Err() == nil && !IsDiskFull(err) && (Broken(err) || isSQLiteMismatch(err)) {
			return badDump("load %s: %w", l.name, err)
		}
		return fmt.Errorf("load %s: %w", l.name, err)
	}
	l.group = l.group[:0]
	return nil
}

func (l *loader) finish(ctx context.Context) error {
	if l == nil {
		return nil
	}
	if len(l.waiting) > 0 {
		return badDump("the dump lacks rows of %s that others refer to", l.name)
	}
	return l.flush(ctx)
}

// CopyTo writes a consistent copy of a SQLite database to a new file.
func (db *DB) CopyTo(ctx context.Context, path string) error {
	if err := private(path); err != nil {
		return err
	}
	return db.Q().Exec(ctx, `VACUUM INTO ?`, path)
}

// OpenFile opens a SQLite file.
func OpenFile(ctx context.Context, path string) (*DB, error) { return openSQLite(ctx, path) }

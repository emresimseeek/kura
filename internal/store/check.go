package store

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jmoiron/sqlx"
)

// Contents is what a copy of a database holds.
type Contents struct {
	// Rows of each table.
	Rows map[string]int64
	// Files are the hashes of all files that the database lists.
	Files map[string]bool
}

// Known tells whether this version of Kura knows a version of the data.
func Known(d Dialect, version string) (bool, error) {
	all, err := migrationsFor(d)
	return slices.ContainsFunc(all, func(m migration) bool { return m.version == version }), err
}

// CheckDump reads a dump to its end and tells what it holds. It fails when the
// dump is damaged or a table of that version is not in it. It holds one row in
// memory.
func CheckDump(r io.Reader, d Dialect, version string) (Contents, error) {
	out := Contents{Rows: map[string]int64{}, Files: map[string]bool{}}
	tables, err := tablesUpTo(d, version)
	if err != nil {
		return out, err
	}
	src := &dumpReader{r: r}
	in := json.NewDecoder(bufio.NewReaderSize(src, 1<<16))
	var head *dumpTable
	hash := -1
	for {
		var line json.RawMessage
		err := in.Decode(&line)
		if errors.Is(err, io.EOF) {
			if src.err != nil {
				return out, fmt.Errorf("read dump: %w", src.err)
			}
			break
		}
		if err != nil {
			if src.err != nil {
				return out, fmt.Errorf("read dump: %w", src.err)
			}
			return out, badDump("read dump: %w", err)
		}
		if line[0] == '{' {
			head = &dumpTable{}
			if err := json.Unmarshal(line, head); err != nil {
				return out, badDump("read dump: %w", err)
			}
			if !slices.ContainsFunc(tables, func(t table) bool { return t.name == head.Table }) {
				return out, badDump("unknown table %q in the dump", head.Table)
			}
			if _, twice := out.Rows[head.Table]; twice {
				return out, badDump("%s is twice in the dump", head.Table)
			}
			out.Rows[head.Table], hash = 0, -1
			if head.Table == "files" {
				hash = slices.Index(head.Columns, "sha256")
			}
			continue
		}
		if head == nil {
			return out, badDump("this is not a dump")
		}
		var row []json.RawMessage
		if err := json.Unmarshal(line, &row); err != nil {
			return out, badDump("read dump: %w", err)
		}
		if len(row) != len(head.Columns) {
			return out, badDump("a row of %s in the dump has %d values instead of %d", head.Table, len(row), len(head.Columns))
		}
		out.Rows[head.Table]++
		if hash >= 0 {
			var sha string
			if err := json.Unmarshal(row[hash], &sha); err != nil {
				return out, badDump("read dump: %w", err)
			}
			out.Files[sha] = true
		}
	}
	for _, t := range tables {
		if _, there := out.Rows[t.name]; !there {
			return out, badDump("the dump has no table %s", t.name)
		}
	}
	return out, nil
}

// CheckDumpInto loads a dump into a new temporary SQLite database at dbPath
// migrated to version, verifies every table expected by engine at version is
// present once, checks all references and constraints, and returns what it
// holds. The caller owns deleting dbPath.
func CheckDumpInto(ctx context.Context, r io.Reader, dbPath string, engine Dialect, version string) (Contents, error) {
	out := Contents{Rows: map[string]int64{}, Files: map[string]bool{}}
	tables, err := tablesUpTo(engine, version)
	if err != nil {
		return out, err
	}
	absDir, err := filepath.Abs(filepath.Dir(dbPath))
	if err != nil {
		return out, err
	}
	tempStoreDirMu.Lock()
	defer tempStoreDirMu.Unlock()
	db, err := openTempSQLite(ctx, dbPath)
	if err != nil {
		return out, err
	}
	defer db.Close()
	if err := setTempStoreDir(ctx, db, absDir); err != nil {
		return out, err
	}
	defer func() {
		// Revert before db.Close() so no later SQLite connection targets a deleted check folder.
		_ = db.Q().Exec(context.WithoutCancel(ctx), `PRAGMA temp_store_directory = ''`)
	}()
	if err := db.MigrateTo(ctx, version); err != nil {
		return out, err
	}
	err = db.load(ctx, r, tables, func(q *Q) error {
		return readContents(ctx, q, tables, &out)
	})
	return out, err
}

func readContents(ctx context.Context, q *Q, tables []table, out *Contents) error {
	for _, t := range tables {
		var n int64
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM `+t.name); err != nil {
			return err
		}
		out.Rows[t.name] = n
	}
	var hashes []string
	if err := q.Select(ctx, &hashes, `SELECT DISTINCT sha256 FROM files`); err != nil {
		return err
	}
	for _, sha := range hashes {
		out.Files[sha] = true
	}
	return nil
}

// CheckFile runs the checks of SQLite on a copy of a database and tells what it
// holds. It writes nothing. Nobody else may change the file meanwhile.
func CheckFile(ctx context.Context, path, version string) (Contents, error) {
	out := Contents{Rows: map[string]int64{}, Files: map[string]bool{}}
	q := url.Values{"mode": {"ro"}, "immutable": {"1"}, "_pragma": {"cache_size(-8000)"}}
	x, err := sqlx.Open("sqlite", (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: q.Encode()}).String())
	if err != nil {
		return out, err
	}
	db := &DB{x: x, Dialect: SQLite, Path: path}
	defer db.Close()
	var found []string
	if err := db.Q().Select(ctx, &found, `PRAGMA integrity_check(3)`); err != nil {
		return out, err
	}
	if !slices.Equal(found, []string{"ok"}) {
		// A message can have several lines.
		return out, errors.New(strings.Join(strings.Fields(strings.Join(found, " ")), " "))
	}
	// Rows that refer to missing ones cannot be restored.
	found = nil
	if err := db.Q().Select(ctx, &found, `SELECT DISTINCT "table" FROM pragma_foreign_key_check()`); err != nil {
		return out, err
	}
	if len(found) > 0 {
		return out, fmt.Errorf("rows refer to missing ones in %s", strings.Join(found, ", "))
	}
	if got, err := db.Version(ctx); err != nil {
		return out, err
	} else if got != version {
		return out, fmt.Errorf("it has version %q instead of %q", got, version)
	}
	tables, err := tablesUpTo(SQLite, version)
	if err != nil {
		return out, err
	}
	if err := readContents(ctx, db.Q(), tables, &out); err != nil {
		return out, err
	}
	return out, nil
}

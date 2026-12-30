package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
)

func TestCheckDump(t *testing.T) {
	const version = "0001_core"
	tables, err := tablesUpTo(SQLite, version)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, x := range tables {
		out.WriteString(`{"table":"` + x.name + `","columns":["id","sha256"]}` + "\n")
		if x.name == "files" {
			out.WriteString(`["1","aa"]` + "\n" + `["2","bb"]` + "\n" + `["3","aa"]` + "\n")
		}
	}
	whole, last := out.String(), tables[len(tables)-1].name
	got, err := CheckDump(strings.NewReader(whole), SQLite, version)
	if err != nil || got.Rows["files"] != 3 || got.Rows["users"] != 0 || len(got.Rows) != len(tables) || len(got.Files) != 2 || !got.Files["bb"] {
		t.Errorf("a whole dump: %+v, %v", got, err)
	}
	for name, dump := range map[string]string{
		"empty":         "",
		"cut":           strings.Replace(whole, `["3","aa"]`, `["3","a`, 1),
		"short row":     strings.Replace(whole, `["3","aa"]`, `["3"]`, 1),
		"without last":  whole[:strings.LastIndex(whole, `{"table":"`+last)],
		"twice":         whole + `{"table":"` + last + `","columns":["id"]}`,
		"unknown":       whole + `{"table":"nobody","columns":["id"]}`,
		"rows at first": `["1"]` + whole,
	} {
		if got, err := CheckDump(strings.NewReader(dump), SQLite, version); err == nil {
			t.Errorf("%s was accepted: %+v", name, got)
		}
	}
}

func TestCheckDumpInto(t *testing.T) {
	ctx := t.Context()
	const version = "0001_core"
	srcPath := filepath.Join(t.TempDir(), "src.db")
	src, err := openSQLite(ctx, srcPath)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if err := src.MigrateTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	if err := src.Q().Exec(ctx, `INSERT INTO users (id, kind, email, name, created_at, updated_at) VALUES ('u1', 'human', 'a@example.com', 'Ada', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := src.Q().Exec(ctx, `INSERT INTO workspaces (id, name, slug, created_at, updated_at) VALUES ('w1', 'Nova', 'nova', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := src.Q().Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role, joined_at) VALUES ('w1', 'u1', 'owner', 1)`); err != nil {
		t.Fatal(err)
	}
	var raw strings.Builder
	wantRows, err := src.CountedDump(ctx, &raw)
	if err != nil {
		t.Fatal(err)
	}
	whole := raw.String()
	dstPath := filepath.Join(t.TempDir(), "check.db")
	got, err := CheckDumpInto(ctx, strings.NewReader(whole), dstPath, SQLite, version)
	if err != nil {
		t.Fatalf("valid dump failed: %v", err)
	}
	if got.Rows["users"] != wantRows["users"] || got.Rows["workspace_members"] != 1 {
		t.Fatalf("got rows %+v, want %+v", got.Rows, wantRows)
	}
	// Migrated to the manifest version, not latest.
	checkDB, err := OpenFile(ctx, dstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer checkDB.Close()
	if v, err := checkDB.Version(ctx); err != nil || v != version {
		t.Fatalf("temp db version = %q, err = %v; want %q", v, err, version)
	}

	// Missing referenced row must fail as a dump error and name the table.
	head := `{"table":"users"`
	before, users, ok := strings.Cut(whole, head)
	if !ok {
		t.Fatal("missing users table")
	}
	cols, rows, _ := strings.Cut(users, "\n")
	_, rest, _ := strings.Cut(rows, "\n{")
	missingRef := before + head + cols + "\n{" + rest
	badPath := filepath.Join(t.TempDir(), "bad-ref.db")
	if _, err := CheckDumpInto(ctx, strings.NewReader(missingRef), badPath, SQLite, version); err == nil || !IsDumpError(err) || !strings.Contains(err.Error(), "workspace_members") {
		t.Fatalf("missing ref err = %v, want IsDumpError naming workspace_members", err)
	}

	// Missing table, duplicate table, and duplicate column must fail as dump errors.
	tables, err := tablesUpTo(SQLite, version)
	if err != nil {
		t.Fatal(err)
	}
	last := tables[len(tables)-1].name
	for name, dump := range map[string]string{
		"missing table":    whole[:strings.LastIndex(whole, `{"table":"`+last)],
		"duplicate table":  whole + `{"table":"` + last + `","columns":["id"]}` + "\n",
		"duplicate column": strings.Replace(whole, `["id","kind"`, `["id","id"`, 1),
	} {
		p := filepath.Join(t.TempDir(), strings.ReplaceAll(name, " ", "-")+".db")
		if _, err := CheckDumpInto(ctx, strings.NewReader(dump), p, SQLite, version); err == nil || !IsDumpError(err) {
			t.Errorf("%s: got %v, want IsDumpError", name, err)
		}
	}
}

func TestCheckDumpIOErrorAndCancel(t *testing.T) {
	ctx := t.Context()
	const version = "0001_core"
	srcPath := filepath.Join(t.TempDir(), "src.db")
	src, err := openSQLite(ctx, srcPath)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if err := src.MigrateTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	if err := src.Q().Exec(ctx, `INSERT INTO users (id, kind, email, name, created_at, updated_at) VALUES ('u1', 'human', 'a@example.com', 'Ada', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	var raw strings.Builder
	if _, err := src.CountedDump(ctx, &raw); err != nil {
		t.Fatal(err)
	}
	whole := raw.String()
	ioErr := errors.New("disk I/O error")
	prefix := whole[:strings.Index(whole, "\n")+20]
	if _, err := CheckDump(io.MultiReader(strings.NewReader(prefix), iotest.ErrReader(ioErr)), SQLite, version); !errors.Is(err, ioErr) || IsDumpError(err) {
		t.Fatalf("CheckDump I/O err = %v, want non-dump error wrapping %v", err, ioErr)
	}
	dst := filepath.Join(t.TempDir(), "io.db")
	if _, err := CheckDumpInto(ctx, io.MultiReader(strings.NewReader(prefix), iotest.ErrReader(ioErr)), dst, SQLite, version); !errors.Is(err, ioErr) || IsDumpError(err) {
		t.Fatalf("CheckDumpInto I/O err = %v, want non-dump error wrapping %v", err, ioErr)
	}

	// Canceling context mid-stream must not report dump damage.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancelAfter := &cancelReader{r: strings.NewReader(whole), limit: len(prefix), cancel: cancel}
	cancelDst := filepath.Join(t.TempDir(), "cancel.db")
	if _, err := CheckDumpInto(cancelCtx, cancelAfter, cancelDst, SQLite, version); err == nil || IsDumpError(err) {
		t.Fatalf("CheckDumpInto canceled err = %v, want non-dump error", err)
	}
}

type cancelReader struct {
	r      io.Reader
	limit  int
	read   int
	cancel context.CancelFunc
}

func (c *cancelReader) Read(p []byte) (int, error) {
	if len(p) > c.limit-c.read && c.read < c.limit {
		p = p[:c.limit-c.read]
	}
	n, err := c.r.Read(p)
	c.read += n
	if c.read >= c.limit {
		c.cancel()
	}
	return n, err
}

func TestCheckDumpForeignKeyCheckError(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "fk.db")
	db, err := openTempSQLite(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Q().Exec(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if err := db.Q().Exec(ctx, `CREATE TABLE parent_no_pk (id TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Q().Exec(ctx, `CREATE TABLE broken_child (id TEXT PRIMARY KEY, missing_id TEXT REFERENCES parent_no_pk (id))`); err != nil {
		t.Fatal(err)
	}
	if err := db.Q().Exec(ctx, `INSERT INTO broken_child (id, missing_id) VALUES ('c1', 'm1')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Q().Exec(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	err = db.Tx(ctx, func(q *Q) error {
		check, err := q.deferReferences(ctx)
		if err != nil {
			return err
		}
		return check()
	})
	if err == nil || IsDumpError(err) {
		t.Fatalf("pragma_foreign_key_check failure = %v, want non-dump error", err)
	}
}

func TestCheckDumpIntoSpillsToCheckDir(t *testing.T) {
	ctx := t.Context()
	const version = "0001_core"
	roDir := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(roDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })
	t.Setenv("SQLITE_TMPDIR", roDir)
	t.Setenv("TMPDIR", roDir)
	t.Chdir(roDir)

	srcDir := t.TempDir()
	src, err := openSQLite(ctx, filepath.Join(srcDir, "src.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if err := src.MigrateTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	// Scatter long UNIQUE email keys across existing B-tree pages so later
	// 100-row INSERT batches modify well over 16 pages and spill the 64 KiB
	// statement journal (and SQLite's SELECT DISTINCT sha256 uses a temp b-tree).
	pad := strings.Repeat("x", 1500)
	if err := src.Tx(ctx, func(q *Q) error {
		for i := range 500 {
			id := fmt.Sprintf("u%04d", i)
			email := fmt.Sprintf("%04d-%s@example.com", (i*97)%500, pad)
			if err := q.Exec(ctx, `INSERT INTO users (id, kind, email, name, created_at, updated_at) VALUES (?, 'human', ?, ?, 1, 1)`, id, email, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var raw strings.Builder
	if _, err := src.CountedDump(ctx, &raw); err != nil {
		t.Fatal(err)
	}

	checkDir := t.TempDir()
	dbPath := filepath.Join(checkDir, "check.db")
	// Verify setTempStoreDir rejects a non-writable directory.
	probe, err := openTempSQLite(ctx, filepath.Join(t.TempDir(), "probe.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := setTempStoreDir(ctx, probe, roDir); err == nil {
		_ = probe.Close()
		t.Skip("filesystem ignores 0500 directory permissions (running privileged)")
	}
	// Verify temp_store_directory is pointed at checkDir during openTempSQLite+setTempStoreDir.
	tempStoreDirMu.Lock()
	if err := setTempStoreDir(ctx, probe, checkDir); err != nil {
		tempStoreDirMu.Unlock()
		_ = probe.Close()
		t.Fatal(err)
	}
	var setDir string
	if err := probe.Q().Get(ctx, &setDir, `PRAGMA temp_store_directory`); err != nil {
		_ = probe.Q().Exec(context.WithoutCancel(ctx), `PRAGMA temp_store_directory = ''`)
		tempStoreDirMu.Unlock()
		_ = probe.Close()
		t.Fatal(err)
	}
	_ = probe.Q().Exec(context.WithoutCancel(ctx), `PRAGMA temp_store_directory = ''`)
	tempStoreDirMu.Unlock()
	if setDir != checkDir {
		_ = probe.Close()
		t.Fatalf("temp_store_directory = %q, want %q", setDir, checkDir)
	}

	got, err := CheckDumpInto(ctx, strings.NewReader(raw.String()), dbPath, SQLite, version)
	if err != nil {
		_ = probe.Close()
		t.Fatalf("CheckDumpInto with read-only temp dirs failed: %v", err)
	}
	if got.Rows["users"] != 500 {
		_ = probe.Close()
		t.Fatalf("users = %d, want 500", got.Rows["users"])
	}
	// Global temp_store_directory must be reverted (NULL, zero rows) when CheckDumpInto returns.
	var afterDirs []string
	if err := probe.Q().Select(ctx, &afterDirs, `PRAGMA temp_store_directory`); err != nil {
		_ = probe.Close()
		t.Fatal(err)
	}
	_ = probe.Close()
	if len(afterDirs) != 0 && afterDirs[0] != "" {
		t.Fatalf("temp_store_directory stayed %v after CheckDumpInto", afterDirs)
	}
}

func TestIsDiskFull(t *testing.T) {
	if !IsDiskFull(syscall.ENOSPC) {
		t.Error("ENOSPC should be disk full")
	}
	if !IsDiskFull(fmt.Errorf("write dump: %w", syscall.ENOSPC)) {
		t.Error("wrapped ENOSPC should be disk full")
	}
	if IsDiskFull(errors.New("other error")) {
		t.Error("unrelated error should not be disk full")
	}
	ctx := t.Context()
	db, err := openTempSQLite(ctx, filepath.Join(t.TempDir(), "full.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Q().Exec(ctx, `PRAGMA max_page_count = 10`); err != nil {
		t.Fatal(err)
	}
	if err := db.Q().Exec(ctx, `CREATE TABLE fill (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("a", 10000)
	var fullErr error
	for i := range 20 {
		if err := db.Q().Exec(ctx, `INSERT INTO fill (id, body) VALUES (?, ?)`, i, big); err != nil {
			fullErr = err
			break
		}
	}
	if fullErr == nil || !IsDiskFull(fullErr) {
		t.Fatalf("expected SQLITE_FULL error recognized by IsDiskFull, got %v", fullErr)
	}
}

func TestDeferReferencesMixedCaseSchema(t *testing.T) {
	url := os.Getenv("KURA_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("KURA_TEST_POSTGRES_URL is not set")
	}
	ctx := t.Context()
	db, err := Open(ctx, url, "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema := "MixedCase_" + strings.ReplaceAll(NewID(), "-", "")
	if err := db.Q().Exec(ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Q().Exec(context.Background(), `DROP SCHEMA IF EXISTS "`+schema+`" CASCADE`)
	})
	if err := db.Tx(ctx, func(q *Q) error {
		if err := q.Exec(ctx, `SET LOCAL search_path TO "`+schema+`"`); err != nil {
			return err
		}
		if err := q.Exec(ctx, `CREATE TABLE parent_item (id TEXT PRIMARY KEY)`); err != nil {
			return err
		}
		if err := q.Exec(ctx, `CREATE TABLE child_item (id TEXT PRIMARY KEY, parent_id TEXT NOT NULL REFERENCES parent_item (id))`); err != nil {
			return err
		}
		check, err := q.deferReferences(ctx)
		if err != nil {
			return err
		}
		// Child before parent succeeds while deferred.
		if err := q.Exec(ctx, `INSERT INTO child_item (id, parent_id) VALUES ('c1', 'p1')`); err != nil {
			return err
		}
		if err := q.Exec(ctx, `INSERT INTO parent_item (id) VALUES ('p1')`); err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		var deferred bool
		if err := q.Get(ctx, &deferred, `SELECT c.condeferrable OR c.condeferred FROM pg_constraint c
			WHERE c.contype = 'f' AND c.connamespace = quote_ident(current_schema())::regnamespace`); err != nil {
			return err
		}
		if deferred {
			t.Fatal("constraint stayed deferrable or deferred after check()")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A backup is loaded in the order in which the tables were made, so a column that
// points at a younger table has to wait with its check until the end.
func TestReferencesToYoungerTablesWait(t *testing.T) {
	all, err := migrationsFor(SQLite)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := tablesUpTo(SQLite, all[len(all)-1].version)
	if err != nil {
		t.Fatal(err)
	}
	place := map[string]int{}
	for i, x := range tables {
		place[x.name] = i
	}
	added := regexp.MustCompile(`(?m)^ALTER TABLE (\w+) ADD COLUMN (\w+) .*REFERENCES (\w+) .*;`)
	for _, m := range all {
		for _, f := range added.FindAllStringSubmatch(m.sql, -1) {
			if place[f[3]] > place[f[1]] && !strings.Contains(f[0], "DEFERRABLE INITIALLY DEFERRED") {
				t.Errorf("%s: %s.%s points at the younger table %s and must be DEFERRABLE INITIALLY DEFERRED", m.version, f[1], f[2], f[3])
			}
		}
	}
}

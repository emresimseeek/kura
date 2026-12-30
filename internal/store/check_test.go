package store

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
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

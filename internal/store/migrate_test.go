package store_test

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestMigrateFromEmpty(t *testing.T) {
	var heads []string
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			ctx, db := t.Context(), storetest.Empty(t, d)
			if v, err := db.Version(ctx); v != "" || err != nil {
				t.Fatalf("an empty database has version %q, %v", v, err)
			}
			if err := db.MigrateTo(ctx, "0000_unknown"); err == nil {
				t.Fatal("an unknown version was accepted")
			}
			if err := db.MigrateTo(ctx, "0001_core"); err != nil {
				t.Fatal(err)
			}
			if v, err := db.Version(ctx); v != "0001_core" || err != nil {
				t.Fatalf("got version %q, %v", v, err)
			}
			if err := db.Q().Insert(ctx, "settings", "key, value", "kept", "yes"); err != nil {
				t.Fatal(err)
			}
			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			v, err := db.Version(ctx)
			if v <= "0001_core" || err != nil {
				t.Fatalf("got version %q, %v", v, err)
			}
			var kept string
			if err := db.Q().Get(ctx, &kept, `SELECT value FROM settings WHERE key = 'kept'`); err != nil || kept != "yes" {
				t.Fatalf("got %q, %v", kept, err)
			}

			// Both databases have the same tables with the same columns.
			var out strings.Builder
			if err := db.Dump(ctx, &out); err != nil {
				t.Fatal(err)
			}
			var tables []string
			for line := range strings.Lines(out.String()) {
				if strings.HasPrefix(line, "{") {
					tables = append(tables, line)
				}
			}
			if heads == nil {
				heads = tables
			} else if !slices.Equal(heads, tables) {
				t.Errorf("the databases differ:\n%v\n%v", heads, tables)
			}

			if d == store.SQLite {
				found, _ := filepath.Glob(db.Path + ".before-*")
				if len(found) != 1 {
					t.Fatalf("copies made before the migration: %v", found)
				}
				old, err := store.OpenFile(ctx, found[0])
				if err != nil {
					t.Fatal(err)
				}
				defer old.Close()
				if v, err := old.Version(ctx); v != "0001_core" || err != nil {
					t.Errorf("the copy has version %q, %v", v, err)
				}
			}
			// Data of a newer Kura is left alone.
			if err := db.Q().Insert(ctx, "schema_migrations", "version, applied_at", "9999_future", 1); err != nil {
				t.Fatal(err)
			}
			if err := db.Dump(ctx, &out); err == nil {
				t.Error("a newer database was dumped")
			}
		})
	}
}

// Several servers may start at the same time on a new PostgreSQL database.
func TestMigrateTogether(t *testing.T) {
	db := storetest.Empty(t, store.Postgres)
	// Connected beforehand, so that they really start together.
	var ready sync.WaitGroup
	ready.Add(8)
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			if err := db.Tx(t.Context(), func(*store.Q) error { ready.Done(); ready.Wait(); return nil }); err != nil {
				t.Error(err)
			}
			if err := db.Migrate(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
}

// The driver ignores options that it does not know, so they are checked here.
func TestSQLiteOptions(t *testing.T) {
	db, err := store.Open(t.Context(), "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for name, want := range map[string]string{"foreign_keys": "1", "journal_mode": "wal", "synchronous": "1", "busy_timeout": "10000"} {
		var got string
		if err := db.Q().Get(t.Context(), &got, "PRAGMA "+name); err != nil || got != want {
			t.Errorf("%s is %q, want %q (%v)", name, got, want, err)
		}
	}
}

// Changing the states of an agent takes a new column, which must lose neither
// a state nor the rows that belong to an issue.
func TestMigrateAgentStates(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), storetest.Empty(t, d)
			if err := db.MigrateTo(ctx, "0007_fonts"); err != nil {
				t.Fatal(err)
			}
			q := db.Q()
			insert := func(table, columns string, args ...any) {
				t.Helper()
				if err := q.Insert(ctx, table, columns, args...); err != nil {
					t.Fatal(err)
				}
			}
			insert("workspaces", "id, slug, name, created_at, updated_at", "w", "w", "W", 1, 1)
			insert("projects", "id, workspace_id, key, name, rank, created_at, updated_at", "p", "w", "P", "P", "a", 1, 1)
			insert("issue_types", "id, project_id, name, level, rank", "t", "p", "Task", "standard", "a")
			insert("statuses", "id, project_id, name, slug, category, rank", "s", "p", "Todo", "todo", "todo", "a")
			states := []string{"", "needs_approval", "queued", "working", "not_started"}
			for i, state := range states {
				var stored, parent any
				if state != "" {
					stored, parent = state, "i0"
				}
				id := "i" + strconv.Itoa(i)
				insert("issues", "id, project_id, number, type_id, status_id, parent_id, title, agent_state, rank, created_at, updated_at", id, "p", i+1, "t", "s", parent, state, stored, "a", 1, 1)
				insert("comments", "id, issue_id, body, created_at", "c"+id, id, "text", 1)
			}
			insert("issue_links", "id, source_id, target_id, kind, created_at", "l", "i1", "i2", "blocks", 1)

			if err := db.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			for what, query := range map[string]string{
				"issues with their state": `SELECT COUNT(*) FROM issues WHERE COALESCE(agent_state, '') = title AND agent_seen_at IS NULL`,
				"comments":                `SELECT COUNT(*) FROM comments`,
				"children, and the parent when the link is there": `SELECT COUNT(*) FROM issues WHERE parent_id = 'i0' OR id IN (SELECT 'i0' FROM issue_links)`,
			} {
				var n int
				if err := q.Get(ctx, &n, query); err != nil || n != len(states) {
					t.Errorf("%s: %d, %v", what, n, err)
				}
			}
			for _, state := range []string{"quiet", "waiting"} {
				if err := q.Exec(ctx, `UPDATE issues SET agent_state = ? WHERE id = 'i3'`, state); err != nil {
					t.Error(err)
				}
			}
			if err := q.Exec(ctx, `UPDATE issues SET agent_state = 'unknown' WHERE id = 'i3'`); !store.Broken(err) {
				t.Errorf("an unknown state: %v", err)
			}
		})
	}
}

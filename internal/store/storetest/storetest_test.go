package storetest

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

func TestMain(m *testing.M) { os.Exit(Main(m)) }

func newTestEntry(t *testing.T) (*pgEntry, *store.DB) {
	t.Helper()
	serverOrSkip(t)
	tmpl, err := migratedTemplate()
	if err != nil {
		t.Fatal(err)
	}
	name := newName()
	if err := onServer(t.Context(), "CREATE DATABASE "+name+" TEMPLATE "+tmpl); err != nil {
		t.Fatal(err)
	}
	address, err := addressOf(name)
	if err != nil {
		if derr := onServer(context.Background(), dropDatabase(name)); derr != nil {
			t.Error(derr)
		}
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), address, "")
	if err != nil {
		if derr := onServer(context.Background(), dropDatabase(name)); derr != nil {
			t.Error(derr)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		if err := onServer(context.Background(), dropDatabase(name)); err != nil {
			t.Error(err)
		}
	})
	entry, err := inspectPostgres(t.Context(), name, db)
	if err != nil {
		t.Fatal(err)
	}
	return entry, db
}

func schemaVersions(t *testing.T, db *store.DB) []string {
	t.Helper()
	var versions []string
	if err := db.Q().Select(t.Context(), &versions, "SELECT version::text FROM schema_migrations ORDER BY version"); err != nil {
		t.Fatal(err)
	}
	return versions
}

func TestResetPostgresClearsData(t *testing.T) {
	entry, db := newTestEntry(t)
	ctx := t.Context()
	q := db.Q()

	versionsBefore := schemaVersions(t, db)
	if err := q.Insert(ctx, "workspaces", "id, slug, name, created_at, updated_at", "w1", "ws", "Workspace", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := q.Insert(ctx, "projects", "id, workspace_id, key, name, rank, created_at, updated_at", "p1", "w1", "TST", "Test", "V", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := q.Insert(ctx, "statuses", "id, project_id, name, slug, category, rank", "s1", "p1", "Todo", "todo", "todo", "V"); err != nil {
		t.Fatal(err)
	}
	if err := q.AddSearchWords(ctx, []string{"lantern"}); err != nil {
		t.Fatal(err)
	}
	snap, err := db.SyncSearchWords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Count() == 0 || !db.KnownSearchWord("lantern") {
		t.Fatalf("search word snapshot not populated: count=%d", snap.Count())
	}

	reason, err := resetPostgres(ctx, entry, db)
	if err != nil {
		t.Fatalf("resetPostgres error: %v", err)
	}
	if reason != "" {
		t.Fatalf("resetPostgres discarded clean database: %s", reason)
	}

	for _, table := range []string{"workspaces", "projects", "statuses", "search_words"} {
		var count int
		if err := q.Get(ctx, &count, "SELECT COUNT(*) FROM "+table); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Errorf("%s has %d rows after reset, want 0", table, count)
		}
	}
	if got := schemaVersions(t, db); !slices.Equal(got, versionsBefore) {
		t.Errorf("schema_migrations changed: got %d entries, want %d", len(got), len(versionsBefore))
	}
	if db.KnownSearchWord("lantern") {
		t.Error("search word snapshot still contains word after reset")
	}
	snap, err = db.SyncSearchWords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Count() != 0 || snap.Seq() != 0 {
		t.Errorf("search word snapshot after reset sync: count=%d seq=%d, want 0, 0", snap.Count(), snap.Seq())
	}

	// Resetting an already empty database should also succeed without discarding.
	reason, err = resetPostgres(ctx, entry, db)
	if err != nil {
		t.Fatalf("second resetPostgres error: %v", err)
	}
	if reason != "" {
		t.Fatalf("second resetPostgres discarded empty database: %s", reason)
	}
}

func TestResetPostgresRefusesDirtyState(t *testing.T) {
	ctx := t.Context()

	t.Run("renamed table", func(t *testing.T) {
		entry, db := newTestEntry(t)
		if err := db.Q().Exec(ctx, "ALTER TABLE runner_program_states RENAME TO runner_program_states_gone"); err != nil {
			t.Fatal(err)
		}
		reason, err := resetPostgres(ctx, entry, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if reason != "schema changed" {
			t.Fatalf("reason = %q, want %q", reason, "schema changed")
		}
	})

	t.Run("added column", func(t *testing.T) {
		entry, db := newTestEntry(t)
		if err := db.Q().Exec(ctx, "ALTER TABLE settings ADD COLUMN extra_test_col TEXT"); err != nil {
			t.Fatal(err)
		}
		reason, err := resetPostgres(ctx, entry, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if reason != "schema changed" {
			t.Fatalf("reason = %q, want %q", reason, "schema changed")
		}
	})

	t.Run("session advisory lock", func(t *testing.T) {
		entry, db := newTestEntry(t)
		if err := db.Q().Exec(ctx, "SELECT pg_advisory_lock(42424242)"); err != nil {
			t.Fatal(err)
		}
		reason, err := resetPostgres(ctx, entry, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if reason != "advisory lock held" {
			t.Fatalf("reason = %q, want %q", reason, "advisory lock held")
		}
	})

	t.Run("foreign connection", func(t *testing.T) {
		entry, db := newTestEntry(t)
		addr, err := addressOf(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		other, err := store.Open(ctx, addr, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { other.Close() })

		reason, err := resetPostgres(ctx, entry, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if reason != "1 foreign connection open" {
			t.Fatalf("reason = %q, want %q", reason, "1 foreign connection open")
		}
	})

	t.Run("column statistics", func(t *testing.T) {
		entry, db := newTestEntry(t)
		if err := db.Q().Insert(ctx, "settings", "key, value", "k", "v"); err != nil {
			t.Fatal(err)
		}
		if err := db.Q().Exec(ctx, "ANALYZE settings"); err != nil {
			t.Fatal(err)
		}
		reason, err := resetPostgres(ctx, entry, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if reason != "column statistics present" {
			t.Fatalf("reason = %q, want %q", reason, "column statistics present")
		}
	})

	t.Run("closed database", func(t *testing.T) {
		entry, db := newTestEntry(t)
		db.Close()
		reason, err := resetPostgres(ctx, entry, db)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if reason != "database was closed" {
			t.Fatalf("reason = %q, want %q", reason, "database was closed")
		}
	})
}

func TestPostgresPoolReusesDatabase(t *testing.T) {
	serverOrSkip(t)
	tmpl, err := migratedTemplate()
	if err != nil {
		t.Fatal(err)
	}
	var (
		firstDB   *store.DB
		firstName string
	)
	t.Run("first", func(t *testing.T) {
		firstDB = checkoutPostgres(t, tmpl)
		if err := firstDB.Q().Get(t.Context(), &firstName, "SELECT current_database()"); err != nil {
			t.Fatal(err)
		}
		if err := firstDB.Q().Insert(t.Context(), "settings", "key, value", "k", "v"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("second", func(t *testing.T) {
		secondDB := checkoutPostgres(t, tmpl)
		var secondName string
		if err := secondDB.Q().Get(t.Context(), &secondName, "SELECT current_database()"); err != nil {
			t.Fatal(err)
		}
		if secondName != firstName {
			t.Fatalf("got database %q, want reused %q", secondName, firstName)
		}
		if secondDB == firstDB {
			t.Fatalf("got reused *store.DB (%p), want fresh pool closed per test", secondDB)
		}
		var count int
		if err := secondDB.Q().Get(t.Context(), &count, "SELECT COUNT(*) FROM settings"); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("settings has %d rows after reuse, want 0", count)
		}
	})
}

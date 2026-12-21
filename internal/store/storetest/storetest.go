// Package storetest runs a test against every supported database.
package storetest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

// Each runs fn on SQLite, and on PostgreSQL when KURA_TEST_POSTGRES_URL points
// at a server where databases may be created.
func Each(t *testing.T, fn func(t *testing.T, db *store.DB)) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			db := Empty(t, d)
			if err := db.Migrate(t.Context()); err != nil {
				t.Fatal(err)
			}
			fn(t, db)
		})
	}
}

// Empty makes a database without tables, and skips the test when there is no
// server for it.
func Empty(t *testing.T, d store.Dialect) *store.DB {
	t.Helper()
	if d == store.Postgres {
		admin := os.Getenv("KURA_TEST_POSTGRES_URL")
		if admin == "" {
			t.Skip("KURA_TEST_POSTGRES_URL is not set")
		}
		return postgres(t, admin)
	}
	db, err := store.Open(t.Context(), "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func postgres(t *testing.T, admin string) *store.DB {
	t.Helper()
	root, err := store.Open(t.Context(), admin, "")
	if err != nil {
		t.Fatal(err)
	}
	name := "kura_test_" + strings.ReplaceAll(store.NewID(), "-", "")
	if err := root.Q().Exec(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	db, err := store.Open(t.Context(), u.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		if err := root.Q().Exec(context.Background(), fmt.Sprintf("DROP DATABASE %s WITH (FORCE)", name)); err != nil {
			t.Error(err)
		}
		root.Close()
	})
	return db
}

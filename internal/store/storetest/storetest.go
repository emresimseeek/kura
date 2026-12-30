// Package storetest runs a test against every supported database.
package storetest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // Windows has no time zones of its own.

	"github.com/emresimseeek/kura/internal/store"
)

// Main runs the tests of a package and then removes what they shared. Packages
// that use Each call it from TestMain.
//
// The server stands in St. John's: for some hours of a day its date is another
// one than in UTC, its offset has half an hour, and its clocks change. So a date
// that is taken from the server and not from a person comes out wrong.
func Main(m *testing.M) int {
	inMain = true
	var err error
	if time.Local, err = time.LoadLocation(Zone); err != nil {
		panic(err)
	}
	defer func() {
		if template.name != "" {
			if err := onServer(context.Background(), dropDatabase(template.name)); err != nil {
				fmt.Fprintln(os.Stderr, "drop the template:", err)
			}
		}
	}()
	return m.Run()
}

// Zone is where servers stand in tests.
const Zone = "America/St_Johns"

var inMain bool

// Each runs fn on SQLite, and on PostgreSQL when KURA_TEST_POSTGRES_URL points
// at a server where databases may be created. The tables are there already. The
// test runs beside others, so all it shares with them is the program.
func Each(t *testing.T, fn func(t *testing.T, db *store.DB)) {
	t.Helper()
	if !inMain {
		t.Fatal("the package needs a TestMain that calls storetest.Main")
	}
	t.Parallel()
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			if d == store.Postgres {
				serverOrSkip(t)
				name, err := migratedTemplate()
				if err != nil {
					t.Fatal(err)
				}
				fn(t, postgres(t, name))
				return
			}
			raw, err := migratedFile()
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, fileName), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			fn(t, sqlite(t, dir))
		})
	}
}

// Empty makes a database without tables, and skips the test when there is no
// server for it.
func Empty(t *testing.T, d store.Dialect) *store.DB {
	t.Helper()
	if d == store.Postgres {
		serverOrSkip(t)
		return postgres(t, "template1")
	}
	return sqlite(t, t.TempDir())
}

// fileName is how store.Open calls the database in its folder.
const fileName = "kura.db"

// migratedFile is a SQLite database with all tables. The migrations run once,
// and each test gets a copy.
var migratedFile = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "kura-test-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := migrated("", dir); err != nil {
		return nil, err
	}
	// Closing it has put everything into the one file.
	if _, err := os.Stat(filepath.Join(dir, fileName+"-wal")); !os.IsNotExist(err) {
		return nil, fmt.Errorf("the database is still open: %w", err)
	}
	return os.ReadFile(filepath.Join(dir, fileName))
})

// template is the same for PostgreSQL: the server copies it for each test.
var template struct {
	once sync.Once
	name string
	err  error
}

func migratedTemplate() (string, error) {
	template.once.Do(func() {
		name := newName()
		if template.err = onServer(context.Background(), "CREATE DATABASE "+name); template.err != nil {
			return
		}
		template.name = name
		var address string
		if address, template.err = addressOf(name); template.err == nil {
			template.err = migrated(address, "")
		}
	})
	return template.name, template.err
}

func migrated(address, dir string) error {
	ctx := context.Background()
	db, err := store.Open(ctx, address, dir)
	if err != nil {
		return err
	}
	err = db.Migrate(ctx)
	if closed := db.Close(); err == nil {
		err = closed
	}
	return err
}

func sqlite(t *testing.T, dir string) *store.DB {
	t.Helper()
	db, err := store.Open(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func postgres(t *testing.T, from string) *store.DB {
	t.Helper()
	name := newName()
	if err := onServer(t.Context(), "CREATE DATABASE "+name+" TEMPLATE "+from); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := onServer(context.Background(), dropDatabase(name)); err != nil {
			t.Error(err)
		}
	})
	address, err := addressOf(name)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), address, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func serverAddress() string { return os.Getenv("KURA_TEST_POSTGRES_URL") }

func serverOrSkip(t *testing.T) {
	t.Helper()
	if serverAddress() == "" {
		t.Skip("KURA_TEST_POSTGRES_URL is not set")
	}
}

func newName() string { return "kura_test_" + strings.ReplaceAll(store.NewID(), "-", "") }

func dropDatabase(name string) string { return "DROP DATABASE " + name + " WITH (FORCE)" }

func addressOf(name string) (string, error) {
	u, err := url.Parse(serverAddress())
	if err != nil {
		return "", err
	}
	u.Path = "/" + name
	return u.String(), nil
}

// onServer runs a statement outside of the databases of the tests.
func onServer(ctx context.Context, statement string) error {
	db, err := store.Open(ctx, serverAddress(), "")
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Q().Exec(ctx, statement)
}

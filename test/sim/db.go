package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	dialectSQLite   = "sqlite"
	dialectPostgres = "postgres"
)

var (
	templateMu    sync.Mutex
	templateBytes []byte
	templateAtMS  int64

	pgTemplateMu   sync.Mutex
	pgTemplateName string
	pgTemplateAtMS int64
	pgTemplateURL  string
)

func simDialect(cfg Config) string {
	if cfg.Dialect == dialectPostgres {
		return dialectPostgres
	}
	return dialectSQLite
}

func openSimDB(ctx context.Context, cfg Config, dir string, atMS int64) (*store.DB, func(), error) {
	if simDialect(cfg) == dialectPostgres {
		return openSimPostgres(ctx, atMS)
	}
	db, err := openMigratedSimDB(ctx, dir, atMS)
	if err != nil {
		return nil, nil, err
	}
	return db, func() { _ = db.Close() }, nil
}

func openMigratedSimDB(ctx context.Context, dir string, atMS int64) (*store.DB, error) {
	templateMu.Lock()
	raw := templateBytes
	cachedAt := templateAtMS
	templateMu.Unlock()

	if len(raw) == 0 || cachedAt != atMS {
		tmp, err := os.MkdirTemp("", "kura-sim-tpl-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		tdb, err := store.Open(ctx, "", tmp)
		if err != nil {
			return nil, err
		}
		if err := tdb.Migrate(ctx); err != nil {
			_ = tdb.Close()
			return nil, err
		}
		if err := tdb.Q().Exec(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			_ = tdb.Close()
			return nil, err
		}
		if err := tdb.Close(); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(tmp + "/kura.db")
		if err != nil {
			return nil, err
		}
		templateMu.Lock()
		templateBytes = data
		templateAtMS = atMS
		raw = data
		templateMu.Unlock()
	}
	if err := os.WriteFile(dir+"/kura.db", raw, 0o600); err != nil {
		return nil, err
	}
	return store.Open(ctx, "", dir)
}

func pgAdminURL() (string, error) {
	raw := strings.TrimSpace(os.Getenv("KURA_TEST_POSTGRES_URL"))
	if raw == "" {
		return "", errors.New("postgres dialect requires KURA_TEST_POSTGRES_URL")
	}
	return raw, nil
}

func pgDatabaseURL(base, name string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	u.Path = "/" + name
	return u.String(), nil
}

func pgExecAdmin(ctx context.Context, base, stmt string) error {
	db, err := store.Open(ctx, base, "")
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Q().Exec(ctx, stmt)
}

func newPGDBName(prefix string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

func openSimPostgres(ctx context.Context, atMS int64) (*store.DB, func(), error) {
	base, err := pgAdminURL()
	if err != nil {
		return nil, nil, err
	}
	tplName, err := ensurePGTemplate(ctx, base, atMS)
	if err != nil {
		return nil, nil, err
	}
	name, err := newPGDBName("kura_sim_")
	if err != nil {
		return nil, nil, err
	}
	if err := pgExecAdmin(ctx, base, "CREATE DATABASE "+name+" TEMPLATE "+tplName); err != nil {
		return nil, nil, fmt.Errorf("create sim postgres db: %w", err)
	}
	dbURL, err := pgDatabaseURL(base, name)
	if err != nil {
		_ = pgExecAdmin(context.Background(), base, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		return nil, nil, err
	}
	db, err := store.Open(ctx, dbURL, "")
	if err != nil {
		_ = pgExecAdmin(context.Background(), base, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		return nil, nil, err
	}
	cleanup := func() {
		_ = db.Close()
		_ = pgExecAdmin(context.Background(), base, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	}
	return db, cleanup, nil
}

func ensurePGTemplate(ctx context.Context, base string, atMS int64) (string, error) {
	pgTemplateMu.Lock()
	defer pgTemplateMu.Unlock()
	if pgTemplateName != "" && pgTemplateAtMS == atMS && pgTemplateURL == base {
		return pgTemplateName, nil
	}
	if pgTemplateName != "" && pgTemplateURL != "" {
		_ = pgExecAdmin(context.Background(), pgTemplateURL, "DROP DATABASE IF EXISTS "+pgTemplateName+" WITH (FORCE)")
		pgTemplateName = ""
	}
	name, err := newPGDBName("kura_sim_tpl_")
	if err != nil {
		return "", err
	}
	if err := pgExecAdmin(ctx, base, "CREATE DATABASE "+name); err != nil {
		return "", fmt.Errorf("create sim postgres template: %w", err)
	}
	tplURL, err := pgDatabaseURL(base, name)
	if err != nil {
		_ = pgExecAdmin(context.Background(), base, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		return "", err
	}
	tdb, err := store.Open(ctx, tplURL, "")
	if err != nil {
		_ = pgExecAdmin(context.Background(), base, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		return "", err
	}
	mErr := tdb.Migrate(ctx)
	cErr := tdb.Close()
	if mErr != nil {
		_ = pgExecAdmin(context.Background(), base, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		return "", fmt.Errorf("migrate sim postgres template: %w", mErr)
	}
	if cErr != nil {
		_ = pgExecAdmin(context.Background(), base, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		return "", cErr
	}
	pgTemplateName = name
	pgTemplateAtMS = atMS
	pgTemplateURL = base
	return name, nil
}

// cleanupPGTemplate drops the cached PostgreSQL template database if created.
func cleanupPGTemplate() {
	pgTemplateMu.Lock()
	name := pgTemplateName
	base := pgTemplateURL
	pgTemplateName = ""
	pgTemplateURL = ""
	pgTemplateMu.Unlock()
	if name == "" || base == "" {
		return
	}
	_ = pgExecAdmin(context.Background(), base, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
}

// snapshotDB hashes every row of every non-shadow table in sorted order.
// portableHash replaces git_accounts.secret so separate OS processes (which
// each generate a fresh RSA key in githubtest) still match byte-for-byte.
func snapshotDB(ctx context.Context, db *store.DB) (fullHash, portableHash string, tables map[string][]string, err error) {
	var names []string
	if db.Dialect == store.Postgres {
		err = db.Q().Select(ctx, &names,
			`SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY table_name`,
		)
	} else {
		err = db.Q().Select(ctx, &names,
			`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'search_fts' AND name NOT LIKE 'search_fts_%' ORDER BY name`,
		)
	}
	if err != nil {
		return "", "", nil, err
	}
	full := sha256.New()
	portable := sha256.New()
	tables = make(map[string][]string, len(names))
	for _, table := range names {
		fullRows, portableRows, err := readTableRows(ctx, db, table)
		if err != nil {
			return "", "", nil, err
		}
		tables[table] = fullRows
		fmt.Fprintf(full, "T:%s\n", table)
		for _, r := range fullRows {
			full.Write([]byte(r))
			full.Write([]byte{'\n'})
		}
		fmt.Fprintf(portable, "T:%s\n", table)
		for _, r := range portableRows {
			portable.Write([]byte(r))
			portable.Write([]byte{'\n'})
		}
	}
	return hex.EncodeToString(full.Sum(nil)), hex.EncodeToString(portable.Sum(nil)), tables, nil
}

func readTableRows(ctx context.Context, db *store.DB, table string) (fullRows, portableRows []string, err error) {
	var colNames []string
	if db.Dialect == store.Postgres {
		if err := db.Q().Select(ctx, &colNames,
			`SELECT column_name FROM information_schema.columns WHERE table_schema = 'public' AND table_name = ? ORDER BY ordinal_position`,
			table,
		); err != nil {
			return nil, nil, err
		}
	} else {
		var cols []struct {
			CID       int     `db:"cid"`
			Name      string  `db:"name"`
			Type      string  `db:"type"`
			NotNull   int     `db:"notnull"`
			DfltValue *string `db:"dflt_value"`
			PK        int     `db:"pk"`
		}
		if err := db.Q().Select(ctx, &cols, `PRAGMA table_info("`+table+`")`); err != nil {
			return nil, nil, err
		}
		colNames = make([]string, len(cols))
		for i, c := range cols {
			colNames[i] = c.Name
		}
	}
	secretCol := -1
	for i, name := range colNames {
		if table == "git_accounts" && name == "secret" {
			secretCol = i
		}
	}
	query := `SELECT ` + strings.Join(quoteIdentSlice(colNames), ", ") + ` FROM "` + table + `"`
	err = db.Q().ScanRows(ctx, query, func(scan func(dest ...any) error) (bool, error) {
		vals := make([]any, len(colNames))
		ptrs := make([]any, len(colNames))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := scan(ptrs...); err != nil {
			return false, err
		}
		var fb, pb strings.Builder
		for i, v := range vals {
			if i > 0 {
				fb.WriteByte('|')
				pb.WriteByte('|')
			}
			enc := encodeValue(v)
			fb.WriteString(enc)
			if i == secretCol && v != nil {
				pb.WriteString(`s:"<sealed-app-key>"`)
			} else {
				pb.WriteString(enc)
			}
		}
		fullRows = append(fullRows, fb.String())
		portableRows = append(portableRows, pb.String())
		return true, nil
	})
	if err != nil {
		return nil, nil, err
	}
	slices.Sort(fullRows)
	slices.Sort(portableRows)
	return fullRows, portableRows, nil
}

func quoteIdentSlice(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = `"` + n + `"`
	}
	return out
}

func encodeValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case int64:
		return "i:" + strconv.FormatInt(x, 10)
	case float64:
		return "f:" + strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		if x {
			return "b:1"
		}
		return "b:0"
	case string:
		return fmt.Sprintf("s:%q", x)
	case []byte:
		return "x:" + hex.EncodeToString(x)
	case time.Time:
		return "t:" + x.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprintf("u:%T:%v", x, x)
	}
}

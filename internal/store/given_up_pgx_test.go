package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
)

type cancelOnQueryTracer struct {
	target string
	cancel atomic.Pointer[context.CancelFunc]
}

func (tr *cancelOnQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if data.SQL == tr.target {
		if fn := tr.cancel.Swap(nil); fn != nil {
			(*fn)()
		}
	}
	return ctx
}

func (tr *cancelOnQueryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestPgxCanceledBeforeQueryInTx reproduces the window where database/sql's Tx.grabConn sees a
// live context, then the caller cancels before pgx sends the query. pgx v5.13 returns
// contextAlreadyDoneError (SafeToRetry == true), which stdlib maps to driver.ErrBadConn; inside
// a transaction database/sql does not retry it, so givenUp must restore the ended context.
func TestPgxCanceledBeforeQueryInTx(t *testing.T) {
	url := os.Getenv("KURA_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("KURA_TEST_POSTGRES_URL is not set")
	}
	t.Parallel()
	const query = "SELECT 1"
	c, err := postgresConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	tracer := &cancelOnQueryTracer{target: query}
	c.Tracer = tracer
	x := sqlx.NewDb(sql.OpenDB(connector{stdlib.GetConnector(*c, stdlib.OptionAfterConnect(func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET jit = off")
		return err
	}), stdlib.OptionShouldPing(maybeClosed))}), "pgx")
	db := &DB{x: x, pgConfig: c, Dialect: Postgres, words: newWordIndex()}
	t.Cleanup(func() { db.Close() })
	if err := db.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}

	arm := func(t *testing.T) context.Context {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		tracer.cancel.Store(&cancel)
		return ctx
	}

	// Confirm pgx itself returns driver.ErrBadConn for this race inside a transaction.
	for _, op := range []struct {
		name string
		run  func(context.Context, *sqlx.Tx) error
	}{
		{"exec", func(ctx context.Context, tx *sqlx.Tx) error { _, err := tx.ExecContext(ctx, query); return err }},
		{"query", func(ctx context.Context, tx *sqlx.Tx) error {
			var n int
			return tx.GetContext(ctx, &n, query)
		}},
	} {
		t.Run("raw_"+op.name, func(t *testing.T) {
			ctx := arm(t)
			tx, err := db.x.BeginTxx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			err = op.run(ctx, tx)
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("tracer did not cancel context (ctx.Err()=%v, err=%v)", ctx.Err(), err)
			}
			if !errors.Is(err, driver.ErrBadConn) {
				t.Fatalf("raw tx %s returned %v, want driver.ErrBadConn", op.name, err)
			}
		})
	}

	for _, txCase := range []struct {
		name string
		tx   func(context.Context, func(*Q) error) error
	}{
		{"Tx", db.Tx},
		{"ReadTx", db.ReadTx},
	} {
		for _, op := range []struct {
			name string
			run  func(context.Context, *Q) error
		}{
			{"exec", func(ctx context.Context, q *Q) error { return q.Exec(ctx, query) }},
			{"query", func(ctx context.Context, q *Q) error {
				var n int
				return q.Get(ctx, &n, query)
			}},
		} {
			t.Run(txCase.name+"_"+op.name, func(t *testing.T) {
				ctx := arm(t)
				err := txCase.tx(ctx, func(q *Q) error { return op.run(ctx, q) })
				if !errors.Is(ctx.Err(), context.Canceled) {
					t.Fatalf("tracer did not cancel context (ctx.Err()=%v, err=%v)", ctx.Err(), err)
				}
				if !errors.Is(err, context.Canceled) {
					t.Errorf("%s %s after cancel before pgx query: got %v, want context.Canceled", txCase.name, op.name, err)
				}
			})
		}
	}
}

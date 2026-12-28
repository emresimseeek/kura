package store_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

// A request that its sender gave up is no fault of the server, so it must not look like one.
func TestTransactionOfACallerWhoGaveUp(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		over := func(q *store.Q) error {
			for {
				if err := q.Exec(context.Background(), `SELECT 1`); errors.Is(err, sql.ErrTxDone) {
					return err
				}
			}
		}
		for name, tx := range map[string]func(context.Context, func(*store.Q) error) error{"Tx": db.Tx, "ReadTx": db.ReadTx} {
			ctx, cancel := context.WithCancel(t.Context())
			err := tx(ctx, func(q *store.Q) error {
				cancel()
				return over(q)
			})
			if !errors.Is(err, context.Canceled) {
				t.Errorf("%s after the caller gave up: %v, want context.Canceled", name, err)
			}
			if err := tx(t.Context(), func(*store.Q) error { return sql.ErrTxDone }); !errors.Is(err, sql.ErrTxDone) {
				t.Errorf("%s hides a transaction that was over for another reason: %v", name, err)
			}
			ctx, cancel = context.WithCancel(t.Context())
			err = tx(ctx, func(*store.Q) error {
				cancel()
				return driver.ErrBadConn
			})
			if !errors.Is(err, context.Canceled) {
				t.Errorf("%s bad connection after the caller gave up: %v, want context.Canceled", name, err)
			}
			if err := tx(t.Context(), func(*store.Q) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
				t.Errorf("%s hides a bad connection with a live context: %v", name, err)
			}
		}
	})
}

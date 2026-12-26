package store_test

import (
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
	"github.com/emresimseeek/kura/internal/store/storetest"
)

func TestJobsLock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := storetest.Empty(t, store.Postgres)
	take := func() *store.JobsLock {
		t.Helper()
		lock, err := db.TryJobsLock(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return lock
	}

	first := take()
	if first == nil {
		t.Fatal("nobody has the lock, and it was not given")
	}
	t.Cleanup(first.Release)
	if take() != nil {
		t.Fatal("two hold the lock at once")
	}

	var ended bool
	if err := db.Q().Get(ctx, &ended, `SELECT pg_terminate_backend(pid) FROM pg_locks
		WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND objid = 727373 AND granted`); err != nil || !ended {
		t.Fatalf("end the connection of the holder: %v, %v", ended, err)
	}
	select {
	case <-first.Lost():
	case <-time.After(30 * time.Second):
		t.Fatal("the holder does not notice that its connection broke")
	}
	first.Release()

	second := take()
	if second == nil {
		t.Fatal("the lock is not free after its connection broke")
	}
	second.Release()
	third := take()
	if third == nil {
		t.Fatal("the lock is not free after its release")
	}
	third.Release()
}

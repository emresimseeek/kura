package store

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

// jobsLockKey is the PostgreSQL session advisory lock key for background work,
// searchWordLockKey is the transaction advisory lock key that serializes
// search_words inserts so seq commits in order, and authProviderLockKey
// serializes changes to database-stored sign-in provider settings. All are
// distinct from the migration transaction lock key (727372 in migrate.go).
const (
	jobsLockKey         int64 = 727373
	searchWordLockKey   int64 = 727374
	authProviderLockKey int64 = 727375
)

const (
	jobsLockTimeout       = 5 * time.Second
	jobsLockNotifyTimeout = time.Second
	jobsLockKeepIdle      = 5 * time.Second
	jobsLockKeepInterval  = 2 * time.Second
	jobsLockKeepCount     = 3
)

// JobsLock represents a PostgreSQL session advisory lock held on a dedicated
// connection outside the pool. Lost is closed if that connection breaks before
// Release is called.
type JobsLock struct {
	lost      chan struct{}
	done      chan struct{}
	stop      context.CancelFunc
	notify    func(context.Context) error
	releasing atomic.Bool
	once      sync.Once
}

// Lost returns a channel that is closed when the lock connection breaks.
func (l *JobsLock) Lost() <-chan struct{} { return l.lost }

// Release unlocks and closes the dedicated lock connection. Call it only after
// all background work guarded by the lock has stopped.
func (l *JobsLock) Release() {
	l.once.Do(func() {
		skipNotify := false
		select {
		case <-l.lost:
			skipNotify = true
		case <-l.done:
			l.stop()
			return
		default:
		}
		if !skipNotify {
			// Wake WaitForNotification through pg_notify so the watcher runs an
			// explicit pg_advisory_unlock on the same connection before closing it.
			l.releasing.Store(true)
			notifyCtx, cancelNotify := context.WithTimeout(context.Background(), jobsLockNotifyTimeout)
			err := l.notify(notifyCtx)
			cancelNotify()
			if err != nil {
				l.stop()
			}
		}
		timer := time.NewTimer(jobsLockTimeout)
		defer timer.Stop()
		select {
		case <-l.done:
		case <-timer.C:
			l.stop()
			fallback := time.NewTimer(time.Second)
			select {
			case <-l.done:
			case <-fallback.C:
			}
			fallback.Stop()
		}
		l.stop()
	})
}

// TryJobsLock opens a dedicated PostgreSQL connection outside the pool and
// tries once to take the session advisory lock for background work. It returns
// (nil, nil) when another server holds the lock or when using SQLite.
func (db *DB) TryJobsLock(ctx context.Context) (*JobsLock, error) {
	if db.Dialect != Postgres || db.pgConfig == nil {
		return nil, nil
	}
	cfg := db.pgConfig.Copy()
	// ParseConfig has set a dialer already, with the slower defaults of Go.
	cfg.DialFunc = (&net.Dialer{
		Timeout: jobsLockTimeout,
		KeepAliveConfig: net.KeepAliveConfig{
			Enable:   true,
			Idle:     jobsLockKeepIdle,
			Interval: jobsLockKeepInterval,
			Count:    jobsLockKeepCount,
		},
	}).DialContext

	connCtx, cancelConn := context.WithTimeout(ctx, jobsLockTimeout)
	conn, err := pgx.ConnectConfig(connCtx, cfg)
	cancelConn()
	if err != nil {
		return nil, err
	}
	closeConn := func() {
		cctx, ccancel := context.WithTimeout(context.Background(), jobsLockTimeout)
		defer ccancel()
		_ = conn.Close(cctx)
	}

	var (
		locked bool
		pid    int32
	)
	lockCtx, cancelLock := context.WithTimeout(ctx, jobsLockTimeout)
	err = conn.QueryRow(lockCtx, `SELECT pg_try_advisory_lock($1), pg_backend_pid()`, jobsLockKey).Scan(&locked, &pid)
	cancelLock()
	if err != nil {
		closeConn()
		return nil, err
	}
	if !locked {
		closeConn()
		return nil, nil
	}

	channel := fmt.Sprintf("kura_jobs_%d", pid)
	listenCtx, cancelListen := context.WithTimeout(ctx, jobsLockTimeout)
	_, err = conn.Exec(listenCtx, "LISTEN "+channel)
	cancelListen()
	if err != nil {
		closeConn()
		return nil, err
	}

	watchCtx, cancelWatch := context.WithCancel(context.Background())
	l := &JobsLock{
		lost: make(chan struct{}),
		done: make(chan struct{}),
		stop: cancelWatch,
		notify: func(nctx context.Context) error {
			return db.Q().Exec(nctx, `SELECT pg_notify(?, '')`, channel)
		},
	}
	go func() {
		defer close(l.done)
		for {
			if _, err := conn.WaitForNotification(watchCtx); err != nil {
				if watchCtx.Err() == nil && !l.releasing.Load() {
					close(l.lost)
				}
				closeConn()
				if conn.IsClosed() {
					timer := time.NewTimer(jobsLockTimeout)
					select {
					case <-conn.PgConn().CleanupDone():
					case <-timer.C:
					}
					timer.Stop()
				}
				return
			}
			if l.releasing.Load() {
				unlockCtx, cancel := context.WithTimeout(context.Background(), jobsLockTimeout)
				_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, jobsLockKey)
				cancel()
				closeConn()
				return
			}
		}
	}()
	return l, nil
}

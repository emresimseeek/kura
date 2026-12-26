package jobs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	neturl "net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

type fakeLock struct {
	lost      chan struct{}
	closeLost sync.Once
	onRelease func()
	released  atomic.Bool
}

func newFakeLock(onRelease func()) *fakeLock {
	return &fakeLock{lost: make(chan struct{}), onRelease: onRelease}
}

func (l *fakeLock) Lost() <-chan struct{} { return l.lost }

func (l *fakeLock) breakConn() { l.closeLost.Do(func() { close(l.lost) }) }

func (l *fakeLock) Release() {
	if l.released.CompareAndSwap(false, true) && l.onRelease != nil {
		l.onRelease()
	}
}

func testService(t *testing.T) *service.Service {
	t.Helper()
	var buf bytes.Buffer
	return &service.Service{Log: slog.New(slog.NewTextHandler(&buf, nil))}
}

func TestRunWithLockStopsWorkBeforeReleaseAndHandsOver(t *testing.T) {
	s := testService(t)
	var (
		mu       sync.Mutex
		holder   *fakeLock
		active   atomic.Int32
		maxAct   atomic.Int32
		order    []string
		started1 = make(chan struct{})
		started2 = make(chan struct{})
		allowEnd = make(chan struct{})
	)
	tryLock := func(owner string) func(context.Context) (jobsLock, error) {
		return func(context.Context) (jobsLock, error) {
			mu.Lock()
			defer mu.Unlock()
			if holder != nil {
				return nil, nil
			}
			var l *fakeLock
			l = newFakeLock(func() {
				mu.Lock()
				order = append(order, owner+":release")
				if holder == l {
					holder = nil
				}
				mu.Unlock()
			})
			holder = l
			order = append(order, owner+":acquire")
			return l, nil
		}
	}

	ctx1, cancel1 := context.WithCancel(t.Context())
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		runWithLock(ctx1, s, tryLock("p1"), 5*time.Millisecond, func(wctx context.Context) {
			n := active.Add(1)
			for cur := maxAct.Load(); n > cur && !maxAct.CompareAndSwap(cur, n); cur = maxAct.Load() {
			}
			close(started1)
			<-wctx.Done()
			<-allowEnd
			mu.Lock()
			order = append(order, "p1:work_end")
			mu.Unlock()
			active.Add(-1)
		})
	}()
	<-started1

	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		runWithLock(ctx2, s, tryLock("p2"), 5*time.Millisecond, func(wctx context.Context) {
			n := active.Add(1)
			for cur := maxAct.Load(); n > cur && !maxAct.CompareAndSwap(cur, n); cur = maxAct.Load() {
			}
			close(started2)
			<-wctx.Done()
			active.Add(-1)
		})
	}()

	// Stopping p1 waits for its work to finish before releasing the lock.
	cancel1()
	mu.Lock()
	heldByP1 := holder != nil
	mu.Unlock()
	if active.Load() != 1 || !heldByP1 {
		t.Fatal("p1 released lock before its work finished")
	}
	close(allowEnd)
	<-done1

	select {
	case <-started2:
	case <-time.After(2 * time.Second):
		t.Fatal("p2 did not take over after p1 released the lock")
	}
	cancel2()
	<-done2

	mu.Lock()
	gotOrder := append([]string(nil), order...)
	mu.Unlock()
	wantOrder := []string{"p1:acquire", "p1:work_end", "p1:release", "p2:acquire", "p2:release"}
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("order = %v, want %v", gotOrder, wantOrder)
	}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("order = %v, want %v", gotOrder, wantOrder)
		}
	}
	if maxAct.Load() != 1 {
		t.Fatalf("max concurrent workers = %d, want 1", maxAct.Load())
	}
}

func TestRunWithLockStopsBeforeRetryOnLoss(t *testing.T) {
	s := testService(t)
	var (
		mu       sync.Mutex
		events   []string
		attempt  atomic.Int32
		first    = make(chan *fakeLock, 1)
		allowEnd = make(chan struct{})
		second   = make(chan struct{})
	)
	tryLock := func(context.Context) (jobsLock, error) {
		n := attempt.Add(1)
		mu.Lock()
		if n == 1 {
			events = append(events, "acquire1")
			mu.Unlock()
			l := newFakeLock(func() {
				mu.Lock()
				events = append(events, "release1")
				mu.Unlock()
			})
			first <- l
			return l, nil
		}
		if n == 2 {
			events = append(events, "transient_err")
			mu.Unlock()
			return nil, errors.New("temporary failure")
		}
		events = append(events, "acquire2")
		mu.Unlock()
		return newFakeLock(nil), nil
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runWithLock(ctx, s, tryLock, 5*time.Millisecond, func(wctx context.Context) {
			if attempt.Load() == 1 {
				<-wctx.Done()
				<-allowEnd
				mu.Lock()
				events = append(events, "work1_end")
				mu.Unlock()
				return
			}
			close(second)
			<-wctx.Done()
		})
	}()

	l := <-first
	l.breakConn()
	if attempt.Load() != 1 {
		t.Fatalf("tryLock called %d times before lost work finished, want 1", attempt.Load())
	}
	close(allowEnd)
	select {
	case <-second:
	case <-time.After(2 * time.Second):
		t.Fatal("did not retry and acquire lock after loss")
	}
	cancel()
	<-done

	want := []string{"acquire1", "work1_end", "release1", "transient_err", "acquire2"}
	mu.Lock()
	got := append([]string(nil), events...)
	mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events = %v, want %v", got, want)
		}
	}
}

func TestRunWithLockReleasesIfCanceledDuringAcquire(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithCancel(t.Context())
	l := newFakeLock(nil)
	workRan := false
	runWithLock(ctx, s, func(context.Context) (jobsLock, error) {
		cancel()
		return l, nil
	}, 5*time.Millisecond, func(context.Context) {
		workRan = true
	})
	if workRan {
		t.Fatal("work ran after ctx was canceled during acquire")
	}
	if !l.released.Load() {
		t.Fatal("lock acquired during canceled ctx was not released")
	}
}

func TestJobsLockPostgres(t *testing.T) {
	baseURL := os.Getenv("KURA_TEST_POSTGRES_URL")
	if baseURL == "" {
		t.Skip("set KURA_TEST_POSTGRES_URL to test the PostgreSQL jobs advisory lock")
	}
	ctx := t.Context()
	admin, err := store.Open(ctx, baseURL, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	dbName := "kura_lock_" + strings.ReplaceAll(store.NewID(), "-", "")
	if err := admin.Q().Exec(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Q().Exec(context.Background(), "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)") })
	u, err := neturl.Parse(baseURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + dbName
	url := u.String()

	db1, err := store.Open(ctx, url, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db1.Close() })
	db2, err := store.Open(ctx, url, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db2.Close() })

	lock1, err := db1.TryJobsLock(ctx)
	if err != nil || lock1 == nil {
		t.Fatalf("db1.TryJobsLock = (%v, %v), want lock", lock1, err)
	}
	t.Cleanup(lock1.Release)

	// The lock connection is outside the 10-connection pool.
	if open := db1.Stats().OpenConnections; open != 1 {
		t.Logf("db1 pool open connections while holding lock = %d", open)
	}
	lock2, err := db2.TryJobsLock(ctx)
	if err != nil || lock2 != nil {
		t.Fatalf("db2.TryJobsLock while held = (%v, %v), want (nil, nil)", lock2, err)
	}

	// Kill the lock holder's PostgreSQL backend in this database and confirm Lost fires promptly.
	var pid int32
	if err := db2.Q().Get(ctx, &pid, `SELECT pid FROM pg_locks
		WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND objid = 727373 AND granted LIMIT 1`); err != nil {
		t.Fatalf("find jobs lock backend pid: %v", err)
	}
	var terminated bool
	if err := db2.Q().Get(ctx, &terminated, `SELECT pg_terminate_backend(?)`, pid); err != nil || !terminated {
		t.Fatalf("pg_terminate_backend(%d) = (%v, %v)", pid, terminated, err)
	}
	select {
	case <-lock1.Lost():
	case <-time.After(5 * time.Second):
		t.Fatal("lock1.Lost did not close after backend termination")
	}
	lock1.Release()

	// Another server can now take the lock, and after Release it is free at once.
	lock2, err = db2.TryJobsLock(ctx)
	if err != nil || lock2 == nil {
		t.Fatalf("db2.TryJobsLock after termination = (%v, %v), want lock", lock2, err)
	}
	lock2.Release()

	lock3, err := db1.TryJobsLock(ctx)
	if err != nil || lock3 == nil {
		t.Fatalf("db1.TryJobsLock immediately after Release = (%v, %v), want lock", lock3, err)
	}
	lock3.Release()
}

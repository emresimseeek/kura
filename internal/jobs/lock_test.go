package jobs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/service"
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

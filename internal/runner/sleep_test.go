package runner

import (
	"sync"
	"testing"
	"time"
)

func TestJobSleepDoesNotCountAsWorkTime(t *testing.T) {
	var mu sync.Mutex
	cur := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}
	advance := func(d time.Duration) {
		mu.Lock()
		cur = cur.Add(d)
		mu.Unlock()
	}

	r, err := New(Options{
		Dir:                t.TempDir(),
		Config:             Config{ServerURL: "https://kura.example", Token: "kura_runner_test"},
		Now:                now,
		SleepCheckInterval: 5 * time.Second,
		SleepGapThreshold:  30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	rj, err := newRunningJob(r, Job{
		ID:      "job-sleep-1",
		Attempt: 1,
		Minutes: 60,
		Issue:   JobIssue{ID: "iss-1", Key: "KUR-1", Title: "Sleep test"},
		Project: JobProject{ID: "p-1", Key: "KUR"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rj.requestStop(stopShutdown, "done")

	startDeadline := rj.currentDeadline()
	// Normal 5s ticks do not extend the deadline.
	for range 3 {
		advance(5 * time.Second)
		if slept := rj.tickSleepCheck(); slept != 0 {
			t.Fatalf("expected 0 sleep on normal tick, got %v", slept)
		}
	}
	if rj.sleptDuration() != 0 || !rj.currentDeadline().Equal(startDeadline) {
		t.Fatalf("normal ticks changed deadline: slept=%v deadline=%v want=%v", rj.sleptDuration(), rj.currentDeadline(), startDeadline)
	}

	// Simulate a 4-hour laptop sleep; deadline moves forward and timer callback does not stop the job.
	advance(4 * time.Hour)
	rj.onDeadlineTimer()
	if reason, _ := rj.stopInfo(); reason != stopNone {
		t.Fatalf("job should survive sleep without timing out, stop reason=%v", reason)
	}
	wantSlept := 4*time.Hour - 5*time.Second
	if rj.sleptDuration() != wantSlept {
		t.Fatalf("sleptDuration=%v want=%v", rj.sleptDuration(), wantSlept)
	}
	wantDeadline := startDeadline.Add(wantSlept)
	if !rj.currentDeadline().Equal(wantDeadline) {
		t.Fatalf("deadline=%v want=%v", rj.currentDeadline(), wantDeadline)
	}

	// A clock step backward never shrinks the deadline.
	advance(-10 * time.Minute)
	if slept := rj.tickSleepCheck(); slept != 0 {
		t.Fatalf("backward clock step should not report sleep, got %v", slept)
	}
	if !rj.currentDeadline().Equal(wantDeadline) {
		t.Fatalf("backward clock step shrank deadline: %v want %v", rj.currentDeadline(), wantDeadline)
	}

	// Once real work time passes the extended deadline, timeout triggers.
	for range 225 { // 225 * 20s = 75m, each step below SleepGapThreshold
		advance(20 * time.Second)
		rj.tickSleepCheck()
	}
	rj.onDeadlineTimer()
	if reason, _ := rj.stopInfo(); reason != stopTimeout {
		t.Fatalf("expected timeout after real work time elapsed, got reason=%v", reason)
	}
}

package runner

import (
	"log/slog"
	"testing"
	"time"
)

func TestBuildManagerQueueOrdering(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	r := &Runner{
		log:      slog.New(slog.DiscardHandler),
		stateDir: t.TempDir(),
		opts:     Options{Now: func() time.Time { return now }},
	}
	bm := &buildManager{
		r:          r,
		log:        r.log,
		places:     1,
		projectOrd: map[string][]string{"KURA": {"i-2", "i-1"}},
		running:    map[string]*buildQueueItem{},
		jobs:       map[string]*buildJobReg{},
		copyState:  map[string]buildCopyState{},
		reportWake: make(chan struct{}, 1),
	}
	regA := &buildJobReg{job: Job{ID: "j1", Issue: JobIssue{ID: "i-1", Key: "KURA-1"}, Project: JobProject{Key: "KURA"}}}
	regB := &buildJobReg{job: Job{ID: "j2", Issue: JobIssue{ID: "i-2", Key: "KURA-2"}, Project: JobProject{Key: "KURA"}}}
	regC := &buildJobReg{job: Job{ID: "j3", Issue: JobIssue{ID: "i-3", Key: "OTHER-1"}, Project: JobProject{Key: "OTHER"}}}

	bm.waiting = []*buildQueueItem{
		{id: "b1", reg: regA, queuedAt: 100},
		{id: "b2", reg: regB, queuedAt: 200},
		{id: "b3", reg: regC, queuedAt: 50},
	}
	bm.sortWaitingLocked()
	// Within KURA, i-2 precedes i-1; across projects, age keeps OTHER (50) first.
	if bm.waiting[0].id != "b3" || bm.waiting[1].id != "b2" || bm.waiting[2].id != "b1" {
		t.Fatalf("unexpected order: %s, %s, %s", bm.waiting[0].id, bm.waiting[1].id, bm.waiting[2].id)
	}
	// Clear order -> pure age order.
	bm.projectOrd = map[string][]string{}
	bm.sortWaitingLocked()
	if bm.waiting[0].id != "b3" || bm.waiting[1].id != "b1" || bm.waiting[2].id != "b2" {
		t.Fatalf("unexpected age order: %s, %s, %s", bm.waiting[0].id, bm.waiting[1].id, bm.waiting[2].id)
	}
}

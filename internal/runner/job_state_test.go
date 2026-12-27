package runner

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

func TestSaveStateDoesNotRaceWithFlushOnce(t *testing.T) {
	pad := strings.Repeat("x", 512)
	extra := make([]string, 512)
	for i := range extra {
		extra[i] = fmt.Sprintf("keep-%04d-%s", i, pad)
	}

	var (
		wg    sync.WaitGroup
		errCh = make(chan error, 64)
		j     *runningJob
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/inputs") {
			// New inputs arrive while AckInputs is in flight, so flushOnce's
			// slices.DeleteFunc shifts every kept element in place.
			j.stateMu.Lock()
			j.state.PendingInputsAck = append(j.state.PendingInputsAck, extra...)
			j.stateMu.Unlock()

			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := j.saveState(); err != nil {
					errCh <- err
				}
			}()
			// Wait until saveState has copied j.state and released j.stateMu
			// before answering AckInputs.
			for {
				j.stateMu.Lock()
				u := j.state.UpdatedAt
				j.stateMu.Unlock()
				if u != 0 {
					break
				}
				runtime.Gosched()
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)

	prog := &fakeProgram{name: program.Codex}
	r, err := New(Options{
		Dir:      t.TempDir(),
		Config:   Config{ServerURL: srv.URL, Token: "test-token", Name: "r"},
		Now:      func() time.Time { return time.UnixMilli(12345) },
		Programs: map[string]program.Program{program.Codex: prog},
	})
	if err != nil {
		t.Fatal(err)
	}
	j, err = newRunningJob(r, Job{
		ID:      "job-save-race",
		Attempt: 1,
		Key:     "k",
		Issue:   JobIssue{ID: "i1", Key: "KUR-1", Title: "Race test"},
		Project: JobProject{Key: "KUR"},
		Program: program.Codex,
	}, prog)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		j.deadlineTimer.Stop()
		j.cancel()
	})

	ctx := context.Background()
	for i := range 20 {
		// Assign a fresh slice so only flushOnce's slices.DeleteFunc mutates a backing array.
		j.stateMu.Lock()
		j.state.UpdatedAt = 0
		j.state.PendingInputsAck = []string{fmt.Sprintf("ack-%d", i)}
		j.stateMu.Unlock()
		if err := j.flushOnce(ctx); err != nil {
			wg.Wait()
			t.Fatal(err)
		}
	}
	wg.Wait()

	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestJobStateClone(t *testing.T) {
	until := int64(100)
	commitsCount := int64(2)
	filesChanged := int64(3)
	linesAdded := int64(4)
	linesRemoved := int64(5)
	unpushedCommits := int64(1)
	orig := jobState{
		JobID:            "job-clone",
		CreatedCommits:   []string{"c1"},
		SentInputs:       []string{"s1"},
		DeliveredInputs:  []string{"d1"},
		PendingInputsAck: []string{"p1", "p2"},
		PendingEnd: &EndRequest{
			Attempt:         1,
			Outcome:         OutcomeDone,
			Until:           &until,
			Usage:           []program.Usage{{Model: "m1", Input: 10}},
			BrainTurn:       &BrainTurnUsage{Ran: true, Input: 20},
			CommitsCount:    &commitsCount,
			FilesChanged:    &filesChanged,
			LinesAdded:      &linesAdded,
			LinesRemoved:    &linesRemoved,
			UnpushedCommits: &unpushedCommits,
			UnpushedFiles:   []string{"a.go"},
		},
	}

	cp := orig.clone()

	orig.CreatedCommits[0] = "changed"
	orig.SentInputs[0] = "changed"
	orig.DeliveredInputs[0] = "changed"
	orig.PendingInputsAck[0] = "changed"
	*orig.PendingEnd.Until = 999
	orig.PendingEnd.Usage[0].Input = 999
	orig.PendingEnd.BrainTurn.Input = 999
	*orig.PendingEnd.CommitsCount = 999
	*orig.PendingEnd.FilesChanged = 999
	*orig.PendingEnd.LinesAdded = 999
	*orig.PendingEnd.LinesRemoved = 999
	*orig.PendingEnd.UnpushedCommits = 999
	orig.PendingEnd.UnpushedFiles[0] = "changed"

	if cp.CreatedCommits[0] != "c1" || cp.SentInputs[0] != "s1" || cp.DeliveredInputs[0] != "d1" || cp.PendingInputsAck[0] != "p1" {
		t.Fatalf("top-level slices shared with original: %+v", cp)
	}
	pe := cp.PendingEnd
	if *pe.Until != 100 || pe.Usage[0].Input != 10 || pe.BrainTurn.Input != 20 ||
		*pe.CommitsCount != 2 || *pe.FilesChanged != 3 || *pe.LinesAdded != 4 ||
		*pe.LinesRemoved != 5 || *pe.UnpushedCommits != 1 || pe.UnpushedFiles[0] != "a.go" {
		t.Fatalf("PendingEnd fields shared with original: %+v", pe)
	}
	empty := jobState{PendingEnd: &EndRequest{Usage: []program.Usage{}}}.clone()
	if empty.PendingEnd.Usage == nil || empty.CreatedCommits != nil || empty.PendingEnd.Until != nil {
		t.Fatalf("nil vs empty distinction not preserved: %+v %+v", empty, empty.PendingEnd)
	}
}

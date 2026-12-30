package runner

import (
	"context"
	"encoding/json"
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

func TestNewRunningJobSessionOnTakeover(t *testing.T) {
	newRunner := func(t *testing.T, serverURL string) (*Runner, *fakeProgram) {
		t.Helper()
		prog := &fakeProgram{name: program.Codex}
		r, err := New(Options{
			Dir:      t.TempDir(),
			Config:   Config{ServerURL: serverURL, Token: "test-token", Name: "r"},
			Now:      func() time.Time { return time.UnixMilli(12345) },
			Programs: map[string]program.Program{program.Codex: prog},
		})
		if err != nil {
			t.Fatal(err)
		}
		return r, prog
	}

	newSessionServer := func(t *testing.T) (*httptest.Server, *sync.Mutex, *[]SessionRequest) {
		t.Helper()
		var mu sync.Mutex
		var got []SessionRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/session") {
				var req SessionRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
					mu.Lock()
					got = append(got, req)
					mu.Unlock()
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{}"))
		}))
		t.Cleanup(srv.Close)
		return srv, &mu, &got
	}

	takeover := func(t *testing.T, r *Runner, prog *fakeProgram, saved jobState, job Job) *runningJob {
		t.Helper()
		if err := saveJobState(r.stateDir, saved); err != nil {
			t.Fatal(err)
		}
		rj, err := newRunningJob(r, job, prog)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			rj.deadlineTimer.Stop()
			rj.cancel()
		})
		return rj
	}

	baseJob := func(id string, attempt int, session string) Job {
		return Job{
			ID:      id,
			Attempt: attempt,
			Key:     "k",
			Session: session,
			Issue:   JobIssue{ID: "i1", Key: "KUR-1", Title: "Session takeover"},
			Project: JobProject{Key: "KUR"},
			Program: program.Codex,
		}
	}

	t.Run("new_attempt_empty_session_clears_session_and_synced", func(t *testing.T) {
		srv, mu, sent := newSessionServer(t)
		r, prog := newRunner(t, srv.URL)
		rj := takeover(t, r, prog, jobState{
			JobID:         "job-new-empty-synced",
			Attempt:       1,
			IssueID:       "i1",
			IssueKey:      "KUR-1",
			Session:       "old-sess",
			SessionSynced: "old-sess",
			NextSeq:       1,
		}, baseJob("job-new-empty-synced", 2, ""))

		if rj.state.Attempt != 2 || rj.state.Session != "" || rj.state.SessionSynced != "" {
			t.Fatalf("got state attempt=%d session=%q synced=%q, want 2, empty, empty",
				rj.state.Attempt, rj.state.Session, rj.state.SessionSynced)
		}
		disk, ok, err := loadJobState(r.stateDir, "job-new-empty-synced")
		if err != nil || !ok {
			t.Fatalf("loadJobState: ok=%v err=%v", ok, err)
		}
		if disk.Attempt != 2 || disk.Session != "" || disk.SessionSynced != "" {
			t.Fatalf("got disk state attempt=%d session=%q synced=%q, want 2, empty, empty",
				disk.Attempt, disk.Session, disk.SessionSynced)
		}

		// Clearing SessionSynced ensures the new attempt reports even if it gets the same session ID.
		rj.setSession("old-sess")
		if err := rj.flushOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		got := append([]SessionRequest(nil), (*sent)...)
		mu.Unlock()
		if len(got) != 1 || got[0].Attempt != 2 || got[0].Session != "old-sess" {
			t.Fatalf("sent sessions = %+v, want [{Attempt:2 Session:old-sess}]", got)
		}
	})

	t.Run("new_attempt_empty_session_clears_unsynced_session", func(t *testing.T) {
		srv, _, _ := newSessionServer(t)
		r, prog := newRunner(t, srv.URL)
		rj := takeover(t, r, prog, jobState{
			JobID:    "job-new-empty-unsynced",
			Attempt:  1,
			IssueID:  "i1",
			IssueKey: "KUR-1",
			Session:  "old-unsynced",
			NextSeq:  1,
		}, baseJob("job-new-empty-unsynced", 2, ""))

		if rj.state.Attempt != 2 || rj.state.Session != "" || rj.state.SessionSynced != "" {
			t.Fatalf("got state attempt=%d session=%q synced=%q, want 2, empty, empty",
				rj.state.Attempt, rj.state.Session, rj.state.SessionSynced)
		}
		disk, ok, err := loadJobState(r.stateDir, "job-new-empty-unsynced")
		if err != nil || !ok {
			t.Fatalf("loadJobState: ok=%v err=%v", ok, err)
		}
		if disk.Attempt != 2 || disk.Session != "" || disk.SessionSynced != "" {
			t.Fatalf("got disk state attempt=%d session=%q synced=%q, want 2, empty, empty",
				disk.Attempt, disk.Session, disk.SessionSynced)
		}
	})

	t.Run("new_attempt_with_session", func(t *testing.T) {
		cases := []struct {
			name       string
			savedSess  string
			savedSync  string
			jobSess    string
			wantSess   string
			wantSynced string
		}{
			{
				name:       "keeps_synced_session",
				savedSess:  "sess-1",
				savedSync:  "sess-1",
				jobSess:    "sess-1",
				wantSess:   "sess-1",
				wantSynced: "sess-1",
			},
			{
				name:       "keeps_unsynced_session",
				savedSess:  "sess-unsynced",
				savedSync:  "",
				jobSess:    "sess-unsynced",
				wantSess:   "sess-unsynced",
				wantSynced: "",
			},
			{
				name:       "takes_server_session_when_local_empty",
				savedSess:  "",
				savedSync:  "",
				jobSess:    "sess-2",
				wantSess:   "sess-2",
				wantSynced: "",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv, _, _ := newSessionServer(t)
				r, prog := newRunner(t, srv.URL)
				jobID := "job-new-sess-" + tc.name
				rj := takeover(t, r, prog, jobState{
					JobID:         jobID,
					Attempt:       1,
					IssueID:       "i1",
					IssueKey:      "KUR-1",
					Session:       tc.savedSess,
					SessionSynced: tc.savedSync,
					NextSeq:       1,
				}, baseJob(jobID, 2, tc.jobSess))

				if rj.state.Attempt != 2 || rj.state.Session != tc.wantSess || rj.state.SessionSynced != tc.wantSynced {
					t.Fatalf("got state attempt=%d session=%q synced=%q, want 2, %q, %q",
						rj.state.Attempt, rj.state.Session, rj.state.SessionSynced, tc.wantSess, tc.wantSynced)
				}
			})
		}
	})

	t.Run("same_attempt_empty_session_keeps_session", func(t *testing.T) {
		t.Run("already_synced", func(t *testing.T) {
			srv, _, _ := newSessionServer(t)
			r, prog := newRunner(t, srv.URL)
			rj := takeover(t, r, prog, jobState{
				JobID:         "job-same-synced",
				Attempt:       1,
				IssueID:       "i1",
				IssueKey:      "KUR-1",
				Session:       "sess-1",
				SessionSynced: "sess-1",
				NextSeq:       1,
			}, baseJob("job-same-synced", 1, ""))

			if rj.state.Attempt != 1 || rj.state.Session != "sess-1" || rj.state.SessionSynced != "sess-1" {
				t.Fatalf("got state attempt=%d session=%q synced=%q, want 1, sess-1, sess-1",
					rj.state.Attempt, rj.state.Session, rj.state.SessionSynced)
			}
		})

		t.Run("not_yet_synced", func(t *testing.T) {
			srv, mu, sent := newSessionServer(t)
			r, prog := newRunner(t, srv.URL)
			rj := takeover(t, r, prog, jobState{
				JobID:    "job-same-unsynced",
				Attempt:  1,
				IssueID:  "i1",
				IssueKey: "KUR-1",
				Session:  "sess-1",
				NextSeq:  1,
			}, baseJob("job-same-unsynced", 1, ""))

			if rj.state.Attempt != 1 || rj.state.Session != "sess-1" || rj.state.SessionSynced != "" {
				t.Fatalf("got state attempt=%d session=%q synced=%q, want 1, sess-1, empty",
					rj.state.Attempt, rj.state.Session, rj.state.SessionSynced)
			}
			if err := rj.flushOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			got := append([]SessionRequest(nil), (*sent)...)
			mu.Unlock()
			if len(got) != 1 || got[0].Attempt != 1 || got[0].Session != "sess-1" {
				t.Fatalf("sent sessions = %+v, want [{Attempt:1 Session:sess-1}]", got)
			}
		})
	})
}

func TestNewRunningJobNextSeq(t *testing.T) {
	newRunner := func(t *testing.T) (*Runner, *fakeProgram) {
		t.Helper()
		prog := &fakeProgram{name: program.Codex}
		r, err := New(Options{
			Dir:      t.TempDir(),
			Config:   Config{ServerURL: "http://127.0.0.1:1", Token: "test-token", Name: "r"},
			Now:      func() time.Time { return time.UnixMilli(12345) },
			Programs: map[string]program.Program{program.Codex: prog},
		})
		if err != nil {
			t.Fatal(err)
		}
		return r, prog
	}

	makeJob := func(id string, attempt int, nextSeq int64) Job {
		return Job{
			ID:      id,
			Attempt: attempt,
			NextSeq: nextSeq,
			Key:     "k",
			Issue:   JobIssue{ID: "i1", Key: "KUR-1", Title: "NextSeq test"},
			Project: JobProject{Key: "KUR"},
			Program: program.Codex,
		}
	}

	start := func(t *testing.T, r *Runner, prog *fakeProgram, job Job) *runningJob {
		t.Helper()
		rj, err := newRunningJob(r, job, prog)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			rj.deadlineTimer.Stop()
			rj.cancel()
		})
		return rj
	}

	t.Run("no_local_state_uses_server_next_seq", func(t *testing.T) {
		r, prog := newRunner(t)
		rj := start(t, r, prog, makeJob("job-no-state", 2, 225))
		if rj.state.NextSeq != 225 {
			t.Fatalf("got NextSeq=%d, want 225", rj.state.NextSeq)
		}
		disk, ok, err := loadJobState(r.stateDir, "job-no-state")
		if err != nil || !ok || disk.NextSeq != 225 {
			t.Fatalf("saved state ok=%v err=%v NextSeq=%d, want 225", ok, err, disk.NextSeq)
		}
		rj.recordStep(StepText, "t", "hello", time.UnixMilli(12345), 0)
		if got := rj.spool.steps[0].Seq; got != 225 {
			t.Fatalf("first recorded step seq=%d, want 225", got)
		}
	})

	t.Run("local_state_behind_server_uses_server_and_keeps_spool_numbers", func(t *testing.T) {
		r, prog := newRunner(t)
		if err := saveJobState(r.stateDir, jobState{JobID: "job-behind", Attempt: 1, IssueKey: "KUR-1", NextSeq: 10}); err != nil {
			t.Fatal(err)
		}
		spPath, err := jobSpoolPath(r.stateDir, "job-behind")
		if err != nil {
			t.Fatal(err)
		}
		sp, _, err := newStepSpool(spPath, defaultSpoolBytes, defaultSpoolSteps)
		if err != nil {
			t.Fatal(err)
		}
		if err := sp.Append(Step{Seq: 9, Kind: StepText, Title: "old", Body: "unsent", At: 1}); err != nil {
			t.Fatal(err)
		}

		rj := start(t, r, prog, makeJob("job-behind", 2, 225))
		if rj.state.NextSeq != 225 {
			t.Fatalf("got NextSeq=%d, want 225", rj.state.NextSeq)
		}
		rj.recordStep(StepText, "new", "after takeover", time.UnixMilli(12345), 0)
		if len(rj.spool.steps) != 2 || rj.spool.steps[0].Seq != 9 || rj.spool.steps[1].Seq != 225 {
			t.Fatalf("spool steps = %+v, want seqs [9, 225]", rj.spool.steps)
		}
	})

	t.Run("local_state_ahead_of_server_keeps_local", func(t *testing.T) {
		r, prog := newRunner(t)
		if err := saveJobState(r.stateDir, jobState{JobID: "job-ahead", Attempt: 2, IssueKey: "KUR-1", NextSeq: 300}); err != nil {
			t.Fatal(err)
		}
		rj := start(t, r, prog, makeJob("job-ahead", 2, 225))
		if rj.state.NextSeq != 300 {
			t.Fatalf("got NextSeq=%d, want 300", rj.state.NextSeq)
		}
	})

	t.Run("spool_ahead_of_server_and_local_wins", func(t *testing.T) {
		r, prog := newRunner(t)
		if err := saveJobState(r.stateDir, jobState{JobID: "job-spool", Attempt: 2, IssueKey: "KUR-1", NextSeq: 10}); err != nil {
			t.Fatal(err)
		}
		spPath, err := jobSpoolPath(r.stateDir, "job-spool")
		if err != nil {
			t.Fatal(err)
		}
		sp, _, err := newStepSpool(spPath, defaultSpoolBytes, defaultSpoolSteps)
		if err != nil {
			t.Fatal(err)
		}
		if err := sp.Append(Step{Seq: 240, Kind: StepText, Title: "spool", Body: "later", At: 1}); err != nil {
			t.Fatal(err)
		}
		rj := start(t, r, prog, makeJob("job-spool", 2, 225))
		if rj.state.NextSeq != 241 {
			t.Fatalf("got NextSeq=%d, want 241", rj.state.NextSeq)
		}
	})

	t.Run("missing_server_next_seq_keeps_legacy_behavior", func(t *testing.T) {
		r, prog := newRunner(t)
		rjNoState := start(t, r, prog, makeJob("job-legacy-none", 1, 0))
		if rjNoState.state.NextSeq != 1 {
			t.Fatalf("got NextSeq=%d without local state, want 1", rjNoState.state.NextSeq)
		}
		if err := saveJobState(r.stateDir, jobState{JobID: "job-legacy-state", Attempt: 1, IssueKey: "KUR-1", NextSeq: 10}); err != nil {
			t.Fatal(err)
		}
		rjWithState := start(t, r, prog, makeJob("job-legacy-state", 2, 0))
		if rjWithState.state.NextSeq != 10 {
			t.Fatalf("got NextSeq=%d with local state 10, want 10", rjWithState.state.NextSeq)
		}
	})
}

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

type fakeImportSource struct {
	kind string
	run  func(ctx context.Context, turn *ImportTurn) ImportTurnResult
}

func (f *fakeImportSource) Kind() string { return f.kind }
func (f *fakeImportSource) RunTurn(ctx context.Context, turn *ImportTurn) ImportTurnResult {
	return f.run(ctx, turn)
}

func newImportClock(start time.Time) (now func() time.Time, advance func(time.Duration)) {
	var mu sync.Mutex
	cur := start
	return func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return cur
		}, func(d time.Duration) {
			mu.Lock()
			defer mu.Unlock()
			cur = cur.Add(d)
		}
}

func (e *env) importConn(a Actor, kind, token string) ImportConnection {
	e.t.Helper()
	return must(e.CreateImportConnection(e.t.Context(), a, e.ws.ID, ImportConnectionInput{
		Kind:    kind,
		Address: "https://source.example.com",
		Account: "importer@example.com",
		Token:   token,
	}))(e.t)
}

func (e *env) startImport(a Actor, connID, sourceKey, mode string, outside *bool) Import {
	e.t.Helper()
	return must(e.CreateImport(e.t.Context(), a, CreateImportInput{
		ConnectionID: connID,
		SourceKey:    sourceKey,
		SourceName:   "Sample " + sourceKey,
		TargetKey:    "IMP",
		Mode:         mode,
		Outside:      outside,
	}))(e.t)
}

func TestImportStatesAndResumeNoCopies(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		clock, advance := newImportClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
		e.clock = clock

		var step int
		src := &fakeImportSource{
			kind: "fake_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				step++
				switch step {
				case 1:
					err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
						st.SetProjectID(e.p.ID)
						created, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-1", LocalID: "loc-1", Data: map[string]any{"v": 1}})
						if err != nil || !created {
							return errors.New("expected A-1 created")
						}
						// Waiting record for a cross-project link resolved later.
						created, err = st.PutRecord(ctx, ImportRecordInput{Kind: "link", ExternalID: "EXT-9", State: ImportRecordWaiting})
						if err != nil || !created {
							return errors.New("expected EXT-9 waiting created")
						}
						if err := st.SetPlace(map[string]any{"cursor": "after-1"}); err != nil {
							return err
						}
						st.SetCounts(map[string]ImportCount{"items": {Done: 1, Total: 2}})
						return nil
					})
					if err != nil {
						return ImportTurnResult{Outcome: ImportOutcomeFail, Err: err}
					}
					return ImportTurnResult{Outcome: ImportOutcomeContinue}
				case 2:
					return ImportTurnResult{Outcome: ImportOutcomeWait, RetryAfter: 10 * time.Minute}
				case 3:
					err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
						// Re-inserting A-1 must not create a copy.
						created, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-1", LocalID: "loc-dup"})
						if err != nil || created {
							return errors.New("expected A-1 skipped as duplicate")
						}
						rec, found, err := st.LookupRecord(ctx, e.p.ID, "item", "A-1")
						if err != nil || !found || deref(rec.LocalID) != "loc-1" {
							return errors.New("expected original local_id preserved")
						}
						resolved, err := st.ResolveRecord(ctx, e.p.ID, "link", "EXT-9", "loc-link-9", map[string]any{"resolved": true})
						if err != nil || !resolved {
							return errors.New("expected EXT-9 resolved")
						}
						if _, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-2", LocalID: "loc-2"}); err != nil {
							return err
						}
						st.SetCounts(map[string]ImportCount{"items": {Done: 2, Total: 2}})
						return nil
					})
					if err != nil {
						return ImportTurnResult{Outcome: ImportOutcomeFail, Err: err}
					}
					return ImportTurnResult{Outcome: ImportOutcomeDone}
				default:
					// Second run sees existing records and adds only A-3.
					err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
						st.SetProjectID(e.p.ID)
						dup, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-1", LocalID: "loc-new"})
						if err != nil || dup {
							return errors.New("expected A-1 already known")
						}
						created, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-3", LocalID: "loc-3"})
						if err != nil || !created {
							return errors.New("expected A-3 created")
						}
						return nil
					})
					if err != nil {
						return ImportTurnResult{Outcome: ImportOutcomeFail, Err: err}
					}
					return ImportTurnResult{Outcome: ImportOutcomeDone}
				}
			},
		}
		e.RegisterImportSource(src)

		conn := e.importConn(e.owner, "fake_src", "secret-token-1")
		imp := e.startImport(e.owner, conn.ID, "SRC", ImportModeImport, nil)

		// Stop and resume before first turn.
		stopped := must(e.StopImport(ctx, e.owner, imp.ID))(t)
		if stopped.State != ImportStateStopped || stopped.StopReason != ImportStopUser {
			t.Fatalf("expected stopped/user, got %s/%s", stopped.State, stopped.StopReason)
		}
		// Stopping again is idempotent.
		stoppedAgain := must(e.StopImport(ctx, e.owner, imp.ID))(t)
		if stoppedAgain.State != ImportStateStopped {
			t.Fatalf("expected still stopped, got %s", stoppedAgain.State)
		}
		if ran := must(e.RunNextImport(ctx))(t); ran {
			t.Fatal("stopped import must not run")
		}
		resumed := must(e.ResumeImport(ctx, e.owner, imp.ID))(t)
		if resumed.State != ImportStateRunning {
			t.Fatalf("expected running, got %s", resumed.State)
		}
		e.refused(skip(e.ResumeImport(ctx, e.owner, imp.ID)), "import_active")

		// Turn 1: writes A-1 and waiting EXT-9, returns continue.
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected turn 1 to run")
		}
		cur := must(e.ImportRun(ctx, e.owner, imp.ID))(t)
		if cur.State != ImportStateRunning || string(cur.Place) != `{"cursor":"after-1"}` || cur.Counts["items"].Done != 1 {
			t.Fatalf("unexpected state after turn 1: %+v", cur)
		}

		// Turn 2: enters waiting for 10m.
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected turn 2 to run")
		}
		waiting := must(e.ImportRun(ctx, e.owner, imp.ID))(t)
		if waiting.State != ImportStateWaiting || waiting.WaitUntil == nil {
			t.Fatalf("expected waiting with wait_until, got %+v", waiting)
		}
		advance(9 * time.Minute)
		if must(e.RunNextImport(ctx))(t) {
			t.Fatal("waiting import ran before wait_until")
		}
		advance(time.Minute)

		// Stop while waiting, then resume and finish.
		stopped = must(e.StopImport(ctx, e.owner, imp.ID))(t)
		if stopped.State != ImportStateStopped || stopped.WaitUntil != nil {
			t.Fatalf("expected stopped without wait_until, got %+v", stopped)
		}
		must(e.ResumeImport(ctx, e.owner, imp.ID))(t)
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected turn 3 to run")
		}
		done := must(e.ImportRun(ctx, e.owner, imp.ID))(t)
		if done.State != ImportStateDone || done.FinishedAt == nil {
			t.Fatalf("expected done, got %+v", done)
		}
		e.refused(skip(e.StopImport(ctx, e.owner, imp.ID)), "import_finished")
		e.refused(skip(e.ResumeImport(ctx, e.owner, imp.ID)), "import_done")

		if n := e.count(`SELECT COUNT(*) FROM import_records WHERE project_id = ? AND source = 'fake_src'`, e.p.ID); n != 3 {
			t.Fatalf("expected 3 unique import records (A-1, A-2, EXT-9), got %d", n)
		}
		var resolvedState string
		var resolvedLocal *string
		e.ok(e.DB.Q().Get(ctx, &resolvedState, `SELECT state FROM import_records WHERE project_id = ? AND kind = 'link' AND external_id = 'EXT-9'`, e.p.ID))
		e.ok(e.DB.Q().Get(ctx, &resolvedLocal, `SELECT local_id FROM import_records WHERE project_id = ? AND kind = 'link' AND external_id = 'EXT-9'`, e.p.ID))
		if resolvedState != ImportRecordDone || deref(resolvedLocal) != "loc-link-9" {
			t.Fatalf("EXT-9 not resolved properly: state=%s local=%v", resolvedState, resolvedLocal)
		}

		// Token was deleted at once when the real import finished.
		cAfter := must(e.ImportConnection(ctx, e.owner, conn.ID))(t)
		if cAfter.HasToken {
			t.Fatal("expected token deleted immediately after real import finished")
		}

		// Run a second import after setting a new token: no duplicates, adds A-3.
		must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, "secret-token-2"))(t)
		second := e.startImport(e.owner, conn.ID, "SRC", ImportModeImport, nil)
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("expected second import turn to run")
		}
		if must(e.ImportRun(ctx, e.owner, second.ID))(t).State != ImportStateDone {
			t.Fatalf("expected second import done")
		}
		if n := e.count(`SELECT COUNT(*) FROM import_records WHERE project_id = ? AND source = 'fake_src'`, e.p.ID); n != 4 {
			t.Fatalf("expected 4 unique import records after second run, got %d", n)
		}

		// DeleteImport deletes the import and its notes, keeping import_records.
		e.sql(`INSERT INTO import_notes (id, import_id, reason, external_id, detail, data, created_at) VALUES (?, ?, 'r', 'A-1', 'd', '{}', ?)`,
			store.NewID(), second.ID, clock().UnixMilli())
		e.ok(e.DeleteImport(ctx, e.owner, second.ID))
		e.refused(skip(e.ImportRun(ctx, e.owner, second.ID)), "not_found")
		if n := e.count(`SELECT COUNT(*) FROM import_notes WHERE import_id = ?`, second.ID); n != 0 {
			t.Fatalf("expected notes deleted with import, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM import_records WHERE project_id = ? AND source = 'fake_src'`, e.p.ID); n != 4 {
			t.Fatalf("expected import_records preserved after deleting import, got %d", n)
		}
	})
}

func TestImportStopMidTurnLeavesNothingHalfDone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		entered := make(chan struct{})
		proceed := make(chan struct{})
		txErrCh := make(chan error, 1)
		var mode atomic.Int32
		var panicToken string

		e.RegisterImportSource(&fakeImportSource{
			kind: "stop_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				switch mode.Load() {
				case 0:
					// Failure inside turn.Tx rolls back record, note, place, and counts.
					err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
						st.SetProjectID(e.p.ID)
						if _, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "ROLL-1", LocalID: "l1"}); err != nil {
							return err
						}
						if _, err := st.AddNote(ctx, "err", "ROLL-1", "partial", nil); err != nil {
							return err
						}
						if err := st.SetPlace(map[string]any{"bad": true}); err != nil {
							return err
						}
						return errors.New("boom mid-tx")
					})
					return ImportTurnResult{Outcome: ImportOutcomeFail, StopReason: ImportStopFailed, Err: err}
				case 1:
					// Stopped concurrently while running: wait for cancel, and turn.Tx must reject via DB guard even with an uncanceled context.
					close(entered)
					<-proceed
					<-ctx.Done()
					err := turn.Tx(context.Background(), func(q *store.Q, st *ImportTurnState) error {
						st.SetProjectID(e.p.ID)
						_, err := st.PutRecord(context.Background(), ImportRecordInput{Kind: "item", ExternalID: "MID-1", LocalID: "l2"})
						return err
					})
					txErrCh <- err
					return ImportTurnResult{Outcome: ImportOutcomeDone}
				case 2:
					// Auth failure stops at once and is never retried.
					return ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: ImportStopAuthFailed}
				case 3:
					// Panic containing secret token is recovered safely.
					panicToken = turn.Token
					panic("unexpected failure with " + panicToken)
				case 4:
					// Deleted concurrently mid-turn: item 1 commits, item 2 fails ErrImportStopped.
					if err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
						st.SetProjectID(e.p.ID)
						_, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "KEEP-1", LocalID: "lk1"})
						return err
					}); err != nil {
						return ImportTurnResult{Outcome: ImportOutcomeFail, Err: err}
					}
					close(entered)
					<-proceed
					<-ctx.Done()
					err := turn.Tx(context.Background(), func(q *store.Q, st *ImportTurnState) error {
						_, err := st.PutRecord(context.Background(), ImportRecordInput{Kind: "item", ExternalID: "DROP-2", LocalID: "ld2"})
						return err
					})
					txErrCh <- err
					return ImportTurnResult{Outcome: ImportOutcomeDone}
				}
				return ImportTurnResult{Outcome: ImportOutcomeDone}
			},
		})

		conn := e.importConn(e.owner, "stop_src", "super-secret-stop-token")

		// Case A: error mid-tx rolls back everything.
		mode.Store(0)
		impA := e.startImport(e.owner, conn.ID, "A", ImportModeImport, nil)
		must(e.RunNextImport(ctx))(t)
		gotA := must(e.ImportRun(ctx, e.owner, impA.ID))(t)
		if gotA.State != ImportStateFailed || string(gotA.Place) != `{}` || len(gotA.NoteCounts) != 0 {
			t.Fatalf("expected rolled-back failed import, got %+v", gotA)
		}
		if e.count(`SELECT COUNT(*) FROM import_records WHERE project_id = ?`, e.p.ID) != 0 ||
			e.count(`SELECT COUNT(*) FROM import_notes WHERE import_id = ?`, impA.ID) != 0 {
			t.Fatal("partial record or note survived rollback")
		}

		// Case B: StopImport mid-turn prevents commit and preserves stopped state.
		mode.Store(1)
		impB := e.startImport(e.owner, conn.ID, "B", ImportModeImport, nil)
		done := make(chan bool, 1)
		go func() {
			ran, _ := e.RunNextImport(ctx)
			done <- ran
		}()
		<-entered
		must(e.StopImport(ctx, e.owner, impB.ID))(t)
		close(proceed)
		<-done
		if err := <-txErrCh; !errors.Is(err, ErrImportStopped) {
			t.Fatalf("expected ErrImportStopped after concurrent StopImport, got %v", err)
		}
		gotB := must(e.ImportRun(ctx, e.owner, impB.ID))(t)
		if gotB.State != ImportStateStopped || gotB.StopReason != ImportStopUser {
			t.Fatalf("turn overwrote stopped state: %+v", gotB)
		}
		if e.count(`SELECT COUNT(*) FROM import_records WHERE external_id = 'MID-1'`) != 0 {
			t.Fatal("record was written after StopImport")
		}

		// Case C: 401/403 stop is never retried automatically.
		mode.Store(2)
		impC := e.startImport(e.owner, conn.ID, "C", ImportModeImport, nil)
		must(e.RunNextImport(ctx))(t)
		gotC := must(e.ImportRun(ctx, e.owner, impC.ID))(t)
		if gotC.State != ImportStateStopped || gotC.StopReason != ImportStopAuthFailed {
			t.Fatalf("expected stopped/auth_failed, got %+v", gotC)
		}
		if must(e.RunNextImport(ctx))(t) {
			t.Fatal("auth_failed import was retried automatically")
		}

		// Case D: panic recovered cleanly without leaking token.
		var logBuf bytes.Buffer
		oldLog := e.Log
		e.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
		defer func() { e.Log = oldLog }()
		mode.Store(3)
		impD := e.startImport(e.owner, conn.ID, "D", ImportModeImport, nil)
		must(e.RunNextImport(ctx))(t)
		gotD := must(e.ImportRun(ctx, e.owner, impD.ID))(t)
		if gotD.State != ImportStateFailed || gotD.StopReason != ImportStopFailed {
			t.Fatalf("expected failed after panic, got %+v", gotD)
		}
		if strings.Contains(logBuf.String(), "super-secret-stop-token") {
			t.Fatalf("token leaked in panic log: %s", logBuf.String())
		}

		// Case E: DeleteImport mid-turn leaves committed item 1 intact and rolls back item 2.
		entered, proceed = make(chan struct{}), make(chan struct{})
		mode.Store(4)
		impE := e.startImport(e.owner, conn.ID, "E", ImportModeImport, nil)
		go func() {
			ran, _ := e.RunNextImport(ctx)
			done <- ran
		}()
		<-entered
		e.ok(e.DeleteImport(ctx, e.owner, impE.ID))
		close(proceed)
		<-done
		if err := <-txErrCh; !errors.Is(err, ErrImportStopped) {
			t.Fatalf("expected ErrImportStopped after concurrent DeleteImport, got %v", err)
		}
		if e.count(`SELECT COUNT(*) FROM import_records WHERE external_id = 'KEEP-1'`) != 1 ||
			e.count(`SELECT COUNT(*) FROM import_records WHERE external_id = 'DROP-2'`) != 0 {
			t.Fatal("unexpected records after mid-turn DeleteImport")
		}

		// Deleting the connection stops active imports immediately and drops the token.
		impF := e.startImport(e.owner, conn.ID, "F", ImportModeImport, nil)
		e.ok(e.DeleteImportConnection(ctx, e.owner, conn.ID))
		gotF := must(e.ImportRun(ctx, e.owner, impF.ID))(t)
		if gotF.State != ImportStateStopped || gotF.StopReason != ImportStopConnectionDeleted || gotF.ConnectionID != nil {
			t.Fatalf("expected stopped/connection_deleted with nil connection_id, got %+v", gotF)
		}
		e.refused(skip(e.ResumeImport(ctx, e.owner, impF.ID)), "import_no_connection")
	})
}

func TestImportTurnsOneAtATimeAndRestart(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		clock, advance := newImportClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
		e.clock = clock

		var (
			mu         sync.Mutex
			order      []string
			active     atomic.Int32
			maxActive  atomic.Int32
			sawTimeout time.Duration
		)
		turnStarted := make(chan struct{}, 1)
		e.RegisterImportSource(&fakeImportSource{
			kind: "turn_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				n := active.Add(1)
				for cur := maxActive.Load(); n > cur && !maxActive.CompareAndSwap(cur, n); cur = maxActive.Load() {
				}
				defer active.Add(-1)
				if dl, ok := ctx.Deadline(); ok {
					mu.Lock()
					sawTimeout = time.Until(dl)
					mu.Unlock()
				}
				mu.Lock()
				order = append(order, turn.Import.SourceKey)
				count := len(order)
				mu.Unlock()
				if turn.Import.SourceKey == "SHUT" && count == 5 {
					turnStarted <- struct{}{}
					<-ctx.Done()
					return ImportTurnResult{Outcome: ImportOutcomeFail, Err: ctx.Err()}
				}
				return ImportTurnResult{Outcome: ImportOutcomeContinue}
			},
		})

		conn := e.importConn(e.owner, "turn_src", "tok")
		impA := e.startImport(e.owner, conn.ID, "A", ImportModeImport, nil)
		impB := e.startImport(e.owner, conn.ID, "B", ImportModeImport, nil)

		// RunImports gives each due import one turn per pass in fair round-robin order.
		e.ok(e.RunImports(ctx))
		e.ok(e.RunImports(ctx))
		mu.Lock()
		gotOrder := append([]string(nil), order...)
		mu.Unlock()
		if strings.Join(gotOrder, ",") != "A,B,A,B" {
			t.Fatalf("expected round-robin A,B,A,B, got %v", gotOrder)
		}
		if sawTimeout <= 4*time.Minute || sawTimeout > importTurnDuration+time.Second {
			t.Fatalf("expected ~5m turn deadline, got %s", sawTimeout)
		}

		// Clean shutdown releases the lease while keeping state running so restart continues.
		must(e.StopImport(ctx, e.owner, impA.ID))(t)
		must(e.StopImport(ctx, e.owner, impB.ID))(t)
		impShut := e.startImport(e.owner, conn.ID, "SHUT", ImportModeImport, nil)
		runCtx, cancelRun := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			_, err := e.RunNextImport(runCtx)
			done <- err
		}()
		<-turnStarted
		// While locked, another RunNextImport must not claim anything.
		if must(e.RunNextImport(ctx))(t) {
			t.Fatal("started a second import concurrently while lease was held")
		}
		cancelRun()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		var state string
		var lockedUntil *int64
		var turnID *string
		e.ok(e.DB.Q().Get(ctx, &state, `SELECT state FROM imports WHERE id = ?`, impShut.ID))
		e.ok(e.DB.Q().Get(ctx, &lockedUntil, `SELECT locked_until FROM imports WHERE id = ?`, impShut.ID))
		e.ok(e.DB.Q().Get(ctx, &turnID, `SELECT turn_id FROM imports WHERE id = ?`, impShut.ID))
		if state != ImportStateRunning || lockedUntil != nil || turnID != nil {
			t.Fatalf("shutdown did not release lease cleanly: state=%s locked=%v turn=%v", state, lockedUntil, turnID)
		}

		// Hard crash leaving a stale expired lease is reclaimed once locked_until <= now.
		staleUntil := clock().Add(2 * time.Minute).UnixMilli()
		e.sql(`UPDATE imports SET locked_until = ?, turn_id = 'stale-turn' WHERE id = ?`, staleUntil, impShut.ID)
		if must(e.RunNextImport(ctx))(t) {
			t.Fatal("reclaimed active lease before expiry")
		}
		advance(3 * time.Minute)
		if !must(e.RunNextImport(ctx))(t) {
			t.Fatal("did not reclaim expired lease after crash")
		}
		// Stale turn_id cannot commit anything after reclaim.
		staleTurn := &ImportTurn{Service: e.Service, Import: impShut, turnID: "stale-turn"}
		err := staleTurn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
			return errors.New("should never run")
		})
		if !errors.Is(err, ErrImportStopped) {
			t.Fatalf("expected ErrImportStopped for stale turn_id, got %v", err)
		}
		if maxActive.Load() != 1 {
			t.Fatalf("expected max concurrency 1, got %d", maxActive.Load())
		}
	})
}

func TestImportNoProgressStopsAfter24Hours(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		clock, advance := newImportClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
		e.clock = clock

		var makeProgress atomic.Bool
		e.RegisterImportSource(&fakeImportSource{
			kind: "stall_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				if makeProgress.Load() {
					_ = turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
						st.MarkProgress()
						return nil
					})
				}
				if turn.Import.SourceKey == "WAIT" {
					return ImportTurnResult{Outcome: ImportOutcomeWait, RetryAfter: 30 * time.Hour}
				}
				return ImportTurnResult{Outcome: ImportOutcomeContinue}
			},
		})

		conn := e.importConn(e.owner, "stall_src", "tok")
		impRun := e.startImport(e.owner, conn.ID, "RUN", ImportModeImport, nil)
		impWait := e.startImport(e.owner, conn.ID, "WAIT", ImportModeImport, nil)
		e.ok(e.RunImports(ctx))

		advance(12 * time.Hour)
		makeProgress.Store(true)
		must(e.StopImport(ctx, e.owner, impWait.ID))(t)
		e.ok(e.RunImports(ctx))
		makeProgress.Store(false)
		must(e.ResumeImport(ctx, e.owner, impWait.ID))(t)
		e.ok(e.RunImports(ctx))

		// 23h59m after progress: neither import should stop yet.
		advance(24*time.Hour - time.Minute)
		e.ok(e.SweepImports(ctx))
		if must(e.ImportRun(ctx, e.owner, impRun.ID))(t).State != ImportStateRunning {
			t.Fatal("running import stopped before 24h")
		}
		if must(e.ImportRun(ctx, e.owner, impWait.ID))(t).State != ImportStateWaiting {
			t.Fatal("waiting import stopped before 24h")
		}

		// At 24h: both stop with no_progress (even though WAIT's wait_until is still in the future).
		advance(time.Minute)
		e.ok(e.SweepImports(ctx))
		gotRun := must(e.ImportRun(ctx, e.owner, impRun.ID))(t)
		gotWait := must(e.ImportRun(ctx, e.owner, impWait.ID))(t)
		if gotRun.State != ImportStateStopped || gotRun.StopReason != ImportStopNoProgress {
			t.Fatalf("expected RUN stopped/no_progress, got %+v", gotRun)
		}
		if gotWait.State != ImportStateStopped || gotWait.StopReason != ImportStopNoProgress {
			t.Fatalf("expected WAIT stopped/no_progress, got %+v", gotWait)
		}

		// Resuming resets progress_at so it gets a fresh 24h window.
		resumed := must(e.ResumeImport(ctx, e.owner, impRun.ID))(t)
		if resumed.ProgressAt != clock().UnixMilli() {
			t.Fatalf("expected progress_at reset on resume")
		}
	})
}

func TestImportRightsAndOutsideScope(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		clock, advance := newImportClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
		e.clock = clock

		var calls atomic.Int32
		e.RegisterImportSource(&fakeImportSource{
			kind: "rights_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				calls.Add(1)
				return ImportTurnResult{Outcome: ImportOutcomeContinue}
			},
		})

		member := e.join("Mina Member", "member")
		otherMember := e.join("Omar Other", "member")
		viewer := e.join("Vera Viewer", "viewer")
		limited := e.join("Lars Limited", "member", e.p.ID)
		stranger := e.person("Strang")
		bot := e.agent(e.owner, "Bot")
		e.sql(`UPDATE workspace_members SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, bot.UserID)

		// Outside-confined job key is refused on every mutating import method.
		outsideKey := e.key(e.owner, bot.UserID, []string{"read", "write", "delete"})
		outsideKey.JobID, outsideKey.JobProjectID, outsideKey.JobIssueID, outsideKey.JobOutside = store.NewID(), e.p.ID, e.issue("Out", IssueInput{}).ID, true
		e.refused(skip(e.CreateImportConnection(ctx, outsideKey, e.ws.ID, ImportConnectionInput{Kind: "rights_src", Address: "https://example.com", Token: "tok"})), "outside_scope")

		conn := e.importConn(member, "rights_src", "tok")
		imp := e.startImport(member, conn.ID, "MEM", ImportModeImport, nil)
		e.refused(skip(e.SetImportConnectionToken(ctx, outsideKey, conn.ID, "new-tok")), "outside_scope")
		e.refused(e.DeleteImportConnection(ctx, outsideKey, conn.ID), "outside_scope")
		e.refused(skip(e.CreateImport(ctx, outsideKey, CreateImportInput{ConnectionID: conn.ID, SourceKey: "X"})), "outside_scope")
		e.refused(skip(e.StopImport(ctx, outsideKey, imp.ID)), "outside_scope")
		e.refused(skip(e.ResumeImport(ctx, outsideKey, imp.ID)), "outside_scope")
		e.refused(e.DeleteImport(ctx, outsideKey, imp.ID), "outside_scope")

		// Viewer, limited, stranger, and non-owner non-manager access checks.
		e.refused(skip(e.CreateImportConnection(ctx, viewer, e.ws.ID, ImportConnectionInput{Kind: "rights_src", Address: "https://example.com", Token: "tok"})), "forbidden")
		e.refused(skip(e.CreateImportConnection(ctx, limited, e.ws.ID, ImportConnectionInput{Kind: "rights_src", Address: "https://example.com", Token: "tok"})), "forbidden")
		e.refused(skip(e.CreateImportConnection(ctx, stranger, e.ws.ID, ImportConnectionInput{Kind: "rights_src", Address: "https://example.com", Token: "tok"})), "not_found")
		e.refused(skip(e.ImportConnection(ctx, otherMember, conn.ID)), "not_found")
		e.refused(skip(e.ImportRun(ctx, otherMember, imp.ID)), "not_found")
		e.refused(skip(e.StopImport(ctx, otherMember, imp.ID)), "not_found")
		e.refused(skip(e.CreateImport(ctx, otherMember, CreateImportInput{ConnectionID: conn.ID, SourceKey: "STEAL"})), "not_found")
		// Manager can see member's import.
		_ = must(e.ImportRun(ctx, e.owner, imp.ID))(t)

		// Delete requires delete scope.
		noDeleteKey := e.key(e.owner, "", []string{"read", "write"})
		e.refused(e.DeleteImport(ctx, noDeleteKey, imp.ID), "forbidden")
		e.refused(e.DeleteImportConnection(ctx, noDeleteKey, conn.ID), "forbidden")

		// outside=false requires workspace manager in browser session.
		falseVal := false
		e.refused(skip(e.CreateImport(ctx, member, CreateImportInput{ConnectionID: conn.ID, SourceKey: "TRUST", Outside: &falseVal})), "forbidden")
		ownerConn := e.importConn(e.owner, "rights_src", "tok")
		ownerKey := e.key(e.owner, "", []string{"read", "write"})
		e.refused(skip(e.CreateImport(ctx, ownerKey, CreateImportInput{ConnectionID: ownerConn.ID, SourceKey: "TRUST", Outside: &falseVal})), "session_required")
		e.ok(e.DeleteImport(ctx, e.owner, imp.ID))

		checkStops := func(name string, starter Actor, setup func(impID string)) {
			t.Run(name, func(t *testing.T) {
				c := e.importConn(starter, "rights_src", "tok")
				im := e.startImport(starter, c.ID, "S", ImportModeImport, nil)
				before := calls.Load()
				setup(im.ID)
				if !must(e.RunNextImport(ctx))(t) {
					t.Fatalf("%s: expected import to be claimed and stopped", name)
				}
				if calls.Load() != before {
					t.Fatalf("%s: RunTurn was called despite lost rights", name)
				}
				got := must(e.ImportRun(ctx, e.owner, im.ID))(t)
				if got.State != ImportStateStopped || got.StopReason != ImportStopAccessLost {
					t.Fatalf("%s: expected stopped/access_lost, got %+v", name, got)
				}
			})
		}

		// Downgraded member.
		downgraded := e.join("Down Graded", "member")
		checkStops("downgraded to viewer", downgraded, func(string) {
			e.sql(`UPDATE workspace_members SET role = 'viewer' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, downgraded.UserID)
		})
		// Removed member.
		removed := e.join("Re Moved", "member")
		checkStops("removed from workspace", removed, func(string) {
			e.sql(`DELETE FROM workspace_members WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, removed.UserID)
		})
		// Disabled user.
		disabled := e.join("Dis Abled", "member")
		checkStops("disabled user", disabled, func(string) {
			e.sql(`UPDATE users SET disabled_at = ? WHERE id = ?`, clock().UnixMilli(), disabled.UserID)
		})
		// Revoked API key.
		revKey := e.key(member, "", []string{"read", "write"})
		checkStops("revoked api key", revKey, func(string) {
			e.sql(`UPDATE api_keys SET revoked_at = ? WHERE id = ?`, clock().UnixMilli(), revKey.KeyID)
		})
		// Expired API key.
		expKey := e.key(member, "", []string{"read", "write"})
		checkStops("expired api key", expKey, func(string) {
			e.sql(`UPDATE api_keys SET expires_at = ? WHERE id = ?`, clock().UnixMilli()-1, expKey.KeyID)
		})
		// API key lost write scope.
		roKey := e.key(member, "", []string{"read", "write"})
		checkStops("api key lost write scope", roKey, func(string) {
			e.sql(`UPDATE api_keys SET scopes = 'read' WHERE id = ?`, roKey.KeyID)
		})
		// Paused agent.
		pausedBot := e.agent(e.owner, "Paused Bot")
		e.sql(`UPDATE workspace_members SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, pausedBot.UserID)
		checkStops("paused agent", pausedBot, func(string) {
			e.sql(`UPDATE users SET agent_paused_at = ? WHERE id = ?`, clock().UnixMilli(), pausedBot.UserID)
		})
		// Starter deleted (started_by becomes NULL).
		deletedUser := e.join("Del Eted", "member")
		checkStops("deleted starter", deletedUser, func(string) {
			e.sql(`UPDATE imports SET started_by = NULL WHERE started_by = ?`, deletedUser.UserID)
		})
		// Manager who started outside=false demoted to member.
		demotedAdmin := e.join("Ad Min", "admin")
		adminConn := e.importConn(demotedAdmin, "rights_src", "tok")
		trustImp := e.startImport(demotedAdmin, adminConn.ID, "TR", ImportModeImport, &falseVal)
		before := calls.Load()
		e.sql(`UPDATE workspace_members SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, e.ws.ID, demotedAdmin.UserID)
		must(e.RunNextImport(ctx))(t)
		if calls.Load() != before {
			t.Fatal("RunTurn ran for demoted manager on outside=false import")
		}
		if got := must(e.ImportRun(ctx, e.owner, trustImp.ID))(t); got.State != ImportStateStopped || got.StopReason != ImportStopAccessLost {
			t.Fatalf("expected stopped/access_lost for demoted outside=false starter, got %+v", got)
		}

		// Unregistered source stops cleanly with source_missing.
		e.sql(`UPDATE imports SET source = 'missing_src', state = 'running', stop_reason = '' WHERE id = ?`, trustImp.ID)
		e.sql(`UPDATE imports SET started_by = ? WHERE id = ?`, e.owner.UserID, trustImp.ID)
		advance(time.Second)
		must(e.RunNextImport(ctx))(t)
		if got := must(e.ImportRun(ctx, e.owner, trustImp.ID))(t); got.State != ImportStateStopped || got.StopReason != ImportStopSourceMissing {
			t.Fatalf("expected stopped/source_missing, got %+v", got)
		}
	})
}

func TestImportTokenEncryptionExpiryAndNoLeak(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		clock, advance := newImportClock(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
		e.clock = clock
		const secret = "tok_never_leak_9f8e7d6c5b4a"

		var logBuf bytes.Buffer
		oldLog := e.Log
		e.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
		defer func() { e.Log = oldLog }()

		e.RegisterImportSource(&fakeImportSource{
			kind: "tok_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				_ = turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
					st.SetProjectID(e.p.ID)
					_, _ = st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: turn.Import.SourceKey, LocalID: "l", Data: map[string]any{"leak": secret}})
					_, _ = st.AddNote(ctx, "warn", "ext-"+secret, "saw "+secret, map[string]any{"t": secret})
					return nil
				})
				if turn.Import.Mode == ImportModeDryRun {
					return ImportTurnResult{Outcome: ImportOutcomeDone}
				}
				if turn.Import.SourceKey == "STOP" {
					return ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: "bad_" + secret, Err: errors.New("upstream echoed " + secret)}
				}
				return ImportTurnResult{Outcome: ImportOutcomeDone}
			},
		})

		// 1. Sealed token is bound to its connection ID and unreadable plaintext.
		conn := e.importConn(e.owner, "tok_src", secret)
		var stored string
		e.ok(e.DB.Q().Get(ctx, &stored, `SELECT token FROM import_connections WHERE id = ?`, conn.ID))
		if stored == "" || strings.Contains(stored, secret) {
			t.Fatal("token was not encrypted in import_connections")
		}
		if _, err := e.unsealImportToken(store.NewID(), stored); err == nil {
			t.Fatal("token unsealed with wrong connection ID")
		}

		// 2. Dry run done does NOT delete token at once; sets 7-day idle expiry.
		dry := e.startImport(e.owner, conn.ID, "DRY", ImportModeDryRun, nil)
		must(e.RunNextImport(ctx))(t)
		afterDry := must(e.ImportConnection(ctx, e.owner, conn.ID))(t)
		if !afterDry.HasToken || afterDry.TokenExpiresAt == nil {
			t.Fatalf("expected token kept with 7d expiry after dry run, got %+v", afterDry)
		}

		// 3. One done real import + one stopped real import keeps token for 7 days.
		doneImp := e.startImport(e.owner, conn.ID, "OK", ImportModeImport, nil)
		stopImp := e.startImport(e.owner, conn.ID, "STOP", ImportModeImport, nil)
		e.ok(e.RunImports(ctx))
		afterMixed := must(e.ImportConnection(ctx, e.owner, conn.ID))(t)
		if !afterMixed.HasToken || afterMixed.TokenExpiresAt == nil {
			t.Fatalf("expected token kept with 7d expiry while one import is stopped, got %+v", afterMixed)
		}

		// 4. Token expires after 7 days at rest; resume returns import_token_missing until replaced.
		advance(7*24*time.Hour - time.Minute)
		e.ok(e.SweepImports(ctx))
		if !must(e.ImportConnection(ctx, e.owner, conn.ID))(t).HasToken {
			t.Fatal("token expired before 7 days")
		}
		advance(time.Minute)
		e.ok(e.SweepImports(ctx))
		if must(e.ImportConnection(ctx, e.owner, conn.ID))(t).HasToken {
			t.Fatal("token was not deleted after 7 days at rest")
		}
		e.refused(skip(e.ResumeImport(ctx, e.owner, stopImp.ID)), "import_token_missing")

		// 5. Replacing token and deleting the remaining stopped import deletes token at once (all remaining real imports are done).
		must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, secret))(t)
		e.ok(e.DeleteImport(ctx, e.owner, stopImp.ID))
		if must(e.ImportConnection(ctx, e.owner, conn.ID))(t).HasToken {
			t.Fatal("expected token deleted immediately once only done imports remained")
		}

		// 6. Unused connection token expires after 7 days.
		unused := e.importConn(e.owner, "tok_src", secret)
		advance(7 * 24 * time.Hour)
		e.ok(e.SweepImports(ctx))
		if must(e.ImportConnection(ctx, e.owner, unused.ID))(t).HasToken {
			t.Fatal("unused connection token was not deleted after 7 days")
		}

		// 7. Token never appears in JSON answers, events, audit log, notes, import rows, or logs.
		checkNoSecret := func(label string, v any) {
			t.Helper()
			raw, _ := json.Marshal(v)
			if strings.Contains(string(raw), secret) {
				t.Fatalf("secret leaked in %s: %s", label, raw)
			}
		}
		checkNoSecret("conn", afterDry)
		checkNoSecret("dry", must(e.ImportRun(ctx, e.owner, dry.ID))(t))
		checkNoSecret("done", must(e.ImportRun(ctx, e.owner, doneImp.ID))(t))
		checkNoSecret("notes", must(e.ImportNotes(ctx, e.owner, doneImp.ID, "", 50, ""))(t))
		var auditText []string
		e.ok(e.DB.Q().Select(ctx, &auditText, `SELECT action || ' ' || details FROM audit_log`))
		if strings.Contains(strings.Join(auditText, "\n"), secret) {
			t.Fatal("secret leaked in audit_log")
		}
		var eventText []string
		e.ok(e.DB.Q().Select(ctx, &eventText, `SELECT kind || ' ' || COALESCE(old_value, '') || ' ' || COALESCE(new_value, '') FROM events`))
		if strings.Contains(strings.Join(eventText, "\n"), secret) {
			t.Fatal("secret leaked in events")
		}
		var recData []string
		e.ok(e.DB.Q().Select(ctx, &recData, `SELECT data FROM import_records`))
		if strings.Contains(strings.Join(recData, "\n"), secret) {
			t.Fatal("secret leaked in import_records")
		}
		if strings.Contains(logBuf.String(), secret) {
			t.Fatalf("secret leaked in logs: %s", logBuf.String())
		}
	})
}

func TestImportNotesCappedAt1000PerReason(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.RegisterImportSource(&fakeImportSource{
			kind: "note_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
					for i := range 1005 {
						stored, err := st.AddNote(ctx, "skipped_restricted", "X", "hidden", nil)
						if err != nil {
							return err
						}
						if (i < 1000) != stored {
							return errors.New("unexpected stored flag at note cap")
						}
					}
					for range 3 {
						if _, err := st.AddNote(ctx, "file_too_large", "F", "big", nil); err != nil {
							return err
						}
					}
					return nil
				})
				if err != nil {
					return ImportTurnResult{Outcome: ImportOutcomeFail, Err: err}
				}
				return ImportTurnResult{Outcome: ImportOutcomeDone}
			},
		})
		conn := e.importConn(e.owner, "note_src", "tok")
		imp := e.startImport(e.owner, conn.ID, "N", ImportModeImport, nil)
		must(e.RunNextImport(ctx))(t)
		got := must(e.ImportRun(ctx, e.owner, imp.ID))(t)
		if got.NoteCounts["skipped_restricted"] != 1005 || got.NoteCounts["file_too_large"] != 3 {
			t.Fatalf("unexpected note counts: %+v", got.NoteCounts)
		}
		if n := e.count(`SELECT COUNT(*) FROM import_notes WHERE import_id = ? AND reason = 'skipped_restricted'`, imp.ID); n != 1000 {
			t.Fatalf("expected 1000 stored rows for skipped_restricted, got %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM import_notes WHERE import_id = ? AND reason = 'file_too_large'`, imp.ID); n != 3 {
			t.Fatalf("expected 3 stored rows for file_too_large, got %d", n)
		}
	})
}

func TestImportValidation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.RegisterImportSource(&fakeImportSource{
			kind: "val_src",
			run: func(context.Context, *ImportTurn) ImportTurnResult {
				return ImportTurnResult{Outcome: ImportOutcomeDone}
			},
		})
		e.refused(skip(e.CreateImportConnection(ctx, e.owner, e.ws.ID, ImportConnectionInput{Kind: "unknown", Address: "https://example.com", Token: "t"})), "invalid")
		for _, bad := range []string{"", "ftp://example.com", "https://", "https://user:pass@example.com", "https://example.com#frag"} {
			e.refused(skip(e.CreateImportConnection(ctx, e.owner, e.ws.ID, ImportConnectionInput{Kind: "val_src", Address: bad, Token: "t"})), "invalid")
		}
		e.refused(skip(e.CreateImportConnection(ctx, e.owner, e.ws.ID, ImportConnectionInput{Kind: "val_src", Address: "https://example.com", Token: "  "})), "invalid")
		conn := e.importConn(e.owner, "val_src", "tok")
		e.refused(skip(e.CreateImport(ctx, e.owner, CreateImportInput{ConnectionID: conn.ID, SourceKey: ""})), "invalid")
		e.refused(skip(e.CreateImport(ctx, e.owner, CreateImportInput{ConnectionID: conn.ID, SourceKey: "K", Mode: "bogus"})), "invalid")
		e.refused(skip(e.CreateImport(ctx, e.owner, CreateImportInput{ConnectionID: conn.ID, SourceKey: "K", Mapping: json.RawMessage(`[]`)})), "invalid")
		e.refused(skip(e.CreateImport(ctx, e.owner, CreateImportInput{ConnectionID: conn.ID, SourceKey: "K", Mapping: json.RawMessage(`{bad`)})), "invalid")
	})
}

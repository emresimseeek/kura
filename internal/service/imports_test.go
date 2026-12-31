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

	"github.com/emresimseeek/kura/internal/jira"
	"github.com/emresimseeek/kura/internal/jira/jiratest"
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

		// Shutdown during a turn must still persist stop (e.g. auth_failed) and wait (Retry-After).
		must(e.StopImport(ctx, e.owner, impShut.ID))(t)
		var shutOutcome atomic.Int32
		shutEntered := make(chan struct{})
		e.RegisterImportSource(&fakeImportSource{
			kind: "turn_shut_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				close(shutEntered)
				<-ctx.Done()
				if shutOutcome.Load() == 1 {
					return ImportTurnResult{Outcome: ImportOutcomeStop, StopReason: ImportStopAuthFailed}
				}
				return ImportTurnResult{Outcome: ImportOutcomeWait, RetryAfter: 10 * time.Minute}
			},
		})
		shutConn := e.importConn(e.owner, "turn_shut_src", "tok")

		shutOutcome.Store(1)
		impStopShut := e.startImport(e.owner, shutConn.ID, "STOPSHUT", ImportModeImport, nil)
		shutCtx, cancelShut := context.WithCancel(ctx)
		go func() {
			_, err := e.RunNextImport(shutCtx)
			done <- err
		}()
		<-shutEntered
		cancelShut()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		gotStopShut := must(e.ImportRun(ctx, e.owner, impStopShut.ID))(t)
		if gotStopShut.State != ImportStateStopped || gotStopShut.StopReason != ImportStopAuthFailed {
			t.Fatalf("shutdown dropped auth_failed stop: %+v", gotStopShut)
		}
		if must(e.RunNextImport(ctx))(t) {
			t.Fatal("auth_failed import saved during shutdown was retried automatically")
		}

		shutEntered = make(chan struct{})
		shutOutcome.Store(2)
		impWaitShut := e.startImport(e.owner, shutConn.ID, "WAITSHUT", ImportModeImport, nil)
		waitCtx, cancelWait := context.WithCancel(ctx)
		go func() {
			_, err := e.RunNextImport(waitCtx)
			done <- err
		}()
		<-shutEntered
		cancelWait()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		gotWaitShut := must(e.ImportRun(ctx, e.owner, impWaitShut.ID))(t)
		wantWait := clock().Add(10 * time.Minute).UnixMilli()
		if gotWaitShut.State != ImportStateWaiting || gotWaitShut.WaitUntil == nil || *gotWaitShut.WaitUntil != wantWait {
			t.Fatalf("shutdown dropped wait_until (want %d): %+v", wantWait, gotWaitShut)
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

		// Outside-confined job key is refused on every import method (read and write).
		outsideKey := e.key(e.owner, bot.UserID, []string{"read", "write", "delete"})
		outsideKey.JobID, outsideKey.JobProjectID, outsideKey.JobIssueID, outsideKey.JobOutside = store.NewID(), e.p.ID, e.issue("Out", IssueInput{}).ID, true
		e.refused(skip(e.CreateImportConnection(ctx, outsideKey, e.ws.ID, ImportConnectionInput{Kind: "rights_src", Address: "https://example.com", Token: "tok"})), "outside_scope")

		conn := e.importConn(member, "rights_src", "tok")
		imp := e.startImport(member, conn.ID, "MEM", ImportModeImport, nil)
		e.refused(skip(e.ImportConnection(ctx, outsideKey, conn.ID)), "outside_scope")
		e.refused(skip(e.SetImportConnectionToken(ctx, outsideKey, conn.ID, "new-tok")), "outside_scope")
		e.refused(skip(e.UpdateImportConnectionToken(ctx, outsideKey, conn.ID, "new-tok")), "outside_scope")
		e.refused(e.DeleteImportConnection(ctx, outsideKey, conn.ID), "outside_scope")
		e.refused(skip(e.CreateImport(ctx, outsideKey, CreateImportInput{ConnectionID: conn.ID, SourceKey: "X"})), "outside_scope")
		e.refused(skip(e.ImportRun(ctx, outsideKey, imp.ID)), "outside_scope")
		e.refused(skip(e.ImportRuns(ctx, outsideKey, e.ws.ID)), "outside_scope")
		e.refused(skip(e.ImportRunViews(ctx, outsideKey, e.ws.ID)), "outside_scope")
		e.refused(skip(e.ImportConnectionViews(ctx, outsideKey, e.ws.ID)), "outside_scope")
		e.refused(skip(e.ImportNotes(ctx, outsideKey, imp.ID, "", 10, "")), "outside_scope")
		e.refused(skip(e.StopImport(ctx, outsideKey, imp.ID)), "outside_scope")
		e.refused(skip(e.ResumeImport(ctx, outsideKey, imp.ID)), "outside_scope")
		e.refused(e.DeleteImport(ctx, outsideKey, imp.ID), "outside_scope")

		// Viewer, limited, stranger, and non-owner non-manager access checks.
		e.refused(skip(e.CreateImportConnection(ctx, viewer, e.ws.ID, ImportConnectionInput{Kind: "rights_src", Address: "https://example.com", Token: "tok"})), "forbidden")
		e.refused(skip(e.ImportConnectionViews(ctx, viewer, e.ws.ID)), "forbidden")
		e.refused(skip(e.ImportRunViews(ctx, viewer, e.ws.ID)), "forbidden")
		e.refused(skip(e.CreateImportConnection(ctx, limited, e.ws.ID, ImportConnectionInput{Kind: "rights_src", Address: "https://example.com", Token: "tok"})), "forbidden")
		e.refused(skip(e.CreateImportConnection(ctx, stranger, e.ws.ID, ImportConnectionInput{Kind: "rights_src", Address: "https://example.com", Token: "tok"})), "not_found")
		e.refused(skip(e.ImportConnection(ctx, otherMember, conn.ID)), "not_found")
		e.refused(skip(e.UpdateImportConnectionToken(ctx, otherMember, conn.ID, "hijack")), "not_found")
		e.refused(skip(e.ImportRun(ctx, otherMember, imp.ID)), "not_found")
		e.refused(skip(e.StopImport(ctx, otherMember, imp.ID)), "not_found")
		e.refused(skip(e.CreateImport(ctx, otherMember, CreateImportInput{ConnectionID: conn.ID, SourceKey: "STEAL"})), "not_found")
		// Manager in a browser session can see member's import.
		_ = must(e.ImportRun(ctx, e.owner, imp.ID))(t)

		// Delete requires delete scope.
		noDeleteKey := e.key(e.owner, "", []string{"read", "write"})
		e.refused(e.DeleteImport(ctx, noDeleteKey, imp.ID), "forbidden")
		e.refused(e.DeleteImportConnection(ctx, noDeleteKey, conn.ID), "forbidden")

		// outside=false requires workspace manager in browser session.
		falseVal := false
		e.refused(skip(e.CreateImport(ctx, member, CreateImportInput{ConnectionID: conn.ID, SourceKey: "TRUST", Outside: &falseVal})), "forbidden")
		ownerConn := e.importConn(e.owner, "rights_src", "tok")
		ownerImp := e.startImport(e.owner, ownerConn.ID, "OWN", ImportModeImport, nil)
		ownerKey := e.key(e.owner, "", []string{"read", "write", "delete"})
		e.refused(skip(e.CreateImport(ctx, ownerKey, CreateImportInput{ConnectionID: ownerConn.ID, SourceKey: "TRUST", Outside: &falseVal})), "session_required")

		// A personal API key of a workspace owner cannot see or control another member's imports or connections.
		e.refused(skip(e.ImportConnection(ctx, ownerKey, conn.ID)), "not_found")
		e.refused(skip(e.SetImportConnectionToken(ctx, ownerKey, conn.ID, "hijack")), "not_found")
		e.refused(e.DeleteImportConnection(ctx, ownerKey, conn.ID), "not_found")
		e.refused(skip(e.CreateImport(ctx, ownerKey, CreateImportInput{ConnectionID: conn.ID, SourceKey: "HIJACK"})), "not_found")
		e.refused(skip(e.ImportRun(ctx, ownerKey, imp.ID)), "not_found")
		e.refused(skip(e.ImportNotes(ctx, ownerKey, imp.ID, "", 10, "")), "not_found")
		e.refused(skip(e.StopImport(ctx, ownerKey, imp.ID)), "not_found")
		e.refused(skip(e.ResumeImport(ctx, ownerKey, imp.ID)), "not_found")
		e.refused(e.DeleteImport(ctx, ownerKey, imp.ID), "not_found")
		ownerKeyRuns := must(e.ImportRuns(ctx, ownerKey, e.ws.ID))(t)
		if len(ownerKeyRuns) != 1 || ownerKeyRuns[0].ID != ownerImp.ID {
			t.Fatalf("owner API key saw unexpected imports: %+v", ownerKeyRuns)
		}
		// List views: member sees only own, browser manager sees all, manager API key sees only own.
		memConns := must(e.ImportConnectionViews(ctx, member, e.ws.ID))(t)
		if len(memConns) != 1 || memConns[0].ID != conn.ID {
			t.Fatalf("member saw unexpected connections: %+v", memConns)
		}
		memRuns := must(e.ImportRunViews(ctx, member, e.ws.ID))(t)
		if len(memRuns) != 1 || memRuns[0].ID != imp.ID {
			t.Fatalf("member saw unexpected import views: %+v", memRuns)
		}
		if otherConns := must(e.ImportConnectionViews(ctx, otherMember, e.ws.ID))(t); len(otherConns) != 0 {
			t.Fatalf("other member saw connections: %+v", otherConns)
		}
		if otherRuns := must(e.ImportRunViews(ctx, otherMember, e.ws.ID))(t); len(otherRuns) != 0 {
			t.Fatalf("other member saw runs: %+v", otherRuns)
		}
		ownerConns := must(e.ImportConnectionViews(ctx, e.owner, e.ws.ID))(t)
		if len(ownerConns) != 2 {
			t.Fatalf("browser manager expected 2 connections, got %+v", ownerConns)
		}
		ownerRunViews := must(e.ImportRunViews(ctx, e.owner, e.ws.ID))(t)
		if len(ownerRunViews) != 2 {
			t.Fatalf("browser manager expected 2 import views, got %+v", ownerRunViews)
		}
		ownerKeyConns := must(e.ImportConnectionViews(ctx, ownerKey, e.ws.ID))(t)
		if len(ownerKeyConns) != 1 || ownerKeyConns[0].ID != ownerConn.ID {
			t.Fatalf("owner API key saw unexpected connections: %+v", ownerKeyConns)
		}
		ownerKeyRunViews := must(e.ImportRunViews(ctx, ownerKey, e.ws.ID))(t)
		if len(ownerKeyRunViews) != 1 || ownerKeyRunViews[0].ID != ownerImp.ID {
			t.Fatalf("owner API key saw unexpected import views: %+v", ownerKeyRunViews)
		}
		e.refused(skip(e.UpdateImportConnectionToken(ctx, ownerKey, conn.ID, "hijack")), "not_found")
		// Rejected new token and blocked address leave the old token untouched.
		fakeJira := jiratest.New(jira.KindCloud)
		fakeJira.SetBaseURL("https://jira-tok.example.com")
		fakeJira.SetAuth("mira@example.com", "good-token-1")
		e.jiraHTTP = fakeJira.Client()
		jiraConn := must(e.ConnectImport(ctx, member, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fakeJira.BaseURL(), Account: "mira@example.com", Token: "good-token-1",
		}))(t)
		var oldSealed string
		var oldVer int64
		e.ok(e.DB.Q().Get(ctx, &oldSealed, `SELECT token FROM import_connections WHERE id = ?`, jiraConn.ID))
		e.ok(e.DB.Q().Get(ctx, &oldVer, `SELECT token_version FROM import_connections WHERE id = ?`, jiraConn.ID))
		e.refused(skip(e.UpdateImportConnectionToken(ctx, member, jiraConn.ID, "bad-token")), "invalid")
		var curSealed string
		var curVer int64
		e.ok(e.DB.Q().Get(ctx, &curSealed, `SELECT token FROM import_connections WHERE id = ?`, jiraConn.ID))
		e.ok(e.DB.Q().Get(ctx, &curVer, `SELECT token_version FROM import_connections WHERE id = ?`, jiraConn.ID))
		if curSealed != oldSealed || curVer != oldVer {
			t.Fatalf("rejected token mutated stored token: ver %d -> %d", oldVer, curVer)
		}
		e.sql(`UPDATE import_connections SET address = 'http://10.0.0.9:8080' WHERE id = ?`, jiraConn.ID)
		_, blockErr := e.UpdateImportConnectionToken(ctx, member, jiraConn.ID, "good-token-1")
		e.refused(blockErr, "invalid")
		if !strings.Contains(blockErr.Error(), "KURA_IMPORT_PRIVATE_HOSTS") {
			t.Fatalf("expected KURA_IMPORT_PRIVATE_HOSTS in blocked error, got %v", blockErr)
		}
		e.ok(e.DB.Q().Get(ctx, &curSealed, `SELECT token FROM import_connections WHERE id = ?`, jiraConn.ID))
		e.ok(e.DB.Q().Get(ctx, &curVer, `SELECT token_version FROM import_connections WHERE id = ?`, jiraConn.ID))
		if curSealed != oldSealed || curVer != oldVer {
			t.Fatalf("blocked address mutated stored token: ver %d -> %d", oldVer, curVer)
		}
		e.sql(`UPDATE import_connections SET address = ? WHERE id = ?`, fakeJira.BaseURL(), jiraConn.ID)
		// Mapping rights for credit_others and outside.
		fakeJira.AddProject(jira.Project{ID: "p-1", Key: "MAPR", Name: "Map Rights"})
		tTask := jira.IssueType{ID: "t1", Name: "Task"}
		stTodo := jira.Status{ID: "s1", Name: "To Do", StatusCategory: jira.StatusCategory{Key: "new"}}
		fakeJira.SetIssueTypes("MAPR", []jira.IssueType{tTask})
		fakeJira.SetStatuses("MAPR", []jira.IssueTypeWithStatuses{{ID: "t1", Name: "Task", Statuses: []jira.Status{stTodo}}})
		fakeJira.AddIssue("MAPR", jiratest.FakeIssue{
			ID: "1", Key: "MAPR-1",
			Fields: map[string]any{"summary": "One", "issuetype": tTask, "status": stTodo},
		})
		dryRun := must(e.StartImportCheck(ctx, member, jiraConn.ID, ImportCheckInput{SourceKey: "MAPR"}))(t)
		for range 5 {
			if !must(e.RunNextImport(ctx))(t) {
				break
			}
		}
		trueVal := true
		e.refused(skip(e.UpdateImportMapping(ctx, member, dryRun.ID, JiraMappingInput{CreditOthers: &trueVal})), "forbidden")
		e.refused(skip(e.UpdateImportMapping(ctx, member, dryRun.ID, JiraMappingInput{Outside: &falseVal})), "forbidden")
		e.refused(skip(e.UpdateImportMapping(ctx, ownerKey, dryRun.ID, JiraMappingInput{CreditOthers: &trueVal})), "not_found")
		// Owner API key gets session_required on its own dry run.
		ownerJiraConn := must(e.ConnectImport(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: ImportSourceJiraCloud, Address: fakeJira.BaseURL(), Account: "mira@example.com", Token: "good-token-1",
		}))(t)
		ownerDryRun := must(e.StartImportCheck(ctx, e.owner, ownerJiraConn.ID, ImportCheckInput{SourceKey: "MAPR"}))(t)
		for range 5 {
			if !must(e.RunNextImport(ctx))(t) {
				break
			}
		}
		e.refused(skip(e.UpdateImportMapping(ctx, ownerKey, ownerDryRun.ID, JiraMappingInput{CreditOthers: &trueVal})), "session_required")
		e.refused(skip(e.UpdateImportMapping(ctx, ownerKey, ownerDryRun.ID, JiraMappingInput{Outside: &falseVal})), "session_required")
		// Browser manager can save credit_others and outside, and list view omits dry_run.
		saved := must(e.UpdateImportMapping(ctx, e.owner, dryRun.ID, JiraMappingInput{CreditOthers: &trueVal, Outside: &falseVal}))(t)
		if !saved.Mapping.CreditOthers || saved.Outside {
			t.Fatalf("expected credit_others=true and outside=false saved, got mapping=%+v outside=%v", saved.Mapping, saved.Outside)
		}
		views := must(e.ImportRunViews(ctx, member, e.ws.ID))(t)
		for _, v := range views {
			if v.ID == dryRun.ID && v.DryRun != nil {
				t.Fatalf("expected DryRun omitted in ImportRunViews for %s", v.ID)
			}
		}
		e.jiraHTTP = nil
		e.ok(e.DeleteImport(ctx, e.owner, ownerDryRun.ID))
		e.ok(e.DeleteImportConnection(ctx, e.owner, ownerJiraConn.ID))
		e.ok(e.DeleteImport(ctx, e.owner, dryRun.ID))
		e.ok(e.DeleteImportConnection(ctx, e.owner, jiraConn.ID))
		_ = must(e.ImportConnection(ctx, ownerKey, ownerConn.ID))(t)
		e.ok(e.DeleteImport(ctx, e.owner, ownerImp.ID))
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

		// Project-level rights and workspace moves stop the import once project_id is set.
		projMember := e.join("Proj Mem", "member")
		priv := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Private"), Key: ptr("PRV"), Visibility: ptr("private")}))(t)
		must(e.SetProjectMember(ctx, e.owner, priv.ID, projMember.UserID, "member"))(t)
		checkStops("downgraded to project viewer", projMember, func(impID string) {
			e.sql(`UPDATE imports SET project_id = ? WHERE id = ?`, priv.ID, impID)
			e.sql(`UPDATE project_members SET role = 'viewer' WHERE project_id = ? AND user_id = ?`, priv.ID, projMember.UserID)
		})
		must(e.SetProjectMember(ctx, e.owner, priv.ID, projMember.UserID, "member"))(t)
		checkStops("removed from private project", projMember, func(impID string) {
			e.sql(`UPDATE imports SET project_id = ? WHERE id = ?`, priv.ID, impID)
			e.sql(`DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, priv.ID, projMember.UserID)
		})
		away := must(e.CreateWorkspace(ctx, e.owner, WorkspaceInput{Name: ptr("Away"), Slug: ptr("away-imp")}))(t)
		moved := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("Moved"), Key: ptr("MVD")}))(t)
		checkStops("project moved to another workspace", e.owner, func(impID string) {
			e.sql(`UPDATE imports SET project_id = ? WHERE id = ?`, moved.ID, impID)
			must(e.MoveProject(ctx, e.owner, moved.ID, MoveProjectInput{WorkspaceID: away.ID}))(t)
		})

		// Project moved or access lost mid-turn (between starter check and turn.Tx) stops cleanly and writes nothing.
		midMoved := must(e.CreateProject(ctx, e.owner, e.ws.ID, ProjectInput{Name: ptr("MidMoved"), Key: ptr("MMV")}))(t)
		var midMode string
		midTxErr := make(chan error, 1)
		e.RegisterImportSource(&fakeImportSource{
			kind: "mid_rights_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				switch midMode {
				case "move":
					must(e.MoveProject(ctx, e.owner, midMoved.ID, MoveProjectInput{WorkspaceID: away.ID}))(t)
				case "viewer":
					e.sql(`UPDATE project_members SET role = 'viewer' WHERE project_id = ? AND user_id = ?`, priv.ID, projMember.UserID)
				}
				err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
					_, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "BAD-" + midMode, LocalID: "nope"})
					return err
				})
				midTxErr <- err
				return ImportTurnResult{Outcome: ImportOutcomeDone}
			},
		})
		midMode = "move"
		midMoveConn := e.importConn(e.owner, "mid_rights_src", "tok")
		midMoveImp := e.startImport(e.owner, midMoveConn.ID, "MMV", ImportModeImport, nil)
		e.sql(`UPDATE imports SET project_id = ? WHERE id = ?`, midMoved.ID, midMoveImp.ID)
		must(e.RunNextImport(ctx))(t)
		if err := <-midTxErr; !errors.Is(err, ErrImportStopped) {
			t.Fatalf("expected ErrImportStopped on mid-turn move, got %v", err)
		}
		if got := must(e.ImportRun(ctx, e.owner, midMoveImp.ID))(t); got.State != ImportStateStopped || got.StopReason != ImportStopAccessLost {
			t.Fatalf("expected stopped/access_lost on mid-turn move, got %+v", got)
		}
		if e.count(`SELECT COUNT(*) FROM import_records WHERE external_id = 'BAD-move'`) != 0 {
			t.Fatal("record written after mid-turn project move")
		}

		midMode = "viewer"
		must(e.SetProjectMember(ctx, e.owner, priv.ID, projMember.UserID, "member"))(t)
		midViewConn := e.importConn(projMember, "mid_rights_src", "tok")
		midViewImp := e.startImport(projMember, midViewConn.ID, "PRV", ImportModeImport, nil)
		e.sql(`UPDATE imports SET project_id = ? WHERE id = ?`, priv.ID, midViewImp.ID)
		must(e.RunNextImport(ctx))(t)
		if err := <-midTxErr; !errors.Is(err, ErrImportStopped) {
			t.Fatalf("expected ErrImportStopped on mid-turn viewer downgrade, got %v", err)
		}
		if got := must(e.ImportRun(ctx, e.owner, midViewImp.ID))(t); got.State != ImportStateStopped || got.StopReason != ImportStopAccessLost {
			t.Fatalf("expected stopped/access_lost on mid-turn viewer downgrade, got %+v", got)
		}
		if e.count(`SELECT COUNT(*) FROM import_records WHERE external_id = 'BAD-viewer'`) != 0 {
			t.Fatal("record written after mid-turn project viewer downgrade")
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
		const secret = `tok_<>&"\9f8e7d6c5b4a`

		var logBuf bytes.Buffer
		oldLog := e.Log
		e.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
		defer func() { e.Log = oldLog }()

		e.RegisterImportSource(&fakeImportSource{
			kind: "tok_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				_ = turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
					st.SetProjectID(e.p.ID)
					st.SetSourceName("Project " + secret)
					_ = st.SetPlace(map[string]any{"cursor": "at-" + secret, "key-" + secret: "val"})
					st.SetCounts(map[string]ImportCount{"items-" + secret: {Done: 1, Total: 2}})
					_, _ = st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: turn.Import.SourceKey + "-" + secret, LocalID: "l", Data: map[string]any{"leak": secret, "k-" + secret: 1}})
					_, _ = st.AddNote(ctx, "warn-"+secret, "ext-"+secret, "saw "+secret, map[string]any{"t": secret, "mk-" + secret: "v"})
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

		// 5. Replacing token after an old finished real import keeps the new token across deletes and dry runs.
		must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, secret))(t)
		e.ok(e.DeleteImport(ctx, e.owner, stopImp.ID))
		afterDeleteStopped := must(e.ImportConnection(ctx, e.owner, conn.ID))(t)
		if !afterDeleteStopped.HasToken || afterDeleteStopped.TokenExpiresAt == nil {
			t.Fatalf("new token deleted when deleting old stopped import: %+v", afterDeleteStopped)
		}
		// Deleting an old dry run while an old finished real import remains must also keep the new token.
		e.ok(e.DeleteImport(ctx, e.owner, dry.ID))
		afterDeleteDry := must(e.ImportConnection(ctx, e.owner, conn.ID))(t)
		if !afterDeleteDry.HasToken || afterDeleteDry.TokenExpiresAt == nil {
			t.Fatalf("new token deleted when deleting old dry run: %+v", afterDeleteDry)
		}
		// Running a new dry run to done after setting a new token must keep the new token so a second real run starts.
		dry2 := e.startImport(e.owner, conn.ID, "DRY2", ImportModeDryRun, nil)
		must(e.RunNextImport(ctx))(t)
		afterDry2 := must(e.ImportConnection(ctx, e.owner, conn.ID))(t)
		if !afterDry2.HasToken || afterDry2.TokenExpiresAt == nil {
			t.Fatalf("new token deleted when dry run finished alongside old real import: %+v", afterDry2)
		}
		// A second real import runs with the new token and deletes it at once when done.
		secondReal := e.startImport(e.owner, conn.ID, "OK2", ImportModeImport, nil)
		must(e.RunNextImport(ctx))(t)
		if must(e.ImportConnection(ctx, e.owner, conn.ID))(t).HasToken {
			t.Fatal("expected token deleted immediately after real import finished with current token")
		}
		// Deleting an old finished real import after setting yet another token must not delete the new token.
		must(e.SetImportConnectionToken(ctx, e.owner, conn.ID, secret))(t)
		e.ok(e.DeleteImport(ctx, e.owner, doneImp.ID))
		afterDeleteOldReal := must(e.ImportConnection(ctx, e.owner, conn.ID))(t)
		if !afterDeleteOldReal.HasToken || afterDeleteOldReal.TokenExpiresAt == nil {
			t.Fatalf("new token deleted when deleting old finished real import: %+v", afterDeleteOldReal)
		}

		// 6. Unused connection token expires after 7 days.
		unused := e.importConn(e.owner, "tok_src", secret)
		advance(7 * 24 * time.Hour)
		e.ok(e.SweepImports(ctx))
		if must(e.ImportConnection(ctx, e.owner, unused.ID))(t).HasToken {
			t.Fatal("unused connection token was not deleted after 7 days")
		}

		// 7. Token never appears (raw or JSON-escaped) in JSON answers, events, audit log, notes, import rows, records, or logs.
		variants := importTokenVariants(secret)
		checkNoSecret := func(label string, v any) {
			t.Helper()
			raw, _ := json.Marshal(v)
			s := string(raw)
			for _, variant := range variants {
				if strings.Contains(s, variant) {
					t.Fatalf("secret leaked in %s: %s", label, s)
				}
			}
		}
		checkNoSecretText := func(label, s string) {
			t.Helper()
			for _, variant := range variants {
				if strings.Contains(s, variant) {
					t.Fatalf("secret leaked in %s: %s", label, s)
				}
			}
		}
		checkNoSecret("conn", afterDry)
		checkNoSecret("dry2", must(e.ImportRun(ctx, e.owner, dry2.ID))(t))
		checkNoSecret("secondReal", must(e.ImportRun(ctx, e.owner, secondReal.ID))(t))
		checkNoSecret("notes", must(e.ImportNotes(ctx, e.owner, secondReal.ID, "", 50, ""))(t))
		var auditText []string
		e.ok(e.DB.Q().Select(ctx, &auditText, `SELECT action || ' ' || details FROM audit_log`))
		checkNoSecretText("audit_log", strings.Join(auditText, "\n"))
		var eventText []string
		e.ok(e.DB.Q().Select(ctx, &eventText, `SELECT kind || ' ' || COALESCE(old_value, '') || ' ' || COALESCE(new_value, '') FROM events`))
		checkNoSecretText("events", strings.Join(eventText, "\n"))
		var impText []string
		e.ok(e.DB.Q().Select(ctx, &impText, `SELECT source_name || ' ' || place || ' ' || counts || ' ' || note_counts || ' ' || stop_reason FROM imports`))
		checkNoSecretText("imports", strings.Join(impText, "\n"))
		var recText []string
		e.ok(e.DB.Q().Select(ctx, &recText, `SELECT external_id || ' ' || data FROM import_records`))
		checkNoSecretText("import_records", strings.Join(recText, "\n"))
		var noteText []string
		e.ok(e.DB.Q().Select(ctx, &noteText, `SELECT reason || ' ' || external_id || ' ' || detail || ' ' || data FROM import_notes`))
		checkNoSecretText("import_notes", strings.Join(noteText, "\n"))
		checkNoSecretText("logs", logBuf.String())
	})
}

func TestImportSitesKeepSameExternalIDSeparate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		e.RegisterImportSource(&fakeImportSource{
			kind: "site_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
					st.SetProjectID(e.p.ID)
					switch turn.Import.SourceKey {
					case "A":
						created, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "10500", LocalID: "loc-a"})
						if err != nil || !created {
							return errors.New("expected site A item 10500 created")
						}
						created, err = st.PutRecord(ctx, ImportRecordInput{Kind: "link", ExternalID: "20000", State: ImportRecordWaiting})
						if err != nil || !created {
							return errors.New("expected site A waiting link 20000 created")
						}
					case "B":
						created, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "10500", LocalID: "loc-b"})
						if err != nil || !created {
							return errors.New("expected site B item 10500 created separately")
						}
						rec, found, err := st.LookupRecord(ctx, e.p.ID, "item", "10500")
						if err != nil || !found || deref(rec.LocalID) != "loc-b" {
							return errors.New("expected site B lookup to return loc-b")
						}
						resolved, err := st.ResolveRecord(ctx, e.p.ID, "link", "20000", "loc-wrong", nil)
						if err != nil || resolved {
							return errors.New("site B must not resolve site A waiting link")
						}
					case "A2":
						created, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "10500", LocalID: "loc-dup"})
						if err != nil || created {
							return errors.New("expected normalized site A address to match existing record")
						}
						rec, found, err := st.LookupRecord(ctx, e.p.ID, "item", "10500")
						if err != nil || !found || deref(rec.LocalID) != "loc-a" {
							return errors.New("expected site A2 lookup to return loc-a")
						}
						resolved, err := st.ResolveRecord(ctx, e.p.ID, "link", "20000", "loc-link-a", nil)
						if err != nil || !resolved {
							return errors.New("expected normalized site A2 to resolve site A waiting link")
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

		connA := must(e.CreateImportConnection(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: "site_src", Address: "https://SITE-A.EXAMPLE.COM:443/jira/", Token: "tok-a",
		}))(t)
		connB := must(e.CreateImportConnection(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: "site_src", Address: "https://site-b.example.com/jira", Token: "tok-b",
		}))(t)
		connA2 := must(e.CreateImportConnection(ctx, e.owner, e.ws.ID, ImportConnectionInput{
			Kind: "site_src", Address: "https://site-a.example.com/jira", Token: "tok-a2",
		}))(t)

		impA := e.startImport(e.owner, connA.ID, "A", ImportModeImport, nil)
		impB := e.startImport(e.owner, connB.ID, "B", ImportModeImport, nil)
		impA2 := e.startImport(e.owner, connA2.ID, "A2", ImportModeImport, nil)
		if impA.SourceSite != "https://site-a.example.com/jira" || impA2.SourceSite != impA.SourceSite || impB.SourceSite != "https://site-b.example.com/jira" {
			t.Fatalf("unexpected normalized source_site: A=%q B=%q A2=%q", impA.SourceSite, impB.SourceSite, impA2.SourceSite)
		}
		e.ok(e.RunImports(ctx))
		for _, id := range []string{impA.ID, impB.ID, impA2.ID} {
			if got := must(e.ImportRun(ctx, e.owner, id))(t); got.State != ImportStateDone {
				t.Fatalf("expected import %s done, got %+v", id, got)
			}
		}
		if n := e.count(`SELECT COUNT(*) FROM import_records WHERE project_id = ? AND source = 'site_src'`, e.p.ID); n != 3 {
			t.Fatalf("expected 3 records across sites, got %d", n)
		}
		var resolvedLocal *string
		e.ok(e.DB.Q().Get(ctx, &resolvedLocal, `SELECT local_id FROM import_records WHERE project_id = ? AND source = 'site_src' AND site = ? AND kind = 'link' AND external_id = '20000'`, e.p.ID, impA.SourceSite))
		if deref(resolvedLocal) != "loc-link-a" {
			t.Fatalf("expected link 20000 resolved to loc-link-a, got %v", resolvedLocal)
		}
	})
}

func TestImportStopInClaimGapNoError(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		var ranKeys []string
		e.RegisterImportSource(&fakeImportSource{
			kind: "gap_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				ranKeys = append(ranKeys, turn.Import.SourceKey)
				return ImportTurnResult{Outcome: ImportOutcomeDone}
			},
		})
		conn := e.importConn(e.owner, "gap_src", "tok")
		for _, stage := range []string{"taken", "actor", "connection"} {
			t.Run(stage, func(t *testing.T) {
				ranKeys = nil
				impA := e.startImport(e.owner, conn.ID, "A-"+stage, ImportModeImport, nil)
				impB := e.startImport(e.owner, conn.ID, "B-"+stage, ImportModeImport, nil)
				e.onImportStep = func(step, id string) {
					if step == stage && id == impA.ID {
						must(e.StopImport(ctx, e.owner, impA.ID))(t)
					}
				}
				defer func() { e.onImportStep = nil }()
				if err := e.RunImports(ctx); err != nil {
					t.Fatalf("stage %s: unexpected error from RunImports: %v", stage, err)
				}
				gotA := must(e.ImportRun(ctx, e.owner, impA.ID))(t)
				gotB := must(e.ImportRun(ctx, e.owner, impB.ID))(t)
				if gotA.State != ImportStateStopped || gotA.StopReason != ImportStopUser {
					t.Fatalf("stage %s: expected A stopped/user, got %+v", stage, gotA)
				}
				if gotB.State != ImportStateDone || len(ranKeys) != 1 || ranKeys[0] != "B-"+stage {
					t.Fatalf("stage %s: expected only B to run and finish, got state=%s ran=%v", stage, gotB.State, ranKeys)
				}
			})
		}
	})
}

func TestImportTurnLimitExpiresCleanly(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		var (
			step   int
			bRuns  int
			txErrs []error
		)
		e.RegisterImportSource(&fakeImportSource{
			kind: "limit_src",
			run: func(ctx context.Context, turn *ImportTurn) ImportTurnResult {
				if turn.Import.SourceKey == "B" {
					bRuns++
					return ImportTurnResult{Outcome: ImportOutcomeContinue}
				}
				step++
				switch step {
				case 1:
					err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
						st.SetProjectID(e.p.ID)
						if _, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-1", LocalID: "loc-1"}); err != nil {
							return err
						}
						return st.SetPlace(map[string]any{"cursor": "step-1"})
					})
					if err != nil {
						return ImportTurnResult{Outcome: ImportOutcomeFail, Err: err}
					}
					return ImportTurnResult{Outcome: ImportOutcomeContinue}
				case 2:
					// (a) Turn expires while the source waits.
					<-ctx.Done()
					return ImportTurnResult{Outcome: ImportOutcomeFail, Err: ctx.Err()}
				case 3:
					// (b) Turn expires inside ImportTurn.Tx.
					err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
						if _, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-TX-ROLLBACK", LocalID: "nope"}); err != nil {
							return err
						}
						if _, err := st.AddNote(ctx, "tx_note", "A-TX", "should rollback", nil); err != nil {
							return err
						}
						if err := st.SetPlace(map[string]any{"cursor": "uncommitted"}); err != nil {
							return err
						}
						<-ctx.Done()
						_, qErr := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-AFTER-DEADLINE", LocalID: "nope2"})
						txErrs = append(txErrs, qErr)
						if qErr != nil {
							return qErr
						}
						return ctx.Err()
					})
					return ImportTurnResult{Outcome: ImportOutcomeFail, Err: err}
				default:
					err := turn.Tx(ctx, func(q *store.Q, st *ImportTurnState) error {
						dup, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-1", LocalID: "loc-dup"})
						if err != nil || dup {
							return errors.New("expected A-1 preserved without copy")
						}
						created, err := st.PutRecord(ctx, ImportRecordInput{Kind: "item", ExternalID: "A-2", LocalID: "loc-2"})
						if err != nil || !created {
							return errors.New("expected A-2 created")
						}
						return st.SetPlace(map[string]any{"cursor": "done"})
					})
					if err != nil {
						return ImportTurnResult{Outcome: ImportOutcomeFail, Err: err}
					}
					return ImportTurnResult{Outcome: ImportOutcomeDone}
				}
			},
		})

		conn := e.importConn(e.owner, "limit_src", "tok")
		impA := e.startImport(e.owner, conn.ID, "A", ImportModeImport, nil)
		impB := e.startImport(e.owner, conn.ID, "B", ImportModeImport, nil)

		// Turn 1 of A and B run with a generous limit.
		e.importTurnTime = 5 * time.Second
		e.ok(e.RunImports(ctx))
		if bRuns != 1 || string(must(e.ImportRun(ctx, e.owner, impA.ID))(t).Place) != `{"cursor":"step-1"}` {
			t.Fatalf("unexpected state after turn 1: bRuns=%d", bRuns)
		}

		// Case (a): short turn expires while A waits; A stays running and B still gets its turn.
		e.importTurnTime = 150 * time.Millisecond
		e.ok(e.RunImports(ctx))
		gotA := must(e.ImportRun(ctx, e.owner, impA.ID))(t)
		if gotA.State != ImportStateRunning || string(gotA.Place) != `{"cursor":"step-1"}` {
			t.Fatalf("case (a): expected running at step-1, got %+v", gotA)
		}
		if bRuns != 2 {
			t.Fatalf("case (a): expected B to get its turn, bRuns=%d", bRuns)
		}

		// Case (b): short turn expires inside ImportTurn.Tx; nothing uncommitted survives, A stays running, and B gets its turn.
		e.ok(e.RunImports(ctx))
		if len(txErrs) != 1 || txErrs[0] == nil {
			t.Fatalf("case (b): expected post-deadline query error, got %v", txErrs)
		}
		t.Logf("post-deadline query error: %v", txErrs[0])
		gotA = must(e.ImportRun(ctx, e.owner, impA.ID))(t)
		if gotA.State != ImportStateRunning || string(gotA.Place) != `{"cursor":"step-1"}` || len(gotA.NoteCounts) != 0 {
			t.Fatalf("case (b): expected running at step-1 with no notes, got %+v", gotA)
		}
		if e.count(`SELECT COUNT(*) FROM import_records WHERE project_id = ? AND external_id IN ('A-TX-ROLLBACK', 'A-AFTER-DEADLINE')`, e.p.ID) != 0 ||
			e.count(`SELECT COUNT(*) FROM import_notes WHERE import_id = ?`, impA.ID) != 0 {
			t.Fatal("case (b): uncommitted record or note survived expired turn")
		}
		if bRuns != 3 {
			t.Fatalf("case (b): expected B to get its turn, bRuns=%d", bRuns)
		}

		// Next turn resumes cleanly from step-1 without duplicates.
		e.importTurnTime = 5 * time.Second
		must(e.StopImport(ctx, e.owner, impB.ID))(t)
		must(e.RunNextImport(ctx))(t)
		gotA = must(e.ImportRun(ctx, e.owner, impA.ID))(t)
		if gotA.State != ImportStateDone || string(gotA.Place) != `{"cursor":"done"}` {
			t.Fatalf("expected A done after resume, got %+v", gotA)
		}
		if n := e.count(`SELECT COUNT(*) FROM import_records WHERE project_id = ? AND source = 'limit_src'`, e.p.ID); n != 2 {
			t.Fatalf("expected 2 records (A-1, A-2), got %d", n)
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

// The API knows an agent by its own account and MCP by the name of its program. A connection made
// with curl has to serve the program, and what the program starts has to show under the API.
func TestImportOfAnAgentUnderEveryName(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		agent := e.agent(e.owner, "Agent").UserID
		token, _ := e.newKey(agent)
		overAPI := must(e.KeyActor(ctx, token, "api", ""))(t)
		// The first program works under the agent's own name, the second gets one of its own.
		_ = e.as(token, "codex-mcp-client")
		program := e.as(token, "opencode")
		if program.UserID == overAPI.UserID {
			t.Fatal("the program has no name of its own")
		}
		conn := e.importConn(overAPI, ImportSourceJiraCloud, "token")
		if got := must(e.ImportConnectionViews(ctx, program, e.ws.ID))(t); len(got) != 1 || got[0].ID != conn.ID {
			t.Errorf("the program sees %v", got)
		}
		imp := e.startImport(program, conn.ID, "OPS", ImportModeDryRun, nil)
		if got := must(e.ImportRunViews(ctx, overAPI, e.ws.ID))(t); len(got) != 1 || got[0].ID != imp.ID {
			t.Errorf("the API sees %v", got)
		}
		must(e.StopImport(ctx, overAPI, imp.ID))(t)

		other := e.agent(e.owner, "Other")
		if got := must(e.ImportConnectionViews(ctx, other, e.ws.ID))(t); len(got) != 0 {
			t.Errorf("another agent sees %v", got)
		}
		if got := must(e.ImportRunViews(ctx, other, e.ws.ID))(t); len(got) != 0 {
			t.Errorf("another agent sees %v", got)
		}
		e.refused(skip(e.ImportConnection(ctx, other, conn.ID)), "not_found")
		e.refused(skip(e.ResumeImport(ctx, other, imp.ID)), "not_found")
	})
}

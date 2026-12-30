package jobs_test

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/jobs"
	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

type scriptedImportSource struct {
	run func(ctx context.Context, turn *service.ImportTurn) service.ImportTurnResult
}

func (s *scriptedImportSource) Kind() string { return "jobs_fake" }
func (s *scriptedImportSource) RunTurn(ctx context.Context, turn *service.ImportTurn) service.ImportTurnResult {
	return s.run(ctx, turn)
}

func TestImportsLoopRunsWaitsStopsAndResumes(t *testing.T) {
	for _, d := range []store.Dialect{store.SQLite, store.Postgres} {
		t.Run(string(d), func(t *testing.T) {
			if d == store.Postgres {
				t.Skip("synctest cannot wrap network database sockets")
			}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				w := &world{t: t, year: 2028, log: &bytes.Buffer{}}
				w.setUp(d)
				var step atomic.Int32
				w.RegisterImportSource(&scriptedImportSource{
					run: func(ctx context.Context, turn *service.ImportTurn) service.ImportTurnResult {
						switch step.Add(1) {
						case 1:
							return service.ImportTurnResult{Outcome: service.ImportOutcomeWait, RetryAfter: 2 * time.Minute}
						default:
							return service.ImportTurnResult{Outcome: service.ImportOutcomeDone}
						}
					},
				})

				conn, err := w.CreateImportConnection(ctx, w.owner, w.ws, service.ImportConnectionInput{
					Kind: "jobs_fake", Address: "https://source.example.com", Token: "tok",
				})
				w.ok(err)
				imp, err := w.CreateImport(ctx, w.owner, service.CreateImportInput{
					ConnectionID: conn.ID, SourceKey: "PROJ",
				})
				w.ok(err)

				runCtx, cancel := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() {
					defer close(done)
					jobs.RunWithoutLock(runCtx, w.Service)
				}()

				// WakeImports starts turn 1 immediately, moving the import to waiting.
				// Advance fake time in short steps in case SQLite busy_timeout sleeps inside synctest.
				var got service.Import
				for range 10 {
					synctest.Wait()
					got, err = w.ImportRun(ctx, w.owner, imp.ID)
					w.ok(err)
					if got.State == service.ImportStateWaiting {
						break
					}
					time.Sleep(time.Second)
				}
				if got.State != service.ImportStateWaiting {
					cancel()
					<-done
					t.Fatalf("expected waiting after turn 1, got state=%s stop_reason=%s step=%d log=%s", got.State, got.StopReason, step.Load(), w.log.String())
				}

				// Restarting the jobs loop before wait_until leaves it waiting; after 2m it finishes.
				cancel()
				<-done

				runCtx, cancel = context.WithCancel(ctx)
				done = make(chan struct{})
				go func() {
					defer close(done)
					jobs.RunWithoutLock(runCtx, w.Service)
				}()
				time.Sleep(time.Minute)
				synctest.Wait()
				got, err = w.ImportRun(ctx, w.owner, imp.ID)
				w.ok(err)
				if got.State != service.ImportStateWaiting {
					cancel()
					<-done
					t.Fatalf("expected still waiting before wait_until, got state=%s stop_reason=%s step=%d log=%s", got.State, got.StopReason, step.Load(), w.log.String())
				}
				for range 90 {
					time.Sleep(time.Second)
					synctest.Wait()
					got, err = w.ImportRun(ctx, w.owner, imp.ID)
					w.ok(err)
					if got.State == service.ImportStateDone {
						break
					}
				}
				if got.State != service.ImportStateDone {
					cancel()
					<-done
					t.Fatalf("expected done after restart and wait_until, got state=%s stop_reason=%s step=%d log=%s", got.State, got.StopReason, step.Load(), w.log.String())
				}
				afterConn, err := w.ImportConnection(ctx, w.owner, conn.ID)
				w.ok(err)
				if afterConn.HasToken {
					t.Fatal("expected token deleted when import finished")
				}
				cancel()
				<-done
				if strings.Contains(w.log.String(), "level=ERROR") {
					t.Fatal(w.log.String())
				}
			})
		})
	}
}

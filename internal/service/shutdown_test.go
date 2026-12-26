package service

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestPollRunnerStopsWithoutHandoff(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			if e.DB.Dialect != store.SQLite {
				t.Skip("synctest cannot wrap network database sockets")
			}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				f := e.runnerSetup("Box", worksForOwner)
				e.clock = time.Now
				f.pollTimeout = 25 * time.Second
				start := time.Now()

				type pollRes struct {
					out RunnerPollOutput
					err error
				}
				ch := make(chan pollRes, 1)
				go func() {
					out, err := e.PollRunner(ctx, f.ra, RunnerPollInput{
						Instance: "shut-wait", Version: "2.2.0", Platform: "darwin/arm64",
						Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
						Free:     1,
					})
					ch <- pollRes{out, err}
				}()
				synctest.Wait()
				e.Shutdown()
				synctest.Wait()

				res := <-ch
				if res.err != nil {
					t.Fatalf("PollRunner returned error on shutdown: %v", res.err)
				}
				if len(res.out.Jobs) != 0 || len(res.out.Inputs) != 0 || len(res.out.Stop) != 0 || len(res.out.WorktreeActions) != 0 || res.out.Disk != nil {
					t.Fatalf("expected empty poll output on shutdown, got %+v", res.out)
				}
				if !time.Now().Equal(start) {
					t.Fatalf("PollRunner waited %v instead of returning immediately on shutdown", time.Since(start))
				}
			})
		})
	})

	t.Run("paused_preserved_when_waiting", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			if e.DB.Dialect != store.SQLite {
				t.Skip("synctest cannot wrap network database sockets")
			}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				f := e.runnerSetup("Box", worksForOwner)
				must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{Paused: ptr(true), MaxJobs: ptr(int64(3))}))(t)
				e.clock = time.Now
				f.pollTimeout = 25 * time.Second

				type pollRes struct {
					out RunnerPollOutput
					err error
				}
				ch := make(chan pollRes, 1)
				go func() {
					out, err := e.PollRunner(ctx, f.ra, RunnerPollInput{
						Instance: "shut-paused", Version: "2.2.0", Platform: "darwin/arm64",
						Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
						Free:     1,
					})
					ch <- pollRes{out, err}
				}()
				synctest.Wait()
				e.Shutdown()
				synctest.Wait()

				res := <-ch
				if res.err != nil {
					t.Fatalf("PollRunner returned error on shutdown: %v", res.err)
				}
				if !res.out.Paused || res.out.MaxJobs != 3 || len(res.out.Jobs) != 0 {
					t.Fatalf("expected empty paused=true max_jobs=3 output, got %+v", res.out)
				}
			})
		})
	})

	t.Run("race_with_new_job", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			if e.DB.Dialect != store.SQLite {
				t.Skip("synctest cannot wrap network database sockets")
			}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				f := e.runnerSetup("Box", worksForOwner)
				must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{Paused: ptr(true)}))(t)
				e.clock = time.Now
				f.pollTimeout = 25 * time.Second

				type pollRes struct {
					out RunnerPollOutput
					err error
				}
				ch := make(chan pollRes, 1)
				go func() {
					out, err := e.PollRunner(ctx, f.ra, RunnerPollInput{
						Instance: "shut-race", Version: "2.2.0", Platform: "darwin/arm64",
						Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
						Free:     1,
					})
					ch <- pollRes{out, err}
				}()
				synctest.Wait()

				// Queue a job while paused so PollRunner stays asleep in select,
				// then unpause in SQL and fire shutdown + wake together.
				is := e.issue("Queued right at stop", IssueInput{AssigneeID: &f.bot.UserID})
				synctest.Wait()
				e.sql(`UPDATE runners SET paused_at = NULL WHERE id = ?`, f.runner.ID)
				e.Shutdown()
				e.runners.wake(f.runner.ID)
				synctest.Wait()

				res := <-ch
				if res.err != nil || len(res.out.Jobs) != 0 {
					t.Fatalf("expected no job handed out while stopping, got %+v err=%v", res.out, res.err)
				}
				var row struct {
					State    string  `db:"state"`
					HandedAt *int64  `db:"handed_at"`
					KeyID    *string `db:"key_id"`
				}
				if err := e.DB.Q().Get(ctx, &row, `SELECT state, handed_at, key_id FROM agent_jobs WHERE issue_id = ?`, is.ID); err != nil {
					t.Fatal(err)
				}
				if row.State != jobQueued || row.HandedAt != nil || row.KeyID != nil {
					t.Fatalf("job should remain queued and unhanded during shutdown, got %+v", row)
				}
			})
		})
	})

	t.Run("after_shutdown", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			f := e.runnerSetup("Box", worksForOwner)
			is := e.issue("Queued before poll", IssueInput{AssigneeID: &f.bot.UserID})

			e.Shutdown()
			out, err := e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "shut-after", Version: "2.2.0", Platform: "darwin/arm64",
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
				Free:     1,
			})
			if err != nil {
				t.Fatalf("PollRunner after shutdown returned error: %v", err)
			}
			if len(out.Jobs) != 0 || len(out.Inputs) != 0 || len(out.Stop) != 0 || out.Disk != nil {
				t.Fatalf("expected empty output after shutdown, got %+v", out)
			}
			var row struct {
				State    string  `db:"state"`
				HandedAt *int64  `db:"handed_at"`
				KeyID    *string `db:"key_id"`
			}
			if err := e.DB.Q().Get(ctx, &row, `SELECT state, handed_at, key_id FROM agent_jobs WHERE issue_id = ?`, is.ID); err != nil {
				t.Fatal(err)
			}
			if row.State != jobQueued || row.HandedAt != nil || row.KeyID != nil {
				t.Fatalf("job should remain queued and unhanded after shutdown, got %+v", row)
			}
		})
	})
}

func TestPollWakeStopsWithoutClaim(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			if e.DB.Dialect != store.SQLite {
				t.Skip("synctest cannot wrap network database sockets")
			}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				e.clock = time.Now
				e.wakePollTimeout = 25 * time.Second
				alice := e.join("Alice", "member")
				_, _, _, wa := newWakeConnection(t, e, alice, "Client")
				start := time.Now()

				type pollRes struct {
					out WakePollOutput
					err error
				}
				ch := make(chan pollRes, 1)
				go func() {
					out, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "shut-wake"})
					ch <- pollRes{out, err}
				}()
				synctest.Wait()
				e.Shutdown()
				synctest.Wait()

				res := <-ch
				if res.err != nil {
					t.Fatalf("PollWake returned error on shutdown: %v", res.err)
				}
				if len(res.out.Items) != 0 || res.out.Count != 0 || res.out.Replaced {
					t.Fatalf("expected empty wake output on shutdown, got %+v", res.out)
				}
				if !time.Now().Equal(start) {
					t.Fatalf("PollWake waited %v instead of returning immediately on shutdown", time.Since(start))
				}
			})
		})
	})

	t.Run("race_with_new_question", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			if e.DB.Dialect != store.SQLite {
				t.Skip("synctest cannot wrap network database sockets")
			}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				e.clock = time.Now
				e.wakePollTimeout = 25 * time.Second
				alice := e.join("Alice", "member")
				asker := e.agent(alice, "Asker")
				is := e.issue("Stop question", IssueInput{AssigneeID: &asker.UserID})
				_, _, _, wa := newWakeConnection(t, e, alice, "Client")

				// Pre-mark the question woken so PollWake enters select and stays asleep,
				// then clear woken_at in SQL and fire shutdown + mailbox wake together.
				q := must(e.AskQuestion(ctx, asker, is.ID, QuestionInput{Body: "Now?", Options: twoWays, ToUserID: alice.UserID}))(t)
				item := questionMailItem(q.ID, 0)
				e.sql(`INSERT INTO mailbox_items (user_id, item, woken_at) VALUES (?, ?, 1)
					ON CONFLICT (user_id, item) DO UPDATE SET woken_at = 1`, alice.UserID, item)

				type pollRes struct {
					out WakePollOutput
					err error
				}
				ch := make(chan pollRes, 1)
				go func() {
					out, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "shut-race"})
					ch <- pollRes{out, err}
				}()
				synctest.Wait()

				e.sql(`UPDATE mailbox_items SET woken_at = NULL WHERE user_id = ? AND item = ?`, alice.UserID, item)
				e.Shutdown()
				e.mailbox.wake(alice.UserID)
				synctest.Wait()

				res := <-ch
				if res.err != nil || res.out.Count != 0 || len(res.out.Items) != 0 {
					t.Fatalf("expected no wake item claimed while stopping, got %+v err=%v", res.out, res.err)
				}
				var woken *int64
				err := e.DB.Q().Get(ctx, &woken, `SELECT woken_at FROM mailbox_items WHERE user_id = ? AND item = ?`, alice.UserID, item)
				if err != nil && !store.NotFound(err) {
					t.Fatal(err)
				}
				if woken != nil {
					t.Fatalf("expected question not to be marked woken during shutdown, got %d", *woken)
				}
			})
		})
	})

	t.Run("after_shutdown", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			alice := e.join("Alice", "member")
			asker := e.agent(alice, "Asker")
			is := e.issue("Waiting question", IssueInput{AssigneeID: &asker.UserID})
			_, _, _, wa := newWakeConnection(t, e, alice, "Client")
			q := must(e.AskQuestion(ctx, asker, is.ID, QuestionInput{Body: "Later?", Options: twoWays, ToUserID: alice.UserID}))(t)

			e.Shutdown()
			zero := int64(0)
			full := int64(25)
			for _, ws := range []*int64{&zero, &full} {
				out, err := e.PollWake(ctx, wa, WakePollInput{SessionID: "shut-after", WaitSeconds: ws})
				if err != nil {
					t.Fatalf("PollWake (wait=%d) after shutdown returned error: %v", *ws, err)
				}
				if out.Count != 0 || len(out.Items) != 0 {
					t.Fatalf("expected empty wake output after shutdown (wait=%d), got %+v", *ws, out)
				}
			}
			var woken *int64
			err := e.DB.Q().Get(ctx, &woken, `SELECT woken_at FROM mailbox_items WHERE user_id = ? AND item = ?`, alice.UserID, questionMailItem(q.ID, 0))
			if err != nil && !store.NotFound(err) {
				t.Fatal(err)
			}
			if woken != nil {
				t.Fatalf("expected question not to be marked woken after shutdown, got %d", *woken)
			}
		})
	})
}

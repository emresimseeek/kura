package service

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/github/githubtest"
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

	t.Run("git_action_returned_when_stopping", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			if e.DB.Dialect != store.SQLite {
				t.Skip("synctest cannot wrap network database sockets")
			}
			ctx := t.Context()
			fake := githubtest.New()
			e.HTTP = fake.Client()
			f := e.runnerSetup("Box", worksForOwner)
			e.clock = fake.Now
			must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{AgentsFollow: ptr(followAlways)}))(t)

			repo := fake.NewRepo("nova-works/rocket", true)
			app := fake.NewApp("nova-works")
			e.connected(app, app.Install(repo), repo)

			is := e.issue("Git action on stop", IssueInput{AssigneeID: &f.bot.UserID})
			rj := f.handoffOne("inst-setup")
			repo.Branch(rj.Repo.Branch, "main")
			h1 := repo.Commit(rj.Repo.Branch, "bot", "Change")
			must(e.RunnerPullRequest(ctx, f.ra, rj.ID, RunnerPullRequestInput{
				Attempt: rj.Attempt, Branch: rj.Repo.Branch, Head: h1, Title: is.Key + " Git action on stop", Body: "Done",
			}))(t)
			e.ok(e.RunnerEnd(ctx, f.ra, rj.ID, RunnerEndInput{Attempt: rj.Attempt, Outcome: "done"}))
			repo.Commit("main", "alice", "Advance main")
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			e.ok(e.ReadGitRepos(ctx))
			fake.Pass(followDebounce + time.Second)

			var actID string
			if err := e.DB.Q().Get(ctx, &actID, `SELECT id FROM runner_git_actions WHERE runner_id = ? AND state = 'queued'`, f.runner.ID); err != nil {
				t.Fatalf("expected queued git action: %v", err)
			}

			synctest.Test(t, func(t *testing.T) {
				f.pollTimeout = 25 * time.Second
				start := time.Now()
				type pollRes struct {
					out RunnerPollOutput
					err error
				}
				ch := make(chan pollRes, 1)
				go func() {
					out, err := e.PollRunner(ctx, f.ra, RunnerPollInput{
						Instance: "shut-git", Version: "2.2.0", Platform: "darwin/arm64",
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
					t.Fatalf("PollRunner returned error: %v", res.err)
				}
				if !time.Now().Equal(start) {
					t.Fatalf("PollRunner waited %v instead of delivering claimed git action immediately", time.Since(start))
				}
				var state string
				if err := e.DB.Q().Get(ctx, &state, `SELECT state FROM runner_git_actions WHERE id = ?`, actID); err != nil {
					t.Fatal(err)
				}
				if len(res.out.GitActions) == 1 {
					if res.out.GitActions[0].ID != actID || state != "sent" {
						t.Fatalf("unexpected git action delivery: out=%+v state=%q", res.out.GitActions, state)
					}
				} else if len(res.out.GitActions) == 0 {
					t.Fatalf("git action dropped instead of delivered immediately (db state=%q)", state)
				} else {
					t.Fatalf("expected 1 git action, got %+v", res.out.GitActions)
				}
			})
		})
	})

	t.Run("stop_after_worktree_action_claimed", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			fake := githubtest.New()
			baseRT := fake.Client().Transport
			var once sync.Once
			shutdownFired := false
			e.HTTP = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				once.Do(func() {
					shutdownFired = true
					e.Shutdown()
				})
				return baseRT.RoundTrip(req)
			})}

			f := e.runnerSetup("Box", worksForOwner)
			e.clock = fake.Now
			// Leave git_email empty so prepareJobBotEmail runs an HTTP lookup right before handoffJob.
			must(e.SetAgentSetup(ctx, e.owner, f.bot.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", Model: "gpt-5", Effort: "high",
				Instructions: "Follow repository rules.", WorksFor: worksForOwner, MaxMinutes: 60,
				GitName: "Runner Bot", GitEmail: "", Enabled: true,
			}))(t)
			repo := fake.NewRepo("nova-works/rocket", true)
			app := fake.NewApp("nova-works")
			e.connected(app, app.Install(repo), repo)

			is := e.issue("Blocked by shutdown", IssueInput{AssigneeID: &f.bot.UserID})
			now := e.clock().UnixMilli()
			wtID := store.NewID()
			e.sql(`INSERT INTO runner_worktree_actions (id, runner_id, issue_key, branch, commits, action, state, detail, requested_by, created_at, updated_at)
				VALUES (?, ?, ?, 'kura/shut-wt', 1, 'push', 'queued', '', ?, ?, ?)`,
				wtID, f.runner.ID, is.Key, e.owner.UserID, now, now)

			in := RunnerPollInput{
				Instance: "shut-wt", Version: "2.2.0", Platform: "darwin/arm64",
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
				Free:     1,
			}
			_, seq, replaced, err := e.beginPollFull(ctx, f.ra, in, "", "", false)
			if err != nil {
				t.Fatal(err)
			}
			cleanReq := must(e.CleanRunner(ctx, e.owner, f.runner.ID))(t)
			checkReq := must(e.CheckRunner(ctx, e.owner, f.runner.ID))(t)

			out, _, stale, err := e.pollStep(ctx, f.ra, seq, replaced, in, map[string]runningEntry{})
			if !shutdownFired {
				t.Fatal("expected Shutdown to fire inside prepareJobBotEmail")
			}
			if err != nil || stale {
				t.Fatalf("expected non-stale output preserving claimed worktree action, got stale=%v err=%v out=%+v", stale, err, out)
			}
			if len(out.WorktreeActions) != 1 || out.WorktreeActions[0].ID != wtID {
				t.Fatalf("expected claimed worktree action %s in answer, got %+v", wtID, out.WorktreeActions)
			}
			if len(out.Jobs) != 0 {
				t.Fatalf("expected no job handed out after shutdown, got %+v", out.Jobs)
			}
			if out.CheckPrograms || (out.Disk != nil && out.Disk.CleanNow) {
				t.Fatalf("expected unmarked check/clean requests withheld on shutdown, got check=%v disk=%+v", out.CheckPrograms, out.Disk)
			}
			assertPollDBMatchesAnswer(t, ctx, e, f.runner.ID, out)
			var row struct {
				CleanSentSeq   int64  `db:"clean_sent_seq"`
				CleanRequestID string `db:"clean_request_id"`
				CheckSentSeq   int64  `db:"check_sent_seq"`
				CheckRequestID string `db:"check_request_id"`
			}
			if err := e.DB.Q().Get(ctx, &row, `SELECT clean_sent_seq, clean_request_id, check_sent_seq, check_request_id FROM runners WHERE id = ?`, f.runner.ID); err != nil {
				t.Fatal(err)
			}
			if row.CleanSentSeq != 0 || row.CleanRequestID != cleanReq.CleanRequestID || row.CheckSentSeq != 0 || row.CheckRequestID != checkReq.CheckRequestID {
				t.Fatalf("expected clean/check requests to remain unmarked for next poll, got %+v", row)
			}
		})
	})

	t.Run("stop_after_first_job_handed_over", func(t *testing.T) {
		each(t, func(t *testing.T, e *env) {
			ctx := t.Context()
			fake := githubtest.New()
			baseRT := fake.Client().Transport
			var once sync.Once
			shutdownFired := false
			e.HTTP = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				once.Do(func() {
					shutdownFired = true
					e.Shutdown()
				})
				return baseRT.RoundTrip(req)
			})}

			f := e.runnerSetup("Box", worksForOwner)
			e.clock = fake.Now
			must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{MaxJobs: ptr(int64(2))}))(t)
			bot2 := e.runnerAgent(e.owner, "RunnerBot2")
			must(e.SetAgentSetup(ctx, e.owner, bot2.UserID, AgentSetupInput{
				RunnerID: &f.runner.ID, Program: "codex", Model: "gpt-5", Effort: "high",
				Instructions: "Follow repository rules.", WorksFor: worksForOwner, MaxMinutes: 60,
				GitName: "Runner Bot 2", GitEmail: "", Enabled: true,
			}))(t)
			repo := fake.NewRepo("nova-works/rocket", true)
			app := fake.NewApp("nova-works")
			e.connected(app, app.Install(repo), repo)

			// bot1 has git_email set so job1 hands off first; bot2 triggers prepareJobBotEmail HTTP lookup and Shutdown.
			is1 := e.issue("First job before stop", IssueInput{AssigneeID: &f.bot.UserID})
			fake.Pass(time.Second)
			is2 := e.issue("Second job at stop", IssueInput{AssigneeID: &bot2.UserID})

			in := RunnerPollInput{
				Instance: "shut-two-jobs", Version: "2.2.0", Platform: "darwin/arm64",
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
				Free:     2,
			}
			_, seq, replaced, err := e.beginPollFull(ctx, f.ra, in, "", "", false)
			if err != nil {
				t.Fatal(err)
			}
			cleanReq := must(e.CleanRunner(ctx, e.owner, f.runner.ID))(t)
			checkReq := must(e.CheckRunner(ctx, e.owner, f.runner.ID))(t)

			out, _, stale, err := e.pollStep(ctx, f.ra, seq, replaced, in, map[string]runningEntry{})
			if !shutdownFired {
				t.Fatal("expected Shutdown to fire inside prepareJobBotEmail for second job")
			}
			if err != nil || stale {
				t.Fatalf("expected non-stale output preserving first handed job, got stale=%v err=%v out=%+v", stale, err, out)
			}
			if len(out.Jobs) != 1 || out.Jobs[0].Issue.ID != is1.ID {
				t.Fatalf("expected only first job (%s) in answer, got %+v", is1.ID, out.Jobs)
			}
			if out.CheckPrograms || (out.Disk != nil && out.Disk.CleanNow) {
				t.Fatalf("expected unmarked check/clean requests withheld on shutdown, got check=%v disk=%+v", out.CheckPrograms, out.Disk)
			}
			assertPollDBMatchesAnswer(t, ctx, e, f.runner.ID, out)
			var j2 struct {
				State    string  `db:"state"`
				HandedAt *int64  `db:"handed_at"`
				KeyID    *string `db:"key_id"`
			}
			if err := e.DB.Q().Get(ctx, &j2, `SELECT state, handed_at, key_id FROM agent_jobs WHERE issue_id = ?`, is2.ID); err != nil {
				t.Fatal(err)
			}
			if j2.State != jobQueued || j2.HandedAt != nil || j2.KeyID != nil {
				t.Fatalf("expected second job to stay queued and unhanded, got %+v", j2)
			}
			var row struct {
				CleanSentSeq   int64  `db:"clean_sent_seq"`
				CleanRequestID string `db:"clean_request_id"`
				CheckSentSeq   int64  `db:"check_sent_seq"`
				CheckRequestID string `db:"check_request_id"`
			}
			if err := e.DB.Q().Get(ctx, &row, `SELECT clean_sent_seq, clean_request_id, check_sent_seq, check_request_id FROM runners WHERE id = ?`, f.runner.ID); err != nil {
				t.Fatal(err)
			}
			if row.CleanSentSeq != 0 || row.CleanRequestID != cleanReq.CleanRequestID || row.CheckSentSeq != 0 || row.CheckRequestID != checkReq.CheckRequestID {
				t.Fatalf("expected clean/check requests to remain unmarked for next poll, got %+v", row)
			}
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

func assertPollDBMatchesAnswer(t *testing.T, ctx context.Context, e *env, runnerID string, out RunnerPollOutput) {
	t.Helper()
	gotJobs := make(map[string]bool, len(out.Jobs))
	for _, j := range out.Jobs {
		gotJobs[j.ID] = true
	}
	var handed []string
	if err := e.DB.Q().Select(ctx, &handed, `SELECT id FROM agent_jobs WHERE runner_id = ? AND handed_at IS NOT NULL`, runnerID); err != nil {
		t.Fatal(err)
	}
	for _, id := range handed {
		if !gotJobs[id] {
			t.Fatalf("job %s is handed in database but missing from poll answer", id)
		}
	}
	gotWT := make(map[string]bool, len(out.WorktreeActions))
	for _, a := range out.WorktreeActions {
		gotWT[a.ID] = true
	}
	var sentWT []string
	if err := e.DB.Q().Select(ctx, &sentWT, `SELECT id FROM runner_worktree_actions WHERE runner_id = ? AND state = 'sent'`, runnerID); err != nil {
		t.Fatal(err)
	}
	for _, id := range sentWT {
		if !gotWT[id] {
			t.Fatalf("worktree action %s is 'sent' in database but missing from poll answer", id)
		}
	}
	gotGit := make(map[string]bool, len(out.GitActions))
	for _, a := range out.GitActions {
		gotGit[a.ID] = true
	}
	var sentGit []string
	if err := e.DB.Q().Select(ctx, &sentGit, `SELECT id FROM runner_git_actions WHERE runner_id = ? AND state = 'sent'`, runnerID); err != nil {
		t.Fatal(err)
	}
	for _, id := range sentGit {
		if !gotGit[id] {
			t.Fatalf("git action %s is 'sent' in database but missing from poll answer", id)
		}
	}
}

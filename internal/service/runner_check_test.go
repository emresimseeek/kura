package service

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestRunnerCheckPermissionsOnceCooldownAndExpiry(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := e.t.Context()
		f := e.runnerSetup("CheckBox", worksForOwner)
		other := e.join("Other Owner", "member")
		keyActor := Actor{UserID: e.owner.UserID, KeyID: "k1", Scopes: []string{ScopeRead, ScopeWrite}}
		f.pollTimeout = time.Millisecond

		// Only the owner browser session may request a program check.
		for _, bad := range []Actor{keyActor, f.bot} {
			if _, err := e.CheckRunner(ctx, bad, f.runner.ID); err == nil {
				t.Fatalf("expected actor %+v refused for check", bad)
			}
		}
		if _, err := e.CheckRunner(ctx, other, f.runner.ID); err == nil {
			t.Fatal("expected non-owner refused for check")
		}

		// Offline runner refuses check.
		if _, err := e.CheckRunner(ctx, e.owner, f.runner.ID); err == nil {
			t.Fatal("expected offline runner check refused")
		}

		// Older runner poll omitting programs_checked_at leaves it nil.
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)
		afterOld := must(e.Runners(ctx, e.owner))(t)[0]
		if afterOld.ProgramsCheckedAt != nil {
			t.Fatalf("expected nil programs_checked_at for older runner, got %v", *afterOld.ProgramsCheckedAt)
		}

		// Negative programs_checked_at is refused.
		if _, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1, ProgramsCheckedAt: ptr(int64(-1))}); err == nil {
			t.Fatal("expected negative programs_checked_at refused")
		}

		// Reporting programs_checked_at persists even when programs did not change.
		t1 := f.now.UnixMilli()
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance:          "inst-1",
			Free:              1,
			Programs:          map[string]RunnerProgram{"antigravity": {Version: "1.6.4", SignedIn: false}},
			ProgramsCheckedAt: &t1,
		}))(t)
		t2 := t1 + 15_000
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance:          "inst-1",
			Free:              1,
			ProgramsCheckedAt: &t2,
		}))(t)
		afterT2 := must(e.Runners(ctx, e.owner))(t)[0]
		if afterT2.ProgramsCheckedAt == nil || *afterT2.ProgramsCheckedAt != t2 {
			t.Fatalf("expected programs_checked_at=%d, got %v", t2, afterT2.ProgramsCheckedAt)
		}

		// First check succeeds and writes an audit row; second within a minute is refused.
		req := must(e.CheckRunner(ctx, e.owner, f.runner.ID))(t)
		if req.CheckRequestID == "" || req.CheckRequestedAt == nil {
			t.Fatalf("expected check request recorded, got %+v", req)
		}
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'runner.check_requested' AND target_id = ?`, f.runner.ID); n != 1 {
			t.Fatalf("expected 1 audit row for runner.check_requested, got %d", n)
		}
		if _, err := e.CheckRunner(ctx, e.owner, f.runner.ID); err == nil {
			t.Fatal("expected second check within a minute refused")
		}

		// First poll receives check_programs and request ID; second poll does not.
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)
		if !p1.CheckPrograms || p1.CheckRequestID != req.CheckRequestID {
			t.Fatalf("expected check_programs on first poll, got %+v", p1)
		}
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)
		if p2.CheckPrograms || p2.CheckRequestID != "" {
			t.Fatalf("expected check_programs cleared on second poll, got %+v", p2)
		}

		// After 1 minute another check is allowed; if unpolled for 10 min it expires.
		f.now = f.now.Add(61 * time.Second)
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)
		req2 := must(e.CheckRunner(ctx, e.owner, f.runner.ID))(t)
		if req2.CheckRequestID == "" || req2.CheckRequestID == req.CheckRequestID {
			t.Fatalf("expected new check request ID, got %+v", req2)
		}
		f.now = f.now.Add(10 * time.Minute)
		p3 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)
		if p3.CheckPrograms || p3.CheckRequestID != "" {
			t.Fatalf("expected expired check request dropped, got %+v", p3)
		}
	})
}

func TestRunnerCheckWakesPollSynctest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			f := e.runnerSetup("WakeCheck", worksForOwner)
			e.clock = time.Now
			f.pollTimeout = 25 * time.Second

			done := make(chan RunnerPollOutput, 1)
			var wg sync.WaitGroup
			wg.Go(func() {
				res, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-C", Free: 1})
				if err != nil {
					t.Errorf("poll error: %v", err)
				}
				done <- res
			})
			synctest.Wait()
			req := must(e.CheckRunner(ctx, e.owner, f.runner.ID))(t)
			select {
			case res := <-done:
				if !res.CheckPrograms || res.CheckRequestID != req.CheckRequestID {
					t.Fatalf("check wake returned %+v", res)
				}
			case <-time.After(time.Second):
				t.Fatal("check request did not wake waiting poll")
			}
			wg.Wait()
		})
	})
}

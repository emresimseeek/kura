package service

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

func TestRunnerDiskSettingsPermissionsRangesAndClear(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := e.t.Context()
		f := e.runnerSetup("DiskBox", worksForOwner)
		other := e.join("Other Owner", "member")
		keyActor := Actor{UserID: e.owner.UserID, KeyID: "k1", Scopes: []string{ScopeRead, ScopeWrite}}

		// Only the owner as a person (browser session) may change disk settings or ask for cleanup.
		for _, bad := range []Actor{keyActor, f.bot} {
			if _, err := e.UpdateRunner(ctx, bad, f.runner.ID, RunnerInput{
				Disk: &RunnerDiskInput{DiskLimitGB: SetOptInt(30)},
			}); err == nil {
				t.Fatalf("expected actor %+v refused for disk update", bad)
			}
			if _, err := e.CleanRunner(ctx, bad, f.runner.ID); err == nil {
				t.Fatalf("expected actor %+v refused for clean", bad)
			}
		}
		if _, err := e.UpdateRunner(ctx, other, f.runner.ID, RunnerInput{
			Disk: &RunnerDiskInput{DiskLimitGB: SetOptInt(30)},
		}); err == nil {
			t.Fatal("expected non-owner refused for disk update")
		}
		if _, err := e.CleanRunner(ctx, other, f.runner.ID); err == nil {
			t.Fatal("expected non-owner refused for clean")
		}

		// Range validation rejects out-of-range values for all five fields.
		for _, bad := range []*RunnerDiskInput{
			{DiskLimitGB: SetOptInt(0)},
			{DiskLimitGB: SetOptInt(1001)},
			{WorktreeDays: SetOptInt(0)},
			{WorktreeDays: SetOptInt(366)},
			{BuildDiskLimitGB: SetOptInt(-1)},
			{BuildDiskLimitGB: SetOptInt(1001)},
			{BuildCopyHours: SetOptInt(0)},
			{BuildCopyHours: SetOptInt(8761)},
			{MinFreeGB: SetOptInt(0)},
			{MinFreeGB: SetOptInt(501)},
		} {
			if _, err := e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{Disk: bad}); err == nil {
				t.Fatalf("expected range error for %+v", bad)
			}
		}

		// Defaults are returned alongside null overrides before anything is set.
		list := must(e.Runners(ctx, e.owner))(t)
		if len(list) != 1 || list[0].Disk.DiskLimitGB != nil || list[0].Disk.Defaults.DiskLimitGB != 20 ||
			list[0].Disk.Defaults.WorktreeDays != 3 || list[0].Disk.Defaults.BuildDiskLimitGB != 15 ||
			list[0].Disk.Defaults.BuildCopyHours != 24 || list[0].Disk.Defaults.MinFreeGB != 5 {
			t.Fatalf("unexpected default disk state: %+v", list)
		}

		// Setting values persists and shows in UpdateRunner and Runners().
		updated := must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{
			Disk: &RunnerDiskInput{
				DiskLimitGB:      SetOptInt(40),
				WorktreeDays:     SetOptInt(7),
				BuildDiskLimitGB: SetOptInt(25),
				BuildCopyHours:   SetOptInt(48),
				MinFreeGB:        SetOptInt(10),
			},
		}))(t)
		if updated.Disk.DiskLimitGB == nil || *updated.Disk.DiskLimitGB != 40 ||
			updated.Disk.WorktreeDays == nil || *updated.Disk.WorktreeDays != 7 ||
			updated.Disk.BuildDiskLimitGB == nil || *updated.Disk.BuildDiskLimitGB != 25 ||
			updated.Disk.BuildCopyHours == nil || *updated.Disk.BuildCopyHours != 48 ||
			updated.Disk.MinFreeGB == nil || *updated.Disk.MinFreeGB != 10 {
			t.Fatalf("unexpected updated disk settings: %+v", updated.Disk)
		}

		// Explicit null clears back to default without touching omitted fields.
		cleared := must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{
			Disk: &RunnerDiskInput{DiskLimitGB: ClearOptInt()},
		}))(t)
		if cleared.Disk.DiskLimitGB != nil || cleared.Disk.WorktreeDays == nil || *cleared.Disk.WorktreeDays != 7 {
			t.Fatalf("expected only disk_limit_gb cleared, got %+v", cleared.Disk)
		}
		if n := e.count(`SELECT COUNT(*) FROM audit_log WHERE action = 'runner.updated' AND target_id = ?`, f.runner.ID); n < 2 {
			t.Fatalf("expected audit rows for runner disk updates, got %d", n)
		}

		// Split disk telemetry: omitting keeps nil, sending 0 or positive persists, negative fails.
		f.pollTimeout = time.Millisecond
		pollOld := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1, DiskUsedBytes: 100}))(t)
		if pollOld.Disk == nil || pollOld.Disk.DiskLimitGB != nil || pollOld.Disk.WorktreeDays == nil || *pollOld.Disk.WorktreeDays != 7 {
			t.Fatalf("expected poll to always return disk settings, got %+v", pollOld.Disk)
		}
		afterOld := must(e.Runners(ctx, e.owner))(t)[0]
		if afterOld.DiskRunnerBytes != nil || afterOld.DiskBuildBytes != nil || afterOld.DiskFreeBytes != nil || afterOld.DiskTotalBytes != nil {
			t.Fatalf("expected unreported split disk fields nil, got runner=%v build=%v free=%v total=%v",
				afterOld.DiskRunnerBytes, afterOld.DiskBuildBytes, afterOld.DiskFreeBytes, afterOld.DiskTotalBytes)
		}
		if _, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1, DiskRunnerBytes: ptr(int64(-1))}); err == nil {
			t.Fatal("expected negative disk_runner_bytes refused")
		}
		rb, bb, fb, tb := int64(1024), int64(0), int64(5000), int64(10000)
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{
			Instance:        "inst-1",
			Free:            1,
			DiskUsedBytes:   rb + bb,
			DiskRunnerBytes: &rb,
			DiskBuildBytes:  &bb,
			DiskFreeBytes:   &fb,
			DiskTotalBytes:  &tb,
		}))(t)
		afterNew := must(e.Runners(ctx, e.owner))(t)[0]
		if afterNew.DiskRunnerBytes == nil || *afterNew.DiskRunnerBytes != rb || afterNew.DiskBuildBytes == nil || *afterNew.DiskBuildBytes != 0 ||
			afterNew.DiskFreeBytes == nil || *afterNew.DiskFreeBytes != fb || afterNew.DiskTotalBytes == nil || *afterNew.DiskTotalBytes != tb {
			t.Fatalf("unexpected split disk telemetry: %+v", afterNew)
		}
	})
}

func TestRunnerCleanOnceCooldownAndExpiry(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := e.t.Context()
		f := e.runnerSetup("CleanBox", worksForOwner)
		f.pollTimeout = time.Millisecond

		// Offline runner refuses clean.
		if _, err := e.CleanRunner(ctx, e.owner, f.runner.ID); err == nil {
			t.Fatal("expected offline runner clean refused")
		}

		// Bring runner online via poll.
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)

		// First clean succeeds; second within a minute is refused.
		req := must(e.CleanRunner(ctx, e.owner, f.runner.ID))(t)
		if req.Disk.CleanRequestID == "" || req.Disk.CleanRequestedAt == nil {
			t.Fatalf("expected clean request recorded, got %+v", req.Disk)
		}
		if _, err := e.CleanRunner(ctx, e.owner, f.runner.ID); err == nil {
			t.Fatal("expected second clean within a minute refused")
		}

		// First poll receives clean_now and request ID; second poll does not.
		p1 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)
		if p1.Disk == nil || !p1.Disk.CleanNow || p1.Disk.CleanRequestID != req.Disk.CleanRequestID {
			t.Fatalf("expected clean_now on first poll, got %+v", p1.Disk)
		}
		p2 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)
		if p2.Disk == nil || p2.Disk.CleanNow || p2.Disk.CleanRequestID != "" {
			t.Fatalf("expected clean_now cleared on second poll, got %+v", p2.Disk)
		}

		// After 1 minute another clean is allowed; if the runner doesn't poll for 10 min it expires.
		f.now = f.now.Add(61 * time.Second)
		must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)
		req2 := must(e.CleanRunner(ctx, e.owner, f.runner.ID))(t)
		if req2.Disk.CleanRequestID == "" || req2.Disk.CleanRequestID == req.Disk.CleanRequestID {
			t.Fatalf("expected new clean request ID, got %+v", req2.Disk)
		}
		f.now = f.now.Add(10 * time.Minute)
		p3 := must(e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-1", Free: 1}))(t)
		if p3.Disk == nil || p3.Disk.CleanNow || p3.Disk.CleanRequestID != "" {
			t.Fatalf("expected expired clean request dropped, got %+v", p3.Disk)
		}
	})
}

func TestRunnerDiskAndCleanWakePollSynctest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.SQLite {
			t.Skip("synctest cannot wrap network database sockets")
		}
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			f := e.runnerSetup("WakeDisk", worksForOwner)
			e.clock = time.Now
			f.pollTimeout = 25 * time.Second

			// Updating a disk setting wakes a waiting poll immediately.
			done := make(chan RunnerPollOutput, 1)
			var wg sync.WaitGroup
			wg.Go(func() {
				res, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-D", Free: 1})
				if err != nil {
					t.Errorf("poll error: %v", err)
				}
				done <- res
			})
			synctest.Wait()
			must(e.UpdateRunner(ctx, e.owner, f.runner.ID, RunnerInput{
				Disk: &RunnerDiskInput{BuildDiskLimitGB: SetOptInt(30)},
			}))(t)
			select {
			case res := <-done:
				if res.Disk == nil || res.Disk.BuildDiskLimitGB == nil || *res.Disk.BuildDiskLimitGB != 30 {
					t.Fatalf("woken poll returned disk %+v", res.Disk)
				}
			case <-time.After(time.Second):
				t.Fatal("disk update did not wake waiting poll")
			}
			wg.Wait()

			// CleanRunner wakes a waiting poll immediately with clean_now.
			done2 := make(chan RunnerPollOutput, 1)
			wg.Go(func() {
				res, err := e.PollRunner(ctx, f.ra, RunnerPollInput{Instance: "inst-D", Free: 1})
				if err != nil {
					t.Errorf("poll error: %v", err)
				}
				done2 <- res
			})
			synctest.Wait()
			req := must(e.CleanRunner(ctx, e.owner, f.runner.ID))(t)
			select {
			case res := <-done2:
				if res.Disk == nil || !res.Disk.CleanNow || res.Disk.CleanRequestID != req.Disk.CleanRequestID {
					t.Fatalf("clean wake returned disk %+v", res.Disk)
				}
			case <-time.After(time.Second):
				t.Fatal("clean request did not wake waiting poll")
			}
			wg.Wait()
		})
	})
}

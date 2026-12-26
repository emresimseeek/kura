// Package jobs runs scheduled work while the server is up.
package jobs

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

const (
	deliverEvery = 10 * time.Second
	remindEvery  = time.Minute
	cleanEvery   = time.Hour
	guardEvery   = time.Hour
	// Which repository is due stands in the database. This only finds out.
	readEvery  = 10 * time.Second
	watchEvery = time.Hour
)

// Run does due work until ctx ends, and returns when nothing runs any more.
// Mails and webhooks go out at once when something is queued. The upkeep has a
// loop of its own, because a backup can take long, and so have repositories,
// because the other side can be slow.
func Run(ctx context.Context, s *service.Service) {
	var running sync.WaitGroup
	running.Go(func() { deliver(ctx, s) })
	running.Go(func() { upkeep(ctx, s) })
	running.Go(func() { record(ctx, s) })
	running.Go(func() { guard(ctx, s) })
	running.Go(func() { read(ctx, s) })
	running.Go(func() { backfill(ctx, s) })
	running.Wait()
}

// backfill fills search_words from existing documents after an upgrade without
// delaying server startup or the other loops.
func backfill(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(remindEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		done := false
		try(ctx, s, "search words", func(ctx context.Context) error {
			if err := s.BackfillSearchWords(ctx); err != nil {
				return err
			}
			done = true
			return nil
		})
		if done {
			return
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func deliver(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(deliverEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		try(ctx, s, "deliveries", s.DeliverDue)
		select {
		case <-ctx.Done():
		case <-tick.C:
		case <-s.Wake:
		}
	}
}

// record writes what API keys did. It waits a moment after the first call, so
// that many are written together, and sleeps while no key is used.
func record(ctx context.Context, s *service.Service) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.WakeCalls:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(service.CallPause):
		}
		try(ctx, s, "calls of API keys", s.FlushCalls)
	}
}

func upkeep(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(remindEvery)
	defer tick.Stop()
	var cleaned time.Time
	for ctx.Err() == nil {
		// The hour counts from the start of a round. Otherwise the work before the
		// cleaning takes a moment of it, and the cleaning waits for one more round.
		round := time.Now()
		try(ctx, s, "agents", s.MarkIdleAgents)
		try(ctx, s, "quiet agents", func(ctx context.Context) error { return s.MarkQuietAgents(ctx, time.Now()) })
		try(ctx, s, "missing runners", func(ctx context.Context) error { return s.CheckMissingRunners(ctx, time.Now()) })
		try(ctx, s, "talk waiters", func(ctx context.Context) error { return s.SweepTalkWaiters(ctx, time.Now()) })
		try(ctx, s, "due dates", s.RemindDue)
		try(ctx, s, "reminders", func(ctx context.Context) error { return s.TellReminders(ctx, time.Now()) })
		try(ctx, s, "sprints", func(ctx context.Context) error { return s.StartSprints(ctx, time.Now()) })
		try(ctx, s, "finished issues", func(ctx context.Context) error { return s.ArchiveFinished(ctx, time.Now()) })
		try(ctx, s, "planned work", func(ctx context.Context) error { return s.RunPlannedWork(ctx, time.Now()) })
		if round.Sub(cleaned) >= cleanEvery {
			cleaned = round
			try(ctx, s, "cleaning", s.CleanUp)
			try(ctx, s, "backup", s.NightlyBackup)
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// guard looks after the nightly backups from outside, so it also notices one that
// hangs. It waits first: after a start the backup of today is made or read back. For
// the look for a new version this leaves time to switch it off.
func guard(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(guardEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			try(ctx, s, "watching backups", s.WatchBackups)
			try(ctx, s, "looking for a new version", func(ctx context.Context) error { return s.CheckVersion(ctx, time.Now()) })
		}
	}
}

// read looks at the repositories that are due, and at once when there is a message
// or somebody asks.
func read(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(readEvery)
	defer tick.Stop()
	var watched time.Time
	for ctx.Err() == nil {
		if time.Since(watched) >= watchEvery {
			watched = time.Now()
			try(ctx, s, "days of releases", s.DateReleases)
			try(ctx, s, "accounts of repositories", s.WatchGitAccounts)
		}
		try(ctx, s, "repositories", s.ReadGitRepos)
		select {
		case <-ctx.Done():
		case <-tick.C:
		case <-s.WakeGit:
		}
	}
}

// try keeps one broken task from stopping the others or the server. It runs
// again in the next round.
func try(ctx context.Context, s *service.Service, task string, fn func(context.Context) error) {
	defer func() {
		if v := recover(); v != nil {
			s.Log.Error("panic in background work", "task", task, "value", fmt.Sprint(v), "stack", string(debug.Stack()))
		}
	}()
	if ctx.Err() != nil {
		return
	}
	if err := fn(ctx); err != nil && ctx.Err() == nil {
		s.Log.Error("background work failed", "task", task, "err", err)
	}
}

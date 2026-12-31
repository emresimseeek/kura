// Package jobs runs scheduled work while the server is up.
package jobs

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/service"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	deliverEvery = 10 * time.Second
	remindEvery  = time.Minute
	cleanEvery   = time.Hour
	guardEvery   = time.Hour
	// Which repository is due stands in the database. This only finds out.
	readEvery      = 10 * time.Second
	importEvery    = 10 * time.Second
	watchEvery     = time.Hour
	lockRetryEvery = 2 * time.Second
)

type jobsLock interface {
	Lost() <-chan struct{}
	Release()
}

// Run does due work until ctx ends, and returns when nothing runs any more.
// Mails and webhooks go out at once when something is queued. Cleaning and
// backups have a loop of their own, because a backup check can take long, and
// so have repositories, because the other side can be slow.
//
// Recording API key calls runs in every process because calls wait in memory.
// On PostgreSQL the remaining loops run only in the process holding the
// session advisory lock; when that connection breaks or stops, the background
// work ends before the lock is released or retried.
func Run(ctx context.Context, s *service.Service) {
	var running sync.WaitGroup
	running.Go(func() { record(ctx, s) })
	running.Go(func() { s.RunSelfErrorReporter(ctx) })
	if s.DB.Dialect == store.Postgres {
		running.Go(func() {
			runWithLock(ctx, s, func(lctx context.Context) (jobsLock, error) {
				l, err := s.DB.TryJobsLock(lctx)
				if l == nil || err != nil {
					return nil, err
				}
				return l, nil
			}, lockRetryEvery, func(wctx context.Context) { runLeader(wctx, s) })
		})
	} else {
		running.Go(func() { runLeader(ctx, s) })
	}
	running.Wait()
}

func runAll(ctx context.Context, s *service.Service) {
	var running sync.WaitGroup
	running.Go(func() { record(ctx, s) })
	running.Go(func() { runLeader(ctx, s) })
	running.Wait()
}

func runLeader(ctx context.Context, s *service.Service) {
	var running sync.WaitGroup
	running.Go(func() { deliver(ctx, s) })
	running.Go(func() { upkeep(ctx, s) })
	running.Go(func() { maintenance(ctx, s) })
	running.Go(func() { automate(ctx, s) })
	running.Go(func() { guard(ctx, s) })
	running.Go(func() { read(ctx, s) })
	running.Go(func() { runImports(ctx, s) })
	running.Go(func() { backfill(ctx, s) })
	running.Wait()
}

// backfill runs one-off data repairs (joining already-doubled issue_urls and
// filling search_words from existing documents) after startup without delaying
// the server or the other loops.
func backfill(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(remindEvery)
	defer tick.Stop()
	urlsDone, wordsDone := false, false
	for ctx.Err() == nil {
		if !urlsDone {
			try(ctx, s, "issue urls", func(ctx context.Context) error {
				if err := s.DedupeIssueURLs(ctx); err != nil {
					return err
				}
				urlsDone = true
				return nil
			})
		}
		if !wordsDone {
			try(ctx, s, "search words", func(ctx context.Context) error {
				if err := s.BackfillSearchWords(ctx); err != nil {
					return err
				}
				wordsDone = true
				return nil
			})
		}
		if urlsDone && wordsDone {
			return
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func runWithLock(ctx context.Context, s *service.Service, tryLock func(context.Context) (jobsLock, error), retryEvery time.Duration, work func(context.Context)) {
	waiting := false
	for ctx.Err() == nil {
		lock, err := tryLock(ctx)
		if ctx.Err() != nil {
			if lock != nil {
				lock.Release()
			}
			return
		}
		if err != nil {
			s.Log.Warn("could not take the background work lock", "err", err)
		} else if lock != nil {
			waiting = false
			s.Log.Info("running background work")
			runOnceLocked(ctx, lock, work)
			if ctx.Err() != nil {
				return
			}
			s.Log.Warn("lost the background work lock; stopped background work before trying again")
		} else if !waiting {
			waiting = true
			s.Log.Info("another server runs background work; waiting")
		}
		timer := time.NewTimer(retryEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// runOnceLocked runs work until ctx ends, lock is lost, or work returns. It
// waits for work to return before releasing lock.
func runOnceLocked(ctx context.Context, lock jobsLock, work func(context.Context)) {
	workCtx, stopWork := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		work(workCtx)
	}()
	select {
	case <-ctx.Done():
	case <-lock.Lost():
	case <-done:
	}
	stopWork()
	<-done
	lock.Release()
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
	for ctx.Err() == nil {
		try(ctx, s, "agents", s.MarkIdleAgents)
		try(ctx, s, "quiet agents", func(ctx context.Context) error { return s.MarkQuietAgents(ctx, time.Now()) })
		try(ctx, s, "missing runners", func(ctx context.Context) error { return s.CheckMissingRunners(ctx, time.Now()) })
		try(ctx, s, "talk waiters", func(ctx context.Context) error { return s.SweepTalkWaiters(ctx, time.Now()) })
		try(ctx, s, "resolved agent messages", func(ctx context.Context) error { return s.SweepResolvedUndeliveredAgentMessages(ctx, time.Now()) })
		try(ctx, s, "lead watch", func(ctx context.Context) error { return s.SweepLeadWatch(ctx, time.Now()) })
		try(ctx, s, "releases", func(ctx context.Context) error { return s.SweepReleases(ctx, time.Now()) })
		try(ctx, s, "due dates", s.RemindDue)
		try(ctx, s, "reminders", func(ctx context.Context) error { return s.TellReminders(ctx, time.Now()) })
		try(ctx, s, "sprints", func(ctx context.Context) error { return s.StartSprints(ctx, time.Now()) })
		try(ctx, s, "finished issues", func(ctx context.Context) error { return s.ArchiveFinished(ctx, time.Now()) })
		try(ctx, s, "planned work", func(ctx context.Context) error { return s.RunPlannedWork(ctx, time.Now()) })
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// maintenance runs cleaning and nightly backups in order outside upkeep so a
// long backup load never holds up reminders, lead watch, or planned work, and
// cleaning never deletes a file blob while a backup reads it.
func maintenance(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(cleanEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		try(ctx, s, "cleaning", s.CleanUp)
		try(ctx, s, "backup", s.NightlyBackup)
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// automate does the runs of automations at once when a change starts one. It has a loop
// of its own, so that slow mail servers and webhooks do not hold rules back.
func automate(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(deliverEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		try(ctx, s, "due automations", s.QueueDueRules)
		try(ctx, s, "automations", s.RunAutomations)
		select {
		case <-ctx.Done():
		case <-tick.C:
		case <-s.WakeRules:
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
			try(ctx, s, "watching automatic updates", func(ctx context.Context) error { return s.WatchAutoUpdate(ctx, time.Now()) })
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

// runImports sweeps stalled imports and expired tokens, then gives due imports turns.
func runImports(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(importEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		try(ctx, s, "imports", s.RunImports)
		select {
		case <-ctx.Done():
		case <-tick.C:
		case <-s.WakeImports:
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

package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
)

var (
	loadVerbs   = []string{"Check", "Tidy up", "Document", "Measure", "Rename", "Review", "Simplify", "Test", "Upgrade", "Monitor"}
	loadThings  = []string{"the nightly job", "the access log", "the deploy script", "the alert rule", "the staging data", "the backup folder", "the health endpoint", "the build cache", "the queue worker", "the dashboard panel"}
	loadReasons = []string{"after the last incident", "before the next release", "for the on-call notes", "while traffic is low", "as part of the cleanup", "so new people can follow it"}
)

// seedLoad adds plain issues for load checks. The requests are built before the
// workers start, so the same -seed gives the same issues; only their numbers
// depend on which request the server takes first.
func (s *seeder) seedLoad(ctx context.Context, p *seededProject) error {
	rng := rand.New(rand.NewPCG(s.o.seed, 0x6c6f6164))
	pick := func(list []string) string { return list[rng.IntN(len(list))] }
	typeID, err := p.issueType("task")
	if err != nil {
		return err
	}
	var statuses []string
	for _, key := range []string{"backlog", "todo", "progress", "review", "done"} {
		id, err := p.status(key)
		if err != nil {
			return err
		}
		statuses = append(statuses, id)
	}
	priorities := []string{"none", "low", "medium", "high", "urgent"}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan object)
	var wg sync.WaitGroup
	var once sync.Once
	var failed error
	for range s.o.concurrency {
		wg.Go(func() {
			for in := range jobs {
				if ctx.Err() != nil {
					continue
				}
				if err := s.admin.do(ctx, "POST", "/projects/"+p.detail.ID+"/issues", in, nil); err != nil {
					once.Do(func() { failed = err; cancel() })
				}
			}
		})
	}
	for n := range s.o.extra {
		if ctx.Err() != nil {
			break
		}
		in := object{
			"title":   fmt.Sprintf("%s %s %s (#%d)", pick(loadVerbs), pick(loadThings), pick(loadReasons), n+1),
			"type_id": typeID, "status_id": pick(statuses), "priority": pick(priorities),
		}
		if rng.IntN(3) > 0 {
			in["assignee_id"] = s.ids[pick(s.people)]
		}
		if rng.IntN(4) == 0 {
			in["due_date"] = s.date(rng.IntN(60) - 20)
		}
		jobs <- in
	}
	close(jobs)
	wg.Wait()
	if failed != nil {
		return failed
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	s.logf("load: %d plain issues in %s", s.o.extra, p.key)
	return nil
}

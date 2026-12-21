// Package jobs runs scheduled work while the server is up.
package jobs

import (
	"context"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

const pollEvery = 10 * time.Second

// Run does due work until ctx ends: at once when something is queued, and
// otherwise at a steady pace for retries and reminders.
func Run(ctx context.Context, s *service.Service) {
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		if err := s.RunDue(ctx); err != nil && ctx.Err() == nil {
			s.Log.Error("background work failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.Wake:
		}
	}
}

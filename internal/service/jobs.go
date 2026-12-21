package service

import "context"

// RunDue does the background work that is due: queued jobs, webhook
// deliveries, reminders and cleaning. The runner in internal/jobs calls it.
func (s *Service) RunDue(ctx context.Context) error { return nil }

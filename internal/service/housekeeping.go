package service

import (
	"context"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// What a project does by itself when that is turned on. docs/api.md, "Projects", has the
// rules.

// What happens when the last open child of an issue is finished.
const (
	parentOff    = "off"
	parentTell   = "tell"
	parentFinish = "finish"
)

// archiveTimes are the days after which a project can archive finished issues. 0 is off.
var archiveTimes = []int64{0, 7, 14, 30, 90}

// followSprints keeps who turned on that sprints begin by themselves. was is how it was
// before.
func (p *Project) followSprints(a Actor, was bool) {
	switch {
	case !p.SprintsAuto:
		p.SprintsAutoBy = nil
	case !was:
		p.SprintsAutoBy = &a.UserID
	}
}

// childFinished looks at the parent of an issue that was just finished, after everything
// else that follows from that. The project is locked.
func (s *Service) childFinished(ctx context.Context, q *store.Q, a Actor, p Project, child Issue) error {
	return nil
}

// ArchiveFinished archives the issues that were finished long enough ago by the given
// time, in the projects that want that.
func (s *Service) ArchiveFinished(ctx context.Context, now time.Time) error { return nil }

// StartSprints begins the sprints whose first day has come by the given time, in the
// projects that want that.
func (s *Service) StartSprints(ctx context.Context, now time.Time) error { return nil }

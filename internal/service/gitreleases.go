package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/github"
)

// Releases of a repository. weighRelease, matchRelease and settleRelease decide.

// readReleases is the part of a round that is about releases and tags.
func (s *Service) readReleases(ctx context.Context, v *gitVisit) error { return nil }

// takeDraftMessage is called when a message is about a release. It counts only for
// drafts, for the case that GitHub does not show them to somebody who may only read:
// weighRelease decides with listed false. gone says that the message is about a
// deletion. Everything else is left to the next round.
func (s *Service) takeDraftMessage(ctx context.Context, repoID string, r github.Release, gone bool) error {
	return nil
}

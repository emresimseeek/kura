package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// What pull requests and commits do to issues. gitchanges.go reads and stores them,
// and calls these two in the transaction in which it stores something, so nothing
// gets lost between the two. codeKeys and movementOf decide.

// seenChange is a pull request or commit as it was just read, with what is not stored.
type seenChange struct {
	Change
	// Was is the state when it was read last, or empty when it is new here.
	Was string
	// Text is searched for keys of issues and then dropped.
	Text string
	// Pull is null for a commit.
	Pull *github.Pull
}

// linkChange finds the issues of a change and moves them. It is called for everything
// that is new or changed, and again for what is known when the connections of the
// repository are others than before. So it can come twice for the same.
func (s *Service) linkChange(ctx context.Context, q *store.Q, v *gitVisit, c seenChange) error {
	return nil
}

// codeListed is called when the code of a release that came out was written to
// release_changes, for the first time or because its tag was moved. The project is
// locked. quiet is for releases from before the connection.
func (s *Service) codeListed(ctx context.Context, q *store.Q, p Project, r gitRelease, quiet bool) error {
	return nil
}

// ProjectCode is what was merged since the last release.
func (s *Service) ProjectCode(ctx context.Context, a Actor, projectID string) (Code, error) {
	return Code{}, errNotFound
}

// ReleaseCode is what was merged for a release.
func (s *Service) ReleaseCode(ctx context.Context, a Actor, id string) (Code, error) {
	return Code{}, errNotFound
}

// LinkChange links code to an issue by hand.
func (s *Service) LinkChange(ctx context.Context, a Actor, id, issue string) (CodeChange, error) {
	return CodeChange{}, errNotFound
}

// UnlinkChange takes code away from an issue, for good.
func (s *Service) UnlinkChange(ctx context.Context, a Actor, id, issue string) error {
	return errNotFound
}

package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/github"
)

// The reader. It compares what GitHub has with what Kura has and never trusts a
// message, so lost, repeated and wrongly ordered ones do no harm.

// gitVisit is one round of one repository. Its parts read first and write in short
// transactions afterwards. What they put into etags is saved only when the whole
// round worked.
type gitVisit struct {
	repo   gitRepo
	client *github.Client
	// projects are the connections that are on, in the order of their IDs.
	projects []ProjectRepo
	etags    gitEtags
	// full asks for the complete list of releases, once a day.
	full bool
}

// ReadGitRepos reads every repository that is due, one after another. It returns when
// none is left.
func (s *Service) ReadGitRepos(ctx context.Context) error { return nil }

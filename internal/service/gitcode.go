package service

import "context"

// Pull requests, commits and what they say about issues. codeKeys, before, lastFinal
// and movementOf decide.

// readCode is the part of a round that is about pull requests, the branch and build
// results. It runs after readReleases, whose tags divide the commits.
func (s *Service) readCode(ctx context.Context, v *gitVisit) error { return nil }

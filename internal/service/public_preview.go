package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

// A preview is what visitors would get if a public switch were on, read before
// somebody turns it. It runs the code of the public routes, so that the two
// cannot differ, and it is only for those who may turn that switch.

// maySwitchPublic refuses everybody but a signed-in human. What a visitor can
// read is never decided by an agent or a key.
func maySwitchPublic(a Actor) error {
	if err := a.Person(); err != nil {
		return err
	}
	if a.Kind != "human" {
		return errForbidden
	}
	return nil
}

func (s *Service) previewWiki(ctx context.Context, q *store.Q, a Actor, spaceID string) (PublicSpace, error) {
	sp, err := s.space(ctx, q, a, spaceID, canManage)
	if err != nil {
		return PublicSpace{}, err
	}
	if err := maySwitchPublic(a); err != nil {
		return PublicSpace{}, err
	}
	return PublicSpace{ID: sp.ID, WorkspaceID: sp.WorkspaceID, ProjectID: sp.ProjectID, Name: sp.Name, preview: true}, nil
}

// PreviewPublicPages is PublicSpacePages for a wiki that may still be off.
func (s *Service) PreviewPublicPages(ctx context.Context, a Actor, spaceID string) (PublicPageTree, error) {
	q := s.DB.Q()
	sp, err := s.previewWiki(ctx, q, a, spaceID)
	if err != nil {
		return PublicPageTree{Items: []PublicPageNode{}}, err
	}
	return publicPageTree(ctx, q, sp)
}

// PreviewPublicPage is PublicSpacePage for a wiki that may still be off. The
// addresses in the answer are those of the public routes, which answer only
// while the switch is on.
func (s *Service) PreviewPublicPage(ctx context.Context, a Actor, spaceID, pageID string) (PublicPage, error) {
	q := s.DB.Q()
	sp, err := s.previewWiki(ctx, q, a, spaceID)
	if err != nil {
		return PublicPage{}, err
	}
	pub, _, err := s.publicPageOf(ctx, q, sp, pageID)
	return pub, err
}

// PreviewPublicReleases is PublicReleases for a project whose release notes may
// still be private.
func (s *Service) PreviewPublicReleases(ctx context.Context, a Actor, projectID string, limit, offset int) (PublicReleaseList, error) {
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, projectID, canManage)
	if err == nil {
		err = maySwitchPublic(a)
	}
	if err != nil {
		return PublicReleaseList{Items: []PublicRelease{}}, err
	}
	p := acc.Project
	return s.publicReleaseList(ctx, q, PublicReleaseProject{ID: p.ID, WorkspaceID: p.WorkspaceID, Key: p.Key, Name: p.Name, Icon: p.Icon, preview: true}, limit, offset)
}

package service

import "context"

// Visit notes that a person is at the web app now. Only the report for that person uses it.
func (s *Service) Visit(ctx context.Context, a Actor, workspaceID string) error {
	if err := a.Person(); err != nil {
		return err
	}
	if _, err := s.workspaceRole(ctx, s.DB.Q(), a, workspaceID, canRead); err != nil {
		return err
	}
	return errUnfinished
}

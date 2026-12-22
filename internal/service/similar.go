package service

import (
	"context"
)

// SimilarIssue is an open issue that may say the same as a new one.
type SimilarIssue struct {
	ID       string `db:"id" json:"id"`
	Key      string `db:"key" json:"key"`
	Title    string `db:"title" json:"title"`
	StatusID string `db:"status_id" json:"status_id"`
}

// SimilarIssues returns up to three open issues of a project whose title is close to
// this one. It is a hint and never refuses anything.
func (s *Service) SimilarIssues(ctx context.Context, a Actor, projectID, title string) ([]SimilarIssue, error) {
	if _, err := s.anyProject(ctx, s.DB.Q(), a, projectID, canRead); err != nil {
		return nil, err
	}
	// Nothing is compared yet.
	return []SimilarIssue{}, nil
}

// CloseDuplicate links an issue to another one that says the same, and finishes the
// duplicate in the same step. kind is duplicates when ref is the duplicate, or
// duplicated_by. Neither the rules before done nor missing dates stand in the way.
func (s *Service) CloseDuplicate(ctx context.Context, a Actor, ref, kind, target string) (IssueLink, error) {
	if !oneOf(kind, "duplicates", "duplicated_by") {
		return IssueLink{}, invalid("Only a duplicate can be closed with its link")
	}
	if _, _, err := s.issue(ctx, s.DB.Q(), a, ref, canRead); err != nil {
		return IssueLink{}, err
	}
	return IssueLink{}, errNotReady
}

package service

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/refs"
	"github.com/emresimseeek/kura/internal/store"
)

// newMentions returns the users named in after but not in before.
func newMentions(before, after string) []string {
	known := refs.Parse(before).UserIDs
	return slices.DeleteFunc(refs.Parse(after).UserIDs, func(id string) bool { return slices.Contains(known, id) })
}

// linkPages links an issue to the pages that its text started to mention, and
// drops links to pages it no longer mentions. The new text must be saved
// already. Comments use it too.
func (s *Service) linkPages(ctx context.Context, q *store.Q, a Actor, workspaceID, issueID, before, after string) error {
	old, now := refs.Parse(before).PageIDs, refs.Parse(after).PageIDs
	for _, id := range now {
		if slices.Contains(old, id) {
			continue
		}
		_, sp, err := s.page(ctx, q, a, id, canRead)
		if errors.Is(err, errNotFound) || (err == nil && sp.WorkspaceID != workspaceID) {
			continue
		}
		if err != nil {
			return err
		}
		if err := linkPageIssue(ctx, q, id, issueID, "mention"); err != nil {
			return err
		}
	}
	for _, id := range old {
		if !slices.Contains(now, id) {
			if err := unlinkMention(ctx, q, id, issueID); err != nil {
				return err
			}
		}
	}
	return nil
}

// linkPageIssue keeps an existing link, whatever its origin.
func linkPageIssue(ctx context.Context, q *store.Q, pageID, issueID, origin string) error {
	return q.Exec(ctx, `INSERT INTO page_issues (page_id, issue_id, origin, created_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		pageID, issueID, origin, store.Now())
}

// unlinkMention removes the link that a mention made, unless the page or the
// issue still mentions the other one. Page saves use it as well.
func unlinkMention(ctx context.Context, q *store.Q, pageID, issueID string) error {
	var bodies []string
	if err := q.Select(ctx, &bodies, `SELECT body FROM pages WHERE id = ?`, pageID); err != nil {
		return err
	}
	is, err := loadIssue(ctx, q, issueID)
	if err != nil {
		return err
	}
	if slices.Contains(refs.Parse(strings.Join(bodies, "\n\n")).IssueKeys, is.Key) {
		return nil
	}
	texts := []string{is.Description}
	if err := q.Select(ctx, &texts, `SELECT body FROM comments WHERE issue_id = ?`, issueID); err != nil {
		return err
	}
	for _, t := range texts {
		if slices.Contains(refs.Parse(t).PageIDs, pageID) {
			return nil
		}
	}
	return q.Exec(ctx, `DELETE FROM page_issues WHERE page_id = ? AND issue_id = ? AND origin = 'mention'`, pageID, issueID)
}

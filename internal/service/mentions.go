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
// already. Files that were uploaded for the text move to the issue. Comments
// use it too.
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
	return s.claimFiles(ctx, q, a, container{WorkspaceID: workspaceID, IssueID: &issueID}, after)
}

// linkPageIssue keeps an existing link, whatever its origin.
func linkPageIssue(ctx context.Context, q *store.Q, pageID, issueID, origin string) error {
	return q.Exec(ctx, `INSERT INTO page_issues (page_id, issue_id, origin, created_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		pageID, issueID, origin, store.Now())
}

// unlinkMention removes the link that a mention made, unless the page or the
// issue still mentions the other one. Page saves use it as well.
func unlinkMention(ctx context.Context, q *store.Q, pageID, issueID string) error {
	var page struct {
		Kind        string `db:"kind"`
		Body        string `db:"body"`
		WorkspaceID string `db:"workspace_id"`
	}
	if err := q.Get(ctx, &page, `SELECT `+pageKindSQL+`, pg.body, sp.workspace_id FROM pages pg JOIN spaces sp ON sp.id = pg.space_id WHERE pg.id = ?`, pageID); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if page.Kind != pageKindHTML {
		// The page may still use a former key.
		var keys []string
		const numbers = ` JOIN (SELECT project_id, number FROM issues WHERE id = ? UNION SELECT project_id, number FROM issue_keys WHERE issue_id = ?) n`
		if err := q.Select(ctx, &keys, `SELECT p.key || '-' || n.number FROM projects p`+numbers+` ON n.project_id = p.id WHERE p.workspace_id = ?
			UNION SELECT k.key || '-' || n.number FROM project_keys k`+numbers+` ON n.project_id = k.project_id WHERE k.workspace_id = ?`,
			issueID, issueID, page.WorkspaceID, issueID, issueID, page.WorkspaceID); err != nil {
			return err
		}
		// Reading a long text takes a while, so first see whether it can match.
		named := func(key string) bool { return strings.Contains(page.Body, key) }
		if slices.ContainsFunc(keys, named) {
			for _, key := range refs.Parse(page.Body).IssueKeys {
				if slices.Contains(keys, key) {
					return nil
				}
			}
		}
	}
	var texts []string
	if err := q.Select(ctx, &texts, `SELECT description FROM issues WHERE id = ? UNION ALL SELECT body FROM comments WHERE issue_id = ?`, issueID, issueID); err != nil {
		return err
	}
	for _, t := range texts {
		if strings.Contains(t, pageID) && slices.Contains(refs.Parse(t).PageIDs, pageID) {
			return nil
		}
	}
	return q.Exec(ctx, `DELETE FROM page_issues WHERE page_id = ? AND issue_id = ? AND origin = 'mention'`, pageID, issueID)
}

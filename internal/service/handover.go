package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

// HandoverInput is a new handover note.
type HandoverInput struct {
	Done     string `json:"done,omitempty" doc:"What is finished and how it was checked"`
	NotDone  string `json:"not_done,omitempty"`
	Location string `json:"location,omitempty" doc:"Branch, pull request and files"`
	WatchOut string `json:"watch_out,omitempty"`
}

// addHandover stores a note of the caller. Earlier ones stay.
func addHandover(ctx context.Context, q *store.Q, a Actor, p Project, issueID string, in HandoverInput) (Event, error) {
	h := Handover{ID: store.NewID(), IssueID: issueID, AuthorID: &a.UserID,
		Done: cleanAgentText(a, in.Done), NotDone: cleanAgentText(a, in.NotDone),
		Location: cleanAgentText(a, in.Location), WatchOut: cleanAgentText(a, in.WatchOut), CreatedAt: store.Now(),
		Outside: a.outsideConfined()}
	if err := h.check(); err != nil {
		return Event{}, err
	}
	return issueEvent(p, issueID, "issue.updated").changed("handover", nil, nil), insertHandover(ctx, q, h)
}

// Handovers lists the handover notes of an issue, newest first.
func (s *Service) Handovers(ctx context.Context, a Actor, ref string) ([]Handover, error) {
	q := s.DB.Q()
	is, _, err := s.issue(ctx, q, a, ref, canRead)
	if err != nil {
		return nil, err
	}
	out := []Handover{}
	err = q.Select(ctx, &out, `SELECT `+handoverColumns+` FROM handovers WHERE issue_id = ? ORDER BY id DESC`, is.ID)
	return out, err
}

// handsOverFromOutside reports whether the note that a job of the agent on the issue starts
// with was written by a confined job of somebody else. Its receiver is confined as one that
// is handed a comment of such a job. An agent's own note confines no more than its own
// comment does, which never comes back to it.
func handsOverFromOutside(ctx context.Context, q *store.Q, issueID, agentID string) (bool, error) {
	var h Handover
	err := q.Get(ctx, &h, `SELECT `+handoverColumns+` FROM handovers WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, issueID)
	if store.NotFound(err) {
		return false, nil
	}
	if err != nil || !h.Outside {
		return false, err
	}
	same, err := sameAgent(ctx, q, deref(h.AuthorID), agentID)
	return !same, err
}

// Around returns how the texts around an issue begin, by ID: the descriptions
// of the open issues that block it, and the pages linked to it. It has only
// what the caller can read, and up to length characters of each.
func (s *Service) Around(ctx context.Context, a Actor, ref string, length int) (blockers, pages map[string]string, err error) {
	q := s.DB.Q()
	is, _, err := s.issue(ctx, q, a, ref, canRead)
	if err != nil {
		return nil, nil, err
	}
	links, err := s.issueLinks(ctx, q, a, is.ID)
	if err != nil {
		return nil, nil, err
	}
	linked, err := s.issuePages(ctx, q, a, is.ID)
	if err != nil {
		return nil, nil, err
	}
	var issueIDs, pageIDs []string
	for _, l := range links {
		if l.Open() {
			issueIDs = append(issueIDs, l.Issue.ID)
		}
	}
	for _, p := range linked {
		pageIDs = append(pageIDs, p.ID)
	}
	if blockers, err = passages(ctx, q, "issues", "description", issueIDs, length); err != nil {
		return nil, nil, err
	}
	pages, err = pagePassages(ctx, q, pageIDs, length)
	return blockers, pages, err
}

func pagePassages(ctx context.Context, q *store.Q, ids []string, length int) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	f := filter{args: []any{length}}
	f.in("pg.id", ids)
	var found []struct {
		ID   string `db:"id"`
		Kind string `db:"kind"`
		Text string `db:"text"`
	}
	err := q.Select(ctx, &found, `SELECT pg.id, `+pageKindSQL+`, CASE WHEN EXISTS (SELECT 1 FROM html_pages hp WHERE hp.page_id = pg.id) THEN pg.body ELSE substr(pg.body, 1, CAST(? AS INTEGER)) END AS text FROM pages pg WHERE `+f.String(), f.args...)
	for _, p := range found {
		if p.Kind == pageKindHTML {
			text := []rune(HTMLText(p.Text))
			if length > 0 && len(text) > length {
				text = text[:length]
			}
			out[p.ID] = string(text)
		} else {
			out[p.ID] = p.Text
		}
	}
	return out, err
}

// Open reports whether the link is to an issue that blocks and is not done.
func (l IssueLink) Open() bool { return l.Kind == "blocked_by" && l.Issue.ResolvedAt == nil }

func passages(ctx context.Context, q *store.Q, table, column string, ids []string, length int) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	f := filter{args: []any{length}}
	f.in("id", ids)
	var found []struct {
		ID   string `db:"id"`
		Text string `db:"text"`
	}
	err := q.Select(ctx, &found, "SELECT id, substr("+column+", 1, CAST(? AS INTEGER)) AS text FROM "+table+" WHERE "+f.String(), f.args...)
	for _, p := range found {
		out[p.ID] = p.Text
	}
	return out, err
}

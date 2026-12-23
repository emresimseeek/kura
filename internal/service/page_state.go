package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

// What people say about a page: that they read it and it is right, or that another page
// took its place. docs/api.md, "Wiki", has the rules.

// Confirmation says who called a page right.
type Confirmation struct {
	By       *string `json:"by" doc:"Null when the account is gone"`
	At       int64   `json:"at"`
	Revision int64   `json:"revision" doc:"The version that was read"`
	Changed  bool    `json:"changed" doc:"Whether the title or text changed since. Ticked boxes do not count"`
}

// Replacement is the page to read instead. Both are null when the caller cannot read it.
type Replacement struct {
	ID    *string `json:"id"`
	Title *string `json:"title"`
}

// pageStates fills what nodes say about being confirmed and replaced, for the eyes of the
// caller. Every answer with pages goes through it.
func (s *Service) pageStates(ctx context.Context, q *store.Q, a Actor, nodes ...*PageNode) error {
	return nil
}

func nodesOf(pages []PageNode) []*PageNode {
	out := make([]*PageNode, len(pages))
	for i := range pages {
		out[i] = &pages[i]
	}
	return out
}

// ConfirmPage says that the version is right. It is refused when it is not the present one.
func (s *Service) ConfirmPage(ctx context.Context, a Actor, id string, revision int64) (PageDetail, error) {
	return PageDetail{}, errUnfinished
}

// UnconfirmPage takes the confirmation back, whoever gave it.
func (s *Service) UnconfirmPage(ctx context.Context, a Actor, id string) error {
	return errUnfinished
}

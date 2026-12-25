package mcp

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

// brain registers the agent brain tools. Call only for an active job key.
func (t *toolset) brain() {
	type readIn struct {
		NoteID string `json:"note_id" jsonschema:"ID of a note or core page in your brain"`
	}
	add(t, "brain_read", reads, "Read one note (or core page) from your brain (common part or current job project only).",
		func(ctx context.Context, c *call, in readIn) (any, error) {
			return c.s.BrainRead(ctx, c.a, in.NoteID)
		})

	type searchIn struct {
		Query string `json:"query" jsonschema:"words to look for"`
		Scope string `json:"scope,omitempty" jsonschema:"common, project, or empty for both"`
		Limit int    `json:"limit,omitempty" jsonschema:"default 10, max 30"`
	}
	add(t, "brain_search", reads, "Search notes in your brain (common part and current job project only).",
		func(ctx context.Context, c *call, in searchIn) (any, error) {
			hits, err := c.s.BrainSearch(ctx, c.a, service.BrainSearchInput{Query: in.Query, Scope: in.Scope, Limit: in.Limit})
			if err != nil {
				return nil, err
			}
			return map[string]any{"hits": hits}, nil
		})

	type changeIn struct {
		Action  string  `json:"action" jsonschema:"add, update, remove, or core"`
		Scope   string  `json:"scope" jsonschema:"common or project"`
		Issue   string  `json:"issue" jsonschema:"issue key or ID that taught this"`
		Reason  string  `json:"reason" jsonschema:"short reason why this holds and would save time"`
		NoteID  string  `json:"note_id,omitempty" jsonschema:"required for update and remove"`
		Title   *string `json:"title,omitempty" jsonschema:"required for add, optional for update"`
		Body    *string `json:"body,omitempty" jsonschema:"note text (max 8 KB) or full core text"`
		OldText string  `json:"old_text,omitempty" jsonschema:"exact text in the core to replace or remove"`
		NewText string  `json:"new_text,omitempty" jsonschema:"replacement text or new rule line to append to the core"`
	}
	add(t, "brain_change", changes, "Save lasting non-secret knowledge in your brain (at most 3 changes per job). Core limits: 4 KB common, 6 KB project (including note list). Notes max 8 KB. Pinned rules cannot be changed. Changes from jobs involving text from outside wait for owner approval.",
		func(ctx context.Context, c *call, in changeIn) (any, error) {
			return c.s.BrainChange(ctx, c.a, service.BrainChangeInput{
				Action: in.Action, Scope: in.Scope, Issue: in.Issue, Reason: in.Reason,
				NoteID: in.NoteID, Title: in.Title, Body: in.Body, OldText: in.OldText, NewText: in.NewText,
			})
		})
}

package service

import (
	"context"
	"slices"
	"sync/atomic"

	"github.com/emresimseeek/kura/internal/store"
)

// Taking back what a person changed last. docs/api.md, "Issues", has the rules.

// undoFields are the fields that can be taken back.
var undoFields = []string{"status_id", "priority", "assignee_id", "sprint_id", "start_date", "due_date", "label_ids", "archived_at"}

// userAction is one request of a signed-in person. All that it changes on issues has its
// ID in the history, also what Kura did because of it.
type userAction struct {
	id string
	// saved is set once something is stored that can be taken back.
	saved atomic.Bool
}

type userActionKey struct{}

// WithAction prepares a context for a request whose changes can be taken back.
func WithAction(ctx context.Context) context.Context {
	return context.WithValue(ctx, userActionKey{}, &userAction{id: store.NewID()})
}

// withoutAction is for changes that cannot be taken back, such as those of Undo itself.
func withoutAction(ctx context.Context) context.Context {
	return context.WithValue(ctx, userActionKey{}, (*userAction)(nil))
}

// ActionID is what Undo needs to take the changes of a request back, or empty when it
// made none that can be.
func ActionID(ctx context.Context) string {
	if act, _ := ctx.Value(userActionKey{}).(*userAction); act != nil && act.saved.Load() {
		return act.id
	}
	return ""
}

// actionOf is the action ID for an entry of the history, or nil.
func actionOf(ctx context.Context, q *store.Q, e Event) *string {
	act, _ := ctx.Value(userActionKey{}).(*userAction)
	if act == nil || !e.CanUndo {
		return nil
	}
	q.AfterCommit(func() { act.saved.Store(true) })
	return &act.id
}

// canUndo marks what can be taken back among the changes of one issue. A sprint that
// closes, a status that is deleted or a move to another project change issues too, but
// that is more than Undo could take back, so they do not call it.
func canUndo(events []Event) {
	for i, e := range events {
		events[i].CanUndo = e.Kind == "issue.updated" && slices.Contains(undoFields, e.Field)
	}
}

type UndoInput struct {
	ActionIDs []string `json:"action_ids" minItems:"1" maxItems:"20" doc:"What the header Kura-Change of the answers said"`
}

// Undone is what became of an attempt to take changes back.
type Undone struct {
	Changed []UndoneIssue `json:"changed"`
	Skipped []UndoSkipped `json:"skipped"`
}

type UndoneIssue struct {
	ID     string   `json:"id"`
	Key    string   `json:"key"`
	Fields []string `json:"fields"`
}

// UndoSkipped is a field that stays as it is.
type UndoSkipped struct {
	// ID and Key are empty for an issue that the caller can no longer see.
	ID     string `json:"id"`
	Key    string `json:"key"`
	Field  string `json:"field"`
	Reason string `json:"reason" enum:"changed,gone,begun,repeated,no_access" doc:"Changed again since, what it was is gone, an agent has begun, the next one of a series is there, or no longer allowed"`
	// By is who changed it since.
	By *string `json:"by"`
}

// Undo takes back what the caller changed under these IDs, as far as nobody changed it
// again.
func (s *Service) Undo(ctx context.Context, a Actor, in UndoInput) (Undone, error) {
	if err := a.Person(); err != nil {
		return Undone{}, err
	}
	return Undone{}, errUnfinished
}

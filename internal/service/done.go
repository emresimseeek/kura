package service

import (
	"context"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
)

// What a standard can ask for before an issue is finished. All are off at first and hold
// only while standards do.
const (
	// DoneChecked wants a section in the description that says how the work was checked.
	DoneChecked = "checked"
	// DoneBoxes wants every box of the description ticked.
	DoneBoxes = "boxes"
	// DoneCode wants merged code whose build did not fail, in a project with a repository.
	DoneCode = "code"
	// DoneOther wants somebody else than the agent that did the work.
	DoneOther = "other"
)

var doneOrder = []string{DoneChecked, DoneBoxes, DoneCode, DoneOther}

// doneRules checks a list of rules and puts it into one order.
func doneRules(names []string) ([]string, error) {
	for _, name := range names {
		if !slices.Contains(doneOrder, name) {
			return nil, invalid("Unknown rule " + name)
		}
	}
	return slices.DeleteFunc(slices.Clone(doneOrder), func(name string) bool { return !slices.Contains(names, name) }), nil
}

// errDoneUnmet refuses to finish an issue. Each gap has the kind done.
func errDoneUnmet(message string, gaps []StandardMissing) error {
	return &Error{Status: 422, Code: "done_unmet", Message: message, Missing: gaps}
}

// meetDone checks what the standard asks for before an issue is finished. reason is why a
// person goes on without it, which goes into the history. A key cannot do that.
func (s *Service) meetDone(ctx context.Context, q *store.Q, a Actor, p Project, before, is Issue, reason *string) error {
	// Nothing is checked yet.
	return nil
}

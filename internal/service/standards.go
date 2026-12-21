package service

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"

	"github.com/emresimseeek/kura/internal/store"
)

// StandardMissing is one thing that a standard asks for and a text or issue
// lacks. Name is the heading of a section, or a field as requests name it:
// assignee_id, or field:ID for a custom field.
type StandardMissing struct {
	Kind string `json:"kind" enum:"section,field"`
	Name string `json:"name"`
	// Label is the name in words, and Guidance the text of the standard below the
	// heading. Both are for messages and only known where something is refused.
	Label    string `json:"-"`
	Guidance string `json:"-"`
}

// StandardGaps is stored as a JSON list, or as null when nothing is missing, so
// that incomplete rows can be found by the column alone.
type StandardGaps []StandardMissing

func (g *StandardGaps) Scan(value any) error {
	*g = nil
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		return json.Unmarshal([]byte(v), g)
	case []byte:
		return json.Unmarshal(v, g)
	}
	return fmt.Errorf("a list of gaps cannot be read from %T", value)
}

func (g StandardGaps) Value() (driver.Value, error) {
	if len(g) == 0 {
		return nil, nil
	}
	return toJSON([]StandardMissing(g)), nil
}

// MarshalJSON writes an empty list instead of null.
func (g StandardGaps) MarshalJSON() ([]byte, error) {
	return json.Marshal(orEmpty([]StandardMissing(g)))
}

// standardsOnSQL says whether standards are checked in project p.
const standardsOnSQL = `(p.standards = 'on' OR (p.standards = 'inherit' AND EXISTS (SELECT 1 FROM workspaces sw WHERE sw.id = p.workspace_id AND sw.standards_enabled)))`

// typeKey is how a workspace standard and the issue types of projects are
// matched. Names without a letter or digit are compared as they are.
func typeKey(name string) string { return firstNonEmpty(store.Normalize(name), name) }

// addDefaultStandards gives a new workspace its standards. Nothing is checked
// until someone turns them on.
func addDefaultStandards(ctx context.Context, q *store.Q, workspaceID string) error {
	now := store.Now()
	for _, d := range defaultStandards {
		if err := q.Insert(ctx, "issue_standards", "id, workspace_id, type_name, type_key, body, required_sections, required_fields, created_at, updated_at",
			store.NewID(), workspaceID, d.typeName, typeKey(d.typeName), d.body, toJSON(orEmpty(d.sections)), toJSON(orEmpty(d.fields)), now, now); err != nil {
			return err
		}
	}
	return nil
}

var defaultStandards = []struct {
	typeName, body   string
	sections, fields []string
}{
	{typeName: "Epic", sections: []string{"Goal", "Scope", "Done when"}, body: `## Goal

What will be possible when this is finished, and for whom?

## Scope

- What is part of it?

## Not included

- What is left out on purpose?

## Done when

- [ ] A result that anyone can check
`},
	{typeName: "Story", sections: []string{"Need", "Acceptance criteria"}, body: `## Need

Who needs what, and why?

## How it should work

Describe it step by step, as the person using it sees it.

## Acceptance criteria

- [ ] One thing that must be true when this is done
`},
	{typeName: "Task", sections: []string{"What to do", "Done when"}, body: `## What to do

The result that is needed, and why.

## Notes

Links, limits and decisions that help.

## Done when

- [ ] A result that anyone can check
`},
	{typeName: "Bug", sections: []string{"What happens", "What should happen", "Steps to reproduce"}, fields: []string{"priority"}, body: `## What happens

Describe the problem and paste the error message.

## What should happen

What did you expect instead?

## Steps to reproduce

1. Start where anyone can start
2. Name every click and input

## Environment

Version, browser or device.
`},
}

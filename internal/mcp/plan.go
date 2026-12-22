package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

// planned is one more task of a create_task call. The schema of the tool says little about
// it, so that it stays small, and entry checks the inputs instead.
type planned struct {
	Ref       string   `json:"ref"`
	Parent    *string  `json:"parent"`
	BlockedBy []string `json:"blocked_by"`
	Title     *string  `json:"title"`
	PageID    *string  `json:"page_id"`
	taskFields
}

// madeTask is a task of a plan in the answer.
type madeTask struct {
	Ref     string `json:"ref,omitempty"`
	Key     string `json:"key"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Missing []gap  `json:"missing,omitempty"`
}

type madePlan struct {
	AlreadyCreated bool       `json:"already_created,omitempty"`
	Tasks          []madeTask `json:"tasks"`
	Next           string     `json:"next,omitempty"`
}

// createPlan makes main and the entries together. The service hears of names that mean
// nothing here too, so that one answer has all that is wrong.
func (c *call) createPlan(ctx context.Context, p service.Project, main service.IssueInput, wrong error, entries []map[string]any) (any, error) {
	in := service.IssuePlanInput{Issue: main}
	var err error
	if in.Problem, err = problemOf(wrong); err != nil {
		return nil, err
	}
	for _, raw := range entries {
		e, err := c.planned(ctx, p, raw)
		if err != nil {
			return nil, err
		}
		in.Plan = append(in.Plan, e)
	}
	made, err := c.s.CreateIssuePlan(ctx, c.a, p.ID, in)
	if err != nil {
		return nil, err
	}
	out, short := madePlan{AlreadyCreated: made.AlreadyCreated}, false
	for _, is := range made.Issues {
		t := madeTask{Ref: is.Ref, Key: is.Key, Title: is.Title}
		if i := slices.IndexFunc(p.Statuses, func(s service.Status) bool { return s.ID == is.StatusID }); i >= 0 {
			t.Status = p.Statuses[i].Name
		}
		if t.Missing, err = c.gaps(ctx, p.ID, is.StandardMissing); err != nil {
			return nil, err
		}
		short = short || len(t.Missing) > 0
		out.Tasks = append(out.Tasks, t)
	}
	if made.AlreadyCreated {
		out.Next = "The same call made these before, so nothing is new. Go on with them."
	}
	if short {
		out.Next = strings.TrimSpace(out.Next + " Add what missing names with update_task, a section as a heading in description with your own text below it.")
	}
	return out, nil
}

// planned reads one entry. What is wrong with it goes along as its problem.
func (c *call) planned(ctx context.Context, p service.Project, raw map[string]any) (service.PlannedIssue, error) {
	e, problems := readEntry(raw)
	in, err := c.input(ctx, p, e.taskFields)
	problem, err := problemOf(err)
	if err != nil {
		return service.PlannedIssue{}, err
	}
	if problem != "" {
		problems = append(problems, problem)
	}
	in.Title, in.PageID = e.Title, e.PageID
	return service.PlannedIssue{IssueInput: in, Ref: e.Ref, Parent: e.Parent, BlockedBy: e.BlockedBy, Problem: strings.Join(problems, ". ")}, nil
}

// problemOf is the message of a refusal. Other failures come back.
func problemOf(err error) (string, error) {
	if err == nil {
		return "", nil
	}
	status, _, message := service.StatusOf(err)
	if status >= http.StatusInternalServerError {
		return "", err
	}
	return strings.TrimRight(message, "."), nil
}

// readEntry reads the inputs of an entry one by one, to name each that is unknown or of
// another kind.
func readEntry(raw map[string]any) (e planned, problems []string) {
	for _, name := range slices.Sorted(maps.Keys(raw)) {
		one, err := json.Marshal(map[string]any{name: raw[name]})
		if err != nil {
			problems = append(problems, name+" cannot be read")
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(one))
		dec.DisallowUnknownFields()
		next := e
		err = dec.Decode(&next)
		if _, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			problems = append(problems, name+" must be "+kindOf(name))
		} else if err != nil {
			problems = append(problems, "There is no input "+name)
		} else {
			e = next
		}
	}
	return e, problems
}

func kindOf(input string) string {
	switch input {
	case "labels", "releases", "blocked_by":
		return "a list of texts"
	case "estimate":
		return "a number"
	case "custom_fields":
		return "an object"
	}
	return "a text"
}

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
		t, err := c.madeTask(ctx, p, is.Key, is.Title, is.StatusID, is.StandardMissing)
		if err != nil {
			return nil, err
		}
		t.Ref = is.Ref
		short = short || len(t.Missing) > 0
		out.Tasks = append(out.Tasks, t)
	}
	if made.AlreadyCreated {
		out.Next = "The same call made these before, so nothing is new. Go on with them."
	}
	if short {
		out.Next = strings.TrimSpace(out.Next + addMissing)
	}
	return out, nil
}

// addMissing says what to do about several new tasks that are not complete.
const addMissing = " Add what missing names with update_task, a section as a heading in description with your own text below it."

func (c *call) madeTask(ctx context.Context, p service.Project, key, title, statusID string, missing []service.StandardMissing) (madeTask, error) {
	t := madeTask{Key: key, Title: title}
	if i := slices.IndexFunc(p.Statuses, func(s service.Status) bool { return s.ID == statusID }); i >= 0 {
		t.Status = p.Statuses[i].Name
	}
	var err error
	t.Missing, err = c.gaps(ctx, p.ID, missing)
	return t, err
}

// taskTemplate finds a template for issues of the project by name or ID.
func (c *call) taskTemplate(ctx context.Context, p service.Project, ref string) (string, error) {
	all, err := c.s.IssueTemplates(ctx, c.a, p.ID)
	if err != nil {
		return "", err
	}
	t, err := pick("task template", ref, all, func(t service.IssueTemplate) (string, []string) { return t.ID, []string{t.Name} })
	return t.ID, err
}

// fromTemplate adds what a template brought to the answer about the new task.
func (c *call) fromTemplate(ctx context.Context, p service.Project, out *saved, made service.NewIssue) error {
	if out.LeftOut = made.LeftOut; len(made.LeftOut) > 0 {
		out.Next = strings.TrimSpace(out.Next + " What left_out names stood in the template, but is gone or no longer allowed. See whether something has to take its place.")
	}
	if len(made.SubIssues) == 0 {
		return nil
	}
	keys := make([]string, len(made.SubIssues))
	for i, is := range made.SubIssues {
		keys[i] = is.Key
	}
	// They are there by now, so without this look they are still named.
	list, _ := c.s.Issues(ctx, c.a, p.WorkspaceID, service.IssueFilter{ProjectID: []string{p.ID}, Key: keys})
	short := false
	for _, sub := range made.SubIssues {
		var missing []service.StandardMissing
		if i := slices.IndexFunc(list.Items, func(is service.Issue) bool { return is.ID == sub.ID }); i >= 0 {
			missing = list.Items[i].StandardMissing
		}
		t, err := c.madeTask(ctx, p, sub.Key, sub.Title, sub.StatusID, missing)
		if err != nil {
			return err
		}
		short = short || len(t.Missing) > 0
		out.Subtasks = append(out.Subtasks, t)
	}
	if short {
		out.Next = strings.TrimSpace(out.Next + addMissing)
	}
	return nil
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
			problems = append(problems, "There is no input "+service.QuoteName(name))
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

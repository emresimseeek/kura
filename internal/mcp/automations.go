package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

// howAutomations describes the parts of a rule. It comes with the list instead of standing
// in the definition of the tool, which every session pays for.
const howAutomations = `rule {name, enabled?, trigger, condition?, actions, after_rules? (also after changes by rules), max_per_hour?, revision?}; to change one, only what changes.
trigger {on, by?: people|agents, author?: login|name[bot]}. on: issue.created, issue.changed {field?, from?: [], to?: []} (status_id, priority, assignee_id, label_ids, ... or field:ID|NAME), issue.resolved, issue.reopened, comment.created, issue.overdue, pull.merged, pull.failed (checks red), pull.opened (author? e.g. dependabot[bot]; same-repo only, no condition, once per PR), release.released, schedule {every: 1d|2w|1w:mon,thu, time?: HH:MM, date?}.
condition: issue list query keys (status_id, category, type_id, priority, label_id, assignee_id, reporter_id, sprint_id, release_id, parent_id, blocked, ready, standard, agent_state, due_date, start_date, due_from, due_to, q, field.ID|NAME, field_from.ID|NAME, field_to.ID|NAME, field_empty.ID|NAME; ! excludes), e.g. {"category": "todo", "label_id": "bug", "priority": "!low"}; judged when it runs.
actions, in order, all or none: {do: set, status_id?, type_id?, priority?, assignee_id?, sprint_id?, add_label_ids?, remove_label_ids?, due_in_days?}, {do: comment, text}, {do: create_issue, title, description?, child?: true, and the fields of set}, {do: link, kind: blocks|blocked_by|relates|duplicates|duplicated_by, issue_id}, {do: notify, to: [person|assignee|reporter|managers], text}, {do: start_agent, agent_id: NAME|assignee, text?}.
Names work wherever an ID is asked for. {{key}}, {{date}} in texts, {{title}} in titles. A schedule with a condition acts on each match; without one, and release.released, only create_issue and notify.
It acts with the rights of whoever changed it last. Call save_automation with try first: it tells what the rule would have done in the last 7 days.`

// automation finds a rule by ID or name.
func (c *call) automation(ctx context.Context, projectID, ref string) (service.Automation, error) {
	all, err := c.s.Automations(ctx, c.a, projectID)
	if err != nil {
		return service.Automation{}, err
	}
	return pick("automation", ref, all, func(r service.Automation) (string, []string) { return r.ID, []string{r.Name} })
}

// ruleOf reads a rule and refuses names that it does not have, which would otherwise do
// nothing without a word.
func ruleOf(raw map[string]any) (out service.AutomationInput, err error) {
	text, err := json.Marshal(raw)
	if err != nil {
		return out, err
	}
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&out); err != nil {
		why := strings.TrimPrefix(err.Error(), "json: ")
		if wrong := (*json.UnmarshalTypeError)(nil); errors.As(err, &wrong) {
			why = wrong.Field + " cannot be a " + wrong.Value
		}
		return out, refuse("rule: " + why + ". list_automations says how it is written")
	}
	return out, nil
}

func automationError(err error) error {
	if err == nil {
		return nil
	}
	status, code, msg := service.StatusOf(err)
	if code != "invalid" || strings.Contains(msg, "list_automations") {
		return err
	}
	return &service.Error{Status: status, Code: code, Message: strings.TrimRight(msg, ".") + ". list_automations says how it is written"}
}

func (t *toolset) automations() {
	type list struct {
		inProject
		Automation string `json:"automation,omitempty"`
	}
	add(t, "list_automations", reads, "Project rules; how to write one.",
		func(ctx context.Context, c *call, in list) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			if in.Automation == "" {
				all, err := c.s.Automations(ctx, c.a, p.ID)
				return map[string]any{"automations": all, "how": howAutomations}, err
			}
			r, err := c.automation(ctx, p.ID, in.Automation)
			if err != nil {
				return nil, err
			}
			runs, err := c.s.AutomationRuns(ctx, c.a, p.ID, r.ID, "", "", 20)
			return map[string]any{"automation": r, "runs": runs}, err
		})

	type save struct {
		inProject
		Automation string         `json:"automation,omitempty" jsonschema:"name/ID; absent creates"`
		Rule       map[string]any `json:"rule,omitempty"`
		Try        bool           `json:"try,omitempty" jsonschema:"changes nothing"`
	}
	add(t, "save_automation", changes, "Create/change/try a rule; see list_automations.",
		func(ctx context.Context, c *call, in save) (any, error) {
			p, err := c.project(ctx, in.Project, in.Workspace)
			if err != nil {
				return nil, err
			}
			rule, err := ruleOf(in.Rule)
			if err != nil {
				return nil, err
			}
			id := ""
			if in.Automation != "" {
				r, err := c.automation(ctx, p.ID, in.Automation)
				if err != nil {
					return nil, err
				}
				id = r.ID
			}
			var out any
			switch {
			case in.Try:
				out, err = c.s.TryAutomation(ctx, c.a, p.ID, id, rule)
			case id == "":
				out, err = c.s.CreateAutomation(ctx, c.a, p.ID, rule)
			default:
				out, err = c.s.UpdateAutomation(ctx, c.a, p.ID, id, rule)
			}
			return out, automationError(err)
		})
}

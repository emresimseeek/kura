package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/service"
)

// fromJira marks what a Jira says. Its names, and the texts built from them, were written there
// by others.
const fromJira = "jira"

// What an answer lists at most. It says what it left out.
const (
	mostJiraLines = 30
	mostJiraKeys  = 50
	mostJiraRuns  = 10
)

type jiraIn struct {
	Do         string         `json:"do" jsonschema:"check|start|stop|resume|progress|report"`
	Import     string         `json:"import,omitempty"`
	JiraKey    string         `json:"jira_key,omitempty" jsonschema:"empty lists them"`
	Connection string         `json:"connection,omitempty" jsonschema:"if several"`
	Mapping    map[string]any `json:"mapping,omitempty" jsonschema:"target_key, types, statuses, priorities"`
	Workspace  string         `json:"workspace,omitempty"`
}

type jiraRun struct {
	From      string            `json:"from"`
	Import    string            `json:"import"`
	Mode      string            `json:"mode"`
	State     string            `json:"state"`
	Jira      string            `json:"jira_project"`
	TargetKey string            `json:"target_key,omitempty"`
	Progress  map[string]string `json:"progress,omitempty"`
	WaitUntil string            `json:"wait_until,omitempty"`
	Stopped   string            `json:"stop_reason,omitempty"`
	Result    *jiraCheck        `json:"result,omitempty"`
	Next      string            `json:"next,omitempty"`
}

// jiraCheck is what a dry run found, short.
type jiraCheck struct {
	Ready      bool             `json:"ready"`
	Counts     map[string]int64 `json:"counts"`
	Types      []named          `json:"types"`
	Statuses   []named          `json:"statuses"`
	Added      []string         `json:"added_statuses,omitempty"`
	Priorities []string         `json:"priorities,omitempty"`
	Points     []string         `json:"points_fields,omitempty"`
	Starts     []string         `json:"start_date_fields,omitempty"`
	People     int              `json:"people"`
	Refused    []string         `json:"refused,omitempty"`
	LeftOut    []string         `json:"left_out,omitempty"`
	Warnings   []string         `json:"warnings,omitempty"`
	Cut        []string         `json:"cut,omitempty"`
}

type jiraReport struct {
	From        string   `json:"from"`
	Import      string   `json:"import"`
	State       string   `json:"state"`
	TargetKey   string   `json:"target_key"`
	SecondRun   bool     `json:"second_run,omitempty"`
	Rows        []string `json:"rows"`
	Differences []string `json:"differences,omitempty"`
	Restricted  []string `json:"restricted_keys,omitempty"`
	Incomplete  int      `json:"incomplete_tasks,omitempty"`
	Withheld    bool     `json:"credit_withheld,omitempty"`
	Cut         []string `json:"cut,omitempty"`
}

func (t *toolset) jiraImport() {
	add(t, "jira_import", changes, "Move a Jira project here: check (dry run), progress, start, stop, resume, report. Takes no token.",
		func(ctx context.Context, c *call, in jiraIn) (any, error) {
			return c.jiraDo(ctx, in)
		})
}

func (c *call) jiraDo(ctx context.Context, in jiraIn) (any, error) {
	switch in.Do {
	case "check":
		return c.jiraCheck(ctx, in)
	case "progress":
		if in.Import == "" {
			return c.jiraRuns(ctx, in.Workspace)
		}
	case "start", "stop", "resume", "report":
		if in.Import == "" {
			return nil, refuse(in.Do + " needs import, the ID that check or start gave. do progress without it lists yours")
		}
	default:
		return nil, refuse("do is one of check, start, stop, resume, progress, report")
	}
	switch in.Do {
	case "start":
		var start service.JiraStartInput
		if err := jiraMapping(in.Mapping, &start); err != nil {
			return nil, err
		}
		run, err := c.s.StartImport(ctx, c.a, in.Import, start)
		if err != nil {
			// The new token goes to the connection of the run that was to be started.
			return nil, c.jiraError(err, c.jiraConnectionOf(ctx, in.Import))
		}
		return c.jiraView(run), nil
	case "stop":
		if _, err := c.s.StopImport(ctx, c.a, in.Import); err != nil {
			return nil, err
		}
	case "resume":
		if _, err := c.s.ResumeImport(ctx, c.a, in.Import); err != nil {
			return nil, c.jiraError(err, c.jiraConnectionOf(ctx, in.Import))
		}
	case "report":
		return c.jiraReport(ctx, in.Import)
	}
	run, err := c.s.ImportRunView(ctx, c.a, in.Import)
	if err != nil {
		return nil, err
	}
	return c.jiraView(run), nil
}

// jiraMapping reads the choices and refuses names that it does not have, which would otherwise
// do nothing without a word.
func jiraMapping(raw map[string]any, into any) error {
	if len(raw) == 0 {
		return nil
	}
	text, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		why := strings.TrimPrefix(err.Error(), "json: ")
		if wrong := (*json.UnmarshalTypeError)(nil); errors.As(err, &wrong) {
			why = wrong.Field + " cannot be a " + wrong.Value
		}
		return refuse("mapping: " + why + ". It takes target_key, types {id: epic|standard|subtask}, statuses {id: backlog|todo|in_progress|done}, " +
			"priorities {name: none|low|medium|high|urgent}, points_field, start_date_field, include_history")
	}
	return nil
}

func (c *call) jiraCheck(ctx context.Context, in jiraIn) (any, error) {
	w, err := c.workspace(ctx, in.Workspace)
	if err != nil {
		return nil, err
	}
	conn, err := c.jiraConnection(ctx, w, in.Connection)
	if err != nil {
		return nil, err
	}
	key := strings.ToUpper(strings.TrimSpace(in.JiraKey))
	if key == "" {
		all, err := c.s.ImportSourceProjects(ctx, c.a, conn.ID)
		if err != nil {
			return nil, c.jiraError(err, conn.ID)
		}
		lines := make([]string, len(all))
		for i, p := range all {
			lines[i] = p.Key + " · " + shortTitle(p.Name)
			if !p.KeyValid {
				lines[i] += " (needs another target_key, such as " + p.SuggestedKey + ")"
			}
		}
		var cut []string
		lines = jiraCut(&cut, "projects", lines, mostJiraKeys)
		answer := map[string]any{"from": fromJira, "projects": lines, "next": "check with jira_key"}
		if len(cut) > 0 {
			answer["cut"] = cut
		}
		return answer, nil
	}
	input := service.ImportCheckInput{SourceKey: key}
	if len(in.Mapping) > 0 {
		input.Mapping = &service.JiraMappingInput{}
		if err := jiraMapping(in.Mapping, input.Mapping); err != nil {
			return nil, err
		}
	}
	run, err := c.s.StartImportCheck(ctx, c.a, conn.ID, input)
	if err != nil {
		return nil, c.jiraError(err, conn.ID)
	}
	return c.jiraView(run), nil
}

// jiraConnection finds the connection to check with: the one that is named, or else the only one,
// or the only one that still has its token.
func (c *call) jiraConnection(ctx context.Context, w service.Workspace, ref string) (service.ImportConnection, error) {
	var none service.ImportConnection
	all, err := c.s.ImportConnectionViews(ctx, c.a, w.ID)
	if err != nil {
		return none, err
	}
	if len(all) == 0 {
		return none, refuse(c.howToConnect(w))
	}
	found := all
	if ref = strings.TrimSpace(ref); ref != "" {
		found = slices.DeleteFunc(slices.Clone(all), func(x service.ImportConnection) bool {
			return x.ID != ref && !strings.EqualFold(strings.TrimRight(x.Address, "/"), strings.TrimRight(ref, "/"))
		})
	}
	if len(found) > 1 {
		if with := slices.DeleteFunc(slices.Clone(found), func(x service.ImportConnection) bool { return !x.HasToken }); len(with) == 1 {
			found = with
		}
	}
	if len(found) == 1 {
		return found[0], nil
	}
	list := make([]string, 0, len(all))
	for _, x := range all[:min(len(all), mostJiraRuns)] {
		list = append(list, x.ID+" "+service.QuoteName(x.Address))
	}
	return none, refuse("Name one of your connections in connection: " + strings.Join(list, ", "))
}

// jiraConnectionOf is the connection of a run, for the call that gives it a new token.
func (c *call) jiraConnectionOf(ctx context.Context, importID string) string {
	run, err := c.s.ImportRunView(ctx, c.a, importID)
	if err != nil {
		return ""
	}
	return deref(run.ConnectionID)
}

// The token is read from a file, so that it stands neither in the talk of the agent nor in the
// list of processes.
func (c *call) apiWithToken(method, path, fields string) string {
	return fmt.Sprintf(`jq -n --rawfile t jira-token.txt '{%s}' | curl -sS --fail-with-body -X %s -H "Authorization: Bearer $KURA_API_KEY" `+
		`-H "Content-Type: application/json" --data-binary @- %s/api/v1%s`, fields, method, strings.TrimRight(c.s.Cfg.BaseURL, "/"), path)
}

func (c *call) howToConnect(w service.Workspace) string {
	return "You have no connection to a Jira in this workspace, and this tool takes no token. Never ask for one in a chat. " +
		"A person moves a project on " + strings.TrimRight(c.s.Cfg.BaseURL, "/") + "/settings/w/" + w.Slug + "/transfer/jira. " +
		"For this tool, make the connection with your key, the token being in a file (self-hosted: kind jira_server, without account): " +
		c.apiWithToken(http.MethodPost, "/workspaces/"+w.ID+"/import-connections",
			`kind:"jira_cloud",address:"https://NAME.atlassian.net",account:"EMAIL",token:$t`) +
		" . Then call check again"
}

// sendToken is the call that gives a connection a new token.
func (c *call) sendToken(connectionID string) string {
	return c.apiWithToken(http.MethodPut, "/import-connections/"+connectionID+"/token", `token:$t`)
}

// jiraError adds to a refusal the call that helps. connectionID is empty where none is known.
func (c *call) jiraError(err error, connectionID string) error {
	e, ok := errors.AsType[*service.Error](err)
	if !ok || e.Code != "import_token_missing" || connectionID == "" {
		return err
	}
	return &service.Error{Status: e.Status, Code: e.Code, Message: e.Message + ". Put it in a file and send it: " + c.sendToken(connectionID)}
}

func (c *call) jiraRuns(ctx context.Context, workspace string) (any, error) {
	w, err := c.workspace(ctx, workspace)
	if err != nil {
		return nil, err
	}
	all, err := c.s.ImportRunViews(ctx, c.a, w.ID)
	if err != nil {
		return nil, err
	}
	out := make([]jiraRun, 0, min(len(all), mostJiraRuns))
	for _, run := range all[:min(len(all), mostJiraRuns)] {
		v := c.jiraView(run)
		v.From, v.Next, v.Progress = "", "", nil
		if n := run.Counts["issues"]; n.Total > 0 {
			v.Progress = map[string]string{"issues": fmt.Sprintf("%d/%d", n.Done, n.Total)}
		}
		out = append(out, v)
	}
	answer := map[string]any{"from": fromJira, "imports": out}
	if len(all) > len(out) {
		answer["cut"] = fmt.Sprintf("%d older imports left out", len(all)-len(out))
	}
	if len(all) == 0 {
		answer["next"] = "check starts one; without jira_key it lists the projects"
	}
	return answer, nil
}

func (c *call) jiraView(run service.ImportRun) jiraRun {
	out := jiraRun{
		From: fromJira, Import: run.ID, Mode: "import", State: run.State, Jira: run.SourceKey,
		TargetKey: run.TargetKey, WaitUntil: atPtr(run.WaitUntil), Stopped: run.StopReason,
	}
	if run.SourceName != "" {
		out.Jira += " · " + shortTitle(run.SourceName)
	}
	for kind, n := range run.Counts {
		if n.Total > 0 || n.Done > 0 {
			if out.Progress == nil {
				out.Progress = map[string]string{}
			}
			out.Progress[kind] = fmt.Sprintf("%d/%d", n.Done, n.Total)
		}
	}
	if run.Mode == service.ImportModeDryRun {
		out.Mode = "check"
	}
	if run.State == service.ImportStateDone && run.Mode == service.ImportModeDryRun && run.DryRun != nil {
		out.Result = jiraCheckOf(*run.DryRun)
	}
	out.Next = c.jiraNext(run)
	return out
}

func (c *call) jiraNext(run service.ImportRun) string {
	switch run.State {
	case service.ImportStateRunning, service.ImportStateWaiting:
		return "Call progress again later, until the state is done"
	case service.ImportStateDone:
		if run.Mode == service.ImportModeImport {
			return "report tells what came and what did not"
		}
		if run.DryRun != nil && !run.DryRun.ReadyToStart {
			return "See result.refused; start with a mapping that settles it, or repair it and check again"
		}
		return "start with this import; mapping changes what is proposed"
	}
	switch run.StopReason {
	case service.ImportStopAuthFailed, service.ImportStopTokenMissing:
		// A token that Jira refused is still there, so resume alone would only try it again.
		if run.ConnectionID != nil {
			return "Jira needs a new token. Put it in a file, send it, then resume: " + c.sendToken(*run.ConnectionID)
		}
		return "Its connection is gone: check again with another one"
	case "address_blocked", "redirect_refused":
		return "The address is refused. Make a connection with the final address; a private host needs KURA_IMPORT_PRIVATE_HOSTS, which whoever runs the server sets"
	case service.ImportStopConnectionDeleted:
		return "Its connection is gone: check again with another one"
	case "key_taken":
		return "Check again with another mapping.target_key"
	case service.ImportStopNoSpace:
		return "The server is out of space. resume after someone made room"
	}
	return "resume goes on where it stopped"
}

func jiraCheckOf(d service.JiraDryRun) *jiraCheck {
	out := &jiraCheck{Ready: d.ReadyToStart, Counts: map[string]int64{}, People: len(d.People), Added: d.AddedStatuses}
	// Only what there is. The counts are all numbers, so this cannot fail on their shape.
	if raw, err := json.Marshal(d.Counts); err == nil && json.Unmarshal(raw, &out.Counts) == nil {
		for kind, n := range out.Counts {
			if n == 0 {
				delete(out.Counts, kind)
			}
		}
	}
	types := make([]named, len(d.Types))
	for i, x := range d.Types {
		types[i] = named{ID: x.ID, Name: shortTitle(x.Name), Level: x.Level}
	}
	var statuses []named
	for _, x := range d.Statuses {
		if !x.Added {
			statuses = append(statuses, named{ID: x.ID, Name: shortTitle(x.Name), Category: x.Category})
		}
	}
	priorities := make([]string, len(d.Priorities))
	for i, x := range d.Priorities {
		priorities[i] = shortTitle(x.Name) + " → " + x.Priority
	}
	out.Types = jiraCut(&out.Cut, "types", types, mostJiraLines)
	out.Statuses = jiraCut(&out.Cut, "statuses", statuses, mostJiraLines)
	out.Priorities = jiraCut(&out.Cut, "priorities", priorities, mostJiraLines)
	for _, x := range d.SpecialFields.PointsCandidates {
		out.Points = append(out.Points, x.ID+" "+shortTitle(x.Name)+jiraChosen(x.ID == d.SpecialFields.PointsFieldID))
	}
	for _, x := range d.SpecialFields.StartDateCandidates {
		out.Starts = append(out.Starts, x.ID+" "+shortTitle(x.Name)+jiraChosen(x.ID == d.SpecialFields.StartDateFieldID))
	}
	var refused []string
	for _, r := range d.Refused {
		detail := r.Detail
		if r.Code == "no_standard_type" {
			// The text of the check names the call of the API.
			detail = `No type is standard. Set one to "standard" in mapping.types`
		}
		if r.SuggestedKey != "" {
			detail += ". Set mapping.target_key, such as " + r.SuggestedKey
		}
		refused = append(refused, r.Code+" "+shortTitle(r.Target)+": "+detail)
	}
	out.Refused = jiraCut(&out.Cut, "refusals", refused, mostJiraLines)
	out.LeftOut = jiraCut(&out.Cut, "left out", jiraItems(d.LeftOut), mostJiraLines)
	out.Warnings = jiraCut(&out.Cut, "warnings", jiraItems(d.Warnings), mostJiraLines)
	return out
}

func jiraChosen(yes bool) string {
	if yes {
		return " (chosen)"
	}
	return ""
}

func jiraItems(items []service.JiraDryRunItem) []string {
	out := make([]string, len(items))
	for i, x := range items {
		out[i] = shortTitle(x.Detail)
		if x.Count > 0 {
			out[i] = fmt.Sprintf("%d: %s", x.Count, out[i])
		}
	}
	return out
}

// jiraCut shortens a list and notes what it left out.
func jiraCut[T any](cut *[]string, what string, items []T, most int) []T {
	if len(items) <= most {
		return items
	}
	*cut = append(*cut, fmt.Sprintf("%d more %s", len(items)-most, what))
	return items[:most]
}

func (c *call) jiraReport(ctx context.Context, importID string) (any, error) {
	r, err := c.s.ImportReportView(ctx, c.a, importID)
	if err != nil {
		return nil, err
	}
	out := jiraReport{
		From: fromJira, Import: r.ImportID, State: r.State, TargetKey: r.TargetKey, SecondRun: r.SecondRun,
		Incomplete: r.IncompleteCount, Withheld: r.Withheld, Rows: []string{},
	}
	for _, row := range r.Rows {
		if row.JiraCount == 0 && row.ImportedCount == 0 && row.ExistingCount == 0 && row.SkippedCount == 0 {
			continue
		}
		line := fmt.Sprintf("%s: %d in Jira, %d imported", row.Kind, row.JiraCount, row.ImportedCount)
		for _, part := range []struct {
			n    int64
			what string
		}{{row.ExistingCount, "there already"}, {row.SkippedCount, "skipped"}, {row.Difference, "difference"}} {
			if part.n != 0 {
				line += fmt.Sprintf(", %d %s", part.n, part.what)
			}
		}
		out.Rows = append(out.Rows, line)
	}
	differences := make([]string, len(r.Differences))
	for i, d := range r.Differences {
		differences[i] = fmt.Sprintf("%d: %s", d.Count, shortTitle(cmp.Or(d.Detail, d.Kind)))
	}
	out.Differences = jiraCut(&out.Cut, "differences", differences, mostJiraLines)
	out.Restricted = jiraCut(&out.Cut, "restricted keys", r.RestrictedIssueKeys, mostJiraKeys)
	return out, nil
}

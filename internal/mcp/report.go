package mcp

import (
	"context"
	"fmt"
	"time"

	"github.com/emresimseeek/kura/internal/service"
)

// report is what happened in a period, with the groups that people see too.
type report struct {
	Since    string          `json:"since"`
	Until    string          `json:"until"`
	Projects []reportProject `json:"projects"`
	Cut      string          `json:"cut,omitempty"`
}

type reportProject struct {
	Project  string                `json:"project"`
	Released []string              `json:"released,omitempty"`
	Counts   service.ReportCounts  `json:"counts"`
	Groups   map[string]reportList `json:"groups"`
}

type reportList []reportTask

type reportTask struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Assignee string `json:"assignee,omitempty"`
	// Reason is why a stuck task does not go on.
	Reason string `json:"reason,omitempty"`
	By     string `json:"by,omitempty"`
	At     string `json:"at"`
	// From is there when the title is that of GitHub.
	From    string       `json:"from,omitempty"`
	Comment *lastComment `json:"last_comment,omitempty"`
}

type lastComment struct {
	By   string `json:"by,omitempty"`
	At   string `json:"at"`
	Text string `json:"text"`
	From string `json:"from,omitempty"`
}

// sinceWhen reads a time, or a date as the beginning of that day where the caller lives.
func (c *call) sinceWhen(ctx context.Context, value string) (int64, error) {
	if _, err := time.Parse(time.DateOnly, value); err == nil {
		return c.s.DayStart(ctx, c.a, value)
	}
	ms, err := when("since", value)
	if err != nil {
		return 0, refuse("since must be a date like 2026-01-31 or a time like 2026-01-31T14:00:00Z")
	}
	return ms, nil
}

// report says what happened since a time. It holds up to limit tasks, first those that ask
// for something. The counts are whole.
func (c *call) report(ctx context.Context, workspace, project, since string, limit int) (any, error) {
	from, err := c.sinceWhen(ctx, since)
	if err != nil {
		return nil, err
	}
	query := service.ReportQuery{Since: from}
	var workspaceID string
	if project != "" {
		p, err := c.project(ctx, project, workspace)
		if err != nil {
			return nil, err
		}
		workspaceID, query.ProjectID = p.WorkspaceID, p.ID
	} else {
		w, err := c.workspace(ctx, workspace)
		if err != nil {
			return nil, err
		}
		workspaceID = w.ID
	}
	r, err := c.s.Report(ctx, c.a, workspaceID, query)
	if err != nil {
		return nil, err
	}
	out := report{Since: at(r.Since), Until: at(r.Until), Projects: make([]reportProject, len(r.Projects))}
	statuses := map[string]string{}
	all, shown := 0, 0
	metaCtx := service.WithoutSubject(ctx)
	for i, rp := range r.Projects {
		p, err := c.projectByID(metaCtx, rp.ProjectID)
		if err != nil {
			return nil, err
		}
		for _, s := range p.Statuses {
			statuses[s.ID] = s.Name
		}
		v := reportProject{Project: p.Key + " " + p.Name, Counts: rp.Counts, Groups: map[string]reportList{}}
		for _, rel := range rp.Released {
			v.Released = append(v.Released, rel.Name)
		}
		out.Projects[i] = v
		all += rp.Counts.Review + rp.Counts.Stuck + rp.Counts.Finished + rp.Counts.New
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	type picked struct {
		proj  int
		group string
		item  service.ReportItem
	}
	var chosen []picked
	var personIDs []string
	for _, group := range []struct {
		name  string
		items func(service.ReportGroups) []service.ReportItem
	}{
		{"review", func(g service.ReportGroups) []service.ReportItem { return g.Review }},
		{"stuck", func(g service.ReportGroups) []service.ReportItem { return g.Stuck }},
		{"finished", func(g service.ReportGroups) []service.ReportItem { return g.Finished }},
		{"new", func(g service.ReportGroups) []service.ReportItem { return g.New }},
	} {
		for i, rp := range r.Projects {
			items := group.items(rp.Groups)
			for _, is := range items[:min(len(items), limit-shown)] {
				chosen = append(chosen, picked{i, group.name, is})
				personIDs = append(personIDs, deref(is.AssigneeID), deref(is.By))
				if is.Comment != nil {
					personIDs = append(personIDs, deref(is.Comment.AuthorID))
				}
				shown++
			}
		}
	}
	people, err := c.peopleFor(ctx, workspaceID, personIDs...)
	if err != nil {
		return nil, err
	}
	for _, ch := range chosen {
		out.Projects[ch.proj].Groups[ch.group] = append(out.Projects[ch.proj].Groups[ch.group], reportView(people, statuses, ch.item))
	}
	if shown < all {
		out.Cut = fmt.Sprintf("%d of %d tasks, counts are whole. Give project, a later since or a higher limit for the others", shown, all)
	}
	return out, nil
}

func reportView(people, statuses map[string]string, is service.ReportItem) reportTask {
	v := reportTask{Key: is.Key, Title: is.Title, Status: statuses[is.StatusID], Assignee: people[deref(is.AssigneeID)], Reason: is.Reason, By: people[deref(is.By)], At: at(is.At)}
	if is.GitHub {
		v.From = fromGitHub
	}
	if m := is.Comment; m != nil {
		v.Comment = &lastComment{By: credited(people, m.AuthorID, m.Imported), At: at(m.CreatedAt), Text: m.Text}
		if m.GitHub {
			v.Comment.From = fromGitHub
		}
	}
	return v
}

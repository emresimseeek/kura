package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// Work begins when an issue enters a status of the category in_progress and is
// over when it is resolved.
const inProgress = "in_progress"

// dayIn is the date at a moment in a time zone.
func dayIn(now time.Time, zone string) string { return now.In(location(zone)).Format(time.DateOnly) }

// Today is the present day where the caller lives. An agent lives where its
// owner does.
func (s *Service) Today(ctx context.Context, a Actor) (string, error) {
	zone, err := zoneOf(ctx, s.DB.Q(), a)
	return dayIn(s.clock(), zone), err
}

// DayStart is when a day such as 2026-01-31 began where the caller lives.
func (s *Service) DayStart(ctx context.Context, a Actor, day string) (int64, error) {
	zone, err := zoneOf(ctx, s.DB.Q(), a)
	if err != nil {
		return 0, err
	}
	at, err := startOf(day, location(zone))
	return at.UnixMilli(), err
}

func zoneOf(ctx context.Context, q *store.Q, a Actor) (string, error) {
	if a.UserID == "" {
		return a.Zone, nil
	}
	var zone string
	err := q.Get(ctx, &zone, `SELECT COALESCE(o.time_zone, u.time_zone) FROM users u LEFT JOIN users o ON o.id = u.owner_id WHERE u.id = ?`, a.UserID)
	return zone, orNotFound(err)
}

// connectorZone is the time zone for the dates that come from a repository: that of the
// person who connected it to the project, for an agent that of its owner, and UTC when
// there is nobody any more.
func connectorZone(ctx context.Context, q *store.Q, projectRepoID string) (zone string, err error) {
	return zone, orNotFound(q.Get(ctx, &zone, `SELECT COALESCE(o.time_zone, u.time_zone, 'UTC') FROM project_repos pr
		LEFT JOIN users u ON u.id = pr.created_by LEFT JOIN users o ON o.id = u.owner_id WHERE pr.id = ?`, projectRepoID))
}

// enter brings the dates of an issue in line with the category of its status.
// was is the category it comes from, or empty for a new issue. Every change of
// status goes through here, except refileIssues, which does the same for all
// issues of a status, and imports, which tell how things already were.
func (is *Issue) enter(was, category, today string, now int64) {
	if category != "done" {
		is.ResolvedAt = nil
	} else if is.ResolvedAt == nil {
		is.ResolvedAt = &now
	}
	if category == inProgress && was != inProgress && is.StartDate == nil {
		is.StartDate, is.Started = &today, true
	}
}

// enterStatus is enter for the status that is has now. was is the ID of the one
// it comes from, or empty.
func (s *Service) enterStatus(ctx context.Context, q *store.Q, a Actor, is *Issue, was, category string) error {
	today := ""
	if category == inProgress && is.StartDate == nil {
		var err error
		if was != "" {
			if was, err = statusCategory(ctx, q, was); err != nil {
				return err
			}
		}
		if a.Via == "import" {
			// It began somewhere else, and nobody knows when.
			was = inProgress
		} else {
			zone, err := zoneOf(ctx, q, a)
			if err != nil {
				return err
			}
			today = dayIn(s.clock(), zone)
		}
	}
	is.enter(was, category, today, store.Now())
	return nil
}

// startedEvent tells that Kura set the start date.
func startedEvent(p Project, issueID string, before, after *string) Event {
	e := issueEvent(p, issueID, "issue.updated").changed("start_date", before, after)
	e.BySystem = true
	return e
}

// createdEvents tell of a new issue.
func createdEvents(p Project, is Issue) []Event {
	events := []Event{issueEvent(p, is.ID, "issue.created")}
	if is.Started {
		events = append(events, startedEvent(p, is.ID, nil, is.StartDate))
	}
	return events
}

// sendBack puts an incomplete issue into the backlog instead of the status it
// was about to enter, and returns what it lacks there. The caller stores it.
func sendBack(ctx context.Context, q *store.Q, is *Issue, backlog string) (StandardGaps, error) {
	is.StatusID, is.ResolvedAt = backlog, nil
	if is.Started {
		is.StartDate, is.Started = nil, false
	}
	return issueGaps(ctx, q, is)
}

// needsDates returns the dates that a key has to give before is can enter a status
// of this category, because its project asks for them: a due date when work
// begins, which gets its start by itself, and both when it is over at once. It
// counts for old issues too, whatever AsksFrom and DatesFrom say. A subtask happens
// within the dates of its parent. wasDone is for issues that were over before.
func (r *rule) needsDates(ctx context.Context, q *store.Q, a Actor, is *Issue, category string, wasDone bool) (StandardGaps, error) {
	if a.KeyID == "" || (category != inProgress && (category != "done" || wasDone)) {
		return nil, nil
	}
	var gaps StandardGaps
	for _, d := range []struct {
		name  string
		value *string
	}{{"start_date", is.StartDate}, {"due_date", is.DueDate}} {
		if d.value == nil && r.asks(d.name) && (d.name == "due_date" || category == "done") {
			gaps = append(gaps, StandardMissing{Kind: "field", Name: d.name, Label: standardFields[d.name]})
		}
	}
	if len(gaps) == 0 {
		return nil, nil
	}
	var level string
	if err := q.Get(ctx, &level, `SELECT level FROM issue_types WHERE id = ?`, is.TypeID); err != nil || level == "subtask" {
		return nil, err
	}
	return gaps, nil
}

// beginsUndated is needsDates for a stored issue in the status that it has.
func beginsUndated(ctx context.Context, q *store.Q, a Actor, is *Issue) (StandardGaps, error) {
	if a.KeyID == "" || (is.StartDate != nil && is.DueDate != nil) {
		return nil, nil
	}
	category, err := statusCategory(ctx, q, is.StatusID)
	if err != nil {
		return nil, err
	}
	r, err := newRuleBook(q, false).issues(ctx, is.TypeID)
	if err != nil {
		return nil, err
	}
	return r.needsDates(ctx, q, a, is, category, false)
}

// with adds what is not in g yet.
func (g StandardGaps) with(more StandardGaps) StandardGaps {
	out := slices.Clone(g)
	for _, m := range more {
		if !g.covers(StandardGaps{m}) {
			out = append(out, m)
		}
	}
	return out
}

// giveDates refuses to begin or end work without the dates that needsDates found.
func giveDates(gaps, dates StandardGaps, category string) error {
	var names, advice []string
	for _, d := range dates {
		names = append(names, d.Name)
		switch {
		case category == inProgress:
			advice = append(advice, "today plus an honest estimate")
		case d.Name == "start_date":
			advice = append(advice, "the day the work began")
		default:
			advice = append(advice, "the day it was due, or today")
		}
	}
	e := unmet(gaps.with(dates), "").(*Error)
	e.Message += ". Give " + strings.Join(names, " and ") + " in the same call: " + strings.Join(advice, ", ")
	return e
}

// onlyDue tells whether nothing but a due date is missing.
func onlyDue(err error) bool {
	missing := MissingOf(err)
	return len(missing) == 1 && missing[0].Name == "due_date"
}

// How long it took

// progressStep is an event that says where an issue was. Old and New are the
// categories of the statuses, empty when these are gone.
type progressStep struct {
	ID    string `db:"id"`
	Kind  string `db:"kind"`
	Field string `db:"field"`
	Via   string `db:"via"`
	Old   string `db:"old_category"`
	New   string `db:"new_category"`
	At    int64  `db:"created_at"`
}

// beganAt finds when an issue was in progress for the first time. It is null
// when the history does not say so for certain.
func beganAt(steps []progressStep) *int64 {
	// since when it has the status that the next step takes it out of
	var since *int64
	known := false
	for _, st := range steps {
		switch {
		case st.Kind == "issue.created":
			if st.Via != "import" {
				since = &st.At
			}
		case st.Field == "project_id":
			// It has a status of the other project from now on. Whether it was in
			// progress before is known only from a change of status there.
			if !known {
				return nil
			}
			since = &st.At
		case st.Old == inProgress:
			return since
		case st.Old == "":
			return nil
		case st.New == inProgress:
			return &st.At
		case st.New == "":
			return nil
		default:
			since, known = &st.At, true
		}
	}
	return nil
}

// secondsTaken is the time from the first work on a resolved issue to its end,
// or null when that is not known.
func secondsTaken(ctx context.Context, q *store.Q, is Issue) (*int64, error) {
	if is.ResolvedAt == nil {
		return nil, nil
	}
	var steps []progressStep
	if err := q.Select(ctx, &steps, `SELECT e.id, e.kind, e.field, e.via, e.created_at, COALESCE(o.category, '') AS old_category, COALESCE(n.category, '') AS new_category
		FROM events e LEFT JOIN statuses o ON o.id = e.old_value LEFT JOIN statuses n ON n.id = e.new_value
		WHERE e.issue_id = ? AND (e.kind = 'issue.created' OR e.field IN ('status_id', 'project_id')) ORDER BY e.id`, is.ID); err != nil {
		return nil, err
	}
	began := beganAt(steps)
	if began == nil || *began > *is.ResolvedAt {
		return nil, nil
	}
	// The history knows statuses, not what they meant then. The answer would be
	// a guess when one of them changed its category since.
	var changed bool
	if err := q.Get(ctx, &changed, `SELECT EXISTS (SELECT 1 FROM events c WHERE c.issue_id IS NULL AND c.id > ?
		AND c.kind = 'status.updated' AND c.field = 'category' AND 'in_progress' IN (c.old_value, c.new_value)
		AND c.project_id IN (SELECT st.project_id FROM events e JOIN statuses st ON st.id IN (e.old_value, e.new_value) WHERE e.issue_id = ? AND e.field = 'status_id'))`,
		steps[0].ID, is.ID); err != nil || changed {
		return nil, err
	}
	seconds := (*is.ResolvedAt - *began) / 1000
	return &seconds, nil
}

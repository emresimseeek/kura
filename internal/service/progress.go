package service

import (
	"context"
	"slices"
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

func zoneOf(ctx context.Context, q *store.Q, a Actor) (string, error) {
	var zone string
	err := q.Get(ctx, &zone, `SELECT COALESCE(o.time_zone, u.time_zone) FROM users u LEFT JOIN users o ON o.id = u.owner_id WHERE u.id = ?`, a.UserID)
	return zone, orNotFound(err)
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

// needsDue tells whether a key may not begin work on is in a status of this
// category because nobody said when it is due, although its project asks for
// that. It counts for old issues too, whatever AsksFrom and DatesFrom say. A subtask happens
// within the dates of its parent.
func (r *rule) needsDue(ctx context.Context, q *store.Q, a Actor, is *Issue, category string) (bool, error) {
	if a.KeyID == "" || category != inProgress || is.DueDate != nil || !r.asks("due_date") {
		return false, nil
	}
	var level string
	err := q.Get(ctx, &level, `SELECT level FROM issue_types WHERE id = ?`, is.TypeID)
	return level != "subtask", err
}

// beginsUndated is needsDue for a stored issue in the status that it has.
func beginsUndated(ctx context.Context, q *store.Q, a Actor, is *Issue) (bool, error) {
	if a.KeyID == "" || is.DueDate != nil {
		return false, nil
	}
	category, err := statusCategory(ctx, q, is.StatusID)
	if err != nil {
		return false, err
	}
	r, err := newRuleBook(q, false).issues(ctx, is.TypeID)
	if err != nil {
		return false, err
	}
	return r.needsDue(ctx, q, a, is, category)
}

// withDue adds the due date to what is missing.
func (g StandardGaps) withDue() StandardGaps {
	due := StandardMissing{Kind: "field", Name: "due_date", Label: standardFields["due_date"]}
	if g.covers(StandardGaps{due}) {
		return g
	}
	return append(slices.Clone(g), due)
}

// giveDue refuses to begin work without a due date.
func giveDue(gaps StandardGaps) error {
	e := unmet(gaps.withDue(), "").(*Error)
	e.Message += ". Give due_date in the same call: today plus an honest estimate"
	return e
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

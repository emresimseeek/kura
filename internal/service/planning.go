package service

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// Sprints

type Sprint struct {
	ID         string  `db:"id" json:"id"`
	ProjectID  string  `db:"project_id" json:"project_id"`
	Name       string  `db:"name" json:"name"`
	Goal       string  `db:"goal" json:"goal"`
	State      string  `db:"state" json:"state" enum:"planned,active,closed"`
	StartDate  *string `db:"start_date" json:"start_date"`
	EndDate    *string `db:"end_date" json:"end_date"`
	StartedAt  *int64  `db:"started_at" json:"started_at"`
	ClosedAt   *int64  `db:"closed_at" json:"closed_at"`
	Rank       string  `db:"rank" json:"rank"`
	CreatedAt  int64   `db:"created_at" json:"-"`
	IssueCount int     `db:"issue_count" json:"issue_count"`
	DoneCount  int     `db:"done_count" json:"done_count"`
	Points     float64 `db:"points" json:"points"`
	DonePoints float64 `db:"done_points" json:"done_points"`
}

type SprintInput struct {
	Name      *string `json:"name,omitempty"`
	Goal      *string `json:"goal,omitempty"`
	StartDate *string `json:"start_date,omitempty"`
	EndDate   *string `json:"end_date,omitempty"`
	AfterID   *string `json:"after_id,omitempty"`
}

// maxSprintDays keeps the daily report of a sprint small.
const maxSprintDays = 366

const sprintSelect = `SELECT sp.*,
	(SELECT COUNT(*) FROM issues i WHERE i.sprint_id = sp.id AND i.deleted_at IS NULL) AS issue_count,
	(SELECT COUNT(i.resolved_at) FROM issues i WHERE i.sprint_id = sp.id AND i.deleted_at IS NULL) AS done_count,
	(SELECT COALESCE(SUM(i.estimate), 0) FROM issues i WHERE i.sprint_id = sp.id AND i.deleted_at IS NULL) AS points,
	(SELECT COALESCE(SUM(i.estimate), 0) FROM issues i WHERE i.sprint_id = sp.id AND i.deleted_at IS NULL AND i.resolved_at IS NOT NULL) AS done_points
	FROM sprints sp `

func loadSprint(ctx context.Context, q *store.Q, id string) (Sprint, error) {
	var sp Sprint
	err := q.Get(ctx, &sp, sprintSelect+`WHERE sp.id = ?`, id)
	return sp, orNotFound(err)
}

// sprint loads a sprint and checks access to its project. For writing, the
// project is locked so that starting and closing cannot overlap.
func (s *Service) sprint(ctx context.Context, q *store.Q, a Actor, id string, need level) (Sprint, Project, error) {
	projectID, err := projectOf(ctx, q, "sprints", id)
	if err != nil {
		return Sprint{}, Project{}, err
	}
	acc, err := s.project(ctx, q, a, projectID, need)
	if err != nil {
		return Sprint{}, Project{}, err
	}
	if need > canRead {
		if err := q.Lock(ctx, "projects", projectID); err != nil {
			return Sprint{}, Project{}, err
		}
	}
	sp, err := loadSprint(ctx, q, id)
	return sp, acc.Project, err
}

func (in SprintInput) apply(sp *Sprint) (err error) {
	if in.Name != nil {
		if sp.Name, err = text("Name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Goal != nil {
		if sp.Goal, err = text("Goal", *in.Goal, 0, 2000); err != nil {
			return err
		}
	}
	for _, d := range []struct {
		name  string
		value *string
		dest  **string
	}{{"Start date", in.StartDate, &sp.StartDate}, {"End date", in.EndDate, &sp.EndDate}} {
		if d.value == nil {
			continue
		}
		if *d.value != "" {
			if err := date(d.name, *d.value); err != nil {
				return err
			}
		}
		*d.dest = optional(*d.value)
	}
	if sp.StartDate == nil || sp.EndDate == nil {
		return nil
	}
	start, _ := time.Parse(time.DateOnly, *sp.StartDate)
	end, _ := time.Parse(time.DateOnly, *sp.EndDate)
	if end.Before(start) {
		return invalid("The start date must not be after the end date")
	}
	if end.Sub(start) >= maxSprintDays*24*time.Hour {
		return invalid("A sprint can be at most a year long")
	}
	return nil
}

var errSprintState = fail(409, "wrong_state", "The sprint is not in a state that allows this")

func (s *Service) Sprints(ctx context.Context, a Actor, projectID string) ([]Sprint, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	out := []Sprint{}
	err := q.Select(ctx, &out, sprintSelect+`WHERE sp.project_id = ? ORDER BY sp.rank, sp.id`, projectID)
	return out, err
}

func (s *Service) CreateSprint(ctx context.Context, a Actor, projectID string, in SprintInput) (Sprint, error) {
	var sp Sprint
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := q.Lock(ctx, "projects", projectID); err != nil {
			return err
		}
		sp = Sprint{ID: store.NewID(), ProjectID: projectID, State: "planned", CreatedAt: store.Now()}
		if in.Name == nil {
			return invalid("Name is required")
		}
		if err := in.apply(&sp); err != nil {
			return err
		}
		if sp.Rank, err = nextRank(ctx, q, "sprints", "project_id = ?", projectID); err != nil {
			return err
		}
		if err := q.Insert(ctx, "sprints", "id, project_id, name, goal, state, start_date, end_date, rank, created_at",
			sp.ID, sp.ProjectID, sp.Name, sp.Goal, sp.State, sp.StartDate, sp.EndDate, sp.Rank, sp.CreatedAt); err != nil {
			return err
		}
		return s.record(ctx, q, a, projectEvent(acc.Project, "sprint.created").changed("", nil, &sp.Name))
	})
	return sp, err
}

func (s *Service) UpdateSprint(ctx context.Context, a Actor, id string, in SprintInput) (Sprint, error) {
	var sp Sprint
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var p Project
		var err error
		if sp, p, err = s.sprint(ctx, q, a, id, canWrite); err != nil {
			return err
		}
		if sp.State == "closed" {
			return errSprintState
		}
		before := sp
		if err := in.apply(&sp); err != nil {
			return err
		}
		if sp.State == "active" && (sp.StartDate == nil || sp.EndDate == nil) {
			return invalid("A running sprint needs a start and an end date")
		}
		if in.AfterID != nil {
			if sp.Rank, err = rankAfter(ctx, q, "sprints", id, *in.AfterID, "project_id = ?", p.ID); err != nil {
				return err
			}
		}
		events := sprintChanges(p, before, sp, in.AfterID)
		if len(events) == 0 {
			return nil
		}
		if err := q.Exec(ctx, `UPDATE sprints SET name = ?, goal = ?, start_date = ?, end_date = ?, rank = ? WHERE id = ?`,
			sp.Name, sp.Goal, sp.StartDate, sp.EndDate, sp.Rank, id); err != nil {
			return err
		}
		return s.record(ctx, q, a, events...)
	})
	return sp, err
}

// sprintChanges lists what differs between two versions of a sprint. afterID is
// where it was moved to.
func sprintChanges(p Project, before, after Sprint, afterID *string) (events changes) {
	e := projectEvent(p, "sprint.updated")
	e.Ref = after.ID
	events.add(e, "name", before.Name, after.Name)
	events.add(e, "goal", before.Goal, after.Goal)
	events.add(e, "state", before.State, after.State)
	events.add(e, "start_date", deref(before.StartDate), deref(after.StartDate))
	events.add(e, "end_date", deref(before.EndDate), deref(after.EndDate))
	if after.Rank != before.Rank {
		events = append(events, e.changed("after_id", nil, optional(deref(afterID))))
	}
	return events
}

// moveSprintIssues moves the issues of a sprint that match where to another
// sprint, or out of sprints when to is empty, and returns the history entries.
func moveSprintIssues(ctx context.Context, q *store.Q, p Project, from, to, where string) ([]Event, error) {
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT id FROM issues WHERE sprint_id = ?`+where+` ORDER BY id`, from); err != nil {
		return nil, err
	}
	if err := q.Exec(ctx, `UPDATE issues SET sprint_id = ?, updated_at = ? WHERE sprint_id = ?`+where, optional(to), store.Now(), from); err != nil {
		return nil, err
	}
	events := make([]Event, len(ids))
	for i, id := range ids {
		events[i] = issueEvent(p, id, "issue.updated").changed("sprint_id", &from, optional(to))
		events[i].Quiet = true
	}
	return events, nil
}

func (s *Service) DeleteSprint(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		sp, p, err := s.sprint(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		if !a.allows(ScopeDelete) {
			return errForbidden
		}
		events, err := moveSprintIssues(ctx, q, p, id, "", "")
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM sprints WHERE id = ?`, id); err != nil {
			return err
		}
		return s.record(ctx, q, a, append(events, projectEvent(p, "sprint.deleted").changed("", &sp.Name, nil))...)
	})
}

// StartSprint makes a planned sprint the active one. Absent dates keep the
// planned ones.
func (s *Service) StartSprint(ctx context.Context, a Actor, id string, startDate, endDate *string) (Sprint, error) {
	var sp Sprint
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var p Project
		var err error
		if sp, p, err = s.sprint(ctx, q, a, id, canWrite); err != nil {
			return err
		}
		if sp.State != "planned" {
			return errSprintState
		}
		before := sp
		if err := (SprintInput{StartDate: startDate, EndDate: endDate}).apply(&sp); err != nil {
			return err
		}
		if sp.StartDate == nil || sp.EndDate == nil {
			return invalid("A sprint needs a start and an end date")
		}
		now := store.Now()
		sp.State, sp.StartedAt = "active", &now
		if err := q.Exec(ctx, `UPDATE sprints SET state = 'active', start_date = ?, end_date = ?, started_at = ? WHERE id = ?`,
			sp.StartDate, sp.EndDate, now, id); err != nil {
			return orConflict(err, "Another sprint is already active")
		}
		return s.record(ctx, q, a, sprintChanges(p, before, sp, nil)...)
	})
	return sp, err
}

// CloseSprint ends the active sprint. Issues that are not done move to the
// sprint moveTo, or out of sprints when it is empty.
func (s *Service) CloseSprint(ctx context.Context, a Actor, id, moveTo string) (Sprint, error) {
	var sp Sprint
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		cur, p, err := s.sprint(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		if cur.State != "active" {
			return errSprintState
		}
		if moveTo != "" {
			var n int
			if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM sprints WHERE id = ? AND project_id = ? AND state = 'planned'`, moveTo, p.ID); err != nil {
				return err
			}
			if n == 0 {
				return invalid("Open issues can only move to a planned sprint of this project")
			}
		}
		// One millisecond early, so that the reports see the moves below as
		// made after the close.
		closed := store.Now() - 1
		events, err := moveSprintIssues(ctx, q, p, id, moveTo, " AND resolved_at IS NULL")
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE sprints SET state = 'closed', closed_at = ? WHERE id = ?`, closed, id); err != nil {
			return err
		}
		before, after := "active", "closed"
		e := projectEvent(p, "sprint.updated").changed("state", &before, &after)
		e.Ref = id
		if err := s.record(ctx, q, a, append(events, e)...); err != nil {
			return err
		}
		sp, err = loadSprint(ctx, q, id)
		return err
	})
	return sp, err
}

// Releases

type Release struct {
	ID          string  `db:"id" json:"id"`
	ProjectID   string  `db:"project_id" json:"project_id"`
	Name        string  `db:"name" json:"name"`
	Notes       string  `db:"notes" json:"notes"`
	State       string  `db:"state" json:"state" enum:"planned,released,archived"`
	ReleaseDate *string `db:"release_date" json:"release_date"`
	ReleasedAt  *int64  `db:"released_at" json:"released_at"`
	Rank        string  `db:"rank" json:"-"`
	CreatedAt   int64   `db:"created_at" json:"-"`
	IssueCount  int     `db:"issue_count" json:"issue_count"`
	DoneCount   int     `db:"done_count" json:"done_count"`
}

type ReleaseInput struct {
	Name        *string `json:"name,omitempty"`
	Notes       *string `json:"notes,omitempty"`
	ReleaseDate *string `json:"release_date,omitempty"`
	State       *string `json:"state,omitempty" enum:"planned,released,archived"`
	AfterID     *string `json:"after_id,omitempty"`
}

const releaseSelect = `SELECT r.*,
	(SELECT COUNT(*) FROM issue_releases ir JOIN issues i ON i.id = ir.issue_id
		WHERE ir.release_id = r.id AND ir.kind = 'fixes' AND i.deleted_at IS NULL) AS issue_count,
	(SELECT COUNT(i.resolved_at) FROM issue_releases ir JOIN issues i ON i.id = ir.issue_id
		WHERE ir.release_id = r.id AND ir.kind = 'fixes' AND i.deleted_at IS NULL) AS done_count
	FROM releases r `

const releaseTaken = "A release with this name already exists"

func (in ReleaseInput) apply(r *Release) (err error) {
	if in.Name != nil {
		if r.Name, err = text("Name", *in.Name, 1, 80); err != nil {
			return err
		}
	}
	if in.Notes != nil {
		if r.Notes, err = body(*in.Notes); err != nil {
			return err
		}
	}
	if in.ReleaseDate != nil {
		if *in.ReleaseDate != "" {
			if err := date("Release date", *in.ReleaseDate); err != nil {
				return err
			}
		}
		r.ReleaseDate = optional(*in.ReleaseDate)
	}
	if in.State != nil && *in.State != r.State {
		switch *in.State {
		case "planned":
			r.ReleasedAt = nil
		case "released":
			if r.ReleasedAt == nil {
				now := store.Now()
				r.ReleasedAt = &now
			}
		case "archived":
		default:
			return invalid("Unknown release state")
		}
		r.State = *in.State
	}
	return nil
}

func (s *Service) Releases(ctx context.Context, a Actor, projectID string) ([]Release, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	out := []Release{}
	err := q.Select(ctx, &out, releaseSelect+`WHERE r.project_id = ? ORDER BY r.rank, r.id`, projectID)
	return out, err
}

func (s *Service) CreateRelease(ctx context.Context, a Actor, projectID string, in ReleaseInput) (Release, error) {
	var r Release
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		if err := q.Lock(ctx, "projects", projectID); err != nil {
			return err
		}
		r = Release{ID: store.NewID(), ProjectID: projectID, State: "planned", CreatedAt: store.Now()}
		if in.Name == nil {
			return invalid("Name is required")
		}
		if err := in.apply(&r); err != nil {
			return err
		}
		if r.Rank, err = nextRank(ctx, q, "releases", "project_id = ?", projectID); err != nil {
			return err
		}
		if err := q.Insert(ctx, "releases", "id, project_id, name, notes, state, release_date, released_at, rank, created_at",
			r.ID, r.ProjectID, r.Name, r.Notes, r.State, r.ReleaseDate, r.ReleasedAt, r.Rank, r.CreatedAt); err != nil {
			return orConflict(err, releaseTaken)
		}
		created := projectEvent(acc.Project, "release.created").changed("", nil, &r.Name)
		created.Ref = r.ID
		return s.record(ctx, q, a, created)
	})
	return r, err
}

func (s *Service) release(ctx context.Context, q *store.Q, a Actor, id string) (Release, Project, error) {
	projectID, err := projectOf(ctx, q, "releases", id)
	if err != nil {
		return Release{}, Project{}, err
	}
	acc, err := s.project(ctx, q, a, projectID, canWrite)
	if err != nil {
		return Release{}, Project{}, err
	}
	if err := q.Lock(ctx, "projects", projectID); err != nil {
		return Release{}, Project{}, err
	}
	var r Release
	err = q.Get(ctx, &r, releaseSelect+`WHERE r.id = ?`, id)
	return r, acc.Project, orNotFound(err)
}

func (s *Service) UpdateRelease(ctx context.Context, a Actor, id string, in ReleaseInput) (Release, error) {
	var r Release
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		var p Project
		var err error
		if r, p, err = s.release(ctx, q, a, id); err != nil {
			return err
		}
		before := r
		if err := in.apply(&r); err != nil {
			return err
		}
		if in.AfterID != nil {
			if r.Rank, err = rankAfter(ctx, q, "releases", id, *in.AfterID, "project_id = ?", p.ID); err != nil {
				return err
			}
		}
		e := projectEvent(p, "release.updated")
		e.Ref = id
		var events changes
		events.add(e, "name", before.Name, r.Name)
		events.addText(e, "notes", before.Notes, r.Notes)
		events.add(e, "state", before.State, r.State)
		events.add(e, "release_date", deref(before.ReleaseDate), deref(r.ReleaseDate))
		if r.Rank != before.Rank {
			events = append(events, e.changed("after_id", nil, optional(*in.AfterID)))
		}
		if len(events) == 0 {
			return nil
		}
		if err := q.Exec(ctx, `UPDATE releases SET name = ?, notes = ?, state = ?, release_date = ?, released_at = ?, rank = ? WHERE id = ?`,
			r.Name, r.Notes, r.State, r.ReleaseDate, r.ReleasedAt, r.Rank, id); err != nil {
			return orConflict(err, releaseTaken)
		}
		return s.record(ctx, q, a, events...)
	})
	return r, err
}

func (s *Service) DeleteRelease(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		r, p, err := s.release(ctx, q, a, id)
		if err != nil {
			return err
		}
		if !a.allows(ScopeDelete) {
			return errForbidden
		}
		if err := q.Exec(ctx, `DELETE FROM releases WHERE id = ?`, id); err != nil {
			return err
		}
		return s.record(ctx, q, a, projectEvent(p, "release.deleted").changed("", &r.Name, nil))
	})
}

// Reports

type BurndownDay struct {
	Date      string   `json:"date"`
	Remaining *float64 `json:"remaining"`
	Ideal     float64  `json:"ideal"`
}

type Burndown struct {
	Unit  string        `json:"unit" enum:"points,issues"`
	Total float64       `json:"total"`
	Days  []BurndownDay `json:"days"`
}

type VelocityEntry struct {
	SprintID  string  `json:"sprint_id"`
	Name      string  `json:"name"`
	Committed float64 `json:"committed"`
	Completed float64 `json:"completed"`
}

// issueState is what the reports need to know about an issue at one moment.
type issueState struct {
	ID       string   `db:"id"`
	SprintID *string  `db:"sprint_id"`
	Estimate *float64 `db:"estimate"`
	Resolved bool     `db:"resolved"`
	Deleted  bool     `db:"deleted"`
	Created  int64    `db:"created_at"`
}

type stateChange struct {
	IssueID   string  `db:"issue_id"`
	Kind      string  `db:"kind"`
	Field     string  `db:"field"`
	OldValue  *string `db:"old_value"`
	CreatedAt int64   `db:"created_at"`
}

// sprintHistory holds the present state of every issue that was ever in some
// sprints and the changes since, newest first. Going back from the present also
// covers what has no history entry of its own, such as the sprint an issue was
// created in.
type sprintHistory struct {
	issues  []issueState
	changes []stateChange
}

// An issue can have left the project, so the project does not matter here.
func loadSprintHistory(ctx context.Context, q *store.Q, sprintIDs []string, since int64) (h sprintHistory, err error) {
	var ids []string
	if err = q.SelectIn(ctx, &ids, `SELECT id FROM issues WHERE sprint_id IN (?)
		UNION SELECT issue_id FROM events WHERE issue_id IS NOT NULL AND field = 'sprint_id' AND (old_value IN (?) OR new_value IN (?))`,
		sprintIDs, sprintIDs, sprintIDs); err != nil || len(ids) == 0 {
		return h, err
	}
	// Epics are not counted: their work is in the issues below them.
	if err = q.SelectIn(ctx, &h.issues, `SELECT i.id, i.sprint_id, i.estimate, i.resolved_at IS NOT NULL AS resolved,
		i.deleted_at IS NOT NULL AS deleted, i.created_at FROM issues i JOIN issue_types t ON t.id = i.type_id
		WHERE i.id IN (?) AND t.level <> 'epic'`, ids); err != nil {
		return h, err
	}
	err = q.SelectIn(ctx, &h.changes, `SELECT issue_id, kind, field, old_value, created_at FROM events
		WHERE issue_id IN (?) AND created_at > ?
		AND (field IN ('sprint_id', 'estimate') OR kind IN ('issue.resolved', 'issue.reopened', 'issue.deleted', 'issue.restored'))
		ORDER BY created_at DESC, id DESC`, ids, since)
	return h, err
}

// at returns the issues that were in the sprint at the given time.
func (h sprintHistory) at(sprintID string, t int64) []issueState {
	then := make(map[string]*issueState, len(h.issues))
	for _, is := range h.issues {
		then[is.ID] = &is
	}
	for _, c := range h.changes {
		if c.CreatedAt <= t {
			break
		}
		is := then[c.IssueID]
		if is == nil {
			continue
		}
		switch {
		case c.Field == "sprint_id":
			is.SprintID = c.OldValue
		case c.Field == "estimate":
			is.Estimate = nil
			if v, err := strconv.ParseFloat(deref(c.OldValue), 64); err == nil {
				is.Estimate = &v
			}
		case c.Kind == "issue.resolved":
			is.Resolved = false
		case c.Kind == "issue.reopened":
			is.Resolved = true
		case c.Kind == "issue.deleted":
			is.Deleted = false
		case c.Kind == "issue.restored":
			is.Deleted = true
		}
	}
	var out []issueState
	for _, is := range h.issues {
		if v := then[is.ID]; v.Created <= t && !v.Deleted && deref(v.SprintID) == sprintID {
			out = append(out, *v)
		}
	}
	return out
}

// reportUnit is points when anything was estimated at the start.
func reportUnit(start []issueState) string {
	if slices.ContainsFunc(start, func(is issueState) bool { return is.Estimate != nil }) {
		return "points"
	}
	return "issues"
}

func sumIssues(issues []issueState, unit string, counts func(issueState) bool) (sum float64) {
	for _, is := range issues {
		switch {
		case !counts(is):
		case unit == "issues":
			sum++
		case is.Estimate != nil:
			sum += *is.Estimate
		}
	}
	return sum
}

func anyIssueState(issueState) bool     { return true }
func openIssueState(is issueState) bool { return !is.Resolved }
func doneIssueState(is issueState) bool { return is.Resolved }

// Burndown reports the open work at the end of every day of a sprint, in the
// caller's time zone. A planned sprint has no days yet.
func (s *Service) Burndown(ctx context.Context, a Actor, sprintID string) (Burndown, error) {
	out := Burndown{Unit: "issues", Days: []BurndownDay{}}
	q := s.DB.Q()
	sp, _, err := s.sprint(ctx, q, a, sprintID, canRead)
	if err != nil || sp.StartedAt == nil || sp.StartDate == nil || sp.EndDate == nil {
		return out, err
	}
	h, err := loadSprintHistory(ctx, q, []string{sp.ID}, *sp.StartedAt)
	if err != nil {
		return out, err
	}
	start := h.at(sp.ID, *sp.StartedAt)
	out.Unit = reportUnit(start)
	out.Total = sumIssues(start, out.Unit, anyIssueState)

	var name string
	if err := q.Get(ctx, &name, `SELECT time_zone FROM users WHERE id = ?`, a.UserID); err != nil {
		return out, orNotFound(err)
	}
	zone := location(name)
	first, err := time.ParseInLocation(time.DateOnly, *sp.StartDate, zone)
	if err != nil {
		return out, err
	}
	planned, err := time.ParseInLocation(time.DateOnly, *sp.EndDate, zone)
	if err != nil {
		return out, err
	}
	last, now := planned, time.Now()
	until := now.UnixMilli()
	if sp.ClosedAt != nil {
		until = *sp.ClosedAt
		if closed := time.UnixMilli(until).In(zone).Format(time.DateOnly); closed > *sp.EndDate {
			if last, err = time.ParseInLocation(time.DateOnly, closed, zone); err != nil {
				return out, err
			}
		}
	}
	// Rounded, because a day with a clock change is not 24 hours long.
	span := int(planned.Sub(first).Round(24*time.Hour) / (24 * time.Hour))
	today := time.UnixMilli(until).In(zone).Format(time.DateOnly)
	for n, day := 0, first; !day.After(last) && n < 2*maxSprintDays; n, day = n+1, day.AddDate(0, 0, 1) {
		d := BurndownDay{Date: day.Format(time.DateOnly)}
		if n < span {
			d.Ideal = out.Total * float64(span-n) / float64(span)
		}
		if d.Date <= today {
			cut := max(min(day.AddDate(0, 0, 1).UnixMilli()-1, until), *sp.StartedAt)
			open := sumIssues(h.at(sp.ID, cut), out.Unit, openIssueState)
			d.Remaining = &open
		}
		out.Days = append(out.Days, d)
	}
	return out, nil
}

// Velocity compares what the last ten closed sprints started with and finished,
// oldest first.
func (s *Service) Velocity(ctx context.Context, a Actor, projectID string) ([]VelocityEntry, error) {
	out := []VelocityEntry{}
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return out, err
	}
	var sprints []Sprint
	if err := q.Select(ctx, &sprints, `SELECT id, name, started_at, closed_at FROM sprints
		WHERE project_id = ? AND state = 'closed' AND started_at IS NOT NULL AND closed_at IS NOT NULL
		ORDER BY closed_at DESC, id DESC LIMIT 10`, projectID); err != nil || len(sprints) == 0 {
		return out, err
	}
	slices.Reverse(sprints)
	ids, since := make([]string, len(sprints)), *sprints[0].StartedAt
	for i, sp := range sprints {
		ids[i], since = sp.ID, min(since, *sp.StartedAt)
	}
	h, err := loadSprintHistory(ctx, q, ids, since)
	if err != nil {
		return out, err
	}
	for _, sp := range sprints {
		start := h.at(sp.ID, *sp.StartedAt)
		unit := reportUnit(start)
		out = append(out, VelocityEntry{SprintID: sp.ID, Name: sp.Name,
			Committed: sumIssues(start, unit, anyIssueState),
			Completed: sumIssues(h.at(sp.ID, *sp.ClosedAt), unit, doneIssueState)})
	}
	return out, nil
}

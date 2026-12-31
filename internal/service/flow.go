package service

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// How work flows through a project: how much is finished, how long it takes and where it
// waits. Never about a person. docs/api.md, "Planning", has the rules.

const (
	flowWeeks = 12
	// With fewer issues a median says more about each of them than about the work.
	fewIssues = 5
	// maxFlowIssues keeps the report quick. With more the time it covers gets shorter.
	maxFlowIssues = 5000
	// maxUsualIssues is lower, because agents ask with every project they open.
	maxUsualIssues = 200
	recentDays     = 28
)

// Flow is the report of the last 12 weeks. Times are medians in seconds, null when fewer
// than 5 issues tell them.
type Flow struct {
	From     string       `json:"from" doc:"The first day, YYYY-MM-DD. Later than 12 weeks ago when there were too many issues to read"`
	Weeks    []FlowWeek   `json:"weeks"`
	Finished int          `json:"finished"`
	Seconds  *int64       `json:"seconds" doc:"From the start to done"`
	Due      FlowDue      `json:"due"`
	Statuses []FlowStatus `json:"statuses" doc:"Where finished issues waited, the longest first. Only those that at least 5 of them were in"`
	Unknown  int          `json:"unknown" doc:"Finished issues that no time counts, or not all of it, because their history does not tell it"`
}

type FlowWeek struct {
	Start    string `json:"start" doc:"Its first day, YYYY-MM-DD"`
	Finished int    `json:"finished"`
	Created  int    `json:"created"`
	Seconds  *int64 `json:"seconds"`
	IsOpen   bool   `json:"is_open" doc:"The present week, which is not over"`
}

type FlowDue struct {
	Kept  int `json:"kept"`
	Total int `json:"total" doc:"Finished issues that have a due date"`
}

type FlowStatus struct {
	ID      *string `json:"id" doc:"Null for the statuses that were deleted, all together"`
	Name    string  `json:"name"`
	Seconds int64   `json:"seconds"`
	Issues  int     `json:"issues"`
}

type finishedIssue struct {
	ID         string  `db:"id"`
	TypeID     string  `db:"type_id"`
	ResolvedAt int64   `db:"resolved_at"`
	DueDate    *string `db:"due_date"`
}

// finishedSQL selects the issues of a project that were finished since a moment, the last
// ones first. Epics only hold others.
const finishedSQL = ` FROM issues i JOIN issue_types t ON t.id = i.type_id
	WHERE i.project_id = ? AND i.resolved_at >= ? AND i.deleted_at IS NULL AND t.level <> 'epic'
	ORDER BY i.resolved_at DESC, i.id LIMIT ?`

func finishedSince(ctx context.Context, q *store.Q, projectID string, since int64, limit int) (out []finishedIssue, err error) {
	return out, q.Select(ctx, &out, `SELECT i.id, i.type_id, i.resolved_at, i.due_date`+finishedSQL, projectID, since, limit)
}

// calendarOf is the time zone and the first day of the week of the caller, for an agent
// those of its owner.
func calendarOf(ctx context.Context, q *store.Q, a Actor) (*time.Location, time.Weekday, error) {
	var u struct {
		Zone      string `db:"time_zone"`
		WeekStart string `db:"week_start"`
	}
	err := q.Get(ctx, &u, `SELECT COALESCE(o.time_zone, u.time_zone) AS time_zone, COALESCE(o.week_start, u.week_start) AS week_start
		FROM users u LEFT JOIN users o ON o.id = u.owner_id WHERE u.id = ?`, a.UserID)
	return location(u.Zone), weekStarts[u.WeekStart], orNotFound(err)
}

// weekOf is the first day of the week that a moment is in, at midnight UTC. Days are counted
// there, because in other zones an hour of a day can be missing.
func weekOf(now time.Time, first time.Weekday) time.Time {
	year, month, day := now.Date()
	return time.Date(year, month, day-(int(now.Weekday()-first)+7)%7, 0, 0, 0, 0, time.UTC)
}

// Flow reports on a project. Weeks begin on the first day of the week of the caller, and
// days in their time zone.
func (s *Service) Flow(ctx context.Context, a Actor, projectID string) (Flow, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return Flow{}, err
	}
	if a.outsideConfined() {
		return Flow{}, errOutsideScope
	}
	zone, first, err := calendarOf(ctx, q, a)
	if err != nil {
		return Flow{}, err
	}
	r := flowReport{project: projectID, zone: zone, weeks: lastWeeks(s.clock().In(zone), first)}
	since, err := startOf(r.weeks[0], zone)
	if err != nil {
		return Flow{}, err
	}
	if r.issues, err = finishedSince(ctx, q, projectID, since.UnixMilli(), maxFlowIssues+1); err != nil {
		return Flow{}, err
	}
	r.limit(maxFlowIssues)
	if since, err = startOf(r.weeks[0], zone); err != nil {
		return Flow{}, err
	}
	if r.progress, err = loadProgress(ctx, q, `SELECT i.id`+finishedSQL, projectID, since.UnixMilli(), maxFlowIssues); err != nil {
		return Flow{}, err
	}
	if err := q.Select(ctx, &r.created, `SELECT i.created_at FROM issues i JOIN issue_types t ON t.id = i.type_id
		WHERE i.project_id = ? AND i.created_at >= ? AND i.deleted_at IS NULL AND t.level <> 'epic'`, projectID, since.UnixMilli()); err != nil {
		return Flow{}, err
	}
	var statuses []Status
	if err := q.Select(ctx, &statuses, `SELECT * FROM statuses WHERE project_id = ? ORDER BY rank, id`, projectID); err != nil {
		return Flow{}, err
	}
	return r.flow(statuses), nil
}

// flowReport is what a report is made of. It asks no database.
type flowReport struct {
	project string
	zone    *time.Location
	// weeks are the first days of the weeks, oldest first.
	weeks []string
	// issues are the finished ones, the last one first.
	issues   []finishedIssue
	created  []int64
	progress progress
}

func (r *flowReport) day(at int64) string {
	return time.UnixMilli(at).In(r.zone).Format(time.DateOnly)
}

// limit leaves out the oldest weeks when there are more than n issues, so that every week
// that remains is complete. When one week alone has more, it begins with a later day.
func (r *flowReport) limit(n int) {
	if len(r.issues) <= n {
		return
	}
	// The days up to this one can lack some.
	last := r.day(r.issues[n].ResolvedAt)
	r.weeks = slices.DeleteFunc(r.weeks, func(week string) bool { return week <= last })
	if len(r.weeks) == 0 {
		from := last
		if day, err := time.Parse(time.DateOnly, last); err == nil && last < r.day(r.issues[0].ResolvedAt) {
			from = day.AddDate(0, 0, 1).Format(time.DateOnly)
		}
		r.weeks = []string{from}
	}
	r.issues = slices.DeleteFunc(r.issues[:n], func(is finishedIssue) bool { return r.day(is.ResolvedAt) < r.weeks[0] })
}

// week finds the one that a moment is in, or -1.
func (r *flowReport) week(at int64) int {
	day := r.day(at)
	i, found := slices.BinarySearch(r.weeks, day)
	if !found {
		i--
	}
	return i
}

func (r *flowReport) flow(statuses []Status) Flow {
	out := Flow{From: r.weeks[0], Weeks: make([]FlowWeek, len(r.weeks)), Finished: len(r.issues), Statuses: []FlowStatus{}}
	for i, day := range r.weeks {
		out.Weeks[i] = FlowWeek{Start: day, IsOpen: i == len(r.weeks)-1}
	}
	for _, at := range r.created {
		if i := r.week(at); i >= 0 {
			out.Weeks[i].Created++
		}
	}
	var taken []int64
	byWeek, byStatus := make([][]int64, len(r.weeks)), map[string][]int64{}
	for _, is := range r.issues {
		seconds := r.progress.secondsTaken(is.ID, is.ResolvedAt)
		waits, whole := waited(r.progress.steps[is.ID], r.project)
		if seconds == nil || !whole {
			out.Unknown++
		}
		for id, n := range waits {
			byStatus[id] = append(byStatus[id], n)
		}
		if is.DueDate != nil {
			out.Due.Total++
			if r.day(is.ResolvedAt) <= *is.DueDate {
				out.Due.Kept++
			}
		}
		i := r.week(is.ResolvedAt)
		if i >= 0 {
			out.Weeks[i].Finished++
		}
		if seconds != nil {
			taken = append(taken, *seconds)
			if i >= 0 {
				byWeek[i] = append(byWeek[i], *seconds)
			}
		}
	}
	out.Seconds = usual(taken)
	for i, all := range byWeek {
		out.Weeks[i].Seconds = usual(all)
	}
	add := func(id *string, name string) {
		if all := byStatus[deref(id)]; usual(all) != nil {
			out.Statuses = append(out.Statuses, FlowStatus{ID: id, Name: name, Seconds: *usual(all), Issues: len(all)})
		}
	}
	for _, st := range statuses {
		add(&st.ID, st.Name)
	}
	add(nil, "")
	slices.SortStableFunc(out.Statuses, func(x, y FlowStatus) int { return cmp.Compare(y.Seconds, x.Seconds) })
	return out
}

// usual is the median, which one forgotten issue does not move, or null when there are too
// few to tell.
func usual(all []int64) *int64 {
	if len(all) < fewIssues {
		return nil
	}
	all = slices.Sorted(slices.Values(all))
	half := len(all) / 2
	if len(all)%2 == 0 {
		middle := (all[half-1] + all[half]) / 2
		return &middle
	}
	return &all[half]
}

// waited adds up how many seconds an issue stood in each status of a project, without
// backlog and done. The key is the ID, or empty for all deleted statuses. It is not whole
// when some of the time is left out: that in another project, whose statuses are not to be
// told here, and that whose beginning the history does not know.
func waited(steps []progressStep, projectID string) (seconds map[string]int64, whole bool) {
	in := projectID
	if i := slices.IndexFunc(steps, func(st progressStep) bool { return st.Field == "project_id" }); i >= 0 {
		in = steps[i].OldValue
	}
	idle := func(category string) bool { return category == "backlog" || category == "done" }
	millis, lost := map[string]int64{}, map[string]bool{}
	whole = true
	// since when it is where the next step finds it, and in which status, if that is known
	var since *int64
	var status string
	moved := false
	for _, st := range steps {
		switch {
		case st.Kind == "issue.created":
			if st.Via != "import" {
				since = &st.At
			}
			continue
		case st.Field == "project_id":
			in, since, status, moved = st.NewValue, &st.At, "", true
			continue
		}
		if moved {
			// It came with the status that this step takes it out of, or with one that
			// means the same in the new project.
			whole, moved = whole && idle(st.Old), false
			if st.At == *since {
				status = st.NewValue
				continue
			}
		}
		key := st.OldValue
		if st.Old == "" {
			key = ""
		}
		switch {
		case idle(st.Old):
		case in != projectID:
			whole = false
		case since == nil, status != "" && status != st.OldValue:
			lost[key], whole = true, false
		default:
			millis[key] += st.At - *since
		}
		since, status = &st.At, st.NewValue
	}
	seconds = make(map[string]int64, len(millis))
	for key, n := range millis {
		if !lost[key] {
			seconds[key] = n / 1000
		}
	}
	return seconds, whole
}

// UsualTime is how long issues of a type usually take.
type UsualTime struct {
	TypeID  string
	Seconds int64
	Issues  int
}

// UsualTimes tells it for each type with at least 5 issues among the last 200 that were
// finished in 12 weeks. Agents get it with the project, so that they can set honest dates.
func (s *Service) UsualTimes(ctx context.Context, a Actor, projectID string) ([]UsualTime, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	since := s.clock().AddDate(0, 0, -7*flowWeeks).UnixMilli()
	issues, err := finishedSince(ctx, q, projectID, since, maxUsualIssues)
	if err != nil {
		return nil, err
	}
	p, err := loadProgress(ctx, q, `SELECT i.id`+finishedSQL, projectID, since, maxUsualIssues)
	if err != nil {
		return nil, err
	}
	byType := map[string][]int64{}
	for _, is := range issues {
		if seconds := p.secondsTaken(is.ID, is.ResolvedAt); seconds != nil {
			byType[is.TypeID] = append(byType[is.TypeID], *seconds)
		}
	}
	out := []UsualTime{}
	for id, all := range byType {
		if seconds := usual(all); seconds != nil {
			out = append(out, UsualTime{id, *seconds, len(all)})
		}
	}
	slices.SortFunc(out, func(x, y UsualTime) int {
		return cmp.Or(cmp.Compare(y.Issues, x.Issues), strings.Compare(x.TypeID, y.TypeID))
	})
	return out, nil
}

// finishedRecently counts for each project the issues that were finished in the last 28
// days, also those that are archived by now.
func (s *Service) finishedRecently(ctx context.Context, q *store.Q, projects []string) (map[string]int, error) {
	if len(projects) == 0 {
		return map[string]int{}, nil
	}
	var f filter
	f.in("i.project_id", projects)
	f.add("i.resolved_at >= ? AND i.deleted_at IS NULL AND t.level <> 'epic'", s.clock().AddDate(0, 0, -recentDays).UnixMilli())
	var rows []struct {
		ProjectID string `db:"project_id"`
		Count     int    `db:"n"`
	}
	err := q.Select(ctx, &rows, `SELECT i.project_id, COUNT(*) AS n FROM issues i JOIN issue_types t ON t.id = i.type_id WHERE `+f.String()+` GROUP BY i.project_id`, f.args...)
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.ProjectID] = r.Count
	}
	return out, err
}

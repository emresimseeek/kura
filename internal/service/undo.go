package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// Taking back what a person changed last. docs/api.md, "Issues", has the rules.

// undoFields are the fields that can be taken back.
var undoFields = []string{"status_id", "priority", "assignee_id", "sprint_id", "start_date", "due_date", "label_ids", "archived_at"}

// userAction is one request of a signed-in person. All that it changes on issues has its
// ID in the history, also what Kura did because of it.
type userAction struct {
	id string
	// saved is set once something is stored that can be taken back.
	saved atomic.Bool
}

type userActionKey struct{}

// WithAction prepares a context for a request whose changes can be taken back.
func WithAction(ctx context.Context) context.Context {
	return context.WithValue(ctx, userActionKey{}, &userAction{id: store.NewID()})
}

// withoutAction is for changes that cannot be taken back, such as those of Undo itself.
func withoutAction(ctx context.Context) context.Context {
	return context.WithValue(ctx, userActionKey{}, (*userAction)(nil))
}

// ActionID is what Undo needs to take the changes of a request back, or empty when it
// made none that can be.
func ActionID(ctx context.Context) string {
	if act, _ := ctx.Value(userActionKey{}).(*userAction); act != nil && act.saved.Load() {
		return act.id
	}
	return ""
}

// actionOf is the action ID for an entry of the history, or nil.
func actionOf(ctx context.Context, q *store.Q, e Event) *string {
	act, _ := ctx.Value(userActionKey{}).(*userAction)
	if act == nil || !e.CanUndo {
		return nil
	}
	q.AfterCommit(func() { act.saved.Store(true) })
	return &act.id
}

// canUndo marks what can be taken back among the changes of one issue. A sprint that
// closes, a status that is deleted or a move to another project change issues too, but
// that is more than Undo could take back, so they do not call it.
//
// series says that finishing the issue made the next one of a series, or ended the series
// because the issue is a duplicate. The rule is part of the action then, so that Undo knows.
func canUndo(events []Event, series bool) {
	for i, e := range events {
		events[i].CanUndo = e.Kind == "issue.updated" && (slices.Contains(undoFields, e.Field) || series && e.Field == "recurrence")
	}
}

type UndoInput struct {
	ActionIDs []string `json:"action_ids" minItems:"1" maxItems:"20" doc:"What the header Kura-Change of the answers said"`
}

// Undone is what became of an attempt to take changes back.
type Undone struct {
	Changed []UndoneIssue `json:"changed"`
	Skipped []UndoSkipped `json:"skipped"`
}

type UndoneIssue struct {
	ID     string   `json:"id"`
	Key    string   `json:"key"`
	Fields []string `json:"fields"`
}

// UndoSkipped is a field that stays as it is.
type UndoSkipped struct {
	// ID and Key are empty for an issue that the caller can no longer see.
	ID     string `json:"id"`
	Key    string `json:"key"`
	Field  string `json:"field"`
	Reason string `json:"reason" enum:"changed,gone,begun,repeated,no_access" doc:"Changed again since, what it was is gone, an agent has begun, the next one of a series is there, or no longer allowed"`
	// By is who changed it since.
	By *string `json:"by"`
}

// undoTime is how long a change can be taken back.
const undoTime = time.Hour

// Undo takes back what the caller changed under these IDs, as far as nobody changed it
// again. Each issue has a transaction of its own, as in BulkIssues.
func (s *Service) Undo(ctx context.Context, a Actor, in UndoInput) (Undone, error) {
	out := Undone{Changed: []UndoneIssue{}, Skipped: []UndoSkipped{}}
	if err := a.Person(); err != nil {
		return out, err
	}
	if len(in.ActionIDs) == 0 || len(in.ActionIDs) > 20 {
		return out, invalid("Give between 1 and 20 changes")
	}
	ctx = withoutAction(ctx)
	q := s.DB.Q()
	// Those of others and old ones are left out like unknown ones.
	var own []string
	if err := q.SelectIn(ctx, &own, `SELECT action_id FROM events WHERE action_id IN (?) GROUP BY action_id
		HAVING MAX(CASE WHEN actor_id = ? THEN 1 ELSE 0 END) = 1 AND MAX(created_at) > ?`, in.ActionIDs, a.UserID, s.clock().Add(-undoTime).UnixMilli()); err != nil || len(own) == 0 {
		return out, err
	}
	var issues []string
	if err := q.SelectIn(ctx, &issues, `SELECT issue_id FROM events WHERE action_id IN (?) GROUP BY issue_id ORDER BY MIN(id)`, own); err != nil {
		return out, err
	}
	if len(issues) > 1 {
		aboutMany(ctx)
	}
	for _, id := range issues {
		events, err := eventsSince(ctx, q, id, own)
		if err != nil {
			return out, err
		}
		changed, skipped, err := s.undoIssue(ctx, a, id, own)
		if no, ok := errors.AsType[*Error](err); ok && no.Status < 500 {
			changed, skipped = nil, s.notUndone(ctx, a, id, undone(events, own), no.Code)
		} else if err != nil {
			return out, err
		}
		if changed != nil {
			out.Changed = append(out.Changed, *changed)
		}
		out.Skipped = append(out.Skipped, skipped...)
	}
	return out, nil
}

// notUndone says why nothing of an issue goes back. One that the caller can no longer see
// counts once and has no name.
func (s *Service) notUndone(ctx context.Context, a Actor, id string, fields []string, code string) (out []UndoSkipped) {
	reason := undoNoAccess
	switch code {
	case "deleted":
		reason = undoGone
	case "stale", "invalid":
		reason = undoChanged
	}
	is, _, err := s.issue(ctx, s.DB.Q(), a, id, canRead)
	for _, field := range fields {
		out = append(out, UndoSkipped{ID: is.ID, Key: is.Key, Field: field, Reason: reason})
		if err != nil {
			out[0].Reason = undoNoAccess
			return out
		}
	}
	return out
}

// Why a field stays as it is.
const (
	undoChanged  = "changed"
	undoGone     = "gone"
	undoBegun    = "begun"
	undoRepeated = "repeated"
	undoNoAccess = "no_access"
)

// eventsSince returns the changes of one issue from the first one of these actions on,
// the oldest first.
func eventsSince(ctx context.Context, q *store.Q, issueID string, actions []string) (events []Event, err error) {
	return events, q.SelectIn(ctx, &events, `SELECT * FROM events WHERE issue_id = ? AND kind = 'issue.updated' AND field IN (?)
		AND id >= (SELECT MIN(id) FROM events WHERE issue_id = ? AND action_id IN (?)) ORDER BY id`,
		issueID, append(slices.Clone(undoFields), "recurrence"), issueID, actions)
}

// undone are the fields that these actions changed.
func undone(events []Event, actions []string) (fields []string) {
	for _, field := range undoFields {
		if slices.ContainsFunc(events, func(e Event) bool { return e.Field == field && slices.Contains(actions, deref(e.ActionID)) }) {
			fields = append(fields, field)
		}
	}
	return fields
}

func (s *Service) undoIssue(ctx context.Context, a Actor, id string, actions []string) (changed *UndoneIssue, skipped []UndoSkipped, err error) {
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.lockOrder(ctx, q, a, id); err != nil {
			return err
		}
		is, acc, err := s.issue(ctx, q, a, id, canWrite)
		if err != nil {
			return err
		}
		events, err := eventsSince(ctx, q, is.ID, actions)
		if err != nil {
			return err
		}
		var duplicate bool
		if err := q.Get(ctx, &duplicate, `SELECT EXISTS (SELECT 1 FROM issue_links WHERE source_id = ? AND kind = 'duplicates' AND resolved_at = ?)`, is.ID, is.ResolvedAt); err != nil {
			return err
		}
		u := newUndo(is, events, actions, duplicate)
		if err := s.keepGone(ctx, q, acc.Project, &u); err != nil {
			return err
		}
		in, fields := u.input()
		skipped = u.skipped
		if len(fields) == 0 {
			return nil
		}
		changed = &UndoneIssue{ID: is.ID, Key: is.Key, Fields: fields}
		var links []string
		if is.ResolvedAt == nil && in.StatusID != nil {
			if links, err = finishingLinks(ctx, q, is.ID); err != nil {
				return err
			}
		}
		if err := s.changeIssue(ctx, q, a, acc, &is, in); err != nil || is.ResolvedAt == nil {
			return err
		}
		for _, link := range links {
			if err := q.Exec(ctx, `UPDATE issue_links SET resolved_at = ? WHERE id = ?`, is.ResolvedAt, link); err != nil {
				return err
			}
		}
		return nil
	})
	return changed, skipped, err
}

// finishingLinks are the links with which an open issue was finished as a duplicate the last
// time that it was done. When its reopening is taken back, it is one again.
func finishingLinks(ctx context.Context, q *store.Q, issueID string) (ids []string, err error) {
	return ids, q.Select(ctx, &ids, `SELECT l.id FROM issue_links l WHERE l.source_id = ? AND l.kind = 'duplicates' AND l.resolved_at IS NOT NULL
		AND (SELECT COUNT(*) FROM events e WHERE e.issue_id = l.source_id AND e.kind = 'issue.resolved' AND e.created_at >= l.resolved_at) = 1 ORDER BY l.id`, issueID)
}

// keepGone leaves out what cannot come back, because the status, the sprint or a label is
// gone or closed, or the person has no access any more.
func (s *Service) keepGone(ctx context.Context, q *store.Q, p Project, u *undo) error {
	for field, query := range map[string]string{
		"status_id": `SELECT COUNT(*) FROM statuses WHERE id = ? AND project_id = ?`,
		"sprint_id": `SELECT COUNT(*) FROM sprints WHERE id = ? AND project_id = ? AND state <> 'closed'`,
	} {
		if id := u.back[field]; id != "" {
			var n int
			if err := q.Get(ctx, &n, query, id, p.ID); err != nil {
				return err
			}
			if n == 0 {
				u.leave(field, undoGone, nil)
			}
		}
	}
	if id := u.back["assignee_id"]; id != "" {
		people, err := s.audience(ctx, q, p.WorkspaceID, p.ID)
		if err != nil {
			return err
		}
		if !people[id] {
			u.leave("assignee_id", undoGone, nil)
		}
	}
	if len(u.add) > 0 {
		var there []string
		if err := q.SelectIn(ctx, &there, `SELECT id FROM labels WHERE workspace_id = ? AND id IN (?)`, p.WorkspaceID, u.add); err != nil {
			return err
		}
		if len(there) < len(u.add) {
			u.add = there
			u.leave("label_ids", undoGone, nil)
		}
	}
	return nil
}

// undo is what of one issue goes back.
type undo struct {
	is      Issue
	events  []Event
	actions []string
	// back is the value by field, empty for none. Labels go back one by one.
	back      map[string]string
	add, drop []string
	// rule makes an issue the one of a series again that ended with it.
	rule    *string
	skipped []UndoSkipped
}

// newUndo decides what goes back: each field that still has what the actions gave it.
// duplicate says that the issue is finished as one, which made no next one of its series.
func newUndo(is Issue, events []Event, actions []string, duplicate bool) undo {
	u := undo{is: is, events: events, actions: actions, back: map[string]string{}}
	for _, field := range undone(events, actions) {
		if field == "label_ids" {
			u.labels()
			continue
		}
		steps, last := u.steps(field)
		switch {
		case !u.mine(last):
			u.leave(field, undoChanged, last.ActorID)
			continue
		case deref(last.NewValue) != u.value(field):
			u.leave(field, undoChanged, nil)
			continue
		case oneOf(field, "status_id", "assignee_id") && is.ClaimedAt != nil && *is.ClaimedAt >= last.CreatedAt:
			u.leave(field, undoBegun, nil)
			continue
		case field == "status_id" && !duplicate && slices.ContainsFunc(events, func(e Event) bool { return e.Field == "recurrence" && u.mine(e) }):
			u.leave(field, undoRepeated, nil)
			continue
		case field == "status_id" && duplicate:
			if _, rule := u.steps("recurrence"); u.mine(rule) {
				u.rule = rule.OldValue
			}
		}
		// One request can change it twice, as when a parent is finished with its last child.
		first := last
		for _, e := range slices.Backward(steps[:len(steps)-1]) {
			if !u.mine(e) || deref(e.NewValue) != deref(first.OldValue) {
				break
			}
			first = e
		}
		if deref(first.OldValue) != deref(last.NewValue) {
			u.back[field] = deref(first.OldValue)
		}
	}
	return u
}

func (u *undo) mine(e Event) bool { return slices.Contains(u.actions, deref(e.ActionID)) }

// steps are the changes of a field, and the last of them.
func (u *undo) steps(field string) (steps []Event, last Event) {
	for _, e := range u.events {
		if e.Field == field {
			steps, last = append(steps, e), e
		}
	}
	return steps, last
}

// value is what a field has now, as the history writes it.
func (u *undo) value(field string) string {
	switch field {
	case "status_id":
		return u.is.StatusID
	case "priority":
		return u.is.Priority
	case "assignee_id":
		return deref(u.is.AssigneeID)
	case "sprint_id":
		return deref(u.is.SprintID)
	case "start_date":
		return deref(u.is.StartDate)
	case "due_date":
		return deref(u.is.DueDate)
	case "archived_at":
		if u.is.ArchivedAt != nil {
			return strconv.FormatInt(*u.is.ArchivedAt, 10)
		}
	}
	return ""
}

// leave says that a field stays as it is.
func (u *undo) leave(field, reason string, by *string) {
	delete(u.back, field)
	u.skipped = append(u.skipped, UndoSkipped{ID: u.is.ID, Key: u.is.Key, Field: field, Reason: reason, By: by})
}

// labels takes back each label that nobody else put on or took off since.
func (u *undo) labels() {
	steps, _ := u.steps("label_ids")
	split := func(v *string) []string { return strings.FieldsFunc(deref(v), func(r rune) bool { return r == ',' }) }
	last := map[string]Event{}
	had := map[string]bool{}
	for _, e := range steps {
		before, after := split(e.OldValue), split(e.NewValue)
		for _, id := range slices.Concat(before, after) {
			was := slices.Contains(before, id)
			if was == slices.Contains(after, id) {
				continue
			}
			if at, ok := last[id]; !ok || !u.mine(at) {
				had[id] = was
			}
			last[id] = e
		}
	}
	var other *Event
	for _, id := range slices.Sorted(maps.Keys(last)) {
		e := last[id]
		has := slices.Contains(u.is.LabelIDs, id)
		switch {
		case !u.mine(e):
			if slices.ContainsFunc(steps, func(x Event) bool {
				return u.mine(x) && slices.Contains(split(x.OldValue), id) != slices.Contains(split(x.NewValue), id)
			}) {
				other = &e
			}
		case had[id] && !has:
			u.add = append(u.add, id)
		case !had[id] && has:
			u.drop = append(u.drop, id)
		}
	}
	if other != nil {
		u.leave("label_ids", undoChanged, other.ActorID)
	}
}

// settleDates keeps the start date that Kura set while the work stays begun, and dates that
// would contradict each other because somebody changed one of them since.
func (u *undo) settleDates() {
	if _, begun := u.steps("status_id"); begun.ID != "" {
		_, moves := u.back["status_id"]
		if _, set := u.steps("start_date"); !moves && set.Via == systemActor.Via {
			delete(u.back, "start_date")
		}
	}
	start, startBack := u.back["start_date"]
	due, dueBack := u.back["due_date"]
	if !startBack {
		start = deref(u.is.StartDate)
	}
	if !dueBack {
		due = deref(u.is.DueDate)
	}
	if start == "" || due == "" || start <= due {
		return
	}
	since := func(field string) *string {
		if _, e := u.steps(field); e.ID != "" && !u.mine(e) {
			return e.ActorID
		}
		return nil
	}
	if startBack {
		u.leave("start_date", undoChanged, since("due_date"))
	}
	if dueBack {
		u.leave("due_date", undoChanged, since("start_date"))
	}
}

// input is the change that takes back what is left, and its fields.
func (u *undo) input() (in IssueInput, fields []string) {
	u.settleDates()
	in.TakesBack = true
	if _, ok := u.back["status_id"]; ok {
		in.Recurrence = u.rule
	}
	for _, field := range undoFields {
		value, ok := u.back[field]
		switch field {
		case "label_ids":
			if ok = len(u.add)+len(u.drop) > 0; ok {
				in.AddLabels, in.DropLabels = &u.add, &u.drop
			}
		case "archived_at":
			if ok {
				in.Archived = new(value != "")
			}
		default:
			if ok {
				*map[string]**string{"status_id": &in.StatusID, "priority": &in.Priority, "assignee_id": &in.AssigneeID, "sprint_id": &in.SprintID,
					"start_date": &in.StartDate, "due_date": &in.DueDate}[field] = &value
			}
		}
		if ok {
			fields = append(fields, field)
		}
	}
	slices.SortStableFunc(u.skipped, func(a, b UndoSkipped) int {
		return slices.Index(undoFields, a.Field) - slices.Index(undoFields, b.Field)
	})
	return in, fields
}

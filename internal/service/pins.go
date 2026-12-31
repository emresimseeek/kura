package service

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

// maxPinned is how many saved filters a person can pin in one workspace.
const maxPinned = 8

// PinnedFilter is a saved filter in the sidebar of a person, with the number of
// issues it finds.
type PinnedFilter struct {
	SavedFilter
	Count *int `json:"count" doc:"Without finished issues, unless the filter names a status or category. Null when the filter cannot be used any more"`
}

type PinInput struct {
	AfterID *string `json:"after_id,omitempty" doc:"The pinned filter to follow, or an empty text for the front. Absent keeps the place, and puts a new one at the end"`
}

// ParseIssueFilter reads the query of a saved filter as the API reads the one
// of the issue list. Names that only the web app knows, such as view, are left
// out.
func ParseIssueFilter(query map[string]string) IssueFilter {
	var f IssueFilter
	v := reflect.ValueOf(&f).Elem()
	for i := range v.NumField() {
		value := query[v.Type().Field(i).Tag.Get("query")]
		if value == "" {
			continue
		}
		switch into := v.Field(i).Addr().Interface().(type) {
		case *[]string:
			*into = strings.Split(value, ",")
		case *string:
			*into = value
		case *bool:
			*into = value == "true"
		case *int64:
			*into, _ = strconv.ParseInt(value, 10, 64)
		}
	}
	for name, value := range query {
		prefix, id, ok := strings.Cut(name, ".")
		if !ok || id == "" || value == "" {
			continue
		}
		into := map[string]*map[string]string{"field": &f.Fields, "field_from": &f.FieldFrom, "field_to": &f.FieldTo, "field_empty": &f.FieldEmpty}[prefix]
		if into == nil {
			continue
		}
		if *into == nil {
			*into = map[string]string{}
		}
		(*into)[id] = value
	}
	return f
}

// pinned returns the filters that the caller pinned in a workspace, in their
// own order, without those they cannot use now: no longer shared, or of an
// archived or hidden project.
func (s *Service) pinned(ctx context.Context, q *store.Q, a Actor, workspaceID string, visible []string) ([]SavedFilter, error) {
	limited, err := s.limitedIn(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	var all []SavedFilter
	if err := q.Select(ctx, &all, `SELECT f.* FROM pinned_filters pf JOIN saved_filters f ON f.id = pf.filter_id LEFT JOIN projects p ON p.id = f.project_id
		WHERE pf.user_id = ? AND f.workspace_id = ? AND (f.owner_id = ? OR f.is_shared) AND p.archived_at IS NULL
		ORDER BY pf.rank, pf.filter_id`, a.UserID, workspaceID, a.UserID); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(f SavedFilter) bool {
		if f.ProjectID == nil {
			return limited
		}
		return !slices.Contains(visible, *f.ProjectID)
	}), nil
}

// PinnedFilters returns the filters in the sidebar of the caller, each with the
// number of its issues.
func (s *Service) PinnedFilters(ctx context.Context, a Actor, workspaceID string) ([]PinnedFilter, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canRead); err != nil {
		return nil, err
	}
	visible, err := s.visibleProjects(ctx, q, a, workspaceID)
	if err != nil {
		return nil, err
	}
	all, err := s.pinned(ctx, q, a, workspaceID, visible)
	if err != nil {
		return nil, err
	}
	out := make([]PinnedFilter, 0, len(all))
	for _, f := range all {
		f.Query = fromJSON[map[string]string](f.QueryRaw)
		n, err := s.countPinned(ctx, q, a, f, visible)
		// What it names may be gone. That must not hide the others.
		if refused := (*Error)(nil); err != nil && !errors.As(err, &refused) {
			return nil, err
		}
		if a.outsideConfined() {
			f.Query = map[string]string{}
		}
		out = append(out, PinnedFilter{f, n})
	}
	return out, nil
}

func (s *Service) countPinned(ctx context.Context, q *store.Q, a Actor, f SavedFilter, visible []string) (*int, error) {
	in := ParseIssueFilter(f.Query)
	if f.ProjectID != nil {
		in.ProjectID = []string{*f.ProjectID}
	}
	if len(in.Category) == 0 && len(in.StatusID) == 0 {
		in.Category = []string{"!done"}
	}
	where, err := in.where(ctx, q, a, visible)
	if err != nil {
		return nil, err
	}
	if err := s.outsideIssueFilter(ctx, q, a, &where, "i.id"); err != nil {
		return nil, err
	}
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM issues i JOIN projects p ON p.id = i.project_id WHERE `+where.String(), where.args...); err != nil {
		return nil, err
	}
	return &n, nil
}

// PinFilter puts a saved filter into the sidebar of the caller, or moves it
// there.
func (s *Service) PinFilter(ctx context.Context, a Actor, id string, in PinInput) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		f, _, err := s.filterByID(ctx, q, a, id)
		if err != nil {
			return err
		}
		visible, err := s.visibleProjects(ctx, q, a, f.WorkspaceID)
		if err != nil {
			return err
		}
		all, err := s.pinned(ctx, q, a, f.WorkspaceID, visible)
		if err != nil {
			return err
		}
		known := slices.ContainsFunc(all, func(o SavedFilter) bool { return o.ID == id })
		if known && in.AfterID == nil {
			return nil
		}
		if !known && len(all) >= maxPinned {
			return invalid("You can pin at most 8 filters. Unpin another one first")
		}
		rank := ""
		if in.AfterID == nil {
			rank, err = nextRank(ctx, q, "pinned_filters", "user_id = ?", a.UserID)
		} else {
			rank, err = rankAfter(ctx, q, "(SELECT filter_id AS id, user_id, rank FROM pinned_filters) pins", id, *in.AfterID, "user_id = ?", a.UserID)
		}
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `INSERT INTO pinned_filters (user_id, filter_id, rank, created_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (user_id, filter_id) DO UPDATE SET rank = excluded.rank`, a.UserID, id, rank, store.Now()); err != nil {
			return err
		}
		s.pinsChanged(q, a, f)
		return nil
	})
}

func (s *Service) UnpinFilter(ctx context.Context, a Actor, id string) error {
	if a.outsideConfined() {
		return errOutsideScope
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		f, _, err := s.filterByID(ctx, q, a, id)
		if err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM pinned_filters WHERE user_id = ? AND filter_id = ?`, a.UserID, id); err != nil {
			return err
		}
		s.pinsChanged(q, a, f)
		return nil
	})
}

// pinsChanged tells the open browsers of the caller. Pins concern nobody else.
func (s *Service) pinsChanged(q *store.Q, a Actor, f SavedFilter) {
	e := Event{WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, ActorID: &a.UserID, Kind: "filter.updated"}
	s.publish(q, e.message(), map[string]bool{a.UserID: true})
}

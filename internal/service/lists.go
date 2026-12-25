package service

import (
	"context"
	"errors"

	"github.com/emresimseeek/kura/internal/store"
)

// ArchiveDone narrows which finished issues of a project are archived.
type ArchiveDone struct {
	StatusID       string `json:"status_id,omitempty" doc:"Only those in this status"`
	ResolvedBefore int64  `json:"resolved_before,omitempty" doc:"Only those resolved before this time"`
}

type MoveAll struct {
	FromStatusID string `json:"from_status_id"`
	ToStatusID   string `json:"to_status_id"`
	// DoneReason is that of IssueInput, for every issue that needs one.
	DoneReason *string `json:"done_reason,omitempty"`
}

// ArchiveDone archives every finished issue of a project.
func (s *Service) ArchiveDone(ctx context.Context, a Actor, projectID string, in ArchiveDone) (BulkResult, error) {
	var f filter
	f.add("i.resolved_at IS NOT NULL AND i.status_id IN (SELECT id FROM statuses WHERE project_id = ? AND category = 'done')", projectID)
	if in.StatusID != "" {
		f.add("i.status_id = ?", in.StatusID)
	}
	if in.ResolvedBefore > 0 {
		f.add("i.resolved_at < ?", in.ResolvedBefore)
	}
	archived := true
	return s.changeAll(ctx, a, projectID, []string{in.StatusID}, f, IssueInput{Archived: &archived})
}

// MoveAll moves every issue of one status to another. Places in the project
// stay, so the issues keep their order.
func (s *Service) MoveAll(ctx context.Context, a Actor, projectID string, in MoveAll) (BulkResult, error) {
	if in.FromStatusID == "" || in.ToStatusID == "" {
		return BulkResult{}, invalid("Choose both statuses")
	}
	var f filter
	f.add("i.status_id = ?", in.FromStatusID)
	return s.changeAll(ctx, a, projectID, []string{in.FromStatusID, in.ToStatusID}, f, IssueInput{StatusID: &in.ToStatusID, DoneReason: in.DoneReason})
}

// changeAll applies change to the issues of a project that match f, each in a
// transaction of its own, like a bulk change without its limit. Archived and
// trashed issues are left out. statuses must belong to the project.
func (s *Service) changeAll(ctx context.Context, a Actor, projectID string, statuses []string, f filter, change IssueInput) (BulkResult, error) {
	out := BulkResult{Failed: []BulkFailure{}}
	if a.outsideConfined() {
		return out, errOutsideScope
	}
	aboutMany(ctx)
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canWrite); err != nil {
		return out, err
	}
	for _, id := range statuses {
		if id == "" {
			continue
		}
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM statuses WHERE id = ? AND project_id = ?`, id, projectID); err != nil {
			return out, err
		}
		if n == 0 {
			return out, invalid("The status is not in this project")
		}
	}
	f.add("i.project_id = ? AND i.archived_at IS NULL AND i.deleted_at IS NULL", projectID)
	if err := s.outsideIssueFilter(ctx, q, a, &f, "i.id"); err != nil {
		return out, err
	}
	var ids []string
	if err := q.Select(ctx, &ids, `SELECT i.id FROM issues i WHERE `+f.String()+` ORDER BY i.rank, i.id`, f.args...); err != nil {
		return out, err
	}
	for _, id := range ids {
		err := s.DB.Tx(ctx, func(q *store.Q) error {
			is, acc, err := s.issueToChange(ctx, q, a, id, change)
			if err != nil {
				return err
			}
			// Someone else may have changed the issue since the list was read.
			var still int
			if err := q.Get(ctx, &still, `SELECT COUNT(*) FROM issues i WHERE i.id = ? AND `+f.String(), append([]any{id}, f.args...)...); err != nil {
				return err
			}
			if still == 0 {
				return errSkipped
			}
			return s.changeIssue(ctx, q, a, acc, &is, change)
		})
		if errors.Is(err, errSkipped) {
			continue
		}
		if err := s.tally(ctx, &out, id, err); err != nil {
			return out, err
		}
	}
	return out, nil
}

// errSkipped marks an issue that no longer belongs to the list.
var errSkipped = errors.New("skipped")

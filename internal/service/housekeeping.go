package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// What a project does by itself when that is turned on. docs/api.md, "Projects", has the
// rules.

// What happens when the last open child of an issue is finished.
const (
	parentOff    = "off"
	parentTell   = "tell"
	parentFinish = "finish"
)

// archiveTimes are the days after which a project can archive finished issues. 0 is off.
var archiveTimes = []int64{0, 7, 14, 30, 90}

// followSprints keeps who turned on that sprints begin by themselves. was is how it was
// before.
func (p *Project) followSprints(a Actor, was bool) {
	switch {
	case !p.SprintsAuto:
		p.SprintsAutoBy = nil
	case !was:
		p.SprintsAutoBy = &a.UserID
	}
}

// childFinished looks at the parent of an issue that was just finished, after everything
// else that follows from that. The project is locked, so of two last children the second
// one finds no open child. A parent that is finished here goes on with its own.
func (s *Service) childFinished(ctx context.Context, q *store.Q, a Actor, p Project, child Issue) error {
	// p can be from before the lock.
	if err := q.Get(ctx, &p.ParentDone, `SELECT parent_done FROM projects WHERE id = ?`, p.ID); err != nil || p.ParentDone == parentOff {
		return err
	}
	if err := q.Lock(ctx, "issues", *child.ParentID); err != nil {
		return err
	}
	parent, err := loadIssue(ctx, q, *child.ParentID)
	if err != nil {
		return err
	}
	if parent.ResolvedAt != nil || parent.ArchivedAt != nil || parent.DeletedAt != nil || parent.ChildDoneCount < parent.ChildCount {
		return nil
	}
	// Also after a change of many issues at once. The parent is none of those, so nothing
	// else would tell of it.
	by := systemActor
	by.forAgent = a.forAgent || a.Kind == "agent"
	by.led = a.leader()
	by.ledOutside = a.ledOutside || a.outsideConfined() && (a.rule != nil || a.JobIssueID != parent.ID)
	if by.Zone, err = zoneOf(ctx, q, a); err != nil {
		return err
	}
	// Where the work of a duplicate goes on in the parent itself, that is not done yet.
	var goesOn bool
	if err := q.Get(ctx, &goesOn, `SELECT EXISTS (SELECT 1 FROM issue_links l JOIN issues c ON c.id = l.source_id
		WHERE l.kind = 'duplicates' AND l.target_id = ? AND c.parent_id = l.target_id AND c.resolved_at IS NOT NULL AND c.deleted_at IS NULL)`, parent.ID); err != nil {
		return err
	}
	why := ""
	if p.ParentDone == parentFinish && !goesOn {
		if why, err = s.finishParent(ctx, q, by, p, parent); err != nil || why == "" {
			return err
		}
	}
	tell, err := s.parentHears(ctx, q, p, parent)
	if err != nil {
		return err
	}
	e := issueEvent(p, parent.ID, "issue.children_done").changed("", nil, optional(why))
	e.Tell = tell
	return s.record(ctx, q, by, e)
}

// finishParent gives an issue the first status for finished work, or returns the error code
// of what is against it.
func (s *Service) finishParent(ctx context.Context, q *store.Q, by Actor, p Project, parent Issue) (string, error) {
	switch {
	case deref(parent.AgentState) == agentStopped:
		// Whoever stopped the work decides how it goes on, and not the last child.
		return codeStopped, nil
	case parent.ClaimedAt != nil:
		return "held", nil
	}
	var done string
	if err := q.Get(ctx, &done, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank, id LIMIT 1`, p.ID); err != nil {
		return "", err
	}
	err := s.changeIssue(ctx, q, by, projectAccess{Project: p, Level: canWrite}, &parent, IssueInput{StatusID: &done})
	// The rules refuse before anything is stored.
	if no, ok := errors.AsType[*Error](err); ok && no.Status < 500 {
		return no.Code, nil
	}
	return "", err
}

// parentHears returns who is told that all children of an issue are finished: its assignee,
// or whoever is responsible for it when that is an agent or nobody.
func (s *Service) parentHears(ctx context.Context, q *store.Q, p Project, parent Issue) ([]string, error) {
	audience, err := s.audience(ctx, q, p.WorkspaceID, p.ID)
	if err != nil {
		return nil, err
	}
	var person []string
	if err := q.Select(ctx, &person, `SELECT id FROM users WHERE id = ? AND kind = 'human' AND disabled_at IS NULL`, parent.AssigneeID); err != nil {
		return nil, err
	}
	if len(person) > 0 && audience[person[0]] {
		return person, nil
	}
	return responsibleFor(ctx, q, parent.ID, audience)
}

// ripe finds finished issues that a project archives after some days, by the given time.
// Those in the running sprint or a planned release, or with an open child, are still part
// of the work, and what somebody took out of the archive stays out until it is finished
// anew. days is the number for the project, as SQL.
func ripe(days string, now time.Time) filter {
	var f filter
	f.add("i.resolved_at IS NOT NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL AND i.resolved_at + "+days+" * ? <= ?", (24 * time.Hour).Milliseconds(), now.UnixMilli())
	f.add("NOT EXISTS (SELECT 1 FROM sprints sp WHERE sp.id = i.sprint_id AND sp.state = 'active')")
	f.add("NOT EXISTS (SELECT 1 FROM issue_releases ir JOIN releases r ON r.id = ir.release_id WHERE ir.issue_id = i.id AND ir.kind = 'fixes' AND r.state = 'planned')")
	f.add("NOT EXISTS (SELECT 1 FROM issues c WHERE c.parent_id = i.id AND c.resolved_at IS NULL AND c.deleted_at IS NULL)")
	f.add("NOT EXISTS (SELECT 1 FROM events ev WHERE ev.issue_id = i.id AND ev.field = 'archived_at' AND ev.new_value IS NULL AND ev.created_at >= i.resolved_at)")
	return f
}

// ArchiveCount is how many issues a project would archive at once.
type ArchiveCount struct {
	Count int `json:"count"`
}

// CountRipe says how many issues ArchiveFinished would archive now if a project did that
// after so many days.
func (s *Service) CountRipe(ctx context.Context, a Actor, projectID string, days int64) (out ArchiveCount, err error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return out, err
	}
	if a.outsideConfined() {
		return out, errOutsideScope
	}
	if days < 1 || days > 3650 {
		return out, invalid("Give a number of days")
	}
	f := ripe(strconv.FormatInt(days, 10), s.clock())
	f.add("i.project_id = ?", projectID)
	return out, q.Get(ctx, &out.Count, `SELECT COUNT(*) FROM issues i WHERE `+f.String(), f.args...)
}

// ArchiveFinished archives the issues that were finished long enough ago by the given
// time, in the projects that want that.
func (s *Service) ArchiveFinished(ctx context.Context, now time.Time) error {
	f := ripe("p.archive_after_days", now)
	f.add("p.archive_after_days > 0 AND p.archived_at IS NULL")
	return s.eachSilent(ctx, f, func(q *store.Q, p Project, is *Issue) error {
		return s.changeIssue(ctx, q, systemActor, projectAccess{Project: p, Level: canWrite}, is, IssueInput{Archived: new(true)})
	})
}

// StartSprints begins the sprints whose first day has come by the given time, in the
// projects that want that.
func (s *Service) StartSprints(ctx context.Context, now time.Time) error {
	var projects []struct {
		ID          string `db:"id"`
		WorkspaceID string `db:"workspace_id"`
	}
	const wanted = `FROM projects p WHERE p.sprints_auto AND p.sprints_enabled AND p.archived_at IS NULL`
	if err := s.DB.Q().Select(ctx, &projects, `SELECT p.id, p.workspace_id `+wanted+`
		AND EXISTS (SELECT 1 FROM sprints sp WHERE sp.project_id = p.id AND sp.state = 'planned' AND sp.start_date IS NOT NULL AND sp.end_date IS NOT NULL) ORDER BY p.id`); err != nil {
		return err
	}
	var all error
	for _, pr := range projects {
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			if err := lockWork(ctx, q, pr.WorkspaceID, pr.ID); err != nil {
				return err
			}
			var p Project
			if err := q.Get(ctx, &p, `SELECT p.* `+wanted+` AND p.id = ? AND p.workspace_id = ?`, pr.ID, pr.WorkspaceID); err != nil {
				return ignoreGone(err)
			}
			return s.startNext(ctx, q, p, now)
		}); err != nil {
			all = errors.Join(all, fmt.Errorf("project %s: %w", pr.ID, err))
		}
	}
	return all
}

// startNext begins the sprint of a locked project that is due, after closing the one before
// it when that is over.
func (s *Service) startNext(ctx context.Context, q *store.Q, p Project, now time.Time) error {
	by := systemActor
	if err := q.Get(ctx, &by.Zone, `SELECT COALESCE((SELECT time_zone FROM users WHERE id = ?), 'UTC')`, p.SprintsAutoBy); err != nil {
		return err
	}
	var sprints []Sprint
	if err := q.Select(ctx, &sprints, sprintSelect+`WHERE sp.project_id = ? AND sp.state <> 'closed' ORDER BY sp.rank, sp.id`, p.ID); err != nil {
		return err
	}
	over, next := nextSprint(sprints, dayIn(now, by.Zone))
	if next == nil {
		return nil
	}
	if over != nil {
		if err := s.closeSprint(ctx, q, by, p, over.ID, next.ID); err != nil {
			return err
		}
	}
	return s.startSprint(ctx, q, by, p, next, SprintInput{})
}

// nextSprint finds the sprint that begins today and the running one that ends for it. None
// begins while another goes on, or when it is over itself. sprints are in their order.
func nextSprint(sprints []Sprint, today string) (over, next *Sprint) {
	for i := range sprints {
		sp := &sprints[i]
		switch {
		case sp.State == "active":
			if sp.EndDate == nil || *sp.EndDate >= today {
				return nil, nil
			}
			over = sp
		case sp.State != "planned" || sp.StartDate == nil || sp.EndDate == nil || *sp.StartDate > today || *sp.EndDate < today:
		case next == nil || *sp.StartDate < *next.StartDate:
			next = sp
		}
	}
	if next == nil {
		return nil, nil
	}
	return over, next
}

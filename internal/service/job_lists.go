package service

import (
	"context"
	"slices"
	"strings"
)

const (
	defaultJobsPageLimit = 50
	maxJobsPageLimit     = 100
)

// JobsQuery filters and paginates job listings newest first.
type JobsQuery struct {
	State  string
	Cursor string
	Limit  int
}

// JobsPage is a cursor-paginated slice of runner jobs, newest first.
type JobsPage struct {
	Jobs       []AgentJob `json:"jobs"`
	NextCursor *string    `json:"next_cursor"`
}

func parseJobsQuery(q JobsQuery) (states []string, limit int, err error) {
	limit = q.Limit
	if limit <= 0 {
		limit = defaultJobsPageLimit
	}
	if limit > maxJobsPageLimit {
		limit = maxJobsPageLimit
	}
	raw := strings.TrimSpace(q.State)
	if raw == "" {
		return nil, limit, nil
	}
	for _, part := range strings.Split(raw, ",") {
		st := strings.TrimSpace(part)
		if st == "" {
			continue
		}
		if !oneOf(st, jobQueued, jobRunning, jobWaiting, jobDone, jobFailed, jobStopped, jobCanceled) {
			return nil, 0, invalid("Unknown job state: " + st)
		}
		if !slices.Contains(states, st) {
			states = append(states, st)
		}
	}
	return states, limit, nil
}

// ProjectJobs returns a cursor-paginated list of jobs in projectID, newest first,
// filtered to jobs the caller is allowed to see today.
func (s *Service) ProjectJobs(ctx context.Context, a Actor, projectID string, qry JobsQuery) (JobsPage, error) {
	out := JobsPage{Jobs: []AgentJob{}}
	states, limit, err := parseJobsQuery(qry)
	if err != nil {
		return out, err
	}
	q := s.DB.Q()
	acc, err := s.project(ctx, q, a, projectID, canRead)
	if err != nil {
		return out, err
	}
	var args []any
	var where strings.Builder
	where.WriteString("WHERE j.project_id = ?")
	args = append(args, projectID)
	if a.outsideConfined() {
		var jf filter
		if err := s.outsideIssueFilter(ctx, q, a, &jf, "j.issue_id"); err != nil {
			return out, err
		}
		where.WriteString(" AND " + jf.String())
		args = append(args, jf.args...)
	}
	if acc.Level < canWrite {
		// Talk jobs are visible only to writers/managers of the project or the agent owner.
		where.WriteString(" AND (j.issue_id IS NOT NULL OR EXISTS (SELECT 1 FROM users u WHERE u.id = j.agent_id AND u.owner_id = ?))")
		args = append(args, a.UserID)
	}
	if len(states) > 0 {
		where.WriteString(" AND j.state IN (")
		for i, st := range states {
			if i > 0 {
				where.WriteString(", ")
			}
			where.WriteByte('?')
			args = append(args, st)
		}
		where.WriteByte(')')
	}
	if cur := strings.TrimSpace(qry.Cursor); cur != "" {
		where.WriteString(" AND j.id < ?")
		args = append(args, cur)
	}
	where.WriteString(" ORDER BY j.id DESC LIMIT ?")
	args = append(args, limit+1)

	now := s.clock().UnixMilli()
	if err := q.Select(ctx, &out.Jobs, jobSelect+where.String(), args...); err != nil {
		return out, err
	}
	if len(out.Jobs) > limit {
		next := out.Jobs[limit-1].ID
		out.NextCursor = &next
		out.Jobs = out.Jobs[:limit]
	}
	for i := range out.Jobs {
		out.Jobs[i].fill(now)
	}
	return out, nil
}

// AgentJobs returns a cursor-paginated list of jobs for agentID, newest first,
// restricted to projects and talks the caller is allowed to see today.
func (s *Service) AgentJobs(ctx context.Context, a Actor, agentID string, qry JobsQuery) (JobsPage, error) {
	out := JobsPage{Jobs: []AgentJob{}}
	if a.UserID == "" {
		return out, errSignIn
	}
	states, limit, err := parseJobsQuery(qry)
	if err != nil {
		return out, err
	}
	q := s.DB.Q()
	var ag struct {
		OwnerID *string `db:"owner_id"`
	}
	if err := q.Get(ctx, &ag, `SELECT owner_id FROM users WHERE id = ? AND kind = 'agent'`, agentID); err != nil {
		return out, orNotFound(err)
	}
	isOwner := deref(ag.OwnerID) != "" && deref(ag.OwnerID) == a.UserID

	var projIDs []string
	if err := q.Select(ctx, &projIDs, `SELECT DISTINCT project_id FROM agent_jobs WHERE agent_id = ?`, agentID); err != nil {
		return out, err
	}
	var readIssueProjs []string
	var readTalkProjs []string
	for _, pid := range projIDs {
		acc, err := s.project(ctx, q, a, pid, canRead)
		if err != nil {
			continue
		}
		readIssueProjs = append(readIssueProjs, pid)
		if acc.Level >= canWrite || isOwner {
			readTalkProjs = append(readTalkProjs, pid)
		}
	}
	if len(readIssueProjs) == 0 {
		if isOwner {
			return out, nil
		}
		// An agent that shares no workspace with the caller does not exist for them.
		var shared int64
		if err := q.Get(ctx, &shared, `SELECT COUNT(*) FROM workspace_members m JOIN workspace_members o ON o.workspace_id = m.workspace_id
			WHERE m.user_id = ? AND o.user_id = ?`, agentID, a.UserID); err != nil {
			return out, err
		}
		if shared == 0 {
			return out, errNotFound
		}
		return out, nil
	}

	var args []any
	var where strings.Builder
	where.WriteString("WHERE j.agent_id = ? AND j.project_id IN (")
	args = append(args, agentID)
	for i, pid := range readIssueProjs {
		if i > 0 {
			where.WriteString(", ")
		}
		where.WriteByte('?')
		args = append(args, pid)
	}
	where.WriteByte(')')
	if a.outsideConfined() {
		var jf filter
		if err := s.outsideIssueFilter(ctx, q, a, &jf, "j.issue_id"); err != nil {
			return out, err
		}
		where.WriteString(" AND " + jf.String())
		args = append(args, jf.args...)
	}
	if len(readTalkProjs) == 0 {
		where.WriteString(" AND j.issue_id IS NOT NULL")
	} else if len(readTalkProjs) < len(readIssueProjs) {
		where.WriteString(" AND (j.issue_id IS NOT NULL OR j.project_id IN (")
		for i, pid := range readTalkProjs {
			if i > 0 {
				where.WriteString(", ")
			}
			where.WriteByte('?')
			args = append(args, pid)
		}
		where.WriteString("))")
	}
	if len(states) > 0 {
		where.WriteString(" AND j.state IN (")
		for i, st := range states {
			if i > 0 {
				where.WriteString(", ")
			}
			where.WriteByte('?')
			args = append(args, st)
		}
		where.WriteByte(')')
	}
	if cur := strings.TrimSpace(qry.Cursor); cur != "" {
		where.WriteString(" AND j.id < ?")
		args = append(args, cur)
	}
	where.WriteString(" ORDER BY j.id DESC LIMIT ?")
	args = append(args, limit+1)

	now := s.clock().UnixMilli()
	if err := q.Select(ctx, &out.Jobs, jobSelect+where.String(), args...); err != nil {
		return out, err
	}
	if len(out.Jobs) > limit {
		next := out.Jobs[limit-1].ID
		out.NextCursor = &next
		out.Jobs = out.Jobs[:limit]
	}
	for i := range out.Jobs {
		out.Jobs[i].fill(now)
	}
	return out, nil
}

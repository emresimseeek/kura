package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	foundBacklog           = "backlog"
	foundTodo              = "todo"
	defaultAgentsNewIssues = 10
	maxAgentsNewIssues     = 50
	maxParentChainHops     = 64
)

type actorJobContext struct {
	ID        string
	ProjectID string
	IssueID   *string
	TalkID    *string
	AgentID   *string
	IsTopTalk bool
}

func loadActorJobContext(ctx context.Context, q *store.Q, jobID string) (actorJobContext, bool, error) {
	if jobID == "" {
		return actorJobContext{}, false, nil
	}
	var row struct {
		ID        string  `db:"id"`
		ProjectID string  `db:"project_id"`
		IssueID   *string `db:"issue_id"`
		TalkID    *string `db:"talk_id"`
		AgentID   *string `db:"agent_id"`
	}
	if err := q.Get(ctx, &row, `SELECT id, project_id, issue_id, talk_id, agent_id FROM agent_jobs WHERE id = ?`, jobID); store.NotFound(err) {
		return actorJobContext{}, false, nil
	} else if err != nil {
		return actorJobContext{}, false, err
	}
	jc := actorJobContext{
		ID:        row.ID,
		ProjectID: row.ProjectID,
		IssueID:   row.IssueID,
		TalkID:    row.TalkID,
		AgentID:   row.AgentID,
	}
	if jc.TalkID != nil && jc.AgentID != nil {
		top, err := isTopTeamAgent(ctx, q, jc.ProjectID, *jc.AgentID)
		if err != nil {
			return actorJobContext{}, false, err
		}
		jc.IsTopTalk = top
	}
	return jc, true, nil
}

// isParentChainTo reports whether parentID equals targetID or reaches targetID through parent_id.
func isParentChainTo(ctx context.Context, q *store.Q, parentID, targetID string) (bool, error) {
	if parentID == "" || targetID == "" {
		return false, nil
	}
	cur := parentID
	seen := make(map[string]bool, 8)
	for range maxParentChainHops {
		if cur == "" || seen[cur] {
			return false, nil
		}
		if cur == targetID {
			return true, nil
		}
		seen[cur] = true
		var next *string
		if err := q.Get(ctx, &next, `SELECT parent_id FROM issues WHERE id = ? AND deleted_at IS NULL`, cur); store.NotFound(err) {
			return false, nil
		} else if err != nil {
			return false, err
		}
		cur = deref(next)
	}
	return false, nil
}

// reserveJobIssues locks the caller's job row and enforces projects.agents_new_issues.
func reserveJobIssues(ctx context.Context, q *store.Q, a Actor, count int) error {
	if a.JobID == "" || count <= 0 {
		return nil
	}
	if err := q.Lock(ctx, "agent_jobs", a.JobID); err != nil {
		return err
	}
	var row struct {
		Used  int64 `db:"issues_created"`
		Limit int64 `db:"agents_new_issues"`
	}
	if err := q.Get(ctx, &row, `SELECT j.issues_created, p.agents_new_issues
		FROM agent_jobs j JOIN projects p ON p.id = j.project_id
		WHERE j.id = ?`, a.JobID); store.NotFound(err) {
		return fail(409, "stopped", "The job for this key is no longer active")
	} else if err != nil {
		return err
	}
	if row.Limit == 0 {
		return fail(409, "limit_reached", "Creating new issues during a job is disabled in this project. Leave anything else in a comment or handover note.")
	}
	if row.Used+int64(count) > row.Limit {
		return fail(409, "limit_reached", fmt.Sprintf("This job can create at most %d issues (%d already created, requested %d). Leave anything else in a comment or handover note.", row.Limit, row.Used, count))
	}
	return q.Exec(ctx, `UPDATE agent_jobs SET issues_created = issues_created + ? WHERE id = ?`, count, a.JobID)
}

func isAgentUser(ctx context.Context, q *store.Q, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	var kind string
	if err := q.Get(ctx, &kind, `SELECT kind FROM users WHERE id = ?`, userID); store.NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return kind == "agent", nil
}

// checkFoundIssueChange prevents a job key from moving an issue it created itself out of
// backlog or assigning it to an agent when projects.agents_found is 'backlog' (except sub-issues
// of the job's own issue and the top team agent in a talk).
func checkFoundIssueChange(ctx context.Context, q *store.Q, a Actor, p Project, before, after Issue, isNew bool) error {
	if a.JobID == "" || p.AgentsFound != foundBacklog {
		return nil
	}
	jc, ok, err := loadActorJobContext(ctx, q, a.JobID)
	if err != nil || !ok || jc.IsTopTalk {
		return err
	}
	if sub, err := isParentChainTo(ctx, q, deref(after.ParentID), deref(jc.IssueID)); err != nil || sub {
		return err
	}
	if isNew {
		if after.AssigneeID != nil {
			if ag, err := isAgentUser(ctx, q, *after.AssigneeID); err != nil {
				return err
			} else if ag {
				return fail(403, "forbidden", "Found issues stay unassigned in the backlog in this project. Leave it unassigned and continue your work, or ask a person to triage and assign it.")
			}
		}
		return nil
	}
	if deref(before.CreatedByJobID) != a.JobID {
		return nil
	}
	if after.StatusID != before.StatusID {
		beforeCat, err := statusCategory(ctx, q, before.StatusID)
		if err != nil {
			return err
		}
		afterCat, err := statusCategory(ctx, q, after.StatusID)
		if err != nil {
			return err
		}
		if beforeCat == "backlog" && afterCat != "backlog" {
			return fail(403, "forbidden", "Found issues stay in the backlog in this project. Leave it in the backlog and continue your work, or ask a person to plan it.")
		}
	}
	if deref(after.AssigneeID) != deref(before.AssigneeID) && after.AssigneeID != nil {
		if ag, err := isAgentUser(ctx, q, *after.AssigneeID); err != nil {
			return err
		} else if ag {
			return fail(403, "forbidden", "Found issues stay unassigned in the backlog in this project. Leave it unassigned for a person to triage and assign it.")
		}
	}
	return nil
}

// queueFoundJob creates an ordinary queued job (reason "found") for a complete issue
// created by a job key when projects.agents_found is 'todo'. It does not wake the runner
// immediately so it never preempts the running job or human-assigned work.
func (s *Service) queueFoundJob(ctx context.Context, q *store.Q, p Project, is Issue, agentID string) error {
	if !p.AgentsRun || p.ArchivedAt != nil || is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil {
		return nil
	}
	setup, owner, ok, err := hasRunnerSetup(ctx, q, agentID, p)
	if err != nil || !ok || setup.RunnerID == nil {
		return err
	}
	var runnerOwner string
	if err := q.Get(ctx, &runnerOwner, `SELECT user_id FROM runners WHERE id = ?`, *setup.RunnerID); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if runnerOwner != owner {
		return nil
	}
	if lvl, err := agentProjectLevel(ctx, q, agentID, p.ID); err != nil || lvl < canWrite {
		return err
	}
	jobID := store.NewID()
	waitDetail, err := jobWaitReasonFor(ctx, q, jobID, is.ID, is.StatusID, agentID, "found", false)
	if err != nil {
		return err
	}
	now := s.clock().UnixMilli()
	if err := q.Insert(ctx, "agent_jobs",
		"id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, created_at",
		jobID, agentID, is.ID, p.ID, setup.RunnerID, setup.Program, "found", jobQueued, 0, waitDetail, now); err != nil {
		if store.Conflict(err) {
			return nil
		}
		return err
	}
	return s.publishJob(ctx, q, jobID, is.ID, p.ID, "job.changed", nil)
}

func (s *Service) foundBacklogStatus(ctx context.Context, q *store.Q, a Actor, p Project, parentRef string) (string, error) {
	if a.JobID == "" || p.AgentsFound != foundBacklog {
		return "", nil
	}
	jc, ok, err := loadActorJobContext(ctx, q, a.JobID)
	if err != nil || !ok || jc.IsTopTalk {
		return "", err
	}
	parentID := strings.TrimSpace(parentRef)
	if parentID != "" {
		if resolved, err := s.issueID(ctx, q, a, p.WorkspaceID, parentID); err == nil {
			parentID = resolved
		}
	}
	if sub, err := isParentChainTo(ctx, q, parentID, deref(jc.IssueID)); err != nil || sub {
		return "", err
	}
	return firstBacklog(ctx, q, p.ID)
}

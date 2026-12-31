package service

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/emresimseeek/kura/internal/buildenv"
	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	defaultBuildPlaces  = 1
	maxBuildPlacesLimit = 8
	defaultBuildMinutes = 10
	maxBuildMinutes     = 60
	maxBuildSetupBytes  = 16 << 10
	maxBuildOrderItems  = 100
)

// ProjectEnvVar is one non-secret dummy environment variable passed only to build workers.
type ProjectEnvVar struct {
	ProjectID string  `db:"project_id" json:"-"`
	Name      string  `db:"name" json:"name"`
	Value     string  `db:"value" json:"value"`
	UpdatedBy *string `db:"updated_by" json:"updated_by"`
	UpdatedAt int64   `db:"updated_at" json:"updated_at"`
}

// ProjectEnvInput sets the value of a dummy environment variable.
type ProjectEnvInput struct {
	Value string `json:"value"`
}

// AgentBuild records one build/test execution reported by a runner (never contains output).
type AgentBuild struct {
	ID        string  `db:"id" json:"id"`
	JobID     string  `db:"job_id" json:"job_id"`
	IssueID   *string `db:"issue_id" json:"issue_id"`
	IssueKey  string  `db:"issue_key" json:"issue_key"`
	ProjectID string  `db:"project_id" json:"project_id"`
	RunnerID  *string `db:"runner_id" json:"runner_id"`
	Command   string  `db:"command" json:"command"`
	State     string  `db:"state" json:"state" enum:"waiting,running,done,failed,time,stopped"`
	SortOrder int64   `db:"sort_order" json:"sort_order"`
	QueuedAt  int64   `db:"queued_at" json:"queued_at"`
	StartedAt *int64  `db:"started_at" json:"started_at"`
	EndedAt   *int64  `db:"ended_at" json:"ended_at"`
	ExitCode  *int64  `db:"exit_code" json:"exit_code"`
}

// RunnerBuildReport is one state snapshot posted by a runner to POST /runner/builds.
type RunnerBuildReport struct {
	ID        string `json:"id"`
	JobID     string `json:"job_id"`
	IssueID   string `json:"issue_id"`
	Command   string `json:"command"`
	State     string `json:"state" enum:"waiting,running,done,failed,time,stopped"`
	SortOrder int64  `json:"sort_order"`
	QueuedAt  int64  `json:"queued_at"`
	StartedAt *int64 `json:"started_at,omitempty"`
	EndedAt   *int64 `json:"ended_at,omitempty"`
	ExitCode  *int64 `json:"exit_code,omitempty"`
}

// RunnerBuildsInput wraps build status reports from a runner.
type RunnerBuildsInput struct {
	Builds []RunnerBuildReport `json:"builds"`
}

// OrderBuildsInput sets the build priority order of issues in one project.
type OrderBuildsInput struct {
	TaskIDs []string `json:"task_ids"`
}

// ListProjectEnv returns all dummy environment variables of a project to anyone with write access.
func (s *Service) ListProjectEnv(ctx context.Context, a Actor, projectID string) ([]ProjectEnvVar, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canWrite); err != nil {
		return nil, err
	}
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	out := []ProjectEnvVar{}
	err := q.Select(ctx, &out, `SELECT project_id, name, value, updated_by, updated_at FROM project_env WHERE project_id = ? ORDER BY name`, projectID)
	return out, err
}

// SetProjectEnv creates or updates one dummy environment variable.
// Requires manage rights in a browser session.
func (s *Service) SetProjectEnv(ctx context.Context, a Actor, projectID, name string, in ProjectEnvInput) (ProjectEnvVar, error) {
	var out ProjectEnvVar
	if err := a.Person(); err != nil {
		return out, err
	}
	name = strings.TrimSpace(name)
	if err := buildenv.Check(name, in.Value); err != nil {
		return out, invalid(err.Error())
	}
	now := s.clock().UnixMilli()
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		if _, err := s.project(ctx, q, a, projectID, canManage); err != nil {
			return err
		}
		var rows []struct {
			Name  string `db:"name"`
			Value string `db:"value"`
		}
		if err := q.Select(ctx, &rows, `SELECT name, value FROM project_env WHERE project_id = ?`, projectID); err != nil {
			return err
		}
		exists := false
		totalBytes := len(name) + len(in.Value)
		for _, r := range rows {
			if r.Name == name {
				exists = true
				continue
			}
			totalBytes += len(r.Name) + len(r.Value)
		}
		if !exists && len(rows) >= buildenv.MaxEntries {
			return fail(http.StatusConflict, "limit_reached", "At most 100 environment variables per project")
		}
		if totalBytes > buildenv.MaxTotalBytes {
			return invalid("Total project environment variables cannot exceed 64 KB (65536 bytes)")
		}
		if err := q.Exec(ctx, `INSERT INTO project_env (project_id, name, value, updated_by, updated_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (project_id, name) DO UPDATE SET value = excluded.value, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
			projectID, name, in.Value, optional(a.UserID), now); err != nil {
			return err
		}
		out = ProjectEnvVar{
			ProjectID: projectID,
			Name:      name,
			Value:     in.Value,
			UpdatedBy: optional(a.UserID),
			UpdatedAt: now,
		}
		return s.audit(ctx, q, a, "project_env.set", "project", projectID, map[string]any{"name": name})
	})
	return out, err
}

// DeleteProjectEnv removes one dummy environment variable.
// Requires manage rights in a browser session.
func (s *Service) DeleteProjectEnv(ctx context.Context, a Actor, projectID, name string) error {
	if err := a.Person(); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		if _, err := s.project(ctx, q, a, projectID, canManage); err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `DELETE FROM project_env WHERE project_id = ? AND name = ?`, projectID, name)
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotFound
		}
		return s.audit(ctx, q, a, "project_env.deleted", "project", projectID, map[string]any{"name": name})
	})
}

func handoffProjectEnv(ctx context.Context, q *store.Q, projectID string) (map[string]string, error) {
	var rows []ProjectEnvVar
	if err := q.Select(ctx, &rows, `SELECT project_id, name, value, updated_by, updated_at FROM project_env WHERE project_id = ? ORDER BY name`, projectID); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(rows))
	total := 0
	for _, r := range rows {
		if buildenv.Check(r.Name, r.Value) != nil {
			continue
		}
		if total+len(r.Name)+len(r.Value) > buildenv.MaxTotalBytes {
			break
		}
		out[r.Name] = r.Value
		total += len(r.Name) + len(r.Value)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// RecordRunnerBuilds stores build queue and result rows reported by a runner (without output).
func (s *Service) RecordRunnerBuilds(ctx context.Context, ra RunnerActor, in RunnerBuildsInput) error {
	if len(in.Builds) > 100 {
		return invalid("At most 100 build reports at once")
	}
	if len(in.Builds) == 0 {
		return nil
	}
	now := s.clock().UnixMilli()
	type pubItem struct {
		projectID string
		issueID   *string
		id        string
	}
	var toPublish []pubItem
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		for _, b := range in.Builds {
			id, err := line("Build ID", b.ID, 1, 128)
			if err != nil {
				return err
			}
			if !oneOf(b.State, "waiting", "running", "done", "failed", "time", "stopped") {
				return invalid("Unknown build state")
			}
			cmd, err := line("Command", b.Command, 1, 500)
			if err != nil {
				return err
			}
			var job struct {
				ID        string  `db:"id"`
				ProjectID string  `db:"project_id"`
				IssueID   *string `db:"issue_id"`
				RunnerID  *string `db:"runner_id"`
			}
			if err := q.Get(ctx, &job, `SELECT id, project_id, issue_id, runner_id FROM agent_jobs WHERE id = ?`, b.JobID); store.NotFound(err) {
				continue
			} else if err != nil {
				return err
			}
			if deref(job.RunnerID) != ra.RunnerID {
				continue
			}
			queuedAt := b.QueuedAt
			if queuedAt <= 0 {
				queuedAt = now
			}
			if err := q.Exec(ctx, `INSERT INTO agent_builds (id, job_id, issue_id, project_id, runner_id, command, state, sort_order, queued_at, started_at, ended_at, exit_code)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (id) DO UPDATE SET
					state = excluded.state,
					sort_order = excluded.sort_order,
					started_at = COALESCE(excluded.started_at, agent_builds.started_at),
					ended_at = COALESCE(excluded.ended_at, agent_builds.ended_at),
					exit_code = COALESCE(excluded.exit_code, agent_builds.exit_code)
				WHERE agent_builds.runner_id = excluded.runner_id AND agent_builds.state IN ('waiting', 'running')`,
				id, job.ID, job.IssueID, job.ProjectID, ra.RunnerID, cmd, b.State, max(b.SortOrder, 0), queuedAt, b.StartedAt, b.EndedAt, b.ExitCode); err != nil {
				return err
			}
			toPublish = append(toPublish, pubItem{projectID: job.ProjectID, issueID: job.IssueID, id: id})
		}
		for _, p := range toPublish {
			if err := s.publishBuildChanged(ctx, q, p.projectID, p.issueID, p.id, ra.RunnerID); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

const agentBuildSelect = `SELECT b.id, b.job_id, b.issue_id,
	COALESCE(p.key || '-' || i.number, '') AS issue_key,
	b.project_id, b.runner_id, b.command, b.state, b.sort_order, b.queued_at, b.started_at, b.ended_at, b.exit_code
	FROM agent_builds b
	JOIN projects p ON p.id = b.project_id
	LEFT JOIN issues i ON i.id = b.issue_id `

// RunnerBuilds lists recent and active builds on a runner owned by the caller.
func (s *Service) RunnerBuilds(ctx context.Context, a Actor, runnerID string) ([]AgentBuild, error) {
	if a.UserID == "" {
		return nil, errSignIn
	}
	q := s.DB.Q()
	r, err := s.loadRunner(ctx, q, runnerID)
	if err != nil {
		return nil, err
	}
	if r.UserID != a.UserID {
		return nil, errNotFound
	}
	out := []AgentBuild{}
	err = q.Select(ctx, &out, agentBuildSelect+`WHERE b.runner_id = ? ORDER BY CASE b.state WHEN 'running' THEN 0 WHEN 'waiting' THEN 1 ELSE 2 END, b.sort_order, b.queued_at DESC, b.id DESC LIMIT 100`, runnerID)
	return out, err
}

// ProjectBuilds lists recent and active builds for a project visible to the caller.
func (s *Service) ProjectBuilds(ctx context.Context, a Actor, projectID string) ([]AgentBuild, error) {
	q := s.DB.Q()
	if _, err := s.project(ctx, q, a, projectID, canRead); err != nil {
		return nil, err
	}
	var bf filter
	bf.add("b.project_id = ?", projectID)
	if err := s.outsideIssueFilter(ctx, q, a, &bf, "b.issue_id"); err != nil {
		return nil, err
	}
	out := []AgentBuild{}
	err := q.Select(ctx, &out, agentBuildSelect+`WHERE `+bf.String()+` ORDER BY CASE b.state WHEN 'running' THEN 0 WHEN 'waiting' THEN 1 ELSE 2 END, b.sort_order, b.queued_at DESC, b.id DESC LIMIT 100`, bf.args...)
	return out, err
}

// OrderBuilds reorders waiting builds for issues of one project.
// Only the top agent of that project's team tree may call this.
func (s *Service) OrderBuilds(ctx context.Context, a Actor, projectID string, taskRefs []string) ([]string, error) {
	if a.UserID == "" {
		return nil, errSignIn
	}
	if a.outsideConfined() {
		return nil, errOutsideScope
	}
	if len(taskRefs) > maxBuildOrderItems {
		return nil, invalid("At most 100 task IDs allowed")
	}
	var resolved []string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		acc, err := s.project(ctx, q, a, projectID, canWrite)
		if err != nil {
			return err
		}
		callerMain, err := mainAgent(ctx, q, a.UserID)
		if err != nil {
			return err
		}
		isTop, err := isTopTeamAgent(ctx, q, projectID, callerMain)
		if err != nil {
			return err
		}
		if !isTop {
			return fail(http.StatusForbidden, "forbidden", "Only the top agent of the project team may reorder builds")
		}
		resolved, err = s.saveBuildOrder(ctx, q, a, projectID, acc.Project.Key, taskRefs)
		return err
	})
	return resolved, err
}

// OrderProjectBuilds reorders waiting builds for issues of one project.
// Only people who can manage the project may call this in a browser session.
func (s *Service) OrderProjectBuilds(ctx context.Context, a Actor, projectID string, taskRefs []string) ([]string, error) {
	if err := a.Person(); err != nil {
		return nil, err
	}
	if len(taskRefs) > maxBuildOrderItems {
		return nil, invalid("At most 100 task IDs allowed")
	}
	var resolved []string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockProject(ctx, q, projectID); err != nil {
			return err
		}
		acc, err := s.project(ctx, q, a, projectID, canManage)
		if err != nil {
			return err
		}
		resolved, err = s.saveBuildOrder(ctx, q, a, projectID, acc.Project.Key, taskRefs)
		return err
	})
	return resolved, err
}

func (s *Service) saveBuildOrder(ctx context.Context, q *store.Q, a Actor, projectID, projectKey string, taskRefs []string) ([]string, error) {
	var resolved []string
	seen := map[string]bool{}
	for _, ref := range taskRefs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		var isID string
		err := q.Get(ctx, &isID, `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id
			WHERE i.project_id = ? AND i.deleted_at IS NULL AND (i.id = ? OR UPPER(p.key || '-' || i.number) = UPPER(?))`,
			projectID, ref, ref)
		if store.NotFound(err) {
			return nil, invalid(fmt.Sprintf("Issue %q does not belong to project %s", ref, projectKey))
		}
		if err != nil {
			return nil, err
		}
		if !seen[isID] {
			seen[isID] = true
			resolved = append(resolved, isID)
		}
	}
	if resolved == nil {
		resolved = []string{}
	}
	if err := q.Exec(ctx, `UPDATE projects SET build_order = ? WHERE id = ?`, toJSON(resolved), projectID); err != nil {
		return nil, err
	}
	for idx, isID := range resolved {
		if err := q.Exec(ctx, `UPDATE agent_builds SET sort_order = ? WHERE project_id = ? AND issue_id = ? AND state = 'waiting'`, idx+1, projectID, isID); err != nil {
			return nil, err
		}
	}
	var runnerIDs []string
	if err := q.Select(ctx, &runnerIDs, `SELECT DISTINCT runner_id FROM agent_jobs WHERE project_id = ? AND runner_id IS NOT NULL AND state IN ('queued', 'running')`, projectID); err != nil {
		return nil, err
	}
	var buildRunnerIDs []string
	if err := q.Select(ctx, &buildRunnerIDs, `SELECT DISTINCT runner_id FROM agent_builds WHERE project_id = ? AND runner_id IS NOT NULL AND state IN ('waiting', 'running')`, projectID); err != nil {
		return nil, err
	}
	s.wakeRunners(q, runnerIDs...)
	if len(buildRunnerIDs) == 0 {
		if err := s.publishBuildChanged(ctx, q, projectID, nil, "", ""); err != nil {
			return nil, err
		}
	} else {
		for _, rid := range buildRunnerIDs {
			if err := s.publishBuildChanged(ctx, q, projectID, nil, "", rid); err != nil {
				return nil, err
			}
		}
	}
	return resolved, s.audit(ctx, q, a, "builds.ordered", "project", projectID, map[string]any{"count": len(resolved)})
}

func buildOrderForRunner(ctx context.Context, q *store.Q, runnerID string) (map[string][]string, error) {
	var rows []struct {
		Key        string `db:"key"`
		BuildOrder string `db:"build_order"`
	}
	if err := q.Select(ctx, &rows, `SELECT DISTINCT p.key, p.build_order FROM projects p
		JOIN agent_jobs j ON j.project_id = p.id
		WHERE j.runner_id = ? AND j.state IN ('queued', 'running')`, runnerID); err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(rows))
	for _, r := range rows {
		ord := fromJSON[[]string](r.BuildOrder)
		if len(ord) > 0 {
			out[r.Key] = ord
		}
	}
	return out, nil
}

func projectBuildNoWorker(ctx context.Context, q *store.Q, p Project) bool {
	if !p.AgentsBuild {
		return false
	}
	var hasReady bool
	err := q.Get(ctx, &hasReady, `SELECT EXISTS (
		SELECT 1 FROM runners r
		JOIN agent_setups st ON st.runner_id = r.id
		JOIN projects p ON p.id = ?
		JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = st.agent_id
		LEFT JOIN team_nodes tn ON tn.project_id = p.id AND tn.agent_id = st.agent_id
		WHERE st.enabled AND r.build_ready
			AND (tn.id IS NOT NULL OR `+levelSQL+` >= ?)
	)`, p.ID, canWrite)
	if err != nil {
		return false
	}
	return !hasReady
}

func (s *Service) publishBuildChanged(ctx context.Context, q *store.Q, projectID string, issueID *string, buildID, runnerID string) error {
	var wsID string
	if err := q.Get(ctx, &wsID, `SELECT workspace_id FROM projects WHERE id = ?`, projectID); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	audience, err := s.audience(ctx, q, wsID, projectID)
	if err != nil {
		return err
	}
	s.publish(q, live.Message{Kind: "build.changed", WorkspaceID: wsID, ProjectID: projectID, IssueID: deref(issueID), ID: buildID, RunnerID: runnerID}, audience)
	return nil
}

func (s *Service) stopOpenJobBuilds(ctx context.Context, q *store.Q, j AgentJob, now int64) error {
	n, err := q.ExecN(ctx, `UPDATE agent_builds SET state = 'stopped', ended_at = COALESCE(ended_at, ?) WHERE job_id = ? AND state IN ('waiting', 'running')`, now, j.ID)
	if err != nil {
		return err
	}
	if n > 0 {
		return s.publishBuildChanged(ctx, q, j.ProjectID, j.IssueID, "", deref(j.RunnerID))
	}
	return nil
}

func runnerBuildReady(ctx context.Context, q *store.Q, runnerID *string) (bool, error) {
	if runnerID == nil || *runnerID == "" {
		return false, nil
	}
	var ready bool
	if err := q.Get(ctx, &ready, `SELECT build_ready FROM runners WHERE id = ?`, *runnerID); store.NotFound(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return ready, nil
}

func slicesEqualStrings(a, b []string) bool {
	return slices.Equal(a, b)
}

func buildOrdersEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if !slicesEqualStrings(va, b[k]) {
			return false
		}
	}
	return true
}

package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	noticeRunnerSignedOut = "runner.signed_out"
	noticeRunnerAway      = "runner.away"
	noticeRunnerDiskLow   = "runner.disk_low"
	noticeRunnerUnpushed  = "runner.unpushed"
	noticeBrainPending    = "runner.brain_pending"
	noticeRunnerLimit     = "runner.limit_reached"

	maxUnpushedWorktrees = 50

	waitCauseSignedOut      = "signed_out"
	waitCauseProgramMissing = "program_missing"
	waitCauseSandbox        = "sandbox"
	waitCauseLimit          = "limit"
	waitCauseDayLimit       = "day_limit"
	waitCauseMonthLimit     = "month_limit"
	waitCauseRunnerGone     = "runner_gone"
	waitCauseRunnerDeleted  = "runner_deleted"
)

var programLimitBackoff = []time.Duration{
	15 * time.Minute,
	30 * time.Minute,
	60 * time.Minute,
	120 * time.Minute,
}

// UnpushedWorktree describes a worktree on a runner that holds local changes or commits not pushed yet.
type UnpushedWorktree struct {
	IssueKey string `json:"issue_key"`
	Branch   string `json:"branch,omitempty"`
	Reason   string `json:"reason"`
	Bytes    int64  `json:"bytes"`
	Commits  int    `json:"commits,omitempty"`
	// RemovesAt is set by the server and ignored from runners.
	RemovesAt *int64 `json:"removes_at,omitempty" doc:"When Kura removes the copy by itself. Set for work whose issue is done and whose pull request is merged"`
}

// AgentNeed is an actionable runner, program, proposal, or brain item waiting on the caller.
// It is returned beside issue items in NeedsYou and Report and leaves the list once resolved.
type AgentNeed struct {
	Kind       string `json:"kind" enum:"signed_out,runner_away,disk_low,unpushed,proposal,brain_change,team_idle"`
	ID         string `json:"id"`
	ProjectID  string `json:"project_id,omitempty"`
	RunnerID   string `json:"runner_id,omitempty"`
	RunnerName string `json:"runner_name,omitempty"`
	AgentID    string `json:"agent_id,omitempty"`
	IssueID    string `json:"issue_id,omitempty"`
	IssueKey   string `json:"issue_key,omitempty"`
	Program    string `json:"program,omitempty"`
	Title      string `json:"title,omitempty"`
	Commits    int    `json:"commits,omitempty"`
	Reason     string `json:"reason"`
	NextStep   string `json:"next_step"`
	Since      int64  `json:"since"`
}

type runnerProgramState struct {
	RunnerID            string `db:"runner_id"`
	Program             string `db:"program"`
	SignedOut           bool   `db:"signed_out"`
	SignedOutAt         *int64 `db:"signed_out_at"`
	SignedOutNotifiedAt *int64 `db:"signed_out_notified_at"`
	SignedOutHits       int64  `db:"signed_out_hits"`
	SignedOutUntil      *int64 `db:"signed_out_until"`
	LimitUntil          *int64 `db:"limit_until"`
	LimitHits           int64  `db:"limit_hits"`
	LimitDetail         string `db:"limit_detail"`
	UpdatedAt           int64  `db:"updated_at"`
}

type jobNeedInfo struct {
	Reason    string
	WaitCause string
	Detail    string
	NextStep  string
	Since     int64
}

func waitProgramMissingDetail(program string) string {
	return "Waiting: " + program + " is not installed on this runner"
}

func waitProgramSignedOutDetail(program string) string {
	return "Waiting: " + program + " is signed out on this runner"
}

func waitProgramLimitDetail(program, detail string) string {
	if detail != "" {
		return detail
	}
	return "Waiting: " + program + " reached its usage limit"
}

func isProgramWaitCause(cause string) bool {
	return oneOf(cause, waitCauseSignedOut, waitCauseProgramMissing, waitCauseSandbox, waitCauseLimit)
}

func isLimitWaitCause(cause string) bool {
	return oneOf(cause, waitCauseDayLimit, waitCauseMonthLimit)
}

func cleanUnpushedWorktrees(in []UnpushedWorktree) (string, []UnpushedWorktree, error) {
	if len(in) > maxUnpushedWorktrees {
		return "", nil, invalid("Too many unpushed worktrees reported")
	}
	out := make([]UnpushedWorktree, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, w := range in {
		key, err := line("Issue key", w.IssueKey, 1, 40)
		if err != nil {
			return "", nil, err
		}
		branch, err := line("Branch", w.Branch, 0, 200)
		if err != nil {
			return "", nil, err
		}
		if seen[key+" "+branch] {
			continue
		}
		seen[key+" "+branch] = true
		reason, err := line("Unpushed reason", w.Reason, 0, 200)
		if err != nil {
			return "", nil, err
		}
		if w.Bytes < 0 {
			return "", nil, invalid("unpushed_worktrees bytes must not be negative")
		}
		if w.Commits < 0 {
			return "", nil, invalid("unpushed_worktrees commits must not be negative")
		}
		out = append(out, UnpushedWorktree{IssueKey: key, Branch: branch, Reason: reason, Bytes: w.Bytes, Commits: w.Commits})
	}
	return toJSON(out), out, nil
}

func fillRunnerProgramStates(ctx context.Context, q *store.Q, runners []Runner, now int64) error {
	if len(runners) == 0 {
		return nil
	}
	ids := make([]string, len(runners))
	byID := make(map[string]*Runner, len(runners))
	for i := range runners {
		ids[i] = runners[i].ID
		byID[runners[i].ID] = &runners[i]
	}
	var states []runnerProgramState
	if err := q.SelectIn(ctx, &states, `SELECT runner_id, program, signed_out, signed_out_at, signed_out_notified_at,
		signed_out_hits, signed_out_until, limit_until, limit_hits, limit_detail, updated_at
		FROM runner_program_states WHERE runner_id IN (?)`, ids); err != nil {
		return err
	}
	for _, st := range states {
		r := byID[st.RunnerID]
		if r == nil {
			continue
		}
		if r.Programs == nil {
			r.Programs = map[string]RunnerProgram{}
		}
		p := r.Programs[st.Program]
		if st.SignedOut {
			p.SignedIn = false
			p.SignedOut = true
			if st.SignedOutAt != nil {
				at := *st.SignedOutAt
				p.SignedOutAt = &at
			}
		}
		if st.LimitUntil != nil && *st.LimitUntil > now {
			u := *st.LimitUntil
			p.LimitUntil = &u
		}
		r.Programs[st.Program] = p
	}
	return nil
}

func loadRunnerProgramState(ctx context.Context, q *store.Q, runnerID, program string) (runnerProgramState, bool, error) {
	var st runnerProgramState
	err := q.Get(ctx, &st, `SELECT runner_id, program, signed_out, signed_out_at, signed_out_notified_at,
		signed_out_hits, signed_out_until, limit_until, limit_hits, limit_detail, updated_at
		FROM runner_program_states WHERE runner_id = ? AND program = ?`, runnerID, program)
	if store.NotFound(err) {
		return runnerProgramState{}, false, nil
	}
	if err != nil {
		return runnerProgramState{}, false, err
	}
	return st, true, nil
}

// programWaitReason returns why a queued job for program on runner cannot be handed out yet.
// Empty runner.Programs means the runner has not reported installed programs yet (so only
// server-side runner_program_states apply).
func programWaitReason(ctx context.Context, q *store.Q, runner Runner, program string, now int64) (waitDetail, waitCause string, wakeAt int64, needNotify bool, err error) {
	st, hasState, err := loadRunnerProgramState(ctx, q, runner.ID, program)
	if err != nil {
		return "", "", 0, false, err
	}
	if len(runner.Programs) > 0 {
		p, ok := runner.Programs[program]
		if !ok || p.Version == "" {
			return waitProgramMissingDetail(program), waitCauseProgramMissing, 0, false, nil
		}
		if p.SandboxOK != nil && !*p.SandboxOK {
			detail := firstNonEmpty(p.SandboxDetail, "Sandbox is unavailable on this runner; apply runner/seccomp-bwrap.json (and runner/apparmor-kura-runner on Ubuntu 24.04+).")
			return detail, waitCauseSandbox, 0, false, nil
		}
		if !p.SignedIn {
			return waitProgramSignedOutDetail(program), waitCauseSignedOut, 0, !hasState || st.SignedOutNotifiedAt == nil, nil
		}
	}
	if hasState && st.SignedOut {
		return waitProgramSignedOutDetail(program), waitCauseSignedOut, 0, st.SignedOutNotifiedAt == nil, nil
	}
	if hasState && st.LimitUntil != nil && *st.LimitUntil > now {
		return waitProgramLimitDetail(program, st.LimitDetail), waitCauseLimit, *st.LimitUntil, false, nil
	}
	return "", "", 0, false, nil
}

// markProgramSignedOut records that a job ended because its program is signed out. The
// sign-in check of a program can keep saying yes for a login that the provider refuses, so
// from the second time in a row on, the report of the runner counts only after a pause.
func (s *Service) markProgramSignedOut(ctx context.Context, q *store.Q, runnerID, runnerOwner, runnerName, program, detail string, now int64) error {
	if !slices.Contains(runnerPrograms, program) {
		return nil
	}
	st, has, err := loadRunnerProgramState(ctx, q, runnerID, program)
	if err != nil {
		return err
	}
	shouldNotify := !has || st.SignedOutNotifiedAt == nil
	var notifiedAt *int64
	if has {
		notifiedAt = st.SignedOutNotifiedAt
	}
	if shouldNotify {
		n := now
		notifiedAt = &n
	}
	signedOutAt := now
	if has && st.SignedOutAt != nil {
		signedOutAt = *st.SignedOutAt
	}
	hits := st.SignedOutHits + 1
	var until *int64
	if hits > 1 {
		u := now + programLimitBackoff[min(int(hits)-2, len(programLimitBackoff)-1)].Milliseconds()
		until = &u
	}
	if err := q.Exec(ctx, `INSERT INTO runner_program_states (runner_id, program, signed_out, signed_out_at, signed_out_notified_at, signed_out_hits, signed_out_until, limit_until, limit_hits, limit_detail, updated_at)
		VALUES (?, ?, TRUE, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (runner_id, program) DO UPDATE SET
			signed_out = TRUE,
			signed_out_at = excluded.signed_out_at,
			signed_out_notified_at = excluded.signed_out_notified_at,
			signed_out_hits = excluded.signed_out_hits,
			signed_out_until = excluded.signed_out_until,
			updated_at = excluded.updated_at`,
		runnerID, program, signedOutAt, notifiedAt, hits, until, st.LimitUntil, st.LimitHits, st.LimitDetail, now); err != nil {
		return err
	}
	if shouldNotify {
		return s.addNotice(ctx, q, runnerOwner, noticeRunnerSignedOut, map[string]any{
			"runner_id": runnerID,
			"runner":    runnerName,
			"program":   program,
			"detail":    firstNonEmpty(detail, waitProgramSignedOutDetail(program)),
		})
	}
	return nil
}

func (s *Service) recordProgramLimit(ctx context.Context, q *store.Q, runnerID, program, detail string, until *int64, now int64) (int64, error) {
	if slices.Contains(runnerPrograms, program) {
		st, has, err := loadRunnerProgramState(ctx, q, runnerID, program)
		if err != nil {
			return 0, err
		}
		// Reset notice deduplication when the previous limit was already lifted or expired.
		if !has || st.LimitUntil == nil || *st.LimitUntil <= now {
			if err := clearLimitNotice(ctx, q, waitCauseLimit, programLimitNoticeScope(runnerID, program, "")); err != nil {
				return 0, err
			}
		}
		if until != nil && *until > now {
			next := *until
			if err := q.Exec(ctx, `INSERT INTO runner_program_states (runner_id, program, signed_out, limit_until, limit_hits, limit_detail, updated_at)
				VALUES (?, ?, FALSE, ?, 0, ?, ?)
				ON CONFLICT (runner_id, program) DO UPDATE SET
					limit_until = excluded.limit_until,
					limit_detail = excluded.limit_detail,
					updated_at = excluded.updated_at`,
				runnerID, program, next, detail, now); err != nil {
				return 0, err
			}
			return next, nil
		}
		var hits int64
		if has {
			hits = st.LimitHits
		}
		idx := min(int(hits), len(programLimitBackoff)-1)
		next := now + programLimitBackoff[idx].Milliseconds()
		if err := q.Exec(ctx, `INSERT INTO runner_program_states (runner_id, program, signed_out, limit_until, limit_hits, limit_detail, updated_at)
			VALUES (?, ?, FALSE, ?, ?, ?, ?)
			ON CONFLICT (runner_id, program) DO UPDATE SET
				limit_until = excluded.limit_until,
				limit_hits = excluded.limit_hits,
				limit_detail = excluded.limit_detail,
				updated_at = excluded.updated_at`,
			runnerID, program, next, hits+1, detail, now); err != nil {
			return 0, err
		}
		return next, nil
	}
	if until != nil && *until > now {
		return *until, nil
	}
	return now + programLimitBackoff[0].Milliseconds(), nil
}

func resetProgramAfterSuccess(ctx context.Context, q *store.Q, runnerID, program string, now int64) error {
	if !slices.Contains(runnerPrograms, program) {
		return nil
	}
	if err := clearLimitNotice(ctx, q, waitCauseLimit, programLimitNoticeScope(runnerID, program, "")); err != nil {
		return err
	}
	if err := q.Exec(ctx, `UPDATE runner_program_states
		SET signed_out = FALSE, signed_out_at = NULL, signed_out_notified_at = NULL,
			signed_out_hits = 0, signed_out_until = NULL, limit_until = NULL, limit_hits = 0, limit_detail = '', updated_at = ?
		WHERE runner_id = ? AND program = ?`, now, runnerID, program); err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE agent_jobs SET detail = '', wait_cause = '', not_before = NULL
		WHERE runner_id = ? AND state = 'queued' AND handed_at IS NULL AND wait_cause = ? AND (
			program = ? OR EXISTS (
				SELECT 1 FROM agent_setups st WHERE st.agent_id = agent_jobs.agent_id AND st.fallback_program = ?
			)
		)`, runnerID, waitCauseLimit, program, program)
}

func (s *Service) clearProgramWaitJobs(ctx context.Context, q *store.Q, runnerID, program string, fallbackReady bool) error {
	var jobs []struct {
		ID        string  `db:"id"`
		IssueID   *string `db:"issue_id"`
		TalkID    *string `db:"talk_id"`
		ProjectID string  `db:"project_id"`
	}
	if fallbackReady {
		if err := q.Select(ctx, &jobs, `SELECT id, issue_id, talk_id, project_id FROM agent_jobs
			WHERE runner_id = ? AND state = 'queued' AND (
				(program = ? AND wait_cause IN (?, ?))
				OR (wait_cause IN (?, ?, ?) AND EXISTS (
					SELECT 1 FROM agent_setups st WHERE st.agent_id = agent_jobs.agent_id AND st.fallback_program = ?
				))
			)`,
			runnerID, program, waitCauseSignedOut, waitCauseProgramMissing, waitCauseSignedOut, waitCauseProgramMissing, waitCauseLimit, program); err != nil {
			return err
		}
	} else {
		if err := q.Select(ctx, &jobs, `SELECT id, issue_id, talk_id, project_id FROM agent_jobs
			WHERE runner_id = ? AND state = 'queued' AND wait_cause IN (?, ?) AND (
				program = ? OR EXISTS (
					SELECT 1 FROM agent_setups st WHERE st.agent_id = agent_jobs.agent_id AND st.fallback_program = ?
				)
			)`,
			runnerID, waitCauseSignedOut, waitCauseProgramMissing, program, program); err != nil {
			return err
		}
	}
	for _, j := range jobs {
		if err := q.Exec(ctx, `UPDATE agent_jobs SET detail = '', wait_cause = '', not_before = NULL WHERE id = ?`, j.ID); err != nil {
			return err
		}
		if err := s.publishJobTarget(ctx, q, j.ID, j.IssueID, j.TalkID, j.ProjectID, "job.changed", nil); err != nil {
			return err
		}
	}
	if len(jobs) > 0 {
		s.wakeRunners(q, runnerID)
	}
	return nil
}

// allowSignedInProgram lets the jobs of a program go on, unless its login was refused so
// often that they have to wait until signed_out_until.
func (s *Service) allowSignedInProgram(ctx context.Context, q *store.Q, runnerID, program string, now int64) error {
	n, err := q.ExecN(ctx, `UPDATE runner_program_states
		SET signed_out = FALSE, signed_out_at = NULL, signed_out_until = NULL, updated_at = ?
		WHERE runner_id = ? AND program = ? AND signed_out AND (signed_out_until IS NULL OR signed_out_until <= ?)`,
		now, runnerID, program, now)
	if err != nil {
		return err
	}
	if n > 0 {
		s.wakeRunners(q, runnerID)
	}
	st, _, err := loadRunnerProgramState(ctx, q, runnerID, program)
	if err != nil || st.SignedOut {
		return err
	}
	return s.clearProgramWaitJobs(ctx, q, runnerID, program, n > 0)
}

func (s *Service) clearSandboxWaitJobs(ctx context.Context, q *store.Q, runnerID, program string) error {
	var jobs []struct {
		ID        string  `db:"id"`
		IssueID   *string `db:"issue_id"`
		TalkID    *string `db:"talk_id"`
		ProjectID string  `db:"project_id"`
	}
	if err := q.Select(ctx, &jobs, `SELECT id, issue_id, talk_id, project_id FROM agent_jobs
		WHERE runner_id = ? AND state = 'queued' AND wait_cause = ? AND (
			program = ? OR EXISTS (
				SELECT 1 FROM agent_setups st WHERE st.agent_id = agent_jobs.agent_id AND st.fallback_program = ?
			)
		)`,
		runnerID, waitCauseSandbox, program, program); err != nil {
		return err
	}
	for _, j := range jobs {
		if err := q.Exec(ctx, `UPDATE agent_jobs SET detail = '', wait_cause = '' WHERE id = ?`, j.ID); err != nil {
			return err
		}
		if err := s.publishJobTarget(ctx, q, j.ID, j.IssueID, j.TalkID, j.ProjectID, "job.changed", nil); err != nil {
			return err
		}
	}
	if len(jobs) > 0 {
		s.wakeRunners(q, runnerID)
	}
	return nil
}

// syncRunnerPollHealth reconciles program sign-in status, disk_low, and unpushed_worktrees
// reported in a poll, emitting one notice on each new problem transition.
func (s *Service) syncRunnerPollHealth(ctx context.Context, q *store.Q, prev Runner, in RunnerPollInput, now int64) error {
	if len(in.Programs) > 0 {
		for rawName, p := range in.Programs {
			name := strings.ToLower(strings.TrimSpace(rawName))
			if !slices.Contains(runnerPrograms, name) {
				continue
			}
			if p.Version != "" && p.SignedIn {
				prevProg := prev.Programs[name]
				justInstalled := prevProg.Version == ""
				// The notice counts as told until a job of this program succeeds.
				if err := s.allowSignedInProgram(ctx, q, prev.ID, name, now); err != nil {
					return err
				}
				if justInstalled {
					if err := s.clearProgramWaitJobs(ctx, q, prev.ID, name, true); err != nil {
						return err
					}
				}
				if p.SandboxOK == nil || *p.SandboxOK {
					if err := s.clearSandboxWaitJobs(ctx, q, prev.ID, name); err != nil {
						return err
					}
				}
			} else if p.Version != "" && !p.SignedIn {
				// Record signed_out without notifying until a job actually uses this program.
				if err := q.Exec(ctx, `INSERT INTO runner_program_states (runner_id, program, signed_out, signed_out_at, updated_at)
					VALUES (?, ?, TRUE, ?, ?)
					ON CONFLICT (runner_id, program) DO UPDATE SET
						signed_out = TRUE,
						signed_out_at = COALESCE(runner_program_states.signed_out_at, excluded.signed_out_at),
						updated_at = excluded.updated_at`,
					prev.ID, name, now, now); err != nil {
					return err
				}
			}
		}
	}
	if in.DiskLow && !prev.DiskLow {
		if err := s.addNotice(ctx, q, prev.UserID, noticeRunnerDiskLow, map[string]any{
			"runner_id": prev.ID,
			"runner":    prev.Name,
		}); err != nil {
			return err
		}
	}
	if in.UnpushedWorktrees != nil {
		prevKeys := make(map[string]bool, len(prev.UnpushedWorktrees))
		for _, u := range prev.UnpushedWorktrees {
			prevKeys[u.IssueKey+" "+u.Branch] = true
		}
		var fresh []UnpushedWorktree
		for _, u := range in.UnpushedWorktrees {
			if !prevKeys[u.IssueKey+" "+u.Branch] {
				fresh = append(fresh, u)
			}
		}
		leftover, err := leftoverSince(ctx, q, prev.ID, fresh)
		if err != nil {
			return err
		}
		for _, u := range fresh {
			if _, ok := leftover[u.Branch]; ok {
				continue
			}
			if err := s.addNotice(ctx, q, prev.UserID, noticeRunnerUnpushed, map[string]any{
				"runner_id": prev.ID,
				"runner":    prev.Name,
				"issue_key": u.IssueKey,
				"reason":    u.Reason,
				"bytes":     u.Bytes,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func earliestProgramLimitWake(ctx context.Context, q *store.Q, runnerID string, now int64) (int64, error) {
	var earliest *int64
	if err := q.Get(ctx, &earliest, `SELECT MIN(ps.limit_until) FROM runner_program_states ps
		WHERE ps.runner_id = ? AND ps.limit_until > ?
			AND EXISTS (SELECT 1 FROM agent_jobs j
				LEFT JOIN agent_setups st ON st.agent_id = j.agent_id
				WHERE j.runner_id = ps.runner_id AND j.state = 'queued' AND (j.program = ps.program OR st.fallback_program = ps.program))`,
		runnerID, now); err != nil {
		return 0, err
	}
	var modelEarliest *int64
	if err := q.Get(ctx, &modelEarliest, `SELECT MIN(ml.limit_until) FROM runner_model_limits ml
		WHERE ml.runner_id = ? AND ml.limit_until > ?
			AND EXISTS (SELECT 1 FROM agent_jobs j
				LEFT JOIN agent_setups st ON st.agent_id = j.agent_id
				WHERE j.runner_id = ml.runner_id AND j.state = 'queued'
					AND ((j.program = ml.program AND j.model = ml.model) OR (st.fallback_program = ml.program AND st.fallback_model = ml.model)))`,
		runnerID, now); err != nil {
		return 0, err
	}
	var best int64
	if earliest != nil {
		best = *earliest
	}
	if modelEarliest != nil && (best == 0 || *modelEarliest < best) {
		best = *modelEarliest
	}
	return best, nil
}

// CheckMissingRunners expires silent finishing runner processes and notifies the owner once
// when a runner has not been seen for runnerMissingAfter while work runs or waits to run on it.
func (s *Service) CheckMissingRunners(ctx context.Context, now time.Time) error {
	nowMs := now.UnixMilli()
	if err := s.expireDrainingRunners(ctx, nowMs); err != nil {
		return err
	}
	before := nowMs - runnerMissingAfter.Milliseconds()
	var ids []string
	if err := s.DB.Q().Select(ctx, &ids, `SELECT r.id FROM runners r
		WHERE r.missing_notified_at IS NULL
			AND COALESCE(r.last_seen_at, r.created_at) <= ?
			AND EXISTS (SELECT 1 FROM agent_jobs j WHERE j.runner_id = r.id
				AND (j.state = 'running' OR (j.state = 'queued' AND j.detail NOT IN (?, ?, ?))))
		ORDER BY r.id`, before, waitBlocker, waitBlockerDone, waitBacklog); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Lock(ctx, "runners", id); err != nil {
				return err
			}
			var r struct {
				ID                string `db:"id"`
				UserID            string `db:"user_id"`
				Name              string `db:"name"`
				LastSeenAt        *int64 `db:"last_seen_at"`
				CreatedAt         int64  `db:"created_at"`
				MissingNotifiedAt *int64 `db:"missing_notified_at"`
				OpenJobs          int    `db:"open_jobs"`
			}
			err := q.Get(ctx, &r, `SELECT r.id, r.user_id, r.name, r.last_seen_at, r.created_at, r.missing_notified_at,
				(SELECT COUNT(*) FROM agent_jobs j WHERE j.runner_id = r.id
					AND (j.state = 'running' OR (j.state = 'queued' AND j.detail NOT IN (?, ?, ?)))) AS open_jobs
				FROM runners r WHERE r.id = ?`, waitBlocker, waitBlockerDone, waitBacklog, id)
			if store.NotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			seen := r.CreatedAt
			if r.LastSeenAt != nil {
				seen = *r.LastSeenAt
			}
			if r.MissingNotifiedAt != nil || seen > before || r.OpenJobs == 0 {
				return nil
			}
			if err := q.Exec(ctx, `UPDATE runners SET missing_notified_at = ? WHERE id = ?`, nowMs, id); err != nil {
				return err
			}
			return s.addNotice(ctx, q, r.UserID, noticeRunnerAway, map[string]any{
				"runner_id": r.ID,
				"runner":    r.Name,
				"jobs":      r.OpenJobs,
			})
		}); err != nil {
			return err
		}
	}
	return nil
}

// lateRunnerEndAllowed checks whether a late /end from the same runner and attempt is
// still safe to accept after waitGoneRunnerJobs moved the job to waiting.
// A stop, retry, or human reassignment rejects the late result.
func lateRunnerEndAllowed(ctx context.Context, q *store.Q, j AgentJob) (bool, error) {
	if j.State != jobWaiting || j.WaitCause != waitCauseRunnerGone {
		return false, nil
	}
	if j.IssueID == nil {
		return true, nil
	}
	is, err := loadIssue(ctx, q, *j.IssueID)
	if store.NotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if is.DeletedAt != nil || deref(is.AgentState) == agentStopped {
		return false, nil
	}
	if j.AgentID == nil {
		return false, nil
	}
	if is.AssigneeID != nil {
		same, err := sameAgent(ctx, q, *is.AssigneeID, *j.AgentID)
		if err != nil {
			return false, err
		}
		if same {
			return true, nil
		}
	}
	// If the issue was reassigned during the run, accept only when this job's own key made that change.
	if deref(j.KeyID) == "" {
		return false, nil
	}
	var lastKey *string
	err = q.Get(ctx, &lastKey, `SELECT api_key_id FROM events WHERE issue_id = ? AND field = 'assignee_id' ORDER BY id DESC LIMIT 1`, is.ID)
	if store.NotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return deref(lastKey) == *j.KeyID, nil
}

func (s *Service) notifyBrainPending(ctx context.Context, q *store.Q, agentID string, projectID *string, issueID *string, changeID, title string) error {
	cleanTitle := cutRunes(strings.Join(strings.Fields(title), " "), 120)
	if issueID != nil && projectID != nil {
		var p Project
		if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, *projectID); err == nil {
			return s.record(ctx, q, systemActor, issueEvent(p, *issueID, "agent.brain_pending").changed("", &agentID, &changeID))
		} else if !store.NotFound(err) {
			return err
		}
	}
	ownerID, err := agentOwner(ctx, q, agentID)
	if err != nil || ownerID == "" {
		return err
	}
	details := map[string]any{
		"agent_id":  agentID,
		"change_id": changeID,
		"title":     cleanTitle,
	}
	if projectID != nil {
		details["project_id"] = *projectID
	}
	return s.addNotice(ctx, q, ownerID, noticeBrainPending, details)
}

func jobNeedPresentation(program, runnerName, state, reason, waitCause, detail string) (needReason, outDetail, nextStep string) {
	runnerLabel := firstNonEmpty(runnerName, "its runner")
	progLabel := firstNonEmpty(program, "The program")
	if state == jobQueued && waitCause == waitCauseSignedOut {
		return "waiting", fmt.Sprintf("%s is signed out on runner %s", progLabel, runnerLabel), fmt.Sprintf("Sign in again on runner %s", runnerLabel)
	}
	if state == jobQueued && waitCause == waitCauseProgramMissing {
		return "waiting", fmt.Sprintf("%s is not installed on runner %s", progLabel, runnerLabel), fmt.Sprintf("Install %s on runner %s", progLabel, runnerLabel)
	}
	if state == jobQueued && waitCause == waitCauseSandbox {
		return "waiting", firstNonEmpty(detail, fmt.Sprintf("Sandbox is unavailable for %s on runner %s", progLabel, runnerLabel)), fmt.Sprintf("Fix the sandbox on runner %s and restart it", runnerLabel)
	}
	if state == jobWaiting {
		switch {
		case waitCause == waitCausePermissions:
			return "waiting", firstNonEmpty(detail, "GitHub App permissions are missing"), "Approve the GitHub App permissions and retry"
		case waitCause == waitCauseLeak:
			return "waiting", firstNonEmpty(detail, "Commit blocked by secret guard"), "Remove the secret or allow the path in project settings, then retry"
		case waitCause == waitCauseRepo:
			return "waiting", firstNonEmpty(detail, "Choose which repository to use for this issue"), "Choose a repository on the issue (or set no repository)"
		case waitCause == waitCauseRunnerDeleted:
			return "waiting", firstNonEmpty(detail, "The runner was deleted"), "Assign another runner to this agent"
		case oneOf(reason, "ci", "conflict") || strings.Contains(detail, "automatic attempts"):
			return "waiting", firstNonEmpty(detail, "Automatic pull request attempts were used up"), "Look at the pull request"
		default:
			return "waiting", firstNonEmpty(detail, "Job is waiting for a person"), "Retry"
		}
	}
	return "failed", firstNonEmpty(detail, "Job failed"), "Retry"
}

func issueJobNeedDetails(ctx context.Context, q *store.Q, issueIDs []string) (map[string]jobNeedInfo, error) {
	out := make(map[string]jobNeedInfo)
	if len(issueIDs) == 0 {
		return out, nil
	}
	type row struct {
		ID         string  `db:"id"`
		IssueID    string  `db:"issue_id"`
		State      string  `db:"state"`
		Reason     string  `db:"reason"`
		WaitCause  string  `db:"wait_cause"`
		Program    string  `db:"program"`
		Detail     string  `db:"detail"`
		CreatedAt  int64   `db:"created_at"`
		StartedAt  *int64  `db:"started_at"`
		EndedAt    *int64  `db:"ended_at"`
		RunnerName *string `db:"runner_name"`
	}
	for chunk := range slices.Chunk(issueIDs, 500) {
		var rows []row
		if err := q.SelectIn(ctx, &rows, `SELECT j.id, j.issue_id, j.state, j.reason, j.wait_cause, j.program, j.detail,
			j.created_at, j.started_at, j.ended_at, r.name AS runner_name
			FROM agent_jobs j LEFT JOIN runners r ON r.id = j.runner_id
			WHERE j.issue_id IN (?) AND (
				j.state = 'waiting'
				OR (j.state = 'queued' AND j.wait_cause IN (?, ?, ?))
				OR (j.state = 'failed' AND NOT EXISTS (SELECT 1 FROM agent_jobs j2 WHERE j2.issue_id = j.issue_id AND j2.id > j.id))
			)
			ORDER BY j.issue_id, CASE WHEN j.state = 'failed' THEN 1 ELSE 0 END, j.id DESC`,
			chunk, waitCauseSignedOut, waitCauseProgramMissing, waitCauseSandbox); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if _, exists := out[r.IssueID]; exists {
				continue
			}
			nr, detail, next := jobNeedPresentation(r.Program, deref(r.RunnerName), r.State, r.Reason, r.WaitCause, r.Detail)
			since := r.CreatedAt
			if r.EndedAt != nil {
				since = *r.EndedAt
			} else if r.StartedAt != nil {
				since = *r.StartedAt
			}
			out[r.IssueID] = jobNeedInfo{Reason: nr, WaitCause: r.WaitCause, Detail: detail, NextStep: next, Since: since}
		}
	}
	return out, nil
}

// agentNeeds lists non-issue actionable items for a human browser session:
// runner/program problems owned by the caller (unless onlyProject is set),
// open agent proposals the caller can accept, and pending brain changes owned by the caller.
func agentNeeds(ctx context.Context, q *store.Q, a Actor, visible []string, onlyProject string, now int64) ([]AgentNeed, error) {
	out := []AgentNeed{}
	if a.Kind != "human" || a.Person() != nil {
		return out, nil
	}
	if onlyProject == "" {
		// Signed-out programs that have been hit by a job or currently have queued work.
		var signedOut []struct {
			RunnerID    string `db:"runner_id"`
			RunnerName  string `db:"runner_name"`
			Program     string `db:"program"`
			SignedOutAt *int64 `db:"signed_out_at"`
			UpdatedAt   int64  `db:"updated_at"`
		}
		if err := q.Select(ctx, &signedOut, `SELECT ps.runner_id, r.name AS runner_name, ps.program, ps.signed_out_at, ps.updated_at
			FROM runner_program_states ps JOIN runners r ON r.id = ps.runner_id
			WHERE r.user_id = ? AND ps.signed_out
				AND (ps.signed_out_notified_at IS NOT NULL OR EXISTS (
					SELECT 1 FROM agent_jobs j WHERE j.runner_id = ps.runner_id AND j.program = ps.program AND j.state = 'queued'))
			ORDER BY r.name, ps.program`, a.UserID); err != nil {
			return nil, err
		}
		for _, so := range signedOut {
			since := so.UpdatedAt
			if so.SignedOutAt != nil {
				since = *so.SignedOutAt
			}
			out = append(out, AgentNeed{
				Kind:       "signed_out",
				ID:         so.RunnerID + ":" + so.Program,
				RunnerID:   so.RunnerID,
				RunnerName: so.RunnerName,
				Program:    so.Program,
				Reason:     fmt.Sprintf("%s is signed out on runner %s", so.Program, so.RunnerName),
				NextStep:   fmt.Sprintf("Sign in again on runner %s", so.RunnerName),
				Since:      since,
			})
		}

		var runners []struct {
			ID          string `db:"id"`
			Name        string `db:"name"`
			DiskLow     bool   `db:"disk_low"`
			UnpushedRaw string `db:"unpushed_worktrees"`
			LastSeenAt  *int64 `db:"last_seen_at"`
			CreatedAt   int64  `db:"created_at"`
			OpenJobs    int    `db:"open_jobs"`
		}
		if err := q.Select(ctx, &runners, `SELECT r.id, r.name, r.disk_low, r.unpushed_worktrees, r.last_seen_at, r.created_at,
			(SELECT COUNT(*) FROM agent_jobs j WHERE j.runner_id = r.id
				AND (j.state = 'running' OR (j.state = 'queued' AND j.detail NOT IN (?, ?, ?)))) AS open_jobs
			FROM runners r WHERE r.user_id = ? ORDER BY LOWER(r.name), r.id`, waitBlocker, waitBlockerDone, waitBacklog, a.UserID); err != nil {
			return nil, err
		}
		awayBefore := now - runnerMissingAfter.Milliseconds()
		for _, r := range runners {
			seen := r.CreatedAt
			if r.LastSeenAt != nil {
				seen = *r.LastSeenAt
			}
			if r.OpenJobs > 0 && seen <= awayBefore {
				out = append(out, AgentNeed{
					Kind:       "runner_away",
					ID:         r.ID + ":away",
					RunnerID:   r.ID,
					RunnerName: r.Name,
					Reason:     fmt.Sprintf("Runner %s has not been seen for 15 minutes while work waits or runs on it", r.Name),
					NextStep:   fmt.Sprintf("Check runner %s", r.Name),
					Since:      seen,
				})
			}
			if r.DiskLow {
				out = append(out, AgentNeed{
					Kind:       "disk_low",
					ID:         r.ID + ":disk_low",
					RunnerID:   r.ID,
					RunnerName: r.Name,
					Reason:     fmt.Sprintf("Disk space is low on runner %s", r.Name),
					NextStep:   fmt.Sprintf("Free disk space on runner %s", r.Name),
					Since:      seen,
				})
			}
			unpushed := fromJSON[[]UnpushedWorktree](r.UnpushedRaw)
			leftover, err := leftoverSince(ctx, q, r.ID, unpushed)
			if err != nil {
				return nil, err
			}
			for _, u := range unpushed {
				if _, ok := leftover[u.Branch]; ok {
					continue
				}
				reason := fmt.Sprintf("Unpushed work for %s on runner %s", u.IssueKey, r.Name)
				if u.Reason != "" {
					reason += ": " + u.Reason
				}
				out = append(out, AgentNeed{
					Kind:       "unpushed",
					ID:         r.ID + ":unpushed:" + firstNonEmpty(u.Branch, u.IssueKey),
					RunnerID:   r.ID,
					RunnerName: r.Name,
					IssueKey:   u.IssueKey,
					Title:      u.Branch,
					Commits:    u.Commits,
					Reason:     reason,
					NextStep:   fmt.Sprintf("Inspect or push %s on runner %s", u.IssueKey, r.Name),
					Since:      seen,
				})
			}
		}
	}

	projects := visible
	if onlyProject != "" {
		if !slices.Contains(visible, onlyProject) {
			return out, nil
		}
		projects = []string{onlyProject}
	}
	if len(projects) > 0 {
		var proposals []struct {
			ID        string `db:"id"`
			ProjectID string `db:"project_id"`
			Role      string `db:"role"`
			Program   string `db:"program"`
			CreatedAt int64  `db:"created_at"`
		}
		var pf filter
		pf.args = []any{a.UserID}
		pf.in("pr.project_id", projects)
		pf.add("p.archived_at IS NULL AND pr.state = 'open'")
		pf.add(levelSQL+" = ?", int(canManage))
		if err := q.Select(ctx, &proposals, `SELECT pr.id, pr.project_id, pr.role, pr.program, pr.created_at
			FROM agent_proposals pr
			JOIN projects p ON p.id = pr.project_id `+projectJoins+`
			WHERE `+pf.String()+` ORDER BY pr.created_at, pr.id`, pf.args...); err != nil {
			return nil, err
		}
		for _, pr := range proposals {
			role := cutRunes(strings.Join(strings.Fields(pr.Role), " "), 80)
			out = append(out, AgentNeed{
				Kind:      "proposal",
				ID:        pr.ID,
				ProjectID: pr.ProjectID,
				Program:   pr.Program,
				Title:     role,
				Reason:    fmt.Sprintf("Agent proposal waiting: %s (%s)", role, pr.Program),
				NextStep:  "Accept or refuse proposal",
				Since:     pr.CreatedAt,
			})
		}
	}

	var changes []struct {
		ID        string  `db:"id"`
		AgentID   string  `db:"agent_id"`
		ProjectID *string `db:"project_id"`
		IssueID   *string `db:"issue_id"`
		Title     string  `db:"title"`
		CreatedAt int64   `db:"created_at"`
	}
	var cf filter
	cf.add("u.owner_id = ? AND c.status = 'pending'", a.UserID)
	if onlyProject != "" {
		cf.add("c.project_id = ?", onlyProject)
	} else if len(visible) > 0 {
		var vf filter
		vf.in("c.project_id", visible)
		cf.add("(c.project_id IS NULL OR ("+vf.String()+"))", vf.args...)
	} else {
		cf.add("c.project_id IS NULL")
	}
	cf.add("(p.id IS NULL OR p.archived_at IS NULL)")
	if err := q.Select(ctx, &changes, `SELECT c.id, c.agent_id, c.project_id, c.issue_id, c.title, c.created_at
		FROM brain_changes c
		JOIN users u ON u.id = c.agent_id
		LEFT JOIN projects p ON p.id = c.project_id
		WHERE `+cf.String()+` ORDER BY c.created_at, c.id`, cf.args...); err != nil {
		return nil, err
	}
	for _, c := range changes {
		rawTitle := cutRunes(strings.Join(strings.Fields(c.Title), " "), 80)
		title := firstNonEmpty(rawTitle, "brain change")
		out = append(out, AgentNeed{
			Kind:      "brain_change",
			ID:        c.ID,
			ProjectID: deref(c.ProjectID),
			AgentID:   c.AgentID,
			IssueID:   deref(c.IssueID),
			Title:     rawTitle,
			Reason:    fmt.Sprintf("Brain change waiting for approval: %s", title),
			NextStep:  "Accept or reject brain change",
			Since:     c.CreatedAt,
		})
	}
	idleNeeds, err := teamIdleNeeds(ctx, q, a, visible, onlyProject, now)
	if err != nil {
		return nil, err
	}
	out = append(out, idleNeeds...)
	slices.SortFunc(out, func(x, y AgentNeed) int {
		return cmp.Or(cmp.Compare(x.Since, y.Since), cmp.Compare(x.ID, y.ID))
	})
	return out, nil
}

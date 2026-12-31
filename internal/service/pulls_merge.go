package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	runnerrepo "github.com/emresimseeek/kura/internal/runner/repo"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	jobReasonMerge            = "merge"
	mergePerson               = "person"
	mergeAuto                 = "auto"
	mergeTopAgent             = "top_agent"
	noChecksGrace             = 2 * time.Minute
	mergeClaimLease           = 2 * time.Minute
	mergeAutoRetryFirstDelay  = 30 * time.Minute
	mergeAutoRetrySecondDelay = 2 * time.Hour
	beforeMergeLineTimeout    = 60 * time.Minute
	maxMergeAutoTries         = int64(2)
	maxPullCommitsCheck       = 250
	pullClosedDetail          = "The pull request was closed without merging"
	pullMergedDetail          = "The pull request was merged"
	emptyDoneDetailText       = "Done without changes to code"
	agentsMergeRightsNote     = "agents_merge only works when agents_rights is full; with other rights only a person merges pull requests"
)

// MergePullResult is returned by merge_pull_request when a merge succeeds.
type MergePullResult struct {
	Number int64  `json:"number"`
	SHA    string `json:"sha"`
	Method string `json:"method"`
	Rule   string `json:"rule"`
}

// HoldMergeInput holds back merging an approved pull request until a planned
// release comes out or for a recorded reason.
type HoldMergeInput struct {
	WaitForRelease string `json:"wait_for_release,omitempty"`
	HoldReason     string `json:"hold_reason,omitempty"`
}

// MergeHoldResult is returned by merge_pull_request when holding instead of merging.
type MergeHoldResult struct {
	Held            bool    `json:"held"`
	Number          int64   `json:"number"`
	HeadSHA         string  `json:"head_sha"`
	Kind            string  `json:"kind" enum:"release,reason"`
	WaitReleaseID   *string `json:"wait_release_id,omitempty"`
	WaitReleaseName string  `json:"wait_release_name,omitempty"`
	Reason          string  `json:"reason,omitempty"`
	NextWakeAt      *int64  `json:"next_wake_at,omitempty"`
	AutoTries       int64   `json:"auto_tries"`
	MaxAutoTries    int64   `json:"max_auto_tries"`
	Message         string  `json:"message"`
}

// IssueMergeHold describes why an approved pull request's merge is held back
// or waiting for another automatic attempt.
type IssueMergeHold struct {
	PRNumber        int64   `json:"pr_number"`
	HeadSHA         string  `json:"head_sha"`
	Kind            string  `json:"kind" enum:"release,reason,follow,retry,exhausted,stopped"`
	Reason          string  `json:"reason,omitempty"`
	WaitReleaseID   *string `json:"wait_release_id,omitempty"`
	WaitReleaseName string  `json:"wait_release_name,omitempty"`
	HeldBy          *string `json:"held_by,omitempty"`
	HeldAt          *int64  `json:"held_at,omitempty"`
	NextWakeAt      *int64  `json:"next_wake_at,omitempty"`
	AutoTries       int64   `json:"auto_tries"`
	MaxAutoTries    int64   `json:"max_auto_tries"`
}

type mergeWakeRow struct {
	RepoID          string  `db:"repo_id"`
	PRNumber        int64   `db:"pr_number"`
	HeadSHA         string  `db:"head_sha"`
	IssueID         string  `db:"issue_id"`
	JobID           *string `db:"job_id"`
	Attempts        int64   `db:"attempts"`
	RefusedReason   string  `db:"refused_reason"`
	RefusedAt       *int64  `db:"refused_at"`
	HoldKind        string  `db:"hold_kind"`
	HoldReason      string  `db:"hold_reason"`
	WaitReleaseID   *string `db:"wait_release_id"`
	WaitReleaseName string  `db:"wait_release_name"`
	HeldBy          *string `db:"held_by"`
	HeldAt          *int64  `db:"held_at"`
	FollowActionID  *string `db:"follow_action_id"`
	AutoTries       int64   `db:"auto_tries"`
	WakeDueAt       *int64  `db:"wake_due_at"`
	WakeKind        string  `db:"wake_kind"`
	WakeNote        string  `db:"wake_note"`
	StoppedByPerson bool    `db:"stopped_by_person"`
	NamedAt         *int64  `db:"named_at"`
	CreatedAt       int64   `db:"created_at"`
	UpdatedAt       int64   `db:"updated_at"`
}

func mergeAutoRetryDelay(autoTries int64) time.Duration {
	if autoTries == 0 {
		return mergeAutoRetryFirstDelay
	}
	return mergeAutoRetrySecondDelay
}

const (
	mergeWakeActiveSQL  = `(hold_kind <> '' OR wake_due_at IS NOT NULL OR wake_kind <> '')`
	mergeWakeUnwokenSQL = `job_id IS NULL AND refused_at IS NULL AND NOT stopped_by_person AND auto_tries = 0 AND ` + mergeWakeActiveSQL
)

func clearActiveMergeHoldsForIssue(ctx context.Context, q *store.Q, issueID string, now int64) error {
	// Drop unwoken rows so a later eligible event on the same head can wake or update instead of hitting an empty wake row.
	if err := q.Exec(ctx, `DELETE FROM agent_merge_wakes WHERE issue_id = ? AND `+mergeWakeUnwokenSQL, issueID); err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE agent_merge_wakes SET
		hold_kind = '', hold_reason = '', wait_release_id = NULL, wait_release_name = '',
		held_by = NULL, held_at = NULL, follow_action_id = NULL,
		wake_due_at = NULL, wake_kind = '', wake_note = '', updated_at = ?
		WHERE issue_id = ? AND `+mergeWakeActiveSQL,
		now, issueID)
}

func clearActiveMergeHoldsForPull(ctx context.Context, q *store.Q, repoID string, prNumber int64, exceptHead string, now int64) error {
	if exceptHead != "" {
		if err := q.Exec(ctx, `DELETE FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha <> ? AND `+mergeWakeUnwokenSQL,
			repoID, prNumber, exceptHead); err != nil {
			return err
		}
		return q.Exec(ctx, `UPDATE agent_merge_wakes SET
			hold_kind = '', hold_reason = '', wait_release_id = NULL, wait_release_name = '',
			held_by = NULL, held_at = NULL, follow_action_id = NULL,
			wake_due_at = NULL, wake_kind = '', wake_note = '', updated_at = ?
			WHERE repo_id = ? AND pr_number = ? AND head_sha <> ? AND `+mergeWakeActiveSQL,
			now, repoID, prNumber, exceptHead)
	}
	if err := q.Exec(ctx, `DELETE FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND `+mergeWakeUnwokenSQL,
		repoID, prNumber); err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE agent_merge_wakes SET
		hold_kind = '', hold_reason = '', wait_release_id = NULL, wait_release_name = '',
		held_by = NULL, held_at = NULL, follow_action_id = NULL,
		wake_due_at = NULL, wake_kind = '', wake_note = '', updated_at = ?
		WHERE repo_id = ? AND pr_number = ? AND `+mergeWakeActiveSQL,
		now, repoID, prNumber)
}

func clearActiveMergeHold(ctx context.Context, q *store.Q, repoID string, prNumber int64, headSHA string, now int64) error {
	if err := q.Exec(ctx, `DELETE FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND `+mergeWakeUnwokenSQL,
		repoID, prNumber, headSHA); err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE agent_merge_wakes SET
		hold_kind = '', hold_reason = '', wait_release_id = NULL, wait_release_name = '',
		held_by = NULL, held_at = NULL, follow_action_id = NULL,
		wake_due_at = NULL, wake_kind = '', wake_note = '', updated_at = ?
		WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND `+mergeWakeActiveSQL,
		now, repoID, prNumber, headSHA)
}

func markMergeWakeStoppedByPerson(ctx context.Context, q *store.Q, jobID string, now int64) error {
	return q.Exec(ctx, `UPDATE agent_merge_wakes SET stopped_by_person = TRUE, wake_due_at = NULL,
		wake_kind = CASE WHEN wake_kind = 'release' THEN wake_kind ELSE '' END,
		updated_at = ? WHERE job_id = ?`, now, jobID)
}

func markIssueMergeWakesStoppedByPerson(ctx context.Context, q *store.Q, issueID, agentID string, now int64) error {
	if agentID == "" {
		return nil
	}
	main, err := mainAgent(ctx, q, agentID)
	if err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE agent_merge_wakes SET stopped_by_person = TRUE, wake_due_at = NULL,
		wake_kind = CASE WHEN wake_kind = 'release' THEN wake_kind ELSE '' END,
		updated_at = ? WHERE job_id IN (SELECT id FROM agent_jobs
			WHERE issue_id = ? AND agent_id = ? AND reason = ? AND state IN ('queued', 'running', 'waiting'))`,
		now, issueID, main, jobReasonMerge)
}

func recordMergeFollowHold(ctx context.Context, q *store.Q, repoID string, prNumber int64, headSHA, issueID, actionID, actorID string, now int64) error {
	return q.Exec(ctx, `INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, job_id, attempts, refused_reason, refused_at, hold_kind, hold_reason, held_by, held_at, follow_action_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, NULL, 1, '', NULL, 'follow', 'Waiting for update merge', ?, ?, ?, ?, ?)
		ON CONFLICT (repo_id, pr_number, head_sha) DO UPDATE SET
			hold_kind = 'follow',
			hold_reason = 'Waiting for update merge',
			wait_release_id = NULL,
			wait_release_name = '',
			held_by = excluded.held_by,
			held_at = excluded.held_at,
			follow_action_id = excluded.follow_action_id,
			wake_due_at = NULL,
			wake_kind = '',
			wake_note = '',
			updated_at = excluded.updated_at`,
		repoID, prNumber, headSHA, issueID, optional(actorID), now, optional(actionID), now, now)
}

func mergeHoldReleaseNote(name, outcome string) string {
	clean := firstNonEmpty(strings.TrimSpace(name), "release")
	switch outcome {
	case "released":
		return cutRunes(fmt.Sprintf("Release %s is out.", clean), 300)
	case "archived":
		return cutRunes(fmt.Sprintf("Release %s was archived; hold ended.", clean), 300)
	case "deleted":
		return cutRunes(fmt.Sprintf("Release %s was deleted; hold ended.", clean), 300)
	default:
		return cutRunes(fmt.Sprintf("Hold for release %s ended.", clean), 300)
	}
}

func (s *Service) releaseMergeHoldsForRelease(ctx context.Context, q *store.Q, releaseID, releaseName, outcome string, now int64) error {
	var rows []struct {
		RepoID          string `db:"repo_id"`
		PRNumber        int64  `db:"pr_number"`
		HeadSHA         string `db:"head_sha"`
		IssueID         string `db:"issue_id"`
		WaitReleaseName string `db:"wait_release_name"`
	}
	if err := q.Select(ctx, &rows, `SELECT repo_id, pr_number, head_sha, issue_id, wait_release_name
		FROM agent_merge_wakes WHERE hold_kind = 'release' AND wait_release_id = ?`, releaseID); err != nil || len(rows) == 0 {
		return err
	}
	asked := map[string]bool{}
	for _, r := range rows {
		name := firstNonEmpty(releaseName, r.WaitReleaseName)
		note := mergeHoldReleaseNote(name, outcome)
		var canWake bool
		if err := q.Get(ctx, &canWake, `SELECT EXISTS (
			SELECT 1 FROM agent_pulls ap
			JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
			JOIN issues i ON i.id = ap.issue_id
			JOIN projects p ON p.id = i.project_id
			WHERE ap.repo_id = ? AND ap.pr_number = ?
				AND ap.merged_by_rule = '' AND ap.merge_refused_head <> ?
				AND gc.state IN ('open', 'draft') AND NOT gc.fork AND gc.head = ?
				AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL
				AND p.archived_at IS NULL AND p.agents_run = TRUE AND p.agents_merge = ? AND p.agents_rights = ?
				AND NOT EXISTS (
					SELECT 1 FROM issue_reviews ir
					WHERE ir.issue_id = i.id AND ir.id = (SELECT MAX(ir2.id) FROM issue_reviews ir2 WHERE ir2.issue_id = i.id)
						AND ir.verdict = 'changes'
				)
		)`, r.RepoID, r.PRNumber, r.HeadSHA, r.HeadSHA, mergeTopAgent, rightsFull); err != nil {
			return err
		}
		if !canWake {
			if err := clearActiveMergeHold(ctx, q, r.RepoID, r.PRNumber, r.HeadSHA, now); err != nil {
				return err
			}
			continue
		}
		if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
			hold_kind = '', hold_reason = '', wait_release_id = NULL, wait_release_name = '',
			held_by = NULL, held_at = NULL, follow_action_id = NULL,
			wake_due_at = NULL, wake_kind = 'release', wake_note = ?, updated_at = ?
			WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
			note, now, r.RepoID, r.PRNumber, r.HeadSHA); err != nil {
			return err
		}
		if !asked[r.RepoID] {
			asked[r.RepoID] = true
			if err := s.askGitRepo(ctx, q, r.RepoID, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func loadIssueMergeHold(ctx context.Context, q *store.Q, issueID string) (*IssueMergeHold, error) {
	var row struct {
		PRNumber        int64   `db:"pr_number"`
		HeadSHA         string  `db:"head_sha"`
		JobID           *string `db:"job_id"`
		HoldKind        string  `db:"hold_kind"`
		HoldReason      string  `db:"hold_reason"`
		WaitReleaseID   *string `db:"wait_release_id"`
		WaitReleaseName string  `db:"wait_release_name"`
		HeldBy          *string `db:"held_by"`
		HeldAt          *int64  `db:"held_at"`
		AutoTries       int64   `db:"auto_tries"`
		WakeDueAt       *int64  `db:"wake_due_at"`
		WakeKind        string  `db:"wake_kind"`
		WakeNote        string  `db:"wake_note"`
		StoppedByPerson bool    `db:"stopped_by_person"`
		HasOpenMergeJob bool    `db:"has_open_merge_job"`
	}
	err := q.Get(ctx, &row, `SELECT w.pr_number, w.head_sha, w.job_id, w.hold_kind, w.hold_reason,
		w.wait_release_id, COALESCE(NULLIF(r.name, ''), w.wait_release_name) AS wait_release_name,
		w.held_by, w.held_at, w.auto_tries, w.wake_due_at, w.wake_kind, w.wake_note, w.stopped_by_person,
		EXISTS (SELECT 1 FROM agent_jobs j
			WHERE (j.id = w.job_id OR (j.issue_id = w.issue_id AND j.reason = ?))
				AND j.state IN ('queued', 'running', 'waiting')) AS has_open_merge_job
		FROM agent_merge_wakes w
		JOIN agent_pulls ap ON ap.repo_id = w.repo_id AND ap.pr_number = w.pr_number
		JOIN git_changes gc ON gc.repo_id = w.repo_id AND gc.number = w.pr_number
		JOIN issues i ON i.id = w.issue_id
		LEFT JOIN releases r ON r.id = w.wait_release_id
		WHERE w.issue_id = ?
			AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL
			AND ap.merged_by_rule = '' AND ap.merge_refused_head <> w.head_sha
			AND gc.state IN ('open', 'draft') AND NOT gc.fork AND gc.head = w.head_sha
		ORDER BY gc.changed_at DESC, w.updated_at DESC LIMIT 1`, jobReasonMerge, issueID)
	if store.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := &IssueMergeHold{
		PRNumber:        row.PRNumber,
		HeadSHA:         row.HeadSHA,
		WaitReleaseID:   row.WaitReleaseID,
		WaitReleaseName: row.WaitReleaseName,
		HeldBy:          row.HeldBy,
		HeldAt:          row.HeldAt,
		NextWakeAt:      row.WakeDueAt,
		AutoTries:       row.AutoTries,
		MaxAutoTries:    maxMergeAutoTries,
	}
	switch {
	case row.HoldKind != "":
		out.Kind = row.HoldKind
		out.Reason = row.HoldReason
	case row.WakeKind != "" || row.WakeDueAt != nil:
		out.Kind = "retry"
		out.Reason = row.WakeNote
	case row.StoppedByPerson && !row.HasOpenMergeJob:
		out.Kind = "stopped"
		out.Reason = row.WakeNote
	case row.AutoTries >= maxMergeAutoTries && !row.HasOpenMergeJob:
		out.Kind = "exhausted"
		out.Reason = row.WakeNote
	default:
		return nil, nil
	}
	return out, nil
}

// sweepAgentMergeWakes resolves finished/archived/deleted release holds, tracks
// ended follow actions, schedules bounded backoff retries (30m, then 2h) for
// unreasoned ended merge jobs and reason-only holds, and clears holds whose PR
// closed, merged, moved head, was permanently refused, or received "changes".
func (s *Service) sweepAgentMergeWakes(ctx context.Context, now time.Time) error {
	nowMs := now.UnixMilli()
	type wakeSnap struct {
		RepoID    string `db:"repo_id"`
		PRNumber  int64  `db:"pr_number"`
		HeadSHA   string `db:"head_sha"`
		IssueID   string `db:"issue_id"`
		UpdatedAt int64  `db:"updated_at"`
	}
	const where = `(w.hold_kind <> ''
		OR w.wake_kind <> ''
		OR (w.wake_due_at IS NOT NULL AND (
			w.wake_due_at <= ?
			OR ap.repo_id IS NULL OR ap.merged_by_rule <> '' OR ap.merge_refused_head = w.head_sha
			OR gc.id IS NULL OR gc.state NOT IN ('open', 'draft') OR gc.head <> w.head_sha
		))
		OR (w.job_id IS NOT NULL AND w.refused_at IS NULL AND NOT w.stopped_by_person
			AND w.auto_tries < ? AND w.wake_due_at IS NULL AND w.wake_kind = '' AND w.hold_kind = ''
			AND j.state IN ('done', 'failed', 'stopped', 'canceled') AND j.ended_at IS NOT NULL
			AND ap.merged_by_rule = '' AND ap.merge_refused_head <> w.head_sha
			AND gc.state IN ('open', 'draft') AND gc.head = w.head_sha))`
	var snaps []wakeSnap
	var last wakeSnap
	hasCursor := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var page []wakeSnap
		var f filter
		f.add(where, nowMs, maxMergeAutoTries)
		if hasCursor {
			f.add(`(w.updated_at > ?
				OR (w.updated_at = ? AND w.repo_id > ?)
				OR (w.updated_at = ? AND w.repo_id = ? AND w.pr_number > ?)
				OR (w.updated_at = ? AND w.repo_id = ? AND w.pr_number = ? AND w.head_sha > ?))`,
				last.UpdatedAt,
				last.UpdatedAt, last.RepoID,
				last.UpdatedAt, last.RepoID, last.PRNumber,
				last.UpdatedAt, last.RepoID, last.PRNumber, last.HeadSHA)
		}
		if err := s.DB.Q().Select(ctx, &page, `SELECT w.repo_id, w.pr_number, w.head_sha, w.issue_id, w.updated_at
			FROM agent_merge_wakes w
			LEFT JOIN agent_pulls ap ON ap.repo_id = w.repo_id AND ap.pr_number = w.pr_number
			LEFT JOIN git_changes gc ON gc.repo_id = w.repo_id AND gc.number = w.pr_number
			LEFT JOIN agent_jobs j ON j.id = w.job_id
			WHERE `+f.String()+`
			ORDER BY w.updated_at, w.repo_id, w.pr_number, w.head_sha
			LIMIT ?`, append(f.args, maxLeadSweepBatch)...); err != nil {
			return err
		}
		snaps = append(snaps, page...)
		if len(page) < maxLeadSweepBatch {
			break
		}
		last = page[len(page)-1]
		hasCursor = true
	}
	for _, snap := range snaps {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.sweepOneMergeWake(ctx, snap.RepoID, snap.PRNumber, snap.HeadSHA, snap.IssueID, nowMs); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.Log.Warn("merge wake sweep failed", "repo", snap.RepoID, "pr", snap.PRNumber, "err", err)
		}
	}
	return nil
}

func (s *Service) sweepOneMergeWake(ctx context.Context, repoID string, prNumber int64, headSHA, issueID string, nowMs int64) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		var wsID string
		if err := q.Get(ctx, &wsID, `SELECT p.workspace_id FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.id = ?`, issueID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if err := q.Share(ctx, "workspaces", wsID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "issues", issueID); err != nil {
			return err
		}
		var w mergeWakeRow
		if err := q.Get(ctx, &w, `SELECT * FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
			repoID, prNumber, headSHA); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		is, err := loadIssue(ctx, q, w.IssueID)
		if store.NotFound(err) {
			return clearActiveMergeHold(ctx, q, w.RepoID, w.PRNumber, w.HeadSHA, nowMs)
		} else if err != nil {
			return err
		}
		var p Project
		if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
			return clearActiveMergeHold(ctx, q, w.RepoID, w.PRNumber, w.HeadSHA, nowMs)
		} else if err != nil {
			return err
		}
		clearAll := is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil ||
			p.ArchivedAt != nil || !p.AgentsRun || p.AgentsMerge != mergeTopAgent || p.AgentsRights != rightsFull
		if !clearAll {
			var ap struct {
				MergedByRule     string `db:"merged_by_rule"`
				MergeRefusedHead string `db:"merge_refused_head"`
			}
			if err := q.Get(ctx, &ap, `SELECT merged_by_rule, merge_refused_head FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, w.RepoID, w.PRNumber); store.NotFound(err) {
				clearAll = true
			} else if err != nil {
				return err
			} else if ap.MergedByRule != "" || ap.MergeRefusedHead == w.HeadSHA {
				clearAll = true
			}
		}
		if !clearAll {
			var gc struct {
				State string  `db:"state"`
				Head  *string `db:"head"`
				Fork  bool    `db:"fork"`
			}
			if err := q.Get(ctx, &gc, `SELECT state, head, fork FROM git_changes WHERE repo_id = ? AND number = ?`, w.RepoID, w.PRNumber); store.NotFound(err) {
				clearAll = true
			} else if err != nil {
				return err
			} else if gc.Fork || !oneOf(gc.State, github.Open, github.Draft) || deref(gc.Head) != w.HeadSHA {
				clearAll = true
			}
		}
		if !clearAll {
			var verdict string
			if err := q.Get(ctx, &verdict, `SELECT verdict FROM issue_reviews WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, is.ID); err == nil && verdict == "changes" {
				clearAll = true
			} else if err != nil && !store.NotFound(err) {
				return err
			}
		}
		if clearAll {
			return clearActiveMergeHold(ctx, q, w.RepoID, w.PRNumber, w.HeadSHA, nowMs)
		}

		var openQ bool
		if err := q.Get(ctx, &openQ, `SELECT EXISTS (SELECT 1 FROM questions WHERE issue_id = ? AND state = 'open' AND holds)`, is.ID); err != nil {
			return err
		}

		loadWakeJob := func() (state string, endedAt int64, ok bool, err error) {
			if w.JobID == nil || *w.JobID == "" {
				return "", 0, false, nil
			}
			var j struct {
				State   string `db:"state"`
				EndedAt *int64 `db:"ended_at"`
			}
			if err := q.Get(ctx, &j, `SELECT state, ended_at FROM agent_jobs WHERE id = ?`, *w.JobID); store.NotFound(err) {
				return "", 0, false, nil
			} else if err != nil {
				return "", 0, false, err
			}
			if j.EndedAt != nil {
				endedAt = *j.EndedAt
			}
			return j.State, endedAt, true, nil
		}

		switch w.HoldKind {
		case "release":
			var rel struct {
				Name  string `db:"name"`
				State string `db:"state"`
			}
			outcome := ""
			name := w.WaitReleaseName
			if w.WaitReleaseID == nil || *w.WaitReleaseID == "" {
				outcome = "deleted"
			} else if err := q.Get(ctx, &rel, `SELECT name, state FROM releases WHERE id = ?`, *w.WaitReleaseID); store.NotFound(err) {
				outcome = "deleted"
			} else if err != nil {
				return err
			} else if rel.State == "planned" {
				return nil
			} else {
				outcome = rel.State
				name = firstNonEmpty(rel.Name, name)
			}
			note := mergeHoldReleaseNote(name, outcome)
			if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
				hold_kind = '', hold_reason = '', wait_release_id = NULL, wait_release_name = '',
				held_by = NULL, held_at = NULL, follow_action_id = NULL,
				wake_due_at = NULL, wake_kind = 'release', wake_note = ?, updated_at = ?
				WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
				note, nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
				return err
			}
			return s.askGitRepo(ctx, q, w.RepoID, false)

		case "follow":
			wakeUnwokenFollow := func(note string) error {
				if (w.JobID != nil && w.HeldBy != nil) || w.StoppedByPerson || w.RefusedAt != nil {
					return clearActiveMergeHold(ctx, q, w.RepoID, w.PRNumber, w.HeadSHA, nowMs)
				}
				if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
					hold_kind = '', hold_reason = '', held_by = NULL, held_at = NULL, follow_action_id = NULL,
					wake_due_at = NULL, wake_kind = 'up_to_date', wake_note = ?, updated_at = ?
					WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
					cutRunes(note, 300), nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
					return err
				}
				return s.askGitRepo(ctx, q, w.RepoID, false)
			}
			var activeID string
			if err := q.Get(ctx, &activeID, `SELECT id FROM runner_git_actions
				WHERE repo_id = ? AND pr_number = ? AND kind = 'follow' AND expected_head = ? AND state IN ('queued', 'sent')
				ORDER BY created_at DESC, id DESC LIMIT 1`, w.RepoID, w.PRNumber, w.HeadSHA); err == nil && activeID != "" {
				if activeID != deref(w.FollowActionID) {
					return q.Exec(ctx, `UPDATE agent_merge_wakes SET follow_action_id = ?, updated_at = ? WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
						activeID, nowMs, w.RepoID, w.PRNumber, w.HeadSHA)
				}
				return nil
			} else if err != nil && !store.NotFound(err) {
				return err
			}
			if w.FollowActionID == nil || *w.FollowActionID == "" {
				return wakeUnwokenFollow("Update merge action is missing.")
			}
			var act struct {
				State     string `db:"state"`
				Detail    string `db:"detail"`
				UpdatedAt int64  `db:"updated_at"`
			}
			if err := q.Get(ctx, &act, `SELECT state, detail, updated_at FROM runner_git_actions WHERE id = ?`, *w.FollowActionID); store.NotFound(err) {
				return wakeUnwokenFollow("Update merge action is no longer present.")
			} else if err != nil {
				return err
			}
			switch act.State {
			case "queued", "sent":
				return nil
			case "done":
				if act.Detail == "up_to_date" && !w.StoppedByPerson && w.RefusedAt == nil {
					if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
						hold_kind = '', hold_reason = '', held_by = NULL, held_at = NULL, follow_action_id = NULL,
						wake_due_at = NULL, wake_kind = 'up_to_date', wake_note = 'Update merge confirmed the branch is already up to date.', updated_at = ?
						WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
						nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
						return err
					}
					return s.askGitRepo(ctx, q, w.RepoID, false)
				}
				// Reached only when the PR head is still w.HeadSHA (a merged new head hit clearAll above).
				// A jobless row has no ended merge job to trigger the fallback retry timer, so schedule it here.
				if w.JobID == nil && !w.StoppedByPerson && w.AutoTries < maxMergeAutoTries && w.RefusedAt == nil {
					baseAt := act.UpdatedAt
					if baseAt <= 0 {
						baseAt = nowMs
					}
					due := baseAt + mergeAutoRetryDelay(w.AutoTries).Milliseconds()
					note := cutRunes("Update merge ended without changing the head: "+firstNonEmpty(act.Detail, "done"), 300)
					if !openQ && nowMs >= due {
						if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
							hold_kind = '', hold_reason = '', held_by = NULL, held_at = NULL, follow_action_id = NULL,
							wake_due_at = NULL, wake_kind = 'follow', wake_note = ?, updated_at = ?
							WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
							note, nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
							return err
						}
						return s.askGitRepo(ctx, q, w.RepoID, false)
					}
					return q.Exec(ctx, `UPDATE agent_merge_wakes SET
						hold_kind = '', hold_reason = '', held_by = NULL, held_at = NULL, follow_action_id = NULL,
						wake_due_at = ?, wake_kind = '', wake_note = ?, updated_at = ?
						WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
						due, note, nowMs, w.RepoID, w.PRNumber, w.HeadSHA)
				}
				return clearActiveMergeHold(ctx, q, w.RepoID, w.PRNumber, w.HeadSHA, nowMs)
			case "failed":
				if w.StoppedByPerson || w.AutoTries >= maxMergeAutoTries || w.RefusedAt != nil {
					return clearActiveMergeHold(ctx, q, w.RepoID, w.PRNumber, w.HeadSHA, nowMs)
				}
				note := cutRunes("Update merge failed: "+firstNonEmpty(act.Detail, "failed"), 300)
				if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
					hold_kind = '', hold_reason = '', held_by = NULL, held_at = NULL, follow_action_id = NULL,
					wake_due_at = NULL, wake_kind = 'follow', wake_note = ?, updated_at = ?
					WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
					note, nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
					return err
				}
				return s.askGitRepo(ctx, q, w.RepoID, false)
			case "canceled":
				if oneOf(act.Detail, "covered by merge", "retargeted to default branch") {
					return wakeUnwokenFollow("Update merge was canceled: " + act.Detail)
				}
				if act.Detail == "already up to date" {
					if !w.StoppedByPerson && w.RefusedAt == nil {
						if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
							hold_kind = '', hold_reason = '', held_by = NULL, held_at = NULL, follow_action_id = NULL,
							wake_due_at = NULL, wake_kind = 'up_to_date', wake_note = 'Update merge confirmed the branch is already up to date.', updated_at = ?
							WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
							nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
							return err
						}
						return s.askGitRepo(ctx, q, w.RepoID, false)
					}
					return clearActiveMergeHold(ctx, q, w.RepoID, w.PRNumber, w.HeadSHA, nowMs)
				}
				jState, jEndedAt, hasJob, err := loadWakeJob()
				if err != nil {
					return err
				}
				if hasJob && oneOf(jState, jobQueued, jobRunning, jobWaiting) {
					return nil
				}
				var hasActiveWork bool
				if err := q.Get(ctx, &hasActiveWork, `SELECT EXISTS (SELECT 1 FROM agent_jobs
					WHERE issue_id = ? AND talk_id IS NULL AND reason NOT IN (?, ?)
						AND (state = 'running' OR (state = 'queued' AND handed_at IS NOT NULL)))`,
					is.ID, jobReasonReview, jobReasonMerge); err != nil || hasActiveWork {
					return err
				}
				if w.StoppedByPerson || w.AutoTries >= maxMergeAutoTries || w.RefusedAt != nil {
					return clearActiveMergeHold(ctx, q, w.RepoID, w.PRNumber, w.HeadSHA, nowMs)
				}
				baseAt := max(act.UpdatedAt, jEndedAt)
				due := baseAt + mergeAutoRetryDelay(w.AutoTries).Milliseconds()
				note := cutRunes("Update merge was canceled: "+firstNonEmpty(act.Detail, "canceled"), 300)
				if !openQ && nowMs >= due {
					if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
						hold_kind = '', hold_reason = '', held_by = NULL, held_at = NULL, follow_action_id = NULL,
						wake_due_at = NULL, wake_kind = 'follow', wake_note = ?, updated_at = ?
						WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
						note, nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
						return err
					}
					return s.askGitRepo(ctx, q, w.RepoID, false)
				}
				return q.Exec(ctx, `UPDATE agent_merge_wakes SET
					hold_kind = '', hold_reason = '', held_by = NULL, held_at = NULL, follow_action_id = NULL,
					wake_due_at = ?, wake_kind = '', wake_note = ?, updated_at = ?
					WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
					due, note, nowMs, w.RepoID, w.PRNumber, w.HeadSHA)
			default:
				return wakeUnwokenFollow("Update merge ended unexpectedly.")
			}

		case "reason":
			if w.StoppedByPerson || w.AutoTries >= maxMergeAutoTries {
				if w.WakeDueAt != nil {
					return q.Exec(ctx, `UPDATE agent_merge_wakes SET wake_due_at = NULL, updated_at = ? WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
						nowMs, w.RepoID, w.PRNumber, w.HeadSHA)
				}
				return nil
			}
			if w.WakeDueAt == nil {
				baseAt := w.UpdatedAt
				if w.HeldAt != nil {
					baseAt = *w.HeldAt
				}
				due := baseAt + mergeAutoRetryDelay(w.AutoTries).Milliseconds()
				w.WakeDueAt = &due
				if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET wake_due_at = ?, updated_at = ? WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
					due, nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
					return err
				}
			}
			if openQ || nowMs < *w.WakeDueAt {
				return nil
			}
			jState, _, hasJob, err := loadWakeJob()
			if err != nil {
				return err
			}
			if hasJob && oneOf(jState, jobQueued, jobRunning, jobWaiting) {
				return nil
			}
			note := cutRunes("Hold reason timer elapsed: "+w.HoldReason, 300)
			if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
				hold_kind = '', hold_reason = '', held_by = NULL, held_at = NULL,
				refused_reason = '', refused_at = NULL,
				wake_due_at = NULL, wake_kind = 'auto', wake_note = ?, updated_at = ?
				WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
				note, nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
				return err
			}
			return s.askGitRepo(ctx, q, w.RepoID, false)
		}

		// No active hold: schedule backoff for an unreasoned ended merge job, or fire a due timer.
		if w.WakeKind == "" && w.WakeDueAt == nil && w.JobID != nil && w.RefusedAt == nil && !w.StoppedByPerson && w.AutoTries < maxMergeAutoTries && !openQ {
			jState, jEndedAt, hasJob, err := loadWakeJob()
			if err != nil {
				return err
			}
			if hasJob && oneOf(jState, jobDone, jobFailed, jobStopped, jobCanceled) && jEndedAt > 0 {
				due := jEndedAt + mergeAutoRetryDelay(w.AutoTries).Milliseconds()
				w.WakeDueAt = &due
				if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
					wake_due_at = ?,
					wake_note = CASE WHEN wake_note = '' THEN 'Previous merge job ended without merging or holding.' ELSE wake_note END,
					updated_at = ?
					WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
					due, nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
					return err
				}
			}
		}
		if w.WakeDueAt != nil && nowMs >= *w.WakeDueAt {
			if w.StoppedByPerson || w.AutoTries >= maxMergeAutoTries || w.RefusedAt != nil {
				return q.Exec(ctx, `UPDATE agent_merge_wakes SET wake_due_at = NULL, updated_at = ? WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
					nowMs, w.RepoID, w.PRNumber, w.HeadSHA)
			}
			if openQ {
				return nil
			}
			if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET wake_due_at = NULL, wake_kind = 'auto', updated_at = ?
				WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
				nowMs, w.RepoID, w.PRNumber, w.HeadSHA); err != nil {
				return err
			}
			return s.askGitRepo(ctx, q, w.RepoID, false)
		}
		return nil
	})
}

type agentPullRow struct {
	RepoID             string  `db:"repo_id"`
	PRNumber           int64   `db:"pr_number"`
	IssueID            string  `db:"issue_id"`
	JobID              *string `db:"job_id"`
	Branch             string  `db:"branch"`
	OpenedByKura       bool    `db:"opened_by_kura"`
	KuraTitleHash      string  `db:"kura_title_hash"`
	KuraBodyHash       string  `db:"kura_body_hash"`
	TitleOutside       bool    `db:"title_outside"`
	NodeID             string  `db:"node_id"`
	HeadSHA            string  `db:"head_sha"`
	HeadSeenAt         *int64  `db:"head_seen_at"`
	ReadyTriedHead     string  `db:"ready_tried_head"`
	MergeClaimedHead   string  `db:"merge_claimed_head"`
	MergeClaimedAt     *int64  `db:"merge_claimed_at"`
	MergeRefusedHead   string  `db:"merge_refused_head"`
	MergeRefusedReason string  `db:"merge_refused_reason"`
	MergedByRule       string  `db:"merged_by_rule"`
	ClosedNoticedAt    *int64  `db:"closed_noticed_at"`
	DefaultRedChecks   string  `db:"default_red_checks"`
	DefaultRedHead     string  `db:"default_red_head"`
	DefaultRedBase     string  `db:"default_red_base"`
	BaseBranch         string  `db:"base_branch"`
	BasePRNumber       *int64  `db:"base_pr_number"`
	BaseHeadSHA        string  `db:"base_head_sha"`
	CreatedAt          int64   `db:"created_at"`
}

func agentsMergeNote(p Project) *string {
	if p.AgentsMerge != mergePerson && p.AgentsRights != rightsFull {
		return new(agentsMergeRightsNote)
	}
	return nil
}

func isDraftUnsupportedError(err error) bool {
	if github.KindOf(err) != github.Refused {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "draft")
}

func recordAgentPull(ctx context.Context, q *store.Q, repoID string, prNumber int64, issueID, jobID, branch, nodeID, headSHA string, openedByKura bool, now int64) error {
	var row agentPullRow
	err := q.Get(ctx, &row, `SELECT * FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repoID, prNumber)
	if store.NotFound(err) {
		var seenAt *int64
		if headSHA != "" {
			seenAt = &now
		}
		return q.Insert(ctx, "agent_pulls",
			"repo_id, pr_number, issue_id, job_id, branch, opened_by_kura, node_id, head_sha, head_seen_at, created_at",
			repoID, prNumber, issueID, optional(jobID), branch, openedByKura, nodeID, headSHA, seenAt, now)
	}
	if err != nil {
		return err
	}
	nextOpened := row.OpenedByKura || openedByKura
	nextNode := firstNonEmpty(nodeID, row.NodeID)
	nextHead := row.HeadSHA
	nextSeen := row.HeadSeenAt
	headChanged := headSHA != "" && headSHA != row.HeadSHA
	if headChanged {
		nextHead = headSHA
		nextSeen = &now
	}
	if err := q.Exec(ctx, `UPDATE agent_pulls SET opened_by_kura = ?, node_id = ?, head_sha = ?, head_seen_at = ?, job_id = COALESCE(?, job_id) WHERE repo_id = ? AND pr_number = ?`,
		nextOpened, nextNode, nextHead, nextSeen, optional(jobID), repoID, prNumber); err != nil {
		return err
	}
	if headChanged {
		return clearActiveMergeHoldsForPull(ctx, q, repoID, prNumber, headSHA, now)
	}
	return nil
}

func (s *Service) mintRepoToken(ctx context.Context, repo gitRepo, perms map[string]string) (string, error) {
	if repo.AccountID == nil {
		return "", errGitAccount
	}
	ga, err := gitAccount(ctx, s.DB.Q(), *repo.AccountID)
	if err != nil {
		return "", err
	}
	if ga.Kind != "app" || ga.InstallationID == nil {
		return "", fail(http.StatusConflict, "git_no_access", "A connected GitHub App is required")
	}
	if ga.State == "paused" {
		return "", fail(http.StatusConflict, "git_no_access", "The GitHub App installation is suspended")
	}
	if missing := filterMissingPerms(ga.MissingPermissions, perms); len(missing) > 0 {
		return "", errMissingPermissions(missing, ga.PermissionsURL)
	}
	app, err := s.gitApp(ctx, ga.ID)
	if err != nil {
		return "", gitProblem(err)
	}
	tok, err := app.RepoToken(ctx, *ga.InstallationID, repo.ExternalID, perms)
	if err == nil {
		return tok.Token, nil
	}
	if kind := github.KindOf(err); kind == github.Refused || kind == github.NoAccess {
		inst, instErr := app.Installation(ctx, *ga.InstallationID)
		if instErr == nil && len(inst.Permissions) > 0 {
			missing := github.MissingPermissions(inst.Permissions, github.Permissions)
			needed := filterMissingPerms(missing, perms)
			if len(needed) > 0 {
				permsURL := new(firstNonEmpty(inst.URL, github.InstallationURL(inst.Account, *ga.InstallationID)))
				_ = s.recordMissingPermissions(ctx, ga.ID, missing, permsURL)
				return "", errMissingPermissions(needed, permsURL)
			}
		}
	}
	return "", s.asked(ctx, ga.ID, err)
}

func (s *Service) syncAgentPullHead(ctx context.Context, repoID string, prNumber int64, issueID, branch, nodeID, headSHA string, now int64) (agentPullRow, bool, error) {
	var row agentPullRow
	err := s.DB.Q().Get(ctx, &row, `SELECT * FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repoID, prNumber)
	if store.NotFound(err) {
		return agentPullRow{}, false, nil
	}
	if err != nil {
		return agentPullRow{}, false, err
	}
	changed := (nodeID != "" && row.NodeID != nodeID) || (headSHA != "" && row.HeadSHA != headSHA) || (headSHA != "" && row.HeadSeenAt == nil)
	if changed {
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			return recordAgentPull(ctx, q, repoID, prNumber, issueID, "", branch, nodeID, headSHA, false, now)
		}); err != nil {
			return row, false, err
		}
		if err := s.DB.Q().Get(ctx, &row, `SELECT * FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repoID, prNumber); err != nil {
			return row, false, err
		}
	}
	return row, true, nil
}

type commitCI struct {
	hasAny          bool
	anyPending      bool
	anyFailed       bool
	anyInconclusive bool
	isGreen         bool
	suitesOK        bool
	statusOK        bool
	buildOK         bool
	buildState      string
}

func (s *Service) inspectCommitCI(ctx context.Context, client *github.Client, repo gitRepo, headSHA string) commitCI {
	ci := commitCI{suitesOK: true, statusOK: true, buildOK: true}
	suites, err := client.CheckSuites(ctx, repo.Name, headSHA)
	if err != nil {
		ci.suitesOK = false
	}
	var runsErr error
	ci.hasAny, ci.anyPending, ci.anyFailed, ci.anyInconclusive, ci.statusOK, runsErr = s.evaluatePullChecks(ctx, client, repo, headSHA, suites, ci.suitesOK, nil, nil)
	if runsErr != nil {
		ci.suitesOK = false
		ci.statusOK = false
	}
	buildPassed := false
	if client.HasBuilds() {
		builds, bErr := client.Builds(ctx, repo.Name, []string{headSHA})
		if bErr != nil {
			ci.buildOK = false
		} else {
			ci.buildState = builds[headSHA].State
			buildPassed = ci.buildState == "passed"
		}
	}
	ci.isGreen = ci.suitesOK && buildPassed && ci.hasAny && !ci.anyFailed && !ci.anyPending && !ci.anyInconclusive
	return ci
}

func (s *Service) checkCommitCIGreen(ctx context.Context, client *github.Client, repo gitRepo, headSHA string) (hasAnyChecks, anyPending, anyFailed, anyInconclusive, isGreen, suitesOK bool) {
	ci := s.inspectCommitCI(ctx, client, repo, headSHA)
	return ci.hasAny, ci.anyPending, ci.anyFailed, ci.anyInconclusive, ci.isGreen, ci.suitesOK
}

func isCancelledConclusion(conclusion string) bool {
	return strings.EqualFold(conclusion, "cancelled")
}

func isGitHubActionsSuite(suite github.CheckSuite) bool {
	return suite.App != nil && strings.EqualFold(suite.App.Slug, "github-actions")
}

type workflowRunGroupKey struct {
	workflowID int64
	event      string
	headBranch string
}

func effectiveWorkflowRunTime(wr github.WorkflowRun) (time.Time, bool) {
	var best time.Time
	var ok bool
	for _, raw := range []string{wr.RunStartedAt, wr.CreatedAt} {
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			continue
		}
		if !ok || t.After(best) {
			best = t
			ok = true
		}
	}
	return best, ok
}

func workflowRunAfter(a, b github.WorkflowRun) bool {
	at, aOK := effectiveWorkflowRunTime(a)
	bt, bOK := effectiveWorkflowRunTime(b)
	if aOK && bOK && !at.Equal(bt) {
		return at.After(bt)
	}
	if a.RunNumber > 0 && b.RunNumber > 0 && a.RunNumber != b.RunNumber {
		return a.RunNumber > b.RunNumber
	}
	return a.ID > b.ID
}

// supersededCancelledSuites returns the GitHub Actions check suite IDs whose
// canceled run(s) are covered by a newer completed green run of the same
// workflow, event, and head branch on headSHA.
func supersededCancelledSuites(headSHA string, suites []github.CheckSuite, runs []github.WorkflowRun) map[int64]bool {
	if len(runs) == 0 {
		return nil
	}
	suiteByID := make(map[int64]github.CheckSuite, len(suites))
	for _, suite := range suites {
		if suite.HeadSHA != "" && suite.HeadSHA != headSHA {
			continue
		}
		suiteByID[suite.ID] = suite
	}
	bySuite := map[int64][]github.WorkflowRun{}
	latestByGroup := map[workflowRunGroupKey]github.WorkflowRun{}
	for _, wr := range runs {
		if wr.HeadSHA != headSHA {
			continue
		}
		if wr.CheckSuiteID > 0 {
			bySuite[wr.CheckSuiteID] = append(bySuite[wr.CheckSuiteID], wr)
		}
		if wr.WorkflowID <= 0 {
			continue
		}
		k := workflowRunGroupKey{workflowID: wr.WorkflowID, event: wr.Event, headBranch: wr.HeadBranch}
		if prev, ok := latestByGroup[k]; !ok || workflowRunAfter(wr, prev) {
			latestByGroup[k] = wr
		}
	}
	var superseded map[int64]bool
	for _, suite := range suites {
		if suite.HeadSHA != "" && suite.HeadSHA != headSHA {
			continue
		}
		if suite.LatestCheckRunsCount == 0 || suite.Status != "completed" || !isCancelledConclusion(suite.Conclusion) {
			continue
		}
		if !isGitHubActionsSuite(suite) {
			continue
		}
		suiteRuns := bySuite[suite.ID]
		if len(suiteRuns) == 0 {
			continue
		}
		covered := true
		for _, wr := range suiteRuns {
			if wr.WorkflowID <= 0 || wr.Status != "completed" || !isCancelledConclusion(wr.Conclusion) {
				covered = false
				break
			}
			k := workflowRunGroupKey{workflowID: wr.WorkflowID, event: wr.Event, headBranch: wr.HeadBranch}
			latest, ok := latestByGroup[k]
			if !ok || latest.ID == wr.ID || latest.CheckSuiteID == suite.ID || !workflowRunAfter(latest, wr) {
				covered = false
				break
			}
			if latest.Status != "completed" || !isGreenConclusion(latest.Conclusion) {
				covered = false
				break
			}
			latestSuite, ok := suiteByID[latest.CheckSuiteID]
			if !ok || latestSuite.LatestCheckRunsCount == 0 || latestSuite.Status != "completed" || !isGreenConclusion(latestSuite.Conclusion) {
				covered = false
				break
			}
		}
		if covered {
			if superseded == nil {
				superseded = map[int64]bool{}
			}
			superseded[suite.ID] = true
		}
	}
	return superseded
}

func (s *Service) workflowRunsForCanceledSuites(ctx context.Context, repo gitRepo, headSHA string, accountMissing *[]string, accountPermsURL **string) ([]github.WorkflowRun, bool, error) {
	if repo.AccountID == nil {
		return nil, true, nil
	}
	if accountMissing != nil && len(filterMissingPerms(*accountMissing, map[string]string{"actions": "read"})) > 0 {
		return nil, true, nil
	}
	ga, err := gitAccount(ctx, s.DB.Q(), *repo.AccountID)
	if store.NotFound(err) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	if ga.Kind != "app" || ga.InstallationID == nil || ga.State == "paused" {
		return nil, true, nil
	}
	if accountMissing == nil && len(filterMissingPerms(ga.MissingPermissions, map[string]string{"actions": "read"})) > 0 {
		return nil, true, nil
	}
	app, err := s.gitApp(ctx, ga.ID)
	if err != nil {
		return nil, false, err
	}
	tok, tokErr := app.RepoToken(ctx, *ga.InstallationID, repo.ExternalID, map[string]string{"actions": "read"})
	if tokErr != nil {
		if kind := github.KindOf(tokErr); kind == github.Refused || kind == github.NoAccess {
			if inst, instErr := app.Installation(ctx, *ga.InstallationID); instErr == nil && len(inst.Permissions) > 0 {
				missing := github.MissingPermissions(inst.Permissions, github.Permissions)
				if len(filterMissingPerms(missing, map[string]string{"actions": "read"})) > 0 {
					u := new(firstNonEmpty(inst.URL, github.InstallationURL(inst.Account, *ga.InstallationID)))
					_ = s.recordMissingPermissions(ctx, ga.ID, missing, u)
					if accountMissing != nil {
						*accountMissing = missing
					}
					if accountPermsURL != nil {
						*accountPermsURL = u
					}
					return nil, true, nil
				}
			}
		}
		return nil, false, tokErr
	}
	actionsClient := s.github().Token(tok.Token)
	runs, err := actionsClient.WorkflowRunsForSHA(ctx, repo.Name, headSHA)
	if err != nil {
		if kind := github.KindOf(err); kind == github.Refused || kind == github.NoAccess {
			return nil, true, nil
		}
		return nil, false, err
	}
	return runs, true, nil
}

func (s *Service) evaluatePullChecks(ctx context.Context, client *github.Client, repo gitRepo, headSHA string, suites []github.CheckSuite, suitesOK bool, accountMissing *[]string, accountPermsURL **string) (hasAnyChecks, anyPending, anyFailed, anyInconclusive, statusOK bool, runsErr error) {
	statusOK = true
	nonEmptySuites := 0
	nonCancelledInconclusive := false
	var canceledActionsSuites []github.CheckSuite
	for _, suite := range suites {
		if suite.HeadSHA != "" && suite.HeadSHA != headSHA {
			continue
		}
		if suite.LatestCheckRunsCount == 0 {
			continue
		}
		nonEmptySuites++
		if suite.Status != "completed" {
			anyPending = true
			continue
		}
		if isFailureConclusion(suite.Conclusion) {
			anyFailed = true
		} else if !isGreenConclusion(suite.Conclusion) {
			if isCancelledConclusion(suite.Conclusion) && isGitHubActionsSuite(suite) {
				canceledActionsSuites = append(canceledActionsSuites, suite)
			} else {
				nonCancelledInconclusive = true
				anyInconclusive = true
			}
		}
	}
	if len(canceledActionsSuites) > 0 {
		if anyFailed || nonCancelledInconclusive {
			anyInconclusive = true
		} else {
			runs, ok, err := s.workflowRunsForCanceledSuites(ctx, repo, headSHA, accountMissing, accountPermsURL)
			if !ok || err != nil {
				return true, anyPending, anyFailed, true, false, err
			}
			superseded := supersededCancelledSuites(headSHA, suites, runs)
			for _, suite := range canceledActionsSuites {
				if !superseded[suite.ID] {
					anyInconclusive = true
					break
				}
			}
		}
	}
	if nonEmptySuites > 0 {
		return true, anyPending, anyFailed, anyInconclusive, true, nil
	}
	if !suitesOK {
		return false, false, false, false, true, nil
	}
	cs, err := client.CommitStatus(ctx, repo.Name, headSHA)
	if err != nil {
		return false, false, false, true, false, nil
	}
	if cs.TotalCount > 0 {
		switch strings.ToLower(cs.State) {
		case "success":
			return true, false, false, false, true, nil
		case "failure", "error":
			return true, false, true, false, true, nil
		default:
			return true, true, false, false, true, nil
		}
	}
	return false, false, false, false, true, nil
}

func (s *Service) promoteDraftIfReady(ctx context.Context, v *gitVisit, ap agentPullRow, pr *github.PullDetail, hasAnyChecks, isGreen, checksKnown, hasOpenQuestion bool, now int64) (noChecksExpired bool, err error) {
	if hasOpenQuestion {
		return false, nil
	}
	if !hasAnyChecks && checksKnown {
		seenAt := now
		if ap.HeadSeenAt != nil {
			seenAt = *ap.HeadSeenAt
		}
		graceEnd := seenAt + noChecksGrace.Milliseconds()
		if now < graceEnd {
			v.wakeAt(graceEnd)
			return false, nil
		}
		noChecksExpired = true
	}
	shouldPromote := pr.State == github.Draft && (isGreen || noChecksExpired) && ap.ReadyTriedHead != pr.Head && pr.NodeID != ""
	if !shouldPromote {
		return noChecksExpired, nil
	}
	tok, err := s.mintRepoToken(ctx, v.repo, map[string]string{"pull_requests": "write"})
	if err != nil {
		if _, isPerm := err.(*Error); isPerm {
			return noChecksExpired, nil
		}
		return noChecksExpired, err
	}
	if err := s.github().Token(tok).MarkPullReady(ctx, pr.NodeID); err != nil {
		kind := github.KindOf(err)
		if kind == github.Down || kind == github.Limited {
			return noChecksExpired, err
		}
		_ = s.DB.Q().Exec(ctx, `UPDATE agent_pulls SET ready_tried_head = ? WHERE repo_id = ? AND pr_number = ?`, pr.Head, v.repo.ID, pr.Number)
		return noChecksExpired, nil
	}
	pr.State = github.Open
	pr.Draft = false
	v.touchAll()
	if err := s.changeCode(ctx, v, func(q *store.Q) error {
		if err := q.Exec(ctx, `UPDATE git_changes SET state = ?, changed_at = CASE WHEN changed_at < ? THEN ? ELSE changed_at END WHERE repo_id = ? AND number = ? AND state = ?`,
			github.Open, now, now, v.repo.ID, pr.Number, github.Draft); err != nil {
			return err
		}
		return q.Exec(ctx, `UPDATE agent_pulls SET ready_tried_head = ? WHERE repo_id = ? AND pr_number = ?`, pr.Head, v.repo.ID, pr.Number)
	}); err != nil {
		return noChecksExpired, err
	}
	return noChecksExpired, nil
}

func (s *Service) requeueStaleReviewOnce(ctx context.Context, q *store.Q, p Project, is Issue, repoID string, prNumber int64, headSHA, branch, okValidForHead, skipChangesReviewID string) error {
	if p.AgentsReviewerID == nil || *p.AgentsReviewerID == "" {
		return nil
	}
	curSt, err := loadStatus(ctx, q, p.ID, is.StatusID)
	if err != nil || !isReviewStatus(curSt) {
		return err
	}
	latest, err := s.latestIssueReview(ctx, q, p, is.ID)
	if err != nil {
		return err
	}
	since, err := reviewResetAt(ctx, q, is.ID)
	if err != nil {
		return err
	}
	if latest == nil {
		// Only a review that ran and gave no verdict is brought back: where none ever ran,
		// whoever moved the issue into review has already heard why.
		if oneOf(deref(is.AgentState), agentStopped, agentNeedsApproval) {
			return nil
		}
		var ran bool
		if err := q.Get(ctx, &ran, `SELECT EXISTS (SELECT 1 FROM agent_jobs WHERE issue_id = ? AND reason = ? AND state IN ('done', 'failed'))`,
			is.ID, jobReasonReview); err != nil || !ran {
			return err
		}
	} else {
		switch latest.Verdict {
		case "ok":
			if latest.HeadSHA == headSHA || (okValidForHead != "" && latest.HeadSHA == okValidForHead) {
				return nil
			}
		case "changes":
			if latest.HeadSHA == headSHA || (skipChangesReviewID != "" && latest.ID == skipChangesReviewID) {
				return nil
			}
		default:
			return nil
		}
	}
	now := s.clock().UnixMilli()
	var startedForHead bool
	if err := q.Get(ctx, &startedForHead, `SELECT EXISTS (SELECT 1 FROM agent_jobs j
		WHERE j.issue_id = ? AND j.reason = ? AND j.head_sha = ? AND j.created_at >= ?
			AND NOT EXISTS (SELECT 1 FROM issue_reviews ir WHERE ir.job_id = j.id AND ir.head_sha <> j.head_sha))`,
		is.ID, jobReasonReview, headSHA, since); err != nil || startedForHead {
		return err
	}
	eventKey := "requeue:" + headSHA
	if already, err := reviewEventUsed(ctx, q, is.ID, repoID, prNumber, headSHA, eventKey); err != nil || already {
		return err
	}
	reviewerMain, err := mainAgent(ctx, q, *p.AgentsReviewerID)
	if err != nil {
		return err
	}
	var openReason string
	openErr := q.Get(ctx, &openReason, `SELECT reason FROM agent_jobs WHERE agent_id = ? AND issue_id = ? AND state IN ('queued', 'running', 'waiting') LIMIT 1`, reviewerMain, is.ID)
	if openErr != nil && !store.NotFound(openErr) {
		return openErr
	}
	if openErr == nil {
		if openReason == jobReasonReview {
			return clearAgentReviewWake(ctx, q, is.ID)
		}
		if oneOf(deref(is.AgentState), agentStopped, agentNeedsApproval) {
			return nil
		}
		authorMain, worked, err := authorOfIssueWork(ctx, q, is, headSHA)
		if err != nil {
			return err
		}
		if reviewerMain == authorMain || slices.Contains(worked, reviewerMain) {
			return nil
		}
		rounds, err := reviewRoundsSince(ctx, q, is.ID)
		if err != nil || rounds >= p.AgentsReviewRounds {
			return err
		}
		var reviewer struct {
			ID         string `db:"id"`
			Kind       string `db:"kind"`
			DisabledAt *int64 `db:"disabled_at"`
		}
		if err := q.Get(ctx, &reviewer, `SELECT id, kind, disabled_at FROM users WHERE id = ?`, reviewerMain); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if reviewer.Kind != "agent" || reviewer.DisabledAt != nil {
			return nil
		}
		if _, ok, err := s.reviewerCanStart(ctx, q, p, reviewerMain); err != nil || !ok {
			return err
		}
		return s.deferAgentReview(ctx, q, p, is, reviewerMain, openReason, "")
	}
	claimed, err := claimReviewEvent(ctx, q, is.ID, repoID, prNumber, headSHA, eventKey, now)
	if err != nil || !claimed {
		return err
	}
	authorMain, worked, err := authorOfIssueWork(ctx, q, is, headSHA)
	if err != nil {
		return err
	}
	if reviewerMain == authorMain || slices.Contains(worked, reviewerMain) {
		msg := "The configured reviewer authored this work; a manager needs to review the new push"
		if deferred, err := s.deferReviewUnavailableToLead(ctx, q, p, is, authorMain, reviewerMain, repoID, prNumber, headSHA, "authored", msg); err != nil {
			return err
		} else if deferred {
			return s.recordReviewNeeded(ctx, q, p, is.ID, nil, msg)
		}
		managers, err := projectManagers(ctx, q, p.WorkspaceID, p.ID)
		if err != nil {
			return err
		}
		managers = slices.DeleteFunc(managers, func(id string) bool { return id == authorMain })
		if len(managers) == 0 {
			managers, err = projectManagers(ctx, q, p.WorkspaceID, p.ID)
			if err != nil {
				return err
			}
		}
		return s.notifyReviewNeeded(ctx, q, p, is.ID, managers, msg)
	}
	rounds, err := reviewRoundsSince(ctx, q, is.ID)
	if err != nil {
		return err
	}
	if rounds >= p.AgentsReviewRounds {
		return s.waitForReviewPerson(ctx, q, p, is, authorMain, reviewLimitMessage(rounds, p.AgentsReviewRounds))
	}
	var reviewer struct {
		ID         string `db:"id"`
		Kind       string `db:"kind"`
		DisabledAt *int64 `db:"disabled_at"`
	}
	if err := q.Get(ctx, &reviewer, `SELECT id, kind, disabled_at FROM users WHERE id = ?`, reviewerMain); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if reviewer.DisabledAt != nil {
		msg := "The configured reviewer is disabled"
		if deferred, err := s.deferReviewUnavailableToLead(ctx, q, p, is, authorMain, reviewerMain, repoID, prNumber, headSHA, "disabled", msg); err != nil {
			return err
		} else if deferred {
			return s.recordReviewNeeded(ctx, q, p, is.ID, nil, msg)
		}
		managers, err := projectManagers(ctx, q, p.WorkspaceID, p.ID)
		if err != nil {
			return err
		}
		return s.notifyReviewNeeded(ctx, q, p, is.ID, managers, msg)
	}
	if reviewer.Kind != "agent" {
		return s.notifyReviewNeeded(ctx, q, p, is.ID, []string{reviewer.ID}, "New commits pushed; ready for another review")
	}
	setup, ok, err := s.reviewerCanStart(ctx, q, p, reviewerMain)
	if err != nil {
		return err
	}
	if !ok {
		msg := "The reviewer agent cannot start with current permissions; a manager needs to review the new push"
		if deferred, err := s.deferReviewUnavailableToLead(ctx, q, p, is, authorMain, reviewerMain, repoID, prNumber, headSHA, "cannot_start", msg); err != nil {
			return err
		} else if deferred {
			return s.recordReviewNeeded(ctx, q, p, is.ID, nil, msg)
		}
		managers, err := projectManagers(ctx, q, p.WorkspaceID, p.ID)
		if err != nil {
			return err
		}
		return s.notifyReviewNeeded(ctx, q, p, is.ID, managers, msg)
	}
	if err := q.Share(ctx, "runners", *setup.RunnerID); err != nil {
		return err
	}
	jobID := store.NewID()
	waitDetail, err := jobWaitReasonFor(ctx, q, jobID, is.ID, is.StatusID, reviewerMain, jobReasonReview, true)
	if err != nil {
		return err
	}
	if ok, err := isValidIssueBranch(ctx, q, is.ID, repoID, "", branch); err != nil {
		return err
	} else if !ok {
		branch = ""
	}
	if err := q.Insert(ctx, "agent_jobs", "id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, branch, head_sha, created_at",
		jobID, reviewerMain, is.ID, p.ID, setup.RunnerID, setup.Program, jobReasonReview, true, jobQueued, 0, waitDetail, branch, headSHA, now); err != nil {
		if store.Conflict(err) {
			return nil
		}
		return err
	}
	if err := q.Exec(ctx, `UPDATE agent_pr_events SET job_id = ? WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND kind = 'review' AND event_key = ?`,
		jobID, repoID, prNumber, headSHA, eventKey); err != nil {
		return err
	}
	if err := s.setIssueJobState(ctx, q, is.ID, agentQueued, agentWaiting, agentNotStarted, agentQuiet, agentWorking); err != nil {
		return err
	}
	if err := s.publishJob(ctx, q, jobID, is.ID, p.ID, "job.changed", nil); err != nil {
		return err
	}
	if waitDetail == "" {
		s.wakeRunners(q, deref(setup.RunnerID))
	}
	return nil
}

func isMergeableStateOK(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "", "clean", "has_hooks":
		return true
	default:
		return false
	}
}

func (s *Service) checkPullMergeConditions(ctx context.Context, q *store.Q, caller *Actor, p Project, is Issue, repoID, defaultBranch string, pr github.PullDetail, hasAnyChecks, isGreen, checksKnown bool, okValidForHead string) (ok bool, reason string, refuseOnce bool, err error) {
	if !p.AgentsRun || p.ArchivedAt != nil {
		return false, "Automated merging is unavailable for this project", false, nil
	}
	if p.AgentsRights != rightsFull {
		return false, agentsMergeRightsNote, false, nil
	}
	if is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil {
		return false, "The issue is not open", false, nil
	}
	if deref(is.AgentState) == agentNeedsApproval {
		return false, "The issue is stopped or waiting for approval", false, nil
	}
	if deref(is.AgentState) == agentStopped {
		allow := false
		if caller != nil && caller.Kind == "agent" && !caller.forAgent {
			var byAgent bool
			if err := q.Get(ctx, &byAgent, `SELECT EXISTS (SELECT 1 FROM events e JOIN users u ON u.id = e.actor_id
				WHERE e.id = (SELECT MAX(id) FROM events WHERE issue_id = ? AND kind = 'agent.stopped') AND e.via <> 'system' AND u.kind = 'agent')`, is.ID); err != nil {
				return false, "", false, err
			}
			if byAgent {
				okStop, stopErr := mayStopAgentJob(ctx, q, *caller, p.ID, deref(is.AssigneeID), &is)
				if stopErr != nil {
					return false, "", false, stopErr
				}
				allow = okStop
			}
		}
		if !allow {
			return false, "The issue is stopped or waiting for approval", false, nil
		}
	}
	var ap agentPullRow
	if err := q.Get(ctx, &ap, `SELECT * FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repoID, pr.Number); store.NotFound(err) {
		return false, "The pull request was not opened by Kura for this issue", false, nil
	} else if err != nil {
		return false, "", false, err
	}
	if !ap.OpenedByKura || ap.IssueID != is.ID {
		return false, "The pull request was not opened by Kura for this issue", false, nil
	}
	if pr.Branch == "" || pr.Branch == defaultBranch || pr.Branch != ap.Branch {
		return false, "The pull request branch does not match the branch Kura keeps for this issue", false, nil
	}
	if ok, err := isValidIssueBranch(ctx, q, is.ID, repoID, defaultBranch, pr.Branch); err != nil {
		return false, "", false, err
	} else if !ok {
		return false, "The pull request branch does not match the branch Kura keeps for this issue", false, nil
	}
	if pr.Base != defaultBranch {
		return false, "The pull request does not target the default branch", false, nil
	}
	if ap.BasePRNumber != nil {
		return false, fmt.Sprintf("The pull request below this one (#%d) must be merged first", *ap.BasePRNumber), false, nil
	}
	if pr.Fork {
		return false, "Fork pull requests cannot be merged automatically", false, nil
	}
	if pr.State != github.Open || pr.Draft {
		return false, "The pull request is still a draft or not open", false, nil
	}
	if !checksKnown {
		return false, "CI status could not be verified", false, nil
	}
	if !hasAnyChecks {
		return false, "No CI checks ran on this pull request; a person must merge it", true, nil
	}
	if !isGreen {
		return false, "CI is not green for the current head commit", false, nil
	}
	if pr.Mergeable == nil {
		return false, "Mergeability has not been computed yet", false, nil
	}
	if !*pr.Mergeable || !isMergeableStateOK(pr.MergeableState) {
		return false, "The pull request is not cleanly mergeable", false, nil
	}
	var openQ bool
	if err := q.Get(ctx, &openQ, `SELECT EXISTS (SELECT 1 FROM questions WHERE issue_id = ? AND state = 'open' AND holds)`, is.ID); err != nil {
		return false, "", false, err
	}
	if openQ {
		return false, "The issue has an open question or plan", false, nil
	}
	callerJobID := ""
	if caller != nil {
		callerJobID = caller.JobID
	}
	var blockingJob struct {
		ID    string `db:"id"`
		State string `db:"state"`
	}
	err = q.Get(ctx, &blockingJob, `SELECT j.id, j.state FROM agent_jobs j
		WHERE j.issue_id = ? AND j.talk_id IS NULL AND j.reason NOT IN (?, ?)
			AND j.id <> ?
			AND j.state IN ('running', 'waiting', 'queued')
			AND (
				j.pr_number = ?
				OR (j.branch <> '' AND j.branch = ?)
				OR EXISTS (
					SELECT 1 FROM agent_job_pushes ajp
					WHERE ajp.issue_id = j.issue_id AND ajp.repo_id = ? AND ajp.pr_number = ? AND ajp.agent_id = j.agent_id
				)
			)
		ORDER BY CASE j.state WHEN 'running' THEN 0 WHEN 'waiting' THEN 1 ELSE 2 END, j.id DESC LIMIT 1`,
		is.ID, jobReasonReview, jobReasonMerge, callerJobID, pr.Number, pr.Branch, repoID, pr.Number)
	if err != nil && !store.NotFound(err) {
		return false, "", false, err
	}
	if err == nil {
		return false, fmt.Sprintf("Author job (%s) is still open on %s for this pull request; wait for it, or stop it with stop_agent_job", blockingJob.State, firstNonEmpty(is.Key, issueKey(p.Key, is.Number))), false, nil
	}
	var latestRev struct {
		Verdict string `db:"verdict"`
		HeadSHA string `db:"head_sha"`
	}
	revErr := q.Get(ctx, &latestRev, `SELECT verdict, head_sha FROM issue_reviews WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, is.ID)
	if revErr != nil && !store.NotFound(revErr) {
		return false, "", false, revErr
	}
	if revErr == nil && latestRev.Verdict == "changes" {
		return false, "The latest review requested changes", false, nil
	}
	if p.AgentsMergeReviewed && (p.AgentsReviewerID == nil || *p.AgentsReviewerID == "") {
		return false, "No reviewer is configured; a person must merge this pull request", true, nil
	}
	if p.AgentsReviewerID != nil && *p.AgentsReviewerID != "" {
		approved := revErr == nil && latestRev.Verdict == "ok" &&
			(latestRev.HeadSHA == pr.Head || (okValidForHead != "" && latestRev.HeadSHA == okValidForHead))
		if !approved {
			if revErr == nil && latestRev.Verdict == "ok" && latestRev.HeadSHA != pr.Head {
				return false, "New work was pushed after the reviewer approved; waiting for a new review", false, nil
			}
			return false, "The configured reviewer has not approved the current head commit", false, nil
		}
	}
	return true, "", false, nil
}

func (s *Service) recordMergeRefusalOnce(ctx context.Context, actor Actor, p Project, issueID, repoID string, prNumber int64, headSHA, reason string) error {
	cut := cutRunes(reason, 300)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "issues", issueID); err != nil {
			return err
		}
		var ap struct {
			MergedByRule       string `db:"merged_by_rule"`
			MergeRefusedHead   string `db:"merge_refused_head"`
			MergeRefusedReason string `db:"merge_refused_reason"`
		}
		if err := q.Get(ctx, &ap, `SELECT merged_by_rule, merge_refused_head, merge_refused_reason FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repoID, prNumber); store.NotFound(err) || (err == nil && ap.MergedByRule != "") {
			return nil
		} else if err != nil {
			return err
		}
		sameCurrent := ap.MergeRefusedHead == headSHA && ap.MergeRefusedReason == cut
		if err := q.Exec(ctx, `UPDATE agent_pulls SET merge_refused_head = ?, merge_refused_reason = ?,
			merge_claimed_head = CASE WHEN merge_claimed_head = ? THEN '' ELSE merge_claimed_head END,
			merge_claimed_at = CASE WHEN merge_claimed_head = ? THEN NULL ELSE merge_claimed_at END
			WHERE repo_id = ? AND pr_number = ? AND merged_by_rule = ''`,
			headSHA, cut, headSHA, headSHA, repoID, prNumber); err != nil {
			return err
		}
		if err := clearActiveMergeHold(ctx, q, repoID, prNumber, headSHA, s.clock().UnixMilli()); err != nil {
			return err
		}
		if sameCurrent {
			return nil
		}
		var seen bool
		if err := q.Get(ctx, &seen, `SELECT EXISTS (SELECT 1 FROM events
			WHERE issue_id = ? AND kind = 'issue.merge_refused' AND field = 'merge'
				AND COALESCE(old_value, '') = ? AND COALESCE(new_value, '') = ?)`,
			issueID, headSHA, cut); err != nil || seen {
			return err
		}
		deferred := false
		if actor.Kind != "agent" || actor.UserID == "" {
			is, err := loadIssue(ctx, q, issueID)
			if err != nil && !store.NotFound(err) {
				return err
			}
			if err == nil {
				authorMain, _, err := authorOfIssueWork(ctx, q, is, headSHA)
				if err != nil {
					return err
				}
				causeKey := fmt.Sprintf("pr:%s:%d:%s", repoID, prNumber, headSHA)
				deferred, err = s.deferStuckToLead(ctx, q, p, is, authorMain, stuckCauseMergeRefused, causeKey, "", "", cut)
				if err != nil {
					return err
				}
			}
		}
		e := issueEvent(p, issueID, "issue.merge_refused").changed("merge", optional(headSHA), optional(cut))
		if !deferred {
			managers, err := projectManagers(ctx, q, p.WorkspaceID, p.ID)
			if err != nil {
				return err
			}
			e.Tell = managers
		}
		return s.record(ctx, q, systemActor, e)
	})
}

func (s *Service) recordTemporaryMergeRefusalOnce(ctx context.Context, actor Actor, p Project, issueID, repoID string, prNumber int64, headSHA, reason string) error {
	cut := cutRunes(reason, 300)
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "issues", issueID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE agent_pulls SET merge_claimed_head = '', merge_claimed_at = NULL
			WHERE repo_id = ? AND pr_number = ? AND merge_claimed_head = ?`,
			repoID, prNumber, headSHA); err != nil {
			return err
		}
		var seen bool
		if err := q.Get(ctx, &seen, `SELECT EXISTS (SELECT 1 FROM events
			WHERE issue_id = ? AND kind = 'issue.merge_refused' AND field = 'merge'
				AND COALESCE(old_value, '') = ? AND COALESCE(new_value, '') = ?)`,
			issueID, headSHA, cut); err != nil || seen {
			return err
		}
		deferred := false
		if actor.Kind != "agent" || actor.UserID == "" {
			is, err := loadIssue(ctx, q, issueID)
			if err != nil && !store.NotFound(err) {
				return err
			}
			if err == nil {
				authorMain, _, err := authorOfIssueWork(ctx, q, is, headSHA)
				if err != nil {
					return err
				}
				causeKey := fmt.Sprintf("pr:%s:%d:%s:temp", repoID, prNumber, headSHA)
				deferred, err = s.deferStuckToLead(ctx, q, p, is, authorMain, stuckCauseMergeRefused, causeKey, "", "temporary", cut)
				if err != nil {
					return err
				}
			}
		}
		e := issueEvent(p, issueID, "issue.merge_refused").changed("merge", optional(headSHA), optional(cut))
		if !deferred {
			managers, err := projectManagers(ctx, q, p.WorkspaceID, p.ID)
			if err != nil {
				return err
			}
			e.Tell = managers
		}
		return s.record(ctx, q, systemActor, e)
	})
}

const (
	mergeRefusedOutsideCommit = "A commit on this pull request was not pushed by the runner for this issue; a person must merge it"
	mergeWakeWaitPRsPrefix    = "waiting_for_pr: "
)

func (s *Service) pullLandedInDefault(ctx context.Context, q *store.Q, repoID string, prNumber int64, defaultBranch string) (bool, error) {
	if defaultBranch == "" {
		return false, nil
	}
	var at struct {
		State    string `db:"state"`
		Base     string `db:"base"`
		Fork     bool   `db:"fork"`
		MergedAt *int64 `db:"merged_at"`
	}
	err := q.Get(ctx, &at, `SELECT state, COALESCE(base, '') AS base, fork, merged_at FROM git_changes WHERE repo_id = ? AND number = ?`, repoID, prNumber)
	seen := map[string]bool{}
	var prevMergedAt *int64
	for range maxStackDepth + 2 {
		if store.NotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if at.Fork || at.State != github.Merged || at.Base == "" || at.MergedAt == nil || *at.MergedAt <= 0 {
			return false, nil
		}
		if prevMergedAt != nil && *at.MergedAt < *prevMergedAt {
			return false, nil
		}
		if at.Base == defaultBranch {
			return true, nil
		}
		if seen[at.Base] {
			return false, nil
		}
		seen[at.Base] = true
		prev := *at.MergedAt
		prevMergedAt = &prev
		branch := at.Base
		err = q.Get(ctx, &at, `SELECT state, COALESCE(base, '') AS base, fork, merged_at FROM git_changes
			WHERE repo_id = ? AND branch = ? AND number > 0 AND NOT fork ORDER BY number DESC LIMIT 1`, repoID, branch)
	}
	return false, nil
}

func (s *Service) checkPullCommitsFromRunner(ctx context.Context, client *github.Client, repoName, repoID, defaultBranch string, prNumber int64, issueID string) (bool, string, bool, error) {
	commits, truncated, err := client.PullCommits(ctx, repoName, prNumber, maxPullCommitsCheck)
	if err != nil {
		return false, "", false, err
	}
	if truncated {
		return false, "Too many commits on this pull request to verify runner origin; a person must merge it", true, nil
	}
	if len(commits) == 0 {
		return false, "No commits were found on this pull request", true, nil
	}
	q := s.DB.Q()
	var pushed []string
	if err := q.Select(ctx, &pushed, `SELECT head_sha FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND issue_id = ?`, repoID, prNumber, issueID); err != nil {
		return false, "", false, err
	}
	allowed := make(map[string]bool, len(pushed))
	for _, sha := range pushed {
		allowed[strings.ToLower(sha)] = true
	}
	var missing []string
	missingSeen := make(map[string]bool)
	for _, cm := range commits {
		sha := strings.ToLower(cm.SHA)
		if !allowed[sha] && !missingSeen[sha] {
			missingSeen[sha] = true
			missing = append(missing, sha)
		}
	}
	if len(missing) == 0 {
		return true, "", false, nil
	}
	if defaultBranch == "" {
		return false, mergeRefusedOutsideCommit, true, nil
	}
	type otherPush struct {
		HeadSHA   string `db:"head_sha"`
		PRNumber  int64  `db:"pr_number"`
		IssueID   string `db:"issue_id"`
		HasChange bool   `db:"has_change"`
		State     string `db:"state"`
		Base      string `db:"base"`
		Fork      bool   `db:"fork"`
	}
	var f filter
	f.add("ajp.repo_id = ?", repoID)
	f.in("ajp.head_sha", missing)
	var rows []otherPush
	if err := q.Select(ctx, &rows, `SELECT ajp.head_sha, ajp.pr_number, ajp.issue_id,
		(gc.id IS NOT NULL) AS has_change,
		COALESCE(gc.state, '') AS state,
		COALESCE(gc.base, '') AS base,
		COALESCE(gc.fork, FALSE) AS fork
		FROM agent_job_pushes ajp
		LEFT JOIN git_changes gc ON gc.repo_id = ajp.repo_id AND gc.number = ajp.pr_number
		WHERE `+f.String()+` ORDER BY ajp.pr_number`, f.args...); err != nil {
		return false, "", false, err
	}
	bySHA := make(map[string][]otherPush, len(missing))
	for _, r := range rows {
		sha := strings.ToLower(r.HeadSHA)
		bySHA[sha] = append(bySHA[sha], r)
	}
	landedCache := make(map[int64]bool)
	var waitOpen, waitUnlanded, closedPRs []int64
	for _, sha := range missing {
		cands := bySHA[sha]
		if len(cands) == 0 {
			return false, mergeRefusedOutsideCommit, true, nil
		}
		landed := false
		var openCand, unlandedCand, closedCand int64
		for _, c := range cands {
			if c.PRNumber == prNumber || !c.HasChange || c.Fork {
				continue
			}
			switch c.State {
			case github.Merged:
				okLanded, cached := landedCache[c.PRNumber]
				if !cached {
					okLanded, err = s.pullLandedInDefault(ctx, q, repoID, c.PRNumber, defaultBranch)
					if err != nil {
						return false, "", false, err
					}
					landedCache[c.PRNumber] = okLanded
				}
				if okLanded {
					landed = true
				} else if c.Base != "" && unlandedCand == 0 {
					unlandedCand = c.PRNumber
				}
			case github.Open, github.Draft:
				if openCand == 0 {
					openCand = c.PRNumber
				}
			case github.Closed:
				if closedCand == 0 {
					closedCand = c.PRNumber
				}
			}
			if landed {
				break
			}
		}
		if landed {
			continue
		}
		switch {
		case openCand != 0:
			waitOpen = append(waitOpen, openCand)
		case unlandedCand != 0:
			waitUnlanded = append(waitUnlanded, unlandedCand)
		case closedCand != 0:
			closedPRs = append(closedPRs, closedCand)
		default:
			return false, mergeRefusedOutsideCommit, true, nil
		}
	}
	switch {
	case len(closedPRs) > 0:
		return false, fmt.Sprintf("A commit on this pull request was pushed for %s, which was closed without merging; a person must merge this pull request", formatBlockerPRNums(closedPRs)), true, nil
	case len(waitOpen) > 0:
		return false, fmt.Sprintf("A commit on this pull request was pushed for %s, which is not merged into %s yet; merge it first or have a person merge this pull request", formatBlockerPRNums(waitOpen), defaultBranch), false, nil
	case len(waitUnlanded) > 0:
		return false, fmt.Sprintf("A commit on this pull request was pushed for %s, which is merged but not yet in %s; land it in %s first or have a person merge this pull request", formatBlockerPRNums(waitUnlanded), defaultBranch, defaultBranch), false, nil
	}
	return true, "", false, nil
}

func (s *Service) claimAndMergePull(ctx context.Context, actor Actor, rule string, p Project, is Issue, repo gitRepo, pr github.PullDetail) (MergePullResult, bool, error) {
	now := s.clock().UnixMilli()
	var claimed bool
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "issues", is.ID); err != nil {
			return err
		}
		var ap agentPullRow
		if err := q.Get(ctx, &ap, `SELECT * FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repo.ID, pr.Number); store.NotFound(err) {
			if rule == mergeTopAgent {
				return fail(http.StatusConflict, "wrong_state", "No open pull request opened by Kura was found for this issue")
			}
			return nil
		} else if err != nil {
			return err
		}
		if ap.MergedByRule != "" {
			if rule == mergeTopAgent {
				return fail(http.StatusConflict, "wrong_state", "The pull request has already been merged")
			}
			return nil
		}
		if rule != mergeTopAgent && ap.MergeRefusedHead == pr.Head {
			return nil
		}
		if ap.MergeClaimedHead == pr.Head && ap.MergeClaimedAt != nil && now-*ap.MergeClaimedAt < mergeClaimLease.Milliseconds() {
			if rule == mergeTopAgent {
				return fail(http.StatusConflict, "wrong_state", "The pull request merge is already in progress")
			}
			return nil
		}
		if err := q.Exec(ctx, `UPDATE agent_pulls SET merge_claimed_head = ?, merge_claimed_at = ? WHERE repo_id = ? AND pr_number = ?`,
			pr.Head, now, repo.ID, pr.Number); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	if err != nil || !claimed {
		return MergePullResult{}, false, err
	}
	releaseClaim := func() {
		_ = s.DB.Q().Exec(ctx, `UPDATE agent_pulls SET merge_claimed_head = '', merge_claimed_at = NULL WHERE repo_id = ? AND pr_number = ? AND merge_claimed_head = ?`,
			repo.ID, pr.Number, pr.Head)
	}

	tok, err := s.mintRepoToken(ctx, repo, map[string]string{"pull_requests": "write", "contents": "write"})
	if err != nil {
		if e, ok := err.(*Error); ok {
			if e.Code == codeGitPermissions {
				if recErr := s.recordMergeRefusalOnce(ctx, actor, p, is.ID, repo.ID, pr.Number, pr.Head, e.Message); recErr != nil {
					releaseClaim()
				}
			} else {
				releaseClaim()
			}
			return MergePullResult{}, false, err
		}
		releaseClaim()
		return MergePullResult{}, false, err
	}
	writeClient := s.github().Token(tok)

	commitsOK, commitReason, permanent, err := s.checkPullCommitsFromRunner(ctx, writeClient, repo.Name, repo.ID, repo.branch(), pr.Number, is.ID)
	if err != nil {
		releaseClaim()
		return MergePullResult{}, false, err
	}
	if !commitsOK {
		if permanent {
			if recErr := s.recordMergeRefusalOnce(ctx, actor, p, is.ID, repo.ID, pr.Number, pr.Head, commitReason); recErr != nil {
				releaseClaim()
				return MergePullResult{}, false, recErr
			}
		} else {
			if recErr := s.recordTemporaryMergeRefusalOnce(ctx, actor, p, is.ID, repo.ID, pr.Number, pr.Head, commitReason); recErr != nil {
				releaseClaim()
				return MergePullResult{}, false, recErr
			}
			if rule == mergeTopAgent {
				if rErr := s.recordMergeWakeRefusal(ctx, repo.ID, pr.Number, pr.Head, mergeWakeWaitPRsPrefix+commitReason); rErr != nil {
					s.Log.Warn("failed to record merge wake refusal", "repo", repo.Name, "pr", pr.Number, "err", rErr)
				}
			}
		}
		return MergePullResult{}, false, fail(http.StatusConflict, "merge_refused", commitReason)
	}

	settings, err := writeClient.RepoMergeSettings(ctx, repo.Name)
	if err != nil {
		releaseClaim()
		return MergePullResult{}, false, err
	}
	method := settings.PreferredMergeMethod()
	if method == "" {
		msg := "No allowed merge method (squash, merge, rebase) is enabled on the repository"
		if recErr := s.recordMergeRefusalOnce(ctx, actor, p, is.ID, repo.ID, pr.Number, pr.Head, msg); recErr != nil {
			releaseClaim()
			return MergePullResult{}, false, recErr
		}
		return MergePullResult{}, false, fail(http.StatusConflict, "merge_refused", msg)
	}

	mergeIn := github.MergePullInput{SHA: pr.Head, MergeMethod: method}
	if method == "squash" {
		var coauthor string
		if p.AgentsCoauthor {
			prog, progErr := s.pullAuthorProgram(ctx, repo.ID, pr.Number, pr.Head, is.ID)
			if progErr != nil {
				releaseClaim()
				return MergePullResult{}, false, progErr
			}
			coauthor = runnerrepo.ProgramCoauthor(prog)
		}
		commitTitle, commitMsg := buildSquashCommitMessage(pr.Number, pr.Title, pr.Text, s.Cfg.BaseURL, coauthor)
		mergeIn.CommitTitle = &commitTitle
		mergeIn.CommitMessage = &commitMsg
	}
	res, err := writeClient.MergePull(ctx, repo.Name, pr.Number, mergeIn)
	if err != nil {
		kind := github.KindOf(err)
		if kind == github.Down || kind == github.Limited {
			releaseClaim()
			return MergePullResult{}, false, err
		}
		msg := "GitHub refused to merge the pull request: " + cutRunes(err.Error(), 220)
		if kind == github.Refused || kind == github.NoAccess {
			if recErr := s.recordMergeRefusalOnce(ctx, actor, p, is.ID, repo.ID, pr.Number, pr.Head, msg); recErr != nil {
				releaseClaim()
			}
		} else {
			releaseClaim()
		}
		return MergePullResult{}, false, fail(http.StatusConflict, "merge_refused", msg)
	}
	if !res.Merged {
		msg := firstNonEmpty(res.Message, "GitHub did not merge the pull request")
		if recErr := s.recordMergeRefusalOnce(ctx, actor, p, is.ID, repo.ID, pr.Number, pr.Head, msg); recErr != nil {
			releaseClaim()
		}
		return MergePullResult{}, false, fail(http.StatusConflict, "merge_refused", msg)
	}

	doneAt := s.clock().UnixMilli()
	var visit gitVisit
	var mergedChangeID string
	if err := s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "issues", is.ID); err != nil {
			return err
		}
		var change Change
		changeErr := q.Get(ctx, &change, `SELECT * FROM git_changes WHERE repo_id = ? AND number = ?`, repo.ID, pr.Number)
		if changeErr != nil && !store.NotFound(changeErr) {
			return changeErr
		}
		hasChange := changeErr == nil
		var was string
		if hasChange {
			mergedChangeID = change.ID
			was = change.State
			change.State = github.Merged
			change.MergedAt = &doneAt
			if change.ChangedAt < doneAt {
				change.ChangedAt = doneAt
			}
			if err := q.Exec(ctx, `UPDATE git_changes SET state = ?, merged_at = ?, changed_at = ? WHERE id = ?`,
				change.State, change.MergedAt, change.ChangedAt, change.ID); err != nil {
				return err
			}
		}
		mergeCommitSHA := strings.ToLower(strings.TrimSpace(res.SHA))
		mergedHeadSHA := strings.ToLower(strings.TrimSpace(pr.Head))
		if !github.CommitID.MatchString(mergeCommitSHA) || !github.CommitID.MatchString(mergedHeadSHA) {
			mergeCommitSHA, mergedHeadSHA = "", ""
		}
		if err := q.Exec(ctx, `UPDATE agent_pulls SET merged_by_rule = ?, merge_claimed_head = '', merge_claimed_at = NULL, merge_refused_head = '', merge_refused_reason = '' WHERE repo_id = ? AND pr_number = ?`,
			rule, repo.ID, pr.Number); err != nil {
			return err
		}
		if err := q.Exec(ctx, `INSERT INTO agent_pull_merges (repo_id, pr_number, merge_method, merge_commit_sha, merged_head_sha)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (repo_id, pr_number) DO UPDATE SET
				merge_method = excluded.merge_method,
				merge_commit_sha = excluded.merge_commit_sha,
				merged_head_sha = excluded.merged_head_sha`,
			repo.ID, pr.Number, method, mergeCommitSHA, mergedHeadSHA); err != nil {
			return err
		}
		if err := clearActiveMergeHoldsForPull(ctx, q, repo.ID, pr.Number, "", doneAt); err != nil {
			return err
		}
		ev := issueEvent(p, is.ID, "issue.pull_merged").changed("merge", optional(pr.Head), optional(rule))
		if err := s.record(ctx, q, actor, ev); err != nil {
			return err
		}
		if hasChange {
			prs, err := selectProjectRepos(ctx, q, `WHERE pr.project_id = ? AND pr.repo_id = ? AND pr.enabled`, p.ID, repo.ID)
			if err != nil {
				return err
			}
			if len(prs) > 0 {
				visit = gitVisit{repo: repo, projects: prs, since: map[string]int64{}, touched: map[string]bool{}}
				old, err := loadLink(ctx, q, change.ID, is.ID)
				if err != nil {
					return err
				}
				if old != nil {
					since, err := movesSince(ctx, q, prs[0])
					if err != nil {
						return err
					}
					l := linkOf(old, is.ID, change, old.FoundIn, old.Moves, was, repo.branch(), since)
					if err := l.save(ctx, q); err != nil {
						return err
					}
				}
			}
			if err := syncURLs(ctx, q, "id = ?", change.ID); err != nil {
				return err
			}
			if err := clearPullWorkPaths(ctx, q, repo.ID, change.ID, &pr.Number); err != nil {
				return err
			}
			if err := s.cancelQueuedJobsForMergedPull(ctx, q, repo.ID, is.ID, pr.Number, pr.Branch); err != nil {
				return err
			}
		}
		if err := forgetHead(ctx, q, repo.ID); err != nil {
			return err
		}
		return s.askGitRepo(ctx, q, repo.ID, true)
	}); err != nil {
		return MergePullResult{}, false, err
	}
	if len(visit.projects) > 0 {
		_ = s.moveIssues(ctx, &visit)
	}
	if err := s.refreshBlockedJobsForChangeIDs(ctx, repo.ID, []blockerPRChange{{changeID: mergedChangeID, number: pr.Number, branch: pr.Branch}}, []string{is.ID}); err != nil {
		s.Log.Warn("failed to refresh blocked jobs after merge", "repo", repo.Name, "pr", pr.Number, "err", err)
	}
	if err := s.notifyDeferredUnpushedAfterMerge(ctx, repo.ID, is.ID, pr.Branch); err != nil {
		s.Log.Warn("failed to notify deferred unpushed commits after merge", "repo", repo.Name, "pr", pr.Number, "err", err)
	}
	return MergePullResult{Number: pr.Number, SHA: pr.Head, Method: method, Rule: rule}, true, nil
}

type beforeMergeLiveState struct {
	head        string
	base        string
	state       string
	draft       bool
	fork        bool
	hasConflict bool
	redCheck    bool
	okChecked   bool
	approved    bool
}

func (s *Service) askGitRepoIfBeforeMerge(ctx context.Context, q *store.Q, issueID string) error {
	var repoIDs []string
	if err := q.Select(ctx, &repoIDs, `SELECT DISTINCT a.repo_id
		FROM runner_git_actions a
		JOIN git_changes gc ON gc.repo_id = a.repo_id AND gc.number = a.pr_number
		WHERE a.issue_id = ? AND a.kind = 'follow' AND a.reason = 'before_merge'
			AND a.state IN ('queued', 'sent', 'done') AND gc.state = 'open'`, issueID); err != nil {
		return err
	}
	for _, repoID := range repoIDs {
		if err := s.askGitRepo(ctx, q, repoID, false); err != nil {
			return err
		}
	}
	return nil
}

type beforeMergeLineState struct {
	ActivePR int64
	Active   bool
	lastPR   int64
	lastEnd  int64
	prevPR   int64
	prevEnd  int64
}

func (st beforeMergeLineState) freedAtFor(prNumber int64) int64 {
	if st.lastPR != prNumber {
		return st.lastEnd
	}
	return st.prevEnd
}

func int64Val(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func firstPositiveInt64(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// activeBeforeMergePull returns the open approved pull request currently holding
// the single automatic before_merge update slot for (repoID, targetBranch), or
// ok=false if none is active (including after fall-out or 60 minutes without progress).
func (s *Service) activeBeforeMergePull(ctx context.Context, q *store.Q, repoID, targetBranch string, liveStates map[int64]beforeMergeLiveState, now int64) (int64, bool, error) {
	st, err := findActiveBeforeMergePull(ctx, q, repoID, targetBranch, liveStates, now, false)
	return st.ActivePR, st.Active, err
}

func findActiveBeforeMergePull(ctx context.Context, q *store.Q, repoID, targetBranch string, liveStates map[int64]beforeMergeLiveState, now int64, wantFreedAt bool) (beforeMergeLineState, error) {
	if repoID == "" || targetBranch == "" {
		return beforeMergeLineState{}, nil
	}
	cutoff := now - beforeMergeLineTimeout.Milliseconds()
	type row struct {
		PRNumber            int64   `db:"pr_number"`
		IssueID             string  `db:"issue_id"`
		ExpectedHead        string  `db:"expected_head"`
		State               string  `db:"state"`
		Detail              string  `db:"detail"`
		CreatedAt           int64   `db:"created_at"`
		UpdatedAt           int64   `db:"updated_at"`
		PRHead              string  `db:"pr_head"`
		BuildState          string  `db:"build_state"`
		GCState             string  `db:"gc_state"`
		GCFork              bool    `db:"gc_fork"`
		GCBase              string  `db:"gc_base"`
		GCMergedAt          *int64  `db:"gc_merged_at"`
		GCChangedAt         int64   `db:"gc_changed_at"`
		ResolvedAt          *int64  `db:"resolved_at"`
		ArchivedAt          *int64  `db:"archived_at"`
		DeletedAt           *int64  `db:"deleted_at"`
		AgentState          string  `db:"agent_state"`
		AgentStateAt        *int64  `db:"agent_state_at"`
		IssueUpdatedAt      int64   `db:"issue_updated_at"`
		ProjectArchivedAt   *int64  `db:"project_archived_at"`
		ProjectUpdatedAt    int64   `db:"project_updated_at"`
		AgentsRun           bool    `db:"agents_run"`
		AgentsMerge         string  `db:"agents_merge"`
		AgentsRights        string  `db:"agents_rights"`
		AgentsReviewerID    *string `db:"agents_reviewer_id"`
		AgentsMergeReviewed bool    `db:"agents_merge_reviewed"`
		MergedByRule        string  `db:"merged_by_rule"`
		MergeRefusedHead    string  `db:"merge_refused_head"`
		HeadSeenAt          *int64  `db:"head_seen_at"`
		BasePRNumber        *int64  `db:"base_pr_number"`
		HoldKind            string  `db:"hold_kind"`
		StoppedByPerson     bool    `db:"stopped_by_person"`
		AutoTries           int64   `db:"auto_tries"`
		RefusedAt           *int64  `db:"refused_at"`
		WakeHeldAt          *int64  `db:"wake_held_at"`
		WakeUpdatedAt       *int64  `db:"wake_updated_at"`
		FirstMergeJobAt     *int64  `db:"first_merge_job_at"`
		LastMergeJobEndedAt *int64  `db:"last_merge_job_ended_at"`
		HasOpenMergeJob     bool    `db:"has_open_merge_job"`
		HasOpenQuestion     bool    `db:"has_open_question"`
		OpenQuestionAt      *int64  `db:"open_question_at"`
		HasConflictEvent    bool    `db:"has_conflict_event"`
		ConflictEventAt     *int64  `db:"conflict_event_at"`
		MergeRefusedEventAt *int64  `db:"merge_refused_event_at"`
		HasMergedFollow     bool    `db:"has_merged_follow"`
		LatestVerdict       string  `db:"latest_verdict"`
		LatestReviewHead    string  `db:"latest_review_head"`
		LatestReviewAt      *int64  `db:"latest_review_at"`
	}
	args := []any{jobReasonMerge, jobReasonMerge}
	extraCols := ""
	whereClause := `WHERE a.repo_id = ? AND a.target_branch = ? AND a.kind = 'follow' AND a.reason = 'before_merge'
			AND gc.state = 'open' AND NOT gc.fork AND gc.base = ?
			AND NOT EXISTS (
				SELECT 1 FROM runner_git_actions a2
				WHERE a2.repo_id = a.repo_id AND a2.pr_number = a.pr_number
					AND a2.kind = 'follow' AND a2.reason = 'before_merge'
					AND NOT (a2.state = 'canceled' AND a2.detail IN ('covered by merge', 'already up to date'))
					AND (a2.created_at > a.created_at OR (a2.created_at = a.created_at AND a2.id > a.id))
			)
			AND (
				(a.state IN ('queued', 'sent') AND a.created_at > ?)
				OR (a.state = 'done' AND (
					a.updated_at > ?
					OR EXISTS (
						SELECT 1 FROM agent_jobs j
						WHERE j.issue_id = a.issue_id AND j.repo_id = a.repo_id AND j.pr_number = a.pr_number
							AND j.reason = ? AND j.head_sha = COALESCE(gc.head, '') AND j.created_at > ?
					)
				))
			)`
	if wantFreedAt {
		// Look back past leadStuckCapWindow so sweeps running after the 30m grace
		// window (and 24h cooldown checks) still see the exact holder slot end time.
		endCutoff := now - (beforeMergeLineTimeout + leadStuckCapWindow).Milliseconds()
		extraCols = `, gc.merged_at AS gc_merged_at, gc.changed_at AS gc_changed_at,
			i.agent_state_at, i.updated_at AS issue_updated_at, p.updated_at AS project_updated_at,
			ap.head_seen_at, w.held_at AS wake_held_at, w.updated_at AS wake_updated_at,
			(SELECT MAX(j.ended_at) FROM agent_jobs j
				WHERE j.issue_id = a.issue_id AND j.repo_id = a.repo_id AND j.pr_number = a.pr_number
					AND j.reason = ? AND j.head_sha = COALESCE(gc.head, '') AND j.ended_at IS NOT NULL AND j.ended_at <= ?) AS last_merge_job_ended_at,
			(SELECT MIN(q.created_at) FROM questions q
				WHERE q.issue_id = a.issue_id AND q.state = 'open' AND q.holds) AS open_question_at,
			(SELECT MIN(e.created_at) FROM agent_pr_events e
				WHERE e.repo_id = a.repo_id AND e.pr_number = a.pr_number
					AND e.head_sha = COALESCE(gc.head, '') AND e.kind = 'conflict') AS conflict_event_at,
			(SELECT MIN(e.created_at) FROM events e
				WHERE e.issue_id = a.issue_id AND e.kind = 'issue.merge_refused'
					AND COALESCE(e.old_value, '') = COALESCE(gc.head, '')) AS merge_refused_event_at,
			(SELECT ir.created_at FROM issue_reviews ir
				WHERE ir.issue_id = a.issue_id ORDER BY ir.id DESC LIMIT 1) AS latest_review_at`
		args = append(args, jobReasonMerge, now)
		whereClause = `WHERE a.repo_id = ? AND a.target_branch = ? AND a.kind = 'follow' AND a.reason = 'before_merge'
			AND a.created_at <= ?
			AND NOT EXISTS (
				SELECT 1 FROM runner_git_actions a2
				WHERE a2.repo_id = a.repo_id AND a2.pr_number = a.pr_number
					AND a2.kind = 'follow' AND a2.reason = 'before_merge'
					AND a2.created_at <= ?
					AND NOT (a2.state = 'canceled' AND a2.detail IN ('covered by merge', 'already up to date'))
					AND (a2.created_at > a.created_at OR (a2.created_at = a.created_at AND a2.id > a.id))
			)
			AND (
				(a.state IN ('queued', 'sent', 'failed', 'canceled') AND a.created_at > ?)
				OR (a.state = 'done' AND (
					a.updated_at > ?
					OR EXISTS (
						SELECT 1 FROM agent_jobs j
						WHERE j.issue_id = a.issue_id AND j.repo_id = a.repo_id AND j.pr_number = a.pr_number
							AND j.reason = ? AND j.head_sha = COALESCE(gc.head, '') AND j.created_at > ? AND j.created_at <= ?
					)
				))
			)`
		args = append(args, repoID, targetBranch, now, now, endCutoff, endCutoff, jobReasonMerge, endCutoff, now)
	} else {
		args = append(args, repoID, targetBranch, targetBranch, cutoff, cutoff, jobReasonMerge, cutoff)
	}
	var rows []row
	if err := q.Select(ctx, &rows, `SELECT a.pr_number, a.issue_id, a.expected_head, a.state, a.detail, a.created_at, a.updated_at,
			COALESCE(gc.head, '') AS pr_head, COALESCE(gc.build_state, '') AS build_state,
			gc.state AS gc_state, gc.fork AS gc_fork, COALESCE(gc.base, '') AS gc_base,
			i.resolved_at, i.archived_at, i.deleted_at, COALESCE(i.agent_state, '') AS agent_state,
			p.archived_at AS project_archived_at, p.agents_run, p.agents_merge, p.agents_rights,
			p.agents_reviewer_id, p.agents_merge_reviewed,
			COALESCE(ap.merged_by_rule, '') AS merged_by_rule,
			COALESCE(ap.merge_refused_head, '') AS merge_refused_head,
			ap.base_pr_number,
			COALESCE(w.hold_kind, '') AS hold_kind,
			COALESCE(w.stopped_by_person, FALSE) AS stopped_by_person,
			COALESCE(w.auto_tries, 0) AS auto_tries,
			w.refused_at,
			(SELECT MIN(j.created_at) FROM agent_jobs j
				WHERE j.issue_id = a.issue_id AND j.repo_id = a.repo_id AND j.pr_number = a.pr_number
					AND j.reason = ? AND j.head_sha = COALESCE(gc.head, '')) AS first_merge_job_at,
			EXISTS (SELECT 1 FROM agent_jobs j
				WHERE j.issue_id = a.issue_id AND j.repo_id = a.repo_id AND j.pr_number = a.pr_number
					AND j.reason = ? AND j.head_sha = COALESCE(gc.head, '')
					AND j.state IN ('queued', 'running', 'waiting')) AS has_open_merge_job,
			EXISTS (SELECT 1 FROM questions q
				WHERE q.issue_id = a.issue_id AND q.state = 'open' AND q.holds) AS has_open_question,
			EXISTS (SELECT 1 FROM agent_pr_events e
				WHERE e.repo_id = a.repo_id AND e.pr_number = a.pr_number
					AND e.head_sha = COALESCE(gc.head, '') AND e.kind = 'conflict') AS has_conflict_event,
			EXISTS (SELECT 1 FROM events e
				WHERE e.issue_id = a.issue_id AND e.kind = 'issue.pull_followed' AND e.field = 'head'
					AND e.old_value = a.expected_head) AS has_merged_follow,
			COALESCE((SELECT ir.verdict FROM issue_reviews ir
				WHERE ir.issue_id = a.issue_id ORDER BY ir.id DESC LIMIT 1), '') AS latest_verdict,
			COALESCE((SELECT ir.head_sha FROM issue_reviews ir
				WHERE ir.issue_id = a.issue_id ORDER BY ir.id DESC LIMIT 1), '') AS latest_review_head`+extraCols+`
		FROM runner_git_actions a
		JOIN git_changes gc ON gc.repo_id = a.repo_id AND gc.number = a.pr_number
		JOIN issues i ON i.id = a.issue_id
		JOIN projects p ON p.id = i.project_id
		LEFT JOIN agent_pulls ap ON ap.repo_id = a.repo_id AND ap.pr_number = a.pr_number
		LEFT JOIN agent_merge_wakes w ON w.repo_id = a.repo_id AND w.pr_number = a.pr_number AND w.head_sha = COALESCE(gc.head, '')
		`+whereClause+`
		ORDER BY a.created_at, a.id`, args...); err != nil {
		return beforeMergeLineState{}, err
	}
	var st beforeMergeLineState
	recordSlotEnd := func(prNum, endAt int64) {
		if endAt <= 0 {
			return
		}
		if prNum == st.lastPR {
			if endAt > st.lastEnd {
				st.lastEnd = endAt
			}
			return
		}
		if prNum == st.prevPR {
			if endAt > st.prevEnd {
				st.prevEnd = endAt
			}
			if st.prevEnd > st.lastEnd {
				st.lastPR, st.prevPR = st.prevPR, st.lastPR
				st.lastEnd, st.prevEnd = st.prevEnd, st.lastEnd
			}
			return
		}
		if endAt > st.lastEnd {
			st.prevPR, st.prevEnd = st.lastPR, st.lastEnd
			st.lastPR, st.lastEnd = prNum, endAt
		} else if endAt > st.prevEnd {
			st.prevPR, st.prevEnd = prNum, endAt
		}
	}
	for _, r := range rows {
		head := r.PRHead
		live, hasLive := liveStates[r.PRNumber]
		active := true
		var exitAt int64
		markExit := func(ts int64) {
			active = false
			if !wantFreedAt || ts <= 0 || ts > now {
				return
			}
			if ts < r.CreatedAt {
				ts = r.CreatedAt
			}
			if exitAt == 0 || ts < exitAt {
				exitAt = ts
			}
		}
		if r.GCState != "open" || r.GCFork || r.GCBase != targetBranch {
			if r.GCState == "merged" && r.GCMergedAt != nil && *r.GCMergedAt > 0 {
				markExit(*r.GCMergedAt)
			} else {
				markExit(r.GCChangedAt)
			}
		}
		if hasLive {
			if live.fork || live.state != github.Open || live.draft || live.base != targetBranch || live.hasConflict || live.redCheck {
				active = false
			}
			if live.head != "" {
				head = live.head
			}
		}
		if head == "" {
			markExit(r.GCChangedAt)
		}
		headChangeAt := r.GCChangedAt
		if r.HeadSeenAt != nil && *r.HeadSeenAt >= r.CreatedAt {
			headChangeAt = *r.HeadSeenAt
		}
		slotTimeoutAt := r.CreatedAt + beforeMergeLineTimeout.Milliseconds()
		if r.State == "done" {
			if r.Detail != "up_to_date" && (r.ExpectedHead == head || !r.HasMergedFollow) {
				markExit(r.UpdatedAt)
			} else {
				progressAt := r.UpdatedAt
				if r.FirstMergeJobAt != nil && (!wantFreedAt || *r.FirstMergeJobAt <= now) && *r.FirstMergeJobAt > progressAt {
					progressAt = *r.FirstMergeJobAt
				}
				slotTimeoutAt = progressAt + beforeMergeLineTimeout.Milliseconds()
				if progressAt <= cutoff {
					markExit(slotTimeoutAt)
				}
			}
		} else if r.State == "queued" || r.State == "sent" {
			if r.ExpectedHead != head {
				markExit(headChangeAt)
			}
			if r.CreatedAt <= cutoff {
				markExit(slotTimeoutAt)
			}
		} else {
			markExit(r.UpdatedAt)
		}
		if wantFreedAt && slotTimeoutAt <= now {
			markExit(slotTimeoutAt)
		}
		if r.ResolvedAt != nil {
			markExit(*r.ResolvedAt)
		}
		if r.ArchivedAt != nil {
			markExit(*r.ArchivedAt)
		}
		if r.DeletedAt != nil {
			markExit(*r.DeletedAt)
		}
		if oneOf(r.AgentState, agentStopped, agentNeedsApproval) {
			markExit(firstPositiveInt64(int64Val(r.AgentStateAt), r.IssueUpdatedAt))
		}
		if r.ProjectArchivedAt != nil {
			markExit(*r.ProjectArchivedAt)
		}
		if !r.AgentsRun || r.AgentsRights != rightsFull || r.AgentsMerge == mergePerson {
			markExit(r.ProjectUpdatedAt)
		}
		if r.MergedByRule != "" {
			markExit(firstPositiveInt64(int64Val(r.GCMergedAt), r.GCChangedAt))
		}
		if r.MergeRefusedHead != "" && r.MergeRefusedHead == head {
			markExit(firstPositiveInt64(int64Val(r.MergeRefusedEventAt), r.GCChangedAt))
		}
		if r.BasePRNumber != nil {
			markExit(r.UpdatedAt)
		}
		if r.HoldKind != "" && r.HoldKind != "follow" {
			markExit(firstPositiveInt64(int64Val(r.WakeHeldAt), int64Val(r.WakeUpdatedAt)))
		}
		if r.StoppedByPerson {
			markExit(int64Val(r.WakeUpdatedAt))
		}
		if r.RefusedAt != nil {
			markExit(*r.RefusedAt)
		}
		if r.AutoTries >= maxMergeAutoTries && !r.HasOpenMergeJob {
			markExit(firstPositiveInt64(int64Val(r.LastMergeJobEndedAt), int64Val(r.WakeUpdatedAt)))
		}
		if r.HasOpenQuestion {
			markExit(int64Val(r.OpenQuestionAt))
		}
		if r.HasConflictEvent {
			markExit(int64Val(r.ConflictEventAt))
		}
		if r.BuildState == "failed" {
			markExit(r.GCChangedAt)
		}
		if r.LatestVerdict == "changes" || ((r.AgentsMergeReviewed || deref(r.AgentsReviewerID) != "") && r.LatestVerdict != "ok") {
			markExit(firstPositiveInt64(int64Val(r.LatestReviewAt), r.CreatedAt))
		} else if r.LatestVerdict == "ok" && r.LatestReviewHead != "" && r.LatestReviewHead != head && head != "" {
			if hasLive && live.okChecked {
				if !live.approved {
					active = false
				}
			} else if active || wantFreedAt {
				followedFrom, err := loadFollowedMerges(ctx, q, r.IssueID, repoID, r.PRNumber)
				if err != nil {
					return beforeMergeLineState{}, err
				}
				if !reviewHeadCoversPR(r.LatestReviewHead, head, followedFrom) {
					markExit(headChangeAt)
				}
			}
		}
		if active {
			return beforeMergeLineState{ActivePR: r.PRNumber, Active: true}, nil
		}
		if wantFreedAt {
			recordSlotEnd(r.PRNumber, exitAt)
		}
	}
	return st, nil
}

func (s *Service) tryAutoMergePull(ctx context.Context, v *gitVisit, p Project, is Issue, pr github.PullDetail, defaultHead, agentID string, hasAnyChecks, isGreen, checksKnown, noChecksExpired bool, okValidForHead string, liveStates map[int64]beforeMergeLiveState) error {
	if p.AgentsMerge != mergeAuto || p.AgentsRights != rightsFull {
		return nil
	}
	ok, reason, refuseOnce, err := s.checkPullMergeConditions(ctx, s.DB.Q(), nil, p, is, v.repo.ID, v.repo.branch(), pr, hasAnyChecks, isGreen, checksKnown, okValidForHead)
	if err != nil {
		return err
	}
	if !ok {
		if refuseOnce && (noChecksExpired || (hasAnyChecks && isGreen)) {
			return s.recordMergeRefusalOnce(ctx, systemActor, p, is.ID, v.repo.ID, pr.Number, pr.Head, reason)
		}
		return nil
	}
	if p.AgentsFollow != followNever && defaultHead != "" && pr.Base == v.repo.branch() {
		if behind, bOK, bErr := s.checkPullBehind(ctx, v.client, v.repo.Name, defaultHead, pr.Head); bErr == nil && bOK && behind {
			var refuseOutside bool
			err := s.DB.Tx(ctx, func(q *store.Q) error {
				if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
					return err
				}
				if err := q.Lock(ctx, "issues", is.ID); err != nil {
					return err
				}
				activePR, active, err := s.activeBeforeMergePull(ctx, q, v.repo.ID, v.repo.branch(), liveStates, s.clock().UnixMilli())
				if err != nil || (active && activePR != pr.Number) {
					return err
				}
				queued, qErr := s.queueFollowAction(ctx, q, p, is, v.repo, pr.Number, pr.Branch, v.repo.branch(), pr.Head, defaultHead, agentID, "before_merge", true)
				if qErr != nil || queued {
					return qErr
				}
				var pushed bool
				if err := q.Get(ctx, &pushed, `SELECT EXISTS (SELECT 1 FROM agent_job_pushes
					WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND issue_id = ? AND agent_id = ?)`,
					v.repo.ID, pr.Number, pr.Head, is.ID, agentID); err != nil {
					return err
				}
				if !pushed && pr.Head != "" && agentID != "" &&
					p.AgentsRun && p.ArchivedAt == nil && p.AgentsRights == rightsFull &&
					is.ResolvedAt == nil && is.ArchivedAt == nil && is.DeletedAt == nil &&
					!oneOf(deref(is.AgentState), agentStopped, agentNeedsApproval) {
					refuseOutside = true
				}
				return nil
			})
			if err != nil {
				return err
			}
			if refuseOutside {
				return s.recordMergeRefusalOnce(ctx, systemActor, p, is.ID, v.repo.ID, pr.Number, pr.Head, mergeRefusedOutsideCommit)
			}
			return nil
		}
	}
	_, _, err = s.claimAndMergePull(ctx, systemActor, mergeAuto, p, is, v.repo, pr)
	if err != nil {
		if _, isAppErr := err.(*Error); isAppErr {
			return nil
		}
		return err
	}
	v.touch(p.ID)
	return nil
}

func eligibleTopAgentForMerge(ctx context.Context, q *store.Q, p Project, is Issue, headSHA string) (string, AgentSetup, bool, error) {
	authorMain, worked, err := authorOfIssueWork(ctx, q, is, headSHA)
	if err != nil || authorMain == "" {
		return "", AgentSetup{}, false, err
	}
	authorOwner, err := agentOwner(ctx, q, authorMain)
	if err != nil || authorOwner == "" {
		return "", AgentSetup{}, false, err
	}
	var leadID string
	err = q.Get(ctx, &leadID, `SELECT n.agent_id FROM team_nodes n
		JOIN users u ON u.id = n.agent_id
		LEFT JOIN users m ON m.id = u.program_of
		WHERE n.project_id = ? AND n.team_of = ? AND n.parent_id IS NULL
			AND COALESCE(u.owner_id, m.owner_id) = n.team_of
		ORDER BY n.id LIMIT 1`, p.ID, authorOwner)
	if store.NotFound(err) {
		return "", AgentSetup{}, false, nil
	}
	if err != nil {
		return "", AgentSetup{}, false, err
	}
	leadMain, err := mainAgent(ctx, q, leadID)
	if err != nil || leadMain == "" {
		return "", AgentSetup{}, false, err
	}
	if leadMain == authorMain || slices.Contains(worked, leadMain) {
		return "", AgentSetup{}, false, nil
	}
	var leadUser struct {
		Kind       string `db:"kind"`
		DisabledAt *int64 `db:"disabled_at"`
		PausedAt   *int64 `db:"agent_paused_at"`
	}
	if err := q.Get(ctx, &leadUser, `SELECT kind, disabled_at, agent_paused_at FROM users WHERE id = ?`, leadMain); store.NotFound(err) {
		return "", AgentSetup{}, false, nil
	} else if err != nil {
		return "", AgentSetup{}, false, err
	}
	if leadUser.Kind != "agent" || leadUser.DisabledAt != nil || leadUser.PausedAt != nil {
		return "", AgentSetup{}, false, nil
	}
	setup, err := loadSetup(ctx, q, leadMain)
	if store.NotFound(err) || (err == nil && (!setup.Enabled || setup.RunnerID == nil)) {
		return "", AgentSetup{}, false, nil
	}
	if err != nil {
		return "", AgentSetup{}, false, err
	}
	if err := applyTeamNodeOverrides(ctx, q, p.ID, leadMain, &setup); err != nil {
		return "", AgentSetup{}, false, err
	}
	var runnerOK bool
	if err := q.Get(ctx, &runnerOK, `SELECT EXISTS (SELECT 1 FROM runners r JOIN users u ON u.id = r.user_id WHERE r.id = ? AND r.user_id = ? AND u.disabled_at IS NULL)`,
		*setup.RunnerID, authorOwner); err != nil || !runnerOK {
		return "", AgentSetup{}, false, err
	}
	if lvl, err := agentProjectLevel(ctx, q, leadMain, p.ID); err != nil || lvl < canWrite {
		return "", AgentSetup{}, false, err
	}
	return leadMain, setup, true, nil
}

func hasApprovedReview(ctx context.Context, q *store.Q, issueID, headSHA, okValidForHead string) (bool, error) {
	var latestRev struct {
		Verdict string `db:"verdict"`
		HeadSHA string `db:"head_sha"`
	}
	err := q.Get(ctx, &latestRev, `SELECT verdict, head_sha FROM issue_reviews WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, issueID)
	if store.NotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return latestRev.Verdict == "ok" &&
		(latestRev.HeadSHA == headSHA || (okValidForHead != "" && latestRev.HeadSHA == okValidForHead)), nil
}

func isPassingMergeFailure(err error) bool {
	if err == nil {
		return false
	}
	if kind := github.KindOf(err); kind != 0 {
		return kind == github.Down || kind == github.Limited
	}
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Code == "git_down" || e.Code == "git_limited"
	}
	return false
}

func mergeWakeFailureReason(err error) string {
	if ge, ok := errors.AsType[*github.Error](err); ok {
		err = gitProblem(ge)
	}
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Message
	}
	return err.Error()
}

func (s *Service) mergeWakeHeadForJob(ctx context.Context, jobID, repoID string, prNumber int64) string {
	var head string
	if jobID != "" {
		if err := s.DB.Q().Get(ctx, &head, `SELECT head_sha FROM agent_merge_wakes WHERE job_id = ? AND repo_id = ? AND pr_number = ? LIMIT 1`, jobID, repoID, prNumber); err == nil && head != "" {
			return head
		}
	}
	_ = s.DB.Q().Get(ctx, &head, `SELECT COALESCE(head, '') FROM git_changes WHERE repo_id = ? AND number = ?`, repoID, prNumber)
	return head
}

func (s *Service) recordMergeWakeRefusal(ctx context.Context, repoID string, prNumber int64, headSHA, reason string) error {
	if headSHA == "" {
		return nil
	}
	now := s.clock().UnixMilli()
	return s.DB.Q().Exec(ctx, `UPDATE agent_merge_wakes SET refused_reason = ?, refused_at = ?, updated_at = ?
		WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND attempts = 1 AND refused_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM agent_pulls ap WHERE ap.repo_id = agent_merge_wakes.repo_id AND ap.pr_number = agent_merge_wakes.pr_number AND ap.merge_refused_head = agent_merge_wakes.head_sha)`,
		cutRunes(reason, 300), now, now, repoID, prNumber, headSHA)
}

func (s *Service) askGitRepoIfMergePending(ctx context.Context, q *store.Q, projectID, issueID string) error {
	var p struct {
		AgentsMerge  string `db:"agents_merge"`
		AgentsRights string `db:"agents_rights"`
		AgentsRun    bool   `db:"agents_run"`
	}
	if err := q.Get(ctx, &p, `SELECT agents_merge, agents_rights, agents_run FROM projects WHERE id = ?`, projectID); err != nil {
		if store.NotFound(err) {
			return nil
		}
		return err
	}
	if !p.AgentsRun || p.AgentsMerge != mergeTopAgent || p.AgentsRights != rightsFull {
		return nil
	}
	var verdict string
	if err := q.Get(ctx, &verdict, `SELECT verdict FROM issue_reviews WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, issueID); err != nil {
		if store.NotFound(err) {
			return nil
		}
		return err
	}
	if verdict != "ok" {
		return nil
	}
	var repoID string
	if err := q.Get(ctx, &repoID, `SELECT ap.repo_id FROM agent_pulls ap
		JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
		WHERE ap.issue_id = ? AND gc.state IN ('open', 'draft') AND NOT gc.fork
		ORDER BY ap.created_at DESC LIMIT 1`, issueID); err == nil && repoID != "" {
		return s.askGitRepo(ctx, q, repoID, false)
	} else if err != nil && !store.NotFound(err) {
		return err
	}
	return nil
}

func (s *Service) tryTopAgentMergeWake(ctx context.Context, v *gitVisit, p Project, is Issue, pr github.PullDetail, defaultHead string, hasAnyChecks, isGreen, checksKnown bool, okValidForHead string, liveStates map[int64]beforeMergeLiveState) error {
	if p.AgentsMerge != mergeTopAgent || p.AgentsRights != rightsFull || !p.AgentsRun || p.ArchivedAt != nil {
		return nil
	}
	if approved, err := hasApprovedReview(ctx, s.DB.Q(), is.ID, pr.Head, okValidForHead); err != nil || !approved {
		return err
	}
	ok, _, _, err := s.checkPullMergeConditions(ctx, s.DB.Q(), nil, p, is, v.repo.ID, v.repo.branch(), pr, hasAnyChecks, isGreen, checksKnown, okValidForHead)
	if err != nil || !ok {
		return err
	}
	var checkedWaitPR bool
	var hasPreWake bool
	var preWake struct {
		Attempts        int64  `db:"attempts"`
		RefusedAt       *int64 `db:"refused_at"`
		HoldKind        string `db:"hold_kind"`
		WakeKind        string `db:"wake_kind"`
		AutoTries       int64  `db:"auto_tries"`
		StoppedByPerson bool   `db:"stopped_by_person"`
	}
	if wErr := s.DB.Q().Get(ctx, &preWake, `SELECT attempts, refused_at, hold_kind, wake_kind, auto_tries, stopped_by_person FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
		v.repo.ID, pr.Number, pr.Head); wErr == nil {
		hasPreWake = true
		if preWake.HoldKind != "" {
			return nil
		}
		refusedWake := preWake.Attempts == 1 && preWake.RefusedAt != nil
		pendingWake := mergeWakeKindEligible(preWake.WakeKind, preWake.AutoTries, preWake.StoppedByPerson)
		if !refusedWake && !pendingWake {
			return nil
		}
		if preWake.RefusedAt != nil {
			commitsOK, commitReason, permanent, err := s.checkPullCommitsFromRunner(ctx, v.client, v.repo.Name, v.repo.ID, v.repo.branch(), pr.Number, is.ID)
			if err != nil {
				return err
			}
			if !commitsOK {
				if permanent {
					return s.recordMergeRefusalOnce(ctx, systemActor, p, is.ID, v.repo.ID, pr.Number, pr.Head, commitReason)
				}
				return nil
			}
			checkedWaitPR = true
		}
	} else if !store.NotFound(wErr) {
		return wErr
	}
	// Check behind status outside the transaction; skip holds (already returned above), up_to_date
	// (avoids looping), follow/auto (preserves auto_tries cap and wake_note), and refused/exhausted/stopped rows.
	behind := false
	if p.AgentsFollow != followNever && defaultHead != "" && pr.Base == v.repo.branch() &&
		shouldFollowBeforeMergeWake(hasPreWake, preWake.WakeKind, preWake.AutoTries, preWake.RefusedAt, preWake.StoppedByPerson) {
		if b, bOK, bErr := s.checkPullBehind(ctx, v.client, v.repo.Name, defaultHead, pr.Head); bErr == nil && bOK && b {
			behind = true
		} else if bErr != nil {
			s.Log.Warn("checking whether pull request is behind default branch failed", "repo", v.repo.Name, "pr", pr.Number, "err", bErr)
		}
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
			return err
		}
		if err := q.Lock(ctx, "issues", is.ID); err != nil {
			return err
		}
		liveIs, err := loadIssue(ctx, q, is.ID)
		if store.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var liveP Project
		if err := q.Get(ctx, &liveP, `SELECT * FROM projects WHERE id = ?`, liveIs.ProjectID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if liveP.AgentsMerge != mergeTopAgent || liveP.AgentsRights != rightsFull {
			return nil
		}
		var ap agentPullRow
		if err := q.Get(ctx, &ap, `SELECT * FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, v.repo.ID, pr.Number); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if ap.MergedByRule != "" || ap.MergeRefusedHead == pr.Head {
			return nil
		}
		var chState struct {
			State string  `db:"state"`
			Head  *string `db:"head"`
			Fork  bool    `db:"fork"`
		}
		if err := q.Get(ctx, &chState, `SELECT state, head, fork FROM git_changes WHERE repo_id = ? AND number = ?`, v.repo.ID, pr.Number); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if chState.State != github.Open || chState.Fork || deref(chState.Head) != pr.Head {
			return nil
		}
		if approved, err := hasApprovedReview(ctx, q, liveIs.ID, pr.Head, okValidForHead); err != nil || !approved {
			return err
		}
		ok, _, _, err := s.checkPullMergeConditions(ctx, q, nil, liveP, liveIs, v.repo.ID, v.repo.branch(), pr, hasAnyChecks, isGreen, checksKnown, okValidForHead)
		if err != nil || !ok {
			return err
		}
		leadMain, setup, eligible, err := eligibleTopAgentForMerge(ctx, q, liveP, liveIs, pr.Head)
		if err != nil || !eligible {
			return err
		}
		var leadOpen bool
		if err := q.Get(ctx, &leadOpen, `SELECT EXISTS (
			SELECT 1 FROM agent_jobs j
			WHERE j.agent_id = ? AND j.talk_id IS NULL
				AND j.state IN ('queued', 'running', 'waiting')
				AND (j.issue_id = ? OR (j.repo_id = ? AND j.pr_number = ?))
		)`, leadMain, liveIs.ID, v.repo.ID, pr.Number); err != nil || leadOpen {
			return err
		}
		now := s.clock().UnixMilli()
		jobID := store.NewID()
		var wake struct {
			Attempts        int64  `db:"attempts"`
			RefusedAt       *int64 `db:"refused_at"`
			HoldKind        string `db:"hold_kind"`
			WakeKind        string `db:"wake_kind"`
			AutoTries       int64  `db:"auto_tries"`
			StoppedByPerson bool   `db:"stopped_by_person"`
		}
		wErr := q.Get(ctx, &wake, `SELECT attempts, refused_at, hold_kind, wake_kind, auto_tries, stopped_by_person FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
			v.repo.ID, pr.Number, pr.Head)
		if wErr != nil && !store.NotFound(wErr) {
			return wErr
		}
		if behind && liveP.AgentsFollow != followNever && defaultHead != "" && pr.Base == v.repo.branch() &&
			(store.NotFound(wErr) || (wake.HoldKind == "" && shouldFollowBeforeMergeWake(true, wake.WakeKind, wake.AutoTries, wake.RefusedAt, wake.StoppedByPerson))) {
			activePR, active, err := s.activeBeforeMergePull(ctx, q, v.repo.ID, v.repo.branch(), liveStates, now)
			if err != nil || (active && activePR != pr.Number) {
				return err
			}
			var pushAgent string
			if err := q.Get(ctx, &pushAgent, `SELECT COALESCE(agent_id, '') FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND issue_id = ? LIMIT 1`,
				v.repo.ID, pr.Number, pr.Head, liveIs.ID); err != nil && !store.NotFound(err) {
				return err
			}
			if pushAgent != "" {
				actionID, queued, _, err := s.queueFollowActionWithID(ctx, q, liveP, liveIs, v.repo, pr.Number, pr.Branch, v.repo.branch(), pr.Head, defaultHead, pushAgent, "before_merge", true)
				if err != nil {
					return err
				}
				if queued {
					return recordMergeFollowHold(ctx, q, v.repo.ID, pr.Number, pr.Head, liveIs.ID, actionID, "", now)
				}
			}
		}
		if store.NotFound(wErr) {
			n, err := q.ExecN(ctx, `INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, job_id, attempts, refused_reason, refused_at, created_at, updated_at)
				VALUES (?, ?, ?, ?, NULL, 1, '', NULL, ?, ?) ON CONFLICT (repo_id, pr_number, head_sha) DO NOTHING`,
				v.repo.ID, pr.Number, pr.Head, liveIs.ID, now, now)
			if err != nil || n == 0 {
				return err
			}
		} else if wake.HoldKind != "" {
			return nil
		} else if wake.Attempts == 1 && wake.RefusedAt != nil {
			if !checkedWaitPR {
				return nil
			}
			n, err := q.ExecN(ctx, `UPDATE agent_merge_wakes SET attempts = 2, refused_reason = '', refused_at = NULL,
				wake_kind = '', wake_due_at = NULL, updated_at = ?
				WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND attempts = 1 AND refused_at IS NOT NULL AND hold_kind = ''`,
				now, v.repo.ID, pr.Number, pr.Head)
			if err != nil || n == 0 {
				return err
			}
		} else if mergeWakeKindEligible(wake.WakeKind, wake.AutoTries, wake.StoppedByPerson) {
			nextAutoTries := wake.AutoTries
			if wake.WakeKind == "auto" || wake.WakeKind == "follow" {
				nextAutoTries++
			}
			n, err := q.ExecN(ctx, `UPDATE agent_merge_wakes SET auto_tries = ?, refused_reason = '', refused_at = NULL,
				wake_kind = '', wake_due_at = NULL, updated_at = ?
				WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND hold_kind = '' AND wake_kind = ? AND auto_tries = ?`,
				nextAutoTries, now, v.repo.ID, pr.Number, pr.Head, wake.WakeKind, wake.AutoTries)
			if err != nil || n == 0 {
				return err
			}
		} else {
			return nil
		}
		if err := q.Share(ctx, "runners", *setup.RunnerID); err != nil {
			return err
		}
		waitDetail, err := jobWaitReasonFor(ctx, q, jobID, liveIs.ID, liveIs.StatusID, leadMain, jobReasonMerge, true)
		if err != nil {
			return err
		}
		if err := q.Insert(ctx, "agent_jobs", "id, agent_id, issue_id, project_id, runner_id, program, reason, ignores_blockers, state, attempt, detail, repo_id, branch, head_sha, pr_number, created_at",
			jobID, leadMain, liveIs.ID, liveP.ID, setup.RunnerID, setup.Program, jobReasonMerge, true, jobQueued, 0, waitDetail, v.repo.ID, pr.Branch, pr.Head, pr.Number, now); err != nil {
			if store.Conflict(err) {
				return nil
			}
			return err
		}
		if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET job_id = ? WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
			jobID, v.repo.ID, pr.Number, pr.Head); err != nil {
			return err
		}
		if err := s.setIssueJobState(ctx, q, liveIs.ID, agentQueued, agentWaiting, agentNotStarted, agentQuiet, agentWorking); err != nil {
			return err
		}
		if deref(liveIs.AgentState) == "" {
			if err := q.Exec(ctx, `UPDATE issues SET agent_state = ?, agent_state_at = ? WHERE id = ? AND agent_state IS NULL`, agentQueued, now, liveIs.ID); err != nil {
				return err
			}
		}
		if err := s.publishJob(ctx, q, jobID, liveIs.ID, liveP.ID, "job.changed", nil); err != nil {
			return err
		}
		if waitDetail == "" {
			s.wakeRunners(q, deref(setup.RunnerID))
		}
		return nil
	})
}

func shouldFollowBeforeMergeWake(hasWake bool, wakeKind string, autoTries int64, refusedAt *int64, stoppedByPerson bool) bool {
	if !hasWake {
		return true
	}
	return wakeKind == "release" && refusedAt == nil && !stoppedByPerson && autoTries < maxMergeAutoTries
}

func mergeWakeKindEligible(wakeKind string, autoTries int64, stoppedByPerson bool) bool {
	switch wakeKind {
	case "release":
		return true
	case "up_to_date":
		return !stoppedByPerson
	case "auto", "follow":
		return !stoppedByPerson && autoTries < maxMergeAutoTries
	default:
		return false
	}
}

func (s *Service) checkTopAgentMergeCaller(ctx context.Context, q *store.Q, a Actor, ref string) (p Project, is Issue, repo gitRepo, prNum int64, caller string, err error) {
	var acc projectAccess
	is, acc, err = s.issue(ctx, q, a, ref, canWrite)
	if err != nil {
		return p, is, repo, 0, "", err
	}
	p = acc.Project
	j, err := loadJob(ctx, q, a.JobID)
	if store.NotFound(err) {
		return p, is, repo, 0, "", errForbidden
	}
	if err != nil {
		return p, is, repo, 0, "", err
	}
	active := j.State == jobRunning || (j.State == jobQueued && j.HandedAt != nil)
	caller, err = mainAgent(ctx, q, a.UserID)
	if err != nil {
		return p, is, repo, 0, "", err
	}
	if !active || deref(j.KeyID) != a.KeyID || j.ProjectID != p.ID || deref(j.AgentID) != caller {
		return p, is, repo, 0, "", errForbidden
	}
	top, err := isTopTeamAgent(ctx, q, p.ID, caller)
	if err != nil {
		return p, is, repo, 0, "", err
	}
	if !top {
		return p, is, repo, 0, "", fail(http.StatusForbidden, "forbidden", "Only the top agent of the project team may call merge_pull_request")
	}
	if p.AgentsRights != rightsFull {
		return p, is, repo, 0, "", fail(http.StatusForbidden, "forbidden", agentsMergeRightsNote)
	}
	if p.AgentsMerge != mergeTopAgent {
		return p, is, repo, 0, "", fail(http.StatusForbidden, "forbidden", "This project does not allow the top agent to merge pull requests")
	}
	var ap agentPullRow
	if err := q.Get(ctx, &ap, `SELECT ap.* FROM agent_pulls ap
		JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
		WHERE ap.issue_id = ? AND gc.state IN ('open', 'draft') AND NOT gc.fork
		ORDER BY gc.changed_at DESC, gc.id DESC LIMIT 1`, is.ID); store.NotFound(err) {
		return p, is, repo, 0, "", fail(http.StatusConflict, "wrong_state", "No open pull request opened by Kura was found for this issue")
	} else if err != nil {
		return p, is, repo, 0, "", err
	}
	if !ap.OpenedByKura {
		return p, is, repo, 0, "", fail(http.StatusConflict, "wrong_state", "The pull request was not opened by Kura for this issue")
	}
	prNum = ap.PRNumber
	if err := q.Get(ctx, &repo, `SELECT * FROM git_repos WHERE id = ?`, ap.RepoID); err != nil {
		return p, is, repo, 0, "", orNotFound(err)
	}
	return p, is, repo, prNum, caller, nil
}

func (s *Service) checkTopAgentOwnsMerge(ctx context.Context, q *store.Q, is Issue, headSHA, caller string) error {
	authorMain, worked, err := authorOfIssueWork(ctx, q, is, headSHA)
	if err != nil {
		return err
	}
	if caller == authorMain || slices.Contains(worked, caller) {
		return fail(http.StatusForbidden, "forbidden", "The author agent cannot merge its own pull request")
	}
	if authorMain != "" {
		callerOwner, err := agentOwner(ctx, q, caller)
		if err != nil {
			return err
		}
		authorOwner, err := agentOwner(ctx, q, authorMain)
		if err != nil {
			return err
		}
		if authorOwner != "" && authorOwner != callerOwner {
			return fail(http.StatusForbidden, "forbidden", "Only the top agent of the author's team may merge this pull request")
		}
	}
	return nil
}

// HoldIssuePullRequest records that the top team agent is holding back an
// approved pull request for a planned release or a free-text reason.
func (s *Service) HoldIssuePullRequest(ctx context.Context, a Actor, ref string, in HoldMergeInput) (MergeHoldResult, error) {
	if a.KeyID == "" || a.JobID == "" {
		return MergeHoldResult{}, errForbidden
	}
	waitRef := strings.TrimSpace(in.WaitForRelease)
	reason, err := line("hold_reason", in.HoldReason, 0, 300)
	if err != nil {
		return MergeHoldResult{}, err
	}
	if waitRef == "" && reason == "" {
		return MergeHoldResult{}, invalid("Provide wait_for_release or hold_reason to hold the merge")
	}
	var out MergeHoldResult
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		p, is, repo, prNum, caller, err := s.checkTopAgentMergeCaller(ctx, q, a, ref)
		if err != nil {
			return err
		}
		var gc struct {
			State string  `db:"state"`
			Head  *string `db:"head"`
		}
		if err := q.Get(ctx, &gc, `SELECT state, head FROM git_changes WHERE repo_id = ? AND number = ?`, repo.ID, prNum); store.NotFound(err) {
			return fail(http.StatusConflict, "wrong_state", "No open pull request opened by Kura was found for this issue")
		} else if err != nil {
			return err
		}
		headSHA := deref(gc.Head)
		if !oneOf(gc.State, github.Open, github.Draft) || headSHA == "" {
			return fail(http.StatusConflict, "wrong_state", "No open pull request opened by Kura was found for this issue")
		}
		if err := s.checkTopAgentOwnsMerge(ctx, q, is, headSHA, caller); err != nil {
			return err
		}
		var wake mergeWakeRow
		if err := q.Get(ctx, &wake, `SELECT * FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
			repo.ID, prNum, headSHA); store.NotFound(err) {
			return fail(http.StatusConflict, "wrong_state", "No merge wake exists for the current head commit; wait until Kura queues a merge job for it, or call merge_pull_request without wait_for_release or hold_reason to merge")
		} else if err != nil {
			return err
		}
		now := s.clock().UnixMilli()
		var (
			holdKind          string
			waitRelID         *string
			waitRelName       string
			nextWakeAt        *int64
			nextRefusedReason = wake.RefusedReason
			nextRefusedAt     = wake.RefusedAt
			msg               string
		)
		if waitRef != "" {
			var rel struct {
				ID    string `db:"id"`
				Name  string `db:"name"`
				State string `db:"state"`
			}
			err := q.Get(ctx, &rel, `SELECT id, name, state FROM releases WHERE project_id = ? AND (id = ? OR name = ?) ORDER BY CASE WHEN id = ? THEN 0 ELSE 1 END LIMIT 1`,
				p.ID, waitRef, waitRef, waitRef)
			if store.NotFound(err) {
				matched, mErr := namedRelease(ctx, q, p.ID, waitRef)
				if mErr != nil {
					return mErr
				}
				if matched != "" {
					err = q.Get(ctx, &rel, `SELECT id, name, state FROM releases WHERE project_id = ? AND id = ?`, p.ID, matched)
				}
			}
			if store.NotFound(err) {
				return invalid("Release not found in this project")
			}
			if err != nil {
				return err
			}
			switch rel.State {
			case "planned":
			case "released":
				return fail(http.StatusConflict, "wrong_state", fmt.Sprintf("Release %s is already out; call merge_pull_request without wait_for_release to merge", rel.Name))
			default:
				return fail(http.StatusConflict, "wrong_state", fmt.Sprintf("Release %s is archived; choose a planned release or call merge_pull_request without wait_for_release", rel.Name))
			}
			holdKind = "release"
			waitRelID = &rel.ID
			waitRelName = rel.Name
			msg = fmt.Sprintf("Merge of PR #%d is held until release %s is out", prNum, rel.Name)
			if reason != "" {
				msg += " (" + reason + ")"
			}
			msg += "."
		} else {
			holdKind = "reason"
			if !wake.StoppedByPerson && wake.AutoTries < maxMergeAutoTries {
				due := now + mergeAutoRetryDelay(wake.AutoTries).Milliseconds()
				nextWakeAt = &due
				// Replace a passing refusal so the reason hold runs on its timer and
				// counts against auto_tries instead of leaving the head stuck.
				nextRefusedReason = ""
				nextRefusedAt = nil
				msg = fmt.Sprintf("Merge of PR #%d is held (%s); next automatic try is scheduled.", prNum, reason)
			} else {
				msg = fmt.Sprintf("Merge of PR #%d is held (%s); no automatic try is scheduled.", prNum, reason)
			}
		}
		if err := q.Exec(ctx, `UPDATE agent_merge_wakes SET
			hold_kind = ?, hold_reason = ?, wait_release_id = ?, wait_release_name = ?,
			held_by = ?, held_at = ?, follow_action_id = NULL,
			refused_reason = ?, refused_at = ?,
			wake_due_at = ?, wake_kind = '', wake_note = '', updated_at = ?
			WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
			holdKind, reason, waitRelID, waitRelName, caller, now, nextRefusedReason, nextRefusedAt, nextWakeAt, now, repo.ID, prNum, headSHA); err != nil {
			return err
		}
		if err := s.announce(ctx, q, a, issueEvent(p, is.ID, "issue.updated")); err != nil {
			return err
		}
		if err := s.askGitRepoIfBeforeMerge(ctx, q, is.ID); err != nil {
			return err
		}
		out = MergeHoldResult{
			Held:            true,
			Number:          prNum,
			HeadSHA:         headSHA,
			Kind:            holdKind,
			WaitReleaseID:   waitRelID,
			WaitReleaseName: waitRelName,
			Reason:          reason,
			NextWakeAt:      nextWakeAt,
			AutoTries:       wake.AutoTries,
			MaxAutoTries:    maxMergeAutoTries,
			Message:         msg,
		}
		return nil
	})
	return out, err
}

// MergeIssuePullRequest merges an issue's pull request on behalf of the project's
// top team agent when agents_merge is top_agent and agents_rights is full.
func (s *Service) MergeIssuePullRequest(ctx context.Context, a Actor, ref string) (MergePullResult, error) {
	if a.KeyID == "" || a.JobID == "" {
		return MergePullResult{}, errForbidden
	}
	var (
		p      Project
		is     Issue
		repo   gitRepo
		prNum  int64
		caller string
	)
	if err := s.DB.Tx(ctx, func(q *store.Q) error {
		var err error
		p, is, repo, prNum, caller, err = s.checkTopAgentMergeCaller(ctx, q, a, ref)
		return err
	}); err != nil {
		return MergePullResult{}, err
	}

	if repo.AccountID == nil {
		return MergePullResult{}, errGitAccount
	}
	readClient, err := s.gitClient(ctx, *repo.AccountID)
	if err != nil {
		if isPassingMergeFailure(err) {
			head := s.mergeWakeHeadForJob(ctx, a.JobID, repo.ID, prNum)
			if rErr := s.recordMergeWakeRefusal(ctx, repo.ID, prNum, head, mergeWakeFailureReason(err)); rErr != nil {
				s.Log.Warn("failed to record merge wake refusal", "repo", repo.Name, "pr", prNum, "err", rErr)
			}
		}
		return MergePullResult{}, gitProblem(err)
	}
	pr, err := readClient.Pull(ctx, repo.Name, prNum)
	if err != nil {
		if isPassingMergeFailure(err) {
			head := s.mergeWakeHeadForJob(ctx, a.JobID, repo.ID, prNum)
			if rErr := s.recordMergeWakeRefusal(ctx, repo.ID, prNum, head, mergeWakeFailureReason(err)); rErr != nil {
				s.Log.Warn("failed to record merge wake refusal", "repo", repo.Name, "pr", prNum, "err", rErr)
			}
		}
		return MergePullResult{}, s.asked(ctx, *repo.AccountID, err)
	}

	if err := s.checkTopAgentOwnsMerge(ctx, s.DB.Q(), is, pr.Head, caller); err != nil {
		return MergePullResult{}, err
	}

	hasAnyChecks, _, _, _, isGreen, suitesOK := s.checkCommitCIGreen(ctx, readClient, repo, pr.Head)
	okValidForHead := ""
	if isGreen && p.AgentsReviewerID != nil && *p.AgentsReviewerID != "" {
		var latestRev struct {
			Verdict string `db:"verdict"`
			HeadSHA string `db:"head_sha"`
		}
		if rErr := s.DB.Q().Get(ctx, &latestRev, `SELECT verdict, head_sha FROM issue_reviews WHERE issue_id = ? ORDER BY id DESC LIMIT 1`, is.ID); rErr == nil &&
			latestRev.Verdict == "ok" && latestRev.HeadSHA != "" && latestRev.HeadSHA != pr.Head {
			if followedFrom, fErr := loadFollowedMerges(ctx, s.DB.Q(), is.ID, repo.ID, pr.Number); fErr == nil {
				defaultHead, _, _ := readClient.Head(ctx, repo.Name, repo.branch(), "")
				visit := gitVisit{repo: repo, client: readClient}
				if hasNew, nErr := s.hasNewWorkSinceChanges(ctx, &visit, pr, defaultHead, latestRev.HeadSHA, followedFrom); nErr == nil && !hasNew {
					okValidForHead = latestRev.HeadSHA
				}
			}
		}
	}

	ok, reason, refuseOnce, err := s.checkPullMergeConditions(ctx, s.DB.Q(), &a, p, is, repo.ID, repo.branch(), pr, hasAnyChecks, isGreen, suitesOK, okValidForHead)
	if err != nil {
		return MergePullResult{}, err
	}
	if !ok {
		if !refuseOnce {
			if rErr := s.recordMergeWakeRefusal(ctx, repo.ID, pr.Number, pr.Head, reason); rErr != nil {
				s.Log.Warn("failed to record merge wake refusal", "repo", repo.Name, "pr", pr.Number, "err", rErr)
			}
		}
		return MergePullResult{}, fail(http.StatusConflict, "wrong_state", reason)
	}
	if p.AgentsFollow != followNever && pr.Base == repo.branch() {
		if defaultHead, _, hErr := readClient.Head(ctx, repo.Name, repo.branch(), ""); hErr == nil && defaultHead != "" {
			if behind, bOK, bErr := s.checkPullBehind(ctx, readClient, repo.Name, defaultHead, pr.Head); bErr == nil && bOK && behind {
				var pushAgent string
				if err := s.DB.Q().Get(ctx, &pushAgent, `SELECT COALESCE(agent_id, '') FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha = ? AND issue_id = ? LIMIT 1`, repo.ID, pr.Number, pr.Head, is.ID); err != nil && !store.NotFound(err) {
					return MergePullResult{}, err
				}
				if pushAgent == "" {
					return MergePullResult{}, fail(http.StatusConflict, "wrong_state", "The pull request is behind the default branch; no update merge was queued: no agent is recorded for this head commit")
				}
				var (
					actionID string
					queued   bool
					why      string
				)
				if qErr := s.DB.Tx(ctx, func(q *store.Q) error {
					if err := q.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
						return err
					}
					if err := q.Lock(ctx, "issues", is.ID); err != nil {
						return err
					}
					var err error
					actionID, queued, why, err = s.queueFollowActionWithID(ctx, q, p, is, repo, pr.Number, pr.Branch, repo.branch(), pr.Head, defaultHead, pushAgent, "before_merge", true)
					if err != nil || !queued {
						return err
					}
					return recordMergeFollowHold(ctx, q, repo.ID, pr.Number, pr.Head, is.ID, actionID, caller, s.clock().UnixMilli())
				}); qErr != nil {
					return MergePullResult{}, qErr
				}
				if !queued {
					return MergePullResult{}, fail(http.StatusConflict, "wrong_state", "The pull request is behind the default branch; no update merge was queued: "+why)
				}
				return MergePullResult{}, fail(http.StatusConflict, "wrong_state", "The pull request is behind the default branch; an update merge has been queued")
			}
		}
	}
	res, merged, err := s.claimAndMergePull(ctx, a, mergeTopAgent, p, is, repo, pr)
	if err != nil {
		if isPassingMergeFailure(err) {
			if rErr := s.recordMergeWakeRefusal(ctx, repo.ID, pr.Number, pr.Head, mergeWakeFailureReason(err)); rErr != nil {
				s.Log.Warn("failed to record merge wake refusal", "repo", repo.Name, "pr", pr.Number, "err", rErr)
			}
		}
		return MergePullResult{}, err
	}
	if !merged {
		return MergePullResult{}, fail(http.StatusConflict, "wrong_state", "The pull request merge is already in progress")
	}
	return res, nil
}

// handleAgentPullTransitions processes pull requests opened for agent jobs that
// were closed without merging or reopened afterwards.
func (s *Service) handleAgentPullTransitions(ctx context.Context, v *gitVisit) error {
	type row struct {
		RepoID          string `db:"repo_id"`
		PRNumber        int64  `db:"pr_number"`
		IssueID         string `db:"issue_id"`
		Branch          string `db:"branch"`
		State           string `db:"state"`
		Head            string `db:"head"`
		ClosedNoticedAt *int64 `db:"closed_noticed_at"`
	}
	var rows []row
	if err := s.DB.Q().Select(ctx, &rows, `SELECT ap.repo_id, ap.pr_number, ap.issue_id, ap.branch, gc.state, COALESCE(gc.head, '') AS head, ap.closed_noticed_at
		FROM agent_pulls ap
		JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
		WHERE ap.repo_id = ? AND ((gc.state = 'closed' AND ap.closed_noticed_at IS NULL) OR (gc.state IN ('open', 'draft') AND ap.closed_noticed_at IS NOT NULL))
		ORDER BY ap.pr_number`, v.repo.ID); err != nil || len(rows) == 0 {
		return err
	}
	now := s.clock().UnixMilli()
	for _, r := range rows {
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Share(ctx, "workspaces", v.repo.WorkspaceID); err != nil {
				return err
			}
			if err := q.Lock(ctx, "issues", r.IssueID); err != nil {
				return err
			}
			is, err := loadIssue(ctx, q, r.IssueID)
			if store.NotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			{
				var p Project
				if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, is.ProjectID); store.NotFound(err) {
					return nil
				} else if err != nil {
					return err
				}
				if r.State == github.Closed {
					n, err := q.ExecN(ctx, `UPDATE agent_pulls SET closed_noticed_at = ? WHERE repo_id = ? AND pr_number = ? AND closed_noticed_at IS NULL`,
						now, r.RepoID, r.PRNumber)
					if err != nil || n == 0 {
						return err
					}
					if err := clearActiveMergeHoldsForPull(ctx, q, r.RepoID, r.PRNumber, "", now); err != nil {
						return err
					}
					if is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil {
						return nil
					}
					if err := s.stopJobsOfIssue(ctx, q, systemActor, is.ID, "", jobStopped, pullClosedDetail); err != nil {
						return err
					}
					if err := q.Exec(ctx, `UPDATE issues SET agent_state = ?, agent_state_at = ?, updated_at = ? WHERE id = ?`,
						agentWaiting, now, now, is.ID); err != nil {
						return err
					}
					var changeID string
					if cErr := q.Get(ctx, &changeID, `SELECT id FROM git_changes WHERE repo_id = ? AND number = ?`, r.RepoID, r.PRNumber); cErr == nil && changeID != "" {
						if err := clearPullWorkPaths(ctx, q, r.RepoID, changeID, &r.PRNumber); err != nil {
							return err
						}
					}
					managers, err := projectManagers(ctx, q, p.WorkspaceID, p.ID)
					if err != nil {
						return err
					}
					e := issueEvent(p, is.ID, "issue.pull_closed").changed("pull_request", nil, new(pullClosedDetail))
					e.Tell = managers
					v.touch(p.ID)
					return s.record(ctx, q, systemActor, e)
				}
				// Reopened after being closed without merging.
				n, err := q.ExecN(ctx, `UPDATE agent_pulls SET closed_noticed_at = NULL WHERE repo_id = ? AND pr_number = ? AND closed_noticed_at IS NOT NULL`,
					r.RepoID, r.PRNumber)
				if err != nil || n == 0 {
					return err
				}
				e := issueEvent(p, is.ID, "issue.pull_reopened").changed("pull_request", new(github.Closed), new(r.State))
				if err := s.record(ctx, q, systemActor, e); err != nil {
					return err
				}
				v.touch(p.ID)
				if is.ResolvedAt != nil || is.ArchivedAt != nil || is.DeletedAt != nil || p.ArchivedAt != nil || !p.AgentsRun {
					return nil
				}
				if deref(is.AgentState) != agentWaiting {
					return nil
				}
				var last struct {
					ID      string  `db:"id"`
					AgentID *string `db:"agent_id"`
					State   string  `db:"state"`
					Detail  string  `db:"detail"`
				}
				if err := q.Get(ctx, &last, `SELECT id, agent_id, state, detail FROM agent_jobs WHERE issue_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, is.ID); store.NotFound(err) {
					return nil
				} else if err != nil {
					return err
				}
				if last.State != jobStopped || last.Detail != pullClosedDetail || last.AgentID == nil {
					return nil
				}
				setup, err := loadSetup(ctx, q, *last.AgentID)
				if store.NotFound(err) || (err == nil && (!setup.Enabled || setup.RunnerID == nil)) {
					return nil
				}
				if err != nil {
					return err
				}
				if err := q.Share(ctx, "runners", *setup.RunnerID); err != nil {
					return err
				}
				jobID := store.NewID()
				waitDetail, err := jobWaitReasonFor(ctx, q, jobID, is.ID, is.StatusID, *last.AgentID, "resume", false)
				if err != nil {
					return err
				}
				if err := q.Insert(ctx, "agent_jobs", "id, agent_id, issue_id, project_id, runner_id, program, reason, state, attempt, detail, repo_id, branch, pr_number, head_sha, created_at",
					jobID, *last.AgentID, is.ID, p.ID, setup.RunnerID, setup.Program, "resume", jobQueued, 0, waitDetail, r.RepoID, r.Branch, r.PRNumber, r.Head, now); err != nil {
					if store.Conflict(err) {
						return nil
					}
					return err
				}
				if err := s.setIssueJobState(ctx, q, is.ID, agentQueued, agentWaiting); err != nil {
					return err
				}
				if err := s.publishJob(ctx, q, jobID, is.ID, p.ID, "job.changed", nil); err != nil {
					return err
				}
				if waitDetail == "" {
					s.wakeRunners(q, deref(setup.RunnerID))
				}
				return nil
			}
		}); err != nil {
			s.Log.Warn("handling agent pull transition failed", "repo", v.repo.Name, "pr", r.PRNumber, "err", err)
		}
	}
	return nil
}

var keepOnPullMergeInputKinds = []string{
	"assigned", inputKindSelfAssigned, "answered", "message", "agent_message", "mentioned", "comment",
	"child_done", "child_question", "child_failed",
	inputKindTalkAgentAnswer, inputKindTalkNoAnswer, inputKindMessageUndelivered,
}

func isUnstartedPullJob(j AgentJob) bool {
	return j.TalkID == nil && j.Attempt == 0 &&
		oneOf(j.Reason, "ci", "conflict", jobReasonPRComment, jobReasonReview, jobReasonReviewChanges, jobReasonMerge)
}

func unreadNonPullInputReason(ctx context.Context, q *store.Q, jobID string) (string, error) {
	var f filter
	f.add("job_id = ? AND delivered_at IS NULL", jobID)
	f.in("kind", keepOnPullMergeInputKinds)
	var kinds []string
	if err := q.Select(ctx, &kinds, `SELECT kind FROM agent_job_inputs WHERE `+f.String(), f.args...); err != nil || len(kinds) == 0 {
		return "", err
	}
	for _, want := range keepOnPullMergeInputKinds {
		if slices.Contains(kinds, want) {
			if want == inputKindSelfAssigned {
				return "assigned", nil
			}
			return want, nil
		}
	}
	return kinds[0], nil
}

func (s *Service) detachJobFromMergedPull(ctx context.Context, q *store.Q, j *AgentJob, keepReason string) error {
	nextReason := j.Reason
	if j.Reason != jobReasonReview && keepReason != "" {
		nextReason = keepReason
	}
	if j.Reason != jobReasonReview {
		if err := q.Exec(ctx, `UPDATE agent_jobs SET reason = ?, ignores_blockers = FALSE, choice_reason = '', repair_cause = '', repair_head_sha = '', pr_number = NULL, branch = '', head_sha = '', pushed_head_sha = '', merge_default = FALSE, not_before = NULL WHERE id = ?`,
			nextReason, j.ID); err != nil {
			return err
		}
		j.IgnoresBlockers = false
		j.ChoiceReason = ""
		j.RepairCause = ""
		j.RepairHeadSHA = ""
	} else {
		if err := q.Exec(ctx, `UPDATE agent_jobs SET pr_number = NULL, branch = '', head_sha = '', pushed_head_sha = '', merge_default = FALSE WHERE id = ?`,
			j.ID); err != nil {
			return err
		}
	}
	j.Reason = nextReason
	j.PRNumber = nil
	j.Branch = ""
	j.HeadSHA = ""
	j.MergeDefault = false
	if j.State == jobQueued && !isWaitDetailText(j.Detail) {
		s.wakeRunners(q, deref(j.RunnerID))
	}
	return s.publishJobTarget(ctx, q, j.ID, j.IssueID, j.TalkID, j.ProjectID, "job.changed", nil)
}

func (s *Service) clearIdleIssueJobState(ctx context.Context, q *store.Q, issueID string) error {
	var hasOpen bool
	if err := q.Get(ctx, &hasOpen, `SELECT EXISTS (SELECT 1 FROM agent_jobs WHERE issue_id = ? AND state IN ('queued', 'running', 'waiting'))`, issueID); err != nil || hasOpen {
		return err
	}
	var hasHold bool
	if err := q.Get(ctx, &hasHold, `SELECT EXISTS (SELECT 1 FROM questions WHERE issue_id = ? AND state = 'open' AND holds)`, issueID); err != nil || hasHold {
		return err
	}
	n, err := q.ExecN(ctx, `UPDATE issues SET agent_state = NULL, agent_state_at = ? WHERE id = ? AND resolved_at IS NULL AND agent_state IN ('queued', 'waiting')`,
		s.clock().UnixMilli(), issueID)
	if err != nil || n == 0 {
		return err
	}
	p, err := projectWith(ctx, q, issueID)
	if err != nil {
		return err
	}
	return s.announce(ctx, q, systemActor, issueEvent(p, issueID, "issue.updated"))
}

func isJobForMergedPull(ctx context.Context, q *store.Q, j AgentJob, repoID, issueID string) (bool, error) {
	if !isUnstartedPullJob(j) || repoID == "" || issueID == "" {
		return false, nil
	}
	if j.PRNumber != nil {
		var merged bool
		if err := q.Get(ctx, &merged, `SELECT EXISTS (
			SELECT 1 FROM git_changes WHERE repo_id = ? AND number = ? AND state = 'merged'
		)`, repoID, *j.PRNumber); err != nil {
			return false, err
		}
		if merged {
			return true, nil
		}
	}
	if oneOf(j.Reason, jobReasonReview, jobReasonReviewChanges, jobReasonMerge) && j.Branch != "" {
		return isBranchMerged(ctx, q, repoID, issueID, j.Branch)
	}
	return false, nil
}

// cancelQueuedJobsForMergedPull cancels waiting and unhanded queued unstarted
// pull-request jobs that belong to a merged pull request while keeping jobs
// with unread non-pull-request inputs (detached onto the next branch) and
// leaving retried or interrupted/running author jobs alone.
func (s *Service) cancelQueuedJobsForMergedPull(ctx context.Context, q *store.Q, repoID, issueID string, prNumber int64, branch string) error {
	var jobs []AgentJob
	if err := q.Select(ctx, &jobs, jobSelect+`WHERE j.issue_id = ? AND j.talk_id IS NULL AND j.attempt = 0
		AND j.reason IN ('ci', 'conflict', ?, ?, ?, ?)
		AND (j.state = 'waiting' OR (j.state = 'queued' AND j.handed_at IS NULL))
		AND (j.repo_id IS NULL OR j.repo_id = ?)
		AND (
			j.pr_number = ?
			OR (j.reason IN (?, ?, ?) AND j.branch <> '' AND j.branch = ?)
		)
		ORDER BY j.id`, issueID, jobReasonPRComment, jobReasonReview, jobReasonReviewChanges, jobReasonMerge, repoID, prNumber, jobReasonReview, jobReasonReviewChanges, jobReasonMerge, branch); err != nil || len(jobs) == 0 {
		return err
	}
	branchOnlyMerged := false
	if branch != "" {
		var err error
		if branchOnlyMerged, err = isBranchMerged(ctx, q, repoID, issueID, branch); err != nil {
			return err
		}
	}
	canceledAny := false
	for _, j := range jobs {
		byPR := j.PRNumber != nil && *j.PRNumber == prNumber
		if !byPR && !branchOnlyMerged {
			continue
		}
		keepReason, err := unreadNonPullInputReason(ctx, q, j.ID)
		if err != nil {
			return err
		}
		if keepReason != "" {
			if err := s.detachJobFromMergedPull(ctx, q, &j, keepReason); err != nil {
				return err
			}
			continue
		}
		if err := s.endJobRow(ctx, q, systemActor, j, jobCanceled, pullMergedDetail, true); err != nil {
			return err
		}
		canceledAny = true
	}
	if canceledAny {
		return s.clearIdleIssueJobState(ctx, q, issueID)
	}
	return nil
}

func (s *Service) cancelQueuedJobsForMergedPulls(ctx context.Context, v *gitVisit) error {
	type row struct {
		IssueID  string `db:"issue_id"`
		PRNumber int64  `db:"pr_number"`
		Branch   string `db:"branch"`
	}
	var rows []row
	if err := s.DB.Q().Select(ctx, &rows, `SELECT DISTINCT ap.issue_id, ap.pr_number, ap.branch
		FROM agent_pulls ap
		JOIN git_changes gc ON gc.repo_id = ap.repo_id AND gc.number = ap.pr_number
		JOIN agent_jobs j ON j.issue_id = ap.issue_id AND j.talk_id IS NULL AND j.attempt = 0
			AND j.reason IN ('ci', 'conflict', ?, ?, ?, ?)
			AND (j.state = 'waiting' OR (j.state = 'queued' AND j.handed_at IS NULL))
			AND (j.repo_id IS NULL OR j.repo_id = ap.repo_id)
			AND (
				j.pr_number = ap.pr_number
				OR (j.reason IN (?, ?, ?) AND j.branch <> '' AND j.branch = ap.branch)
			)
		WHERE ap.repo_id = ? AND gc.state = 'merged'
		ORDER BY ap.issue_id, ap.pr_number`, jobReasonPRComment, jobReasonReview, jobReasonReviewChanges, jobReasonMerge, jobReasonReview, jobReasonReviewChanges, jobReasonMerge, v.repo.ID); err != nil || len(rows) == 0 {
		return err
	}
	for _, r := range rows {
		if err := s.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Share(ctx, "workspaces", v.repo.WorkspaceID); err != nil {
				return err
			}
			if err := q.Lock(ctx, "issues", r.IssueID); err != nil {
				return err
			}
			return s.cancelQueuedJobsForMergedPull(ctx, q, v.repo.ID, r.IssueID, r.PRNumber, r.Branch)
		}); err != nil {
			s.Log.Warn("canceling queued jobs for merged pull request failed", "repo", v.repo.Name, "pr", r.PRNumber, "err", err)
		}
	}
	return nil
}

func (s *Service) emptyDoneDetail(ctx context.Context, q *store.Q, j AgentJob) (string, error) {
	if j.IssueID == nil || j.RepoID == nil || j.PRNumber != nil || j.HeadSHA != "" {
		return "", nil
	}
	if readOnly, err := jobIsReadOnly(ctx, q, j); err != nil || readOnly {
		return "", err
	}
	var rights string
	if err := q.Get(ctx, &rights, `SELECT agents_rights FROM projects WHERE id = ?`, j.ProjectID); store.NotFound(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	if rights == rightsLocal {
		return "", nil
	}
	var hasPush bool
	if err := q.Get(ctx, &hasPush, `SELECT EXISTS (SELECT 1 FROM agent_job_pushes WHERE issue_id = ? AND repo_id = ?)`, *j.IssueID, *j.RepoID); err != nil || hasPush {
		return "", err
	}
	var hasPR bool
	if err := q.Get(ctx, &hasPR, `SELECT EXISTS (SELECT 1 FROM git_change_issues ci JOIN git_changes gc ON gc.id = ci.change_id
		WHERE ci.issue_id = ? AND gc.repo_id = ? AND NOT ci.removed AND gc.state IN ('open', 'draft', 'merged'))`, *j.IssueID, *j.RepoID); err != nil || hasPR {
		return "", err
	}
	return emptyDoneDetailText, nil
}

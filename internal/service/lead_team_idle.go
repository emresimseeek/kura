package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

const (
	jobReasonLeadTeamIdle = "lead_team_idle"

	leadTeamIdleDelay    = 30 * time.Minute
	leadTeamIdleCooldown = 4 * time.Hour
	maxTeamIdleHold      = 14 * 24 * time.Hour
	maxTeamIdleBlockers  = 10
	maxTeamIdleBFSNodes  = 500
	teamIdleHoldMaxChars = 300
)

// TeamIdleHoldInput silences idle-team alerts for a project until Until with Reason.
// Leaving both Reason and Until empty clears the hold.
type TeamIdleHoldInput struct {
	Reason string `json:"reason" doc:"Why working agents may stay idle while planned work waits (required unless clearing)"`
	Until  string `json:"until" doc:"RFC 3339 timestamp when alerts may resume (at most 14 days ahead; empty with reason clears)"`
}

type teamIdleStateRow struct {
	ProjectID      string  `db:"project_id"`
	TeamOf         string  `db:"team_of"`
	LeaderAgentID  string  `db:"leader_agent_id"`
	EpisodeAt      *int64  `db:"episode_at"`
	WokenAt        *int64  `db:"woken_at"`
	LastWokenAt    *int64  `db:"last_woken_at"`
	LastBlockerID  *string `db:"last_blocker_id"`
	LastBlockerKey string  `db:"last_blocker_key"`
	TopBlockerID   *string `db:"top_blocker_id"`
	TopBlockerKey  string  `db:"top_blocker_key"`
	JobID          *string `db:"job_id"`
	InputID        *string `db:"input_id"`
	EscalatedAt    *int64  `db:"escalated_at"`
	Summary        string  `db:"summary"`
	HoldReason     string  `db:"hold_reason"`
	HoldUntil      *int64  `db:"hold_until"`
	HoldBy         *string `db:"hold_by"`
	HoldAt         *int64  `db:"hold_at"`
	UpdatedAt      int64   `db:"updated_at"`
}

const teamIdleStateSelect = `SELECT project_id, team_of, leader_agent_id, episode_at, woken_at, last_woken_at,
	last_blocker_id, last_blocker_key, top_blocker_id, top_blocker_key, job_id, input_id, escalated_at, summary,
	hold_reason, hold_until, hold_by, hold_at, updated_at
	FROM lead_team_idle_state `

type teamIdleBlocker struct {
	ID         string
	Key        string
	HeldCount  int
	OldestWait int64
	Reason     string
}

type teamIdleOpenWork struct {
	Blockers          []teamIdleBlocker
	UnassignedPlanned int
	BacklogInRelease  int
}

func (w teamIdleOpenWork) any() bool {
	return len(w.Blockers) > 0 || w.UnassignedPlanned > 0 || w.BacklogInRelease > 0
}

func (w teamIdleOpenWork) topBlocker() teamIdleBlocker {
	if len(w.Blockers) == 0 {
		return teamIdleBlocker{}
	}
	return w.Blockers[0]
}

// parseTeamIdleHold validates a team_idle_hold input. clear is true when both fields are blank.
func parseTeamIdleHold(in TeamIdleHoldInput, now time.Time) (reason string, untilMs int64, clear bool, err error) {
	rawReason := strings.TrimSpace(in.Reason)
	rawUntil := strings.TrimSpace(in.Until)
	if rawReason == "" && rawUntil == "" {
		return "", 0, true, nil
	}
	if reason, err = line("Hold reason", rawReason, 1, teamIdleHoldMaxChars); err != nil {
		return "", 0, false, err
	}
	if rawUntil == "" {
		return "", 0, false, invalid("Hold until time is required")
	}
	until, pErr := time.Parse(time.RFC3339, rawUntil)
	if pErr != nil {
		return "", 0, false, invalid("Hold until must be an RFC 3339 timestamp")
	}
	if !until.After(now) {
		return "", 0, false, invalid("Hold until must be in the future")
	}
	if until.After(now.Add(maxTeamIdleHold)) {
		return "", 0, false, invalid("Hold until can be at most 14 days ahead")
	}
	return reason, until.UnixMilli(), false, nil
}

func checkTeamIdleHoldAccess(ctx context.Context, q *store.Q, a Actor, projectID string, lvl level) (string, bool, error) {
	if a.Kind == "agent" {
		callerMain, err := mainAgent(ctx, q, a.UserID)
		if err != nil {
			return "", false, err
		}
		top, err := isTopTeamAgent(ctx, q, projectID, callerMain)
		if err != nil {
			return "", false, err
		}
		if !top || lvl < canWrite {
			return "", false, errForbidden
		}
		owner, err := agentOwner(ctx, q, callerMain)
		if err != nil {
			return "", false, err
		}
		return owner, true, nil
	}
	if lvl < canManage {
		return "", false, errForbidden
	}
	return "", false, nil
}

func formatTeamIdleHoldEvent(reason string, untilMs *int64) string {
	if untilMs == nil || *untilMs == 0 || reason == "" {
		return ""
	}
	return fmt.Sprintf("until %s: %s", time.UnixMilli(*untilMs).UTC().Format(time.RFC3339), reason)
}

func (s *Service) applyTeamIdleHold(ctx context.Context, q *store.Q, a Actor, projectID string, in TeamIdleHoldInput, agentOwnerID string, isAgent bool) (oldVal, newVal string, changed bool, err error) {
	now := s.clock()
	nowMs := now.UnixMilli()
	reason, untilMs, clear, err := parseTeamIdleHold(in, now)
	if err != nil {
		return "", "", false, err
	}
	type target struct {
		teamOf string
		leader string
	}
	var targets []target
	if isAgent {
		callerMain, err := mainAgent(ctx, q, a.UserID)
		if err != nil {
			return "", "", false, err
		}
		targets = []target{{teamOf: agentOwnerID, leader: callerMain}}
	} else {
		var roots []struct {
			TeamOf  string `db:"team_of"`
			AgentID string `db:"agent_id"`
		}
		if err := q.Select(ctx, &roots, `SELECT DISTINCT team_of, agent_id FROM team_nodes WHERE project_id = ? AND parent_id IS NULL ORDER BY team_of, agent_id`, projectID); err != nil {
			return "", "", false, err
		}
		seen := make(map[string]bool, len(roots))
		for _, r := range roots {
			if !seen[r.TeamOf] {
				seen[r.TeamOf] = true
				targets = append(targets, target{teamOf: r.TeamOf, leader: r.AgentID})
			}
		}
		var existing []struct {
			TeamOf        string `db:"team_of"`
			LeaderAgentID string `db:"leader_agent_id"`
		}
		if err := q.Select(ctx, &existing, `SELECT team_of, leader_agent_id FROM lead_team_idle_state WHERE project_id = ? ORDER BY team_of`, projectID); err != nil {
			return "", "", false, err
		}
		for _, ex := range existing {
			if !seen[ex.TeamOf] {
				seen[ex.TeamOf] = true
				targets = append(targets, target{teamOf: ex.TeamOf, leader: ex.LeaderAgentID})
			}
		}
	}
	if len(targets) == 0 {
		return "", "", false, nil
	}
	var firstOld string
	var firstNew string
	if !clear {
		firstNew = formatTeamIdleHoldEvent(reason, &untilMs)
	}
	for _, tgt := range targets {
		var cur teamIdleStateRow
		err := q.Get(ctx, &cur, teamIdleStateSelect+`WHERE project_id = ? AND team_of = ?`, projectID, tgt.teamOf)
		if err != nil && !store.NotFound(err) {
			return "", "", false, err
		}
		found := err == nil
		if !found {
			cur = teamIdleStateRow{}
		}
		if found && firstOld == "" && cur.HoldUntil != nil && cur.HoldReason != "" {
			firstOld = formatTeamIdleHoldEvent(cur.HoldReason, cur.HoldUntil)
		}
		if clear {
			if !found || (cur.HoldUntil == nil && cur.HoldReason == "") {
				continue
			}
			if err := q.Exec(ctx, `UPDATE lead_team_idle_state
				SET hold_reason = '', hold_until = NULL, hold_by = NULL, hold_at = NULL, updated_at = ?
				WHERE project_id = ? AND team_of = ?`, nowMs, projectID, tgt.teamOf); err != nil {
				return "", "", false, err
			}
			changed = true
			continue
		}
		if found && cur.HoldReason == reason && cur.HoldUntil != nil && *cur.HoldUntil == untilMs && cur.EpisodeAt == nil && cur.EscalatedAt == nil {
			continue
		}
		if err := q.Exec(ctx, `INSERT INTO lead_team_idle_state (
				project_id, team_of, leader_agent_id,
				hold_reason, hold_until, hold_by, hold_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (project_id, team_of) DO UPDATE SET
				leader_agent_id = excluded.leader_agent_id,
				episode_at = NULL,
				woken_at = NULL,
				top_blocker_id = NULL,
				top_blocker_key = '',
				escalated_at = NULL,
				job_id = NULL,
				input_id = NULL,
				summary = '',
				hold_reason = excluded.hold_reason,
				hold_until = excluded.hold_until,
				hold_by = excluded.hold_by,
				hold_at = excluded.hold_at,
				updated_at = excluded.updated_at`,
			projectID, tgt.teamOf, tgt.leader, reason, untilMs, a.UserID, nowMs, nowMs); err != nil {
			return "", "", false, err
		}
		changed = true
	}
	return firstOld, firstNew, changed, nil
}

func (s *Service) sweepLeadTeamIdle(ctx context.Context, now time.Time) error {
	nowMs := now.UnixMilli()
	q := s.DB.Q()
	// Clear open episodes and idle timers for projects that left scope (archived, agents off, or lead watch off).
	if err := q.Exec(ctx, `UPDATE lead_team_idle_state
		SET episode_at = NULL, woken_at = NULL, top_blocker_id = NULL, top_blocker_key = '', escalated_at = NULL, job_id = NULL, input_id = NULL, summary = '', updated_at = ?
		WHERE (episode_at IS NOT NULL OR woken_at IS NOT NULL OR escalated_at IS NOT NULL)
			AND project_id IN (
				SELECT p.id FROM projects p
				LEFT JOIN project_lead_watch plw ON plw.project_id = p.id
				WHERE p.archived_at IS NOT NULL OR p.agents_run = FALSE OR COALESCE(plw.enabled, TRUE) = FALSE
			)`, nowMs); err != nil {
		return err
	}
	if err := q.Exec(ctx, `DELETE FROM lead_team_idle_agents
		WHERE project_id IN (
			SELECT p.id FROM projects p
			LEFT JOIN project_lead_watch plw ON plw.project_id = p.id
			WHERE p.archived_at IS NOT NULL OR p.agents_run = FALSE OR COALESCE(plw.enabled, TRUE) = FALSE
		)`); err != nil {
		return err
	}
	// Clear expired holds so stale reasons do not linger.
	if err := q.Exec(ctx, `UPDATE lead_team_idle_state
		SET hold_reason = '', hold_until = NULL, hold_by = NULL, hold_at = NULL, updated_at = ?
		WHERE hold_until IS NOT NULL AND hold_until <= ?`, nowMs, nowMs); err != nil {
		return err
	}
	// Clean state for teams whose root node or children were removed.
	if err := q.Exec(ctx, `UPDATE lead_team_idle_state
		SET episode_at = NULL, woken_at = NULL, top_blocker_id = NULL, top_blocker_key = '', escalated_at = NULL, job_id = NULL, input_id = NULL, summary = '', updated_at = ?
		WHERE (episode_at IS NOT NULL OR woken_at IS NOT NULL OR escalated_at IS NOT NULL)
			AND NOT EXISTS (
				SELECT 1 FROM team_nodes n
				WHERE n.project_id = lead_team_idle_state.project_id AND n.team_of = lead_team_idle_state.team_of AND n.parent_id IS NOT NULL
			)`, nowMs); err != nil {
		return err
	}
	if err := q.Exec(ctx, `DELETE FROM lead_team_idle_agents
		WHERE NOT EXISTS (
			SELECT 1 FROM team_nodes n
			WHERE n.project_id = lead_team_idle_agents.project_id AND n.team_of = lead_team_idle_agents.team_of AND n.agent_id = lead_team_idle_agents.agent_id
		)`); err != nil {
		return err
	}

	var teams []struct {
		ProjectID     string `db:"project_id"`
		TeamOf        string `db:"team_of"`
		LeaderAgentID string `db:"leader_agent_id"`
	}
	if err := q.Select(ctx, &teams, `SELECT DISTINCT par.project_id, par.team_of, par.agent_id AS leader_agent_id
		FROM team_nodes par
		JOIN projects p ON p.id = par.project_id
		LEFT JOIN project_lead_watch plw ON plw.project_id = p.id
		JOIN team_nodes ch ON ch.project_id = par.project_id AND ch.team_of = par.team_of AND ch.parent_id IS NOT NULL
		WHERE par.parent_id IS NULL AND COALESCE(plw.enabled, TRUE) = TRUE AND p.agents_run = TRUE AND p.archived_at IS NULL
		ORDER BY par.project_id, par.team_of`); err != nil || len(teams) == 0 {
		return err
	}
	for _, tm := range teams {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.checkTeamIdle(ctx, tm.ProjectID, tm.TeamOf, tm.LeaderAgentID, nowMs); err != nil {
			s.Log.Warn("lead watch team idle sweep failed", "project", tm.ProjectID, "team_of", tm.TeamOf, "err", err)
		}
	}
	return nil
}

func (s *Service) checkTeamIdle(ctx context.Context, projectID, teamOf, leaderAgentID string, nowMs int64) error {
	q := s.DB.Q()
	var p Project
	if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, projectID); store.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if !p.AgentsRun || p.ArchivedAt != nil {
		return nil
	}
	enabled, err := projectLeadWatchEnabled(ctx, q, p.ID)
	if err != nil || !enabled {
		return err
	}

	var nodes []teamStatusRow
	if err := q.Select(ctx, &nodes, `SELECT n.id, n.agent_id, u.kind AS agent_kind, u.name AS agent_name, COALESCE(u.owner_id, '') AS owner_id,
		CASE WHEN u.kind = 'agent' THEN ow.name END AS owner_name,
		n.role, n.purpose, n.duty, n.parent_id, n.position,
		COALESCE(n.program, s.program, '') AS effective_program,
		COALESCE(n.model, s.model, '') AS effective_model,
		u.agent_paused_at,
		CASE WHEN s.runner_id IS NOT NULL THEN TRUE ELSE FALSE END AS has_runner,
		CASE WHEN s.agent_id IS NOT NULL THEN TRUE ELSE FALSE END AS has_setup,
		COALESCE(s.enabled, FALSE) AS setup_enabled,
		r.paused_at AS runner_paused_at, r.last_seen_at AS runner_last_seen_at,
		'' AS active_issue_key,
		FALSE AS active_talk,
		0 AS waiting_count,
		EXISTS (SELECT 1 FROM team_nodes c WHERE c.parent_id = n.id AND c.project_id = n.project_id AND c.team_of = n.team_of) AS has_children
		FROM team_nodes n
		JOIN users u ON u.id = n.agent_id
		LEFT JOIN users m ON m.id = u.program_of
		LEFT JOIN users ow ON u.kind = 'agent' AND ow.id = COALESCE(u.owner_id, m.owner_id)
		LEFT JOIN agent_setups s ON s.agent_id = n.agent_id
		LEFT JOIN runners r ON r.id = s.runner_id
		WHERE n.project_id = ? AND n.team_of = ? AND n.parent_id IS NOT NULL AND u.disabled_at IS NULL
		ORDER BY n.position, n.id`, projectID, teamOf); err != nil {
		return err
	}

	var existingTimers []struct {
		AgentID   string `db:"agent_id"`
		IdleSince int64  `db:"idle_since"`
	}
	if err := q.Select(ctx, &existingTimers, `SELECT agent_id, idle_since FROM lead_team_idle_agents WHERE project_id = ? AND team_of = ?`, projectID, teamOf); err != nil {
		return err
	}
	timerByAgent := make(map[string]int64, len(existingTimers))
	for _, et := range existingTimers {
		timerByAgent[et.AgentID] = et.IdleSince
	}

	delayMs := leadTeamIdleDelay.Milliseconds()
	seenAgent := make(map[string]bool, len(nodes))
	readyMemberIDs := make([]string, 0, len(nodes))
	workingAgentIDs := make([]string, 0, len(nodes))
	var idleRows []teamStatusRow
	keepTimer := make(map[string]bool, len(nodes))

	for i := range nodes {
		ch := &nodes[i]
		if seenAgent[ch.AgentID] {
			continue
		}
		seenAgent[ch.AgentID] = true
		ch.fill(nowMs)
		if ch.EffectiveDuty == dutyWorks {
			workingAgentIDs = append(workingAgentIDs, ch.AgentID)
		}
		setup, _, ready, err := readyTeamChildSetup(ctx, q, p, ch, nowMs)
		if err != nil {
			return err
		}
		if !ready {
			continue
		}
		readyMemberIDs = append(readyMemberIDs, ch.AgentID)
		if ch.EffectiveDuty != dutyWorks {
			continue
		}
		busy, err := agentHasRunningOrStartableJob(ctx, q, p, setup, ch.AgentID, nowMs)
		if err != nil {
			return err
		}
		if busy {
			continue
		}
		var latestEnded *int64
		if err := q.Get(ctx, &latestEnded, `SELECT MAX(ended_at) FROM agent_jobs
			WHERE agent_id = ? AND started_at IS NOT NULL AND ended_at IS NOT NULL`, ch.AgentID); err != nil {
			return err
		}
		idleSince, had := timerByAgent[ch.AgentID]
		if !had {
			idleSince = nowMs
		}
		if latestEnded != nil && *latestEnded > idleSince && *latestEnded <= nowMs {
			idleSince = *latestEnded
		}
		if !had || idleSince != timerByAgent[ch.AgentID] {
			if err := q.Exec(ctx, `INSERT INTO lead_team_idle_agents (project_id, team_of, agent_id, idle_since)
				VALUES (?, ?, ?, ?)
				ON CONFLICT (project_id, team_of, agent_id) DO UPDATE SET idle_since = excluded.idle_since`,
				projectID, teamOf, ch.AgentID, idleSince); err != nil {
				return err
			}
		}
		keepTimer[ch.AgentID] = true
		if nowMs-idleSince >= delayMs {
			idleRows = append(idleRows, *ch)
		}
	}

	for agentID := range timerByAgent {
		if !keepTimer[agentID] {
			if err := q.Exec(ctx, `DELETE FROM lead_team_idle_agents WHERE project_id = ? AND team_of = ? AND agent_id = ?`,
				projectID, teamOf, agentID); err != nil {
				return err
			}
		}
	}

	clearEpisode := func() error {
		return q.Exec(ctx, `UPDATE lead_team_idle_state
			SET episode_at = NULL, woken_at = NULL, top_blocker_id = NULL, top_blocker_key = '', escalated_at = NULL, job_id = NULL, input_id = NULL, summary = '', updated_at = ?
			WHERE project_id = ? AND team_of = ? AND (episode_at IS NOT NULL OR woken_at IS NOT NULL OR escalated_at IS NOT NULL)`,
			nowMs, projectID, teamOf)
	}
	if len(idleRows) == 0 {
		return clearEpisode()
	}

	work, err := loadTeamIdleOpenWork(ctx, q, p, readyMemberIDs, nowMs)
	if err != nil {
		return err
	}
	if !work.any() {
		return clearEpisode()
	}

	summary := formatTeamIdleSummary(idleRows, work)
	body := formatTeamIdleMessage(idleRows, work)
	top := work.topBlocker()

	return s.DB.Tx(ctx, func(tx *store.Q) error {
		if err := tx.Share(ctx, "workspaces", p.WorkspaceID); err != nil {
			return err
		}
		if err := tx.Share(ctx, "projects", p.ID); err != nil {
			return err
		}
		var liveP Project
		if err := tx.Get(ctx, &liveP, `SELECT * FROM projects WHERE id = ?`, p.ID); store.NotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if !liveP.AgentsRun || liveP.ArchivedAt != nil {
			return tx.Exec(ctx, `UPDATE lead_team_idle_state
				SET episode_at = NULL, woken_at = NULL, top_blocker_id = NULL, top_blocker_key = '', escalated_at = NULL, job_id = NULL, input_id = NULL, summary = '', updated_at = ?
				WHERE project_id = ? AND team_of = ? AND (episode_at IS NOT NULL OR woken_at IS NOT NULL OR escalated_at IS NOT NULL)`,
				nowMs, projectID, teamOf)
		}
		leadWatchOn, err := projectLeadWatchEnabled(ctx, tx, liveP.ID)
		if err != nil || !leadWatchOn {
			return err
		}
		var cur teamIdleStateRow
		err = tx.Get(ctx, &cur, teamIdleStateSelect+`WHERE project_id = ? AND team_of = ?`, projectID, teamOf)
		hasCur := err == nil
		if err != nil && !store.NotFound(err) {
			return err
		}
		if !hasCur {
			cur = teamIdleStateRow{}
		}
		if hasCur && cur.HoldUntil != nil && *cur.HoldUntil > nowMs {
			return nil
		}

		differentBlocker := top.ID != "" && top.ID != deref(cur.LastBlockerID)
		cooldownActive := hasCur && cur.LastWokenAt != nil && nowMs-*cur.LastWokenAt < leadTeamIdleCooldown.Milliseconds() && !differentBlocker

		if !cooldownActive {
			leadSetup, leadOwner, leadOK, err := leaderEligibleForSetup(ctx, tx, liveP, leaderAgentID)
			if err != nil {
				return err
			}
			leadReady := false
			if leadOK {
				leadReady, err = leaderReadyNow(ctx, tx, liveP, leadSetup, leadOwner, leaderAgentID, nowMs)
				if err != nil {
					return err
				}
			}
			if leadReady {
				jobID, inputID, woke, err := s.wakeTeamLeaderInput(ctx, tx, liveP, leaderAgentID, leadSetup, jobReasonLeadTeamIdle, body, talkInputMeta{}, nowMs)
				if err != nil {
					return err
				}
				if woke {
					newEp := nowMs
					var newEsc *int64
					if hasCur && !differentBlocker {
						if cur.EpisodeAt != nil {
							newEp = *cur.EpisodeAt
						}
						newEsc = cur.EscalatedAt
					}
					return tx.Exec(ctx, `INSERT INTO lead_team_idle_state (
							project_id, team_of, leader_agent_id, episode_at, woken_at, last_woken_at,
							last_blocker_id, last_blocker_key, top_blocker_id, top_blocker_key, job_id, input_id, escalated_at, summary, updated_at
						) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
						ON CONFLICT (project_id, team_of) DO UPDATE SET
							leader_agent_id = excluded.leader_agent_id,
							episode_at = excluded.episode_at,
							woken_at = excluded.woken_at,
							last_woken_at = excluded.last_woken_at,
							last_blocker_id = excluded.last_blocker_id,
							last_blocker_key = excluded.last_blocker_key,
							top_blocker_id = excluded.top_blocker_id,
							top_blocker_key = excluded.top_blocker_key,
							job_id = excluded.job_id,
							input_id = excluded.input_id,
							escalated_at = excluded.escalated_at,
							summary = excluded.summary,
							updated_at = excluded.updated_at`,
						liveP.ID, teamOf, leaderAgentID, newEp, nowMs, nowMs,
						optional(top.ID), top.Key, optional(top.ID), top.Key, optional(jobID), optional(inputID), newEsc, summary, nowMs)
				}
			}
		}

		// Lead was either in cooldown or could not be woken; preserve episode tracking.
		// Count from episode_at only when the lead cannot be woken; otherwise wait 2 hours
		// after a message for this stall (restarted whenever a working team agent starts a job).
		episodeAt := nowMs
		if hasCur && cur.EpisodeAt != nil {
			episodeAt = *cur.EpisodeAt
		}
		var refAt *int64
		if hasCur && cur.WokenAt != nil {
			w := *cur.WokenAt
			refAt = &w
		} else if !cooldownActive {
			ep := episodeAt
			refAt = &ep
		}
		if refAt != nil && len(workingAgentIDs) > 0 {
			var wf filter
			wf.add("project_id = ?", liveP.ID)
			wf.in("agent_id", workingAgentIDs)
			wf.add("started_at IS NOT NULL AND started_at <= ?", nowMs)
			var latestStarted *int64
			if err := tx.Get(ctx, &latestStarted, `SELECT MAX(started_at) FROM agent_jobs WHERE `+wf.String(), wf.args...); err != nil {
				return err
			}
			if latestStarted != nil && *latestStarted > *refAt {
				sAt := *latestStarted
				refAt = &sAt
			}
		}
		escalatedAt := cur.EscalatedAt
		if escalatedAt == nil && refAt != nil && nowMs >= *refAt+leadStuckTimeout.Milliseconds() {
			esc := nowMs
			escalatedAt = &esc
		}
		return tx.Exec(ctx, `INSERT INTO lead_team_idle_state (
				project_id, team_of, leader_agent_id, episode_at, top_blocker_id, top_blocker_key, escalated_at, summary, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (project_id, team_of) DO UPDATE SET
				leader_agent_id = excluded.leader_agent_id,
				episode_at = COALESCE(lead_team_idle_state.episode_at, excluded.episode_at),
				top_blocker_id = excluded.top_blocker_id,
				top_blocker_key = excluded.top_blocker_key,
				escalated_at = COALESCE(lead_team_idle_state.escalated_at, excluded.escalated_at),
				summary = excluded.summary,
				updated_at = excluded.updated_at`,
			liveP.ID, teamOf, leaderAgentID, episodeAt, optional(top.ID), top.Key, escalatedAt, summary, nowMs)
	})
}

// agentHasRunningOrStartableJob reports whether agentID currently has a running/handed/draining
// job or a queued job that is held back by nothing except a free runner/agent/project place.
func agentHasRunningOrStartableJob(ctx context.Context, q *store.Q, curProject Project, setup AgentSetup, agentID string, nowMs int64) (bool, error) {
	var active bool
	if err := q.Get(ctx, &active, `SELECT EXISTS (SELECT 1 FROM agent_jobs j
		WHERE j.agent_id = ?
			AND (j.state = 'running'
				OR (j.state = 'queued' AND j.handed_at IS NOT NULL)
				OR (j.instance <> '' AND EXISTS (SELECT 1 FROM runners dr WHERE dr.id = j.runner_id AND dr.drain_instance = j.instance))))`, agentID); err != nil || active {
		return active, err
	}
	var queued []struct {
		ID              string  `db:"id"`
		ProjectID       string  `db:"project_id"`
		IssueID         *string `db:"issue_id"`
		TalkID          *string `db:"talk_id"`
		Reason          string  `db:"reason"`
		WaitCause       string  `db:"wait_cause"`
		Detail          string  `db:"detail"`
		RunnerWaitAt    *int64  `db:"runner_wait_at"`
		IgnoresBlockers bool    `db:"ignores_blockers"`
		AgentsRun       bool    `db:"agents_run"`
		ProjArchivedAt  *int64  `db:"proj_archived_at"`
		StatusCategory  *string `db:"status_category"`
		TypeID          *string `db:"type_id"`
		ClaimedAt       *int64  `db:"claimed_at"`
		AgentState      *string `db:"agent_state"`
		ResolvedAt      *int64  `db:"resolved_at"`
		ArchivedAt      *int64  `db:"archived_at"`
		DeletedAt       *int64  `db:"deleted_at"`
	}
	if err := q.Select(ctx, &queued, `SELECT j.id, j.project_id, j.issue_id, j.talk_id, j.reason, j.wait_cause, j.detail, j.runner_wait_at, j.ignores_blockers,
			p.agents_run, p.archived_at AS proj_archived_at,
			st.category AS status_category, i.type_id, i.claimed_at, i.agent_state, i.resolved_at, i.archived_at, i.deleted_at
		FROM agent_jobs j
		JOIN projects p ON p.id = j.project_id
		LEFT JOIN issues i ON i.id = j.issue_id
		LEFT JOIN statuses st ON st.id = i.status_id
		WHERE j.agent_id = ? AND j.state = 'queued' AND j.handed_at IS NULL
			AND (j.not_before IS NULL OR j.not_before <= ?)`, agentID, nowMs); err != nil {
		return false, err
	}
	projMonthOK := map[string]bool{curProject.ID: true}
	for _, j := range queued {
		if !j.AgentsRun || j.ProjArchivedAt != nil {
			continue
		}
		if j.WaitCause != "" && !oneOf(j.WaitCause, waitCauseRunnerFull, waitCauseAgentFull, waitCauseProjectFull) {
			continue
		}
		if oneOf(j.Detail, waitQuietHours, waitOldRunner, waitNeutralBranchRunner, waitReviewCommitRunner, waitDayLimit, waitMonthLimit) {
			continue
		}
		// A fresh wait for the update of the runner is no standstill yet.
		if pushRunnerOverdue(j.Detail, j.RunnerWaitAt, nowMs) {
			continue
		}
		okMonth, checked := projMonthOK[j.ProjectID]
		if !checked {
			var otherP Project
			if err := q.Get(ctx, &otherP, `SELECT * FROM projects WHERE id = ?`, j.ProjectID); store.NotFound(err) {
				okMonth = false
			} else if err != nil {
				return false, err
			} else {
				owner, err := agentOwner(ctx, q, agentID)
				if err != nil {
					return false, err
				}
				otherSetup := setup
				otherSetup.MaxDayTokens = 0 // Day limit already checked in readyTeamChildSetup.
				tok, err := tokenLimitState(ctx, q, otherSetup, otherP, owner, time.UnixMilli(nowMs))
				if err != nil {
					return false, err
				}
				okMonth = tok.Cause == ""
			}
			projMonthOK[j.ProjectID] = okMonth
		}
		if !okMonth {
			continue
		}
		if j.TalkID != nil {
			var talkBusy bool
			if err := q.Get(ctx, &talkBusy, `SELECT EXISTS (SELECT 1 FROM agent_jobs o
				WHERE o.talk_id = ? AND o.id <> ?
					AND (o.state = 'running' OR (o.state = 'queued' AND o.handed_at IS NOT NULL)
						OR (o.instance <> '' AND EXISTS (SELECT 1 FROM runners dr WHERE dr.id = o.runner_id AND dr.drain_instance = o.instance))))`, *j.TalkID, j.ID); err != nil {
				return false, err
			}
			if !talkBusy {
				return true, nil
			}
			continue
		}
		if j.IssueID == nil || j.ResolvedAt != nil || j.ArchivedAt != nil || j.DeletedAt != nil {
			continue
		}
		if deref(j.StatusCategory) == "backlog" || oneOf(deref(j.AgentState), agentNeedsApproval, agentStopped) {
			continue
		}
		var held bool
		if err := q.Get(ctx, &held, `SELECT EXISTS (SELECT 1 FROM questions q WHERE q.issue_id = ? AND q.state = 'open' AND q.holds)
			OR EXISTS (SELECT 1 FROM issue_types it WHERE it.id = ? AND it.plan_first_at IS NOT NULL
				AND it.plan_first_at <= COALESCE(?, 9223372036854775807)
				AND NOT EXISTS (SELECT 1 FROM questions pq WHERE pq.issue_id = ? AND pq.kind = 'plan' AND pq.approved = TRUE))
			OR EXISTS (SELECT 1 FROM agent_jobs o WHERE o.issue_id = ? AND o.id <> ?
				AND (o.state = 'running' OR (o.state = 'queued' AND o.handed_at IS NOT NULL)
					OR (o.instance <> '' AND EXISTS (SELECT 1 FROM runners dr WHERE dr.id = o.runner_id AND dr.drain_instance = o.instance))))`,
			*j.IssueID, deref(j.TypeID), j.ClaimedAt, *j.IssueID, *j.IssueID, j.ID); err != nil {
			return false, err
		}
		if held {
			continue
		}
		skipBlockers, err := jobIgnoresBlockers(ctx, q, j.ID, j.Reason, j.IgnoresBlockers)
		if err != nil {
			return false, err
		}
		if !skipBlockers {
			// A job that waits for its blocker to finish does not start on a green one.
			if j.Detail == waitBlockerDone {
				open, err := openBlockersFor(ctx, q, *j.IssueID, 1)
				if err != nil {
					return false, err
				}
				if len(open) > 0 {
					continue
				}
			} else {
				_, ready, _, err := stackBlockerFor(ctx, q, *j.IssueID)
				if err != nil {
					return false, err
				}
				if !ready {
					continue
				}
			}
		}
		return true, nil
	}
	return false, nil
}

func loadTeamIdleOpenWork(ctx context.Context, q *store.Q, p Project, readyMemberIDs []string, nowMs int64) (teamIdleOpenWork, error) {
	var out teamIdleOpenWork

	// 1. Planned issues whose jobs wait only for a blocker.
	if len(readyMemberIDs) > 0 {
		var f filter
		f.add("j.project_id = ? AND j.state = 'queued' AND j.handed_at IS NULL AND j.issue_id IS NOT NULL AND j.talk_id IS NULL", p.ID)
		f.in("j.agent_id", readyMemberIDs)
		f.add("j.wait_cause = ''")
		f.add("(j.not_before IS NULL OR j.not_before <= ?)", nowMs)
		f.add("i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL")
		f.add("st.category IN ('todo', 'in_progress') AND NOT st.waits_for_person")
		f.add("COALESCE(i.agent_state, '') NOT IN ('needs_approval', 'stopped', 'waiting')")
		f.add("NOT j.ignores_blockers")
		f.add("j.reason NOT IN (" + noBlockerWaitReasonsSQL + ")")
		f.add("NOT EXISTS (SELECT 1 FROM agent_job_inputs inp WHERE inp.job_id = j.id AND inp.delivered_at IS NULL AND inp.kind IN (" + noBlockerInputKindsSQL + "))")
		f.add("NOT EXISTS (SELECT 1 FROM questions q WHERE q.issue_id = i.id AND q.state = 'open' AND q.holds)")
		f.add(`NOT EXISTS (SELECT 1 FROM issue_types it WHERE it.id = i.type_id AND it.plan_first_at IS NOT NULL
			AND it.plan_first_at <= COALESCE(i.claimed_at, 9223372036854775807)
			AND NOT EXISTS (SELECT 1 FROM questions pq WHERE pq.issue_id = i.id AND pq.kind = 'plan' AND pq.approved = TRUE))`)
		f.add(`NOT EXISTS (SELECT 1 FROM agent_jobs o WHERE o.issue_id = i.id AND o.id <> j.id
			AND (o.state = 'running' OR (o.state = 'queued' AND o.handed_at IS NOT NULL)
				OR (o.instance <> '' AND EXISTS (SELECT 1 FROM runners dr WHERE dr.id = o.runner_id AND dr.drain_instance = o.instance))))`)

		var rows []struct {
			ID          string `db:"id"`
			IssueID     string `db:"issue_id"`
			Detail      string `db:"detail"`
			CreatedAt   int64  `db:"created_at"`
			RestartedAt *int64 `db:"restarted_at"`
			NotBefore   *int64 `db:"not_before"`
		}
		if err := q.Select(ctx, &rows, `SELECT j.id, j.issue_id, j.detail, j.created_at, j.restarted_at, j.not_before
			FROM agent_jobs j
			JOIN issues i ON i.id = j.issue_id
			JOIN statuses st ON st.id = i.status_id
			WHERE `+f.String()+` ORDER BY j.created_at, j.id`, f.args...); err != nil {
			return out, err
		}

		type waitEntry struct {
			issueID string
			since   int64
		}
		var waiting []waitEntry
		seenWaiting := make(map[string]bool, len(rows))
		blockersOf := make(map[string][]openBlockerInfo)
		loadBlockers := func(issueID string) ([]openBlockerInfo, error) {
			if cached, ok := blockersOf[issueID]; ok {
				return cached, nil
			}
			bs, err := openBlockersWithMeta(ctx, q, issueID, 0)
			if err != nil {
				return nil, err
			}
			blockersOf[issueID] = bs
			return bs, nil
		}

		for _, j := range rows {
			if seenWaiting[j.IssueID] {
				continue
			}
			if oneOf(j.Detail, waitQuietHours, waitOldRunner, waitNeutralBranchRunner, waitReviewCommitRunner, waitPushRunner, waitDayLimit, waitMonthLimit, waitProjectLimit) {
				continue
			}
			bs, err := loadBlockers(j.IssueID)
			if err != nil {
				return out, err
			}
			if len(bs) == 0 {
				continue
			}
			if p.AgentsStack && j.Detail != waitBlockerDone {
				_, ready, waitText, err := stackBlockerFor(ctx, q, j.IssueID)
				if err != nil {
					return out, err
				}
				if ready || waitText != waitBlocker {
					continue
				}
			}
			since := j.CreatedAt
			if j.RestartedAt != nil && *j.RestartedAt > since {
				since = *j.RestartedAt
			}
			if j.NotBefore != nil && *j.NotBefore > since {
				since = *j.NotBefore
			}
			seenWaiting[j.IssueID] = true
			waiting = append(waiting, waitEntry{issueID: j.IssueID, since: since})
		}

		heldBy := make(map[string]map[string]bool)
		oldestBy := make(map[string]int64)
		keyBy := make(map[string]string)
		for _, w := range waiting {
			queue := []string{w.issueID}
			visited := map[string]bool{w.issueID: true}
			for len(queue) > 0 && len(visited) <= maxTeamIdleBFSNodes {
				cur := queue[0]
				queue = queue[1:]
				bs, err := loadBlockers(cur)
				if err != nil {
					return out, err
				}
				for _, b := range bs {
					if b.ID == w.issueID {
						continue
					}
					waitAt := max(w.since, b.LinkCreatedAt)
					if heldBy[b.ID] == nil {
						heldBy[b.ID] = make(map[string]bool)
						oldestBy[b.ID] = waitAt
						keyBy[b.ID] = b.Key
					} else if waitAt < oldestBy[b.ID] {
						oldestBy[b.ID] = waitAt
					}
					heldBy[b.ID][w.issueID] = true
					if !visited[b.ID] {
						visited[b.ID] = true
						queue = append(queue, b.ID)
					}
				}
			}
		}

		out.Blockers = make([]teamIdleBlocker, 0, len(heldBy))
		for id, set := range heldBy {
			// What a blocker holds is no standstill while its own job freshly waits for the
			// update of a runner.
			var updating bool
			if err := q.Get(ctx, &updating, `SELECT EXISTS (SELECT 1 FROM agent_jobs
				WHERE issue_id = ? AND state = 'queued' AND handed_at IS NULL AND detail = ?
					AND (runner_wait_at IS NULL OR runner_wait_at >= ?))`,
				id, waitPushRunner, nowMs-pushRunnerPatience.Milliseconds()); err != nil {
				return out, err
			}
			if updating {
				continue
			}
			out.Blockers = append(out.Blockers, teamIdleBlocker{
				ID:         id,
				Key:        keyBy[id],
				HeldCount:  len(set),
				OldestWait: oldestBy[id],
			})
		}
		slices.SortFunc(out.Blockers, func(a, b teamIdleBlocker) int {
			if c := cmp.Compare(b.HeldCount, a.HeldCount); c != 0 {
				return c
			}
			if c := cmp.Compare(a.OldestWait, b.OldestWait); c != 0 {
				return c
			}
			return strings.Compare(a.Key, b.Key)
		})
		for i := range out.Blockers[:min(len(out.Blockers), maxTeamIdleBlockers)] {
			reason, err := blockerIdleReason(ctx, q, out.Blockers[i].ID, nowMs)
			if err != nil {
				return out, err
			}
			out.Blockers[i].Reason = reason
		}
	}

	// 2. Planned issues without an assignee (excluding epics).
	if err := q.Get(ctx, &out.UnassignedPlanned, `SELECT COUNT(*)
		FROM issues i
		JOIN statuses st ON st.id = i.status_id
		JOIN issue_types it ON it.id = i.type_id
		WHERE i.project_id = ?
			AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL
			AND i.assignee_id IS NULL
			AND st.category IN ('todo', 'in_progress') AND NOT st.waits_for_person
			AND it.level <> 'epic'
			AND COALESCE(i.agent_state, '') NOT IN ('needs_approval', 'stopped')
			AND NOT EXISTS (SELECT 1 FROM questions q WHERE q.issue_id = i.id AND q.state = 'open' AND q.holds)`, p.ID); err != nil {
		return out, err
	}

	// 3. Issues in the backlog of a planned release (excluding epics).
	if err := q.Get(ctx, &out.BacklogInRelease, `SELECT COUNT(DISTINCT i.id)
		FROM issues i
		JOIN statuses st ON st.id = i.status_id
		JOIN issue_types it ON it.id = i.type_id
		JOIN issue_releases ir ON ir.issue_id = i.id AND ir.kind = 'fixes'
		JOIN releases r ON r.id = ir.release_id AND r.state = 'planned'
		WHERE i.project_id = ?
			AND i.resolved_at IS NULL AND i.archived_at IS NULL AND i.deleted_at IS NULL
			AND st.category = 'backlog'
			AND it.level <> 'epic'
			AND COALESCE(i.agent_state, '') <> 'stopped'
			AND NOT EXISTS (SELECT 1 FROM questions q WHERE q.issue_id = i.id AND q.state = 'open' AND q.holds)`, p.ID); err != nil {
		return out, err
	}
	return out, nil
}

// blockerIdleReason returns a plain structural explanation of why nothing works on blockerID.
// It never includes titles, comments, or other untrusted user-written text.
func blockerIdleReason(ctx context.Context, q *store.Q, blockerID string, nowMs int64) (string, error) {
	var b struct {
		StatusName     string  `db:"status_name"`
		StatusCategory string  `db:"status_category"`
		WaitsForPerson bool    `db:"waits_for_person"`
		AssigneeID     *string `db:"assignee_id"`
	}
	if err := q.Get(ctx, &b, `SELECT st.name AS status_name, st.category AS status_category, st.waits_for_person, i.assignee_id
		FROM issues i JOIN statuses st ON st.id = i.status_id WHERE i.id = ?`, blockerID); store.NotFound(err) {
		return "nothing works on it until it is done", nil
	} else if err != nil {
		return "", err
	}

	var running bool
	if err := q.Get(ctx, &running, `SELECT EXISTS (SELECT 1 FROM agent_jobs j
		WHERE j.issue_id = ? AND (j.state = 'running' OR (j.state = 'queued' AND j.handed_at IS NOT NULL)))`, blockerID); err != nil {
		return "", err
	}
	if running {
		return "an agent job is running on it", nil
	}

	var qJob struct {
		WaitCause string `db:"wait_cause"`
		Detail    string `db:"detail"`
		NotBefore *int64 `db:"not_before"`
	}
	err := q.Get(ctx, &qJob, `SELECT wait_cause, detail, not_before FROM agent_jobs
		WHERE issue_id = ? AND state = 'queued' AND handed_at IS NULL AND talk_id IS NULL
		ORDER BY created_at, id LIMIT 1`, blockerID)
	if err != nil && !store.NotFound(err) {
		return "", err
	}
	if err == nil {
		if qJob.NotBefore != nil && *qJob.NotBefore > nowMs {
			until := time.UnixMilli(*qJob.NotBefore).UTC().Format("2006-01-02 15:04 UTC")
			if qJob.WaitCause != "" {
				return fmt.Sprintf("nothing works on it until %s (%s)", until, limitWaitLabel(qJob.WaitCause)), nil
			}
			return "nothing works on it until " + until, nil
		}
		if qJob.WaitCause != "" {
			return fmt.Sprintf("nothing works on it until %s clears", limitWaitLabel(qJob.WaitCause)), nil
		}
		if qJob.Detail == waitPushRunner {
			return "nothing works on it until the runner of its agent is updated", nil
		}
	}

	var mw struct {
		PRNumber        int64  `db:"pr_number"`
		WakeDueAt       *int64 `db:"wake_due_at"`
		HoldKind        string `db:"hold_kind"`
		WaitReleaseName string `db:"wait_release_name"`
	}
	err = q.Get(ctx, &mw, `SELECT w.pr_number, w.wake_due_at, w.hold_kind,
			COALESCE(NULLIF(r.name, ''), w.wait_release_name) AS wait_release_name
		FROM agent_merge_wakes w
		JOIN git_changes gc ON gc.repo_id = w.repo_id AND gc.number = w.pr_number AND gc.head = w.head_sha
		LEFT JOIN releases r ON r.id = w.wait_release_id
		WHERE w.issue_id = ? AND gc.state IN ('open', 'draft') AND NOT gc.fork
		ORDER BY w.updated_at DESC, w.pr_number DESC LIMIT 1`, blockerID)
	if err != nil && !store.NotFound(err) {
		return "", err
	}
	if err == nil {
		if mw.WakeDueAt != nil && *mw.WakeDueAt > nowMs {
			return fmt.Sprintf("nothing works on it until %s (PR #%d merge wake)",
				time.UnixMilli(*mw.WakeDueAt).UTC().Format("2006-01-02 15:04 UTC"), mw.PRNumber), nil
		}
		if mw.HoldKind == "release" && mw.WaitReleaseName != "" {
			return fmt.Sprintf("nothing works on it until release %s (PR #%d)", singleLineFold(mw.WaitReleaseName, 60), mw.PRNumber), nil
		}
	}

	var qKind string
	if err := q.Get(ctx, &qKind, `SELECT kind FROM questions WHERE issue_id = ? AND state = 'open' AND holds ORDER BY created_at, id LIMIT 1`, blockerID); err == nil {
		if qKind == kindPlan {
			return "nothing works on it until its plan is approved", nil
		}
		return "nothing works on it until its open question is answered", nil
	} else if !store.NotFound(err) {
		return "", err
	}

	subBlockers, err := openBlockersWithMeta(ctx, q, blockerID, 1)
	if err != nil {
		return "", err
	}
	if len(subBlockers) > 0 {
		return fmt.Sprintf("nothing works on it until %s is done or merged", subBlockers[0].Key), nil
	}
	if b.WaitsForPerson {
		return fmt.Sprintf("nothing works on it until a person acts in %s", singleLineFold(b.StatusName, 40)), nil
	}
	if b.StatusCategory == "backlog" {
		return "nothing works on it until it is planned", nil
	}
	if b.AssigneeID == nil {
		return "nothing works on it until someone takes it", nil
	}

	prs, err := loadBlockerPRs(ctx, q, blockerID)
	if err != nil {
		return "", err
	}
	var openNums, unlandedNums []int64
	for _, r := range prs {
		switch r.State {
		case github.Open, github.Draft:
			openNums = append(openNums, r.PRNumber)
		case github.Merged:
			defBr := firstNonEmpty(r.RepoBranch, r.DefaultBranch)
			landed, err := pullLanded(ctx, q, r.RepoID, r.PRNumber, defBr)
			if err != nil {
				return "", err
			}
			if !landed {
				unlandedNums = append(unlandedNums, r.PRNumber)
			}
		}
	}
	if len(openNums) > 0 {
		return fmt.Sprintf("nothing works on it until PR %s merges", formatBlockerPRNums(openNums)), nil
	}
	if len(unlandedNums) > 0 {
		return fmt.Sprintf("nothing works on it until PR %s reaches the default branch", formatBlockerPRNums(unlandedNums)), nil
	}
	return "nothing works on it until it is done", nil
}

func formatTeamIdleSummary(idleRows []teamStatusRow, work teamIdleOpenWork) string {
	names := make([]string, 0, len(idleRows))
	for _, r := range idleRows {
		names = append(names, singleLineFold(r.AgentName, 40))
	}
	var parts []string
	parts = append(parts, "Free: "+strings.Join(names, ", "))
	if top := work.topBlocker(); top.ID != "" {
		parts = append(parts, fmt.Sprintf("%s holds %s; %s", top.Key, pluralWord(top.HeldCount, "issue", "issues"), top.Reason))
	} else {
		var openParts []string
		if work.UnassignedPlanned > 0 {
			openParts = append(openParts, fmt.Sprintf("%d unassigned planned", work.UnassignedPlanned))
		}
		if work.BacklogInRelease > 0 {
			openParts = append(openParts, fmt.Sprintf("%d backlog in planned release", work.BacklogInRelease))
		}
		parts = append(parts, strings.Join(openParts, ", "))
	}
	return cutRunes(strings.Join(parts, ". "), 300)
}

func formatTeamIdleMessage(idleRows []teamStatusRow, work teamIdleOpenWork) string {
	var b strings.Builder
	b.WriteString("Working agents idle for 30+ minutes while open work waits:\n")
	freeParts := make([]string, 0, len(idleRows))
	for _, r := range idleRows {
		name := singleLineFold(r.AgentName, 60)
		role := singleLineFold(r.Role, 40)
		if role != "" {
			freeParts = append(freeParts, name+" ("+role+")")
		} else {
			freeParts = append(freeParts, name)
		}
	}
	fmt.Fprintf(&b, "- Free: %s\n", strings.Join(freeParts, ", "))
	if len(work.Blockers) > 0 {
		b.WriteString("Blockers holding most work (longest wait first):\n")
		shown := min(len(work.Blockers), maxTeamIdleBlockers)
		for _, bl := range work.Blockers[:shown] {
			fmt.Fprintf(&b, "- %s holds %s; %s\n", bl.Key, pluralWord(bl.HeldCount, "issue", "issues"), bl.Reason)
		}
		if len(work.Blockers) > shown {
			fmt.Fprintf(&b, "and %d more\n", len(work.Blockers)-shown)
		}
	}
	var other []string
	if work.UnassignedPlanned > 0 {
		other = append(other, pluralWord(work.UnassignedPlanned, "unassigned planned issue", "unassigned planned issues"))
	}
	if work.BacklogInRelease > 0 {
		other = append(other, pluralWord(work.BacklogInRelease, "backlog issue", "backlog issues")+" in a planned release")
	}
	if len(other) > 0 {
		fmt.Fprintf(&b, "Other open work: %s.\n", strings.Join(other, "; "))
	}
	if len(work.Blockers) > 0 {
		b.WriteString("Is each blocker a real dependency or only an order?\n")
	}
	b.WriteString("Ways out: delete_task_relation to drop an order blocker, plan something from the backlog, or leave it so with update_project (team_idle_hold: reason and RFC 3339 until). If nothing moves in 2 hours, Needs you will show it to people.")
	return b.String()
}

func teamIdleNeeds(ctx context.Context, q *store.Q, a Actor, visible []string, onlyProject string, nowMs int64) ([]AgentNeed, error) {
	if len(visible) == 0 {
		return nil, nil
	}
	projects := visible
	if onlyProject != "" {
		if !slices.Contains(visible, onlyProject) {
			return nil, nil
		}
		projects = []string{onlyProject}
	}
	var f filter
	f.args = []any{a.UserID}
	f.in("s.project_id", projects)
	f.add("s.escalated_at IS NOT NULL")
	f.add("(s.hold_until IS NULL OR s.hold_until <= ?)", nowMs)
	f.add("p.archived_at IS NULL AND p.agents_run = TRUE AND COALESCE(plw.enabled, TRUE) = TRUE")
	f.add("(("+levelSQL+" = ?) OR (s.team_of = ? AND "+levelSQL+" > 1))", int(canManage), a.UserID)

	var rows []struct {
		ProjectID     string  `db:"project_id"`
		ProjectKey    string  `db:"project_key"`
		TeamOf        string  `db:"team_of"`
		LeaderAgentID string  `db:"leader_agent_id"`
		TopBlockerID  *string `db:"top_blocker_id"`
		TopBlockerKey string  `db:"top_blocker_key"`
		Summary       string  `db:"summary"`
		EscalatedAt   int64   `db:"escalated_at"`
	}
	if err := q.Select(ctx, &rows, `SELECT s.project_id, p.key AS project_key, s.team_of, s.leader_agent_id,
			s.top_blocker_id, s.top_blocker_key, s.summary, s.escalated_at
		FROM lead_team_idle_state s
		JOIN projects p ON p.id = s.project_id `+projectJoins+`
		LEFT JOIN project_lead_watch plw ON plw.project_id = p.id
		WHERE `+f.String()+` ORDER BY s.escalated_at, s.project_id, s.team_of`, f.args...); err != nil {
		return nil, err
	}
	out := make([]AgentNeed, 0, len(rows))
	for _, r := range rows {
		out = append(out, AgentNeed{
			Kind:      "team_idle",
			ID:        r.ProjectID + ":" + r.TeamOf,
			ProjectID: r.ProjectID,
			AgentID:   r.LeaderAgentID,
			IssueID:   deref(r.TopBlockerID),
			IssueKey:  r.TopBlockerKey,
			Title:     r.ProjectKey,
			Reason:    r.Summary,
			NextStep:  "Remove order blockers, plan backlog work, or set team_idle_hold",
			Since:     r.EscalatedAt,
		})
	}
	return out, nil
}
